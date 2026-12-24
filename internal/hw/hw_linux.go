//go:build linux

package hw

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/past5/communitytokens.org/internal/proto"
)

// Detect reads this machine's CPU, memory and, if present, NVIDIA GPU.
func Detect(ctx context.Context) (proto.Hardware, error) {
	cpu, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return proto.Hardware{}, fmt.Errorf("read cpuinfo: %w", err)
	}
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return proto.Hardware{}, fmt.Errorf("read meminfo: %w", err)
	}
	var smi string
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		smi = smiOutput(exec.CommandContext(ctx, p, "--query-gpu=name,memory.total", "--format=csv,noheader").Output()) //nolint:gosec // G204: p is nvidia-smi as exec.LookPath found it
	}
	h := ParseLinux(string(cpu), string(mem), smi)
	h.OS = "Linux"
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
				h.OS = strings.Trim(v, `"`)
			}
		}
	}
	h.Arch = runtime.GOARCH
	return h, nil
}
