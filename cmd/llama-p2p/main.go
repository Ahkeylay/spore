package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	io "io"
	iofs "io/fs"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	generics "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	tstorage "github.com/anacrolix/torrent/storage"

	"github.com/spf13/pflag"

	"llama-p2p/internal/gguf"
	"llama-p2p/internal/manifest"
	"llama-p2p/internal/resolver"
	"llama-p2p/internal/runner"
	"llama-p2p/internal/swarm"
)

var seedCacheHTTP = &http.Client{Timeout: 45 * time.Second}

// defaultIndexURL is the static manifest index mirror served from GitHub raw.
const defaultIndexURL = "https://raw.githubusercontent.com/Ahkeylay/llama-p2p-index/main"

func resolverHTTPGet(url string) ([]byte, error) {
	resp, err := seedCacheHTTP.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, url)
	}
	return io.ReadAll(resp.Body)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "keygen":
		err = cmdKeygen(args)
	case "mint":
		err = cmdMint(args)
	case "verify":
		err = cmdVerify(args)
	case "pull":
		err = cmdPull(args)
	case "info":
		err = cmdInfo(args)
	case "run":
		err = cmdRun(args)
	case "seed":
		err = cmdSeed(args)
	case "seed-cache":
		err = cmdSeedCache(args)
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Print(`llama-p2p — GGUF-aware BitTorrent v2 launcher & inference-tied seeder

Usage:
  llama-p2p keygen [--out publisher.pem]
  llama-p2p mint   --model-id org/model --key publisher.pem [--webseed URL]... <path>
  llama-p2p verify [--trusted-pubkey B64] [--dir ./models] <manifest.json>
  llama-p2p pull   [flags] <target[:QUANT]>
  llama-p2p info   [flags] <target[:QUANT]>       # show release card (quants, mmproj, docs); --readme prints README.md
  llama-p2p run    [flags] <target[:QUANT]> [-- <runner args...>]
  llama-p2p seed   [flags] <file.torrent>
  llama-p2p seed-cache [--dir <path>] [--index <url-or-dir>] [--dry-run]

Examples:
  llama-p2p mint --model-id unsloth/Qwen3.8-27B-GGUF --key pub.pem ./Qwen3.8-27B-GGUF
  llama-p2p run ./Qwen3.8-27B-GGUF.manifest.json:Q4_K_M --bin llama-server -- -ngl 99 -c 32768
  llama-p2p run unsloth/Qwen3.8-27B-GGUF:Q4_K_M --openface https://openface.co -- -ngl 99
  llama-p2p info unsloth/Qwen3.8-27B-GGUF:Q4_K_M --readme
`)
}

// checkTOFU applies Trust-on-First-Use pinning for a verified manifest's
// publisher key. Skipped when --trusted-pubkey pins the run explicitly or
// --allow-key-change intentionally overwrites the stored key.
func checkTOFU(m *manifest.SignedManifest, explicitPin bool, allowKeyChange bool) error {
	if m == nil || explicitPin {
		return nil
	}
	org := manifest.OrgFromModelID(m.Payload.ModelID)
	kr, err := manifest.DefaultKeyring()
	if err != nil {
		return err
	}
	if allowKeyChange {
		if pinned, ok := kr.Get(org); ok && pinned != m.PubKeyEd25519 {
			fmt.Fprintf(os.Stderr, "[llama-p2p] --allow-key-change: updating pinned key for %s\n", org)
		}
		return kr.Pin(org, m.PubKeyEd25519)
	}
	status, err := kr.CheckOrPin(org, m.PubKeyEd25519)
	if err != nil {
		return err
	}
	if status == manifest.KeyStatusPinned {
		fmt.Fprintf(os.Stderr, "[llama-p2p] TOFU: pinned publisher key for %s (trust on first use)\n", org)
	}
	return nil
}

func cmdKeygen(args []string) error {
	fs := pflag.NewFlagSet("keygen", pflag.ExitOnError)
	out := fs.String("out", "publisher.pem", "output path for Ed25519 private key PEM")
	fs.Parse(args)

	pub, err := manifest.GenerateKeypair(*out)
	if err != nil {
		return err
	}
	fmt.Printf("Saved private key -> %s\n", *out)
	fmt.Printf("Public key (base64, share publicly): %s\n", pub)
	return nil
}

