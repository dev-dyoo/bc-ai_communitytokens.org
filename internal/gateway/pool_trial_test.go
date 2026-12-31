package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	mathrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// trialSeed is a fixed seed, so a test knows its plan.
const trialSeed = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

// putTrial stores a test of kind that began at the pair before now and runs for days days, with the
// fixed seed, and reads it.
func (e *gwEnv) putTrial(kind string, days int64) *poolTrial {
	e.t.Helper()
	start := e.hub.now().Unix() / trialPair * trialPair
	v := &poolTrial{Kind: kind, Seed: trialSeed, Start: start, End: start + days*86400}
	raw, err := json.Marshal(v)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetSetting(e.t.Context(), settingPoolTrial, string(raw)); err != nil {
		e.t.Fatal(err)
	}
	if v, err = parseTrial(string(raw)); err != nil {
		e.t.Fatal(err)
	}
	return v
}

// goTo sets the clock to the next block of arm, 100 s in.
func (e *gwEnv) goTo(v *poolTrial, clock *fakeClock, arm string) {
	e.t.Helper()
	at := (clock.Now().Unix()/trialBlock + 1) * trialBlock
	for v.arm(at) != arm {
		at += trialBlock
	}
	clock.set(time.Unix(at+100, 0))
}

// arms lists the ledger's rows in the order written, as "box status arm", with a dash for no mark.
func (e *gwEnv) arms() []string {
	e.t.Helper()
	var out []string
	for line := range strings.Lines(e.textOf(`SELECT box||' '||status||' '||COALESCE(arm,'-') FROM usage ORDER BY rowid`)) {
		out = append(out, strings.TrimSpace(line))
	}
	return out
}

// TestTrialPlan (#282): the seed fixes the plan, so a restart changes nothing. Every 20 minutes hold one
// block of each arm, in an order that the seed's HMAC draws, and a call outside the test has no arm.
func TestTrialPlan(t *testing.T) {
	t.Parallel()
	const start = 1_800_000_000 // the first second of a pair
	raw := fmt.Sprintf(`{"kind":"ab","seed":%q,"start":%d,"end":%d}`, trialSeed, start, start+3*86400)
	one, err := parseTrial(raw)
	if err != nil {
		t.Fatal(err)
	}
	two, _ := parseTrial(raw)
	var firsts strings.Builder
	bFirst := 0
	for at := int64(start); at < start+3*86400; at += trialPair {
		a, b := one.arm(at), one.arm(at+trialBlock)
		if a == b || a+b != "ab" && a+b != "ba" {
			t.Fatalf("the pair at %d holds %q and %q", at, a, b)
		}
		if one.arm(at+trialBlock-1) != a || two.arm(at) != a {
			t.Errorf("the block at %d changes its arm", at)
		}
		if firsts.Len() < 16 {
			firsts.WriteString(a)
		}
		if a == armB {
			bFirst++
		}
	}
	if got := firsts.String(); got != planFromPython {
		t.Errorf("the first arms are %q, want %q", got, planFromPython)
	}
	if bFirst < 80 || bFirst > 136 { // of 216, four spreads around half
		t.Errorf("B comes first in %d of 216 pairs", bFirst)
	}
	for _, at := range []int64{start - 1, start + 3*86400} {
		if got := one.arm(at); got != "" {
			t.Errorf("outside the test a call at %d has arm %q", at, got)
		}
	}
	for _, bad := range []string{"{", `{"kind":"xx","seed":"` + trialSeed + `","start":1,"end":2}`, `{"kind":"ab","seed":"00","start":1,"end":2}`, `{"kind":"ab","seed":"` + trialSeed + `","start":2,"end":2}`} {
		if v, err := parseTrial(bad); err == nil {
			t.Errorf("parseTrial(%s) = %+v, want an error", bad, v)
		}
	}
	if v, err := parseTrial(""); v != nil || err != nil {
		t.Errorf("with no setting parseTrial gives %+v, %v", v, err)
	}
}

// planFromPython is the first arm of the plan's first 16 pairs, worked out apart from the gateway's code:
// hmac.new(seed, pair.to_bytes(8, "big"), sha256).digest()[31] & 1 is the place of B's block.
const planFromPython = "bbbaaabaababaaba"

