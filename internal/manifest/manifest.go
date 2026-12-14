package manifest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"spore/internal/gguf"
)

const (
	SchemaV1       = "spore/manifest/v1"
	LegacySchemaV1 = "llama-p2p/manifest/v1"
)

type FileRecord struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	Quant      string `json:"quant"`
	ShardIndex int    `json:"shard_index"`
	ShardCount int    `json:"shard_count"`
	IsMMProj   bool   `json:"is_mmproj,omitempty"`
	// IsDoc marks non-GGUF release docs (README.md, *.pdf, config.json) shipped
	// alongside the model. Doc files are never part of quant selection and are
	// excluded from quant summaries.
	IsDoc bool `json:"is_doc,omitempty"`
}

// IsReleaseDoc reports whether relPath is a release documentation file
// (README.md, PDF, or config.json) rather than a GGUF weight shard.
func IsReleaseDoc(relPath string) bool {
	base := strings.ToLower(path.Base(filepath.ToSlash(relPath)))
	switch {
	case base == "readme.md":
		return true
	case strings.HasSuffix(base, ".pdf"):
		return true
	case base == "config.json":
		return true
	}
	return false
}

type QuantSummary struct {
	Quant        string   `json:"quant"`
	Files        []string `json:"files"`
	TotalBytes   int64    `json:"total_bytes"`
	ApproxVRAMGB float64  `json:"approx_vram_gb"`
}

type Payload struct {
	Schema      string         `json:"schema"`
	ModelID     string         `json:"model_id"`
	CreatedAt   string         `json:"created_at"`
	InfoHashV1  string         `json:"infohash_v1"`
	InfoHashV2  string         `json:"infohash_v2"`
	PieceLength int64          `json:"piece_length"`
	Magnet      string         `json:"magnet"`
	TorrentURL  string         `json:"torrent_url,omitempty"`
	WebSeeds    []string       `json:"webseeds,omitempty"`
	Trackers    []string       `json:"trackers,omitempty"`
	Files       []FileRecord   `json:"files"`
	Quants      []QuantSummary `json:"quants"`
	MMProjFiles []string       `json:"mmproj_files,omitempty"`
}

// Attestation is an independent third-party Ed25519 co-signature over a
// manifest's canonical payload (e.g. a security auditor or community verifier
// attesting that weights match upstream safetensors and passed GGUF safety scans).
type Attestation struct {
	Auditor       string `json:"auditor"`
	Statement     string `json:"statement"`
	CreatedAt     string `json:"created_at"`
	PubKeyEd25519 string `json:"pubkey_ed25519"`
	Signature     string `json:"signature"`
}

type SignedManifest struct {
	Payload       Payload       `json:"payload"`
	Publisher     string        `json:"publisher,omitempty"`
	PubKeyEd25519 string        `json:"pubkey_ed25519"`
	Signature     string        `json:"signature"`
	Attestations  []Attestation `json:"attestations,omitempty"`
}

func GenerateKeypair(privOutPath string) (string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", err
	}
	block := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	})
	if err := os.WriteFile(privOutPath, block, 0o600); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pub), nil
}

func BuildQuantSummaries(files []FileRecord) ([]QuantSummary, []string) {
	groups := make(map[string][]FileRecord)
	var mmprojs []string

	for _, f := range files {
		if f.IsDoc {
			continue // release docs never participate in quant summaries
		}
		if f.IsMMProj {
			mmprojs = append(mmprojs, f.Path)
			continue
		}
		groups[f.Quant] = append(groups[f.Quant], f)
	}
	sort.Strings(mmprojs)

	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var summaries []QuantSummary
	for _, k := range keys {
		recs := groups[k]
		sort.Slice(recs, func(i, j int) bool {
			if recs[i].ShardIndex != recs[j].ShardIndex {
				return recs[i].ShardIndex < recs[j].ShardIndex
			}
			return recs[i].Path < recs[j].Path
		})
		var paths []string
		var total int64
		for _, r := range recs {
			paths = append(paths, r.Path)
			total += r.Size
		}
		// Weights + ~15% KV/runtime overhead estimate
		vram := math.Round((float64(total)/(1024*1024*1024))*1.15*10) / 10
		summaries = append(summaries, QuantSummary{
			Quant:        k,
			Files:        paths,
			TotalBytes:   total,
			ApproxVRAMGB: vram,
		})
	}
	return summaries, mmprojs
}

// canonicalJSON produces deterministic, whitespace-free JSON with sorted keys.
func canonicalJSON(p Payload) ([]byte, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var normalized any
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return nil, err
	}
	return json.Marshal(normalized)
}

// LoadPrivateKey loads an Ed25519 PKCS#8 private key from a PEM file.
func LoadPrivateKey(privPEMPath string) (ed25519.PrivateKey, error) {
	pemBytes, err := os.ReadFile(privPEMPath)
	if err != nil {
		return nil, fmt.Errorf("read private key: %w", err)
	}
	blk, _ := pem.Decode(pemBytes)
	if blk == nil {
		return nil, errors.New("invalid PEM private key")
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS8 key: %w", err)
	}
	priv, ok := keyAny.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("key is not Ed25519")
	}
	return priv, nil
}

