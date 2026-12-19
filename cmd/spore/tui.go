package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"spore/internal/config"
	"spore/internal/gguf"
	"spore/internal/hf"
	"spore/internal/hw"
	"spore/internal/manifest"
	"spore/internal/ollama"
	"spore/internal/resolver"
	"spore/internal/stats"
	"spore/internal/ui"
)

// stdinReader is shared across the TUI, interactive prompts, and `spore chat`
// so multiple bufio readers never swallow buffered bytes from os.Stdin.
var stdinReader = bufio.NewReader(os.Stdin)

// Spore bioluminescent forest palette (256-color ANSI, works in Windows Terminal,
// PowerShell 5.1+ with VT enabled, macOS Terminal, iTerm2, and Linux terminals).
const (
	ansiReset   = "\033[0m"
	ansiBold    = "\033[1m"
	ansiDim     = "\033[2m"
	colMint     = "\033[38;5;48m"  // bioluminescent emerald cap & borders
	colEmerald  = "\033[38;5;42m"  // rich forest green accents
	colGlow     = "\033[38;5;51m"  // bright cyan spore glow
	colLav      = "\033[38;5;141m" // soft lavender sparkles & vision badge
	colCream    = "\033[38;5;230m" // warm ivory mascot stem & primary text
	colAmber    = "\033[38;5;221m" // warm amber tips & warnings
	colCoral    = "\033[38;5;203m" // soft coral error text
	colMuted    = "\033[38;5;245m" // slate gray secondary text
	colBorder   = "\033[38;5;239m" // subtle charcoal dividers
	colLavender = colLav
	colDim      = colBorder
)

type discoveredGGUF struct {
	Name   string
	Quant  string
	Size   int64
	Path   string
	Source string // e.g. "LM Studio", "Ollama", "spore", "Hugging Face"
}

func renderSporeHero(prof hw.Profile, modelCount int, totalDisk int64, lt stats.Lifetime) {
	ratioStr := "new"
	if r := stats.ShareRatio(lt.TotalUploadedBytes, lt.TotalDownloadedBytes); r > 0 {
		ratioStr = fmt.Sprintf("%.2fx", r)
	}
	hwLine := fitWidth(prof.Summary, 40)
	libLine := fitWidth(fmt.Sprintf("%d local .gguf (%s)", modelCount, formatHumanBytes(totalDisk)), 40)
	swarmLine := fitWidth(fmt.Sprintf("up %s  ·  cap %s  ·  ratio %s",
		formatHumanBytes(lt.TotalUploadedBytes), config.FormatUploadCap(config.LoadGlobal().UploadCapMBps), ratioStr), 40)

	// Bioluminescent mushroom mascot with drifting spores (every row strictly 17 single-width glyphs, centered on col 8)
	m1 := fmt.Sprintf("  %s·%s  %s˚%s  %s*%s  %s˚%s  %s·%s  ", colLav, ansiReset, colGlow, ansiReset, colMint, ansiReset, colAmber, ansiReset, colGlow, ansiReset)
	m2 := fmt.Sprintf(" %s·%s  %s▄███████▄%s  %s·%s ", colGlow, ansiReset, colMint, ansiReset, colLav, ansiReset)
	m3 := fmt.Sprintf("%s*%s %s▄███%s▀%s███%s▀%s███▄%s %s*%s", colAmber, ansiReset, colMint, colCream, colMint, colCream, colMint, ansiReset, colGlow, ansiReset)
	m4 := fmt.Sprintf(" %s·%s%s▀▀█████████▀▀%s%s·%s ", colMint, ansiReset, colEmerald, ansiReset, colMint, ansiReset)
	m5 := fmt.Sprintf("  %s˚%s  %s█%s %s• •%s %s█%s  %s˚%s  ", colLav, ansiReset, colCream, ansiReset, ansiBold+colGlow, ansiReset, colCream, ansiReset, colGlow, ansiReset)
	m6 := fmt.Sprintf(" %s·%s   %s▀█████▀%s   %s·%s ", colGlow, ansiReset, colCream, ansiReset, colLav, ansiReset)
	m7 := fmt.Sprintf("  %s*%s   %s▀   ▀%s   %s*%s  ", colMint, ansiReset, colMuted, ansiReset, colAmber, ansiReset)

	titleTail := "·  secure P2P mesh for open source AI"
	titlePlainLen := utf8.RuneCountInString("SPORE  " + titleTail)
	titlePad := ""
	if titlePlainLen < 50 {
		titlePad = strings.Repeat(" ", 50-titlePlainLen)
	}

	fmt.Println()
	fmt.Printf("  %s╭────────────────────────────────────────────────────────────────────────╮%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s %s  %s%sSPORE%s  %s%s%s%s  %s│%s\n",
		colMint, ansiReset, m1, ansiBold, colGlow, ansiReset, colCream, titleTail, ansiReset, titlePad, colMint, ansiReset)
	fmt.Printf("  %s│%s %s  %s──────────────────────────────────────────────────%s  %s│%s\n",
		colMint, ansiReset, m2, colBorder, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s %s  %sHardware%s  %s  %s│%s\n",
		colMint, ansiReset, m3, colMuted, ansiReset, hwLine, colMint, ansiReset)
	fmt.Printf("  %s│%s %s  %sLibrary %s  %s  %s│%s\n",
		colMint, ansiReset, m4, colMuted, ansiReset, libLine, colMint, ansiReset)
	fmt.Printf("  %s│%s %s  %sSwarm   %s  %s  %s│%s\n",
		colMint, ansiReset, m5, colMuted, ansiReset, swarmLine, colMint, ansiReset)
	fmt.Printf("  %s│%s %s  %sTrust   %s  %sML-DSA-65%s · %sML-KEM-768%s · %sBEP-52%s · %s5ms Scan%s  %s│%s\n",
		colMint, ansiReset, m6, colMuted, ansiReset, colMint, ansiReset, colGlow, ansiReset, colLav, ansiReset, colAmber, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s %s  %-50s  %s│%s\n",
		colMint, ansiReset, m7, "", colMint, ansiReset)
	fmt.Printf("  %s╰────────────────────────────────────────────────────────────────────────╯%s\n", colMint, ansiReset)
}

