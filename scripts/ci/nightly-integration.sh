#!/usr/bin/env bash
# Nightly integration tests against optional EMQX and the isolated protocol
# runner. Everything runs in throwaway containers on alternate ports.
# Needs docker and go on the host.
set -Eeuo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
project="${IOT_NIGHTLY_PROJECT:-torchlink-nightly}"
random() { head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'; }

export IOT_JWT_SECRET="$(random 32)" IOT_ADMIN_PASSWORD="$(random 12)" POSTGRES_PASSWORD="$(random 12)"
export IOT_EMQX_API_KEY=nightly IOT_EMQX_API_SECRET="$(random 16)"
export IOT_MQTT_TOOL_USERNAME=admin IOT_MQTT_TOOL_PASSWORD="$(random 16)"
export MQTT_PORT=21883 MQTT_WS_PORT=28083 MQTTS_PORT=28883 MQTT_WSS_PORT=28084 EMQX_DASHBOARD_PORT=28183
compose=(docker compose -p "$project" -f compose.yaml --profile emqx)
runner_volume="$project-runner"
cleanup() {
  "${compose[@]}" down -v -t 1 >/dev/null 2>&1 || true
  docker rm -f "$project-runner" >/dev/null 2>&1 || true
  docker volume rm "$runner_volume" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo '::group::启动 EMQX（compose.yaml）'
"${compose[@]}" up -d --wait --wait-timeout 240 emqx
echo '::endgroup::'

echo '::group::MQTT（EMQX JWT/ACL 与 Mosquitto）'
IOT_TEST_MQTT_BROKER=tcp://127.0.0.1:21883 IOT_TEST_MQTT_JWT_SECRET="$IOT_JWT_SECRET" IOT_TEST_MQTT_STRICT_IDENTITY=true \
IOT_TEST_EMQX_API_URL=http://127.0.0.1:28183 IOT_TEST_EMQX_API_KEY="$IOT_EMQX_API_KEY" IOT_TEST_EMQX_API_SECRET="$IOT_EMQX_API_SECRET" \
IOT_TEST_MQTT_TOOL_USERNAME="$IOT_MQTT_TOOL_USERNAME" IOT_TEST_MQTT_TOOL_PASSWORD="$IOT_MQTT_TOOL_PASSWORD" \
IOT_TEST_MQTT_DOCKER=1 \
  go test -count=1 -run 'MQTT|Broker' ./internal/httpapi ./internal/adapters/mqtt
echo '::endgroup::'

echo '::group::协议运行器隔离'
image="${IOT_NIGHTLY_PLATFORM_IMAGE:-$project-api:latest}"
[ -n "${IOT_NIGHTLY_PLATFORM_IMAGE:-}" ] || docker build -q -t "$image" . >/dev/null
docker volume create "$runner_volume" >/dev/null
# Same isolation as the protocol-runner service in compose.yaml.
docker run -d --name "$project-runner" --network none --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  --pids-limit 512 --memory 2g --tmpfs /tmp:size=2g,mode=1777,exec \
  -e IOT_PROCESS_ROLE=protocol-runner -e IOT_PROTOCOL_RUNNER_SOCKET=/run/torchlink/runner.sock -e IOT_PROTOCOL_RUNNER_DIR=/tmp/protocol-runner \
  -v "$runner_volume:/run/torchlink" "$image" >/dev/null
for i in $(seq 1 30); do docker exec "$project-runner" /app/iot-platform runner-healthcheck && break; sleep 1; done
# The socket belongs to the runner's non-root user; the test connects from a Go container.
docker run --rm -v "$runner_volume:/run/torchlink" -v "$root:/src:ro" -w /src \
  -e IOT_TEST_PROTOCOL_RUNNER_SOCKET=/run/torchlink/runner.sock -e GOCACHE=/tmp/gocache -e GOFLAGS=-mod=mod \
  "golang:$(sed -n 's/^go \([0-9]*\.[0-9]*\).*/\1/p' go.mod)-alpine" go test -count=1 -run TestContainerRunner ./internal/protocolrunner
echo '::endgroup::'
