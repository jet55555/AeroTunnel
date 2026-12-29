param(
    [string]$GoBin = "",
    [string]$Cache = "",
    [string]$Version = "",
    [string]$UpdateManifestURL = "",
    [string]$FallbackManifestURL = "",
    [string]$PublicMirrors = ""
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$Dist = Join-Path $Root "dist"

New-Item -ItemType Directory -Force -Path $Dist | Out-Null

$env:CGO_ENABLED = "0"
if ($Cache -ne "") {
    New-Item -ItemType Directory -Force -Path $Cache | Out-Null
    $env:GOCACHE = Join-Path $Cache "build"
    $env:GOPATH = Join-Path $Cache "gopath"
    $env:GOMODCACHE = Join-Path $Cache "gomod"
}

if (-not ($GoBin -ne "" -and (Test-Path $GoBin))) {
    $cmd = Get-Command go -ErrorAction SilentlyContinue
    if ($cmd) {
        $GoBin = $cmd.Source
    } else {
        throw "找不到 Go 编译器。请安装 Go 1.24+ 并加入 PATH，或通过 -GoBin 指定 go.exe 路径。"
    }
}

$LdFlags = "-s -w"
if ($Version -ne "") { $LdFlags = "$LdFlags -X main.AppVersion=$Version" }
if ($UpdateManifestURL -ne "") {
    $LdFlags = "$LdFlags -X aerotunnel/internal/updater.DefaultManifestURL=$UpdateManifestURL -X aerotunnel/internal/client.DefaultUpdateManifestURL=$UpdateManifestURL"
}
if ($FallbackManifestURL -ne "") {
    $LdFlags = "$LdFlags -X aerotunnel/internal/updater.DefaultFallbackManifestURL=$FallbackManifestURL"
}
if ($PublicMirrors -ne "") {
    $LdFlags = "$LdFlags -X aerotunnel/internal/updater.DefaultPublicMirrors=$PublicMirrors"
}

$Targets = @(
    @{ OS="linux";   Arch="amd64"; Arm="";  Ext=""     },
    @{ OS="linux";   Arch="arm64"; Arm="";  Ext=""     },
    @{ OS="linux";   Arch="arm";   Arm="7"; Ext=""     },
    @{ OS="windows"; Arch="amd64"; Arm="";  Ext=".exe" }
)

Push-Location $Root
try {
    foreach ($t in $Targets) {
        $env:GOOS = $t.OS
        $env:GOARCH = $t.Arch
        if ($t.Arm -ne "") { $env:GOARM = $t.Arm } else { Remove-Item Env:GOARM -ErrorAction SilentlyContinue }

        $suffix = if ($t.Arm -ne "") { "$($t.OS)-armv$($t.Arm)" } else { "$($t.OS)-$($t.Arch)" }

        $srvOut = Join-Path $Dist "aerotunnel-server-$suffix$($t.Ext)"
        Write-Host "Building $srvOut ..."
        & $GoBin build -trimpath -ldflags="$LdFlags" -o $srvOut ./cmd/tunnel-server

        $cliOut = Join-Path $Dist "aerotunnel-client-$suffix$($t.Ext)"
        $cliLdFlags = $LdFlags
        if ($t.OS -eq "windows") {
            $cliLdFlags = "$cliLdFlags -H=windowsgui"
        }
        Write-Host "Building $cliOut ..."
        & $GoBin build -trimpath -ldflags="$cliLdFlags" -o $cliOut ./cmd/tunnel-client

        if ($t.OS -eq "windows") {
            $gpuOut = Join-Path $Dist "aerotunnel-gpu-agent-$suffix$($t.Ext)"
            Write-Host "Building $gpuOut ..."
            & $GoBin build -trimpath -ldflags="$LdFlags" -o $gpuOut ./cmd/tunnel-gpu-agent
        }
    }
    Write-Host "`nAll binaries built in: $Dist"
    Get-ChildItem $Dist | Format-Table Name, @{N="Size(MB)";E={[math]::Round($_.Length/1MB,2)}}, LastWriteTime
} finally {
    Pop-Location
}
