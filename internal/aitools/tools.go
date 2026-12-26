package aitools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/aioutput"
	"iot-platform/internal/auth"
	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

// Tool names exposed to both in-process Eino agents and the /mcp server.
const (
	ToolQuerySystemOverview    = "query_system_overview"
	ToolQueryDeviceLatest      = "query_device_latest"
	ToolQueryDevices           = "query_devices"
	ToolQuerySiteTopology      = "query_site_topology"
	ToolQueryInspectionSummary = "query_inspection_summary"
	ToolQueryAlarmList         = "query_alarm_list"
	ToolQueryAlarmDetail       = "query_alarm_detail"
	ToolQueryPropertyHistory   = "query_property_history"
	ToolQuerySimilarAlarms     = "query_similar_alarms"
	ToolQueryKnowledgeBase     = "query_knowledge_base"
	ToolCreateRuleDraft        = "create_rule_draft"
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

// DevicesQueryInput filters authorized devices in the current tenant.
type DevicesQueryInput struct {
	Q          string `json:"q,omitempty" jsonschema:"description=设备名称或 ID 关键词"`
	Status     string `json:"status,omitempty" jsonschema:"description=业务状态：ONLINE/OFFLINE/ALARM/SUSPECTED_OFFLINE/NEVER_SEEN"`
	ProductID  string `json:"productId,omitempty" jsonschema:"description=产品 ID"`
	Category   string `json:"category,omitempty" jsonschema:"description=消防设备品类，如 smoke_detector/water_pressure/electrical_fire"`
	SiteID     string `json:"siteId,omitempty" jsonschema:"description=单位 ID"`
	BuildingID string `json:"buildingId,omitempty" jsonschema:"description=建筑 ID"`
	Limit      int    `json:"limit,omitempty" jsonschema:"description=返回条数，默认 20，最多 50"`
}

// SiteTopologyInput is the empty argument struct for query_site_topology.
type SiteTopologyInput struct{}

// InspectionSummaryInput is the empty argument struct for query_inspection_summary.
type InspectionSummaryInput struct{}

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

// QuerySystemOverview returns counts of products, devices, alarms, rules
// and knowledge documents visible to the caller.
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

// QueryDevices returns compact summaries of authorized devices matching the
// requested filters within the caller's tenant and device scope.
func QueryDevices(ctx context.Context, engine *core.Engine, opts Options, in DevicesQueryInput) (map[string]any, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQueryDeviceLatest, opts.StrictScope)
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(in.Q)
	status := strings.ToUpper(strings.TrimSpace(in.Status))
	productID := strings.TrimSpace(in.ProductID)
	category := strings.TrimSpace(in.Category)
	siteID := strings.TrimSpace(in.SiteID)
	buildingID := strings.TrimSpace(in.BuildingID)
	limit := BoundedLimit(in.Limit, 20, 50)
	auditIn := map[string]any{"q": q, "status": status, "productId": productID, "category": category, "siteId": siteID, "buildingId": buildingID, "limit": limit}

	products, err := engine.Repo.ListProducts(ctx, tenant)
	if err != nil {
		recordAudit(ctx, engine, ToolQueryDevices, auditIn, nil, err)
		return nil, err
	}
	productByID := make(map[string]model.Product, len(products))
	for _, p := range products {
		productByID[p.ID] = p
	}

	filter := ports.DeviceFilter{
		TenantID: tenant,
		Query:    q,
		Runtime:  status,
	}
	if productID != "" || category != "" {
		filter.RestrictProducts = true
		matched := []string{}
		for _, p := range products {
			if productID != "" && p.ID != productID {
				continue
			}
			if category != "" && !strings.EqualFold(p.Category, category) {
				continue
			}
			matched = append(matched, p.ID)
		}
		if len(matched) == 0 && productID != "" && category == "" {
			matched = append(matched, productID)
		}
		filter.ProductIDs = matched
	}

	siteState, siteErr := engine.Repo.LoadSiteState(ctx, tenant)
	if siteErr != nil && (siteID != "" || buildingID != "") {
		recordAudit(ctx, engine, ToolQueryDevices, auditIn, nil, siteErr)
		return nil, siteErr
	}
	unitNames := make(map[string]string, len(siteState.Units))
	for _, u := range siteState.Units {
		unitNames[u.ID] = u.Name
	}
	buildingNames := make(map[string]string, len(siteState.Buildings))
	for _, b := range siteState.Buildings {
		buildingNames[b.ID] = b.Name
	}
	floorNames := make(map[string]string, len(siteState.Floors))
	for _, fl := range siteState.Floors {
		floorNames[fl.ID] = fl.Name
	}
	devicePoint := make(map[string]model.SitePoint, len(siteState.Points))
	siteAllowed := map[string]bool{}
	for _, p := range siteState.Points {
		if p.DeviceID == "" || !devicescope.Allowed(ctx, tenant, p.DeviceID) {
			continue
		}
		if existing, ok := devicePoint[p.DeviceID]; !ok || (existing.ComponentID != "" && p.ComponentID == "") {
			devicePoint[p.DeviceID] = p
		}
		if (siteID == "" || p.UnitID == siteID) && (buildingID == "" || p.BuildingID == buildingID) {
			siteAllowed[p.DeviceID] = true
		}
	}

	var devices []model.ManagedDevice
	var total int
	if siteID != "" || buildingID != "" {
		if len(siteAllowed) == 0 {
			devices = []model.ManagedDevice{}
		} else {
			allowedIDs := make([]string, 0, len(siteAllowed))
			for id := range siteAllowed {
				allowedIDs = append(allowedIDs, id)
			}
			slices.Sort(allowedIDs)
			filter.RestrictDevices = true
			filter.DeviceIDs = allowedIDs
			devices, total, err = engine.Repo.ListManagedDevicesFiltered(ctx, filter, limit, 0)
			if err != nil {
				recordAudit(ctx, engine, ToolQueryDevices, auditIn, nil, err)
				return nil, err
			}
		}
	} else {
		devices, total, err = engine.Repo.ListManagedDevicesFiltered(ctx, filter, limit, 0)
		if err != nil {
			recordAudit(ctx, engine, ToolQueryDevices, auditIn, nil, err)
			return nil, err
		}
	}

	ids := make([]string, 0, len(devices))
	for _, d := range devices {
		ids = append(ids, d.ID)
	}
	states := map[string]model.DeviceState{}
	if len(ids) > 0 {
		states, err = engine.Repo.GetDeviceStatesByIDs(ctx, tenant, ids)
		if err != nil {
			recordAudit(ctx, engine, ToolQueryDevices, auditIn, nil, err)
			return nil, err
		}
	}

	items := make([]map[string]any, 0, len(devices))
	for _, d := range devices {
		st := states[d.ID]
		businessStatus := st.BusinessStatus
		if businessStatus == "" {
			businessStatus = "NEVER_SEEN"
		}
		location := ""
		if pt, ok := devicePoint[d.ID]; ok {
			parts := []string{}
			if name := strings.TrimSpace(unitNames[pt.UnitID]); name != "" {
				parts = append(parts, name)
			}
			if name := strings.TrimSpace(buildingNames[pt.BuildingID]); name != "" {
				parts = append(parts, name)
			}
			if name := strings.TrimSpace(floorNames[pt.FloorID]); name != "" {
				parts = append(parts, name)
			}
			location = strings.Join(parts, " / ")
		}
		items = append(items, map[string]any{
			"deviceId":       d.ID,
			"name":           d.Name,
			"productId":      d.ProductID,
			"category":       productByID[d.ProductID].Category,
			"businessStatus": businessStatus,
			"dataStatus":     st.DataStatus,
			"gatewayId":      d.GatewayID,
			"location":       location,
			"lastSeenAt":     st.LastSeenAt,
		})
	}
	out := map[string]any{"items": items, "total": total, "limit": limit}
	recordAudit(ctx, engine, ToolQueryDevices, auditIn, out, nil)
	return out, nil
}

