package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/pflag"

	"spore/internal/config"
	"spore/internal/gguf"
	"spore/internal/hw"
	"spore/internal/manifest"
	"spore/internal/pqnet"
	"spore/internal/swarm"
	"spore/internal/ui"
)

type pqPullResult struct {
	Manifest         *manifest.SignedManifest
	LocalPrimaryPath string
	LocalMMProjPath  string
	SavedFiles       []string
	BytesDownloaded  int64
	NegotiatedCurve  string
}

// pullFromPQShare downloads a model, dataset, or arbitrary file/folder directly
// over a pinned Post-Quantum TLS 1.3 (X25519MLKEM768, NIST FIPS 203) stream,
// verifies its hybrid Ed25519 + ML-DSA-65 manifest signature, checks SHA-256
// bit-for-bit, and runs Spore's 5ms GGUF safety scanner on any .gguf files.
func pullFromPQShare(
	ctx context.Context,
	rawURL string,
	quant string,
	wantMMProj bool,
	saveDir string,
	trustedPubKey string,
	allowKeyChange bool,
	skipSHA bool,
) (*pqPullResult, error) {
	target, err := pqnet.DecodeShareURL(rawURL)
	if err != nil {
		return nil, err
	}
	if target.Scheme != pqnet.SchemeFile {
		return nil, fmt.Errorf("expected spore:// file share link (for GPU links use: spore connect %q)", rawURL)
	}

	client := pqnet.NewPinnedClient(target.CertPin, target.Token, 0)
	baseURL := target.BaseHTTPSURL()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/manifest.json", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("PQ TLS connect to %s failed: %w", baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("PQ share rejected request (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	curveLabel := "X25519MLKEM768 (NIST FIPS 203)"
	if resp.TLS != nil {
		curveLabel = pqnet.CurveLabel(resp.TLS.CurveID)
	}

	mBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("read PQ manifest: %w", err)
	}
	m, err := manifest.ParseBytes(mBytes)
	if err != nil {
		return nil, fmt.Errorf("parse PQ manifest: %w", err)
	}
	if err := manifest.Verify(m, trustedPubKey); err != nil {
		return nil, err
	}
	if err := checkTOFU(m, trustedPubKey != "", allowKeyChange); err != nil {
		return nil, err
	}

	sigKind := "Ed25519"
	if m.HasPQSignature() {
		sigKind = "Ed25519 + ML-DSA-65 (FIPS 204)"
	}
	fmt.Fprintf(os.Stderr, "[spore] PQ transport verified: TLS 1.3 · %s\n", curveLabel)
	fmt.Fprintf(os.Stderr, "[spore] signature verified: %s (%s)\n", sigKind, m.Payload.ModelID)

	// Decide which files to pull: GGUF quant-aware if multiple GGUF quants exist,
	// otherwise pull every file in the share (supports arbitrary files & folders!).
	var wantFiles []manifest.FileRecord
	hasGGUF := false
	for _, f := range m.Payload.Files {
		if strings.HasSuffix(strings.ToLower(f.Path), ".gguf") {
			hasGGUF = true
			break
		}
	}
	if hasGGUF && len(m.Payload.Quants) > 1 {
		q := strings.TrimSpace(quant)
		if q == "" || strings.EqualFold(q, "auto") {
			prof := hw.Detect()
			if best, ok := hw.RecommendQuant(m.Payload.Quants, prof.EffectiveBudgetGB); ok {
				q = best.Quant
				fmt.Fprintf(os.Stderr, "[spore] :auto selected %s (~%.1f GB VRAM) for %s\n", best.Quant, best.ApproxVRAMGB, prof.Summary)
			}
		}
		if q != "" {
			sel, serr := gguf.SelectFiles(m.FileEntries(), q, wantMMProj)
			if serr == nil && len(sel.Files) > 0 {
				wantSet := make(map[string]bool, len(sel.Files))
				for _, sf := range sel.Files {
					wantSet[sf] = true
				}
				for _, f := range m.Payload.Files {
					if wantSet[f.Path] {
						wantFiles = append(wantFiles, f)
					}
				}
			}
		}
	}
	if len(wantFiles) == 0 {
		wantFiles = m.Payload.Files
	}

	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		return nil, err
	}

	out := &pqPullResult{
		Manifest:        m,
		NegotiatedCurve: curveLabel,
	}

	var totalExpected int64
	for _, f := range wantFiles {
		totalExpected += f.Size
	}
	var totalDone int64
	started := time.Now()
	barTick := 0

	for _, f := range wantFiles {
		cleanRel := path.Clean("/" + filepath.ToSlash(f.Path))
		cleanRel = strings.TrimPrefix(cleanRel, "/")
		if cleanRel == "" || cleanRel == "." || strings.HasPrefix(cleanRel, "..") {
			return nil, fmt.Errorf("refusing unsafe relative file path %q in manifest", f.Path)
		}
		destPath := filepath.Join(saveDir, filepath.FromSlash(cleanRel))
		if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
			return nil, err
		}

		// Skip download if exact SHA-256 already exists locally!
		if !skipSHA && f.SHA256 != "" {
			if st, serr := os.Stat(destPath); serr == nil && st.Size() == f.Size {
				if existingHash, herr := gguf.SHA256File(destPath); herr == nil && existingHash == f.SHA256 {
					totalDone += f.Size
					out.SavedFiles = append(out.SavedFiles, destPath)
					if f.IsMMProj {
						out.LocalMMProjPath = destPath
					} else if out.LocalPrimaryPath == "" {
						out.LocalPrimaryPath = destPath
					}
					continue
				}
			}
		}

		escapedSegments := strings.Split(cleanRel, "/")
		for i, seg := range escapedSegments {
			escapedSegments[i] = url.PathEscape(seg)
		}
		fileURL := baseURL + "/file/" + strings.Join(escapedSegments, "/")
		fReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
		if err != nil {
			return nil, err
		}
		fResp, err := client.Do(fReq)
		if err != nil {
			return nil, fmt.Errorf("PQ download %s: %w", cleanRel, err)
		}
		if fResp.StatusCode != http.StatusOK {
			fResp.Body.Close()
			return nil, fmt.Errorf("PQ download %s failed: HTTP %d", cleanRel, fResp.StatusCode)
		}

		tmpPath := destPath + ".spore-part"
		outFile, err := os.Create(tmpPath)
		if err != nil {
			fResp.Body.Close()
			return nil, err
		}
		hasher := sha256.New()
		buf := make([]byte, 256*1024)
		lastTick := time.Time{}
		for {
			n, rerr := fResp.Body.Read(buf)
			if n > 0 {
				if _, werr := outFile.Write(buf[:n]); werr != nil {
					outFile.Close()
					fResp.Body.Close()
					os.Remove(tmpPath)
					return nil, werr
				}
				_, _ = hasher.Write(buf[:n])
				totalDone += int64(n)
				out.BytesDownloaded += int64(n)
				if time.Since(lastTick) >= 120*time.Millisecond {
					elapsed := time.Since(started).Seconds()
					speedMB := 0.0
					if elapsed > 0 {
						speedMB = float64(out.BytesDownloaded) / (1024 * 1024) / elapsed
					}
					pct := 0.0
					if totalExpected > 0 {
						pct = float64(totalDone) * 100.0 / float64(totalExpected)
					}
					fmt.Fprintf(os.Stderr, "\r  %s %s %s%5.1f%%%s (%s / %s) · %s↓ %.1f MB/s%s · PQ TLS 1.3   ",
						ui.Frame(barTick), ui.ProgressBar(pct, 24), colMint, pct, ansiReset,
						formatHumanBytes(totalDone), formatHumanBytes(totalExpected), colGlow, speedMB, ansiReset)
					barTick++
					lastTick = time.Now()
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				outFile.Close()
				fResp.Body.Close()
				os.Remove(tmpPath)
				return nil, fmt.Errorf("PQ stream interrupted on %s: %w", cleanRel, rerr)
			}
		}
		fResp.Body.Close()
		if err := outFile.Close(); err != nil {
			os.Remove(tmpPath)
			return nil, err
		}

		gotHash := hex.EncodeToString(hasher.Sum(nil))
		if !skipSHA && f.SHA256 != "" && gotHash != f.SHA256 {
			os.Remove(tmpPath)
			return nil, fmt.Errorf("SHA-256 mismatch on %s (expected %s, got %s)", cleanRel, f.SHA256, gotHash)
		}
		if err := os.Rename(tmpPath, destPath); err != nil {
			os.Remove(tmpPath)
			return nil, err
		}
		out.SavedFiles = append(out.SavedFiles, destPath)
		if f.IsMMProj {
			out.LocalMMProjPath = destPath
		} else if out.LocalPrimaryPath == "" {
			out.LocalPrimaryPath = destPath
		}
	}
	fmt.Fprintf(os.Stderr, "\r  %s*%s  %s %s100.0%%%s  %s received over PQ TLS 1.3 & SHA-256 verified.          \n",
		ansiBold+colMint, ansiReset, ui.ProgressBar(100, 24), colMint, ansiReset, formatHumanBytes(totalDone))

	// Run 5ms GGUF safety scanner on any received .gguf files automatically!
	for _, fp := range out.SavedFiles {
		if strings.HasSuffix(strings.ToLower(fp), ".gguf") {
			rep, serr := gguf.InspectSafety(fp)
			if serr != nil {
				return nil, fmt.Errorf("GGUF safety scan %s: %w", filepath.Base(fp), serr)
			}
			if !rep.Clean() {
				return nil, fmt.Errorf("GGUF safety scan ALERT on %s: %s", filepath.Base(fp), rep.Summary())
			}
			fmt.Fprintf(os.Stderr, "[spore] GGUF safety scan: CLEAN (%s)\n", rep.Summary())
		}
	}
	return out, nil
}

