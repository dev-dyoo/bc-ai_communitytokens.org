package gateway

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// TestBoxRelaysRetryAfter (#298): a box host's caller gets the engine's Retry-After with its 503 or
// 429 when it is whole seconds. A date, or a Retry-After on another status, stays out.
func TestBoxRelaysRetryAfter(t *testing.T) {
	e := newGatewayEnv(t, nil)
	card := unifiedCard("host-busy", []string{"qwen3:8b"}, []string{"chat"})
	en := e.enroll("box-busy", card, "")
	type answer struct {
		status int
		value  string
	}
	next := make(chan answer, 1)
	serveFakeAgent(t, e.connectCard("box-busy", en.token, true, &card), func(proto.Frame) (int, map[string]string, [][]byte) {
		a := <-next
		return a.status, map[string]string{"Content-Type": "application/json", "Retry-After": a.value},
			[][]byte{[]byte(`{"error":{"message":"server busy"}}`)}
	})
	key := issueConsumerKey(t, e)
	for _, tc := range []struct {
		answer
		want string
	}{
		{answer{http.StatusServiceUnavailable, "600"}, "600"},
		{answer{http.StatusTooManyRequests, "30"}, "30"},
		{answer{http.StatusServiceUnavailable, "Wed, 23 Dec 2026 07:28:00 GMT"}, ""},
		{answer{http.StatusInternalServerError, "600"}, ""},
	} {
		next <- tc.answer
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", bytes.NewReader(unifiedChatBody("qwen3:8b")))
		r.Host = "box-busy.communitytokens.org"
		r.Header.Set("Authorization", "Bearer "+key)
		got := e.serve(r)
		if got.status != tc.status || got.hdr.Get("Retry-After") != tc.want {
			t.Errorf("engine %d with Retry-After %q: got %d with Retry-After %q, want %d with %q",
				tc.status, tc.value, got.status, got.hdr.Get("Retry-After"), tc.status, tc.want)
		}
	}
}

// restPool is a pool of two boxes that share a model: box-busy answers every call 503, and box-good
// 200, or 500 while blip is set.
type restPool struct {
	env      *gwEnv
	clock    *fakeClock
	key      string
	busySays atomic.Value // box-busy's Retry-After, "" for none
	busyHits atomic.Int32
	blip     atomic.Bool
}

