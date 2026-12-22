package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"iot-platform/internal/auth"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

const (
	healthInspectionEstimateDefault = 45 * time.Second
	// A running job refreshes updatedAt every tick. Without a refresh for this
	// long its process has stopped, so readers mark the job interrupted.
	healthInspectionStaleAfter   = 30 * time.Second
	healthInspectionStoreTimeout = 5 * time.Second
)

// 任务进度与结果保存在仓储中：服务重启后可继续读取，多个 API 副本看到同一任务；执行仍在发起任务的进程内进行。

var errInspectionChanged = errors.New("巡检任务已变化，请刷新进度")

func (s *Server) runHealthInspection(w http.ResponseWriter, r *http.Request) {
	job, err := s.startHealthInspectionJob(r.Context(), claims(r).TenantID, claims(r).Username, aiRunIdentity(r.Context(), claims(r)), r.URL.Query().Get("resumeJobId"))
	if errors.Is(err, errInspectionChanged) {
		problem(w, 409, err.Error())
		return
	}
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	write(w, http.StatusAccepted, healthInspectionJobView(job))
}

// identity is the caller; the job keeps it for its AI advice run.
func (s *Server) startHealthInspectionJob(ctx context.Context, tenantID, actor string, identity ports.AIRunIdentity, resumeID string) (model.HealthInspectionJob, error) {
	existing, found, err := s.loadHealthInspectionJob(ctx, tenantID)
	if err != nil {
		return existing, err
	}
	if resumeID == "" && found && existing.Status == "interrupted" {
		resumeID = existing.ID
	}
	if resumeID != "" && (!found || existing.ID != resumeID) {
		return existing, errInspectionChanged
	}
	if found && existing.Status == "running" {
		return existing, nil
	}
	if resumeID != "" {
		if existing.Status == "succeeded" {
			return existing, nil
		}
		if existing.Status != "interrupted" {
			return existing, errInspectionChanged
		}
		observed := existing.UpdatedAt
		existing.UpdatedAt = time.Now().UnixMilli()
		existing.Status, existing.Stage, existing.Actor = "running", "resuming", actor
		existing.Message, existing.Error = "正在恢复巡检", ""
		existing.Attempt++
		snapshot, claimed, err := s.engine.Repo.TransitionHealthInspectionJob(ctx, existing, "interrupted", observed)
		if err != nil {
			return existing, err
		}
		if !claimed {
			latest, _, err := s.loadHealthInspectionJob(ctx, tenantID)
			if err == nil && (latest.ID != resumeID || latest.Status != "running" && latest.Status != "succeeded") {
				err = errInspectionChanged
			}
			return latest, err
		}
		go s.runHealthInspectionJob(existing, identity, snapshot)
		return existing, nil
	}
	now := time.Now()
	estimate := s.inspectionRuns.get()
	job := model.HealthInspectionJob{
		ID:                   "inspection_job_" + randomHex(10),
		TenantID:             tenantID,
		Actor:                actor,
		Status:               "running",
		Stage:                "preparing",
		Message:              "正在准备设备健康快照",
		Progress:             0,
		EstimatedRemainingMs: estimate,
		StartedAt:            now.UnixMilli(),
		UpdatedAt:            now.UnixMilli(),
	}
	created, err := s.engine.Repo.CreateHealthInspectionJob(ctx, job)
	if err != nil {
		return job, err
	}
	if !created {
		existing, found, loadErr := s.loadHealthInspectionJob(ctx, tenantID)
		if loadErr == nil && !found {
			loadErr = errors.New("智能巡检任务创建冲突，请稍后重试")
		}
		return existing, loadErr
	}
	go s.runHealthInspectionJob(job, identity, nil)
	return job, nil
}

// loadHealthInspectionJob returns the tenant's newest job. A running job whose
// heartbeat stopped is marked interrupted instead of staying running forever.
func (s *Server) loadHealthInspectionJob(ctx context.Context, tenantID string) (model.HealthInspectionJob, bool, error) {
	return loadProgressJob(
		func() (model.HealthInspectionJob, error) {
			return s.engine.Repo.LatestHealthInspectionSummary(ctx, tenantID, "")
		},
		func(job model.HealthInspectionJob) bool {
			legacy := job.Status == "failed" && job.Stage == "failed" && job.Message == "智能巡检已中断"
			return legacy || job.Status == "running" && time.Since(time.UnixMilli(job.UpdatedAt)) > healthInspectionStaleAfter
		},
		func(job model.HealthInspectionJob, now int64) error {
			observed, previous := job.UpdatedAt, job.Status
			if previous == "failed" {
				job.Progress = 0
				job.FinishedAt = 0
				job.Error = ""
			}
			job.Status, job.Stage, job.EstimatedRemainingMs = "interrupted", "interrupted", 0
			job.Message = "智能巡检已中断，可恢复执行"
			job.UpdatedAt = now
			_, _, err := s.engine.Repo.TransitionHealthInspectionJob(ctx, job, previous, observed)
			return err
		},
	)
}

