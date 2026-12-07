-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS notification_failed_list_idx ON notification_task(tenant_id, id DESC) WHERE status = 'FAILED';
