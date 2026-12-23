#!/usr/bin/env bash
# 单机 PostgreSQL 逻辑恢复脚本（请先确认目标数据库已做好当前快照）。
# 用法：
#   bash scripts/pg-restore.sh <备份文件.dump> [--clean]
set -Eeuo pipefail

dump="${1:-}"
[[ -n "$dump" && -f "$dump" ]] || { echo "用法：bash scripts/pg-restore.sh <备份文件.dump> [--clean]" >&2; exit 1; }
clean_args=()
[[ "${2:-}" == "--clean" ]] && clean_args=(--clean --if-exists)

if [[ -n "${IOT_POSTGRES_DSN:-}" ]]; then
  command -v pg_restore >/dev/null 2>&1 || { echo "错误：未找到 pg_restore 命令" >&2; exit 1; }
  pg_restore --no-owner --no-acl "${clean_args[@]}" -d "$IOT_POSTGRES_DSN" "$dump"
else
  compose_file="${IOT_COMPOSE_FILE:-compose.yaml}"
  docker compose -f "$compose_file" exec -T postgres \
    pg_restore -U "${POSTGRES_USER:-iot}" -d "${POSTGRES_DB:-iot}" --no-owner --no-acl "${clean_args[@]}" < "$dump"
fi

echo "恢复完成：$dump"
