package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// avail sends one avail frame. A zero until leaves the time out.
func (a *fakeAgent) avail(state, reason string, until time.Time) {
	a.send(proto.Frame{T: "avail", Avail: availOf(state, reason, until)})
}

func availOf(state, reason string, until time.Time) *proto.Avail {
	v := &proto.Avail{State: state, Reason: reason}
	if !until.IsZero() {
		v.Until = &until
	}
	return v
}

// waitState waits until the hub gives box the status want.
func (e *env) waitState(box, want string) {
	e.t.Helper()
	waitFor(e.t, box+" "+want, func() bool { s, _ := e.hub.state(box); return s == want })
}

// settled waits until the hub has handled every frame a sent so far: its reader takes them in order,
// and starts the answer to a ping after the frames before it. The hub answers one ping at a time.
func (a *fakeAgent) settled(e *env, box string) {
	a.t.Helper()
	waitFor(a.t, "the pong before", func() bool { return !e.hubConn(box).pongPending.Load() })
	a.send(proto.Frame{T: "ping"})
	select {
	case <-a.pongs:
	case <-time.After(5 * time.Second):
		a.t.Fatalf("the hub answered no ping from %s", box)
	}
}

// callBox sends one request to box's own host, or to the pool when box is "".
func (p *healthPool) callBox(method, box, path, body string) apiResp {
	r := httptest.NewRequestWithContext(p.t.Context(), method, path, strings.NewReader(body))
	r.Host = "gateway.communitytokens.org"
	if box != "" {
		r.Host = box + ".communitytokens.org"
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+p.key)
	return p.serve(r)
}

func (p *healthPool) callAsync(method, box, path, body string) <-chan apiResp {
	ch := make(chan apiResp, 1)
	go func() { ch <- p.callBox(method, box, path, body) }()
	return ch
}

func recvAPI(t *testing.T, ch <-chan apiResp) apiResp {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no response within 5 s")
	}
	return apiResp{}
}

// wantPaused checks the 503 a paused box's caller gets, with the Retry-After want ("" for none).
func wantPaused(t *testing.T, what string, r apiResp, want string) {
	t.Helper()
	if r.status != http.StatusServiceUnavailable || errMessage(t, string(r.body)) != ErrPaused.Error() || r.hdr.Get("Retry-After") != want {
		t.Errorf("%s: got %d %s with Retry-After %q, want 503 %q with %q", what, r.status, r.body, r.hdr.Get("Retry-After"), ErrPaused, want)
	}
}

func (e *gwEnv) cooldowns() int {
	rh := &e.gw.replicaHealth
	rh.mu.Lock()
	defer rh.mu.Unlock()
	return len(rh.cooldowns)
}

// TestAvailRows (#229): connection rows, and the feed they write, count the time a box serves.
func TestAvailRows(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	card := testCard("host")
	en := e.enroll("box-one", card, "")
	paused := availOf(proto.StatePaused, proto.ReasonDrain, time.Time{})
	want := func(what string, rows, open, online, offline int) {
		t.Helper()
		var got [4]int
		waitErr := func() bool {
			cs, err := e.st.ListConnections(t.Context(), "box-one")
			if err != nil {
				t.Fatal(err)
			}
			got = [4]int{len(cs), 0, e.rows("events WHERE box='box-one' AND kind='box_online'"), e.rows("events WHERE box='box-one' AND kind='box_offline'")}
			for _, c := range cs {
				if c.DisconnectedAt == nil {
					got[1]++
				}
			}
			return got == [4]int{rows, open, online, offline}
		}
		deadline := time.Now().Add(5 * time.Second)
		for !waitErr() {
			if time.Now().After(deadline) {
				t.Fatalf("%s: rows, open, online, offline are %v, want %v", what, got, [4]int{rows, open, online, offline})
			}
			pause(t.Context(), 2*time.Millisecond)
		}
	}
	drop := func(a *fakeAgent) {
		t.Helper()
		_ = a.ws.CloseNow()
		waitFor(t, "box-one offline", func() bool { return !e.hub.Online("box-one") })
	}

	a := e.connectCard("box-one", en.token, true, &card)
	want("a serving box connects", 1, 1, 1, 0)
	e.clock.set(e.clock.Now().Add(time.Hour))
	a.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	want("it pauses", 1, 0, 1, 1)
	a.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	a.settled(e.env, "box-one")
	want("it says so again", 1, 0, 1, 1)
	e.clock.set(e.clock.Now().Add(8 * time.Hour))
	a.avail(proto.StateServing, "", time.Time{})
	want("it resumes", 2, 1, 2, 1)
	a.avail(proto.StateServing, "", time.Time{})
	a.settled(e.env, "box-one")
	want("it says so again", 2, 1, 2, 1)
	e.clock.set(e.clock.Now().Add(time.Hour))
	cs, err := e.st.BoxConnStats(t.Context(), "box-one", e.clock.Now())
	if err != nil || cs.Online.Round(time.Minute) != 2*time.Hour {
		t.Errorf("online for %v (%v), want 2h: the 8 paused hours stay out", cs.Online, err)
	}

	a.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	want("it pauses again", 2, 0, 2, 2)
	drop(a)
	want("it disconnects while paused", 2, 0, 2, 2)
	a = e.connectAvail("box-one", en.token, true, &card, paused)
	want("it connects paused", 2, 0, 2, 2)
	a.avail(proto.StateServing, "", time.Time{})
	want("and then serves", 3, 1, 3, 2)

	b := e.connectCard("box-one", en.token, true, &card)
	want("a serving connection replaces it", 4, 1, 3, 2)
	c := e.connectAvail("box-one", en.token, true, &card, paused)
	want("a paused connection replaces that", 4, 0, 3, 3)
	<-b.done
	e.waitState("box-one", "paused")
	drop(c)
	want("the last one leaves", 4, 0, 3, 3)
}

