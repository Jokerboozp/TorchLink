package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"iot-platform/internal/devicescope"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"iot-platform/internal/sites"
)

func (s *Server) alarms(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	pagination := parseListPagination(r)
	filter := ports.AlarmFilter{TenantID: claims(r).TenantID, DeviceID: q.Get("deviceId"), Status: q.Get("status"), Level: q.Get("level"), Source: q.Get("source"), RootCauseCategory: strings.TrimSpace(q.Get("rootCauseCategory")), Start: i64(q.Get("start")), End: i64(q.Get("end")), Limit: pagination.PageSize, Offset: pagination.Offset}
	items, err := s.engine.Repo.ListAlarms(r.Context(), filter)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	total, err := s.engine.Repo.CountAlarms(r.Context(), filter)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	writeList(w, 200, items, total, pagination, nil)
}

func (s *Server) alarm(w http.ResponseWriter, r *http.Request) {
	v, err := s.engine.Repo.GetAlarm(r.Context(), claims(r).TenantID, r.PathValue("id"))
	if err != nil {
		problem(w, 404, "alarm not found")
		return
	}
	if v.Location == nil {
		if state, err := s.sites.Snapshot(r.Context(), v.TenantID); err == nil {
			if v.Location = sites.Locate(state, v.DeviceID, v.ComponentID); v.Location != nil {
				v.Location.Current = true
			}
		}
	}
	write(w, 200, v)
}

func (s *Server) alarmAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	v, err := s.engine.SetAlarmStatus(r.Context(), claims(r).TenantID, r.PathValue("id"), strings.ToUpper(in.Action), claims(r).Username)
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	write(w, 200, v)
}

const maxBatchAlarmActions = 100

func (s *Server) batchAlarmActions(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AlarmIDs    []string                `json:"alarmIds"`
		Action      string                  `json:"action"`
		Disposition *model.AlarmDisposition `json:"disposition,omitempty"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	action := strings.ToUpper(strings.TrimSpace(in.Action))
	if action != "ACKED" && action != "CLOSED" && action != "RECOVERED" {
		problem(w, 422, "批量处置动作仅支持 ACKED、RECOVERED 或 CLOSED")
		return
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(in.AlarmIDs))
	for _, raw := range in.AlarmIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		problem(w, 422, "请至少选择一条告警")
		return
	}
	if len(ids) > maxBatchAlarmActions {
		problem(w, 422, "单次批量处置最多支持 100 条告警")
		return
	}
	var disp *model.AlarmDisposition
	if in.Disposition != nil {
		d := *in.Disposition
		d.Result = strings.ToUpper(strings.TrimSpace(d.Result))
		d.Notes = strings.TrimSpace(d.Notes)
		d.RootCauseCategory = strings.TrimSpace(d.RootCauseCategory)
		d.RootCauseDetail = strings.TrimSpace(d.RootCauseDetail)
		if !model.ValidDispositionResult(d.Result) {
			problem(w, 422, "请选择核实结论：真实火警、误报、测试、检修或设备故障")
			return
		}
		if len([]rune(d.Notes)) > 2000 {
			problem(w, 422, "处置说明不超过 2000 字")
			return
		}
		if len([]rune(d.RootCauseCategory)) > 64 {
			problem(w, 422, "真实根因分类不超过 64 字")
			return
		}
		if len([]rune(d.RootCauseDetail)) > 1000 {
			problem(w, 422, "真实根因详情不超过 1000 字")
			return
		}
		disp = &d
	}
	c := claims(r)
	type batchFailure struct {
		AlarmID string `json:"alarmId"`
		Error   string `json:"error"`
	}
	succeeded := make([]string, 0, len(ids))
	failed := make([]batchFailure, 0)
	for _, alarmID := range ids {
		if disp != nil {
			if _, err := s.engine.VerifyAlarm(r.Context(), c.TenantID, alarmID, *disp, nil, c.Username); err != nil {
				msg := err.Error()
				if errors.Is(err, devicescope.ErrDenied) {
					msg = "无权处置该设备的告警"
				} else if errors.Is(err, model.ErrNotFound) {
					msg = "告警不存在"
				}
				failed = append(failed, batchFailure{AlarmID: alarmID, Error: msg})
				continue
			}
		}
		if _, err := s.engine.SetAlarmStatus(r.Context(), c.TenantID, alarmID, action, c.Username); err != nil {
			msg := err.Error()
			if errors.Is(err, devicescope.ErrDenied) {
				msg = "无权处置该设备的告警"
			} else if errors.Is(err, model.ErrNotFound) {
				msg = "告警不存在"
			}
			failed = append(failed, batchFailure{AlarmID: alarmID, Error: msg})
			continue
		}
		succeeded = append(succeeded, alarmID)
	}
	if len(succeeded) > 0 {
		s.audit(r, "alarm.batch.action", "alarm", action, map[string]any{"action": action, "succeeded": len(succeeded), "failed": len(failed)})
	}
	write(w, 200, map[string]any{"action": action, "succeeded": succeeded, "failed": failed})
}
