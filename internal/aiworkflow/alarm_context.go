package aiworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iot-platform/internal/core"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

// Alarm analysis context: one block per source, each with its own byte budget
// so a large block cannot crowd out the others. The total stays well below
// the 30 KiB workflow input limit, leaving room for the instructions and
// knowledge evidence.
const (
	alarmContextSiteWindowMs  = 2 * 60 * 60 * 1000
	alarmContextHistoryWindow = 90 * 24 * time.Hour
	alarmContextHistoryScan   = 2000
	alarmContextSiteAlarms    = 20
	alarmContextSimilarAlarms = 20
)

var alarmContextBudgets = map[string]int{
	"alarm":              4 << 10,
	"device":             1536,
	"propertyHistory":    8 << 10,
	"location":           512,
	"siteAlarms":         2560,
	"rule":               1536,
	"dispositionHistory": 1 << 10,
	"similarAlarms":      2560,
	"deviceSignals":      1 << 10,
	"domainEvidence":     4 << 10,
}

// alarmContextOrder is the order of the blocks in the prompt.
var alarmContextOrder = []string{"alarm", "device", "propertyHistory", "location", "siteAlarms", "rule", "domainEvidence", "dispositionHistory", "similarAlarms", "deviceSignals"}

// alarmContext is the verified data an alarm analysis is given.
type alarmContext struct {
	blocks    map[string]any
	providers []model.PluginResult
	// omitted names blocks dropped or shortened to fit their budget.
	omitted []string
	// symptoms are short facts, such as "温度 85℃ 持续上升", used to search
	// the knowledge base.
	symptoms []string
}

// buildAlarmContext gathers the analysis context of alarm. Reads go through
// the request's scoped repository, so neighbouring alarms only include devices
// the requester may see. A failed optional read leaves its block out.
func (e *Service) buildAlarmContext(ctx context.Context, alarm model.Alarm) alarmContext {
	c := alarmContext{blocks: map[string]any{}}
	c.blocks["alarm"] = alarmSummary(alarm, true)
	var product *model.Product
	if device, err := e.engine.Repo.GetManagedDevice(ctx, alarm.TenantID, alarm.DeviceID); err == nil {
		block := map[string]any{"id": device.ID, "name": device.Name, "productId": device.ProductID, "deviceRole": device.DeviceRole, "status": device.Status}
		if device.GatewayID != "" {
			block["gatewayId"] = device.GatewayID
		}
		if len(device.Tags) > 0 {
			block["tags"] = device.Tags
		}
		if p, err := e.engine.Repo.GetProduct(ctx, alarm.TenantID, device.ProductID); err == nil {
			product = &p
			block["productName"], block["category"] = p.Name, p.Category
		}
		c.blocks["device"] = block
	}
	var ruleFields []string
	if rule, ok := e.engine.RuleByID(ctx, alarm.TenantID, alarm.RuleID); ok && alarm.RuleID != "" {
		for _, condition := range rule.Conditions {
			ruleFields = append(ruleFields, condition.Field)
		}
		block := map[string]any{"id": rule.ID, "name": rule.Name, "alarmType": rule.AlarmType, "level": rule.Level, "match": rule.Match, "conditions": rule.Conditions}
		if rule.Description != "" {
			block["description"] = rule.Description
		}
		if len(rule.Recovery) > 0 {
			block["recovery"] = rule.Recovery
		}
		if rule.Expression != "" {
			block["expression"] = rule.Expression
		}
		if rule.DurationSeconds > 0 {
			block["durationSeconds"] = rule.DurationSeconds
		}
		c.blocks["rule"] = block
	}
	var (
		history        []map[string]any
		siteAlarms     map[string]any
		dispositions   map[string]any
		similarItems   []map[string]any
		hasSimilar     bool
		signals        []map[string]any
		domainEvidence []plugin.EvidenceBlock
		providers      []model.PluginResult
	)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		history = e.alarmPropertyHistory(ctx, alarm, product, ruleFields)
	}()
	if alarm.Location != nil {
		c.blocks["location"] = alarm.Location
		wg.Add(1)
		go func() {
			defer wg.Done()
			siteAlarms = e.alarmsNearby(ctx, alarm)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		dispositions = e.alarmDispositionHistory(ctx, alarm)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		if similar, err := e.engine.Repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: alarm.TenantID, DeviceID: alarm.DeviceID, AlarmType: alarm.AlarmType, Summary: true, Limit: alarmContextSimilarAlarms + 1}); err == nil {
			items := []map[string]any{}
			for _, item := range similar {
				if item.ID != alarm.ID && item.AlarmType == alarm.AlarmType && len(items) < alarmContextSimilarAlarms {
					items = append(items, alarmSummary(item, false))
				}
			}
			similarItems, hasSimilar = items, true
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		signals = e.deviceSignalsContext(ctx, alarm.TenantID, alarm.DeviceID)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		domainEvidence, providers = e.collectDomainEvidence(ctx, alarm, product)
	}()
	wg.Wait()

	if len(history) > 0 {
		c.blocks["propertyHistory"] = history
		c.symptoms = alarmSymptoms(history)
	}
	if siteAlarms != nil {
		c.blocks["siteAlarms"] = siteAlarms
	}
	if dispositions != nil {
		c.blocks["dispositionHistory"] = dispositions
	}
	if hasSimilar {
		c.blocks["similarAlarms"] = similarItems
	}
	if signals != nil {
		c.blocks["deviceSignals"] = signals
	}
	c.providers = providers
	if len(domainEvidence) > 0 {
		c.blocks["domainEvidence"] = domainEvidence
	}
	c.fitBudgets()
	return c
}

