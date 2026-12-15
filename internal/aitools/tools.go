package aitools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"iot-platform/internal/aioutput"
	"iot-platform/internal/auth"
	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

// Tool names exposed to both in-process Eino agents and the /mcp server.
const (
	ToolQuerySystemOverview  = "query_system_overview"
	ToolQueryDeviceLatest    = "query_device_latest"
	ToolQueryAlarmList       = "query_alarm_list"
	ToolQueryAlarmDetail     = "query_alarm_detail"
	ToolQueryPropertyHistory = "query_property_history"
	ToolQuerySimilarAlarms   = "query_similar_alarms"
	ToolQueryKnowledgeBase   = "query_knowledge_base"
	ToolCreateRuleDraft      = "create_rule_draft"
)

// CanonicalName strips legacy "mcp__iot__" prefixes so manifest tool lists
// work identically for in-process Eino agents and MCP callers.
func CanonicalName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "mcp__iot__")
	return name
}

// Options controls how tool calls enforce scopes and limits.
type Options struct {
	// StrictScope enforces explicit per-tool scopes and bounded query limits
	// (used by AI workflow runs, both in-process Eino and scoped MCP).
	StrictScope bool
}

// SystemOverviewInput is the empty argument struct for query_system_overview.
type SystemOverviewInput struct{}

// DeviceLatestInput queries the latest state of one device.
type DeviceLatestInput struct {
	DeviceID string `json:"deviceId" jsonschema:"required,description=设备 ID"`
}

// AlarmListInput filters alarms in the current tenant.
type AlarmListInput struct {
	DeviceID string `json:"deviceId,omitempty" jsonschema:"description=设备 ID"`
	Status   string `json:"status,omitempty" jsonschema:"description=告警状态，如 ACTIVE/ACKED/RECOVERED/CLOSED"`
	Level    string `json:"level,omitempty" jsonschema:"description=告警等级"`
	Start    int64  `json:"start,omitempty" jsonschema:"description=开始时间（毫秒时间戳）"`
	End      int64  `json:"end,omitempty" jsonschema:"description=结束时间（毫秒时间戳）"`
	Limit    int    `json:"limit,omitempty" jsonschema:"description=默认 20，最多 50"`
	Offset   int    `json:"offset,omitempty" jsonschema:"description=分页偏移量"`
}

// AlarmDetailInput queries one alarm's full detail.
type AlarmDetailInput struct {
	AlarmID string `json:"alarmId" jsonschema:"required,description=告警 ID"`
}

// PropertyHistoryInput queries historical telemetry values of a property.
type PropertyHistoryInput struct {
	DeviceID     string `json:"deviceId" jsonschema:"required,description=设备 ID"`
	PropertyCode string `json:"propertyCode" jsonschema:"required,description=属性编码"`
	Start        int64  `json:"start" jsonschema:"required,description=开始时间（毫秒时间戳）"`
	End          int64  `json:"end" jsonschema:"required,description=结束时间（毫秒时间戳）"`
	Limit        int    `json:"limit,omitempty" jsonschema:"description=返回条数上限"`
}

// SimilarAlarmsInput queries historical alarms of the same device.
type SimilarAlarmsInput struct {
	DeviceID  string `json:"deviceId" jsonschema:"required,description=设备 ID"`
	AlarmType string `json:"alarmType,omitempty" jsonschema:"description=告警类型，如 SMOKE_DETECTED；为空时不限类型"`
	Limit     int    `json:"limit,omitempty" jsonschema:"description=默认 20，最多 50"`
	Offset    int    `json:"offset,omitempty" jsonschema:"description=分页偏移量"`
}

// KnowledgeBaseInput searches workflow-bound knowledge documents.
type KnowledgeBaseInput struct {
	Question   string  `json:"question" jsonschema:"required,description=检索问题"`
	WorkflowID string  `json:"workflowId" jsonschema:"required,description=当前智能体工作流 ID"`
	Limit      int     `json:"limit,omitempty" jsonschema:"description=返回条数上限"`
	MinScore   float64 `json:"minScore,omitempty" jsonschema:"description=最低相关性阈值"`
}

// CreateRuleDraftInput validates and saves a disabled alarm rule draft.
type CreateRuleDraftInput struct {
	RuleJSON  string `json:"ruleJson" jsonschema:"required,description=规则 JSON 对象文本"`
	InputText string `json:"inputText,omitempty" jsonschema:"description=用户原始需求，用于审计"`
}

