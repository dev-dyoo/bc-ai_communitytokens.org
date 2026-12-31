package gateway

import (
	"fmt"
	"math"
	mathrand "math/rand/v2"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

const scoreT0 = int64(1_800_000_000_000) // Unix ms

// served is a chat of tokens answer tokens served in secs seconds; tokens under 0 is no count.
func served(secs float64, tokens int) store.PerfCall {
	c := store.PerfCall{Model: healthModel, Outcome: store.OutcomeServed, SpentMS: int(secs * 1000), EndMS: scoreT0}
	if tokens >= 0 {
		c.Tokens = &tokens
	}
	return c
}

func media(kind, unit string, qty, secs float64) store.PerfCall {
	return store.PerfCall{Model: "m", Outcome: store.OutcomeServed, SpentMS: int(secs * 1000), EndMS: scoreT0, MediaKind: kind, MediaUnit: unit, MediaQty: &qty}
}

// scored is the score of kind work after n calls like each of cs.
func scored(kind string, n int, cs ...store.PerfCall) float64 {
	var r scoreRecord
	for _, c := range cs {
		for range n {
			r.add(c)
		}
	}
	return r.scoreOf(kind, time.UnixMilli(scoreT0)).value(0)
}

// TestScore (#408): what each kind of call does to a score. A new box holds 45. A box that takes 10 s
// for a standard answer keeps that time whatever its answers' length. A long wait costs far more than
// a failure's flat cost, and a served call with no token count adds no time.
func TestScore(t *testing.T) {
	t.Parallel()
	left := func(secs float64) store.PerfCall {
		return store.PerfCall{Model: healthModel, Outcome: store.OutcomeAbandoned, SpentMS: int(secs * 1000), EndMS: scoreT0}
	}
	older := left(180)
	older.Outcome = store.OutcomeCancel
	olderImage := older
	olderImage.Model = "flux"
	failure := store.PerfCall{Model: healthModel, Outcome: store.OutcomeFault, SpentMS: 100, EndMS: scoreT0}
	r := func(served, failed float64) float64 { return 100 * (4.5 + served) / (5 + served + failed) }
	for _, tc := range []struct {
		name string
		got  float64
		want float64
	}{
		{"a new box", scored(proto.CapChat, 0), 45},
		{"one short answer at the usual pace", scored(proto.CapChat, 1, served(10*180.0/450, 30)), r(1, 0) * 10 / 20},
		{"one long answer at the usual pace", scored(proto.CapChat, 1, served(10*2150.0/450, 2000)), r(1, 0) * 10 / 20},
		{"a fast answer", scored(proto.CapChat, 1, served(1, 300)), r(1, 0) * 10 / (10 + 51.0/6)},
		{"no token count", scored(proto.CapChat, 1, served(500, -1)), r(1, 0) * 10 / 20},
		{"a failure, however quick", scored(proto.CapChat, 1, failure), r(0, 1) * 10 / 20},
		{"a chat left after 180 s", scored(proto.CapChat, 1, left(180)), 90 * 10 / (10 + 230.0/5)},
		{"an older cancel after 180 s", scored(proto.CapChat, 1, older), 90 * 10 / (10 + 230.0/5)},
		{"an older cancel of an image", scored(proto.CapImages, 1, olderImage), 45},
		{"an image in 60 s", scored(proto.CapImages, 1, media(store.MediaKindImage, store.MediaUnitImage, 1, 60)), r(1, 0) / 2},
		{"two images in 60 s", scored(proto.CapImages, 1, media(store.MediaKindImage, store.MediaUnitImage, 2, 60)), r(1, 0) * 60 / (60 + 360.0/7)},
		{"600 characters in 6 s", scored(proto.CapSpeech, 1, media(store.MediaKindSpeech, store.MediaUnitCharacter, 600, 6)), r(1, 0) / 2},
		{"40 s of speech in 6 s", scored(proto.CapSpeech, 1, media(store.MediaKindSpeech, store.MediaUnitSecond, 40, 6)), r(1, 0) / 2},
		{"a 10 s clip in 5 s", scored(proto.CapTranscriptions, 1, media(store.MediaKindTranscription, store.MediaUnitSecond, 10, 5)), r(1, 0) / 2},
		{"a video, whatever its time", scored(proto.CapVideos, 1, media(store.MediaKindVideo, store.MediaUnitVideo, 1, 900)), r(1, 0) / 2},
	} {
		if math.Abs(tc.got-tc.want) > 0.01 {
			t.Errorf("%s: score %.2f, want %.2f", tc.name, tc.got, tc.want)
		}
	}
	if short, long := scored(proto.CapChat, 40, served(20*180.0/450, 30)), scored(proto.CapChat, 40, served(20*2150.0/450, 2000)); math.Abs(short-long) > 4 { // short ones carry less evidence, so the start weighs more
		t.Errorf("at 20 s a standard answer, short answers score %.1f and long ones %.1f, want them within 4", short, long)
	}

	// Evidence halves in two days, and each later call leaves 49 parts in 50 of it. A call that ended
	// before one already counted weighs what it would have weighed in order.
	var fading scoreRecord
	fading.add(failure)
	if got := fading.scoreOf(proto.CapChat, time.UnixMilli(scoreT0).Add(48*time.Hour)).reliability; math.Abs(got-4.5/5.5) > 1e-9 {
		t.Errorf("two days after a failure the share answered is %.4f, want %.4f", got, 4.5/5.5)
	}
	next := served(10, 300)
	next.EndMS += (48 * time.Hour).Milliseconds()
	fading.add(next)
	if want := 0.5 * 49 / 50; math.Abs(fading.bad-want) > 1e-9 || math.Abs(fading.good-1) > 1e-9 {
		t.Errorf("two days and one call later the failure weighs %.4f, want %.4f", fading.bad, want)
	}
	fading.add(failure)
	if want := 0.5*49/50*49/50 + 0.5; math.Abs(fading.bad-want) > 1e-9 {
		t.Errorf("with a second failure of the first one's time they weigh %.4f, want %.4f", fading.bad, want)
	}
	// A box with one call running for each of its slots answers in twice the time.
	if got, want := newScore(proto.CapChat).value(1), 90.0*10/30; math.Abs(got-want) > 0.01 {
		t.Errorf("a new box's loaded score is %.2f, want %.2f", got, want)
	}
}

// TestSizePart (#408): a chat model's size counts in "auto", read from the card, then from the name,
// then from the model catalog under the exact name it lists.
func TestSizePart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		parameters, name string
		want             float64
	}{
		{"9.0B", "qwen3.5:9b-q4_K_M", 72}, {"56.8B", "qwen4:35b-a3b", 90}, {"999.89M", "gemma3:1b", 39}, {"", "gemma3:1b", 39},
		{"", "gemma-4-e4b-it", 59.8}, {"", "qwen4-35b-a3b", 90}, {"", "qwen2.5:7b", 68.2}, {"", "mixtral-8x7b-instruct", 90}, {"", "gemma3:270m", 19.4},
		{"", "tiny-0.01b", 10}, {"", "Warden", 70}, {"", "meta/muse-glimmer-1.5", 89.8}, {"", "Muse-Glimmer-1.5:latest", 89.8},
		{"", "muse-glimmer-1.5-mini", 70}, {"", "my-muse-glimmer-1.5", 70}, {"", "flux-1-schnell", 70}, {"2.0B", "meta/muse-glimmer-1.5", 49.4}, {"8x7B", "house", 70}, {"", "phi-4-4bit", 70},
	} {
		if got := sizePart(proto.Model{Name: tc.name, Parameters: tc.parameters}); math.Abs(got-tc.want) > 0.1 {
			t.Errorf("sizePart(%q, %q) = %.1f, want %.1f", tc.parameters, tc.name, got, tc.want)
		}
	}
}

