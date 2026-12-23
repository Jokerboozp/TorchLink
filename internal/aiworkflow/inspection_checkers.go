package aiworkflow

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

// RunDeterministicCheckers scans the same paged snapshot as an interactive report.
func (e *Service) RunDeterministicCheckers(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	var findings []plugin.InspectionFinding
	report, err := e.scanHealth(ctx, req, &findings)
	if err == nil && len(report.Warnings) > 0 {
		err = fmt.Errorf("%s", strings.Join(report.Warnings, "、"))
	}
	return findings, err
}
func readings(item plugin.InspectionDevice, key string, since int64, limit int) []map[string]any {
	var out []map[string]any
	for _, m := range item.Samples.Messages {
		if val, ok := m.Properties[key]; ok && m.Timestamp >= since {
			out = append(out, map[string]any{"value": val, "ts": m.Timestamp})
		}
	}
	return out[max(0, len(out)-limit):]
}

// 1. offline_comm: full-fleet offline, suspected offline, and >24h silent detector.
type offlineCommChecker struct{ engine *core.Engine }

func (c *offlineCommChecker) ID() string   { return "offline_comm" }
func (c *offlineCommChecker) Name() string { return "离线与通信静默巡检" }
func (c *offlineCommChecker) Check(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	fleet := req.Page
	var findings []plugin.InspectionFinding
	silentCutoff := req.Now - int64(24*time.Hour/time.Millisecond)
	for _, item := range fleet {
		if item.Samples.Switches >= 6 {
			findings = append(findings, plugin.InspectionFinding{CheckerID: c.ID(), DeviceID: item.Device.ID, Severity: "MEDIUM", Category: "communication_jitter", Summary: fmt.Sprintf("近 24 小时在线与离线状态切换 %d 次，请核查供电与网络", item.Samples.Switches), Evidence: map[string]any{"switches": item.Samples.Switches}})
		}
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

// 2. sensor_stuck: detects stuck/dead values (constant over >=5 recent points)
// and out-of-range measurements using product thing-model bounds.
type sensorStuckChecker struct{ engine *core.Engine }

func (c *sensorStuckChecker) ID() string   { return "sensor_stuck" }
func (c *sensorStuckChecker) Name() string { return "传感器死值与越界巡检" }
func (c *sensorStuckChecker) Check(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	fleet := req.Page
	var findings []plugin.InspectionFinding
	since24h := req.Now - int64(24*time.Hour/time.Millisecond)
	for _, item := range fleet {
		if item.Product.ThingModel == nil || len(item.Product.ThingModel.Properties) == 0 {
			continue
		}
		latest := map[string]any{}
		for _, m := range item.Samples.Messages {
			for k, v := range m.Properties {
				latest[k] = v
			}
		}
		for _, field := range item.Product.ThingModel.Properties {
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
				continue
			}
			pts := readings(item, field.Identifier, since24h, 8)
			if field.Min != nil && field.Max != nil && *field.Max > *field.Min {
				for i := len(pts) - 1; i > 0; i-- {
					prev, a := toFloat(pts[i-1]["value"])
					next, b := toFloat(pts[i]["value"])
					gap := pts[i]["ts"].(int64) - pts[i-1]["ts"].(int64)
					if a && b && gap > 0 && gap <= 300000 && math.Abs(next-prev) >= 0.3*(*field.Max-*field.Min) {
						findings = append(findings, plugin.InspectionFinding{CheckerID: c.ID(), DeviceID: item.Device.ID, Severity: "MEDIUM", Category: "sensor_jump", Summary: fmt.Sprintf("测点 %s 在 %d 秒内由 %.2f 跳变至 %.2f，请核实现场工况", field.Identifier, gap/1000, prev, next), Evidence: map[string]any{"property": field.Identifier, "from": prev, "to": next, "intervalMs": gap}})
						break
					}
				}
			}
			if len(pts) >= 5 {
				firstVal, okFirst := toFloat(pts[0]["value"])
				if okFirst && (firstVal != 0 || isContinuouslyVaryingSensor(field.Identifier)) {
					allSame := true
					for _, pt := range pts[1:] {
						v, okV := toFloat(pt["value"])
						if !okV || v != firstVal {
							allSame = false
							break
						}
					}
					if allSame {
						findings = append(findings, plugin.InspectionFinding{
							CheckerID:      c.ID(),
							Severity:       "MEDIUM",
							Category:       "sensor_stuck",
							DeviceID:       item.Device.ID,
							DeviceName:     item.Device.Name,
							ProductID:      item.Device.ProductID,
							DeviceCategory: item.Product.Category,
							Summary:        fmt.Sprintf("测点 %s(%s) 连续 %d 次读数恒定为 %.2f，疑似传感器死值/卡滞", field.Name, field.Identifier, len(pts), firstVal),
							Evidence:       map[string]any{"property": field.Identifier, "stuckValue": firstVal, "samples": len(pts)},
						})
					}
				}
			}
		}
	}
	return findings, nil
}

// isContinuouslyVaryingSensor reports whether a property is expected to fluctuate
// continuously in normal operation (so a constant 0 reading indicates a dead
// sensor). Naturally-zero idle fire sensors (smoke, gas, CO, residual current,
// alarm/fault flags) return false to avoid false-positive sensor_stuck alerts.
func isContinuouslyVaryingSensor(identifier string) bool {
	id := strings.ToLower(strings.TrimSpace(identifier))
	for _, token := range []string{"temp", "pressure", "humid", "voltage", "battery"} {
		if strings.Contains(id, token) {
			return true
		}
	}
	return false
}

// 3. degradation_trend: detects low battery, low static water pressure,
// elevated residual current, and 7-day monotonic degradation trends.
type degradationTrendChecker struct{ engine *core.Engine }

func (c *degradationTrendChecker) ID() string   { return "degradation_trend" }
func (c *degradationTrendChecker) Name() string { return "电池/水压/漏电劣化趋势巡检" }
func (c *degradationTrendChecker) Check(ctx context.Context, req plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	fleet := req.Page
	var findings []plugin.InspectionFinding
	since7d := req.Now - int64(7*24*time.Hour/time.Millisecond)
	for _, item := range fleet {
		latest := map[string]any{}
		for _, m := range item.Samples.Messages {
			for k, v := range m.Properties {
				latest[k] = v
			}
		}
		for _, key := range []string{"battery_pct", "battery"} {
			if v, ok := toFloat(latest[key]); ok && v >= 0 {
				if v == 0 {
					findings = append(findings, plugin.InspectionFinding{
						CheckerID:      c.ID(),
						Severity:       "HIGH",
						Category:       "degradation_trend",
						DeviceID:       item.Device.ID,
						DeviceName:     item.Device.Name,
						ProductID:      item.Device.ProductID,
						DeviceCategory: item.Product.Category,
						Summary:        "电池电量耗尽（0.0%），请立即现场更换电池或核查供电",
						Evidence:       map[string]any{"property": key, "value": v},
					})
				} else if v < 20 {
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
				} else if pts := readings(item, key, since7d, 27); len(pts) >= 3 && pts[len(pts)-1]["ts"].(int64)-pts[0]["ts"].(int64) >= 86400000 {
					if oldest, okO := toFloat(pts[0]["value"]); okO && oldest-v >= 15 {
						findings = append(findings, plugin.InspectionFinding{
							CheckerID:      c.ID(),
							Severity:       "MEDIUM",
							Category:       "degradation_trend",
							DeviceID:       item.Device.ID,
							DeviceName:     item.Device.Name,
							ProductID:      item.Device.ProductID,
							DeviceCategory: item.Product.Category,
							Summary:        fmt.Sprintf("电池近 7 天电量快速衰减（%.1f%% → %.1f%%），存在供电劣化风险", oldest, v),
							Evidence:       map[string]any{"property": key, "start": oldest, "latest": v, "drop": oldest - v},
						})
					}
				}
				break
			}
		}
		if v, ok := toFloat(latest["pressure_kpa"]); ok && v >= 0 {
			if v < 150 {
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
			} else if pts := readings(item, "pressure_kpa", since7d, 27); len(pts) >= 3 && pts[len(pts)-1]["ts"].(int64)-pts[0]["ts"].(int64) >= 86400000 {
				if oldest, okO := toFloat(pts[0]["value"]); okO && oldest > 0 && (oldest-v)/oldest >= 0.15 {
					findings = append(findings, plugin.InspectionFinding{
						CheckerID:      c.ID(),
						Severity:       "MEDIUM",
						Category:       "degradation_trend",
						DeviceID:       item.Device.ID,
						DeviceName:     item.Device.Name,
						ProductID:      item.Device.ProductID,
						DeviceCategory: item.Product.Category,
						Summary:        fmt.Sprintf("消防管网静压近 7 天持续下降（%.1f → %.1f kPa），建议排查微漏", oldest, v),
						Evidence:       map[string]any{"property": "pressure_kpa", "start": oldest, "latest": v},
					})
				}
			}
		}
		for _, key := range []string{"pressure_mpa", "water_pressure"} {
			if v, ok := toFloat(latest[key]); ok && v >= 0 {
				isKPa := key == "water_pressure" && v >= 10
				lowThreshold := 0.15
				unit := "MPa"
				if isKPa {
					lowThreshold = 150
					unit = "kPa"
				}
				if v < lowThreshold {
					findings = append(findings, plugin.InspectionFinding{
						CheckerID:      c.ID(),
						Severity:       "HIGH",
						Category:       "degradation_trend",
						DeviceID:       item.Device.ID,
						DeviceName:     item.Device.Name,
						ProductID:      item.Device.ProductID,
						DeviceCategory: item.Product.Category,
						Summary:        fmt.Sprintf("消防管网静压偏低（%.2f %s），存在管网微漏或稳压不足风险", v, unit),
						Evidence:       map[string]any{"property": key, "value": v, "unit": unit},
					})
				} else if pts := readings(item, key, since7d, 27); len(pts) >= 3 && pts[len(pts)-1]["ts"].(int64)-pts[0]["ts"].(int64) >= 86400000 {
					if oldest, okO := toFloat(pts[0]["value"]); okO && oldest > 0 && (oldest-v)/oldest >= 0.15 {
						findings = append(findings, plugin.InspectionFinding{
							CheckerID:      c.ID(),
							Severity:       "MEDIUM",
							Category:       "degradation_trend",
							DeviceID:       item.Device.ID,
							DeviceName:     item.Device.Name,
							ProductID:      item.Device.ProductID,
							DeviceCategory: item.Product.Category,
							Summary:        fmt.Sprintf("消防管网静压近 7 天持续下降（%.2f → %.2f %s），建议排查微漏", oldest, v, unit),
							Evidence:       map[string]any{"property": key, "start": oldest, "latest": v, "unit": unit},
						})
					}
				}
				break
			}
		}
		if v, ok := toFloat(latest["water_level"]); ok && v >= 0 {
			isPercent := false
			if item.Product.ThingModel != nil {
				for _, field := range item.Product.ThingModel.Properties {
					if field.Identifier == "water_level" && strings.Contains(field.Unit, "%") {
						isPercent = true
						break
					}
				}
			}
			lowThreshold, unit := 1.0, "m"
			if isPercent {
				lowThreshold, unit = 20.0, "%"
			}
			if v < lowThreshold {
				findings = append(findings, plugin.InspectionFinding{
					CheckerID:      c.ID(),
					Severity:       "HIGH",
					Category:       "degradation_trend",
					DeviceID:       item.Device.ID,
					DeviceName:     item.Device.Name,
					ProductID:      item.Device.ProductID,
					DeviceCategory: item.Product.Category,
					Summary:        fmt.Sprintf("消防水箱液位偏低（%.2f %s），请核查补水阀与液位计", v, unit),
					Evidence:       map[string]any{"property": "water_level", "value": v, "unit": unit},
				})
			} else if pts := readings(item, "water_level", since7d, 27); len(pts) >= 3 && pts[len(pts)-1]["ts"].(int64)-pts[0]["ts"].(int64) >= 86400000 {
				if oldest, okO := toFloat(pts[0]["value"]); okO && oldest > 0 && (oldest-v)/oldest >= 0.20 {
					findings = append(findings, plugin.InspectionFinding{
						CheckerID:      c.ID(),
						Severity:       "MEDIUM",
						Category:       "degradation_trend",
						DeviceID:       item.Device.ID,
						DeviceName:     item.Device.Name,
						ProductID:      item.Device.ProductID,
						DeviceCategory: item.Product.Category,
						Summary:        fmt.Sprintf("消防水箱液位近 7 天持续下降（%.2f → %.2f %s），建议排查补水或渗漏", oldest, v, unit),
						Evidence:       map[string]any{"property": "water_level", "start": oldest, "latest": v, "unit": unit},
					})
				}
			}
		}
		for _, key := range []string{"temperature", "temperature_c"} {
			if v, ok := toFloat(latest[key]); ok {
				if v >= 85 {
					findings = append(findings, plugin.InspectionFinding{
						CheckerID:      c.ID(),
						Severity:       "HIGH",
						Category:       "degradation_trend",
						DeviceID:       item.Device.ID,
						DeviceName:     item.Device.Name,
						ProductID:      item.Device.ProductID,
						DeviceCategory: item.Product.Category,
						Summary:        fmt.Sprintf("温度严重偏高（%.1f℃），存在电气过热或火情风险，请立即核查", v),
						Evidence:       map[string]any{"property": key, "value": v},
					})
				} else if v >= 70 {
					findings = append(findings, plugin.InspectionFinding{
						CheckerID:      c.ID(),
						Severity:       "MEDIUM",
						Category:       "degradation_trend",
						DeviceID:       item.Device.ID,
						DeviceName:     item.Device.Name,
						ProductID:      item.Device.ProductID,
						DeviceCategory: item.Product.Category,
						Summary:        fmt.Sprintf("温度偏高（%.1f℃），存在线缆或环境过热风险，建议现场排查", v),
						Evidence:       map[string]any{"property": key, "value": v},
					})
				}
				break
			}
		}
		if v, ok := toFloat(latest["residual_current"]); ok {
			if v >= 300 {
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
			} else if pts := readings(item, "residual_current", since7d, 27); len(pts) >= 3 && pts[len(pts)-1]["ts"].(int64)-pts[0]["ts"].(int64) >= 86400000 {
				if oldest, okO := toFloat(pts[0]["value"]); okO && v-oldest >= 80 {
					findings = append(findings, plugin.InspectionFinding{
						CheckerID:      c.ID(),
						Severity:       "MEDIUM",
						Category:       "degradation_trend",
						DeviceID:       item.Device.ID,
						DeviceName:     item.Device.Name,
						ProductID:      item.Device.ProductID,
						DeviceCategory: item.Product.Category,
						Summary:        fmt.Sprintf("剩余电流近 7 天基线持续抬升（%.1f → %.1f mA），建议排查线路绝缘老化", oldest, v),
						Evidence:       map[string]any{"property": "residual_current", "start": oldest, "latest": v},
					})
				}
			}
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
	ids := make([]string, 0, len(req.Page))
	for _, item := range req.Page {
		ids = append(ids, item.Device.ID)
	}
	err := c.engine.Repo.EachAlarm(ctx, ports.AlarmFilter{TenantID: req.TenantID, DeviceIDs: ids, Start: since30d, End: req.Now}, func(a model.Alarm) error {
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
	if err != nil {
		return nil, err
	}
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
