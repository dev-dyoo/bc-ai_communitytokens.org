package recommend

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// DefaultAABaseURL is the Artificial Analysis API v2 root.
const DefaultAABaseURL = "https://artificialanalysis.ai/api/v2"

const (
	maxAAResponseBytes  = 16 << 20 // 16 MiB safety bound per API response
	aaHTTPTimeout       = 30 * time.Second
	maxAAPages          = 20
	maxAARedirects      = 5
	maxUnmappedPerBoard = 8
	maxAATextRunes      = 500
)

// UnknownOpenWeightsNote marks each unmapped leader: the free tier says nothing of a row's licence.
const UnknownOpenWeightsNote = "open-weights status unknown on the free tier"

// AAModel is one row of a free Artificial Analysis board, its text cleaned of control characters.
type AAModel struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Slug    string   `json:"slug,omitempty"`
	Creator string   `json:"creator,omitempty"`
	Score   *float64 `json:"score,omitempty"` // nil when the board publishes no score for the row
}

// AABoard holds every row one board answered with, and the metric its scores are on.
type AABoard struct {
	Board  string    `json:"board"`
	Metric string    `json:"metric"`
	Rows   []AAModel `json:"rows"`
}

// RefreshOptions configures RefreshFromArtificialAnalysis.
type RefreshOptions struct {
	BaseURL string
	APIKey  string
	Now     func() time.Time
	Timeout time.Duration // per request; zero means 30 seconds
}

// EndpointStatus records how one board's read went.
type EndpointStatus struct {
	Board  string `json:"board"`
	Path   string `json:"path"`
	OK     bool   `json:"ok"`
	Pages  int    `json:"pages,omitempty"`
	Rows   int    `json:"rows"`
	Metric string `json:"metric,omitempty"`
	Note   string `json:"note,omitempty"`
}

// The statuses a merge gives each catalog entry.
const (
	StatusUpdated   = "updated"   // a first score, or a new value or metric
	StatusUnchanged = "unchanged" // the same score on the same metric
	StatusCleared   = "cleared"   // a score the board no longer gives: the row left, or lost its score
	StatusUnscored  = "unscored"  // the pinned row is on the board without a score
	StatusMissing   = "missing"   // the pinned row is not on the board
	StatusUnpinned  = "unpinned"  // no aa_id, so the curated tier stands
	StatusNotRead   = "not read"  // the entry's board was not part of the merge
)

// EntryOutcome is what a merge did to one catalog entry. OldTier and Tier are the tiers the
// entry ranks on (RankedTiers) before and after the merge; CuratedTier is its quality_tier,
// which the merge leaves as the maintainer set it.
type EntryOutcome struct {
	ID          string   `json:"id"`
	Board       string   `json:"board,omitempty"`
	AAID        string   `json:"aa_id,omitempty"`
	AAName      string   `json:"aa_name,omitempty"`
	Status      string   `json:"status"`
	Note        string   `json:"note,omitempty"`
	OldScore    *float64 `json:"old_score,omitempty"`
	Score       *float64 `json:"score,omitempty"`
	Metric      string   `json:"metric,omitempty"`
	OldTier     int      `json:"old_tier"`
	Tier        int      `json:"tier"`
	CuratedTier int      `json:"curated_tier"`
}

// SuggestedPin is a row whose normalized name or slug equals an unpinned entry's alias. The
// refresh lists it for a maintainer to check and never applies it.
type SuggestedPin struct {
	EntryID string `json:"entry_id"`
	Board   string `json:"board"`
	Alias   string `json:"alias"`
	AAModel
}

// UnmappedLeader is one of a board's best-scored rows that no catalog entry pins.
type UnmappedLeader struct {
	Board string `json:"board"`
	Note  string `json:"note"`
	AAModel
}

// RefreshResult summarizes a catalog refresh against the free Artificial Analysis boards.
type RefreshResult struct {
	Catalog         Catalog          `json:"catalog"`
	Changed         bool             `json:"changed"`
	DryRun          bool             `json:"dry_run,omitempty"`
	UpdatedCount    int              `json:"updated_count"`
	ClearedCount    int              `json:"cleared_count"`
	Entries         []EntryOutcome   `json:"entries,omitempty"`
	SuggestedPins   []SuggestedPin   `json:"suggested_pins,omitempty"`
	UnmappedLeaders []UnmappedLeader `json:"unmapped_leaders,omitempty"`
	Endpoints       []EndpointStatus `json:"endpoints,omitempty"`
	Boards          []AABoard        `json:"-"`
	Error           string           `json:"error,omitempty"`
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

func aaHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	}
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{Timeout: timeout, Transport: tr, CheckRedirect: aaCheckRedirect}
}

