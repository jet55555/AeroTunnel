param(
    [switch]$Uninstall,
    [string]$InstallDir = ""
)

$ErrorActionPreference = "Stop"
$TaskName = "AeroTunnelClient"

function Test-IsAdministrator {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($id)
    return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

# 注册/卸载计划任务需要管理员权限；普通权限直接调用会报“拒绝访问”。
# 未提权时自动请求 UAC 授权，并把提权进程的输出带回当前窗口显示。
if (-not (Test-IsAdministrator)) {
    $scriptPath = $PSCommandPath
    if ([string]::IsNullOrWhiteSpace($scriptPath)) { $scriptPath = $MyInvocation.MyCommand.Path }
    $resolvedDir = if ([string]::IsNullOrWhiteSpace($InstallDir)) { $PSScriptRoot } else { $InstallDir }
    $logPath = Join-Path $env:TEMP ("aerotunnel-install-" + [guid]::NewGuid().ToString("N") + ".log")
    $quote = { param($s) $s.Replace("'", "''") }
    if ($Uninstall) {
        $call = "& '$(& $quote $scriptPath)' -Uninstall"
    } else {
        $call = "& '$(& $quote $scriptPath)' -InstallDir '$(& $quote $resolvedDir)'"
    }
    $cmd = "$call *> '$(& $quote $logPath)'"
    Write-Host "==> 注册/更新开机自启任务需要管理员权限，正在请求授权（请在弹窗中点“是”）..." -ForegroundColor Yellow
    try {
        $proc = Start-Process -FilePath "powershell.exe" -Verb RunAs -Wait -PassThru `
            -ArgumentList "-NoProfile -ExecutionPolicy Bypass -Command `"$cmd`""
    } catch {
        Write-Host "[ERROR] 未获得管理员权限，无法注册开机自启任务。" -ForegroundColor Red
        Write-Host "        请右键【安装开机无黑框后台自启.bat】选择“以管理员身份运行”后重试。" -ForegroundColor Yellow
        exit 1
    }
    if (Test-Path -LiteralPath $logPath) {
        Get-Content -LiteralPath $logPath | ForEach-Object { Write-Host $_ }
        Remove-Item -LiteralPath $logPath -Force -ErrorAction SilentlyContinue
    }
    exit $proc.ExitCode
}

if ($Uninstall) {
    $existing = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if ($existing) {
        Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
        Write-Host "[OK] 已停止并卸载开机后台自启任务: $TaskName" -ForegroundColor Green
    } else {
        Write-Host "[INFO] 未检测到已注册的自启任务: $TaskName" -ForegroundColor Yellow
    }
    Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
    exit 0
}

if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    $InstallDir = Split-Path -Parent $MyInvocation.MyCommand.Path
}
$ExePath = Join-Path $InstallDir "aerotunnel-client.exe"
if (-not (Test-Path $ExePath)) {
    $ExePath = Join-Path $InstallDir "aerotunnel-client-windows-amd64.exe"
}
if (-not (Test-Path $ExePath)) {
    Write-Host "[ERROR] 未在 $InstallDir 找到 aerotunnel-client.exe" -ForegroundColor Red
    exit 1
}

$ConfigPath = Join-Path $InstallDir "data\client-config.json"
$LogPath = Join-Path $InstallDir "data\client.log"

# 同步生成兼容旧脚本的 VBS 包装器（传 -no-open 避免开机自动弹出浏览器）
$VbsPath = Join-Path $InstallDir "run-hidden.vbs"
$vbsContent = @"
Set WshShell = CreateObject("WScript.Shell")
WshShell.CurrentDirectory = "$InstallDir"
WshShell.Run """$ExePath"" -config ""$ConfigPath"" -log-file ""$LogPath"" -no-open", 0, False
"@
Set-Content -Path $VbsPath -Value $vbsContent -Encoding ASCII

# 停止旧进程与旧任务
Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
$existing = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
if ($existing) {
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
}

$Action = New-ScheduledTaskAction -Execute $ExePath -Argument "-config `"$ConfigPath`" -log-file `"$LogPath`" -no-open" -WorkingDirectory $InstallDir
$Trigger = New-ScheduledTaskTrigger -AtLogOn
$Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
$Principal = New-ScheduledTaskPrincipal -UserId "$env:USERDOMAIN\$env:USERNAME" -LogonType Interactive -RunLevel Highest

Register-ScheduledTask -TaskName $TaskName -Action $Action -Trigger $Trigger -Settings $Settings -Principal $Principal -Description "AeroTunnel 本地加密隧道客户端（静默后台自启，管理员权限）" | Out-Null
Start-ScheduledTask -TaskName $TaskName

$proc = $null
for ($i = 0; $i -lt 20; $i++) {
    Start-Sleep -Milliseconds 500
    $proc = Get-Process -Name "aerotunnel-client" -ErrorAction SilentlyContinue
    if ($proc) { break }
}
if ($proc) {
    Write-Host "[OK] AeroTunnel 客户端已注册开机无黑框自启并启动运行！(PID: $($proc.Id))" -ForegroundColor Green
    Write-Host "     本地控制台: http://127.0.0.1:43000/" -ForegroundColor Cyan
} else {
    Write-Host "[WARN] 任务已注册，请检查端口 43000 是否已被占用。" -ForegroundColor Yellow
}
