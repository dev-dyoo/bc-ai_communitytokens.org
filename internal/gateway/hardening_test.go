package gateway

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/past5/communitytokens.org/web"
)

// TestTrustedProxiesClientIP (#512): when trusted proxy CIDRs are configured, clientIP peels
// trusted proxy addresses off X-Forwarded-For from right to left while refusing spoofed addresses
// from untrusted peers.
func TestTrustedProxiesClientIP(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	if err := e.gw.SetTrustedProxies([]string{"172.31.0.0/16", "2001:db8:1::/48", "198.51.100.20"}); err != nil {
		t.Fatalf("SetTrustedProxies: %v", err)
	}
	for _, tc := range []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{
			name:   "alb hop behind caddy",
			remote: "127.0.0.1:5555",
			xff:    []string{"203.0.113.5, 172.31.12.34"},
			want:   "203.0.113.5",
		},
		{
			name:   "spoofed left entry ignored",
			remote: "127.0.0.1:5555",
			xff:    []string{"1.2.3.4, 203.0.113.5, 172.31.12.34"},
			want:   "203.0.113.5",
		},
		{
			name:   "direct attacker forging trusted vpc ip cannot spoof",
			remote: "127.0.0.1:5555",
			xff:    []string{"1.2.3.4, 172.31.12.34, 198.51.100.9"},
			want:   "198.51.100.9",
		},
		{
			name:   "multiple trusted hops peeled right to left",
			remote: "127.0.0.1:5555",
			xff:    []string{"1.2.3.4, 203.0.113.8, 198.51.100.20, 172.31.0.10"},
			want:   "203.0.113.8",
		},
		{
			name:   "multiple X-Forwarded-For headers joined in order",
			remote: "127.0.0.1:5555",
			xff:    []string{"1.2.3.4", "203.0.113.11, 172.31.2.3"},
			want:   "203.0.113.11",
		},
		{
			name:   "ipv6 trusted proxy peeled",
			remote: "[::1]:5555",
			xff:    []string{"2001:db8:2::9, 2001:db8:1::5"},
			want:   "2001:db8:2::9",
		},
		{
			name:   "all entries trusted returns leftmost trusted hop",
			remote: "127.0.0.1:5555",
			xff:    []string{"172.31.12.34"},
			want:   "172.31.12.34",
		},
		{
			name:   "direct trusted peer without caddy",
			remote: "172.31.12.34:44321",
			xff:    []string{"1.2.3.4, 203.0.113.42"},
			want:   "203.0.113.42",
		},
		{
			name:   "untrusted direct peer ignores X-Forwarded-For",
			remote: "198.51.100.7:4444",
			xff:    []string{"203.0.113.5, 172.31.12.34"},
			want:   "198.51.100.7",
		},
		{
			name:   "invalid entry stops walk safely",
			remote: "127.0.0.1:5555",
			xff:    []string{"203.0.113.5, not-an-ip, 172.31.12.34"},
			want:   "172.31.12.34",
		},
		{
			name:   "invalid rightmost entry falls back to peer",
			remote: "127.0.0.1:5555",
			xff:    []string{"203.0.113.5, bogus"},
			want:   "127.0.0.1",
		},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/site", nil)
		r.RemoteAddr = tc.remote
		for _, v := range tc.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := e.gw.clientIP(r); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// A range of everybody would let anybody name any address.
	for _, bad := range []string{"not-a-cidr", "172.31.0.0/33", "203.0.113.1/abc", "0.0.0.0/0", "::/0", "::ffff:0.0.0.0/90", "::ffff:0.0.0.0/96"} {
		if err := e.gw.SetTrustedProxies([]string{bad}); err == nil {
			t.Errorf("SetTrustedProxies(%q) succeeded, want error", bad)
		}
	}

	// End-to-end key minting: two real clients behind the same ALB IP have separate limits, while
	// one client routed across rotating ALB IPs shares one limit.
	for i := 0; i < 5; i++ {
		albIP := fmt.Sprintf("172.31.0.%d", i+10)
		e.do("POST", "/api/keys", map[string]any{"accept": true},
			"X-Forwarded-For", "203.0.113.50, "+albIP).want(t, http.StatusOK)
	}
	e.do("POST", "/api/keys", map[string]any{"accept": true},
		"X-Forwarded-For", "203.0.113.50, 172.31.9.9").want(t, http.StatusTooManyRequests)
	e.do("POST", "/api/keys", map[string]any{"accept": true},
		"X-Forwarded-For", "203.0.113.51, 172.31.0.10").want(t, http.StatusOK)
}

