#Requires -Version 5.1
<#
.SYNOPSIS
    Generates crisp 2K authentic Spore TUI/CLI terminal screen sequences and
    transparent RGBA HUD title overlays for the Blender 5.2 launch video.
#>
$ErrorActionPreference = "Stop"

Add-Type -AssemblyName System.Drawing

$MediaDir  = $PSScriptRoot
$FramesDir = Join-Path $MediaDir "frames"
$HudDir    = Join-Path $MediaDir "hud"
New-Item -ItemType Directory -Force -Path $FramesDir, $HudDir | Out-Null

# Spore bioluminescent forest palette
function Col([string]$hex, [int]$alpha = 255) {
    $c = [System.Drawing.ColorTranslator]::FromHtml($hex)
    return [System.Drawing.Color]::FromArgb($alpha, $c.R, $c.G, $c.B)
}

$C_BG       = Col "#060E0B"
$C_CHROME   = Col "#0B1914"
$C_BORDER   = Col "#1F4D3C"
$C_MINT     = Col "#2EE59D"
$C_EMERALD  = Col "#1CC47D"
$C_GLOW     = Col "#38F6FF"
$C_LAV      = Col "#B794FF"
$C_CREAM    = Col "#F7F4E4"
$C_AMBER    = Col "#FFD166"
$C_CORAL    = Col "#FF6B6B"
$C_MUTED    = Col "#899A93"
$C_DIM      = Col "#3F5950"
$C_WHITE    = Col "#FFFFFF"

function New-RoundedRectPath([float]$x, [float]$y, [float]$w, [float]$h, [float]$r) {
    $p = New-Object System.Drawing.Drawing2D.GraphicsPath
    $d = $r * 2
    $p.AddArc($x, $y, $d, $d, 180, 90)
    $p.AddArc($x + $w - $d, $y, $d, $d, 270, 90)
    $p.AddArc($x + $w - $d, $y + $h - $d, $d, $d, 0, 90)
    $p.AddArc($x, $y + $h - $d, $d, $d, 90, 90)
    $p.CloseFigure()
    return $p
}

