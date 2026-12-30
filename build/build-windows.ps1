param(
    [string]$Version = "",
    [string]$CoreVersion = ""
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
Push-Location $Root

if (-not $CoreVersion) {
    if ($env:ORBIT_CORE_VERSION) { $CoreVersion = $env:ORBIT_CORE_VERSION }
    elseif ($env:XEHN_CORE_VERSION) { $CoreVersion = $env:XEHN_CORE_VERSION }
    else { $CoreVersion = "v1.19.34" }
}
$CoreCache = if ($env:ORBIT_CORE_CACHE) { $env:ORBIT_CORE_CACHE }
    elseif ($env:XEHN_CORE_CACHE) { $env:XEHN_CORE_CACHE }
    else { Join-Path $env:LOCALAPPDATA "orbit-core" }

try {
    if (-not $Version) {
        try {
            $Version = (git describe --tags --always --dirty 2>$null).Trim()
        } catch {
            $Version = "dev"
        }
        if (-not $Version) { $Version = "dev" }
    }

    # Regenerate Windows resource object if akavel/rsrc is installed.
    $rsrc = Get-Command rsrc -ErrorAction SilentlyContinue
    if ($rsrc) {
        Write-Host "Regenerating rsrc_windows_amd64.syso from app.manifest..."
        $icoArgs = @("-arch", "amd64", "-manifest", "app.manifest", "-o", "rsrc_windows_amd64.syso")
        if (Test-Path "assets\logo.ico") {
            $icoArgs = @("-arch", "amd64", "-manifest", "app.manifest", "-ico", "assets\logo.ico", "-o", "rsrc_windows_amd64.syso")
        }
        & $rsrc.Source @icoArgs
        if ($LASTEXITCODE -ne 0) { throw "rsrc failed with exit code $LASTEXITCODE" }
    } elseif (-not (Test-Path "rsrc_windows_amd64.syso")) {
        throw "rsrc_windows_amd64.syso not found. Install akavel/rsrc: go install github.com/akavel/rsrc@latest"
    }

    $OutDir = Join-Path $Root "dist\windows"
    $Stage = Join-Path $env:TEMP ("orbit-win-stage-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
    New-Item -ItemType Directory -Force -Path $Stage | Out-Null

    try {
        # Bundle the same core the macOS app ships: an exe without core/ forces
        # a runtime GitHub download on the user, which fails on the networks
        # this client exists for. The GUI anchors its home to the exe folder,
        # so core/ beside Orbit.exe is found on first launch.
        Write-Host "Bundling mihomo $CoreVersion and rule data..."
        $CoreDir = Join-Path $Stage "core"
        $CoreZipDir = Join-Path $CoreCache $CoreVersion
        $GeoDir = Join-Path $CoreCache "geo"
        New-Item -ItemType Directory -Force -Path $CoreDir, $CoreZipDir, $GeoDir | Out-Null
        $CoreZipName = "mihomo-windows-amd64-$CoreVersion.zip"
        $ZipCache = Join-Path $CoreZipDir $CoreZipName
        $coreOk = $true
        if ((-not (Test-Path $ZipCache)) -or ((Get-Item $ZipCache).Length -lt 10000000)) {
            if (Test-Path $ZipCache) { Remove-Item $ZipCache -Force }
            $urls = @(
                "https://github.com/MetaCubeX/mihomo/releases/download/$CoreVersion/$CoreZipName",
                "https://ghfast.top/https://github.com/MetaCubeX/mihomo/releases/download/$CoreVersion/$CoreZipName"
            )
            $fetched = $false
            foreach ($url in $urls) {
                try {
                    Invoke-WebRequest -Uri $url -OutFile "$ZipCache.part" -TimeoutSec 300 -UseBasicParsing
                    Move-Item "$ZipCache.part" $ZipCache -Force
                    $fetched = $true
                    break
                } catch { }
            }
            if (-not $fetched) {
                Write-Warning "cannot download $CoreZipName; the zip will fetch its core on first connect"
                $coreOk = $false
            }
        }
        if ($coreOk) {
            $Extract = Join-Path $Stage "core-extract"
            New-Item -ItemType Directory -Force -Path $Extract | Out-Null
            try {
                Expand-Archive -Path $ZipCache -DestinationPath $Extract -Force
                $srcExe = Join-Path $Extract "mihomo-windows-amd64-$CoreVersion.exe"
                if (-not (Test-Path $srcExe)) {
                    $srcExe = (Get-ChildItem $Extract -Filter "*.exe" | Where-Object { $_.Length -gt 1MB } | Select-Object -First 1).FullName
                }
                if ($srcExe -and (Test-Path $srcExe)) {
                    Copy-Item $srcExe (Join-Path $CoreDir "mihomo.exe") -Force
                } else {
                    Write-Warning "$CoreZipName cache carries no usable exe; discarding"
                    Remove-Item $ZipCache -Force
                    $coreOk = $false
                }
            } catch {
                Write-Warning "$CoreZipName cache is not a valid zip archive; discarding"
                Remove-Item $ZipCache -Force
                $coreOk = $false
            }
        }

        foreach ($asset in @("geosite.dat", "geoip.metadb")) {
            $cacheAsset = Join-Path $GeoDir $asset
            if ((-not (Test-Path $cacheAsset)) -or ((Get-Item $cacheAsset).Length -lt 524288)) {
                if (Test-Path $cacheAsset) { Remove-Item $cacheAsset -Force }
                $urls = @(
                    "https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/$asset",
                    "https://fastly.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/$asset",
                    "https://ghfast.top/https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/$asset"
                )
                $fetched = $false
                foreach ($url in $urls) {
                    try {
                        Invoke-WebRequest -Uri $url -OutFile "$cacheAsset.part" -TimeoutSec 300 -UseBasicParsing
                        Move-Item "$cacheAsset.part" $cacheAsset -Force
                        $fetched = $true
                        break
                    } catch { }
                }
                if (-not $fetched) {
                    Write-Warning "cannot download $asset; the engine will fetch it on first connect"
                    continue
                }
            }
            Copy-Item $cacheAsset (Join-Path $CoreDir $asset) -Force
        }

        Write-Host "Building Orbit Windows 11 GUI (version=$Version)..."
        $env:CGO_ENABLED = "0"
        $env:GOOS = "windows"
        $env:GOARCH = "amd64"
        $ldflags = "-s -w -H windowsgui -X main.version=$Version -X main.windowsGUIBuild=1 -X github.com/xhwarp/warp-client/internal/core.BundledCoreVersion=$CoreVersion"
        go build -trimpath -ldflags $ldflags -o (Join-Path $Stage "Orbit.exe") .
        if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
        if ($coreOk) {
            Write-Host ("Bundled core: core/mihomo.exe ({0} bytes)" -f (Get-Item (Join-Path $CoreDir "mihomo.exe")).Length)
        }

        Copy-Item "THIRD_PARTY_NOTICES.md" (Join-Path $Stage "THIRD_PARTY_NOTICES.md") -Force
        if (Test-Path "tools\diagnose\diagnose.bat") {
            Copy-Item "tools\diagnose\diagnose.bat" (Join-Path $Stage "diagnose.bat") -Force
        }

        $ExeOut = Join-Path $OutDir "Orbit.exe"
        $ZipName = "Orbit-$Version-windows-amd64.zip"
        $ZipOut = Join-Path $OutDir $ZipName
        Copy-Item (Join-Path $Stage "Orbit.exe") $ExeOut -Force
        if (Test-Path $ZipOut) { Remove-Item $ZipOut -Force }
        Compress-Archive -Path (Join-Path $Stage "*") -DestinationPath $ZipOut

        $hZip = (Get-FileHash $ZipOut -Algorithm SHA256).Hash.ToLower()
        $hExe = (Get-FileHash $ExeOut -Algorithm SHA256).Hash.ToLower()
        @("$hZip  $ZipName", "$hExe  Orbit.exe") | Set-Content (Join-Path $OutDir "SHA256SUMS.txt") -Encoding ASCII

        Write-Host "Built Windows 11 GUI binary: $ExeOut"
        Write-Host "Packaged Windows 11 zip:     $ZipOut"
    } finally {
        if (Test-Path $Stage) { Remove-Item $Stage -Recurse -Force }
    }
} finally {
    Pop-Location
}
