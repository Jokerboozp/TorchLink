package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"iot-platform/internal/model"
)

//go:embed schema.sql
var schema string

var ErrNotFound = model.ErrNotFound

type Repository struct {
	pool    *pgxpool.Pool
	replica *replica
	stop    context.CancelFunc
	// marks batches raw_archive_index bookkeeping; nil writes directly.
	marks *rawMarks
	// externalProperties stores telemetry messages without properties,
	// which ClickHouse keeps instead.
	externalProperties atomic.Bool
	// aiSecretKey encrypts AI provider API keys stored in ai_model_config.
	aiSecretKey []byte
}

// SetExternalTelemetryProperties stores the properties of telemetry
// messages (property and alarm reports) only in ClickHouse: the rows keep
// the index, processing, event and tag columns, and the ClickHouse
// repository restores the properties on read. Call it before processing
// starts; rows written earlier keep their properties.
func (r *Repository) SetExternalTelemetryProperties(on bool) { r.externalProperties.Store(on) }

// standardColumns encodes the stored body, properties, event and tags.
func (r *Repository) standardColumns(v model.StandardMessage) (body, props, event, tags []byte) {
	props, _ = json.Marshal(v.Properties)
	if r.externalProperties.Load() && v.Telemetry() {
		v.Properties, props = nil, []byte("{}")
	}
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
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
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
	if o.ReadDSN != "" {
		readConfig, err := pgxpool.ParseConfig(o.ReadDSN)
		if err != nil {
			pool.Close()
			return nil, err
		}
		applyPoolOptions(readConfig, o.ReadDSN, PoolOptions{MaxConns: max(o.MaxConns/2, 2), MaxConnLifetime: o.MaxConnLifetime, HealthCheckPeriod: o.HealthCheckPeriod, ConnectTimeout: o.ConnectTimeout})
		readPool, err := pgxpool.NewWithConfig(ctx, readConfig)
		if err != nil {
			pool.Close()
			return nil, err
		}
		maxLag := o.MaxReplicaLag
		if maxLag <= 0 {
			maxLag = 5 * time.Second
		}
		r.replica = &replica{pool: readPool, maxLag: maxLag}
		watchCtx, cancel := context.WithCancel(context.Background())
		r.stop = cancel
		r.replica.sample(ctx)
		go r.replica.watch(watchCtx)
	}
	return r, nil
}
