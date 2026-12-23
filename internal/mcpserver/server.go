package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"iot-platform/internal/aiprompt"
	"iot-platform/internal/aitools"
	"iot-platform/internal/core"
)

func New(engine *core.Engine) http.Handler {
	return newServer(engine, false, "/mcp")
}

// NewWorkflow exposes a scoped MCP surface backed by the shared aitools
// package. Authentication, audience and token-use checks live at the HTTP
// boundary; each tool enforces its exact scope and device scope.
func NewWorkflow(engine *core.Engine) http.Handler {
	return newServer(engine, true, "/mcp/workflow")
}

func newServer(engine *core.Engine, strictScope bool, endpoint string) http.Handler {
	opts := aitools.Options{StrictScope: strictScope}
	s := server.NewMCPServer(
		"iot-platform-tools",
		"1.0.0",
		server.WithToolCapabilities(false),
		server.WithInstructions("查询消防物联网数据，或生成并保存待人工确认的禁用规则草稿；不能执行 SQL、控制设备或自动启用规则。"),
		server.WithRecovery(),
	)
	s.AddTool(
		mcp.NewTool(aitools.ToolQuerySystemOverview, mcp.WithDescription("统计当前租户的系统状态、产品、设备、在线状态、告警、规则、摄像头和知识库数量")),
		func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, err := aitools.QuerySystemOverview(ctx, engine, opts, aitools.SystemOverviewInput{})
			return result(v, err)
		},
	)
	s.AddTool(
		mcp.NewTool(aitools.ToolQueryDeviceLatest, mcp.WithDescription("查询当前租户内某设备的最新在线和业务状态"), mcp.WithString("deviceId", mcp.Required(), mcp.Description("设备 ID"))),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, err := aitools.QueryDeviceLatest(ctx, engine, opts, aitools.DeviceLatestInput{DeviceID: req.GetString("deviceId", "")})
			return result(v, err)
		},
	)
	s.AddTool(
		mcp.NewTool(aitools.ToolQueryAlarmList, mcp.WithDescription("按状态、等级、设备和时间范围分页查询当前租户告警摘要（不含遥测明细）；需要明细时用 query_alarm_detail"), mcp.WithString("deviceId"), mcp.WithString("status"), mcp.WithString("level"), mcp.WithNumber("start"), mcp.WithNumber("end"), mcp.WithNumber("limit", mcp.Description("默认 20，最多 50")), mcp.WithNumber("offset")),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, err := aitools.QueryAlarmList(ctx, engine, opts, aitools.AlarmListInput{
				DeviceID: req.GetString("deviceId", ""),
				Status:   req.GetString("status", ""),
				Level:    req.GetString("level", ""),
				Start:    int64(req.GetInt("start", 0)),
				End:      int64(req.GetInt("end", 0)),
				Limit:    req.GetInt("limit", 0),
				Offset:   req.GetInt("offset", 0),
			})
			return result(v, err)
		},
	)
	s.AddTool(
		mcp.NewTool(aitools.ToolQueryAlarmDetail, mcp.WithDescription("按告警 ID 查询当前租户单条告警的完整信息，包括遥测明细、位置、摄像头与核实结论"), mcp.WithString("alarmId", mcp.Required(), mcp.Description("告警 ID"))),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, err := aitools.QueryAlarmDetail(ctx, engine, opts, aitools.AlarmDetailInput{AlarmID: req.GetString("alarmId", "")})
			return result(v, err)
		},
	)
	s.AddTool(
		mcp.NewTool(aitools.ToolQueryPropertyHistory, mcp.WithDescription("查询当前租户内设备属性历史趋势"), mcp.WithString("deviceId", mcp.Required()), mcp.WithString("propertyCode", mcp.Required()), mcp.WithNumber("start", mcp.Required()), mcp.WithNumber("end", mcp.Required()), mcp.WithNumber("limit")),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, err := aitools.QueryPropertyHistory(ctx, engine, opts, aitools.PropertyHistoryInput{
				DeviceID:     req.GetString("deviceId", ""),
				PropertyCode: req.GetString("propertyCode", ""),
				Start:        int64(req.GetInt("start", 0)),
				End:          int64(req.GetInt("end", 0)),
				Limit:        req.GetInt("limit", 0),
			})
			return result(v, err)
		},
	)
	s.AddTool(
		mcp.NewTool(aitools.ToolQuerySimilarAlarms, mcp.WithDescription("查询同设备的历史告警摘要，可按告警类型过滤；按时间倒序分页"), mcp.WithString("deviceId", mcp.Required()), mcp.WithString("alarmType", mcp.Description("告警类型，如 SMOKE_DETECTED；为空时不限类型")), mcp.WithNumber("limit", mcp.Description("默认 20，最多 50")), mcp.WithNumber("offset")),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, err := aitools.QuerySimilarAlarms(ctx, engine, opts, aitools.SimilarAlarmsInput{
				DeviceID:  req.GetString("deviceId", ""),
				AlarmType: req.GetString("alarmType", ""),
				Limit:     req.GetInt("limit", 0),
				Offset:    req.GetInt("offset", 0),
			})
			return result(v, err)
		},
	)
	s.AddTool(
		mcp.NewTool(aitools.ToolQueryKnowledgeBase, mcp.WithDescription("按当前 Agent 直接绑定的知识文档检索设备手册、SOP 与维修知识"), mcp.WithString("question", mcp.Required()), mcp.WithString("workflowId", mcp.Required()), mcp.WithNumber("limit"), mcp.WithNumber("minScore")),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, err := aitools.QueryKnowledgeBase(ctx, engine, opts, aitools.KnowledgeBaseInput{
				Question:   req.GetString("question", ""),
				WorkflowID: req.GetString("workflowId", ""),
				Limit:      req.GetInt("limit", 0),
				MinScore:   req.GetFloat("minScore", 0),
			})
			return result(v, err)
		},
	)
	s.AddTool(
		mcp.NewTool(aitools.ToolCreateRuleDraft, mcp.WithDescription("把你按规定格式写好的规则 JSON 保存为禁用草稿；不会启用或执行，必须由用户人工确认。格式要求："+aiprompt.RuleDraftInstructions), mcp.WithString("ruleJson", mcp.Required(), mcp.Description("规则 JSON 对象文本")), mcp.WithString("inputText", mcp.Description("用户原始需求，用于审计"))),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			v, err := aitools.CreateRuleDraft(ctx, engine, opts, aitools.CreateRuleDraftInput{
				RuleJSON:  req.GetString("ruleJson", ""),
				InputText: req.GetString("inputText", ""),
			})
			return result(v, err)
		},
	)
	options := []server.StreamableHTTPOption{
		server.WithStateLess(true),
		server.WithEndpointPath(endpoint),
	}
	if strictScope {
		options = append(options, server.WithDisableLocalhostProtection(true))
	}
	return server.NewStreamableHTTPServer(s, options...)
}

func result(v any, err error) (*mcp.CallToolResult, error) {
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	b, _ := json.Marshal(v)
	return mcp.NewToolResultText(string(b)), nil
}

// Package-level aliases preserve existing internal mcpserver unit tests.
var (
	buildSystemOverview = aitools.BuildSystemOverview
	boundedLimit        = aitools.BoundedLimit
	auditOutput         = aitools.AuditOutput
)
