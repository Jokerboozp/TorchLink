# FirePulse（烽哨）— 轻底座、可插拔物联网消防 AI 平台

FirePulse（烽哨）是一套面向消防与园区场景的**独立、轻底座、可插拔物联网消防 AI 平台**，一套系统完成**类 JetLinks 预编译协议包接入 → 监控规则告警 → 云端 AI 告警原因归因与两段式智能巡检**。

## 核心能力

| 能力域 | 说明 |
|---|---|
| **类 JetLinks Go 协议包接入** | 基于零依赖 [`pkg/protocolsdk`](pkg/protocolsdk) 编写协议、[`cmd/proto-pack`](cmd/proto-pack) 本地打包预编译 `.zip` 上传，自动校验 SHA256 与内置样例，支持常驻 Worker 池、自描述物模型/消防品类/故障码词典自动继承与版本一键回滚，内置标准 JSON 协议包、GB/T 26875 / 消防 Modbus TCP 样例协议包及模板级 TCP/UDP 监听 |
| **云端 AI 告警原因归因** | 基于 CloudWeGo Eino 进程内运行；**7 类可插拔 `DiagnosisProvider`** 并发采集协议故障码、历史人工核实真实根因记忆、烟感误报特征、消防水系统跨设备联动、电气火灾基线漂移、同楼层/建筑空间风暴并发关联与**可选云端多模态现场图视觉复核（`supportsVision`）**，结合知识库 RAG 输出带证据的归因与处置建议，并将人工核实的真实根因沉淀复用 |
| **两段式智能巡检** | 第一段由可插拔 `InspectionChecker` 对全量设备执行确定性扫描（离线静默/频繁抖动、传感器死值/越界/跳变、电池/水压/漏电 7 天劣化趋势、高频误报与滞留告警）；第二段将全量分组聚合结果交由云端 AI 归纳共性根因与整改清单，支持固定时刻/周期定时巡检、按单位/建筑筛选、近 10 次健康趋势切换、PDF 报告导出和隐患整改复查闭环 |
| **消控室大屏、合规报表与多渠道触达** | 提供 `/wallboard` 沉浸式消控室值守态势指挥大屏（6 维核心 KPI、实时警情队列与 3 分钟 SLA 计时、暗夜蓝图平面态势/告警楼层快切/联动视频墙、焦点遥测与云端 AI 归因处置舱、7/30 天趋势图、SLA 半圆仪表盘与隐患闭环看板）；告警中心支持按月输出「消防接警 SLA 与合规运营报表」（JSON/CSV/PDF）；告警通知支持 Webhook、邮件、企微/钉钉/飞书（附抓拍链接）及**短信 / 语音外呼 HTTP 模板网关**；适配移动端现场卡片处置与后置摄像头直拍上传 |
| **视频监控与国标联动（可选）** | 内置 GB/T 28181 SIP 信令（注册、保活、目录同步、按需点播、**PTZ 8 方向/变焦云台控制**与 **`RecordInfo` 历史录像检索回放**），同时支持 RTSP/RTMP/HLS/HTTP-FLV 与可选 `ZLMediaKit`（`--profile video`）；支持多宫格 WebRTC/WS-FLV 监看、**楼层平面图摄像头标点与点击即播**、精确设备/同楼层/同建筑三级报警联动、规则自动抓拍（`CAPTURE_CAMERA_SNAPSHOT`）与告警触发 30 秒 MP4 短录像留证 |
| **双重可插拔与安全运维** | 默认只需 `PostgreSQL (pgvector + pg_bigm + PG Bus) + 单二进制 (+ 可选 EMQX / ZLMediaKit / Embedding / protocol-runner)`；通过 `IOT_ENABLED_PLUGINS` 动态裁剪前后端能力；强制租户与用户级设备范围（`devicescope`）隔离、只读受控 AI 工具与 `/mcp` 端点、浅色/深色双主题切换，保留独立**原始报文**（回放留痕与 7 天自动清理）与**模拟设备测试**菜单 |

## 功能预览

界面支持**浅色 / 深色双主题**一键切换，以下截图均采集自实际部署环境（浅色与深色模式交替展示）。

### 消控室值守态势大屏

**消控室全屏值守态势指挥大屏（`/wallboard` · 沉浸式深空 HUD 模式）**

![消控室值守态势大屏](docs/images/wallboard.png?v=2)

