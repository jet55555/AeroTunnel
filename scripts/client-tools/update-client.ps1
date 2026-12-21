param(
    [string]$InstallDir = $PSScriptRoot,
    [string]$NewExe = "",
    [switch]$Rollback,
    [string]$UpdateUrl = "",
    [switch]$NoRestart
)

$ErrorActionPreference = "Stop"
$TaskName = "AeroTunnelClient"
$ExeName = "aerotunnel-client.exe"

function Write-Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Write-Ok($msg)   { Write-Host "[OK] $msg" -ForegroundColor Green }
function Write-Warn($msg) { Write-Host "[WARN] $msg" -ForegroundColor Yellow }

$Exe = Join-Path $InstallDir $ExeName
$DataDir = Join-Path $InstallDir "data"
$Config = Join-Path $DataDir "client-config.json"
$Log = Join-Path $DataDir "client.log"

if (-not (Test-Path $InstallDir)) { throw "安装目录不存在: $InstallDir" }
if (-not (Test-Path $Config)) { throw "找不到客户端配置: $Config（请把本脚本放到客户端 exe 所在目录运行）" }

if (-not $Rollback -and [string]::IsNullOrWhiteSpace($NewExe)) {
    $helpText = ""
    $prevEap = $ErrorActionPreference
    try {
        $ErrorActionPreference = "Continue"
        $helpText = (& $Exe -h 2>&1 | Out-String)
    } catch {} finally {
        $ErrorActionPreference = $prevEap
    }
    if ($helpText -match "-update") {
        $cliArgs = @("-update")
        $manifest = if (-not [string]::IsNullOrWhiteSpace($UpdateUrl)) { $UpdateUrl.Trim() } else { $env:AEROTUNNEL_MANIFEST }
        if (-not [string]::IsNullOrWhiteSpace($manifest)) { $cliArgs += @("-update-url", $manifest.Trim()) }
        if (-not [string]::IsNullOrWhiteSpace($env:AEROTUNNEL_PROXY)) { $cliArgs += @("-update-proxy", $env:AEROTUNNEL_PROXY.Trim()) }
        if ($env:AEROTUNNEL_FORCE -eq "1" -or $env:AEROTUNNEL_FORCE -eq "true") { $cliArgs += "-update-force" }
        if ($NoRestart) { $cliArgs += "-update-no-restart" }
        Write-Host "[提示] 自动升级会短暂断开当前矿机连接（通常几秒，矿机会自动重连）；data\ 配置不会被修改。" -ForegroundColor Yellow
        Write-Step "自动检查 GitHub 最新版本并升级"
        $proc = Start-Process -FilePath $Exe -ArgumentList $cliArgs -Wait -PassThru -NoNewWindow
        $code = $proc.ExitCode
        if ($code -ne 0) { throw "自动更新失败（退出码 $code）。请检查网络后重试；离线环境可使用 -NewExe 指定本地新版 exe。" }
        $verNow = (& $Exe -version 2>&1 | Out-String).Trim()
        if (-not [string]::IsNullOrWhiteSpace($verNow)) { Write-Ok "自动更新流程完成，当前文件版本: $verNow" }
        exit 0
    }
    Write-Warn "当前客户端不支持内置自动更新（低于 v1.0.13）；将尝试本地离线升级。"
}

if (-not $Rollback) {
    if ([string]::IsNullOrWhiteSpace($NewExe)) {
        $cand = Join-Path $InstallDir "aerotunnel-client-windows-amd64.exe"
        if (Test-Path $cand) {
            $NewExe = $cand
        } else {
            # Accept any packaged build name, e.g. aerotunnel-client-v1.0.2.exe.
            $alt = Get-ChildItem -LiteralPath $InstallDir -Filter "aerotunnel-client*.exe" -File -ErrorAction SilentlyContinue |
                Where-Object { $_.Name -ne $ExeName } |
                Sort-Object LastWriteTime -Descending |
                Select-Object -First 1
            if ($alt) { $NewExe = $alt.FullName }
        }
    }
    if ([string]::IsNullOrWhiteSpace($NewExe) -or -not (Test-Path $NewExe)) {
        throw "找不到新客户端 exe。请把新版本命名为 aerotunnel-client-windows-amd64.exe（或 aerotunnel-client-*.exe）放在同目录，或用 -NewExe 指定路径。"
    }
    $newVer = (& $NewExe -version 2>&1 | Out-String).Trim()
    if ([string]::IsNullOrWhiteSpace($newVer)) { $newVer = "(无法读取版本号)" }
    Write-Step "待安装版本: $newVer"
}

