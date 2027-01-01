package gateway

import (
	"bytes"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// fullPool is a gateway with two boxes of one slot each, both taken by a call that stays: held is its ID at each box.
// ask sends a call to the pool.
func fullPool(t *testing.T) (e *gwEnv, fc *fakeClock, agents map[string]*fakeAgent, held map[string]uint64, ask func() <-chan apiResp) {
	t.Helper()
	fc = newFakeClock()
	e = newGatewayEnv(t, fc)
	e.hub.PingEvery = 0 // these tests move the clock past the heartbeat
	key := issueConsumerKey(t, e)
	ask = func() <-chan apiResp {
		ch := make(chan apiResp, 1)
		go func() {
			r := httptest.NewRequestWithContext(t.Context(), "POST", "/v1/chat/completions", bytes.NewReader(unifiedChatBody("qwen3:8b")))
			r.Host = "gateway.communitytokens.org"
			r.Header.Set("Authorization", "Bearer "+key)
			ch <- e.serve(r)
		}()
		return ch
	}
	agents, held = map[string]*fakeAgent{}, map[string]uint64{}
	for _, name := range []string{"box-one", "box-two"} {
		c := unifiedCard(name, []string{"qwen3:8b"}, []string{"chat"}, func(c *proto.Card) { c.Slots = 1 })
		agents[name] = e.connectCard(name, e.enroll(name, c, "").token, true, &c)
	}
	ask()
	ask()
	for name, a := range agents { // each answer has begun, so its call stays on its box
		id := a.nextReq().ID
		held[name] = id
		a.send(proto.Frame{T: "head", ID: id, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
			proto.Frame{T: "body", ID: id, Body: []byte("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n")})
	}
	return e, fc, agents, held, ask
}

// queued waits until one call is in a box's queue, and returns the box.
func queued(t *testing.T, e *gwEnv) string {
	t.Helper()
	in := ""
	waitFor(t, "a call in a queue", func() bool {
		for _, name := range []string{"box-one", "box-two"} {
			if e.hub.Queue(name) == 1 {
				in = name
			}
		}
		return in != ""
	})
	return in
}

func poolAnswer(t *testing.T, ch <-chan apiResp) apiResp {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("the pool call had no answer within 5 s")
		return apiResp{}
	}
}

// TestPoolWaitsOnce: a pool call waits 90 s in all for a slot, however many boxes are full.
func TestPoolWaitsOnce(t *testing.T) {
	t.Parallel()
	e, fc, _, _, ask := fullPool(t)
	third := ask()
	queued(t, e)
	fc.Advance(89 * time.Second)
	select {
	case r := <-third:
		t.Fatalf("left the queue before 90 s: %d %s", r.status, r.body)
	case <-time.After(100 * time.Millisecond):
	}
	fc.Advance(2 * time.Second)
	if r := poolAnswer(t, third); r.status != 429 || !bytes.Contains(r.body, []byte("box busy")) {
		t.Fatalf("after 91 s: %d %s, want 429 box busy", r.status, r.body)
	}
}

// TestPoolWaitCarriesOver: a call whose box leaves after 60 s in its queue has 30 s left at the next one.
func TestPoolWaitCarriesOver(t *testing.T) {
	t.Parallel()
	e, fc, agents, _, ask := fullPool(t)
	third := ask()
	first := queued(t, e)
	other := map[string]string{"box-one": "box-two", "box-two": "box-one"}[first]
	fc.Advance(60 * time.Second)
	_ = agents[first].ws.CloseNow()
	// The held call ends with the box and its slot goes to the waiter, who finds the box gone and moves on.
	waitFor(t, "the call in the other box's queue", func() bool { return e.hub.Queue(other) == 1 })
	fc.Advance(29 * time.Second)
	select {
	case r := <-third:
		t.Fatalf("left before its 90 s were up: %d %s", r.status, r.body)
	case <-time.After(100 * time.Millisecond):
	}
	fc.Advance(2 * time.Second)
	if r := poolAnswer(t, third); r.status != 429 {
		t.Fatalf("after 91 s: %d %s, want 429", r.status, r.body)
	}
}

// TestPoolTakesAFreeBoxAtTheEnd: a call that has waited its 90 s at one box still gets a slot that is free at another.
func TestPoolTakesAFreeBoxAtTheEnd(t *testing.T) {
	t.Parallel()
	e, fc, agents, held, ask := fullPool(t)
	third := ask()
	other := map[string]string{"box-one": "box-two", "box-two": "box-one"}[queued(t, e)]
	agents[other].send(proto.Frame{T: "end", ID: held[other]})
	waitFor(t, "the other box's slot to come back", func() bool {
		e.hub.mu.Lock()
		defer e.hub.mu.Unlock()
		return e.hub.boxes[other].running == 0
	})
	fc.Advance(91 * time.Second)
	agents[other].answer(agents[other].nextReq().ID, "hello")
	if r := poolAnswer(t, third); r.status != 200 || r.hdr.Get("X-CT-Box") != other {
		t.Fatalf("%d from %q: %s, want 200 from %s", r.status, r.hdr.Get("X-CT-Box"), r.body, other)
	}
}
