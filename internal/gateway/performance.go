package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"text/tabwriter"
	"time"
	"unique"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// How well each box performs, and its rank (ADR 0056, ADR 0058). One reading of the ledger,
// perfLedger, feeds the pool's order (box_score.go), the owner's page (GET
// /api/boxes/{name}/performance) and the operator's commands. An owner sees their own box in detail,
// and the operator every box. No public route serves any of it.
const (
	perfMinCalls  = 20                 // counted calls a box and model needs to rank
	perfMinBoxes  = 5                  // boxes a list must rank before an owner sees a position on it
	perfTopPlaces = 5                  // places on a list whose boxes the owners who do that work see by name
	perfMinShare  = 6                  // calls, or timed chats, a share, a median or a 90th percentile needs
	perfRecent    = 7 * 24 * time.Hour // the shorter window of the figures
)

// perfTally is one box and model's calls over a window, by how they ended.
type perfTally struct{ tally store.HealthTally }

// add counts c when the gateway judged how it ended. An older row gives its time to the first
// answer word alone: a 5xx there may be a planned rest.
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
}

func (t *perfTally) merge(o *perfTally) {
	t.tally.Served += o.tally.Served
	t.tally.Faults += o.tally.Faults
	t.tally.Abandoned += o.tally.Abandoned
	t.tally.WordMS = append(t.tally.WordMS, o.tally.WordMS...)
}

// permille is k of n in tenths of a percent, rounded down so that 100% means every one; -1 when n is
// too few for a share.
func permille(k, n int) int {
	if n < perfMinShare {
		return -1
	}
	return k * 1000 / n
}

// perfModel is one model on one box at one kind of work: its calls since the box was created, since
// when the ledger holds each kind of figure for it, and the record its score comes from.
type perfModel struct {
	kind    string
	box     string
	created int64 // the box's, so a name's next holder starts afresh
	model   string
	all     perfTally
	judged  int64 // arrival of its first call with a record of faults and abandoned chats; 0 for none
	timed   int64 // and of its first with a time to the first answer word
	before  int   // calls it answered from before that record

	record scoreRecord
	since  int64 // the box-health-reset the record starts after, in Unix seconds; 0 for none
}

func (m *perfModel) add(c store.PerfCall) {
	m.all.add(c)
	if c.Judged && (m.judged == 0 || c.TS < m.judged) {
		m.judged = c.TS
	}
	if c.WordMS != nil && (m.timed == 0 || c.TS < m.timed) {
		m.timed = c.TS
	}
	if !c.Judged && c.Outcome == store.OutcomeServed {
		m.before++
	}
	m.resetAt(c.HealthSince)
	if c.TS > c.HealthSince {
		m.record.add(c)
	}
}

// resetAt starts the score's record afresh when the box has been reset since it began.
func (m *perfModel) resetAt(since int64) {
	if m.since != since {
		m.record, m.since = scoreRecord{}, since
	}
}

// perfLedger is what one process has read of the ledger so far. Each read adds what is new, so the
// first is the long one, and the store's connection is free between its batches.
type perfLedger struct {
	at     store.PerfCursor
	last   time.Time // when the last read began
	models map[workKey]*perfModel
	badges map[string]*perfBadges  // by box
	recent []perfCall              // the calls of the last perfRecent
	clocks map[boxModel]*waitClock // arm B's evidence in a test of the pool's order
}

type perfCall struct {
	of   *perfModel
	call store.PerfCall
}

func (l *perfLedger) read(ctx context.Context, st *store.Store, now time.Time) error {
	if now.Before(l.last) { // the clock was ahead, and calls that belong in recent were dropped: read anew
		*l = perfLedger{}
	}
	l.last = now
	since := now.Add(-perfRecent).Unix()
	l.recent = slices.DeleteFunc(l.recent, func(c perfCall) bool { return c.call.TS < since })
	for {
		calls, next, more, err := st.PerformanceBatch(ctx, l.at)
		if err != nil {
			return err
		}
		l.at = next
		for _, c := range calls {
			if c.Arm != "" {
				l.hear(c)
			}
			if c.Judged && c.Outcome == store.OutcomeCancel {
				continue // a short leave, which the read gives for arm B's clock alone (ADR 0106)
			}
			m := l.modelOf(c)
			m.add(c)
			l.badgesOf(c).add(c)
			if c.TS >= since {
				c.Box, c.Model = m.box, m.model // one copy of each text, for the rows are kept
				c.Key, c.Outcome, c.Work = unique.Make(c.Key).Value(), unique.Make(c.Outcome).Value(), m.kind
				c.Arm = ""
				l.recent = append(l.recent, perfCall{m, c})
			}
		}
		if !more {
			return nil
		}
	}
}

