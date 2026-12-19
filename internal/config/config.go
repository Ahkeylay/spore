package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"spore/internal/hw"
)

// GlobalConfig stores user-wide Spore preferences in ~/.spore/config.json.
type GlobalConfig struct {
	// UploadCapMBps is the global background seeding upload cap in MB/s (0 = unlimited).
	UploadCapMBps float64 `json:"upload_cap_mbps"`
	// AutoSeed controls whether `spore run` / `spore chat` seed in the background.
	AutoSeed bool `json:"auto_seed"`
	// DefaultThinkingMode controls how reasoning models display thoughts:
	// "collapse" (pi-style summary bar + /think), "show" (stream live), or "off".
	DefaultThinkingMode string `json:"default_thinking_mode"`
	// PreferredBackend controls `spore setup`: "auto", "cuda", "vulkan", or "cpu".
	PreferredBackend string `json:"preferred_backend"`
	// SaveDir is the default directory where Spore saves downloaded models.
	// Empty defaults to ~/.cache/spore. Can be pointed directly at LM Studio's
	// models directory (~/.lmstudio/models/spore) for seamless write-back.
	SaveDir          string `json:"save_dir,omitempty"`
	SaveDirConfirmed bool   `json:"save_dir_confirmed,omitempty"`
	// IndexMirrors is an ordered multi-mirror fallback list of static manifest
	// indexes (GitHub, Codeberg, IPFS gateway, self-hosted HTTP, or local dirs).
	IndexMirrors []string `json:"index_mirrors,omitempty"`
}

// DefaultIndexMirrors returns the built-in multi-mirror fallback cascade so
// Spore never depends on a single host or platform.
var DefaultIndexMirrors = []string{
	"https://raw.githubusercontent.com/Ahkeylay/spore-index/main",
	"https://ahkeylay.github.io/spore-index",
}

// EffectiveIndexSpec returns a comma-separated mirror list from $SPORE_INDEX,
// saved IndexMirrors, or DefaultIndexMirrors.
func (g GlobalConfig) EffectiveIndexSpec() string {
	if env := strings.TrimSpace(os.Getenv("SPORE_INDEX")); env != "" {
		return env
	}
	if len(g.IndexMirrors) > 0 {
		var clean []string
		for _, m := range g.IndexMirrors {
			if s := strings.TrimSpace(m); s != "" {
				clean = append(clean, s)
			}
		}
		if len(clean) > 0 {
			return strings.Join(clean, ",")
		}
	}
	return strings.Join(DefaultIndexMirrors, ",")
}

// ModelPreset stores per-model inference tuning in ~/.spore/model_configs.json.
type ModelPreset struct {
	ModelKey      string  `json:"model_key"`
	AutoTune      bool    `json:"auto_tune"`
	ContextSize   int     `json:"context_size"`
	GPULayers     int     `json:"gpu_layers"`     // 999 = all layers, 0 = CPU only, -1 = auto
	FlashAttn     string  `json:"flash_attn"`     // "on", "off", "auto"
	KVCacheType   string  `json:"kv_cache_type"`  // "f16", "q8_0", "q4_0"
	Threads       int     `json:"threads"`        // 0 = auto
	Temperature   float64 `json:"temperature"`
	TopP          float64 `json:"top_p"`
	TopK          int     `json:"top_k"`
	RepeatPenalty float64 `json:"repeat_penalty"`
	MaxTokens     int     `json:"max_tokens"`     // 0 = unlimited
	ThinkingMode  string  `json:"thinking_mode"`  // "collapse", "show", "off"
	SystemPrompt  string  `json:"system_prompt"`
	UpdatedAt     string  `json:"updated_at,omitempty"`
}

// EffectiveSaveDir returns the configured SaveDir or the default ~/.cache/spore.
func (g GlobalConfig) EffectiveSaveDir() string {
	if s := strings.TrimSpace(g.SaveDir); s != "" {
		return s
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cache", "spore")
	}
	return filepath.Join(".", ".spore-cache")
}

// DetectLMStudioModelsDir returns LM Studio's models folder if installed on this machine.
func DetectLMStudioModelsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	cands := []string{
		filepath.Join(home, ".lmstudio", "models"),
		filepath.Join(home, ".cache", "lm-studio", "models"),
	}
	if runtime.GOOS == "darwin" {
		cands = append(cands, filepath.Join(home, "Library", "Caches", "lm-studio", "models"))
	}
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			cands = append(cands, filepath.Join(local, "LM Studio", "models"))
		}
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return ""
}