面向消控室 7×24 小时值守，采用无边框全视口沉浸布局，集中呈现 6 维核心运行指标、实时警情指挥队列（含接警计时与超 3 分钟 SLA 警示）、设备健康环与单位/品类排行、可交互暗夜蓝图平面态势（支持告警楼层快切、摄像头叠加即播、联动视频与值守多宫格切换）、底部焦点应急处置与云端 AI 告警归因/遥测快照舱、7/30 天告警趋势组合图、3 分钟接警 SLA 仪表盘、根因/误报排行与隐患整改闭环看板，支持按单位筛选、声光预警、自动聚焦、常态楼层轮巡与大屏内快捷核实闭环。

### 浅色 / 深色双主题对比（核心监控）

| 运行总览（浅色模式） | 运行总览（深色模式） |
|---|---|
| ![运行总览（浅色）](docs/images/dashboard.png) | ![运行总览（深色）](docs/images/dashboard-dark.png) |
| 汇总设备在线态势、近 7/30 天告警趋势、最新活动告警、风险等级与处置分布。 | 适配消防消控室大屏与夜间值守场景，支持一键切换浅色/深色主题。 |

| 平面监控（浅色模式） | 平面监控 · 叠加摄像头标点（深色模式） |
|---|---|
| ![平面监控（浅色）](docs/images/floorplan.png) | ![平面监控（深色）](docs/images/floorplan-dark.png?v=2) |
| 支持可折叠单位/建筑楼层导航、楼层消防平面图实时点位状态、告警一键定位与缩放排查。 | 支持在楼层平面图叠加蓝色摄像头标点图层与一键开关筛选，快速锁定故障楼层与周边视频视角。 |

### 视频监控、国标 PTZ 云台与报警联动

**楼层平面图点击即播与国标 GB/T 28181 PTZ 云台控制（深色模式）**

![平面图点击即播与国标 PTZ 云台控制](docs/images/floorplan-camera-ptz.png)

点击楼层平面图上的蓝色摄像头标点直接弹出实时 WebRTC/WS-FLV 视频窗口；国标 GB/T 28181 通道内置悬浮 PTZ 8 方向/停转/变焦云台控制与历史录像检索回放面板，移动端自动优先子码流。

| 实时监看 · 四宫格 WebRTC（浅色模式） | 实时监看 · 四宫格 WebRTC（深色模式） |
|---|---|
| ![视频监控（浅色）](docs/images/cameras.png?v=2) | ![视频监控（深色）](docs/images/cameras-dark.png?v=2) |
| 支持单画面/四宫格/九宫格按需拉流与低延迟 WebRTC / WS-FLV 自动降级播放，支持主码流/子码流一键切换、静音与全屏监看。 | 启用 `--profile video`（ZLMediaKit）即可接入 GB/T 28181、RTSP、RTMP、HLS 与 HTTP-FLV 视频源，支持按单位/建筑筛选上墙。 |

| 摄像头台账与联动管理（浅色模式） | 国标 GB/T 28181 设备与 SIP 接入（深色模式） |
|---|---|
| ![摄像头台账与联动](docs/images/cameras-inventory.png?v=2) | ![国标 GB/T 28181 设备](docs/images/cameras-gb28181.png?v=2) |
| 统一维护摄像头台账、流地址加密脱敏存储、一键测流、实时预览与「精确设备 / 同楼层 / 同建筑」三级报警联动绑定。 | 内置 Go GB/T 28181 SIP 信令服务（UDP/TCP 5060），展示可一键复制的 SIP 注册参数，支持 NVR/IPC 登记、保活、目录同步与录像查询。 |

**告警详情联动摄像头直播、抓拍存证与 30 秒短录像（深色模式）**

![告警联动视频直播与抓拍存证](docs/images/alarm-camera-linkage.png?v=2)

告警触发后自动按「精确设备 → 同楼层 → 同建筑」匹配最多 4 路关联摄像头，支持实时多路切换、一键抓拍写入现场附件、告警触发自动录制 30 秒 MP4 短录像及移动端后置摄像头直拍上传。

### 告警处置、消防合规 SLA 报表与多渠道通知