// TestTrustedProxySpellings: the ways in which proxies and people write an address all name the same one, and a
// zone, which a caller could make as long as they like, is no part of it.
func TestTrustedProxySpellings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ trusted, xff, want string }{
		{"172.31.0.0/16", "203.0.113.5:61000, 172.31.0.9:443", "203.0.113.5"},
		{"172.31.0.0/16", "[2001:db8::7]:61000, 172.31.0.9", "2001:db8::7"},
		{"::ffff:172.31.0.0/112", "203.0.113.5, 172.31.0.9", "203.0.113.5"},
		{"::ffff:172.31.0.9", "203.0.113.5, 172.31.0.9", "203.0.113.5"},
		{"127.0.0.1", "203.0.113.5, 127.0.0.1", "203.0.113.5"}, // a tunnel on the gateway's own computer
		{"", "fe80::1%" + strings.Repeat("x", 60000), "fe80::1"},
	} {
		g := new(Gateway)
		if err := g.SetTrustedProxies([]string{tc.trusted}); err != nil {
			t.Fatalf("trusted %q: %v", tc.trusted, err)
		}
		r := atHost(t, "GET", "communitytokens.org", "/", tc.xff)
		if got := g.clientIP(r); got != tc.want {
			t.Errorf("trusted %q, %.60s: %.60s, want %s", tc.trusted, tc.xff, got, tc.want)
		}
	}
}

// TestProxyNoticed: callers who all arrive under a proxy's address share one limit, so the journal says it, once.
// Serial: it reads the process's log.
func TestProxyNoticed(t *testing.T) {
	for _, tc := range []struct {
		name, trusted, xff string
		lines              int
	}{
		{"a proxy in front that nobody named", "", "172.31.0.9", 1},
		{"named here and unknown to Caddy", "198.51.100.0/24", "198.51.100.20", 1},
		{"a tunnel on the same computer", "", "127.0.0.1", 1},
		{"a visitor", "", "203.0.113.5", 0},
		{"a visitor through a proxy that both know", "172.31.0.0/16", "203.0.113.5, 172.31.0.9", 0},
		{"no Caddy in front", "", "", 0},
	} {
		var out bytes.Buffer
		log.SetOutput(&out)
		g := new(Gateway)
		if err := g.SetTrustedProxies([]string{tc.trusted}); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			r := atHost(t, "GET", "communitytokens.org", "/", tc.xff)
			if tc.xff == "" {
				r.Header.Del("X-Forwarded-For")
			}
			g.clientNetwork(r)
		}
		log.SetOutput(os.Stderr)
		if n := strings.Count(out.String(), "CT_TRUSTED_PROXIES"); n != tc.lines {
			t.Errorf("%s: %d lines in the journal, want %d: %s", tc.name, n, tc.lines, out.String())
		}
	}
}

// TestDeskBehindProxy: the desk counts the tries of whoever stands behind the proxy in front, each on their own.
func TestDeskBehindProxy(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), func(g *Gateway) { g.ShowcaseEntries = true })
	if err := e.gw.SetTrustedProxies([]string{"172.31.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	try := func(addr string) int {
		r := atHost(t, "POST", "steward.communitytokens.org", "/sign-in/start", addr+", 172.31.0.9")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		return e.serve(r).status
	}
	for n := range deskTriesPerMinute + 1 {
		if refused := try("203.0.113.5") == http.StatusTooManyRequests; refused != (n == deskTriesPerMinute) {
			t.Fatalf("try %d: refused %v", n+1, refused)
		}
	}
	if got := try("203.0.113.6"); got == http.StatusTooManyRequests {
		t.Error("somebody else behind the same proxy was refused")
	}
}

// TestFloodTable (#512): a bucket refills with time, says how long to wait, and the table keeps to its size:
// the address that has been away longest makes room, and one that keeps asking stays.
func TestFloodTable(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	l := newFloodTable(64)
	const perMinute = 60
	for i := range perMinute {
		if wait := l.spend("203.0.113.1", t0, perMinute, 1); wait != 0 {
			t.Fatalf("call %d: got wait %v, want 0", i+1, wait)
		}
	}
	if wait := l.spend("203.0.113.1", t0, perMinute, 1); wait != time.Second {
		t.Fatalf("the call after the last: got wait %v, want 1s", wait)
	}
	if wait := l.spend("203.0.113.1", t0, perMinute, 20); wait != 20*time.Second {
		t.Fatalf("a dear request: got wait %v, want 20s", wait)
	}
	if wait := l.spend("203.0.113.1", t0.Add(time.Second), perMinute, 1); wait != 0 {
		t.Fatalf("a second later: got wait %v, want 0", wait)
	}
	if wait := l.spend("203.0.113.1", t0.Add(time.Second), perMinute, 1); wait == 0 {
		t.Fatal("a second later the second call passed too")
	}
	// What costs more than a whole minute waits for a full bucket, and then passes.
	if wait := l.spend("203.0.113.2", t0, 10, 20); wait != 0 {
		t.Fatalf("a dear request on a full small bucket: got wait %v, want 0", wait)
	}

	// 500 more addresses come by, while the first keeps asking.
	for i := range 500 {
		l.spend(fmt.Sprintf("198.51.%d.%d", i/250, i%250), t0.Add(time.Second), perMinute, 1)
		if l.spend("203.0.113.1", t0.Add(time.Second), perMinute, 1) == 0 {
			t.Fatalf("after %d other addresses the spent one started afresh", i+1)
		}
		if n := l.size(); n > 64 {
			t.Fatalf("after %d addresses the table holds %d, over its 64", i+1, n)
		}
	}
}

// from is an address with X-Forwarded-For as Caddy writes it, for do.
func from(addr string) []string { return []string{"X-Forwarded-For", addr} }

