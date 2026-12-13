package ollama

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func minimalGGUFBytes(fileType uint32) []byte {
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	binary.Write(&buf, binary.LittleEndian, uint32(3))
	binary.Write(&buf, binary.LittleEndian, uint64(0))
	binary.Write(&buf, binary.LittleEndian, uint64(1))
	key := "general.file_type"
	binary.Write(&buf, binary.LittleEndian, uint64(len(key)))
	buf.WriteString(key)
	binary.Write(&buf, binary.LittleEndian, uint32(4)) // uint32
	binary.Write(&buf, binary.LittleEndian, fileType)
	return buf.Bytes()
}

func TestDiscoverIn_ZeroCopyOllamaBlobs(t *testing.T) {
	root := t.TempDir()
	blobHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	blobPath := filepath.Join(root, "blobs", "sha256-"+blobHex)
	if err := os.MkdirAll(filepath.Dir(blobPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blobPath, minimalGGUFBytes(15), 0o644); err != nil { // 15 = Q4_K_M
		t.Fatal(err)
	}

	mPath := filepath.Join(root, "manifests", "registry.ollama.ai", "library", "qwen3", "8b")
	if err := os.MkdirAll(filepath.Dir(mPath), 0o755); err != nil {
		t.Fatal(err)
	}
	manifestJSON := `{"layers":[{"mediaType":"application/vnd.ollama.image.model","digest":"sha256:` + blobHex + `","size":48}]}`
	if err := os.WriteFile(mPath, []byte(manifestJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	models := DiscoverIn(root)
	if len(models) != 1 {
		t.Fatalf("expected 1 Ollama model, got %d", len(models))
	}
	if models[0].Name != "qwen3:8b" || models[0].Quant != "Q4_K_M" || models[0].BlobPath != blobPath {
		t.Fatalf("unexpected Ollama model: %+v", models[0])
	}
}
