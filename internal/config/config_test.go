package config

import (
	"strings"
	"testing"

	"spore/internal/hw"
)

func TestGlobalConfigRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	def := LoadGlobal()
	if def.UploadCapMBps != 2.0 || def.UploadCapKBps() != 2048 {
		t.Fatalf("unexpected default upload cap: %+v", def)
	}
	if def.DefaultThinkingMode != "collapse" {
		t.Fatalf("unexpected default thinking mode: %q", def.DefaultThinkingMode)
	}

	def.UploadCapMBps = 5.5
	def.AutoSeed = false
	def.PreferredBackend = "cuda"
	if err := SaveGlobal(def); err != nil {
		t.Fatalf("SaveGlobal: %v", err)
	}
	got := LoadGlobal()
	if got.UploadCapMBps != 5.5 || got.AutoSeed != false || got.PreferredBackend != "cuda" {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	if got.UploadCapKBps() != 5632 {
		t.Fatalf("expected 5632 KB/s, got %d", got.UploadCapKBps())
	}
}

func TestModelPresetRoundTripAndNormalize(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	p := ModelPreset{
		AutoTune:      false,
		ContextSize:   16384,
		GPULayers:     999,
		FlashAttn:     "on",
		KVCacheType:   "q8_0",
		Threads:       6,
		Temperature:   0.6,
		TopP:          0.95,
		TopK:          20,
		RepeatPenalty: 1.05,
		ThinkingMode:  "show",
		SystemPrompt:  "Be terse.",
	}
	if err := SaveModelPreset(`C:\Users\Owner\.lmstudio\models\Qwen3.5-0.8B-Q8_0.gguf`, p); err != nil {
		t.Fatalf("SaveModelPreset: %v", err)
	}
	got, ok := LoadModelPreset("Qwen3.5-0.8B-Q8_0.gguf")
	if !ok {
		t.Fatal("expected saved preset to match by filename")
	}
	if got.ContextSize != 16384 || got.KVCacheType != "q8_0" || got.ThinkingMode != "show" {
		t.Fatalf("preset mismatch: %+v", got)
	}
	args := strings.Join(got.ServerArgs(), " ")
	for _, want := range []string{"-c 16384", "-ngl 999", "-t 6", "--flash-attn on", "-ctk q8_0", "--jinja"} {
		if !strings.Contains(args, want) {
			t.Errorf("ServerArgs missing %q: %s", want, args)
		}
	}

	if err := DeleteModelPreset("Qwen3.5-0.8B-Q8_0.gguf"); err != nil {
		t.Fatalf("DeleteModelPreset: %v", err)
	}
	if _, ok := LoadModelPreset("Qwen3.5-0.8B-Q8_0.gguf"); ok {
		t.Fatal("expected preset to be deleted")
	}
}

func TestAutoTune_GPUAndCPU(t *testing.T) {
	g := DefaultGlobal()

	gpuProf := hw.Profile{
		GPUs:        []hw.GPU{{Name: "NVIDIA GeForce RTX 4070", VRAMGB: 12.0}},
		TotalVRAMGB: 12.0,
		SystemRAMGB: 32.0,
	}
	small := AutoTune(gpuProf, "Qwen3.5-0.8B-Q8_0.gguf", 943*1024*1024, g)
	if small.GPULayers != 999 || small.FlashAttn != "on" || small.ContextSize < 16384 {
		t.Fatalf("expected full GPU offload + large ctx for 0.9GB model on 12GB GPU: %+v", small)
	}

	huge := AutoTune(gpuProf, "Llama-70B-Q4_K_M.gguf", 40*1024*1024*1024, g)
	if huge.GPULayers <= 0 || huge.GPULayers >= 99 {
		t.Fatalf("expected partial GPU offload for 40GB model on 12GB GPU: %+v", huge)
	}
	if huge.KVCacheType != "q8_0" {
		t.Fatalf("expected q8_0 KV cache under VRAM pressure: %+v", huge)
	}

	cpuProf := hw.Profile{TotalVRAMGB: 0, SystemRAMGB: 16.0}
	cpu := AutoTune(cpuProf, "Qwen3.5-0.8B-Q8_0.gguf", 943*1024*1024, g)
	if cpu.GPULayers != 0 || cpu.ContextSize != 4096 {
		t.Fatalf("expected CPU-only preset: %+v", cpu)
	}
}
