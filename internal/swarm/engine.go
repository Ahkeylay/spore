package swarm

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"golang.org/x/time/rate"

	"spore/internal/gguf"
	"spore/internal/hw"
	"spore/internal/manifest"
	"spore/internal/ui"
)

type Config struct {
	SaveDir          string
	ListenPort       int
	AutoPortFallback bool // if true and ListenPort is busy, fall back to an ephemeral port (0)
	MaxUploadKBps    int  // 0 = unlimited
	Seed             bool
	NoUpload         bool // disable all uploading (even during download)
	LANOnly          bool // disable DHT, public trackers, WebSeeds & UPnP; use BEP-14 LAN multicast + explicit --peer only
}

type Engine struct {
	client  *torrent.Client
	saveDir string
	seed    bool
	lsd     *lsdService
}

type PullResult struct {
	Torrent          *torrent.Torrent
	Selection        gguf.Selection
	LocalPrimaryPath string
	LocalMMProjPath  string
	LocalFiles       map[string]string // manifest/torrent rel path -> local disk path
}

// SessionStats captures transfer stats collected across one session.
type SessionStats struct {
	UploadedBytes   int64
	DownloadedBytes int64
	PeakPeers       int
}

// DefaultICEServers provides public STUN servers so WebRTC/WebTorrent peers
// behind home NAT routers can gather server-reflexive candidates and punch
// straight through NAT without requiring manual port forwarding.
var DefaultICEServers = []torrent.ICEServer{
	{URLs: []string{
		"stun:stun.l.google.com:19302",
		"stun:stun1.l.google.com:19302",
		"stun:stun.cloudflare.com:3478",
	}},
}

func newTorrentClientConfig(cfg Config, listenPort int) *torrent.ClientConfig {
	tcfg := torrent.NewDefaultClientConfig()
	tcfg.DataDir = cfg.SaveDir
	tcfg.Seed = cfg.Seed
	tcfg.NoUpload = cfg.NoUpload
	tcfg.ListenPort = listenPort
	tcfg.DisablePEX = false
	if os.Getenv("SPORE_DEBUG_TORRENT") == "" {
		tcfg.Slogger = slog.New(slog.DiscardHandler)
	}
	if cfg.LANOnly {
		tcfg.NoDHT = true
		tcfg.DisableTrackers = true
		tcfg.DisableWebseeds = true
		tcfg.DisableWebtorrent = true
		tcfg.NoDefaultPortForwarding = true
	} else {
		tcfg.ICEServerList = DefaultICEServers
	}
	if cfg.MaxUploadKBps > 0 {
		bps := cfg.MaxUploadKBps * 1024
		burst := bps
		if burst < 256*1024 {
			burst = 256 * 1024
		}
		tcfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(bps), burst)
	}
	return tcfg
}

func NewEngine(cfg Config) (*Engine, error) {
	if err := os.MkdirAll(cfg.SaveDir, 0o755); err != nil {
		return nil, err
	}

	port := cfg.ListenPort
	if port < 0 {
		port = 0
	}
	cl, err := torrent.NewClient(newTorrentClientConfig(cfg, port))
	if err != nil && cfg.AutoPortFallback && port > 0 {
		fmt.Fprintf(os.Stderr, "[spore] port %d busy (%v), falling back to an ephemeral port\n", port, err)
		cl, err = torrent.NewClient(newTorrentClientConfig(cfg, 0))
	}
	if err != nil {
		return nil, fmt.Errorf("start torrent engine: %w", err)
	}

	eng := &Engine{
		client:  cl,
		saveDir: cfg.SaveDir,
		seed:    cfg.Seed,
		lsd:     startLSD(cl, cl.LocalPort()),
	}
	if cfg.LANOnly {
		fmt.Fprintf(os.Stderr, "[spore] --lan-only active: DHT/trackers/WebSeeds disabled; BEP-14 LAN multicast active on port %d\n", cl.LocalPort())
	}
	return eng, nil
}

