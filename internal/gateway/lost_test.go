package gateway

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// asBrowser is what a browser says it takes when somebody opens an address.
const asBrowser = "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"

const plainLost = "404 page not found\n"

// open asks for a page as a browser does.
func (e *gwEnv) open(path string, hdr ...string) apiResp {
	e.t.Helper()
	return e.do("GET", path, nil, append([]string{"Accept", asBrowser}, hdr...)...)
}

// wantLost checks that r is the page for a wrong address, and returns it.
func wantLost(t *testing.T, r apiResp) string {
	t.Helper()
	r.want(t, http.StatusNotFound)
	for name, want := range map[string]string{"Content-Type": "text/html; charset=utf-8", "X-Robots-Tag": "noindex", "Cache-Control": "no-cache", "ETag": ""} {
		if got := r.hdr.Get(name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	page := string(r.body)
	if !strings.Contains(page, `<h1 class="neon"`) || metaOf(t, page, "robots") != "noindex" {
		t.Fatalf("this is another page: %.300s", page)
	}
	return page
}

// nearIn is where the page's hint leads, and "" when it has none.
func nearIn(page string) string {
	if m := regexp.MustCompile(`(?s)id="near".*?<a [^>]*href="([^"]*)"`).FindStringSubmatch(page); m != nil {
		return m[1]
	}
	return ""
}

// TestLostPage: somebody who opens an address that leads nowhere gets a page of the site with ways on, and
// the status stays 404. It has the site's policy, and says the same whichever address was wrong.
func TestLostPage(t *testing.T) {
	t.Parallel()
	e := siteEnv(t)
	got := e.open("/such/an-odd-corner")
	page := wantLost(t, got)
	for _, way := range []string{"/", "/showcase", "/messenger", "/#share-your-computer"} {
		if !strings.Contains(page, `<a class="way`) || !strings.Contains(page, `href="`+way+`"`) {
			t.Errorf("no way leads to %s", way)
		}
	}
	if policy := got.hdr.Get("Content-Security-Policy"); policy == "" || policy != e.open("/badges").hdr.Get("Content-Security-Policy") {
		t.Errorf("the policy is %q", policy)
	}
	if at := metaOf(t, page, "og:url"); at != testSite+"/404" {
		t.Errorf("the page counts and is shared as %q", at)
	}
	if title := metaOf(t, page, "og:title"); title != "Page not found" {
		t.Errorf("the page counts under the title %q", title)
	}
	for _, path := range []string{"/another", "/404", "/dashboardz/x/y", "/showcase/such-a-thing/and/more", "/hero/NOT_A_BOX!", "/fonts", "/img/", "/nowhere.html"} {
		if other := wantLost(t, e.open(path)); other != page {
			t.Errorf("%s has a page of its own: hint %q", path, nearIn(other))
		}
	}
}

// TestLostSaysNoSecret: whatever stands in a wrong address, a key and a script among them, stays out of the
// page and out of the address that it counts under.
func TestLostSaysNoSecret(t *testing.T) {
	t.Parallel()
	e := siteEnv(t)
	e.mustAdmin("analytics-id", testAnalyticsID)
	for _, path := range []string{"/ctk_abcdefghijklmnopqrstuvwxyz234567", "/x?key=ctk_abcdefghijklmnopqrstuvwxyz234567", "/%3Cscript%3Ealert(1)%3C%2Fscript%3E",
		"/call-0800-555-for-help", "/%22%3E%3Cb%3Eowned", "/%E2%80%AEgnp", "/a%00b", "/" + strings.Repeat("ctk_", 900)} {
		page := wantLost(t, e.open(path))
		for _, bad := range []string{"ctk_", "alert", "0800", "owned", "\u202e", "gnp"} {
			if strings.Contains(page, bad) {
				t.Errorf("%.60s: the page says %q", path, bad)
			}
		}
		if strings.Count(page, visitsTag) != 1 || metaOf(t, page, "og:url") != testSite+"/404" {
			t.Errorf("%.60s counts %d times, as %q", path, strings.Count(page, visitsTag), metaOf(t, page, "og:url"))
		}
	}
}

// TestLostPlain: what programs ask for has the answer that it had: the API and the calls in JSON, files,
// folders of programs, other methods, and whoever does not ask for a page.
func TestLostPlain(t *testing.T) {
	t.Parallel()
	e := siteEnv(t, func(g *Gateway) { g.Chat = web.Chat() })
	e.enroll("sevslaptop", testCard("sevs-mbp"), "Sev")
	plain := func(method, path, accept string) {
		t.Helper()
		hdr := []string{"Accept", accept}
		if accept == "" {
			hdr = nil
		}
		got := e.do(method, path, nil, hdr...)
		if got.status != http.StatusNotFound || string(got.body) != plainLost || got.hdr.Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("%s %s for %q: %d %q %.80q", method, path, accept, got.status, got.hdr.Get("Content-Type"), got.body)
		}
	}
	for _, accept := range []string{"", "*/*", "application/json", "application/json, text/html;q=0.5", "text/html;q=0", "image/avif,image/webp,*/*;q=0.8", "text/plain"} {
		plain("GET", "/nowhere", accept)
		plain("GET", "/showcase/nowhere", accept)
		plain("GET", "/hero/NOBODY", accept)
	}
	for _, path := range []string{"/wp-login.php", "/wp-config.php~", "/INDEX.PHP", "/.env", "/.git/config", "/.well-known/thing", "/img/nope.png", "/app.js.map", "/dl/nope", "/dl", "/_/nope", "/internal/tls-ask",
		"/v1", "/agent", "/exec/other", "/mcp/other", "/fonts/none.woff2", "/hero/nobody/preview.png", "/showcase/nothing/preview.png"} {
		plain("GET", path, asBrowser)
	}
	for _, method := range []string{"POST", "PUT", "DELETE", "OPTIONS"} {
		plain(method, "/nowhere", asBrowser)
	}
	for _, path := range []string{"/api/nowhere", "/api/showcase/entries/none/cover", "/v1/nowhere"} {
		got := e.open(path)
		if got.status < 400 || got.hdr.Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %q", path, got.status, got.hdr.Get("Content-Type"))
		}
	}
	for _, host := range []string{"sevslaptop.communitytokens.org", "nobody.communitytokens.org", "gateway.communitytokens.org"} {
		for _, path := range []string{"/nowhere", "/dashboard", "/robots.txt", "/sitemap.xml"} {
			r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
			r.Host = host
			r.Header.Set("Accept", asBrowser)
			if got := e.serve(r); got.status != http.StatusNotFound || got.hdr.Get("Content-Type") != "application/json" {
				t.Errorf("%s%s: %d %q", host, path, got.status, got.hdr.Get("Content-Type"))
			}
		}
	}
	bare := newGatewayEnv(t, nil) // a gateway without a site
	for _, path := range []string{"/", "/nowhere", "/hero/nobody", "/showcase/none", "/robots.txt", "/sitemap.xml"} {
		if got := bare.open(path).want(t, http.StatusNotFound); string(got.body) != plainLost {
			t.Errorf("without a site %s says %.60q", path, got.body)
		}
	}
}

