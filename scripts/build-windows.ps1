#Requires -Version 7.0
# Native Windows x64 portable build. The caller installs locked JS tools with npm ci.
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Invoke-Checked {
    param([string]$Command, [string[]]$Arguments)
    & $Command @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Command failed with exit code $LASTEXITCODE" }
}

if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT -or
    [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString() -ne 'X64') {
    throw 'Build on native Windows x64; cross-builds and Windows ARM64 are not supported.'
}
$Root = Split-Path -Parent $PSScriptRoot
$SavedEnvironment = @{}
foreach ($Name in @('GOOS', 'GOARCH', 'CGO_ENABLED', 'CC', 'PATH', 'BOTSTEAM_PACKAGE_PLATFORM', 'BOTSTEAM_PACKAGE_ARCH')) {
    $SavedEnvironment[$Name] = [Environment]::GetEnvironmentVariable($Name, 'Process')
}
$Download = $null
Push-Location $Root
try {
    $NodeJSON = & node -p 'JSON.stringify([process.platform,process.arch,process.versions.node])'
    if ($LASTEXITCODE -ne 0) { throw 'Node.js could not start.' }
    $NodeInfo = ($NodeJSON -join "`n") | ConvertFrom-Json
    if ($NodeInfo[0] -ne 'win32' -or $NodeInfo[1] -ne 'x64' -or $NodeInfo[2] -notmatch '^24\.') {
        throw 'Node.js 24.x x64 is required.'
    }
    if (!(Test-Path -LiteralPath 'node_modules/@electron/packager') -or !(Test-Path -LiteralPath 'node_modules/electron')) {
        throw 'Missing locked build tools. Run npm ci first; this script never installs dependencies.'
    }
    if (($env:GOOS -and $env:GOOS -ne 'windows') -or ($env:GOARCH -and $env:GOARCH -ne 'amd64')) {
        throw 'GOOS/GOARCH must be native windows/amd64, not a cross-compilation target.'
    }
    $GoHost = & go env GOHOSTOS GOHOSTARCH
    if ($LASTEXITCODE -ne 0 -or ($GoHost -join '/') -ne 'windows/amd64') { throw 'A native Windows amd64 Go toolchain is required.' }
    $Compiler = if ($env:CC) { Get-Command $env:CC -CommandType Application } else { Get-Command 'gcc.exe' -CommandType Application }
    $env:CC = $Compiler.Source
    $env:PATH = "$(Split-Path -Parent $env:CC);$env:PATH"
    $CompilerTarget = & $env:CC -dumpmachine
    if ($LASTEXITCODE -ne 0 -or $CompilerTarget -notmatch '^x86_64-.*mingw32$') { throw 'CC must be an available Windows x64 MinGW GCC compiler.' }
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '1' # go-sqlite3 must not silently build its CGO-disabled stub.
    $env:BOTSTEAM_PACKAGE_PLATFORM = 'win32'
    $env:BOTSTEAM_PACKAGE_ARCH = 'x64'
    New-Item -ItemType Directory -Path 'build' -Force | Out-Null
    # Never leave an old portable ZIP looking like the result of a failed build.
    $Zip = Join-Path $Root 'build/BotsTeam-Windows-x64.zip'
    if (Test-Path -LiteralPath $Zip) { Remove-Item -LiteralPath $Zip -Force }

    Write-Host '=== 1. Fetch and verify the full official Pi Windows x64 archive ==='
    $DownloadJSON = & node scripts/fetch-pi-windows.cjs download
    if ($LASTEXITCODE -ne 0) { throw 'Pinned Pi archive download/verification failed.' }
    $Download = ($DownloadJSON -join "`n") | ConvertFrom-Json
    $Extracted = Join-Path $Download.directory 'extracted'
    Expand-Archive -LiteralPath $Download.archive -DestinationPath $Extracted
    Invoke-Checked 'node' @('scripts/fetch-pi-windows.cjs', 'prepare', $Extracted, $Download.archive)
    $PiDirectory = Join-Path $Root 'build/pi-engine-windows-x64'
    if (Test-Path -LiteralPath $PiDirectory) { Remove-Item -LiteralPath $PiDirectory -Recurse -Force }
    Move-Item -LiteralPath $Extracted -Destination $PiDirectory
    Invoke-Checked 'node' @('scripts/fetch-pi-windows.cjs', 'verify', $PiDirectory)
    # No write to resources/pi-engine/pi (the tracked macOS executable).

    # The Pi extension ships as one generated CommonJS file; refuse a stale copy.
    Invoke-Checked 'node' @('scripts/build-control-extension.cjs', '--check')

    Write-Host '=== 2. Build the real CGO/SQLite backend and remote helper resources ==='
    # Same version stamp as scripts/build-app.sh (shown in Settings and on the phone).
    $appVersion = (Get-Content -Raw package.json | ConvertFrom-Json).version
    $appBuild = Get-Date -Format 'yyyy.MM.dd-HHmm'
    # Optional stamp: a missing git or a non-git source tree must not stop the build.
    if (Get-Command 'git' -CommandType Application -ErrorAction SilentlyContinue) {
        try {
            $output = @(& git rev-parse --short HEAD 2>$null)
            $commit = if ($output.Count -gt 0) { ([string]$output[0]).Trim() } else { '' }
            if ($LASTEXITCODE -eq 0 -and $commit) {
                & git diff --quiet HEAD 2>$null
                if ($LASTEXITCODE -ne 0) { $commit = "$commit+" }
                # [char]0x00B7 (middle dot) keeps this script pure ASCII for any code page.
                $appBuild = "$appBuild $([char]0x00B7) $commit"
            }
        } catch { Write-Host 'Version stamp: git commit unavailable; building without it.' }
    }
    $global:LASTEXITCODE = 0
    Invoke-Checked 'go' @('build', '-trimpath', '-buildvcs=false', '-ldflags', "-X 'main.appVersion=$appVersion' -X 'main.appBuild=$appBuild'", '-o', 'build/BotsTeam-backend.exe', '.')
    if (Test-Path -LiteralPath 'build/remote') { Remove-Item -LiteralPath 'build/remote' -Recurse -Force }
    Invoke-Checked 'go' @('run', './cmd/remote-assets', '-out', 'build/remote')
    Invoke-Checked 'go' @('run', './cmd/plugin-assets', '-out', 'build/plugins')

    Write-Host '=== 3. Transpile the LGPL module and package the explicit desktop allowlist ==='
    Invoke-Checked 'npm.cmd' @('run', 'desktop:vendor')
    Invoke-Checked 'npm.cmd' @('run', 'desktop:package')
    $AppDirectory = Join-Path $Root 'build/electron/BotsTeam-win32-x64'
    if (!(Test-Path -LiteralPath (Join-Path $AppDirectory 'BotsTeam.exe'))) { throw 'Packager did not produce BotsTeam-win32-x64/BotsTeam.exe.' }
    # ZipFile includes hidden companion assets too (Compress-Archive can omit them).
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [System.IO.Compression.ZipFile]::CreateFromDirectory($AppDirectory, $Zip, [System.IO.Compression.CompressionLevel]::Optimal, $true)
    Write-Host "Built $Zip (unsigned portable ZIP; no installer or system installation)."
    Write-Host 'Before distributing, run: node scripts/windows-smoke.cjs build/electron/BotsTeam-win32-x64'
} finally {
    if ($null -ne $Download -and (Test-Path -LiteralPath $Download.directory)) {
        Remove-Item -LiteralPath $Download.directory -Recurse -Force
    }
    foreach ($Name in $SavedEnvironment.Keys) { [Environment]::SetEnvironmentVariable($Name, $SavedEnvironment[$Name], 'Process') }
    Pop-Location
}
