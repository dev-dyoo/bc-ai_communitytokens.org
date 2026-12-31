package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func testKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// TestReceiptKeyFlag: --receipt-key defaults to receipt-ed25519.key beside the database; the site
// serves the key's public half at /api/gateway-key; serve stops at start-up on a key file others
// can read.
func TestReceiptKeyFlag(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "/var/lib/ct/receipt-ed25519.key"},
		{[]string{"--db", "/srv/ct/data.db"}, "/srv/ct/receipt-ed25519.key"},
		{[]string{"--receipt-key", "/etc/ct/receipt.key"}, "/etc/ct/receipt.key"},
	} {
		cfg, err := parseServe(tc.args)
		if err != nil || cfg.receiptKey != tc.want {
			t.Errorf("%q: receipt key %q %v, want %q", tc.args, cfg.receiptKey, err, tc.want)
		}
	}

	cfg, err := parseServe(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := testKey(t)
	hub, nodes, gw, err := newSite(t.Context(), openStore(t), cfg, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hub.Close)
	t.Cleanup(nodes.Close)
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/gateway-key", nil)
	r.Host = "communitytokens.org"
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, r)
	pub, _ := key.Public().(ed25519.PublicKey)
	if !strings.Contains(rec.Body.String(), `"public_key":"`+base64.StdEncoding.EncodeToString(pub)+`"`) {
		t.Fatalf("gateway-key: %d %s", rec.Code, rec.Body)
	}

	dir := t.TempDir()
	loose := filepath.Join(dir, "loose.key")
	if err := os.WriteFile(loose, []byte(base64.StdEncoding.EncodeToString(key.Seed())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o644); err != nil { //nolint:gosec // G302: the test widens the mode on purpose to see the refusal
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- serve(t.Context(), []string{"--db", filepath.Join(dir, "ct.db"), "--listen", "127.0.0.1:0",
			"--internal-listen", "127.0.0.1:0", "--receipt-key", loose})
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "0600") {
			t.Fatalf("serve with a 0644 key: %v, want a refusal naming 0600", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve started with a key file others can read")
	}
}

// TestServeFlags: --origin defaults to https://<domain>; a local run on the .localhost domain
// serves the page, its CSP, the boxes' CORS origin and the install command on that origin.
func TestServeFlags(t *testing.T) {
	cfg, err := parseServe(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.domain != "communitytokens.org" || cfg.origin != "https://communitytokens.org" || cfg.listen != "127.0.0.1:8080" {
		t.Errorf("defaults %+v", cfg)
	}
	cfg, err = parseServe([]string{"--domain", "communitytokens.localhost"})
	if err != nil || cfg.origin != "https://communitytokens.localhost" {
		t.Errorf("origin from domain: %+v %v", cfg, err)
	}
	if _, err := parseServe([]string{"stray"}); err == nil {
		t.Error("a stray argument was accepted")
	}

	const origin = "http://communitytokens.localhost:8080"
	cfg, err = parseServe([]string{"--domain", "communitytokens.localhost", "--origin", origin})
	if err != nil {
		t.Fatal(err)
	}
	st := openStore(t)
	hub, nodes, gw, err := newSite(t.Context(), st, cfg, testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hub.Close)
	t.Cleanup(nodes.Close)
	serve := func(method, host, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Host = host
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		r.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, r)
		return rec
	}

	page := serve("GET", "communitytokens.localhost:8080", "/", "")
	if page.Code != 200 || page.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		!strings.Contains(page.Body.String(), "<title>Community Tokens</title>") {
		t.Fatalf("page: %d %q", page.Code, page.Header().Get("Content-Type"))
	}
	csp := page.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "connect-src 'self' http://*.communitytokens.localhost:8080;") {
		t.Errorf("CSP %q", csp)
	}
	if css := serve("GET", "communitytokens.localhost:8080", "/style.css", ""); css.Code != 200 {
		t.Errorf("style.css: %d", css.Code)
	}
	pre := serve("OPTIONS", "sevslaptop.communitytokens.localhost:8080", "/v1/chat/completions", "")
	if pre.Code != 204 || pre.Header().Get("Access-Control-Allow-Origin") != origin {
		t.Errorf("preflight %d %q", pre.Code, pre.Header().Get("Access-Control-Allow-Origin"))
	}

	var out bytes.Buffer
	if err := gateway.Admin(t.Context(), st, []string{"invite", "flag test"}, &out); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]string{"invite": strings.TrimSpace(out.String()), "box": "sevslaptop"})
	start := serve("POST", "communitytokens.localhost:8080", "/api/enroll/start", string(b))
	var st1 struct{ Command string }
	if start.Code != 200 || json.Unmarshal(start.Body.Bytes(), &st1) != nil ||
		!strings.HasPrefix(st1.Command, "curl -fsSL "+origin+"/install.sh | CT_SERVER="+origin+" sh -s -- ") {
		t.Errorf("start: %d %s", start.Code, start.Body)
	}

	for _, bad := range []string{"http://localhost:8080", "ftp://communitytokens.localhost", "communitytokens.localhost:8080"} {
		cfg.origin = bad
		if h, _, _, err := newSite(t.Context(), openStore(t), cfg, testKey(t)); err == nil {
			h.Close()
			t.Errorf("origin %q accepted", bad)
		}
	}
}

