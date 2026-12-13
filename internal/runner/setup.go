package runner

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"spore/internal/hw"
	"spore/internal/ui"
)

const llamaCppLatestReleaseAPI = "https://api.github.com/repos/ggml-org/llama.cpp/releases/latest"

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Assets  []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// ManagedInstallDir returns ~/.spore/bin/llama.cpp where `spore setup` unpacks llama.cpp.
func ManagedInstallDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".spore", "bin", "llama.cpp"), nil
}

// InstallLlamaCpp downloads the latest official prebuilt llama.cpp archive(s)
// for the current OS/arch/GPU from GitHub Releases and extracts them into
// ~/.spore/bin/llama.cpp. Returns the resolved path to llama-server.
func InstallLlamaCpp(ctx context.Context) (string, string, error) {
	return InstallLlamaCppWithBackend(ctx, "auto")
}

// InstallLlamaCppWithBackend installs official llama.cpp for the requested
// backend ("auto", "cuda", "vulkan", "cpu"). On Windows with an NVIDIA GPU,
// "auto" and "cuda" automatically bundle the matching cudart DLL archive so
// llama-server runs natively on CUDA without needing a separate CUDA Toolkit.
func InstallLlamaCppWithBackend(ctx context.Context, preferredBackend string) (string, string, error) {
	installDir, err := ManagedInstallDir()
	if err != nil {
		return "", "", err
	}

	prof := hw.Detect()
	sp := ui.StartSpinner("checking latest official ggml-org/llama.cpp release...")
	rel, err := fetchLatestRelease(ctx)
	if err != nil {
		sp.StopFail()
		return "", "", err
	}

	selected, backendLabel, ok := pickReleaseAssets(rel.Assets, runtime.GOOS, runtime.GOARCH, prof.PrimaryVendor(), preferredBackend)
	if !ok || len(selected) == 0 {
		sp.StopFail()
		return "", "", fmt.Errorf("no matching prebuilt llama.cpp asset found for %s/%s (%s) in release %s",
			runtime.GOOS, runtime.GOARCH, preferredBackend, rel.TagName)
	}
	var totalBytes int64
	var names []string
	for _, a := range selected {
		totalBytes += a.Size
		names = append(names, a.Name)
	}
	sp.StopSuccess(fmt.Sprintf("found official llama.cpp %s [%s] (%s, %.1f MB)",
		rel.TagName, backendLabel, strings.Join(names, " + "), float64(totalBytes)/(1024*1024)))

	tmpDir, err := os.MkdirTemp("", "spore-llamacpp-*")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmpDir)

	var downloaded []string
	for _, asset := range selected {
		archivePath := filepath.Join(tmpDir, asset.Name)
		if err := downloadAsset(ctx, asset.BrowserDownloadURL, archivePath, asset.Name, asset.Size); err != nil {
			return "", "", fmt.Errorf("download %s: %w", asset.Name, err)
		}
		downloaded = append(downloaded, archivePath)
	}

	extractSpin := ui.StartSpinner("unpacking " + backendLabel + " build into ~/.spore/bin/llama.cpp...")
	if err := os.RemoveAll(installDir); err != nil {
		extractSpin.StopFail()
		return "", "", err
	}
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		extractSpin.StopFail()
		return "", "", err
	}

	for _, archivePath := range downloaded {
		lower := strings.ToLower(filepath.Base(archivePath))
		switch {
		case strings.HasSuffix(lower, ".zip"):
			if err := extractZip(archivePath, installDir); err != nil {
				extractSpin.StopFail()
				return "", "", err
			}
		case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
			if err := extractTarGz(archivePath, installDir); err != nil {
				extractSpin.StopFail()
				return "", "", err
			}
		default:
			extractSpin.StopFail()
			return "", "", fmt.Errorf("unsupported archive format: %s", filepath.Base(archivePath))
		}
	}
	extractSpin.StopSuccess("unpacked llama.cpp " + rel.TagName + " (" + backendLabel + ")")

	// Locate llama-server inside installDir
	serverName := "llama-server"
	if runtime.GOOS == "windows" {
		serverName = "llama-server.exe"
	}
	var found string
	_ = filepath.WalkDir(installDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(d.Name(), serverName) {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	if found == "" {
		return "", rel.TagName, fmt.Errorf("extracted %s but could not locate %s inside %s", strings.Join(names, ", "), serverName, installDir)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(found, 0o755)
	}
	return found, rel.TagName, nil
}

func fetchLatestRelease(ctx context.Context) (*ghRelease, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, llamaCppLatestReleaseAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "spore-cli")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub API HTTP %d fetching llama.cpp release", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

// pickReleaseAssets chooses the optimal official llama.cpp release archive(s)
// for (goos, goarch, gpuVendor, preferredBackend). On Windows with an NVIDIA
// GPU, it prefers native CUDA + its companion cudart DLL archive (so CUDA runs
// out-of-the-box with zero CPU bottleneck), falling back cleanly to Vulkan.
func pickReleaseAssets(assets []ghAsset, goos, goarch, gpuVendor, preferredBackend string) ([]ghAsset, string, bool) {
	pref := strings.ToLower(strings.TrimSpace(preferredBackend))
	if pref == "" {
		pref = "auto"
	}
	isNVIDIA := strings.EqualFold(gpuVendor, "NVIDIA")

	if goos == "windows" && goarch == "amd64" {
		if pref == "cuda" || (pref == "auto" && isNVIDIA) {
			if pair, label, ok := pickWindowsCudaPair(assets); ok {
				return pair, label, true
			}
		}
		if pref == "cpu" {
			if a, ok := matchFirstAsset(assets, []string{"bin-win-cpu-x64.zip", "win-cpu-x64.zip"}); ok {
				return []ghAsset{a}, "CPU", true
			}
		}
	}

	if a, ok := pickReleaseAsset(assets, goos, goarch); ok {
		label := inferBackendLabel(a.Name, goos)
		return []ghAsset{a}, label, true
	}
	return nil, "", false
}

// pickWindowsCudaPair selects a Windows CUDA llama.cpp archive together with
// its matching cudart DLL bundle (e.g. cuda-12.4 + cudart-cuda-12.4).
func pickWindowsCudaPair(assets []ghAsset) ([]ghAsset, string, bool) {
	// Prefer CUDA 12.4 first (broadest driver compatibility), then any CUDA 12.x, then CUDA 13.x.
	cudaVersions := []string{"cuda-12.4", "cuda-12.8", "cuda-12", "cuda-13"}
	for _, ver := range cudaVersions {
		var binAsset, rtAsset ghAsset
		var hasBin, hasRT bool
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if !strings.HasSuffix(lower, ".zip") || !strings.Contains(lower, "win") || !strings.Contains(lower, "x64") {
				continue
			}
			if !strings.Contains(lower, ver) {
				continue
			}
			if strings.Contains(lower, "cudart") {
				if !hasRT {
					rtAsset, hasRT = a, true
				}
			} else if strings.Contains(lower, "bin-win-cuda") {
				if !hasBin {
					binAsset, hasBin = a, true
				}
			}
		}
		if hasBin && hasRT {
			return []ghAsset{binAsset, rtAsset}, "NVIDIA " + strings.ToUpper(ver), true
		}
		// Some newer releases bundle DLLs inside the main CUDA zip without a separate cudart zip.
		if hasBin && ver == "cuda-13" {
			return []ghAsset{binAsset}, "NVIDIA " + strings.ToUpper(ver), true
		}
	}
	return nil, "", false
}