// poolOf is a candidate for each score, on an idle two-slot box named for it.
func poolOf(book *scoreBook, model string, reliabilities ...float64) []unifiedCandidate {
	var out []unifiedCandidate
	for i, r := range reliabilities {
		box := fmt.Sprintf("box-%d", i)
		book.scores[workKey{boxModel{box, model}, proto.CapChat}] = boxScore{kind: proto.CapChat, reliability: r, standard: 10, served: true}
		out = append(out, unifiedCandidate{box: box, model: model, snap: boxSnapshot{name: box, slots: 2, models: []proto.Model{{Name: model}}}})
	}
	return out
}

// firsts is how often each box comes first in n orders, in percent.
func (e *gwEnv) firsts(n int, cands []unifiedCandidate, model string) map[string]float64 {
	out := map[string]float64{}
	for range n {
		healthy, _ := e.gw.orderPool(cands, proto.CapChat, model, false, false)
		out[healthy[0].box] += 100 / float64(n)
	}
	return out
}

// TestDrawShares (#408): over many calls each free box comes first as often as its score cubed says.
// One whose weight is under 1% of the best takes no part, and naming a model leaves its size out.
func TestDrawShares(t *testing.T) {
	t.Parallel()
	seeded := mathrand.New(mathrand.NewPCG(1, 2)) //nolint:gosec // G404: a test's draw
	e := newGatewayEnv(t, newFakeClock(), quietHub, func(g *Gateway) { g.random = seeded.Float64 })
	book := &scoreBook{scores: map[workKey]boxScore{}}
	e.gw.performance.book.Store(book)
	cands := poolOf(book, "m:7b", 1, 0.8, 0.6, 0.4, 0.02)
	sum := 1 + 0.512 + 0.216 + 0.064
	got := e.firsts(20_000, cands, "m:7b")
	for i, weight := range []float64{1, 0.512, 0.216, 0.064, 0} {
		box := fmt.Sprintf("box-%d", i)
		if want := 100 * weight / sum; math.Abs(got[box]-want) > 1 || (got[box] == 0) != (weight == 0) {
			t.Errorf("%s came first %.1f%% of the time, want %.1f%%", box, got[box], want)
		}
	}

	small, large := poolOf(book, "small:1b", 1)[0], poolOf(book, "large:30b", 1)[0]
	large.box = "box-large"
	book.scores[workKey{boxModel{"box-large", "large:30b"}, proto.CapChat}] = book.scores[workKey{boxModel{"box-0", "large:30b"}, proto.CapChat}]
	pair := []unifiedCandidate{small, large}
	const part = 39.0 / 90 // the 1b model's size part
	want := 100 / (1 + part*part*part)
	if got := e.firsts(5000, pair, unifiedModelAuto)["box-large"]; math.Abs(got-want) > 2 {
		t.Errorf("for auto the 30b model came first %.1f%% of the time, want %.1f%%", got, want)
	}
	if got := e.firsts(5000, pair, "named")["box-large"]; math.Abs(got-50) > 3 {
		t.Errorf("with the model named the 30b one came first %.1f%% of the time, want 50%%", got)
	}
}

