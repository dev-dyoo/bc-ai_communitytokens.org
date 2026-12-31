package gateway

import (
	"encoding/xml"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/web"
)

// siteMap reads /sitemap.xml: the date of each address, "" for one without.
func (e *gwEnv) siteMap(path string) map[string]string {
	e.t.Helper()
	got := e.do("GET", path, nil).want(e.t, http.StatusOK)
	if ct := got.hdr.Get("Content-Type"); ct != "application/xml; charset=utf-8" || !strings.HasPrefix(string(got.body), xml.Header) {
		e.t.Fatalf("a sitemap as %q: %.80s", ct, got.body)
	}
	var doc struct {
		XMLName xml.Name `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
		URLs    []struct {
			Loc  string  `xml:"loc"`
			Date *string `xml:"lastmod"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal(got.body, &doc); err != nil {
		e.t.Fatal(err)
	}
	out := map[string]string{}
	for _, u := range doc.URLs {
		if _, twice := out[u.Loc]; twice {
			e.t.Errorf("the sitemap has %s twice", u.Loc)
		}
		out[u.Loc] = ""
		if u.Date != nil {
			out[u.Loc] = *u.Date
			if *u.Date == "" {
				e.t.Errorf("%s has an empty date", u.Loc)
			}
		}
	}
	return out
}

func addresses(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for a := range m {
		out = append(out, a)
	}
	slices.Sort(out)
	return out
}

// TestSitemap: the sitemap has every page of the site, our games and the live ones of makers, and the Hero
// Profile of each computer that the front page shows, with a date where the store holds one.
func TestSitemap(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	for _, box := range []string{"moss-rig", "shy-cabin", "hiddenbox", "test-rig", "gone-box"} {
		e.enroll(box, testCard(box), "Typed words")
	}
	e.mustAdmin("feature-off", "shy-cabin")
	if err := e.st.DisableBox(t.Context(), "hiddenbox"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReleaseBox(t.Context(), "gone-box"); err != nil {
		t.Fatal(err)
	}
	sent := e.send(e.maker("ada"), map[string]any{"title": "Moss", "name": "moss-garden"})
	e.send(e.maker("ben"), map[string]any{"title": "Waits", "name": "still-waiting"})
	e.decide(sent.Revision, "live", "", false)
	want := []string{testSite + "/hero/moss-rig", testSite + "/showcase/moss-garden"}
	for _, p := range web.Previews() {
		if p.Path != "" {
			want = append(want, testSite+p.Path)
		}
	}
	for _, own := range web.Entries() {
		want = append(want, testSite+"/showcase/"+own.Name)
	}
	slices.Sort(want)
	got := e.siteMap("/sitemap.xml")
	if a := addresses(got); !slices.Equal(a, want) {
		t.Errorf("the sitemap has\n%s\nwant\n%s", strings.Join(a, "\n"), strings.Join(want, "\n"))
	}
	today := e.clock.Now().UTC().Format("2006-01-02")
	for at, date := range got {
		want := ""
		if at == testSite+"/showcase/moss-garden" || at == testSite+"/hero/moss-rig" { // approved, and its Genesis badge
			want = today
		}
		if date != want {
			t.Errorf("%s has the date %q, want %q", at, date, want)
		}
	}
	// Whoever is taken off the front page leaves the sitemap within a minute, and an entry at once.
	e.mustAdmin("feature-off", "moss-rig")
	e.mustAdmin("feature-on", "shy-cabin")
	e.as("ctk_ada", entryTestAddr, "DELETE", entriesPath+"/moss-garden", nil).want(t, http.StatusNoContent)
	e.clock.Advance(shownTTL)
	got = e.siteMap("/sitemap.xml")
	for at, there := range map[string]bool{"/hero/moss-rig": false, "/hero/shy-cabin": true, "/showcase/moss-garden": false, "/hero": true} {
		if _, ok := got[testSite+at]; ok != there {
			t.Errorf("afterwards the sitemap has %s: %v", at, ok)
		}
	}
}

// TestSitemapOfACity: a gateway names its own pages under its own address, whichever of its names somebody
// used, as the previews do. The boxes of makers are the hub's, and its second address leads to the first.
func TestSitemapOfACity(t *testing.T) {
	t.Parallel()
	const city = "frankfurt.communitytokens.org"
	e := siteEnv(t, func(g *Gateway) {
		g.proxy.Domain = city
		if err := g.SetOrigin("https://" + city); err != nil {
			t.Fatal(err)
		}
		if err := g.SetAlias("fra.example.org"); err != nil {
			t.Fatal(err)
		}
	})
	e.enroll("main-rig", testCard("main"), "")
	for _, host := range []string{city, "www." + city} {
		for _, path := range []string{"/robots.txt", "/sitemap.xml"} {
			body := string(onHost(t, e, "GET", host, path).want(t, http.StatusOK).body)
			if !strings.Contains(body, "https://"+city+"/") || strings.Contains(strings.ReplaceAll(body, "https://"+city, ""), "communitytokens.org") || strings.Contains(body, "www."+city) {
				t.Errorf("%s%s names another address:\n%s", host, path, body)
			}
		}
	}
	if m := e.siteMap("/sitemap.xml"); !slices.Contains(addresses(m), "https://"+city+"/hero/main-rig") || !slices.Contains(addresses(m), "https://"+city+"/showcase/battlehorn") {
		t.Errorf("the city's sitemap has %q", addresses(m))
	}
	for _, path := range []string{"/robots.txt", "/sitemap.xml"} {
		if got := onHost(t, e, "GET", "fra.example.org", path); got.status != http.StatusTemporaryRedirect || got.hdr.Get("Location") != "https://"+city+path {
			t.Errorf("the second address: %d %q", got.status, got.hdr.Get("Location"))
		}
	}
}

// robotsRule tells whether a robot may fetch path: the longest rule that fits it counts, and Allow wins a tie.
func robotsRule(allow, closed []string, path string) bool {
	longest := func(rules []string) int {
		n := 0
		for _, r := range rules {
			if strings.HasPrefix(path, r) {
				n = max(n, len(r))
			}
		}
		return n
	}
	return longest(allow) >= longest(closed)
}

// readsOf are the addresses under /api/ and /_/ that the page at path and its scripts name.
func (e *gwEnv) readsOf(path string) []string {
	e.t.Helper()
	html := string(e.open(path).want(e.t, http.StatusOK).body)
	named := regexp.MustCompile(`"(/(?:api|_)/[a-zA-Z0-9/._-]+)`)
	var out []string
	for _, m := range named.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	for _, src := range regexp.MustCompile(`<script[^>]* src="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		for _, m := range named.FindAllStringSubmatch(string(e.do("GET", src[1], nil).want(e.t, http.StatusOK).body), -1) {
			out = append(out, m[1])
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// TestRobots: robots.txt names the sitemap and keeps robots off what is for programs, and off nothing that
// the sitemap names, that a shared link shows, or that a page of the sitemap reads to draw itself.
func TestRobots(t *testing.T) {
	t.Parallel()
	e := siteEnv(t, func(g *Gateway) { g.Chat = web.Chat() })
	e.enroll("moss-rig", testCard("moss"), "")
	got := e.do("GET", "/robots.txt", nil).want(t, http.StatusOK)
	body := string(got.body)
	if ct := got.hdr.Get("Content-Type"); ct != "text/plain; charset=utf-8" || !strings.HasSuffix(body, "\nSitemap: "+testSite+"/sitemap.xml\n") {
		t.Fatalf("robots.txt as %q:\n%s", ct, body)
	}
	var closed, allow []string
	for line := range strings.Lines(body) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "Allow: "); ok {
			allow = append(allow, path)
		}
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "Disallow: "); ok {
			closed = append(closed, path)
		}
	}
	// What takes a key, makes something or counts a visit stays closed, and so do the interface for programs and what
	// a box's own address answers.
	kept := []string{"/api/keys", "/api/enroll/start", "/api/enroll/status", "/api/enroll/confirm", "/api/invite-requests", "/api/presence", "/api/rooms", "/api/pool/order", "/api/recommend", "/_/visit", "/_/status", "/_/site"}
	for _, path := range append([]string{"/api/anything", "/v1/models", "/_/anything", "/mcp", "/dl/ct-agent"}, kept...) {
		if robotsRule(allow, closed, path) {
			t.Errorf("robots.txt leaves %s open", path)
		}
	}
	reads := 0
	for _, page := range []string{"/", "/dashboard", "/hero", "/hero/moss-rig", "/leaderboard", "/badges", "/showcase", "/messenger", "/faq", "/security", "/donate", "/browser-node", "/bbs"} {
		for _, path := range e.readsOf(page) {
			if reads++; !robotsRule(allow, closed, path) && !slices.ContainsFunc(kept, func(k string) bool { return strings.HasPrefix(path, k) }) {
				t.Errorf("robots.txt keeps robots off %s, which %s reads", path, page)
			}
		}
	}
	if reads < 40 {
		t.Errorf("the pages read %d addresses, want more: the test looks in the wrong place", reads)
	}
	for _, bad := range []string{"steward", "admin", "ctk_", "moss-rig"} {
		if strings.Contains(body, bad) {
			t.Errorf("robots.txt tells of %q", bad)
		}
	}
	open := addresses(e.siteMap("/sitemap.xml"))
	for _, p := range web.Previews() {
		open = append(open, testSite+p.Picture)
	}
	for _, at := range append(open, testSite+"/hero/moss-rig/preview.png", testSite+"/frame.css", testSite+"/frame.js") {
		if !robotsRule(allow, closed, strings.TrimPrefix(at, testSite)) {
			t.Errorf("robots.txt keeps robots off %s", at)
		}
	}
}

// TestSitemapKept: both files may be kept for a while and are asked for again by their ETag. When the
// computers cannot be read there is no shorter list, which would tell a search engine that they are gone.
func TestSitemapKept(t *testing.T) {
	t.Parallel()
	e := siteEnv(t)
	for path, cache := range map[string]string{"/robots.txt": "public, max-age=3600", "/sitemap.xml": "public, max-age=600"} {
		got := e.do("GET", path, nil).want(t, http.StatusOK)
		if c := got.hdr.Get("Cache-Control"); c != cache {
			t.Errorf("%s: Cache-Control %q", path, c)
		}
		if again := e.do("GET", path, nil, "If-None-Match", got.hdr.Get("ETag")); again.status != http.StatusNotModified || got.hdr.Get("ETag") == "" {
			t.Errorf("%s with its ETag: %d", path, again.status)
		}
		e.do("HEAD", path, nil).want(t, http.StatusOK)
		if post := e.do("POST", path, nil); post.status != http.StatusMethodNotAllowed && post.status != http.StatusNotFound {
			t.Errorf("POST %s: %d", path, post.status)
		}
	}
	broken := siteEnv(t)
	broken.exec("ALTER TABLE boxes RENAME TO away")
	got := broken.do("GET", "/sitemap.xml", nil).want(t, http.StatusServiceUnavailable)
	if got.hdr.Get("Retry-After") == "" || got.hdr.Get("Cache-Control") != "no-store" || strings.Contains(string(got.body), "boxes") {
		t.Errorf("without the computers: %q %q %s", got.hdr.Get("Retry-After"), got.hdr.Get("Cache-Control"), got.body)
	}
	wantLost(t, broken.open("/moss-rigg"))
}