// TestWaitClock (#282): what each call does to arm B's seconds for an answer. They start at 10, and T is
// (50 + seconds) / (5 + answers).
func TestWaitClock(t *testing.T) {
	t.Parallel()
	call := func(outcome string, secs float64, slot bool) store.PerfCall {
		return store.PerfCall{Outcome: outcome, SpentMS: int(secs * 1000), EndMS: scoreT0, Slot: slot, Arm: armB, Judged: true}
	}
	for _, tc := range []struct {
		name string
		call store.PerfCall
		want float64
	}{
		{"an answer in 4 s", call(store.OutcomeServed, 4, true), 54.0 / 6},
		{"a caller who left after 11.5 s", call(store.OutcomeCancel, 11.5, true), 61.5 / 5},
		{"one who left after 8 s", call(store.OutcomeCancel, 8, true), 58.0 / 5},
		{"one who left sooner", call(store.OutcomeCancel, 7.999, true), 10},
		{"one who left after a minute", call(store.OutcomeAbandoned, 60, true), 110.0 / 5},
		{"one who left the queue", call(store.OutcomeCancel, 40, false), 10},
		{"a failure", call(store.OutcomeFault, 30, true), 10},
	} {
		var w waitClock
		w.add(tc.call)
		if got := w.seconds(time.UnixMilli(scoreT0)); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: %.4f s, want %.4f", tc.name, got, tc.want)
		}
	}
	// By half in two days, and by a fiftieth with each later call.
	var w waitClock
	w.add(call(store.OutcomeCancel, 20, true))
	if got := w.seconds(time.UnixMilli(scoreT0).Add(48 * time.Hour)); math.Abs(got-60.0/5) > 1e-9 {
		t.Errorf("two days later %.4f s, want 12", got)
	}
	next := call(store.OutcomeServed, 10, true)
	next.EndMS += (48 * time.Hour).Milliseconds()
	w.add(next)
	if got, want := w.seconds(time.UnixMilli(next.EndMS)), (50+20*0.5*49/50+10)/6; math.Abs(got-want) > 1e-9 {
		t.Errorf("after an answer two days later %.4f s, want %.4f", got, want)
	}
	early := call(store.OutcomeCancel, 20, true)
	w.add(early)
	if got, want := w.seconds(time.UnixMilli(next.EndMS)), (50+(20*0.5*49/50+10)*49/50+20*0.5)/(5+49.0/50); math.Abs(got-want) > 1e-9 {
		t.Errorf("after a call that ended earlier %.4f s, want %.4f", got, want)
	}
}

// TestArmBReadsMarkedChatsAlone (#282): on the ledger, B's clock hears the "auto" chats under a test: an
// answer, and a caller who left a slot after 8 s with no word. A named call, a wait in the queue and a
// short leave change nothing, and a box reset starts it afresh.
func TestArmBReadsMarkedChatsAlone(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	wait := func() float64 {
		p.readScores()
		return p.gw.performance.book.Load().wait("box-bad", healthModel)
	}
	queue := 2000
	left := func(arm string, ms int) store.Usage {
		u := fault(499, false)
		u.DurationMS, u.Hops.QueueMS, u.Arm, u.Work = queue+ms, &queue, arm, proto.CapChat
		return u
	}
	word := left(armB, 12_000)
	yes, first := true, 3000
	word.Hops.Streamed, word.Hops.FirstContentMS, word.AnswerBegun = &yes, &first, true
	queued := left(armB, 30_000)
	queued.Hops.QueueMS = nil
	named := answered(40, 300)
	named.Hops.QueueMS = &queue
	for name, u := range map[string]store.Usage{"a named leave": left("", 12_000), "a named answer": named, "a short leave": left(armB, 5000),
		"a leave after a word": word, "a leave from the queue": queued} {
		p.seed(1, u)
		if got := wait(); got != 10 {
			t.Errorf("after %s B's clock says %.2f s, want 10", name, got)
		}
	}
	p.seed(1, left(armA, 12_000))
	if got := wait(); math.Abs(got-62.0/5) > 1e-9 {
		t.Errorf("after a leave in block A B's clock says %.2f s, want 12.4", got)
	}
	p.clock.set(p.clock.Now().Add(time.Second))
	p.mustAdmin("box-health-reset", "box-bad")
	if got := wait(); got != 10 {
		t.Errorf("after box-health-reset B's clock says %.2f s, want 10", got)
	}
}