// modelOf is c's model on c's box at c's kind of work, made afresh when the name has a new holder
// since.
func (l *perfLedger) modelOf(c store.PerfCall) *perfModel {
	k := workKey{boxModel{c.Box, c.Model}, kindOf(c)}
	m := l.models[k]
	if m == nil || m.created != c.BoxCreated {
		m = &perfModel{kind: k.kind, box: c.Box, created: c.BoxCreated, model: c.Model, since: c.HealthSince}
		if l.models == nil {
			l.models = map[workKey]*perfModel{}
		}
		l.models[k] = m
	}
	return m
}

// hear counts c, an "auto" chat under a test, on its box and model's waitClock, begun afresh when the name
// has a new holder or the box was reset since.
func (l *perfLedger) hear(c store.PerfCall) {
	k := boxModel{c.Box, c.Model}
	w := l.clocks[k]
	if w == nil || w.created != c.BoxCreated || w.since != c.HealthSince {
		w = &waitClock{created: c.BoxCreated, since: c.HealthSince}
		if l.clocks == nil {
			l.clocks = map[boxModel]*waitClock{}
		}
		l.clocks[k] = w
	}
	if c.TS > c.HealthSince {
		w.add(c)
	}
}

// badgesOf is the way of c's box to its performance badges, begun afresh when the name has a new
// holder since.
func (l *perfLedger) badgesOf(c store.PerfCall) *perfBadges {
	p := l.badges[c.Box]
	if p == nil || p.created != c.BoxCreated {
		p = &perfBadges{perfAwards: perfAwards{created: c.BoxCreated}}
		if l.badges == nil {
			l.badges = map[string]*perfBadges{}
		}
		l.badges[c.Box] = p
	}
	return p
}

// rankedModel is one model a box shares now at one kind of work, with its score and its place among
// those that do the same.
type rankedModel struct {
	box, display, model string
	score               boxScore
	size                float64 // the size part of a chat model, 0 for another
	overall             float64 // what it ranks by: the idle score, with the size part for chat
	outside             string  // why the pool sends it no call of its kind (outsideBlank, outsideUnlisted); "" when it does
	position, of        int     // 0 when it does not rank
	boxes               int     // boxes on that list
}

const (
	outsideBlank    = "blank_card" // the card lists no endpoint, and no model on it chats
	outsideUnlisted = "not_listed" // the card lists other endpoints
)

