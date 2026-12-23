package auth

import (
	"strings"
	"testing"
	"time"

	"iot-platform/internal/ports"
)

func TestIssueChatRunTokenCreatesRestrictedShortLivedToken(t *testing.T) {
	manager := New("test-secret-at-least-32-characters")
	scopes := MCPToolScopes()
	token, err := manager.IssueChatRunToken("tenant-a", ports.AIRunIdentity{Username: "alice"}, "run-1", scopes, nil, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := manager.Parse(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.TokenUse != TokenWorkflowMCP || claims.RunID != "run-1" || claims.TenantID != "tenant-a" {
		t.Fatalf("unexpected runtime claims: %#v", claims)
	}
	if !claims.HasAudience(MCPAudience) || len(claims.ACL) != 0 {
		t.Fatalf("runtime audience/ACL is unsafe: %#v", claims)
	}
	for _, scope := range scopes {
		if !claims.HasScope(scope) {
			t.Fatalf("missing exact scope %q", scope)
		}
	}
	remaining := time.Until(claims.ExpiresAt.Time)
	if remaining <= time.Minute || remaining > 2*time.Minute+time.Second {
		t.Fatalf("unexpected runtime TTL: %s", remaining)
	}
}

// Business runs name tools through ports.MCPToolScope; it must produce the
// same scopes the MCP endpoint checks.
func TestPortsToolScopesMatchMCPScopes(t *testing.T) {
	for _, scope := range MCPToolScopes() {
		tool := strings.TrimPrefix(scope, "mcp:tool:")
		if ports.MCPToolScope(tool) != scope {
			t.Fatalf("ports.MCPToolScope(%q) = %q, want %q", tool, ports.MCPToolScope(tool), scope)
		}
	}
}