// aaCheckRedirect follows a redirect only to the host and port of the first request, and only
// over https (or http on loopback, as validateAABaseURL allows). Go copies x-api-key onto every
// request it follows, so this keeps the key on Artificial Analysis's host.
func aaCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxAARedirects {
		return fmt.Errorf("refusing a redirect after %d redirects", len(via))
	}
	from, to := via[0].URL, req.URL
	if !strings.EqualFold(from.Hostname(), to.Hostname()) || effectivePort(from) != effectivePort(to) {
		return fmt.Errorf("refusing a redirect to another host (%s)", to.Host)
	}
	if _, err := validateAABaseURL(to.String()); err != nil {
		return fmt.Errorf("refusing a redirect: %w", err)
	}
	return nil
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch u.Scheme {
	case "https":
		return "443"
	case "http":
		return "80"
	}
	return ""
}

// aaRow holds the fields of a free board row the refresh reads. Language rows score in
// evaluations, media arenas in elo, and speech-to-text in aa_wer_index (lower is better).
type aaRow struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Slug         string `json:"slug"`
	ModelCreator *struct {
		Name string `json:"name"`
	} `json:"model_creator"`
	Evaluations *struct {
		IntelligenceIndex *float64 `json:"artificial_analysis_intelligence_index"`
	} `json:"evaluations"`
	Elo *float64 `json:"elo"`
	WER *float64 `json:"aa_wer_index"`
}

type aaPagination struct {
	Page       int  `json:"page"`
	PageSize   int  `json:"page_size"`
	TotalPages int  `json:"total_pages"`
	HasMore    bool `json:"has_more"`
}

// aaEnvelope is the free tier's answer: {"tier":"free","data":[...]}, and on the language
// board an Intelligence Index version and pagination as well.
type aaEnvelope struct {
	Data                     *[]aaRow      `json:"data"`
	IntelligenceIndexVersion *float64      `json:"intelligence_index_version"`
	Pagination               *aaPagination `json:"pagination"`
}

// aaBoardSpec describes one free Artificial Analysis board: where it is read, which catalog
// modalities it scores, and the score each row carries.
type aaBoardSpec struct {
	key           string
	path          string
	modalities    []string
	metric        string
	paged         bool
	lowerIsBetter bool
	score         func(aaRow) *float64
}

func elo(r aaRow) *float64 { return r.Elo }

// aaBoardSpecs lists the five free boards, the only endpoints the refresh reads.
var aaBoardSpecs = []aaBoardSpec{
	{key: "language", path: "/language/models/free", modalities: []string{"multimodal", "chat", "coding"},
		metric: "Artificial Analysis Intelligence Index", paged: true, score: func(r aaRow) *float64 {
			if r.Evaluations == nil {
				return nil
			}
			return r.Evaluations.IntelligenceIndex
		}},
	{key: "text-to-image", path: "/media/text-to-image/models/free", modalities: []string{"images"},
		metric: "Artificial Analysis Image Arena Elo", score: elo},
	{key: "text-to-speech", path: "/media/text-to-speech/models/free", modalities: []string{"speech"},
		metric: "Artificial Analysis Speech Arena Elo", score: elo},
	{key: "text-to-video", path: "/media/text-to-video/models/free", modalities: []string{"videos"},
		metric: "Artificial Analysis Video Arena Elo", score: elo},
	{key: "speech-to-text", path: "/media/speech-to-text/models/free", modalities: []string{"transcriptions"},
		metric: "Artificial Analysis AA-WER Index", lowerIsBetter: true, score: func(r aaRow) *float64 { return r.WER }},
}

func boardSpec(key string) (aaBoardSpec, bool) {
	i := slices.IndexFunc(aaBoardSpecs, func(b aaBoardSpec) bool { return b.key == key })
	if i < 0 {
		return aaBoardSpec{}, false
	}
	return aaBoardSpecs[i], true
}

