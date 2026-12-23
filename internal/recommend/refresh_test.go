package recommend

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// pinnedAAIDs holds each catalog entry's Artificial Analysis row: the row that matches how
// ct-agent serves the model, with thinking off (Muse Glimmer 1.5 has only an Xhigh row).
var pinnedAAIDs = map[string]string{
	"aa-qwen35-4b-vlm":          "30c9ba61-d0a1-4794-938e-35865f379d15",
	"aa-gemma4-e4b-it":          "5303601c-8133-4f52-bc4e-5241ee6b3c10",
	"aa-qwen35-9b-vlm":          "20da3b31-fc0a-4359-abec-d59367bf1d9f",
	"aa-gemma4-26b-vlm":         "70882ec6-914c-41f0-9754-5e8f75005f77",
	"aa-muse-glimmer-15-30b":    "79f4d93a-79c0-45cb-a5b0-7435a23ed35a",
	"aa-qwen4-35b-a3b":          "d3592abd-9b12-48be-abef-69e77074771c",
	"aa-qwen25-coder-7b":        "e410e854-104d-4b35-a171-899ff9d974bb",
	"aa-qwen25-coder-32b":       "04586102-6a28-48f8-a82e-85775d7ed779",
	"aa-z-image-turbo":          "d48735c9-9f0f-45b6-ad45-cc03eec252c8",
	"aa-flux-schnell-dev":       "d77cfc0a-2fa1-4f8e-9f7f-a666b348b1e9",
	"aa-kokoro-82m":             "6de03a42-66ce-484a-9c01-95fe9b4d7422",
	"aa-fish-audio-s2":          "794ee34e-8276-4119-9aae-eff196fee678",
	"aa-whisper-large-v3-turbo": "087013a3-3e75-4c4f-b31d-170628834d54",
}

// curatedTiers are the quality_tier values the catalog maintainer set when these tests were
// written. The refresh never writes quality_tier; unscoredCatalog sets these values so the tier
// expectations below hold when a maintainer later retiers an entry.
var curatedTiers = map[string]int{
	"aa-qwen35-4b-vlm": 62, "aa-gemma4-e4b-it": 66, "aa-qwen35-9b-vlm": 74, "aa-gemma4-26b-vlm": 84,
	"aa-muse-glimmer-15-30b": 90, "aa-qwen4-35b-a3b": 89, "aa-qwen25-coder-7b": 72, "aa-qwen25-coder-32b": 87,
	"aa-z-image-turbo": 80, "aa-flux-schnell-dev": 78, "aa-kokoro-82m": 82, "aa-fish-audio-s2": 90,
	"aa-whisper-large-v3-turbo": 88, "aa-wan21-t2v-13b": 78, "aa-wan22-14b-video": 92,
}

// unscoredCatalog is the embedded catalog with its score fields cleared and the tiers above.
// Tests that merge start from it, so they hold after the weekly refresh writes scores into
// catalog.json.
func unscoredCatalog(t *testing.T) Catalog {
	t.Helper()
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cat.Models = slices.Clone(cat.Models)
	for i := range cat.Models {
		m := &cat.Models[i]
		m.Score, m.ScoreMetric, m.ScoreFetchedAt, m.AAName = nil, "", "", ""
		if tier, ok := curatedTiers[m.ID]; ok {
			m.QualityTier = tier
		}
	}
	return cat
}

// TestCommittedCatalogPins fails when an entry's pin differs from the row chosen for it, a Wan
// entry gains a pin (neither is on the video board), or a language entry names the retired
// Coding Index.
func TestCommittedCatalogPins(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if cat.SchemaVersion != 2 {
		t.Errorf("schema_version %d, want 2", cat.SchemaVersion)
	}
	for _, m := range cat.Models {
		if want := pinnedAAIDs[m.ID]; m.AAID != want {
			t.Errorf("%s: aa_id %q, want %q", m.ID, m.AAID, want)
		}
		if strings.Contains(m.ScoreboardMetric, "Coding Index") {
			t.Errorf("%s: scoreboard_metric %q names the retired Coding Index", m.ID, m.ScoreboardMetric)
		}
	}
}

// TestCatalogFileIsInTheRefreshFormat fails when catalog.json differs from what the refresh
// writes for the same catalog, so a refresh pull request would show reformatting along with
// its score changes.
func TestCatalogFileIsInTheRefreshFormat(t *testing.T) {
	cat, err := DefaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	b, err := MarshalCatalog(cat)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(embeddedCatalogJSON) {
		t.Error("catalog.json is not in MarshalCatalog's format; rewrite it with MarshalCatalog")
	}
}

