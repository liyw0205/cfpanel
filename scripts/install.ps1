param(
    [string]$Version = "",
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA "CFPanel"),
    [ValidateSet("Install", "Update", "Uninstall", "Repair-Updates")]
    [string]$Action = "Install",
    [string]$DataDir = ""
)
$ErrorActionPreference = "Stop"
if ($env:OS -ne "Windows_NT") { throw "This installer requires Windows." }
if (-not [IO.Path]::IsPathRooted($InstallDir)) { throw "InstallDir must be absolute." }
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
if ($InstallDir.TrimEnd([char[]]"\/") -ieq [IO.Path]::GetPathRoot($InstallDir).TrimEnd([char[]]"\/")) { throw "InstallDir cannot be a filesystem root." }
if (-not $DataDir) {
    $record = Join-Path $InstallDir "DATA_DIR"
    if (Test-Path -LiteralPath $record) {
        $item = Get-Item -LiteralPath $record
        if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Invalid DATA_DIR installation record." }
        $DataDir = (Get-Content -LiteralPath $record -Raw).TrimEnd([char[]]"`r`n")
    } elseif (Test-Path -LiteralPath (Join-Path $InstallDir "data")) {
        $DataDir = Join-Path $InstallDir "data"
    } else {
        $DataDir = Join-Path $env:LOCALAPPDATA "CFPanel\data"
    }
}
if (-not [IO.Path]::IsPathRooted($DataDir)) { throw "DataDir must be absolute." }
$DataDir = [IO.Path]::GetFullPath($DataDir)
if ($DataDir -match '[\r\n\0]') { throw "DataDir cannot contain control characters." }
if ($DataDir.TrimEnd([char[]]"\/") -ieq [IO.Path]::GetPathRoot($DataDir).TrimEnd([char[]]"\/")) { throw "DataDir cannot be a filesystem root." }
$bin = Join-Path $InstallDir "bin"
$binary = Join-Path $bin "cfpanel.exe"
$expected = @("LICENSE", "README.md", "THIRD_PARTY_NOTICES.md", "VERSION", "bin/cfpanel.exe")

