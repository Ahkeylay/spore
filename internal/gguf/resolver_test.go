package gguf

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseTarget(t *testing.T) {
	cases := []struct {
		in     string
		target string
		quant  string
	}{
		{"unsloth/Qwen3-27B:Q4_K_M", "unsloth/Qwen3-27B", "Q4_K_M"},
		{"unsloth/Qwen3-27B:UD-Q4_K_XL", "unsloth/Qwen3-27B", "UD-Q4_K_XL"},
		{"unsloth/Qwen3-27B", "unsloth/Qwen3-27B", ""},
		{"magnet:?xt=urn:btih:abcdef", "magnet:?xt=urn:btih:abcdef", ""},
		{"https://example.com/a.manifest.json", "https://example.com/a.manifest.json", ""},
		{`C:\models\foo.manifest.json`, `C:\models\foo.manifest.json`, ""},
		{`C:\models\foo.manifest.json:Q4_K_M`, `C:\models\foo.manifest.json`, "Q4_K_M"},
	}
	for _, tc := range cases {
		gotT, gotQ := ParseTarget(tc.in)
		if gotT != tc.target || gotQ != tc.quant {
			t.Errorf("ParseTarget(%q) = (%q, %q), want (%q, %q)", tc.in, gotT, gotQ, tc.target, tc.quant)
		}
	}
}

func TestInspectFile_QuantsShardsAndMMProj(t *testing.T) {
	cases := []struct {
		path       string
		ok         bool
		quant      string
		shardIdx   int
		shardCount int
		isMMProj   bool
	}{
		{"Qwen3-Q4_K_M-00002-of-00003.gguf", true, "Q4_K_M", 2, 3, false},
		{"model-UD-IQ4_XS.gguf", true, "UD-IQ4_XS", 1, 1, false},
		{"llama-Q4_0_4_8.gguf", true, "Q4_0_4_8", 1, 1, false},
		{"gpt-oss-MXFP4_MOE.gguf", true, "MXFP4_MOE", 1, 1, false},
		{"model-FP16.gguf", true, "FP16", 1, 1, false},
		{"mmproj-BF16.gguf", true, "BF16", 1, 1, true},
		{"vision.mmproj-F16.gguf", true, "F16", 1, 1, true},
		{".pad/12345.gguf", false, "", 0, 0, false},
		{"README.md", false, "", 0, 0, false},
	}
	for _, tc := range cases {
		pf, ok := InspectFile(tc.path, 100)
		if ok != tc.ok {
			t.Errorf("InspectFile(%q) ok=%v, want %v", tc.path, ok, tc.ok)
			continue
		}
		if !ok {
			continue
		}
		if pf.Quant != tc.quant || pf.ShardIndex != tc.shardIdx || pf.ShardCount != tc.shardCount || pf.IsMMProj != tc.isMMProj {
			t.Errorf("InspectFile(%q) = %+v, want quant=%s shard=%d/%d mmproj=%v",
				tc.path, pf, tc.quant, tc.shardIdx, tc.shardCount, tc.isMMProj)
		}
	}
}

func TestSelectFiles_AmbiguousSubstringRejected(t *testing.T) {
	entries := []FileEntry{
		{Path: "model-Q4_K_S.gguf", Size: 1000},
		{Path: "model-Q4_K_M.gguf", Size: 1100},
		{Path: "model-Q4_K_L.gguf", Size: 1200},
	}
	_, err := SelectFiles(entries, "Q4_K", false)
	if err == nil {
		t.Fatal("expected ambiguity error for substring Q4_K matching multiple quants")
	}
	if !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("unexpected error: %v", err)
	}

	// Exact match must still succeed cleanly.
	sel, err := SelectFiles(entries, "Q4_K_M", false)
	if err != nil {
		t.Fatalf("exact match failed: %v", err)
	}
	if sel.PrimaryPath != "model-Q4_K_M.gguf" || len(sel.Files) != 1 {
		t.Fatalf("unexpected selection: %+v", sel)
	}
}

func TestSelectFiles_ShardsAndMMProjOrdering(t *testing.T) {
	entries := []FileEntry{
		{Path: "README.md", Size: 50},
		{Path: "model-Q4_K_M-00002-of-00002.gguf", Size: 200},
		{Path: "model-Q4_K_M-00001-of-00002.gguf", Size: 300},
		{Path: "mmproj-F16.gguf", Size: 80},
		{Path: "mmproj-BF16.gguf", Size: 90},
	}
	sel, err := SelectFiles(entries, "Q4_K_M", true)
	if err != nil {
		t.Fatalf("SelectFiles: %v", err)
	}
	if sel.PrimaryPath != "model-Q4_K_M-00001-of-00002.gguf" {
		t.Fatalf("primary shard = %q, want shard 1", sel.PrimaryPath)
	}
	if sel.MMProjPath != "mmproj-BF16.gguf" {
		t.Fatalf("mmproj = %q, want BF16 preferred over F16", sel.MMProjPath)
	}
	if len(sel.Files) != 3 || sel.TotalBytes != 590 {
		t.Fatalf("unexpected selection: %+v", sel)
	}
}

func TestReadHeaderQuant_GGUFv3Fallback(t *testing.T) {
	// Build a minimal valid GGUF v3 header with general.architecture (string)
	// followed by general.file_type = 15 (Q4_K_M).
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	binary.Write(&buf, binary.LittleEndian, uint32(3)) // version
	binary.Write(&buf, binary.LittleEndian, uint64(0)) // tensor_count
	binary.Write(&buf, binary.LittleEndian, uint64(2)) // kv_count

	writeStr := func(s string) {
		binary.Write(&buf, binary.LittleEndian, uint64(len(s)))
		buf.WriteString(s)
	}

	// KV 1: general.architecture = "qwen3"
	writeStr("general.architecture")
	binary.Write(&buf, binary.LittleEndian, ggufTypeString)
	writeStr("qwen3")

	// KV 2: general.file_type = 15 (Q4_K_M)
	writeStr("general.file_type")
	binary.Write(&buf, binary.LittleEndian, ggufTypeUint32)
	binary.Write(&buf, binary.LittleEndian, uint32(15))

	p := filepath.Join(t.TempDir(), "custom-finetune.gguf")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	pf, ok := InspectFileOnDisk("custom-finetune.gguf", p, int64(buf.Len()))
	if !ok {
		t.Fatal("expected GGUF file to be recognized")
	}
	if pf.Quant != "Q4_K_M" {
		t.Fatalf("got quant %q from header fallback, want Q4_K_M", pf.Quant)
	}
}
