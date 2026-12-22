package httpapi

import (
	"net/http"

	"iot-platform/internal/plugin"
)

// SetPlugins installs the microkernel plugin registry on the API server.
func (s *Server) SetPlugins(reg *plugin.Registry) {
	s.plugins = reg
	if s.ai != nil {
		s.ai.Plugins = reg
	}
}

// capabilities returns the enabled modules, menus, diagnosis providers, and
// inspection checkers for dynamic frontend navigation trimming.
func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	reg := s.plugins
	if reg == nil {
		reg = plugin.NewRegistry(s.cfg.EnabledPlugins)
		for _, m := range plugin.DefaultModules() {
			reg.RegisterModule(m)
		}
	}
	caps := reg.Capabilities()
	write(w, http.StatusOK, map[string]any{
		"modules":            caps.Modules,
		"enabledMenus":       caps.EnabledMenus,
		"diagnosisProviders": caps.DiagnosisProviders,
		"inspectionCheckers": caps.InspectionCheckers,
		"protocolMode":       "go-sdk-v2",
		"aiConfigured":       s.ai != nil && s.engine.AIWorkflows != nil,
	})
}
