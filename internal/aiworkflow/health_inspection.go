package aiworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iot-platform/internal/aiprompt"
	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"log/slog"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

// InspectDeviceHealth builds a deterministic health snapshot first, then asks
// the configured model for a narrative. The deterministic portion remains
// useful when AI is unavailable and prevents the model from inventing device
// counts or last-seen times.
func (e *Service) InspectDeviceHealth(ctx context.Context, tenantID string) (model.DeviceHealthReport, error) {
	return e.InspectDeviceHealthFromCheckpoint(ctx, tenantID, model.InspectionScope{}, nil, nil)
}

// InspectDeviceHealthFromCheckpoint resumes the advice stage after a durable snapshot.
// Authorization runs again for the identity performing the recovery.
func (e *Service) InspectDeviceHealthFromCheckpoint(ctx context.Context, tenantID string, scope model.InspectionScope, snapshot *model.DeviceHealthReport, save func(model.DeviceHealthReport) error) (model.DeviceHealthReport, error) {
	ctx, err := e.authorize(ctx, tenantID, WorkflowHealthInspection)
	if err != nil {
		return model.DeviceHealthReport{}, err
	}
	var report model.DeviceHealthReport
	if snapshot != nil {
		report = *snapshot
		if report.TenantID != tenantID {
			return model.DeviceHealthReport{}, fmt.Errorf("巡检快照租户不匹配")
		}
	} else {
		report, err = e.scanHealth(ctx, plugin.InspectionRequest{TenantID: tenantID, SiteID: scope.SiteID, BuildingID: scope.BuildingID, DeviceCategory: scope.DeviceCategory, Checkers: scope.Checkers}, nil)
		if err != nil {
			return report, err
		}
		if save != nil {
			if err = save(report); err != nil {
				return model.DeviceHealthReport{}, err
			}
		}
	}
	return e.inspectHealthAdvice(ctx, tenantID, report)
}

