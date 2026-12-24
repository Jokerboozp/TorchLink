package aiworkflow

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
)

func TestHealthInspectionGatewayCascadeAndCriticalElevation(t *testing.T) {
	e, repo, _ := newBusinessEngine(t, nil)
	reg := plugin.NewRegistry(nil)
	RegisterDefaultPlugins(reg, e.Engine)
	e.Service.Plugins = reg
	ctx := context.Background()
	now := time.Now().UnixMilli()

	_ = repo.SaveProduct(ctx, model.Product{ID: "p-gw", TenantID: "t1", Name: "消防网关", Category: "gateway"})
	_ = repo.SaveProduct(ctx, model.Product{ID: "p-water", TenantID: "t1", Name: "水系统监测", Category: "water_pressure"})

	// Offline gateway with 3 offline children (1 of which has an active alarm).
	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "gw-1", TenantID: "t1", ProductID: "p-gw", Name: "1号楼网关", DeviceRole: "GATEWAY", Status: "ENABLED", AccessKey: "ak-gw-1"})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "p-gw", DeviceID: "gw-1", BusinessStatus: "OFFLINE", LastSeenAt: now - 3600_000})

	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("child-%d", i)
		_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: id, TenantID: "t1", ProductID: "p-water", Name: "子设备" + id, DeviceRole: "CHILD", GatewayID: "gw-1", Status: "ENABLED", AccessKey: "ak-" + id})
		_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "p-water", DeviceID: id, BusinessStatus: "OFFLINE", LastSeenAt: now - 3600_000})
	}
	_, _, _ = repo.UpsertAlarm(ctx, model.Alarm{
		ID: "a-child-3", TenantID: "t1", RuleID: "r1", DeviceID: "child-3", AlarmType: "PRESSURE_LOW", AlarmLevel: "HIGH", Status: "ACTIVE",
		FirstTriggeredAt: now, LastTriggeredAt: now,
	})

	// Online device with low pressure_mpa + low water_level (>=2 HIGH findings -> CRITICAL).
	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "water-crit", TenantID: "t1", ProductID: "p-water", Name: "消防水箱水压表", DeviceRole: "DIRECT", Status: "ENABLED", AccessKey: "ak-water-crit"})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "p-water", DeviceID: "water-crit", BusinessStatus: "ONLINE", LastSeenAt: now})
	_ = repo.SaveStandardMessage(ctx, model.StandardMessage{
		MessageID: "m-wc", RawMessageID: "r-wc", TenantID: "t1", ProductID: "p-water", DeviceID: "water-crit",
		MessageType: "PROPERTY_REPORT", Timestamp: now,
		Properties: map[string]any{"pressure_mpa": 0.08, "water_level": 0.65},
	})

	// Online device with an active CRITICAL alarm -> CRITICAL.
	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "alarm-crit", TenantID: "t1", ProductID: "p-water", Name: "严重告警设备", DeviceRole: "DIRECT", Status: "ENABLED", AccessKey: "ak-alarm-crit"})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "p-water", DeviceID: "alarm-crit", BusinessStatus: "ALARM", LastSeenAt: now})
	_, _, _ = repo.UpsertAlarm(ctx, model.Alarm{
		ID: "a-crit", TenantID: "t1", RuleID: "r2", DeviceID: "alarm-crit", AlarmType: "FIRE_ALARM", AlarmLevel: "CRITICAL", Status: "ACTIVE",
		FirstTriggeredAt: now, LastTriggeredAt: now,
	})

	report, err := e.scanHealth(ctx, plugin.InspectionRequest{TenantID: "t1", Now: now}, nil)
	if err != nil {
		t.Fatalf("scanHealth failed: %v", err)
	}
	byID := map[string]model.DeviceHealthItem{}
	for _, item := range report.Items {
		byID[item.DeviceID] = item
	}

	gw := byID["gw-1"]
	if gw.Severity != "CRITICAL" || !strings.Contains(strings.Join(gw.Findings, ";"), "影响 3 台子设备离线") {
		t.Fatalf("gateway should be CRITICAL with cascade count, got: %+v", gw)
	}
	for _, id := range []string{"child-1", "child-2"} {
		ch := byID[id]
		if ch.Severity != "LOW" || !strings.Contains(strings.Join(ch.Findings, ";"), "所属主设备离线（级联影响）") {
			t.Fatalf("cascade child %s should be downgraded to LOW, got: %+v", id, ch)
		}
	}
	ch3 := byID["child-3"]
	if ch3.Severity == "LOW" || !strings.Contains(strings.Join(ch3.Findings, ";"), "所属主设备离线（级联影响）") {
		t.Fatalf("cascade child-3 with active alarm must not be downgraded to LOW, got: %+v", ch3)
	}
	if byID["water-crit"].Severity != "CRITICAL" {
		t.Fatalf("device with >=2 HIGH findings (pressure_mpa + water_level) should be CRITICAL, got: %+v", byID["water-crit"])
	}
	if byID["alarm-crit"].Severity != "CRITICAL" {
		t.Fatalf("device with active CRITICAL alarm should be CRITICAL, got: %+v", byID["alarm-crit"])
	}
	if report.Counts["critical"] != 3 {
		t.Fatalf("counts[critical] = %d, want 3 (counts=%+v)", report.Counts["critical"], report.Counts)
	}
}

