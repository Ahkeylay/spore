package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/pflag"

	"spore/internal/gguf"
	"spore/internal/hf"
	"spore/internal/hw"
	"spore/internal/manifest"
	"spore/internal/resolver"
	"spore/internal/swarm"
	"spore/internal/ui"
)

// cmdScan runs Spore's pure-Go GGUF safety & Jinja chat_template scanner on
// one or more local .gguf files or directories in milliseconds.
func cmdScan(args []string) error {
	enableANSI()
	fs := pflag.NewFlagSet("scan", pflag.ExitOnError)
	asJSON := fs.Bool("json", false, "output scan report(s) as JSON")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore scan [--json] <file.gguf | dir>")
	}

	var files []string
	for _, raw := range fs.Args() {
		p := strings.Trim(strings.TrimSpace(raw), `"'`)
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		if st.IsDir() {
			_ = filepath.WalkDir(p, func(fp string, d iofs.DirEntry, werr error) error {
				if werr == nil && !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".gguf") {
					files = append(files, fp)
				}
				return nil
			})
		} else {
			files = append(files, p)
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("no .gguf files found to scan")
	}

	var reports []*gguf.SafetyReport
	hasHigh := false
	for _, fp := range files {
		rep, err := gguf.InspectSafety(fp)
		if err != nil {
			return fmt.Errorf("scan %s: %w", fp, err)
		}
		reports = append(reports, rep)
		if !rep.Clean() {
			hasHigh = true
		}
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(reports)
	} else {
		fmt.Println()
		for _, rep := range reports {
			badge := colMint + "CLEAN" + ansiReset
			if !rep.Clean() {
				badge = colCoral + "ALERT" + ansiReset
			} else if len(rep.Findings) > 0 {
				badge = colAmber + "WARN " + ansiReset
			}
			fmt.Printf("  [%s] %s%s%s\n", badge, colCream, filepath.Base(rep.Path), ansiReset)
			fmt.Printf("          %s%s%s\n", colMuted, rep.Summary(), ansiReset)
			for _, f := range rep.Findings {
				sevCol := colAmber
				if f.Severity == "HIGH" {
					sevCol = colCoral
				}
				fmt.Printf("          %s! [%s]%s %s (%s)\n", sevCol, f.Severity, ansiReset, f.Rule, f.Key)
				if f.Snippet != "" {
					fmt.Printf("            %s...%s...%s\n", colDim, f.Snippet, ansiReset)
				}
			}
		}
		fmt.Println()
	}

	if hasHigh {
		return fmt.Errorf("GGUF safety scan detected HIGH-severity exploit pattern(s)")
	}
	return nil
}

