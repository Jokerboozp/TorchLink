# 本地运行指南

本地开发采用最小运行栈：`PostgreSQL (pgvector + pg_bigm)` 运行在 Docker 中，后端 Go API 与前端 Vite 直接在宿主机运行，方便断点调试与快速迭代。

## 1. 环境要求
- Go 版本以 [go.mod](../go.mod) 为准（当前 Go 1.26）
- Node.js 版本以 [iot_front/package.json](../iot_front/package.json) 为准（当前 `>= 22.13.0`）
- Docker Desktop / Docker Engine（用于启动本地 PostgreSQL 及可选组件）

## 2. 本地运行

```bash
# 生成 .env.local、安装依赖并启动 PostgreSQL。Windows 使用 scripts/setup-local.ps1
bash scripts/setup-local.sh

# 可选组件可重复指定 --profile
bash scripts/setup-local.sh --skip-code-deps --profile emqx --profile embedding

# 3. 宿主机运行后端（默认监听 :8081）
go run ./cmd/iot-platform --env-file .env.local

# 4. 宿主机运行前端（默认 http://localhost:5173，自动代理 /api 与 /mcp 至 :8081）
cd iot_front && npm run dev
```

- 脚本保留已有配置。宿主机默认使用 `IOT_POSTGRES_DSN=postgres://iot@127.0.0.1:15432/iot?sslmode=disable`，密码从同文件的 `POSTGRES_PASSWORD` 读取。远程依赖首次准备加 `--dependency-host 主机名`，并配置依赖主机可达的 `IOT_LOCAL_BIND_ADDRESS`。已有 DSN 请核对地址和端口。
- 本地启用向量服务时，在 `.env.local` 配置 `IOT_LOCAL_AI_HOSTS=127.0.0.1` 与 `IOT_EMBEDDING_URL=http://127.0.0.1:18093/v1`。仅信任实际部署的本地服务主机。
- 前端入口：`http://localhost:5173`（可用 `VITE_API_PROXY_TARGET` 覆盖后端代理地址）
- Windows PowerShell 下若遇到 `npm` 执行策略限制，使用 `npm.cmd run dev`。
- 进程环境变量优先于 `.env.local`，IDE 调试请使用 [.vscode/launch.json](../.vscode/launch.json) 中的 `运行 IoT Platform (API + Web)` 或 `调试 IoT Platform (API + Web)`。
