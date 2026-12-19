package manifest

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestHybridEd25519AndMLDSA65SignVerify(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "publisher.pem")

	edPub, err := GenerateKeypair(keyPath)
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}
	ed2, pqPub, err := PubKeysFromPEM(keyPath)
	if err != nil {
		t.Fatalf("PubKeysFromPEM: %v", err)
	}
	if edPub != ed2 || pqPub == "" {
		t.Fatalf("expected both Ed25519 and ML-DSA-65 pubkeys, got ed=%q pqLen=%d", ed2, len(pqPub))
	}

	p := Payload{
		Schema:      SchemaV1,
		ModelID:     "acme/Qwen3-8B-GGUF",
		InfoHashV1:  "1111111111111111111111111111111111111111",
		InfoHashV2:  "2222222222222222222222222222222222222222222222222222222222222222",
		PieceLength: 1 << 20,
		Magnet:      "magnet:?xt=urn:btmh:12202222222222222222222222222222222222222222222222222222222222222222",
	}

	m, err := Sign(p, keyPath, "acme")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if !m.HasPQSignature() {
		t.Fatalf("expected HasPQSignature() == true")
	}
	if err := Verify(m, edPub); err != nil {
		t.Fatalf("Verify valid hybrid manifest failed: %v", err)
	}

	// Corrupting the ML-DSA-65 signature must fail even when Ed25519 is intact.
	tampered := *m
	tampered.SignatureMLDSA65 = "AAAA" + m.SignatureMLDSA65[4:]
	if err := Verify(&tampered, edPub); err == nil {
		t.Fatalf("expected tampered ML-DSA-65 signature to fail Verify")
	}

	// Stripping only SignatureMLDSA65 while leaving PubKeyMLDSA65 must fail.
	halfStripped := *m
	halfStripped.SignatureMLDSA65 = ""
	if err := Verify(&halfStripped, edPub); err == nil {
		t.Fatalf("expected incomplete ML-DSA-65 fields to fail Verify")
	}

	// Hybrid auditor attestation.
	audKey := filepath.Join(dir, "auditor.pem")
	if _, err := GenerateKeypair(audKey); err != nil {
		t.Fatalf("GenerateKeypair auditor: %v", err)
	}
	att, err := AddAttestation(m, audKey, "sec-audit", "GGUF clean")
	if err != nil {
		t.Fatalf("AddAttestation: %v", err)
	}
	if att.PubKeyMLDSA65 == "" || att.SignatureMLDSA65 == "" {
		t.Fatalf("expected attestation to include ML-DSA-65 signature")
	}
	valid, invalid := VerifyAttestations(m)
	if len(valid) != 1 || invalid != 0 {
		t.Fatalf("expected 1 valid / 0 invalid attestations, got %d / %d", len(valid), invalid)
	}
}

func TestKeyringPQDowngradeAndMismatchProtection(t *testing.T) {
	krPath := filepath.Join(t.TempDir(), "trusted_keys.json")
	kr, err := NewKeyring(krPath)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}

	st, err := kr.CheckOrPinPQ("acme", "pq-key-alpha")
	if err != nil || st != KeyStatusPinned {
		t.Fatalf("expected pinned, got st=%q err=%v", st, err)
	}
	st, err = kr.CheckOrPinPQ("acme", "pq-key-alpha")
	if err != nil || st != KeyStatusMatched {
		t.Fatalf("expected matched, got st=%q err=%v", st, err)
	}

	// Downgrade attack: omitting ML-DSA-65 after an org was pinned with PQ must hard-fail!
	if _, err := kr.CheckOrPinPQ("acme", ""); err == nil || !strings.Contains(err.Error(), "DOWNGRADE") {
		t.Fatalf("expected PQ downgrade error, got %v", err)
	}

	// Key-swap attack: different ML-DSA-65 key must hard-fail!
	if _, err := kr.CheckOrPinPQ("acme", "pq-key-evil"); err == nil || !strings.Contains(err.Error(), "MISMATCH") {
		t.Fatalf("expected PQ key mismatch error, got %v", err)
	}

	// Revoke removes both classical and PQ pins cleanly.
	removed, err := kr.Revoke("acme")
	if err != nil || !removed {
		t.Fatalf("Revoke failed: removed=%v err=%v", removed, err)
	}
	if _, err := kr.CheckOrPinPQ("acme", ""); err != nil {
		t.Fatalf("expected clean state after revoke, got %v", err)
	}
}
