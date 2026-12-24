package recommend

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

func mac(memoryGB, limitGB int) proto.Hardware {
	return proto.Hardware{OS: "macOS 15.7", Arch: "arm64", Chip: "Apple M4", GPU: "Apple M4", GPUCount: 1,
		MemoryGB: memoryGB, GPUVendor: "apple", MemoryArchitecture: "unified", GPUAllocatableGB: limitGB}
}

func nvidia(count, vramGB int) proto.Hardware {
	return proto.Hardware{OS: "Ubuntu 24.04", Arch: "amd64", MemoryGB: 64, GPU: "NVIDIA GPU",
		GPUVendor: "nvidia", GPUCount: count, GPUVRAMGB: vramGB, GPUAllocatableGB: vramGB, MemoryArchitecture: "discrete"}
}

// TestMacBudgetFollowsMetalsDefault fails when a Mac whose owner set no limit gets a budget other
// than Metal's default (two thirds of memory up to 32 GB, three quarters above) less 1 GiB, or
// when the report does not call that budget an estimate.
func TestMacBudgetFollowsMetalsDefault(t *testing.T) {
	for _, tc := range []struct{ memoryGB, limitMiB, usableGB int }{
		{8, 5461, 4},     // 5.33 GiB
		{16, 10922, 9},   // 10.67 GiB
		{24, 16384, 15},  // 16 GiB
		{32, 21845, 20},  // 21.33 GiB
		{36, 27648, 26},  // 27 GiB
		{48, 36864, 35},  // 36 GiB, measured on an M4 Pro
		{64, 49152, 47},  // 48 GiB
		{96, 73728, 71},  // 72 GiB
		{128, 98304, 95}, // 96 GiB
		{192, 147456, 143},
	} {
		if got := metalDefaultMiB(tc.memoryGB); got != tc.limitMiB {
			t.Errorf("%d GB Mac: Metal default %d MiB, want %d", tc.memoryGB, got, tc.limitMiB)
		}
		rep, err := Recommend(mac(tc.memoryGB, 0), Options{})
		if err != nil {
			t.Fatal(err)
		}
		c := rep.Classification
		if c.UsableGPUMemoryGB != tc.usableGB || c.UsableGPUMemoryBasis != BasisEstimated {
			t.Errorf("%d GB Mac: usable %d GB (%q), want %d (estimated)", tc.memoryGB, c.UsableGPUMemoryGB, c.UsableGPUMemoryBasis, tc.usableGB)
		}
		if want := fmt.Sprintf("~%d GB usable for models, estimated)", tc.usableGB); !strings.Contains(FormatText(rep), want) {
			t.Errorf("%d GB Mac: text lacks %q:\n%s", tc.memoryGB, want, FormatText(rep))
		}
	}
}

// TestOwnersLimitIsKept fails when a limit the Mac's owner set is replaced by the estimate, or is
// not reported as detected.
func TestOwnersLimitIsKept(t *testing.T) {
	rep, err := Recommend(mac(32, 28), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if c := rep.Classification; c.UsableGPUMemoryGB != 27 || c.UsableGPUMemoryBasis != BasisDetected {
		t.Errorf("usable %d GB (%q), want 27 (detected)", c.UsableGPUMemoryGB, c.UsableGPUMemoryBasis)
	}
	if txt := FormatText(rep); !strings.Contains(txt, "~27 GB usable for models, detected)") {
		t.Errorf("text does not mark the budget as detected:\n%s", txt)
	}
}

// TestLargerLimitNeverLowersTheBudget walks the limit from 1 to 256 GiB on a Mac and on one and
// two cards: each step gives a budget no smaller than the last, 1 GiB per device under the limit.
func TestLargerLimitNeverLowersTheBudget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		devices int
		hw      func(gb int) proto.Hardware
	}{
		{"Mac", 1, func(gb int) proto.Hardware { return mac(256, gb) }},
		{"one card", 1, func(gb int) proto.Hardware { return nvidia(1, gb) }},
		{"two cards", 2, func(gb int) proto.Hardware { return nvidia(2, gb) }},
	} {
		last := 0
		for gb := 1; gb <= 256; gb++ {
			got := Classify(tc.hw(gb)).UsableGPUMemoryGB
			if want := max(0, gb-tc.devices); got != want || got < last {
				t.Errorf("%s: a %d GiB limit gives %d GB, want %d; %d GiB gave %d", tc.name, gb, got, want, gb-1, last)
			}
			last = got
		}
	}
}

