#!/usr/bin/env bash
# Shared helpers. Do not source dotenv: user values are data, never shell code.
deployment_lib_dir="$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
source "$deployment_lib_dir/env-comments.sh"
unset deployment_lib_dir

deployment_secret() {
  # od is provided by both GNU coreutils and macOS. No OpenSSL dependency.
  od -An -N32 -tx1 /dev/urandom | tr -d ' \n'
}

ensure_deployment_env() {
  local env_path="$1"
  if [ -f "$env_path" ]; then
    printf '保留已有配置：%s\n' "$env_path"
    return
  fi
  [ ! -e "$env_path" ] || { printf '配置路径不是文件：%s\n' "$env_path" >&2; return 1; }
  local defaults
  defaults="$(cat <<EOF
SERVICE_ADMIN_USER=admin
SERVICE_ADMIN_PASSWORD=admin123
POSTGRES_PASSWORD=admin123
REDIS_PASSWORD=admin123
CLICKHOUSE_PASSWORD=admin123
MINIO_ROOT_USER=admin
MINIO_ROOT_PASSWORD=admin123
MINIO_DR_ROOT_USER=admin
MINIO_DR_ROOT_PASSWORD=admin123
EMQX_DASHBOARD_USER=admin
EMQX_DASHBOARD_PASSWORD=admin123
GRAFANA_ADMIN_USER=admin
GRAFANA_ADMIN_PASSWORD=admin123
IOT_JWT_SECRET=$(deployment_secret)
IOT_ADMIN_USER=admin
IOT_ADMIN_PASSWORD=admin123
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
IOT_AI_HARNESS_TOKEN=$(deployment_secret)
IOT_EMBEDDING_API_KEY=
IOT_BACKUP_ADMIN_TOKEN=$(deployment_secret)
GB26875_CONTROL_TOKEN=$(deployment_secret)
IOT_HTTP_ADDR=:8081
IOT_WEB_PORT=8080
IOT_API_PORT=8081
IOT_CORS_ALLOWED_ORIGINS=http://localhost:8080,http://127.0.0.1:8080,http://localhost:5173,http://127.0.0.1:5173
IOT_AI_PROVIDER=deepseek
IOT_AI_BASE_URL=https://api.deepseek.com
IOT_AI_MODEL=deepseek-flash
IOT_AI_API_KEY=
DEEPSEEK_API_KEY=
DEEPSEEK_BASE_URL=https://api.deepseek.com
IOT_AI_HARNESS_URL=http://deepseek-harness:8091
IOT_AI_HARNESS_MCP_URL=http://platform-api:8080/mcp/harness
IOT_AI_HARNESS_PROVIDER=deepseek-official
IOT_AI_HARNESS_MODEL=deepseek-flash
IOT_BACKUP_TIME=00:05
IOT_BACKUP_ENABLED=true
IOT_BACKUP_TIMEZONE=Asia/Shanghai
EOF
)"
  mkdir -p -- "$(dirname -- "$env_path")"
  # noclobber protects existing files, including concurrent script invocations.
  (umask 077; set -o noclobber; {
    printf '# 此配置只在首次部署时生成，后续运行不会轮换凭据。\n'
    printf '# 文件包含敏感凭据，请勿提交到 Git 或公开分享。\n'
    printf '%s\n' "$defaults"
  } > "$env_path") || return 1
  printf '已生成配置：%s（服务工具账号使用配置默认值，内部令牌随机生成）。\n' "$env_path"
}

