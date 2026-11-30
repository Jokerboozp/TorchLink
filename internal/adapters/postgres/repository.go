package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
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
func (r *Repository) SaveProduct(ctx context.Context, v model.Product) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, saveProductSQL, v.TenantID, v.ID, v.Status, v.ProtocolPackageID, b)
	return err
}
func (r *Repository) GetProduct(ctx context.Context, tenant, id string) (model.Product, error) {
	var v model.Product
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM iot_product WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListProducts(ctx context.Context, tenant string) ([]model.Product, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM iot_product WHERE tenant_id=$1 ORDER BY updated_at DESC,id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Product{}
	for rows.Next() {
		var b []byte
		var v model.Product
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
func (r *Repository) ListProductsPage(ctx context.Context, tenant, query string, limit, offset int) ([]model.Product, int, error) {
	limit, offset = normalizePage(limit, offset)
	pattern := ""
	if q := strings.TrimSpace(query); q != "" {
		pattern = "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	}
	const match = `tenant_id=$1 AND ($2='' OR id ILIKE $2 ESCAPE '\' OR COALESCE(body->>'name','') ILIKE $2 ESCAPE '\')`
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM iot_product WHERE `+match, tenant, pattern).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM iot_product WHERE `+match+` ORDER BY updated_at DESC,id DESC LIMIT $3 OFFSET $4`, tenant, pattern, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.Product, 0, limit)
	for rows.Next() {
		var body []byte
		var item model.Product
		if err = rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		if err = json.Unmarshal(body, &item); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}
func (r *Repository) SaveProtocolPackage(ctx context.Context, v model.ProtocolPackage) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, saveProtocolPackageSQL, v.TenantID, v.ID, v.Status, v.ParserType, b)
	return err
}
func (r *Repository) GetProtocolPackage(ctx context.Context, tenant, id string) (model.ProtocolPackage, error) {
	var v model.ProtocolPackage
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM protocol_package WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListProtocolPackages(ctx context.Context, tenant string) ([]model.ProtocolPackage, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM protocol_package WHERE tenant_id=$1 ORDER BY updated_at DESC,id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ProtocolPackage{}
	for rows.Next() {
		var b []byte
		var v model.ProtocolPackage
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
func (r *Repository) ListProtocolPackagesPage(ctx context.Context, tenant string, limit, offset int) ([]model.ProtocolPackage, int, error) {
	limit, offset = normalizePage(limit, offset)
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM protocol_package WHERE tenant_id=$1`, tenant).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM protocol_package WHERE tenant_id=$1 ORDER BY updated_at DESC,id DESC LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.ProtocolPackage, 0, limit)
	for rows.Next() {
		var body []byte
		var item model.ProtocolPackage
		if err = rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		if err = json.Unmarshal(body, &item); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (r *Repository) SaveProtocolDefinition(ctx context.Context, v model.ProtocolDefinition) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO protocol_definition(tenant_id,id,body) VALUES($1,$2,$3) ON CONFLICT(tenant_id,id) DO UPDATE SET body=excluded.body,updated_at=now()`, v.TenantID, v.ID, b)
	return err
}
func (r *Repository) GetProtocolDefinition(ctx context.Context, tenant, id string) (model.ProtocolDefinition, error) {
	var v model.ProtocolDefinition
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM protocol_definition WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListProtocolDefinitions(ctx context.Context, tenant string) ([]model.ProtocolDefinition, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM protocol_definition WHERE ($1='' OR tenant_id=$1) ORDER BY updated_at DESC,id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ProtocolDefinition{}
	for rows.Next() {
		var b []byte
		var v model.ProtocolDefinition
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
func (r *Repository) CreateProtocolRelease(ctx context.Context, v model.ProtocolRelease) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO protocol_release(tenant_id,protocol_id,version,status,parser_type,body) VALUES($1,$2,$3,$4,$5,$6)`, v.TenantID, v.ProtocolID, v.Version, v.Status, v.ParserType, b)
	return err
}
func (r *Repository) GetProtocolRelease(ctx context.Context, tenant, protocolID, version string) (model.ProtocolRelease, error) {
	var v model.ProtocolRelease
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM protocol_release WHERE tenant_id=$1 AND protocol_id=$2 AND version=$3`, tenant, protocolID, version).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListProtocolReleases(ctx context.Context, tenant, protocolID string) ([]model.ProtocolRelease, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM protocol_release WHERE ($1='' OR tenant_id=$1) AND ($2='' OR protocol_id=$2) ORDER BY created_at DESC,protocol_id,version`, tenant, protocolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ProtocolRelease{}
	for rows.Next() {
		var b []byte
		var v model.ProtocolRelease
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
func (r *Repository) UpdateProtocolReleaseStatus(ctx context.Context, tenant, protocolID, version, status string, publishedAt int64) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var b []byte
	if err = tx.QueryRow(ctx, `SELECT body FROM protocol_release WHERE tenant_id=$1 AND protocol_id=$2 AND version=$3 FOR UPDATE`, tenant, protocolID, version).Scan(&b); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var v model.ProtocolRelease
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	v.Status = status
	v.PublishedAt = publishedAt
	b, _ = json.Marshal(v)
	if _, err = tx.Exec(ctx, `UPDATE protocol_release SET status=$4,body=$5 WHERE tenant_id=$1 AND protocol_id=$2 AND version=$3`, tenant, protocolID, version, status, b); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (r *Repository) CreatePointTableRelease(ctx context.Context, v model.PointTableRelease) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO point_table_release(tenant_id,protocol_id,version,source_sha256,body) VALUES($1,$2,$3,$4,$5)`, v.TenantID, v.ProtocolID, v.Version, v.SourceSHA256, b)
	return err
}
func (r *Repository) GetPointTableRelease(ctx context.Context, tenant, protocolID, version string) (model.PointTableRelease, error) {
	var v model.PointTableRelease
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM point_table_release WHERE tenant_id=$1 AND protocol_id=$2 AND version=$3`, tenant, protocolID, version).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) SaveProductProtocolBinding(ctx context.Context, v model.ProductProtocolBinding) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, saveBindingSQL, v.TenantID, v.ProductID, v.ProtocolID, v.Version, b)
	return err
}
func (r *Repository) GetProductProtocolBinding(ctx context.Context, tenant, productID string) (model.ProductProtocolBinding, error) {
	var v model.ProductProtocolBinding
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM product_protocol_binding WHERE tenant_id=$1 AND product_id=$2`, tenant, productID).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) SaveDeviceAccessProfile(ctx context.Context, v model.DeviceAccessProfile, options ...model.AccessProfileSaveOptions) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(options) > 0 && options[0].GuardTemplate {
		return r.saveGuardedAccessProfile(ctx, v, b)
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO device_access_profile(tenant_id,id,device_id,product_id,enabled,body) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(tenant_id,id) DO UPDATE SET device_id=excluded.device_id,product_id=excluded.product_id,enabled=excluded.enabled,body=excluded.body,updated_at=now()`, v.TenantID, v.ID, v.DeviceID, v.ProductID, v.Enabled, b)
	return err
}
func (r *Repository) GetDeviceAccessProfile(ctx context.Context, tenant, id string) (model.DeviceAccessProfile, error) {
	var v model.DeviceAccessProfile
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM device_access_profile WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListDeviceAccessProfiles(ctx context.Context, tenant string) ([]model.DeviceAccessProfile, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM device_access_profile WHERE ($1='' OR tenant_id=$1) ORDER BY updated_at DESC,id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DeviceAccessProfile{}
	for rows.Next() {
		var b []byte
		var v model.DeviceAccessProfile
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
func (r *Repository) SaveManagedDevice(ctx context.Context, v model.ManagedDevice) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `INSERT INTO device_registry(tenant_id,id,product_id,status,access_key,secret_hash,body) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(tenant_id,id) DO UPDATE SET product_id=excluded.product_id,status=excluded.status,access_key=excluded.access_key,secret_hash=excluded.secret_hash,body=excluded.body,updated_at=now()`, v.TenantID, v.ID, v.ProductID, v.Status, v.AccessKey, v.SecretHash, b)
	return err
}
func (r *Repository) scanManagedDevice(row pgx.Row) (model.ManagedDevice, error) {
	var v model.ManagedDevice
	var b []byte
	var hash string
	err := row.Scan(&b, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, err
	}
	err = json.Unmarshal(b, &v)
	v.SecretHash = hash
	return v, err
}
func (r *Repository) GetManagedDevice(ctx context.Context, tenant, id string) (model.ManagedDevice, error) {
	return r.scanManagedDevice(r.pool.QueryRow(ctx, `SELECT body,secret_hash FROM device_registry WHERE tenant_id=$1 AND id=$2`, tenant, id))
}
func (r *Repository) GetManagedDeviceByAccessKey(ctx context.Context, accessKey string) (model.ManagedDevice, error) {
	return r.scanManagedDevice(r.pool.QueryRow(ctx, `SELECT body,secret_hash FROM device_registry WHERE access_key=$1`, accessKey))
}
func (r *Repository) ListManagedDevices(ctx context.Context, tenant string) ([]model.ManagedDevice, error) {
	rows, err := r.pool.Query(ctx, `SELECT body,secret_hash FROM device_registry WHERE tenant_id=$1 ORDER BY updated_at DESC,id DESC`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ManagedDevice{}
	for rows.Next() {
		var v model.ManagedDevice
		var b []byte
		if err = rows.Scan(&b, &v.SecretHash); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) ListManagedDevicesPage(ctx context.Context, tenant string, limit, offset int) ([]model.ManagedDevice, int, error) {
	limit, offset = normalizePage(limit, offset)
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM device_registry WHERE tenant_id=$1`, tenant).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT body,secret_hash FROM device_registry WHERE tenant_id=$1 ORDER BY updated_at DESC,id DESC LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.ManagedDevice, 0, limit)
	for rows.Next() {
		var item model.ManagedDevice
		var body []byte
		if err = rows.Scan(&body, &item.SecretHash); err != nil {
			return nil, 0, err
		}
		if err = json.Unmarshal(body, &item); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}
func (r *Repository) CountManagedDeviceChildren(ctx context.Context, tenant string, ids []string) (map[string]int, error) {
	return r.CountManagedDeviceChildrenForDevices(ctx, tenant, ids, nil)
}
func (r *Repository) CountManagedDeviceChildrenForDevices(ctx context.Context, tenant string, ids, children []string) (map[string]int, error) {
	counts := make(map[string]int, len(ids))
	if len(ids) == 0 {
		return counts, nil
	}
	rows, err := r.pool.Query(ctx, countManagedDeviceChildrenSQL, tenant, ids, children)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var gatewayID string
		var count int
		if err = rows.Scan(&gatewayID, &count); err != nil {
			return nil, err
		}
		counts[gatewayID] = count
	}
	return counts, rows.Err()
}
func (r *Repository) SaveRawIndex(ctx context.Context, v model.RawArchiveIndex) (bool, error) {
	// The primary key includes the partition key, so an existing message ID
	// in any month is checked explicitly.
	tag, err := r.pool.Exec(ctx, `INSERT INTO raw_archive_index(tenant_id,product_id,device_id,message_id,protocol,payload_format,object_bucket,object_key,object_offset,payload_hash,payload_size,received_at,archived_at,published_at,publish_attempts,last_publish_error)
SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16 WHERE NOT EXISTS (SELECT 1 FROM raw_archive_index WHERE tenant_id=$1 AND message_id=$4) ON CONFLICT DO NOTHING`, v.TenantID, v.ProductID, v.DeviceID, v.MessageID, v.Protocol, v.PayloadFormat, v.ObjectBucket, v.ObjectKey, v.ObjectOffset, v.PayloadHash, v.PayloadSize, v.ReceivedAt, v.ArchivedAt, v.PublishedAt, v.PublishAttempts, v.LastPublishError)
	return tag.RowsAffected() == 1, err
}

func (r *Repository) SaveRawMessage(ctx context.Context, v model.RawMessage) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tag, err := r.pool.Exec(ctx, `INSERT INTO raw_message_log(tenant_id,message_id,product_id,device_id,protocol,payload_format,payload_hash,payload_size,received_at,stored_at,body)
SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11 WHERE NOT EXISTS (SELECT 1 FROM raw_message_log WHERE tenant_id=$1 AND message_id=$2) ON CONFLICT DO NOTHING`, v.TenantID, v.MessageID, v.ProductID, v.DeviceID, v.Protocol, v.PayloadFormat, v.PayloadHash(), len(v.Payload), v.ReceivedAt, time.Now().UnixMilli(), body)
	if err == nil && tag.RowsAffected() == 0 {
		existing, getErr := r.GetRawMessage(ctx, v.TenantID, v.MessageID)
		if getErr != nil {
			return getErr
		}
		if existing.PayloadHash() != v.PayloadHash() || existing.DeviceID != v.DeviceID || existing.ProductID != v.ProductID {
			return model.ErrRawConflict
		}
	}

	return err
}

func (r *Repository) GetRawMessage(ctx context.Context, tenant, messageID string) (model.RawMessage, error) {
	var value model.RawMessage
	var body []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM raw_message_log WHERE tenant_id=$1 AND message_id=$2`, tenant, messageID).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return value, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(body, &value)
	}
	return value, err
}

func (r *Repository) MarkRawPublished(ctx context.Context, tenant, messageID string, receivedAt, publishedAt int64, lastError string) error {
	if r.marks != nil && lastError == "" && publishedAt > 0 {
		r.marks.addPublished(tenant, messageID, receivedAt, publishedAt)
		return nil
	}
	q, args := `UPDATE raw_archive_index SET publish_attempts=publish_attempts+1,last_publish_error=$4,published_at=CASE WHEN $4='' THEN $3 ELSE published_at END WHERE tenant_id=$1 AND message_id=$2`, []any{tenant, messageID, publishedAt, lastError}
	q, args = withReceivedAt(q, args, receivedAt)
	_, err := r.pool.Exec(ctx, q, args...)
	return err
}
func (r *Repository) ListPendingRawIndexes(ctx context.Context, limit int) ([]model.RawArchiveIndex, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.pool.Query(ctx, `SELECT message_id,tenant_id,product_id,device_id,protocol,payload_format,object_bucket,object_key,object_offset,payload_hash,payload_size,received_at,archived_at,published_at,publish_attempts,last_publish_error,parse_attempted_at,parse_error FROM raw_archive_index WHERE published_at=0 AND publish_attempts < $2 AND archived_at < (extract(epoch FROM now())*1000)::bigint - 30000 * power(2, LEAST(publish_attempts, 16))::bigint ORDER BY publish_attempts, archived_at LIMIT $1`, limit, model.MaxRawPublishAttempts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.RawArchiveIndex{}
	for rows.Next() {
		var v model.RawArchiveIndex
		if err = scanRawIndex(rows, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *Repository) CountStalledRawIndexes(ctx context.Context) (int, error) {
	var n int
	err := r.pool.QueryRow(ctx, `SELECT count(*) FROM raw_archive_index WHERE published_at=0 AND publish_attempts >= $1`, model.MaxRawPublishAttempts).Scan(&n)
	return n, err
}

type rowScanner interface{ Scan(...any) error }

func scanRawIndex(row rowScanner, v *model.RawArchiveIndex) error {
	return row.Scan(&v.MessageID, &v.TenantID, &v.ProductID, &v.DeviceID, &v.Protocol, &v.PayloadFormat, &v.ObjectBucket, &v.ObjectKey, &v.ObjectOffset, &v.PayloadHash, &v.PayloadSize, &v.ReceivedAt, &v.ArchivedAt, &v.PublishedAt, &v.PublishAttempts, &v.LastPublishError, &v.ParseAttemptedAt, &v.ParseError)
}
func (r *Repository) GetRawIndex(ctx context.Context, tenant, messageID string) (model.RawArchiveIndex, error) {
	var v model.RawArchiveIndex
	err := scanRawIndex(r.pool.QueryRow(ctx, `SELECT message_id,tenant_id,product_id,device_id,protocol,payload_format,object_bucket,object_key,object_offset,payload_hash,payload_size,received_at,archived_at,published_at,publish_attempts,last_publish_error,parse_attempted_at,parse_error FROM raw_archive_index WHERE tenant_id=$1 AND message_id=$2`, tenant, messageID), &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}
func (r *Repository) GetRawIndexAt(ctx context.Context, tenant, messageID string, receivedAt int64) (model.RawArchiveIndex, error) {
	month := markMonth(receivedAt)
	if month.IsZero() {
		return r.GetRawIndex(ctx, tenant, messageID)
	}
	var v model.RawArchiveIndex
	// Constant bounds let the planner read only the message's partition.
	err := scanRawIndex(r.pool.QueryRow(ctx, `SELECT message_id,tenant_id,product_id,device_id,protocol,payload_format,object_bucket,object_key,object_offset,payload_hash,payload_size,received_at,archived_at,published_at,publish_attempts,last_publish_error,parse_attempted_at,parse_error FROM raw_archive_index r WHERE tenant_id=$1 AND message_id=$2`+monthRange(month), tenant, messageID), &v)
	if errors.Is(err, pgx.ErrNoRows) {
		// The hint may come from a caller with another clock; search everywhere.
		return r.GetRawIndex(ctx, tenant, messageID)
	}
	return v, err
}
func (r *Repository) ListRawIndexes(ctx context.Context, f ports.RawFilter) ([]model.RawArchiveIndex, error) {
	from, args := rawFilterSQL(f)
	offset := f.Offset
	if f.After != nil {
		// Same order as below: newer first, then the larger message ID.
		args = append(args, f.After.ReceivedAt, f.After.MessageID)
		from += fmt.Sprintf(" AND (r.received_at, r.message_id) < ($%d, $%d)", len(args)-1, len(args))
		offset = 0
	}
	q := `SELECT r.message_id,r.tenant_id,r.product_id,r.device_id,r.protocol,r.payload_format,r.object_bucket,r.object_key,r.object_offset,r.payload_hash,r.payload_size,r.received_at,r.archived_at,r.published_at,r.publish_attempts,r.last_publish_error,r.parse_attempted_at,r.parse_error FROM ` + from
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	args = append(args, limit, offset)
	q += fmt.Sprintf(" ORDER BY r.received_at DESC,r.message_id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := r.reader().Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.RawArchiveIndex{}
	for rows.Next() {
		var v model.RawArchiveIndex
		if err := scanRawIndex(rows, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) CountRawIndexes(ctx context.Context, f ports.RawFilter) (int, error) {
	from, args := rawFilterSQL(f)
	var total int
	if f.CountLimit > 0 {
		args = append(args, f.CountLimit)
		err := r.reader().QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM %s LIMIT $%d) capped", from, len(args)), args...).Scan(&total)
		return total, err
	}
	err := r.reader().QueryRow(ctx, "SELECT count(*) FROM "+from, args...).Scan(&total)
	return total, err
}

func (r *Repository) SaveStandardMessage(ctx context.Context, v model.StandardMessage) error {
	_, err := r.SaveStandardMessageIfAbsent(ctx, v)
	return err
}
func (r *Repository) SaveStandardMessageIfAbsent(ctx context.Context, v model.StandardMessage) (bool, error) {
	body, props, event, tags := r.standardColumns(v)
	tag, err := r.pool.Exec(ctx, `WITH k AS (`+standardKey+`)
INSERT INTO standard_message(tenant_id,message_id,raw_message_id,product_id,device_id,message_type,ts,properties,event,tags,body,created_at)
SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,k.created_at FROM k`, v.TenantID, v.MessageID, v.RawMessageID, v.ProductID, v.DeviceID, v.MessageType, v.Timestamp, props, event, tags, body)
	return tag.RowsAffected() == 1, err
}

const nowMS = `(extract(epoch FROM clock_timestamp())*1000)::bigint`

// standardKey claims a standard message ID: standard_message_key arbitrates
// concurrent inserts, and the NOT EXISTS covers IDs older than the key
// table's retention, since the partitioned table's primary key includes
// created_at. It returns the new row's created_at, or no row.
const standardKey = `INSERT INTO standard_message_key(tenant_id,message_id,created_at)
SELECT $1,$2,` + nowMS + ` WHERE NOT EXISTS (SELECT 1 FROM standard_message WHERE tenant_id=$1 AND message_id=$2)
ON CONFLICT DO NOTHING RETURNING created_at`

func (r *Repository) ClaimStandardMessage(ctx context.Context, v model.StandardMessage, owner string, lease time.Duration) (model.StandardClaim, error) {
	// A new message is stored and claimed by one statement; only a
	// redelivered message needs the separate claim below.
	body, props, event, tags := r.standardColumns(v)
	var token int64
	err := r.pool.QueryRow(ctx, `WITH k AS (`+standardKey+`)
INSERT INTO standard_message(tenant_id,message_id,raw_message_id,product_id,device_id,message_type,ts,properties,event,tags,body,claim_owner,claim_token,claim_expires_at,attempts,created_at)
SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,1,`+nowMS+`+$13,1,k.created_at FROM k RETURNING claim_token`,
		v.TenantID, v.MessageID, v.RawMessageID, v.ProductID, v.DeviceID, v.MessageType, v.Timestamp, props, event, tags, body, owner, lease.Milliseconds()).Scan(&token)
	if err == nil {
		return model.StandardClaim{ShouldProcess: true, Created: true, Token: token}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return model.StandardClaim{}, err
	}
	created := false
	// Claim when unprocessed and the previous lease expired, or when this
	// owner reclaims (a retry). The token grows on every claim, fencing any
	// earlier attempt's completion.
	err = r.pool.QueryRow(ctx, `UPDATE standard_message SET claim_owner=$3,claim_token=claim_token+1,claim_expires_at=`+nowMS+`+$4,attempts=attempts+1 WHERE tenant_id=$1 AND message_id=$2 AND processed_at=0 AND (claim_expires_at<=`+nowMS+` OR claim_owner=$3) RETURNING claim_token`, v.TenantID, v.MessageID, owner, lease.Milliseconds()).Scan(&token)
	if err == nil {
		return model.StandardClaim{ShouldProcess: true, Created: created, Token: token}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return model.StandardClaim{}, err
	}
	var processed, remaining int64
	var holder string
	err = r.pool.QueryRow(ctx, `SELECT processed_at,claim_owner,claim_expires_at-`+nowMS+` FROM standard_message WHERE tenant_id=$1 AND message_id=$2`, v.TenantID, v.MessageID).Scan(&processed, &holder, &remaining)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.StandardClaim{}, ErrNotFound
	}
	if err != nil || processed > 0 {
		return model.StandardClaim{Created: created}, err
	}
	return model.StandardClaim{Created: created, Busy: true, HeldBy: holder, RetryAfter: time.Duration(max(remaining, 1)) * time.Millisecond}, nil
}

// processed_at stores the completion time in Unix milliseconds; 0 still means
// pending. Capacity verification and backup windows read it as a time.
func (r *Repository) MarkStandardMessageProcessed(ctx context.Context, tenant, messageID string, token int64) error {
	tag, err := r.pool.Exec(ctx, `UPDATE standard_message SET processed_at=GREATEST(`+nowMS+`,1),claim_expires_at=0 WHERE tenant_id=$1 AND message_id=$2 AND claim_token=$3 AND processed_at=0`, tenant, messageID, token)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	var current int64
	if err = r.pool.QueryRow(ctx, `SELECT claim_token FROM standard_message WHERE tenant_id=$1 AND message_id=$2`, tenant, messageID).Scan(&current); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	return model.ErrStaleClaim
}
func (r *Repository) getStandard(ctx context.Context, query string, args ...any) (model.StandardMessage, error) {
	var v model.StandardMessage
	var body []byte
	err := r.pool.QueryRow(ctx, query, args...).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(body, &v)
	}
	return v, err
}
func (r *Repository) GetStandardMessageByRaw(ctx context.Context, tenant, rawID string) (model.StandardMessage, error) {
	return r.getStandard(ctx, `SELECT body FROM standard_message WHERE tenant_id=$1 AND raw_message_id=$2 ORDER BY ts DESC LIMIT 1`, tenant, rawID)
}
func (r *Repository) GetLatestMessage(ctx context.Context, tenant, device string) (model.StandardMessage, error) {
	return r.getStandard(ctx, `SELECT body FROM standard_message WHERE tenant_id=$1 AND device_id=$2 ORDER BY ts DESC LIMIT 1`, tenant, device)
}
func (r *Repository) PropertyHistory(ctx context.Context, tenant, device, property string, start, end int64, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := r.reader().Query(ctx, `SELECT ts, properties -> $3, message_id FROM standard_message WHERE tenant_id=$1 AND device_id=$2 AND properties ? $3 AND ts >= $4::bigint AND ($5::bigint=0 OR ts <= $5) ORDER BY ts DESC LIMIT $6`, tenant, device, property, start, end, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var ts int64
		var raw []byte
		var id string
		if err := rows.Scan(&ts, &raw, &id); err != nil {
			return nil, err
		}
		var value any
		_ = json.Unmarshal(raw, &value)
		out = append(out, map[string]any{"timestamp": ts, "value": value, "messageId": id})
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}
func (r *Repository) PropertyHistoryPage(ctx context.Context, tenant, device, property string, start, end int64, limit, offset int) ([]map[string]any, int, error) {
	limit, offset = normalizePage(limit, offset)
	where := `WHERE tenant_id=$1 AND device_id=$2 AND properties ? $3 AND ts >= $4::bigint AND ($5::bigint=0 OR ts <= $5)`
	var total int
	if err := r.reader().QueryRow(ctx, `SELECT count(*) FROM standard_message `+where, tenant, device, property, start, end).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.reader().Query(ctx, `SELECT ts, properties -> $3, message_id FROM standard_message `+where+` ORDER BY ts DESC, message_id DESC LIMIT $6 OFFSET $7`, tenant, device, property, start, end, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]map[string]any, 0, limit)
	for rows.Next() {
		var ts int64
		var raw []byte
		var id string
		if err := rows.Scan(&ts, &raw, &id); err != nil {
			return nil, 0, err
		}
		var value any
		_ = json.Unmarshal(raw, &value)
		items = append(items, map[string]any{"timestamp": ts, "value": value, "messageId": id})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return items, total, nil
}
func (r *Repository) UpsertDeviceState(ctx context.Context, v model.DeviceState) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `INSERT INTO device_state(tenant_id,device_id,product_id,business_status,last_seen_at,body,version,offline_check_at) VALUES($1,$2,$3,$4,$5,$6,1,$7) ON CONFLICT(tenant_id,device_id) DO UPDATE SET product_id=excluded.product_id,business_status=excluded.business_status,last_seen_at=excluded.last_seen_at,body=excluded.body,offline_check_at=excluded.offline_check_at,updated_at=now(),version=device_state.version+1`, v.TenantID, v.DeviceID, v.ProductID, v.BusinessStatus, v.LastSeenAt, b, v.OfflineCheckAt())
	return err
}

// UpsertDeviceStateIf inserts when v.Version is 0 and the row is absent, or
// updates only the row version v.Version.
func (r *Repository) UpsertDeviceStateIf(ctx context.Context, v model.DeviceState) (bool, error) {
	b, _ := json.Marshal(v)
	var sql string
	args := []any{v.TenantID, v.DeviceID, v.ProductID, v.BusinessStatus, v.LastSeenAt, b, v.OfflineCheckAt()}
	if v.Version == 0 {
		sql = `INSERT INTO device_state(tenant_id,device_id,product_id,business_status,last_seen_at,body,version,offline_check_at) VALUES($1,$2,$3,$4,$5,$6,1,$7) ON CONFLICT(tenant_id,device_id) DO NOTHING`
	} else {
		sql = `UPDATE device_state SET product_id=$3,business_status=$4,last_seen_at=$5,body=$6,offline_check_at=$7,updated_at=now(),version=version+1 WHERE tenant_id=$1 AND device_id=$2 AND version=$8`
		args = append(args, v.Version)
	}
	tag, err := r.pool.Exec(ctx, sql, args...)
	return err == nil && tag.RowsAffected() == 1, err
}
func (r *Repository) GetDeviceState(ctx context.Context, tenant, device string) (model.DeviceState, error) {
	var v model.DeviceState
	var b []byte
	var version int64
	err := r.pool.QueryRow(ctx, `SELECT body,version FROM device_state WHERE tenant_id=$1 AND device_id=$2`, tenant, device).Scan(&b, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
		v.Version = version
	}
	return v, err
}
func (r *Repository) GetDeviceStateFresh(ctx context.Context, tenant, device string) (model.DeviceState, error) {
	return r.GetDeviceState(ctx, tenant, device)
}
func (r *Repository) ListDeviceStates(ctx context.Context, tenant string) ([]model.DeviceState, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM device_state WHERE ($1='' OR tenant_id=$1)`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DeviceState{}
	for rows.Next() {
		var b []byte
		var v model.DeviceState
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ListOfflineDue reads only due states through the partial index on
// offline_check_at, instead of every device of every tenant.
func (r *Repository) ListOfflineDue(ctx context.Context, now int64, limit int) ([]model.DeviceState, error) {
	rows, err := r.pool.Query(ctx, `SELECT body,version FROM device_state WHERE offline_check_at > 0 AND offline_check_at < $1 ORDER BY offline_check_at LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DeviceState{}
	for rows.Next() {
		var b []byte
		var v model.DeviceState
		var version int64
		if err := rows.Scan(&b, &version); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		v.Version = version
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) ListDeviceStatesPage(ctx context.Context, tenant string, limit, offset int) ([]model.DeviceState, int, error) {
	return r.ListDeviceStatesForDevicesPage(ctx, tenant, nil, limit, offset)
}
func (r *Repository) ListDeviceStatesForDevicesPage(ctx context.Context, tenant string, ids []string, limit, offset int) ([]model.DeviceState, int, error) {
	limit, offset = normalizePage(limit, offset)
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM device_state WHERE tenant_id=$1 AND ($2::text[] IS NULL OR device_id=ANY($2::text[]))`, tenant, ids).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM device_state WHERE tenant_id=$1 AND ($2::text[] IS NULL OR device_id=ANY($2::text[])) ORDER BY last_seen_at DESC,device_id LIMIT $3 OFFSET $4`, tenant, ids, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.DeviceState, 0, limit)
	for rows.Next() {
		var body []byte
		var item model.DeviceState
		if err = rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		if err = json.Unmarshal(body, &item); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}
func (r *Repository) ListUnregisteredDeviceStatesPage(ctx context.Context, tenant string, limit, offset int) ([]model.DeviceState, int, error) {
	limit, offset = normalizePage(limit, offset)
	where := `WHERE ds.tenant_id=$1 AND NOT EXISTS (SELECT 1 FROM device_registry dr WHERE dr.tenant_id=ds.tenant_id AND dr.id=ds.device_id)`
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM device_state ds `+where, tenant).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT ds.body FROM device_state ds `+where+` ORDER BY ds.last_seen_at DESC,ds.device_id LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.DeviceState, 0, limit)
	for rows.Next() {
		var body []byte
		var item model.DeviceState
		if err = rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		if err = json.Unmarshal(body, &item); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}
func (r *Repository) CountDeviceStates(ctx context.Context, tenant string, unregisteredOnly bool) (int, int, error) {
	where := `WHERE ds.tenant_id=$1`
	if unregisteredOnly {
		where += ` AND NOT EXISTS (SELECT 1 FROM device_registry dr WHERE dr.tenant_id=ds.tenant_id AND dr.id=ds.device_id)`
	}
	var total, online int
	if err := r.pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE ds.business_status IN ('ONLINE','ALARM')) FROM device_state ds `+where, tenant).Scan(&total, &online); err != nil {
		return 0, 0, err
	}
	return total, online, nil
}
func (r *Repository) SaveDeviceStateEvent(ctx context.Context, v model.DeviceState) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `INSERT INTO device_state_event(tenant_id,device_id,business_status,body) VALUES($1,$2,$3,$4)`, v.TenantID, v.DeviceID, v.BusinessStatus, b)
	return err
}
func (r *Repository) SaveRule(ctx context.Context, v model.AlarmRule) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `INSERT INTO alarm_rule(tenant_id,id,product_id,enabled,body) VALUES($1,$2,$3,$4,$5) ON CONFLICT(tenant_id,id) DO UPDATE SET product_id=excluded.product_id,enabled=excluded.enabled,body=excluded.body,updated_at=now()`, v.TenantID, v.ID, v.ProductID, v.Enabled, b)
	return err
}
func (r *Repository) ListRules(ctx context.Context, tenant string) ([]model.AlarmRule, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM alarm_rule WHERE ($1='' OR tenant_id=$1) ORDER BY updated_at DESC,id DESC`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AlarmRule{}
	for rows.Next() {
		var b []byte
		var v model.AlarmRule
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) ListRulesPage(ctx context.Context, tenant string, limit, offset int) ([]model.AlarmRule, int, error) {
	limit, offset = normalizePage(limit, offset)
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM alarm_rule WHERE ($1='' OR tenant_id=$1)`, tenant).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM alarm_rule WHERE ($1='' OR tenant_id=$1) ORDER BY updated_at DESC,id DESC LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.AlarmRule, 0, limit)
	for rows.Next() {
		var body []byte
		var item model.AlarmRule
		if err = rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		if err = json.Unmarshal(body, &item); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

// DeleteRule removes the rule with its duration timers in one transaction.
func (r *Repository) DeleteRule(ctx context.Context, tenant, id string) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM alarm_rule_pending WHERE tenant_id=$1 AND rule_id=$2`, tenant, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM alarm_rule WHERE tenant_id=$1 AND id=$2`, tenant, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}
func (r *Repository) SaveRulePending(ctx context.Context, tenant, ruleID, deviceID string, since int64) error {
	_, err := r.pool.Exec(ctx, `INSERT INTO alarm_rule_pending(tenant_id,rule_id,device_id,since_at) VALUES($1,$2,$3,$4) ON CONFLICT(tenant_id,rule_id,device_id) DO UPDATE SET since_at=LEAST(alarm_rule_pending.since_at, EXCLUDED.since_at), updated_at=now()`, tenant, ruleID, deviceID, since)
	return err
}
func (r *Repository) GetRulePending(ctx context.Context, tenant, ruleID, deviceID string) (int64, bool, error) {
	var since int64
	err := r.pool.QueryRow(ctx, `SELECT since_at FROM alarm_rule_pending WHERE tenant_id=$1 AND rule_id=$2 AND device_id=$3`, tenant, ruleID, deviceID).Scan(&since)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return since, err == nil, err
}
func (r *Repository) DeleteRulePending(ctx context.Context, tenant, ruleID, deviceID string) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM alarm_rule_pending WHERE tenant_id=$1 AND rule_id=$2 AND device_id=$3`, tenant, ruleID, deviceID)
	return err
}
func (r *Repository) DeleteRulePendings(ctx context.Context, tenant, ruleID string) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM alarm_rule_pending WHERE tenant_id=$1 AND rule_id=$2`, tenant, ruleID)
	return err
}
func (r *Repository) UpsertAlarm(ctx context.Context, v model.Alarm) (model.Alarm, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return v, false, err
	}
	defer tx.Rollback(ctx)
	var body []byte
	err = tx.QueryRow(ctx, `SELECT body FROM alarm_record WHERE tenant_id=$1 AND device_id=$2 AND rule_id=$3 AND status IN ('ACTIVE','ACKED') FOR UPDATE`, v.TenantID, v.DeviceID, v.RuleID).Scan(&body)
	if err == nil {
		var old model.Alarm
		if err = json.Unmarshal(body, &old); err != nil {
			return v, false, err
		}
		if v.TriggerID != "" && old.TriggerID == v.TriggerID {
			if err = tx.Commit(ctx); err != nil {
				return v, false, err
			}
			return old, false, nil
		}
		old.LastTriggeredAt = v.LastTriggeredAt
		old.TriggerCount++
		if v.Confidence > old.Confidence {
			old.Confidence = v.Confidence
		}
		body, _ = json.Marshal(old)
		_, err = tx.Exec(ctx, `UPDATE alarm_record SET last_triggered_at=$3,body=$4,version=version+1 WHERE tenant_id=$1 AND id=$2`, old.TenantID, old.ID, old.LastTriggeredAt, body)
		if err == nil {
			err = insertOutbox(ctx, tx, model.AlarmReportEvent(old, v))
		}
		if err != nil {
			return v, false, err
		}
		if err = tx.Commit(ctx); err != nil {
			return v, false, err
		}
		return old, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return v, false, err
	}
	body, _ = json.Marshal(v)
	_, err = tx.Exec(ctx, `INSERT INTO alarm_record(tenant_id,id,rule_id,device_id,status,level,source,last_triggered_at,body) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, v.TenantID, v.ID, v.RuleID, v.DeviceID, v.Status, v.AlarmLevel, v.Source, v.LastTriggeredAt, body)
	if err == nil {
		err = insertOutbox(ctx, tx, model.AlarmReportEvent(v, v))
	}
	if err != nil {
		return v, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return v, false, err
	}
	return v, true, nil
}
func insertOutbox(ctx context.Context, tx pgx.Tx, v model.OutboxEvent) error {
	_, err := tx.Exec(ctx, `INSERT INTO event_outbox(topic,event_key,payload) VALUES($1,$2,$3)`, v.Topic, v.Key, v.Payload)
	return err
}

