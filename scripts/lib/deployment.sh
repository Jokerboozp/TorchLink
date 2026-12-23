#!/usr/bin/env bash
# Treat configuration as data. Never source an environment file.
deployment_secret() { od -An -N32 -tx1 /dev/urandom | tr -d ' \n'; }

ensure_deployment_env() {
  local file="$1" template tmp
  [ ! -f "$file" ] || return 0
  template="$(dirname "${BASH_SOURCE[0]}")/../../.env.example"
  tmp="$(mktemp "$file.tmp.XXXXXX")"
  sed -e "s/^IOT_JWT_SECRET=.*/IOT_JWT_SECRET=$(deployment_secret)/" \
      -e "s/^IOT_ADMIN_PASSWORD=.*/IOT_ADMIN_PASSWORD=$(deployment_secret)/" \
      -e "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=$(deployment_secret)/" "$template" > "$tmp"
  ln "$tmp" "$file"
  rm "$tmp"
  echo "已生成配置，请在 $file 查看并保管登录凭据。"
}

# Parse only options shared by the delivery scripts.
deployment_options() {
  profiles=()
  skip_deps=0
  skip_runtime=0
  skip_archive=0
  timeout=300
  host=127.0.0.1
  output=offline-bundles
  target=generic
  project=()
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --env-file) env_file="${2:?缺少配置文件}"; shift;;
      --project-name) project=(--project-name "${2:?缺少项目名}"); shift;;
      --health-timeout) timeout="${2:?缺少超时}"; shift;;
      --profile) profiles+=(--profile "${2:?缺少组件名}"); shift;;
      --dependency-host) host="${2:?缺少主机}"; shift;;
      --dependencies-only|--skip-code-deps) skip_deps=1;;
      --skip-docker-runtime) skip_runtime=1;;
      --skip-bundle-archive) skip_archive=1;;
      --output-dir) output="${2:?缺少输出目录}"; shift;;
      --target-os) target="${2:?缺少目标系统}"; shift;;
      --with-reranker) profiles+=(--profile reranker);;
      --minimal) profiles=();;
      --help|-h) echo "用法：$0 [--env-file FILE] [--profile emqx|embedding|reranker|protocol-runner] [--health-timeout SEC]"; exit 0;;
      *) echo "未知参数 $1" >&2; exit 2;;
    esac
    shift
  done
  [[ "$host" =~ ^[A-Za-z0-9._-]+$ && "$timeout" =~ ^[1-9][0-9]*$ ]] || exit 2
}

compose_command() {
  docker compose ${project[@]+"${project[@]}"} --env-file "$env_file" -f "$compose_file" \
    ${profiles[@]+"${profiles[@]}"} "$@"
}

deployment_hash() {
  if command -v sha256sum >/dev/null; then sha256sum "$1" | awk '{print $1}'
  else shasum -a 256 "$1" | awk '{print $1}'; fi
}