// TestValidateCatalogSchemaPinsAndScores fails when the validator accepts a schema it does not
// know, a pin that is not a UUID, a pin on an entry whose modalities span two boards, or a
// score without the pin, metric and read date that say where it came from.
func TestValidateCatalogSchemaPinsAndScores(t *testing.T) {
	base := unscoredCatalog(t)
	score := 31.0
	edit := func(f func(c *Catalog, m *ModelEntry)) Catalog {
		c := base
		c.Models = append([]ModelEntry{}, base.Models...)
		f(&c, &c.Models[0])
		return c
	}
	scored := func(_ *Catalog, m *ModelEntry) {
		m.Score, m.ScoreMetric, m.ScoreFetchedAt, m.AAName = &score, "Artificial Analysis Intelligence Index v5.1", "2026-12-23", "Example Row"
	}
	for _, ok := range []struct {
		name string
		c    Catalog
	}{
		{"schema 1", edit(func(c *Catalog, _ *ModelEntry) { c.SchemaVersion = 1 })},
		{"schema 2", edit(func(c *Catalog, _ *ModelEntry) { c.SchemaVersion = 2 })},
		{"a scored pin", edit(scored)},
		{"an upper-case UUID", edit(func(_ *Catalog, m *ModelEntry) { m.AAID = strings.ToUpper(m.AAID) })},
	} {
		if err := ValidateCatalog(ok.c); err != nil {
			t.Errorf("%s: rejected: %v", ok.name, err)
		}
	}
	for _, bad := range []struct {
		name string
		c    Catalog
	}{
		{"schema 0", edit(func(c *Catalog, _ *ModelEntry) { c.SchemaVersion = 0 })},
		{"schema 3", edit(func(c *Catalog, _ *ModelEntry) { c.SchemaVersion = 3 })},
		{"a slug for aa_id", edit(func(_ *Catalog, m *ModelEntry) { m.AAID = "qwen3-5-4b" })},
		{"a pin spanning two boards", edit(func(_ *Catalog, m *ModelEntry) { m.Modalities = []string{"chat", "speech"} })},
		{"a score without a metric", edit(func(c *Catalog, m *ModelEntry) { scored(c, m); m.ScoreMetric = "" })},
		{"a score without a read date", edit(func(c *Catalog, m *ModelEntry) { scored(c, m); m.ScoreFetchedAt = "" })},
		{"a score read on no date", edit(func(c *Catalog, m *ModelEntry) { scored(c, m); m.ScoreFetchedAt = "last week" })},
		{"a score without a pin", edit(func(c *Catalog, m *ModelEntry) { scored(c, m); m.AAID = "" })},
		{"a metric without a score", edit(func(_ *Catalog, m *ModelEntry) { m.ScoreMetric = "Artificial Analysis Image Arena Elo" })},
	} {
		if err := ValidateCatalog(bad.c); err == nil {
			t.Errorf("%s: accepted", bad.name)
		}
	}
}

func TestRefreshRejectsMissingKeyAndInsecureURL(t *testing.T) {
	base := unscoredCatalog(t)
	if _, err := RefreshFromArtificialAnalysis(t.Context(), base, RefreshOptions{}); err == nil {
		t.Fatal("accepted missing API key")
	}
	if _, err := RefreshFromArtificialAnalysis(t.Context(), base, RefreshOptions{
		BaseURL: "http://example.com/api/v2",
		APIKey:  "k",
	}); err == nil {
		t.Fatal("accepted non-https remote base URL")
	}
}

// TestRefreshTrimsTheKey fails when a key with surrounding white space, as a secret read from a
// file can hold, reaches the x-api-key header as it came, where Go refuses the newline.
func TestRefreshTrimsTheKey(t *testing.T) {
	base := unscoredCatalog(t)
	f := newAAFixture(t, nil)
	if _, err := RefreshFromArtificialAnalysis(t.Context(), base, RefreshOptions{
		BaseURL: f.srv.URL, APIKey: " test-key\n", Now: func() time.Time { return refreshDay }, Timeout: 2 * time.Second,
	}); err != nil {
		t.Errorf("a key with a trailing newline: %v", err)
	}
}

func ptr(f float64) *float64 { return &f }

// entryByID returns the catalog entry with id, failing the test when there is none.
func entryByID(t *testing.T, c Catalog, id string) ModelEntry {
	t.Helper()
	for _, m := range c.Models {
		if m.ID == id {
			return m
		}
	}
	t.Fatalf("catalog has no entry %q", id)
	return ModelEntry{}
}

// aaFixture serves testdata/aa as the five free boards, the language board by ?page=N, and
// records every request. A request without x-api-key: test-key gets 401. override, when set,
// answers a request first and returns true to stop the fixture's own answer.
type aaFixture struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []string
}

func newAAFixture(t *testing.T, override func(w http.ResponseWriter, r *http.Request) bool) *aaFixture {
	t.Helper()
	f := &aaFixture{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.URL.RequestURI())
		f.mu.Unlock()
		if r.Header.Get("x-api-key") != "test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if override != nil && override(w, r) {
			return
		}
		name := ""
		switch r.URL.Path {
		case "/language/models/free":
			name = "language-" + r.URL.Query().Get("page") + ".json"
		case "/media/text-to-image/models/free":
			name = "text-to-image.json"
		case "/media/text-to-speech/models/free":
			name = "text-to-speech.json"
		case "/media/text-to-video/models/free":
			name = "text-to-video.json"
		case "/media/speech-to-text/models/free":
			name = "speech-to-text.json"
		}
		b, err := os.ReadFile(filepath.Join("testdata", "aa", filepath.Base(name)))
		if name == "" || err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b) //nolint:gosec // G705: the test server answers with a fixture file, to a test client
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *aaFixture) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.requests...)
}

var refreshDay = time.Date(2026, 12, 23, 11, 23, 0, 0, time.UTC)

func refreshFixture(t *testing.T, base Catalog, f *aaFixture) (RefreshResult, error) {
	t.Helper()
	return RefreshFromArtificialAnalysis(t.Context(), base, RefreshOptions{
		BaseURL: f.srv.URL,
		APIKey:  "test-key",
		Now:     func() time.Time { return refreshDay },
		Timeout: 2 * time.Second,
	})
}