// runShareServe exposes a local GPU inference server (llama-server) over a
// Post-Quantum Hybrid TLS 1.3 (X25519MLKEM768) encrypted tunnel with a pinned
// cert + one-time bearer token so a MacBook or teammate can run coding/chat
// harnesses directly off this machine's desktop GPU over LAN/Wi-Fi.
func runShareServe(ctx context.Context, modelArg string, httpPort int, binPath string) error {
	serverBin, err := ensureRunnerBinary(ctx, binPath)
	if err != nil {
		return err
	}
	absModel, err := filepath.Abs(modelArg)
	if err != nil {
		return err
	}
	st, err := os.Stat(absModel)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return fmt.Errorf("--serve expects a .gguf model file, got directory %q", absModel)
	}
	mmprojPath := findSiblingMMProj(absModel)
	globalCfg := config.LoadGlobal()
	prof := hw.Detect()
	preset, isSaved := config.ResolvePreset(prof, absModel, st.Size(), globalCfg)
	modelLabel := filepath.Base(absModel)

	// Start llama-server strictly on loopback so only our PQ TLS proxy can reach it.
	srv, err := launchChatServer(ctx, serverBin, absModel, mmprojPath, modelLabel, 0, preset, nil)
	if err != nil {
		return err
	}
	defer srv.stop()

	backendURL, err := url.Parse(srv.apiBase)
	if err != nil {
		return err
	}

	lanIP := detectLANIP()
	tlsCfg, certPin, err := pqnet.NewServerTLSConfig([]string{lanIP, "127.0.0.1", "localhost"})
	if err != nil {
		return err
	}
	bearerToken, err := pqnet.GenerateBearerToken()
	if err != nil {
		return err
	}

	listenPort := httpPort
	if listenPort <= 0 {
		listenPort = 11436
	}
	rawLn, err := net.Listen("tcp", fmt.Sprintf(":%d", listenPort))
	if err != nil {
		rawLn, err = net.Listen("tcp", ":0")
		if err != nil {
			return fmt.Errorf("listen PQ GPU tunnel: %w", err)
		}
	}
	tlsLn := tls.NewListener(rawLn, tlsCfg)
	defer tlsLn.Close()
	actualPort := rawLn.Addr().(*net.TCPAddr).Port

	proxy := httputil.NewSingleHostReverseProxy(backendURL)
	proxy.FlushInterval = -1 // zero-latency SSE token streaming

	mux := http.NewServeMux()
	mux.HandleFunc("/spore/meta", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":      modelLabel,
			"device":     srv.device,
			"context":    preset.ContextSize,
			"flash_attn": preset.FlashAttn,
			"pq_cipher":  "TLS 1.3 · X25519MLKEM768 (NIST FIPS 203)",
		})
	})
	mux.Handle("/", proxy)

	httpSrv := &http.Server{Handler: pqnet.RequireBearer(bearerToken, mux)}
	go func() { _ = httpSrv.Serve(tlsLn) }()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	gpuLink := pqnet.EncodeShareURL(pqnet.SchemeGPU, lanIP, actualPort, certPin, bearerToken)
	modeBadge := "Auto"
	if isSaved && !preset.AutoTune {
		modeBadge = "Tuned"
	}

	fmt.Println()
	fmt.Printf("  %s╭──────────────────────────────────────────────────────────────────╮%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %s* SPORE PQ GPU MESH%s  %s%s%s  %s[%s]%s  %s│%s\n",
		colMint, ansiReset, ansiBold+colGlow, ansiReset, colCream, fitWidth(modelLabel, 32), ansiReset, colLavender, fitWidth(modeBadge, 5), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMuted, fitWidth(fmt.Sprintf("Device : %s · ctx %d · fa %s", srv.device, preset.ContextSize, preset.FlashAttn), 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMint, fitWidth("Crypto : TLS 1.3 · X25519MLKEM768 (NIST FIPS 203) + Bearer", 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colCream, fitWidth("Local  : "+srv.apiBase+"/v1", 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s╰──────────────────────────────────────────────────────────────────╯%s\n\n", colMint, ansiReset)
	fmt.Printf("  %sOn your MacBook or teammate machine, run:%s\n", colGlow, ansiReset)
	fmt.Printf("    %sspore connect \"%s\"%s\n\n", ansiBold+colCream, gpuLink, ansiReset)
	fmt.Fprintf(os.Stderr, "  %sPQ-encrypted GPU tunnel listening on %s:%d (Ctrl+C to stop)...%s\n", colMuted, lanIP, actualPort, ansiReset)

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

// cmdConnect connects to a remote `spore share --serve` desktop GPU over a
// verified Post-Quantum TLS 1.3 (X25519MLKEM768) tunnel and exposes a local
// loopback OpenAI/Anthropic-compatible bridge (default http://127.0.0.1:11435)
// so Pi, Cursor, Claude Code, Codex, Open WebUI, and LM Studio can use the
// remote GPU seamlessly.
func cmdConnect(args []string) error {
	enableANSI()
	fs := pflag.NewFlagSet("connect", pflag.ExitOnError)
	localPort := fs.Int("port", 11435, "local loopback API port to expose for your harnesses")
	fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: spore connect [--port 11435] \"spore+gpu://<host>:<port>#<pin>.<token>\"")
	}
	rawURL := strings.Trim(strings.TrimSpace(fs.Args()[0]), `"'`)
	target, err := pqnet.DecodeShareURL(rawURL)
	if err != nil {
		return err
	}
	if target.Scheme != pqnet.SchemeGPU {
		return fmt.Errorf("spore connect expects a spore+gpu:// link (for file shares use: spore pull %q)", rawURL)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Probe remote /spore/meta over pinned PQ TLS 1.3 to verify handshake & token upfront!
	probeClient := pqnet.NewPinnedClient(target.CertPin, target.Token, 10*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.BaseHTTPSURL()+"/spore/meta", nil)
	if err != nil {
		return err
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return fmt.Errorf("PQ connect to %s:%d failed: %w", target.Host, target.Port, err)
	}
	var meta struct {
		Model   string `json:"model"`
		Device  string `json:"device"`
		Context int    `json:"context"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&meta)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("remote GPU rejected token (HTTP %d)", resp.StatusCode)
	}
	curveLabel := "X25519MLKEM768 (NIST FIPS 203)"
	if resp.TLS != nil {
		curveLabel = pqnet.CurveLabel(resp.TLS.CurveID)
	}

	remoteURL, err := url.Parse(target.BaseHTTPSURL())
	if err != nil {
		return err
	}
	proxy := httputil.NewSingleHostReverseProxy(remoteURL)
	proxy.Transport = pqnet.NewPinnedTransport(target.CertPin)
	proxy.FlushInterval = -1
	origDirector := proxy.Director
	proxy.Director = func(r *http.Request) {
		origDirector(r)
		r.Header.Set("Authorization", "Bearer "+target.Token)
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *localPort))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return fmt.Errorf("listen local bridge: %w", err)
		}
	}
	defer ln.Close()
	actualLocalPort := ln.Addr().(*net.TCPAddr).Port
	localBase := fmt.Sprintf("http://127.0.0.1:%d", actualLocalPort)

	srv := &http.Server{Handler: proxy}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	modelLabel := meta.Model
	if modelLabel == "" {
		modelLabel = fmt.Sprintf("%s:%d", target.Host, target.Port)
	}
	fmt.Println()
	fmt.Printf("  %s╭──────────────────────────────────────────────────────────────────╮%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %s* SPORE PQ GPU BRIDGE%s  %s%s%s  %s│%s\n",
		colMint, ansiReset, ansiBold+colGlow, ansiReset, colCream, fitWidth(modelLabel, 39), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMuted, fitWidth(fmt.Sprintf("Remote : %s:%d (%s)", target.Host, target.Port, meta.Device), 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s  %s%s%s  %s│%s\n", colMint, ansiReset, colMint, fitWidth("Tunnel : TLS 1.3 · "+curveLabel, 62), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s├──────────────────────────────────────────────────────────────────┤%s\n", colMint, ansiReset)
	fmt.Printf("  %s│%s  %sPoint Pi, Cursor, Claude Code, Codex, Open WebUI straight here:%s %s│%s\n", colMint, ansiReset, colMuted, ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s    %s%s%s  %s│%s\n", colMint, ansiReset, ansiBold+colCream, fitWidth("OPENAI_BASE_URL="+localBase+"/v1", 60), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s│%s    %s%s%s  %s│%s\n", colMint, ansiReset, colGlow, fitWidth("ANTHROPIC_BASE_URL="+localBase, 60), ansiReset, colMint, ansiReset)
	fmt.Printf("  %s╰──────────────────────────────────────────────────────────────────╯%s\n\n", colMint, ansiReset)
	fmt.Fprintf(os.Stderr, "  %sTunnel active on %s -> PQ TLS -> %s:%d (Ctrl+C to stop)...%s\n", colMuted, localBase, target.Host, target.Port, ansiReset)

	<-ctx.Done()
	return nil
}

// recordPQPullSession logs PQ pull stats cleanly.
func recordPQPullSession(bytesDown int64) {
	printAndRecordSession(swarm.SessionStats{DownloadedBytes: bytesDown}, 1)
}