func (e *Service) scanHealth(ctx context.Context, req plugin.InspectionRequest, collect *[]plugin.InspectionFinding) (model.DeviceHealthReport, error) {
	tenantID := req.TenantID
	if req.Now == 0 {
		req.Now = e.engine.Clock.Now().UnixMilli()
	}
	now := req.Now
	report := model.DeviceHealthReport{TenantID: tenantID, GeneratedAt: now, Scope: model.InspectionScope{SiteID: req.SiteID, BuildingID: req.BuildingID, DeviceCategory: req.DeviceCategory, Checkers: req.Checkers}}
	reg := e.Plugins
	if reg == nil {
		reg = plugin.NewRegistry(nil)
		RegisterDefaultPlugins(reg, e.engine)
	}
	var checkers []plugin.InspectionChecker
	telemetry, communication := false, false
	for _, c := range reg.ActiveInspectionCheckers() {
		if len(req.Checkers) > 0 && !slices.Contains(req.Checkers, c.ID()) {
			continue
		}
		checkers = append(checkers, c)
		report.Checks = append(report.Checks, model.PluginResult{ID: c.ID(), Name: c.Name(), Status: "ok"})
		telemetry = telemetry || c.ID() == "sensor_stuck" || c.ID() == "degradation_trend"
		communication = communication || c.ID() == "offline_comm"
	}
	if len(req.Checkers) > 0 && len(checkers) != len(req.Checkers) {
		return report, fmt.Errorf("巡检项不存在、重复或已停用")
	}
	includeBaseline := len(req.Checkers) == 0 || communication
	devicePoints := map[string][]model.SitePoint{}
	targeted := req.SiteID != "" || req.BuildingID != "" || req.DeviceCategory != ""
	if reg.Enabled("sites") {
		state, err := e.engine.Repo.LoadSiteState(ctx, tenantID)
		if err != nil {
			return report, err
		}
		for _, p := range state.Points {
			if p.DeviceID == "" {
				continue
			}
			devicePoints[p.DeviceID] = append(devicePoints[p.DeviceID], p)
		}
	} else if req.SiteID != "" || req.BuildingID != "" {
		return report, fmt.Errorf("单位建筑模块已停用")
	}
	matchDevicePoint := func(points []model.SitePoint) (model.SitePoint, bool) {
		var fallback model.SitePoint
		matched := false
		for _, p := range points {
			if req.SiteID != "" && p.UnitID != req.SiteID {
				continue
			}
			if req.BuildingID != "" && p.BuildingID != req.BuildingID {
				continue
			}
			if p.ComponentID == "" {
				return p, true
			}
			if !matched {
				fallback, matched = p, true
			}
		}
		if matched {
			return fallback, true
		}
		return model.SitePoint{}, req.SiteID == "" && req.BuildingID == ""
	}
	activeAlarms := map[string]int{}
	criticalAlarms := map[string]int{}
	if err := e.engine.Repo.EachAlarm(ctx, ports.AlarmFilter{TenantID: tenantID, Status: "ACTIVE", Summary: true}, func(a model.Alarm) error {
		activeAlarms[a.DeviceID]++
		if strings.EqualFold(strings.TrimSpace(a.AlarmLevel), "CRITICAL") {
			criticalAlarms[a.DeviceID]++
		}
		return nil
	}); err != nil {
		return report, err
	}
	items := []model.DeviceHealthItem{}
	alarmCount := 0
	seen := map[string]bool{}
	deviceRole := map[string]string{}
	deviceGateway := map[string]string{}
	highFindingCount := map[string]int{}
	nonOfflineHighCount := map[string]int{}
	for offset := 0; ; offset += inspectionPageSize {
		devices, _, err := e.engine.Repo.ListManagedDevicesFiltered(ctx, ports.DeviceFilter{TenantID: tenantID}, inspectionPageSize, offset)
		if err != nil {
			return report, err
		}
		if len(devices) == 0 {
			break
		}
		productIDs := make([]string, 0, len(devices))
		seenProduct := make(map[string]struct{}, len(devices))
		for _, d := range devices {
			if d.ProductID == "" {
				continue
			}
			if _, ok := seenProduct[d.ProductID]; !ok {
				seenProduct[d.ProductID] = struct{}{}
				productIDs = append(productIDs, d.ProductID)
			}
		}
		products, err := e.engine.Repo.GetProductsByIDs(ctx, tenantID, productIDs)
		if err != nil {
			return report, err
		}
		ids := make([]string, 0, len(devices))
		req.Page = make([]plugin.InspectionDevice, 0, len(devices))
		for _, d := range devices {
			loc, locOK := matchDevicePoint(devicePoints[d.ID])
			prod := products[d.ProductID]
			if seen[d.ID] || !locOK || req.DeviceCategory != "" && !strings.EqualFold(req.DeviceCategory, prod.Category) {
				continue
			}
			seen[d.ID] = true
			ids = append(ids, d.ID)
			req.Page = append(req.Page, plugin.InspectionDevice{Device: d, Product: prod, BuildingID: loc.BuildingID})
		}
		if len(ids) == 0 {
			if len(devices) < inspectionPageSize {
				break
			}
			continue
		}
		states, err := e.engine.Repo.GetDeviceStatesByIDs(ctx, tenantID, ids)
		if err != nil {
			return report, err
		}
		samples, sampleErr := e.engine.Repo.InspectionSamples(ctx, tenantID, ids, now, telemetry, communication)
		signals := map[string][]model.DeviceSignal{}
		if e.engine.DeviceSignals != nil && len(req.Checkers) == 0 {
			list, err := e.engine.DeviceSignals.ListDeviceSignals(ctx, tenantID, ids, 5000)
			if err != nil {
				return report, err
			}
			for _, s := range list {
				signals[s.DeviceID] = append(signals[s.DeviceID], s)
			}
		}
		index := map[string]int{}
		for i := range req.Page {
			entry := &req.Page[i]
			d := entry.Device
			entry.State, entry.HasState = states[d.ID]
			entry.Samples = samples[d.ID]
			var item model.DeviceHealthItem
			if includeBaseline {
				item = withSignals(healthItem(d.ID, d.Name, d.ProductID, entry.State, activeAlarms[d.ID], now), signals[d.ID])
			} else {
				item = neutralHealthItem(d.ID, d.Name, d.ProductID, entry.State, activeAlarms[d.ID])
			}
			item.BuildingID = entry.BuildingID
			item.DeviceCategory = entry.Product.Category
			item.GatewayID = strings.TrimSpace(d.GatewayID)
			deviceRole[d.ID] = strings.ToUpper(strings.TrimSpace(d.DeviceRole))
			deviceGateway[d.ID] = item.GatewayID
			alarmCount += item.ActiveAlarmCount
			index[d.ID] = len(items)
			items = append(items, item)
		}
		for i, c := range checkers {
			result := &report.Checks[i]
			var findings []plugin.InspectionFinding
			var checkErr error
			if sampleErr != nil && (c.ID() == "offline_comm" || c.ID() == "sensor_stuck" || c.ID() == "degradation_trend") {
				checkErr = sampleErr
			} else {
				findings, checkErr = c.Check(ctx, req)
			}
			if checkErr != nil {
				if ctx.Err() != nil {
					return report, ctx.Err()
				}
				if result.Status != "failed" {
					result.Status = "failed"
					result.Error = "检查执行失败，部分设备未覆盖"
					if errors.Is(checkErr, context.DeadlineExceeded) {
						result.Error = "检查超时，部分设备未覆盖"
					}
					if sampleErr != nil && c.ID() != "alarm_noise" {
						result.Error = "遥测或通信记录读取失败"
					}
					report.Warnings = append(report.Warnings, c.Name()+"："+result.Error)
				}
				continue
			}
			for _, f := range findings {
				idx, ok := index[f.DeviceID]
				if !ok {
					continue
				}
				item := &items[idx]
				result.Count++
				f.BuildingID = item.BuildingID
				f.DeviceCategory = item.DeviceCategory
				f.ProductID = item.ProductID
				if collect != nil {
					*collect = append(*collect, f)
				}
				if item.Severity == "INFO" {
					item.Findings = nil
				}
				if f.Severity == "HIGH" || f.Severity == "CRITICAL" {
					highFindingCount[f.DeviceID]++
					if f.Category != "offline_comm" {
						nonOfflineHighCount[f.DeviceID]++
					}
				}
				if inspectionSeverityRank[f.Severity] < inspectionSeverityRank[item.Severity] {
					item.Severity = f.Severity
				}
				item.Findings = append(item.Findings, fmt.Sprintf("[%s] %s", c.ID(), f.Summary))
				item.Evidence = append(item.Evidence, map[string]any{"checkerId": c.ID(), "category": f.Category, "data": f.Evidence})
			}
		}
		if len(devices) < inspectionPageSize {
			break
		}
	}
	if !targeted && includeBaseline {
		if err := e.scanUnregisteredHealthDevices(ctx, tenantID, now, seen, activeAlarms, &items, &alarmCount); err != nil {
			return report, err
		}
	}
	var cascadeDowngraded map[string]bool
	if includeBaseline {
		cascadeDowngraded = applyGatewayOfflineCascade(items, deviceRole, deviceGateway, nonOfflineHighCount)
	}
	for i := range items {
		id := items[i].DeviceID
		if (includeBaseline && criticalAlarms[id] > 0) || (!cascadeDowngraded[id] && highFindingCount[id] >= 2) {
			items[i].Severity = "CRITICAL"
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if inspectionSeverityRank[items[i].Severity] != inspectionSeverityRank[items[j].Severity] {
			return inspectionSeverityRank[items[i].Severity] < inspectionSeverityRank[items[j].Severity]
		}
		return items[i].DeviceID < items[j].DeviceID
	})
	counts := summarizeInspectionCounts(items, alarmCount)
	if scope, ok := devicescope.FromContext(ctx); collect == nil && (!ok || scope.All && scope.Tenant == tenantID) {
		e.markRepeatedFindings(ctx, tenantID, report.Scope, items, counts)
	}
	report.Counts, report.Items = counts, items
	report.Summary = fmt.Sprintf("共检查 %d 个设备，%d 个未发现异常，%d 个需要关注，%d 个离线或疑似离线。", counts["total"], counts["healthy"], counts["attention"], counts["offline"])
	if len(report.Warnings) > 0 {
		report.Summary = fmt.Sprintf("巡检不完整，%d 个设备中已发现 %d 个需要关注，其余设备仍需复查。", len(items), counts["attention"])
		counts["unchecked"] = counts["healthy"]
		counts["healthy"] = 0
		for i := range items {
			if items[i].Severity == "INFO" {
				items[i].Findings = []string{"部分检查未完成，需复查"}
			}
		}
	}
	return report, nil
}

