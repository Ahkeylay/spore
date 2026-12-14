#Requires -Version 5.1
<#
.SYNOPSIS
    Generates crisp 2K authentic Spore TUI/CLI screen sequences (1350 frames / 45s @ 30fps)
    and transparent 1920x1080 RGBA HUD plates for the Blender 5.2 launch film.
#>
param(
    [string]$RepoURL = "github.com/Ahkeylay/spore"
)
$ErrorActionPreference = "Stop"

Add-Type -AssemblyName System.Drawing

$MediaDir  = $PSScriptRoot
$FramesDir = Join-Path $MediaDir "frames"
$HudDir    = Join-Path $MediaDir "hud"
New-Item -ItemType Directory -Force -Path $FramesDir, $HudDir | Out-Null
# Clean stale frames from shorter cuts
Get-ChildItem $FramesDir -Filter "screen_*.png" -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
Get-ChildItem $HudDir -Filter "hud_*.png" -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue

# Spore bioluminescent forest palette
function Col([string]$hex, [int]$alpha = 255) {
    $c = [System.Drawing.ColorTranslator]::FromHtml($hex)
    return [System.Drawing.Color]::FromArgb($alpha, $c.R, $c.G, $c.B)
}

$C_BG       = Col "#060E0B"
$C_CHROME   = Col "#0B1914"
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