func cmdMint(args []string) error {
	fs := pflag.NewFlagSet("mint", pflag.ExitOnError)
	modelID := fs.String("model-id", "", "canonical model identifier (e.g. unsloth/Qwen3.8-27B-GGUF)")
	keyPath := fs.String("key", "", "Ed25519 private key PEM path")
	publisher := fs.String("publisher", "", "optional publisher handle")
	torrentURL := fs.String("torrent-url", "", "optional public URL where the .torrent will be mirrored")
	pieceMB := fs.Int64("piece-mb", 0, "piece size in MiB (power of 2, 0 = auto)")
	outDir := fs.String("out-dir", ".", "output directory for .torrent and .manifest.json")
	var webSeeds []string
	var trackers []string
	fs.StringArrayVar(&webSeeds, "webseed", nil, "HTTP BEP-19 WebSeed mirror URL (repeatable)")
	fs.StringArrayVar(&trackers, "tracker", nil, "BitTorrent tracker URL (repeatable)")
	fs.Parse(args)

	if *modelID == "" || *keyPath == "" || len(fs.Args()) < 1 {
		return fmt.Errorf("usage: llama-p2p mint --model-id org/model --key key.pem <file-or-dir>")
	}

	targetPath := fs.Args()[0]
	fmt.Fprintf(os.Stderr, "[llama-p2p] hashing BEP-52 Merkle trees & SHA-256 digests for %s...\n", targetPath)

	res, err := swarm.BuildHybridTorrent(targetPath, *pieceMB<<20, webSeeds, trackers)
	if err != nil {
		return err
	}

	var recs []manifest.FileRecord
	for _, mf := range res.Files {
		pf, isGGUF := gguf.InspectFile(mf.RelPath, mf.Size)
		rec := manifest.FileRecord{
			Path:       mf.RelPath,
			Size:       mf.Size,
			SHA256:     mf.SHA256,
			Quant:      "ASSET",
			ShardIndex: 1,
			ShardCount: 1,
		}
		if manifest.IsReleaseDoc(mf.RelPath) {
			// Release docs (README.md, PDFs, config.json) ship in the torrent
			// and manifest but are excluded from quant selection & summaries.
			rec.IsDoc = true
		}
		if isGGUF {
			rec.Quant = pf.Quant
			rec.ShardIndex = pf.ShardIndex
			rec.ShardCount = pf.ShardCount
			rec.IsMMProj = pf.IsMMProj
		}
		recs = append(recs, rec)
	}

	quants, mmprojs := manifest.BuildQuantSummaries(recs)
	trList := trackers
	if len(trList) == 0 {
		trList = swarm.DefaultTrackers
	}

	payload := manifest.Payload{
		Schema:      manifest.SchemaV1,
		ModelID:     *modelID,
		InfoHashV1:  res.InfoHashV1,
		InfoHashV2:  res.InfoHashV2,
		PieceLength: res.PieceLength,
		Magnet:      res.Magnet,
		TorrentURL:  *torrentURL,
		WebSeeds:    webSeeds,
		Trackers:    trList,
		Files:       recs,
		Quants:      quants,
		MMProjFiles: mmprojs,
	}

	signed, err := manifest.Sign(payload, *keyPath, *publisher)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	baseName := strings.ReplaceAll(*modelID, "/", "__")
	torrentOut := filepath.Join(*outDir, baseName+".torrent")
	manifestOut := filepath.Join(*outDir, baseName+".manifest.json")

	if err := os.WriteFile(torrentOut, res.TorrentBytes, 0o644); err != nil {
		return err
	}
	if err := manifest.SaveFile(manifestOut, signed); err != nil {
		return err
	}

	fmt.Printf("Wrote torrent  -> %s\n", torrentOut)
	fmt.Printf("Wrote manifest -> %s\n", manifestOut)
	fmt.Printf("InfoHash v2    -> %s\n", res.InfoHashV2)
	fmt.Printf("Quants indexed -> %d\n", len(quants))
	for _, q := range quants {
		fmt.Printf("  - %-12s %d shard(s)  %.2f GB  (~%.1f GB VRAM)\n",
			q.Quant, len(q.Files), float64(q.TotalBytes)/(1024*1024*1024), q.ApproxVRAMGB)
	}
	return nil
}

