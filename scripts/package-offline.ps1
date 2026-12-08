[CmdletBinding()]
param(
    [string]$OutputDir = "offline-bundles",
    [string]$EnvFile = "",
    [switch]$Minimal,
    [switch]$WithoutVideo,
    [switch]$WithoutOps,
    [switch]$WithoutClickHouse,
    [switch]$WithoutKafka,
    [switch]$WithoutRustfs,
    [switch]$WithRedis,
    [switch]$WithReranker,
    [switch]$LegacyKernel,
    [string]$DeepSeekModel = "deepseek-flash",
    [switch]$SkipDockerRuntime,
    [switch]$SkipBundleArchive,
    [string]$DockerPackagesDir = "",
    [ValidateSet("generic", "openeuler-24.03-lts-sp4")]
    [string]$TargetOS = "generic"
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

if ($TargetOS -ne 'generic' -and ($SkipDockerRuntime -or $DockerPackagesDir)) {
    throw '专用系统包不能与 SkipDockerRuntime 或 DockerPackagesDir 同时使用。'
}

if ($Minimal) {
    $WithoutVideo = $true
    $WithoutOps = $true
    $WithoutClickHouse = $true
    $WithoutKafka = $true
    $WithoutRustfs = $true
    $WithRedis = $false
    $WithReranker = $false
}

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$projectRoot = Split-Path -Parent $scriptDir
. (Join-Path $scriptDir 'lib/deployment.ps1')
. (Join-Path $scriptDir 'lib/docker-runtime.ps1')

function Invoke-Captured {
    param([Parameter(Mandatory)][string[]]$Arguments)
    $output = @(& docker @Arguments 2>$null)
    if ($LASTEXITCODE -ne 0) {
        throw "Docker 命令失败，退出码 $LASTEXITCODE：docker $($Arguments -join ' ')"
    }
    return @($output | ForEach-Object { $_.ToString().Trim() } | Where-Object { $_ })
}

function Write-Utf8NoBom {
    param(
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][AllowEmptyCollection()][AllowEmptyString()][string[]]$Lines
    )
    $encoding = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllLines($Path, $Lines, $encoding)
}

function New-RandomHex {
    param([int]$Bytes = 24)
    $buffer = New-Object byte[] $Bytes
    $random = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    try { $random.GetBytes($buffer) } finally { $random.Dispose() }
    return ([BitConverter]::ToString($buffer).Replace("-", "").ToLowerInvariant())
}

function Get-EnvEntries {
    param([Parameter(Mandatory)][string]$Path)
    $entries = @{}
    foreach ($line in @(Get-Content -LiteralPath $Path -Encoding UTF8)) {
        if ($line -match '^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$') {
            $value = $matches[2].Trim()
            if ($value.Length -ge 2 -and $value.StartsWith('"') -and $value.EndsWith('"')) {
                $value = $value.Substring(1, $value.Length - 2)
            } elseif ($value.Length -ge 2 -and $value.StartsWith("'") -and $value.EndsWith("'")) {
                $value = $value.Substring(1, $value.Length - 2)
            }
            $entries[$matches[1]] = $value
        }
    }
    return $entries
}

function Set-OrAdd-EnvLine {
    param(
        [Parameter(Mandatory)][AllowEmptyCollection()][string[]]$Lines,
        [Parameter(Mandatory)][string]$Key,
        [Parameter(Mandatory)][AllowEmptyString()][string]$Value
    )
    $pattern = '^\s*' + [Regex]::Escape($Key) + '\s*='
    $result = New-Object 'System.Collections.Generic.List[string]'
    $replaced = $false
    foreach ($line in $Lines) {
        if ($line -match $pattern) {
            [void]$result.Add("$Key=$Value")
            $replaced = $true
        } else {
            [void]$result.Add($line)
        }
    }
    if (-not $replaced) { [void]$result.Add("$Key=$Value") }
    return $result.ToArray()
}

