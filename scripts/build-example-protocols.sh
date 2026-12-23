#!/usr/bin/env bash
# 一键打包 examples/protocols/ 下全部 Go 协议包为可上传的 .zip 制品。
# 用法：
#   bash scripts/build-example-protocols.sh [输出目录]
#   TARGET_OS=linux TARGET_ARCH=amd64 bash scripts/build-example-protocols.sh ./dist/protocols
set -Eeuo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
out_dir="${1:-$root/dist/protocols}"
platforms="${TARGET_PLATFORMS:-${TARGET_OS:-$(go env GOOS)}/${TARGET_ARCH:-$(go env GOARCH)}}"
mkdir -p "$out_dir"

for dir in "$root"/examples/protocols/*; do
  [[ -d "$dir" && -f "$dir/main.go" ]] || continue
  name="$(basename "$dir")"
  out="$out_dir/${name}.zip"
  echo "打包协议包：$name -> $out"
  (cd "$root" && go run ./cmd/proto-pack -dir "$dir" -out "$out" -platforms "$platforms")
done

echo "全部示例协议包已输出至：$out_dir"
