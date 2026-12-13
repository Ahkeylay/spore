package runner

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestResolveBinary_ExplicitFile(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "my-runner")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveBinary(fake)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != fake {
		t.Fatalf("want %q, got %q", fake, got)
	}
}

func TestResolveBinary_ExplicitMissingFails(t *testing.T) {
	// Even when a valid llama-server exists on PATH, an explicit missing --bin
	// must error rather than silently launching a different binary.
	pathDir := t.TempDir()
	name := "llama-server"
	if runtime.GOOS == "windows" {
		name = "llama-server.exe"
	}
	if err := os.WriteFile(filepath.Join(pathDir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", pathDir)

	missing := filepath.Join(t.TempDir(), "definitely-not-here")
	_, err := ResolveBinary(missing)
	if err == nil {
		t.Fatal("expected error for missing explicit --bin")
	}
	if !strings.Contains(err.Error(), "--bin") {
		t.Errorf("error should mention --bin: %v", err)
	}
}

func TestResolveBinary_EnvVar(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "env-runner")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvBin, fake)
	got, err := ResolveBinary("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != fake {
		t.Fatalf("want %q, got %q", fake, got)
	}
}

func TestResolveBinary_EnvVarTakesPrecedenceOverPATH(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "env-runner")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvBin, fake)
	t.Setenv("PATH", dir)
	// Even if a llama-server exists in that dir, env var wins.
	if err := os.WriteFile(filepath.Join(dir, "llama-server"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveBinary("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != fake {
		t.Fatalf("env var should win over PATH: got %q", got)
	}
}

func TestResolveBinary_PathLookup(t *testing.T) {
	dir := t.TempDir()
	name := "llama-server"
	if runtime.GOOS == "windows" {
		name = "llama-server.exe"
	}
	fake := filepath.Join(dir, name)
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Neutralize home-dir install globs that could shadow the PATH result.
	emptyHome := t.TempDir()
	t.Setenv("HOME", emptyHome)
	t.Setenv("USERPROFILE", emptyHome)
	t.Setenv("PATH", dir)
	t.Setenv(EnvBin, "")
	got, err := ResolveBinary("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if filepath.Base(got) != name {
		t.Fatalf("want %q from PATH, got %q", name, got)
	}
}

func TestResolveBinary_IgnoresNonExecutableSiblings(t *testing.T) {
	// Managed ~/.spore/bin/llama.cpp directories ship sibling .dll, .pdb, .lib
	// (and .so/.dylib on Unix) next to the real binary. The glob must never
	// select them, even when newer than the executable.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "")
	t.Setenv(EnvBin, "")

	backends := filepath.Join(home, ".spore", "bin", "llama.cpp", "build")
	if err := os.MkdirAll(backends, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "llama-server"
	if runtime.GOOS == "windows" {
		binName = "llama-server.exe"
	}
	exe := filepath.Join(backends, binName)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Sibling non-executables, all NEWER than the real binary.
	for _, sib := range []string{"llama-server-impl.dll", "llama-server.pdb", "llama-server.lib", "llama-server.so", "llama-server.dylib"} {
		p := filepath.Join(backends, sib)
		if err := os.WriteFile(p, []byte("not-a-program"), 0o755); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(24 * time.Hour)
		if err := os.Chtimes(p, future, future); err != nil {
			t.Fatal(err)
		}
	}

	got, err := ResolveBinary("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if filepath.Clean(got) != filepath.Clean(exe) {
		t.Fatalf("selected %q, want %q (dll/pdb/lib/so/dylib must be ignored)", got, exe)
	}
}

func TestResolveBinary_UnixSkipsNonExecutableBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningful on Windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	t.Setenv(EnvBin, "")

	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// A non-executable llama-server (e.g. downloaded but chmod 644) must not
	// be selected; a .so sibling must never be selected either.
	os.WriteFile(filepath.Join(bin, "llama-server"), []byte("data"), 0o644)
	os.WriteFile(filepath.Join(bin, "libllama.so"), []byte("data"), 0o755)

	_, err := ResolveBinary("")
	if err == nil {
		t.Fatal("expected not-found error: non-executable and .so files must be skipped")
	}
}

func TestResolveBinary_NewestInstallWins(t *testing.T) {
	// Point HOME at a temp dir containing two standard user bin installs so
	// the newest-wins selection path is exercised deterministically.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(EnvBin, "")

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	older := filepath.Join(home, ".local", "bin", "llama-server"+ext)
	newer := filepath.Join(home, "bin", "llama-server"+ext)
	for _, p := range []string{older, newer} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if err := os.Chtimes(older, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newer, now.Add(-1*time.Hour), now.Add(-1*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Ensure PATH lookups can't interfere.
	t.Setenv("PATH", "")

	got, err := ResolveBinary("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Clean(newer)
	if filepath.Clean(got) != want {
		t.Fatalf("want newest install %q, got %q", want, got)
	}
}

func TestResolveBinary_NotFoundError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(EnvBin, "")
	t.Setenv("PATH", home) // empty dir, nothing on PATH

	_, err := ResolveBinary("")
	if err == nil {
		t.Fatal("expected not-found error")
	}
	msg := err.Error()
	for _, want := range []string{"not found", "--bin", EnvBin, "Searched"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error message missing %q:\n%s", want, msg)
		}
	}
}

func TestRun_UsesResolvedBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-runner")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveBinary(bin)
	if err != nil {
		t.Fatal(err)
	}
	if got != bin {
		t.Fatalf("resolve mismatch: %q", got)
	}
}

func TestPickReleaseAsset(t *testing.T) {
	assets := []ghAsset{
		{Name: "cudart-llama-bin-win-cuda-12.4-x64.zip"},
		{Name: "llama-b5000-bin-win-vulkan-x64.zip"},
		{Name: "llama-b5000-bin-macos-arm64.tar.gz"},
		{Name: "llama-b5000-bin-macos-x64.tar.gz"},
		{Name: "llama-b5000-bin-ubuntu-vulkan-x64.tar.gz"},
	}
	win, ok := pickReleaseAsset(assets, "windows", "amd64")
	if !ok || win.Name != "llama-b5000-bin-win-vulkan-x64.zip" {
		t.Fatalf("windows/amd64 got %+v ok=%v", win, ok)
	}
	macIntel, ok := pickReleaseAsset(assets, "darwin", "amd64")
	if !ok || macIntel.Name != "llama-b5000-bin-macos-x64.tar.gz" {
		t.Fatalf("darwin/amd64 got %+v ok=%v", macIntel, ok)
	}
	macArm, ok := pickReleaseAsset(assets, "darwin", "arm64")
	if !ok || macArm.Name != "llama-b5000-bin-macos-arm64.tar.gz" {
		t.Fatalf("darwin/arm64 got %+v ok=%v", macArm, ok)
	}
	lin, ok := pickReleaseAsset(assets, "linux", "amd64")
	if !ok || lin.Name != "llama-b5000-bin-ubuntu-vulkan-x64.tar.gz" {
		t.Fatalf("linux/amd64 got %+v ok=%v", lin, ok)
	}
}

func TestResolveBinary_ManagedSporeBeatsLMStudio(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "")
	t.Setenv(EnvBin, "")

	name := "llama-server"
	if runtime.GOOS == "windows" {
		name = "llama-server.exe"
	}
	managed := filepath.Join(home, ".spore", "bin", "llama.cpp", name)
	lmstudio := filepath.Join(home, ".lmstudio", "extensions", "backends", "cuda-new", name)
	for _, p := range []string{managed, lmstudio} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Make LM Studio NEWER than managed install; managed install must still win!
	future := time.Now().Add(24 * time.Hour)
	if err := os.Chtimes(lmstudio, future, future); err != nil {
		t.Fatal(err)
	}

	got, err := ResolveBinary("")
	if err != nil {
		t.Fatalf("ResolveBinary: %v", err)
	}
	if filepath.Clean(got) != filepath.Clean(managed) {
		t.Fatalf("managed ~/.spore/bin should beat newer LM Studio backend: got %q, want %q", got, managed)
	}
}