// TestPausedRouting (#229): a paused box takes no new work on its own host or in the pool. Its
// callers, the queued ones too, get a 503 that says when it is back, and the pause counts as no
// failure.
func TestPausedRouting(t *testing.T) {
	t.Parallel()
	t.Run("the box's own host", func(t *testing.T) {
		p, a := oneBox(t) // one slot
		chat := chatBody(healthModel, "hi", true)
		running := p.callAsync(http.MethodPost, "box-one", pathChatCompletions, chat)
		f := a.nextReq()
		queued := p.callAsync(http.MethodPost, "box-one", pathChatCompletions, chat)
		waitFor(t, "a queued call", func() bool { return p.hub.Queue("box-one") == 1 })
		a.avail(proto.StatePaused, proto.ReasonDrain, p.clock.Now().Add(90*time.Second))
		wantPaused(t, "the queued call", recvAPI(t, queued), "90")
		wantPaused(t, "a new call", p.callBox(http.MethodPost, "box-one", pathChatCompletions, chat), "90")
		a.answer(f.ID, "done")
		recvAPI(t, running).want(t, http.StatusOK) // a call in progress ends as usual

		p.clock.set(p.clock.Now().Add(89*time.Second + 500*time.Millisecond))
		wantPaused(t, "half a second before the end", p.callBox(http.MethodPost, "box-one", pathChatCompletions, chat), "1")
		p.clock.set(p.clock.Now().Add(time.Minute))
		wantPaused(t, "past the time it gave", p.callBox(http.MethodPost, "box-one", pathChatCompletions, chat), "")
		a.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
		a.settled(p.env, "box-one")
		wantPaused(t, "with no time given", p.callBox(http.MethodPost, "box-one", pathChatCompletions, chat), "")
		if p.hub.Serving("box-one") || !p.hub.Online("box-one") {
			t.Error("a paused box is connected and does not serve")
		}
		if got := p.faultRows(); slices.ContainsFunc(got, func(r string) bool { return strings.HasSuffix(r, "true") }) {
			t.Errorf("rows %q blame the paused box", got)
		}
	})

	t.Run("the pool", func(t *testing.T) {
		e := newGatewayEnv(t, newFakeClock(), quietHub)
		agents := map[string]*fakeAgent{}
		for box, models := range map[string][]string{"box-a": {healthModel, "only-a:1b"}, "box-b": {healthModel}} {
			card := unifiedCard("host-"+box, models, []string{"chat"})
			en := e.enroll(box, card, "")
			a := e.connectCard(box, en.token, true, &card)
			agents[box] = a
			serveFakeAgent(t, a, func(proto.Frame) (int, map[string]string, [][]byte) {
				return http.StatusOK, map[string]string{"Content-Type": "application/json"}, [][]byte{[]byte(`{"choices":[]}`)}
			})
		}
		p := &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}
		models := func() string {
			return string(p.callBox(http.MethodGet, "", "/v1/models", "").want(t, http.StatusOK).body)
		}
		if !strings.Contains(models(), "only-a:1b") {
			t.Fatal("the pool lists no only-a:1b while box-a serves")
		}
		agents["box-a"].avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
		e.waitState("box-a", "paused")
		if got := models(); strings.Contains(got, "only-a:1b") || !strings.Contains(got, healthModel) {
			t.Errorf("the pool lists %s, want box-b's model alone", got)
		}
		for i := range 4 {
			if got := p.callBox(http.MethodPost, "", pathChatCompletions, chatBody(healthModel, "hi", false)); got.status != http.StatusOK || got.hdr.Get("X-CT-Box") != "box-b" {
				t.Errorf("call %d: %d from %q, want 200 from box-b", i, got.status, got.hdr.Get("X-CT-Box"))
			}
		}
	})

	t.Run("a pool call queued when the box pauses", func(t *testing.T) {
		p, a := oneBox(t)
		chat := chatBody(healthModel, "hi", true)
		running := p.callAsync(http.MethodPost, "", pathChatCompletions, chat)
		f := a.nextReq()
		queued := p.callAsync(http.MethodPost, "", pathChatCompletions, chat)
		waitFor(t, "a queued call", func() bool { return p.hub.Queue("box-one") == 1 })
		a.avail(proto.StatePaused, proto.ReasonDrain, p.clock.Now().Add(time.Minute))
		wantPaused(t, "the queued call", recvAPI(t, queued), "60")
		if n := p.cooldowns(); n != 0 {
			t.Errorf("the pause left %d cooldowns, want none", n)
		}
		a.answer(f.ID, "done")
		recvAPI(t, running).want(t, http.StatusOK)
	})
}

