param(
    [string]$Version = "",
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA "CFPanel")
)
$ErrorActionPreference = "Stop"
if ($env:OS -ne "Windows_NT") { throw "This installer requires Windows." }
if (-not [IO.Path]::IsPathRooted($InstallDir)) { throw "InstallDir must be absolute." }
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$repo = "https://github.com/liyw0205/cfpanel"
$architecture = $env:PROCESSOR_ARCHITEW6432
if (-not $architecture) { $architecture = $env:PROCESSOR_ARCHITECTURE }
switch ($architecture) {
    "AMD64" { $target = "windows-amd64" }
    "ARM64" { $target = "windows-arm64" }
    default { throw "Unsupported Windows architecture: $architecture" }
}
if (-not $Version) {
    $release = Invoke-RestMethod -Uri "https://api.github.com/repos/liyw0205/cfpanel/releases/latest" -TimeoutSec 30
    if ($release.draft -or $release.prerelease) { throw "A stable Release is required." }
    $Version = $release.tag_name
}
if ($Version -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$') { throw "Invalid release version." }
$archive = "cfpanel-$target.zip"
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("cfpanel-install-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmp | Out-Null
$backup = $null
$switched = $false
$staged = $null
try {
    Write-Host "Downloading CFPanel $Version ($target)"
    Invoke-WebRequest -UseBasicParsing -Uri "$repo/releases/download/$Version/$archive" -OutFile (Join-Path $tmp $archive) -TimeoutSec 180
    Invoke-WebRequest -UseBasicParsing -Uri "$repo/releases/download/$Version/$archive.sha256" -OutFile (Join-Path $tmp "$archive.sha256") -TimeoutSec 30
    $checksum = (Get-Content -Raw (Join-Path $tmp "$archive.sha256")).Trim()
    if ($checksum -notmatch ('^([0-9a-fA-F]{64})\s+' + [Regex]::Escape($archive) + '$')) { throw "Invalid SHA-256 checksum." }
    $digest = $Matches[1]
    if ((Get-FileHash (Join-Path $tmp $archive) -Algorithm SHA256).Hash -ne $digest) { throw "SHA-256 mismatch; nothing was installed." }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::OpenRead((Join-Path $tmp $archive))
    try {
        $expected = @("LICENSE", "README.md", "THIRD_PARTY_NOTICES.md", "VERSION", "bin/cfpanel.exe")
        $names = @($zip.Entries | ForEach-Object { $_.FullName } | Sort-Object)
        if (($names -join "`n") -cne ($expected -join "`n")) { throw "Unexpected installation package contents." }
        foreach ($entry in $zip.Entries) {
            if ($entry.Length -gt 67108864 -or (($entry.ExternalAttributes -shr 16) -band 0xf000) -eq 0xa000) { throw "Invalid package entry." }
        }
    } finally { $zip.Dispose() }
    $package = Join-Path $tmp "package"
    [IO.Compression.ZipFile]::ExtractToDirectory((Join-Path $tmp $archive), $package)
    if ((Get-Content -Raw (Join-Path $package "VERSION")).Trim() -cne $Version) { throw "Package version mismatch." }
    $bin = Join-Path $InstallDir "bin"
    foreach ($path in @($InstallDir, $bin)) {
        if ((Test-Path $path) -and ((Get-Item $path).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Installation directory cannot be a reparse point." }
    }
    New-Item -ItemType Directory -Force -Path $bin | Out-Null
    $binary = Join-Path $bin "cfpanel.exe"
    foreach ($path in @($binary) + @($expected | Where-Object { $_ -notlike "bin/*" } | ForEach-Object { Join-Path $InstallDir $_ })) {
        if ((Test-Path $path) -and ((Get-Item $path).PSIsContainer -or ((Get-Item $path).Attributes -band [IO.FileAttributes]::ReparsePoint))) { throw "Installed files must be regular files." }
    }
    $staged = Join-Path $bin (".cfpanel-install-" + [Guid]::NewGuid().ToString("N") + ".exe")
    [IO.File]::Copy((Join-Path $package "bin/cfpanel.exe"), $staged)
    # Stop the service first; preserve the old executable on switch failure.
    if (Test-Path $binary) {
        $backup = Join-Path $bin ("cfpanel.previous-" + [Guid]::NewGuid().ToString("N") + ".exe")
        [IO.File]::Move($binary, $backup)
    }
    try {
        [IO.File]::Move($staged, $binary)
        $switched = $true
    } catch {
        if ($backup) { [IO.File]::Move($backup, $binary); $backup = $null }
        throw
    }
    foreach ($file in $expected | Where-Object { $_ -notlike "bin/*" }) {
        Copy-Item (Join-Path $package $file) (Join-Path $InstallDir $file) -Force
    }
    if ($backup) { Remove-Item $backup -Force; $backup = $null }
    Write-Host "Installed: $binary"
    Write-Host "Data is preserved; the service was not started."
    Write-Host ('Start: & "' + $binary + '" --data-dir "' + (Join-Path $InstallDir "data") + '" start')
    Write-Host "Web: http://127.0.0.1:19119"
} finally {
    if (-not $switched -and $backup -and -not (Test-Path $binary)) { [IO.File]::Move($backup, $binary) }
    if ($staged -and (Test-Path $staged)) { Remove-Item $staged -Force }
    Remove-Item $tmp -Recurse -Force
}
