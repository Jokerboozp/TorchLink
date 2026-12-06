# TorchLink 全项目诊断与测试报告

日期：2026-12-06（Asia/Shanghai）。本次依据 `diagnosing-bugs` 执行：先获得失败信号，再缩小范围、验证假设，最后保存修复前后证据。

**结论：基础测试和真实存储业务主链路可运行，但目前不能判定全流程验收通过。** 已确认两个产品/部署问题，以及 Compose 版本识别、nginx 冒烟和浏览器夹具问题。部分浏览器流程仍失败，完整 Compose 部署因镜像下载停滞未完成，真实模型、真实设备和视频现场链路未验收。

本次只在仓库新增报告、测试数据和诊断候选补丁，**未把候选修复应用到本机业务源码**。补丁在新建虚拟机副本中验证；未提交、推送或发布。

## 1. 测试对象与环境

| 项目 | 本次事实 |
|---|---|
| 主仓库 | `e48470f8a4fb9a1d2601ceb03a8b937bd0c1458c` |
| 初始工作区 | 开始时为 `673666d8` 加 25 项已有修改；过程中这些修改由其他工作提交为上述版本。哈希核对确认测试快照与该版本源文件一致，随后 VM 才有诊断修改 |
| Harness 独立仓库 | `fb2c4b9e698e30edb738bca4cf0618587db7d203` |
| 新建 OrbStack VM | `torchlink-audit-20261206`，Ubuntu 24.04 ARM64，8 CPU；申请 16 GiB，实际可见约 7.8 GiB 内存，swap 约 8.8 GiB |
| 工具 | Go 1.26.11、Node 24.23.0、npm 11.21.3、Docker 29.1.3、Chromium 159.0.8154.6 |
| 真实服务 | PostgreSQL 17 + pgvector 0.8.1、ClickHouse 25.7、Redis 7.4、EMQX 5.8.8、RustFS 1.0.1（备份源/恢复目标两套） |
| 执行位置 | `/opt/torchlink-audit/repo`；结果 `/opt/torchlink-audit/results`；独立诊断 `/opt/torchlink-audit/diagnostics` |
| 宿主机边界 | 未在 macOS 安装测试依赖或部署项目服务。宿主机仅用于源码读取、已有缓存/镜像复制、Git 核对及保存报告 |

前端、API、备份服务、测试浏览器、依赖容器全部运行在 VM。业务 HTTP 测试使用真实 PostgreSQL 持久队列和原文存储；AI 使用明确的 Harness mock 和确定性 Embedding fixture。没有将 fixture 成功等同于真实 AI 效果。

报告展示工具的例外说明：T3 的 HTML 图表预检调用返回“正在下载其自带 headless browser”，没有返回下载位置或预检截图。我没有重试该预检，也没有使用该浏览器执行项目测试；图表随后作为静态 HTML 展示。该自动下载不在本次可控的 VM 部署脚本内，因此不能将“项目依赖全部在 VM”扩大表述为整个桌面应用绝无额外下载。

## 2. 测试数据与统计口径

Go 用例统计采用**叶测试**：一个带子测试的父节点不再次计数；同一用例在不同轮次执行不累计为新增覆盖。`skip` 单列。下表不是“全部通过”的合计。