func cmdVerify(args []string) error {
	fs := pflag.NewFlagSet("verify", pflag.ExitOnError)
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	dir := fs.String("dir", "", "optional local directory to SHA-256 verify present files")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for this model's org")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: llama-p2p verify [--trusted-pubkey B64] [--dir ./models] <manifest.json>")
	}

	m, err := manifest.LoadFile(fs.Args()[0])
	if err != nil {
		return err
	}
	if err := manifest.Verify(m, *trusted); err != nil {
		return err
	}
	fmt.Printf("[OK] Ed25519 signature valid for %s (pubkey=%s)\n", m.Payload.ModelID, m.PubKeyEd25519)
	if err := checkTOFU(m, *trusted != "", *allowKeyChange); err != nil {
		return err
	}

	if *dir != "" {
		checked := 0
		for _, f := range m.Payload.Files {
			diskPath := filepath.Join(*dir, filepath.FromSlash(f.Path))
			if _, err := os.Stat(diskPath); err != nil {
				continue
			}
			got, err := gguf.SHA256File(diskPath)
			if err != nil {
				return err
			}
			if got != f.SHA256 {
				return fmt.Errorf("SHA-256 MISMATCH on %s: got %s, want %s", f.Path, got, f.SHA256)
			}
			fmt.Printf("[OK] SHA-256 verified: %s\n", f.Path)
			checked++
		}
		if checked == 0 {
			fmt.Println("No matching files found in --dir to hash-check.")
		}
	}
	return nil
}

func cmdPull(args []string) error {
	fs := pflag.NewFlagSet("pull", pflag.ExitOnError)
	quant := fs.String("quant", "", "quant filter (e.g. Q4_K_M, UD-IQ4_XS)")
	saveDir := fs.String("save-dir", defaultCacheDir(), "model download & seeding cache directory")
	indexURL := fs.String("index", defaultIndexURL, "static Git/HTTP manifest index URL or local dir")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file (empty to disable)")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	mmproj := fs.Bool("mmproj", false, "also download paired vision mmproj GGUF if present")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for this model's org")
	seed := fs.Bool("seed", false, "keep seeding after download completes")
	maxUp := fs.Int("max-upload", 2048, "upload cap in KB/s (0 = unlimited)")
	port := fs.Int("port", 6881, "BitTorrent listen port")
	skipSHA := fs.Bool("skip-sha256", false, "skip extra post-download SHA-256 pass")
	var peers []string
	fs.StringArrayVar(&peers, "peer", nil, "direct peer address host:port to connect to (repeatable)")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: llama-p2p pull [flags] <target[:QUANT]>")
	}

	rawTarget, inlineQuant := gguf.ParseTarget(fs.Args()[0])
	q := *quant
	if q == "" {
		q = inlineQuant
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := resolver.Resolve(rawTarget, resolver.Options{
		IndexURL:      *indexURL,
		OpenFaceAPI:   *openFace,
		TrustedPubKey: *trusted,
	})
	if err != nil {
		return err
	}
	if err := checkTOFU(res.Manifest, *trusted != "", *allowKeyChange); err != nil {
		return err
	}

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:       *saveDir,
		ListenPort:    *port,
		MaxUploadKBps: *maxUp,
		Seed:          *seed,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	pulled, err := eng.PullGGUF(ctx, res.Spec, q, *mmproj, res.WebSeeds, peers)
	if err != nil {
		return err
	}

	if !*skipSHA && res.Manifest != nil {
		if err := verifyPulledHashes(res.Manifest, pulled.LocalFiles); err != nil {
			return err
		}
	}

	fmt.Printf("Primary GGUF -> %s\n", pulled.LocalPrimaryPath)
	if pulled.LocalMMProjPath != "" {
		fmt.Printf("MMProj GGUF  -> %s\n", pulled.LocalMMProjPath)
	}

	if *seed {
		fmt.Fprintln(os.Stderr, "[llama-p2p] seeding active (Ctrl+C to stop)...")
		swarm.LogSeedingLoop(ctx, pulled.Torrent)
	}
	return nil
}