func (e *Engine) Close() {
	if e.lsd != nil {
		e.lsd.Close()
	}
	if e.client != nil {
		e.client.Close()
	}
}

// AnnounceLAN triggers an immediate BEP-14 multicast announce for a torrent.
func (e *Engine) AnnounceLAN(t *torrent.Torrent) {
	if e.lsd != nil && t != nil {
		e.lsd.AnnounceNow(t.InfoHash().HexString())
	}
}

// Client exposes the underlying torrent client for advanced use (e.g. seed-cache
// adding torrents with custom per-torrent storage).
func (e *Engine) Client() *torrent.Client {
	return e.client
}

// AddRawSpec adds a fully-formed TorrentSpec (possibly carrying custom storage)
// and blocks until its info dict is available or ctx is done.
func AddRawSpec(ctx context.Context, cl *torrent.Client, spec *torrent.TorrentSpec) (*torrent.Torrent, error) {
	t, _, err := cl.AddTorrentSpec(spec)
	if err != nil {
		return nil, err
	}
	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return t, nil
}

// RebuildLocalInfo reconstructs the exact hybrid (BEP-52) info dict of a
// manifest's swarm from files already on disk, producing a torrent spec that
// needs no DHT metadata exchange — the point of seed-cache. It reproduces the
// mint byte-for-byte: the same bencode key order, the v2-only fields (meta
// version, file tree, merkle pieces roots), and BEP-47 .pad alignment, so the
// SHA-1 of the info dict equals the manifest's magnet btih.
//
// byName maps lowercase filename -> candidate local files (name/size/path) as
// collected by the seed-cache scan. The caller must have SHA-256 verified each
// matched record before calling; any missing file or size mismatch is an error.
func RebuildLocalInfo(p manifest.Payload, scanRoot string, byName map[string][]LocalFileCandidate) ([]byte, map[string]string, string, error) {
	recs := make([]manifest.FileRecord, len(p.Files))
	copy(recs, p.Files)
	sort.Slice(recs, func(i, j int) bool { return recs[i].Path < recs[j].Path })
	if len(recs) == 0 {
		return nil, nil, "", fmt.Errorf("manifest has no files")
	}

	type part struct {
		abs  string
		size int64
		seg  []string
	}
	var parts []part
	for _, r := range recs {
		name := strings.ToLower(path.Base(filepath.ToSlash(r.Path)))
		var hit *LocalFileCandidate
		for i := range byName[name] {
			if byName[name][i].Size == r.Size {
				hit = &byName[name][i]
				break
			}
		}
		if hit == nil {
			return nil, nil, "", fmt.Errorf("local file for %s (%d bytes) not found under scan root", r.Path, r.Size)
		}
		parts = append(parts, part{
			abs:  hit.Path,
			size: r.Size,
			seg:  strings.Split(filepath.ToSlash(r.Path), "/"),
		})
	}

	pieceLength := p.PieceLength
	if pieceLength <= 0 {
		var total int64
		for _, r := range recs {
			total += r.Size
		}
		pieceLength = ChoosePieceLength(total)
	}
	if pieceLength < bep52BlockSize || (pieceLength&(pieceLength-1)) != 0 {
		return nil, nil, "", fmt.Errorf("piece length %d must be a power of 2 >= %d", pieceLength, bep52BlockSize)
	}

	// BEP-52 merkle machinery — identical constants/helpers to the mint path.
	blocksPerPiece := int(pieceLength / bep52BlockSize)
	pieceDepth := log2Int(blocksPerPiece)
	zeroHashes := buildZeroHashes(32)
	fileTree := make(map[string]any)
	pieceLayers := make(map[string]string)

	v1 := sha1.New()
	var pieces []byte
	var v1BufLen int64
	flush := func() {
		if v1BufLen > 0 {
			pieces = append(pieces, v1.Sum(nil)...)
			v1.Reset()
			v1BufLen = 0
		}
	}
	feed := func(b []byte) {
		for len(b) > 0 {
			rem := pieceLength - v1BufLen
			take := int64(len(b))
			if take > rem {
				take = rem
			}
			v1.Write(b[:take])
			v1BufLen += take
			b = b[take:]
			if v1BufLen == pieceLength {
				flush()
			}
		}
	}
	zero := make([]byte, bep52BlockSize)
	blockBuf := make([]byte, bep52BlockSize)

	var v1Files []map[string]any
	for i, pt := range parts {
		f, err := os.Open(pt.abs)
		if err != nil {
			return nil, nil, "", err
		}
		var read int64
		var pieceRoots [][32]byte
		curBlocks := make([][32]byte, 0, blocksPerPiece)
		for {
			n, rerr := io.ReadFull(f, blockBuf)
			if n > 0 {
				chunk := blockBuf[:n]
				read += int64(n)
				feed(chunk)
				curBlocks = append(curBlocks, sha256.Sum256(chunk))
				if len(curBlocks) == blocksPerPiece {
					pieceRoots = append(pieceRoots, merkleRoot(curBlocks, 0, zeroHashes))
					curBlocks = curBlocks[:0]
				}
			}
			if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
				break
			}
			if rerr != nil {
				f.Close()
				return nil, nil, "", rerr
			}
		}
		f.Close()
		if read != pt.size {
			return nil, nil, "", fmt.Errorf("%s: read %d bytes, expected %d", strings.Join(pt.seg, "/"), read, pt.size)
		}

		var fileRoot [32]byte
		hasRoot := read > 0
		if hasRoot {
			if read < pieceLength {
				fileRoot = merkleRoot(curBlocks, 0, zeroHashes)
			} else if read == pieceLength {
				fileRoot = pieceRoots[0]
			} else {
				if len(curBlocks) > 0 {
					for len(curBlocks) < blocksPerPiece {
						curBlocks = append(curBlocks, zeroHashes[0])
					}
					pieceRoots = append(pieceRoots, merkleRoot(curBlocks, 0, zeroHashes))
				}
				layerBytes := make([]byte, 0, len(pieceRoots)*32)
				for _, pr := range pieceRoots {
					layerBytes = append(layerBytes, pr[:]...)
				}
				fileRoot = merkleRoot(pieceRoots, pieceDepth, zeroHashes)
				pieceLayers[string(fileRoot[:])] = string(layerBytes)
			}
		}
		insertFileTree(fileTree, pt.seg, read, fileRoot, hasRoot)

		// Collect the v1 files list (with BEP-47 padding) regardless of layout;
		// the layout decision (single-file "length" vs multi-file "files") is made
		// below by matching the manifest's known infohash.
		v1Files = append(v1Files, map[string]any{"length": read, "path": pt.seg})
		isLast := i == len(parts)-1
		if !isLast && v1BufLen > 0 {
			padLen := pieceLength - v1BufLen
			v1Files = append(v1Files, map[string]any{
				"attr":   "p",
				"length": padLen,
				"path":   []string{".pad", strconv.FormatInt(padLen, 10)},
			})
			rem := padLen
			for rem > 0 {
				step := int64(len(zero))
				if rem < step {
					step = rem
				}
				feed(zero[:step])
				rem -= step
			}
		}
	}
	flush()

	// The mint chose single-file ("length") vs multi-file ("files") layout based
	// on whether its root was a file or a directory, and used filepath.Base of
	// that root as the info "name". The manifest records the result in the
	// magnet's dn= parameter (buildHybridMagnet uses filepath.Base(absRoot)),
	// so recover the root name from there. Try both layouts and keep the one
	// whose SHA-1 equals the manifest's known infohash_v1.
	dn := magnetDisplayName(p.Magnet)
	rootNames := []string{dn, deriveMintRootName(recs, true), deriveMintRootName(recs, false)}
	seenName := map[string]bool{}
	var lastErr error
	for _, layout := range []string{"single", "multi"} {
		for _, rootName := range rootNames {
			if rootName == "" || seenName[rootName+layout] {
				continue
			}
			seenName[rootName+layout] = true
			infoMap := map[string]any{
				"name":         rootName,
				"meta version": int64(2),
				"piece length": pieceLength,
				"pieces":       string(pieces),
				"file tree":    fileTree,
			}
			if layout == "single" {
				infoMap["length"] = parts[0].size
			} else {
				infoMap["files"] = v1Files
			}
			infoBytes, err := bencode.Marshal(infoMap)
			if err != nil {
				lastErr = fmt.Errorf("bencode rebuilt info: %w", err)
				continue
			}
			computed := sha1.Sum(infoBytes)
			ihHex := hex.EncodeToString(computed[:])
			if p.InfoHashV1 != "" && ihHex == p.InfoHashV1 {
				return infoBytes, pieceLayers, ihHex, nil
			}
		}
	}
	if lastErr != nil {
		return nil, nil, "", lastErr
	}
	// No layout matched the manifest's infohash. Return the multi-file variant
	// and let the caller report the mismatch.
	fallbackName := dn
	if fallbackName == "" {
		fallbackName = deriveMintRootName(recs, false)
	}
	infoMap := map[string]any{
		"name":         fallbackName,
		"meta version": int64(2),
		"piece length": pieceLength,
		"pieces":       string(pieces),
		"file tree":    fileTree,
		"files":        v1Files,
	}
	infoBytes, err := bencode.Marshal(infoMap)
	if err != nil {
		return nil, nil, "", fmt.Errorf("bencode rebuilt info: %w", err)
	}
	computed := sha1.Sum(infoBytes)
	return infoBytes, pieceLayers, hex.EncodeToString(computed[:]), nil
}

