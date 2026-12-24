package recommend

import (
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

// The facts below were read on 2026-12-23 (#377). A catalog command may name only an artifact
// listed here, so adding one means reading it first:
//   - Ollama tags: GET https://registry.ollama.ai/v2/library/<name>/manifests/<tag>; the value is
//     the sum of the manifest's layer sizes in bytes.
//   - mlx and vLLM repos: GET https://huggingface.co/api/models/<repo> answered 200.
//   - llama-server -hf tags: GET https://huggingface.co/v2/<repo>/manifests/<tag> answered 200.
//   - Licences and parameter counts: cardData.license (or license_name for "other") and
//     safetensors.total from the Hugging Face API for the model's own repo, or its README where
//     the API gives no total.
// Repo ids are the canonical spellings the API answers 200 for, not ones it redirects (307).

var verifiedOllamaBytes = map[string]int64{
	"qwen3.5:4b": 3324173757,
	"gemma4:e4b": 6583656264,
	"qwen3.5:9b": 6550825373,
	"gemma4:26b": 18731025387,
	// muse-glimmer:30b is Muse Glimmer 1.0. This tag holds the files that
	// meta-models/Muse-Glimmer-1.5-30B-GGUF publishes, by SHA-256 (#393).
	"muse-glimmer-1.5:30b": 19234564456,
	"qwen4:35b-a3b":        36981025185,
	"qwen2.5-coder:7b":     4683087074,
	"qwen2.5-coder:32b":    19851349410,
}

var verifiedMLXRepos = map[string]bool{
	"mlx-community/Qwen3.5-4B-4bit":         true,
	"mlx-community/gemma-4-e4b-it-4bit":     true,
	"mlx-community/Qwen3.5-9B-4bit":         true,
	"mlx-community/gemma-4-26b-a4b-it-4bit": true,
	"mlx-community/Qwen4-35B-A3B-4bit":      true,
}

var verifiedGGUFTags = map[string]bool{
	"ggml-org/Qwen3.5-4B-GGUF:Q4_K_M":              true,
	"unsloth/gemma-4-E4B-it-GGUF:Q4_K_M":           true,
	"unsloth/Muse-Glimmer-1.5-30B-GGUF:UD-Q4_K_XL": true,
	"Qwen/Qwen2.5-Coder-7B-Instruct-GGUF:Q4_K_M":   true,
}

// verifiedVLLMRepos maps a repo to the weights it holds, so a --quantization awq line can be
// checked against a repo that holds AWQ weights.
var verifiedVLLMRepos = map[string]string{
	"google/gemma-4-26B-A4B-it":           "bf16",
	"meta-models/Muse-Glimmer-1.5-30B":    "bf16",
	"Qwen/Qwen4-35B-A3B":                  "bf16",
	"Qwen/Qwen2.5-Coder-32B-Instruct-AWQ": "awq",
}

// verifiedWeightsBytes holds the weights of models served through a bridge, where no Ollama tag
// gives a download size: the sizes of the files the server loads, from
// GET https://huggingface.co/api/models/<repo>/tree/main.
var verifiedWeightsBytes = map[string]int64{
	// fishaudio/s2-pro: two safetensors shards and codec.pth, which fish-speech loads as the decoder.
	"aa-fish-audio-s2": 4986872984 + 4136876104 + 1871099728,
}

type modelCard struct {
	repo    string
	licence string  // Hugging Face licence id
	paramsB float64 // safetensors.total in billions; 0 when the API gives none
}

var verifiedModelCards = map[string]modelCard{
	"aa-qwen35-4b-vlm":          {"Qwen/Qwen3.5-4B", "apache-2.0", 4.66},
	"aa-gemma4-e4b-it":          {"google/gemma-4-E4B-it", "apache-2.0", 8.00},
	"aa-qwen35-9b-vlm":          {"Qwen/Qwen3.5-9B", "apache-2.0", 9.65},
	"aa-gemma4-26b-vlm":         {"google/gemma-4-26B-A4B-it", "apache-2.0", 25.81},
	"aa-muse-glimmer-15-30b":    {"meta-models/Muse-Glimmer-1.5-30B", "apache-2.0", 29.78},
	"aa-qwen4-35b-a3b":          {"Qwen/Qwen4-35B-A3B", "apache-2.0", 56.82},
	"aa-qwen25-coder-7b":        {"Qwen/Qwen2.5-Coder-7B-Instruct", "apache-2.0", 7.62},
	"aa-qwen25-coder-32b":       {"Qwen/Qwen2.5-Coder-32B-Instruct", "apache-2.0", 32.76},
	"aa-z-image-turbo":          {"Tongyi-MAI/Z-Image-Turbo", "apache-2.0", 6.15},
	"aa-flux-schnell-dev":       {"black-forest-labs/FLUX.1-schnell", "apache-2.0", 11.89},
	"aa-kokoro-82m":             {"hexgrad/Kokoro-82M", "apache-2.0", 0},
	"aa-fish-audio-s2":          {"fishaudio/s2-pro", "fish-audio-research-license", 4.56},
	"aa-whisper-large-v3-turbo": {"openai/whisper-large-v3-turbo", "mit", 0.81},
	"aa-wan21-t2v-13b":          {"Wan-AI/Wan2.1-T2V-1.3B", "apache-2.0", 1.42},
	"aa-wan22-14b-video":        {"Wan-AI/Wan2.2-T2V-A14B", "apache-2.0", 27}, // README: two 14B experts, 27B in all
}

var (
	ollamaCmdRE = regexp.MustCompile(`^ollama pull (\S+)$`)
	mlxCmdRE    = regexp.MustCompile(`^mlx_(?:vlm|lm)\.server --model (\S+)$`)
	ggufCmdRE   = regexp.MustCompile(`^llama-server -hf (\S+) --port \d+$`)
	vllmCmdRE   = regexp.MustCompile(`^vllm serve (\S+)(?: --quantization (\w+))?(?: --tensor-parallel-size \d+)?$`)
)

// TestCatalogCommandsNameArtifactsThatResolve fails when a runner command is not a runnable command
// or names an artifact nobody read: a missing Ollama tag, a repo that does not resolve, a GGUF tag
// the repo lacks, or AWQ quantization on a repo without AWQ weights.
func TestCatalogCommandsNameArtifactsThatResolve(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range cat.Models {
		for runner, cmd := range m.RunnerCommands {
			switch runner {
			case "ollama":
				g := ollamaCmdRE.FindStringSubmatch(cmd)
				if g == nil {
					t.Errorf("%s: ollama command %q is not `ollama pull <tag>`", m.ID, cmd)
				} else if _, ok := verifiedOllamaBytes[g[1]]; !ok {
					t.Errorf("%s: Ollama tag %q was not read from the registry", m.ID, g[1])
				}
			case "mlx":
				g := mlxCmdRE.FindStringSubmatch(cmd)
				if g == nil {
					t.Errorf("%s: mlx command %q is not `mlx_vlm.server --model <repo>`", m.ID, cmd)
				} else if !verifiedMLXRepos[g[1]] {
					t.Errorf("%s: MLX repo %q was not read from Hugging Face", m.ID, g[1])
				}
			case "llama-server":
				g := ggufCmdRE.FindStringSubmatch(cmd)
				if g == nil {
					t.Errorf("%s: llama-server command %q is not `llama-server -hf <repo>:<tag> --port N`", m.ID, cmd)
				} else if !verifiedGGUFTags[g[1]] {
					t.Errorf("%s: GGUF tag %q was not resolved on Hugging Face", m.ID, g[1])
				}
			case "vllm":
				g := vllmCmdRE.FindStringSubmatch(cmd)
				if g == nil {
					t.Errorf("%s: vllm command %q is not `vllm serve <repo> [flags]`", m.ID, cmd)
					continue
				}
				weights, ok := verifiedVLLMRepos[g[1]]
				switch {
				case !ok:
					t.Errorf("%s: vLLM repo %q was not read from Hugging Face", m.ID, g[1])
				case g[2] == "awq" && weights != "awq":
					t.Errorf("%s: %q asks for AWQ on a repo holding %s weights", m.ID, cmd, weights)
				}
			case "bridge":
				// Prose for a bridge the provider runs; it names no artifact to pull.
			default:
				t.Errorf("%s: unknown runner key %q", m.ID, runner)
			}
		}
	}
}

// sweepMachines are computers providers bring, written as detection or ct-profile flags fill them.
func sweepMachines() []proto.Hardware {
	var hs []proto.Hardware
	for _, os := range []string{"macOS 15.7", "macOS 26.2"} {
		for _, gb := range []int{8, 16, 24, 32, 36, 48, 64, 96, 128, 192} {
			hs = append(hs, proto.Hardware{OS: os, Arch: "arm64", Chip: "Apple M4", GPU: "Apple M4",
				MemoryGB: gb, GPUVendor: "apple", MemoryArchitecture: "unified"})
		}
	}
	for _, vram := range []int{8, 12, 16, 24, 32, 48} {
		hs = append(hs, proto.Hardware{OS: "Ubuntu 24.04", Arch: "amd64", MemoryGB: 64, GPU: "NVIDIA GPU",
			GPUVendor: "nvidia", GPUCount: 1, GPUVRAMGB: vram, GPUAllocatableGB: vram, MemoryArchitecture: "discrete"})
	}
	hs = append(hs,
		proto.Hardware{OS: "Ubuntu 24.04", Arch: "amd64", MemoryGB: 128, GPU: "2× NVIDIA GeForce RTX 4090 (24 GB)",
			GPUVendor: "nvidia", GPUCount: 2, GPUVRAMGB: 48, GPUAllocatableGB: 48, MemoryArchitecture: "discrete"},
		proto.Hardware{OS: "Ubuntu 24.04", Arch: "amd64", MemoryGB: 64, GPU: "AMD Radeon RX 7900 XTX (24 GB)",
			GPUVendor: "amd", GPUCount: 1, GPUVRAMGB: 24, GPUAllocatableGB: 24, MemoryArchitecture: "discrete"},
		proto.Hardware{OS: "Windows 11", Arch: "amd64", MemoryGB: 32, GPU: "NVIDIA GeForce RTX 3060 (12 GB)",
			GPUVendor: "nvidia", GPUCount: 1, GPUVRAMGB: 12, GPUAllocatableGB: 12, MemoryArchitecture: "discrete"},
		proto.Hardware{OS: "Debian Linux", Arch: "amd64", Chip: "Intel Xeon", MemoryGB: 16},
		proto.Hardware{OS: "Debian Linux", Arch: "amd64", Chip: "Intel Xeon", MemoryGB: 64},
	)
	return hs
}

// footprintGiB is the download (Ollama tag) or the weights (bridge) of a pick, in GiB, or 0 when
// no fact was read for it.
func footprintGiB(p ModelPick) float64 {
	if b, ok := verifiedWeightsBytes[p.ID]; ok {
		return float64(b) / (1 << 30)
	}
	if g := ollamaCmdRE.FindStringSubmatch(p.RunnerCommands["ollama"]); g != nil {
		return float64(verifiedOllamaBytes[g[1]]) / (1 << 30)
	}
	return 0
}

// TestPicksFitTheirDownload fails when the recommender offers a model whose download or weights
// exceed the machine's usable GPU memory budget, for any modality, top pick or alternate.
func TestPicksFitTheirDownload(t *testing.T) {
	for _, h := range sweepMachines() {
		rep, err := Recommend(h, Options{})
		if err != nil {
			t.Fatalf("Recommend(%s %d GB): %v", h.OS, h.MemoryGB, err)
		}
		usable := float64(rep.Classification.UsableGPUMemoryGB)
		for _, mr := range rep.Modalities {
			picks := append([]ModelPick{}, mr.Alternates...)
			if mr.Top != nil {
				picks = append(picks, *mr.Top)
			}
			for _, p := range picks {
				if need := footprintGiB(p); need > usable {
					t.Errorf("%s: %s offers %s, a %.2f GiB download, on a %.0f GiB budget",
						rep.Classification.Summary, mr.Modality, p.ID, need, usable)
				}
			}
		}
	}
}

// catalogLicenceID turns a catalog licence label into a Hugging Face licence id: lower case,
// any parenthetical note dropped, spaces as hyphens ("Fish Audio Research License (non-commercial)"
// becomes "fish-audio-research-license").
func catalogLicenceID(label string) string {
	if i := strings.Index(label, "("); i >= 0 {
		label = label[:i]
	}
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(label)), " ", "-")
}

