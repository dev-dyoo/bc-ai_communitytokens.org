package gateway

import (
	"bytes"
	"context"
	"database/sql" //nolint:depguard // the fault column is read through a connection of its own, as the admin command's process does
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

const healthModel = "qwen3:8b"

// healthPool is a pool of two boxes that share healthModel, box-bad and box-good, on a fake clock.
// Each answers 200 unless its handler is set. Tests write the ledger rows that give box-bad its
// record.
type healthPool struct {
	*gwEnv
	key       string
	log       *logLines
	bad, good atomic.Value // func(a *fakeAgent, f proto.Frame) int: a status, or 0 when it sent its own frames
}

type healthAnswer func(a *fakeAgent, f proto.Frame) int

func newHealthPool(t *testing.T, opts ...func(*proto.Card)) *healthPool {
	t.Helper()
	p := &healthPool{log: &logLines{}}
	p.gwEnv = newGatewayEnv(t, newFakeClock(), quietHub, func(g *Gateway) { g.hub.logf, g.random = p.log.logf, takeTurns() })
	for name, h := range map[string]*atomic.Value{"box-bad": &p.bad, "box-good": &p.good} {
		h.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { return http.StatusOK }))
		card := unifiedCard("host-"+name, []string{healthModel, "flux"}, []string{"chat", "images"}, opts...)
		en := p.enroll(name, card, "")
		a := p.connectCard(name, en.token, true, &card)
		serveFakeAgent(t, a, func(f proto.Frame) (int, map[string]string, [][]byte) {
			fn, _ := h.Load().(healthAnswer)
			return fn(a, f), map[string]string{"Content-Type": "application/json"},
				[][]byte{[]byte(`{"choices":[{"message":{"content":"ok"}}]}`)}
		})
	}
	p.key = issueConsumerKey(t, p.gwEnv)
	return p
}

// takeTurns is a draw for two free boxes that gives equal ones the first place in turn, and a box
// whose score is 1.3 times the other's both times.
func takeTurns() func() float64 {
	var n atomic.Int64
	return func() float64 { return []float64{0.6, 0.4, 0.4, 0.6}[(n.Add(1)-1)%4] }
}

// readScores reads what is new in the ledger, as the background read does every scoreEvery.
func (e *gwEnv) readScores() {
	e.t.Helper()
	if err := e.gw.readScores(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

// post sends one call: to box's own host, or to the pool when box is "".
func (p *healthPool) post(ctx context.Context, box, path, model string) apiResp {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(
		[]byte(`{"model":"`+model+`","prompt":"hi","messages":[{"role":"user","content":"hi"}]}`)))
	r.Host = "gateway.communitytokens.org"
	if box != "" {
		r.Host = box + ".communitytokens.org"
	}
	r.Header.Set("Authorization", "Bearer "+p.key)
	return p.serve(r)
}

// seed writes n ledger rows for model on box-bad, as finished now.
func (p *healthPool) seed(n int, u store.Usage) {
	p.t.Helper()
	for range n {
		u.ID, u.KeyID, u.TS = newID(), "k1", p.clock.Now()
		if u.Box == "" {
			u.Box = "box-bad"
		}
		if u.Model == "" {
			u.Model = healthModel
		}
		if err := p.st.InsertUsage(p.t.Context(), u); err != nil {
			p.t.Fatal(err)
		}
	}
}

// fresh gives the subtest t the pool with no record: no ledger rows, no covered failures and no
// reading of them. One environment then serves a whole table of cases.
func (p *healthPool) fresh(t *testing.T) {
	t.Helper()
	parent := p.t
	p.t = t
	t.Cleanup(func() { p.t = parent })
	p.exec(`DELETE FROM usage; DELETE FROM relay_failures; UPDATE boxes SET health_since=0`)
	p.gw.performance.mu.Lock()
	p.gw.performance.ledger = perfLedger{}
	p.gw.performance.mu.Unlock()
	p.clock.set(p.clock.Now().Add(time.Second))
}

// word is the row of a served chat whose first answer word came ms after its slot.
func word(streamed bool, ms int) store.Usage {
	queue := 0
	return store.Usage{Status: 200, Hops: store.Hops{QueueMS: &queue, FirstContentMS: &ms, Streamed: &streamed}}
}

func fault(status int, isFault bool) store.Usage {
	return store.Usage{Status: status, BoxFault: &isFault}
}

// abandoned is the row of a chat its caller left after a long wait with no answer.
func abandoned() store.Usage {
	u := fault(499, false)
	u.Abandoned, u.DurationMS = true, 60_000
	return u
}

// answered is the row of a chat served in secs seconds with tokens answer tokens, in one body.
func answered(secs, tokens int) store.Usage {
	u := fault(200, false)
	u.DurationMS, u.CompletionTokens = secs*1000, &tokens
	return u
}

// turns reads the ledger, sends two pool calls one after the other, and names the boxes that
// answered. Two equal boxes get one each (takeTurns).
func (p *healthPool) turns(model, path string) string {
	p.t.Helper()
	p.readScores()
	var boxes []string
	for range 2 {
		boxes = append(boxes, p.post(p.t.Context(), "", path, model).want(p.t, 200).hdr.Get("X-CT-Box"))
	}
	slices.Sort(boxes)
	return strings.Join(boxes, " ")
}

const (
	normalTurns = "box-bad box-good"
	goesLast    = "box-good box-good"
)

// TestPoolOrderFollowsTheScore (#408): of two free boxes the one with the better record is drawn
// first. Failures, slow answers and long waits cost a box its turns, on that model alone. What says
// nothing about the box leaves them: the caller's own errors, 429 and short cancels.
func TestPoolOrderFollowsTheScore(t *testing.T) {
	image := func(secs int) store.Usage {
		one := 1.0
		u := fault(200, false)
		u.Model, u.MediaKind, u.MediaUnit, u.MediaQty, u.DurationMS = "flux", store.MediaKindImage, store.MediaUnitImage, &one, secs*1000
		return u
	}
	p := newHealthPool(t)
	for _, tc := range []struct {
		name  string
		seed  func(p *healthPool)
		model string // healthModel when ""
		want  string
	}{
		{"no record", func(*healthPool) {}, "", normalTurns},
		{"three failures", func(p *healthPool) { p.seed(3, fault(502, true)) }, "", goesLast},
		{"failures on another model", func(p *healthPool) { u := fault(502, true); u.Model = "flux"; p.seed(6, u) }, "", normalTurns},
		{"covered failures", func(p *healthPool) {
			for range 3 {
				if err := p.st.RecordRelayFailure(p.t.Context(), p.clock.Now(), "box-bad", healthModel, proto.CapChat); err != nil {
					p.t.Fatal(err)
				}
			}
		}, "", goesLast},
		{"caller errors, 429 and cancels", func(p *healthPool) {
			for _, status := range []int{400, 404, 413, 422, 429, 499} {
				p.seed(6, fault(status, false))
			}
		}, "", normalTurns},
		{"one chat abandoned after a minute", func(p *healthPool) { p.seed(1, abandoned()) }, "", goesLast},
		{"slow answers", func(p *healthPool) { p.seed(6, answered(40, 300)) }, "", goesLast},
		{"answers as fast as the start", func(p *healthPool) { p.seed(6, answered(10, 300)) }, "", normalTurns},
		{"slow images", func(p *healthPool) { p.seed(6, image(240)) }, "flux", goesLast},
		{"images at the usual pace", func(p *healthPool) { p.seed(6, image(60)) }, "flux", normalTurns},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.fresh(t)
			tc.seed(p)
			model, path := healthModel, pathChatCompletions
			if tc.model != "" {
				model, path = tc.model, pathImagesGenerations
			}
			if got := p.turns(model, path); got != tc.want {
				t.Errorf("two calls went to %q, want %q", got, tc.want)
			}
		})
	}
}

