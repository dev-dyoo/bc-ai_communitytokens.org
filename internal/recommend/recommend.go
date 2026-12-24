package recommend

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// Options tunes Recommend for a single modality or live fleet coverage.
type Options struct {
	Modality    string         // "" or "all", or one of ValidModalities
	FleetSupply map[string]int // optional online box counts by capability ("chat", "images", "speech", "transcriptions", "videos")
	Catalog     *Catalog       // optional catalog override; nil uses DefaultCatalog()
}

// ModelPick is one ranked model recommendation that fits the classified hardware.
type ModelPick struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Creator             string            `json:"creator"`
	Licence             string            `json:"licence"`
	Architecture        string            `json:"architecture"`
	ParamsTotalB        float64           `json:"params_total_b"`
	ParamsActiveB       float64           `json:"params_active_b"`
	Quantization        string            `json:"quantization"`
	MinMemoryGB         int               `json:"min_memory_gb"`
	RecommendedMemoryGB int               `json:"recommended_memory_gb"`
	Headroom            string            `json:"headroom"` // "comfortable" or "tight"
	ScoreboardMetric    string            `json:"scoreboard_metric"`
	ScoreboardURL       string            `json:"scoreboard_url"`
	Score               *float64          `json:"score,omitempty"`        // the Artificial Analysis score the tier was ranked on
	ScoreMetric         string            `json:"score_metric,omitempty"` // the board and scale of Score
	AAName              string            `json:"aa_name,omitempty"`      // the Artificial Analysis row Score was read from
	RunnerCommands      map[string]string `json:"runner_commands"`
	Reason              string            `json:"reason"`
	FleetGap            bool              `json:"fleet_gap,omitempty"`
	rank                int
}

// ModalityRecommendation groups the ranked fitting picks for one modality.
type ModalityRecommendation struct {
	Modality   string      `json:"modality"`
	FleetGap   bool        `json:"fleet_gap,omitempty"`
	OnlineNow  *int        `json:"online_now,omitempty"`
	Top        *ModelPick  `json:"top,omitempty"`
	Alternates []ModelPick `json:"alternates,omitempty"`
}

// Attribution credits the source of the catalog's scores and says whose judgment the tiers are.
type Attribution struct {
	Source string `json:"source"`
	Notice string `json:"notice"`
}

// Report is the complete hardware profile, classification, backend selection and model
// recommendations for a compute provider's computer.
type Report struct {
	CatalogSource    string                   `json:"catalog_source"`
	CatalogSourceURL string                   `json:"catalog_source_url"`
	CatalogFetchedAt string                   `json:"catalog_fetched_at"`
	CatalogWarning   string                   `json:"catalog_warning,omitempty"`
	Attribution      Attribution              `json:"attribution"`
	Hardware         proto.Hardware           `json:"hardware"`
	Classification   MachineClass             `json:"classification"`
	Backends         []BackendPick            `json:"backends"`
	BestMultimodal   *ModelPick               `json:"best_multimodal,omitempty"`
	RecommendedFocus string                   `json:"recommended_focus"`
	Modalities       []ModalityRecommendation `json:"modalities"`
	WithoutFit       []string                 `json:"modalities_without_fit,omitempty"` // requested modalities no catalog model fits
}

// Recommend profiles h, classifies the computer, selects inference backends and picks the strongest
// fitting open-weights multimodal and specific-modality models from the Artificial Analysis catalog.
func Recommend(h proto.Hardware, opts Options) (Report, error) {
	var cat Catalog
	if opts.Catalog != nil {
		if err := ValidateCatalog(*opts.Catalog); err != nil {
			return Report{}, err
		}
		cat = *opts.Catalog
	} else {
		var err error
		cat, err = DefaultCatalog()
		if err != nil {
			return Report{}, err
		}
	}

	modFilter := strings.ToLower(strings.TrimSpace(opts.Modality))
	if modFilter == "" || modFilter == "all" {
		modFilter = ""
	} else if !slices.Contains(ValidModalities, modFilter) {
		return Report{}, fmt.Errorf("unknown modality %q (choose all or one of: %s)", opts.Modality, strings.Join(ValidModalities, ", "))
	}

	class := Classify(h)
	backends := RecommendBackends(class)

	targetModalities := ValidModalities
	if modFilter != "" {
		targetModalities = []string{modFilter}
	}

	tiers := RankedTiers(cat)
	modRecs := []ModalityRecommendation{} // an empty array in the JSON when nothing fits
	var withoutFit []string
	var bestMultimodal *ModelPick
	for _, mod := range targetModalities {
		rec := recommendForModality(class, cat, tiers, mod, opts.FleetSupply)
		if mod == "multimodal" && rec.Top != nil {
			cp := *rec.Top
			bestMultimodal = &cp
		}
		if rec.Top != nil {
			modRecs = append(modRecs, rec)
		} else {
			withoutFit = append(withoutFit, mod)
		}
	}

	// Sort modalities with fleet gaps ahead when fleet supply was supplied, keeping canonical order otherwise.
	if len(opts.FleetSupply) > 0 && modFilter == "" {
		slices.SortStableFunc(modRecs, func(a, b ModalityRecommendation) int {
			if a.FleetGap != b.FleetGap {
				if a.FleetGap {
					return -1
				}
				return 1
			}
			return 0
		})
	}

	return Report{
		CatalogSource:    cat.Source,
		CatalogSourceURL: cat.SourceURL,
		CatalogFetchedAt: cat.FetchedAt,
		CatalogWarning:   cat.StaleWarning(time.Now()),
		Attribution:      Attribution{Source: AttributionLine, Notice: NonEndorsementNotice},
		Hardware:         h,
		Classification:   class,
		Backends:         backends,
		BestMultimodal:   bestMultimodal,
		RecommendedFocus: buildRecommendedFocus(class, modRecs, bestMultimodal),
		Modalities:       modRecs,
		WithoutFit:       withoutFit,
	}, nil
}

