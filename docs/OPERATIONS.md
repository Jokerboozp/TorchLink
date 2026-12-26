# 运维手册

FirePulse 精简架构不依赖外部监控栈或独立备份微服务，日常运维围绕 `PostgreSQL`、`iot-platform` 单二进制与本地数据卷开展。

## 1. 健康检查与状态排查
- **存活检查**：`GET /health/live`（进程存活）
- **就绪检查**：`GET /health/ready`（检查 PostgreSQL、可选 MQTT、Embedding 与协议运行器连通性，仅限内网或 API 端口访问）
- **能力清单**：`GET /api/v1/capabilities`（核对当前 `IOT_ENABLED_PLUGINS` 实际启用的模块与 AI 插件）
- **容器健康探针**：`platform-api` 使用 `/app/iot-platform healthcheck`，`protocol-runner` 使用 `/app/iot-platform runner-healthcheck`。

## 2. 数据备份与恢复
在仓库根目录执行。先确认 Compose 项目、数据库和数据卷，暂停所有写入，保持 PostgreSQL 运行。默认使用 `compose.yaml` 和 `.env.online`。本地部署先设置 `export IOT_COMPOSE_FILE=compose.local.yaml`，脚本会使用 `.env.local`。其他环境显式设置 `IOT_COMPOSE_FILE` 和 `IOT_ENV_FILE`。自定义数据库名和用户需另行导出 `POSTGRES_DB` 和 `POSTGRES_USER`。

```bash
bash scripts/pg-backup.sh ./backups/site.dump --with-files
bash scripts/pg-restore.sh ./backups/site.dump --verify-only
```

将数据库归档、同名 `.sha256` 和 `.files.tar` 一起保管，并单独安全保存原环境的加密密钥。文件来自 platform-api 容器的 `/app/data`，包含协议包、原始报文、知识库原件和附件。可用 `IOT_BACKUP_DATA_DIR` 指定宿主机源目录，输出必须放在源目录之外。省略 `--with-files` 只备份数据库。设置 `IOT_POSTGRES_DSN` 后使用宿主机 PostgreSQL 工具直连，此时备份文件卷须指定源目录。

仅从可信备份恢复。校验会核对摘要和归档可读性，缺少摘要的历史备份只能检查数据库归档可读性。先在隔离环境准备空库和所需扩展，核对目标连接，确保没有指向原库的直连配置，再执行恢复演练。

```bash
POSTGRES_DB=restored bash scripts/pg-restore.sh ./backups/site.dump --files-to ./restored-data
```

文件解包到新目录，数据库在单个事务中恢复，两者不共享事务。若数据库恢复失败，保留解包目录供检查。默认不清理已有对象，`--clean` 会先删除归档对应的对象。验收时将恢复目录挂载到隔离平台的 `/app/data`，确认运行用户有读写权限，核对协议包、原文、附件与数据库记录后再切换。不要清空原数据卷。

## 3. 常见故障排查
- **协议包上传失败**：检查 `manifest.json` 架构与运行平台（`linux-amd64` / `linux-arm64`）是否一致、SHA256 是否匹配、内置样例是否通过。
- **AI 告警归因或巡检无建议**：检查 `IOT_AI_API_KEY` / 模型管理配置是否有效，或 `IOT_ENABLED_PLUGINS` 是否禁用了 `ai-diagnosis` / `ai-inspection`。
- **知识库检索无命中**：确认 `knowledge` 插件已启用，且外部 Embedding API 或 `--profile embedding` 容器健康。
- **视频监控与国标接入异常**：确认已启用 `--profile video`（`zlmediakit`）且未禁用 `cameras` 插件；核对 `deploy/zlmediakit/config.ini` 与 `IOT_ZLM_SECRET` 一致，检查 `IOT_ZLM_RTC_HOST` / `IOT_ZLM_RTP_HOST` / `IOT_GB28181_SIP_HOST`、`IOT_CAMERA_ALLOWED_CIDRS` 白名单，以及宿主机 `5060`（SIP UDP/TCP）、`8000`（WebRTC）、`30000-30500`（国标 RTP）端口放行情况。
- **升级注意事项**：禁止使用 `docker compose down -v`；修改 `.env` 中的 `POSTGRES_PASSWORD` 不会自动改已有数据卷内数据库密码。

## 4. 规则、巡检与协议升级核对

- 规则试算需要规则菜单、设备菜单和试算权限，沿用规则菜单的全部设备范围要求。仅对指定设备最近 50 条标准消息逐条匹配，不模拟持续时间、冷却或联动，不写入告警。
- 巡检摘要匹配启用的通知策略第一级，可选择“智能巡检摘要”（`INSPECTION_SUMMARY`）。按产品和等级过滤，至少有一项严重或高危才发送。SMTP 按收件人统计，群机器人按渠道统计，不附设备明细。
- 新接入只使用 Go 协议包和内置标准协议。升级前由授权运维人员在目标数据库只读核对旧绑定。历史回放仍可能依赖旧解析器，查询无结果也不能据此删除历史版本。

```sql
SELECT b.tenant_id, b.product_id, b.protocol_id, b.version, r.parser_type
FROM product_protocol_binding b
LEFT JOIN protocol_release r USING (tenant_id, protocol_id, version)
WHERE r.parser_type IS NULL OR r.parser_type NOT IN ('go_protocol_parser', 'iot_standard_parser');
```

## 5. 内嵌 AI 工作流与数据保留

- 平台直接内嵌运行 Eino，模型和工作流接口的 `mode` 统一为 `eino`；DeepSeek 和 OpenAI 兼容模型均在「模型管理」中配置，浏览器 MCP 地址为 `/mcp`。
- 原始报文与审计日志由内置清理任务定期回收，保留周期默认且上限为 `7` 天。