func matchFirstAsset(assets []ghAsset, patterns []string) (ghAsset, bool) {
	for _, want := range patterns {
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if strings.Contains(lower, "cudart") {
				continue
			}
			if strings.Contains(lower, want) {
				return a, true
			}
		}
	}
	return ghAsset{}, false
}

func inferBackendLabel(name, goos string) string {
	l := strings.ToLower(name)
	switch {
	case strings.Contains(l, "cuda"):
		return "CUDA"
	case strings.Contains(l, "vulkan"):
		return "Vulkan GPU"
	case goos == "darwin":
		return "Metal"
	case strings.Contains(l, "cpu"):
		return "CPU"
	default:
		return "Standard"
	}
}

// DetectComputeDevice inspects llama-server startup logs to identify whether
// the model actually loaded on GPU (CUDA / Vulkan / Metal / ROCm) or fell back
// to CPU only.
func DetectComputeDevice(serverLog string) (device string, isGPU bool) {
	lines := strings.Split(serverLog, "\n")
	var offloadedLine string
	var backend string
	var gpuName string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		lower := strings.ToLower(line)
		if strings.Contains(lower, "offloaded ") && strings.Contains(lower, "layers to gpu") {
			offloadedLine = line
		}
		switch {
		case strings.Contains(lower, "cuda0:") || strings.Contains(lower, "ggml_cuda_init"):
			if backend == "" {
				backend = "CUDA"
			}
		case strings.Contains(lower, "vulkan0:") || strings.Contains(lower, "ggml_vulkan"):
			if backend == "" {
				backend = "Vulkan"
			}
		case strings.Contains(lower, "metal:") || strings.Contains(lower, "ggml_metal_init"):
			if backend == "" {
				backend = "Metal"
			}
		case strings.Contains(lower, "rocm0:") || strings.Contains(lower, "hip0:"):
			if backend == "" {
				backend = "ROCm"
			}
		}
		if gpuName == "" {
			if name := extractGPUName(line); name != "" {
				gpuName = name
			}
		}
	}
	// Check if 0 layers were offloaded even if a GPU device was enumerated.
	if strings.Contains(strings.ToLower(offloadedLine), "offloaded 0/") {
		return "CPU only (0 GPU layers offloaded)", false
	}
	if backend != "" {
		if gpuName != "" {
			return fmt.Sprintf("%s (%s)", backend, gpuName), true
		}
		return backend + " GPU", true
	}
	if offloadedLine != "" {
		if gpuName != "" {
			return fmt.Sprintf("GPU (%s)", gpuName), true
		}
		return "GPU", true
	}
	return "CPU", false
}

