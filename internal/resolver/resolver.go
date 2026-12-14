package resolver

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"spore/internal/manifest"
)

// VerificationError marks a cryptographic or trust verification failure that
// must never be silently downgraded to an unauthenticated fallback source.
type VerificationError struct {
	Err error
}

func (e *VerificationError) Error() string { return e.Err.Error() }
func (e *VerificationError) Unwrap() error { return e.Err }

type Options struct {
	IndexURL      string // comma-separated static Git/HTTP mirror URLs or local dirs (tried in order)
	OpenFaceAPI   string // optional fallback (e.g. https://openface.co or local catalog.jsonl)
	TrustedPubKey string // optional pinned base64 Ed25519 pubkey
}

// SplitIndexMirrors parses a comma-separated list of static index mirrors
// (HTTP/HTTPS URLs, IPFS gateways, Codeberg/GitHub raw URLs, or local dirs)
// into a deduplicated, ordered slice.
func SplitIndexMirrors(raw string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

type Resolved struct {
	Spec        *torrent.TorrentSpec
	Manifest    *manifest.SignedManifest
	Source      string
	WebSeeds    []string
	DirectPeers []string // e.g. LAN sender peer auto-discovered from `spore share`
}

var httpClient = &http.Client{Timeout: 45 * time.Second}

func Resolve(target string, opts Options) (*Resolved, error) {
	// 1. Direct magnet URI
	if strings.HasPrefix(target, "magnet:?") {
		spec, err := torrent.TorrentSpecFromMagnetUri(target)
		if err != nil {
			return nil, fmt.Errorf("parse magnet: %w", err)
		}
		return &Resolved{Spec: spec, Source: "magnet"}, nil
	}

	// 1b. Direct HTTP(S) target: `spore share` URL, .manifest.json URL, or .torrent URL
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		return resolveHTTPTarget(target, opts)
	}

	// 2. Local file (.torrent or .manifest.json)
	if st, err := os.Stat(target); err == nil && !st.IsDir() {
		lower := strings.ToLower(target)
		if strings.HasSuffix(lower, ".torrent") {
			return loadLocalTorrent(target)
		}
		if strings.HasSuffix(lower, ".json") {
			m, err := manifest.LoadFile(target)
			if err != nil {
				return nil, err
			}
			res, err := resolvedFromManifest(m, opts.TrustedPubKey, "local-manifest")
			if err != nil {
				return nil, err
			}
			return applySiblingTorrent(target, res), nil
		}
	}

	// 3. Static Git/HTTP/local GGUF manifest index cascade (supports multi-mirror fallback).
	// If any mirror is blocked, 404, 451, or offline, Spore seamlessly tries the next mirror.
	// A cryptographic VerificationError ALWAYS hard-aborts and never fails over.
	var indexErr error
	if mirrors := SplitIndexMirrors(opts.IndexURL); len(mirrors) > 0 {
		var errs []string
		for _, mirror := range mirrors {
			mOpts := opts
			mOpts.IndexURL = mirror
			res, err := tryStaticIndex(target, mOpts)
			if err == nil {
				return res, nil
			}
			// Never downgrade or bypass a cryptographic verification failure.
			var verErr *VerificationError
			if errors.As(err, &verErr) {
				return nil, err
			}
			errs = append(errs, fmt.Sprintf("%s (%v)", mirror, err))
		}
		indexErr = errors.New(strings.Join(errs, "; "))
	}

	// 4. Optional OpenFace catalog.jsonl fallback (remote URL or local snapshot file)
	if opts.OpenFaceAPI != "" {
		res, err := resolveOpenFace(target, opts.OpenFaceAPI)
		if err == nil {
			return res, nil
		}
		if indexErr != nil {
			return nil, fmt.Errorf("not found in static index (%v) or OpenFace fallback (%w)", indexErr, err)
		}
		return nil, fmt.Errorf("not found in OpenFace fallback: %w", err)
	}

	if indexErr != nil {
		return nil, fmt.Errorf("could not resolve target %q from index: %w", target, indexErr)
	}
	return nil, fmt.Errorf("could not resolve target %q (provide a .manifest.json, .torrent, magnet:?, --index, or --openface)", target)
}