// atHost is a request to one of the gateway's hosts, as Caddy hands it over.
func atHost(t *testing.T, method, host, path, addr string) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, "http://"+host+path, nil)
	r.RemoteAddr = "127.0.0.1:1024"
	r.Header.Set("X-Forwarded-For", addr)
	return r
}

// TestFloodPrices (#512, ADR 0102): a network address has so many calls a minute. A file of a page costs it a
// tenth of a call and a program 20 calls, so a visitor hardly spends anything and nobody asks without end.
func TestFloodPrices(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ct-agent-linux-arm64"), []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newGatewayEnv(t, fc, quietHub, func(g *Gateway) { g.DLDir, g.Site, g.Chat, g.ShowcaseEntries = dir, web.Handler(), web.Chat(), true })
	e.mustAdmin("ip-rate", "60")
	const apex, unified, box, desk = "communitytokens.org", "gateway.communitytokens.org", "maple.communitytokens.org", "steward.communitytokens.org"
	for i, tc := range []struct {
		name, method, host, path string
		pass                     int // requests of a minute, from an address that asks for this alone
	}{
		{"an API read", "GET", apex, "/api/heroes", 60},
		{"the ledger", "GET", apex, "/api/ledger", 60},
		{"the boxes, which open pages ask for", "GET", apex, "/api/boxes", 120},
		{"the latest events", "GET", apex, "/api/activity", 120},
		{"the figures, out of memory", "GET", apex, "/api/stats", 600},
		{"a post to the same address as a cheap read", "POST", apex, "/api/banter", 60},
		{"a page that is written for each visitor", "GET", apex, "/", 60},
		{"a pool call", "POST", apex, "/v1/chat/completions", 60},
		{"a pool call on the gateway's own host", "POST", unified, "/v1/chat/completions", 60},
		{"a call to a box", "POST", box, "/v1/chat/completions", 60},
		{"a box's page", "GET", box, "/", 60},
		{"the desk", "GET", desk, "/", 60},
		{"an agent", "GET", apex, "/agent/connect", 60},
		{"a shared tab", "GET", apex, "/agent/browser", 60},
		{"an Execution Node", "GET", apex, "/exec/connect", 60},
		{"a style sheet", "GET", apex, "/style.css", 600},
		{"a picture", "GET", apex, "/img/logo.png", 600},
		{"a file of the messenger", "GET", apex, "/_/messenger.js", 600},
		{"an address that leads nowhere", "GET", apex, "/nowhere", 600},
		{"a program", "GET", apex, "/dl/ct-agent-linux-arm64", 3},
		{"the model runner of a shared tab", "GET", apex, "/vendor/web-llm.js", 3},
	} {
		addr := fmt.Sprintf("203.0.113.%d", i+1)
		for n := range tc.pass {
			if got := e.serve(atHost(t, tc.method, tc.host, tc.path, addr)); got.status == http.StatusTooManyRequests {
				t.Errorf("%s: request %d met 429, want %d to pass", tc.name, n+1, tc.pass)
				break
			}
		}
		got := e.serve(atHost(t, tc.method, tc.host, tc.path, addr))
		got.wantError(t, http.StatusTooManyRequests, "rate limit exceeded")
		if s, err := strconv.Atoi(got.hdr.Get("Retry-After")); err != nil || s < 1 {
			t.Errorf("%s: Retry-After = %q, want whole seconds", tc.name, got.hdr.Get("Retry-After"))
		}
	}
	// Another address has its own count, and time gives a call back.
	e.do("GET", "/api/heroes", nil, from("198.51.100.1")...).want(t, http.StatusOK)
	fc.set(fc.Now().Add(time.Second))
	e.do("GET", "/api/heroes", nil, from("203.0.113.1")...).want(t, http.StatusOK)
	e.do("GET", "/api/heroes", nil, from("203.0.113.1")...).want(t, http.StatusTooManyRequests)
	// Caddy's question about a certificate stands outside.
	req, err := http.NewRequestWithContext(t.Context(), "GET", e.internal.URL+"/internal/tls-ask?domain=communitytokens.org", nil)
	if err != nil {
		t.Fatal(err)
	}
	doReq(t, req).want(t, http.StatusOK)
}

// TestIPRateSwitch (#512): admin ip-rate changes the limit without a restart, and --clear goes back to the default.
func TestIPRateSwitch(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	for _, bad := range [][]string{{"ip-rate"}, {"ip-rate", "5"}, {"ip-rate", "60001"}, {"ip-rate", "abc"}} {
		if _, err := e.admin(bad...); err == nil {
			t.Errorf("admin %v succeeded, want error", bad)
		}
	}
	reads := func(addr string, n int) (passed int) {
		for range n {
			if e.serve(atHost(t, "GET", "communitytokens.org", "/api/badges", addr)).status == http.StatusOK {
				passed++
			}
		}
		return passed
	}
	if got := reads("203.0.113.1", 20); got != 20 {
		t.Fatalf("under the default %d of 20 reads passed", got)
	}
	if out := e.mustAdmin("ip-rate", "12"); !strings.Contains(out, "12") {
		t.Errorf("admin ip-rate 12 says %q", out)
	}
	fc.set(fc.Now().Add(capTTL))
	if got := reads("203.0.113.2", 20); got != 12 {
		t.Errorf("under ip-rate 12, %d of 20 reads passed, want 12", got)
	}
	if out := e.mustAdmin("ip-rate", "--clear"); !strings.Contains(out, strconv.Itoa(DefaultIPRatePerMinute)) {
		t.Errorf("admin ip-rate --clear says %q", out)
	}
	fc.set(fc.Now().Add(capTTL))
	if got := reads("203.0.113.3", DefaultIPRatePerMinute+1); got != DefaultIPRatePerMinute {
		t.Errorf("under the default %d reads passed, want %d", got, DefaultIPRatePerMinute)
	}
}

