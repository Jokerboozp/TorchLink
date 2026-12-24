package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

type toggleFailBus struct {
	*local.Bus
	failTopic   string
	failing     atomic.Bool
	mu          sync.Mutex
	recovered   []model.Alarm
	publishErrs atomic.Int64
}

func newToggleFailBus(failTopic string) *toggleFailBus {
	b := &toggleFailBus{Bus: local.NewBus(), failTopic: failTopic}
	_ = b.Bus.Subscribe(context.Background(), model.TopicAlarmRecovered, "test-capture", func(_ context.Context, payload []byte) error {
		var a model.Alarm
		if err := json.Unmarshal(payload, &a); err != nil {
			return err
		}
		b.mu.Lock()
		b.recovered = append(b.recovered, a)
		b.mu.Unlock()
		return nil
	})
	return b
}

func (b *toggleFailBus) Publish(ctx context.Context, topic, key string, payload []byte) error {
	if b.failing.Load() && (b.failTopic == "" || topic == b.failTopic) {
		b.publishErrs.Add(1)
		return errors.New("simulated bus outage")
	}
	return b.Bus.Publish(ctx, topic, key, payload)
}

func (b *toggleFailBus) recoveredEvents() []model.Alarm {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]model.Alarm(nil), b.recovered...)
}