// entryBoard names the one board that scores an entry with these modalities.
func entryBoard(mods []string) (string, error) {
	var keys []string
	for _, b := range aaBoardSpecs {
		for _, m := range mods {
			if slices.Contains(b.modalities, m) {
				keys = append(keys, b.key)
				break
			}
		}
	}
	switch len(keys) {
	case 1:
		return keys[0], nil
	case 0:
		return "", errors.New("its modalities are on no Artificial Analysis board")
	default:
		return "", fmt.Errorf("its modalities span the %s boards", strings.Join(keys, " and "))
	}
}

// RefreshFromArtificialAnalysis reads the five free Artificial Analysis boards, every language
// page included, and merges the pinned rows' scores into base. It fails closed: when any board
// fails, the result carries base unchanged, an endpoint status naming each failure, and an error.
func RefreshFromArtificialAnalysis(ctx context.Context, base Catalog, opts RefreshOptions) (RefreshResult, error) {
	failed := RefreshResult{Catalog: base}
	fail := func(err error) (RefreshResult, error) {
		failed.Error = err.Error()
		return failed, err
	}
	if err := ValidateCatalog(base); err != nil {
		return fail(err)
	}
	// A secret read from a file can end in a newline, which Go refuses in a header, so the key
	// is sent trimmed.
	key := strings.TrimSpace(opts.APIKey)
	if key == "" {
		return fail(errors.New("ARTIFICIAL_ANALYSIS_API_KEY is required"))
	}
	cleanBase, err := validateAABaseURL(cmp.Or(strings.TrimSpace(opts.BaseURL), DefaultAABaseURL))
	if err != nil {
		return fail(err)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}

	f := aaFetcher{client: aaHTTPClient(cmp.Or(opts.Timeout, aaHTTPTimeout)), base: cleanBase, key: key}
	var boards []AABoard
	var failures []string
	for _, spec := range aaBoardSpecs {
		board, status, err := f.readBoard(ctx, spec)
		failed.Endpoints = append(failed.Endpoints, status)
		if err != nil {
			failures = append(failures, spec.key+": "+err.Error())
			continue
		}
		boards = append(boards, board)
	}
	if len(failures) > 0 {
		return fail(fmt.Errorf("%d of %d Artificial Analysis boards failed, so the catalog stays as it was: %s",
			len(failures), len(aaBoardSpecs), strings.Join(failures, "; ")))
	}
	res, err := MergeArtificialAnalysis(base, boards, now().UTC().Format(time.DateOnly))
	if err != nil {
		failed.Boards = boards
		return fail(err)
	}
	res.Endpoints = failed.Endpoints
	return res, nil
}

type aaFetcher struct {
	client *http.Client
	base   string
	key    string
}

func (f aaFetcher) getJSON(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.base+path, nil)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	req.Header.Set("x-api-key", f.key)
	req.Header.Set("Accept", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("GET %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d%s", path, resp.StatusCode, rateLimitHeaders(resp.Header))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAAResponseBytes+1))
	if err != nil {
		return fmt.Errorf("GET %s: reading the answer: %w", path, err)
	}
	if len(body) > maxAAResponseBytes {
		return fmt.Errorf("GET %s: the answer exceeds %d bytes", path, maxAAResponseBytes)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("GET %s: decoding JSON: %w", path, err)
	}
	return nil
}