func renderMenuItem(key, title, desc string) {
	fmt.Printf("    %s%s %s %s  %s%-27s%s %s%s%s\n",
		ansiBold, colMint, "["+key+"]", ansiReset,
		ansiBold+colCream, title, ansiReset,
		colMuted, desc, ansiReset)
}

func renderSectionHeader(title string) {
	fmt.Printf("\n  %s* %s%s%s\n", colGlow, ansiBold+colMint, title, ansiReset)
	fmt.Printf("  %s──────────────────────────────────────────────────────────────────────%s\n", colBorder, ansiReset)
}

func cmdTUI() error {
	enableANSI()
	reader := stdinReader
	prof := hw.Detect()

	for {
		clearScreen()
		models := scanAllLocalGGUFs()
		var totalDisk int64
		for _, m := range models {
			totalDisk += m.Size
		}

		var lt stats.Lifetime
		if sp, err := stats.DefaultPath(); err == nil {
			lt, _ = stats.Load(sp)
		}

		renderSporeHero(prof, len(models), totalDisk, lt)
		fmt.Println()
		renderMenuItem("1", "Get, Search & Run", "search P2P + HF, paste spore:// link, or run local models")
		renderMenuItem("2", "Share / PQ GPU Mesh", "PQ encrypted AirDrop, LAN GPU tunnel, global P2P, or mint")
		renderMenuItem("3", "Seed My Library", "zero-copy LM Studio / Ollama / HF seeding & daemon")
		renderMenuItem("4", "Settings & Runner", "upload cap, LM Studio save bridge, GPU runner & swarms")
		fmt.Printf("\n    %s[q]%s  %sQuit%s   %s·  Tip: run `spore <model>` or `spore serve <model>` from CLI%s\n\n",
			colMuted, ansiReset, colMuted, ansiReset, colDim, ansiReset)

		choice := strings.TrimSpace(promptLine(reader, "  spore > "))
		fmt.Println()

		var err error
		switch strings.ToLower(choice) {
		case "1":
			err = tuiGetAndRun(reader, prof, models)
		case "2":
			err = tuiShareAndPublish(reader, models)
		case "3":
			err = tuiSeedLibrary(reader)
		case "4":
			err = tuiSettingsAndRunner(reader)
		case "q", "quit", "exit":
			fmt.Printf("  %sSee you in the swarm!%s\n", colMint, ansiReset)
			return nil
		case "":
			continue
		default:
			// Smart direct input right from the TUI home prompt!
			// Users can paste a share URL, org/repo, or search term straight into `spore >`.
			err = tuiSmartLookup(reader, prof, choice)
		}

		if err != nil && !errors.Is(err, context.Canceled) {
			fmt.Printf("\n  %serror: %v%s\n", colCoral, err, ansiReset)
		}
		promptLine(reader, "\n  Press Enter to return to Spore...")
	}
}

// tuiGetAndRun is the unified [1] flow: search P2P swarms + live Hugging Face
// traction, paste any share URL / magnet / org/repo, or launch/serve/tune any
// local LM Studio / Ollama / HF / Spore model.
func tuiGetAndRun(reader *bufio.Reader, prof hw.Profile, models []discoveredGGUF) error {
	renderSectionHeader("Get, Search & Run Models")
	renderMenuItem("1", "Search P2P + Hugging Face", "live traction search (e.g. Inkling-2-Mini, qwen3) or trending")
	renderMenuItem("2", "My Local Models ("+strconv.Itoa(len(models))+")", "chat, serve OpenAI API (Pi/Cursor), tune, or clean cache")
	renderMenuItem("3", "Paste Share URL / Magnet", "pull from a teammate's PC, magnet link, or manifest")
	fmt.Println()

	ans := strings.TrimSpace(promptLine(reader, "  Choice, search term, or URL [1]: "))
	if ans == "" {
		ans = "1"
	}
	switch ans {
	case "1":
		return tuiUnifiedSearch(reader, prof, "")
	case "2":
		return tuiLocalModels(reader, prof, models)
	case "3":
		return tuiReceiveModel(reader, prof)
	default:
		return tuiSmartLookup(reader, prof, ans)
	}
}

func tuiSmartLookup(reader *bufio.Reader, prof hw.Profile, raw string) error {
	target := strings.Trim(strings.TrimSpace(raw), `"'`)
	low := strings.ToLower(target)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "magnet:") || strings.HasPrefix(low, "hf://") {
		return tuiTargetActionMenu(reader, prof, target, "")
	}
	if repo, _ := hf.ParseTarget(target); repo != "" {
		return tuiTargetActionMenu(reader, prof, target, "Hugging Face / P2P")
	}
	return tuiUnifiedSearch(reader, prof, target)
}

type searchCandidate struct {
	Target string
	Source string // "P2P" or "HF"
	Detail string
}

