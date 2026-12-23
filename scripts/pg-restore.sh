#!/usr/bin/env bash
# bash scripts/pg-restore.sh 文件.dump [--clean] [--files-to 新目录] [--verify-only]
set -Eeuo pipefail
source "$(dirname "$0")/lib/pg-tools.sh"
dump="${1:-}"
[[ -f "$dump" ]] || { echo "请选择备份文件" >&2; exit 2; }
shift
verify=false
target=
args=(--single-transaction --exit-on-error --no-owner --no-acl)
while (( $# )); do
  case "$1" in
    --clean) args+=(--clean --if-exists) ;;
    --verify-only) verify=true ;;
    --files-to) target="${2:?缺少新目录}"; shift ;;
    *) echo "未知选项 $1" >&2; exit 2 ;;
  esac
  shift
done
if [[ -f "$dump.sha256" ]]; then
  actual=$(digest "$dump")
  [[ "$actual" == "$(head -n 1 "$dump.sha256")" ]] || { echo "数据库备份校验失败" >&2; exit 1; }
  files=$(sed -n '2p' "$dump.sha256")
  if [[ -n "$files" ]]; then
    [[ -f "$dump.files.tar" && "$files" == "$(digest "$dump.files.tar")" ]] || { echo "文件卷校验失败" >&2; exit 1; }
    tar -tf "$dump.files.tar" >/dev/null
  fi
else
  echo "历史备份缺少 SHA256，仅检查归档可读性" >&2
fi
pg_tool pg_restore --file=/dev/null < "$dump"
if "$verify"; then echo "归档可读性检查通过"; exit 0; fi
if [[ -n "$target" ]]; then
  [[ -n "${files:-}" ]] || { echo "未找到配套文件备份" >&2; exit 1; }
  mkdir "$target"
  tar -xf "$dump.files.tar" -C "$target"
fi
pg_tool pg_restore "${args[@]}" "${database[@]}" < "$dump"
echo "数据库恢复完成 $dump"
