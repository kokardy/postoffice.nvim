$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$ScriptDir = if ($PSScriptRoot) { $PSScriptRoot } else { Split-Path -Parent $MyInvocation.MyCommand.Path }
$PluginRoot = Split-Path -Parent $ScriptDir
$BuildScript = Join-Path $ScriptDir 'build.ps1'

function Invoke-FallbackBuild {
    param([string]$Reason)
    Write-Warning "$Reason Falling back to local Go build..."
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        Write-Error "Failed to install prebuilt binary ($Reason) and 'go' command was not found. Please install Go (1.27.5+) or download a release binary manually from GitHub Releases."
        exit 1
    }
    & $BuildScript
    exit $LASTEXITCODE
}

$FromSource = $env:POSTOFFICE_FROM_SOURCE
if ($FromSource -and ($FromSource -match '^(1|true|yes)$')) {
    Write-Host 'POSTOFFICE_FROM_SOURCE is set; building from source...'
    & $BuildScript
    exit $LASTEXITCODE
}

$Repo = if ([string]::IsNullOrWhiteSpace($env:POSTOFFICE_REPO)) { 'kokardy/postoffice.nvim' } else { $env:POSTOFFICE_REPO.Trim() }
if ($Repo -notmatch '^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$') {
    Write-Error "Error: Invalid POSTOFFICE_REPO: $Repo"
    exit 1
}

$GoArch = $null
try {
    $OsArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
    switch ($OsArch) {
        'x64' { $GoArch = 'amd64' }
        'arm64' { $GoArch = 'arm64' }
    }
}
catch {
    $GoArch = $null
}
if (-not $GoArch) {
    switch (($env:PROCESSOR_ARCHITECTURE + '').ToLowerInvariant()) {
        'amd64' { $GoArch = 'amd64' }
        'arm64' { $GoArch = 'arm64' }
    }
}
if (-not $GoArch) {
    Invoke-FallbackBuild "Unsupported Windows architecture for prebuilt binary."
}

$Tag = $null
if (-not [string]::IsNullOrWhiteSpace($env:POSTOFFICE_VERSION)) {
    $Tag = $env:POSTOFFICE_VERSION.Trim()
}
else {
    if (Get-Command git -ErrorAction SilentlyContinue) {
        try {
            $GitTag = (& git -C $PluginRoot describe --tags --exact-match HEAD 2>$null)
            if ($LASTEXITCODE -eq 0 -and $GitTag -and $GitTag.Trim() -match '^v') {
                $Tag = $GitTag.Trim()
            }
        }
        catch {
            $Tag = $null
        }
    }

    if (-not $Tag) {
        try {
            $Req = [System.Net.HttpWebRequest]::Create("https://github.com/$Repo/releases/latest")
            $Req.Method = 'HEAD'
            $Req.AllowAutoRedirect = $true
            $Req.UserAgent = 'postoffice.nvim-installer'
            $Resp = $Req.GetResponse()
            try {
                $FinalUrl = $Resp.ResponseUri.AbsoluteUri
            }
            finally {
                $Resp.Close()
            }
            if ($FinalUrl -match '/releases/tag/([^/?#]+)$') {
                $Tag = $Matches[1]
            }
        }
        catch {
            $Tag = $null
        }
    }
}

if (-not $Tag) {
    Invoke-FallbackBuild "Could not resolve latest release tag from GitHub."
}
if ($Tag -notmatch '^v[0-9A-Za-z._-]+$' -or $Tag.Contains('..')) {
    Invoke-FallbackBuild "Invalid release tag format '$Tag'."
}

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("postoffice-install-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $TmpDir -Force | Out-Null

try {
    $ArchiveName = "postoffice-$Tag-windows-$GoArch.zip"
    $BaseUrl = "https://github.com/$Repo/releases/download/$Tag"
    $ArchivePath = Join-Path $TmpDir $ArchiveName
    $ChecksumsPath = Join-Path $TmpDir 'checksums.txt'

    try {
        Invoke-WebRequest -Uri "$BaseUrl/$ArchiveName" -OutFile $ArchivePath -UseBasicParsing
    }
    catch {
        Invoke-FallbackBuild "Failed to download $ArchiveName ($Tag)."
    }

    try {
        Invoke-WebRequest -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing
    }
    catch {
        Invoke-FallbackBuild "Failed to download checksums.txt ($Tag)."
    }

    $ExpectedHash = $null
    foreach ($Line in (Get-Content -Path $ChecksumsPath)) {
        $Trimmed = $Line.Trim()
        if ([string]::IsNullOrWhiteSpace($Trimmed)) { continue }
        $Parts = $Trimmed -split '\s+', 2
        if ($Parts.Length -eq 2 -and $Parts[1].Trim() -eq $ArchiveName) {
            $ExpectedHash = $Parts[0].Trim().ToLowerInvariant()
            break
        }
    }

    if (-not $ExpectedHash -or $ExpectedHash -notmatch '^[0-9a-f]{64}$') {
        Write-Error "Invalid or missing SHA256 entry for $ArchiveName in checksums.txt. Aborting installation. To build from source instead, set `$env:POSTOFFICE_FROM_SOURCE='1'."
        exit 1
    }

    $ActualHash = (Get-FileHash -Path $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($ActualHash -ne $ExpectedHash) {
        Write-Error "SHA256 checksum mismatch for $ArchiveName (Expected: $ExpectedHash, Actual: $ActualHash). Aborting installation. To build from source instead, set `$env:POSTOFFICE_FROM_SOURCE='1'."
        exit 1
    }

    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $Zip = [System.IO.Compression.ZipFile]::OpenRead($ArchivePath)
    try {
        if ($Zip.Entries.Count -ne 1 -or $Zip.Entries[0].FullName -ne 'postoffice.exe') {
            Write-Error "Unexpected archive contents in $ArchiveName. Aborting installation."
            exit 1
        }
        $ExtractDir = Join-Path $TmpDir 'extract'
        New-Item -ItemType Directory -Path $ExtractDir -Force | Out-Null
        [System.IO.Compression.ZipFileExtensions]::ExtractToFile($Zip.Entries[0], (Join-Path $ExtractDir 'postoffice.exe'), $true)
    }
    finally {
        $Zip.Dispose()
    }

    $ExtractedBin = Join-Path $ExtractDir 'postoffice.exe'
    if (-not (Test-Path -Path $ExtractedBin -PathType Leaf)) {
        Write-Error "Extracted binary is missing."
        exit 1
    }

    $BinDir = Join-Path $PluginRoot 'bin'
    if (-not (Test-Path -Path $BinDir)) {
        New-Item -ItemType Directory -Path $BinDir -Force | Out-Null
    }
    $TmpBin = Join-Path $BinDir (".postoffice.exe.tmp." + $PID)
    $DestBin = Join-Path $BinDir 'postoffice.exe'
    Copy-Item -Path $ExtractedBin -Destination $TmpBin -Force
    Move-Item -Path $TmpBin -Destination $DestBin -Force

    Write-Host "Installed prebuilt binary ($Tag): $DestBin"
}
finally {
    if (Test-Path -Path $TmpDir) {
        Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
