// Package recommend classifies producer hardware and recommends inference backends and
// open-weights multimodal or single-modality models using a dated Artificial Analysis catalog.
package recommend

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

//go:embed catalog.json
var embeddedCatalogJSON []byte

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
	AAID                string            `json:"aa_id,omitempty"`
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
	QualityTier         int               `json:"quality_tier"`
	Score               *float64          `json:"score,omitempty"` // verified Artificial Analysis score when fetched from API v2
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

// ValidateCatalog enforces strict provenance, open-weights status, valid modalities and positive
// memory bounds so broken or unattributed entries cannot reach compute providers.
func ValidateCatalog(c Catalog) error {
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
	}
	return nil
}
