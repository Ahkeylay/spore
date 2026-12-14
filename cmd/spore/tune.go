package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"spore/internal/config"
	"spore/internal/hw"
)

// promptPreLaunch shows a lean 1-step launch card before starting chat so
// everyday users can just hit Enter with optimal Auto-Tune settings while
// power users can press [t] to customize & save per-model settings.
func promptPreLaunch(reader *bufio.Reader, prof hw.Profile, modelKey, displayName string, modelSize int64, globalCfg config.GlobalConfig) (config.ModelPreset, bool, error) {
	if displayName == "" {
		displayName = filepath.Base(modelKey)
	}
	preset, isSaved := config.ResolvePreset(prof, modelKey, modelSize, globalCfg)

	for {
		badgeCol := colGlow
		badgeText := "[Auto-Tune]"
		if isSaved && !preset.AutoTune {
			badgeCol = colMint
			badgeText = "[Saved]"
		}
		fmt.Println()
		fmt.Printf("  %s╭──────────────────────────────────────────────────────────────────╮%s\n", colDim, ansiReset)
		title := fitWidth(displayName+" ("+formatHumanBytes(modelSize)+")", 48)
		fmt.Printf("  %s│%s  %s%s%s  %s%s%s  %s│%s\n", colDim, ansiReset, ansiBold+colCream, title, ansiReset, badgeCol, fitWidth(badgeText, 12), ansiReset, colDim, ansiReset)
		fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colDim, ansiReset, colMuted, fitWidth("Config : "+preset.SummaryLine(), 62), ansiReset, colDim, ansiReset)
		seedStr := "off"
		if globalCfg.AutoSeed {
			seedStr = config.FormatUploadCap(globalCfg.UploadCapMBps) + " cap"
		}
		fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colDim, ansiReset, colMuted, fitWidth("HW     : "+prof.Summary+" · Seed: "+seedStr, 62), ansiReset, colDim, ansiReset)
		fmt.Printf("  %s╰──────────────────────────────────────────────────────────────────╯%s\n", colDim, ansiReset)
		fmt.Printf("    %s[Enter]%s Launch Chat   %s[t]%s Tune & Save   %s[b]%s Back\n\n",
			colMint, ansiReset, colGlow, ansiReset, colMuted, ansiReset)

		choice := strings.ToLower(promptLine(reader, "  Launch [Enter]: "))
		switch choice {
		case "", "l", "launch", "c", "chat":
			return preset, true, nil
		case "b", "back", "q", "0":
			return preset, false, nil
		case "t", "tune":
			updated, saved, err := runModelTuner(reader, prof, modelKey, displayName, modelSize, globalCfg, preset)
			if err != nil {
				fmt.Printf("  %serror: %v%s\n", colCoral, err, ansiReset)
				continue
			}
			preset = updated
			if saved {
				isSaved = true
			}
		default:
			fmt.Printf("  %sPress Enter to launch, t to tune, or b to go back.%s\n", colAmber, ansiReset)
		}
	}
}