// fixtureBoards is the fixture's five boards as a refresh reads them.
func fixtureBoards(t *testing.T) []AABoard {
	t.Helper()
	base := unscoredCatalog(t)
	res, err := refreshFixture(t, base, newAAFixture(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	return res.Boards
}

// TestRefreshReadsEveryFreeBoardAndPage fails when the refresh skips a language page, reads past
// the last one, misses a free board (speech-to-text feeds transcriptions), asks for a /data/...
// path, drops the free shapes' rows (they carry no open-weights field), or misreads a score.
func TestRefreshReadsEveryFreeBoardAndPage(t *testing.T) {
	base := unscoredCatalog(t)
	f := newAAFixture(t, nil)
	res, err := refreshFixture(t, base, f)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/language/models/free?page=1", "/language/models/free?page=2", "/language/models/free?page=3",
		"/media/text-to-image/models/free", "/media/text-to-speech/models/free",
		"/media/text-to-video/models/free", "/media/speech-to-text/models/free",
	}
	if got := f.seen(); !slices.Equal(got, want) {
		t.Errorf("requests:\n got %q\nwant %q", got, want)
	}
	rows := map[string]int{"language": 11, "text-to-image": 4, "text-to-speech": 3, "text-to-video": 2, "speech-to-text": 3}
	if len(res.Endpoints) != len(rows) {
		t.Fatalf("endpoints %+v, want %d", res.Endpoints, len(rows))
	}
	for _, ep := range res.Endpoints {
		if !ep.OK || ep.Rows != rows[ep.Board] {
			t.Errorf("endpoint %+v, want ok with %d rows", ep, rows[ep.Board])
		}
	}
	if ep := res.Endpoints[0]; ep.Pages != 3 || ep.Metric != "Artificial Analysis Intelligence Index v5.1" {
		t.Errorf("language endpoint %+v, want 3 pages and the v5.1 metric", ep)
	}
	for _, c := range []struct {
		id, aaName, metric string
		score              *float64
	}{
		{"aa-muse-glimmer-15-30b", "Lumen Spark 1.5 (Xhigh)", "Artificial Analysis Intelligence Index v5.1", ptr(41.5)},
		{"aa-qwen25-coder-32b", "Corvid Coder 32B", "Artificial Analysis Intelligence Index v5.1", ptr(19)},
		{"aa-qwen35-4b-vlm", "Corvid 4B (Non-reasoning)", "", nil},
		{"aa-flux-schnell-dev", "Sketchfast One", "Artificial Analysis Image Arena Elo", ptr(1105)},
		{"aa-fish-audio-s2", "Gillspeak Two", "Artificial Analysis Speech Arena Elo", ptr(1120)},
		{"aa-whisper-large-v3-turbo", "Murmur Large Turbo, Hushworks", "Artificial Analysis AA-WER Index", ptr(0.061)},
		{"aa-wan22-14b-video", "", "", nil},
	} {
		e := entryByID(t, res.Catalog, c.id)
		if e.AAName != c.aaName || e.ScoreMetric != c.metric || (e.Score == nil) != (c.score == nil) ||
			(e.Score != nil && *e.Score != *c.score) {
			t.Errorf("%s: aa_name %q, metric %q, score %v; want %q, %q, %v", c.id, e.AAName, e.ScoreMetric, e.Score, c.aaName, c.metric, c.score)
		}
		if want := map[bool]string{true: "2026-12-23", false: ""}[c.score != nil]; e.ScoreFetchedAt != want {
			t.Errorf("%s: score_fetched_at %q, want %q", c.id, e.ScoreFetchedAt, want)
		}
	}
	if !res.Changed || res.Catalog.FetchedAt != "2026-12-23" || res.Catalog.SchemaVersion != 2 {
		t.Errorf("changed %v, fetched_at %q, schema %d; want true, 2026-12-23, 2", res.Changed, res.Catalog.FetchedAt, res.Catalog.SchemaVersion)
	}
	if res.UpdatedCount != 11 || res.ClearedCount != 0 {
		t.Errorf("updated %d, cleared %d; want 11, 0", res.UpdatedCount, res.ClearedCount)
	}
	if err := ValidateCatalog(res.Catalog); err != nil {
		t.Error(err)
	}
}

// sameTiers fails the test when a merge wrote a quality_tier: the file keeps the maintainer's.
func sameTiers(t *testing.T, label string, base, got Catalog) {
	t.Helper()
	for i, m := range got.Models {
		if m.QualityTier != base.Models[i].QualityTier {
			t.Errorf("%s: the merge wrote quality_tier %d for %s, whose maintainer set %d", label, m.QualityTier, m.ID, base.Models[i].QualityTier)
		}
	}
}

// TestRankedTiersStayOnTheCuratedScale fails when a merge writes a tier into the catalog, a
// scored entry ranks on a tier outside the multiset its board's scored entries hold, the best
// score misses the highest tier, a lower AA-WER loses to a higher one, a tie falls to something
// other than the entry id, scores on two metrics rank against each other, or an unscored entry
// ranks on anything but its own tier.
func TestRankedTiersStayOnTheCuratedScale(t *testing.T) {
	base := unscoredCatalog(t)
	res, err := MergeArtificialAnalysis(base, fixtureBoards(t), "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	sameTiers(t, "fixture boards", base, res.Catalog)
	tiers := RankedTiers(res.Catalog)
	for id, tier := range map[string]int{
		// language: 41.5, 36, 33, 27.5, 22 and 19 take back 90, 89, 87, 84, 74 and 66.
		"aa-muse-glimmer-15-30b": 90, "aa-qwen4-35b-a3b": 89, "aa-gemma4-26b-vlm": 87,
		"aa-qwen35-9b-vlm": 84, "aa-gemma4-e4b-it": 74, "aa-qwen25-coder-32b": 66,
		"aa-qwen35-4b-vlm": 62, "aa-qwen25-coder-7b": 72, // unscored: curated tiers kept
		"aa-flux-schnell-dev": 80, "aa-z-image-turbo": 78, // 1105 beats 1010
		"aa-fish-audio-s2": 90, "aa-kokoro-82m": 82,
		"aa-whisper-large-v3-turbo": 88,
		"aa-wan21-t2v-13b":          78, "aa-wan22-14b-video": 92, // unpinned
	} {
		if got := tiers[id]; got != tier {
			t.Errorf("%s: ranks at tier %d, want %d", id, got, tier)
		}
	}
	if len(tiers) != len(res.Catalog.Models) {
		t.Errorf("RankedTiers gives %d tiers for %d entries", len(tiers), len(res.Catalog.Models))
	}

	// Scores on two Intelligence Index versions rank apart: coder-32b's 99 on v5.0 keeps its own
	// tier, and the v5.1 entries share the rest.
	mixed := res.Catalog
	mixed.Models = slices.Clone(res.Catalog.Models)
	for i := range mixed.Models {
		if mixed.Models[i].ID == "aa-qwen25-coder-32b" {
			mixed.Models[i].Score, mixed.Models[i].ScoreMetric = ptr(99), "Artificial Analysis Intelligence Index v5.0"
		}
	}
	tiers = RankedTiers(mixed)
	if c, m, g := tiers["aa-qwen25-coder-32b"], tiers["aa-muse-glimmer-15-30b"], tiers["aa-gemma4-26b-vlm"]; c != 87 || m != 90 || g != 84 {
		t.Errorf("two metrics: coder-32b %d, muse %d, gemma4-26b %d; want 87, 90, 84", c, m, g)
	}

	// A second transcriptions entry pinned to the board's lower AA-WER row takes the higher tier.
	cat := base
	cat.Models = append([]ModelEntry{}, base.Models...)
	earshot := entryByID(t, base, "aa-whisper-large-v3-turbo")
	earshot.ID, earshot.AAID, earshot.QualityTier = "aa-earshot-large", "6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4d41", 70
	cat.Models = append(cat.Models, earshot)
	res, err = MergeArtificialAnalysis(cat, fixtureBoards(t), "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	sameTiers(t, "two transcriptions entries", cat, res.Catalog)
	tiers = RankedTiers(res.Catalog)
	if a, w := tiers["aa-earshot-large"], tiers["aa-whisper-large-v3-turbo"]; a != 88 || w != 70 {
		t.Errorf("AA-WER 0.041 ranks at tier %d and 0.061 at %d; want 88 and 70", a, w)
	}

	// Two entries on equal scores leave the higher tier to the lower id.
	cat = base
	cat.Models = append([]ModelEntry{}, base.Models...)
	for i := range cat.Models {
		switch cat.Models[i].ID {
		case "aa-kokoro-82m":
			cat.Models[i].QualityTier = 90
		case "aa-fish-audio-s2":
			cat.Models[i].QualityTier = 82
		}
	}
	tie := []AABoard{{Board: "text-to-speech", Metric: "Artificial Analysis Speech Arena Elo", Rows: []AAModel{
		{ID: pinnedAAIDs["aa-kokoro-82m"], Name: "Pebble 80M v1", Score: ptr(1100)},
		{ID: pinnedAAIDs["aa-fish-audio-s2"], Name: "Gillspeak Two", Score: ptr(1100)},
	}}}
	res, err = MergeArtificialAnalysis(cat, tie, "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	tiers = RankedTiers(res.Catalog)
	if f, k := tiers["aa-fish-audio-s2"], tiers["aa-kokoro-82m"]; f != 90 || k != 82 {
		t.Errorf("tie: aa-fish-audio-s2 ranks at %d and aa-kokoro-82m at %d; want 90 and 82", f, k)
	}
}

// TestATierComesBackWhenItsScoreClears fails when a score that appears one week and clears the
// next leaves its entry ranked on the tier the score won, under a reason that calls the tier
// curated, or leaves another entry on the lower tier it was handed.
func TestATierComesBackWhenItsScoreClears(t *testing.T) {
	base := unscoredCatalog(t)
	speech := func(pebble *float64) []AABoard {
		return []AABoard{{Board: "text-to-speech", Metric: "Artificial Analysis Speech Arena Elo", Rows: []AAModel{
			{ID: pinnedAAIDs["aa-kokoro-82m"], Name: "Pebble 80M v1", Score: pebble},
			{ID: pinnedAAIDs["aa-fish-audio-s2"], Name: "Gillspeak Two", Score: ptr(1100)},
		}}}
	}
	week1, err := MergeArtificialAnalysis(base, speech(ptr(1200)), "2026-12-28")
	if err != nil {
		t.Fatal(err)
	}
	week2, err := MergeArtificialAnalysis(week1.Catalog, speech(nil), "2027-01-04")
	if err != nil {
		t.Fatal(err)
	}
	sameTiers(t, "week 1", base, week1.Catalog)
	sameTiers(t, "week 2", base, week2.Catalog)

	h := proto.Hardware{OS: "macOS 15.7", Arch: "arm64", Chip: "Apple M4 Pro", GPU: "Apple M4 Pro",
		MemoryGB: 48, GPUVendor: "apple", MemoryArchitecture: "unified"}
	picks := func(cat Catalog) map[string]ModelPick {
		rep, err := Recommend(h, Options{Catalog: &cat, Modality: "speech"})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]ModelPick{"top": *rep.Modalities[0].Top}
		for _, p := range append([]ModelPick{*rep.Modalities[0].Top}, rep.Modalities[0].Alternates...) {
			out[p.ID] = p
		}
		return out
	}
	for _, c := range []struct {
		week           string
		cat            Catalog
		top            string
		pebble, gills  int
		pebbleReason   string
		pebbleOutcomes [2]int // the report's tier, then its was
	}{
		{"week 1", week1.Catalog, "aa-kokoro-82m", 90, 82, "tier from Artificial Analysis Speech Arena Elo: 1200 for Pebble 80M v1, read 2026-12-28", [2]int{90, 82}},
		{"week 2", week2.Catalog, "aa-fish-audio-s2", 82, 90, "curated tier, declared by the catalog maintainer", [2]int{82, 90}},
	} {
		tiers := RankedTiers(c.cat)
		if tiers["aa-kokoro-82m"] != c.pebble || tiers["aa-fish-audio-s2"] != c.gills {
			t.Errorf("%s: aa-kokoro-82m ranks at %d and aa-fish-audio-s2 at %d; want %d and %d",
				c.week, tiers["aa-kokoro-82m"], tiers["aa-fish-audio-s2"], c.pebble, c.gills)
		}
		p := picks(c.cat)
		if p["top"].ID != c.top {
			t.Errorf("%s: top speech pick %s, want %s", c.week, p["top"].ID, c.top)
		}
		if r := p["aa-kokoro-82m"].Reason; !strings.Contains(r, c.pebbleReason) {
			t.Errorf("%s: aa-kokoro-82m reads %q, want %q", c.week, r, c.pebbleReason)
		}
	}
	for _, e := range week2.Entries {
		if e.ID == "aa-kokoro-82m" && (e.Status != StatusCleared || e.Tier != 82 || e.OldTier != 90 || e.CuratedTier != 82) {
			t.Errorf("week 2 outcome %+v, want cleared, tier 82, was 90, curated 82", e)
		}
	}
	if md := FormatRefreshMarkdown(week2); !strings.Contains(md, "tier 82, was 90") {
		t.Errorf("week 2 report lacks the tier coming back:\n%s", md)
	}
}

// TestMergeClearsWhatTheBoardNoLongerScores fails when a pinned row that left its board, or that
// the board now scores null, keeps its old score, or when an entry whose board was not read
// changes.
func TestMergeClearsWhatTheBoardNoLongerScores(t *testing.T) {
	base := unscoredCatalog(t)
	boards := fixtureBoards(t)
	first, err := MergeArtificialAnalysis(base, boards, "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	var language AABoard
	for _, b := range boards {
		if b.Board == "language" {
			language = b
		}
	}
	language.Rows = slices.Clone(language.Rows)
	language.Rows = slices.DeleteFunc(language.Rows, func(r AAModel) bool { return r.ID == pinnedAAIDs["aa-muse-glimmer-15-30b"] })
	for i := range language.Rows {
		if language.Rows[i].ID == pinnedAAIDs["aa-qwen4-35b-a3b"] {
			language.Rows[i].Score = nil
		}
	}
	second, err := MergeArtificialAnalysis(first.Catalog, []AABoard{language}, "2026-12-30")
	if err != nil {
		t.Fatal(err)
	}
	if second.ClearedCount != 2 || !second.Changed {
		t.Errorf("cleared %d, changed %v; want 2, true", second.ClearedCount, second.Changed)
	}
	for id, aaName := range map[string]string{"aa-muse-glimmer-15-30b": "", "aa-qwen4-35b-a3b": "Corvid 35B A3B (Non-reasoning)"} {
		e := entryByID(t, second.Catalog, id)
		if e.Score != nil || e.ScoreMetric != "" || e.ScoreFetchedAt != "" || e.AAName != aaName {
			t.Errorf("%s: score %v, metric %q, read %q, aa_name %q; want cleared with aa_name %q", id, e.Score, e.ScoreMetric, e.ScoreFetchedAt, e.AAName, aaName)
		}
	}
	for _, id := range []string{"aa-flux-schnell-dev", "aa-whisper-large-v3-turbo"} {
		if a, b := entryByID(t, first.Catalog, id), entryByID(t, second.Catalog, id); !reflect.DeepEqual(a, b) {
			t.Errorf("%s changed though its board was not read:\n%+v\n%+v", id, a, b)
		}
	}
	statuses := map[string]string{}
	for _, o := range second.Entries {
		statuses[o.ID] = o.Status
	}
	if statuses["aa-muse-glimmer-15-30b"] != "cleared" || statuses["aa-qwen4-35b-a3b"] != "cleared" || statuses["aa-gemma4-26b-vlm"] != "unchanged" {
		t.Errorf("statuses %v", statuses)
	}
	if err := ValidateCatalog(second.Catalog); err != nil {
		t.Error(err)
	}
}

// TestMergeLeavesAnUnchangedCatalogAlone fails when a refresh that read the same scores moves
// fetched_at or any other byte, or when a new Intelligence Index version goes unrecorded.
func TestMergeLeavesAnUnchangedCatalogAlone(t *testing.T) {
	base := unscoredCatalog(t)
	boards := fixtureBoards(t)
	first, err := MergeArtificialAnalysis(base, boards, "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	again, err := MergeArtificialAnalysis(first.Catalog, boards, "2026-12-30")
	if err != nil {
		t.Fatal(err)
	}
	if again.Changed || again.UpdatedCount != 0 || again.ClearedCount != 0 || !reflect.DeepEqual(again.Catalog, first.Catalog) {
		t.Errorf("second merge: changed %v, updated %d, cleared %d, fetched_at %q", again.Changed, again.UpdatedCount, again.ClearedCount, again.Catalog.FetchedAt)
	}
	bumped := slices.Clone(boards)
	bumped[0].Metric = "Artificial Analysis Intelligence Index v5.2"
	next, err := MergeArtificialAnalysis(first.Catalog, bumped, "2026-12-30")
	if err != nil {
		t.Fatal(err)
	}
	if !next.Changed || next.UpdatedCount != 6 || next.Catalog.FetchedAt != "2026-12-30" ||
		entryByID(t, next.Catalog, "aa-muse-glimmer-15-30b").ScoreMetric != "Artificial Analysis Intelligence Index v5.2" {
		t.Errorf("new index version: changed %v, updated %d, fetched_at %q", next.Changed, next.UpdatedCount, next.Catalog.FetchedAt)
	}
}

// TestMergeMatchesPinnedIDsOnly fails when a row whose name or slug equals or contains an alias
// changes an entry, or when an unpinned entry's exact alias match is applied instead of listed
// as a suggested pin.
func TestMergeMatchesPinnedIDsOnly(t *testing.T) {
	base := unscoredCatalog(t)
	cat := base
	cat.Models = append([]ModelEntry{}, base.Models...)
	for i := range cat.Models {
		if cat.Models[i].ID == "aa-kokoro-82m" {
			cat.Models[i].AAID = ""
			cat.Models[i].AAMatchNames = []string{"pebble 80m", "pebble-80m-v1"}
		}
	}
	board := AABoard{Board: "text-to-speech", Metric: "Artificial Analysis Speech Arena Elo", Rows: []AAModel{
		{ID: "6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4d51", Name: "Pebble 80M", Score: ptr(1200)},
		{ID: "6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4d52", Name: "Pebble 80M Studio", Slug: "pebble-80m-studio", Score: ptr(1250)},
		{ID: "6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4d53", Name: "Pebble v1", Slug: "pebble-80m-v1", Score: ptr(1150)},
	}}
	res, err := MergeArtificialAnalysis(cat, []AABoard{board}, "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	if e := entryByID(t, res.Catalog, "aa-kokoro-82m"); e.Score != nil || e.AAName != "" || e.QualityTier != 82 {
		t.Errorf("unpinned entry changed: %+v", e)
	}
	var got []string
	for _, s := range res.SuggestedPins {
		got = append(got, s.EntryID+" "+s.ID)
	}
	if want := []string{"aa-kokoro-82m 6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4d51", "aa-kokoro-82m 6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4d53"}; !slices.Equal(got, want) {
		t.Errorf("suggested pins %q, want %q", got, want)
	}
}

// TestUnmappedLeadersListBestUnpinnedRows fails when a board's leaders include a pinned or
// unscored row, run past eight, sort the wrong way, or lack the open-weights note.
func TestUnmappedLeadersListBestUnpinnedRows(t *testing.T) {
	base := unscoredCatalog(t)
	boards := fixtureBoards(t)
	var video []AAModel
	for i := range 12 {
		video = append(video, AAModel{ID: fmt.Sprintf("6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4e%02d", i), Name: fmt.Sprintf("Reel %02d", i), Score: ptr(float64(1000 + i))})
	}
	for i := range boards {
		switch boards[i].Board {
		case "text-to-video":
			boards[i].Rows = video
		case "speech-to-text":
			// A lower AA-WER is better, so Earshot Ultra at 0.030 leads Earshot Large at 0.041.
			boards[i].Rows = append(slices.Clone(boards[i].Rows),
				AAModel{ID: "6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4d43", Name: "Earshot Ultra", Score: ptr(0.030)})
		}
	}
	res, err := MergeArtificialAnalysis(base, boards, "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, l := range res.UnmappedLeaders {
		got[l.Board] = append(got[l.Board], l.Name)
		if l.Note != "open-weights status unknown on the free tier" {
			t.Errorf("%s: note %q", l.Name, l.Note)
		}
	}
	want := map[string][]string{
		"language":       {"Heron 120B (High)", "Wren 70B (High)"},
		"text-to-image":  {"Pixelmoth 3 (Quality)", "Sketchfast One Pro"},
		"text-to-speech": {"Larkvoice Studio"},
		"text-to-video":  {"Reel 11", "Reel 10", "Reel 09", "Reel 08", "Reel 07", "Reel 06", "Reel 05", "Reel 04"},
		"speech-to-text": {"Earshot Ultra", "Earshot Large"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("unmapped leaders\n got %q\nwant %q", got, want)
	}
}

// TestRefreshFailsClosed fails when any endpoint failure leaves the run with a catalog to write,
// or when the failure is missing from the endpoint statuses. A 429 names the rate-limit headers.
func TestRefreshFailsClosed(t *testing.T) {
	base := unscoredCatalog(t)
	body := func(path, page, text string) func(w http.ResponseWriter, r *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != path || (page != "" && r.URL.Query().Get("page") != page) {
				return false
			}
			_, _ = io.WriteString(w, text)
			return true
		}
	}
	cases := []struct {
		name, board string
		override    func(w http.ResponseWriter, r *http.Request) bool
		want        []string
	}{
		{"HTTP 500", "text-to-video", func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/media/text-to-video/models/free" {
				return false
			}
			http.Error(w, "boom", http.StatusInternalServerError)
			return true
		}, []string{"HTTP 500"}},
		{"HTTP 429 on page 2", "language", func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Query().Get("page") != "2" {
				return false
			}
			w.Header().Set("Retry-After", "3600")
			w.Header().Set("X-Ratelimit-Limit", "100")
			w.Header().Set("X-Ratelimit-Remaining", "0")
			w.Header().Set("X-Ratelimit-Reset", "1766534400")
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return true
		}, []string{"HTTP 429", "Retry-After: 3600", "X-Ratelimit-Limit: 100", "X-Ratelimit-Remaining: 0", "X-Ratelimit-Reset: 1766534400"}},
		{"bad JSON", "speech-to-text", body("/media/speech-to-text/models/free", "", `{"data": [`), []string{"decoding"}},
		{"a row field of the wrong type", "text-to-image", body("/media/text-to-image/models/free", "", `{"data": [{"id": "x", "elo": "high"}]}`), []string{"decoding"}},
		{"no data array", "text-to-image", body("/media/text-to-image/models/free", "", `{"tier": "free"}`), []string{"no data array"}},
		{"a null data array", "text-to-speech", body("/media/text-to-speech/models/free", "", `{"tier": "free", "data": null}`), []string{"no data array"}},
		{"an empty board", "text-to-speech", body("/media/text-to-speech/models/free", "", `{"tier": "free", "data": []}`), []string{"no rows"}},
		{"a language page without pagination", "language", body("/language/models/free", "1", `{"tier": "free", "data": [{"id": "x"}]}`), []string{"pagination"}},
		{"a page that answers for another page", "language", body("/language/models/free", "2",
			`{"tier": "free", "pagination": {"page": 1, "total_pages": 3, "has_more": true}, "data": [{"id": "x"}]}`), []string{"page 1"}},
		{"a timeout", "text-to-video", func(_ http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/media/text-to-video/models/free" {
				return false
			}
			<-r.Context().Done()
			return true
		}, []string{"text-to-video"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newAAFixture(t, c.override)
			res, err := RefreshFromArtificialAnalysis(t.Context(), base, RefreshOptions{
				BaseURL: f.srv.URL, APIKey: "test-key", Now: func() time.Time { return refreshDay }, Timeout: 300 * time.Millisecond,
			})
			if err == nil {
				t.Fatal("refresh succeeded")
			}
			if res.Changed || !reflect.DeepEqual(res.Catalog, base) {
				t.Errorf("a failed refresh returned a changed catalog (changed %v, fetched_at %q)", res.Changed, res.Catalog.FetchedAt)
			}
			var note string
			for _, ep := range res.Endpoints {
				if ep.Board == c.board && !ep.OK {
					note = ep.Note
				}
			}
			if note == "" {
				t.Fatalf("endpoints %+v name no %s failure", res.Endpoints, c.board)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) || !strings.Contains(note, w) {
					t.Errorf("error %q / note %q lacks %q", err, note, w)
				}
			}
		})
	}
}

