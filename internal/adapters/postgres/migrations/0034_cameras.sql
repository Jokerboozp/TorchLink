-- Camera video access (GB/T 28181 & RTSP/RTMP/HLS/FLV) and alarm linkage tables.

CREATE TABLE IF NOT EXISTS gb_device (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  gb_device_id TEXT NOT NULL,
  name TEXT NOT NULL,
  vendor TEXT NOT NULL DEFAULT '',
  transport TEXT NOT NULL DEFAULT 'tcp_passive',
  password_enc TEXT NOT NULL DEFAULT '',
  remote_ip TEXT NOT NULL DEFAULT '',
  remote_port INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'offline',
  last_heartbeat_at BIGINT NOT NULL DEFAULT 0,
  site_id TEXT NOT NULL DEFAULT '',
  building_id TEXT NOT NULL DEFAULT '',
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (gb_device_id)
);

CREATE INDEX IF NOT EXISTS gb_device_tenant_idx ON gb_device (tenant_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS camera (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  name TEXT NOT NULL,
  code TEXT NOT NULL DEFAULT '',
  access_type TEXT NOT NULL DEFAULT 'rtsp',
  gb_device_id TEXT NOT NULL DEFAULT '',
  gb_channel_id TEXT NOT NULL DEFAULT '',
  stream_url_enc TEXT NOT NULL DEFAULT '',
  sub_stream_url_enc TEXT NOT NULL DEFAULT '',
  vendor TEXT NOT NULL DEFAULT '',
  site_id TEXT NOT NULL DEFAULT '',
  building_id TEXT NOT NULL DEFAULT '',
  floor_id TEXT NOT NULL DEFAULT '',
  x DOUBLE PRECISION,
  y DOUBLE PRECISION,
  status TEXT NOT NULL DEFAULT 'unknown',
  last_checked_at BIGINT NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS camera_tenant_idx ON camera (tenant_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS camera_tenant_location_idx ON camera (tenant_id, site_id, building_id, floor_id);
CREATE UNIQUE INDEX IF NOT EXISTS camera_gb_channel_uidx
  ON camera (tenant_id, gb_device_id, gb_channel_id)
  WHERE access_type = 'gb28181' AND gb_device_id <> '' AND gb_channel_id <> '';

CREATE TABLE IF NOT EXISTS camera_binding (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  camera_id TEXT NOT NULL REFERENCES camera(id) ON DELETE CASCADE,
  target_type TEXT NOT NULL,
  target_id TEXT NOT NULL,
  priority INTEGER NOT NULL DEFAULT 100,
  auto_popup BOOLEAN NOT NULL DEFAULT TRUE,
  created_at BIGINT NOT NULL,
  UNIQUE (tenant_id, camera_id, target_type, target_id)
);

CREATE INDEX IF NOT EXISTS camera_binding_target_idx
  ON camera_binding (tenant_id, target_type, target_id, priority ASC);
CREATE INDEX IF NOT EXISTS camera_binding_camera_idx
  ON camera_binding (tenant_id, camera_id, priority ASC);
