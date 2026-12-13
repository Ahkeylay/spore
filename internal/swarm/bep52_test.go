package swarm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"spore/internal/manifest"
)

func deterministicBytes(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i*31 + int(seed)) & 0xff)
	}
	return b
}

func TestBuildHybridTorrent_ExactPieceLength(t *testing.T) {
	dir := t.TempDir()
	const pieceLen = 64 * 1024 // 64 KiB = 4 blocks of 16 KiB
	data := deterministicBytes(pieceLen, 7)
	fPath := filepath.Join(dir, "exact-Q4_K_M.gguf")
	if err := os.WriteFile(fPath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := BuildHybridTorrent(fPath, pieceLen, nil, nil)
	if err != nil {
		t.Fatalf("BuildHybridTorrent: %v", err)
	}

	mi, err := metainfo.Load(bytes.NewReader(res.TorrentBytes))
	if err != nil {
		t.Fatalf("metainfo.Load: %v", err)
	}
	if _, err := torrent.TorrentSpecFromMetaInfoErr(mi); err != nil {
		t.Fatalf("TorrentSpecFromMetaInfoErr: %v", err)
	}

	// Inspect the bencoded file tree to verify pieces root is NOT all zeros and
	// equals the true BEP-52 Merkle root of the 4 blocks.
	var info map[string]any
	if err := bencode.Unmarshal(mi.InfoBytes, &info); err != nil {
		t.Fatalf("bencode unmarshal info: %v", err)
	}
	ft := info["file tree"].(map[string]any)
	entry := ft["exact-Q4_K_M.gguf"].(map[string]any)[""].(map[string]any)
	gotRoot, ok := entry["pieces root"].(string)
	if !ok || len(gotRoot) != 32 {
		t.Fatalf("missing or invalid pieces root: ok=%v len=%d", ok, len(gotRoot))
	}

	var zero [32]byte
	if bytes.Equal([]byte(gotRoot), zero[:]) {
		t.Fatal("regression: exact-piece-length file produced an all-zero BEP-52 pieces root")
	}

	// Compute expected Merkle root of the 4 16 KiB blocks directly.
	var blocks [][32]byte
	for off := 0; off < len(data); off += bep52BlockSize {
		blocks = append(blocks, sha256.Sum256(data[off:off+bep52BlockSize]))
	}
	wantRoot := merkleRoot(blocks, 0, buildZeroHashes(32))
	if !bytes.Equal([]byte(gotRoot), wantRoot[:]) {
		t.Fatalf("pieces root mismatch: got %x, want %x", []byte(gotRoot), wantRoot)
	}
	// Single-piece files must be omitted from piece layers per BEP-52.
	if len(mi.PieceLayers) != 0 {
		t.Fatalf("expected 0 piece layers for exact single-piece file, got %d", len(mi.PieceLayers))
	}
}

func TestBuildHybridTorrent_MultiFileAndRebuildLocalInfo(t *testing.T) {
	root := filepath.Join(t.TempDir(), "MyModel-GGUF")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	const pieceLen = 64 * 1024 // 64 KiB
	files := map[string][]byte{
		"README.md":             []byte("# Test Model\n"),         // < pieceLen
		"empty.txt":             {},                               // 0 bytes
		"exact-Q4_K_M.gguf":     deterministicBytes(pieceLen, 1),  // == pieceLen
		"multi-Q4_K_M.gguf":     deterministicBytes(pieceLen*2+500, 2), // > pieceLen (partial last piece)
		"sub/nested-Q8_0.gguf":  deterministicBytes(pieceLen*2, 3),     // exact 2 pieces
	}
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res, err := BuildHybridTorrent(root, pieceLen, nil, nil)
	if err != nil {
		t.Fatalf("BuildHybridTorrent: %v", err)
	}

	var recs []manifest.FileRecord
	byName := make(map[string][]LocalFileCandidate)
	for _, mf := range res.Files {
		recs = append(recs, manifest.FileRecord{
			Path:   mf.RelPath,
			Size:   mf.Size,
			SHA256: mf.SHA256,
		})
		abs := filepath.Join(root, filepath.FromSlash(mf.RelPath))
		base := filepath.Base(abs)
		k := strings.ToLower(base)
		byName[k] = append(byName[k], LocalFileCandidate{Name: base, Size: mf.Size, Path: abs})
	}

	payload := manifest.Payload{
		Schema:      manifest.SchemaV1,
		ModelID:     "org/MyModel-GGUF",
		InfoHashV1:  res.InfoHashV1,
		InfoHashV2:  res.InfoHashV2,
		PieceLength: res.PieceLength,
		Magnet:      res.Magnet,
		Files:       recs,
	}

	infoBytes, pieceLayers, ihV1, err := RebuildLocalInfo(payload, root, byName)
	if err != nil {
		t.Fatalf("RebuildLocalInfo: %v", err)
	}
	if ihV1 != res.InfoHashV1 {
		t.Fatalf("rebuilt v1 infohash mismatch: got %s, want %s", ihV1, res.InfoHashV1)
	}
	ihV2Sum := sha256.Sum256(infoBytes)
	if hex.EncodeToString(ihV2Sum[:]) != res.InfoHashV2 {
		t.Fatalf("rebuilt v2 infohash mismatch: got %x, want %s", ihV2Sum, res.InfoHashV2)
	}
	if len(pieceLayers) != 2 {
		t.Fatalf("expected 2 multi-piece file layers, got %d", len(pieceLayers))
	}
}

func TestBuildHybridTorrent_SingleFileRebuild(t *testing.T) {
	dir := t.TempDir()
	const pieceLen = 64 * 1024
	fPath := filepath.Join(dir, "solo-Q4_K_M.gguf")
	if err := os.WriteFile(fPath, deterministicBytes(pieceLen+1234, 9), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := BuildHybridTorrent(fPath, pieceLen, nil, nil)
	if err != nil {
		t.Fatalf("BuildHybridTorrent: %v", err)
	}
	payload := manifest.Payload{
		Schema:      manifest.SchemaV1,
		ModelID:     "org/solo",
		InfoHashV1:  res.InfoHashV1,
		InfoHashV2:  res.InfoHashV2,
		PieceLength: res.PieceLength,
		Magnet:      res.Magnet,
		Files: []manifest.FileRecord{
			{Path: res.Files[0].RelPath, Size: res.Files[0].Size, SHA256: res.Files[0].SHA256},
		},
	}
	byName := map[string][]LocalFileCandidate{
		"solo-q4_k_m.gguf": {{Name: "solo-Q4_K_M.gguf", Size: res.Files[0].Size, Path: fPath}},
	}
	_, pieceLayers, ih, err := RebuildLocalInfo(payload, dir, byName)
	if err != nil {
		t.Fatalf("RebuildLocalInfo: %v", err)
	}
	if ih != res.InfoHashV1 {
		t.Fatalf("single-file rebuilt infohash mismatch: got %s, want %s", ih, res.InfoHashV1)
	}
	if len(pieceLayers) != 1 {
		t.Fatalf("expected 1 piece layer, got %d", len(pieceLayers))
	}
}
