package gateway

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/web"
)

const localOrigin = "http://communitytokens.localhost:8080"

func wantCSP(connect string) string {
	return "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data: blob:; " +
		"media-src 'self' blob:; connect-src 'self' " + connect + "; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
}

// wantLiveAppFrame is what the policy of / and /showcase adds (ADR 0066).
const wantLiveAppFrame = "; frame-src 'self' https://fighters.app.communitytokens.org"

// localEnv is a gateway on the .localhost domain with the local origin, as
// `ct-gateway serve --domain communitytokens.localhost --origin http://communitytokens.localhost:8080` runs.
func localEnv(t *testing.T) *gwEnv {
	t.Helper()
	site := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("landing page")) })
	return newGatewayEnv(t, nil, func(g *Gateway) {
		g.proxy.Domain = "communitytokens.localhost"
		if err := g.SetOrigin(localOrigin); err != nil {
			t.Fatal(err)
		}
		g.Site = site
	})
}

// TestOrigin: the origin sets the scheme and port of every box address (cards and Confirm), the
// install command, the origin boxes allow, and the page's connect-src (ruling T6-3).
func TestOrigin(t *testing.T) {
	e := localEnv(t)
	en := e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	if want := "http://sevslaptop.communitytokens.localhost:8080"; en.confirmed.Address != want {
		t.Errorf("confirm address %q, want %q", en.confirmed.Address, want)
	}
	if want := "curl -fsSL " + localOrigin + "/install.sh | CT_SERVER=" + localOrigin + " sh -s -- " + en.code; en.started.Command != want {
		t.Errorf("command %q, want %q", en.started.Command, want)
	}
	var cards []cardView
	e.do("GET", "/api/boxes", nil).want(t, 200).decode(t, &cards)
	if len(cards) != 1 || cards[0].Address != "http://sevslaptop.communitytokens.localhost:8080" ||
		cards[0].APIBase != "http://sevslaptop.communitytokens.localhost:8080/v1" {
		t.Errorf("cards %+v", cards)
	}

	r := httptest.NewRequestWithContext(t.Context(), "OPTIONS", "/v1/chat/completions", nil)
	r.Host = "sevslaptop.communitytokens.localhost:8080"
	r.Header.Set("Origin", localOrigin)
	got := e.serve(r)
	if got.status != 204 || got.hdr.Get("Access-Control-Allow-Origin") != localOrigin {
		t.Errorf("preflight %d, allow origin %q", got.status, got.hdr.Get("Access-Control-Allow-Origin"))
	}

	for _, path := range []string{"/", "/api/boxes"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Host = "communitytokens.localhost:8080"
		got := e.serve(r)
		if got.status != 200 {
			t.Fatalf("%s: %d %s", path, got.status, got.body)
		}
		want := wantCSP("http://*.communitytokens.localhost:8080")
		if path == "/" {
			want += wantLiveAppFrame
		}
		if csp := got.hdr.Get("Content-Security-Policy"); csp != want {
			t.Errorf("%s: CSP %q", path, csp)
		}
		if rp := got.hdr.Get("Referrer-Policy"); rp != "no-referrer" {
			t.Errorf("%s: Referrer-Policy %q", path, rp)
		}
		if ns := got.hdr.Get("X-Content-Type-Options"); ns != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options %q", path, ns)
		}
	}
}

// TestOriginDefault: without an origin the site is https://<domain>, with no port.
func TestOriginDefault(t *testing.T) {
	site := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("landing page")) })
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Site = site })
	en := e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	if want := "https://sevslaptop.communitytokens.org"; en.confirmed.Address != want {
		t.Errorf("confirm address %q, want %q", en.confirmed.Address, want)
	}
	if !strings.HasPrefix(en.started.Command, "curl -fsSL https://communitytokens.org/install.sh | sh -s -- ") {
		t.Errorf("command %q", en.started.Command)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	r.Host = "communitytokens.org"
	got := e.serve(r)
	if csp := got.hdr.Get("Content-Security-Policy"); csp != wantCSP("https://*.communitytokens.org")+wantLiveAppFrame {
		t.Errorf("CSP %q", csp)
	}
	if got := e.proxy.AllowOrigin; got != "https://communitytokens.org" {
		t.Errorf("allow origin %q", got)
	}
}

