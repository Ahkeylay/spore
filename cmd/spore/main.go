package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	io "io"
	iofs "io/fs"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	generics "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	tstorage "github.com/anacrolix/torrent/storage"

	"github.com/spf13/pflag"

	"spore/internal/config"
	"spore/internal/gguf"
	"spore/internal/hf"
	"spore/internal/hw"
	"spore/internal/manifest"
	"spore/internal/ollama"
	"spore/internal/pqnet"
	"spore/internal/resolver"
	"spore/internal/runner"
	"spore/internal/swarm"
	"spore/internal/ui"
)

var (
	seedCacheHTTP = &http.Client{Timeout: 45 * time.Second}
	version       = "v0.1.0"
)

// defaultIndexSpec returns the active comma-separated multi-mirror manifest
// index list ($SPORE_INDEX -> ~/.spore/config.json -> built-in mirrors).
func defaultIndexSpec() string {
	return config.LoadGlobal().EffectiveIndexSpec()
}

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
	enableANSI()
	if len(os.Args) < 2 {
		if isInteractiveTerminal() {
			if err := cmdTUI(); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		}
		usage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "ui", "tui":
		err = cmdTUI()
	case "share":
		err = cmdShare(args)
	case "connect":
		err = cmdConnect(args)
	case "keygen":
		err = cmdKeygen(args)
	case "mint":
		err = cmdMint(args)
	case "verify":
		err = cmdVerify(args)
	case "scan":
		err = cmdScan(args)
	case "attest":
		err = cmdAttest(args)
	case "pin", "pins":
		err = cmdPin(args)
	case "dht-index":
		err = cmdDHTIndex(args)
	case "pull":
		err = cmdPull(args)
	case "info":
		err = cmdInfo(args)
	case "run":
		err = cmdRun(args)
	case "chat":
		err = cmdChat(args)
	case "serve":
		err = cmdServe(args)
	case "tune":
		err = cmdTune(args)
	case "config":
		err = cmdConfig(args)
	case "setup":
		err = cmdSetup(args)
	case "swarm":
		err = cmdSwarm(args)
	case "relay":
		err = cmdRelay(args)
	case "seed":
		err = cmdSeed(args)
	case "seed-cache":
		err = cmdSeedCache(args)
	case "search":
		err = cmdSearch(args)
	case "ls", "list":
		err = cmdList(args)
	case "rm", "remove":
		err = cmdRemove(args)
	case "keyring":
		err = cmdKeyring(args)
	case "stats":
		err = cmdStats(args)
	case "daemon":
		err = cmdDaemon(args)
	case "version", "--version", "-v":
		fmt.Printf("spore %s\n", version)
		return
	case "-h", "--help", "help":
		usage()
		return
	default:
		// Smart `spore <anything>` shorthand so users never have to memorize subcommands:
		//   - Local .gguf file       -> lean chat
		//   - URL / magnet / org/repo -> pull & chat (:auto)
		//   - Any search query       -> live P2P + Hugging Face search
		if !strings.HasPrefix(cmd, "-") {
			err = handleSmartShorthand(cmd, args)
		} else {
			fmt.Fprintf(os.Stderr, "unknown flag %q\n\n", cmd)
			usage()
			os.Exit(1)
		}
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Print(`spore — post-quantum private mesh, GPU sharing & safety layer for open-source AI

Usage:
  spore                                                  # launch 4-flow interactive TUI
  spore <query | org/repo | spore:// | local.gguf>       # smart shorthand: search, pull, connect, or chat
  spore share      <file-or-dir>                         # PQ-encrypted private share (TLS 1.3 ML-KEM-768)
  spore share      --serve <model.gguf>                  # PQ-encrypted LAN GPU tunnel for MacBook / team
  spore share      --global <file-or-dir>                # public BitTorrent v2 P2P share + global magnet
  spore connect    "spore+gpu://<host>:<port>#<pin>.<t>" # connect harnesses to a remote PQ desktop GPU
  spore pull       [flags] <target[:QUANT|:auto]>        # PQ share -> P2P -> OpenFace -> HF (5ms GGUF scan)
  spore serve      [flags] <model> [--port 11435]        # OpenAI + Anthropic API for Pi, Cursor, Claude Code, etc.
  spore chat       [flags] <local.gguf | target[:auto]>  # lean built-in terminal chat to verify/use models
  spore run        [flags] <target[:QUANT|:auto]> [-- <runner args...>]
  spore search     [query] [--index URL] [--json]        # live search across P2P swarms + Hugging Face GGUFs
  spore info       [flags] <target[:QUANT]>              # release card, VRAM fit; --readme previews README.md
  spore seed-cache [--auto | --dir <path>]               # zero-copy seed LM Studio / Ollama / HF libraries
  spore daemon     <install | uninstall | status>        # run background cache seeder on login
  spore tune       [model.gguf] [--reset]                # tune & save per-model inference presets
  spore config     [show | upload-cap <MB/s> | save-dir <lmstudio|path> | thinking | backend]
  spore setup      [--check] [--force] [--backend auto|cuda|vulkan|cpu]
  spore mint       --model-id org/model --key pub.pem [--from-hf org/repo] <path>
  spore scan       [--json] <file.gguf | dir>            # 5ms GGUF safety & Jinja chat_template audit
  spore attest     --auditor <name> [--dir ./models] <manifest.json>  # add Ed25519 co-signature
  spore pin        [--list | --rm <slug> | --export <usb-dir>] <target>  # takedown-proof archive
  spore dht-index  <publish --pointer <url|cid> | resolve --pubkey <b64>>  # zero-server BEP-44 DHT catalog
  spore swarm      <init | join | list | show>           # private team swarms with Ed25519 invites
  spore relay      [--listen :8443] [--public-url URL]   # self-hosted strict-NAT remote share relay
  spore ls | rm | seed | verify | keygen | keyring | stats | version
  spore version

Examples:
  spore                                                  # open interactive menu
  spore share ./Qwen3-27B-Q4_K_M.gguf                    # share over LAN / P2P in 1 command
  spore pull http://192.168.1.42:7881                    # receive from another machine
  spore search qwen
  spore info unsloth/Qwen3-27B-GGUF --readme
  spore run unsloth/Qwen3-27B-GGUF:auto -- -ngl 99 -c 32768
  spore seed-cache --auto
  spore mint --from-hf unsloth/Qwen3-27B-GGUF --hf-quant Q4_K_M --key publisher.pem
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
			fmt.Fprintf(os.Stderr, "[spore] --allow-key-change: updating pinned key for %s\n", org)
		}
		if err := kr.Pin(org, m.PubKeyEd25519); err != nil {
			return err
		}
		if m.PubKeyMLDSA65 != "" {
			return kr.PinPQ(org, m.PubKeyMLDSA65)
		}
		return nil
	}
	status, err := kr.CheckOrPin(org, m.PubKeyEd25519)
	if err != nil {
		return err
	}
	pqStatus, err := kr.CheckOrPinPQ(org, m.PubKeyMLDSA65)
	if err != nil {
		return err
	}
	if status == manifest.KeyStatusPinned {
		if m.HasPQSignature() {
			fmt.Fprintf(os.Stderr, "[spore] TOFU: pinned hybrid Ed25519 + ML-DSA-65 (FIPS 204) publisher keys for %s\n", org)
		} else {
			fmt.Fprintf(os.Stderr, "[spore] TOFU: pinned publisher key for %s (trust on first use)\n", org)
		}
	} else if pqStatus == manifest.KeyStatusPinned {
		fmt.Fprintf(os.Stderr, "[spore] TOFU: upgraded %s pin with NIST FIPS 204 ML-DSA-65 post-quantum key\n", org)
	}
	return nil
}

func cmdKeygen(args []string) error {
	fs := pflag.NewFlagSet("keygen", pflag.ExitOnError)
	out := fs.String("out", "publisher.pem", "output path for Ed25519 private key PEM")
	force := fs.Bool("force", false, "overwrite existing key file if present")
	fs.Parse(args)

	if !*force {
		if _, err := os.Stat(*out); err == nil {
			return fmt.Errorf("refusing to overwrite existing key file %q (pass --force to overwrite)", *out)
		}
	}

	pub, err := manifest.GenerateKeypair(*out)
	if err != nil {
		return err
	}
	_, pqPub, _ := manifest.PubKeysFromPEM(*out)
	fmt.Printf("Saved hybrid private key (Ed25519 + NIST FIPS 204 ML-DSA-65) -> %s\n", *out)
	fmt.Printf("Ed25519 public key (base64): %s\n", pub)
	if pqPub != "" {
		fmt.Printf("ML-DSA-65 post-quantum key : %.32s... (%d bytes)\n", pqPub, len(pqPub))
	}
	return nil
}

func cmdMint(args []string) error {
	fs := pflag.NewFlagSet("mint", pflag.ExitOnError)
	modelID := fs.String("model-id", "", "canonical model identifier (e.g. unsloth/Qwen3-27B-GGUF; defaults to --from-hf when set)")
	keyPath := fs.String("key", "", "Ed25519 private key PEM path")
	publisher := fs.String("publisher", "", "optional publisher handle")
	torrentURL := fs.String("torrent-url", "", "optional public URL where the .torrent will be mirrored")
	pieceMB := fs.Int64("piece-mb", 0, "piece size in MiB (power of 2, 0 = auto)")
	outDir := fs.String("out-dir", ".", "output directory for .torrent and .manifest.json")
	fromHF := fs.String("from-hf", "", "stage GGUF files + release docs directly from a Hugging Face repo (e.g. org/repo)")
	hfQuant := fs.String("hf-quant", "", "optional quant filter when using --from-hf (e.g. Q4_K_M)")
	hfStageDir := fs.String("hf-stage-dir", "", "staging directory for --from-hf downloads (defaults to cache dir)")
	hfToken := fs.String("hf-token", os.Getenv("HF_TOKEN"), "optional Hugging Face bearer token (defaults to $HF_TOKEN)")
	hfWebSeed := fs.String("hf-webseed", "", "auto-attach Hugging Face BEP-19 WebSeed mirror for org/repo")
	var webSeeds []string
	var trackers []string
	fs.StringArrayVar(&webSeeds, "webseed", nil, "HTTP BEP-19 WebSeed mirror URL (repeatable)")
	fs.StringArrayVar(&trackers, "tracker", nil, "BitTorrent tracker URL (repeatable)")
	fs.Parse(args)

	if *modelID == "" && *fromHF != "" {
		*modelID = strings.Trim(*fromHF, "/")
	}
	if *modelID == "" || *keyPath == "" || (*fromHF == "" && len(fs.Args()) < 1) {
		return fmt.Errorf("usage: spore mint --model-id org/model --key key.pem [--from-hf org/repo] <file-or-dir>")
	}
	if *pieceMB < 0 {
		return fmt.Errorf("--piece-mb must be >= 0 (got %d)", *pieceMB)
	}
	if strings.Contains(*modelID, "\\") || strings.Contains(*modelID, "..") {
		return fmt.Errorf("invalid --model-id %q", *modelID)
	}

	if *hfWebSeed != "" {
		webSeeds = append(webSeeds, hfWebSeedBaseURL(*hfWebSeed))
	}

	var targetPath string
	if *fromHF != "" {
		stageRoot := *hfStageDir
		if stageRoot == "" {
			stageRoot = filepath.Join(defaultCacheDir(), "hf-stage")
		}
		stagedDir, wsURL, err := stageHuggingFaceRepo(*fromHF, *hfQuant, *hfToken, stageRoot)
		if err != nil {
			return err
		}
		targetPath = stagedDir
		webSeeds = append(webSeeds, wsURL)
	} else {
		targetPath = fs.Args()[0]
	}

	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	targetStat, err := os.Stat(absTarget)
	if err != nil {
		return err
	}

	sp := ui.StartSpinner(fmt.Sprintf("hashing BEP-52 Merkle trees & SHA-256 for %s...", filepath.Base(targetPath)))
	res, err := swarm.BuildHybridTorrent(targetPath, *pieceMB<<20, webSeeds, trackers)
	if err != nil {
		sp.StopFail()
		return err
	}
	sp.StopSuccess(fmt.Sprintf("hashed %d file(s) -> v2 %s", len(res.Files), res.InfoHashV2[:16]+"..."))

	var recs []manifest.FileRecord
	for _, mf := range res.Files {
		diskPath := absTarget
		if targetStat.IsDir() {
			diskPath = filepath.Join(absTarget, filepath.FromSlash(mf.RelPath))
		}
		pf, isGGUF := gguf.InspectFileOnDisk(mf.RelPath, diskPath, mf.Size)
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
		return fmt.Errorf("usage: spore verify [--trusted-pubkey B64] [--dir ./models] <manifest.json>")
	}

	m, err := manifest.LoadFile(fs.Args()[0])
	if err != nil {
		return err
	}
	if err := manifest.Verify(m, *trusted); err != nil {
		return err
	}
	if m.HasPQSignature() {
		fmt.Printf("[OK] Hybrid Ed25519 + NIST FIPS 204 ML-DSA-65 post-quantum signature valid for %s (pubkey=%s)\n", m.Payload.ModelID, m.PubKeyEd25519)
	} else {
		fmt.Printf("[OK] Ed25519 signature valid for %s (pubkey=%s)\n", m.Payload.ModelID, m.PubKeyEd25519)
	}
	if validAtts, invalidAtts := manifest.VerifyAttestations(m); len(validAtts) > 0 || invalidAtts > 0 {
		fmt.Printf("[OK] Community attestations: %d verified (%d invalid)\n", len(validAtts), invalidAtts)
		for _, a := range validAtts {
			fmt.Printf("     - %s (%.12s...): %s\n", a.Auditor, a.PubKeyEd25519, a.Statement)
		}
	}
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
			if strings.HasSuffix(strings.ToLower(f.Path), ".gguf") {
				if rep, serr := gguf.InspectSafety(diskPath); serr == nil {
					fmt.Printf("[OK] GGUF safety: %s -> %s\n", f.Path, rep.Summary())
					if !rep.Clean() {
						return fmt.Errorf("GGUF safety scan ALERT on %s: %s", f.Path, rep.Summary())
					}
				}
			}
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
	quant := fs.String("quant", "", "quant filter (e.g. Q4_K_M, UD-IQ4_XS, or 'auto' for hardware fit)")
	saveDir := fs.String("save-dir", defaultCacheDir(), "model download & seeding cache directory")
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated static manifest index mirrors or local dirs")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file (empty to disable)")
	hfFallback := fs.Bool("hf-fallback", true, "fall back to direct Hugging Face pull if not in index/OpenFace")
	hfToken := fs.String("hf-token", os.Getenv("HF_TOKEN"), "optional Hugging Face bearer token")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	swarmName := fs.String("swarm", "", "optional private team swarm profile")
	mmproj := fs.Bool("mmproj", false, "also download paired vision mmproj GGUF if present")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for this model's org")
	seed := fs.Bool("seed", false, "keep seeding after download completes")
	lanOnly := fs.Bool("lan-only", false, "LAN/air-gapped mode: disable DHT, public trackers & WebSeeds; use BEP-14 multicast + --peer only")
	maxUp := fs.Int("max-upload", config.LoadGlobal().UploadCapKBps(), "upload cap in KB/s (0 = unlimited)")
	maxUpMB := fs.Float64("max-upload-mbps", -1, "upload cap in MB/s (0 = unlimited; overrides --max-upload)")
	port := fs.Int("port", 6881, "BitTorrent listen port")
	skipSHA := fs.Bool("skip-sha256", false, "skip extra post-download SHA-256 pass")
	var peers []string
	fs.StringArrayVar(&peers, "peer", nil, "direct peer address host:port to connect to (repeatable)")
	fs.Parse(args)
	if fs.Changed("max-upload-mbps") && *maxUpMB >= 0 {
		if *maxUpMB == 0 {
			*maxUp = 0
		} else {
			*maxUp = int(math.Round(*maxUpMB * 1024.0))
		}
	}

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore pull [flags] <target[:QUANT|:auto]>")
	}

	ps, err := loadSwarmProfile(*swarmName)
	if err != nil {
		return err
	}
	if ps != nil {
		if *trusted == "" {
			*trusted = ps.PubKeyEd25519
		}
		if ps.IndexURL != "" && !fs.Changed("index") {
			*indexURL = ps.IndexURL
		}
		if ps.LANOnly && !fs.Changed("lan-only") {
			*lanOnly = true
		}
	}

	rawTarget, inlineQuant := gguf.ParseTarget(fs.Args()[0])
	q := *quant
	if q == "" {
		q = inlineQuant
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Explicit hf:// or huggingface.co target goes straight to Hugging Face.
	if hfRepo, explicit := hf.ParseTarget(rawTarget); explicit {
		files, err := hf.FetchRepoFiles(ctx, hfRepo, *hfToken)
		if err != nil {
			return err
		}
		pulled, err := hf.PullSelected(ctx, hfRepo, files, q, *mmproj, *saveDir, *hfToken, *skipSHA)
		if err != nil {
			return err
		}
		fmt.Printf("Primary GGUF -> %s\n", pulled.LocalPrimaryPath)
		if pulled.LocalMMProjPath != "" {
			fmt.Printf("MMProj GGUF  -> %s\n", pulled.LocalMMProjPath)
		}
		printAndRecordSession(swarm.SessionStats{DownloadedBytes: pulled.BytesDownloaded}, 1)
		return nil
	}

	if pqnet.IsPQShareURL(rawTarget) {
		pqRes, perr := pullFromPQShare(ctx, rawTarget, q, *mmproj, *saveDir, *trusted, *allowKeyChange, *skipSHA)
		if perr != nil {
			return perr
		}
		if pqRes.LocalPrimaryPath != "" {
			if strings.HasSuffix(strings.ToLower(pqRes.LocalPrimaryPath), ".gguf") {
				fmt.Printf("Primary GGUF -> %s\n", pqRes.LocalPrimaryPath)
			} else {
				fmt.Printf("Saved File   -> %s\n", pqRes.LocalPrimaryPath)
			}
		}
		if pqRes.LocalMMProjPath != "" {
			fmt.Printf("MMProj GGUF  -> %s\n", pqRes.LocalMMProjPath)
		}
		if len(pqRes.SavedFiles) > 1 {
			fmt.Printf("Total Files  -> %d saved under %s\n", len(pqRes.SavedFiles), *saveDir)
		}
		recordPQPullSession(pqRes.BytesDownloaded)
		return nil
	}

	res, err := resolver.Resolve(rawTarget, resolver.Options{
		IndexURL:      *indexURL,
		OpenFaceAPI:   *openFace,
		TrustedPubKey: *trusted,
	})
	if err != nil {
		// Never downgrade a cryptographic verification failure to Hugging Face.
		var verErr *resolver.VerificationError
		if !errors.As(err, &verErr) && *hfFallback && !*lanOnly && ps == nil {
			if hfRepo, _ := hf.ParseTarget(rawTarget); hfRepo != "" {
				fmt.Fprintf(os.Stderr, "[spore] not in P2P index/OpenFace yet; falling back to Hugging Face (%s)...\n", hfRepo)
				files, hferr := hf.FetchRepoFiles(ctx, hfRepo, *hfToken)
				if hferr == nil {
					pulled, perr := hf.PullSelected(ctx, hfRepo, files, q, *mmproj, *saveDir, *hfToken, *skipSHA)
					if perr != nil {
						return perr
					}
					fmt.Printf("Primary GGUF -> %s\n", pulled.LocalPrimaryPath)
					if pulled.LocalMMProjPath != "" {
						fmt.Printf("MMProj GGUF  -> %s\n", pulled.LocalMMProjPath)
					}
					printAndRecordSession(swarm.SessionStats{DownloadedBytes: pulled.BytesDownloaded}, 1)
					return nil
				}
			}
		}
		return err
	}
	if err := checkTOFU(res.Manifest, *trusted != "", *allowKeyChange); err != nil {
		return err
	}

	// Merge any direct peer handed off by a `spore share` URL.
	allPeers := append(append([]string(nil), res.DirectPeers...), peers...)
	useLANOnly := *lanOnly || strings.HasPrefix(res.Source, "share")

	if (strings.EqualFold(strings.TrimSpace(q), "auto") || (q == "" && strings.HasPrefix(res.Source, "share"))) &&
		res.Manifest != nil && len(res.Manifest.Payload.Quants) > 0 {
		prof := hw.Detect()
		if best, ok := hw.RecommendQuant(res.Manifest.Payload.Quants, prof.EffectiveBudgetGB); ok {
			q = best.Quant
			fmt.Fprintf(os.Stderr, "[spore] :auto selected %s (~%.1f GB VRAM) for %s\n",
				best.Quant, best.ApproxVRAMGB, prof.Summary)
		}
	}

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:          *saveDir,
		ListenPort:       *port,
		AutoPortFallback: !fs.Changed("port"),
		MaxUploadKBps:    *maxUp,
		Seed:             *seed,
		NoUpload:         false,
		LANOnly:          useLANOnly,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	pulled, err := eng.PullGGUF(ctx, res.Spec, q, *mmproj, res.WebSeeds, allPeers)
	if err != nil {
		return err
	}

	if !*skipSHA && res.Manifest != nil {
		if err := verifyPulledHashes(res.Manifest, pulled.LocalFiles); err != nil {
			return err
		}
	}

	if strings.HasSuffix(strings.ToLower(pulled.LocalPrimaryPath), ".gguf") {
		fmt.Printf("Primary GGUF -> %s\n", pulled.LocalPrimaryPath)
	} else {
		fmt.Printf("Saved File   -> %s\n", pulled.LocalPrimaryPath)
	}
	if pulled.LocalMMProjPath != "" {
		fmt.Printf("MMProj GGUF  -> %s\n", pulled.LocalMMProjPath)
	}
	if len(pulled.LocalFiles) > 1 && !strings.HasSuffix(strings.ToLower(pulled.LocalPrimaryPath), ".gguf") {
		fmt.Printf("Total Files  -> %d saved under %s\n", len(pulled.LocalFiles), *saveDir)
	}

	if *seed {
		fmt.Fprintln(os.Stderr, "[spore] seeding active (Ctrl+C to stop)...")
		sess := swarm.AnimateSeedingLoop(ctx, pulled.Torrent)
		printAndRecordSession(sess, 1)
	} else {
		printAndRecordSession(swarm.SnapshotStats([]*torrent.Torrent{pulled.Torrent}), 1)
	}
	return nil
}

func cmdInfo(args []string) error {
	fs := pflag.NewFlagSet("info", pflag.ExitOnError)
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated static manifest index mirrors or local dirs")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file (empty to disable)")
	hfFallback := fs.Bool("hf-fallback", true, "fall back to Hugging Face repo inspection if not in index/OpenFace")
	hfToken := fs.String("hf-token", os.Getenv("HF_TOKEN"), "optional Hugging Face bearer token")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	showReadme := fs.Bool("readme", false, "selectively download only README.md and print it to stdout")
	lanOnly := fs.Bool("lan-only", false, "LAN/air-gapped mode for --readme fetch")
	port := fs.Int("port", 0, "BitTorrent listen port (used with --readme; 0 = ephemeral)")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for this model's org")
	var peers []string
	fs.StringArrayVar(&peers, "peer", nil, "direct peer address host:port to connect to (repeatable, used with --readme)")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore info [flags] <target[:QUANT]>")
	}

	rawTarget, _ := gguf.ParseTarget(fs.Args()[0])

	if hfRepo, explicit := hf.ParseTarget(rawTarget); explicit {
		return printHFInfo(hfRepo, *hfToken, *showReadme)
	}

	// Signature is verified inside the resolver whenever a manifest is present.
	res, err := resolver.Resolve(rawTarget, resolver.Options{
		IndexURL:      *indexURL,
		OpenFaceAPI:   *openFace,
		TrustedPubKey: *trusted,
	})
	if err != nil {
		var verErr *resolver.VerificationError
		if !errors.As(err, &verErr) && *hfFallback && !*lanOnly {
			if hfRepo, _ := hf.ParseTarget(rawTarget); hfRepo != "" {
				if hferr := printHFInfo(hfRepo, *hfToken, *showReadme); hferr == nil {
					return nil
				}
			}
		}
		return err
	}

	m := res.Manifest
	if m == nil {
		fmt.Printf("Model    : %s\n", rawTarget)
		fmt.Printf("Source   : %s\n", res.Source)
		if res.Spec != nil {
			v1 := "(none)"
			if !res.Spec.InfoHash.IsZero() {
				v1 = res.Spec.InfoHash.HexString()
			}
			v2 := "(none)"
			if res.Spec.InfoHashV2.Ok {
				v2 = res.Spec.InfoHashV2.Value.HexString()
			}
			fmt.Printf("InfoHash : v2=%s v1=%s\n", v2, v1)
		}
		fmt.Println("(no signed manifest — quant/doc details unavailable)")
	} else {
		if err := checkTOFU(m, *trusted != "", *allowKeyChange); err != nil {
			return err
		}
		printReleaseCard(m.Payload.ModelID, m.Publisher, m.Payload.CreatedAt, res.Source, m.PubKeyEd25519, m.Payload.InfoHashV2, m.Payload.InfoHashV1, m.Payload.Quants, m.Payload.Files, m.Attestations)
	}

	if *showReadme {
		if res.Spec == nil {
			return fmt.Errorf("--readme requires a resolvable torrent spec")
		}
		allPeers := append(append([]string(nil), res.DirectPeers...), peers...)
		useLANOnly := *lanOnly || strings.HasPrefix(res.Source, "share")
		if err := printReadme(res, *port, useLANOnly, allPeers); err != nil {
			return err
		}
	}
	return nil
}

func printHFInfo(repoID, token string, showReadme bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	files, err := hf.FetchRepoFiles(ctx, repoID, token)
	if err != nil {
		return err
	}
	recs, quants, _ := hf.BuildFileRecords(files)
	printReleaseCard(repoID, "", "", "huggingface (HTTP fallback)", "(unsigned — HF LFS SHA-256 verified)", "", "", quants, recs, nil)
	if showReadme {
		txt, err := hf.FetchReadme(ctx, repoID, files, token)
		if err != nil {
			return err
		}
		fmt.Println(txt)
	}
	return nil
}

func printReleaseCard(modelID, publisher, createdAt, source, pubkey, hashV2, hashV1 string, quants []manifest.QuantSummary, files []manifest.FileRecord, attestations []manifest.Attestation) {
	prof := hw.Detect()
	bestQ, hasBest := hw.RecommendQuant(quants, prof.EffectiveBudgetGB)

	fmt.Println("────────────────────────────────────────────────────────────────────────────")
	fmt.Printf(" Model    : %s\n", modelID)
	if publisher != "" {
		fmt.Printf(" Publisher: %s\n", publisher)
	}
	if createdAt != "" {
		fmt.Printf(" Minted   : %s\n", createdAt)
	}
	fmt.Printf(" Source   : %s\n", source)
	fmt.Printf(" Hardware : %s\n", prof.Summary)
	if pubkey != "" {
		fmt.Printf(" Pubkey   : %s\n", pubkey)
	}
	if len(attestations) > 0 {
		var names []string
		for _, a := range attestations {
			names = append(names, a.Auditor)
		}
		fmt.Printf(" Co-Signs : %d community attestation(s) [%s]\n", len(attestations), strings.Join(names, ", "))
	}
	if hashV2 != "" {
		fmt.Printf(" Hash v2  : %s\n", hashV2)
	}
	if hashV1 != "" {
		fmt.Printf(" Hash v1  : %s\n", hashV1)
	}

	if len(quants) > 0 {
		fmt.Println("\n Quants:")
		fmt.Printf("   %-12s %5s %9s %9s %8s %7s  %s\n", "QUANT", "FILES", "SIZE (GB)", "VRAM(GB)", "~TOK/S", "CTX", "HARDWARE FIT")
		for _, q := range quants {
			fit := string(prof.ClassifyFit(q.ApproxVRAMGB))
			if hasBest && q.Quant == bestQ.Quant {
				if fit == string(hw.FitGreat) {
					fit = "★ recommended (fits)"
				} else {
					fit = "★ recommended (" + fit + ")"
				}
			}
			tps := prof.EstimateTokPerSec(q.TotalBytes)
			tpsStr := "-"
			if tps > 0 {
				tpsStr = fmt.Sprintf("~%.0f/s", tps)
			}
			ctxStr := prof.EstimateSafeContext(q.TotalBytes)
			fmt.Printf("   %-12s %5d %9.2f %9.1f %8s %7s  %s\n",
				q.Quant, len(q.Files), float64(q.TotalBytes)/(1024*1024*1024), q.ApproxVRAMGB, tpsStr, ctxStr, fit)
		}
	}

	var mmprojs, docs []manifest.FileRecord
	for _, f := range files {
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
			fmt.Printf("   - %s  (%s)\n", f.Path, formatHumanBytes(f.Size))
		}
	}
	if len(docs) > 0 {
		fmt.Println("\n Release docs:")
		for _, f := range docs {
			fmt.Printf("   - %s  (%s)\n", f.Path, formatHumanBytes(f.Size))
		}
	}
	if hasBest {
		fmt.Printf("\n Quick run : spore run %s:%s\n", modelID, bestQ.Quant)
		fmt.Printf(" Quick chat: spore chat %s:%s\n", modelID, bestQ.Quant)
	}
	fmt.Println("────────────────────────────────────────────────────────────────────────────")
}

// printReadme downloads ONLY README.md from the swarm (every other file, including
// all .gguf shards, is cancelled) into a temp dir, verifies its SHA-256 against
// the signed manifest when present, prints it, then removes the dir.
func printReadme(res *resolver.Resolved, port int, lanOnly bool, peers []string) error {
	tmpDir, err := os.MkdirTemp("", "spore-readme-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:          tmpDir,
		ListenPort:       port,
		AutoPortFallback: true,
		Seed:             false,
		NoUpload:         true,
		LANOnly:          lanOnly,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	localPath, relPath, err := eng.PullReadme(ctx, res.Spec, res.WebSeeds, peers)
	if err != nil {
		return err
	}
	if res.Manifest != nil {
		if err := verifyPulledHashes(res.Manifest, map[string]string{relPath: localPath}); err != nil {
			return err
		}
	}
	b, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

type execPullOpts struct {
	RawTarget      string
	Quant          string
	SaveDir        string
	IndexURL       string
	OpenFaceAPI    string
	HFFallback     bool
	HFToken        string
	TrustedPubKey  string
	SwarmName      string
	WantMMProj     bool
	AllowKeyChange bool
	NoSeed         bool
	LANOnly        bool
	MaxUploadKBps  int
	ListenPort     int
	PortExplicit   bool
	SkipSHA        bool
	Peers          []string
}

type preparedModel struct {
	ModelPath  string
	MMProjPath string
	Cleanup    func()
}

func prepareModelForExecution(ctx context.Context, opts execPullOpts) (*preparedModel, error) {
	ps, err := loadSwarmProfile(opts.SwarmName)
	if err != nil {
		return nil, err
	}
	if ps != nil {
		if opts.TrustedPubKey == "" {
			opts.TrustedPubKey = ps.PubKeyEd25519
		}
		if ps.IndexURL != "" && opts.IndexURL == defaultIndexSpec() {
			opts.IndexURL = ps.IndexURL
		}
		if ps.LANOnly {
			opts.LANOnly = true
		}
	}

	pullFromHF := func(repoID string) (*preparedModel, error) {
		files, err := hf.FetchRepoFiles(ctx, repoID, opts.HFToken)
		if err != nil {
			return nil, err
		}
		pulled, err := hf.PullSelected(ctx, repoID, files, opts.Quant, opts.WantMMProj, opts.SaveDir, opts.HFToken, opts.SkipSHA)
		if err != nil {
			return nil, err
		}
		var seedCleanup func()
		if !opts.NoSeed && !opts.LANOnly {
			seedCleanup, _ = startAutoDecentralizeSeeder(
				ctx, repoID, pulled, opts.SaveDir, opts.MaxUploadKBps, opts.ListenPort, opts.PortExplicit, opts.LANOnly,
			)
		}
		return &preparedModel{
			ModelPath:  pulled.LocalPrimaryPath,
			MMProjPath: pulled.LocalMMProjPath,
			Cleanup: func() {
				if seedCleanup != nil {
					seedCleanup()
					return
				}
				printAndRecordSession(swarm.SessionStats{DownloadedBytes: pulled.BytesDownloaded}, 1)
			},
		}, nil
	}

	if pqnet.IsPQShareURL(opts.RawTarget) {
		pqRes, perr := pullFromPQShare(ctx, opts.RawTarget, opts.Quant, opts.WantMMProj, opts.SaveDir, opts.TrustedPubKey, opts.AllowKeyChange, opts.SkipSHA)
		if perr != nil {
			return nil, perr
		}
		if pqRes.LocalPrimaryPath == "" {
			return nil, fmt.Errorf("PQ share did not contain a runnable file")
		}
		return &preparedModel{
			ModelPath:  pqRes.LocalPrimaryPath,
			MMProjPath: pqRes.LocalMMProjPath,
			Cleanup: func() {
				recordPQPullSession(pqRes.BytesDownloaded)
			},
		}, nil
	}

	if hfRepo, explicit := hf.ParseTarget(opts.RawTarget); explicit {
		return pullFromHF(hfRepo)
	}

	res, err := resolver.Resolve(opts.RawTarget, resolver.Options{
		IndexURL:      opts.IndexURL,
		OpenFaceAPI:   opts.OpenFaceAPI,
		TrustedPubKey: opts.TrustedPubKey,
	})
	if err != nil {
		var verErr *resolver.VerificationError
		if !errors.As(err, &verErr) && opts.HFFallback && !opts.LANOnly && ps == nil {
			if hfRepo, _ := hf.ParseTarget(opts.RawTarget); hfRepo != "" {
				fmt.Fprintf(os.Stderr, "[spore] not in P2P index/OpenFace yet; falling back to Hugging Face (%s)...\n", hfRepo)
				if prep, hferr := pullFromHF(hfRepo); hferr == nil {
					return prep, nil
				}
			}
		}
		return nil, err
	}
	if err := checkTOFU(res.Manifest, opts.TrustedPubKey != "", opts.AllowKeyChange); err != nil {
		return nil, err
	}

	allPeers := append(append([]string(nil), res.DirectPeers...), opts.Peers...)
	useLANOnly := opts.LANOnly || (strings.HasPrefix(res.Source, "share") && len(res.WebSeeds) == 0)

	q := opts.Quant
	if (strings.EqualFold(strings.TrimSpace(q), "auto") || (q == "" && strings.HasPrefix(res.Source, "share"))) &&
		res.Manifest != nil && len(res.Manifest.Payload.Quants) > 0 {
		prof := hw.Detect()
		if best, ok := hw.RecommendQuant(res.Manifest.Payload.Quants, prof.EffectiveBudgetGB); ok {
			q = best.Quant
			fmt.Fprintf(os.Stderr, "[spore] :auto selected %s (~%.1f GB VRAM) for %s\n",
				best.Quant, best.ApproxVRAMGB, prof.Summary)
		}
	}

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:          opts.SaveDir,
		ListenPort:       opts.ListenPort,
		AutoPortFallback: !opts.PortExplicit,
		MaxUploadKBps:    opts.MaxUploadKBps,
		Seed:             !opts.NoSeed,
		NoUpload:         opts.NoSeed,
		LANOnly:          useLANOnly,
	})
	if err != nil {
		return nil, err
	}

	pulled, err := eng.PullGGUF(ctx, res.Spec, q, opts.WantMMProj, res.WebSeeds, allPeers)
	if err != nil {
		eng.Close()
		return nil, err
	}

	if !opts.SkipSHA && res.Manifest != nil {
		if err := verifyPulledHashes(res.Manifest, pulled.LocalFiles); err != nil {
			eng.Close()
			return nil, err
		}
	}

	seedCtx, stopSeed := context.WithCancel(ctx)
	seedDone := make(chan swarm.SessionStats, 1)
	if !opts.NoSeed {
		fmt.Fprintf(os.Stderr, "[spore] inference-tied background seeder active (cap: %d KB/s)\n", opts.MaxUploadKBps)
		go func() {
			seedDone <- swarm.LogSeedingLoop(seedCtx, pulled.Torrent)
		}()
	}

	return &preparedModel{
		ModelPath:  pulled.LocalPrimaryPath,
		MMProjPath: pulled.LocalMMProjPath,
		Cleanup: func() {
			stopSeed()
			if !opts.NoSeed {
				printAndRecordSession(<-seedDone, 1)
			} else {
				printAndRecordSession(swarm.SnapshotStats([]*torrent.Torrent{pulled.Torrent}), 1)
			}
			eng.Close()
		},
	}, nil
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
	quant := fs.String("quant", "", "quant filter (e.g. Q4_K_M, UD-IQ4_XS, or 'auto' for hardware fit)")
	saveDir := fs.String("save-dir", defaultCacheDir(), "model download & seeding cache directory")
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated static manifest index mirrors or local dirs")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file (empty to disable)")
	hfFallback := fs.Bool("hf-fallback", true, "fall back to direct Hugging Face pull if not in index/OpenFace")
	hfToken := fs.String("hf-token", os.Getenv("HF_TOKEN"), "optional Hugging Face bearer token")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	swarmName := fs.String("swarm", "", "optional private team swarm profile")
	mmproj := fs.Bool("mmproj", false, "also download and pass --mmproj vision file")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for this model's org")
	noSeed := fs.Bool("no-seed", !config.LoadGlobal().AutoSeed, "disable background seeding during inference")
	lanOnly := fs.Bool("lan-only", false, "LAN/air-gapped mode: disable DHT, public trackers & WebSeeds; use BEP-14 multicast + --peer only")
	maxUp := fs.Int("max-upload", config.LoadGlobal().UploadCapKBps(), "background seeding upload cap in KB/s (0 = unlimited)")
	maxUpMB := fs.Float64("max-upload-mbps", -1, "background seeding upload cap in MB/s (0 = unlimited; overrides --max-upload)")
	port := fs.Int("port", 6881, "BitTorrent listen port")
	bin := fs.String("bin", "", "inference runner binary; auto-detected from $SPORE_BIN, ~/.spore/bin, PATH, LM Studio/Homebrew installs when omitted (llama-server, llama-cli, ik_llama, strata)")
	modelFlag := fs.String("model-flag", "-m", "flag used by runner for model path")
	mmprojFlag := fs.String("mmproj-flag", "--mmproj", "flag used by runner for vision mmproj path")
	skipSHA := fs.Bool("skip-sha256", false, "skip extra post-download SHA-256 pass")
	var peers []string
	fs.StringArrayVar(&peers, "peer", nil, "direct peer address host:port to connect to (repeatable)")
	fs.Parse(ownArgs)
	if fs.Changed("max-upload-mbps") && *maxUpMB >= 0 {
		if *maxUpMB == 0 {
			*maxUp = 0
		} else {
			*maxUp = int(math.Round(*maxUpMB * 1024.0))
		}
	}

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore run [flags] <target[:QUANT|:auto]> [-- <runner args...>]")
	}

	rawTarget, inlineQuant := gguf.ParseTarget(fs.Args()[0])
	q := *quant
	if q == "" {
		q = inlineQuant
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	resolvedBin, err := ensureRunnerBinary(ctx, *bin)
	if err != nil {
		return err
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
		MaxUploadKBps:  *maxUp,
		ListenPort:     *port,
		PortExplicit:   fs.Changed("port"),
		SkipSHA:        *skipSHA,
		Peers:          peers,
	})
	if err != nil {
		return err
	}
	defer prepared.Cleanup()

	return runner.Run(ctx, runner.LaunchConfig{
		Binary:     resolvedBin,
		ModelFlag:  *modelFlag,
		MMProjFlag: *mmprojFlag,
		ModelPath:  prepared.ModelPath,
		MMProjPath: prepared.MMProjPath,
		ExtraArgs:  runnerArgs,
	})
}

func cmdSeed(args []string) error {
	fs := pflag.NewFlagSet("seed", pflag.ExitOnError)
	dataDir := fs.String("data-dir", ".", "parent directory containing the minted file/folder")
	maxUp := fs.Int("max-upload", config.LoadGlobal().UploadCapKBps(), "upload cap in KB/s (0 = unlimited)")
	maxUpMB := fs.Float64("max-upload-mbps", -1, "upload cap in MB/s (0 = unlimited; overrides --max-upload)")
	port := fs.Int("port", 6881, "BitTorrent listen port")
	lanOnly := fs.Bool("lan-only", false, "LAN/air-gapped mode: disable DHT, public trackers & WebSeeds; use BEP-14 multicast only")
	fs.Parse(args)
	if fs.Changed("max-upload-mbps") && *maxUpMB >= 0 {
		if *maxUpMB == 0 {
			*maxUp = 0
		} else {
			*maxUp = int(math.Round(*maxUpMB * 1024.0))
		}
	}

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore seed [--data-dir ./dir] <file.torrent>")
	}

	res, err := resolver.Resolve(fs.Args()[0], resolver.Options{})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:          *dataDir,
		ListenPort:       *port,
		AutoPortFallback: !fs.Changed("port"),
		MaxUploadKBps:    *maxUp,
		Seed:             true,
		NoUpload:         false,
		LANOnly:          *lanOnly,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	t, err := eng.SeedDirectory(ctx, res.Spec)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "[spore] seeding %s (cap: %d KB/s, Ctrl+C to stop)...\n", t.Name(), *maxUp)
	sess := swarm.AnimateSeedingLoop(ctx, t)
	printAndRecordSession(sess, 0)
	return nil
}

func cmdSeedCache(args []string) error {
	fs := pflag.NewFlagSet("seed-cache", pflag.ExitOnError)
	rootDir := fs.String("dir", ".", "root directory to scan recursively for existing .gguf files")
	auto := fs.Bool("auto", false, "automatically discover and scan LM Studio, spore, and Hugging Face local caches")
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated static manifest index mirrors or local dirs")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	maxUp := fs.Int("max-upload", config.LoadGlobal().UploadCapKBps(), "upload cap in KB/s (0 = unlimited)")
	maxUpMB := fs.Float64("max-upload-mbps", -1, "upload cap in MB/s (0 = unlimited; overrides --max-upload)")
	port := fs.Int("port", 6881, "BitTorrent listen port for the shared seeder client")
	lanOnly := fs.Bool("lan-only", false, "LAN/air-gapped mode: disable DHT, public trackers & WebSeeds; use BEP-14 multicast only")
	dryRun := fs.Bool("dry-run", false, "scan, match & verify only; do not open any sockets")
	allowKeyChange := fs.Bool("allow-key-change", false, "intentionally update the TOFU keyring for mismatched orgs")
	fs.Parse(args)
	if fs.Changed("max-upload-mbps") && *maxUpMB >= 0 {
		if *maxUpMB == 0 {
			*maxUp = 0
		} else {
			*maxUp = int(math.Round(*maxUpMB * 1024.0))
		}
	}
	if *indexURL == "" {
		return fmt.Errorf("usage: spore seed-cache [--auto | --dir <path>] --index <url-or-dir> [--dry-run]")
	}

	var scanRoots []string
	if *auto {
		scanRoots = discoverAutoCacheDirs()
		if len(scanRoots) == 0 {
			fmt.Println("seed-cache --auto: no LM Studio, spore, or Hugging Face model cache directories found.")
			return nil
		}
		fmt.Fprintf(os.Stderr, "[spore] seed-cache --auto: discovered %d cache dir(s):\n", len(scanRoots))
		for _, r := range scanRoots {
			fmt.Fprintf(os.Stderr, "  - %s\n", r)
		}
	} else {
		absRoot, err := filepath.Abs(*rootDir)
		if err != nil {
			return err
		}
		scanRoots = []string{absRoot}
	}
	primaryRoot := scanRoots[0]

	// 1. Scan local .gguf files (plus release docs so RebuildLocalInfo can find them if needed)
	type localFile struct {
		name    string
		size    int64
		path    string
		rootDir string
	}
	byName := make(map[string][]localFile)
	bySize := make(map[int64][]localFile) // enables zero-copy matching of Ollama sha256-* blobs by size + SHA-256
	ggufCount := 0
	for _, root := range scanRoots {
		err := filepath.WalkDir(root, func(p string, d iofs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil // skip unreadable subtrees rather than aborting a huge cache scan
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			lower := strings.ToLower(d.Name())
			isGGUF := strings.HasSuffix(lower, ".gguf")
			if !isGGUF && !manifest.IsReleaseDoc(d.Name()) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			lf := localFile{name: d.Name(), size: info.Size(), path: p, rootDir: root}
			byName[lower] = append(byName[lower], lf)
			if isGGUF {
				bySize[info.Size()] = append(bySize[info.Size()], lf)
				ggufCount++
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	// Also index zero-copy Ollama GGUF blobs when --auto is enabled.
	if *auto {
		if ollamaRoot := ollama.DefaultModelsDir(); ollamaRoot != "" {
			for _, om := range ollama.DiscoverIn(ollamaRoot) {
				lf := localFile{name: om.Name, size: om.Size, path: om.BlobPath, rootDir: ollamaRoot}
				bySize[om.Size] = append(bySize[om.Size], lf)
				ggufCount++
			}
		}
	}
	fmt.Fprintf(os.Stderr, "[spore] seed-cache: found %d .gguf file(s) across %d root(s)\n", ggufCount, len(scanRoots))

	// 2. Collect manifests from the index
	manifests, err := loadIndexManifests(*indexURL)
	if err != nil {
		return err
	}

	type matchedFile struct {
		relPath  string // manifest/torrent relative path (slash-separated)
		diskPath string // absolute on-disk path under rootDir
		rootDir  string
	}
	type seedJob struct {
		spec    *torrent.TorrentSpec
		modelID string
		baseDir string
		files   []matchedFile
	}
	var jobs []seedJob
	matched := 0

	// 3-4. Match manifest files by filename + size, then full SHA-256 (grouped per manifest)
	for _, m := range manifests {
		if err := manifest.Verify(m, *trusted); err != nil {
			fmt.Fprintf(os.Stderr, "[spore] seed-cache: skipping %s (signature: %v)\n", m.Payload.ModelID, err)
			continue
		}
		if err := checkTOFU(m, *trusted != "", *allowKeyChange); err != nil {
			fmt.Fprintf(os.Stderr, "[spore] seed-cache: skipping %s (%v)\n", m.Payload.ModelID, err)
			continue
		}

		var manifestMatches []matchedFile
		ggufMatchedInManifest := 0
		for _, rec := range m.Payload.Files {
			base := strings.ToLower(path.Base(filepath.ToSlash(rec.Path)))
			cands := byName[base]
			if len(cands) == 0 && !rec.IsDoc {
				// Fall back to exact byte-size candidates (matches Ollama sha256-* GGUF blobs zero-copy).
				cands = bySize[rec.Size]
			}
			if len(cands) == 0 {
				continue
			}
			var hit localFile
			found := false
			for _, c := range cands {
				if c.size == rec.Size {
					fmt.Fprintf(os.Stderr, "[spore] seed-cache: hashing %s ...\n", c.path)
					got, herr := gguf.SHA256File(c.path)
					if herr != nil {
						fmt.Fprintf(os.Stderr, "[spore] seed-cache: hash error on %s: %v\n", c.path, herr)
						continue
					}
					if got == rec.SHA256 {
						hit = c
						found = true
						break
					}
				}
			}
			if !found {
				continue
			}
			manifestMatches = append(manifestMatches, matchedFile{
				relPath:  strings.ReplaceAll(rec.Path, "\\", "/"),
				diskPath: hit.path,
				rootDir:  hit.rootDir,
			})
			if !rec.IsDoc {
				ggufMatchedInManifest++
				matched++
				quant := rec.Quant
				if quant == "" {
					quant = rec.Path
				}
				fmt.Printf("[MATCH] %s  quant=%s  file=%s  size=%s\n",
					m.Payload.ModelID, quant, rec.Path, formatHumanBytes(rec.Size))
			}
		}

		if ggufMatchedInManifest == 0 || *dryRun {
			continue
		}

		jobBase := manifestMatches[0].rootDir
		var spec *torrent.TorrentSpec
		// Prefer verified .torrent from TorrentURL or index torrents/<org>/<repo>.torrent
		// so partial seeding works even when only one quant of a multi-quant repo is cached.
		if m.Payload.TorrentURL != "" {
			if b, herr := resolverHTTPGet(m.Payload.TorrentURL); herr == nil {
				if mi, merr := metainfo.Load(bytes.NewReader(b)); merr == nil {
					if verr := resolver.VerifyTorrentMatchesManifest(mi, m); verr != nil {
						fmt.Fprintf(os.Stderr, "[spore] seed-cache: ignoring torrent_url for %s (%v)\n", m.Payload.ModelID, verr)
					} else if s, serr := torrent.TorrentSpecFromMetaInfoErr(mi); serr == nil {
						spec = s
					}
				}
			}
		}
		if spec == nil {
			spec = tryIndexTorrentForManifest(*indexURL, m)
		}
		if spec == nil && m.Payload.Magnet != "" {
			s, serr := torrent.TorrentSpecFromMagnetUri(m.Payload.Magnet)
			if serr != nil {
				continue
			}
			if len(s.InfoBytes) == 0 {
				cands := make(map[string][]swarm.LocalFileCandidate, len(byName))
				for k, v := range byName {
					cs := make([]swarm.LocalFileCandidate, 0, len(v))
					for _, c := range v {
						cs = append(cs, swarm.LocalFileCandidate{Name: c.name, Size: c.size, Path: c.path})
					}
					cands[k] = cs
				}
				infoBytes, pieceLayers, ih, aerr := swarm.RebuildLocalInfo(m.Payload, jobBase, cands)
				if aerr != nil {
					fmt.Fprintf(os.Stderr, "[spore] seed-cache: cannot rebuild info dict for %s: %v\n", m.Payload.ModelID, aerr)
					continue
				}
				if ih != s.InfoHash.HexString() {
					fmt.Fprintf(os.Stderr, "[spore] seed-cache: infohash mismatch rebuilding %s (got %s want %s)\n", m.Payload.ModelID, ih, s.InfoHash.HexString())
					continue
				}
				s.InfoBytes = infoBytes
				s.PieceLayers = pieceLayers
			}
			spec = s
		}
		if spec != nil {
			jobs = append(jobs, seedJob{
				spec:    spec,
				modelID: m.Payload.ModelID,
				baseDir: jobBase,
				files:   manifestMatches,
			})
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

	// 6. One shared client, zero-copy read-only seeding
	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:          primaryRoot,
		ListenPort:       *port,
		AutoPortFallback: !fs.Changed("port"),
		MaxUploadKBps:    *maxUp,
		Seed:             true,
		NoUpload:         false,
		LANOnly:          *lanOnly,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var storages []tstorage.ClientImplCloser
	defer func() {
		for _, c := range storages {
			c.Close()
		}
	}()

	seenIH := make(map[string]bool)
	var live []*torrent.Torrent
	for _, j := range jobs {
		spec := *j.spec
		ihKey := spec.InfoHash.HexString()
		if seenIH[ihKey] {
			continue
		}
		seenIH[ihKey] = true

		relByPath := make(map[string]string, len(j.files))
		relByBase := make(map[string]string, len(j.files))
		for _, mf := range j.files {
			relDisk, rerr := filepath.Rel(j.baseDir, mf.diskPath)
			if rerr != nil || strings.HasPrefix(relDisk, "..") {
				continue
			}
			relDisk = filepath.ToSlash(relDisk)
			relByPath[strings.ToLower(mf.relPath)] = relDisk
			relByBase[strings.ToLower(path.Base(mf.relPath))] = relDisk
		}
		if len(relByPath) == 0 {
			continue
		}

		storage := tstorage.NewFileOpts(tstorage.NewFileClientOpts{
			ClientBaseDir:   j.baseDir,
			UsePartFiles:    generics.Some(false),
			KeepFileModes:   true,
			PieceCompletion: tstorage.NewMapPieceCompletion(),
			FilePathMaker: func(opts tstorage.FilePathMakerOpts) string {
				dp := strings.ReplaceAll(opts.File.DisplayPath(opts.Info), "\\", "/")
				if p, ok := relByPath[strings.ToLower(dp)]; ok {
					return p
				}
				if p, ok := relByBase[strings.ToLower(path.Base(dp))]; ok {
					return p
				}
				return path.Join(".spore-unmatched", dp)
			},
		})
		storages = append(storages, storage)
		spec.AddTorrentOpts.Storage = storage
		spec.AddTorrentOpts.DisallowDataDownload = true

		t, err := swarm.AddRawSpec(ctx, eng.Client(), &spec)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[spore] seed-cache: failed to add %s: %v\n", j.modelID, err)
			continue
		}
		eng.AnnounceLAN(t)
		t.VerifyData()
		live = append(live, t)
	}
	if len(live) == 0 {
		return fmt.Errorf("no torrents could be added for %d matched file(s)", matched)
	}
	fmt.Fprintf(os.Stderr, "[spore] seed-cache: seeding %d torrent(s) from cache (cap: %d KB/s, Ctrl+C to stop)...\n", len(live), *maxUp)
	sess := swarm.LogAggregateSeeding(ctx, live)
	printAndRecordSession(sess, 0)
	return nil
}

// tryIndexTorrentForManifest looks up torrents/<model_id>.torrent in a local or
// HTTP static index and returns its TorrentSpec only if it cryptographically
// matches the signed manifest's v1/v2 infohashes.
func tryIndexTorrentForManifest(index string, m *manifest.SignedManifest) *torrent.TorrentSpec {
	cleanID := strings.Trim(strings.ReplaceAll(m.Payload.ModelID, "\\", "/"), "/")
	if cleanID == "" || strings.Contains(cleanID, "..") {
		return nil
	}
	var mi *metainfo.MetaInfo
	if st, err := os.Stat(index); err == nil && st.IsDir() {
		p := filepath.Join(index, "torrents", filepath.FromSlash(cleanID)+".torrent")
		loaded, err := metainfo.LoadFromFile(p)
		if err != nil {
			return nil
		}
		mi = loaded
	} else if strings.HasPrefix(index, "http://") || strings.HasPrefix(index, "https://") {
		u := strings.TrimRight(index, "/") + "/torrents/" + cleanID + ".torrent"
		b, err := resolverHTTPGet(u)
		if err != nil {
			return nil
		}
		loaded, err := metainfo.Load(bytes.NewReader(b))
		if err != nil {
			return nil
		}
		mi = loaded
	}
	if mi == nil {
		return nil
	}
	if verr := resolver.VerifyTorrentMatchesManifest(mi, m); verr != nil {
		fmt.Fprintf(os.Stderr, "[spore] seed-cache: ignoring index torrent for %s (%v)\n", m.Payload.ModelID, verr)
		return nil
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return nil
	}
	return spec
}

// loadIndexManifests collects signed manifests across one or more comma-separated
// index mirrors (local files/dirs, HTTP/Git mirrors, IPFS gateways, etc.), failing
// over cleanly if a mirror is down, blocked (451/403), or unreachable.
func loadIndexManifests(indexSpec string) ([]*manifest.SignedManifest, error) {
	mirrors := resolver.SplitIndexMirrors(indexSpec)
	if len(mirrors) == 0 {
		return nil, fmt.Errorf("no index mirrors configured")
	}
	var errs []string
	for _, mirror := range mirrors {
		manifests, err := loadSingleIndexMirror(mirror)
		if err == nil {
			return manifests, nil
		}
		errs = append(errs, fmt.Sprintf("%s (%v)", mirror, err))
	}
	return nil, fmt.Errorf("all index mirrors failed: %s", strings.Join(errs, "; "))
}

func loadSingleIndexMirror(index string) ([]*manifest.SignedManifest, error) {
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
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			lower := strings.ToLower(d.Name())
			if lower == "index.json" || !strings.HasSuffix(lower, ".json") {
				return nil
			}
			m, err := manifest.LoadFile(p)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[spore] seed-cache: bad manifest %s: %v\n", p, err)
				return nil
			}
			out = append(out, m)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return out, nil
	}

	// Remote HTTP mirror
	base := strings.TrimRight(index, "/")
	var names []string
	if b, err := resolverHTTPGet(base + "/index.json"); err == nil {
		b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
		var arr []string
		if json.Unmarshal(b, &arr) == nil {
			names = append(names, arr...)
		} else {
			var listing struct {
				Manifests []string `json:"manifests"`
				Files     []string `json:"files"`
			}
			if json.Unmarshal(b, &listing) == nil {
				names = append(names, listing.Manifests...)
				names = append(names, listing.Files...)
			}
		}
	} else {
		b2, err2 := resolverHTTPGet(base + "/manifests/")
		if err2 != nil {
			return nil, fmt.Errorf("index.json: %v", err)
		}
		re := regexp.MustCompile(`href="([^"]+\.manifest\.json)"`)
		for _, m := range re.FindAllStringSubmatch(string(b2), -1) {
			names = append(names, base+"/manifests/"+m[1])
		}
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, 8)
		out []*manifest.SignedManifest
	)
	for _, rawName := range names {
		n := rawName
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			var b []byte
			var err error
			if strings.HasPrefix(n, "http://") || strings.HasPrefix(n, "https://") {
				b, err = resolverHTTPGet(n)
			} else {
				rel := strings.TrimLeft(n, "/")
				primary := base + "/" + rel
				b, err = resolverHTTPGet(primary)
				// Backward compatibility with index.json entries relative to manifests/
				if err != nil && !strings.HasPrefix(rel, "manifests/") {
					b, err = resolverHTTPGet(base + "/manifests/" + rel)
				}
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "[spore] index fetch %s: %v\n", n, err)
				return
			}
			m, err := manifest.ParseBytes(b)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[spore] bad manifest %s: %v\n", n, err)
				return
			}
			mu.Lock()
			out = append(out, m)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out, nil
}

