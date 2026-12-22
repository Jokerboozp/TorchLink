# 炬联 TorchLink

TorchLink 是面向消防值守与设备运维的 IoT 平台，使用 Go API 和 Vue 3 管理端，支持单机、离线和多机集群部署。

## 平台能力

| 场景 | 主要功能 |
| --- | --- |
| 设备接入 | HTTP、MQTT、TCP/UDP、Modbus，Go 协议源码校验与发布，模板验收和批量登记 |
| 设备运维 | 设备测点历史、原始报文归档与回放、规则告警与通知、摄像头关联与直播 |
| 消防值守 | 人员排班、换班审批、交班与接班、灭火器巡检整改、消防站出勤 |
| AI 辅助 | 告警研判、智能巡检与中断恢复、运维报告、知识检索、协议与规则草稿 |
| 集成与管理 | 按租户和设备授权的开放接口、消息主题、外部数据接入、运维监控、容量测试与备份恢复 |

## 快速运行

安装 Docker、Go 和 Node.js，版本要求见 [go.mod](go.mod) 与 [前端配置](iot_front/package.json)。在仓库根目录首次准备本地环境：

```bash
# Linux / macOS
bash scripts/setup-local.sh
```

```powershell
# Windows PowerShell
.\scripts\setup-local.ps1
```

准备完成后，在独立终端中从仓库根目录启动所需进程：

```bash
go run ./cmd/iot-platform --env-file .env.local
npm --prefix iot_front run dev
# 使用备份管理时启动
go run ./cmd/backup-service --env-file .env.local
```

访问管理端 `http://localhost:5173`。连接虚拟机依赖、IDE 调试及端口设置见 [本地运行](docs/DEPLOY_LOCAL.md)。目标机安装见 [在线部署](docs/DEPLOYMENT.md#在线部署)、[离线部署](docs/DEPLOY_OFFLINE.md) 或 [集群部署](docs/DEPLOY_CLUSTER.md)。

## 开发检查

```bash
go test ./cmd/... ./internal/... ./deploy/toolaccounts
npm --prefix iot_front test
npm --prefix iot_front run build
```

## 文档入口

| 主题 | 文档 |
| --- | --- |
| 使用平台 | [平台功能与权限](docs/PLATFORM.md) · [消防业务](docs/FIRE_SAFETY.md) |
| 接入与对接 | [设备、协议与开放接口](docs/INTEGRATION.md) · [第三方数据](docs/EXTERNAL_DATA.md) · [API 路由清单](docs/API.md) |
| 部署与值守 | [部署配置](docs/DEPLOYMENT.md) · [日常运维、恢复与回滚](docs/OPERATIONS.md) · [版本发布](https://github.com/Jokerboozp/TorchLink/releases) |
| 参与开发 | [精简架构蓝图](docs/ARCHITECTURE_BLUEPRINT.md) · [源码目录与协作规范](AGENTS.md) · [开发与测试](docs/DEVELOPMENT.md) · [安全问题报告](SECURITY.md) |

项目与提交的贡献均按 [MIT 许可证](LICENSE) 发布。
