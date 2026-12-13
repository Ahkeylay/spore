package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	generics "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	tstorage "github.com/anacrolix/torrent/storage"
	"github.com/spf13/pflag"

	"spore/internal/gguf"
	"spore/internal/manifest"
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
	keyPath := fs.String("key", "", "Ed25519 signing key PEM (auto-created at ~/.spore/publisher.pem if omitted)")
	swarmName := fs.String("swarm", "", "optional private team swarm profile (uses org signing key & settings)")
	port := fs.Int("port", 6881, "BitTorrent listen port")
	httpPort := fs.Int("http-port", 7881, "local HTTP handoff port for the share URL")
	maxUp := fs.Int("max-upload", 0, "upload cap in KB/s (0 = unlimited LAN speed)")
	global := fs.Bool("global", false, "share across the internet over public P2P DHT + trackers (prints global magnet command)")
	public := fs.Bool("public", false, "alias for --global (enable public DHT + trackers)")
	remote := fs.Bool("remote", false, "publish via a Spore Relay for strict-NAT remote sharing")
	relayURL := fs.String("relay", os.Getenv("SPORE_RELAY"), "Spore Relay base URL for --remote (e.g. https://relay.example.com)")
	relayToken := fs.String("relay-token", os.Getenv("SPORE_RELAY_TOKEN"), "optional bearer token for --relay")
	fs.Parse(args)
	isGlobal := *global || *public

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore share [flags] <file-or-dir>")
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
	mintRes, err := swarm.BuildHybridTorrent(absTarget, 0, trackers, nil)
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
		fmt.Printf("\n  %sGlobal internet P2P command (anyone in the world, zero server needed):%s\n", colGlow, ansiReset)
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