// TestInstallCommandNamesItsGateway: install.sh enrolls at the hub unless CT_SERVER names another
// gateway, so every other gateway's commands name it, for a new box and for an update. The hub's
// commands stay as they were.
func TestInstallCommandNamesItsGateway(t *testing.T) {
	for _, c := range []struct{ domain, pipe string }{
		{"communitytokens.org", "curl -fsSL https://communitytokens.org/install.sh | sh -s -- "},
		{"frankfurt.communitytokens.org", "curl -fsSL https://frankfurt.communitytokens.org/install.sh | CT_SERVER=https://frankfurt.communitytokens.org sh -s -- "},
	} {
		e := newGatewayEnv(t, nil, func(g *Gateway) {
			g.proxy.Domain = c.domain
			if err := g.SetOrigin("https://" + c.domain); err != nil {
				t.Fatal(err)
			}
			g.hub.UpdateURL = "https://" + c.domain
		})
		en := e.enroll("sevslaptop", testCard("sevs-mbp"), "")
		if want := c.pipe + en.code; en.started.Command != want {
			t.Errorf("%s: command %q, want %q", c.domain, en.started.Command, want)
		}
		if got := e.hub.updateCommandForVersion("0.1.5"); got != c.pipe+"--update" {
			t.Errorf("%s: update command %q, want %q", c.domain, got, c.pipe+"--update")
		}
	}
	if got := (&Hub{}).updateCommandForVersion("0.1.5"); got != "curl -fsSL https://communitytokens.org/install.sh | sh -s -- --update" {
		t.Errorf("without an address: %q", got)
	}
}

// TestSetOrigin: an origin is http or https on the gateway's own domain, with at most a port. A
// default port is dropped, since a browser's Origin header never carries one.
func TestSetOrigin(t *testing.T) {
	e := newGatewayEnv(t, nil)
	for _, bad := range []string{
		"", "communitytokens.org", "ftp://communitytokens.org", "https://evil.example",
		"https://sevslaptop.communitytokens.org", "https://communitytokens.org/path", "https://communitytokens.org?q=1",
		"https://communitytokens.org#x", "https://user@communitytokens.org", "https://communitytokens.org:99999",
		"https://communitytokens.org:0", "https://communitytokens.org:http", "https://*.communitytokens.org",
	} {
		if err := e.gw.SetOrigin(bad); err == nil {
			t.Errorf("SetOrigin(%q) accepted", bad)
		}
	}
	for in, want := range map[string]string{ //nolint:gosec // G101: origins on communitytokens.org, no credential
		"https://communitytokens.org":       "https://communitytokens.org",
		"HTTPS://CommunityTokens.org:443/":  "https://communitytokens.org",
		"http://communitytokens.org:80":     "http://communitytokens.org",
		"https://communitytokens.org.:8443": "https://communitytokens.org:8443",
	} {
		if err := e.gw.SetOrigin(in); err != nil {
			t.Errorf("SetOrigin(%q): %v", in, err)
			continue
		}
		if e.proxy.AllowOrigin != want || e.gw.baseURL() != want {
			t.Errorf("SetOrigin(%q): allow origin %q, base %q, want %q", in, e.proxy.AllowOrigin, e.gw.baseURL(), want)
		}
	}
	if err := e.gw.SetOrigin("https://communitytokens.org:8443"); err != nil {
		t.Fatal(err)
	}
	if got := e.gw.boxURL("sevslaptop"); got != "https://sevslaptop.communitytokens.org:8443" {
		t.Errorf("box URL %q", got)
	}
}

