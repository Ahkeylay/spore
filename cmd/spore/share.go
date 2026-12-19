package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	generics "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	tstorage "github.com/anacrolix/torrent/storage"
	"github.com/spf13/pflag"

	"spore/internal/gguf"
	"spore/internal/manifest"
	"spore/internal/pqnet"
	"spore/internal/resolver"
	"spore/internal/swarm"
	"spore/internal/ui"
)

// ensurePersonalSigningKey returns ~/.spore/publisher.pem, auto-generating a
// personal Ed25519 keypair once on first use so `spore share` needs zero setup.
func ensurePersonalSigningKey(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".spore")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	keyPath := filepath.Join(dir, "publisher.pem")
	if _, err := os.Stat(keyPath); os.IsNotExist(err) {
		pub, err := manifest.GenerateKeypair(keyPath)
		if err != nil {
			return "", fmt.Errorf("auto-generate signing key: %w", err)
		}
		fmt.Fprintf(os.Stderr, "[spore] created personal signing key -> %s (pubkey=%.12s...)\n", keyPath, pub)
	}
	return keyPath, nil
}

// detectLANIP returns the machine's primary non-loopback IPv4 LAN address,
// skipping virtual Docker/WSL/Hyper-V/VPN adapters that aren't reachable from
// other devices on the local network.
func detectLANIP() string {
	if conn, err := net.DialTimeout("udp4", "1.1.1.1:80", 500*time.Millisecond); err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.TCPAddr); ok && addr.IP != nil {
			return addr.IP.String()
		}
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil && !addr.IP.IsLoopback() {
			return addr.IP.String()
		}
	}
	ifaces, err := net.Interfaces()
	if err == nil {
		var fallback string
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			lowName := strings.ToLower(iface.Name)
			if strings.Contains(lowName, "vethernet") ||
				strings.Contains(lowName, "wsl") ||
				strings.Contains(lowName, "docker") ||
				strings.Contains(lowName, "hyper-v") ||
				strings.Contains(lowName, "vmware") ||
				strings.Contains(lowName, "virtualbox") ||
				strings.Contains(lowName, "vbox") ||
				strings.Contains(lowName, "tailscale") ||
				strings.Contains(lowName, "zerotier") {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if ipNet, ok := a.(*net.IPNet); ok {
					ip4 := ipNet.IP.To4()
					if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
						continue
					}
					s := ip4.String()
					// Prefer standard home/office LAN ranges (192.168.x.x, 10.x.x.x).
					if strings.HasPrefix(s, "192.168.") || strings.HasPrefix(s, "10.") {
						return s
					}
					if fallback == "" {
						fallback = s
					}
				}
			}
		}
		if fallback != "" {
			return fallback
		}
	}
	return "127.0.0.1"
}

func sanitizeShareName(name string) string {
	name = strings.TrimSuffix(name, filepath.Ext(name))
	name = strings.ReplaceAll(name, " ", "-")
	name = strings.ReplaceAll(name, "\\", "-")
	name = strings.ReplaceAll(name, "/", "-")
	if name == "" {
		return "model"
	}
	return name
}

