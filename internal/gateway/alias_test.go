package gateway

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const hubAlias = "vancouver.communitytokens.org"

// aliasEnv is the hub with its second address, as the server's unit runs it.
func aliasEnv(t *testing.T) *gwEnv {
	t.Helper()
	dl := t.TempDir()
	for _, f := range []string{"install.sh", "SHA256SUMS"} {
		if err := os.WriteFile(filepath.Join(dl, f), []byte("bytes of "+f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var nodes *NodeHub
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("a page")) })
	e := newGatewayEnv(t, nil, func(g *Gateway) {
		if err := g.SetAlias(hubAlias); err != nil {
			t.Fatal(err)
		}
		g.Site, g.Chat, g.DLDir = page, page, dl
		nodes = NewNodeHub(g.st, time.Now, key, testDomain)
		g.SetNodes(nodes)
	})
	t.Cleanup(nodes.Close)
	return e
}

func onHost(t *testing.T, e *gwEnv, method, host, target string) apiResp {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	r.Host = host
	return e.serve(r)
}

// TestAliasPages: on the alias a page load goes to the same path and query on the site's own
// address, so a browser's saved keys stay on one origin. The place it goes to is always the site's.
func TestAliasPages(t *testing.T) {
	e := aliasEnv(t)
	for _, c := range []struct{ method, host, target, want string }{
		{"GET", hubAlias, "/", "https://communitytokens.org/"},
		{"HEAD", hubAlias, "/", "https://communitytokens.org/"},
		{"GET", "Vancouver.CommunityTokens.org.", "/dashboard", "https://communitytokens.org/dashboard"},
		{"GET", hubAlias + ":443", "/?ref=sevslaptop", "https://communitytokens.org/?ref=sevslaptop"},
		{"GET", hubAlias, "/messenger", "https://communitytokens.org/messenger"},
		{"GET", hubAlias, "/_/messenger.js", "https://communitytokens.org/_/messenger.js"},
		{"GET", hubAlias, "/a%2Fb?x=%20y", "https://communitytokens.org/a%2Fb?x=%20y"},
		{"GET", hubAlias, "//example.org/x", "https://communitytokens.org//example.org/x"},
		{"GET", hubAlias, "/installs", "https://communitytokens.org/installs"},
		{"GET", hubAlias, "/apiary", "https://communitytokens.org/apiary"},
	} {
		got := onHost(t, e, c.method, c.host, c.target)
		if got.status != http.StatusTemporaryRedirect || got.hdr.Get("Location") != c.want {
			t.Errorf("%s %s%s: %d to %q, want 307 to %q", c.method, c.host, c.target, got.status, got.hdr.Get("Location"), c.want)
		}
	}
}

// TestAliasDirect: the API, the install script, the downloads and the agents' connections answer on
// the alias as they do on the site's address, since ct-agent and curl's plain calls follow no redirect.
func TestAliasDirect(t *testing.T) {
	e := aliasEnv(t)
	for _, c := range []struct {
		method, target string
		status         int
	}{
		{"GET", "/api/boxes", 200},
		{"GET", "/api/constellation", 200},
		{"GET", "/api/nothing", 404},
		{"POST", "/api/enroll/start", 415},
		{"GET", "/install.sh", 200},
		{"GET", "/dl/SHA256SUMS", 200},
		{"GET", "/dl/absent", 404},
		{"GET", "/v1/models", 401},
		{"POST", "/v1/chat/completions", 401},
		{"GET", "/agent/connect", 401},
		{"POST", "/mcp", 0},
		{"GET", "/mcp", 405},
		{"GET", "/exec/connect", 401},
	} {
		site, alias := onHost(t, e, c.method, "communitytokens.org", c.target), onHost(t, e, c.method, hubAlias, c.target)
		if alias.status != site.status || (c.status != 0 && alias.status != c.status) || alias.hdr.Get("Location") != "" {
			t.Errorf("%s %s: %d on the alias, %d on the site, want %d", c.method, c.target, alias.status, site.status, c.status)
		}
		for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Cache-Control"} {
			if site.hdr.Get(h) != alias.hdr.Get(h) {
				t.Errorf("%s %s: %s is %q on the alias and %q on the site", c.method, c.target, h, alias.hdr.Get(h), site.hdr.Get(h))
			}
		}
	}
	// An agent that enrolled through the alias goes on working: a box's own address stays the site's.
	en := e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	if en.confirmed.Address != "https://sevslaptop.communitytokens.org" {
		t.Errorf("a box's address is %q", en.confirmed.Address)
	}
}

