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
function Wait-ClientProcess([int]$Tries = 30) {
    for ($i = 0; $i -lt $Tries; $i++) {
        Start-Sleep -Milliseconds 160
        if (@(Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue).Count -gt 0) { return $true }
    }
    return $false
}
function Start-ClientDetached([string]$ExePath, [string]$InstallDir, [string]$ArgLine) {
    if ([string]::IsNullOrWhiteSpace($ArgLine)) {
        Start-Process -FilePath $ExePath -WorkingDirectory $InstallDir
    } else {
        Start-Process -FilePath $ExePath -ArgumentList $ArgLine -WorkingDirectory $InstallDir
    }
    return (Wait-ClientProcess)
}
function Test-IsAdmin {
    try {
        $id = [Security.Principal.WindowsIdentity]::GetCurrent()
        $principal = New-Object Security.Principal.WindowsPrincipal($id)
        return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    } catch { return $false }
}
function Get-ClientTaskRunLevel {
    try {
        $t = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        if (-not $t) { return "missing" }
        $rl = ""
        try { $rl = [string]$t.Principal.RunLevel } catch {}
        if ($rl -eq "Highest") { return "highest" }
        return "limited"
    } catch { return "missing" }
}
function Ensure-ClientAdminTask([string]$ExePath, [string]$InstallDir) {
    $state = Get-ClientTaskRunLevel
    if ($state -eq "highest") { return $true }
    if (-not (Test-IsAdmin)) { return $false }
    if ($state -eq "limited") {
        $t = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        $t.Principal.RunLevel = "Highest"
        Set-ScheduledTask -TaskName $TaskName -Principal $t.Principal | Out-Null
        Write-Ok "已将计划任务 $TaskName 设置为「最高权限运行」"
    } else {
        $cfgPath = Join-Path $InstallDir "data\client-config.json"
        $logPath = Join-Path $InstallDir "data\client.log"
        $argLine = "-no-open"
        if (Test-Path -LiteralPath $cfgPath) {
            $argLine = "-config `"$cfgPath`""
            if (Test-Path -LiteralPath (Split-Path -Parent $logPath)) { $argLine += " -log-file `"$logPath`"" }
            $argLine += " -no-open"
        }
        $action = New-ScheduledTaskAction -Execute $ExePath -Argument $argLine -WorkingDirectory $InstallDir
        $trigger = New-ScheduledTaskTrigger -AtLogOn
        $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
        $principal = New-ScheduledTaskPrincipal -UserId "$env:USERDOMAIN\$env:USERNAME" -LogonType Interactive -RunLevel Highest
        Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Settings $settings -Principal $principal -Description "AeroTunnel 本地加密隧道客户端（管理员权限）" -Force | Out-Null
        Write-Ok "已创建管理员权限计划任务 $TaskName（登录自启）"
    }
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 800
    Start-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if (Wait-ClientProcess) { Write-Ok "已通过计划任务 $TaskName 以管理员权限启动客户端" }
    return $true
}
function Request-AdminTaskSetup([string]$InstallDir, [string]$ManifestURL, [string]$ProxyPrefix) {
    $scriptUrl = ""
    if (-not [string]::IsNullOrWhiteSpace($env:AEROTUNNEL_SCRIPT_URL)) {
        $scriptUrl = $env:AEROTUNNEL_SCRIPT_URL.Trim()
    } elseif ($ManifestURL -match 'latest\.json$') {
        $scriptUrl = $ManifestURL -replace 'latest\.json$', 'update.ps1'
    }
    if ([string]::IsNullOrWhiteSpace($scriptUrl)) { return $false }
    $q = { param($s) ([string]$s).Replace("'", "''") }
    $inner = @"
`$env:AEROTUNNEL_DIR = '$(& $q $InstallDir)'
`$env:AEROTUNNEL_MANIFEST = '$(& $q $ManifestURL)'
`$env:AEROTUNNEL_PROXY = '$(& $q $ProxyPrefix)'
`$env:AEROTUNNEL_FORCE = '$(& $q $env:AEROTUNNEL_FORCE)'
`$env:AEROTUNNEL_ROLLBACK = '$(& $q $env:AEROTUNNEL_ROLLBACK)'
`$env:AEROTUNNEL_SCRIPT_URL = '$(& $q $scriptUrl)'
irm '$(& $q $scriptUrl)' | iex
"@
    $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($inner))
    Write-Step "检测到客户端未配置管理员权限计划任务，正在请求管理员授权（请在弹窗中点“是”）..."
    try {
        $proc = Start-Process -FilePath "powershell.exe" -Verb RunAs -Wait -PassThru -ArgumentList "-NoProfile -ExecutionPolicy Bypass -EncodedCommand $enc"
        exit $proc.ExitCode
    } catch {
        Write-Warn "未获得管理员授权，将继续以当前权限执行（调参/风扇/功耗墙写入可能因权限不足失败）。"
        return $false
    }
}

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

