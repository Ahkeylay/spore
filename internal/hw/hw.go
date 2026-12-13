package hw

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"spore/internal/manifest"
)

// GPU represents one detected graphics accelerator.
type GPU struct {
	Name   string
	VRAMGB float64
}

// Profile describes the host's detected GPU VRAM and system RAM.
type Profile struct {
	GPUs              []GPU
	TotalVRAMGB       float64
	SystemRAMGB       float64
	EffectiveBudgetGB float64 // usable memory budget for model + KV cache
	BandwidthGBs      float64 // estimated effective memory bandwidth in GB/s
	UnifiedMemory     bool
	Summary           string
}

// PrimaryVendor returns "NVIDIA", "AMD", "Apple", "Intel", "GPU", or "CPU".
func (p Profile) PrimaryVendor() string {
	if p.UnifiedMemory {
		return "Apple"
	}
	for _, g := range p.GPUs {
		u := strings.ToUpper(g.Name)
		switch {
		case strings.Contains(u, "NVIDIA") || strings.Contains(u, "GEFORCE") || strings.Contains(u, "RTX") || strings.Contains(u, "GTX") || strings.Contains(u, "QUADRO") || strings.Contains(u, "TESLA"):
			return "NVIDIA"
		case strings.Contains(u, "AMD") || strings.Contains(u, "RADEON") || strings.Contains(u, "INSTINCT"):
			return "AMD"
		case strings.Contains(u, "INTEL") || strings.Contains(u, "ARC"):
			return "Intel"
		}
	}
	if len(p.GPUs) > 0 || p.TotalVRAMGB > 0 {
		return "GPU"
	}
	return "CPU"
}

// FitLevel classifies how well a quant's estimated VRAM fits the host hardware.
type FitLevel string

const (
	FitGreat   FitLevel = "fits"
	FitTight   FitLevel = "tight"
	FitTooBig  FitLevel = "exceeds"
	FitUnknown FitLevel = "unknown"
)

// Detect probes GPU VRAM (NVIDIA, AMD ROCm, Apple Silicon unified memory) and
// system RAM using fast, zero-CGO OS probes with short timeouts.
func Detect() Profile {
	p := Profile{
		SystemRAMGB: detectSystemRAMGB(),
	}

	// 1. NVIDIA via nvidia-smi
	if gpus := detectNvidiaGPUs(); len(gpus) > 0 {
		p.GPUs = gpus
		for _, g := range gpus {
			p.TotalVRAMGB += g.VRAMGB
		}
		p.EffectiveBudgetGB = round1(p.TotalVRAMGB * 0.92) // leave ~8% for display/CUDA context
		p.BandwidthGBs = estimateNvidiaBandwidth(gpus)
		p.Summary = formatGPUSummary(gpus, p.TotalVRAMGB, p.SystemRAMGB)
		return p
	}

	// 2. AMD ROCm via rocm-smi (Linux)
	if gpus := detectAMDGPUs(); len(gpus) > 0 {
		p.GPUs = gpus
		for _, g := range gpus {
			p.TotalVRAMGB += g.VRAMGB
		}
		p.EffectiveBudgetGB = round1(p.TotalVRAMGB * 0.92)
		p.BandwidthGBs = estimateAMDBandwidth(gpus)
		p.Summary = formatGPUSummary(gpus, p.TotalVRAMGB, p.SystemRAMGB)
		return p
	}

	// 2b. Native OS GPU detection (Windows DXGI for AMD Radeon / Intel Arc / NVIDIA,
	// and Linux sysfs DRM for AMD/Intel GPUs without rocm-smi).
	if gpus := detectOSGPUs(); len(gpus) > 0 {
		p.GPUs = gpus
		for _, g := range gpus {
			p.TotalVRAMGB += g.VRAMGB
		}
		p.EffectiveBudgetGB = round1(p.TotalVRAMGB * 0.92)
		switch p.PrimaryVendor() {
		case "NVIDIA":
			p.BandwidthGBs = estimateNvidiaBandwidth(gpus)
		case "AMD":
			p.BandwidthGBs = estimateAMDBandwidth(gpus)
		default:
			p.BandwidthGBs = 320 * float64(len(gpus))
		}
		p.Summary = formatGPUSummary(gpus, p.TotalVRAMGB, p.SystemRAMGB)
		return p
	}

	// 3. Apple Silicon unified memory (macOS arm64 typically allows ~75% wired GPU memory)
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && p.SystemRAMGB > 0 {
		p.UnifiedMemory = true
		p.TotalVRAMGB = round1(p.SystemRAMGB * 0.75)
		p.EffectiveBudgetGB = p.TotalVRAMGB
		p.BandwidthGBs = estimateAppleBandwidth(p.SystemRAMGB)
		p.Summary = fmt.Sprintf("Apple Silicon Unified Memory (%.0f GB RAM, ~%.1f GB GPU budget)", p.SystemRAMGB, p.EffectiveBudgetGB)
		return p
	}

	// 4. CPU-only fallback: use ~75% of system RAM
	if p.SystemRAMGB > 0 {
		p.EffectiveBudgetGB = round1(p.SystemRAMGB * 0.75)
		p.BandwidthGBs = 55 // typical dual-channel DDR4/DDR5 effective bandwidth
		p.Summary = fmt.Sprintf("CPU / System RAM (%.1f GB total, ~%.1f GB budget)", p.SystemRAMGB, p.EffectiveBudgetGB)
	} else {
		p.Summary = "Unknown hardware"
	}
	return p
}