| 检查 | 结果 | 耗时（秒） | 说明 |
|---|---:|---:|---|
| 后端基础全量 | 1,285 通过 / 111 跳过 | 146.562 | `./cmd/... ./internal/... ./deploy/toolaccounts`，语句覆盖率 55.5% |
| 后端真实 PG/CH/Redis 全量 | 1,402 通过 / 31 跳过 | 143.036 | 语句覆盖率 61.1%；此轮包含容量快照候选修复，不能替代未修复基线结果 |
| **还原容量源码后的最终真实依赖全量** | **1,413 通过 / 21 跳过** | **139.915** | 加入真实 EMQX、RustFS、PG 工具；**语句覆盖率 61.6%（36,630 / 59,440）**；未启用 race，不能推翻 F02 的 race 复现 |
| 重点后端 `-race` 基线 | 968 通过 / 1 失败 / 108 跳过 | 200.826 | 容量清理快照不一致；没有 `DATA RACE` 报警，属于逻辑时序问题 |
| 容量修复后的相关包 `-race` | 294 通过 / 15 跳过 | 153.874 | `internal/capacity`、`internal/httpapi` |
| 独立协议 modules | 46 通过 | 11.543 | `protocol-packages/gb26875-dahua` 与 `dev/*/`，不是根 module 的重复执行 |
| 前端单元测试 | 275 通过 | 1.452 | npm test |
| 前端 lint / format / build | 全部通过 | build 8.630 | build 包含类型检查 |
| Harness 单元测试 | 26 通过 | 0.365 | 无真实模型推理 |
| Python 发布/公开包脚本 | 7 通过 | 见数据文件 | public-bundle 4 项，release-version 3 项 |
| Demo 单元测试 | 4 通过 / 1 跳过 | 见数据文件 | 不等于 demo 全业务验收 |
| 真实 Redis 集成 | 8 通过 | 1.812 | 包含共享限流 |
| 真实 EMQX 集成 | 16 通过 / 3 跳过 | 2.828 | JWT、ACL、订阅授权等 |
| 真实 RustFS 往返 | 1 通过 | 0.613 | 上传/读取核对 |
| 数据库及 FULL 恢复演练 | 2 通过 | 2.246 | 真实 PG 和双 RustFS；FULL 中 CH 导出和 Harness 快照为 fixture |
| UI 布局浏览器检查 | 15 页面、22 弹层通过 | 82.375 | 桌面及手机宽度，含滚动/溢出检查；使用 UI fixture |
| API + 浏览器基线 | 2 叶用例通过 / 5 失败 | 137.847 | 不把非浏览器子用例混称为浏览器流程通过 |
| Vite → API 业务冒烟 | 通过 | 2.362 | 见下一节 |
| 300 条多设备上报核对 | 通过 | 2.096 | 每条等到 PARSED 并核对序号 |
| API 重启后持久化核对 | 300/300 通过 | 0.277 | 重新登录，逐条读取原文和解析值 |

原始轮次命令、时间、退出码见 [test-runs.json](test-runs.json)。其中包含环境准备失败和诊断红测试，不能直接按退出码计算产品缺陷数。最终基线复核另见 [final-backend.json](final-backend.json) 和 [final-cases.json](final-cases.json)。

最终 21 个 skip 中包括已单独执行的 FULL 恢复、已单独尝试的浏览器流程和一个仅由子进程调用的 helper，不全是未测业务；Kafka、安全容器、活跃 Harness、真实邮件等缺口仍保留。精确名单见 final-backend.json。

## 3. 已走通的业务流程

通过真实 Vite 代理和 API：未登录访问拒绝 → 登录 → 12 个页面数据接口 → 接入预检 → 创建产品/设备 → 平台设备凭据上报 → PostgreSQL 持久队列消费 → 原文归档 → 解析结果核对 → 原文下载 → 重复幂等 → 相同 ID 不同内容拒绝且不覆盖原数据 → 设备状态和属性历史 → 规则匹配告警 → 确认 → 关闭 → 原文 DRY_RUN 回放完成。

业务冒烟结束停用了它创建的规则和设备凭据，保留业务记录。测试设备为 `local-check-1796561730601`。负载测试的设备凭据也已停用。

数据库备份演练运行真实 `pg_dump` / `pg_restore`，恢复到隔离数据库，检查数据内容，并验证禁止覆盖源数据库。FULL / 日备份演练核对了知识表、向量、一个知识原件和两个 Agent/会话文件；ClickHouse 和 Harness 的这部分数据来自受控 fixture。

### 短时负载数据

每个场景为 10 台新建虚拟设备、100 条小型 JSON 属性报文；直接访问 VM loopback API。每台仅 10 条，遵守默认单设备 20 条/秒限制。无预热、每档只测一轮，不能推导持续吞吐或容量上限。当时 VM 还有后台镜像下载活动。

