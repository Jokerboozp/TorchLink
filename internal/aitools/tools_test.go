package aitools_test

import (
	"context"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/golang-jwt/jwt/v5"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/aitools"
	"iot-platform/internal/auth"
	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
)

func newTestEngine(t *testing.T) (*core.Engine, *memory.Repository) {
	t.Helper()
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewDiscardRealtime(), parser.NewRegistry(), nil)
	return engine, repo
}

func TestBuildEinoToolsAndScopeEnforcement(t *testing.T) {
	engine, repo := newTestEngine(t)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "p1", DeviceID: "dev-1", ConnectionStatus: "ONLINE", BusinessStatus: "ONLINE", LastSeenAt: now})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "p1", DeviceID: "dev-2", ConnectionStatus: "OFFLINE", BusinessStatus: "OFFLINE", LastSeenAt: now})

	tools, err := aitools.BuildEinoTools(engine, []string{
		"mcp__iot__query_device_latest",
		"query_system_overview",
		"mcp__iot__query_device_latest", // duplicate should be deduped
	})
	if err != nil {
		t.Fatalf("BuildEinoTools failed: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("got %d tools, want 2", len(tools))
	}
	invokable, ok := tools[0].(tool.InvokableTool)
	if !ok {
		t.Fatalf("tool %T is not InvokableTool", tools[0])
	}
	info, err := invokable.Info(ctx)
	if err != nil || info.Name != aitools.ToolQueryDeviceLatest {
		t.Fatalf("tool info = %+v, err = %v", info, err)
	}

	// Without claims, strict scope rejects the call.
	if _, err := invokable.InvokableRun(ctx, `{"deviceId":"dev-1"}`); err == nil {
		t.Fatal("expected error without authenticated claims")
	}

	// With claims authorized only for dev-1 and query_device_latest scope.
	claims := auth.Claims{
		TenantID:         "t1",
		Username:         "alice",
		TokenUse:         auth.TokenWorkflowMCP,
		Scopes:           []string{auth.ScopeQueryDeviceLatest},
		RunID:            "run-1",
		RegisteredClaims: jwt.RegisteredClaims{Audience: jwt.ClaimStrings{auth.MCPAudience}},
	}
	scopedCtx := auth.ContextWithClaims(ctx, claims)
	scopedCtx = devicescope.With(scopedCtx, devicescope.Scope{Tenant: "t1", IDs: map[string]bool{"dev-1": true}})

	out, err := invokable.InvokableRun(scopedCtx, `{"deviceId":"dev-1"}`)
	if err != nil {
		t.Fatalf("authorized tool call failed: %v", err)
	}
	if out == "" {
		t.Fatal("expected non-empty JSON output")
	}

	// Unauthorised device must fail under devicescope.
	if _, err := invokable.InvokableRun(scopedCtx, `{"deviceId":"dev-2"}`); err == nil {
		t.Fatal("expected error for device outside device scope")
	}

	// Overview tool lacks ScopeQuerySystemOverview and must be rejected.
	overviewTool := tools[1].(tool.InvokableTool)
	if _, err := overviewTool.InvokableRun(scopedCtx, `{}`); err == nil {
		t.Fatal("expected scope rejection for query_system_overview")
	}
}
