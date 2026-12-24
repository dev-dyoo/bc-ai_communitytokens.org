package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
	"unique"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// How well each box performs, and its rank (ADR 0056). One computation, perfLedger.report, feeds the
// owner's page (GET /api/boxes/{name}/performance) and the operator's admin performance. An owner
// sees their own box and a position; the operator sees every box; no public route serves any of it.
const (
	perfMinCalls = 100                // counted calls a box needs in a window to rank there
	perfMinKeys  = 3                  // keys those calls must come from
	perfMinBoxes = 3                  // boxes a board must rank before an owner sees a position on it
	perfRecent   = 7 * 24 * time.Hour // the shorter window
	perfEvery    = time.Minute        // the owner's page reads what is new in the ledger at most once in this time
)

// perfTally is one box and model's counted calls. The covered failures among tally's faults hold no
// key, so calls and keys leave them out.
type perfTally struct {
	tally store.HealthTally
	calls int                 // counted calls with a known key: served, failed or abandoned
	keys  map[string]struct{} // the keys they came from, perfMinKeys at most
}

func (t *perfTally) add(c store.PerfCall) {
	if c.WordMS != nil {
		t.tally.WordMS = append(t.tally.WordMS, *c.WordMS)
	}
	if !c.Judged {
		return
	}
	switch c.Outcome {
	case store.OutcomeServed:
		t.tally.Served++
	case store.OutcomeFault:
		t.tally.Faults++
	case store.OutcomeAbandoned:
		t.tally.Abandoned++
	}
	if !c.Covered {
		t.calls++
		t.addKey(c.Key)
	}
}

func (t *perfTally) addKey(key string) {
	if t.keys == nil {
		t.keys = map[string]struct{}{}
	}
	if len(t.keys) < perfMinKeys {
		t.keys[key] = struct{}{}
	}
}

func (t *perfTally) merge(o *perfTally) {
	t.tally.Served += o.tally.Served
	t.tally.Faults += o.tally.Faults
	t.tally.Abandoned += o.tally.Abandoned
	t.tally.WordMS = append(t.tally.WordMS, o.tally.WordMS...)
	t.calls += o.calls
	for k := range o.keys {
		t.addKey(k)
	}
}

// judged is how many calls the reliability is a share of.
func (t *perfTally) judged() int { return t.tally.Served + t.tally.Faults + t.tally.Abandoned }

// reliability is the calls served, in tenths of a percent of those served, failed and abandoned;
// -1 for fewer than healthMinCalls. It rounds down, so 100% means every call.
func (t *perfTally) reliability() int { return permille(t.tally.Served, t.judged()) }

// within is how many first answer words came within firstContentWithin, and quick their share as
// reliability gives its own.
func (t *perfTally) within() int {
	n := 0
	for _, ms := range t.tally.WordMS {
		if ms <= firstContentWithin {
			n++
		}
	}
	return n
}
func (t *perfTally) quick() int { return permille(t.within(), len(t.tally.WordMS)) }

func permille(k, n int) int {
	if n < healthMinCalls {
		return -1
	}
	return k * 1000 / n
}

// perfModel is one model on one box: its calls since the box was created, and since when the ledger
// holds each kind of figure for it.
type perfModel struct {
	box     string
	created int64 // the box's, so a name's next holder starts afresh
	model   string
	all     perfTally
	judged  int64 // arrival of its first call with a record of faults and abandoned chats; 0 for none
	timed   int64 // and of its first with a time to the first answer word
	before  int   // calls it answered from before that record
}

// perfLedger is what one process has read of the ledger so far. Each read adds what is new, so the
// first is the long one, and the store's connection is free between its batches.
type perfLedger struct {
	at     store.PerfCursor
	models map[[2]string]*perfModel // by box and model
	recent []perfCall               // the calls of the last perfRecent
}

type perfCall struct {
	of   *perfModel
	call store.PerfCall
}

func (l *perfLedger) read(ctx context.Context, st *store.Store, now time.Time) error {
	since := now.Add(-perfRecent).Unix()
	l.recent = slices.DeleteFunc(l.recent, func(c perfCall) bool { return c.call.TS < since })
	for {
		calls, next, more, err := st.PerformanceBatch(ctx, l.at)
		if err != nil {
			return err
		}
		l.at = next
		for _, c := range calls {
			m := l.modelOf(c)
			m.all.add(c)
			if c.Judged && (m.judged == 0 || c.TS < m.judged) {
				m.judged = c.TS
			}
			if c.WordMS != nil && (m.timed == 0 || c.TS < m.timed) {
				m.timed = c.TS
			}
			if !c.Judged {
				m.before++
			}
			if c.TS >= since {
				c.Box, c.Model = m.box, m.model // one copy of each text, for the rows are kept
				c.Key, c.Outcome = unique.Make(c.Key).Value(), unique.Make(c.Outcome).Value()
				l.recent = append(l.recent, perfCall{m, c})
			}
		}
		if !more {
			return nil
		}
	}
}

