package core

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

func TestGengineExpressionAndSafety(t *testing.T) {
	message := model.StandardMessage{TenantID: "t1", ProductID: "p1", Properties: map[string]any{"temperature": 88.5, "smoke": true}}
	rule := model.AlarmRule{TenantID: "t1", ProductID: "p1", Enabled: true, Expression: `Properties["temperature"] > 80 && Properties["smoke"] == true`}
	matched, err := EvaluateGengineExpression(rule.Expression, message)
	if err != nil || !matched {
		t.Fatalf("expected controlled Gengine expression to match: matched=%v err=%v", matched, err)
	}
	if err := ValidateGengineExpression(`system("rm")`); err == nil {
		t.Fatal("expected unsafe expression to be rejected")
	}
}

func TestReplayRejectsExcessiveRateBeforeSaving(t *testing.T) {
	e := newRuleTestEngine(t, memory.NewRepository(), &ruleTestClock{now: time.Unix(1000, 0)})
	// Avoid starting the crashing goroutine on the unfixed implementation: a
	// repository probe records whether invalid input reaches persistence.
	probe := &replaySaveProbe{Repository: e.Repo}
	e.Repo = probe
	for _, rate := range []int{10001, 1000000001, int(^uint(0) >> 1)} {
		probe.saved = false
		_, err := e.StartReplay(context.Background(), model.ReplayRequest{TenantID: "t", Start: 1, End: 2, Mode: "DRY_RUN", RatePerSecond: rate})
		if err == nil || probe.saved {
			t.Errorf("rate %d must be rejected before saving: saved=%v err=%v", rate, probe.saved, err)
		}
	}
	for _, rate := range []int{0, -1, 1, 10000} {
		probe.saved = false
		_, _ = e.StartReplay(context.Background(), model.ReplayRequest{TenantID: "t", Start: 1, End: 2, Mode: "DRY_RUN", RatePerSecond: rate})
		if !probe.saved {
			t.Errorf("valid/default rate %d did not reach persistence", rate)
		}
	}
}

type replaySaveProbe struct {
	ports.Repository
	saved bool
}

func (p *replaySaveProbe) ReserveReplay(context.Context, model.ReplayRequest, int, int, int64, int64) error {
	p.saved = true
	return fmt.Errorf("persistence probe")
}

func (p *replaySaveProbe) SaveReplay(context.Context, model.ReplayRequest) error {
	p.saved = true
	return fmt.Errorf("persistence probe")
}

