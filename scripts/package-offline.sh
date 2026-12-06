#!/usr/bin/env bash
set -Eeuo pipefail

umask 077
script_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
project_root="$(CDPATH= cd -- "$script_dir/.." && pwd)"
source "$script_dir/lib/deployment.sh"
source "$script_dir/lib/docker-bootstrap.sh"

output_dir="offline-bundles"
env_file=""
minimal=0
include_video=1
include_ops=1
include_clickhouse=1
include_kafka=1
include_rustfs=1
include_redis=0
include_reranker=0
legacy_kernel=0
deepseek_model="deepseek-flash"
skip_docker_runtime=0
skip_bundle_archive=0
docker_packages_dir=""
target_os="generic"

usage() {
  cat <<'EOF'
用法：
  package-offline.sh [选项]

选项：
  --output-dir DIR       输出父目录，默认 offline-bundles
  --env-file FILE        使用已有正式环境配置；不传则自动生成随机密钥
  --minimal              极致精简离线包：仅打包 PostgreSQL、EMQX、应用/Harness、embedding 与备份服务
  --without-video        不打包摄像头直播媒体服务（ZLMediaKit）
  --without-ops          不打包监控组件（Prometheus、Grafana、Loki、Alertmanager、Alloy、node-exporter）
  --without-clickhouse   不打包 ClickHouse（遥测与高频原文全部写 PostgreSQL）
  --without-kafka        不打包 Redpanda（内部事件链路使用 PostgreSQL 持久队列）
  --without-rustfs       不打包 RustFS 对象存储（归档与备份使用本地数据卷）
  --with-redis           额外打包 Redis 热点缓存与跨实例共享限流（单机默认不打包）
  --with-reranker        额外打包知识库重排模型镜像（bge-reranker-v2-m3，默认不打包）
  --legacy-kernel        额外携带 CentOS 7 / 3.x-4.x 内核兼容的 Docker 24.0.9 安装包
  --deepseek-model MODEL DeepSeek API 模型，默认 deepseek-flash
  --skip-docker-runtime  不携带 Docker 安装文件（目标机须已有 Docker 和 Compose）
  --skip-bundle-archive  只输出目录，不额外生成完整 .tar 和校验文件
  --target-os OS         generic（默认）或 openeuler-24.03-lts-sp4；后者自动准备容器策略及系统依赖
  --docker-packages-dir DIR  可选：匹配目标系统的系统工具/SELinux 及依赖 RPM/DEB 目录
  -h, --help             显示帮助
EOF
}

die() {
  echo "错误：$*" >&2
  exit 1
}

run_docker() {
  echo "> docker $*" >&2
  docker "$@"
}

random_hex() {
  local bytes="${1:-24}"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$bytes" | tr -d '\r\n'
  else
    od -An -N "$bytes" -tx1 /dev/urandom | tr -d ' \r\n'
  fi
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print tolower($1)}'
  else
    die "找不到 sha256sum 或 shasum，无法校验镜像包"
  fi
}

env_value() {
  local key="$1"
  local file="$2"
  awk -v key="$key" '
    $0 ~ "^[[:space:]]*" key "[[:space:]]*=" {
      sub("^[[:space:]]*" key "[[:space:]]*=[[:space:]]*", "")
      sub(/\r$/, ""); sub(/[[:space:]]+$/, "")
      if (($0 ~ /^".*"$/) || ($0 ~ /^\047.*\047$/)) $0=substr($0,2,length($0)-2)
      value=$0
    }
    END { print value }
  ' "$file"
}

set_env_value() {
  local file="$1"
  local key="$2"
  local value="$3"
  local tmp
  tmp="$(mktemp "${file}.tmp.XXXXXX")"
  awk -v key="$key" -v value="$value" '
    BEGIN { replaced = 0 }
    $0 ~ "^[[:space:]]*" key "[[:space:]]*=" {
      if (!replaced) { print key "=" value; replaced = 1 }
      next
    }
    { print }
    END { if (!replaced) print key "=" value }
  ' "$file" > "$tmp"
  mv "$tmp" "$file"
}