func capabilityForModality(mod string) string {
	switch mod {
	case "multimodal", "chat", "coding":
		return proto.CapChat
	case "images":
		return proto.CapImages
	case "speech":
		return proto.CapSpeech
	case "transcriptions":
		return proto.CapTranscriptions
	case "videos":
		return proto.CapVideos
	default:
		return mod
	}
}

// recommendForModality ranks the fitting entries for mod on tiers, the RankedTiers of cat.
func recommendForModality(class MachineClass, cat Catalog, tiers map[string]int, mod string, fleet map[string]int) ModalityRecommendation {
	rec := ModalityRecommendation{Modality: mod}
	capName := capabilityForModality(mod)
	if fleet != nil {
		n := fleet[capName]
		rec.OnlineNow = &n
		if n == 0 {
			rec.FleetGap = true
		}
	}

	var picks []ModelPick
	for _, m := range cat.Models {
		if !slices.Contains(m.Modalities, mod) {
			continue
		}
		if !slices.Contains(m.SupportedVendors, class.GPUVendor) {
			continue
		}
		if m.MinMemoryGB > class.UsableGPUMemoryGB {
			continue
		}
		headroom := "tight"
		score := tiers[m.ID] * 10
		if m.RecommendedMemoryGB <= class.UsableGPUMemoryGB {
			headroom = "comfortable"
			score += 35
		}
		// Prefer MoE architectures on unified memory for fast token generation under large total parameter counts.
		if class.MemoryArchitecture == "unified" && m.Architecture == "moe" {
			score += 20
		}
		// Prefer compact active parameter counts on discrete GPUs up to 16 GB (15 GB usable) to stay within the 3-second TTFT target.
		if class.MemoryArchitecture == "discrete" && class.UsableGPUMemoryGB <= 15 && m.ParamsActiveB <= 9 {
			score += 10
		}

		reason := fmt.Sprintf("Fits %d GB usable budget (%s headroom, %s %s); %s.",
			class.UsableGPUMemoryGB, headroom, m.Quantization, m.Architecture, tierReason(m))
		if rec.FleetGap {
			reason += fmt.Sprintf(" Fills an active network gap: 0 online %s boxes right now.", capName)
		}

		picks = append(picks, ModelPick{
			ID:                  m.ID,
			Name:                m.Name,
			Creator:             m.Creator,
			Licence:             m.Licence,
			Architecture:        m.Architecture,
			ParamsTotalB:        m.ParamsTotalB,
			ParamsActiveB:       m.ParamsActiveB,
			Quantization:        m.Quantization,
			MinMemoryGB:         m.MinMemoryGB,
			RecommendedMemoryGB: m.RecommendedMemoryGB,
			Headroom:            headroom,
			ScoreboardMetric:    m.ScoreboardMetric,
			ScoreboardURL:       m.ScoreboardURL,
			Score:               m.Score,
			ScoreMetric:         m.ScoreMetric,
			AAName:              m.AAName,
			RunnerCommands:      m.RunnerCommands,
			Reason:              reason,
			FleetGap:            rec.FleetGap,
			rank:                score,
		})
	}

	slices.SortStableFunc(picks, func(a, b ModelPick) int {
		if c := cmp.Compare(b.rank, a.rank); c != 0 {
			return c
		}
		if c := cmp.Compare(b.RecommendedMemoryGB, a.RecommendedMemoryGB); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	if len(picks) > 0 {
		top := picks[0]
		rec.Top = &top
		if len(picks) > 1 {
			limit := min(len(picks), 3)
			rec.Alternates = picks[1:limit]
		}
	}
	return rec
}

// tierReason says where the tier an entry ranks on came from: the order of its Artificial
// Analysis score on its board (RankedTiers), or, without a score, its quality_tier as the
// catalog maintainer set it.
func tierReason(m ModelEntry) string {
	if m.Score == nil {
		return "curated tier, declared by the catalog maintainer"
	}
	row := m.AAName
	if row == "" {
		row = "Artificial Analysis row " + m.AAID
	}
	return fmt.Sprintf("tier from %s: %s for %s, read %s", m.ScoreMetric, formatScore(*m.Score), row, m.ScoreFetchedAt)
}

func buildRecommendedFocus(class MachineClass, mods []ModalityRecommendation, bestMM *ModelPick) string {
	for _, m := range mods {
		if m.FleetGap && m.Top != nil {
			return fmt.Sprintf("High impact gap: serve %s (%s) on this %s machine to cover an underserved modality.",
				m.Top.Name, m.Modality, class.Tier)
		}
	}
	if class.Tier == TierCPUOnly {
		return "CPU-only host: prioritize lightweight speech (Kokoro 82M), Whisper transcription or compact 4B chat."
	}
	if bestMM != nil {
		return fmt.Sprintf("Best overall fit: run %s (%s, %d GB min) on %s for strong multimodal and chat coverage.",
			bestMM.Name, bestMM.Quantization, bestMM.MinMemoryGB, class.Summary)
	}
	return "Serve a specialized single-modality model matched to this machine's usable memory budget."
}

// FormatText formats a Report for terminal output.
func FormatText(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Hardware profile & classification\n")
	fmt.Fprintf(&b, "  System: %s\n", r.Classification.Summary)
	if r.Classification.Chip != "" {
		fmt.Fprintf(&b, "  Chip:   %s\n", r.Classification.Chip)
	}
	if r.Classification.GPU != "" {
		fmt.Fprintf(&b, "  GPU:    %s\n", r.Classification.GPU)
	}
	fmt.Fprintf(&b, "  Focus:  %s\n", r.RecommendedFocus)

	fmt.Fprintf(&b, "\nRecommended inference backends\n")
	for _, be := range r.Backends {
		fmt.Fprintf(&b, "  - [%s] %s (%s): %s\n", be.Role, be.Name, strings.Join(be.Modalities, ", "), be.Reason)
	}

	fmt.Fprintf(&b, "\nRecommended models (catalog %s)\n", r.CatalogFetchedAt)
	if r.BestMultimodal != nil {
		fmt.Fprintf(&b, "  * Best multimodal: %s [%s, %d GB min / %d GB rec, %s]\n",
			r.BestMultimodal.Name, r.BestMultimodal.Quantization, r.BestMultimodal.MinMemoryGB,
			r.BestMultimodal.RecommendedMemoryGB, r.BestMultimodal.Licence)
	}
	for _, m := range r.Modalities {
		if m.Top == nil {
			continue
		}
		gapTag := ""
		if m.FleetGap {
			gapTag = " [FLEET GAP]"
		}
		fmt.Fprintf(&b, "  - %-14s %s (%s, %d GB min, %s, %s)%s\n",
			m.Modality+":", m.Top.Name, m.Top.Quantization, m.Top.MinMemoryGB, m.Top.Headroom, m.Top.Licence, gapTag)
		if runner, cmd, ok := commandFor(r.Backends, m.Modality, m.Top.RunnerCommands); ok {
			fmt.Fprintf(&b, "      %s: %s\n", runner, cmd)
		}
	}
	if len(r.WithoutFit) > 0 {
		fmt.Fprintf(&b, "  No catalog model fits this computer (%d GB usable) for: %s\n",
			r.Classification.UsableGPUMemoryGB, strings.Join(r.WithoutFit, ", "))
	}
	fmt.Fprintf(&b, "  %s\n  %s\n", AttributionLine, NonEndorsementNotice)
	return b.String()
}

// fallbackRunners orders the runner keys a pick's command is taken from when no recommended
// backend for its modality has one.
var fallbackRunners = []string{"ollama", "llama-server", "mlx", "vllm", "bridge"}

// commandFor picks the command to print for a pick: the first backend, in the report's order
// (primary first), that serves the modality and has a command in cmds; failing that, the first
// key in fallbackRunners, then the rest in name order. Go's random map order never decides it.
func commandFor(backends []BackendPick, modality string, cmds map[string]string) (runner, cmd string, ok bool) {
	for _, be := range backends {
		if be.RunnerKey == "" || !slices.Contains(be.Modalities, modality) {
			continue
		}
		if c, found := cmds[be.RunnerKey]; found {
			return be.RunnerKey, c, true
		}
	}
	for _, k := range fallbackRunners {
		if c, found := cmds[k]; found {
			return k, c, true
		}
	}
	rest := slices.Sorted(maps.Keys(cmds))
	if len(rest) == 0 {
		return "", "", false
	}
	return rest[0], cmds[rest[0]], true
}