// TestLanguagePagingStops fails when the refresh reads past total_pages, or keeps reading a
// board that never ends instead of failing at the 20-page cap.
func TestLanguagePagingStops(t *testing.T) {
	base := unscoredCatalog(t)
	page := func(totalPages int) func(w http.ResponseWriter, r *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/language/models/free" {
				return false
			}
			n, _ := strconv.Atoi(r.URL.Query().Get("page"))
			_, _ = fmt.Fprintf(w, `{"tier":"free","intelligence_index_version":5.1,"pagination":{"page":%d,"page_size":1,"total_pages":%d,"has_more":true},`+
				`"data":[{"id":"6a1d0c2e-5b7f-4c3a-8e9d-%012d","name":"Row %d","evaluations":{"artificial_analysis_intelligence_index":10}}]}`, n, totalPages, n, n)
			return true
		}
	}
	f := newAAFixture(t, page(2))
	res, err := refreshFixture(t, base, f)
	if err != nil {
		t.Fatal(err)
	}
	if res.Endpoints[0].Pages != 2 || res.Endpoints[0].Rows != 2 {
		t.Errorf("total_pages 2 with has_more true: %+v", res.Endpoints[0])
	}
	f = newAAFixture(t, page(50))
	if _, err := refreshFixture(t, base, f); err == nil || !strings.Contains(err.Error(), "20 pages") {
		t.Errorf("a board past the cap: err %v", err)
	}
	n := 0
	for _, r := range f.seen() {
		if strings.HasPrefix(r, "/language/") {
			n++
		}
	}
	if n != 20 {
		t.Errorf("read %d language pages, want 20", n)
	}
}

