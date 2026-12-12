$ErrorActionPreference = 'Stop'

$ScriptDir = if ($PSScriptRoot) { $PSScriptRoot } else { Split-Path -Parent $MyInvocation.MyCommand.Path }
$PluginRoot = Split-Path -Parent $ScriptDir
$CliDir = Join-Path $PluginRoot 'cli'
$BinDir = Join-Path $PluginRoot 'bin'

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Error "Error: 'go' command not found. Please install Go (1.27.5+)."
    exit 1
}

$TargetOs = $env:GOOS
if ([string]::IsNullOrWhiteSpace($TargetOs)) {
    $TargetOs = (& go env GOOS).Trim()
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }
}

$Ext = if ($TargetOs -eq 'windows') { '.exe' } else { '' }
$OutPath = Join-Path $BinDir ("postoffice" + $Ext)

if (-not (Test-Path -Path $BinDir)) {
    New-Item -ItemType Directory -Path $BinDir -Force | Out-Null
}

Push-Location $CliDir
try {
    & go build -o $OutPath ./cmd/postoffice
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }
}
finally {
    Pop-Location
}

Write-Host "Built: $OutPath"
