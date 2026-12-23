# Exercises orchestration with a real Compose parser and mocked Docker/HTTP.
# No engine, image build, model download or service restart is performed.
[CmdletBinding()]
param([Parameter(Mandatory)][string]$ComposeExe)
$ErrorActionPreference = 'Stop'
$testRoot = Join-Path ([IO.Path]::GetTempPath()) ('iot-deploy-test-' + [guid]::NewGuid().ToString('N'))
[IO.Directory]::CreateDirectory($testRoot) | Out-Null
$global:IotTest_composeParser = (Resolve-Path $ComposeExe).Path
$scripts = Split-Path $PSScriptRoot -Parent
$global:IotTest_calls = [Collections.Generic.List[object]]::new()
$global:IotTest_httpCalls = [Collections.Generic.List[string]]::new()
$global:IotTest_failBuild = $false
$global:IotTest_missingImage = $false
$global:LASTEXITCODE = 0
. (Join-Path $scripts 'lib/deployment.ps1')

function Assert($Condition, [string]$Message) { if (-not $Condition) { throw $Message } }
function global:docker {
    $callArgs = @($args | ForEach-Object { $_ })
    $global:IotTest_calls.Add($callArgs)
    $global:LASTEXITCODE = 0
    if ($callArgs[0] -eq 'compose' -and $callArgs -contains 'config') {
        & $global:IotTest_composeParser @($callArgs | Select-Object -Skip 1)
        $global:LASTEXITCODE = $LASTEXITCODE
    } elseif ($callArgs -contains 'build' -and $global:IotTest_failBuild) {
        $global:LASTEXITCODE=1
    } elseif ($callArgs[0] -eq 'save') {
        [IO.File]::WriteAllText($callArgs[2],'image')
    }
}
try {
    $config=Join-Path $testRoot 'local'
    & (Join-Path $scripts 'setup-local.ps1') -EnvFile $config -SkipCodeDeps
    $original=[IO.File]::ReadAllText($config)
    Assert ($original.Contains(':15432/iot')) '本地数据库配置缺失'
    & (Join-Path $scripts 'deploy-online.ps1') -EnvFile $config -Profile emqx
    Assert ($original -eq [IO.File]::ReadAllText($config)) '配置被覆盖'
    & (Join-Path $scripts 'package-offline.ps1') -OutputDir $testRoot -SkipDockerRuntime -SkipBundleArchive -Profile protocol-runner
    $bundle=(Get-ChildItem $testRoot -Directory).FullName
    $deploy=Join-Path $bundle 'scripts/deploy-offline.ps1'
    & $deploy
    Assert (@($global:IotTest_calls | Where-Object { ($_ -join ' ') -match 'up -d --no-build --pull never --wait' }).Count -gt 0) '离线部署参数错误'
    [IO.File]::AppendAllText((Join-Path $bundle 'images.tar'),'changed')
    $failed=$false
    try { & $deploy } catch { $failed=$_.Exception.Message.Contains('镜像校验失败') }
    Assert $failed '未拒绝损坏镜像'
    $global:IotTest_failBuild=$true
    $failed=$false
    try { & (Join-Path $scripts 'package-offline.ps1') -OutputDir $testRoot -SkipDockerRuntime } catch { $failed=$_.Exception.Message.Contains('Docker 执行失败') }
    Assert $failed '未传播构建失败'
    Write-Host 'PowerShell 部署冒烟通过'
} finally {
    Remove-Item -LiteralPath $testRoot -Recurse -Force
    Remove-Item Function:global:docker
}
