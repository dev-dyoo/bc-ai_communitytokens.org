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
			fc := newFakeClock()
			t0 := fc.Now()
			e := newGatewayEnv(t, fc, quietHub) // heartbeat off: this test moves the clock past 45 s
			cBusy := unifiedCard("host-busy", []string{"qwen3:8b"}, []string{"chat"})
			cGood := unifiedCard("host-good", []string{"qwen3:8b"}, []string{"chat"})
			enBusy := e.enroll("box-busy", cBusy, "")
			enGood := e.enroll("box-good", cGood, "")
			var busyHits atomic.Int32
			serveFakeAgent(t, e.connectCard("box-busy", enBusy.token, true, &cBusy), func(proto.Frame) (int, map[string]string, [][]byte) {
				busyHits.Add(1)
				return http.StatusServiceUnavailable, map[string]string{"Content-Type": "application/json", "Retry-After": tc.value},
					[][]byte{[]byte(`{"error":{"message":"server busy"}}`)}
			})
			serveFakeAgent(t, e.connectCard("box-good", enGood.token, true, &cGood), func(proto.Frame) (int, map[string]string, [][]byte) {
				return http.StatusOK, map[string]string{"Content-Type": "application/json"},
					[][]byte{[]byte(`{"choices":[{"message":{"content":"healthy"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)}
			})
			key := issueConsumerKey(t, e)
			// Two calls in a row: the pool rotates its candidates, so one of them tries box-busy first
			// unless it is resting.
			twoCalls := func(when string) {
				t.Helper()
				for i := range 2 {
					r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", bytes.NewReader(unifiedChatBody("qwen3:8b")))
					r.Host = "gateway.communitytokens.org"
					r.Header.Set("Authorization", "Bearer "+key)
					if got := e.serve(r); got.status != http.StatusOK || got.hdr.Get("X-CT-Box") != "box-good" {
						t.Fatalf("%s, call %d: got %d from %q, want 200 from box-good: %s", when, i, got.status, got.hdr.Get("X-CT-Box"), got.body)
					}
				}
			}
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
