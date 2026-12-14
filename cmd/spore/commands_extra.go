package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	iofs "io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"spore/internal/config"
	"spore/internal/gguf"
	"spore/internal/hf"
	"spore/internal/hw"
	"spore/internal/manifest"
	"spore/internal/stats"
	"spore/internal/swarm"
)

// printAndRecordSession prints a concise session seeding summary and updates
// ~/.spore/stats.json (best-effort).
func printAndRecordSession(s swarm.SessionStats, modelsPulled int64) {
	if s.UploadedBytes <= 0 && s.DownloadedBytes <= 0 && modelsPulled <= 0 {
		return
	}
	ratio := stats.ShareRatio(s.UploadedBytes, s.DownloadedBytes)
	if ratio > 0 {
		fmt.Fprintf(os.Stderr, "[spore] session summary | uploaded: %s | downloaded: %s | ratio: %.2fx | peak peers: %d\n",
			formatHumanBytes(s.UploadedBytes), formatHumanBytes(s.DownloadedBytes), ratio, s.PeakPeers)
	} else {
		fmt.Fprintf(os.Stderr, "[spore] session summary | uploaded: %s | downloaded: %s | peak peers: %d\n",
			formatHumanBytes(s.UploadedBytes), formatHumanBytes(s.DownloadedBytes), s.PeakPeers)
	}
	stats.RecordDefault(stats.SessionDelta{
		UploadedBytes:   s.UploadedBytes,
		DownloadedBytes: s.DownloadedBytes,
		ModelsPulled:    modelsPulled,
		PeakPeers:       s.PeakPeers,
	})
}

