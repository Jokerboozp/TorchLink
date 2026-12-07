package httpapi

import (
	"sort"
	"strings"
)

type permissionItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Menu string `json:"menu"`
	Kind string `json:"kind"`
}

// routeMetadata is the precomputed authorization and routing metadata for one
// registered canonical route ("METHOD /path"). Built once when routes finish
// registering so catalog generation, gateway routing checks and tests share
// a single source of truth.
type routeMetadata struct {
	Method        string
	Pattern       string
	Menu          string
	Action        string
	ProtectedRead bool
	CatalogAction bool
	AccessGateway bool
}

var menuNames = map[string]string{
	"messageTopics": "消息主题",
	"externalData":  "外部数据接入",
	"dashboard":     "运行总览",
	"protocols":     "协议开发",
	"products":      "设备模板",
	"devices":       "设备管理",
	"profiles":      "平台接入点",
	"integration":   "模拟设备测试",
	"cameras":       "摄像头映射",
	"alarms":        "告警中心",
	"inspection":    "智能巡检",
	"raw":           "原始报文",
	"rules":         "告警规则",
	"knowledge":     "知识库",
	"aiProviders":   "模型管理",
	"ai":            "智能助手",
	"backups":       "备份中心",
	"access":        "用户与权限",
	"duty":          "排班",
	"extinguishers": "灭火器管理",
	"fireStations":  "消防站管理",
	"notifications": "告警通知",
	"sites":         "单位建筑",
}

// accessRouteRule describes paths owned by the access gateway process when
// api and gateway roles are deployed separately.
type accessRouteRule struct {
	exact  string
	prefix string
	suffix string
}

var accessGatewayRules = []accessRouteRule{
	{prefix: "/api/v1/device-ingest/"},
	{exact: "/api/v1/device-mqtt/token"},
	{exact: "/api/v1/connectors"},
	{exact: "/api/v1/onboarding"},
	{exact: "/api/v1/onboarding/preflight"},
	{prefix: "/api/v1/device-registry/", suffix: "/connection"},
	{prefix: "/api/v1/device-registry/", suffix: "/commands"},
	{prefix: "/api/v2/device-access-profiles/", suffix: "/commands"},
	{prefix: "/api/v2/device-access-profiles/", suffix: "/sessions"},
	{prefix: "/api/v2/device-access-profiles/", suffix: "/test"},
}

// accessRoute reports whether a request path belongs to the process that owns
// device transport sessions. Authentication is preserved and re-evaluated by
// the destination API handlers.
func accessRoute(path string) bool {
	for _, rule := range accessGatewayRules {
		if rule.exact != "" {
			if path == rule.exact {
				return true
			}
			continue
		}
		if rule.prefix != "" && !strings.HasPrefix(path, rule.prefix) {
			continue
		}
		if rule.suffix != "" && !strings.HasSuffix(path, rule.suffix) {
			continue
		}
		return true
	}
	return false
}

// Read-only lookups needed by related pages without granting mutation rights.
var readLookupMenus = map[string][]string{
	"/api/v1/protocol-packages":              {"products"},
	"/api/v1/alarms":                         {"dashboard", "integration"},
	"/api/v1/alarms/:id":                     {"dashboard"},
	"/api/v1/device-registry/:id/connection": {"integration"},
	"/api/v1/device-registry/:id/history":    {"integration"},
	"/api/v1/device-registry/:id/children":   {"integration"},
	"/api/v1/device-registry/:id/commands":   {"integration"},
	"/api/v1/raw-messages/:id":               {"integration", "devices"},
}

var readDependencyMenus = map[string][]string{
	"/api/v1/products":         {"devices", "profiles", "protocols", "integration", "cameras", "rules", "knowledge"},
	"/api/v1/device-registry":  {"profiles", "integration", "cameras", "alarms", "inspection"},
	"/api/v2/protocols":        {"products", "devices", "profiles", "integration"},
	"/api/v1/connectors":       {"devices", "integration"},
	"/api/v1/connectors/types": {"products", "integration"},
	"/api/v1/ai/workflows":     {"knowledge"},
	"/api/v1/ai/providers":     {"ai"},
}

var routeMenuContains = [][2]string{
	{"/access/", "access"},
	{"/health-inspection", "inspection"},
	{"/protocol-assistant", "protocols"},
	{"/protocol", "protocols"},
	{"/modbus-tcp", "protocols"},
	{"/device-access-profiles", "profiles"},
	{"/onboarding", "devices"},
	{"/test-devices", "integration"},
	{"/providers", "aiProviders"},
	{"/alarm-analysis", "alarms"},
	{"/ai/rule-draft", "rules"},
	{"/ai/", "ai"},
	{"/knowledge/", "knowledge"},
	{"/products", "products"},
	{"/device-registry", "devices"},
	{"/devices", "devices"},
	{"/device-states", "devices"},
	{"/discovered-devices", "devices"},
	{"/connectors", "profiles"},
	{"/integrations/video", "cameras"},
	{"/raw-messages", "raw"},
	{"/replays", "raw"},
	{"/alarms", "alarms"},
	{"/rules", "rules"},
	{"/backups", "backups"},
	{"/dashboard", "dashboard"},
}