var inspectionSeverityRank = map[string]int{"CRITICAL": 0, "HIGH": 1, "MEDIUM": 2, "LOW": 3, "INFO": 4}

func (e *Service) scanUnregisteredHealthDevices(ctx context.Context, tenantID string, now int64, seen map[string]bool, activeAlarms map[string]int, items *[]model.DeviceHealthItem, alarmCount *int) error {
	for offset := 0; ; offset += inspectionPageSize {
		states, _, err := e.engine.Repo.ListUnregisteredDeviceStatesPage(ctx, tenantID, inspectionPageSize, offset)
		if err != nil {
			return err
		}
		for _, st := range states {
			if seen[st.DeviceID] {
				continue
			}
			seen[st.DeviceID] = true
			*alarmCount += activeAlarms[st.DeviceID]
			*items = append(*items, healthItem(st.DeviceID, st.DeviceID, st.ProductID, st, activeAlarms[st.DeviceID], now))
		}
		if len(states) < inspectionPageSize {
			return nil
		}
	}
}

// applyGatewayOfflineCascade detects gateway-to-child offline cascade and elevates gateway risk.
func applyGatewayOfflineCascade(items []model.DeviceHealthItem, deviceRole, deviceGateway map[string]string, nonOfflineHighCount map[string]int) map[string]bool {
	downgraded := map[string]bool{}
	itemByID := make(map[string]int, len(items))
	offlineGateways := map[string]bool{}
	for i := range items {
		itemByID[items[i].DeviceID] = i
		if deviceRole[items[i].DeviceID] == "GATEWAY" && isOfflineStatus(items[i].BusinessStatus) {
			offlineGateways[items[i].DeviceID] = true
		}
	}
	affectedChildren := map[string]int{}
	for i := range items {
		id := items[i].DeviceID
		gwID := deviceGateway[id]
		if gwID == "" || !offlineGateways[gwID] || !isOfflineStatus(items[i].BusinessStatus) {
			continue
		}
		affectedChildren[gwID]++
		items[i].Findings = append(items[i].Findings, "所属主设备离线（级联影响）")
		items[i].Evidence = append(items[i].Evidence, map[string]any{"category": "gateway_cascade", "gatewayId": gwID})
		if items[i].ActiveAlarmCount == 0 && nonOfflineHighCount[id] == 0 && items[i].Severity == "HIGH" {
			items[i].Severity = "LOW"
			downgraded[id] = true
		}
	}
	for gwID, n := range affectedChildren {
		idx, ok := itemByID[gwID]
		if !ok || n <= 0 {
			continue
		}
		items[idx].Findings = append(items[idx].Findings, fmt.Sprintf("影响 %d 台子设备离线", n))
		items[idx].Evidence = append(items[idx].Evidence, map[string]any{"category": "gateway_cascade", "affectedChildren": n})
		if n >= 3 {
			items[idx].Severity = "CRITICAL"
		} else if inspectionSeverityRank["HIGH"] < inspectionSeverityRank[items[idx].Severity] {
			items[idx].Severity = "HIGH"
		}
	}
	return downgraded
}