// rateLimitHeaders names the rate-limit headers an answer sent, so a 429 says when to retry.
func rateLimitHeaders(h http.Header) string {
	var parts []string
	for _, k := range []string{"Retry-After", "X-Ratelimit-Limit", "X-Ratelimit-Remaining", "X-Ratelimit-Reset"} {
		if v := cleanAAText(h.Get(k)); v != "" {
			parts = append(parts, k+": "+v)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// readBoard reads one board in full: every language page until has_more is false or
// total_pages is reached, at most maxAAPages of them. A board that cannot be read in full is
// an error, so no entry is cleared for a row the refresh never saw.
func (f aaFetcher) readBoard(ctx context.Context, spec aaBoardSpec) (AABoard, EndpointStatus, error) {
	st := EndpointStatus{Board: spec.key, Path: spec.path}
	fail := func(err error) (AABoard, EndpointStatus, error) {
		st.Note = err.Error()
		return AABoard{}, st, err
	}
	board := AABoard{Board: spec.key, Metric: spec.metric}
	seen := map[string]bool{}
	add := func(rows []aaRow) {
		for _, r := range rows {
			m := AAModel{ID: cleanAAText(r.ID), Name: cleanAAText(r.Name), Slug: cleanAAText(r.Slug), Score: spec.score(r)}
			if r.ModelCreator != nil {
				m.Creator = cleanAAText(r.ModelCreator.Name)
			}
			if k := strings.ToLower(m.ID); k != "" && !seen[k] {
				seen[k] = true
				board.Rows = append(board.Rows, m)
			}
		}
	}

	if !spec.paged {
		var env aaEnvelope
		if err := f.getJSON(ctx, spec.path, &env); err != nil {
			return fail(err)
		}
		if env.Data == nil {
			return fail(fmt.Errorf("GET %s: the answer has no data array", spec.path))
		}
		st.Pages = 1
		add(*env.Data)
	} else {
		var version *float64
		done := false
		for page := 1; page <= maxAAPages && !done; page++ {
			p := spec.path + "?page=" + strconv.Itoa(page)
			var env aaEnvelope
			if err := f.getJSON(ctx, p, &env); err != nil {
				return fail(err)
			}
			switch {
			case env.Data == nil:
				return fail(fmt.Errorf("GET %s: the answer has no data array", p))
			case env.Pagination == nil:
				return fail(fmt.Errorf("GET %s: the answer has no pagination", p))
			case env.Pagination.Page != page:
				return fail(fmt.Errorf("GET %s: the answer is for page %d", p, env.Pagination.Page))
			case page > 1 && !sameFloat(version, env.IntelligenceIndexVersion):
				return fail(fmt.Errorf("GET %s: intelligence_index_version differs from page 1", p))
			}
			version = env.IntelligenceIndexVersion
			add(*env.Data)
			st.Pages = page
			done = !env.Pagination.HasMore || page >= env.Pagination.TotalPages
		}
		if !done {
			return fail(fmt.Errorf("the %s board runs past %d pages", spec.key, maxAAPages))
		}
		if version != nil {
			board.Metric += " v" + formatScore(*version)
		}
	}
	if len(board.Rows) == 0 {
		return fail(fmt.Errorf("GET %s: the board answered with no rows", spec.path))
	}
	st.OK, st.Rows, st.Metric = true, len(board.Rows), board.Metric
	return board, st, nil
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// formatScore writes a score as Artificial Analysis gives it: 31, 1101 or 0.0448.
func formatScore(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// cleanAAText drops control, format and line-separator characters from text Artificial
// Analysis supplies, trims it, and bounds its length.
func cleanAAText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxAATextRunes {
		s = string(r[:maxAATextRunes])
	}
	return s
}

func normKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	r := strings.NewReplacer("_", " ", "-", " ", ":", " ")
	return strings.Join(strings.Fields(r.Replace(s)), " ")
}

// MergeArtificialAnalysis applies boards onto base. An entry takes a score only from the row
// its aa_id pins, on the board its modalities belong to. On each board given, a pinned row that
// is missing, or that has no score, clears the entry's score, score_metric and score_fetched_at.
// Entries without a pin, and entries whose board is not given, keep what they have. The merge
// never writes quality_tier, the maintainer's tier: Recommend ranks on RankedTiers, which
// derives each tier from the scores the catalog holds, so a score that clears gives the
// maintainer's tier back. The result's catalog is base itself, fetched_at included, unless some
// entry's score, aa_name or score_metric changed; then fetched_at becomes today.
func MergeArtificialAnalysis(base Catalog, boards []AABoard, today string) (RefreshResult, error) {
	res := RefreshResult{Catalog: base, Boards: boards}
	if err := ValidateCatalog(base); err != nil {
		return res, err
	}
	read := map[string]AABoard{}
	rows := map[string]map[string]AAModel{}
	for _, b := range boards {
		if _, ok := boardSpec(b.Board); !ok {
			return res, fmt.Errorf("unknown Artificial Analysis board %q", b.Board)
		}
		if _, dup := read[b.Board]; dup {
			return res, fmt.Errorf("board %q given twice", b.Board)
		}
		read[b.Board] = b
		byID := map[string]AAModel{}
		for _, r := range b.Rows {
			if k := strings.ToLower(r.ID); k != "" {
				if _, seen := byID[k]; !seen {
					byID[k] = r
				}
			}
		}
		rows[b.Board] = byID
	}

	merged := base
	merged.Models = slices.Clone(base.Models)
	for i := range merged.Models {
		m := &merged.Models[i]
		old := base.Models[i]
		board, _ := entryBoard(m.Modalities)
		out := EntryOutcome{ID: m.ID, Board: board, AAID: m.AAID, OldScore: old.Score, CuratedTier: old.QualityTier}
		boardRows, isRead := rows[board]
		switch {
		case m.AAID == "":
			out.Status = StatusUnpinned
		case !isRead:
			out.Status, out.Note = StatusNotRead, "its board was not part of the merge"
		default:
			row, onBoard := boardRows[strings.ToLower(m.AAID)]
			m.Score, m.ScoreMetric, m.ScoreFetchedAt, m.AAName = nil, "", "", ""
			if onBoard {
				m.AAName = cleanAAText(row.Name)
				if row.Score != nil {
					s := *row.Score
					m.Score, m.ScoreMetric, m.ScoreFetchedAt = &s, read[board].Metric, today
				}
			}
			out.Status, out.Note = scoreStatus(old, *m, onBoard)
		}
		res.Entries = append(res.Entries, out)
	}
	oldTiers, newTiers := RankedTiers(base), RankedTiers(merged)
	for i := range res.Entries {
		e, m := &res.Entries[i], merged.Models[i]
		e.AAName, e.Score, e.Metric = m.AAName, m.Score, m.ScoreMetric
		e.OldTier, e.Tier = oldTiers[m.ID], newTiers[m.ID]
		switch e.Status {
		case StatusUpdated:
			res.UpdatedCount++
		case StatusCleared:
			res.ClearedCount++
		}
		old := base.Models[i]
		if !sameFloat(old.Score, m.Score) || old.AAName != m.AAName || old.ScoreMetric != m.ScoreMetric {
			res.Changed = true
		}
	}
	if res.Changed {
		merged.SchemaVersion = 2
		merged.FetchedAt = today
		if err := ValidateCatalog(merged); err != nil {
			return res, err
		}
		res.Catalog = merged
	}

	pinned := map[string]bool{}
	for _, m := range base.Models {
		if m.AAID != "" {
			pinned[strings.ToLower(m.AAID)] = true
		}
	}
	res.SuggestedPins = suggestPins(base, read, pinned)
	res.UnmappedLeaders = unmappedLeaders(read, pinned)
	return res, nil
}

func scoreStatus(old, cur ModelEntry, onBoard bool) (status, note string) {
	switch {
	case cur.Score != nil && sameFloat(old.Score, cur.Score) && old.ScoreMetric == cur.ScoreMetric:
		return StatusUnchanged, ""
	case cur.Score != nil:
		return StatusUpdated, ""
	case old.Score != nil && onBoard:
		return StatusCleared, "the board gives the pinned row no score"
	case old.Score != nil:
		return StatusCleared, "the pinned row is no longer on the board"
	case onBoard:
		return StatusUnscored, "the board gives the pinned row no score"
	default:
		return StatusMissing, "the pinned row is not on the board"
	}
}

// betterScore orders two scores on a board, best first.
func betterScore(spec aaBoardSpec, a, b float64) int {
	if spec.lowerIsBetter {
		return cmp.Compare(a, b)
	}
	return cmp.Compare(b, a)
}

// RankedTiers gives each entry of c, by id, the tier Recommend ranks it on. It keeps tiers on
// the curated scale; the rule is this design's own, and Artificial Analysis publishes no tiers.
// The entries on one board that hold a score on the same metric are sorted best score first
// (lowest first for AA-WER, ties by entry id), and the quality_tier values those same entries
// hold are handed back in that order, the highest tier to the best score. Every other entry
// ranks on its own quality_tier. The catalog keeps the maintainer's quality_tier, so an entry
// whose score clears ranks on that tier again, and a tier never takes a value from an
// Artificial Analysis scale.
func RankedTiers(c Catalog) map[string]int {
	out := make(map[string]int, len(c.Models))
	type group struct {
		spec aaBoardSpec
		idx  []int
	}
	groups := map[[2]string]*group{}
	for i, m := range c.Models {
		out[m.ID] = m.QualityTier
		if m.Score == nil {
			continue
		}
		board, err := entryBoard(m.Modalities)
		if err != nil {
			continue
		}
		k := [2]string{board, m.ScoreMetric}
		if groups[k] == nil {
			spec, _ := boardSpec(board)
			groups[k] = &group{spec: spec}
		}
		groups[k].idx = append(groups[k].idx, i)
	}
	for _, g := range groups {
		tiers := make([]int, 0, len(g.idx))
		for _, i := range g.idx {
			tiers = append(tiers, c.Models[i].QualityTier)
		}
		slices.SortFunc(tiers, func(a, b int) int { return cmp.Compare(b, a) })
		slices.SortFunc(g.idx, func(a, b int) int {
			if d := betterScore(g.spec, *c.Models[a].Score, *c.Models[b].Score); d != 0 {
				return d
			}
			return cmp.Compare(c.Models[a].ID, c.Models[b].ID)
		})
		for j, i := range g.idx {
			out[c.Models[i].ID] = tiers[j]
		}
	}
	return out
}

// suggestPins lists, for each unpinned entry, the unpinned rows on its board whose normalized
// name or slug equals one of its aa_match_names.
func suggestPins(base Catalog, read map[string]AABoard, pinned map[string]bool) []SuggestedPin {
	var out []SuggestedPin
	for _, m := range base.Models {
		if m.AAID != "" {
			continue
		}
		board, err := entryBoard(m.Modalities)
		if err != nil {
			continue
		}
		b, ok := read[board]
		if !ok {
			continue
		}
		for _, r := range b.Rows {
			if pinned[strings.ToLower(r.ID)] {
				continue
			}
			for _, alias := range m.AAMatchNames {
				k := normKey(alias)
				if k != "" && (normKey(r.Name) == k || (r.Slug != "" && normKey(r.Slug) == k)) {
					out = append(out, SuggestedPin{EntryID: m.ID, Board: board, Alias: alias, AAModel: r})
					break
				}
			}
		}
	}
	return out
}

// unmappedLeaders lists, per board, up to maxUnmappedPerBoard of the best-scored rows that no
// entry pins.
func unmappedLeaders(read map[string]AABoard, pinned map[string]bool) []UnmappedLeader {
	var out []UnmappedLeader
	for _, spec := range aaBoardSpecs {
		b, ok := read[spec.key]
		if !ok {
			continue
		}
		var list []AAModel
		for _, r := range b.Rows {
			if r.Score != nil && !pinned[strings.ToLower(r.ID)] {
				list = append(list, r)
			}
		}
		slices.SortStableFunc(list, func(x, y AAModel) int {
			if c := betterScore(spec, *x.Score, *y.Score); c != 0 {
				return c
			}
			return cmp.Or(cmp.Compare(x.Name, y.Name), cmp.Compare(x.ID, y.ID))
		})
		for _, r := range list[:min(len(list), maxUnmappedPerBoard)] {
			out = append(out, UnmappedLeader{Board: spec.key, Note: UnknownOpenWeightsNote, AAModel: r})
		}
	}
	return out
}

// mdCode renders text as a Markdown inline code span, after dropping backticks and the
// characters cleanAAText drops, so no @name, link or HTML in it can act on GitHub.
func mdCode(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(cleanAAText(s), "`", ""))
	if s == "" {
		return "(blank)"
	}
	return "`" + s + "`"
}

func scoreText(s *float64) string {
	if s == nil {
		return "none"
	}
	return formatScore(*s)
}

// FormatRefreshMarkdown formats r for a pull request body or a job summary. It opens with the
// attribution line and the notice, and every string Artificial Analysis supplies (row names,
// creators, ids, slugs, error text) appears only inside an inline code span.
func FormatRefreshMarkdown(r RefreshResult) string {
	var b strings.Builder
	b.WriteString(AttributionLine + "\n\n" + NonEndorsementNotice + "\n\n")
	b.WriteString("## Artificial Analysis catalog refresh\n\n")
	switch {
	case r.Error != "":
		fmt.Fprintf(&b, "The refresh failed and left the catalog untouched: %s\n", mdCode(r.Error))
	case !r.Changed:
		fmt.Fprintf(&b, "Every pinned score, name and metric matches, so the catalog is unchanged (fetched_at %s).\n", r.Catalog.FetchedAt)
	case r.DryRun:
		b.WriteString("Dry run: the catalog would change, and the file was left as it was.\n")
	default:
		fmt.Fprintf(&b, "The catalog was written with fetched_at %s.\n", r.Catalog.FetchedAt)
	}
	if r.Error == "" {
		fmt.Fprintf(&b, "\n%d scores updated, %d cleared.\n", r.UpdatedCount, r.ClearedCount)
	}

	if len(r.Endpoints) > 0 {
		b.WriteString("\n### Endpoints\n\n")
		for _, ep := range r.Endpoints {
			if ep.OK {
				pages := fmt.Sprintf("%d pages", ep.Pages)
				if ep.Pages == 1 {
					pages = "1 page"
				}
				fmt.Fprintf(&b, "- `%s` (`%s`): %d rows on %s, scored on %s\n", ep.Board, ep.Path, ep.Rows, pages, ep.Metric)
			} else {
				fmt.Fprintf(&b, "- `%s` (`%s`): failed: %s\n", ep.Board, ep.Path, mdCode(ep.Note))
			}
		}
	}

	var pinnedLines, unpinnedLines []string
	for _, e := range r.Entries {
		tier := fmt.Sprintf("tier %d", e.Tier)
		if e.Tier != e.OldTier {
			tier = fmt.Sprintf("tier %d, was %d", e.Tier, e.OldTier)
		}
		if e.Tier != e.CuratedTier {
			tier += fmt.Sprintf(" (curated %d)", e.CuratedTier)
		}
		switch e.Status {
		case StatusUnpinned:
			unpinnedLines = append(unpinnedLines, fmt.Sprintf("- `%s`: no aa_id, curated %s\n", e.ID, tier))
		case StatusUpdated, StatusUnchanged:
			pinnedLines = append(pinnedLines, fmt.Sprintf("- `%s` pins %s (%s): %s, %s on %s (was %s); %s\n",
				e.ID, mdCode(e.AAName), mdCode(e.AAID), e.Status, scoreText(e.Score), e.Metric, scoreText(e.OldScore), tier))
		case StatusCleared:
			pinnedLines = append(pinnedLines, fmt.Sprintf("- `%s` pins %s (%s): %s, %s (was %s); %s\n",
				e.ID, mdCode(e.AAName), mdCode(e.AAID), e.Status, e.Note, scoreText(e.OldScore), tier))
		default:
			pinnedLines = append(pinnedLines, fmt.Sprintf("- `%s` pins %s (%s): %s, %s; %s\n",
				e.ID, mdCode(e.AAName), mdCode(e.AAID), e.Status, e.Note, tier))
		}
	}
	if len(pinnedLines) > 0 {
		b.WriteString("\n### Pinned entries\n\n" + strings.Join(pinnedLines, ""))
	}
	if len(unpinnedLines) > 0 {
		b.WriteString("\n### Unpinned entries\n\n" + strings.Join(unpinnedLines, ""))
	}

	if len(r.SuggestedPins) > 0 {
		b.WriteString("\n### Suggested pins\n\n")
		b.WriteString("Rows whose name or slug equals an unpinned entry's alias. The refresh applies none of them; pin one by hand once it is confirmed as the model the entry serves.\n\n")
		for _, s := range r.SuggestedPins {
			fmt.Fprintf(&b, "- `%s` could pin %s (%s, slug %s), which equals the alias %s\n",
				s.EntryID, mdCode(s.Name), mdCode(s.ID), mdCode(s.Slug), mdCode(s.Alias))
		}
	}

	if len(r.UnmappedLeaders) > 0 {
		b.WriteString("\n### Unmapped leaders\n\n")
		fmt.Fprintf(&b, "The best-scored rows on each board that no entry pins, %s:\n", UnknownOpenWeightsNote)
		board := ""
		for _, l := range r.UnmappedLeaders {
			if l.Board != board {
				board = l.Board
				fmt.Fprintf(&b, "\n#### `%s`\n\n", board)
			}
			fmt.Fprintf(&b, "- %s by %s: %s (%s, slug %s)\n", mdCode(l.Name), mdCode(l.Creator), scoreText(l.Score), mdCode(l.ID), mdCode(l.Slug))
		}
	}
	return b.String()
}