// cmdAttest adds a cryptographic Ed25519 community/auditor co-signature to a
// signed manifest, optionally running a GGUF safety scan against local files.
func cmdAttest(args []string) error {
	enableANSI()
	fs := pflag.NewFlagSet("attest", pflag.ExitOnError)
	keyPath := fs.String("key", "", "auditor Ed25519 private key PEM (defaults to ~/.spore/publisher.pem)")
	auditor := fs.String("auditor", "", "auditor handle/org (e.g. community-sec)")
	statement := fs.String("statement", "GGUF safety scan clean; SHA-256 verified", "attestation statement")
	dir := fs.String("dir", "", "optional local model directory to SHA-256 verify & GGUF safety-scan before signing")
	outPath := fs.String("out", "", "optional output path (defaults to updating manifest in place)")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore attest --auditor <name> [--key auditor.pem] [--dir ./models] [--statement \"...\"] <manifest.json>")
	}
	manifestPath := strings.Trim(strings.TrimSpace(fs.Args()[0]), `"'`)
	m, err := manifest.LoadFile(manifestPath)
	if err != nil {
		return err
	}
	if err := manifest.Verify(m, ""); err != nil {
		return fmt.Errorf("manifest failed primary Ed25519 check: %w", err)
	}

	// If --dir is given, verify SHA-256 + run GGUF safety scan on every present GGUF before attesting!
	if *dir != "" {
		scanned := 0
		for _, rec := range m.Payload.Files {
			diskPath := filepath.Join(*dir, filepath.FromSlash(rec.Path))
			if _, statErr := os.Stat(diskPath); statErr != nil {
				continue
			}
			got, err := gguf.SHA256File(diskPath)
			if err != nil {
				return err
			}
			if got != rec.SHA256 {
				return fmt.Errorf("SHA-256 mismatch on %s: refusing to attest", rec.Path)
			}
			if strings.HasSuffix(strings.ToLower(rec.Path), ".gguf") {
				rep, serr := gguf.InspectSafety(diskPath)
				if serr != nil {
					return fmt.Errorf("safety scan %s: %w", rec.Path, serr)
				}
				if !rep.Clean() {
					return fmt.Errorf("GGUF safety scan ALERT on %s: refusing to attest (%s)", rec.Path, rep.Summary())
				}
				scanned++
			}
		}
		fmt.Printf("  %s*%s  Verified & safety-scanned %d local GGUF file(s) before attesting.\n", colMint, ansiReset, scanned)
	}

	resolvedKey, err := ensurePersonalSigningKey(*keyPath)
	if err != nil {
		return err
	}
	aud := strings.TrimSpace(*auditor)
	if aud == "" {
		aud = "community-auditor"
	}

	att, err := manifest.AddAttestation(m, resolvedKey, aud, *statement)
	if err != nil {
		return err
	}
	dest := *outPath
	if dest == "" {
		dest = manifestPath
	}
	if err := manifest.SaveFile(dest, m); err != nil {
		return err
	}
	fmt.Printf("  %s*%s  Co-signed %s as %q (pubkey=%.12s...)\n", colMint, ansiReset, dest, att.Auditor, att.PubKeyEd25519)
	fmt.Printf("     Statement: %s\n", att.Statement)
	return nil
}

type pinnedEntry struct {
	ModelID    string `json:"model_id"`
	Slug       string `json:"slug"`
	Quant      string `json:"quant"`
	Source     string `json:"source"`
	PinDir     string `json:"pin_dir"`
	TotalBytes int64  `json:"total_bytes"`
	PinnedAt   string `json:"pinned_at"`
}

func pinsRootDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".spore", "pins"), nil
}

func loadPinRegistry() ([]pinnedEntry, error) {
	root, err := pinsRootDir()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(root, "pins.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var entries []pinnedEntry
	_ = json.Unmarshal(b, &entries)
	return entries, nil
}

func savePinRegistry(entries []pinnedEntry) error {
	root, err := pinsRootDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "pins.json"), append(b, '\n'), 0o644)
}

