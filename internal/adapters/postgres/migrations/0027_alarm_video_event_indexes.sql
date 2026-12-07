-- migrate:no-transaction
-- Support O(1)/indexed lookup by video event ID across attached alarm detail
-- slots without scanning every alarm of a tenant.
CREATE INDEX CONCURRENTLY IF NOT EXISTS alarm_record_video_event_id_idx
  ON alarm_record (tenant_id, (body->'details'->'videoEvent'->>'eventId'))
  WHERE body->'details'->'videoEvent'->>'eventId' IS NOT NULL
;
CREATE INDEX CONCURRENTLY IF NOT EXISTS alarm_record_latest_video_event_id_idx
  ON alarm_record (tenant_id, (body->'details'->'latestVideoEvent'->>'eventId'))
  WHERE body->'details'->'latestVideoEvent'->>'eventId' IS NOT NULL
;
CREATE INDEX CONCURRENTLY IF NOT EXISTS alarm_record_video_confirmation_id_idx
  ON alarm_record (tenant_id, (body->'details'->'videoConfirmation'->>'eventId'))
  WHERE body->'details'->'videoConfirmation'->>'eventId' IS NOT NULL
;
