package gateway

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// A test of the pool's order (ADR 0106). The gateway switches between two ways to order the boxes for an
// "auto" chat, A and B, in random blocks of ten minutes, and each row of the ledger says which one the
// chat had. The operator starts it with admin pool-trial and reads the result there. With no test the
// pool orders by ADR 0058 alone.
const (
	trialAA = "aa" // both arms go by today's order: it tests the test
	trialAB = "ab" // arm b goes by the waitClock

	armA = "a"
	armB = "b"

	trialBlock  = 600              // seconds of a block, cut from Unix time
	trialPair   = 2 * trialBlock   // two neighbours, one of each arm; the first has an even number
	trialLead   = 60               // the least seconds from admin start to the first pair, so the gateway has read of it
	trialSettle = 15 * time.Minute // from a test's end to its report: nearly every call that arrived before the end has ended by then

	trialLeastCalls = 300 // counted calls in each arm before the rail or the report judges
	// trialLeastPairs is the pairs of blocks with calls that a judgement needs. The spread is worked out
	// from pair to pair, so a few pairs give one that is too small. On past traffic with equal arms the
	// rail stopped 4 tests in 100 over 3 days without this line, and about 1 in 100 with it.
	trialLeastPairs = 24
	trialGain       = 0.03 // the least gain in calls answered with which B passes
	trialRange      = 1.96 // spreads each way in a 95% range
	trialRail       = 3.5  // spreads added to the difference; still under 0, the rail (the safety stop) ends the test
	trialStray      = 1000 // one row in so many may hold a label the plan does not give before the result is void
)

// poolTrial is the pool_trial setting. A new test takes its place.
type poolTrial struct {
	Kind    string `json:"kind"`              // trialAA or trialAB
	Seed    string `json:"seed"`              // 32 random bytes in hex, which fix the plan; no command prints them
	Start   int64  `json:"start"`             // Unix seconds, the first second of a pair
	End     int64  `json:"end"`               // the planned end
	Stopped int64  `json:"stopped,omitempty"` // when it was stopped before that; 0 for never
	Why     string `json:"why,omitempty"`     // the reason
	Rail    bool   `json:"rail,omitempty"`    // the rail stopped it, and no person did
	Proved  int64  `json:"proved,omitempty"`  // on an A/B, the end of the sound A/A before it

	Last *poolTrial `json:"last,omitempty"` // the test before it that began, for report last; that one holds no Last

	seed []byte
	raw  string // the setting's text, for a swap
}

// parseTrial reads the setting: nil for none, and an error for one that says no test.
func parseTrial(raw string) (*poolTrial, error) {
	if raw == "" {
		return nil, nil //nolint:nilnil // no test is a common answer and no error
	}
	v := &poolTrial{raw: raw}
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		return nil, err
	}
	for _, t := range []*poolTrial{v, v.Last} {
		if t == nil {
			continue
		}
		var err error
		if t.seed, err = hex.DecodeString(t.Seed); err != nil || len(t.seed) != sha256.Size || (t.Kind != trialAA && t.Kind != trialAB) || t.End <= t.Start {
			return nil, errors.New("it names no kind, no seed or no time")
		}
	}
	return v, nil
}

// until is when the test ends or was stopped, in Unix seconds.
func (v *poolTrial) until() int64 {
	if v.Stopped != 0 {
		return min(v.Stopped, v.End)
	}
	return v.End
}

// began says whether any call can belong to the test: it was not stopped before its start.
func (v *poolTrial) began() bool { return v.until() > v.Start }

// covers says whether a call that arrived in Unix second at belongs to the test.
func (v *poolTrial) covers(at int64) bool { return v != nil && at >= v.Start && at < v.until() }

// arm is the arm of a call that arrived in Unix second at, "" outside the test. The last bit of
// HMAC-SHA256(seed, the pair's number as 8 bytes, high byte first) is the place of B's block in the pair.
func (v *poolTrial) arm(at int64) string {
	if !v.covers(at) {
		return ""
	}
	mac := hmac.New(sha256.New, v.seed)
	_, _ = mac.Write(binary.BigEndian.AppendUint64(nil, uint64(at/trialPair))) //nolint:gosec // G115: at is past the test's start, so it is above 0
	if int64(mac.Sum(nil)[sha256.Size-1]&1) == at/trialBlock%2 {
		return armB
	}
	return armA
}

