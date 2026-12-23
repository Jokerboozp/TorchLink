[CmdletBinding()]
param([string]$EnvFile, [string[]]$Profile=@(), [switch]$Minimal, [string]$ProjectName, [int]$HealthTimeout=300)
$ErrorActionPreference='Stop'
$root=Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'lib/deployment.ps1')
if (!$EnvFile) { $EnvFile=Join-Path $root '.env.online' }
Ensure-DeploymentEnv $EnvFile
$compose=@('compose','--env-file',$EnvFile,'-f',(Join-Path $root 'compose.yaml'))
if ($ProjectName) { $compose+=@('--project-name',$ProjectName) }
foreach ($item in $Profile) { $compose+=@('--profile',$item) }
Invoke-DockerChecked ($compose+@('config','--quiet'))
Invoke-DockerChecked ($compose+@('up','-d','--build','--wait','--wait-timeout',"$HealthTimeout"))
