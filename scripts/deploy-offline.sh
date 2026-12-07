#!/usr/bin/env bash
set -Eeuo pipefail

script_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
bundle_dir="$(dirname -- "$script_dir")"
skip_hash_check=0
skip_health_check=0
minimal=0
video=keep
capacity=keep
ops=keep
clickhouse=keep
kafka=keep
rustfs=keep
redis=keep
reranker=keep
die() { echo "错误：$*" >&2; exit 1; }
while [[ $# -gt 0 ]]; do
  case "$1" in
    --bundle-dir) [[ $# -ge 2 ]] || die "--bundle-dir 缺少目录"; bundle_dir="$2"; shift 2 ;;
    --skip-hash-check) skip_hash_check=1; shift ;;
    --skip-health-check) skip_health_check=1; shift ;;
    --minimal) minimal=1; shift ;;
    --video) [[ $# -ge 2 && ( "$2" == on || "$2" == off ) ]] || die "--video 需要 on 或 off"; video="$2"; shift 2 ;;
    --capacity) [[ $# -ge 2 && ( "$2" == on || "$2" == off ) ]] || die "--capacity 需要 on 或 off"; capacity="$2"; shift 2 ;;
    --ops) [[ $# -ge 2 && ( "$2" == on || "$2" == off ) ]] || die "--ops 需要 on 或 off"; ops="$2"; shift 2 ;;
    --clickhouse) [[ $# -ge 2 && ( "$2" == on || "$2" == off ) ]] || die "--clickhouse 需要 on 或 off"; clickhouse="$2"; shift 2 ;;
    --kafka) [[ $# -ge 2 && ( "$2" == on || "$2" == off ) ]] || die "--kafka 需要 on 或 off"; kafka="$2"; shift 2 ;;
    --rustfs) [[ $# -ge 2 && ( "$2" == on || "$2" == off ) ]] || die "--rustfs 需要 on 或 off"; rustfs="$2"; shift 2 ;;
    --redis) [[ $# -ge 2 && ( "$2" == on || "$2" == off ) ]] || die "--redis 需要 on 或 off"; redis="$2"; shift 2 ;;
    --reranker) [[ $# -ge 2 && ( "$2" == on || "$2" == off ) ]] || die "--reranker 需要 on 或 off"; reranker="$2"; shift 2 ;;
    -h|--help) echo "用法：deploy-offline.sh [离线包目录] [--bundle-dir DIR] [--minimal] [--skip-hash-check] [--skip-health-check] [--video on|off] [--capacity on|off] [--ops on|off] [--clickhouse on|off] [--kafka on|off] [--rustfs on|off] [--redis on|off] [--reranker on|off]"; exit 0 ;;
    -*) die "未知参数：$1" ;;
    *) bundle_dir="$1"; shift ;;
  esac
done
if (( minimal )); then
  [[ "$video" != keep ]] || video=off
  [[ "$capacity" != keep ]] || capacity=off
  [[ "$ops" != keep ]] || ops=off
  [[ "$clickhouse" != keep ]] || clickhouse=off
  [[ "$kafka" != keep ]] || kafka=off
  [[ "$rustfs" != keep ]] || rustfs=off
  [[ "$redis" != keep ]] || redis=off
  [[ "$reranker" != keep ]] || reranker=off
fi
[[ -d "$bundle_dir" ]] || die "离线包目录不存在：$bundle_dir"
bundle_dir="$(CDPATH= cd -- "$bundle_dir" && pwd)"

env_file="$bundle_dir/.env.offline"
if [[ ! -f "$env_file" && -f "$bundle_dir/.env.offline.template" ]]; then
  bash "$script_dir/init-offline-env.sh" "$bundle_dir"
fi
compose_file="$bundle_dir/compose.yaml"
offline_compose_file="$bundle_dir/compose.offline.yaml"
if [[ -f "$bundle_dir/images.tar.gz" ]]; then
  archive_file="$bundle_dir/images.tar.gz"
  hash_file="$bundle_dir/images.tar.gz.sha256"
else
  archive_file="$bundle_dir/images.tar"
  hash_file="$bundle_dir/images.tar.sha256"
fi
profiles_file="$bundle_dir/profiles.txt"
for file in "$env_file" "$compose_file" "$offline_compose_file" "$archive_file" "$hash_file"; do
  [[ -f "$file" ]] || die "离线包缺少文件：$file"
done
source "$script_dir/lib/docker-bootstrap.sh"
source "$script_dir/lib/deployment.sh"
mkdir -p "$bundle_dir/tls"
ensure_deployment_docker offline "$bundle_dir/docker-runtime"
if (( ! skip_health_check )); then
  command -v curl >/dev/null 2>&1 || die "健康检查需要 curl；请先安装，或显式使用 --skip-health-check"
fi

check_hash() {
  local archive="$1" hash="$2" actual expected
  [[ -f "$hash" ]] || die "离线包缺少校验文件：$hash"
  actual="$(deployment_sha256_file "$archive")"
  expected="$(awk 'NR == 1 {print tolower($1)}' "$hash" | tr -d '\r')"
  [[ "$actual" == "$expected" ]] || die "SHA256 校验失败：$archive"
}
if (( ! skip_hash_check )); then
  check_hash "$archive_file" "$hash_file"
  echo "镜像包 SHA256 校验通过。"
fi

bundle_arch="$(sed -n 's/^[[:space:]]*"arch":[[:space:]]*"\([^"]*\)".*/\1/p' "$bundle_dir/manifest.json" 2>/dev/null | head -n 1)"
host_arch="$(docker info --format '{{.Architecture}}' 2>/dev/null || true)"
normalize_arch() { case "$1" in x86_64|amd64) echo amd64;; aarch64|arm64) echo arm64;; *) echo "$1";; esac; }
if [[ -n "$bundle_arch" && -n "$host_arch" && "$(normalize_arch "$bundle_arch")" != "$(normalize_arch "$host_arch")" ]]; then
  die "离线包 CPU 架构为 $bundle_arch，本机 Docker 为 $host_arch；请在相同架构的机器上重新打包"
fi

explicit_change=0
[[ "$video$capacity$ops$clickhouse$kafka$rustfs$redis$reranker" == "keepkeepkeepkeepkeepkeepkeepkeep" ]] || explicit_change=1

staged_env="$(mktemp "${env_file}.tmp.XXXXXX")"
cleanup_staged_env() {
  if [[ -n "${staged_env:-}" ]]; then rm -f -- "$staged_env"; fi
}
trap cleanup_staged_env EXIT
cp "$env_file" "$staged_env"
ensure_metrics_token "$staged_env"
ensure_service_tokens "$staged_env"
ensure_kafka_bind_address "$staged_env"

if [[ "$video" == on ]]; then
  bash "$script_dir/video-module.sh" prepare --mode offline --env-file "$staged_env"
elif [[ "$video" == off ]]; then
  set_deployment_env_value "$staged_env" IOT_VIDEO_MEDIA_API_URL ''
  set_deployment_env_value "$staged_env" IOT_VIDEO_MODULE off
  vprofiles="$(get_deployment_env_value "$staged_env" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx video | paste -sd, - || true)"
  set_deployment_env_value "$staged_env" COMPOSE_PROFILES "$vprofiles"
fi

if [[ "$ops" == keep ]]; then
  ops=on
  [[ "$(get_deployment_env_value "$staged_env" IOT_OPS_MODULE)" == off ]] && ops=off
fi
apply_ops_module "$staged_env" "$ops"

if [[ "$clickhouse" == keep ]]; then
  clickhouse=on
  [[ "$(get_deployment_env_value "$staged_env" IOT_CLICKHOUSE_MODULE)" == off ]] && clickhouse=off
fi
apply_clickhouse_module "$staged_env" "$clickhouse"

if [[ "$kafka" == keep ]]; then
  kafka=on
  [[ "$(get_deployment_env_value "$staged_env" IOT_KAFKA_MODULE)" == off ]] && kafka=off
fi
apply_kafka_module "$staged_env" "$kafka"

if [[ "$rustfs" == keep ]]; then
  rustfs=on
  [[ "$(get_deployment_env_value "$staged_env" IOT_RUSTFS_MODULE)" == off ]] && rustfs=off
fi
apply_rustfs_module "$staged_env" "$rustfs"

if [[ "$redis" == keep ]]; then
  redis=off
  [[ "$(get_deployment_env_value "$staged_env" IOT_REDIS_MODULE)" == on ]] && redis=on
fi
apply_redis_module "$staged_env" "$redis"

if [[ "$reranker" == keep ]]; then
  reranker=off
  [[ "$(get_deployment_env_value "$staged_env" IOT_RERANKER_MODULE)" == on ]] && reranker=on
fi
apply_reranker_module "$staged_env" "$reranker"

if [[ "$capacity" == keep ]]; then
  capacity=off
  grep -Eq "^[[:space:]]*IOT_CAPACITY_MODULE[[:space:]]*=[[:space:]]*[\"']?on" "$staged_env" 2>/dev/null && capacity=on
fi
if [[ "$capacity" == on ]]; then
  bash "$script_dir/capacity-module.sh" prepare --mode offline --env-file "$staged_env"
elif [[ "$capacity" == off ]]; then
  bash "$script_dir/capacity-module.sh" unprepare --mode offline --env-file "$staged_env"
fi
(( explicit_change )) && annotate_deployment_env_file "$staged_env"
mv -- "$staged_env" "$env_file"
staged_env=""

compose=(docker compose --project-name iot-platform --env-file "$env_file" -f "$compose_file" -f "$offline_compose_file")
if grep -Eq "^[[:space:]]*IOT_CAPACITY_MODULE[[:space:]]*=[[:space:]]*[\"']?on" "$env_file" 2>/dev/null; then
  compose+=(--profile capacity)
else
  capacity_off=1
fi
if [[ "$ops" == on ]]; then compose+=(--profile ops); fi
if [[ "$clickhouse" == on ]]; then compose+=(--profile clickhouse); fi
if [[ "$kafka" == on ]]; then compose+=(--profile kafka); fi
if [[ "$rustfs" == on ]]; then compose+=(--profile rustfs); fi
if [[ "$redis" == on ]]; then compose+=(--profile redis); fi
if [[ "$reranker" == on ]]; then compose+=(--profile reranker); fi
if [[ -f "$profiles_file" ]]; then
  while IFS= read -r profile || [[ -n "$profile" ]]; do
    profile="${profile%$'\r'}"
    [[ -n "$profile" ]] || continue
    if [[ "$profile" == video ]]; then
      grep -Eq "^[[:space:]]*IOT_VIDEO_MODULE[[:space:]]*=[[:space:]]*[\"']?off" "$env_file" 2>/dev/null && continue
      compose+=(--profile video)
      continue
    fi
    case "$profile" in
      harness|ops|clickhouse|kafka|rustfs|redis|reranker) ;;
      gb26875) compose+=(--profile "$profile") ;;
      *) die "离线包包含未知 profile：$profile" ;;
    esac
  done < "$profiles_file"
fi
"${compose[@]}" config --quiet
docker load -i "$archive_file"
images="$("${compose[@]}" config --images | sort -u)"
[[ -n "$images" ]] || die "无法解析离线镜像清单"
while IFS= read -r image; do
  docker image inspect "$image" >/dev/null 2>&1 || die "离线包缺少镜像：${image}。请在有网机器重新打包。"
done <<< "$images"

"${compose[@]}" up -d --no-build --pull never --wait --wait-timeout 900
if [[ "${capacity_off:-0}" == 1 ]]; then "${compose[@]}" --profile capacity rm -sf capacity >/dev/null 2>&1 || true; fi
if [[ "$ops" == off ]]; then "${compose[@]}" --profile ops rm -sf ops-init prometheus loki alloy grafana alertmanager node-exporter >/dev/null 2>&1 || true; fi
if [[ "$clickhouse" == off ]]; then "${compose[@]}" --profile clickhouse rm -sf clickhouse clickhouse-tool-admin >/dev/null 2>&1 || true; fi
if [[ "$kafka" == off ]]; then "${compose[@]}" --profile kafka rm -sf redpanda redpanda-init >/dev/null 2>&1 || true; fi
if [[ "$rustfs" == off ]]; then "${compose[@]}" --profile rustfs rm -sf rustfs >/dev/null 2>&1 || true; fi
if [[ "$redis" == off ]]; then "${compose[@]}" --profile redis rm -sf redis >/dev/null 2>&1 || true; fi
if [[ "$reranker" == off ]]; then "${compose[@]}" --profile reranker rm -sf reranker >/dev/null 2>&1 || true; fi
if [[ "$video" == off ]]; then "${compose[@]}" --profile video rm -sf zlmediakit >/dev/null 2>&1 || true; fi
"${compose[@]}" ps

if (( ! skip_health_check )); then
  api_port="$(get_deployment_env_value "$env_file" IOT_API_PORT)"
  health_url="http://127.0.0.1:${api_port:-8081}/health/ready"
  if ! wait_deployment_http "$health_url" 120; then
    "${compose[@]}" logs --tail=100 platform-api postgres emqx || true
    die "平台健康检查失败：$health_url"
  fi
  check_web_port="$(get_deployment_env_value "$env_file" IOT_WEB_PORT)"
  check_backup_port="$(get_deployment_env_value "$env_file" IOT_BACKUP_HTTP_PORT)"
  for url in "http://127.0.0.1:${check_web_port:-8080}/" "http://127.0.0.1:${check_web_port:-8080}/health/live" "http://127.0.0.1:${check_backup_port:-8092}/health/ready"; do
    wait_deployment_http "$url" 120 || die "服务健康检查失败：$url"
  done
fi
web_port="$(get_deployment_env_value "$env_file" IOT_WEB_PORT)"
echo "离线部署完成。Web 地址：http://127.0.0.1:${web_port:-8080}"
echo "管理员凭据：$bundle_dir/OFFLINE-CREDENTIALS.txt"
if [[ -f "$profiles_file" ]] && grep -qx video "$profiles_file" && [[ "$(get_deployment_env_value "$env_file" IOT_VIDEO_MODULE)" != off ]]; then
  if [[ -z "$(get_deployment_env_value "$env_file" IOT_VIDEO_RTC_EXTERN_IP)" ]]; then
    echo "提示：已部署摄像头直播媒体服务，但未设置 IOT_VIDEO_RTC_EXTERN_IP；浏览器将使用 HLS。设置方法：bash scripts/video-module.sh enable --mode offline --env-file .env.offline --rtc-ip <服务器 IP>"
  fi
  echo "摄像头直播默认启用：为摄像头配置 ONVIF / RTSP / GB28181 接入后即可观看；GB28181 设备需能访问 SIP 端口（默认 5060）与 RTP 端口范围（默认 30000-30063）。"
fi
