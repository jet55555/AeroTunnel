<#
.SYNOPSIS
  安装 / 卸载 AeroTunnel Windows GPU Agent 开机计划任务（仅脚本，不修改本机 GPU 或矿工配置）。

.DESCRIPTION
  - GPU Agent 以控制台程序方式后台运行（首版不封装 Windows SCM 服务）。
  - 必须在运行前自行准备 gpu-agent.json（含共享 token、矿工实例工作目录等），脚本不会自动生成或打印密钥。
  - 不读写 gpu-agent.json 内容，不操作真实矿工/GPU 设置。
#>
param(
    [string]$InstallDir = (Split-Path -Parent $MyInvocation.MyCommand.Path),
    [string]$ConfigPath = "",
    [string]$TaskName = "AeroTunnelGpuAgent",
    [switch]$Uninstall,
    [switch]$Start
)

$ErrorActionPreference = "Stop"

if ($Uninstall) {
    $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if ($task) {
        Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
        Write-Host "已移除计划任务 $TaskName（未删除程序与配置目录）"
    } else {
        Write-Host "计划任务 $TaskName 不存在"
    }
    exit 0
}

$exePath = Join-Path $InstallDir "aerotunnel-gpu-agent.exe"
if (-not (Test-Path -LiteralPath $exePath)) {
    throw "未找到 $exePath，请先运行 scripts\build.ps1 并复制 aerotunnel-gpu-agent-windows-amd64.exe 为 aerotunnel-gpu-agent.exe"
}
if ([string]::IsNullOrWhiteSpace($ConfigPath)) {
    $ConfigPath = Join-Path $InstallDir "gpu-agent.json"
}
if (-not (Test-Path -LiteralPath $ConfigPath)) {
    throw "未找到配置文件 $ConfigPath。请先按 docs\GPU-CONTROL.md 准备 gpu-agent.json（含至少 32 位共享 token 与矿工实例配置），脚本不会自动生成密钥。"
}

$action = New-ScheduledTaskAction -Execute $exePath -Argument ("-config `"" + $ConfigPath + "`"") -WorkingDirectory $InstallDir
$trigger = New-ScheduledTaskTrigger -AtStartup
$principal = New-ScheduledTaskPrincipal -UserId "SYSTEM" -LogonType ServiceAccount -RunLevel Highest
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero)

Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Description "AeroTunnel Windows GPU Agent（局域网 GPU 主机代理）" -Force | Out-Null
Write-Host "已注册计划任务 $TaskName"
Write-Host "配置文件: $ConfigPath（请确认监听地址、allowed_cidrs、token 与矿工实例已按需配置）"

if ($Start) {
    Start-ScheduledTask -TaskName $TaskName
    Write-Host "已启动计划任务 $TaskName"
}
