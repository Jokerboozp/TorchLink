package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"strings"
	"time"
)

func (r *Repository) SaveAIAnalysis(ctx context.Context, v model.AIAnalysis) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `INSERT INTO alarm_ai_analysis(tenant_id,alarm_id,knowledge_scope,body) VALUES($1,$2,$3,$4) ON CONFLICT(tenant_id,alarm_id,knowledge_scope) DO UPDATE SET body=excluded.body,created_at=now()`, v.TenantID, v.AlarmID, v.KnowledgeScope, b)
	return err
}
func (r *Repository) GetAIAnalysis(ctx context.Context, tenant, id, knowledgeScope string) (model.AIAnalysis, error) {
	var v model.AIAnalysis
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM alarm_ai_analysis WHERE tenant_id=$1 AND alarm_id=$2 AND knowledge_scope=$3`, tenant, id, knowledgeScope).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
		v.KnowledgeScope = knowledgeScope // 迁移前的记录正文中没有该字段，以列值为准。
	}
	return v, err
}
func (r *Repository) CreateAlarmAnalysisJob(ctx context.Context, v model.AlarmAnalysisJob) (bool, error) {
	b, _ := json.Marshal(v)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Keep only the newest job per alarm and scope; the partial unique index on
	// running jobs turns a concurrent start into a no-op.
	if _, err = tx.Exec(ctx, `DELETE FROM alarm_analysis_job WHERE tenant_id=$1 AND alarm_id=$2 AND knowledge_scope=$3 AND status<>'running'`, v.TenantID, v.AlarmID, v.KnowledgeScope); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO alarm_analysis_job(tenant_id,id,alarm_id,knowledge_scope,status,started_at,updated_at,body) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, v.TenantID, v.ID, v.AlarmID, v.KnowledgeScope, v.Status, v.StartedAt, v.UpdatedAt, b)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, tx.Commit(ctx)
}
func (r *Repository) UpdateRunningAlarmAnalysisJob(ctx context.Context, v model.AlarmAnalysisJob) (bool, error) {
	b, _ := json.Marshal(v)
	tag, err := r.pool.Exec(ctx, `UPDATE alarm_analysis_job SET status=$3,updated_at=$4,body=$5 WHERE tenant_id=$1 AND id=$2 AND status='running'`, v.TenantID, v.ID, v.Status, v.UpdatedAt, b)
	return err == nil && tag.RowsAffected() == 1, err
}
func (r *Repository) LatestAlarmAnalysisJob(ctx context.Context, tenant, alarmID, knowledgeScope string) (model.AlarmAnalysisJob, error) {
	var v model.AlarmAnalysisJob
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM alarm_analysis_job WHERE tenant_id=$1 AND alarm_id=$2 AND knowledge_scope=$3 ORDER BY started_at DESC, updated_at DESC LIMIT 1`, tenant, alarmID, knowledgeScope).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) SaveKnowledgeDoc(ctx context.Context, v model.KnowledgeDoc) error {
	if v.Tags == nil {
		v.Tags = []string{}
	}
	b, _ := json.Marshal(v.Metadata)
	_, err := r.pool.Exec(ctx, `INSERT INTO ai_knowledge_doc(id,tenant_id,workflow_id,product_id,category,tags,object_bucket,object_key,filename,status,metadata) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT(id) DO UPDATE SET workflow_id=excluded.workflow_id,product_id=excluded.product_id,category=excluded.category,tags=excluded.tags,status=excluded.status,metadata=excluded.metadata`, v.ID, v.TenantID, v.WorkflowID, v.ProductID, v.Category, v.Tags, v.ObjectBucket, v.ObjectKey, v.Filename, v.Status, b)
	return err
}
func (r *Repository) ListKnowledgeDocs(ctx context.Context, tenant string) ([]model.KnowledgeDoc, error) {
	return r.queryKnowledgeDocs(ctx, `SELECT id,tenant_id,coalesce(workflow_id,''),coalesce(product_id,''),coalesce(category,''),coalesce(tags,'{}'),object_bucket,object_key,filename,status,metadata,(extract(epoch from created_at)*1000)::bigint FROM ai_knowledge_doc WHERE tenant_id=$1 ORDER BY created_at DESC,id DESC`, tenant)
}