// QuerySystemOverview returns counts of products, devices, alarms, rules,
// cameras and knowledge documents visible to the caller.
func QuerySystemOverview(ctx context.Context, engine *core.Engine, opts Options, _ SystemOverviewInput) (map[string]any, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQuerySystemOverview, opts.StrictScope)
	if err != nil {
		return nil, err
	}
	v, err := BuildSystemOverview(ctx, engine, tenant)
	recordAudit(ctx, engine, ToolQuerySystemOverview, map[string]any{}, v, err)
	return v, err
}

// QueryDeviceLatest returns the latest online and business state of one device.
func QueryDeviceLatest(ctx context.Context, engine *core.Engine, opts Options, in DeviceLatestInput) (model.DeviceState, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQueryDeviceLatest, opts.StrictScope)
	if err != nil {
		return model.DeviceState{}, err
	}
	v, err := engine.Repo.GetDeviceState(ctx, tenant, in.DeviceID)
	recordAudit(ctx, engine, ToolQueryDeviceLatest, map[string]any{"deviceId": in.DeviceID}, v, err)
	return v, err
}

// QueryAlarmList returns a paginated list of alarm summaries.
func QueryAlarmList(ctx context.Context, engine *core.Engine, opts Options, in AlarmListInput) (map[string]any, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQueryAlarmList, opts.StrictScope)
	if err != nil {
		return nil, err
	}
	filter := ports.AlarmFilter{
		TenantID: tenant,
		DeviceID: in.DeviceID,
		Status:   in.Status,
		Level:    in.Level,
		Start:    in.Start,
		End:      in.End,
	}
	v, err := alarmPage(ctx, engine, filter, "", in.Limit, in.Offset)
	recordAudit(ctx, engine, ToolQueryAlarmList, map[string]any{"deviceId": filter.DeviceID, "status": filter.Status, "level": filter.Level}, v, err)
	return v, err
}

// QueryAlarmDetail returns one alarm's full detail if visible in the caller's scope.
func QueryAlarmDetail(ctx context.Context, engine *core.Engine, opts Options, in AlarmDetailInput) (model.Alarm, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQueryAlarmDetail, opts.StrictScope)
	if err != nil {
		return model.Alarm{}, err
	}
	// The scoped repository reports an alarm of an ungranted device the same
	// way as a missing one.
	v, err := engine.Repo.GetAlarm(ctx, tenant, in.AlarmID)
	if err != nil {
		err = errors.New("告警不存在或无访问权限")
	}
	recordAudit(ctx, engine, ToolQueryAlarmDetail, map[string]any{"alarmId": in.AlarmID}, v, err)
	return v, err
}

// QueryPropertyHistory returns historical telemetry samples for one property.
func QueryPropertyHistory(ctx context.Context, engine *core.Engine, opts Options, in PropertyHistoryInput) ([]map[string]any, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQueryPropertyHistory, opts.StrictScope)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 1000
	}
	if opts.StrictScope {
		limit = BoundedLimit(in.Limit, 200, 500)
	}
	end := in.End
	if end == 0 {
		end = time.Now().UnixMilli()
	}
	v, err := engine.Repo.PropertyHistory(ctx, tenant, in.DeviceID, in.PropertyCode, in.Start, end, limit)
	recordAudit(ctx, engine, ToolQueryPropertyHistory, map[string]any{"deviceId": in.DeviceID, "propertyCode": in.PropertyCode}, v, err)
	return v, err
}

// QuerySimilarAlarms returns historical alarm summaries of one device.
func QuerySimilarAlarms(ctx context.Context, engine *core.Engine, opts Options, in SimilarAlarmsInput) (map[string]any, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQuerySimilarAlarms, opts.StrictScope)
	if err != nil {
		return nil, err
	}
	alarmType := strings.ToUpper(strings.TrimSpace(in.AlarmType))
	v, err := alarmPage(ctx, engine, ports.AlarmFilter{TenantID: tenant, DeviceID: in.DeviceID}, alarmType, in.Limit, in.Offset)
	recordAudit(ctx, engine, ToolQuerySimilarAlarms, map[string]any{"deviceId": in.DeviceID, "alarmType": alarmType}, v, err)
	return v, err
}

