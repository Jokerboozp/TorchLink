[CmdletBinding()]
param(
    [string]$BundleDir = "",
    [switch]$SkipHashCheck,
    [switch]$SkipHealthCheck,
    [switch]$Minimal,
    [ValidateSet("keep", "on", "off")][string]$Video = "keep",
    [ValidateSet("keep", "on", "off")][string]$Capacity = "keep",
    [ValidateSet("keep", "on", "off")][string]$Ops = "keep",
    [ValidateSet("keep", "on", "off")][string]$ClickHouse = "keep",
    [ValidateSet("keep", "on", "off")][string]$Kafka = "keep",
    [ValidateSet("keep", "on", "off")][string]$Rustfs = "keep",
    [ValidateSet("keep", "on", "off")][string]$Redis = "keep",
    [ValidateSet("keep", "on", "off")][string]$Reranker = "keep"
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

if ($Minimal) {
    if ($Video -eq 'keep') { $Video = 'off' }
    if ($Capacity -eq 'keep') { $Capacity = 'off' }
    if ($Ops -eq 'keep') { $Ops = 'off' }
    if ($ClickHouse -eq 'keep') { $ClickHouse = 'off' }
    if ($Kafka -eq 'keep') { $Kafka = 'off' }
    if ($Rustfs -eq 'keep') { $Rustfs = 'off' }
    if ($Redis -eq 'keep') { $Redis = 'off' }
    if ($Reranker -eq 'keep') { $Reranker = 'off' }
}

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
if ([string]::IsNullOrWhiteSpace($BundleDir)) {
    $BundleDir = Split-Path -Parent $scriptDir
}
$BundleDir = [System.IO.Path]::GetFullPath($BundleDir)

function Invoke-Checked {
    param([Parameter(Mandatory)][string[]]$Arguments)
    Write-Host ("> docker " + ($Arguments -join " ")) -ForegroundColor DarkGray
    & docker @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "Docker 命令失败，退出码 $LASTEXITCODE：docker $($Arguments -join ' ')"
    }
}

function Get-EnvValue {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][string]$Key)
    $processValue = [Environment]::GetEnvironmentVariable($Key, 'Process')
    if ($null -ne $processValue) { return $processValue }
    $value = $null
    foreach ($line in @(Get-Content -LiteralPath $Path -Encoding UTF8)) {
        if ($line -match ('^\s*' + [Regex]::Escape($Key) + '\s*=\s*(.*)$')) {
            $value = $matches[1].Trim().Trim('"').Trim("'")
        }
    }
    return $value
}

if (-not (Test-Path -LiteralPath $BundleDir -PathType Container)) {
    throw "离线包目录不存在：$BundleDir"
}
$envPath = Join-Path $BundleDir ".env.offline"
if (-not (Test-Path -LiteralPath $envPath -PathType Leaf) -and
    (Test-Path -LiteralPath (Join-Path $BundleDir '.env.offline.template') -PathType Leaf)) {
    & (Join-Path $scriptDir 'init-offline-env.ps1') -BundleDir $BundleDir
}
$composePath = Join-Path $BundleDir "compose.yaml"
$offlineComposePath = Join-Path $BundleDir "compose.offline.yaml"
if (Test-Path -LiteralPath (Join-Path $BundleDir "images.tar.gz") -PathType Leaf) {
    $archivePath = Join-Path $BundleDir "images.tar.gz"
    $hashPath = Join-Path $BundleDir "images.tar.gz.sha256"
} else {
    $archivePath = Join-Path $BundleDir "images.tar"
    $hashPath = Join-Path $BundleDir "images.tar.sha256"
}
$profilesPath = Join-Path $BundleDir "profiles.txt"
foreach ($path in @($envPath, $composePath, $offlineComposePath, $archivePath, $hashPath)) {
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
        throw "离线包缺少文件：$path"
    }
}
. (Join-Path $scriptDir 'lib/deployment.ps1')
Protect-DeploymentEnvFile -Path $envPath
Ensure-MetricsToken -Path $envPath
Ensure-ServiceTokens -Path $envPath
Ensure-KafkaBindAddress -Path $envPath
New-Item -ItemType Directory -Force -Path (Join-Path $BundleDir 'tls') | Out-Null