func tuiUnifiedSearch(reader *bufio.Reader, prof hw.Profile, initialQuery string) error {
	query := initialQuery
	if query == "" {
		renderSectionHeader("Search P2P Swarms + Hugging Face GGUFs")
		fmt.Printf("  %sResults show exact source ([P2P Verified] vs [HF -> auto-seeds P2P on pull]).%s\n\n", colMuted, ansiReset)
		query = strings.TrimSpace(promptLine(reader, "  Search (e.g. Inkling-2-Mini, qwen3, org/repo, or Enter for trending): "))
	}

	// Direct org/repo or URL shortcut?
	if target := strings.Trim(query, `"'`); target != "" {
		if repo, explicit := hf.ParseTarget(target); explicit || (repo != "" && strings.Contains(target, "/")) {
			return tuiTargetActionMenu(reader, prof, target, "Hugging Face / P2P")
		}
	}

	sp := ui.StartSpinner("searching verified P2P swarms + Hugging Face...")
	var candidates []searchCandidate
	seen := make(map[string]bool)

	// 1. Verified Spore P2P index (supports multi-mirror fallback)
	if manifests, err := loadIndexManifests(defaultIndexSpec()); err == nil {
		qLower := strings.ToLower(query)
		for _, m := range manifests {
			if manifest.Verify(m, "") != nil {
				continue
			}
			if qLower != "" && !strings.Contains(strings.ToLower(m.Payload.ModelID+" "+m.Publisher), qLower) {
				continue
			}
			best, hasBest := hw.RecommendQuant(m.Payload.Quants, prof.EffectiveBudgetGB)
			detail := fmt.Sprintf("%d quants", len(m.Payload.Quants))
			if hasBest {
				detail = fmt.Sprintf("★ %s (~%.1f GB) · %d quants", best.Quant, best.ApproxVRAMGB, len(m.Payload.Quants))
			}
			seen[strings.ToLower(m.Payload.ModelID)] = true
			candidates = append(candidates, searchCandidate{
				Target: m.Payload.ModelID,
				Source: "P2P",
				Detail: detail,
			})
		}
	}

	// 2. Live Hugging Face GGUF traction search (meritocratic: sorted by trending / downloads + likes)
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	hfResults, hfErr := hf.SearchGGUF(sctx, query, os.Getenv("HF_TOKEN"), 50)
	cancel()
	if hfErr == nil {
		for _, r := range hfResults {
			if seen[strings.ToLower(r.RepoID)] {
				continue
			}
			seen[strings.ToLower(r.RepoID)] = true
			candidates = append(candidates, searchCandidate{
				Target: r.RepoID,
				Source: "HF",
				Detail: fmt.Sprintf("%s DLs · %s ★  · auto-seeds P2P on pull", hf.FormatCount(r.Downloads), hf.FormatCount(r.Likes)),
			})
		}
	}

	if len(candidates) == 0 {
		sp.StopFail()
		if query != "" {
			fmt.Printf("  %sNo live results matched %q (offline or no GGUF repos found).%s\n", colAmber, query, ansiReset)
		} else {
			fmt.Printf("  %sOffline — showing Quick-Start models (type any org/repo when online):%s\n", colMuted, ansiReset)
		}
		for _, s := range curatedStarterModels {
			candidates = append(candidates, searchCandidate{Target: s.Repo, Source: "HF", Detail: s.Desc})
		}
	} else {
		sp.StopSuccess(fmt.Sprintf("found %d model(s) across P2P + Hugging Face", len(candidates)))
	}

	const pageSize = 10
	page := 0
	totalPages := (len(candidates) + pageSize - 1) / pageSize

	for {
		start := page * pageSize
		end := start + pageSize
		if end > len(candidates) {
			end = len(candidates)
		}

		fmt.Printf("\n  %sShowing %d–%d of %d  (Page %d/%d)%s\n\n", colMuted, start+1, end, len(candidates), page+1, totalPages, ansiReset)
		for i := start; i < end; i++ {
			c := candidates[i]
			badge := colMint + "[P2P]" + ansiReset
			if c.Source != "P2P" {
				badge = colGlow + "[HF] " + ansiReset
			}
			// Show the FULL uncut model name on line 1 and details cleanly indented below.
			fmt.Printf("    %s[%2d]%s %s %s%s%s\n",
				colMint, i+1, ansiReset, badge, ansiBold+colCream, c.Target, ansiReset)
			fmt.Printf("               %s%s%s\n", colMuted, c.Detail, ansiReset)
		}

		var nav []string
		if page+1 < totalPages {
			nav = append(nav, colGlow+"[n]"+ansiReset+" Next page")
		}
		if page > 0 {
			nav = append(nav, colGlow+"[p]"+ansiReset+" Prev page")
		}
		nav = append(nav, colMint+"[#]"+ansiReset+" Select", colMuted+"[Enter]"+ansiReset+" Back")
		fmt.Printf("\n    %s\n\n", strings.Join(nav, "   "))

		pick := strings.TrimSpace(promptLine(reader, "  Select #, [n]ext, [p]rev, or org/repo: "))
		if pick == "" {
			return nil
		}
		low := strings.ToLower(pick)
		if low == "n" || low == "next" || low == "m" || low == "more" || low == "+" {
			if page+1 < totalPages {
				page++
			} else {
				fmt.Printf("  %sAlready on the last page.%s\n", colMuted, ansiReset)
			}
			continue
		}
		if low == "p" || low == "prev" || low == "previous" || low == "-" {
			if page > 0 {
				page--
			} else {
				fmt.Printf("  %sAlready on page 1.%s\n", colMuted, ansiReset)
			}
			continue
		}
		if n, err := strconv.Atoi(pick); err == nil && n >= 1 && n <= len(candidates) {
			chosen := candidates[n-1]
			return tuiTargetActionMenu(reader, prof, chosen.Target, chosen.Source)
		}
		if strings.Contains(pick, "/") {
			return tuiTargetActionMenu(reader, prof, pick, "HF")
		}
		fmt.Printf("  %sEnter a number (1-%d), 'n' for next page, 'p' for prev, or org/repo.%s\n", colAmber, len(candidates), ansiReset)
	}
}