var exactRouteActions = map[string]string{
	"POST " + notificationRetryPath:                                     "补发失败通知",
	"POST /api/v1/alarms/:id/disposition":                               "填写告警核实结论",
	"POST /api/v1/ai/reports":                                           "生成运维报告",
	"GET " + alarmExportPath:                                            "导出告警",
	"GET " + alarmMonthlyPath:                                           "下载告警月报",
	"POST " + alarmAttachmentPath:                                       "上传告警附件",
	"DELETE " + alarmAttachmentPath + "/:attachmentId":                  "删除告警附件",
	"POST /api/v1/alarms/:id/media/retry":                               "重试告警媒体归档",
	"PUT /api/v1/message-topics/:id":                                    "编辑消息主题",
	"POST /api/v1/message-topics":                                       "新增消息主题",
	"DELETE /api/v1/message-topics/:id":                                 "删除消息主题",
	"POST /api/v1/message-topics/query/preview":                         "预览主题数据查询",
	"POST /api/v1/access/api-keys/:id/rotate":                           "轮换开放接口密钥",
	"GET /api/v1/access/audits":                                         "查看审计日志",
	"GET /api/v1/ai/runs":                                               "查看运行中的 AI 工作流",
	"GET /api/v1/ai/runs/history":                                       "查看 AI 运行记录",
	"GET /api/v1/ai/runs/usage":                                         "查看 AI 用量统计",
	"POST /api/v1/ai/runs/:id/stop":                                     "强制停止 AI 工作流",
	videoPlayPermission:                                                 "观看摄像头直播",
	"PUT /api/v1/integrations/video/cameras/:id/live":                   "配置摄像头直播",
	"POST /api/v1/integrations/video/cameras/:id/live/onvif-profiles":   "查询 ONVIF 媒体配置",
	"POST /api/v1/integrations/video/cameras/:id/live/test":             "直播连接测试",
	"PUT /api/v1/integrations/video/gb28181/devices/:deviceId":          "配置国标设备",
	"DELETE /api/v1/integrations/video/gb28181/devices/:deviceId":       "删除国标设备",
	"POST /api/v1/integrations/video/gb28181/devices/:deviceId/refresh": "刷新国标设备目录",
}

var routeActionContains = [][2]string{
	{"/credentials", "管理设备凭据"},
	{"/commands", "设备控制"},
	{"/source-releases", "上传源码"},
	{"/package-releases", "上传制品"},
	{"/source", "下载源码"},
	{"/package", "下载制品"},
	{"/publish", "发布"},
	{"/preview", "解析测试"},
	{"/generate", "生成协议"},
	{"/rollback", "回滚"},
	{"/protocol-binding", "绑定协议"},
	{"/restore-drill", "校验备份"},
	{"/restore", "恢复到独立库"},
	{"/files/", "下载备份"},
	{"/download", "下载报文"},
	{"/replay", "回放报文"},
	{"/debug", "发送测试报文"},
	{"/test", "连接测试"},
	{"/actions", "处置告警"},
	{"/pdf", "下载报告"},
	{"/run", "执行巡检"},
	{"/chat", "发送提问"},
	{"/password", "重置密码"},
	{"/provision", "准备测试设备"},
}

var protectedReadExact = map[string]bool{
	"/api/v1/ai/runs":                      true,
	"/api/v1/ai/runs/history":              true,
	"/api/v1/ai/runs/usage":                true,
	"/api/v1/ops/datasources/:uid":         true,
	"/api/v1/ops/capacity/runs/:id/report": true,
	deadLettersPath:                        true,
	alarmExportPath:                        true,
	alarmMonthlyPath:                       true,
}

// Route permissions use the router's canonical pattern, never a caller-supplied URL.
func routeMenu(path string) string {
	if strings.HasPrefix(path, "/api/v1/notifications") {
		return "notifications"
	}
	if strings.HasPrefix(path, "/api/v1/sites") {
		return "sites"
	}
	if strings.HasPrefix(path, "/api/v1/message-topics") {
		return "messageTopics"
	}
	if strings.HasPrefix(path, "/api/v1/external-data") {
		return "externalData"
	}
	if menu := fireSafetyMenu(path); menu != "" {
		return menu
	}
	if strings.HasPrefix(path, "/api/v1/ai/embedding-") || strings.HasPrefix(path, "/api/v1/ai/runs") {
		return "aiProviders"
	}
	if menu, ok := opsRouteMenu(path); ok {
		return menu
	}
	if menu, ok := videoRouteMenu(path); ok {
		return menu
	}
	if strings.Contains(path, "/knowledge-binding") {
		return "knowledge"
	}
	if strings.Contains(path, "/products/") && strings.Contains(path, "/protocol-binding") {
		return "products"
	}
	if strings.HasSuffix(path, "/debug") {
		return "integration"
	}
	for _, v := range routeMenuContains {
		if strings.Contains(path, v[0]) {
			return v[1]
		}
	}
	return ""
}

