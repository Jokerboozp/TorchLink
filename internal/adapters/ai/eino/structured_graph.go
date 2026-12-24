package einoruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"iot-platform/internal/aioutput"
	"iot-platform/internal/aitools"
	"iot-platform/internal/core"
	"iot-platform/internal/model"
)

type structuredGraphState struct {
	messages []*schema.Message
	answer   string
	err      error
	attempt  int
}

// isStructuredWorkflow reports whether workflowID uses the single-turn
// JSON-constrained Eino compose.Graph with validation-feedback retry.
func isStructuredWorkflow(workflowID string) bool {
	return workflowID == "rule-drafter"
}

// runStructuredGraph executes a 3-node Eino compose.Graph:
//
//	[prepare] -> [generate (ChatModel, JSON mode, 0 tools)] -> [validate]
//
// If Go business validation fails on attempt 0, the validation error is
// appended as a user correction turn and routed back to [generate] once.
func runStructuredGraph(
	ctx context.Context,
	engine *core.Engine,
	tenantID, workflowID, systemPrompt, userPrompt string,
	cm einomodel.ToolCallingChatModel,
	opts ...compose.Option,
) (string, error) {
	const (
		nodePrepare  = "prepare"
		nodeGenerate = "generate"
		nodeValidate = "validate"
	)

	g := compose.NewGraph[string, string](compose.WithGenLocalState(func(context.Context) *structuredGraphState {
		return &structuredGraphState{}
	}))

	prepareNode := compose.InvokableLambda(func(ctx context.Context, prompt string) ([]*schema.Message, error) {
		if workflowID == "rule-drafter" && engine != nil {
			if overview, err := aitools.QuerySystemOverview(ctx, engine, aitools.Options{StrictScope: true}, aitools.SystemOverviewInput{}); err == nil && len(overview) > 0 {
				if raw, mErr := json.Marshal(overview); mErr == nil {
					prompt += "\n\n[平台当前系统概览（只读参考，严禁编造不存在的产品或设备）]\n" + string(raw)
				}
			}
		}
		msgs := []*schema.Message{
			schema.SystemMessage(systemPrompt),
			schema.UserMessage(prompt),
		}
		_ = compose.ProcessState(ctx, func(_ context.Context, s *structuredGraphState) error {
			s.messages = msgs
			s.attempt = 0
			return nil
		})
		return msgs, nil
	})

	generateNode := compose.InvokableLambda(func(ctx context.Context, msgs []*schema.Message) (*schema.Message, error) {
		resp, err := cm.Generate(ctx, msgs)
		if err != nil {
			return nil, err
		}
		if resp == nil {
			return nil, errors.New("model returned nil response")
		}
		return resp, nil
	})

	validateNode := compose.InvokableLambda(func(ctx context.Context, msg *schema.Message) (string, error) {
		content := strings.TrimSpace(msg.Content)
		valErr := validateStructuredOutput(ctx, engine, tenantID, workflowID, content)
		var finalErr error
		_ = compose.ProcessState(ctx, func(_ context.Context, s *structuredGraphState) error {
			s.answer = content
			s.err = valErr
			if valErr != nil {
				if s.attempt >= 1 {
					finalErr = valErr
					return nil
				}
				s.messages = append(s.messages,
					schema.AssistantMessage(content, nil),
					schema.UserMessage(fmt.Sprintf("你刚才输出的 JSON 未通过平台业务校验，具体错误：%s。请严格修正后仅输出一个合法的 JSON 对象，不要附加额外说明。", valErr.Error())),
				)
			}
			return nil
		})
		if finalErr != nil {
			return "", finalErr
		}
		return content, nil
	})

	retryPrepNode := compose.InvokableLambda(func(ctx context.Context, _ string) ([]*schema.Message, error) {
		var msgs []*schema.Message
		_ = compose.ProcessState(ctx, func(_ context.Context, s *structuredGraphState) error {
			s.attempt++
			msgs = append([]*schema.Message(nil), s.messages...)
			return nil
		})
		return msgs, nil
	})

	if err := g.AddLambdaNode(nodePrepare, prepareNode); err != nil {
		return "", err
	}
	if err := g.AddLambdaNode(nodeGenerate, generateNode); err != nil {
		return "", err
	}
	if err := g.AddLambdaNode(nodeValidate, validateNode); err != nil {
		return "", err
	}
	if err := g.AddLambdaNode("retry_prepare", retryPrepNode); err != nil {
		return "", err
	}

	if err := g.AddEdge(compose.START, nodePrepare); err != nil {
		return "", err
	}
	if err := g.AddEdge(nodePrepare, nodeGenerate); err != nil {
		return "", err
	}
	if err := g.AddEdge(nodeGenerate, nodeValidate); err != nil {
		return "", err
	}
	if err := g.AddBranch(nodeValidate, compose.NewGraphBranch(func(ctx context.Context, _ string) (string, error) {
		var retry bool
		_ = compose.ProcessState(ctx, func(_ context.Context, s *structuredGraphState) error {
			retry = s.err != nil && s.attempt < 1
			return nil
		})
		if retry {
			return "retry_prepare", nil
		}
		return compose.END, nil
	}, map[string]bool{
		"retry_prepare": true,
		compose.END:     true,
	})); err != nil {
		return "", err
	}
	if err := g.AddEdge("retry_prepare", nodeGenerate); err != nil {
		return "", err
	}

	runnable, err := g.Compile(ctx, compose.WithMaxRunSteps(10))
	if err != nil {
		return "", err
	}
	return runnable.Invoke(ctx, userPrompt, opts...)
}