// deriveMintRootName recovers the torrent root name the mint used
// (filepath.Base of the mint root) from the manifest's relative file paths.
// Single-file torrents used the filename; multi-file torrents used the common
// parent directory name. This mirrors the mint's filepath.Base(absRoot) exactly.
func deriveMintRootName(recs []manifest.FileRecord, singleFile bool) string {
	if singleFile {
		return path.Base(filepath.ToSlash(recs[0].Path))
	}
	// Multi-file: the mint root was a directory; its base name is the name of
	// the top-level directory all files share. If files sit at the repo root
	// (no leading directory component), fall back to the model id's last segment.
	common := ""
	for _, r := range recs {
		seg := filepath.ToSlash(r.Path)
		if i := strings.Index(seg, "/"); i >= 0 {
			top := seg[:i]
			if common == "" {
				common = top
			} else if common != top {
				common = ""
				break
			}
		}
	}
	if common != "" {
		return common
	}
	return ""
}

// magnetDisplayName extracts the dn= display name from a magnet URI.
func magnetDisplayName(magnet string) string {
	u, err := url.Parse(magnet)
	if err != nil {
		return ""
	}
	return u.Query().Get("dn")
}

// LocalFileCandidate is one .gguf found by the seed-cache directory scan.
type LocalFileCandidate struct {
	Name string
	Size int64
	Path string
}

