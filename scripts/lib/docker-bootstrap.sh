#!/usr/bin/env bash
# Linux runtime bootstrap. Offline mode never downloads anything.
docker_runtime_service_exists() {
  command -v dockerd >/dev/null 2>&1 || [ -f /etc/systemd/system/docker.service ] || [ -f /usr/lib/systemd/system/docker.service ]
}

docker_runtime_arch() {
  case "${1:-$(uname -m)}" in
    x86_64|amd64) printf x86_64;;
    aarch64|arm64) printf aarch64;;
    *) echo 'Docker 自动安装仅支持 Linux amd64 / arm64。' >&2; return 1;;
  esac
}

docker_compose_ready() {
  local value major minor patch
  value="$(docker compose version --short 2>/dev/null)" || return 1
  value="${value#v}"
  IFS=. read -r major minor patch <<< "$value"
  [[ "$major" =~ ^[0-9]+$ && "$minor" =~ ^[0-9]+$ ]] || return 1
  patch="${patch%%[-+]*}"
  [[ "$patch" =~ ^[0-9]+$ ]] || return 1
  [ "$major" -gt 2 ] || { [ "$major" -eq 2 ] && { [ "$minor" -gt 24 ] || { [ "$minor" -eq 24 ] && [ "$patch" -ge 4 ]; }; }; }
}

docker_buildx_ready() {
  local output token value major minor
  output="$(docker buildx version 2>/dev/null)" || return 1
  value=''
  for token in $output; do
    case "$token" in
      v[0-9]*.[0-9]*|[0-9]*.[0-9]*)
        value="${token#v}"
        break
        ;;
    esac
  done
  [ -n "$value" ] || return 1
  IFS=. read -r major minor _ <<< "$value"
  [[ "$major" =~ ^[0-9]+$ && "$minor" =~ ^[0-9]+$ ]] || return 1
  [ "$major" -gt 0 ] || [ "$minor" -ge 17 ]
}

docker_runtime_hash() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'
  else shasum -a 256 "$1" | awk '{print $1}'; fi
}

docker_runtime_download() {
  local url="$1" path="$2"
  if command -v curl >/dev/null 2>&1; then
    curl --fail --location --retry 3 --connect-timeout 20 --output "$path" "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -O "$path" "$url"
  elif command -v apt-get >/dev/null 2>&1; then
    # Minimal Ubuntu images may have neither curl nor wget.
    docker_runtime_root apt-get update || return 1
    docker_runtime_root env DEBIAN_FRONTEND=noninteractive apt-get install -y curl ca-certificates || return 1
    curl --fail --location --retry 3 --connect-timeout 20 --output "$path" "$url"
  else
    echo '下载 Docker 需要 curl 或 wget。' >&2; return 1
  fi
  [ -s "$path" ] || { echo "下载文件为空：$path" >&2; return 1; }
}

# Expected SHA256 of the pinned downloads. Compose and buildx match their
# published checksum files; Docker publishes none for the static archives, so
# those were recorded from download.docker.com when the versions were pinned.
docker_runtime_pinned_hash() {
  case "$1/$2" in
    docker-24.0.9.tgz/x86_64) printf 692ecfc28333485d184f628b74c25b2894cee9495a51a5418ba60ef95bf733ca;;
    docker-24.0.9.tgz/aarch64) printf 7e999590330a15469de20ac37051407d222ea73c71c10c05d61666d42c5922d1;;
    docker-28.5.2.tgz/x86_64) printf ea90cfd12e1eeb12aa1c971741adb8bd4ed88e2a574eaac13f5029a1dbc6300d;;
    docker-28.5.2.tgz/aarch64) printf 9e4f82996ab790724094475ebed33a736434bfe5d45231b676fef22ffb80044d;;
    docker-compose/x86_64) printf a0d30a63ddb6bc77ccb68bf0eb9adebba2f8b1d8615dc8c986b924e80b9a7aed;;
    docker-compose/aarch64) printf 100f474cd86417310b3037847ff089da2103789a649be6564d169bc280d3a494;;
    docker-buildx/x86_64) printf 903090816da68f8bc1a2ff5346dd163a5adacfce4548d003c75df42cd47a9bf4;;
    docker-buildx/aarch64) printf 05c88e0f9152825e609a1cdb391faf14d5f94d23d071eaecb87bae69d98da8b8;;
    *) return 1;;
  esac
}