func newRestPool(t *testing.T) *restPool {
	t.Helper()
	fc := newFakeClock()
	p := &restPool{env: newGatewayEnv(t, fc, quietHub), clock: fc} // heartbeat off: the tests move the clock past 45 s
	p.busySays.Store("")
	cBusy := unifiedCard("host-busy", []string{"qwen3:8b"}, []string{"chat"})
	cGood := unifiedCard("host-good", []string{"qwen3:8b"}, []string{"chat"})
	enBusy := p.env.enroll("box-busy", cBusy, "")
	enGood := p.env.enroll("box-good", cGood, "")
	serveFakeAgent(t, p.env.connectCard("box-busy", enBusy.token, true, &cBusy), func(proto.Frame) (int, map[string]string, [][]byte) {
		p.busyHits.Add(1)
		h := map[string]string{"Content-Type": "application/json"}
		if ra, _ := p.busySays.Load().(string); ra != "" {
			h["Retry-After"] = ra
		}
		return http.StatusServiceUnavailable, h, [][]byte{[]byte(`{"error":{"message":"server busy"}}`)}
	})
	serveFakeAgent(t, p.env.connectCard("box-good", enGood.token, true, &cGood), func(proto.Frame) (int, map[string]string, [][]byte) {
		h := map[string]string{"Content-Type": "application/json"}
		if p.blip.Load() {
			return http.StatusInternalServerError, h, [][]byte{[]byte(`{"error":{"message":"blip"}}`)}
		}
		return http.StatusOK, h, [][]byte{[]byte(`{"choices":[{"message":{"content":"healthy"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)}
	})
	p.key = issueConsumerKey(t, p.env)
	return p
}

// call sends one chat to the pool.
func (p *restPool) call(t *testing.T) apiResp {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", bytes.NewReader(unifiedChatBody("qwen3:8b")))
	r.Host = "gateway.communitytokens.org"
	r.Header.Set("Authorization", "Bearer "+p.key)
	return p.env.serve(r)
}

// twoCalls sends two calls in a row, each answered by box-good: the pool rotates its candidates, so
// one of them tries box-busy first unless it is resting.
func (p *restPool) twoCalls(t *testing.T, when string) {
	t.Helper()
	for i := range 2 {
		if got := p.call(t); got.status != http.StatusOK || got.hdr.Get("X-CT-Box") != "box-good" {
			t.Fatalf("%s, call %d: got %d from %q, want 200 from box-good: %s", when, i, got.status, got.hdr.Get("X-CT-Box"), got.body)
		}
	}
}

// TestUnifiedHonoursRetryAfter (#298): a box whose engine answers 503 with Retry-After rests for
// that long in the pool, held between replicaFailCooldown and retryAfterMax, while the call fails
// over at once. A Retry-After the gateway cannot read leaves the usual replicaFailCooldown.
func TestUnifiedHonoursRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		name, value   string
		cool, retried time.Duration // still resting at cool; tried again at retried
	}{
		{"ten minutes", "600", 5 * time.Minute, 10*time.Minute + time.Second},
		{"held to the maximum", "86400", retryAfterMax - time.Second, retryAfterMax + time.Second},
		{"held to the minimum", "5", replicaFailCooldown - time.Second, replicaFailCooldown + time.Second},
		{"a date", "Wed, 23 Dec 2026 07:28:00 GMT", replicaFailCooldown - time.Second, replicaFailCooldown + time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rp := newRestPool(t)
			fc, t0, busyHits := rp.clock, rp.clock.Now(), &rp.busyHits
			rp.busySays.Store(tc.value)
			twoCalls := func(when string) { t.Helper(); rp.twoCalls(t, when) }
			twoCalls("at the start")
			if n := busyHits.Load(); n != 1 {
				t.Fatalf("box-busy got %d calls at the start, want 1", n)
			}
			fc.set(t0.Add(tc.cool))
			twoCalls("while resting")
			if n := busyHits.Load(); n != 1 {
				t.Fatalf("box-busy got %d calls by %v with Retry-After %q, want 1: it should still rest", n, tc.cool, tc.value)
			}
			fc.set(t0.Add(tc.retried))
			twoCalls("after the rest")
			if n := busyHits.Load(); n != 2 {
				t.Fatalf("box-busy got %d calls by %v with Retry-After %q, want 2: its rest should be over", n, tc.retried, tc.value)
			}
		})
	}
}

// TestUnifiedKeepsTheLongerRest (#298): a second failure on a resting box, reached because its
// healthy peer blips, leaves the longer rest in place, whether it carries no Retry-After or a
// shorter one.
func TestUnifiedKeepsTheLongerRest(t *testing.T) {
	for _, tc := range []struct{ name, second string }{
		{"no Retry-After", ""},
		{"a shorter Retry-After", "60"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newRestPool(t)
			t0 := p.clock.Now()
			hits := func(when string, want int32) {
				t.Helper()
				if n := p.busyHits.Load(); n != want {
					t.Fatalf("box-busy got %d calls %s, want %d", n, when, want)
				}
			}
			p.busySays.Store("600")
			p.twoCalls(t, "at the start")
			hits("at the start", 1)

			p.clock.set(t0.Add(time.Minute))
			p.busySays.Store(tc.second)
			p.blip.Store(true)
			if got := p.call(t); got.status != http.StatusServiceUnavailable || got.hdr.Get("X-CT-Box") != "box-busy" {
				t.Fatalf("while box-good blips: got %d from %q, want 503 from box-busy: %s", got.status, got.hdr.Get("X-CT-Box"), got.body)
			}
			hits("while box-good blips", 2)
			p.blip.Store(false)

			p.clock.set(t0.Add(5 * time.Minute))
			p.twoCalls(t, "at 5 minutes")
			hits("by 5 minutes, inside its 10-minute rest", 2)
			p.clock.set(t0.Add(10*time.Minute + time.Second))
			p.twoCalls(t, "after 10 minutes")
			hits("after its rest", 3)
		})
	}
}
