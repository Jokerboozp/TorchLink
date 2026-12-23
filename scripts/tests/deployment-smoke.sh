#!/usr/bin/env bash
set -euo pipefail
scripts="$(cd "$(dirname "$0")/.." && pwd)"
export PARSER="${1:?请提供独立 Compose 路径}"
export SMOKE="$(mktemp -d)"
trap 'rm -rf "$SMOKE"' EXIT
cat > "$SMOKE/docker" <<'MOCK'
#!/usr/bin/env bash
echo "$*" >> "$SMOKE/calls"
case " $* " in
  " compose version "*) echo 2.39.0;;
  " compose "*" config "*) shift; exec "$PARSER" "$@";;
  " compose "*" build "*) exit "${BUILD_STATUS:-0}";;
  " save -o "*) echo image > "$3";;
esac
MOCK
chmod +x "$SMOKE/docker"
export PATH="$SMOKE:$PATH" DOCKER_HOST=tcp://127.0.0.1:1
bash "$scripts/setup-local.sh" --env-file "$SMOKE/local" --skip-code-deps
grep -q '^IOT_POSTGRES_DSN=.*15432' "$SMOKE/local"
cp "$SMOKE/local" "$SMOKE/before"
bash "$scripts/deploy-online.sh" --env-file "$SMOKE/local" --profile emqx
cmp "$SMOKE/local" "$SMOKE/before"
bash "$scripts/package-offline.sh" --output-dir "$SMOKE" --skip-docker-runtime --skip-bundle-archive --profile protocol-runner
bundle=("$SMOKE"/iot-platform-offline-*)
bash "$bundle/scripts/deploy-offline.sh"
grep -q 'up -d --no-build --pull never --wait' "$SMOKE/calls"
echo changed >> "$bundle/images.tar"
if bash "$bundle/scripts/deploy-offline.sh"; then exit 1; fi
if BUILD_STATUS=1 bash "$scripts/package-offline.sh" --output-dir "$SMOKE" --skip-docker-runtime; then exit 1; fi
[ "$(grep -c '^load ' "$SMOKE/calls")" = 1 ]
[ "$(grep -c '^save ' "$SMOKE/calls")" = 1 ]
echo 'Bash 部署冒烟通过'
