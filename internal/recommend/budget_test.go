package recommend

import (
	"encoding/json"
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
// than Metal's default for its macOS less 1 GiB, or when the report does not call that budget an
// estimate. ADR 0043 names the logs behind the shares.
func TestMacBudgetFollowsMetalsDefault(t *testing.T) {
	for _, tc := range []struct {
		os                           string
		memoryGB, limitMiB, usableGB int
	}{
		// macOS 15 and earlier: two thirds up to 32 GB, three quarters above.
		{"macOS 15.7", 8, 5461, 4},     // 5.33 GiB
		{"macOS 15.7", 16, 10922, 9},   // 10.67 GiB
		{"macOS 15.7", 24, 16384, 15},  // 16 GiB
		{"macOS 15.7", 32, 21845, 20},  // 21.33 GiB
		{"macOS 15.7", 36, 27648, 26},  // 27 GiB
		{"macOS 15.7", 48, 36864, 35},  // 36 GiB, measured on an M4 Pro
		{"macOS 15.7", 64, 49152, 47},  // 48 GiB
		{"macOS 15.7", 96, 73728, 71},  // 72 GiB
		{"macOS 15.7", 128, 98304, 95}, // 96 GiB
		{"macOS 15.7", 192, 147456, 143},
		// macOS 26 and later: the logged shares, and the next smaller logged size where none is.
		{"macOS 26.2", 8, 5461, 4},       // logged 5726.63 MB
		{"macOS 26.2", 16, 12124, 10},    // logged 12713.12 MB
		{"macOS 26.2", 18, 13639, 12},    // share of 16 GB
		{"macOS 26.2", 24, 18186, 16},    // logged 19069.67 MB
		{"macOS 26.2", 32, 25559, 23},    // logged 26800.60 MB
		{"macOS 26.2", 36, 28753, 27},    // logged 30150.67 MB
		{"macOS 26.2", 48, 38338, 36},    // logged 40200.90 MB
		{"macOS 26.2", 64, 53084, 50},    // logged 55662.79 MB
		{"macOS 26.2", 96, 79626, 76},    // share of 64 GB
		{"macOS 26.2", 128, 110100, 106}, // logged 115448.73 MB
		{"macOS 26.2", 192, 165150, 160}, // share of 128 GB
		// The version is read from what sw_vers gives and from what a person types.
		{"macOS 27.2.1", 16, 12124, 10},
		{"macos 26", 16, 12124, 10},
		{"macOS Version 26.4.1 (Build 25E253)", 16, 12124, 10},
		{"macOS", 16, 10922, 9}, // sw_vers failed
		{"darwin", 16, 10922, 9},
		{"Darwin 25.6.0", 16, 10922, 9}, // a kernel version, which the rule does not read
		{"Mac OS X 10.15", 16, 10922, 9},
	} {
		if got := metalDefaultMiB(tc.os, tc.memoryGB); got != tc.limitMiB {
			t.Errorf("%s, %d GB: Metal default %d MiB, want %d", tc.os, tc.memoryGB, got, tc.limitMiB)
		}
		h := mac(tc.memoryGB, 0)
		h.OS = tc.os
		rep, err := Recommend(h, Options{})
		if err != nil {
			t.Fatal(err)
		}
		c := rep.Classification
		if c.UsableGPUMemoryGB != tc.usableGB || c.UsableGPUMemoryBasis != BasisEstimated {
			t.Errorf("%s, %d GB: usable %d GB (%q), want %d (estimated)", tc.os, tc.memoryGB, c.UsableGPUMemoryGB, c.UsableGPUMemoryBasis, tc.usableGB)
		}
		if want := fmt.Sprintf("~%d GB usable for models, estimated)", tc.usableGB); !strings.Contains(FormatText(rep), want) {
			t.Errorf("%s, %d GB: text lacks %q:\n%s", tc.os, tc.memoryGB, want, FormatText(rep))
		}
	}
}

// TestOtherUnifiedMemoryKeepsThreeQuarters fails when a Strix Halo or DGX Spark computer gets
// Metal's shares: two thirds would give the 32 GB row 20, and macOS 26's 84% the 128 GB row 106.
func TestOtherUnifiedMemoryKeepsThreeQuarters(t *testing.T) {
	for _, tc := range []struct {
		hw       proto.Hardware
		usableGB int
	}{
		{proto.Hardware{OS: "Ubuntu 24.04", Arch: "amd64", Chip: "AMD Ryzen AI Max+ 395 (Strix Halo)", GPU: "AMD Radeon 8060S", MemoryGB: 32}, 23},
		{proto.Hardware{OS: "Ubuntu 24.04", Arch: "arm64", GPU: "NVIDIA GB10 (DGX Spark)", GPUVendor: "nvidia", GPUCount: 1, MemoryGB: 128}, 95},
	} {
		c := Classify(tc.hw)
		if c.MemoryArchitecture != "unified" || c.UsableGPUMemoryGB != tc.usableGB || c.UsableGPUMemoryBasis != BasisEstimated {
			t.Errorf("%s, %d GB: %s, usable %d GB (%q), want unified, %d (estimated)", tc.hw.GPU, tc.hw.MemoryGB,
				c.MemoryArchitecture, c.UsableGPUMemoryGB, c.UsableGPUMemoryBasis, tc.usableGB)
		}
	}
}

// TestLimitAboveMemoryIsCapped fails when a mistyped limit gives a budget larger than the computer.
// A profile without a memory figure keeps its limit.
func TestLimitAboveMemoryIsCapped(t *testing.T) {
	for _, tc := range []struct{ memoryGB, limitGB, usableGB int }{{16, 100, 15}, {16, 16, 15}, {0, 100, 99}} {
		if got := Classify(mac(tc.memoryGB, tc.limitGB)).UsableGPUMemoryGB; got != tc.usableGB {
			t.Errorf("%d GB Mac with a %d GiB limit: usable %d GB, want %d", tc.memoryGB, tc.limitGB, got, tc.usableGB)
		}
	}
}

// TestModalityWithoutAFitSaysSo fails when a modality that no model fits leaves a blank section in
// the text, or null in the JSON.
func TestModalityWithoutAFitSaysSo(t *testing.T) {
	rep, err := Recommend(mac(8, 0), Options{Modality: "coding"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "\n  No catalog model fits this computer (4 GB usable) for: coding\n"; !strings.Contains(FormatText(rep), want) {
		t.Errorf("text lacks %q:\n%s", want, FormatText(rep))
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"modalities":[]`) {
		t.Errorf("JSON has no empty modalities array: %s", b)
	}

	all, err := Recommend(mac(8, 0), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if want := " for: coding, images, videos\n"; !strings.Contains(FormatText(all), want) {
		t.Errorf("text for every modality lacks %q:\n%s", want, FormatText(all))
	}
	big, err := Recommend(mac(64, 0), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if txt := FormatText(big); strings.Contains(txt, "No catalog model fits") {
		t.Errorf("a 64 GB Mac fits every modality, but the text says otherwise:\n%s", txt)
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
		budget := float64(metalDefaultMiB("macOS 15.7", gb))/1024 - marginGB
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