// book is the scores and ranks at now: every box and model the ledger has met, and every model the
// enabled boxes outside the tests share. A box reset or replaced since the read starts afresh.
func (l *perfLedger) book(boxes []store.Box, loadOnly bool, now time.Time) *scoreBook {
	b := &scoreBook{at: now, loadOnly: loadOnly, scores: map[workKey]boxScore{}, lists: map[string][]rankedModel{}, models: map[workKey]rankedModel{}, awards: map[string]perfAwards{}, waits: map[boxModel]float64{}}
	held := map[string]store.Box{}
	for _, box := range boxes {
		held[box.Name] = box
	}
	for k, m := range l.models {
		box, ok := held[k.box]
		if !ok || box.CreatedAt.Unix() != m.created {
			delete(l.models, k) // its box is gone; the rows of a new holder make a new one
			continue
		}
		m.resetAt(box.HealthSince)
		b.scores[k] = m.record.scoreOf(k.kind, now)
	}
	for k, w := range l.clocks {
		if box, ok := held[k.box]; !ok || box.CreatedAt.Unix() != w.created || box.HealthSince != w.since {
			delete(l.clocks, k)
			continue
		}
		b.waits[k] = w.seconds(now)
	}
	for name, p := range l.badges {
		if box, ok := held[name]; !ok || box.CreatedAt.Unix() != p.created {
			delete(l.badges, name)
			continue
		}
		b.awards[name] = p.perfAwards
	}
	for _, box := range boxes {
		if box.Disabled || isTest(box.Name) {
			continue
		}
		var c proto.Card
		_ = json.Unmarshal([]byte(box.CardJSON), &c)
		caps := poolCapabilities(capabilitiesForCard(c), c.Models)
		for _, m := range c.Models {
			for _, kind := range b.kindsOf(box.Name, m.Name, caps, c.Models) {
				k := workKey{boxModel{box.Name, m.Name}, kind}
				if _, twice := b.models[k]; twice {
					continue
				}
				r := rankedModel{box: box.Name, display: cmp.Or(box.DisplayName, box.Name), model: m.Name, score: b.of(box.Name, m.Name, kind)}
				r.overall = r.score.value(0)
				if kind == proto.CapChat {
					r.size = sizePart(m)
					r.overall *= r.size / sizeFull
				}
				switch {
				case slices.Contains(caps, kind):
				case len(caps) == 0:
					r.outside = outsideBlank
				default:
					r.outside = outsideUnlisted
				}
				b.models[k] = r
				if r.outside == "" && r.score.counted >= perfMinCalls {
					b.lists[kind] = append(b.lists[kind], r)
				}
			}
		}
	}
	for _, list := range b.lists {
		slices.SortFunc(list, func(x, y rankedModel) int {
			return cmp.Or(cmp.Compare(y.overall, x.overall), strings.Compare(x.box, y.box), strings.Compare(x.model, y.model))
		})
		on := map[string]bool{}
		for _, r := range list {
			on[r.box] = true
		}
		for i := range list {
			r := &list[i]
			r.position, r.of, r.boxes = i+1, len(list), len(on)
			if i > 0 && r.overall == list[i-1].overall { // equal scores share a rank
				r.position = list[i-1].position
			}
			b.models[workKey{boxModel{r.box, r.model}, r.score.kind}] = *r
		}
	}
	return b
}

