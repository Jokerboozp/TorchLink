package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"iot-platform/internal/cameras"
)

// CameraStore implements cameras.Store on PostgreSQL.
func (r *Repository) CameraStore() cameras.Store { return cameraStore{r} }

type cameraStore struct{ r *Repository }

const (
	gbDeviceColumns = `id, tenant_id, gb_device_id, name, vendor, transport, password_enc,
		remote_ip, remote_port, status, last_heartbeat_at, site_id, building_id,
		enabled, created_at, updated_at`
	cameraColumns = `id, tenant_id, name, code, access_type, gb_device_id, gb_channel_id,
		stream_url_enc, sub_stream_url_enc, vendor, site_id, building_id, floor_id,
		x, y, status, last_checked_at, last_error, enabled, created_at, updated_at`
	cameraBindingColumns = `id, tenant_id, camera_id, target_type, target_id, priority, auto_popup, created_at`
)

func isPGUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func scanGBDevice(row pgx.Row) (cameras.GBDevice, error) {
	var d cameras.GBDevice
	err := row.Scan(
		&d.ID, &d.TenantID, &d.GBDeviceID, &d.Name, &d.Vendor, &d.Transport, &d.PasswordEnc,
		&d.RemoteIP, &d.RemotePort, &d.Status, &d.LastHeartbeatAt, &d.SiteID, &d.BuildingID,
		&d.Enabled, &d.CreatedAt, &d.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, cameras.ErrNotFound
	}
	return d, err
}

func scanCamera(row pgx.Row) (cameras.Camera, error) {
	var c cameras.Camera
	err := row.Scan(
		&c.ID, &c.TenantID, &c.Name, &c.Code, &c.AccessType, &c.GBDeviceID, &c.GBChannelID,
		&c.StreamURLEnc, &c.SubStreamURLEnc, &c.Vendor, &c.SiteID, &c.BuildingID, &c.FloorID,
		&c.X, &c.Y, &c.Status, &c.LastCheckedAt, &c.LastError, &c.Enabled, &c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, cameras.ErrNotFound
	}
	return c, err
}

