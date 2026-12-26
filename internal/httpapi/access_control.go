package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"iot-platform/internal/auth"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"iot-platform/internal/version"
)

func effectivePermissions(state model.AccessState, user model.PlatformUser) map[string]bool {
	user = resolveUserDeviceScope(state, user)
	p := map[string]bool{}
	for _, v := range user.Permissions {
		p[v] = true
	}
	for _, role := range state.Roles {
		for _, id := range user.RoleIDs {
			if role.ID == id {
				for _, v := range role.Permissions {
					p[v] = true
				}
			}
		}
	}
	// Device data must not become visible through a related menu alone.
	if !p["menu:devices"] || user.DeviceScope == "none" || user.DeviceScope == "" {
		delete(p, "menu:alarms")
		delete(p, "menu:raw")
	}
	if !p["menu:devices"] || user.DeviceScope != "all" {
		delete(p, "GET /api/v1/ai/runs")
		delete(p, "GET /api/v1/ai/runs/history")
		delete(p, "GET /api/v1/ai/runs/usage")
		delete(p, "POST /api/v1/ai/runs/:id/stop")
		// These services produce tenant-wide artifacts or launch tenant-wide jobs.
		for _, menu := range []string{"inspection", "profiles", "integration", "rules", "access", "notifications"} {
			delete(p, "menu:"+menu)
		}
		for _, action := range []string{"POST /api/v1/device-registry", "POST /api/v1/device-registry/:id/children", "POST /api/v1/device-states", "POST /api/v1/raw-messages", "POST /api/v1/raw-messages/replay", "POST /api/v1/cameras", "PUT /api/v1/cameras/:id", "DELETE /api/v1/cameras/:id", "POST /api/v1/cameras/:id/test", "PUT /api/v1/cameras/:id/bindings", "POST /api/v1/cameras/gb-devices", "PUT /api/v1/cameras/gb-devices/:id", "DELETE /api/v1/cameras/gb-devices/:id", "POST /api/v1/cameras/gb-devices/:id/sync-catalog"} {
			delete(p, action)
		}
	}
	if !p["menu:devices"] || user.DeviceScope != "all" {
		for _, action := range []string{"POST /api/v1/ai/reports", "GET /api/v1/ai/workflows/admin", "POST /api/v1/ai/workflows", "PUT /api/v1/ai/workflows/:id", "DELETE /api/v1/ai/workflows/:id"} {
			delete(p, action)
		}
	}
	for id := range p {
		if parts := strings.SplitN(id, " ", 2); len(parts) == 2 && !p["menu:"+routeMenu(parts[1])] {
			delete(p, id)
		}
	}
	return p
}

type permissionsKey struct{}

// requestAllows reports whether a managed user may also use another route as
// part of the current request, such as creating a template while adding a
// device. Built-in role tokens were checked by the route's own role.
func requestAllows(r *http.Request, method, path string) bool {
	p, ok := r.Context().Value(permissionsKey{}).(map[string]bool)
	return !ok || allowsRoute(p, method, path)
}