// TestHealthRecord (#391) runs the cases that leave both boxes online and switched on, on one pool.
func TestHealthRecord(t *testing.T) {
	p := newHealthPool(t)
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, p *healthPool)
	}{
		{"the box gets its turns back", boxGetsItsTurnsBack},
		{"health-order", healthOrderSwitch},
		{"box-health-reset", boxHealthReset},
		{"box-health", adminBoxHealthTable},
		{"public routes", boxHealthStaysOffPublicRoutes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.fresh(t)
			tc.run(t, p)
		})
	}
}

// TestUnhealthyBoxStillServes (#391): a box that goes last serves when it is the only one able to,
// and a call to its own host reaches it as before.
func TestUnhealthyBoxStillServes(t *testing.T) {
	p := newHealthPool(t)
	p.seed(6, fault(502, true))
	if got := p.turns(healthModel, pathChatCompletions); got != goesLast {
		t.Fatalf("two calls went to %q, want %q", got, goesLast)
	}
	p.post(t.Context(), "box-bad", pathChatCompletions, healthModel).want(t, 200)
	p.mustAdmin("box-off", "box-good")
	if got := p.post(t.Context(), "", pathChatCompletions, healthModel).want(t, 200).hdr.Get("X-CT-Box"); got != "box-bad" {
		t.Errorf("with box-good off the call went to %q, want box-bad", got)
	}
}

// TestIdleUnhealthyBoxTakesOverflow (#391): with every healthy box busy, a call goes to the idle
// box that goes last at once, and joins no queue.
func TestIdleUnhealthyBoxTakesOverflow(t *testing.T) {
	p := newHealthPool(t, func(c *proto.Card) { c.Slots = 1 })
	p.seed(6, fault(502, true))
	p.readScores()
	entered, gate := make(chan struct{}, 4), make(chan struct{})
	p.good.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { entered <- struct{}{}; <-gate; return 200 }))
	held := make(chan string, 1)
	go func() {
		held <- p.post(t.Context(), "", pathChatCompletions, healthModel).hdr.Get("X-CT-Box")
	}()
	select {
	case <-entered:
	case box := <-held:
		t.Fatalf("the first call went to %q, want box-good", box)
	case <-time.After(5 * time.Second):
		t.Fatal("box-good got no call")
	}
	for i := range 2 {
		if got := p.post(t.Context(), "", pathChatCompletions, healthModel).want(t, 200).hdr.Get("X-CT-Box"); got != "box-bad" {
			t.Errorf("call %d with box-good busy went to %q, want box-bad", i, got)
		}
	}
	close(gate)
	if box := <-held; box != "box-good" {
		t.Errorf("the held call was answered by %q, want box-good", box)
	}
}