func mergeUniqueStrings(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (e *Engine) PullGGUF(
	ctx context.Context,
	spec *torrent.TorrentSpec,
	quantFilter string,
	wantMMProj bool,
	extraWebSeeds []string,
	extraPeers []string,
) (*PullResult, error) {
	specCopy := *spec
	specCopy.Webseeds = mergeUniqueStrings(spec.Webseeds, extraWebSeeds)

	t, _, err := e.client.AddTorrentSpec(&specCopy)
	if err != nil {
		return nil, fmt.Errorf("add torrent spec: %w", err)
	}
	e.AnnounceLAN(t)

	if len(extraPeers) > 0 {
		peers := make([]torrent.PeerInfo, 0, len(extraPeers))
		for _, p := range extraPeers {
			peers = append(peers, torrent.PeerInfo{Addr: torrent.StringAddr(p)})
		}
		t.AddPeers(peers)
		fmt.Fprintf(os.Stderr, "[spore] added %d extra peer(s)\n", len(peers))
	}

	sp := ui.StartSpinner("connecting to swarm peers & metadata...")
	if err := e.waitForMetadata(ctx, t, sp); err != nil {
		sp.StopFail()
		return nil, err
	}
	sp.StopSuccess("swarm metadata ready")

	tFiles := t.Files()
	entries := make([]gguf.FileEntry, 0, len(tFiles))
	fileByRel := make(map[string]*torrent.File, len(tFiles))

	for _, f := range tFiles {
		rel := strings.ReplaceAll(f.DisplayPath(), "\\", "/")
		entries = append(entries, gguf.FileEntry{
			Path: rel,
			Size: f.Length(),
		})
		fileByRel[rel] = f
	}

	if strings.EqualFold(strings.TrimSpace(quantFilter), "auto") {
		prof := hw.Detect()
		var recs []manifest.FileRecord
		for _, ent := range entries {
			if pf, ok := gguf.InspectFile(ent.Path, ent.Size); ok {
				recs = append(recs, manifest.FileRecord{
					Path:       pf.Path,
					Size:       pf.Size,
					Quant:      pf.Quant,
					ShardIndex: pf.ShardIndex,
					ShardCount: pf.ShardCount,
					IsMMProj:   pf.IsMMProj,
				})
			}
		}
		quants, _ := manifest.BuildQuantSummaries(recs)
		if best, ok := hw.RecommendQuant(quants, prof.EffectiveBudgetGB); ok {
			quantFilter = best.Quant
			fmt.Fprintf(os.Stderr, "[spore] :auto selected %s (~%.1f GB VRAM) for %s\n",
				best.Quant, best.ApproxVRAMGB, prof.Summary)
		} else {
			quantFilter = ""
		}
	}

	sel, err := gguf.SelectFiles(entries, quantFilter, wantMMProj)
	if err != nil {
		// Allow pulling arbitrary non-GGUF files/folders (datasets, LoRAs, archives)
		// when no explicit quant filter was requested.
		if strings.TrimSpace(quantFilter) == "" {
			if generic, ok := selectAllNonPadFiles(entries); ok {
				sel = generic
				err = nil
			}
		}
		if err != nil {
			return nil, err
		}
	}

	wantSet := make(map[string]bool, len(sel.Files))
	for _, p := range sel.Files {
		wantSet[p] = true
	}

	var selected []*torrent.File
	for _, f := range tFiles {
		rel := strings.ReplaceAll(f.DisplayPath(), "\\", "/")
		if wantSet[rel] {
			f.Download()
			selected = append(selected, f)
		} else {
			f.Cancel()
		}
	}

	fmt.Fprintf(os.Stderr, "[spore] selected quant %s (%d file(s), %.2f GB)\n",
		sel.Quant, len(selected), float64(sel.TotalBytes)/(1024*1024*1024))

	if err := waitSelectedFiles(ctx, t, selected, sel.TotalBytes); err != nil {
		return nil, err
	}

	localFiles := make(map[string]string, len(selected))
	for _, f := range selected {
		rel := strings.ReplaceAll(f.DisplayPath(), "\\", "/")
		localFiles[rel] = resolveDiskPath(e.saveDir, t.Name(), f)
	}

	res := &PullResult{
		Torrent:          t,
		Selection:        sel,
		LocalPrimaryPath: localFiles[sel.PrimaryPath],
		LocalFiles:       localFiles,
	}
	if sel.MMProjPath != "" {
		res.LocalMMProjPath = localFiles[sel.MMProjPath]
	}

	return res, nil
}

// PullReadme selectively downloads ONLY README.md from the torrent (all other
// files, including every .gguf shard, are cancelled) and returns its local
// disk path and relative torrent path. Used by `info --readme` for cheap release-doc previews.
func (e *Engine) PullReadme(
	ctx context.Context,
	spec *torrent.TorrentSpec,
	extraWebSeeds []string,
	extraPeers []string,
) (string, string, error) {
	specCopy := *spec
	specCopy.Webseeds = mergeUniqueStrings(spec.Webseeds, extraWebSeeds)

	t, _, err := e.client.AddTorrentSpec(&specCopy)
	if err != nil {
		return "", "", fmt.Errorf("add torrent spec: %w", err)
	}
	if len(extraPeers) > 0 {
		peers := make([]torrent.PeerInfo, 0, len(extraPeers))
		for _, p := range extraPeers {
			peers = append(peers, torrent.PeerInfo{Addr: torrent.StringAddr(p)})
		}
		t.AddPeers(peers)
	}

	sp := ui.StartSpinner("connecting to swarm for README.md...")
	if err := e.waitForMetadata(ctx, t, sp); err != nil {
		sp.StopFail()
		return "", "", err
	}
	sp.StopSuccess("swarm metadata ready")

	var readme *torrent.File
	var readmeRel string
	var others []*torrent.File
	for _, f := range t.Files() {
		rel := strings.ReplaceAll(f.DisplayPath(), "\\", "/")
		if strings.EqualFold(path.Base(rel), "readme.md") {
			if readme == nil {
				readme = f
				readmeRel = rel
				f.Download()
				continue
			}
		}
		others = append(others, f)
	}
	if readme == nil {
		return "", "", fmt.Errorf("no README.md in torrent %s", t.Name())
	}
	for _, f := range others {
		f.Cancel()
	}

	total := readme.Length()
	fmt.Fprintf(os.Stderr, "[spore] fetching README.md (%s)...\n", formatBytes(total))
	if err := waitSelectedFiles(ctx, t, []*torrent.File{readme}, total); err != nil {
		return "", "", err
	}
	return resolveDiskPath(e.saveDir, t.Name(), readme), readmeRel, nil
}

func (e *Engine) SeedDirectory(ctx context.Context, spec *torrent.TorrentSpec) (*torrent.Torrent, error) {
	t, _, err := e.client.AddTorrentSpec(spec)
	if err != nil {
		return nil, err
	}
	e.AnnounceLAN(t)
	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	t.VerifyData()
	return t, nil
}

// SnapshotStats collects current uploaded/downloaded bytes and active peers across torrents.
func SnapshotStats(torrents []*torrent.Torrent) SessionStats {
	var s SessionStats
	for _, t := range torrents {
		if t == nil {
			continue
		}
		st := t.Stats()
		s.UploadedBytes += st.BytesWrittenData.Int64()
		s.DownloadedBytes += st.BytesReadUsefulData.Int64()
		s.PeakPeers += len(t.PeerConns())
	}
	return s
}

// LogSeedingLoop silently tracks background seeding statistics until ctx is
// done (used during `spore chat`, `spore serve`, and `spore run` so background
// seeding never corrupts interactive terminal output).
func LogSeedingLoop(ctx context.Context, t *torrent.Torrent) SessionStats {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	var peakPeers int
	for {
		select {
		case <-ctx.Done():
			st := t.Stats()
			return SessionStats{
				UploadedBytes:   st.BytesWrittenData.Int64(),
				DownloadedBytes: st.BytesReadUsefulData.Int64(),
				PeakPeers:       peakPeers,
			}
		case <-ticker.C:
			if peers := len(t.PeerConns()); peers > peakPeers {
				peakPeers = peers
			}
		}
	}
}

// AnimateSeedingLoop renders a live bioluminescent drifting-spores status bar
// on stderr while foreground seeding (`spore share`, `spore seed`, `spore pull --seed`).
func AnimateSeedingLoop(ctx context.Context, t *torrent.Torrent) SessionStats {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	var lastUp int64
	var peakPeers int
	var upRate float64
	lastRateAt := time.Now()
	tick := 0

	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(os.Stderr)
			st := t.Stats()
			return SessionStats{
				UploadedBytes:   st.BytesWrittenData.Int64(),
				DownloadedBytes: st.BytesReadUsefulData.Int64(),
				PeakPeers:       peakPeers,
			}
		case <-ticker.C:
			st := t.Stats()
			upTotal := st.BytesWrittenData.Int64()
			if dt := time.Since(lastRateAt).Seconds(); dt >= 1.0 {
				r := float64(upTotal-lastUp) / dt / (1024 * 1024)
				if r < 0 {
					r = 0
				}
				upRate = r
				lastUp = upTotal
				lastRateAt = time.Now()
			}
			peers := len(t.PeerConns())
			if peers > peakPeers {
				peakPeers = peers
			}
			fmt.Fprintf(os.Stderr, "\r\033[2K  %s %sseeding%s · %s↑ %.2f MB/s%s · uploaded %s%s%s · %speers: %d%s",
				ui.Frame(tick), ui.Bold+ui.Mint, ui.Reset,
				ui.Glow, upRate, ui.Reset,
				ui.Cream, formatBytes(upTotal), ui.Reset,
				ui.Muted, peers, ui.Reset)
			tick++
		}
	}
}