func permissionList(p map[string]bool) []string {
	out := []string{}
	for id, ok := range p {
		if ok {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
func allowsRoute(p map[string]bool, method, path string) bool {
	if aiConversationRoute(path) {
		return chatAllowed(p)
	}
	if path == "/api/v1/auth/me" || path == "/api/v1/capabilities" {
		return true
	}
	// Broker token is restricted separately. Managed users cannot access generic MCP.
	if path == "/api/v1/events" {
		return p["menu:devices"] || p["menu:alarms"] || p["menu:dashboard"] || p["menu:raw"] || p["menu:floorplan"]
	}
	if path == "/api/v1/mqtt/token" {
		return false
	}
	if method == "POST" && path == "/api/v1/onboarding" {
		path = "/api/v1/device-registry"
	}
	if strings.HasPrefix(path, "/api/v1/onboarding/drafts") {
		return (p["menu:devices"] && p["POST /api/v1/device-registry"]) || (p["menu:products"] && (p["POST /api/v1/products"] || p["PUT /api/v1/products/:id"]))
	}
	if strings.HasPrefix(path, "/api/v1/onboarding/batches") {
		return p["menu:devices"] && p["POST /api/v1/device-registry"]
	}
	if path == "/api/v1/device-registry/:id/verification" {
		return p["menu:devices"]
	}
	if method == "POST" && (path == "/api/v1/cameras/:id/play-session" || path == "/api/v1/cameras/:id/playback-session") {
		return p["menu:cameras"] || p["menu:alarms"] || p["menu:dashboard"] || p["menu:floorplan"]
	}
	if method == "POST" && (path == "/api/v1/alarms/:id/cameras/:cameraId/snapshot" || path == "/api/v1/alarms/:id/cameras/:cameraId/record-clip") {
		return p["menu:alarms"] && (p[method+" "+path] || p["POST /api/v1/alarms/:id/attachments"])
	}
	menu := routeMenu(path)
	if menu == "" {
		return false
	}
	if method != "GET" || protectedRead(path) {
		return p[method+" "+path] && p["menu:"+menu]
	}
	if p["menu:"+menu] {
		return true
	}
	// Read-only lookups needed by related pages, without granting mutation rights.
	for _, dep := range readLookupMenus[path] {
		if p["menu:"+dep] {
			return true
		}
	}
	for _, dep := range readDependencyMenus[path] {
		if p["menu:"+dep] {
			return true
		}
	}
	return false
}
func (s *Server) accessStore() (ports.AccessStore, error) {
	v, ok := s.engine.Repo.(ports.AccessStore)
	if !ok {
		return nil, errors.New("access storage unavailable")
	}
	return v, nil
}

// managedIdentity resolves a managed account's current permissions and device
// scope; it needs only the request context, so background work can call it.
func (s *Server) managedIdentity(ctx context.Context, c auth.Claims) (model.PlatformUser, map[string]bool, error) {
	state, err := s.authorizationAccess(ctx, c.TenantID)
	if err != nil {
		return model.PlatformUser{}, nil, err
	}
	for _, u := range state.Users {
		if u.Username == c.Username && u.Enabled && u.SessionVersion == c.SessionVersion {
			permissions := effectivePermissions(state, u)
			return resolveUserDeviceScope(state, u), permissions, nil
		}
	}
	return model.PlatformUser{}, nil, errors.New("account disabled or session revoked")
}
func (s *Server) accessRoutes() {
	s.router.GET("/api/v1/events", s.authorize("viewer"), s.endpoint(s.userEvents))
	s.router.GET("/api/v1/access/device-options", s.authorize("admin"), s.endpoint(s.accessDeviceOptions))
	s.router.GET("/api/v1/auth/me", s.authorize("viewer"), s.endpoint(s.currentIdentity))
	s.router.GET("/api/v1/access/permissions", s.authorize("admin"), s.endpoint(func(w http.ResponseWriter, r *http.Request) {
		write(w, 200, map[string]any{"items": s.permissionCatalog()})
	}))
	s.router.GET("/api/v1/access/users", s.authorize("admin"), s.endpoint(s.accessList))
	s.router.GET("/api/v1/access/roles", s.authorize("admin"), s.endpoint(s.accessList))
	s.router.POST("/api/v1/access/users", s.authorize("admin"), s.endpoint(s.accessSaveUser))
	s.router.PUT("/api/v1/access/users/:id", s.authorize("admin"), s.endpoint(s.accessSaveUser, "id"))
	s.router.DELETE("/api/v1/access/users/:id", s.authorize("admin"), s.endpoint(s.accessDeleteUser, "id"))
	s.router.POST("/api/v1/access/users/:id/password", s.authorize("admin"), s.endpoint(s.accessResetPassword, "id"))
	s.router.POST("/api/v1/access/roles", s.authorize("admin"), s.endpoint(s.accessSaveRole))
	s.router.PUT("/api/v1/access/roles/:id", s.authorize("admin"), s.endpoint(s.accessSaveRole, "id"))
	s.router.DELETE("/api/v1/access/roles/:id", s.authorize("admin"), s.endpoint(s.accessDeleteRole, "id"))
	s.router.GET("/api/v1/access/audits", s.authorize("admin"), s.endpoint(s.accessAudits))
}
func (s *Server) currentIdentity(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	perms := []string{"*"}
	name := c.Username
	var roles []string
	if c.TokenUse == "user" {
		u, p, err := s.managedIdentity(r.Context(), c)
		if err != nil {
			problem(w, 401, err.Error())
			return
		}
		perms = permissionList(p)
		name = u.DisplayName
		// The access state was just loaded by managedIdentity and is cached.
		if state, err := s.authorizationAccess(r.Context(), c.TenantID); err == nil {
			roles = roleNames(state, u)
		}
	}
	write(w, 200, map[string]any{"username": c.Username, "displayName": name, "tenantId": c.TenantID, "role": c.Role, "roleNames": roles, "permissions": perms, "accessVersion": requestAccessVersion(r.Context(), c), "platformVersion": version.Version})
}

func (s *Server) canConfigureAI(r *http.Request) bool {
	c := claims(r)
	if c.TokenUse != "user" {
		return c.Role == "admin"
	}
	_, p, err := s.managedIdentity(r.Context(), c)
	return err == nil && p["menu:aiProviders"] && (p["PUT /api/v1/ai/providers/config"] || p["POST /api/v1/ai/providers/test"])
}
func (s *Server) accessState(w http.ResponseWriter, r *http.Request) (ports.AccessStore, model.AccessState, bool) {
	store, err := s.accessStore()
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "当前存储不支持权限管理")
		return nil, model.AccessState{}, false
	}
	state, err := store.LoadAccessState(r.Context(), claims(r).TenantID)
	if err != nil {
		s.fail(w, r, err, "读取用户权限失败")
		return nil, state, false
	}
	return store, state, true
}
func (s *Server) commitAccess(w http.ResponseWriter, r *http.Request, store ports.AccessStore, state model.AccessState) bool {
	ok, err := store.SaveAccessState(r.Context(), claims(r).TenantID, state)
	if err != nil {
		s.fail(w, r, err, "保存用户权限失败")
		return false
	}
	if !ok {
		problem(w, 409, "配置已被其他操作更新，请刷新重试")
		return false
	}
	write(w, 200, map[string]any{"success": true})
	return true
}
func (s *Server) accessList(w http.ResponseWriter, r *http.Request) {
	_, state, ok := s.accessState(w, r)
	if !ok {
		return
	}
	// Stored roles may still name routes that were removed or merged.
	known := s.knownPermissionsFor(claims(r).TenantID)
	for i := range state.Roles {
		state.Roles[i].Permissions = keepKnown(state.Roles[i].Permissions, known)
	}
	for i := range state.Users {
		state.Users[i].Permissions = keepKnown(state.Users[i].Permissions, known)
	}
	if strings.HasSuffix(r.URL.Path, "/roles") {
		if state.Roles == nil {
			state.Roles = []model.PlatformRole{}
		}
		write(w, 200, map[string]any{"items": state.Roles})
		return
	}
	for i := range state.Users {
		state.Users[i].PasswordHash = ""
	}
	if state.Users == nil {
		state.Users = []model.PlatformUser{}
	}
	write(w, 200, map[string]any{"items": state.Users, "tenantId": claims(r).TenantID})
}

var identityPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{2,63}$`)

func hashPassword(password string) (string, error) {
	if len(password) < 10 || len(password) > 72 {
		return "", errors.New("密码长度须为10至72字节")
	}
	v, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(v), err
}
func keepKnown(values []string, known map[string]bool) []string {
	out := []string{}
	for _, v := range values {
		if known[v] {
			out = append(out, v)
		}
	}
	return out
}

var (
	contactEmailPattern = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]{1,190}\.[^@\s]{2,}$`)
	contactPhonePattern = regexp.MustCompile(`^\+?[0-9][0-9-]{5,19}$`)
)

