-- Performance indexes for alarm first-triggered queries and event bus topic/time scans,
-- plus removal of unused legacy video indexes and deprecated tables.

CREATE INDEX IF NOT EXISTS idx_alarm_record_first_triggered
  ON alarm_record (tenant_id, ((body->>'firstTriggeredAt')::bigint));

CREATE INDEX IF NOT EXISTS idx_event_bus_message_topic_created
  ON event_bus_message (topic, created_at);

DROP INDEX IF EXISTS alarm_record_video_event_id_idx;
DROP INDEX IF EXISTS alarm_record_latest_video_event_id_idx;
DROP INDEX IF EXISTS alarm_record_video_confirmation_id_idx;

DROP TABLE IF EXISTS video_alarm_event, fire_safety_record, duty_personnel_slot, ai_prompt_template;
