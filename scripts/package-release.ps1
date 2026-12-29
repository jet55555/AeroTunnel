param(
    [string]$Version = "",
    [string]$Repo = "https://github.com/jet55555/AeroTunnel",
    [string]$GoBin = "",
    [string]$Cache = "",
    [switch]$SkipBuild,
    [string]$AssetBaseUrl = "",
    [string]$HttpAssetBaseUrl = "",
    [string]$FallbackManifestURL = "",
    [string]$PublicMirrors = "",
    [string]$OutputDir = ""
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$Dist = Join-Path $Root "dist"
$ReleaseDir = Join-Path $Root "release"
if (-not [string]::IsNullOrWhiteSpace($OutputDir)) {
    $ReleaseDir = [System.IO.Path]::GetFullPath($OutputDir)
}

# Optional custom/test channel: rewrite manifest asset URLs to an operator-owned
# base, generate HTTP fallback manifest, and bind build-time defaults to it.
# Leaving -AssetBaseUrl empty preserves the original GitHub Release behavior.
$isCustomChannel = -not [string]::IsNullOrWhiteSpace($AssetBaseUrl)
if ($isCustomChannel) {
    $AssetBaseUrl = $AssetBaseUrl.TrimEnd('/')
    if ([string]::IsNullOrWhiteSpace($HttpAssetBaseUrl)) { $HttpAssetBaseUrl = $AssetBaseUrl }
    $HttpAssetBaseUrl = $HttpAssetBaseUrl.TrimEnd('/')
    if ([string]::IsNullOrWhiteSpace($FallbackManifestURL)) { $FallbackManifestURL = "$HttpAssetBaseUrl/latest-http.json" }
    if ([string]::IsNullOrWhiteSpace($PublicMirrors)) { $PublicMirrors = "off" }
}
$releaseManifestUrl = if ($isCustomChannel) { "$AssetBaseUrl/latest.json" } else { "$($Repo.TrimEnd('/'))/releases/latest/download/latest.json" }

# cmd.exe does not strip a UTF-8 BOM: a .bat starting with EF BB BF fails its first line
# ("'﻿@echo' is not recognized"). Write UTF-8 without BOM and keep CRLF as required.
function Write-TextNoBom([string]$Path, [string]$Text) {
    $Text = $Text -replace "`r`n", "`n" -replace "`n", "`r`n"
    $Enc = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($Path, $Text, $Enc)
}

function Write-TextLf([string]$Path, [string]$Text) {
    $Text = $Text -replace "`r`n", "`n"
    $Enc = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($Path, $Text, $Enc)
}

function Write-TextUtf8Bom([string]$Path, [string]$Text) {
    $Text = $Text -replace "`r`n", "`n" -replace "`n", "`r`n"
    $Enc = New-Object System.Text.UTF8Encoding($true)
    [System.IO.File]::WriteAllText($Path, $Text, $Enc)
}

# 1. Build all 8 platform binaries
if (-not $SkipBuild) {
    $buildArgs = @("-ExecutionPolicy", "Bypass", "-File", (Join-Path $PSScriptRoot "build.ps1"))
    if ($GoBin -ne "") { $buildArgs += @("-GoBin", $GoBin) }
    if ($Cache -ne "") { $buildArgs += @("-Cache", $Cache) }
    if ($Version -ne "") { $buildArgs += @("-Version", $Version) }
    $buildArgs += @("-UpdateManifestURL", $releaseManifestUrl)
    if (-not [string]::IsNullOrWhiteSpace($FallbackManifestURL)) { $buildArgs += @("-FallbackManifestURL", $FallbackManifestURL) }
    if (-not [string]::IsNullOrWhiteSpace($PublicMirrors)) { $buildArgs += @("-PublicMirrors", $PublicMirrors) }
    & powershell @buildArgs
    if ($LASTEXITCODE -ne 0) { throw "build.ps1 failed with exit code $LASTEXITCODE" }
}

$CliVer = (& (Join-Path $Dist "aerotunnel-client-windows-amd64.exe") -version 2>&1 | Out-String).Trim()
if ($CliVer -match 'v([0-9]+\.[0-9]+\.[0-9]+)') { $CliVerNum = $Matches[1] } else { throw "无法解析客户端版本号: '$CliVer'" }

if (Test-Path $ReleaseDir) {
    Remove-Item $ReleaseDir -Recurse -Force
}
New-Item -ItemType Directory -Path $ReleaseDir | Out-Null

# 2. Package Windows Client Green Commercial Bundle (.zip)
$WinCliStage = Join-Path $ReleaseDir "AeroTunnel-Client-Windows-x64-v$CliVerNum"
New-Item -ItemType Directory -Path $WinCliStage | Out-Null
Copy-Item (Join-Path $Dist "aerotunnel-client-windows-amd64.exe") (Join-Path $WinCliStage "aerotunnel-client.exe")
Copy-Item (Join-Path $PSScriptRoot "install-client-windows.ps1") (Join-Path $WinCliStage "install-client-windows.ps1")
$gpuAgentExe = Join-Path $Dist "aerotunnel-gpu-agent-windows-amd64.exe"
if (Test-Path $gpuAgentExe) { Copy-Item $gpuAgentExe (Join-Path $WinCliStage "aerotunnel-gpu-agent.exe") }
$gpuAgentInstall = Join-Path $PSScriptRoot "install-gpu-agent-windows.ps1"
if (Test-Path $gpuAgentInstall) { Copy-Item $gpuAgentInstall (Join-Path $WinCliStage "install-gpu-agent-windows.ps1") }

# Client upgrade helpers (stop / replace / rollback). Canonical copies live in
# scripts\client-tools so the repository builds without the private workspace.
$ClientTools = Join-Path $PSScriptRoot "client-tools"
if (-not (Test-Path $ClientTools)) { $ClientTools = $PSScriptRoot }
foreach ($tool in @("update-client.ps1", "update-client.bat", "stop-client.ps1", "stop-client.bat")) {
    $src = Join-Path $ClientTools $tool
    if (Test-Path $src) { Copy-Item $src $WinCliStage }
}
$autoStartScript = Join-Path $Root "internal\client\assets\autostart-client.ps1"
if (Test-Path $autoStartScript) { Copy-Item $autoStartScript (Join-Path $WinCliStage "autostart-client.ps1") }

$guideSrc = Join-Path $PSScriptRoot "client-upgrade-guide.txt"
if (Test-Path $guideSrc) {
    $guideText = (Get-Content -LiteralPath $guideSrc -Raw -Encoding UTF8).Replace("__VERSION__", $CliVerNum)
    Set-Content -LiteralPath (Join-Path $WinCliStage "升级说明.txt") -Value $guideText -Encoding UTF8
}

Write-TextNoBom (Join-Path $WinCliStage "双击启动客户端.bat") @"
@echo off
chcp 65001 >nul
cd /d "%~dp0"
start "" "%~dp0aerotunnel-client.exe" -config "%~dp0data\client-config.json" -log-file "%~dp0data\client.log"
"@

Write-TextNoBom (Join-Path $WinCliStage "安装开机无黑框后台自启.bat") @"
@echo off
chcp 65001 >nul
powershell -ExecutionPolicy Bypass -File "%~dp0install-client-windows.ps1" -InstallDir "%~dp0."
pause
"@

Write-TextNoBom (Join-Path $WinCliStage "卸载开机自启.bat") @"
@echo off
chcp 65001 >nul
powershell -ExecutionPolicy Bypass -File "%~dp0install-client-windows.ps1" -Uninstall
pause
"@

Write-TextNoBom (Join-Path $WinCliStage "更新客户端.bat") @"
@echo off
chcp 65001 >nul
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0update-client.ps1" -InstallDir "%~dp0." %*
pause
"@

Write-TextNoBom (Join-Path $WinCliStage "停止客户端.bat") @"
@echo off
chcp 65001 >nul
powershell -ExecutionPolicy Bypass -File "%~dp0stop-client.ps1" -InstallDir "%~dp0."
pause
"@

@"
AeroTunnel 本地加密客户端（Windows 商用绿色版）
================================================
1. 首次使用：直接双击【aerotunnel-client.exe】或【双击启动客户端.bat】（如需开机自启可在客户端左侧「开机自启」中开启，或运行【安装开机无黑框后台自启.bat】），如遇防火墙弹窗请勾选允许访问。
2. 客户端采用原生无黑框运行并驻留任务栏右下角系统托盘：单击托盘图标可打开控制台 http://127.0.0.1:43000/ ，右键托盘图标可打开控制台、查看运行日志、打开数据目录或优雅退出。
3. 在首页顶部【快速导入服务端接入码】粘贴服务端复制的 AT1.xxx 接入码，点击【一键导入并测速】。
4. 矿机 / HiveOS 飞行表矿池地址填写：本机局域网IP:映射端口（无需在矿机开启 SSL）。
5. 升级客户端：在控制台「检查更新」发现新版后点【立即自动更新】，或双击【更新客户端.bat】，即可自动检查 GitHub 最新 Release、下载并校验 SHA-256、备份旧版本、替换并重启；
   data 目录不会被改动，重启会短暂断开矿机，通常几秒内自动重连。离线环境可把新 exe 改名为 aerotunnel-client-windows-amd64.exe 后执行
   update-client.bat -NewExe .\aerotunnel-client-windows-amd64.exe；如需回滚执行 update-client.ps1 -Rollback。详情见《升级说明.txt》。
6. 反馈问题：请附上【版本信息.txt】与 data\client.log（仅运行日志，不含密钥）。
7. 技术支持与商用授权：联系 QQ 3440413。
"@ | Set-Content -Path (Join-Path $WinCliStage "使用说明.txt") -Encoding UTF8

# Version stamp so a customer can quote it verbatim when reporting an issue.
Write-TextNoBom (Join-Path $WinCliStage "版本信息.txt") @"
$CliVer
客户端版本号: $CliVerNum
包名: AeroTunnel-Client-Windows-x64-v$CliVerNum.zip
打包时间: $(Get-Date -Format 'yyyy-MM-dd HH:mm')
运行环境: Windows 10 / 11 / Server 2016 及以上（x64）
首次运行会自动创建 data 目录（配置、日志），请勿手工删除。
升级说明: 见 升级说明.txt；升级不会改动 data 目录，重启会短暂断开矿机并自动重连。
"@

Compress-Archive -Path "$WinCliStage\*" -DestinationPath (Join-Path $ReleaseDir "AeroTunnel-Client-Windows-x64-v$CliVerNum.zip") -Force
Remove-Item $WinCliStage -Recurse -Force

# 3. Package Linux Server Commercial Bundle (.zip for easy Windows upload to VPS)
$LinSrvStage = Join-Path $ReleaseDir "AeroTunnel-Server-Linux"
New-Item -ItemType Directory -Path $LinSrvStage | Out-Null
Copy-Item (Join-Path $Dist "aerotunnel-server-linux-amd64") $LinSrvStage
Copy-Item (Join-Path $Dist "aerotunnel-server-linux-arm64") $LinSrvStage
Copy-Item (Join-Path $PSScriptRoot "install-server.sh") $LinSrvStage
Copy-Item (Join-Path $Root "README.md") $LinSrvStage
Compress-Archive -Path "$LinSrvStage\*" -DestinationPath (Join-Path $ReleaseDir "AeroTunnel-Server-Linux-v$CliVerNum.zip") -Force
Remove-Item $LinSrvStage -Recurse -Force

# 4. Package Linux / OpenWrt Client Commercial Bundle (.zip)
$LinCliStage = Join-Path $ReleaseDir "AeroTunnel-Client-Linux"
New-Item -ItemType Directory -Path $LinCliStage | Out-Null
Copy-Item (Join-Path $Dist "aerotunnel-client-linux-amd64") $LinCliStage
Copy-Item (Join-Path $Dist "aerotunnel-client-linux-arm64") $LinCliStage
Copy-Item (Join-Path $Dist "aerotunnel-client-linux-armv7") $LinCliStage
Copy-Item (Join-Path $PSScriptRoot "install-client.sh") $LinCliStage
Compress-Archive -Path "$LinCliStage\*" -DestinationPath (Join-Path $ReleaseDir "AeroTunnel-Client-Linux-v$CliVerNum.zip") -Force
Remove-Item $LinCliStage -Recurse -Force

# 5. Checksums and update manifest
$WinZip = "AeroTunnel-Client-Windows-x64-v$CliVerNum.zip"
$LinCliZip = "AeroTunnel-Client-Linux-v$CliVerNum.zip"
$LinSrvZip = "AeroTunnel-Server-Linux-v$CliVerNum.zip"

# Extract release notes and short highlights from CHANGELOG for GitHub Release / latest.json
$releaseNotes = "AeroTunnel v$CliVerNum"
$highlights = @()
$changelogPath = Join-Path $Root "CHANGELOG.md"
if (Test-Path -LiteralPath $changelogPath) {
    $changelogText = Get-Content -LiteralPath $changelogPath -Raw -Encoding UTF8
    $sectionPattern = '(?ms)^## v' + [regex]::Escape($CliVerNum) + '\s*\r?\n(.*?)(?=^## v|\z)'
    $sectionMatch = [regex]::Match($changelogText, $sectionPattern)
    if ($sectionMatch.Success) {
        $sectionBody = $sectionMatch.Groups[1].Value.Trim()
        if ($sectionBody -ne "") {
            $releaseNotes = "# AeroTunnel v$CliVerNum`n`n" + $sectionBody
            foreach ($line in ($sectionBody -split "`r?`n")) {
                if ($line -match '^- (.+)$') {
                    $plain = ($Matches[1] -replace '\*\*', '' -replace '`', '').Trim()
                    if ($plain -ne "") { $highlights += $plain }
                }
            }
        }
    }
}
Write-TextLf (Join-Path $ReleaseDir "RELEASE_NOTES.md") ($releaseNotes + "`n")

$sumLines = @()
foreach ($name in @($WinZip, $LinCliZip, $LinSrvZip)) {
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $ReleaseDir $name)).Hash.ToLowerInvariant()
    $sumLines += "$hash  $name"
}
Write-TextLf (Join-Path $ReleaseDir "SHA256SUMS") ($sumLines -join "`n")

