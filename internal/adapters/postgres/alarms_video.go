package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"strings"
	"time"
)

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
	if f.VideoEventID != "" {
		args = append(args, f.VideoEventID)
		idx := len(args)
		conditions = append(conditions, fmt.Sprintf("(body->'details'->'videoEvent'->>'eventId'=$%d OR body->'details'->'latestVideoEvent'->>'eventId'=$%d OR body->'details'->'videoConfirmation'->>'eventId'=$%d)", idx, idx, idx))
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