func TestHealthInspectionPDFPaginationAndBadgeColor(t *testing.T) {
	longAdvice := strings.Repeat("1. 请优先核查 1 号楼消防网关供电与网络链路，排查级联离线影响，并同步复核消防水箱液位与管网静压。\n", 35)
	report := model.DeviceHealthReport{
		TenantID:    "t1",
		GeneratedAt: time.Now().UnixMilli(),
		Summary:     "共检查 2 个设备，发现 1 个严重风险。",
		AIAdvice:    longAdvice,
		Counts:      map[string]int{"total": 2, "healthy": 1, "attention": 1, "critical": 1, "offline": 1, "activeAlarms": 1},
		Items: []model.DeviceHealthItem{
			{DeviceID: "gw-1", DeviceName: "1号楼网关", ProductID: "p-gw", BusinessStatus: "OFFLINE", DataStatus: "STALE", Severity: "CRITICAL", ActiveAlarmCount: 1, Findings: []string{"影响 3 台子设备离线"}},
			{DeviceID: "child-1", DeviceName: "子设备1", ProductID: "p-water", BusinessStatus: "OFFLINE", DataStatus: "STALE", Severity: "LOW", Findings: []string{"所属主设备离线（级联影响）"}},
		},
	}
	pdfBytes, err := core.RenderHealthInspectionPDF(report)
	if err != nil {
		t.Fatalf("RenderHealthInspectionPDF failed: %v", err)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.4")) {
		t.Fatalf("invalid PDF header")
	}
	// Long AIAdvice must paginate onto at least 2 overview pages plus the detail page (>=3 pages total).
	pageCount := bytes.Count(pdfBytes, []byte("/Type /Page "))
	if pageCount < 3 {
		t.Fatalf("expected >=3 pages for long AIAdvice + detail table, got %d", pageCount)
	}
	// Severity badge must use dark red foreground (0.710 0.200 0.180 rg), not light tint (1.000 0.940 0.940 rg).
	if bytes.Contains(pdfBytes, []byte("1.000 0.940 0.940 rg\nBT")) {
		t.Fatalf("severity badge still draws text with light tint color")
	}
	if !bytes.Contains(pdfBytes, []byte("0.710 0.200 0.180 rg\nBT")) {
		t.Fatalf("expected dark red foreground color for CRITICAL badge text")
	}
}

