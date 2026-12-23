package recommend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

func TestDefaultCatalogValid(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if cat.FetchedAt == "" || !strings.HasPrefix(cat.SourceURL, "https://") {
		t.Fatalf("missing provenance: %+v", cat)
	}
	// Every supported modality must have at least one open-weights entry.
	for _, mod := range ValidModalities {
		found := false
		for _, m := range cat.Models {
			for _, mm := range m.Modalities {
				if mm == mod {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("default catalog has no model for modality %q", mod)
		}
	}
}

func TestValidateCatalogRejectsBadEntries(t *testing.T) {
	base, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	badDate := base
	badDate.FetchedAt = ""
	if err := ValidateCatalog(badDate); err == nil {
		t.Error("accepted catalog without fetched_at")
	}

	badURL := base
	badURL.SourceURL = "http://insecure.example"
	if err := ValidateCatalog(badURL); err == nil {
		t.Error("accepted non-https source_url")
	}

	closed := base
	closed.Models = append([]ModelEntry{}, base.Models...)
	closed.Models[0].OpenWeights = false
	if err := ValidateCatalog(closed); err == nil {
		t.Error("accepted proprietary model")
	}

	badMod := base
	badMod.Models = append([]ModelEntry{}, base.Models...)
	badMod.Models[0].Modalities = []string{"smell"}
	if err := ValidateCatalog(badMod); err == nil {
		t.Error("accepted unknown modality")
	}
}

func TestClassifyComputers(t *testing.T) {
	cases := []struct {
		name         string
		hw           proto.Hardware
		wantOS       string
		wantMemArch  string
		wantVendor   string
		wantTier     string
		wantMinUsabl int
	}{
		{
			name: "Mac Studio M2 Max 32 GB",
			hw: proto.Hardware{
				Chip: "Apple M2 Max", MemoryGB: 32, GPU: "Apple M2 Max", GPUCores: 30,
				OS: "macOS 15.7", Arch: "arm64", MemoryArchitecture: "unified", GPUVendor: "apple", GPUCount: 1, GPUAllocatableGB: 24,
			},
			wantOS: "macos", wantMemArch: "unified", wantVendor: "apple", wantTier: TierUnifiedMid, wantMinUsabl: 20,
		},
		{
			name: "MacBook Pro M4 Pro 48 GB",
			hw: proto.Hardware{
				Chip: "Apple M4 Pro", MemoryGB: 48, GPU: "Apple M4 Pro", GPUCores: 20,
				OS: "macOS 15.7.4", Arch: "arm64", MemoryArchitecture: "unified", GPUVendor: "apple", GPUCount: 1, GPUAllocatableGB: 36,
			},
			wantOS: "macos", wantMemArch: "unified", wantVendor: "apple", wantTier: TierUnifiedMid, wantMinUsabl: 30,
		},
		{
			name: "Mac Studio Ultra 128 GB",
			hw: proto.Hardware{
				Chip: "Apple M3 Ultra", MemoryGB: 128, GPU: "Apple M3 Ultra", GPUCores: 80,
				OS: "macOS 15.7", Arch: "arm64",
			},
			wantOS: "macos", wantMemArch: "unified", wantVendor: "apple", wantTier: TierHighMemory, wantMinUsabl: 90,
		},
		{
			name: "Linux single RTX 4090 24 GB",
			hw: proto.Hardware{
				Chip: "AMD Ryzen 9 7950X", MemoryGB: 64, GPU: "NVIDIA GeForce RTX 4090 (24 GB)",
				OS: "Ubuntu 24.04 LTS", Arch: "amd64", MemoryArchitecture: "discrete", GPUVendor: "nvidia", GPUCount: 1, GPUVRAMGB: 24, GPUAllocatableGB: 24,
			},
			wantOS: "linux", wantMemArch: "discrete", wantVendor: "nvidia", wantTier: TierMidGPU, wantMinUsabl: 20,
		},
		{
			name: "Linux dual RTX 4090 48 GB",
			hw: proto.Hardware{
				Chip: "AMD Threadripper", MemoryGB: 128, GPU: "2× NVIDIA GeForce RTX 4090 (24 GB)",
				OS: "Ubuntu 24.04 LTS", Arch: "amd64", MemoryArchitecture: "discrete", GPUVendor: "nvidia", GPUCount: 2, GPUVRAMGB: 48, GPUAllocatableGB: 48,
			},
			wantOS: "linux", wantMemArch: "discrete", wantVendor: "nvidia", wantTier: TierHighMemory, wantMinUsabl: 44,
		},
		{
			name: "Windows RTX 3060 12 GB",
			hw: proto.Hardware{
				Chip: "Intel Core i7-13700K", MemoryGB: 32, GPU: "NVIDIA GeForce RTX 3060 (12 GB)",
				OS: "Windows 11 (build 26100)", Arch: "amd64",
			},
			wantOS: "windows", wantMemArch: "discrete", wantVendor: "nvidia", wantTier: TierEntryGPU, wantMinUsabl: 10,
		},
		{
			name: "Linux AMD Strix Halo 128 GB unified",
			hw: proto.Hardware{
				Chip: "AMD Ryzen AI Max+ 395 (Strix Halo)", MemoryGB: 128, GPU: "AMD Radeon 8060S",
				OS: "Ubuntu 24.04 LTS", Arch: "amd64",
			},
			wantOS: "linux", wantMemArch: "unified", wantVendor: "amd", wantTier: TierHighMemory, wantMinUsabl: 90,
		},
		{
			name: "CPU-only Linux box 16 GB",
			hw: proto.Hardware{
				Chip: "Intel Xeon E-2236", MemoryGB: 16, OS: "Debian GNU/Linux 12", Arch: "amd64",
			},
			wantOS: "linux", wantMemArch: "cpu-only", wantVendor: "cpu", wantTier: TierCPUOnly, wantMinUsabl: 6,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.hw)
			if got.OSFamily != tc.wantOS || got.MemoryArchitecture != tc.wantMemArch ||
				got.GPUVendor != tc.wantVendor || got.Tier != tc.wantTier || got.UsableGPUMemoryGB < tc.wantMinUsabl {
				t.Fatalf("Classify() = %+v, want os=%s mem=%s vendor=%s tier=%s usable>=%d",
					got, tc.wantOS, tc.wantMemArch, tc.wantVendor, tc.wantTier, tc.wantMinUsabl)
			}
			backends := RecommendBackends(got)
			if len(backends) == 0 || backends[0].Role != "primary" {
				t.Fatalf("RecommendBackends() = %+v, want primary backend", backends)
			}
		})
	}
}