// EstimateTokPerSec returns a rough decode throughput estimate (tokens/sec)
// based on memory-bandwidth-bound LLM generation.
func (p Profile) EstimateTokPerSec(totalBytes int64) float64 {
	if totalBytes <= 0 || p.BandwidthGBs <= 0 {
		return 0
	}
	sizeGB := float64(totalBytes) / (1024 * 1024 * 1024)
	if sizeGB < 0.1 {
		sizeGB = 0.1
	}
	effBW := p.BandwidthGBs * 0.72 // practical llama.cpp memory utilization
	fit := p.ClassifyFit(sizeGB * 1.15)
	if fit == FitTight {
		// Partial CPU offload drops decode speed toward system RAM bandwidth.
		effBW = math.Min(effBW*0.25, 45)
	} else if fit == FitTooBig {
		effBW = math.Min(effBW*0.1, 18)
	}
	tps := effBW / sizeGB
	if tps > 350 {
		tps = 350
	}
	return round1(tps)
}

// EstimateSafeContext estimates a comfortable context window label (e.g. "32k",
// "16k", "8k", "4k") from the remaining VRAM headroom after loading model weights.
func (p Profile) EstimateSafeContext(totalBytes int64) string {
	if totalBytes <= 0 || p.EffectiveBudgetGB <= 0 {
		return "-"
	}
	sizeGB := float64(totalBytes) / (1024 * 1024 * 1024)
	headroom := p.EffectiveBudgetGB - sizeGB
	switch {
	case headroom >= 8.0:
		return "64k+"
	case headroom >= 3.5:
		return "32k"
	case headroom >= 1.8:
		return "16k"
	case headroom >= 0.7:
		return "8k"
	case headroom >= 0.1:
		return "4k"
	default:
		return "offload"
	}
}

func estimateNvidiaBandwidth(gpus []GPU) float64 {
	var total float64
	for _, g := range gpus {
		u := strings.ToUpper(g.Name)
		var bw float64
		switch {
		case strings.Contains(u, "H200"):
			bw = 4800
		case strings.Contains(u, "H100"):
			bw = 3350
		case strings.Contains(u, "A100"):
			bw = 1935
		case strings.Contains(u, "5090"):
			bw = 1792
		case strings.Contains(u, "4090"):
			bw = 1008
		case strings.Contains(u, "3090") || strings.Contains(u, "6000 ADA"):
			bw = 936
		case strings.Contains(u, "5080"):
			bw = 960
		case strings.Contains(u, "4080"):
			bw = 717
		case strings.Contains(u, "3080"):
			bw = 760
		case strings.Contains(u, "5070"):
			bw = 672
		case strings.Contains(u, "4070 TI") || strings.Contains(u, "4070 SUPER"):
			bw = 504
		case strings.Contains(u, "4070"):
			bw = 504
		case strings.Contains(u, "3070") || strings.Contains(u, "3060 TI"):
			bw = 448
		case strings.Contains(u, "3060"):
			bw = 360
		case strings.Contains(u, "4060"):
			bw = 272
		case strings.Contains(u, "L40"):
			bw = 864
		case strings.Contains(u, "L4") || strings.Contains(u, "T4"):
			bw = 300
		default:
			if g.VRAMGB >= 24 {
				bw = 800
			} else if g.VRAMGB >= 12 {
				bw = 400
			} else {
				bw = 256
			}
		}
		total += bw
	}
	return total
}