func isOfflineStatus(status string) bool {
	return status == "OFFLINE" || status == "SUSPECTED_OFFLINE"
}

func summarizeInspectionCounts(items []model.DeviceHealthItem, alarmCount int) map[string]int {
	counts := map[string]int{"total": len(items), "healthy": 0, "attention": 0, "critical": 0, "offline": 0, "activeAlarms": alarmCount}
	for _, item := range items {
		counts[strings.ToUpper(item.Severity)]++
		if item.Severity == "INFO" {
			counts["healthy"]++
		} else {
			counts["attention"]++
		}
		if item.Severity == "CRITICAL" {
			counts["critical"]++
		}
		if isOfflineStatus(item.BusinessStatus) {
			counts["offline"]++
		}
	}
	return counts
}

// markRepeatedFindings compares with the previous succeeded tenant-wide report of identical scope.
func (e *Service) markRepeatedFindings(ctx context.Context, tenantID string, scope model.InspectionScope, items []model.DeviceHealthItem, counts map[string]int) {
	prev, err := e.engine.Repo.LatestHealthInspectionSummary(ctx, tenantID, "succeeded")
	if err != nil || !reflect.DeepEqual(prev.Report.Scope, scope) {
		return
	}
	byID := map[string]int{}
	for i, item := range items {
		if item.Severity != "INFO" {
			byID[item.DeviceID] = i
		}
	}
	for offset := 0; len(byID) > 0; offset += 500 {
		page, err := e.engine.Repo.HealthInspectionPage(ctx, tenantID, prev.ID, 500, offset)
		if err != nil {
			return
		}
		for _, old := range page.Report.Items {
			idx, ok := byID[old.DeviceID]
			if !ok || old.Severity == "INFO" {
				continue
			}
			delete(byID, old.DeviceID)
			oldKeys := make(map[string]bool, len(old.Findings))
			for _, prevFinding := range old.Findings {
				oldKeys[normalizeFindingKey(prevFinding)] = true
			}
			for _, finding := range items[idx].Findings {
				if oldKeys[normalizeFindingKey(finding)] {
					items[idx].RepeatedFindings = append(items[idx].RepeatedFindings, finding)
				}
			}
			if len(items[idx].RepeatedFindings) > 0 {
				counts["repeated"]++
			}
		}
		if len(page.Report.Items) < 500 {
			return
		}
	}
}
func (e *Service) inspectHealthAdvice(ctx context.Context, tenantID string, report model.DeviceHealthReport) (model.DeviceHealthReport, error) {
	now, counts, items := report.GeneratedAt, report.Counts, report.Items
	if e.AIWorkflowsReady() {
		prompt := buildInspectionPrompt(now, report)
		tools := []string{"query_knowledge_base"}
		if report.Scope.SiteID == "" && report.Scope.BuildingID == "" && report.Scope.DeviceCategory == "" && len(report.Scope.Checkers) == 0 {
			tools = append(tools, "query_system_overview", "query_device_latest", "query_alarm_list", "query_property_history")
		}
		result, adviceErr := e.runBusinessWorkflow(ctx, tenantID, WorkflowHealthInspection, aiprompt.HealthInspectionVersion, prompt, inspectionRetrievalQuery(items), tools, 4096)
		if adviceErr != nil {
			slog.WarnContext(ctx, "health inspection AI advice failed", "tenantId", tenantID, "error", adviceErr)
			report.Warnings = append(report.Warnings, "AI 巡检建议生成失败："+ports.PublicAIError(adviceErr))
		} else {
			report.AIAdvice = result.Answer
		}
	} else {
		report.Warnings = append(report.Warnings, "AI 巡检建议未生成："+ErrAIWorkflowsUnavailable.Error())
	}
	e.engine.RecordAudit(ctx, model.AuditLog{TenantID: tenantID, Actor: "ai-health-inspection", Action: "ai.health-inspection", TargetType: "device-health", TargetID: fmt.Sprintf("inspection_%d", now), Details: map[string]any{"counts": counts, "success": true}, CreatedAt: now})
	return report, nil
}