func (s *Server) accessSaveUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
		Phone       string `json:"phone"`
		Password    string `json:"password"`
		// MustChangePassword applies to a new account's initial password.
		MustChangePassword bool     `json:"mustChangePassword"`
		Enabled            bool     `json:"enabled"`
		RoleIDs            []string `json:"roleIds"`
		Permissions        []string `json:"permissions"`
		DeviceScope        string   `json:"deviceScope"`
		DeviceIDs          []string `json:"deviceIds"`
		UnitIDs            []string `json:"unitIds"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	if in.RoleIDs == nil {
		in.RoleIDs = []string{}
	}
	if in.Permissions == nil {
		in.Permissions = []string{}
	}
	if in.DeviceScope == "" {
		in.DeviceScope = "none"
	}
	if in.DeviceScope != "none" && in.DeviceScope != "selected" && in.DeviceScope != "all" && in.DeviceScope != "inherit" {
		problem(w, 422, "设备范围无效")
		return
	}
	if in.DeviceIDs == nil || in.DeviceScope != "selected" {
		in.DeviceIDs = []string{}
	}
	var unitsValid bool
	if in.UnitIDs, unitsValid = s.validUnitGrants(w, r, in.DeviceScope, in.UnitIDs); !unitsValid {
		return
	}
	if !s.validDeviceGrants(r.Context(), claims(r).TenantID, in.DeviceIDs) {
		problem(w, 422, "授权设备不存在或不属于当前租户")
		return
	}
	if id := r.PathValue("id"); id != "" {
		in.Username = id
	}
	if !identityPattern.MatchString(in.Username) || in.Username == s.cfg.AdminUser {
		problem(w, 422, "用户名须为3至64位字母、数字、点、横线或下划线，且不能使用内置管理员名称")
		return
	}
	if !s.validPermissionsFor(claims(r).TenantID, in.Permissions) {
		problem(w, 422, "存在无效权限")
		return
	}
	in.Email, in.Phone = strings.TrimSpace(in.Email), strings.TrimSpace(in.Phone)
	if in.Email != "" && !contactEmailPattern.MatchString(in.Email) || in.Phone != "" && !contactPhonePattern.MatchString(in.Phone) {
		problem(w, 422, "邮箱或手机号格式无效")
		return
	}
	store, state, ok := s.accessState(w, r)
	if !ok {
		return
	}
	if !grantsWithinCaller(r, state, in.Permissions, in.RoleIDs) {
		problem(w, 403, "不能授予自己没有的权限")
		return
	}
	for _, id := range in.RoleIDs {
		found := false
		for _, role := range state.Roles {
			if role.ID == id {
				found = true
			}
		}
		if !found {
			problem(w, 422, "角色不存在")
			return
		}
	}
	index := -1
	for i, u := range state.Users {
		if u.Username == in.Username {
			index = i
		}
	}
	if r.Method == "POST" && index >= 0 {
		problem(w, 409, "用户名已存在")
		return
	}
	if r.Method == "PUT" && index < 0 {
		problem(w, 404, "用户不存在")
		return
	}
	u := model.PlatformUser{Username: in.Username, DisplayName: in.DisplayName, Email: in.Email, Phone: in.Phone, Enabled: in.Enabled, RoleIDs: in.RoleIDs, Permissions: in.Permissions, DeviceScope: in.DeviceScope, DeviceIDs: in.DeviceIDs, UnitIDs: in.UnitIDs, SessionVersion: time.Now().UnixNano()}
	if index >= 0 {
		u.PasswordHash = state.Users[index].PasswordHash
		u.SessionVersion = state.Users[index].SessionVersion + 1
		u.MustChangePassword = state.Users[index].MustChangePassword
	} else {
		u.MustChangePassword = in.MustChangePassword
		hash, err := hashPassword(in.Password)
		if err != nil {
			problem(w, 422, err.Error())
			return
		}
		u.PasswordHash = hash
	}
	if u.Username == claims(r).Username {
		problem(w, 422, "不能修改当前登录账户，请使用另一个管理员账户")
		return
	}
	if index < 0 {
		state.Users = append(state.Users, u)
	} else {
		state.Users[index] = u
	}
	if s.commitAccess(w, r, store, state) {
		action := "access.user.update"
		if index < 0 {
			action = "access.user.create"
		}
		s.audit(r, action, "user", u.Username, map[string]any{"enabled": u.Enabled, "roleIds": u.RoleIDs, "deviceScope": u.DeviceScope})
	}
}
func (s *Server) accessDeleteUser(w http.ResponseWriter, r *http.Request) {
	store, state, ok := s.accessState(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if id == claims(r).Username || id == s.cfg.AdminUser {
		problem(w, 422, "不能删除当前账户或内置管理员")
		return
	}
	for i, u := range state.Users {
		if u.Username == id {
			state.Users = append(state.Users[:i], state.Users[i+1:]...)
			// A user recreated with the same name must not inherit old API keys.
			state.APIKeys = slices.DeleteFunc(state.APIKeys, func(k model.APIKey) bool { return k.Username == id })
			if s.commitAccess(w, r, store, state) {
				s.audit(r, "access.user.delete", "user", id, nil)
			}
			return
		}
	}
	problem(w, 404, "用户不存在")
}
func (s *Server) accessResetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password           string `json:"password"`
		MustChangePassword bool   `json:"mustChangePassword"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	store, state, ok := s.accessState(w, r)
	if !ok {
		return
	}
	for i, u := range state.Users {
		if u.Username == r.PathValue("id") {
			if !grantsWithinCaller(r, state, u.Permissions, u.RoleIDs) {
				problem(w, 403, "不能重置高于自身权限的账户密码")
				return
			}
			state.Users[i].PasswordHash = hash
			state.Users[i].SessionVersion++
			state.Users[i].MustChangePassword = in.MustChangePassword
			if s.commitAccess(w, r, store, state) {
				s.audit(r, "access.user.password.reset", "user", u.Username, map[string]any{"mustChangePassword": in.MustChangePassword})
			}
			return
		}
	}
	problem(w, 404, "用户不存在")
}
func (s *Server) accessSaveRole(w http.ResponseWriter, r *http.Request) {
	var role model.PlatformRole
	if decode(w, r, &role) != nil {
		return
	}
	if role.DeviceScope == "" {
		role.DeviceScope = "none"
	}
	if role.DeviceScope != "none" && role.DeviceScope != "selected" && role.DeviceScope != "all" {
		problem(w, 422, "设备范围无效")
		return
	}
	if role.DeviceIDs == nil || role.DeviceScope != "selected" {
		role.DeviceIDs = []string{}
	}
	var unitsValid bool
	if role.UnitIDs, unitsValid = s.validUnitGrants(w, r, role.DeviceScope, role.UnitIDs); !unitsValid {
		return
	}
	if !s.validDeviceGrants(r.Context(), claims(r).TenantID, role.DeviceIDs) {
		problem(w, 422, "设备不存在或不属于当前租户")
		return
	}

	if role.Permissions == nil {
		role.Permissions = []string{}
	}
	if id := r.PathValue("id"); id != "" {
		role.ID = id
	}
	if !identityPattern.MatchString(role.ID) || strings.TrimSpace(role.Name) == "" || !s.validPermissionsFor(claims(r).TenantID, role.Permissions) {
		problem(w, 422, "请填写有效角色标识、名称及权限")
		return
	}
	store, state, ok := s.accessState(w, r)
	if !ok {
		return
	}
	index := -1
	for i, v := range state.Roles {
		if v.ID == role.ID {
			index = i
		}
	}
	if r.Method == "POST" && index >= 0 {
		problem(w, 409, "角色标识已存在")
		return
	}
	if !grantsWithinCaller(r, state, role.Permissions, nil) {
		problem(w, 403, "不能授予自己没有的权限")
		return
	}
	if r.Method == "PUT" && index < 0 {
		problem(w, 404, "角色不存在")
		return
	}
	if index < 0 {
		state.Roles = append(state.Roles, role)
	} else {
		state.Roles[index] = role
	}
	if s.commitAccess(w, r, store, state) {
		action := "access.role.update"
		if index < 0 {
			action = "access.role.create"
		}
		s.audit(r, action, "role", role.ID, map[string]any{"name": role.Name, "deviceScope": role.DeviceScope})
	}
}
func (s *Server) accessDeleteRole(w http.ResponseWriter, r *http.Request) {
	store, state, ok := s.accessState(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	for _, u := range state.Users {
		for _, role := range u.RoleIDs {
			if role == id {
				problem(w, 409, "角色仍有用户使用，请先解除关联")
				return
			}
		}
	}
	for i, v := range state.Roles {
		if v.ID == id {
			state.Roles = append(state.Roles[:i], state.Roles[i+1:]...)
			if s.commitAccess(w, r, store, state) {
				s.audit(r, "access.role.delete", "role", id, nil)
			}
			return
		}
	}
	problem(w, 404, "角色不存在")
}
func (s *Server) loginManaged(w http.ResponseWriter, r *http.Request, username, password, tenant string) {
	store, err := s.accessStore()
	if err != nil {
		problem(w, 503, "用户服务暂不可用")
		return
	}
	state, err := store.LoadAccessState(r.Context(), tenant)
	if err != nil {
		problem(w, 503, "用户服务暂不可用")
		return
	}
	for _, u := range state.Users {
		if u.Username == username && u.Enabled && bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) == nil {
			if u.MustChangePassword {
				// No session yet: the token only allows changing the password.
				token, err := s.auth.IssuePasswordChange(username, tenant, u.SessionVersion, passwordChangeTTL)
				if err != nil {
					s.fail(w, r, err, "创建会话失败")
					return
				}
				write(w, 200, map[string]any{"passwordChangeRequired": true, "changeToken": token, "expiresIn": int(passwordChangeTTL.Seconds()), "tenantId": tenant, "displayName": u.DisplayName})
				return
			}
			s.writeManagedSession(w, r, state, u, tenant)
			return
		}
	}
	problem(w, 401, "invalid credentials")
}