func TestPrependLibEnv(t *testing.T) {
	var varName string
	switch runtime.GOOS {
	case "windows":
		varName = "PATH"
	case "darwin":
		varName = "DYLD_LIBRARY_PATH"
	default:
		varName = "LD_LIBRARY_PATH"
	}
	env := prependLibEnv([]string{"FOO=bar", varName + "=/existing"}, []string{"/vendor/cuda"})
	found := false
	for _, kv := range env {
		if strings.HasPrefix(kv, varName+"=") {
			found = true
			if !strings.Contains(kv, "/vendor/cuda") || !strings.Contains(kv, "/existing") {
				t.Fatalf("unexpected env entry: %q", kv)
			}
		}
	}
	if !found {
		t.Fatalf("expected %s in env: %v", varName, env)
	}
}

func TestCommonInstallGlobs_ExcludesThirdPartyPrivateApps(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "")
	t.Setenv(EnvBin, "")

	name := "llama-server"
	if runtime.GOOS == "windows" {
		name = "llama-server.exe"
	}
	for _, rel := range []string{
		filepath.Join(".docker", "bin", "inference", name),
		filepath.Join(".lmstudio", "extensions", "backends", "cuda-12", name),
	} {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, cand := range FindAllCandidates() {
		low := strings.ToLower(filepath.ToSlash(cand))
		if strings.Contains(low, "/.docker/bin/inference/") || strings.Contains(low, "/.lmstudio/extensions/backends/") {
			t.Fatalf("third-party private app binary must not be auto-selected: %q", cand)
		}
	}
}