func (r *Repository) GetKnowledgeDoc(ctx context.Context, tenant, id string) (model.KnowledgeDoc, error) {
	docs, err := r.queryKnowledgeDocs(ctx, `SELECT id,tenant_id,coalesce(workflow_id,''),coalesce(product_id,''),coalesce(category,''),coalesce(tags,'{}'),object_bucket,object_key,filename,status,metadata,(extract(epoch from created_at)*1000)::bigint FROM ai_knowledge_doc WHERE tenant_id=$1 AND id=$2`, tenant, id)
	if err != nil {
		return model.KnowledgeDoc{}, err
	}
	if len(docs) == 0 {
		return model.KnowledgeDoc{}, ErrNotFound
	}
	return docs[0], nil
}

// ListAllKnowledgeDocs is used only by the knowledge index rebuild, which
// re-embeds every tenant's documents after the embedding model changes.
func (r *Repository) ListAllKnowledgeDocs(ctx context.Context) ([]model.KnowledgeDoc, error) {
	return r.queryKnowledgeDocs(ctx, `SELECT id,tenant_id,coalesce(workflow_id,''),coalesce(product_id,''),coalesce(category,''),coalesce(tags,'{}'),object_bucket,object_key,filename,status,metadata,(extract(epoch from created_at)*1000)::bigint FROM ai_knowledge_doc ORDER BY created_at,id`)
}

// knowledgeIndexLock is the advisory lock a rebuild holds exclusively and
// document jobs hold shared.
const knowledgeIndexLock = 728194603

// TryKnowledgeReindexLock holds a session advisory lock so only one API
// replica rebuilds the shared knowledge index, and no document job runs.
func (r *Repository) TryKnowledgeReindexLock(ctx context.Context) (func(), bool, error) {
	return r.tryAdvisoryLock(ctx, `SELECT pg_try_advisory_lock($1)`, `SELECT pg_advisory_unlock($1)`)
}

// TryKnowledgeDocumentLock holds the same lock shared, so every replica may
// index documents unless a rebuild is running.
func (r *Repository) TryKnowledgeDocumentLock(ctx context.Context) (func(), bool, error) {
	return r.tryAdvisoryLock(ctx, `SELECT pg_try_advisory_lock_shared($1)`, `SELECT pg_advisory_unlock_shared($1)`)
}

func (r *Repository) tryAdvisoryLock(ctx context.Context, lock, unlock string) (func(), bool, error) {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	var locked bool
	if err = conn.QueryRow(ctx, lock, knowledgeIndexLock).Scan(&locked); err != nil || !locked {
		conn.Release()
		return nil, false, err
	}
	return func() {
		_, _ = conn.Exec(context.Background(), unlock, knowledgeIndexLock)
		conn.Release()
	}, true, nil
}

