package repositorytest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

// AlarmRecoveryFilterAndOutbox checks repository-side alarm recovery filters
// beyond the 100-row boundary and atomic alarm-status + outbox commits.
func AlarmRecoveryFilterAndOutbox(t *testing.T, repo ports.Repository) {
	t.Helper()
	ctx := context.Background()
	tenant := fmt.Sprintf("alarm-rec-%d", time.Now().UnixNano())
	device := "dev-1"

	seed := func(a model.Alarm) model.Alarm {
		t.Helper()
		a.TenantID = tenant
		if a.DeviceID == "" {
			a.DeviceID = device
		}
		if a.AlarmLevel == "" {
			a.AlarmLevel = "HIGH"
		}
		if a.Source == "" {
			a.Source = "device"
		}
		if a.TriggerCount == 0 {
			a.TriggerCount = 1
		}
		saved, _, err := repo.UpsertAlarm(ctx, a)
		if err != nil {
			t.Fatalf("seed alarm %s: %v", a.ID, err)
		}
		return saved
	}

	drainAll := func() []model.OutboxEvent {
		t.Helper()
		var out []model.OutboxEvent
		for {
			n, err := repo.DrainOutbox(ctx, 200, func(v model.OutboxEvent) error {
				out = append(out, v)
				return nil
			})
			if err != nil {
				t.Fatalf("drain outbox: %v", err)
			}
			if n == 0 {
				return out
			}
		}
	}

	// Place target alarms at the oldest timestamps (beyond index 100 once 105
	// newer ACTIVE and 105 newer ACKED alarms are added).
	targetRuleActive := seed(model.Alarm{ID: "target-rule-active", RuleID: "rule-target", AlarmType: "HIGH_TEMPERATURE", Status: "ACTIVE", FirstTriggeredAt: 1000, LastTriggeredAt: 1000})
	targetRuleAcked := seed(model.Alarm{ID: "target-rule-acked", RuleID: "rule-target-acked", AlarmType: "HIGH_TEMPERATURE", Status: "ACKED", FirstTriggeredAt: 1001, LastTriggeredAt: 1001})
	targetRuleExt := seed(model.Alarm{ID: "target-rule-ext", RuleID: "rule-target:external:evt-1", AlarmType: "HIGH_TEMPERATURE", Status: "ACTIVE", FirstTriggeredAt: 1002, LastTriggeredAt: 1002})
	targetDirectFire := seed(model.Alarm{ID: "target-direct-fire", RuleID: "device-report:FIRE", AlarmType: "FIRE", Status: "ACTIVE", FirstTriggeredAt: 1003, LastTriggeredAt: 1003})
	targetDirectSmokeAcked := seed(model.Alarm{ID: "target-direct-smoke-acked", RuleID: "device-report:SMOKE_DETECTED", AlarmType: "SMOKE_DETECTED", Status: "ACKED", FirstTriggeredAt: 1004, LastTriggeredAt: 1004})
	seed(model.Alarm{ID: "comp-fire", RuleID: "device-report:FIRE:component:loop1", ComponentID: "loop1", AlarmType: "FIRE", Status: "ACTIVE", FirstTriggeredAt: 1005, LastTriggeredAt: 1005})
	seed(model.Alarm{ID: "ext-direct-fire", RuleID: "device-report:FIRE:external:ext1", AlarmType: "FIRE", Status: "ACTIVE", FirstTriggeredAt: 1006, LastTriggeredAt: 1006})
	seed(model.Alarm{ID: "other-direct-fault", RuleID: "device-report:DEVICE_FAULT", AlarmType: "DEVICE_FAULT", Status: "ACTIVE", FirstTriggeredAt: 1007, LastTriggeredAt: 1007})

	for i := range 105 {
		seed(model.Alarm{
			ID:               fmt.Sprintf("noise-active-%03d", i),
			RuleID:           fmt.Sprintf("rule-noise-active-%03d", i),
			AlarmType:        "HIGH_TEMPERATURE",
			Status:           "ACTIVE",
			FirstTriggeredAt: int64(2000 + i),
			LastTriggeredAt:  int64(2000 + i),
		})
		seed(model.Alarm{
			ID:               fmt.Sprintf("noise-acked-%03d", i),
			RuleID:           fmt.Sprintf("rule-noise-acked-%03d", i),
			AlarmType:        "HIGH_TEMPERATURE",
			Status:           "ACKED",
			FirstTriggeredAt: int64(3000 + i),
			LastTriggeredAt:  int64(3000 + i),
		})
	}
	drainAll()

	t.Run("filters push rule, prefix, component, external, and alarm types beyond 100 rows", func(t *testing.T) {
		assertIDs := func(name string, f ports.AlarmFilter, want ...string) {
			t.Helper()
			items, err := repo.ListAlarms(ctx, f)
			if err != nil {
				t.Fatalf("%s ListAlarms: %v", name, err)
			}
			count, err := repo.CountAlarms(ctx, f)
			if err != nil {
				t.Fatalf("%s CountAlarms: %v", name, err)
			}
			if count != len(want) || len(items) != len(want) {
				t.Fatalf("%s: got len=%d count=%d (%+v), want %v", name, len(items), count, items, want)
			}
			for i, id := range want {
				if items[i].ID != id {
					t.Fatalf("%s[%d]: got %s, want %s", name, i, items[i].ID, id)
				}
			}
		}

		assertIDs("exact rule ACTIVE", ports.AlarmFilter{TenantID: tenant, DeviceID: device, Status: "ACTIVE", RuleID: "rule-target", Limit: 100}, targetRuleActive.ID)
		assertIDs("exact rule ACKED", ports.AlarmFilter{TenantID: tenant, DeviceID: device, Status: "ACKED", RuleID: "rule-target-acked", Limit: 100}, targetRuleAcked.ID)
		assertIDs("external rule prefix", ports.AlarmFilter{TenantID: tenant, DeviceID: device, Status: "ACTIVE", RuleIDPrefix: "rule-target:external:", Limit: 100}, targetRuleExt.ID)
		assertIDs("direct cleared ACTIVE", ports.AlarmFilter{
			TenantID:         tenant,
			DeviceID:         device,
			Status:           "ACTIVE",
			RuleIDPrefix:     "device-report:",
			ExcludeComponent: true,
			ExcludeExternal:  true,
			AlarmTypes:       []string{"FIRE", "SMOKE_DETECTED"},
			Limit:            100,
		}, targetDirectFire.ID)
		assertIDs("direct cleared ACKED", ports.AlarmFilter{
			TenantID:         tenant,
			DeviceID:         device,
			Status:           "ACKED",
			RuleIDPrefix:     "device-report:",
			ExcludeComponent: true,
			ExcludeExternal:  true,
			AlarmTypes:       []string{"FIRE", "SMOKE_DETECTED"},
			Limit:            100,
		}, targetDirectSmokeAcked.ID)
	})

	t.Run("UpdateAlarmIfWithOutbox commits alarm update and outbox atomically", func(t *testing.T) {
		current, err := repo.GetAlarm(ctx, tenant, targetRuleActive.ID)
		if err != nil {
			t.Fatal(err)
		}
		stale := current
		stale.Version = current.Version + 99
		stale.Status = "RECOVERED"
		stale.RecoveredAt = 5000
		if ok, err := repo.UpdateAlarmIfWithOutbox(ctx, stale, model.AlarmRecoveredEvent(stale)); err != nil || ok {
			t.Fatalf("stale CAS write succeeded: ok=%v err=%v", ok, err)
		}
		if events := drainAll(); len(events) != 0 {
			t.Fatalf("stale CAS write enqueued outbox events: %+v", events)
		}
		if _, err := repo.UpdateAlarmIfWithOutbox(ctx, model.Alarm{TenantID: tenant, ID: "missing-alarm", Status: "RECOVERED"}, model.AlarmRecoveredEvent(stale)); !errors.Is(err, model.ErrNotFound) {
			t.Fatalf("missing alarm write: err=%v, want ErrNotFound", err)
		}
		if events := drainAll(); len(events) != 0 {
			t.Fatalf("missing alarm write enqueued outbox events: %+v", events)
		}

		current.Status = "RECOVERED"
		current.RecoveredAt = 5000
		if ok, err := repo.UpdateAlarmIfWithOutbox(ctx, current, model.AlarmRecoveredEvent(current)); err != nil || !ok {
			t.Fatalf("UpdateAlarmIfWithOutbox failed: ok=%v err=%v", ok, err)
		}
		stored, err := repo.GetAlarm(ctx, tenant, current.ID)
		if err != nil || stored.Status != "RECOVERED" || stored.RecoveredAt != 5000 {
			t.Fatalf("alarm not updated: %+v err=%v", stored, err)
		}
		if n, err := repo.DrainOutbox(ctx, 10, func(model.OutboxEvent) error { return errors.New("bus unavailable") }); n != 0 || err == nil {
			t.Fatalf("failed drain removed event: n=%d err=%v", n, err)
		}
		events := drainAll()
		if len(events) != 1 || events[0].Topic != model.TopicAlarmRecovered || events[0].Key != current.ID {
			t.Fatalf("unexpected recovery outbox events: %+v", events)
		}
		var decoded model.Alarm
		if err := json.Unmarshal(events[0].Payload, &decoded); err != nil || decoded.Status != "RECOVERED" || decoded.ID != current.ID || decoded.RecoveredAt != 5000 {
			t.Fatalf("unexpected recovery payload: %+v err=%v", decoded, err)
		}
	})

	t.Run("ApplyComponentAlarm recovery commits recovery event atomically", func(t *testing.T) {
		drainAll()
		comp := model.Alarm{
			ID: "comp-outbox-1", TenantID: tenant, DeviceID: "dev-comp",
			ComponentID: "loop-9", RuleID: "device-report:FIRE:component:loop-9",
			AlarmType: "FIRE", AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device",
			FirstTriggeredAt: 6000, LastTriggeredAt: 6000, TriggerCount: 1, TriggerID: "msg-1",
		}
		if _, event, err := repo.ApplyComponentAlarm(ctx, comp, model.ComponentAlarmState{Timestamp: 6000, MessageID: "msg-1", Active: true}); err != nil || event != "raised" {
			t.Fatalf("raise component alarm: event=%q err=%v", event, err)
		}
		raisedEvents := drainAll()
		if len(raisedEvents) != 1 || raisedEvents[0].Topic != model.TopicAlarmReported {
			t.Fatalf("expected one reported outbox event, got %+v", raisedEvents)
		}

		comp.LastTriggeredAt = 7000
		recState := model.ComponentAlarmState{Timestamp: 7000, MessageID: "msg-2", Active: false}
		saved, event, err := repo.ApplyComponentAlarm(ctx, comp, recState)
		if err != nil || event != "recovered" || saved.Status != "RECOVERED" {
			t.Fatalf("recover component alarm: saved=%+v event=%q err=%v", saved, event, err)
		}
		// Exact duplicate recovery delivery must not append a second outbox row.
		if _, dupEvent, err := repo.ApplyComponentAlarm(ctx, comp, recState); err != nil || dupEvent != "recovered" {
			t.Fatalf("duplicate recovery: event=%q err=%v", dupEvent, err)
		}
		recEvents := drainAll()
		if len(recEvents) != 1 || recEvents[0].Topic != model.TopicAlarmRecovered || recEvents[0].Key != saved.ID {
			t.Fatalf("expected exactly one recovery outbox event, got %+v", recEvents)
		}
		var decoded model.Alarm
		if err := json.Unmarshal(recEvents[0].Payload, &decoded); err != nil || decoded.Status != "RECOVERED" || decoded.ID != saved.ID {
			t.Fatalf("unexpected component recovery payload: %+v err=%v", decoded, err)
		}
	})
}
