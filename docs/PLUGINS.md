# 插件扩展与能力裁剪指南

FirePulse 采用**“Go 编译期注册 + 运行期配置开关”**的双重可插拔机制：不引入 `.so` 动态加载或微服务拆分，同时确保交付侧按需裁剪、研发侧围绕极简插槽扩展。

---

## 1. 交付侧能力裁剪（`IOT_ENABLED_PLUGINS`）

通过环境变量 `IOT_ENABLED_PLUGINS` 控制启停（逗号分隔）：
- **留空**：启用全部内置模块与 AI 插件。
- **排除模式**（前缀 `-`）：如 `IOT_ENABLED_PLUGINS=-knowledge,-notifications`，仅关闭指定插件，其余全部启用。
- **白名单模式**：如 `IOT_ENABLED_PLUGINS=sites,ai-diagnosis`，仅启用 `core`（必选）及列出的模块；对应模块下的子插件自动继承父模块启用状态（也可单独指定具体子插件 ID）。

### 内置模块 ID 与裁剪效果

| 模块 ID | 说明 | 前端菜单 | 关闭后的后端裁剪 |
|---|---|---|---|
| `core` | 设备、产品、协议包、规则、告警、消控室大屏（`/wallboard`）、权限（不可关闭） | `dashboard`, `alarms`, `devices`, `products`, `protocols`, `rules`, `access` | 始终启用 |
| `raw-ingest` | 原始报文归档/回放与模拟测试 | `raw`, `integration` | `/api/v1/raw-messages*`、`/api/v1/replays*`、`/api/v1/test-devices*` 返回 404 |
| `sites` | 单位、建筑与楼层点位 | `sites`, `floorplan` | `/api/v1/sites*` 返回 404，裁剪 `query_site_topology` AI 工具 |
| `cameras` | 视频监控（GB/T 28181 与 RTSP/RTMP 直播、平面图标点直播、PTZ 云台与录像回放、报警联动与自动抓拍留证） | `cameras` | 不启动 SIP 监听与离线扫描任务，`/api/v1/cameras*` 与 `/api/v1/alarms/:id/cameras*` 返回 404 |
| `notifications` | 告警通知与升级策略 | `notifications` | 不启动通知消费与重试任务，`/api/v1/notifications*` 返回 404 |
| `ai-diagnosis` | 云端 AI 告警原因归因与运维助手 | `ai`, `aiProviders` | 关闭研判、质量统计、规则草稿、对话和助手管理接口 |
| `ai-inspection` | 两段式智能巡检 | `inspection`, `aiProviders` | 不启动定时巡检调度，`/api/v1/ai/health-inspection*` 返回 404，裁剪 `query_inspection_summary` AI 工具 |
| `knowledge` | 消防知识库 RAG（pgvector + pg_bigm） | `knowledge`, `aiProviders` | 不启动知识库向量索引任务，`/api/v1/knowledge*` 返回 404，裁剪 `query_knowledge_base` AI 工具 |

研判和巡检共享模型配置及运行记录，知识库可独立使用向量配置和 `GET /api/v1/ai/workflows?purpose=knowledge`。单独列出子插件会启用其父模块，只运行列出的同类子插件。显式排除父模块优先。

前端登录后自动请求 `GET /api/v1/capabilities`，同步裁剪侧栏菜单、路由守卫、跨模块内嵌面板与权限选择器。

---

## 2. 研发侧 3 类 Go 插件插槽（`internal/plugin/registry.go`）

### 2.1 告警原因归因插件（`DiagnosisProvider`）
在告警研判前并发执行（单插件 3 秒超时），为大模型提供核实证据块，并随研判结果透传前端展示：

