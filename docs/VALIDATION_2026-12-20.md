# TorchLink 流程验证记录

基线为 991e1769 的工作树，保留原有 upstream/，未导入宿主机运行数据。2026 年 12 月 19 日至 20 日在 OrbStack 隔离虚拟机 torchlink-qa、Ubuntu 24.04 arm64 实施。文中的任务名可对应运行记录。除特别说明外，联调使用虚拟机内独立合成租户数据、真实 API 进程和本地部署的服务。UI 为 Linux Chromium，窄屏采用视口模拟。

## 部署、启动、存储

| 检查 | 复现与验证内容 | 运行记录 |
| --- | --- | --- |
| Compose 与依赖初始化 | Docker 默认 nofile 1024 时第 18 个主题被拒，重复三次。设置 65536 后建齐 21 个主题、252 个分区。去掉已退役的 AI 侧车探针，核实本地实际服务健康端点。 | rp-init-green、deploy-health-real |
| 配置与打包 | Bash、PowerShell 使用真实 Compose 解析和模拟 Docker、HTTP 校验成功、失败路径。公共包裁剪、版本与 openEuler 初始化脚本，Nginx 路由及非 root 数据卷，Prometheus 配置与 39 条规则。 | smoke-sh-green、smoke-ps-green、bundle-py、bundle-ps、version-py、openeuler、openeuler-ps、nginx-route、api-vol、prom-config、prom-rules |
| 消息中间件 | 修复运行冒烟未使用 Kafka SASL。受保护和明文监听分别通过。冷启动组协调器暂不可用时有界重试，修复前 5 次中 3 次失败，修复后 6 次冷启动通过。 | runtime-green、runtime-plain、kafka-dual、lag-fixed-1 至 6 |
| 业务烟测和协议 | 真实 PostgreSQL、Redis、RustFS、ClickHouse、MQTT、Redpanda，独立容器化协议运行器与分进程验证。Go 协议样本、HTTP、MQTT、TCP、UDP、主子设备、应答、原文、解析及规则告警。同前缀两次执行，跳过外部模型调用，另测关闭套接字选项。 | smoke-business、nightly-1、demo3-a、demo3-b、demo4-skip |
| 备份校验 | FULL、DEVICE_DAILY、DATABASE 分别创建、轮询、校验和下载 7、3、4 个制品，逐件核对 SHA。清单缺失、对象不符不能成功，任务会结束。浏览器验证筛选、下载、取消、确认、进行中按钮状态和再次操作。 | backup-c、backup-race、backup-ui-green |
| 恢复 | 隔离目标库恢复 FULL 的 124 条原始和 221 条处理后记录。当日以前的日备份样本为空。新旧 DATABASE 清单均还原 91 张公共表含 5 个分区父表。88 张行数完全相同，另 3 张审计及备份任务相关表在快照后继续写入。单独演练知识与 Agent 数据、向量检索和原件读回。 | backup-c、dbcmp-1、dr-combined |
| ClickHouse | 独立核对原生备份中 97 条遥测和 103 条原文。DATABASE 的平台自动恢复范围仅 PostgreSQL。 | ch-backup |

## 用户操作与业务场景