// boxGetsItsTurnsBack (#408): a failure weighs half as much two days later, so a box that failed
// gets its turns back with no operator and no new call.
func boxGetsItsTurnsBack(t *testing.T, p *healthPool) {
	t.Helper()
	t0 := p.clock.Now()
	p.seed(6, fault(502, true))
	for _, tc := range []struct {
		after time.Duration
		want  string
	}{{0, goesLast}, {scoreHalfLife, goesLast}, {4 * scoreHalfLife, normalTurns}} {
		p.clock.set(t0.Add(tc.after))
		if got := p.turns(healthModel, pathChatCompletions); got != tc.want {
			t.Errorf("%v after the failures two calls went to %q, want %q", tc.after, got, tc.want)
		}
	}
}

// healthOrderSwitch (#391): admin health-order off orders the pool by load alone from the next read
// of the ledger, with no restart, and on puts the scores back.
func healthOrderSwitch(t *testing.T, p *healthPool) {
	t.Helper()
	p.seed(6, fault(502, true))
	step := func(when, want string) {
		t.Helper()
		if got := p.turns(healthModel, pathChatCompletions); got != want {
			t.Errorf("%s two calls went to %q, want %q", when, got, want)
		}
	}
	step("by default", goesLast)
	if out := p.mustAdmin("health-order", "off"); !strings.Contains(out, "off") {
		t.Errorf("health-order off printed %q", out)
	}
	step("after off", normalTurns)
	p.mustAdmin("health-order", "on")
	step("after on", goesLast)
	for _, args := range [][]string{{"health-order"}, {"health-order", "maybe"}} {
		if _, err := p.admin(args...); err == nil || !strings.Contains(err.Error(), "health-order") {
			t.Errorf("admin %v: %v, want a usage error", args, err)
		}
	}
}

// TestScoreReadFails (#408): when the ledger cannot be read, the pool keeps the scores it has, and
// the background read logs one line until a read succeeds.
func TestScoreReadFails(t *testing.T) {
	p := newHealthPool(t)
	p.seed(6, fault(502, true))
	if got := p.turns(healthModel, pathChatCompletions); got != goesLast {
		t.Fatalf("two calls went to %q, want %q", got, goesLast)
	}
	p.exec(`ALTER TABLE relay_failures RENAME TO gone`)
	lines := func() (n int) {
		p.log.mu.Lock()
		defer p.log.mu.Unlock()
		for _, l := range p.log.lines {
			if strings.Contains(l, "box scores") {
				n++
			}
		}
		return n
	}
	p.gw.StartScores(t.Context())
	waitFor(t, "the failed read's line", func() bool { return lines() == 1 })
	for range 2 {
		if got := p.post(t.Context(), "", pathChatCompletions, healthModel).want(t, 200).hdr.Get("X-CT-Box"); got != "box-good" {
			t.Errorf("with the read failing a call went to %q, want box-good", got)
		}
	}
	p.exec(`ALTER TABLE gone RENAME TO relay_failures`)
	was := p.gw.performance.book.Load()
	waitFor(t, "a read once the ledger is back", func() bool {
		p.clock.Advance(scoreEvery)
		return p.gw.performance.book.Load() != was
	})
	if n := lines(); n != 1 {
		t.Errorf("%d box scores lines logged, want 1", n)
	}
}