func cmdInfo(args []string) error {
	fs := pflag.NewFlagSet("info", pflag.ExitOnError)
	indexURL := fs.String("index", defaultIndexURL, "static Git/HTTP manifest index URL or local dir")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file (empty to disable)")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	showReadme := fs.Bool("readme", false, "selectively download only README.md and print it to stdout")
	port := fs.Int("port", 6881, "BitTorrent listen port (used with --readme)")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for this model's org")
	var peers []string
	fs.StringArrayVar(&peers, "peer", nil, "direct peer address host:port to connect to (repeatable, used with --readme)")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: llama-p2p info [flags] <target[:QUANT]>")
	}

	// Signature is verified inside the resolver whenever a manifest is present.
	rawTarget, _ := gguf.ParseTarget(fs.Args()[0])
	res, err := resolver.Resolve(rawTarget, resolver.Options{
		IndexURL:      *indexURL,
		OpenFaceAPI:   *openFace,
		TrustedPubKey: *trusted,
	})
	if err != nil {
		return err
	}

	m := res.Manifest
	if m == nil {
		fmt.Printf("Model    : %s\n", rawTarget)
		fmt.Printf("Source   : %s\n", res.Source)
		if res.Spec != nil {
			fmt.Printf("InfoHash : v2=%s v1=%s\n", res.Spec.InfoHash.HexString(), res.Spec.InfoHash.HexString())
		}
		fmt.Println("(no signed manifest — quant/doc details unavailable)")
	} else {
		if err := checkTOFU(m, *trusted != "", *allowKeyChange); err != nil {
			return err
		}
		p := m.Payload
		fmt.Println("─────────────────────────────────────────────")
		fmt.Printf(" Model   : %s\n", p.ModelID)
		if m.Publisher != "" {
			fmt.Printf(" Publisher: %s\n", m.Publisher)
		}
		fmt.Printf(" Pubkey  : %s\n", m.PubKeyEd25519)
		fmt.Printf(" Hash v2 : %s\n", p.InfoHashV2)
		fmt.Printf(" Hash v1 : %s\n", p.InfoHashV1)

		if len(p.Quants) > 0 {
			fmt.Println("\n Quants:")
			fmt.Printf("   %-12s %6s %10s %12s\n", "QUANT", "FILES", "SIZE (GB)", "VRAM (~GB)")
			for _, q := range p.Quants {
				fmt.Printf("   %-12s %6d %10.2f %12.1f\n",
					q.Quant, len(q.Files), float64(q.TotalBytes)/(1024*1024*1024), q.ApproxVRAMGB)
			}
		}

		var mmprojs, docs []manifest.FileRecord
		for _, f := range p.Files {
			switch {
			case f.IsDoc || manifest.IsReleaseDoc(f.Path):
				docs = append(docs, f)
			case f.IsMMProj:
				mmprojs = append(mmprojs, f)
			}
		}
		if len(mmprojs) > 0 {
			fmt.Println("\n Vision mmproj adapters:")
			for _, f := range mmprojs {
				fmt.Printf("   - %s  (%.2f GB)\n", f.Path, float64(f.Size)/(1024*1024*1024))
			}
		}
		if len(docs) > 0 {
			fmt.Println("\n Release docs:")
			for _, f := range docs {
				fmt.Printf("   - %s  (%d bytes)\n", f.Path, f.Size)
			}
		}
		fmt.Println("─────────────────────────────────────────────")
	}

	if *showReadme {
		if res.Spec == nil {
			return fmt.Errorf("--readme requires a resolvable torrent spec")
		}
		if err := printReadme(res, *port, peers); err != nil {
			return err
		}
	}
	return nil
}

