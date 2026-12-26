// Package plugin provides the lightweight compile-time registration + runtime
// config toggle microkernel for the fire-safety IoT AI platform.
//
// Plugins are registered as plain Go implementations and toggled via
// IOT_ENABLED_PLUGINS (empty = all defaults enabled; "-id" disables specific
// plugins; explicit positive IDs enable only the listed plugins).
package plugin

import (
	"context"
	"iot-platform/internal/model"
	"strings"
	"time"
)

// ModulePlugin represents an optional platform business module (e.g. sites,
// notifications, knowledge, ai-assistant, inspection).
type ModulePlugin interface {
	ID() string
	Name() string
	MenuIDs() []string
}

// ToolParam describes one typed parameter of a plugin-registered read-only tool.
type ToolParam struct {
	Name        string
	Type        string // "string" | "number" | "boolean"
	Description string
	Required    bool
}

// ReadOnlyToolSpec describes a controlled read-only AI/MCP tool contributed by
// a ModulePlugin. Implementations must respect tenant and devicescope from ctx
// and must never mutate state or control devices.
type ReadOnlyToolSpec struct {
	Name        string
	Description string
	Parameters  []ToolParam
	Invoke      func(ctx context.Context, args map[string]any) (any, error)
}

// ToolRegistrar is an optional extension for ModulePlugin that contributes
// read-only AI/MCP tools when the module is enabled.
type ToolRegistrar interface {
	ReadOnlyTools() []ReadOnlyToolSpec
}

// JobRunner schedules background jobs bound to the host process lifecycle.
type JobRunner interface {
	RunSingleton(name string, interval time.Duration, fn func(context.Context) error)
	Go(fn func(context.Context))
}

// JobRegistrar is an optional extension for ModulePlugin that registers
// module-scoped background jobs when the module is enabled.
type JobRegistrar interface {
	RegisterJobs(runner JobRunner)
}

// EvidenceBlock is a single named evidence section produced by a DiagnosisProvider
// for cloud AI alarm root-cause attribution.
type EvidenceBlock struct {
	Key   string `json:"key"`
	Title string `json:"title,omitempty"`
	Data  any    `json:"data"`
}

// DiagnosisRequest carries the alarm and tenant context into DiagnosisProvider.
type DiagnosisRequest struct {
	TenantID       string
	AlarmID        string
	DeviceID       string
	ProductID      string
	DeviceCategory string
	SiteID         string
	BuildingID     string
	FloorID        string
	AlarmType      string
	AlarmLevel     string
	TriggeredAt    int64
	Details        map[string]any
	Metadata       map[string]any
}

// DiagnosisProvider is a pluggable alarm root-cause evidence collector.
type DiagnosisProvider interface {
	ID() string
	Name() string
	Match(req DiagnosisRequest) bool
	Collect(ctx context.Context, req DiagnosisRequest) (EvidenceBlock, error)
}

// InspectionRequest scopes a deterministic smart-inspection scan.
type InspectionDevice struct {
	Device     model.ManagedDevice
	Product    model.Product
	State      model.DeviceState
	HasState   bool
	BuildingID string
	Samples    model.InspectionSamples
}

type InspectionRequest struct {
	Page []InspectionDevice // read-only page already filtered by tenant and target

	TenantID       string
	SiteID         string
	BuildingID     string
	DeviceCategory string
	Checkers       []string // optional explicit subset of checker IDs
	Now            int64
}

// InspectionFinding is a structured risk/defect found by a deterministic
// InspectionChecker before cloud AI cross-device aggregation.
type InspectionFinding struct {
	CheckerID      string         `json:"checkerId"`
	Severity       string         `json:"severity"` // HIGH | MEDIUM | LOW
	Category       string         `json:"category"` // offline_comm | sensor_stuck | degradation_trend | alarm_noise
	DeviceID       string         `json:"deviceId"`
	DeviceName     string         `json:"deviceName,omitempty"`
	ProductID      string         `json:"productId,omitempty"`
	DeviceCategory string         `json:"deviceCategory,omitempty"`
	BuildingID     string         `json:"buildingId,omitempty"`
	FloorID        string         `json:"floorId,omitempty"`
	Summary        string         `json:"summary"`
	Evidence       map[string]any `json:"evidence,omitempty"`
}

// InspectionChecker is a pluggable deterministic full-fleet inspection rule.
type InspectionChecker interface {
	ID() string
	Name() string
	Check(ctx context.Context, req InspectionRequest) ([]InspectionFinding, error)
}

// PluginMeta is a public capability descriptor returned by /api/v1/capabilities.
type PluginMeta struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	Menus   []string `json:"menus,omitempty"`
}

