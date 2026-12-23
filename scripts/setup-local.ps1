[CmdletBinding()]
param([string]$EnvFile, [string[]]$Profile=@(), [switch]$Minimal, [string]$ProjectName, [int]$HealthTimeout=300, [switch]$SkipCodeDeps, [switch]$DependenciesOnly, [ValidatePattern('^[a-zA-Z0-9._-]+$')][string]$DependencyHost='127.0.0.1')
$ErrorActionPreference='Stop'
$root=Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'lib/deployment.ps1')
if (!$EnvFile) { $EnvFile=Join-Path $root '.env.local' }
Ensure-DeploymentEnv $EnvFile
if (!(Select-String -LiteralPath $EnvFile -Pattern '^IOT_POSTGRES_DSN=' -Quiet)) {
    [IO.File]::AppendAllText([IO.Path]::GetFullPath($EnvFile),"`nIOT_POSTGRES_DSN=postgres://iot@${DependencyHost}:15432/iot?sslmode=disable`n")
}
if (!$SkipCodeDeps -and !$DependenciesOnly) {
    Push-Location $root
    try {
        go mod download
        if ($LASTEXITCODE) { throw 'Go 依赖下载失败' }
        Set-Location iot_front
        if ($env:OS -eq 'Windows_NT') { npm.cmd ci } else { npm ci }
        if ($LASTEXITCODE) { throw 'npm ci 失败' }
    } finally { Pop-Location }
}
$compose=@('compose','--env-file',$EnvFile,'-f',(Join-Path $root 'compose.local.yaml'))
if ($ProjectName) { $compose+=@('--project-name',$ProjectName) }
foreach ($item in $Profile) { $compose+=@('--profile',$item) }
Invoke-DockerChecked ($compose+@('config','--quiet'))
Invoke-DockerChecked ($compose+@('up','-d','--build','--wait','--wait-timeout',"$HealthTimeout"))
