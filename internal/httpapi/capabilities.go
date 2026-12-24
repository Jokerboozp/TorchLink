package httpapi

import (
	"net/http"
	"time"
)

// capabilities returns the enabled modules, menus, diagnosis providers, and
// inspection checkers for dynamic frontend navigation trimming.
func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	caps := s.plugins.Capabilities()
	scheduleInterval := ""
	if s.cfg.InspectionScheduleInterval > 0 {
		interval := s.cfg.InspectionScheduleInterval
		if interval < 5*time.Minute {
			interval = 5 * time.Minute
		}
		scheduleInterval = interval.String()
	}
	scheduleEnabled := s.plugins.Enabled("ai-inspection") && (s.cfg.InspectionScheduleAt != "" || s.cfg.InspectionScheduleInterval > 0)
	write(w, http.StatusOK, map[string]any{
		"modules":            caps.Modules,
		"enabledMenus":       caps.EnabledMenus,
		"diagnosisProviders": caps.DiagnosisProviders,
		"inspectionCheckers": caps.InspectionCheckers,
		"protocolMode":       "go-sdk-v2",
		"aiConfigured":       s.ai != nil && s.engine.AIWorkflows != nil,
		"inspectionSchedule": map[string]any{
			"enabled":  scheduleEnabled,
			"dailyAt":  s.cfg.InspectionScheduleAt,
			"interval": scheduleInterval,
		},
	})
}
