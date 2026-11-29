package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"iot-platform/internal/opscenter"
	"iot-platform/internal/ports"
)

// Ops center HTTP API. Handlers only parse input, check the extra permission
// needed for free-form queries, audit changes and map errors; component
// access and validation live in internal/opscenter and its adapters.

func (s *Server) SetOpsCenter(ops *opscenter.Service) { s.ops = ops }

func (s *Server) opsRoutes() {
	a := s.authorize("admin")
	r := s.router
	e := s.endpoint
	r.GET("/api/v1/ops/status", a, e(s.opsStatus))
	r.GET("/api/v1/ops/overview", a, e(s.opsOverview))
	r.GET("/api/v1/ops/overview/series", a, e(s.opsOverviewSeries))
	r.GET("/api/v1/ops/overview/components/:id", a, e(s.opsOverviewComponent, "id"))
	r.GET("/api/v1/ops/overview/kpis", a, e(s.opsOverviewKPIs))

	r.GET("/api/v1/ops/metrics/catalog", a, e(s.opsMetricCatalog))
	r.GET("/api/v1/ops/metrics/labels", a, e(s.opsMetricLabels))
	r.GET("/api/v1/ops/metrics/label-values", a, e(s.opsMetricLabelValues))
	r.GET("/api/v1/ops/metrics/explore", a, e(s.opsMetricExplore))
	r.GET("/api/v1/ops/metrics/validate", a, e(s.opsMetricValidate))
	r.POST("/api/v1/ops/metrics/query", a, e(s.opsMetricQuery))
	r.GET("/api/v1/ops/metrics/targets", a, e(s.opsTargets))
	r.GET("/api/v1/ops/metrics/rules", a, e(s.opsRuleGroups(opscenter.SourcePrometheus)))
	r.POST("/api/v1/ops/metrics/rule-groups", a, e(s.opsSaveRuleGroup(opscenter.SourcePrometheus)))
	r.PUT("/api/v1/ops/metrics/rule-groups/:name", a, e(s.opsSaveRuleGroup(opscenter.SourcePrometheus), "name"))
	r.DELETE("/api/v1/ops/metrics/rule-groups/:name", a, e(s.opsDeleteRuleGroup(opscenter.SourcePrometheus), "name"))

	r.GET("/api/v1/ops/logs/labels", a, e(s.opsLogLabels))
	r.GET("/api/v1/ops/logs/label-values", a, e(s.opsLogLabelValues))
	r.GET("/api/v1/ops/logs/search", a, e(s.opsLogSearch))
	r.GET("/api/v1/ops/logs/volume", a, e(s.opsLogVolume))
	r.POST("/api/v1/ops/logs/query", a, e(s.opsLogQuery))
	r.GET("/api/v1/ops/logs/validate", a, e(s.opsLogValidate))
	r.GET("/api/v1/ops/logs/context", a, e(s.opsLogContext))
	r.GET("/api/v1/ops/logs/tail", a, e(s.opsLogTail))
	r.POST("/api/v1/ops/logs/export", a, e(s.opsLogExport))
	r.GET("/api/v1/ops/logs/rules", a, e(s.opsRuleGroups(opscenter.SourceLoki)))
	r.POST("/api/v1/ops/logs/rule-groups", a, e(s.opsSaveRuleGroup(opscenter.SourceLoki)))
	r.PUT("/api/v1/ops/logs/rule-groups/:name", a, e(s.opsSaveRuleGroup(opscenter.SourceLoki), "name"))
	r.DELETE("/api/v1/ops/logs/rule-groups/:name", a, e(s.opsDeleteRuleGroup(opscenter.SourceLoki), "name"))
	r.GET("/api/v1/ops/logs/retention", a, e(s.opsRetention))
	r.PUT("/api/v1/ops/logs/retention", a, e(s.opsSaveRetention))
	r.GET("/api/v1/ops/logs/delete-requests", a, e(s.opsDeleteRequests))
	r.POST("/api/v1/ops/logs/delete-requests", a, e(s.opsCreateDeleteRequest))
	r.DELETE("/api/v1/ops/logs/delete-requests/:id", a, e(s.opsCancelDeleteRequest, "id"))

	r.GET("/api/v1/ops/dashboards", a, e(s.opsDashboards))
	r.GET("/api/v1/ops/dashboards/templates", a, e(s.opsDashboardTemplates))
	r.GET("/api/v1/ops/dashboards/:uid", a, e(s.opsDashboard, "uid"))
	r.GET("/api/v1/ops/dashboards/:uid/export", a, e(s.opsExportDashboard, "uid"))
	r.GET("/api/v1/ops/dashboards/:uid/panels/:panelId/data", a, e(s.opsPanelData, "uid", "panelId"))
	r.GET("/api/v1/ops/dashboards/:uid/variables/:name/options", a, e(s.opsVariableOptions, "uid", "name"))
	r.POST("/api/v1/ops/dashboards", a, e(s.opsSaveDashboard))
	r.POST("/api/v1/ops/dashboards/import", a, e(s.opsImportDashboard))
	r.POST("/api/v1/ops/dashboards/preview", a, e(s.opsPreview))
	r.POST("/api/v1/ops/dashboards/:uid/copy", a, e(s.opsCopyDashboard, "uid"))
	r.PUT("/api/v1/ops/dashboards/:uid", a, e(s.opsSaveDashboard, "uid"))
	r.DELETE("/api/v1/ops/dashboards/:uid", a, e(s.opsDeleteDashboard, "uid"))
	r.GET("/api/v1/ops/folders", a, e(s.opsFolders))
	r.POST("/api/v1/ops/folders", a, e(s.opsSaveFolder))
	r.PUT("/api/v1/ops/folders/:uid", a, e(s.opsSaveFolder, "uid"))
	r.DELETE("/api/v1/ops/folders/:uid", a, e(s.opsDeleteFolder, "uid"))
	r.GET("/api/v1/ops/datasources", a, e(s.opsDataSources))
	r.GET("/api/v1/ops/datasources/:uid", a, e(s.opsDataSource, "uid"))
	r.POST("/api/v1/ops/datasources", a, e(s.opsSaveDataSource))
	r.PUT("/api/v1/ops/datasources/:uid", a, e(s.opsSaveDataSource, "uid"))
	r.DELETE("/api/v1/ops/datasources/:uid", a, e(s.opsDeleteDataSource, "uid"))
	r.POST("/api/v1/ops/datasources/:uid/test", a, e(s.opsTestDataSource, "uid"))

	r.GET("/api/v1/ops/alerts", a, e(s.opsAlerts))
	r.GET("/api/v1/ops/alerts/groups", a, e(s.opsAlertGroups))
	r.GET("/api/v1/ops/alerts/rules", a, e(s.opsAlertRules))
	r.GET("/api/v1/ops/alerts/history", a, e(s.opsAlertHistory))
	r.GET("/api/v1/ops/silences", a, e(s.opsSilences))
	r.POST("/api/v1/ops/silences", a, e(s.opsSaveSilence))
	r.PUT("/api/v1/ops/silences/:id", a, e(s.opsSaveSilence, "id"))
	r.DELETE("/api/v1/ops/silences/:id", a, e(s.opsExpireSilence, "id"))
	r.GET("/api/v1/ops/notifications", a, e(s.opsNotifications))
	r.PUT("/api/v1/ops/notifications", a, e(s.opsSaveNotifications))
	r.POST("/api/v1/ops/notifications/receivers/:name/test", a, e(s.opsTestReceiver, "name"))

	r.GET("/api/v1/ops/capacity/status", a, e(s.capacityModuleStatus))
	r.GET("/api/v1/ops/capacity/environments", a, e(s.capacityEnvironments))
	r.POST("/api/v1/ops/capacity/plans/validate", a, e(s.capacityValidate))
	r.GET("/api/v1/ops/capacity/runs", a, e(s.capacityRuns))
	r.POST("/api/v1/ops/capacity/runs", a, e(s.capacityStart))
	r.GET("/api/v1/ops/capacity/runs/:id", a, e(s.capacityRun, "id"))
	r.POST("/api/v1/ops/capacity/runs/:id/stop", a, e(s.capacityStop, "id"))
	r.GET("/api/v1/ops/capacity/runs/:id/report", a, e(s.capacityReport, "id"))
	r.GET(capacityCleanupPreviewPath, a, e(s.capacityCleanupPreview, "id"))
	r.DELETE("/api/v1/ops/capacity/runs/:id", a, e(s.capacityCleanup, "id"))
	r.POST(capacityCleanupDataPath, a, e(s.capacityCleanupData))
	r.GET(capacityCleanupAllPath, a, e(s.capacityCleanupAll))
	r.POST(capacityCleanupAllPath, a, e(s.capacityCleanupAll))
	r.GET(capacityCleanupStatusPath, a, e(s.capacityCleanupStatus))
	r.GET(capacityFixturePath, a, e(s.capacityFixtures))

	r.GET("/api/v1/ops/preferences/saved-queries", a, e(s.opsSavedQueries))
	r.POST("/api/v1/ops/preferences/saved-queries", a, e(s.opsSaveQuery))
	r.DELETE("/api/v1/ops/preferences/saved-queries/:id", a, e(s.opsDeleteSavedQuery, "id"))
	r.GET("/api/v1/ops/preferences/history", a, e(s.opsHistory))
	r.DELETE("/api/v1/ops/preferences/history", a, e(s.opsClearHistory))
	r.PUT("/api/v1/ops/preferences/favorites/:uid", a, e(s.opsFavorite(true), "uid"))
	r.DELETE("/api/v1/ops/preferences/favorites/:uid", a, e(s.opsFavorite(false), "uid"))
}