func Sign(p Payload, privPEMPath string, publisher string) (*SignedManifest, error) {
	if p.Schema == "" {
		p.Schema = SchemaV1
	}
	if p.CreatedAt == "" {
		p.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}

	priv, err := LoadPrivateKey(privPEMPath)
	if err != nil {
		return nil, err
	}

	msg, err := canonicalJSON(p)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, msg)
	pub := priv.Public().(ed25519.PublicKey)

	return &SignedManifest{
		Payload:       p,
		Publisher:     publisher,
		PubKeyEd25519: base64.StdEncoding.EncodeToString(pub),
		Signature:     base64.StdEncoding.EncodeToString(sig),
	}, nil
}

func attestationSigningMessage(p Payload, auditor, statement, createdAt string) ([]byte, error) {
	payloadBytes, err := canonicalJSON(p)
	if err != nil {
		return nil, err
	}
	envelope := map[string]any{
		"kind":       "spore/attestation/v1",
		"auditor":    auditor,
		"statement":  statement,
		"created_at": createdAt,
		"payload":    json.RawMessage(payloadBytes),
	}
	return json.Marshal(envelope)
}

// AddAttestation cryptographically co-signs an already-verified SignedManifest
// with an independent auditor's Ed25519 key and appends the attestation.
func AddAttestation(m *SignedManifest, privPEMPath, auditor, statement string) (*Attestation, error) {
	if err := Verify(m, ""); err != nil {
		return nil, fmt.Errorf("refusing to attest invalid manifest: %w", err)
	}
	auditor = strings.TrimSpace(auditor)
	statement = strings.TrimSpace(statement)
	if auditor == "" {
		return nil, errors.New("auditor name is required")
	}
	if statement == "" {
		statement = "weights verified; GGUF safety scan clean"
	}
	priv, err := LoadPrivateKey(privPEMPath)
	if err != nil {
		return nil, err
	}
	createdAt := time.Now().UTC().Format(time.RFC3339)
	msg, err := attestationSigningMessage(m.Payload, auditor, statement, createdAt)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, msg)
	pub := priv.Public().(ed25519.PublicKey)
	att := Attestation{
		Auditor:       auditor,
		Statement:     statement,
		CreatedAt:     createdAt,
		PubKeyEd25519: base64.StdEncoding.EncodeToString(pub),
		Signature:     base64.StdEncoding.EncodeToString(sig),
	}
	m.Attestations = append(m.Attestations, att)
	return &att, nil
}

// VerifyAttestations checks every co-signature attached to m, returning the
// verified attestations and the count of any invalid/tampered ones.
func VerifyAttestations(m *SignedManifest) (valid []Attestation, invalidCount int) {
	if m == nil {
		return nil, 0
	}
	for _, att := range m.Attestations {
		pubBytes, err := base64.StdEncoding.DecodeString(att.PubKeyEd25519)
		if err != nil || len(pubBytes) != ed25519.PublicKeySize {
			invalidCount++
			continue
		}
		sigBytes, err := base64.StdEncoding.DecodeString(att.Signature)
		if err != nil || len(sigBytes) != ed25519.SignatureSize {
			invalidCount++
			continue
		}
		msg, err := attestationSigningMessage(m.Payload, att.Auditor, att.Statement, att.CreatedAt)
		if err != nil {
			invalidCount++
			continue
		}
		if ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
			valid = append(valid, att)
		} else {
			invalidCount++
		}
	}
	return valid, invalidCount
}

func Verify(m *SignedManifest, pinnedPubKeyB64 string) error {
	if m == nil {
		return errors.New("nil manifest")
	}
	if m.Payload.Schema != SchemaV1 && m.Payload.Schema != LegacySchemaV1 {
		return fmt.Errorf("unsupported manifest schema %q", m.Payload.Schema)
	}
	if pinnedPubKeyB64 != "" && m.PubKeyEd25519 != pinnedPubKeyB64 {
		return fmt.Errorf("manifest pubkey %s does not match trusted pubkey %s", m.PubKeyEd25519, pinnedPubKeyB64)
	}

	pubBytes, err := base64.StdEncoding.DecodeString(m.PubKeyEd25519)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return errors.New("invalid Ed25519 public key")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errors.New("invalid Ed25519 signature")
	}

	msg, err := canonicalJSON(m.Payload)
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
		return errors.New("Ed25519 signature verification FAILED (manifest tampered)")
	}
	return nil
}

func (m *SignedManifest) ExpectedSHA256(relPath string) (string, bool) {
	for _, f := range m.Payload.Files {
		if f.Path == relPath {
			return f.SHA256, true
		}
	}
	return "", false
}

func (m *SignedManifest) FileEntries() []gguf.FileEntry {
	out := make([]gguf.FileEntry, 0, len(m.Payload.Files))
	for _, f := range m.Payload.Files {
		out = append(out, gguf.FileEntry{Path: f.Path, Size: f.Size})
	}
	return out
}

func LoadFile(path string) (*SignedManifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseBytes(b)
}

func ParseBytes(b []byte) (*SignedManifest, error) {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	var m SignedManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func SaveFile(path string, m *SignedManifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}