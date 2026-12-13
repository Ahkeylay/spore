#Requires -Version 5.1
<#
.SYNOPSIS
    Automated end-to-end Spore smoke test (vet + unit tests + fresh-user CLI & TUI verification).
.EXAMPLE
    .\scripts\smoke-test.ps1
#>
$ErrorActionPreference = "Stop"

$Root = Split-Path -Parent $PSScriptRoot
Push-Location $Root
try {
    if (Test-Path "C:\dev\go\bin") {
        $env:PATH = "C:\dev\go\bin;" + $env:PATH
    }
    $env:CGO_ENABLED = "0"

    Write-Host "[1/4] go vet ./..." -ForegroundColor Cyan
    go vet ./...
    if ($LASTEXITCODE -ne 0) { throw "go vet failed" }

    Write-Host "[2/4] go test -count=1 ./..." -ForegroundColor Cyan
    go test -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw "go test failed" }

    Write-Host "[3/4] Building spore.exe..." -ForegroundColor Cyan
    go build -trimpath -ldflags="-s -w" -o spore.exe ./cmd/spore
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }

    Write-Host "[4/4] Running fresh-user CLI & TUI smoke checks..." -ForegroundColor Cyan
    $TmpHome = Join-Path $env:TEMP ("spore-smoke-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Force -Path $TmpHome | Out-Null
    $OldUser = $env:USERPROFILE
    $OldHome = $env:HOME
    try {
        $env:USERPROFILE = $TmpHome
        $env:HOME = $TmpHome

        .\spore.exe version | Out-Null
        .\spore.exe config show | Out-Null
        .\spore.exe config upload-cap 5 | Out-Null
        .\spore.exe tune | Out-Null
        .\spore.exe ls | Out-Null
        .\spore.exe stats | Out-Null
        .\spore.exe keyring list | Out-Null
        .\spore.exe swarm list | Out-Null
        .\spore.exe daemon install --dry-run | Out-Null
        "q`n" | .\spore.exe ui | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "TUI smoke test failed" }
    } finally {
        $env:USERPROFILE = $OldUser
        $env:HOME = $OldHome
        Remove-Item -Recurse -Force $TmpHome -ErrorAction SilentlyContinue
    }

    Write-Host "`nALL SMOKE TESTS PASSED!" -ForegroundColor Green
} finally {
    Pop-Location
}