// VerifyTorrentMatchesManifest ensures a downloaded or local .torrent's info
// dictionary cryptographically matches the signed manifest's v1/v2 infohashes.
func VerifyTorrentMatchesManifest(mi *metainfo.MetaInfo, m *manifest.SignedManifest) error {
	if mi == nil || len(mi.InfoBytes) == 0 {
		return errors.New("torrent missing info dictionary")
	}
	if m == nil {
		return errors.New("nil manifest")
	}
	checked := 0
	if wantV1 := strings.ToLower(strings.TrimSpace(m.Payload.InfoHashV1)); wantV1 != "" {
		gotV1 := strings.ToLower(mi.HashInfoBytes().HexString())
		if gotV1 != wantV1 {
			return fmt.Errorf("torrent v1 infohash mismatch: got %s, manifest expects %s", gotV1, wantV1)
		}
		checked++
	}
	if wantV2 := strings.ToLower(strings.TrimSpace(m.Payload.InfoHashV2)); wantV2 != "" {
		sum := sha256.Sum256(mi.InfoBytes)
		gotV2 := hex.EncodeToString(sum[:])
		if gotV2 != wantV2 {
			return fmt.Errorf("torrent v2 infohash mismatch: got %s, manifest expects %s", gotV2, wantV2)
		}
		checked++
	}
	if checked == 0 {
		return errors.New("manifest has no v1 or v2 infohash to verify against")
	}
	return nil
}

func loadLocalTorrent(path string) (*Resolved, error) {
	mi, err := metainfo.LoadFromFile(path)
	if err != nil {
		return nil, fmt.Errorf("load torrent: %w", err)
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return nil, fmt.Errorf("parse torrent: %w", err)
	}
	return &Resolved{Spec: spec, Source: "local-torrent", WebSeeds: spec.Webseeds}, nil
}

func resolvedFromManifest(m *manifest.SignedManifest, trustedPubKey string, source string) (*Resolved, error) {
	if err := manifest.Verify(m, trustedPubKey); err != nil {
		return nil, &VerificationError{Err: err}
	}
	fmt.Fprintf(os.Stderr, "[spore] Ed25519 signature verified (model=%s pubkey=%.12s...)\n",
		m.Payload.ModelID, m.PubKeyEd25519)

	// Prefer direct .torrent blob if published alongside manifest (instant metadata + piece layers),
	// strictly verifying its infohash against the signed manifest.
	if m.Payload.TorrentURL != "" {
		if b, err := httpGet(m.Payload.TorrentURL); err == nil {
			if mi, err := metainfo.Load(bytes.NewReader(b)); err == nil {
				if verr := VerifyTorrentMatchesManifest(mi, m); verr != nil {
					fmt.Fprintf(os.Stderr, "[spore] WARNING: ignoring torrent_url %s (%v)\n", m.Payload.TorrentURL, verr)
				} else if spec, err := torrent.TorrentSpecFromMetaInfoErr(mi); err == nil {
					return &Resolved{
						Spec:     spec,
						Manifest: m,
						Source:   source + "+torrent",
						WebSeeds: m.Payload.WebSeeds,
					}, nil
				}
			}
		}
	}

	spec, err := torrent.TorrentSpecFromMagnetUri(m.Payload.Magnet)
	if err != nil {
		return nil, fmt.Errorf("invalid magnet in manifest: %w", err)
	}
	return &Resolved{
		Spec:     spec,
		Manifest: m,
		Source:   source,
		WebSeeds: m.Payload.WebSeeds,
	}, nil
}

func validateRepoID(repoID string) (string, error) {
	cleanID := strings.Trim(strings.TrimSpace(repoID), "/")
	if cleanID == "" || strings.Contains(cleanID, "\\") {
		return "", fmt.Errorf("invalid model id %q", repoID)
	}
	for _, seg := range strings.Split(cleanID, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid path segment in model id %q", repoID)
		}
	}
	return cleanID, nil
}

func tryStaticIndex(repoID string, opts Options) (*Resolved, error) {
	cleanID, err := validateRepoID(repoID)
	if err != nil {
		return nil, err
	}
	rel := filepath.Join("manifests", filepath.FromSlash(cleanID)+".manifest.json")

	// Support local cloned Git index folder
	if st, err := os.Stat(opts.IndexURL); err == nil && st.IsDir() {
		full := filepath.Join(opts.IndexURL, rel)
		m, err := manifest.LoadFile(full)
		if err != nil {
			return nil, err
		}
		res, err := resolvedFromManifest(m, opts.TrustedPubKey, "local-index")
		if err != nil {
			return nil, err
		}
		res = applySiblingTorrent(full, res)
		if len(res.Spec.InfoBytes) == 0 {
			indexTorrent := filepath.Join(opts.IndexURL, "torrents", filepath.FromSlash(cleanID)+".torrent")
			res = applyVerifiedLocalTorrent(indexTorrent, res)
		}
		return res, nil
	}

	// Support remote static HTTP/Git raw index
	base := strings.TrimRight(opts.IndexURL, "/")
	url := base + "/manifests/" + cleanID + ".manifest.json"
	b, err := httpGet(url)
	if err != nil {
		return nil, err
	}
	m, err := manifest.ParseBytes(b)
	if err != nil {
		return nil, err
	}
	res, err := resolvedFromManifest(m, opts.TrustedPubKey, "remote-index")
	if err != nil {
		return nil, err
	}
	// If the manifest did not include a working torrent_url, probe the index's
	// sibling torrents/<org>/<repo>.torrent mirror and verify its infohash.
	if len(res.Spec.InfoBytes) == 0 {
		tURL := base + "/torrents/" + cleanID + ".torrent"
		if tb, terr := httpGet(tURL); terr == nil {
			if mi, merr := metainfo.Load(bytes.NewReader(tb)); merr == nil {
				if verr := VerifyTorrentMatchesManifest(mi, m); verr != nil {
					fmt.Fprintf(os.Stderr, "[spore] WARNING: ignoring index torrent %s (%v)\n", tURL, verr)
				} else if spec, serr := torrent.TorrentSpecFromMetaInfoErr(mi); serr == nil {
					res.Spec = spec
					res.Source = res.Source + "+index-torrent"
				}
			}
		}
	}
	return res, nil
}

