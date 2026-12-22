# 部署总览

TorchLink 默认采用**单机最小运行栈**，所有核心能力在 `PostgreSQL (pgvector + pg_bigm + PG Bus) + platform-api + platform-web` 下即可完整运行。

## 1. 服务拓扑与可选 Profile

| 服务 | 默认启用 | 说明 |
|---|---|---|
| `postgres` | 是 | PostgreSQL 17 + `pgvector` + `pg_bigm`，承担业务存储、知识库检索与 PG Bus 队列 |
| `platform-api` | 是 | Go 单二进制核心服务（端口 `8081`），内置 Eino AI 编排、常驻协议 Worker 池与 TCP/UDP 监听 |
| `platform-web` | 是 | 非 root Nginx（容器端口 `8080`，宿主机默认映射 `8080`），反向代理 `platform-api:8081` |
| `emqx` | 可选（`--profile emqx`） | MQTT Broker（`1883` / `8083`），接入 MQTT 消防设备时启用 |
| `protocol-runner` | 可选（`--profile protocol-runner`） | 强隔离协议包执行容器，通过共享卷 `/run/torchlink/runner.sock` 通信 |
| `embedding` | 可选（`--profile embedding`） | 本地 CPU `bge-m3` 向量服务（不依赖外部 Embedding API 时启用） |
| `reranker` | 可选（`--profile reranker`） | 本地 CPU `bge-reranker-v2-m3` 重排服务 |

## 2. 在线一键部署

```bash
# 1. 准备环境变量（设置 POSTGRES_PASSWORD、IOT_JWT_SECRET、IOT_ADMIN_PASSWORD 等）
cp .env.example .env.online

# 2. 启动最小运行栈
docker compose --env-file .env.online up -d --build

# 3. 按需叠加可选组件（例如同时启用 MQTT 与本地向量服务）
docker compose --env-file .env.online --profile emqx --profile embedding up -d --build
```

## 3. 插件裁剪与数据保留
- **交付裁剪**：通过 `IOT_ENABLED_PLUGINS` 启停可选模块，详见 [插件扩展与能力裁剪指南](PLUGINS.md)。
- **定时智能巡检**：设置 `IOT_INSPECTION_SCHEDULE_INTERVAL=24h` 开启自动全量巡检。
- **数据保留**：由内置 `internal/retention` 定期清理超期原始报文、遥测与审计记录，无须额外组件。

更多场景请见：[本地运行](DEPLOY_LOCAL.md)、[离线部署](DEPLOY_OFFLINE.md)、[运维手册](OPERATIONS.md)。