func estimateAMDBandwidth(gpus []GPU) float64 {
	var total float64
	for _, g := range gpus {
		u := strings.ToUpper(g.Name)
		var bw float64
		switch {
		case strings.Contains(u, "7900 XTX"):
			bw = 960
		case strings.Contains(u, "7900 XT"):
			bw = 800
		case strings.Contains(u, "7900 GRE") || strings.Contains(u, "9070"):
			bw = 640
		case strings.Contains(u, "7800 XT"):
			bw = 624
		case strings.Contains(u, "7700 XT"):
			bw = 432
		case strings.Contains(u, "6950") || strings.Contains(u, "6900") || strings.Contains(u, "6800"):
			bw = 512
		case strings.Contains(u, "6750") || strings.Contains(u, "6700"):
			bw = 384
		case strings.Contains(u, "7600") || strings.Contains(u, "6600") || strings.Contains(u, "6650"):
			bw = 288
		default:
			if g.VRAMGB >= 20 {
				bw = 800
			} else if g.VRAMGB >= 12 {
				bw = 480
			} else {
				bw = 288
			}
		}
		total += bw
	}
	return total
}

func estimateAppleBandwidth(ramGB float64) float64 {
	switch {
	case ramGB >= 128:
		return 546 // Max / Ultra tier
	case ramGB >= 48:
		return 400 // Max tier
	case ramGB >= 24:
		return 200 // Pro tier
	default:
		return 120 // Base M-series
	}
}

// ClassifyFit compares a quant's estimated VRAM requirement to the host budget.
func (p Profile) ClassifyFit(approxVRAMGB float64) FitLevel {
	if p.EffectiveBudgetGB <= 0 || approxVRAMGB < 0 {
		return FitUnknown
	}
	if approxVRAMGB <= p.EffectiveBudgetGB {
		return FitGreat
	}
	// If it fits within total system RAM (partial CPU offload), mark as tight.
	if p.SystemRAMGB > 0 && approxVRAMGB <= p.SystemRAMGB*0.85 {
		return FitTight
	}
	return FitTooBig
}

// RecommendQuant picks the best-fitting quant from summaries for the given memory
// budget. Strategy:
//   - Among quants whose ApproxVRAMGB <= budgetGB, pick the highest-quality
//     (largest TotalBytes, breaking ties toward standard K-quants like Q4_K_M/Q6_K/Q8_0).
//   - If nothing fits completely within budgetGB, fall back to the smallest quant
//     available so the user still gets a runnable option.
func RecommendQuant(quants []manifest.QuantSummary, budgetGB float64) (manifest.QuantSummary, bool) {
	if len(quants) == 0 {
		return manifest.QuantSummary{}, false
	}
	if budgetGB <= 0 {
		// No hardware info: prefer Q4_K_M if present, else median quant.
		for _, q := range quants {
			if strings.EqualFold(q.Quant, "Q4_K_M") {
				return q, true
			}
		}
		return quants[len(quants)/2], true
	}

	var fits []manifest.QuantSummary
	for _, q := range quants {
		vram := q.ApproxVRAMGB
		if vram <= 0 && q.TotalBytes > 0 {
			vram = (float64(q.TotalBytes) / (1024 * 1024 * 1024)) * 1.15
		}
		if vram <= budgetGB {
			fits = append(fits, q)
		}
	}

	if len(fits) > 0 {
		// Prefer highest fidelity that fits; cap unnecessary FP32 bloat if Q8_0/BF16/F16 also fit
		// by sorting by TotalBytes descending, with Q8_0/Q6_K/Q5_K_M/Q4_K_M preferred over FP32.
		sort.Slice(fits, func(i, j int) bool {
			qi, qj := quantQualityScore(fits[i]), quantQualityScore(fits[j])
			if qi != qj {
				return qi > qj
			}
			return fits[i].TotalBytes > fits[j].TotalBytes
		})
		return fits[0], true
	}

	// Nothing fits inside VRAM budget; pick the smallest quant.
	smallest := quants[0]
	for _, q := range quants[1:] {
		if q.TotalBytes < smallest.TotalBytes {
			smallest = q
		}
	}
	return smallest, true
}