// TestPausedVideoJob (#229): a video job taken before a pause can be read during it, on the box's
// host and through the pool, while a new job waits.
func TestPausedVideoJob(t *testing.T) {
	t.Parallel()
	const model = "wan2.1-t2v-1.3b"
	for _, box := range []string{"box-v", ""} {
		t.Run("host "+box, func(t *testing.T) {
			e := newGatewayEnv(t, newFakeClock(), quietHub)
			card := unifiedCard("host", []string{model}, []string{"videos"})
			en := e.enroll("box-v", card, "")
			a := e.connectCard("box-v", en.token, true, &card)
			serveFakeAgent(t, a, func(f proto.Frame) (int, map[string]string, [][]byte) {
				if strings.HasSuffix(f.Path, "/content") {
					return http.StatusOK, map[string]string{"Content-Type": "video/mp4"}, [][]byte{[]byte("mp4")}
				}
				return http.StatusOK, map[string]string{"Content-Type": "application/json"}, [][]byte{[]byte(`{"id":"job_42","status":"completed"}`)}
			})
			p := &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}
			create := `{"model":"` + model + `","prompt":"rain"}`
			p.callBox(http.MethodPost, box, pathVideos, create).want(t, http.StatusOK)
			a.avail(proto.StatePaused, proto.ReasonDrain, p.clock.Now().Add(time.Minute))
			e.waitState("box-v", "paused")

			p.callBox(http.MethodGet, box, pathVideos+"/job_42", "").want(t, http.StatusOK)
			if got := p.callBox(http.MethodGet, box, pathVideos+"/job_42/content", "").want(t, http.StatusOK); string(got.body) != "mp4" {
				t.Errorf("content %q, want the agent's file", got.body)
			}
			if got := p.callBox(http.MethodPost, box, pathVideos, create); got.status != http.StatusServiceUnavailable {
				t.Errorf("a new job got %d %s, want 503", got.status, got.body)
			}
			rows := e.faultRows()
			if len(rows) < 2 || rows[1] != "box-v 200 false" {
				t.Errorf("rows %q, want the content's row second, with the agent's 200", rows)
			}
		})
	}
}