// TestTodaysScoresStay (#282): with the rows of a test in the ledger, short leaves among them, every
// score, rank and owner's figure equals to the last digit what the same ledger gives with no marks.
func TestTodaysScoresStay(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	queue := 100
	for i := range 30 {
		p.clock.set(p.clock.Now().Add(7 * time.Minute))
		u := answered(4+i%5, 100+37*i)
		u.Hops.QueueMS, u.Arm, u.Work = &queue, []string{armA, armB}[i%2], proto.CapChat
		p.seed(1, u)
		gone := fault(499, false)
		gone.DurationMS, gone.Hops.QueueMS, gone.Arm, gone.Work = 9000+i*400, &queue, armB, proto.CapChat
		p.seed(1, gone)
		gone.Model = "gone:7b" // a model whose only calls are short leaves
		p.seed(1, gone)
		if i%7 == 0 {
			p.seed(1, abandoned())
			p.seed(1, fault(502, true))
		}
	}
	read := func() (*scoreBook, []performanceView) {
		var s perfState
		if err := s.read(t.Context(), p.st, p.clock.Now()); err != nil {
			t.Fatal(err)
		}
		boxes, err := p.st.ListBoxes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var views []performanceView
		for _, b := range boxes {
			views = append(views, s.ledger.view(b, s.book.Load()))
		}
		return s.book.Load(), views
	}
	with, seen := read()
	if with.wait("box-bad", healthModel) == 10 {
		t.Fatal("B's clock heard none of the calls")
	}
	p.exec(`UPDATE usage SET arm=NULL`)
	without, plain := read()
	if !reflect.DeepEqual(with.scores, without.scores) || !reflect.DeepEqual(with.models, without.models) ||
		!reflect.DeepEqual(with.lists, without.lists) || !reflect.DeepEqual(with.awards, without.awards) {
		t.Errorf("the scores with a test's marks are\n%+v, want\n%+v", with.scores, without.scores)
	}
	if !reflect.DeepEqual(seen, plain) {
		t.Errorf("the owner's figures with a test's marks are\n%+v, want\n%+v", seen, plain)
	}
}

// TestOrderDuringATest (#282): in a block of B a named model, a media call and /api/pool/order draw as
// with no test, and so does every call of an A/A test. An "auto" chat goes by B's clock.
func TestOrderDuringATest(t *testing.T) {
	t.Parallel()
	orders := func(kind, arm, reqCap, model string) string {
		seeded := mathrand.New(mathrand.NewPCG(7, 8)) //nolint:gosec // G404: a test's draw
		clock := newFakeClock()
		e := newGatewayEnv(t, clock, quietHub, func(g *Gateway) { g.random = seeded.Float64 })
		book, cands := mixedPool()
		if kind != "" {
			v := e.putTrial(kind, 3)
			e.goTo(v, clock, arm)
			book.trial, book.waits = v, map[boxModel]float64{{"a", "one:35b"}: 60, {"b", "two:8b"}: 2}
		}
		e.gw.performance.book.Store(book)
		return drawsOf(12, func(cands []unifiedCandidate) []unifiedCandidate {
			healthy, _ := e.gw.orderPool(cands, reqCap, model, false, e.gw.trialArm(reqCap, model, clock.Now()).byWait)
			return healthy
		}, cands)
	}
	for _, tc := range []struct{ kind, arm, reqCap, model string }{
		{trialAB, armA, proto.CapChat, unifiedModelAuto}, {trialAA, armA, proto.CapChat, unifiedModelAuto}, {trialAA, armB, proto.CapChat, unifiedModelAuto},
		{trialAB, armB, proto.CapChat, "named"}, {trialAB, armB, proto.CapImages, unifiedModelAuto},
	} {
		if got, want := orders(tc.kind, tc.arm, tc.reqCap, tc.model), orders("", "", tc.reqCap, tc.model); got != want {
			t.Errorf("%+v: the orders are\n%s, want\n%s", tc, got, want)
		}
	}
	inB, off := orders(trialAB, armB, proto.CapChat, unifiedModelAuto), orders("", "", proto.CapChat, unifiedModelAuto)
	firstOf := func(orders, box string) (n int) {
		for o := range strings.FieldsSeq(orders) {
			if strings.HasPrefix(o, box) {
				n++
			}
		}
		return n
	}
	if firstOf(inB, "a") >= firstOf(off, "a") || firstOf(inB, "b") <= firstOf(off, "b") {
		t.Errorf("B draws\n%s, want box a, at 60 s, first less often and box b, at 2 s, more often than\n%s", inB, off)
	}
}

// TestPoolOrderRouteStaysOnA (#282): /api/pool/order gives the same answer in a block of B as with no
// test.
func TestPoolOrderRouteStaysOnA(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	v := p.putTrial(trialAB, 3)
	p.goTo(v, p.clock, armB)
	queue := 0
	slow := fault(499, false)
	slow.DurationMS, slow.Hops.QueueMS, slow.Arm, slow.Work = 50_000, &queue, armB, proto.CapChat
	p.seed(5, slow)
	ask := func() string {
		p.gw.random = takeTurns()
		p.readScores()
		var out strings.Builder
		for range 6 {
			out.Write(p.do("GET", "/api/pool/order?kind=chat", nil, "Authorization", "Bearer "+p.key).want(t, 200).body)
		}
		return out.String()
	}
	during := ask()
	p.exec(`DELETE FROM settings WHERE name='pool_trial'`)
	if after := ask(); during != after {
		t.Errorf("during B the route gives\n%s, want\n%s", during, after)
	}
}