func neutralHealthItem(deviceID, deviceName, productID string, state model.DeviceState, activeAlarmCount int) model.DeviceHealthItem {
	status := strings.ToUpper(strings.TrimSpace(state.BusinessStatus))
	if status == "" {
		status = "NEVER_SEEN"
	}
	return model.DeviceHealthItem{
		DeviceID:         deviceID,
		DeviceName:       deviceName,
		ProductID:        productID,
		BusinessStatus:   status,
		DataStatus:       state.DataStatus,
		LastSeenAt:       state.LastSeenAt,
		ActiveAlarmCount: activeAlarmCount,
		Severity:         "INFO",
		Findings:         []string{"最近状态正常"},
	}
}

// normalizeFindingKey collapses standalone numeric values (integers/decimals)
// into '#' so persistent defects with changing measurements (e.g. battery
// 18.5% -> 15.2% or 3 -> 4 alarms) still match across consecutive runs without
// conflating distinct properties like temp1 vs temp2.
func normalizeFindingKey(finding string) string {
	runes := []rune(strings.TrimSpace(finding))
	var b strings.Builder
	b.Grow(len(finding))
	isIdentChar := func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
	}
	isDigit := func(r rune) bool {
		return r >= '0' && r <= '9'
	}
	for i := 0; i < len(runes); {
		r := runes[i]
		prevIsIdent := i > 0 && isIdentChar(runes[i-1])
		startsNumber := !prevIsIdent && (isDigit(r) || (r == '-' && i+1 < len(runes) && isDigit(runes[i+1])))
		if !startsNumber {
			b.WriteRune(r)
			i++
			continue
		}
		if r == '-' {
			i++
		}
		for i < len(runes) && isDigit(runes[i]) {
			i++
		}
		if i+1 < len(runes) && runes[i] == '.' && isDigit(runes[i+1]) {
			i++
			for i < len(runes) && isDigit(runes[i]) {
				i++
			}
		}
		b.WriteByte('#')
	}
	return b.String()
}