function Test-OfflineEnv {
    param([Parameter(Mandatory)][string]$Path)
    $required = @(
        "POSTGRES_PASSWORD", "REDIS_PASSWORD", "CLICKHOUSE_PASSWORD",
        "MINIO_ROOT_PASSWORD", "MINIO_DR_ROOT_PASSWORD", "IOT_JWT_SECRET",
        "IOT_ADMIN_USER", "IOT_ADMIN_PASSWORD", "IOT_ADMIN_TENANTS",
        "IOT_BACKUP_ADMIN_TOKEN",
        "EMQX_DASHBOARD_USER", "EMQX_DASHBOARD_PASSWORD", "IOT_EMQX_API_URL", "IOT_EMQX_API_KEY", "IOT_EMQX_API_SECRET",
        "GRAFANA_ADMIN_USER", "GRAFANA_ADMIN_PASSWORD",
        "IOT_AI_HARNESS_TOKEN"
    )
    foreach ($key in $required) {
        $value = [string](Get-DeploymentEnvFileValue -Path $Path -Key $key)
        if ([string]::IsNullOrWhiteSpace($value)) {
            throw "EnvFile 缺少必填安全配置：$key。请不要直接使用 .env.example 的默认值。"
        }
    }
    $fileLines = @(Get-Content -LiteralPath $Path -Encoding UTF8)
    $unsafe = @($fileLines | Where-Object { $_ -notmatch '^\s*IOT_ADMIN_PASSWORD\s*=' -and $_ -match '^[A-Za-z_][A-Za-z0-9_]*=.*(change-this|local-iot-|public-change-me|change-me)' })
    $unsafe += @($fileLines | Where-Object { $_ -notmatch '^\s*(IOT_ADMIN_PASSWORD|SERVICE_ADMIN_PASSWORD|POSTGRES_PASSWORD|REDIS_PASSWORD|CLICKHOUSE_PASSWORD|MINIO_ROOT_PASSWORD|MINIO_DR_ROOT_PASSWORD|EMQX_DASHBOARD_PASSWORD|GRAFANA_ADMIN_PASSWORD|IOT_MQTT_TOOL_PASSWORD|IOT_KAFKA_SASL_PASSWORD|IOT_KAFKA_ADMIN_PASSWORD|IOT_POSTGRES_DSN|IOT_POSTGRES_READ_DSN|IOT_REDIS_PASSWORD|IOT_CLICKHOUSE_URL|IOT_MINIO_SECRET_KEY|IOT_OPS_GRAFANA_PASSWORD|IOT_BACKUP_RESTORE_TARGET_DSN|IOT_BACKUP_RESTORE_MINIO_SECRET_KEY|IOT_CAPACITY_POSTGRES_DSN|IOT_CAPACITY_CLICKHOUSE_URL)\s*=' -and $_ -match '^[A-Za-z_][A-Za-z0-9_]*=.*admin123' })
    if ($unsafe.Count -gt 0) {
        throw "EnvFile 仍包含示例密码或默认密钥，请先替换后再打包。"
    }
}

