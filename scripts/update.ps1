# AeroTunnel Windows 客户端一行更新脚本
# 用法（PowerShell 一行命令）：
#   irm <发布页>/update.ps1 | iex
# 可选环境变量：
#   $env:AEROTUNNEL_DIR      指定客户端目录（默认自动探测当前目录/计划任务/运行进程）
#   $env:AEROTUNNEL_MANIFEST 自定义 latest.json 地址
#   $env:AEROTUNNEL_PROXY    镜像代理前缀（如 https://ghfast.top/）
#   $env:AEROTUNNEL_FORCE    设为 1 强制重新下载替换
#   $env:AEROTUNNEL_ROLLBACK 设为 1 回滚至最近一次 .bak-* 备份

$ErrorActionPreference = "Stop"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$DefaultManifestURL = "__DEFAULT_MANIFEST_URL__"
if ($DefaultManifestURL -eq ("__DEFAULT_MANIFEST_" + "URL__")) {
    $DefaultManifestURL = "https://github.com/jet55555/AeroTunnel/releases/latest/download/latest.json"
}
$PublicManifestURL = "https://github.com/jet55555/AeroTunnel/releases/latest/download/latest.json"

$TaskName = "AeroTunnelClient"
$ExeName  = "aerotunnel-client.exe"

function Write-Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Write-Ok($msg)   { Write-Host "[OK] $msg" -ForegroundColor Green }
function Write-Warn($msg) { Write-Host "[WARN] $msg" -ForegroundColor Yellow }

function Resolve-InstallDir {
    if (-not [string]::IsNullOrWhiteSpace($env:AEROTUNNEL_DIR)) {
        return $env:AEROTUNNEL_DIR.Trim()
    }
    $cwdExe = Join-Path (Get-Location).Path $ExeName
    if (Test-Path -LiteralPath $cwdExe) {
        return (Get-Location).Path
    }
    try {
        $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        if ($task -and $task.Actions) {
            foreach ($act in $task.Actions) {
                if ($act.WorkingDirectory -and (Test-Path -LiteralPath (Join-Path $act.WorkingDirectory $ExeName))) {
                    return $act.WorkingDirectory
                }
            }
        }
    } catch {}
    try {
        $proc = Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($proc -and $proc.Path) {
            return Split-Path -Parent $proc.Path
        }
    } catch {}
    return ""
}

$InstallDir = Resolve-InstallDir
if ([string]::IsNullOrWhiteSpace($InstallDir) -or -not (Test-Path -LiteralPath (Join-Path $InstallDir $ExeName))) {
    throw "未自动定位到 $ExeName 所在目录。请先 cd 到客户端目录，或设置 `$env:AEROTUNNEL_DIR='你的客户端目录' 后重试。"
}

$ExePath = Join-Path $InstallDir $ExeName
$ManifestURL = if (-not [string]::IsNullOrWhiteSpace($env:AEROTUNNEL_MANIFEST)) { $env:AEROTUNNEL_MANIFEST.Trim() } else { $DefaultManifestURL }
$ProxyPrefix = if (-not [string]::IsNullOrWhiteSpace($env:AEROTUNNEL_PROXY)) { $env:AEROTUNNEL_PROXY.Trim() } else { "" }
$ForceUpdate = ($env:AEROTUNNEL_FORCE -eq "1" -or $env:AEROTUNNEL_FORCE -eq "true")
$DoRollback  = ($env:AEROTUNNEL_ROLLBACK -eq "1" -or $env:AEROTUNNEL_ROLLBACK -eq "true")

function Apply-Proxy([string]$Url) {
    if ([string]::IsNullOrWhiteSpace($ProxyPrefix)) { return $Url }
    return $ProxyPrefix.TrimEnd('/') + "/" + $Url
}

# 优先走新版客户端内置的 -update / -rollback（零外部依赖）
$helpText = ""
try { $helpText = (& $ExePath -h 2>&1 | Out-String) } catch {}
if ($helpText -match "-update") {
    $cliArgs = @()
    if ($DoRollback) {
        $cliArgs += "-rollback"
    } else {
        $cliArgs += "-update"
        # Pass non-public default channels (e.g. VPS test source) explicitly so
        # older binaries don't silently fall back to their compiled GitHub default.
        $explicitManifest = -not [string]::IsNullOrWhiteSpace($env:AEROTUNNEL_MANIFEST)
        if (-not [string]::IsNullOrWhiteSpace($ManifestURL) -and ($ManifestURL -ne $PublicManifestURL -or $explicitManifest)) {
            $cliArgs += @("-update-url", $ManifestURL)
        }
        if (-not [string]::IsNullOrWhiteSpace($ProxyPrefix)) { $cliArgs += @("-update-proxy", $ProxyPrefix) }
        if ($ForceUpdate) { $cliArgs += "-update-force" }
    }
    Write-Step "调用客户端内置更新引擎: $ExePath $($cliArgs -join ' ')"
    & $ExePath @cliArgs 2>&1 | Out-Host
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    exit 0
}