// TestSmallModelStaysInTheDraw (#408): a box falls out of the draw for how it does, and never for its
// model's size. A new box with a very small model beside a fast one with a large model still comes
// first now and then, so it can earn its place; one that did badly does not.
func TestSmallModelStaysInTheDraw(t *testing.T) {
	t.Parallel()
	seeded := mathrand.New(mathrand.NewPCG(3, 4)) //nolint:gosec // G404: a test's draw
	e := newGatewayEnv(t, newFakeClock(), quietHub, func(g *Gateway) { g.random = seeded.Float64 })
	book := &scoreBook{scores: map[workKey]boxScore{}}
	e.gw.performance.book.Store(book)
	large := poolOf(book, "large:35b", 1)[0]
	large.box = "box-large"
	book.scores[workKey{boxModel{"box-large", "large:35b"}, proto.CapChat}] = boxScore{kind: proto.CapChat, reliability: 1, standard: 2}
	small := poolOf(book, "small:0.5b", 1)[0]
	small.box = "box-small" // no record: the starting score
	if got := e.firsts(20_000, []unifiedCandidate{large, small}, unifiedModelAuto)["box-small"]; got == 0 || got > 2 {
		t.Errorf("a new box with a 0.5b model came first %.2f%% of the time, want a small share", got)
	}
	book.scores[workKey{boxModel{"box-small", "small:0.5b"}, proto.CapChat}] = boxScore{kind: proto.CapChat, reliability: 0.5, standard: 300}
	if got := e.firsts(5000, []unifiedCandidate{large, small}, unifiedModelAuto)["box-small"]; got != 0 {
		t.Errorf("a box that hangs came first %.2f%% of the time beside a good free one", got)
	}
}

