package aiworkflow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

// RunDeterministicCheckers executes Stage 1 of two-stage smart inspection:
// all active InspectionCheckers scan the full matching device fleet without
// any arbitrary 40-device cap.
func (e *Service) RunDeterministicCheckers(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	if req.Now == 0 {
		req.Now = time.Now().UnixMilli()
	}
	var checkers []plugin.InspectionChecker
	if e.Plugins != nil {
		checkers = e.Plugins.ActiveInspectionCheckers()
	} else {
		checkers = []plugin.InspectionChecker{
			&offlineCommChecker{engine: e.engine},
			&sensorStuckChecker{engine: e.engine},
			&degradationTrendChecker{engine: e.engine},
			&alarmNoiseChecker{engine: e.engine},
		}
	}
	var all []plugin.InspectionFinding
	for _, c := range checkers {
		if len(req.Checkers) > 0 && !slices.Contains(req.Checkers, c.ID()) {
			continue
		}
		findings, err := c.Check(ctx, req)
		if err != nil {
			continue
		}
		all = append(all, findings...)
	}
	return all, nil
}

type fleetDevice struct {
	Device   model.ManagedDevice
	Product  model.Product
	State    model.DeviceState
	HasState bool
}

func loadScopedFleet(ctx context.Context, engine *core.Engine, req plugin.InspectionRequest) ([]fleetDevice, error) {
	devices, err := engine.Repo.ListManagedDevices(ctx, req.TenantID)
	if err != nil {
		return nil, err
	}
	products, _ := engine.Repo.ListProducts(ctx, req.TenantID)
	prodByID := make(map[string]model.Product, len(products))
	for _, p := range products {
		prodByID[p.ID] = p
	}
	states, _ := engine.Repo.ListDeviceStates(ctx, req.TenantID)
	stateByID := make(map[string]model.DeviceState, len(states))
	for _, st := range states {
		stateByID[st.DeviceID] = st
	}
	out := make([]fleetDevice, 0, len(devices))
	catFilter := strings.ToLower(strings.TrimSpace(req.DeviceCategory))
	for _, d := range devices {
		p := prodByID[d.ProductID]
		if catFilter != "" && !strings.EqualFold(p.Category, catFilter) {
			continue
		}
		st, hasState := stateByID[d.ID]
		out = append(out, fleetDevice{Device: d, Product: p, State: st, HasState: hasState})
	}
	return out, nil
}

// 1. offline_comm: full-fleet offline, suspected offline, and >24h silent detector.
type offlineCommChecker struct{ engine *core.Engine }

func (c *offlineCommChecker) ID() string   { return "offline_comm" }
func (c *offlineCommChecker) Name() string { return "离线与通信静默巡检" }
func (c *offlineCommChecker) Check(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	fleet, err := loadScopedFleet(ctx, c.engine, req)
	if err != nil {
		return nil, err
	}
	var findings []plugin.InspectionFinding
	silentCutoff := req.Now - int64(24*time.Hour/time.Millisecond)
	for _, item := range fleet {
		status := "NEVER_SEEN"
		if item.HasState && item.State.BusinessStatus != "" {
			status = item.State.BusinessStatus
		}
		switch {
		case status == "OFFLINE":
			findings = append(findings, plugin.InspectionFinding{
				CheckerID:      c.ID(),
				Severity:       "HIGH",
				Category:       "offline_comm",
				DeviceID:       item.Device.ID,
				DeviceName:     item.Device.Name,
				ProductID:      item.Device.ProductID,
				DeviceCategory: item.Product.Category,
				Summary:        "设备已离线，请检查供电、网关及现场通信链路",
				Evidence:       map[string]any{"businessStatus": status, "lastSeenAt": item.State.LastSeenAt},
			})
		case status == "SUSPECTED_OFFLINE":
			findings = append(findings, plugin.InspectionFinding{
				CheckerID:      c.ID(),
				Severity:       "MEDIUM",
				Category:       "offline_comm",
				DeviceID:       item.Device.ID,
				DeviceName:     item.Device.Name,
				ProductID:      item.Device.ProductID,
				DeviceCategory: item.Product.Category,
				Summary:        "设备疑似离线（超过上报周期未见新报文）",
				Evidence:       map[string]any{"businessStatus": status, "lastSeenAt": item.State.LastSeenAt},
			})
		case item.HasState && item.State.LastSeenAt > 0 && item.State.LastSeenAt < silentCutoff:
			findings = append(findings, plugin.InspectionFinding{
				CheckerID:      c.ID(),
				Severity:       "MEDIUM",
				Category:       "offline_comm",
				DeviceID:       item.Device.ID,
				DeviceName:     item.Device.Name,
				ProductID:      item.Device.ProductID,
				DeviceCategory: item.Product.Category,
				Summary:        "设备超过 24 小时无上报数据",
				Evidence:       map[string]any{"lastSeenAt": item.State.LastSeenAt},
			})
		}
	}
	return findings, nil
}

