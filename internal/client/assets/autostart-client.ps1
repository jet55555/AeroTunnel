param(
    [ValidateSet('status', 'enable', 'disable')]
    [string]$Action = 'status',
    [string]$InstallDir = $PSScriptRoot,
    [string]$OutputFile = '',
    [string]$TaskName = 'AeroTunnelClient'
)

$ErrorActionPreference = 'Stop'

function Write-Result {
    param($Value)
    $json = $Value | ConvertTo-Json -Compress -Depth 8
    if (-not [string]::IsNullOrWhiteSpace($OutputFile)) {
        $parent = Split-Path -Parent $OutputFile
        if ($parent -and -not (Test-Path -LiteralPath $parent)) {
            New-Item -ItemType Directory -Path $parent -Force | Out-Null
        }
        [IO.File]::WriteAllText($OutputFile, $json, [Text.UTF8Encoding]::new($false))
    } else {
        [Console]::Out.Write($json)
    }
}

function Get-InstallPaths {
    $dir = [IO.Path]::GetFullPath($InstallDir)
    $exe = Join-Path $dir 'aerotunnel-client.exe'
    $altExe = Join-Path $dir 'aerotunnel-client-windows-amd64.exe'
    if (-not (Test-Path -LiteralPath $exe)) {
        if (Test-Path -LiteralPath $altExe) { $exe = $altExe }
    }
    return @{
        Dir     = $dir
        Exe     = $exe
        AltExe  = $altExe
        Config  = (Join-Path (Join-Path $dir 'data') 'client-config.json')
        Log     = (Join-Path (Join-Path $dir 'data') 'client.log')
    }
}

function Get-TaskSnapshot {
    param($Paths)
    $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if (-not $task) {
        return @{ exists = $false; enabled = $false; matches_current = $false; task_exe = ''; arguments = ''; state = '' }
    }
    $action = $null
    try { $action = @($task.Actions)[0] } catch {}
    $exe = ''
    $arguments = ''
    if ($action) {
        if ($action.Execute) { $exe = ([string]$action.Execute).Trim().Trim('"') }
        if ($action.Arguments) { $arguments = [string]$action.Arguments }
    }
    $matches = $false
    if ($exe -ne '') {
        try {
            $normalized = [IO.Path]::GetFullPath($exe)
            $candidates = @([IO.Path]::GetFullPath($Paths.Exe), [IO.Path]::GetFullPath($Paths.AltExe))
            $matches = $candidates -contains $normalized
        } catch {
            $matches = $false
        }
    }
    $state = ''
    try { $state = [string]$task.State } catch {}
    return @{
        exists = $true
        enabled = ($matches -and ($state -ne 'Disabled'))
        matches_current = $matches
        task_exe = $exe
        arguments = $arguments
        state = $state
    }
}

function Get-Status {
    $paths = Get-InstallPaths
    $task = Get-TaskSnapshot -Paths $paths
    return [ordered]@{
        ok = $true
        supported = $true
        enabled = [bool]$task.enabled
        task_exists = [bool]$task.exists
        matches_current = [bool]$task.matches_current
        task_name = $TaskName
        task_exe = [string]$task.task_exe
        task_state = [string]$task.state
        current_exe = [string]$paths.Exe
        current_dir = [string]$paths.Dir
    }
}

if ($Action -eq 'status') {
    Write-Result (Get-Status)
    exit 0
}

$paths = Get-InstallPaths
if ($Action -eq 'enable') {
    if (-not (Test-Path -LiteralPath $paths.Exe)) {
        Write-Result ([ordered]@{ ok = $false; supported = $true; error = "未找到客户端程序: $($paths.Exe)" })
        exit 1
    }
    if (-not (Test-Path -LiteralPath $paths.Config)) {
        Write-Result ([ordered]@{ ok = $false; supported = $true; error = "找不到客户端配置: $($paths.Config)" })
        exit 1
    }
}

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
$isAdmin = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)

if (-not $isAdmin) {
    $scriptPath = $PSCommandPath
    if ([string]::IsNullOrWhiteSpace($scriptPath)) { $scriptPath = $MyInvocation.MyCommand.Path }
    $ownOut = $false
    $outPath = $OutputFile
    if ([string]::IsNullOrWhiteSpace($outPath)) {
        $outPath = Join-Path $env:TEMP ("aerotunnel-autostart-" + [Guid]::NewGuid().ToString('N') + ".json")
        $ownOut = $true
    }
    $quote = { param($s) $s.Replace("'", "''") }
    $call = "& '$(& $quote $scriptPath)' -Action '$Action' -InstallDir '$(& $quote $paths.Dir)' -OutputFile '$(& $quote $outPath)' -TaskName '$(& $quote $TaskName)'"
    try {
        $proc = Start-Process -FilePath 'powershell.exe' -Verb RunAs -Wait -PassThru -WindowStyle Hidden -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-Command', $call)
    } catch {
        $err = [ordered]@{ ok = $false; supported = $true; error = '需要管理员授权才能修改开机自启；你取消了 UAC 授权或未获得权限。' }
        if ($ownOut) { Write-Result $err } else { Write-Result $err }
        exit 1
    }
    if ($ownOut -and (Test-Path -LiteralPath $outPath)) {
        $text = [IO.File]::ReadAllText($outPath, [Text.Encoding]::UTF8)
        Remove-Item -LiteralPath $outPath -Force -ErrorAction SilentlyContinue
        if (-not [string]::IsNullOrWhiteSpace($text)) { [Console]::Out.Write($text) }
    }
    exit $proc.ExitCode
}

try {
    if ($Action -eq 'enable') {
        $taskAction = New-ScheduledTaskAction -Execute $paths.Exe -Argument "-config `"$($paths.Config)`" -log-file `"$($paths.Log)`" -no-open" -WorkingDirectory $paths.Dir
        $trigger = New-ScheduledTaskTrigger -AtLogOn
        $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
        Register-ScheduledTask -TaskName $TaskName -Action $taskAction -Trigger $trigger -Settings $settings -Description 'AeroTunnel 本地加密隧道客户端（静默后台自启）' -Force | Out-Null
        $status = Get-Status
        $status['message'] = '已开启开机自启（登录 Windows 后自动在后台启动当前客户端）'
        Write-Result $status
        exit 0
    }

    $existing = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if ($existing) {
        Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false | Out-Null
    }
    $status = Get-Status
    $status['message'] = '已关闭开机自启'
    Write-Result $status
    exit 0
} catch {
    Write-Result ([ordered]@{ ok = $false; supported = $true; error = ("开机自启操作失败: " + $_.Exception.Message) })
    exit 1
}
