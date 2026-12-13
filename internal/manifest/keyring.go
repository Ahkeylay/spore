package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// KeyringStatus values returned by CheckOrPin.
const (
	KeyStatusPinned  = "pinned"  // org was new; key just recorded
	KeyStatusMatched = "matched" // org already pinned with this exact key
)

// TOFU keyring: a JSON map of org -> base64 Ed25519 pubkey persisted at
// ~/.spore/trusted_keys.json. First manifest seen for an org pins its
// publisher key; later manifests for the same org under a different key are a
// hard error (possible key-swap / MITM). Zero new dependencies.
type Keyring struct {
	path string
	mu   sync.Mutex
	keys map[string]string
}

var (
	keyringOnce sync.Once
	keyringInst *Keyring
	keyringErr  error
)

// KeyringPath returns the on-disk location of the trusted-keys file.
func KeyringPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".spore", "trusted_keys.json"), nil
}

// DefaultKeyring loads (or lazily creates) the shared keyring at the default path.
func DefaultKeyring() (*Keyring, error) {
	keyringOnce.Do(func() {
		var path string
		path, keyringErr = KeyringPath()
		if keyringErr != nil {
			return
		}
		keyringInst, keyringErr = NewKeyring(path)
	})
	return keyringInst, keyringErr
}

// NewKeyring opens a keyring file, creating an empty one if absent.
func NewKeyring(path string) (*Keyring, error) {
	kr := &Keyring{path: path, keys: map[string]string{}}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return kr, nil
		}
		return nil, err
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if len(b) > 0 {
		if err := json.Unmarshal(b, &kr.keys); err != nil {
			return nil, fmt.Errorf("corrupt keyring %s: %w", path, err)
		}
	}
	return kr, nil
}

// Get returns the pinned key for org, if any.
func (k *Keyring) Get(org string) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.keys[org]
	return v, ok
}

func (k *Keyring) saveLocked() error {
	dir := filepath.Dir(k.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Deterministic output: sorted keys, stable file for diffs/reviews.
	sorted := make([]string, 0, len(k.keys))
	for org := range k.keys {
		sorted = append(sorted, org)
	}
	sort.Strings(sorted)
	out := make(map[string]string, len(k.keys))
	for _, org := range sorted {
		out[org] = k.keys[org]
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	// Write atomically via temp file + rename so crashes cannot truncate trusted_keys.json.
	tmp, err := os.CreateTemp(dir, ".trusted_keys-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, k.path); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

// Pin records (or intentionally overwrites) the key for org.
func (k *Keyring) Pin(org, pubkey string) error {
	if org == "" || pubkey == "" {
		return fmt.Errorf("cannot pin empty org/pubkey")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.keys[org] = pubkey
	return k.saveLocked()
}

// CheckOrPin applies TOFU semantics for org's publisher key:
//   - new org        -> pin and return "pinned"
//   - same key       -> return "matched"
//   - different key  -> hard error (possible key-swap / MITM)
func (k *Keyring) CheckOrPin(org, pubkey string) (string, error) {
	if org == "" || pubkey == "" {
		// Nothing trustworthy to pin against (e.g. magnet-only source).
		return KeyStatusMatched, nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	pinned, ok := k.keys[org]
	if !ok {
		k.keys[org] = pubkey
		if err := k.saveLocked(); err != nil {
			delete(k.keys, org)
			return "", err
		}
		return KeyStatusPinned, nil
	}
	if pinned == pubkey {
		return KeyStatusMatched, nil
	}
	return "", fmt.Errorf(
		"PUBLISHER KEY MISMATCH for %q: keyring has %s but manifest is signed with %s\n"+
			"  This may indicate a key-swap / man-in-the-middle attack on the distribution index.\n"+
			"  Verify the new key with the publisher out-of-band, then:\n"+
			"    - re-run with --allow-key-change to accept the new key intentionally, or\n"+
			"    - re-run with --trusted-pubkey %s to pin it explicitly for this run",
		org, pinned, pubkey, pubkey)
}

// OrgFromModelID extracts the "org" half of a "org/repo" model identifier.
func OrgFromModelID(modelID string) string {
	for i := 0; i < len(modelID); i++ {
		if modelID[i] == '/' {
			return modelID[:i]
		}
	}
	return modelID
}

// Revoke removes a pinned publisher key for org from the keyring.
func (k *Keyring) Revoke(org string) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.keys[org]; !ok {
		return false, nil
	}
	delete(k.keys, org)
	if err := k.saveLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// Snapshot returns a copy of all pinned org -> pubkey entries.
func (k *Keyring) Snapshot() map[string]string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make(map[string]string, len(k.keys))
	for org, key := range k.keys {
		out[org] = key
	}
	return out
}

// Orgs lists all pinned orgs (for `keyring list`).
func (k *Keyring) Orgs() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]string, 0, len(k.keys))
	for org := range k.keys {
		out = append(out, org)
	}
	sort.Strings(out)
	return out
}