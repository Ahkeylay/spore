package swarm

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

const bep52BlockSize = 16384 // 16 KiB per BEP-52

var DefaultTrackers = []string{
	"wss://tracker.openwebtorrent.com",
	"wss://tracker.webtorrent.dev",
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
}

type MintedFile struct {
	RelPath string
	Size    int64
	SHA256  string
}

type MintResult struct {
	MetaInfo     *metainfo.MetaInfo
	TorrentBytes []byte
	InfoHashV1   string
	InfoHashV2   string
	Magnet       string
	PieceLength  int64
	Files        []MintedFile
}

// ChoosePieceLength picks a BEP-52 power-of-two piece length suited for GGUF archives.
func ChoosePieceLength(totalBytes int64) int64 {
	switch {
	case totalBytes >= 64<<30:
		return 16 << 20 // 16 MiB
	case totalBytes >= 16<<30:
		return 8 << 20 // 8 MiB
	case totalBytes >= 4<<30:
		return 4 << 20 // 4 MiB
	case totalBytes >= 512<<20:
		return 2 << 20 // 2 MiB
	default:
		return 1 << 20 // 1 MiB
	}
}

func BuildHybridTorrent(rootPath string, pieceLength int64, webSeeds []string, trackers []string) (*MintResult, error) {
	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(absRoot)
	if err != nil {
		return nil, err
	}

	type diskFile struct {
		absPath string
		relPath string // slash-separated
		size    int64
	}

	var files []diskFile
	var totalBytes int64
	singleFile := !st.IsDir()

	if singleFile {
		files = append(files, diskFile{
			absPath: absRoot,
			relPath: filepath.Base(absRoot),
			size:    st.Size(),
		})
		totalBytes = st.Size()
	} else {
		err = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == ".git" || d.Name() == ".pad" {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(absRoot, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			files = append(files, diskFile{absPath: p, relPath: rel, size: info.Size()})
			totalBytes += info.Size()
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			return nil, errors.New("directory contains no files to mint")
		}
		sort.Slice(files, func(i, j int) bool { return files[i].relPath < files[j].relPath })
	}

	if pieceLength <= 0 {
		pieceLength = ChoosePieceLength(totalBytes)
	}
	if pieceLength < bep52BlockSize || (pieceLength&(pieceLength-1)) != 0 {
		return nil, fmt.Errorf("piece length %d must be a power of 2 >= 16384", pieceLength)
	}

	blocksPerPiece := int(pieceLength / bep52BlockSize)
	pieceDepth := log2Int(blocksPerPiece)
	zeroHashes := buildZeroHashes(32)

	fileTree := make(map[string]any)
	pieceLayers := make(map[string]string)
	var v1Files []map[string]any
	var v1Pieces []byte
	var mintedFiles []MintedFile

	v1Hasher := sha1.New()
	var v1BufLen int64

	flushV1Piece := func() {
		if v1BufLen > 0 {
			v1Pieces = append(v1Pieces, v1Hasher.Sum(nil)...)
			v1Hasher.Reset()
			v1BufLen = 0
		}
	}

	feedV1 := func(data []byte) {
		for len(data) > 0 {
			rem := pieceLength - v1BufLen
			take := int64(len(data))
			if take > rem {
				take = rem
			}
			v1Hasher.Write(data[:take])
			v1BufLen += take
			data = data[take:]
			if v1BufLen == pieceLength {
				flushV1Piece()
			}
		}
	}

	zeroBlock := make([]byte, bep52BlockSize)
	blockBuf := make([]byte, bep52BlockSize)

	for idx, df := range files {
		f, err := os.Open(df.absPath)
		if err != nil {
			return nil, err
		}

		fileSHA := sha256.New()
		var pieceRoots [][32]byte
		curBlocks := make([][32]byte, 0, blocksPerPiece)
		var readTotal int64

		for {
			n, rerr := io.ReadFull(f, blockBuf)
			if n > 0 {
				chunk := blockBuf[:n]
				readTotal += int64(n)
				fileSHA.Write(chunk)
				feedV1(chunk)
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
				return nil, rerr
			}
		}
		f.Close()

		var fileRoot [32]byte
		hasRoot := readTotal > 0
		if hasRoot {
			if readTotal < pieceLength {
				// Smaller than one piece: pad only to next power of 2 of actual blocks, omit from piece layers.
				fileRoot = merkleRoot(curBlocks, 0, zeroHashes)
			} else if readTotal == pieceLength {
				// Exactly one piece: the read loop already flushed curBlocks into pieceRoots[0]; omit from piece layers.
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

		// Populate BEP-52 file tree
		insertFileTree(fileTree, strings.Split(df.relPath, "/"), readTotal, fileRoot, hasRoot)

		// Populate v1 files + BEP-47 padding alignment so every GGUF starts on a piece boundary
		if !singleFile {
			v1Files = append(v1Files, map[string]any{
				"length": readTotal,
				"path":   strings.Split(df.relPath, "/"),
			})

			isLast := idx == len(files)-1
			if !isLast && v1BufLen > 0 {
				padLen := pieceLength - v1BufLen
				v1Files = append(v1Files, map[string]any{
					"attr":   "p",
					"length": padLen,
					"path":   []string{".pad", strconv.FormatInt(padLen, 10)},
				})
				rem := padLen
				for rem > 0 {
					step := int64(len(zeroBlock))
					if rem < step {
						step = rem
					}
					feedV1(zeroBlock[:step])
					rem -= step
				}
			}
		}

		mintedFiles = append(mintedFiles, MintedFile{
			RelPath: df.relPath,
			Size:    readTotal,
			SHA256:  hex.EncodeToString(fileSHA.Sum(nil)),
		})
	}
	flushV1Piece()

	infoMap := map[string]any{
		"name":         filepath.Base(absRoot),
		"meta version": int64(2),
		"piece length": pieceLength,
		"pieces":       string(v1Pieces),
		"file tree":    fileTree,
	}
	if singleFile {
		infoMap["length"] = mintedFiles[0].Size
	} else {
		infoMap["files"] = v1Files
	}

	infoBytes, err := bencode.Marshal(infoMap)
	if err != nil {
		return nil, fmt.Errorf("bencode info: %w", err)
	}

	ihV1 := sha1.Sum(infoBytes)
	ihV2 := sha256.Sum256(infoBytes)
	ihV1Hex := hex.EncodeToString(ihV1[:])
	ihV2Hex := hex.EncodeToString(ihV2[:])

	if len(trackers) == 0 {
		trackers = DefaultTrackers
	}
	announceList := make(metainfo.AnnounceList, 0, len(trackers))
	for _, tr := range trackers {
		announceList = append(announceList, []string{tr})
	}

	mi := &metainfo.MetaInfo{
		InfoBytes:    infoBytes,
		AnnounceList: announceList,
		UrlList:      metainfo.UrlList(webSeeds),
		PieceLayers:  pieceLayers,
		CreatedBy:    "spore/1.0",
		CreationDate: time.Now().Unix(),
	}

	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		return nil, err
	}

	magnet := buildHybridMagnet(filepath.Base(absRoot), ihV1Hex, ihV2Hex, trackers, webSeeds)

	return &MintResult{
		MetaInfo:     mi,
		TorrentBytes: buf.Bytes(),
		InfoHashV1:   ihV1Hex,
		InfoHashV2:   ihV2Hex,
		Magnet:       magnet,
		PieceLength:  pieceLength,
		Files:        mintedFiles,
	}, nil
}

func buildHybridMagnet(name, ihV1Hex, ihV2Hex string, trackers, webSeeds []string) string {
	var parts []string
	parts = append(parts, "xt=urn:btih:"+ihV1Hex)
	parts = append(parts, "xt=urn:btmh:1220"+ihV2Hex)
	parts = append(parts, "dn="+url.QueryEscape(name))
	for _, tr := range trackers {
		parts = append(parts, "tr="+url.QueryEscape(tr))
	}
	for _, ws := range webSeeds {
		parts = append(parts, "ws="+url.QueryEscape(ws))
	}
	return "magnet:?" + strings.Join(parts, "&")
}

func insertFileTree(root map[string]any, parts []string, size int64, piecesRoot [32]byte, hasRoot bool) {
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok {
			next = make(map[string]any)
			cur[parts[i]] = next
		}
		cur = next
	}
	leaf := map[string]any{"length": size}
	if hasRoot {
		leaf["pieces root"] = string(piecesRoot[:])
	}
	cur[parts[len(parts)-1]] = map[string]any{"": leaf}
}

func buildZeroHashes(maxDepth int) [][32]byte {
	z := make([][32]byte, maxDepth+1)
	for i := 1; i <= maxDepth; i++ {
		var buf [64]byte
		copy(buf[:32], z[i-1][:])
		copy(buf[32:], z[i-1][:])
		z[i] = sha256.Sum256(buf[:])
	}
	return z
}

func merkleRoot(nodes [][32]byte, startDepth int, zeroHashes [][32]byte) [32]byte {
	if len(nodes) == 0 {
		return zeroHashes[startDepth]
	}
	target := 1
	for target < len(nodes) {
		target <<= 1
	}
	layer := make([][32]byte, target)
	copy(layer, nodes)
	for i := len(nodes); i < target; i++ {
		layer[i] = zeroHashes[startDepth]
	}
	for len(layer) > 1 {
		next := make([][32]byte, len(layer)/2)
		var pair [64]byte
		for i := 0; i < len(layer); i += 2 {
			copy(pair[:32], layer[i][:])
			copy(pair[32:], layer[i+1][:])
			next[i/2] = sha256.Sum256(pair[:])
		}
		layer = next
	}
	return layer[0]
}

func log2Int(n int) int {
	d := 0
	for n > 1 {
		n >>= 1
		d++
	}
	return d
}