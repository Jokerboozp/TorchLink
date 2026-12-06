package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/opscenter"
)

func (s *Server) opsLogLabels(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	labels, err := ops.LogLabels(r.Context())
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": labels})
}

func (s *Server) opsLogLabelValues(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	values, err := ops.LogLabelValues(r.Context(), r.URL.Query().Get("label"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": values})
}

func logSearchFromQuery(r *http.Request) (opscenter.LogSearchInput, error) {
	q := r.URL.Query()
	in := opscenter.LogSearchInput{Query: q.Get("query"), Start: queryInt64(r, "start"), End: queryInt64(r, "end"), Cursor: q.Get("cursor"), Limit: int(queryInt64(r, "limit")), Direction: q.Get("direction"), StepMs: queryInt64(r, "stepMs"), MaxPoints: int(queryInt64(r, "maxPoints"))}
	return in, queryJSON(r, "filter", &in.Filter)
}

func (s *Server) opsLogSearch(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	in, err := logSearchFromQuery(r)
	if err == nil {
		var result model.LogQueryResult
		if result, err = ops.SearchLogs(r.Context(), in, false); err == nil {
			ops.RecordHistory(context.WithoutCancel(r.Context()), claims(r).TenantID, claims(r).Username, "logfilter", "", filterMap(in.Filter))
			write(w, 200, result)
			return
		}
	}
	s.opsError(w, r, err)
}

func (s *Server) opsLogVolume(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	in, err := logSearchFromQuery(r)
	if err == nil {
		var result model.LogQueryResult
		if result, err = ops.LogVolume(r.Context(), in); err == nil {
			write(w, 200, result)
			return
		}
	}
	s.opsError(w, r, err)
}

func filterMap(f opscenter.LogFilter) map[string]any {
	b, _ := json.Marshal(f)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *Server) opsLogQuery(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.LogSearchInput
	if decode(w, r, &in) != nil {
		return
	}
	result, err := ops.SearchLogs(r.Context(), in, true)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	ops.RecordHistory(context.WithoutCancel(r.Context()), claims(r).TenantID, claims(r).Username, "logql", in.Query, nil)
	write(w, 200, result)
}

func (s *Server) opsLogValidate(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	formatted, err := ops.ValidateLogQL(r.Context(), r.URL.Query().Get("query"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"valid": true, "formatted": formatted})
}

func (s *Server) opsLogContext(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	labels := map[string]string{}
	if err := queryJSON(r, "labels", &labels); err != nil {
		s.opsError(w, r, err)
		return
	}
	result, err := ops.LogContext(r.Context(), labels, r.URL.Query().Get("ts"), int(queryInt64(r, "size")))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, result)
}

const logQueryPermission = "/api/v1/ops/logs/query"

// opsLogTail streams live log lines as server-sent events. Free-form LogQL
// needs the same permission as the LogQL query endpoint.
func (s *Server) opsLogTail(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	in, err := logSearchFromQuery(r)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	raw := strings.TrimSpace(in.Query) != ""
	if raw && !requestAllows(r, http.MethodPost, logQueryPermission) {
		opsProblem(w, http.StatusForbidden, "OPS_FORBIDDEN", "没有执行 LogQL 查询的权限", nil)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		opsProblem(w, http.StatusInternalServerError, "OPS_FAILED", "当前连接不支持实时推送", nil)
		return
	}
	var since time.Time
	if ns, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64); err == nil && ns > 0 {
		since = time.Unix(0, ns)
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(event string, payload any) error {
		b, _ := json.Marshal(payload)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	_ = send("ready", map[string]any{"type": "ready"})
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	done := make(chan error, 1)
	events := make(chan map[string]any, 16)
	go func() {
		done <- ops.TailLogs(ctx, in, raw, since, func(entries []model.LogEntry, dropped int) error {
			select {
			case events <- map[string]any{"type": "entries", "entries": entries, "dropped": dropped}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	for {
		select {
		case event := <-events:
			if send("entries", event) != nil {
				return
			}
		case <-heartbeat.C:
			if send("heartbeat", map[string]any{"type": "heartbeat"}) != nil {
				return
			}
		case err := <-done:
			for len(events) > 0 {
				_ = send("entries", <-events)
			}
			if r.Context().Err() != nil {
				return
			}
			if err == nil || errors.Is(err, context.DeadlineExceeded) {
				_ = send("end", map[string]any{"type": "end", "reason": "timeout"})
				return
			}
			rec := httptestRecorder()
			s.opsError(rec, r, err)
			_ = send("error", map[string]any{"type": "error", "status": rec.status, "body": json.RawMessage(rec.body)})
			return
		}
	}
}

func (s *Server) opsLogExport(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in struct {
		opscenter.LogSearchInput
		Format string `json:"format"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	raw := strings.TrimSpace(in.Query) != ""
	if raw && !requestAllows(r, http.MethodPost, logQueryPermission) {
		opsProblem(w, http.StatusForbidden, "OPS_FORBIDDEN", "没有执行 LogQL 查询的权限", nil)
		return
	}
	export, err := ops.ExportLogs(r.Context(), in.LogSearchInput, raw, in.Format)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.logs.export", "ops_logs", export.FileName, map[string]any{"lines": export.Lines, "truncated": export.Truncated, "query": in.Query, "filter": filterMap(in.Filter), "start": in.Start, "end": in.End})
	w.Header().Set("Content-Type", export.ContentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+export.FileName+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Export-Lines", strconv.Itoa(export.Lines))
	w.Header().Set("X-Export-Truncated", strconv.FormatBool(export.Truncated))
	w.Header().Set("Access-Control-Expose-Headers", "X-Export-Lines, X-Export-Truncated, Content-Disposition")
	_, _ = w.Write(export.Content)
}

func (s *Server) lokiTenant() string { return s.cfg.Ops.LokiTenant }

func (s *Server) opsRetention(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	settings, err := ops.Retention(r.Context(), s.lokiTenant())
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, settings)
}

func (s *Server) opsSaveRetention(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.RetentionInput
	if decode(w, r, &in) != nil {
		return
	}
	settings, err := ops.SaveRetention(r.Context(), s.lokiTenant(), in, opsActor(r))
	if err != nil {
		s.audit(r, "ops.logs.retention.update.failed", "ops_logs_retention", "loki", map[string]any{"period": in.Period, "error": err.Error()})
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.logs.retention.update", "ops_logs_retention", "loki", map[string]any{"period": in.Period, "streams": len(in.Streams)})
	write(w, 200, settings)
}

func (s *Server) opsDeleteRequests(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	items, err := ops.LogDeleteRequests(r.Context())
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) opsCreateDeleteRequest(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.DeleteRequestInput
	if decode(w, r, &in) != nil {
		return
	}
	query, err := ops.CreateLogDeleteRequest(r.Context(), in)
	details := map[string]any{"query": query, "start": in.Start, "end": in.End}
	if err != nil {
		details["error"] = err.Error()
		s.audit(r, "ops.logs.delete.request.failed", "ops_logs", "loki", details)
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.logs.delete.request", "ops_logs", "loki", details)
	write(w, 200, map[string]any{"success": true, "query": query})
}

func (s *Server) opsCancelDeleteRequest(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	id := r.PathValue("id")
	if err := ops.CancelLogDeleteRequest(r.Context(), id, r.URL.Query().Get("force") == "true"); err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.logs.delete.cancel", "ops_logs", id, nil)
	write(w, 200, map[string]any{"success": true})
}