// TestCatalogMatchesModelCards fails when an entry's licence or parameter count disagrees with its
// model card, or when an entry has no model card on record.
func TestCatalogMatchesModelCards(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range cat.Models {
		card, ok := verifiedModelCards[m.ID]
		if !ok {
			t.Errorf("%s: no model card on record; read its licence and parameters first", m.ID)
			continue
		}
		if got := catalogLicenceID(m.Licence); got != card.licence {
			t.Errorf("%s: licence %q, model card %s says %s", m.ID, m.Licence, card.repo, card.licence)
		}
		if card.paramsB > 0 && math.Abs(m.ParamsTotalB-card.paramsB)/card.paramsB > 0.10 {
			t.Errorf("%s: %.3gB parameters, model card %s counts %.3gB", m.ID, m.ParamsTotalB, card.repo, card.paramsB)
		}
	}
	for _, m := range cat.Models {
		if m.ID == "aa-z-image-turbo" && m.Creator != "Tongyi-MAI" {
			t.Errorf("%s: creator %q, Hugging Face author is Tongyi-MAI", m.ID, m.Creator)
		}
	}
}

// assertOnlyThePinnedRowScores merges a board holding others (rows under other ids, which
// share words or a name with the entry) and fails when they change the entry; it merges them
// again with pinned, the entry's own row, and fails unless that row's score and name arrive.
func assertOnlyThePinnedRowScores(t *testing.T, entryID, board string, others []AAModel, pinned AAModel) {
	t.Helper()
	cat := unscoredCatalog(t)
	before := entryByID(t, cat, entryID)
	if pinned.ID != before.AAID {
		t.Fatalf("%s pins %q, the test's row is %q", entryID, before.AAID, pinned.ID)
	}
	res, err := MergeArtificialAnalysis(cat, []AABoard{{Board: board, Metric: "Example Arena Elo", Rows: others}}, "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	if after := entryByID(t, res.Catalog, entryID); !reflect.DeepEqual(after, before) {
		t.Errorf("%s changed from rows it does not pin:\n%+v\n%+v", entryID, before, after)
	}
	res, err = MergeArtificialAnalysis(cat, []AABoard{{Board: board, Metric: "Example Arena Elo", Rows: append(slices.Clone(others), pinned)}}, "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	if after := entryByID(t, res.Catalog, entryID); after.Score == nil || *after.Score != *pinned.Score || after.AAName != pinned.Name {
		t.Errorf("%s did not take its pinned row's score %v (%q): %+v", entryID, *pinned.Score, pinned.Name, after)
	}
}