// DefaultGlobal returns sensible defaults for new users.
func DefaultGlobal() GlobalConfig {
	return GlobalConfig{
		UploadCapMBps:       2.0,
		AutoSeed:            true,
		DefaultThinkingMode: "collapse",
		PreferredBackend:    "auto",
	}
}

// UploadCapKBps converts the human-friendly MB/s setting into KB/s for the
// BitTorrent engine (0 = unlimited).
func (g GlobalConfig) UploadCapKBps() int {
	if g.UploadCapMBps <= 0 {
		return 0
	}
	kbps := int(math.Round(g.UploadCapMBps * 1024.0))
	if kbps < 1 {
		return 1
	}
	return kbps
}

// FormatUploadCap renders the upload cap cleanly (e.g. "2.0 MB/s" or "Unlimited").
func FormatUploadCap(mbps float64) string {
	if mbps <= 0 {
		return "Unlimited"
	}
	if mbps == math.Trunc(mbps) {
		return fmt.Sprintf("%.0f MB/s", mbps)
	}
	return fmt.Sprintf("%.1f MB/s", mbps)
}

func configDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".spore"), nil
}

// GlobalPath returns ~/.spore/config.json.
func GlobalPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// ModelConfigsPath returns ~/.spore/model_configs.json.
func ModelConfigsPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "model_configs.json"), nil
}

