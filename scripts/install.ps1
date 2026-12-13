#Requires -Version 5.1
<#
.SYNOPSIS
    Install spore on Windows with SHA-256 checksum verification.
.EXAMPLE
    irm https://raw.githubusercontent.com/Ahkeylay/spore/main/scripts/install.ps1 | iex
#>
param(
    [string]$Version = "latest",
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA "spore\bin")
)

$ErrorActionPreference = "Stop"
$Repo = "Ahkeylay/spore"
$Asset = "spore-windows-amd64.exe"

if ($Version -eq "latest") {
    $BaseUrl = "https://github.com/$Repo/releases/latest/download"
} else {
    $BaseUrl = "https://github.com/$Repo/releases/download/$Version"
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$TmpDir = Join-Path $env:TEMP ("spore-install-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $TmpDir | Out-Null

try {
    $BinTmp = Join-Path $TmpDir $Asset
    $SumsTmp = Join-Path $TmpDir "SHA256SUMS.txt"

    Write-Host "[spore] Downloading $Asset ($Version)..." -ForegroundColor Cyan
    Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/$Asset" -OutFile $BinTmp
    Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/SHA256SUMS.txt" -OutFile $SumsTmp

    # Verify SHA-256 against SHA256SUMS.txt
    $Expected = $null
    foreach ($line in Get-Content $SumsTmp) {
        if ($line -match "^([0-9a-fA-F]{64})\s+\*?$([regex]::Escape($Asset))$") {
            $Expected = $Matches[1].ToLowerInvariant()
            break
        }
    }
    if (-not $Expected) {
        throw "Could not find $Asset entry in SHA256SUMS.txt"
    }
    $Actual = (Get-FileHash -Algorithm SHA256 -Path $BinTmp).Hash.ToLowerInvariant()
    if ($Actual -ne $Expected) {
        throw "SHA-256 verification FAILED! Expected $Expected, got $Actual"
    }
    Write-Host "[spore] SHA-256 verified ($Actual)" -ForegroundColor Green

    $Dest = Join-Path $InstallDir "spore.exe"
    Move-Item -Force $BinTmp $Dest

    # Ensure InstallDir is on user PATH and active in the current terminal immediately
    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $Entries = @()
    if ($UserPath) { $Entries = $UserPath -split ";" | Where-Object { $_ } }
    if ($Entries -notcontains $InstallDir) {
        $NewPath = (($Entries + $InstallDir) -join ";")
        [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
        Write-Host "[spore] Added $InstallDir to your user PATH." -ForegroundColor Yellow
    }
    if (($env:Path -split ";") -notcontains $InstallDir) {
        $env:Path = "$InstallDir;$env:Path"
    }

    Write-Host ""
    Write-Host "Installed spore -> $Dest" -ForegroundColor Green
    Write-Host ""
    Write-Host "Get started:" -ForegroundColor Cyan
    Write-Host "  spore                                   # open interactive TUI"
    Write-Host "  spore chat unsloth/Qwen3-4B-GGUF:auto   # pull & chat with auto GPU fit"
    Write-Host "  spore share <model.gguf>                # 1-command LAN P2P share"
} finally {
    Remove-Item -Recurse -Force $TmpDir -ErrorAction SilentlyContinue
}