// faultRows lists the ledger's rows in the order written, as "box status fault".
func (e *gwEnv) faultRows() []string {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(e.t.Context(), `SELECT box, status, box_fault FROM usage ORDER BY rowid`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var box string
		var status int
		var f sql.NullBool
		if err := rows.Scan(&box, &status, &f); err != nil {
			e.t.Fatal(err)
		}
		v := "-"
		if f.Valid {
			v = fmt.Sprint(f.Bool)
		}
		out = append(out, fmt.Sprintf("%s %d %s", box, status, v))
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// TestCoveredRelayFailureCounts (#391): when a box fails a pool call before its answer and another
// box covers it, the ledger keeps one row, the covering box's, and the failure counts on the
// failing box's record. When the last box fails too, the row that ends the call is its record.
func TestCoveredRelayFailureCounts(t *testing.T) {
	p := newHealthPool(t)
	refuse := healthAnswer(func(a *fakeAgent, f proto.Frame) int {
		a.send(proto.Frame{T: "error", ID: f.ID, Err: "engine unavailable"})
		return 0
	})
	p.bad.Store(refuse)
	if got := p.turns(healthModel, pathChatCompletions); got != goesLast { // one of the two tried box-bad first
		t.Fatalf("two calls were answered by %q, want %q", got, goesLast)
	}
	if got, want := p.faultRows(), []string{"box-good 200 false", "box-good 200 false"}; !slices.Equal(got, want) {
		t.Errorf("ledger rows %q, want %q", got, want)
	}
	if n := p.rows("relay_failures"); n != 1 {
		t.Errorf("%d covered failures on record, want 1", n)
	}

	p.good.Store(refuse)
	p.clock.set(p.clock.Now().Add(replicaFailCooldown))
	p.post(t.Context(), "", pathChatCompletions, healthModel).want(t, http.StatusBadGateway)
	rows := p.faultRows()
	if len(rows) != 3 || !strings.HasSuffix(rows[2], " 502 true") {
		t.Errorf("ledger rows %q, want a third with 502 and a fault", rows)
	}
	if n := p.rows("relay_failures"); n != 2 {
		t.Errorf("%d covered failures on record, want 2: the first box's of each call", n)
	}
}

// TestLedgerNamesTheFault (#391): a row's box_fault says whether the call failed through the box,
// on the box's host and in the pool. An engine's 503 with Retry-After is a planned rest (#298), and
// a 404 or 405 counts for a model and an endpoint the box advertised together. A 415 never counts.
func TestLedgerNamesTheFault(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	card := unifiedCard("host", []string{healthModel, "flux"}, []string{"chat"})
	en := e.enroll("box-one", card, "")
	type answer struct {
		status int
		retry  string
	}
	next := make(chan answer, 1)
	a := e.connectCard("box-one", en.token, true, &card)
	serveFakeAgent(t, a, func(f proto.Frame) (int, map[string]string, [][]byte) {
		n := <-next
		if n.status == 0 {
			a.send(proto.Frame{T: "error", ID: f.ID, Err: "engine unavailable"})
		}
		return n.status, map[string]string{"Content-Type": "application/json", "Retry-After": n.retry}, [][]byte{[]byte(`{}`)}
	})
	p := &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}
	for _, route := range []string{"box", "pool"} {
		t.Run(route, func(t *testing.T) {
			p.fresh(t)
			var want []string
			for _, tc := range []struct {
				answer
				path, model string
				recorded    string
			}{
				{answer{200, ""}, pathChatCompletions, healthModel, "200 false"},
				{answer{500, ""}, pathChatCompletions, healthModel, "500 true"},
				{answer{503, ""}, pathChatCompletions, healthModel, "503 true"},
				{answer{503, "600"}, pathChatCompletions, healthModel, "503 false"},
				{answer{0, ""}, pathChatCompletions, healthModel, "502 true"},
				{answer{404, ""}, pathChatCompletions, healthModel, "404 true"},
				{answer{404, ""}, pathChatCompletions, "flux", "404 false"}, // an image model asked to chat
				{answer{405, ""}, pathChatCompletions, healthModel, "405 true"},
				{answer{415, ""}, pathChatCompletions, healthModel, "415 false"}, // an image the engine cannot read
				{answer{400, ""}, pathChatCompletions, healthModel, "400 false"},
				{answer{429, "30"}, pathChatCompletions, healthModel, "429 false"},
				{answer{404, ""}, pathImagesGenerations, healthModel, "404 false"}, // an endpoint the card leaves out
			} {
				box := "box-one"
				if route == "pool" {
					if tc.path == pathImagesGenerations {
						continue // the pool sends the box no call for an endpoint its card leaves out
					}
					box = ""
				}
				next <- tc.answer
				p.post(t.Context(), box, tc.path, tc.model)
				want = append(want, "box-one "+tc.recorded)
			}
			if got := e.faultRows(); !slices.Equal(got, want) {
				t.Errorf("rows\n got %q\nwant %q", got, want)
			}
		})
	}
}

// TestUndecodableAudioIsNoFault (#391): a Whisper server answers 415 for an audio file it cannot
// decode, which is the caller's file. A 404 for the endpoint its box advertised still counts.
func TestUndecodableAudioIsNoFault(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	card := unifiedCard("host", []string{"whisper-1"}, []string{"transcriptions"})
	en := e.enroll("box-one", card, "")
	var status atomic.Int32
	serveFakeAgent(t, e.connectCard("box-one", en.token, true, &card), func(proto.Frame) (int, map[string]string, [][]byte) {
		return int(status.Load()), map[string]string{"Content-Type": "application/json"}, [][]byte{[]byte(`{"detail":"Failed to decode audio"}`)}
	})
	key := issueConsumerKey(t, e)
	var want []string
	for _, tc := range []struct {
		status int32
		row    string
	}{{415, "box-one 415 false"}, {404, "box-one 404 true"}} {
		status.Store(tc.status)
		ct, body := multipartUpload(t, "whisper-1")
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, pathAudioTranscriptions, bytes.NewReader(body))
		r.Host = "box-one.communitytokens.org"
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", ct)
		e.serve(r).want(t, int(tc.status))
		want = append(want, tc.row)
	}
	if got := e.faultRows(); !slices.Equal(got, want) {
		t.Errorf("rows %q, want %q", got, want)
	}
}

// TestAutoFitComesBeforeHealth (#391): for "auto" on a media endpoint a box whose model fits goes
// ahead of one whose model does not, even when it goes last among the boxes that fit. The other
// box's 400 would reach the caller.
func TestAutoFitComesBeforeHealth(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	connect := func(name, model string, status int) {
		card := unifiedCard("host-"+name, []string{model}, []string{"chat", "images"})
		en := e.enroll(name, card, "")
		serveFakeAgent(t, e.connectCard(name, en.token, true, &card), func(proto.Frame) (int, map[string]string, [][]byte) {
			return status, map[string]string{"Content-Type": "application/json"}, [][]byte{[]byte(`{"data":[{"b64_json":"AA=="}]}`)}
		})
	}
	connect("box-bad", "flux", 200)
	connect("box-chat", healthModel, 400)
	p := &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}
	u := fault(502, true)
	u.Model = "flux"
	p.seed(6, u)
	p.readScores()
	for i := range 2 {
		if r := p.post(t.Context(), "", pathImagesGenerations, "auto"); r.status != 200 || r.hdr.Get("X-CT-Box") != "box-bad" {
			t.Errorf("call %d: %d from %q, want 200 from box-bad, the one box with an image model", i, r.status, r.hdr.Get("X-CT-Box"))
		}
	}
	connect("box-good", "sdxl", 200)
	for i := range 3 {
		if r := p.post(t.Context(), "", pathImagesGenerations, "auto"); r.status != 200 || r.hdr.Get("X-CT-Box") != "box-good" {
			t.Errorf("call %d with a second image box: %d from %q, want 200 from box-good", i, r.status, r.hdr.Get("X-CT-Box"))
		}
	}
}

