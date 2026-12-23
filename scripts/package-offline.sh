#!/usr/bin/env bash
set -euo pipefail
umask 077
root="$(cd "$(dirname "$0")/.." && pwd)"
source "$root/scripts/lib/deployment.sh"
source "$root/scripts/lib/docker-bootstrap.sh"
env_file=""
compose_file="$root/compose.yaml"
deployment_options "$@"
[[ "$target" == generic || "$target" == openeuler-24.03-lts-sp4 ]] || exit 2
mkdir -p "$output"
bundle="$(mktemp -d "$output/iot-platform-offline-XXXXXXXX")"
mkdir -p "$bundle/scripts/lib"
generated=true
if [ -n "$env_file" ]; then
  generated=false
  cp "$env_file" "$bundle/.env.offline"
else
  ensure_deployment_env "$bundle/.env.offline"
fi
env_file="$bundle/.env.offline"
for profile in ${profiles[@]+"${profiles[@]}"}; do
  if [ "$profile" != --profile ]; then enabled="${enabled:+$enabled,}$profile"; fi
done
if [ -n "${enabled:-}" ]; then
  printf '\nCOMPOSE_PROFILES=%s\n' "$enabled" >> "$env_file"
fi
compose_command config --quiet
compose_command build
images="$(compose_command config --images | sort -u)"
[ -n "$images" ] || exit 1
while IFS= read -r image; do
  docker image inspect "$image" >/dev/null 2>&1 || docker pull "$image"
done <<< "$images"
docker save -o "$bundle/images.tar" $images
deployment_hash "$bundle/images.tar" > "$bundle/images.sha256"
printf '{"generatedCredentials":%s}\n' "$generated" > "$bundle/manifest.json"
cp "$root"/compose{,.offline}.yaml "$bundle/"
cp "$root"/scripts/{deploy-offline,init-offline-env}.{sh,ps1} "$bundle/scripts/"
cp "$root"/scripts/lib/{deployment.sh,deployment.ps1,docker-bootstrap.sh} "$bundle/scripts/lib/"
if [ "$skip_runtime" = 0 ]; then
  arch="$(docker info --format '{{.Architecture}}')"
  prepare_docker_runtime "$bundle/docker-runtime" "$arch" 0
  if [ "$target" != generic ]; then
    prepare_openeuler_packages "$bundle/docker-runtime/packages" "$root/scripts/lib/prepare-openeuler-packages.sh" "$arch"
  fi
fi
if [ "$skip_archive" = 0 ]; then tar -C "$output" -czf "$bundle.tar.gz" "$(basename "$bundle")"; fi
echo "离线包已生成 $bundle"