func (s *Server) opsService(w http.ResponseWriter) *opscenter.Service {
	if s.ops == nil {
		opsProblem(w, http.StatusServiceUnavailable, "OPS_NOT_CONFIGURED", "运维中心未启用", nil)
		return nil
	}
	return s.ops
}

func opsProblem(w http.ResponseWriter, status int, code, detail string, extra map[string]any) {
	body := map[string]any{"type": "about:blank", "title": http.StatusText(status), "status": status, "detail": detail, "code": code}
	for k, v := range extra {
		body[k] = v
	}
	write(w, status, body)
}

// opsError maps service and adapter errors to stable codes. Upstream
// addresses and credentials never reach the response.
func (s *Server) opsError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
		return
	}
	var validation *opscenter.ValidationError
	var apply *opscenter.ApplyError
	var upstream *ports.OpsUpstreamError
	switch {
	case errors.As(err, &validation):
		opsProblem(w, http.StatusUnprocessableEntity, "OPS_INVALID", validation.Message, map[string]any{"field": validation.Field})
	case errors.As(err, &apply):
		opsProblem(w, http.StatusUnprocessableEntity, "OPS_APPLY_FAILED", apply.Message, map[string]any{"reason": apply.Detail, "rolledBack": apply.RolledBack})
	case errors.Is(err, ports.ErrOpsNotConfigured):
		opsProblem(w, http.StatusServiceUnavailable, "OPS_NOT_CONFIGURED", "运维组件未配置：请部署 Prometheus、Loki、Grafana、Alertmanager（Compose 的 ops 配置），设置对应的 IOT_OPS_*_URL 后重启平台，详见 docs/PLATFORM.md", nil)
	case errors.Is(err, ports.ErrOpsTimeout):
		opsProblem(w, http.StatusGatewayTimeout, "OPS_UPSTREAM_TIMEOUT", "组件响应超时，请缩小时间范围或简化查询后重试", nil)
	case errors.Is(err, ports.ErrOpsUnavailable):
		opsProblem(w, http.StatusBadGateway, "OPS_UPSTREAM_UNAVAILABLE", "无法连接组件，请检查组件是否运行", nil)
	case errors.Is(err, ports.ErrOpsNotFound):
		opsProblem(w, http.StatusNotFound, "OPS_NOT_FOUND", trimSentinel(err, ports.ErrOpsNotFound, "资源不存在或已被删除"), nil)
	case errors.Is(err, ports.ErrOpsConflict):
		opsProblem(w, http.StatusConflict, "OPS_CONFLICT", trimSentinel(err, ports.ErrOpsConflict, "内容已被其他操作修改，请刷新后重试"), nil)
	case errors.Is(err, ports.ErrOpsReadOnly):
		opsProblem(w, http.StatusConflict, "OPS_READ_ONLY", trimSentinel(err, ports.ErrOpsReadOnly, "该资源为只读，不能在平台中修改"), nil)
	case errors.As(err, &upstream):
		switch {
		case upstream.Status == http.StatusUnauthorized || upstream.Status == http.StatusForbidden:
			opsProblem(w, http.StatusBadGateway, "OPS_UPSTREAM_AUTH", "组件拒绝了平台的凭据，请检查运维中心的组件认证配置", nil)
		case upstream.Status >= 400 && upstream.Status < 500:
			opsProblem(w, http.StatusBadRequest, "OPS_UPSTREAM_REJECTED", upstream.Message, nil)
		default:
			opsProblem(w, http.StatusBadGateway, "OPS_UPSTREAM_ERROR", upstream.Message, nil)
		}
	default:
		if s.log != nil {
			s.log.ErrorContext(r.Context(), "ops center request failed", "route", r.URL.Path, "error", err)
		}
		opsProblem(w, http.StatusInternalServerError, "OPS_FAILED", "运维操作失败，请查看平台日志", nil)
	}
}

