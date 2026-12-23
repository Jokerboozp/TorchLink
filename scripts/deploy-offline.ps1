[CmdletBinding()]
param([string]$EnvFile, [string[]]$Profile=@(), [switch]$Minimal, [string]$ProjectName, [int]$HealthTimeout=300)
$ErrorActionPreference='Stop'
$root=Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'lib/deployment.ps1')
if (!$EnvFile) { $EnvFile=Join-Path $root '.env.offline' }
if (!(Test-Path -LiteralPath $EnvFile)) { & (Join-Path $PSScriptRoot 'init-offline-env.ps1') -BundleDir $root }
$images=Join-Path $root 'images.tar'
if ((Get-FileHash -Algorithm SHA256 -LiteralPath $images).Hash -ne ([IO.File]::ReadAllText((Join-Path $root 'images.sha256'))).Trim()) { throw '镜像校验失败' }
$compose=@('compose','--env-file',$EnvFile,'-f',(Join-Path $root 'compose.yaml'))
$compose+=@('-f',(Join-Path $root 'compose.offline.yaml'))
if ($ProjectName) { $compose+=@('--project-name',$ProjectName) }
foreach ($item in $Profile) { $compose+=@('--profile',$item) }
Invoke-DockerChecked ($compose+@('config','--quiet'))
Invoke-DockerChecked @('load','-i',$images)
Invoke-DockerChecked ($compose+@('up','-d','--no-build','--pull','never','--wait','--wait-timeout',"$HealthTimeout"))