// QuerySiteTopology returns authorized site units, buildings, floors and
// point/device counts within the caller's tenant and device scope.
func QuerySiteTopology(ctx context.Context, engine *core.Engine, opts Options, _ SiteTopologyInput) (map[string]any, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQuerySystemOverview, opts.StrictScope)
	if err != nil {
		return nil, err
	}
	state, err := engine.Repo.LoadSiteState(ctx, tenant)
	if err != nil {
		recordAudit(ctx, engine, ToolQuerySiteTopology, map[string]any{}, nil, err)
		return nil, err
	}
	limited := devicescope.Limited(ctx)
	unitPoints, bldgPoints, floorPoints := map[string]int{}, map[string]int{}, map[string]int{}
	unitDevs, bldgDevs, floorDevs := map[string]map[string]bool{}, map[string]map[string]bool{}, map[string]map[string]bool{}
	allDevs := map[string]bool{}
	totalPoints := 0

	addDev := func(m map[string]map[string]bool, key, devID string) {
		if key == "" || devID == "" {
			return
		}
		if m[key] == nil {
			m[key] = map[string]bool{}
		}
		m[key][devID] = true
	}
	for _, p := range state.Points {
		if !devicescope.Allowed(ctx, tenant, p.DeviceID) {
			continue
		}
		totalPoints++
		if p.DeviceID != "" {
			allDevs[p.DeviceID] = true
		}
		if p.UnitID != "" {
			unitPoints[p.UnitID]++
			addDev(unitDevs, p.UnitID, p.DeviceID)
		}
		if p.BuildingID != "" {
			bldgPoints[p.BuildingID]++
			addDev(bldgDevs, p.BuildingID, p.DeviceID)
		}
		if p.FloorID != "" {
			floorPoints[p.FloorID]++
			addDev(floorDevs, p.FloorID, p.DeviceID)
		}
	}

	floorsByBuilding := map[string][]map[string]any{}
	visibleFloors := 0
	for _, fl := range state.Floors {
		if limited && floorPoints[fl.ID] == 0 {
			continue
		}
		visibleFloors++
		floorsByBuilding[fl.BuildingID] = append(floorsByBuilding[fl.BuildingID], map[string]any{
			"id":          fl.ID,
			"name":        fl.Name,
			"level":       fl.Level,
			"pointCount":  floorPoints[fl.ID],
			"deviceCount": len(floorDevs[fl.ID]),
		})
	}

	buildingsByUnit := map[string][]map[string]any{}
	visibleBuildings := 0
	for _, b := range state.Buildings {
		floors := floorsByBuilding[b.ID]
		if limited && bldgPoints[b.ID] == 0 && len(floors) == 0 {
			continue
		}
		visibleBuildings++
		if floors == nil {
			floors = []map[string]any{}
		}
		buildingsByUnit[b.UnitID] = append(buildingsByUnit[b.UnitID], map[string]any{
			"id":          b.ID,
			"name":        b.Name,
			"aboveFloors": b.AboveFloors,
			"belowFloors": b.BelowFloors,
			"pointCount":  bldgPoints[b.ID],
			"deviceCount": len(bldgDevs[b.ID]),
			"floors":      floors,
		})
	}

	units := make([]map[string]any, 0, len(state.Units))
	for _, u := range state.Units {
		buildings := buildingsByUnit[u.ID]
		if limited && unitPoints[u.ID] == 0 && len(buildings) == 0 {
			continue
		}
		if buildings == nil {
			buildings = []map[string]any{}
		}
		units = append(units, map[string]any{
			"id":            u.ID,
			"name":          u.Name,
			"code":          u.Code,
			"address":       u.Address,
			"buildingCount": len(buildings),
			"pointCount":    unitPoints[u.ID],
			"deviceCount":   len(unitDevs[u.ID]),
			"buildings":     buildings,
		})
	}

	out := map[string]any{
		"tenantId":      tenant,
		"unitCount":     len(units),
		"buildingCount": visibleBuildings,
		"floorCount":    visibleFloors,
		"pointCount":    totalPoints,
		"deviceCount":   len(allDevs),
		"units":         units,
	}
	recordAudit(ctx, engine, ToolQuerySiteTopology, map[string]any{}, out, nil)
	return out, nil
}