// TestFluxSchnellEntryTakesNoDevScore fails when an Artificial Analysis row for FLUX.1 [dev],
// which is under a non-commercial licence, or any row other than the pinned one, would update
// the Apache-2.0 FLUX.1 [schnell] entry.
func TestFluxSchnellEntryTakesNoDevScore(t *testing.T) {
	assertOnlyThePinnedRowScores(t, "aa-flux-schnell-dev", "text-to-image", []AAModel{
		{ID: "5c0d7e3a-1d2b-4c5d-8e6f-00000000d001", Name: "FLUX.1 [dev]", Slug: "flux-1-dev", Score: ptr(1100)},
		{ID: "5c0d7e3a-1d2b-4c5d-8e6f-00000000d002", Name: "FLUX.1 [schnell]", Slug: "flux-1-schnell", Score: ptr(1150)},
	}, AAModel{ID: "d77cfc0a-2fa1-4f8e-9f7f-a666b348b1e9", Name: "FLUX.1 [schnell]", Slug: "flux-1-schnell", Score: ptr(1000)})
}

// TestFormatTextPrintsThePrimaryBackendsCommand fails when the text report prints a runner
// command other than the recommended primary backend's, or prints different text between runs.
func TestFormatTextPrintsThePrimaryBackendsCommand(t *testing.T) {
	cases := []struct {
		name string
		h    proto.Hardware
		want string // the multimodal pick's command line
	}{
		{"48 GB Mac, Ollama (Metal) primary",
			proto.Hardware{OS: "macOS 15.7", Arch: "arm64", Chip: "Apple M4 Pro", GPU: "Apple M4 Pro",
				MemoryGB: 48, GPUVendor: "apple", MemoryArchitecture: "unified"},
			"      ollama: ollama pull "},
		{"16 GB CPU-only Linux, llama-server CPU primary",
			proto.Hardware{OS: "Debian Linux", Arch: "amd64", Chip: "Intel Xeon", MemoryGB: 16},
			"      llama-server: llama-server -hf "},
		// The catalog's vllm lines load BF16 or FP8 weights that the 4-bit fit never sized, so a
		// single 24 GB card gets Ollama's command (#377).
		{"24 GB RTX 4090 Linux, Ollama (CUDA) primary",
			proto.Hardware{OS: "Ubuntu 24.04", Arch: "amd64", MemoryGB: 64, GPU: "NVIDIA GeForce RTX 4090 (24 GB)",
				GPUVendor: "nvidia", GPUCount: 1, GPUVRAMGB: 24, GPUAllocatableGB: 24, MemoryArchitecture: "discrete"},
			"      ollama: ollama pull "},
	}
	for _, tc := range cases {
		rep, err := Recommend(tc.h, Options{Modality: "multimodal"})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		first := FormatText(rep)
		for range 40 {
			if again := FormatText(rep); again != first {
				t.Fatalf("%s: FormatText differs between runs:\n%s\n---\n%s", tc.name, first, again)
			}
		}
		if !strings.Contains(first, "\n"+tc.want) {
			t.Errorf("%s: want a line starting %q, got:\n%s", tc.name, tc.want, first)
		}
	}
}

