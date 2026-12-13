package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spore/internal/config"
)

func TestStreamChatTurn_NativeReasoningAndTimings(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"reasoning_content":"Step 1: "}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"reasoning_content":"check facts."}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Hello "}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"**world**!"}}],"timings":{"prompt_n":12,"predicted_n":2,"predicted_per_second":88.5}}`)
		fmt.Fprintln(w, `data: [DONE]`)
	}))
	defer ts.Close()

	srv := &runningServer{apiBase: ts.URL, device: "Vulkan (AMD Radeon RX 7800 XT)", isGPU: true}
	preset := config.ModelPreset{ContextSize: 8192, ThinkingMode: "collapse", Temperature: 0.7, TopP: 0.9, TopK: 40, RepeatPenalty: 1.1}

	rec, err := streamChatTurn(context.Background(), srv, preset, []chatMessage{{Role: "user", Content: "hi"}}, 1)
	if err != nil {
		t.Fatalf("streamChatTurn error: %v", err)
	}
	if rec.Thinking != "Step 1: check facts." {
		t.Fatalf("unexpected thinking: %q", rec.Thinking)
	}
	if rec.Answer != "Hello **world**!" {
		t.Fatalf("unexpected answer: %q", rec.Answer)
	}
	if rec.TokensPerSec != 88.5 || rec.PromptTokens != 12 {
		t.Fatalf("unexpected metrics: %+v", rec)
	}
}

func TestStreamChatTurn_InlineThinkTagSplitAcrossChunks(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// Split <think> and </think> right across SSE chunk boundaries!
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"<thi"}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"nk>secret plan</th"}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"ink>Final answer."}}]}`)
		fmt.Fprintln(w, `data: [DONE]`)
	}))
	defer ts.Close()

	srv := &runningServer{apiBase: ts.URL, device: "GPU", isGPU: true}
	preset := config.ModelPreset{ContextSize: 4096, ThinkingMode: "collapse", Temperature: 0.7, TopP: 0.9, TopK: 40, RepeatPenalty: 1.1}

	rec, err := streamChatTurn(context.Background(), srv, preset, []chatMessage{{Role: "user", Content: "hi"}}, 1)
	if err != nil {
		t.Fatalf("streamChatTurn error: %v", err)
	}
	if rec.Thinking != "secret plan" {
		t.Fatalf("want inline thinking 'secret plan', got %q", rec.Thinking)
	}
	if rec.Answer != "Final answer." {
		t.Fatalf("want answer 'Final answer.', got %q", rec.Answer)
	}
}

func TestAppendAutoIfNoQuant(t *testing.T) {
	cases := map[string]string{
		"unsloth/Qwen3-4B-GGUF":        "unsloth/Qwen3-4B-GGUF:auto",
		"unsloth/Qwen3-4B-GGUF:Q4_K_M": "unsloth/Qwen3-4B-GGUF:Q4_K_M",
		"http://192.168.0.130:7881":    "http://192.168.0.130:7881",
		"magnet:?xt=urn:btih:abc":      "magnet:?xt=urn:btih:abc",
		"./model.gguf":                 "./model.gguf",
	}
	for in, want := range cases {
		if got := appendAutoIfNoQuant(in); got != want {
			t.Errorf("appendAutoIfNoQuant(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindSiblingMMProj(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "Qwen2.5-VL-7B-Q4_K_M.gguf")
	mmQ8 := filepath.Join(dir, "mmproj-Q8_0.gguf")
	mmBF16 := filepath.Join(dir, "mmproj-BF16.gguf")
	for _, p := range []string{model, mmQ8, mmBF16} {
		if err := os.WriteFile(p, []byte("GGUF"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := findSiblingMMProj(model)
	if !strings.HasSuffix(got, "mmproj-BF16.gguf") {
		t.Fatalf("expected mmproj-BF16.gguf, got %q", got)
	}
}
