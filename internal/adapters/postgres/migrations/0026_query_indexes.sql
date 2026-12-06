-- migrate:no-transaction
-- Support ListPendingVideoEvents without scanning all video_alarm_event rows
-- and ListDeviceStatesForDevicesPage / ListUnregisteredDeviceStatesPage
-- ordering without sorting every device_state row of a tenant.
CREATE INDEX CONCURRENTLY IF NOT EXISTS video_alarm_event_pending_media_idx
  ON video_alarm_event (event_time)
  WHERE body->'raw'->>'mediaTransferStatus' IN ('PENDING', 'FAILED')
;
CREATE INDEX CONCURRENTLY IF NOT EXISTS device_state_tenant_last_seen_idx
  ON device_state (tenant_id, last_seen_at DESC, device_id)
;