// QueryKnowledgeBase searches documents bound to the current Agent workflow.
func QueryKnowledgeBase(ctx context.Context, engine *core.Engine, opts Options, in KnowledgeBaseInput) ([]ports.KnowledgeHit, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQueryKnowledgeBase, opts.StrictScope)
	if err != nil {
		return nil, err
	}
	if engine.KB == nil {
		return nil, errors.New("knowledge base disabled")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 5
	}
	if opts.StrictScope {
		limit = BoundedLimit(in.Limit, 5, 20)
	}
	workflowID := in.WorkflowID
	minScore := in.MinScore
	if c, ok := auth.ClaimsFromContext(ctx); ok && c.TokenUse == "harness" && c.Knowledge != nil {
		workflowID = c.Knowledge.WorkflowID
		if c.Knowledge.TopK > 0 && limit > c.Knowledge.TopK {
			limit = c.Knowledge.TopK
		}
		if minScore < c.Knowledge.MinScore {
			minScore = c.Knowledge.MinScore
		}
	}
	input := map[string]any{"question": in.Question, "workflowId": workflowID, "limit": limit, "minScore": minScore}
	if filtered, ok := engine.KB.(ports.FilteredKnowledgeBase); ok {
		v, searchErr := filtered.SearchKnowledge(ctx, ports.KnowledgeSearchRequest{
			TenantID:   tenant,
			WorkflowID: workflowID,
			Question:   in.Question,
			Limit:      limit,
			MinScore:   minScore,
		})
		recordAudit(ctx, engine, ToolQueryKnowledgeBase, input, v, searchErr)
		return v, searchErr
	}
	searchErr := fmt.Errorf("workflow-bound knowledge search is not supported by the configured index")
	recordAudit(ctx, engine, ToolQueryKnowledgeBase, input, nil, searchErr)
	return nil, searchErr
}

// CreateRuleDraft validates and persists a disabled alarm rule draft requiring
// human confirmation before enabling.
func CreateRuleDraft(ctx context.Context, engine *core.Engine, opts Options, in CreateRuleDraftInput) (map[string]any, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeCreateRuleDraft, opts.StrictScope)
	if !opts.StrictScope {
		// Browser sessions carry no per-action permissions here; only the
		// built-in administrator may save drafts outside a scoped AI run.
		tenant, err = builtinAdminTenant(ctx)
	}
	if err != nil {
		return nil, err
	}
	ruleJSON := strings.TrimSpace(in.RuleJSON)
	inputText := strings.TrimSpace(in.InputText)
	if ruleJSON == "" {
		return nil, errors.New("ruleJson is required")
	}
	if len(ruleJSON) > 65536 {
		return nil, errors.New("ruleJson exceeds 65536 bytes")
	}
	v, draftErr := aioutput.DecodeRuleDraft(ruleJSON)
	if draftErr == nil {
		v.TenantID, v.Enabled, v.Expression = tenant, false, ""
		if v.ID == "" {
			v.ID = fmt.Sprintf("rule_draft_%d", time.Now().UnixNano())
		}
		if v.Match == "" {
			v.Match = "all"
		}
		if v.Version == 0 {
			v.Version = 1
		}
		_, _, draftErr = engine.ValidateRuleDraft(ctx, v)
		if draftErr == nil {
			now := time.Now().UnixMilli()
			v.CreatedAt, v.UpdatedAt = now, now
			draftErr = engine.Repo.SaveRule(ctx, v)
			engine.RulesChanged(tenant)
		}
	}
	output := map[string]any{"kind": "ruleDraft", "draft": v, "persisted": draftErr == nil, "requiresHumanApproval": true}
	recordAudit(ctx, engine, ToolCreateRuleDraft, map[string]any{"inputText": inputText}, output, draftErr)
	if draftErr != nil {
		return nil, draftErr
	}
	return output, nil
}

