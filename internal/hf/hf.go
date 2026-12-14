package hf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"spore/internal/gguf"
	"spore/internal/hw"
	"spore/internal/manifest"
	"spore/internal/ui"
)

// RepoFile represents a single file entry from the Hugging Face tree API.
type RepoFile struct {
	Path   string
	Size   int64
	SHA256 string // populated from LFS oid when present
}

type apiTreeEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *struct {
		OID  string `json:"oid"`
		Size int64  `json:"size"`
	} `json:"lfs,omitempty"`
}

// PullResult mirrors swarm.PullResult for seamless integration in `pull`, `run`, and `chat`.
type PullResult struct {
	RepoID           string
	Selection        gguf.Selection
	LocalPrimaryPath string
	LocalMMProjPath  string
	LocalFiles       map[string]string // repo relPath -> local disk path
	ExpectedSHA256   map[string]string // repo relPath -> HF LFS sha256 (if available)
	BytesDownloaded  int64
}

// ParseTarget checks whether raw refers to a Hugging Face repository via:
//   - hf://org/repo[:QUANT]
//   - https://huggingface.co/org/repo[:QUANT]
//   - plain org/repo[:QUANT] (when explicit is false)
func ParseTarget(raw string) (repoID string, explicit bool) {
	s := strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(strings.ToLower(s), "hf://"):
		rest := strings.Trim(s[len("hf://"):], "/")
		if idx := strings.LastIndex(rest, ":"); idx > 0 {
			rest = rest[:idx]
		}
		return rest, true
	case strings.HasPrefix(strings.ToLower(s), "https://huggingface.co/"):
		rest := strings.Trim(s[len("https://huggingface.co/"):], "/")
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 {
			repo := parts[1]
			if idx := strings.Index(repo, ":"); idx > 0 {
				repo = repo[:idx]
			}
			return parts[0] + "/" + repo, true
		}
		return rest, true
	default:
		base, _ := gguf.ParseTarget(s)
		parts := strings.Split(strings.Trim(base, "/"), "/")
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" &&
			!strings.ContainsAny(base, `\:*?`) &&
			!strings.HasPrefix(base, ".") {
			return parts[0] + "/" + parts[1], false
		}
		return "", false
	}
}

// FetchRepoFiles lists all files (recursively) in a Hugging Face model repo's main branch.
func FetchRepoFiles(ctx context.Context, repoID, token string) ([]RepoFile, error) {
	clean := strings.Trim(strings.TrimSpace(repoID), "/")
	if parts := strings.Split(clean, "/"); len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("invalid Hugging Face repo %q (expected org/repo)", repoID)
	}
	return fetchTreeRecursive(ctx, clean, "", token, 0)
}

func fetchTreeRecursive(ctx context.Context, repoID, subPath, token string, depth int) ([]RepoFile, error) {
	if depth > 4 {
		return nil, nil
	}
	client := &http.Client{Timeout: 30 * time.Second}
	u := "https://huggingface.co/api/models/" + repoID + "/tree/main"
	if subPath != "" {
		u += "/" + escapeURLPath(subPath)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("Hugging Face repo %q not found (HTTP 404)", repoID)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("Hugging Face repo %q requires authentication (HTTP %d; set HF_TOKEN or --hf-token)", repoID, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Hugging Face API HTTP %d for %s", resp.StatusCode, repoID)
	}

	var entries []apiTreeEntry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, fmt.Errorf("decode Hugging Face tree: %w", err)
	}

	var out []RepoFile
	for _, e := range entries {
		if e.Type == "directory" {
			sub, err := fetchTreeRecursive(ctx, repoID, e.Path, token, depth+1)
			if err == nil {
				out = append(out, sub...)
			}
			continue
		}
		if e.Type != "file" {
			continue
		}
		size := e.Size
		sha := ""
		if e.LFS != nil {
			if e.LFS.Size > 0 {
				size = e.LFS.Size
			}
			sha = strings.ToLower(strings.TrimSpace(e.LFS.OID))
		}
		out = append(out, RepoFile{
			Path:   e.Path,
			Size:   size,
			SHA256: sha,
		})
	}
	return out, nil
}

