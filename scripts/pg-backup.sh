#!/usr/bin/env bash
# bash scripts/pg-backup.sh [输出文件.dump] [--with-files]
set -Eeuo pipefail
source "$(dirname "$0")/lib/pg-tools.sh"
out="./backups/torchlink-$(date +%Y%m%d-%H%M%S).dump"
if [[ $# -gt 0 && "$1" != -* ]]; then out="$1"; shift; fi
[[ $# -eq 0 || ( $# -eq 1 && "$1" == --with-files ) ]] || exit 2
mkdir -p "$(dirname "$out")"
if [[ $# -eq 1 && -n "${IOT_BACKUP_DATA_DIR:-}" ]]; then
  src=$(cd "$IOT_BACKUP_DATA_DIR" && pwd -P)
  dest=$(cd "$(dirname "$out")" && pwd -P)
  [[ "$src" != / && "$dest/" != "$src/"* ]] || { echo "备份输出必须在源目录之外" >&2; exit 2; }
fi
for file in "$out" "$out.sha256" "$out.files.tar"; do
  [[ ! -e "$file" ]] || { echo "已存在，拒绝覆盖 $file" >&2; exit 1; }
done
tmp=$(mktemp -d "$out.tmp.XXXXXX")
trap 'rm -f "$tmp/db" "$tmp/files" "$tmp/check"; rmdir "$tmp"' EXIT
pg_tool pg_dump -Fc --no-owner --no-acl "${database[@]}" > "$tmp/db"
pg_tool pg_restore --list < "$tmp/db" >/dev/null
digest "$tmp/db" > "$tmp/check"
if [[ $# -eq 1 ]]; then
  if [[ -n "${IOT_BACKUP_DATA_DIR:-}" ]]; then
    tar -C "$IOT_BACKUP_DATA_DIR" -cf "$tmp/files" .
  else
    [[ -z "${IOT_POSTGRES_DSN:-}" ]] || { echo "直连备份须指定 IOT_BACKUP_DATA_DIR" >&2; exit 1; }
    id=$("${compose[@]}" ps -aq platform-api)
    [[ -n "$id" ]] || { echo "未找到平台容器" >&2; exit 1; }
    docker cp "$id:/app/data/." - > "$tmp/files"
  fi
  tar -tf "$tmp/files" >/dev/null
  digest "$tmp/files" >> "$tmp/check"
  ln "$tmp/files" "$out.files.tar"
fi
ln "$tmp/check" "$out.sha256"
ln "$tmp/db" "$out"
echo "备份完成 $out"