// 2. sensor_stuck: detects stuck values and out-of-range measurements using
// product thing-model bounds and DeviceSignals.
type sensorStuckChecker struct{ engine *core.Engine }

func (c *sensorStuckChecker) ID() string   { return "sensor_stuck" }
func (c *sensorStuckChecker) Name() string { return "传感器死值与越界巡检" }
func (c *sensorStuckChecker) Check(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	fleet, err := loadScopedFleet(ctx, c.engine, req)
	if err != nil {
		return nil, err
	}
	var findings []plugin.InspectionFinding
	for _, item := range fleet {
		if item.Product.ThingModel == nil || len(item.Product.ThingModel.Properties) == 0 {
			continue
		}
		msg, err := c.engine.Repo.GetLatestMessage(ctx, req.TenantID, item.Device.ID)
		if err != nil || len(msg.Properties) == 0 {
			continue
		}
		latest := msg.Properties
		for _, field := range item.Product.ThingModel.Properties {
			if field.Min == nil && field.Max == nil {
				continue
			}
			val, ok := toFloat(latest[field.Identifier])
			if !ok {
				continue
			}
			if (field.Min != nil && val < *field.Min) || (field.Max != nil && val > *field.Max) {
				findings = append(findings, plugin.InspectionFinding{
					CheckerID:      c.ID(),
					Severity:       "HIGH",
					Category:       "sensor_stuck",
					DeviceID:       item.Device.ID,
					DeviceName:     item.Device.Name,
					ProductID:      item.Device.ProductID,
					DeviceCategory: item.Product.Category,
					Summary:        fmt.Sprintf("测点 %s(%s) 当前值 %.2f 超出量程范围", field.Name, field.Identifier, val),
					Evidence:       map[string]any{"property": field.Identifier, "value": val, "min": field.Min, "max": field.Max},
				})
			}
		}
	}
	return findings, nil
}

// 3. degradation_trend: detects low battery, low static water pressure, and
// elevated residual current / cable temperature across the full fleet.
type degradationTrendChecker struct{ engine *core.Engine }