// TestIPRateReadFails: when the database cannot say what ip-rate is, the last value holds, and the next requests
// do not each ask it again.
func TestIPRateReadFails(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	e.mustAdmin("ip-rate", "77")
	if got := e.gw.ipRateNow(t.Context()); got != 77 {
		t.Fatalf("ip-rate = %d, want 77", got)
	}
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	fc.set(fc.Now().Add(capTTL))
	if got := e.gw.ipRateNow(t.Context()); got != 77 {
		t.Errorf("with the database gone ip-rate = %d, want 77", got)
	}
	if !e.gw.ipRateAt.Equal(fc.Now()) {
		t.Errorf("the failed read left the time of the last read at %v, so every request reads again", e.gw.ipRateAt)
	}
	// A slow read holds up nobody else.
	fc.set(fc.Now().Add(capTTL))
	e.gw.ipRateMu.Lock()
	defer e.gw.ipRateMu.Unlock()
	got := make(chan int, 1)
	go func() { got <- e.gw.ipRateNow(t.Context()) }()
	select {
	case n := <-got:
		if n != 77 {
			t.Errorf("while another request reads, ip-rate = %d, want 77", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a request waited for another one's read of ip-rate")
	}
}

// TestFloodAnswersOtherSites (ADR 0065, ADR 0060): a page of another site can read a refusal, and its browser's
// question before a call is always answered.
func TestFloodAnswersOtherSites(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), quietHub)
	e.mustAdmin("ip-rate", "10")
	for i, tc := range []struct{ host, path, origin string }{
		{"gateway.communitytokens.org", "/v1/models", "*"},
		{"communitytokens.org", "/v1/models", "*"},
		{"maple.communitytokens.org", "/v1/models", "https://communitytokens.org"},
		{"communitytokens.org", "/api/boxes", "*"},
	} {
		addr := fmt.Sprintf("203.0.113.%d", i+1)
		var got apiResp
		for range 21 { // the boxes cost half a call
			got = e.serve(atHost(t, "GET", tc.host, tc.path, addr))
		}
		got.want(t, http.StatusTooManyRequests)
		if o := got.hdr.Get("Access-Control-Allow-Origin"); o != tc.origin {
			t.Errorf("a refusal at %s%s: Access-Control-Allow-Origin = %q, want %q", tc.host, tc.path, o, tc.origin)
		}
		if x := got.hdr.Get("Access-Control-Expose-Headers"); !strings.Contains(x, "Retry-After") {
			t.Errorf("a refusal at %s%s exposes %q, and a page needs Retry-After", tc.host, tc.path, x)
		}
		if !strings.HasPrefix(tc.path, "/v1/") {
			continue
		}
		for range 20 {
			ask := e.serve(atHost(t, "OPTIONS", tc.host, tc.path, addr)).want(t, http.StatusNoContent)
			if o := ask.hdr.Get("Access-Control-Allow-Origin"); o != tc.origin {
				t.Fatalf("a preflight at %s: Access-Control-Allow-Origin = %q, want %q", tc.host, o, tc.origin)
			}
		}
	}
	// The desk and the site's other answers are for their own pages.
	for range 11 {
		e.serve(atHost(t, "GET", "communitytokens.org", "/api/badges", "203.0.113.50"))
	}
	if o := e.serve(atHost(t, "GET", "communitytokens.org", "/api/badges", "203.0.113.50")).hdr.Get("Access-Control-Allow-Origin"); o != "" {
		t.Errorf("a refusal at /api/badges allows %q", o)
	}
}

// TestCheapRoutesExist: a route that gets another pattern would cost a whole call without a word.
func TestCheapRoutesExist(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	for route := range cheap {
		path := strings.TrimPrefix(route, "GET ")
		if path == "/" { // which itself is the landing page
			path = "/style.css"
		}
		if _, got := e.gw.mux.Handler(atHost(t, "GET", "communitytokens.org", path, "203.0.113.1")); got != route {
			t.Errorf("%s leads to the route %q", route, got)
		}
	}
}