// TestRedirectsKeepTheKeyOnTheAAHost fails when the client follows a redirect to another host
// (here another port), so the second server would see x-api-key, or follows one to plain http.
func TestRedirectsKeepTheKeyOnTheAAHost(t *testing.T) {
	var mu sync.Mutex
	var leaked []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		leaked = append(leaked, r.Header.Get("x-api-key"))
		mu.Unlock()
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	t.Cleanup(other.Close)
	f := newAAFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusFound) //nolint:gosec // G710: the test redirects to its own second server on purpose
		return true
	})
	base := unscoredCatalog(t)
	if _, err := refreshFixture(t, base, f); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Errorf("refresh followed a redirect to another host: err %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, k := range leaked {
		if k != "" {
			t.Errorf("the other host received x-api-key %q", k)
		}
	}

	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{"https://artificialanalysis.ai/api/v2/a", "https://artificialanalysis.ai/api/v2/b", true},
		{"https://artificialanalysis.ai/api/v2/a", "https://ARTIFICIALANALYSIS.AI:443/api/v2/b", true},
		{"https://artificialanalysis.ai/api/v2/a", "http://artificialanalysis.ai/api/v2/b", false},
		{"https://artificialanalysis.ai/api/v2/a", "https://evil.example/api/v2/b", false},
		{"https://artificialanalysis.ai/api/v2/a", "https://artificialanalysis.ai:8443/api/v2/b", false},
		{"http://127.0.0.1:8080/a", "http://127.0.0.1:8080/b", true},
		{"http://127.0.0.1:8080/a", "http://127.0.0.1:9090/b", false},
	} {
		from, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, c.from, nil)
		to, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, c.to, nil)
		if err := aaCheckRedirect(to, []*http.Request{from}); (err == nil) != c.ok {
			t.Errorf("redirect %s -> %s: err %v, want ok %v", c.from, c.to, err, c.ok)
		}
	}
}

