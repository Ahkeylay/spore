package swarm

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/anacrolix/torrent/bencode"
)

func TestBEP44CatalogSignAndVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	target1, err := DHTCatalogTarget(pub, DefaultDHTCatalogSalt)
	if err != nil {
		t.Fatal(err)
	}
	target2, err := DHTCatalogTarget(pub, DefaultDHTCatalogSalt)
	if err != nil || target1 != target2 {
		t.Fatalf("expected deterministic BEP-44 target, got %x vs %x", target1, target2)
	}

	wantPtr := "https://codeberg.org/Ahkeylay/spore-index/raw/branch/main"
	put, err := SignDHTCatalogRecord(priv, DefaultDHTCatalogSalt, 7, wantPtr)
	if err != nil {
		t.Fatalf("SignDHTCatalogRecord: %v", err)
	}
	bv, err := bencode.Marshal(put.V)
	if err != nil {
		t.Fatal(err)
	}

	got, err := VerifyDHTCatalogRecord(pub, DefaultDHTCatalogSalt, put.Seq, bv, put.Sig[:])
	if err != nil {
		t.Fatalf("VerifyDHTCatalogRecord: %v", err)
	}
	if got != wantPtr {
		t.Fatalf("want %q, got %q", wantPtr, got)
	}

	// Wrong pubkey or bumped sequence must fail Ed25519 verification!
	if _, err := VerifyDHTCatalogRecord(otherPub, DefaultDHTCatalogSalt, put.Seq, bv, put.Sig[:]); err == nil {
		t.Fatal("expected verification failure for wrong public key")
	}
	if _, err := VerifyDHTCatalogRecord(pub, DefaultDHTCatalogSalt, put.Seq+1, bv, put.Sig[:]); err == nil {
		t.Fatal("expected verification failure for tampered sequence number")
	}
}
