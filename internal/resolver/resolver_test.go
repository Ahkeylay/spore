package resolver

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"spore/internal/manifest"
	"spore/internal/swarm"
)

func mintSignedFixture(t *testing.T, modelID string, content []byte) (*swarm.MintResult, *manifest.SignedManifest, string) {
	t.Helper()
	dir := t.TempDir()
	fPath := filepath.Join(dir, "model-Q4_K_M.gguf")
	if err := os.WriteFile(fPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := swarm.BuildHybridTorrent(fPath, 64*1024, nil, nil)
	if err != nil {
		t.Fatalf("BuildHybridTorrent: %v", err)
	}
	keyPath := filepath.Join(dir, "pub.pem")
	pub, err := manifest.GenerateKeypair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := manifest.Sign(manifest.Payload{
		Schema:      manifest.SchemaV1,
		ModelID:     modelID,
		InfoHashV1:  res.InfoHashV1,
		InfoHashV2:  res.InfoHashV2,
		PieceLength: res.PieceLength,
		Magnet:      res.Magnet,
		Files: []manifest.FileRecord{
			{Path: res.Files[0].RelPath, Size: res.Files[0].Size, SHA256: res.Files[0].SHA256, Quant: "Q4_K_M"},
		},
	}, keyPath, "org")
	if err != nil {
		t.Fatal(err)
	}
	return res, signed, pub
}

func TestVerifyTorrentMatchesManifest_RejectsSwap(t *testing.T) {
	resA, signedA, _ := mintSignedFixture(t, "org/model-a", []byte("model A bytes"))
	resB, _, _ := mintSignedFixture(t, "org/model-b", []byte("attacker model B bytes"))

	miA, err := metainfo.Load(bytes.NewReader(resA.TorrentBytes))
	if err != nil {
		t.Fatal(err)
	}
	miB, err := metainfo.Load(bytes.NewReader(resB.TorrentBytes))
	if err != nil {
		t.Fatal(err)
	}

	if err := VerifyTorrentMatchesManifest(miA, signedA); err != nil {
		t.Fatalf("expected matching torrent A to pass: %v", err)
	}
	if err := VerifyTorrentMatchesManifest(miB, signedA); err == nil {
		t.Fatal("expected swapped torrent B to be rejected against manifest A")
	}
}

func TestResolve_SignatureFailureNeverDowngradesToOpenFace(t *testing.T) {
	_, signed, _ := mintSignedFixture(t, "org/demo", []byte("authentic"))
	// Tamper with the manifest in the static index.
	signed.Payload.Files[0].SHA256 = "tampered"

	indexDir := t.TempDir()
	mPath := filepath.Join(indexDir, "manifests", "org", "demo.manifest.json")
	if err := os.MkdirAll(filepath.Dir(mPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := manifest.SaveFile(mPath, signed); err != nil {
		t.Fatal(err)
	}

	// Provide a valid OpenFace catalog containing the exact same repo_id.
	ofPath := filepath.Join(t.TempDir(), "catalog.jsonl")
	ofLine := `{"repo_id":"org/demo","magnet":"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"}` + "\n"
	if err := os.WriteFile(ofPath, []byte(ofLine), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Resolve("org/demo", Options{
		IndexURL:    indexDir,
		OpenFaceAPI: ofPath,
	})
	if err == nil {
		t.Fatal("expected VerificationError, got nil (downgraded to OpenFace!)")
	}
	var verErr *VerificationError
	if !errors.As(err, &verErr) {
		t.Fatalf("expected VerificationError, got %T: %v", err, err)
	}
}

func TestResolve_LocalIndexTorrentsDirAndRejectsSwappedTorrent(t *testing.T) {
	resA, signedA, pubA := mintSignedFixture(t, "org/demo", []byte("authentic weights"))
	resB, _, _ := mintSignedFixture(t, "org/evil", []byte("evil weights"))

	indexDir := t.TempDir()
	mPath := filepath.Join(indexDir, "manifests", "org", "demo.manifest.json")
	tPath := filepath.Join(indexDir, "torrents", "org", "demo.torrent")
	if err := os.MkdirAll(filepath.Dir(mPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(tPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := manifest.SaveFile(mPath, signedA); err != nil {
		t.Fatal(err)
	}

	// Case 1: valid torrent in index torrents/ directory is attached.
	if err := os.WriteFile(tPath, resA.TorrentBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	resolved, err := Resolve("org/demo", Options{IndexURL: indexDir, TrustedPubKey: pubA})
	if err != nil {
		t.Fatalf("Resolve with valid torrent: %v", err)
	}
	if len(resolved.Spec.InfoBytes) == 0 {
		t.Fatal("expected InfoBytes populated from verified index torrent")
	}

	// Case 2: attacker swaps torrents/org/demo.torrent with resB; must be rejected!
	if err := os.WriteFile(tPath, resB.TorrentBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	resolved, err = Resolve("org/demo", Options{IndexURL: indexDir, TrustedPubKey: pubA})
	if err != nil {
		t.Fatalf("Resolve with swapped torrent should fall back to signed magnet: %v", err)
	}
	if len(resolved.Spec.InfoBytes) != 0 {
		t.Fatal("swapped torrent InfoBytes must NOT be accepted")
	}
	if resolved.Spec.InfoHash.HexString() != resA.InfoHashV1 {
		t.Fatalf("expected signed manifest infohash %s, got %s", resA.InfoHashV1, resolved.Spec.InfoHash.HexString())
	}
}

func TestResolve_RejectsPathTraversal(t *testing.T) {
	indexDir := t.TempDir()
	_, err := Resolve("../../secret", Options{IndexURL: indexDir})
	if err == nil {
		t.Fatal("expected error for path traversal repo ID")
	}
}

func TestResolve_HTTPShareHandoffAndTamperCheck(t *testing.T) {
	resA, signedA, pubA := mintSignedFixture(t, "lan/share-demo", []byte("lan share bytes"))
	resB, _, _ := mintSignedFixture(t, "lan/evil", []byte("tampered bytes"))

	manifestJSON, err := json.Marshal(signedA)
	if err != nil {
		t.Fatal(err)
	}
	serveTorrent := resA.TorrentBytes

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/share.json":
			_ = json.NewEncoder(w).Encode(ShareDescriptor{
				Schema:      "spore/share/v1",
				ModelID:     "lan/share-demo",
				ManifestURL: "/manifest.json",
				TorrentURL:  "/model.torrent",
				PeerPort:    6881,
				LANOnly:     true,
			})
		case "/manifest.json":
			_, _ = w.Write(manifestJSON)
		case "/model.torrent":
			_, _ = w.Write(serveTorrent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Valid share endpoint resolves manifest, verified torrent, and direct peer IP:6881
	resolved, err := Resolve(srv.URL, Options{TrustedPubKey: pubA})
	if err != nil {
		t.Fatalf("Resolve(share URL): %v", err)
	}
	if len(resolved.Spec.InfoBytes) == 0 {
		t.Fatal("expected InfoBytes from verified shared torrent")
	}
	if len(resolved.DirectPeers) != 1 || !strings.HasSuffix(resolved.DirectPeers[0], ":6881") {
		t.Fatalf("expected DirectPeers with :6881, got %v", resolved.DirectPeers)
	}

	// 2. Tampered /model.torrent must be rejected with VerificationError
	serveTorrent = resB.TorrentBytes
	_, err = Resolve(srv.URL, Options{TrustedPubKey: pubA})
	if err == nil {
		t.Fatal("expected VerificationError for swapped shared torrent")
	}
	var verErr *VerificationError
	if !errors.As(err, &verErr) {
		t.Fatalf("expected VerificationError, got %T: %v", err, err)
	}
}

func TestResolve_MultiMirrorFallbackAndHardAbortOnBadSig(t *testing.T) {
	_, signedValid, pubA := mintSignedFixture(t, "org/mirror-demo", []byte("mirror-payload-bytes"))
	_, signedWrong, _ := mintSignedFixture(t, "org/mirror-demo", []byte("wrong-key-payload"))

	validJSON, _ := json.Marshal(signedValid)
	wrongJSON, _ := json.Marshal(signedWrong)

	// Mirror 1 returns HTTP 451 (Unavailable For Legal Reasons / blocked)
	blockedMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked", http.StatusUnavailableForLegalReasons)
	}))
	defer blockedMirror.Close()

	// Mirror 2 serves the valid signed manifest
	goodMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "org__mirror-demo.manifest.json") || strings.HasSuffix(r.URL.Path, "org/mirror-demo.manifest.json") {
			_, _ = w.Write(validJSON)
			return
		}
		http.NotFound(w, r)
	}))
	defer goodMirror.Close()

	// Mirror 3 serves a manifest signed by the WRONG key
	tamperedMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "org__mirror-demo.manifest.json") || strings.HasSuffix(r.URL.Path, "org/mirror-demo.manifest.json") {
			_, _ = w.Write(wrongJSON)
			return
		}
		http.NotFound(w, r)
	}))
	defer tamperedMirror.Close()

	// 1. Blocked mirror (451) must seamlessly fail over to Mirror 2!
	got, err := Resolve("org/mirror-demo", Options{
		IndexURL:      blockedMirror.URL + "," + goodMirror.URL,
		TrustedPubKey: pubA,
	})
	if err != nil {
		t.Fatalf("expected failover from 451 mirror to good mirror, got error: %v", err)
	}
	if got.Manifest == nil || got.Manifest.Payload.ModelID != "org/mirror-demo" {
		t.Fatalf("unexpected resolved manifest: %+v", got)
	}

	// 2. Tampered mirror with wrong Ed25519 signature MUST hard-abort (never silently fall back)!
	_, err = Resolve("org/mirror-demo", Options{
		IndexURL:      tamperedMirror.URL + "," + goodMirror.URL,
		TrustedPubKey: pubA,
	})
	if err == nil {
		t.Fatal("expected VerificationError when mirror serves wrong-key manifest")
	}
	var verErr *VerificationError
	if !errors.As(err, &verErr) {
		t.Fatalf("expected VerificationError, got %T: %v", err, err)
	}
}