- `protocol_fault_codes`：协议包自描述故障码词典与物模型语义
- `verified_root_cause_memory`：近 180 天同设备及同告警类型的人工核实真实根因记忆
- `smoke_false_alarm`：烟感近 30 天误报率与时段特征
- `water_system_correlation`：近 2 小时消防水系统同建筑/跨设备联动失压关联
- `electrical_fire_trend`：剩余电流与线缆温度基线漂移分析
- `spatial_storm_correlation`：同建筑/同楼层 10 分钟内多点并发告警空间风暴关联
- `visual_attachment_evidence`：纯云端多模态视觉证据复核（仅当模型配置显式开启 `supportsVision=true` 且告警存在 ≤ 512KB 现场抓拍附件时触发，最多附带 2 张图辅助核实，绝不替代人工确认或触碰边缘 CV）

研判按原因置信度排序，仅引用本次提供的证据。误报判断未给出时保持未知。模型建议供人工核实，不会自动处置。首次现场核实时冻结研判快照，后续更正核实结果仍沿用原预测。首选根因命中率比较首选分类和人工分类均存在的记录，误报判断准确率排除未判断、测试及维护记录。

操作员在告警核实提交 `rootCauseCategory` / `rootCauseDetail` 后，会自动进入 `verified_root_cause_memory` 供后续同类告警复用，并同步支持 CSV 导出。

### 2.2 两段式智能巡检插件（`InspectionChecker`）
第一段纯 Go/SQL 确定性全量扫描，第二段将全量分组统计（按严重度/产品/检查器）+ 高优先级样本送入云端 AI 归纳共性根因与整改清单：

- `offline_comm`：离线、疑似离线、超过 24 小时通信静默或近 24 小时在线与离线状态切换至少 6 次
- `sensor_stuck`：量程越界、最近 24 小时至少 5 次恒定读数，以及 5 分钟内变化达到物模型量程 30% 的跳变提示
- `degradation_trend`：低电量/低静压/高漏电及近 7 天劣化衰减趋势
- `alarm_noise`：近 30 天高频误报点位与超过 24 小时滞留活动告警

全设备权限用户可通过 `POST /api/v1/ai/health-inspection/run` 提交 `siteId`（单位）、`buildingId`、`deviceCategory` 和 `checkers`。筛选条件取交集，空条件按全部设备执行。每页共享设备、产品、状态和采样数据，趋势取近 7 天每天的首条有效上报及最近 20 条，至少 3 个样本且跨度满 24 小时。检查失败在报告中单独列出，未完整覆盖的设备不能据此认定正常。

`GET /api/v1/ai/health-inspection/reports` 按 `page` 和 `pageSize` 分页返回历史摘要。巡检页面可切换报告、选择基准报告并对照统计。整改按报告和设备记录，操作顺序为待处理 → 处理中 → 已复查 → 已消除，复查未通过可退回处理中。每步保留处理人、时间和说明，复查与消除均需人工确认。已生成的巡检结论保持不变。

配置 `IOT_INSPECTION_SCHEDULE_AT=02:00`（CST 每日固定时刻，优先）或 `IOT_INSPECTION_SCHEDULE_INTERVAL=24h`（最小间隔 5 分钟）即可开启后台定时自动巡检（失败自动 15 分钟后重试一次），并在 `/api/v1/capabilities` 与前端智能巡检页面展示运行状态及「定时 / 手动」报告来源标签。

### 2.3 业务模块插件（`ModulePlugin`）
实现 `ID() / Name() / MenuIDs()` 并在 `internal/platformapp/app.go` 注册到 `a.plugins`，即可纳入 `/api/v1/capabilities` 与 `IOT_ENABLED_PLUGINS` 统一管理。可选实现以下两类极简 Go 扩展接口（仅在模块启用时自动生效）：

- `ToolRegistrar`（`ReadOnlyTools() []ReadOnlyToolSpec`）：向进程内 Eino 与 `/mcp` 统一注册受控只读 AI 工具，自动复用租户、`devicescope`、严控范围与审计契约。
- `JobRegistrar`（`RegisterJobs(runner JobRunner)`）：统一注册模块级后台定时/常驻任务，自动纳入优雅停机 `bgWg` 生命周期管理。
