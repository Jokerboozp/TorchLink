# FirePulse（烽哨）— 轻底座、可插拔物联网消防 AI 平台

FirePulse（烽哨）是一套面向消防与园区场景的**独立、轻底座、可插拔物联网消防 AI 平台**，一套系统完成**类 JetLinks 预编译协议包接入 → 监控规则告警 → 云端 AI 告警原因归因与两段式智能巡检**。

## 核心能力

| 能力域 | 说明 |
|---|---|
| **类 JetLinks Go 协议包接入** | 基于零依赖 [`pkg/protocolsdk`](pkg/protocolsdk) 编写协议、[`cmd/proto-pack`](cmd/proto-pack) 本地打包预编译 `.zip` 上传，自动校验 SHA256 与内置样例，支持常驻 Worker 池、自描述物模型/消防品类/故障码词典自动继承与版本一键回滚，内置标准 JSON 协议包与模板级 TCP/UDP 监听 |
| **云端 AI 告警原因归因** | 基于 CloudWeGo Eino 进程内运行；可插拔 `DiagnosisProvider` 并发采集协议故障码、历史人工核实真实根因记忆、烟感误报特征、消防水系统跨设备联动与电气火灾基线漂移证据，结合消防知识库 RAG 输出带证据的归因与处置建议，并将人工核实的真实根因沉淀复用 |
| **两段式智能巡检** | 第一段由可插拔 `InspectionChecker` 对全量设备执行确定性扫描（离线静默、传感器死值/越界、电池/水压/漏电 7 天劣化趋势、高频误报与滞留告警）；第二段将全量分组聚合结果交由云端 AI 归纳共性根因与整改清单，支持定时巡检、按单位/建筑筛选、近 10 次健康趋势切换、PDF 报告导出和隐患整改复查 |
| **双重可插拔与最小运行栈** | 默认只需 `PostgreSQL (pgvector + pg_bigm + PG Bus) + 单二进制 (+ 可选 EMQX / Embedding / protocol-runner)`；通过 `IOT_ENABLED_PLUGINS` 裁剪可选模块（前后端路由、后台任务与菜单按 `/api/v1/capabilities` 同步裁剪） |
| **视频监控与报警联动（可选）** | 内置 GB/T 28181 SIP 信令（支持国标设备注册、保活、目录同步与按需点播），同时支持 RTSP/RTMP 接入与可选 `ZLMediaKit`（`--profile video`）流媒体转发；提供多宫格实时监看、单位/建筑/设备级报警联动直播与抓拍留证 |
| **安全、双主题与运维排障** | 租户与用户级设备范围（`devicescope`）隔离、只读受控 AI 工具与 `/mcp` 端点、浅色 / 深色双主题一键切换，保留独立**原始报文**（含回放留痕与 7 天自动清理）与**模拟设备测试**菜单 |

## 功能预览

界面支持**浅色 / 深色双主题**一键切换，以下截图均采集自实际部署环境（浅色与深色模式交替展示）。

### 浅色 / 深色双主题对比（核心监控）

| 运行总览（浅色模式） | 运行总览（深色模式） |
|---|---|
| ![运行总览（浅色）](docs/images/dashboard.png) | ![运行总览（深色）](docs/images/dashboard-dark.png) |
| 汇总设备在线态势、近 7/30 天告警趋势、最新活动告警、风险等级与处置分布。 | 适配消防消控室大屏与夜间值守场景，支持一键切换浅色/深色主题。 |

| 平面监控（浅色模式） | 平面监控（深色模式） |
|---|---|
| ![平面监控（浅色）](docs/images/floorplan.png) | ![平面监控（深色）](docs/images/floorplan-dark.png) |
| 支持可折叠单位/建筑楼层导航、楼层消防平面图实时点位状态、告警一键定位与缩放排查。 | 深色模式下高亮异常与告警点位，快速锁定故障楼层与周边设备。 |

### 视频监控与报警联动

| 实时监看 · 四宫格 WebRTC（浅色模式） | 实时监看 · 四宫格 WebRTC（深色模式） |
|---|---|
| ![视频监控（浅色）](docs/images/cameras.png?v=2) | ![视频监控（深色）](docs/images/cameras-dark.png?v=2) |
| 支持单画面/四宫格/九宫格按需拉流与低延迟 WebRTC / WS-FLV 自动降级播放，支持主码流/子码流一键切换、静音与全屏监看。 | 启用 `--profile video`（ZLMediaKit）即可接入 GB/T 28181、RTSP、RTMP、HLS 与 HTTP-FLV 视频源，支持按单位/建筑筛选上墙。 |

| 摄像头台账与联动管理（浅色模式） | 国标 GB/T 28181 设备与 SIP 接入（深色模式） |
|---|---|
| ![摄像头台账与联动](docs/images/cameras-inventory.png?v=2) | ![国标 GB/T 28181 设备](docs/images/cameras-gb28181.png?v=2) |
| 统一维护摄像头台账、流地址加密脱敏存储、一键测流、实时预览与「精确设备 / 同楼层 / 同建筑」三级报警联动绑定。 | 内置 Go GB/T 28181 SIP 信令服务（UDP/TCP 5060），展示可一键复制的 SIP 注册参数，支持 NVR/IPC 登记、保活与目录通道自动同步。 |

**告警详情联动摄像头直播与抓拍存证（深色模式）**

![告警联动视频直播与抓拍存证](docs/images/alarm-camera-linkage.png?v=2)

告警触发后自动按「精确设备 → 同楼层 → 同建筑」匹配最多 4 路关联摄像头，在告警详情与全局告警弹窗中直接播放实时画面、多路切换并支持一键「抓拍存证」写入告警现场附件。

