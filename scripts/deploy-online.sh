#!/usr/bin/env bash
set -Eeuo pipefail
script_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
project_root="$(dirname -- "$script_dir")"
# shellcheck source=lib/deployment.sh
source "$script_dir/lib/deployment.sh"

env_file='.env.online'
project_name='iot-platform-online'
health_timeout=180
minimal=0
video=keep
capacity=keep
ops=keep
clickhouse=keep
kafka=keep
rustfs=keep
redis=keep
reranker=keep
while [ "$#" -gt 0 ]; do
  case "$1" in
    --env-file|--project-name|--health-timeout)
      [ "$#" -ge 2 ] && [ -n "$2" ] || { printf '参数缺少值：%s\n' "$1" >&2; exit 1; }
      case "$1" in --env-file) env_file="$2";; --project-name) project_name="$2";; --health-timeout) health_timeout="$2";; esac
      shift 2;;
    --minimal) minimal=1; shift ;;
    --video) [ "$#" -ge 2 ] || { echo '--video 需要 on 或 off。' >&2; exit 1; }; video="$2"; shift 2;;
    --capacity) [ "$#" -ge 2 ] || { echo '--capacity 需要 on 或 off。' >&2; exit 1; }; capacity="$2"; shift 2;;
    --ops) [ "$#" -ge 2 ] || { echo '--ops 需要 on 或 off。' >&2; exit 1; }; ops="$2"; shift 2;;
    --clickhouse) [ "$#" -ge 2 ] || { echo '--clickhouse 需要 on 或 off。' >&2; exit 1; }; clickhouse="$2"; shift 2;;
    --kafka) [ "$#" -ge 2 ] || { echo '--kafka 需要 on 或 off。' >&2; exit 1; }; kafka="$2"; shift 2;;
    --rustfs) [ "$#" -ge 2 ] || { echo '--rustfs 需要 on 或 off。' >&2; exit 1; }; rustfs="$2"; shift 2;;
    --redis) [ "$#" -ge 2 ] || { echo '--redis 需要 on 或 off。' >&2; exit 1; }; redis="$2"; shift 2;;
    --reranker) [ "$#" -ge 2 ] || { echo '--reranker 需要 on 或 off。' >&2; exit 1; }; reranker="$2"; shift 2;;
    -h|--help)
      cat <<'EOF'
用法：bash scripts/deploy-online.sh [选项]
  --env-file PATH       配置文件（默认 .env.online；已有凭据保留）
  --project-name NAME   Docker Compose 项目（默认 iot-platform-online）
  --health-timeout SEC  每项 HTTP 健康检查超时（默认 180 秒）
  --minimal             极致单机轻量化：仅启动 PostgreSQL、EMQX、应用/Harness、embedding 与备份服务
  --video on|off        部署或关闭摄像头直播媒体服务；省略时沿用上次选择，新环境默认开启
  --capacity on|off     部署或关闭容量测试模块；省略时沿用上次选择，新环境默认关闭
  --ops on|off          部署或关闭监控组件（Prometheus、Loki、Grafana、Alertmanager 等）；新环境默认开启
  --clickhouse on|off   部署或关闭 ClickHouse（高频原文与遥测）；关闭后写 PostgreSQL；新环境默认开启
  --kafka on|off        部署或关闭 Redpanda（Kafka）；关闭后自动使用 PostgreSQL 持久事件队列
  --rustfs on|off       部署或关闭 RustFS（S3 对象存储）；关闭后归档与备份使用本地数据卷
  --redis on|off        部署或关闭 Redis 热点缓存与共享限流；单机默认关闭
  --reranker on|off     部署或关闭知识库重排服务（bge-reranker-v2-m3）；默认关闭以节省内存与体积
EOF
      exit 0;;
    *) printf '未知参数：%s\n' "$1" >&2; exit 1;;
  esac
done
[[ "$project_name" =~ ^[a-z0-9][a-z0-9_-]*$ ]] || { echo '项目名只能包含小写字母、数字、下划线和短横线，且以字母或数字开头。' >&2; exit 1; }
[[ "$health_timeout" =~ ^[1-9][0-9]*$ ]] || { echo '健康检查超时必须是正整数。' >&2; exit 1; }
for pair in "video:$video" "capacity:$capacity" "ops:$ops" "clickhouse:$clickhouse" "kafka:$kafka" "rustfs:$rustfs" "redis:$redis" "reranker:$reranker"; do
  case "${pair#*:}" in keep|on|off) ;; *) printf '--%s 只能是 on 或 off。\n' "${pair%%:*}" >&2; exit 1;; esac
