package aitools

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	"iot-platform/internal/aiprompt"
	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

// BuildEinoTools wraps the requested subset of the 8 platform tools as
// in-process Eino InvokableTools using utils.InferTool. Every tool enforces
// strict scope checks and records audit logs through the shared aitools core.
func BuildEinoTools(engine *core.Engine, allowedTools []string) ([]tool.BaseTool, error) {
	if engine == nil {
		return nil, fmt.Errorf("engine is required to build AI tools")
	}
	opts := Options{StrictScope: true}
	seen := make(map[string]bool, len(allowedTools))
	out := make([]tool.BaseTool, 0, len(allowedTools))
	for _, raw := range allowedTools {
		name := CanonicalName(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		t, err := buildOneEinoTool(engine, opts, name)
		if err != nil {
			return nil, err
		}
		if t != nil {
			out = append(out, t)
		}
	}
	return out, nil
}

func buildOneEinoTool(engine *core.Engine, opts Options, name string) (tool.BaseTool, error) {
	switch name {
	case ToolQuerySystemOverview:
		return utils.InferTool(
			ToolQuerySystemOverview,
			"统计当前租户的系统状态、产品、设备、在线状态、告警、规则、摄像头和知识库数量",
			func(ctx context.Context, in SystemOverviewInput) (map[string]any, error) {
				return QuerySystemOverview(ctx, engine, opts, in)
			},
		)
	case ToolQueryDeviceLatest:
		return utils.InferTool(
			ToolQueryDeviceLatest,
			"查询当前租户内某设备的最新在线和业务状态",
			func(ctx context.Context, in DeviceLatestInput) (model.DeviceState, error) {
				return QueryDeviceLatest(ctx, engine, opts, in)
			},
		)
	case ToolQueryAlarmList:
		return utils.InferTool(
			ToolQueryAlarmList,
			"按状态、等级、设备和时间范围分页查询当前租户告警摘要（不含遥测明细）；需要明细时用 query_alarm_detail",
			func(ctx context.Context, in AlarmListInput) (map[string]any, error) {
				return QueryAlarmList(ctx, engine, opts, in)
			},
		)
	case ToolQueryAlarmDetail:
		return utils.InferTool(
			ToolQueryAlarmDetail,
			"按告警 ID 查询当前租户单条告警的完整信息，包括遥测明细、位置、摄像头与核实结论",
			func(ctx context.Context, in AlarmDetailInput) (model.Alarm, error) {
				return QueryAlarmDetail(ctx, engine, opts, in)
			},
		)
	case ToolQueryPropertyHistory:
		return utils.InferTool(
			ToolQueryPropertyHistory,
			"查询当前租户内设备属性历史趋势",
			func(ctx context.Context, in PropertyHistoryInput) ([]map[string]any, error) {
				return QueryPropertyHistory(ctx, engine, opts, in)
			},
		)
	case ToolQuerySimilarAlarms:
		return utils.InferTool(
			ToolQuerySimilarAlarms,
			"查询同设备的历史告警摘要，可按告警类型过滤；按时间倒序分页",
			func(ctx context.Context, in SimilarAlarmsInput) (map[string]any, error) {
				return QuerySimilarAlarms(ctx, engine, opts, in)
			},
		)
	case ToolQueryKnowledgeBase:
		return utils.InferTool(
			ToolQueryKnowledgeBase,
			"按当前 Agent 直接绑定的知识文档检索设备手册、SOP 与维修知识",
			func(ctx context.Context, in KnowledgeBaseInput) ([]ports.KnowledgeHit, error) {
				return QueryKnowledgeBase(ctx, engine, opts, in)
			},
		)
	case ToolCreateRuleDraft:
		return utils.InferTool(
			ToolCreateRuleDraft,
			"把你按规定格式写好的规则 JSON 保存为禁用草稿；不会启用或执行，必须由用户人工确认。格式要求："+aiprompt.RuleDraftInstructions,
			func(ctx context.Context, in CreateRuleDraftInput) (map[string]any, error) {
				return CreateRuleDraft(ctx, engine, opts, in)
			},
		)
	default:
		return nil, nil
	}
}
