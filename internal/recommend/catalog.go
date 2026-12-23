// Package recommend classifies producer hardware and recommends inference backends and
// open-weights multimodal or single-modality models using a dated Artificial Analysis catalog.
package recommend

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

//go:embed catalog.json
var embeddedCatalogJSON []byte

// AttributionLine and NonEndorsementNotice go with every output that shows catalog figures read
// from Artificial Analysis: the refresh report, and the profiler's text and JSON reports.
const (
	AttributionLine      = "Source: Artificial Analysis (https://artificialanalysis.ai)"
	NonEndorsementNotice = "Model tiers and picks are derived by Community Tokens from Artificial Analysis data and do not represent the views or endorsement of Artificial Analysis."
)

// ValidModalities lists every modality the recommender scores in canonical order.
var ValidModalities = []string{
	"multimodal",
	"chat",
	"coding",
	"images",
	"speech",
	"transcriptions",
	"videos",
}

// Catalog holds a dated snapshot of open-weights models aligned with Artificial Analysis.
type Catalog struct {
	SchemaVersion int          `json:"schema_version"`
	FetchedAt     string       `json:"fetched_at"`
	Source        string       `json:"source"`
	SourceURL     string       `json:"source_url"`
	Notes         string       `json:"notes,omitempty"`
	Models        []ModelEntry `json:"models"`
}

// ModelEntry describes one open-weights candidate model and its local hardware requirements.
type ModelEntry struct {
	ID                  string            `json:"id"`
	AAID                string            `json:"aa_id,omitempty"`   // the pinned Artificial Analysis row id, a UUID
	AAName              string            `json:"aa_name,omitempty"` // the pinned row's name, as the last refresh read it
	AAMatchNames        []string          `json:"aa_match_names,omitempty"`
	Name                string            `json:"name"`
	Creator             string            `json:"creator"`
	Licence             string            `json:"licence"`
	OpenWeights         bool              `json:"open_weights"`
	Modalities          []string          `json:"modalities"`
	Architecture        string            `json:"architecture"` // "dense", "moe", "diffusion"
	ParamsTotalB        float64           `json:"params_total_b"`
	ParamsActiveB       float64           `json:"params_active_b"`
	Quantization        string            `json:"quantization"`
	MinMemoryGB         int               `json:"min_memory_gb"`
	RecommendedMemoryGB int               `json:"recommended_memory_gb"`
	SupportedVendors    []string          `json:"supported_vendors"`
	QualityTier         int               `json:"quality_tier"`               // the maintainer's tier; the refresh never writes it, and Recommend ranks on RankedTiers
	Score               *float64          `json:"score,omitempty"`            // the pinned row's score, as the last refresh read it
	ScoreMetric         string            `json:"score_metric,omitempty"`     // the board and scale Score is on
	ScoreFetchedAt      string            `json:"score_fetched_at,omitempty"` // YYYY-MM-DD the refresh read Score
	ScoreboardMetric    string            `json:"scoreboard_metric"`
	ScoreboardURL       string            `json:"scoreboard_url"`
	RunnerCommands      map[string]string `json:"runner_commands"`
}

// DefaultCatalog parses and validates the embedded Artificial Analysis open-weights snapshot.
func DefaultCatalog() (Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(embeddedCatalogJSON, &c); err != nil {
		return Catalog{}, fmt.Errorf("decoding embedded model catalog: %w", err)
	}
	if err := ValidateCatalog(c); err != nil {
		return Catalog{}, err
	}
	return c, nil
}

// LoadCatalogFile loads and validates an external refreshed catalog JSON file, allowing providers
// and skills to evaluate newly researched frontier open-weights releases without rebuilding Go code.
func LoadCatalogFile(path string) (Catalog, error) {
	b, err := os.ReadFile(path) //nolint:gosec // G304: explicit user-supplied --catalog file path
	if err != nil {
		return Catalog{}, fmt.Errorf("reading catalog %s: %w", path, err)
	}
	var c Catalog
	if err := json.Unmarshal(b, &c); err != nil {
		return Catalog{}, fmt.Errorf("decoding catalog %s: %w", path, err)
	}
	if err := ValidateCatalog(c); err != nil {
		return Catalog{}, err
	}
	return c, nil
}