# Downloads one pinned file and refuses it unless its SHA256 matches.
docker_runtime_fetch_pinned() {
  local url="$1" directory="$2" name="$3" arch="$4" expected actual
  # The deployment smoke test downloads mock files and supplies their hash.
  expected="${IOT_TEST_DOCKER_RUNTIME_HASH:-}"
  [ -n "$expected" ] || expected="$(docker_runtime_pinned_hash "$name" "$arch")" || { echo "没有 $name ($arch) 的固定校验值。" >&2; return 1; }
  docker_runtime_download "$url" "$directory/$name" || return 1
  actual="$(docker_runtime_hash "$directory/$name")"
  if [ "$actual" != "$expected" ]; then
    rm -f "$directory/$name"
    echo "下载的 $name SHA256 与固定值不符（实际 $actual，应为 $expected），已删除：$url" >&2
    return 1
  fi
  printf '%s\n' "$actual" > "$directory/$name.sha256"
}

# Called on the connected packaging machine; also used by online bootstrap.
# Third argument (1) adds legacy Docker 24.0.9 for CentOS 7 / 3.x-4.x kernels.
prepare_docker_runtime() {
  local directory="$1" arch legacy="${3:-0}"
  arch="$(docker_runtime_arch "$2")" || return 1
  mkdir -p "$directory"
  printf '%s\n' "$arch" > "$directory/architecture"
  docker_runtime_fetch_pinned "https://download.docker.com/linux/static/stable/$arch/docker-28.5.2.tgz" "$directory" "docker-28.5.2.tgz" "$arch" || return 1
  if [ "$legacy" = 1 ]; then
    docker_runtime_fetch_pinned "https://download.docker.com/linux/static/stable/$arch/docker-24.0.9.tgz" "$directory" "docker-24.0.9.tgz" "$arch" || return 1
  fi
  docker_runtime_fetch_pinned "https://github.com/docker/compose/releases/download/v2.27.3/docker-compose-linux-$arch" "$directory" docker-compose "$arch" || return 1
}

verify_docker_runtime_file() {
  local file="$1" expected actual
  [ -s "$file" ] && [ -f "$file.sha256" ] || { echo "离线包缺少 Docker 安装文件或校验值：${file}。请重新打包。" >&2; return 1; }
  expected="$(awk 'NR==1 {print tolower($1)}' "$file.sha256" | tr -d '\r')"
  actual="$(docker_runtime_hash "$file")"
  [ "$expected" = "$actual" ] || { echo "Docker 安装文件 SHA256 校验失败：$file" >&2; return 1; }
}

docker_runtime_root() {
  if [ "$(id -u)" -eq 0 ]; then "$@"
  elif command -v sudo >/dev/null 2>&1; then sudo "$@"
  else echo '安装或启动 Docker 需要 root 权限，请以 root 重新执行部署脚本。' >&2; return 1; fi
}

# The private runtime is the only installation this project may relabel/restart.
docker_runtime_is_managed_local() {
  local endpoint
  command -v systemctl >/dev/null 2>&1 || return 1
  if [ -n "${DOCKER_CONTEXT:-}" ]; then
    endpoint="$(docker context inspect "$DOCKER_CONTEXT" --format '{{.Endpoints.docker.Host}}' 2>/dev/null)"
  else
    endpoint="${DOCKER_HOST:-$(docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null)}"
  fi
  case "$endpoint" in unix:///var/run/docker.sock|unix:///run/docker.sock) ;; *) return 1;; esac
  systemctl show docker -p ExecStart 2>/dev/null | grep -q '/usr/local/lib/iot-docker/dockerd'
}