function New-OfflineEnv {
    param(
        [Parameter(Mandatory)][string]$Destination,
        [string]$Source
    )

    $generated = [string]::IsNullOrWhiteSpace($Source)
    $credentialLines = New-Object 'System.Collections.Generic.List[string]'

    if (-not $generated) {
        if (-not (Test-Path -LiteralPath $Source -PathType Leaf)) {
            throw "指定的 EnvFile 不存在：$Source"
        }
        $lines = @(Get-Content -LiteralPath $Source -Encoding UTF8)
        $entries = Get-EnvEntries -Path $Source
        $required = @(
            "POSTGRES_PASSWORD", "REDIS_PASSWORD", "CLICKHOUSE_PASSWORD",
            "MINIO_ROOT_PASSWORD", "MINIO_DR_ROOT_PASSWORD", "IOT_JWT_SECRET",
            "IOT_ADMIN_USER", "IOT_ADMIN_PASSWORD", "IOT_ADMIN_TENANTS",
            "IOT_BACKUP_ADMIN_TOKEN",
            "EMQX_DASHBOARD_USER", "EMQX_DASHBOARD_PASSWORD",
            "GRAFANA_ADMIN_USER", "GRAFANA_ADMIN_PASSWORD",
            "IOT_AI_HARNESS_TOKEN"
        )
        foreach ($key in $required) {
            if (-not $entries.ContainsKey($key) -or [string]::IsNullOrWhiteSpace([string]$entries[$key])) {
                throw "EnvFile 缺少必填安全配置：$key。请不要直接使用 .env.example 的默认值。"
            }
        }
        $unsafe = @($lines | Where-Object { $_ -notmatch '^\s*IOT_ADMIN_PASSWORD\s*=' -and $_ -match '^[A-Za-z_][A-Za-z0-9_]*=.*(change-this|local-iot-|public-change-me|change-me)' })
        $unsafe += @($lines | Where-Object { $_ -notmatch '^\s*(IOT_ADMIN_PASSWORD|SERVICE_ADMIN_PASSWORD|POSTGRES_PASSWORD|REDIS_PASSWORD|CLICKHOUSE_PASSWORD|MINIO_ROOT_PASSWORD|MINIO_DR_ROOT_PASSWORD|EMQX_DASHBOARD_PASSWORD|GRAFANA_ADMIN_PASSWORD|IOT_MQTT_TOOL_PASSWORD|IOT_KAFKA_SASL_PASSWORD|IOT_KAFKA_ADMIN_PASSWORD|IOT_POSTGRES_DSN|IOT_POSTGRES_READ_DSN|IOT_REDIS_PASSWORD|IOT_CLICKHOUSE_URL|IOT_MINIO_SECRET_KEY|IOT_OPS_GRAFANA_PASSWORD|IOT_BACKUP_RESTORE_TARGET_DSN|IOT_BACKUP_RESTORE_MINIO_SECRET_KEY|IOT_CAPACITY_POSTGRES_DSN|IOT_CAPACITY_CLICKHOUSE_URL)\s*=' -and $_ -match '^[A-Za-z_][A-Za-z0-9_]*=.*admin123' })
        if ($unsafe.Count -gt 0) {
            throw "EnvFile 仍包含示例密码或默认密钥，请先替换后再打包。"
        }
        [void]$credentialLines.Add("凭据来自外部 EnvFile：$Source")
        [void]$credentialLines.Add("本文件不复制外部 EnvFile 的内容，请单独保管原始凭据。")
    } else {
        $postgresPassword = 'admin123'
        $redisPassword = 'admin123'
        $clickhousePassword = 'admin123'
        $minioPassword = 'admin123'
        $minioDrPassword = 'admin123'
        $jwtSecret = New-RandomHex -Bytes 32
        $adminPassword = 'admin123'
        $harnessToken = New-RandomHex -Bytes 32
        $backupToken = New-RandomHex -Bytes 32
        $emqxPassword = 'admin123'
        $grafanaPassword = 'admin123'

        $lines = @(
            "# 自动生成的离线部署配置，请限制此文件权限。",
            "SERVICE_ADMIN_USER=admin",
            "SERVICE_ADMIN_PASSWORD=admin123",
            "POSTGRES_PASSWORD=$postgresPassword",
            "REDIS_PASSWORD=$redisPassword",
            "CLICKHOUSE_PASSWORD=$clickhousePassword",
            "MINIO_ROOT_USER=admin",
            "MINIO_ROOT_PASSWORD=$minioPassword",
            "MINIO_DR_ROOT_USER=admin",
            "MINIO_DR_ROOT_PASSWORD=$minioDrPassword",
            "IOT_JWT_SECRET=$jwtSecret",
            "IOT_ADMIN_USER=admin",
            "IOT_ADMIN_PASSWORD=$adminPassword",
            "IOT_ADMIN_TENANTS=tenant_001",
            "IOT_MQTT_TOOL_USERNAME=admin",
            "IOT_MQTT_TOOL_PASSWORD=admin123",
            "IOT_KAFKA_SASL_USERNAME=admin",
            "IOT_KAFKA_SASL_PASSWORD=admin123",
            "IOT_KAFKA_SASL_MECHANISM=SCRAM-SHA-256",
            "IOT_KAFKA_ADMIN_URL=http://redpanda:9644",
            "IOT_KAFKA_ADMIN_USERNAME=admin",
            "IOT_KAFKA_ADMIN_PASSWORD=admin123",
            "IOT_KAFKA_ADVERTISED_HOST=127.0.0.1",
            "IOT_KAFKA_PUBLIC_BROKERS=127.0.0.1:19092",
            "IOT_AI_PROVIDER=deepseek",
            "IOT_AI_BASE_URL=https://api.deepseek.com",
            "IOT_AI_MODEL=$DeepSeekModel",
            "IOT_AI_API_KEY=",
            "DEEPSEEK_API_KEY=",
            "IOT_AI_HARNESS_URL=http://deepseek-harness:8091",
            "IOT_AI_HARNESS_TOKEN=$harnessToken",
            "IOT_AI_HARNESS_MCP_URL=http://platform-api:8080/mcp/harness",
            "IOT_AI_HARNESS_PROVIDER=deepseek-official",
            "IOT_AI_HARNESS_MODEL=$DeepSeekModel",
            "IOT_AI_HARNESS_TIMEOUT=90s",
            "IOT_AI_HARNESS_BUSINESS_TIMEOUT=4m",
            "IOT_BACKUP_ADMIN_TOKEN=$backupToken",
            "IOT_RAW_HIGH_FREQUENCY_INTERVAL_SEC=60",
            "IOT_BACKUP_TIME=00:05",
            "IOT_BACKUP_TIMEZONE=Asia/Shanghai",
            "IOT_MQTT_WEBSOCKET_PUBLIC_URL=",
            "IOT_DEVICE_HTTP_PUBLIC_URL=",
            "IOT_DEVICE_MQTT_PUBLIC_URL=",
            "IOT_PROCESS_ROLE=combined",
            "IOT_ACCESS_GATEWAY_URL=",
            "IOT_ACCESS_COORDINATION=false",
            "IOT_ACCESS_NODE_URL=",
            "IOT_WEB_PORT=8080",
            "IOT_API_PORT=8081",
            "IOT_CORS_ALLOWED_ORIGINS=http://localhost:8080,http://127.0.0.1:8080",
            "EMQX_DASHBOARD_USER=admin",
            "EMQX_DASHBOARD_PASSWORD=$emqxPassword",
            "IOT_EMQX_API_URL=http://emqx:18083",
            "IOT_EMQX_API_KEY=$(New-RandomHex -Bytes 32)",
            "IOT_EMQX_API_SECRET=$(New-RandomHex -Bytes 32)",
            "GRAFANA_ADMIN_USER=admin",
            "GRAFANA_ADMIN_PASSWORD=$grafanaPassword"
        )

        [void]$credentialLines.Add("平台管理员：admin")
        [void]$credentialLines.Add("平台管理员密码：$adminPassword")
        [void]$credentialLines.Add("备份服务 Token：$backupToken")
        [void]$credentialLines.Add("EMQX Dashboard：admin / $emqxPassword")
        [void]$credentialLines.Add("Grafana：admin / $grafanaPassword")
        [void]$credentialLines.Add("PostgreSQL 密码：$postgresPassword")
        [void]$credentialLines.Add("Redis 密码：$redisPassword")
        [void]$credentialLines.Add("ClickHouse 密码：$clickhousePassword")
        [void]$credentialLines.Add("RustFS（对象存储）密码：$minioPassword")
    }

    $imageValues = [ordered]@{
        "IOT_PLATFORM_API_IMAGE" = "iot-platform-api:offline"
        "IOT_PLATFORM_WEB_IMAGE" = "iot-platform-web:offline"
        "IOT_BACKUP_IMAGE" = "iot-platform-backup:offline"
        "IOT_DEEPSEEK_HARNESS_IMAGE" = "iot-deepseek-harness:offline"
        "IOT_LOCAL_AI_IMAGE" = "iot-local-ai:offline"
    }
    if ($WithReranker) { $imageValues["IOT_LOCAL_RERANKER_IMAGE"] = "iot-local-reranker:offline" }
    foreach ($item in $imageValues.GetEnumerator()) {
        $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key $item.Key -Value $item.Value)
    }
    if (-not $WithoutVideo) {
        $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_ZLMEDIAKIT_IMAGE' -Value 'iot-zlmediakit:offline')
        foreach ($key in @('IOT_VIDEO_MEDIA_SECRET', 'IOT_VIDEO_HOOK_SECRET')) {
            if (-not ($lines -match ('^\s*' + $key + '\s*=\s*\S'))) { $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key $key -Value (New-DeploymentSecret)) }
        }
        if (-not ($lines -match '^\s*IOT_VIDEO_CREDENTIAL_KEY\s*=\s*\S')) {
            $keyBytes = New-Object byte[] 32
            $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
            try { $rng.GetBytes($keyBytes) } finally { $rng.Dispose() }
            $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_VIDEO_CREDENTIAL_KEY' -Value ([Convert]::ToBase64String($keyBytes)))
        }
        if (-not ($lines -match '^\s*IOT_VIDEO_TRANSCODE_ENABLED\s*=')) { $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_VIDEO_TRANSCODE_ENABLED' -Value 'true') }
        if (-not ($lines -match '^\s*IOT_VIDEO_RTC_EXTERN_IP\s*=')) { $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_VIDEO_RTC_EXTERN_IP' -Value '') }
        if ($lines -match "^\s*IOT_VIDEO_MODULE\s*=\s*['""]?off") {
            $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_VIDEO_MEDIA_API_URL' -Value '')
        } else {
            $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_VIDEO_MEDIA_API_URL' -Value 'http://zlmediakit:80')
            $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_VIDEO_MODULE' -Value 'on')
        }
    } else {
        $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_VIDEO_MEDIA_API_URL' -Value '')
        $lines = @(Set-OrAdd-EnvLine -Lines $lines -Key 'IOT_VIDEO_MODULE' -Value 'off')
    }
    $staged = "$Destination.tmp.$([guid]::NewGuid().ToString('N').Substring(0, 8))"
    try {
        Write-Utf8NoBom -Path $staged -Lines $lines
        Ensure-EmqxAdminEnv -Path $staged -DefaultUrl "http://emqx:18083"
        Ensure-MetricsToken -Path $staged
        Ensure-ServiceTokens -Path $staged
        Ensure-KafkaBindAddress -Path $staged
        Set-DeepSeekDeploymentEnv -Path $staged -Model $DeepSeekModel
        Set-EmbeddingDeploymentEnv -Path $staged
        Set-DeploymentEnvValue -Path $staged -Key 'IOT_POSTGRES_IMAGE' -Value 'iot-platform-postgres:17-pgvector-0.8.1'

        $opsState = if ((-not $WithoutOps) -and (Get-DeploymentEnvFileValue -Path $staged -Key 'IOT_OPS_MODULE') -ne 'off') { 'on' } else { 'off' }
        $clickHouseState = if ((-not $WithoutClickHouse) -and (Get-DeploymentEnvFileValue -Path $staged -Key 'IOT_CLICKHOUSE_MODULE') -ne 'off') { 'on' } else { 'off' }
        $kafkaState = if ((-not $WithoutKafka) -and (Get-DeploymentEnvFileValue -Path $staged -Key 'IOT_KAFKA_MODULE') -ne 'off') { 'on' } else { 'off' }
        $rustfsState = if ((-not $WithoutRustfs) -and (Get-DeploymentEnvFileValue -Path $staged -Key 'IOT_RUSTFS_MODULE') -ne 'off') { 'on' } else { 'off' }
        $redisState = if ($WithRedis) { 'on' } else { 'off' }
        $rerankerState = if ($WithReranker) { 'on' } else { 'off' }

        Set-OpsModule -Path $staged -State $opsState
        Set-ClickHouseModule -Path $staged -State $clickHouseState 3> $null
        Set-KafkaModule -Path $staged -State $kafkaState
        Set-RustfsModule -Path $staged -State $rustfsState
        Set-RedisModule -Path $staged -State $redisState
        Set-RerankerModule -Path $staged -State $rerankerState

        $capacityAction = if ((Get-DeploymentEnvFileValue -Path $staged -Key 'IOT_CAPACITY_MODULE') -eq 'on') { 'prepare' } else { 'unprepare' }
        & (Join-Path $PSScriptRoot 'capacity-module.ps1') $capacityAction -Mode offline -EnvFile $staged | Out-Null
        Add-DeploymentEnvComments -Path $staged
        Test-OfflineEnv -Path $staged
        Move-Item -LiteralPath $staged -Destination $Destination -Force
        Protect-DeploymentEnvFile -Path $Destination
    } finally {
        if (Test-Path -LiteralPath $staged) { Remove-Item -LiteralPath $staged -Force }
    }

    $credentialPath = Join-Path (Split-Path -Parent $Destination) "OFFLINE-CREDENTIALS.txt"
    $credentialFileLines = @(
        "# 离线部署凭据",
        "# 请将本文件视为密码文件，不要提交 Git 或公开传输。",
        ""
    ) + @($credentialLines)
    Write-Utf8NoBom -Path $credentialPath -Lines $credentialFileLines

    return [pscustomobject]@{
        Generated = $generated
        CredentialPath = $credentialPath
    }
}