// DrainOutbox locks one batch (concurrent relays skip it) and deletes the
// published rows in the same transaction.
func (r *Repository) DrainOutbox(ctx context.Context, limit int, publish func(model.OutboxEvent) error) (int, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT seq,topic,event_key,payload FROM event_outbox ORDER BY seq LIMIT $1 FOR UPDATE SKIP LOCKED`, limit)
	if err != nil {
		return 0, err
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.OutboxEvent, error) {
		var v model.OutboxEvent
		return v, row.Scan(&v.Seq, &v.Topic, &v.Key, &v.Payload)
	})
	if err != nil {
		return 0, err
	}
	var sent []int64
	var publishErr error
	for _, v := range events {
		if publishErr = publish(v); publishErr != nil {
			break
		}
		sent = append(sent, v.Seq)
	}
	if len(sent) > 0 {
		if _, err = tx.Exec(ctx, `DELETE FROM event_outbox WHERE seq=ANY($1)`, sent); err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			return 0, err
		}
	}
	return len(sent), publishErr
}
func (r *Repository) GetAlarm(ctx context.Context, tenant, id string) (model.Alarm, error) {
	var v model.Alarm
	var b []byte
	var version int64
	err := r.pool.QueryRow(ctx, `SELECT body,version FROM alarm_record WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
		v.Version = version
	}
	return v, err
}