| 检查 | 实际验证 | 运行记录 |
| --- | --- | --- |
| 路由和响应式布局 | 1440 和 390 像素宽，逐一进入 29 个可见菜单，窄屏刷新，检查页面异常和文档溢出。另测旧地址跳转，慢加载、加载失败、重试、前进与后退。组件预览另覆盖 16 页及 22 个弹层。 | pages3、page-load-green、final-browser-naive-pages |
| 权限和设备范围 | 管理员与普通用户，菜单与操作、主子设备分别授权、按单位授权，设备迁移后权限随点位变化，历史告警位置保持快照，CSV 首次导入、更新和无效行回滚，PNG 平面图读回与坐标。 | access-browser、device-scope-browser、site-real |
| 消防 | 13 组模拟业务流程，人员与消防站、器材占用、排班冲突、并发版本冲突、跨日换班、自审批拦截、巡检取消与整改驳回重提、出勤归队。 | fire1 |
| 第三方数据 | 推送、拉取、手工接收和测试，绑定缺失、补齐后重试、密钥轮换、去重、503 后恢复、历史保护。只允许一次失败时，异步等待不会扣除失败次数，3 次均归档成功且仅产生 1 条告警。 | external2、ext-ok-1 至 3、ext-regress、ext-final-5 |
| 通知 | 虚拟机内实际 Webhook 和 SMTP 接收，仿真企业微信、飞书、钉钉。收件人权限、失败重投、升级、确认停止、恢复及关闭。运维告警走独立 Alertmanager 并还原设置。 | notify2、ops-notify-1、mail-fixed |
| 运维中心 | 真实指标、日志游标与持续查询、三种导出、静默、规则创建修改删除、过期版本和错误配置回退。Grafana 数据源、仪表盘、变量预览、复制、导入导出。日志删除只匹配不存在的测试标签，随后取消。 | ops-read2、ops-write1、dash-1 |
| 容量 | 混合 HTTP、MQTT，8 台模拟设备、每设备每分钟 30 次，预热 40 条、测量 240 条，共 280 条，无丢失、重复或待处理。原文 P95 为 248 ms、回放 P95 为 2064 ms，均为 30 例，P99 样本不足。验证五种导出、取消和清理停止的演练。仅代表此规模。 | cap1、cap2、cap-exports、cap-stop、cap-clean |
| 开放接口和 MCP | 用户绑定与能力收窄、遥测、历史查询、幂等冲突、确认、凭据轮换撤销、接入令牌。MCP 会话建立、SSE、8 个工具、保存并删除禁用草稿、结束会话。 | open-mcp3 |
| 知识库 | 12 种文档，含 Office、OpenDocument、PDF、XML、Markdown。真实本地 bge-m3、重排与 PostgreSQL。校验工作流隔离、产品分类标签组合、无效 XLSX 和删除。停向量服务后关键词查询返回 5 条，恢复后手工及自动重试均完成。 | kb-real1、kb-down2、kb-recovered、kb-recovered2 |
| 分片与历史修复 | 1200 字重复段落原位置为 [0,496)、[0,496)、[8,376)，末尾 704 字缺失。修复后为 [0,496)、[416,912)、[832,1200)。新文档与历史文档手动重新索引均核对数据库和浏览器。两包共享数据库并行测试加锁后 8 次通过。 | chunk-green、chunk-rebuild、kb-lock-pair-fixed |
| AI 业务 | 真实 Eino、MCP 和知识检索，对话模型使用虚拟机内脚本化 OpenAI 兼容服务。模型配置、Agent 增删改、流式连续对话、知识首轮证据、工具调用、运行记录、停止、失败恢复。手动研判去重和重跑、巡检分页与 PDF、默认禁用规则草稿、线圈映射输入及预览、拒绝直接发布。 | ai-3、ai-biz-b、ai-ok-stream、ai-ok-switch、ai-business-err3、demo-real-final |
| 摄像头 | 模拟 H.264 640×360 15 fps，RTSP、ONVIF 双码流，真实 ZLMediaKit、WebRTC 和 HLS。摄像头、设备、告警三个入口，6 秒新增解码 90 帧，回退 HLS 后 4 秒推进 4 秒。6 个会话复用 1 路源，缩权仅撤销受影响会话，改绑全部释放，空闲后媒体任务清零。 | video-rtsp-1、video-view-1、video-onvif、video-users |
| GB28181 | 模拟 UDP SIP 终端，登记、保活、两通道目录、刷新、INVITE、ACK、RTP/H.264、WebRTC 和 HLS。3 次呼叫对应 3 次 BYE，注销成功。模拟设备在 Docker 桥接网络内将本机媒体地址映射到测试媒体容器。 | video-gb-2 |
| 视频模块开关 | 关闭直播后仍能读取摄像头资料、设备关联及 API 就绪状态。恢复后关联中的摄像头删除返回 409，解除关联后成功删除，再删返回 404。 | extras3 |
| 接入点管理 | 管理员、仅接入点权限、同时有模板权限三组。修复菜单隐藏、旧链接和停用后专用连接与设备相互引用无法删除的问题。验证取消、显式确认、保留设备、权限校验、过期版本、其他引用和事务回滚。 | profile-perms-b、cycle-stores-2、cycle-api-1、cycle-ui-1 |
| 协议与采集 | 源码模板和项目编译、样例、下载与制品重新导入、发布、版本不可变。Modbus TCP 拆帧温度 25.5、湿度 48，错误事务号拒绝后恢复，定时采集上线。 | proto-a 中成功步骤、proto-b、modbus1、extras3 |
| 首台和批量登记 | 保存读取草稿，首台实测达标，隔离试验两条才通过，正式应用和回退后重新验收。批量任务暂停、选行重试、断点续作、跨操作人隔离、幂等与并发领取凭据。 | extras3、prep-1、batch-1 |
| 原文和回放 | 旧 HTTP 接入、发现设备登记、删除无关联模板。错误格式归档但未解析，不能登记。补齐标准消息 ID、时间与类型后登记成功。低速 DRY_RUN 运行中同租户再次提交返回 409，取消后持久状态 CANCELLED。 | discover、discover2 |
| 告警及对接 | 开放接口受限设备、最新状态、告警详情、审计、导出及月报。拒绝伪造图片，现场图片读回逐字节相同，删除后不可取。无研判任务时进度为 404，实际发起后按任务和告警均能查询。 | open-extra、extras3、ai-progress |
| 知识模型切换 | 候选服务失败时保留原有检索。新模型空间 5 份文档 9 个分片全部完成后切换，回切原配置仍能检索。 | kb-switch-1 |
| 消息主题 | 虚拟机内部署的消息中间件和测试客户端。SQL 投影、数值类型、范围、实时和定时快照、换证、删密钥。撤权前值 31，撤权后 1.2 秒生成 46，修复前 2.5 秒长轮询仍收到 46。修复后旧客户端只有 31，重新订阅并等待恢复后得到 31 和 52。 | topics-time-2500-1200、topics-revoke-red2、topic-race、topics-confirm |