func TestRuleDraftValidatesThingModelAndConflicts(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	archive, _ := local.NewArchive(t.TempDir())
	engine := New(repo, archive, local.NewBus(), local.NewRealtime(), parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	product := model.Product{ID: "p1", TenantID: "t1", Metadata: map[string]any{"properties": []any{map[string]any{"id": "temperature"}}}}
	if err := repo.SaveProduct(ctx, product); err != nil {
		t.Fatal(err)
	}
	base := model.AlarmRule{ID: "r1", TenantID: "t1", ProductID: "p1", Name: "high temperature", AlarmType: "FIRE_RISK", Level: "HIGH", Match: "all", Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}}
	if err := repo.SaveRule(ctx, base); err != nil {
		t.Fatal(err)
	}
	draft := base
	draft.ID = "r2"
	draft.Name = "duplicate"
	_, conflicts, err := engine.ValidateRuleDraft(ctx, draft)
	if err != nil || len(conflicts) == 0 {
		t.Fatalf("expected conflict, got conflicts=%v err=%v", conflicts, err)
	}
	draft.Conditions[0].Field = "undeclared"
	if _, _, err = engine.ValidateRuleDraft(ctx, draft); err == nil {
		t.Fatal("expected undeclared thing-model field to fail")
	}
	draft.ProductID = ""
	draft.Conditions[0].Field = "temperature"
	draft.Actions = []model.RuleAction{{Type: "OPEN_PAGE", Page: "alarms"}}
	if _, _, err = engine.ValidateRuleDraft(ctx, draft); err != nil {
		t.Fatalf("expected allowlisted UI actions to pass: %v", err)
	}
	for _, page := range []string{"alarms", "inspection"} {
		draft.Actions = []model.RuleAction{{Type: "OPEN_PAGE", Page: page}}
		if _, _, err = engine.ValidateRuleDraft(ctx, draft); err != nil {
			t.Fatalf("expected %s UI action to pass: %v", page, err)
		}
	}
	for _, action := range []model.RuleAction{
		{Type: "DISABLE_DEVICE"},
		{Type: "DISABLE_DEVICE", DeviceID: "dev-1"},
		{Type: "MAINTENANCE_SILENCE", DurationMinutes: 60},
		{Type: "LOCATE_FLOORPLAN"},
		{Type: "QUERY_DEVICE", DeviceID: "dev-2"},
		{Type: "TRIGGER_AI_DIAGNOSIS"},
		{Type: "SNAPSHOT_EVIDENCE", WindowMinutes: 30},
		{Type: "DOWNLOAD_LOGS", WindowMinutes: 30},
		{Type: "OPEN_RAW_WINDOW", DeviceID: "dev-2", WindowMinutes: 60},
	} {
		draft.Actions = []model.RuleAction{action}
		if _, _, err = engine.ValidateRuleDraft(ctx, draft); err != nil {
			t.Fatalf("expected action %+v to pass: %v", action, err)
		}
	}
	draft.Actions = []model.RuleAction{{Type: "CAPTURE_CAMERA_SNAPSHOT"}}
	if _, _, err = engine.ValidateRuleDraft(ctx, draft); err != nil {
		t.Fatalf("expected CAPTURE_CAMERA_SNAPSHOT to pass validation: %v", err)
	}
	draft.Actions = []model.RuleAction{{Type: "DOWNLOAD_LOGS", WindowMinutes: 20000}}
	if _, _, err = engine.ValidateRuleDraft(ctx, draft); err == nil {
		t.Fatal("expected DOWNLOAD_LOGS windowMinutes > 10080 to fail")
	}
	draft.Actions = []model.RuleAction{{Type: "MAINTENANCE_SILENCE", DurationMinutes: 20000}}
	if _, _, err = engine.ValidateRuleDraft(ctx, draft); err == nil {
		t.Fatal("expected MAINTENANCE_SILENCE durationMinutes > 10080 to fail")
	}

	// Verify DISABLE_DEVICE executes within the rule's tenant and marks device offline.
	if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "dev-target", TenantID: "t1", ProductID: "p1", Name: "水泵控制箱", AccessKey: "ak-t1-target", Status: "ENABLED"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "dev-target", TenantID: "t2", ProductID: "p1", Name: "其他租户设备", AccessKey: "ak-t2-target", Status: "ENABLED"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "dev-silence", TenantID: "t1", ProductID: "p1", Name: "烟感探头", AccessKey: "ak-t1-silence", Status: "ENABLED"}); err != nil {
		t.Fatal(err)
	}
	snapCh := make(chan string, 1)
	engine.CaptureAlarmSnapshot = func(ctx context.Context, alarm model.Alarm) error {
		snapCh <- alarm.ID
		return nil
	}
	disableRule := model.AlarmRule{
		ID: "r-disable", TenantID: "t1", Name: "过温停机与取证", AlarmType: "HIGH_TEMPERATURE", Level: "CRITICAL",
		Match: "all", Enabled: true,
		Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 90}},
		Actions: []model.RuleAction{
			{Type: "DISABLE_DEVICE", DeviceID: "dev-target"},
			{Type: "MAINTENANCE_SILENCE", DeviceID: "dev-silence", DurationMinutes: 45},
			{Type: "SNAPSHOT_EVIDENCE", DeviceID: "dev-silence", WindowMinutes: 30},
			{Type: "CAPTURE_CAMERA_SNAPSHOT"},
		},
	}
	msg := model.StandardMessage{
		MessageID: "m-disable-1", TenantID: "t1", ProductID: "p1", DeviceID: "dev-sensor",
		MessageType: model.PropertyReport, Timestamp: engine.Clock.Now().UnixMilli(),
		Properties: map[string]any{"temperature": 95},
	}
	savedAlarm, _, err := engine.raiseRuleAlarm(ctx, disableRule, msg)
	if err != nil {
		t.Fatalf("raiseRuleAlarm: %v", err)
	}
	gotT1, err := repo.GetManagedDevice(ctx, "t1", "dev-target")
	if err != nil || gotT1.Status != "DISABLED" {
		t.Fatalf("expected t1 dev-target DISABLED, got %+v err=%v", gotT1, err)
	}
	stateT1, err := repo.GetDeviceState(ctx, "t1", "dev-target")
	if err != nil || stateT1.BusinessStatus != "OFFLINE" {
		t.Fatalf("expected t1 dev-target state OFFLINE, got %+v err=%v", stateT1, err)
	}
	gotT2, err := repo.GetManagedDevice(ctx, "t2", "dev-target")
	if err != nil || gotT2.Status != "ENABLED" {
		t.Fatalf("expected t2 dev-target untouched ENABLED, got %+v err=%v", gotT2, err)
	}
	silenced, err := repo.GetManagedDevice(ctx, "t1", "dev-silence")
	if err != nil || silenced.MaintenanceUntil <= engine.Clock.Now().UnixMilli() || !strings.Contains(silenced.MaintenanceReason, disableRule.Name) {
		t.Fatalf("expected dev-silence in maintenance window, got %+v err=%v", silenced, err)
	}
	refreshedAlarm, err := repo.GetAlarm(ctx, "t1", savedAlarm.ID)
	if err != nil || len(refreshedAlarm.Attachments) != 1 || refreshedAlarm.Attachments[0].ContentType != "application/json" {
		t.Fatalf("expected 1 json evidence snapshot attachment, got %+v err=%v", refreshedAlarm.Attachments, err)
	}
	select {
	case gotAlarmID := <-snapCh:
		if gotAlarmID != savedAlarm.ID {
			t.Fatalf("expected camera snapshot callback for %s, got %s", savedAlarm.ID, gotAlarmID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected CAPTURE_CAMERA_SNAPSHOT callback to execute asynchronously")
	}
}

func TestOfficeKnowledgeExtractionAndChunking(t *testing.T) {
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	file, _ := zw.Create("word/document.xml")
	_, _ = file.Write([]byte(`<w:document><w:body><w:p><w:r><w:t>消防泵维护步骤</w:t></w:r></w:p><w:p><w:r><w:t>检查水压</w:t></w:r></w:p></w:body></w:document>`))
	_ = zw.Close()
	text, err := ExtractKnowledgeText("manual.docx", data.Bytes())
	if err != nil || !strings.Contains(text, "消防泵维护步骤") {
		t.Fatalf("text=%q err=%v", text, err)
	}
	chunks := ChunkKnowledgeTextDetailed(strings.Repeat(text, 20), 80, 10)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple overlapping chunks, got %d", len(chunks))
	}
}

