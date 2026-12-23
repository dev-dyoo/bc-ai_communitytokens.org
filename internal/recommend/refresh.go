package recommend

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// DefaultAABaseURL is the Artificial Analysis API v2 root.
const DefaultAABaseURL = "https://artificialanalysis.ai/api/v2"

const (
	maxAAResponseBytes = 16 << 20 // 16 MiB safety bound per API response
	aaHTTPTimeout      = 30 * time.Second
	maxUnmappedPerMod  = 8
)

// AAModel represents one normalized open-weights model record parsed from Artificial Analysis API v2.
type AAModel struct {
	ID          string
	Name        string
	Slug        string
	Creator     string
	Modality    string // "language", "images", "speech", "videos"
	OpenWeights bool
	Score       float64
	Metric      string
}

// RefreshOptions configures RefreshFromArtificialAnalysis.
type RefreshOptions struct {
	BaseURL string
	APIKey  string
	Now     func() time.Time
}

// EndpointStatus records whether one Artificial Analysis API v2 scoreboard endpoint succeeded.
type EndpointStatus struct {
	Modality string `json:"modality"`
	Path     string `json:"path"`
	OK       bool   `json:"ok"`
	Fetched  int    `json:"fetched"`
	Note     string `json:"note,omitempty"`
}

// RefreshResult summarizes a catalog refresh against Artificial Analysis API v2.
type RefreshResult struct {
	Catalog         Catalog          `json:"catalog"`
	UpdatedCount    int              `json:"updated_count"`
	UpdatedModels   []string         `json:"updated_models,omitempty"`
	UnmappedLeaders []AAModel        `json:"unmapped_leaders,omitempty"`
	Endpoints       []EndpointStatus `json:"endpoints"`
}

func validateAABaseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid Artificial Analysis base URL %q", raw)
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("base URL %q must use https", raw)
		}
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func aaHTTPClient() *http.Client {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	}
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{Timeout: aaHTTPTimeout, Transport: tr}
}

type aaEndpointSpec struct {
	modality string
	paths    []string
	metric   string
}

var aaEndpoints = []aaEndpointSpec{
	{
		modality: "language",
		paths:    []string{"/language/models/free", "/data/llms/models"},
		metric:   "Artificial Analysis Intelligence Index (Open Weights)",
	},
	{
		modality: "images",
		paths:    []string{"/media/text-to-image/models/free", "/data/media/text-to-image"},
		metric:   "Artificial Analysis Image Arena Elo (Open Weights)",
	},
	{
		modality: "speech",
		paths:    []string{"/media/text-to-speech/models/free", "/data/media/text-to-speech"},
		metric:   "Artificial Analysis Speech Arena Elo (Open Weights)",
	},
	{
		modality: "videos",
		paths:    []string{"/media/text-to-video/models/free", "/data/media/text-to-video"},
		metric:   "Artificial Analysis Video Arena Elo (Open Weights)",
	},
}

// RefreshFromArtificialAnalysis fetches live open-weights rankings from Artificial Analysis API v2,
// merges verified scores and stable IDs into base, flags unmapped frontier open-weights models and
// validates the resulting catalog.
func RefreshFromArtificialAnalysis(ctx context.Context, base Catalog, opts RefreshOptions) (RefreshResult, error) {
	if err := ValidateCatalog(base); err != nil {
		return RefreshResult{}, err
	}
	if strings.TrimSpace(opts.APIKey) == "" {
		return RefreshResult{}, errors.New("ARTIFICIAL_ANALYSIS_API_KEY is required")
	}
	baseURL := opts.BaseURL
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultAABaseURL
	}
	cleanBase, err := validateAABaseURL(baseURL)
	if err != nil {
		return RefreshResult{}, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	client := aaHTTPClient()
	var allFetched []AAModel
	var statuses []EndpointStatus
	anyOK := false

	for _, spec := range aaEndpoints {
		var models []AAModel
		var usedPath string
		var lastErr error
		for _, p := range spec.paths {
			usedPath = p
			m, ferr := fetchAAEndpoint(ctx, client, cleanBase+p, opts.APIKey, spec.modality, spec.metric)
			if ferr == nil {
				models = m
				lastErr = nil
				break
			}
			lastErr = ferr
		}
		if lastErr != nil {
			statuses = append(statuses, EndpointStatus{
				Modality: spec.modality,
				Path:     usedPath,
				OK:       false,
				Note:     lastErr.Error(),
			})
			continue
		}
		anyOK = true
		allFetched = append(allFetched, models...)
		statuses = append(statuses, EndpointStatus{
			Modality: spec.modality,
			Path:     usedPath,
			OK:       true,
			Fetched:  len(models),
		})
	}
	if !anyOK {
		return RefreshResult{Endpoints: statuses}, errors.New("all Artificial Analysis API endpoints failed; check ARTIFICIAL_ANALYSIS_API_KEY and network access")
	}

	merged, updatedModels, unmapped := MergeArtificialAnalysis(base, allFetched, nowFn().UTC().Format("2006-01-02"))
	if err := ValidateCatalog(merged); err != nil {
		return RefreshResult{Endpoints: statuses}, err
	}
	return RefreshResult{
		Catalog:         merged,
		UpdatedCount:    len(updatedModels),
		UpdatedModels:   updatedModels,
		UnmappedLeaders: unmapped,
		Endpoints:       statuses,
	}, nil
}

