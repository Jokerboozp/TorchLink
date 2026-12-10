#!/usr/bin/env bash
# Real Compose config parsing; all Docker mutations and HTTP calls are mocked.
# Pass the standalone Compose path, optionally followed by --local-only.
set -Eeuo pipefail
test_root="$(mktemp -d "${TMPDIR:-/tmp}/iot-deploy-test.XXXXXX")"
test_root="$(cd "$test_root" && pwd)"
trap 'rm -rf -- "$test_root"' EXIT
scripts="$(cd "$(dirname "$0")/.." && pwd)"
# git-compat
(
# Verifies deployment scripts against the Git version shipped by CentOS 7,
# which supports `git -c` but not the later global `git -C` option.
set -Eeuo pipefail

test_root="$(mktemp -d "${TMPDIR:-/tmp}/iot-git-compat-test.XXXXXX")"
trap 'rm -rf -- "$test_root"' EXIT
project_root="$(cd "$(dirname "$0")/../.." && pwd)"
fixture="$test_root/project"
expected_revision="$(tr -d '\r\n' < "$project_root/deploy/deepseek-harness/REVISION")"

mkdir -p \
  "$fixture/scripts" \
  "$fixture/deploy/deepseek-harness" \
  "$fixture/upstream/deepseek-harness/.git" \
  "$test_root/bin"
cp "$project_root/scripts/fetch-deepseek-harness.sh" "$fixture/scripts/"
cp "$project_root/deploy/deepseek-harness/REVISION" "$fixture/deploy/deepseek-harness/"

cat > "$test_root/bin/git" <<'EOF'
#!/usr/bin/env sh
if [ "${1:-}" = "-C" ]; then
  echo "Unknown option: -C" >&2
  exit 129
fi
case "${1:-} ${2:-}" in
  "status --porcelain")
    if [ -f .fresh-clone-dirty ]; then
      printf ' M package.json\n'
      exit 0
    fi
    if [ -n "${FAKE_GIT_DIRTY_FLAG:-}" ] && [ -f "$FAKE_GIT_DIRTY_FLAG" ]; then
      rm -f "$FAKE_GIT_DIRTY_FLAG"
      printf ' M package.json\n'
    fi
    exit 0 ;;
  "rev-parse HEAD") printf '%s\n' "$EXPECTED_REVISION" ;;
  "config core.autocrlf"|"config core.fileMode"|"clean -fd"|"ls-files --") exit 0 ;;
  "reset --hard"|"checkout-index --force") rm -f .fresh-clone-dirty; exit 0 ;;
  "-c http.version=HTTP/1.1")
    destination=''
    for argument in "$@"; do destination="$argument"; done
    mkdir -p "$destination/.git"
    touch "$destination/.fresh-clone-dirty"
    exit 0 ;;
  *) echo "Unexpected git invocation: $*" >&2; exit 2 ;;
esac
EOF
chmod +x "$test_root/bin/git"

PATH="$test_root/bin:$PATH" EXPECTED_REVISION="$expected_revision" \
  sh "$fixture/scripts/fetch-deepseek-harness.sh" > "$test_root/output.log"

grep -qx "$expected_revision" "$fixture/upstream/deepseek-harness.revision"
grep -q "DeepSeek Harness ready: $expected_revision" "$test_root/output.log"

# Re-running setup must not rewrite an unchanged Docker COPY input.
touch -t 200001010000 "$fixture/upstream/deepseek-harness.revision"
touch -t 200001010001 "$test_root/marker-cutoff"
PATH="$test_root/bin:$PATH" EXPECTED_REVISION="$expected_revision" \
  sh "$fixture/scripts/fetch-deepseek-harness.sh" > "$test_root/rerun-output.log"
if [ "$fixture/upstream/deepseek-harness.revision" -nt "$test_root/marker-cutoff" ]; then
  echo 'Unchanged Harness revision marker was rewritten' >&2
  exit 1
fi

touch "$test_root/dirty.flag"
PATH="$test_root/bin:$PATH" EXPECTED_REVISION="$expected_revision" FAKE_GIT_DIRTY_FLAG="$test_root/dirty.flag" \
  sh "$fixture/scripts/fetch-deepseek-harness.sh" > "$test_root/dirty-output.log"
backup_count="$(find "$fixture/upstream" -maxdepth 1 -type d -name 'deepseek-harness.backup-*' | wc -l | tr -d ' ')"
[ "$backup_count" = 1 ]
[ -d "$fixture/upstream/deepseek-harness/.git" ]
[ ! -e "$fixture/upstream/deepseek-harness/.fresh-clone-dirty" ]
grep -q '源码目录存在修改，已备份到：' "$test_root/dirty-output.log"

if grep -En 'git[[:space:]]+-C' \
  "$project_root/scripts/fetch-deepseek-harness.sh" \
  "$project_root/scripts/package-offline.sh"; then
  echo "部署脚本仍使用 CentOS 7 Git 不支持的全局 -C 参数" >&2
  exit 1
fi

