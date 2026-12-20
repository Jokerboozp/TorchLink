package httpapi

import (
	"context"
	"errors"
	"iot-platform/internal/logkey"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

const (
	aiAnalysisEstimateDefault = 45 * time.Second
	// The running job stores progress at this interval; without a refresh for
	// aiAnalysisStaleAfter its process has stopped.
	aiAnalysisHeartbeat  = 2 * time.Second
	aiAnalysisStaleAfter = 30 * time.Second
)

// 手动研判任务的进度与结果保存在仓储中：服务重启后仍可读取，多个 API 副本看到同一任务；
// 执行仍在发起任务的进程内进行，心跳停止的任务标记为中断。

// startAIAnalysisJob starts or returns the running job of the alarm. The
// knowledge scope is decided from the caller's role before the job leaves the
// request; each scope runs and is polled as a separate job.
func (s *Server) startAIAnalysisJob(ctx context.Context, tenantID, alarmID, actor, knowledgeScope string, identity ports.AIRunIdentity) (model.AlarmAnalysisJob, error) {
	if existing, found, err := s.loadAIAnalysisJob(ctx, tenantID, alarmID, knowledgeScope); err != nil || found && existing.Status == "running" {
		return existing, err
	}
	now := time.Now().UnixMilli()
	job := model.AlarmAnalysisJob{
		CapacityRunID:        ports.CapacityRunID(ctx),
		ID:                   "ai_job_" + randomHex(10),
		TenantID:             tenantID,
		AlarmID:              alarmID,
		KnowledgeScope:       knowledgeScope,
		Actor:                actor,
		Status:               "running",
		Stage:                "preparing",
		Message:              "正在准备告警上下文",
		Progress:             8,
		EstimatedRemainingMs: s.analysisRuns.get(),
		StartedAt:            now,
		UpdatedAt:            now,
	}
	created, err := s.engine.Repo.CreateAlarmAnalysisJob(ctx, job)
	if err != nil {
		return job, err
	}
	if !created {
		// Another request or replica started the same analysis first.
		existing, found, loadErr := s.loadAIAnalysisJob(ctx, tenantID, alarmID, knowledgeScope)
		if loadErr == nil && !found {
			loadErr = errors.New("AI 研判任务创建冲突，请稍后重试")
		}
		return existing, loadErr
	}
	go s.runAIAnalysisJob(job, identity)
	return job, nil
}

// loadAIAnalysisJob returns the newest job of the alarm and scope. A running
// job whose heartbeat stopped is marked interrupted instead of staying running.
func (s *Server) loadAIAnalysisJob(ctx context.Context, tenantID, alarmID, knowledgeScope string) (model.AlarmAnalysisJob, bool, error) {
	return loadProgressJob(
		func() (model.AlarmAnalysisJob, error) {
			return s.engine.Repo.LatestAlarmAnalysisJob(ctx, tenantID, alarmID, knowledgeScope)
		},
		func(job model.AlarmAnalysisJob) bool {
			return job.Status == "running" && time.Since(time.UnixMilli(job.UpdatedAt)) > aiAnalysisStaleAfter
		},
		func(job model.AlarmAnalysisJob, now int64) error {
			job.Status, job.Stage, job.Progress, job.EstimatedRemainingMs = "failed", "failed", 100, 0
			job.Message, job.Error = "AI 研判已中断", "执行任务的服务已重启或失联，请重新发起研判"
			job.UpdatedAt, job.FinishedAt = now, now
			_, err := s.engine.Repo.UpdateRunningAlarmAnalysisJob(ctx, job)
			return err
		},
	)
}

func (s *Server) runAIAnalysisJob(job model.AlarmAnalysisJob, identity ports.AIRunIdentity) {
	runTrackedAIJob(
		s,
		job.StartedAt,
		job.CapacityRunID,
		identity,
		aiAnalysisHeartbeat,
		s.analysisRuns,
		"正在准备告警上下文",
		"正在调用 AI 模型",
		func(ctx context.Context) (model.AIAnalysis, error) {
			return s.ai.AnalyzeAlarm(ctx, job.TenantID, job.AlarmID, job.KnowledgeScope != model.AIAnalysisScopeNone)
		},
		func(stage, message string, progress int, remainingMs, updatedAt int64) bool {
			job.Stage, job.Message, job.Progress, job.EstimatedRemainingMs, job.UpdatedAt = stage, message, progress, remainingMs, updatedAt
			return s.storeRunningAIAnalysisJob(job)
		},
		func(analysis model.AIAnalysis, err error) {
			s.finishAIAnalysisJob(job, analysis, err)
		},
	)
}

// storeRunningAIAnalysisJob saves a progress heartbeat. A transient store error
// keeps the job running; it is only abandoned once marked interrupted.
func (s *Server) storeRunningAIAnalysisJob(job model.AlarmAnalysisJob) bool {
	return storeProgressHeartbeat(s.log, "save alarm analysis progress failed", job.TenantID, job.ID, "alarm", job.AlarmID, func(ctx context.Context) (bool, error) {
		return s.engine.Repo.UpdateRunningAlarmAnalysisJob(ctx, job)
	})
}

func loadProgressJob[J any](
	load func() (J, error),
	isStale func(J) bool,
	markInterrupted func(J, int64) error,
) (J, bool, error) {
	job, err := load()
	if errors.Is(err, model.ErrNotFound) {
		return job, false, nil
	}
	if err != nil {
		return job, false, err
	}
	if isStale(job) {
		if err = markInterrupted(job, time.Now().UnixMilli()); err != nil {
			return job, true, err
		}
		// A concurrent writer may have finished the job first; read the stored state.
		if job, err = load(); err != nil {
			return job, true, err
		}
	}
	return job, true, nil
}

func storeProgressHeartbeat(log *slog.Logger, label, tenantID, jobID, extraKey, extraVal string, update func(context.Context) (bool, error)) bool {
	ctx, cancel := context.WithTimeout(context.Background(), healthInspectionStoreTimeout)
	defer cancel()
	updated, err := update(ctx)
	if err != nil {
		if log != nil {
			attrs := []any{logkey.Tenant, tenantID}
			if extraKey != "" {
				attrs = append(attrs, extraKey, extraVal)
			}
			attrs = append(attrs, "job", jobID, "error", err)
			log.Warn(label, attrs...)
		}
		return true
	}
	return updated
}

func runTrackedAIJob[R any](
	s *Server,
	startedAt int64,
	capacityRunID string,
	identity ports.AIRunIdentity,
	heartbeat time.Duration,
	estimate *runEstimate,
	prepMsg string,
	callMsg string,
	work func(context.Context) (R, error),
	onTick func(stage, message string, progress int, remainingMs, updatedAt int64) bool,
	onFinish func(R, error),
) {
	started := time.UnixMilli(startedAt)
	// A business run may first wait for a free Harness slot; the job must
	// outlive that wait plus the run itself.
	ctx, cancel := context.WithTimeout(ports.WithAIRunIdentity(context.Background(), identity), s.ai.BusinessRunBudget()+30*time.Second)
	defer cancel()
	ctx = ports.WithCapacityRunID(ctx, capacityRunID)
	type workResult struct {
		value R
		err   error
	}
	resultCh := make(chan workResult, 1)
	go func() {
		value, err := work(ctx)
		resultCh <- workResult{value: value, err: err}
	}()
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	for {
		select {
		case result := <-resultCh:
			estimate.observe(time.Since(started).Milliseconds())
			onFinish(result.value, result.err)
			return
		case now := <-ticker.C:
			elapsed := now.Sub(started).Milliseconds()
			est := estimate.get()
			progress := min(88, 12+int(float64(elapsed)/float64(est)*76))
			stage, msg := "preparing", prepMsg
			if elapsed >= 1500 {
				stage, msg = "calling_model", callMsg
			}
			if !onTick(stage, msg, progress, maxInt64(0, est-elapsed), now.UnixMilli()) {
				// The stored job was marked interrupted; stop reporting on it.
				return
			}
		}
	}
}

func (s *Server) finishAIAnalysisJob(job model.AlarmAnalysisJob, analysis model.AIAnalysis, err error) {
	finished := time.Now().UnixMilli()
	job.UpdatedAt, job.FinishedAt, job.EstimatedRemainingMs, job.Progress = finished, finished, 0, 100
	job.Analysis = analysis
	if err != nil || analysis.Status == "failed" {
		job.Status, job.Stage, job.Message = "failed", "failed", "AI 研判失败"
		job.Error = analysis.Error
		if err != nil {
			job.Error = ports.PublicAIError(err)
		}
	} else {
		job.Status, job.Stage, job.Message = "succeeded", "completed", "AI 研判已完成"
	}
	s.storeRunningAIAnalysisJob(job)
	if job.Status == "succeeded" {
		s.engine.RecordAudit(context.Background(), model.AuditLog{
			TenantID:   job.TenantID,
			Actor:      job.Actor,
			Action:     "ai.alarm-analysis.run",
			TargetType: "alarm",
			TargetID:   job.AlarmID,
			Details:    map[string]any{"manual": true, "jobId": job.ID, "knowledgeScope": job.KnowledgeScope},
			CreatedAt:  job.FinishedAt,
		})
	}
}

func (s *Server) aiAlarmAnalysisProgress(w http.ResponseWriter, r *http.Request) {
	// 只能查看与本人角色相同知识范围的任务。
	job, found, err := s.loadAIAnalysisJob(r.Context(), claims(r).TenantID, r.PathValue("alarmId"), alarmAnalysisRunScope(r.Context()))
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "读取 AI 研判任务失败")
		return
	}
	requestedJobID := strings.TrimSpace(r.PathValue("jobId"))
	if !found || requestedJobID != "" && job.ID != requestedJobID {
		problem(w, http.StatusNotFound, "AI 研判任务不存在或已过期")
		return
	}
	write(w, http.StatusOK, aiAnalysisJobView(job))
}

func aiAnalysisJobView(job model.AlarmAnalysisJob) map[string]any {
	view := map[string]any{
		"jobId":                job.ID,
		"alarmId":              job.AlarmID,
		"status":               job.Status,
		"stage":                job.Stage,
		"message":              job.Message,
		"progress":             job.Progress,
		"estimatedRemainingMs": job.EstimatedRemainingMs,
		"startedAt":            job.StartedAt,
		"updatedAt":            job.UpdatedAt,
		"finishedAt":           job.FinishedAt,
	}
	if job.Status == "succeeded" || job.Analysis.Status == "failed" {
		view["analysis"] = job.Analysis
	}
	if job.Error != "" {
		view["error"] = job.Error
	}
	return view
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}
