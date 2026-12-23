[CmdletBinding()]
param([string]$EnvFile, [string[]]$Profile=@(), [switch]$Minimal, [string]$ProjectName, [int]$HealthTimeout=300, [string]$OutputDir='offline-bundles', [switch]$SkipDockerRuntime, [switch]$SkipBundleArchive, [switch]$WithReranker, [ValidateSet('generic')][string]$TargetOS='generic')
$ErrorActionPreference='Stop'
$root=Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'lib/deployment.ps1')
$bundle=Join-Path ([IO.Path]::GetFullPath($OutputDir)) ("iot-platform-offline-"+[guid]::NewGuid().ToString('N'))
[IO.Directory]::CreateDirectory((Join-Path $bundle "scripts/lib")) | Out-Null
$generated = !$EnvFile
if ($EnvFile) { Copy-Item -LiteralPath $EnvFile -Destination (Join-Path $bundle '.env.offline') }
$EnvFile=Join-Path $bundle '.env.offline'
Ensure-DeploymentEnv $EnvFile
if ($WithReranker) { $Profile+= 'reranker' }
if ($Profile) { [IO.File]::AppendAllText($EnvFile,"`nCOMPOSE_PROFILES="+($Profile -join ',')+"`n") }
$compose=@('compose','--env-file',$EnvFile,'-f',(Join-Path $root 'compose.yaml'))
if ($ProjectName) { $compose+=@('--project-name',$ProjectName) }
foreach ($item in $Profile) { $compose+=@('--profile',$item) }
Invoke-DockerChecked ($compose+@('config','--quiet'))
Invoke-DockerChecked ($compose+@('build'))
$images=@(Invoke-DockerChecked ($compose+@('config','--images')) | Sort-Object -Unique)
foreach ($image in $images) {
    & docker image inspect $image 2>$null | Out-Null
    if ($LASTEXITCODE) { Invoke-DockerChecked @('pull',$image) }
}
$tar=Join-Path $bundle 'images.tar'
Invoke-DockerChecked (@('save','-o',$tar)+$images)
[IO.File]::WriteAllText((Join-Path $bundle 'images.sha256'),(Get-FileHash $tar -Algorithm SHA256).Hash.ToLowerInvariant())
[IO.File]::WriteAllText((Join-Path $bundle 'manifest.json'),(@{generatedCredentials=$generated} | ConvertTo-Json))
foreach ($file in 'compose.yaml','compose.offline.yaml','scripts/deploy-offline.sh','scripts/deploy-offline.ps1','scripts/init-offline-env.sh','scripts/init-offline-env.ps1','scripts/lib/deployment.sh','scripts/lib/deployment.ps1','scripts/lib/docker-bootstrap.sh') {
    Copy-Item (Join-Path $root $file) (Join-Path $bundle $file)
}
if (!$SkipDockerRuntime) {
    . (Join-Path $PSScriptRoot 'lib/docker-runtime.ps1')
    Save-LinuxDockerRuntime -Directory (Join-Path $bundle 'docker-runtime') -Architecture (Invoke-DockerChecked @('info','--format','{{.Architecture}}'))
}
if (!$SkipBundleArchive) {
    & tar -czf "$bundle.tar.gz" -C $OutputDir (Split-Path $bundle -Leaf)
    if ($LASTEXITCODE) { throw '离线包压缩失败' }
}
Write-Host "离线包已生成 $bundle"