// alarmFilterSQL puts only the filters that are set into the query. A fixed
// "($n=” OR column=$n)" form lets PostgreSQL switch the prepared statement to
// a generic plan that scans every alarm; with a device-scope list of 1,000
// IDs that took 142 ms per page instead of 3.5 ms through the index.
func alarmFilterSQL(f ports.AlarmFilter) (string, []any) {
	var conditions []string
	var args []any
	add := func(condition string, value any) {
		args = append(args, value)
		conditions = append(conditions, fmt.Sprintf(condition, len(args)))
	}
	if f.TenantID != "" {
		add("tenant_id=$%d", f.TenantID)
	}
	if f.DeviceID != "" {
		add("device_id=$%d", f.DeviceID)
	}
	if f.Status != "" {
		add("status=$%d", f.Status)
	}
	if f.Level != "" {
		add("level=$%d", f.Level)
	}
	if f.Source != "" {
		add("source=$%d", f.Source)
	}
	if f.RuleID != "" {
		add("rule_id=$%d", f.RuleID)
	}
	if f.RuleIDPrefix != "" {
		add("starts_with(rule_id,$%d)", f.RuleIDPrefix)
	}
	if f.ExcludeComponent {
		conditions = append(conditions, "COALESCE(body->>'componentId','')=''")
	}
	if f.ExcludeExternal {
		conditions = append(conditions, "strpos(rule_id,':external:')=0")
	}
	if f.Start != 0 {
		add("last_triggered_at >= $%d", f.Start)
	}
	if f.End != 0 {
		add("last_triggered_at <= $%d", f.End)
	}
	if f.DeviceIDs != nil {
		add("device_id=ANY($%d)", f.DeviceIDs)
	}
	if f.AlarmType != "" {
		add("body->>'alarmType'=$%d", f.AlarmType)
	}
	if len(f.AlarmTypes) > 0 {
		add("body->>'alarmType'=ANY($%d)", f.AlarmTypes)
	}
	if len(conditions) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}

