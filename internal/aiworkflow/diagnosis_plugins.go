package aiworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

// 7. visual_attachment_evidence: exposes bounded alarm snapshot attachments
// as cloud multimodal evidence ONLY when the active model explicitly declares
// supportsVision=true. Never performs edge video frame extraction.
const (
	maxVisionAttachments = 2
	maxVisionImageBytes  = 512 << 10 // 512 KiB per snapshot
)

type visualAttachmentProvider struct{ engine *core.Engine }

func (p *visualAttachmentProvider) ID() string   { return "visual_attachment_evidence" }
func (p *visualAttachmentProvider) Name() string { return "现场抓拍图视觉复核" }
func (p *visualAttachmentProvider) Match(req plugin.DiagnosisRequest) bool {
	if req.AlarmID == "" || p.engine == nil || p.engine.Archive == nil {
		return false
	}
	return engineSupportsVision(p.engine)
}

func engineSupportsVision(engine *core.Engine) bool {
	if engine == nil {
		return false
	}
	if rt, ok := engine.AI.(interface{ CurrentConfig() ports.AIPluginConfig }); ok {
		return rt.CurrentConfig().SupportsVision
	}
	return false
}

func selectVisionAttachments(attachments []model.AlarmAttachment) (selected []model.AlarmAttachment, skippedOversized int) {
	// Pick up to the 2 most recent JPEG/PNG attachments within 512 KiB.
	for i := len(attachments) - 1; i >= 0 && len(selected) < maxVisionAttachments; i-- {
		att := attachments[i]
		ct := strings.ToLower(strings.TrimSpace(att.ContentType))
		if ct != "image/jpeg" && ct != "image/png" {
			continue
		}
		if att.Size <= 0 || att.Size > maxVisionImageBytes {
			skippedOversized++
			continue
		}
		selected = append(selected, att)
	}
	return selected, skippedOversized
}

func (p *visualAttachmentProvider) Collect(ctx context.Context, req plugin.DiagnosisRequest) (plugin.EvidenceBlock, error) {
	var alarm model.Alarm
	if cached, ok := diagnosisAlarmFrom(ctx, req.AlarmID); ok {
		alarm = *cached
	} else {
		var err error
		alarm, err = p.engine.Repo.GetAlarm(ctx, req.TenantID, req.AlarmID)
		if err != nil {
			return plugin.EvidenceBlock{}, err
		}
	}
	selected, skipped := selectVisionAttachments(alarm.Attachments)
	if len(selected) == 0 {
		return plugin.EvidenceBlock{}, nil
	}
	items := make([]map[string]any, 0, len(selected))
	for _, att := range selected {
		items = append(items, map[string]any{
			"attachmentId": att.ID,
			"name":         att.Name,
			"contentType":  att.ContentType,
			"size":         att.Size,
			"uploadedAt":   att.UploadedAt,
		})
	}
	data := map[string]any{
		"visionEnabled": true,
		"imageCount":    len(items),
		"images":        items,
		"maxSizeBytes":  maxVisionImageBytes,
		"hint":          "已随本轮研判提交现场抓拍图用于云端多模态辅助核实（明火、浓烟、施工扬尘或正常环境），结果仅供人工复核参考",
	}
	if skipped > 0 {
		data["skippedOversized"] = skipped
	}
	return plugin.EvidenceBlock{
		Key:   "visualAttachments",
		Title: p.Name(),
		Data:  data,
	}, nil
}

func defaultDiagnosisProviders(engine *core.Engine) []plugin.DiagnosisProvider {
	return []plugin.DiagnosisProvider{
		&protocolFaultCodesProvider{engine: engine},
		&verifiedRootCauseMemoryProvider{engine: engine},
		&smokeFalseAlarmProvider{engine: engine},
		&waterSystemCorrelationProvider{engine: engine},
		&electricalFireTrendProvider{engine: engine},
		&spatialStormCorrelationProvider{engine: engine},
		&visualAttachmentProvider{engine: engine},
	}
}

// RegisterDefaultPlugins registers the built-in fire-safety DiagnosisProvider
// and InspectionChecker plugins on reg.
func RegisterDefaultPlugins(reg *plugin.Registry, engine *core.Engine) {
	if reg == nil || engine == nil {
		return
	}
	for _, m := range plugin.DefaultModules() {
		reg.RegisterModule(m)
	}
	for _, p := range defaultDiagnosisProviders(engine) {
		reg.RegisterDiagnosis(p)
	}
	reg.RegisterInspection(&offlineCommChecker{})
	reg.RegisterInspection(&sensorStuckChecker{})
	reg.RegisterInspection(&degradationTrendChecker{})
	reg.RegisterInspection(&alarmNoiseChecker{engine: engine})
}