# Fonts (larger crisp 25px monospace so every glyph pops even on mobile X!)
$FontMono     = New-Object System.Drawing.Font("Cascadia Mono", 25, [System.Drawing.FontStyle]::Regular, [System.Drawing.GraphicsUnit]::Pixel)
$FontMonoBold = New-Object System.Drawing.Font("Cascadia Mono", 25, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
$FontTitleBar = New-Object System.Drawing.Font("Segoe UI Semibold", 18, [System.Drawing.FontStyle]::Regular, [System.Drawing.GraphicsUnit]::Pixel)
$FontHeroBig  = New-Object System.Drawing.Font("Segoe UI", 84, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
$FontHeroSub  = New-Object System.Drawing.Font("Segoe UI Semibold", 34, [System.Drawing.FontStyle]::Regular, [System.Drawing.GraphicsUnit]::Pixel)
$FontBadge    = New-Object System.Drawing.Font("Segoe UI", 24, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
$FontCTA      = New-Object System.Drawing.Font("Cascadia Mono", 22, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)

$SF = [System.Drawing.StringFormat]::GenericTypographic.Clone()
$SF.FormatFlags = $SF.FormatFlags -bor [System.Drawing.StringFormatFlags]::MeasureTrailingSpaces

$W = 1680
$H = 980
# Measure exact monospace cell width for Cascadia Mono 25px so every box border aligns to the sub-pixel!
$_tmpBmp = New-Object System.Drawing.Bitmap(64, 64)
$_tmpG = [System.Drawing.Graphics]::FromImage($_tmpBmp)
$CharW = $_tmpG.MeasureString("MMMMMMMMMM", $FontMono, 0, $SF).Width / 10.0
$_tmpG.Dispose(); $_tmpBmp.Dispose()
$LineH = 36.0
$PadX  = 64.0
$PadY  = 86.0

function New-TerminalCanvas([string]$windowTitle) {
    $bmp = New-Object System.Drawing.Bitmap($W, $H, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
    $g.Clear($C_BG)

    # Subtle internal ambient bioluminescent glow in top-left corner of terminal
    $glowBrush = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
        (New-Object System.Drawing.Rectangle(0, 0, $W, $H)),
        (Col "#113226" 110),
        (Col "#040A08" 0),
        45.0
    )
    $g.FillRectangle($glowBrush, 0, 0, $W, $H)
    $glowBrush.Dispose()

    # Sleek top window chrome bar
    $chromeBrush = New-Object System.Drawing.SolidBrush($C_CHROME)
    $g.FillRectangle($chromeBrush, 0, 0, $W, 62)
    $chromeBrush.Dispose()

    $divPen = New-Object System.Drawing.Pen((Col "#1B4636" 220), 2)
    $g.DrawLine($divPen, 0, 62, $W, 62)
    $divPen.Dispose()

    # Bioluminescent Spore dots (mint, cyan, lavender)
    $dots = @($C_MINT, $C_GLOW, $C_LAV)
    for ($i = 0; $i -lt 3; $i++) {
        $b = New-Object System.Drawing.SolidBrush($dots[$i])
        $g.FillEllipse($b, 28 + ($i * 26), 23, 14, 14)
        $b.Dispose()
    }

    # Centered window title
    $tbBrush = New-Object System.Drawing.SolidBrush($C_MUTED)
    $sz = $g.MeasureString($windowTitle, $FontTitleBar)
    $g.DrawString($windowTitle, $FontTitleBar, $tbBrush, ($W - $sz.Width) / 2, 19)
    $tbBrush.Dispose()

    # Subtle right pill badge inside chrome
    $pillBrush = New-Object System.Drawing.SolidBrush((Col "#123226" 220))
    $pillPath = New-RoundedRectPath ($W - 210) 15 182 32 16
    $g.FillPath($pillBrush, $pillPath)
    $pillPen = New-Object System.Drawing.Pen((Col "#2EE59D" 130), 1.2)
    $g.DrawPath($pillPen, $pillPath)
    $ptBrush = New-Object System.Drawing.SolidBrush($C_MINT)
    $g.DrawString("CGO_ENABLED=0", $FontTitleBar, $ptBrush, ($W - 188), 20)
    $pillBrush.Dispose(); $pillPen.Dispose(); $pillPath.Dispose(); $ptBrush.Dispose()

    return @{ bmp = $bmp; g = $g }
}

function New-Span([string]$t, [System.Drawing.Color]$c, [bool]$b = $false) {
    return [PSCustomObject]@{ T = $t; C = $c; B = $b }
}

# Draws a list of styled spans on a given row: @( @(text, color, bold), ... ) or @( (Sp ...) )
function Draw-TermLine($g, [int]$row, $spans) {
    if ($spans -is [System.Collections.IEnumerable] -and $spans -isnot [string]) {
        if ($spans.Count -gt 0 -and $spans[0] -is [string]) {
            $spans = @( ,$spans )
        }
    } else {
        $spans = @( $spans )
    }
    $x = $PadX
    $y = $PadY + ($row * $LineH)
    foreach ($sp in $spans) {
        if ($sp -is [PSCustomObject]) {
            $txt = $sp.T; $col = $sp.C; $isBold = $sp.B
        } else {
            $txt = [string]$sp[0]
            $col = $sp[1]
            $isBold = ($sp.Count -ge 3 -and $sp[2])
        }
        $font = if ($isBold) { $FontMonoBold } else { $FontMono }
        $br = New-Object System.Drawing.SolidBrush($col)
        $g.DrawString($txt, $font, $br, $x, $y, $SF)
        $br.Dispose()
        $x += ($txt.Length * $CharW)
    }
}

# Helper for Spore particle frames matching internal/ui/spinner.go
function Get-SporeSpinnerSpans([int]$tick) {
    switch ($tick % 6) {
        0 { return @( (New-Span "· " $C_LAV), (New-Span "˚ " $C_GLOW), (New-Span "*  " $C_MINT) ) }
        1 { return @( (New-Span " " $C_MUTED), (New-Span "˚ " $C_GLOW), (New-Span "* " $C_MINT), (New-Span "· " $C_AMBER) ) }
        2 { return @( (New-Span "  " $C_MUTED), (New-Span "* " $C_MINT), (New-Span "· " $C_AMBER), (New-Span "˚" $C_LAV) ) }
        3 { return @( (New-Span "˚  " $C_AMBER), (New-Span "· " $C_LAV), (New-Span "* " $C_GLOW) ) }
        4 { return @( (New-Span "* " $C_GLOW), (New-Span "˚  " $C_LAV), (New-Span "· " $C_MINT) ) }
        5 { return @( (New-Span " " $C_MUTED), (New-Span "· " $C_MINT), (New-Span "* " $C_AMBER), (New-Span "˚ " $C_GLOW) ) }
    }
}

# ─────────────────────────────────────────────────────────────────────────────
# SCENE A: Real Spore TUI Home Screen (frames 1..240)
# ─────────────────────────────────────────────────────────────────────────────
function Render-TUIScreen([string]$outPath, [int]$tick, [bool]$highlightFirst) {
    $c = New-TerminalCanvas "spore v0.1.0  —  interactive TUI"
    $g = $c.g

    # Subtle twinkling spore accents around our real mushroom mascot
    $spA = if (($tick % 4) -lt 2) { $C_LAV } else { $C_GLOW }
    $spB = if (($tick % 4) -lt 2) { $C_AMBER } else { $C_MINT }

    Draw-TermLine $g 1 @( @("  ╭────────────────────────────────────────────────────────────────────────╮", $C_MINT) )
    Draw-TermLine $g 2 @(
        @("  │ ", $C_MINT),
        @("  ·", $spA), @("  ˚", $C_GLOW), @("  *", $C_MINT), @("  ˚", $spB), @("  ·  ", $C_GLOW),
        @("  ", $C_MINT), @("SPORE", $C_GLOW, $true), @("  ·  secure P2P mesh for open source AI       ", $C_CREAM),
        @(" │", $C_MINT)
    )
    Draw-TermLine $g 3 @(
        @("  │ ", $C_MINT),
        @(" ·", $C_GLOW), @("  ▄███████▄", $C_MINT), @("  · ", $spA),
        @("  ──────────────────────────────────────────────────  ", $C_DIM),
        @("│", $C_MINT)
    )
    Draw-TermLine $g 4 @(
        @("  │ ", $C_MINT),
        @("*", $spB), @(" ▄███", $C_MINT), @("▀", $C_CREAM), @("███", $C_MINT), @("▀", $C_CREAM), @("███▄", $C_MINT), @(" *", $C_GLOW),
        @("  Hardware  ", $C_MUTED), @("AMD Radeon RX 7800 XT (15.8 GB VRAM) ...  ", $C_CREAM),
        @("│", $C_MINT)
    )
    Draw-TermLine $g 5 @(
        @("  │ ", $C_MINT),
        @(" ·", $C_MINT), @("▀▀█████████▀▀", $C_EMERALD), @("· ", $C_MINT),
        @("  Library   ", $C_MUTED), @("10 local .gguf (93.84 GB)                 ", $C_CREAM),
        @("│", $C_MINT)
    )
    Draw-TermLine $g 6 @(
        @("  │ ", $C_MINT),
        @("  ˚", $spA), @("  █ ", $C_CREAM), @("• •", $C_GLOW, $true), @(" █", $C_CREAM), @("  ˚  ", $C_GLOW),
        @("  Swarm     ", $C_MUTED), @("up 4.82 GB  ·  cap 5 MB/s  ·  ratio 2.41x ", $C_CREAM),
        @("│", $C_MINT)
    )
    Draw-TermLine $g 7 @(
        @("  │ ", $C_MINT),
        @(" ·", $C_GLOW), @("   ▀█████▀", $C_CREAM), @("   · ", $spA),
        @("  Trust     ", $C_MUTED), @("BEP-52", $C_MINT), @(" · ", $C_MUTED), @("Ed25519", $C_GLOW), @(" · ", $C_MUTED), @("TOFU", $C_LAV), @(" · ", $C_MUTED), @("P2P + HF        ", $C_AMBER),
        @("│", $C_MINT)
    )
    Draw-TermLine $g 8 @(
        @("  │ ", $C_MINT),
        @("  *", $C_MINT), @("   ▀   ▀", $C_MUTED), @("   *  ", $spB),
        @("                                                      ", $C_CREAM),
        @("│", $C_MINT)
    )
    Draw-TermLine $g 9 @( @("  ╰────────────────────────────────────────────────────────────────────────╯", $C_MINT) )

    if ($highlightFirst) {
        $hlBrush = New-Object System.Drawing.SolidBrush((Col "#133B2C" 180))
        $hlPath = New-RoundedRectPath ($PadX + 35) ($PadY + 11 * $LineH - 5) ($W - 140) ($LineH + 8) 8
        $g.FillPath($hlBrush, $hlPath)
        $hlBrush.Dispose(); $hlPath.Dispose()
    }

    Draw-TermLine $g 11 @( @("     [1]   ", $C_MINT, $true), @("Get, Search & Run           ", $C_CREAM, $true), @("search P2P + Hugging Face, paste URL, or run local models", $C_MUTED) )
    Draw-TermLine $g 12 @( @("     [2]   ", $C_MINT, $true), @("Share / Publish Model       ", $C_CREAM, $true), @("LAN, global P2P magnet, or signed release mint", $C_MUTED) )
    Draw-TermLine $g 13 @( @("     [3]   ", $C_MINT, $true), @("Seed My Library             ", $C_CREAM, $true), @("zero-copy LM Studio / Ollama / HF seeding & daemon", $C_MUTED) )
    Draw-TermLine $g 14 @( @("     [4]   ", $C_MINT, $true), @("Settings & Runner           ", $C_CREAM, $true), @("upload cap, LM Studio save bridge, GPU runner & swarms", $C_MUTED) )

    Draw-TermLine $g 16 @( @("    [q]  Quit   ", $C_MUTED), @("·  Tip: run `spore <model>` or `spore serve <model>` from CLI", $C_DIM) )

    $cursor = if (($tick % 4) -lt 2) { "█" } else { " " }
    $typed  = if ($highlightFirst) { "1" } else { "" }
    Draw-TermLine $g 18 @( @("  spore > ", $C_GLOW, $true), @($typed, $C_CREAM, $true), @($cursor, $C_MINT) )

    # Bottom status strip showing real security pillars
    Draw-TermLine $g 21 @( @("  ──────────────────────────────────────────────────────────────────────────", $C_DIM) )
    Draw-TermLine $g 22 @(
        @("  * ", $C_MINT, $true), @("Zero accounts. Zero KYC. ", $C_CREAM),
        @("Ed25519 signed manifests + 5ms GGUF safety scanner.", $C_MUTED)
    )

    $c.bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $c.bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# SCENE B: Real `spore pull` + 0->100% Progress Bar + 5ms GGUF Safety Scan
# ─────────────────────────────────────────────────────────────────────────────
function Render-PullScreen([string]$outPath, [double]$pct, [int]$tick, [int]$stage) {
    $c = New-TerminalCanvas "spore pull unsloth/Qwen3-8B-GGUF:Q6_K"
    $g = $c.g

    Draw-TermLine $g 1 @( @("  $ ", $C_MUTED), @("spore pull unsloth/Qwen3-8B-GGUF:Q6_K", $C_CREAM, $true) )
    Draw-TermLine $g 3 @( @("  [spore] ", $C_MUTED), @("Ed25519 signature verified ", $C_MINT, $true), @("(model=unsloth/Qwen3-8B-GGUF pubkey=7fK9m2Qx4pL8...)", $C_MUTED) )
    Draw-TermLine $g 4 @( @("  [spore] ", $C_MUTED), @("TOFU keyring pinned ", $C_LAV), @("-> ~/.spore/trusted_keys.json  ·  2 community attestations", $C_MUTED) )
    Draw-TermLine $g 5 @( @("  [spore] ", $C_MUTED), @("selected quant Q6_K ", $C_GLOW, $true), @("(1 file, 6.73 GB)  ·  BEP-52 hybrid swarm + WebSeed", $C_MUTED) )

    # Build real 28-block bioluminescent progress bar
    $barW = 28
    $filled = [int][math]::Floor(($pct / 100.0) * $barW)
    if ($filled -gt $barW) { $filled = $barW }
    $barSpans = @()
    if ($pct -lt 100.0) {
        $barSpans += (New-Span "  " $C_MUTED)
        $barSpans += Get-SporeSpinnerSpans $tick
        $barSpans += (New-Span " " $C_MUTED)
    } else {
        $barSpans += (New-Span "  *  " $C_MINT $true)
    }
    $barSpans += (New-Span "[" $C_DIM)
    if ($filled -gt 0) {
        if ($filled -lt $barW) {
            if ($filled -gt 1) {
                $barSpans += (New-Span ("█" * ($filled - 1)) $C_MINT)
            }
            $barSpans += (New-Span "▓" $C_GLOW)
        } else {
            $barSpans += (New-Span ("█" * $barW) $C_MINT)
        }
    }
    if ($filled -lt $barW) {
        $barSpans += (New-Span ("░" * ($barW - $filled)) $C_DIM)
    }
    $barSpans += (New-Span "] " $C_DIM)

    $doneGB = 6.73 * ($pct / 100.0)
    $downSpeed = if ($pct -lt 100.0) { 104.2 + [math]::Sin($tick * 0.6) * 16.5 } else { 118.4 }
    $peers = if ($pct -lt 25) { 4 } elseif ($pct -lt 60) { 7 } else { 11 }
    $pctStr = ("{0,5:F1}%" -f $pct)
    $gbStr  = ("({0:F2} / 6.73 GB)" -f $doneGB)
    $spdStr = ("↓ {0:F1} MB/s" -f $downSpeed)

    if ($pct -lt 100.0) {
        $barSpans += @(
            (New-Span ($pctStr + " ") $C_MINT $true),
            (New-Span ($gbStr + " · ") $C_CREAM),
            (New-Span $spdStr $C_GLOW $true),
            (New-Span " · " $C_MUTED),
            (New-Span "↑ 5.0 MB/s" $C_MINT),
            (New-Span " · $peers peers" $C_MUTED)
        )
    } else {
        $barSpans += @(
            (New-Span "100.0%  " $C_MINT $true),
            (New-Span "download complete & BEP-52 Merkle pieces verified." $C_CREAM)
        )
    }
    Draw-TermLine $g 7 $barSpans

    if ($stage -ge 1) {
        Draw-TermLine $g 9 @( @("  *  ", $C_MINT, $true), @("SHA-256 verified: ", $C_CREAM), @("Qwen3-8B-Q6_K.gguf", $C_GLOW) )
    }
    if ($stage -ge 2) {
        Draw-TermLine $g 10 @(
            @("  *  ", $C_MINT, $true),
            @("GGUF safety scan: ", $C_CREAM, $true),
            @("CLEAN ", $C_MINT, $true),
            @("(arch=qwen3 · chat_template inspected · 0 suspicious patterns)", $C_MUTED)
        )
    }
    if ($stage -ge 3) {
        Draw-TermLine $g 12 @(
            @("  *  ", $C_MINT, $true),
            @("auto-decentralized: ", $C_GLOW, $true),
            @("now seeding Qwen3-8B-Q6_K.gguf to the P2P mesh ", $C_CREAM),
            @("(cap: 5 MB/s)", $C_MUTED)
        )
        Draw-TermLine $g 14 @( @("  Primary GGUF -> ", $C_MUTED), @("C:\Users\dev\.lmstudio\models\spore\Qwen3-8B-Q6_K.gguf", $C_CREAM) )

        # Subtle trust card summary
        Draw-TermLine $g 17 @( @("  ╭────────────────────────────────────────────────────────────────────────╮", $C_DIM) )
        Draw-TermLine $g 18 @( @("  │  ", $C_DIM), @("5-LAYER CRYPTOGRAPHIC TRUST", $C_GLOW, $true), @("                                           │", $C_DIM) )
        Draw-TermLine $g 19 @( @("  │  ", $C_DIM), @("✓ BEP-52 Per-Block SHA-256", $C_MINT), @("   ✓ Ed25519 + TOFU", $C_GLOW), @("   ✓ GGUF SSTI Scan     ", $C_LAV), @(" │", $C_DIM) )
        Draw-TermLine $g 20 @( @("  │  ", $C_DIM), @("✓ Community Attestations  ", $C_AMBER), @("   ✓ Multi-Mirror + BEP-44 DHT Fallback    ", $C_CREAM), @(" │", $C_DIM) )
        Draw-TermLine $g 21 @( @("  ╰────────────────────────────────────────────────────────────────────────╯", $C_DIM) )
    }

    $c.bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $c.bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# SCENE C: Real `spore share` (LAN + Global) & `spore serve` Harness Handoff
# ─────────────────────────────────────────────────────────────────────────────
function Render-ShareServeScreen([string]$outPath, [int]$tick, [bool]$showServe) {
    $c = New-TerminalCanvas "spore share --global  +  spore serve"
    $g = $c.g

    Draw-TermLine $g 1 @( @("  $ ", $C_MUTED), @("spore share --global ./Qwen3-8B-Q6_K.gguf", $C_CREAM, $true) )
    Draw-TermLine $g 3 @( @("  ╭──────────────────────────────────────────────────────────────────╮", $C_MINT) )
    Draw-TermLine $g 4 @( @("  │  ", $C_MINT), @("* SPORE GLOBAL P2P SHARE (INTERNET + LAN)                     ", $C_GLOW, $true), @("  │", $C_MINT) )
    Draw-TermLine $g 5 @( @("  │    ", $C_MINT), @("Qwen3-8B-Q6_K.gguf (6.73 GB)                                 ", $C_CREAM), @(" │", $C_MINT) )
    Draw-TermLine $g 6 @( @("  ├──────────────────────────────────────────────────────────────────┤", $C_MINT) )
    Draw-TermLine $g 7 @( @("  │  ", $C_MINT), @("On another machine on your LAN, run:                          ", $C_MUTED), @("  │", $C_MINT) )
    Draw-TermLine $g 8 @( @("  │    ", $C_MINT), @("spore pull http://192.168.1.42:7881                          ", $C_CREAM, $true), @(" │", $C_MINT) )
    Draw-TermLine $g 9 @( @("  │    ", $C_MINT), @("spore chat http://192.168.1.42:7881                          ", $C_GLOW), @(" │", $C_MINT) )
    Draw-TermLine $g 10 @( @("  ╰──────────────────────────────────────────────────────────────────╯", $C_MINT) )

    $upRate = 164.2 + [math]::Sin($tick * 0.5) * 22.8
    $upGB   = 2.14 + ($tick * 0.08)
    $seedSpans = @( (New-Span "  " $C_MUTED) )
    $seedSpans += Get-SporeSpinnerSpans $tick
    $seedSpans += @(
        (New-Span " seeding " $C_MINT $true),
        (New-Span "· " $C_MUTED),
        (New-Span ("↑ {0:F1} MB/s" -f $upRate) $C_GLOW $true),
        (New-Span " · uploaded " $C_MUTED),
        (New-Span ("{0:F2} GB" -f $upGB) $C_CREAM),
        (New-Span " · peers: 4  (LAN gigabit + DHT)" $C_MUTED)
    )
    Draw-TermLine $g 12 $seedSpans

    if ($showServe) {
        Draw-TermLine $g 15 @( @("  $ ", $C_MUTED), @("spore serve Qwen3-8B-Q6_K.gguf", $C_CREAM, $true) )
        Draw-TermLine $g 17 @( @("  ╭──────────────────────────────────────────────────────────────────╮", $C_MINT) )
        Draw-TermLine $g 18 @( @("  │  ", $C_MINT), @("* SPORE SERVE", $C_GLOW, $true), @("  Qwen3-8B-Q6_K.gguf                       ", $C_CREAM), @("[Auto] ", $C_LAV), @(" │", $C_MINT) )
        Draw-TermLine $g 19 @( @("  │  ", $C_MINT), @("Device   : Vulkan (AMD Radeon RX 7800 XT) · ctx 16384 · fa on ", $C_MUTED), @("  │", $C_MINT) )
        Draw-TermLine $g 20 @( @("  │  ", $C_MINT), @("OpenAI   : http://127.0.0.1:11435/v1  (api key: none)         ", $C_CREAM), @("  │", $C_MINT) )
        Draw-TermLine $g 21 @( @("  ├──────────────────────────────────────────────────────────────────┤", $C_MINT) )
        Draw-TermLine $g 22 @( @("  │  ", $C_MINT), @("Connect Pi, Cursor, Claude Code, Codex, Open WebUI, LM Studio:", $C_MUTED), @("  │", $C_MINT) )
        Draw-TermLine $g 23 @( @("  │    ", $C_MINT), @("OPENAI_BASE_URL=http://127.0.0.1:11435/v1                    ", $C_GLOW, $true), @(" │", $C_MINT) )
        Draw-TermLine $g 24 @( @("  ╰──────────────────────────────────────────────────────────────────╯", $C_MINT) )
    }

    $c.bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $c.bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# Transparent 1920x1080 RGBA HUD Typography Plates (Crisp Apple/Linear look)
# ─────────────────────────────────────────────────────────────────────────────
function Render-HudCenter([string]$outPath, [string]$eyebrow, [string]$headline1, [string]$headline2, [string]$subtext, [string]$cmdBox) {
    $bmp = New-Object System.Drawing.Bitmap(1920, 1080, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
    $g.Clear([System.Drawing.Color]::Transparent)

    # Soft radial dark vignette behind centered hero text so headlines pop cleanly over 3D mesh
    $vigPath = New-Object System.Drawing.Drawing2D.GraphicsPath
    $vigPath.AddEllipse(140, 120, 1640, 820)
    $vigBrush = New-Object System.Drawing.Drawing2D.PathGradientBrush($vigPath)
    $vigBrush.CenterColor = Col "#030A07" 232
    $vigBrush.SurroundColors = @((Col "#030A07" 0))
    $g.FillPath($vigBrush, $vigPath)
    $vigBrush.Dispose(); $vigPath.Dispose()

    $centerFmt = New-Object System.Drawing.StringFormat
    $centerFmt.Alignment = [System.Drawing.StringAlignment]::Center

    if ($eyebrow) {
        $ebBrush = New-Object System.Drawing.SolidBrush($C_MINT)
        $g.DrawString($eyebrow, $FontBadge, $ebBrush, 960, 290, $centerFmt)
        $ebBrush.Dispose()
    }

    # Soft dark shadow + luminous white/cream headline
    $shadBrush = New-Object System.Drawing.SolidBrush((Col "#000000" 160))
    $mainBrush = New-Object System.Drawing.SolidBrush($C_CREAM)
    $glowBrush = New-Object System.Drawing.SolidBrush($C_MINT)

    $g.DrawString($headline1, $FontHeroBig, $shadBrush, 963, 348, $centerFmt)
    $g.DrawString($headline1, $FontHeroBig, $mainBrush, 960, 345, $centerFmt)

    if ($headline2) {
        $g.DrawString($headline2, $FontHeroBig, $shadBrush, 963, 443, $centerFmt)
        $g.DrawString($headline2, $FontHeroBig, $glowBrush, 960, 440, $centerFmt)
    }

    if ($subtext) {
        $subY = if ($headline2) { 575 } else { 470 }
        $subBrush = New-Object System.Drawing.SolidBrush($C_MUTED)
        $g.DrawString($subtext, $FontHeroSub, $subBrush, 960, $subY, $centerFmt)
        $subBrush.Dispose()
    }

    if ($cmdBox) {
        $cmdSz = $g.MeasureString($cmdBox, $FontCTA)
        $boxW = [math]::Max(1180, [math]::Min(1660, $cmdSz.Width + 100))
        $boxH = 74
        $bx = (1920 - $boxW) / 2
        $by = 665
        $bp = New-RoundedRectPath $bx $by $boxW $boxH 16
        $bgB = New-Object System.Drawing.SolidBrush((Col "#081712" 235))
        $pen = New-Object System.Drawing.Pen($C_MINT, 2.2)
        $g.FillPath($bgB, $bp)
        $g.DrawPath($pen, $bp)
        $cmdBrush = New-Object System.Drawing.SolidBrush($C_GLOW)
        $g.DrawString($cmdBox, $FontCTA, $cmdBrush, 960, ($by + 22), $centerFmt)
        $bp.Dispose(); $bgB.Dispose(); $pen.Dispose(); $cmdBrush.Dispose()

        $urlBrush = New-Object System.Drawing.SolidBrush($C_CREAM)
        $g.DrawString("github.com/Ahkeylay/spore   ·   Single 15 MB binary   ·   MIT", $FontBadge, $urlBrush, 960, 775, $centerFmt)
        $urlBrush.Dispose()
    }

    $shadBrush.Dispose(); $mainBrush.Dispose(); $glowBrush.Dispose()
    $bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $bmp.Dispose()
}

function Render-HudTopBadge([string]$outPath, [string]$pillText, [string]$subLine) {
    $bmp = New-Object System.Drawing.Bitmap(1920, 1080, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
    $g.Clear([System.Drawing.Color]::Transparent)

    $centerFmt = New-Object System.Drawing.StringFormat
    $centerFmt.Alignment = [System.Drawing.StringAlignment]::Center

    $sz = $g.MeasureString($pillText, $FontBadge)
    $pw = [math]::Max(360, $sz.Width + 68)
    $px = (1920 - $pw) / 2
    $py = 36
    $pp = New-RoundedRectPath $px $py $pw 46 23
    $bg = New-Object System.Drawing.SolidBrush((Col "#081812" 225))
    $pn = New-Object System.Drawing.Pen((Col "#2EE59D" 210), 1.8)
    $g.FillPath($bg, $pp)
    $g.DrawPath($pn, $pp)
    $tb = New-Object System.Drawing.SolidBrush($C_MINT)
    $g.DrawString($pillText, $FontBadge, $tb, 960, ($py + 8), $centerFmt)
    $pp.Dispose(); $bg.Dispose(); $pn.Dispose(); $tb.Dispose()

    if ($subLine) {
        $sb = New-Object System.Drawing.SolidBrush($C_CREAM)
        $g.DrawString($subLine, $FontHeroSub, $sb, 960, 978, $centerFmt)
        $sb.Dispose()
    }

    $bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $bmp.Dispose()
}

Write-Host "[1/2] Rendering HUD typography plates..." -ForegroundColor Cyan
Render-HudCenter (Join-Path $HudDir "hud_hook.png") `
    "OPEN WEIGHTS ARE UNDER PRESSURE" `
    "OPEN AI SHOULDN'T" `
    "REQUIRE KYC." `
    "No central chokepoint.  No silent takedowns.  Verified by math." `
    ""

Render-HudTopBadge (Join-Path $HudDir "hud_badge_tui.png") `
    "*  MEET SPORE v0.1.0" `
    "Secure P2P mesh for open source AI — 1 binary, zero dependencies"

Render-HudTopBadge (Join-Path $HudDir "hud_badge_pull.png") `
    "*  VERIFIED BY MATH, NOT GATEKEEPERS" `
    "BEP-52 Merkle trees  ·  Ed25519 + TOFU  ·  5ms GGUF safety scan"

Render-HudTopBadge (Join-Path $HudDir "hud_badge_share.png") `
    "*  GIGABIT P2P SHARE  +  ANY HARNESS" `
    "Share PC-to-Mac or globally  ·  Plug straight into LM Studio, Pi, Cursor & Open WebUI"

Render-HudCenter (Join-Path $HudDir "hud_finale.png") `
    "SECURE P2P MESH FOR OPEN SOURCE AI" `
    "SPORE" `
    "v0.1.0" `
    "Windows  ·  macOS  ·  Linux  ·  Zero Accounts  ·  Open Source" `
    "irm https://raw.githubusercontent.com/Ahkeylay/spore/main/scripts/install.ps1 | iex"

Write-Host "[2/2] Rendering 600-frame animated 2K terminal sequence..." -ForegroundColor Cyan

# Pre-render the 8 distinct TUI animation states (4 normal ticks + 4 highlighted ticks) once (~1.5s total!)
$tuiCache = @{}
for ($t = 0; $t -lt 4; $t++) {
    $pNorm = Join-Path $FramesDir ("_tui_n_{0}.png" -f $t)
    $pHigh = Join-Path $FramesDir ("_tui_h_{0}.png" -f $t)
    Render-TUIScreen $pNorm $t $false
    Render-TUIScreen $pHigh $t $true
    $tuiCache["n_$t"] = $pNorm
    $tuiCache["h_$t"] = $pHigh
}
Write-Host "  [ok] Scene A (Real Spore TUI) cached" -ForegroundColor DarkGray

for ($f = 1; $f -le 240; $f++) {
    $dst = Join-Path $FramesDir ("screen_{0:D4}.png" -f $f)
    $t = ([int]($f / 6)) % 4
    $key = if ($f -ge 208) { "h_$t" } else { "n_$t" }
    [System.IO.File]::Copy($tuiCache[$key], $dst, $true)
}
Remove-Item -Force (Join-Path $FramesDir "_tui_*.png") -ErrorAction SilentlyContinue
Write-Host "  [ok] Scene A copied 240 frames" -ForegroundColor DarkGray

# Scene B (Frames 241..390): smooth 0% -> 100% Spore progress bar + 5ms GGUF safety scan!
$stageFiles = @{}
for ($st = 1; $st -le 3; $st++) {
    $ps = Join-Path $FramesDir ("_pull_stage_{0}.png" -f $st)
    Render-PullScreen $ps 100.0 0 $st
    $stageFiles[$st] = $ps
}
Write-Host "  [ok] Scene B stages rendered" -ForegroundColor DarkGray
for ($f = 241; $f -le 390; $f++) {
    $dst = Join-Path $FramesDir ("screen_{0:D4}.png" -f $f)
    $rel = $f - 240
    if ($rel -le 96) {
        if ((($rel - 1) % 3) -eq 0) {
            $u = $rel / 96.0
            $pct = 100.0 * (1.0 - [math]::Pow(1.0 - $u, 1.35))
            if ($pct -gt 99.6) { $pct = 99.6 }
            $tick = [int]($rel / 3)
            Render-PullScreen $dst $pct $tick 0
            $lastPull = $dst
        } else {
            [System.IO.File]::Copy($lastPull, $dst, $true)
        }
    } elseif ($rel -lt 108) {
        [System.IO.File]::Copy($stageFiles[1], $dst, $true)
    } elseif ($rel -lt 122) {
        [System.IO.File]::Copy($stageFiles[2], $dst, $true)
    } else {
        [System.IO.File]::Copy($stageFiles[3], $dst, $true)
    }
}
Remove-Item -Force (Join-Path $FramesDir "_pull_stage_*.png") -ErrorAction SilentlyContinue
Write-Host "  [ok] Scene B (0->100% pull + GGUF safety scan) rendered" -ForegroundColor DarkGray

# Scene C (Frames 391..600): live animated drifting-spores `spore share` + `spore serve`!
for ($f = 391; $f -le 600; $f++) {
    $dst = Join-Path $FramesDir ("screen_{0:D4}.png" -f $f)
    $rel = $f - 390
    if ($f -gt 545) {
        [System.IO.File]::Copy($lastShare, $dst, $true)
        continue
    }
    if ((($rel - 1) % 4) -eq 0) {
        $tick = [int]($rel / 4)
        $showServe = ($rel -ge 44)
        Render-ShareServeScreen $dst $tick $showServe
        $lastShare = $dst
    } else {
        [System.IO.File]::Copy($lastShare, $dst, $true)
    }
}
Write-Host "  [ok] Scene C (Live share + serve) rendered" -ForegroundColor DarkGray

Write-Host "Done! Generated 600 2K frames + 5 HUD plates in $MediaDir" -ForegroundColor Green
