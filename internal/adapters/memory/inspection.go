package memory

import (
	"context"
	"iot-platform/internal/model"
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