// LogAggregateSeeding renders a live drifting-spores aggregate seeding bar
// across multiple torrents (`spore seed-cache`) until ctx is done.
func LogAggregateSeeding(ctx context.Context, torrents []*torrent.Torrent) SessionStats {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	var lastUp int64
	var peakPeers int
	var upRate float64
	lastRateAt := time.Now()
	tick := 0

	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(os.Stderr)
			snap := SnapshotStats(torrents)
			if peakPeers > snap.PeakPeers {
				snap.PeakPeers = peakPeers
			}
			return snap
		case <-ticker.C:
			var up int64
			var peers int
			for _, t := range torrents {
				st := t.Stats()
				up += st.BytesWrittenData.Int64()
				peers += len(t.PeerConns())
			}
			if dt := time.Since(lastRateAt).Seconds(); dt >= 1.0 {
				r := float64(up-lastUp) / dt / (1024 * 1024)
				if r < 0 {
					r = 0
				}
				upRate = r
				lastUp = up
				lastRateAt = time.Now()
			}
			if peers > peakPeers {
				peakPeers = peers
			}
			fmt.Fprintf(os.Stderr, "\r\033[2K  %s %sseeding %d swarm(s)%s · %s↑ %.2f MB/s%s · uploaded %s%s%s · %speers: %d%s",
				ui.Frame(tick), ui.Bold+ui.Mint, len(torrents), ui.Reset,
				ui.Glow, upRate, ui.Reset,
				ui.Cream, formatBytes(up), ui.Reset,
				ui.Muted, peers, ui.Reset)
			tick++
		}
	}
}

