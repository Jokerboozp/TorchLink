package einoruntime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"iot-platform/internal/ports"
)

const activeRunStopChannel = "ai_workflow_run_stop"

// PostgresActiveRunStore coordinates active AI workflow runs across multiple
// API replicas via the ai_workflow_active_run table and LISTEN/NOTIFY.
type PostgresActiveRunStore struct {
	pool       *pgxpool.Pool
	instanceID string
	log        *slog.Logger
}

// NewPostgresActiveRunStore returns a store backed by pool.
func NewPostgresActiveRunStore(pool *pgxpool.Pool, instanceID string, log *slog.Logger) *PostgresActiveRunStore {
	return &PostgresActiveRunStore{
		pool:       pool,
		instanceID: strings.TrimSpace(instanceID),
		log:        log,
	}
}

func (s *PostgresActiveRunStore) Register(ctx context.Context, run ports.AIWorkflowRun) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ai_workflow_active_run(run_id, tenant_id, actor, workflow_id, workflow_name, model, instance_id, status, started_at, updated_at)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, now())
		ON CONFLICT(run_id) DO UPDATE SET status=EXCLUDED.status, updated_at=now()
	`, run.RunID, run.TenantID, run.Actor, run.WorkflowID, run.WorkflowName, run.Model, s.instanceID, run.Status, run.StartedAt)
	return err
}

func (s *PostgresActiveRunStore) Unregister(ctx context.Context, runID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM ai_workflow_active_run WHERE run_id=$1`, runID)
	return err
}

func (s *PostgresActiveRunStore) ListByTenant(ctx context.Context, tenantID string) ([]ports.AIWorkflowRun, error) {
	// Exclude stale rows from dead instances that missed cleanup (> 30m old).
	rows, err := s.pool.Query(ctx, `
		SELECT run_id, tenant_id, actor, workflow_id, workflow_name, model, status, started_at
		FROM ai_workflow_active_run
		WHERE tenant_id=$1 AND updated_at > now() - interval '30 minutes'
		ORDER BY started_at ASC
	`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.AIWorkflowRun{}
	for rows.Next() {
		var r ports.AIWorkflowRun
		if err := rows.Scan(&r.RunID, &r.TenantID, &r.Actor, &r.WorkflowID, &r.WorkflowName, &r.Model, &r.Status, &r.StartedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type stopNotification struct {
	TenantID string `json:"tenantId"`
	RunID    string `json:"runId"`
}

func (s *PostgresActiveRunStore) RequestStop(ctx context.Context, tenantID, runID string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE ai_workflow_active_run
		SET status='stopping', updated_at=now()
		WHERE run_id=$1 AND tenant_id=$2
	`, runID, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrAIWorkflowRunNotFound
	}
	payload, _ := json.Marshal(stopNotification{TenantID: tenantID, RunID: runID})
	_, err = s.pool.Exec(ctx, `SELECT pg_notify($1, $2)`, activeRunStopChannel, string(payload))
	return err
}

// ListenStops subscribes to PostgreSQL NOTIFY messages so any replica can
// cancel a run executing on this process within milliseconds.
func (s *PostgresActiveRunStore) ListenStops(ctx context.Context, onStop func(tenantID, runID string)) {
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.listenOnce(ctx, onStop); err != nil && ctx.Err() == nil {
			if s.log != nil {
				s.log.Warn("AI workflow stop listener reconnecting", "error", err)
			}
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

func (s *PostgresActiveRunStore) listenOnce(ctx context.Context, onStop func(tenantID, runID string)) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+activeRunStopChannel); err != nil {
		return err
	}
	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil
			}
			return err
		}
		var msg stopNotification
		if json.Unmarshal([]byte(n.Payload), &msg) == nil && msg.RunID != "" {
			onStop(msg.TenantID, msg.RunID)
		}
	}
}
