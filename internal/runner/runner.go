package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const DefaultBinary = "llama-server"

// EnvBin is the environment variable consulted when --bin is not set.
const EnvBin = "SPORE_BIN"

// knownRunners are the runner names auto-detected from PATH and common install
// locations when --bin is omitted.
var knownRunners = []string{"llama-server", "llama-cli", "ik_llama", "strata"}

// ResolveBinary locates an inference runner binary. Lookup order:
//  1. explicit --bin value: resolves that exact runner (file path, PATH, or
//     common install dirs if a bare name); never silently falls back to a
//     different runner if explicitly requested and missing.
//  2. $SPORE_BIN (path or bare command name)
//  3. Spore's managed official llama.cpp install (~/.spore/bin/llama.cpp)
//  4. exec.LookPath for known runners (llama-server, llama-cli, ik_llama, strata)
//  5. Standard system/user install dirs (Homebrew, /usr/local, ~/.local/bin, C:\Program Files\llama.cpp)
//
// Third-party desktop app internal directories (e.g. LM Studio backends, Docker
// Desktop internal helpers) are deliberately NOT scraped because they ship
// private DLL layouts and custom auth that break standalone execution.
func ResolveBinary(explicit string) (string, error) {
	explicit = strings.TrimSpace(explicit)
	var searched []string

	// 1. Explicit --bin: resolve strictly for what the user asked for.
	if explicit != "" {
		if isExecutable(explicit) {
			return explicit, nil
		}
		if p, err := exec.LookPath(explicit); err == nil {
			return p, nil
		}
		searched = append(searched, explicit+" (explicit --bin, not found)")

		// If explicit is a bare runner name (no path separators), also check
		// its .exe variant on Windows and common local install locations.
		if !strings.ContainsAny(explicit, `/\`) {
			base := strings.TrimSuffix(explicit, ".exe")
			if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(explicit), ".exe") {
				if p, err := exec.LookPath(base + ".exe"); err == nil {
					return p, nil
				}
			}
			if best, globs := findNewestInCommonDirs(base); best != "" {
				return best, nil
			} else {
				searched = append(searched, globs...)
			}
		}

		return "", fmt.Errorf(
			"explicit inference runner %q not found.\n"+
				"Searched:\n  %s\n"+
				"Fix by passing a valid --bin path or omitting --bin for auto-detection.",
			explicit, strings.Join(searched, "\n  "))
	}

	sought := DefaultBinary
	base := strings.TrimSuffix(sought, ".exe")

	// 2. SPORE_BIN env var.
	if envBin := strings.TrimSpace(os.Getenv(EnvBin)); envBin != "" {
		if isExecutable(envBin) {
			return envBin, nil
		}
		if p, err := exec.LookPath(envBin); err == nil {
			return p, nil
		}
		searched = append(searched, envBin+" ($"+EnvBin+", not found)")
	}

	// 2b. Spore's own managed llama.cpp install (~/.spore/bin/llama.cpp) always
	// takes priority over third-party app extensions (like LM Studio) so
	// `spore setup --force` is never shadowed by another app's backend.
	for _, r := range knownRunners {
		if best, _ := findNewestInGlobs(managedInstallGlobs(r)); best != "" {
			return best, nil
		}
	}

	// 3. LookPath for known runners.
	var candidates []string
	for _, r := range knownRunners {
		candidates = append(candidates, r)
		if runtime.GOOS == "windows" {
			candidates = append(candidates, r+".exe")
		}
	}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}
	for _, c := range candidates {
		searched = append(searched, c+" (PATH)")
	}

	// 4. Common local install locations, newest match wins (preferring DefaultBinary first).
	for _, r := range knownRunners {
		if best, found := findNewestInCommonDirs(r); best != "" {
			return best, nil
		} else {
			searched = append(searched, found...)
		}
	}

	return "", fmt.Errorf(
		"inference runner %q not found.\n"+
			"Searched:\n  %s\n"+
			"Fix by either:\n"+
			"  - running `spore setup` to auto-install official llama.cpp, or\n"+
			"  - passing --bin /path/to/%s explicitly, or\n"+
			"  - setting the %s environment variable to the binary path",
		sought, strings.Join(searched, "\n  "), base, EnvBin)
}

func managedInstallGlobs(base string) []string {
	name := strings.TrimSuffix(base, ".exe")
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.ToSlash(filepath.Join(home, ".spore", "bin", "llama.cpp", name+ext)),
		filepath.ToSlash(filepath.Join(home, ".spore", "bin", "llama.cpp", "*", name+ext)),
	}
}

func findNewestInCommonDirs(base string) (string, []string) {
	return findNewestInGlobs(commonInstallGlobs(base))
}

func findNewestInGlobs(globs []string) (string, []string) {
	var seen []string
	best, bestMod := "", time.Time{}
	for _, glob := range globs {
		matches, _ := filepath.Glob(glob)
		for _, m := range matches {
			fi, err := os.Stat(m)
			if err != nil || fi.IsDir() || !isExecutable(m) {
				continue
			}
			seen = append(seen, m)
			if fi.ModTime().After(bestMod) {
				best, bestMod = m, fi.ModTime()
			}
		}
	}
	return best, seen
}

// FindAllCandidates returns every discovered runner binary in priority order
// (managed ~/.spore/bin first, then PATH, then newest-first common install dirs)
// so callers can fall back past broken third-party backends (e.g. missing DLLs).
func FindAllCandidates() []string {
	var out []string
	seen := make(map[string]bool)
	add := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if !seen[key] && isExecutable(clean) {
			seen[key] = true
			out = append(out, clean)
		}
	}

	if envBin := strings.TrimSpace(os.Getenv(EnvBin)); envBin != "" {
		if isExecutable(envBin) {
			add(envBin)
		} else if p, err := exec.LookPath(envBin); err == nil {
			add(p)
		}
	}
	for _, r := range knownRunners {
		if best, _ := findNewestInGlobs(managedInstallGlobs(r)); best != "" {
			add(best)
		}
	}
	for _, r := range knownRunners {
		if p, err := exec.LookPath(r); err == nil {
			add(p)
		}
		if runtime.GOOS == "windows" {
			if p, err := exec.LookPath(r + ".exe"); err == nil {
				add(p)
			}
		}
	}
	type timed struct {
		path string
		mod  time.Time
	}
	for _, r := range knownRunners {
		var list []timed
		for _, g := range commonInstallGlobs(r) {
			matches, _ := filepath.Glob(g)
			for _, m := range matches {
				if fi, err := os.Stat(m); err == nil && !fi.IsDir() && isExecutable(m) {
					list = append(list, timed{path: m, mod: fi.ModTime()})
				}
			}
		}
		sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
		for _, item := range list {
			add(item.path)
		}
	}
	return out
}

// PrepareCommand constructs an exec.Cmd for a runner binary with its working
// directory and shared-library search paths (PATH on Windows, LD_LIBRARY_PATH on
// Linux, DYLD_LIBRARY_PATH on macOS) configured so adjacent DLLs and LM Studio
// vendor/framework CUDA libraries resolve cleanly without 0xC0000135 errors.
func PrepareCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	dir := filepath.Dir(bin)
	if dir != "" && dir != "." {
		cmd.Dir = dir
	}
	extraDirs := collectLibraryDirs(bin)
	if len(extraDirs) > 0 {
		cmd.Env = prependLibEnv(os.Environ(), extraDirs)
	}
	return cmd
}

func collectLibraryDirs(bin string) []string {
	var dirs []string
	seen := make(map[string]bool)
	addDir := func(d string) {
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		key := strings.ToLower(clean)
		if seen[key] {
			return
		}
		if st, err := os.Stat(clean); err == nil && st.IsDir() {
			seen[key] = true
			dirs = append(dirs, clean)
		}
	}

	binDir := filepath.Dir(bin)
	addDir(binDir)

	// If this binary lives under LM Studio's backends folder, include sibling
	// vendor/framework folders where LM Studio stores shared CUDA/Vulkan DLLs.
	lowerBin := strings.ToLower(filepath.ToSlash(bin))
	if strings.Contains(lowerBin, ".lmstudio") {
		backendsDir := filepath.Dir(binDir)
		for _, pat := range []string{
			filepath.Join(backendsDir, "vendor", "*"),
			filepath.Join(backendsDir, "vendor", "*", "*"),
			filepath.Join(backendsDir, "_frameworks", "*"),
			filepath.Join(backendsDir, "_frameworks", "*", "*"),
			filepath.Join(backendsDir, "*vendor*"),
			filepath.Join(backendsDir, "*cuda*"),
			filepath.Join(backendsDir, "*vulkan*"),
		} {
			matches, _ := filepath.Glob(pat)
			for _, m := range matches {
				addDir(m)
			}
		}
	}

	if runtime.GOOS == "windows" {
		if cudaPath := strings.TrimSpace(os.Getenv("CUDA_PATH")); cudaPath != "" {
			addDir(filepath.Join(cudaPath, "bin"))
		}
	}
	return dirs
}

func prependLibEnv(env []string, dirs []string) []string {
	var varName string
	switch runtime.GOOS {
	case "windows":
		varName = "PATH"
	case "darwin":
		varName = "DYLD_LIBRARY_PATH"
	default:
		varName = "LD_LIBRARY_PATH"
	}
	prefix := strings.Join(dirs, string(os.PathListSeparator))
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		idx := strings.IndexByte(kv, '=')
		if idx > 0 && strings.EqualFold(kv[:idx], varName) {
			out = append(out, kv[:idx+1]+prefix+string(os.PathListSeparator)+kv[idx+1:])
			found = true
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, varName+"="+prefix)
	}
	return out
}

// ValidateBinary runs a quick `<bin> --version` probe using PrepareCommand to
// verify the runner can actually start (catching Windows 0xC0000135 missing DLLs
// or broken Linux/macOS dylibs before launching a model).
func ValidateBinary(bin string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := PrepareCommand(ctx, bin, "--version")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		return nil
	}
	// Some runners (e.g. older builds) exit 1 on --version while still launching
	// cleanly and printing usage text; only treat loader/DLL crashes as fatal.
	msg := strings.ToLower(err.Error() + " " + out.String())
	if strings.Contains(msg, "0xc0000135") ||
		strings.Contains(msg, "3221225781") ||
		strings.Contains(msg, "0xc000007b") ||
		strings.Contains(msg, "cannot open shared object") ||
		strings.Contains(msg, "library not loaded") ||
		strings.Contains(msg, "bad cpu type") ||
		strings.Contains(msg, "exec format error") ||
		strings.Contains(msg, "not a valid win32") {
		return fmt.Errorf("binary failed to load runtime libraries: %w", err)
	}
	// If it printed nothing at all and exited with a non-zero NTSTATUS code (>= 0xC0000000),
	// treat it as a loader failure.
	if out.Len() == 0 && strings.Contains(msg, "0xc000") {
		return fmt.Errorf("binary crashed on startup: %w", err)
	}
	return nil
}

// isExecutable reports whether p is a runnable binary. On Unix the file must
// carry at least one executable bit; on Windows non-runnable library/debug
// artifacts (.dll, .pdb, .lib, etc.) are rejected.
func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return false
	}
	ext := strings.ToLower(filepath.Ext(p))
	switch ext {
	case ".dll", ".pdb", ".lib", ".so", ".dylib", ".a", ".gguf", ".json", ".md", ".txt":
		return false
	}
	if runtime.GOOS != "windows" && fi.Mode()&0111 == 0 {
		return false
	}
	return true
}

// commonInstallGlobs returns per-OS glob patterns for standard standalone
// runner installs (Spore managed ~/.spore/bin, Homebrew, /usr/local, user bins).
// Third-party desktop app private folders (LM Studio internal backends, Docker
// Desktop internal helpers) are intentionally excluded to avoid missing-DLL
// crashes (0xC0000135) and locked-down auth (HTTP 401).
func commonInstallGlobs(base string) []string {
	name := strings.TrimSuffix(base, ".exe")
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	var pats []string
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		pats = append(pats,
			filepath.ToSlash(filepath.Join(home, ".spore", "bin", "llama.cpp", name+ext)),
			filepath.ToSlash(filepath.Join(home, ".spore", "bin", "llama.cpp", "*", name+ext)),
			filepath.ToSlash(filepath.Join(home, ".local", "bin", name+ext)),
			filepath.ToSlash(filepath.Join(home, "bin", name+ext)),
		)
	}
	switch runtime.GOOS {
	case "darwin":
		pats = append(pats,
			filepath.ToSlash(filepath.Join("/opt/homebrew", "bin", name)),
			filepath.ToSlash(filepath.Join("/usr/local", "bin", name)),
		)
	case "linux":
		pats = append(pats,
			filepath.ToSlash(filepath.Join("/opt/homebrew", "bin", name)),
			filepath.ToSlash(filepath.Join("/usr/local", "bin", name)),
			filepath.ToSlash(filepath.Join("/usr", "bin", name)),
		)
	default: // windows and everything else
		pats = append(pats,
			filepath.Join("C:\\Program Files", "llama.cpp", name+ext),
			filepath.Join("C:\\", "llama.cpp", name+ext),
		)
	}
	return pats
}



type LaunchConfig struct {
	Binary     string   // e.g. "llama-server", "llama-cli", "strata"
	ModelFlag  string   // default "-m"
	MMProjFlag string   // default "--mmproj"
	ModelPath  string   // primary GGUF shard path
	MMProjPath string   // optional vision projector path
	ExtraArgs  []string // passthrough flags after "--" (e.g. -ngl 99 -c 32768)
}

func Run(ctx context.Context, cfg LaunchConfig) error {
	resolved, err := ResolveBinary(cfg.Binary)
	if err != nil {
		return err
	}
	cfg.Binary = resolved
	if cfg.ModelFlag == "" {
		cfg.ModelFlag = "-m"
	}
	if cfg.MMProjFlag == "" {
		cfg.MMProjFlag = "--mmproj"
	}

	args := make([]string, 0, len(cfg.ExtraArgs)+4)
	args = append(args, cfg.ModelFlag, cfg.ModelPath)
	if cfg.MMProjPath != "" {
		args = append(args, cfg.MMProjFlag, cfg.MMProjPath)
	}
	args = append(args, cfg.ExtraArgs...)

	fmt.Fprintf(os.Stderr, "[spore] launching: %s %v\n", cfg.Binary, args)

	cmd := PrepareCommand(ctx, cfg.Binary, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}