// TestLocalhostRouting: with the .localhost domain, its host (any port, any case) and www are the
// site, and <box>.<domain>:<port> is a box (ruling T6-3).
func TestLocalhostRouting(t *testing.T) {
	e := localEnv(t)
	for _, tc := range []struct {
		host, path string
		status     int
		msg        string // error message, or "" for a JSON list
	}{
		{"communitytokens.localhost:8080", "/api/boxes", 200, ""},
		{"CommunityTokens.localhost:8080", "/api/boxes", 200, ""},
		{"www.communitytokens.localhost:8080", "/api/boxes", 200, ""},
		{"communitytokens.localhost", "/api/boxes", 200, ""},
		{"sevslaptop.communitytokens.localhost:8080", "/v1/models", 401, "invalid key"},
		{"sevslaptop.communitytokens.localhost:8080", "/api/boxes", 404, "not found"},
		{"other.localhost:8080", "/api/boxes", 404, "unknown box"},
		{"communitytokens.org", "/api/boxes", 404, "unknown box"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", tc.path, nil)
		r.Host = tc.host
		got := e.serve(r)
		if got.status != tc.status {
			t.Errorf("%s%s: got %d %s, want %d", tc.host, tc.path, got.status, got.body, tc.status)
			continue
		}
		if tc.msg != "" && errMessage(t, string(got.body)) != tc.msg {
			t.Errorf("%s%s: %s, want %q", tc.host, tc.path, got.body, tc.msg)
		}
		if tc.status == 200 && !bytes.HasPrefix(got.body, []byte("[")) {
			t.Errorf("%s%s: %s", tc.host, tc.path, got.body)
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	r.Host = "communitytokens.localhost:8080"
	if got := e.serve(r); got.status != 200 || string(got.body) != "landing page" {
		t.Errorf("site: %d %q", got.status, got.body)
	}
}

// TestStrictTransportSecurity: under an https:// origin, every public response carries
// Strict-Transport-Security: max-age=300 (apex pages, /api/*, box hosts and gateway.<domain>).
// Under an http:// origin (local runs and browser tests), the header is omitted.
func TestStrictTransportSecurity(t *testing.T) {
	newEnv := func(domain, origin string) *gwEnv {
		t.Helper()
		site := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("site")) })
		chat := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("chat")) })
		return newGatewayEnv(t, nil, func(g *Gateway) {
			g.proxy.Domain = domain
			if origin != "" {
				if err := g.SetOrigin(origin); err != nil {
					t.Fatal(err)
				}
			}
			g.Site = site
			g.Chat = chat
		})
	}

	checkAll := func(t *testing.T, e *gwEnv, domain, hostPort, wantHSTS string) {
		t.Helper()
		e.enroll("sevslaptop", testCard("sevs-mbp"), "")
		reqs := []struct {
			name   string
			method string
			host   string
			path   string
			body   string
			ct     string
		}{
			{"apex", "GET", domain + hostPort, "/", "", ""},
			{"api-keys", "POST", domain + hostPort, "/api/keys", `{"accept":true}`, "application/json"},
			{"box-models", "GET", "sevslaptop." + domain + hostPort, "/v1/models", "", ""},
			{"box-page", "GET", "sevslaptop." + domain + hostPort, "/", "", ""},
			{"gateway-v1", "GET", "gateway." + domain + hostPort, "/v1/models", "", ""},
			{"gateway-404", "GET", "gateway." + domain + hostPort, "/", "", ""},
		}
		for _, tc := range reqs {
			var rd *strings.Reader
			if tc.body != "" {
				rd = strings.NewReader(tc.body)
			} else {
				rd = strings.NewReader("")
			}
			r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, rd)
			r.Host = tc.host
			if tc.ct != "" {
				r.Header.Set("Content-Type", tc.ct)
			}
			got := e.serve(r)
			if h := got.hdr.Get("Strict-Transport-Security"); h != wantHSTS {
				t.Errorf("%s (%s %s%s): Strict-Transport-Security = %q, want %q", tc.name, tc.method, tc.host, tc.path, h, wantHSTS)
			}
		}
	}

	t.Run("https default origin", func(t *testing.T) {
		e := newEnv("communitytokens.org", "")
		checkAll(t, e, "communitytokens.org", "", "max-age=300")
	})
	t.Run("https explicit origin", func(t *testing.T) {
		e := newEnv("communitytokens.org", "https://communitytokens.org")
		checkAll(t, e, "communitytokens.org", "", "max-age=300")
	})
	t.Run("http local origin", func(t *testing.T) {
		e := newEnv("communitytokens.localhost", localOrigin)
		checkAll(t, e, "communitytokens.localhost", ":8080", "")
	})
}

// TestSecurityPageHeaders verifies GET /security through the gateway serves 200 text/html with
// standard security headers and HSTS under an https:// origin.
func TestSecurityPageHeaders(t *testing.T) {
	e := newGatewayEnv(t, nil, func(g *Gateway) {
		g.Site = web.Handler()
	})
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/security", nil)
	r.Host = "communitytokens.org"
	got := e.serve(r)
	if got.status != http.StatusOK {
		t.Fatalf("GET /security: %d %s", got.status, got.body)
	}
	if ct := got.hdr.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if ns := got.hdr.Get("X-Content-Type-Options"); ns != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", ns)
	}
	if rp := got.hdr.Get("Referrer-Policy"); rp != "no-referrer" {
		t.Errorf("Referrer-Policy = %q", rp)
	}
	if csp := got.hdr.Get("Content-Security-Policy"); csp != wantCSP("https://*.communitytokens.org") {
		t.Errorf("Content-Security-Policy = %q", csp)
	}
	if hsts := got.hdr.Get("Strict-Transport-Security"); hsts != "max-age=300" {
		t.Errorf("Strict-Transport-Security = %q", hsts)
	}
}