// 1. protocol_fault_codes: resolves protocol-declared faultCodes and thing-model
// metadata from the device's product so cloud AI understands device fault semantics.
type protocolFaultCodesProvider struct{ engine *core.Engine }

func (p *protocolFaultCodesProvider) ID() string   { return "protocol_fault_codes" }
func (p *protocolFaultCodesProvider) Name() string { return "协议故障码与物模型语义" }
func (p *protocolFaultCodesProvider) Match(req plugin.DiagnosisRequest) bool {
	return req.ProductID != ""
}
func (p *protocolFaultCodesProvider) Collect(ctx context.Context, req plugin.DiagnosisRequest) (plugin.EvidenceBlock, error) {
	var product model.Product
	if cached, ok := diagnosisProductFrom(ctx, req.ProductID); ok {
		product = *cached
	} else {
		var err error
		product, err = p.engine.Repo.GetProduct(ctx, req.TenantID, req.ProductID)
		if err != nil {
			return plugin.EvidenceBlock{}, err
		}
	}
	data := map[string]any{}
	if product.Category != "" {
		data["deviceCategory"] = product.Category
	}
	if product.Metadata != nil {
		if fc, ok := product.Metadata["faultCodes"]; ok && fc != nil {
			raw, _ := json.Marshal(fc)
			var codes map[string]string
			if json.Unmarshal(raw, &codes) == nil {
				matches := map[string]string{}
				for _, k := range []string{"code", "faultCode", "fault_code", "alarmCode"} {
					if value, ok := req.Details[k]; ok {
						code := fmt.Sprint(value)
						if name, ok := codes[code]; ok {
							matches[code] = name
						}
					}
				}
				if len(matches) > 0 {
					data["faultCodes"] = matches
				} else if len(raw) < 640 {
					data["faultCodes"] = codes
				}
			}
		}
	}
	if product.ThingModel != nil && len(product.ThingModel.Properties) > 0 {
		props := make([]map[string]any, 0, len(product.ThingModel.Properties))
		for _, f := range product.ThingModel.Properties {
			entry := map[string]any{"code": f.Identifier, "name": f.Name, "type": f.DataType}
			if f.Unit != "" {
				entry["unit"] = f.Unit
			}
			if f.Min != nil {
				entry["min"] = *f.Min
			}
			if f.Max != nil {
				entry["max"] = *f.Max
			}
			props = append(props, entry)
		}
		data["thingModelProperties"] = props
	}
	if len(data) == 0 {
		return plugin.EvidenceBlock{}, nil
	}
	return plugin.EvidenceBlock{Key: "protocolSemantics", Title: p.Name(), Data: data}, nil
}

// 2. verified_root_cause_memory: retrieves past human-verified root causes for
// the same device or alarm type so AI learns from real on-site confirmations.
type verifiedRootCauseMemoryProvider struct{ engine *core.Engine }

func (p *verifiedRootCauseMemoryProvider) ID() string   { return "verified_root_cause_memory" }
func (p *verifiedRootCauseMemoryProvider) Name() string { return "历史人工核实根因库" }
func (p *verifiedRootCauseMemoryProvider) Match(req plugin.DiagnosisRequest) bool {
	return req.DeviceID != ""
}