func (r *Repository) queryKnowledgeDocs(ctx context.Context, query string, args ...any) ([]model.KnowledgeDoc, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.KnowledgeDoc{}
	for rows.Next() {
		var v model.KnowledgeDoc
		var metadata []byte
		if err = rows.Scan(&v.ID, &v.TenantID, &v.WorkflowID, &v.ProductID, &v.Category, &v.Tags, &v.ObjectBucket, &v.ObjectKey, &v.Filename, &v.Status, &metadata, &v.CreatedAt); err != nil {
			return nil, err
		}
		if len(metadata) > 0 {
			if err = json.Unmarshal(metadata, &v.Metadata); err != nil {
				return nil, err
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) ListKnowledgeDocsPage(ctx context.Context, tenant string, limit, offset int) ([]model.KnowledgeDoc, int, error) {
	limit, offset = normalizePage(limit, offset)
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM ai_knowledge_doc WHERE tenant_id=$1`, tenant).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT id,tenant_id,coalesce(workflow_id,''),coalesce(product_id,''),coalesce(category,''),coalesce(tags,'{}'),object_bucket,object_key,filename,status,metadata,(extract(epoch from created_at)*1000)::bigint FROM ai_knowledge_doc WHERE tenant_id=$1 ORDER BY created_at DESC,id DESC LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.KnowledgeDoc, 0, limit)
	for rows.Next() {
		var item model.KnowledgeDoc
		var metadata []byte
		if err = rows.Scan(&item.ID, &item.TenantID, &item.WorkflowID, &item.ProductID, &item.Category, &item.Tags, &item.ObjectBucket, &item.ObjectKey, &item.Filename, &item.Status, &metadata, &item.CreatedAt); err != nil {
			return nil, 0, err
		}
		if len(metadata) > 0 {
			if err = json.Unmarshal(metadata, &item.Metadata); err != nil {
				return nil, 0, err
			}
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

// KnowledgeDocSummary counts in the database so totals do not depend on the
// page being viewed. Chunks count only indexed documents.
func (r *Repository) KnowledgeDocSummary(ctx context.Context, tenant string) (model.KnowledgeSummary, error) {
	var v model.KnowledgeSummary
	err := r.pool.QueryRow(ctx, `SELECT count(*),
  count(*) FILTER (WHERE status='INDEXED'),
  count(*) FILTER (WHERE status='INDEX_FAILED'),
  coalesce(sum(CASE WHEN status='INDEXED' AND jsonb_typeof(metadata->'chunks')='number' THEN (metadata->>'chunks')::numeric END),0)::bigint,
  coalesce(sum(CASE WHEN jsonb_typeof(metadata->'size')='number' THEN (metadata->>'size')::numeric END),0)::bigint
FROM ai_knowledge_doc WHERE tenant_id=$1`, tenant).Scan(&v.Documents, &v.Indexed, &v.Failed, &v.Chunks, &v.Bytes)
	return v, err
}

func (r *Repository) SaveWorkflowKnowledgeBinding(ctx context.Context, v model.WorkflowKnowledgeBinding) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO ai_workflow_knowledge_binding(tenant_id,workflow_id,body) VALUES($1,$2,$3) ON CONFLICT(tenant_id,workflow_id) DO UPDATE SET body=excluded.body,updated_at=now()`, v.TenantID, v.WorkflowID, b)
	return err
}

func (r *Repository) GetWorkflowKnowledgeBinding(ctx context.Context, tenant, workflowID string) (model.WorkflowKnowledgeBinding, error) {
	var v model.WorkflowKnowledgeBinding
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM ai_workflow_knowledge_binding WHERE tenant_id=$1 AND workflow_id=$2`, tenant, workflowID).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}

const replayQuotaLock int64 = 728194605

func replayActive(status string) bool {
	return status == "PENDING" || status == "RUNNING"
}

func (r *Repository) SaveReplay(ctx context.Context, v model.ReplayRequest) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `INSERT INTO replay_task(id,tenant_id,status,body) VALUES($1,$2,$3,$4)`, v.ID, v.TenantID, v.Status, b)
	return err
}
func (r *Repository) UpdateReplay(ctx context.Context, v model.ReplayRequest) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, `UPDATE replay_task SET status=$2,body=$3,updated_at=now() WHERE id=$1`, v.ID, v.Status, b)
	return err
}
func (r *Repository) ReserveReplay(ctx context.Context, req model.ReplayRequest, maxPerTenant, maxTotal int, now, staleBefore int64) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, replayQuotaLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE replay_task
SET status = CASE WHEN COALESCE((body->>'cancelRequested')::boolean, false) THEN 'CANCELLED' ELSE 'INTERRUPTED' END,
    body = jsonb_set(
      jsonb_set(
        body,
        '{status}',
        to_jsonb(CASE WHEN COALESCE((body->>'cancelRequested')::boolean, false) THEN 'CANCELLED'::text ELSE 'INTERRUPTED'::text END),
        true
      ),
      '{completedAt}',
      to_jsonb($2::bigint),
      true
    ),
    updated_at = now()
WHERE status IN ('PENDING', 'RUNNING')
  AND GREATEST(
        COALESCE((body->>'heartbeatAt')::bigint, 0),
        COALESCE((body->>'createdAt')::bigint, (EXTRACT(EPOCH FROM created_at) * 1000)::bigint)
      ) < $1`, staleBefore, now); err != nil {
			return err
		}
		var totalActive, tenantActive int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE tenant_id=$1) FROM replay_task WHERE status IN ('PENDING', 'RUNNING')`, req.TenantID).Scan(&totalActive, &tenantActive); err != nil {
			return err
		}
		if (maxPerTenant > 0 && tenantActive >= maxPerTenant) || (maxTotal > 0 && totalActive >= maxTotal) {
			return model.ErrReplayBusy
		}
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO replay_task(id,tenant_id,status,body) VALUES($1,$2,$3,$4)`, req.ID, req.TenantID, req.Status, b)
		return err
	})
}
func (r *Repository) UpdateReplayProgress(ctx context.Context, req model.ReplayRequest) (bool, error) {
	var cancelRequested bool
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var existingStatus string
		var b []byte
		if err := tx.QueryRow(ctx, `SELECT status, body FROM replay_task WHERE id=$1 FOR UPDATE`, req.ID).Scan(&existingStatus, &b); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var existing model.ReplayRequest
		if err := json.Unmarshal(b, &existing); err != nil {
			return err
		}
		if existingStatus == "INTERRUPTED" || existingStatus == "CANCELLED" || existing.Status == "INTERRUPTED" || existing.Status == "CANCELLED" {
			cancelRequested = true
			return nil
		}
		if existing.CancelRequested {
			req.CancelRequested = true
			if req.CancelRequestedAt == 0 {
				req.CancelRequestedAt = existing.CancelRequestedAt
			}
		}
		cancelRequested = req.CancelRequested
		out, err := json.Marshal(req)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE replay_task SET status=$2,body=$3,updated_at=now() WHERE id=$1`, req.ID, req.Status, out)
		return err
	})
	return cancelRequested, err
}
func (r *Repository) RequestReplayCancel(ctx context.Context, tenant, id string, now, staleBefore int64) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var rowTenant, rowStatus string
		var b []byte
		var createdAt time.Time
		if err := tx.QueryRow(ctx, `SELECT tenant_id, status, body, created_at FROM replay_task WHERE id=$1 FOR UPDATE`, id).Scan(&rowTenant, &rowStatus, &b, &createdAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if rowTenant != tenant {
			return ErrNotFound
		}
		var existing model.ReplayRequest
		if err := json.Unmarshal(b, &existing); err != nil {
			return err
		}
		if existing.TenantID != "" && existing.TenantID != tenant {
			return ErrNotFound
		}
		if !replayActive(rowStatus) {
			return model.ErrReplayNotRunning
		}
		existing.CancelRequested = true
		if existing.CancelRequestedAt == 0 {
			existing.CancelRequestedAt = now
		}
		last := max(existing.HeartbeatAt, existing.CreatedAt)
		if last == 0 {
			last = createdAt.UnixMilli()
		}
		if last < staleBefore {
			existing.Status = "CANCELLED"
			existing.CompletedAt = now
		} else if existing.Status == "" {
			existing.Status = rowStatus
		}
		out, err := json.Marshal(existing)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE replay_task SET status=$2,body=$3,updated_at=now() WHERE id=$1`, id, existing.Status, out)
		return err
	})
}
func (r *Repository) ExpireStaleReplay(ctx context.Context, id string, now, staleBefore int64) error {
	_, err := r.pool.Exec(ctx, `UPDATE replay_task
SET status = CASE WHEN COALESCE((body->>'cancelRequested')::boolean, false) THEN 'CANCELLED' ELSE 'INTERRUPTED' END,
    body = jsonb_set(
      jsonb_set(
        body,
        '{status}',
        to_jsonb(CASE WHEN COALESCE((body->>'cancelRequested')::boolean, false) THEN 'CANCELLED'::text ELSE 'INTERRUPTED'::text END),
        true
      ),
      '{completedAt}',
      to_jsonb($3::bigint),
      true
    ),
    updated_at = now()
WHERE id = $1
  AND status IN ('PENDING', 'RUNNING')
  AND GREATEST(
        COALESCE((body->>'heartbeatAt')::bigint, 0),
        COALESCE((body->>'createdAt')::bigint, (EXTRACT(EPOCH FROM created_at) * 1000)::bigint)
      ) < $2`, id, staleBefore, now)
	return err
}
func (r *Repository) GetReplay(ctx context.Context, id string) (model.ReplayRequest, error) {
	var v model.ReplayRequest
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM replay_task WHERE id=$1`, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListReplays(ctx context.Context, tenant string, limit int) ([]model.ReplayRequest, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM replay_task WHERE tenant_id=$1 ORDER BY created_at DESC, id DESC LIMIT $2`, tenant, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ReplayRequest{}
	for rows.Next() {
		var b []byte
		var v model.ReplayRequest
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) SaveAudit(ctx context.Context, v model.AuditLog) error {
	b, _ := json.Marshal(v.Details)
	_, err := r.pool.Exec(ctx, `INSERT INTO audit_log(id,tenant_id,actor,action,target_type,target_id,details,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, v.ID, v.TenantID, v.Actor, v.Action, v.TargetType, v.TargetID, b, v.CreatedAt)
	return err
}
func (r *Repository) ListAudits(ctx context.Context, f ports.AuditFilter) ([]model.AuditLog, int, error) {
	where := []string{"tenant_id=$1"}
	args := []any{f.TenantID}
	add := func(expr string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(expr, len(args)))
	}
	if f.Actor != "" {
		add("actor=$%d", f.Actor)
	}
	if f.Action != "" {
		add("action=$%d", f.Action)
	}
	if f.TargetType != "" {
		add("target_type=$%d", f.TargetType)
	}
	if f.TargetID != "" {
		add("target_id=$%d", f.TargetID)
	}
	if f.Start > 0 {
		add("created_at>=$%d", f.Start)
	}
	if f.End > 0 {
		add("created_at<=$%d", f.End)
	}
	cond := strings.Join(where, " AND ")
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := max(f.Offset, 0)
	args = append(args, limit, offset)
	rows, err := r.pool.Query(ctx, fmt.Sprintf(`SELECT id,tenant_id,actor,action,target_type,target_id,details,created_at FROM audit_log WHERE %s ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`, cond, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []model.AuditLog{}
	for rows.Next() {
		var (
			v   model.AuditLog
			raw []byte
		)
		if err = rows.Scan(&v.ID, &v.TenantID, &v.Actor, &v.Action, &v.TargetType, &v.TargetID, &raw, &v.CreatedAt); err != nil {
			return nil, 0, err
		}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &v.Details)
		}
		out = append(out, v)
	}
	return out, total, rows.Err()
}
func (r *Repository) SaveAIToolCall(ctx context.Context, v model.AIToolCallLog) error {
	in, _ := json.Marshal(v.Input)
	out, _ := json.Marshal(v.Output)
	if v.Error != "" {
		out, _ = json.Marshal(map[string]any{"error": v.Error, "output": v.Output})
	}
	_, err := r.pool.Exec(ctx, `INSERT INTO ai_tool_call_log(tenant_id,actor,tool,trace_id,input,output,success,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,to_timestamp($8::double precision/1000))`, v.TenantID, v.Actor, v.Tool, v.ID, in, out, v.Success, v.CreatedAt)
	return err
}
func (r *Repository) LoadAIProviderConfig(ctx context.Context) (ports.AIPluginConfig, bool, error) {
	var provider, modelName string
	var raw []byte
	err := r.pool.QueryRow(ctx, `SELECT provider,model,config FROM ai_model_config WHERE id='__active__' AND enabled=true`).Scan(&provider, &modelName, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.AIPluginConfig{}, false, nil
	}
	if err != nil {
		return ports.AIPluginConfig{}, false, err
	}
	var values struct {
		BaseURL        string `json:"baseUrl"`
		APIKey         string `json:"apiKey"`
		MaxTokens      int    `json:"maxTokens"`
		SupportsVision bool   `json:"supportsVision"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &values); err != nil {
			return ports.AIPluginConfig{}, false, err
		}
	}
	apiKey, err := r.decryptAISecret(values.APIKey)
	if err != nil {
		return ports.AIPluginConfig{}, false, err
	}
	return ports.AIPluginConfig{Provider: provider, BaseURL: values.BaseURL, Model: modelName, APIKey: apiKey, MaxTokens: values.MaxTokens, SupportsVision: values.SupportsVision}, true, nil
}
func (r *Repository) SaveAIProviderConfig(ctx context.Context, v ports.AIPluginConfig) error {
	storedKey, err := r.encryptAISecret(v.APIKey)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(map[string]any{"baseUrl": v.BaseURL, "apiKey": storedKey, "maxTokens": v.MaxTokens, "supportsVision": v.SupportsVision})
	_, err = r.pool.Exec(ctx, `
		INSERT INTO ai_model_config(id,tenant_id,provider,model,config,enabled,updated_at)
		VALUES('__active__','__global__',$1,$2,$3,true,now())
		ON CONFLICT(id) DO UPDATE SET tenant_id=EXCLUDED.tenant_id,provider=EXCLUDED.provider,model=EXCLUDED.model,config=EXCLUDED.config,enabled=true,updated_at=now()
	`, v.Provider, v.Model, raw)
	return err
}

