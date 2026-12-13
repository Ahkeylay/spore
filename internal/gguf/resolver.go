package gguf

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type FileEntry struct {
	Path string // slash-separated relative path inside torrent/repo
	Size int64
}

type ParsedFile struct {
	Path       string
	Size       int64
	Quant      string
	ShardIndex int
	ShardCount int
	IsMMProj   bool
}

type Selection struct {
	Quant       string
	PrimaryPath string   // shard 1 (or single GGUF) passed to -m
	Files       []string // all selected GGUF shard paths, sorted
	MMProjPath  string   // optional paired vision projector
	TotalBytes  int64
}

var (
	shardRe  = regexp.MustCompile(`(?i)-(\d{5})-of-(\d{5})\.gguf$`)
	mmprojRe = regexp.MustCompile(`(?i)(^|[./_-])mmproj.*\.gguf$`)
	quantRe  = regexp.MustCompile(`(?i)(?:^|[._/-])((?:UD-)?(?:IQ[1-4]_(?:XXS|XS|S|M|NL)|Q4_0_(?:4_4|4_8|8_8)|Q[2-8]_[01K](?:_[A-Z0-9]+)?|TQ[12]_0|MXFP4(?:_MOE)?|F8_E4M3|BF16|FP16|FP32|F16|F32))(?:[._/-]|$)`)
)

// ParseTarget splits "org/repo:Q4_K_M" without mangling magnet:? URIs, URLs, or Windows paths (C:\...).
func ParseTarget(raw string) (target string, quant string) {
	if strings.HasPrefix(raw, "magnet:?") ||
		strings.HasPrefix(raw, "http://") ||
		strings.HasPrefix(raw, "https://") {
		return raw, ""
	}
	if _, err := os.Stat(raw); err == nil {
		return raw, ""
	}
	idx := strings.LastIndex(raw, ":")
	if idx > 1 && idx < len(raw)-1 {
		// Guard against Windows drive letter like C:\foo
		if !(idx == 1 && len(raw) > 2 && (raw[2] == '\\' || raw[2] == '/')) {
			return raw[:idx], raw[idx+1:]
		}
	}
	return raw, ""
}

func IsPadPath(rel string) bool {
	norm := strings.ReplaceAll(rel, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".pad" {
			return true
		}
	}
	return false
}

func InspectFile(rel string, size int64) (ParsedFile, bool) {
	norm := strings.ReplaceAll(rel, "\\", "/")
	if IsPadPath(norm) || !strings.HasSuffix(strings.ToLower(norm), ".gguf") {
		return ParsedFile{}, false
	}

	pf := ParsedFile{
		Path:       norm,
		Size:       size,
		ShardIndex: 1,
		ShardCount: 1,
		IsMMProj:   mmprojRe.MatchString(norm),
	}

	if m := shardRe.FindStringSubmatch(norm); len(m) == 3 {
		if idx, err := strconv.Atoi(m[1]); err == nil {
			pf.ShardIndex = idx
		}
		if cnt, err := strconv.Atoi(m[2]); err == nil {
			pf.ShardCount = cnt
		}
	}

	base := path.Base(norm)
	if m := quantRe.FindStringSubmatch(base); len(m) >= 2 {
		pf.Quant = strings.ToUpper(m[1])
	} else if m := quantRe.FindStringSubmatch(norm); len(m) >= 2 {
		pf.Quant = strings.ToUpper(m[1])
	} else if pf.IsMMProj {
		pf.Quant = "MMPROJ"
	} else {
		pf.Quant = "DEFAULT"
	}

	return pf, true
}

// InspectFileOnDisk runs filename inspection and, when no quant tag is present
// in the filename (Quant == "DEFAULT"), falls back to parsing general.file_type
// directly from the GGUF binary header on disk.
func InspectFileOnDisk(rel, absPath string, size int64) (ParsedFile, bool) {
	pf, ok := InspectFile(rel, size)
	if !ok {
		return pf, false
	}
	if pf.Quant == "DEFAULT" && absPath != "" {
		if hq, err := ReadHeaderQuant(absPath); err == nil && hq != "" {
			pf.Quant = hq
		}
	}
	return pf, true
}