// poolArm is what a test says of one call: the label for its ledger rows, and whether its boxes are
// ordered by arm B's clock. The zero value is a call outside a test.
type poolArm struct {
	name   string
	byWait bool
}

// trialArm is the arm of a call for reqCap and reqModel that arrived at start. A test covers "auto" chats
// alone, and none while health-order is off or before the first read of the ledger.
func (g *Gateway) trialArm(reqCap, reqModel string, start time.Time) poolArm {
	book := g.performance.book.Load()
	if book == nil || book.loadOnly || reqCap != proto.CapChat || reqModel != unifiedModelAuto {
		return poolArm{}
	}
	arm := book.trial.arm(start.Unix())
	return poolArm{name: arm, byWait: arm == armB && book.trial.Kind == trialAB}
}

// triedArm is the label for the row of a failed try, "" outside a test: the row that tells how the call
// ended holds the arm itself.
func triedArm(arm string) string {
	if arm == "" {
		return ""
	}
	return arm + store.TrialTry
}

// trialSums is what one arm's calls add up to over a block.
type trialSums struct {
	calls    float64
	answered float64
	worth    float64 // the size parts of the models that answered, 1 for the full part
	wasted   float64 // the box's seconds on calls that ended without an answer
}

func (s *trialSums) add(c store.TrialCall, worth float64) {
	s.calls++
	if servedStatus(c.Status) {
		s.answered++
		s.worth += worth
		return
	}
	s.wasted += float64(c.BoxMS) / 1000
}

func servedStatus(status int) bool { return status >= 200 && status <= 299 }

// trialPairs is a test's sums by pair of blocks, each pair's arm A and then its arm B.
type trialPairs [][2]trialSums

// trialResult is what the rows of a test say. A call counts once, by how it ended, whatever its status: a
// caller whom a box refused has no answer either.
type trialResult struct {
	rows  []store.TrialCall        // every chat of the time, for the report
	calls []store.TrialCall        // the calls that count
	all   trialPairs               // their sums
	keys  map[string]*[2]trialSums // each key's part of them, by arm
	tries [2]int                   // failed tries that another box covered, by arm
	wrong int                      // rows whose label is not the plan's, which count nowhere
}

// result sums up the calls that arrived before until, by the arm each one's row holds. worth is the part
// a model's answer is worth.
func (v *poolTrial) result(rows []store.TrialCall, until int64, worth func(c store.TrialCall) float64) trialResult {
	r := trialResult{rows: rows, all: v.pairs(until), keys: map[string]*[2]trialSums{}}
	for _, c := range rows {
		switch {
		case c.Arm == "" || c.TS < v.Start || c.TS >= until:
		case c.Arm != v.arm(c.TS):
			r.wrong++
		case c.Try:
			r.tries[armIndex(c.Arm)]++
		default:
			r.calls = append(r.calls, c)
			if r.keys[c.KeyID] == nil {
				r.keys[c.KeyID] = &[2]trialSums{}
			}
			arm, w := armIndex(c.Arm), worth(c)
			r.keys[c.KeyID][arm].add(c, w)
			r.all[(c.TS-v.Start)/trialPair][arm].add(c, w)
		}
	}
	return r
}

// pairs is an empty sum for each pair of v's blocks up to until.
func (v *poolTrial) pairs(until int64) trialPairs {
	return make(trialPairs, max(0, (until-v.Start+trialPair-1)/trialPair))
}

// oneKey is a result without the calls of one key.
type oneKey struct {
	pairs trialPairs
	share float64 // the key's part of the calls left out
}

// without leaves out the calls of the key for which better, given its two arms' sums, is the highest.
// Of equal keys the first by id goes.
func (r trialResult) without(v *poolTrial, better func(arms [2]trialSums) float64) oneKey {
	most, at := "", math.Inf(-1)
	for _, k := range slices.Sorted(maps.Keys(r.keys)) {
		if x := better(*r.keys[k]); x > at {
			most, at = k, x
		}
	}
	out := oneKey{pairs: make(trialPairs, len(r.all))}
	for _, c := range r.calls {
		if c.KeyID != most {
			out.pairs[(c.TS-v.Start)/trialPair][armIndex(c.Arm)].add(c, 0)
		}
	}
	out.share = 1 - float64(out.pairs.count())/float64(max(len(r.calls), 1))
	return out
}