func healthItem(deviceID, deviceName, productID string, state model.DeviceState, activeAlarmCount int, now int64) model.DeviceHealthItem {
	status := strings.ToUpper(strings.TrimSpace(state.BusinessStatus))
	if status == "" {
		status = "NEVER_SEEN"
	}
	severity := "INFO"
	findings := []string{}
	if status == "OFFLINE" || status == "SUSPECTED_OFFLINE" {
		severity = "HIGH"
		findings = append(findings, "设备已离线或疑似离线")
	}
	if state.LastSeenAt == 0 {
		severity = "HIGH"
		findings = append(findings, "设备尚未收到有效上报")
	} else if now-state.LastSeenAt > 24*time.Hour.Milliseconds() && severity == "INFO" {
		severity = "MEDIUM"
		findings = append(findings, "超过 24 小时未上报")
	}
	if activeAlarmCount > 0 {
		if severity == "INFO" || severity == "MEDIUM" {
			severity = "HIGH"
		}
		findings = append(findings, fmt.Sprintf("存在 %d 条活动告警", activeAlarmCount))
	}
	if len(findings) == 0 {
		findings = append(findings, "最近状态正常")
	}
	return model.DeviceHealthItem{DeviceID: deviceID, DeviceName: deviceName, ProductID: productID, BusinessStatus: status, DataStatus: state.DataStatus, LastSeenAt: state.LastSeenAt, ActiveAlarmCount: activeAlarmCount, Severity: severity, Findings: findings}
}

// withSignals adds a device's health signals to its findings; a healthy
// device with signals needs attention.
func withSignals(item model.DeviceHealthItem, signals []model.DeviceSignal) model.DeviceHealthItem {
	if len(signals) == 0 {
		return item
	}
	if item.Severity == "INFO" {
		item.Severity = "MEDIUM"
		item.Findings = item.Findings[:0]
	}
	for _, s := range signals {
		finding := "健康信号：" + core.SignalTypeNames[s.SignalType]
		if s.Property != "" {
			finding += "（" + s.Property + "）"
		}
		item.Findings = append(item.Findings, finding)
	}
	return item
}