// Capabilities is the runtime feature-set advertised to the frontend.
type Capabilities struct {
	Modules            []PluginMeta `json:"modules"`
	EnabledMenus       []string     `json:"enabledMenus"`
	DiagnosisProviders []PluginMeta `json:"diagnosisProviders"`
	InspectionCheckers []PluginMeta `json:"inspectionCheckers"`
}

// Registry holds compile-time registered plugins filtered by runtime toggles.
type Registry struct {
	allowOnly map[string]bool
	disabled  map[string]bool

	modules   []ModulePlugin
	diagnosis []DiagnosisProvider
	checkers  []InspectionChecker
}

// NewRegistry builds a plugin registry controlled by enabledConfig (typically
// config.Config.EnabledPlugins, from IOT_ENABLED_PLUGINS).
//
// Semantics:
//   - Empty slice: all registered plugins are enabled.
//   - Entries starting with "-": disable those specific plugin IDs (all others enabled).
//   - Positive entries (no leading "-"): only those plugin IDs are enabled.
func NewRegistry(enabledConfig []string) *Registry {
	r := &Registry{
		allowOnly: map[string]bool{},
		disabled:  map[string]bool{},
	}
	for _, raw := range enabledConfig {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if strings.HasPrefix(id, "-") {
			r.disabled[strings.TrimSpace(strings.TrimPrefix(id, "-"))] = true
		} else {
			r.allowOnly[id] = true
		}
	}
	return r
}

// Enabled reports whether a module plugin ID is active under the current config.
func (r *Registry) Enabled(id string) bool {
	if r == nil || id == "core" {
		return true
	}
	if r.disabled[id] {
		return false
	}
	if len(r.allowOnly) > 0 {
		if r.allowOnly[id] {
			return true
		}
		var subIDs []string
		switch id {
		case "ai-diagnosis":
			subIDs = r.diagnosisIDs()
		case "ai-inspection":
			subIDs = r.inspectionIDs()
		}
		for _, sub := range subIDs {
			if r.allowOnly[sub] && !r.disabled[sub] {
				return true
			}
		}
		return false
	}
	return true
}

func (r *Registry) subPluginEnabled(parentModuleID, subID string, siblingIDs []string) bool {
	if r == nil {
		return true
	}
	if r.disabled[parentModuleID] || r.disabled[subID] {
		return false
	}
	if len(r.allowOnly) == 0 {
		return true
	}
	if r.allowOnly[subID] {
		return true
	}
	// If the user explicitly whitelisted one or more sibling sub-plugins,
	// only those whitelisted siblings are active; otherwise inherit the parent
	// module's enabled state so `IOT_ENABLED_PLUGINS=sites,ai-diagnosis` keeps
	// all diagnosis providers active.
	for _, sibling := range siblingIDs {
		if r.allowOnly[sibling] {
			return false
		}
	}
	return r.Enabled(parentModuleID)
}

func (r *Registry) RegisterModule(m ModulePlugin) {
	if m == nil {
		return
	}
	for i, existing := range r.modules {
		if existing.ID() == m.ID() {
			r.modules[i] = m
			return
		}
	}
	r.modules = append(r.modules, m)
}

func (r *Registry) RegisterDiagnosis(p DiagnosisProvider) {
	if p != nil {
		r.diagnosis = append(r.diagnosis, p)
	}
}

func (r *Registry) RegisterInspection(c InspectionChecker) {
	if c != nil {
		r.checkers = append(r.checkers, c)
	}
}

func (r *Registry) diagnosisIDs() []string {
	ids := make([]string, 0, len(r.diagnosis))
	for _, p := range r.diagnosis {
		ids = append(ids, p.ID())
	}
	return ids
}

func (r *Registry) inspectionIDs() []string {
	ids := make([]string, 0, len(r.checkers))
	for _, c := range r.checkers {
		ids = append(ids, c.ID())
	}
	return ids
}

func (r *Registry) ActiveDiagnosisProviders() []DiagnosisProvider {
	if r == nil {
		return nil
	}
	siblings := r.diagnosisIDs()
	out := make([]DiagnosisProvider, 0, len(r.diagnosis))
	for _, p := range r.diagnosis {
		if r.subPluginEnabled("ai-diagnosis", p.ID(), siblings) {
			out = append(out, p)
		}
	}
	return out
}

func (r *Registry) ActiveInspectionCheckers() []InspectionChecker {
	if r == nil {
		return nil
	}
	siblings := r.inspectionIDs()
	out := make([]InspectionChecker, 0, len(r.checkers))
	for _, c := range r.checkers {
		if r.subPluginEnabled("ai-inspection", c.ID(), siblings) {
			out = append(out, c)
		}
	}
	return out
}

