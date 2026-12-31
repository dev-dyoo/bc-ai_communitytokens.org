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
	"math"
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
	trialSettle = 15 * time.Minute // from a test's end to its report: a call that arrived before the end has ended by then

	trialLeastCalls = 300 // counted calls in each arm before the rail or the report judges
	// trialLeastPairs is the pairs of blocks with calls that a judgement needs. The spread is worked out
	// from pair to pair, so a few pairs give one that is too small. On past traffic with equal arms the
	// rail stopped 4 tests in 100 without this line, and 1 in 100 or fewer with it.
	trialLeastPairs = 24
	trialGain       = 0.03 // the least gain in calls answered with which B passes
	trialRange      = 1.96 // spreads each way in a 95% range
	trialRail       = 3.5  // spreads added to the difference; still under 0, the rail ends the test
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
	Proved  int64  `json:"proved,omitempty"`  // on an A/B, the end of the A/A that ran to its end before it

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
	var err error
	if v.seed, err = hex.DecodeString(v.Seed); err != nil || len(v.seed) != sha256.Size || (v.Kind != trialAA && v.Kind != trialAB) || v.End <= v.Start {
		return nil, errors.New("it names no kind, no seed or no time")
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

// poolArm is what a test says of one call: the mark for its ledger rows, and whether its boxes are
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

// trialSums is what one arm's counted calls add up to over a block.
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

// trialCounts says whether a call that ended with status is counted. The other 4xx are the caller's own
// error, or a box that lacks the endpoint.
func trialCounts(status int) bool {
	return servedStatus(status) || status == 499 || status == 429 || status >= 500
}

// trialPairs is a test's sums by pair of blocks, each pair's arm A and then its arm B.
type trialPairs [][2]trialSums

// tally sums the counted calls that arrived before until, by the arm each one's row holds. worth is the
// part a model's answer is worth, and without is a key to leave out. wrong is the rows whose mark is not
// the plan's; the sums leave them out.
func (v *poolTrial) tally(calls []store.TrialCall, until int64, worth func(c store.TrialCall) float64, without string) (pairs trialPairs, wrong int) {
	pairs = make(trialPairs, max(0, (until-v.Start+trialPair-1)/trialPair))
	for _, c := range calls {
		switch {
		case c.Arm == "" || c.TS < v.Start || c.TS >= until:
			continue
		case c.Arm != v.arm(c.TS):
			wrong++
			continue
		case !trialCounts(c.Status) || (without != "" && c.KeyID == without):
			continue
		}
		at := 0
		if c.Arm == armB {
			at = 1
		}
		pairs[(c.TS-v.Start)/trialPair][at].add(c, worth(c))
	}
	return pairs, wrong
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

// enough says whether the calls can carry a judgement.
func (p trialPairs) enough() bool {
	t := p.total()
	return min(t[0].calls, t[1].calls) >= trialLeastCalls && p.held() >= trialLeastPairs
}

func answeredOf(s trialSums) float64 { return s.answered }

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

// lookAtRail has the running test's rail look at the blocks that have ended, once in each block.
func (g *Gateway) lookAtRail(ctx context.Context, now time.Time) error {
	p, block := &g.performance, now.Unix()/trialBlock
	v := p.book.Load().trial
	if !v.covers(now.Unix()) || p.railed.Load() == block {
		return nil
	}
	if err := g.stopHarm(ctx, v, now); err != nil {
		return fmt.Errorf("the rail of pool-trial: %w", err)
	}
	p.railed.Store(block)
	return nil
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
	pairs, _ := v.tally(rows, until, func(store.TrialCall) float64 { return 0 }, "")
	e := pairs.effect(answeredOf)
	if !pairs.enough() || e.diff()+trialRail*e.spread >= 0 {
		return nil
	}
	why := fmt.Sprintf("arm b answered %.1f points fewer of its calls", -100*e.diff())
	done, err := v.stop(ctx, g.st, now, why, true)
	if done {
		g.hub.logf("pool-trial: the rail ended the test: %s", why)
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