// TestFormatTextShowsEachPicksLicence fails when the text report names a modality's pick without
// its licence, so a provider could serve a non-commercial model without seeing so.
func TestFormatTextShowsEachPicksLicence(t *testing.T) {
	h := proto.Hardware{OS: "macOS 15.7", Arch: "arm64", Chip: "Apple M4 Pro", GPU: "Apple M4 Pro",
		MemoryGB: 48, GPUVendor: "apple", MemoryArchitecture: "unified"}
	rep, err := Recommend(h, Options{})
	if err != nil {
		t.Fatal(err)
	}
	txt := FormatText(rep)
	for _, mr := range rep.Modalities {
		if mr.Top == nil {
			continue
		}
		var line string
		for _, l := range strings.Split(txt, "\n") {
			if strings.HasPrefix(l, "  - "+mr.Modality+":") {
				line = l
			}
		}
		if !strings.Contains(line, mr.Top.Licence) {
			t.Errorf("%s line %q lacks the pick's licence %q", mr.Modality, line, mr.Top.Licence)
		}
	}
}

// TestCatalogMinimumsCoverFootprints fails when an entry's min_memory_gb is below its Ollama
// download or bridge weights in GiB, rounded up, whatever machines the sweep happens to hold.
func TestCatalogMinimumsCoverFootprints(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range cat.Models {
		footprint := footprintGiB(ModelPick{ID: m.ID, RunnerCommands: m.RunnerCommands})
		if need := int(math.Ceil(footprint)); m.MinMemoryGB < need {
			t.Errorf("%s: min_memory_gb %d, its footprint is %.2f GiB, so at least %d", m.ID, m.MinMemoryGB, footprint, need)
		}
	}
}

// TestFishS2EntryTakesNoDramaScore fails when an Artificial Analysis row for Fish Audio Drama 3,
// a different 35.9B model under another licence, or any row other than the pinned one, would
// update the Fish Audio S2 Pro entry.
func TestFishS2EntryTakesNoDramaScore(t *testing.T) {
	assertOnlyThePinnedRowScores(t, "aa-fish-audio-s2", "text-to-speech", []AAModel{
		{ID: "5c0d7e3a-1d2b-4c5d-8e6f-00000000f001", Name: "Fish Audio Drama 3", Slug: "fish-audio-drama-3", Score: ptr(1300)},
		{ID: "5c0d7e3a-1d2b-4c5d-8e6f-00000000f002", Name: "Fish Audio S2 Pro", Slug: "fish-audio-s2-pro", Score: ptr(1250)},
	}, AAModel{ID: "794ee34e-8276-4119-9aae-eff196fee678", Name: "Fish Audio S2 Pro", Slug: "fish-audio-s2-pro", Score: ptr(1050)})
}
