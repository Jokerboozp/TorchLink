package httpapi

import (
	"net/http"

	"iot-platform/internal/model"
	"iot-platform/internal/opscenter"
)

func alertListInput(r *http.Request) (opscenter.AlertListInput, error) {
	q := r.URL.Query()
	in := opscenter.AlertListInput{Silenced: q.Get("silenced") != "false", Inhibited: q.Get("inhibited") != "false", Receiver: q.Get("receiver")}
	return in, queryJSON(r, "matchers", &in.Matchers)
}

func (s *Server) opsAlerts(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	in, err := alertListInput(r)
	if err == nil {
		var alerts []model.OpsAlert
		if alerts, err = ops.CurrentAlerts(r.Context(), in); err == nil {
			write(w, 200, map[string]any{"items": alerts})
			return
		}
	}
	s.opsError(w, r, err)
}

func (s *Server) opsAlertGroups(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	in, err := alertListInput(r)
	if err == nil {
		var groups []model.OpsAlertGroup
		if groups, err = ops.AlertGroups(r.Context(), in); err == nil {
			write(w, 200, map[string]any{"items": groups})
			return
		}
	}
	s.opsError(w, r, err)
}

func (s *Server) opsAlertRules(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	groups, warnings, err := ops.AlertRules(r.Context())
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": groups, "warnings": warnings})
}

func (s *Server) opsAlertHistory(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	items, truncated, stepMs, err := ops.AlertHistory(r.Context(), queryInt64(r, "start"), queryInt64(r, "end"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": items, "truncated": truncated, "stepMs": stepMs})
}

func (s *Server) opsSilences(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	items, err := ops.Silences(r.Context())
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) opsSaveSilence(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.SilenceInput
	if decode(w, r, &in) != nil {
		return
	}
	if id := r.PathValue("id"); id != "" {
		in.ID = id
	}
	id, err := ops.SaveSilence(r.Context(), in, opsActor(r))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.silence.save", "ops_silence", id, map[string]any{"replaces": in.ID, "matchers": in.Matchers, "endsAt": in.EndsAt, "comment": in.Comment})
	write(w, 200, map[string]any{"success": true, "id": id})
}

func (s *Server) opsExpireSilence(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	id := r.PathValue("id")
	if err := ops.ExpireSilence(r.Context(), id); err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.silence.expire", "ops_silence", id, nil)
	write(w, 200, map[string]any{"success": true})
}

func (s *Server) opsNotifications(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	cfg, err := ops.NotificationConfig(r.Context())
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, cfg)
}

func (s *Server) opsSaveNotifications(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in model.OpsNotificationConfig
	if decode(w, r, &in) != nil {
		return
	}
	cfg, err := ops.SaveNotificationConfig(r.Context(), in, opsActor(r))
	names := []string{}
	for _, receiver := range in.Receivers {
		names = append(names, receiver.Name)
	}
	if err != nil {
		s.audit(r, "ops.notifications.update.failed", "ops_notifications", "alertmanager", map[string]any{"receivers": names, "error": err.Error()})
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.notifications.update", "ops_notifications", "alertmanager", map[string]any{"receivers": names})
	write(w, 200, cfg)
}

func (s *Server) opsTestReceiver(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	name := r.PathValue("name")
	if err := ops.TestReceiver(r.Context(), name, opsActor(r)); err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.notifications.test", "ops_receiver", name, nil)
	write(w, 200, map[string]any{"success": true})
}