echo 'PASS git compatibility: deployment scripts work without global git -C'
)
# Real Git fixture: Git before 2.10 treated `text=auto eol=lf` as
# `text eol=lf`, including binary files. Use that equivalent attribute to
# exercise the same conversion failure with modern Git, without the network.
(
set -Eeuo pipefail
project_root="$(cd "$(dirname "$0")/../.." && pwd)"
test_root="$(mktemp -d "${TMPDIR:-/tmp}/iot-harness-git-test.XXXXXX")"
trap 'rm -rf -- "$test_root"' EXIT
fixture="$test_root/project"
origin="$test_root/origin"
mkdir -p "$fixture/scripts" "$fixture/deploy/deepseek-harness" "$origin"
cp "$project_root/scripts/fetch-deepseek-harness.sh" "$fixture/scripts/"
export GIT_CONFIG_GLOBAL="$test_root/gitconfig" GIT_CONFIG_NOSYSTEM=1
git init -q "$origin"
(
  cd "$origin"
  git config user.name 'Harness regression test'
  git config user.email 'test@example.invalid'
  git config core.autocrlf false
  # Store original bytes, then simulate the legacy client's read attributes.
  printf '* -text -eol\n' > .git/info/attributes
  printf '* text eol=lf\n*.cmd text eol=crlf\n' > .gitattributes
  printf '\211PNG\r\n\000pinned\r\n' > icon.png
  printf 'pinned\n' > source.txt
  mkdir -p apps/desktop/scripts
  printf '@echo off\nsetlocal\n' > apps/desktop/scripts/windows-sign.cmd
  git add .
  git commit -qm pinned
  git rev-parse HEAD > "$fixture/deploy/deepseek-harness/REVISION"
  printf '\211PNG\r\n\000latest\r\n' > icon.png
  printf 'latest\n' > source.txt
  git add .
  git commit -qm latest
)
origin_path="$origin"
if command -v cygpath >/dev/null 2>&1; then origin_path="$(cygpath -m "$origin")"; fi
git config --global "url.${origin_path}.insteadOf" 'https://github.com/deepseek-ai/deepseek-harness.git'
sh "$fixture/scripts/fetch-deepseek-harness.sh" > "$test_root/output.log" 2>&1 || {
  cat "$test_root/output.log" >&2
  echo 'FAIL: freshly cloned Harness binaries prevented pinned checkout' >&2
  exit 1
}
target="$fixture/upstream/deepseek-harness"
expected="$(cat "$fixture/deploy/deepseek-harness/REVISION")"
printf '@echo off\r\nsetlocal\r\n' > "$test_root/expected.cmd"
(
  cd "$target"
  [ "$(git rev-parse HEAD)" = "$expected" ]
  [ -z "$(git status --porcelain)" ]
  git show HEAD:icon.png > "$test_root/expected.png"
  cmp icon.png "$test_root/expected.png"
  cmp apps/desktop/scripts/windows-sign.cmd "$test_root/expected.cmd"
)
# Existing clones must gain the CMD exception and refresh clean working files.
printf '\n# TorchLink: preserve Harness repository bytes\n* -text -eol\n' > "$target/.git/info/attributes"
(
  cd "$target"
  git reset --hard HEAD >/dev/null
)
sh "$fixture/scripts/fetch-deepseek-harness.sh" > "$test_root/migrate.log" 2>&1
cmp "$target/apps/desktop/scripts/windows-sign.cmd" "$test_root/expected.cmd"
# Genuine user changes must still be preserved before rebuilding the source.
printf 'user edit\n' >> "$target/source.txt"
printf 'user file\n' > "$target/user.txt"
sh "$fixture/scripts/fetch-deepseek-harness.sh" > "$test_root/dirty.log" 2>&1
backup_count=0
for backup in "$fixture/upstream/"deepseek-harness.backup-*; do
  [ -d "$backup" ] || continue
  backup_count=$((backup_count + 1))
  grep -q 'user edit' "$backup/source.txt"
  grep -qx 'user file' "$backup/user.txt"
done
[ "$backup_count" = 1 ]
sh "$fixture/scripts/fetch-deepseek-harness.sh" > "$test_root/rerun.log" 2>&1
! grep -q '已备份' "$test_root/rerun.log"
echo 'PASS Harness real Git: binary bytes, pinned checkout, user backup and rerun'
# Reuse the same origin to verify the PowerShell entry point when available.
ps_runner=''
if command -v pwsh >/dev/null 2>&1; then ps_runner=pwsh
elif command -v powershell.exe >/dev/null 2>&1; then ps_runner=powershell.exe
fi
if [ -n "$ps_runner" ]; then
  ps_fixture="$test_root/powershell-project"
  mkdir -p "$ps_fixture/deploy/deepseek-harness"
  cp "$fixture/deploy/deepseek-harness/REVISION" "$ps_fixture/deploy/deepseek-harness/"
  export HARNESS_TEST_PROJECT="$ps_fixture" HARNESS_TEST_LIB="$project_root/scripts/lib/deployment.ps1"
  if command -v cygpath >/dev/null 2>&1; then
    HARNESS_TEST_PROJECT="$(cygpath -m "$HARNESS_TEST_PROJECT")"
    HARNESS_TEST_LIB="$(cygpath -m "$HARNESS_TEST_LIB")"
  fi
  cat > "$test_root/test-harness.ps1" <<'EOF'
$ErrorActionPreference = 'Stop'
. $env:HARNESS_TEST_LIB
Ensure-HarnessSource -ProjectRoot $env:HARNESS_TEST_PROJECT
EOF
  ps_test="$test_root/test-harness.ps1"
  if command -v cygpath >/dev/null 2>&1; then ps_test="$(cygpath -m "$ps_test")"; fi
  "$ps_runner" -NoProfile -File "$ps_test" > "$test_root/powershell.log" 2>&1 || { cat "$test_root/powershell.log" >&2; exit 1; }
  ps_target="$ps_fixture/upstream/deepseek-harness"
  (
    cd "$ps_target"
    [ "$(git rev-parse HEAD)" = "$expected" ]
    [ -z "$(git status --porcelain)" ]
    cmp icon.png "$test_root/expected.png"
    cmp apps/desktop/scripts/windows-sign.cmd "$test_root/expected.cmd"
  )
  printf '\n# TorchLink: preserve Harness repository bytes\n* -text -eol\n' > "$ps_target/.git/info/attributes"
  (
    cd "$ps_target"
    git reset --hard HEAD >/dev/null
  )
  "$ps_runner" -NoProfile -File "$ps_test" > "$test_root/powershell-migrate.log" 2>&1 || { cat "$test_root/powershell-migrate.log" >&2; exit 1; }
  cmp "$ps_target/apps/desktop/scripts/windows-sign.cmd" "$test_root/expected.cmd"
  printf 'user edit\n' >> "$ps_target/source.txt"
  printf 'user file\n' > "$ps_target/user.txt"
  "$ps_runner" -NoProfile -File "$ps_test" > "$test_root/powershell-dirty.log" 2>&1 || { cat "$test_root/powershell-dirty.log" >&2; exit 1; }
  backup_count=0
  for backup in "$ps_fixture/upstream/"deepseek-harness.backup-*; do
    [ -d "$backup" ] || continue
    backup_count=$((backup_count + 1))
    grep -q 'user edit' "$backup/source.txt"
    grep -qx 'user file' "$backup/user.txt"
  done
  [ "$backup_count" = 1 ]
  "$ps_runner" -NoProfile -File "$ps_test" > "$test_root/powershell-rerun.log" 2>&1
  ! grep -q 'backup-' "$test_root/powershell-rerun.log"
  echo 'PASS Harness PowerShell real Git: binary bytes, pinned checkout, user backup and rerun'
fi
)
if [ "${1:-}" = --harness-git-only ]; then exit 0; fi
# local-bootstrap
(
# Exercise setup-local's bootstrap ordering without installing host software.
set -Eeuo pipefail
project_root="$(cd "$(dirname "$0")/../.." && pwd)"
test_root="$(mktemp -d)"
trap 'rm -rf -- "$test_root"' EXIT
mkdir -p "$test_root/scripts/lib"
cp "$project_root/scripts/setup-local.sh" "$test_root/scripts/"
cp "$project_root/scripts/lib/"*.sh "$test_root/scripts/lib/"
export LOCAL_BOOTSTRAP_MARKER="$test_root/bootstrapped"
cat >> "$test_root/scripts/lib/docker-bootstrap.sh" <<'EOF'
ensure_deployment_docker() {
  [ "$1" = online ] || exit 93
  touch "$LOCAL_BOOTSTRAP_MARKER"
}
EOF
cat >> "$test_root/scripts/lib/deployment.sh" <<'EOF'
assert_docker_available() {
  [ -f "$LOCAL_BOOTSTRAP_MARKER" ] || { echo 'FAIL: local setup did not bootstrap missing Docker' >&2; exit 94; }
  # Stop before generating credentials or starting containers.
  exit 0
}
EOF
bash "$test_root/scripts/setup-local.sh" --skip-code-deps
echo 'PASS local setup bootstraps Docker before checking availability'
)
export TEST_COMPOSE="${1:?Pass the standalone docker-compose executable path}"
export TEST_CALLS="$test_root/calls.log" TEST_HTTP="$test_root/http.log"
export TEST_FAIL_BUILD=0 TEST_MISSING_IMAGE=0 TEST_RUNNING=0 TEST_FAIL_UP=0
: > "$TEST_CALLS"; : > "$TEST_HTTP"
while IFS= read -r key; do
  case "$key" in IOT_*|COMPOSE_*|POSTGRES_*|REDIS_*|CLICKHOUSE_*|MINIO_*|EMQX_*|GRAFANA_*|DEEPSEEK_*) unset "$key";; esac
done < <(compgen -e)
# Docker runtime downloads are checked against pinned SHA256; the mock files get their own.
IOT_TEST_DOCKER_RUNTIME_HASH="$(printf 'mock runtime' | { sha256sum 2>/dev/null || shasum -a 256; } | awk '{print $1}')"
export IOT_TEST_DOCKER_RUNTIME_HASH

# Adding management observation must preserve existing credentials, and must
# reject incomplete pairs before making a previously working environment worse.
(
  source "$scripts/lib/deployment.sh"
  observation_env="$test_root/.env.observation"
  : > "$observation_env"
  ensure_emqx_admin_env "$observation_env" 'http://emqx:18083'
  test -n "$(get_deployment_env_value "$observation_env" IOT_EMQX_API_KEY)"
  test -n "$(get_deployment_env_value "$observation_env" IOT_EMQX_API_SECRET)"
  cp "$observation_env" "$observation_env.before"
  ensure_emqx_admin_env "$observation_env" 'http://different-host:18083'
  cmp "$observation_env.before" "$observation_env"
  printf 'IOT_EMQX_API_KEY=existing-test-key\n' > "$observation_env"
  cp "$observation_env" "$observation_env.before"
  if ensure_emqx_admin_env "$observation_env" 'http://emqx:18083' >/dev/null 2>&1; then
    echo 'Accepted an incomplete EMQX credential pair' >&2; exit 1
  fi
  cmp "$observation_env.before" "$observation_env"
  # The metrics token is generated once; an operator's empty value is kept.
  ensure_metrics_token "$observation_env"
  token="$(get_deployment_env_value "$observation_env" IOT_METRICS_TOKEN)"
  [ "${#token}" -ge 32 ]
  ensure_metrics_token "$observation_env"
  [ "$(get_deployment_env_value "$observation_env" IOT_METRICS_TOKEN)" = "$token" ]
  set_deployment_env_value "$observation_env" IOT_METRICS_TOKEN ''
  ensure_metrics_token "$observation_env"
  [ -z "$(get_deployment_env_value "$observation_env" IOT_METRICS_TOKEN)" ]
)
echo 'PASS EMQX management credentials and metrics token: generate once, preserve and reject incomplete pairs'

