package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"spore/internal/gguf"
	"spore/internal/manifest"
	"spore/internal/pqnet"
)

func TestPQPrivateShareEndToEndAnyFile(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	keyPath := filepath.Join(srcDir, "publisher.pem")
	edPub, err := manifest.GenerateKeypair(keyPath)
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}

	// Arbitrary non-GGUF payload (proves PQ private sharing works for any file, not just GGUFs).
	payloadBytes := bytes.Repeat([]byte("spore-post-quantum-airdrop-payload-"), 2048)
	srcFile := filepath.Join(srcDir, "private-dataset.bin")
	if err := os.WriteFile(srcFile, payloadBytes, 0o644); err != nil {
		t.Fatalf("write srcFile: %v", err)
	}
	wantSHA, err := gguf.SHA256File(srcFile)
	if err != nil {
		t.Fatalf("SHA256File: %v", err)
	}

	signed, err := manifest.Sign(manifest.Payload{
		Schema:      manifest.SchemaV1,
		ModelID:     "lan/private-dataset",
		InfoHashV1:  "1111111111111111111111111111111111111111",
		InfoHashV2:  "2222222222222222222222222222222222222222222222222222222222222222",
		PieceLength: 1 << 20,
		Magnet:      "magnet:?xt=urn:btmh:12202222222222222222222222222222222222222222222222222222222222222222",
		Files: []manifest.FileRecord{{
			Path:       "private-dataset.bin",
			Size:       int64(len(payloadBytes)),
			SHA256:     wantSHA,
			Quant:      "ASSET",
			ShardIndex: 1,
			ShardCount: 1,
		}},
	}, keyPath, "lan")
	if err != nil {
		t.Fatalf("manifest.Sign: %v", err)
	}
	if !signed.HasPQSignature() {
		t.Fatalf("expected ML-DSA-65 signature on share manifest")
	}
	manifestBytes, _ := json.Marshal(signed)

	tlsCfg, certPin, err := pqnet.NewServerTLSConfig([]string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("NewServerTLSConfig: %v", err)
	}
	tok, err := pqnet.GenerateBearerToken()
	if err != nil {
		t.Fatalf("GenerateBearerToken: %v", err)
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	tlsLn := tls.NewListener(rawLn, tlsCfg)
	defer tlsLn.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(manifestBytes)
	})
	mux.HandleFunc("/file/private-dataset.bin", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, srcFile)
	})
	srv := &http.Server{Handler: pqnet.RequireBearer(tok, mux)}
	go func() { _ = srv.Serve(tlsLn) }()
	defer srv.Close()

	port := rawLn.Addr().(*net.TCPAddr).Port
	pqURL := pqnet.EncodeShareURL(pqnet.SchemeFile, "127.0.0.1", port, certPin, tok)

	res, err := pullFromPQShare(context.Background(), pqURL, "", false, dstDir, edPub, false, false)
	if err != nil {
		t.Fatalf("pullFromPQShare: %v", err)
	}
	if res.LocalPrimaryPath == "" {
		t.Fatalf("expected LocalPrimaryPath to be populated")
	}
	gotBytes, err := os.ReadFile(res.LocalPrimaryPath)
	if err != nil {
		t.Fatalf("read pulled file: %v", err)
	}
	if !bytes.Equal(gotBytes, payloadBytes) {
		t.Fatalf("pulled file bytes mismatch (got %d, want %d)", len(gotBytes), len(payloadBytes))
	}
}