func TestKnowledgeChunkDetailsUseUnicodeOffsetsAndOverlap(t *testing.T) {
	text := "甲乙丙丁戊己庚辛壬癸"
	chunks := ChunkKnowledgeTextDetailed(text, 6, 2)
	if len(chunks) != 2 {
		t.Fatalf("expected two chunks, got %#v", chunks)
	}
	first, second := chunks[0], chunks[1]
	if first.Index != 1 || first.StartChar != 0 || first.EndChar != 6 || first.CharacterCount != 6 || first.OverlapChars != 0 || first.Text != "甲乙丙丁戊己" {
		t.Fatalf("unexpected first chunk %#v", first)
	}
	if second.Index != 2 || second.StartChar != 4 || second.EndChar != 10 || second.CharacterCount != 6 || second.OverlapChars != 2 || second.Text != "戊己庚辛壬癸" {
		t.Fatalf("unexpected second chunk %#v", second)
	}
}

func TestSpreadsheetKnowledgeExtractionKeepsCells(t *testing.T) {
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	shared, _ := zw.Create("xl/sharedStrings.xml")
	_, _ = shared.Write([]byte(`<sst><si><t>temperature</t></si><si><t>unit</t></si></sst>`))
	sheet, _ := zw.Create("xl/worksheets/sheet1.xml")
	_, _ = sheet.Write([]byte(`<worksheet><sheetData><row><c><v>1</v></c><c t="s"><v>0</v></c><c t="s"><v>1</v></c></row></sheetData></worksheet>`))
	_ = zw.Close()
	text, err := ExtractKnowledgeText("point-table.xlsx", data.Bytes())
	if err != nil || !strings.Contains(text, "temperature") || !strings.Contains(text, "unit") || !strings.Contains(text, "1") {
		t.Fatalf("spreadsheet text=%q err=%v", text, err)
	}
}