func (r *Repository) ListAlarms(ctx context.Context, f ports.AlarmFilter) ([]model.Alarm, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	where, args := alarmFilterSQL(f)
	args = append(args, limit, f.Offset)
	projection := "body"
	if f.Summary {
		projection = "body - 'details' - 'cameras'"
	}
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`SELECT %s FROM alarm_record%s ORDER BY last_triggered_at DESC,id DESC LIMIT $%d OFFSET $%d`, projection, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Alarm{}
	for rows.Next() {
		var b []byte
		var v model.Alarm
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) CountAlarms(ctx context.Context, f ports.AlarmFilter) (int, error) {
	var total int
	where, args := alarmFilterSQL(f)
	err := r.pool.QueryRow(ctx, `SELECT count(*) FROM alarm_record`+where, args...).Scan(&total)
	return total, err
}
func (r *Repository) UpdateAlarm(ctx context.Context, v model.Alarm) error {
	b, _ := json.Marshal(v)
	tag, err := r.pool.Exec(ctx, `UPDATE alarm_record SET status=$3,level=$4,last_triggered_at=$5,body=$6,version=version+1 WHERE tenant_id=$1 AND id=$2`, v.TenantID, v.ID, v.Status, v.AlarmLevel, v.LastTriggeredAt, b)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// UpdateAlarmIf writes only the stored version v.Version.
func (r *Repository) UpdateAlarmIf(ctx context.Context, v model.Alarm) (bool, error) {
	return r.UpdateAlarmIfWithOutbox(ctx, v)
}

// UpdateAlarmIfWithOutbox writes only the stored version v.Version and commits
// any outbox events in the same transaction.
func (r *Repository) UpdateAlarmIfWithOutbox(ctx context.Context, v model.Alarm, events ...model.OutboxEvent) (bool, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	if len(events) == 0 {
		tag, err := r.pool.Exec(ctx, `UPDATE alarm_record SET status=$3,level=$4,last_triggered_at=$5,body=$6,version=version+1 WHERE tenant_id=$1 AND id=$2 AND version=$7`, v.TenantID, v.ID, v.Status, v.AlarmLevel, v.LastTriggeredAt, b, v.Version)
		if err != nil || tag.RowsAffected() == 1 {
			return err == nil, err
		}
		var exists bool
		if err = r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM alarm_record WHERE tenant_id=$1 AND id=$2)`, v.TenantID, v.ID).Scan(&exists); err == nil && !exists {
			err = ErrNotFound
		}
		return false, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE alarm_record SET status=$3,level=$4,last_triggered_at=$5,body=$6,version=version+1 WHERE tenant_id=$1 AND id=$2 AND version=$7`, v.TenantID, v.ID, v.Status, v.AlarmLevel, v.LastTriggeredAt, b, v.Version)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM alarm_record WHERE tenant_id=$1 AND id=$2)`, v.TenantID, v.ID).Scan(&exists); err == nil && !exists {
			err = ErrNotFound
		}
		return false, err
	}
	for _, ev := range events {
		if err = insertOutbox(ctx, tx, ev); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
func (r *Repository) SaveVideoEvent(ctx context.Context, v model.VideoAlarmEvent) (bool, error) {
	b, _ := json.Marshal(v)
	tag, err := r.pool.Exec(ctx, `INSERT INTO video_alarm_event(tenant_id,event_id,camera_id,alarm_type,event_time,body) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, v.TenantID, v.EventID, v.CameraID, v.AlarmType, v.EventTime, b)
	return tag.RowsAffected() == 1, err
}
func (r *Repository) UpdateVideoEvent(ctx context.Context, v model.VideoAlarmEvent) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `UPDATE video_alarm_event SET body=$3,alarm_type=$4,event_time=$5 WHERE tenant_id=$1 AND event_id=$2`, v.TenantID, v.EventID, b, v.AlarmType, v.EventTime)
	return err
}
func (r *Repository) GetVideoEvent(ctx context.Context, tenant, id string) (model.VideoAlarmEvent, error) {
	var raw []byte
	var event model.VideoAlarmEvent
	err := r.pool.QueryRow(ctx, `SELECT body FROM video_alarm_event WHERE tenant_id=$1 AND event_id=$2`, tenant, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return event, ErrNotFound
	}
	if err != nil {
		return event, err
	}
	err = json.Unmarshal(raw, &event)
	return event, err
}
func (r *Repository) ListPendingVideoEvents(ctx context.Context, limit int) ([]model.VideoAlarmEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM video_alarm_event WHERE body->'raw'->>'mediaTransferStatus' IN ('PENDING','FAILED') AND CASE WHEN jsonb_typeof(body->'raw'->'mediaRetryAt')='number' THEN (body->'raw'->>'mediaRetryAt')::numeric ELSE 0 END <= $2 ORDER BY CASE WHEN jsonb_typeof(body->'raw'->'mediaLastAttemptAt')='number' THEN (body->'raw'->>'mediaLastAttemptAt')::numeric ELSE 0 END, event_time, tenant_id, event_id LIMIT $1`, limit, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.VideoAlarmEvent{}
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		var v model.VideoAlarmEvent
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

const videoCameraMappingColumns = `tenant_id,camera_id,coalesce(camera_name,''),coalesce(brand,''),coalesce(camera_point,''),coalesce(device_id,''),coalesce(ingest_mode,'direct'),coalesce(project_id,''),coalesce(city_code,''),coalesce(district_code,''),coalesce(building,''),coalesce(floor,''),coalesce(room,''),coalesce(area_id,''),related_device_ids,related_floor_ids,related_room_ids,coalesce(video_platform_id,''),coalesce(stream_url,''),coalesce(stream_type,''),coalesce(sdk_endpoint,''),coalesce(sdk_camera_id,''),coalesce(sdk_credential_ref,''),enabled`

func (r *Repository) SaveVideoCameraMapping(ctx context.Context, v model.VideoCameraMapping) error {
	legacyDeviceIDs := cleanUniqueStrings(v.RelatedDeviceIDs)
	if v.DeviceID == "" && len(legacyDeviceIDs) == 1 {
		v.DeviceID = legacyDeviceIDs[0]
	}
	if len(legacyDeviceIDs) > 1 || v.DeviceID != "" && len(legacyDeviceIDs) == 1 && legacyDeviceIDs[0] != v.DeviceID {
		return errors.New("a camera can be associated with at most one device")
	}
	deviceIDs := []string{}
	if v.DeviceID != "" {
		deviceIDs = []string{v.DeviceID}
	}
	deviceJSON, _ := json.Marshal(deviceIDs)
	floorJSON, _ := json.Marshal([]string{})
	roomJSON, _ := json.Marshal([]string{})
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO video_camera_mapping(tenant_id,camera_id,camera_name,brand,camera_point,device_id,ingest_mode,project_id,city_code,district_code,building,floor,room,area_id,related_device_ids,related_floor_ids,related_room_ids,video_platform_id,stream_url,stream_type,sdk_endpoint,sdk_camera_id,sdk_credential_ref,enabled) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24) ON CONFLICT(tenant_id,camera_id) DO UPDATE SET camera_name=excluded.camera_name,brand=excluded.brand,camera_point=excluded.camera_point,device_id=excluded.device_id,ingest_mode=excluded.ingest_mode,project_id=excluded.project_id,city_code=excluded.city_code,district_code=excluded.district_code,building=excluded.building,floor=excluded.floor,room=excluded.room,area_id=excluded.area_id,related_device_ids=excluded.related_device_ids,related_floor_ids=excluded.related_floor_ids,related_room_ids=excluded.related_room_ids,video_platform_id=excluded.video_platform_id,stream_url=excluded.stream_url,stream_type=excluded.stream_type,sdk_endpoint=excluded.sdk_endpoint,sdk_camera_id=excluded.sdk_camera_id,sdk_credential_ref=excluded.sdk_credential_ref,enabled=excluded.enabled`, v.TenantID, v.CameraID, v.CameraName, v.Brand, v.CameraPoint, v.DeviceID, v.IngestMode, v.ProjectID, v.CityCode, v.DistrictCode, v.Building, v.Floor, v.Room, v.AreaID, deviceJSON, floorJSON, roomJSON, v.VideoPlatformID, v.StreamURL, v.StreamType, v.SDKEndpoint, v.SDKCameraID, v.SDKCredentialRef, v.Enabled); err != nil {
		return err
	}
	if err = replaceVideoCameraRelationsTx(ctx, tx, v.TenantID, v.CameraID, videoRelations(v)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (r *Repository) scanVideoMapping(row rowScanner) (model.VideoCameraMapping, error) {
	var v model.VideoCameraMapping
	var related, floors, rooms []byte
	err := row.Scan(&v.TenantID, &v.CameraID, &v.CameraName, &v.Brand, &v.CameraPoint, &v.DeviceID, &v.IngestMode, &v.ProjectID, &v.CityCode, &v.DistrictCode, &v.Building, &v.Floor, &v.Room, &v.AreaID, &related, &floors, &rooms, &v.VideoPlatformID, &v.StreamURL, &v.StreamType, &v.SDKEndpoint, &v.SDKCameraID, &v.SDKCredentialRef, &v.Enabled)
	if err == nil {
		_ = json.Unmarshal(related, &v.RelatedDeviceIDs)
		_ = json.Unmarshal(floors, &v.RelatedFloorIDs)
		_ = json.Unmarshal(rooms, &v.RelatedRoomIDs)
		if v.DeviceID == "" && len(v.RelatedDeviceIDs) == 1 {
			v.DeviceID = v.RelatedDeviceIDs[0]
		}
	}
	return v, err
}
func (r *Repository) GetVideoCameraMapping(ctx context.Context, tenant, camera string) (model.VideoCameraMapping, error) {
	v, err := r.scanVideoMapping(r.pool.QueryRow(ctx, `SELECT `+videoCameraMappingColumns+` FROM video_camera_mapping WHERE tenant_id=$1 AND camera_id=$2`, tenant, camera))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}
func (r *Repository) ListVideoCameraMappings(ctx context.Context, tenant string) ([]model.VideoCameraMapping, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+videoCameraMappingColumns+` FROM video_camera_mapping WHERE tenant_id=$1 ORDER BY camera_id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.VideoCameraMapping{}
	for rows.Next() {
		v, e := r.scanVideoMapping(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) ListVideoCameraMappingsPage(ctx context.Context, tenant string, limit, offset int) ([]model.VideoCameraMapping, int, error) {
	limit, offset = normalizePage(limit, offset)
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM video_camera_mapping WHERE tenant_id=$1`, tenant).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT `+videoCameraMappingColumns+` FROM video_camera_mapping WHERE tenant_id=$1 ORDER BY camera_id LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.VideoCameraMapping, 0, limit)
	for rows.Next() {
		item, scanErr := r.scanVideoMapping(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}
func (r *Repository) ReplaceVideoCameraRelations(ctx context.Context, tenant, camera string, relations []model.VideoCameraRelation) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = replaceVideoCameraRelationsTx(ctx, tx, tenant, camera, relations); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func replaceVideoCameraRelationsTx(ctx context.Context, tx pgx.Tx, tenant, camera string, relations []model.VideoCameraRelation) error {
	if _, err := tx.Exec(ctx, `DELETE FROM video_camera_relation WHERE tenant_id=$1 AND camera_id=$2`, tenant, camera); err != nil {
		return err
	}
	deviceID := ""
	for _, relation := range relations {
		if relation.TargetID == "" || relation.RelationType != "device" {
			continue
		}
		if deviceID != "" && deviceID != relation.TargetID {
			return errors.New("a camera can be associated with at most one device")
		}
		deviceID = relation.TargetID
		if _, err := tx.Exec(ctx, `INSERT INTO video_camera_relation(tenant_id,camera_id,relation_type,target_id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, tenant, camera, relation.RelationType, relation.TargetID); err != nil {
			return err
		}
	}
	deviceIDs := []string{}
	if deviceID != "" {
		deviceIDs = []string{deviceID}
	}
	floorIDs, roomIDs := []string{}, []string{}
	deviceJSON, _ := json.Marshal(deviceIDs)
	floorJSON, _ := json.Marshal(floorIDs)
	roomJSON, _ := json.Marshal(roomIDs)
	if _, err := tx.Exec(ctx, `UPDATE video_camera_mapping SET device_id=$3,related_device_ids=$4,related_floor_ids=$5,related_room_ids=$6 WHERE tenant_id=$1 AND camera_id=$2`, tenant, camera, deviceID, deviceJSON, floorJSON, roomJSON); err != nil {
		return err
	}
	return nil
}
func (r *Repository) ListVideoCameraRelations(ctx context.Context, tenant, camera string) ([]model.VideoCameraRelation, error) {
	rows, err := r.pool.Query(ctx, `SELECT tenant_id,camera_id,relation_type,target_id FROM video_camera_relation WHERE tenant_id=$1 AND camera_id=$2 ORDER BY relation_type,target_id`, tenant, camera)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.VideoCameraRelation{}
	for rows.Next() {
		var relation model.VideoCameraRelation
		if err = rows.Scan(&relation.TenantID, &relation.CameraID, &relation.RelationType, &relation.TargetID); err != nil {
			return nil, err
		}
		out = append(out, relation)
	}
	return out, rows.Err()
}
func (r *Repository) ListVideoCameraRelationsByTarget(ctx context.Context, tenant, relationType, targetID string) ([]model.VideoCameraRelation, error) {
	rows, err := r.pool.Query(ctx, `SELECT tenant_id,camera_id,relation_type,target_id FROM video_camera_relation WHERE tenant_id=$1 AND relation_type=$2 AND target_id=$3 ORDER BY camera_id`, tenant, relationType, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.VideoCameraRelation{}
	for rows.Next() {
		var relation model.VideoCameraRelation
		if err = rows.Scan(&relation.TenantID, &relation.CameraID, &relation.RelationType, &relation.TargetID); err != nil {
			return nil, err
		}
		out = append(out, relation)
	}
	return out, rows.Err()
}

func videoRelations(v model.VideoCameraMapping) []model.VideoCameraRelation {
	deviceID := strings.TrimSpace(v.DeviceID)
	if deviceID == "" {
		legacy := cleanUniqueStrings(v.RelatedDeviceIDs)
		if len(legacy) == 1 {
			deviceID = legacy[0]
		}
	}
	if deviceID == "" {
		return nil
	}
	out := []model.VideoCameraRelation{{TenantID: v.TenantID, CameraID: v.CameraID, RelationType: "device", TargetID: deviceID}}
	return out
}

func cleanUniqueStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func (r *Repository) SaveAIAnalysis(ctx context.Context, v model.AIAnalysis) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `INSERT INTO alarm_ai_analysis(tenant_id,alarm_id,knowledge_scope,body) VALUES($1,$2,$3,$4) ON CONFLICT(tenant_id,alarm_id,knowledge_scope) DO UPDATE SET body=excluded.body,created_at=now()`, v.TenantID, v.AlarmID, v.KnowledgeScope, b)
	return err
}
func (r *Repository) GetAIAnalysis(ctx context.Context, tenant, id, knowledgeScope string) (model.AIAnalysis, error) {
	var v model.AIAnalysis
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM alarm_ai_analysis WHERE tenant_id=$1 AND alarm_id=$2 AND knowledge_scope=$3`, tenant, id, knowledgeScope).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
		v.KnowledgeScope = knowledgeScope // 迁移前的记录正文中没有该字段，以列值为准。
	}
	return v, err
}
func (r *Repository) CreateAlarmAnalysisJob(ctx context.Context, v model.AlarmAnalysisJob) (bool, error) {
	b, _ := json.Marshal(v)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Keep only the newest job per alarm and scope; the partial unique index on
	// running jobs turns a concurrent start into a no-op.
	if _, err = tx.Exec(ctx, `DELETE FROM alarm_analysis_job WHERE tenant_id=$1 AND alarm_id=$2 AND knowledge_scope=$3 AND status<>'running'`, v.TenantID, v.AlarmID, v.KnowledgeScope); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO alarm_analysis_job(tenant_id,id,alarm_id,knowledge_scope,status,started_at,updated_at,body) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, v.TenantID, v.ID, v.AlarmID, v.KnowledgeScope, v.Status, v.StartedAt, v.UpdatedAt, b)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, tx.Commit(ctx)
}
func (r *Repository) UpdateRunningAlarmAnalysisJob(ctx context.Context, v model.AlarmAnalysisJob) (bool, error) {
	b, _ := json.Marshal(v)
	tag, err := r.pool.Exec(ctx, `UPDATE alarm_analysis_job SET status=$3,updated_at=$4,body=$5 WHERE tenant_id=$1 AND id=$2 AND status='running'`, v.TenantID, v.ID, v.Status, v.UpdatedAt, b)
	return err == nil && tag.RowsAffected() == 1, err
}
func (r *Repository) LatestAlarmAnalysisJob(ctx context.Context, tenant, alarmID, knowledgeScope string) (model.AlarmAnalysisJob, error) {
	var v model.AlarmAnalysisJob
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM alarm_analysis_job WHERE tenant_id=$1 AND alarm_id=$2 AND knowledge_scope=$3 ORDER BY started_at DESC, updated_at DESC LIMIT 1`, tenant, alarmID, knowledgeScope).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) SaveKnowledgeDoc(ctx context.Context, v model.KnowledgeDoc) error {
	if v.Tags == nil {
		v.Tags = []string{}
	}
	b, _ := json.Marshal(v.Metadata)
	_, err := r.pool.Exec(ctx, `INSERT INTO ai_knowledge_doc(id,tenant_id,workflow_id,product_id,category,tags,object_bucket,object_key,filename,status,metadata) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT(id) DO UPDATE SET workflow_id=excluded.workflow_id,product_id=excluded.product_id,category=excluded.category,tags=excluded.tags,status=excluded.status,metadata=excluded.metadata`, v.ID, v.TenantID, v.WorkflowID, v.ProductID, v.Category, v.Tags, v.ObjectBucket, v.ObjectKey, v.Filename, v.Status, b)
	return err
}
func (r *Repository) ListKnowledgeDocs(ctx context.Context, tenant string) ([]model.KnowledgeDoc, error) {
	return r.queryKnowledgeDocs(ctx, `SELECT id,tenant_id,coalesce(workflow_id,''),coalesce(product_id,''),coalesce(category,''),coalesce(tags,'{}'),object_bucket,object_key,filename,status,metadata,(extract(epoch from created_at)*1000)::bigint FROM ai_knowledge_doc WHERE tenant_id=$1 ORDER BY created_at DESC,id DESC`, tenant)
}

func (r *Repository) GetKnowledgeDoc(ctx context.Context, tenant, id string) (model.KnowledgeDoc, error) {
	docs, err := r.queryKnowledgeDocs(ctx, `SELECT id,tenant_id,coalesce(workflow_id,''),coalesce(product_id,''),coalesce(category,''),coalesce(tags,'{}'),object_bucket,object_key,filename,status,metadata,(extract(epoch from created_at)*1000)::bigint FROM ai_knowledge_doc WHERE tenant_id=$1 AND id=$2`, tenant, id)
	if err != nil {
		return model.KnowledgeDoc{}, err
	}
	if len(docs) == 0 {
		return model.KnowledgeDoc{}, ErrNotFound
	}
	return docs[0], nil
}

// ListAllKnowledgeDocs is used only by the knowledge index rebuild, which
// re-embeds every tenant's documents after the embedding model changes.
func (r *Repository) ListAllKnowledgeDocs(ctx context.Context) ([]model.KnowledgeDoc, error) {
	return r.queryKnowledgeDocs(ctx, `SELECT id,tenant_id,coalesce(workflow_id,''),coalesce(product_id,''),coalesce(category,''),coalesce(tags,'{}'),object_bucket,object_key,filename,status,metadata,(extract(epoch from created_at)*1000)::bigint FROM ai_knowledge_doc ORDER BY created_at,id`)
}

// knowledgeIndexLock is the advisory lock a rebuild holds exclusively and
// document jobs hold shared.
const knowledgeIndexLock = 728194603

// TryKnowledgeReindexLock holds a session advisory lock so only one API
// replica rebuilds the shared knowledge index, and no document job runs.
func (r *Repository) TryKnowledgeReindexLock(ctx context.Context) (func(), bool, error) {
	return r.tryAdvisoryLock(ctx, `SELECT pg_try_advisory_lock($1)`, `SELECT pg_advisory_unlock($1)`)
}

// TryKnowledgeDocumentLock holds the same lock shared, so every replica may
// index documents unless a rebuild is running.
func (r *Repository) TryKnowledgeDocumentLock(ctx context.Context) (func(), bool, error) {
	return r.tryAdvisoryLock(ctx, `SELECT pg_try_advisory_lock_shared($1)`, `SELECT pg_advisory_unlock_shared($1)`)
}

func (r *Repository) tryAdvisoryLock(ctx context.Context, lock, unlock string) (func(), bool, error) {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	var locked bool
	if err = conn.QueryRow(ctx, lock, knowledgeIndexLock).Scan(&locked); err != nil || !locked {
		conn.Release()
		return nil, false, err
	}
	return func() {
		_, _ = conn.Exec(context.Background(), unlock, knowledgeIndexLock)
		conn.Release()
	}, true, nil
}

func (r *Repository) queryKnowledgeDocs(ctx context.Context, query string, args ...any) ([]model.KnowledgeDoc, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.KnowledgeDoc{}
	for rows.Next() {
		var v model.KnowledgeDoc
		var metadata []byte
		if err = rows.Scan(&v.ID, &v.TenantID, &v.WorkflowID, &v.ProductID, &v.Category, &v.Tags, &v.ObjectBucket, &v.ObjectKey, &v.Filename, &v.Status, &metadata, &v.CreatedAt); err != nil {
			return nil, err
		}
		if len(metadata) > 0 {
			if err = json.Unmarshal(metadata, &v.Metadata); err != nil {
				return nil, err
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) ListKnowledgeDocsPage(ctx context.Context, tenant string, limit, offset int) ([]model.KnowledgeDoc, int, error) {
	limit, offset = normalizePage(limit, offset)
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM ai_knowledge_doc WHERE tenant_id=$1`, tenant).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT id,tenant_id,coalesce(workflow_id,''),coalesce(product_id,''),coalesce(category,''),coalesce(tags,'{}'),object_bucket,object_key,filename,status,metadata,(extract(epoch from created_at)*1000)::bigint FROM ai_knowledge_doc WHERE tenant_id=$1 ORDER BY created_at DESC,id DESC LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.KnowledgeDoc, 0, limit)
	for rows.Next() {
		var item model.KnowledgeDoc
		var metadata []byte
		if err = rows.Scan(&item.ID, &item.TenantID, &item.WorkflowID, &item.ProductID, &item.Category, &item.Tags, &item.ObjectBucket, &item.ObjectKey, &item.Filename, &item.Status, &metadata, &item.CreatedAt); err != nil {
			return nil, 0, err
		}
		if len(metadata) > 0 {
			if err = json.Unmarshal(metadata, &item.Metadata); err != nil {
				return nil, 0, err
			}
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

// KnowledgeDocSummary counts in the database so totals do not depend on the
// page being viewed. Chunks count only indexed documents.
func (r *Repository) KnowledgeDocSummary(ctx context.Context, tenant string) (model.KnowledgeSummary, error) {
	var v model.KnowledgeSummary
	err := r.pool.QueryRow(ctx, `SELECT count(*),
  count(*) FILTER (WHERE status='INDEXED'),
  count(*) FILTER (WHERE status='INDEX_FAILED'),
  coalesce(sum(CASE WHEN status='INDEXED' AND jsonb_typeof(metadata->'chunks')='number' THEN (metadata->>'chunks')::numeric END),0)::bigint,
  coalesce(sum(CASE WHEN jsonb_typeof(metadata->'size')='number' THEN (metadata->>'size')::numeric END),0)::bigint
FROM ai_knowledge_doc WHERE tenant_id=$1`, tenant).Scan(&v.Documents, &v.Indexed, &v.Failed, &v.Chunks, &v.Bytes)
	return v, err
}

func (r *Repository) SaveWorkflowKnowledgeBinding(ctx context.Context, v model.WorkflowKnowledgeBinding) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO ai_workflow_knowledge_binding(tenant_id,workflow_id,body) VALUES($1,$2,$3) ON CONFLICT(tenant_id,workflow_id) DO UPDATE SET body=excluded.body,updated_at=now()`, v.TenantID, v.WorkflowID, b)
	return err
}

func (r *Repository) GetWorkflowKnowledgeBinding(ctx context.Context, tenant, workflowID string) (model.WorkflowKnowledgeBinding, error) {
	var v model.WorkflowKnowledgeBinding
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM ai_workflow_knowledge_binding WHERE tenant_id=$1 AND workflow_id=$2`, tenant, workflowID).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}