// auto is an "auto" chat's body.
const auto = `{"model":"auto","messages":[{"role":"user","content":"hi"}]}`

// TestTrialRunsAndEnds (#282): from admin start on, once the next pair begins, each "auto" chat goes by
// its block's arm and its row says which. Stop, the planned end and health-order off bring today's order
// back within one read, with no mark.
func TestTrialRunsAndEnds(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	queue := 0
	slow := fault(499, false) // callers of box-bad leave after 50 s: B avoids it, and A sees no fault
	slow.DurationMS, slow.Hops.QueueMS, slow.Arm, slow.Work = 50_000, &queue, armB, proto.CapChat
	p.seed(10, slow)
	turns := func() string {
		p.readScores()
		p.exec(`DELETE FROM usage WHERE status=200`)
		var boxes []string
		for range 2 {
			boxes = append(boxes, p.callBox("POST", "", pathChatCompletions, auto).want(t, 200).hdr.Get("X-CT-Box"))
		}
		slices.Sort(boxes)
		var marks []string
		for _, row := range p.arms() {
			if strings.Contains(row, " 200 ") {
				marks = append(marks, row[len(row)-1:])
			}
		}
		return strings.Join(boxes, " ") + " " + strings.Join(marks, "")
	}
	step := func(when, want string) {
		t.Helper()
		if got := turns(); got != want {
			t.Errorf("%s: two calls gave %q, want %q", when, got, want)
		}
	}
	step("before a test", normalTurns+" --")

	p.mustAdmin("pool-trial", "start", "aa", "1")
	step("before the test's first pair", normalTurns+" --")
	v := p.trial()
	p.goTo(v, p.clock, armB)
	step("in block b of an A/A", normalTurns+" bb")
	p.goTo(v, p.clock, armA)
	step("in block a of an A/A", normalTurns+" aa")
	p.clock.set(time.Unix(v.End, 0))
	step("at the planned end", normalTurns+" --")

	p.plantEach(v, v.End, 6, func(string, int) (string, int) { return "k1", 200 }) // a sound A/A
	p.clock.set(time.Unix(v.End, 0).Add(trialSettle))
	p.mustAdmin("pool-trial", "start", "ab", "2")
	p.exec(`DELETE FROM usage WHERE status=200`)
	v = p.trial()
	p.clock.set(time.Unix(v.Start, 0))
	p.exec(`UPDATE usage SET ts=?`, v.Start) // the slow calls happened a day ago: bring them back
	p.exec(`UPDATE events SET ts=?`, v.Start*1000)
	p.gw.performance.mu.Lock()
	p.gw.performance.ledger = perfLedger{}
	p.gw.performance.mu.Unlock()
	p.goTo(v, p.clock, armB)
	step("in block B", goesLast+" bb")
	p.goTo(v, p.clock, armA)
	step("in block A", normalTurns+" aa")
	p.goTo(v, p.clock, armB)
	p.mustAdmin("health-order", "off")
	step("with health-order off", normalTurns+" --")
	p.mustAdmin("health-order", "on")
	step("with it on again", goesLast+" bb")
	if out := p.mustAdmin("pool-trial", "stop", "an", "outage"); !strings.Contains(out, "15 seconds") {
		t.Errorf("stop says %q", out)
	}
	step("after stop", normalTurns+" --")
	if out := p.mustAdmin("pool-trial", "status"); !strings.Contains(out, "an outage") {
		t.Errorf("status after a stop says %q, want its reason", out)
	}
}

// trial is the test the setting holds now.
func (e *gwEnv) trial() *poolTrial {
	e.t.Helper()
	raw, err := e.st.Setting(e.t.Context(), settingPoolTrial)
	if err != nil {
		e.t.Fatal(err)
	}
	v, err := parseTrial(raw)
	if err != nil || v == nil {
		e.t.Fatalf("the setting holds %q: %v", raw, err)
	}
	return v
}

