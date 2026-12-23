package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/hw"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/recommend"
)

func TestCTProfileStandaloneAutoAndManual(t *testing.T) {
	detectHardware = func(context.Context) (proto.Hardware, error) {
		return proto.Hardware{
			Chip: "Apple M4 Pro", MemoryGB: 48, GPU: "Apple M4 Pro", GPUCores: 20,
			OS: "macOS 15.7.4", Arch: "arm64", MemoryArchitecture: "unified", GPUVendor: "apple", GPUCount: 1, GPUAllocatableGB: 36,
		}, nil
	}
	t.Cleanup(func() { detectHardware = hw.Detect })

	// Auto-detect text mode.
	var out, errOut bytes.Buffer
	if code := run(t.Context(), nil, &out, &errOut); code != 0 {
		t.Fatalf("auto run exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "unified-mid") || !strings.Contains(out.String(), "Ollama (Metal)") {
		t.Fatalf("unexpected text output:\n%s", out.String())
	}

	// Manual override JSON mode (simulating planning a Linux dual-RTX 4090 box).
	out.Reset()
	errOut.Reset()
	args := []string{
		"--os", "Ubuntu 24.04",
		"--arch", "amd64",
		"--chip", "AMD Threadripper",
		"--memory-gb", "128",
		"--gpu", "2× NVIDIA GeForce RTX 4090 (24 GB)",
		"--gpu-vendor", "nvidia",
		"--gpu-count", "2",
		"--vram-gb", "48",
		"--json",
	}
	if code := run(t.Context(), args, &out, &errOut); code != 0 {
		t.Fatalf("manual json run exit %d: %s", code, errOut.String())
	}
	var rep recommend.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if rep.Classification.Tier != recommend.TierHighMemory || rep.Classification.OSFamily != "linux" || rep.BestMultimodal == nil {
		t.Fatalf("unexpected report: %+v", rep)
	}
	// Ollama leads until the catalog sizes its vllm lines, which load BF16 or FP8 weights (#377);
	// vLLM stays on the list as an alternative.
	if len(rep.Backends) < 2 || rep.Backends[0].Name != "Ollama (CUDA)" || rep.Backends[1].Name != "vLLM (CUDA)" ||
		rep.Backends[1].Role != "alternative" {
		t.Fatalf("expected Ollama (CUDA) primary and vLLM (CUDA) alternative for dual 4090 Linux rig, got %+v", rep.Backends)
	}

	// Unknown modality fails cleanly with exit 1.
	out.Reset()
	errOut.Reset()
	if code := run(t.Context(), []string{"--modality", "invalid"}, &out, &errOut); code != 1 {
		t.Fatalf("invalid modality exit %d, want 1", code)
	}
}
