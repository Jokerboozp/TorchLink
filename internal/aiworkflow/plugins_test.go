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
	e, repo, _ := newBusinessEngine(t, func(req ports.AIWorkflowRequest) (string, error) {
		return `{"summary":"核实粉尘","riskLevel":"high","causes":[{"reason":"施工","category":"CONSTRUCTION_DUST","confidence":0.9,"evidenceKeys":["verifiedRootCauseMemory","alarm","invented"]}],"suspectedFalseAlarm":true,"falseAlarmBasis":"历史记录"}`, nil
	})
	reg := plugin.NewRegistry(nil)
	RegisterDefaultPlugins(reg, e.Engine)
	e.Service.Plugins = reg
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
	analysis, err := e.runAlarmAnalysisWorkflow(localAIContext(ctx), current, c, nil, false)
	if err != nil || len(analysis.Causes) != 1 || len(analysis.Causes[0].EvidenceKeys) != 2 || len(analysis.Providers) < 3 || analysis.SuspectedFalseAlarm == nil || !*analysis.SuspectedFalseAlarm {
		t.Fatalf("unexpected evidence: %+v, %v", analysis, err)
	}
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
	e.Service.Plugins = reg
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
	if report.Counts["HIGH"]+report.Counts["CRITICAL"] == 0 || report.Counts["attention"] < 2 || report.AIAdvice == "" {
		t.Fatalf("unexpected two-stage inspection report: counts=%+v advice=%q", report.Counts, report.AIAdvice)
	}
}

func TestInspectionTrendUsesChronologicalHistory(t *testing.T) {
	e, repo, _ := newBusinessEngine(t, nil)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "d", TenantID: "t1", ProductID: "p", Name: "压力表", Status: "ENABLED"}); err != nil {
		t.Fatal(err)
	}
	for i, v := range []float64{100, 90, 80, 70} {
		id := string(rune('a' + i))
		if err := repo.SaveStandardMessage(ctx, model.StandardMessage{MessageID: id, RawMessageID: id, TenantID: "t1", DeviceID: "d", ProductID: "p", Timestamp: now - int64(3-i)*2*86400000, MessageType: "PROPERTY_REPORT", Properties: map[string]any{"battery_pct": v, "pressure_kpa": v * 4, "residual_current": (110 - v) * 4}}); err != nil {
			t.Fatal(err)
		}
	}
	f, err := e.RunDeterministicCheckers(ctx, plugin.InspectionRequest{TenantID: "t1", Now: now, Checkers: []string{"degradation_trend"}})
	if err != nil || len(f) != 3 {
		t.Fatalf("expected three trends, got %v, %v", f, err)
	}
}

type failedInspection struct{}

func (failedInspection) ID() string   { return "failed" }
func (failedInspection) Name() string { return "测试巡检" }
func (failedInspection) Check(context.Context, plugin.InspectionRequest) ([]plugin.InspectionFinding, error) {
	return nil, context.DeadlineExceeded
}

