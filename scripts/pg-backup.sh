#!/usr/bin/env bash
# 单机 PostgreSQL 逻辑备份脚本（不依赖独立备份服务）。
# 用法：
#   bash scripts/pg-backup.sh [输出文件.dump]
#   IOT_POSTGRES_DSN="postgres://iot:密码@127.0.0.1:15432/iot?sslmode=disable" bash scripts/pg-backup.sh
set -Eeuo pipefail

out="${1:-./backups/torchlink-$(date +%Y%m%d-%H%M%S).dump}"
mkdir -p "$(dirname "$out")"

if [[ -n "${IOT_POSTGRES_DSN:-}" ]]; then
  command -v pg_dump >/dev/null 2>&1 || { echo "错误：未找到 pg_dump 命令" >&2; exit 1; }
  pg_dump -Fc --no-owner --no-acl "$IOT_POSTGRES_DSN" -f "$out"
else
  compose_file="${IOT_COMPOSE_FILE:-compose.yaml}"
  docker compose -f "$compose_file" exec -T postgres \
    pg_dump -U "${POSTGRES_USER:-iot}" -d "${POSTGRES_DB:-iot}" -Fc --no-owner --no-acl > "$out"
fi

echo "备份完成：$out ($(du -h "$out" | cut -f1))"
