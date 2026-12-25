package memory

import (
	"context"
	"fmt"
	"iot-platform/internal/model"
	"sort"
)

func (r *Repository) LatestHealthInspectionSummary(ctx context.Context, tenant, status string) (model.HealthInspectionJob, error) {
	v, err := r.LatestHealthInspectionJob(ctx, tenant, status)
	v.Report.ReportID, v.Report.TotalItems, v.Report.Items = v.ID, len(v.Report.Items), nil
	return v, err
}
func (r *Repository) HealthInspectionPage(_ context.Context, tenant, id string, limit, offset int) (model.HealthInspectionJob, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, v := range r.inspectionJobs[tenant] {
		if v.ID != id {
			continue
		}
		v.Report.ReportID, v.Report.TotalItems = v.ID, len(v.Report.Items)
		offset = max(0, min(offset, len(v.Report.Items)))
		limit = max(1, min(limit, 2000))
		v.Report.Items = append([]model.DeviceHealthItem{}, v.Report.Items[offset:min(offset+limit, len(v.Report.Items))]...)
		return v, nil
	}
	return model.HealthInspectionJob{}, ErrNotFound
}

func (r *Repository) TransitionHealthInspectionJob(_ context.Context, v model.HealthInspectionJob, status string, observed int64) (*model.DeviceHealthReport, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v.Status == "running" {
		for _, other := range r.inspectionJobs[v.TenantID] {
			if other.ID != v.ID && (other.Status == "running" || other.StartedAt > v.StartedAt) {
				return nil, false, nil
			}
		}
	}
	for i, old := range r.inspectionJobs[v.TenantID] {
		if old.ID == v.ID && old.Status == status && old.UpdatedAt == observed {
			v.Report = old.Report
			r.inspectionJobs[v.TenantID][i] = v
			if v.Status == "running" && old.Report.GeneratedAt != 0 {
				return &old.Report, true, nil
			}
			return nil, true, nil
		}
	}
	return nil, false, nil
}
func (r *Repository) SaveInspectionCheckpoint(_ context.Context, tenant, id string, attempt int, report model.DeviceHealthReport) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, v := range r.inspectionJobs[tenant] {
		if v.ID == id && v.Status == "running" && v.Attempt == attempt && v.Report.GeneratedAt == 0 && report.TenantID == tenant {
			r.inspectionJobs[tenant][i].Report = report
			return true, nil
		}
	}
	return false, nil
}

func (r *Repository) InspectionHistory(ctx context.Context, tenant string, limit, offset int) ([]model.DeviceHealthReport, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	jobs := []model.HealthInspectionJob{}
	for _, job := range r.inspectionJobs[tenant] {
		if job.Status == "succeeded" {
			jobs = append(jobs, job)
		}
	}
	sort.Slice(jobs, func(i, j int) bool {
		a, b := jobs[i], jobs[j]
		if a.StartedAt != b.StartedAt {
			return a.StartedAt > b.StartedAt
		}
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		return a.ID > b.ID
	})
	out := []model.DeviceHealthReport{}
	for _, job := range jobs[min(offset, len(jobs)):min(offset+limit, len(jobs))] {
		v := job.Report
		v.ReportID, v.TotalItems, v.Items, v.AIAdvice = job.ID, len(v.Items), nil, ""
		out = append(out, v)
	}
	return out, nil
}

func (r *Repository) DeleteHealthInspectionReport(_ context.Context, tenant, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.inspectionJobs[tenant]
	for i, job := range list {
		if job.ID != id {
			continue
		}
		if job.Status == "running" {
			return fmt.Errorf("巡检任务正在执行中，无法删除")
		}
		r.inspectionJobs[tenant] = append(list[:i], list[i+1:]...)
		return nil
	}
	return ErrNotFound
}
func (r *Repository) AppendInspectionAction(ctx context.Context, tenant, id string, position int, device string, revision int, action model.InspectionAction) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, job := range r.inspectionJobs[tenant] {
		if job.ID != id || job.Status != "succeeded" || position < 0 || position >= len(job.Report.Items) {
			continue
		}
		item := &job.Report.Items[position]
		if item.DeviceID != device || len(item.Actions) != revision {
			return false, nil
		}
		item.Actions = append(item.Actions, action)
		return true, nil
	}
	return false, nil
}