func resolveOpenFace(repoID string, apiOrFile string) (*Resolved, error) {
	var r io.ReadCloser
	base := strings.TrimRight(apiOrFile, "/")

	if st, err := os.Stat(apiOrFile); err == nil && !st.IsDir() {
		f, err := os.Open(apiOrFile)
		if err != nil {
			return nil, err
		}
		r = f
		base = "https://openface.co"
	} else {
		url := base + "/api/v1/snapshot/catalog.jsonl"
		resp, err := httpClient.Get(url)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
		}
		r = resp.Body
	}
	defer r.Close()

	want := strings.ToLower(strings.TrimSpace(repoID))
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}
		id := firstString(obj, "repo_id", "repo", "id")
		if strings.ToLower(id) != want {
			continue
		}

		var webSeeds []string
		if arr, ok := obj["webseeds"].([]any); ok {
			for _, v := range arr {
				if s, ok := v.(string); ok {
					webSeeds = append(webSeeds, s)
				}
			}
		}

		if tURL := firstString(obj, "torrent_url"); tURL != "" {
			if strings.HasPrefix(tURL, "/") {
				tURL = base + tURL
			}
			if b, err := httpGet(tURL); err == nil {
				if mi, err := metainfo.Load(bytes.NewReader(b)); err == nil {
					if spec, err := torrent.TorrentSpecFromMetaInfoErr(mi); err == nil {
						return &Resolved{Spec: spec, Source: "openface+torrent", WebSeeds: webSeeds}, nil
					}
				}
			}
		}

		magnet := firstString(obj, "magnet")
		if magnet == "" {
			if ih2 := firstString(obj, "infohash_v2"); ih2 != "" {
				magnet = "magnet:?xt=urn:btmh:1220" + ih2
			}
		}
		if magnet != "" {
			spec, err := torrent.TorrentSpecFromMagnetUri(magnet)
			if err != nil {
				return nil, err
			}
			return &Resolved{Spec: spec, Source: "openface", WebSeeds: webSeeds}, nil
		}
	}

	return nil, fmt.Errorf("repo %q not found in OpenFace catalog", repoID)
}

// applySiblingTorrent upgrades a manifest-resolved spec with a locally co-located
// .torrent file (e.g. <name>.manifest.json -> <name>.torrent). A .torrent carries
// full piece metadata, so this eliminates the GotInfo() DHT stall for magnet-only
// manifests even with zero online peers. The manifest stays authoritative for
// Ed25519 trust, infohash binding, and SHA-256 checks; mismatched torrents are rejected.
func applySiblingTorrent(manifestPath string, res *Resolved) *Resolved {
	ext := strings.ToLower(filepath.Ext(manifestPath))
	if ext != ".json" {
		return res
	}
	base := strings.TrimSuffix(manifestPath, filepath.Ext(manifestPath))
	if strings.HasSuffix(strings.ToLower(base), ".manifest") {
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return applyVerifiedLocalTorrent(base+".torrent", res)
}

func applyVerifiedLocalTorrent(torrentPath string, res *Resolved) *Resolved {
	if st, err := os.Stat(torrentPath); err != nil || st.IsDir() {
		return res
	}
	mi, err := metainfo.LoadFromFile(torrentPath)
	if err != nil {
		return res
	}
	if res.Manifest != nil {
		if verr := VerifyTorrentMatchesManifest(mi, res.Manifest); verr != nil {
			fmt.Fprintf(os.Stderr, "[spore] WARNING: ignoring local torrent %s (%v)\n", torrentPath, verr)
			return res
		}
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return res
	}
	res.Spec = spec
	if len(res.WebSeeds) == 0 {
		res.WebSeeds = spec.Webseeds
	}
	res.Source = res.Source + "+sibling-torrent"
	fmt.Fprintf(os.Stderr, "[spore] using verified local torrent for instant metadata: %s\n", torrentPath)
	return res
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func httpGet(url string) ([]byte, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, url)
	}
	return io.ReadAll(resp.Body)
}