func cmdShare(args []string) error {
	enableANSI()
	fs := pflag.NewFlagSet("share", pflag.ExitOnError)
	modelID := fs.String("model-id", "", "optional model ID (defaults to lan/<name>)")
	keyPath := fs.String("key", "", "hybrid Ed25519 + ML-DSA-65 signing key PEM (auto-created at ~/.spore/publisher.pem if omitted)")
	swarmName := fs.String("swarm", "", "optional private team swarm profile (uses org signing key & settings)")
	port := fs.Int("port", 6881, "BitTorrent listen port (used with --global / --plain-http)")
	httpPort := fs.Int("http-port", 7881, "local PQ HTTPS / HTTP handoff port")
	maxUp := fs.Int("max-upload", 0, "upload cap in KB/s (0 = unlimited LAN speed)")
	global := fs.Bool("global", false, "share publicly across the internet over BitTorrent v2 DHT + trackers (prints global magnet)")
	public := fs.Bool("public", false, "alias for --global (enable public DHT + trackers)")
	serveGPU := fs.Bool("serve", false, "share this desktop's live GPU inference endpoint over a PQ-encrypted LAN tunnel (`spore connect`)")
	binPath := fs.String("bin", "", "optional inference server binary for --serve")
	plainHTTP := fs.Bool("plain-http", false, "disable PQ TLS encryption and use legacy plain-HTTP LAN BitTorrent handoff")
	remote := fs.Bool("remote", false, "publish via a Spore Relay for strict-NAT remote sharing")
	relayURL := fs.String("relay", os.Getenv("SPORE_RELAY"), "Spore Relay base URL for --remote (e.g. https://relay.example.com)")
	relayToken := fs.String("relay-token", os.Getenv("SPORE_RELAY_TOKEN"), "optional bearer token for --relay")
	fs.Parse(args)
	isGlobal := *global || *public

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore share [--serve | --global | --remote] <model-file-or-dir>")
	}

	if *serveGPU {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		rawModel := strings.Trim(strings.TrimSpace(fs.Args()[0]), `"'`)
		gpuPort := *httpPort
		if !fs.Changed("http-port") {
			gpuPort = 11436
		}
		return runShareServe(ctx, rawModel, gpuPort, *binPath)
	}

	ps, err := loadSwarmProfile(*swarmName)
	if err != nil {
		return err
	}
	if ps != nil {
		if *keyPath == "" && ps.PrivateKeyPath != "" {
			*keyPath = ps.PrivateKeyPath
		}
		if *relayURL == "" && ps.RelayURL != "" {
			*relayURL = ps.RelayURL
		}
	}

	rawPath := strings.Trim(strings.TrimSpace(fs.Args()[0]), `"'`)
	absTarget, err := filepath.Abs(rawPath)
	if err != nil {
		return err
	}
	st, err := os.Stat(absTarget)
	if err != nil {
		return err
	}

	resolvedKey, err := ensurePersonalSigningKey(*keyPath)
	if err != nil {
		return err
	}

	id := *modelID
	if id == "" {
		prefix := "lan"
		if ps != nil && ps.Org != "" {
			prefix = ps.Org
		}
		id = prefix + "/" + sanitizeShareName(filepath.Base(absTarget))
	}

	var trackers []string
	if isGlobal {
		trackers = swarm.DefaultTrackers
	}
	sp := ui.StartSpinner(fmt.Sprintf("hashing & signing %s for P2P sharing...", filepath.Base(absTarget)))
	mintRes, err := swarm.BuildHybridTorrent(absTarget, 0, nil, trackers)
	if err != nil {
		sp.StopFail()
		return err
	}
	sp.StopSuccess(fmt.Sprintf("signed %s (%d file(s))", filepath.Base(absTarget), len(mintRes.Files)))

	var recs []manifest.FileRecord
	var totalBytes int64
	for _, mf := range mintRes.Files {
		diskPath := absTarget
		if st.IsDir() {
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
			rec.IsDoc = true
		}
		if isGGUF {
			rec.Quant = pf.Quant
			rec.ShardIndex = pf.ShardIndex
			rec.ShardCount = pf.ShardCount
			rec.IsMMProj = pf.IsMMProj
		}
		totalBytes += mf.Size
		recs = append(recs, rec)
	}
	quants, mmprojs := manifest.BuildQuantSummaries(recs)

	payload := manifest.Payload{
		Schema:      manifest.SchemaV1,
		ModelID:     id,
		InfoHashV1:  mintRes.InfoHashV1,
		InfoHashV2:  mintRes.InfoHashV2,
		PieceLength: mintRes.PieceLength,
		Magnet:      mintRes.Magnet,
		Files:       recs,
		Quants:      quants,
		MMProjFiles: mmprojs,
	}
	signed, err := manifest.Sign(payload, resolvedKey, "lan")
	if err != nil {
		return err
	}
	manifestBytes, err := json.MarshalIndent(signed, "", "  ")
	if err != nil {
		return err
	}

	// Default Private Mode: Post-Quantum Hybrid TLS 1.3 (X25519MLKEM768) AirDrop
	// for ANY GGUF model, dataset, LoRA, archive, or folder — zero plain HTTP,
	// zero public DHT leak, exact SHA-256 cert pin + Bearer auth + ML-DSA-65 manifest!
	if !isGlobal && !*remote && !*plainHTTP {
		return servePQPrivateShare(absTarget, st.IsDir(), id, signed, manifestBytes, mintRes.Files, totalBytes, *httpPort)
	}

	// Public / Global / Relay / Legacy Plain-HTTP BitTorrent v2 Mode (100% preserved!).
	// Seed in-place from the parent directory of absTarget (zero disk copies, read-only).
	dataDir := filepath.Dir(absTarget)
	lanOnly := !isGlobal

	eng, err := swarm.NewEngine(swarm.Config{
		SaveDir:          dataDir,
		ListenPort:       *port,
		AutoPortFallback: !fs.Changed("port"),
		MaxUploadKBps:    *maxUp,
		Seed:             true,
		NoUpload:         false,
		LANOnly:          lanOnly,
	})
	if err != nil {
		return err
	}
	defer eng.Close()

	mi, err := metainfo.Load(bytes.NewReader(mintRes.TorrentBytes))
	if err != nil {
		return err
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return err
	}
	storage := tstorage.NewFileOpts(tstorage.NewFileClientOpts{
		ClientBaseDir:   dataDir,
		UsePartFiles:    generics.Some(false),
		KeepFileModes:   true,
		PieceCompletion: tstorage.NewMapPieceCompletion(),
	})
	defer storage.Close()
	spec.AddTorrentOpts.Storage = storage
	spec.AddTorrentOpts.DisallowDataDownload = true

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	t, err := swarm.AddRawSpec(ctx, eng.Client(), spec)
	if err != nil {
		return err
	}
	eng.AnnounceLAN(t)
	t.VerifyData()

	// Start built-in HTTP handoff server (serves /share.json, /manifest.json, /model.torrent, and optional /bin/*)
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", *httpPort))
	if err != nil {
		ln, err = net.Listen("tcp", ":0")
		if err != nil {
			return fmt.Errorf("start share handoff server: %w", err)
		}
	}
	defer ln.Close()
	actualHTTPPort := ln.Addr().(*net.TCPAddr).Port
	actualBTPort := eng.Client().LocalPort()
	lanIP := detectLANIP()
	shareURL := fmt.Sprintf("http://%s:%d", lanIP, actualHTTPPort)
	remoteURL := ""
	if *remote {
		if strings.TrimSpace(*relayURL) == "" {
			return fmt.Errorf("--remote requires --relay <url> (or SPORE_RELAY env var); self-host one with `spore relay --listen :8443`")
		}
		rURL, rerr := registerWithRelay(ctx, *relayURL, *relayToken, id, manifestBytes, mintRes.TorrentBytes, dataDir)
		if rerr != nil {
			return rerr
		}
		remoteURL = rURL
		shareURL = rURL
	}

	descBytes, _ := json.MarshalIndent(resolver.ShareDescriptor{
		Schema:      "spore/share/v1",
		ModelID:     id,
		ManifestURL: "/manifest.json",
		TorrentURL:  "/model.torrent",
		PeerPort:    actualBTPort,
		LANOnly:     lanOnly,
	}, "", "  ")

	mux := http.NewServeMux()
	mux.HandleFunc("/share.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(descBytes)
	})
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(manifestBytes)
	})
	mux.HandleFunc("/model.torrent", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-bittorrent")
		_, _ = w.Write(mintRes.TorrentBytes)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "spore share: %s (%s)\n\n", id, formatHumanBytes(totalBytes))
		fmt.Fprintf(w, "Pull on another machine:\n  spore pull %s\n\n", shareURL)
		fmt.Fprintf(w, "Pull & run immediately:\n  spore run %s\n", shareURL)
	})

	srv := &http.Server{Handler: mux}
	go func() {
		_ = srv.Serve(ln)
	}()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	fileLine := fitWidth(fmt.Sprintf("%s (%s)", filepath.Base(absTarget), formatHumanBytes(totalBytes)), 60)
	pullLine := fitWidth("spore pull "+shareURL, 60)
	runLine := fitWidth("spore chat "+shareURL, 60)
	modeLabel := "* SPORE LIVE SHARE (LAN)"
	if remoteURL != "" {
		modeLabel = "* SPORE REMOTE RELAY SHARE"
	} else if isGlobal {
		modeLabel = "* SPORE GLOBAL P2P SHARE (INTERNET + LAN)"
	}
	fmt.Println()
	fmt.Printf("  %s╭──────────────────────────────────────────────────────────────────╮%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, ansiBold+colGlow, fitWidth(modeLabel, 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s    %s%s%s  %s│%s\n", colMint, ansiReset, colCream, fileLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s├──────────────────────────────────────────────────────────────────┤%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %sOn another machine on your LAN, run:%s                            %s│%s\n", colMint, ansiReset, colMuted, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s    %s%s%s  %s│%s\n", colMint, ansiReset, ansiBold+colCream, pullLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s    %s%s%s  %s│%s\n", colMint, ansiReset, colGlow, runLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s╰──────────────────────────────────────────────────────────────────╯%s\n", colMint, ansiReset)
	if isGlobal && mintRes.Magnet != "" {
		fmt.Printf("\n  %sGlobal internet P2P command (WebRTC NAT-punch + BitTorrent v2 — zero server needed):%s\n", colGlow, ansiReset)
		fmt.Printf("    %sspore pull \"%s\"%s\n", ansiBold+colCream, mintRes.Magnet, ansiReset)
	}
	fmt.Println()
	fmt.Fprintf(os.Stderr, "[spore] seeding on %s:%d (Ctrl+C to stop)...\n", lanIP, actualBTPort)

	sess := swarm.AnimateSeedingLoop(ctx, t)
	printAndRecordSession(sess, 0)
	return nil
}

