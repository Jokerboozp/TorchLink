package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"time"
)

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
	return r.listRawIndexesOrdered(ctx, f, false)
}

func (r *Repository) ListRawIndexesAsc(ctx context.Context, f ports.RawFilter) ([]model.RawArchiveIndex, error) {
	return r.listRawIndexesOrdered(ctx, f, true)
}

func (r *Repository) listRawIndexesOrdered(ctx context.Context, f ports.RawFilter, asc bool) ([]model.RawArchiveIndex, error) {
	from, args := rawFilterSQL(f)
	offset := f.Offset
	if f.After != nil {
		args = append(args, f.After.ReceivedAt, f.After.MessageID)
		cmp := "<"
		if asc {
			cmp = ">"
		}
		from += fmt.Sprintf(" AND (r.received_at, r.message_id) %s ($%d, $%d)", cmp, len(args)-1, len(args))
		offset = 0
	}
	q := `SELECT r.message_id,r.tenant_id,r.product_id,r.device_id,r.protocol,r.payload_format,r.object_bucket,r.object_key,r.object_offset,r.payload_hash,r.payload_size,r.received_at,r.archived_at,r.published_at,r.publish_attempts,r.last_publish_error,r.parse_attempted_at,r.parse_error FROM ` + from
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	args = append(args, limit, offset)
	dir := "DESC"
	if asc {
		dir = "ASC"
	}
	q += fmt.Sprintf(" ORDER BY r.received_at %s,r.message_id %s LIMIT $%d OFFSET $%d", dir, dir, len(args)-1, len(args))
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

// ResetStandardMessagesByRaw removes previously processed standard messages for
// a raw message so a replay REINGEST can re-claim and reprocess it cleanly.
func (r *Repository) ResetStandardMessagesByRaw(ctx context.Context, tenant, rawID string) error {
	_, err := r.pool.Exec(ctx, `WITH d AS (DELETE FROM standard_message WHERE tenant_id=$1 AND raw_message_id=$2 RETURNING message_id)
DELETE FROM standard_message_key WHERE tenant_id=$1 AND message_id IN (SELECT message_id FROM d)`, tenant, rawID)
	return err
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
	rows, err := r.reader().Query(ctx, `SELECT ts, properties -> $3, message_id FROM standard_message WHERE tenant_id=$1 AND device_id=$2 AND properties ? $3 AND ts >= $4::bigint AND ($4::bigint <= 0 OR created_at >= $4 - 86400000) AND ($5::bigint=0 OR (ts <= $5 AND created_at <= $5 + 86400000)) ORDER BY ts DESC LIMIT $6`, tenant, device, property, start, end, limit)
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
	where := `WHERE tenant_id=$1 AND device_id=$2 AND properties ? $3 AND ts >= $4::bigint AND ($4::bigint <= 0 OR created_at >= $4 - 86400000) AND ($5::bigint=0 OR (ts <= $5 AND created_at <= $5 + 86400000))`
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