// repairStructuredAnswer asks the model once in JSON mode to fix a structured
// workflow output that failed platform validation (such as alarm-handler after
// a ReAct run) and returns the validation error if the repaired answer is still invalid.
func repairStructuredAnswer(
	ctx context.Context,
	engine *core.Engine,
	tenantID, workflowID, systemPrompt, userPrompt, badAnswer string,
	valErr error,
	cm einomodel.ToolCallingChatModel,
	opts ...compose.Option,
) (string, error) {
	g := compose.NewGraph[[]*schema.Message, string]()
	generateNode := compose.InvokableLambda(func(ctx context.Context, msgs []*schema.Message) (*schema.Message, error) {
		resp, err := cm.Generate(ctx, msgs)
		if err != nil {
			return nil, err
		}
		if resp == nil {
			return nil, errors.New("model returned nil response")
		}
		return resp, nil
	})
	validateNode := compose.InvokableLambda(func(ctx context.Context, msg *schema.Message) (string, error) {
		content := strings.TrimSpace(msg.Content)
		if err := validateStructuredOutput(ctx, engine, tenantID, workflowID, content); err != nil {
			return "", err
		}
		return content, nil
	})
	if err := g.AddLambdaNode("repair_generate", generateNode); err != nil {
		return "", err
	}
	if err := g.AddLambdaNode("repair_validate", validateNode); err != nil {
		return "", err
	}
	if err := g.AddEdge(compose.START, "repair_generate"); err != nil {
		return "", err
	}
	if err := g.AddEdge("repair_generate", "repair_validate"); err != nil {
		return "", err
	}
	if err := g.AddEdge("repair_validate", compose.END); err != nil {
		return "", err
	}
	runnable, err := g.Compile(ctx, compose.WithMaxRunSteps(4))
	if err != nil {
		return "", err
	}
	msgs := []*schema.Message{
		schema.SystemMessage(systemPrompt),
		schema.UserMessage(userPrompt),
		schema.AssistantMessage(badAnswer, nil),
		schema.UserMessage(fmt.Sprintf("你刚才输出的 JSON 未通过平台业务校验，具体错误：%s。请严格修正后仅输出一个合法的 JSON 对象，不要附加额外说明。", valErr.Error())),
	}
	return runnable.Invoke(ctx, msgs, opts...)
}

func validateStructuredOutput(ctx context.Context, engine *core.Engine, tenantID, workflowID, content string) error {
	if strings.TrimSpace(content) == "" {
		return errors.New("输出内容为空")
	}
	switch workflowID {
	case "rule-drafter":
		rule, err := aioutput.DecodeRuleDraft(content)
		if err != nil {
			return err
		}
		if engine != nil && tenantID != "" {
			rule.TenantID = tenantID
			rule.Enabled = false
			rule.Expression = ""
			if rule.Match == "" {
				rule.Match = "all"
			}
			if _, _, err := engine.ValidateRuleDraft(ctx, rule); err != nil {
				return err
			}
		}
		return nil
	case model.AlarmAnalysisWorkflowID:
		_, err := aioutput.DecodeAlarmAnalysis(content, "validation", "validation")
		return err
	default:
		return nil
	}
}