docker() {
  printf '%s\n' "$*" >> "$TEST_CALLS"
  if [ "$1" = info ] && [[ " $* " == *' --format '* ]]; then
    printf x86_64
  elif [ "$1" = compose ] && [ "${2:-}" = version ]; then
    printf '2.27.3\n'
  elif [ "$1" = compose ] && [[ " $* " == *' config '* ]]; then
    "$TEST_COMPOSE" "${@:2}"
  elif [ "$1" = compose ] && [[ " $* " == *' up '* ]] && [[ " $* " == *'compose.local.yaml'* ]]; then
    local env_path='' has_video_profile=0 prev='' arg
    for arg in "$@"; do
      if [ "$prev" = --env-file ]; then env_path="$arg"; prev=''; continue; fi
      if [ "$prev" = --profile ]; then [ "$arg" = video ] && has_video_profile=1; prev=''; continue; fi
      case "$arg" in
        --env-file|--profile) prev="$arg" ;;
        --env-file=*) env_path="${arg#--env-file=}" ;;
      esac
    done
    if [ -n "$env_path" ] && [ -f "$env_path" ]; then
      local mod prof m_sec h_sec
      mod="$(awk -F= '/^[[:space:]]*IOT_VIDEO_MODULE[[:space:]]*=/{v=$2} END{gsub(/[\047"[:space:]]/,"",v); print v}' "$env_path")"
      prof="$(awk -F= '/^[[:space:]]*COMPOSE_PROFILES[[:space:]]*=/{v=$2} END{gsub(/[\047"[:space:]]/,"",v); print v}' "$env_path")"
      if [ "$has_video_profile" = 1 ] || [ "$mod" = on ] || [[ ",$prof," == *,video,* ]]; then
        m_sec="$(awk -F= '/^[[:space:]]*IOT_VIDEO_MEDIA_SECRET[[:space:]]*=/{v=$2} END{gsub(/[\047"[:space:]]/,"",v); print v}' "$env_path")"
        h_sec="$(awk -F= '/^[[:space:]]*IOT_VIDEO_HOOK_SECRET[[:space:]]*=/{v=$2} END{gsub(/[\047"[:space:]]/,"",v); print v}' "$env_path")"
        if [ -z "$m_sec" ] || [ -z "$h_sec" ]; then
          echo 'zlmediakit started without IOT_VIDEO_MEDIA_SECRET or IOT_VIDEO_HOOK_SECRET' >&2
          return 64
        fi
      fi
    fi
    if [ "${TEST_FAIL_UP:-0}" = 1 ] && [[ " $* " == *' up -d --no-build --pull never --wait '* ]]; then
      return 44
    fi
  elif [ "$TEST_FAIL_BUILD" = 1 ] && [[ " $* " == *' build '* ]]; then
    return 42
  elif [ "${TEST_RUNNING:-0}" = 1 ] && [ "$1" = compose ] && [[ " $* " == *' ps -a -q platform-api '* ]]; then
    printf 'container-api\n'
  elif [ "${TEST_RUNNING:-0}" = 1 ] && [ "$1" = inspect ]; then
    printf 'sha256:previous iot-platform-api:local\n'
  elif [ "${TEST_FAIL_UP:-0}" = 1 ] && [[ " $* " == *' up -d --no-build --pull never --wait '* ]]; then
    return 44
  elif [ "$TEST_MISSING_IMAGE" = 1 ] && [ "$1" = image ]; then
    return 43
  elif [ "$1" = save ]; then
    printf 'mock images' > "$3"

  fi
}
curl() {
  printf '%s\n' "$*" >> "$TEST_HTTP"
  if [[ " $* " == *' --write-out '* ]]; then printf 200; fi
  while [ "$#" -gt 0 ]; do
    if [ "$1" = --output ]; then printf 'mock runtime' > "$2"; break; fi
    shift
  done
  return 0
}
go() { printf 'go %s\n' "$*" >> "$TEST_CALLS"; }
npm() { printf 'npm %s\n' "$*" >> "$TEST_CALLS"; }
export -f docker curl go npm
assert_call() { grep -Eq -- "$1" "$TEST_CALLS" || { printf 'Missing expected call: %s\n' "$1" >&2; exit 1; }; }
assert_no_call() { if grep -Eq -- "$1" "$TEST_CALLS"; then printf 'Unexpected call: %s\n' "$1" >&2; exit 1; fi; }
assert_commented_env() {
  awk '
    /^[[:space:]]*(export[[:space:]]+)?[A-Za-z_][A-Za-z0-9_]*[[:space:]]*=/ {
      if (previous !~ /^# 配置说明：/) exit 1
    }
    { previous=$0 }
  ' "$1" || { printf 'Configuration assignment is missing a Chinese comment: %s\n' "$1" >&2; exit 1; }
}

bash "$scripts/setup-local.sh" --env-file "$test_root/.env.local"
grep -q "^IOT_AI_PROVIDER=deepseek$" "$test_root/.env.local"
grep -q "^IOT_AI_BASE_URL=https://api.deepseek.com$" "$test_root/.env.local"
grep -q "^IOT_AI_MODEL=deepseek-flash$" "$test_root/.env.local"
grep -q "^IOT_AI_HARNESS_URL='http://127.0.0.1:8091'$" "$test_root/.env.local"
grep -q "^IOT_BACKUP_URL='http://127.0.0.1:8092'$" "$test_root/.env.local"
grep -q "^IOT_BACKUP_HARNESS_SNAPSHOT_URLS='http://127.0.0.1:8091/v1/backup/snapshot'$" "$test_root/.env.local"
grep -q "^IOT_BACKUP_RESTORE_MINIO_ENDPOINT=''$" "$test_root/.env.local"
grep -q "^IOT_OPS_CAPACITY_LOCAL='true'$" "$test_root/.env.local"
grep -q "^IOT_CAPACITY_MODULE='on'$" "$test_root/.env.local"
assert_commented_env "$test_root/.env.local"
assert_call 'compose.local.yaml up -d --build --wait'
assert_no_call '--profile harness'
if grep -Eq ' up .*backup-service' "$TEST_CALLS"; then echo 'Local setup unexpectedly started backup-service' >&2; exit 1; fi
assert_call 'go mod download'
assert_call 'npm ci'
assert_call 'compose.local.yaml up -d --build --wait --wait-timeout 900'
grep -q '^IOT_EMBEDDING_URL=http://127.0.0.1:18093/v1$' "$test_root/.env.local"
grep -q '^IOT_EMBEDDING_MODEL=bge-m3$' "$test_root/.env.local"
grep -q '^IOT_RERANK_URL=$' "$test_root/.env.local"
grep -q '^IOT_LOCAL_AI_HOSTS=embedding,reranker,127.0.0.1$' "$test_root/.env.local"
grep -q '^IOT_EMBEDDING_API_KEY=$' "$test_root/.env.local"
grep -q '^IOT_EMBEDDING_DIMENSIONS=1024$' "$test_root/.env.local"
cp "$test_root/.env.local" "$test_root/local-original"
bash "$scripts/setup-local.sh" --env-file "$test_root/.env.local" --skip-code-deps
cmp "$test_root/local-original" "$test_root/.env.local"
echo 'PASS local: dependency preparation and unchanged configuration on rerun'

(
  source "$scripts/lib/deployment.sh"
  local_minimal="$test_root/.env.local-minimal"
  cp "$test_root/.env.local" "$local_minimal"
  set_deployment_env_value "$local_minimal" IOT_KAFKA_ADMIN_USERNAME saved-manager
  set_deployment_env_value "$local_minimal" IOT_KAFKA_ADMIN_PASSWORD saved-manager-password
  bash "$scripts/setup-local.sh" --env-file "$local_minimal" --minimal --skip-code-deps
  [ -z "$(get_deployment_env_value "$local_minimal" IOT_KAFKA_BROKERS)" ]
  [ -z "$(get_deployment_env_value "$local_minimal" IOT_KAFKA_ADMIN_URL)" ]
  [ "$(get_deployment_env_value "$local_minimal" IOT_KAFKA_ADMIN_USERNAME)" = saved-manager ]
  [ "$(get_deployment_env_value "$local_minimal" IOT_KAFKA_ADMIN_PASSWORD)" = saved-manager-password ]
  bash "$scripts/setup-local.sh" --env-file "$local_minimal" --kafka on --skip-code-deps
  [ -n "$(get_deployment_env_value "$local_minimal" IOT_KAFKA_ADMIN_URL)" ]
  [ "$(get_deployment_env_value "$local_minimal" IOT_KAFKA_ADMIN_PASSWORD)" = saved-manager-password ]
  # Disabling Kafka keeps EMQX MQTT defaults filled when blank.
  local_mqtt_env="$test_root/.env.local-mqtt-off"
  cp "$test_root/.env.local" "$local_mqtt_env"
  for key in IOT_DEVICE_MQTT_PUBLIC_URL IOT_MQTT_TOOL_USERNAME IOT_MQTT_TOOL_PASSWORD; do
    set_deployment_env_value "$local_mqtt_env" "$key" ''
  done
  bash "$scripts/setup-local.sh" --env-file "$local_mqtt_env" --kafka off --skip-code-deps
  [ "$(get_deployment_env_value "$local_mqtt_env" IOT_DEVICE_MQTT_PUBLIC_URL)" = 'tcp://127.0.0.1:1883' ]
  [ "$(get_deployment_env_value "$local_mqtt_env" IOT_MQTT_TOOL_USERNAME)" = admin ]
  [ "$(get_deployment_env_value "$local_mqtt_env" IOT_MQTT_TOOL_PASSWORD)" = admin123 ]
  minimal_backup_compose="$test_root/minimal-backup-compose.yaml"
  bash "$scripts/setup-local.sh" --env-file "$local_minimal" --minimal --skip-code-deps
  "$TEST_COMPOSE" --project-name iot-platform-local --env-file "$local_minimal" -f "$scripts/../compose.local.yaml" --profile backup config > "$minimal_backup_compose"
  # Drain piped input even after a match to avoid SIGPIPE under pipefail.
  awk '/^  backup-service:/{f=1; next} f && /^  [^ ]/{exit} f{print}' "$minimal_backup_compose" | grep 'IOT_CLICKHOUSE_URL: ""' >/dev/null
  awk '/^  backup-service:/{f=1; next} f && /^  [^ ]/{exit} f{print}' "$minimal_backup_compose" | grep 'IOT_MINIO_ENDPOINT: ""' >/dev/null
)
echo 'PASS local minimal: disable Kafka endpoints, retain credentials, keep MQTT defaults and clear backup endpoints'

local_broker_env="$test_root/.env.local-broker"
awk '!/^[[:space:]]*(export[[:space:]]+)?IOT_(KAFKA_(SASL_(USERNAME|PASSWORD|MECHANISM)|ADMIN_(USERNAME|PASSWORD|URL)|ADVERTISED_HOST|PUBLIC_BROKERS)|MQTT_TOOL_(USERNAME|PASSWORD))[[:space:]]*=/' "$test_root/.env.local" > "$local_broker_env"
cat >> "$local_broker_env" <<'EOF'
IOT_KAFKA_SASL_USERNAME=
export IOT_KAFKA_SASL_PASSWORD = ''
IOT_KAFKA_SASL_MECHANISM=""
IOT_KAFKA_ADMIN_USERNAME= # old empty setting
IOT_KAFKA_ADMIN_PASSWORD=
IOT_KAFKA_ADMIN_URL=
IOT_KAFKA_ADVERTISED_HOST=
IOT_KAFKA_PUBLIC_BROKERS=
IOT_MQTT_TOOL_USERNAME=
IOT_MQTT_TOOL_PASSWORD=
IOT_KAFKA_TLS=false
IOT_KAFKA_TLS_CA_FILE=
EOF
bash "$scripts/setup-local.sh" --env-file "$local_broker_env" --skip-code-deps
for key in IOT_KAFKA_SASL_USERNAME IOT_KAFKA_ADMIN_USERNAME IOT_MQTT_TOOL_USERNAME; do
  grep -qx "$key='admin'" "$local_broker_env"
done
for key in IOT_KAFKA_SASL_PASSWORD IOT_KAFKA_ADMIN_PASSWORD IOT_MQTT_TOOL_PASSWORD; do
  grep -qx "$key='admin123'" "$local_broker_env"
done
grep -qx "IOT_KAFKA_SASL_MECHANISM='SCRAM-SHA-256'" "$local_broker_env"
grep -qx "IOT_KAFKA_ADMIN_URL='http://127.0.0.1:19644'" "$local_broker_env"
grep -qx "IOT_KAFKA_ADVERTISED_HOST='127.0.0.1'" "$local_broker_env"
grep -qx "IOT_KAFKA_PUBLIC_BROKERS='127.0.0.1:19092'" "$local_broker_env"
grep -qx 'IOT_KAFKA_TLS=false' "$local_broker_env"
grep -qx 'IOT_KAFKA_TLS_CA_FILE=' "$local_broker_env"
awk '!/^[[:space:]]*(export[[:space:]]+)?IOT_(KAFKA_(SASL_(USERNAME|PASSWORD|MECHANISM)|ADMIN_(USERNAME|PASSWORD|URL)|ADVERTISED_HOST|PUBLIC_BROKERS)|MQTT_TOOL_(USERNAME|PASSWORD))[[:space:]]*=/' "$local_broker_env" > "$local_broker_env.next"
mv "$local_broker_env.next" "$local_broker_env"
cat > "$test_root/local-broker-custom" <<'EOF'
export IOT_KAFKA_SASL_USERNAME=custom-service
  IOT_KAFKA_SASL_PASSWORD = 'custom-service-password'
IOT_KAFKA_SASL_MECHANISM=SCRAM-SHA-512
IOT_KAFKA_ADMIN_USERNAME=custom-admin
IOT_KAFKA_ADMIN_PASSWORD=#saved-admin-password
IOT_KAFKA_ADMIN_URL=http://broker.example:19644
IOT_KAFKA_ADVERTISED_HOST=broker.example
IOT_KAFKA_PUBLIC_BROKERS=broker.example:19092
  export IOT_MQTT_TOOL_USERNAME = custom-mqtt
IOT_MQTT_TOOL_PASSWORD='#saved-mqtt-password'
EOF
cat "$test_root/local-broker-custom" >> "$local_broker_env"
IOT_KAFKA_SASL_PASSWORD='' bash "$scripts/setup-local.sh" --env-file "$local_broker_env" --skip-code-deps
while IFS= read -r line; do grep -Fxq "$line" "$local_broker_env"; done < "$test_root/local-broker-custom"
[ "$(awk '/^[[:space:]]*(export[[:space:]]+)?IOT_(KAFKA_(SASL_(USERNAME|PASSWORD|MECHANISM)|ADMIN_(USERNAME|PASSWORD|URL)|ADVERTISED_HOST|PUBLIC_BROKERS)|MQTT_TOOL_(USERNAME|PASSWORD))[[:space:]]*=/ { count++ } END { print count }' "$local_broker_env")" = 10 ]
echo 'PASS local broker credentials: fill legacy empty settings, preserve custom values and dotenv assignment formats'
if [ "${2:-}" = --local-only ]; then exit 0; fi

capacity_env="$test_root/.env.local-capacity"
cp "$test_root/.env.local" "$capacity_env"
bash "$scripts/setup-local.sh" --env-file "$capacity_env" --skip-code-deps --capacity off
grep -q "^IOT_CAPACITY_MODULE='off'$" "$capacity_env"
bash "$scripts/setup-local.sh" --env-file "$capacity_env" --skip-code-deps
grep -q "^IOT_CAPACITY_MODULE='off'$" "$capacity_env"
bash "$scripts/setup-local.sh" --env-file "$capacity_env" --skip-code-deps --capacity on
grep -q "^IOT_CAPACITY_MODULE='on'$" "$capacity_env"
if bash "$scripts/setup-local.sh" --capacity invalid >/dev/null 2>&1; then echo 'Accepted invalid capacity switch' >&2; exit 1; fi
echo 'PASS local capacity: default on, explicit opt-out kept, re-enable without a capacity container'

bash "$scripts/setup-local.sh" --env-file "$test_root/.env.remote" --skip-code-deps --dependency-host 192.168.24.133 --api-host 192.168.24.1
grep -q "^IOT_LOCAL_BIND_ADDRESS='0.0.0.0'$" "$test_root/.env.remote"
grep -q "^IOT_LOCAL_ADVERTISED_HOST='192.168.24.133'$" "$test_root/.env.remote"
grep -q "^IOT_POSTGRES_DSN='postgres://.*@192.168.24.133:15432/iot?sslmode=disable'$" "$test_root/.env.remote"
grep -q "^IOT_KAFKA_BROKERS='192.168.24.133:19092'$" "$test_root/.env.remote"
grep -q "^IOT_AI_HARNESS_MCP_URL='http://192.168.24.1:8081/mcp/harness'$" "$test_root/.env.remote"
grep -q "^IOT_HARNESS_MCP_ALLOWED_ORIGINS='http://192.168.24.1:8081'$" "$test_root/.env.remote"
grep -q "^IOT_BACKUP_HARNESS_SNAPSHOT_URLS='http://192.168.24.133:8091/v1/backup/snapshot'$" "$test_root/.env.remote"
grep -q "^IOT_BACKUP_RESTORE_MINIO_ENDPOINT=''$" "$test_root/.env.remote"
remote_compose="$test_root/remote-compose.yaml"
"$TEST_COMPOSE" --project-name iot-platform-local --env-file "$test_root/.env.remote" -f "$scripts/../compose.local.yaml" config > "$remote_compose"
grep -q 'host_ip: 0.0.0.0' "$remote_compose"
grep -q 'external://192.168.24.133:19092' "$remote_compose"
grep -q 'image: iot-platform-postgres:17-pgvector-0.8.1' "$remote_compose"
grep -q 'image: rustfs/rustfs:1.0.1' "$remote_compose"
grep -q 'IOT_HARNESS_MCP_ALLOWED_ORIGINS: http://192.168.24.1:8081' "$remote_compose"
if grep -q '^  backup-service:' "$remote_compose"; then echo 'Local default Compose unexpectedly includes backup-service' >&2; exit 1; fi
backup_compose="$test_root/remote-backup-compose.yaml"
"$TEST_COMPOSE" --project-name iot-platform-local --env-file "$test_root/.env.remote" -f "$scripts/../compose.local.yaml" --profile backup config > "$backup_compose"
backup_svc_yaml="$(awk '/^  backup-service:/{f=1; next} f && /^  [^ ]/{exit} f{print}' "$backup_compose")"
printf '%s\n' "$backup_svc_yaml" | grep 'IOT_MINIO_ENDPOINT: rustfs:9000' >/dev/null
printf '%s\n' "$backup_svc_yaml" | grep -E 'IOT_CLICKHOUSE_URL: http://iot:[^@]+@clickhouse:8123\?database=iot' >/dev/null
printf '%s\n' "$backup_svc_yaml" | grep 'IOT_BACKUP_OBJECTS_DIR: /app/platform-data/objects' >/dev/null
printf '%s\n' "$backup_svc_yaml" | grep 'target: /app/platform-data' >/dev/null
if printf '%s\n' "$backup_svc_yaml" | grep -E 'IOT_(MINIO_ENDPOINT|CLICKHOUSE_URL):.*(127\.0\.0\.1|192\.168\.24\.133)' >/dev/null; then
  echo 'Local container backup-service resolved host-facing addresses' >&2; exit 1
fi
echo 'PASS local remote-host: published dependencies, container backup endpoints and advertised addresses'

# The VM preset includes middleware and ops; backup remains host-side source.
uname() { if [ "${1:-}" = -s ]; then echo Linux; else command uname "$@"; fi; }
export -f uname
: > "$TEST_CALLS"
vm_env="$test_root/.env.vm"
bash "$scripts/setup-local.sh" --env-file "$vm_env" --dependencies-only --dependency-host 192.168.24.133 --api-host 192.168.24.1 --video on --rtc-ip 192.168.24.133 --transcode
assert_call '--profile ops up -d --build --wait'
assert_call 'stop backup-service'
assert_no_call 'go mod download|npm ci|--profile backup .*up '
grep -q "^IOT_BACKUP_URL='http://127.0.0.1:8092'$" "$vm_env"
grep -q "^IOT_LOCAL_API_HOST='192.168.24.1'$" "$vm_env"
grep -q "^IOT_LOCAL_BACKUP_METRICS_TARGET='192.168.24.1:8092'$" "$vm_env"
grep -q '^IOT_VIDEO_MEDIA_API_URL=http://192.168.24.133:18580$' "$vm_env"
assert_no_call 'build --pull zlmediakit'
grep -Eq "^IOT_VIDEO_MEDIA_SECRET=.{16,}$" "$vm_env"
grep -Eq "^IOT_VIDEO_HOOK_SECRET=.{16,}$" "$vm_env"
vm_rendered="$test_root/vm-rendered.yaml"
"$TEST_COMPOSE" --project-name iot-platform-local --env-file "$vm_env" -f "$scripts/../compose.local.yaml" config > "$vm_rendered"
awk '/^  zlmediakit:/{f=1; next} f && /^  [^ ]/{exit} f{print}' "$vm_rendered" | grep -E "IOT_VIDEO_MEDIA_SECRET: .{16,}" >/dev/null
awk '/^  zlmediakit:/{f=1; next} f && /^  [^ ]/{exit} f{print}' "$vm_rendered" | grep -E "IOT_VIDEO_HOOK_SECRET: .{16,}" >/dev/null
cp "$vm_env" "$test_root/vm-enabled"
bash "$scripts/setup-local.sh" --env-file "$vm_env" --dependencies-only --video off
grep -q "^IOT_BACKUP_URL='http://127.0.0.1:8092'$" "$vm_env"
grep -q "^IOT_LOCAL_API_HOST='192.168.24.1'$" "$vm_env"
grep -q '^IOT_VIDEO_MEDIA_API_URL=$' "$vm_env"
assert_call 'stop zlmediakit'
assert_call 'rm -f zlmediakit'
for key in POSTGRES_PASSWORD IOT_VIDEO_MEDIA_SECRET IOT_VIDEO_HOOK_SECRET IOT_VIDEO_CREDENTIAL_KEY; do
  diff <(grep "^$key=" "$test_root/vm-enabled") <(grep "^$key=" "$vm_env")
done
printf "IOT_LOCAL_OPS_DIR='%s/shared ops'\n" "$test_root" >> "$vm_env"
bash "$scripts/setup-local.sh" --env-file "$vm_env" --dependencies-only --dependency-host 127.0.0.1 --api-host host.orb.internal
test -f "$test_root/shared ops/alertmanager/alertmanager.yml"
grep -Fq "IOT_OPS_ALERTMANAGER_CONFIG_FILE='$test_root/shared ops/alertmanager/alertmanager.yml'" "$vm_env"
"$TEST_COMPOSE" --env-file "$vm_env" -f "$scripts/../compose.local.yaml" --profile ops --profile kafka --profile clickhouse config --format json > "$test_root/vm-ops.json"
python3 - "$test_root/vm-ops.json" "$test_root/shared ops/alertmanager" <<'PYTHON'
import json
import sys

with open(sys.argv[1]) as config:
    services = json.load(config)["services"]
jobs = {name for name, service in services.items() if service.get("restart") == "no"}
if not {"postgres-tool-admin", "clickhouse-tool-admin", "redpanda-init"} <= jobs:
    sys.exit(f"Missing local initialization services in rendered Compose: {sorted(jobs)}")
completed = {name for service in services.values() for name, dependency in service.get("depends_on", {}).items()
             if dependency["condition"] == "service_completed_successfully"}
if jobs - completed:
    sys.exit(f"Compose --wait needs a completion dependency for {sorted(jobs - completed)}")
mounts = services["alertmanager"]["volumes"]
if not any(m["source"] == sys.argv[2] and m["target"] == "/etc/alertmanager/ops" for m in mounts):
    sys.exit("Alertmanager shared configuration directory is not mounted")
if "backup-service" in services:
    sys.exit("VM dependencies unexpectedly include backup-service")
PYTHON
grep -q "^IOT_LOCAL_BACKUP_METRICS_TARGET='host.orb.internal:8092'$" "$vm_env"
# Containers remain an explicit opt-in; rerunning the default releases its port.
: > "$TEST_CALLS"
bash "$scripts/setup-local.sh" --env-file "$vm_env" --dependencies-only --include-backup
assert_call '--profile backup --profile ops up -d --build --wait'
assert_no_call 'stop backup-service'
grep -q "^IOT_LOCAL_BACKUP_METRICS_TARGET='backup-service:8090'$" "$vm_env"
: > "$TEST_CALLS"
bash "$scripts/setup-local.sh" --env-file "$vm_env" --dependencies-only
assert_call 'stop backup-service'
assert_no_call '--profile backup .*up '
grep -q "^IOT_LOCAL_BACKUP_METRICS_TARGET='host.orb.internal:8092'$" "$vm_env"
if bash "$scripts/setup-local.sh" --video invalid >/dev/null 2>&1; then echo 'Accepted invalid video switch' >&2; exit 1; fi
if bash "$scripts/setup-local.sh" --video off --transcode >/dev/null 2>&1; then echo 'Accepted media options without video on' >&2; exit 1; fi
unset -f uname
echo 'PASS VM preset: source backup by default, explicit container opt-in, video toggle and stable configuration'

deepseek_env="$test_root/.env.deepseek"
cp "$test_root/.env.remote" "$deepseek_env"
printf "IOT_AI_API_KEY='smoke-test-key'\n" >> "$deepseek_env"
bash "$scripts/setup-local.sh" --env-file "$deepseek_env" --skip-code-deps --dependency-host 192.168.24.133 --api-host 192.168.24.1
grep -q "^IOT_AI_PROVIDER=deepseek$" "$deepseek_env"
grep -q "^IOT_AI_BASE_URL=https://api.deepseek.com$" "$deepseek_env"
grep -q "^IOT_AI_MODEL=deepseek-flash$" "$deepseek_env"
grep -q "^DEEPSEEK_API_KEY='smoke-test-key'$" "$deepseek_env"
echo 'PASS local deepseek: provider enabled without local chat model download'

bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online"
grep -q '^IOT_AI_PROVIDER=deepseek$' "$test_root/.env.online"
grep -q '^IOT_AI_BASE_URL=https://api.deepseek.com$' "$test_root/.env.online"
grep -q '^IOT_AI_MODEL=deepseek-flash$' "$test_root/.env.online"
grep -q '^IOT_AI_HARNESS_URL=http://deepseek-harness:8091$' "$test_root/.env.online"
grep -q '^IOT_AI_HARNESS_PROVIDER=deepseek-official$' "$test_root/.env.online"
grep -q '^IOT_AI_HARNESS_MODEL=deepseek-flash$' "$test_root/.env.online"
assert_commented_env "$test_root/.env.online"
grep -q '^IOT_ADMIN_PASSWORD=admin123$' "$test_root/.env.online"
for key in SERVICE_ADMIN_PASSWORD POSTGRES_PASSWORD REDIS_PASSWORD CLICKHOUSE_PASSWORD MINIO_ROOT_PASSWORD MINIO_DR_ROOT_PASSWORD EMQX_DASHBOARD_PASSWORD GRAFANA_ADMIN_PASSWORD IOT_MQTT_TOOL_PASSWORD IOT_KAFKA_SASL_PASSWORD IOT_KAFKA_ADMIN_PASSWORD; do
  grep -q "^$key=admin123$" "$test_root/.env.online"
done
for key in SERVICE_ADMIN_USER MINIO_ROOT_USER MINIO_DR_ROOT_USER EMQX_DASHBOARD_USER GRAFANA_ADMIN_USER IOT_MQTT_TOOL_USERNAME IOT_KAFKA_SASL_USERNAME IOT_KAFKA_ADMIN_USERNAME; do
  grep -q "^$key=admin$" "$test_root/.env.online"
done
for key in IOT_JWT_SECRET IOT_AI_HARNESS_TOKEN IOT_BACKUP_ADMIN_TOKEN; do
  grep -Eq "^$key=[a-f0-9]{64}$" "$test_root/.env.online"
done
assert_call 'build --pull platform-api platform-web backup-service postgres deepseek-harness embedding'
assert_no_call ' pull [^|]*embedding'
grep -q '^IOT_EMBEDDING_URL=http://embedding:8080/v1$' "$test_root/.env.online"
grep -q '^IOT_EMBEDDING_MODEL=bge-m3$' "$test_root/.env.online"
grep -q '^IOT_RERANK_URL=$' "$test_root/.env.online"
cp "$test_root/.env.online" "$test_root/online-original"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online"
cmp "$test_root/online-original" "$test_root/.env.online"
assert_call 'build --pull platform-api platform-web backup-service'
grep -q '8081/health/ready' "$TEST_HTTP"
grep -q '8092/health/ready' "$TEST_HTTP"
assert_call 'up -d --no-build --pull never --wait --wait-timeout 180'
TEST_FAIL_BUILD=1
: > "$TEST_CALLS"
if bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online"; then echo 'Build failure ignored' >&2; exit 1; fi
assert_no_call ' up '
TEST_FAIL_BUILD=0
# An upgrade keeps the running images and prints how to go back when startup fails.
: > "$TEST_CALLS"
TEST_RUNNING=1 TEST_FAIL_UP=1
if bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online" 2> "$test_root/rollback.err"; then echo 'Failed startup ignored' >&2; exit 1; fi
TEST_RUNNING=0 TEST_FAIL_UP=0
assert_call 'image tag sha256:previous iot-platform-api:prev-[0-9]{14}'
grep -Eq '^docker image tag iot-platform-api:prev-[0-9]{14} iot-platform-api:local$' "$test_root/rollback.err"
grep -q 'up -d --no-build --pull never$' "$test_root/rollback.err"
echo 'PASS online: build, health checks, AI, repeatability and failure handling'

: > "$TEST_CALLS"
bash "$scripts/package-offline.sh" --output-dir "$test_root/bundles with spaces"
bundles=("$test_root"/bundles\ with\ spaces/iot-platform-offline-*/)
bundle="${bundles[0]%/}"
bundle_name="$(basename "$bundle")"
(cd "$(dirname "$bundle")" && sha256sum -c "$bundle_name.tar.sha256")
mkdir -p "$test_root/extracted with spaces"
tar -xf "$bundle.tar" -C "$test_root/extracted with spaces"
extracted_bundle="$test_root/extracted with spaces/$bundle_name"
cmp "$scripts/../README.md" "$bundle/README.md"
diff -r "$scripts/../docs" "$bundle/docs"
[ ! -e "$bundle/DEPLOYMENT.md" ] && [ ! -e "$bundle/PLATFORM.md" ]
diff -r "$bundle" "$extracted_bundle"
[ -f "$extracted_bundle/.env.offline" ]
bash "$scripts/deploy-offline.sh" --bundle-dir "$extracted_bundle" > "$test_root/extracted-deploy.log"
echo 'PASS complete tar: checksum, hidden config, identical contents and extracted deployment'
assert_commented_env "$bundle/.env.offline"
grep -q '^IOT_ADMIN_PASSWORD=admin123$' "$bundle/.env.offline"
for key in SERVICE_ADMIN_PASSWORD POSTGRES_PASSWORD REDIS_PASSWORD CLICKHOUSE_PASSWORD MINIO_ROOT_PASSWORD MINIO_DR_ROOT_PASSWORD EMQX_DASHBOARD_PASSWORD GRAFANA_ADMIN_PASSWORD IOT_MQTT_TOOL_PASSWORD IOT_KAFKA_SASL_PASSWORD IOT_KAFKA_ADMIN_PASSWORD; do
  grep -q "^$key=admin123$" "$bundle/.env.offline"
done
[ -f "$bundle/deploy/toolaccounts/postgres.sh" ] && [ -f "$bundle/deploy/toolaccounts/clickhouse.sh" ]
[ ! -e "$bundle/docker-runtime/docker-24.0.9.tgz.sha256" ] && [ ! -e "$bundle/docker-runtime/docker-buildx.sha256" ]
[ -s "$bundle/docker-runtime/docker-28.5.2.tgz.sha256" ]
[ -s "$bundle/docker-runtime/docker-compose.sha256" ]
[ -f "$bundle/scripts/lib/docker-bootstrap.sh" ]
grep -q '"knowledgeStore": "postgres-pgvector"' "$bundle/manifest.json"
grep -q 'iot-platform-postgres:17-pgvector-0.8.1' "$bundle/manifest.json"
offline_all_yaml="$test_root/offline-all-services.yaml"
"$TEST_COMPOSE" --env-file "$bundle/.env.offline" -f "$bundle/compose.yaml" -f "$bundle/compose.offline.yaml" --profile '*' config > "$offline_all_yaml"
for pin_pair in "protocol-runner:iot-platform-api:offline" "ops-init:iot-platform-backup:offline" "capacity:iot-platform-api:offline"; do
  svc="${pin_pair%%:*}"
  img="${pin_pair#*:}"
  awk -v s="  $svc:" '$0 == s {f=1; next} f && /^  [^ ]/{exit} f{print}' "$offline_all_yaml" | grep "image: $img" >/dev/null
done
[ ! -e "$bundle/embedding-models.tgz" ]
grep -q '"arch": "x86_64"' "$bundle/manifest.json"
grep -q 'rustfs/rustfs:1.0.1' "$bundle/manifest.json"
assert_call 'build --pull platform-api platform-web backup-service postgres'
if grep -qx 'llm' "$bundle/profiles.txt"; then echo 'Default bundle includes the private LLM' >&2; exit 1; fi
grep -q '^IOT_AI_PROVIDER=deepseek$' "$bundle/.env.offline"
grep -q '^IOT_AI_MODEL=deepseek-flash$' "$bundle/.env.offline"
grep -q '^IOT_AI_HARNESS_PROVIDER=deepseek-official$' "$bundle/.env.offline"
grep -qx 'harness' "$bundle/profiles.txt"
cp "$bundle/.env.offline" "$test_root/offline-original"
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$bundle"
bash "$scripts/deploy-offline.sh" --bundle-dir "$bundle"
cmp "$test_root/offline-original" "$bundle/.env.offline"
assert_call 'up -d --no-build --pull never --wait --wait-timeout 900'
assert_no_call ' build | compose .* pull '
TEST_MISSING_IMAGE=1
: > "$TEST_CALLS"
if bash "$scripts/deploy-offline.sh" --bundle-dir "$bundle" > "$test_root/missing-image.log" 2>&1; then echo 'Missing image ignored' >&2; exit 1; fi
grep -q '离线包缺少镜像：' "$test_root/missing-image.log"
if grep -q 'unbound variable' "$test_root/missing-image.log"; then echo 'Missing image diagnostic failed'; exit 1; fi
assert_no_call ' up '
TEST_MISSING_IMAGE=0
python3 "$scripts/prepare-public-bundle.py" "$bundle"
[ ! -e "$bundle/.env.offline" ]
# Camera and GB28181 passwords are sealed with a key generated on the target.
grep -q '^IOT_VIDEO_CREDENTIAL_KEY=__TORCHLINK_RANDOM_BASE64_32__$' "$bundle/.env.offline.template"
grep -q '^IOT_EMBEDDING_API_KEY=$' "$bundle/.env.offline.template"
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$bundle"
[ -s "$bundle/.env.offline" ]
if grep -q '__TORCHLINK_RANDOM_' "$bundle/.env.offline"; then echo 'Public template was not initialized'; exit 1; fi
grep -Eq '^IOT_VIDEO_CREDENTIAL_KEY=[A-Za-z0-9+/]{43}=$' "$bundle/.env.offline"
assert_call 'up -d --no-build --pull never'
assert_no_call ' build | compose .* pull '
cp "$bundle/.env.offline" "$test_root/public-original"
bash "$scripts/deploy-offline.sh" --bundle-dir "$bundle"
cmp "$test_root/public-original" "$bundle/.env.offline"
echo 'PASS public bundle: target credentials, real Compose parsing and unchanged configuration on rerun'
printf 'corruption' >> "$bundle/images.tar.gz"
: > "$TEST_CALLS"
if bash "$scripts/deploy-offline.sh" --bundle-dir "$bundle"; then echo 'Corrupt archive accepted' >&2; exit 1; fi
assert_no_call '^load '
echo 'PASS offline: complete bundle, no network, repeatability and corrupt/missing image checks'

# Camera live module: packaged and deployed by default; an explicit opt-out is kept.
grep -qx 'video' "$bundle/profiles.txt"
grep -q '^IOT_VIDEO_MODULE=on$' "$test_root/offline-original"
grep -q '^IOT_CAPACITY_MODULE=off$' "$test_root/offline-original"
grep -q '^IOT_OPS_CAPACITY_URL=$' "$test_root/offline-original"
grep -q '^IOT_OPS_MODULE=on$' "$test_root/offline-original"
grep -q '^IOT_OPS_PROMETHEUS_URL=http://prometheus:9090$' "$test_root/offline-original"
profiles_are() {
  local actual
  actual="$(grep '^COMPOSE_PROFILES=' "$1" | tail -1 | cut -d= -f2- | tr ',' '\n' | grep -v '^$' | sort | paste -sd, - || true)"
  [ "$actual" = "$2" ] || { printf 'COMPOSE_PROFILES of %s is %s, want %s\n' "$1" "$actual" "$2" >&2; exit 1; }
}
profiles_are "$test_root/.env.online" clickhouse,kafka,ops,rustfs,video
grep -q '^IOT_VIDEO_MEDIA_API_URL=http://zlmediakit:80$' "$test_root/.env.online"
: > "$TEST_CALLS"
bash "$scripts/package-offline.sh" --output-dir "$test_root/video-bundles" --skip-docker-runtime
vbundles=("$test_root"/video-bundles/iot-platform-offline-*)
vbundle="${vbundles[0]}"
grep -qx 'video' "$vbundle/profiles.txt"
grep -q 'iot-zlmediakit:offline' "$vbundle/manifest.json"
grep -q '^IOT_VIDEO_MEDIA_API_URL=http://zlmediakit:80$' "$vbundle/.env.offline"
for key in IOT_VIDEO_MEDIA_SECRET IOT_VIDEO_HOOK_SECRET IOT_VIDEO_CREDENTIAL_KEY; do grep -Eq "^$key=.{24,}$" "$vbundle/.env.offline"; done
assert_commented_env "$vbundle/.env.offline"
assert_call '--profile video build --pull zlmediakit'
[ -f "$vbundle/scripts/video-module.sh" ] && [ -f "$vbundle/scripts/video-module.ps1" ] && [ -f "$vbundle/scripts/lib/deployment.sh" ]
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" > "$test_root/video-deploy.log"
assert_call '--profile video'
grep -q 'IOT_VIDEO_RTC_EXTERN_IP' "$test_root/video-deploy.log"
video_key="$(grep '^IOT_VIDEO_CREDENTIAL_KEY=' "$vbundle/.env.offline")"
bash "$vbundle/scripts/video-module.sh" disable --mode offline --env-file "$vbundle/.env.offline" > /dev/null
grep -q '^IOT_VIDEO_MEDIA_API_URL=$' "$vbundle/.env.offline"
grep -q '^IOT_VIDEO_MODULE=off$' "$vbundle/.env.offline"
assert_call 'rm -f zlmediakit'
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" > /dev/null
assert_no_call '--profile video'
bash "$vbundle/scripts/video-module.sh" enable --mode offline --env-file "$vbundle/.env.offline" --rtc-ip 192.0.2.10 > /dev/null
grep -q '^IOT_VIDEO_RTC_EXTERN_IP=192.0.2.10$' "$vbundle/.env.offline"
grep -q '^IOT_VIDEO_MEDIA_API_URL=http://zlmediakit:80$' "$vbundle/.env.offline"
grep -q '^IOT_VIDEO_MODULE=on$' "$vbundle/.env.offline"
[ "$video_key" = "$(grep '^IOT_VIDEO_CREDENTIAL_KEY=' "$vbundle/.env.offline")" ] || { echo 'Camera credential key was rotated' >&2; exit 1; }
assert_call 'up -d --no-build --pull never --wait --wait-timeout 120 zlmediakit'
: > "$TEST_CALLS"
bash "$scripts/package-offline.sh" --output-dir "$test_root/novideo-bundles" --without-video --skip-docker-runtime --skip-bundle-archive > /dev/null
nbundles=("$test_root"/novideo-bundles/iot-platform-offline-*)
if grep -qx 'video' "${nbundles[0]}/profiles.txt"; then echo 'Opt-out bundle includes video' >&2; exit 1; fi
grep -q '^IOT_VIDEO_MODULE=off$' "${nbundles[0]}/.env.offline"
assert_no_call 'zlmediakit'
[ ! -e "${nbundles[0]}.tar" ] && [ ! -e "${nbundles[0]}.tar.sha256" ]
# A failed tar must not publish a completed archive or leave partial artifacts.
tar() { printf 'partial archive' > "$2"; return 48; }
export -f tar
if bash "$scripts/package-offline.sh" --output-dir "$test_root/failed-tar" --skip-docker-runtime > "$test_root/failed-tar.log" 2>&1; then
  echo 'Archive failure ignored' >&2; exit 1
fi
unset -f tar
failed_bundles=("$test_root"/failed-tar/iot-platform-offline-*/)
[ -f "${failed_bundles[0]}manifest.json" ]
[ -z "$(find "$test_root/failed-tar" -maxdepth 1 -type f -print)" ]
echo 'PASS complete tar: explicit opt-out and cleanup after archive failure'
# Online: --video off is kept by later default deployments; --video on restores it.
cp "$test_root/.env.online" "$test_root/.env.online-video"
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-video" --video off > /dev/null
grep -q '^IOT_VIDEO_MEDIA_API_URL=$' "$test_root/.env.online-video"
profiles_are "$test_root/.env.online-video" clickhouse,kafka,ops,rustfs
assert_call '--profile video rm -sf zlmediakit'
assert_no_call 'build --pull .*zlmediakit'
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-video" > /dev/null
grep -q '^IOT_VIDEO_MODULE=off$' "$test_root/.env.online-video"
assert_no_call 'build --pull .*zlmediakit'
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-video" --video on > /dev/null
profiles_are "$test_root/.env.online-video" clickhouse,kafka,ops,rustfs,video
assert_call 'build --pull platform-api platform-web backup-service postgres deepseek-harness embedding zlmediakit'
assert_no_call ' pull .*zlmediakit'
"$TEST_COMPOSE" --env-file "$test_root/.env.online-video" -f "$scripts/../compose.yaml" config > "$test_root/video-online.yaml"
grep -q 'published: "5060"' "$test_root/video-online.yaml"
grep -q 'published: "30063"' "$test_root/video-online.yaml"
# Management consoles and Kafka's external listener stay on the host by default.
for port in 18083 9001 19092; do
  grep -B1 "target: $port\$" "$test_root/video-online.yaml" | grep 'host_ip: 127.0.0.1' >/dev/null
done
cp "$test_root/.env.online-video" "$test_root/.env.online-kafka"
set_env_for_test() { grep -v "^$2=" "$1" > "$1.tmp"; printf '%s=%s\n' "$2" "$3" >> "$1.tmp"; mv "$1.tmp" "$1"; }
set_env_for_test "$test_root/.env.online-kafka" IOT_KAFKA_PUBLIC_BROKERS kafka.example.test:19092
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-kafka" > /dev/null
grep -q '^KAFKA_BIND_ADDRESS=0.0.0.0$' "$test_root/.env.online-kafka"
echo 'PASS video module: default on, GB28181 ports, offline packaging, opt-out kept and online toggle'

# Capacity-test module: off by default in production deployments; --capacity
# on deploys it from the platform image with a generated token and later
# default deployments keep the choice; the module script and the offline
# switch toggle it.
cp "$test_root/.env.online" "$test_root/.env.online-capacity"
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-capacity" > /dev/null
grep -q '^IOT_CAPACITY_MODULE=off$' "$test_root/.env.online-capacity"
grep -q '^IOT_OPS_CAPACITY_URL=$' "$test_root/.env.online-capacity"
assert_call '--profile capacity rm -sf capacity'
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-capacity" --capacity on > /dev/null
grep -q '^IOT_CAPACITY_MODULE=on$' "$test_root/.env.online-capacity"
grep -q '^IOT_OPS_CAPACITY_URL=http://capacity:7080$' "$test_root/.env.online-capacity"
grep -Eq '^IOT_OPS_CAPACITY_TOKEN=.{32,}$' "$test_root/.env.online-capacity"
grep -Eq '^COMPOSE_PROFILES=.*capacity' "$test_root/.env.online-capacity"
assert_no_call ' pull .*capacity'
assert_no_call 'rm -sf capacity'
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-capacity" > /dev/null
grep -q '^IOT_CAPACITY_MODULE=on$' "$test_root/.env.online-capacity"
assert_no_call 'rm -sf capacity'
assert_commented_env "$test_root/.env.online-capacity"
capacity_token="$(grep '^IOT_OPS_CAPACITY_TOKEN=' "$test_root/.env.online-capacity" | cut -d= -f2-)"
"$TEST_COMPOSE" --env-file "$test_root/.env.online-capacity" -f "$scripts/../compose.yaml" config > "$test_root/capacity-online.yaml"
grep -q '/app/capacity-test' "$test_root/capacity-online.yaml"
grep -q "IOT_CAPACITY_SERVICE_TOKEN: $capacity_token" "$test_root/capacity-online.yaml"
grep -q "IOT_OPS_CAPACITY_TOKEN: $capacity_token" "$test_root/capacity-online.yaml"
if grep -q 'published: "7080"' "$test_root/capacity-online.yaml"; then echo 'Capacity service must not publish a host port' >&2; exit 1; fi
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-capacity" --capacity off > /dev/null
grep -q '^IOT_CAPACITY_MODULE=off$' "$test_root/.env.online-capacity"
grep -q '^IOT_OPS_CAPACITY_URL=$' "$test_root/.env.online-capacity"
assert_call '--profile capacity rm -sf capacity'
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-capacity" > /dev/null
grep -q '^IOT_CAPACITY_MODULE=off$' "$test_root/.env.online-capacity"
assert_call '--profile capacity rm -sf capacity'
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-capacity" --capacity on > /dev/null
grep -q '^IOT_CAPACITY_MODULE=on$' "$test_root/.env.online-capacity"
[ "$capacity_token" = "$(grep '^IOT_OPS_CAPACITY_TOKEN=' "$test_root/.env.online-capacity" | cut -d= -f2-)" ] || { echo 'Capacity token was rotated' >&2; exit 1; }
: > "$TEST_CALLS"
bash "$scripts/capacity-module.sh" disable --mode online --env-file "$test_root/.env.online-capacity" > /dev/null
grep -q '^IOT_CAPACITY_MODULE=off$' "$test_root/.env.online-capacity"
grep -q '^IOT_OPS_CAPACITY_URL=$' "$test_root/.env.online-capacity"
assert_call 'rm -f capacity'
assert_call 'up -d --no-deps --no-build platform-api'
: > "$TEST_CALLS"
bash "$scripts/capacity-module.sh" enable --mode online --env-file "$test_root/.env.online-capacity" > /dev/null
grep -q '^IOT_CAPACITY_MODULE=on$' "$test_root/.env.online-capacity"
assert_call 'up -d --no-build --pull never capacity'
if bash "$scripts/capacity-module.sh" enable --mode local --env-file "$test_root/.env.online-capacity" >/dev/null 2>&1; then echo 'Capacity module accepted local mode' >&2; exit 1; fi
if bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-capacity" --capacity maybe >/dev/null 2>&1; then echo 'Accepted invalid capacity switch' >&2; exit 1; fi
[ -f "$vbundle/scripts/capacity-module.sh" ] && [ -f "$vbundle/scripts/capacity-module.ps1" ]
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" > /dev/null
grep -q '^IOT_CAPACITY_MODULE=off$' "$vbundle/.env.offline"
assert_call '--profile capacity rm -sf capacity'
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" --capacity on > /dev/null
grep -q '^IOT_CAPACITY_MODULE=on$' "$vbundle/.env.offline"
grep -Eq '^IOT_OPS_CAPACITY_TOKEN=.{32,}$' "$vbundle/.env.offline"
assert_call '--profile capacity'
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" --capacity off > /dev/null
grep -q '^IOT_CAPACITY_MODULE=off$' "$vbundle/.env.offline"
assert_call '--profile capacity rm -sf capacity'
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" > /dev/null
grep -q '^IOT_CAPACITY_MODULE=off$' "$vbundle/.env.offline"
echo 'PASS capacity module: default off, generated token, choice kept, module toggle and offline switch'
# Monitoring stack (profile ops): deployed by default; --ops off removes it,
# clears the API's component URLs and is kept; --ops on restores both.
cp "$test_root/.env.online" "$test_root/.env.online-ops"
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-ops" --ops off > /dev/null
grep -q '^IOT_OPS_MODULE=off$' "$test_root/.env.online-ops"
grep -q '^IOT_OPS_PROMETHEUS_URL=$' "$test_root/.env.online-ops"
if grep -Eq '^COMPOSE_PROFILES=.*ops' "$test_root/.env.online-ops"; then echo 'ops profile kept after --ops off' >&2; exit 1; fi
assert_call '--profile ops rm -sf ops-init prometheus loki alloy grafana alertmanager node-exporter'
assert_no_call ' pull .*prometheus'
"$TEST_COMPOSE" --env-file "$test_root/.env.online-ops" -f "$scripts/../compose.yaml" config > "$test_root/ops-off.yaml"
if grep -q '^  prometheus:' "$test_root/ops-off.yaml"; then echo 'Prometheus deployed with ops off' >&2; exit 1; fi
grep -q 'IOT_OPS_PROMETHEUS_URL: ""' "$test_root/ops-off.yaml"
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-ops" > /dev/null
grep -q '^IOT_OPS_MODULE=off$' "$test_root/.env.online-ops"
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-ops" --ops on > /dev/null
grep -q '^IOT_OPS_MODULE=on$' "$test_root/.env.online-ops"
grep -q '^IOT_OPS_PROMETHEUS_URL=http://prometheus:9090$' "$test_root/.env.online-ops"
grep -Eq '^COMPOSE_PROFILES=.*ops' "$test_root/.env.online-ops"
assert_call ' pull .*prometheus'
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" > /dev/null
assert_call '--profile ops'
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" --ops off > /dev/null
grep -q '^IOT_OPS_MODULE=off$' "$vbundle/.env.offline"
assert_call '--profile ops rm -sf ops-init prometheus'
if bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-ops" --ops maybe >/dev/null 2>&1; then echo 'Accepted invalid ops switch' >&2; exit 1; fi
echo 'PASS ops module: default on, opt-out removes services and URLs, choice kept, online and offline switch'
# ClickHouse (profile clickhouse): deployed by default; --clickhouse off removes
# the service, clears the API's URL so everything stays in PostgreSQL, and is
# kept; --clickhouse on restores the bundled server's address.
cp "$test_root/.env.online" "$test_root/.env.online-ch"
grep -q '^IOT_CLICKHOUSE_MODULE=on$' "$test_root/.env.online-ch"
"$TEST_COMPOSE" --env-file "$test_root/.env.online-ch" -f "$scripts/../compose.yaml" config > "$test_root/ch-on.yaml"
grep -q '^  clickhouse:' "$test_root/ch-on.yaml"
grep -q 'IOT_CLICKHOUSE_URL: http://iot:.*@clickhouse:8123?database=iot' "$test_root/ch-on.yaml"
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-ch" --clickhouse off > /dev/null 2>&1
grep -q '^IOT_CLICKHOUSE_MODULE=off$' "$test_root/.env.online-ch"
grep -q '^IOT_CLICKHOUSE_URL=$' "$test_root/.env.online-ch"
profiles_are "$test_root/.env.online-ch" kafka,ops,rustfs,video
assert_call '--profile clickhouse rm -sf clickhouse clickhouse-tool-admin'
"$TEST_COMPOSE" --env-file "$test_root/.env.online-ch" -f "$scripts/../compose.yaml" config > "$test_root/ch-off.yaml"
if grep -q '^  clickhouse:' "$test_root/ch-off.yaml"; then echo 'ClickHouse deployed with clickhouse off' >&2; exit 1; fi
grep -q 'IOT_CLICKHOUSE_URL: ""' "$test_root/ch-off.yaml"
grep -q 'IOT_CAPACITY_CLICKHOUSE_URL: ""' "$test_root/ch-off.yaml" || ! grep -q 'IOT_CAPACITY_CLICKHOUSE_URL' "$test_root/ch-off.yaml"
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-ch" > /dev/null 2>&1
grep -q '^IOT_CLICKHOUSE_MODULE=off$' "$test_root/.env.online-ch"
bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-ch" --clickhouse on > /dev/null
grep -q '^IOT_CLICKHOUSE_MODULE=on$' "$test_root/.env.online-ch"
if grep -q '^IOT_CLICKHOUSE_URL=' "$test_root/.env.online-ch"; then echo 'empty ClickHouse URL kept after --clickhouse on' >&2; exit 1; fi
profiles_are "$test_root/.env.online-ch" clickhouse,kafka,ops,rustfs,video
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" > /dev/null
assert_call '--profile clickhouse'
: > "$TEST_CALLS"
bash "$scripts/deploy-offline.sh" --bundle-dir "$vbundle" --clickhouse off > /dev/null 2>&1
grep -q '^IOT_CLICKHOUSE_MODULE=off$' "$vbundle/.env.offline"
assert_call '--profile clickhouse rm -sf clickhouse clickhouse-tool-admin'
if bash "$scripts/deploy-online.sh" --env-file "$test_root/.env.online-ch" --clickhouse maybe >/dev/null 2>&1; then echo 'Accepted invalid clickhouse switch' >&2; exit 1; fi
echo 'PASS clickhouse module: default on, opt-out removes the service and URL, choice kept, online and offline switch'
# External API settings survive re-runs.
cloud_env="$test_root/.env.online-cloud"
cp "$test_root/.env.online" "$cloud_env"
cat >> "$cloud_env" <<'EOF'
IOT_EMBEDDING_URL=https://embedding.example.com/v1
IOT_EMBEDDING_MODEL=operator-model
IOT_EMBEDDING_API_KEY=operator-key
IOT_EMBEDDING_DIMENSIONS=768
IOT_EMBEDDING_BATCH_SIZE=4
EOF
: > "$TEST_CALLS"
bash "$scripts/deploy-online.sh" --env-file "$cloud_env" > /dev/null
grep -q '^IOT_EMBEDDING_URL=https://embedding.example.com/v1$' "$cloud_env"
grep -q '^IOT_EMBEDDING_MODEL=operator-model$' "$cloud_env"
grep -q '^IOT_EMBEDDING_API_KEY=operator-key$' "$cloud_env"
grep -q '^IOT_EMBEDDING_DIMENSIONS=768$' "$cloud_env"
grep -q '^IOT_EMBEDDING_BATCH_SIZE=4$' "$cloud_env"
echo 'PASS cloud AI: operator settings kept'

# Minimal single-node preset: only PostgreSQL + EMQX + platform/Harness/embedding/backup.
: > "$TEST_CALLS"
minimal_env="$test_root/.env.online-minimal"
bash "$scripts/deploy-online.sh" --env-file "$minimal_env" --minimal > /dev/null 2>&1
profiles_are "$minimal_env" ''
grep -q '^IOT_KAFKA_BROKERS=$' "$minimal_env"
grep -q '^IOT_MINIO_ENDPOINT=$' "$minimal_env"
grep -q '^IOT_CLICKHOUSE_URL=$' "$minimal_env"
grep -q '^IOT_REDIS_ADDR=$' "$minimal_env"
grep -q '^IOT_RERANK_URL=$' "$minimal_env"
"$TEST_COMPOSE" --env-file "$minimal_env" -f "$scripts/../compose.yaml" config > "$test_root/minimal-online.yaml"
for absent in redpanda rustfs clickhouse redis prometheus zlmediakit reranker capacity; do
  if grep -q "^  $absent:" "$test_root/minimal-online.yaml"; then echo "Minimal Compose unexpectedly includes $absent" >&2; exit 1; fi
done
: > "$TEST_CALLS"
bash "$scripts/package-offline.sh" --output-dir "$test_root/minimal-bundles" --minimal --skip-docker-runtime --skip-bundle-archive > /dev/null
mbundles=("$test_root"/minimal-bundles/iot-platform-offline-*)
mbundle="${mbundles[0]}"
[ -f "$mbundle/images.tar.gz" ] && [ -f "$mbundle/images.tar.gz.sha256" ]
for absent_img in redpanda rustfs clickhouse redis prometheus iot-zlmediakit iot-local-reranker; do
  if grep -q "$absent_img" "$mbundle/manifest.json"; then echo "Minimal offline bundle unexpectedly includes $absent_img" >&2; exit 1; fi
done
bash "$scripts/deploy-offline.sh" --bundle-dir "$mbundle" > /dev/null 2>&1
profiles_are "$mbundle/.env.offline" ''
# Prometheus file_sd_configs adapts Redpanda targets across kafka=on and kafka=off.
grep -q '/prometheus/targets-redpanda.json' "$scripts/../ops/prometheus/prometheus.yml"
assert_prometheus_kafka_config() {
  local expected="$1"
  shift
  "$TEST_COMPOSE" "$@" --profile ops config --format json prometheus > "$test_root/prometheus.json"
  python3 - "$test_root/prometheus.json" "$expected" <<'PYTHON'
import json
import sys

with open(sys.argv[1]) as config:
    prometheus = json.load(config)["services"]["prometheus"]
if prometheus["environment"]["IOT_KAFKA_MODULE"] != sys.argv[2]:
    sys.exit("Unexpected Prometheus Kafka environment setting")
if prometheus["labels"]["iot.prometheus.kafka-module"] != sys.argv[2]:
    sys.exit("Unexpected Prometheus Kafka label")
if not any("/prometheus/targets-redpanda.json" in arg for arg in prometheus["entrypoint"]):
    sys.exit("Prometheus entrypoint is missing its Redpanda targets file")
PYTHON
}
assert_prometheus_kafka_config on --env-file "$test_root/.env.online" -f "$scripts/../compose.yaml"
prom_online_off_env="$test_root/.env.online-prom-kafka-off"
cp "$test_root/.env.online" "$prom_online_off_env"
bash "$scripts/deploy-online.sh" --env-file "$prom_online_off_env" --kafka off --ops on > /dev/null 2>&1
assert_prometheus_kafka_config off --env-file "$prom_online_off_env" -f "$scripts/../compose.yaml"
prom_local_off_env="$test_root/.env.local-prom-kafka-off"
cp "$test_root/.env.local" "$prom_local_off_env"
bash "$scripts/setup-local.sh" --env-file "$prom_local_off_env" --include-ops --kafka off --skip-code-deps > /dev/null
assert_prometheus_kafka_config off --project-name iot-platform-local --env-file "$prom_local_off_env" -f "$scripts/../compose.local.yaml"
echo 'PASS minimal preset & Prometheus redpanda file_sd_configs across online, local and offline'