type diagnosisProductKey struct{}
type diagnosisAlarmKey struct{}

func withDiagnosisProduct(ctx context.Context, product *model.Product) context.Context {
	if product == nil {
		return ctx
	}
	return context.WithValue(ctx, diagnosisProductKey{}, product)
}

func diagnosisProductFrom(ctx context.Context, productID string) (*model.Product, bool) {
	p, ok := ctx.Value(diagnosisProductKey{}).(*model.Product)
	return p, ok && p != nil && p.ID == productID
}

func withDiagnosisAlarm(ctx context.Context, alarm *model.Alarm) context.Context {
	if alarm == nil {
		return ctx
	}
	return context.WithValue(ctx, diagnosisAlarmKey{}, alarm)
}

func diagnosisAlarmFrom(ctx context.Context, alarmID string) (*model.Alarm, bool) {
	a, ok := ctx.Value(diagnosisAlarmKey{}).(*model.Alarm)
	return a, ok && a != nil && a.ID == alarmID
}

func (e *Service) collectDomainEvidence(ctx context.Context, alarm model.Alarm, product *model.Product) ([]plugin.EvidenceBlock, []model.PluginResult) {
	ctx = withDiagnosisAlarm(withDiagnosisProduct(ctx, product), &alarm)
	var providers []plugin.DiagnosisProvider
	if e.Plugins != nil {
		providers = e.Plugins.ActiveDiagnosisProviders()
	} else {
		providers = defaultDiagnosisProviders(e.engine)
	}
	req := plugin.DiagnosisRequest{
		TenantID:    alarm.TenantID,
		AlarmID:     alarm.ID,
		DeviceID:    alarm.DeviceID,
		AlarmType:   alarm.AlarmType,
		AlarmLevel:  alarm.AlarmLevel,
		TriggeredAt: alarm.LastTriggeredAt,
		Details:     alarm.Details,
	}
	if alarm.Location != nil {
		req.SiteID = alarm.Location.UnitID
		req.BuildingID = alarm.Location.BuildingID
		req.FloorID = alarm.Location.FloorID
	}
	if product != nil {
		req.ProductID = product.ID
		req.DeviceCategory = product.Category
		req.Metadata = product.Metadata
	}
	matched := make([]plugin.DiagnosisProvider, 0, len(providers))
	for _, provider := range providers {
		if provider.Match(req) {
			matched = append(matched, provider)
		}
	}
	statuses := make([]model.PluginResult, len(matched))
	results := make([]plugin.EvidenceBlock, len(matched))
	var wg sync.WaitGroup
	for i, provider := range matched {
		wg.Add(1)
		go func(idx int, p plugin.DiagnosisProvider) {
			defer wg.Done()
			pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			block, err := p.Collect(pCtx, req)
			statuses[idx] = model.PluginResult{ID: p.ID(), Name: p.Name(), Status: "empty"}
			if err != nil {
				statuses[idx].Status = "failed"
				statuses[idx].Error = "读取证据失败"
				if errors.Is(err, context.DeadlineExceeded) {
					statuses[idx].Error = "读取证据超时"
				}
				return
			}
			if block.Key == "" || block.Data == nil {
				return
			}
			statuses[idx].Status = "ok"
			statuses[idx].Count = 1
			results[idx] = block
		}(i, provider)
	}
	wg.Wait()
	out := make([]plugin.EvidenceBlock, 0, len(matched))
	for _, block := range results {
		if block.Key != "" && block.Data != nil {
			out = append(out, block)
		}
	}
	return out, statuses
}

