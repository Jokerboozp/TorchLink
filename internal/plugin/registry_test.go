package plugin

import (
	"slices"
	"testing"
)

func TestRegistryToggleModesAndCapabilities(t *testing.T) {
	// Default (empty config): all modules enabled including raw & integration.
	reg := NewRegistry(nil)
	for _, m := range DefaultModules() {
		reg.RegisterModule(m)
	}
	caps := reg.Capabilities()
	for _, want := range []string{"dashboard", "alarms", "raw", "integration", "inspection", "knowledge", "sites"} {
		if !slices.Contains(caps.EnabledMenus, want) {
			t.Fatalf("default capabilities missing menu %q: %v", want, caps.EnabledMenus)
		}
	}

	// Exclude mode ("-knowledge", "-sites"): hides only disabled modules; core always stays on.
	reg = NewRegistry([]string{"-knowledge", "-sites", "-core"})
	for _, m := range DefaultModules() {
		reg.RegisterModule(m)
	}
	caps = reg.Capabilities()
	if slices.Contains(caps.EnabledMenus, "knowledge") || slices.Contains(caps.EnabledMenus, "sites") {
		t.Fatalf("disabled menus still present: %v", caps.EnabledMenus)
	}
	if !slices.Contains(caps.EnabledMenus, "alarms") || !slices.Contains(caps.EnabledMenus, "raw") {
		t.Fatalf("core/raw menus unexpectedly dropped: %v", caps.EnabledMenus)
	}

	// Allowlist mode: only explicitly listed optional modules (+ core) enabled.
	reg = NewRegistry([]string{"raw-ingest", "ai-inspection"})
	for _, m := range DefaultModules() {
		reg.RegisterModule(m)
	}
	caps = reg.Capabilities()
	if !slices.Contains(caps.EnabledMenus, "inspection") || !slices.Contains(caps.EnabledMenus, "raw") {
		t.Fatalf("allowlisted menus missing: %v", caps.EnabledMenus)
	}
	if slices.Contains(caps.EnabledMenus, "notifications") || slices.Contains(caps.EnabledMenus, "knowledge") {
		t.Fatalf("non-allowlisted menus leaked: %v", caps.EnabledMenus)
	}
}
