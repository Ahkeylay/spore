package swarm

import "testing"

func TestPrivateSwarm_InviteRoundTripStripsPrivateKey(t *testing.T) {
	psk, err := GeneratePSK()
	if err != nil || len(psk) != 64 {
		t.Fatalf("GeneratePSK: len=%d err=%v", len(psk), err)
	}
	orig := &PrivateSwarm{
		Name:           "acme-ai",
		Org:            "acme",
		PubKeyEd25519:  "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		PSK:            psk,
		IndexURL:       "https://models.acme.internal",
		LANOnly:        true,
		PrivateKeyPath: "/secret/acme.pem",
	}

	tok, err := orig.EncodeInvite()
	if err != nil {
		t.Fatalf("EncodeInvite: %v", err)
	}
	decoded, err := DecodeInvite(tok)
	if err != nil {
		t.Fatalf("DecodeInvite: %v", err)
	}
	if decoded.Name != orig.Name || decoded.PubKeyEd25519 != orig.PubKeyEd25519 || decoded.PSK != orig.PSK {
		t.Fatalf("decoded mismatch: %+v", decoded)
	}
	if decoded.PrivateKeyPath != "" {
		t.Fatalf("invite leaked PrivateKeyPath: %q", decoded.PrivateKeyPath)
	}

	dir := t.TempDir()
	if err := SavePrivateSwarm(dir, orig); err != nil {
		t.Fatalf("SavePrivateSwarm: %v", err)
	}
	list, err := ListPrivateSwarms(dir)
	if err != nil || len(list) != 1 || list[0].Name != "acme-ai" {
		t.Fatalf("ListPrivateSwarms: %+v err=%v", list, err)
	}
}
