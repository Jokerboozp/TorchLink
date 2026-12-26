# 开发与测试指南

本文档面向参与 FirePulse 研发的工程师。长期协作纪律与架构红线以 [AGENTS.md](../AGENTS.md) 为准。

## 1. 模块分层
- **精简内核**：`cmd/iot-platform/`、`internal/platformapp/`、`internal/plugin/`、`internal/httpapi/`、`internal/auth/`、`internal/devicescope/`、`internal/core/`、`internal/sites/`、`internal/notify/`、`internal/model/`、`internal/ports/`、`internal/config/`
- **协议包 SDK 与运行态**：`pkg/protocolsdk/`、`cmd/proto-pack/`、`examples/protocols/`、`internal/parser/`、`internal/protocolworker/`、`internal/protocolruntime/`、`internal/protocolrunner/`
- **可选视频监控模块**：`internal/cameras/`（含 `internal/cameras/gb28181/` 国标 SIP 信令、PTZ 控制、录像查询回放与 ZLMediaKit 适配）
- **云端 AI 与知识库**：`internal/aiworkflow/`、`internal/adapters/ai/eino/`、`internal/aitools/`、`internal/aiprompt/`、`internal/aioutput/`、`internal/mcpserver/`、`internal/adapters/knowledge/`、`internal/adapters/embedding/`
- **默认存储与传输**：`internal/adapters/postgres/`（含 pgvector、pg_bigm、PG Bus）、`internal/adapters/local/`、`internal/adapters/memory/`、`internal/adapters/mqtt/`
- **前端**：`iot_front/`（Vue 3 + Vite + TypeScript + Naive UI + Tailwind + Lucide）

## 2. 常用验证命令

```bash
# 格式化检查
gofmt -l cmd internal pkg examples

# 静态检查与构建
go vet ./cmd/... ./internal/... ./pkg/...
go build ./cmd/iot-platform ./cmd/proto-pack ./pkg/... ./internal/... ./examples/protocols/...

# 后端定向测试（设置 IOT_TEST_POSTGRES_DSN 可连真实 PostgreSQL）
go test -count=1 ./pkg/... ./internal/plugin ./internal/core ./internal/cameras/... ./internal/httpapi ./examples/protocols/...

# 刷新路由契约快照 docs/API.md（仅在增删 HTTP 路由后运行）
IOT_UPDATE_ROUTES=1 go test ./internal/httpapi -run TestRegisteredRoutesMatchSnapshot

# 前端检查（在 iot_front 目录执行）
npm run lint && npm test && npm run build
```

## 3. 精简测试与反过度工程化原则
1. **只测高价值核心边界**：租户与 `devicescope` 越界隔离、告警与核心数据状态机持久化、协议包/插件契约边界、真实缺陷回归。
2. **禁止新增多余测试类与支撑包**：不新建 `mock`/`stub`/`fake`/`testutil` 目录或重量级测试框架，需要替身时在对应 `*_test.go` 内写最小局部结构体。
3. **单一实现不抽空壳接口**：仅在存在明确多实现或 4 类插件插槽（协议包、`DiagnosisProvider`、`InspectionChecker`、`ModulePlugin`）处定义接口。
4. **数据库迁移红线**：不删改已有已编号 SQL 迁移文件（`internal/adapters/postgres/migrations/`），新表或字段通过新编号迁移追加。

扩展协议包请见 [协议包 SDK 开发指南](PROTOCOL_SDK.md)，扩展插件请见 [插件扩展与能力裁剪指南](PLUGINS.md)。