// TestDropOldMetalGuess fails when the 75% guess that agents before 0.1.21 sent as detected is
// kept, or when another figure or another vendor's card loses its own.
func TestDropOldMetalGuess(t *testing.T) {
	for _, tc := range []struct {
		name string
		hw   proto.Hardware
		want int
	}{
		{"32 GB Mac with the guess", mac(32, 24), 0},
		{"18 GB Mac with the rounded guess", mac(18, 14), 0},
		{"32 GB Mac with an owner's 28", mac(32, 28), 28},
		{"Mac without a figure", mac(32, 0), 0},
		{"48 GB card in a 64 GB computer", nvidia(2, 48), 48},
	} {
		got := DropOldMetalGuess(tc.hw)
		if got.GPUAllocatableGB != tc.want {
			t.Errorf("%s: gpu_allocatable_gb %d, want %d", tc.name, got.GPUAllocatableGB, tc.want)
		}
		tc.hw.GPUAllocatableGB = got.GPUAllocatableGB
		if got != tc.hw {
			t.Errorf("%s: another field changed: %+v", tc.name, got)
		}
	}
}

// TestSmallMacPicksLeaveRoom fails when an 8 or 16 GB Mac gets a pick whose download leaves less
// than 1 GiB of the budget for the context cache. It takes the budget before rounding down: 4.33
// and 9.67 GiB.
func TestSmallMacPicksLeaveRoom(t *testing.T) {
	for _, gb := range []int{8, 16} {
		budget := float64(metalDefaultMiB(gb))/1024 - marginGB
		rep, err := Recommend(mac(gb, 0), Options{})
		if err != nil {
			t.Fatal(err)
		}
		for _, mr := range rep.Modalities {
			for _, p := range append([]ModelPick{*mr.Top}, mr.Alternates...) {
				if room := budget - footprintGiB(p); room < 1 {
					t.Errorf("%d GB Mac: %s offers %s with %.2f GiB beyond the file", gb, mr.Modality, p.ID, room)
				}
			}
		}
	}
}

// TestSixteenGBMacLeadsWithQwen35 fails when a 16 GB Mac's top chat pick falls to Qwen 2.5 Coder 7B
// over a rounded gigabyte. Qwen 3.5 9B's download is 6.10 GiB and its cache 1 GiB at 32,768 tokens,
// so the 9 GB budget holds both.
func TestSixteenGBMacLeadsWithQwen35(t *testing.T) {
	for _, mod := range []string{"chat", "coding", "multimodal"} {
		rep, err := Recommend(mac(16, 0), Options{Modality: mod})
		if err != nil {
			t.Fatal(err)
		}
		if top := rep.Modalities[0].Top; top.ID != "aa-qwen35-9b-vlm" || top.Headroom != "comfortable" {
			t.Errorf("16 GB Mac: top %s pick %s (%s), want aa-qwen35-9b-vlm (comfortable)", mod, top.ID, top.Headroom)
		}
	}
}

// TestTwelveGBCardKeepsKokoro fails when a 12 GB card is offered Fish Audio S2 Pro, whose weights
// are 10.24 GiB and whose install guide asks for 24 GB.
func TestTwelveGBCardKeepsKokoro(t *testing.T) {
	rep, err := Recommend(nvidia(1, 12), Options{Modality: "speech"})
	if err != nil {
		t.Fatal(err)
	}
	if top := rep.Modalities[0].Top; top.ID != "aa-kokoro-82m" {
		t.Errorf("12 GB card: top speech pick %s, want aa-kokoro-82m", top.ID)
	}
}

// TestSixteenGBCardStillPrefersCompactModels fails when the preference for models of 9B active
// parameters or fewer, meant for cards up to 16 GB, stops at a smaller card.
func TestSixteenGBCardStillPrefersCompactModels(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	compact := entryByID(t, cat, "aa-qwen35-9b-vlm")
	compact.Score, compact.AAID = nil, ""
	wide := compact
	wide.ID, wide.ParamsTotalB, wide.ParamsActiveB = "wide", 14, 14
	wide.MinMemoryGB, wide.RecommendedMemoryGB = 10, 12 // wins a tie on rank
	cat.Models = slices.Clone([]ModelEntry{wide, compact})
	rep, err := Recommend(nvidia(1, 16), Options{Modality: "chat", Catalog: &cat})
	if err != nil {
		t.Fatal(err)
	}
	if top := rep.Modalities[0].Top; top.ID != compact.ID {
		t.Errorf("16 GB card: top pick %s, want the compact %s", top.ID, compact.ID)
	}
}