if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
    throw "找不到 docker 命令，请先安装 Docker Engine/Desktop。"
}
& docker info *> $null
if ($LASTEXITCODE -ne 0) {
    throw "Docker Engine 不可用，请先启动 Docker。"
}

if (-not $SkipHashCheck) {
    if (-not (Test-Path -LiteralPath $hashPath -PathType Leaf)) { throw "离线包缺少校验文件：$hashPath" }
    $expectedHash = ((Get-Content -LiteralPath $hashPath -Encoding UTF8 | Select-Object -First 1) -split '\s+')[0].ToLowerInvariant()
    $actualHash = (Get-FileHash -LiteralPath $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($expectedHash -ne $actualHash) { throw "SHA256 校验失败：$archivePath" }
    Write-Host "镜像包 SHA256 校验通过。" -ForegroundColor Green
}

$manifestPath = Join-Path $BundleDir "manifest.json"
if (Test-Path -LiteralPath $manifestPath -PathType Leaf) {
    $bundleArch = [string](Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json).arch
    $hostArch = (& docker info --format '{{.Architecture}}' 2>$null | Out-String).Trim()
    $normalize = { param($a) switch -Regex ($a) { '^(x86_64|amd64)$' { 'amd64' } '^(aarch64|arm64)$' { 'arm64' } default { $a } } }
    if ($bundleArch -and $hostArch -and ((& $normalize $bundleArch) -ne (& $normalize $hostArch))) {
        throw "离线包 CPU 架构为 $bundleArch，本机 Docker 为 $hostArch；请在相同架构的机器上重新打包。"
    }
}

$explicitChange = ($Video -ne 'keep') -or ($Capacity -ne 'keep') -or ($Ops -ne 'keep') -or ($ClickHouse -ne 'keep') -or ($Kafka -ne 'keep') -or ($Rustfs -ne 'keep') -or ($Redis -ne 'keep') -or ($Reranker -ne 'keep')

if ($Video -eq 'on') {
    & (Join-Path $scriptDir 'video-module.ps1') prepare -Mode offline -EnvFile $envPath
} elseif ($Video -eq 'off') {
    Set-DeploymentEnvValue -Path $envPath -Key 'IOT_VIDEO_MEDIA_API_URL' -Value ''
    Set-DeploymentEnvValue -Path $envPath -Key 'IOT_VIDEO_MODULE' -Value 'off'
    $vProfiles = @(@("$(Get-DeploymentEnvValue -Path $envPath -Key 'COMPOSE_PROFILES')" -split ',') | ForEach-Object { $_.Trim() } | Where-Object { $_ -and $_ -ne 'video' })
    Set-DeploymentEnvValue -Path $envPath -Key 'COMPOSE_PROFILES' -Value ($vProfiles -join ',')
}

if ($Ops -eq "keep") { $Ops = if ((Get-EnvValue -Path $envPath -Key 'IOT_OPS_MODULE') -eq 'off') { "off" } else { "on" } }
Set-OpsModule -Path $envPath -State $Ops

if ($ClickHouse -eq "keep") { $ClickHouse = if ((Get-EnvValue -Path $envPath -Key 'IOT_CLICKHOUSE_MODULE') -eq 'off') { "off" } else { "on" } }
Set-ClickHouseModule -Path $envPath -State $ClickHouse

if ($Kafka -eq "keep") { $Kafka = if ((Get-EnvValue -Path $envPath -Key 'IOT_KAFKA_MODULE') -eq 'off') { "off" } else { "on" } }
Set-KafkaModule -Path $envPath -State $Kafka

if ($Rustfs -eq "keep") { $Rustfs = if ((Get-EnvValue -Path $envPath -Key 'IOT_RUSTFS_MODULE') -eq 'off') { "off" } else { "on" } }
Set-RustfsModule -Path $envPath -State $Rustfs

if ($Redis -eq "keep") { $Redis = if ((Get-EnvValue -Path $envPath -Key 'IOT_REDIS_MODULE') -eq 'on') { "on" } else { "off" } }
Set-RedisModule -Path $envPath -State $Redis

if ($Reranker -eq "keep") { $Reranker = if ((Get-EnvValue -Path $envPath -Key 'IOT_RERANKER_MODULE') -eq 'on') { "on" } else { "off" } }
Set-RerankerModule -Path $envPath -State $Reranker

if ($Capacity -eq "keep") { $Capacity = if ((Get-EnvValue -Path $envPath -Key 'IOT_CAPACITY_MODULE') -eq 'on') { "on" } else { "off" } }
$capacityAction = if ($Capacity -eq "on") { "prepare" } else { "unprepare" }
& (Join-Path $scriptDir "capacity-module.ps1") $capacityAction -Mode offline -EnvFile $envPath
if ($explicitChange) { Add-DeploymentEnvComments -Path $envPath }

$capacityOn = (Get-EnvValue -Path $envPath -Key 'IOT_CAPACITY_MODULE') -eq 'on'
$composeArguments = @(
    "compose", "--project-name", "iot-platform",
    "--env-file", $envPath,
    "-f", $composePath,
    "-f", $offlineComposePath
)
if (Test-Path -LiteralPath $profilesPath -PathType Leaf) {
    foreach ($profile in @(Get-Content -LiteralPath $profilesPath -Encoding UTF8 | Where-Object { $_.Trim() })) {
        $p = $profile.Trim()
        if ($p -notin @("harness", "gb26875", "video", "ops", "clickhouse", "kafka", "rustfs", "redis", "reranker")) {
            throw "离线包包含未知 profile：$p"
        }
        if ($p -eq 'video') {
            if ((Get-EnvValue -Path $envPath -Key 'IOT_VIDEO_MODULE') -eq 'off') { continue }
            $composeArguments += @("--profile", "video")
        } elseif ($p -eq 'gb26875') {
            $composeArguments += @("--profile", "gb26875")
        }
    }
}
if ($capacityOn) { $composeArguments += @("--profile", "capacity") }
if ($Ops -eq "on") { $composeArguments += @("--profile", "ops") }
if ($ClickHouse -eq "on") { $composeArguments += @("--profile", "clickhouse") }
if ($Kafka -eq "on") { $composeArguments += @("--profile", "kafka") }
if ($Rustfs -eq "on") { $composeArguments += @("--profile", "rustfs") }
if ($Redis -eq "on") { $composeArguments += @("--profile", "redis") }
if ($Reranker -eq "on") { $composeArguments += @("--profile", "reranker") }

Invoke-Checked -Arguments ($composeArguments + @("config", "--quiet"))
Invoke-Checked -Arguments @("load", "-i", $archivePath)
$images = @(& docker @($composeArguments + @("config", "--images")))
if ($LASTEXITCODE -ne 0 -or $images.Count -eq 0) { throw "无法解析离线镜像清单。" }
foreach ($image in @($images | Sort-Object -Unique)) {
    & docker image inspect $image *> $null
    if ($LASTEXITCODE -ne 0) { throw "离线包缺少镜像：$image。请在有网机器重新打包。" }
}

Invoke-Checked -Arguments ($composeArguments + @("up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "900"))
if (-not $capacityOn) {
    & { $ErrorActionPreference = "Continue"; & docker @($composeArguments + @("--profile", "capacity", "rm", "-sf", "capacity")) *> $null }
}
if ($Ops -eq "off") {
    & { $ErrorActionPreference = "Continue"; & docker @($composeArguments + @("--profile", "ops", "rm", "-sf", "ops-init", "prometheus", "loki", "alloy", "grafana", "alertmanager", "node-exporter")) *> $null }
}
if ($ClickHouse -eq "off") {
    & { $ErrorActionPreference = "Continue"; & docker @($composeArguments + @("--profile", "clickhouse", "rm", "-sf", "clickhouse", "clickhouse-tool-admin")) *> $null }
}
if ($Kafka -eq "off") {
    & { $ErrorActionPreference = "Continue"; & docker @($composeArguments + @("--profile", "kafka", "rm", "-sf", "redpanda", "redpanda-init")) *> $null }
}
if ($Rustfs -eq "off") {
    & { $ErrorActionPreference = "Continue"; & docker @($composeArguments + @("--profile", "rustfs", "rm", "-sf", "rustfs")) *> $null }
}
if ($Redis -eq "off") {
    & { $ErrorActionPreference = "Continue"; & docker @($composeArguments + @("--profile", "redis", "rm", "-sf", "redis")) *> $null }
}
if ($Reranker -eq "off") {
    & { $ErrorActionPreference = "Continue"; & docker @($composeArguments + @("--profile", "reranker", "rm", "-sf", "reranker")) *> $null }
}
if ($Video -eq "off") {
    & { $ErrorActionPreference = "Continue"; & docker @($composeArguments + @("--profile", "video", "rm", "-sf", "zlmediakit")) *> $null }
}
Invoke-Checked -Arguments ($composeArguments + @("ps"))

if (-not $SkipHealthCheck) {
    $apiPort = Get-EnvValue -Path $envPath -Key "IOT_API_PORT"
    if ([string]::IsNullOrWhiteSpace($apiPort)) { $apiPort = "8081" }
    $healthUrl = "http://127.0.0.1:$apiPort/health/ready"
    $healthy = $false
    for ($i = 0; $i -lt 60; $i++) {
        try {
            $response = Invoke-WebRequest -UseBasicParsing -Uri $healthUrl -TimeoutSec 3
            if ($response.StatusCode -eq 200) { $healthy = $true; break }
        } catch { }
        Start-Sleep -Seconds 2
    }
    if (-not $healthy) {
        & docker @($composeArguments + @("logs", "--tail=100", "platform-api", "postgres", "emqx"))
        throw "平台健康检查失败：$healthUrl"
    }
    Write-Host "平台健康检查通过：$healthUrl" -ForegroundColor Green
    $checkWebPort = Get-EnvValue -Path $envPath -Key "IOT_WEB_PORT"
    if (-not $checkWebPort) { $checkWebPort = '8080' }
    $checkBackupPort = Get-EnvValue -Path $envPath -Key "IOT_BACKUP_HTTP_PORT"
    if (-not $checkBackupPort) { $checkBackupPort = '8092' }
    foreach ($url in @("http://127.0.0.1:$checkWebPort/", "http://127.0.0.1:$checkWebPort/health/live", "http://127.0.0.1:$checkBackupPort/health/ready")) {
        $ready = $false
        for ($i = 0; $i -lt 60; $i++) {
            try {
                if ((Invoke-WebRequest -UseBasicParsing -Uri $url -TimeoutSec 3).StatusCode -eq 200) { $ready = $true; break }
            } catch { }
            Start-Sleep -Seconds 2
        }
        if (-not $ready) { throw "服务健康检查失败：$url" }
        Write-Host "健康检查通过：$url"
    }
}

$webPort = Get-EnvValue -Path $envPath -Key "IOT_WEB_PORT"
if ([string]::IsNullOrWhiteSpace($webPort)) { $webPort = "8080" }
Write-Host "离线部署完成。Web 地址：http://127.0.0.1:$webPort" -ForegroundColor Green
Write-Host "管理员凭据：$(Join-Path $BundleDir 'OFFLINE-CREDENTIALS.txt')"
if ((Test-Path -LiteralPath $profilesPath -PathType Leaf) -and (@(Get-Content -LiteralPath $profilesPath -Encoding UTF8 | ForEach-Object { $_.Trim() }) -contains 'video') -and (Get-EnvValue -Path $envPath -Key 'IOT_VIDEO_MODULE') -ne 'off') {
    if ([string]::IsNullOrWhiteSpace((Get-EnvValue -Path $envPath -Key 'IOT_VIDEO_RTC_EXTERN_IP'))) {
        Write-Warning '已部署摄像头直播媒体服务，但未设置 IOT_VIDEO_RTC_EXTERN_IP；浏览器将使用 HLS。可运行 scripts\video-module.ps1 enable -Mode offline -EnvFile .env.offline -RtcIp <服务器 IP>'
    }
    Write-Host '摄像头直播默认启用：为摄像头配置 ONVIF / RTSP / GB28181 接入后即可观看；GB28181 设备需能访问 SIP 端口（默认 5060）与 RTP 端口范围（默认 30000-30063）。'
}