// fitWidth truncates s to at most width runes (with "...") and right-pads with
// spaces to exactly width runes so Unicode box borders never shift or break.
func fitWidth(s string, width int) string {
	runes := []rune(s)
	if len(runes) > width {
		if width <= 3 {
			return string(runes[:width])
		}
		return string(runes[:width-3]) + "..."
	}
	if len(runes) < width {
		return s + strings.Repeat(" ", width-len(runes))
	}
	return s
}

type countingResponseWriter struct {
	http.ResponseWriter
	bytesSent *atomic.Int64
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.bytesSent.Add(int64(n))
	}
	return n, err
}

// servePQPrivateShare streams any local file or directory (GGUF model, dataset,
// LoRA, video, archive, etc.) strictly over Post-Quantum Hybrid TLS 1.3
// (X25519MLKEM768, NIST FIPS 203) with an exact SHA-256 cert pin, Bearer auth,
// and a hybrid Ed25519 + ML-DSA-65 signed manifest — zero plain HTTP and zero
// public DHT broadcast.
func servePQPrivateShare(
	absTarget string,
	isDir bool,
	id string,
	signed *manifest.SignedManifest,
	manifestBytes []byte,
	files []swarm.MintedFile,
	totalBytes int64,
	httpPort int,
) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lanIP := detectLANIP()
	tlsCfg, certPin, err := pqnet.NewServerTLSConfig([]string{lanIP, "127.0.0.1", "localhost"})
	if err != nil {
		return err
	}
	bearerToken, err := pqnet.GenerateBearerToken()
	if err != nil {
		return err
	}

	rawLn, err := net.Listen("tcp", fmt.Sprintf(":%d", httpPort))
	if err != nil {
		rawLn, err = net.Listen("tcp", ":0")
		if err != nil {
			return fmt.Errorf("start PQ share server: %w", err)
		}
	}
	tlsLn := tls.NewListener(rawLn, tlsCfg)
	defer tlsLn.Close()
	actualPort := rawLn.Addr().(*net.TCPAddr).Port

	// Exact allow-list mapping normalized RelPath -> absolute disk path.
	fileMap := make(map[string]string, len(files))
	hasGGUF := false
	for _, mf := range files {
		cleanRel := strings.TrimPrefix(path.Clean("/"+filepath.ToSlash(mf.RelPath)), "/")
		diskPath := absTarget
		if isDir {
			diskPath = filepath.Join(absTarget, filepath.FromSlash(mf.RelPath))
		}
		fileMap[cleanRel] = diskPath
		if strings.HasSuffix(strings.ToLower(cleanRel), ".gguf") {
			hasGGUF = true
		}
	}

	var uploadedBytes atomic.Int64
	var activePeers atomic.Int64

	mux := http.NewServeMux()
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(manifestBytes)
	})
	mux.HandleFunc("/file/", func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/file/")
		rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
		diskPath, ok := fileMap[rel]
		if !ok {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(diskPath)
		if err != nil {
			http.Error(w, "file unavailable", http.StatusInternalServerError)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			http.Error(w, "stat failed", http.StatusInternalServerError)
			return
		}
		activePeers.Add(1)
		defer activePeers.Add(-1)
		cw := &countingResponseWriter{ResponseWriter: w, bytesSent: &uploadedBytes}
		http.ServeContent(cw, r, filepath.Base(diskPath), st.ModTime(), f)
	})

	srv := &http.Server{Handler: pqnet.RequireBearer(bearerToken, mux)}
	go func() { _ = srv.Serve(tlsLn) }()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	pqLink := pqnet.EncodeShareURL(pqnet.SchemeFile, lanIP, actualPort, certPin, bearerToken)
	sigLabel := "Ed25519"
	if signed != nil && signed.HasPQSignature() {
		sigLabel = "Ed25519 + ML-DSA-65 (NIST FIPS 204)"
	}
	fileLine := fitWidth(fmt.Sprintf("%s (%s · %d file(s))", filepath.Base(absTarget), formatHumanBytes(totalBytes), len(files)), 60)

	fmt.Println()
	fmt.Printf("  %s╭──────────────────────────────────────────────────────────────────╮%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, ansiBold+colGlow, fitWidth("* SPORE POST-QUANTUM PRIVATE SHARE (END-TO-END ENCRYPTED)", 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s    %s%s%s  %s│%s\n", colMint, ansiReset, colCream, fileLine, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s├──────────────────────────────────────────────────────────────────┤%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMint, fitWidth("Transport : TLS 1.3 · X25519MLKEM768 (NIST FIPS 203)", 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colLavender, fitWidth("Identity  : "+sigLabel, 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMuted, fitWidth("Privacy   : Zero public DHT · Cert-pinned · Bearer-authenticated", 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s╰──────────────────────────────────────────────────────────────────╯%s\n\n", colMint, ansiReset)
	fmt.Printf("  %sOn the receiving machine (PC / Mac / Linux), run:%s\n", colGlow, ansiReset)
	fmt.Printf("    %sspore pull \"%s\"%s\n", ansiBold+colCream, pqLink, ansiReset)
	if hasGGUF {
		fmt.Printf("    %sspore chat \"%s\"%s\n", colGlow, pqLink, ansiReset)
	}
	fmt.Printf("\n  %sNeed public internet seeding instead? Re-run with: spore share --global <path>%s\n\n", colMuted, ansiReset)
	fmt.Fprintf(os.Stderr, "[spore] PQ TLS 1.3 share listening on %s:%d (Ctrl+C to stop)...\n", lanIP, actualPort)

	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	var prevBytes int64
	prevTime := time.Now()
	tick := 0
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(os.Stderr)
			printAndRecordSession(swarm.SessionStats{UploadedBytes: uploadedBytes.Load()}, 0)
			return nil
		case now := <-ticker.C:
			cur := uploadedBytes.Load()
			dt := now.Sub(prevTime).Seconds()
			rateMB := 0.0
			if dt > 0 && cur > prevBytes {
				rateMB = float64(cur-prevBytes) / (1024 * 1024) / dt
			}
			prevBytes = cur
			prevTime = now
			frame := ui.Frame(tick)
			tick++
			fmt.Fprintf(os.Stderr, "\r  %s %sPQ encrypted%s · %s↑ %.1f MB/s%s · sent %s · active: %d   ",
				frame, colMint, ansiReset, colGlow, rateMB, ansiReset, formatHumanBytes(cur), activePeers.Load())
		}
	}
}