get_deployment_env_file_value() {
  local env_path="$1" key="$2"
  awk -v key="$key" '
    { sub(/\r$/, ""); line=$0; sub(/^[[:space:]]*(export[[:space:]]+)?/, "", line) }
    line ~ "^" key "[[:space:]]*=" {
      sub(/^[^=]*=[[:space:]]*/, "", line)
      quote=substr(line,1,1)
      if (quote == "\047" || quote == "\042") {
        line=substr(line,2); end=index(line,quote); if (end) line=substr(line,1,end-1)
      } else { sub(/[[:space:]]+#.*$/, "", line); sub(/[[:space:]]*$/, "", line) }
      value=line
    }
    END { print value }
  ' "$env_path"
}

get_deployment_env_value() {
  local env_path="$1" key="$2"
  if printenv "$key" >/dev/null 2>&1; then printenv "$key"; return; fi
  get_deployment_env_file_value "$env_path" "$key"
}

set_deployment_env_value() {
  local env_path="$1" key="$2" value="$3" tmp
  if [[ ! "$key" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || [[ "$value" == *$'\n'* || "$value" == *$'\r'* ]]; then
    echo '环境变量名称或值包含不支持的字符。' >&2; return 1
  fi
  # Keep values literal, including backslashes; never evaluate dotenv content.
  tmp="$(mktemp "${env_path}.tmp.XXXXXX")" || return 1
  if DEPLOYMENT_ENV_VALUE="$value" awk -v key="$key" '
    BEGIN { value=ENVIRON["DEPLOYMENT_ENV_VALUE"] }
    { clean=$0; sub(/^[[:space:]]*(export[[:space:]]+)?/, "", clean) }
    clean ~ "^" key "[[:space:]]*=" { if (!found++) print key "=" value; next }
    { print }
    END { if (!found) print key "=" value }
  ' "$env_path" > "$tmp"; then
    mv -- "$tmp" "$env_path"
  else
    rm -f -- "$tmp"
    return 1
  fi
}

deployment_sha256_file() {
  local target="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$target" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$target" | awk '{print tolower($1)}'
  else
    echo '找不到 sha256sum 或 shasum，无法计算 SHA256。' >&2
    return 1
  fi
}

assert_docker_available() {
  command -v docker >/dev/null 2>&1 || { echo '找不到 docker，请先安装 Docker Engine/Desktop 和 Compose v2。' >&2; return 1; }
  docker info >/dev/null 2>&1 || { echo 'Docker Engine 不可用，请先启动 Docker。' >&2; return 1; }
  docker compose version >/dev/null 2>&1 || { echo 'Docker Compose v2 不可用，请先安装或升级。' >&2; return 1; }
}

run_docker() {
  docker "$@" || { local result=$?; printf 'Docker 命令失败，退出码 %s。\n' "$result" >&2; return "$result"; }
}

# deployment_image_repository strips the tag from an image reference; a
# registry port such as host:5000/name is kept.
deployment_image_repository() {
  local image="${1%%@*}"
  case "${image##*/}" in *:*) printf '%s' "${image%:*}";; *) printf '%s' "$image";; esac
}

# tag_deployment_rollback TAG COMPOSE_ARGS... -- SERVICES... tags the image each
# running container of SERVICES uses as <repository>:TAG and prints the
# commands that put it back. A first deployment has nothing to keep.
tag_deployment_rollback() {
  local tag="$1" service container id name repo
  shift
  local -a compose=()
  while [ "$#" -gt 0 ] && [ "$1" != -- ]; do compose+=("$1"); shift; done
  [ "$#" -gt 0 ] && shift
  for service in "$@"; do
    container="$(docker "${compose[@]}" ps -a -q "$service" 2>/dev/null | head -n 1)" || true
    [ -n "$container" ] || continue
    read -r id name < <(docker inspect --format '{{.Image}} {{.Config.Image}}' "$container" 2>/dev/null) || continue
    [ -n "${id:-}" ] && [ -n "${name:-}" ] || continue
    repo="$(deployment_image_repository "$name")"
    if docker image tag "$id" "$repo:$tag" >/dev/null 2>&1; then
      printf 'docker image tag %s:%s %s\n' "$repo" "$tag" "$name"
    fi
  done
}

# print_deployment_rollback COMMANDS COMPOSE_ARGS... explains a failed start.
print_deployment_rollback() {
  local commands="$1"
  shift
  echo '服务未在时限内全部启动或通过健康检查。用相同的 Compose 项目和配置参数检查 ps / logs。' >&2
  [ -n "$commands" ] || return 0
  echo '如需回到本次部署前的镜像，依次执行：' >&2
  printf '%s\n' "$commands" >&2
  printf 'docker %s up -d --no-build --pull never\n' "$(printf '%q ' "$@")" >&2
  echo '数据库迁移只向前执行：新版本已完成迁移时旧镜像可能无法启动，需按 docs/OPERATIONS.md 用升级前的整库备份恢复。' >&2
}

# prune_deployment_rollback COMMANDS keeps the two newest prev-* tags of each
# repository named in COMMANDS so old images do not accumulate.
prune_deployment_rollback() {
  local line repo old
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    repo="${line#docker image tag }"
    repo="$(deployment_image_repository "${repo%% *}")"
    while IFS= read -r old; do
      [ -n "$old" ] && docker image rm "$repo:$old" >/dev/null 2>&1 || true
    done < <(docker image ls --format '{{.Tag}}' "$repo" 2>/dev/null | grep '^prev-' | sort -r | tail -n +3)
  done <<< "$1"
}

wait_deployment_http() {
  local url="$1" deadline=$((SECONDS + ${2:-180}))
  command -v curl >/dev/null 2>&1 || { echo '健康检查需要 curl，请先安装。' >&2; return 1; }
  while [ "$SECONDS" -lt "$deadline" ]; do
    if [ "$(curl --silent --output /dev/null --max-time 5 --write-out '%{http_code}' "$url" || true)" = 200 ]; then
      printf '健康检查通过：%s\n' "$url"
      return
    fi
    sleep 2
  done
  printf '健康检查超时：%s。请用相同的 Compose 项目和配置参数检查 ps / logs。\n' "$url" >&2
  return 1
}

has_deployment_env_key() {
  grep -Eq "^[[:space:]]*(export[[:space:]]+)?$2[[:space:]]*=" "$1" 2>/dev/null
}

# ensure_metrics_token gives an existing deployment a /metrics token once;
# an operator who removed the token by setting it empty keeps that choice.
ensure_metrics_token() {
  has_deployment_env_key "$1" IOT_METRICS_TOKEN || set_deployment_env_value "$1" IOT_METRICS_TOKEN "$(deployment_secret)"
}

# ensure_service_tokens replaces missing or published placeholder service
# tokens (Harness gateway, backup restore API) with generated secrets; the
# platform refuses placeholders outside development mode.
ensure_service_tokens() {
  local key value entry
  for key in IOT_AI_HARNESS_TOKEN IOT_BACKUP_ADMIN_TOKEN; do
    value="$(get_deployment_env_value "$1" "$key")"
    if [[ ${#value} -lt 32 || "$value" == *change-me* ]]; then
      set_deployment_env_value "$1" "$key" "$(deployment_secret)"
    fi
  done
  # compose.yaml passes these to the platform as Compose secrets, which fail
  # when the variable is missing; older files get the previous defaults.
  for entry in POSTGRES_PASSWORD=admin123 DEEPSEEK_API_KEY= IOT_VIDEO_CREDENTIAL_KEY=; do
    key="${entry%%=*}"
    grep -Eq "^[[:space:]]*(export[[:space:]]+)?$key[[:space:]]*=" "$1" 2>/dev/null || set_deployment_env_value "$1" "$key" "${entry#*=}"
  done
}

# Knowledge vectors and reranking use the embedding / reranker services
# deployed with the platform. Earlier releases defaulted to the DashScope
# cloud API; that default is replaced, an operator-chosen API is kept.
# Arguments: env file, embedding URL, rerank URL, extra local hosts (optional).
configure_embedding_env() {
  local env_path="$1" embedding_url="${2:-http://embedding:8080/v1}" rerank_url="${3:-}" extra_hosts="${4:-}" url model hosts
  url="$(get_deployment_env_value "$env_path" IOT_EMBEDDING_URL)"
  model="$(get_deployment_env_value "$env_path" IOT_EMBEDDING_MODEL)"
  case "$url" in
    ''|https://dashscope.aliyuncs.com/compatible-mode/v1|http://embedding:8080/v1|http://*:18093/v1)
      [ "$url" != https://dashscope.aliyuncs.com/compatible-mode/v1 ] || echo '提示：知识库向量计算改为随平台部署的 embedding 服务（bge-m3），已有文档会在后台自动重建索引。若“模型管理”里保存过云端向量配置，请在该页切换为本地服务。' >&2
      set_deployment_env_value "$env_path" IOT_EMBEDDING_URL "$embedding_url"
      case "$model" in ''|text-embedding-v4) set_deployment_env_value "$env_path" IOT_EMBEDDING_MODEL bge-m3 ;; esac ;;
  esac
  [ -n "$(get_deployment_env_value "$env_path" IOT_EMBEDDING_DIMENSIONS)" ] || set_deployment_env_value "$env_path" IOT_EMBEDDING_DIMENSIONS 1024
  [ -n "$(get_deployment_env_value "$env_path" IOT_EMBEDDING_BATCH_SIZE)" ] || set_deployment_env_value "$env_path" IOT_EMBEDDING_BATCH_SIZE 10
  has_deployment_env_key "$env_path" IOT_EMBEDDING_API_KEY || set_deployment_env_value "$env_path" IOT_EMBEDDING_API_KEY ''
  if ! has_deployment_env_key "$env_path" IOT_RERANK_URL || [[ "$(get_deployment_env_value "$env_path" IOT_RERANK_URL)" == http://*:18094 ]]; then
    set_deployment_env_value "$env_path" IOT_RERANK_URL "$rerank_url"
  fi
  hosts="embedding,reranker${extra_hosts:+,$extra_hosts}"
  set_deployment_env_value "$env_path" IOT_LOCAL_AI_HOSTS "$hosts"
}

# Deployment inference defaults to the DeepSeek cloud API; another
# OpenAI-compatible external API is selected later in 模型管理.
configure_deepseek_env() {
  local env_path="$1" model="${2:-deepseek-flash}" old_provider key
  old_provider="$(get_deployment_env_value "$env_path" IOT_AI_PROVIDER)"
  key="$(get_deployment_env_value "$env_path" DEEPSEEK_API_KEY)"
  if [ -z "$key" ] && [ "$old_provider" = deepseek ]; then
    key="$(get_deployment_env_value "$env_path" IOT_AI_API_KEY)"
  fi
  if [[ "$key" == *"'"* || "$key" == *$'\n'* || "$key" == *$'\r'* ]]; then
    echo 'DeepSeek API Key 含不支持的引号或换行。' >&2; return 1
  fi
  set_deployment_env_value "$env_path" DEEPSEEK_API_KEY "'$key'"
  set_deployment_env_value "$env_path" IOT_AI_API_KEY ''
  set_deployment_env_value "$env_path" DEEPSEEK_BASE_URL https://api.deepseek.com
  set_deployment_env_value "$env_path" IOT_AI_PROVIDER deepseek
  set_deployment_env_value "$env_path" IOT_AI_BASE_URL https://api.deepseek.com
  set_deployment_env_value "$env_path" IOT_AI_MODEL "$model"
  set_deployment_env_value "$env_path" IOT_AI_HARNESS_PROVIDER deepseek-official
  set_deployment_env_value "$env_path" IOT_AI_HARNESS_MODEL "$model"
  if [ -z "$key" ]; then
    echo '提示：请填写 DEEPSEEK_API_KEY，或启动后在“模型管理”填写密钥并保存（连接测试可选）；未配置前 AI 功能不可用。' >&2
  fi
}

# Add the platform's own management credentials once; never rotate an existing key.
# Kafka's external listener binds to 127.0.0.1 by default. An existing
# environment that already handed consumers a non-local address keeps it open.
ensure_kafka_bind_address() {
  local env_path="$1" broker
  [ -z "$(get_deployment_env_value "$env_path" KAFKA_BIND_ADDRESS)" ] || return 0
  for broker in $(get_deployment_env_value "$env_path" IOT_KAFKA_PUBLIC_BROKERS | tr ',' ' '); do
    case "$broker" in
      127.0.0.1:*|localhost:*|'[::1]':*) ;;
      *) set_deployment_env_value "$env_path" KAFKA_BIND_ADDRESS 0.0.0.0
         printf 'Kafka 对外地址为 %s，保留外部监听（KAFKA_BIND_ADDRESS=0.0.0.0）。\n' "$broker"
         return 0 ;;
    esac
  done
}

ensure_emqx_admin_env() {
  local env_path="$1" default_url="$2" api_key api_secret
  api_key="$(get_deployment_env_value "$env_path" IOT_EMQX_API_KEY)"
  api_secret="$(get_deployment_env_value "$env_path" IOT_EMQX_API_SECRET)"
  if [ -z "$api_key" ] && [ -z "$api_secret" ]; then
    set_deployment_env_value "$env_path" IOT_EMQX_API_KEY "$(deployment_secret)"
    set_deployment_env_value "$env_path" IOT_EMQX_API_SECRET "$(deployment_secret)"
  elif [ -z "$api_key" ] || [ -z "$api_secret" ]; then
    echo 'EMQX 管理凭据不完整，请同时配置 IOT_EMQX_API_KEY 和 IOT_EMQX_API_SECRET。' >&2
    return 1
  fi
  [ -n "$(get_deployment_env_value "$env_path" IOT_EMQX_API_URL)" ] || set_deployment_env_value "$env_path" IOT_EMQX_API_URL "$default_url"
}

# apply_ops_module turns the monitoring stack (compose profile "ops":
# Prometheus, Loki, Alloy, Grafana, Alertmanager, node-exporter) on or off.
# Off clears the API's component URLs, so the operations center reports the
# components as not deployed instead of unreachable.
apply_ops_module() {
  local env_file="$1" state="$2" profiles key
  profiles="$(get_deployment_env_value "$env_file" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx ops | grep -v '^$' || true)"
  if [ "$state" = on ]; then
    profiles="$(printf '%s\nops\n' "$profiles" | grep -v '^$')"
    set_deployment_env_value "$env_file" IOT_OPS_MODULE on
    for key in IOT_OPS_PROMETHEUS_URL:http://prometheus:9090 IOT_OPS_LOKI_URL:http://loki:3100 IOT_OPS_GRAFANA_URL:http://grafana:3000 IOT_OPS_ALERTMANAGER_URL:http://alertmanager:9093; do
      [ -n "$(get_deployment_env_value "$env_file" "${key%%:*}")" ] || set_deployment_env_value "$env_file" "${key%%:*}" "${key#*:}"
    done
  else
    set_deployment_env_value "$env_file" IOT_OPS_MODULE off
    for key in IOT_OPS_PROMETHEUS_URL IOT_OPS_LOKI_URL IOT_OPS_GRAFANA_URL IOT_OPS_ALERTMANAGER_URL; do
      set_deployment_env_value "$env_file" "$key" ''
    done
  fi
  set_deployment_env_value "$env_file" COMPOSE_PROFILES "$(printf '%s' "$profiles" | paste -sd, -)"
}

unset_deployment_env_value() {
  local env_path="$1" key="$2" tmp
  tmp="$(mktemp "${env_path}.tmp.XXXXXX")" || return 1
  if awk -v key="$key" '{ clean=$0; sub(/^[[:space:]]*(export[[:space:]]+)?/, "", clean) } clean ~ "^" key "[[:space:]]*=" { next } { print }' "$env_path" > "$tmp"; then
    mv -- "$tmp" "$env_path"
  else
    rm -f -- "$tmp"
    return 1
  fi
}

# apply_clickhouse_module turns ClickHouse (compose profile "clickhouse") on
# or off. Off clears IOT_CLICKHOUSE_URL, so the platform keeps raw messages
# and telemetry in PostgreSQL; on drops an empty URL so Compose supplies the
# bundled server's address again (a custom URL is kept).
apply_clickhouse_module() {
  local env_file="$1" state="$2" profiles previous
  previous="$(get_deployment_env_value "$env_file" IOT_CLICKHOUSE_MODULE)"
  profiles="$(get_deployment_env_value "$env_file" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx clickhouse | grep -v '^$' || true)"
  if [ "$state" = on ]; then
    profiles="$(printf '%s\nclickhouse\n' "$profiles" | grep -v '^$')"
    set_deployment_env_value "$env_file" IOT_CLICKHOUSE_MODULE on
    [ -n "$(get_deployment_env_value "$env_file" IOT_CLICKHOUSE_URL)" ] || unset_deployment_env_value "$env_file" IOT_CLICKHOUSE_URL
  else
    set_deployment_env_value "$env_file" IOT_CLICKHOUSE_MODULE off
    set_deployment_env_value "$env_file" IOT_CLICKHOUSE_URL ''
    if [ "$previous" != off ]; then
      echo '提示：关闭 ClickHouse 后，已存入 ClickHouse 的高频原文、遥测历史与属性上报的属性不再可读（数据卷保留，重新开启后恢复）；新数据写入 PostgreSQL。' >&2
    fi
  fi
  set_deployment_env_value "$env_file" COMPOSE_PROFILES "$(printf '%s' "$profiles" | paste -sd, -)"
}

apply_reranker_module() {
  local env_file="$1" state="$2" default_url="${3:-http://reranker:8080}" profiles current
  profiles="$(get_deployment_env_value "$env_file" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx reranker | grep -v '^$' || true)"
  current="$(get_deployment_env_value "$env_file" IOT_RERANK_URL)"
  if [ "$state" = on ]; then
    profiles="$(printf '%s\nreranker\n' "$profiles" | grep -v '^$')"
    set_deployment_env_value "$env_file" IOT_RERANKER_MODULE on
    case "$current" in ''|http://reranker:8080|http://*:18094) set_deployment_env_value "$env_file" IOT_RERANK_URL "$default_url" ;; esac
  else
    set_deployment_env_value "$env_file" IOT_RERANKER_MODULE off
    case "$current" in ''|http://reranker:8080|http://*:18094) set_deployment_env_value "$env_file" IOT_RERANK_URL '' ;; esac
  fi
  set_deployment_env_value "$env_file" COMPOSE_PROFILES "$(printf '%s' "$profiles" | paste -sd, -)"
}

apply_redis_module() {
  local env_file="$1" state="$2" default_addr="${3:-redis:6379}" profiles current
  profiles="$(get_deployment_env_value "$env_file" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx redis | grep -v '^$' || true)"
  current="$(get_deployment_env_value "$env_file" IOT_REDIS_ADDR)"
  if [ "$state" = on ]; then
    profiles="$(printf '%s\nredis\n' "$profiles" | grep -v '^$')"
    set_deployment_env_value "$env_file" IOT_REDIS_MODULE on
    [ -n "$current" ] || set_deployment_env_value "$env_file" IOT_REDIS_ADDR "$default_addr"
  else
    set_deployment_env_value "$env_file" IOT_REDIS_MODULE off
    set_deployment_env_value "$env_file" IOT_REDIS_ADDR ''
  fi
  set_deployment_env_value "$env_file" COMPOSE_PROFILES "$(printf '%s' "$profiles" | paste -sd, -)"
}

apply_kafka_module() {
  local env_file="$1" state="$2" default_brokers="${3:-}" default_admin="${4:-http://redpanda:9644}" profiles
  profiles="$(get_deployment_env_value "$env_file" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx kafka | grep -v '^$' || true)"
  if [ "$state" = on ]; then
    profiles="$(printf '%s\nkafka\n' "$profiles" | grep -v '^$')"
    set_deployment_env_value "$env_file" IOT_KAFKA_MODULE on
    if [ -z "$(get_deployment_env_value "$env_file" IOT_KAFKA_BROKERS)" ]; then
      if [ -n "$default_brokers" ]; then
        set_deployment_env_value "$env_file" IOT_KAFKA_BROKERS "$default_brokers"
      else
        unset_deployment_env_value "$env_file" IOT_KAFKA_BROKERS
      fi
    fi
    [ -n "$(get_deployment_env_value "$env_file" IOT_KAFKA_ADMIN_URL)" ] || set_deployment_env_value "$env_file" IOT_KAFKA_ADMIN_URL "$default_admin"
  else
    set_deployment_env_value "$env_file" IOT_KAFKA_MODULE off
    set_deployment_env_value "$env_file" IOT_KAFKA_BROKERS ''
    set_deployment_env_value "$env_file" IOT_KAFKA_ADMIN_URL ''
  fi
  set_deployment_env_value "$env_file" COMPOSE_PROFILES "$(printf '%s' "$profiles" | paste -sd, -)"
}

apply_rustfs_module() {
  local env_file="$1" state="$2" default_endpoint="${3:-}" profiles
  profiles="$(get_deployment_env_value "$env_file" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx rustfs | grep -v '^$' || true)"
  if [ "$state" = on ]; then
    profiles="$(printf '%s\nrustfs\n' "$profiles" | grep -v '^$')"
    set_deployment_env_value "$env_file" IOT_RUSTFS_MODULE on
    if [ -z "$(get_deployment_env_value "$env_file" IOT_MINIO_ENDPOINT)" ]; then
      if [ -n "$default_endpoint" ]; then
        set_deployment_env_value "$env_file" IOT_MINIO_ENDPOINT "$default_endpoint"
      else
        unset_deployment_env_value "$env_file" IOT_MINIO_ENDPOINT
      fi
    fi
  else
    set_deployment_env_value "$env_file" IOT_RUSTFS_MODULE off
    set_deployment_env_value "$env_file" IOT_MINIO_ENDPOINT ''
  fi
  set_deployment_env_value "$env_file" COMPOSE_PROFILES "$(printf '%s' "$profiles" | paste -sd, -)"
}