| 告警中心（深色模式） | 消防接警 SLA 与合规运营报表（浅色模式） |
|---|---|
| ![告警中心](docs/images/alarms.png) | ![消防接警 SLA 与合规运营报表](docs/images/alarms-compliance.png) |
| 支持按等级/状态/根因筛选、同源故障聚合、核实结论沉淀、云端多模态视觉复核标识、联动视频与「AI 研判质量统计」。 | 按月统计告警总数、3 分钟 / 5 分钟接警达标率、平均确认耗时、隐患整改闭环率、单位在线率排行与高频误报 Top 10，支持导出 CSV / 合规 PDF。 |

| 告警通知与升级策略（浅色模式） | 短信 / 语音外呼 HTTP 模板网关（浅色模式） |
|---|---|
| ![告警通知](docs/images/notifications.png) | ![短信与语音外呼 HTTP 模板网关](docs/images/notifications-sms.png) |
| 支持多渠道分级升级策略，按设备范围过滤接收人，确认后停止升级；群机器人通知自动附带最新现场抓拍链接。 | 支持自定义请求方法、Content-Type、AES-256-GCM 加密认证令牌与变量占位符请求体模板，对接通用短信/语音外呼 HTTP 网关并受 SSRF 白名单保护。 |

**告警规则与联动管控（浅色模式）**

![告警规则与联动管控](docs/images/rules.png)

纯可视化条件配置与自然语言规则草稿（默认禁用），支持 10 类现场管控与复盘联动动作（含**抓拍关联摄像头现场图**、平面定位高亮、检修静默、停用设备、查询关联设备、自动 AI 归因、自动留存复盘证据包等）。

### 智能巡检与隐患整改

| 智能巡检（深色模式） | 隐患整改（深色模式） |
|---|---|
| ![智能巡检](docs/images/inspection.png) | ![隐患整改](docs/images/hazards.png) |
| 第一段由可插拔巡检插件完成全量确定性扫描，第二段交由 AI 归纳共性根因并输出可下载巡检报告与近 10 次健康趋势。 | 承接巡检明细形成「待处理 → 处理中 → 已复查 → 已消除」整改闭环，适配移动端卡片流，支持查看结构化处理记录与时间线。 |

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

| 模型管理与云端多模态开关（深色模式） | 原始报文与排障回放（浅色模式） |
|---|---|
| ![模型管理](docs/images/ai-providers.png?v=2) | ![原始报文](docs/images/raw-messages.png) |
| 统一配置 DeepSeek / OpenAI 兼容模型与 Embedding 服务，支持按需启用「云端多模态视觉复核（Supports Vision）」开关并查看 AI 运行用量。 | 保留设备上报原文与解析状态（最多保留 7 天自动清理），支持统一时段筛选、批量下载、回放与回放记录留痕。 |

### 消防空间与系统权限

| 单位建筑与点位管理（浅色模式） | 用户与权限管理（深色模式） |
|---|---|
| ![单位建筑](docs/images/sites.png) | ![用户与权限](docs/images/access.png) |
| 支持可折叠单位/建筑/楼层树形管理、批量导入、上传楼层平面图与设备/摄像头可视化拖拽标点。 | 支持角色权限、用户级设备范围（`devicescope`）隔离、开放 API 密钥与 7 天审计日志追踪。 |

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
go build ./cmd/iot-platform ./cmd/proto-pack ./pkg/... ./internal/... ./examples/protocols/...
go test -count=1 ./pkg/... ./internal/plugin ./internal/core ./internal/cameras/... ./internal/httpapi ./examples/protocols/...
```

## 文档入口

- [协议包 SDK 开发指南](docs/PROTOCOL_SDK.md) — `pkg/protocolsdk` 接口、`cmd/proto-pack` 打包、3 步接入闭环与样例
- [插件扩展与能力裁剪指南](docs/PLUGINS.md) — `IOT_ENABLED_PLUGINS`、`ModulePlugin`、`DiagnosisProvider`、`InspectionChecker`
- [平台业务说明](docs/PLATFORM.md) — 空间点位、模板与主子设备、告警状态机、智能巡检、通知与权限边界
- [接口契约清单](docs/API.md) — 已注册 HTTP 路由快照
- [部署总览](docs/DEPLOYMENT.md) / [本地运行](docs/DEPLOY_LOCAL.md) / [离线部署](docs/DEPLOY_OFFLINE.md) / [运维手册](docs/OPERATIONS.md)
- [开发与测试指南](docs/DEVELOPMENT.md) / [设备接入说明](docs/INTEGRATION.md) / [安全说明](SECURITY.md)
