package aitools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"

	"iot-platform/internal/aiprompt"
	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

// BuildEinoTools wraps the requested subset of the platform tools as
// in-process Eino InvokableTools using utils.InferTool. Every tool enforces
// strict scope checks and records audit logs through the shared aitools core.
func BuildEinoTools(engine *core.Engine, allowedTools []string) ([]tool.BaseTool, error) {
	if engine == nil {
		return nil, fmt.Errorf("engine is required to build AI tools")
	}
	opts := Options{StrictScope: true}
	pluginTools := map[string]plugin.ReadOnlyToolSpec{}
	for _, spec := range PluginReadOnlyTools(engine) {
		pluginTools[spec.Name] = spec
	}
	seen := make(map[string]bool, len(allowedTools))
	out := make([]tool.BaseTool, 0, len(allowedTools))
	for _, raw := range allowedTools {
		name := CanonicalName(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if !BuiltinToolEnabled(engine, name) {
			continue
		}
		t, err := buildOneEinoTool(engine, opts, name)
		if err != nil {
			return nil, err
		}
		if t == nil {
			if spec, ok := pluginTools[name]; ok {
				t = &pluginEinoTool{engine: engine, opts: opts, spec: spec}
			}
		}
		if t != nil {
			out = append(out, t)
		}
	}
	return out, nil
}

type pluginEinoTool struct {
	engine *core.Engine
	opts   Options
	spec   plugin.ReadOnlyToolSpec
}

func (t *pluginEinoTool) Info(_ context.Context) (*schema.ToolInfo, error) {
	params := map[string]*schema.ParameterInfo{}
	for _, p := range t.spec.Parameters {
		dt := schema.String
		switch p.Type {
		case "number":
			dt = schema.Number
		case "boolean":
			dt = schema.Boolean
		}
		params[p.Name] = &schema.ParameterInfo{
			Type:     dt,
			Desc:     p.Description,
			Required: p.Required,
		}
	}
	return &schema.ToolInfo{
		Name:        t.spec.Name,
		Desc:        t.spec.Description,
		ParamsOneOf: schema.NewParamsOneOfByParams(params),
	}, nil
}

func (t *pluginEinoTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := map[string]any{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("invalid tool arguments: %w", err)
		}
	}
	v, err := InvokePluginReadOnlyTool(ctx, t.engine, t.opts, t.spec, args)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func buildOneEinoTool(engine *core.Engine, opts Options, name string) (tool.BaseTool, error) {
	switch name {
	case ToolQuerySystemOverview:
		return utils.InferTool(
			ToolQuerySystemOverview,
			"统计当前租户的系统状态、产品、设备、在线状态、告警、规则和知识库数量",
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
	case ToolQueryDevices:
		return utils.InferTool(
			ToolQueryDevices,
			"按关键词、状态、产品、消防品类、单位或建筑筛选当前授权设备列表（默认 20 条，最多 50 条）",
			func(ctx context.Context, in DevicesQueryInput) (map[string]any, error) {
				return QueryDevices(ctx, engine, opts, in)
			},
		)
	case ToolQuerySiteTopology:
		return utils.InferTool(
			ToolQuerySiteTopology,
			"查询当前授权范围内的消防单位、建筑、楼层拓扑及点位/设备分布统计",
			func(ctx context.Context, in SiteTopologyInput) (map[string]any, error) {
				return QuerySiteTopology(ctx, engine, opts, in)
			},
		)
	case ToolQueryInspectionSummary:
		return utils.InferTool(
			ToolQueryInspectionSummary,
			"查询当前租户最近一次已完成的设备智能巡检报告摘要、风险统计、AI 建议与高风险设备清单（最多 15 条）",
			func(ctx context.Context, in InspectionSummaryInput) (map[string]any, error) {
				return QueryInspectionSummary(ctx, engine, opts, in)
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
			"按告警 ID 查询当前租户单条告警的完整信息，包括遥测明细、位置与核实结论",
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
