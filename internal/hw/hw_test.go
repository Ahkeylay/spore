package hw

import (
	"testing"

	"spore/internal/manifest"
)

func TestParseNvidiaSMI(t *testing.T) {
	sample := "NVIDIA GeForce RTX 4090, 24564\nNVIDIA GeForce RTX 3090, 24576\n"
	gpus := parseNvidiaSMI(sample)
	if len(gpus) != 2 {
		t.Fatalf("expected 2 GPUs, got %d", len(gpus))
	}
	if gpus[0].Name != "NVIDIA GeForce RTX 4090" || gpus[0].VRAMGB != 24.0 {
		t.Fatalf("unexpected GPU[0]: %+v", gpus[0])
	}
}

func TestRecommendQuant(t *testing.T) {
	quants := []manifest.QuantSummary{
		{Quant: "Q2_K", TotalBytes: 8 << 30, ApproxVRAMGB: 9.2},
		{Quant: "Q4_K_M", TotalBytes: 15 << 30, ApproxVRAMGB: 17.3},
		{Quant: "Q6_K", TotalBytes: 20 << 30, ApproxVRAMGB: 23.0},
		{Quant: "Q8_0", TotalBytes: 26 << 30, ApproxVRAMGB: 29.9},
		{Quant: "F32", TotalBytes: 100 << 30, ApproxVRAMGB: 115.0},
	}

	// 24 GB GPU (~22.1 GB budget) should pick Q4_K_M (17.3 <= 22.1, Q6_K=23.0 exceeds)
	best, ok := RecommendQuant(quants, 22.1)
	if !ok || best.Quant != "Q4_K_M" {
		t.Fatalf("22.1 GB budget: got %q (ok=%v), want Q4_K_M", best.Quant, ok)
	}

	// 32 GB GPU (~29.9 GB budget) should pick Q8_0
	best, ok = RecommendQuant(quants, 30.0)
	if !ok || best.Quant != "Q8_0" {
		t.Fatalf("30.0 GB budget: got %q, want Q8_0", best.Quant)
	}

	// 128 GB GPU: Q8_0 should still beat F32 due to practical LLM quality ranking
	best, ok = RecommendQuant(quants, 128.0)
	if !ok || best.Quant != "Q8_0" {
		t.Fatalf("128 GB budget: got %q, want Q8_0 (not bloated F32)", best.Quant)
	}

	// 6 GB GPU: nothing fits, falls back to smallest (Q2_K)
	best, ok = RecommendQuant(quants, 6.0)
	if !ok || best.Quant != "Q2_K" {
		t.Fatalf("6 GB budget: got %q, want smallest Q2_K", best.Quant)
	}
}

func TestClassifyFit(t *testing.T) {
	prof := Profile{TotalVRAMGB: 16, EffectiveBudgetGB: 14.7, SystemRAMGB: 64}
	if got := prof.ClassifyFit(12.0); got != FitGreat {
		t.Fatalf("want FitGreat, got %s", got)
	}
	if got := prof.ClassifyFit(30.0); got != FitTight {
		t.Fatalf("want FitTight (partial CPU offload), got %s", got)
	}
	if got := prof.ClassifyFit(80.0); got != FitTooBig {
		t.Fatalf("want FitTooBig, got %s", got)
	}
}

func TestEstimateTokPerSecAndSafeContext(t *testing.T) {
	prof := Profile{
		TotalVRAMGB:       24.0,
		EffectiveBudgetGB: 22.1,
		SystemRAMGB:       64.0,
		BandwidthGBs:      1008.0, // RTX 4090
	}
	tps := prof.EstimateTokPerSec(15 << 30) // 15 GB Q4_K_M model
	if tps < 40 || tps > 60 {
		t.Fatalf("expected ~48 tok/s for 15 GB on RTX 4090, got %.1f", tps)
	}
	if ctx := prof.EstimateSafeContext(15 << 30); ctx != "32k" {
		t.Fatalf("expected 32k safe context with ~7 GB headroom, got %q", ctx)
	}
}

func TestDetectHostProfile(t *testing.T) {
	prof := Detect()
	t.Logf("Detected vendor=%s vram=%.1fGB ram=%.1fGB summary=%s",
		prof.PrimaryVendor(), prof.TotalVRAMGB, prof.SystemRAMGB, prof.Summary)
	if prof.Summary == "" {
		t.Fatal("expected non-empty hardware summary")
	}
}