// modelOf is c's model on c's box, made afresh when the name has a new holder since.
func (l *perfLedger) modelOf(c store.PerfCall) *perfModel {
	k := [2]string{c.Box, c.Model}
	m := l.models[k]
	if m == nil || m.created != c.BoxCreated {
		m = &perfModel{box: c.Box, created: c.BoxCreated, model: c.Model}
		if l.models == nil {
			l.models = map[[2]string]*perfModel{}
		}
		l.models[k] = m
	}
	return m
}

// perfWindow is a box's or a model's figures over one window, and a box's place there.
type perfWindow struct {
	perfTally
	rank, of int // 0 when the box does not rank
}

func (w *perfWindow) ranks() bool { return w.calls >= perfMinCalls && len(w.keys) >= perfMinKeys }

type perfModelFigures struct {
	*perfModel
	all, recent perfWindow
}

type perfBox struct {
	name        string
	created     int64
	media       bool // it serves images, audio or video and no chat, and ranks with its like
	all, recent perfWindow
	models      []perfModelFigures // by name
}

// report is the figures and ranks of every enabled box outside the tests, by name.
func (l *perfLedger) report(boxes []store.Box) []*perfBox {
	byName := map[string]*perfBox{}
	var out []*perfBox
	for _, b := range boxes {
		if b.Disabled || isTest(b.Name) {
			continue
		}
		var c proto.Card
		_ = json.Unmarshal([]byte(b.CardJSON), &c)
		p := &perfBox{name: b.Name, created: b.CreatedAt.Unix(), media: !slices.Contains(effectiveCapabilities(c.Capabilities), proto.CapChat)}
		byName[b.Name] = p
		out = append(out, p)
	}
	recent := map[*perfModel]*perfTally{}
	for _, c := range l.recent {
		t := recent[c.of]
		if t == nil {
			t = &perfTally{}
			recent[c.of] = t
		}
		t.add(c.call)
	}
	for _, m := range l.models {
		b := byName[m.box]
		if b == nil || b.created != m.created {
			continue
		}
		f := perfModelFigures{perfModel: m}
		f.all.merge(&m.all)
		if t := recent[m]; t != nil {
			f.recent.merge(t)
		}
		b.all.merge(&f.all.perfTally)
		b.recent.merge(&f.recent.perfTally)
		slices.Sort(f.all.tally.WordMS)
		slices.Sort(f.recent.tally.WordMS)
		b.models = append(b.models, f)
	}
	for _, b := range out {
		slices.Sort(b.all.tally.WordMS)
		slices.Sort(b.recent.tally.WordMS)
		slices.SortFunc(b.models, func(x, y perfModelFigures) int { return strings.Compare(x.model, y.model) })
	}
	slices.SortFunc(out, func(x, y *perfBox) int { return strings.Compare(x.name, y.name) })
	for _, media := range []bool{false, true} {
		rankBoard(out, media, func(b *perfBox) *perfWindow { return &b.all })
		rankBoard(out, media, func(b *perfBox) *perfWindow { return &b.recent })
	}
	return out
}

// rankBoard ranks the boxes of one board that reach both lines in the window of gives: by
// reliability, then, among boxes that chat, by the share of quick first words. Both compare as the
// pages show them, to a tenth of a percent. Boxes equal on both share a rank, and the next one skips
// as many. A box with too few timed chats for a share goes after those that have one.
func rankBoard(boxes []*perfBox, media bool, of func(*perfBox) *perfWindow) {
	var ranked []*perfWindow
	for _, b := range boxes {
		if w := of(b); b.media == media && w.ranks() {
			ranked = append(ranked, w)
		}
	}
	type standing struct{ reliability, quick int }
	at := map[*perfWindow]standing{}
	for _, w := range ranked {
		s := standing{reliability: w.reliability()}
		if !media {
			s.quick = w.quick()
		}
		at[w] = s
	}
	better := func(a, b *perfWindow) int {
		return cmp.Or(cmp.Compare(at[b].reliability, at[a].reliability), cmp.Compare(at[b].quick, at[a].quick))
	}
	slices.SortStableFunc(ranked, better)
	for i, w := range ranked {
		w.rank, w.of = i+1, len(ranked)
		if i > 0 && better(ranked[i-1], w) == 0 {
			w.rank = ranked[i-1].rank
		}
	}
}