func tuiTargetActionMenu(reader *bufio.Reader, prof hw.Profile, target, sourceLabel string) error {
	baseTarget, chosenQuant := gguf.ParseTarget(target)
	if chosenQuant == "" {
		chosenQuant = "auto"
	}
	isDirectURL := strings.HasPrefix(strings.ToLower(target), "http://") ||
		strings.HasPrefix(strings.ToLower(target), "https://") ||
		strings.HasPrefix(strings.ToLower(target), "magnet:")

	for {
		cfg := config.LoadGlobal()
		effectiveTarget := target
		if !isDirectURL {
			effectiveTarget = baseTarget + ":" + chosenQuant
		}

		fmt.Println()
		fmt.Printf("  %sSelected :%s %s%s%s", colMuted, ansiReset, ansiBold+colCream, baseTarget, ansiReset)
		if sourceLabel != "" {
			fmt.Printf("  %s(%s)%s", colMuted, sourceLabel, ansiReset)
		}
		fmt.Println()
		if !isDirectURL {
			qHint := "auto (best fit for " + prof.PrimaryVendor() + ")"
			if chosenQuant != "auto" {
				qHint = chosenQuant + " (custom selected)"
			}
			fmt.Printf("  %sQuant    :%s %s%s%s\n", colMuted, ansiReset, colGlow, qHint, ansiReset)
		}
		fmt.Printf("  %sSave Dir :%s %s%s%s\n\n", colMuted, ansiReset, colCream, cfg.EffectiveSaveDir(), ansiReset)

		renderMenuItem("1", "Pull & Chat", "downloads ("+chosenQuant+"), verifies & opens lean chat")
		renderMenuItem("2", "Pull & Serve OpenAI API", "clean http://127.0.0.1:11435/v1 for Pi, Cursor, Open WebUI")
		renderMenuItem("3", "Pull only", "download, verify SHA-256 + GGUF safety scan")
		renderMenuItem("4", "Inspect card + README", "quants, VRAM fit, ~tok/s, safe context & README.md")
		if !isDirectURL {
			renderMenuItem("q", "Choose Quantization", "pick Q8_0, Q6_K, Q4_K_M, BF16, etc. (currently "+chosenQuant+")")
		}
		renderMenuItem("d", "Change Save Folder", "switch between ~/.cache/spore, LM Studio, or custom dir")
		fmt.Println()
		act := strings.ToLower(promptLine(reader, "  Action [1]: "))
		if act == "" {
			act = "1"
		}
		switch act {
		case "1":
			if err := ensureFirstTimeSaveDir(reader); err != nil {
				return err
			}
			return cmdChat([]string{effectiveTarget})
		case "2":
			if err := ensureFirstTimeSaveDir(reader); err != nil {
				return err
			}
			return cmdServe([]string{effectiveTarget})
		case "3":
			if err := ensureFirstTimeSaveDir(reader); err != nil {
				return err
			}
			return cmdPull([]string{effectiveTarget})
		case "4":
			return cmdInfo([]string{"--readme", baseTarget})
		case "q":
			if isDirectURL {
				continue
			}
			picked, err := tuiPickQuant(reader, prof, baseTarget)
			if err != nil {
				fmt.Printf("  %serror: %v%s\n", colCoral, err, ansiReset)
				continue
			}
			if picked != "" {
				chosenQuant = picked
			}
		case "d":
			if err := promptSaveDirSelection(reader); err != nil {
				fmt.Printf("  %serror: %v%s\n", colCoral, err, ansiReset)
			}
		case "b", "back":
			return nil
		default:
			return nil
		}
	}
}

// ensureFirstTimeSaveDir asks the user once before their very first download
// where Spore should store models (Spore default, LM Studio bridge, or custom)
// so they never have to hunt in Settings first.
func ensureFirstTimeSaveDir(reader *bufio.Reader) error {
	cfg := config.LoadGlobal()
	if cfg.SaveDirConfirmed || cfg.SaveDir != "" {
		return nil
	}
	fmt.Printf("\n  %s* First download — where should Spore save downloaded models?%s\n", ansiBold+colGlow, ansiReset)
	return promptSaveDirSelection(reader)
}

func promptSaveDirSelection(reader *bufio.Reader) error {
	cfg := config.LoadGlobal()
	lmDir := config.DetectLMStudioModelsDir()
	defDir := config.DefaultGlobal().EffectiveSaveDir()
	fmt.Println()
	renderMenuItem("1", "Spore default", defDir)
	if lmDir != "" {
		renderMenuItem("2", "LM Studio folder (detected)", filepath.Join(lmDir, "spore"))
		renderMenuItem("3", "Custom folder path", "enter any directory (e.g. your llama.cpp models folder)")
	} else {
		renderMenuItem("2", "Custom folder path", "enter any directory (e.g. your llama.cpp models folder)")
	}
	fmt.Println()
	pick := strings.TrimSpace(promptLine(reader, "  Save location [1]: "))
	if pick == "" || pick == "1" {
		cfg.SaveDir = ""
		cfg.SaveDirConfirmed = true
		if err := config.SaveGlobal(cfg); err != nil {
			return err
		}
		fmt.Printf("  %s*%s  Saving models to %s (change anytime in Settings).\n\n", colMint, ansiReset, cfg.EffectiveSaveDir())
		return nil
	}
	if lmDir != "" && pick == "2" {
		return cmdConfig([]string{"save-dir", "lmstudio"})
	}
	custom := strings.Trim(promptLine(reader, "  Enter folder path: "), `"'`)
	if custom == "" {
		return nil
	}
	return cmdConfig([]string{"save-dir", custom})
}