// TestEveryEndHasItsArm (#282): however an "auto" chat ends, each of its rows holds the arm of the block
// it arrived in, the failed tries too. A named chat and a media call hold none.
func TestEveryEndHasItsArm(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t, func(c *proto.Card) { c.Slots = 1 })
	p.gw.random = func() float64 { return 0.5 } // equal boxes by name: box-bad first
	v := p.putTrial(trialAA, 3)
	ok := healthAnswer(func(*fakeAgent, proto.Frame) int { return http.StatusOK })
	gone := healthAnswer(func(a *fakeAgent, f proto.Frame) int {
		a.send(proto.Frame{T: "error", ID: f.ID, Err: "engine unavailable"})
		return 0
	})
	named := strings.Replace(auto, "auto", healthModel, 1)
	for _, tc := range []struct {
		name      string
		bad, good healthAnswer
		path      string
		body      string
		status    int
		rows      []string // with X for the arm
	}{
		{"served", ok, ok, pathChatCompletions, auto, 200, []string{"box-bad 200 X"}},
		{"a 502 and the next box", refusing("box-bad", 502), ok, pathChatCompletions, auto, 200, []string{"box-bad 502 X-try", "box-good 200 X"}},
		{"both fail", refusing("box-bad", 502), refusing("box-good", 503), pathChatCompletions, auto, 503, []string{"box-bad 502 X-try", "box-good 503 X"}},
		{"refused by a new box", refusing("box-bad", 400), ok, pathChatCompletions, auto, 200, []string{"box-bad 400 X-try", "box-good 200 X"}},
		{"no answer from either", gone, gone, pathChatCompletions, auto, 502, []string{"box-good 502 X"}},
		{"named", ok, ok, pathChatCompletions, named, 200, []string{"box-bad 200 -"}},
		{"a picture", ok, ok, pathImagesGenerations, `{"model":"auto","prompt":"hi"}`, 200, []string{"box-bad 200 -"}},
	} {
		for _, arm := range []string{armA, armB} {
			p.fresh(t)
			p.goTo(v, p.clock, arm)
			p.bad.Store(tc.bad)
			p.good.Store(tc.good)
			p.readScores()
			p.callBox("POST", "", tc.path, tc.body).want(t, tc.status)
			want := strings.Split(strings.ReplaceAll(strings.Join(tc.rows, "|"), "X", arm), "|")
			if got := p.arms(); !slices.Equal(got, want) {
				t.Errorf("%s in block %s: rows %q, want %q", tc.name, arm, got, want)
			}
		}
	}

	// Callers who leave: one with a slot, one in the queue, and one the queue turned away. The last
	// arrives in one block and ends in the next.
	p.fresh(t)
	p.goTo(v, p.clock, armA)
	p.readScores()
	p.mustAdmin("box-off", "box-good")
	entered, gate := make(chan struct{}, 1), make(chan struct{})
	p.bad.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { entered <- struct{}{}; <-gate; return 200 }))
	leave := func() context.CancelFunc {
		ctx, cancel := context.WithCancel(t.Context())
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, pathChatCompletions, strings.NewReader(auto))
		r.Host = "gateway.communitytokens.org"
		r.Header.Set("Authorization", "Bearer "+p.key)
		go p.serve(r)
		return cancel
	}
	slot := leave()
	<-entered
	queued := leave()
	waitFor(t, "the second call to queue", func() bool { return p.hub.Queue("box-bad") == 1 })
	queued()
	waitRows(t, p.gwEnv, 1)
	waited := p.callAsync("POST", "", pathChatCompletions, auto)
	waitFor(t, "the third call to queue", func() bool { return p.hub.Queue("box-bad") == 1 })
	p.clock.Advance(p.hub.QueueWait)
	recvAPI(t, waited).want(t, http.StatusTooManyRequests)
	slot()
	waitRows(t, p.gwEnv, 3)
	close(gate)
	if got, want := p.arms(), []string{"box-bad 499 a", "box-bad 429 a", "box-bad 499 a"}; !slices.Equal(got, want) {
		t.Errorf("rows of the callers who left %q, want %q", got, want)
	}
}

// TestPublicReadsStayDuringATest (#282): the public ledger, feed and boxes and the MCP ledger are the
// same byte for byte with a test and its marks as without.
func TestPublicReadsStayDuringATest(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	v := p.putTrial(trialAB, 3)
	p.goTo(v, p.clock, armB)
	p.readScores()
	for range 3 {
		p.callBox("POST", "", pathChatCompletions, auto).want(t, 200)
	}
	if n := p.rows("usage WHERE arm='b'"); n != 3 {
		t.Fatalf("%d rows hold a mark, want 3", n)
	}
	read := func() map[string]string {
		p.clock.set(p.clock.Now()) // the short caches go by the clock, which stands
		out := map[string]string{}
		for _, path := range []string{"/api/ledger", "/api/activity", "/api/boxes", "/api/boxes/box-bad", "/api/stats", "/api/leaderboard", "/api/site"} {
			out[path] = string(p.do("GET", path, nil).want(t, 200).body)
		}
		out["ct_recent_ledger"] = string(mcpFrom(t, p.gwEnv, "203.0.113.9:1", mcpCallBody("ct_recent_ledger"), "Authorization", "Bearer "+p.key).want(t, 200).body)
		return out
	}
	during := read()
	p.exec(`UPDATE usage SET arm=NULL`)
	p.exec(`DELETE FROM settings WHERE name='pool_trial'`)
	p.readScores()
	after := read()
	for path := range maps.Keys(during) {
		if during[path] != after[path] {
			t.Errorf("%s during a test is\n%s, want\n%s", path, during[path], after[path])
		}
	}
	if !strings.Contains(during["ct_recent_ledger"], healthModel) || !strings.Contains(during["/api/ledger"], healthModel) {
		t.Errorf("the ledgers show no call: %v", during)
	}
}