// TestLimitsCountNetworks: an IPv6 network of 64 bits is one customer, so every limit counts its addresses as
// one, and the network next door as another.
func TestLimitsCountNetworks(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	e.mustAdmin("ip-rate", "30")
	v6 := func(network, n int) string { return fmt.Sprintf("2001:db8:0:%x::%x", network, n+1) }
	passed := 0
	for n := range 40 {
		if e.serve(atHost(t, "GET", "communitytokens.org", "/api/badges", v6(1, n))).status == http.StatusOK {
			passed++
		}
	}
	if passed != 30 {
		t.Errorf("%d reads passed from 40 addresses of one network, want 30", passed)
	}
	e.serve(atHost(t, "GET", "communitytokens.org", "/api/badges", v6(2, 0))).want(t, http.StatusOK)

	// Keys an hour, counted from the database.
	for n := range 6 {
		want := http.StatusOK
		if n == 5 {
			want = http.StatusTooManyRequests
		}
		e.do("POST", "/api/keys", map[string]any{"accept": true}, from(v6(3, n))...).want(t, want)
	}
	// Starts for a new box with an owner key in place of an invite.
	for n := range enrollUninvitedIPPerMinute + 1 {
		got := e.do("POST", "/api/enroll/start", map[string]any{"box": "maple-box", "owner_key": "ctk_wrong"}, from(v6(4, n))...)
		if refused := got.status == http.StatusTooManyRequests; refused != (n == enrollUninvitedIPPerMinute) {
			t.Fatalf("start %d from one network: %d %s", n+1, got.status, got.body)
		}
	}
}

// TestLimitsUseTheNetwork: a limit that counted clientIP itself would let one IPv6 network pass it, so the other
// files of this package know clientNetwork alone.
func TestLimitsUseTheNetwork(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "hardening.go" {
			continue
		}
		src, err := os.ReadFile(f) //nolint:gosec // G304: a file of this package
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(src, []byte("clientIP")) {
			t.Errorf("%s uses clientIP: count by clientNetwork", f)
		}
	}
}

// TestOpenRequestsPerNetwork (ADR 0102): a network may have so many requests open, so one that holds its requests
// open leaves the gateway to everybody else. The next one is refused before its body is read.
func TestOpenRequestsPerNetwork(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock(), func(g *Gateway) { g.open.most = 3 })
	post := func(addr string, body io.Reader) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "http://communitytokens.org/api/keys", body)
		r.RemoteAddr = "127.0.0.1:1024"
		r.Header.Set("X-Forwarded-For", addr)
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	hold := func(addr string) (end func()) {
		body, sender := io.Pipe()
		done := make(chan apiResp, 1)
		go func() {
			got := e.serve(post(addr, body))
			_ = body.Close() // so that the write below fails when nobody reads it
			done <- got
		}()
		if _, err := sender.Write([]byte("{")); err != nil { // returns once it is read
			t.Fatalf("a request from %s: %v, %s", addr, err, (<-done).body)
		}
		return func() {
			_ = sender.Close()
			(<-done).want(t, http.StatusBadRequest)
		}
	}
	ends := []func(){hold("2001:db8::1"), hold("2001:db8::2"), hold("2001:db8::3")}
	unread := &bodyAfter{Reader: bytes.NewReader([]byte("{}")), first: func() { t.Error("a refused request's body was read") }}
	got := e.serve(post("2001:db8::4", unread))
	got.wantError(t, http.StatusTooManyRequests, "rate limit exceeded")
	if got.hdr.Get("Retry-After") == "" {
		t.Error("a refusal has no Retry-After")
	}
	e.serve(atHost(t, "GET", "communitytokens.org", "/api/site", "2001:db8:0:1::1")).want(t, http.StatusOK)
	ends[0]()
	ends[0] = hold("2001:db8::5")
	for _, end := range ends {
		end()
	}
	if n := len(e.gw.open.by); n != 0 {
		t.Errorf("with every request answered the count holds %d networks", n)
	}
}

// TestOpenRequestsShared (ADR 0102): the fuller the gateway, the fewer requests a network may have open, so a few
// networks that hold on to all they get leave places for whoever comes next.
func TestOpenRequestsShared(t *testing.T) {
	t.Parallel()
	const places = 7680 // of 8,192 connections
	fill := func(o *openRequests, network string) (n int) {
		for o.begin(network) != nil {
			n++
		}
		return n
	}
	alone := &openRequests{most: openPerNetwork, places: places}
	if n := fill(alone, "203.0.113.1"); n < 800 {
		t.Errorf("a network alone has %d open, want 800", n)
	}
	for _, tc := range []struct{ holders, left int }{{8, 300}, {32, 15}, {48, 1}} {
		o := &openRequests{most: openPerNetwork, places: places}
		for n := range tc.holders {
			fill(o, fmt.Sprintf("2001:db8:0:%x::/64", n))
		}
		if n := fill(o, "203.0.113.1"); n < tc.left {
			t.Errorf("after %d networks took all they get, a visitor has %d open, want %d", tc.holders, n, tc.left)
		} else {
			t.Logf("after %d networks a visitor has %d open, all together %d", tc.holders, n, o.total)
		}
		for n := range 10000 { // whoever comes, the places are enough
			o.begin(fmt.Sprintf("198.51.%d.%d", n/250, n%250))
		}
		if o.total > places {
			t.Errorf("%d are open, and there are %d places", o.total, places)
		}
	}
	// What ends makes room again.
	o := &openRequests{most: 2, places: places}
	end := o.begin("203.0.113.1")
	end()
	if o.total != 0 || len(o.by) != 0 {
		t.Errorf("with every request answered the count says %d", o.total)
	}
}

