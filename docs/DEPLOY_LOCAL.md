# 本地运行指南

本地开发采用最小运行栈：`PostgreSQL (pgvector + pg_bigm)` 运行在 Docker 中，后端 Go API 与前端 Vite 直接在宿主机运行，方便断点调试与快速迭代。

## 1. 环境要求
- Go 版本以 [go.mod](../go.mod) 为准（当前 Go 1.26）
- Node.js 版本以 [iot_front/package.json](../iot_front/package.json) 为准（当前 `>= 22.13.0`）
- Docker Desktop / Docker Engine（用于启动本地 PostgreSQL 及可选组件）

## 2. 本地运行

```bash
# 1. 复制环境变量模板并按需填写（至少设置 IOT_JWT_SECRET 与 POSTGRES_PASSWORD）
cp .env.example .env.local

# 2. 启动 PostgreSQL（默认仅起数据库，极轻量）
docker compose -f compose.local.yaml up -d

# 可选：按需同时启用 EMQX（MQTT 接入）或本地 CPU Embedding / Reranker
docker compose -f compose.local.yaml --profile emqx up -d
docker compose -f compose.local.yaml --profile embedding up -d

# 3. 宿主机运行后端（默认监听 :8081）
go run ./cmd/iot-platform --env-file .env.local

# 4. 宿主机运行前端（默认 http://localhost:5173，自动代理 /api 与 /mcp 至 :8081）
cd iot_front && npm ci && npm run dev
```

- 前端入口：`http://localhost:5173`（可用 `VITE_API_PROXY_TARGET` 覆盖后端代理地址）
- Windows PowerShell 下若遇到 `npm` 执行策略限制，使用 `npm.cmd run dev`。
- 进程环境变量优先于 `.env.local`，IDE 调试请使用 [.vscode/launch.json](../.vscode/launch.json) 中的 `运行 IoT Platform (API + Web)` 或 `调试 IoT Platform (API + Web)`。