// TestTrialEffect (#282): a difference and its spread, worked out by hand on two pairs of blocks.
func TestTrialEffect(t *testing.T) {
	t.Parallel()
	of := func(calls, answered float64) trialSums { return trialSums{calls: calls, answered: answered} }
	pairs := trialPairs{{of(4, 2), of(2, 2)}, {}, {of(2, 1), of(4, 2)}}
	got := pairs.effect(func(s trialSums) float64 { return s.answered })
	for what, v := range map[string][2]float64{"A": {got.a, 0.5}, "B": {got.b, 2.0 / 3}, "the difference": {got.diff(), 1.0 / 6}, "the spread": {got.spread, math.Sqrt2 / 9}} {
		if math.Abs(v[0]-v[1]) > 1e-12 {
			t.Errorf("%s is %.6f, want %.6f", what, v[0], v[1])
		}
	}
	if n := pairs.held(); n != 2 {
		t.Errorf("%d pairs hold calls, want 2", n)
	}
}

// plant writes the chats of a test into the ledger: perBlock for each block from v's start up to until,
// of which a share answered[arm] is served. Calls are spread over two boxes and two keys, and the box
// takes 4 s for an answer and 12 s for one nobody waits for.
func (p *healthPool) plant(v *poolTrial, until int64, perBlock int, answered map[string]float64) {
	p.t.Helper()
	draw := mathrand.New(mathrand.NewPCG(1, 9)) //nolint:gosec // G404: a test's draw
	var rows []string
	for at := v.Start; at < until; at += trialBlock {
		arm := v.arm(at)
		for i := range perBlock + draw.IntN(3) {
			box, key, status, took, tokens := []string{"box-bad", "box-good"}[i%2], []string{"busy", "busy", "calm"}[i%3], 200, 4000, "100"
			if draw.Float64() >= answered[arm] {
				status, took, tokens = 499, 12_000, "NULL"
			}
			rows = append(rows, fmt.Sprintf("('r%d',%d,%q,%q,%q,%d,%d,500,%d,%s,0,'chat',%q)", len(rows), at+int64(i), box, key, healthModel, 500+took, status, 500+took, tokens, arm))
		}
	}
	for some := range slices.Chunk(rows, 400) {
		p.exec(`INSERT INTO usage(id,ts,box,key_id,model,duration_ms,status,queue_ms,last_byte_ms,completion_tokens,box_fault,work,arm) VALUES ` +
			strings.ReplaceAll(strings.Join(some, ","), `"`, `'`))
	}
}

func wantLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !regexp.MustCompile(`(?m)^` + l + `$`).MatchString(out) {
			t.Errorf("the report lacks a line matching %q:\n%s", l, out)
		}
	}
}

