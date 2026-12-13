package ollama

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"spore/internal/gguf"
)

// Model represents an installed Ollama model whose underlying GGUF blob lives
// in Ollama's content-addressed blob store and can be launched or shared zero-copy.
type Model struct {
	Name        string // e.g. "qwen3:8b" or "hf.co/unsloth/Qwen3:Q4_K_M"
	Digest      string // sha256:...
	Quant       string // detected from GGUF header or tag
	Size        int64
	BlobPath    string // absolute path to ~/.ollama/models/blobs/sha256-...
}

type ociManifest struct {
	Layers []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	} `json:"layers"`
}

// DefaultModelsDir locates Ollama's models directory ($OLLAMA_MODELS or ~/.ollama/models).
func DefaultModelsDir() string {
	if env := strings.TrimSpace(os.Getenv("OLLAMA_MODELS")); env != "" {
		if st, err := os.Stat(env); err == nil && st.IsDir() {
			return env
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	cand := filepath.Join(home, ".ollama", "models")
	if st, err := os.Stat(cand); err == nil && st.IsDir() {
		return cand
	}
	return ""
}

// Discover scans Ollama's local manifests/ directory and resolves each model's
// GGUF weight blob path with zero copying.
func Discover() []Model {
	root := DefaultModelsDir()
	if root == "" {
		return nil
	}
	return DiscoverIn(root)
}

// DiscoverIn scans a specific Ollama models root directory.
func DiscoverIn(modelsRoot string) []Model {
	manifestsRoot := filepath.Join(modelsRoot, "manifests")
	blobsRoot := filepath.Join(modelsRoot, "blobs")
	if st, err := os.Stat(manifestsRoot); err != nil || !st.IsDir() {
		return nil
	}

	var out []Model
	seenBlob := make(map[string]bool)

	_ = filepath.WalkDir(manifestsRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		var m ociManifest
		if err := json.Unmarshal(b, &m); err != nil {
			return nil
		}
		var modelDigest string
		for _, layer := range m.Layers {
			if layer.MediaType == "application/vnd.ollama.image.model" && strings.HasPrefix(layer.Digest, "sha256:") {
				modelDigest = layer.Digest
				break
			}
		}
		if modelDigest == "" {
			return nil
		}
		blobName := strings.Replace(modelDigest, ":", "-", 1)
		blobPath := filepath.Join(blobsRoot, blobName)
		fi, err := os.Stat(blobPath)
		if err != nil || fi.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(manifestsRoot, p)
		if err != nil {
			return nil
		}
		displayName := formatOllamaName(filepath.ToSlash(rel))

		// Verify it's a real GGUF blob and read its quant from header.
		quant, err := gguf.ReadHeaderQuant(blobPath)
		if err != nil {
			// Skip non-GGUF layers safely.
			return nil
		}
		if quant == "" {
			quant = "GGUF"
		}

		key := displayName + "|" + modelDigest
		if seenBlob[key] {
			return nil
		}
		seenBlob[key] = true

		out = append(out, Model{
			Name:     displayName,
			Digest:   modelDigest,
			Quant:    quant,
			Size:     fi.Size(),
			BlobPath: blobPath,
		})
		return nil
	})

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// formatOllamaName turns "registry.ollama.ai/library/qwen3/8b" into "qwen3:8b",
// and "hf.co/unsloth/Qwen3-GGUF/Q4_K_M" into "hf.co/unsloth/Qwen3-GGUF:Q4_K_M".
func formatOllamaName(relSlash string) string {
	parts := strings.Split(strings.Trim(relSlash, "/"), "/")
	if len(parts) < 2 {
		return relSlash
	}
	tag := parts[len(parts)-1]
	repoParts := parts[:len(parts)-1]
	if len(repoParts) >= 2 && repoParts[0] == "registry.ollama.ai" && repoParts[1] == "library" {
		repoParts = repoParts[2:]
	}
	return strings.Join(repoParts, "/") + ":" + tag
}
