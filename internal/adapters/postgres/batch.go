package postgres

import (
	"context"
	"encoding/json"

	"iot-platform/internal/model"
)

func (r *Repository) GetProductsByIDs(ctx context.Context, tenant string, ids []string) (map[string]model.Product, error) {
	out := make(map[string]model.Product, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM iot_product WHERE tenant_id=$1 AND id=ANY($2::text[])`, tenant, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var body []byte
		var value model.Product
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(body, &value); err != nil {
			return nil, err
		}
		out[value.ID] = value
	}
	return out, rows.Err()
}

func (r *Repository) GetDeviceStatesByIDs(ctx context.Context, tenant string, ids []string) (map[string]model.DeviceState, error) {
	out := make(map[string]model.DeviceState, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM device_state WHERE tenant_id=$1 AND device_id=ANY($2::text[])`, tenant, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var body []byte
		var value model.DeviceState
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(body, &value); err != nil {
			return nil, err
		}
		out[value.DeviceID] = value
	}
	return out, rows.Err()
}

func (r *Repository) GetProductProtocolBindingsByIDs(ctx context.Context, tenant string, ids []string) (map[string]model.ProductProtocolBinding, error) {
	out := make(map[string]model.ProductProtocolBinding, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT product_id,body FROM product_protocol_binding WHERE tenant_id=$1 AND product_id=ANY($2::text[])`, tenant, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var body []byte
		var value model.ProductProtocolBinding
		if err = rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(body, &value); err != nil {
			return nil, err
		}
		out[id] = value
	}
	return out, rows.Err()
}

func (r *Repository) GetStandardMessagesByRawIDs(ctx context.Context, tenant string, ids []string) (map[string]model.StandardMessage, error) {
	out := make(map[string]model.StandardMessage, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT DISTINCT ON (raw_message_id) raw_message_id,body FROM standard_message WHERE tenant_id=$1 AND raw_message_id=ANY($2::text[]) ORDER BY raw_message_id,ts DESC,message_id DESC`, tenant, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var body []byte
		var value model.StandardMessage
		if err = rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(body, &value); err != nil {
			return nil, err
		}
		out[id] = value
	}
	return out, rows.Err()
}

func (r *Repository) ListRecentDeviceMessages(ctx context.Context, tenant string, deviceIDs []string, perDeviceLimit int) (map[string][]model.StandardMessage, error) {
	out := make(map[string][]model.StandardMessage, len(deviceIDs))
	if len(deviceIDs) == 0 || perDeviceLimit <= 0 {
		return out, nil
	}
	rows, err := r.reader().Query(ctx, `
SELECT d.id, m.body
FROM (SELECT DISTINCT id FROM unnest($2::text[]) AS u(id)) d
CROSS JOIN LATERAL (
	SELECT ts, message_id, body
	FROM standard_message
	WHERE tenant_id=$1 AND device_id=d.id
	ORDER BY ts DESC, message_id DESC
	LIMIT $3
) m
ORDER BY d.id, m.ts DESC, m.message_id DESC`, tenant, deviceIDs, perDeviceLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var body []byte
		var value model.StandardMessage
		if err = rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(body, &value); err != nil {
			return nil, err
		}
		out[id] = append(out[id], value)
	}
	return out, rows.Err()
}

// Use the device/time index for the first observation of each day and the
// most recent readings. A high reporting rate cannot crowd out older days.
func (r *Repository) InspectionSamples(ctx context.Context, tenant string, ids []string, now int64, telemetry, communication bool) (map[string]model.InspectionSamples, error) {
	out := make(map[string]model.InspectionSamples, len(ids))
	if len(ids) == 0 || !telemetry && !communication {
		return out, nil
	}
	rows, err := r.reader().Query(ctx, `
 WITH devices AS (SELECT DISTINCT unnest($2::text[]) AS id)
 SELECT d.id,m.ts,m.properties,0 AS switches FROM devices d
 CROSS JOIN LATERAL (
   (SELECT ts,message_id,properties FROM standard_message WHERE tenant_id=$1 AND device_id=d.id
     AND created_at >= $3::bigint-604800000 AND ts BETWEEN $3::bigint-604800000 AND $3 AND properties <> '{}'::jsonb ORDER BY ts DESC,message_id DESC LIMIT 20)
   UNION
   SELECT obs.* FROM generate_series(1,7) AS days(n)
   CROSS JOIN LATERAL (SELECT ts,message_id,properties FROM standard_message WHERE tenant_id=$1 AND device_id=d.id
     AND created_at >= $3::bigint-n*86400000 AND ts >= $3::bigint-n*86400000 AND ts < $3::bigint-(n-1)*86400000 AND properties <> '{}'::jsonb ORDER BY ts,message_id LIMIT 1) obs
 ) m WHERE $4
 UNION ALL
 SELECT device_id,0::bigint,NULL::jsonb,count(*)::int FROM (
   SELECT device_id,business_status,lag(business_status) OVER(PARTITION BY device_id ORDER BY id) AS prior
   FROM device_state_event WHERE $5 AND tenant_id=$1 AND device_id=ANY($2) AND business_status IN ('ONLINE','OFFLINE')
   AND created_at BETWEEN to_timestamp(($3::bigint-86400000)/1000.0) AND to_timestamp($3::bigint/1000.0)
 ) s WHERE prior<>business_status GROUP BY device_id ORDER BY 1,2`, tenant, ids, now, telemetry, communication)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var m model.StandardMessage
		var raw []byte
		var switches int
		if err = rows.Scan(&id, &m.Timestamp, &raw, &switches); err != nil {
			return nil, err
		}
		v := out[id]
		if switches > 0 {
			v.Switches = switches
		} else {
			if err = json.Unmarshal(raw, &m.Properties); err != nil {
				return nil, err
			}
			v.Messages = append(v.Messages, m)
		}
		out[id] = v
	}
	return out, rows.Err()
}