// TestHeldBodies (ADR 0102): the gateway keeps a body in memory until its call is answered, so what the bodies of all
// calls hold has a limit, and a network that sends large ones leaves room for the others.
func TestHeldBodies(t *testing.T) {
	t.Parallel()
	const most = 1 << 20
	e := newGatewayEnv(t, newFakeClock(), func(g *Gateway) { g.held.most = most })
	post := func(host, addr, key string, body io.Reader) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "http://"+host+"/v1/chat/completions", body)
		r.RemoteAddr = "127.0.0.1:1024"
		r.Header.Set("X-Forwarded-For", addr)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		return r
	}
	const unified = "gateway.communitytokens.org"
	key := func(addr string) string {
		var k keyResp
		e.do("POST", "/api/keys", map[string]any{"accept": true}, from(addr)...).want(t, http.StatusOK).decode(t, &k)
		return k.Key
	}
	hog, visitor := key("203.0.113.66"), key("198.51.100.9")
	body, sender := io.Pipe()
	done := make(chan apiResp, 1)
	go func() {
		got := e.serve(post(unified, "203.0.113.66", hog, body))
		_ = body.Close()
		done <- got
	}()
	if _, err := sender.Write(bytes.Repeat([]byte(" "), 400<<10)); err != nil {
		t.Fatal(err)
	}
	// The network holds 400 KiB of 1 MiB. 200 more are over half, and another network has its own share.
	large := func() io.Reader { return strings.NewReader(strings.Repeat(" ", 200<<10)) }
	card := testCard("maple-host")
	b := e.enroll("maple", card, "")
	e.connectCard("maple", b.token, true, &card)
	for _, host := range []string{unified, "maple.communitytokens.org"} {
		got := e.serve(post(host, "203.0.113.66", hog, large()))
		got.wantError(t, http.StatusTooManyRequests, "too many large requests")
		if got.hdr.Get("Retry-After") == "" {
			t.Errorf("%s: a refusal has no Retry-After", host)
		}
		if got := e.serve(post(host, "198.51.100.9", visitor, large())); got.status == http.StatusTooManyRequests {
			t.Errorf("%s: another network was refused: %s", host, got.body)
		}
	}
	_ = sender.Close()
	(<-done).want(t, http.StatusBadRequest)
	if got := e.serve(post(unified, "203.0.113.66", hog, large())); got.status == http.StatusTooManyRequests {
		t.Errorf("once the first call was answered: %d %s", got.status, got.body)
	}
	if e.gw.held.total != 0 || len(e.gw.held.by) != 0 {
		t.Errorf("with every call answered the bodies hold %d bytes", e.gw.held.total)
	}
}

// TestHeldBytesOfNothing: a body whose end comes by itself takes nothing, so it passes however full the memory is and
// leaves no address behind.
func TestHeldBytesOfNothing(t *testing.T) {
	t.Parallel()
	h := heldBytes{most: 10}
	for _, tc := range []struct {
		network string
		n       int64
		full    bool
	}{{"203.0.113.1", 5, false}, {"203.0.113.1", 1, true}, {"203.0.113.1", 0, false}, {"203.0.113.2", 0, false}} {
		if err := h.take(tc.network, tc.n); (err != nil) != tc.full {
			t.Errorf("%d bytes for %s: %v", tc.n, tc.network, err)
		}
	}
	h.give("203.0.113.1", 5)
	if len(h.by) != 0 || h.total != 0 {
		t.Errorf("with everything given back %d networks hold %d bytes", len(h.by), h.total)
	}
}

// TestWholeLedgerReadsAreShared (ADR 0102): whoever asks for the ledger or the constellation again and again, without
// a key, makes the gateway add up the whole ledger once in ledgerTTL.
func TestWholeLedgerReadsAreShared(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	card := testCard("maple-host")
	e.enroll("maple", card, "")
	e.insertUsage("maple", "k1", 200, intp(10), intp(20))
	type ledger struct {
		Rows   []any `json:"rows"`
		Totals struct {
			All struct {
				Requests int `json:"requests_served"`
			} `json:"all"`
		} `json:"totals"`
	}
	read := func(path string) (v ledger) {
		e.serve(atHost(t, "GET", "communitytokens.org", path, "203.0.113.1")).want(t, http.StatusOK).decode(t, &v)
		return v
	}
	round := func() {
		for range 20 {
			read("/api/ledger")
			read("/api/ledger?include_test=1&limit=200")
			read("/api/constellation")
		}
	}
	round()
	if n := e.gw.wholeLedger.reads.Load(); n != 3 {
		t.Errorf("60 requests read the whole ledger %d times, want 3", n)
	}
	e.insertUsage("maple", "k1", 200, intp(10), intp(20))
	fc.set(fc.Now().Add(ledgerTTL))
	round()
	if n := e.gw.wholeLedger.reads.Load(); n != 6 {
		t.Errorf("after %v they had read it %d times, want 6", ledgerTTL, n)
	}
	if v := read("/api/ledger"); len(v.Rows) != 2 || v.Totals.All.Requests != 2 {
		t.Errorf("after %v the ledger has %d rows and says %d calls, want 2 and 2", ledgerTTL, len(v.Rows), v.Totals.All.Requests)
	}
}

