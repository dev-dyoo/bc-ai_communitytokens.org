package gateway

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/web"
)

// TestSiteRateLimits: /api/site reports the per-key limits the proxy enforces: the defaults until
// admin rate-limit sets others, read at most once in 2 seconds, and the defaults again once
// cleared. The landing page shows these numbers.
func TestSiteRateLimits(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	type limits struct {
		PerMinute int `json:"rate_per_minute"`
		PerDay    int `json:"rate_per_day"`
	}
	site := func() limits {
		t.Helper()
		var v limits
		e.do("GET", "/api/site", nil).want(t, 200).decode(t, &v)
		return v
	}
	if got := site(); got != (limits{DefaultPerMinute, DefaultPerDay}) {
		t.Fatalf("unset: /api/site gave %+v, want %d and %d", got, DefaultPerMinute, DefaultPerDay)
	}
	e.mustAdmin("rate-limit", "30", "300")
	fc.Advance(2 * time.Second)
	if got := site(); got != (limits{30, 300}) {
		t.Errorf("set: /api/site gave %+v, want 30 and 300", got)
	}
	e.mustAdmin("rate-limit", "--clear")
	fc.Advance(2 * time.Second)
	if got := site(); got != (limits{DefaultPerMinute, DefaultPerDay}) {
		t.Errorf("cleared: /api/site gave %+v, want %d and %d", got, DefaultPerMinute, DefaultPerDay)
	}
}

// TestFAQRateLimits: the page of questions leaves the gateway with the limits that the proxy enforces written into
// its answer, so whoever has no script reads them too. While they cannot be read the sentence stays hidden.
func TestFAQRateLimits(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub, func(g *Gateway) { g.Site = web.Handler() })
	const hidden = "data-rate-line hidden"
	line := func(minute, day string) string {
		return `On this gateway that is <b data-rate-minute>` + minute + `</b> calls a minute and <b data-rate-day>` + day + `</b> a day.`
	}
	page := func() string {
		t.Helper()
		return string(e.do("GET", "/faq", nil).want(t, http.StatusOK).body)
	}
	if got := page(); !strings.Contains(got, line("120", "2,000")) || strings.Contains(got, hidden) {
		t.Error("the page lacks the limits of a gateway that set none")
	}
	e.mustAdmin("rate-limit", "600", "100000")
	fc.Advance(2 * time.Second)
	if got := page(); !strings.Contains(got, line("600", "100,000")) || strings.Contains(got, hidden) {
		t.Error("the page lacks the limits that the operator set")
	}
	fc.Advance(2 * time.Second)
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	if got := page(); !strings.Contains(got, line("", "")) || !strings.Contains(got, hidden) {
		t.Error("without the limits the page shows a sentence with holes")
	}
}