func (r *Repository) ListAIWorkflowManifests(ctx context.Context) ([]ports.StoredAIWorkflowManifest, error) {
	rows, err := r.pool.Query(ctx, `SELECT id,manifest,deleted FROM ai_workflow_manifest ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.StoredAIWorkflowManifest
	for rows.Next() {
		var v ports.StoredAIWorkflowManifest
		var raw []byte
		if err = rows.Scan(&v.ID, &raw, &v.Deleted); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &v.Manifest); err != nil {
			return nil, fmt.Errorf("stored Agent manifest %s is invalid: %w", v.ID, err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) SaveAIWorkflowManifest(ctx context.Context, v ports.StoredAIWorkflowManifest) error {
	raw, err := json.Marshal(v.Manifest)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO ai_workflow_manifest(id,manifest,deleted,updated_at) VALUES($1,$2,$3,now())
		ON CONFLICT(id) DO UPDATE SET manifest=EXCLUDED.manifest,deleted=EXCLUDED.deleted,updated_at=now()`, v.ID, raw, v.Deleted)
	return err
}

// Pool exposes the existing primary pool to platform adapters; callers do not own it.
func (r *Repository) Pool() *pgxpool.Pool { return r.pool }

func (r *Repository) Health(ctx context.Context) error { return r.pool.Ping(ctx) }
func (r *Repository) Close() error {
	if r.marks != nil {
		r.marks.close()
	}
	r.pool.Close()
	return nil
}