func SelectFiles(entries []FileEntry, quantFilter string, wantMMProj bool) (Selection, error) {
	var models []ParsedFile
	var mmprojs []ParsedFile

	for _, e := range entries {
		pf, ok := InspectFile(e.Path, e.Size)
		if !ok {
			continue
		}
		if pf.IsMMProj {
			mmprojs = append(mmprojs, pf)
		} else {
			models = append(models, pf)
		}
	}

	if len(models) == 0 {
		return Selection{}, fmt.Errorf("no .gguf model files found in swarm")
	}

	// Group model files by quant key (preferring parent directory + quant so sharded subdirs stay grouped)
	qFilter := strings.ToUpper(strings.TrimSpace(quantFilter))

	var matched []ParsedFile
	if qFilter == "" {
		// If only one quant exists, grab all its shards; otherwise default to Q4_K_M if available, else error listing quants.
		byQuant := groupByQuant(models)
		if len(byQuant) == 1 {
			for _, g := range byQuant {
				matched = g
			}
		} else if g, ok := byQuant["Q4_K_M"]; ok {
			matched = g
		} else {
			return Selection{}, fmt.Errorf("multiple quants available (%s); specify one with :QUANT or --quant",
				strings.Join(sortedKeys(byQuant), ", "))
		}
	} else {
		// Pass 1: exact quant tag match
		for _, m := range models {
			if m.Quant == qFilter {
				matched = append(matched, m)
			}
		}
		// Pass 2: fallback to case-insensitive substring match against full relative path,
		// rejecting ambiguous substrings that match more than one distinct quant.
		if len(matched) == 0 {
			needle := strings.ToLower(qFilter)
			for _, m := range models {
				if strings.Contains(strings.ToLower(m.Path), needle) {
					matched = append(matched, m)
				}
			}
			if len(matched) > 1 {
				byMatch := groupByQuant(matched)
				if len(byMatch) > 1 {
					return Selection{}, fmt.Errorf("quant filter %q is ambiguous (matched: %s); specify an exact quant",
						quantFilter, strings.Join(sortedKeys(byMatch), ", "))
				}
			}
		}
	}

	if len(matched) == 0 {
		byQuant := groupByQuant(models)
		return Selection{}, fmt.Errorf("no .gguf matched quant %q (available: %s)",
			quantFilter, strings.Join(sortedKeys(byQuant), ", "))
	}

	// Sort shards deterministically so 00001-of-NNNNN is always first
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].ShardIndex != matched[j].ShardIndex {
			return matched[i].ShardIndex < matched[j].ShardIndex
		}
		return matched[i].Path < matched[j].Path
	})

	sel := Selection{
		Quant:       matched[0].Quant,
		PrimaryPath: matched[0].Path,
	}
	for _, m := range matched {
		sel.Files = append(sel.Files, m.Path)
		sel.TotalBytes += m.Size
	}

	if wantMMProj && len(mmprojs) > 0 {
		best := pickBestMMProj(mmprojs)
		sel.MMProjPath = best.Path
		sel.Files = append(sel.Files, best.Path)
		sel.TotalBytes += best.Size
	}

	return sel, nil
}

func pickBestMMProj(mmprojs []ParsedFile) ParsedFile {
	rank := func(p string) int {
		u := strings.ToUpper(p)
		switch {
		case strings.Contains(u, "BF16"):
			return 0
		case strings.Contains(u, "F16"):
			return 1
		case strings.Contains(u, "Q8_0"):
			return 2
		case strings.Contains(u, "F32"):
			return 3
		default:
			return 4
		}
	}
	sort.Slice(mmprojs, func(i, j int) bool {
		ri, rj := rank(mmprojs[i].Path), rank(mmprojs[j].Path)
		if ri != rj {
			return ri < rj
		}
		return mmprojs[i].Path < mmprojs[j].Path
	})
	return mmprojs[0]
}

func groupByQuant(models []ParsedFile) map[string][]ParsedFile {
	out := make(map[string][]ParsedFile)
	for _, m := range models {
		out[m.Quant] = append(out[m.Quant], m)
	}
	return out
}

func sortedKeys(m map[string][]ParsedFile) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func SHA256File(filepath string) (string, error) {
	f, err := os.Open(filepath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	buf := make([]byte, 4*1024*1024)
	if _, err := io.CopyBuffer(h, f, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}