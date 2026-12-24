// Package hw detects the producer's computer for the card the agent sends.
package hw

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

const gib = 1 << 30

// DarwinOS formats the output of `sw_vers -productVersion`.
func DarwinOS(swVers string) string {
	return "macOS " + strings.TrimSpace(swVers)
}

// ParseDarwin builds a Hardware from the outputs of
// `sysctl -n machdep.cpu.brand_string`, `sysctl -n hw.memsize` and
// `system_profiler SPDisplaysDataType -json`. OS and Arch are left for the caller.
func ParseDarwin(cpu, memBytes string, spDisplaysJSON []byte) proto.Hardware {
	return ParseDarwinWithWiredLimit(cpu, memBytes, spDisplaysJSON, "")
}

// ParseDarwinWithWiredLimit extends ParseDarwin with the optional output of
// `sysctl -n iogpu.wired_limit_mb`. A positive value is a limit the Mac's owner set, and goes into
// GPUAllocatableGB in whole GiB, rounded down. A stock Mac answers 0: GPUAllocatableGB then stays
// 0, because nothing was detected, and recommend.Classify estimates Metal's default.
func ParseDarwinWithWiredLimit(cpu, memBytes string, spDisplaysJSON []byte, wiredLimitMB string) proto.Hardware {
	h := proto.Hardware{Chip: strings.TrimSpace(cpu)}
	if n, err := strconv.ParseFloat(strings.TrimSpace(memBytes), 64); err == nil {
		h.MemoryGB = int(math.Round(n / gib))
	}
	var sp struct {
		Displays []struct {
			Model string `json:"sppci_model"`
			Name  string `json:"_name"`
			Cores string `json:"sppci_cores"`
		} `json:"SPDisplaysDataType"`
	}
	if json.Unmarshal(spDisplaysJSON, &sp) == nil && len(sp.Displays) > 0 {
		d := sp.Displays[0]
		h.GPU = d.Model
		if h.GPU == "" {
			h.GPU = d.Name
		}
		h.GPUCores, _ = strconv.Atoi(strings.TrimSpace(d.Cores))
		if h.GPU != "" || h.GPUCores > 0 {
			h.GPUCount = len(sp.Displays)
		}
	}
	if strings.Contains(strings.ToLower(h.Chip), "apple") || strings.Contains(strings.ToLower(h.GPU), "apple") {
		h.MemoryArchitecture = "unified"
		h.GPUVendor = "apple"
		if h.GPUCount == 0 {
			h.GPUCount = 1
		}
		if mb, err := strconv.ParseFloat(strings.TrimSpace(wiredLimitMB), 64); err == nil && mb > 0 {
			h.GPUAllocatableGB = max(1, int(mb/1024)) // at least 1, since 0 means unset
		}
	}
	return h
}

// ParseLinux builds a Hardware from /proc/cpuinfo, /proc/meminfo and the output
// of `nvidia-smi --query-gpu=name,memory.total --format=csv,noheader` (may be empty).
// OS and Arch are left for the caller.
func ParseLinux(cpuinfo, meminfo, nvidiaSMI string) proto.Hardware {
	var h proto.Hardware
	for _, line := range strings.Split(cpuinfo, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "model name", "Model", "Hardware":
			if h.Chip == "" {
				h.Chip = strings.TrimSpace(v)
			}
		}
	}
	for _, line := range strings.Split(meminfo, "\n") {
		if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			f := strings.Fields(rest)
			if len(f) > 0 {
				if kb, err := strconv.ParseFloat(f[0], 64); err == nil {
					h.MemoryGB = int(math.Round(kb * 1024 / gib))
				}
			}
			break
		}
	}
	h.GPU, h.GPUCount, h.GPUVRAMGB = parseNvidiaGPUStats(nvidiaSMI)
	if h.GPUCount > 0 {
		h.GPUVendor = "nvidia"
	}
	if h.GPUVRAMGB > 0 {
		h.MemoryArchitecture = "discrete"
		h.GPUAllocatableGB = h.GPUVRAMGB
	}
	return h
}