var _ = fmt.Sprintf
var _ = strings.Builder{}

func (r *Repository) MarkRawParseResult(ctx context.Context, tenant, id string, receivedAt, at int64, message string) error {
	message = model.SanitizePGText(message)
	if r.marks != nil {
		r.marks.addParsed(tenant, id, receivedAt, at, message)
		return nil
	}
	q, args := withReceivedAt(`UPDATE raw_archive_index SET parse_attempted_at=$3,parse_error=$4 WHERE tenant_id=$1 AND message_id=$2`, []any{tenant, id, at, message}, receivedAt)
	_, err := r.pool.Exec(ctx, q, args...)
	return err
}

// withReceivedAt adds the partition key when it is known, so the statement
// touches one monthly partition of raw_archive_index instead of all.
func withReceivedAt(q string, args []any, receivedAt int64) (string, []any) {
	if receivedAt <= 0 {
		return q, args
	}
	args = append(args, receivedAt)
	return q + fmt.Sprintf(" AND received_at=$%d", len(args)), args
}

func (r *Repository) UpdateDeviceAccessStatus(ctx context.Context, expected model.DeviceAccessProfile, status, message string, at int64) (bool, error) {
	snapshot, err := json.Marshal(expected)
	if err != nil {
		return false, err
	}
	patch := map[string]any{"runtimeStatus": status, "lastError": message}
	if status == "ONLINE" || (status == "LISTENING" && at > 0) {
		patch["lastSuccessAt"] = at
	} else if status == "ERROR" {
		patch["lastErrorAt"] = at
	}
	change, err := json.Marshal(patch)
	if err != nil {
		return false, err
	}
	result, err := r.pool.Exec(ctx, `UPDATE device_access_profile SET body=body || $4::jsonb WHERE tenant_id=$1 AND id=$2 AND (body - ARRAY['runtimeStatus','lastError','lastSuccessAt','lastErrorAt']) = ($3::jsonb - ARRAY['runtimeStatus','lastError','lastSuccessAt','lastErrorAt'])`, expected.TenantID, expected.ID, snapshot, change)
	return result.RowsAffected() == 1, err
}

