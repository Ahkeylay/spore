package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/pflag"

	"spore/internal/resolver"
)

// relaySession stores a sender's published signed manifest + torrent in memory
// on a `spore relay` node (stateless across restarts, zero weight files stored
// on disk—acts as a pure NAT-traversing handoff & optional WebSeed bridge).
type relaySession struct {
	Token         string
	ModelID       string
	ManifestBytes []byte
	TorrentBytes  []byte
	SenderPeer    string
	CreatedAt     time.Time
	mu            sync.Mutex
	pendingReqs   chan *relayFileRequest
}

type relayFileRequest struct {
	ID       string
	FilePath string
	RangeHdr string
	RespCh   chan relayFileResponse
}

type relayFileResponse struct {
	StatusCode int
	Headers    http.Header
	Body       io.ReadCloser
	Done       chan struct{}
}

// cmdRelay runs a lightweight, self-hostable Spore Relay server so machines
// behind NAT/CGNAT can share models across the internet with `spore share --remote`.
func cmdRelay(args []string) error {
	fs := pflag.NewFlagSet("relay", pflag.ExitOnError)
	listen := fs.String("listen", ":8443", "address:port to listen on")
	publicURL := fs.String("public-url", "", "public base URL announced to senders (e.g. https://relay.example.com)")
	authToken := fs.String("auth-token", os.Getenv("SPORE_RELAY_TOKEN"), "optional bearer token required to register shares")
	fs.Parse(args)

	var (
		mu       sync.RWMutex
		sessions = make(map[string]*relaySession)
		inflight = make(map[string]*relayFileRequest)
	)

	mux := http.NewServeMux()

	// 1. Register a share session (manifest + torrent metadata only; weights stay on sender!)
	mux.HandleFunc("/api/register", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		if *authToken != "" && r.Header.Get("Authorization") != "Bearer "+*authToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ModelID       string `json:"model_id"`
			ManifestBytes []byte `json:"manifest_bytes"`
			TorrentBytes  []byte `json:"torrent_bytes"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
			http.Error(w, "bad payload", http.StatusBadRequest)
			return
		}
		var rb [8]byte
		_, _ = rand.Read(rb[:])
		tok := hex.EncodeToString(rb[:])

		sess := &relaySession{
			Token:         tok,
			ModelID:       req.ModelID,
			ManifestBytes: req.ManifestBytes,
			TorrentBytes:  req.TorrentBytes,
			CreatedAt:     time.Now(),
			pendingReqs:   make(chan *relayFileRequest, 32),
		}
		mu.Lock()
		sessions[tok] = sess
		mu.Unlock()

		base := strings.TrimRight(*publicURL, "/")
		if base == "" {
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			base = scheme + "://" + r.Host
		}
		shareURL := base + "/s/" + tok
		fmt.Fprintf(os.Stderr, "[spore-relay] registered %s -> %s\n", req.ModelID, shareURL)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"token":     tok,
			"share_url": shareURL,
		})
	})

	// 2. Sender polls for incoming file chunk requests from remote receivers behind NAT.
	mux.HandleFunc("/api/poll/", func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.URL.Path, "/api/poll/")
		mu.RLock()
		sess := sessions[tok]
		mu.RUnlock()
		if sess == nil {
			http.NotFound(w, r)
			return
		}
		select {
		case freq := <-sess.pendingReqs:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"id":        freq.ID,
				"file_path": freq.FilePath,
				"range":     freq.RangeHdr,
			})
		case <-time.After(25 * time.Second):
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
		}
	})

	// 3. Sender streams requested byte range back through the relay to waiting receiver.
	mux.HandleFunc("/api/respond/", func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimPrefix(r.URL.Path, "/api/respond/")
		mu.Lock()
		freq := inflight[reqID]
		delete(inflight, reqID)
		mu.Unlock()
		if freq == nil {
			http.NotFound(w, r)
			return
		}
		done := make(chan struct{})
		hdr := make(http.Header)
		for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
			if v := r.Header.Get(k); v != "" {
				hdr.Set(k, v)
			}
		}
		status := http.StatusOK
		if hdr.Get("Content-Range") != "" {
			status = http.StatusPartialContent
		}
		freq.RespCh <- relayFileResponse{
			StatusCode: status,
			Headers:    hdr,
			Body:       r.Body,
			Done:       done,
		}
		<-done
		w.WriteHeader(http.StatusOK)
	})

	// 4. Receiver endpoints: /s/<token>/share.json, /manifest.json, /model.torrent, /files/<path>
	mux.HandleFunc("/s/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/s/")
		parts := strings.SplitN(rest, "/", 2)
		tok := parts[0]
		sub := ""
		if len(parts) == 2 {
			sub = parts[1]
		}
		mu.RLock()
		sess := sessions[tok]
		mu.RUnlock()
		if sess == nil {
			http.NotFound(w, r)
			return
		}

		switch {
		case sub == "share.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resolver.ShareDescriptor{
				Schema:      "spore/share/v1",
				ModelID:     sess.ModelID,
				ManifestURL: "/s/" + tok + "/manifest.json",
				TorrentURL:  "/s/" + tok + "/model.torrent",
				LANOnly:     false,
			})
		case sub == "manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(sess.ManifestBytes)
		case sub == "model.torrent":
			w.Header().Set("Content-Type", "application/x-bittorrent")
			_, _ = w.Write(sess.TorrentBytes)
		case strings.HasPrefix(sub, "files/"):
			fileRel := strings.TrimPrefix(sub, "files/")
			var idb [8]byte
			_, _ = rand.Read(idb[:])
			reqID := hex.EncodeToString(idb[:])
			freq := &relayFileRequest{
				ID:       reqID,
				FilePath: fileRel,
				RangeHdr: r.Header.Get("Range"),
				RespCh:   make(chan relayFileResponse, 1),
			}
			mu.Lock()
			inflight[reqID] = freq
			mu.Unlock()
			select {
			case sess.pendingReqs <- freq:
			case <-time.After(10 * time.Second):
				http.Error(w, "sender busy", http.StatusServiceUnavailable)
				return
			}
			select {
			case resp := <-freq.RespCh:
				for k, vals := range resp.Headers {
					for _, v := range vals {
						w.Header().Add(k, v)
					}
				}
				w.WriteHeader(resp.StatusCode)
				_, _ = io.Copy(w, resp.Body)
				close(resp.Done)
			case <-time.After(30 * time.Second):
				mu.Lock()
				delete(inflight, reqID)
				mu.Unlock()
				http.Error(w, "sender timed out", http.StatusGatewayTimeout)
			case <-r.Context().Done():
				mu.Lock()
				delete(inflight, reqID)
				mu.Unlock()
			}
		default:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintf(w, "Spore Remote Share: %s\n\nPull:\n  spore pull %s\n\nRun:\n  spore run %s\n",
				sess.ModelID, "http://"+r.Host+"/s/"+tok, "http://"+r.Host+"/s/"+tok)
		}
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{Addr: *listen, Handler: mux}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	fmt.Fprintf(os.Stderr, "[spore-relay] listening on %s (Ctrl+C to stop)...\n", *listen)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// registerWithRelay uploads signed manifest + torrent metadata to a `spore relay`
// server and starts a background goroutine serving requested file ranges back
// over HTTPS so receivers behind NAT can pull via WebSeed + P2P.
func registerWithRelay(
	ctx context.Context,
	relayBase string,
	authToken string,
	modelID string,
	manifestBytes []byte,
	torrentBytes []byte,
	rootDir string,
) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(relayBase), "/")
	body, _ := json.Marshal(map[string]any{
		"model_id":       modelID,
		"manifest_bytes": manifestBytes,
		"torrent_bytes":  torrentBytes,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/register", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if authToken != "" {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("connect to relay %s: %w", base, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("relay %s returned HTTP %d", base, resp.StatusCode)
	}
	var out struct {
		Token    string `json:"token"`
		ShareURL string `json:"share_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}

	// Start reverse-stream worker so the relay can serve byte ranges to remote peers.
	go relayServeLoop(ctx, base, out.Token, rootDir)
	return out.ShareURL, nil
}

func relayServeLoop(ctx context.Context, relayBase, token, rootDir string) {
	pollClient := &http.Client{Timeout: 35 * time.Second}
	pushClient := &http.Client{Timeout: 0}
	for {
		if ctx.Err() != nil {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, relayBase+"/api/poll/"+token, nil)
		if err != nil {
			return
		}
		resp, err := pollClient.Do(req)
		if err != nil {
			time.Sleep(1 * time.Second)
			continue
		}
		if resp.StatusCode == http.StatusNoContent {
			resp.Body.Close()
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			time.Sleep(2 * time.Second)
			continue
		}
		var freq struct {
			ID       string `json:"id"`
			FilePath string `json:"file_path"`
			Range    string `json:"range"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&freq); err != nil {
			resp.Body.Close()
			continue
		}
		resp.Body.Close()
		go fulfillRelayFileReq(ctx, pushClient, relayBase, freq.ID, rootDir, freq.FilePath, freq.Range)
	}
}

func fulfillRelayFileReq(ctx context.Context, client *http.Client, relayBase, reqID, rootDir, relPath, rangeHdr string) {
	if strings.Contains(relPath, "..") || strings.HasPrefix(relPath, "/") {
		return
	}
	full := rootDir + string(os.PathSeparator) + strings.ReplaceAll(relPath, "/", string(os.PathSeparator))
	f, err := os.Open(full)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return
	}

	var start int64
	end := fi.Size() - 1
	hasRange := false
	if strings.HasPrefix(rangeHdr, "bytes=") {
		spec := strings.TrimPrefix(rangeHdr, "bytes=")
		if dash := strings.IndexByte(spec, '-'); dash >= 0 {
			var s, e int64
			if dash > 0 {
				_, _ = fmt.Sscanf(spec[:dash], "%d", &s)
			}
			if dash < len(spec)-1 {
				_, _ = fmt.Sscanf(spec[dash+1:], "%d", &e)
				if e < end {
					end = e
				}
			}
			start = s
			hasRange = true
		}
	}
	length := end - start + 1
	if start > 0 {
		_, _ = f.Seek(start, io.SeekStart)
	}
	reader := io.LimitReader(f, length)
	pushReq, err := http.NewRequestWithContext(ctx, http.MethodPost, relayBase+"/api/respond/"+reqID, reader)
	if err != nil {
		return
	}
	pushReq.ContentLength = length
	pushReq.Header.Set("Content-Type", "application/octet-stream")
	pushReq.Header.Set("Accept-Ranges", "bytes")
	if hasRange {
		pushReq.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, fi.Size()))
	}
	if resp, err := client.Do(pushReq); err == nil {
		resp.Body.Close()
	}
}
