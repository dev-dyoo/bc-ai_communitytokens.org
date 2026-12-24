//go:build windows

package hw

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/past5/communitytokens.org/internal/proto"
)

// memoryStatusEx is MEMORYSTATUSEX, which GlobalMemoryStatusEx fills.
type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// Detect reads this PC's processor, memory, NVIDIA GPU if present, and Windows version.
func Detect(ctx context.Context) (proto.Hardware, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return proto.Hardware{}, fmt.Errorf("open the processor's registry key: %w", err)
	}
	cpu, _, err := k.GetStringValue("ProcessorNameString")
	_ = k.Close()
	if err != nil {
		return proto.Hardware{}, fmt.Errorf("read the processor's name: %w", err)
	}
	m := memoryStatusEx{length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	if ok, _, err := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); ok == 0 { //nolint:gosec // G103: GlobalMemoryStatusEx fills m through this pointer
		return proto.Hardware{}, fmt.Errorf("GlobalMemoryStatusEx: %w", err)
	}
	var smi string
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		smi = smiOutput(exec.CommandContext(ctx, p, "--query-gpu=name,memory.total", "--format=csv,noheader").Output()) //nolint:gosec // G204: p is nvidia-smi as exec.LookPath found it
	}
	h := ParseWindows(cpu, m.totalPhys, smi)
	v := windows.RtlGetVersion()
	h.OS = WindowsOS(v.MajorVersion, v.MinorVersion, v.BuildNumber)
	h.Arch = runtime.GOARCH
	return h, nil
}