// TestPoolOrderNeedsNoStore (#408): the pool orders its boxes from the copy it holds. It works with
// the store closed, and before the first read, when every box holds the starting score. A free
// one-slot box with a better score leads an idle two-slot one, and a full box follows the free ones.
func TestPoolOrderNeedsNoStore(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	book := &scoreBook{scores: map[workKey]boxScore{}}
	cands := poolOf(book, "m", 0.5, 0.9, 1)
	cands[1].snap.slots = 1
	cands[2].snap.running = 2
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	order := func() string {
		healthy, _ := e.gw.orderPool(cands, proto.CapChat, "m", false, false)
		var out []string
		for _, c := range healthy {
			out = append(out, c.box)
		}
		return strings.Join(out, " ")
	}
	if got := order(); got != "box-0 box-1 box-2" {
		t.Errorf("before the first read the order is %q, want the free boxes ahead of the full one", got)
	}
	e.gw.performance.book.Store(book)
	if got := order(); got != "box-1 box-0 box-2" {
		t.Errorf("the order is %q, want box-1, the better free box, first and the full one last", got)
	}
}

// TestLedgerReadOnceOrOften (#408): the sums behind the scores come out the same when the ledger is
// read call by call or all at once, with covered failures, a reset by a second process and a name's
// next holder among its rows.
func TestLedgerReadOnceOrOften(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	second, err := store.Open(t.Context(), p.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	covered := func() {
		if err := p.st.RecordRelayFailure(t.Context(), p.clock.Now(), "box-bad", healthModel, proto.CapChat); err != nil {
			t.Fatal(err)
		}
	}
	var often perfLedger
	read := func(l *perfLedger) {
		t.Helper()
		if err := l.read(t.Context(), p.st, p.clock.Now()); err != nil {
			t.Fatal(err)
		}
		boxes, err := p.st.ListBoxes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		l.book(boxes, false, p.clock.Now())
	}
	for i, step := range []func(){
		func() { p.seed(3, answered(4, 200)); covered() },
		func() { covered(); p.seed(2, abandoned()) },
		func() {
			if err := second.ResetBoxHealth(t.Context(), "box-bad", p.clock.Now()); err != nil {
				t.Fatal(err)
			}
		},
		func() { p.seed(1, fault(502, true)); covered(); p.seed(4, answered(9, 700)) },
		func() { p.seed(1, abandoned()); covered(); covered(); p.seed(1, answered(2, 30)) },
	} {
		p.clock.set(p.clock.Now().Add(7 * time.Minute))
		step()
		read(&often)
		var once perfLedger
		read(&once)
		k := workKey{boxModel{"box-bad", healthModel}, proto.CapChat}
		if a, b := often.models[k], once.models[k]; !reflect.DeepEqual(a, b) {
			t.Errorf("after step %d\n read often %+v\n read once  %+v", i, a, b)
		}
	}
	if r := often.models[workKey{boxModel{"box-bad", healthModel}, proto.CapChat}].record; r.served != 5 || r.failed != 4 || r.abandoned != 1 {
		t.Errorf("since the reset: %d served, %d failed, %d abandoned; want 5, 4 and 1", r.served, r.failed, r.abandoned)
	}
}

// TestShortCancelsLeaveTheScore (#408, ADR 0055): a quorum ends its slower boxes' calls about 10 s
// in. Those say nothing about a box, and its score stays.
func TestShortCancelsLeaveTheScore(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	p.seed(5, answered(12, 300))
	p.readScores()
	before := p.gw.performance.book.Load().of("box-bad", healthModel, proto.CapChat)
	u := fault(499, false)
	u.DurationMS = 10_000
	p.seed(20, u)
	p.readScores()
	if after := p.gw.performance.book.Load().of("box-bad", healthModel, proto.CapChat); after != before {
		t.Errorf("after 20 short cancels the score is %+v, want %+v", after, before)
	}
}

// TestAbandonedWaitRunsFromTheSlot (#408): the row of an abandoned chat holds when its slot came, so
// its time in the queue is not charged to the box.
func TestAbandonedWaitRunsFromTheSlot(t *testing.T) {
	t.Parallel()
	p, a := oneBox(t)
	p.call(pathChatCompletions, chatBody(healthModel, "q", true))
	held := a.nextReq()
	second := p.call(pathChatCompletions, chatBody(healthModel, "q", true))
	waitFor(t, "the second call to queue", func() bool { return p.hub.Queue("box-one") == 1 })
	p.clock.set(p.clock.Now().Add(80 * time.Second))
	a.answer(held.ID, "Hi")
	waitSent(t, p.gwEnv, "box-one", a.nextReq().ID)
	p.clock.set(p.clock.Now().Add(20 * time.Second))
	second.leave()
	waitRows(t, p.gwEnv, 2)
	if n := p.rows("usage WHERE abandoned=1 AND queue_ms=80000 AND duration_ms=100000 AND streamed IS NULL"); n != 1 {
		t.Errorf("%d abandoned rows hold the slot's time, want 1", n)
	}
	p.readScores()
	if r := p.gw.performance.ledger.models[workKey{boxModel{"box-one", healthModel}, proto.CapChat}].record; r.waited != 20 {
		t.Errorf("the box is charged %.0f s, want 20", r.waited)
	}
}

// refusing answers every call with status and a body that names box.
func refusing(box string, status int) healthAnswer {
	return func(a *fakeAgent, f proto.Frame) int {
		a.send(proto.Frame{T: "head", ID: f.ID, Status: status, Header: map[string]string{"Content-Type": "application/json"}},
			proto.Frame{T: "body", ID: f.ID, Body: []byte(`{"error":{"message":"` + box + ` refuses"}}`)}, proto.Frame{T: "end", ID: f.ID})
		return 0
	}
}

// TestRefusalOfABoxThatNeverServed (#408): a 400 from a box and model that has never served goes on
// to the next box. When that one answers, the 400 was the first box's failure. When every box
// refuses the caller gets a 400 of its own request, also when the last box fails in another way, and
// it blames no box. A box that has served answers its 400 itself.
func TestRefusalOfABoxThatNeverServed(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t)
	p.gw.random = func() float64 { return 0.5 } // equal boxes by name: box-bad first
	ok := healthAnswer(func(*fakeAgent, proto.Frame) int { return http.StatusOK })
	for _, tc := range []struct {
		name   string
		good   healthAnswer
		served bool // box-bad has served before
		status int
		body   string
		rows   []string
	}{
		{"the next box answers", ok, false, 200, "ok", []string{"box-bad 400 true", "box-good 200 false"}},
		{"every box refuses", refusing("box-good", 400), false, 400, "box-good refuses", []string{"box-bad 400 false", "box-good 400 false"}},
		{"the next box fails", refusing("box-good", 502), false, 400, "box-bad refuses", []string{"box-good 502 true", "box-bad 400 false"}},
		{"the box has served", ok, true, 400, "box-bad refuses", []string{"box-bad 200 false", "box-bad 400 false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.fresh(t)
			p.bad.Store(refusing("box-bad", 400))
			p.good.Store(tc.good)
			if tc.served {
				p.seed(1, answered(10, 300))
			}
			p.readScores()
			r := p.post(t.Context(), "", pathChatCompletions, healthModel)
			if r.status != tc.status || !strings.Contains(string(r.body), tc.body) {
				t.Errorf("the caller got %d %s, want %d with %q", r.status, r.body, tc.status, tc.body)
			}
			got := p.faultRows()
			slices.Sort(got)
			slices.Sort(tc.rows)
			if !slices.Equal(got, tc.rows) {
				t.Errorf("rows %q, want %q", got, tc.rows)
			}
			p.clock.set(p.clock.Now().Add(time.Minute)) // past any cooldown
		})
	}
}