// TestLostHead: HEAD has the same answer without the page, and a browser that takes gzip gets it packed.
func TestLostHead(t *testing.T) {
	t.Parallel()
	e := siteEnv(t)
	e.enroll("moss-rig", testCard("moss"), "Moss")
	page := wantLost(t, e.open("/nowhere"))
	head := e.do("HEAD", "/nowhere", nil, "Accept", asBrowser).want(t, http.StatusNotFound)
	if len(head.body) != 0 || head.hdr.Get("Content-Length") != strconv.Itoa(len(page)) || head.hdr.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("HEAD: %d bytes, length %q", len(head.body), head.hdr.Get("Content-Length"))
	}
	for path, near := range map[string]string{"/nowhere": "", "/moss-rigg": "/hero/moss-rig"} {
		packed := e.open(path, "Accept-Encoding", "gzip").want(t, http.StatusNotFound)
		if packed.hdr.Get("Content-Encoding") != "gzip" || len(packed.body) > len(page)/2 {
			t.Fatalf("%s: %d bytes packed as %q", path, len(packed.body), packed.hdr.Get("Content-Encoding"))
		}
		z, err := gzip.NewReader(strings.NewReader(string(packed.body)))
		if err != nil {
			t.Fatal(err)
		}
		whole, err := io.ReadAll(z)
		if err != nil || nearIn(string(whole)) != near {
			t.Errorf("%s leads to %q, %v", path, nearIn(string(whole)), err)
		}
		if vary := strings.Join(packed.hdr.Values("Vary"), ", "); !strings.Contains(vary, "Accept-Encoding") || !strings.Contains(vary, "Accept,") {
			t.Errorf("%s varies by %q", path, vary)
		}
	}
}

