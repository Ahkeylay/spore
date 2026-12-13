package manifest

import (
	"strings"
	"testing"
)

func newTestKeyring(t *testing.T) *Keyring {
	t.Helper()
	dir := t.TempDir()
	kr, err := NewKeyring(dir + string("/") + "trusted_keys.json")
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return kr
}

func TestCheckOrPin_FirstPin(t *testing.T) {
	kr := newTestKeyring(t)
	status, err := kr.CheckOrPin("unsloth/model", "AAA=")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != KeyStatusPinned {
		t.Fatalf("want %q, got %q", KeyStatusPinned, status)
	}
	got, ok := kr.Get("unsloth/model")
	if !ok || got != "AAA=" {
		t.Fatalf("key not persisted: got %q ok=%v", got, ok)
	}
}

func TestCheckOrPin_Match(t *testing.T) {
	kr := newTestKeyring(t)
	if _, err := kr.CheckOrPin("unsloth/model", "AAA="); err != nil {
		t.Fatal(err)
	}
	status, err := kr.CheckOrPin("unsloth/model", "AAA=")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status != KeyStatusMatched {
		t.Fatalf("want %q, got %q", KeyStatusMatched, status)
	}
}

func TestCheckOrPin_MismatchRejected(t *testing.T) {
	kr := newTestKeyring(t)
	if _, err := kr.CheckOrPin("unsloth/model", "AAA="); err != nil {
		t.Fatal(err)
	}
	_, err := kr.CheckOrPin("unsloth/model", "BBB=")
	if err == nil {
		t.Fatal("expected mismatch error, got nil")
	}
	msg := err.Error()
	for _, want := range []string{"KEY MISMATCH", "unsloth/model", "--allow-key-change", "--trusted-pubkey"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error message missing %q: %s", want, msg)
		}
	}
	// Pinned key must remain unchanged after rejection.
	got, _ := kr.Get("unsloth/model")
	if got != "AAA=" {
		t.Fatalf("mismatch overwrote pinned key: %q", got)
	}
}

func TestKeyring_PersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := dir + string("/") + "trusted_keys.json"
	kr1, err := NewKeyring(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kr1.CheckOrPin("a/org", "k1="); err != nil {
		t.Fatal(err)
	}
	if _, err := kr1.CheckOrPin("b/org", "k2="); err != nil {
		t.Fatal(err)
	}
	kr2, err := NewKeyring(path)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := kr2.Get("a/org"); v != "k1=" {
		t.Fatalf("roundtrip a/org: %q", v)
	}
	if v, _ := kr2.Get("b/org"); v != "k2=" {
		t.Fatalf("roundtrip b/org: %q", v)
	}
}

func TestCheckOrPin_EmptyInputs(t *testing.T) {
	kr := newTestKeyring(t)
	status, err := kr.CheckOrPin("", "")
	if err != nil || status != KeyStatusMatched {
		t.Fatalf("empty inputs should be no-op matched, got %q %v", status, err)
	}
}

func TestOrgFromModelID(t *testing.T) {
	cases := map[string]string{
		"unsloth/Qwen3-27B":  "unsloth",
		"org/repo/extra":     "org",
		"bare-model":         "bare-model",
	}
	for in, want := range cases {
		if got := OrgFromModelID(in); got != want {
			t.Errorf("OrgFromModelID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKeyring_RevokeAndSnapshot(t *testing.T) {
	kr := newTestKeyring(t)
	if err := kr.Pin("orgA", "kA="); err != nil {
		t.Fatal(err)
	}
	if err := kr.Pin("orgB", "kB="); err != nil {
		t.Fatal(err)
	}
	snap := kr.Snapshot()
	if len(snap) != 2 || snap["orgA"] != "kA=" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	removed, err := kr.Revoke("orgA")
	if err != nil || !removed {
		t.Fatalf("Revoke(orgA) = (%v, %v), want (true, nil)", removed, err)
	}
	if _, ok := kr.Get("orgA"); ok {
		t.Fatal("orgA still present after Revoke")
	}
	removedAgain, err := kr.Revoke("orgA")
	if err != nil || removedAgain {
		t.Fatalf("second Revoke should be (false, nil), got (%v, %v)", removedAgain, err)
	}
}