validate_env() {
  local file="$1"
  local key value
  local required_keys=(
    POSTGRES_PASSWORD REDIS_PASSWORD CLICKHOUSE_PASSWORD
    MINIO_ROOT_PASSWORD MINIO_DR_ROOT_PASSWORD IOT_JWT_SECRET
    IOT_ADMIN_USER IOT_ADMIN_PASSWORD IOT_ADMIN_TENANTS
    IOT_BACKUP_ADMIN_TOKEN
    EMQX_DASHBOARD_USER EMQX_DASHBOARD_PASSWORD IOT_EMQX_API_URL IOT_EMQX_API_KEY IOT_EMQX_API_SECRET
    GRAFANA_ADMIN_USER GRAFANA_ADMIN_PASSWORD
    IOT_AI_HARNESS_TOKEN
  )
  for key in "${required_keys[@]}"; do
    value="$(env_value "$key" "$file")"
    [[ -n "${value//[[:space:]]/}" ]] || die "EnvFile 缺少必填安全配置：$key"
  done
  if awk -F= '$1 != "IOT_ADMIN_PASSWORD"' "$file" | grep -Eq '^[A-Za-z_][A-Za-z0-9_]*=.*(change-this|local-iot-|public-change-me|change-me)'; then
    die "EnvFile 仍包含示例密码或默认密钥，请先替换后再打包"
  fi
  if awk -F= '$1 !~ /^(IOT_ADMIN_PASSWORD|SERVICE_ADMIN_PASSWORD|POSTGRES_PASSWORD|REDIS_PASSWORD|CLICKHOUSE_PASSWORD|MINIO_ROOT_PASSWORD|MINIO_DR_ROOT_PASSWORD|EMQX_DASHBOARD_PASSWORD|GRAFANA_ADMIN_PASSWORD|IOT_MQTT_TOOL_PASSWORD|IOT_KAFKA_SASL_PASSWORD|IOT_KAFKA_ADMIN_PASSWORD|IOT_POSTGRES_DSN|IOT_POSTGRES_READ_DSN|IOT_REDIS_PASSWORD|IOT_CLICKHOUSE_URL|IOT_MINIO_SECRET_KEY|IOT_OPS_GRAFANA_PASSWORD|IOT_BACKUP_RESTORE_TARGET_DSN|IOT_BACKUP_RESTORE_MINIO_SECRET_KEY|IOT_CAPACITY_POSTGRES_DSN|IOT_CAPACITY_CLICKHOUSE_URL)$/' "$file" | grep -Eq '^[A-Za-z_][A-Za-z0-9_]*=.*admin123'; then
    die "EnvFile 内部令牌不能使用服务工具默认密码"
  fi
}