// payload returns the context blocks in prompt order.
func (c alarmContext) payload() []map[string]any {
	out := []map[string]any{}
	for _, name := range alarmContextOrder {
		if block, ok := c.blocks[name]; ok {
			out = append(out, map[string]any{"contextType": name, "data": block})
		}
	}
	if len(c.omitted) > 0 {
		out = append(out, map[string]any{"contextType": "omitted", "data": "以下数据超出长度预算已截断或省略：" + strings.Join(c.omitted, "、")})
	}
	return out
}

// fitBudgets shortens list blocks from the end and drops any other block that
// exceeds its budget.
func (c *alarmContext) fitBudgets() {
	for _, name := range alarmContextOrder {
		block, ok := c.blocks[name]
		if !ok {
			continue
		}
		budget := alarmContextBudgets[name]
		if jsonSize(block) <= budget {
			continue
		}
		c.omitted = append(c.omitted, name)
		switch list := block.(type) {
		case []plugin.EvidenceBlock:
			// Water-filling budget allocation: smaller blocks keep their exact
			// size and remaining budget flows to larger blocks before trimming.
			sizes := make([]int, len(list))
			for i, b := range list {
				sizes[i] = jsonSize(b)
			}
			alloc := waterFillBudgets(sizes, max(0, budget-(len(list)+1)))
			kept := list[:0]
			for i, b := range list {
				blockBudget := alloc[i]
				if data, ok := b.Data.(map[string]any); ok && jsonSize(b) > blockBudget {
					for _, key := range []string{"thingModelProperties", "recentCases", "peers", "points"} {
						entries, _ := data[key].([]map[string]any)
						for len(entries) > 0 && jsonSize(b) > blockBudget {
							if key == "points" && len(entries) > 2 {
								entries = append(entries[:len(entries)/2], entries[len(entries)-1])
							} else {
								entries = entries[:len(entries)-1]
							}
							data[key] = entries
						}
					}
				}
				if jsonSize(b) <= blockBudget {
					kept = append(kept, b)
				}
			}
			if len(kept) > 0 {
				c.blocks[name] = kept
			} else {
				delete(c.blocks, name)
			}
		case []map[string]any:
			keep := sort.Search(len(list), func(i int) bool { return jsonSize(list[:i+1]) > budget })
			c.blocks[name] = list[:keep]
		case map[string]any:
			if items, ok := list["items"].([]map[string]any); ok {
				keep := sort.Search(len(items), func(i int) bool {
					list["items"] = items[:i+1]
					return jsonSize(list) > budget
				})
				list["items"] = items[:keep]
				if jsonSize(list) <= budget {
					continue
				}
			}
			delete(c.blocks, name)
		default:
			delete(c.blocks, name)
		}
	}
}

func waterFillBudgets(sizes []int, totalBudget int) []int {
	n := len(sizes)
	alloc := make([]int, n)
	if n == 0 || totalBudget <= 0 {
		return alloc
	}
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return sizes[a] - sizes[b] })
	remaining := totalBudget
	for pos, idx := range order {
		share := remaining / (n - pos)
		if sizes[idx] <= share {
			alloc[idx] = sizes[idx]
			remaining -= sizes[idx]
		} else {
			alloc[idx] = share
			remaining -= share
		}
	}
	return alloc
}