// printReadme downloads ONLY README.md from the swarm (every other file, including
// all .gguf shards, is cancelled) into a temp dir, prints it, then removes the dir.
func printReadme(res *resolver.Resolved, port int, peers []string) error {
	tmpDir, err := os.MkdirTemp("", "llama-p2p-readme-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:    tmpDir,
		ListenPort: port,
		Seed:       false,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	localPath, err := eng.PullReadme(ctx, res.Spec, res.WebSeeds, peers)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

func cmdRun(args []string) error {
	// Split flags before "--" from passthrough runner arguments after "--"
	var ownArgs, runnerArgs []string
	for i, a := range args {
		if a == "--" {
			ownArgs = args[:i]
			runnerArgs = args[i+1:]
			break
		}
	}
	if ownArgs == nil && runnerArgs == nil {
		ownArgs = args
	}

	fs := pflag.NewFlagSet("run", pflag.ExitOnError)
	quant := fs.String("quant", "", "quant filter (e.g. Q4_K_M, UD-IQ4_XS)")
	saveDir := fs.String("save-dir", defaultCacheDir(), "model download & seeding cache directory")
	indexURL := fs.String("index", defaultIndexURL, "static Git/HTTP manifest index URL or local dir")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file (empty to disable)")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	mmproj := fs.Bool("mmproj", false, "also download and pass --mmproj vision file")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for this model's org")
	noSeed := fs.Bool("no-seed", false, "disable background seeding during inference")
	maxUp := fs.Int("max-upload", 2048, "background seeding upload cap in KB/s (0 = unlimited)")
	port := fs.Int("port", 6881, "BitTorrent listen port")
	bin := fs.String("bin", "llama-server", "inference runner binary; auto-detected from PATH, $LLAMA_P2P_BIN, LM Studio/Docker/Homebrew installs when omitted (llama-server, llama-cli, ik_llama, strata)")
	modelFlag := fs.String("model-flag", "-m", "flag used by runner for model path")
	mmprojFlag := fs.String("mmproj-flag", "--mmproj", "flag used by runner for vision mmproj path")
	skipSHA := fs.Bool("skip-sha256", false, "skip extra post-download SHA-256 pass")
	var peers []string
	fs.StringArrayVar(&peers, "peer", nil, "direct peer address host:port to connect to (repeatable)")
	fs.Parse(ownArgs)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: llama-p2p run [flags] <target[:QUANT]> [-- <runner args...>]")
	}

	rawTarget, inlineQuant := gguf.ParseTarget(fs.Args()[0])
	q := *quant
	if q == "" {
		q = inlineQuant
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := resolver.Resolve(rawTarget, resolver.Options{
		IndexURL:      *indexURL,
		OpenFaceAPI:   *openFace,
		TrustedPubKey: *trusted,
	})
	if err != nil {
		return err
	}
	if err := checkTOFU(res.Manifest, *trusted != "", *allowKeyChange); err != nil {
		return err
	}

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:       *saveDir,
		ListenPort:    *port,
		MaxUploadKBps: *maxUp,
		Seed:          !*noSeed,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	pulled, err := eng.PullGGUF(ctx, res.Spec, q, *mmproj, res.WebSeeds, peers)
	if err != nil {
		return err
	}

	if !*skipSHA && res.Manifest != nil {
		if err := verifyPulledHashes(res.Manifest, pulled.LocalFiles); err != nil {
			return err
		}
	}

	if !*noSeed {
		fmt.Fprintf(os.Stderr, "[llama-p2p] inference-tied background seeder active (cap: %d KB/s)\n", *maxUp)
		go swarm.LogSeedingLoop(ctx, pulled.Torrent)
	}

	return runner.Run(ctx, runner.LaunchConfig{
		Binary:     *bin,
		ModelFlag:  *modelFlag,
		MMProjFlag: *mmprojFlag,
		ModelPath:  pulled.LocalPrimaryPath,
		MMProjPath: pulled.LocalMMProjPath,
		ExtraArgs:  runnerArgs,
	})
}

func cmdSeed(args []string) error {
	fs := pflag.NewFlagSet("seed", pflag.ExitOnError)
	dataDir := fs.String("data-dir", ".", "parent directory containing the minted file/folder")
	maxUp := fs.Int("max-upload", 4096, "upload cap in KB/s (0 = unlimited)")
	port := fs.Int("port", 6881, "BitTorrent listen port")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: llama-p2p seed [--data-dir ./dir] <file.torrent>")
	}

	res, err := resolver.Resolve(fs.Args()[0], resolver.Options{})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:       *dataDir,
		ListenPort:    *port,
		MaxUploadKBps: *maxUp,
		Seed:          true,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	t, err := eng.SeedDirectory(ctx, res.Spec)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "[llama-p2p] seeding %s (cap: %d KB/s, Ctrl+C to stop)...\n", t.Name(), *maxUp)
	swarm.LogSeedingLoop(ctx, t)
	return nil
}

