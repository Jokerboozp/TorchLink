-- Drop unused keyword_tokens column/index (replaced by pg_bigm full-text search)
-- and orphaned trigger function from removed duty_personnel_slot table.

DROP INDEX IF EXISTS ai_knowledge_chunk_keywords;
ALTER TABLE ai_knowledge_chunk DROP COLUMN IF EXISTS keyword_tokens;
DROP FUNCTION IF EXISTS duty_personnel_slot_sync();