func routeAction(method, path string) string {
	if name := fireSafetyAction(method, path); name != "" {
		return name
	}
	if name := siteRouteAction(method, path); name != "" {
		return name
	}
	if name, ok := opsActionName(method, path); ok {
		return name
	}
	if method == "POST" && strings.HasSuffix(path, "/device-registry/:id/children") {
		return "登记子设备"
	}
	if name, ok := exactRouteActions[method+" "+path]; ok {
		return name
	}
	if strings.Contains(path, "/password") {
		return "重置用户密码"
	}
	if strings.Contains(path, "/access/") {
		resource := "角色"
		if strings.Contains(path, "/users") {
			resource = "用户"
		}
		if strings.Contains(path, "/api-keys") {
			resource = "开放接口密钥"
		}
		switch method {
		case "POST":
			return "添加" + resource
		case "PUT":
			return "编辑" + resource
		case "DELETE":
			return "删除" + resource
		}
	}
	if strings.HasSuffix(path, "/knowledge-binding/test") {
		return "测试知识检索"
	}
	if strings.Contains(path, "/knowledge-binding") {
		return "配置知识检索策略"
	}
	if strings.HasSuffix(path, "/workflows/admin") {
		return "查看智能体配置"
	}
	if strings.Contains(path, "/workflows") {
		switch method {
		case "POST":
			return "新建智能体"
		case "PUT":
			return "编辑 / 启停智能体"
		case "DELETE":
			return "删除智能体"
		}
	}
	if strings.HasSuffix(path, "/protocol-assistant/publish") {
		return "保存生成的协议"
	}
	if strings.HasSuffix(path, "/alarm-analysis") {
		return "执行告警研判"
	}
	if strings.HasSuffix(path, "/health-inspection") {
		return "同步执行巡检"
	}
	if strings.HasSuffix(path, "/chat/stream") {
		return "流式问答"
	}
	if method == "DELETE" && strings.Contains(path, "/protocols/:id/releases/:version") {
		return "删除协议版本"
	}
	for _, v := range routeActionContains {
		if strings.Contains(path, v[0]) {
			return v[1]
		}
	}
	switch method {
	case "POST":
		return "新增 / 执行" + menuNames[routeMenu(path)]
	case "PUT", "PATCH":
		return "编辑" + menuNames[routeMenu(path)]
	case "DELETE":
		return "删除" + menuNames[routeMenu(path)]
	default:
		return "查看"
	}
}

func protectedRead(path string) bool {
	if protectedReadExact[path] {
		return true
	}
	return strings.HasSuffix(path, "/source") ||
		strings.HasSuffix(path, "/package") ||
		strings.Contains(path, "/files/") ||
		strings.HasSuffix(path, "/download") ||
		strings.HasSuffix(path, "/workflows/admin")
}

func isCatalogActionExcluded(path string) bool {
	// The add-device wizard is covered by the ordinary add-device permission.
	// Open API routes authenticate API keys and reuse console permissions.
	return capacityCleanupRoute(path) ||
		videoSessionRoute(path) ||
		aiConversationRoute(path) ||
		strings.HasPrefix(path, "/api/open/") ||
		strings.Contains(path, "/device-ingest") ||
		strings.HasPrefix(path, "/api/v1/onboarding") ||
		path == "/api/v1/integrations/video/alarm"
}

// buildRouteMeta indexes all registered routes once at startup.
func (s *Server) buildRouteMeta() {
	registered := s.router.Routes()
	index := make(map[string]routeMetadata, len(registered))
	for _, r := range registered {
		menu := routeMenu(r.Path)
		protRead := protectedRead(r.Path)
		catalog := menu != "" && !isCatalogActionExcluded(r.Path) && (r.Method != "GET" || protRead)
		action := ""
		if catalog {
			action = routeAction(r.Method, r.Path)
		}
		index[r.Method+" "+r.Path] = routeMetadata{
			Method:        r.Method,
			Pattern:       r.Path,
			Menu:          menu,
			Action:        action,
			ProtectedRead: protRead,
			CatalogAction: catalog,
			AccessGateway: accessRoute(r.Path),
		}
	}
	s.routeMeta = index
}

func (s *Server) permissionCatalog() []permissionItem {
	items := make([]permissionItem, 0, len(menuNames)+len(s.routeMeta))
	for id, name := range menuNames {
		items = append(items, permissionItem{"menu:" + id, name, id, "menu"})
	}
	for id, meta := range s.routeMeta {
		if !meta.CatalogAction {
			continue
		}
		items = append(items, permissionItem{id, meta.Action, meta.Menu, "action"})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}