// tuiPickQuant fetches all available quantizations for target (from verified P2P
// manifest or Hugging Face repo) and lets power users choose exact quality
// (Q8_0, Q6_K, BF16, etc.) with size, VRAM, ~tok/s, and safe CTX shown live.
func tuiPickQuant(reader *bufio.Reader, prof hw.Profile, target string) (string, error) {
	sp := ui.StartSpinner("fetching available quantizations for " + target + "...")
	var quants []manifest.QuantSummary

	if res, err := resolver.Resolve(target, resolver.Options{
		IndexURL:    defaultIndexSpec(),
		OpenFaceAPI: "https://openface.co",
	}); err == nil && res.Manifest != nil && len(res.Manifest.Payload.Quants) > 0 {
		quants = res.Manifest.Payload.Quants
	} else if hfRepo, _ := hf.ParseTarget(target); hfRepo != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		files, hferr := hf.FetchRepoFiles(ctx, hfRepo, os.Getenv("HF_TOKEN"))
		cancel()
		if hferr != nil {
			sp.StopFail()
			return "", hferr
		}
		_, quants, _ = hf.BuildFileRecords(files)
	}

	if len(quants) == 0 {
		sp.StopFail()
		return "", fmt.Errorf("no quantizations found for %s", target)
	}
	sp.StopSuccess(fmt.Sprintf("found %d quantization(s) for %s", len(quants), target))

	bestQ, hasBest := hw.RecommendQuant(quants, prof.EffectiveBudgetGB)
	fmt.Printf("\n  %sHardware: %s%s\n\n", colMuted, prof.Summary, ansiReset)
	fmt.Printf("    %s[ 0]%s  %s%-14s%s  %sauto-select recommended (%s)%s\n",
		colMint, ansiReset, colGlow, "auto", ansiReset, colMuted, bestQ.Quant, ansiReset)
	for i, q := range quants {
		fit := prof.ClassifyFit(q.ApproxVRAMGB)
		fitCol := colMint
		fitLabel := "fits"
		if fit == hw.FitTight {
			fitCol = colAmber
			fitLabel = "tight"
		} else if fit == hw.FitTooBig {
			fitCol = colCoral
			fitLabel = "large"
		}
		star := "  "
		if hasBest && q.Quant == bestQ.Quant {
			star = colGlow + "★ " + ansiReset
		}
		tps := prof.EstimateTokPerSec(q.TotalBytes)
		ctxEst := prof.EstimateSafeContext(q.TotalBytes)
		fmt.Printf("    %s[%2d]%s %s%s%-14s%s %9s  ~%5.1f GB VRAM  %s%-5s%s  ~%4.0f tok/s  ctx %s\n",
			colMint, i+1, ansiReset, star,
			colCream, q.Quant, ansiReset,
			formatHumanBytes(q.TotalBytes), q.ApproxVRAMGB,
			fitCol, fitLabel, ansiReset, tps, ctxEst)
	}
	fmt.Println()
	pick := strings.TrimSpace(promptLine(reader, "  Select quant # (0=auto, Enter to keep current): "))
	if pick == "" {
		return "", nil
	}
	if pick == "0" || strings.EqualFold(pick, "auto") {
		return "auto", nil
	}
	if n, err := strconv.Atoi(pick); err == nil && n >= 1 && n <= len(quants) {
		return quants[n-1].Quant, nil
	}
	return pick, nil
}

func tuiReceiveModel(reader *bufio.Reader, prof hw.Profile) error {
	renderSectionHeader("Receive / Pull / Connect from Link, Magnet, or Manifest")
	fmt.Printf("  %sPaste a PQ private share (spore://...), a PQ GPU tunnel (spore+gpu://...),%s\n", colMuted, ansiReset)
	fmt.Printf("  %sa global magnet:? link, a Hugging Face repo (org/repo), or a .manifest.json.%s\n\n", colMuted, ansiReset)

	target := strings.Trim(promptLine(reader, "  Link / magnet / target (Enter to go back): "), `"'`)
	if target == "" {
		return nil
	}
	low := strings.ToLower(target)
	if strings.HasPrefix(low, "spore+gpu://") {
		return cmdConnect([]string{target})
	}
	if strings.HasPrefix(low, "spore://") {
		if err := ensureFirstTimeSaveDir(reader); err != nil {
			return err
		}
		return cmdPull([]string{target})
	}
	return tuiTargetActionMenu(reader, prof, target, "direct")
}

func tuiLocalModels(reader *bufio.Reader, prof hw.Profile, models []discoveredGGUF) error {
	renderSectionHeader("My Local GGUF Models")
	if len(models) == 0 {
		fmt.Printf("  %sNo local .gguf files found in Spore, LM Studio, Ollama, or Hugging Face caches.%s\n", colMuted, ansiReset)
		fmt.Printf("  %sTip: choose [1] Search P2P + Hugging Face to pull a model with auto GPU fit.%s\n", colGlow, ansiReset)
		return nil
	}
	savedPresets := config.LoadAllModelPresets()
	for i, m := range models {
		presetKey := m.Path
		if m.Source == "Ollama" {
			presetKey = m.Name
		}
		tag := ""
		if p, ok := savedPresets[config.NormalizeModelKey(presetKey)]; ok && !p.AutoTune {
			tag = fmt.Sprintf(" %s[tuned]%s", colMint, ansiReset)
		}
		fmt.Printf("    %s[%2d]%s  %s%-10s%s %9s  %s%s%s %s(%s)%s%s\n",
			colMint, i+1, ansiReset,
			colGlow, fitWidth(m.Quant, 10), ansiReset,
			formatHumanBytes(m.Size),
			colCream, m.Name, ansiReset,
			colMuted, m.Source, ansiReset, tag)
	}
	fmt.Println()
	fmt.Printf("    %s[c]%s Chat   %s[v]%s Serve API (Pi/Cursor)   %s[t]%s Tune & Save   %s[s]%s Share   %s[d]%s Clean cache\n\n",
		colMint, ansiReset, colGlow, ansiReset, colGlow, ansiReset, colMint, ansiReset, colMuted, ansiReset)
	act := strings.ToLower(promptLine(reader, "  Action [c/v/t/s/d, Enter to go back]: "))
	switch act {
	case "c":
		m, ok, err := pickLocalModel(reader, models, "  Model # to chat with: ")
		if err != nil || !ok {
			return err
		}
		presetKey := localPresetKey(m)
		globalCfg := config.LoadGlobal()
		preset, launch, err := promptPreLaunch(reader, prof, presetKey, m.Name, m.Size, globalCfg)
		if err != nil || !launch {
			return err
		}
		return runChatWithPreset(&preset, m.Name, []string{m.Path})
	case "v":
		m, ok, err := pickLocalModel(reader, models, "  Model # to serve OpenAI API: ")
		if err != nil || !ok {
			return err
		}
		return cmdServe([]string{m.Path})
	case "t":
		m, ok, err := pickLocalModel(reader, models, "  Model # to tune & save settings: ")
		if err != nil || !ok {
			return err
		}
		presetKey := localPresetKey(m)
		globalCfg := config.LoadGlobal()
		cur, _ := config.ResolvePreset(prof, presetKey, m.Size, globalCfg)
		_, _, err = runModelTuner(reader, prof, presetKey, m.Name, m.Size, globalCfg, cur)
		return err
	case "s":
		m, ok, err := pickLocalModel(reader, models, "  Model # to share: ")
		if err != nil || !ok {
			return err
		}
		mode := strings.ToLower(promptLine(reader, "  Share over [l] LAN only (fastest) or [g] Global Internet P2P? [l]: "))
		if mode == "g" || mode == "global" {
			return cmdShare([]string{"--global", m.Path})
		}
		return cmdShare([]string{m.Path})
	case "d":
		q := promptLine(reader, "  Substring to remove from Spore save dir (or 'ALL'): ")
		if q == "" {
			return nil
		}
		if strings.EqualFold(q, "ALL") {
			return cmdRemove([]string{"--all"})
		}
		return cmdRemove([]string{q})
	default:
		return nil
	}
}