// TestPauseCutIsNoFault (#229): a call the agent ends for a pause says so on its error frame, and
// the box is not blamed even when its connection drops at once. An engine that fails while the box
// is paused stays the box's fault.
func TestPauseCutIsNoFault(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ reason, want string }{
		{proto.ReasonDrain, "box-one 502 false"},
		{"", "box-one 502 true"},
	} {
		t.Run(fmt.Sprintf("reason %q", tc.reason), func(t *testing.T) {
			p, a := oneBox(t)
			ch := p.callAsync(http.MethodPost, "box-one", pathChatCompletions, chatBody(healthModel, "hi", true))
			f := a.nextReq()
			a.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
			a.send(proto.Frame{T: "error", ID: f.ID, Err: "stopped", Reason: tc.reason})
			_ = a.ws.CloseNow()
			recvAPI(t, ch).want(t, http.StatusBadGateway)
			if got := p.faultRows(); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("rows %q, want %q", got, tc.want)
			}
		})
	}
}

// TestEarlyResumeClearsRest (#229): a box that resumes gets pool calls at once, whatever rest an
// earlier Retry-After set. It resumes with an avail frame, or with a new connection, as after a drain
// and a restart. A reconnect with no pause before it keeps the rest.
func TestEarlyResumeClearsRest(t *testing.T) {
	t.Parallel()
	t.Run("an avail frame", func(t *testing.T) {
		resumeClearsRest(t, func(e *gwEnv, a *fakeAgent, _ func() *fakeAgent) *fakeAgent {
			a.avail(proto.StateServing, "", time.Time{})
			return a
		})
	})
	t.Run("a new connection", func(t *testing.T) {
		resumeClearsRest(t, func(e *gwEnv, a *fakeAgent, connect func() *fakeAgent) *fakeAgent {
			_ = a.ws.CloseNow()
			waitFor(t, "box-a offline", func() bool { return !e.hub.Online("box-a") })
			return connect()
		})
	})
}

func resumeClearsRest(t *testing.T, resume func(e *gwEnv, a *fakeAgent, connect func() *fakeAgent) *fakeAgent) {
	t.Helper()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	agents, connect := map[string]*fakeAgent{}, map[string]func() *fakeAgent{}
	for _, box := range []string{"box-a", "box-b"} {
		card := unifiedCard("host-"+box, []string{healthModel}, []string{"chat"})
		en := e.enroll(box, card, "")
		connect[box] = func() *fakeAgent { return e.connectCard(box, en.token, true, &card) }
		agents[box] = connect[box]()
	}
	p := &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}
	json := map[string]string{"Content-Type": "application/json"}
	reply := func(box string, status int, hdr map[string]string) {
		t.Helper()
		f := agents[box].nextReq()
		agents[box].send(proto.Frame{T: "head", ID: f.ID, Status: status, Header: hdr},
			proto.Frame{T: "body", ID: f.ID, Body: []byte(`{}`)}, proto.Frame{T: "end", ID: f.ID})
	}
	chat := chatBody(healthModel, "hi", false)

	// With equal scores the pool tries box-a first (newGatewayEnv's draw).
	ch := p.callAsync(http.MethodPost, "", pathChatCompletions, chat)
	reply("box-a", http.StatusServiceUnavailable, map[string]string{"Content-Type": "application/json", "Retry-After": "1800"})
	reply("box-b", http.StatusOK, json)
	recvAPI(t, ch).want(t, http.StatusOK)
	if n := p.cooldowns(); n != 1 {
		t.Fatalf("%d cooldowns after the 503, want 1", n)
	}
	_ = agents["box-a"].ws.CloseNow()
	waitFor(t, "box-a offline", func() bool { return !e.hub.Online("box-a") })
	agents["box-a"] = connect["box-a"]()
	e.waitState("box-a", "online")
	if n := p.cooldowns(); n != 1 {
		t.Fatalf("%d cooldowns after a reconnect with no pause, want 1", n)
	}
	agents["box-a"].avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	e.waitState("box-a", "paused")
	agents["box-a"] = resume(e, agents["box-a"], connect["box-a"])
	e.waitState("box-a", "online")
	waitFor(t, "box-a's rest cleared", func() bool { return p.cooldowns() == 0 })
	ch = p.callAsync(http.MethodPost, "", pathChatCompletions, chat)
	reply("box-a", http.StatusOK, json)
	if got := recvAPI(t, ch).want(t, http.StatusOK); got.hdr.Get("X-CT-Box") != "box-a" {
		t.Errorf("the call went to %q, want box-a", got.hdr.Get("X-CT-Box"))
	}
}

