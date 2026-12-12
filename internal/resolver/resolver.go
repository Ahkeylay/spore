package resolver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"llama-p2p/internal/manifest"
)

type Options struct {
	IndexURL      string // e.g. raw GitHub/Git mirror URL or local directory containing manifests/
	OpenFaceAPI   string // optional fallback (e.g. https://openface.co or local catalog.jsonl)
	TrustedPubKey string // optional pinned base64 Ed25519 pubkey
}

type Resolved struct {
	Spec     *torrent.TorrentSpec
	Manifest *manifest.SignedManifest
	Source   string
	WebSeeds []string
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

	// 3. Static Git/HTTP GGUF manifest index (e.g. <IndexURL>/manifests/<org>/<repo>.manifest.json)
	if opts.IndexURL != "" {
		if res, err := tryStaticIndex(target, opts); err == nil {
			return res, nil
		}
	}

	// 4. Optional OpenFace catalog.jsonl fallback (remote URL or local snapshot file)
	if opts.OpenFaceAPI != "" {
		res, err := resolveOpenFace(target, opts.OpenFaceAPI)
		if err == nil {
			return res, nil
		}
		return nil, fmt.Errorf("not found in static index or OpenFace fallback: %w", err)
	}

	return nil, fmt.Errorf("could not resolve target %q (provide a .manifest.json, .torrent, magnet:?, --index, or --openface)", target)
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
	return &Resolved{Spec: spec, Source: "local-torrent"}, nil
}

func resolvedFromManifest(m *manifest.SignedManifest, trustedPubKey string, source string) (*Resolved, error) {
	if err := manifest.Verify(m, trustedPubKey); err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "[llama-p2p] Ed25519 signature verified (model=%s pubkey=%.12s...)\n",
		m.Payload.ModelID, m.PubKeyEd25519)

	// Prefer direct .torrent blob if published alongside manifest (instant metadata + piece layers)
	if m.Payload.TorrentURL != "" {
		if b, err := httpGet(m.Payload.TorrentURL); err == nil {
			if mi, err := metainfo.Load(bytes.NewReader(b)); err == nil {
				if spec, err := torrent.TorrentSpecFromMetaInfoErr(mi); err == nil {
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

func tryStaticIndex(repoID string, opts Options) (*Resolved, error) {
	cleanID := strings.Trim(repoID, "/")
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
		return applySiblingTorrent(full, res), nil
	}

	// Support remote static HTTP/Git raw index
	url := strings.TrimRight(opts.IndexURL, "/") + "/manifests/" + cleanID + ".manifest.json"
	b, err := httpGet(url)
	if err != nil {
		return nil, err
	}
	m, err := manifest.ParseBytes(b)
	if err != nil {
		return nil, err
	}
	return resolvedFromManifest(m, opts.TrustedPubKey, "remote-index")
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
// Ed25519 trust and SHA-256 checks; only the wire spec is swapped.
func applySiblingTorrent(manifestPath string, res *Resolved) *Resolved {
	ext := strings.ToLower(filepath.Ext(manifestPath))
	if ext != ".json" {
		return res
	}
	base := strings.TrimSuffix(manifestPath, filepath.Ext(manifestPath))
	if strings.HasSuffix(strings.ToLower(base), ".manifest") {
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	sib := base + ".torrent"
	if st, err := os.Stat(sib); err != nil || st.IsDir() {
		return res
	}
	if sres, err := loadLocalTorrent(sib); err == nil {
		res.Spec = sres.Spec
		if len(res.WebSeeds) == 0 {
			res.WebSeeds = sres.WebSeeds
		}
		res.Source = res.Source + "+sibling-torrent"
		fmt.Fprintf(os.Stderr, "[llama-p2p] using sibling torrent for instant metadata: %s\n", sib)
	}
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