function Add-CommandPath([string]$Value, [string]$Directory) {
    foreach ($entry in ($Value -split ';')) {
        $expanded = [Environment]::ExpandEnvironmentVariables($entry.Trim().Trim('"')).TrimEnd([char[]]"\/")
        if ($expanded -ieq $Directory.TrimEnd([char[]]"\/")) { return $Value }
    }
    if (-not $Value) { return $Directory }
    return $Value.TrimEnd(';') + ';' + $Directory
}
function Remove-CommandPath([string]$Value, [string]$Directory) {
    return (($Value -split ';' | Where-Object {
        [Environment]::ExpandEnvironmentVariables($_.Trim().Trim('"')).TrimEnd([char[]]"\/") -ine $Directory.TrimEnd([char[]]"\/")
    }) -join ';')
}
function Assert-InstallationFiles {
    foreach ($path in @($InstallDir, $bin)) {
        if (Test-Path -LiteralPath $path) {
            $item = Get-Item -LiteralPath $path
            if (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Installation paths must be regular directories." }
        }
    }
    foreach ($path in (@($expected) + @("DATA_DIR") | ForEach-Object { Join-Path $InstallDir $_ })) {
        if (Test-Path -LiteralPath $path) {
            $item = Get-Item -LiteralPath $path
            if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Installed files must be regular files." }
        }
    }
}
function Stop-InstalledPanel {
    $record = Join-Path $DataDir "instance.json"
    if (Test-Path -LiteralPath $record) {
        if (-not (Test-Path -LiteralPath $binary)) { throw "Cannot verify or stop the recorded panel without its executable." }
        Write-Host "Stopping CFPanel in $DataDir"
        & $binary --data-dir $DataDir stop
        if ($LASTEXITCODE -ne 0 -or (Test-Path -LiteralPath $record)) { throw "Panel stop was not confirmed; nothing was replaced or removed." }
    }
}
Assert-InstallationFiles
if ($Action -eq "Uninstall") {
    Stop-InstalledPanel
    foreach ($file in $expected) { [IO.File]::Delete((Join-Path $InstallDir $file)) }
    [IO.File]::Delete((Join-Path $InstallDir "DATA_DIR"))
    try {
        $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
        $newUserPath = Remove-CommandPath $userPath $bin
        if ($newUserPath -cne $userPath) { [Environment]::SetEnvironmentVariable("Path", $newUserPath, "User") }
        $env:Path = Remove-CommandPath $env:Path $bin
    } catch { throw "Program removed, but updating user PATH failed. Remove $bin from PATH manually; data is preserved." }
    foreach ($directory in @($bin, $InstallDir)) {
        if ((Test-Path -LiteralPath $directory) -and -not @(Get-ChildItem -LiteralPath $directory -Force | Select-Object -First 1).Count) { [IO.Directory]::Delete($directory) }
    }
    Write-Host "CFPanel uninstalled. Data and credentials preserved: $DataDir"
    Write-Host "cloudflared was not removed."
    return
}
if ($Action -in @("Update", "Repair-Updates") -and -not (Test-Path -LiteralPath $binary)) { throw "CFPanel is not installed; use Install first." }
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$repo = "https://github.com/liyw0205/cfpanel"
$architecture = $env:PROCESSOR_ARCHITEW6432
if (-not $architecture) { $architecture = $env:PROCESSOR_ARCHITECTURE }
switch ($architecture) {
    "AMD64" { $target = "windows-amd64" }
    "ARM64" { $target = "windows-arm64" }
    default { throw "Unsupported Windows architecture: $architecture" }
}
if ($Version -and $Version -cnotmatch '\Av[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?\z') { throw "Invalid release version." }
$endpoint = "latest"
if ($Version) { $endpoint = "tags/$Version" }
$release = Invoke-RestMethod -Uri "https://api.github.com/repos/liyw0205/cfpanel/releases/$endpoint" -Headers @{ Accept = "application/vnd.github+json"; "User-Agent" = "CFPanel-Installer" } -TimeoutSec 20
if ($release.draft -ne $false -or (-not $Version -and $release.prerelease -ne $false)) { throw "A published stable Release is required." }
if ($release.tag_name -cnotmatch '\Av[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?\z') { throw "Invalid release version." }
if ($Version -and $Version -cne $release.tag_name) { throw "Release version mismatch." }
$Version = $release.tag_name
$archive = "cfpanel-$target.zip"
$assets = @($release.assets | Where-Object { $_.name -ceq $archive })
if ($assets.Count -ne 1) { throw "Release has no unique installable asset." }
if ($assets[0].digest -notmatch '\Asha256:([0-9a-fA-F]{64})\z') { throw "Official SHA-256 digest is missing or invalid." }
$digest = $Matches[1].ToLowerInvariant()
if ([string]$assets[0].size -notmatch '\A[0-9]+\z') { throw "Invalid official archive size." }
$size = [long]$assets[0].size
if ($size -le 0 -or $size -gt 100663296) { throw "Official archive exceeds size limit." }
$sources = @(
    @{ id = "direct"; prefix = "" },
    @{ id = "gh-proxy"; prefix = "https://gh-proxy.com/" },
    @{ id = "ghfast"; prefix = "https://ghfast.top/" },
    @{ id = "ghproxy-net"; prefix = "https://ghproxy.net/" },
    @{ id = "ghproxy-icu"; prefix = "https://ghproxy.icu/" },
    @{ id = "ghproxy-imciel"; prefix = "https://ghproxy.imciel.com/" }
)

# Bound redirects, total time and bytes, including responses without Content-Length.
function Receive-ReleaseFile([string]$Uri, [string]$Path, [long]$MaxBytes, [int]$TimeoutSec) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $current = [Uri]$Uri
    for ($redirect = 0; $redirect -le 8; $redirect++) {
        if ($current.Scheme -cne "https") { throw "Only HTTPS download URLs are allowed." }
        $remaining = $TimeoutSec * 1000 - $clock.ElapsedMilliseconds
        if ($remaining -le 0) { throw "Download timed out." }
        $request = [Net.HttpWebRequest]::Create($current)
        $request.AllowAutoRedirect = $false
        $request.Timeout = [int]$remaining
        $request.ReadWriteTimeout = [int]$remaining
        $request.UserAgent = "CFPanel-Installer"
        $response = $null; $stream = $null; $file = $null
        try {
            $response = $request.GetResponse()
            $status = [int]$response.StatusCode
            if ($status -in @(301, 302, 303, 307, 308)) {
                if (-not $response.Headers["Location"]) { throw "Redirect has no location." }
                $current = [Uri]::new($current, $response.Headers["Location"])
                continue
            }
            if ($status -ne 200 -or $response.ContentLength -gt $MaxBytes) { throw "Invalid download response or size." }
            $stream = $response.GetResponseStream()
            $file = [IO.File]::Create($Path)
            $buffer = New-Object byte[] 8192
            $count = 0L
            while ($true) {
                $remaining = $TimeoutSec * 1000 - $clock.ElapsedMilliseconds
                if ($remaining -le 0) { throw "Download timed out." }
                $stream.ReadTimeout = [int]$remaining
                $read = $stream.Read($buffer, 0, $buffer.Length)
                if ($read -eq 0) { break }
                $count += $read
                if ($count -gt $MaxBytes) { throw "Download exceeds size limit." }
                $file.Write($buffer, 0, $read)
            }
            return $clock.Elapsed.TotalSeconds
        } finally {
            if ($file) { $file.Dispose() }
            if ($stream) { $stream.Dispose() }
            if ($response) { $response.Dispose() }
            $request.Abort()
        }
    }
    throw "Too many download redirects."
}
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("cfpanel-install-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmp | Out-Null
$backup = $null
$switched = $false
$staged = $null
try {
    Write-Host "Checking download sources: CFPanel $Version ($target)"
    $ranked = @()
    foreach ($source in $sources) {
        $url = $source.prefix + "$repo/releases/download/$Version/$archive"
        $probe = Join-Path $tmp ("probe-" + $source.id)
        try {
            $seconds = Receive-ReleaseFile ($url + ".sha256") $probe 256 5
            $checksum = (Get-Content -Raw $probe).Trim()
            if ($checksum -notmatch ('\A([0-9a-fA-F]{64})\s+' + [Regex]::Escape($archive) + '\z') -or $Matches[1] -ne $digest) { throw "Probe checksum differs from official metadata." }
            $ranked += @{ id = $source.id; url = $url; seconds = $seconds }
            Write-Host ($source.id + ": " + [Math]::Round($seconds * 1000) + " ms")
        } catch { Write-Host ($source.id + ": unavailable") }
    }
    $downloaded = $false
    foreach ($source in @($ranked | Sort-Object { $_.seconds })) {
        Write-Host ("Download source: " + $source.id)
        $path = Join-Path $tmp $archive
        try {
            Receive-ReleaseFile $source.url $path $size 180 | Out-Null
            if ((Get-Item $path).Length -ne $size -or (Get-FileHash $path -Algorithm SHA256).Hash -ne $digest) { throw "Archive does not match official metadata." }
            $downloaded = $true
            break
        } catch {
            if (Test-Path $path) { Remove-Item $path -Force }
            Write-Host "Download or SHA-256 verification failed; trying the next source."
        }
    }
    if (-not $downloaded) { throw "All download sources failed; nothing was installed." }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::OpenRead((Join-Path $tmp $archive))
    try {
        $names = @($zip.Entries | ForEach-Object { $_.FullName } | Sort-Object)
        if (($names -join "`n") -cne ($expected -join "`n")) { throw "Unexpected installation package contents." }
        foreach ($entry in $zip.Entries) {
            if ($entry.Length -gt 67108864 -or (($entry.ExternalAttributes -shr 16) -band 0xf000) -eq 0xa000) { throw "Invalid package entry." }
        }
    } finally { $zip.Dispose() }
    $package = Join-Path $tmp "package"
    [IO.Compression.ZipFile]::ExtractToDirectory((Join-Path $tmp $archive), $package)
    if ((Get-Content -Raw (Join-Path $package "VERSION")).Trim() -cne $Version) { throw "Package version mismatch." }
    if ($Action -eq "Repair-Updates") {
        $wasRunning = Test-Path -LiteralPath (Join-Path $DataDir "instance.json")
        Stop-InstalledPanel
        $repairStatus = 0
        try {
            & (Join-Path $package "bin/cfpanel.exe") --data-dir $DataDir update-backups archive
            $repairStatus = $LASTEXITCODE
        } finally {
            if ($wasRunning) {
                & $binary --data-dir $DataDir start
                if ($LASTEXITCODE -ne 0) { throw "Cannot restart old CFPanel; start it manually." }
            }
        }
        if ($repairStatus -ne 0) { throw "Backups preserved; finish pending recovery before retrying." }
        Write-Host "Old binary preserved. Backups archived locally; retry the update in the panel."
        return
    }
    Assert-InstallationFiles
    New-Item -ItemType Directory -Force -Path $bin | Out-Null
    $staged = Join-Path $bin (".cfpanel-install-" + [Guid]::NewGuid().ToString("N") + ".exe")
    [IO.File]::Copy((Join-Path $package "bin/cfpanel.exe"), $staged)
    if ($Action -eq "Update") { Stop-InstalledPanel }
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
    [IO.File]::WriteAllText((Join-Path $InstallDir "DATA_DIR"), $DataDir + "`n", [Text.UTF8Encoding]::new($false))
    if ($backup) { Remove-Item $backup -Force; $backup = $null }
    try {
        $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
        $newUserPath = Add-CommandPath $userPath $bin
        if ($newUserPath -cne $userPath) {
            [Environment]::SetEnvironmentVariable("Path", $newUserPath, "User")
        }
        $env:Path = Add-CommandPath $env:Path $bin
    } catch {
        throw "Program installed at $binary, but updating user PATH failed. Add $bin to PATH manually."
    }
    Write-Host "Installed: $binary"
    Write-Host "Command: cfpanel (current session and user PATH)"
    Write-Host "Data is preserved; the service was not started."
    Write-Host ('Start: cfpanel --data-dir "' + $DataDir + '" start')
    Write-Host "Default listen: 0.0.0.0:19119"
    Write-Host "Web: http://<server-ip>:19119"
} finally {
    if (-not $switched -and $backup -and -not (Test-Path $binary)) { [IO.File]::Move($backup, $binary) }
    if ($staged -and (Test-Path $staged)) { Remove-Item $staged -Force }
    Remove-Item $tmp -Recurse -Force
}
