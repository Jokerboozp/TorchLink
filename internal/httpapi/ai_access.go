package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"iot-platform/internal/aiworkflow"
	"iot-platform/internal/devicescope"
	"net/http"

	"iot-platform/internal/auth"
	"iot-platform/internal/model"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"
)

// Tool permissions are derived from the same routes used by the browser.
func workflowScopes(ctx context.Context) []string {
	p, managed := ctx.Value(permissionsKey{}).(map[string]bool)
	reg, _ := ctx.Value(pluginContextKey{}).(*plugin.Registry)
	required := map[string]bool{
		auth.ScopeQuerySystemOverview:  p["menu:dashboard"],
		auth.ScopeQueryDeviceLatest:    p["menu:devices"],
		auth.ScopeQueryPropertyHistory: p["menu:devices"],
		auth.ScopeQueryAlarmList:       allowsRoute(p, "GET", "/api/v1/alarms"),
		auth.ScopeQueryAlarmDetail:     allowsRoute(p, "GET", "/api/v1/alarms"),
		auth.ScopeQuerySimilarAlarms:   allowsRoute(p, "GET", "/api/v1/alarms"),
		auth.ScopeQueryKnowledgeBase:   p["menu:knowledge"],
		auth.ScopeCreateRuleDraft:      allowsRoute(p, "POST", "/api/v1/ai/rule-draft"),
	}
	out := []string{}
	for _, scope := range auth.MCPToolScopes() {
		if scope == auth.ScopeQueryKnowledgeBase && !reg.Enabled("knowledge") || scope == auth.ScopeCreateRuleDraft && !reg.Enabled("ai-diagnosis") {
			continue
		}
		if !managed || required[scope] {
			out = append(out, scope)
		}
	}
	return out
}

// aiRunContext makes the caller the identity of an AI business run. The
// MCP endpoint re-checks managed users' permissions and device scope on every
// tool call, so the run can never read more than the caller.
func aiRunContext(ctx context.Context, c auth.Claims) context.Context {
	return ports.WithAIRunIdentity(ctx, aiRunIdentity(ctx, c))
}

func aiRunIdentity(ctx context.Context, c auth.Claims) ports.AIRunIdentity {
	perms := append([]string(nil), c.Permissions...)
	if p, ok := ctx.Value(permissionsKey{}).(map[string]bool); ok && len(p) > 0 {
		perms = permissionList(p)
	}
	return ports.AIRunIdentity{
		TenantID:       c.TenantID,
		Username:       c.Username,
		ManagedUser:    c.TokenUse == "user",
		SessionVersion: c.SessionVersion,
		AccessVersion:  requestAccessVersion(ctx, c),
		Scopes:         workflowScopes(ctx),
		Permissions:    perms,
	}
}

// AuthorizeRun implements aiworkflow.Authorizer for business workflows.
func (s *Server) AuthorizeRun(ctx context.Context, tenantID, workflowID string) (context.Context, error) {
	return s.authorizeAIRun(ctx, tenantID, workflowID)
}

func (s *Server) authorizeAIRun(ctx context.Context, tenantID, workflowID string) (context.Context, error) {
	identity, ok := ports.AIRunIdentityFrom(ctx)
	if !ok || identity.TenantID != tenantID {
		return ctx, ports.AIRejected(http.StatusForbidden, "AI 运行身份与租户不符")
	}
	if !identity.ManagedUser {
		return ctx, nil
	}
	c := auth.Claims{TenantID: tenantID, Username: identity.Username, SessionVersion: identity.SessionVersion}
	user, permissions, err := s.managedIdentity(ctx, c)
	if err != nil {
		return ctx, ports.AIRejected(http.StatusUnauthorized, "账户已停用或会话已失效，请重新登录")
	}
	if workflowID != "" {
		if !businessWorkflowAllowed(permissions, workflowID) {
			return ctx, ports.AIRejected(http.StatusForbidden, "无此智能功能的访问权限")
		}
	} else if !chatAllowed(permissions) {
		return ctx, ports.AIRejected(http.StatusForbidden, "无智能助手访问权限")
	}
	if identity.AccessVersion == "" || identity.AccessVersion != s.accessVersion(user, permissions, tenantID) {
		return ctx, ports.AIRejected(http.StatusConflict, "权限或设备范围已变化，请重新发起 AI 任务")
	}
	ctx = devicescope.With(ctx, s.scopeFor(user, permissions, tenantID))
	ctx = context.WithValue(ctx, permissionsKey{}, permissions)
	identity.Scopes = intersectScopes(identity.Scopes, workflowScopes(ctx))
	identity.Permissions = permissionList(permissions)
	return ports.WithAIRunIdentity(ctx, identity), nil
}

