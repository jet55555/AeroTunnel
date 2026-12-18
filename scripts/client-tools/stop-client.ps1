param(
    [string]$InstallDir = $PSScriptRoot,
    [int]$WaitMs = 1500
)

$ErrorActionPreference = "Stop"
$TaskName = "AeroTunnelClient"
$ProcName = "aerotunnel-client"

function Write-Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Write-Ok($msg)   { Write-Host "[OK] $msg" -ForegroundColor Green }
function Write-Warn($msg) { Write-Host "[WARN] $msg" -ForegroundColor Yellow }

$stoppedTask = $false
$stoppedProc = 0

Write-Step "停止计划任务 $TaskName"
$task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
if ($task) {
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    $stoppedTask = $true
    Write-Ok "计划任务已停止（未删除，更新后可直接启动）"
} else {
    Write-Warn "未检测到计划任务 $TaskName（可能是手动/开机自启方式运行）"
}

Write-Step "结束 $ProcName 进程"
$procs = @(Get-Process -Name $ProcName -ErrorAction SilentlyContinue)
foreach ($p in $procs) {
    try {
        $p.Kill()
        $stoppedProc++
    } catch {
        Write-Warn "结束 PID $($p.Id) 失败: $($_.Exception.Message)"
    }
}
if ($stoppedProc -eq 0) {
    Write-Warn "没有正在运行的 $ProcName 进程"
} else {
    Write-Ok "已结束 $stoppedProc 个进程"
}

if ($WaitMs -gt 0) { Start-Sleep -Milliseconds $WaitMs }

$left = @(Get-Process -Name $ProcName -ErrorAction SilentlyContinue)
if ($left.Count -gt 0) {
    $ids = ($left | ForEach-Object { $_.Id }) -join ", "
    Write-Host "[ERROR] 客户端仍在运行 (PID: $ids)，可能需要在任务管理器中以管理员权限结束。" -ForegroundColor Red
    exit 1
}

if (-not $stoppedTask -and $stoppedProc -eq 0) {
    Write-Host "客户端本来就没有在运行。" -ForegroundColor Yellow
}

Write-Host "客户端已停止，现在可以安全替换 aerotunnel-client.exe，然后运行 update-client.bat 或 start-client.bat。" -ForegroundColor Green
$log = Join-Path $InstallDir "data\client.log"
if (Test-Path $log) {
    Write-Host "（日志: $log）" -ForegroundColor Gray
}
exit 0