// ParseWindows builds a Hardware from the processor's name (the registry's ProcessorNameString),
// the installed memory in bytes (GlobalMemoryStatusEx's ullTotalPhys) and the output of
// `nvidia-smi --query-gpu=name,memory.total --format=csv,noheader` (may be empty). OS and Arch are
// left for the caller.
func ParseWindows(cpu string, memBytes uint64, nvidiaSMI string) proto.Hardware {
	gpu, count, vram := parseNvidiaGPUStats(nvidiaSMI)
	h := proto.Hardware{
		Chip:      strings.TrimSpace(cpu),
		MemoryGB:  int(math.Round(float64(memBytes) / gib)),
		GPU:       gpu,
		GPUCount:  count,
		GPUVRAMGB: vram,
	}
	if count > 0 {
		h.GPUVendor = "nvidia"
	}
	if vram > 0 {
		h.MemoryArchitecture = "discrete"
		h.GPUAllocatableGB = vram
	}
	return h
}

// WindowsOS names a Windows version from RtlGetVersion's numbers. Windows 11 reports version 10.0
// with build 22000 or later.
func WindowsOS(major, minor, build uint32) string {
	name := fmt.Sprintf("Windows %d.%d", major, minor)
	switch {
	case major == 10 && minor == 0 && build >= 22000:
		name = "Windows 11"
	case major == 10 && minor == 0:
		name = "Windows 10"
	}
	return fmt.Sprintf("%s (build %d)", name, build)
}

// smiOutput is nvidia-smi's output as text, "" when it exited with an error: what it printed then
// names no GPU.
func smiOutput(out []byte, err error) string {
	if err != nil {
		return ""
	}
	return string(out)
}

// parseNvidiaGPUStats reads every line of `nvidia-smi --query-gpu=name,memory.total --format=csv,noheader`,
// groups identical (name, VRAM) cards with counts, orders groups by total VRAM descending so
// compute GPUs appear ahead of display cards, and returns the formatted string, total GPU count
// and total discrete VRAM in GB. An error nvidia-smi printed in place of a GPU counts for none.
func parseNvidiaGPUStats(nvidiaSMI string) (label string, totalCount, totalVRAMGB int) {
	type gpuKey struct {
		name   string
		vramGB int
	}
	type gpuGroup struct {
		gpuKey
		count    int
		firstIdx int
	}
	index := map[gpuKey]int{}
	var groups []gpuGroup
	for idx, line := range strings.Split(nvidiaSMI, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || proto.NVIDIAError(line) {
			continue
		}
		rawName, rawMem, _ := strings.Cut(line, ",")
		name := strings.TrimSpace(rawName)
		if name == "" {
			continue
		}
		k := gpuKey{name: name, vramGB: parseVRAMGB(rawMem)}
		if pos, ok := index[k]; ok {
			groups[pos].count++
		} else {
			index[k] = len(groups)
			groups = append(groups, gpuGroup{gpuKey: k, count: 1, firstIdx: idx})
		}
	}
	if len(groups) == 0 {
		return "", 0, 0
	}
	slices.SortStableFunc(groups, func(a, b gpuGroup) int {
		if c := cmp.Compare(b.count*b.vramGB, a.count*a.vramGB); c != 0 {
			return c
		}
		if c := cmp.Compare(b.vramGB, a.vramGB); c != 0 {
			return c
		}
		return cmp.Compare(a.firstIdx, b.firstIdx)
	})
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		totalCount += g.count
		totalVRAMGB += g.count * g.vramGB
		s := g.name
		if g.count > 1 {
			s = fmt.Sprintf("%d× %s", g.count, s)
		}
		if g.vramGB > 0 {
			s = fmt.Sprintf("%s (%d GB)", s, g.vramGB)
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", "), totalCount, totalVRAMGB
}

// parseVRAMGB parses an nvidia-smi memory.total field such as "16384 MiB" into whole gigabytes,
// returning 0 when absent or unparseable.
func parseVRAMGB(raw string) int {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < 2 {
		return 0
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || v <= 0 {
		return 0
	}
	switch strings.ToLower(fields[1]) {
	case "mib", "mb":
		return int(math.Round(v / 1024))
	case "gib", "gb":
		return int(math.Round(v))
	default:
		return 0
	}
}

// Hostname is the computer's name: on macOS its LocalHostName, which the Sharing settings show.
func Hostname() string {
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "scutil", "--get", "LocalHostName").Output(); err == nil {
			if h := strings.TrimSpace(string(out)); h != "" {
				return h
			}
		}
	}
	h, _ := os.Hostname()
	return h
}