func BuildSystemOverview(ctx context.Context, engine *core.Engine, tenant string) (map[string]any, error) {
	claims, _ := auth.ClaimsFromContext(ctx)
	can := func(menu string) bool {
		if !claims.ManagedUser {
			return true
		}
		for _, permission := range claims.Permissions {
			if permission == "menu:"+menu {
				return true
			}
		}
		return false
	}
	var err error
	var products []model.Product
	if can("products") {
		products, err = engine.Repo.ListProducts(ctx, tenant)
		if err != nil {
			return nil, err
		}
	}
	var protocols []model.ProtocolPackage
	if can("protocols") {
		protocols, err = engine.Repo.ListProtocolPackages(ctx, tenant)
		if err != nil {
			return nil, err
		}
	}
	devices := model.NewDeviceOverview()
	alarms := model.NewAlarmOverview()
	if can("devices") {
		devices, err = engine.Repo.DeviceOverviewCounts(ctx, tenant, false, nil)
		if err != nil {
			return nil, err
		}
	}
	if can("alarms") {
		alarms, err = engine.Repo.AlarmOverviewCounts(ctx, ports.AlarmFilter{TenantID: tenant}, time.Now().Add(-24*time.Hour).UnixMilli())
		if err != nil {
			return nil, err
		}
	}
	var rules []model.AlarmRule
	if can("rules") {
		rules, err = engine.Repo.ListRules(ctx, tenant)
		if err != nil {
			return nil, err
		}
	}
	var cameras []model.VideoCameraMapping
	if can("cameras") {
		cameras, err = engine.Repo.ListVideoCameraMappings(ctx, tenant)
		if err != nil {
			return nil, err
		}
	}
	var knowledgeSummary model.KnowledgeSummary
	if can("knowledge") {
		knowledgeSummary, err = engine.Repo.KnowledgeDocSummary(ctx, tenant)
		if err != nil {
			return nil, err
		}
	}

	productStatus, productCategory := map[string]int{}, map[string]int{}
	for _, item := range products {
		increment(productStatus, item.Status)
		increment(productCategory, item.Category)
	}
	protocolStatus := map[string]int{}
	for _, item := range protocols {
		increment(protocolStatus, item.Status)
	}
	ruleEnabled := 0
	for _, item := range rules {
		if item.Enabled {
			ruleEnabled++
		}
	}
	cameraEnabled, linkedDevices := 0, 0
	for _, item := range cameras {
		if item.Enabled {
			cameraEnabled++
		}
		if item.Enabled && strings.TrimSpace(item.DeviceID) != "" {
			linkedDevices++
		}
	}

	components := map[string]string{
		"repository": componentHealth(ctx, engine.Repo),
		"archive":    componentHealth(ctx, engine.Archive),
		"eventBus":   componentHealth(ctx, engine.Bus),
		"realtime":   componentHealth(ctx, engine.Realtime),
		"knowledge":  componentHealth(ctx, engine.KB),
		"aiWorkflow": componentHealth(ctx, engine.AIWorkflows),
	}
	status := "RUNNING"
	for name, value := range components {
		if name != "knowledge" && name != "aiWorkflow" && value != "HEALTHY" {
			status = "DEGRADED"
		}
	}
	result := map[string]any{
		"tenantId": tenant, "generatedAt": time.Now().UnixMilli(), "systemStatus": status, "components": components,
		"products":         map[string]any{"total": len(products), "byStatus": productStatus, "byCategory": productCategory},
		"protocolPackages": map[string]any{"total": len(protocols), "byStatus": protocolStatus},
		"devices":          map[string]any{"total": devices.Total, "byStatus": devices.ByStatus, "byRole": devices.ByRole, "autoRegistered": devices.AutoRegistered, "reported": devices.Reported, "neverReported": max(0, devices.Total-devices.Reported), "discoveredUnregistered": devices.DiscoveredUnregistered, "connectionStatus": devices.ConnectionStatus, "dataStatus": devices.DataStatus, "businessStatus": devices.BusinessStatus, "latestSeenAt": devices.LatestSeenAt},
		"alarms":           map[string]any{"total": alarms.Total, "active": alarms.Active, "highRiskActive": alarms.HighRiskActive, "triggeredLast24h": alarms.Recent, "byStatus": alarms.ByStatus, "byLevel": alarms.ByLevel, "bySource": alarms.BySource},
		"rules":            map[string]any{"total": len(rules), "enabled": ruleEnabled, "disabled": len(rules) - ruleEnabled},
		"cameras":          map[string]any{"total": len(cameras), "enabled": cameraEnabled, "linkedDevices": linkedDevices},
		"knowledge":        map[string]any{"documents": knowledgeSummary.Documents, "indexed": knowledgeSummary.Indexed, "chunks": knowledgeSummary.Chunks},
	}
	for field, menu := range map[string]string{"products": "products", "protocolPackages": "protocols", "devices": "devices", "alarms": "alarms", "rules": "rules", "cameras": "cameras", "knowledge": "knowledge"} {
		if !can(menu) {
			delete(result, field)
		}
	}
	return result, nil
}

