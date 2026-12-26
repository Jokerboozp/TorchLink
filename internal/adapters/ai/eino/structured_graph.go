package einoruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/callbacks"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"iot-platform/internal/aioutput"
	"iot-platform/internal/aitools"
	"iot-platform/internal/core"
	"iot-platform/internal/model"
)

// isStructuredWorkflow reports whether workflowID uses single-turn
// JSON-constrained generation with one validation-feedback retry.
func isStructuredWorkflow(workflowID string) bool {
	return workflowID == "rule-drafter"
}

func structuredCorrectionTurn(valErr error) *schema.Message {
	return schema.UserMessage(fmt.Sprintf(
		"你刚才输出的 JSON 未通过平台业务校验，具体错误：%s。请严格修正后仅输出一个合法的 JSON 对象，不要附加额外说明。",
		valErr.Error(),
	))
}

func generateValidatedJSON(
	ctx context.Context,
	engine *core.Engine,
	tenantID, workflowID string,
	msgs []*schema.Message,
	maxRetries int,
	cm einomodel.ToolCallingChatModel,
	observer *runObserver,
) (string, error) {
	if observer != nil {
		ctx = callbacks.InitCallbacks(ctx, nil, observer.handler())
	}
	history := append([]*schema.Message(nil), msgs...)
	for attempt := 0; ; attempt++ {
		resp, err := cm.Generate(ctx, history)
		if err != nil {
			return "", err
		}
		if resp == nil {
			return "", errors.New("model returned nil response")
		}
		content := strings.TrimSpace(resp.Content)
		valErr := validateStructuredOutput(ctx, engine, tenantID, workflowID, content)
		if valErr == nil {
			return content, nil
		}
		if attempt >= maxRetries {
			return "", valErr
		}
		history = append(history, schema.AssistantMessage(content, nil), structuredCorrectionTurn(valErr))
	}
}

func runStructuredWorkflow(
	ctx context.Context,
	engine *core.Engine,
	tenantID, workflowID, systemPrompt, userPrompt string,
	cm einomodel.ToolCallingChatModel,
	observer *runObserver,
) (string, error) {
	if workflowID == "rule-drafter" && engine != nil {
		if overview, err := aitools.QuerySystemOverview(ctx, engine, aitools.Options{StrictScope: true}, aitools.SystemOverviewInput{}); err == nil && len(overview) > 0 {
			if raw, mErr := json.Marshal(overview); mErr == nil {
				userPrompt += "\n\n[平台当前系统概览（只读参考，严禁编造不存在的产品或设备）]\n" + string(raw)
			}
		}
	}
	msgs := []*schema.Message{
		schema.SystemMessage(systemPrompt),
		schema.UserMessage(userPrompt),
	}
	return generateValidatedJSON(ctx, engine, tenantID, workflowID, msgs, 1, cm, observer)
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
	observer *runObserver,
) (string, error) {
	msgs := []*schema.Message{
		schema.SystemMessage(systemPrompt),
		schema.UserMessage(userPrompt),
		schema.AssistantMessage(badAnswer, nil),
		structuredCorrectionTurn(valErr),
	}
	return generateValidatedJSON(ctx, engine, tenantID, workflowID, msgs, 0, cm, observer)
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
