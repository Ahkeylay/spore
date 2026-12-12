package runner

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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

func TestResolveBinary_NewestInstallWins(t *testing.T) {
	// Point HOME at a temp dir containing a fake LM Studio backend layout so
	// the common-install glob path is exercised deterministically.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(EnvBin, "")

	backends := filepath.Join(home, ".lmstudio", "extensions", "backends")
	older := filepath.Join(backends, "cpu-old", "llama-server")
	newer := filepath.Join(backends, "cuda-new", "llama-server")
	for _, p := range []string{older, newer} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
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