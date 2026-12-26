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
}

var menuNames = map[string]string{
	"dashboard":     "运行总览",
	"protocols":     "协议开发",
	"products":      "设备模板",
	"devices":       "设备管理",
	"profiles":      "平台接入点",
	"integration":   "模拟设备测试",
	"alarms":        "告警中心",
	"inspection":    "智能巡检",
	"raw":           "原始报文",
	"rules":         "告警规则",
	"knowledge":     "知识库",
	"aiProviders":   "模型管理",
	"ai":            "智能助手",
	"access":        "用户与权限",
	"notifications": "告警通知",
	"sites":         "单位建筑",
	"floorplan":     "平面监控",
	"cameras":       "视频监控",
}

// Read-only lookups needed by related pages without granting mutation rights.
var readLookupMenus = map[string][]string{
	"/api/v1/alarms":                         {"dashboard", "integration", "floorplan"},
	"/api/v1/alarms/:id":                     {"dashboard", "floorplan"},
	"/api/v1/alarms/:id/cameras":             {"dashboard", "floorplan", "cameras"},
	"/api/v1/cameras":                        {"floorplan", "sites"},
	"/api/v1/cameras/:id/recordings":         {"alarms", "dashboard", "floorplan"},
	fireCompliancePath:                       {"dashboard"},
	"/api/v1/sites":                          {"floorplan", "cameras"},
	"/api/v1/sites/floors/:id/plan":          {"floorplan", "dashboard"},
	"/api/v1/sites/floors/:id/monitor":       {"sites", "dashboard"},
	"/api/v1/devices/:deviceId/latest":       {"floorplan"},
	"/api/v1/ai/alarm-analysis/:alarmId":     {"floorplan"},
	"/api/v1/device-registry/:id/connection": {"integration"},
	"/api/v1/device-registry/:id/history":    {"integration"},
	"/api/v1/device-registry/:id/children":   {"integration"},
	"/api/v1/device-registry/:id/commands":   {"integration"},
	"/api/v1/raw-messages/:id":               {"integration", "devices"},
}

var readDependencyMenus = map[string][]string{
	"/api/v1/products":         {"devices", "profiles", "protocols", "integration", "rules", "knowledge", "raw"},
	"/api/v1/device-registry":  {"profiles", "integration", "alarms", "inspection", "raw", "cameras"},
	"/api/v2/protocols":        {"products", "devices", "profiles", "integration"},
	"/api/v1/connectors":       {"devices", "integration"},
	"/api/v1/connectors/types": {"products", "integration"},
	"/api/v1/ai/workflows":     {"knowledge"},
	"/api/v1/ai/providers":     {"ai"},
}

var routeMenuContains = [][2]string{
	{"/access/", "access"},
	{"/health-inspection", "inspection"},
	{"/protocol", "protocols"},
	{"/device-access-profiles", "protocols"},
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
	{"/raw-messages", "raw"},
	{"/replays", "raw"},
	{"/alarms", "alarms"},
	{"/reports/fire-compliance", "alarms"},
	{"/cameras", "cameras"},
	{"/rules", "rules"},
	{"/dashboard", "dashboard"},
}