// TestAliasElsewhere: with an alias the site, www and the boxes answer as before; without one the
// name is a box host like any other.
func TestAliasElsewhere(t *testing.T) {
	e := aliasEnv(t)
	for _, host := range []string{"communitytokens.org", "www.communitytokens.org"} {
		if got := onHost(t, e, "GET", host, "/dashboard"); got.status != 200 || string(got.body) != "a page" {
			t.Errorf("%s: %d %s", host, got.status, got.body)
		}
	}
	if got := onHost(t, e, "GET", "sevslaptop.communitytokens.org", "/"); got.status != 404 || got.hdr.Get("Location") != "" {
		t.Errorf("a box host: %d to %q", got.status, got.hdr.Get("Location"))
	}
	bare := newGatewayEnv(t, nil)
	if got := onHost(t, bare, "GET", hubAlias, "/api/boxes"); got.status == 200 || got.status == http.StatusTemporaryRedirect {
		t.Errorf("without --alias: %d", got.status)
	}
	if got := onHost(t, bare, "GET", "", "/api/boxes"); got.status == 200 {
		t.Error("without --alias an empty Host is the site")
	}
}

// TestAliasCertificate: Caddy may get a certificate for the alias, and for no name under it.
func TestAliasCertificate(t *testing.T) {
	ask := func(e *gwEnv, domain string) int {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/internal/tls-ask?domain="+domain, nil)
		rec := httptest.NewRecorder()
		e.gw.Internal().ServeHTTP(rec, r)
		return rec.Code
	}
	e := aliasEnv(t)
	for domain, want := range map[string]int{hubAlias: 200, "Vancouver.communitytokens.org.": 200, "communitytokens.org": 200,
		"box." + hubAlias: 404, "frankfurt.communitytokens.org": 404, "": 404} {
		if got := ask(e, domain); got != want {
			t.Errorf("tls-ask %q: %d, want %d", domain, got, want)
		}
	}
	if got := ask(newGatewayEnv(t, nil), hubAlias); got != 404 {
		t.Errorf("without --alias: %d, want 404", got)
	}
}

// TestSetAlias: an alias is a bare host name that is neither the site's own address nor a name a box
// may take.
func TestSetAlias(t *testing.T) {
	e := newGatewayEnv(t, nil)
	for _, bad := range []string{"https://vancouver.communitytokens.org", "vancouver.communitytokens.org/", "vancouver.communitytokens.org:443",
		"*.communitytokens.org", "communitytokens.org", "www.communitytokens.org", "gateway.communitytokens.org", "sevslaptop.communitytokens.org",
		"a.b.communitytokens.org", "127.0.0.1", "localhost", "vancouver", " ", "a..b"} {
		if err := e.gw.SetAlias(bad); err == nil {
			t.Errorf("alias %q accepted", bad)
		}
	}
	for _, good := range []string{"", hubAlias, "Vancouver.communitytokens.org", "tokens.example.org"} {
		if err := e.gw.SetAlias(good); err != nil {
			t.Errorf("alias %q: %v", good, err)
		}
	}
}

// TestRegionNamesReserved: every gateway the deploy scripts can target, and the hub's alias in its
// unit, is a name no box can take, since the gateway's address would take the box's, and an id held
// for an invite tied to it.
func TestRegionNamesReserved(t *testing.T) {
	files, err := filepath.Glob("../../deploy/aws/*.env")
	if err != nil || len(files) == 0 {
		t.Fatalf("no target files: %v", err)
	}
	domain := regexp.MustCompile(`(?m)^DOMAIN=([a-z0-9-]+)\.communitytokens\.org$`)
	names := []string{}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // G304: a file of this repository
		if err != nil {
			t.Fatal(err)
		}
		if m := domain.FindSubmatch(b); m != nil {
			names = append(names, string(m[1]))
		}
	}
	unit, err := os.ReadFile("../../deploy/ct-gateway.service")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`--alias ([a-z0-9-]+)\.communitytokens\.org`).FindSubmatch(unit)
	if m == nil {
		t.Fatal("the hub's unit passes no --alias")
	}
	names = append(names, string(m[1]))
	for _, want := range []string{"frankfurt", "singapore", "vancouver"} {
		if !slices.Contains(names, want) {
			t.Errorf("the gateways are %q, without %s", names, want)
		}
	}
	e := newGatewayEnv(t, nil)
	inv := e.invite()
	for _, name := range names {
		r := e.start(inv, name, "")
		if r.status != 400 || !strings.Contains(errMessage(t, string(r.body)), "reserved") {
			t.Errorf("a box named %s: %d %s", name, r.status, r.body)
		}
		if !validConstellationID(name) || !cityNames[name] {
			t.Errorf("%s cannot enroll in the Constellation, or any invite can take its id", name)
		}
	}
}
