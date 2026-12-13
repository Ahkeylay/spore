package hf

import "testing"

func TestParseTarget(t *testing.T) {
	cases := []struct {
		in       string
		repo     string
		explicit bool
	}{
		{"hf://unsloth/Qwen3-14B-GGUF", "unsloth/Qwen3-14B-GGUF", true},
		{"hf://unsloth/Qwen3-14B-GGUF:Q4_K_M", "unsloth/Qwen3-14B-GGUF", true},
		{"https://huggingface.co/bartowski/Llama-3.3-70B-GGUF", "bartowski/Llama-3.3-70B-GGUF", true},
		{"unsloth/Qwen3-14B-GGUF", "unsloth/Qwen3-14B-GGUF", false},
		{"unsloth/Qwen3-14B-GGUF:Q4_K_M", "unsloth/Qwen3-14B-GGUF", false},
		{"unsloth/Qwen3-14B-GGUF:auto", "unsloth/Qwen3-14B-GGUF", false},
		{"./local.manifest.json", "", false},
		{"magnet:?xt=urn:btih:abc", "", false},
		{"http://192.168.0.130:7881", "", false},
	}
	for _, tc := range cases {
		gotRepo, gotExp := ParseTarget(tc.in)
		if gotRepo != tc.repo || gotExp != tc.explicit {
			t.Errorf("ParseTarget(%q) = (%q, %v), want (%q, %v)", tc.in, gotRepo, gotExp, tc.repo, tc.explicit)
		}
	}
}

func TestBuildFileRecords(t *testing.T) {
	files := []RepoFile{
		{Path: "README.md", Size: 2048},
		{Path: "model-Q4_K_M.gguf", Size: 4 << 30, SHA256: "abc123"},
		{Path: "mmproj-BF16.gguf", Size: 500 << 20, SHA256: "def456"},
	}
	recs, quants, mmprojs := BuildFileRecords(files)
	if len(recs) != 3 {
		t.Fatalf("expected 3 records, got %d", len(recs))
	}
	if len(quants) != 1 || quants[0].Quant != "Q4_K_M" {
		t.Fatalf("unexpected quants: %+v", quants)
	}
	if len(mmprojs) != 1 || mmprojs[0] != "mmproj-BF16.gguf" {
		t.Fatalf("unexpected mmprojs: %+v", mmprojs)
	}
}

func TestFormatCount(t *testing.T) {
	if got := FormatCount(420); got != "420" {
		t.Fatalf("want 420, got %s", got)
	}
	if got := FormatCount(48200); got != "48.2k" {
		t.Fatalf("want 48.2k, got %s", got)
	}
	if got := FormatCount(1450000); got != "1.4M" && got != "1.5M" {
		t.Fatalf("want ~1.5M, got %s", got)
	}
}