// MarshalCatalog encodes c as the refresh writes catalog.json: two-space indents, HTML
// characters left as they are, and a closing newline.
func MarshalCatalog(c Catalog) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(c); err != nil {
		return nil, fmt.Errorf("encoding catalog: %w", err)
	}
	return buf.Bytes(), nil
}

// CatalogStaleDays is the age threshold after which a snapshot carries a refresh reminder.
const CatalogStaleDays = 30

// StaleWarning returns a non-empty reminder when the catalog snapshot is older than
// CatalogStaleDays relative to now, encouraging a fresh Artificial Analysis research pass.
func (c Catalog) StaleWarning(now time.Time) string {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(c.FetchedAt))
	if err != nil {
		return ""
	}
	age := int(now.UTC().Sub(t).Hours() / 24)
	if age > CatalogStaleDays {
		return fmt.Sprintf("Catalog snapshot is %d days old (fetched %s); run a fresh Artificial Analysis research pass and refresh catalog.json.", age, c.FetchedAt)
	}
	return ""
}

// aaIDPattern matches the UUIDs Artificial Analysis gives its rows.
var aaIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidateCatalog enforces strict provenance, open-weights status, valid modalities and positive
// memory bounds so broken or unattributed entries cannot reach compute providers. A pin is a
// UUID on one board, and a score carries its pin, metric and read date.
func ValidateCatalog(c Catalog) error {
	if c.SchemaVersion != 1 && c.SchemaVersion != 2 {
		return fmt.Errorf("catalog schema_version %d is neither 1 nor 2", c.SchemaVersion)
	}
	if strings.TrimSpace(c.FetchedAt) == "" {
		return errors.New("catalog missing fetched_at date")
	}
	if !strings.HasPrefix(strings.TrimSpace(c.SourceURL), "https://") {
		return errors.New("catalog missing https source_url")
	}
	if len(c.Models) == 0 {
		return errors.New("catalog contains zero models")
	}
	seen := make(map[string]bool, len(c.Models))
	for i, m := range c.Models {
		if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Name) == "" {
			return fmt.Errorf("catalog model[%d] missing id or name", i)
		}
		if seen[m.ID] {
			return fmt.Errorf("catalog duplicate model id %q", m.ID)
		}
		seen[m.ID] = true
		if !m.OpenWeights {
			return fmt.Errorf("catalog model %q is not open_weights", m.ID)
		}
		if !strings.HasPrefix(strings.TrimSpace(m.ScoreboardURL), "https://") {
			return fmt.Errorf("catalog model %q missing https scoreboard_url", m.ID)
		}
		if len(m.Modalities) == 0 {
			return fmt.Errorf("catalog model %q has zero modalities", m.ID)
		}
		for _, mod := range m.Modalities {
			if !slices.Contains(ValidModalities, mod) {
				return fmt.Errorf("catalog model %q has unknown modality %q", m.ID, mod)
			}
		}
		if m.MinMemoryGB <= 0 || m.RecommendedMemoryGB < m.MinMemoryGB {
			return fmt.Errorf("catalog model %q has invalid memory bounds (%d/%d GB)", m.ID, m.MinMemoryGB, m.RecommendedMemoryGB)
		}
		if len(m.SupportedVendors) == 0 {
			return fmt.Errorf("catalog model %q lists zero supported_vendors", m.ID)
		}
		if err := validateScore(m); err != nil {
			return fmt.Errorf("catalog model %q %w", m.ID, err)
		}
	}
	return nil
}

func validateScore(m ModelEntry) error {
	if m.AAID != "" {
		if !aaIDPattern.MatchString(m.AAID) {
			return fmt.Errorf("has aa_id %q, which is not a UUID", m.AAID)
		}
		if _, err := entryBoard(m.Modalities); err != nil {
			return fmt.Errorf("pins aa_id %s, but %w", m.AAID, err)
		}
	}
	if m.Score == nil {
		if m.ScoreMetric != "" || m.ScoreFetchedAt != "" {
			return errors.New("has score_metric or score_fetched_at without a score")
		}
		return nil
	}
	if m.AAID == "" {
		return errors.New("has a score without an aa_id")
	}
	if strings.TrimSpace(m.ScoreMetric) == "" {
		return errors.New("has a score without a score_metric")
	}
	if _, err := time.Parse("2006-01-02", m.ScoreFetchedAt); err != nil {
		return fmt.Errorf("has score_fetched_at %q, which is not a YYYY-MM-DD date", m.ScoreFetchedAt)
	}
	return nil
}