| HTTP 并发 | 发送 / 接收 / 已解析 | 错配 / 请求失败 | 接收速率（条/秒） | P50 / P95 / P99（毫秒） | 全部核对耗时（秒） |
|---:|---:|---:|---:|---:|---:|
| 1 | 100 / 100 / 100 | 0 / 0 | 145.52 | 5.857 / 12.752 / 16.454 | 0.737 |
| 10 | 100 / 100 / 100 | 0 / 0 | 284.35 | 34.320 / 45.281 / 51.819 | 0.456 |
| 25 | 100 / 100 / 100 | 0 / 0 | 267.11 | 85.767 / 121.000 / 131.367 | 0.413 |

延迟是 HTTP 接收响应延迟；“全部核对耗时”包含轮询确认，但不是每条报文的端到端延迟分布。随后重启 API，300 条原文仍为 PARSED，序号全部一致。[逐场景数据](http-load.json)、[图表](measurements.html)。

## 4. 确认的问题

### F01 · 高：最小部署生成不可启动的 Kafka 配置

- 位置：`scripts/setup-local.sh:243`、`scripts/setup-local.ps1:156`；校验在 `internal/config/kafka.go:29`。
- 触发：从空环境文件运行 `setup-local.sh --minimal --skip-code-deps`。
- 现象：脚本写入 Kafka 管理用户名/密码，关闭模块时只清空 Brokers 和 Admin URL；`Config.Validate()` 报 `IOT_KAFKA_ADMIN_URL, IOT_KAFKA_ADMIN_USERNAME and IOT_KAFKA_ADMIN_PASSWORD must be configured together`。
- 竞争假设：关闭分支遗漏凭据、进程环境覆盖、校验本身误判。使用新 env 和独立进程复现；仅清除文件中的两项管理凭据即通过，定位到生成分支。
- 红绿证据：`minimal-config-validation` 失败；只修正两字段后通过；修正脚本再重新生成空环境，`minimal-config-fixed-generate`、`minimal-config-fixed-validate` 均通过。
- 本次生成环节模拟 Docker/HTTP，随后执行真实 Go 配置加载与校验；不是成功部署整套服务。PowerShell 同形问题由源码确认，未运行 PowerShell。
- 候选：[minimal-kafka-fix.patch](patches/minimal-kafka-fix.patch)。应同步修复 Bash/PowerShell，保留开启模块时补齐配置的逻辑。

### F02 · 中：容量清理列表和顶层状态不是同一快照

- 位置：`internal/capacity/serve.go:535`；回归入口 `internal/httpapi/ops_test.go` 的 `TestCapacityCleanupThroughPlatformAndController`。
- 触发：清理操作结束时请求运行列表。先读取文件列表，再读取内存清理状态，中间可发生清理完成。
- 现象：同一响应中行 `cleaning:true`、`total:1`，但顶层 `cleaningRunId:""`。调用方可认为清理已结束，却看到残留的旧条目。
- 最小命令：`GOMAXPROCS=4 go test -race -count=20 -run '^TestCapacityCleanupThroughPlatformAndController$' -v ./internal/httpapi`。
- 红绿证据：原实现 **20 次中 17 次失败、3 次通过**；候选修复后 20/20 通过，相关两包 race 回归通过。
- 候选：[capacity-snapshot-fix.patch](patches/capacity-snapshot-fix.patch)。读取前后状态变化则重读，证明快照问题。合入前建议使用单调递增的生命周期版本或统一快照，避免仅比较字符串可能遇到的 ABA 状态变化；此处交付的是诊断候选，不是已发布修复。

### F03 · 中：Compose 版本解析拒绝合法发行版后缀