// TestTrialReport (#282): the report finds a planted difference and names B's pass, finds none in equal
// arms, counts wrong marks, and refuses until the last calls of a test have ended.
func TestTrialReport(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	run := func(kind string, days int64, perBlock int, a, b float64) *poolTrial {
		p.exec(`DELETE FROM usage`)
		v := p.putTrial(kind, days)
		p.plant(v, v.End, perBlock, map[string]float64{armA: a, armB: b})
		p.clock.set(time.Unix(v.End, 0).Add(trialSettle))
		return v
	}
	run(trialAB, 2, 7, 0.7, 0.9)
	out := p.mustAdmin("pool-trial", "report")
	wantLines(t, out,
		`MEASURE +A +B +B MINUS A +95% RANGE`,
		`calls answered +(6\d|7\d)\.\d% +(8|9)\d\.\d% +\+(1|2)\d\.\d points +\+1\d\.\d to \+2\d\.\d`,
		`worth per call .*`, `wasted s per call +\d\.\d+ +\d\.\d+ +-\d\.\d+ +-\d\.\d+ to -\d\.\d+`,
		`1\. .*: yes`, `2\. .*: yes`, `3\. .*: yes`, `4\. .*: yes`, `B passes.*`,
		`BOX +MODEL +A CALLS +A GAVE UP +A BOX S +A S A CALL +B CALLS +B GAVE UP +B BOX S +B S A CALL`,
		`box-bad +qwen3:8b +\d+ +\d+ +\d+ +\d+\.\d+ +\d+ +\d+ +\d+ +\d+\.\d+`,
		`MODEL +A SHARE +A TOKENS +B SHARE +B TOKENS`, `qwen3:8b +100\.0% +100 +100\.0% +100`,
		`rows whose label differs from the plan: 0`, `answered, without the key that helps B most +.*`)
	if strings.Contains(out, "busy") && strings.Contains(out, "calm") {
		t.Errorf("the report names a key:\n%s", out)
	}

	counted := func(out string) (n int) {
		t.Helper()
		var a, b int
		if _, err := fmt.Sscanf(out[strings.Index(out, "Counted: "):], "Counted: %d calls in A and %d in B", &a, &b); err != nil {
			t.Fatal(err)
		}
		return a + b
	}
	all := counted(out)
	p.exec(`UPDATE usage SET arm=CASE arm WHEN 'a' THEN 'b' ELSE 'a' END WHERE id IN ('r7','r8','r9')`)
	out = p.mustAdmin("pool-trial", "report")
	if n := counted(out); n != all-3 {
		t.Errorf("with three wrong labels the report counts %d calls, want %d: all but those", n, all-3)
	}
	wantLines(t, out, `rows whose label differs from the plan: 3`, `More than 1 row in 1000 .*no verdict.*`)
	if strings.Contains(out, "B passes") {
		t.Errorf("with wrong labels the report still gives a verdict:\n%s", out)
	}

	run(trialAB, 2, 5, 0.8, 0.8)
	wantLines(t, p.mustAdmin("pool-trial", "report"), `1\. .*: no`, `B does not pass.*`)

	run(trialAA, 3, 5, 0.8, 0.8)
	wantLines(t, p.mustAdmin("pool-trial", "report"), `calls answered .*`, `The three differences lie in their ranges.*`, `The spread .* points over 3 days, which makes about \d\.\d over 14\. .*`)
	run(trialAA, 3, 5, 0.7, 0.9)
	wantLines(t, p.mustAdmin("pool-trial", "report"), `Outside its range: calls answered.*`)

	run(trialAB, 1, 1, 0.7, 0.9)
	p.exec(`DELETE FROM usage WHERE rowid % 2`)
	out = p.mustAdmin("pool-trial", "report")
	wantLines(t, out, `Too little data.*`)
	if strings.Contains(out, "passes") {
		t.Errorf("on too little data the report gives a verdict:\n%s", out)
	}

	v := run(trialAB, 2, 5, 0.7, 0.9)
	for _, at := range []time.Time{time.Unix(v.End, 0).Add(-time.Hour), time.Unix(v.End, 0).Add(trialSettle - time.Second)} {
		p.clock.set(at)
		if out, err := p.admin("pool-trial", "report"); err == nil || !strings.Contains(err.Error(), "report waits") {
			t.Errorf("at %v report gives %q, %v; want a refusal", at, out, err)
		}
	}
	p.clock.set(time.Unix(v.Start, 0).Add(30 * time.Hour))
	out = p.mustAdmin("pool-trial", "status")
	wantLines(t, out, `.*day 1\.2 of 2.*`, `Counted so far: \d+ calls in A, \d+ in B\.`)
	for _, s := range []string{"%", "answered", "passes"} {
		if strings.Contains(out, s) {
			t.Errorf("status during a test tells how it stands (%q):\n%s", s, out)
		}
	}
	p.mustAdmin("pool-trial", "stop")
	p.clock.set(p.clock.Now().Add(trialSettle))
	out = p.mustAdmin("pool-trial", "report")
	wantLines(t, out, `The test ended early.*no verdict.*`)
	if strings.Contains(out, "B passes") {
		t.Errorf("a test stopped early gets a verdict:\n%s", out)
	}
}