func extractGPUName(line string) string {
	upper := strings.ToUpper(line)
	for _, marker := range []string{"NVIDIA", "AMD RADEON", "RADEON", "APPLE M", "INTEL(R) ARC"} {
		if idx := strings.Index(upper, marker); idx >= 0 {
			rest := line[idx:]
			if cut := strings.IndexAny(rest, ",(|"); cut > 0 {
				rest = rest[:cut]
			}
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

// pickReleaseAsset chooses the most reliable self-contained official llama.cpp
// prebuilt binary archive for (goos, goarch).
func pickReleaseAsset(assets []ghAsset, goos, goarch string) (ghAsset, bool) {
	var prefs []string
	switch goos {
	case "windows":
		if goarch == "arm64" {
			prefs = []string{"bin-win-cpu-arm64.zip", "win-arm64.zip"}
		} else {
			// Vulkan works out of the box across NVIDIA, AMD, and Intel GPUs on Windows
			// without requiring a separate CUDA toolkit archive.
			prefs = []string{"bin-win-vulkan-x64.zip", "bin-win-cpu-x64.zip", "win-vulkan-x64.zip", "win-x64.zip"}
		}
	case "darwin":
		if goarch == "arm64" {
			prefs = []string{"bin-macos-arm64.tar.gz", "bin-macos-arm64.zip", "macos-arm64.tar.gz", "macos-arm64.zip"}
		} else {
			prefs = []string{"bin-macos-x64.tar.gz", "bin-macos-x64.zip", "macos-x64.tar.gz", "macos-x64.zip"}
		}
	case "linux":
		if goarch == "arm64" {
			prefs = []string{"bin-ubuntu-arm64.tar.gz", "bin-ubuntu-arm64.zip", "linux-arm64.tar.gz"}
		} else {
			prefs = []string{"bin-ubuntu-vulkan-x64.tar.gz", "bin-ubuntu-vulkan-x64.zip", "bin-ubuntu-x64.tar.gz", "bin-ubuntu-x64.zip"}
		}
	}

	return matchFirstAsset(assets, prefs)
}

func downloadAsset(ctx context.Context, url, dst, label string, totalSize int64) error {
	client := &http.Client{Timeout: 0}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "spore-cli")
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
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()

	buf := make([]byte, 128*1024)
	var written int64
	tick := 0
	lastPrint := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				fmt.Fprintln(os.Stderr)
				return werr
			}
			written += int64(n)
			if time.Since(lastPrint) >= 150*time.Millisecond {
				mb := float64(written) / (1024 * 1024)
				if totalSize > 0 {
					pct := 100.0 * float64(written) / float64(totalSize)
					totMB := float64(totalSize) / (1024 * 1024)
					fmt.Fprintf(os.Stderr, "\r\033[2K  %s %s %s%5.1f%%%s (%.1f / %.1f MB) · %s",
						ui.Frame(tick), ui.ProgressBar(pct, 20), ui.Bold+ui.Mint, pct, ui.Reset, mb, totMB, label)
				} else {
					fmt.Fprintf(os.Stderr, "\r\033[2K  %s %sdownloading %s%s · %.1f MB",
						ui.Frame(tick), ui.Cream, label, ui.Reset, mb)
				}
				tick++
				lastPrint = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			fmt.Fprintln(os.Stderr)
			return rerr
		}
	}
	fmt.Fprintf(os.Stderr, "\r\033[2K  %s%s*%s  %s %s100.0%%%s  %sdownloaded %s (%.1f MB)%s\n",
		ui.Bold, ui.Mint, ui.Reset, ui.ProgressBar(100, 20), ui.Bold+ui.Mint, ui.Reset, ui.Cream, label, float64(written)/(1024*1024), ui.Reset)
	return nil
}

func safeExtractPath(destDir, name string) (string, error) {
	cleanDest := filepath.Clean(destDir) + string(filepath.Separator)
	target := filepath.Clean(filepath.Join(destDir, filepath.FromSlash(name)))
	if !strings.HasPrefix(target, cleanDest) && target != filepath.Clean(destDir) {
		return "", fmt.Errorf("unsafe archive path %q", name)
	}
	return target, nil
}

func extractZip(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		dst, err := safeExtractPath(destDir, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		rc.Close()
		out.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

func extractTarGz(tgzPath, destDir string) error {
	f, err := os.Open(tgzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		dst, err := safeExtractPath(destDir, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode)
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			out.Close()
			if copyErr != nil {
				return copyErr
			}
		}
	}
	return nil
}
