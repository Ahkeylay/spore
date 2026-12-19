package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	tstorage "github.com/anacrolix/torrent/storage"
	"github.com/spf13/pflag"

	"spore/internal/config"
	"spore/internal/gguf"
	"spore/internal/hf"
	"spore/internal/hw"
	"spore/internal/manifest"
	"spore/internal/swarm"
)

// cmdServe launches an OpenAI-compatible local server (default :11435) using
// Auto-Tune / saved presets while seeding in the background, giving users a
// clean endpoint to plug straight into Pi, Cursor, Claude Code, Codex, or Open WebUI.
func cmdServe(args []string) error {
	enableANSI()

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

	globalCfg := config.LoadGlobal()

	fs := pflag.NewFlagSet("serve", pflag.ExitOnError)
	quant := fs.String("quant", "", "quant filter (e.g. Q4_K_M or 'auto')")
	saveDir := fs.String("save-dir", defaultCacheDir(), "model download cache directory")
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated static manifest index mirrors or local dirs")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file")
	hfFallback := fs.Bool("hf-fallback", true, "fall back to Hugging Face + auto-decentralize if not yet in P2P index")
	hfToken := fs.String("hf-token", os.Getenv("HF_TOKEN"), "optional Hugging Face bearer token")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	swarmName := fs.String("swarm", "", "optional private team swarm profile")
	mmproj := fs.Bool("mmproj", false, "also download and pass --mmproj vision file")
	allowKeyChange := fs.Bool("allow-key-change", false, "update TOFU keyring for org")
	noSeed := fs.Bool("no-seed", !globalCfg.AutoSeed, "disable background seeding while serving")
	lanOnly := fs.Bool("lan-only", false, "LAN/air-gapped mode")
	maxUp := fs.Int("max-upload", globalCfg.UploadCapKBps(), "background seeding upload cap in KB/s")
	maxUpMB := fs.Float64("max-upload-mbps", -1, "background seeding upload cap in MB/s (0 = unlimited; overrides --max-upload)")
	btPort := fs.Int("bt-port", 6881, "BitTorrent listen port")
	apiPort := fs.Int("port", 11435, "OpenAI-compatible HTTP server port")
	bin := fs.String("bin", "", "inference server binary")
	skipSHA := fs.Bool("skip-sha256", false, "skip extra post-download SHA-256 pass")
	var peers []string
	fs.StringArrayVar(&peers, "peer", nil, "direct peer address host:port (repeatable)")
	fs.Parse(ownArgs)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore serve [flags] <local.gguf | target[:auto]> [-- <llama-server args...>]")
	}

	uploadCapKBps := *maxUp
	if fs.Changed("max-upload-mbps") && *maxUpMB >= 0 {
		if *maxUpMB == 0 {
			uploadCapKBps = 0
		} else {
			uploadCapKBps = int(math.Round(*maxUpMB * 1024.0))
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serverBin, err := ensureRunnerBinary(ctx, *bin)
	if err != nil {
		return err
	}

	rawArg := strings.Trim(strings.TrimSpace(fs.Args()[0]), `"'`)
	var modelPath, mmprojPath string
	var cleanupFn func()

	if st, statErr := os.Stat(rawArg); statErr == nil && !st.IsDir() &&
		!strings.HasSuffix(strings.ToLower(rawArg), ".json") &&
		!strings.HasSuffix(strings.ToLower(rawArg), ".torrent") {
		modelPath = rawArg
		if sib := findSiblingMMProj(modelPath); sib != "" {
			mmprojPath = sib
		}
	} else {
		rawTarget, inlineQuant := gguf.ParseTarget(rawArg)
		q := *quant
		if q == "" {
			q = inlineQuant
		}
		if q == "" {
			q = "auto"
		}
		prepared, err := prepareModelForExecution(ctx, execPullOpts{
			RawTarget:      rawTarget,
			Quant:          q,
			SaveDir:        *saveDir,
			IndexURL:       *indexURL,
			OpenFaceAPI:    *openFace,
			HFFallback:     *hfFallback,
			HFToken:        *hfToken,
			TrustedPubKey:  *trusted,
			SwarmName:      *swarmName,
			WantMMProj:     *mmproj,
			AllowKeyChange: *allowKeyChange,
			NoSeed:         *noSeed,
			LANOnly:        *lanOnly,
			MaxUploadKBps:  uploadCapKBps,
			ListenPort:     *btPort,
			PortExplicit:   fs.Changed("bt-port"),
			SkipSHA:        *skipSHA,
			Peers:          peers,
		})
		if err != nil {
			return err
		}
		modelPath = prepared.ModelPath
		mmprojPath = prepared.MMProjPath
		cleanupFn = prepared.Cleanup
	}
	if cleanupFn != nil {
		defer cleanupFn()
	}

	var modelSize int64
	if st, err := os.Stat(modelPath); err == nil {
		modelSize = st.Size()
	}
	prof := hw.Detect()
	preset, isSaved := config.ResolvePreset(prof, modelPath, modelSize, globalCfg)
	modelLabel := filepath.Base(modelPath)

	srv, err := launchChatServer(ctx, serverBin, modelPath, mmprojPath, modelLabel, *apiPort, preset, runnerArgs)
	if err != nil {
		return err
	}
	defer srv.stop()

	modeBadge := "Auto"
	if isSaved && !preset.AutoTune {
		modeBadge = "Tuned"
	}
	title := fitWidth(modelLabel, 39)
	devLine := fitWidth(fmt.Sprintf("Device   : %s · ctx %d · fa %s · %dt", srv.device, preset.ContextSize, preset.FlashAttn, preset.Threads), 62)
	apiLine := fitWidth(fmt.Sprintf("OpenAI   : %s/v1  (api key: none)", srv.apiBase), 62)
	webLine := fitWidth(fmt.Sprintf("Web UI   : %s", srv.apiBase), 62)
	envLine := fitWidth("OPENAI_BASE_URL="+srv.apiBase+"/v1", 60)
	anthLine := fitWidth("ANTHROPIC_BASE_URL="+srv.apiBase, 60)

	fmt.Printf("\n  %s╭──────────────────────────────────────────────────────────────────╮%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %s* SPORE SERVE%s  %s%s%s  %s[%s]%s  %s│%s\n",
		colMint, ansiReset, ansiBold+colGlow, ansiReset, colCream, title, ansiReset, colLavender, fitWidth(modeBadge, 5), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMuted, devLine, ansiReset, colMint, ansiReset)
	if mmprojPath != "" {
		visLine := fitWidth("Vision   : "+filepath.Base(mmprojPath)+" (auto-paired)", 62)
		fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colLavender, visLine, ansiReset, colMint, ansiReset)
	}
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colCream, apiLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colGlow, webLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s├──────────────────────────────────────────────────────────────────┤%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %sConnect Pi, Cursor, Claude Code, Codex, Open WebUI, Continue:%s   %s│%s\n", colMint, ansiReset, colMuted, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s    %s%s%s  %s│%s\n", colMint, ansiReset, ansiBold+colCream, envLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s    %s%s%s  %s│%s\n", colMint, ansiReset, colGlow, anthLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s╰──────────────────────────────────────────────────────────────────╯%s\n\n", colMint, ansiReset)
	fmt.Fprintf(os.Stderr, "  %sServing on %s/v1 (Ctrl+C to stop)...%s\n", colMuted, srv.apiBase, ansiReset)

	select {
	case <-ctx.Done():
		return nil
	case err := <-srv.exitCh:
		if err != nil && ctx.Err() == nil {
			return fmt.Errorf("llama-server exited unexpectedly: %w", err)
		}
		return nil
	}
}