// TestQueuedCallJoinsTheBestQueue (#408): when every box is busy a call queues where the score, with
// the calls already there counted in, is best: the shorter queue of two equal boxes, and the longer
// one of a good box over a bad one's.
func TestQueuedCallJoinsTheBestQueue(t *testing.T) {
	for _, tc := range []struct {
		name string
		bad  int // failures on box-bad's record
		want string
	}{{"equal boxes", 0, "box-bad"}, {"a bad box with the shorter queue", 6, "box-good"}} {
		t.Run(tc.name, func(t *testing.T) {
			p := newHealthPool(t, func(c *proto.Card) { c.Slots = 1 })
			p.seed(tc.bad, fault(502, true))
			p.readScores()
			entered, gate := make(chan struct{}, 8), make(chan struct{})
			hold := healthAnswer(func(*fakeAgent, proto.Frame) int { entered <- struct{}{}; <-gate; return 200 })
			p.bad.Store(hold)
			p.good.Store(hold)
			var wg sync.WaitGroup
			send := func(box string) { wg.Go(func() { p.post(t.Context(), box, pathChatCompletions, healthModel) }) }
			for _, box := range []string{"box-bad", "box-good", "box-good", "box-good"} {
				send(box)
			}
			waitFor(t, "both boxes busy, two calls queued on box-good", func() bool { return len(entered) == 2 && p.hub.Queue("box-good") == 2 })
			send("")
			waitFor(t, "the pool call to queue", func() bool { return p.hub.Queue("box-good")+p.hub.Queue("box-bad") == 3 })
			got := "box-good"
			if p.hub.Queue("box-bad") == 1 {
				got = "box-bad"
			}
			if got != tc.want {
				t.Errorf("the pool call queued on %s, want %s", got, tc.want)
			}
			close(gate)
			wg.Wait()
		})
	}
}

// stalledWriter is a caller who stops reading: each write waits out WriteTimeout and fails, and the
// server then cancels the request's context, as net/http does after a failed write.
type stalledWriter struct {
	*httptest.ResponseRecorder
	clock  *fakeClock
	cancel context.CancelFunc
}

func (s *stalledWriter) Write([]byte) (int, error) {
	s.clock.set(s.clock.Now().Add(30 * time.Second))
	s.cancel()
	return 0, errors.New("i/o timeout")
}

// TestStalledReaderIsNoAbandonment (#391): a caller who stops reading a stream ends the call
// themselves, however long the write waited, so the row says nothing against the box.
func TestStalledReaderIsNoAbandonment(t *testing.T) {
	p, a := oneBox(t)
	serveFakeAgent(t, a, func(f proto.Frame) (int, map[string]string, [][]byte) {
		return 200, map[string]string{"Content-Type": "text/event-stream"}, [][]byte{sseData(`{"reasoning":"Hmm"}`)}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, pathChatCompletions, strings.NewReader(chatBody(healthModel, "q", true)))
	r.Host = "box-one.communitytokens.org"
	r.Header.Set("Authorization", "Bearer "+p.key)
	p.gw.ServeHTTP(&stalledWriter{httptest.NewRecorder(), p.clock, cancel}, r)
	if got := p.faultRows(); !slices.Equal(got, []string{"box-one 499 false"}) || p.abandonedRows() != 0 {
		t.Errorf("rows %q with %d abandoned, want one 499 and none abandoned", got, p.abandonedRows())
	}
}

// TestDroppedCallFault (#391): a call that ends because the box's connection dropped counts on the
// box, unless the steward switched the box off or the gateway is shutting down, whether the drop
// comes before the answer or inside it.
func TestDroppedCallFault(t *testing.T) {
	drop := func(_ *gwEnv, a *fakeAgent) { _ = a.ws.CloseNow() }
	for _, tc := range []struct {
		name string
		end  func(e *gwEnv, a *fakeAgent)
		want string
	}{
		{"the producer's side", drop, "sev 503 true"},
		{"the steward's switch", func(e *gwEnv, a *fakeAgent) { e.mustAdmin("box-off", "sev"); drop(e, a) }, "sev 503 false"},
		{"the gateway's shutdown", func(e *gwEnv, _ *fakeAgent) { e.hub.Close() }, "sev 503 false"},
	} {
		for _, started := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, answer begun %v", tc.name, started), func(t *testing.T) {
				e, _, a := hopEnv(t, 0)
				ch := hopStart(t, e, "box", "ctk_one", true)
				f := a.nextReq()
				if started {
					a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
						proto.Frame{T: "body", ID: f.ID, Body: sseData(`{"content":"Hi"}`)})
					body := hopBody(t, ch)
					tc.end(e, a)
					_, _ = io.ReadAll(body)
				} else {
					tc.end(e, a)
				}
				waitRows(t, e, 1)
				if got := e.faultRows(); !slices.Equal(got, []string{tc.want}) {
					t.Errorf("rows %q, want %q", got, tc.want)
				}
			})
		}
	}
}

// oneBox is a gateway with box-one online, one slot, serving a chat and an image model.
func oneBox(t *testing.T) (*healthPool, *fakeAgent) {
	t.Helper()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	card := unifiedCard("host", []string{healthModel, "flux"}, []string{"chat", "images"}, func(c *proto.Card) { c.Slots = 1 })
	en := e.enroll("box-one", card, "")
	a := e.connectCard("box-one", en.token, true, &card)
	return &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}, a
}

