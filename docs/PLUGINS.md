# 插件扩展与能力裁剪指南

TorchLink 采用**“Go 编译期注册 + 运行期配置开关”**的双重可插拔机制：不引入 `.so` 动态加载或微服务拆分，同时确保交付侧按需裁剪、研发侧围绕极简插槽扩展。

---

## 1. 交付侧能力裁剪（`IOT_ENABLED_PLUGINS`）

通过环境变量 `IOT_ENABLED_PLUGINS` 控制启停（逗号分隔）：
- **留空**：启用全部内置模块与 AI 插件。
- **排除模式**（前缀 `-`）：如 `IOT_ENABLED_PLUGINS=-knowledge,-notifications`，仅关闭指定插件，其余全部启用。
- **白名单模式**：如 `IOT_ENABLED_PLUGINS=sites,ai-diagnosis`，仅启用 `core`（必选）及列出的模块；对应模块下的子插件自动继承父模块启用状态（也可单独指定具体子插件 ID）。

### 内置模块 ID 与裁剪效果

| 模块 ID | 说明 | 前端菜单 | 关闭后的后端裁剪 |
|---|---|---|---|
| `core` | 设备、产品、协议包、规则、告警、权限（不可关闭） | `dashboard`, `alarms`, `devices`, `products`, `protocols`, `rules`, `access` | 始终启用 |
| `raw-ingest` | 原始报文归档/回放与模拟测试 | `raw`, `integration` | `/api/v1/raw-messages*`、`/api/v1/replays*`、`/api/v1/test-devices*` 返回 404 |
| `sites` | 单位、建筑与楼层点位 | `sites` | `/api/v1/sites*` 返回 404 |
| `notifications` | 告警通知与升级策略 | `notifications` | 不启动通知消费与重试任务，`/api/v1/notifications*` 返回 404 |
| `ai-diagnosis` | 云端 AI 告警原因归因与运维助手 | `ai`, `aiProviders` | `/api/v1/ai/*`（巡检除外）返回 404 |
| `ai-inspection` | 两段式智能巡检 | `inspection` | 不启动定时巡检调度，`/api/v1/ai/health-inspection*` 返回 404 |
| `knowledge` | 消防知识库 RAG（pgvector + pg_bigm） | `knowledge` | 不启动知识库向量索引任务，`/api/v1/knowledge*` 返回 404 |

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

操作员在告警核实提交 `rootCauseCategory` / `rootCauseDetail` 后，会自动进入 `verified_root_cause_memory` 供后续同类告警复用，并同步支持 CSV 导出。

### 2.2 两段式智能巡检插件（`InspectionChecker`）
第一段纯 Go/SQL 确定性全量扫描，第二段将全量分组统计（按严重度/产品/检查器）+ 高优先级样本送入云端 AI 归纳共性根因与整改清单：

- `offline_comm`：离线、疑似离线与超过 24 小时通信静默
- `sensor_stuck`：物模型量程越界与连续恒定读数死值/卡滞检测
- `degradation_trend`：低电量/低静压/高漏电及近 7 天劣化衰减趋势
- `alarm_noise`：近 30 天高频误报点位与超过 24 小时滞留活动告警

配置 `IOT_INSPECTION_SCHEDULE_INTERVAL=24h` 即可开启后台定时自动巡检（最小间隔 5 分钟）。

### 2.3 业务模块插件（`ModulePlugin`）
实现 `ID() / Name() / MenuIDs()` 并在 `internal/platformapp/app.go` 注册到 `a.plugins`，即可纳入 `/api/v1/capabilities` 与 `IOT_ENABLED_PLUGINS` 统一管理。