func verifyPulledHashes(m *manifest.SignedManifest, localFiles map[string]string) error {
	if len(localFiles) == 0 {
		return fmt.Errorf("no downloaded files to verify against signed manifest")
	}
	verified := 0
	for rel, diskPath := range localFiles {
		want, ok := m.ExpectedSHA256(rel)
		if !ok {
			return fmt.Errorf("pulled file %q is not listed in signed manifest %s", rel, m.Payload.ModelID)
		}
		sp := ui.StartSpinner("verifying SHA-256 for " + path.Base(rel) + "...")
		got, err := gguf.SHA256File(diskPath)
		if err != nil {
			sp.StopFail()
			return err
		}
		if got != want {
			sp.StopFail()
			return fmt.Errorf("SHA-256 MISMATCH on %s: got %s, want %s", rel, got, want)
		}
		sp.StopSuccess("SHA-256 verified: " + path.Base(rel))
		if strings.HasSuffix(strings.ToLower(rel), ".gguf") {
			if rep, serr := gguf.InspectSafety(diskPath); serr == nil {
				if rep.Clean() {
					fmt.Fprintf(os.Stderr, "  %s*%s  GGUF safety scan: %s\n", colMint, ansiReset, rep.Summary())
				} else {
					fmt.Fprintf(os.Stderr, "  %s!  WARNING: GGUF safety scan %s (%s)%s\n", colCoral, rep.Summary(), path.Base(rel), ansiReset)
				}
			}
		}
		verified++
	}
	return nil
}