func cmdSeedCache(args []string) error {
	fs := pflag.NewFlagSet("seed-cache", pflag.ExitOnError)
	rootDir := fs.String("dir", ".", "root directory to scan recursively for existing .gguf files")
	indexURL := fs.String("index", defaultIndexURL, "static manifest index: local dir of .manifest.json files, or HTTP base with optional index.json listing")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	maxUp := fs.Int("max-upload", 4096, "upload cap in KB/s (0 = unlimited)")
	port := fs.Int("port", 6881, "BitTorrent listen port for the shared seeder client")
	dryRun := fs.Bool("dry-run", false, "scan, match & verify only; do not open any sockets")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for mismatched orgs")
	fs.Parse(args)
	if *indexURL == "" {
		return fmt.Errorf("usage: llama-p2p seed-cache --dir <path> --index <url-or-dir> [--dry-run]")
	}

	// 1. Scan local .gguf files
	absRoot, err := filepath.Abs(*rootDir)
	if err != nil {
		return err
	}
	type localGGUF struct {
		name string
		size int64
		path string
	}
	byName := make(map[string][]localGGUF)
	err = filepath.WalkDir(absRoot, func(p string, d iofs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil // skip unreadable subtrees rather than aborting a huge cache scan
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".gguf") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		lg := localGGUF{name: d.Name(), size: info.Size(), path: p}
		byName[strings.ToLower(lg.name)] = append(byName[lg.name], lg)
		return nil
	})
	if err != nil {
		return err
	}
	localCount := 0
	for _, v := range byName {
		localCount += len(v)
	}
	fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: found %d .gguf file(s) under %s\n", localCount, absRoot)

	// 2. Collect manifests from the index
	manifests, err := loadIndexManifests(*indexURL)
	if err != nil {
		return err
	}

	type seedJob struct {
		spec     *torrent.TorrentSpec
		dataDir  string
		diskPath string
		name     string
	}
	var jobs []seedJob
	matched := 0

	// 3-4. Match manifest files by filename + size, then full SHA-256
	for _, m := range manifests {
		if err := manifest.Verify(m, *trusted); err != nil {
			fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: skipping %s (signature: %v)\n", m.Payload.ModelID, err)
			continue
		}
		if err := checkTOFU(m, *trusted != "", *allowKeyChange); err != nil {
			fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: skipping %s (%v)\n", m.Payload.ModelID, err)
			continue
		}
		for _, rec := range m.Payload.Files {
			base := strings.ToLower(path.Base(filepath.FromSlash(rec.Path)))
			cands, ok := byName[base]
			if !ok {
				continue
			}
			var hit localGGUF
			found := false
			for _, c := range cands {
				if c.size == rec.Size {
					hit = c
					found = true
					break
				}
			}
			if !found {
				continue
			}

			fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: hashing %s ...\n", hit.path)
			got, err := gguf.SHA256File(hit.path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: hash error on %s: %v\n", hit.path, err)
				continue
			}
			if got != rec.SHA256 {
				fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: SHA-256 MISMATCH for %s, skipping\n", rec.Path)
				continue
			}
			matched++
			quant := rec.Quant
			if quant == "" {
				quant = rec.Path
			}
			fmt.Printf("[MATCH] %s  quant=%s  file=%s  size=%.2f GB\n",
				m.Payload.ModelID, quant, rec.Path, float64(rec.Size)/(1024*1024*1024))
			if *dryRun {
				continue
			}
			if m.Payload.TorrentURL != "" {
				if b, herr := resolverHTTPGet(m.Payload.TorrentURL); herr == nil {
					if mi, merr := metainfo.Load(bytes.NewReader(b)); merr == nil {
						if spec, serr := torrent.TorrentSpecFromMetaInfoErr(mi); serr == nil {
							jobs = append(jobs, seedJob{spec: spec, dataDir: filepath.Dir(hit.path), diskPath: hit.path, name: hit.name})
							continue
						}
					}
				}
			}
			if m.Payload.Magnet != "" {
				spec, serr := torrent.TorrentSpecFromMagnetUri(m.Payload.Magnet)
				if serr != nil {
					continue
				}
				// Magnet-only specs carry no info dict. Rebuild it from the local
				// files (SHA-256 already verified per record) mirroring the mint
				// layout, so seeding works with zero peers and no DHT metadata.
				if len(spec.InfoBytes) == 0 {
					cands := make(map[string][]swarm.LocalFileCandidate, len(byName))
					for k, v := range byName {
						cs := make([]swarm.LocalFileCandidate, 0, len(v))
						for _, c := range v {
							cs = append(cs, swarm.LocalFileCandidate{Name: c.name, Size: c.size, Path: c.path})
						}
						cands[k] = cs
					}
					infoBytes, ih, aerr := swarm.RebuildLocalInfo(m.Payload, absRoot, cands)
					if aerr != nil {
						fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: cannot rebuild info dict for %s: %v\n", m.Payload.ModelID, aerr)
						continue
					}
					if ih != spec.InfoHash.HexString() {
						fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: infohash mismatch rebuilding %s (got %s want %s)\n", m.Payload.ModelID, ih, spec.InfoHash.HexString())
						continue
					}
					spec.InfoBytes = infoBytes
				}
				jobs = append(jobs, seedJob{spec: spec, dataDir: absRoot, diskPath: hit.path, name: hit.name})
			}
		}
	}

	fmt.Printf("seed-cache: %d file(s) matched and SHA-256 verified.\n", matched)
	if *dryRun {
		fmt.Println("dry-run mode: no sockets opened, nothing seeded.")
		return nil
	}
	if matched == 0 {
		fmt.Println("Nothing to seed.")
		return nil
	}
	if len(jobs) == 0 {
		return fmt.Errorf("matched %d file(s) but no torrents could be resolved from the manifests (missing magnet/torrent-url)", matched)
	}

	// 6. One shared client, zero-copy seeding (torrents point at existing files' parent dirs)
	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:       absRoot,
		ListenPort:    *port,
		MaxUploadKBps: *maxUp,
		Seed:          true,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Zero-copy seeding: per-torrent storage rooted at the existing file's parent
	// directory with a path maker resolving straight to the on-disk file, so the
	// torrent reads/serves the cache file in place without moving or copying bytes.
	byInfoHash := make(map[string]tstorage.ClientImplCloser)
	defer func() {
		for _, c := range byInfoHash {
			c.Close()
		}
	}()

	var live []*torrent.Torrent
	for _, j := range jobs {
		spec := *j.spec
		diskPath := j.diskPath
		ihKey := spec.InfoHash.HexString()
		storage, ok := byInfoHash[ihKey]
		if !ok {
			// Zero-copy: ClientBaseDir is the scan root; the path maker returns the
			// matched file's path relative to that root so the torrent serves the
			// cache file in place. In-memory piece completion avoids the bolt-backed
			// completion db (which can time out / fail to lock on a shared or
			// read-only cache dir); seeding only hashes existing pieces.
			relPath, rerr := filepath.Rel(j.dataDir, diskPath)
			if rerr != nil {
				fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: cannot relativize %s under %s: %v\n", diskPath, j.dataDir, rerr)
				continue
			}
			relPath = filepath.ToSlash(relPath)
			storage = tstorage.NewFileOpts(tstorage.NewFileClientOpts{
				ClientBaseDir:   j.dataDir,
				UsePartFiles:    generics.Some(false),
				KeepFileModes:   true,
				PieceCompletion: tstorage.NewMapPieceCompletion(),
				FilePathMaker: func(tstorage.FilePathMakerOpts) string {
					return relPath
				},
			})
			byInfoHash[ihKey] = storage
		}
		spec.AddTorrentOpts.Storage = storage

		t, err := swarm.AddRawSpec(ctx, eng.Client(), &spec)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: failed to add %s: %v\n", j.name, err)
			continue
		}
		t.VerifyData()
		live = append(live, t)
	}
	if len(live) == 0 {
		return fmt.Errorf("no torrents could be added for %d matched file(s)", matched)
	}
	fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: seeding %d torrent(s) from cache (cap: %d KB/s, Ctrl+C to stop)...\n", len(live), *maxUp)
	swarm.LogAggregateSeeding(ctx, live)
	return nil
}

