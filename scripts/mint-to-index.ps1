#Requires -Version 5.1
<#
.SYNOPSIS
    Mint a model with spore and publish it to the static index repo.

.DESCRIPTION
    Runs `spore.exe mint`, moves the generated <org>/<repo>.manifest.json
    into <IndexRoot>\manifests\<org>\<repo>.manifest.json, and rewrites
    <IndexRoot>\index.json (JSON array of relative manifest paths) for
    `spore seed-cache --index`.

.EXAMPLE
    .\scripts\mint-to-index.ps1 -ModelId unsloth/Qwen3.8-27B-GGUF `
        -ModelPath C:\models\Qwen3.8-27B-GGUF -KeyPath publisher.pem `
        -WebSeed https://mirror.example.com
#>
param(
    [Parameter(Mandatory)]
    [string]$ModelId,

    [Parameter(Mandatory)]
    [string]$ModelPath,

    [Parameter(Mandatory)]
    [string]$KeyPath,

    [string[]]$WebSeed = @(),

    [string]$IndexRoot = "C:\dev\spore-index",

    [string]$IndexBaseUrl = "https://raw.githubusercontent.com/Ahkeylay/spore-index/main",

    [string]$Binary = ""
)

$ErrorActionPreference = "Stop"

if (-not $Binary) {
    $Binary = Join-Path (Split-Path -Parent $MyInvocation.MyCommand.Path) "..\spore.exe"
}

$parts = $ModelId -split "/"
if ($parts.Count -ne 2 -or -not $parts[0] -or -not $parts[1]) {
    throw "ModelId must be '<org>/<repo>' (got '$ModelId')"
}
$org, $repo = $parts
$baseName = "${org}__${repo}"

$Binary = (Resolve-Path $Binary).Path

# 1. Mint into the index repo's manifests dir (include --torrent-url for instant remote metadata)
$mintArgs = @(
    "mint",
    "--model-id", $ModelId,
    "--key", $KeyPath,
    "--out-dir", "$IndexRoot\manifests\$org"
)
if ($IndexBaseUrl) {
    $torrentUrl = ($IndexBaseUrl.TrimEnd("/")) + "/torrents/$org/$repo.torrent"
    $mintArgs += @("--torrent-url", $torrentUrl)
}
foreach ($ws in $WebSeed) { $mintArgs += @("--webseed", $ws) }
$mintArgs += $ModelPath

& $Binary @mintArgs
if ($LASTEXITCODE -ne 0) { throw "mint failed (exit $LASTEXITCODE)" }

# 2. Rename mint's <base>.manifest.json to the index convention <org>/<repo>.manifest.json
$src = Join-Path $IndexRoot "manifests\$org\$baseName.manifest.json"
$dst = Join-Path $IndexRoot "manifests\$org\$repo.manifest.json"
if (-not (Test-Path $src)) { throw "expected mint output not found: $src" }
Move-Item -Force $src $dst

# mint also writes the .torrent next to the manifest; keep it in torrents/<org>/<repo>.torrent
# for instant metadata & BEP-52 piece layers on remote and local pulls
$srcTorrent = Join-Path $IndexRoot "manifests\$org\$baseName.torrent"
if (Test-Path $srcTorrent) {
    $torrentDir = Join-Path $IndexRoot "torrents\$org"
    New-Item -ItemType Directory -Force -Path $torrentDir | Out-Null
    Move-Item -Force $srcTorrent (Join-Path $torrentDir "$repo.torrent")
}

# 3. Update index.json: JSON array of relative manifest paths (manifests/<org>/<repo>.manifest.json),
#    sorted & deduped, written as UTF-8 WITHOUT BOM so standard JSON parsers accept it cleanly.
$manifestsDir = Join-Path $IndexRoot "manifests"
$rel = @()
Get-ChildItem $manifestsDir -Recurse -Filter *.manifest.json | ForEach-Object {
    $sub = ($_.FullName.Substring($manifestsDir.Length).TrimStart("\", "/") -replace "\\", "/")
    $rel += "manifests/$sub"
}
$rel = @($rel | Sort-Object -Unique)

# Force array serialization even with a single entry (ConvertTo-Json collapses
# 1-element arrays to scalars without -Depth/array wrap handling)
$quoted = ($rel | ForEach-Object { '"' + ($_ -replace '\\','\\\\' -replace '"','\"') + '"' }) -join ", "
$out = "{""manifests"": [$quoted]}`n"
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText((Join-Path $IndexRoot "index.json"), $out, $utf8NoBom)

Write-Host ""
Write-Host "Published $ModelId -> $dst"
Write-Host "index.json now lists $($rel.Count) manifest(s)."