// inspectionPageSize is how many devices or states one inspection query reads.
const inspectionPageSize = 500

// inspectionPromptLimit caps how many devices are written into the model
// prompt: a large tenant would otherwise exceed the model's context window.
const inspectionPromptLimit = 40

// inspectionPromptSnapshot keeps the most severe devices (items are sorted by
// severity) and replaces healthy and overflow devices by counts. The full
// report returned to the page is unchanged.
// inspectionRetrievalQuery asks for maintenance guidance on the products and
// findings that need attention, not for the snapshot itself.
func inspectionRetrievalQuery(items []model.DeviceHealthItem) string {
	var terms []string
	for _, item := range items {
		if item.Severity == "INFO" {
			continue
		}
		terms = append(terms, item.ProductID)
		terms = append(terms, item.Findings...)
	}
	return retrievalQuery("设备巡检 维护保养 故障处置", terms)
}

func inspectionPromptSnapshotWithLimit(now int64, counts map[string]int, items []model.DeviceHealthItem, limit int) map[string]any {
	selected := []model.DeviceHealthItem{}
	omitted := 0
	byBuilding, byCategory := map[string]int{}, map[string]int{}
	byProduct := map[string]int{}
	bySeverity := map[string]int{}
	byChecker := map[string]int{}
	for _, item := range items {
		bySeverity[item.Severity]++
		if item.Severity == "INFO" {
			continue
		}
		if item.ProductID != "" {
			byProduct[item.ProductID]++
		}
		if item.BuildingID != "" {
			byBuilding[item.BuildingID]++
		}
		if item.DeviceCategory != "" {
			byCategory[item.DeviceCategory]++
		}
		for _, f := range item.Findings {
			if strings.HasPrefix(f, "[") {
				if end := strings.Index(f, "]"); end > 1 {
					byChecker[f[1:end]]++
				}
			}
		}
		if len(selected) >= limit {
			omitted++
			continue
		}
		selected = append(selected, item)
	}
	snapshot := map[string]any{
		"generatedAt":         now,
		"counts":              counts,
		"fullFleetBySeverity": bySeverity,
		"attentionByBuilding": byBuilding, "attentionByCategory": byCategory,
		"attentionByProduct":      byProduct,
		"attentionByChecker":      byChecker,
		"devicesNeedingAttention": selected,
	}
	if omitted > 0 {
		snapshot["omittedAttentionDevices"] = omitted
		snapshot["note"] = fmt.Sprintf("全量统计（fullFleetBySeverity/attentionByProduct/attentionByChecker）已覆盖全部设备；devicesNeedingAttention 按严重度列出前 %d 台代表性设备，另有 %d 台需关注设备已纳入全量分组统计。", limit, omitted)
	}
	return snapshot
}

// buildInspectionPrompt fits the health snapshot within the AI input budget
// (leaving room for retrieved knowledge evidence) by shrinking the detailed
// device list while preserving full-fleet aggregate counts.
func buildInspectionPrompt(now int64, report model.DeviceHealthReport) string {
	const maxPromptBytes = 22 << 10
	const maxPromptUnits = 15000
	for limit := inspectionPromptLimit; ; {
		summary := inspectionPromptSnapshotWithLimit(now, report.Counts, report.Items, limit)
		summary["checks"], summary["scope"], summary["warnings"] = report.Checks, report.Scope, report.Warnings
		payload, _ := json.Marshal(summary)
		prompt := aiprompt.HealthInspection(payload)
		if limit == 0 || core.WithinAIInputBudget(prompt, maxPromptBytes, maxPromptUnits) {
			return prompt
		}
		next := limit / 2
		if next == limit {
			next = limit - 1
		}
		limit = next
	}
}