func pickLocalModel(reader *bufio.Reader, models []discoveredGGUF, prompt string) (discoveredGGUF, bool, error) {
	pick := promptLine(reader, prompt)
	if pick == "" {
		return discoveredGGUF{}, false, nil
	}
	n, err := strconv.Atoi(pick)
	if err != nil || n < 1 || n > len(models) {
		return discoveredGGUF{}, false, fmt.Errorf("invalid selection %q", pick)
	}
	return models[n-1], true, nil
}

func localPresetKey(m discoveredGGUF) string {
	if m.Source == "Ollama" {
		return m.Name
	}
	return m.Path
}

// tuiShareAndPublish unifies Post-Quantum private sharing (AirDrop for models &
// any file), PQ LAN GPU sharing/connecting, public Global P2P sharing, and
// hybrid Ed25519 + ML-DSA-65 release minting under [2].
func tuiShareAndPublish(reader *bufio.Reader, models []discoveredGGUF) error {
	renderSectionHeader("Share / PQ GPU Mesh / Publish")
	renderMenuItem("1", "Private PQ Share (LAN)", "TLS 1.3 ML-KEM-768 encrypted AirDrop for any model, dataset, or file")
	renderMenuItem("2", "Share Desktop GPU (PQ)", "expose this PC's GPU over a PQ TLS tunnel for MacBook / team")
	renderMenuItem("3", "Connect to Remote PQ GPU", "paste a spore+gpu:// link -> local OpenAI + Anthropic endpoint")
	renderMenuItem("4", "Public Global P2P Share", "BitTorrent v2 DHT + trackers + worldwide magnet (ML-DSA-65 signed)")
	renderMenuItem("5", "Publish Signed Release", "mint hybrid Ed25519 + ML-DSA-65 manifest + BEP-52 .torrent")
	renderMenuItem("6", "Share via Remote Relay", "strict-NAT corporate / team relay handoff")
	fmt.Println()

	mode := promptLine(reader, "  Action [1-6, Enter to go back]: ")
	if mode == "" {
		return nil
	}
	switch mode {
	case "1":
		return tuiPickAndShare(reader, models, false, false, false)
	case "2":
		return tuiPickAndShare(reader, models, false, false, true)
	case "3":
		link := strings.Trim(promptLine(reader, "  Paste spore+gpu:// link (Enter to cancel): "), `"'`)
		if link == "" {
			return nil
		}
		return cmdConnect([]string{link})
	case "4":
		return tuiPickAndShare(reader, models, true, false, false)
	case "5":
		return tuiMintWizard(reader)
	case "6":
		return tuiPickAndShare(reader, models, false, true, false)
	default:
		return nil
	}
}

func tuiPickAndShare(reader *bufio.Reader, models []discoveredGGUF, globalMode, remoteMode, serveGPUMode bool) error {
	if serveGPUMode {
		fmt.Printf("\n  %sPick a local .gguf model to serve over your Post-Quantum LAN GPU tunnel:%s\n\n", colMuted, ansiReset)
	} else {
		fmt.Printf("\n  %sPick a local .gguf by number, or paste/drag-and-drop ANY file or folder:%s\n\n", colMuted, ansiReset)
	}
	limit := len(models)
	if limit > 20 {
		limit = 20
	}
	for i := 0; i < limit; i++ {
		m := models[i]
		fmt.Printf("    %s[%2d]%s  %s%-10s%s %9s  %s%s%s %s(%s)%s\n",
			colMint, i+1, ansiReset,
			colGlow, fitWidth(m.Quant, 10), ansiReset,
			formatHumanBytes(m.Size),
			colCream, m.Name, ansiReset,
			colMuted, m.Source, ansiReset)
	}
	if len(models) > limit {
		fmt.Printf("    %s... and %d more (paste any path to share)%s\n", colMuted, len(models)-limit, ansiReset)
	}
	fmt.Println()

	ans := promptLine(reader, "  Model # or path (Enter to cancel): ")
	if ans == "" {
		return nil
	}
	target := strings.Trim(ans, `"'`)
	if n, err := strconv.Atoi(target); err == nil && n >= 1 && n <= limit {
		target = models[n-1].Path
	}

	var args []string
	if serveGPUMode {
		args = append(args, "--serve")
	}
	if globalMode {
		args = append(args, "--global")
	}
	if remoteMode {
		relay := promptLine(reader, "  Spore Relay URL (e.g. https://relay.example.com): ")
		if relay == "" {
			return nil
		}
		args = append(args, "--remote", "--relay", relay)
	}
	args = append(args, target)
	return cmdShare(args)
}