func cmdSearch(args []string) error {
	fs := pflag.NewFlagSet("search", pflag.ExitOnError)
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated static manifest index mirrors or local dirs")
	trusted := fs.String("trusted-pubkey", "", "only show manifests signed by this base64 Ed25519 pubkey")
	asJSON := fs.Bool("json", false, "output matching models as JSON")
	fs.Parse(args)

	query := strings.ToLower(strings.TrimSpace(strings.Join(fs.Args(), " ")))
	manifests, idxErr := loadIndexManifests(*indexURL)
	prof := hw.Detect()

	type searchRow struct {
		Source      string  `json:"source"` // "P2P" or "Hugging Face"
		ModelID     string  `json:"model_id"`
		Publisher   string  `json:"publisher,omitempty"`
		PubKey      string  `json:"pubkey_ed25519,omitempty"`
		QuantCount  int     `json:"quant_count,omitempty"`
		BestQuant   string  `json:"best_quant,omitempty"`
		BestVRAMGB  float64 `json:"best_vram_gb,omitempty"`
		Fit         string  `json:"fit,omitempty"`
		Downloads   int64   `json:"downloads,omitempty"`
		Likes       int64   `json:"likes,omitempty"`
		HasMMProj   bool    `json:"has_mmproj,omitempty"`
		HasDocs     bool    `json:"has_docs,omitempty"`
		CreatedAt   string  `json:"created_at,omitempty"`
	}

	var rows []searchRow
	seenID := make(map[string]bool)
	if idxErr == nil {
		for _, m := range manifests {
			if err := manifest.Verify(m, *trusted); err != nil {
				continue
			}
			p := m.Payload
			if query != "" {
				haystack := strings.ToLower(p.ModelID + " " + m.Publisher)
				for _, q := range p.Quants {
					haystack += " " + strings.ToLower(q.Quant)
				}
				matched := true
				for _, tok := range strings.Fields(query) {
					if !strings.Contains(haystack, tok) {
						matched = false
						break
					}
				}
				if !matched {
					continue
				}
			}

			bestQ, hasBest := hw.RecommendQuant(p.Quants, prof.EffectiveBudgetGB)
			hasDocs := false
			for _, f := range p.Files {
				if f.IsDoc || manifest.IsReleaseDoc(f.Path) {
					hasDocs = true
					break
				}
			}
			row := searchRow{
				Source:     "P2P",
				ModelID:    p.ModelID,
				Publisher:  m.Publisher,
				PubKey:     m.PubKeyEd25519,
				QuantCount: len(p.Quants),
				HasMMProj:  len(p.MMProjFiles) > 0,
				HasDocs:    hasDocs,
				CreatedAt:  p.CreatedAt,
			}
			if hasBest {
				row.BestQuant = bestQ.Quant
				row.BestVRAMGB = bestQ.ApproxVRAMGB
				row.Fit = string(prof.ClassifyFit(bestQ.ApproxVRAMGB))
			}
			seenID[strings.ToLower(p.ModelID)] = true
			rows = append(rows, row)
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].ModelID < rows[j].ModelID })
	}

	// Also query live Hugging Face GGUF traction search (when not restricted by --trusted-pubkey)
	// so newly released or indie fine-tunes appear transparently right alongside P2P swarms.
	if *trusted == "" {
		sctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		hfRes, hfErr := hf.SearchGGUF(sctx, query, os.Getenv("HF_TOKEN"), 10)
		cancel()
		if hfErr == nil {
			for _, r := range hfRes {
				if seenID[strings.ToLower(r.RepoID)] {
					continue
				}
				seenID[strings.ToLower(r.RepoID)] = true
				rows = append(rows, searchRow{
					Source:    "Hugging Face",
					ModelID:   r.RepoID,
					Downloads: r.Downloads,
					Likes:     r.Likes,
				})
			}
		}
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}

	fmt.Printf("Hardware : %s\n", prof.Summary)
	if len(rows) == 0 {
		if query != "" {
			fmt.Printf("\nNo models matched %q (P2P index & Hugging Face).\n", query)
		} else {
			fmt.Println("\nNo models reachable right now (check network or specify a local --index).")
		}
		fmt.Println("\nTip: pull & chat with any Hugging Face GGUF repo directly:")
		fmt.Println("  spore unsloth/Qwen3-4B-GGUF:auto")
		return nil
	}

	fmt.Printf("\n%-14s %s\n", "SOURCE", "MODEL")
	fmt.Println(strings.Repeat("─", 86))
	for _, r := range rows {
		if r.Source == "P2P" {
			var parts []string
			if r.BestQuant != "" {
				star := ""
				if r.Fit == string(hw.FitGreat) {
					star = " ★"
				}
				parts = append(parts, fmt.Sprintf("best %s%s (~%.1f GB)", r.BestQuant, star, r.BestVRAMGB))
			}
			parts = append(parts, fmt.Sprintf("%d quants", r.QuantCount))
			if r.HasMMProj {
				parts = append(parts, "vision")
			}
			fmt.Printf("%-14s %s\n", "[P2P Verified]", r.ModelID)
			fmt.Printf("               %s\n", strings.Join(parts, " · "))
		} else {
			fmt.Printf("%-14s %s\n", "[Hugging Face]", r.ModelID)
			fmt.Printf("               %s DLs · %s ★  (auto-seeds P2P on pull)\n",
				hf.FormatCount(r.Downloads), hf.FormatCount(r.Likes))
		}
	}
	fmt.Printf("\nQuick start:\n  spore <model>         # pull (:auto), auto-seed to P2P & chat\n  spore serve <model>   # expose OpenAI API for Pi, Cursor, Open WebUI\n")
	return nil
}