// HasOpenAlarm reads the trigger-maintained counter (migration 0012).
func (r *Repository) HasOpenAlarm(ctx context.Context, tenant, device string) (bool, error) {
	var exists bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_open_alarm WHERE tenant_id=$1 AND device_id=$2 AND open_count>0)`, tenant, device).Scan(&exists)
	return exists, err
}

func (r *Repository) LoadDeviceStateWithAlarms(ctx context.Context, tenant, device string) (model.DeviceState, bool, error) {
	var v model.DeviceState
	var body []byte
	var version *int64
	var open bool
	err := r.pool.QueryRow(ctx, `SELECT s.body, s.version, EXISTS(SELECT 1 FROM device_open_alarm WHERE tenant_id=$1 AND device_id=$2 AND open_count>0)
FROM (SELECT 1) one LEFT JOIN device_state s ON s.tenant_id=$1 AND s.device_id=$2`, tenant, device).Scan(&body, &version, &open)
	if err != nil {
		return v, false, err
	}
	if version == nil {
		return v, open, ErrNotFound
	}
	if err = json.Unmarshal(body, &v); err != nil {
		return v, open, err
	}
	v.Version = *version
	return v, open, nil
}

// CompleteStandardMessage writes the state and the processed mark in one
// transaction: it commits only when both succeed, so a version conflict leaves
// the message pending for retry and a stale claim rolls back the state write.
func (r *Repository) CompleteStandardMessage(ctx context.Context, state *model.DeviceState, tenant, messageID string, token int64) (bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	mark := `UPDATE standard_message SET processed_at=GREATEST(` + nowMS + `,1),claim_expires_at=0 WHERE tenant_id=$1 AND message_id=$2 AND claim_token=$3 AND processed_at=0`
	var written, marked int64
	if state == nil {
		err = tx.QueryRow(ctx, `WITH m AS (`+mark+` RETURNING 1) SELECT 1, (SELECT count(*) FROM m)`, tenant, messageID, token).Scan(&written, &marked)
	} else {
		v := *state
		b, _ := json.Marshal(v)
		write := `UPDATE device_state SET product_id=$6,business_status=$7,last_seen_at=$8,body=$9,offline_check_at=$10,updated_at=now(),version=version+1 WHERE tenant_id=$4 AND device_id=$5 AND version=$11 RETURNING 1`
		if v.Version == 0 {
			write = `INSERT INTO device_state(tenant_id,device_id,product_id,business_status,last_seen_at,body,version,offline_check_at) VALUES($4,$5,$6,$7,$8,$9,1,$10) ON CONFLICT(tenant_id,device_id) DO NOTHING RETURNING 1`
		}
		args := []any{tenant, messageID, token, v.TenantID, v.DeviceID, v.ProductID, v.BusinessStatus, v.LastSeenAt, b, v.OfflineCheckAt()}
		if v.Version != 0 {
			args = append(args, v.Version)
		}
		err = tx.QueryRow(ctx, `WITH s AS (`+write+`), m AS (`+mark+` AND EXISTS (SELECT 1 FROM s) RETURNING 1)
SELECT (SELECT count(*) FROM s), (SELECT count(*) FROM m)`, args...).Scan(&written, &marked)
	}
	if err != nil || written == 0 {
		return false, err
	}
	if marked == 0 {
		var current int64
		if err = tx.QueryRow(ctx, `SELECT claim_token FROM standard_message WHERE tenant_id=$1 AND message_id=$2`, tenant, messageID).Scan(&current); errors.Is(err, pgx.ErrNoRows) {
			return false, ErrNotFound
		} else if err != nil {
			return false, err
		}
		return false, model.ErrStaleClaim
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