// perfState is the serving gateway's reading of the ledger. An owner's request reads what is new at
// most once in perfEvery, for every box; the others wait on mu for it, and pool calls never take mu.
type perfState struct {
	mu     sync.Mutex
	at     time.Time // when report was made; zero before the first
	ledger perfLedger
	boxes  map[string]*perfBox // replaced whole by each read, and never changed once stored
	reads  int                 // reads so far, for tests
}

func (g *Gateway) performanceOf(ctx context.Context, box store.Box) (*perfBox, time.Time, error) {
	p := &g.performance
	p.mu.Lock()
	defer p.mu.Unlock()
	now := g.now()
	if age := now.Sub(p.at); p.at.IsZero() || age < 0 || age >= perfEvery {
		if err := p.ledger.read(ctx, g.st, now); err != nil {
			return nil, now, err
		}
		boxes, err := g.st.ListBoxes(ctx)
		if err != nil {
			return nil, now, err
		}
		p.boxes = map[string]*perfBox{}
		for _, b := range p.ledger.report(boxes) {
			p.boxes[b.name] = b
		}
		p.at = now
		p.reads++
	}
	if b := p.boxes[box.Name]; b != nil && b.created == box.CreatedAt.Unix() {
		return b, p.at, nil
	}
	return &perfBox{name: box.Name, created: box.CreatedAt.Unix()}, p.at, nil // newer than the read, or a test box
}

// performanceView is GET /api/boxes/{name}/performance: one box's figures, for its owner. It names
// no other box and carries none of their figures; a rank is a position and a count.
type performanceView struct {
	Box      string       `json:"box"`
	Hardware hardwareView `json:"hardware"`
	ReadAt   time.Time    `json:"read_at"`
	Board    string       `json:"board"` // "chat", or "media" for a box that serves no chat
	// Since when the ledger holds this box's faults and abandoned chats, and its times to the first
	// answer word; null while it holds none.
	RecordedFrom *time.Time `json:"recorded_from"`
	TimedFrom    *time.Time `json:"timed_from"`
	// AnsweredBefore is the calls answered before that record; no reliability counts them.
	AnsweredBefore int             `json:"answered_before"`
	Lines          perfLines       `json:"lines"`
	AllTime        perfWindowView  `json:"all_time"`
	LastSevenDays  perfWindowView  `json:"last_7_days"`
	HealthOrder    *bool           `json:"health_order"` // whether the pool tries unhealthy boxes last; null when unknown
	Models         []perfModelView `json:"models"`
}

type perfLines struct {
	Calls  int `json:"calls"`
	Keys   int `json:"keys"`
	Boxes  int `json:"boxes"`
	Share  int `json:"share"` // calls, or timed chats, a share needs
	WordMS int `json:"word_ms"`
}

// perfFigures leaves a figure null when the ledger holds no record of it. 0 is a count of none.
type perfFigures struct {
	Answered    *int     `json:"answered"`
	Failed      *int     `json:"failed"`
	Abandoned   *int     `json:"abandoned"`
	Reliability *float64 `json:"reliability_pct"`
	Timed       *int     `json:"timed_chats"`
	Quick       *int     `json:"quick_chats"`
	QuickShare  *float64 `json:"quick_pct"`
	P50MS       *int     `json:"p50_ms"`
	P90MS       *int     `json:"p90_ms"`
}

type perfRankView struct {
	Position int `json:"position"`
	Of       int `json:"of"`
}

type perfWindowView struct {
	Rank        *perfRankView `json:"rank"`
	CallsNeeded int           `json:"calls_needed"`
	KeysNeeded  int           `json:"keys_needed"`
	perfFigures
}

type perfModelView struct {
	Model         string      `json:"model"`
	AllTime       perfFigures `json:"all_time"`
	LastSevenDays perfFigures `json:"last_7_days"`
	GoesLast      *bool       `json:"goes_last"` // null when the pool's order is unknown
	Why           string      `json:"why"`       // pastLine's words when it goes last
}

