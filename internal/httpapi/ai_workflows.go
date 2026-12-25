package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/model"
)

// inspectionReports limits concurrent inspection report requests and caches
// rendered PDF reports.
type inspectionReports struct {
	pdfs     *inspectionPDFCache
	requests chan struct{}
}

func (s *Server) runAIAlarmAnalysis(w http.ResponseWriter, r *http.Request) {
	job, err := s.startAIAnalysisJob(r.Context(), claims(r).TenantID, r.PathValue("alarmId"), claims(r).Username, alarmAnalysisRunScope(r.Context()), aiRunIdentity(r.Context(), claims(r))) /* 按发起人角色决定是否引用知识库。 */
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if !devicescope.CanViewEvidence(r.Context(), job.DeviceAudience) {
		problem(w, 409, "已有其他范围的研判正在运行，请稍后重试")
		return
	}
	write(w, http.StatusAccepted, aiAnalysisJobView(job))
}

func (s *Server) healthInspection(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := responseContext(w, r, s.ai.BusinessRunBudget()+30*time.Second)
	defer cancel()
	scope, ok := s.inspectionScope(w, r)
	if !ok {
		return
	}
	report, err := s.ai.InspectDeviceHealthFromCheckpoint(aiRunContext(ctx, claims(r)), claims(r).TenantID, scope, nil, nil)
	if err != nil {
		s.aiProblem(w, r, err)
		return
	}
	job, err := s.rememberHealthInspection(ctx, claims(r).TenantID, claims(r).Username, report)
	if err != nil {
		problem(w, 503, "保存巡检报告失败")
		return
	}
	job.Report.Items = job.Report.Items[:min(100, len(job.Report.Items))]
	write(w, http.StatusOK, job.Report)
}

// A PDF download never starts a new inspection or loads all device rows.
func (s *Server) healthInspectionPDF(w http.ResponseWriter, r *http.Request) {
	extendWriteDeadline(w, r, s.ai.BusinessRunBudget()+30*time.Second)
	select {
	case s.inspection.requests <- struct{}{}:
	default:
		w.Header().Set("Retry-After", "3")
		problem(w, 429, "巡检报告下载繁忙，请稍后重试")
		return
	}
	defer func() { <-s.inspection.requests }()
	ctx := r.Context()
	tenant := claims(r).TenantID
	var job model.HealthInspectionJob
	var err error
	if id := r.URL.Query().Get("jobId"); id != "" {
		job, err = s.engine.Repo.HealthInspectionPage(ctx, tenant, id, 1, 0)
	} else {
		job, err = s.engine.Repo.LatestHealthInspectionSummary(ctx, tenant, "succeeded")
	}
	if errors.Is(err, model.ErrNotFound) {
		problem(w, 409, "请先完成一次智能巡检再下载报告")
		return
	}
	if err != nil {
		problem(w, 503, "读取巡检报告失败")
		return
	}
	if job.Status != "succeeded" {
		problem(w, 409, "智能巡检尚未完成")
		return
	}
	data, err := s.inspection.pdfs.load(ctx, tenant, job.ID, func(loadCtx context.Context) (model.DeviceHealthReport, error) {
		page, e := s.engine.Repo.HealthInspectionPage(loadCtx, tenant, job.ID, core.InspectionPDFMaxDevices, 0)
		if e == nil && page.Report.TotalItems > len(page.Report.Items) {
			page.Report.Warnings = append(page.Report.Warnings, fmt.Sprintf("PDF 仅展示前 %d 台设备明细，完整 %d 台设备请在巡检页面分页查看。", len(page.Report.Items), page.Report.TotalItems))
		}
		return page.Report, e
	})
	if errors.Is(err, errPDFBusy) {
		w.Header().Set("Retry-After", "3")
		problem(w, 429, "巡检报告生成繁忙，请稍后重试")
		return
	}
	if err != nil {
		s.fail(w, r, err, "生成巡检报告失败")
		return
	}
	filename := fmt.Sprintf("health-inspection-%d.pdf", job.Report.GeneratedAt)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, filename, url.QueryEscape("智能巡检结果.pdf")))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	s.audit(r, "ai.health-inspection.download", "device-health", job.ID, map[string]any{"format": "pdf", "bytes": len(data)})
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

func (s *Server) rememberHealthInspection(ctx context.Context, tenantID, actor string, report model.DeviceHealthReport) (model.HealthInspectionJob, error) {
	now := time.Now().UnixMilli()
	if report.TriggerSource == "" {
		if actor == "scheduled-inspection" {
			report.TriggerSource = "scheduled"
		} else {
			report.TriggerSource = "manual"
		}
	}
	job := model.HealthInspectionJob{ID: "inspection_job_" + randomHex(10), TenantID: tenantID, Actor: actor, Status: "succeeded", Stage: "completed", Message: "智能巡检已完成", Progress: 100, StartedAt: now, UpdatedAt: now, FinishedAt: now, Report: report}
	job.Report.ReportID, job.Report.TotalItems = job.ID, len(report.Items)
	job.Scope = report.Scope
	created, err := s.engine.Repo.CreateHealthInspectionJob(ctx, job)
	if err == nil && !created {
		err = errInspectionChanged
	}
	return job, err
}