docker_runtime_host_identity() {
  (
    . /etc/os-release
    ID="$(printf '%s' "${ID:-}" | tr '[:upper:]' '[:lower:]')"
    if [ "$ID" = openeuler ] && [ "${VERSION_ID:-}" = 24.03 ]; then
      case "${VERSION:-}" in '24.03 (LTS SP4)'|'24.03 (LTS-SP4)') VERSION='24.03 (LTS-SP4)';; esac
    fi
    printf '%s\n%s\n%s\n%s\n' "$ID" "${VERSION_ID:-}" "${VERSION:-}" "$(uname -m)"
  )
}

docker_runtime_install_packages() {
  local directory="$1" package actual expected repo_dir manager status=0 baseurl keys=''
  shift
  [ "$#" -gt 0 ] || { echo '必须明确指定要安装的系统包。' >&2; return 1; }
  # Prepared OS-specific sets cannot be used on a different release/architecture.
  if [ -f "$directory/packages/target-os" ]; then
    verify_docker_runtime_file "$directory/packages/target-os" || return 1
    actual="$(docker_runtime_host_identity)" || return 1
    expected="$(cat "$directory/packages/target-os")"
    [ "$actual" = "$expected" ] || { echo '离线系统依赖与目标 OS/发行版/架构不匹配，请重新准备匹配的依赖包。' >&2; return 1; }
  fi
  compgen -G "$directory/packages/*.rpm" >/dev/null || { echo '离线包缺少 SELinux/系统依赖 RPM；请使用 openEuler 专用打包选项或提供匹配的 DockerPackagesDir。' >&2; return 1; }
  for package in "$directory"/packages/*.rpm; do verify_docker_runtime_file "$package" || return 1; done
  verify_docker_runtime_file "$directory/packages/repodata/repomd.xml" || {
    echo '旧 RPM 目录缺少本地软件源索引。openEuler 包请在联网打包机运行 scripts/repair-offline-openeuler.sh 修复；不要强制安装全部 RPM。' >&2
    return 1
  }
  for package in "$directory"/packages/repodata/*; do
    case "$package" in *.sha256) continue;; esac
    verify_docker_runtime_file "$package" || return 1
  done
  directory="$(cd "$directory/packages" && pwd)" || return 1
  # Escape path characters that have special meaning in file URLs / repo config.
  baseurl="${directory//%/%25}"; baseurl="${baseurl// /%20}"; baseurl="${baseurl//#/%23}"; baseurl="${baseurl//\$/%24}"
  for package in "$directory"/RPM-GPG-KEY-*; do
    case "$package" in *.sha256) continue;; esac
    [ -f "$package" ] || continue
    verify_docker_runtime_file "$package" || return 1
    keys+=" file://$baseurl/$(basename "$package")"
  done
  [ -n "$keys" ] || { echo '本地 RPM 软件源缺少 RPM-GPG-KEY-* 签名公钥。' >&2; return 1; }
  if command -v dnf >/dev/null 2>&1; then manager=dnf
  elif command -v yum >/dev/null 2>&1; then manager=yum
  else echo '离线 RPM 依赖需要 DNF 或 YUM 按包名解析；不支持直接批量 rpm 安装。' >&2; return 1; fi
  repo_dir="$(mktemp -d)" || return 1
  cat > "$repo_dir/iot-offline.repo" <<REPO
[iot-offline]
name=IoT offline system dependencies
baseurl=file://$baseurl
enabled=1
gpgcheck=1
gpgkey=$keys
metadata_expire=0
skip_if_unavailable=0
REPO
  # RPMs are candidates, not installation goals: keep existing boot packages and
  # let the solver select only dependencies required by the named roots.
  docker_runtime_root "$manager" --setopt="reposdir=$repo_dir" --disablerepo='*' \
    --enablerepo=iot-offline --setopt=install_weak_deps=False install -y "$@" || status=$?
  rm -rf -- "$repo_dir"
  return "$status"
}

docker_runtime_selinux_ready() {
  command -v semanage >/dev/null 2>&1 && command -v restorecon >/dev/null 2>&1 &&
    command -v matchpathcon >/dev/null 2>&1 &&
    matchpathcon -n /usr/bin/dockerd 2>/dev/null | grep -q ':container_runtime_exec_t:'
}

docker_runtime_selinux() {
  local mode="$1" directory="$2" phase="${3:-installed}" state pid context path active=0 repair=0
  command -v getenforce >/dev/null 2>&1 || return 0
  state="$(getenforce)"
  case "$state" in Enforcing|Permissive) ;; Disabled) return 0;; *) echo '无法读取 SELinux 状态。' >&2; return 1;; esac
  if ! docker_runtime_selinux_ready; then
    if [ "$mode" = offline ]; then
      docker_runtime_install_packages "$directory" container-selinux policycoreutils-python-utils || return 1
    elif command -v dnf >/dev/null 2>&1; then
      docker_runtime_root dnf install -y container-selinux policycoreutils-python-utils || return 1
    else
      echo 'SELinux 已启用，请先安装本发行版的 container-selinux 与 semanage 工具。' >&2; return 1
    fi
    docker_runtime_selinux_ready || { echo '容器 SELinux 策略或管理工具仍不可用；不会关闭 SELinux 继续部署。' >&2; return 1; }
    repair=1
  fi
  [ "$phase" != prerequisites ] || return 0
  if ! matchpathcon -n /usr/local/lib/iot-docker/dockerd | grep -q ':container_runtime_exec_t:'; then
    docker_runtime_root semanage fcontext -a -e /usr/bin /usr/local/lib/iot-docker || return 1
    repair=1
  fi
  for path in /usr/local/lib/iot-docker/dockerd /usr/local/lib/iot-docker/containerd /usr/local/lib/iot-docker/runc /var/lib/docker; do
    [ ! -e "$path" ] || matchpathcon -V "$path" >/dev/null 2>&1 || repair=1
  done
  if systemctl is-active --quiet docker; then
    active=1
    pid="$(systemctl show docker -p MainPID | sed 's/^MainPID=//')"
    context="$(ps -ww -p "$pid" -o label=)"
    [[ "$context" == *:container_runtime_t:* ]] || repair=1
    # A customized data root is not implicitly relabeled by this installer.
    path="$(docker info --format '{{.DockerRootDir}}')"
    [ "$path" = /var/lib/docker ] || { echo '受管 Docker 使用了自定义数据目录，请先配置该目录的 SELinux 策略。' >&2; return 1; }
  fi
  if [ "$repair" = 1 ]; then
    echo '正在配置受管 Docker 的 SELinux 标签；已运行的受管 Docker 将重启。'
    [ "$active" = 0 ] || docker_runtime_root systemctl stop docker || return 1
    for path in /usr/local/lib/iot-docker /var/lib/docker /run/docker /run/docker.sock /etc/docker; do
      [ ! -e "$path" ] || docker_runtime_root restorecon -R "$path" || return 1
    done
    [ "$active" = 0 ] || docker_runtime_root systemctl start docker || return 1
  fi
  # daemon liveness alone is insufficient: reject the init_t failure mode.
  if [ "$active" = 1 ]; then
    pid="$(systemctl show docker -p MainPID | sed 's/^MainPID=//')"
    context="$(ps -ww -p "$pid" -o label=)"
    [[ "$context" == *:container_runtime_t:* ]] || { echo 'Docker 仍未进入 container_runtime_t，停止部署；请检查容器策略和服务日志。' >&2; return 1; }
  fi
}

ensure_deployment_git() {
  command -v git >/dev/null 2>&1 && return 0
  if command -v apt-get >/dev/null 2>&1; then
    docker_runtime_root apt-get update || return 1
    docker_runtime_root env DEBIAN_FRONTEND=noninteractive apt-get install -y git ca-certificates || return 1
  elif command -v yum >/dev/null 2>&1; then
    docker_runtime_root yum install -y git ca-certificates || return 1
  else
    echo '当前步骤需要 Git，请安装 Git 后重新运行。' >&2; return 1
  fi
  command -v git >/dev/null 2>&1
}

docker_runtime_prerequisites() {
  local mode="$1" directory="$2" package repo
  if command -v iptables >/dev/null 2>&1 && command -v xz >/dev/null 2>&1 && command -v ps >/dev/null 2>&1; then return; fi
  if [ "$mode" = offline ]; then
    # Optional distro packages must be supplied for stripped-down Linux images.
    if command -v dpkg >/dev/null 2>&1 && compgen -G "$directory/packages/*.deb" >/dev/null; then
      for package in "$directory"/packages/*.deb; do verify_docker_runtime_file "$package" || return 1; done
      docker_runtime_root dpkg -i "$directory"/packages/*.deb || return 1
    elif ! command -v dpkg >/dev/null 2>&1 && command -v rpm >/dev/null 2>&1 && compgen -G "$directory/packages/*.rpm" >/dev/null; then
      docker_runtime_install_packages "$directory" iptables xz procps-ng || return 1
    else
      echo '系统缺少 iptables、xz 或 ps。请在打包时通过 --docker-packages-dir / -DockerPackagesDir 加入匹配目标系统的依赖包；离线部署不会访问软件源。' >&2
      return 1
    fi
  elif command -v apt-get >/dev/null 2>&1; then
    docker_runtime_root apt-get update || return 1
    docker_runtime_root env DEBIAN_FRONTEND=noninteractive apt-get install -y iptables xz-utils procps curl ca-certificates || return 1
  elif command -v yum >/dev/null 2>&1; then
    if [ -f /etc/centos-release ] && grep -q 'release 7\.' /etc/centos-release; then
      repo="$(mktemp -d)"
      cat > "$repo/centos7.repo" <<'REPO'
[iot-centos7]
name=CentOS 7.9 archive for Docker prerequisites
baseurl=https://vault.centos.org/7.9.2009/os/$basearch/
enabled=1
gpgcheck=1
gpgkey=file:///etc/pki/rpm-gpg/RPM-GPG-KEY-CentOS-7
REPO
      docker_runtime_root yum --setopt="reposdir=$repo" --disablerepo='*' --enablerepo=iot-centos7 install -y iptables xz procps-ng || return 1
    else
      docker_runtime_root yum install -y iptables xz procps-ng || return 1
    fi
  else
    echo '请先安装系统基础工具 iptables、xz 和 ps。' >&2; return 1
  fi
  command -v iptables >/dev/null && command -v xz >/dev/null && command -v ps >/dev/null
}

ensure_deployment_docker() {
  local mode="${1:-online}" directory="${2:-}" need_engine=0 need_compose=0 need_buildx=0 arch version stage unit name attempt build_arch
  # Keep working installations completely untouched, including remote contexts.
  if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1 && docker_compose_ready; then
    if [ "$mode" = offline ] || docker_buildx_ready; then
      if docker_runtime_is_managed_local; then docker_runtime_selinux "$mode" "$directory" || return 1; fi
      return 0
    fi
  fi
  case "${DOCKER_HOST:-}" in
    tcp://*|ssh://*) echo '当前配置的是远程 Docker，请先恢复远程连接或切换到本机；不会在本机安装替代服务。' >&2; return 1;;
  esac
  [ "$(uname -s)" = Linux ] || { echo '当前自动安装适用于 Linux；Windows/macOS 请安装并启动 Docker Desktop 后重试。' >&2; return 1; }
  command -v docker >/dev/null 2>&1 || need_engine=1
  if [ "$need_engine" -eq 1 ] || ! docker_compose_ready; then need_compose=1; fi
  if [ "$mode" = online ] && { [ "$need_engine" -eq 1 ] || ! docker_buildx_ready; }; then need_buildx=1; fi
  arch="$(docker_runtime_arch)" || return 1
  version=28.5.2
  # Legacy kernel compatibility; never downgrade an existing installation.
  case "$(uname -r)" in 3.*|4.*) version=24.0.9;; esac
  if [ "$need_engine" -eq 1 ] || [ "$need_compose" -eq 1 ] || [ "$need_buildx" -eq 1 ]; then
    if [ "$mode" = online ]; then
      directory="$(mktemp -d)"
      printf '%s\n' "$arch" > "$directory/architecture"
      if [ "$need_engine" -eq 1 ]; then
        docker_runtime_fetch_pinned "https://download.docker.com/linux/static/stable/$arch/docker-$version.tgz" "$directory" "docker-$version.tgz" "$arch" || return 1
      fi
      if [ "$need_compose" -eq 1 ]; then
        docker_runtime_fetch_pinned "https://github.com/docker/compose/releases/download/v2.27.3/docker-compose-linux-$arch" "$directory" docker-compose "$arch" || return 1
      fi
      if [ "$need_buildx" -eq 1 ]; then
        build_arch=amd64; [ "$arch" != aarch64 ] || build_arch=arm64
        docker_runtime_fetch_pinned "https://github.com/docker/buildx/releases/download/v0.39.1/buildx-v0.39.1.linux-$build_arch" "$directory" docker-buildx "$arch" || return 1
      fi
    fi
    [ -f "$directory/architecture" ] && [ "$(tr -d '\r\n' < "$directory/architecture")" = "$arch" ] || { echo 'Docker 离线安装包架构与目标系统不一致或安装包缺失。' >&2; return 1; }
    if [ "$need_engine" -eq 1 ]; then
      if [ "$mode" = offline ] && [ "$version" = 24.0.9 ] && [ ! -f "$directory/docker-24.0.9.tgz" ]; then
        echo "目标系统内核较旧（$(uname -r)），需要 Docker 24.0.9 兼容运行包；请在打包时添加 --legacy-kernel / -LegacyKernel。" >&2
        return 1
      fi
      verify_docker_runtime_file "$directory/docker-$version.tgz" || return 1
    fi
    if [ "$need_compose" -eq 1 ]; then verify_docker_runtime_file "$directory/docker-compose" || return 1; fi
    if [ "$need_buildx" -eq 1 ]; then verify_docker_runtime_file "$directory/docker-buildx" || return 1; fi
  fi
  if [ "$need_engine" -eq 1 ]; then
    command -v systemctl >/dev/null 2>&1 || { echo '自动安装 Docker 需要 systemd。' >&2; return 1; }
    # Avoid replacing a daemon when only its CLI is missing from PATH.
    if docker_runtime_service_exists; then
      echo '检测到已有 Docker 服务但找不到 CLI，请修复 PATH/已有安装后重试；不会覆盖它。' >&2; return 1
    fi
    docker_runtime_prerequisites "$mode" "$directory" || return 1
    docker_runtime_selinux "$mode" "$directory" prerequisites || return 1
    stage="$(mktemp -d)"
    # Only regular files under docker/ may be installed; never extract links
    # or arbitrary paths from a transported archive.
    tar -tzf "$directory/docker-$version.tgz" > "$stage/entries" || return 1
    while IFS= read -r name; do
      case "$name" in docker/|docker/docker|docker/dockerd|docker/containerd|docker/containerd-shim|docker/containerd-shim-runc-v2|docker/ctr|docker/runc|docker/docker-init|docker/docker-proxy) ;;
        *) echo "Docker 归档包含非预期路径：$name" >&2; return 1;;
      esac
    done < "$stage/entries"
    if tar -tvzf "$directory/docker-$version.tgz" | awk 'substr($0,1,1)!="-" && substr($0,1,1)!="d" {bad=1} END {exit !bad}'; then
      echo 'Docker 归档不能包含链接或特殊文件。' >&2; return 1
    fi
    tar -xzf "$directory/docker-$version.tgz" -C "$stage" || return 1
    for name in docker dockerd containerd containerd-shim-runc-v2 ctr runc docker-init docker-proxy; do
      [ -f "$stage/docker/$name" ] || { echo "Docker 归档缺少 $name" >&2; return 1; }
    done
    docker_runtime_root install -d -m 0755 /usr/local/lib/iot-docker /usr/local/bin || return 1
    # Private daemon tools avoid overwriting a separately installed containerd.
    docker_runtime_root install -m 0755 "$stage"/docker/* /usr/local/lib/iot-docker/ || return 1
    docker_runtime_root ln -s /usr/local/lib/iot-docker/docker /usr/local/bin/docker || return 1
    unit="$stage/docker.service"
    cat > "$unit" <<'UNIT'
[Unit]
Description=Docker Engine (IoT deployment)
After=network-online.target
Wants=network-online.target
[Service]
Type=notify
Environment=PATH=/usr/local/lib/iot-docker:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
ExecStart=/usr/local/lib/iot-docker/dockerd
Restart=always
RestartSec=5
Delegate=yes
KillMode=process
LimitNOFILE=infinity
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
[Install]
WantedBy=multi-user.target
UNIT
    docker_runtime_root install -m 0644 "$unit" /etc/systemd/system/docker.service || return 1
    docker_runtime_root systemctl daemon-reload || return 1
    export PATH="/usr/local/bin:$PATH"
    hash -r
    echo "Docker $version 已安装。"
  fi
  if [ "$need_compose" -eq 1 ]; then
    docker_runtime_root install -d -m 0755 /usr/local/lib/docker /usr/local/lib/docker/cli-plugins || return 1
    docker_runtime_root install -m 0755 "$directory/docker-compose" /usr/local/lib/docker/cli-plugins/docker-compose || return 1
  fi
  if [ "$need_buildx" -eq 1 ]; then
    docker_runtime_root install -d -m 0755 /usr/local/lib/docker /usr/local/lib/docker/cli-plugins || return 1
    docker_runtime_root install -m 0755 "$directory/docker-buildx" /usr/local/lib/docker/cli-plugins/docker-buildx || return 1
  fi
  if ! docker info >/dev/null 2>&1; then
    if [ "$need_engine" = 1 ] || docker_runtime_is_managed_local; then
      docker_runtime_selinux "$mode" "$directory" || return 1
    fi
    docker_runtime_root systemctl enable --now docker || return 1
    for attempt in $(seq 1 30); do docker info >/dev/null 2>&1 && break; sleep 2; done
  fi
  docker info >/dev/null 2>&1 || { echo 'Docker 仍不可用；请检查 journalctl -u docker，以及当前账号的 Docker socket 权限。可用 sudo 重新执行部署脚本。' >&2; return 1; }
  if [ "$need_engine" = 1 ] || docker_runtime_is_managed_local; then
    docker_runtime_selinux "$mode" "$directory" || return 1
  fi
  docker_compose_ready || { echo '需要 Docker Compose 2.24.4+，请检查已有用户级插件是否覆盖了系统插件。' >&2; return 1; }
  if [ "$mode" = online ]; then docker_buildx_ready || { echo '需要 Docker Buildx 0.17+，请检查已有用户级插件是否覆盖了系统插件。' >&2; return 1; }; fi
}

# Packaging is performed on the connected host, never on the offline target.
prepare_openeuler_packages() {
  local directory="$1" script="$2" arch="$3" mode="${4:-download}" platform
  platform=amd64; case "$arch" in arm64|aarch64) platform=arm64;; amd64|x86_64) ;; *) return 1;; esac
  mkdir -p "$directory"
  directory="$(cd "$directory" && pwd)"
  docker run --rm --platform "linux/$platform" \
    --mount "type=bind,source=$directory,target=/packages" \
    --mount "type=bind,source=$script,target=/prepare.sh,readonly" \
    openeuler/openeuler:24.03-lts-sp4 bash /prepare.sh "$mode" || return 1
  verify_docker_runtime_file "$directory/target-os" || return 1
  verify_docker_runtime_file "$directory/repodata/repomd.xml" || return 1
  verify_docker_runtime_file "$directory/RPM-GPG-KEY-openEuler" || return 1
  compgen -G "$directory/container-selinux-*.rpm" >/dev/null || return 1
}