func TestPickReleaseAssets_WindowsNVIDIAPrefersCudaPair(t *testing.T) {
	assets := []ghAsset{
		{Name: "cudart-llama-bin-win-cuda-12.4-x64.zip"},
		{Name: "llama-b5500-bin-win-cuda-12.4-x64.zip"},
		{Name: "llama-b5500-bin-win-vulkan-x64.zip"},
		{Name: "llama-b5500-bin-win-cpu-x64.zip"},
	}
	got, label, ok := pickReleaseAssets(assets, "windows", "amd64", "NVIDIA", "auto")
	if !ok || len(got) != 2 {
		t.Fatalf("expected CUDA + cudart pair for Windows NVIDIA, got %+v (%s, ok=%v)", got, label, ok)
	}
	if !strings.Contains(got[0].Name, "bin-win-cuda-12.4") || !strings.Contains(got[1].Name, "cudart") {
		t.Fatalf("unexpected CUDA pair: %+v", got)
	}

	// Non-NVIDIA (AMD) on Windows should pick Vulkan.
	gotAMD, _, ok := pickReleaseAssets(assets, "windows", "amd64", "AMD", "auto")
	if !ok || len(gotAMD) != 1 || !strings.Contains(gotAMD[0].Name, "vulkan") {
		t.Fatalf("expected Vulkan for AMD, got %+v", gotAMD)
	}

	// Explicit vulkan override on NVIDIA should pick Vulkan.
	gotVulk, _, ok := pickReleaseAssets(assets, "windows", "amd64", "NVIDIA", "vulkan")
	if !ok || len(gotVulk) != 1 || !strings.Contains(gotVulk[0].Name, "vulkan") {
		t.Fatalf("expected Vulkan override, got %+v", gotVulk)
	}
}

func TestDetectComputeDevice(t *testing.T) {
	dev, ok := DetectComputeDevice("ggml_cuda_init: found 1 CUDA devices:\n  Device 0: NVIDIA GeForce RTX 4070, compute capability 8.9\nllm_load_tensors: offloaded 29/29 layers to GPU\n")
	if !ok || !strings.Contains(dev, "CUDA") || !strings.Contains(dev, "RTX 4070") {
		t.Fatalf("expected CUDA RTX 4070, got %q ok=%v", dev, ok)
	}
	devCPU, okCPU := DetectComputeDevice("llm_load_tensors: offloaded 0/29 layers to GPU\n")
	if okCPU {
		t.Fatalf("expected CPU-only when 0 layers offloaded, got %q", devCPU)
	}
}