// TestDashboardPage: /dashboard on the apex is the dashboard page, served with the landing page's
// headers and Content-Security-Policy.
func TestDashboardPage(t *testing.T) {
	cfg, err := parseServe(nil)
	if err != nil {
		t.Fatal(err)
	}
	hub, nodes, gw, err := newSite(t.Context(), openStore(t), cfg, testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hub.Close)
	t.Cleanup(nodes.Close)
	get := func(host, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Host = host
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, r)
		return rec
	}
	page, dash := get("communitytokens.org", "/"), get("communitytokens.org", "/dashboard")
	if dash.Code != 200 || !strings.Contains(dash.Body.String(), "<title>Community Compute Dashboard</title>") {
		t.Fatalf("dashboard: %d %.200s", dash.Code, dash.Body)
	}
	for _, h := range []string{"Content-Type", "Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy", "Cache-Control"} {
		want := page.Header().Get(h)
		if got := dash.Header().Get(h); got != want || got == "" {
			t.Errorf("%s: dashboard %q, landing page %q", h, got, want)
		}
	}
	if r := get("www.communitytokens.org", "/dashboard"); r.Code != 200 {
		t.Errorf("www: %d", r.Code)
	}
	if r := get("sevslaptop.communitytokens.org", "/dashboard"); r.Code != 404 {
		t.Errorf("a box host serves no dashboard: %d", r.Code)
	}
}

// TestShowcaseEntriesFlag: a gateway takes no entries for the showcase until serve has
// --showcase-entries.
func TestShowcaseEntriesFlag(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		takes  bool
		status int
		want   string
	}{
		{nil, false, 404, "https://communitytokens.org/showcase"},
		{[]string{"--showcase-entries"}, true, 401, "invalid key"},
	} {
		cfg, err := parseServe(tc.args)
		if err != nil || cfg.showcaseEntries != tc.takes {
			t.Fatalf("%q: %+v %v", tc.args, cfg, err)
		}
		hub, nodes, gw, err := newSite(t.Context(), openStore(t), cfg, testKey(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(hub.Close)
		t.Cleanup(nodes.Close)
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/api/showcase/entries", strings.NewReader("{}"))
		r.Host = "communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, r)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%q: %d %s, want %d naming %q", tc.args, rec.Code, rec.Body, tc.status, tc.want)
		}
	}
	if !strings.Contains(usage, "[--showcase-entries ") {
		t.Error("the usage lacks --showcase-entries")
	}
}

// TestServeForgetsShowcaseEntries: serve clears the text of an entry that was removed more than 30
// days ago.
func TestServeForgetsShowcaseEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ct.db")
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	then := time.Now().AddDate(0, 0, -31)
	sent := store.ShowcaseEntry{Revision: "rev_old", Name: "moss-garden", KeyID: "key_ada", Kind: "game", Title: "Moss Garden", SentAt: then}
	if err := st.SendShowcaseEntry(t.Context(), sent, store.DefaultEntryLimits); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveShowcaseEntry(t.Context(), sent.Name, "", then); err != nil {
		t.Fatal(err)
	}

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, []string{"--db", path, "--listen", "127.0.0.1:0", "--internal-listen", "127.0.0.1:0"})
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	late := time.After(10 * time.Second)
	for {
		e, err := st.ShowcaseEntryAt(t.Context(), sent.Revision)
		if err != nil {
			t.Fatal(err)
		}
		if e.Title == "" {
			break
		}
		select {
		case <-tick.C:
		case err := <-done:
			t.Fatalf("serve stopped: %v", err)
		case <-late:
			t.Fatal("serve left the text of an entry that was removed 31 days ago")
		}
	}
	stop()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
}