// grantsWithinCaller keeps a managed user who administers accounts from
// granting more than they hold themselves, directly or through a role;
// otherwise a second account would lift them to every tenant permission.
// The built-in administrator holds every permission.
func grantsWithinCaller(r *http.Request, state model.AccessState, permissions, roleIDs []string) bool {
	held, managed := r.Context().Value(permissionsKey{}).(map[string]bool)
	if !managed || held["*"] {
		return true
	}
	granted := slices.Clone(permissions)
	for _, role := range state.Roles {
		if slices.Contains(roleIDs, role.ID) {
			granted = append(granted, role.Permissions...)
		}
	}
	for _, id := range granted {
		if !held[id] {
			return false
		}
	}
	return true
}

func (s *Server) accessAudits(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	q := r.URL.Query()
	pagination := parseListPagination(r)
	filter := ports.AuditFilter{
		TenantID:   c.TenantID,
		Actor:      strings.TrimSpace(q.Get("actor")),
		Action:     strings.TrimSpace(q.Get("action")),
		TargetType: strings.TrimSpace(q.Get("targetType")),
		TargetID:   strings.TrimSpace(q.Get("targetId")),
		Start:      queryInt64(r, "start"),
		End:        queryInt64(r, "end"),
		Limit:      pagination.PageSize,
		Offset:     pagination.Offset,
	}
	items, total, err := s.unscopedRepo().ListAudits(r.Context(), filter)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	writeList(w, 200, items, total, pagination, nil)
}