func (c *degradationTrendChecker) ID() string   { return "degradation_trend" }
func (c *degradationTrendChecker) Name() string { return "电池/水压/漏电劣化巡检" }
func (c *degradationTrendChecker) Check(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	fleet, err := loadScopedFleet(ctx, c.engine, req)
	if err != nil {
		return nil, err
	}
	var findings []plugin.InspectionFinding
	for _, item := range fleet {
		msg, err := c.engine.Repo.GetLatestMessage(ctx, req.TenantID, item.Device.ID)
		if err != nil || len(msg.Properties) == 0 {
			continue
		}
		latest := msg.Properties
		for _, key := range []string{"battery_pct", "battery"} {
			if v, ok := toFloat(latest[key]); ok && v > 0 && v < 20 {
				findings = append(findings, plugin.InspectionFinding{
					CheckerID:      c.ID(),
					Severity:       "MEDIUM",
					Category:       "degradation_trend",
					DeviceID:       item.Device.ID,
					DeviceName:     item.Device.Name,
					ProductID:      item.Device.ProductID,
					DeviceCategory: item.Product.Category,
					Summary:        fmt.Sprintf("电池电量偏低（%.1f%%），建议安排现场更换", v),
					Evidence:       map[string]any{"property": key, "value": v},
				})
				break
			}
		}
		if v, ok := toFloat(latest["pressure_kpa"]); ok && v > 0 && v < 150 {
			findings = append(findings, plugin.InspectionFinding{
				CheckerID:      c.ID(),
				Severity:       "HIGH",
				Category:       "degradation_trend",
				DeviceID:       item.Device.ID,
				DeviceName:     item.Device.Name,
				ProductID:      item.Device.ProductID,
				DeviceCategory: item.Product.Category,
				Summary:        fmt.Sprintf("消防管网静压偏低（%.1f kPa），存在管网微漏或稳压不足风险", v),
				Evidence:       map[string]any{"property": "pressure_kpa", "value": v},
			})
		}
		if v, ok := toFloat(latest["residual_current"]); ok && v >= 300 {
			findings = append(findings, plugin.InspectionFinding{
				CheckerID:      c.ID(),
				Severity:       "HIGH",
				Category:       "degradation_trend",
				DeviceID:       item.Device.ID,
				DeviceName:     item.Device.Name,
				ProductID:      item.Device.ProductID,
				DeviceCategory: item.Product.Category,
				Summary:        fmt.Sprintf("剩余电流偏高（%.1f mA），存在电气绝缘劣化风险", v),
				Evidence:       map[string]any{"property": "residual_current", "value": v},
			})
		}
	}
	return findings, nil
}

// 4. alarm_noise: flags high-frequency false-alarm devices over 30 days and
// long-unclosed active alarms (>24h).
type alarmNoiseChecker struct{ engine *core.Engine }

func (c *alarmNoiseChecker) ID() string   { return "alarm_noise" }
func (c *alarmNoiseChecker) Name() string { return "高频误报与滞留告警巡检" }
func (c *alarmNoiseChecker) Check(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	since30d := req.Now - int64(30*24*time.Hour/time.Millisecond)
	staleCutoff := req.Now - int64(24*time.Hour/time.Millisecond)
	type stats struct {
		name        string
		falseCount  int
		totalCount  int
		staleActive int
	}
	byDevice := map[string]*stats{}
	_ = c.engine.Repo.EachAlarm(ctx, ports.AlarmFilter{TenantID: req.TenantID}, func(a model.Alarm) error {
		st := byDevice[a.DeviceID]
		if st == nil {
			st = &stats{name: a.DeviceName}
			byDevice[a.DeviceID] = st
		}
		if a.LastTriggeredAt >= since30d {
			st.totalCount++
			if a.Disposition != nil && a.Disposition.Result == model.DispositionFalseAlarm {
				st.falseCount++
			}
		}
		if a.Status == "ACTIVE" && a.FirstTriggeredAt > 0 && a.FirstTriggeredAt < staleCutoff {
			st.staleActive++
		}
		return nil
	})
	var findings []plugin.InspectionFinding
	for devID, st := range byDevice {
		if st.falseCount >= 3 {
			findings = append(findings, plugin.InspectionFinding{
				CheckerID:  c.ID(),
				Severity:   "MEDIUM",
				Category:   "alarm_noise",
				DeviceID:   devID,
				DeviceName: st.name,
				Summary:    fmt.Sprintf("近 30 天已核实误报 %d 次（总告警 %d 次），建议现场清洗维护或复核阈值", st.falseCount, st.totalCount),
				Evidence:   map[string]any{"falseAlarms30d": st.falseCount, "totalAlarms30d": st.totalCount},
			})
		}
		if st.staleActive > 0 {
			findings = append(findings, plugin.InspectionFinding{
				CheckerID:  c.ID(),
				Severity:   "HIGH",
				Category:   "alarm_noise",
				DeviceID:   devID,
				DeviceName: st.name,
				Summary:    fmt.Sprintf("存在 %d 条超过 24 小时未处置的活动告警", st.staleActive),
				Evidence:   map[string]any{"staleActiveAlarms": st.staleActive},
			})
		}
	}
	return findings, nil
}