// TestDonateFlag: --donate-url takes a Stripe payment link, which /api/site gives the page; any
// other URL stops serve before it listens.
func TestDonateFlag(t *testing.T) {
	cfg, err := parseServe(nil)
	if err != nil || cfg.donate != "" {
		t.Fatalf("default %+v %v", cfg, err)
	}
	const link = "https://buy.stripe.com/test_abc123"
	cfg, err = parseServe([]string{"--donate-url", link})
	if err != nil || cfg.donate != link {
		t.Fatalf("flag %+v %v", cfg, err)
	}
	hub, nodes, gw, err := newSite(t.Context(), openStore(t), cfg, testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hub.Close)
	t.Cleanup(nodes.Close)
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/site", nil)
	r.Host = "communitytokens.org"
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, r)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"donate_url":"`+link+`","max_tokens":4096,"gateway_name":"Vancouver Community Gateway","rate_per_minute":120,"rate_per_day":2000}` {
		t.Fatalf("site: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{"https://example.org/donate", "http://buy.stripe.com/abc"} {
		cfg.donate = bad
		if h, _, _, err := newSite(t.Context(), openStore(t), cfg, testKey(t)); err == nil {
			h.Close()
			t.Errorf("donate URL %q accepted", bad)
		}
	}

	// A query string or fragment stops serve at start-up with a message that says so; main prints
	// it and exits 1.
	for _, bad := range []string{"https://buy.stripe.com/test_abc123?locale=fr-CA", "https://buy.stripe.com/test_abc123#x",
		"https://buy.stripe.com/test_abc123?"} {
		done := make(chan error, 1)
		go func() {
			done <- serve(t.Context(), []string{"--db", filepath.Join(t.TempDir(), "ct.db"), "--listen", "127.0.0.1:0",
				"--internal-listen", "127.0.0.1:0", "--donate-url", bad})
		}()
		select {
		case err := <-done:
			want := `donate URL "` + bad + `": must have no query string or fragment (nothing from ? or #)`
			if err == nil || err.Error() != want {
				t.Errorf("serve --donate-url %q: %v, want %q", bad, err, want)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("serve --donate-url %q started serving", bad)
		}
	}
}