func jsonSize(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return 1 << 30
	}
	return len(b)
}

// alarmSummary keeps the facts of an alarm without its raw payloads. With
// details, small detail values are kept for the alarm being analysed.
func alarmSummary(a model.Alarm, details bool) map[string]any {
	out := map[string]any{"alarmId": a.ID, "deviceId": a.DeviceID, "alarmType": a.AlarmType, "alarmLevel": a.AlarmLevel, "status": a.Status, "source": a.Source,
		"firstTriggeredAt": a.FirstTriggeredAt, "lastTriggeredAt": a.LastTriggeredAt, "triggerCount": a.TriggerCount}
	for key, value := range map[string]string{"deviceName": a.DeviceName, "content": a.Content, "deviceType": a.DeviceType, "componentId": a.ComponentID, "componentName": a.ComponentName, "componentLocation": a.ComponentLocation} {
		if value != "" {
			out[key] = value
		}
	}
	if a.Confidence > 0 {
		out["confidence"] = a.Confidence
	}
	if a.RecoveredAt > 0 {
		out["recoveredAt"] = a.RecoveredAt
	}
	if a.Disposition != nil {
		out["disposition"] = map[string]any{"result": a.Disposition.Result, "verifiedAt": a.Disposition.VerifiedAt}
	}
	if details && len(a.Details) > 0 {
		kept := map[string]any{}
		for key, value := range a.Details {
			if jsonSize(value) <= 512 {
				kept[key] = value
			}
		}
		if len(kept) > 0 {
			out["details"] = kept
		}
	}
	return out
}

// alarmsNearby lists alarms of other devices on the same floor (or building)
// within two hours before the alarm, newest first.
func (e *Service) alarmsNearby(ctx context.Context, alarm model.Alarm) map[string]any {
	locator, ok := e.engine.Locator.(ports.NearbyDeviceLocator)
	if !ok {
		return nil
	}
	devices := locator.DevicesNear(ctx, alarm.TenantID, *alarm.Location, alarm.DeviceID)
	scope := "同楼层"
	if alarm.Location.FloorID == "" {
		scope = "同建筑"
	}
	out := map[string]any{"scope": scope, "devicesNearby": len(devices), "windowMinutes": alarmContextSiteWindowMs / 60000, "items": []map[string]any{}}
	if len(devices) == 0 {
		return out
	}
	filter := ports.AlarmFilter{TenantID: alarm.TenantID, DeviceIDs: devices, Start: alarm.LastTriggeredAt - alarmContextSiteWindowMs, End: alarm.LastTriggeredAt, Summary: true, Limit: alarmContextSiteAlarms}
	alarms, err := e.engine.Repo.ListAlarms(ctx, filter)
	if err != nil {
		return nil
	}
	items := make([]map[string]any, 0, len(alarms))
	for _, item := range alarms {
		summary := alarmSummary(item, false)
		if item.Location != nil {
			summary["pointName"] = item.Location.PointName
		}
		items = append(items, summary)
	}
	out["items"] = items
	if total, err := e.engine.Repo.CountAlarms(ctx, filter); err == nil {
		out["total"] = total
	}
	return out
}

var errAlarmScanLimit = errors.New("alarm scan limit")

// alarmDispositionHistory counts how this device's earlier alarms of the same
// type were verified on site in the last 90 days.
func (e *Service) alarmDispositionHistory(ctx context.Context, alarm model.Alarm) map[string]any {
	since := time.UnixMilli(alarm.LastTriggeredAt).Add(-alarmContextHistoryWindow).UnixMilli()
	results := map[string]int{}
	total, verified, scanned := 0, 0, 0
	err := e.engine.Repo.EachAlarm(ctx, ports.AlarmFilter{TenantID: alarm.TenantID, DeviceID: alarm.DeviceID, Start: since, End: alarm.LastTriggeredAt, Summary: true}, func(a model.Alarm) error {
		if scanned++; scanned > alarmContextHistoryScan {
			return errAlarmScanLimit
		}
		if a.ID == alarm.ID || a.AlarmType != alarm.AlarmType {
			return nil
		}
		total++
		if a.Disposition != nil && a.Disposition.Result != "" {
			verified++
			results[a.Disposition.Result]++
		}
		return nil
	})
	if err != nil && !errors.Is(err, errAlarmScanLimit) {
		return nil
	}
	out := map[string]any{"windowDays": int(alarmContextHistoryWindow.Hours() / 24), "sameTypeAlarms": total, "verified": verified, "byResult": results}
	if errors.Is(err, errAlarmScanLimit) {
		out["partial"] = fmt.Sprintf("仅统计最近 %d 条告警", alarmContextHistoryScan)
	}
	return out
}

