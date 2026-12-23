package httpapi

import (
	"net/http"
)

// capabilities returns the enabled modules, menus, diagnosis providers, and
// inspection checkers for dynamic frontend navigation trimming.
func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	caps := s.plugins.Capabilities()
	write(w, http.StatusOK, map[string]any{
		"modules":            caps.Modules,
		"enabledMenus":       caps.EnabledMenus,
		"diagnosisProviders": caps.DiagnosisProviders,
		"inspectionCheckers": caps.InspectionCheckers,
		"protocolMode":       "go-sdk-v2",
		"aiConfigured":       s.ai != nil && s.engine.AIWorkflows != nil,
	})
}
