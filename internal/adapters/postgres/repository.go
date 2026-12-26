package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"iot-platform/internal/model"
)

type pgxQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func queryJSONOne[T any](ctx context.Context, q pgxQuerier, sql string, args ...any) (T, error) {
	var v T
	var b []byte
	err := q.QueryRow(ctx, sql, args...).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}

func queryJSON[T any](ctx context.Context, q pgxQuerier, capHint int, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]T, 0, max(0, capHint))
	for rows.Next() {
		var b []byte
		var v T
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

//go:embed schema.sql
var schema string

var ErrNotFound = model.ErrNotFound

// PoolOptions tune the PostgreSQL connection pool.
type PoolOptions struct {
	MaxConns          int32
	MaxConnLifetime   time.Duration
	HealthCheckPeriod time.Duration
	ConnectTimeout    time.Duration
}

func applyPoolOptions(config *pgxpool.Config, dsn string, o PoolOptions) {
	if o.MaxConns > 0 && !strings.Contains(dsn, "pool_max_conns") {
		config.MaxConns = o.MaxConns
	}
	if o.MaxConnLifetime > 0 {
		config.MaxConnLifetime = o.MaxConnLifetime
	}
	if o.HealthCheckPeriod > 0 {
		config.HealthCheckPeriod = o.HealthCheckPeriod
	}
	if o.ConnectTimeout > 0 {
		config.ConnConfig.ConnectTimeout = o.ConnectTimeout
	}
}

type Repository struct {
	pool *pgxpool.Pool
	// marks batches raw_archive_index bookkeeping; nil writes directly.
	marks *rawMarks
	// aiSecretKey encrypts AI provider API keys stored in ai_model_config.
	aiSecretKey []byte
}

func (r *Repository) reader() *pgxpool.Pool { return r.pool }

// standardColumns encodes the stored body, properties, event and tags.
func (r *Repository) standardColumns(v model.StandardMessage) (body, props, event, tags []byte) {
	props, _ = json.Marshal(v.Properties)
	body, _ = json.Marshal(v)
	event, _ = json.Marshal(v.Event)
	tags, _ = json.Marshal(v.Tags)
	return body, props, event, tags
}

const countManagedDeviceChildrenSQL = `SELECT body->>'gatewayId' AS gateway_id,count(*) FROM device_registry WHERE tenant_id=$1 AND body->>'gatewayId' = ANY($2::text[]) AND ($3::text[] IS NULL OR id = ANY($3::text[])) GROUP BY body->>'gatewayId'`

func normalizePage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// RecentUIActions reads recent rule UI actions from the durable PG event bus
// so split worker/api processes share OPEN_PAGE linkages without extra storage.
func (r *Repository) RecentUIActions(ctx context.Context, tenant string, sinceMs int64, limit int) ([]model.UIActionEvent, error) {
	if limit <= 0 {
		limit = 20
	}
	since := time.UnixMilli(sinceMs)
	rows, err := r.pool.Query(ctx, `SELECT payload FROM event_bus_message WHERE topic=$1 AND created_at>=$2 ORDER BY id DESC LIMIT 200`, model.TopicUIAction, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.UIActionEvent, 0, limit)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var ev model.UIActionEvent
		if json.Unmarshal(raw, &ev) != nil || ev.TenantID != tenant || ev.TriggeredAt < sinceMs {
			continue
		}
		out = append(out, ev)
		if len(out) >= limit {
			break
		}
	}
	slices.Reverse(out)
	return out, rows.Err()
}

func New(ctx context.Context, dsn string) (*Repository, error) {
	return NewWithOptions(ctx, dsn, PoolOptions{})
}

func NewWithOptions(ctx context.Context, dsn string, o PoolOptions) (*Repository, error) {
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	applyPoolOptions(config, dsn, o)
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	r := &Repository{pool: pool}
	if err = r.Migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	r.marks = newRawMarks(r)
	return r, nil
}