const replayQuotaLock int64 = 728194605

func replayActive(status string) bool {
	return status == "PENDING" || status == "RUNNING"
}

func (r *Repository) SaveReplay(ctx context.Context, v model.ReplayRequest) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `INSERT INTO replay_task(id,tenant_id,status,body) VALUES($1,$2,$3,$4)`, v.ID, v.TenantID, v.Status, b)
	return err
}
func (r *Repository) UpdateReplay(ctx context.Context, v model.ReplayRequest) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `UPDATE replay_task SET status=$2,body=$3,updated_at=now() WHERE id=$1`, v.ID, v.Status, b)
	return err
}
func (r *Repository) ReserveReplay(ctx context.Context, req model.ReplayRequest, maxPerTenant, maxTotal int, now, staleBefore int64) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, replayQuotaLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE replay_task
SET status = CASE WHEN COALESCE((body->>'cancelRequested')::boolean, false) THEN 'CANCELLED' ELSE 'INTERRUPTED' END,
    body = jsonb_set(
      jsonb_set(
        body,
        '{status}',
        to_jsonb(CASE WHEN COALESCE((body->>'cancelRequested')::boolean, false) THEN 'CANCELLED'::text ELSE 'INTERRUPTED'::text END),
        true
      ),
      '{completedAt}',
      to_jsonb($2::bigint),
      true
    ),
    updated_at = now()