// TestImageCallMovesOnFromABusyBox (#408): with the better image box busy, an image call goes to the
// free one at once and joins no queue.
func TestImageCallMovesOnFromABusyBox(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t, func(c *proto.Card) { c.Slots = 1 })
	bad := fault(502, true)
	bad.Model = "flux"
	p.seed(6, bad)
	p.readScores()
	entered, gate := make(chan struct{}, 1), make(chan struct{})
	p.good.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { entered <- struct{}{}; <-gate; return 200 }))
	var wg sync.WaitGroup
	wg.Go(func() { p.post(t.Context(), "", pathImagesGenerations, "flux") })
	<-entered
	if got := p.post(t.Context(), "", pathImagesGenerations, "flux").want(t, 200).hdr.Get("X-CT-Box"); got != "box-bad" {
		t.Errorf("with box-good busy the call went to %q, want box-bad", got)
	}
	close(gate)
	wg.Wait()
}

// TestQueueTimeoutIsNoFailure (#408): a call that waits out a busy box's queue leaves the box in the
// pool, with no rest.
func TestQueueTimeoutIsNoFailure(t *testing.T) {
	t.Parallel()
	p := newHealthPool(t, func(c *proto.Card) { c.Slots = 1 })
	p.mustAdmin("box-off", "box-good")
	entered, gate := make(chan struct{}, 1), make(chan struct{})
	p.bad.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { entered <- struct{}{}; <-gate; return 200 }))
	var wg sync.WaitGroup
	wg.Go(func() { p.post(t.Context(), "", pathChatCompletions, healthModel) })
	<-entered
	got := make(chan int, 1)
	wg.Go(func() { got <- p.post(t.Context(), "", pathChatCompletions, healthModel).status })
	waitFor(t, "the second call to queue", func() bool { return p.hub.Queue("box-bad") == 1 })
	p.clock.Advance(p.hub.QueueWait)
	if status := <-got; status != http.StatusTooManyRequests {
		t.Errorf("the queued call ended with %d, want 429", status)
	}
	if p.gw.replicaHealth.inCooldown("box-bad", healthModel, proto.CapChat, false, p.clock.Now()) {
		t.Error("the busy box was put to rest")
	}
	close(gate)
	wg.Wait()
}