// businessWorkflowAllowed checks the feature permission behind a business run
// token; chat tokens keep requiring the assistant permission instead.
func businessWorkflowAllowed(p map[string]bool, workflow string) bool {
	switch workflow {
	case aiworkflow.WorkflowAlarmAnalysis:
		return allowsRoute(p, "POST", "/api/v1/ai/alarm-analysis/:alarmId/run")
	case aiworkflow.WorkflowHealthInspection:
		return allowsRoute(p, "POST", "/api/v1/ai/health-inspection/run") || allowsRoute(p, "POST", "/api/v1/ai/health-inspection") || allowsRoute(p, "POST", "/api/v1/ai/health-inspection/pdf")
	case aiworkflow.WorkflowOpsReport:
		return allowsRoute(p, "POST", "/api/v1/ai/reports")
	case aiworkflow.WorkflowRuleDraft:
		return allowsRoute(p, "POST", "/api/v1/ai/rule-draft")
	}
	return false
}

// chatAllowed checks the assistant permission behind a chat run token.
func chatAllowed(p map[string]bool) bool {
	return p["menu:ai"] && (p["POST /api/v1/ai/chat"] || p["POST /api/v1/ai/chat/stream"])
}

// canQueryKnowledge applies the same role rule as Agent chat: only roles that
// may use the knowledge-base tool receive knowledge-based answers.
func canQueryKnowledge(ctx context.Context) bool {
	return len(intersectScopes(workflowScopes(ctx), []string{auth.ScopeQueryKnowledgeBase})) > 0
}

// alarmAnalysisRunScope is the variant produced when the caller runs analysis.
func alarmAnalysisRunScope(ctx context.Context) string {
	if canQueryKnowledge(ctx) {
		return model.AlarmAnalysisWorkflowID
	}
	return model.AIAnalysisScopeNone
}

// alarmAnalysisViewScopes lists the stored variants the caller's role may read.
func alarmAnalysisViewScopes(ctx context.Context) []string {
	if canQueryKnowledge(ctx) {
		return []string{model.AIAnalysisScopeNone, model.AlarmAnalysisWorkflowID, model.AIAnalysisScopeLegacyTenant}
	}
	return []string{model.AIAnalysisScopeNone}
}

func intersectScopes(issued, current []string) []string {
	out := []string{}
	for _, value := range issued {
		for _, allowed := range current {
			if value == allowed {
				out = append(out, value)
				break
			}
		}
	}
	return out
}

func (s *Server) accessVersion(user model.PlatformUser, permissions map[string]bool, tenant string) string {
	scope := s.scopeFor(user, permissions, tenant)
	return scopeAccessVersion(scope, permissions, user.SessionVersion)
}

func requestAccessVersion(ctx context.Context, claims auth.Claims) string {
	if claims.TokenUse != "user" {
		return ""
	}
	scope, _ := devicescope.FromContext(ctx)
	permissions, _ := ctx.Value(permissionsKey{}).(map[string]bool)
	return scopeAccessVersion(scope, permissions, claims.SessionVersion)
}

func scopeAccessVersion(scope devicescope.Scope, permissions map[string]bool, version int64) string {
	// The expanded device list keeps the version unchanged by site edits
	// that do not change which devices the user may use.
	payload, _ := json.Marshal([]any{scope.Tenant, scope.All, scope.DeviceIDs(), permissionList(permissions), version})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}