func (s *Server) platformActionAllowed(r *http.Request) bool {
	c := claims(r)
	if c.TokenUse == "" && c.Role == "admin" {
		return true
	}
	if c.TokenUse != "user" || !adminTenantAllowed(s.cfg.AdminTenants, c.TenantID) {
		return false
	}
	p, ok := r.Context().Value(permissionsKey{}).(map[string]bool)
	if !ok {
		_, resolved, err := s.managedIdentity(r.Context(), c)
		if err != nil {
			return false
		}
		p = resolved
	}
	return p["*"]
}

func (s *Server) protocolCodeAllowed(r *http.Request) bool {
	return s.platformActionAllowed(r)
}

func (s *Server) knownPermissionsFor(_ string) map[string]bool {
	known := map[string]bool{}
	for _, item := range s.permissionCatalog() {
		known[item.ID] = true
	}
	return known
}

func (s *Server) validDeviceGrants(ctx context.Context, tenantID string, ids []string) bool {
	if len(ids) == 0 {
		return true
	}
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			return false
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	for start := 0; start < len(unique); start += 500 {
		batch := unique[start:min(start+500, len(unique))]
		found, _, err := s.unscopedRepo().ListManagedDevicesFiltered(ctx, ports.DeviceFilter{
			TenantID:        tenantID,
			RestrictDevices: true,
			DeviceIDs:       batch,
		}, len(batch), 0)
		if err != nil || len(found) != len(batch) {
			return false
		}
	}
	return true
}

func (s *Server) validPermissionsFor(tenantID string, values []string) bool {
	known := s.knownPermissionsFor(tenantID)
	for _, value := range values {
		if !known[value] {
			return false
		}
	}
	return true
}

func queryInt64(r *http.Request, name string) int64 {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return v
}