func cmdList(args []string) error {
	fs := pflag.NewFlagSet("ls", pflag.ExitOnError)
	saveDir := fs.String("save-dir", defaultCacheDir(), "model cache directory to inspect")
	asJSON := fs.Bool("json", false, "output cached models as JSON")
	fs.Parse(args)

	absDir, err := filepath.Abs(*saveDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(absDir); os.IsNotExist(err) {
		if *asJSON {
			fmt.Println("[]")
			return nil
		}
		fmt.Printf("Cache directory %s is empty (not created yet).\n", absDir)
		return nil
	}

	type cachedEntry struct {
		Name       string `json:"name"`
		RelPath    string `json:"rel_path"`
		Quant      string `json:"quant"`
		IsMMProj   bool   `json:"is_mmproj,omitempty"`
		SizeBytes  int64  `json:"size_bytes"`
		FullPath   string `json:"full_path"`
	}

	var entries []cachedEntry
	var totalBytes int64
	_ = filepath.WalkDir(absDir, func(p string, d iofs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(absDir, p)
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		pf, ok := gguf.InspectFile(rel, info.Size())
		if !ok {
			return nil
		}
		entries = append(entries, cachedEntry{
			Name:      filepath.Base(p),
			RelPath:   filepath.ToSlash(rel),
			Quant:     pf.Quant,
			IsMMProj:  pf.IsMMProj,
			SizeBytes: info.Size(),
			FullPath:  p,
		})
		totalBytes += info.Size()
		return nil
	})

	sort.Slice(entries, func(i, j int) bool { return entries[i].RelPath < entries[j].RelPath })

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}

	fmt.Printf("Cache directory: %s\n\n", absDir)
	if len(entries) == 0 {
		fmt.Println("No cached .gguf models found.")
		return nil
	}
	fmt.Printf("%-14s %10s  %s\n", "QUANT", "SIZE", "FILE")
	fmt.Println(strings.Repeat("─", 72))
	for _, e := range entries {
		tag := e.Quant
		if e.IsMMProj {
			tag = "MMPROJ"
		}
		fmt.Printf("%-14s %10s  %s\n", tag, formatHumanBytes(e.SizeBytes), e.RelPath)
	}
	fmt.Println(strings.Repeat("─", 72))
	fmt.Printf("Total: %d file(s), %s\n", len(entries), formatHumanBytes(totalBytes))
	return nil
}

func cmdRemove(args []string) error {
	fs := pflag.NewFlagSet("rm", pflag.ExitOnError)
	saveDir := fs.String("save-dir", defaultCacheDir(), "model cache directory")
	all := fs.Bool("all", false, "remove all cached models inside --save-dir")
	yes := fs.BoolP("yes", "y", false, "skip confirmation prompt")
	fs.Parse(args)

	absDir, err := filepath.Abs(*saveDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(absDir); os.IsNotExist(err) {
		fmt.Printf("Cache directory %s does not exist; nothing to remove.\n", absDir)
		return nil
	}

	if !*all && len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore rm [--yes] [--all | <substring-or-relpath>]")
	}

	var targets []string
	var totalBytes int64
	if *all {
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			p := filepath.Join(absDir, e.Name())
			targets = append(targets, p)
			totalBytes += dirSize(p)
		}
	} else {
		needle := strings.ToLower(strings.TrimSpace(fs.Args()[0]))
		_ = filepath.WalkDir(absDir, func(p string, d iofs.DirEntry, walkErr error) error {
			if walkErr != nil || p == absDir {
				return nil
			}
			rel, err := filepath.Rel(absDir, p)
			if err != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if strings.Contains(strings.ToLower(relSlash), needle) {
				// If a parent dir already matched, don't double-list children.
				for _, existing := range targets {
					if strings.HasPrefix(p, existing+string(filepath.Separator)) {
						return nil
					}
				}
				targets = append(targets, p)
				totalBytes += dirSize(p)
				if d.IsDir() {
					return filepath.SkipDir
				}
			}
			return nil
		})
	}

	if len(targets) == 0 {
		fmt.Println("No cached entries matched.")
		return nil
	}

	fmt.Printf("Will remove %d item(s) (%s) from %s:\n", len(targets), formatHumanBytes(totalBytes), absDir)
	for _, t := range targets {
		rel, _ := filepath.Rel(absDir, t)
		fmt.Printf("  - %s\n", filepath.ToSlash(rel))
	}

	if !*yes {
		fmt.Print("Proceed? [y/N]: ")
		line, rerr := stdinReader.ReadString('\n')
		if rerr != nil && strings.TrimSpace(line) == "" {
			fmt.Println("Aborted.")
			return nil
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans != "y" && ans != "yes" {
			fmt.Println("Aborted.")
			return nil
		}
	}

	cleanRoot := filepath.Clean(absDir) + string(filepath.Separator)
	for _, t := range targets {
		cleanTarget := filepath.Clean(t)
		if !strings.HasPrefix(cleanTarget, cleanRoot) {
			return fmt.Errorf("refusing to delete path outside cache dir: %s", t)
		}
		if err := os.RemoveAll(cleanTarget); err != nil {
			return fmt.Errorf("remove %s: %w", t, err)
		}
	}
	fmt.Printf("Removed %d item(s), freed %s.\n", len(targets), formatHumanBytes(totalBytes))
	return nil
}

func dirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(p string, d iofs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += fi.Size()
		}
		return nil
	})
	return total
}

func cmdKeyring(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: spore keyring <list | trust <org> <pubkey-b64> | revoke <org>>")
	}
	kr, err := manifest.DefaultKeyring()
	if err != nil {
		return err
	}
	krPath, _ := manifest.KeyringPath()

	switch args[0] {
	case "list", "ls":
		snap := kr.Snapshot()
		orgs := kr.Orgs()
		fmt.Printf("Keyring: %s\n\n", krPath)
		if len(orgs) == 0 {
			fmt.Println("No publisher keys pinned yet.")
			return nil
		}
		fmt.Printf("%-24s  %s\n", "ORG", "ED25519 PUBLIC KEY (BASE64)")
		fmt.Println(strings.Repeat("─", 72))
		for _, org := range orgs {
			fmt.Printf("%-24s  %s\n", org, snap[org])
		}
		return nil
	case "trust", "pin":
		if len(args) < 3 {
			return fmt.Errorf("usage: spore keyring trust <org> <pubkey-b64>")
		}
		org := strings.TrimSpace(args[1])
		pub := strings.TrimSpace(args[2])
		raw, err := base64.StdEncoding.DecodeString(pub)
		if err != nil || len(raw) != 32 {
			return fmt.Errorf("invalid Ed25519 base64 public key (expected 32 decoded bytes)")
		}
		if err := kr.Pin(org, pub); err != nil {
			return err
		}
		fmt.Printf("Pinned publisher key for %q -> %s\n", org, pub)
		return nil
	case "revoke", "rm", "remove":
		if len(args) < 2 {
			return fmt.Errorf("usage: spore keyring revoke <org>")
		}
		org := strings.TrimSpace(args[1])
		removed, err := kr.Revoke(org)
		if err != nil {
			return err
		}
		if !removed {
			return fmt.Errorf("org %q is not in keyring", org)
		}
		fmt.Printf("Revoked pinned key for %q.\n", org)
		return nil
	default:
		return fmt.Errorf("unknown keyring action %q (use list, trust, or revoke)", args[0])
	}
}

func cmdStats(args []string) error {
	fs := pflag.NewFlagSet("stats", pflag.ExitOnError)
	reset := fs.Bool("reset", false, "reset local lifetime statistics")
	fs.Parse(args)

	p, err := stats.DefaultPath()
	if err != nil {
		return err
	}
	if *reset {
		if err := stats.Save(p, stats.Lifetime{}); err != nil {
			return err
		}
		fmt.Println("Reset local lifetime stats.")
		return nil
	}
	lt, err := stats.Load(p)
	if err != nil {
		return err
	}
	ratio := stats.ShareRatio(lt.TotalUploadedBytes, lt.TotalDownloadedBytes)
	fmt.Println("─────────────────────────────────────────────")
	fmt.Println(" spore Local Swarm Contribution")
	fmt.Println("─────────────────────────────────────────────")
	fmt.Printf(" Uploaded      : %s\n", formatHumanBytes(lt.TotalUploadedBytes))
	fmt.Printf(" Downloaded    : %s\n", formatHumanBytes(lt.TotalDownloadedBytes))
	if ratio > 0 {
		fmt.Printf(" Share Ratio   : %.2fx\n", ratio)
	} else {
		fmt.Printf(" Share Ratio   : n/a\n")
	}
	fmt.Printf(" Models Pulled : %d\n", lt.ModelsPulled)
	fmt.Printf(" Sessions      : %d\n", lt.Sessions)
	fmt.Printf(" Peak Peers    : %d\n", lt.PeakPeers)
	if lt.LastSessionAt != "" {
		fmt.Printf(" Last Active   : %s\n", lt.LastSessionAt)
	}
	fmt.Println("─────────────────────────────────────────────")
	return nil
}