WHERE status IN ('PENDING', 'RUNNING')
  AND GREATEST(
        COALESCE((body->>'heartbeatAt')::bigint, 0),
        COALESCE((body->>'createdAt')::bigint, (EXTRACT(EPOCH FROM created_at) * 1000)::bigint)
      ) < $1`, staleBefore, now); err != nil {
			return err
		}
		var totalActive, tenantActive int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE tenant_id=$1) FROM replay_task WHERE status IN ('PENDING', 'RUNNING')`, req.TenantID).Scan(&totalActive, &tenantActive); err != nil {
			return err
		}
		if (maxPerTenant > 0 && tenantActive >= maxPerTenant) || (maxTotal > 0 && totalActive >= maxTotal) {
			return model.ErrReplayBusy
		}
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO replay_task(id,tenant_id,status,body) VALUES($1,$2,$3,$4)`, req.ID, req.TenantID, req.Status, b)
		return err
	})
}
func (r *Repository) UpdateReplayProgress(ctx context.Context, req model.ReplayRequest) (bool, error) {
	var cancelRequested bool
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var existingStatus string
		var b []byte
		if err := tx.QueryRow(ctx, `SELECT status, body FROM replay_task WHERE id=$1 FOR UPDATE`, req.ID).Scan(&existingStatus, &b); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var existing model.ReplayRequest
		if err := json.Unmarshal(b, &existing); err != nil {
			return err
		}
		if existingStatus == "INTERRUPTED" || existingStatus == "CANCELLED" || existing.Status == "INTERRUPTED" || existing.Status == "CANCELLED" {
			cancelRequested = true
			return nil
		}
		if existing.CancelRequested {
			req.CancelRequested = true
			if req.CancelRequestedAt == 0 {
				req.CancelRequestedAt = existing.CancelRequestedAt
			}
		}
		cancelRequested = req.CancelRequested
		out, err := json.Marshal(req)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE replay_task SET status=$2,body=$3,updated_at=now() WHERE id=$1`, req.ID, req.Status, out)
		return err
	})
	return cancelRequested, err
}
func (r *Repository) RequestReplayCancel(ctx context.Context, tenant, id string, now, staleBefore int64) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var rowTenant, rowStatus string
		var b []byte
		var createdAt time.Time
		if err := tx.QueryRow(ctx, `SELECT tenant_id, status, body, created_at FROM replay_task WHERE id=$1 FOR UPDATE`, id).Scan(&rowTenant, &rowStatus, &b, &createdAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if rowTenant != tenant {
			return ErrNotFound
		}
		var existing model.ReplayRequest
		if err := json.Unmarshal(b, &existing); err != nil {
			return err
		}
		if existing.TenantID != "" && existing.TenantID != tenant {
			return ErrNotFound
		}
		if !replayActive(rowStatus) {
			return model.ErrReplayNotRunning
		}
		existing.CancelRequested = true
		if existing.CancelRequestedAt == 0 {
			existing.CancelRequestedAt = now
		}
		last := max(existing.HeartbeatAt, existing.CreatedAt)
		if last == 0 {
			last = createdAt.UnixMilli()
		}
		if last < staleBefore {
			existing.Status = "CANCELLED"
			existing.CompletedAt = now
		} else if existing.Status == "" {
			existing.Status = rowStatus
		}
		out, err := json.Marshal(existing)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE replay_task SET status=$2,body=$3,updated_at=now() WHERE id=$1`, id, existing.Status, out)
		return err
	})
}
func (r *Repository) ExpireStaleReplay(ctx context.Context, id string, now, staleBefore int64) error {
	_, err := r.pool.Exec(ctx, `UPDATE replay_task
SET status = CASE WHEN COALESCE((body->>'cancelRequested')::boolean, false) THEN 'CANCELLED' ELSE 'INTERRUPTED' END,
    body = jsonb_set(
      jsonb_set(
        body,
        '{status}',
        to_jsonb(CASE WHEN COALESCE((body->>'cancelRequested')::boolean, false) THEN 'CANCELLED'::text ELSE 'INTERRUPTED'::text END),
        true
      ),
      '{completedAt}',
      to_jsonb($3::bigint),
      true
    ),
    updated_at = now()
WHERE id = $1
  AND status IN ('PENDING', 'RUNNING')
  AND GREATEST(
        COALESCE((body->>'heartbeatAt')::bigint, 0),
        COALESCE((body->>'createdAt')::bigint, (EXTRACT(EPOCH FROM created_at) * 1000)::bigint)
      ) < $2`, id, staleBefore, now)
	return err
}
func (r *Repository) GetReplay(ctx context.Context, id string) (model.ReplayRequest, error) {
	var v model.ReplayRequest
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM replay_task WHERE id=$1`, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) SaveAudit(ctx context.Context, v model.AuditLog) error {
	b, _ := json.Marshal(v.Details)
	_, err := r.pool.Exec(ctx, `INSERT INTO audit_log(id,tenant_id,actor,action,target_type,target_id,details,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, v.ID, v.TenantID, v.Actor, v.Action, v.TargetType, v.TargetID, b, v.CreatedAt)
	return err
}
func (r *Repository) ListAudits(ctx context.Context, f ports.AuditFilter) ([]model.AuditLog, int, error) {
	where := []string{"tenant_id=$1"}
	args := []any{f.TenantID}
	add := func(expr string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(expr, len(args)))
	}
	if f.Actor != "" {
		add("actor=$%d", f.Actor)
	}
	if f.Action != "" {
		add("action=$%d", f.Action)
	}
	if f.TargetType != "" {
		add("target_type=$%d", f.TargetType)
	}
	if f.TargetID != "" {
		add("target_id=$%d", f.TargetID)
	}
	if f.Start > 0 {
		add("created_at>=$%d", f.Start)
	}
	if f.End > 0 {
		add("created_at<=$%d", f.End)
	}
	cond := strings.Join(where, " AND ")
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := max(f.Offset, 0)
	args = append(args, limit, offset)
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`SELECT id,tenant_id,actor,action,target_type,target_id,details,created_at FROM audit_log WHERE %s ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`, cond, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []model.AuditLog{}
	for rows.Next() {
		var (
			v   model.AuditLog
			raw []byte
		)
		if err = rows.Scan(&v.ID, &v.TenantID, &v.Actor, &v.Action, &v.TargetType, &v.TargetID, &raw, &v.CreatedAt); err != nil {
			return nil, 0, err
		}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &v.Details)
		}
		out = append(out, v)
	}
	return out, total, rows.Err()
}
func (r *Repository) SaveAIToolCall(ctx context.Context, v model.AIToolCallLog) error {
	in, _ := json.Marshal(v.Input)
	out, _ := json.Marshal(v.Output)
	if v.Error != "" {
		out, _ = json.Marshal(map[string]any{"error": v.Error, "output": v.Output})
	}
	_, err := r.pool.Exec(ctx, `INSERT INTO ai_tool_call_log(tenant_id,actor,tool,trace_id,input,output,success,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,to_timestamp($8::double precision/1000))`, v.TenantID, v.Actor, v.Tool, v.ID, in, out, v.Success, v.CreatedAt)
	return err
}
func (r *Repository) LoadAIProviderConfig(ctx context.Context) (ports.AIPluginConfig, bool, error) {
	var provider, modelName string
	var raw []byte
	err := r.pool.QueryRow(ctx, `SELECT provider,model,config FROM ai_model_config WHERE id='__active__' AND enabled=true`).Scan(&provider, &modelName, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.AIPluginConfig{}, false, nil
	}
	if err != nil {
		return ports.AIPluginConfig{}, false, err
	}
	var values struct {
		BaseURL   string `json:"baseUrl"`
		APIKey    string `json:"apiKey"`
		MaxTokens int    `json:"maxTokens"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &values); err != nil {
			return ports.AIPluginConfig{}, false, err
		}
	}
	return ports.AIPluginConfig{Provider: provider, BaseURL: values.BaseURL, Model: modelName, APIKey: values.APIKey, MaxTokens: values.MaxTokens}, true, nil
}
func (r *Repository) SaveAIProviderConfig(ctx context.Context, v ports.AIPluginConfig) error {
	raw, _ := json.Marshal(map[string]any{"baseUrl": v.BaseURL, "apiKey": v.APIKey, "maxTokens": v.MaxTokens})
	_, err := r.pool.Exec(ctx, `
		INSERT INTO ai_model_config(id,tenant_id,provider,model,config,enabled,updated_at)
		VALUES('__active__','__global__',$1,$2,$3,true,now())
		ON CONFLICT(id) DO UPDATE SET tenant_id=EXCLUDED.tenant_id,provider=EXCLUDED.provider,model=EXCLUDED.model,config=EXCLUDED.config,enabled=true,updated_at=now()
	`, v.Provider, v.Model, raw)
	return err
}

