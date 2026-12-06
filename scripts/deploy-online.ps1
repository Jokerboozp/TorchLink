<#
.SYNOPSIS
Build and deploy the platform with internet access (Docker + Compose v2 required).
#>
[CmdletBinding()]
param(
    [string]$EnvFile = '.env.online',
    [string]$ProjectName = 'iot-platform-online',
    [int]$HealthTimeoutSeconds = 180,
    [switch]$Minimal,
    [ValidateSet('keep', 'on', 'off')][string]$Video = 'keep',
    [ValidateSet('keep', 'on', 'off')][string]$Capacity = 'keep',
    [ValidateSet('keep', 'on', 'off')][string]$Ops = 'keep',
    [ValidateSet('keep', 'on', 'off')][string]$ClickHouse = 'keep',
    [ValidateSet('keep', 'on', 'off')][string]$Kafka = 'keep',
    [ValidateSet('keep', 'on', 'off')][string]$Rustfs = 'keep',
    [ValidateSet('keep', 'on', 'off')][string]$Redis = 'keep',
    [ValidateSet('keep', 'on', 'off')][string]$Reranker = 'keep'
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$projectRoot = Split-Path -Parent $scriptDir
. (Join-Path $scriptDir 'lib/deployment.ps1')
if ($ProjectName -notmatch '^[a-z0-9][a-z0-9_-]*$') { throw 'ProjectName 必须以小写字母或数字开头，且仅包含小写字母、数字、下划线或短横线。' }
if ($HealthTimeoutSeconds -lt 1) { throw 'HealthTimeoutSeconds 必须大于 0。' }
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
if (-not [IO.Path]::IsPathRooted($EnvFile)) { $EnvFile = Join-Path $projectRoot $EnvFile }
$EnvFile = [IO.Path]::GetFullPath($EnvFile)
Assert-DockerAvailable
Ensure-DeploymentEnv -Path $EnvFile
Ensure-EmqxAdminEnv -Path $EnvFile -DefaultUrl 'http://emqx:18083'
Ensure-MetricsToken -Path $EnvFile
Ensure-ServiceTokens -Path $EnvFile
Ensure-KafkaBindAddress -Path $EnvFile
New-Item -ItemType Directory -Force -Path (Join-Path $projectRoot 'tls') | Out-Null
Set-DeepSeekDeploymentEnv -Path $EnvFile
Set-EmbeddingDeploymentEnv -Path $EnvFile

if ([string]::IsNullOrWhiteSpace((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_AI_HARNESS_URL'))) { Set-DeploymentEnvValue -Path $EnvFile -Key 'IOT_AI_HARNESS_URL' -Value 'http://deepseek-harness:8091' }
if ([string]::IsNullOrWhiteSpace((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_AI_HARNESS_MCP_URL'))) { Set-DeploymentEnvValue -Path $EnvFile -Key 'IOT_AI_HARNESS_MCP_URL' -Value 'http://platform-api:8080/mcp/harness' }

if ($Video -eq 'keep') { $Video = if ((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_VIDEO_MODULE') -eq 'off') { 'off' } else { 'on' } }
if ($Video -eq 'on') {
    & (Join-Path $scriptDir 'video-module.ps1') prepare -Mode online -EnvFile $EnvFile -ProjectName $ProjectName
} else {
    Set-DeploymentEnvValue -Path $EnvFile -Key 'IOT_VIDEO_MEDIA_API_URL' -Value ''
    Set-DeploymentEnvValue -Path $EnvFile -Key 'IOT_VIDEO_MODULE' -Value 'off'
    $profiles = @(@("$(Get-DeploymentEnvValue -Path $EnvFile -Key 'COMPOSE_PROFILES')" -split ',') | ForEach-Object { $_.Trim() } | Where-Object { $_ -and $_ -ne 'video' })
    Set-DeploymentEnvValue -Path $EnvFile -Key 'COMPOSE_PROFILES' -Value ($profiles -join ',')
}

if ($Ops -eq 'keep') { $Ops = if ((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_OPS_MODULE') -eq 'off') { 'off' } else { 'on' } }
Set-OpsModule -Path $EnvFile -State $Ops

if ($ClickHouse -eq 'keep') { $ClickHouse = if ((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_CLICKHOUSE_MODULE') -eq 'off') { 'off' } else { 'on' } }
Set-ClickHouseModule -Path $EnvFile -State $ClickHouse

if ($Kafka -eq 'keep') { $Kafka = if ((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_KAFKA_MODULE') -eq 'off') { 'off' } else { 'on' } }
Set-KafkaModule -Path $EnvFile -State $Kafka

if ($Rustfs -eq 'keep') { $Rustfs = if ((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_RUSTFS_MODULE') -eq 'off') { 'off' } else { 'on' } }
Set-RustfsModule -Path $EnvFile -State $Rustfs

if ($Redis -eq 'keep') { $Redis = if ((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_REDIS_MODULE') -eq 'on') { 'on' } else { 'off' } }
Set-RedisModule -Path $EnvFile -State $Redis

if ($Reranker -eq 'keep') { $Reranker = if ((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_RERANKER_MODULE') -eq 'on') { 'on' } else { 'off' } }
Set-RerankerModule -Path $EnvFile -State $Reranker

if ($Capacity -eq 'keep') { $Capacity = if ((Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_CAPACITY_MODULE') -eq 'on') { 'on' } else { 'off' } }
$capacityAction = if ($Capacity -eq 'on') { 'prepare' } else { 'unprepare' }
& (Join-Path $scriptDir 'capacity-module.ps1') $capacityAction -Mode online -EnvFile $EnvFile -ProjectName $ProjectName

Add-DeploymentEnvComments -Path $EnvFile
$compose = @('compose', '--project-name', $ProjectName, '--env-file', $EnvFile, '-f', (Join-Path $projectRoot 'compose.yaml'))
$buildServices = @('platform-api', 'platform-web', 'backup-service', 'postgres', 'deepseek-harness', 'embedding')
if ($Reranker -eq 'on') { $buildServices += 'reranker' }
Ensure-HarnessSource -ProjectRoot $projectRoot
Invoke-DockerChecked -Arguments ($compose + @('config', '--quiet'))
$allServices = @(& docker @($compose + @('config', '--services')))
if ($LASTEXITCODE -ne 0) { throw '无法读取 Compose 服务列表。' }
if (@($allServices | ForEach-Object { $_.Trim() }) -contains 'zlmediakit') { $buildServices += 'zlmediakit' }
$skipPull = $buildServices + @('protocol-runner', 'ops-init', 'postgres-wal-init', 'postgres-tool-admin', 'capacity')
$pullServices = @($allServices | ForEach-Object { $_.Trim() } | Where-Object { $_ -and $_ -notin $skipPull })
if ($pullServices.Count -gt 0) {
    Write-Host '拉取运行依赖镜像……'
    Invoke-DockerChecked -Arguments ($compose + @('pull') + $pullServices)
}
$rollbackCommands = Save-DeploymentRollback -Tag ("prev-" + (Get-Date -Format 'yyyyMMddHHmmss')) -Compose $compose -Services $buildServices
Write-Host '构建 API、前端、备份服务和知识库向量镜像……'
Invoke-DockerChecked -Arguments ($compose + @('build', '--pull') + $buildServices)
Write-Host '启动服务……'
& docker @($compose + @('up', '-d', '--no-build', '--pull', 'never', '--wait', '--wait-timeout', "$HealthTimeoutSeconds"))
if ($LASTEXITCODE -ne 0) {
    Write-DeploymentRollback -Commands $rollbackCommands -Compose $compose
    throw "Docker 命令失败，退出码 $LASTEXITCODE。"
}
if ($Video -eq 'off') { Invoke-DockerChecked -Arguments ($compose + @('--profile', 'video', 'rm', '-sf', 'zlmediakit')) }
if ($Capacity -eq 'off') { Invoke-DockerChecked -Arguments ($compose + @('--profile', 'capacity', 'rm', '-sf', 'capacity')) }
if ($Ops -eq 'off') { Invoke-DockerChecked -Arguments ($compose + @('--profile', 'ops', 'rm', '-sf', 'ops-init', 'prometheus', 'loki', 'alloy', 'grafana', 'alertmanager', 'node-exporter')) }
if ($ClickHouse -eq 'off') { Invoke-DockerChecked -Arguments ($compose + @('--profile', 'clickhouse', 'rm', '-sf', 'clickhouse', 'clickhouse-tool-admin')) }
if ($Kafka -eq 'off') { Invoke-DockerChecked -Arguments ($compose + @('--profile', 'kafka', 'rm', '-sf', 'redpanda', 'redpanda-init')) }
if ($Rustfs -eq 'off') { Invoke-DockerChecked -Arguments ($compose + @('--profile', 'rustfs', 'rm', '-sf', 'rustfs')) }
if ($Redis -eq 'off') { Invoke-DockerChecked -Arguments ($compose + @('--profile', 'redis', 'rm', '-sf', 'redis')) }
if ($Reranker -eq 'off') { Invoke-DockerChecked -Arguments ($compose + @('--profile', 'reranker', 'rm', '-sf', 'reranker')) }

$apiPort = Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_API_PORT'
$webPort = Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_WEB_PORT'
if (-not $apiPort) { $apiPort = '8081' }
if (-not $webPort) { $webPort = '8080' }
Wait-DeploymentHttp -Url "http://127.0.0.1:$apiPort/health/ready" -TimeoutSeconds $HealthTimeoutSeconds
Wait-DeploymentHttp -Url "http://127.0.0.1:$webPort/" -TimeoutSeconds $HealthTimeoutSeconds
Wait-DeploymentHttp -Url "http://127.0.0.1:$webPort/health/live" -TimeoutSeconds $HealthTimeoutSeconds
$backupPort = Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_BACKUP_HTTP_PORT'
if (-not $backupPort) { $backupPort = '8092' }
Wait-DeploymentHttp -Url "http://127.0.0.1:$backupPort/health/ready" -TimeoutSeconds $HealthTimeoutSeconds
$harnessPort = Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_AI_HARNESS_PORT'
if (-not $harnessPort) { $harnessPort = '8091' }
Wait-DeploymentHttp -Url "http://127.0.0.1:$harnessPort/health" -TimeoutSeconds $HealthTimeoutSeconds
$harnessModel = Get-DeploymentEnvValue -Path $EnvFile -Key 'IOT_AI_HARNESS_MODEL'
Write-Host "Harness 已启动；工作流模型为 $harnessModel。"
Invoke-DockerChecked -Arguments ($compose + @('ps'))
Remove-OldDeploymentRollback -Commands $rollbackCommands
Write-Host "在线部署完成：http://127.0.0.1:$webPort/；登录账号和密码查看 $EnvFile 中 IOT_ADMIN_USER / IOT_ADMIN_PASSWORD。"
if ($Capacity -eq 'on') { Write-Host '容量测试模块已部署：在“运维中心 → 容量测试”选择预设即可运行；关闭用 -Capacity off 或 scripts\capacity-module.ps1 disable。' }