Write-Host "[提示] 升级会短暂断开当前矿机连接（通常几秒，矿机会自动重连）；data\ 配置不会被修改。" -ForegroundColor Yellow
Write-Step "停止现有客户端"
$task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
if ($task) {
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    Write-Ok "已停止计划任务 $TaskName"
} else {
    Write-Warn "未检测到计划任务 $TaskName（可能是手动启动）"
}
Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 800
if (Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue) {
    throw "客户端进程仍在运行，无法替换文件。请手动结束后重试。"
}

if ($Rollback) {
    $bak = Get-ChildItem $InstallDir -Filter "$ExeName.bak-*" | Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if (-not $bak) { throw "没有找到可回滚的备份 ($ExeName.bak-*)" }
    Write-Step "回滚到 $($bak.Name)"
    Copy-Item $Exe (Join-Path $InstallDir ("$ExeName.before-rollback-" + (Get-Date -Format "yyyyMMdd-HHmmss"))) -Force -ErrorAction SilentlyContinue
    Copy-Item $bak.FullName $Exe -Force
    Write-Ok "已回滚"
} else {
    $stamp = Get-Date -Format "yyyyMMdd-HHmmss"
    if (Test-Path $Exe) {
        $bak = "$Exe.bak-$stamp"
        Copy-Item $Exe $bak -Force
        Write-Ok "已备份旧版本: $(Split-Path -Leaf $bak)"
    }
    Copy-Item $NewExe $Exe -Force
    Write-Ok "已替换为: $NewExe"
}

Write-Step "启动客户端"
if (Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue) {
    Start-ScheduledTask -TaskName $TaskName
} else {
    $vbs = Join-Path $InstallDir "run-hidden.vbs"
    if (Test-Path $vbs) {
        Start-Process "wscript.exe" -ArgumentList "`"$vbs`""
    } else {
        Start-Process $Exe -ArgumentList "-config", "`"$Config`"", "-log-file", "`"$Log`"", "-no-open" -WorkingDirectory $InstallDir -WindowStyle Hidden
    }
}

Start-Sleep -Seconds 3
Write-Step "验证"
$proc = Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue
if ($proc) {
    Write-Ok "客户端进程已启动 (PID: $($proc.Id), 路径: $($proc.Path))"
} else {
    Write-Warn "客户端进程未启动，请检查端口 43000 是否被占用"
}
$verNow = (& $Exe -version 2>&1 | Out-String).Trim()
if (-not [string]::IsNullOrWhiteSpace($verNow)) { Write-Host "当前文件版本: $verNow" -ForegroundColor Gray }
if (Test-Path $Log) {
    Write-Host "--- client.log 最后 15 行 ---"
    Get-Content $Log -Tail 15
}
$remotePort = 0
if (Test-Path $Config) {
    try {
        $cfgJson = Get-Content -LiteralPath $Config -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($cfgJson.server_addr -match ':(\d+)$') { $remotePort = [int]$Matches[1] }
    } catch {}
}
if ($remotePort -gt 0) {
    $conns = Get-NetTCPConnection -RemotePort $remotePort -State Established -ErrorAction SilentlyContinue
    if ($conns) {
        Write-Ok "已建立加密隧道连接 $($conns.Count) 条 -> $($conns[0].RemoteAddress):$remotePort"
    } else {
        Write-Warn "暂未看到 $remotePort 端口连接（矿机首次连接后会建立 Mux 连接；本地控制台 http://127.0.0.1:43000/ 可查看状态）"
    }
} else {
    Write-Host "未读取到远端隧道端口，请打开本地控制台 http://127.0.0.1:43000/ 查看连接状态" -ForegroundColor Gray
}
Write-Host ""
Write-Host "如需回滚: powershell -ExecutionPolicy Bypass -File `"$PSCommandPath`" -Rollback" -ForegroundColor Gray