// TestLostNearest: an address that looks like a page, a game or a computer has a hint to the nearest one that
// exists. A computer that no page shows is named nowhere, and so is one that was taken off the front page.
func TestLostNearest(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	for _, box := range []string{"moss-rig", "sevslaptop", "hiddenbox", "shy-cabin", "test-rig", "sev", "battlehorm"} {
		e.enroll(box, testCard(box), "Typed <b>words</b> of "+box)
	}
	if err := e.st.DisableBox(t.Context(), "hiddenbox"); err != nil {
		t.Fatal(err)
	}
	e.mustAdmin("feature-off", "shy-cabin")
	sent := e.send(e.maker("ada"), map[string]any{"title": "月の庭 <i>Moss</i>", "name": "moon-garden"})
	e.send(e.maker("ben"), map[string]any{"title": "Waits", "name": "still-waiting"})
	e.decide(sent.Revision, "live", "", false)
	for path, want := range map[string]string{
		"/dashbord": "/dashboard", "/Dashboard": "/dashboard", "/dashboard/": "/dashboard", "/leaderboards": "/leaderboard", "/badge": "/badges",
		"/security.html": "/security", "/browsernode": "/browser-node", "/heroes": "/hero", "/share": "/#share-your-computer", "/join": "/#share-your-computer",
		"/api-key": "/#get-an-api-key", "/support": "/donate", "/chat": "/messenger", "/games": "/showcase", "/privacy": "/security",
		"/faq.html": "/faq", "/FAQ": "/faq", "/faqs": "/faq", "/questions": "/faq", "/question": "/faq", "/BBS": "/bbs", "/bbs/": "/bbs", "/boards": "/bbs", "/bulletin-board": "/bbs",
		"/showcase/battlehron": "/showcase/battlehorn", "/battlehorn": "/showcase/battlehorn", "/showcase/fighters": "/showcase/box-fighters",
		"/showcase/moon-gardn": "/showcase/moon-garden", "/moon_garden": "/showcase/moon-garden",
		"/moss-rig": "/hero/moss-rig", "/mossrig": "/hero/moss-rig", "/MOSS RIGG": "/hero/moss-rig", "/sevs-laptop": "/hero/sevslaptop", "/hero/Moss-Rig": "/hero/moss-rig",
		"/hero/battlehorm!": "/hero/battlehorm", "/showcase/battlehorm": "/showcase/battlehorn",
		"/hiddenbox": "", "/shy-cabin": "", "/hero/SHY-CABIN": "", "/test-rig": "", "/still-waiting": "", "/showcase/still-waiting": "",
		// a link that took the end of its sentence along
		"/showcase/box-fighters.": "/showcase/box-fighters", "/dashboard).": "/dashboard", "/moss-rig,": "/hero/moss-rig", "/hero/moss-rig.": "/hero/moss-rig", "/Security.HTML": "/security",
		"/dev": "", "/xy": "", "/wp-admin": "", "/login": "", "/a": "", "/%F0%9F%90%B1": "",
	} {
		page := wantLost(t, e.open(strings.ReplaceAll(path, " ", "%20")))
		if got := nearIn(page); got != want {
			t.Errorf("%s leads to %q, want %q", path, got, want)
		}
		if strings.Contains(page, "Typed") || strings.Contains(page, "<i>Moss") {
			t.Errorf("%s: the page has the words that an owner typed, or a title that is no text", path)
		}
	}
}

