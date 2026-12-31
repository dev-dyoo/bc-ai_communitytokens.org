package agent

import (
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// heldCall runs the agent with a drain channel and one call in flight, which front holds.
func heldCall(t *testing.T) (c *gwConn, front *frontEngine, drain func(), stop func() error) {
	t.Helper()
	eng, gw := newStubEngine(t), newFakeGateway(t)
	front = newFrontEngine(t, eng)
	env, _ := newTestEnv(t, "")
	saveTestConfig(t, env, gw.srv.URL, front.srv.URL, "qwen2.5:0.5b")
	drain, stop = startDrainable(t, env)
	c = gw.next(t)
	front.hold.Store(true)
	c.send(proto.Frame{T: "req", ID: 1, Method: "POST", Path: "/v1/chat/completions",
		Body: []byte(chatJSON("qwen2.5:0.5b", "hi", false)), Header: map[string]string{"Content-Type": "application/json"}})
	front.waitHeld(t)
	return c, front, drain, stop
}

// TestDrainSendsAvail (#229): a drain tells the gateway that the box is paused, for a drain, with no
// time it is back. A call that still arrives gets 503 with Retry-After, and the call in flight
// finishes. The connection's end carries no second avail. The order of the avail and the first refusal,
// microseconds apart, shows in sendAvail's place in shutDown alone.
func TestDrainSendsAvail(t *testing.T) {
	c, front, drain, stop := heldCall(t)
	drain()
	select {
	case f := <-c.avails:
		if f.Avail == nil || *f.Avail != (proto.Avail{State: proto.StatePaused, Reason: proto.ReasonDrain}) {
			t.Errorf("avail %+v, want paused for a drain with no time", f.Avail)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the drain sent no avail frame")
	}
	// The agent refuses calls once the avail is out, so one that arrives in between is served.
	front.hold.Store(false) // for the calls to come; the first stays held
	refused := false
	for id := uint64(2); id < 50 && !refused; id++ {
		a := c.do(id, "POST", "/v1/chat/completions", chatJSON("qwen2.5:0.5b", "late", false))
		switch a.head.Status {
		case 200:
		case 503:
			refused = true
			if got := a.head.Header["Retry-After"]; got != "30" {
				t.Errorf("Retry-After %q on a refusal during a drain, want 30", got)
			}
		default:
			t.Fatalf("a call during the drain: %+v", a)
		}
	}
	if !refused {
		t.Error("the draining agent refused none of 48 calls")
	}
	front.unhold()
	if a := c.collect(1); a.head.Status != 200 || a.last.T != "end" {
		t.Errorf("the call in flight: %+v", a)
	}
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection stayed open after the drain")
	}
	if n := len(c.avails); n != 0 {
		t.Errorf("%d more avail frames", n)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestStopSendsNone: a stop at once closes the connection with no avail frame, as it always has.
func TestStopSendsNone(t *testing.T) {
	c, _, _, stop := heldCall(t)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection stayed open after the stop")
	}
	if n := len(c.avails); n != 0 {
		t.Errorf("a stop at once sent %d avail frames", n)
	}
}