func newOutboxTestEngine(repo ports.Repository, bus ports.EventBus, clk ports.Clock) *Engine {
	e := New(repo, nil, bus, local.NewRealtime(), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if clk != nil {
		e.Clock = clk
	}
	return e
}

func TestRuleAutoRecoveryBeyond100Boundary(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	clk := &ruleTestClock{now: time.Unix(2000, 0)}

	ruleActive := model.AlarmRule{
		ID: "rule-target-active", TenantID: "t", ProductID: "sensor", Name: "高温-活动",
		AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true,
		Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
		Recovery:   []model.RuleCondition{{Field: "temperature", Operator: "<", Value: 50}},
	}
	ruleAcked := model.AlarmRule{
		ID: "rule-target-acked", TenantID: "t", ProductID: "sensor", Name: "高温-确认",
		AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true,
		Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
		Recovery:   []model.RuleCondition{{Field: "temperature", Operator: "<", Value: 50}},
	}
	for _, r := range []model.AlarmRule{ruleActive, ruleAcked} {
		if err := repo.SaveRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	// Device 1: target ACTIVE and ACKED alarms are at position 101+ (oldest),
	// buried behind 105 newer ACTIVE and 105 newer ACKED alarms from other rules
	// and component alarms.
	seedAlarm := func(a model.Alarm) {
		t.Helper()
		if _, _, err := repo.UpsertAlarm(ctx, a); err != nil {
			t.Fatalf("seed %s: %v", a.ID, err)
		}
	}
	seedAlarm(model.Alarm{ID: "d1-target-active", TenantID: "t", DeviceID: "d1", RuleID: ruleActive.ID, AlarmType: "HIGH_TEMPERATURE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1000, LastTriggeredAt: 1000, TriggerCount: 1})
	seedAlarm(model.Alarm{ID: "d1-target-acked", TenantID: "t", DeviceID: "d1", RuleID: ruleAcked.ID, AlarmType: "HIGH_TEMPERATURE", AlarmLevel: "HIGH", Status: "ACKED", Source: "device", FirstTriggeredAt: 1001, LastTriggeredAt: 1001, TriggerCount: 1})
	seedAlarm(model.Alarm{ID: "d1-ext-active", TenantID: "t", DeviceID: "d1", RuleID: ruleActive.ID + ":external:ext-1", AlarmType: "HIGH_TEMPERATURE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1002, LastTriggeredAt: 1002, TriggerCount: 1})
	seedAlarm(model.Alarm{ID: "d1-comp-active", TenantID: "t", DeviceID: "d1", ComponentID: "c1", RuleID: "device-report:FIRE:component:c1", AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1003, LastTriggeredAt: 1003, TriggerCount: 1})

	for i := range 105 {
		seedAlarm(model.Alarm{ID: fmt.Sprintf("d1-other-active-%03d", i), TenantID: "t", DeviceID: "d1", RuleID: fmt.Sprintf("other-rule-active-%03d", i), AlarmType: "HIGH_TEMPERATURE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: int64(2000 + i), LastTriggeredAt: int64(2000 + i), TriggerCount: 1})
		seedAlarm(model.Alarm{ID: fmt.Sprintf("d1-other-acked-%03d", i), TenantID: "t", DeviceID: "d1", RuleID: fmt.Sprintf("other-rule-acked-%03d", i), AlarmType: "HIGH_TEMPERATURE", AlarmLevel: "HIGH", Status: "ACKED", Source: "device", FirstTriggeredAt: int64(3000 + i), LastTriggeredAt: int64(3000 + i), TriggerCount: 1})
	}
	if err := repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t", ProductID: "sensor", DeviceID: "d1", BusinessStatus: "ALARM", DataStatus: "ACTIVE", LastSeenAt: 3500}); err != nil {
		t.Fatal(err)
	}

	bus := newToggleFailBus("")
	e := newOutboxTestEngine(repo, bus, clk)
	coolD1 := model.StandardMessage{
		MessageID: "cool-d1", RawMessageID: "raw-cool-d1", TenantID: "t", ProductID: "sensor", DeviceID: "d1",
		MessageType: model.PropertyReport, Timestamp: 4000, Properties: map[string]any{"temperature": 25.0},
	}
	if err := e.handleStandard(ctx, mustJSON(coolD1)); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"d1-target-active", "d1-target-acked"} {
		got, err := repo.GetAlarm(ctx, "t", id)
		if err != nil || got.Status != "RECOVERED" {
			t.Fatalf("expected %s to be RECOVERED, got %+v err=%v", id, got, err)
		}
	}
	// External rule alarm, component alarm, and other-rule alarms stay open.
	for _, tc := range []struct{ id, status string }{
		{"d1-ext-active", "ACTIVE"},
		{"d1-comp-active", "ACTIVE"},
		{"d1-other-active-000", "ACTIVE"},
		{"d1-other-acked-000", "ACKED"},
	} {
		got, err := repo.GetAlarm(ctx, "t", tc.id)
		if err != nil || got.Status != tc.status {
			t.Fatalf("unrelated alarm %s changed: got %+v err=%v", tc.id, got, err)
		}
	}
	stateD1, err := repo.GetDeviceState(ctx, "t", "d1")
	if err != nil || stateD1.BusinessStatus != "ALARM" {
		t.Fatalf("d1 still has open alarms and must remain ALARM, got %+v err=%v", stateD1, err)
	}

	// Device 2: 105 rules ALL satisfied by the same recovery report (including both
	// ACTIVE and ACKED), verifying all >100 alarms recover and d2 becomes ONLINE.
	for i := range 105 {
		rid := fmt.Sprintf("d2-rule-%03d", i)
		if err := repo.SaveRule(ctx, model.AlarmRule{
			ID: rid, TenantID: "t", ProductID: "sensor-d2", Name: rid,
			AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true,
			Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
			Recovery:   []model.RuleCondition{{Field: "temperature", Operator: "<", Value: 50}},
		}); err != nil {
			t.Fatal(err)
		}
		status := "ACTIVE"
		if i%2 == 1 {
			status = "ACKED"
		}
		seedAlarm(model.Alarm{ID: fmt.Sprintf("d2-alarm-%03d", i), TenantID: "t", DeviceID: "d2", RuleID: rid, AlarmType: "HIGH_TEMPERATURE", AlarmLevel: "HIGH", Status: status, Source: "device", FirstTriggeredAt: int64(1000 + i), LastTriggeredAt: int64(1000 + i), TriggerCount: 1})
	}
	if err := repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t", ProductID: "sensor-d2", DeviceID: "d2", BusinessStatus: "ALARM", DataStatus: "ACTIVE", LastSeenAt: 3500}); err != nil {
		t.Fatal(err)
	}
	e.RulesChanged("t")
	coolD2 := model.StandardMessage{
		MessageID: "cool-d2", RawMessageID: "raw-cool-d2", TenantID: "t", ProductID: "sensor-d2", DeviceID: "d2",
		MessageType: model.PropertyReport, Timestamp: 4500, Properties: map[string]any{"temperature": 20.0},
	}
	if err := e.handleStandard(ctx, mustJSON(coolD2)); err != nil {
		t.Fatal(err)
	}
	openD2, err := repo.HasOpenAlarm(ctx, "t", "d2")
	if err != nil || openD2 {
		t.Fatalf("expected all 105 alarms on d2 recovered, open=%v err=%v", openD2, err)
	}
	stateD2, err := repo.GetDeviceState(ctx, "t", "d2")
	if err != nil || stateD2.BusinessStatus != "ONLINE" {
		t.Fatalf("expected d2 BusinessStatus ONLINE after recovering all 105 alarms, got %+v err=%v", stateD2, err)
	}
}

func TestDirectAutoRecoveryBeyond100Boundary(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	clk := &ruleTestClock{now: time.Unix(2000, 0)}

	seedAlarm := func(a model.Alarm) {
		t.Helper()
		if _, _, err := repo.UpsertAlarm(ctx, a); err != nil {
			t.Fatalf("seed %s: %v", a.ID, err)
		}
	}

	// Device 1: target ACTIVE FIRE and ACKED SMOKE_DETECTED direct alarms are
	// oldest (position 106+), buried behind 105 newer ACTIVE and 105 newer ACKED
	// alarms from rules, component alarms, external alarms, and other direct types.
	seedAlarm(model.Alarm{ID: "d1-direct-fire-active", TenantID: "t", DeviceID: "d1", RuleID: "device-report:FIRE", AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1000, LastTriggeredAt: 1000, TriggerCount: 1})
	seedAlarm(model.Alarm{ID: "d1-direct-smoke-acked", TenantID: "t", DeviceID: "d1", RuleID: "device-report:SMOKE_DETECTED", AlarmType: "SMOKE_DETECTED", AlarmLevel: "HIGH", Status: "ACKED", Source: "device", FirstTriggeredAt: 1001, LastTriggeredAt: 1001, TriggerCount: 1})
	seedAlarm(model.Alarm{ID: "d1-comp-fire", TenantID: "t", DeviceID: "d1", ComponentID: "loop-1", RuleID: "device-report:FIRE:component:loop-1", AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1002, LastTriggeredAt: 1002, TriggerCount: 1})
	seedAlarm(model.Alarm{ID: "d1-ext-fire", TenantID: "t", DeviceID: "d1", RuleID: "device-report:FIRE:external:ext-1", AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1003, LastTriggeredAt: 1003, TriggerCount: 1})
	seedAlarm(model.Alarm{ID: "d1-direct-fault", TenantID: "t", DeviceID: "d1", RuleID: "device-report:DEVICE_FAULT", AlarmType: "DEVICE_FAULT", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1004, LastTriggeredAt: 1004, TriggerCount: 1})

	for i := range 105 {
		seedAlarm(model.Alarm{ID: fmt.Sprintf("d1-noise-active-%03d", i), TenantID: "t", DeviceID: "d1", RuleID: fmt.Sprintf("rule-noise-a-%03d", i), AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: int64(2000 + i), LastTriggeredAt: int64(2000 + i), TriggerCount: 1})
		seedAlarm(model.Alarm{ID: fmt.Sprintf("d1-noise-acked-%03d", i), TenantID: "t", DeviceID: "d1", RuleID: fmt.Sprintf("rule-noise-k-%03d", i), AlarmType: "SMOKE_DETECTED", AlarmLevel: "HIGH", Status: "ACKED", Source: "device", FirstTriggeredAt: int64(3000 + i), LastTriggeredAt: int64(3000 + i), TriggerCount: 1})
	}
	if err := repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t", ProductID: "p", DeviceID: "d1", BusinessStatus: "ALARM", DataStatus: "ACTIVE", LastSeenAt: 3500}); err != nil {
		t.Fatal(err)
	}

	bus := newToggleFailBus("")
	e := newOutboxTestEngine(repo, bus, clk)
	clearD1 := model.StandardMessage{
		MessageID: "clear-d1", RawMessageID: "raw-clear-d1", TenantID: "t", ProductID: "p", DeviceID: "d1",
		MessageType: model.PropertyReport, Timestamp: 4000,
		Properties: map[string]any{"fireAlarm": false, "smoke": false},
	}
	if err := e.handleStandard(ctx, mustJSON(clearD1)); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"d1-direct-fire-active", "d1-direct-smoke-acked"} {
		got, err := repo.GetAlarm(ctx, "t", id)
		if err != nil || got.Status != "RECOVERED" {
			t.Fatalf("expected direct alarm %s RECOVERED, got %+v err=%v", id, got, err)
		}
	}
	// Component alarm, external direct alarm, uncleared direct fault, and rule alarms stay untouched.
	for _, tc := range []struct{ id, status string }{
		{"d1-comp-fire", "ACTIVE"},
		{"d1-ext-fire", "ACTIVE"},
		{"d1-direct-fault", "ACTIVE"},
		{"d1-noise-active-000", "ACTIVE"},
		{"d1-noise-acked-000", "ACKED"},
	} {
		got, err := repo.GetAlarm(ctx, "t", tc.id)
		if err != nil || got.Status != tc.status {
			t.Fatalf("unrelated alarm %s changed: got %+v err=%v", tc.id, got, err)
		}
	}
	stateD1, err := repo.GetDeviceState(ctx, "t", "d1")
	if err != nil || stateD1.BusinessStatus != "ALARM" {
		t.Fatalf("d1 must stay ALARM while other alarms remain, got %+v err=%v", stateD1, err)
	}

	// Device 2: only direct alarms (105 ACTIVE + ACKED across distinct direct
	// rule IDs) -> all >100 are recovered across pages and d2 becomes ONLINE.
	for i := range 105 {
		status := "ACTIVE"
		alarmType := "FIRE"
		if i%2 == 1 {
			status = "ACKED"
			alarmType = "SMOKE_DETECTED"
		}
		seedAlarm(model.Alarm{
			ID: fmt.Sprintf("d2-direct-%03d", i), TenantID: "t", DeviceID: "d2",
			RuleID: fmt.Sprintf("device-report:%s:%03d", alarmType, i), AlarmType: alarmType,
			AlarmLevel: "HIGH", Status: status, Source: "device",
			FirstTriggeredAt: int64(1000 + i), LastTriggeredAt: int64(1000 + i), TriggerCount: 1,
		})
	}
	if err := repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t", ProductID: "p", DeviceID: "d2", BusinessStatus: "ALARM", DataStatus: "ACTIVE", LastSeenAt: 3500}); err != nil {
		t.Fatal(err)
	}
	clearD2 := model.StandardMessage{
		MessageID: "clear-d2", RawMessageID: "raw-clear-d2", TenantID: "t", ProductID: "p", DeviceID: "d2",
		MessageType: model.PropertyReport, Timestamp: 4500,
		Properties: map[string]any{"fireAlarm": false, "smoke": false},
	}
	if err := e.handleStandard(ctx, mustJSON(clearD2)); err != nil {
		t.Fatal(err)
	}
	openD2, err := repo.HasOpenAlarm(ctx, "t", "d2")
	if err != nil || openD2 {
		t.Fatalf("expected all 105 direct alarms on d2 recovered, open=%v err=%v", openD2, err)
	}
	stateD2, err := repo.GetDeviceState(ctx, "t", "d2")
	if err != nil || stateD2.BusinessStatus != "ONLINE" {
		t.Fatalf("expected d2 BusinessStatus ONLINE after clearing all direct alarms, got %+v err=%v", stateD2, err)
	}
}

func TestCloseRuleAlarmsBeyond100IncludesExternal(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	clk := &ruleTestClock{now: time.Unix(2500, 0)}

	rule := model.AlarmRule{ID: "rule-close", TenantID: "t", ProductID: "p", Name: "待停用", AlarmType: "FIRE", Level: "HIGH", Enabled: true}
	if err := repo.SaveRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	seed := func(a model.Alarm) {
		if _, _, err := repo.UpsertAlarm(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	// Put target rule + external rule alarms at oldest timestamps behind >100 other alarms.
	seed(model.Alarm{ID: "close-active", TenantID: "t", DeviceID: "dev-a", RuleID: rule.ID, AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 100, LastTriggeredAt: 100, TriggerCount: 1})
	seed(model.Alarm{ID: "close-acked", TenantID: "t", DeviceID: "dev-b", RuleID: rule.ID, AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACKED", Source: "device", FirstTriggeredAt: 101, LastTriggeredAt: 101, TriggerCount: 1})
	seed(model.Alarm{ID: "close-ext", TenantID: "t", DeviceID: "dev-c", RuleID: rule.ID + ":external:e1", AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 102, LastTriggeredAt: 102, TriggerCount: 1})
	for i := range 105 {
		seed(model.Alarm{ID: fmt.Sprintf("other-%03d", i), TenantID: "t", DeviceID: "dev-other", RuleID: fmt.Sprintf("other-rule-%03d", i), AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: int64(2000 + i), LastTriggeredAt: int64(2000 + i), TriggerCount: 1})
	}
	for _, dev := range []string{"dev-a", "dev-b", "dev-c", "dev-other"} {
		if err := repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t", ProductID: "p", DeviceID: dev, BusinessStatus: "ALARM", DataStatus: "ACTIVE", LastSeenAt: 3000}); err != nil {
			t.Fatal(err)
		}
	}

	e := newOutboxTestEngine(repo, newToggleFailBus(""), clk)
	if err := e.DisableRule(ctx, "t", rule.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"close-active", "close-acked", "close-ext"} {
		got, err := repo.GetAlarm(ctx, "t", id)
		if err != nil || got.Status != "RECOVERED" {
			t.Fatalf("expected %s RECOVERED, got %+v err=%v", id, got, err)
		}
	}
	for _, dev := range []string{"dev-a", "dev-b", "dev-c"} {
		st, err := repo.GetDeviceState(ctx, "t", dev)
		if err != nil || st.BusinessStatus != "ONLINE" {
			t.Fatalf("expected %s ONLINE after DisableRule, got %+v err=%v", dev, st, err)
		}
	}
	stOther, _ := repo.GetDeviceState(ctx, "t", "dev-other")
	if stOther.BusinessStatus != "ALARM" {
		t.Fatalf("unrelated device changed status: %+v", stOther)
	}
}

func TestRecoveryOutboxSurvivesBusFailureAndRedelivers(t *testing.T) {
	ctx := context.Background()

	drainAll := func(t *testing.T, repo *memory.Repository) {
		t.Helper()
		for {
			n, err := repo.DrainOutbox(ctx, 100, func(model.OutboxEvent) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				return
			}
		}
	}

	assertRedelivered := func(t *testing.T, repo *memory.Repository, bus *toggleFailBus, wantAlarmID string) {
		t.Helper()
		stored, err := repo.GetAlarm(ctx, "t", wantAlarmID)
		if err != nil || stored.Status != "RECOVERED" {
			t.Fatalf("alarm %s not persisted as RECOVERED: %+v err=%v", wantAlarmID, stored, err)
		}
		if got := bus.recoveredEvents(); len(got) != 0 {
			t.Fatalf("bus should not have delivered while failing, got %+v", got)
		}
		if bus.publishErrs.Load() == 0 {
			t.Fatal("expected flushOutbox to attempt bus publish and observe simulated failure")
		}

		// Simulate bus recovery and a brand-new engine restart on the same repo.
		bus.failing.Store(false)
		restarted := newOutboxTestEngine(repo, bus, &ruleTestClock{now: time.Unix(5000, 0)})
		restarted.flushOutbox(ctx)

		got := bus.recoveredEvents()
		if len(got) != 1 || got[0].ID != wantAlarmID || got[0].Status != "RECOVERED" {
			t.Fatalf("expected 1 redelivered recovery event for %s, got %+v", wantAlarmID, got)
		}
		// Subsequent flush must not redeliver an already-drained event.
		restarted.flushOutbox(ctx)
		if after := bus.recoveredEvents(); len(after) != 1 {
			t.Fatalf("outbox redelivered already-sent event: %+v", after)
		}
	}

	t.Run("rule recovery", func(t *testing.T) {
		repo := memory.NewRepository()
		bus := newToggleFailBus(model.TopicAlarmRecovered)
		clk := &ruleTestClock{now: time.Unix(3000, 0)}
		e := newOutboxTestEngine(repo, bus, clk)

		if err := repo.SaveRule(ctx, model.AlarmRule{
			ID: "r1", TenantID: "t", ProductID: "p", Name: "高温", AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true,
			Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
			Recovery:   []model.RuleCondition{{Field: "temperature", Operator: "<", Value: 50}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := repo.UpsertAlarm(ctx, model.Alarm{ID: "rule-a1", TenantID: "t", DeviceID: "d1", RuleID: "r1", AlarmType: "HIGH_TEMPERATURE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1000, LastTriggeredAt: 1000, TriggerCount: 1}); err != nil {
			t.Fatal(err)
		}
		drainAll(t, repo)

		bus.failing.Store(true)
		cool := model.StandardMessage{MessageID: "m-cool", RawMessageID: "raw-cool", TenantID: "t", ProductID: "p", DeviceID: "d1", MessageType: model.PropertyReport, Timestamp: 2000, Properties: map[string]any{"temperature": 25.0}}
		if err := e.handleStandard(ctx, mustJSON(cool)); err != nil {
			t.Fatal(err)
		}
		assertRedelivered(t, repo, bus, "rule-a1")
	})

	t.Run("direct recovery", func(t *testing.T) {
		repo := memory.NewRepository()
		bus := newToggleFailBus(model.TopicAlarmRecovered)
		clk := &ruleTestClock{now: time.Unix(3000, 0)}
		e := newOutboxTestEngine(repo, bus, clk)

		if _, _, err := repo.UpsertAlarm(ctx, model.Alarm{ID: "direct-a1", TenantID: "t", DeviceID: "d1", RuleID: "device-report:FIRE", AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1000, LastTriggeredAt: 1000, TriggerCount: 1}); err != nil {
			t.Fatal(err)
		}
		drainAll(t, repo)

		bus.failing.Store(true)
		clearMsg := model.StandardMessage{MessageID: "m-clear", RawMessageID: "raw-clear", TenantID: "t", ProductID: "p", DeviceID: "d1", MessageType: model.PropertyReport, Timestamp: 2000, Properties: map[string]any{"fireAlarm": false}}
		if err := e.handleStandard(ctx, mustJSON(clearMsg)); err != nil {
			t.Fatal(err)
		}
		assertRedelivered(t, repo, bus, "direct-a1")
	})

	t.Run("manual recovery", func(t *testing.T) {
		repo := memory.NewRepository()
		bus := newToggleFailBus(model.TopicAlarmRecovered)
		clk := &ruleTestClock{now: time.Unix(3000, 0)}
		e := newOutboxTestEngine(repo, bus, clk)

		if _, _, err := repo.UpsertAlarm(ctx, model.Alarm{ID: "manual-a1", TenantID: "t", DeviceID: "d1", RuleID: "r-manual", AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACKED", Source: "device", FirstTriggeredAt: 1000, LastTriggeredAt: 1000, TriggerCount: 1}); err != nil {
			t.Fatal(err)
		}
		if err := repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t", ProductID: "p", DeviceID: "d1", BusinessStatus: "ALARM", DataStatus: "ACTIVE", LastSeenAt: 1000}); err != nil {
			t.Fatal(err)
		}
		drainAll(t, repo)

		bus.failing.Store(true)
		if _, err := e.SetAlarmStatus(ctx, "t", "manual-a1", "RECOVERED", "operator"); err != nil {
			t.Fatal(err)
		}
		st, err := repo.GetDeviceState(ctx, "t", "d1")
		if err != nil || st.BusinessStatus != "ONLINE" {
			t.Fatalf("device status not recomputed on manual recovery: %+v err=%v", st, err)
		}
		assertRedelivered(t, repo, bus, "manual-a1")
	})

	t.Run("component recovery", func(t *testing.T) {
		repo := memory.NewRepository()
		bus := newToggleFailBus(model.TopicAlarmRecovered)
		clk := &ruleTestClock{now: time.Unix(3000, 0)}
		e := newOutboxTestEngine(repo, bus, clk)

		raiseMsg := model.StandardMessage{
			MessageID: "comp-m1", RawMessageID: "raw-c1", TenantID: "t", ProductID: "p", DeviceID: "d1",
			MessageType: model.AlarmReport, Timestamp: 1000,
			Event: map[string]any{"components": []map[string]any{{"id": "loop-1", "name": "烟感1", "timestamp": 1000, "alarms": map[string]bool{"FIRE": true}}}},
		}
		if err := e.handleStandard(ctx, mustJSON(raiseMsg)); err != nil {
			t.Fatal(err)
		}
		active, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t", DeviceID: "d1", Status: "ACTIVE"})
		if err != nil || len(active) != 1 {
			t.Fatalf("component alarm not raised: %+v err=%v", active, err)
		}
		drainAll(t, repo)

		bus.failing.Store(true)
		recoverMsg := model.StandardMessage{
			MessageID: "comp-m2", RawMessageID: "raw-c2", TenantID: "t", ProductID: "p", DeviceID: "d1",
			MessageType: model.StateChange, Timestamp: 2000,
			Event: map[string]any{"components": []map[string]any{{"id": "loop-1", "name": "烟感1", "timestamp": 2000, "alarms": map[string]bool{"FIRE": false}}}},
		}
		if err := e.handleStandard(ctx, mustJSON(recoverMsg)); err != nil {
			t.Fatal(err)
		}
		assertRedelivered(t, repo, bus, active[0].ID)
	})

	t.Run("closeRuleAlarms via DisableRule", func(t *testing.T) {
		repo := memory.NewRepository()
		bus := newToggleFailBus(model.TopicAlarmRecovered)
		clk := &ruleTestClock{now: time.Unix(3000, 0)}
		e := newOutboxTestEngine(repo, bus, clk)

		if err := repo.SaveRule(ctx, model.AlarmRule{ID: "r-disable", TenantID: "t", ProductID: "p", Name: "停用", AlarmType: "FIRE", Level: "HIGH", Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := repo.UpsertAlarm(ctx, model.Alarm{ID: "disable-a1", TenantID: "t", DeviceID: "d1", RuleID: "r-disable", AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: 1000, LastTriggeredAt: 1000, TriggerCount: 1}); err != nil {
			t.Fatal(err)
		}
		drainAll(t, repo)

		bus.failing.Store(true)
		if err := e.DisableRule(ctx, "t", "r-disable"); err != nil {
			t.Fatal(err)
		}
		assertRedelivered(t, repo, bus, "disable-a1")
	})
}

func TestOfflineAlarmLoopAndActiveAlarmPreservation(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	clk := &ruleTestClock{now: time.Unix(1000, 0)}
	e := newOutboxTestEngine(repo, newToggleFailBus(""), clk)

	if err := repo.SaveProduct(ctx, model.Product{
		ID: "p-off", TenantID: "t", Name: "烟感", Status: "ENABLED",
		OfflineAlarmEnabled: true, OfflineAlarmLevel: "MEDIUM",
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertDeviceState(ctx, model.DeviceState{
		TenantID: "t", ProductID: "p-off", DeviceID: "d-off",
		BusinessStatus: "ONLINE", DataStatus: "ACTIVE",
		LastSeenAt: 1000 * 1000, ReportIntervalSec: 60, OfflineToleranceSec: 30,
	}); err != nil {
		t.Fatal(err)
	}

	// Advance past offline deadline -> marks OFFLINE and raises DEVICE_OFFLINE alarm.
	clk.now = time.Unix(1200, 0)
	if err := e.ScanOffline(ctx); err != nil {
		t.Fatal(err)
	}
	alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t", DeviceID: "d-off"})
	if err != nil || len(alarms) != 1 || alarms[0].RuleID != OfflineTimeoutRuleID {
		t.Fatalf("expected 1 offline alarm, got %+v err=%v", alarms, err)
	}

	// Closing the offline alarm must keep the silent device OFFLINE and prevent re-alarming.
	closed, err := e.SetAlarmStatus(ctx, "t", alarms[0].ID, "CLOSED", "op")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetAlarmStatus(ctx, "t", alarms[0].ID, "CLOSED", "op"); err == nil {
		t.Fatal("re-closing an already CLOSED alarm must fail")
	}
	gotAlarm, _ := repo.GetAlarm(ctx, "t", alarms[0].ID)
	if gotAlarm.ClosedAt != closed.ClosedAt {
		t.Fatalf("ClosedAt overwritten: %d vs %d", gotAlarm.ClosedAt, closed.ClosedAt)
	}
	state, err := repo.GetDeviceState(ctx, "t", "d-off")
	if err != nil || state.BusinessStatus != "OFFLINE" || state.StatusSource != "RAW_MESSAGE_TIMEOUT" {
		t.Fatalf("closing offline alarm flipped silent device state: %+v err=%v", state, err)
	}
	clk.now = time.Unix(1300, 0)
	if err := e.ScanOffline(ctx); err != nil {
		t.Fatal(err)
	}
	alarms, _ = repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t", DeviceID: "d-off"})
	if len(alarms) != 1 {
		t.Fatalf("offline alarm loop triggered duplicate alarm: %+v", alarms)
	}

	// An active fire alarm must not be masked by OFFLINE when the device goes silent.
	if err := repo.UpsertDeviceState(ctx, model.DeviceState{
		TenantID: "t", ProductID: "p-off", DeviceID: "d-fire",
		BusinessStatus: "ALARM", DataStatus: "ACTIVE", StatusSource: "ACTIVE_ALARM",
		LastSeenAt: 1000 * 1000, ReportIntervalSec: 60, OfflineToleranceSec: 30,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.UpsertAlarm(ctx, model.Alarm{
		ID: "fire-1", TenantID: "t", DeviceID: "d-fire", RuleID: "r-fire",
		AlarmType: "FIRE", AlarmLevel: "CRITICAL", Status: "ACTIVE",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.ScanOffline(ctx); err != nil {
		t.Fatal(err)
	}
	fireState, err := repo.GetDeviceState(ctx, "t", "d-fire")
	if err != nil || fireState.BusinessStatus != "ALARM" || fireState.DataStatus != "SILENT" {
		t.Fatalf("active fire alarm masked by offline scan: %+v err=%v", fireState, err)
	}
}

func TestOfflineChildSuppressedWhenParentGatewayOffline(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	clk := &ruleTestClock{now: time.Unix(1000, 0)}
	e := newOutboxTestEngine(repo, newToggleFailBus(""), clk)

	if err := repo.SaveProduct(ctx, model.Product{
		ID: "p-child", TenantID: "t", Name: "子设备", Status: "ENABLED",
		OfflineAlarmEnabled: true, OfflineAlarmLevel: "HIGH",
	}); err != nil {
		t.Fatal(err)
	}
	for _, dev := range []model.ManagedDevice{
		{ID: "gw-off", TenantID: "t", ProductID: "p-child", Name: "离线网关", Status: "ENABLED", DeviceRole: "GATEWAY", AccessKey: "k-gw-off"},
		{ID: "child-suppressed", TenantID: "t", ProductID: "p-child", Name: "子烟感1", Status: "ENABLED", DeviceRole: "CHILD", GatewayID: "gw-off", AccessKey: "k-c1"},
		{ID: "gw-on", TenantID: "t", ProductID: "p-child", Name: "在线网关", Status: "ENABLED", DeviceRole: "GATEWAY", AccessKey: "k-gw-on"},
		{ID: "child-alert", TenantID: "t", ProductID: "p-child", Name: "子烟感2", Status: "ENABLED", DeviceRole: "CHILD", GatewayID: "gw-on", AccessKey: "k-c2"},
	} {
		if err := repo.SaveManagedDevice(ctx, dev); err != nil {
			t.Fatal(err)
		}
	}
	for _, st := range []model.DeviceState{
		{TenantID: "t", ProductID: "p-child", DeviceID: "gw-off", BusinessStatus: "OFFLINE", DataStatus: "SILENT", LastSeenAt: 900 * 1000, OfflineAt: 990 * 1000, ReportIntervalSec: 60, OfflineToleranceSec: 30},
		{TenantID: "t", ProductID: "p-child", DeviceID: "child-suppressed", BusinessStatus: "ONLINE", DataStatus: "ACTIVE", LastSeenAt: 1000 * 1000, ReportIntervalSec: 60, OfflineToleranceSec: 30},
		{TenantID: "t", ProductID: "p-child", DeviceID: "gw-on", BusinessStatus: "ONLINE", DataStatus: "ACTIVE", LastSeenAt: 1190 * 1000, ReportIntervalSec: 60, OfflineToleranceSec: 30},
		{TenantID: "t", ProductID: "p-child", DeviceID: "child-alert", BusinessStatus: "ONLINE", DataStatus: "ACTIVE", LastSeenAt: 1000 * 1000, ReportIntervalSec: 60, OfflineToleranceSec: 30},
	} {
		if err := repo.UpsertDeviceState(ctx, st); err != nil {
			t.Fatal(err)
		}
	}

	clk.now = time.Unix(1200, 0)
	if err := e.ScanOffline(ctx); err != nil {
		t.Fatal(err)
	}

	// Child under offline gateway is marked OFFLINE with cascade reason and NO offline alarm.
	supState, err := repo.GetDeviceState(ctx, "t", "child-suppressed")
	if err != nil || supState.BusinessStatus != "OFFLINE" || supState.Reason != "所属主设备离线" {
		t.Fatalf("expected child-suppressed OFFLINE with cascade reason, got %+v err=%v", supState, err)
	}
	if alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t", DeviceID: "child-suppressed"}); err != nil || len(alarms) != 0 {
		t.Fatalf("expected 0 offline alarms for child-suppressed, got %+v err=%v", alarms, err)
	}

	// Child under online gateway still raises DEVICE_OFFLINE alarm.
	alertState, err := repo.GetDeviceState(ctx, "t", "child-alert")
	if err != nil || alertState.BusinessStatus != "OFFLINE" || alertState.Reason != "" {
		t.Fatalf("expected child-alert OFFLINE without cascade reason, got %+v err=%v", alertState, err)
	}
	if alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t", DeviceID: "child-alert", RuleID: OfflineTimeoutRuleID}); err != nil || len(alarms) != 1 {
		t.Fatalf("expected 1 offline alarm for child-alert, got %+v err=%v", alarms, err)
	}

	// When the child reports normally again, stale cascade reason must be cleared.
	if err := e.touchState(ctx, model.StandardMessage{
		MessageID: "recover-child", TenantID: "t", ProductID: "p-child", DeviceID: "child-suppressed",
		MessageType: model.PropertyReport, Timestamp: 1250 * 1000,
	}); err != nil {
		t.Fatal(err)
	}
	recoveredChild, err := repo.GetDeviceState(ctx, "t", "child-suppressed")
	if err != nil || recoveredChild.BusinessStatus != "ONLINE" || recoveredChild.Reason != "" {
		t.Fatalf("expected normal report to clear stale Reason, got %+v err=%v", recoveredChild, err)
	}
}

func TestUpsertAlarmUpdatesTriggerIDAndDeduplicatesRedelivery(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	clk := &ruleTestClock{now: time.Unix(2000, 0)}
	rt := local.NewRealtime()
	e := New(repo, nil, local.NewBus(), rt, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Clock = clk

	rule := model.AlarmRule{
		ID: "r-dedup", TenantID: "t", ProductID: "sensor", Name: "高温联动",
		AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true,
		Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
		Actions:    []model.RuleAction{{Type: "OPEN_PAGE", Page: "alarms"}},
	}
	if err := repo.SaveRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	msg := func(id string) model.StandardMessage {
		return model.StandardMessage{
			MessageID: id, RawMessageID: "raw-" + id, TenantID: "t", ProductID: "sensor", DeviceID: "d1",
			MessageType: model.PropertyReport, Timestamp: clk.Now().UnixMilli(),
			Properties: map[string]any{"temperature": 95.0},
		}
	}
	uiActions := func() int {
		n := 0
		for _, m := range rt.Messages {
			if m.Topic == "/iot/ui-action/t" {
				n++
			}
		}
		return n
	}

	// First message creates the alarm and fires actions once.
	saved, created, err := e.raiseRuleAlarm(ctx, rule, msg("m1"))
	if err != nil || !created || saved.TriggerCount != 1 || saved.TriggerID != "m1" || uiActions() != 1 {
		t.Fatalf("m1: saved=%+v created=%v actions=%d err=%v", saved, created, uiActions(), err)
	}
	// Exact redelivery of m1 is deduplicated and does not re-fire actions.
	saved, created, err = e.raiseRuleAlarm(ctx, rule, msg("m1"))
	if err != nil || created || saved.TriggerCount != 1 || saved.TriggerID != "m1" || uiActions() != 1 {
		t.Fatalf("m1 redelivery: saved=%+v created=%v actions=%d err=%v", saved, created, uiActions(), err)
	}
	// New matching message m2 updates TriggerID, increments TriggerCount, and fires actions again.
	clk.now = clk.now.Add(time.Second)
	saved, created, err = e.raiseRuleAlarm(ctx, rule, msg("m2"))
	if err != nil || created || saved.TriggerCount != 2 || saved.TriggerID != "m2" || uiActions() != 2 {
		t.Fatalf("m2: saved=%+v created=%v actions=%d err=%v", saved, created, uiActions(), err)
	}
	// Exact redelivery of m2 is ALSO deduplicated (proving TriggerID was updated to m2).
	saved, created, err = e.raiseRuleAlarm(ctx, rule, msg("m2"))
	if err != nil || created || saved.TriggerCount != 2 || saved.TriggerID != "m2" || uiActions() != 2 {
		t.Fatalf("m2 redelivery: saved=%+v created=%v actions=%d err=%v", saved, created, uiActions(), err)
	}
}

type failOneOfflineAlarmRepo struct {
	*memory.Repository
	failDevice string
}

func (r *failOneOfflineAlarmRepo) UpsertAlarm(ctx context.Context, a model.Alarm) (model.Alarm, bool, error) {
	if a.DeviceID == r.failDevice {
		return a, false, errors.New("simulated offline alarm failure")
	}
	return r.Repository.UpsertAlarm(ctx, a)
}

func TestScanOfflineContinuesAfterSingleAlarmFailureAndSupportsCustomProtocol(t *testing.T) {
	ctx := context.Background()
	base := memory.NewRepository()
	repo := &failOneOfflineAlarmRepo{Repository: base, failDevice: "dev-fail"}
	clk := &ruleTestClock{now: time.Unix(1000, 0)}
	e := newOutboxTestEngine(repo, newToggleFailBus(""), clk)

	if err := base.SaveProduct(ctx, model.Product{
		ID: "p-off", TenantID: "t", Name: "烟感", Status: "ENABLED",
		OfflineAlarmEnabled: true, OfflineAlarmLevel: "HIGH",
	}); err != nil {
		t.Fatal(err)
	}
	for _, devID := range []string{"dev-fail", "dev-ok"} {
		if err := base.SaveManagedDevice(ctx, model.ManagedDevice{ID: devID, TenantID: "t", ProductID: "p-off", Status: "ENABLED", AccessKey: "k-" + devID}); err != nil {
			t.Fatal(err)
		}
		if err := base.UpsertDeviceState(ctx, model.DeviceState{
			TenantID: "t", ProductID: "p-off", DeviceID: devID,
			BusinessStatus: "ONLINE", DataStatus: "ACTIVE", LastSeenAt: 1000 * 1000,
			ReportIntervalSec: 60, OfflineToleranceSec: 30,
		}); err != nil {
			t.Fatal(err)
		}
	}

	clk.now = time.Unix(1200, 0)
	if err := e.ScanOffline(ctx); err != nil {
		t.Fatalf("ScanOffline should not abort batch on single alarm error: %v", err)
	}
	failSt, err := base.GetDeviceState(ctx, "t", "dev-fail")
	if err != nil || failSt.BusinessStatus != "OFFLINE" || failSt.OfflineRetryAt != clk.now.UnixMilli()+30000 {
		t.Fatalf("dev-fail should be OFFLINE with retry scheduled, got %+v err=%v", failSt, err)
	}
	okSt, err := base.GetDeviceState(ctx, "t", "dev-ok")
	if err != nil || okSt.BusinessStatus != "OFFLINE" {
		t.Fatalf("dev-ok must still be scanned after dev-fail error, got %+v err=%v", okSt, err)
	}
	if alarms, err := base.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t", DeviceID: "dev-ok", RuleID: OfflineTimeoutRuleID}); err != nil || len(alarms) != 1 {
		t.Fatalf("dev-ok must still get offline alarm, got %+v err=%v", alarms, err)
	}

	// Custom Go SDK protocol parser can report STATE_CHANGE connectionStatus and COMMAND_REPLY.
	if _, _, err := base.CreateDeviceCommand(ctx, model.DeviceCommand{ID: "cmd-1", TenantID: "t", DeviceID: "dev-ok", ProductID: "p-off", Status: "SENT"}); err != nil {
		t.Fatal(err)
	}
	if err := e.handleStandard(ctx, mustJSON(model.StandardMessage{
		MessageID: "custom-reply", RawMessageID: "raw-reply", TenantID: "t", ProductID: "p-off", DeviceID: "dev-ok",
		Parser: "go_protocol_parser", MessageType: model.CommandReply, Timestamp: 1210 * 1000,
		Event: map[string]any{"commandId": "cmd-1", "success": true},
	})); err != nil {
		t.Fatal(err)
	}
	if err := e.touchState(ctx, model.StandardMessage{
		MessageID: "custom-state", TenantID: "t", ProductID: "p-off", DeviceID: "dev-ok",
		Parser: "go_protocol_parser", MessageType: model.StateChange, Timestamp: 1220 * 1000,
		Properties: map[string]any{"connectionStatus": "CONNECTED"},
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := base.GetDeviceState(ctx, "t", "dev-ok")
	if st.ConnectionStatus != "CONNECTED" {
		t.Fatalf("expected custom parser STATE_CHANGE to set CONNECTED, got %+v", st)
	}
	cmds, _, _ := base.ListDeviceCommands(ctx, "t", "dev-ok", 10, 0)
	if len(cmds) != 1 || cmds[0].Status != "SUCCEEDED" {
		t.Fatalf("expected custom parser COMMAND_REPLY to complete command, got %+v", cmds)
	}
}
