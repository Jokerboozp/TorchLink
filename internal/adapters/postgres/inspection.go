package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"iot-platform/internal/model"
)

// Metadata and ordered details commit together. Finished jobs cannot be rewritten.
func (r *Repository) saveInspection(ctx context.Context, v model.HealthInspectionJob, create bool) (bool, error) {
	items := v.Report.Items
	v.Report.ReportID, v.Report.TotalItems, v.Report.Items = v.ID, len(items), nil
	b, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	query := `UPDATE health_inspection_job SET status=$3,started_at=$4,updated_at=$5,body=$6,checkpoint=CASE WHEN $3='running' THEN checkpoint END WHERE tenant_id=$1 AND id=$2 AND status='running' AND COALESCE((body->>'attempt')::int,0)=COALESCE(($6::jsonb->>'attempt')::int,0)`
	if create {
		query = `INSERT INTO health_inspection_job(tenant_id,id,status,started_at,updated_at,body) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`
	}
	tag, err := tx.Exec(ctx, query, v.TenantID, v.ID, v.Status, v.StartedAt, v.UpdatedAt, b)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	if len(items) > 0 {
		if !create {
			if _, err = tx.Exec(ctx, `DELETE FROM health_inspection_item WHERE tenant_id=$1 AND job_id=$2`, v.TenantID, v.ID); err != nil {
				return false, err
			}
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"health_inspection_item"}, []string{"tenant_id", "job_id", "position", "body"}, pgx.CopyFromSlice(len(items), func(i int) ([]any, error) {
			body, e := json.Marshal(items[i])
			return []any{v.TenantID, v.ID, i, body}, e
		}))
		if err != nil {
			return false, err
		}
	}
	return true, tx.Commit(ctx)
}
func (r *Repository) CreateHealthInspectionJob(ctx context.Context, v model.HealthInspectionJob) (bool, error) {
	return r.saveInspection(ctx, v, true)
}
func (r *Repository) UpdateRunningHealthInspectionJob(ctx context.Context, v model.HealthInspectionJob) (bool, error) {
	return r.saveInspection(ctx, v, false)
}

func (r *Repository) LatestHealthInspectionSummary(ctx context.Context, tenant, status string) (model.HealthInspectionJob, error) {
	var v model.HealthInspectionJob
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM health_inspection_job WHERE tenant_id=$1 AND ($2='' OR status=$2) ORDER BY started_at DESC,updated_at DESC,id DESC LIMIT 1`, tenant, status).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) HealthInspectionPage(ctx context.Context, tenant, id string, limit, offset int) (model.HealthInspectionJob, error) {
	var v model.HealthInspectionJob
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM health_inspection_job WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, err
	}
	if err = json.Unmarshal(b, &v); err != nil {
		return v, err
	}
	limit = max(1, min(limit, 2000))
	offset = max(0, offset)
	rows, err := r.pool.Query(ctx, `SELECT body FROM health_inspection_item WHERE tenant_id=$1 AND job_id=$2 AND position >= $3 AND position < $3+$4 ORDER BY position`, tenant, id, offset, limit)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	v.Report.Items = []model.DeviceHealthItem{}
	for rows.Next() {
		var item model.DeviceHealthItem
		if err = rows.Scan(&b); err != nil {
			return v, err
		}
		if err = json.Unmarshal(b, &item); err != nil {
			return v, err
		}
		v.Report.Items = append(v.Report.Items, item)
	}
	return v, rows.Err()
}

// Full reads remain available to internal callers; HTTP uses summary/pages.
func (r *Repository) LatestHealthInspectionJob(ctx context.Context, tenant, status string) (model.HealthInspectionJob, error) {
	v, err := r.LatestHealthInspectionSummary(ctx, tenant, status)
	if err != nil {
		return v, err
	}
	for offset := 0; offset < v.Report.TotalItems; offset += 2000 {
		page, e := r.HealthInspectionPage(ctx, tenant, v.ID, 2000, offset)
		if e != nil {
			return v, e
		}
		v.Report.Items = append(v.Report.Items, page.Report.Items...)
	}
	return v, nil
}

func (r *Repository) TransitionHealthInspectionJob(ctx context.Context, v model.HealthInspectionJob, status string, observed int64) (*model.DeviceHealthReport, bool, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, false, err
	}
	var snapshot []byte
	err = r.pool.QueryRow(ctx, `UPDATE health_inspection_job SET status=$3,updated_at=$4,body=$5 WHERE tenant_id=$1 AND id=$2 AND status=$6 AND updated_at=$7 AND ($3<>'running' OR NOT EXISTS(SELECT 1 FROM health_inspection_job other WHERE other.tenant_id=$1 AND other.id<>$2 AND (other.status='running' OR other.started_at > health_inspection_job.started_at))) RETURNING CASE WHEN $3='running' THEN checkpoint END`, v.TenantID, v.ID, v.Status, v.UpdatedAt, body, status, observed).Scan(&snapshot)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "health_inspection_job_one_running" {
		return nil, false, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil || snapshot == nil {
		return nil, err == nil, err
	}
	var report model.DeviceHealthReport
	if err = json.Unmarshal(snapshot, &report); err != nil {
		return nil, false, err
	}
	if len(report.Items) == 0 && report.TotalItems > 0 {
		rows, queryErr := r.pool.Query(ctx, `SELECT body FROM health_inspection_item WHERE tenant_id=$1 AND job_id=$2 ORDER BY position`, v.TenantID, v.ID)
		if queryErr != nil {
			return nil, false, queryErr
		}
		defer rows.Close()
		report.Items = make([]model.DeviceHealthItem, 0, report.TotalItems)
		for rows.Next() {
			var b []byte
			var item model.DeviceHealthItem
			if queryErr = rows.Scan(&b); queryErr != nil {
				return nil, false, queryErr
			}
			if queryErr = json.Unmarshal(b, &item); queryErr != nil {
				return nil, false, queryErr
			}
			report.Items = append(report.Items, item)
		}
		if queryErr = rows.Err(); queryErr != nil {
			return nil, false, queryErr
		}
	}
	return &report, true, nil
}

func (r *Repository) SaveInspectionCheckpoint(ctx context.Context, tenant, id string, attempt int, report model.DeviceHealthReport) (bool, error) {
	if report.TenantID != tenant {
		return false, nil
	}
	items := report.Items
	report.ReportID, report.TotalItems, report.Items = id, len(items), nil
	body, err := json.Marshal(report)
	if err != nil {
		return false, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE health_inspection_job SET checkpoint=$4 WHERE tenant_id=$1 AND id=$2 AND status='running' AND COALESCE((body->>'attempt')::int,0)=$3 AND checkpoint IS NULL`, tenant, id, attempt, body)
	if err != nil || tag.RowsAffected() != 1 {
		return false, err
	}
	if len(items) > 0 {
		if _, err = tx.Exec(ctx, `DELETE FROM health_inspection_item WHERE tenant_id=$1 AND job_id=$2`, tenant, id); err != nil {
			return false, err
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"health_inspection_item"}, []string{"tenant_id", "job_id", "position", "body"}, pgx.CopyFromSlice(len(items), func(i int) ([]any, error) {
			b, e := json.Marshal(items[i])
			return []any{tenant, id, i, b}, e
		}))
		if err != nil {
			return false, err
		}
	}
	return true, tx.Commit(ctx)
}