// TestGatewayFlags: the flags deploy/deploy.sh puts in each server's unit. The hub's is read from
// deploy/ct-gateway.service itself, so a flag serve does not know fails here and not on the server.
func TestGatewayFlags(t *testing.T) {
	unit, err := os.ReadFile("../../deploy/ct-gateway.service")
	if err != nil {
		t.Fatal(err)
	}
	_, line, ok := strings.Cut(string(unit), "\nExecStart=/opt/ct/ct-gateway serve ")
	if !ok {
		t.Fatal("the unit has no ExecStart line for serve")
	}
	line, _, _ = strings.Cut(line, "\n")
	hub, err := parseServe(strings.Fields(line))
	if err != nil || hub.domain != "communitytokens.org" || hub.alias != "vancouver.communitytokens.org" {
		t.Fatalf("the hub's unit: %+v %v", hub, err)
	}
	region, err := parseServe([]string{"--domain", "frankfurt.communitytokens.org", "--gateway-name", "Frankfurt Community Gateway"})
	if err != nil || region.origin != "https://frankfurt.communitytokens.org" || region.alias != "" {
		t.Fatalf("a region's unit: %+v %v", region, err)
	}
	get := func(c serveConfig, host, path string) *httptest.ResponseRecorder {
		h, nodes, gw, err := newSite(t.Context(), openStore(t), c, testKey(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(h.Close)
		t.Cleanup(nodes.Close)
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Host = host
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, r)
		return rec
	}
	if r := get(hub, "vancouver.communitytokens.org", "/dashboard"); r.Code != 307 || r.Header().Get("Location") != "https://communitytokens.org/dashboard" {
		t.Errorf("the hub's alias: %d to %q", r.Code, r.Header().Get("Location"))
	}
	if r := get(region, "frankfurt.communitytokens.org", "/api/site"); r.Code != 200 || !strings.Contains(r.Body.String(), `"gateway_name":"Frankfurt Community Gateway"`) {
		t.Errorf("a region's site: %d %s", r.Code, r.Body)
	}
	// The hub alone has the form for makers. The page of a region leads there.
	if r := get(hub, "communitytokens.org", "/showcase"); r.Code != 200 || !strings.Contains(r.Body.String(), `<form class="add-text" id="add-form"`) {
		t.Errorf("the hub's showcase has no form for makers: %d", r.Code)
	}
	if r := get(region, "frankfurt.communitytokens.org", "/showcase"); r.Code != 200 || strings.Contains(r.Body.String(), `id="add-form"`) ||
		!strings.Contains(r.Body.String(), `href="https://communitytokens.org/showcase#add"`) {
		t.Errorf("a region's showcase does not lead to the hub's form: %d", r.Code)
	}
	for _, bad := range []serveConfig{{domain: "communitytokens.org", origin: "https://communitytokens.org", alias: "https://x.example"},
		{domain: "communitytokens.org", origin: "https://communitytokens.org", gatewayName: "<b>"}} {
		if h, _, _, err := newSite(t.Context(), openStore(t), bad, testKey(t)); err == nil {
			h.Close()
			t.Errorf("%+v accepted", bad)
		}
	}
}

// TestVersionLine: an unstamped build says dev; scripts/build.sh stamps the agent's version and
// the commit with -ldflags -X main.version=... -X main.revision=....
func TestVersionLine(t *testing.T) {
	if got := versionLine(); got != "ct-gateway dev (dev)" {
		t.Errorf("versionLine() = %q", got)
	}
	version, revision = "0.1.0", "1d2cb0d"
	t.Cleanup(func() { version, revision = "dev", "dev" })
	if got := versionLine(); got != "ct-gateway 0.1.0 (1d2cb0d)" {
		t.Errorf("stamped versionLine() = %q", got)
	}
}

// TestAdminInviteSaysWhereItWorks: admin invite prints the invite alone on standard output, where
// scripts read it, and beside it on standard error the gateway's name and the address serve was
// given. Another command prints no such note.
func TestAdminInviteSaysWhereItWorks(t *testing.T) {
	run := adminDB(t, "--domain", "frankfurt.communitytokens.org")
	if _, note := run("gateway-name", "Frankfurt Community Gateway"); note != "" {
		t.Errorf("gateway-name noted %q", note)
	}
	out, note := run("invite", "a producer")
	if !strings.HasPrefix(out, "cti_") || strings.Count(out, "\n") != 1 || strings.Contains(out, " ") {
		t.Errorf("standard output holds %q, want the invite alone", out)
	}
	if !strings.Contains(note, "Frankfurt Community Gateway") || !strings.Contains(note, "https://frankfurt.communitytokens.org") ||
		strings.Contains(note, strings.TrimSpace(out)) {
		t.Errorf("note %q", note)
	}
}

// adminDB makes a database as serve leaves it when started with args, and returns a function that
// runs an admin command on it and gives its standard output and standard error.
func adminDB(t *testing.T, args ...string) func(args ...string) (string, string) {
	t.Helper()
	db := filepath.Join(t.TempDir(), "ct.db")
	cfg, err := parseServe(append([]string{"--db", db}, args...))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	hub, nodes, _, err := newSite(t.Context(), st, cfg, testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	hub.Close()
	nodes.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return func(args ...string) (string, string) {
		t.Helper()
		var out, note bytes.Buffer
		if err := admin(t.Context(), append([]string{"--db", db}, args...), &out, &note); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		return out.String(), note.String()
	}
}

// TestAdminInviteNamesServesGateway: a gateway named by serve --gateway-name, as the regional
// deploys name theirs, has no gateway_name setting. The invite's note names it all the same, and
// admin gateway-name still wins.
func TestAdminInviteNamesServesGateway(t *testing.T) {
	run := adminDB(t, "--domain", "frankfurt.communitytokens.org", "--gateway-name", "Frankfurt Community Gateway")
	if _, note := run("invite", "a producer"); !strings.Contains(note, "works on Frankfurt Community Gateway alone") ||
		!strings.Contains(note, "https://frankfurt.communitytokens.org") {
		t.Errorf("with --gateway-name the note is %q", note)
	}
	run("gateway-name", "Main River Gateway")
	if _, note := run("invite", "a producer"); !strings.Contains(note, "works on Main River Gateway alone") {
		t.Errorf("after admin gateway-name the note is %q", note)
	}
	run("gateway-name", "--clear")
	if _, note := run("invite", "a producer"); !strings.Contains(note, "works on Frankfurt Community Gateway alone") {
		t.Errorf("after --clear the note is %q", note)
	}
	if _, note := adminDB(t)("invite", "a producer"); !strings.Contains(note, "works on Vancouver Community Gateway alone") {
		t.Errorf("with no name given the note is %q", note)
	}
}

// TestAdminGatewayInviteSaysWhatItIsTiedTo: gateway-invite prints the invite alone on standard
// output, which the runbook pipes to the beacon, and on standard error the id and the address the
// invite is tied to, or that it is tied to neither.
func TestAdminGatewayInviteSaysWhatItIsTiedTo(t *testing.T) {
	run := adminDB(t)
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", "https://Frankfurt.example.org/"},
			[]string{"tied to the id frankfurt at https://frankfurt.example.org,"}},
		{[]string{"gateway-invite", "Fraser", "--untied"}, []string{"tied to no id and no address", "frankfurt, singapore, vancouver"}},
	} {
		out, note := run(c.args...)
		if !strings.HasPrefix(out, "ctgi_") || strings.Count(out, "\n") != 1 || strings.Contains(out, " ") {
			t.Errorf("%q: standard output holds %d bytes, want the invite alone", c.args, len(out))
		}
		for _, want := range c.want {
			if !strings.Contains(note, want) {
				t.Errorf("%q: note %q lacks %q", c.args, note, want)
			}
		}
		if strings.Contains(note, strings.TrimSpace(out)) || strings.Count(note, "\n") != 1 {
			t.Errorf("%q: the note shows the invite or takes %d lines", c.args, strings.Count(note, "\n"))
		}
	}
}

