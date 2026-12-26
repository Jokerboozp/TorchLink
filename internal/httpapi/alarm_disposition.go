package httpapi

import (
	"encoding/csv"
	"errors"
	"fmt"
	"iot-platform/internal/devicescope"
	"net/http"
	"strconv"
	"strings"
	"time"

	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

const (
	alarmStatisticsPath = "/api/v1/alarms/statistics/disposition"
	alarmAIQualityPath  = "/api/v1/alarms/statistics/ai-analysis"
	alarmExportPath     = "/api/v1/alarms/export"
	alarmMonthlyPath    = "/api/v1/alarms/reports/monthly"
	fireCompliancePath  = "/api/v1/reports/fire-compliance"
	// alarmExportFlushRows is how often the export pushes rows to the client.
	alarmExportFlushRows = 500
)

func (s *Server) alarmDispositionRoutes() {
	s.router.POST("/api/v1/alarms/:id/disposition", s.authorize("operator"), s.endpoint(s.verifyAlarm, "id"))
	s.router.GET(alarmStatisticsPath, s.authorize("viewer"), s.endpoint(s.alarmStatistics))
	if s.plugins.Enabled("ai-diagnosis") {
		s.router.GET(alarmAIQualityPath, s.authorize("viewer"), s.endpoint(s.alarmAIQuality))
	}
	s.router.GET(alarmExportPath, s.authorize("viewer"), s.endpoint(s.exportAlarms))
	s.router.GET(alarmMonthlyPath, s.authorize("viewer"), s.endpoint(s.alarmMonthlyReport))
	s.router.GET(fireCompliancePath, s.authorize("viewer"), s.endpoint(s.fireComplianceReport))
}

func normalizeAlarmDisposition(d model.AlarmDisposition) (model.AlarmDisposition, string) {
	d.Result = strings.ToUpper(strings.TrimSpace(d.Result))
	d.Notes = strings.TrimSpace(d.Notes)
	d.RootCauseCategory = model.NormalizeRootCauseCategory(d.RootCauseCategory)
	d.RootCauseDetail = strings.TrimSpace(d.RootCauseDetail)
	switch {
	case !model.ValidDispositionResult(d.Result):
		return d, "请选择核实结论：真实火警、误报、测试、检修或设备故障"
	case len([]rune(d.Notes)) > 2000:
		return d, "处置说明不超过 2000 字"
	case len([]rune(d.RootCauseCategory)) > 64:
		return d, "真实根因分类不超过 64 字"
	case len([]rune(d.RootCauseDetail)) > 1000:
		return d, "真实根因详情不超过 1000 字"
	}
	return d, ""
}

func (s *Server) verifyAlarm(w http.ResponseWriter, r *http.Request) {
	var in struct {
		model.AlarmDisposition
		DispatchID *string `json:"dispatchId"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	disp, msg := normalizeAlarmDisposition(in.AlarmDisposition)
	if msg != "" {
		problem(w, 422, msg)
		return
	}
	a, err := s.engine.VerifyAlarm(r.Context(), claims(r).TenantID, r.PathValue("id"), disp, in.DispatchID, claims(r).Username)
	switch {
	case errors.Is(err, devicescope.ErrDenied):
		scopeDenied(w, r, "无权处置该设备的告警")
	case errors.Is(err, model.ErrNotFound):
		problem(w, 404, "告警不存在")
	case err != nil:
		problem(w, 422, err.Error())
	default:
		write(w, 200, a)
	}
}

// reportFilter selects the alarms that triggered within [start, end); the
// repository applies the request's device scope.
func reportFilter(r *http.Request) ports.AlarmFilter {
	q := r.URL.Query()
	end := time.Now().UnixMilli()
	if v, err := strconv.ParseInt(q.Get("end"), 10, 64); err == nil && v > 0 {
		end = v
	}
	start := end - 30*24*time.Hour.Milliseconds()
	if v, err := strconv.ParseInt(q.Get("start"), 10, 64); err == nil && v > 0 {
		start = v
	}
	return ports.AlarmFilter{TenantID: claims(r).TenantID, Status: q.Get("status"), Level: q.Get("level"), DeviceID: q.Get("deviceId"), Start: start, End: end}
}

// alarmStatistics reports verification results, the false alarm rate, the
// devices with most false alarms, and how long acknowledgement and
// verification took. The store aggregates every matching alarm.
func (s *Server) alarmStatistics(w http.ResponseWriter, r *http.Request) {
	stats, err := s.engine.Repo.AlarmDispositionStats(r.Context(), reportFilter(r))
	if err != nil {
		s.log.ErrorContext(r.Context(), "alarm statistics failed", "error", err)
		s.fail(w, r, err, "读取告警失败")
		return
	}
	write(w, 200, stats)
}

// alarmAIQuality compares the AI risk level each verified alarm had with its
// verification result, within the requester's device scope.
func (s *Server) alarmAIQuality(w http.ResponseWriter, r *http.Request) {
	outcomes, err := s.engine.Repo.AIAnalysisOutcomes(r.Context(), reportFilter(r), strings.TrimSpace(r.URL.Query().Get("promptVersion")))
	if err != nil {
		s.log.ErrorContext(r.Context(), "AI analysis statistics failed", "error", err)
		s.fail(w, r, err, "读取研判统计失败")
		return
	}
	write(w, 200, map[string]any{"stats": model.SummarizeAIAnalysis(outcomes), "outcomes": outcomes})
}

// exportAlarms streams the alarms of the period as UTF-8 CSV with a BOM, so
// spreadsheet software opens the Chinese text correctly. A failure after the
// first row aborts the response, so the client sees an error instead of a
// silently shortened file.
func (s *Server) exportAlarms(w http.ResponseWriter, r *http.Request) {
	filter := reportFilter(r)
	filter.Summary = true
	at := func(ms int64) string {
		if ms <= 0 {
			return ""
		}
		return time.UnixMilli(ms).In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
	}
	var out *csv.Writer
	rows := 0
	start := func() {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="alarms-%s.csv"`, time.Now().Format("20060102-150405")))
		_, _ = w.Write([]byte("\ufeff"))
		out = csv.NewWriter(w)
		_ = out.Write([]string{"告警编号", "设备编号", "设备名称", "告警类型", "等级", "状态", "内容", "部件位置", "首次发生", "最后发生", "触发次数", "确认时间", "恢复时间", "关闭时间", "核实结论", "真实根因分类", "真实根因详情", "核实人", "核实时间", "到场时间", "处置说明"})
	}
	err := s.engine.Repo.EachAlarm(r.Context(), filter, func(a model.Alarm) error {
		if out == nil {
			start()
		}
		result, rcCat, rcDetail, handler, verifiedAt, arrived, notes := "", "", "", "", "", "", ""
		if d := a.Disposition; d != nil {
			result, rcCat, rcDetail, handler, verifiedAt, arrived, notes = model.DispositionName(d.Result), d.RootCauseCategory, d.RootCauseDetail, d.Handler, at(d.VerifiedAt), at(d.ArrivedAt), d.Notes
		}
		status := model.AlarmStatusName(a.Status)
		rows++
		if err := out.Write([]string{a.ID, a.DeviceID, a.DeviceName, a.AlarmType, a.AlarmLevel, status, a.Content, a.ComponentLocation, at(a.FirstTriggeredAt), at(a.LastTriggeredAt), strconv.Itoa(a.TriggerCount), at(a.AckedAt), at(a.RecoveredAt), at(a.ClosedAt), result, rcCat, rcDetail, handler, verifiedAt, arrived, notes}); err != nil {
			return err
		}
		if rows%alarmExportFlushRows == 0 {
			out.Flush()
			return out.Error()
		}
		return nil
	})
	if err != nil {
		s.log.ErrorContext(r.Context(), "alarm export failed", "rows", rows, "error", err)
		if out == nil {
			s.fail(w, r, err, "读取告警失败")
			return
		}
		panic(http.ErrAbortHandler)
	}
	if out == nil {
		start()
	}
	out.Flush()
	s.audit(r, "alarm.export", "alarm", "", map[string]any{"rows": rows})
}

