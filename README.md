# 炬联 TorchLink

<p align="center">
  <img src="docs/assets/torchlink-logo.png" alt="炬联 TorchLink Logo" width="600">
</p>

<p align="center"><strong>连接设备，感知安全。</strong></p>

面向消防与设备运维的独立 IoT 平台，后端为 Go API，管理端采用 Vue 3、Vite、Naive UI、vue-router、Pinia 和 TypeScript，支持本地开发、在线部署及离线交付。

## 平台能力

| 模块 | 当前能力与文档 |
| --- | --- |
| 运行总览 | 设备在线、连接与数据活跃状态，告警趋势、等级与处置分布；统计遵守设备授权范围。[统计口径](docs/DEVELOPMENT.md#首页统计) |
| 设备模板与设备管理 | 物模型与公共连接、首台设备验收、持久草稿、单台及批量登记、主子设备、凭据、连接诊断与命令回执。[设备接入](docs/INTEGRATION.md#设备接入) |
| 平台接入点 | HTTP / MQTT 标准上报，TCP / UDP 共享监听，主动 TCP 连接、Modbus 轮询及串口服务器接入。[接入配置](docs/INTEGRATION.md#tcp-与主子设备接入) |
| 协议开发 | Go 源码离线编译与样例校验、独立发布不可变版本；JSON / HEX 映射、报文与 Excel / CSV 点表生成。[协议开发](docs/INTEGRATION.md#go-协议) |
| 模拟设备测试 | 显式准备测试设备后发送正常、告警、恢复和事件样例。另有演示数据、GB26875 虚拟设备及负载工具。[测试入口](docs/DEVELOPMENT.md#设备接入回归) |
| 原始报文 | 多条件筛选、解析诊断、单条与批量下载；试运行、差异比较和重新投递回放。[筛选与回放](docs/DEVELOPMENT.md#原始报文筛选) |
| 告警中心与规则 | 设备主动告警、规则告警、部件状态、确认/恢复/关闭、实时提醒；钉钉/企业微信/飞书机器人、Webhook 与邮件逐级升级通知；点击“开始研判”或“重新研判”发起 AI 任务。支持触发与恢复条件、联动动作和人工审核的 AI 规则草稿。[业务流程](docs/PLATFORM.md#设备与告警) · [手动研判](docs/PLATFORM.md#告警手动研判) |
| 智能巡检 | 在线情况、上报时效和活动告警检查，后台进度、分页报告、AI 建议及 PDF 下载。[巡检报告](docs/PLATFORM.md#智能巡检与报告) |
| 智能助手 | 流式对话、运维报告、自定义聊天 Agent、会话记录和运行轨迹；通过 Harness 与受控 MCP 查询授权数据。[AI 功能](docs/PLATFORM.md#ai-与知识库) |
| 模型与 AI 工作流管理 | 统一模型配置、可选连接测试；查看当前租户运行/排队任务，手动刷新、逐条强制停止和停止审计，支持多 Harness 实例。[工作流管理](docs/PLATFORM.md#运行中的-ai-工作流) |
| 知识库 | PostgreSQL + pgvector 持久检索、随平台部署的本地向量服务（`bge-m3` Q4_K_M，amd64 / arm64，仅 CPU；可选 `reranker` 重排）、异步索引与自动重试、原子重建；按租户及 Agent / workflowId 隔离。[知识检索](docs/PLATFORM.md#ai-与知识库) |
| 摄像头映射与直播 | 摄像头资料、位置、设备关联、视频告警；ONVIF / RTSP / GB28181 接入，WebRTC / HLS 播放和可选转码。[摄像头](docs/PLATFORM.md#摄像头) |
| 运维中心 | 原生管理 Prometheus 指标、Loki 日志、Grafana 仪表盘、Alertmanager 告警、静默与通知；自动补齐内置仪表盘。[运维功能](docs/PLATFORM.md#运维中心) |
| 容量测试 | 页面预设、CLI 与多 Agent 发压，按当前权限准备测试设备，阶梯搜索、长稳、故障注入、ID 核对、续跑、报告及跨运行比较。[模块部署](docs/DEPLOYMENT.md#容量测试模块) · [容量验证](docs/DEVELOPMENT.md#容量验证) |
| 备份中心 | 每日设备数据备份，FULL 另含外部接入记录、知识库与 Harness Agent/会话；制品下载、SHA-256 校验及隔离恢复验证。[备份范围](docs/DEPLOYMENT.md#设备数据备份) |
| 用户与权限 | 租户、用户、角色、菜单/操作权限、角色继承与用户设备范围；服务端、实时通知和 AI 工具统一执行授权。[权限边界](docs/PLATFORM.md#权限与设备范围) |
| 消防管理 | 排班日历与换班审批、灭火器台账和巡检整改复核、消防站人员器材与出勤统计。[业务流程](docs/FIRE_SAFETY.md) |
| 外部数据接入 | 配置第三方推送、定时拉取与历史补拉，字段转换、编号关联、持久重试及告警证据。[接口管理](docs/EXTERNAL_DATA.md) |
| 对外开放接口 | 绑定平台用户的 API Key，按能力及设备范围查询/上报消息与告警、处置告警及智能问答。[开放 API](docs/INTEGRATION.md#开放接口) |
| 消息主题 | MQTT / Kafka 主题与数据查询一体配置，支持字段、条件、SQL、实时发送和定时快照，按外部账号授权订阅。[主题管理](docs/INTEGRATION.md#消息主题管理) |

典型流程：创建设备模板 → 选择现有协议或开发新版本 → 配置物模型与公共连接 → 首台真实设备联调验收 → 复用模板单台或批量登记。已运行模板先验证隔离的候选配置，再应用或恢复历史完整配置；步骤与状态见[设备接入](docs/INTEGRATION.md#设备接入)。普通用户需分配设备范围，主设备与子设备分别授权。

## 快速运行

首次准备按 [本地运行](docs/DEPLOY_LOCAL.md#本地运行) 执行 `scripts/setup-local.sh`（Linux / macOS）或 `.ps1`（Windows）；依赖放在 OrbStack 时使用 [虚拟机调试步骤](docs/DEPLOY_LOCAL.md#orbstack-虚拟机本地调试)。Go、Node.js 版本分别以 `go.mod`、`iot_front/package.json` 为准。

准备完成后，从仓库根目录在三个独立终端启动：

```bash
go run ./cmd/iot-platform --env-file .env.local
npm --prefix iot_front run dev
go run ./cmd/backup-service --env-file .env.local
```

访问 `http://localhost:5173`。平台登录、MQTT/Kafka 等基础服务工具连接与外部对接授权使用不同用途的凭据，见 [工具连接账号](docs/DEPLOYMENT.md#工具连接账号)；IDE 调试、端口与停止命令见 [部署指南](docs/DEPLOYMENT.md)。

对话模型在“模型管理”配置密钥，未配置时可先使用设备业务；知识库向量服务随平台部署（重排服务按需启用），无需密钥。离线包默认内置向量模型（可追加 `--with-reranker`），对话推理仍通过外部 API，见 [AI 配置](docs/DEPLOYMENT.md#ai-与工作流)。单机轻量环境可在部署或打包命令追加 `--minimal`，仅运行 PostgreSQL、EMQX、应用/Harness、向量与备份服务。本地容量模块随源码 API 启停，入口为“运维中心 → 容量测试”，见 [本地容量模块](docs/DEVELOPMENT.md#容量测试模块)。

| 环境 | 配置与操作入口 |
| --- | --- |
| 本地开发 | `compose.local.yaml`、`.env.local`、`scripts/setup-local.*` |
| 在线部署 | `compose.yaml`、`.env.online`、`scripts/deploy-online.*`；见 [部署维护](docs/DEPLOYMENT.md) |
| 离线交付 | `scripts/package-offline.*` 默认输出完整 `.tar`、SHA256 校验文件及目录；解包后运行 `scripts/deploy-offline.*`，配置为包内 `.env.offline`；见 [离线部署](docs/DEPLOY_OFFLINE.md#离线部署) |
| 多机集群 | `scripts/cluster-up.*` 向导，或按清单渲染、分阶段部署与升级；见 [集群部署](docs/DEPLOY_CLUSTER.md#集群部署) |

脚本统一使用 `.sh`（Linux / macOS）和 `.ps1`（Windows PowerShell）入口。直播与容量模块的默认部署行为、关闭及重新启用方式分别见 [摄像头部署](docs/DEPLOYMENT.md#摄像头部署) 和 [容量测试模块](docs/DEPLOYMENT.md#容量测试模块)。

## 目录与架构

| 目录 | 内容 |
| --- | --- |
| `cmd/` | API、独立接入网关、GB26875 专用网关与虚拟设备、备份、负载与容量测试/检查、Harness 模拟、集群渲染/初始化/SSH、ClickHouse 迁移与死信恢复入口 |
| `internal/` | 业务与授权、消防管理、协议运行时、AI/MCP、视频、存储、运维、容量编排和集群清单实现及回归测试 |
| `iot_front/` | Vue 管理端：页面（`src/views/`）、公共组件、路由（`src/router/`）、Pinia 仓库（`src/stores/`）、接口类型（`src/types/`）与前端行为测试 |
| `protocol-packages/gb26875-dahua/` | 完整 Go 协议 module 示例 |
| `dev/` | 六个独立消防协议包源码与样例测试，见 [协议包说明](docs/INTEGRATION.md#内置协议示例) |
| `scripts/` | 环境准备、部署、打包、演示数据与部署冒烟测试 |
| `deploy/`、`ops/` | DeepSeek Harness、容器与监控配置 |
| `.github/workflows/offline-bundle.yml` | Linux amd64 离线包构建、校验和公开 Release |
| `docs/` | 当前开发、接入和运维指南，见 [文档索引](#文档入口) |

```mermaid
flowchart LR
  D[设备 / 第三方系统] -->|MQTT · HTTP · TCP/UDP · Modbus| G[接入网关]
  G --> A[原文归档 / 幂等索引]
  A --> Q[(内部队列 Kafka)]
  Q --> P[解析 Parser]
  P -->|StandardMessage| S[(PostgreSQL / ClickHouse)]
  P --> R[规则 / 告警]
  R --> N[告警通知]
  R --> T[对外消息主题]
  S --> API[平台 API]
  R --> API
  API --> W[管理端 Web]
  API --> H[Harness AI 工作流]
  H -->|MCP 只读工具| API
```

PostgreSQL 保存业务数据和索引，ClickHouse 按配置承载原文及遥测；Redis 提供缓存，Kafka / Redpanda 承载内部消息，EMQX 负责 MQTT。RustFS 保存知识原件和备份制品，外部 API 提供对话与推理，随平台部署的 embedding / reranker 服务提供向量计算与重排；PostgreSQL + pgvector 提供持久知识检索，Harness 保留自定义 Agent 与业务工作流。

默认 `combined` 进程可拆分为 `api`、`gateway`、`parser`、`processor`、`jobs`，按角色分配资源；集群工具校验故障域、端口和连接预算，生成各节点配置并部署。默认 Compose 为单节点，集群示例也有单实例组件，具体见 [进程职责](docs/DEPLOY_CLUSTER.md#进程职责) 与 [高可用边界](docs/DEPLOY_CLUSTER.md#高可用边界)。工具可用不代表目标集群已经通过容量或故障切换验收。

原文先归档再解析，只有成功解析的数据才对外发布结果。Go Worker 以服务账户权限运行，协议源码应来自可信开发者；AI 规则草稿默认禁用，确认后启用。设备数据导出不替代数据库、配置及凭据备份。

## 开发检查

```bash
# 仓库根目录
go test ./cmd/... ./internal/... ./deploy/toolaccounts

# 独立协议 module（根 module 的测试不会覆盖它们）
cd protocol-packages/gb26875-dahua
go test ./...
```

前端在 `iot_front` 中运行 `npm run lint`、`npm test` 和 `npm run build`（构建前执行 `vue-tsc` 类型检查）；`dev/` 下各协议包需分别运行 `go test ./...`。部署和扩展检查入口见 [开发与测试](docs/DEVELOPMENT.md)。测试与模拟器验证不能替代真实设备和目标环境验收。

协作约定见 [AGENTS.md](AGENTS.md)，专项回归和真实依赖测试条件见 [开发与测试](docs/DEVELOPMENT.md#源码与开发检查)。

## 文档入口

操作细节集中在以下指南，源码目录和测试入口在对应章节维护。

| 指南 | 内容 |
| --- | --- |
| [部署总览](docs/DEPLOYMENT.md) | 本机/虚拟机、在线/离线、集群与角色拆分的分页入口，以及端口、模块开关、迁移、维护和备份 |
| [开发与测试](docs/DEVELOPMENT.md) | 源码与脚本入口、CI 与夜间集成、前端约定、查询契约、回归、演示工具、容量测试与目标环境验收 |
| [运维手册](docs/OPERATIONS.md) | 部署组合与最小生产组合、升级与回滚、故障切换、恢复、平台告警处置 |
| [外部数据接入](docs/EXTERNAL_DATA.md) | 外部系统、推送/拉取、字段映射、编号对应、去重恢复、任务与权限 |
| [设备接入与协议](docs/INTEGRATION.md) | 模板准备与验收、草稿与批量登记、配置更新和回滚、HTTP/MQTT、TCP/Modbus、协议开发、消息主题与开放 API |
| [平台功能与边界](docs/PLATFORM.md) | 设备与告警、消防管理入口、用户权限、AI/知识库、巡检报告、运维中心、摄像头直播与视频事件 |
| [消防管理](docs/FIRE_SAFETY.md) | 排班与换班审批、灭火器巡检整改、消防站出勤、接口权限与持久化 |
| [接口清单](docs/API.md) | 由路由生成的全部 HTTP 接口，按资源分组，标注所属菜单与单独授权的操作 |
| [变更记录](CHANGELOG.md) | 每个发布版本的主要变化 |

参与开发见 [CONTRIBUTING.md](CONTRIBUTING.md)，安全问题按 [SECURITY.md](SECURITY.md) 私密报告。本软件按 MIT 许可证开源，许可见 [LICENSE](LICENSE)。