// withoutBusiest leaves out the key with the most calls.
func (r trialResult) withoutBusiest(v *poolTrial) oneKey {
	return r.without(v, func(arms [2]trialSums) float64 { return arms[0].calls + arms[1].calls })
}

// withoutSway leaves out the one key that moves the calls answered most: towards B with sign 1, and
// towards A with sign -1. A caller who leaves in the blocks of one arm alone is found here, also beside a
// busier key.
func (r trialResult) withoutSway(v *poolTrial, sign float64) oneKey {
	t := r.all.total()
	return r.without(v, func(arms [2]trialSums) float64 {
		left := trialPairs{{}}
		for i := range arms {
			left[0][i] = trialSums{calls: t[i].calls - arms[i].calls, answered: t[i].answered - arms[i].answered}
			if left[0][i].calls == 0 {
				return math.MaxFloat64 // the key is all there is in this arm
			}
		}
		return -sign * left.effect(answeredOf).diff()
	})
}

// flaw is why the rows carry no judgement, "" when they do.
func (r trialResult) flaw() string {
	switch {
	case r.wrong*trialStray > len(r.calls)+r.wrong:
		return fmt.Sprintf("More than 1 row in %d holds a label that the plan does not give, which is a fault in the gateway", trialStray)
	case !r.all.enough():
		return fmt.Sprintf("Too little data: it takes %d calls in each arm and %d pairs of blocks with calls, and %d pairs have some",
			trialLeastCalls, trialLeastPairs, r.all.held())
	}
	return ""
}

// noWorth is the worth of an answer where only the calls answered matter.
func noWorth(store.TrialCall) float64 { return 0 }

// armIndex is the place of an arm in a pair.
func armIndex(arm string) int {
	if arm == armB {
		return 1
	}
	return 0
}

// trialEffect is one measure for each call in each arm, and the spread of their difference.
type trialEffect struct{ a, b, spread float64 }

func (e trialEffect) diff() float64 { return e.b - e.a }

// ends are the ends of the difference's 95% range.
func (e trialEffect) ends() (low, high float64) {
	return e.diff() - trialRange*e.spread, e.diff() + trialRange*e.spread
}

// total is each arm's sums over the whole test.
func (p trialPairs) total() (arms [2]trialSums) {
	for _, pair := range p {
		for i, s := range pair {
			arms[i].calls += s.calls
			arms[i].answered += s.answered
			arms[i].worth += s.worth
			arms[i].wasted += s.wasted
		}
	}
	return arms
}

// effect compares a measure between the arms. The calls of a block share boxes, callers and queues, so
// the pair of blocks is the unit: the spread is the root of the sum of each pair's squared part in the
// difference. It is 0 with no call in an arm.
func (p trialPairs) effect(of func(trialSums) float64) trialEffect {
	t := p.total()
	if t[0].calls == 0 || t[1].calls == 0 {
		return trialEffect{}
	}
	e := trialEffect{a: of(t[0]) / t[0].calls, b: of(t[1]) / t[1].calls}
	sum := 0.0
	for _, pair := range p {
		part := (of(pair[1])-e.b*pair[1].calls)/t[1].calls - (of(pair[0])-e.a*pair[0].calls)/t[0].calls
		sum += part * part
	}
	e.spread = math.Sqrt(sum)
	return e
}

// held is how many pairs of blocks hold a counted call.
func (p trialPairs) held() (n int) {
	for _, pair := range p {
		if pair[0].calls+pair[1].calls > 0 {
			n++
		}
	}
	return n
}

// count is the calls of both arms.
func (p trialPairs) count() int {
	t := p.total()
	return int(t[0].calls + t[1].calls)
}

// enough says whether the calls can carry a judgement.
func (p trialPairs) enough() bool {
	t := p.total()
	return min(t[0].calls, t[1].calls) >= trialLeastCalls && p.held() >= trialLeastPairs
}