func (r *Repository) ListAIWorkflowManifests(ctx context.Context) ([]ports.StoredAIWorkflowManifest, error) {
	rows, err := r.pool.Query(ctx, `SELECT id,manifest,deleted FROM ai_workflow_manifest ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.StoredAIWorkflowManifest
	for rows.Next() {
		var v ports.StoredAIWorkflowManifest
		var raw []byte
		if err = rows.Scan(&v.ID, &raw, &v.Deleted); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &v.Manifest); err != nil {
			return nil, fmt.Errorf("stored Agent manifest %s is invalid: %w", v.ID, err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) SaveAIWorkflowManifest(ctx context.Context, v ports.StoredAIWorkflowManifest) error {
	raw, err := json.Marshal(v.Manifest)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO ai_workflow_manifest(id,manifest,deleted,updated_at) VALUES($1,$2,$3,now())
		ON CONFLICT(id) DO UPDATE SET manifest=EXCLUDED.manifest,deleted=EXCLUDED.deleted,updated_at=now()`, v.ID, raw, v.Deleted)
	return err
}

// Pool exposes the existing primary pool to platform adapters; callers do not own it.
func (r *Repository) Pool() *pgxpool.Pool { return r.pool }

func (r *Repository) Health(ctx context.Context) error { return r.pool.Ping(ctx) }
func (r *Repository) Close() error {
	if r.marks != nil {
		r.marks.close()
	}
	if r.stop != nil {
		r.stop()
	}
	if r.replica != nil {
		r.replica.pool.Close()
	}
	r.pool.Close()
	return nil
}