// startAutoDecentralizeSeeder turns a Hugging Face fallback pull into a live,
// verified BEP-52 P2P swarm with the HF URL pre-wired as BEP-19 WebSeed — so
// the very first person who pulls any new model from HF via Spore automatically
// decentralizes and seeds it to the network (respecting their MB/s upload cap).
func startAutoDecentralizeSeeder(
	ctx context.Context,
	repoID string,
	pulled *hf.PullResult,
	saveDir string,
	maxUploadKBps int,
	listenPort int,
	portExplicit bool,
	lanOnly bool,
) (cleanup func(), magnet string) {
	if pulled == nil || pulled.LocalPrimaryPath == "" || lanOnly {
		return nil, ""
	}
	targetPath := pulled.LocalPrimaryPath
	dataDir := filepath.Dir(targetPath)

	webSeeds := []string{hf.FileURL(repoID, pulled.Selection.PrimaryPath)}
	mintRes, err := swarm.BuildHybridTorrent(targetPath, 0, webSeeds, swarm.DefaultTrackers)
	if err != nil {
		return nil, ""
	}

	// Best-effort save of the auto-minted .torrent + locally-signed .manifest.json
	// under <saveDir>/.auto-swarms/ so users can inspect or share it later.
	if keyPath, kerr := ensurePersonalSigningKey(""); kerr == nil {
		pf, isGGUF := gguf.InspectFileOnDisk(filepath.Base(targetPath), targetPath, pulled.Selection.TotalBytes)
		rec := manifest.FileRecord{
			Path:       filepath.Base(targetPath),
			Size:       pulled.Selection.TotalBytes,
			SHA256:     mintRes.Files[0].SHA256,
			Quant:      "ASSET",
			ShardIndex: 1,
			ShardCount: 1,
		}
		if isGGUF {
			rec.Quant = pf.Quant
			rec.ShardIndex = pf.ShardIndex
			rec.ShardCount = pf.ShardCount
			rec.IsMMProj = pf.IsMMProj
		}
		quants, mmprojs := manifest.BuildQuantSummaries([]manifest.FileRecord{rec})
		payload := manifest.Payload{
			Schema:      manifest.SchemaV1,
			ModelID:     repoID,
			InfoHashV1:  mintRes.InfoHashV1,
			InfoHashV2:  mintRes.InfoHashV2,
			PieceLength: mintRes.PieceLength,
			Magnet:      mintRes.Magnet,
			WebSeeds:    webSeeds,
			Files:       []manifest.FileRecord{rec},
			Quants:      quants,
			MMProjFiles: mmprojs,
		}
		if signed, serr := manifest.Sign(payload, keyPath, "community-auto"); serr == nil {
			autoDir := filepath.Join(saveDir, ".auto-swarms")
			if os.MkdirAll(autoDir, 0o755) == nil {
				base := strings.ReplaceAll(strings.Trim(repoID, "/"), "/", "__")
				if mb, merr := json.MarshalIndent(signed, "", "  "); merr == nil {
					_ = os.WriteFile(filepath.Join(autoDir, base+".manifest.json"), mb, 0o644)
				}
				_ = os.WriteFile(filepath.Join(autoDir, base+".torrent"), mintRes.TorrentBytes, 0o644)
			}
		}
	}

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:          dataDir,
		ListenPort:       listenPort,
		AutoPortFallback: !portExplicit,
		MaxUploadKBps:    maxUploadKBps,
		Seed:             true,
		NoUpload:         false,
		LANOnly:          false,
	})
	if err != nil {
		return nil, mintRes.Magnet
	}

	mi, err := metainfo.Load(bytes.NewReader(mintRes.TorrentBytes))
	if err != nil {
		eng.Close()
		return nil, mintRes.Magnet
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		eng.Close()
		return nil, mintRes.Magnet
	}
	storage := tstorage.NewFileOpts(tstorage.NewFileClientOpts{
		ClientBaseDir:   dataDir,
		UsePartFiles:    generics.Some(false),
		KeepFileModes:   true,
		PieceCompletion: tstorage.NewMapPieceCompletion(),
	})
	spec.AddTorrentOpts.Storage = storage
	spec.AddTorrentOpts.DisallowDataDownload = true

	t, err := swarm.AddRawSpec(ctx, eng.Client(), spec)
	if err != nil {
		storage.Close()
		eng.Close()
		return nil, mintRes.Magnet
	}
	t.VerifyData()

	seedCtx, stopSeed := context.WithCancel(ctx)
	seedDone := make(chan swarm.SessionStats, 1)
	go func() {
		seedDone <- swarm.LogSeedingLoop(seedCtx, t)
	}()

	capStr := config.FormatUploadCap(float64(maxUploadKBps) / 1024.0)
	fmt.Fprintf(os.Stderr, "  %s*%s  %sauto-decentralized:%s now seeding %s to the P2P swarm (cap: %s)\n",
		colMint, ansiReset, colGlow, ansiReset, repoID, capStr)

	return func() {
		stopSeed()
		select {
		case sess := <-seedDone:
			sess.DownloadedBytes += pulled.BytesDownloaded
			printAndRecordSession(sess, 1)
		case <-time.After(2 * time.Second):
			printAndRecordSession(swarm.SessionStats{DownloadedBytes: pulled.BytesDownloaded}, 1)
		}
		storage.Close()
		eng.Close()
	}, mintRes.Magnet
}