$baseUrl = if ($isCustomChannel) { $AssetBaseUrl } else { "$($Repo.TrimEnd('/'))/releases/download/v$CliVerNum" }
$notesUrl = if ($isCustomChannel) { "$AssetBaseUrl/RELEASE_NOTES.md" } else { "$($Repo.TrimEnd('/'))/releases/tag/v$CliVerNum" }
$publishedAt = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
$assetFiles = [ordered]@{
    "windows-client-amd64" = $WinZip
    "linux-client"         = $LinCliZip
    "server-linux"         = $LinSrvZip
}
function New-UpdateManifest([string]$assetBase) {
    $assets = [ordered]@{}
    foreach ($key in $assetFiles.Keys) {
        $name = $assetFiles[$key]
        $sha = ($sumLines | Where-Object { $_ -like "*  $name" } | ForEach-Object { ($_ -split '\s+')[0] } | Select-Object -First 1)
        $assets[$key] = [ordered]@{
            url    = "$assetBase/$name"
            sha256 = $sha
        }
    }
    return [ordered]@{
        version      = $CliVerNum
        published_at = $publishedAt
        notes_url    = $notesUrl
        highlights   = @($highlights)
        assets       = $assets
    }
}
$manifest = New-UpdateManifest $baseUrl
$manifestJson = $manifest | ConvertTo-Json -Depth 5
Write-TextLf (Join-Path $ReleaseDir "latest.json") $manifestJson
if ($isCustomChannel -or -not [string]::IsNullOrWhiteSpace($HttpAssetBaseUrl)) {
    $httpBase = if (-not [string]::IsNullOrWhiteSpace($HttpAssetBaseUrl)) { $HttpAssetBaseUrl.TrimEnd('/') } else { $baseUrl }
    $httpManifest = New-UpdateManifest $httpBase
    $httpManifestJson = $httpManifest | ConvertTo-Json -Depth 5
    Write-TextLf (Join-Path $ReleaseDir "latest-http.json") $httpManifestJson
}