func (p *verifiedRootCauseMemoryProvider) Collect(ctx context.Context, req plugin.DiagnosisRequest) (plugin.EvidenceBlock, error) {
	now := req.TriggeredAt
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	since := now - int64(180*24*time.Hour/time.Millisecond)
	var cases []map[string]any
	categoryCounts := map[string]int{}
	seen := map[string]bool{}
	collect := func(filter ports.AlarmFilter, scope string) error {
		const maxCases = 8
		const maxScanned = 500
		scanned := 0
		err := p.engine.Repo.EachAlarm(ctx, filter, func(a model.Alarm) error {
			scanned++
			if a.ID == req.AlarmID || seen[a.ID] || a.Disposition == nil || a.LastTriggeredAt < since || a.LastTriggeredAt > now {
				if scanned >= maxScanned {
					return errAlarmScanLimit
				}
				return nil
			}
			d := a.Disposition
			if d.RootCauseCategory == "" && d.RootCauseDetail == "" && d.Notes == "" {
				if scanned >= maxScanned {
					return errAlarmScanLimit
				}
				return nil
			}
			seen[a.ID] = true
			if d.RootCauseCategory != "" {
				categoryCounts[d.RootCauseCategory]++
			}
			if len(cases) < maxCases {
				item := map[string]any{
					"alarmId":    a.ID,
					"deviceId":   a.DeviceID,
					"alarmType":  a.AlarmType,
					"matchScope": scope,
					"result":     d.Result,
					"verifiedAt": d.VerifiedAt,
				}
				if d.RootCauseCategory != "" {
					item["rootCauseCategory"] = d.RootCauseCategory
				}
				if d.RootCauseDetail != "" {
					item["rootCauseDetail"] = d.RootCauseDetail
				}
				if d.Notes != "" {
					item["notes"] = d.Notes
				}
				cases = append(cases, item)
			}
			if len(cases) >= maxCases || scanned >= maxScanned {
				return errAlarmScanLimit
			}
			return nil
		})
		if errors.Is(err, errAlarmScanLimit) {
			return nil
		}
		return err
	}
	if err := collect(ports.AlarmFilter{TenantID: req.TenantID, DeviceID: req.DeviceID, Start: since, End: now, Summary: true}, "same_device"); err != nil {
		return plugin.EvidenceBlock{}, err
	}
	if len(cases) < 8 && req.AlarmType != "" {
		if err := collect(ports.AlarmFilter{TenantID: req.TenantID, AlarmType: req.AlarmType, Start: since, End: now, Summary: true}, "same_alarm_type"); err != nil {
			return plugin.EvidenceBlock{}, err
		}
	}
	if len(cases) == 0 {
		return plugin.EvidenceBlock{}, nil
	}
	return plugin.EvidenceBlock{
		Key:   "verifiedRootCauseMemory",
		Title: p.Name(),
		Data: map[string]any{
			"windowDays":     180,
			"categoryCounts": categoryCounts,
			"recentCases":    cases,
		},
	}, nil
}

// 3. smoke_false_alarm: fire smoke detector false-alarm pattern evidence.
type smokeFalseAlarmProvider struct{ engine *core.Engine }