// discoverAutoCacheDirs finds existing local GGUF model libraries (LM Studio,
// spore cache, Hugging Face hub) for `seed-cache --auto`.
func discoverAutoCacheDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	candidates := []string{
		filepath.Join(home, ".lmstudio", "models"),
		filepath.Join(home, ".cache", "lm-studio", "models"),
		filepath.Join(home, ".cache", "spore"),
		filepath.Join(home, ".spore", "pins"),
		filepath.Join(home, ".cache", "huggingface", "hub"),
	}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, filepath.Join(home, "Library", "Caches", "lm-studio", "models"))
	}
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			candidates = append(candidates, filepath.Join(localAppData, "LM Studio", "models"))
		}
	}
	seen := make(map[string]bool)
	var found []string
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		key := strings.ToLower(abs)
		if seen[key] {
			continue
		}
		if st, err := os.Stat(abs); err == nil && st.IsDir() {
			seen[key] = true
			found = append(found, abs)
		}
	}
	return found
}

func cmdDaemon(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: spore daemon <install | uninstall | status> [flags]")
	}
	action := args[0]
	fs := pflag.NewFlagSet("daemon", pflag.ExitOnError)
	dir := fs.String("dir", "", "directory to seed (omit with --auto to scan LM Studio / local caches)")
	auto := fs.Bool("auto", true, "automatically seed discovered LM Studio / local GGUF cache folders")
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated manifest index mirrors or local dirs")
	maxUp := fs.Int("max-upload", config.LoadGlobal().UploadCapKBps(), "background upload cap in KB/s (0 = unlimited)")
	maxUpMB := fs.Float64("max-upload-mbps", -1, "background upload cap in MB/s (0 = unlimited; overrides --max-upload)")
	port := fs.Int("port", 6881, "BitTorrent listen port")
	lanOnly := fs.Bool("lan-only", false, "restrict daemon to LAN multicast & private peers only")
	dryRun := fs.Bool("dry-run", false, "print the generated service unit/command without installing")
	fs.Parse(args[1:])
	if fs.Changed("max-upload-mbps") && *maxUpMB >= 0 {
		if *maxUpMB == 0 {
			*maxUp = 0
		} else {
			*maxUp = int(math.Round(*maxUpMB * 1024.0))
		}
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.Abs(exe)

	seedArgs := []string{"seed-cache", "--index", *indexURL, "--max-upload", strconv.Itoa(*maxUp), "--port", strconv.Itoa(*port)}
	if *dir != "" {
		absDir, err := filepath.Abs(*dir)
		if err != nil {
			return err
		}
		seedArgs = append(seedArgs, "--dir", absDir)
	} else if *auto {
		seedArgs = append(seedArgs, "--auto")
	}
	if *lanOnly {
		seedArgs = append(seedArgs, "--lan-only")
	}

	switch runtime.GOOS {
	case "windows":
		return daemonWindows(action, exe, seedArgs, *dryRun)
	case "darwin":
		return daemonDarwin(action, exe, seedArgs, *dryRun)
	default:
		return daemonLinux(action, exe, seedArgs, *dryRun)
	}
}

func daemonWindows(action, exe string, seedArgs []string, dryRun bool) error {
	const taskName = "spore-seeder"
	switch action {
	case "install":
		quotedArgs := make([]string, 0, len(seedArgs)+1)
		quotedArgs = append(quotedArgs, fmt.Sprintf(`"%s"`, exe))
		for _, a := range seedArgs {
			if strings.ContainsAny(a, " \t") {
				quotedArgs = append(quotedArgs, fmt.Sprintf(`"%s"`, a))
			} else {
				quotedArgs = append(quotedArgs, a)
			}
		}
		tr := strings.Join(quotedArgs, " ")
		schArgs := []string{"/Create", "/F", "/SC", "ONLOGON", "/TN", taskName, "/TR", tr}
		if dryRun {
			fmt.Printf("schtasks %s\n", strings.Join(schArgs, " "))
			return nil
		}
		cmd := exec.Command("schtasks", schArgs...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("create scheduled task: %w", err)
		}
		fmt.Printf("Installed Windows background seeder task %q (starts on logon).\n", taskName)
		fmt.Printf("Start now with: schtasks /Run /TN %s\n", taskName)
		return nil
	case "uninstall":
		if dryRun {
			fmt.Printf("schtasks /Delete /F /TN %s\n", taskName)
			return nil
		}
		cmd := exec.Command("schtasks", "/Delete", "/F", "/TN", taskName)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	case "status":
		cmd := exec.Command("schtasks", "/Query", "/TN", taskName, "/FO", "LIST")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	default:
		return fmt.Errorf("unknown daemon action %q (use install, uninstall, or status)", action)
	}
}