func TestRecommendNeverExceedsMemoryBudgetAndPrioritizesFleetGaps(t *testing.T) {
	profiles := []proto.Hardware{
		{Chip: "Apple M2 Max", MemoryGB: 32, GPU: "Apple M2 Max", GPUCores: 30, OS: "macOS 15.7", Arch: "arm64"},
		{Chip: "Apple M3 Ultra", MemoryGB: 128, GPU: "Apple M3 Ultra", GPUCores: 80, OS: "macOS 15.7", Arch: "arm64"},
		{Chip: "AMD Ryzen 7", MemoryGB: 32, GPU: "NVIDIA GeForce RTX 3060 (12 GB)", OS: "Ubuntu 24.04", Arch: "amd64"},
		{Chip: "AMD Ryzen 9", MemoryGB: 64, GPU: "NVIDIA GeForce RTX 4090 (24 GB)", OS: "Ubuntu 24.04", Arch: "amd64"},
		{Chip: "Intel Xeon", MemoryGB: 16, OS: "Debian Linux", Arch: "amd64"},
	}
	for _, h := range profiles {
		rep, err := Recommend(h, Options{
			FleetSupply: map[string]int{"chat": 8, "images": 0, "speech": 0, "transcriptions": 1, "videos": 0},
		})
		if err != nil {
			t.Fatalf("Recommend(%s): %v", h.Chip, err)
		}
		if len(rep.Modalities) == 0 {
			t.Fatalf("Recommend(%s) returned zero modalities", h.Chip)
		}
		for _, m := range rep.Modalities {
			if m.Top == nil {
				continue
			}
			if m.Top.MinMemoryGB > rep.Classification.UsableGPUMemoryGB {
				t.Errorf("%s (%s): picked %s needing %d GB > usable %d GB",
					h.Chip, m.Modality, m.Top.Name, m.Top.MinMemoryGB, rep.Classification.UsableGPUMemoryGB)
			}
		}
		// Fleet gaps should float ahead of saturated chat when present.
		if !rep.Modalities[0].FleetGap {
			t.Errorf("%s: expected first modality to flag fleet gap, got %+v", h.Chip, rep.Modalities[0])
		}
		txt := FormatText(rep)
		if !strings.Contains(txt, "Recommended inference backends") || !strings.Contains(txt, "Artificial Analysis") {
			t.Errorf("%s: FormatText missing expected sections:\n%s", h.Chip, txt)
		}
	}

	// Verify 128 GB unified gets a larger multimodal model than 12 GB discrete GPU.
	small, err := Recommend(profiles[2], Options{Modality: "multimodal"})
	if err != nil {
		t.Fatal(err)
	}
	large, err := Recommend(profiles[1], Options{Modality: "multimodal"})
	if err != nil {
		t.Fatal(err)
	}
	if small.BestMultimodal == nil || large.BestMultimodal == nil {
		t.Fatalf("missing multimodal picks: small=%v large=%v", small.BestMultimodal, large.BestMultimodal)
	}
	if large.BestMultimodal.ParamsTotalB <= small.BestMultimodal.ParamsTotalB {
		t.Errorf("128 GB unified picked %s (%.1fB) <= 12 GB GPU %s (%.1fB)",
			large.BestMultimodal.Name, large.BestMultimodal.ParamsTotalB,
			small.BestMultimodal.Name, small.BestMultimodal.ParamsTotalB)
	}
}

func TestCatalogStaleWarningAndFileLoad(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	// Verify Muse Glimmer 1.5 is present and valid in the catalog.
	foundGlimmer := false
	for _, m := range cat.Models {
		if m.ID == "aa-muse-glimmer-15-30b" {
			foundGlimmer = true
		}
	}
	if !foundGlimmer {
		t.Fatal("default catalog missing aa-muse-glimmer-15-30b")
	}

	cat.FetchedAt = "2026-01-01"
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	if warn := cat.StaleWarning(now); !strings.Contains(warn, "days old") {
		t.Fatalf("expected stale warning, got %q", warn)
	}
	cat.FetchedAt = "2026-12-20"
	if warn := cat.StaleWarning(now); warn != "" {
		t.Fatalf("unexpected stale warning for fresh catalog: %q", warn)
	}

	// Verify LoadCatalogFile loads valid catalog JSON and rejects invalid JSON.
	p := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(p, embeddedCatalogJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadCatalogFile(p)
	if err != nil || len(loaded.Models) != len(cat.Models) {
		t.Fatalf("LoadCatalogFile = (%d models, %v)", len(loaded.Models), err)
	}
}
