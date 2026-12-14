package swarm

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	"github.com/anacrolix/dht/v2/exts/getput"
	"github.com/anacrolix/torrent/bencode"
)

// DefaultDHTCatalogSalt namespaces Spore BEP-44 mutable DHT catalog pointers
// under an org/publisher's Ed25519 public key.
const DefaultDHTCatalogSalt = "spore-index-v1"

// DHTCatalogTarget computes the deterministic 20-byte BEP-44 target hash
// SHA-1(pubkey || salt) for a publisher's mutable BitTorrent DHT catalog entry.
func DHTCatalogTarget(pub ed25519.PublicKey, salt string) (bep44.Target, error) {
	if len(pub) != ed25519.PublicKeySize {
		return bep44.Target{}, fmt.Errorf("invalid Ed25519 public key length %d", len(pub))
	}
	var pk [32]byte
	copy(pk[:], pub)
	if salt == "" {
		salt = DefaultDHTCatalogSalt
	}
	return bep44.MakeMutableTarget(pk, []byte(salt)), nil
}

// SignDHTCatalogRecord creates a cryptographically signed BEP-44 mutable Put
// payload binding pointerURL (e.g. an IPFS CID, magnet URI, or static mirror URL)
// to priv + salt + seq.
func SignDHTCatalogRecord(priv ed25519.PrivateKey, salt string, seq int64, pointerURL string) (bep44.Put, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return bep44.Put{}, errors.New("invalid Ed25519 private key")
	}
	pointerURL = strings.TrimSpace(pointerURL)
	if pointerURL == "" {
		return bep44.Put{}, errors.New("empty catalog pointer")
	}
	if len(pointerURL) > 900 {
		return bep44.Put{}, fmt.Errorf("catalog pointer too long (%d bytes; BEP-44 limit is <1000 bytes)", len(pointerURL))
	}
	if salt == "" {
		salt = DefaultDHTCatalogSalt
	}
	bv, err := bencode.Marshal(pointerURL)
	if err != nil {
		return bep44.Put{}, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	var pk [32]byte
	copy(pk[:], pub)
	var sig [64]byte
	copy(sig[:], bep44.Sign(priv, []byte(salt), seq, bv))

	return bep44.Put{
		V:    pointerURL,
		K:    &pk,
		Salt: []byte(salt),
		Seq:  seq,
		Sig:  sig,
	}, nil
}

// VerifyDHTCatalogRecord verifies a BEP-44 Ed25519 signature over raw bencoded
// value bytes and decodes the catalog pointer string.
func VerifyDHTCatalogRecord(pub ed25519.PublicKey, salt string, seq int64, rawBencodedV, sig []byte) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", errors.New("invalid Ed25519 public key")
	}
	if salt == "" {
		salt = DefaultDHTCatalogSalt
	}
	if !bep44.Verify(pub, []byte(salt), seq, rawBencodedV, sig) {
		return "", errors.New("BEP-44 Ed25519 signature verification failed")
	}
	var pointer string
	if err := bencode.Unmarshal(rawBencodedV, &pointer); err != nil {
		return "", fmt.Errorf("decode BEP-44 value: %w", err)
	}
	return strings.TrimSpace(pointer), nil
}

// PublishDHTCatalog publishes an Ed25519-signed catalog pointer directly into
// the global BitTorrent Mainline DHT (BEP-44) with zero web servers or DNS.
func PublishDHTCatalog(ctx context.Context, priv ed25519.PrivateKey, salt, pointerURL string) (targetHex string, finalSeq int64, err error) {
	if salt == "" {
		salt = DefaultDHTCatalogSalt
	}
	pub := priv.Public().(ed25519.PublicKey)
	target, err := DHTCatalogTarget(pub, salt)
	if err != nil {
		return "", 0, err
	}

	srv, cleanup, err := startEphemeralDHT(ctx)
	if err != nil {
		return "", 0, err
	}
	defer cleanup()

	var usedSeq int64
	var signErr error
	_, err = getput.Put(ctx, target, srv, []byte(salt), func(curSeq int64) bep44.Put {
		nextSeq := curSeq + 1
		if nextSeq < 1 {
			nextSeq = 1
		}
		usedSeq = nextSeq
		p, serr := SignDHTCatalogRecord(priv, salt, nextSeq, pointerURL)
		if serr != nil {
			signErr = serr
		}
		return p
	})
	if signErr != nil {
		return "", 0, signErr
	}
	if err != nil {
		return "", 0, fmt.Errorf("BEP-44 DHT publish failed: %w", err)
	}
	return hex.EncodeToString(target[:]), usedSeq, nil
}

// ResolveDHTCatalog queries the global BitTorrent Mainline DHT (BEP-44) for
// the latest Ed25519-signed catalog pointer under pub + salt.
func ResolveDHTCatalog(ctx context.Context, pub ed25519.PublicKey, salt string) (pointerURL string, seq int64, err error) {
	if salt == "" {
		salt = DefaultDHTCatalogSalt
	}
	target, err := DHTCatalogTarget(pub, salt)
	if err != nil {
		return "", 0, err
	}

	srv, cleanup, err := startEphemeralDHT(ctx)
	if err != nil {
		return "", 0, err
	}
	defer cleanup()

	res, _, err := getput.Get(ctx, target, srv, nil, []byte(salt))
	if err != nil {
		return "", 0, fmt.Errorf("BEP-44 DHT resolve failed: %w", err)
	}
	ptr, err := VerifyDHTCatalogRecord(pub, salt, res.Seq, res.V, res.Sig[:])
	if err != nil {
		return "", 0, err
	}
	return ptr, res.Seq, nil
}

func startEphemeralDHT(ctx context.Context) (*dht.Server, func(), error) {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil, nil, fmt.Errorf("open UDP socket for DHT: %w", err)
	}
	cfg := dht.NewDefaultServerConfig()
	cfg.Conn = conn
	cfg.NoSecurity = false
	srv, err := dht.NewServer(cfg)
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("start DHT server: %w", err)
	}
	bootCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	_, _ = srv.BootstrapContext(bootCtx)

	cleanup := func() {
		srv.Close()
		conn.Close()
	}
	return srv, cleanup, nil
}