// quantQualityScore ranks practical inference fidelity when multiple quants fit
// in memory. Q8_0 / BF16 / F16 sit at the top; FP32 is slightly penalized vs
// Q8_0/BF16 because it doubles bandwidth for negligible LLM quality gain.
func quantQualityScore(q manifest.QuantSummary) int {
	u := strings.ToUpper(q.Quant)
	switch {
	case u == "Q8_0" || u == "UD-Q8_K_XL" || u == "Q8_K_XL":
		return 95
	case u == "BF16" || u == "F16" || u == "FP16":
		return 92
	case strings.Contains(u, "Q6_K"):
		return 88
	case strings.Contains(u, "Q5_K_M") || strings.Contains(u, "Q5_K_L") || strings.Contains(u, "Q5_K_XL"):
		return 82
	case strings.Contains(u, "Q5_K") || u == "Q5_1" || u == "Q5_0":
		return 78
	case u == "F32" || u == "FP32":
		return 75
	case strings.Contains(u, "Q4_K_M") || strings.Contains(u, "Q4_K_XL") || strings.Contains(u, "Q4_K_L"):
		return 72
	case strings.Contains(u, "MXFP4") || strings.Contains(u, "IQ4_NL") || strings.Contains(u, "IQ4_XS"):
		return 68
	case strings.Contains(u, "Q4_K_S") || strings.HasPrefix(u, "Q4_"):
		return 64
	case strings.Contains(u, "Q3_K_L") || strings.Contains(u, "Q3_K_XL") || strings.Contains(u, "Q3_K_M"):
		return 55
	case strings.Contains(u, "IQ3_") || strings.Contains(u, "Q3_"):
		return 50
	case strings.Contains(u, "Q2_K") || strings.Contains(u, "IQ2_"):
		return 40
	case strings.Contains(u, "IQ1_") || strings.Contains(u, "TQ"):
		return 30
	default:
		return 60
	}
}

func formatGPUSummary(gpus []GPU, totalVRAM, sysRAM float64) string {
	var label string
	if len(gpus) == 1 {
		label = fmt.Sprintf("%s (%.1f GB VRAM)", gpus[0].Name, gpus[0].VRAMGB)
	} else {
		label = fmt.Sprintf("%dx GPU (%s, %.1f GB total VRAM)", len(gpus), gpus[0].Name, totalVRAM)
	}
	if sysRAM > 0 {
		label += fmt.Sprintf(" | %.0f GB RAM", sysRAM)
	}
	return label
}

func runQuick(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func detectNvidiaGPUs() []GPU {
	candidates := []string{"nvidia-smi"}
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			`C:\Windows\System32\nvidia-smi.exe`,
			`C:\Program Files\NVIDIA Corporation\NVSMI\nvidia-smi.exe`,
		)
	}
	for _, bin := range candidates {
		if out, err := runQuick(bin, "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"); err == nil {
			if gpus := parseNvidiaSMI(out); len(gpus) > 0 {
				return gpus
			}
		}
	}
	return nil
}

func parseNvidiaSMI(out string) []GPU {
	var gpus []GPU
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		mib, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err != nil || mib <= 0 {
			continue
		}
		gpus = append(gpus, GPU{
			Name:   name,
			VRAMGB: round1(mib / 1024.0),
		})
	}
	return gpus
}

func detectAMDGPUs() []GPU {
	out, err := runQuick("rocm-smi", "--showmeminfo", "vram", "--csv")
	if err != nil {
		return nil
	}
	var gpus []GPU
	for i, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if i == 0 || line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			continue
		}
		bytesVal, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err != nil || bytesVal <= 0 {
			continue
		}
		gpus = append(gpus, GPU{
			Name:   "AMD ROCm GPU (" + strings.TrimSpace(parts[0]) + ")",
			VRAMGB: round1(bytesVal / (1024 * 1024 * 1024)),
		})
	}
	return gpus
}

func detectSystemRAMGB() float64 {
	switch runtime.GOOS {
	case "linux":
		b, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0
		}
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if kb, err := strconv.ParseFloat(fields[1], 64); err == nil {
						return round1(kb / (1024 * 1024))
					}
				}
			}
		}
	case "darwin":
		if out, err := runQuick("sysctl", "-n", "hw.memsize"); err == nil {
			if bytesVal, err := strconv.ParseFloat(strings.TrimSpace(out), 64); err == nil {
				return round1(bytesVal / (1024 * 1024 * 1024))
			}
		}
	case "windows":
		return detectWindowsRAMGB()
	}
	return 0
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