// BuildFileRecords converts HF repo entries into Spore manifest FileRecords and
// QuantSummaries so `spore info` renders an identical release card for HF repos.
func BuildFileRecords(files []RepoFile) ([]manifest.FileRecord, []manifest.QuantSummary, []string) {
	var recs []manifest.FileRecord
	for _, f := range files {
		pf, isGGUF := gguf.InspectFile(f.Path, f.Size)
		rec := manifest.FileRecord{
			Path:       f.Path,
			Size:       f.Size,
			SHA256:     f.SHA256,
			Quant:      "ASSET",
			ShardIndex: 1,
			ShardCount: 1,
			IsDoc:      manifest.IsReleaseDoc(f.Path),
		}
		if isGGUF {
			rec.Quant = pf.Quant
			rec.ShardIndex = pf.ShardIndex
			rec.ShardCount = pf.ShardCount
			rec.IsMMProj = pf.IsMMProj
		}
		recs = append(recs, rec)
	}
	quants, mmprojs := manifest.BuildQuantSummaries(recs)
	return recs, quants, mmprojs
}

// FetchReadme fetches README.md directly from a Hugging Face repo.
func FetchReadme(ctx context.Context, repoID string, files []RepoFile, token string) (string, error) {
	var readmePath string
	for _, f := range files {
		if strings.EqualFold(path.Base(f.Path), "readme.md") {
			readmePath = f.Path
			break
		}
	}
	if readmePath == "" {
		return "", fmt.Errorf("no README.md found in Hugging Face repo %s", repoID)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, FileURL(repoID, readmePath), nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d fetching README.md from %s", resp.StatusCode, repoID)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// PullSelected resolves the requested quant (including "auto") and optional mmproj
// from a Hugging Face repo, downloads files with HTTP Range resume support into
// saveDir/<org>__<repo>/, and verifies LFS SHA-256 digests when available.
func PullSelected(
	ctx context.Context,
	repoID string,
	files []RepoFile,
	quantFilter string,
	wantMMProj bool,
	saveDir string,
	token string,
	skipSHA bool,
) (*PullResult, error) {
	entries := make([]gguf.FileEntry, 0, len(files))
	byPath := make(map[string]RepoFile, len(files))
	for _, f := range files {
		entries = append(entries, gguf.FileEntry{Path: f.Path, Size: f.Size})
		byPath[f.Path] = f
	}

	if strings.EqualFold(strings.TrimSpace(quantFilter), "auto") {
		prof := hw.Detect()
		_, quants, _ := BuildFileRecords(files)
		if best, ok := hw.RecommendQuant(quants, prof.EffectiveBudgetGB); ok {
			quantFilter = best.Quant
			fmt.Fprintf(os.Stderr, "[spore] :auto selected %s (~%.1f GB VRAM) for %s\n",
				best.Quant, best.ApproxVRAMGB, prof.Summary)
		} else {
			quantFilter = ""
		}
	}

	sel, err := gguf.SelectFiles(entries, quantFilter, wantMMProj)
	if err != nil {
		return nil, err
	}

	repoFolder := strings.ReplaceAll(strings.Trim(repoID, "/"), "/", "__")
	destRoot := filepath.Join(saveDir, repoFolder)
	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		return nil, err
	}

	fmt.Fprintf(os.Stderr, "[spore] Hugging Face fallback: selected %s (%d file(s), %.2f GB)\n",
		sel.Quant, len(sel.Files), float64(sel.TotalBytes)/(1024*1024*1024))

	localFiles := make(map[string]string, len(sel.Files))
	expectedSHA := make(map[string]string, len(sel.Files))
	var downloadedTotal int64

	for _, rel := range sel.Files {
		if strings.Contains(rel, "..") || strings.HasPrefix(rel, "/") {
			return nil, fmt.Errorf("unsafe path in repo: %q", rel)
		}
		rf := byPath[rel]
		dst := filepath.Join(destRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}

		// Already complete on disk?
		needDownload := true
		if st, err := os.Stat(dst); err == nil && (rf.Size == 0 || st.Size() == rf.Size) {
			fmt.Fprintf(os.Stderr, "[spore] cached locally: %s\n", rel)
			needDownload = false
		}

		if needDownload {
			n, err := downloadResumable(ctx, FileURL(repoID, rel), dst, rf.Size, token)
			if err != nil {
				return nil, fmt.Errorf("download %s: %w", rel, err)
			}
			downloadedTotal += n
		}

		if !skipSHA && rf.SHA256 != "" {
			sp := ui.StartSpinner("verifying SHA-256 for " + path.Base(rel) + "...")
			got, err := gguf.SHA256File(dst)
			if err != nil {
				sp.StopFail()
				return nil, err
			}
			if got != rf.SHA256 {
				sp.StopFail()
				return nil, fmt.Errorf("SHA-256 MISMATCH on %s: got %s, want %s", rel, got, rf.SHA256)
			}
			sp.StopSuccess("SHA-256 verified: " + path.Base(rel))
		}
		if strings.HasSuffix(strings.ToLower(rel), ".gguf") {
			if rep, serr := gguf.InspectSafety(dst); serr == nil {
				if rep.Clean() {
					fmt.Fprintf(os.Stderr, "  %s*%s  GGUF safety scan: %s\n", ui.Mint, ui.Reset, rep.Summary())
				} else {
					fmt.Fprintf(os.Stderr, "  %s!  WARNING: GGUF safety scan %s (%s)%s\n", ui.Coral, rep.Summary(), path.Base(rel), ui.Reset)
				}
			}
		}

		localFiles[rel] = dst
		if rf.SHA256 != "" {
			expectedSHA[rel] = rf.SHA256
		}
	}

	res := &PullResult{
		RepoID:           repoID,
		Selection:        sel,
		LocalPrimaryPath: localFiles[sel.PrimaryPath],
		LocalFiles:       localFiles,
		ExpectedSHA256:   expectedSHA,
		BytesDownloaded:  downloadedTotal,
	}
	if sel.MMProjPath != "" {
		res.LocalMMProjPath = localFiles[sel.MMProjPath]
	}
	return res, nil
}

func downloadResumable(ctx context.Context, rawURL, dst string, expectedSize int64, token string) (int64, error) {
	partPath := dst + ".part"
	var existing int64
	if st, err := os.Stat(partPath); err == nil && st.Size() > 0 {
		if expectedSize == 0 || st.Size() < expectedSize {
			existing = st.Size()
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if existing > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", existing))
	}

	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	var f *os.File
	var offset int64
	switch resp.StatusCode {
	case http.StatusPartialContent:
		f, err = os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
		offset = existing
	case http.StatusOK:
		f, err = os.Create(partPath)
		offset = 0
		if expectedSize <= 0 && resp.ContentLength > 0 {
			expectedSize = resp.ContentLength
		}
	default:
		return 0, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	if err != nil {
		return 0, err
	}

	buf := make([]byte, 256*1024)
	written := int64(0)
	lastLog := time.Now()
	prevWritten := int64(0)
	fileName := path.Base(dst)
	tick := 0

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return written, werr
			}
			written += int64(n)
			now := time.Now()
			if dt := now.Sub(lastLog).Seconds(); dt >= 0.2 {
				done := offset + written
				mbps := float64(written-prevWritten) / dt / (1024 * 1024)
				pct := 0.0
				if expectedSize > 0 {
					pct = 100.0 * float64(done) / float64(expectedSize)
				}
				fmt.Fprintf(os.Stderr, "\r\033[2K  %s %s %s%5.1f%%%s (%.2f / %.2f GB) · %s↓ %.2f MB/s%s · %s",
					ui.Frame(tick), ui.ProgressBar(pct, 20), ui.Bold+ui.Mint, pct, ui.Reset,
					float64(done)/(1024*1024*1024), float64(expectedSize)/(1024*1024*1024),
					ui.Glow, mbps, ui.Reset, fileName)
				tick++
				lastLog = now
				prevWritten = written
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			f.Close()
			fmt.Fprintln(os.Stderr)
			return written, rerr
		}
	}

	if err := f.Close(); err != nil {
		return written, err
	}
	fmt.Fprintf(os.Stderr, "\r\033[2K  %s%s*%s  %s %s100.0%%%s  %sdownloaded %s%s\n",
		ui.Bold, ui.Mint, ui.Reset, ui.ProgressBar(100, 20), ui.Bold+ui.Mint, ui.Reset, ui.Cream, fileName, ui.Reset)
	if err := os.Rename(partPath, dst); err != nil {
		return written, err
	}
	return written, nil
}

// FileURL constructs the canonical Hugging Face resolve/main URL for a file.
func FileURL(repoID, relPath string) string {
	return "https://huggingface.co/" + strings.Trim(repoID, "/") + "/resolve/main/" + escapeURLPath(relPath)
}

func escapeURLPath(rel string) string {
	segs := strings.Split(strings.TrimLeft(rel, "/"), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}