// codeSpans matches Markdown inline code spans, inside which GitHub turns no text into a mention,
// link or HTML.
var codeSpans = regexp.MustCompile("`[^`\n]*`")

// TestFormatRefreshMarkdownOpensWithAttributionAndEscapes fails when the report opens with
// anything but the attribution line and the notice, or when text Artificial Analysis supplies
// leaves a code span, where an @name would mention a user and a link or tag would act.
func TestFormatRefreshMarkdownOpensWithAttributionAndEscapes(t *testing.T) {
	base := unscoredCatalog(t)
	hostile := "@octocat [x](http://evil.example) <img src=x>\n## injected `tick`\r\x1b[31m"
	boards := fixtureBoards(t)
	for i := range boards {
		if boards[i].Board == "text-to-image" {
			boards[i].Rows = append(slices.Clone(boards[i].Rows),
				AAModel{ID: "6a1d0c2e-5b7f-4c3a-8e9d-0f1a2b3c4d99`@octocat", Name: hostile, Slug: hostile, Creator: hostile, Score: ptr(1500)})
			for j := range boards[i].Rows {
				if boards[i].Rows[j].ID == pinnedAAIDs["aa-z-image-turbo"] {
					boards[i].Rows[j].Name = hostile
				}
			}
		}
	}
	res, err := MergeArtificialAnalysis(base, boards, "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	md := FormatRefreshMarkdown(res)
	if want := AttributionLine + "\n\n" + NonEndorsementNotice + "\n"; !strings.HasPrefix(md, want) {
		t.Errorf("report opens %q, want %q", md[:min(len(md), 300)], want)
	}
	if AttributionLine != "Source: Artificial Analysis (https://artificialanalysis.ai)" ||
		NonEndorsementNotice != "Model tiers and picks are derived by Community Tokens from Artificial Analysis data and do not represent the views or endorsement of Artificial Analysis." {
		t.Errorf("attribution text changed: %q / %q", AttributionLine, NonEndorsementNotice)
	}
	if n := strings.Count(md, "octocat"); n < 5 {
		t.Fatalf("report shows the hostile rows %d times, want at least 5:\n%s", n, md)
	}
	outside := codeSpans.ReplaceAllString(md, "")
	for _, bad := range []string{"@octocat", "](http", "<img", "injected", "\x1b", "\r", "tick"} {
		if strings.Contains(outside, bad) {
			t.Errorf("%q appears outside a code span:\n%s", bad, md)
		}
	}
}

// TestFormatRefreshMarkdownNamesEachFailure fails when a failed run's report hides which
// endpoints failed or claims the catalog changed.
func TestFormatRefreshMarkdownNamesEachFailure(t *testing.T) {
	base := unscoredCatalog(t)
	f := newAAFixture(t, func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/media/text-to-") {
			http.Error(w, "down", http.StatusBadGateway)
			return true
		}
		return false
	})
	res, err := refreshFixture(t, base, f)
	if err == nil {
		t.Fatal("refresh succeeded")
	}
	md := FormatRefreshMarkdown(res)
	for _, w := range []string{AttributionLine, "catalog untouched", "`text-to-image`", "`text-to-speech`", "`text-to-video`", "HTTP 502"} {
		if !strings.Contains(md, w) {
			t.Errorf("failure report lacks %q:\n%s", w, md)
		}
	}
}

