-- Durable PostgreSQL event bus tables for lightweight deployments without Kafka/Redpanda.
CREATE TABLE IF NOT EXISTS event_bus_message (
 id bigserial PRIMARY KEY,
 topic text NOT NULL,
 message_key text NOT NULL DEFAULT '',
 payload bytea NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS event_bus_message_topic_id_idx ON event_bus_message(topic, id);

CREATE TABLE IF NOT EXISTS event_bus_offset (
 consumer_group text NOT NULL,
 topic text NOT NULL,
 committed_id bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (consumer_group, topic)
);