func TestScopedInspectionPurityComponentPointsAndRepeatedFindingDiff(t *testing.T) {
	e, repo, _ := newBusinessEngine(t, nil)
	reg := plugin.NewRegistry(nil)
	RegisterDefaultPlugins(reg, e.Engine)
	e.Service.Plugins = reg
	ctx := context.Background()
	now := time.Now().UnixMilli()

	minVal, maxVal := 0.0, 100.0
	_ = repo.SaveProduct(ctx, model.Product{
		ID: "p-panel", TenantID: "t1", Name: "报警主机", Category: "fire_panel",
		ThingModel: &model.ThingModel{Properties: []model.ThingField{{Identifier: "temp", Name: "温度", DataType: "number", Min: &minVal, Max: &maxVal}}},
	})
	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "gw-off", TenantID: "t1", ProductID: "p-panel", Name: "离线网关", DeviceRole: "GATEWAY", Status: "ENABLED", AccessKey: "ak-gw-off"})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "p-panel", DeviceID: "gw-off", BusinessStatus: "OFFLINE", LastSeenAt: now - 3600_000})

	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "child-comp", TenantID: "t1", ProductID: "p-panel", Name: "组件设备", DeviceRole: "CHILD", GatewayID: "gw-off", Status: "ENABLED", AccessKey: "ak-child-comp"})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "p-panel", DeviceID: "child-comp", BusinessStatus: "OFFLINE", LastSeenAt: now - 3600_000})
	_, _, _ = repo.UpsertAlarm(ctx, model.Alarm{ID: "a-crit-1", TenantID: "t1", RuleID: "r1", DeviceID: "child-comp", AlarmType: "FIRE", AlarmLevel: "CRITICAL", Status: "ACTIVE", FirstTriggeredAt: now, LastTriggeredAt: now})

	_, _ = repo.SaveSiteState(ctx, "t1", model.SiteState{}, model.SiteState{
		Revision:  1,
		Units:     []model.SiteUnit{{SiteRecord: model.SiteRecord{ID: "u1"}, Name: "园区"}},
		Buildings: []model.SiteBuilding{{SiteRecord: model.SiteRecord{ID: "b1"}, UnitID: "u1", Name: "1号楼"}},
		Points: []model.SitePoint{
			{SiteRecord: model.SiteRecord{ID: "pt-comp"}, UnitID: "u1", BuildingID: "b1", DeviceID: "child-comp", ComponentID: "ch-01"},
		},
	})

	// Scoped run for ["sensor_stuck"] on building b1 must:
	// 1. Include child-comp via its component-only site point,
	// 2. Skip baseline offline/alarm findings and gateway cascade (so child-comp is INFO with no sensor_stuck issues).
	scoped, err := e.scanHealth(ctx, plugin.InspectionRequest{TenantID: "t1", SiteID: "u1", BuildingID: "b1", Checkers: []string{"sensor_stuck"}, Now: now}, nil)
	if err != nil {
		t.Fatalf("scoped scanHealth failed: %v", err)
	}
	if len(scoped.Items) != 1 || scoped.Items[0].DeviceID != "child-comp" || scoped.Items[0].BuildingID != "b1" {
		t.Fatalf("component-only site point missing from scoped scan: %+v", scoped.Items)
	}
	if scoped.Items[0].Severity != "INFO" {
		t.Fatalf("scoped sensor_stuck scan leaked baseline offline/alarm severity: %+v", scoped.Items[0])
	}

	// Normalized repeated-finding diff: battery reading changed from 18.5% -> 15.2%, still matched as repeated.
	_, _ = repo.CreateHealthInspectionJob(ctx, model.HealthInspectionJob{
		ID: "prev-job", TenantID: "t1", Status: "succeeded", StartedAt: now - 3600_000, UpdatedAt: now - 3600_000,
		Report: model.DeviceHealthReport{
			TenantID: "t1", GeneratedAt: now - 3600_000,
			Scope: model.InspectionScope{SiteID: "u1", BuildingID: "b1", Checkers: []string{"degradation_trend"}},
			Items: []model.DeviceHealthItem{
				{
					DeviceID: "child-comp", Severity: "MEDIUM",
					Findings: []string{"[degradation_trend] 电池电量偏低（18.5%），建议安排现场更换"},
				},
			},
		},
	})
	_ = repo.SaveStandardMessage(ctx, model.StandardMessage{
		MessageID: "m-bat", RawMessageID: "r-bat", TenantID: "t1", ProductID: "p-panel", DeviceID: "child-comp",
		MessageType: "PROPERTY_REPORT", Timestamp: now,
		Properties: map[string]any{"battery_pct": 15.2},
	})
	next, err := e.scanHealth(ctx, plugin.InspectionRequest{TenantID: "t1", SiteID: "u1", BuildingID: "b1", Checkers: []string{"degradation_trend"}, Now: now}, nil)
	if err != nil {
		t.Fatalf("repeat scanHealth failed: %v", err)
	}
	if len(next.Items) != 1 || len(next.Items[0].RepeatedFindings) != 1 || next.Counts["repeated"] != 1 {
		t.Fatalf("changing numeric measurement should match as repeated finding: items=%+v counts=%+v", next.Items, next.Counts)
	}
}
