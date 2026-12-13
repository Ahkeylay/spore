package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"spore/internal/gguf"
	"spore/internal/manifest"
	"spore/internal/ui"
)

type hfTreeEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// hfWebSeedURL returns the canonical Hugging Face BEP-19 WebSeed base URL for a
// repo (multi-file torrents append <name>/<relpath>, so for single-repo mirrors
// we point directly at /resolve/main/ for matching directory layouts).
func hfWebSeedBaseURL(repoID string) string {
	clean := strings.Trim(strings.TrimSpace(repoID), "/")
	return "https://huggingface.co/" + clean + "/resolve/main/"
}

// stageHuggingFaceRepo fetches release docs (README.md, config.json, *.pdf) and
// matching GGUF files from a Hugging Face repo into stageDir/<repoName> so
// `spore mint --from-hf org/repo` can build a signed hybrid BEP-52 torrent
// with pre-wired Hugging Face WebSeeds in one command.
func stageHuggingFaceRepo(repoID, quantFilter, token, stageRoot string) (string, string, error) {
	cleanID := strings.Trim(strings.TrimSpace(repoID), "/")
	parts := strings.Split(cleanID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("--from-hf must be <org>/<repo> (got %q)", repoID)
	}
	repoName := parts[1]
	targetDir := filepath.Join(stageRoot, repoName)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", "", err
	}

	client := &http.Client{Timeout: 0} // large GGUF files may stream for minutes
	tree, err := fetchHFTree(cleanID, "", token)
	if err != nil {
		return "", "", err
	}

	qUpper := strings.ToUpper(strings.TrimSpace(quantFilter))
	var wanted []hfTreeEntry
	for _, ent := range tree {
		if ent.Type != "file" {
			continue
		}
		if manifest.IsReleaseDoc(ent.Path) {
			wanted = append(wanted, ent)
			continue
		}
		pf, ok := gguf.InspectFile(ent.Path, ent.Size)
		if !ok {
			continue
		}
		if qUpper == "" || pf.IsMMProj || pf.Quant == qUpper || strings.Contains(strings.ToUpper(ent.Path), qUpper) {
			wanted = append(wanted, ent)
		}
	}
	if len(wanted) == 0 {
		return "", "", fmt.Errorf("no matching GGUF or release doc files found in Hugging Face repo %s", cleanID)
	}

	fmt.Fprintf(os.Stderr, "[spore] staging %d file(s) from https://huggingface.co/%s ...\n", len(wanted), cleanID)
	for _, ent := range wanted {
		if strings.Contains(ent.Path, "..") || strings.HasPrefix(ent.Path, "/") {
			continue
		}
		dst := filepath.Join(targetDir, filepath.FromSlash(ent.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", "", err
		}
		// Skip download if file already exists locally with exact size.
		if st, err := os.Stat(dst); err == nil && st.Size() == ent.Size && ent.Size > 0 {
			fmt.Fprintf(os.Stderr, "[spore]   cached: %s (%s)\n", ent.Path, formatHumanBytes(ent.Size))
			continue
		}
		fileURL := hfFileURL(cleanID, ent.Path)
		if err := downloadHFFile(client, fileURL, dst, ent.Path, ent.Size, token); err != nil {
			return "", "", fmt.Errorf("download %s: %w", ent.Path, err)
		}
	}

	return targetDir, hfWebSeedBaseURL(cleanID), nil
}

func hfFileURL(repoID, relPath string) string {
	segs := strings.Split(relPath, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return "https://huggingface.co/" + repoID + "/resolve/main/" + strings.Join(segs, "/")
}

func fetchHFTree(repoID, subPath, token string) ([]hfTreeEntry, error) {
	apiClient := &http.Client{Timeout: 30 * time.Second}
	u := "https://huggingface.co/api/models/" + repoID + "/tree/main"
	if subPath != "" {
		segs := strings.Split(subPath, "/")
		for i, s := range segs {
			segs[i] = url.PathEscape(s)
		}
		u += "/" + strings.Join(segs, "/")
	}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := apiClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Hugging Face API HTTP %d for %s", resp.StatusCode, u)
	}
	var entries []hfTreeEntry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, err
	}
	var all []hfTreeEntry
	for _, e := range entries {
		if e.Type == "directory" {
			sub, err := fetchHFTree(repoID, e.Path, token)
			if err == nil {
				all = append(all, sub...)
			}
			continue
		}
		all = append(all, e)
	}
	return all, nil
}

func downloadHFFile(client *http.Client, fileURL, dst, label string, totalSize int64, token string) error {
	req, err := http.NewRequest("GET", fileURL, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if totalSize <= 0 && resp.ContentLength > 0 {
		totalSize = resp.ContentLength
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}

	buf := make([]byte, 256*1024)
	var written int64
	tick := 0
	lastPrint := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				os.Remove(tmp)
				fmt.Fprintln(os.Stderr)
				return werr
			}
			written += int64(n)
			if time.Since(lastPrint) >= 180*time.Millisecond {
				if totalSize > 0 {
					pct := 100.0 * float64(written) / float64(totalSize)
					fmt.Fprintf(os.Stderr, "\r  %s %s%5.1f%%%s %s (%s / %s)   ",
						ui.Frame(tick), ui.Bold+ui.Mint, pct, ui.Reset, label, formatHumanBytes(written), formatHumanBytes(totalSize))
				} else {
					fmt.Fprintf(os.Stderr, "\r  %s %s%s (%s)%s   ",
						ui.Frame(tick), ui.Cream, label, formatHumanBytes(written), ui.Reset)
				}
				tick++
				lastPrint = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			os.Remove(tmp)
			fmt.Fprintln(os.Stderr)
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	fmt.Fprintf(os.Stderr, "\r  %s%s*%s  %s%s (%s)%s                                          \n",
		ui.Bold, ui.Mint, ui.Reset, ui.Cream, label, formatHumanBytes(written), ui.Reset)
	return os.Rename(tmp, dst)
}