if ((Get-ClientTaskRunLevel) -ne "highest") {
    if (Test-IsAdmin) {
        [void](Ensure-ClientAdminTask -ExePath $ExePath -InstallDir $InstallDir)
    } else {
        [void](Request-AdminTaskSetup -InstallDir $InstallDir -ManifestURL $ManifestURL -ProxyPrefix $ProxyPrefix)
    }
}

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
function Compare-AeroVersion([string]$a, [string]$b) {
    if ($a -eq $b) { return 0 }
    try {
        $va = [version]$a
        $vb = [version]$b
        return $va.CompareTo($vb)
    } catch {
        return [string]::CompareOrdinal($a, $b)
    }
}
if (-not $ForceUpdate -and -not [string]::IsNullOrWhiteSpace($curVer)) {
    $verCmp = Compare-AeroVersion $latestVer $curVer
    if ($verCmp -eq 0) {
        Write-Ok "当前已是最新版本 v$curVer，无需更新（强制重装可先设置 `$env:AEROTUNNEL_FORCE='1'）"
        exit 0
    }
    if ($verCmp -lt 0) {
        Write-Ok "当前版本 v$curVer 高于清单版本 v$latestVer，已跳过降级（强制重装可先设置 `$env:AEROTUNNEL_FORCE='1'）"
        exit 0
    }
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
    $oldArgs = ""
    $oldProc = Get-CimInstance Win32_Process -Filter "Name = 'aerotunnel-client.exe'" -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($oldProc -and $oldProc.CommandLine) {
        $m = [regex]::Match([string]$oldProc.CommandLine, '(?i)(?:"[^"]*aerotunnel-client\.exe"|\S*aerotunnel-client\.exe)\s*(.*)$')
        if ($m.Success) { $oldArgs = $m.Groups[1].Value.Trim() }
    }
    if ([string]::IsNullOrWhiteSpace($oldArgs) -and $task -and $task.Actions) {
        foreach ($act in $task.Actions) { if ($act.Arguments) { $oldArgs = [string]$act.Arguments; break } }
    }
    if ($task) { Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue }
    Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 800

    $stamp = Get-Date -Format "yyyyMMdd-HHmmss"
    $bakPath = "$ExePath.bak-$stamp"
    Copy-Item -LiteralPath $ExePath -Destination $bakPath -Force
    Copy-Item -LiteralPath $newExe.FullName -Destination $ExePath -Force
    Write-Ok "已替换 $ExeName（旧版备份: $(Split-Path -Leaf $bakPath)，data 目录未改动）"

    $restarted = $false
    $restartMode = ""
    if ($task) {
        Start-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        if (Wait-ClientProcess) { $restarted = $true; $restartMode = "计划任务 $TaskName" }
    }
    if (-not $restarted -and (Test-Path -LiteralPath (Join-Path $InstallDir "run-hidden.vbs"))) {
        try { Start-Process "wscript.exe" -ArgumentList "`"$(Join-Path $InstallDir 'run-hidden.vbs')`"" -ErrorAction Stop } catch {}
        if (Wait-ClientProcess) { $restarted = $true; $restartMode = "run-hidden.vbs" }
    }
    if (-not $restarted) {
        $fallbackArgs = $oldArgs
        if ([string]::IsNullOrWhiteSpace($fallbackArgs)) {
            $cfgPath = Join-Path $InstallDir "data\client-config.json"
            $logPath = Join-Path $InstallDir "data\client.log"
            if (Test-Path -LiteralPath $cfgPath) {
                $fallbackArgs = "-config `"$cfgPath`""
                if (Test-Path -LiteralPath (Split-Path -Parent $logPath)) { $fallbackArgs += " -log-file `"$logPath`"" }
                $fallbackArgs += " -no-open"
            }
        }
        try { $restarted = Start-ClientDetached $ExePath $InstallDir $fallbackArgs } catch {}
        if ($restarted) { $restartMode = "自动重新启动" }
    }
    if ($restarted) {
        Write-Ok "已自动重启客户端（$restartMode）"
    } else {
        Write-Warn "客户端已更新，但自动启动失败，请手动运行 $ExePath"
    }

    & $ExePath -version 2>&1 | Out-Host
} finally {
    Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