// runModelTuner presents an LM Studio-style interactive tuning screen for a
// model and lets the user save the preset (or revert to Auto-Tune).
// Returns (updatedPreset, wasSaved, err).
func runModelTuner(reader *bufio.Reader, prof hw.Profile, modelKey, displayName string, modelSize int64, globalCfg config.GlobalConfig, cur config.ModelPreset) (config.ModelPreset, bool, error) {
	saved := false
	modelName := displayName
	if modelName == "" {
		modelName = filepath.Base(modelKey)
	}

	for {
		modeStr := "Custom"
		if cur.AutoTune {
			modeStr = "Auto-Tune (optimal for your hardware)"
		}
		gpuStr := fmt.Sprintf("%d layers", cur.GPULayers)
		if cur.GPULayers >= 99 {
			gpuStr = fmt.Sprintf("%d (all layers on GPU)", cur.GPULayers)
		} else if cur.GPULayers == 0 {
			gpuStr = "0 (CPU only)"
		}
		maxTokStr := "Unlimited"
		if cur.MaxTokens > 0 {
			maxTokStr = strconv.Itoa(cur.MaxTokens)
		}
		sysPreview := cur.SystemPrompt
		if len(sysPreview) > 40 {
			sysPreview = sysPreview[:37] + "..."
		}

		fmt.Printf("\n  %s── Tune Model: %s (%s) ──%s\n", ansiBold+colGlow, modelName, formatHumanBytes(modelSize), ansiReset)
		fmt.Printf("  %sHardware: %s%s\n\n", colMuted, prof.Summary, ansiReset)
		fmt.Printf("    %s[1]%s  Mode             : %s%s%s\n", colMint, ansiReset, colCream, modeStr, ansiReset)
		fmt.Printf("    %s[2]%s  Context Length   : %s%d%s  %s(4096 / 8192 / 16384 / 32768)%s\n", colMint, ansiReset, colCream, cur.ContextSize, ansiReset, colMuted, ansiReset)
		fmt.Printf("    %s[3]%s  GPU Offload      : %s%s%s\n", colMint, ansiReset, colCream, gpuStr, ansiReset)
		fmt.Printf("    %s[4]%s  Flash Attention  : %s%s%s  %s(on / off / auto)%s\n", colMint, ansiReset, colCream, cur.FlashAttn, ansiReset, colMuted, ansiReset)
		fmt.Printf("    %s[5]%s  KV Cache Quant   : %s%s%s  %s(f16 / q8_0 / q4_0)%s\n", colMint, ansiReset, colCream, cur.KVCacheType, ansiReset, colMuted, ansiReset)
		fmt.Printf("    %s[6]%s  CPU Threads      : %s%d%s\n", colMint, ansiReset, colCream, cur.Threads, ansiReset)
		fmt.Printf("    %s[7]%s  Sampling         : %stemp %.2g · top_p %.2g · top_k %d · rep %.2g · max %s%s\n",
			colMint, ansiReset, colCream, cur.Temperature, cur.TopP, cur.TopK, cur.RepeatPenalty, maxTokStr, ansiReset)
		fmt.Printf("    %s[8]%s  Thinking Display : %s%s%s  %s(collapse / show / off)%s\n", colMint, ansiReset, colCream, cur.ThinkingMode, ansiReset, colMuted, ansiReset)
		fmt.Printf("    %s[9]%s  System Prompt    : %s%q%s\n", colMint, ansiReset, colMuted, sysPreview, ansiReset)
		fmt.Println()
		fmt.Printf("    %s[s]%s Save & Apply   %s[a]%s Reset to Auto-Tune   %s[Enter]%s Use once (don't save)\n\n",
			colMint, ansiReset, colGlow, ansiReset, colMuted, ansiReset)

		pick := strings.ToLower(promptLine(reader, "  Option [s to save]: "))
		switch pick {
		case "":
			return cur, saved, nil
		case "s", "save":
			if err := config.SaveModelPreset(modelKey, cur); err != nil {
				return cur, false, err
			}
			fmt.Printf("  %s*%s  Saved preset for %s -> ~/.spore/model_configs.json\n", colMint, ansiReset, modelName)
			return cur, true, nil
		case "a", "auto", "1":
			cur = config.AutoTune(prof, modelKey, modelSize, globalCfg)
			_ = config.DeleteModelPreset(modelKey)
			fmt.Printf("  %s*%s  Reset to optimal Auto-Tune: %s\n", colGlow, ansiReset, cur.SummaryLine())
		case "2":
			v := promptLine(reader, fmt.Sprintf("  Context length [%d] (e.g. 4096, 8192, 16384, 32768): ", cur.ContextSize))
			if n, err := strconv.Atoi(v); err == nil && n >= 512 {
				cur.ContextSize = n
				cur.AutoTune = false
			}
		case "3":
			v := strings.ToLower(promptLine(reader, fmt.Sprintf("  GPU layers [%d] ('all' = 999, 'cpu' = 0, or layer count): ", cur.GPULayers)))
			switch v {
			case "all", "max", "gpu":
				cur.GPULayers = 999
				cur.AutoTune = false
			case "cpu", "none":
				cur.GPULayers = 0
				cur.AutoTune = false
			default:
				if n, err := strconv.Atoi(v); err == nil && n >= 0 {
					cur.GPULayers = n
					cur.AutoTune = false
				}
			}
		case "4":
			v := strings.ToLower(promptLine(reader, fmt.Sprintf("  Flash Attention [%s] (on / off / auto): ", cur.FlashAttn)))
			if v == "on" || v == "off" || v == "auto" {
				cur.FlashAttn = v
				cur.AutoTune = false
			}
		case "5":
			v := strings.ToLower(promptLine(reader, fmt.Sprintf("  KV cache quant [%s] (f16 / q8_0 / q4_0): ", cur.KVCacheType)))
			if v == "f16" || v == "q8_0" || v == "q4_0" {
				cur.KVCacheType = v
				cur.AutoTune = false
			}
		case "6":
			v := promptLine(reader, fmt.Sprintf("  CPU threads [%d]: ", cur.Threads))
			if n, err := strconv.Atoi(v); err == nil && n >= 1 {
				cur.Threads = n
				cur.AutoTune = false
			}
		case "7":
			if v := promptLine(reader, fmt.Sprintf("  Temperature [%.2g]: ", cur.Temperature)); v != "" {
				if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 2 {
					cur.Temperature = f
					cur.AutoTune = false
				}
			}
			if v := promptLine(reader, fmt.Sprintf("  Top-P [%.2g]: ", cur.TopP)); v != "" {
				if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 1 {
					cur.TopP = f
					cur.AutoTune = false
				}
			}
			if v := promptLine(reader, fmt.Sprintf("  Top-K [%d]: ", cur.TopK)); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n >= 0 {
					cur.TopK = n
					cur.AutoTune = false
				}
			}
			if v := promptLine(reader, fmt.Sprintf("  Repeat Penalty [%.2g]: ", cur.RepeatPenalty)); v != "" {
				if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0.8 && f <= 2.0 {
					cur.RepeatPenalty = f
					cur.AutoTune = false
				}
			}
			if v := promptLine(reader, fmt.Sprintf("  Max output tokens [%d, 0=unlimited]: ", cur.MaxTokens)); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n >= 0 {
					cur.MaxTokens = n
					cur.AutoTune = false
				}
			}
		case "8":
			v := strings.ToLower(promptLine(reader, fmt.Sprintf("  Thinking mode [%s] (collapse / show / off): ", cur.ThinkingMode)))
			if v == "collapse" || v == "show" || v == "off" {
				cur.ThinkingMode = v
				cur.AutoTune = false
			}
		case "9":
			v := promptLine(reader, "  System prompt (Enter to keep current): ")
			if v != "" {
				cur.SystemPrompt = v
				cur.AutoTune = false
			}
		}
	}
}