// LoadGlobal loads ~/.spore/config.json, returning defaults if missing.
func LoadGlobal() GlobalConfig {
	cfg := DefaultGlobal()
	p, err := GlobalPath()
	if err != nil {
		return cfg
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(b, &cfg)
	if cfg.UploadCapMBps < 0 {
		cfg.UploadCapMBps = 0
	}
	if cfg.DefaultThinkingMode == "" {
		cfg.DefaultThinkingMode = "collapse"
	}
	if cfg.PreferredBackend == "" {
		cfg.PreferredBackend = "auto"
	}
	return cfg
}

// SaveGlobal atomically writes ~/.spore/config.json.
func SaveGlobal(cfg GlobalConfig) error {
	p, err := GlobalPath()
	if err != nil {
		return err
	}
	if cfg.UploadCapMBps < 0 {
		cfg.UploadCapMBps = 0
	}
	if cfg.DefaultThinkingMode == "" {
		cfg.DefaultThinkingMode = "collapse"
	}
	if cfg.PreferredBackend == "" {
		cfg.PreferredBackend = "auto"
	}
	return writeJSONAtomic(p, cfg)
}

// NormalizeModelKey produces a stable lookup key for a model path or ID.
func NormalizeModelKey(modelPathOrID string) string {
	s := strings.TrimSpace(modelPathOrID)
	if s == "" {
		return ""
	}
	// If it looks like a local file path, key by its lowercase filename so moving
	// folders or launching via full path vs TUI resolves the same saved preset.
	if strings.ContainsAny(s, `\/`) && (strings.HasSuffix(strings.ToLower(s), ".gguf") || strings.Contains(s, "sha256-")) {
		s = filepath.Base(strings.ReplaceAll(s, `\`, "/"))
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// LoadAllModelPresets returns all saved per-model configs keyed by normalized model key.
func LoadAllModelPresets() map[string]ModelPreset {
	out := make(map[string]ModelPreset)
	p, err := ModelConfigsPath()
	if err != nil {
		return out
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

// LoadModelPreset loads a saved preset for modelKey if one exists.
func LoadModelPreset(modelPathOrID string) (ModelPreset, bool) {
	key := NormalizeModelKey(modelPathOrID)
	if key == "" {
		return ModelPreset{}, false
	}
	all := LoadAllModelPresets()
	preset, ok := all[key]
	if !ok {
		return ModelPreset{}, false
	}
	return normalizePreset(preset, key), true
}

// SaveModelPreset persists a tuned preset for a model into ~/.spore/model_configs.json.
func SaveModelPreset(modelPathOrID string, preset ModelPreset) error {
	key := NormalizeModelKey(modelPathOrID)
	if key == "" {
		return fmt.Errorf("empty model key")
	}
	p, err := ModelConfigsPath()
	if err != nil {
		return err
	}
	all := LoadAllModelPresets()
	preset = normalizePreset(preset, key)
	preset.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	all[key] = preset
	return writeJSONAtomic(p, all)
}

// DeleteModelPreset removes a saved preset so the model returns to Auto-Tune.
func DeleteModelPreset(modelPathOrID string) error {
	key := NormalizeModelKey(modelPathOrID)
	if key == "" {
		return nil
	}
	p, err := ModelConfigsPath()
	if err != nil {
		return err
	}
	all := LoadAllModelPresets()
	if _, ok := all[key]; !ok {
		return nil
	}
	delete(all, key)
	return writeJSONAtomic(p, all)
}

func normalizePreset(p ModelPreset, key string) ModelPreset {
	p.ModelKey = key
	if p.ContextSize <= 0 {
		p.ContextSize = 8192
	}
	if p.FlashAttn == "" {
		p.FlashAttn = "on"
	}
	if p.KVCacheType == "" {
		p.KVCacheType = "f16"
	}
	if p.TopP <= 0 || p.TopP > 1 {
		p.TopP = 0.9
	}
	if p.TopK < 0 {
		p.TopK = 40
	}
	if p.RepeatPenalty <= 0 {
		p.RepeatPenalty = 1.1
	}
	if p.ThinkingMode == "" {
		p.ThinkingMode = "collapse"
	}
	if strings.TrimSpace(p.SystemPrompt) == "" {
		p.SystemPrompt = "You are a helpful, concise assistant."
	}
	return p
}

// OptimalCPUThreads returns a sensible thread count that avoids pegging 100% CPU
// on hybrid P+E core or SMT/Hyper-Threading desktops while keeping prompt eval fast.
func OptimalCPUThreads(numLogical int) int {
	if numLogical <= 0 {
		numLogical = runtime.NumCPU()
	}
	t := numLogical / 2
	if t < 2 {
		t = 2
	}
	if t > 12 {
		t = 12
	}
	if t > numLogical {
		t = numLogical
	}
	return t
}

// AutoTune computes optimal, zero-config inference settings for the user's actual
// hardware and model file size so non-technical users get fast GPU offload,
// bounded context (preventing 256K-context VRAM OOM -> CPU spill), and smooth CPU usage.
func AutoTune(prof hw.Profile, modelPathOrID string, modelSizeBytes int64, global GlobalConfig) ModelPreset {
	key := NormalizeModelKey(modelPathOrID)
	modelGB := float64(modelSizeBytes) / (1024 * 1024 * 1024)
	if modelGB <= 0 {
		modelGB = 2.0
	}

	threads := OptimalCPUThreads(runtime.NumCPU())
	thinkMode := global.DefaultThinkingMode
	if thinkMode == "" {
		thinkMode = "collapse"
	}

	preset := ModelPreset{
		ModelKey:      key,
		AutoTune:      true,
		ContextSize:   8192,
		GPULayers:     0,
		FlashAttn:     "auto",
		KVCacheType:   "f16",
		Threads:       threads,
		Temperature:   0.7,
		TopP:          0.9,
		TopK:          40,
		RepeatPenalty: 1.1,
		MaxTokens:     0,
		ThinkingMode:  thinkMode,
		SystemPrompt:  "You are a helpful, concise assistant.",
	}

	vendor := prof.PrimaryVendor()
	hasGPU := vendor != "" && vendor != "CPU" && prof.TotalVRAMGB > 0
	if !hasGPU {
		// CPU-only machine: keep context modest so RAM & prompt prefill stay snappy.
		preset.GPULayers = 0
		preset.FlashAttn = "auto"
		if prof.SystemRAMGB >= 24 && modelGB <= 6 {
			preset.ContextSize = 8192
		} else {
			preset.ContextSize = 4096
		}
		return preset
	}

	// GPU available (NVIDIA, AMD, or Apple Silicon unified memory).
	// Leave ~0.8 GB reserve for OS/compositor/compute scratch buffers.
	budget := prof.TotalVRAMGB
	if prof.UnifiedMemory && prof.EffectiveBudgetGB > 0 {
		budget = prof.EffectiveBudgetGB
	}
	usable := budget - 0.8
	if usable < 1.0 {
		usable = budget * 0.85
	}

	preset.FlashAttn = "on"

	if modelGB*1.12 <= usable {
		// Entire model fits comfortably on GPU!
		preset.GPULayers = 999
		spare := usable - modelGB*1.12
		switch {
		case spare >= 10.0:
			preset.ContextSize = 32768
			preset.KVCacheType = "f16"
		case spare >= 3.5:
			preset.ContextSize = 16384
			preset.KVCacheType = "f16"
		case spare >= 1.5:
			preset.ContextSize = 8192
			preset.KVCacheType = "q8_0"
		default:
			preset.ContextSize = 4096
			preset.KVCacheType = "q8_0"
		}
	} else if usable >= 2.0 {
		// Partial GPU offload: fit as many layers as safely fit in VRAM without OOM.
		ratio := (usable - 0.8) / (modelGB * 1.15)
		if ratio < 0.1 {
			ratio = 0.1
		}
		if ratio > 0.9 {
			ratio = 0.9
		}
		// Estimate ~36 layers as a safe middle ground across 7B-32B architectures.
		preset.GPULayers = int(math.Round(36.0 * ratio))
		if preset.GPULayers < 4 {
			preset.GPULayers = 4
		}
		preset.ContextSize = 8192
		preset.KVCacheType = "q8_0"
	} else {
		preset.GPULayers = 0
		preset.ContextSize = 4096
	}

	return preset
}

// ResolvePreset returns the user's saved preset for modelPathOrID if one exists
// (and isn't explicitly set to AutoTune), otherwise computes AutoTune.
func ResolvePreset(prof hw.Profile, modelPathOrID string, modelSizeBytes int64, global GlobalConfig) (ModelPreset, bool) {
	if saved, ok := LoadModelPreset(modelPathOrID); ok {
		if saved.AutoTune {
			auto := AutoTune(prof, modelPathOrID, modelSizeBytes, global)
			// Keep user's custom system prompt or thinking mode if they saved them.
			if saved.SystemPrompt != "" {
				auto.SystemPrompt = saved.SystemPrompt
			}
			if saved.ThinkingMode != "" {
				auto.ThinkingMode = saved.ThinkingMode
			}
			return auto, true
		}
		return saved, true
	}
	return AutoTune(prof, modelPathOrID, modelSizeBytes, global), false
}

// ServerArgs converts a ModelPreset into llama-server CLI flags.
func (p ModelPreset) ServerArgs() []string {
	var args []string
	if p.ContextSize > 0 {
		args = append(args, "-c", fmt.Sprintf("%d", p.ContextSize))
	}
	if p.GPULayers >= 0 {
		args = append(args, "-ngl", fmt.Sprintf("%d", p.GPULayers))
	}
	if p.Threads > 0 {
		args = append(args, "-t", fmt.Sprintf("%d", p.Threads))
	}
	switch strings.ToLower(p.FlashAttn) {
	case "on", "off", "auto":
		args = append(args, "--flash-attn", strings.ToLower(p.FlashAttn))
	}
	if kv := strings.ToLower(strings.TrimSpace(p.KVCacheType)); kv != "" && kv != "f16" {
		args = append(args, "-ctk", kv, "-ctv", kv)
	}
	// Enable Jinja chat templates and native reasoning parsing so thinking models
	// (Qwen3/3.5, DeepSeek-R1, etc.) cleanly stream delta.reasoning_content.
	args = append(args, "--jinja")
	if strings.EqualFold(p.ThinkingMode, "off") {
		args = append(args, "--reasoning-budget", "0")
	}
	return args
}

// SummaryLine renders a concise 1-line description of the preset for the UI.
func (p ModelPreset) SummaryLine() string {
	gpuStr := fmt.Sprintf("GPU %d layers", p.GPULayers)
	if p.GPULayers >= 99 {
		gpuStr = "GPU all layers"
	} else if p.GPULayers == 0 {
		gpuStr = "CPU only"
	}
	kvPart := ""
	if p.KVCacheType != "" && p.KVCacheType != "f16" {
		kvPart = " · kv " + p.KVCacheType
	}
	return fmt.Sprintf("%s · ctx %d · fa %s%s · %dt · temp %.2g · think %s",
		gpuStr, p.ContextSize, p.FlashAttn, kvPart, p.Threads, p.Temperature, p.ThinkingMode)
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(path, b, 0o600)
	}
	return nil
}
