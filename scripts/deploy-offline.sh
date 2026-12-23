#!/usr/bin/env bash
set -euo pipefail
umask 077
root="$(cd "$(dirname "$0")/.." && pwd)"
source "$root/scripts/lib/deployment.sh"
source "$root/scripts/lib/docker-bootstrap.sh"
env_file="$root/.env.offline"
compose_file="$root/compose.yaml"
deployment_options "$@"
if [ ! -f "$env_file" ]; then bash "$root/scripts/init-offline-env.sh" "$root"; fi
[ "$(deployment_hash "$root/images.tar")" = "$(tr -d ' \r\n' < "$root/images.sha256")" ] || { echo '镜像校验失败' >&2; exit 1; }
ensure_deployment_docker offline "$root/docker-runtime"
compose_command -f "$root/compose.offline.yaml" config --quiet
docker load -i "$root/images.tar"
compose_command -f "$root/compose.offline.yaml" up -d --no-build --pull never --wait --wait-timeout "$timeout"