// trimSentinel keeps the specific message wrapped around a sentinel error.
func trimSentinel(err, sentinel error, fallback string) string {
	msg := strings.TrimSpace(strings.TrimPrefix(err.Error(), sentinel.Error()))
	msg = strings.TrimSpace(strings.TrimPrefix(msg, ":"))
	if msg == "" {
		return fallback
	}
	return msg
}

func opsActor(r *http.Request) string {
	c := claims(r)
	return c.Username + "@" + c.TenantID
}

func queryInt64(r *http.Request, name string) int64 {
	v, _ := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	return v
}

func queryJSON(r *http.Request, name string, out any) error {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return nil
	}
	if len(raw) > 64<<10 {
		return &opscenter.ValidationError{Field: name, Message: "参数过长"}
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return &opscenter.ValidationError{Field: name, Message: "参数格式无效"}
	}
	return nil
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *Server) opsStatus(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	write(w, 200, map[string]any{"capabilities": ops.Capabilities(), "components": ops.Components(r.Context())})
}

func (s *Server) opsOverview(w http.ResponseWriter, r *http.Request) {
	if ops := s.opsService(w); ops != nil {
		write(w, 200, ops.Overview(r.Context()))
	}
}

// opsOverviewComponent and opsOverviewKPIs let the overview page load each
// component card and KPI group independently.
func (s *Server) opsOverviewComponent(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	status, ok := ops.Component(r.Context(), r.PathValue("id"))
	if !ok {
		s.opsError(w, r, ports.ErrOpsNotFound)
		return
	}
	write(w, 200, status)
}