func daemonLinux(action, exe string, seedArgs []string, dryRun bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	unitPath := filepath.Join(unitDir, "spore-seeder.service")
	execLine := exe + " " + strings.Join(seedArgs, " ")
	unit := fmt.Sprintf(`[Unit]
Description=spore background GGUF cache seeder
After=network-online.target

[Service]
Type=simple
ExecStart=%s
Restart=on-failure
RestartSec=15

[Install]
WantedBy=default.target
`, execLine)

	switch action {
	case "install":
		if dryRun {
			fmt.Printf("# %s\n%s", unitPath, unit)
			return nil
		}
		if err := os.MkdirAll(unitDir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
			return err
		}
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		if err := exec.Command("systemctl", "--user", "enable", "--now", "spore-seeder.service").Run(); err != nil {
			fmt.Printf("Wrote %s (run `systemctl --user enable --now spore-seeder.service` to start).\n", unitPath)
			return nil
		}
		fmt.Printf("Installed and started systemd user service %s.\n", unitPath)
		return nil
	case "uninstall":
		if dryRun {
			fmt.Printf("rm %s\n", unitPath)
			return nil
		}
		_ = exec.Command("systemctl", "--user", "disable", "--now", "spore-seeder.service").Run()
		if err := os.Remove(unitPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		fmt.Println("Uninstalled spore-seeder systemd user service.")
		return nil
	case "status":
		cmd := exec.Command("systemctl", "--user", "status", "spore-seeder.service")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	default:
		return fmt.Errorf("unknown daemon action %q (use install, uninstall, or status)", action)
	}
}

func daemonDarwin(action, exe string, seedArgs []string, dryRun bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	plistDir := filepath.Join(home, "Library", "LaunchAgents")
	plistPath := filepath.Join(plistDir, "com.spore.seeder.plist")
	var argXML strings.Builder
	argXML.WriteString(fmt.Sprintf("    <string>%s</string>\n", exe))
	for _, a := range seedArgs {
		argXML.WriteString(fmt.Sprintf("    <string>%s</string>\n", a))
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.spore.seeder</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
</dict>
</plist>
`, argXML.String())

	switch action {
	case "install":
		if dryRun {
			fmt.Printf("# %s\n%s", plistPath, plist)
			return nil
		}
		if err := os.MkdirAll(plistDir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
			return err
		}
		_ = exec.Command("launchctl", "unload", plistPath).Run()
		if err := exec.Command("launchctl", "load", "-w", plistPath).Run(); err != nil {
			fmt.Printf("Wrote %s (run `launchctl load -w %s` to start).\n", plistPath, plistPath)
			return nil
		}
		fmt.Printf("Installed and loaded macOS LaunchAgent %s.\n", plistPath)
		return nil
	case "uninstall":
		if dryRun {
			fmt.Printf("launchctl unload %s && rm %s\n", plistPath, plistPath)
			return nil
		}
		_ = exec.Command("launchctl", "unload", "-w", plistPath).Run()
		if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		fmt.Println("Uninstalled com.spore.seeder LaunchAgent.")
		return nil
	case "status":
		cmd := exec.Command("launchctl", "list", "com.spore.seeder")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	default:
		return fmt.Errorf("unknown daemon action %q (use install, uninstall, or status)", action)
	}
}