func formatBytes(b int64) string {
	const (
		kb = 1024.0
		mb = kb * 1024
		gb = mb * 1024
	)
	fb := float64(b)
	switch {
	case fb >= gb:
		return fmt.Sprintf("%.2f GB", fb/gb)
	case fb >= mb:
		return fmt.Sprintf("%.2f MB", fb/mb)
	case fb >= kb:
		return fmt.Sprintf("%.1f KB", fb/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func waitSelectedFiles(ctx context.Context, t *torrent.Torrent, files []*torrent.File, total int64) error {
	if total == 0 {
		fmt.Fprintln(os.Stderr, "[spore] download complete (0 B).")
		return nil
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	var prevDone int64
	var prevUp int64
	var downMBs float64
	var upMBs float64
	prevTime := time.Now()
	tick := 0

	for {
		var done int64
		for _, f := range files {
			done += f.BytesCompleted()
		}

		st := t.Stats()
		upBytes := st.BytesWrittenData.Int64()
		if dt := time.Since(prevTime).Seconds(); dt >= 0.6 {
			d := float64(done-prevDone) / dt / (1024 * 1024)
			if d < 0 {
				d = 0
			}
			u := float64(upBytes-prevUp) / dt / (1024 * 1024)
			if u < 0 {
				u = 0
			}
			downMBs = d
			upMBs = u
			prevDone = done
			prevUp = upBytes
			prevTime = time.Now()
		}
		pct := 100.0 * float64(done) / float64(total)
		if pct > 100 {
			pct = 100
		}

		fmt.Fprintf(os.Stderr, "\r\033[2K  %s %s %s%5.1f%%%s (%s / %s) · %s↓ %.2f%s · %s↑ %.2f MB/s%s · %d peer(s)",
			ui.Frame(tick), ui.ProgressBar(pct, 20), ui.Bold+ui.Mint, pct, ui.Reset,
			formatBytes(done), formatBytes(total),
			ui.Glow, downMBs, ui.Reset,
			ui.Mint, upMBs, ui.Reset,
			len(t.PeerConns()),
		)
		tick++

		if done >= total {
			fmt.Fprintf(os.Stderr, "\r\033[2K  %s%s*%s  %s %s100.0%%%s  %sdownload complete & BitTorrent pieces verified.%s\n",
				ui.Bold, ui.Mint, ui.Reset, ui.ProgressBar(100, 20), ui.Bold+ui.Mint, ui.Reset, ui.Cream, ui.Reset)
			return nil
		}

		select {
		case <-ctx.Done():
			fmt.Fprintln(os.Stderr)
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (e *Engine) waitForMetadata(ctx context.Context, t *torrent.Torrent, sp *ui.Spinner) error {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	start := time.Now()
	warned := false
	tick := 0

	for {
		select {
		case <-t.GotInfo():
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			tick++
			if tick%5 == 0 {
				e.AnnounceLAN(t)
			}
			st := t.Stats()
			active := st.ActivePeers
			known := st.TotalPeers
			if active > 0 {
				sp.Update(fmt.Sprintf("fetching metadata (%d active / %d known peers)...", active, known))
			} else if known > 0 {
				sp.Update(fmt.Sprintf("connecting to swarm (%d peers found, dialing / NAT punch)...", known))
			} else {
				sp.Update("discovering peers via WebRTC / trackers / DHT...")
			}
			if !warned && active == 0 && time.Since(start) >= 20*time.Second {
				warned = true
				fmt.Fprintf(os.Stderr, "\n  %s[tip]%s still punching through NAT/firewall — make sure both sides run Spore v0.1.1+ (or pass --peer <ip:port>)\n",
					ui.Amber, ui.Reset)
			}
		}
	}
}

func selectAllNonPadFiles(entries []gguf.FileEntry) (gguf.Selection, bool) {
	var files []gguf.FileEntry
	for _, e := range entries {
		if gguf.IsPadPath(e.Path) {
			continue
		}
		files = append(files, e)
	}
	if len(files) == 0 {
		return gguf.Selection{}, false
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	sel := gguf.Selection{
		Quant:       "ASSET",
		PrimaryPath: files[0].Path,
	}
	for _, f := range files {
		sel.Files = append(sel.Files, f.Path)
		sel.TotalBytes += f.Size
	}
	return sel, true
}

func resolveDiskPath(saveDir, torrentName string, f *torrent.File) string {
	p1 := filepath.Join(saveDir, filepath.FromSlash(f.Path()))
	if _, err := os.Stat(p1); err == nil {
		return p1
	}
	p2 := filepath.Join(saveDir, torrentName, filepath.FromSlash(f.DisplayPath()))
	if _, err := os.Stat(p2); err == nil {
		return p2
	}
	return p1
}