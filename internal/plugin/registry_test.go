package plugin

import (
	"context"
	"slices"
	"testing"
	"time"
)

type testToolJobModule struct {
	StaticModule
	tools      []ReadOnlyToolSpec
	jobStarted bool
}

func (m *testToolJobModule) ReadOnlyTools() []ReadOnlyToolSpec { return m.tools }
func (m *testToolJobModule) RegisterJobs(runner JobRunner) {
	m.jobStarted = true
	runner.RunSingleton("test-mod-job", time.Minute, func(context.Context) error { return nil })
}

type testJobRunner struct{ singletons []string }

func (r *testJobRunner) RunSingleton(name string, _ time.Duration, _ func(context.Context) error) {
	r.singletons = append(r.singletons, name)
}
func (r *testJobRunner) Go(func(context.Context)) {}

func TestModulePluginToolAndJobRegistrationRespectsToggles(t *testing.T) {
	mod := &testToolJobModule{
		StaticModule: StaticModule{ModuleID: "custom-fire", ModuleName: "自定义消防插件", Menus: []string{"custom"}},
		tools: []ReadOnlyToolSpec{{
			Name:        "query_hydrant_flow",
			Description: "查询消火栓流量",
			Invoke:      func(context.Context, map[string]any) (any, error) { return map[string]any{"ok": true}, nil },
		}},
	}
	reg := NewRegistry(nil)
	reg.RegisterModule(mod)
	if tools := reg.ActiveReadOnlyTools(); len(tools) != 1 || tools[0].Name != "query_hydrant_flow" {
		t.Fatalf("enabled module tools = %+v", tools)
	}
	runner := &testJobRunner{}
	reg.StartModuleJobs(runner)
	if !mod.jobStarted || len(runner.singletons) != 1 || runner.singletons[0] != "test-mod-job" {
		t.Fatalf("enabled module job not started: %+v", runner.singletons)
	}

	disabled := NewRegistry([]string{"-custom-fire"})
	mod2 := &testToolJobModule{StaticModule: mod.StaticModule, tools: mod.tools}
	disabled.RegisterModule(mod2)
	if tools := disabled.ActiveReadOnlyTools(); len(tools) != 0 {
		t.Fatalf("disabled module leaked tools: %+v", tools)
	}
	runner2 := &testJobRunner{}
	disabled.StartModuleJobs(runner2)
	if mod2.jobStarted || len(runner2.singletons) != 0 {
		t.Fatalf("disabled module started job: %+v", runner2.singletons)
	}
}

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
