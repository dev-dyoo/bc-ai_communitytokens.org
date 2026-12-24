package hw

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseDarwin(t *testing.T) {
	got := ParseDarwin(
		strings.TrimSpace(string(read(t, "darwin-cpu.txt"))),
		strings.TrimSpace(string(read(t, "darwin-memsize.txt"))),
		read(t, "darwin-spdisplays.json"))
	got.OS = DarwinOS(string(read(t, "darwin-swvers.txt")))
	got.Arch = strings.TrimSpace(string(read(t, "darwin-uname-m.txt")))
	want := proto.Hardware{
		Chip:               "Apple M4 Pro",
		MemoryGB:           48,
		GPU:                "Apple M4 Pro",
		GPUCores:           20,
		OS:                 "macOS 15.7.4",
		Arch:               "arm64",
		MemoryArchitecture: "unified",
		GPUVendor:          "apple",
		GPUCount:           1,
	}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

// TestParseDarwinWithWiredLimit fails when a limit the owner did not set gets a figure, or when
// one the owner set is lost or rounded up.
func TestParseDarwinWithWiredLimit(t *testing.T) {
	for _, tc := range []struct {
		sysctl string
		want   int
	}{
		{"", 0},
		{"0\n", 0},
		{"not a number", 0},
		{"28672\n", 28},
		{"30000", 29}, // 29.3 GiB
		{"28000", 27}, // 27.3 GiB
		{"28500", 27}, // 27.8 GiB
		{"512", 1},    // set, so it stays apart from unset
	} {
		got := ParseDarwinWithWiredLimit("Apple M2 Max", "34359738368", read(t, "darwin-spdisplays.json"), tc.sysctl)
		if got.MemoryGB != 32 || got.MemoryArchitecture != "unified" || got.GPUVendor != "apple" || got.GPUAllocatableGB != tc.want {
			t.Errorf("wired limit %q: got %+v, want GPUAllocatableGB %d", tc.sysctl, got, tc.want)
		}
	}
}

func TestParseDarwinBadInput(t *testing.T) {
	got := ParseDarwin("Apple M1", "garbage", []byte("not json"))
	if got.Chip != "Apple M1" || got.MemoryGB != 0 || got.GPUCores != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestParseLinux(t *testing.T) {
	cpu := "processor\t: 0\nmodel name\t: AMD Ryzen 9 7950X 16-Core Processor\n"
	mem := "MemTotal:       65768204 kB\nMemFree: 1 kB\n"
	got := ParseLinux(cpu, mem, "NVIDIA GeForce RTX 4090, 24564 MiB\n")
	want := proto.Hardware{
		Chip:               "AMD Ryzen 9 7950X 16-Core Processor",
		MemoryGB:           63,
		GPU:                "NVIDIA GeForce RTX 4090 (24 GB)",
		MemoryArchitecture: "discrete",
		GPUVendor:          "nvidia",
		GPUCount:           1,
		GPUVRAMGB:          24,
		GPUAllocatableGB:   24,
	}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if g := ParseLinux(cpu, mem, ""); g.GPU != "" {
		t.Fatalf("gpu %q", g.GPU)
	}
}

func TestParseLinuxMultiGPU(t *testing.T) {
	cpu := "processor\t: 0\nmodel name\t: AMD Ryzen Threadripper PRO 3945WX 12-Cores\n"
	mem := "MemTotal:       65768204 kB\n"
	// Display card listed first, two compute GPUs after: compute GPUs lead by total VRAM.
	smi := strings.Join([]string{
		"Quadro M2000, 4096 MiB",
		"NVIDIA V100-SXM2-16GB, 16384 MiB",
		"NVIDIA V100-SXM2-16GB, 16384 MiB",
	}, "\n") + "\n"
	got := ParseLinux(cpu, mem, smi)
	want := proto.Hardware{
		Chip:               "AMD Ryzen Threadripper PRO 3945WX 12-Cores",
		MemoryGB:           63,
		GPU:                "2× NVIDIA V100-SXM2-16GB (16 GB), Quadro M2000 (4 GB)",
		MemoryArchitecture: "discrete",
		GPUVendor:          "nvidia",
		GPUCount:           3,
		GPUVRAMGB:          36,
		GPUAllocatableGB:   36,
	}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	// Missing or unparseable VRAM omits the GB suffix without dropping the GPU name.
	if g := ParseLinux(cpu, mem, "Tesla T4, [N/A]\n"); g.GPU != "Tesla T4" {
		t.Fatalf("unparseable VRAM: got %q, want %q", g.GPU, "Tesla T4")
	}
}

// TestNVIDIAErrors: what nvidia-smi says in place of a list names no GPU, on Linux and on Windows, and
// its output counts for nothing when it exits with an error. A working GPU beside a lost one stays.
func TestNVIDIAErrors(t *testing.T) {
	for _, text := range []string{
		"No devices were found\n",
		"NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver. Make sure that the latest NVIDIA driver is installed and running.\n",
		"Failed to initialize NVML: Driver/library version mismatch\nNVML library version: 550.120\n",
		"Failed to initialize NVML: Unknown Error\r\n",
		"Unable to determine the device handle for GPU 0000:01:00.0: Unknown Error\n",
	} {
		for os, got := range map[string]proto.Hardware{"Linux": ParseLinux("", "", text), "Windows": ParseWindows("", 0, text)} {
			if got != (proto.Hardware{}) {
				t.Errorf("%s, %q: %+v, want no GPU", os, text, got)
			}
		}
	}
	if got := ParseLinux("", "", "NVIDIA GeForce RTX 3090, 24576 MiB\nUnable to determine the device handle for GPU 0000:01:00.0: Unknown Error\n"); got.GPUCount != 1 || got.GPU != "NVIDIA GeForce RTX 3090 (24 GB)" {
		t.Errorf("one GPU lost: %+v, want the other alone", got)
	}
	if got := smiOutput([]byte("NVIDIA GeForce RTX 3090, 24576 MiB\n"), errors.New("exit status 9")); got != "" {
		t.Errorf("the output of a failed nvidia-smi reads %q", got)
	}
	if got := smiOutput([]byte("Tesla T4, 15360 MiB\n"), nil); got != "Tesla T4, 15360 MiB\n" {
		t.Errorf("the output of nvidia-smi reads %q", got)
	}
}

func TestParseWindows(t *testing.T) {
	got := ParseWindows(" AMD Ryzen 9 7950X 16-Core Processor  ", 68_719_476_736, "NVIDIA GeForce RTX 5090, 32607 MiB\n")
	want := proto.Hardware{
		Chip:               "AMD Ryzen 9 7950X 16-Core Processor",
		MemoryGB:           64,
		GPU:                "NVIDIA GeForce RTX 5090 (32 GB)",
		MemoryArchitecture: "discrete",
		GPUVendor:          "nvidia",
		GPUCount:           1,
		GPUVRAMGB:          32,
		GPUAllocatableGB:   32,
	}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if g := ParseWindows("Snapdragon(R) X Elite - X1E78100 - Qualcomm(R) Oryon(TM) CPU", 34_359_738_368, ""); g.GPU != "" || g.MemoryGB != 32 {
		t.Fatalf("no nvidia-smi: got %+v", g)
	}
}

func TestWindowsOS(t *testing.T) {
	for _, tc := range []struct {
		major, minor, build uint32
		want                string
	}{
		{10, 0, 26100, "Windows 11 (build 26100)"},
		{10, 0, 22000, "Windows 11 (build 22000)"},
		{10, 0, 19045, "Windows 10 (build 19045)"},
		{6, 3, 9600, "Windows 6.3 (build 9600)"},
	} {
		if got := WindowsOS(tc.major, tc.minor, tc.build); got != tc.want {
			t.Errorf("WindowsOS(%d, %d, %d) = %q, want %q", tc.major, tc.minor, tc.build, got, tc.want)
		}
	}
}