// kindsOf is the kinds of work model is scored on, on a box whose card lists caps and models: the one
// its name shows, and any other in caps that it has a record for. A name that shows none reads as a
// chat model's. When the card lists no chat, such a model does the work "auto" picks it for, or, when
// it picks it for none, any the card lists. An embedding or reranking model is scored on none.
func (b *scoreBook) kindsOf(box, model string, caps []string, models []proto.Model) []string {
	named := kindOfModel(model)
	if model == "" || named == "" {
		return nil
	}
	kinds := []string{named}
	if named == proto.CapChat && len(caps) > 0 && !slices.Contains(caps, proto.CapChat) {
		kinds = nil
		for _, kind := range caps {
			if pickAutoModel(models, kind, caps, nil) == model {
				kinds = append(kinds, kind)
			}
		}
		if len(kinds) == 0 {
			kinds = slices.Clone(caps)
		}
	}
	for _, kind := range caps {
		if s, ok := b.scores[workKey{boxModel{box, model}, kind}]; ok && s.counted > 0 && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// perfState is the serving gateway's reading of the ledger, kept up by StartScores. A read holds mu,
// as an owner's request does while it builds its answer. The pool takes no lock: it loads book.
type perfState struct {
	mu     sync.Mutex
	ledger perfLedger
	book   atomic.Pointer[scoreBook] // nil before the first read

	railed     atomic.Int64 // the block in which the rail of a test last looked (lookAtRail)
	railFailed atomic.Bool  // its last look failed
}

// readScores reads what is new in the ledger, with the boxes, the health-order switch and the test of the
// pool's order, and puts a fresh book in place. A read that fails leaves the book there was. Then the
// test's rail looks, once in each block.
func (g *Gateway) readScores(ctx context.Context) error {
	p, now := &g.performance, g.now()
	p.mu.Lock()
	err := p.read(ctx, g.st, now)
	p.mu.Unlock()
	if err != nil {
		return err
	}
	g.lookAtRail(ctx, now)
	return nil
}

func (p *perfState) read(ctx context.Context, st *store.Store, now time.Time) error {
	v, err := st.Setting(ctx, settingHealthOrder)
	if err != nil {
		return err
	}
	raw, err := st.Setting(ctx, settingPoolTrial)
	if err != nil {
		return err
	}
	if err := p.ledger.read(ctx, st, now); err != nil {
		return err
	}
	boxes, err := st.ListBoxes(ctx)
	if err != nil {
		return err
	}
	book := p.ledger.book(boxes, !healthOrderOn(v), now)
	book.trial, _ = parseTrial(raw) // one that cannot be read is no test, as admin pool-trial says
	p.book.Store(book)
	return nil
}

// performanceView is GET /api/boxes/{name}/performance: one box's figures, for its owner.
type performanceView struct {
	Box         string       `json:"box"`
	Hardware    hardwareView `json:"hardware"`
	ReadAt      time.Time    `json:"read_at"`
	HealthOrder bool         `json:"health_order"` // false while the operator has the pool order by load alone
	// Since when the ledger holds this box's faults and abandoned chats, and its times to the first
	// answer word; null while it holds none.
	RecordedFrom *time.Time `json:"recorded_from"`
	TimedFrom    *time.Time `json:"timed_from"`
	// AnsweredBefore is the calls answered before that record; no reliability counts them.
	AnsweredBefore int             `json:"answered_before"`
	Lines          perfLines       `json:"lines"`
	AllTime        perfFigures     `json:"all_time"`
	LastSevenDays  perfFigures     `json:"last_7_days"`
	Models         []perfModelView `json:"models"`
	// TopBoxes is who holds the first places for each kind of work the box does in the pool.
	TopBoxes []perfTopList `json:"top_boxes"`
}

// perfTopList names the boxes in the first perfTopPlaces places of one list. It is all an owner sees
// of another box: a position and a display name (ADR 0056).
type perfTopList struct {
	Kind  string       `json:"kind"`
	Boxes []perfTopBox `json:"boxes"`
}

type perfTopBox struct {
	Position int    `json:"position"`
	Name     string `json:"name"`
	Yours    bool   `json:"yours"`
}

// topBoxes is the top list of each kind of work that box does in the pool, for the lists that rank
// perfMinBoxes boxes. A box in two of the first places is named once, at its better one.
func (b *scoreBook) topBoxes(box string) []perfTopList {
	out := []perfTopList{}
	for _, work := range workNames {
		list := b.lists[work.kind]
		does := false
		for _, r := range b.models {
			does = does || r.box == box && r.score.kind == work.kind && r.outside == ""
		}
		if !does || len(list) == 0 || list[0].boxes < perfMinBoxes {
			continue
		}
		top := perfTopList{Kind: work.kind}
		named := map[string]bool{}
		for _, r := range list[:min(len(list), perfTopPlaces)] {
			if !named[r.box] {
				named[r.box] = true
				top.Boxes = append(top.Boxes, perfTopBox{Position: r.position, Name: r.display, Yours: r.box == box})
			}
		}
		out = append(out, top)
	}
	return out
}

type perfLines struct {
	Calls  int `json:"calls"` // counted calls a model needs to rank
	Boxes  int `json:"boxes"` // boxes a list needs before it shows a position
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

type perfModelView struct {
	Model string `json:"model"`
	Kind  string `json:"kind"` // the kind of work; "" for a model the gateway does not score, such as an embedding model
	// Shared says whether the box's card lists the model now.
	Shared bool `json:"shared"`
	// Score is null for a model the box shares no longer, and for work the pool does not send it.
	Score    *perfScoreView `json:"score"`
	AllTime  perfFigures    `json:"all_time"`
	LastWeek perfFigures    `json:"last_7_days"`
}

// perfScoreView is one model's score with what it is made of. Its counts run since the box was
// created or last reset.
type perfScoreView struct {
	Score       float64       `json:"score"`
	SizePct     *int          `json:"size_pct"`      // a chat model's size part, null for other work
	ForAuto     *float64      `json:"auto_score"`    // the score with the size part in it
	Rank        *perfRankView `json:"rank"`          // null short of a line
	Counted     int           `json:"counted_calls"` // the calls the score rests on
	CallsNeeded int           `json:"calls_needed"`  // more counted calls before it ranks
	Answered    int           `json:"answered"`
	Failed      int           `json:"failed"`
	Abandoned   int           `json:"abandoned"`
	WaitedS     float64       `json:"waited_s"`   // seconds callers waited on the abandoned chats
	StandardS   *float64      `json:"standard_s"` // seconds the box took for a standard job; null for fewer timed calls than a share needs
	Outside     string        `json:"outside_pool"`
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
	h := t.tally
	slices.Sort(h.WordMS)
	var f perfFigures
	if judged {
		f.Answered, f.Failed, f.Abandoned = &h.Served, &h.Faults, &h.Abandoned
		f.Reliability = pct(permille(h.Served, h.Served+h.Faults+h.Abandoned))
	}
	if timed {
		n, quick := len(h.WordMS), 0
		for _, ms := range h.WordMS {
			if ms <= firstContentWithin {
				quick++
			}
		}
		f.Timed, f.Quick, f.QuickShare = &n, &quick, pct(permille(quick, n))
		if n >= perfMinShare {
			p50, p90 := nearestRank(h.WordMS, 50), nearestRank(h.WordMS, 90)
			f.P50MS, f.P90MS = &p50, &p90
		}
	}
	return f
}

// tenth rounds v to a tenth, as the page shows it.
func tenth(v float64) float64 { return math.Round(v*10) / 10 }

func (r rankedModel) view(rec scoreRecord) *perfScoreView {
	v := &perfScoreView{Score: tenth(r.score.value(0)), Counted: r.score.counted, CallsNeeded: max(0, perfMinCalls-r.score.counted),
		Answered: rec.served, Failed: rec.failed, Abandoned: rec.abandoned, WaitedS: tenth(rec.waited), Outside: r.outside}
	if r.size > 0 {
		pct, auto := int(math.Round(100*r.size/sizeFull)), tenth(r.overall)
		v.SizePct, v.ForAuto = &pct, &auto
	}
	if s, ok := rec.measured(); ok {
		s = tenth(s)
		v.StandardS = &s
	}
	if r.position > 0 && r.boxes >= perfMinBoxes {
		v.Rank = &perfRankView{Position: r.position, Of: r.of}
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

// authThisBox passes the owner key of the enabled box in the address, and returns the box
// (authOwnerOf).
func (g *Gateway) authThisBox(ctx context.Context, w http.ResponseWriter, r *http.Request, what string) (store.Box, bool) {
	b, _, ok := g.authOwnerOf(ctx, w, r, r.PathValue("name"), "this takes the owner key of the box in the address", what)
	return b, ok
}

// authOwnerOf passes the owner key of box, an enabled one, and returns the box and the key. Every
// other enabled key gets one 403, notOwner, whether or not that box exists; a missing, unknown,
// disabled or expired key gets authKey's 401.
func (g *Gateway) authOwnerOf(ctx context.Context, w http.ResponseWriter, r *http.Request, box, notOwner, what string) (store.Box, store.Key, bool) {
	k, ok := g.authKey(ctx, w, r, what+" auth")
	if !ok {
		return store.Box{}, store.Key{}, false
	}
	if k.OwnerBox == "" || k.OwnerBox != box {
		writeError(w, http.StatusForbidden, notOwner)
		return store.Box{}, store.Key{}, false
	}
	b, err := g.st.GetBox(ctx, k.OwnerBox)
	if errors.Is(err, store.ErrNoRows) || (err == nil && b.Disabled) {
		writeError(w, http.StatusForbidden, "box is disabled")
		return store.Box{}, store.Key{}, false
	}
	if err != nil {
		internalError(w, what, err)
		return store.Box{}, store.Key{}, false
	}
	return b, k, true
}

// boxPerformance serves GET /api/boxes/{name}/performance to the box's own owner key.
func (g *Gateway) boxPerformance(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	b, ok := g.authThisBox(sctx, w, r, "performance")
	if !ok {
		return
	}
	v, err := g.performanceOf(sctx, b)
	if err != nil {
		internalError(w, "performance", err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// performanceOf is b's figures as the last read of the ledger left them.
func (g *Gateway) performanceOf(ctx context.Context, b store.Box) (performanceView, error) {
	p := &g.performance
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.book.Load() == nil { // asked before the first read
		if err := p.read(ctx, g.st, g.now()); err != nil {
			return performanceView{}, err
		}
	}
	return p.ledger.view(b, p.book.Load()), nil
}

// view is what b's owner sees: the box's own rows and its places, and of the others the top list
// alone.
func (l *perfLedger) view(b store.Box, book *scoreBook) performanceView {
	var c proto.Card
	_ = json.Unmarshal([]byte(b.CardJSON), &c)
	v := performanceView{Box: b.Name, Hardware: hardwareOf(c.Hardware), ReadAt: book.at.UTC(), HealthOrder: !book.loadOnly, Models: []perfModelView{}, TopBoxes: book.topBoxes(b.Name),
		Lines: perfLines{Calls: perfMinCalls, Boxes: perfMinBoxes, Share: perfMinShare, WordMS: firstContentWithin}}

	recent := map[*perfModel]*perfTally{}
	for _, r := range l.recent {
		if r.of.box != b.Name {
			continue
		}
		if recent[r.of] == nil {
			recent[r.of] = &perfTally{}
		}
		recent[r.of].add(r.call)
	}
	// Every record of the box's, every kind of work its card's models are scored on, and the card's
	// other models, which are not scored.
	shared, keys := map[string]bool{}, map[workKey]bool{}
	for _, m := range c.Models {
		shared[m.Name] = m.Name != ""
	}
	for k := range l.models {
		keys[k] = k.box == b.Name
	}
	for k := range book.models {
		keys[k] = k.box == b.Name
	}
	for name, ok := range shared {
		if ok && kindOfModel(name) == "" {
			keys[workKey{boxModel{b.Name, name}, ""}] = true
		}
	}
	var all, week perfTally
	var judged, timed []int64
	for k, ours := range keys {
		if !ours {
			continue
		}
		m := l.models[k]
		if m == nil || m.created != b.CreatedAt.Unix() { // no call yet, or an earlier holder's
			m = &perfModel{}
		}
		mv := perfModelView{Model: k.model, Kind: k.kind, Shared: shared[k.model], AllTime: m.all.figures(m.judged != 0, m.timed != 0)}
		var w perfTally
		if t := recent[m]; t != nil {
			w = *t
		}
		mv.LastWeek = w.figures(m.judged != 0, m.timed != 0)
		if r, ok := book.models[k]; ok {
			mv.Score = r.view(m.record)
		} else if m.created == 0 && k.kind != "" {
			continue // an earlier holder's record, of a model the box does not share
		}
		v.Models = append(v.Models, mv)
		all.merge(&m.all)
		week.merge(&w)
		judged, timed = append(judged, m.judged), append(timed, m.timed)
		v.AnsweredBefore += m.before
	}
	slices.SortFunc(v.Models, func(x, y perfModelView) int {
		return cmp.Or(strings.Compare(x.Model, y.Model), strings.Compare(x.Kind, y.Kind))
	})
	v.RecordedFrom, v.TimedFrom = earliest(judged...), earliest(timed...)
	v.AllTime = all.figures(v.RecordedFrom != nil, v.TimedFrom != nil)
	v.LastSevenDays = week.figures(v.RecordedFrom != nil, v.TimedFrom != nil)
	return v
}

// workNames names the kinds of work for the operator, in the order the command lists them.
var workNames = []struct{ kind, name string }{{proto.CapChat, "Chat"}, {proto.CapImages, "Images"}, {proto.CapSpeech, "Speech"},
	{proto.CapTranscriptions, "Transcription"}, {proto.CapVideos, "Video"}}

// adminPerformance runs admin performance: every model the enabled boxes outside the tests share, by
// kind of work and in rank order, with the figures its owner sees. It reads the whole ledger, in
// batches, in a process of its own.
func adminPerformance(ctx context.Context, st *store.Store, rest []string, out io.Writer, now time.Time) error {
	if len(rest) != 0 {
		return fmt.Errorf("performance takes no argument\n%s", AdminUsage)
	}
	var p perfState
	if err := p.read(ctx, st, now); err != nil {
		return err
	}
	boxes, err := st.ListBoxes(ctx)
	if err != nil {
		return err
	}
	book := p.book.Load()
	rows := map[string][]perfRow{}
	for _, b := range boxes {
		for _, m := range p.ledger.view(b, book).Models {
			if r, ok := book.models[workKey{boxModel{b.Name, m.Model}, m.Kind}]; ok {
				rows[r.score.kind] = append(rows[r.score.kind], perfRow{r, m})
			}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Every shared model by its score, which the pool's order follows. Test boxes, disabled boxes and calls with a box's own key are left out.\n"+
		"SCORE, SERVED, FAILED, LEFT and WAITED run since the box was created or last reset. STANDARD is the seconds the box took for a standard job: 300 answer tokens, one image,\n"+
		"300 characters of speech or 10 s of audio. RANKED is SCORE with the model's SIZE part in it, for chat. A model ranks from %d counted calls, and an owner sees a\n"+
		"position once %d boxes rank on its list. RELIABLE, 7 DAYS, IN 3 S, P50 and P90 are the history the owner sees, which a reset leaves alone. A dash stands for no record, or too few calls.\n",
		perfMinCalls, perfMinBoxes)
	if book.loadOnly {
		b.WriteString("health-order is off: the pool orders by load alone.\n")
	}
	for _, work := range workNames {
		list := rows[work.kind]
		if len(list) == 0 {
			continue
		}
		slices.SortStableFunc(list, func(x, y perfRow) int {
			return cmp.Or(trueFirst(x.position > 0, y.position > 0), cmp.Compare(x.position, y.position), cmp.Compare(y.overall, x.overall), strings.Compare(x.box, y.box))
		})
		fmt.Fprintf(&b, "\n%s\n", work.name)
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "RANK\tBOX\tMODEL\tSCORE\tSIZE\tRANKED\tSERVED\tFAILED\tLEFT\tWAITED\tSTANDARD\tRELIABLE\t7 DAYS\tIN 3 S\tP50 MS\tP90 MS\tNOTE")
		for _, r := range list {
			_, _ = fmt.Fprintln(tw, strings.Join(r.cells(), "\t"))
		}
		_ = tw.Flush() // into b, which takes every write
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("writing the performance list failed: %w", err)
	}
	return nil
}

// perfRow is one line of admin performance.
type perfRow struct {
	rankedModel
	view perfModelView
}

// dashed is v through show, or a dash when the figure is missing.
func dashed[T any](v *T, show func(T) string) string {
	if v == nil {
		return "-"
	}
	return show(*v)
}

func (r perfRow) cells() []string {
	one := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	pct := func(v float64) string { return one(v) + "%" }
	rank, s, a := "-", r.view.Score, r.view.AllTime
	if r.position > 0 {
		rank = strconv.Itoa(r.position)
	}
	return []string{rank, r.box, r.model, one(s.Score), dashed(s.SizePct, func(v int) string { return strconv.Itoa(v) + "%" }), one(tenth(r.overall)),
		strconv.Itoa(s.Answered), strconv.Itoa(s.Failed), strconv.Itoa(s.Abandoned),
		(time.Duration(s.WaitedS) * time.Second).String(), dashed(s.StandardS, func(v float64) string { return one(v) + " s" }),
		dashed(a.Reliability, pct), dashed(r.view.LastWeek.Reliability, pct), dashed(a.QuickShare, pct),
		dashed(a.P50MS, strconv.Itoa), dashed(a.P90MS, strconv.Itoa), r.note()}
}

// note says why a model does not rank, or is out of the pool; a dash for one that ranks.
func (r rankedModel) note() string {
	switch {
	case r.outside == outsideBlank:
		return "outside the pool: the card lists no endpoint and no model on it chats; its owner updates ct-agent"
	case r.outside == outsideUnlisted:
		return "outside the pool for this work: the card does not list it"
	case r.position == 0:
		return fmt.Sprintf("%d of %d calls", r.score.counted, perfMinCalls)
	}
	return "-"
}