// cmdPin archives a model release (weights + README/PDF/config docs + signed
// manifest + BEP-52 .torrent) permanently inside ~/.spore/pins/<slug>/ so it
// survives upstream 404/451 takedowns and can be exported to an offline USB bundle.
func cmdPin(args []string) error {
	enableANSI()
	fs := pflag.NewFlagSet("pin", pflag.ExitOnError)
	listOnly := fs.Bool("list", false, "list all permanently pinned archives")
	removeSlug := fs.String("rm", "", "remove a pinned archive by slug or model ID")
	exportDir := fs.String("export", "", "export the pinned release to a self-contained portable/USB folder")
	quant := fs.String("quant", "auto", "quant to pin (default: auto)")
	indexURL := fs.String("index", defaultIndexSpec(), "comma-separated static manifest index mirrors or local dirs")
	openFace := fs.String("openface", "https://openface.co", "OpenFace catalog fallback URL/file")
	hfToken := fs.String("hf-token", os.Getenv("HF_TOKEN"), "optional Hugging Face bearer token")
	trusted := fs.String("trusted-pubkey", "", "pinned base64 Ed25519 pubkey")
	mmproj := fs.Bool("mmproj", true, "include paired vision mmproj if present")
	fs.Parse(args)

	if *listOnly || (len(fs.Args()) == 0 && *removeSlug == "") {
		entries, err := loadPinRegistry()
		if err != nil {
			return err
		}
		root, _ := pinsRootDir()
		fmt.Printf("\n  %sPinned Immutable Archives (%s)%s\n\n", ansiBold+colGlow, root, ansiReset)
		if len(entries) == 0 {
			fmt.Println("  No pinned archives yet. Preserve any model against takedowns with:")
			fmt.Println("    spore pin unsloth/Qwen3-4B-GGUF:auto")
			fmt.Println("    spore pin --export E:\\usb-models unsloth/Qwen3-4B-GGUF:Q4_K_M")
			fmt.Println()
			return nil
		}
		for i, e := range entries {
			fmt.Printf("    %s[%2d]%s  %s%s%s  (%s · %s)\n", colMint, i+1, ansiReset, colCream, e.ModelID, ansiReset, e.Quant, formatHumanBytes(e.TotalBytes))
			fmt.Printf("          %s%s  ·  pinned %s%s\n", colMuted, e.PinDir, e.PinnedAt, ansiReset)
		}
		fmt.Println()
		return nil
	}

	if *removeSlug != "" {
		entries, err := loadPinRegistry()
		if err != nil {
			return err
		}
		needle := strings.ToLower(strings.TrimSpace(*removeSlug))
		var kept []pinnedEntry
		removed := false
		for _, e := range entries {
			if strings.ToLower(e.Slug) == needle || strings.ToLower(e.ModelID) == needle {
				_ = os.RemoveAll(e.PinDir)
				removed = true
				fmt.Printf("  %s*%s  Unpinned & removed %s (%s)\n", colMint, ansiReset, e.ModelID, e.PinDir)
				continue
			}
			kept = append(kept, e)
		}
		if !removed {
			return fmt.Errorf("no pinned archive matched %q", *removeSlug)
		}
		return savePinRegistry(kept)
	}

	rawTarget, inlineQuant := gguf.ParseTarget(strings.Trim(strings.TrimSpace(fs.Args()[0]), `"'`))
	q := *quant
	if inlineQuant != "" {
		q = inlineQuant
	}
	if q == "" {
		q = "auto"
	}

	root, err := pinsRootDir()
	if err != nil {
		return err
	}
	slug := strings.ReplaceAll(strings.Trim(rawTarget, "/"), "/", "__")
	slug = sanitizeShareName(slug)
	pinDir := filepath.Join(root, slug)
	if err := os.MkdirAll(pinDir, 0o755); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var modelID, source, finalQuant string
	var totalBytes int64
	var weightPaths []string

	// Try verified P2P index first, then Hugging Face fallback.
	res, resErr := resolver.Resolve(rawTarget, resolver.Options{
		IndexURL:      *indexURL,
		OpenFaceAPI:   *openFace,
		TrustedPubKey: *trusted,
	})
	if resErr == nil {
		source = res.Source
		modelID = rawTarget
		if res.Manifest != nil {
			modelID = res.Manifest.Payload.ModelID
			if strings.EqualFold(q, "auto") && len(res.Manifest.Payload.Quants) > 0 {
				prof := hw.Detect()
				if best, ok := hw.RecommendQuant(res.Manifest.Payload.Quants, prof.EffectiveBudgetGB); ok {
					q = best.Quant
				}
			}
			_ = manifest.SaveFile(filepath.Join(pinDir, slug+".manifest.json"), res.Manifest)
		}
		eng, err := swarm.NewEngine(swarm.Config{SaveDir: pinDir, AutoPortFallback: true, Seed: false, NoUpload: true})
		if err != nil {
			return err
		}
		defer eng.Close()
		pulled, err := eng.PullGGUF(ctx, res.Spec, q, *mmproj, res.WebSeeds, res.DirectPeers)
		if err != nil {
			return err
		}
		if res.Manifest != nil {
			if err := verifyPulledHashes(res.Manifest, pulled.LocalFiles); err != nil {
				return err
			}
		}
		finalQuant = pulled.Selection.Quant
		totalBytes = pulled.Selection.TotalBytes
		for _, p := range pulled.LocalFiles {
			weightPaths = append(weightPaths, p)
		}
	} else {
		hfRepo, _ := hf.ParseTarget(rawTarget)
		if hfRepo == "" {
			return resErr
		}
		modelID = hfRepo
		source = "Hugging Face (archived + signed locally)"
		files, err := hf.FetchRepoFiles(ctx, hfRepo, *hfToken)
		if err != nil {
			return err
		}
		pulled, err := hf.PullSelected(ctx, hfRepo, files, q, *mmproj, pinDir, *hfToken, false)
		if err != nil {
			return err
		}
		// Also archive README.md alongside weights so the pinned release card survives takedowns!
		if readme, rerr := hf.FetchReadme(ctx, hfRepo, files, *hfToken); rerr == nil && readme != "" {
			_ = os.WriteFile(filepath.Join(filepath.Dir(pulled.LocalPrimaryPath), "README.md"), []byte(readme), 0o644)
		}
		finalQuant = pulled.Selection.Quant
		totalBytes = pulled.Selection.TotalBytes
		for _, p := range pulled.LocalFiles {
			weightPaths = append(weightPaths, p)
		}
		// Mint a permanent signed BEP-52 .torrent + .manifest.json right inside the pin archive!
		archiveFolder := filepath.Dir(pulled.LocalPrimaryPath)
		sp := ui.StartSpinner("minting immutable BEP-52 archive & Ed25519 manifest...")
		if mintRes, merr := swarm.BuildHybridTorrent(archiveFolder, 0, swarm.DefaultTrackers, []string{hf.FileURL(hfRepo, "")}); merr == nil {
			_ = os.WriteFile(filepath.Join(pinDir, slug+".torrent"), mintRes.TorrentBytes, 0o644)
			if keyPath, kerr := ensurePersonalSigningKey(""); kerr == nil {
				var recs []manifest.FileRecord
				for _, mf := range mintRes.Files {
					fp := filepath.Join(archiveFolder, filepath.FromSlash(mf.RelPath))
					pf, isG := gguf.InspectFileOnDisk(mf.RelPath, fp, mf.Size)
					rec := manifest.FileRecord{Path: mf.RelPath, Size: mf.Size, SHA256: mf.SHA256, Quant: "ASSET", ShardIndex: 1, ShardCount: 1, IsDoc: manifest.IsReleaseDoc(mf.RelPath)}
					if isG {
						rec.Quant, rec.ShardIndex, rec.ShardCount, rec.IsMMProj = pf.Quant, pf.ShardIndex, pf.ShardCount, pf.IsMMProj
					}
					recs = append(recs, rec)
				}
				qs, mms := manifest.BuildQuantSummaries(recs)
				if signed, serr := manifest.Sign(manifest.Payload{
					Schema: manifest.SchemaV1, ModelID: modelID, InfoHashV1: mintRes.InfoHashV1, InfoHashV2: mintRes.InfoHashV2,
					PieceLength: mintRes.PieceLength, Magnet: mintRes.Magnet, Files: recs, Quants: qs, MMProjFiles: mms,
				}, keyPath, "pinned-archive"); serr == nil {
					_ = manifest.SaveFile(filepath.Join(pinDir, slug+".manifest.json"), signed)
				}
			}
			sp.StopSuccess("immutable BEP-52 archive & manifest saved")
		} else {
			sp.StopFail()
		}
	}

	// Update pin registry
	entries, _ := loadPinRegistry()
	var updated []pinnedEntry
	for _, e := range entries {
		if e.Slug != slug {
			updated = append(updated, e)
		}
	}
	updated = append(updated, pinnedEntry{
		ModelID:    modelID,
		Slug:       slug,
		Quant:      finalQuant,
		Source:     source,
		PinDir:     pinDir,
		TotalBytes: totalBytes,
		PinnedAt:   time.Now().UTC().Format(time.RFC3339),
	})
	if err := savePinRegistry(updated); err != nil {
		return err
	}

	fmt.Printf("\n  %s*%s  Pinned immutable archive: %s%s%s (%s)\n", colMint, ansiReset, ansiBold+colCream, modelID, ansiReset, finalQuant)
	fmt.Printf("     Location : %s\n", pinDir)
	fmt.Printf("     Files    : %d verified weight file(s) + docs + signed manifest\n", len(weightPaths))

	if *exportDir != "" {
		dest := filepath.Join(*exportDir, slug)
		sp := ui.StartSpinner("exporting portable offline/USB bundle to " + dest + "...")
		if err := copyDirRecursive(pinDir, dest); err != nil {
			sp.StopFail()
			return fmt.Errorf("export bundle: %w", err)
		}
		sp.StopSuccess("exported portable offline bundle -> " + dest)
	}
	return nil
}