# 6. Emit ready-to-use one-line update scripts bound to this release repository
$updateShSrc = Join-Path $PSScriptRoot "update.sh"
if (Test-Path -LiteralPath $updateShSrc) {
    $shText = (Get-Content -LiteralPath $updateShSrc -Raw -Encoding UTF8).Replace("__DEFAULT_MANIFEST_URL__", $releaseManifestUrl)
    if ($isCustomChannel -and -not [string]::IsNullOrWhiteSpace($FallbackManifestURL)) {
        $shText = $shText.Replace("__DEFAULT_FALLBACK_MANIFESTS__", $FallbackManifestURL)
    }
    Write-TextLf (Join-Path $ReleaseDir "update.sh") $shText
}
$updatePsSrc = Join-Path $PSScriptRoot "update.ps1"
if (Test-Path -LiteralPath $updatePsSrc) {
    $psText = (Get-Content -LiteralPath $updatePsSrc -Raw -Encoding UTF8).Replace("__DEFAULT_MANIFEST_URL__", $releaseManifestUrl)
    Write-TextUtf8Bom (Join-Path $ReleaseDir "update.ps1") $psText
}

Write-Host "`nCommercial release packages generated in: $ReleaseDir" -ForegroundColor Green
Get-ChildItem $ReleaseDir | Select-Object Name, @{N='Size(MB)';E={[math]::Round($_.Length/1MB,2)}}, LastWriteTime | Format-Table -AutoSize