func TestSpreadsheetKnowledgeExtractionResolvesSharedStringRows(t *testing.T) {
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	shared, _ := zw.Create("xl/sharedStrings.xml")
	_, _ = shared.Write([]byte(`<sst><si><t>变量名称</t></si><si><t>PLC 线圈地址</t></si><si><t>通讯心跳测试</t></si><si><t>M100</t></si></sst>`))
	sheet, _ := zw.Create("xl/worksheets/sheet1.xml")
	_, _ = sheet.Write([]byte(`<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row><row r="2"><c r="A2" t="s"><v>2</v></c><c r="B2" t="s"><v>3</v></c></row></sheetData></worksheet>`))
	_ = zw.Close()
	text, err := ExtractKnowledgeText("point-table.xlsx", data.Bytes())
	if err != nil || !strings.Contains(text, "变量名称") || !strings.Contains(text, "通讯心跳测试") || !strings.Contains(text, "M100") {
		t.Fatalf("spreadsheet text=%q err=%v", text, err)
	}
	if strings.Contains(text, "<sst>") || strings.Contains(text, "0\n1") {
		t.Fatalf("spreadsheet text still contains raw shared-string indexes: %q", text)
	}
}

func TestReplayDiff(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	archive, _ := local.NewArchive(t.TempDir())
	bus := local.NewBus()
	engine := New(repo, archive, bus, local.NewRealtime(), parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := engine.Start(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	raw := model.RawMessage{MessageID: "replay-1", TenantID: "t1", ProductID: "p1", DeviceID: "d1", Protocol: "json", PayloadFormat: "json", ReceivedAt: now, Payload: json.RawMessage(`{"properties":{"temperature":42}}`)}
	if _, _, err := engine.IngestRaw(ctx, raw); err != nil {
		t.Fatal(err)
	}
	replay, err := engine.StartReplay(ctx, model.ReplayRequest{TenantID: "t1", Start: now - 1, End: now + 1, Mode: "DIFF", RatePerSecond: 1000})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		replay, err = repo.GetReplay(ctx, replay.ID)
		if err == nil && replay.Status == "COMPLETED" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if replay.Status != "COMPLETED" || replay.DiffSummary["unchanged"] != 1 {
		if len(replay.Diffs) > 0 {
			t.Fatalf("unexpected replay previous=%#v current=%#v summary=%#v", *replay.Diffs[0].Previous, *replay.Diffs[0].Current, replay.DiffSummary)
		}
		t.Fatalf("unexpected replay %#v", replay)
	}
}

type versionedReplayTestParser struct{}

func (versionedReplayTestParser) Name() string           { return "versioned_replay_test_parser" }
func (versionedReplayTestParser) Version() string        { return "1.0.0" }
func (versionedReplayTestParser) Match(parser.Meta) bool { return false }
func (versionedReplayTestParser) Parse(raw model.RawMessage) (*model.StandardMessage, error) {
	return nil, errors.New("config required")
}
func (versionedReplayTestParser) ParseWithConfig(raw model.RawMessage, config map[string]any) (*model.StandardMessage, error) {
	var body struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(raw.Payload, &body); err != nil {
		return nil, err
	}
	field, _ := config["field"].(string)
	return &model.StandardMessage{
		MessageID:    "std_" + raw.MessageID,
		RawMessageID: raw.MessageID,
		TenantID:     raw.TenantID,
		ProductID:    raw.ProductID,
		DeviceID:     raw.DeviceID,
		MessageType:  model.PropertyReport,
		Timestamp:    raw.ReceivedAt,
		Properties:   map[string]any{"temperature": body.Properties[field]},
	}, nil
}

func TestReplaySelectedProtocolVersion(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	e := newRuleTestEngine(t, repo, &ruleTestClock{now: time.Unix(1000, 0)})
	e.Parsers = parser.NewRegistry(versionedReplayTestParser{})
	for version, field := range map[string]string{"1": "temperature", "2": "correctedTemperature"} {
		if err := repo.CreateProtocolRelease(ctx, model.ProtocolRelease{TenantID: "audit", ProtocolID: "custom", Version: version, PointTableVersion: "points-" + version, Status: "PUBLISHED", ParserType: "versioned_replay_test_parser", Config: map[string]any{"field": field}}); err != nil {
			t.Fatal(err)
		}
	}
	raw := model.RawMessage{MessageID: "audit-raw", TenantID: "audit", ProductID: "p", DeviceID: "d", ProtocolID: "custom", ProtocolVersion: "1", PointTableVersion: "archived-points", Metadata: map[string]any{"protocolState": "frame-before-state"}, Protocol: "json", PayloadFormat: "json", ReceivedAt: 1000, Payload: json.RawMessage(`{"properties":{"temperature":42,"correctedTemperature":99}}`)}
	if err := repo.SaveProductProtocolBinding(ctx, model.ProductProtocolBinding{TenantID: "audit", ProductID: "p", ProtocolID: "custom", Version: "2"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveRule(ctx, model.AlarmRule{ID: "hot", TenantID: "audit", Enabled: true, AlarmType: "HOT", Level: "HIGH", Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}}); err != nil {
		t.Fatal(err)
	}
	idx, err := e.RawStore.PutRaw(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.SaveRawIndex(ctx, idx); err != nil {
		t.Fatal(err)
	}
	var got model.RawMessage
	var parsed model.StandardMessage
	if err = e.Bus.Subscribe(ctx, model.TopicRaw, "audit", func(c context.Context, b []byte) error {
		if err := json.Unmarshal(b, &got); err != nil {
			return err
		}
		return e.handleRaw(c, b)
	}); err != nil {
		t.Fatal(err)
	}
	if err = e.Bus.Subscribe(ctx, model.TopicDeviceBusiness, "audit", func(c context.Context, b []byte) error {
		if err := json.Unmarshal(b, &parsed); err != nil {
			return err
		}
		return e.handleStandard(c, b)
	}); err != nil {
		t.Fatal(err)
	}
	preview, err := e.parseReplay(ctx, raw, "2")
	if err != nil || preview.Properties["temperature"] != float64(99) {
		t.Fatalf("dry-run control: %v %v", preview, err)
	}
	req := model.ReplayRequest{ID: "audit-replay", TenantID: "audit", Start: 999, End: 1001, Mode: "REINGEST", ParserVersion: "2", RatePerSecond: 1000}
	if err = repo.SaveReplay(ctx, req); err != nil {
		t.Fatal(err)
	}
	e.runReplay(ctx, req)
	if parsed.Properties["temperature"] != float64(99) {
		t.Fatalf("DRY_RUN version 2 yields temperature=99; REINGEST yields %v, protocolVersion=%q parserVersion=%q", parsed.Properties["temperature"], got.ProtocolVersion, got.ParserVersion)
	}
	if got.PointTableVersion != "points-2" || got.Metadata["protocolState"] != "frame-before-state" {
		t.Fatalf("incorrect replay snapshot: %+v", got)
	}
	e.runReplay(ctx, req)
	stored, err := repo.GetStandardMessageByRaw(ctx, raw.TenantID, raw.MessageID)
	if err != nil || stored.Properties["temperature"] != float64(99) {
		t.Fatalf("replayed data not persisted: %+v %v", stored, err)
	}
	alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "audit"})
	if err != nil || len(alarms) != 1 || alarms[0].TriggerCount != 1 {
		t.Fatalf("repeated replay retriggered alarms: %+v %v", alarms, err)
	}
	archived, err := e.GetRaw(ctx, idx)
	if err != nil || archived.ProtocolVersion != "1" || archived.PointTableVersion != "archived-points" || archived.Metadata["protocolState"] != "frame-before-state" {
		t.Fatalf("archived snapshot changed: %+v %v", archived, err)
	}
	// No override follows the archive, even after the product binding changed.
	req.ParserVersion = ""
	e.runReplay(ctx, req)
	if got.ProtocolVersion != "1" || got.PointTableVersion != "archived-points" || parsed.Properties["temperature"] != float64(42) {
		t.Fatalf("default replay did not use archive: %+v %+v", got, parsed)
	}
	// REINGEST without ParserVersion also resets and reprocesses using the archived snapshot.
	stored, err = repo.GetStandardMessageByRaw(ctx, raw.TenantID, raw.MessageID)
	if err != nil || stored.Properties["temperature"] != float64(42) {
		t.Fatalf("REINGEST without parserVersion did not reprocess archived message: %+v %v", stored, err)
	}
	if err := repo.UpdateProtocolReleaseStatus(ctx, "audit", "custom", "2", "REVOKED", 0); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"2", "missing"} {
		req.ParserVersion = version
		got = model.RawMessage{}
		e.runReplay(ctx, req)
		job, err := repo.GetReplay(ctx, req.ID)
		if err != nil || job.Failed != 1 || got.MessageID != "" {
			t.Fatalf("invalid version published: job=%+v raw=%+v err=%v", job, got, err)
		}
		if _, err := e.parseReplay(ctx, raw, version); err == nil {
			t.Fatalf("preview accepted invalid version %s", version)
		}
	}
}

// Rule fields are checked against the product's thing model, including the
// recovery conditions; tags are not thing-model fields.
func TestRuleDraftFieldsComeFromThingModel(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	archive, _ := local.NewArchive(t.TempDir())
	engine := New(repo, archive, local.NewBus(), local.NewRealtime(), parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := repo.SaveProduct(ctx, model.Product{ID: "p1", TenantID: "t1", ThingModel: &model.ThingModel{
		Properties: []model.ThingField{{Identifier: "temperature", DataType: "number", Unit: "℃"}},
		Events:     []model.ThingOperation{{Identifier: "fault", Fields: []model.ThingField{{Identifier: "faultCode", DataType: "string"}}}},
	}}); err != nil {
		t.Fatal(err)
	}
	rule := model.AlarmRule{ID: "r1", TenantID: "t1", ProductID: "p1", Name: "高温", AlarmType: "FIRE_RISK", Level: "HIGH",
		Conditions: []model.RuleCondition{{Field: "properties.temperature", Operator: ">", Value: 80}, {Field: "event.faultCode", Operator: "exists"}, {Field: "tags.quality", Operator: "exists"}}}
	if _, _, err := engine.ValidateRuleDraft(ctx, rule); err != nil {
		t.Fatal(err)
	}
	rule.Recovery = []model.RuleCondition{{Field: "humidity", Operator: "<", Value: 10}}
	if _, _, err := engine.ValidateRuleDraft(ctx, rule); err == nil || !strings.Contains(err.Error(), "humidity") {
		t.Fatalf("undeclared recovery field accepted: %v", err)
	}
	fields := RuleFields(model.Product{ThingModel: &model.ThingModel{Properties: []model.ThingField{{Identifier: "temperature", DataType: "number", Unit: "℃"}}}})
	if len(fields) != 1 || fields[0].Kind != "property" || fields[0].Unit != "℃" {
		t.Fatalf("rule fields %+v", fields)
	}
}

// One tenant runs one replay at a time, and a running replay can be
// cancelled; it is then saved as CANCELLED.
func TestReplaysAreBoundedAndCancellable(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	e := New(repo, nil, local.NewBus(), local.NewRealtime(), parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	for i := range 5 {
		if _, err := repo.SaveRawIndex(ctx, model.RawArchiveIndex{MessageID: fmt.Sprintf("replay-%d", i), TenantID: "t1", ProductID: "p", DeviceID: "d", Protocol: "json", PayloadFormat: "json", ObjectKey: "missing", ReceivedAt: int64(1000 + i), ArchivedAt: int64(1000 + i)}); err != nil {
			t.Fatal(err)
		}
	}
	req := model.ReplayRequest{TenantID: "t1", Start: 1, End: 1_000_000, Mode: "DRY_RUN", RatePerSecond: 1}
	first, err := e.StartReplay(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.StartReplay(ctx, req); !errors.Is(err, ErrReplayBusy) {
		t.Fatalf("a second replay of the same tenant must wait, got %v", err)
	}
	if err = e.CancelReplay(ctx, "other-tenant", first.ID); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("another tenant must not see or cancel the replay: %v", err)
	}
	if err = e.CancelReplay(ctx, "t1", first.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, getErr := repo.GetReplay(ctx, first.ID)
		if getErr == nil && got.Status == "CANCELLED" && got.CompletedAt > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("replay was not cancelled: %+v err=%v", got, getErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err = e.CancelReplay(ctx, "t1", first.ID); !errors.Is(err, ErrReplayNotRunning) {
		t.Fatalf("cancelling already-finished replay must return ErrReplayNotRunning, got %v", err)
	}
	if _, err = e.StartReplay(ctx, req); err != nil {
		t.Fatalf("a finished replay must free its slot: %v", err)
	}
}

type syncTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *syncTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *syncTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type blockingRawStore struct {
	ports.RawMessageStore
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingRawStore) GetRaw(ctx context.Context, idx model.RawArchiveIndex) (model.RawMessage, error) {
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return model.RawMessage{}, ctx.Err()
	}
	return b.RawMessageStore.GetRaw(ctx, idx)
}

func TestReplayMultiReplicaCancelQuotaAndStaleRecovery(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clock := &syncTestClock{now: time.Unix(1_700_000_000, 0)}
	newReplica := func() *Engine {
		e := New(repo, archive, local.NewBus(), local.NewRealtime(), parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))
		e.Clock = clock
		return e
	}
	replicaA := newReplica()
	replicaB := newReplica()

	// Seed archived raw messages for t1 and other tenants so replays stay active long enough to observe.
	for _, tenant := range []string{"t1", "t2", "t3", "t4", "t5"} {
		for i := range 20 {
			raw := model.RawMessage{
				MessageID:     fmt.Sprintf("%s-raw-%d", tenant, i),
				TenantID:      tenant,
				ProductID:     "p1",
				DeviceID:      "d1",
				Protocol:      "json",
				PayloadFormat: "json",
				ReceivedAt:    int64(1000 + i),
				Payload:       json.RawMessage(`{"properties":{"temperature":42}}`),
			}
			idx, putErr := archive.PutRaw(ctx, raw)
			if putErr != nil {
				t.Fatal(putErr)
			}
			if _, saveErr := repo.SaveRawIndex(ctx, idx); saveErr != nil {
				t.Fatal(saveErr)
			}
		}
	}

	// 1) Instance A starts a replay; Instance B cancels it via CancelReplay.
	reqT1 := model.ReplayRequest{TenantID: "t1", Start: 1, End: 10_000, Mode: "DRY_RUN", RatePerSecond: 10}
	started, err := replicaA.StartReplay(ctx, reqT1)
	if err != nil {
		t.Fatal(err)
	}
	// Same tenant submitting to Instance B must hit ErrReplayBusy across replicas.
	if _, err := replicaB.StartReplay(ctx, reqT1); !errors.Is(err, ErrReplayBusy) {
		t.Fatalf("replica B bypassed per-tenant replay limit: %v", err)
	}
	// Wait for at least one message to be processed before cancelling from B.
	waitDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitDeadline) {
		cur, getErr := repo.GetReplay(ctx, started.ID)
		if getErr == nil && cur.Status == "RUNNING" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := replicaB.CancelReplay(ctx, "t1", started.ID); err != nil {
		t.Fatalf("replica B failed to cancel replica A replay: %v", err)
	}
	cancelDeadline := time.Now().Add(5 * time.Second)
	var cancelled model.ReplayRequest
	for {
		cancelled, err = repo.GetReplay(ctx, started.ID)
		if err == nil && cancelled.Status == "CANCELLED" && cancelled.CompletedAt > 0 {
			break
		}
		if time.Now().After(cancelDeadline) {
			t.Fatalf("replica A did not stop after replica B cancel: %+v err=%v", cancelled, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !cancelled.CancelRequested || cancelled.CancelRequestedAt == 0 {
		t.Fatalf("cancelled replay missing cancel metadata: %+v", cancelled)
	}

	// 2) Global concurrency limit (maxReplaysTotal = 4) enforced across replicas A and B.
	var activeIDs []struct {
		tenant string
		id     string
	}
	for i, tenant := range []string{"t1", "t2", "t3", "t4"} {
		target := replicaA
		if i%2 == 1 {
			target = replicaB
		}
		task, startErr := target.StartReplay(ctx, model.ReplayRequest{TenantID: tenant, Start: 1, End: 10_000, Mode: "DRY_RUN", RatePerSecond: 1})
		if startErr != nil {
			t.Fatalf("tenant %s should acquire global slot %d: %v", tenant, i+1, startErr)
		}
		activeIDs = append(activeIDs, struct{ tenant, id string }{tenant, task.ID})
	}
	if _, err := replicaB.StartReplay(ctx, model.ReplayRequest{TenantID: "t5", Start: 1, End: 10_000, Mode: "DRY_RUN", RatePerSecond: 1}); !errors.Is(err, ErrReplayBusy) {
		t.Fatalf("5th concurrent tenant across replicas must fail with ErrReplayBusy, got %v", err)
	}
	for _, item := range activeIDs {
		if err := replicaA.CancelReplay(ctx, item.tenant, item.id); err != nil {
			t.Fatalf("cancel %s/%s: %v", item.tenant, item.id, err)
		}
	}
	cleanupDeadline := time.Now().Add(5 * time.Second)
	for _, item := range activeIDs {
		for {
			cur, getErr := repo.GetReplay(ctx, item.id)
			if getErr == nil && cur.Status == "CANCELLED" {
				break
			}
			if time.Now().After(cleanupDeadline) {
				t.Fatalf("replay %s did not finish cancelling: %+v err=%v", item.id, cur, getErr)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// 3) Owner stops heartbeating (simulated by blocking A inside GetRaw and advancing clock past replayStale):
	// quota slot is released automatically on B's next StartReplay and stale task is marked INTERRUPTED.
	stalledStore := &blockingRawStore{
		RawMessageStore: archive,
		entered:         make(chan struct{}),
		release:         make(chan struct{}),
	}
	replicaA.RawStore = stalledStore
	stalled, err := replicaA.StartReplay(ctx, model.ReplayRequest{TenantID: "t1", Start: 1, End: 10_000, Mode: "DRY_RUN", RatePerSecond: 100})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-stalledStore.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("replica A never entered GetRaw")
	}
	// Advance clock past replayStale while replica A is stalled without heartbeating.
	clock.Advance(replayStale + 5*time.Second)
	replacement, err := replicaB.StartReplay(ctx, model.ReplayRequest{TenantID: "t1", Start: 1, End: 10_000, Mode: "DRY_RUN", RatePerSecond: 1000})
	if err != nil {
		t.Fatalf("replica B should reclaim stale quota slot after owner stopped heartbeating: %v", err)
	}
	expired, err := repo.GetReplay(ctx, stalled.ID)
	if err != nil || expired.Status != "INTERRUPTED" || expired.CompletedAt == 0 {
		t.Fatalf("stalled replay should be marked INTERRUPTED: %+v err=%v", expired, err)
	}
	// Unblock the zombie replica A; it must observe fencing and not overwrite INTERRUPTED.
	close(stalledStore.release)
	finishDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(finishDeadline) {
		cur, getErr := repo.GetReplay(ctx, replacement.ID)
		if getErr == nil && cur.Status == "COMPLETED" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cur, err := repo.GetReplay(ctx, replacement.ID); err != nil || cur.Status != "COMPLETED" || cur.Processed != 20 {
		t.Fatalf("replacement replay did not complete: %+v err=%v", cur, err)
	}
	if stillExpired, err := repo.GetReplay(ctx, stalled.ID); err != nil || stillExpired.Status != "INTERRUPTED" {
		t.Fatalf("zombie replica overwrote INTERRUPTED status: %+v err=%v", stillExpired, err)
	}
}