func tuiSeedLibrary(reader *bufio.Reader) error {
	g := config.LoadGlobal()
	capLabel := config.FormatUploadCap(g.UploadCapMBps)
	capKB := strconv.Itoa(g.UploadCapKBps())

	renderSectionHeader("Seed My Model Library (Zero-Copy)")
	fmt.Printf("  %sSeeds existing LM Studio, Ollama, HF & Spore models in-place with zero disk copies.%s\n", colMuted, ansiReset)
	fmt.Printf("  %sActive upload cap: %s%s%s\n\n", colMuted, colCream, capLabel, ansiReset)
	renderMenuItem("1", "Preview matches (dry-run)", "scan & verify with zero network sockets")
	renderMenuItem("2", "Seed matched models now", "--auto with "+capLabel+" upload cap")
	renderMenuItem("3", "Install background daemon", "starts quietly on login ("+capLabel+" cap)")
	renderMenuItem("4", "Uninstall background daemon", "remove login seeder task")
	renderMenuItem("5", "Adjust Upload Cap (MB/s)", "currently "+capLabel+" (0 = unlimited)")
	fmt.Println()
	act := promptLine(reader, "  Action [1-5, Enter to go back]: ")
	switch act {
	case "1":
		return cmdSeedCache([]string{"--auto", "--dry-run"})
	case "2":
		return cmdSeedCache([]string{"--auto", "--max-upload", capKB})
	case "3":
		return cmdDaemon([]string{"install", "--auto", "--max-upload", capKB})
	case "4":
		return cmdDaemon([]string{"uninstall"})
	case "5":
		return promptUploadCapUpdate(reader, g)
	default:
		return nil
	}
}

func tuiMintWizard(reader *bufio.Reader) error {
	renderSectionHeader("Publish / Mint Signed Model Release")
	renderMenuItem("1", "Stage from Hugging Face", "auto-wires BEP-19 WebSeed & release docs")
	renderMenuItem("2", "Mint from local file/folder", "builds BEP-52 .torrent + Ed25519 signed manifest")
	fmt.Println()
	mode := promptLine(reader, "  Source [1]: ")
	if mode == "" {
		mode = "1"
	}
	keyPath, err := ensurePersonalSigningKey("")
	if err != nil {
		return err
	}
	outDir := promptLine(reader, "  Output directory [./minted]: ")
	if outDir == "" {
		outDir = "./minted"
	}
	if mode == "1" {
		repo := promptLine(reader, "  Hugging Face repo (e.g. unsloth/Qwen3-0.6B-GGUF): ")
		if repo == "" {
			return nil
		}
		quant := promptLine(reader, "  Quant filter (e.g. Q4_K_M, or Enter for all quants): ")
		args := []string{"--from-hf", repo, "--key", keyPath, "--out-dir", outDir}
		if quant != "" {
			args = append(args, "--hf-quant", quant)
		}
		return cmdMint(args)
	}
	localPath := strings.Trim(promptLine(reader, "  Local GGUF file or folder path: "), `"'`)
	if localPath == "" {
		return nil
	}
	modelID := promptLine(reader, "  Model ID (e.g. org/MyModel-GGUF): ")
	if modelID == "" {
		modelID = "local/" + sanitizeShareName(filepath.Base(localPath))
	}
	return cmdMint([]string{"--model-id", modelID, "--key", keyPath, "--out-dir", outDir, localPath})
}

func tuiSettingsAndRunner(reader *bufio.Reader) error {
	cfg := config.LoadGlobal()
	renderSectionHeader("Settings, GPU Runner & Swarms")
	fmt.Printf("  %sUpload Cap: %s%s  ·  %sThinking: %s%s  ·  %sGPU: %s%s\n",
		colMuted, colCream+config.FormatUploadCap(cfg.UploadCapMBps)+ansiReset, colMuted,
		colMuted, colCream+cfg.DefaultThinkingMode+ansiReset, colMuted,
		colMuted, colCream+cfg.PreferredBackend+ansiReset, ansiReset)
	fmt.Printf("  %sSave Dir  : %s%s%s\n\n", colMuted, colCream, cfg.EffectiveSaveDir(), ansiReset)

	renderMenuItem("1", "Install / Update llama.cpp", "official GPU build (NVIDIA CUDA / AMD Vulkan / Metal)")
	renderMenuItem("2", "Set Upload Cap (MB/s)", "currently "+config.FormatUploadCap(cfg.UploadCapMBps)+" (0 = unlimited)")
	renderMenuItem("3", "Set Download Save Folder", "bridge straight into LM Studio or custom GGUF dir")
	renderMenuItem("4", "Thinking & GPU Backend", "collapse/show/off & auto/cuda/vulkan/cpu")
	renderMenuItem("5", "Saved Model Presets", "view custom tuned model settings")
	renderMenuItem("6", "Swarm Stats & Trusted Keys", "share ratio + TOFU Ed25519 publisher keyring")
	renderMenuItem("7", "Private Team Swarms", "create or join invite-only org swarms")
	fmt.Println()
	act := promptLine(reader, "  Action [1-7, Enter to go back]: ")
	switch act {
	case "1":
		return cmdSetup([]string{"--force", "--backend", cfg.PreferredBackend})
	case "2":
		return promptUploadCapUpdate(reader, cfg)
	case "3":
		lmDir := config.DetectLMStudioModelsDir()
		fmt.Println()
		if lmDir != "" {
			fmt.Printf("  %sDetected LM Studio models dir:%s %s\n", colGlow, ansiReset, lmDir)
			fmt.Printf("  %sType 'lmstudio' to write pulled GGUFs right into LM Studio, 'default' for ~/.cache/spore, or any folder path:%s\n", colMuted, ansiReset)
		} else {
			fmt.Printf("  %sType 'default' for ~/.cache/spore, or any folder path (e.g. your llama.cpp models folder):%s\n", colMuted, ansiReset)
		}
		raw := promptLine(reader, "  Save directory (Enter to keep current): ")
		if raw == "" {
			return nil
		}
		return cmdConfig([]string{"save-dir", raw})
	case "4":
		th := strings.ToLower(promptLine(reader, fmt.Sprintf("  Default thinking mode [%s] (collapse / show / off, Enter to keep): ", cfg.DefaultThinkingMode)))
		if th != "" {
			if err := cmdConfig([]string{"thinking", th}); err != nil {
				return err
			}
		}
		be := strings.ToLower(promptLine(reader, fmt.Sprintf("  Preferred GPU backend [%s] (auto / cuda / vulkan / cpu, Enter to keep): ", cfg.PreferredBackend)))
		if be != "" {
			if err := cmdConfig([]string{"backend", be}); err != nil {
				return err
			}
		}
		sd := strings.ToLower(promptLine(reader, fmt.Sprintf("  Auto-seed while running/serving [%v] (on / off, Enter to keep): ", cfg.AutoSeed)))
		if sd != "" {
			return cmdConfig([]string{"auto-seed", sd})
		}
		return nil
	case "5":
		return cmdTune(nil)
	case "6":
		return tuiStatsAndKeys(reader)
	case "7":
		fmt.Println()
		renderMenuItem("1", "Create Private Team Swarm", "generates org Ed25519 key + invite token")
		renderMenuItem("2", "Join Private Team Swarm", "paste spore-invite://... token from teammate")
		renderMenuItem("3", "List Joined Team Swarms", "show configured orgs & keys")
		fmt.Println()
		sub := promptLine(reader, "  Swarm action [1-3, Enter to go back]: ")
		switch sub {
		case "1":
			name := promptLine(reader, "  Team swarm name (e.g. acme-ai): ")
			if name == "" {
				return nil
			}
			return cmdSwarm([]string{"init", "--name", name})
		case "2":
			tok := promptLine(reader, "  Paste spore-invite://... token: ")
			if tok == "" {
				return nil
			}
			return cmdSwarm([]string{"join", tok})
		case "3":
			return cmdSwarm([]string{"list"})
		}
		return nil
	default:
		return nil
	}
}

