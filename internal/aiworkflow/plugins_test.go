package aiworkflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

func TestFireSafetyDiagnosisProvidersAndRootCauseFeedbackLoop(t *testing.T) {
	e, repo, _ := newBusinessEngine(t, nil)
	reg := plugin.NewRegistry(nil)
	RegisterDefaultPlugins(reg, e.Engine)
	e.Plugins = reg
	ctx := context.Background()
	now := time.Now().UnixMilli()

	minVal, maxVal := 0.0, 2000.0
	_ = repo.SaveProduct(ctx, model.Product{
		ID:       "prod-smoke",
		TenantID: "t1",
		Name:     "智慧烟感",
		Category: "smoke_detector",
		ThingModel: &model.ThingModel{
			Properties: []model.ThingField{{Identifier: "smoke_ppm", Name: "烟雾浓度", DataType: "number", Unit: "ppm", Min: &minVal, Max: &maxVal}},
		},
		Metadata: map[string]any{"faultCodes": map[string]string{"E01": "烟室污染"}},
	})
	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{
		ID: "dev-smoke-1", TenantID: "t1", ProductID: "prod-smoke", Name: "3楼烟感", Status: "ENABLED", AccessKey: "k1",
	})
	// Historical verified root cause saved by operator -> must feed back into domainEvidence!
	_, _, _ = repo.UpsertAlarm(ctx, model.Alarm{
		ID: "a-prev-1", TenantID: "t1", RuleID: "r1", DeviceID: "dev-smoke-1", AlarmType: "SMOKE_DETECTED", Status: "CLOSED",
		LastTriggeredAt: now - 2*86_400_000,
		Disposition: &model.AlarmDisposition{
			Result:            model.DispositionFalseAlarm,
			RootCauseCategory: "CONSTRUCTION_DUST",
			RootCauseDetail:   "走廊吊顶施工粉尘",
			VerifiedAt:        now - 2*86_400_000,
		},
	})
	current := model.Alarm{
		ID: "a-now-1", TenantID: "t1", RuleID: "r1", DeviceID: "dev-smoke-1", AlarmType: "SMOKE_DETECTED", AlarmLevel: "HIGH", Status: "ACTIVE",
		FirstTriggeredAt: now, LastTriggeredAt: now,
	}
	c := e.buildAlarmContext(ctx, current)
	raw, _ := json.Marshal(c.payload())
	text := string(raw)
	for _, want := range []string{"domainEvidence", "protocolSemantics", "烟室污染", "verifiedRootCauseMemory", "CONSTRUCTION_DUST", "smokeFalseAlarmPattern"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in alarm diagnosis context, got: %s", want, text)
		}
	}
}

func TestTwoStageInspectionCheckersScanFullFleet(t *testing.T) {
	e, repo, _ := newBusinessEngine(t, func(req ports.AIWorkflowRequest) (string, error) {
		return "按优先级修复：1. 水压失压；2. 离线设备；3. 高频误报烟感", nil
	})
	reg := plugin.NewRegistry(nil)
	RegisterDefaultPlugins(reg, e.Engine)
	e.Plugins = reg
	ctx := localAIContext(context.Background())
	now := time.Now().UnixMilli()

	minP, maxP := 0.0, 2500.0
	_ = repo.SaveProduct(ctx, model.Product{
		ID: "prod-water", TenantID: "t1", Name: "管网水压表", Category: "water_pressure",
		ThingModel: &model.ThingModel{Properties: []model.ThingField{{Identifier: "pressure_kpa", Name: "水压", DataType: "number", Min: &minP, Max: &maxP}}},
	})
	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "d-off", TenantID: "t1", ProductID: "prod-water", Name: "离线表", Status: "ENABLED", AccessKey: "k1"})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", DeviceID: "d-off", ProductID: "prod-water", BusinessStatus: "OFFLINE", LastSeenAt: now - 48*3600*1000})

	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "d-low", TenantID: "t1", ProductID: "prod-water", Name: "低压表", Status: "ENABLED", AccessKey: "k2"})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", DeviceID: "d-low", ProductID: "prod-water", BusinessStatus: "ONLINE", LastSeenAt: now})
	_ = repo.SaveStandardMessage(ctx, model.StandardMessage{
		MessageID: "m-low", RawMessageID: "r-low", TenantID: "t1", ProductID: "prod-water", DeviceID: "d-low",
		MessageType: model.MessageType("PROPERTY_REPORT"), Timestamp: now,
		Properties: map[string]any{"pressure_kpa": 80.0, "battery_pct": 12.0},
	})

	for i := range 3 {
		_, _, _ = repo.UpsertAlarm(ctx, model.Alarm{
			ID: "a-noise-" + string(rune('0'+i)), TenantID: "t1", RuleID: "r-noise-" + string(rune('0'+i)), DeviceID: "d-low",
			AlarmType: "SMOKE_DETECTED", Status: "CLOSED", LastTriggeredAt: now - int64(i+1)*86_400_000,
			Disposition: &model.AlarmDisposition{Result: model.DispositionFalseAlarm, VerifiedAt: now},
		})
	}

	findings, err := e.RunDeterministicCheckers(ctx, plugin.InspectionRequest{TenantID: "t1", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range findings {
		seen[f.CheckerID] = true
	}
	for _, want := range []string{"offline_comm", "degradation_trend", "alarm_noise"} {
		if !seen[want] {
			t.Fatalf("expected checker %q finding, got findings=%+v", want, findings)
		}
	}

	report, err := e.InspectDeviceHealth(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if report.Counts["attention"] < 2 || report.AIAdvice == "" {
		t.Fatalf("unexpected two-stage inspection report: counts=%+v advice=%q", report.Counts, report.AIAdvice)
	}
}