- 位置：`scripts/lib/docker-bootstrap.sh:17`。
- 触发：Ubuntu Compose `2.40.3+ds1-0ubuntu1~24.04.1`。
- 现象：只移除 `-` 后缀，patch 剩下 `3+ds1`，数值校验拒绝。新 VM 实际因此重新下载了旧版 2.27.3。
- 红绿证据：纯 `2.40.3` 通过、带 `+ds1` 失败；同时去除 `-` 和 `+` 后缀后，四个支持版本通过、两个低版本继续拒绝。
- 候选：[compose-version-fix.patch](patches/compose-version-fix.patch)。另发现 bootstrap smoke 在已安装 Docker 的机器上会受真实 systemd 文件影响，测试 mock 边界应补全。

### F04 · 中：nginx 路由冒烟与现配置失配

- 位置：`scripts/tests/nginx-protocol-routing-smoke.mjs` 与 `iot_front/nginx.conf`。
- 原脚本未准备新增的 `maps.conf` / `listen.conf` / security include，仍替换旧固定上游；原样运行首先报缺少 include。补齐 include 后，非 root 测试的上传临时目录权限又导致 13 MiB 上传失败。
- 候选补齐临时 include、替换当前上游占位符、使用独立 body/proxy 临时目录后，GET、POST、query、鉴权、路径和大上传检查通过（0.274 秒）。
- 这是**验收脚本失效**，不能据此声称生产 nginx 已故障。候选：[nginx-smoke-fix.patch](patches/nginx-smoke-fix.patch)。

### F05 · 中：浏览器测试夹具落后于当前认证和页面

| 流程 | 已定位原因/后续现象 | 当前结论 |
|---|---|---|
| OnboardingBrowser | 内置管理员 fixture token 缺 session version；随后精确查找旧按钮“我已保存”，当前为“我已保存，隐藏密钥” | 两处夹具更新后完整流程通过 |
| DeviceOnboardingBrowser | 同样的 token/按钮问题；更新后在 `resume instance draft` 超时 | 后续原因未定，仍未通过 |
| Protocol actions | 登录只填写密码，未填写用户名 | 补充用户名后通过 |
| AI workflow runs | 同样缺用户名；补齐后仍寻找当前模型页没有的 `.workflow-runs` | 测试结构陈旧，停止/历史流程未验收 |
| DeviceConnectionBrowser | 直接修改 localStorage 切换 viewer，仍观察到凭据修改入口 | fixture 还保留 admin 启动钩子和权限缓存；未证明后端越权，仍未通过 |
| Go functions / TCP parent-child 浏览器部分 | 页面条件超时 | 非浏览器协议链路通过不替代浏览器验收 |

这些结果要求维护测试夹具和继续定位失败，不能笼统算成全部产品 bug，也不能全部忽略为脚本问题。诊断改动留在 VM，未把尚未通过的夹具补丁合入仓库。

## 5. 精简与性能建议

1. **先统一配置生成的关闭分支契约。** Bash/PowerShell 中重复维护开关和成组字段，F01 已显示实际漂移。可复用一份字段分组/清空规则，并用“生成配置 → `Config.Validate`”契约测试覆盖 minimal 与各组件 off；不需要迁移部署架构。
2. **统一浏览器会话初始化。** 复用真实登录和注销操作，或集中管理带版本的测试 token；不要在多个脚本分别注入 localStorage、残留启动钩子和权限缓存。将 token、选择器失败与业务断言失败分开输出。
3. **保留覆盖缺口对应的测试。** 加真实 PG/CH/Redis 后语句覆盖率由 55.5% 到 61.1%，新增触达真实存储路径。不能为让测试变绿删除权限、恢复、并发和持久化回归。
4. **前端优先按路由测加载，再决定拆包。** 当前 build 中 naive-base 420.89 kB（gzip 130.17）、naive 324.91（82.47）、mqtt 331.64（99.22）、hls 359.30（114.23）。这些是构建块大小，不代表全部首屏加载，也没有证据表明这些依赖无用。对仅用于 MQTT/视频页面的依赖继续检查懒加载收益，避免无依据删除。
5. **容量优化需持续采样。** 当前短样本从并发 10 到 25 吞吐未增加且 P95 上升，可作为后续定位线索；应在无后台下载的独立环境测持续 5–15 分钟、队列 lag、CPU、数据库等待和端到端延迟，再确定工作池或存储批量参数。本次未把这个趋势认定为性能回归。

