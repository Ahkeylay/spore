package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const DefaultBinary = "llama-server"

// EnvBin is the environment variable consulted when --bin is not set.
const EnvBin = "LLAMA_P2P_BIN"

// knownRunners are the runner names auto-detected from PATH and common install
// locations when --bin is left at its default.
var knownRunners = []string{"llama-server", "llama-cli", "strata"}

// ResolveBinary locates an inference runner binary. Lookup order:
//  1. explicit (non-default) --bin value that exists on disk or in PATH
//  2. $LLAMA_P2P_BIN (path or bare command name)
//  3. exec.LookPath for the requested runner name (with .exe on Windows)
//  4. exec.LookPath for other known runners (llama-server, llama-cli, strata)
//  5. common local install dirs (LM Studio backends, Homebrew, /usr/local, ...),
//     picking the newest binary when several exist
//
// Returns the resolved path/command plus the list of searched locations for
// error reporting.
func ResolveBinary(explicit string) (string, error) {
	sought := explicit
	if sought == "" || sought == DefaultBinary {
		sought = DefaultBinary
	}
	base := strings.TrimSuffix(sought, ".exe")

	var searched []string

	// 1. Explicit --bin: trust it if it exists as a file or resolves in PATH.
	if explicit != "" && explicit != DefaultBinary {
		if isExecutable(explicit) {
			return explicit, nil
		}
		if p, err := exec.LookPath(explicit); err == nil {
			return p, nil
		}
		searched = append(searched, explicit+" (explicit --bin, not found)")
	}

	// 2. LLAMA_P2P_BIN env var.
	if envBin := strings.TrimSpace(os.Getenv(EnvBin)); envBin != "" {
		if isExecutable(envBin) {
			return envBin, nil
		}
		if p, err := exec.LookPath(envBin); err == nil {
			return p, nil
		}
		searched = append(searched, envBin+" ($"+EnvBin+", not found)")
	}

	// 3. LookPath for the sought runner (+.exe variant) and other known runners.
	candidates := []string{base}
	if !strings.HasSuffix(base, ".exe") {
		candidates = append(candidates, base+".exe")
	}
	for _, r := range knownRunners {
		if r != base {
			candidates = append(candidates, r, r+".exe")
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

	// 4. Common local install locations, newest match wins.
	best, bestMod := "", time.Time{}
	for _, glob := range commonInstallGlobs(base) {
		matches, _ := filepath.Glob(glob)
		for _, m := range matches {
			fi, err := os.Stat(m)
			if err != nil || fi.IsDir() || !isExecutable(m) {
				continue
			}
			searched = append(searched, m)
			if fi.ModTime().After(bestMod) {
				best, bestMod = m, fi.ModTime()
			}
		}
	}
	if best != "" {
		return best, nil
	}

	return "", fmt.Errorf(
		"inference runner %q not found.\n"+
			"Searched:\n  %s\n"+
			"Fix by either:\n"+
			"  - passing --bin /path/to/%s explicitly, or\n"+
			"  - setting the %s environment variable to the binary path, or\n"+
			"  - installing llama.cpp (e.g. brew install llama.cpp / winget install llama.cpp)",
		sought, strings.Join(searched, "\n  "), base, EnvBin)
}

// isExecutable reports whether p is a runnable binary. On Windows any
// non-directory file is acceptable (the .exe extension is enforced by the
// glob itself). On Unix the file must carry at least one executable bit, so
// shared libraries (.so, .dylib) and stray data files are never selected.
func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return false
	}
	if runtime.GOOS != "windows" && fi.Mode()&0111 == 0 {
		return false
	}
	return true
}

// commonInstallGlobs returns per-OS glob patterns for commonly installed
// runner binaries (Docker inference, LM Studio backends, Homebrew, user bins),
// parameterized by the base runner name (llama-server, strata, llama-cli).
func commonInstallGlobs(base string) []string {
	name := strings.TrimSuffix(base, ".exe")
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	// Match exact executable names only: `<name>.exe` on Windows, bare `<name>`
	// on Unix. A trailing `*` would also match sibling artifacts such as
	// llama-server-impl.dll / .pdb / .lib (Windows) or .so / .dylib (Unix),
	// which are not runnable and would fail at exec time.
	var pats []string
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		pats = append(pats,
			filepath.ToSlash(filepath.Join(home, ".docker", "bin", "inference", name+ext)),
			filepath.ToSlash(filepath.Join(home, ".lmstudio", "extensions", "backends", "*", name+ext)),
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
	if cfg.Binary == "" {
		cfg.Binary = DefaultBinary
	}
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

	fmt.Fprintf(os.Stderr, "[llama-p2p] launching: %s %v\n", cfg.Binary, args)

	cmd := exec.CommandContext(ctx, cfg.Binary, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}