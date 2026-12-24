package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestShowcaseTakesALargePage (ADR 0064): a page with a long narrated video in it is stored and served
// whole, and one past 25 MiB is refused with the limit in the answer.
func TestShowcaseTakesALargePage(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	sev := e.enroll("sev", testCard("sev"), "")
	post := func(html string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/showcase",
			strings.NewReader(`{"slug":"long-story","title":"Long story","html":"`+html+`"}`))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+sev.ownerKey)
		return e.serve(r)
	}
	const limit = 25 << 20
	largest := "<p>" + strings.Repeat("A", limit-3)
	post(largest).want(t, http.StatusOK)
	for _, as := range []string{"preview", "download"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/showcase/long-story/"+as, nil)
		r.Host = "communitytokens.org"
		if got := e.serve(r); got.status != http.StatusOK || string(got.body) != largest {
			t.Errorf("%s: got %d with %d bytes, want 200 with %d", as, got.status, len(got.body), limit)
		}
	}
	fc.Advance(showcaseMinGap)
	post(largest+"A").wantError(t, http.StatusRequestEntityTooLarge, "25 MiB")
}
