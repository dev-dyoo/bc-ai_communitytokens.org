package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

// TestUnifiedConflictIsABusyBox (#298): an engine that runs one picture at a time answers 409 to the
// next one. The pool gives that call to another box and rests the busy one as it does for a 429, and
// the 409 counts as no failure of the box. When every box is busy, the caller gets the 409.
func TestUnifiedConflictIsABusyBox(t *testing.T) {
	const busyBody = `{"error":{"message":"a visual job is already running"}}`
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	cBusy := unifiedCard("host-busy", []string{"flux-busy"}, []string{"images"})
	cFree := unifiedCard("host-free", []string{"flux-free"}, []string{"images"})
	enBusy, enFree := e.enroll("box-busy", cBusy, ""), e.enroll("box-free", cFree, "")
	jsonType := map[string]string{"Content-Type": "application/json"}

	var busyHits atomic.Int32
	var bothBusy atomic.Bool
	serveFakeAgent(t, e.connectCard("box-busy", enBusy.token, true, &cBusy), func(proto.Frame) (int, map[string]string, [][]byte) {
		busyHits.Add(1)
		return http.StatusConflict, jsonType, [][]byte{[]byte(busyBody)}
	})
	serveFakeAgent(t, e.connectCard("box-free", enFree.token, true, &cFree), func(proto.Frame) (int, map[string]string, [][]byte) {
		if bothBusy.Load() {
			return http.StatusConflict, jsonType, [][]byte{[]byte(busyBody)}
		}
		return http.StatusOK, jsonType, [][]byte{[]byte(`{"created":1,"data":[{"b64_json":"aGk="}]}`)}
	})
	key := issueConsumerKey(t, e)
	paint := func() apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/images/generations",
			strings.NewReader(`{"model":"auto","prompt":"sea","n":1}`))
		r.Host = "gateway.communitytokens.org"
		r.Header.Set("Authorization", "Bearer "+key)
		return e.serve(r)
	}
	wantFree := func(when string) {
		t.Helper()
		if got := paint(); got.status != http.StatusOK || got.hdr.Get("X-CT-Box") != "box-free" {
			t.Fatalf("%s: got %d from %q, want 200 from box-free: %s", when, got.status, got.hdr.Get("X-CT-Box"), got.body)
		}
	}

	for i := 0; i < 100 && busyHits.Load() == 0; i++ { // the pool draws its order, so call until box-busy goes first
		wantFree("while one box is busy")
	}
	if busyHits.Load() != 1 {
		t.Fatalf("box-busy got %d calls, want 1", busyHits.Load())
	}
	for range 5 {
		wantFree("while the busy box rests")
	}
	if n := busyHits.Load(); n != 1 {
		t.Fatalf("box-busy got %d calls while it rests, want 1", n)
	}
	if n := e.rows("usage WHERE box='box-busy' AND status=409 AND box_fault=0"); n != 1 {
		t.Errorf("%d ledger rows hold the 409 as no fault of box-busy, want 1", n)
	}

	bothBusy.Store(true)
	if got := paint(); got.status != http.StatusConflict || !strings.Contains(string(got.body), "already running") {
		t.Errorf("with every box busy: got %d %s, want the 409", got.status, got.body)
	}
}
