// Package retention deletes traffic-driven data older than the configured
// retention so PostgreSQL stays bounded.
package retention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"iot-platform/internal/config"
	"iot-platform/internal/model"
)

// Store is implemented by the PostgreSQL repository.
type Store interface {
	PurgeRange(ctx context.Context, table string, from, to time.Time, limit int) (int64, error)
	OldestRetained(ctx context.Context, table string) (time.Time, bool, error)
}

// PartitionStore is implemented by a store whose large tables are
// partitioned by month; whole expired months are dropped instead of deleted
// row by row.
type PartitionStore interface {
	EnsurePartitions(ctx context.Context, now time.Time) error
	ExpiredPartitions(ctx context.Context, table string, cutoff time.Time) ([]model.TablePartition, error)
	DropPartition(ctx context.Context, table, partition string) (bool, error)
	DropEmptyLegacy(ctx context.Context, table string) (bool, error)
}

// Metrics receives counters; *metrics.Registry implements it.
type Metrics interface {
	Add(string, uint64)
	Inc(string)
	Set(string, float64)
}

type Service struct {
	cfg      config.RetentionConfig
	store    Store
	metrics  Metrics
	log      *slog.Logger
	location *time.Location
	now      func() time.Time
	sleep    func(context.Context, time.Duration)
	lastRun  string
	// lastMaintained is the day partitions were last created ahead.
	lastMaintained string
}

func New(cfg config.RetentionConfig, store Store, metrics Metrics, log *slog.Logger, location *time.Location) *Service {
	if location == nil {
		location = time.Local
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{cfg: cfg, store: store, metrics: metrics, log: log, location: location, now: time.Now, sleep: sleepCtx}
}

// Table is one retention rule.
type Table struct {
	Name string
	Days int
}

func (s *Service) tables() []Table {
	c := s.cfg
	return []Table{
		{model.RetentionReservations, c.ReservationDays},
		{model.RetentionStandardKeys, c.ReservationDays},
		{model.RetentionStandardMessages, c.StandardDays},
		{model.RetentionRawIndex, c.RawDays},
		{model.RetentionRawLog, c.RawDays},
		{model.RetentionStateEvents, c.StateEventDays},
		{model.RetentionAIToolCalls, c.AILogDays},
		{model.RetentionAIRuns, c.AILogDays},
		{model.RetentionAIConversations, c.AILogDays},
		{model.RetentionAlarms, c.AlarmDays},
		{model.RetentionNotifications, c.AlarmDays},
		{model.RetentionAudit, c.AuditDays},
		{model.RetentionDeviceCommands, c.TaskDays},
		{model.RetentionOnboarding, c.TaskDays},
		{model.RetentionReplays, c.TaskDays},
		{model.RetentionHealthInspections, c.TaskDays},
	}
}

// Due reports whether the daily run has not happened yet today and the
// configured time has passed. The scheduler checks it periodically.
func (s *Service) Due() bool {
	now := s.now().In(s.location)
	at, err := time.Parse("15:04", s.cfg.At)
	if err != nil {
		return false
	}
	start := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, s.location)
	return now.After(start) && s.lastRun != now.Format(time.DateOnly)
}

// Tick runs the purge when it is due. It is safe to call from the cluster
// singleton scheduler; a takeover on another instance may repeat a day's
// purge, which only finds nothing left to delete.
func (s *Service) Tick(ctx context.Context) error {
	// Partitions are created ahead every day even when retention is off.
	if ps, ok := s.store.(PartitionStore); ok {
		if today := s.now().In(s.location).Format(time.DateOnly); s.lastMaintained != today {
			if err := ps.EnsurePartitions(ctx, s.now()); err != nil {
				s.inc("partition_maintenance_failed_total")
				s.log.Error("create upcoming partitions", "error", err)
			} else {
				s.lastMaintained = today
			}
		}
	}
	if !s.cfg.Enabled || !s.Due() {
		return nil
	}
	_, err := s.RunOnce(ctx)
	if err == nil {
		s.lastRun = s.now().In(s.location).Format(time.DateOnly)
	}
	return err
}

// Result lists the rows deleted per table in one run.
type Result map[string]int64

// RunOnce purges every table once. A failing table is reported and the
// remaining tables still run.
func (s *Service) RunOnce(ctx context.Context) (Result, error) {
	result := Result{}
	var failures []error
	if s.cfg.RequireBackup {
		s.inc("retention_failed_total")
		return result, errors.New("IOT_RETENTION_REQUIRE_BACKUP 已随独立备份服务移除；请确认备份后关闭该开关")
	}
	for _, table := range s.tables() {
		if table.Days <= 0 {
			continue
		}
		cutoff := config.Cutoff(s.now(), table.Days)
		if err := s.dropPartitions(ctx, table.Name, cutoff); err != nil {
			s.inc("retention_failed_total")
			s.log.Error("retention partition drop failed", "table", table.Name, "error", err)
		}
		deleted, err := s.purge(ctx, table.Name, time.Time{}, cutoff)
		result[table.Name] = deleted
		if deleted > 0 && s.metrics != nil {
			s.metrics.Add("retention_deleted_total", uint64(deleted))
			s.metrics.Add("retention_deleted_"+table.Name+"_total", uint64(deleted))
		}
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			s.inc("retention_failed_total")
			s.log.Error("retention purge failed", "table", table.Name, "error", err)
			failures = append(failures, fmt.Errorf("%s: %w", table.Name, err))
			continue
		}
		if deleted > 0 {
			s.log.Info("retention purge", "table", table.Name, "deleted", deleted, "before", cutoff.Format(time.RFC3339))
		}
		if ps, ok := s.store.(PartitionStore); ok {
			if dropped, err := ps.DropEmptyLegacy(ctx, table.Name); err != nil {
				s.log.Warn("drop emptied legacy partition", "table", table.Name, "error", err)
			} else if dropped {
				s.log.Info("retention dropped emptied legacy partition", "table", table.Name)
			}
		}
	}
	if len(failures) == 0 && s.metrics != nil {
		s.metrics.Set("retention_last_success_timestamp_seconds", float64(s.now().Unix()))
	}
	return result, errors.Join(failures...)
}

func (s *Service) purge(ctx context.Context, table string, from, to time.Time) (int64, error) {
	var total int64
	for {
		n, err := s.store.PurgeRange(ctx, table, from, to, s.cfg.BatchSize)
		total += n
		if err != nil || n < int64(max(s.cfg.BatchSize, 1)) {
			return total, err
		}
		s.sleep(ctx, s.cfg.BatchPause)
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
	}
}

// dropPartitions drops the monthly partitions that ended before cutoff.
// Rows of partitions that still hold pending messages are left to the row purge.
func (s *Service) dropPartitions(ctx context.Context, table string, cutoff time.Time) error {
	ps, ok := s.store.(PartitionStore)
	if !ok {
		return nil
	}
	parts, err := ps.ExpiredPartitions(ctx, table, cutoff)
	if err != nil {
		return err
	}
	for _, p := range parts {
		dropped, err := ps.DropPartition(ctx, table, p.Name)
		if err != nil {
			return err
		}
		if dropped {
			s.inc("retention_partitions_dropped_total")
			s.log.Info("retention dropped partition", "table", table, "partition", p.Name)
		}
	}
	return nil
}

func (s *Service) inc(name string) {
	if s.metrics != nil {
		s.metrics.Inc(name)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