func (r *Repository) InspectionHistory(ctx context.Context, tenant string, limit, offset int) ([]model.DeviceHealthReport, error) {
	rows, err := r.pool.Query(ctx, `SELECT (body->'report')-'items'-'aiAdvice' FROM health_inspection_job WHERE tenant_id=$1 AND status='succeeded' ORDER BY started_at DESC,updated_at DESC,id DESC LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DeviceHealthReport{}
	for rows.Next() {
		var v model.DeviceHealthReport
		var b []byte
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

func (r *Repository) DeleteHealthInspectionReport(ctx context.Context, tenant, id string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var status string
	if err = tx.QueryRow(ctx, `SELECT status FROM health_inspection_job WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenant, id).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if status == "running" {
		return fmt.Errorf("巡检任务正在执行中，无法删除")
	}
	if _, err = tx.Exec(ctx, `DELETE FROM health_inspection_item WHERE tenant_id=$1 AND job_id=$2`, tenant, id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM health_inspection_job WHERE tenant_id=$1 AND id=$2`, tenant, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// The findings stay immutable. Appending to the action log uses the observed
// number of entries to reject concurrent updates to the same report item.
func (r *Repository) AppendInspectionAction(ctx context.Context, tenant, id string, position int, device string, revision int, action model.InspectionAction) (bool, error) {
	b, err := json.Marshal(action)
	if err != nil {
		return false, err
	}
	tag, err := r.pool.Exec(ctx, `UPDATE health_inspection_item i
 SET body=jsonb_set(body,'{actions}',COALESCE(body->'actions','[]'::jsonb)||jsonb_build_array($6::jsonb))
 WHERE tenant_id=$1 AND job_id=$2 AND position=$3 AND body->>'deviceId'=$4
 AND jsonb_array_length(COALESCE(body->'actions','[]'::jsonb))=$5
 AND EXISTS(SELECT 1 FROM health_inspection_job j WHERE j.tenant_id=i.tenant_id AND j.id=i.job_id AND j.status='succeeded')`, tenant, id, position, device, revision, b)
	return tag.RowsAffected() == 1, err
}
