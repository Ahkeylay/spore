package manifest

import (
	"path/filepath"
	"testing"
)

func TestSignVerifyAndTamperDetection(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "pub.pem")
	pub, err := GenerateKeypair(keyPath)
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}

	payload := Payload{
		Schema:     SchemaV1,
		ModelID:    "org/test-model",
		InfoHashV1: "0123456789abcdef0123456789abcdef01234567",
		InfoHashV2: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Magnet:     "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		Files: []FileRecord{
			{Path: "model-Q4_K_M.gguf", Size: 1024, SHA256: "deadbeef", Quant: "Q4_K_M", ShardIndex: 1, ShardCount: 1},
		},
	}

	signed, err := Sign(payload, keyPath, "org")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if signed.PubKeyEd25519 != pub {
		t.Fatalf("pubkey mismatch: got %s, want %s", signed.PubKeyEd25519, pub)
	}
	if err := Verify(signed, pub); err != nil {
		t.Fatalf("Verify valid manifest failed: %v", err)
	}
	if err := Verify(signed, "WRONGKEY"); err == nil {
		t.Fatal("expected error for mismatched pinned pubkey")
	}

	// Tamper with payload after signing
	signed.Payload.Files[0].SHA256 = "00000000"
	if err := Verify(signed, ""); err == nil {
		t.Fatal("expected verification failure on tampered manifest")
	}
}

func TestParseBytes_UTF8BOM(t *testing.T) {
	raw := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"payload":{"schema":"spore/manifest/v1","model_id":"org/m"},"pubkey_ed25519":"abc","signature":"def"}`)...)
	m, err := ParseBytes(raw)
	if err != nil {
		t.Fatalf("ParseBytes failed on UTF-8 BOM: %v", err)
	}
	if m.Payload.ModelID != "org/m" {
		t.Fatalf("got ModelID %q, want org/m", m.Payload.ModelID)
	}
}

func TestIsReleaseDocAndBuildQuantSummaries(t *testing.T) {
	if !IsReleaseDoc("README.md") || !IsReleaseDoc("docs/tech_report.PDF") || !IsReleaseDoc("config.json") {
		t.Fatal("expected README.md, *.pdf, config.json to be release docs")
	}
	if IsReleaseDoc("model-Q4_K_M.gguf") {
		t.Fatal("gguf should not be a release doc")
	}

	recs := []FileRecord{
		{Path: "README.md", Size: 100, IsDoc: true},
		{Path: "mmproj-BF16.gguf", Size: 500, IsMMProj: true},
		{Path: "m-Q4_K_M-00002-of-00002.gguf", Size: 2000, Quant: "Q4_K_M", ShardIndex: 2, ShardCount: 2},
		{Path: "m-Q4_K_M-00001-of-00002.gguf", Size: 1000, Quant: "Q4_K_M", ShardIndex: 1, ShardCount: 2},
	}
	quants, mmprojs := BuildQuantSummaries(recs)
	if len(quants) != 1 || quants[0].Quant != "Q4_K_M" || quants[0].TotalBytes != 3000 {
		t.Fatalf("unexpected quant summaries: %+v", quants)
	}
	if quants[0].Files[0] != "m-Q4_K_M-00001-of-00002.gguf" {
		t.Fatalf("shards not sorted: %+v", quants[0].Files)
	}
	if len(mmprojs) != 1 || mmprojs[0] != "mmproj-BF16.gguf" {
		t.Fatalf("unexpected mmprojs: %+v", mmprojs)
	}
}

func TestAttestations_SignVerifyAndRejectTamper(t *testing.T) {
	dir := t.TempDir()
	pubKeyPath := filepath.Join(dir, "publisher.pem")
	audKeyPath := filepath.Join(dir, "auditor.pem")
	if _, err := GenerateKeypair(pubKeyPath); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateKeypair(audKeyPath); err != nil {
		t.Fatal(err)
	}

	m, err := Sign(Payload{
		ModelID:     "org/demo",
		InfoHashV1:  "0123456789abcdef0123456789abcdef01234567",
		InfoHashV2:  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		PieceLength: 1 << 20,
		Magnet:      "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
	}, pubKeyPath, "org")
	if err != nil {
		t.Fatal(err)
	}

	att, err := AddAttestation(m, audKeyPath, "community-sec", "GGUF safety scan clean; weights verified")
	if err != nil {
		t.Fatalf("AddAttestation: %v", err)
	}
	if att.Auditor != "community-sec" || att.Signature == "" {
		t.Fatalf("unexpected attestation: %+v", att)
	}

	valid, invalid := VerifyAttestations(m)
	if len(valid) != 1 || invalid != 0 {
		t.Fatalf("want 1 valid / 0 invalid, got %d valid / %d invalid", len(valid), invalid)
	}

	// Tampering with statement must invalidate the attestation.
	m.Attestations[0].Statement = "forged statement"
	valid, invalid = VerifyAttestations(m)
	if len(valid) != 0 || invalid != 1 {
		t.Fatalf("expected tampered attestation to fail verification, got %d valid / %d invalid", len(valid), invalid)
	}
}