// TestLostStaysReady: the page is written once, however many wrong addresses robots ask for, and the
// computers are read once a minute.
func TestLostStaysReady(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, func(g *Gateway) { g.Site = web.Handler() })
	for i := range 40 {
		wantLost(t, e.open("/no-such-page-"+strconv.Itoa(i)))
	}
	if n := e.gw.lost.written.Load(); n != 1 {
		t.Errorf("the page was written %d times", n)
	}
	if n := e.gw.shown.reads; n != 1 {
		t.Errorf("the computers were read %d times", n)
	}
	e.enroll("moss-rig", testCard("moss"), "Moss")
	fc.Advance(shownTTL)
	if got := nearIn(wantLost(t, e.open("/moss-rigg"))); got != "/hero/moss-rig" {
		t.Errorf("a minute later the hint is %q", got)
	}
	e.mustAdmin("feature-off", "moss-rig")
	fc.Advance(shownTTL)
	if got := nearIn(wantLost(t, e.open("/moss-rigg"))); got != "" {
		t.Errorf("a minute after feature-off the hint is %q", got)
	}
}

// TestLostSysop: the way to the human team stands in the page.
func TestLostSysop(t *testing.T) {
	t.Parallel()
	if page := wantLost(t, siteEnv(t).open("/nowhere")); !strings.Contains(page, `href="/sysop"`) {
		t.Error("the page has no way to the human team")
	}
}

func TestNearness(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		word, name string
		want       int // -1 for too far
	}{
		{"badges", "badges", 0}, {"badgse", "badges", 1}, {"bages", "badges", 1}, {"budgets", "badges", -1}, {"hero", "zero", 1}, {"abc", "abd", -1},
		{"battle", "battlehorn", 4}, {"fighters", "box-fighters", 4}, {"box", "box-fighters", -1}, {"battlehorn-game", "battlehorn", 4},
		{"solnechnogorks-pixels", "solnechnogorsk-pixels", 1}, {"", "badges", -1},
	} {
		if got, ok := nearness(c.word, c.name); ok != (c.want >= 0) || ok && got != c.want {
			t.Errorf("%q and %q: %d %v, want %d", c.word, c.name, got, ok, c.want)
		}
	}
	for path, want := range map[string]string{"/a/b/Moss_Rig/": "moss-rig", "/x.html": "x", "/ctk_a": "ctk-a", "/": "", "/--": "", "/" + strings.Repeat("a", 41): ""} {
		if got := wordOf(path); got != want {
			t.Errorf("the word of %s is %q, want %q", path, got, want)
		}
	}
}

func TestWantsPage(t *testing.T) {
	t.Parallel()
	for accept, want := range map[string]bool{asBrowser: true, "text/html": true, "TEXT/HTML; charset=utf-8": true, "application/xhtml+xml": true, "": false, "*/*": false, "text/*": false,
		"application/json": false, "application/json, text/html;q=0.9": false, "text/html;q=0": false, "text/html;q=x": false, "text/html, application/json;q=0.9": true} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/nowhere", nil)
		r.Header.Set("Accept", accept)
		if got := wantsPage(r); got != want {
			t.Errorf("Accept %q: %v", accept, got)
		}
	}
}

// BenchmarkLost is what a robot's wrong address costs beside the landing page.
func BenchmarkLost(b *testing.B) {
	st, err := store.Open(b.Context(), filepath.Join(b.TempDir(), "ct.db"))
	if err != nil {
		b.Fatal(err)
	}
	h := NewHub(b.Context(), st, time.Now)
	defer h.Close()
	g := NewGateway(h, NewProxy(h))
	g.Site = web.Handler()
	for _, path := range []string{"/no-such-page", "/dashbord", "/"} {
		b.Run(path, func(b *testing.B) {
			for b.Loop() {
				r := httptest.NewRequestWithContext(b.Context(), "GET", path, nil)
				r.Host = "communitytokens.org"
				r.Header.Set("Accept", asBrowser)
				r.Header.Set("Accept-Encoding", "gzip")
				g.ServeHTTP(httptest.NewRecorder(), r)
			}
		})
	}
}
