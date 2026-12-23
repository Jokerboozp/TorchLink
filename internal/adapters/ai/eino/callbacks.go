package einoruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cloudwego/eino/callbacks"
	einomodel "github.com/cloudwego/eino/components/model"
	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"iot-platform/internal/aitools"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

type toolCallContextKey struct{}

// runObserver attaches to Eino callbacks to accumulate token usage, count tool
// invocations, and emit SSE-compatible tool.started / tool.completed events.
type runObserver struct {
	runID      string
	workflowID string
	emit       func(ports.AIWorkflowEvent) error

	mu            sync.Mutex
	wg            sync.WaitGroup
	usage         model.AIUsage
	usageReported bool
	toolCalls     atomic.Int64
	callSeq       atomic.Int64
}

func newRunObserver(runID, workflowID string, emit func(ports.AIWorkflowEvent) error) *runObserver {
	return &runObserver{
		runID:      runID,
		workflowID: workflowID,
		emit:       emit,
	}
}

func (o *runObserver) handler() callbacks.Handler {
	return callbacks.NewHandlerBuilder().
		OnStartFn(func(ctx context.Context, info *callbacks.RunInfo, input callbacks.CallbackInput) context.Context {
			if info == nil || info.Component != "Tool" {
				return ctx
			}
			callID := fmt.Sprintf("call_%d", o.callSeq.Add(1))
			toolName := aitools.CanonicalName(info.Name)
			in := einotool.ConvCallbackInput(input)
			summary := ""
			if in != nil {
				summary = summarizeText(in.ArgumentsInJSON, 160)
			}
			o.send(ports.AIWorkflowEvent{
				Type:       "tool.started",
				RunID:      o.runID,
				WorkflowID: o.workflowID,
				Tool:       toolName,
				CallID:     callID,
				Data:       map[string]any{"inputSummary": summary},
			})
			return context.WithValue(ctx, toolCallContextKey{}, callID)
		}).
		OnEndFn(func(ctx context.Context, info *callbacks.RunInfo, output callbacks.CallbackOutput) context.Context {
			if info == nil {
				return ctx
			}
			switch info.Component {
			case "ChatModel":
				if out := einomodel.ConvCallbackOutput(output); out != nil {
					o.recordModelUsage(out.TokenUsage, out.Message)
				}
			case "Tool":
				o.toolCalls.Add(1)
				o.emitToolEnd(ctx, aitools.CanonicalName(info.Name), einotool.ConvCallbackOutput(output), nil)
			}
			return ctx
		}).
		OnEndWithStreamOutputFn(func(ctx context.Context, info *callbacks.RunInfo, output *schema.StreamReader[callbacks.CallbackOutput]) context.Context {
			if info == nil || output == nil {
				return ctx
			}
			if info.Component == "ChatModel" {
				o.wg.Add(1)
				go func() {
					defer o.wg.Done()
					defer output.Close()
					for {
						chunk, err := output.Recv()
						if err != nil {
							if err != io.EOF {
								return
							}
							return
						}
						if out := einomodel.ConvCallbackOutput(chunk); out != nil {
							o.recordModelUsage(out.TokenUsage, out.Message)
						}
					}
				}()
				return ctx
			}
			output.Close()
			return ctx
		}).
		OnErrorFn(func(ctx context.Context, info *callbacks.RunInfo, err error) context.Context {
			if info != nil && info.Component == "Tool" {
				o.toolCalls.Add(1)
				o.emitToolEnd(ctx, aitools.CanonicalName(info.Name), nil, err)
			}
			return ctx
		}).
		Build()
}

func (o *runObserver) recordModelUsage(tu *einomodel.TokenUsage, msg *schema.Message) {
	var u model.AIUsage
	reported := false
	if tu != nil && (tu.PromptTokens > 0 || tu.CompletionTokens > 0 || tu.TotalTokens > 0) {
		u.InputTokens = int64(tu.PromptTokens)
		u.OutputTokens = int64(tu.CompletionTokens)
		u.CacheReadTokens = int64(tu.PromptTokenDetails.CachedTokens)
		u.ReasoningTokens = int64(tu.CompletionTokensDetails.ReasoningTokens)
		reported = true
	} else if msg != nil && msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil {
		su := msg.ResponseMeta.Usage
		if su.PromptTokens > 0 || su.CompletionTokens > 0 || su.TotalTokens > 0 {
			u.InputTokens = int64(su.PromptTokens)
			u.OutputTokens = int64(su.CompletionTokens)
			u.CacheReadTokens = int64(su.PromptTokenDetails.CachedTokens)
			u.ReasoningTokens = int64(su.CompletionTokensDetails.ReasoningTokens)
			reported = true
		}
	}
	if !reported {
		return
	}
	o.mu.Lock()
	o.usage.Add(u)
	o.usageReported = true
	o.mu.Unlock()
}

func (o *runObserver) emitToolEnd(ctx context.Context, toolName string, out *einotool.CallbackOutput, err error) {
	callID, _ := ctx.Value(toolCallContextKey{}).(string)
	success := err == nil
	data := map[string]any{}
	if err != nil {
		data["error"] = err.Error()
	} else if out != nil {
		data["outputSummary"] = summarizeText(out.Response, 200)
		if toolName == aitools.ToolCreateRuleDraft {
			var parsed map[string]any
			if json.Unmarshal([]byte(out.Response), &parsed) == nil {
				if persisted, _ := parsed["persisted"].(bool); persisted {
					data["clientAction"] = "RULE_DRAFT_READY"
					if draft, ok := parsed["draft"]; ok {
						data["draft"] = draft
					}
				}
			}
		}
	}
	o.send(ports.AIWorkflowEvent{
		Type:       "tool.completed",
		RunID:      o.runID,
		WorkflowID: o.workflowID,
		Tool:       toolName,
		CallID:     callID,
		Success:    &success,
		Data:       data,
	})
}

func (o *runObserver) send(event ports.AIWorkflowEvent) {
	if o.emit == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	_ = o.emit(event)
}

func (o *runObserver) snapshot() (model.AIUsage, bool, int) {
	o.wg.Wait()
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.usage, o.usageReported, int(o.toolCalls.Load())
}

func summarizeText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