// figures is t as an owner sees it. judged and timed say whether the ledger holds that kind of
// record for the box or model at all.
func (t *perfTally) figures(judged, timed bool) perfFigures {
	pct := func(p int) *float64 {
		if p < 0 {
			return nil
		}
		v := float64(p) / 10
		return &v
	}
	var f perfFigures
	if judged {
		f.Answered, f.Failed, f.Abandoned = &t.tally.Served, &t.tally.Faults, &t.tally.Abandoned
		f.Reliability = pct(t.reliability())
	}
	if timed {
		n, quick := len(t.tally.WordMS), t.within()
		f.Timed, f.Quick, f.QuickShare = &n, &quick, pct(t.quick())
		if n >= healthMinCalls {
			p50, p90 := nearestRank(t.tally.WordMS, 50), nearestRank(t.tally.WordMS, 90)
			f.P50MS, f.P90MS = &p50, &p90
		}
	}
	return f
}

func (w *perfWindow) view(judged, timed bool) perfWindowView {
	v := perfWindowView{CallsNeeded: max(0, perfMinCalls-w.calls), KeysNeeded: perfMinKeys - len(w.keys),
		perfFigures: w.figures(judged, timed)}
	if w.rank > 0 && w.of >= perfMinBoxes {
		v.Rank = &perfRankView{Position: w.rank, Of: w.of}
	}
	return v
}

// earliest is the first of the moments that is set, nil when none is.
func earliest(ts ...int64) *time.Time {
	ts = slices.DeleteFunc(ts, func(t int64) bool { return t == 0 })
	if len(ts) == 0 {
		return nil
	}
	t := time.Unix(slices.Min(ts), 0).UTC()
	return &t
}

// boxPerformance serves GET /api/boxes/{name}/performance to the box's own owner key. Every other
// key gets one answer, whether or not the box exists or has figures.
func (g *Gateway) boxPerformance(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	k, ok := g.authKey(sctx, w, r, "performance auth")
	if !ok {
		return
	}
	if k.OwnerBox == "" || k.OwnerBox != r.PathValue("name") {
		writeError(w, http.StatusForbidden, "this takes the owner key of the box in the address")
		return
	}
	b, err := g.st.GetBox(sctx, k.OwnerBox)
	if errors.Is(err, store.ErrNoRows) || (err == nil && b.Disabled) {
		writeError(w, http.StatusForbidden, "box is disabled")
		return
	}
	if err != nil {
		internalError(w, "performance box", err)
		return
	}
	p, at, err := g.performanceOf(sctx, b)
	if err != nil {
		internalError(w, "performance", err)
		return
	}
	last, order := g.goLast(sctx)
	writeJSON(w, http.StatusOK, p.view(b, at, last, order))
}

func (p *perfBox) view(b store.Box, at time.Time, last map[boxModel]string, order poolOrder) performanceView {
	var c proto.Card
	_ = json.Unmarshal([]byte(b.CardJSON), &c)
	v := performanceView{Box: b.Name, Hardware: hardwareOf(c.Hardware), ReadAt: at.UTC(), Board: "chat", Models: []perfModelView{},
		Lines: perfLines{Calls: perfMinCalls, Keys: perfMinKeys, Boxes: perfMinBoxes, Share: healthMinCalls, WordMS: firstContentWithin}}
	if p.media {
		v.Board = "media"
	}
	if order != orderUnknown {
		on := order == orderHealth
		v.HealthOrder = &on
	}
	line := func(model string) perfModelView {
		m := perfModelView{Model: model, Why: last[boxModel{b.Name, model}]}
		if order != orderUnknown {
			goes := m.Why != ""
			m.GoesLast = &goes
		}
		return m
	}
	var judged, timed []int64
	listed := map[string]bool{}
	for _, m := range p.models {
		judged, timed = append(judged, m.judged), append(timed, m.timed)
		v.AnsweredBefore += m.before
		mv := line(m.model)
		mv.AllTime, mv.LastSevenDays = m.all.figures(m.judged != 0, m.timed != 0), m.recent.figures(m.judged != 0, m.timed != 0)
		v.Models = append(v.Models, mv)
		listed[m.model] = true
	}
	for k := range last { // a model that goes last on calls the figures leave out, such as the owner's own
		if k.box == b.Name && !listed[k.model] {
			v.Models = append(v.Models, line(k.model))
		}
	}
	slices.SortFunc(v.Models, func(x, y perfModelView) int { return strings.Compare(x.Model, y.Model) })
	v.RecordedFrom, v.TimedFrom = earliest(judged...), earliest(timed...)
	v.AllTime = p.all.view(v.RecordedFrom != nil, v.TimedFrom != nil)
	v.LastSevenDays = p.recent.view(v.RecordedFrom != nil, v.TimedFrom != nil)
	return v
}

