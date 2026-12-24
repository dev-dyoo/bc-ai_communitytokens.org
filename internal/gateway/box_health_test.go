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
	p.gwEnv = newGatewayEnv(t, newFakeClock(), quietHub, func(g *Gateway) { g.hub.logf = p.log.logf })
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

// fresh gives the subtest t the pool with no record: no ledger rows, no covered failures, and the
// gateway's last health read out of date. One environment then serves a whole table of cases.
func (p *healthPool) fresh(t *testing.T) {
	t.Helper()
	parent := p.t
	p.t = t
	t.Cleanup(func() { p.t = parent })
	p.exec(`DELETE FROM usage; DELETE FROM relay_failures`)
	p.clock.set(p.clock.Now().Add(healthEvery))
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
	u.Abandoned = true
	return u
}

// turns sends two pool calls, one after the other, and names the boxes that answered. The pool
// starts each call one box further on, so two equal boxes get one each.
func (p *healthPool) turns(model, path string) string {
	p.t.Helper()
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
	slowWord    = int(healthWordLine/time.Millisecond) + 1
)

// TestPoolTriesUnhealthyBoxLast (#391): a box and model that failed more than one call in
// healthFaultOneIn, failed or was left waiting on more than one in healthBadOneIn, or whose usual
// first answer word comes after healthWordLine, is tried after every ordinary box. What says nothing
// about the box leaves its turns alone: too few calls, the caller's own errors, 429, other cancels,
// slow media and slow answers in one body.
func TestPoolTriesUnhealthyBoxLast(t *testing.T) {
	image := word(false, 10*slowWord)
	image.Model, image.MediaKind = "flux", store.MediaKindImage
	p := newHealthPool(t)
	for _, tc := range []struct {
		name  string
		seed  func(p *healthPool)
		model string // healthModel when ""
		want  string
	}{
		{"no record", func(*healthPool) {}, "", normalTurns},
		{"three faults in six calls", func(p *healthPool) { p.seed(3, fault(502, true)); p.seed(3, fault(200, false)) }, "", goesLast},
		{"two faults in six calls", func(p *healthPool) { p.seed(2, fault(502, true)); p.seed(4, fault(200, false)) }, "", normalTurns},
		{"five calls, all faults", func(p *healthPool) { p.seed(5, fault(502, true)) }, "", normalTurns},
		{"faults on another model", func(p *healthPool) { u := fault(502, true); u.Model = "flux"; p.seed(6, u) }, "", normalTurns},
		{"covered relay failures", func(p *healthPool) {
			for range 6 {
				if err := p.st.RecordRelayFailure(p.t.Context(), p.clock.Now(), "box-bad", healthModel); err != nil {
					p.t.Fatal(err)
				}
			}
		}, "", goesLast},
		{"caller errors, 429 and cancels", func(p *healthPool) {
			for _, status := range []int{400, 404, 413, 422, 429, 499} {
				p.seed(6, fault(status, false))
			}
		}, "", normalTurns},
		{"cancels hide no faults", func(p *healthPool) { p.seed(6, fault(502, true)); p.seed(13, fault(499, false)) }, "", goesLast},
		{"four of six calls abandoned", func(p *healthPool) { p.seed(4, abandoned()); p.seed(2, fault(200, false)) }, "", goesLast},
		{"half the calls abandoned", func(p *healthPool) { p.seed(3, abandoned()); p.seed(3, fault(200, false)) }, "", normalTurns},
		{"five calls, all abandoned", func(p *healthPool) { p.seed(5, abandoned()); p.seed(1, fault(499, false)) }, "", normalTurns},
		{"five faults and five abandoned", func(p *healthPool) { p.seed(5, fault(502, true)); p.seed(5, abandoned()) }, "", goesLast},
		{"a quarter each", func(p *healthPool) {
			p.seed(2, fault(502, true))
			p.seed(2, abandoned())
			p.seed(4, fault(200, false))
		}, "", normalTurns},
		{"abandoned calls hide no faults", func(p *healthPool) {
			p.seed(5, fault(502, true)) // 5 of 14 is past the fault line, and 6 of 15 is short of half
			p.seed(9, fault(200, false))
			p.seed(1, abandoned())
		}, "", goesLast},
		{"slow streamed chat", func(p *healthPool) { p.seed(6, word(true, slowWord)) }, "", goesLast},
		{"streamed chat on the line", func(p *healthPool) { p.seed(6, word(true, slowWord-1)) }, "", normalTurns},
		{"half the chats slow", func(p *healthPool) { p.seed(3, word(true, slowWord)); p.seed(3, word(true, 900)) }, "", normalTurns},
		{"five slow chats", func(p *healthPool) { p.seed(5, word(true, slowWord)); p.seed(5, fault(200, false)) }, "", normalTurns},
		{"slow answers in one body", func(p *healthPool) { p.seed(6, word(false, slowWord)) }, "", normalTurns},
		{"slow images", func(p *healthPool) { p.seed(6, image) }, "flux", normalTurns},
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
		{"the box gets its turns back", unhealthyBoxGetsItsTurnsBack},
		{"health-order", healthOrderSwitch},
		{"the read is cached", healthReadIsCached},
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

// unhealthyBoxGetsItsTurnsBack (#391): results older than healthWindow count for nothing, so
// the box gets normal turns again without an operator.
func unhealthyBoxGetsItsTurnsBack(t *testing.T, p *healthPool) {
	t.Helper()
	t0 := p.clock.Now()
	p.seed(6, fault(502, true))
	for _, tc := range []struct {
		after time.Duration
		want  string
	}{{0, goesLast}, {healthWindow, goesLast}, {healthWindow + healthEvery, normalTurns}} {
		p.clock.set(t0.Add(tc.after))
		if got := p.turns(healthModel, pathChatCompletions); got != tc.want {
			t.Errorf("%v after the faults two calls went to %q, want %q", tc.after, got, tc.want)
		}
	}
}

// healthOrderSwitch (#391): admin health-order off gives every box normal turns within
// healthEvery, with no restart, and on puts the order back.
func healthOrderSwitch(t *testing.T, p *healthPool) {
	t.Helper()
	p.seed(6, fault(502, true))
	step := func(when, want string) {
		t.Helper()
		if got := p.turns(healthModel, pathChatCompletions); got != want {
			t.Errorf("%s two calls went to %q, want %q", when, got, want)
		}
		p.clock.set(p.clock.Now().Add(healthEvery))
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

// healthReadIsCached (#391): however many pool calls arrive at once, the ledger is read once
// in healthEvery.
func healthReadIsCached(t *testing.T, p *healthPool) {
	t.Helper()
	burst := func() {
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() { p.post(t.Context(), "", pathChatCompletions, healthModel) })
		}
		wg.Wait()
	}
	reads := func() int {
		p.gw.health.mu.Lock()
		defer p.gw.health.mu.Unlock()
		return p.gw.health.reads
	}
	before := reads()
	burst()
	p.clock.set(p.clock.Now().Add(healthEvery - time.Second))
	burst()
	if n := reads() - before; n != 1 {
		t.Errorf("%d reads within healthEvery, want 1", n)
	}
	p.clock.set(p.clock.Now().Add(time.Second))
	burst()
	if n := reads() - before; n != 2 {
		t.Errorf("%d reads after healthEvery, want 2", n)
	}
}

// TestHealthReadFails (#391): when the ledger cannot be read, the pool orders its boxes by load
// alone and logs one line per read.
func TestHealthReadFails(t *testing.T) {
	p := newHealthPool(t)
	p.seed(6, fault(502, true))
	if got := p.turns(healthModel, pathChatCompletions); got != goesLast {
		t.Fatalf("two calls went to %q, want %q", got, goesLast)
	}
	p.exec(`ALTER TABLE relay_failures RENAME TO gone`)
	p.clock.set(p.clock.Now().Add(healthEvery))
	if got := p.turns(healthModel, pathChatCompletions); got != normalTurns {
		t.Errorf("with the read failing two calls went to %q, want %q", got, normalTurns)
	}
	p.log.mu.Lock()
	defer p.log.mu.Unlock()
	n := 0
	for _, l := range p.log.lines {
		if strings.Contains(l, "box health") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d box health lines logged, want 1: %q", n, p.log.lines)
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

// TestQueuedCallJoinsTheShorterQueue (#391): when every box is busy, a call queues by load alone, so
// it waits no longer behind a box's record than it did before there was one.
func TestQueuedCallJoinsTheShorterQueue(t *testing.T) {
	p := newHealthPool(t, func(c *proto.Card) { c.Slots = 1 })
	p.seed(6, fault(502, true))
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
	if n := p.hub.Queue("box-bad"); n != 1 {
		t.Errorf("box-bad's queue holds %d calls and box-good's %d, want the pool call on box-bad, the shorter", n, p.hub.Queue("box-good"))
	}
	close(gate)
	wg.Wait()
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
	line := `(?m)^box-bad\s+qwen3:8b\s+16\s+0 of 2 \(-\)\s+14 of 16 \(88%\)\s+0\s+0\s+0\s+-\s+-\s+0 failed and 14 abandoned of 16 calls$`
	if out := p.mustAdmin("box-health"); !regexp.MustCompile(line).MatchString(out) {
		t.Errorf("box-health lacks a line matching %q:\n%s", line, out)
	}
}

// boxHealthReset (#391): admin box-health-reset gives one box its normal turns back within
// healthEvery, for all its models, and clears its figures. Other boxes keep their record, the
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
	if err := p.st.RecordRelayFailure(t.Context(), p.clock.Now(), "box-bad", healthModel); err != nil {
		t.Fatal(err)
	}
	check("before the reset", goesLast)
	ledger := string(p.do("GET", "/api/ledger", nil).want(t, 200).body)
	p.clock.set(p.clock.Now().Add(time.Second))
	if out, err := p.admin("box-health-reset", "box-bad"); err != nil || !strings.Contains(out, "box-bad") {
		t.Fatalf("box-health-reset printed %q, error %.80v", out, err)
	}
	if out := p.mustAdmin("box-health"); strings.Contains(out, "box-bad") || !strings.Contains(out, "box-good") {
		t.Errorf("box-health after the reset:\n%s", out)
	}
	if got := string(p.do("GET", "/api/ledger", nil).want(t, 200).body); got != ledger {
		t.Errorf("the reset changed the public ledger:\n got %s\nwant %s", got, ledger)
	}
	p.clock.set(p.clock.Now().Add(healthEvery))
	check("after the reset", normalTurns)
	failSix()
	p.clock.set(p.clock.Now().Add(healthEvery))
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

// adminBoxHealthTable (#391): admin box-health prints each box and model's calls, faults with their
// share, cancels, and p50 and p90 to the first answer word with their count, a dash where there are
// too few, and why a box goes last. The reason follows the pool's own window whatever HOURS is.
func adminBoxHealthTable(t *testing.T, p *healthPool) {
	t.Helper()
	t0 := p.clock.Now()
	p.seed(4, fault(502, true))
	p.seed(4, fault(200, false))
	p.seed(1, abandoned())
	p.seed(14, fault(499, false))
	p.seed(2, fault(400, false))
	for _, u := range []store.Usage{word(true, 16_000), word(true, 17_000), word(true, 18_000), word(true, 19_000), word(true, 20_000), word(true, 21_000)} {
		u.Box = "box-good"
		p.seed(1, u)
	}
	few := fault(502, true)
	few.Box, few.Model = "box-good", "flux"
	p.seed(1, few)
	want := func(out string, lines ...string) {
		t.Helper()
		for _, l := range lines {
			if !regexp.MustCompile(`(?m)^` + l + `$`).MatchString(out) {
				t.Errorf("box-health lacks a line matching %q:\n%s", l, out)
			}
		}
	}
	bad := `box-bad\s+qwen3:8b\s+25\s+4 of 8 \(50%\)\s+1 of 9 \(11%\)\s+14\s+2\s+0\s+-\s+-\s+`
	good := `box-good\s+qwen3:8b\s+6\s+0 of 6 \(0%\)\s+0 of 6 \(0%\)\s+0\s+0\s+6\s+18000\s+21000\s+`
	want(p.mustAdmin("box-health"),
		`BOX\s+MODEL\s+CALLS\s+FAULTS\s+ABANDONED\s+CANCELS\s+OTHER\s+CHATS\s+P50 MS\s+P90 MS\s+GOES LAST`,
		bad+`4 of 8 calls failed through the box`,
		good+`the usual first answer word took 18\.0 s, past 15 s`,
		`box-good\s+flux\s+1\s+1 of 1 \(-\)\s+0 of 1 \(-\)\s+0\s+0\s+0\s+-\s+-\s+-`)

	p.clock.set(t0.Add(2 * time.Hour))
	want(p.mustAdmin("box-health", "1"), `box-bad\s+qwen3:8b\s+0\s+0 of 0 \(-\)\s+0 of 0 \(-\)\s+0\s+0\s+0\s+-\s+-\s+4 of 8 calls failed through the box`)
	p.mustAdmin("health-order", "off")
	want(p.mustAdmin("box-health"), `.*health-order is off.*`, bad+`4 of 8 calls failed through the box`)
	p.clock.set(t0.Add(healthWindow + time.Hour))
	want(p.mustAdmin("box-health", "48"), bad+`-`, good+`-`)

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