// leaver is a caller of box-one who can leave: body carries the answer once one begins.
type leaver struct {
	leave context.CancelFunc
	body  chan io.ReadCloser
}

func (p *healthPool) call(path, body string) leaver {
	p.t.Helper()
	ctx, cancel := context.WithCancel(p.t.Context())
	p.t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.srv.URL+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("X-CT-Box", "box-one")
	req.Header.Set("Authorization", "Bearer "+p.key)
	req.Header.Set("Content-Type", "application/json")
	l := leaver{cancel, make(chan io.ReadCloser, 1)}
	go func() {
		//nolint:bodyclose // the body goes through l.body, and hopBody closes it when the test ends
		if resp, err := http.DefaultClient.Do(req); err == nil {
			l.body <- resp.Body
		}
	}()
	return l
}

// abandonedRows counts the ledger's abandoned calls, each a 499 with no fault.
func (e *gwEnv) abandonedRows() int {
	return e.rows("usage WHERE abandoned=1 AND status=499 AND box_fault=0")
}

// TestLedgerNamesTheAbandoned (#391): a caller who leaves a chat with no answer abandoned it when
// they had waited, from the slot on, healthWordLine for a stream or healthWaitLine for an answer in
// one body. Leaving sooner, after a word or a tool call, or a media call, is another cancel.
func TestLedgerNamesTheAbandoned(t *testing.T) {
	stream, one := chatBody(healthModel, "q", true), chatBody(healthModel, "q", false)
	p, a := oneBox(t)
	for _, tc := range []struct {
		name, path, body string
		delta            string // what the caller read before leaving, "" for nothing
		wait             time.Duration
		want             int
	}{
		{"a stream at the line", pathChatCompletions, stream, "", healthWordLine, 1},
		{"a stream sooner", pathChatCompletions, stream, "", healthWordLine - time.Second, 0},
		{"a stream after reasoning alone", pathChatCompletions, stream, `{"reasoning":"Hmm"}`, healthWordLine, 1},
		{"a stream after a word", pathChatCompletions, stream, `{"content":"Hi"}`, healthWaitLine, 0},
		{"a stream after a tool call", pathChatCompletions, stream, `{"tool_calls":[{"index":0,"id":"c1"}]}`, healthWaitLine, 0},
		{"one body at the line", pathChatCompletions, one, "", healthWaitLine, 1},
		{"one body sooner", pathChatCompletions, one, "", healthWaitLine - time.Second, 0},
		{"an image", pathImagesGenerations, `{"model":"flux","prompt":"hi"}`, "", 5 * time.Minute, 0},
		{"a chat sent to an image model", pathChatCompletions, chatBody("flux", "q", true), "", healthWaitLine, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.fresh(t)
			a.t = t
			l := p.call(tc.path, tc.body)
			f := a.nextReq()
			waitSent(t, p.gwEnv, "box-one", f.ID)
			if tc.delta != "" {
				a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
					proto.Frame{T: "body", ID: f.ID, Body: sseData(tc.delta)})
				if _, err := hopBody(t, l.body).Read(make([]byte, 512)); err != nil {
					t.Fatalf("the caller's first read: %v", err)
				}
			}
			p.clock.set(p.clock.Now().Add(tc.wait))
			l.leave()
			waitRows(t, p.gwEnv, 1)
			if got := p.abandonedRows(); got != tc.want || p.rows("usage WHERE status=499") != 1 {
				t.Errorf("%d abandoned rows, want %d and one 499: %q", got, tc.want, p.faultRows())
			}
		})
	}
}

// TestMeterAnswered (#391): a word or a tool call begins an answer; reasoning and an empty tool_calls
// do not. A chunk whose tool_calls has another shape still gives its usage report.
func TestMeterAnswered(t *testing.T) {
	for delta, want := range map[string]bool{
		`{"content":"Hi"}`: true, `{"tool_calls":[{"index":0}]}`: true, `{"tool_calls":{"index":0}}`: true,
		`{"role":"assistant","content":""}`: false, `{"reasoning":"Hmm"}`: false, `{"tool_calls":[]}`: false, `{"tool_calls":null}`: false,
	} {
		m := &meter{sse: true, now: time.Now}
		m.feed([]byte(`data: {"choices":[{"delta":` + delta + `}],"usage":{"prompt_tokens":9,"completion_tokens":4}}` + "\n\n"))
		if _, completion := m.tokens(); m.answered != want || completion == nil {
			t.Errorf("delta %s: answered %v with completion tokens %v, want %v with 4", delta, m.answered, ptr(completion), want)
		}
	}
}

// TestQueueWaitIsNotAbandonment (#391): time in the box's queue counts for nothing, whether the
// caller leaves from the queue or soon after the slot came.
func TestQueueWaitIsNotAbandonment(t *testing.T) {
	for _, granted := range []bool{false, true} {
		t.Run(fmt.Sprintf("slot granted %v", granted), func(t *testing.T) {
			p, a := oneBox(t)
			p.call(pathChatCompletions, chatBody(healthModel, "q", true))
			held := a.nextReq()
			second := p.call(pathChatCompletions, chatBody(healthModel, "q", true))
			waitFor(t, "the second call to queue", func() bool { return p.hub.Queue("box-one") == 1 })
			p.clock.set(p.clock.Now().Add(80 * time.Second))
			rows := 1
			if granted {
				a.answer(held.ID, "Hi")
				waitSent(t, p.gwEnv, "box-one", a.nextReq().ID)
				p.clock.set(p.clock.Now().Add(healthWordLine - time.Second))
				rows = 2
			}
			second.leave()
			waitRows(t, p.gwEnv, rows)
			if n := p.abandonedRows(); n != 0 || p.rows("usage WHERE status=499") != 1 {
				t.Errorf("%d abandoned rows, want none and one 499: %q", n, p.faultRows())
			}
		})
	}
}