# Crisp editorial & monospace typography
$FontMono     = New-Object System.Drawing.Font("Cascadia Mono", 25, [System.Drawing.FontStyle]::Regular, [System.Drawing.GraphicsUnit]::Pixel)
$FontMonoBold = New-Object System.Drawing.Font("Cascadia Mono", 25, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
$FontTitleBar = New-Object System.Drawing.Font("Segoe UI Semibold", 18, [System.Drawing.FontStyle]::Regular, [System.Drawing.GraphicsUnit]::Pixel)
$FontHeroBig  = New-Object System.Drawing.Font("Segoe UI", 76, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
$FontLogoBig  = New-Object System.Drawing.Font("Segoe UI", 104, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
$FontHeroSub  = New-Object System.Drawing.Font("Segoe UI Semibold", 32, [System.Drawing.FontStyle]::Regular, [System.Drawing.GraphicsUnit]::Pixel)
$FontCaption  = New-Object System.Drawing.Font("Segoe UI Semibold", 29, [System.Drawing.FontStyle]::Regular, [System.Drawing.GraphicsUnit]::Pixel)
$FontBadge    = New-Object System.Drawing.Font("Segoe UI", 23, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
$FontCTA      = New-Object System.Drawing.Font("Cascadia Mono", 28, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)

$SF = [System.Drawing.StringFormat]::GenericTypographic.Clone()
$SF.FormatFlags = $SF.FormatFlags -bor [System.Drawing.StringFormatFlags]::MeasureTrailingSpaces

$W = 1680
$H = 980
$_tmpBmp = New-Object System.Drawing.Bitmap(64, 64)
$_tmpG = [System.Drawing.Graphics]::FromImage($_tmpBmp)
$CharW = $_tmpG.MeasureString("MMMMMMMMMM", $FontMono, 0, $SF).Width / 10.0
$_tmpG.Dispose(); $_tmpBmp.Dispose()
$LineH = 36.0
$PadX  = 64.0
$PadY  = 86.0

function New-Span([string]$t, [System.Drawing.Color]$c, [bool]$b = $false) {
    return [PSCustomObject]@{ T = $t; C = $c; B = $b }
}

function New-TerminalCanvas([string]$windowTitle) {
    $bmp = New-Object System.Drawing.Bitmap($W, $H, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
    $g.Clear($C_BG)

    $glowBrush = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
        (New-Object System.Drawing.Rectangle(0, 0, $W, $H)),
        (Col "#113327" 115),
        (Col "#040A08" 0),
        45.0
    )
    $g.FillRectangle($glowBrush, 0, 0, $W, $H)
    $glowBrush.Dispose()

    # Window chrome bar
    $chromeBrush = New-Object System.Drawing.SolidBrush($C_CHROME)
    $g.FillRectangle($chromeBrush, 0, 0, $W, 60)
    $chromeBrush.Dispose()

    $divPen = New-Object System.Drawing.Pen((Col "#1B4636" 220), 2)
    $g.DrawLine($divPen, 0, 60, $W, 60)
    $divPen.Dispose()

    # Bioluminescent Spore dots (mint, cyan, lavender)
    $dots = @($C_MINT, $C_GLOW, $C_LAV)
    for ($i = 0; $i -lt 3; $i++) {
        $b = New-Object System.Drawing.SolidBrush($dots[$i])
        $g.FillEllipse($b, 28 + ($i * 26), 22, 14, 14)
        $b.Dispose()
    }

    $tbBrush = New-Object System.Drawing.SolidBrush($C_MUTED)
    $sz = $g.MeasureString($windowTitle, $FontTitleBar)
    $g.DrawString($windowTitle, $FontTitleBar, $tbBrush, ($W - $sz.Width) / 2, 18)
    $tbBrush.Dispose()

    $pillBrush = New-Object System.Drawing.SolidBrush((Col "#123226" 220))
    $pillPath = New-RoundedRectPath ($W - 196) 14 168 32 16
    $g.FillPath($pillBrush, $pillPath)
    $pillPen = New-Object System.Drawing.Pen((Col "#2EE59D" 130), 1.2)
    $g.DrawPath($pillPen, $pillPath)
    $ptBrush = New-Object System.Drawing.SolidBrush($C_MINT)
    $g.DrawString("SINGLE BINARY", $FontTitleBar, $ptBrush, ($W - 175), 19)
    $pillBrush.Dispose(); $pillPen.Dispose(); $pillPath.Dispose(); $ptBrush.Dispose()

    return @{ bmp = $bmp; g = $g }
}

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

# Mathematically exact box drawing helpers so every right border aligns to the sub-pixel!
function Draw-BoxTop($g, [int]$row, [int]$innerW, [System.Drawing.Color]$col) {
    Draw-TermLine $g $row @( (New-Span ("  ╭" + ("─" * $innerW) + "╮") $col) )
}
function Draw-BoxMid($g, [int]$row, [int]$innerW, [System.Drawing.Color]$col) {
    Draw-TermLine $g $row @( (New-Span ("  ├" + ("─" * $innerW) + "┤") $col) )
}
function Draw-BoxBot($g, [int]$row, [int]$innerW, [System.Drawing.Color]$col) {
    Draw-TermLine $g $row @( (New-Span ("  ╰" + ("─" * $innerW) + "╯") $col) )
}
function Draw-BoxRow($g, [int]$row, [int]$innerW, [System.Drawing.Color]$borderCol, $contentSpans) {
    $y = $PadY + ($row * $LineH)
    $brBorder = New-Object System.Drawing.SolidBrush($borderCol)
    # Left border at col 2
    $g.DrawString("│", $FontMono, $brBorder, ($PadX + 2 * $CharW), $y, $SF)
    # Content starts at col 3
    $x = $PadX + 3 * $CharW
    foreach ($sp in $contentSpans) {
        $font = if ($sp.B) { $FontMonoBold } else { $FontMono }
        $br = New-Object System.Drawing.SolidBrush($sp.C)
        $g.DrawString($sp.T, $font, $br, $x, $y, $SF)
        $br.Dispose()
        $x += ($sp.T.Length * $CharW)
    }
    # Right border locked at exact column (3 + innerW)
    $g.DrawString("│", $FontMono, $brBorder, ($PadX + (3 + $innerW) * $CharW), $y, $SF)
    $brBorder.Dispose()
}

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
# ACT 2A: Real Spore TUI Home Screen (no version number!)
# ─────────────────────────────────────────────────────────────────────────────
function Render-TUIHome([string]$outPath, [int]$tick, [bool]$highlightFirst) {
    $c = New-TerminalCanvas "spore  —  interactive TUI"
    $g = $c.g

    $spA = if (($tick % 4) -lt 2) { $C_LAV } else { $C_GLOW }
    $spB = if (($tick % 4) -lt 2) { $C_AMBER } else { $C_MINT }

    $bw = 86
    Draw-BoxTop $g 1 $bw $C_MINT
    Draw-BoxRow $g 2 $bw $C_MINT @(
        (New-Span "   ·" $spA), (New-Span "  ˚" $C_GLOW), (New-Span "  *" $C_MINT), (New-Span "  ˚" $spB), (New-Span "  ·  " $C_GLOW),
        (New-Span "   SPORE" $C_GLOW $true), (New-Span "  ·  secure P2P mesh for open source AI" $C_CREAM)
    )
    Draw-BoxRow $g 3 $bw $C_MINT @(
        (New-Span "  ·" $C_GLOW), (New-Span "  ▄███████▄" $C_MINT), (New-Span "  · " $spA),
        (New-Span "   ──────────────────────────────────────────────────────────" $C_DIM)
    )
    Draw-BoxRow $g 4 $bw $C_MINT @(
        (New-Span " *" $spB), (New-Span " ▄███" $C_MINT), (New-Span "▀" $C_CREAM), (New-Span "███" $C_MINT), (New-Span "▀" $C_CREAM), (New-Span "███▄" $C_MINT), (New-Span " *" $C_GLOW),
        (New-Span "   Hardware  " $C_MUTED), (New-Span "AMD Radeon RX 7800 XT (15.8 GB VRAM) · 31 GB RAM" $C_CREAM)
    )
    Draw-BoxRow $g 5 $bw $C_MINT @(
        (New-Span "  ·" $C_MINT), (New-Span "▀▀█████████▀▀" $C_EMERALD), (New-Span "· " $C_MINT),
        (New-Span "   Library   " $C_MUTED), (New-Span "10 local .gguf (93.84 GB) · LM Studio synced" $C_CREAM)
    )
    Draw-BoxRow $g 6 $bw $C_MINT @(
        (New-Span "   ˚" $spA), (New-Span "  █ " $C_CREAM), (New-Span "• •" $C_GLOW $true), (New-Span " █" $C_CREAM), (New-Span "  ˚  " $C_GLOW),
        (New-Span "   Swarm     " $C_MUTED), (New-Span "up 4.82 GB  ·  cap 5 MB/s  ·  ratio 2.41x" $C_CREAM)
    )
    Draw-BoxRow $g 7 $bw $C_MINT @(
        (New-Span "  ·" $C_GLOW), (New-Span "   ▀█████▀" $C_CREAM), (New-Span "   · " $spA),
        (New-Span "   Trust     " $C_MUTED), (New-Span "BEP-52" $C_MINT), (New-Span " · " $C_MUTED), (New-Span "Ed25519" $C_GLOW), (New-Span " · " $C_MUTED), (New-Span "TOFU" $C_LAV), (New-Span " · " $C_MUTED), (New-Span "5ms GGUF Scan" $C_AMBER)
    )
    Draw-BoxRow $g 8 $bw $C_MINT @(
        (New-Span "   *" $C_MINT), (New-Span "   ▀   ▀" $C_MUTED), (New-Span "   *  " $spB)
    )
    Draw-BoxBot $g 9 $bw $C_MINT

    if ($highlightFirst) {
        $hlBrush = New-Object System.Drawing.SolidBrush((Col "#133B2C" 190))
        $hlPath = New-RoundedRectPath ($PadX + 35) ($PadY + 11 * $LineH - 5) ($W - 140) ($LineH + 8) 8
        $g.FillPath($hlBrush, $hlPath)
        $hlBrush.Dispose(); $hlPath.Dispose()
    }

    Draw-TermLine $g 11 @( (New-Span "     [1]   " $C_MINT $true), (New-Span "Get, Search & Run        " $C_CREAM $true), (New-Span "search P2P + HF, choose quant, pick folder, chat or serve" $C_MUTED) )
    Draw-TermLine $g 12 @( (New-Span "     [2]   " $C_MINT $true), (New-Span "Share / Publish Model    " $C_CREAM $true), (New-Span "gigabit LAN, global P2P magnet, or Ed25519 signed release" $C_MUTED) )
    Draw-TermLine $g 13 @( (New-Span "     [3]   " $C_MINT $true), (New-Span "Seed My Library          " $C_CREAM $true), (New-Span "zero-copy LM Studio / Ollama seeding & background daemon" $C_MUTED) )
    Draw-TermLine $g 14 @( (New-Span "     [4]   " $C_MINT $true), (New-Span "Settings & Runner        " $C_CREAM $true), (New-Span "upload MB/s cap, save folder, GPU backend & mirror list" $C_MUTED) )

    Draw-TermLine $g 16 @( (New-Span "    [q]  Quit   " $C_MUTED), (New-Span "·  CLI ready: 'spore <model>'  or  'spore serve <model>'" $C_DIM) )

    $cursor = if (($tick % 4) -lt 2) { "█" } else { " " }
    $typed  = if ($highlightFirst) { "1" } else { "" }
    Draw-TermLine $g 18 @( (New-Span "  spore > " $C_GLOW $true), (New-Span $typed $C_CREAM $true), (New-Span $cursor $C_MINT) )

    Draw-TermLine $g 21 @( (New-Span ("  " + ("─" * 88)) $C_DIM) )
    Draw-TermLine $g 22 @(
        (New-Span "  * " $C_MINT $true), (New-Span "Zero accounts. Zero Docker. " $C_CREAM),
        (New-Span "Pull from P2P mesh, Hugging Face, OpenFace, or local peers." $C_MUTED)
    )

    $c.bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $c.bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# ACT 2B: Real Quantization Picker + First-Time Save Folder Selector
# ─────────────────────────────────────────────────────────────────────────────
function Render-QuantPicker([string]$outPath, [int]$selectedIdx) {
    $c = New-TerminalCanvas "spore  —  choose quantization & save location"
    $g = $c.g

    $bw = 86
    Draw-BoxTop $g 1 $bw $C_MINT
    Draw-BoxRow $g 2 $bw $C_MINT @(
        (New-Span "  * SELECTED MODEL  " $C_GLOW $true),
        (New-Span "unsloth/Qwen3-8B-GGUF" $C_CREAM $true),
        (New-Span "   (11 P2P seeders · HF fallback)" $C_MINT)
    )
    Draw-BoxRow $g 3 $bw $C_MINT @(
        (New-Span "    GPU Detected : " $C_MUTED),
        (New-Span "AMD Radeon RX 7800 XT (15.8 GB VRAM)" $C_CREAM),
        (New-Span "  ·  Save Dir: " $C_MUTED),
        (New-Span "LM Studio" $C_AMBER $true)
    )
    Draw-BoxBot $g 4 $bw $C_MINT

    Draw-TermLine $g 6 @( (New-Span "  Choose quantization " $C_CREAM $true), (New-Span "(pick Auto for instant setup, or your preferred max-quality quant):" $C_MUTED) )
    Draw-TermLine $g 8 @( (New-Span "       QUANT        SIZE       ~VRAM     FIT              SPEED        SAFE CTX" $C_DIM $true) )

    $rows = @(
        @{ k="[0]"; q="Auto (Q6_K)  "; sz="6.73 GB  "; vr="7.7 GB  "; fit="✓ fits GPU     "; fc=$C_MINT;  spd="~94 tok/s    "; ctx="32K" },
        @{ k="[1]"; q="Q8_0         "; sz="8.71 GB  "; vr="10.0 GB "; fit="✓ fits GPU     "; fc=$C_MINT;  spd="~76 tok/s    "; ctx="16K" },
        @{ k="[2]"; q="Q6_K         "; sz="6.73 GB  "; vr="7.7 GB  "; fit="✓ fits GPU     "; fc=$C_MINT;  spd="~94 tok/s    "; ctx="32K" },
        @{ k="[3]"; q="Q4_K_M       "; sz="5.03 GB  "; vr="5.8 GB  "; fit="✓ fits GPU     "; fc=$C_MINT;  spd="~122 tok/s   "; ctx="32K" },
        @{ k="[4]"; q="BF16 (full)  "; sz="16.38 GB "; vr="18.8 GB "; fit="~ CPU offload  "; fc=$C_AMBER; spd="~19 tok/s    "; ctx="8K"  }
    )

    for ($i = 0; $i -lt $rows.Count; $i++) {
        $r = $rows[$i]
        $rowY = 9 + $i
        if ($i -eq $selectedIdx) {
            $hlBrush = New-Object System.Drawing.SolidBrush((Col "#133B2C" 205))
            $hlPath = New-RoundedRectPath ($PadX + 35) ($PadY + $rowY * $LineH - 5) ($W - 140) ($LineH + 6) 8
            $g.FillPath($hlBrush, $hlPath)
            $hlBrush.Dispose(); $hlPath.Dispose()
        }
        $prefix = if ($i -eq $selectedIdx) { "  ▸ " } else { "    " }
        Draw-TermLine $g $rowY @(
            (New-Span $prefix $C_GLOW $true),
            (New-Span ($r.k + " ") $C_MINT $true),
            (New-Span $r.q $C_CREAM ($i -eq $selectedIdx)),
            (New-Span $r.sz $C_MUTED),
            (New-Span $r.vr $C_MUTED),
            (New-Span $r.fit $r.fc $true),
            (New-Span $r.spd $C_GLOW),
            (New-Span $r.ctx $C_LAV)
        )
    }

    Draw-BoxTop $g 16 $bw $C_DIM
    Draw-BoxRow $g 17 $bw $C_DIM @(
        (New-Span "  SAVE LOCATION  " $C_AMBER $true),
        (New-Span "[1] Spore default   " $C_MUTED),
        (New-Span "[2] LM Studio folder (active)   " $C_MINT $true),
        (New-Span "[3] Custom path" $C_MUTED)
    )
    Draw-BoxRow $g 18 $bw $C_DIM @(
        (New-Span "  Auto-pairs multi-shard GGUFs & vision mmproj adapters · Zero duplicate copies" $C_MUTED)
    )
    Draw-BoxBot $g 19 $bw $C_DIM

    $selLabel = if ($selectedIdx -eq 2) { "2" } else { "" }
    Draw-TermLine $g 21 @( (New-Span "  quant > " $C_GLOW $true), (New-Span $selLabel $C_CREAM $true), (New-Span "█" $C_MINT) )

    $c.bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $c.bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# ACT 3: Real `spore pull` + 0->100% Bar + SHA-256 + GGUF Scan + Auto-Seed!
# ─────────────────────────────────────────────────────────────────────────────
function Render-PullScreen([string]$outPath, [double]$pct, [int]$tick, [int]$stage) {
    $c = New-TerminalCanvas "spore pull unsloth/Qwen3-8B-GGUF:Q6_K"
    $g = $c.g

    Draw-TermLine $g 1 @( (New-Span "  $ " $C_MUTED), (New-Span "spore pull unsloth/Qwen3-8B-GGUF:Q6_K" $C_CREAM $true) )
    Draw-TermLine $g 3 @( (New-Span "  [spore] " $C_MUTED), (New-Span "Ed25519 signature verified " $C_MINT $true), (New-Span "(publisher=unsloth · pubkey=7fK9m2Qx4pL8...)" $C_MUTED) )
    Draw-TermLine $g 4 @( (New-Span "  [spore] " $C_MUTED), (New-Span "TOFU keyring pinned " $C_LAV), (New-Span "-> ~/.spore/trusted_keys.json  ·  2 community attestations" $C_MUTED) )
    Draw-TermLine $g 5 @( (New-Span "  [spore] " $C_MUTED), (New-Span "selected quant Q6_K " $C_GLOW $true), (New-Span "(1 file, 6.73 GB)  ·  BEP-52 hybrid swarm + WebSeed" $C_MUTED) )

    $barW = 30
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
            if ($filled -gt 1) { $barSpans += (New-Span ("█" * ($filled - 1)) $C_MINT) }
            $barSpans += (New-Span "▓" $C_GLOW)
        } else {
            $barSpans += (New-Span ("█" * $barW) $C_MINT)
        }
    }
    if ($filled -lt $barW) { $barSpans += (New-Span ("░" * ($barW - $filled)) $C_DIM) }
    $barSpans += (New-Span "] " $C_DIM)

    $doneGB = 6.73 * ($pct / 100.0)
    $downSpeed = if ($pct -lt 100.0) { 108.4 + [math]::Sin($tick * 0.6) * 14.5 } else { 118.4 }
    $peers = if ($pct -lt 25) { 4 } elseif ($pct -lt 60) { 8 } else { 11 }
    if ($pct -lt 100.0) {
        $barSpans += @(
            (New-Span ("{0,5:F1}% " -f $pct) $C_MINT $true),
            (New-Span ("({0:F2}/6.73 GB) · " -f $doneGB) $C_CREAM),
            (New-Span ("↓ {0:F1} MB/s" -f $downSpeed) $C_GLOW $true),
            (New-Span " · ↑ 5.0 MB/s · $peers peers" $C_MUTED)
        )
    } else {
        $barSpans += @(
            (New-Span "100.0%  " $C_MINT $true),
            (New-Span "all BEP-52 Merkle pieces verified." $C_CREAM)
        )
    }
    Draw-TermLine $g 7 $barSpans

    if ($stage -ge 1) {
        Draw-TermLine $g 9 @( (New-Span "  *  " $C_MINT $true), (New-Span "SHA-256 verified: " $C_CREAM $true), (New-Span "Qwen3-8B-Q6_K.gguf " $C_GLOW), (New-Span "(exact bit-for-bit match)" $C_MUTED) )
    }
    if ($stage -ge 2) {
        Draw-TermLine $g 10 @(
            (New-Span "  *  " $C_MINT $true),
            (New-Span "GGUF safety scan: " $C_CREAM $true),
            (New-Span "CLEAN " $C_MINT $true),
            (New-Span "(5ms · arch=qwen3 · chat_template inspected · 0 malicious payloads)" $C_MUTED)
        )
    }
    if ($stage -ge 3) {
        Draw-TermLine $g 12 @(
            (New-Span "  *  " $C_MINT $true),
            (New-Span "auto-decentralized: " $C_GLOW $true),
            (New-Span "you are now seeding Qwen3-8B-Q6_K.gguf to the mesh " $C_CREAM),
            (New-Span "(cap: 5 MB/s)" $C_MINT)
        )
        Draw-TermLine $g 14 @( (New-Span "  Saved to -> " $C_MUTED), (New-Span "C:\Users\you\.lmstudio\models\spore\Qwen3-8B-Q6_K.gguf" $C_CREAM) )

        $bw = 86
        Draw-BoxTop $g 16 $bw $C_DIM
        Draw-BoxRow $g 17 $bw $C_DIM @( (New-Span "  WHAT VERIFIES EVERY SPORE DOWNLOAD" $C_GLOW $true) )
        Draw-BoxRow $g 18 $bw $C_DIM @(
            (New-Span "  ✓ BEP-52 Per-Block SHA-256  " $C_MINT),
            (New-Span "✓ Ed25519 Signed Manifests  " $C_GLOW),
            (New-Span "✓ SSH-Style TOFU Keyring" $C_LAV)
        )
        Draw-BoxRow $g 19 $bw $C_DIM @(
            (New-Span "  ✓ 5ms GGUF Template Scanner " $C_AMBER),
            (New-Span "✓ Community Attestations    " $C_CREAM),
            (New-Span "✓ Multi-Mirror + DHT" $C_MINT)
        )
        Draw-BoxBot $g 20 $bw $C_DIM
    }

    $c.bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $c.bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# ACT 4: Test Immediately in the Same TUI (`spore chat`) + Any Harness (`spore serve`)
# ─────────────────────────────────────────────────────────────────────────────
function Render-ChatAndServe([string]$outPath, [int]$tokenStep, [bool]$showServe) {
    $c = New-TerminalCanvas "spore  —  test instantly in TUI  +  point any harness"
    $g = $c.g

    $bw = 86
    Draw-BoxTop $g 1 $bw $C_MINT
    Draw-BoxRow $g 2 $bw $C_MINT @(
        (New-Span "  * SPORE QUICK CHAT  " $C_GLOW $true),
        (New-Span "Qwen3-8B-Q6_K.gguf  " $C_CREAM $true),
        (New-Span "·  Vulkan (RX 7800 XT)  ·  ctx 32K" $C_MUTED)
    )
    Draw-BoxBot $g 3 $bw $C_MINT

    Draw-TermLine $g 5 @( (New-Span "  you   > " $C_AMBER $true), (New-Span "Verify you loaded cleanly and write a 1-line Go HTTP health handler." $C_CREAM) )

    $reply1 = 'http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {'
    $reply2 = '    w.WriteHeader(http.StatusOK); w.Write([]byte(`{"ok":true}`)) })'
    $full = $reply1 + "|" + $reply2
    $visLen = [math]::Min($full.Length, [math]::Max(12, $tokenStep * 14))
    $vis = $full.Substring(0, $visLen)
    $parts = $vis -split '\|'
    $l1 = $parts[0]
    $l2 = if ($parts.Count -gt 1) { $parts[1] } else { "" }
    $cur1 = if ($parts.Count -eq 1 -and $visLen -lt $full.Length) { "█" } else { "" }
    $cur2 = if ($parts.Count -gt 1 -and $visLen -lt $full.Length) { "█" } else { "" }

    Draw-TermLine $g 7 @( (New-Span "  model > " $C_MINT $true), (New-Span $l1 $C_GLOW), (New-Span $cur1 $C_MINT) )
    if ($l2 -or $parts.Count -gt 1) {
        Draw-TermLine $g 8 @( (New-Span "          " $C_MINT), (New-Span $l2 $C_GLOW), (New-Span $cur2 $C_MINT) )
    }
    if ($visLen -ge $full.Length) {
        Draw-TermLine $g 10 @(
            (New-Span "  * " $C_MINT $true),
            (New-Span "Verified live on GPU  ·  94.2 tok/s  ·  ready for your workflow" $C_MUTED)
        )
    }

    if ($showServe) {
        Draw-TermLine $g 12 @( (New-Span "  $ " $C_MUTED), (New-Span "spore serve Qwen3-8B-Q6_K.gguf" $C_CREAM $true) )
        Draw-BoxTop $g 14 $bw $C_MINT
        Draw-BoxRow $g 15 $bw $C_MINT @(
            (New-Span "  * SPORE SERVE   " $C_GLOW $true),
            (New-Span "OpenAI-Compatible Local Endpoint  " $C_CREAM $true),
            (New-Span "               [Auto GPU]" $C_LAV $true)
        )
        Draw-BoxRow $g 16 $bw $C_MINT @(
            (New-Span "    Base URL  : " $C_MUTED),
            (New-Span "http://127.0.0.1:11435/v1  " $C_GLOW $true),
            (New-Span "(no API key needed)" $C_MUTED)
        )
        Draw-BoxRow $g 17 $bw $C_MINT @(
            (New-Span "    Saved Dir : " $C_MUTED),
            (New-Span "Also visible directly in LM Studio & llama.cpp (zero copies)" $C_CREAM)
        )
        Draw-BoxMid $g 18 $bw $C_MINT
        Draw-BoxRow $g 19 $bw $C_MINT @(
            (New-Span "    Point your favorite harness straight at Spore:" $C_MUTED)
        )
        Draw-BoxRow $g 20 $bw $C_MINT @(
            (New-Span "    Pi  ·  Cursor  ·  Claude Code  ·  Codex  ·  Open WebUI  ·  LM Studio" $C_MINT $true)
        )
        Draw-BoxBot $g 21 $bw $C_MINT
    }

    $c.bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $c.bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# ACT 5: Internet + LAN Share Showcase & Built for Creators, Labs & Teams
# ─────────────────────────────────────────────────────────────────────────────
function Render-ShareAndScale([string]$outPath, [int]$tick, [bool]$showScale) {
    $c = New-TerminalCanvas "spore share --global  —  LAN + global P2P  +  teams & creators"
    $g = $c.g

    $bw = 86
    Draw-TermLine $g 1 @( (New-Span "  $ " $C_MUTED), (New-Span "spore share --global ./Qwen3-8B-Q6_K.gguf" $C_CREAM $true) )
    Draw-BoxTop $g 3 $bw $C_MINT
    Draw-BoxRow $g 4 $bw $C_MINT @(
        (New-Span "  * SPORE GLOBAL P2P SHARE  (INTERNET + GIGABIT LAN)" $C_GLOW $true)
    )
    Draw-BoxRow $g 5 $bw $C_MINT @(
        (New-Span "    Model : " $C_MUTED),
        (New-Span "Qwen3-8B-Q6_K.gguf (6.73 GB)  ·  BEP-52 hybrid + Ed25519 signed" $C_CREAM)
    )
    Draw-BoxMid $g 6 $bw $C_MINT
    Draw-BoxRow $g 7 $bw $C_MINT @(
        (New-Span "    LAN (PC -> Mac / local team) :  " $C_MUTED),
        (New-Span "spore pull http://192.168.1.42:7881" $C_CREAM $true)
    )
    Draw-BoxRow $g 8 $bw $C_MINT @(
        (New-Span "    Internet (anywhere on Earth) :  " $C_MUTED),
        (New-Span "spore pull magnet:?xt=urn:btmh:1220f4a9..." $C_GLOW $true)
    )
    Draw-BoxBot $g 9 $bw $C_MINT

    $upRate = 172.4 + [math]::Sin($tick * 0.55) * 18.6
    $upGB   = 2.40 + ($tick * 0.11)
    $seedSpans = @( (New-Span "  " $C_MUTED) )
    $seedSpans += Get-SporeSpinnerSpans $tick
    $seedSpans += @(
        (New-Span " seeding " $C_MINT $true),
        (New-Span "· " $C_MUTED),
        (New-Span ("↑ {0:F1} MB/s" -f $upRate) $C_GLOW $true),
        (New-Span " · uploaded " $C_MUTED),
        (New-Span ("{0:F2} GB" -f $upGB) $C_CREAM),
        (New-Span " · 4 peers  (LAN gigabit + global DHT)" $C_MUTED)
    )
    Draw-TermLine $g 11 $seedSpans

    if ($showScale) {
        Draw-BoxTop $g 13 $bw $C_LAV
        Draw-BoxRow $g 14 $bw $C_LAV @(
            (New-Span "  * BUILT FOR MODEL CREATORS, LABS & ENTERPRISE FLEETS" $C_LAV $true)
        )
        Draw-BoxMid $g 15 $bw $C_LAV
        Draw-BoxRow $g 16 $bw $C_LAV @(
            (New-Span "    Model Uploaders   " $C_MINT $true),
            (New-Span "Ed25519 signed releases · zero takedowns · P2P speed" $C_CREAM)
        )
        Draw-BoxRow $g 17 $bw $C_LAV @(
            (New-Span "    Zero-Copy Seeding " $C_GLOW $true),
            (New-Span "Seed LM Studio / Ollama folders in place · MB/s cap" $C_CREAM)
        )
        Draw-BoxRow $g 18 $bw $C_LAV @(
            (New-Span "    Teams & Fleets    " $C_AMBER $true),
            (New-Span "Sync 70 GB models on LAN / air-gapped · `$0 egress" $C_CREAM)
        )
        Draw-BoxRow $g 19 $bw $C_LAV @(
            (New-Span "    Roadmap           " $C_LAV $true),
            (New-Span "Verified publisher orgs · private swarms · relays" $C_MUTED)
        )
        Draw-BoxBot $g 20 $bw $C_LAV
    }

    $c.bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $c.bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# Transparent 1920x1080 RGBA HUD Plates (Zero version numbers, human voice!)
# ─────────────────────────────────────────────────────────────────────────────

# Top-sky editorial hero overlay: sits cleanly in top 34% above the 3D mascot stage!
function Render-HudSkyHero([string]$outPath, [string]$eyebrow, [string]$headline, [string]$sub1, [string]$sub2) {
    $bmp = New-Object System.Drawing.Bitmap(1920, 1080, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
    $g.Clear([System.Drawing.Color]::Transparent)

    # Soft top-sky dark gradient veil so white/mint typography reads effortlessly above 3D mascot
    $topGrad = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
        (New-Object System.Drawing.Rectangle(0, 0, 1920, 420)),
        (Col "#030A07" 210),
        (Col "#030A07" 0),
        90.0
    )
    $g.FillRectangle($topGrad, 0, 0, 1920, 420)
    $topGrad.Dispose()

    $centerFmt = New-Object System.Drawing.StringFormat
    $centerFmt.Alignment = [System.Drawing.StringAlignment]::Center

    if ($eyebrow) {
        $ebB = New-Object System.Drawing.SolidBrush($C_MINT)
        $g.DrawString($eyebrow, $FontBadge, $ebB, 960, 56, $centerFmt)
        $ebB.Dispose()
    }

    $shB = New-Object System.Drawing.SolidBrush((Col "#000000" 190))
    $hdB = New-Object System.Drawing.SolidBrush($C_CREAM)
    $g.DrawString($headline, $FontHeroBig, $shB, 963, 103, $centerFmt)
    $g.DrawString($headline, $FontHeroBig, $hdB, 960, 100, $centerFmt)
    $shB.Dispose(); $hdB.Dispose()

    if ($sub1) {
        $s1B = New-Object System.Drawing.SolidBrush($C_MINT)
        $g.DrawString($sub1, $FontHeroSub, $s1B, 960, 206, $centerFmt)
        $s1B.Dispose()
    }
    if ($sub2) {
        $s2B = New-Object System.Drawing.SolidBrush($C_MUTED)
        $g.DrawString($sub2, $FontBadge, $s2B, 960, 260, $centerFmt)
        $s2B.Dispose()
    }

    $bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $bmp.Dispose()
}

# Clean top pill + bottom caption framing the floating glass terminal (Acts 2-5)
function Render-HudTopBadge([string]$outPath, [string]$pillText, [string]$subLine) {
    $bmp = New-Object System.Drawing.Bitmap(1920, 1080, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
    $g.Clear([System.Drawing.Color]::Transparent)

    $centerFmt = New-Object System.Drawing.StringFormat
    $centerFmt.Alignment = [System.Drawing.StringAlignment]::Center

    $sz = $g.MeasureString($pillText, $FontBadge)
    $pw = [math]::Max(320, $sz.Width + 68)
    $px = (1920 - $pw) / 2
    $py = 34
    $pp = New-RoundedRectPath $px $py $pw 44 22
    $bg = New-Object System.Drawing.SolidBrush((Col "#071812" 230))
    $pn = New-Object System.Drawing.Pen((Col "#2EE59D" 210), 1.8)
    $g.FillPath($bg, $pp)
    $g.DrawPath($pn, $pp)
    $tb = New-Object System.Drawing.SolidBrush($C_MINT)
    $g.DrawString($pillText, $FontBadge, $tb, 960, ($py + 7), $centerFmt)
    $pp.Dispose(); $bg.Dispose(); $pn.Dispose(); $tb.Dispose()

    if ($subLine) {
        $shB = New-Object System.Drawing.SolidBrush((Col "#000000" 185))
        $sb  = New-Object System.Drawing.SolidBrush($C_CREAM)
        $g.DrawString($subLine, $FontCaption, $shB, 962, 984, $centerFmt)
        $g.DrawString($subLine, $FontCaption, $sb, 960, 982, $centerFmt)
        $shB.Dispose(); $sb.Dispose()
    }

    $bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $bmp.Dispose()
}

# Grand Finale HUD (clean upper-center above the glowing 3D mascot swarm, NO version number!)
function Render-HudFinale([string]$outPath, [string]$repoUrl) {
    $bmp = New-Object System.Drawing.Bitmap(1920, 1080, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
    $g.Clear([System.Drawing.Color]::Transparent)

    # Top-sky veil for crystal-clear hero logo above the 3D mascot swarm
    $topGrad = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
        (New-Object System.Drawing.Rectangle(0, 0, 1920, 480)),
        (Col "#030A07" 220),
        (Col "#030A07" 0),
        90.0
    )
    $g.FillRectangle($topGrad, 0, 0, 1920, 480)
    $topGrad.Dispose()

    # Subtle bottom-floor veil for clean footer strip
    $botGrad = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
        (New-Object System.Drawing.Rectangle(0, 880, 1920, 200)),
        (Col "#030A07" 0),
        (Col "#030A07" 220),
        90.0
    )
    $g.FillRectangle($botGrad, 0, 880, 1920, 200)
    $botGrad.Dispose()

    $centerFmt = New-Object System.Drawing.StringFormat
    $centerFmt.Alignment = [System.Drawing.StringAlignment]::Center

    $ebB = New-Object System.Drawing.SolidBrush($C_MINT)
    $g.DrawString("SECURE P2P MESH FOR OPEN SOURCE AI", $FontBadge, $ebB, 960, 44, $centerFmt)
    $ebB.Dispose()

    $shB = New-Object System.Drawing.SolidBrush((Col "#000000" 190))
    $lgB = New-Object System.Drawing.SolidBrush($C_CREAM)
    $g.DrawString("SPORE", $FontLogoBig, $shB, 964, 78, $centerFmt)
    $g.DrawString("SPORE", $FontLogoBig, $lgB, 960, 74, $centerFmt)
    $shB.Dispose(); $lgB.Dispose()

    $subB = New-Object System.Drawing.SolidBrush($C_MUTED)
    $g.DrawString("Open source AI belongs to everyone.", $FontHeroSub, $subB, 960, 198, $centerFmt)
    $subB.Dispose()

    # Clean GitHub link pill (short, readable, zero ugly raw URLs!)
    $urlSz = $g.MeasureString($repoUrl, $FontCTA)
    $boxW = [math]::Max(520, $urlSz.Width + 96)
    $boxH = 62
    $bx = (1920 - $boxW) / 2
    $by = 256
    $bp = New-RoundedRectPath $bx $by $boxW $boxH 31
    $bgB = New-Object System.Drawing.SolidBrush((Col "#071A13" 240))
    $pen = New-Object System.Drawing.Pen($C_MINT, 2.4)
    $g.FillPath($bgB, $bp)
    $g.DrawPath($pen, $bp)
    $uB = New-Object System.Drawing.SolidBrush($C_GLOW)
    $g.DrawString($repoUrl, $FontCTA, $uB, 960, ($by + 14), $centerFmt)
    $bp.Dispose(); $bgB.Dispose(); $pen.Dispose(); $uB.Dispose()

    $ftB = New-Object System.Drawing.SolidBrush($C_CREAM)
    $g.DrawString("Windows  ·  macOS  ·  Linux  ·  Zero Accounts  ·  15 MB Single Binary  ·  MIT", $FontBadge, $ftB, 960, 1020, $centerFmt)
    $ftB.Dispose()

    $bmp.Save($outPath, [System.Drawing.Imaging.ImageFormat]::Png)
    $g.Dispose(); $bmp.Dispose()
}

# ─────────────────────────────────────────────────────────────────────────────
# GENERATE ALL 7 HUD PLATES + 1350 ANIMATED 2K TERMINAL FRAMES (45s @ 30fps)
# ─────────────────────────────────────────────────────────────────────────────
Write-Host "[1/2] Rendering 7 HUD typography plates..." -ForegroundColor Cyan

Render-HudSkyHero (Join-Path $HudDir "hud_act1a.png") `
    "OPEN SOURCE AI" `
    "OPEN AI SHOULD STAY OPEN." `
    "No centralized hub.  No silent takedowns.  No accounts." `
    ""

Render-HudSkyHero (Join-Path $HudDir "hud_act1b.png") `
    "OWNED BY THE COMMUNITY" `
    "NO ONE SHOULD REMOVE YOUR FREEDOMS." `
    "Every peer seeds what it pulls — a living P2P mesh for open weights." `
    ""

Render-HudTopBadge (Join-Path $HudDir "hud_act2.png") `
    "*  MEET SPORE" `
    "Single 15 MB binary · Auto-fits your GPU VRAM or lets you pick Q8_0, Q6_K, BF16"

Render-HudTopBadge (Join-Path $HudDir "hud_act3.png") `
    "*  EVERY DOWNLOAD VERIFIED & SCANNED" `
    "Per-block SHA-256 · Ed25519 + TOFU · 5ms GGUF safety scan · Auto-seeds on finish"

Render-HudTopBadge (Join-Path $HudDir "hud_act4.png") `
    "*  TEST INSTANTLY  ·  USE ANY HARNESS" `
    "Chat right inside Spore to verify — or connect LM Studio, Pi, Cursor, Claude Code & Codex"

Render-HudTopBadge (Join-Path $HudDir "hud_act5.png") `
    "*  SHARE ANYWHERE  ·  BUILT TO SCALE" `
    "Gigabit LAN & global P2P sharing · Zero-copy seeding · Signed releases for creators & teams"

Render-HudFinale (Join-Path $HudDir "hud_finale.png") $RepoURL

Write-Host "[2/2] Rendering 1350-frame (45s) animated 2K terminal sequence..." -ForegroundColor Cyan

# Pre-render TUI Home frames (4 normal + 4 highlighted) for Act 1 hold + Act 2A (frames 1..380)
$tuiCache = @{}
for ($t = 0; $t -lt 4; $t++) {
    $pN = Join-Path $FramesDir ("_tui_n_{0}.png" -f $t)
    $pH = Join-Path $FramesDir ("_tui_h_{0}.png" -f $t)
    Render-TUIHome $pN $t $false
    Render-TUIHome $pH $t $true
    $tuiCache["n_$t"] = $pN
    $tuiCache["h_$t"] = $pH
}
for ($f = 1; $f -le 380; $f++) {
    $dst = Join-Path $FramesDir ("screen_{0:D4}.png" -f $f)
    $t = ([int]($f / 6)) % 4
    $key = if ($f -ge 348) { "h_$t" } else { "n_$t" }
    [System.IO.File]::Copy($tuiCache[$key], $dst, $true)
}
Remove-Item -Force (Join-Path $FramesDir "_tui_*.png") -ErrorAction SilentlyContinue
Write-Host "  [ok] Act 2A (Real Spore TUI Home) rendered -> frames 0001..0380" -ForegroundColor DarkGray

# Act 2B: Quantization & Save-Folder Picker (frames 381..480)
$q0 = Join-Path $FramesDir "_q0.png"
$q1 = Join-Path $FramesDir "_q1.png"
$q2 = Join-Path $FramesDir "_q2.png"
Render-QuantPicker $q0 0
Render-QuantPicker $q1 1
Render-QuantPicker $q2 2
for ($f = 381; $f -le 480; $f++) {
    $dst = Join-Path $FramesDir ("screen_{0:D4}.png" -f $f)
    $src = if ($f -lt 418) { $q0 } elseif ($f -lt 444) { $q1 } else { $q2 }
    [System.IO.File]::Copy($src, $dst, $true)
}
Remove-Item -Force $q0, $q1, $q2 -ErrorAction SilentlyContinue
Write-Host "  [ok] Act 2B (Quant Picker + LM Studio Save Dir) rendered -> frames 0381..0480" -ForegroundColor DarkGray

# Act 3: Real `spore pull` + 0->100% + SHA-256 + 5ms GGUF Scan + Auto-Seed (frames 481..735)
$stFiles = @{}
for ($st = 1; $st -le 3; $st++) {
    $ps = Join-Path $FramesDir ("_pull_st_{0}.png" -f $st)
    Render-PullScreen $ps 100.0 0 $st
    $stFiles[$st] = $ps
}
for ($f = 481; $f -le 735; $f++) {
    $dst = Join-Path $FramesDir ("screen_{0:D4}.png" -f $f)
    $rel = $f - 480
    if ($rel -le 126) {
        if ((($rel - 1) % 3) -eq 0) {
            $u = $rel / 126.0
            $pct = 100.0 * (1.0 - [math]::Pow(1.0 - $u, 1.3))
            if ($pct -gt 99.6) { $pct = 99.6 }
            $tick = [int]($rel / 3)
            Render-PullScreen $dst $pct $tick 0
            $lastPull = $dst
        } else {
            [System.IO.File]::Copy($lastPull, $dst, $true)
        }
    } elseif ($rel -lt 146) {
        [System.IO.File]::Copy($stFiles[1], $dst, $true)
    } elseif ($rel -lt 168) {
        [System.IO.File]::Copy($stFiles[2], $dst, $true)
    } else {
        [System.IO.File]::Copy($stFiles[3], $dst, $true)
    }
}
Remove-Item -Force (Join-Path $FramesDir "_pull_st_*.png") -ErrorAction SilentlyContinue
Write-Host "  [ok] Act 3 (Pull + SHA-256 + GGUF Scan + Auto-Seed) rendered -> frames 0481..0735" -ForegroundColor DarkGray

# Act 4: Instant TUI Verification Chat + `spore serve` Any Harness (frames 736..960)
for ($f = 736; $f -le 960; $f++) {
    $dst = Join-Path $FramesDir ("screen_{0:D4}.png" -f $f)
    $rel = $f - 735
    if ($rel -le 96) {
        if ((($rel - 1) % 8) -eq 0) {
            $step = [int]($rel / 8) + 1
            Render-ChatAndServe $dst $step $false
            $lastChat = $dst
        } else {
            [System.IO.File]::Copy($lastChat, $dst, $true)
        }
    } elseif ($rel -eq 97) {
        Render-ChatAndServe $dst 20 $true
        $lastChat = $dst
    } else {
        [System.IO.File]::Copy($lastChat, $dst, $true)
    }
}
Write-Host "  [ok] Act 4 (Instant TUI Chat + Spore Serve Harness) rendered -> frames 0736..0960" -ForegroundColor DarkGray

# Act 5: LAN + Global Share + Creators/Teams Scale Card (frames 961..1350)
for ($f = 961; $f -le 1350; $f++) {
    $dst = Join-Path $FramesDir ("screen_{0:D4}.png" -f $f)
    $rel = $f - 960
    if ($f -gt 1200) {
        [System.IO.File]::Copy($lastShare, $dst, $true)
        continue
    }
    if ((($rel - 1) % 5) -eq 0) {
        $tick = [int]($rel / 5)
        $showScale = ($rel -ge 55)
        Render-ShareAndScale $dst $tick $showScale
        $lastShare = $dst
    } else {
        [System.IO.File]::Copy($lastShare, $dst, $true)
    }
}
Write-Host "  [ok] Act 5 (LAN + Global Share + Creators & Teams) rendered -> frames 0961..1350" -ForegroundColor DarkGray

Write-Host "Done! Generated 1350 2K frames + 7 HUD plates in $MediaDir" -ForegroundColor Green