// startPost opens a connection to the gateway and sends head, a request of POST /api/keys whose body is size bytes.
func startPost(t *testing.T, e *gwEnv, size int, start string) net.Conn {
	t.Helper()
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "POST /api/keys HTTP/1.1\r\nHost: communitytokens.org\r\nContent-Type: application/json\r\n"+
		"Content-Length: %d\r\n\r\n%s", size, start); err != nil {
		t.Fatal(err)
	}
	return conn
}

// TestBodyMustArrive (ADR 0102): a body that comes a byte at a time ends after a while, one that comes at the pace of
// a slow line arrives, and once it has arrived the answer may take as long as it likes.
func TestBodyMustArrive(t *testing.T) {
	t.Parallel()
	const grace = 200 * time.Millisecond
	e := newGatewayEnv(t, newFakeClock(), func(g *Gateway) { g.bodyGrace = grace })

	trickle := startPost(t, e, 60000, "{")
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(grace / 10):
				if _, err := trickle.Write([]byte(" ")); err != nil {
					return
				}
			}
		}
	}()
	answer, _ := io.ReadAll(trickle) // to the end, so the gateway closed the connection
	if !bytes.HasPrefix(answer, []byte("HTTP/1.1 408 ")) {
		t.Errorf("a body that trickles: %q, want 408 and the end of the connection", answer)
	}

	const size = 48 << 10
	body := `{"accept":true` + strings.Repeat(" ", size-len(`{"accept":true}`)) + "}"
	conn := startPost(t, e, size, body[:size/2])
	for part := body[size/2:]; part != ""; part = part[size/8:] { // for twice the grace
		pause(t.Context(), grace/2)
		if _, err := conn.Write([]byte(part[:size/8])); err != nil {
			t.Fatal(err)
		}
	}
	got := make([]byte, 2000)
	if n, err := conn.Read(got); err != nil || !bytes.HasPrefix(got, []byte("HTTP/1.1 200 OK")) {
		t.Errorf("a body that comes slowly: %q, %v; want 200", got[:n], err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r, end := e.gw.paced(w, r, "203.0.113.1")
		defer end()
		if _, err := io.ReadAll(r.Body); err != nil {
			t.Error(err)
		}
		select {
		case <-r.Context().Done():
			t.Error("an answer that takes longer than the body may was called off")
		case <-time.After(2 * grace):
		}
	}))
	t.Cleanup(srv.Close)
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL, strings.NewReader("a question"))
	if err != nil {
		t.Fatal(err)
	}
	doReq(t, req).want(t, http.StatusOK)
}

// TestStrangersSayLittle: a tab's first frame names it, so until the gateway knows the tab it takes 16 KiB and no more.
func TestStrangersSayLittle(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	say := func(frame string) websocket.StatusCode {
		ws, resp, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/agent/browser", nil)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ws.CloseNow() }()
		if err := ws.Write(t.Context(), websocket.MessageText, []byte(frame)); err != nil {
			t.Fatal(err)
		}
		_, _, err = ws.Read(t.Context())
		return websocket.CloseStatus(err)
	}
	hello := func(size int) string {
		return `{"type":"auth","token":"unknown","model":"` + strings.Repeat("m", size) + `"}`
	}
	if got := say(hello(8 << 10)); got != websocket.StatusPolicyViolation {
		t.Errorf("a first frame of 8 KiB with an unknown token: %v, want %v", got, websocket.StatusPolicyViolation)
	}
	if got := say(hello(64 << 10)); got != websocket.StatusMessageTooBig {
		t.Errorf("a first frame of 64 KiB: %v, want %v", got, websocket.StatusMessageTooBig)
	}
}

// TestRefusalIsQuick: a request over the limit is answered at once, whatever is left of its body.
func TestRefusalIsQuick(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, newFakeClock())
	e.mustAdmin("ip-rate", "10")
	for range 10 {
		e.do("GET", "/api/badges", nil).want(t, http.StatusOK)
	}
	conn := startPost(t, e, 60000, "{")
	begin := time.Now()
	answer, _ := io.ReadAll(conn)
	if !bytes.HasPrefix(answer, []byte("HTTP/1.1 429 ")) || time.Since(begin) > 5*time.Second {
		t.Errorf("after %v: %q; want 429 and the end of the connection at once", time.Since(begin), answer)
	}
}

// TestSSHNameIsReserved: ssh.DOMAIN leads to the server itself when a load balancer stands in front, so no box has it.
func TestSSHNameIsReserved(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	e.do("POST", "/api/enroll/start", map[string]any{"invite": e.invite(), "box": "ssh"}).wantError(t, http.StatusBadRequest, "reserved")
}

