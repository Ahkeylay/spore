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
	// LM Studio backends ship llama-server-impl.dll, .pdb, .lib next to the
	// real binary. The glob must never select them, even when newer than the
	// executable. Simulates Windows layout (.exe + .dll siblings).
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "")
	t.Setenv(EnvBin, "")

	backends := filepath.Join(home, ".lmstudio", "extensions", "backends", "cuda-12.8")
	if err := os.MkdirAll(backends, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(backends, "llama-server.exe")
	if err := os.WriteFile(exe, []byte("MZ-fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Sibling non-executables, all NEWER than the .exe.
	for _, sib := range []string{"llama-server-impl.dll", "llama-server.pdb", "llama-server.lib"} {
		p := filepath.Join(backends, sib)
		if err := os.WriteFile(p, []byte("not-a-program"), 0o644); err != nil {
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
		t.Fatalf("selected %q, want the .exe %q (dll/pdb/lib must be ignored)", got, exe)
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
	// Point HOME at a temp dir containing a fake LM Studio backend layout so
	// the common-install glob path is exercised deterministically.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(EnvBin, "")

	ext := ""
	mode := os.FileMode(0o755)
	if runtime.GOOS == "windows" {
		ext = ".exe" // exact-name globs on Windows; Unix needs the exec bit
	} else {
		mode = 0o644 // exec-bit check is Unix-only; keep perms permissive
	}
	backends := filepath.Join(home, ".lmstudio", "extensions", "backends")
	older := filepath.Join(backends, "cpu-old", "llama-server"+ext)
	newer := filepath.Join(backends, "cuda-new", "llama-server"+ext)
	for _, p := range []string{older, newer} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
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