// TestPauseIsNotThePoolsAnswer (#229): when one box pauses while the other is busy, the caller hears
// that the pool is busy, and nothing of the time the paused box is back.
func TestPauseIsNotThePoolsAnswer(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	p := &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}
	chat := chatBody(healthModel, "hi", true)
	agents, held, running := map[string]*fakeAgent{}, map[string]proto.Frame{}, map[string]<-chan apiResp{}
	for _, box := range []string{"box-a", "box-b"} {
		card := unifiedCard("host-"+box, []string{healthModel}, []string{"chat"}, func(c *proto.Card) { c.Slots = 1 })
		en := e.enroll(box, card, "")
		agents[box] = e.connectCard(box, en.token, true, &card)
		running[box] = p.callAsync(http.MethodPost, box, pathChatCompletions, chat)
		held[box] = agents[box].nextReq()
	}
	call := p.callAsync(http.MethodPost, "", pathChatCompletions, chat)
	waitFor(t, "the pool call queued", func() bool { return e.hub.Queue("box-a")+e.hub.Queue("box-b") == 1 })
	other := "box-a"
	if e.hub.Queue("box-a") == 1 {
		other = "box-b"
	}
	agents[other].avail(proto.StatePaused, proto.ReasonDrain, e.clock.Now().Add(time.Hour))
	e.waitState(other, "paused")
	e.clock.Advance(e.hub.QueueWait)
	got := recvAPI(t, call)
	if got.status != http.StatusTooManyRequests || got.hdr.Get("Retry-After") != "" {
		t.Errorf("the pool call: %d %s, Retry-After %q, want 429 and no Retry-After", got.status, got.body, got.hdr.Get("Retry-After"))
	}
	for box, f := range held {
		agents[box].answer(f.ID, "done")
		recvAPI(t, running[box]).want(t, http.StatusOK)
	}
}

// TestPauseCutLeavesNoCooldown (#229): a pool call that the agent ends for a pause leaves no mark on
// the box, and one that its engine fails does.
func TestPauseCutLeavesNoCooldown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason string
		want   int
	}{{proto.ReasonDrain, 0}, {"", 1}} {
		t.Run(fmt.Sprintf("reason %q", tc.reason), func(t *testing.T) {
			p, a := oneBox(t)
			ch := p.callAsync(http.MethodPost, "", pathChatCompletions, chatBody(healthModel, "hi", true))
			a.send(proto.Frame{T: "error", ID: a.nextReq().ID, Err: "stopped", Reason: tc.reason})
			recvAPI(t, ch).want(t, http.StatusBadGateway)
			if n := p.cooldowns(); n != tc.want {
				t.Errorf("%d cooldowns, want %d", n, tc.want)
			}
		})
	}
}

// TestPoolSaysWhenItIsBack (#229): with every box that fits a call paused, the pool's 503 gives the
// first time one of them is back.
func TestPoolSaysWhenItIsBack(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	p := &healthPool{gwEnv: e, key: issueConsumerKey(t, e)}
	agents := map[string]*fakeAgent{}
	for box, model := range map[string]string{"box-a": healthModel, "box-b": healthModel, "box-c": "other:1b"} {
		card := unifiedCard("host-"+box, []string{model}, []string{"chat"})
		en := e.enroll(box, card, "")
		agents[box] = e.connectCard(box, en.token, true, &card)
	}
	pauseFor := func(box string, d time.Duration) {
		t.Helper()
		var until time.Time
		if d > 0 {
			until = e.clock.Now().Add(d)
		}
		agents[box].avail(proto.StatePaused, proto.ReasonDrain, until)
		agents[box].settled(e.env, box)
	}
	want := func(what, model, header string) {
		t.Helper()
		got := p.callBox(http.MethodPost, "", pathChatCompletions, chatBody(model, "hi", false))
		if got.status != http.StatusServiceUnavailable || got.hdr.Get("Retry-After") != header {
			t.Errorf("%s: %d %s, Retry-After %q, want 503 and %q", what, got.status, got.body, got.hdr.Get("Retry-After"), header)
		}
	}
	pauseFor("box-a", 0)
	pauseFor("box-b", 0)
	want("no box gave a time", healthModel, "")
	pauseFor("box-a", 10*time.Minute)
	pauseFor("box-b", 5*time.Minute)
	pauseFor("box-c", time.Minute)
	want("both boxes with the model gave one", healthModel, "300")
	want("any model", unifiedModelAuto, "60")
	want("a model no box has", "absent:1b", "")
}