// TestServerHardening (#512): newServer caps header bytes to 64 KiB while leaving WriteTimeout
// open for streamed answers, and serve's flags for the network edge reach the gateway.
func TestServerHardening(t *testing.T) {
	srv := newServer(http.NotFoundHandler())
	if srv.ReadHeaderTimeout != 10*time.Second || srv.IdleTimeout != 120*time.Second ||
		srv.WriteTimeout != 0 || srv.MaxHeaderBytes != 64<<10 {
		t.Fatalf("newServer limits = {ReadHeader:%v Idle:%v Write:%v MaxHeader:%d}",
			srv.ReadHeaderTimeout, srv.IdleTimeout, srv.WriteTimeout, srv.MaxHeaderBytes)
	}

	cfg, err := parseServe(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.maxConns != defaultMaxConns {
		t.Errorf("default maxConns = %d, want %d", cfg.maxConns, defaultMaxConns)
	}
	if _, err := parseServe([]string{"--max-conns", "-1"}); err == nil {
		t.Error("negative --max-conns was accepted")
	}
	cfg, err = parseServe([]string{"--max-conns", "0", "--trusted-proxies", "172.31.0.0/16, 2001:db8::/32"})
	if err != nil || cfg.maxConns != 0 || cfg.trustedProxies != "172.31.0.0/16, 2001:db8::/32" {
		t.Fatalf("flags: %+v %v", cfg, err)
	}
	t.Setenv("CT_TRUSTED_PROXIES", "10.0.0.0/8")
	cfgEnv, err := parseServe(nil)
	if err != nil || cfgEnv.trustedProxies != "10.0.0.0/8" {
		t.Fatalf("CT_TRUSTED_PROXIES fallback: %+v %v", cfgEnv, err)
	}
	hub, nodes, gw, err := newSite(t.Context(), openStore(t), cfg, testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hub.Close)
	t.Cleanup(nodes.Close)
	// Ten people behind one proxy each get a key. Counted as the proxy, the sixth would get none.
	for n := range 10 {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/api/keys", strings.NewReader(`{"accept":true}`))
		r.Host, r.RemoteAddr = "communitytokens.org", "127.0.0.1:5555"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d, 172.31.1.9", n+1))
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("person %d behind the trusted proxy: %d %s", n+1, rec.Code, rec.Body)
		}
	}
	badCfg := cfg
	badCfg.trustedProxies = "not-a-cidr"
	if h, _, _, err := newSite(t.Context(), openStore(t), badCfg, testKey(t)); err == nil {
		h.Close()
		t.Error("invalid --trusted-proxies was accepted")
	}

}