func TestInspectionTargetsAndPartialFailures(t *testing.T) {
	e, repo, _ := newBusinessEngine(t, nil)
	ctx := context.Background()
	reg := plugin.NewRegistry(nil)
	RegisterDefaultPlugins(reg, e.Engine)
	reg.RegisterInspection(failedInspection{})
	e.Service.Plugins = reg
	now := time.Now().UnixMilli() + 5000
	low, high := 0.0, 100.0
	if err := repo.SaveProduct(ctx, model.Product{TenantID: "t", ID: "p", Category: "water_pressure", ThingModel: &model.ThingModel{Properties: []model.ThingField{{Identifier: "pressure", Min: &low, Max: &high}}}}); err != nil {
		t.Fatal(err)
	}
	points := []model.SitePoint{}
	for i, id := range []string{"selected", "elsewhere"} {
		if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{TenantID: "t", ID: id, ProductID: "p", Status: "ENABLED", AccessKey: id}); err != nil {
			t.Fatal(err)
		}
		points = append(points, model.SitePoint{SiteRecord: model.SiteRecord{ID: id}, DeviceID: id, UnitID: "unit", BuildingID: []string{"one", "two"}[i]})
		if err := repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t", DeviceID: id, ProductID: "p", BusinessStatus: "ONLINE", LastSeenAt: now - 100}); err != nil {
			t.Fatal(err)
		}
		for j := range 7 {
			if err := repo.SaveDeviceStateEvent(ctx, model.DeviceState{TenantID: "t", DeviceID: id, BusinessStatus: []string{"ONLINE", "OFFLINE"}[j%2]}); err != nil {
				t.Fatal(err)
			}
		}
		for j, value := range []int{10, 70} {
			key := id + string(rune('a'+j))
			if err := repo.SaveStandardMessage(ctx, model.StandardMessage{TenantID: "t", DeviceID: id, ProductID: "p", MessageID: key, RawMessageID: key, Timestamp: now - int64(2-j)*60000, Properties: map[string]any{"pressure": value}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if ok, err := repo.SaveSiteState(ctx, "t", model.SiteState{}, model.SiteState{Revision: 1, Points: points}); !ok || err != nil {
		t.Fatal(err)
	}
	req := plugin.InspectionRequest{TenantID: "t", SiteID: "unit", BuildingID: "one", DeviceCategory: "water_pressure", Now: now, Checkers: []string{"offline_comm", "sensor_stuck"}}
	got, err := e.scanHealth(ctx, req, nil)
	if err != nil || len(got.Items) != 1 || got.Items[0].DeviceID != "selected" || len(got.Items[0].Evidence) != 2 {
		t.Fatalf("targeted report %+v, %v", got, err)
	}
	req.Checkers = []string{"failed"}
	got, err = e.scanHealth(ctx, req, nil)
	if err != nil || got.Counts["healthy"] != 0 || got.Counts["unchecked"] != 1 || len(got.Warnings) == 0 || got.Checks[0].Status != "failed" {
		t.Fatalf("failure hidden: %+v, %v", got, err)
	}
	req.DeviceCategory = "other"
	got, err = e.scanHealth(ctx, req, nil)
	if err != nil || len(got.Items) != 0 {
		t.Fatal("category filter widened the report")
	}
}

type stubVisionRuntime struct{ cfg ports.AIPluginConfig }

func (s stubVisionRuntime) Chat(context.Context, string, string) (string, error) { return "", nil }
func (s stubVisionRuntime) Health(context.Context) error                         { return nil }
func (s stubVisionRuntime) CurrentConfig() ports.AIPluginConfig                  { return s.cfg }

func TestVisualAttachmentProviderGuards(t *testing.T) {
	e, repo, _ := newBusinessEngine(t, nil)
	ctx := context.Background()
	p := &visualAttachmentProvider{engine: e.Engine}

	// Disabled when supportsVision is false (default).
	e.Engine.AI = stubVisionRuntime{cfg: ports.AIPluginConfig{Provider: "deepseek", Model: "deepseek-chat", SupportsVision: false}}
	if p.Match(plugin.DiagnosisRequest{TenantID: "t1", AlarmID: "a1"}) {
		t.Fatal("expected visual provider not to match when supportsVision=false")
	}

	// Enabled when supportsVision is true; keeps at most 2 images <= 512KiB and skips oversized/non-image.
	e.Engine.AI = stubVisionRuntime{cfg: ports.AIPluginConfig{Provider: "openai-compatible", Model: "qwen-vl-max", SupportsVision: true}}
	if !p.Match(plugin.DiagnosisRequest{TenantID: "t1", AlarmID: "a1"}) {
		t.Fatal("expected visual provider to match when supportsVision=true")
	}
	_, _, _ = repo.UpsertAlarm(ctx, model.Alarm{
		ID: "a1", TenantID: "t1", DeviceID: "d1", RuleID: "r1", AlarmType: "SMOKE_DETECTED", AlarmLevel: "HIGH", Status: "ACTIVE",
		Attachments: []model.AlarmAttachment{
			{ID: "img-old", Name: "old.jpg", ContentType: "image/jpeg", Size: 100 << 10},
			{ID: "doc-pdf", Name: "note.pdf", ContentType: "application/pdf", Size: 50 << 10},
			{ID: "img-1", Name: "snap1.jpg", ContentType: "image/jpeg", Size: 120 << 10},
			{ID: "img-2", Name: "snap2.png", ContentType: "image/png", Size: 200 << 10},
			{ID: "img-big", Name: "big.jpg", ContentType: "image/jpeg", Size: 900 << 10},
		},
	})
	block, err := p.Collect(ctx, plugin.DiagnosisRequest{TenantID: "t1", AlarmID: "a1"})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := block.Data.(map[string]any)
	if block.Key != "visualAttachments" || data["imageCount"] != 2 || data["skippedOversized"] != 1 {
		t.Fatalf("unexpected visual evidence block: %+v", block)
	}
}
