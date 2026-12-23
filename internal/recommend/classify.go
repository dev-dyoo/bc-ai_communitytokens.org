package recommend

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/past5/communitytokens.org/internal/proto"
)

// Hardware tier classifications returned by Classify.
const (
	TierCPUOnly    = "cpu-only"
	TierEntryGPU   = "entry-gpu"
	TierMidGPU     = "mid-gpu"
	TierUnifiedMid = "unified-mid"
	TierHighMemory = "high-memory"
)

// MachineClass is the normalized hardware and OS classification used to select inference backends
// and models for a compute provider's machine.
type MachineClass struct {
	OSFamily           string `json:"os_family"` // "macos", "linux", "windows", "other"
	OSVersion          string `json:"os_version,omitempty"`
	Arch               string `json:"arch,omitempty"`
	Chip               string `json:"chip,omitempty"`
	MemoryArchitecture string `json:"memory_architecture"` // "unified", "discrete", "cpu-only"
	GPUVendor          string `json:"gpu_vendor"`          // "apple", "nvidia", "amd", "intel", "cpu"
	GPU                string `json:"gpu,omitempty"`
	GPUCount           int    `json:"gpu_count"`
	GPUCores           int    `json:"gpu_cores,omitempty"`
	SystemMemoryGB     int    `json:"system_memory_gb"`
	DiscreteVRAMGB     int    `json:"discrete_vram_gb"`
	UsableGPUMemoryGB  int    `json:"usable_gpu_memory_gb"` // budget after OS/KV headroom
	Tier               string `json:"tier"`
	Summary            string `json:"summary"`
}

var (
	vramParenRE  = regexp.MustCompile(`\((\d+)\s*GB\)`)
	gpuMultPreRE = regexp.MustCompile(`^(\d+)\s*[×xX]\s+`)
)

// Classify normalizes OS, CPU, GPU, discrete VRAM and unified-memory signals from proto.Hardware
// into a deterministic MachineClass with an explicit usable GPU memory budget.
func Classify(h proto.Hardware) MachineClass {
	osFam := classifyOSFamily(h.OS)
	vendor := normalizeVendor(h.GPUVendor, h.Chip, h.GPU, osFam)
	gpuCount, vramGB := inferGPUStats(h, vendor)
	memArch := classifyMemoryArchitecture(h.MemoryArchitecture, vendor, vramGB, h.Chip, h.GPU)

	usable := computeUsableGPUMemoryGB(h, memArch, vramGB)
	tier := classifyTier(memArch, usable, h.MemoryGB)

	c := MachineClass{
		OSFamily:           osFam,
		OSVersion:          strings.TrimSpace(h.OS),
		Arch:               strings.TrimSpace(h.Arch),
		Chip:               strings.TrimSpace(h.Chip),
		MemoryArchitecture: memArch,
		GPUVendor:          vendor,
		GPU:                strings.TrimSpace(h.GPU),
		GPUCount:           gpuCount,
		GPUCores:           h.GPUCores,
		SystemMemoryGB:     h.MemoryGB,
		DiscreteVRAMGB:     vramGB,
		UsableGPUMemoryGB:  usable,
		Tier:               tier,
	}
	c.Summary = summarizeMachine(c)
	return c
}

func classifyOSFamily(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(lower, "mac") || strings.Contains(lower, "darwin"):
		return "macos"
	case strings.Contains(lower, "win"):
		return "windows"
	case strings.Contains(lower, "linux") || strings.Contains(lower, "ubuntu") ||
		strings.Contains(lower, "debian") || strings.Contains(lower, "fedora") ||
		strings.Contains(lower, "arch") || strings.Contains(lower, "nixos"):
		return "linux"
	default:
		return "other"
	}
}

func normalizeVendor(explicit, chip, gpu, osFam string) string {
	v := strings.ToLower(strings.TrimSpace(explicit))
	switch v {
	case "apple", "nvidia", "amd", "intel":
		return v
	}
	combined := strings.ToLower(chip + " " + gpu)
	switch {
	case strings.Contains(combined, "nvidia") || strings.Contains(combined, "geforce") ||
		strings.Contains(combined, "rtx") || strings.Contains(combined, "quadro") ||
		strings.Contains(combined, "tesla") || strings.Contains(combined, "h100") ||
		strings.Contains(combined, "a100") || strings.Contains(combined, "v100"):
		return "nvidia"
	case strings.Contains(combined, "apple") && (osFam == "macos" || strings.Contains(combined, "m1") ||
		strings.Contains(combined, "m2") || strings.Contains(combined, "m3") ||
		strings.Contains(combined, "m4") || strings.Contains(combined, "m5")):
		return "apple"
	case strings.Contains(combined, "radeon") || strings.Contains(combined, "amdgpu") ||
		strings.Contains(combined, "strix halo") || strings.Contains(combined, "ryzen ai max") ||
		strings.Contains(combined, "instinct"):
		return "amd"
	case strings.Contains(combined, "intel arc") || strings.Contains(combined, "iris"):
		return "intel"
	default:
		return "cpu"
	}
}