// adminPerformance runs admin performance: every enabled box outside the tests in rank order, over
// all time and over the last 7 days, with the figures its owner sees. It reads the whole ledger, in
// batches, in a process of its own.
func adminPerformance(ctx context.Context, st *store.Store, rest []string, out io.Writer, now time.Time) error {
	if len(rest) != 0 {
		return fmt.Errorf("performance takes no argument\n%s", AdminUsage)
	}
	var l perfLedger
	if err := l.read(ctx, st, now); err != nil {
		return err
	}
	list, err := st.ListBoxes(ctx)
	if err != nil {
		return err
	}
	boxes := l.report(list)

	var b strings.Builder
	fmt.Fprintf(&b, "Boxes by reliability, then by the share of first answer words within %d s. Test boxes, disabled boxes and calls with a box's own key are left out.\n"+
		"A box ranks from %d counted calls made with %d keys; NEEDS says what is missing. FAILED includes the failures the pool covered on another box, whose record has no key.\n"+
		"BEFORE is calls answered before faults were recorded, which no other figure but the times counts. A dash stands for no record, or fewer than %d calls.\n",
		firstContentWithin/1000, perfMinCalls, perfMinKeys, healthMinCalls)
	for _, win := range []struct {
		title string
		of    func(*perfBox) *perfWindow
	}{
		{"All time", func(b *perfBox) *perfWindow { return &b.all }},
		{"Last 7 days", func(b *perfBox) *perfWindow { return &b.recent }},
	} {
		for _, board := range []struct {
			title string
			media bool
		}{{"boxes that serve chat", false}, {"boxes that serve images, audio or video alone", true}} {
			var on []*perfBox
			for _, p := range boxes {
				if p.media == board.media {
					on = append(on, p)
				}
			}
			if len(on) == 0 {
				continue
			}
			slices.SortStableFunc(on, func(x, y *perfBox) int { // the unranked last
				rx, ry := win.of(x).rank, win.of(y).rank
				return cmp.Or(trueFirst(rx > 0, ry > 0), cmp.Compare(rx, ry))
			})
			fmt.Fprintf(&b, "\n%s, %s\n", win.title, board.title)
			tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "RANK\tBOX\tRELIABLE\tANSWERED\tFAILED\tABANDONED\tCHATS\tWITHIN 3 S\tP50 MS\tP90 MS\tBEFORE\tRECORD FROM\tNEEDS")
			for _, p := range on {
				_, _ = fmt.Fprintln(tw, strings.Join(p.row(win.of(p), win.title == "All time"), "\t"))
			}
			_ = tw.Flush() // into b, which takes every write
		}
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("writing the performance list failed: %w", err)
	}
	return nil
}

// row is one box's line in admin performance over w.
func (p *perfBox) row(w *perfWindow, allTime bool) []string {
	var judged, timed []int64
	before := 0
	for _, m := range p.models {
		judged, timed, before = append(judged, m.judged), append(timed, m.timed), before+m.before
	}
	from := earliest(judged...)
	v := w.view(from != nil, earliest(timed...) != nil)
	count := func(n *int) string {
		if n == nil {
			return "-"
		}
		return strconv.Itoa(*n)
	}
	share := func(f *float64) string {
		if f == nil {
			return "-"
		}
		return strconv.FormatFloat(*f, 'f', 1, 64) + "%"
	}
	rank, since, needs, old := "-", "-", []string{}, "-"
	if w.rank > 0 {
		rank = strconv.Itoa(w.rank)
	}
	if from != nil {
		since = from.Format("2006-01-02")
	}
	if v.CallsNeeded > 0 {
		needs = append(needs, fmt.Sprintf("%d calls", v.CallsNeeded))
	}
	if v.KeysNeeded > 0 {
		needs = append(needs, fmt.Sprintf("%d keys", v.KeysNeeded))
	}
	if len(needs) == 0 {
		needs = []string{"-"}
	}
	if allTime {
		old = strconv.Itoa(before)
	}
	return []string{rank, p.name, share(v.Reliability), count(v.Answered), count(v.Failed), count(v.Abandoned), count(v.Timed),
		share(v.QuickShare), count(v.P50MS), count(v.P90MS), old, since, strings.Join(needs, ", ")}
}
