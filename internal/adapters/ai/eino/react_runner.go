package einoruntime

import (
	"context"
	"errors"
	"io"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/flow/agent"
	"github.com/cloudwego/eino/flow/agent/react"
	"github.com/cloudwego/eino/schema"

	"iot-platform/internal/aitools"
	"iot-platform/internal/auth"
	"iot-platform/internal/ports"
)

// runReAct executes multi-step interactive or exploratory workflows via Eino's
// react.Agent, streaming text deltas and tool callbacks in real time.
func (r *Runtime) runReAct(
	ctx context.Context,
	req ports.AIWorkflowRequest,
	manifest ports.AIWorkflowManifest,
	cm einomodel.ToolCallingChatModel,
	observer *runObserver,
) (string, error) {
	var tools []tool.BaseTool
	if r.engine != nil && len(manifest.AllowedTools) > 0 {
		allowed := filterAllowedTools(ctx, manifest.AllowedTools)
		if len(allowed) > 0 {
			var err error
			tools, err = aitools.BuildEinoTools(r.engine, allowed)
			if err != nil {
				return "", err
			}
		}
	}

	messages := r.buildMessages(ctx, req, manifest)

	// When no tools are bound, stream directly from ChatModel to avoid ReAct
	// graph overhead. Since observer callbacks are not attached here, consumeStream
	// records token usage directly.
	if len(tools) == 0 {
		stream, err := cm.Stream(ctx, messages)
		if err != nil {
			return "", err
		}
		return r.consumeStream(ctx, req, manifest, stream, observer, true)
	}

	ag, err := react.NewAgent(ctx, &react.AgentConfig{
		ToolCallingModel: cm,
		ToolsConfig:      compose.ToolsNodeConfig{Tools: tools},
		MaxStep:          defaultMaxStep,
		StreamToolCallChecker: func(_ context.Context, sr *schema.StreamReader[*schema.Message]) (bool, error) {
			defer sr.Close()
			for {
				msg, recvErr := sr.Recv()
				if errors.Is(recvErr, io.EOF) {
					return false, nil
				}
				if recvErr != nil {
					return false, recvErr
				}
				if msg != nil && len(msg.ToolCalls) > 0 {
					return true, nil
				}
			}
		},
	})
	if err != nil {
		return "", err
	}

	stream, err := ag.Stream(ctx, messages, agent.WithComposeOptions(compose.WithCallbacks(observer.handler())))
	if err != nil {
		return "", err
	}
	// Usage for every ChatModel turn is already recorded by observer.handler().
	return r.consumeStream(ctx, req, manifest, stream, observer, false)
}

// filterAllowedTools hides manifest tools that are not granted by the current
// MCP run token so the model does not invoke unauthorized tools and abort the
// ReAct loop (for example during scoped health inspections).
func filterAllowedTools(ctx context.Context, allowed []string) []string {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims.TokenUse != auth.TokenWorkflowMCP {
		return allowed
	}
	out := make([]string, 0, len(allowed))
	for _, name := range allowed {
		toolName := strings.TrimPrefix(strings.TrimSpace(name), "mcp__iot__")
		scope := ports.MCPToolScope(toolName)
		if scope == "" || claims.HasScope(scope) {
			out = append(out, name)
		}
	}
	return out
}

func (r *Runtime) consumeStream(
	ctx context.Context,
	req ports.AIWorkflowRequest,
	manifest ports.AIWorkflowManifest,
	stream *schema.StreamReader[*schema.Message],
	observer *runObserver,
	recordUsage bool,
) (string, error) {
	defer stream.Close()
	var answer strings.Builder
	for {
		if ctx.Err() != nil {
			return answer.String(), ctx.Err()
		}
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return answer.String(), err
		}
		if chunk == nil {
			continue
		}
		if recordUsage && chunk.ResponseMeta != nil && chunk.ResponseMeta.Usage != nil {
			observer.recordModelUsage(nil, chunk)
		}
		if chunk.Role == schema.Tool {
			continue
		}
		if chunk.Content != "" {
			answer.WriteString(chunk.Content)
			observer.send(ports.AIWorkflowEvent{
				Type:       "text.delta",
				RunID:      req.RunID,
				WorkflowID: manifest.ID,
				Delta:      chunk.Content,
			})
		}
	}
	return answer.String(), nil
}

// buildMessages assembles the system persona, optional sliding-window
// conversation history from AIConversationStore, and the current user turn.
func (r *Runtime) buildMessages(ctx context.Context, req ports.AIWorkflowRequest, manifest ports.AIWorkflowManifest) []*schema.Message {
	msgs := make([]*schema.Message, 0, conversationHistoryN+2)
	if strings.TrimSpace(manifest.Persona) != "" {
		msgs = append(msgs, schema.SystemMessage(manifest.Persona))
	}
	if !req.OneShot && r.conversations != nil && req.RawConversationID != "" && req.TenantID != "" && req.Actor != "" {
		_, history, err := r.conversations.GetAIConversation(ctx, req.TenantID, req.Actor, req.RawConversationID, req.AccessVersion, conversationHistoryN)
		if err == nil {
			for _, m := range history {
				text := strings.TrimSpace(m.Text)
				if text == "" {
					continue
				}
				switch m.Role {
				case "user":
					msgs = append(msgs, schema.UserMessage(text))
				case "assistant":
					msgs = append(msgs, schema.AssistantMessage(text, nil))
				}
			}
		}
	}
	if r.CurrentConfig().SupportsVision && len(req.Images) > 0 {
		parts := make([]schema.MessageInputPart, 0, 1+len(req.Images))
		parts = append(parts, schema.MessageInputPart{
			Type: schema.ChatMessagePartTypeText,
			Text: req.Question,
		})
		added := 0
		for _, img := range req.Images {
			if added >= 2 {
				break
			}
			b64 := strings.TrimSpace(img.Base64Data)
			if b64 == "" {
				continue
			}
			mimeType := img.ContentType
			if mimeType == "" {
				mimeType = "image/jpeg"
			}
			parts = append(parts, schema.MessageInputPart{
				Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{
						Base64Data: &b64,
						MIMEType:   mimeType,
					},
					Detail: schema.ImageURLDetailAuto,
				},
			})
			added++
		}
		if added > 0 {
			msgs = append(msgs, &schema.Message{
				Role:                  schema.User,
				UserInputMultiContent: parts,
			})
			return msgs
		}
	}
	msgs = append(msgs, schema.UserMessage(req.Question))
	return msgs
}
