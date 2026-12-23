package ports

import (
	"context"

	"iot-platform/internal/model"
)

// PointAlarms is one open alarm group per device/component.
type PointAlarms struct {
	Count int
	Top   model.Alarm
}

// AlarmStore keeps alarms and the outbox of their events.
type AlarmStore interface {
	ApplyComponentAlarm(context.Context, model.Alarm, model.ComponentAlarmState) (model.Alarm, string, error)
	UpsertAlarm(context.Context, model.Alarm) (model.Alarm, bool, error)
	// Alarm upserts, ApplyComponentAlarm and UpdateAlarmIfWithOutbox commit
	// their outbox events atomically with the alarm write. DrainOutbox publishes
	// pending events in order and removes each one after publish succeeds,
	// stopping at the first failure.
	DrainOutbox(ctx context.Context, limit int, publish func(model.OutboxEvent) error) (int, error)
	GetAlarm(context.Context, string, string) (model.Alarm, error)
	OpenPointAlarms(context.Context, string, []string) ([]PointAlarms, error)
	ListAlarms(context.Context, AlarmFilter) ([]model.Alarm, error)
	CountAlarms(context.Context, AlarmFilter) (int, error)
	HasOpenAlarm(context.Context, string, string) (bool, error)
	UpdateAlarm(context.Context, model.Alarm) error
	// UpdateAlarmIf writes only if the stored version equals v.Version.
	UpdateAlarmIf(context.Context, model.Alarm) (bool, error)
	// UpdateAlarmIfWithOutbox writes only if the stored version equals v.Version
	// and commits any outbox events in the same transaction.
	UpdateAlarmIfWithOutbox(context.Context, model.Alarm, ...model.OutboxEvent) (bool, error)
}