// TestTrialRail (#282): at a block's end the gateway stops a test whose arm b answers clearly fewer
// calls. It leaves equal arms alone, and a loss too young to judge.
func TestTrialRail(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	for _, tc := range []struct {
		name  string
		hours int64
		calls int // in each block
		b     float64
		stops bool
	}{{"a loss of 30 points", 24, 9, 0.5, true}, {"equal arms", 24, 9, 0.8, false}, {"a gain", 24, 9, 0.95, false},
		{"a loss in 18 pairs", 6, 30, 0.5, false}, {"a loss in 250 calls an arm", 24, 2, 0.5, false}} {
		p.exec(`DELETE FROM usage`)
		v := p.putTrial(trialAB, 14)
		until := v.Start + tc.hours*3600
		p.plant(v, until, tc.calls, map[string]float64{armA: 0.8, armB: tc.b})
		p.clock.set(time.Unix(until, 0))
		p.readScores()
		now := p.trial()
		if stopped := now.Stopped != 0; stopped != tc.stops || now.Rail != tc.stops {
			t.Errorf("%s: the setting holds %+v, want a stop: %v", tc.name, now, tc.stops)
		}
		if !tc.stops {
			continue
		}
		p.readScores()
		if arm := p.gw.trialArm(proto.CapChat, unifiedModelAuto, p.clock.Now()); arm != (poolArm{}) {
			t.Errorf("after the rail a call has arm %+v", arm)
		}
		if out := p.mustAdmin("pool-trial", "status"); !strings.Contains(out, "The safety stop ended it") {
			t.Errorf("status after the rail says %q", out)
		}
	}

	// It looks once in a block, and leaves a test alone that another writer has changed since.
	p.exec(`DELETE FROM usage`)
	v := p.putTrial(trialAB, 14)
	until := v.Start + 24*3600
	p.clock.set(time.Unix(until, 0))
	p.readScores()
	p.plant(v, until, 9, map[string]float64{armA: 0.8, armB: 0.5})
	p.readScores()
	if p.trial().Stopped != 0 {
		t.Error("the rail looked twice in one block")
	}
	stale := *v
	if err := p.gw.stopHarm(t.Context(), &stale, time.Unix(until, 0)); err != nil || p.trial().Stopped == 0 {
		t.Fatalf("the rail leaves a planted loss running: %v", err)
	}
	p.putTrial(trialAA, 3)
	if err := p.gw.stopHarm(t.Context(), &stale, time.Unix(until, 0)); err != nil || p.trial().Stopped != 0 {
		t.Errorf("the rail of an earlier test stopped a new one: %v", err)
	}
}

// TestTrialCommands (#282): start refuses while a test runs, an A/B before an A/A has run to its end, and
// wrong words. Without a test, stop, status and report say so.
func TestTrialCommands(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	for _, args := range []string{"", "go", "start", "start aa", "start xx 3", "start aa 0", "start aa 61", "start aa x", "start aa 3 4", "status now", "report now"} {
		p.wantAdminError("pool-trial takes", append([]string{"pool-trial"}, strings.Fields(args)...)...)
	}
	p.wantAdminError("no test", "pool-trial", "stop")
	p.wantAdminError("no test", "pool-trial", "report")
	if out := p.mustAdmin("pool-trial", "status"); !strings.Contains(out, "no test") {
		t.Errorf("status with no test says %q", out)
	}
	p.wantAdminError("A against A", "pool-trial", "start", "ab", "14")
	p.mustAdmin("health-order", "off")
	p.wantAdminError("health-order", "pool-trial", "start", "aa", "3")
	p.mustAdmin("health-order", "on")

	out := p.mustAdmin("pool-trial", "start", "aa", "3")
	v := p.trial()
	if lead := v.Start - p.clock.Now().Unix(); v.Start%trialPair != 0 || lead < trialLead || lead >= trialLead+trialPair || v.End != v.Start+3*86400 {
		t.Errorf("the test runs from %d to %d, %d s from now", v.Start, v.End, lead)
	}
	if strings.Contains(out, v.Seed) {
		t.Error("start prints the seed")
	}
	p.wantAdminError("runs until", "pool-trial", "start", "aa", "3")
	p.mustAdmin("pool-trial", "stop")
	p.wantAdminError("no test", "pool-trial", "stop")
	p.wantAdminError("A against A", "pool-trial", "start", "ab", "14") // it was stopped before its end
	p.wantAdminError("before it began", "pool-trial", "report")
	if out := p.mustAdmin("pool-trial", "status"); !strings.Contains(out, "stopped before it began") {
		t.Errorf("status of a test stopped early on says %q", out)
	}

	p.mustAdmin("pool-trial", "start", "aa", "3")
	if w := p.trial(); w.Seed == v.Seed {
		t.Error("two tests share a seed")
	}
	v = p.trial()
	p.plantEach(v, v.End, 6, func(string, int) (string, int) { return "k1", 200 })
	p.clock.set(time.Unix(v.End, 0).Add(trialSettle))
	p.mustAdmin("pool-trial", "start", "ab", "14")
	p.mustAdmin("pool-trial", "stop")
	p.mustAdmin("pool-trial", "start", "ab", "14") // the A/A before it still stands
	if !strings.Contains(AdminUsage, "\n  pool-trial start aa|ab DAYS\n") {
		t.Error("the usage lacks pool-trial")
	}
	p.exec(`UPDATE settings SET value='{' WHERE name='pool_trial'`)
	p.readScores() // a setting nobody can read is no test, and the scores go on
	if arm := p.gw.trialArm(proto.CapChat, unifiedModelAuto, p.clock.Now()); arm != (poolArm{}) {
		t.Errorf("with a broken setting a call has arm %+v", arm)
	}
}