func formatHumanBytes(b int64) string {
	const (
		kb = 1024.0
		mb = kb * 1024
		gb = mb * 1024
	)
	fb := float64(b)
	switch {
	case fb >= gb:
		return fmt.Sprintf("%.2f GB", fb/gb)
	case fb >= mb:
		return fmt.Sprintf("%.2f MB", fb/mb)
	case fb >= kb:
		return fmt.Sprintf("%.1f KB", fb/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func defaultCacheDir() string {
	return config.LoadGlobal().EffectiveSaveDir()
}

// handleSmartShorthand routes `spore <anything>` directly to chat, pull, or
// live search so users never have to memorize subcommands.
func handleSmartShorthand(first string, rest []string) error {
	target := strings.Trim(strings.TrimSpace(first), `"'`)
	low := strings.ToLower(target)

	// 1. Existing local file (e.g. `spore ./model.gguf` or `.manifest.json`)
	if st, err := os.Stat(target); err == nil && !st.IsDir() {
		return cmdChat(append([]string{target}, rest...))
	}
	// 2. Post-quantum share or GPU tunnel links (`spore://` / `spore+gpu://`)
	if strings.HasPrefix(low, "spore+gpu://") {
		return cmdConnect(append([]string{target}, rest...))
	}
	if strings.HasPrefix(low, "spore://") {
		return cmdPull(append([]string{target}, rest...))
	}
	// 3. Direct URL, magnet, or org/repo target
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "magnet:") || strings.HasPrefix(low, "hf://") {
		return cmdChat(append([]string{target}, rest...))
	}
	if repo, _ := hf.ParseTarget(target); repo != "" {
		return cmdChat(append([]string{appendAutoIfNoQuant(target)}, rest...))
	}
	// 3. Natural search query (e.g. `spore Inkling-2-Mini` or `spore qwen3`)
	query := strings.TrimSpace(strings.Join(append([]string{first}, rest...), " "))
	return cmdSearch([]string{query})
}