if ($DeepSeekModel -notmatch '^[A-Za-z0-9][A-Za-z0-9._:/-]*$') { throw 'DeepSeek 模型名称无效。' }
if (-not $SkipBundleArchive -and -not (Get-Command tar -CommandType Application -ErrorAction SilentlyContinue)) {
    throw '生成完整离线包需要 tar；请安装，或使用 -SkipBundleArchive 只输出目录。'
}
Assert-DockerAvailable

$parentPath = if ([System.IO.Path]::IsPathRooted($OutputDir)) { $OutputDir } else { Join-Path $projectRoot $OutputDir }
$parentPath = [System.IO.Path]::GetFullPath($parentPath)
New-Item -ItemType Directory -Force -Path $parentPath | Out-Null
$bundleName = "iot-platform-offline-$(Get-Date -Format 'yyyyMMdd-HHmmss')-$([guid]::NewGuid().ToString('N').Substring(0, 6))"
$bundleRoot = Join-Path $parentPath $bundleName
New-Item -ItemType Directory -Force -Path $bundleRoot | Out-Null

$sourceEnv = $EnvFile
if (-not [string]::IsNullOrWhiteSpace($sourceEnv) -and -not [System.IO.Path]::IsPathRooted($sourceEnv)) {
    $sourceEnv = Join-Path $projectRoot $sourceEnv
}
$envPath = Join-Path $bundleRoot ".env.offline"
$envResult = New-OfflineEnv -Destination $envPath -Source $sourceEnv
$composeBase = @(
    "compose", "--project-name", "iot-platform-offline-build",
    "--env-file", $envPath,
    "-f", (Join-Path $projectRoot "compose.yaml"),
    "-f", (Join-Path $projectRoot "compose.offline.yaml")
)