done
if [ "$minimal" = 1 ]; then
  [ "$video" != keep ] || video=off
  [ "$capacity" != keep ] || capacity=off
  [ "$ops" != keep ] || ops=off
  [ "$clickhouse" != keep ] || clickhouse=off
  [ "$kafka" != keep ] || kafka=off
  [ "$rustfs" != keep ] || rustfs=off
  [ "$redis" != keep ] || redis=off
  [ "$reranker" != keep ] || reranker=off
fi
case "$env_file" in /*|[A-Za-z]:[\\/]*) ;; *) env_file="$project_root/$env_file";; esac
source "$script_dir/lib/docker-bootstrap.sh"
ensure_deployment_docker online
assert_docker_available
command -v curl >/dev/null 2>&1 || { echo '健康检查需要 curl，请先安装。' >&2; exit 1; }
ensure_deployment_env "$env_file"
ensure_emqx_admin_env "$env_file" "http://emqx:18083"
ensure_metrics_token "$env_file"
ensure_service_tokens "$env_file"
ensure_kafka_bind_address "$env_file"
mkdir -p "$project_root/tls"
configure_deepseek_env "$env_file"
configure_embedding_env "$env_file"

[ -n "$(get_deployment_env_value "$env_file" IOT_AI_HARNESS_URL)" ] || set_deployment_env_value "$env_file" IOT_AI_HARNESS_URL http://deepseek-harness:8091
[ -n "$(get_deployment_env_value "$env_file" IOT_AI_HARNESS_MCP_URL)" ] || set_deployment_env_value "$env_file" IOT_AI_HARNESS_MCP_URL http://platform-api:8080/mcp/harness

if [ "$video" = keep ]; then
  video=on
  [ "$(get_deployment_env_value "$env_file" IOT_VIDEO_MODULE)" = off ] && video=off
fi
if [ "$video" = on ]; then
  bash "$script_dir/video-module.sh" prepare --mode online --env-file "$env_file" --project-name "$project_name"
else
  set_deployment_env_value "$env_file" IOT_VIDEO_MEDIA_API_URL ''
  set_deployment_env_value "$env_file" IOT_VIDEO_MODULE off
  profiles="$(get_deployment_env_value "$env_file" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx video | paste -sd, - || true)"
  set_deployment_env_value "$env_file" COMPOSE_PROFILES "$profiles"
fi

if [ "$ops" = keep ]; then
  ops=on
  [ "$(get_deployment_env_value "$env_file" IOT_OPS_MODULE)" = off ] && ops=off
fi
apply_ops_module "$env_file" "$ops"

if [ "$clickhouse" = keep ]; then
  clickhouse=on
  [ "$(get_deployment_env_value "$env_file" IOT_CLICKHOUSE_MODULE)" = off ] && clickhouse=off
fi
apply_clickhouse_module "$env_file" "$clickhouse"

if [ "$kafka" = keep ]; then
  kafka=on
  [ "$(get_deployment_env_value "$env_file" IOT_KAFKA_MODULE)" = off ] && kafka=off
fi
apply_kafka_module "$env_file" "$kafka"

if [ "$rustfs" = keep ]; then
  rustfs=on
  [ "$(get_deployment_env_value "$env_file" IOT_RUSTFS_MODULE)" = off ] && rustfs=off
fi
apply_rustfs_module "$env_file" "$rustfs"

if [ "$redis" = keep ]; then
  redis=off
  [ "$(get_deployment_env_value "$env_file" IOT_REDIS_MODULE)" = on ] && redis=on
fi
apply_redis_module "$env_file" "$redis"

if [ "$reranker" = keep ]; then
  reranker=off
  [ "$(get_deployment_env_value "$env_file" IOT_RERANKER_MODULE)" = on ] && reranker=on
fi
apply_reranker_module "$env_file" "$reranker"

if [ "$capacity" = keep ]; then
  capacity=off
  [ "$(get_deployment_env_value "$env_file" IOT_CAPACITY_MODULE)" = on ] && capacity=on
fi
if [ "$capacity" = on ]; then
  bash "$script_dir/capacity-module.sh" prepare --mode online --env-file "$env_file" --project-name "$project_name"
else
  set_deployment_env_value "$env_file" IOT_OPS_CAPACITY_URL ''
  set_deployment_env_value "$env_file" IOT_CAPACITY_MODULE off
  profiles="$(get_deployment_env_value "$env_file" COMPOSE_PROFILES | tr ',' '\n' | tr -d ' ' | grep -vx capacity | paste -sd, - || true)"
  set_deployment_env_value "$env_file" COMPOSE_PROFILES "$profiles"
fi

annotate_deployment_env_file "$env_file"
compose=(compose --project-name "$project_name" --env-file "$env_file" -f "$project_root/compose.yaml")
build_services=(platform-api platform-web backup-service postgres)
command -v git >/dev/null 2>&1 || { echo 'AI 工作流服务（Harness）为必装组件，构建需要安装 Git。' >&2; exit 1; }
build_services+=(deepseek-harness embedding)
[ "$reranker" = on ] && build_services+=(reranker)
sh "$script_dir/fetch-deepseek-harness.sh"
run_docker "${compose[@]}" config --quiet
services="$(docker "${compose[@]}" config --services)"
pull_services=()
while IFS= read -r service; do
  service="${service%$'\r'}"
  case "$service" in
    platform-api|protocol-runner|platform-web|backup-service|ops-init|deepseek-harness|postgres|postgres-wal-init|postgres-tool-admin|embedding|reranker|capacity|'') ;;
    zlmediakit) build_services+=(zlmediakit) ;;
    *) pull_services+=("$service");;
  esac
done <<< "$services"
if [ "${#pull_services[@]}" -gt 0 ]; then
  echo '拉取运行依赖镜像……'
  run_docker "${compose[@]}" pull "${pull_services[@]}"
fi
rollback_commands="$(tag_deployment_rollback "prev-$(date +%Y%m%d%H%M%S)" "${compose[@]}" -- "${build_services[@]}")"
echo '构建 API、前端、备份服务和知识库向量镜像……'
run_docker "${compose[@]}" build --pull "${build_services[@]}"
echo '启动服务……'
if ! run_docker "${compose[@]}" up -d --no-build --pull never --wait --wait-timeout "$health_timeout"; then
  print_deployment_rollback "$rollback_commands" "${compose[@]}"
  exit 1
fi
[ "$video" = off ] && run_docker "${compose[@]}" --profile video rm -sf zlmediakit
[ "$capacity" = off ] && run_docker "${compose[@]}" --profile capacity rm -sf capacity
[ "$ops" = off ] && run_docker "${compose[@]}" --profile ops rm -sf ops-init prometheus loki alloy grafana alertmanager node-exporter
[ "$clickhouse" = off ] && run_docker "${compose[@]}" --profile clickhouse rm -sf clickhouse clickhouse-tool-admin
[ "$kafka" = off ] && run_docker "${compose[@]}" --profile kafka rm -sf redpanda redpanda-init
[ "$rustfs" = off ] && run_docker "${compose[@]}" --profile rustfs rm -sf rustfs
[ "$redis" = off ] && run_docker "${compose[@]}" --profile redis rm -sf redis
[ "$reranker" = off ] && run_docker "${compose[@]}" --profile reranker rm -sf reranker

api_port="$(get_deployment_env_value "$env_file" IOT_API_PORT)"; api_port="${api_port:-8081}"
web_port="$(get_deployment_env_value "$env_file" IOT_WEB_PORT)"; web_port="${web_port:-8080}"
wait_deployment_http "http://127.0.0.1:$api_port/health/ready" "$health_timeout"
wait_deployment_http "http://127.0.0.1:$web_port/" "$health_timeout"
wait_deployment_http "http://127.0.0.1:$web_port/health/live" "$health_timeout"
backup_port="$(get_deployment_env_value "$env_file" IOT_BACKUP_HTTP_PORT)"
wait_deployment_http "http://127.0.0.1:${backup_port:-8092}/health/ready" "$health_timeout"
harness_port="$(get_deployment_env_value "$env_file" IOT_AI_HARNESS_PORT)"
wait_deployment_http "http://127.0.0.1:${harness_port:-8091}/health" "$health_timeout"
printf 'Harness 已启动；工作流模型为 %s。\n' "${model:-$(get_deployment_env_value "$env_file" IOT_AI_HARNESS_MODEL)}"
run_docker "${compose[@]}" ps
prune_deployment_rollback "$rollback_commands"
printf '在线部署完成：http://127.0.0.1:%s/；登录账号和密码查看 %s 中 IOT_ADMIN_USER / IOT_ADMIN_PASSWORD。\n' "$web_port" "$env_file"
[ "$capacity" = on ] && echo '容量测试模块已部署：在“运维中心 → 容量测试”选择预设即可运行；关闭用 --capacity off 或 scripts/capacity-module.sh disable。'
true