### 告警处置、通知与规则联动

| 告警中心（深色模式） | 告警通知（浅色模式） |
|---|---|
| ![告警中心](docs/images/alarms.png) | ![告警通知](docs/images/notifications.png) |
| 支持按等级/状态/根因筛选、同源故障聚合、核实结论沉淀、月报导出、联动视频查看与置顶「AI 研判质量统计」。 | 支持配置多渠道通知（Webhook、邮件等）与分级升级策略，按设备范围过滤接收人，确认后停止升级。 |

**告警规则与联动管控（浅色模式）**

![告警规则与联动管控](docs/images/rules.png)

纯可视化条件配置与自然语言规则草稿（默认禁用），支持 9 类现场管控与复盘联动动作（平面定位高亮、检修静默、停用设备、查询关联设备、自动 AI 归因、自动留存复盘证据包、下载时段日志等）。

### 智能巡检与隐患整改

| 智能巡检（深色模式） | 隐患整改（深色模式） |
|---|---|
| ![智能巡检](docs/images/inspection.png) | ![隐患整改](docs/images/hazards.png) |
| 第一段由可插拔巡检插件完成全量确定性扫描，第二段交由 AI 归纳共性根因并输出可下载巡检报告与近 10 次健康趋势。 | 承接巡检明细形成「待处理 → 处理中 → 已复查 → 已消除」整改闭环，支持查看结构化处理记录与时间线。 |

### 设备接入、模板与协议开发

| 设备管理（浅色模式） | 设备模板（深色模式） |
|---|---|
| ![设备管理](docs/images/devices.png) | ![设备模板](docs/images/products.png) |
| 支持独立设备、主设备（网关）与子设备统一登记、批量启用/停用、清晰状态徽章、标签检索与实时遥测查看。 | 支持绑定协议包自动继承物模型、多选批量启用/停用/删除，停用模板时提示并联动停用关联设备。 |

| 协议开发与发布（浅色模式） | 模拟设备测试（深色模式） |
|---|---|
| ![协议开发](docs/images/protocols.png) | ![模拟设备测试](docs/images/test-device.png) |
| 上传基于 `pkg/protocolsdk` 预编译的 Go 协议包（`.zip`），自动校验 SHA256 与内置样例，支持版本管理与一键回滚。 | 一键模拟设备上报遥测、告警、恢复与事件报文，支持协议包解析调试与告警闭环演练。 |

### 云端 AI 运维与消防知识库

| 智能助手（深色模式 · 内嵌 Eino 工作流） | 消防知识库（浅色模式 · PostgreSQL + pgvector） |
|---|---|
| ![智能助手](docs/images/ai-assistant.png) | ![知识库](docs/images/knowledge.png) |
| 基于只读受控工具查询设备、告警与趋势，支持拖拽调整历史会话与对话区宽度，辅助故障归因与运维决策，不自动控制设备。 | 支持上传消防排查手册与处置规范，基于 `pgvector + pg_bigm` 与本地 Embedding/Reranker 混合检索。 |

| 模型管理与运行用量（深色模式） | 原始报文与排障回放（浅色模式） |
|---|---|
| ![模型管理](docs/images/ai-providers.png) | ![原始报文](docs/images/raw-messages.png) |
| 紧凑统一配置 DeepSeek / OpenAI 兼容模型与 Embedding 服务，分页查看 AI 运行记录与 Token 用量。 | 保留设备上报原文与解析状态（最多保留 7 天自动清理），支持统一时段筛选、批量下载、回放与回放记录留痕。 |

### 消防空间与系统权限

| 单位建筑与点位管理（浅色模式） | 用户与权限管理（深色模式） |
|---|---|
| ![单位建筑](docs/images/sites.png) | ![用户与权限](docs/images/access.png) |
| 支持可折叠单位/建筑/楼层树形管理、批量导入、上传楼层平面图与可视化点位标注。 | 支持角色权限、用户级设备范围（`devicescope`）隔离、开放 API 密钥与 7 天审计日志追踪。 |

## 快速开始（本地开发）

```bash
# 1. 启动最小依赖（PostgreSQL + pgvector + pg_bigm）
bash scripts/setup-local.sh

# 2. 启动后端 API（在仓库根目录使用上一步生成的配置）
go run ./cmd/iot-platform --env-file .env.local

# 3. 启动前端开发服务（默认 http://localhost:5173，代理 API 至 8081）
cd iot_front && npm run dev
```

常用本地检查命令：

```bash
go build ./cmd/iot-platform ./cmd/proto-pack ./pkg/... ./internal/...
go test -count=1 ./pkg/... ./internal/plugin ./internal/core ./internal/httpapi
```

## 文档入口

- [协议包 SDK 开发指南](docs/PROTOCOL_SDK.md) — `pkg/protocolsdk` 接口、`cmd/proto-pack` 打包、3 步接入闭环与样例
- [插件扩展与能力裁剪指南](docs/PLUGINS.md) — `IOT_ENABLED_PLUGINS`、`ModulePlugin`、`DiagnosisProvider`、`InspectionChecker`
- [平台业务说明](docs/PLATFORM.md) — 空间点位、模板与主子设备、告警状态机、智能巡检、通知与权限边界
- [接口契约清单](docs/API.md) — 已注册 HTTP 路由快照
- [部署总览](docs/DEPLOYMENT.md) / [本地运行](docs/DEPLOY_LOCAL.md) / [离线部署](docs/DEPLOY_OFFLINE.md) / [运维手册](docs/OPERATIONS.md)
- [开发与测试指南](docs/DEVELOPMENT.md) / [设备接入说明](docs/INTEGRATION.md) / [安全说明](SECURITY.md)