func (s *Server) healthInspectionPage(w http.ResponseWriter, r *http.Request) {
	limit, offset := 100, 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 100 {
			problem(w, http.StatusUnprocessableEntity, "limit 必须为 1 到 100")
			return
		}
		limit = n
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 0 {
			problem(w, http.StatusUnprocessableEntity, "offset 必须是非负整数")
			return
		}
		offset = n
	}
	job, err := s.engine.Repo.HealthInspectionPage(r.Context(), claims(r).TenantID, r.PathValue("jobId"), limit, offset)
	if errors.Is(err, model.ErrNotFound) {
		problem(w, 404, "巡检报告不存在")
		return
	}
	if err != nil {
		problem(w, 503, "读取巡检报告失败")
		return
	}
	if job.Status != "succeeded" {
		problem(w, 409, "巡检尚未完成")
		return
	}
	write(w, 200, job.Report)
}

func assistantPayloadText(raw json.RawMessage, format string) (string, error) {
	if len(raw) == 0 {
		return "", errors.New("sample payload is required")
	}
	if strings.EqualFold(format, "hex") {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", errors.New("hex sample payload must be a JSON string")
		}
		return value, nil
	}
	if !json.Valid(raw) {
		return "", errors.New("JSON sample payload is invalid")
	}
	return string(raw), nil
}

func (s *Server) inspectionHistory(w http.ResponseWriter, r *http.Request) {
	page := parseListPagination(r)
	items, err := s.engine.Repo.InspectionHistory(r.Context(), claims(r).TenantID, page.PageSize+1, page.Offset)
	if err != nil {
		s.fail(w, r, err, "读取巡检历史失败")
		return
	}
	write(w, 200, map[string]any{"items": items[:min(page.PageSize, len(items))], "hasMore": len(items) > page.PageSize})
}

func (s *Server) deleteInspectionReport(w http.ResponseWriter, r *http.Request) {
	tenant, id := claims(r).TenantID, strings.TrimSpace(r.PathValue("jobId"))
	if id == "" {
		problem(w, 422, "巡检记录编号不能为空")
		return
	}
	err := s.engine.Repo.DeleteHealthInspectionReport(r.Context(), tenant, id)
	switch {
	case errors.Is(err, devicescope.ErrDenied):
		scopeDenied(w, r, "无权删除巡检记录")
	case errors.Is(err, model.ErrNotFound):
		problem(w, 404, "巡检记录不存在")
	case err != nil:
		problem(w, 422, err.Error())
	default:
		s.audit(r, "health-inspection.delete", "health-inspection", id, nil)
		write(w, 200, map[string]any{"deleted": true, "jobId": id})
	}
}

func (s *Server) inspectionAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Position int    `json:"position"`
		DeviceID string `json:"deviceId"`
		Revision int    `json:"revision"`
		Status   string `json:"status"`
		Note     string `json:"note"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	in.Note = strings.TrimSpace(in.Note)
	if in.Position < 0 || in.Position > 1<<30 || in.DeviceID == "" || in.Note == "" || len([]rune(in.Note)) > 500 {
		problem(w, 422, "请指定巡检设备并填写 1 到 500 字的处理记录")
		return
	}
	tenant, id := claims(r).TenantID, r.PathValue("jobId")
	job, err := s.engine.Repo.HealthInspectionPage(r.Context(), tenant, id, 1, in.Position)
	if errors.Is(err, model.ErrNotFound) {
		problem(w, 404, "巡检报告不存在")
		return
	}
	if err != nil {
		s.fail(w, r, err, "读取巡检设备失败")
		return
	}
	if job.Status != "succeeded" || len(job.Report.Items) != 1 || job.Report.Items[0].DeviceID != in.DeviceID {
		problem(w, 404, "巡检设备不存在")
		return
	}
	item := job.Report.Items[0]
	if len(item.Actions) != in.Revision {
		problem(w, 409, "整改记录已变化，请刷新后重试")
		return
	}
	status := "pending"
	if in.Revision > 0 {
		status = item.Actions[in.Revision-1].Status
	}
	allowed := status == "pending" && in.Status == "processing" || status == "processing" && in.Status == "rechecked" || status == "rechecked" && (in.Status == "resolved" || in.Status == "processing")
	if item.Severity == "INFO" || !allowed {
		problem(w, 422, "当前状态不支持该整改操作")
		return
	}
	action := model.InspectionAction{Status: in.Status, Note: in.Note, Actor: claims(r).Username, At: time.Now().UnixMilli()}
	ok, err := s.engine.Repo.AppendInspectionAction(r.Context(), tenant, id, in.Position, item.DeviceID, in.Revision, action)
	if err != nil {
		s.fail(w, r, err, "保存整改失败")
		return
	}
	if !ok {
		problem(w, 409, "整改记录已变化，请刷新后重试")
		return
	}
	s.audit(r, "ai.health-inspection.action", "device-health", id, map[string]any{"deviceId": item.DeviceID, "status": action.Status, "revision": in.Revision + 1})
	write(w, 200, action)
}