## 回归结果与重跑入口

- 虚拟机为 Ubuntu 24.04 arm64，Go 1.26.12、Node 22、Docker Compose 2.40.3。依赖和本地运行配置仅在虚拟机内。代码位于 ~/TorchLink，测试日志、独立配置及用例在 ~/qa。宿主机仅同步源码和脱敏结果。
- 从仓库根目录运行 `go test -count=1 -p 2 -coverprofile=cover.out ./cmd/... ./internal/... ./deploy/toolaccounts`。本轮配置独立测试库、消息中间件和 Alertmanager。通过 1045 个顶层测试，计入子测试共 1560 条通过，6 条跳过，语句覆盖率 62.1%。go vet 和 golangci-lint 通过。分批执行过 -race，并对后续改动做专项回归。
- 6 个跳过项中，Kafka 双监听、完整恢复、外部数据浏览器夹具、两个隔离运行器测试分别由 kafka-dual、dr-combined、ext-final-5、nightly-1 单独覆盖。TestSchedulerProcessHelper 是子进程入口，不计作独立通过。
- iot_front 目录运行 `npm test`、`npm run lint`、`npm run format:check`、`npm run build`。282 条测试通过。浏览器另测接入模式、协议操作、第三方数据、告警与 AI 任务。指标和日志页原本因同一输入框双重按键绑定出现 Vue 警告，分别核对 Ctrl+Enter 和 Meta+Enter 每次只提交一次，普通回车只换行。无智能巡检任务时进度接口返回 404，开发服务器未提供 favicon.ico。
- 按 docs/API.md 的方法与路由模板统计整个验证期，含修复前后、成功及错误分支。423 项均调用，416 项在部署进程记录到成功响应，另 6 项只在隔离测试中记录到成功，涵盖告警媒体读取与重试、容量批清理、死信回放、协议绑定回退和内部 MCP。旧版 POST /api/v2/modbus-tcp/import 已停用，实测 422。响应统计仅说明分支到达，不能替代业务断言或代码覆盖率。
- 本次未验证生产集群故障切换、真实现场硬件、外部商业模型和公网通知投递。单虚拟机容量样本不用于确定生产上限。Kafka 撤权后的 30 秒暂停不补发实时事件，无法强制结束 Broker 仍在等待的更长请求，详见 [消息主题](INTEGRATION.md)。此前因旧版本留下的失败任务和历史知识索引未批量改写。

任务表包含缺陷复现、环境排查及修复后的验证，退出码 1 也包含预期复现和测试脚本调试。Go 明细将含输入样本的子测试名统一替换为序号。