// TestPoolCallAbandoned (#391): when one box fails a pool call and the next leaves the caller
// waiting, each box's record holds its own part.
func TestPoolCallAbandoned(t *testing.T) {
	p := newHealthPool(t)
	hung := make(chan struct{}, 2)
	p.bad.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { hung <- struct{}{}; return 0 }))
	p.good.Store(healthAnswer(func(a *fakeAgent, f proto.Frame) int {
		a.send(proto.Frame{T: "error", ID: f.ID, Err: "engine unavailable"})
		return 0
	}))
	for range 2 { // the pool starts with each box once; the second call skips box-good, which rests
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); p.post(ctx, "", pathChatCompletions, healthModel) }()
		<-hung
		p.clock.set(p.clock.Now().Add(healthWaitLine))
		cancel()
		<-done
	}
	if got := p.faultRows(); !slices.Equal(got, []string{"box-bad 499 false", "box-bad 499 false"}) || p.abandonedRows() != 2 {
		t.Errorf("rows %q with %d abandoned, want box-bad's two", got, p.abandonedRows())
	}
	if n := p.rows("relay_failures WHERE box='box-good'"); n != 1 {
		t.Errorf("%d covered failures for box-good, want 1", n)
	}
}

// TestCallersLeavingAtTheirTimeout (#391) is the live case of December 2026: 14 of 16 chats to one
// box and model, asked for in one body by one key, ended 499 at 180 s, the client's own limit, with
// no word.
func TestCallersLeavingAtTheirTimeout(t *testing.T) {
	p := newHealthPool(t)
	for range 2 {
		p.post(t.Context(), "box-bad", pathChatCompletions, healthModel).want(t, 200)
	}
	hung := make(chan struct{}, 1)
	p.bad.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { hung <- struct{}{}; return 0 }))
	for range 14 {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); p.post(ctx, "box-bad", pathChatCompletions, healthModel) }()
		<-hung
		p.clock.set(p.clock.Now().Add(180 * time.Second))
		cancel()
		<-done
	}
	p.bad.Store(healthAnswer(func(*fakeAgent, proto.Frame) int { return http.StatusOK }))
	if got := p.turns(healthModel, pathChatCompletions); got != goesLast {
		t.Errorf("two calls went to %q, want %q", got, goesLast)
	}
	line := `(?m)^box-bad +qwen3:8b +16 +0 of 2 \(-\) +14 of 16 \(88%\) +0 +0 +0 +- +- +chat +[1-4]\.\d +16 +- +0\.0% +16 of 20 calls$`
	if out := p.mustAdmin("box-health"); !regexp.MustCompile(line).MatchString(out) {
		t.Errorf("box-health lacks a line matching %q:\n%s", line, out)
	}
}

// boxHealthReset (#391, #408): admin box-health-reset, run by a second process, puts one box back on
// the starting score at the pool's next read, for all its models. Other boxes keep their record, the
// public ledger keeps its rows, and new failures count as usual.
func boxHealthReset(t *testing.T, p *healthPool) {
	t.Helper()
	image := fault(502, true)
	image.Model = "flux"
	failSix := func() { p.seed(6, fault(502, true)); p.seed(6, image) }
	check := func(when, want string) {
		t.Helper()
		for model, path := range map[string]string{healthModel: pathChatCompletions, "flux": pathImagesGenerations} {
			if got := p.turns(model, path); got != want {
				t.Errorf("%s two calls for %s went to %q, want %q", when, model, got, want)
			}
		}
	}
	failSix()
	if err := p.st.RecordRelayFailure(t.Context(), p.clock.Now(), "box-bad", healthModel, proto.CapChat); err != nil {
		t.Fatal(err)
	}
	check("before the reset", goesLast)
	ledger := string(p.do("GET", "/api/ledger", nil).want(t, 200).body)
	p.clock.set(p.clock.Now().Add(time.Second))
	if out, err := p.admin("box-health-reset", "box-bad"); err != nil || !strings.Contains(out, "box-bad") {
		t.Fatalf("box-health-reset printed %q, error %.80v", out, err)
	}
	if out := p.mustAdmin("box-health"); !regexp.MustCompile(`(?m)^box-bad +qwen3:8b +0 .* chat +45\.0 +0 +- +47\.7% +0 of 20 calls$`).MatchString(out) {
		t.Errorf("box-health after the reset:\n%s", out)
	}
	if got := string(p.do("GET", "/api/ledger", nil).want(t, 200).body); got != ledger {
		t.Errorf("the reset changed the public ledger:\n got %s\nwant %s", got, ledger)
	}
	p.clock.set(p.clock.Now().Add(scoreEvery))
	check("after the reset", normalTurns)
	failSix()
	check("after new failures", goesLast)

	if _, err := p.admin("box-health-reset", "nobody"); err == nil || err.Error() != "no box nobody" {
		t.Errorf("resetting an unknown box: %v, want no box nobody", err)
	}
	if _, err := p.admin("box-health-reset"); err == nil || !strings.Contains(err.Error(), "needs one argument") {
		t.Errorf("box-health-reset with no box: %v, want a usage error", err)
	}
}