// QueryInspectionSummary returns the latest completed smart inspection summary
// and top high-risk findings (capped at 15) within the caller's tenant/scope.
func QueryInspectionSummary(ctx context.Context, engine *core.Engine, opts Options, _ InspectionSummaryInput) (map[string]any, error) {
	tenant, err := tenantForTool(ctx, auth.ScopeQuerySystemOverview, opts.StrictScope)
	if err != nil {
		return nil, err
	}
	if scope, ok := devicescope.FromContext(ctx); ok && (!scope.All || scope.Tenant != tenant) {
		err = errors.New("仅全量设备范围用户可查询智能巡检报告摘要")
		recordAudit(ctx, engine, ToolQueryInspectionSummary, map[string]any{}, nil, err)
		return nil, err
	}
	job, err := engine.Repo.LatestHealthInspectionSummary(ctx, tenant, "succeeded")
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			out := map[string]any{"found": false, "message": "暂无已完成的智能巡检报告"}
			recordAudit(ctx, engine, ToolQueryInspectionSummary, map[string]any{}, out, nil)
			return out, nil
		}
		recordAudit(ctx, engine, ToolQueryInspectionSummary, map[string]any{}, nil, err)
		return nil, err
	}
	const topFindingsCap = 15
	topFindings := []map[string]any{}
	if page, pageErr := engine.Repo.HealthInspectionPage(ctx, tenant, job.ID, topFindingsCap, 0); pageErr == nil {
		for _, item := range page.Report.Items {
			if strings.EqualFold(item.Severity, "INFO") {
				continue
			}
			topFindings = append(topFindings, map[string]any{
				"deviceId":         item.DeviceID,
				"deviceName":       item.DeviceName,
				"productId":        item.ProductID,
				"deviceCategory":   item.DeviceCategory,
				"buildingId":       item.BuildingID,
				"businessStatus":   item.BusinessStatus,
				"severity":         item.Severity,
				"activeAlarmCount": item.ActiveAlarmCount,
				"findings":         item.Findings,
			})
			if len(topFindings) >= topFindingsCap {
				break
			}
		}
	}
	out := map[string]any{
		"found":       true,
		"reportId":    job.ID,
		"generatedAt": job.Report.GeneratedAt,
		"summary":     job.Report.Summary,
		"counts":      job.Report.Counts,
		"aiAdvice":    job.Report.AIAdvice,
		"topFindings": topFindings,
		"warnings":    job.Report.Warnings,
	}
	recordAudit(ctx, engine, ToolQueryInspectionSummary, map[string]any{}, out, nil)
	return out, nil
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
	if c, ok := auth.ClaimsFromContext(ctx); ok && c.TokenUse == auth.TokenWorkflowMCP && c.Knowledge != nil {
		workflowID = c.Knowledge.WorkflowID
		if c.Knowledge.TopK > 0 && limit > c.Knowledge.TopK {
			limit = c.Knowledge.TopK
		}
		if minScore < c.Knowledge.MinScore {
			minScore = c.Knowledge.MinScore
		}
	}
	var productIDs, categories, tags []string
	if workflowID != "" && engine.Repo != nil {
		binding, bindErr := engine.Repo.GetWorkflowKnowledgeBinding(ctx, tenant, workflowID)
		if bindErr != nil {
			bindErr = fmt.Errorf("读取智能体知识策略失败：%w", bindErr)
			recordAudit(ctx, engine, ToolQueryKnowledgeBase, map[string]any{"question": in.Question, "workflowId": workflowID, "limit": limit, "minScore": minScore}, nil, bindErr)
			return nil, bindErr
		}
		if binding.WorkflowID != "" {
			if binding.RetrievalMode == "disabled" {
				disabledErr := errors.New("当前智能体已禁用知识库检索")
				recordAudit(ctx, engine, ToolQueryKnowledgeBase, map[string]any{"question": in.Question, "workflowId": workflowID, "limit": limit, "minScore": minScore}, nil, disabledErr)
				return nil, disabledErr
			}
			if binding.TopK > 0 && limit > binding.TopK {
				limit = binding.TopK
			}
			if minScore < binding.MinScore {
				minScore = binding.MinScore
			}
			productIDs = binding.ProductIDs
			categories = binding.Categories
			tags = binding.Tags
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
			ProductIDs: productIDs,
			Categories: categories,
			Tags:       tags,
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
	var (
		products         []model.Product
		protocols        []model.ProtocolPackage
		devices          = model.NewDeviceOverview()
		alarms           = model.NewAlarmOverview()
		rules            []model.AlarmRule
		knowledgeSummary model.KnowledgeSummary
		errMu            sync.Mutex
		firstErr         error
		wg               sync.WaitGroup
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}
	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			recordErr(fn())
		}()
	}
	if can("products") {
		run(func() error {
			var err error
			products, err = engine.Repo.ListProducts(ctx, tenant)
			return err
		})
	}
	if can("protocols") {
		run(func() error {
			var err error
			protocols, err = engine.Repo.ListProtocolPackages(ctx, tenant)
			return err
		})
	}
	if can("devices") {
		run(func() error {
			var err error
			devices, err = engine.Repo.DeviceOverviewCounts(ctx, tenant, false, nil)
			return err
		})
	}
	if can("alarms") {
		since24h := time.Now().Add(-24 * time.Hour).UnixMilli()
		run(func() error {
			var err error
			alarms, err = engine.Repo.AlarmOverviewCounts(ctx, ports.AlarmFilter{TenantID: tenant}, since24h)
			return err
		})
	}
	if can("rules") {
		run(func() error {
			var err error
			rules, err = engine.Repo.ListRules(ctx, tenant)
			return err
		})
	}
	if can("knowledge") {
		run(func() error {
			var err error
			knowledgeSummary, err = engine.Repo.KnowledgeDocSummary(ctx, tenant)
			return err
		})
	}

	componentTargets := []struct {
		name   string
		target healthChecker
	}{
		{"repository", engine.Repo},
		{"archive", engine.Archive},
		{"eventBus", engine.Bus},
		{"realtime", engine.Realtime},
		{"knowledge", engine.KB},
		{"aiWorkflow", engine.AIWorkflows},
	}
	componentResults := make([]string, len(componentTargets))
	for i, target := range componentTargets {
		wg.Add(1)
		go func(idx int, t healthChecker) {
			defer wg.Done()
			componentResults[idx] = componentHealth(ctx, t)
		}(i, target.target)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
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

	components := make(map[string]string, len(componentTargets))
	for i, target := range componentTargets {
		components[target.name] = componentResults[i]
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
		"knowledge":        map[string]any{"documents": knowledgeSummary.Documents, "indexed": knowledgeSummary.Indexed, "chunks": knowledgeSummary.Chunks},
	}
	for field, menu := range map[string]string{"products": "products", "protocolPackages": "protocols", "devices": "devices", "alarms": "alarms", "rules": "rules", "knowledge": "knowledge"} {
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
	if strict && (c.TokenUse != auth.TokenWorkflowMCP || !c.HasAudience(auth.MCPAudience) || !c.HasScope(scope)) {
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

// BuiltinToolEnabled reports whether a built-in AI tool belongs to an active
// module under engine.Plugins (returns true when no registry is installed).
func BuiltinToolEnabled(engine *core.Engine, name string) bool {
	if engine == nil || engine.Plugins == nil {
		return true
	}
	switch CanonicalName(name) {
	case ToolQuerySiteTopology:
		return engine.Plugins.Enabled("sites")
	case ToolQueryInspectionSummary:
		return engine.Plugins.Enabled("ai-inspection")
	case ToolQueryKnowledgeBase:
		return engine.Plugins.Enabled("knowledge")
	default:
		return true
	}
}

// PluginReadOnlyTools returns read-only tools registered by enabled ModulePlugins.
func PluginReadOnlyTools(engine *core.Engine) []plugin.ReadOnlyToolSpec {
	if engine == nil || engine.Plugins == nil {
		return nil
	}
	return engine.Plugins.ActiveReadOnlyTools()
}

// InvokePluginReadOnlyTool executes a plugin-contributed read-only tool through
// the same tenant, strict-scope and audit boundary as built-in tools.
func InvokePluginReadOnlyTool(ctx context.Context, engine *core.Engine, opts Options, spec plugin.ReadOnlyToolSpec, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	if _, err := tenantForTool(ctx, spec.Name, opts.StrictScope); err != nil {
		recordAudit(ctx, engine, spec.Name, args, nil, err)
		return nil, err
	}
	v, err := spec.Invoke(ctx, args)
	recordAudit(ctx, engine, spec.Name, args, v, err)
	return v, err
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