func scanCameraBindings(rows pgx.Rows) ([]cameras.CameraBinding, error) {
	defer rows.Close()
	out := []cameras.CameraBinding{}
	for rows.Next() {
		var b cameras.CameraBinding
		if err := rows.Scan(&b.ID, &b.TenantID, &b.CameraID, &b.TargetType, &b.TargetID, &b.Priority, &b.AutoPopup, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s cameraStore) ListGBDevices(ctx context.Context, tenantID string) ([]cameras.GBDevice, error) {
	rows, err := s.r.pool.Query(ctx, `SELECT `+gbDeviceColumns+` FROM gb_device WHERE tenant_id = $1 ORDER BY updated_at DESC, id ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cameras.GBDevice{}
	for rows.Next() {
		d, err := scanGBDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s cameraStore) GetGBDevice(ctx context.Context, tenantID, id string) (cameras.GBDevice, error) {
	return scanGBDevice(s.r.pool.QueryRow(ctx, `SELECT `+gbDeviceColumns+` FROM gb_device WHERE tenant_id = $1 AND id = $2`, tenantID, id))
}

func (s cameraStore) FindGBDeviceByCode(ctx context.Context, gbDeviceID string) (cameras.GBDevice, error) {
	return scanGBDevice(s.r.pool.QueryRow(ctx, `SELECT `+gbDeviceColumns+` FROM gb_device WHERE gb_device_id = $1`, gbDeviceID))
}

func (s cameraStore) SaveGBDevice(ctx context.Context, dev cameras.GBDevice) (cameras.GBDevice, error) {
	_, err := s.r.pool.Exec(ctx, `
		INSERT INTO gb_device (`+gbDeviceColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		ON CONFLICT (id) DO UPDATE SET
			gb_device_id = EXCLUDED.gb_device_id,
			name = EXCLUDED.name,
			vendor = EXCLUDED.vendor,
			transport = EXCLUDED.transport,
			password_enc = EXCLUDED.password_enc,
			site_id = EXCLUDED.site_id,
			building_id = EXCLUDED.building_id,
			enabled = EXCLUDED.enabled,
			updated_at = EXCLUDED.updated_at
		WHERE gb_device.tenant_id = EXCLUDED.tenant_id`,
		dev.ID, dev.TenantID, dev.GBDeviceID, dev.Name, dev.Vendor, dev.Transport, dev.PasswordEnc,
		dev.RemoteIP, dev.RemotePort, dev.Status, dev.LastHeartbeatAt, dev.SiteID, dev.BuildingID,
		dev.Enabled, dev.CreatedAt, dev.UpdatedAt,
	)
	if isPGUniqueViolation(err) {
		return cameras.GBDevice{}, cameras.ErrConflict
	}
	if err != nil {
		return cameras.GBDevice{}, err
	}
	return s.GetGBDevice(ctx, dev.TenantID, dev.ID)
}

func (s cameraStore) UpdateGBDeviceRuntime(ctx context.Context, id, remoteIP string, remotePort int, status string, heartbeatAt int64) error {
	_, err := s.r.pool.Exec(ctx, `
		UPDATE gb_device
		SET remote_ip = CASE WHEN $2::text <> '' THEN $2::text ELSE remote_ip END,
		    remote_port = CASE WHEN $3::int > 0 THEN $3::int ELSE remote_port END,
		    status = $4,
		    last_heartbeat_at = CASE WHEN $5::bigint > 0 THEN $5::bigint ELSE last_heartbeat_at END
		WHERE id = $1`, id, remoteIP, remotePort, status, heartbeatAt)
	return err
}

func (s cameraStore) MarkExpiredGBDevicesOffline(ctx context.Context, cutoff int64) ([]string, error) {
	rows, err := s.r.pool.Query(ctx, `
		UPDATE gb_device
		SET status = $1
		WHERE status = $2 AND last_heartbeat_at > 0 AND last_heartbeat_at < $3
		RETURNING gb_device_id`, cameras.StatusOffline, cameras.StatusOnline, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, rows.Err()
}

func (s cameraStore) DeleteGBDevice(ctx context.Context, tenantID, id string) error {
	tag, err := s.r.pool.Exec(ctx, `DELETE FROM gb_device WHERE tenant_id = $1 AND id = $2`, tenantID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return cameras.ErrNotFound
	}
	return nil
}

func (s cameraStore) ListCameras(ctx context.Context, filter cameras.CameraFilter) ([]cameras.Camera, error) {
	where := []string{"tenant_id = $1"}
	args := []any{filter.TenantID}
	add := func(expr string, val any) {
		args = append(args, val)
		where = append(where, fmt.Sprintf(expr, len(args)))
	}
	if filter.SiteID != "" {
		add("site_id = $%d", filter.SiteID)
	}
	if filter.BuildingID != "" {
		add("building_id = $%d", filter.BuildingID)
	}
	if filter.FloorID != "" {
		add("floor_id = $%d", filter.FloorID)
	}
	if filter.AccessType != "" {
		add("access_type = $%d", filter.AccessType)
	}
	if filter.GBDeviceID != "" {
		add("gb_device_id = $%d", filter.GBDeviceID)
	}
	if kw := strings.TrimSpace(filter.Keyword); kw != "" {
		args = append(args, "%"+kw+"%")
		n := len(args)
		where = append(where, fmt.Sprintf("(name ILIKE $%d OR code ILIKE $%d OR gb_device_id ILIKE $%d OR gb_channel_id ILIKE $%d OR vendor ILIKE $%d)", n, n, n, n, n))
	}
	query := `SELECT ` + cameraColumns + ` FROM camera WHERE ` + strings.Join(where, " AND ") + ` ORDER BY updated_at DESC, id ASC`
	rows, err := s.r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cameras.Camera{}
	for rows.Next() {
		c, err := scanCamera(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s cameraStore) GetCamera(ctx context.Context, tenantID, id string) (cameras.Camera, error) {
	return scanCamera(s.r.pool.QueryRow(ctx, `SELECT `+cameraColumns+` FROM camera WHERE tenant_id = $1 AND id = $2`, tenantID, id))
}

func (s cameraStore) SaveCamera(ctx context.Context, cam cameras.Camera) (cameras.Camera, error) {
	_, err := s.r.pool.Exec(ctx, `
		INSERT INTO camera (`+cameraColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			code = EXCLUDED.code,
			access_type = EXCLUDED.access_type,
			gb_device_id = EXCLUDED.gb_device_id,
			gb_channel_id = EXCLUDED.gb_channel_id,
			stream_url_enc = EXCLUDED.stream_url_enc,
			sub_stream_url_enc = EXCLUDED.sub_stream_url_enc,
			vendor = EXCLUDED.vendor,
			site_id = EXCLUDED.site_id,
			building_id = EXCLUDED.building_id,
			floor_id = EXCLUDED.floor_id,
			x = EXCLUDED.x,
			y = EXCLUDED.y,
			enabled = EXCLUDED.enabled,
			updated_at = EXCLUDED.updated_at
		WHERE camera.tenant_id = EXCLUDED.tenant_id`,
		cam.ID, cam.TenantID, cam.Name, cam.Code, cam.AccessType, cam.GBDeviceID, cam.GBChannelID,
		cam.StreamURLEnc, cam.SubStreamURLEnc, cam.Vendor, cam.SiteID, cam.BuildingID, cam.FloorID,
		cam.X, cam.Y, cam.Status, cam.LastCheckedAt, cam.LastError, cam.Enabled, cam.CreatedAt, cam.UpdatedAt,
	)
	if isPGUniqueViolation(err) {
		return cameras.Camera{}, cameras.ErrConflict
	}
	if err != nil {
		return cameras.Camera{}, err
	}
	return s.GetCamera(ctx, cam.TenantID, cam.ID)
}

func (s cameraStore) UpsertGBChannel(ctx context.Context, cam cameras.Camera) (cameras.Camera, error) {
	var id string
	err := s.r.pool.QueryRow(ctx, `
		INSERT INTO camera (
			id, tenant_id, name, code, access_type, gb_device_id, gb_channel_id,
			vendor, site_id, building_id, status, last_checked_at, enabled, created_at, updated_at
		) VALUES ($1,$2,$3,$4,'gb28181',$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (tenant_id, gb_device_id, gb_channel_id)
		WHERE access_type = 'gb28181' AND gb_device_id <> '' AND gb_channel_id <> ''
		DO UPDATE SET
			name = EXCLUDED.name,
			vendor = CASE WHEN camera.vendor = '' THEN EXCLUDED.vendor ELSE camera.vendor END,
			site_id = CASE WHEN camera.site_id = '' THEN EXCLUDED.site_id ELSE camera.site_id END,
			building_id = CASE WHEN camera.building_id = '' THEN EXCLUDED.building_id ELSE camera.building_id END,
			status = EXCLUDED.status,
			last_checked_at = EXCLUDED.last_checked_at,
			updated_at = EXCLUDED.updated_at
		RETURNING id`,
		cam.ID, cam.TenantID, cam.Name, cam.Code, cam.GBDeviceID, cam.GBChannelID,
		cam.Vendor, cam.SiteID, cam.BuildingID, cam.Status, cam.LastCheckedAt, cam.Enabled, cam.CreatedAt, cam.UpdatedAt,
	).Scan(&id)
	if err != nil {
		return cameras.Camera{}, err
	}
	return s.GetCamera(ctx, cam.TenantID, id)
}

func (s cameraStore) UpdateCameraStatus(ctx context.Context, tenantID, id, status string, checkedAt int64, lastErr string) error {
	_, err := s.r.pool.Exec(ctx, `
		UPDATE camera SET status = $3, last_checked_at = $4, last_error = $5
		WHERE tenant_id = $1 AND id = $2`, tenantID, id, status, checkedAt, lastErr)
	return err
}

func (s cameraStore) UpdateGBDeviceCamerasStatus(ctx context.Context, gbDeviceID, status string, checkedAt int64) error {
	_, err := s.r.pool.Exec(ctx, `
		UPDATE camera SET status = $2, last_checked_at = $3
		WHERE access_type = 'gb28181' AND gb_device_id = $1`, gbDeviceID, status, checkedAt)
	return err
}

func (s cameraStore) DeleteCamera(ctx context.Context, tenantID, id string) error {
	tag, err := s.r.pool.Exec(ctx, `DELETE FROM camera WHERE tenant_id = $1 AND id = $2`, tenantID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return cameras.ErrNotFound
	}
	return nil
}

func (s cameraStore) ListCameraBindings(ctx context.Context, tenantID, cameraID string) ([]cameras.CameraBinding, error) {
	rows, err := s.r.pool.Query(ctx, `SELECT `+cameraBindingColumns+` FROM camera_binding WHERE tenant_id = $1 AND camera_id = $2 ORDER BY priority ASC, id ASC`, tenantID, cameraID)
	if err != nil {
		return nil, err
	}
	return scanCameraBindings(rows)
}

func (s cameraStore) ListTenantBindings(ctx context.Context, tenantID string) ([]cameras.CameraBinding, error) {
	rows, err := s.r.pool.Query(ctx, `SELECT `+cameraBindingColumns+` FROM camera_binding WHERE tenant_id = $1 ORDER BY priority ASC, id ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	return scanCameraBindings(rows)
}

func (s cameraStore) ReplaceCameraBindings(ctx context.Context, tenantID, cameraID string, bindings []cameras.CameraBinding) ([]cameras.CameraBinding, error) {
	tx, err := s.r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM camera_binding WHERE tenant_id = $1 AND camera_id = $2`, tenantID, cameraID); err != nil {
		return nil, err
	}
	for _, b := range bindings {
		if _, err := tx.Exec(ctx, `INSERT INTO camera_binding (`+cameraBindingColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			b.ID, tenantID, cameraID, b.TargetType, b.TargetID, b.Priority, b.AutoPopup, b.CreatedAt,
		); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.ListCameraBindings(ctx, tenantID, cameraID)
}

func (s cameraStore) FindBindingsByTarget(ctx context.Context, tenantID, targetType, targetID string) ([]cameras.CameraBinding, error) {
	rows, err := s.r.pool.Query(ctx, `SELECT `+cameraBindingColumns+` FROM camera_binding WHERE tenant_id = $1 AND target_type = $2 AND target_id = $3 ORDER BY priority ASC, id ASC`, tenantID, targetType, targetID)
	if err != nil {
		return nil, err
	}
	return scanCameraBindings(rows)
}