func copyDirRecursive(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}

// cmdDHTIndex publishes or resolves a zero-server BEP-44 Ed25519 mutable
// BitTorrent DHT catalog pointer (no DNS, no GitHub, no central web server).
func cmdDHTIndex(args []string) error {
	enableANSI()
	if len(args) < 1 {
		return fmt.Errorf("usage: spore dht-index <publish --pointer <url|cid|magnet> [--key pub.pem] | resolve --pubkey <b64>>")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch strings.ToLower(args[0]) {
	case "publish":
		fs := pflag.NewFlagSet("dht-index publish", pflag.ExitOnError)
		keyPath := fs.String("key", "", "Ed25519 private key PEM (defaults to ~/.spore/publisher.pem)")
		pointer := fs.String("pointer", "", "catalog pointer URL, IPFS CID, or magnet URI (<900 bytes)")
		salt := fs.String("salt", swarm.DefaultDHTCatalogSalt, "BEP-44 namespace salt")
		fs.Parse(args[1:])
		if strings.TrimSpace(*pointer) == "" && len(fs.Args()) > 0 {
			*pointer = fs.Args()[0]
		}
		if strings.TrimSpace(*pointer) == "" {
			return fmt.Errorf("usage: spore dht-index publish --pointer <url|cid|magnet> [--key pub.pem]")
		}
		resolvedKey, err := ensurePersonalSigningKey(*keyPath)
		if err != nil {
			return err
		}
		priv, err := manifest.LoadPrivateKey(resolvedKey)
		if err != nil {
			return err
		}
		sp := ui.StartSpinner("publishing Ed25519-signed catalog pointer to global BitTorrent DHT (BEP-44)...")
		targetHex, seq, err := swarm.PublishDHTCatalog(ctx, priv, *salt, *pointer)
		if err != nil {
			sp.StopFail()
			return err
		}
		sp.StopSuccess(fmt.Sprintf("published BEP-44 DHT pointer (seq=%d, target=%s)", seq, targetHex))
		pubB64 := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
		fmt.Printf("\n  Anyone can resolve this catalog directly from the BitTorrent DHT (zero servers):\n")
		fmt.Printf("    %sspore dht-index resolve --pubkey %s%s\n\n", ansiBold+colCream, pubB64, ansiReset)
		return nil

	case "resolve":
		fs := pflag.NewFlagSet("dht-index resolve", pflag.ExitOnError)
		pubB64 := fs.String("pubkey", "", "publisher base64 Ed25519 public key")
		salt := fs.String("salt", swarm.DefaultDHTCatalogSalt, "BEP-44 namespace salt")
		fs.Parse(args[1:])
		if strings.TrimSpace(*pubB64) == "" && len(fs.Args()) > 0 {
			*pubB64 = fs.Args()[0]
		}
		rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*pubB64))
		if err != nil || len(rawPub) != ed25519.PublicKeySize {
			return fmt.Errorf("valid base64 Ed25519 --pubkey is required")
		}
		sp := ui.StartSpinner("resolving Ed25519-signed catalog pointer from global BitTorrent DHT (BEP-44)...")
		ptr, seq, err := swarm.ResolveDHTCatalog(ctx, ed25519.PublicKey(rawPub), *salt)
		if err != nil {
			sp.StopFail()
			return err
		}
		sp.StopSuccess(fmt.Sprintf("verified BEP-44 DHT pointer (seq=%d)", seq))
		fmt.Printf("  Catalog Pointer: %s%s%s\n", ansiBold+colGlow, ptr, ansiReset)
		fmt.Printf("  Use with: spore search --index %q\n", ptr)
		return nil

	default:
		return fmt.Errorf("unknown dht-index action %q (use publish or resolve)", args[0])
	}
}