# 兼容旧版客户端（< v1.0.13）的回滚与在线升级
if ($DoRollback) {
    $bak = Get-ChildItem -LiteralPath $InstallDir -Filter "$ExeName.bak-*" | Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if (-not $bak) { throw "未找到可回滚备份 ($ExeName.bak-*)" }
    Write-Step "停止客户端并回滚至 $($bak.Name)"
    $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if ($task) { Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue }
    Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 800
    $stamp = Get-Date -Format "yyyyMMdd-HHmmss"
    Copy-Item -LiteralPath $ExePath -Destination (Join-Path $InstallDir "$ExeName.before-rollback-$stamp") -Force -ErrorAction SilentlyContinue
    Copy-Item -LiteralPath $bak.FullName -Destination $ExePath -Force
    if ($task) { Start-ScheduledTask -TaskName $TaskName }
    Write-Ok "已回滚完成（data 目录未改动）"
    & $ExePath -version 2>&1 | Out-Host
    exit 0
}

$fetchManifest = Apply-Proxy $ManifestURL
Write-Step "获取更新清单: $fetchManifest"
$manifest = Invoke-RestMethod -Uri $fetchManifest -TimeoutSec 15 -Headers @{ Accept = "application/json" }
$latestVer = ([string]$manifest.version).Trim().TrimStart('v', 'V')
$asset = $manifest.assets."windows-client-amd64"
if ([string]::IsNullOrWhiteSpace($latestVer) -or -not $asset -or [string]::IsNullOrWhiteSpace($asset.url) -or ([string]$asset.sha256).Length -ne 64) {
    throw "更新清单缺少版本、windows-client-amd64 下载地址或合法 SHA-256"
}

$curVerOut = (& $ExePath -version 2>&1 | Out-String).Trim()
$curVer = if ($curVerOut -match '([0-9]+\.[0-9]+\.[0-9]+)') { $Matches[1] } else { "" }
if (-not $ForceUpdate -and $curVer -eq $latestVer) {
    Write-Ok "当前已是最新版本 v$curVer，无需更新（强制重装可先设置 `$env:AEROTUNNEL_FORCE='1'）"
    exit 0
}

$tmpDir = Join-Path $env:TEMP ("aerotunnel-update-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmpDir | Out-Null
try {
    $dlUrl = Apply-Proxy ([string]$asset.url)
    $zipPath = Join-Path $tmpDir "client.zip"
    Write-Step "发现版本 v$latestVer（当前 v$curVer），正在下载 $dlUrl ..."
    Invoke-WebRequest -Uri $dlUrl -OutFile $zipPath -TimeoutSec 300

    $actualHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $zipPath).Hash.ToLowerInvariant()
    $expectHash = ([string]$asset.sha256).ToLowerInvariant()
    if ($actualHash -ne $expectHash) {
        throw "SHA-256 校验失败: 期望 $expectHash，实际 $actualHash（已中止更新）"
    }
    Write-Ok "SHA-256 校验通过: $actualHash"

    $extractDir = Join-Path $tmpDir "extract"
    Expand-Archive -LiteralPath $zipPath -DestinationPath $extractDir -Force
    $newExe = Get-ChildItem -LiteralPath $extractDir -Recurse -File -Filter "aerotunnel-client*.exe" | Select-Object -First 1
    if (-not $newExe) { throw "更新包内未找到 aerotunnel-client.exe" }

    Write-Host "[提示] 升级会短暂断开矿机连接（几秒内自动重连），data\ 目录不会被修改。" -ForegroundColor Yellow
    $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if ($task) { Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue }
    Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 800

    $stamp = Get-Date -Format "yyyyMMdd-HHmmss"
    $bakPath = "$ExePath.bak-$stamp"
    Copy-Item -LiteralPath $ExePath -Destination $bakPath -Force
    Copy-Item -LiteralPath $newExe.FullName -Destination $ExePath -Force
    Write-Ok "已替换 $ExeName（旧版备份: $(Split-Path -Leaf $bakPath)，data 目录未改动）"

    if ($task) {
        Start-ScheduledTask -TaskName $TaskName
        Write-Ok "已重启计划任务 $TaskName"
    } elseif (Test-Path -LiteralPath (Join-Path $InstallDir "run-hidden.vbs")) {
        Start-Process "wscript.exe" -ArgumentList "`"$(Join-Path $InstallDir 'run-hidden.vbs')`""
        Write-Ok "已通过 run-hidden.vbs 重启客户端"
    } else {
        Write-Warn "未检测到计划任务，请手动启动客户端"
    }

    & $ExePath -version 2>&1 | Out-Host
} finally {
    Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