write_env() {
  local destination="$1"
  local generated=0
  if [[ -n "$env_file" ]]; then
    [[ -f "$env_file" ]] || die "指定的 EnvFile 不存在：$env_file"
    cp "$env_file" "$destination"
  else
    generated=1
    local postgres_password="admin123"
    local redis_password="admin123"
    local clickhouse_password="admin123"
    local minio_password="admin123"
    local minio_dr_password="admin123"
    local jwt_secret="$(random_hex 32)"
    local admin_password="admin123"
    local harness_token="$(random_hex 32)"
    local backup_token="$(random_hex 32)"
    local emqx_password="admin123"
    local grafana_password="admin123"
    local ai_provider="deepseek"
    local harness_url="http://deepseek-harness:8091"
    cat > "$destination" <<EOF
# 自动生成的离线部署配置，请限制此文件权限。
SERVICE_ADMIN_USER=admin
SERVICE_ADMIN_PASSWORD=admin123
POSTGRES_PASSWORD=$postgres_password
REDIS_PASSWORD=$redis_password
CLICKHOUSE_PASSWORD=$clickhouse_password
MINIO_ROOT_USER=admin
MINIO_ROOT_PASSWORD=$minio_password
MINIO_DR_ROOT_USER=admin
MINIO_DR_ROOT_PASSWORD=$minio_dr_password
IOT_JWT_SECRET=$jwt_secret
IOT_ADMIN_USER=admin
IOT_ADMIN_PASSWORD=$admin_password
IOT_ADMIN_TENANTS=tenant_001
IOT_MQTT_TOOL_USERNAME=admin
IOT_MQTT_TOOL_PASSWORD=admin123
IOT_KAFKA_SASL_USERNAME=admin
IOT_KAFKA_SASL_PASSWORD=admin123
IOT_KAFKA_SASL_MECHANISM=SCRAM-SHA-256
IOT_KAFKA_ADMIN_URL=http://redpanda:9644
IOT_KAFKA_ADMIN_USERNAME=admin
IOT_KAFKA_ADMIN_PASSWORD=admin123
IOT_KAFKA_ADVERTISED_HOST=127.0.0.1
IOT_KAFKA_PUBLIC_BROKERS=127.0.0.1:19092
IOT_AI_PROVIDER=$ai_provider
IOT_AI_BASE_URL=https://api.deepseek.com
IOT_AI_MODEL=$deepseek_model
IOT_AI_API_KEY=
DEEPSEEK_API_KEY=
IOT_AI_HARNESS_URL=$harness_url
IOT_AI_HARNESS_TOKEN=$harness_token
IOT_AI_HARNESS_MCP_URL=http://platform-api:8080/mcp/harness
IOT_AI_HARNESS_PROVIDER=deepseek-official
IOT_AI_HARNESS_MODEL=$deepseek_model
IOT_AI_HARNESS_TIMEOUT=90s
IOT_AI_HARNESS_BUSINESS_TIMEOUT=4m
IOT_BACKUP_ADMIN_TOKEN=$backup_token
IOT_RAW_HIGH_FREQUENCY_INTERVAL_SEC=60
IOT_BACKUP_TIME=00:05
IOT_BACKUP_TIMEZONE=Asia/Shanghai
IOT_MQTT_WEBSOCKET_PUBLIC_URL=
IOT_DEVICE_HTTP_PUBLIC_URL=
IOT_DEVICE_MQTT_PUBLIC_URL=
IOT_PROCESS_ROLE=combined
IOT_ACCESS_GATEWAY_URL=
IOT_ACCESS_COORDINATION=false
IOT_ACCESS_NODE_URL=
IOT_WEB_PORT=8080
IOT_API_PORT=8081
IOT_CORS_ALLOWED_ORIGINS=http://localhost:8080,http://127.0.0.1:8080
EMQX_DASHBOARD_USER=admin
EMQX_DASHBOARD_PASSWORD=$emqx_password
IOT_EMQX_API_URL=http://emqx:18083
IOT_EMQX_API_KEY=$(random_hex 32)
IOT_EMQX_API_SECRET=$(random_hex 32)
GRAFANA_ADMIN_USER=admin
GRAFANA_ADMIN_PASSWORD=$grafana_password
EOF
    cat > "$(dirname -- "$destination")/OFFLINE-CREDENTIALS.txt" <<EOF
# 离线部署凭据
# 请将本文件视为密码文件，不要提交 Git 或公开传输。
平台管理员：admin
平台管理员密码：$admin_password
备份服务 Token：$backup_token
EMQX Dashboard：admin / $emqx_password
Grafana：admin / $grafana_password
PostgreSQL 密码：$postgres_password
Redis 密码：$redis_password
ClickHouse 密码：$clickhouse_password
RustFS（对象存储）密码：$minio_password
EOF
  fi

  set_env_value "$destination" IOT_PLATFORM_API_IMAGE iot-platform-api:offline
  set_env_value "$destination" IOT_PLATFORM_WEB_IMAGE iot-platform-web:offline
  set_env_value "$destination" IOT_BACKUP_IMAGE iot-platform-backup:offline
  set_env_value "$destination" IOT_DEEPSEEK_HARNESS_IMAGE iot-deepseek-harness:offline
  set_env_value "$destination" IOT_LOCAL_AI_IMAGE iot-local-ai:offline
  if (( include_reranker )); then
    set_env_value "$destination" IOT_LOCAL_RERANKER_IMAGE iot-local-reranker:offline
  fi
  if (( include_video )); then
    set_env_value "$destination" IOT_ZLMEDIAKIT_IMAGE iot-zlmediakit:offline
    [[ -n "$(env_value IOT_VIDEO_MEDIA_SECRET "$destination")" ]] || set_env_value "$destination" IOT_VIDEO_MEDIA_SECRET "$(random_hex 32)"
    [[ -n "$(env_value IOT_VIDEO_HOOK_SECRET "$destination")" ]] || set_env_value "$destination" IOT_VIDEO_HOOK_SECRET "$(random_hex 32)"
    [[ -n "$(env_value IOT_VIDEO_CREDENTIAL_KEY "$destination")" ]] || set_env_value "$destination" IOT_VIDEO_CREDENTIAL_KEY "$(head -c 32 /dev/urandom | base64 | tr -d '\n')"
    [[ -n "$(env_value IOT_VIDEO_TRANSCODE_ENABLED "$destination")" ]] || set_env_value "$destination" IOT_VIDEO_TRANSCODE_ENABLED true
    [[ -n "$(env_value IOT_VIDEO_RTC_EXTERN_IP "$destination")" ]] || set_env_value "$destination" IOT_VIDEO_RTC_EXTERN_IP ''
    if [[ "$(env_value IOT_VIDEO_MODULE "$destination")" == off ]]; then
      set_env_value "$destination" IOT_VIDEO_MEDIA_API_URL ''
    else
      set_env_value "$destination" IOT_VIDEO_MEDIA_API_URL http://zlmediakit:80
      set_env_value "$destination" IOT_VIDEO_MODULE on
    fi
  else
    set_env_value "$destination" IOT_VIDEO_MEDIA_API_URL ''
    set_env_value "$destination" IOT_VIDEO_MODULE off
  fi
  ensure_emqx_admin_env "$destination" "http://emqx:18083"
  ensure_metrics_token "$destination"
  ensure_service_tokens "$destination"
  ensure_kafka_bind_address "$destination"
  configure_deepseek_env "$destination" "$deepseek_model"
  configure_embedding_env "$destination"
  set_env_value "$destination" IOT_POSTGRES_IMAGE iot-platform-postgres:17-pgvector-0.8.1

  local ops_state=off clickhouse_state=off kafka_state=off rustfs_state=off redis_state=off reranker_state=off
  if (( include_ops )) && [[ "$(env_value IOT_OPS_MODULE "$destination")" != off ]]; then ops_state=on; fi
  if (( include_clickhouse )) && [[ "$(env_value IOT_CLICKHOUSE_MODULE "$destination")" != off ]]; then clickhouse_state=on; fi
  if (( include_kafka )) && [[ "$(env_value IOT_KAFKA_MODULE "$destination")" != off ]]; then kafka_state=on; fi
  if (( include_rustfs )) && [[ "$(env_value IOT_RUSTFS_MODULE "$destination")" != off ]]; then rustfs_state=on; fi
  if (( include_redis )); then redis_state=on; fi
  if (( include_reranker )); then reranker_state=on; fi

  apply_ops_module "$destination" "$ops_state"
  apply_clickhouse_module "$destination" "$clickhouse_state" 2>/dev/null
  apply_kafka_module "$destination" "$kafka_state"
  apply_rustfs_module "$destination" "$rustfs_state"
  apply_redis_module "$destination" "$redis_state"
  apply_reranker_module "$destination" "$reranker_state"

  if [[ "$(env_value IOT_CAPACITY_MODULE "$destination")" == on ]]; then
    bash "$script_dir/capacity-module.sh" prepare --mode offline --env-file "$destination" >/dev/null
  else
    bash "$script_dir/capacity-module.sh" unprepare --mode offline --env-file "$destination" >/dev/null
  fi
  annotate_deployment_env_file "$destination"

  if (( ! generated )); then
    cat > "$(dirname -- "$destination")/OFFLINE-CREDENTIALS.txt" <<EOF
凭据来自外部 EnvFile：$env_file
本文件不复制外部 EnvFile 的内容，请单独保管原始凭据。
EOF
  fi
  validate_env "$destination"
  printf '%s\n' "$generated"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --output-dir) output_dir="${2:-}"; shift 2 ;;
    --env-file) env_file="${2:-}"; shift 2 ;;
    --minimal) minimal=1; include_video=0; include_ops=0; include_clickhouse=0; include_kafka=0; include_rustfs=0; include_redis=0; include_reranker=0; shift ;;
    --without-video) include_video=0; shift ;;
    --without-ops) include_ops=0; shift ;;
    --without-clickhouse) include_clickhouse=0; shift ;;
    --without-kafka) include_kafka=0; shift ;;
    --without-rustfs) include_rustfs=0; shift ;;
    --with-redis) include_redis=1; shift ;;
    --with-reranker) include_reranker=1; shift ;;
    --legacy-kernel) legacy_kernel=1; shift ;;
    --deepseek-model) deepseek_model="${2:-}"; shift 2 ;;
    --skip-docker-runtime) skip_docker_runtime=1; shift ;;
    --skip-bundle-archive) skip_bundle_archive=1; shift ;;
    --target-os) target_os="${2:?缺少目标系统}"; shift 2 ;;
    --docker-packages-dir) docker_packages_dir="${2:?缺少系统依赖包目录}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) die "未知参数：$1；使用 --help 查看帮助" ;;
  esac
