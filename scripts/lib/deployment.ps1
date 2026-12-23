function New-DeploymentSecret {
    $bytes = New-Object byte[] 32
    $generator = [Security.Cryptography.RandomNumberGenerator]::Create()
    try { $generator.GetBytes($bytes) } finally { $generator.Dispose() }
    return [BitConverter]::ToString($bytes).Replace('-', '').ToLowerInvariant()
}

# The environment file holds credentials: on Windows only the current user may
# read or change it, the same restriction cluster-up.ps1 applies to the deploy key
# (chmod 600 on Linux). Other platforms keep the umask the file was created with.
function Protect-DeploymentEnvFile {
    param([Parameter(Mandatory)][string]$Path)
    if ($env:OS -ne 'Windows_NT') {
        & chmod 600 $Path
        if ($LASTEXITCODE) { throw '无法保护配置文件' }
        return
    }
    & icacls ([IO.Path]::GetFullPath($Path)) /inheritance:r /grant:r "$($env:USERNAME):(R,W)" | Out-Null
    if ($LASTEXITCODE -ne 0) { Write-Warning "无法收紧配置文件权限：$Path" }
}

function Ensure-DeploymentEnv([string]$Path) {
    if (Test-Path -LiteralPath $Path -PathType Leaf) { return }
    $lines = foreach ($line in [IO.File]::ReadAllLines((Join-Path $PSScriptRoot '../../.env.example'))) {
        if ($line -match '^(IOT_JWT_SECRET|IOT_ADMIN_PASSWORD|POSTGRES_PASSWORD)=') {
            $Matches[1] + '=' + (New-DeploymentSecret)
        } else { $line }
    }
    $tmp = "$Path.$([guid]::NewGuid().ToString('N'))"
    [IO.File]::WriteAllLines($tmp,[string[]]$lines,[Text.UTF8Encoding]::new($false))
    Protect-DeploymentEnvFile -Path $tmp
    [IO.File]::Move($tmp,$Path)
    Write-Host "已生成配置，请在 $Path 查看并保管登录凭据。"
}
function Invoke-DockerChecked([string[]]$Arguments) {
    & docker @Arguments
    if ($LASTEXITCODE -ne 0) { throw "Docker 执行失败，退出码 $LASTEXITCODE" }
}