func inferGPUStats(h proto.Hardware, vendor string) (count, vramGB int) {
	if h.GPUCount > 0 || h.GPUVRAMGB > 0 {
		c := h.GPUCount
		if c == 0 && h.GPUVRAMGB > 0 {
			c = 1
		}
		return c, h.GPUVRAMGB
	}
	raw := strings.TrimSpace(h.GPU)
	if raw == "" {
		if vendor == "apple" || h.GPUCores > 0 {
			return 1, 0
		}
		return 0, 0
	}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		n := 1
		if m := gpuMultPreRE.FindStringSubmatch(entry); len(m) == 2 {
			if parsed, err := strconv.Atoi(m[1]); err == nil && parsed > 0 {
				n = parsed
			}
		}
		v := 0
		if m := vramParenRE.FindStringSubmatch(entry); len(m) == 2 {
			if parsed, err := strconv.Atoi(m[1]); err == nil && parsed > 0 {
				v = parsed
			}
		}
		count += n
		vramGB += n * v
	}
	if count == 0 && vendor != "cpu" {
		count = 1
	}
	return count, vramGB
}

func classifyMemoryArchitecture(explicit, vendor string, vramGB int, chip, gpu string) string {
	e := strings.ToLower(strings.TrimSpace(explicit))
	if e == "unified" || e == "discrete" {
		return e
	}
	combined := strings.ToLower(chip + " " + gpu)
	if vendor == "apple" || strings.Contains(combined, "strix halo") || strings.Contains(combined, "ryzen ai max") || strings.Contains(combined, "dgx spark") || strings.Contains(combined, "gb10") {
		return "unified"
	}
	if vramGB > 0 {
		return "discrete"
	}
	return "cpu-only"
}

func computeUsableGPUMemoryGB(h proto.Hardware, memArch string, vramGB int) int {
	switch memArch {
	case "unified":
		alloc := h.GPUAllocatableGB
		if alloc <= 0 && h.MemoryGB > 0 {
			alloc = int(math.Round(float64(h.MemoryGB) * 0.75))
		}
		// Keep modest headroom for OS + KV cache on top of wired GPU limit.
		if alloc > 6 {
			return alloc - 2
		}
		return alloc
	case "discrete":
		budget := h.GPUAllocatableGB
		if budget <= 0 {
			budget = vramGB
		}
		if budget > 8 {
			return budget - 2
		}
		if budget > 2 {
			return budget - 1
		}
		return budget
	default:
		// CPU-only machines keep half of host RAM available for small GGUF / audio models.
		if h.MemoryGB > 4 {
			return h.MemoryGB / 2
		}
		return 0
	}
}

func classifyTier(memArch string, usableGB, sysMemGB int) string {
	if memArch == "cpu-only" {
		return TierCPUOnly
	}
	if usableGB >= 42 {
		return TierHighMemory
	}
	if memArch == "unified" && usableGB >= 20 {
		return TierUnifiedMid
	}
	if usableGB >= 14 {
		return TierMidGPU
	}
	if usableGB >= 4 || sysMemGB >= 8 {
		return TierEntryGPU
	}
	return TierCPUOnly
}

func summarizeMachine(c MachineClass) string {
	switch c.MemoryArchitecture {
	case "unified":
		return fmt.Sprintf("%s %s (%s unified memory: %d GB total, ~%d GB usable for models)",
			c.OSFamily, c.Tier, c.GPUVendor, c.SystemMemoryGB, c.UsableGPUMemoryGB)
	case "discrete":
		return fmt.Sprintf("%s %s (%d× %s GPU: %d GB VRAM, ~%d GB usable for models, %d GB system RAM)",
			c.OSFamily, c.Tier, max(c.GPUCount, 1), c.GPUVendor, c.DiscreteVRAMGB, c.UsableGPUMemoryGB, c.SystemMemoryGB)
	default:
		return fmt.Sprintf("%s %s (CPU-only: %d GB system RAM, ~%d GB usable for small models)",
			c.OSFamily, c.Tier, c.SystemMemoryGB, c.UsableGPUMemoryGB)
	}
}
