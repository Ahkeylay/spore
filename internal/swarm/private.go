package swarm

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const InvitePrefix = "spore-invite://"

// PrivateSwarm stores a team's private distribution profile at
// ~/.spore/swarms/<name>.json. Invite tokens omit PrivateKeyPath so members
// receive only the trusted org Ed25519 pubkey + private network settings.
type PrivateSwarm struct {
	Schema         string `json:"schema"`
	Name           string `json:"name"`
	Org            string `json:"org"`
	PubKeyEd25519  string `json:"pubkey_ed25519"`
	PubKeyMLDSA65  string `json:"pubkey_mldsa65,omitempty"`
	PSK            string `json:"psk"`
	IndexURL       string `json:"index_url,omitempty"`
	TrackerURL     string `json:"tracker_url,omitempty"`
	RelayURL       string `json:"relay_url,omitempty"`
	LANOnly        bool   `json:"lan_only"`
	CreatedAt      string `json:"created_at,omitempty"`
	PrivateKeyPath string `json:"private_key_path,omitempty"` // local publisher only, never encoded in invites
}

// SwarmsDir returns ~/.spore/swarms.
func SwarmsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".spore", "swarms"), nil
}

// ValidateSwarmName ensures swarm names are safe filenames.
func ValidateSwarmName(name string) error {
	n := strings.TrimSpace(name)
	if n == "" || strings.ContainsAny(n, `/\:*?"<>| `) || strings.Contains(n, "..") {
		return fmt.Errorf("invalid swarm name %q (use letters, digits, '-' or '_')", name)
	}
	return nil
}

// GeneratePSK creates a random 32-byte hex pre-shared swarm key.
func GeneratePSK() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// EncodeInvite serializes the member-safe subset of a PrivateSwarm into a
// copy-pasteable `spore-invite://...` token.
func (s PrivateSwarm) EncodeInvite() (string, error) {
	safe := s
	safe.PrivateKeyPath = ""
	if safe.Schema == "" {
		safe.Schema = "spore/swarm/v1"
	}
	b, err := json.Marshal(safe)
	if err != nil {
		return "", err
	}
	return InvitePrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeInvite parses a `spore-invite://...` token.
func DecodeInvite(token string) (*PrivateSwarm, error) {
	t := strings.TrimSpace(token)
	if !strings.HasPrefix(t, InvitePrefix) {
		return nil, fmt.Errorf("invite must start with %s", InvitePrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(t, InvitePrefix))
	if err != nil {
		return nil, fmt.Errorf("decode invite: %w", err)
	}
	var s PrivateSwarm
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("parse invite: %w", err)
	}
	if err := ValidateSwarmName(s.Name); err != nil {
		return nil, err
	}
	if s.PubKeyEd25519 == "" {
		return nil, errors.New("invite missing pubkey_ed25519")
	}
	s.PrivateKeyPath = ""
	return &s, nil
}

// SavePrivateSwarm writes a PrivateSwarm profile to dir/<name>.json.
func SavePrivateSwarm(dir string, s *PrivateSwarm) error {
	if err := ValidateSwarmName(s.Name); err != nil {
		return err
	}
	if s.Schema == "" {
		s.Schema = "spore/swarm/v1"
	}
	if s.CreatedAt == "" {
		s.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, s.Name+".json"), b, 0o600)
}

// LoadPrivateSwarm reads a PrivateSwarm profile from dir/<name>.json.
func LoadPrivateSwarm(dir, name string) (*PrivateSwarm, error) {
	if err := ValidateSwarmName(name); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		return nil, err
	}
	var s PrivateSwarm
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// ListPrivateSwarms returns all saved PrivateSwarm profiles in dir.
func ListPrivateSwarms(dir string) ([]*PrivateSwarm, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []*PrivateSwarm
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		if s, err := LoadPrivateSwarm(dir, name); err == nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
