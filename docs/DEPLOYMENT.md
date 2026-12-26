# 部署总览

FirePulse 默认采用**单机最小运行栈**，所有核心能力在 `PostgreSQL (pgvector + pg_bigm + PG Bus) + platform-api + platform-web` 下即可完整运行。

## 1. 服务拓扑与可选 Profile

| 服务 | 默认启用 | 说明 |
|---|---|---|
| `postgres` | 是 | PostgreSQL 17 + `pgvector` + `pg_bigm`，承担业务存储、知识库检索与 PG Bus 队列 |
| `platform-api` | 是 | Go 单二进制核心服务（端口 `8081`，含 TCP/UDP 协议监听端口与可选国标 SIP `5060`），内置 Eino AI 编排与常驻协议 Worker 池 |
| `platform-web` | 是 | 非 root Nginx（容器端口 `8080`，宿主机默认映射 `8080`），反向代理 `platform-api:8081` |
| `emqx` | 可选（`--profile emqx`） | MQTT Broker（`1883` / `8083`），接入 MQTT 消防设备时启用 |
| `zlmediakit` | 可选（`--profile video`） | 视频与国标流媒体服务（WebRTC `8000`、国标 RTP `30000-30500`），启用视频监控与录像留证时开启 |
| `protocol-runner` | 可选（`--profile protocol-runner`） | 强隔离协议包执行容器，通过共享卷 `/run/torchlink/runner.sock` 通信 |
| `embedding` | 可选（`--profile embedding`） | 本地 CPU `bge-m3` 向量服务（不依赖外部 Embedding API 时启用） |
| `reranker` | 可选（`--profile reranker`） | 本地 CPU `bge-reranker-v2-m3` 重排服务 |

## 2. 在线一键部署

```bash
# 首次启动会生成 .env.online，已有文件保留
bash scripts/deploy-online.sh

# 按需启用可选组件
bash scripts/deploy-online.sh --profile emqx --profile embedding --profile video
```

在配置文件中设置所需服务的连接参数。启用 EMQX 时设置 `IOT_MQTT_BROKER=tcp://emqx:1883`，配置对应的 MQTT 账号。启用视频监控（`--profile video`）时设置 `IOT_ZLM_URL=http://zlmediakit:80`、`IOT_ZLM_SECRET`（需与 `deploy/zlmediakit/config.ini` 一致）、宿主机可达的 `IOT_ZLM_RTC_HOST` / `IOT_ZLM_RTP_HOST` / `IOT_GB28181_SIP_HOST` 与 `IOT_CAMERA_ALLOWED_CIDRS`。使用隔离执行时同时设置 `IOT_PROTOCOL_RUNNER_SOCKET=/run/torchlink/runner.sock` 并启用 `protocol-runner`。产品监听端口由 `IOT_LISTENER_PORTS` 同时映射 TCP 和 UDP，默认 26875，可设连续范围如 `26875-26880`，仅开放实际需要的端口。对外展示抓拍或详情跳转链接时配置 `IOT_PUBLIC_WEB_URL`。变更后重跑相同部署命令。定时巡检按 `IOT_ADMIN_TENANTS` 指定的租户执行，默认 `tenant_001`，间隔 `0s` 关闭。

## 3. 插件裁剪与数据保留
- **交付裁剪**：通过 `IOT_ENABLED_PLUGINS` 启停可选模块，详见 [插件扩展与能力裁剪指南](PLUGINS.md)。
- **定时智能巡检**：设置 `IOT_INSPECTION_SCHEDULE_AT=02:00`（CST 每日固定时刻，优先）或 `IOT_INSPECTION_SCHEDULE_INTERVAL=24h` 开启自动全量巡检。
- **数据保留**：由内置 `internal/retention` 定期清理超期记录，无须额外组件；其中原始报文（`IOT_RETENTION_RAW_DAYS`）与审计日志（`IOT_RETENTION_AUDIT_DAYS`）默认且最多保留 `7` 天。

更多场景请见：[本地运行](DEPLOY_LOCAL.md)、[离线部署](DEPLOY_OFFLINE.md)、[运维手册](OPERATIONS.md)。