// ActiveReadOnlyTools collects read-only AI/MCP tools contributed by enabled
// ModulePlugins that implement ToolRegistrar.
func (r *Registry) ActiveReadOnlyTools() []ReadOnlyToolSpec {
	if r == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []ReadOnlyToolSpec
	for _, m := range r.modules {
		if m.ID() != "core" && !r.Enabled(m.ID()) {
			continue
		}
		reg, ok := m.(ToolRegistrar)
		if !ok {
			continue
		}
		for _, spec := range reg.ReadOnlyTools() {
			name := strings.TrimSpace(spec.Name)
			if name == "" || spec.Invoke == nil || seen[name] {
				continue
			}
			seen[name] = true
			spec.Name = name
			out = append(out, spec)
		}
	}
	return out
}

// StartModuleJobs invokes RegisterJobs on enabled ModulePlugins that implement
// JobRegistrar so background tasks automatically follow IOT_ENABLED_PLUGINS.
func (r *Registry) StartModuleJobs(runner JobRunner) {
	if r == nil || runner == nil {
		return
	}
	for _, m := range r.modules {
		if m.ID() != "core" && !r.Enabled(m.ID()) {
			continue
		}
		if reg, ok := m.(JobRegistrar); ok {
			reg.RegisterJobs(runner)
		}
	}
}

// StaticModule is a convenience ModulePlugin descriptor for built-in modules.
type StaticModule struct {
	ModuleID   string
	ModuleName string
	Menus      []string
}

func (m StaticModule) ID() string        { return m.ModuleID }
func (m StaticModule) Name() string      { return m.ModuleName }
func (m StaticModule) MenuIDs() []string { return m.Menus }

// DefaultModules returns the standard fire-safety platform modules.
func DefaultModules() []ModulePlugin {
	return []ModulePlugin{
		StaticModule{ModuleID: "core", ModuleName: "设备与告警核心", Menus: []string{"dashboard", "alarms", "devices", "products", "protocols", "rules", "access"}},
		StaticModule{ModuleID: "raw-ingest", ModuleName: "原始报文与模拟测试", Menus: []string{"raw", "integration"}},
		StaticModule{ModuleID: "sites", ModuleName: "单位建筑与楼层点位", Menus: []string{"sites", "floorplan"}},
		StaticModule{ModuleID: "cameras", ModuleName: "视频监控与国标接入", Menus: []string{"cameras"}},
		StaticModule{ModuleID: "notifications", ModuleName: "告警通知与升级", Menus: []string{"notifications"}},
		StaticModule{ModuleID: "ai-diagnosis", ModuleName: "云端 AI 告警归因与助手", Menus: []string{"ai", "aiProviders"}},
		StaticModule{ModuleID: "ai-inspection", ModuleName: "两段式智能巡检", Menus: []string{"inspection", "hazards", "aiProviders"}},
		StaticModule{ModuleID: "knowledge", ModuleName: "消防知识库 RAG", Menus: []string{"knowledge", "aiProviders"}},
	}
}

// Capabilities builds the public capability manifest for /api/v1/capabilities.
func (r *Registry) Capabilities() Capabilities {
	caps := Capabilities{
		Modules:            []PluginMeta{},
		EnabledMenus:       []string{},
		DiagnosisProviders: []PluginMeta{},
		InspectionCheckers: []PluginMeta{},
	}
	seenMenu := map[string]bool{}
	for _, m := range r.modules {
		on := m.ID() == "core" || r.Enabled(m.ID())
		caps.Modules = append(caps.Modules, PluginMeta{
			ID:      m.ID(),
			Name:    m.Name(),
			Enabled: on,
			Menus:   m.MenuIDs(),
		})
		if on {
			for _, menu := range m.MenuIDs() {
				if !seenMenu[menu] {
					seenMenu[menu] = true
					caps.EnabledMenus = append(caps.EnabledMenus, menu)
				}
			}
		}
	}
	diagIDs := r.diagnosisIDs()
	for _, p := range r.diagnosis {
		caps.DiagnosisProviders = append(caps.DiagnosisProviders, PluginMeta{
			ID:      p.ID(),
			Name:    p.Name(),
			Enabled: r.subPluginEnabled("ai-diagnosis", p.ID(), diagIDs),
		})
	}
	checkIDs := r.inspectionIDs()
	for _, c := range r.checkers {
		caps.InspectionCheckers = append(caps.InspectionCheckers, PluginMeta{
			ID:      c.ID(),
			Name:    c.Name(),
			Enabled: r.subPluginEnabled("ai-inspection", c.ID(), checkIDs),
		})
	}
	return caps
}