// TestPicksCiteTheirTierAndReportsCarryAttribution fails when a pick's reason hides where its
// tier came from, a pick's JSON lacks the score it ranked on, or a report, text or JSON, lacks
// the attribution line and the notice.
func TestPicksCiteTheirTierAndReportsCarryAttribution(t *testing.T) {
	base := unscoredCatalog(t)
	res, err := MergeArtificialAnalysis(base, fixtureBoards(t), "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	cat := res.Catalog
	h := proto.Hardware{OS: "macOS 15.7", Arch: "arm64", Chip: "Apple M4 Pro", GPU: "Apple M4 Pro",
		MemoryGB: 48, GPUVendor: "apple", MemoryArchitecture: "unified"}
	rep, err := Recommend(h, Options{Catalog: &cat})
	if err != nil {
		t.Fatal(err)
	}
	scored, curated := 0, 0
	for _, mr := range rep.Modalities {
		picks := append([]ModelPick{*mr.Top}, mr.Alternates...)
		for _, p := range picks {
			e := entryByID(t, cat, p.ID)
			if e.Score == nil {
				curated++
				if !strings.Contains(p.Reason, "curated tier, declared by the catalog maintainer") || p.Score != nil || p.AAName != "" {
					t.Errorf("%s: unscored pick reads %q (score %v, aa_name %q)", p.ID, p.Reason, p.Score, p.AAName)
				}
				continue
			}
			scored++
			want := fmt.Sprintf("tier from %s: %s for %s, read 2026-12-23", e.ScoreMetric, formatScore(*e.Score), e.AAName)
			if !strings.Contains(p.Reason, want) || p.Score == nil || *p.Score != *e.Score || p.ScoreMetric != e.ScoreMetric || p.AAName != e.AAName {
				t.Errorf("%s: reason %q, score %v, metric %q, aa_name %q; want %q", p.ID, p.Reason, p.Score, p.ScoreMetric, p.AAName, want)
			}
		}
	}
	if scored == 0 || curated == 0 {
		t.Errorf("%d scored and %d curated picks; the test wants both", scored, curated)
	}
	if rep.Attribution != (Attribution{Source: AttributionLine, Notice: NonEndorsementNotice}) {
		t.Errorf("report attribution %+v", rep.Attribution)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"attribution":{"source":"` + AttributionLine + `","notice":"` + NonEndorsementNotice + `"}`, `"score":41.5,`, `"score_metric":"Artificial Analysis Intelligence Index v5.1"`, `"aa_name":"Lumen Spark 1.5 (Xhigh)"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("report JSON lacks %s", want)
		}
	}
	txt := FormatText(rep)
	if !strings.Contains(txt, "\nRecommended models (catalog 2026-12-23)\n") || strings.Contains(txt, "snapshot") {
		t.Errorf("text header wrong:\n%s", txt)
	}
	if want := "  " + AttributionLine + "\n  " + NonEndorsementNotice + "\n"; !strings.HasSuffix(txt, want) {
		t.Errorf("text report does not end with the attribution and the notice:\n%s", txt)
	}
}

// TestFormatRefreshMarkdownCountsPagesAndScores fails when the endpoint lines miscount pages or
// an entry without a score before or after carries a "was" for a score it never had.
func TestFormatRefreshMarkdownCountsPagesAndScores(t *testing.T) {
	base := unscoredCatalog(t)
	res, err := refreshFixture(t, base, newAAFixture(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	md := FormatRefreshMarkdown(res)
	for _, want := range []string{"11 rows on 3 pages,", "4 rows on 1 page,", "unscored, the board gives the pinned row no score; tier 62"} {
		if !strings.Contains(md, want) {
			t.Errorf("report lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "1 pages") {
		t.Errorf("report says 1 pages:\n%s", md)
	}
}