// TestRowCloseFails (#229): a pause that the database fails to record is recorded later, at the time
// it began, so the paused time stays out of the hours online.
func TestRowCloseFails(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	card := testCard("host")
	en := e.enroll("box-one", card, "")
	wantOnline := func(what string, want time.Duration) {
		t.Helper()
		cs, err := e.st.BoxConnStats(t.Context(), "box-one", e.clock.Now())
		if err != nil || cs.Online != want {
			t.Errorf("%s: online for %v (%v), want %v", what, cs.Online, err, want)
		}
	}
	const block = `CREATE TRIGGER no_close BEFORE UPDATE OF disconnected_at ON connections BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`
	step := func(d time.Duration) { e.clock.set(e.clock.Now().Add(d)) }

	a := e.connectCard("box-one", en.token, true, &card)
	a.settled(e.env, "box-one")
	step(time.Hour)
	e.exec(block)
	a.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	a.settled(e.env, "box-one")
	e.exec(`DROP TRIGGER no_close`)
	step(8 * time.Hour)
	a.avail(proto.StateServing, "", time.Time{})
	a.settled(e.env, "box-one")
	step(time.Hour)
	wantOnline("after a resume", 2*time.Hour)

	e.exec(block)
	a.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	a.settled(e.env, "box-one")
	e.exec(`DROP TRIGGER no_close`)
	step(8 * time.Hour)
	_ = a.ws.CloseNow()
	waitFor(t, "the last row closed", func() bool { return e.rows("connections WHERE disconnected_at IS NULL") == 0 })
	wantOnline("after a disconnect", 2*time.Hour)
}

// TestAvailOrder (#229): the state belongs to the connection and changes with avail alone.
func TestAvailOrder(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	card := testCard("host")
	en := e.enroll("box-one", card, "")
	a := e.connectCard("box-one", en.token, true, &card)
	step := func(what, want string) {
		t.Helper()
		a.settled(e.env, "box-one")
		if got, _ := e.hub.state("box-one"); got != want {
			t.Fatalf("%s: %s, want %s", what, got, want)
		}
	}
	step("a hello without a state", "online")
	a.avail(proto.StatePaused, "a-reason-from-later", time.Time{})
	step("a reason the gateway does not know", "paused")
	a.avail("resting", "", time.Time{})
	step("an unknown state while paused", "paused")
	a.send(proto.Frame{T: "avail"})
	step("an avail with no state", "paused")
	e.clock.set(e.clock.Now().Add(time.Minute)) // past CardEvery
	a.send(proto.Frame{T: "hello", Card: &card})
	step("a later hello", "paused")
	a.send(proto.Frame{T: "hello", Card: &card, Avail: availOf(proto.StateServing, "", time.Time{})})
	step("a later hello with a state", "paused")
	a.avail(proto.StateServing, "", time.Time{})
	step("a resume", "online")
	a.avail("resting", "", time.Time{})
	step("an unknown state while serving", "online")

	// The old connection's last word comes after the new one has taken its place.
	old := e.hubConn("box-one")
	b := e.connectCard("box-one", en.token, true, &card)
	waitFor(t, "the new connection", func() bool { return e.hubConn("box-one") != old })
	e.hub.setAvail(t.Context(), old, availOf(proto.StatePaused, proto.ReasonDrain, time.Time{}))
	b.settled(e.env, "box-one")
	if got, _ := e.hub.state("box-one"); got != "online" {
		t.Errorf("the replaced connection's pause left the box %s, want online", got)
	}
}

func (e *env) hubConn(box string) *agentConn {
	e.hub.mu.Lock()
	defer e.hub.mu.Unlock()
	return e.hub.boxes[box].conn
}