// cmdTune allows tuning & saving a model's inference preset from the CLI.
func cmdTune(args []string) error {
	enableANSI()
	fs := pflag.NewFlagSet("tune", pflag.ExitOnError)
	reset := fs.Bool("reset", false, "reset this model back to Auto-Tune")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		// Show all saved model presets if no argument is passed.
		all := config.LoadAllModelPresets()
		if len(all) == 0 {
			fmt.Println("No saved model presets yet (all models use optimal Auto-Tune).")
			fmt.Println("Run `spore tune <model.gguf>` or press [t] before launching chat in the TUI.")
			return nil
		}
		fmt.Printf("\n  %sSaved Model Presets (~/.spore/model_configs.json):%s\n\n", ansiBold+colGlow, ansiReset)
		for k, p := range all {
			fmt.Printf("    %s%-36s%s  %s%s%s\n", colCream, k, ansiReset, colMuted, p.SummaryLine(), ansiReset)
		}
		fmt.Println()
		return nil
	}

	target := strings.Trim(strings.TrimSpace(fs.Args()[0]), `"'`)
	if *reset {
		if err := config.DeleteModelPreset(target); err != nil {
			return err
		}
		fmt.Printf("  %s*%s  Reset %s back to Auto-Tune.\n", colMint, ansiReset, filepath.Base(target))
		return nil
	}

	var size int64
	if st, err := os.Stat(target); err == nil && !st.IsDir() {
		size = st.Size()
	}
	prof := hw.Detect()
	globalCfg := config.LoadGlobal()
	cur, _ := config.ResolvePreset(prof, target, size, globalCfg)
	_, _, err := runModelTuner(stdinReader, prof, target, filepath.Base(target), size, globalCfg, cur)
	return err
}

