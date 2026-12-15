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
	"iot-platform/internal/core"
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
	return workflowID == "rule-drafter" || workflowID == "protocol-assistant"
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
		_ = compose.ProcessState(ctx, func(_ context.Context, s *structuredGraphState) error {
			s.answer = content
			s.err = valErr
			if valErr != nil {
				s.messages = append(s.messages,
					schema.AssistantMessage(content, nil),
					schema.UserMessage(fmt.Sprintf("你刚才输出的 JSON 未通过平台业务校验，具体错误：%s。请严格修正后仅输出一个合法的 JSON 对象，不要附加额外说明。", valErr.Error())),
				)
			}
			return nil
		})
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
	case "protocol-assistant":
		extracted := aioutput.ExtractJSON(content)
		var obj map[string]any
		if err := json.Unmarshal([]byte(extracted), &obj); err != nil || len(obj) == 0 {
			return errors.New("协议草稿必须是一个非空 JSON 对象")
		}
		return nil
	default:
		return nil
	}
}