var exactRouteActions = map[string]string{
	"POST " + notificationRetryPath:                            "补发失败通知",
	"POST /api/v1/alarms/:id/disposition":                      "填写告警核实结论",
	"POST /api/v1/rules/preview":                               "试算设备历史规则",
	"POST /api/v1/alarms/batch-actions":                        "批量处置告警",
	"POST /api/v1/knowledge/seeds/fire-safety":                 "导入内置消防排查知识包",
	"GET /api/v1/ai/health-inspection/reports":                 "查询历史巡检报告",
	"DELETE /api/v1/ai/health-inspection/reports/:jobId":       "删除巡检记录",
	"POST /api/v1/ai/health-inspection/reports/:jobId/actions": "登记隐患整改与复查",
	"POST /api/v1/ai/reports":                                  "生成运维报告",
	"GET " + alarmExportPath:                                   "导出告警",
	"GET " + alarmMonthlyPath:                                  "下载告警月报",
	"GET " + fireCompliancePath:                                "查看消防合规与 SLA 报表",
	"POST " + alarmAttachmentPath:                              "上传告警附件",
	"DELETE " + alarmAttachmentPath + "/:attachmentId":         "删除告警附件",
	"POST /api/v1/access/api-keys/:id/rotate":                  "轮换开放接口密钥",
	"GET /api/v1/access/audits":                                "查看审计日志",
	"GET /api/v1/ai/runs":                                      "查看运行中的 AI 工作流",
	"GET /api/v1/ai/runs/history":                              "查看 AI 运行记录",
	"GET /api/v1/ai/runs/usage":                                "查看 AI 用量统计",
	"POST /api/v1/ai/runs/:id/stop":                            "强制停止 AI 工作流",
	"GET /api/v2/products/:id/protocol-binding/impact":         "预览协议升级影响",
	"POST /api/v2/protocols/:id/releases/:version/regress":     "历史原文回归测试",
	"POST /api/v1/device-registry":                             "登记新设备",
	"PUT /api/v1/device-registry/:id":                          "编辑设备信息",
	"DELETE /api/v1/device-registry/:id":                       "删除设备",
	"POST /api/v1/device-registry/batch":                       "批量操作设备",
	"POST /api/v1/products/batch":                              "批量操作设备模板",
	"POST /api/v1/device-registry/:id/verification":            "执行首台验证",
	"POST /api/v1/device-registry/:id/credentials":             "轮换设备凭据",
	"DELETE /api/v1/device-registry/:id/credentials":           "停用设备凭据",
	"POST /api/v1/discovered-devices/:id/register":             "登记已发现设备",
	"POST /api/v1/device-states":                               "上报设备状态事件",
	"POST /api/v1/onboarding":                                  "向导登记设备",
	"PUT /api/v1/onboarding/drafts/:id":                        "保存接入草稿",
	"POST /api/v1/onboarding/batches/preflight":                "批量接入预检",
	"POST /api/v1/onboarding/batches":                          "创建批量接入任务",
	"POST /api/v1/onboarding/batches/:id/retry":                "重试批量接入任务",
	"POST /api/v1/onboarding/batches/:id/credentials":          "领取批量设备凭据",
	"POST /api/v2/device-access-profiles":                      "新增接入配置",
	"PUT /api/v2/device-access-profiles/:id":                   "编辑接入配置",
	"DELETE /api/v2/device-access-profiles/:id":                "删除接入配置",
	"POST /api/v1/cameras/gb-devices":                          "登记国标设备",
	"PUT /api/v1/cameras/gb-devices/:id":                       "编辑国标设备",
	"DELETE /api/v1/cameras/gb-devices/:id":                    "删除国标设备",
	"POST /api/v1/cameras/gb-devices/:id/sync-catalog":         "同步国标通道目录",
	"POST /api/v1/cameras":                                     "新增摄像头",
	"PUT /api/v1/cameras/:id":                                  "编辑摄像头",
	"DELETE /api/v1/cameras/:id":                               "删除摄像头",
	"POST /api/v1/cameras/:id/test":                            "测试摄像头连通性",
	"PUT /api/v1/cameras/:id/bindings":                         "配置报警联动绑定",
	"POST /api/v1/cameras/:id/ptz":                             "国标云台控制",
	"POST /api/v1/cameras/:id/playback-session":                "发起国标录像回放",
	"POST /api/v1/alarms/:id/cameras/:cameraId/snapshot":       "联动摄像头抓拍存证",
	"POST /api/v1/alarms/:id/cameras/:cameraId/record-clip":    "联动摄像头报警短录像",
}

var routeActionContains = [][2]string{
	{"/credentials", "管理设备凭据"},
	{"/commands", "设备控制"},
	{"/package-releases", "上传制品"},
	{"/protocols/packages", "上传协议包"},
	{"/source", "下载源码"},
	{"/package", "下载制品"},
	{"/publish", "发布"},
	{"/preview", "解析测试"},
	{"/generate", "生成协议"},
	{"/rollback", "回滚"},
	{"/protocol-binding", "绑定协议"},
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
	"/api/v1/ai/runs":         true,
	"/api/v1/ai/runs/history": true,
	"/api/v1/ai/runs/usage":   true,
	alarmExportPath:           true,
	alarmMonthlyPath:          true,
}

// Route permissions use the router's canonical pattern, never a caller-supplied URL.
func routeMenu(path string) string {
	if strings.HasPrefix(path, "/api/v1/notifications") {
		return "notifications"
	}
	if path == "/api/v1/sites/floors/:id/monitor" {
		return "floorplan"
	}
	if strings.HasPrefix(path, "/api/v1/sites") {
		return "sites"
	}
	if strings.HasPrefix(path, "/api/v1/ai/embedding-") || strings.HasPrefix(path, "/api/v1/ai/runs") {
		return "aiProviders"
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
	if name := siteRouteAction(method, path); name != "" {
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
	if strings.HasSuffix(path, "/alarm-analysis/:alarmId/run") {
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
	return aiConversationRoute(path) ||
		strings.HasPrefix(path, "/api/open/") ||
		strings.Contains(path, "/device-ingest") ||
		strings.HasPrefix(path, "/api/v1/onboarding") ||
		strings.HasPrefix(path, "/internal/zlm/") ||
		strings.HasPrefix(path, "/api/v1/cameras/stream/") ||
		path == "/api/v1/cameras/:id/play-session"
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