// cmdConfig manages global Spore settings (MB/s upload cap, auto-seed,
// default thinking display, preferred GPU backend).
func cmdConfig(args []string) error {
	enableANSI()
	cfg := config.LoadGlobal()

	if len(args) == 0 || args[0] == "show" {
		p, _ := config.GlobalPath()
		fmt.Printf("\n  %sSpore Global Configuration (%s)%s\n\n", ansiBold+colGlow, p, ansiReset)
		fmt.Printf("    Upload Cap       : %s%s%s  %s(%d KB/s)%s\n", colCream, config.FormatUploadCap(cfg.UploadCapMBps), ansiReset, colMuted, cfg.UploadCapKBps(), ansiReset)
		fmt.Printf("    Save Directory   : %s%s%s\n", colCream, cfg.EffectiveSaveDir(), ansiReset)
		fmt.Printf("    Auto-Seed        : %s%v%s\n", colCream, cfg.AutoSeed, ansiReset)
		fmt.Printf("    Thinking Display : %s%s%s  %s(collapse / show / off)%s\n", colCream, cfg.DefaultThinkingMode, ansiReset, colMuted, ansiReset)
		fmt.Printf("    GPU Backend      : %s%s%s  %s(auto / cuda / vulkan / cpu)%s\n", colCream, cfg.PreferredBackend, ansiReset, colMuted, ansiReset)
		fmt.Printf("    Index Mirrors    : %s%s%s\n\n", colCream, cfg.EffectiveIndexSpec(), ansiReset)
		fmt.Printf("  %sExamples:%s\n", colMuted, ansiReset)
		fmt.Printf("    spore config upload-cap 5                   %s# cap background seeding to 5 MB/s%s\n", colMuted, ansiReset)
		fmt.Printf("    spore config save-dir lmstudio              %s# write pulled GGUFs straight into LM Studio%s\n", colMuted, ansiReset)
		fmt.Printf("    spore config mirrors add https://mirror/idx %s# add a Codeberg / IPFS / self-hosted mirror%s\n", colMuted, ansiReset)
		fmt.Printf("    spore config thinking collapse              %s# collapse thinking with /think toggle%s\n\n", colMuted, ansiReset)
		return nil
	}

	switch strings.ToLower(args[0]) {
	case "upload-cap", "max-upload", "upload":
		if len(args) < 2 {
			return fmt.Errorf("usage: spore config upload-cap <MB/s> (e.g. 2, 5.5, or 0 for unlimited)")
		}
		raw := strings.ToLower(strings.TrimSpace(args[1]))
		var mbps float64
		if raw == "unlimited" || raw == "inf" || raw == "none" {
			mbps = 0
		} else {
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil || v < 0 {
				return fmt.Errorf("invalid MB/s value %q (use a non-negative number like 2.5 or 0)", args[1])
			}
			mbps = v
		}
		cfg.UploadCapMBps = mbps
		cfg.SaveDirConfirmed = true
		if err := config.SaveGlobal(cfg); err != nil {
			return err
		}
		fmt.Printf("  %s*%s  Saved global upload cap: %s\n", colMint, ansiReset, config.FormatUploadCap(cfg.UploadCapMBps))
		return nil

	case "auto-seed", "seed":
		if len(args) < 2 {
			return fmt.Errorf("usage: spore config auto-seed <on|off>")
		}
		v := strings.ToLower(args[1])
		cfg.AutoSeed = (v == "on" || v == "true" || v == "1" || v == "yes")
		cfg.SaveDirConfirmed = true
		if err := config.SaveGlobal(cfg); err != nil {
			return err
		}
		fmt.Printf("  %s*%s  Saved auto-seed: %v\n", colMint, ansiReset, cfg.AutoSeed)
		return nil

	case "thinking", "think":
		if len(args) < 2 {
			return fmt.Errorf("usage: spore config thinking <collapse|show|off>")
		}
		v := strings.ToLower(args[1])
		if v != "collapse" && v != "show" && v != "off" {
			return fmt.Errorf("thinking mode must be one of: collapse, show, off")
		}
		cfg.DefaultThinkingMode = v
		cfg.SaveDirConfirmed = true
		if err := config.SaveGlobal(cfg); err != nil {
			return err
		}
		fmt.Printf("  %s*%s  Saved default thinking display: %s\n", colMint, ansiReset, v)
		return nil

	case "backend", "gpu":
		if len(args) < 2 {
			return fmt.Errorf("usage: spore config backend <auto|cuda|vulkan|cpu>")
		}
		v := strings.ToLower(args[1])
		if v != "auto" && v != "cuda" && v != "vulkan" && v != "cpu" {
			return fmt.Errorf("backend must be one of: auto, cuda, vulkan, cpu")
		}
		cfg.PreferredBackend = v
		cfg.SaveDirConfirmed = true
		if err := config.SaveGlobal(cfg); err != nil {
			return err
		}
		fmt.Printf("  %s*%s  Saved preferred GPU backend: %s (run `spore setup --force` to apply)\n", colMint, ansiReset, v)
		return nil

	case "save-dir", "dir", "models-dir":
		if len(args) < 2 {
			return fmt.Errorf("usage: spore config save-dir <default | lmstudio | /path/to/models>")
		}
		raw := strings.Trim(strings.TrimSpace(args[1]), `"'`)
		switch strings.ToLower(raw) {
		case "default", "reset", "spore":
			cfg.SaveDir = ""
		case "lmstudio", "lm-studio":
			lmDir := config.DetectLMStudioModelsDir()
			if lmDir == "" {
				return fmt.Errorf("LM Studio models directory not found on this machine; pass an explicit folder path instead")
			}
			cfg.SaveDir = filepath.Join(lmDir, "spore")
		default:
			abs, err := filepath.Abs(raw)
			if err != nil {
				return err
			}
			cfg.SaveDir = abs
		}
		cfg.SaveDirConfirmed = true
		if err := config.SaveGlobal(cfg); err != nil {
			return err
		}
		fmt.Printf("  %s*%s  Saved model download directory: %s\n", colMint, ansiReset, cfg.EffectiveSaveDir())
		return nil

	case "mirrors", "index", "index-mirrors":
		if len(args) < 2 || strings.EqualFold(args[1], "list") {
			fmt.Printf("\n  %sActive Index Mirrors (tried in order):%s\n", ansiBold+colGlow, ansiReset)
			for i, m := range strings.Split(cfg.EffectiveIndexSpec(), ",") {
				fmt.Printf("    %s[%d]%s %s\n", colMint, i+1, ansiReset, m)
			}
			fmt.Printf("\n  %sUsage: spore config mirrors <add <url|dir> | remove <url|dir> | reset>%s\n\n", colMuted, ansiReset)
			return nil
		}
		switch strings.ToLower(args[1]) {
		case "add":
			if len(args) < 3 {
				return fmt.Errorf("usage: spore config mirrors add <url-or-local-dir>")
			}
			u := strings.Trim(strings.TrimSpace(args[2]), `"'`)
			if u == "" {
				return fmt.Errorf("empty mirror URL/path")
			}
			cur := cfg.IndexMirrors
			if len(cur) == 0 {
				cur = append([]string(nil), config.DefaultIndexMirrors...)
			}
			for _, existing := range cur {
				if strings.EqualFold(existing, u) {
					fmt.Printf("  %s*%s  Mirror already configured: %s\n", colMint, ansiReset, u)
					return nil
				}
			}
			// Prepend user-added mirrors so custom sovereign mirrors (Codeberg, IPFS, LAN) take priority!
			cfg.IndexMirrors = append([]string{u}, cur...)
			if err := config.SaveGlobal(cfg); err != nil {
				return err
			}
			fmt.Printf("  %s*%s  Added priority index mirror: %s\n", colMint, ansiReset, u)
			return nil
		case "remove", "rm":
			if len(args) < 3 {
				return fmt.Errorf("usage: spore config mirrors remove <url-or-local-dir>")
			}
			target := strings.Trim(strings.TrimSpace(args[2]), `"'`)
			cur := cfg.IndexMirrors
			if len(cur) == 0 {
				cur = append([]string(nil), config.DefaultIndexMirrors...)
			}
			var kept []string
			for _, existing := range cur {
				if !strings.EqualFold(existing, target) {
					kept = append(kept, existing)
				}
			}
			cfg.IndexMirrors = kept
			if err := config.SaveGlobal(cfg); err != nil {
				return err
			}
			fmt.Printf("  %s*%s  Updated index mirrors (%d configured).\n", colMint, ansiReset, len(kept))
			return nil
		case "reset":
			cfg.IndexMirrors = nil
			if err := config.SaveGlobal(cfg); err != nil {
				return err
			}
			fmt.Printf("  %s*%s  Reset index mirrors to built-in defaults.\n", colMint, ansiReset)
			return nil
		default:
			return fmt.Errorf("usage: spore config mirrors <list | add <url|dir> | remove <url|dir> | reset>")
		}

	default:
		return fmt.Errorf("unknown config key %q (try: show, upload-cap, save-dir, mirrors, auto-seed, thinking, backend)", args[0])
	}
}

// stripANSI removes ANSI CSI escape sequences for accurate width calculation.
func stripANSI(s string) string {
	var b strings.Builder
	inEsc := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\033' && i+1 < len(s) && s[i+1] == '[' {
			inEsc = true
			i++
			continue
		}
		if inEsc {
			if (s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z') {
				inEsc = false
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