// alarmSymptoms describes the measurements behind an alarm for the knowledge
// search: properties beyond their thresholds or valid range first, each with
// its latest value, unit and recent trend.
func alarmSymptoms(history []map[string]any) []string {
	type symptom struct {
		text     string
		priority int
	}
	list := []symptom{}
	for _, item := range history {
		latest, _ := item["latest"].(map[string]any)
		value, ok := toFloat(latest["value"])
		if !ok {
			continue
		}
		name, _ := item["name"].(string)
		if name == "" {
			name, _ = item["property"].(string)
		}
		unit, _ := item["unit"].(string)
		text := fmt.Sprintf("%s %g%s", name, value, unit)
		priority := 2
		if high, ok := item["alarmHigh"].(float64); ok && value >= high {
			text, priority = text+" 超过告警阈值", 0
		} else if low, ok := item["alarmLow"].(float64); ok && value <= low {
			text, priority = text+" 低于告警阈值", 0
		} else if maximum, ok := item["max"].(float64); ok && value > maximum {
			priority = 1
		} else if minimum, ok := item["min"].(float64); ok && value < minimum {
			priority = 1
		}
		if stats, ok := item["stats1h"].(map[string]any); ok {
			if mean, ok := stats["mean"].(float64); ok && mean != 0 {
				switch change := (value - mean) / math.Abs(mean); {
				case change > 0.1:
					text += " 持续上升"
				case change < -0.1:
					text += " 持续下降"
				}
			}
		}
		list = append(list, symptom{text, priority})
	}
	out := []string{}
	for priority := 0; priority <= 2 && len(out) < 3; priority++ {
		for _, s := range list {
			if s.priority == priority && len(out) < 3 {
				out = append(out, s.text)
			}
		}
	}
	return out
}

// deviceSignalsContext lists a device's current signals for AI analysis.
func (e *Service) deviceSignalsContext(ctx context.Context, tenant, device string) []map[string]any {
	if e.engine.DeviceSignals == nil {
		return nil
	}
	signals, err := e.engine.DeviceSignals.ListDeviceSignals(ctx, tenant, []string{device}, 10)
	if err != nil || len(signals) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(signals))
	for _, s := range signals {
		item := map[string]any{"signalType": s.SignalType, "name": core.SignalTypeNames[s.SignalType], "strength": s.Strength, "evidence": s.Evidence, "windowEnd": s.WindowEnd}
		if s.Property != "" {
			item["property"] = s.Property
		}
		out = append(out, item)
	}
	return out
}

// fitPrompt renders the context with render and, while the result exceeds
// the budget, drops whole blocks from the least important end
// (alarmContextOrder reversed); the alarm itself is always kept.
func (c alarmContext) fitPrompt(render func([]map[string]any) string, maxBytes, maxUnits int) string {
	blocks := make(map[string]any, len(c.blocks))
	for name, block := range c.blocks {
		blocks[name] = block
	}
	fitted := alarmContext{blocks: blocks, omitted: append([]string(nil), c.omitted...)}
	prompt := render(fitted.payload())
	for i := len(alarmContextOrder) - 1; i > 0 && !core.WithinAIInputBudget(prompt, maxBytes, maxUnits); i-- {
		name := alarmContextOrder[i]
		if _, ok := fitted.blocks[name]; !ok {
			continue
		}
		delete(fitted.blocks, name)
		if !slices.Contains(fitted.omitted, name) {
			fitted.omitted = append(fitted.omitted, name)
		}
		prompt = render(fitted.payload())
	}
	return prompt
}