var _ = fmt.Sprintf
var _ = strings.Builder{}

func (r *Repository) MarkRawParseResult(ctx context.Context, tenant, id string, receivedAt, at int64, message string) error {
	if r.marks != nil {
		r.marks.addParsed(tenant, id, receivedAt, at, message)
		return nil
	}
	q, args := withReceivedAt(`UPDATE raw_archive_index SET parse_attempted_at=$3,parse_error=$4 WHERE tenant_id=$1 AND message_id=$2`, []any{tenant, id, at, message}, receivedAt)
	_, err := r.pool.Exec(ctx, q, args...)
	return err
}

// withReceivedAt adds the partition key when it is known, so the statement
// touches one monthly partition of raw_archive_index instead of all.
func withReceivedAt(q string, args []any, receivedAt int64) (string, []any) {
	if receivedAt <= 0 {
		return q, args
	}
	args = append(args, receivedAt)
	return q + fmt.Sprintf(" AND received_at=$%d", len(args)), args
}

func (r *Repository) UpdateDeviceAccessStatus(ctx context.Context, expected model.DeviceAccessProfile, status, message string, at int64) (bool, error) {
	snapshot, err := json.Marshal(expected)
	if err != nil {
		return false, err
	}
	patch := map[string]any{"runtimeStatus": status, "lastError": message}
	if status == "ONLINE" || (status == "LISTENING" && at > 0) {
		patch["lastSuccessAt"] = at
	} else if status == "ERROR" {
		patch["lastErrorAt"] = at
	}
	change, err := json.Marshal(patch)
	if err != nil {
		return false, err
	}
	result, err := r.pool.Exec(ctx, `UPDATE device_access_profile SET body=body || $4::jsonb WHERE tenant_id=$1 AND id=$2 AND (body - ARRAY['runtimeStatus','lastError','lastSuccessAt','lastErrorAt']) = ($3::jsonb - ARRAY['runtimeStatus','lastError','lastSuccessAt','lastErrorAt'])`, expected.TenantID, expected.ID, snapshot, change)
	return result.RowsAffected() == 1, err
}

// HasOpenAlarm reads the trigger-maintained counter (migration 0012).
func (r *Repository) HasOpenAlarm(ctx context.Context, tenant, device string) (bool, error) {
	var exists bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_open_alarm WHERE tenant_id=$1 AND device_id=$2 AND open_count>0)`, tenant, device).Scan(&exists)
	return exists, err
}

func (r *Repository) LoadDeviceStateWithAlarms(ctx context.Context, tenant, device string) (model.DeviceState, bool, error) {
	var v model.DeviceState
	var body []byte
	var version *int64
	var open bool
	err := r.pool.QueryRow(ctx, `SELECT s.body, s.version, EXISTS(SELECT 1 FROM device_open_alarm WHERE tenant_id=$1 AND device_id=$2 AND open_count>0)
FROM (SELECT 1) one LEFT JOIN device_state s ON s.tenant_id=$1 AND s.device_id=$2`, tenant, device).Scan(&body, &version, &open)
	if err != nil {
		return v, false, err
	}
	if version == nil {
		return v, open, ErrNotFound
	}
	if err = json.Unmarshal(body, &v); err != nil {
		return v, open, err
	}
	v.Version = *version
	return v, open, nil
}

// CompleteStandardMessage writes the state and the processed mark in one
// statement: the mark depends on the state row, so a version conflict
// leaves the message pending for the retry.
func (r *Repository) CompleteStandardMessage(ctx context.Context, state *model.DeviceState, tenant, messageID string, token int64) (bool, error) {
	mark := `UPDATE standard_message SET processed_at=GREATEST(` + nowMS + `,1),claim_expires_at=0 WHERE tenant_id=$1 AND message_id=$2 AND claim_token=$3 AND processed_at=0`
	var written, marked int64
	var err error
	if state == nil {
		err = r.pool.QueryRow(ctx, `WITH m AS (`+mark+` RETURNING 1) SELECT 1, (SELECT count(*) FROM m)`, tenant, messageID, token).Scan(&written, &marked)
	} else {
		v := *state
		b, _ := json.Marshal(v)
		write := `UPDATE device_state SET product_id=$6,business_status=$7,last_seen_at=$8,body=$9,offline_check_at=$10,updated_at=now(),version=version+1 WHERE tenant_id=$4 AND device_id=$5 AND version=$11 RETURNING 1`
		if v.Version == 0 {
			write = `INSERT INTO device_state(tenant_id,device_id,product_id,business_status,last_seen_at,body,version,offline_check_at) VALUES($4,$5,$6,$7,$8,$9,1,$10) ON CONFLICT(tenant_id,device_id) DO NOTHING RETURNING 1`
		}
		args := []any{tenant, messageID, token, v.TenantID, v.DeviceID, v.ProductID, v.BusinessStatus, v.LastSeenAt, b, v.OfflineCheckAt()}
		if v.Version != 0 {
			args = append(args, v.Version)
		}
		err = r.pool.QueryRow(ctx, `WITH s AS (`+write+`), m AS (`+mark+` AND EXISTS (SELECT 1 FROM s) RETURNING 1)
SELECT (SELECT count(*) FROM s), (SELECT count(*) FROM m)`, args...).Scan(&written, &marked)
	}
	if err != nil || written == 0 {
		return false, err
	}
	if marked == 0 {
		var current int64
		if err = r.pool.QueryRow(ctx, `SELECT claim_token FROM standard_message WHERE tenant_id=$1 AND message_id=$2`, tenant, messageID).Scan(&current); errors.Is(err, pgx.ErrNoRows) {
			return true, ErrNotFound
		} else if err != nil {
			return true, err
		}
		return true, model.ErrStaleClaim
	}
	return true, nil
}