func (p *smokeFalseAlarmProvider) ID() string   { return "smoke_false_alarm" }
func (p *smokeFalseAlarmProvider) Name() string { return "烟感误报特征分析" }
func (p *smokeFalseAlarmProvider) Match(req plugin.DiagnosisRequest) bool {
	cat := strings.ToLower(req.DeviceCategory)
	at := strings.ToUpper(req.AlarmType)
	return strings.Contains(cat, "smoke") || strings.Contains(at, "SMOKE") || strings.Contains(at, "FIRE")
}
func (p *smokeFalseAlarmProvider) Collect(ctx context.Context, req plugin.DiagnosisRequest) (plugin.EvidenceBlock, error) {
	now := req.TriggeredAt
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	since30d := now - int64(30*24*time.Hour/time.Millisecond)
	total30d, false30d, real30d, scanned := 0, 0, 0, 0
	err := p.engine.Repo.EachAlarm(ctx, ports.AlarmFilter{TenantID: req.TenantID, DeviceID: req.DeviceID, Start: since30d, End: now, Summary: true}, func(a model.Alarm) error {
		if scanned >= alarmContextHistoryScan {
			return errAlarmScanLimit
		}
		scanned++
		if a.ID == req.AlarmID || a.LastTriggeredAt < since30d || a.LastTriggeredAt > now {
			return nil
		}
		total30d++
		if a.Disposition != nil {
			switch a.Disposition.Result {
			case model.DispositionFalseAlarm:
				false30d++
			case model.DispositionRealFire:
				real30d++
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errAlarmScanLimit) {
		return plugin.EvidenceBlock{}, err
	}
	hour := time.UnixMilli(now).In(model.ReportZone).Hour()
	period := "夜间时段(22:00-06:00)"
	if hour >= 6 && hour < 19 {
		period = "日间施工/作业活跃时段(06:00-19:00)"
	} else if hour >= 19 && hour < 22 {
		period = "晚间餐饮/生活时段(19:00-22:00)"
	}
	data := map[string]any{
		"triggeredLocalHour": hour,
		"timePeriodHint":     period,
		"last30dAlarms":      total30d,
		"last30dFalseAlarms": false30d,
		"last30dRealFires":   real30d,
	}
	if total30d > 0 {
		data["falseAlarmRatio"] = float64(false30d) / float64(total30d)
	}
	return plugin.EvidenceBlock{Key: "smokeFalseAlarmPattern", Title: p.Name(), Data: data}, nil
}

// 4. water_system_correlation: correlates water pressure/level devices across the tenant.
type waterSystemCorrelationProvider struct{ engine *core.Engine }

func (p *waterSystemCorrelationProvider) ID() string   { return "water_system_correlation" }
func (p *waterSystemCorrelationProvider) Name() string { return "消防水系统跨设备关联" }
func (p *waterSystemCorrelationProvider) Match(req plugin.DiagnosisRequest) bool {
	cat := strings.ToLower(req.DeviceCategory)
	at := strings.ToUpper(req.AlarmType)
	return strings.Contains(cat, "water") || strings.Contains(at, "PRESSURE") || strings.Contains(at, "WATER")
}
func (p *waterSystemCorrelationProvider) Collect(ctx context.Context, req plugin.DiagnosisRequest) (plugin.EvidenceBlock, error) {
	now := req.TriggeredAt
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	since2h := now - 2*60*60*1000
	var peerAlarms []map[string]any
	sameBuildingCount, peerCount, scanned := 0, 0, 0
	err := p.engine.Repo.EachAlarm(ctx, ports.AlarmFilter{TenantID: req.TenantID, Start: since2h, End: now, Summary: true}, func(a model.Alarm) error {
		if scanned >= alarmContextHistoryScan {
			return errAlarmScanLimit
		}
		scanned++
		if a.ID == req.AlarmID || a.DeviceID == req.DeviceID || a.LastTriggeredAt < since2h || a.LastTriggeredAt > now {
			return nil
		}
		at := strings.ToUpper(a.AlarmType)
		if strings.Contains(at, "PRESSURE") || strings.Contains(at, "WATER") || strings.Contains(at, "PUMP") {
			sameBuilding := req.BuildingID != "" && a.Location != nil && a.Location.BuildingID == req.BuildingID
			if req.BuildingID != "" && !sameBuilding {
				return nil
			}
			if req.SiteID != "" && (a.Location == nil || a.Location.UnitID != req.SiteID) {
				return nil
			}
			peerCount++
			if sameBuilding {
				sameBuildingCount++
			}
			if len(peerAlarms) < 10 {
				peerAlarms = append(peerAlarms, map[string]any{
					"alarmId":         a.ID,
					"deviceId":        a.DeviceID,
					"deviceName":      a.DeviceName,
					"alarmType":       a.AlarmType,
					"status":          a.Status,
					"sameBuilding":    sameBuilding,
					"lastTriggeredAt": a.LastTriggeredAt,
				})
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errAlarmScanLimit) {
		return plugin.EvidenceBlock{}, err
	}
	return plugin.EvidenceBlock{
		Key:   "waterSystemCorrelation",
		Title: p.Name(),
		Data: map[string]any{
			"windowMinutes":        120,
			"concurrentPeerAlarms": peerCount,
			"sameBuildingPeers":    sameBuildingCount,
			"peers":                peerAlarms,
			"hint":                 "若同建筑/同管网多台水压或液位设备同步失压，优先排查稳压泵、主阀门或干管爆漏；仅单台异常优先核查传感器接线与表计本身。",
		},
	}, nil
}

// 5. electrical_fire_trend: checks residual current / cable temperature trend.
type electricalFireTrendProvider struct{ engine *core.Engine }

func (p *electricalFireTrendProvider) ID() string   { return "electrical_fire_trend" }
func (p *electricalFireTrendProvider) Name() string { return "电气火灾基线漂移分析" }
func (p *electricalFireTrendProvider) Match(req plugin.DiagnosisRequest) bool {
	cat := strings.ToLower(req.DeviceCategory)
	at := strings.ToUpper(req.AlarmType)
	return strings.Contains(cat, "electric") || strings.Contains(at, "CURRENT") || strings.Contains(at, "ELECTRIC") || strings.Contains(at, "CABLE")
}
func (p *electricalFireTrendProvider) Collect(ctx context.Context, req plugin.DiagnosisRequest) (plugin.EvidenceBlock, error) {
	now := req.TriggeredAt
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	since24h := now - int64(24*time.Hour/time.Millisecond)
	var points []map[string]any
	var property string
	for _, key := range []string{"residual_current", "residual_current_ma", "temperature", "temperature_c"} {
		values, err := p.engine.Repo.PropertyHistory(ctx, req.TenantID, req.DeviceID, key, since24h, now, 50)
		if err != nil {
			return plugin.EvidenceBlock{}, err
		}
		if len(values) > 0 {
			points = values
			property = key
			break
		}
	}
	if len(points) == 0 {
		return plugin.EvidenceBlock{}, nil
	}
	minVal, maxVal := 0.0, 0.0
	var first, last float64
	count := 0
	for _, pt := range points {
		v, ok := toFloat(pt["value"])
		if !ok {
			continue
		}
		if count == 0 {
			minVal, maxVal, first = v, v, v
		}
		if v < minVal {
			minVal = v
		}
		if v > maxVal {
			maxVal = v
		}
		last = v
		count++
	}
	if count == 0 {
		return plugin.EvidenceBlock{}, nil
	}
	return plugin.EvidenceBlock{
		Key:   "electricalFireTrend",
		Title: p.Name(),
		Data: map[string]any{
			"windowHours": 24, "property": property, "points": points,
			"samples":    count,
			"firstValue": first,
			"lastValue":  last,
			"minValue":   minVal,
			"maxValue":   maxVal,
			"delta":      last - first,
		},
	}, nil
}

// 6. spatial_storm_correlation: aggregates concurrent alarms in the same
// building or floor within 10 minutes so cloud AI distinguishes localized single-
// sensor faults from area-wide fire/smoke spread, construction dust, or power/bus outages.
type spatialStormCorrelationProvider struct{ engine *core.Engine }

func (p *spatialStormCorrelationProvider) ID() string { return "spatial_storm_correlation" }
func (p *spatialStormCorrelationProvider) Name() string {
	return "同建筑/同楼层并发告警风暴关联"
}
func (p *spatialStormCorrelationProvider) Match(req plugin.DiagnosisRequest) bool {
	return req.BuildingID != "" || req.SiteID != ""
}
func (p *spatialStormCorrelationProvider) Collect(ctx context.Context, req plugin.DiagnosisRequest) (plugin.EvidenceBlock, error) {
	now := req.TriggeredAt
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	since10m := now - 10*60*1000
	var peers []map[string]any
	deviceSeen := map[string]bool{req.DeviceID: true}
	alarmTypes := map[string]int{}
	sameFloorCount := 0
	sameBuildingCount := 0
	scanned := 0
	err := p.engine.Repo.EachAlarm(ctx, ports.AlarmFilter{TenantID: req.TenantID, Start: since10m, End: now, Summary: true}, func(a model.Alarm) error {
		if scanned >= alarmContextHistoryScan {
			return errAlarmScanLimit
		}
		scanned++
		if a.ID == req.AlarmID || a.LastTriggeredAt < since10m || a.LastTriggeredAt > now {
			return nil
		}
		if a.Location == nil {
			return nil
		}
		if req.BuildingID != "" && a.Location.BuildingID != req.BuildingID {
			return nil
		}
		if req.SiteID != "" && a.Location.UnitID != req.SiteID {
			return nil
		}
		sameBuildingCount++
		sameFloor := req.FloorID != "" && a.Location.FloorID == req.FloorID
		if sameFloor {
			sameFloorCount++
		}
		deviceSeen[a.DeviceID] = true
		alarmTypes[a.AlarmType]++
		if len(peers) < 10 {
			peers = append(peers, map[string]any{
				"alarmId":    a.ID,
				"deviceId":   a.DeviceID,
				"deviceName": a.DeviceName,
				"alarmType":  a.AlarmType,
				"level":      a.AlarmLevel,
				"floor":      a.Location.FloorName,
				"sameFloor":  sameFloor,
				"at":         a.LastTriggeredAt,
			})
		}
		return nil
	})
	if err != nil && !errors.Is(err, errAlarmScanLimit) {
		return plugin.EvidenceBlock{}, err
	}
	if sameBuildingCount == 0 {
		return plugin.EvidenceBlock{}, nil
	}
	return plugin.EvidenceBlock{
		Key:   "spatialStormCorrelation",
		Title: p.Name(),
		Data: map[string]any{
			"windowMinutes":     10,
			"isStorm":           sameBuildingCount >= 2,
			"concurrentDevices": len(deviceSeen),
			"sameBuildingPeers": sameBuildingCount,
			"sameFloorPeers":    sameFloorCount,
			"alarmTypeCounts":   alarmTypes,
			"peers":             peers,
			"hint":              "同楼层多台探测器短时并发告警高度疑似真实火情扩散、施工扬尘或供电/总线故障，应优先做区域级核查而非单点排查。",
		},
	}, nil
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}