func promptUploadCapUpdate(reader *bufio.Reader, cfg config.GlobalConfig) error {
	fmt.Printf("\n  %sPresets:%s  0.5 (light) · 2 (balanced) · 5 (fast) · 10 (fiber) · 0 (unlimited)\n", colMuted, ansiReset)
	raw := promptLine(reader, fmt.Sprintf("  New upload cap in MB/s [%s]: ", config.FormatUploadCap(cfg.UploadCapMBps)))
	if raw == "" {
		return nil
	}
	return cmdConfig([]string{"upload-cap", raw})
}

func tuiStatsAndKeys(reader *bufio.Reader) error {
	renderSectionHeader("Swarm Contribution & Trusted Keys")
	if err := cmdStats(nil); err != nil {
		return err
	}
	fmt.Println()
	if err := cmdKeyring([]string{"list"}); err != nil {
		return err
	}
	fmt.Println()
	ans := strings.ToLower(promptLine(reader, "  Type 'revoke <org>', 'reset' to clear stats, or Enter to go back: "))
	switch {
	case ans == "reset":
		return cmdStats([]string{"--reset"})
	case strings.HasPrefix(ans, "revoke "):
		return cmdKeyring([]string{"revoke", strings.TrimSpace(strings.TrimPrefix(ans, "revoke "))})
	default:
		return nil
	}
}

func appendAutoIfNoQuant(target string) string {
	low := strings.ToLower(strings.TrimSpace(target))
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "magnet:") || strings.HasSuffix(low, ".json") ||
		strings.HasSuffix(low, ".torrent") || strings.HasSuffix(low, ".gguf") {
		return target
	}
	_, q := gguf.ParseTarget(target)
	if q != "" {
		return target
	}
	return target + ":auto"
}

type starterModel struct {
	Repo string
	Desc string
}

var curatedStarterModels = []starterModel{
	{Repo: "unsloth/Qwen3-0.6B-GGUF", Desc: "Tiny 0.6B · ultra-fast thinking model (~0.5 GB)"},
	{Repo: "unsloth/Qwen3-4B-GGUF", Desc: "4B all-rounder · great on 4-8 GB GPUs (~2.5 GB)"},
	{Repo: "unsloth/Qwen3-8B-GGUF", Desc: "8B flagship small model · fits 8-16 GB GPUs (~5 GB)"},
	{Repo: "unsloth/gemma-3-4b-it-GGUF", Desc: "Google Gemma 3 4B · crisp writing & chat (~2.5 GB)"},
	{Repo: "unsloth/Qwen2.5-Coder-7B-Instruct-GGUF", Desc: "7B coding specialist · fast local autocomplete (~4.5 GB)"},
	{Repo: "bartowski/Llama-3.2-3B-Instruct-GGUF", Desc: "Meta Llama 3.2 3B · snappy on CPU & laptops (~2 GB)"},
}

func scanAllLocalGGUFs() []discoveredGGUF {
	roots := discoverAutoCacheDirs()
	if custom := config.LoadGlobal().EffectiveSaveDir(); custom != "" {
		if st, err := os.Stat(custom); err == nil && st.IsDir() {
			roots = append(roots, custom)
		}
	}
	seen := make(map[string]bool)
	var out []discoveredGGUF

	labelFor := func(root string) string {
		l := strings.ToLower(root)
		switch {
		case strings.Contains(l, "lmstudio") || strings.Contains(l, "lm-studio") || strings.Contains(l, "lm studio"):
			return "LM Studio"
		case strings.Contains(l, "huggingface"):
			return "Hugging Face"
		default:
			return "spore"
		}
	}

	for _, root := range roots {
		src := labelFor(root)
		_ = filepath.WalkDir(root, func(p string, d iofs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".gguf") {
				return nil
			}
			key := strings.ToLower(p)
			if seen[key] {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			pf, ok := gguf.InspectFile(d.Name(), info.Size())
			if !ok || pf.IsMMProj {
				return nil
			}
			seen[key] = true
			out = append(out, discoveredGGUF{
				Name:   d.Name(),
				Quant:  pf.Quant,
				Size:   info.Size(),
				Path:   p,
				Source: src,
			})
			return nil
		})
	}

	// Also discover Ollama models zero-copy from ~/.ollama/models/blobs!
	for _, om := range ollama.Discover() {
		key := strings.ToLower(om.BlobPath)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, discoveredGGUF{
			Name:   om.Name,
			Quant:  om.Quant,
			Size:   om.Size,
			Path:   om.BlobPath,
			Source: "Ollama",
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Size > out[j].Size
	})
	return out
}

func promptLine(r *bufio.Reader, prompt string) string {
	fmt.Printf("%s%s%s", ansiBold+colGlow, prompt, ansiReset)
	line, _ := r.ReadString('\n')
	return strings.TrimSpace(line)
}

func clearScreen() {
	fmt.Print("\033[H\033[2J")
}
