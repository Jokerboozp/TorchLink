#!/usr/bin/env sh
# Fetches the exact revision recorded by deploy/deepseek-harness/REVISION.
set -eu

script_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
project_root="$(dirname -- "$script_dir")"
revision_file="$project_root/deploy/deepseek-harness/REVISION"
revision="$(tr -d '\r\n' < "$revision_file")"
repository="https://github.com/deepseek-ai/deepseek-harness.git"
target="$project_root/upstream/deepseek-harness"
revision_marker="$project_root/upstream/deepseek-harness.revision"

target_git() {
  (CDPATH= cd -- "$target" && git "$@")
}

configure_target() {
  target_git config core.autocrlf false
  target_git config core.fileMode false
  # Git < 2.10 treats upstream's `text=auto eol=lf` as forced text,
  # making binary CRLF bytes look modified even after a hard reset.
  # Keep exact repository bytes with a local override, without editing source.
  # Upstream CMD scripts are the exception: cmd.exe requires CRLF after checkout.
  mkdir -p "$target/.git/info"
  attributes="$target/.git/info/attributes"
  attributes_updated=0
  if [ ! -f "$attributes" ] || ! grep -qxF '# TorchLink: preserve Harness repository bytes' "$attributes"; then
    printf '\n# TorchLink: preserve Harness repository bytes\n* -text -eol\n' >> "$attributes"
    attributes_updated=1
  fi
  if ! grep -qxF '*.cmd text eol=crlf' "$attributes"; then
    printf '*.cmd text eol=crlf\n' >> "$attributes"
    attributes_updated=1
  fi
}

clone_target() {
  mkdir -p "$project_root/upstream"
  git -c http.version=HTTP/1.1 -c core.autocrlf=false -c core.fileMode=false clone --no-checkout --depth 1 "$repository" "$target"
  configure_target
  target_git reset --hard HEAD >/dev/null
  target_git clean -fd >/dev/null
}

case "$revision" in
  *[!0-9a-f]*|'') echo "无效的 DeepSeek Harness 提交：$revision_file" >&2; exit 1 ;;
esac
if [ "${#revision}" -ne 40 ]; then
  echo "无效的 DeepSeek Harness 提交：$revision_file" >&2
  exit 1
fi

if [ ! -d "$target/.git" ]; then
  clone_target
fi
changes="$(target_git status --porcelain)"
configure_target

if [ -n "$changes" ]; then
  backup="${target}.backup-$(date +%Y%m%d-%H%M%S)"
  suffix=0
  while [ -e "$backup" ]; do
    suffix=$((suffix + 1))
    backup="${target}.backup-$(date +%Y%m%d-%H%M%S)-${suffix}"
  done
  mv -- "$target" "$backup"
  echo "DeepSeek Harness 源码目录存在修改，已备份到：$backup"
  clone_target
elif [ "$attributes_updated" -eq 1 ]; then
  # Refresh only a clean tree so newly added checkout attributes take effect.
  # Git may otherwise skip an existing file even with checkout-index --force.
  target_git ls-files -- '*.cmd' | while IFS= read -r file; do
    rm -f -- "$target/$file"
  done
  target_git checkout-index --force --all
fi

current_revision="$(target_git rev-parse HEAD)"
if [ "$current_revision" != "$revision" ]; then
  target_git -c http.version=HTTP/1.1 fetch --depth 1 origin "$revision"
  target_git checkout --detach "$revision"
fi

actual_revision="$(target_git rev-parse HEAD)"
if [ "$actual_revision" != "$revision" ]; then
  echo "DeepSeek Harness 提交校验失败：期望 $revision，实际 $actual_revision" >&2
  exit 1
fi
# This file is a Docker COPY input; leave an unchanged marker untouched.
if [ ! -f "$revision_marker" ] || ! printf '%s\n' "$actual_revision" | cmp -s - "$revision_marker"; then
  printf '%s\n' "$actual_revision" > "$revision_marker"
fi

echo "DeepSeek Harness ready: $actual_revision"