const (
	alarmPageLimit = 20
	alarmPageMax   = 50
)

func alarmPage(ctx context.Context, engine *core.Engine, filter ports.AlarmFilter, alarmType string, limit, offset int) (map[string]any, error) {
	limit = BoundedLimit(limit, alarmPageLimit, alarmPageMax)
	offset = max(offset, 0)
	filter.Summary = true
	filter.AlarmType = alarmType
	if alarmType != "" && filter.Start == 0 {
		filter.Start = time.Now().Add(-90 * 24 * time.Hour).UnixMilli()
	}
	filter.Limit, filter.Offset = limit, offset
	items, err := engine.Repo.ListAlarms(ctx, filter)
	if err != nil {
		return nil, err
	}
	total, err := engine.Repo.CountAlarms(ctx, filter)
	if err != nil {
		return nil, err
	}
	next := offset + len(items)
	if next >= total {
		next = -1
	}
	return map[string]any{"items": items, "total": total, "nextOffset": next}, nil
}

type healthChecker interface{ Health(context.Context) error }

func componentHealth(ctx context.Context, component healthChecker) string {
	if component == nil {
		return "DISABLED"
	}
	healthCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := component.Health(healthCtx); err != nil {
		return "UNAVAILABLE"
	}
	return "HEALTHY"
}

func increment(counts map[string]int, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = "UNKNOWN"
	}
	counts[value]++
}

func tenantForTool(ctx context.Context, scope string, strict bool) (string, error) {
	c, ok := auth.ClaimsFromContext(ctx)
	if !ok || c.TenantID == "" {
		return "", fmt.Errorf("authenticated tenant context is required")
	}
	if strict && (c.TokenUse != "harness" || !c.HasAudience(auth.HarnessAudience) || !c.HasScope(scope)) {
		return "", fmt.Errorf("AI run token is not authorized for %s", scope)
	}
	return c.TenantID, nil
}

func BoundedLimit(value, fallback, maximum int) int {
	if value <= 0 {
		return fallback
	}
	if value > maximum {
		return maximum
	}
	return value
}

func builtinAdminTenant(ctx context.Context) (string, error) {
	c, ok := auth.ClaimsFromContext(ctx)
	if !ok || c.TenantID == "" || c.TokenUse != "" || c.Role != "admin" {
		return "", fmt.Errorf("rule drafts outside a scoped AI run require the built-in administrator")
	}
	return c.TenantID, nil
}

const auditOutputLimit = 4 << 10

func AuditOutput(v any) any {
	encoded, err := json.Marshal(v)
	if err != nil || len(encoded) <= auditOutputLimit {
		return v
	}
	summary := map[string]any{"truncated": true, "bytes": len(encoded)}
	var list []json.RawMessage
	if json.Unmarshal(encoded, &list) == nil {
		summary["items"] = len(list)
	} else {
		var object map[string]json.RawMessage
		if json.Unmarshal(encoded, &object) == nil {
			if json.Unmarshal(object["items"], &list) == nil {
				summary["items"] = len(list)
			}
			if total, ok := object["total"]; ok {
				summary["total"] = total
			}
		}
	}
	return summary
}

func recordAudit(ctx context.Context, engine *core.Engine, tool string, input map[string]any, v any, err error) {
	c, _ := auth.ClaimsFromContext(ctx)
	traceID := fmt.Sprintf("tool_%d", time.Now().UnixNano())
	if c.RunID != "" {
		traceID = c.RunID
	}
	entry := model.AIToolCallLog{
		ID:        traceID,
		TenantID:  c.TenantID,
		Actor:     c.Username,
		Tool:      tool,
		Input:     input,
		Output:    AuditOutput(v),
		Success:   err == nil,
		CreatedAt: time.Now().UnixMilli(),
	}
	if err != nil {
		entry.Error = err.Error()
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = engine.Repo.SaveAIToolCall(auditCtx, entry)
}
