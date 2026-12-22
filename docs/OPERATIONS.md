# 运维手册

TorchLink 精简架构不依赖外部监控栈或独立备份微服务，日常运维围绕 `PostgreSQL`、`iot-platform` 单二进制与本地数据卷开展。

## 1. 健康检查与状态排查
- **存活检查**：`GET /health/live`（进程存活）
- **就绪检查**：`GET /health/ready`（检查 PostgreSQL、可选 MQTT、Embedding 与协议运行器连通性，仅限内网或 API 端口访问）
- **能力清单**：`GET /api/v1/capabilities`（核对当前 `IOT_ENABLED_PLUGINS` 实际启用的模块与 AI 插件）
- **容器健康探针**：`platform-api` 使用 `/app/iot-platform healthcheck`，`protocol-runner` 使用 `/app/iot-platform runner-healthcheck`。

## 2. 数据备份与恢复
核心持久化数据只有两处：
1. **PostgreSQL 数据库**（业务表、pgvector 知识库向量、PG Bus 队列、告警与巡检记录）：
   ```bash
   docker compose exec -T postgres pg_dump -U iot -d iot -Fc > iot-backup-$(date +%Y%m%d).dump
   # 恢复（请先停止写入并核对目标库）
   docker compose exec -T postgres pg_restore -U iot -d iot --clean --if-exists < iot-backup.dump
   ```
2. **本地数据卷 `platform-data`**（`/app/data`，含已上传的预编译协议包 `.zip`、原始报文归档、知识库原文件与告警附件）：使用 `tar` 或宿主机卷快照定期备份。

## 3. 常见故障排查
- **协议包上传失败**：检查 `manifest.json` 架构与运行平台（`linux-amd64` / `linux-arm64`）是否一致、SHA256 是否匹配、内置样例是否通过。
- **AI 告警归因或巡检无建议**：检查 `IOT_AI_API_KEY` / 模型管理配置是否有效，或 `IOT_ENABLED_PLUGINS` 是否禁用了 `ai-diagnosis` / `ai-inspection`。
- **知识库检索无命中**：确认 `knowledge` 插件已启用，且外部 Embedding API 或 `--profile embedding` 容器健康。
- **升级注意事项**：禁止使用 `docker compose down -v`；修改 `.env` 中的 `POSTGRES_PASSWORD` 不会自动改已有数据卷内数据库密码。