// visitOf is what a browser asks for when it opens the landing page for the first time: the page, every file that
// the page and its style sheets name, the 40 covers of a full showcase, and the reads of its scripts. The files come
// from the page itself, so a page that grows makes this test stricter.
func visitOf(t *testing.T, e *gwEnv) (files, reads []string) {
	t.Helper()
	const fetch = "10.99.0.1"
	seen := map[string]bool{}
	named := regexp.MustCompile(`["'( ](/[A-Za-z0-9_@./-]+\.(?:css|js|png|webp|svg|jpg|ttf|woff2))`)
	var add func(body []byte)
	add = func(body []byte) {
		for _, m := range named.FindAllSubmatch(body, -1) {
			p := string(m[1])
			if seen[p] {
				continue
			}
			seen[p] = true
			got := e.serve(atHost(t, "GET", "communitytokens.org", p, fetch))
			if got.status != http.StatusOK {
				continue // a path that a script puts together
			}
			files = append(files, p)
			if strings.HasSuffix(p, ".css") {
				add(got.body)
			}
		}
	}
	add(e.serve(atHost(t, "GET", "communitytokens.org", "/", fetch)).want(t, http.StatusOK).body)
	if len(files) < 60 {
		t.Fatalf("the landing page names %d files, and a browser asked for 83", len(files))
	}
	for i := range 40 {
		reads = append(reads, fmt.Sprintf("/api/showcase/entries/entry-%d/cover", i))
	}
	return files, append(reads, "/", "/api/stats", "/api/boxes", "/api/activity", "/api/heroes", "/api/site", "/api/constellation", "/_/visit")
}

// TestVenueArrives (ADR 0102): people behind one Wi-Fi open the landing page for the first time and stay, and every
// request of theirs is answered. So is every one of 100 open dashboards, 200 computers that come back at once after a
// deploy, and a workshop that installs the program.
func TestVenueArrives(t *testing.T) {
	t.Parallel()
	const venue = "203.0.113.7"
	setUp := func(t *testing.T) (*gwEnv, *fakeClock) {
		fc := newFakeClock()
		return newGatewayEnv(t, fc, quietHub, func(g *Gateway) { g.Site, g.Chat = web.Handler(), web.Chat() }), fc
	}
	// ask is the gate alone for the requests of one second, and counts the refusals. There are tens of thousands, and
	// what the handlers behind it answer is for other tests.
	ask := func(t *testing.T, e *gwEnv, paths ...string) (refused int) {
		for _, p := range paths {
			if r, done := e.gw.admit(httptest.NewRecorder(), atHost(t, "GET", "communitytokens.org", p, venue)); r == nil {
				refused++
			} else {
				done()
			}
		}
		return refused
	}
	for _, tc := range []struct {
		name         string
		people, over int // so many people arrive over so many seconds
	}{
		{"30 people in a minute", 30, 60},
		{"30 people in five seconds", 30, 5},
		{"100 people in two minutes", 100, 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, fc := setUp(t)
			files, reads := visitOf(t, e)
			polls := []string{"/api/stats", "/api/boxes", "/api/activity"} // every 10 seconds
			refused, sent, begin := 0, 0, fc.Now()
			for s := range tc.over + 120 {
				fc.set(begin.Add(time.Duration(s) * time.Second))
				for i := range tc.people {
					switch stay := s - i*tc.over/tc.people; {
					case stay == 0:
						refused += ask(t, e, files...) + ask(t, e, reads...)
						sent += len(files) + len(reads)
					case stay > 0 && stay%10 == 0:
						refused += ask(t, e, polls...)
						sent += len(polls)
					}
				}
			}
			t.Logf("%d requests, %d refused", sent, refused)
			if refused != 0 {
				t.Errorf("%d of %d requests met 429", refused, sent)
			}
		})
	}
	t.Run("100 dashboards", func(t *testing.T) {
		t.Parallel()
		e, fc := setUp(t)
		begin := fc.Now()
		// What a browser with an open dashboard asked for in a minute, by how many seconds lie between two.
		every := map[int][]string{2: {"/api/stats", "/api/browser-nodes", "/api/boxes", "/api/activity"}, 4: {"/api/banter"},
			5: {"/api/ledger?limit=50", "/api/leaderboard"}, 10: {"/api/site", "/api/constellation"}}
		for s := range 600 {
			fc.set(begin.Add(time.Duration(s) * time.Second))
			for i := range 100 {
				for gap, paths := range every {
					if (s+i)%gap == 0 && ask(t, e, paths...) != 0 {
						t.Fatalf("a dashboard met 429 after %d s", s)
					}
				}
			}
		}
	})
	t.Run("200 computers come back at once", func(t *testing.T) {
		t.Parallel()
		e, _ := setUp(t)
		for range 200 {
			if ask(t, e, "/agent/connect", "/exec/connect") != 0 {
				t.Fatal("a computer met 429")
			}
		}
	})
	t.Run("100 installs at once", func(t *testing.T) {
		t.Parallel()
		e, _ := setUp(t)
		for i := range 100 {
			if ask(t, e, "/install.sh", "/dl/SHA256SUMS", "/dl/ct-agent-darwin-arm64") != 0 {
				t.Fatalf("install %d met 429", i+1)
			}
		}
	})
}