// TestAvailLimits (#229): a time the gateway cannot use is dropped and the state applies, and a
// flood of avail frames ends the connection.
func TestAvailLimits(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	log := &logLines{}
	e.hub.logf = log.logf
	card := testCard("host")
	en := e.enroll("box-one", card, "")
	now := e.clock.Now()
	for _, tc := range []struct {
		name  string
		until time.Time
		keep  bool
	}{
		{"an hour ahead", now.Add(time.Hour), true},
		{"a week and an hour ahead", now.Add(7*24*time.Hour + time.Hour), true},
		{"14 days ahead", now.Add(14 * 24 * time.Hour), true}, // a week's one gap that daylight saving skips
		{"16 days ahead", now.Add(16 * 24 * time.Hour), false},
		{"in the past", now.Add(-time.Minute), false},
	} {
		a := e.connectAvail("box-one", en.token, true, &card, availOf(proto.StatePaused, proto.ReasonDrain, tc.until))
		status, next := e.hub.state("box-one")
		if status != "paused" || (next != nil) != tc.keep || tc.keep && !next.Equal(tc.until) {
			t.Errorf("%s: %s until %v, want paused with the time kept: %v", tc.name, status, next, tc.keep)
		}
		_ = a.ws.CloseNow()
		waitFor(t, "box-one offline", func() bool { return !e.hub.Online("box-one") })
	}

	flooder := e.enroll("box-two", card, "")
	a := e.connectCard("box-two", flooder.token, true, &card)
	flood := func(n int) {
		for i := range n {
			a.avail([]string{proto.StatePaused, proto.StateServing}[i%2], "", time.Time{})
		}
	}
	flood(availPerMinute)
	a.settled(e.env, "box-two") // still connected
	e.clock.set(e.clock.Now().Add(time.Minute))
	flood(availPerMinute)
	a.settled(e.env, "box-two")
	flood(1)
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("the connection outlived %d avail frames in a minute", availPerMinute+1)
	}
	if got := log.closed(t, "box-two"); !strings.Contains(got, "avail") {
		t.Errorf("close line %q, want the avail frames named", got)
	}
}

// TestLastDisconnect (#229): an offline box was last seen when its connection ended, paused or not.
func TestLastDisconnect(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	card := testCard("host")
	t0 := e.clock.Now()
	drop := func(box string, a *fakeAgent) {
		t.Helper()
		_ = a.ws.CloseNow()
		waitFor(t, box+" offline and recorded", func() bool {
			cs, err := e.st.BoxConnStats(t.Context(), box, e.clock.Now())
			return err == nil && !e.hub.Online(box) && cs.Disconnected != nil && cs.Disconnected.Equal(e.clock.Now().Truncate(time.Second))
		})
	}
	seen := func(what, box string, want time.Time) {
		t.Helper()
		var c cardJSON
		e.do("GET", "/api/boxes/"+box, nil).want(t, 200).decode(t, &c)
		if c.Status != "offline" || c.LastSeen == nil || !c.LastSeen.Equal(want) {
			t.Errorf("%s: %s, last seen %v, want offline at %v", what, c.Status, c.LastSeen, want)
		}
	}

	en := e.enroll("box-one", card, "")
	a := e.connectCard("box-one", en.token, true, &card)
	e.clock.set(t0.Add(time.Hour))
	a.avail(proto.StatePaused, proto.ReasonDrain, time.Time{})
	e.waitState("box-one", "paused")
	waitFor(t, "the pause in the feed", func() bool { return e.rows("events WHERE kind='box_offline'") == 1 })
	e.clock.set(t0.Add(10 * time.Hour))
	drop("box-one", a)
	seen("paused at 1 h and gone at 10 h", "box-one", t0.Add(10*time.Hour))
	if n := e.rows("events WHERE kind='box_offline'"); n != 1 {
		t.Errorf("%d box_offline events, want the pause's alone", n)
	}

	only := e.enroll("box-two", card, "")
	b := e.connectAvail("box-two", only.token, true, &card, availOf(proto.StatePaused, proto.ReasonDrain, time.Time{}))
	e.clock.set(t0.Add(11 * time.Hour))
	drop("box-two", b)
	seen("a box that only ever connected paused", "box-two", t0.Add(11*time.Hour))

	// A gateway that crashes closes the open rows when it starts again.
	if _, err := e.st.OpenConnection(t.Context(), "box-one", t0.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}
	e.clock.set(t0.Add(13 * time.Hour))
	NewHub(context.WithoutCancel(t.Context()), e.st, e.clock.Now).Close()
	seen("a crash after a serving spell", "box-one", t0.Add(13*time.Hour))
}