// ShareDescriptor is served at /share.json by `spore share` for zero-config
// 1-command LAN/direct handoff.
type ShareDescriptor struct {
	Schema      string `json:"schema"`
	ModelID     string `json:"model_id"`
	ManifestURL string `json:"manifest_url"`
	TorrentURL  string `json:"torrent_url"`
	PeerPort    int    `json:"peer_port"`
	LANOnly     bool   `json:"lan_only"`
}

func resolveHTTPTarget(rawURL string, opts Options) (*Resolved, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	lowerPath := strings.ToLower(u.Path)

	// Direct .torrent URL
	if strings.HasSuffix(lowerPath, ".torrent") {
		b, err := httpGet(rawURL)
		if err != nil {
			return nil, err
		}
		mi, err := metainfo.Load(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("parse torrent: %w", err)
		}
		spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
		if err != nil {
			return nil, fmt.Errorf("parse torrent spec: %w", err)
		}
		return &Resolved{Spec: spec, Source: "http-torrent", WebSeeds: spec.Webseeds}, nil
	}

	// Direct .manifest.json / .json URL (excluding /share.json)
	if strings.HasSuffix(lowerPath, ".json") && !strings.HasSuffix(lowerPath, "/share.json") {
		b, err := httpGet(rawURL)
		if err != nil {
			return nil, err
		}
		m, err := manifest.ParseBytes(b)
		if err != nil {
			return nil, err
		}
		return resolvedFromManifest(m, opts.TrustedPubKey, "http-manifest")
	}

	// Otherwise treat as a `spore share` handoff endpoint (e.g. http://192.168.1.42:7881)
	base := strings.TrimRight(rawURL, "/")
	if strings.HasSuffix(strings.ToLower(base), "/share.json") {
		base = base[:len(base)-len("/share.json")]
	}
	sb, err := httpGet(base + "/share.json")
	if err != nil {
		return nil, fmt.Errorf("connect to share URL %s: %w", rawURL, err)
	}
	var desc ShareDescriptor
	if err := json.Unmarshal(sb, &desc); err != nil {
		return nil, fmt.Errorf("parse share descriptor: %w", err)
	}

	mURL := resolveRelativeShareURL(base, desc.ManifestURL, "/manifest.json")
	mb, err := httpGet(mURL)
	if err != nil {
		return nil, fmt.Errorf("fetch shared manifest: %w", err)
	}
	m, err := manifest.ParseBytes(mb)
	if err != nil {
		return nil, err
	}
	res, err := resolvedFromManifest(m, opts.TrustedPubKey, "share")
	if err != nil {
		return nil, err
	}

	tURL := resolveRelativeShareURL(base, desc.TorrentURL, "/model.torrent")
	if tb, terr := httpGet(tURL); terr == nil {
		if mi, merr := metainfo.Load(bytes.NewReader(tb)); merr == nil {
			if verr := VerifyTorrentMatchesManifest(mi, m); verr != nil {
				return nil, &VerificationError{Err: fmt.Errorf("shared torrent failed infohash verification: %w", verr)}
			}
			if spec, serr := torrent.TorrentSpecFromMetaInfoErr(mi); serr == nil {
				res.Spec = spec
				res.Source = "share+torrent"
			}
		}
	}

	if desc.PeerPort > 0 && u.Hostname() != "" {
		res.DirectPeers = append(res.DirectPeers, net.JoinHostPort(u.Hostname(), strconv.Itoa(desc.PeerPort)))
	}
	// If served via a remote `spore relay` (/s/<token>), attach the relay's
	// /files/ byte-range endpoint as a BEP-19 WebSeed so receivers behind NAT
	// pull seamlessly even when direct TCP peer-to-peer is blocked.
	if desc.PeerPort == 0 && strings.Contains(base, "/s/") {
		res.WebSeeds = append(res.WebSeeds, base+"/files/")
	}
	return res, nil
}

func resolveRelativeShareURL(base, rel, fallback string) string {
	if rel == "" {
		rel = fallback
	}
	if strings.HasPrefix(rel, "http://") || strings.HasPrefix(rel, "https://") {
		return rel
	}
	return base + "/" + strings.TrimLeft(rel, "/")
}