// TestBlankCard (#408): a card that lists no endpoint counts as chat when a model on it has a chat
// model's name. An image model on such a card leaves the pool's chat, by name too, and its box's own
// address still takes the call.
func TestBlankCard(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	for name, model := range map[string]string{"kk-macbook": "z-image-turbo", "athena": "qwen3.5:9b"} {
		card := unifiedCard("host-"+name, []string{model}, nil)
		en := e.enroll(name, card, "")
		serveFakeAgent(t, e.connectCard(name, en.token, true, &card), func(proto.Frame) (int, map[string]string, [][]byte) {
			return 200, map[string]string{"Content-Type": "application/json"}, [][]byte{[]byte(`{"choices":[{"message":{"content":"ok"}}]}`)}
		})
	}
	p := &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}
	p.post(t.Context(), "", pathChatCompletions, "z-image-turbo").want(t, http.StatusServiceUnavailable)
	p.post(t.Context(), "kk-macbook", pathChatCompletions, "z-image-turbo").want(t, 200)
	for _, model := range []string{"auto", "qwen3.5:9b"} {
		if got := p.post(t.Context(), "", pathChatCompletions, model).want(t, 200).hdr.Get("X-CT-Box"); got != "athena" {
			t.Errorf("a chat for %s went to %q, want athena", model, got)
		}
	}
	if list := string(e.do("GET", "/v1/models", nil, "Authorization", "Bearer "+p.key).want(t, 200).body); strings.Contains(list, "z-image-turbo") || !strings.Contains(list, "qwen3.5:9b") {
		t.Errorf("the pool's model list: %s", list)
	}
	e.readScores()
	if r := e.gw.performance.book.Load().models[workKey{boxModel{"kk-macbook", "z-image-turbo"}, proto.CapImages}]; r.outside != outsideBlank {
		t.Errorf("kk-macbook's model is %+v, want it outside the pool for its blank card", r)
	}
	if out := e.mustAdmin("box-health"); !strings.Contains(out, "outside the pool: the card lists no endpoint") {
		t.Errorf("box-health does not say why kk-macbook is outside the pool:\n%s", out)
	}
}

