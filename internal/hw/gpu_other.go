//go:build !windows

package hw

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// detectOSGPUs reads Linux sysfs DRM nodes for AMD/Intel GPUs when rocm-smi
// is not installed (e.g. standard Mesa RADV / Vulkan setups).
func detectOSGPUs() []GPU {
	if runtime.GOOS != "linux" {
		return nil
	}
	cards, _ := filepath.Glob("/sys/class/drm/card*/device")
	var out []GPU
	for _, dev := range cards {
		vramBytesRaw, err := os.ReadFile(filepath.Join(dev, "mem_info_vram_total"))
		if err != nil {
			continue
		}
		vramBytes, err := strconv.ParseUint(strings.TrimSpace(string(vramBytesRaw)), 10, 64)
		if err != nil || vramBytes < 1024*1024*1024 {
			continue
		}
		vendorRaw, _ := os.ReadFile(filepath.Join(dev, "vendor"))
		vendor := strings.ToLower(strings.TrimSpace(string(vendorRaw)))
		name := "Discrete GPU"
		switch vendor {
		case "0x1002":
			name = "AMD Radeon GPU"
		case "0x8086":
			name = "Intel Arc GPU"
		case "0x10de":
			name = "NVIDIA GPU"
		}
		out = append(out, GPU{
			Name:   name,
			VRAMGB: round1(float64(vramBytes) / (1024 * 1024 * 1024)),
		})
	}
	return out
}