func answeredOf(s trialSums) float64 { return s.answered }

// points is a difference between two shares in percentage points, with its sign and no minus before 0.
func points(share float64) string { return fmt.Sprintf("%+.1f", math.Round(1000*share)/10+0) }

// trialRows reads a test's chats that arrived before until, a day at a time, so the store's one
// connection is free in between.
func trialRows(ctx context.Context, st *store.Store, v *poolTrial, until int64) ([]store.TrialCall, error) {
	var out []store.TrialCall
	const day = 86400
	for from := v.Start; from < until; from += day {
		rows, err := st.TrialCalls(ctx, from, min(from+day, until))
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

// lookAtRail has the running test's rail look at the blocks that have ended, once in each block. A look
// that fails is tried again at the next read of the ledger, and the log says so once.
func (g *Gateway) lookAtRail(ctx context.Context, now time.Time) {
	p, block := &g.performance, now.Unix()/trialBlock
	v := p.book.Load().trial
	if !v.covers(now.Unix()) || p.railed.Load() == block {
		return
	}
	if err := g.stopHarm(ctx, v, now); err != nil {
		if !p.railFailed.Swap(true) {
			g.hub.logf("pool-trial: the safety stop could not look: %v; it looks again at the next read", err)
		}
		return
	}
	p.railFailed.Store(false)
	p.railed.Store(block)
}

// stopHarm ends test v when arm b answers clearly fewer calls: when the difference is still under 0 with
// trialRail spreads added. It looks for harm alone, so looking often cannot help B pass. A test that
// another writer changed since v was read stays as that writer left it.
func (g *Gateway) stopHarm(ctx context.Context, v *poolTrial, now time.Time) error {
	until := now.Unix() / trialBlock * trialBlock
	rows, err := trialRows(ctx, g.st, v, until)
	if err != nil {
		return err
	}
	r := v.result(rows, until, noWorth)
	e := r.all.effect(answeredOf)
	if !r.all.enough() || e.diff()+trialRail*e.spread >= 0 {
		return nil
	}
	why := fmt.Sprintf("arm b answered %.1f points fewer of its calls; ", -100*e.diff())
	// One caller's doing shows in the reason, and the test stops all the same: that costs no caller anything.
	if rest := r.withoutSway(v, -1); rest.pairs.enough() {
		why += fmt.Sprintf("without the one key that matters most, which made %.0f%% of the calls, the difference is %s points", 100*rest.share, points(rest.pairs.effect(answeredOf).diff()))
	} else {
		why += fmt.Sprintf("one key made %.0f%% of the calls, and the others made too few to tell", 100*rest.share)
	}
	done, err := v.stop(ctx, g.st, now, why, true)
	if done {
		g.hub.logf("pool-trial: the safety stop ended the test: %s", why)
	}
	return err
}

// stop ends v at now, unless the setting has changed since v was read. The gateway follows at its next
// read.
func (v *poolTrial) stop(ctx context.Context, st *store.Store, now time.Time, why string, rail bool) (bool, error) {
	next := *v
	next.Stopped, next.Why, next.Rail = now.Unix(), why, rail
	return next.put(ctx, st, v.raw)
}

// put stores v in place of the setting whose text was was.
func (v *poolTrial) put(ctx context.Context, st *store.Store, was string) (bool, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	return st.SwapSetting(ctx, settingPoolTrial, was, string(raw))
}

// trialWorth is the part of a full answer that each model's answer is worth, by its size: from the card
// of the box that gave it, and by its name alone when no card lists it now.
func trialWorth(boxes []store.Box) func(store.TrialCall) float64 {
	parts := map[boxModel]float64{}
	for _, b := range boxes {
		var card proto.Card
		_ = json.Unmarshal([]byte(b.CardJSON), &card)
		for _, m := range card.Models {
			parts[boxModel{b.Name, m.Name}] = sizePart(m) / sizeFull
		}
	}
	return func(c store.TrialCall) float64 {
		return cmp.Or(parts[boxModel{c.Box, c.Model}], sizePart(proto.Model{Name: c.Model})/sizeFull)
	}
}