func (s *Server) runHealthInspectionJob(job model.HealthInspectionJob, identity ports.AIRunIdentity, snapshot *model.DeviceHealthReport) {
	var ready atomic.Bool
	ready.Store(snapshot != nil)
	tenant, id, attempt := job.TenantID, job.ID, job.Attempt
	runTrackedAIJob(
		s,
		job.UpdatedAt,
		identity,
		500*time.Millisecond,
		s.inspectionRuns,
		"正在准备设备健康快照",
		"正在生成 AI 巡检建议",
		func(ctx context.Context) (model.DeviceHealthReport, error) {
			return s.ai.InspectDeviceHealthFromCheckpoint(ctx, tenant, snapshot, func(report model.DeviceHealthReport) error {
				saved, err := s.engine.Repo.SaveInspectionCheckpoint(ctx, tenant, id, attempt, report)
				if err != nil {
					return err
				}
				if !saved {
					return errInspectionChanged
				}
				ready.Store(true)
				return nil
			})
		},
		func(_, _ string, _ int, remainingMs, updatedAt int64) bool {
			job.Stage, job.Message, job.Progress = "preparing", "正在准备设备健康快照", 0
			if ready.Load() {
				job.Stage, job.Message, job.Progress = "calling_model", "设备快照已保存，正在生成巡检建议", 50
			}
			job.EstimatedRemainingMs, job.UpdatedAt = remainingMs, updatedAt
			return s.storeRunningHealthInspectionJob(job)
		},
		func(report model.DeviceHealthReport, err error) {
			s.finishHealthInspectionJob(job, report, err)
		},
	)
}

// storeRunningHealthInspectionJob saves a progress heartbeat. A transient store
// error keeps the job running; it is only abandoned once marked interrupted.
func (s *Server) storeRunningHealthInspectionJob(job model.HealthInspectionJob) bool {
	return storeProgressHeartbeat(s.log, "save health inspection progress failed", job.TenantID, job.ID, "", "", func(ctx context.Context) (bool, error) {
		return s.engine.Repo.UpdateRunningHealthInspectionJob(ctx, job)
	})
}

func (s *Server) finishHealthInspectionJob(job model.HealthInspectionJob, report model.DeviceHealthReport, err error) {
	finished := time.Now().UnixMilli()
	job.UpdatedAt, job.FinishedAt, job.EstimatedRemainingMs, job.Progress = finished, finished, 0, 100
	job.Report = report
	if err != nil {
		job.Status, job.Stage, job.Message = "failed", "failed", "智能巡检失败"
		job.Error = strings.TrimSpace(err.Error())
	} else {
		job.Status, job.Stage, job.Message = "succeeded", "completed", "智能巡检已完成"
	}
	s.storeRunningHealthInspectionJob(job)
}

func (s *Server) healthInspectionProgress(w http.ResponseWriter, r *http.Request) {
	requestedJobID := strings.TrimSpace(r.PathValue("jobId"))
	job, found, err := s.loadHealthInspectionJob(r.Context(), claims(r).TenantID)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	if !found || requestedJobID != "" && job.ID != requestedJobID {
		problem(w, http.StatusNotFound, "智能巡检任务不存在或已过期")
		return
	}
	write(w, http.StatusOK, healthInspectionJobView(job))
}

func healthInspectionJobView(job model.HealthInspectionJob) map[string]any {
	view := map[string]any{
		"jobId":                job.ID,
		"status":               job.Status,
		"stage":                job.Stage,
		"message":              job.Message,
		"progress":             job.Progress,
		"estimatedRemainingMs": job.EstimatedRemainingMs,
		"startedAt":            job.StartedAt,
		"updatedAt":            job.UpdatedAt,
		"finishedAt":           job.FinishedAt,
	}
	if job.Status == "succeeded" {
		view["report"] = job.Report
	}
	if job.Error != "" {
		view["error"] = job.Error
	}
	return view
}

// RunScheduledInspectionOnce runs a periodic full-fleet inspection for the
// default tenant when IOT_INSPECTION_SCHEDULE_INTERVAL is configured.
func (s *Server) RunScheduledInspectionOnce(ctx context.Context) error {
	const tenant = "default"
	identity := ports.AIRunIdentity{
		TenantID: tenant,
		Username: "scheduled-inspection",
		Scopes:   auth.HarnessReadScopes(),
	}
	runCtx := ports.WithAIRunIdentity(ctx, identity)
	report, err := s.ai.InspectDeviceHealth(runCtx, tenant)
	if err != nil {
		return err
	}
	_, err = s.rememberHealthInspection(ctx, tenant, "scheduled-inspection", report)
	return err
}