func (s *Server) opsOverviewKPIs(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	group, err := ops.OverviewKPIs(r.Context(), r.URL.Query().Get("group"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, group)
}

func (s *Server) opsOverviewSeries(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	ids := strings.Split(r.URL.Query().Get("ids"), ",")
	if len(ids) > 20 {
		ids = ids[:20]
	}
	series, err := ops.OverviewSeries(r.Context(), ids, queryInt64(r, "start"), queryInt64(r, "end"), int(queryInt64(r, "maxPoints")))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": series})
}

func (s *Server) opsSavedQueries(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	items, err := ops.SavedQueries(r.Context(), claims(r).TenantID, claims(r).Username, r.URL.Query().Get("language"))
	if err != nil {
		s.opsPrefError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) opsPrefError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, opscenter.ErrNoPreferences) {
		opsProblem(w, http.StatusServiceUnavailable, "OPS_NOT_CONFIGURED", "个人查询与收藏存储不可用", nil)
		return
	}
	s.opsError(w, r, err)
}

func (s *Server) opsSaveQuery(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.SavedQueryInput
	if decode(w, r, &in) != nil {
		return
	}
	item, err := ops.SaveQuery(r.Context(), claims(r).TenantID, claims(r).Username, in)
	if err != nil {
		s.opsPrefError(w, r, err)
		return
	}
	write(w, 200, item)
}

func (s *Server) opsDeleteSavedQuery(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	if err := ops.DeleteSavedQuery(r.Context(), claims(r).TenantID, claims(r).Username, r.PathValue("id")); err != nil {
		s.opsPrefError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"success": true})
}

func (s *Server) opsHistory(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	items, err := ops.History(r.Context(), claims(r).TenantID, claims(r).Username, r.URL.Query().Get("language"))
	if err != nil {
		s.opsPrefError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) opsClearHistory(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	if err := ops.ClearHistory(r.Context(), claims(r).TenantID, claims(r).Username); err != nil {
		s.opsPrefError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"success": true})
}

func (s *Server) opsFavorite(favorite bool) endpointHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		ops := s.opsService(w)
		if ops == nil {
			return
		}
		if err := ops.SetFavorite(r.Context(), claims(r).TenantID, claims(r).Username, r.PathValue("uid"), favorite); err != nil {
			s.opsPrefError(w, r, err)
			return
		}
		write(w, 200, map[string]any{"success": true, "favorite": favorite})
	}
}

// recorder captures an error response so it can be relayed as an SSE event.
type recorder struct {
	header http.Header
	status int
	body   []byte
}

func httptestRecorder() *recorder { return &recorder{header: http.Header{}} }

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) WriteHeader(status int)      { r.status = status }
func (r *recorder) Write(b []byte) (int, error) { r.body = append(r.body, b...); return len(b), nil }