// TestPoolOrderRoute (#408): GET /api/pool/order gives a key the boxes and models for a kind of work
// in the pool's order, drawn as a call's is, with the pool's filters and with nothing of the scores
// behind it. It counts against the key's limits as a call does.
func TestPoolOrderRoute(t *testing.T) {
	t.Parallel()
	e := newPerfEnv(t)
	for _, name := range []string{"good", "bad", "resting", "off", "blank", "pic", "closed"} {
		card := unifiedCard("host-"+name, []string{"m:7b"}, []string{"chat"})
		switch name {
		case "blank":
			card = unifiedCard("host-"+name, []string{"z-image"}, nil)
		case "pic":
			card = unifiedCard("host-"+name, []string{"flux"}, []string{"images"})
		case "closed":
			card.VouchedOnly = true
		}
		en := e.enroll(name, card, "")
		e.keys[name] = en.ownerKey
		e.connectCard(name, en.token, true, &card)
	}
	e.mustAdmin("box-off", "off")
	bad := fault(502, true)
	bad.Model = "m:7b"
	e.rows("bad", 6, bad)
	e.readScores()
	e.gw.replicaHealth.recordFailure("resting", "m:7b", proto.CapChat, false, false, e.clock.Now())
	key := issueConsumerKey(t, e.gwEnv)
	get := func(query, key string) apiResp {
		t.Helper()
		return e.do("GET", "/api/pool/order"+query, nil, "Authorization", "Bearer "+key)
	}
	r := get("?kind=chat", key).want(t, 200)
	if got, want := strings.TrimSpace(string(r.body)), `{"kind":"chat","boxes":[{"box":"good","model":"m:7b"},{"box":"bad","model":"m:7b"},{"box":"resting","model":"m:7b"}]}`; got != want {
		t.Errorf("the order is\n %s\nwant\n %s", got, want)
	}
	if cc := r.hdr.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", cc)
	}
	if got := string(get("?kind=chat", e.keys["closed"]).want(t, 200).body); !strings.Contains(got, `"closed"`) {
		t.Errorf("the owner of a vouched-only box does not find it: %s", got)
	}
	if got := strings.TrimSpace(string(get("?kind=images", key).want(t, 200).body)); got != `{"kind":"images","boxes":[{"box":"pic","model":"flux"}]}` {
		t.Errorf("for images: %s", got)
	}
	if got := strings.TrimSpace(string(get("?kind=videos", key).want(t, 200).body)); got != `{"kind":"videos","boxes":[]}` {
		t.Errorf("with no box for it: %s", got)
	}
	get("?kind=poems", key).wantError(t, 400, "kind")
	get("", key).wantError(t, 400, "kind")
	get("?kind=chat", "ctk_unknown").wantError(t, 401, "invalid key")
	e.mustAdmin("rate-limit", "1", "1")
	e.clock.Advance(3 * time.Second) // past the limits' own cache
	get("?kind=chat", key).wantError(t, 429, "rate limit")
}