## 6. 依赖检查

- `npm audit --omit=dev`：1 高、1 中。mqtt 的 Node 传递依赖 `ws@8.21.3` 命中 [GHSA-37g9-w4hg-h9qr](https://github.com/advisories/GHSA-37g9-w4hg-h9qr)，修复版 8.23.0；`socks → ip-address@10.5.0` 命中公告，最新门槛见 [GHSA-rxp7-6hxx-x8q5](https://github.com/advisories/GHSA-rxp7-6hxx-x8q5)（10.7.4）。当前浏览器使用 mqtt 的 ESM 产物，尚未证明这些 Node 路径在前端运行时可触达。建议有针对性更新锁文件并回归 MQTT，不将审计等级直接当成平台可利用漏洞。
- 根 module `govulncheck@v1.8.0` 退出 0，无调用可达漏洞；存在 mcp-go v1.1.1 的 GO-2026-6911 模块级命中，trace 未给出可达包/符号。该告警涉及客户端重定向路径，不能自动推定服务端 MCP 接口受影响。独立协议 modules 未另跑漏洞扫描。

## 7. 环境失败、未完成项与结论边界

- 初次 npm 依赖未装齐导致前端文件加载失败，安装完成后 275 项通过；macOS 归档带入 `._*.json` 导致 Harness fixture 加载失败，清除 VM 副本的 AppleDouble 文件后 26 项通过。这两项不计产品缺陷。
- 初次 ClickHouse 集成在服务 ready 前启动而失败；等待就绪后的真实存储全量通过。初次负载脚本单设备过快，触发默认限流，随后改成每场景 10 台设备；不能把初次拒绝计为吞吐丢失。
- **完整 Compose 部署未完成。** 实际运行约 44 分钟后，镜像层 `be43f8fd9dba` 在多次观察中停留 36.7/49.1 MB，停止该次下载；已单独成功构建项目 PostgreSQL 镜像。未完成真实 Harness/embedding/运维组件整套启动及 readiness，不能称完整安装通过。
- 未完成：真实 Kafka 安全监听器联调、真实模型推理/向量模型检索、protocol-runner 容器隔离验收、活跃 Harness 快照、视频媒体与真实摄像头/GB28181、真实消防硬件、多节点故障转移、长时间容量极限测试、Windows/PowerShell 运行、离线安装与升级回滚。
- 无真实设备和生产凭据的测试未尝试连接外部生产系统。单元测试、内存 fixture、真实服务联调、真实设备验收是不同证据层级。

## 8. 复查与保留环境

本次 VM 和测试数据卷保留，未删除已有宿主机环境。凭据只在 VM 私有 env 文件中，报告不包含密码、token、连接串。原始日志保留在 VM，不建议未脱敏直接对外发送。

进入新 VM（宿主机执行）：

```sh
orb -m torchlink-audit-20261206 bash
cd /opt/torchlink-audit/repo
```

重跑真实依赖后端测试（VM 内）：

```sh
set -a
source /opt/torchlink-audit/ci.env
source /opt/torchlink-audit/mqtt-ci.env
source /opt/torchlink-audit/backup-ci.env
IOT_BACKUP_FULL_RESTORE_TEST=0
IOT_TEST_PG_TOOLS_DIR=/opt/torchlink-audit/pg-tools
set +a
GOMAXPROCS=4 go test -p 2 -count=1 ./cmd/... ./internal/... ./deploy/toolaccounts
```

候选补丁只供审阅，不要一次性盲目应用。VM 中容量源码已还原为基线用于最终复核；部署脚本和部分浏览器夹具仍为诊断版，具体差异见补丁及 VM originals 目录。停止整台测试 VM 可在宿主机执行 `orb stop torchlink-audit-20261206`；该操作保留磁盘和测试记录。