done

[[ "$deepseek_model" =~ ^[A-Za-z0-9][A-Za-z0-9._:/-]*$ ]] || die "DeepSeek 模型名称无效"
if (( ! skip_bundle_archive )); then
  command -v tar >/dev/null 2>&1 || die "生成完整离线包需要 tar；请安装，或使用 --skip-bundle-archive 只输出目录"
fi
command -v gzip >/dev/null 2>&1 || die "压缩离线镜像归档需要 gzip"
command -v docker >/dev/null 2>&1 || die "找不到 docker 命令"
docker info >/dev/null || die "Docker Engine 不可用，请先启动 Docker"

if [[ -n "$env_file" && "$env_file" != /* ]]; then
  env_file="$project_root/$env_file"
fi
if [[ "$output_dir" = /* ]]; then
  output_parent="$output_dir"
else
  output_parent="$project_root/$output_dir"
fi
mkdir -p "$output_parent"
case "$target_os" in generic|openeuler-24.03-lts-sp4) ;; *) die "不支持的 target-os：$target_os";; esac
if [ "$target_os" != generic ] && { (( skip_docker_runtime )) || [ -n "$docker_packages_dir" ]; }; then
  die '专用系统包不能与 skip-docker-runtime 或 docker-packages-dir 同时使用'
fi
bundle_root="$output_parent/iot-platform-offline-$(date +%Y%m%d-%H%M%S)-$(random_hex 3)"
mkdir -p "$bundle_root"

generated_credentials="$(write_env "$bundle_root/.env.offline")"
compose=(docker compose --project-name iot-platform-offline-build --env-file "$bundle_root/.env.offline"
  -f "$project_root/compose.yaml" -f "$project_root/compose.offline.yaml")
run_compose() {
  echo "> docker compose $*" >&2
  "${compose[@]}" "$@"
}
bundle_tar_partial=""
bundle_hash_partial=""
cleanup() {
  if [[ -n "$bundle_tar_partial" ]]; then rm -f -- "$bundle_tar_partial"; fi
  if [[ -n "$bundle_hash_partial" ]]; then rm -f -- "$bundle_hash_partial"; fi
  rm -f -- "$bundle_root/.images.tar.tmp"
}
trap cleanup EXIT

profiles=()
compose_profile_args=()
add_profile() {
  profiles+=("$1")
  compose_profile_args+=(--profile "$1")
}
add_profile harness
(( include_video )) && add_profile video
(( include_ops )) && add_profile ops
(( include_clickhouse )) && add_profile clickhouse
(( include_kafka )) && add_profile kafka
(( include_rustfs )) && add_profile rustfs
(( include_redis )) && add_profile redis
(( include_reranker )) && add_profile reranker

run_compose "${compose_profile_args[@]}" config --quiet
pull_services=(emqx)
(( include_rustfs )) && pull_services+=(rustfs)
(( include_kafka )) && pull_services+=(redpanda)
(( include_clickhouse )) && pull_services+=(clickhouse)
(( include_redis )) && pull_services+=(redis)
(( include_ops )) && pull_services+=(prometheus grafana loki alertmanager alloy node-exporter)

run_compose "${compose_profile_args[@]}" pull "${pull_services[@]}"
run_compose build --pull platform-api platform-web backup-service postgres embedding
if (( include_reranker )); then run_compose --profile reranker build --pull reranker; fi
if (( include_video )); then run_compose --profile video build --pull zlmediakit; fi

command -v git >/dev/null 2>&1 || die "打包 Harness 需要 Git"
sh "$script_dir/fetch-deepseek-harness.sh"
run_compose --profile harness build --pull deepseek-harness

mkdir -p "$bundle_root/scripts/lib"
cp "$script_dir/lib/docker-bootstrap.sh" "$bundle_root/scripts/lib/"
if (( ! skip_docker_runtime )); then
  runtime_arch="$(docker info --format '{{.Architecture}}')"
  prepare_docker_runtime "$bundle_root/docker-runtime" "$runtime_arch" "$legacy_kernel"
  if [ "$target_os" = openeuler-24.03-lts-sp4 ]; then
    prepare_openeuler_packages "$bundle_root/docker-runtime/packages" "$script_dir/lib/prepare-openeuler-packages.sh" "$runtime_arch"
  fi
  if [ -n "$docker_packages_dir" ]; then
    [ -d "$docker_packages_dir" ] || die "系统依赖包目录不存在：$docker_packages_dir"
    cp -R "$docker_packages_dir" "$bundle_root/docker-runtime/packages"
    for package in "$bundle_root/docker-runtime/packages/"*.rpm "$bundle_root/docker-runtime/packages/"*.deb \
      "$bundle_root/docker-runtime/packages/"RPM-GPG-KEY-* "$bundle_root/docker-runtime/packages/repodata/"*; do
      [ -f "$package" ] || continue
      case "$package" in *.sha256) continue;; esac
      docker_runtime_hash "$package" > "$package.sha256"
    done
  fi
fi
cp "$project_root/compose.yaml" "$bundle_root/"
cp "$project_root/compose.offline.yaml" "$bundle_root/"
cp "$project_root/compose.access.yaml" "$bundle_root/"
cp "$project_root/README.md" "$bundle_root/"
cp -R "$project_root/docs" "$bundle_root/"
mkdir -p "$bundle_root/deploy"
cp -R "$project_root/deploy/toolaccounts" "$bundle_root/deploy/"
# compose.yaml top-level configs reference ops/ Prometheus & Grafana config files.
cp -R "$project_root/ops" "$bundle_root/"
for lib_name in deployment.sh deployment.ps1 env-comments.sh env-comments.tsv; do
  cp "$script_dir/lib/$lib_name" "$bundle_root/scripts/lib/"
done
for script_name in video-module.sh video-module.ps1 capacity-module.sh capacity-module.ps1 deploy-offline.ps1 deploy-offline.sh generate-tls-cert.sh generate-tls-cert.ps1; do
  cp "$script_dir/$script_name" "$bundle_root/scripts/"
done

all_images_text="$("${compose[@]}" "${compose_profile_args[@]}" config --images | awk 'NF && !seen[$0]++' | sort -u)"
images=()
while IFS= read -r image; do
  [[ -n "$image" ]] && images+=("$image")
done <<< "$all_images_text"
(( ${#images[@]} > 0 )) || die "没有解析出可导出的镜像"
for image in "${images[@]}"; do
  docker image inspect "$image" >/dev/null || die "镜像不存在，无法导出：$image"
done

raw_archive_path="$bundle_root/.images.tar.tmp"
archive_path="$bundle_root/images.tar.gz"
run_docker save -o "$raw_archive_path" "${images[@]}"
gzip -c -6 "$raw_archive_path" > "$archive_path"
rm -f -- "$raw_archive_path"
archive_hash="$(sha256_file "$archive_path")"
printf '%s  images.tar.gz\n' "$archive_hash" > "$bundle_root/images.tar.gz.sha256"
printf '%s\n' "${profiles[@]}" > "$bundle_root/profiles.txt"

json_array() {
  local separator=""
  printf '['
  for value in "$@"; do
    printf '%s"%s"' "$separator" "$value"
    separator=,
  done
  printf ']'
}

commit="$(cd "$project_root" && git rev-parse HEAD 2>/dev/null || printf 'unknown')"
profiles_json="$(json_array "${profiles[@]}")"
images_json="$(json_array "${images[@]}")"
bundle_arch="$(docker info --format '{{.Architecture}}')"
local_ai_desc="llama.cpp b11382: bge-m3 (embedding, Q4_K_M)"
(( include_reranker )) && local_ai_desc="llama.cpp b11382: bge-m3 (embedding, Q4_K_M), bge-reranker-v2-m3 (rerank, Q8_0)"
cat > "$bundle_root/manifest.json" <<EOF
{
  "format": 1,
  "project": "iot-platform",
  "targetOS": "$target_os",
  "createdAtUtc": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "gitCommit": "${commit//$'\n'/}",
  "profiles": $profiles_json,
  "images": $images_json,
  "imageArchive": "images.tar.gz",
  "imageArchiveSha256": "$archive_hash",
  "envFile": ".env.offline",
  "composeFiles": ["compose.yaml", "compose.offline.yaml"],
  "aiProvider": "deepseek",
  "aiModel": "$deepseek_model",
  "aiRequiresInternet": true,
  "arch": "$bundle_arch",
  "knowledgeStore": "postgres-pgvector",
  "embeddingRequiresInternet": false,
  "localAI": "$local_ai_desc",
  "minimal": $( (( minimal )) && echo true || echo false ),
  "generatedCredentials": $([[ "$generated_credentials" = 1 ]] && echo true || echo false)
}
EOF

bundle_tar=""
if (( ! skip_bundle_archive )); then
  bundle_tar="${bundle_root}.tar"
  bundle_tar_partial="${bundle_tar}.partial"
  bundle_hash_partial="${bundle_tar}.sha256.partial"
  echo "正在归档完整离线包：$bundle_tar"
  tar -cf "$bundle_tar_partial" -C "$output_parent" "$(basename -- "$bundle_root")"
  bundle_tar_hash="$(sha256_file "$bundle_tar_partial")"
  printf '%s  %s\n' "$bundle_tar_hash" "$(basename -- "$bundle_tar")" > "$bundle_hash_partial"
  mv -- "$bundle_tar_partial" "$bundle_tar"
  mv -- "$bundle_hash_partial" "${bundle_tar}.sha256"
fi

echo ""
echo "离线包已生成：$bundle_root"
if [[ -n "$bundle_tar" ]]; then
  echo "完整归档：$bundle_tar"
  echo "归档校验：${bundle_tar}.sha256"
  echo "上传归档和校验文件后，先校验 SHA256，再用 tar -xf 解包，进入解出的目录部署。"
fi
echo "镜像数量：${#images[@]}"
du -h "$archive_path" | awk '{print "镜像包大小：" $1}'
echo "部署方式：Linux/macOS 运行 bash scripts/deploy-offline.sh；Windows 运行 powershell -ExecutionPolicy Bypass -File scripts/deploy-offline.ps1"
if [[ "$generated_credentials" = 1 ]]; then
  echo "自动生成的凭据：$bundle_root/OFFLINE-CREDENTIALS.txt"
fi