// TestPlacesLeft (ADR 0102): serve tells the gateway how many connections there are, so one network that holds on to
// its requests is refused long before they are taken, and a visitor is answered.
func TestPlacesLeft(t *testing.T) {
	addr := serveFor(t, "--max-conns", "64")
	ask := func(from, head string) net.Conn {
		t.Helper()
		c := dialUp(t, addr)
		_, _ = fmt.Fprintf(c, "%s HTTP/1.1\r\nHost: communitytokens.org\r\nX-Forwarded-For: %s\r\nContent-Type: application/json\r\n", head, from)
		if strings.HasPrefix(head, "POST") {
			_, _ = c.Write([]byte("Content-Length: 400\r\n\r\n{"))
		} else {
			_, _ = c.Write([]byte("\r\n"))
		}
		return c
	}
	answer := func(c net.Conn, by time.Time) string {
		_ = c.SetDeadline(by)
		line, _ := bufio.NewReader(c).ReadString('\n')
		return strings.TrimSpace(line)
	}
	var held []net.Conn
	for range 16 {
		held = append(held, ask("203.0.113.66", "POST /api/keys"))
	}
	open, first := 0, time.Now().Add(5*time.Second) // a refusal waits 2 s for the rest of a body
	for _, c := range held {
		by := time.Now().Add(100 * time.Millisecond) // for an answer that is here already
		if by.Before(first) {
			by = first
		}
		switch line := answer(c, by); line {
		case "": // the gateway waits for the rest
			open++
		case "HTTP/1.1 429 Too Many Requests":
		default:
			t.Fatalf("a body that stays away: %q", line)
		}
	}
	if open == 0 || open > 8 {
		t.Errorf("one network holds %d of 64 connections, want 1 to 8", open)
	}
	if line := answer(ask("198.51.100.9", "GET /api/site"), time.Now().Add(10*time.Second)); line != "HTTP/1.1 200 OK" {
		t.Errorf("a visitor got %q", line)
	}
}

// TestLimitedConnection: http.Server ends its side of a connection after a refusal and waits a moment, so that the
// caller, who may be sending still, reads the answer. It needs CloseWrite for that.
func TestLimitedConnection(t *testing.T) {
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln = limitListener(ln, 1)
	t.Cleanup(func() { _ = ln.Close() })
	caller := dialUp(t, ln.Addr().String())
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	half, ok := c.(interface{ CloseWrite() error })
	if !ok {
		t.Fatal("the connection has no CloseWrite")
	}
	if err := half.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	_ = caller.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := caller.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Errorf("the caller reads %v, want the end", err)
	}
}

// serveFor runs serve with flags on a free port of loopback until the test ends, and returns its address.
func serveFor(t *testing.T, flags ...string) string {
	t.Helper()
	var lc net.ListenConfig
	free, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	_ = free.Close()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, append([]string{"--db", filepath.Join(t.TempDir(), "ct.db"), "--listen", addr, "--internal-listen", "127.0.0.1:0"}, flags...))
	}()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return addr
}

// dialUp connects to addr as soon as somebody listens there.
func dialUp(t *testing.T, addr string) net.Conn {
	t.Helper()
	var d net.Dialer
	for late := time.Now().Add(10 * time.Second); ; <-time.After(20 * time.Millisecond) {
		c, err := d.DialContext(t.Context(), "tcp", addr)
		if err == nil {
			t.Cleanup(func() { _ = c.Close() })
			return c
		}
		if time.Now().After(late) {
			t.Fatal(err)
		}
	}
}

// TestMaxConns (ADR 0102): a connection over --max-conns is closed at once, so whoever asks gets an answer from Caddy
// and nobody waits. When one ends, the next is served.
func TestMaxConns(t *testing.T) {
	addr := serveFor(t, "--max-conns", "2")

	// ask sends a request on a connection of its own and returns the answer's first line, "" for a closed connection.
	ask := func() (net.Conn, string) {
		t.Helper()
		c := dialUp(t, addr)
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Write([]byte("GET /api/site HTTP/1.1\r\nHost: communitytokens.org\r\n\r\n"))
		line, err := bufio.NewReader(c).ReadString('\n')
		var late net.Error
		if errors.As(err, &late) && late.Timeout() {
			t.Fatal("a connection over the most was left waiting")
		}
		return c, strings.TrimSpace(line)
	}
	const ok = "HTTP/1.1 200 OK"
	first, line := ask()
	if line != ok {
		t.Fatalf("the first connection: %q", line)
	}
	if _, line = ask(); line != ok {
		t.Fatalf("the second connection: %q", line)
	}
	for range 3 { // a refused connection takes no place
		if _, line = ask(); line != "" {
			t.Fatalf("a connection over the most got %q", line)
		}
	}
	_ = first.Close()
	for late := time.Now().Add(10 * time.Second); ; <-time.After(20 * time.Millisecond) {
		if _, line = ask(); line == ok {
			break
		}
		if time.Now().After(late) {
			t.Fatal("no connection was served after one ended")
		}
	}
}