// alarmMonthlyReport renders the PDF report of ?month=YYYY-MM (default: the
// previous month, Beijing time) within the request's device scope.
func (s *Server) alarmMonthlyReport(w http.ResponseWriter, r *http.Request) {
	now := time.Now().In(model.ReportZone)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, model.ReportZone).AddDate(0, -1, 0)
	if v := r.URL.Query().Get("month"); v != "" {
		parsed, err := time.ParseInLocation("2006-01", v, model.ReportZone)
		if err != nil || parsed.After(now) || parsed.Year() < 2000 {
			problem(w, http.StatusUnprocessableEntity, "月份格式为 YYYY-MM，且不能晚于本月")
			return
		}
		month = parsed
	}
	report, err := s.engine.AlarmMonthlyReport(r.Context(), claims(r).TenantID, month)
	if err != nil {
		s.log.ErrorContext(r.Context(), "alarm monthly report failed", "error", err)
		s.fail(w, r, err, "读取告警失败")
		return
	}
	pdf, err := core.RenderAlarmMonthlyPDF(report)
	if err != nil {
		s.fail(w, r, err, "生成月报失败")
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="alarm-report-%s.pdf"`, report.Month))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(pdf)
	s.audit(r, "alarm.monthly-report", "alarm", "", map[string]any{"month": report.Month, "alarms": report.Stats.Total})
}

// fireComplianceReport returns the monthly SLA & fire compliance report in
// JSON (default), CSV (?format=csv), or PDF (?format=pdf).
func (s *Server) fireComplianceReport(w http.ResponseWriter, r *http.Request) {
	now := time.Now().In(model.ReportZone)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, model.ReportZone)
	if v := strings.TrimSpace(r.URL.Query().Get("month")); v != "" {
		parsed, err := time.ParseInLocation("2006-01", v, model.ReportZone)
		if err != nil || parsed.After(now) || parsed.Year() < 2000 {
			problem(w, http.StatusUnprocessableEntity, "月份格式为 YYYY-MM，且不能晚于本月")
			return
		}
		month = parsed
	}
	report, err := s.engine.FireComplianceReport(r.Context(), claims(r).TenantID, month)
	if err != nil {
		s.log.ErrorContext(r.Context(), "fire compliance report failed", "error", err)
		s.fail(w, r, err, "生成消防合规报表失败")
		return
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format"))) {
	case "pdf":
		pdf, err := core.RenderFireCompliancePDF(report)
		if err != nil {
			s.fail(w, r, err, "渲染合规报表 PDF 失败")
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="fire-compliance-%s.pdf"`, report.Month))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(pdf)
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="fire-compliance-%s.csv"`, report.Month))
		_, _ = w.Write([]byte("\ufeff"))
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"指标分类", "指标名称", "数值", "说明"})
		_ = cw.Write([]string{"SLA", "统计月份", report.Month, ""})
		_ = cw.Write([]string{"SLA", "当月告警总数", strconv.FormatInt(report.TotalAlarms, 10), fmt.Sprintf("活动告警 %d", report.ActiveAlarms)})
		_ = cw.Write([]string{"SLA", "3分钟接警达标率", fmt.Sprintf("%.1f%%", report.SLA.Within3MinRate*100), fmt.Sprintf("%d / %d", report.SLA.Within3MinCount, report.TotalAlarms)})
		_ = cw.Write([]string{"SLA", "5分钟接警达标率", fmt.Sprintf("%.1f%%", report.SLA.Within5MinRate*100), fmt.Sprintf("%d / %d", report.SLA.Within5MinCount, report.TotalAlarms)})
		_ = cw.Write([]string{"SLA", "平均确认耗时(ms)", strconv.FormatInt(report.SLA.AvgAckMs, 10), fmt.Sprintf("P90 %d ms", report.SLA.P90AckMs)})
		_ = cw.Write([]string{"核实", "误报率", fmt.Sprintf("%.1f%%", report.Disposition.FalseAlarmRate*100), fmt.Sprintf("已核实 %d 条", report.Disposition.Verified)})
		_ = cw.Write([]string{"隐患", "整改闭环率", fmt.Sprintf("%.1f%%", report.Hazards.ClosureRate*100), fmt.Sprintf("已消除 %d / 总 %d", report.Hazards.Resolved, report.Hazards.Total)})
		for _, u := range report.UnitOnlineRanks {
			_ = cw.Write([]string{"单位在线率", u.UnitName, fmt.Sprintf("%.1f%%", u.OnlineRate*100), fmt.Sprintf("在线 %d/%d，告警 %d", u.OnlineCount, u.TotalDevices, u.AlarmCount)})
		}
		for _, d := range report.TopFalseAlarmDevices {
			_ = cw.Write([]string{"高频误报点位", d.DeviceName, strconv.FormatInt(d.FalseAlarms, 10), fmt.Sprintf("设备 %s，总告警 %d", d.DeviceID, d.Alarms)})
		}
		cw.Flush()
	default:
		write(w, 200, report)
	}
}