func fetchAAEndpoint(ctx context.Context, client *http.Client, rawURL, apiKey, modality, metric string) ([]AAModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAAResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxAAResponseBytes {
		return nil, fmt.Errorf("response from %s exceeded size limit", rawURL)
	}
	return parseAAModelsJSON(body, modality, metric)
}

// parseAAModelsJSON tolerates the documented Artificial Analysis v2 response envelopes:
// either {"data": [...]} or a top-level JSON array, extracting id, name, slug, creator,
// open_weights status and headline Intelligence Index or Arena Elo score.
func parseAAModelsJSON(body []byte, modality, metric string) ([]AAModel, error) {
	var rawItems []json.RawMessage
	var env struct {
		Data   []json.RawMessage `json:"data"`
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(body, &env); err == nil && (len(env.Data) > 0 || len(env.Models) > 0) {
		if len(env.Data) > 0 {
			rawItems = env.Data
		} else {
			rawItems = env.Models
		}
	} else if err := json.Unmarshal(body, &rawItems); err != nil {
		return nil, fmt.Errorf("unexpected Artificial Analysis JSON shape: %w", err)
	}

	var out []AAModel
	for _, raw := range rawItems {
		var item struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Slug          string `json:"slug"`
			OpenWeights   *bool  `json:"open_weights"`
			IsOpenWeights *bool  `json:"is_open_weights"`
			License       string `json:"license"`
			ModelCreator  struct {
				Name string `json:"name"`
			} `json:"model_creator"`
			Creator     string   `json:"creator"`
			Elo         *float64 `json:"elo"`
			Evaluations struct {
				ArtificialAnalysisIntelligenceIndex *float64 `json:"artificial_analysis_intelligence_index"`
				ArtificialAnalysisCodingIndex       *float64 `json:"artificial_analysis_coding_index"`
			} `json:"evaluations"`
			IntelligenceIndex *float64 `json:"intelligence_index"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		if strings.TrimSpace(item.Name) == "" {
			continue
		}
		openW := false
		switch {
		case item.OpenWeights != nil:
			openW = *item.OpenWeights
		case item.IsOpenWeights != nil:
			openW = *item.IsOpenWeights
		case item.License != "":
			low := strings.ToLower(item.License)
			openW = strings.Contains(low, "apache") || strings.Contains(low, "mit") ||
				strings.Contains(low, "open") || strings.Contains(low, "gemma") ||
				strings.Contains(low, "llama") || strings.Contains(low, "bsd")
		}
		if !openW {
			continue
		}
		score := 0.0
		switch {
		case item.Evaluations.ArtificialAnalysisIntelligenceIndex != nil:
			score = *item.Evaluations.ArtificialAnalysisIntelligenceIndex
		case item.IntelligenceIndex != nil:
			score = *item.IntelligenceIndex
		case item.Elo != nil:
			score = *item.Elo
		case item.Evaluations.ArtificialAnalysisCodingIndex != nil:
			score = *item.Evaluations.ArtificialAnalysisCodingIndex
		}
		if score <= 0 {
			continue
		}
		creator := strings.TrimSpace(item.ModelCreator.Name)
		if creator == "" {
			creator = strings.TrimSpace(item.Creator)
		}
		out = append(out, AAModel{
			ID:          strings.TrimSpace(item.ID),
			Name:        strings.TrimSpace(item.Name),
			Slug:        strings.TrimSpace(item.Slug),
			Creator:     creator,
			Modality:    modality,
			OpenWeights: true,
			Score:       score,
			Metric:      metric,
		})
	}
	return out, nil
}

func normKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	r := strings.NewReplacer("_", " ", "-", " ", ":", " ")
	return strings.Join(strings.Fields(r.Replace(s)), " ")
}

func entryMatchesAA(e ModelEntry, aa AAModel) bool {
	if !aaModalityCompatible(e.Modalities, aa.Modality) {
		return false
	}
	if e.AAID != "" && aa.ID != "" && e.AAID == aa.ID {
		return true
	}
	aaName := normKey(aa.Name)
	aaSlug := normKey(aa.Slug)
	for _, alias := range e.AAMatchNames {
		k := normKey(alias)
		if k == "" {
			continue
		}
		if aaName == k || aaSlug == k || strings.Contains(aaName, k) || strings.Contains(aaSlug, k) {
			return true
		}
	}
	return false
}

func aaModalityCompatible(entryMods []string, aaMod string) bool {
	switch aaMod {
	case "language":
		return slices.Contains(entryMods, "multimodal") || slices.Contains(entryMods, "chat") || slices.Contains(entryMods, "coding")
	case "images":
		return slices.Contains(entryMods, "images")
	case "speech":
		return slices.Contains(entryMods, "speech")
	case "videos":
		return slices.Contains(entryMods, "videos")
	default:
		return false
	}
}

// normalizeTier maps an Artificial Analysis Intelligence Index (0-100) or Arena Elo (800-1500)
// into a comparable 1-100 QualityTier so intra-modality ranking follows verified AA scores.
func normalizeTier(modality string, score float64) int {
	if modality == "language" {
		tier := int(math.Round(score))
		return max(1, min(100, tier))
	}
	// Arena Elo typically spans ~800 to ~1450; map linearly into 40..100.
	scaled := int(math.Round(40 + ((score - 800) / 650.0 * 60.0)))
	return max(1, min(100, scaled))
}

// MergeArtificialAnalysis applies fetched Artificial Analysis open-weights models onto base,
// returning the updated catalog, a list of updated model descriptions and the top unmapped
// open-weights leaders per modality.
func MergeArtificialAnalysis(base Catalog, fetched []AAModel, fetchedAt string) (merged Catalog, updated []string, unmapped []AAModel) {
	merged = base
	merged.FetchedAt = fetchedAt
	merged.Models = make([]ModelEntry, len(base.Models))
	copy(merged.Models, base.Models)

	matchedAA := make([]bool, len(fetched))
	for i := range merged.Models {
		bestIdx := -1
		for j, aa := range fetched {
			if !entryMatchesAA(merged.Models[i], aa) {
				continue
			}
			if bestIdx == -1 || aa.Score > fetched[bestIdx].Score {
				bestIdx = j
			}
		}
		if bestIdx >= 0 {
			aa := fetched[bestIdx]
			matchedAA[bestIdx] = true
			if aa.ID != "" {
				merged.Models[i].AAID = aa.ID
			}
			sc := math.Round(aa.Score*100) / 100
			merged.Models[i].Score = &sc
			merged.Models[i].QualityTier = normalizeTier(aa.Modality, aa.Score)
			if aa.Metric != "" {
				merged.Models[i].ScoreboardMetric = aa.Metric
			}
			updated = append(updated, fmt.Sprintf("%s: %.2f (%s)", merged.Models[i].Name, sc, aa.Name))
		}
	}

	byMod := map[string][]AAModel{}
	for j, aa := range fetched {
		if matchedAA[j] {
			continue
		}
		byMod[aa.Modality] = append(byMod[aa.Modality], aa)
	}
	for _, mod := range []string{"language", "images", "speech", "videos"} {
		list := byMod[mod]
		slices.SortStableFunc(list, func(a, b AAModel) int {
			if c := cmp.Compare(b.Score, a.Score); c != 0 {
				return c
			}
			return cmp.Compare(a.Name, b.Name)
		})
		limit := min(len(list), maxUnmappedPerMod)
		unmapped = append(unmapped, list[:limit]...)
	}
	return merged, updated, unmapped
}

// FormatRefreshMarkdown formats RefreshResult as a concise Markdown summary for pull requests and
// GitHub Actions step summaries.
func FormatRefreshMarkdown(r RefreshResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Artificial Analysis Catalog Refresh (%s)\n\n", r.Catalog.FetchedAt)
	fmt.Fprintf(&b, "Updated **%d** mapped open-weights models.\n\n", r.UpdatedCount)

	fmt.Fprintf(&b, "### Endpoints\n\n")
	for _, ep := range r.Endpoints {
		if ep.OK {
			fmt.Fprintf(&b, "- `%s` (`%s`): fetched %d open-weights models\n", ep.Modality, ep.Path, ep.Fetched)
		} else {
			fmt.Fprintf(&b, "- `%s` (`%s`): skipped (%s)\n", ep.Modality, ep.Path, ep.Note)
		}
	}

	if len(r.UpdatedModels) > 0 {
		fmt.Fprintf(&b, "\n### Updated scores\n\n")
		for _, line := range r.UpdatedModels {
			fmt.Fprintf(&b, "- %s\n", line)
		}
	}

	if len(r.UnmappedLeaders) > 0 {
		fmt.Fprintf(&b, "\n### New top open-weights models without a local recipe yet\n\n")
		fmt.Fprintf(&b, "Review these leaders from Artificial Analysis and add verified quantization and runner recipes to `internal/recommend/catalog.json` when local engines support them:\n\n")
		for _, m := range r.UnmappedLeaders {
			fmt.Fprintf(&b, "- **%s** (`%s`, %s, score %.2f, id `%s`)\n", m.Name, m.Modality, m.Creator, m.Score, m.ID)
		}
	}
	return b.String()
}
