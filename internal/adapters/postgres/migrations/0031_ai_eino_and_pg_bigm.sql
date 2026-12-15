-- Eino embedded AI workflow active run coordination + pg_bigm full-text index.

CREATE TABLE IF NOT EXISTS ai_workflow_active_run (
    run_id text PRIMARY KEY,
    tenant_id text NOT NULL,
    actor text NOT NULL DEFAULT '',
    workflow_id text NOT NULL,
    workflow_name text NOT NULL DEFAULT '',
    model text NOT NULL DEFAULT '',
    instance_id text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'running',
    started_at bigint NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_ai_workflow_active_run_tenant_started
    ON ai_workflow_active_run (tenant_id, started_at);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'pg_bigm') THEN
        CREATE EXTENSION IF NOT EXISTS pg_bigm WITH SCHEMA public;
        EXECUTE 'CREATE INDEX IF NOT EXISTS idx_ai_knowledge_chunk_content_bigm ON ai_knowledge_chunk USING gin (content public.gin_bigm_ops)';
    END IF;
END
$$;