$profiles = New-Object 'System.Collections.Generic.List[string]'
[void]$profiles.Add("harness")
if (-not $WithoutVideo) { [void]$profiles.Add("video") }
if (-not $WithoutOps) { [void]$profiles.Add("ops") }
if (-not $WithoutClickHouse) { [void]$profiles.Add("clickhouse") }
if (-not $WithoutKafka) { [void]$profiles.Add("kafka") }
if (-not $WithoutRustfs) { [void]$profiles.Add("rustfs") }
if ($WithRedis) { [void]$profiles.Add("redis") }
if ($WithReranker) { [void]$profiles.Add("reranker") }

$profileArguments = New-Object 'System.Collections.Generic.List[string]'
foreach ($profile in $profiles) {
    [void]$profileArguments.Add("--profile")
    [void]$profileArguments.Add($profile)
}

$bundleTarPartial = $null
$bundleHashPartial = $null
$rawArchivePath = Join-Path $bundleRoot ".images.tar.tmp"

try {
    Invoke-DockerChecked -Arguments ($composeBase + $profileArguments.ToArray() + @("config", "--quiet"))
    $pullServices = New-Object 'System.Collections.Generic.List[string]'
    [void]$pullServices.Add("emqx")
    if (-not $WithoutRustfs) { [void]$pullServices.Add("rustfs") }
    if (-not $WithoutKafka) { [void]$pullServices.Add("redpanda") }
    if (-not $WithoutClickHouse) { [void]$pullServices.Add("clickhouse") }
    if ($WithRedis) { [void]$pullServices.Add("redis") }
    if (-not $WithoutOps) {
        foreach ($s in @("prometheus", "grafana", "loki", "alertmanager", "alloy", "node-exporter")) {
            [void]$pullServices.Add($s)
        }
    }

    Invoke-DockerChecked -Arguments ($composeBase + $profileArguments.ToArray() + @("pull") + $pullServices.ToArray())
    Invoke-DockerChecked -Arguments ($composeBase + @("build", "--pull", "platform-api", "platform-web", "backup-service", "postgres", "embedding"))
    if ($WithReranker) { Invoke-DockerChecked -Arguments ($composeBase + @("--profile", "reranker", "build", "--pull", "reranker")) }
    if (-not $WithoutVideo) { Invoke-DockerChecked -Arguments ($composeBase + @("--profile", "video", "build", "--pull", "zlmediakit")) }

    Ensure-HarnessSource -ProjectRoot $projectRoot
    Invoke-DockerChecked -Arguments ($composeBase + @("--profile", "harness", "build", "--pull", "deepseek-harness"))

    Copy-Item -LiteralPath (Join-Path $projectRoot "compose.yaml") -Destination $bundleRoot
    Copy-Item -LiteralPath (Join-Path $projectRoot "compose.offline.yaml") -Destination $bundleRoot
    Copy-Item -LiteralPath (Join-Path $projectRoot "compose.access.yaml") -Destination $bundleRoot
    Copy-Item -LiteralPath (Join-Path $projectRoot "README.md") -Destination $bundleRoot
    Copy-Item -LiteralPath (Join-Path $projectRoot "docs") -Destination $bundleRoot -Recurse
    New-Item -ItemType Directory -Force -Path (Join-Path $bundleRoot "deploy") | Out-Null
    Copy-Item -LiteralPath (Join-Path $projectRoot "deploy/compose-init.yaml") -Destination (Join-Path $bundleRoot "deploy")
    Copy-Item -LiteralPath (Join-Path $projectRoot "deploy/toolaccounts") -Destination (Join-Path $bundleRoot "deploy/toolaccounts") -Recurse
    Copy-Item -LiteralPath (Join-Path $projectRoot "ops") -Destination $bundleRoot -Recurse
    New-Item -ItemType Directory -Force -Path (Join-Path $bundleRoot "scripts/lib") | Out-Null
    Copy-Item -LiteralPath (Join-Path $scriptDir "lib/docker-bootstrap.sh") -Destination (Join-Path $bundleRoot "scripts/lib")
    foreach ($libName in @("deployment.sh", "deployment.ps1", "env-comments.sh", "env-comments.tsv")) {
        Copy-Item -LiteralPath (Join-Path $scriptDir "lib/$libName") -Destination (Join-Path $bundleRoot "scripts/lib")
    }
    if (-not $SkipDockerRuntime) {
        $runtimeArch = (& docker info --format '{{.Architecture}}').Trim()
        if ($LASTEXITCODE -ne 0) { throw '无法获取打包用 Docker 架构。' }
        Save-LinuxDockerRuntime -Directory (Join-Path $bundleRoot 'docker-runtime') -Architecture $runtimeArch -LegacyKernel:$LegacyKernel
        if ($TargetOS -eq 'openeuler-24.03-lts-sp4') {
            Save-OpenEulerPackages -Directory (Join-Path $bundleRoot 'docker-runtime/packages') -Architecture $runtimeArch -Script (Join-Path $scriptDir 'lib/prepare-openeuler-packages.sh')
        }
        if ($DockerPackagesDir) {
            if (-not (Test-Path -LiteralPath $DockerPackagesDir -PathType Container)) { throw 'DockerPackagesDir 不存在。' }
            Copy-Item -LiteralPath $DockerPackagesDir -Destination (Join-Path $bundleRoot 'docker-runtime/packages') -Recurse
            Get-ChildItem -LiteralPath (Join-Path $bundleRoot 'docker-runtime/packages') -File -Recurse |
                Where-Object { $_.Extension -ne '.sha256' -and ($_.Extension -in @('.rpm', '.deb') -or $_.Name -like 'RPM-GPG-KEY-*' -or $_.Directory.Name -eq 'repodata') } | ForEach-Object {
                    [IO.File]::WriteAllText(($_.FullName + '.sha256'), (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant())
                }
        }
    }
    foreach ($runtimeScript in @(
        "video-module.sh", "video-module.ps1",
        "capacity-module.sh", "capacity-module.ps1",
        "deploy-offline.ps1", "deploy-offline.sh",
        "generate-tls-cert.sh", "generate-tls-cert.ps1"
    )) {
        Copy-Item -LiteralPath (Join-Path $scriptDir $runtimeScript) -Destination (Join-Path $bundleRoot "scripts")
    }
    $images = @(Invoke-Captured -Arguments ($composeBase + $profileArguments.ToArray() + @("config", "--images")) | Sort-Object -Unique)
    if ($images.Count -eq 0) { throw "没有解析出可导出的镜像。" }
    foreach ($image in $images) {
        & docker image inspect $image *> $null
        if ($LASTEXITCODE -ne 0) { throw "镜像不存在，无法导出：$image" }
    }

    $archivePath = Join-Path $bundleRoot "images.tar.gz"
    Invoke-DockerChecked -Arguments (@("save", "-o", $rawArchivePath) + $images)
    $inStream = [IO.File]::OpenRead($rawArchivePath)
    try {
        $outStream = [IO.File]::Create($archivePath)
        try {
            $gzipStream = New-Object IO.Compression.GZipStream($outStream, [IO.Compression.CompressionLevel]::Optimal)
            try { $inStream.CopyTo($gzipStream) } finally { $gzipStream.Dispose() }
        } finally { $outStream.Dispose() }
    } finally { $inStream.Dispose() }
    Remove-Item -LiteralPath $rawArchivePath -Force

    $hash = (Get-FileHash -LiteralPath $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    Write-Utf8NoBom -Path (Join-Path $bundleRoot "images.tar.gz.sha256") -Lines @("$hash  images.tar.gz")
    Write-Utf8NoBom -Path (Join-Path $bundleRoot "profiles.txt") -Lines $profiles.ToArray()

    $commit = "unknown"
    if (Get-Command git -ErrorAction SilentlyContinue) {
        $commit = (& git -C $projectRoot rev-parse HEAD 2>$null | Select-Object -First 1)
        if ($LASTEXITCODE -ne 0) { $commit = "unknown" }
    }
    $localAiDesc = if ($WithReranker) { "llama.cpp b11382: bge-m3 (embedding, Q4_K_M), bge-reranker-v2-m3 (rerank, Q8_0)" } else { "llama.cpp b11382: bge-m3 (embedding, Q4_K_M)" }
    $manifest = [ordered]@{
        format = 1
        project = "iot-platform"
        targetOS = $TargetOS
        createdAtUtc = (Get-Date).ToUniversalTime().ToString("o")
        gitCommit = ([string]$commit).Trim()
        profiles = $profiles.ToArray()
        images = $images
        imageArchive = "images.tar.gz"
        imageArchiveSha256 = $hash
        envFile = ".env.offline"
        composeFiles = @("compose.yaml", "compose.offline.yaml")
        aiProvider = "deepseek"
        aiModel = $DeepSeekModel
        aiRequiresInternet = $true
        knowledgeStore = 'postgres-pgvector'
        embeddingRequiresInternet = $false
        localAI = $localAiDesc
        minimal = [bool]$Minimal
        arch = (& docker info --format '{{.Architecture}}').Trim()
        generatedCredentials = [bool]$envResult.Generated
    }
    $manifest | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath (Join-Path $bundleRoot "manifest.json") -Encoding UTF8

    $bundleTar = $null
    if (-not $SkipBundleArchive) {
        $bundleTar = "$bundleRoot.tar"
        $bundleTarPartial = "$bundleTar.partial"
        $bundleHashPartial = "$bundleTar.sha256.partial"
        Write-Host "正在归档完整离线包：$bundleTar"
        & tar -cf $bundleTarPartial -C $parentPath $bundleName
        if ($LASTEXITCODE -ne 0) { throw '完整离线包归档失败，目录输出已保留。' }
        $bundleTarHash = (Get-FileHash -LiteralPath $bundleTarPartial -Algorithm SHA256).Hash.ToLowerInvariant()
        Write-Utf8NoBom -Path $bundleHashPartial -Lines @("$bundleTarHash  $bundleName.tar")
        Move-Item -LiteralPath $bundleTarPartial -Destination $bundleTar
        Move-Item -LiteralPath $bundleHashPartial -Destination "$bundleTar.sha256"
    }

    Write-Host ""
    Write-Host "离线包已生成：$bundleRoot" -ForegroundColor Green
    if ($bundleTar) {
        Write-Host "完整归档：$bundleTar"
        Write-Host "归档校验：$bundleTar.sha256"
        Write-Host "上传归档和校验文件后，先校验 SHA256，再用 tar -xf 解包，进入解出的目录部署。"
    }
    Write-Host "镜像数量：$($images.Count)"
    Write-Host "镜像包大小：$([Math]::Round((Get-Item $archivePath).Length / 1GB, 2)) GB"
    Write-Host "部署方式：Linux/macOS 运行 bash scripts/deploy-offline.sh；Windows 运行 powershell -ExecutionPolicy Bypass -File scripts/deploy-offline.ps1"
    if ($envResult.Generated) {
        Write-Host "自动生成的凭据：$($envResult.CredentialPath)" -ForegroundColor Yellow
    }
} finally {
    foreach ($partial in @($bundleTarPartial, $bundleHashPartial, $rawArchivePath)) {
        if ($partial -and (Test-Path -LiteralPath $partial)) { Remove-Item -LiteralPath $partial -Force }
    }
}