// loadIndexManifests collects signed manifests from a local index dir (recursive)
// or an HTTP index base (index.json listing, or a directory listing of .manifest.json URLs).
func loadIndexManifests(index string) ([]*manifest.SignedManifest, error) {
	if st, err := os.Stat(index); err == nil && !st.IsDir() {
		m, err := manifest.LoadFile(index)
		if err != nil {
			return nil, err
		}
		return []*manifest.SignedManifest{m}, nil
	}

	if st, err := os.Stat(index); err == nil && st.IsDir() {
		var out []*manifest.SignedManifest
		err = filepath.WalkDir(index, func(p string, d iofs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".manifest.json") &&
				!strings.HasSuffix(strings.ToLower(d.Name()), ".json") {
				return nil
			}
			m, err := manifest.LoadFile(p)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: bad manifest %s: %v\n", p, err)
				return nil
			}
			out = append(out, m)
			return nil
		})
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: loaded %d manifest(s) from local index %s\n", len(out), index)
		return out, nil
	}

	// Remote HTTP index
	base := strings.TrimRight(index, "/")
	var names []string
	if b, err := resolverHTTPGet(base + "/index.json"); err == nil {
		var listing struct {
			Manifests []string `json:"manifests"`
			Files     []string `json:"files"`
		}
		if json.Unmarshal(b, &listing) == nil {
			names = append(names, listing.Manifests...)
			names = append(names, listing.Files...)
		}
	} else {
		if b, err := resolverHTTPGet(base + "/manifests/"); err == nil {
			re := regexp.MustCompile(`href="([^"]+\.manifest\.json)"`)
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				names = append(names, base+"/manifests/"+m[1])
			}
		}
	}
	var out []*manifest.SignedManifest
	for _, n := range names {
		if !strings.HasPrefix(n, "http://") && !strings.HasPrefix(n, "https://") {
			n = base + "/" + strings.TrimLeft(n, "/")
		}
		b, err := resolverHTTPGet(n)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: fetch %s: %v\n", n, err)
			continue
		}
		m, err := manifest.ParseBytes(b)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: bad manifest %s: %v\n", n, err)
			continue
		}
		out = append(out, m)
	}
	fmt.Fprintf(os.Stderr, "[llama-p2p] seed-cache: loaded %d manifest(s) from HTTP index %s\n", len(out), base)
	return out, nil
}

func verifyPulledHashes(m *manifest.SignedManifest, localFiles map[string]string) error {
	for rel, diskPath := range localFiles {
		want, ok := m.ExpectedSHA256(rel)
		if !ok {
			continue
		}
		fmt.Fprintf(os.Stderr, "[llama-p2p] verifying SHA-256 for %s...\n", rel)
		got, err := gguf.SHA256File(diskPath)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("SHA-256 MISMATCH on %s: got %s, want %s", rel, got, want)
		}
	}
	fmt.Fprintln(os.Stderr, "[llama-p2p] all manifest SHA-256 hashes verified.")
	return nil
}

func defaultCacheDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "./llama-p2p-cache"
	}
	return filepath.Join(home, ".cache", "llama-p2p")
}