// TestRelayFault (#391) names whose failure each relay error is. A caller who reads too slowly gets
// a 502 row, and a full or an offline box took no call.
func TestRelayFault(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	e.addBox("sev", "tok")
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&AgentError{Msg: "engine unavailable"}, true}, {ErrTimeout, true}, {ErrWentOffline, true},
		{ErrBusy, false}, {ErrOffline, false}, {errTooSlow, false}, {context.Canceled, false}, {context.DeadlineExceeded, false},
	} {
		if got := e.proxy.relayFault(t.Context(), "sev", tc.err); got != tc.want {
			t.Errorf("%v: fault %v, want %v", tc.err, got, tc.want)
		}
	}
}

// TestAdvertises (#391): a box advertises an endpoint for a model when its card lists the endpoint
// and the model is of that kind, by its name or because the endpoint is the card's only one.
func TestAdvertises(t *testing.T) {
	for _, tc := range []struct {
		caps, model, reqCap string
		want                bool
	}{
		{"chat", healthModel, "chat", true},
		{"", healthModel, "chat", true}, // an agent from before capabilities serves chat
		{"", "flux", "chat", false},
		{"chat images", "flux", "chat", false},
		{"chat images", "flux", "images", true},
		{"chat images", healthModel, "images", false},
		{"chat", "nomic-embed-text", "chat", false},
		{"images", "house-model", "images", true},
		{"chat", "flux", "images", false},
		{"chat", healthModel, "", false}, // a video job's status or download
	} {
		if got := advertises(strings.Fields(tc.caps), tc.model, tc.reqCap); got != tc.want {
			t.Errorf("advertises(%q, %q, %q) = %v, want %v", tc.caps, tc.model, tc.reqCap, got, tc.want)
		}
	}
}

// adminBoxHealthTable (#391, #408): admin box-health prints, per box and model, how the calls of the
// last HOURS hours ended, and the score the pool orders by, with the calls it rests on, the engine's
// tokens a second and the share of auto's first tries.
func adminBoxHealthTable(t *testing.T, p *healthPool) {
	t.Helper()
	t0 := p.clock.Now()
	p.seed(4, fault(502, true))
	p.seed(16, answered(10, 300))
	p.seed(1, abandoned())
	p.seed(14, fault(499, false))
	p.seed(2, fault(400, false))
	for _, ms := range []int{16_000, 17_000, 18_000, 19_000, 20_000, 21_000} {
		u := word(true, ms)
		u.Box = "box-good"
		p.seed(1, u)
	}
	want := func(out string, lines ...string) {
		t.Helper()
		for _, l := range lines {
			if !regexp.MustCompile(`(?m)^` + l + `$`).MatchString(out) {
				t.Errorf("box-health lacks a line matching %q:\n%s", l, out)
			}
		}
	}
	const score = ` +chat +\d\d\.\d`
	want(p.mustAdmin("box-health"),
		`BOX +MODEL +CALLS +FAULTS +ABANDONED +CANCELS +OTHER +CHATS +P50 MS +P90 MS +WORK +SCORE +COUNTED +TOK/S +AUTO +NOTE`,
		`box-bad +qwen3:8b +37 +4 of 20 \(20%\) +1 of 21 \(5%\) +14 +2 +0 +- +-`+score+` +21 +30\.0 +\d+\.\d% +-`,
		`box-good +qwen3:8b +6 +0 of 6 \(0%\) +0 of 6 \(0%\) +0 +0 +6 +18000 +21000`+score+` +6 +- +\d+\.\d% +6 of 20 calls`,
		`box-good +flux +0 +0 of 0 \(-\) +0 of 0 \(-\) +0 +0 +0 +- +- +images +45\.0 +0 +- +50\.0% +0 of 20 calls`)
	p.clock.set(t0.Add(2 * time.Hour))
	want(p.mustAdmin("box-health", "1"), `box-bad +qwen3:8b +0 +0 of 0 .*`+score+` +21 +30\.0 .*`)
	p.mustAdmin("health-order", "off")
	want(p.mustAdmin("box-health"), `health-order is off.*`)

	for _, args := range [][]string{{"box-health", "0"}, {"box-health", "x"}, {"box-health", "8761"}, {"box-health", "1", "2"}} {
		if _, err := p.admin(args...); err == nil || !strings.Contains(err.Error(), "box-health takes") {
			t.Errorf("admin %v: %v, want a usage error", args, err)
		}
	}
	for _, l := range []string{"\n  box-health [HOURS] ", "\n  health-order on|off ", "\n  box-health-reset BOX "} {
		if !strings.Contains(AdminUsage, l) {
			t.Errorf("the usage lacks %q", l)
		}
	}
}

// boxHealthStaysOffPublicRoutes (#391, ADR 0035): no public answer carries a box's faults, its
// covered failures or its place in the pool.
func boxHealthStaysOffPublicRoutes(t *testing.T, p *healthPool) {
	t.Helper()
	p.seed(6, fault(502, true))
	p.turns(healthModel, pathChatCompletions)
	for _, path := range []string{"/api/ledger", "/api/activity", "/api/boxes", "/api/boxes/box-bad", "/api/stats", "/api/leaderboard"} {
		body := string(p.do("GET", path, nil).want(t, 200).body)
		for _, s := range []string{"fault", "health", "relay_fail", "goes_last", "abandon"} {
			if strings.Contains(body, s) {
				t.Errorf("%s carries %q: %s", path, s, body)
			}
		}
	}
}
