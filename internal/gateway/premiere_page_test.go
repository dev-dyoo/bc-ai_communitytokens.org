package gateway

import (
	"bytes"
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/preview"
	"github.com/past5/communitytokens.org/internal/store"
)

const (
	mossPage      = "/showcase/moss-garden"
	premiereAt    = mossPage + "/premiere"
	premiereSign  = `href="/showcase/moss-garden/premiere"`
	premiereWords = "See its premiere"
)

// openPremiere sends the entry moss-garden, approves it and puts it in front with its premiere.
func openPremiere(e entryEnv, edit map[string]any) entryJSON {
	e.t.Helper()
	sent := e.send(e.maker("ada"), edit)
	e.mustAdmin("showcase-approve", sent.Revision)
	e.mustAdmin("showcase-feature", "moss-garden")
	return sent
}

// TestPremiereRoute: the address shows the premiere of a live entry that has one, whether it stands in front or not,
// and leads to the entry's page where there is none. An entry that is not live has none, nor has a gateway
// that takes no entries.
func TestPremiereRoute(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	ada := e.maker("ada")
	nowhere := func(when string) {
		t.Helper()
		got := e.do("GET", premiereAt, nil).want(t, http.StatusNotFound)
		if strings.Contains(string(got.body), "Moss Garden") {
			t.Errorf("%s: the answer tells of the entry", when)
		}
		e.do("GET", premiereAt+".png", nil).want(t, http.StatusNotFound)
	}
	leadsOn := func(when string) {
		t.Helper()
		got := e.at("communitytokens.org", premiereAt).want(t, http.StatusFound) // e.do would follow it
		if to, cache := got.hdr.Get("Location"), got.hdr.Get("Cache-Control"); to != mossPage || cache != "no-cache" {
			t.Errorf("%s: it leads to %q and is kept as %q", when, to, cache)
		}
		e.do("GET", premiereAt+".png", nil).want(t, http.StatusNotFound)
	}
	nowhere("before anybody sent it")
	sent := e.send(ada, map[string]any{"created_with": "charcoal and rain"})
	nowhere("while it waits")
	e.mustAdmin("showcase-approve", sent.Revision)
	leadsOn("live, without a premiere")

	e.mustAdmin("showcase-feature", "moss-garden")
	got := e.do("GET", premiereAt, nil).want(t, http.StatusOK)
	page := string(got.body)
	for _, want := range []string{"<h1 dir=\"auto\"><bdi>Moss Garden</bdi></h1>", "A game by <bdi>Ada</bdi>", "<bdi>charcoal and rain</bdi>", `href="https://moss.example.org/play"`,
		"Costs money", `href="/showcase/moss-garden">More about it<`, `src="` + html.EscapeString(e.coverAt("moss-garden")) + `"`, `width="720" height="960"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if ct := got.hdr.Get("Content-Type"); ct != "text/html; charset=utf-8" || got.hdr.Get("Cache-Control") != "no-cache" || got.hdr.Get("ETag") == "" {
		t.Errorf("headers %v", got.hdr)
	}
	if csp := got.hdr.Get("Content-Security-Policy"); csp != wantCSP("https://*.communitytokens.org")+wantLiveAppFrame {
		t.Errorf("policy %q", csp)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", premiereAt, nil)
	r.Host = "communitytokens.org"
	r.Header.Set("If-None-Match", got.hdr.Get("ETag"))
	if again := e.serve(r); again.status != http.StatusNotModified {
		t.Errorf("a browser that kept the page gets %d", again.status)
	}

	e.mustAdmin("showcase-unfeature", "moss-garden")
	e.do("GET", premiereAt, nil).want(t, http.StatusOK)
	e.gw.ShowcaseEntries = false
	nowhere("on a gateway without entries")
	e.gw.ShowcaseEntries = true
	e.mustAdmin("showcase-premiere-end", "moss-garden")
	leadsOn("ended")
	e.mustAdmin("showcase-feature", "moss-garden")
	if err := e.st.RemoveShowcaseEntry(t.Context(), "moss-garden", "", e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	nowhere("taken down")
	for _, odd := range []string{"/showcase/battlehorn/premiere", "/showcase/battlehorn/premiere.png", "/showcase/nobody/premiere", premiereAt + "/", premiereAt + ".jpg"} {
		e.do("GET", odd, nil).want(t, http.StatusNotFound)
	}
}

// TestPremiereShared: the shared link of a premiere has its own title, address and picture. The address of the
// picture changes with the entry's version and with the dress of its box, and an old one shows today's.
func TestPremiereShared(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	const odd = `Moss </title><script>alert(1)</script> & "Stone"`
	openPremiere(e, map[string]any{"title": odd, "name": "moss-garden", "paid": false})
	page := string(e.do("GET", premiereAt, nil).want(t, http.StatusOK).body)
	if strings.Contains(page, "Costs money") {
		t.Error("a game that is free costs money")
	}
	if strings.Contains(page, "<script>alert") {
		t.Error("a maker's words became markup")
	}
	for name, want := range map[string]string{"og:title": odd + ": the premiere", "og:url": testSite + premiereAt, "og:image:width": "1200", "og:image:height": "630",
		"twitter:card": "summary_large_image"} {
		if got := metaOf(t, page, name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	first := e.shared(premiereAt)
	if !strings.HasPrefix(first, premiereAt+".png?v=") || first == e.shared(mossPage) {
		t.Errorf("the picture is at %s", first)
	}
	pic := e.do("GET", first, nil)
	wantDrawn(t, pic)
	if got := pic.hdr.Get("Cache-Control"); got != drawnCache {
		t.Errorf("the picture is kept as %q", got)
	}
	e.mustAdmin("showcase-dress", "moss-garden", "--letters", "steel", "--side", "40")
	next := e.shared(premiereAt)
	if next == first {
		t.Error("a new dress keeps the picture's address")
	}
	// It shows the cover in that dress, which the shelf shows too.
	drawn := preview.Premiere{Entry: "moss-garden", Title: odd, Called: "A game by", By: "Ada", Cover: e.do("GET", e.coverAt("moss-garden"), nil).want(t, http.StatusOK).body}
	if want, err := drawn.PNG(); err != nil || !bytes.Equal(e.do("GET", next, nil).body, want) {
		t.Errorf("the picture shows another cover than the box: %v", err)
	}
	old := e.do("GET", first, nil)
	wantDrawn(t, old)
	if got := old.hdr.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("the picture at an old address is kept as %q", got)
	}
}

// TestPremiereSigns: a box that stands in front and has a premiere has the sign that leads to it, on the landing page
// and on the shelves. The entry's page leads to it as long as there is one.
func TestPremiereSigns(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	sent := e.send(e.maker("ada"), nil)
	e.mustAdmin("showcase-approve", sent.Revision)
	signs := func(when string, shelf, page bool) {
		t.Helper()
		for path, want := range map[string]bool{"/": shelf, "/showcase": shelf, mossPage: page} {
			body := string(e.do("GET", path, nil).want(t, http.StatusOK).body)
			if got := strings.Contains(body, premiereSign); got != want {
				t.Errorf("%s: %s leads to the premiere: %v, want %v", when, path, got, want)
			}
			if path == mossPage && strings.Contains(body, premiereWords) != want {
				t.Errorf("%s: %q on the entry's page, want %v", when, premiereWords, want)
			}
		}
	}
	signs("on the shelf", false, false)
	e.mustAdmin("showcase-feature", "moss-garden", "--no-premiere")
	signs("in front without a premiere", false, false)
	e.mustAdmin("showcase-feature", "moss-garden")
	signs("in front with one", true, true)
	e.mustAdmin("showcase-unfeature", "moss-garden")
	signs("no longer in front", false, true)
	e.mustAdmin("showcase-premiere-end", "moss-garden")
	signs("ended", false, false)
}

// TestPremiereTellsItsMaker: the maker's own list has the address of the premiere as long as there is one, and the list
// that everybody reads leaves it out.
func TestPremiereTellsItsMaker(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	ada := e.maker("ada")
	tells := func(when, want string) {
		t.Helper()
		if got := e.mine(ada); len(got) != 1 || got[0].Premiere != want {
			t.Errorf("%s: the maker reads %+v, want the premiere %q", when, got, want)
		}
	}
	sent := e.send(ada, nil)
	tells("while it waits", "")
	e.mustAdmin("showcase-approve", sent.Revision)
	tells("on the shelf", "")
	e.mustAdmin("showcase-feature", "moss-garden")
	tells("with a premiere", premiereAt)
	if got := e.live(); len(got) != 1 || got[0].Premiere != "" {
		t.Errorf("the list for everybody has %+v", got)
	}
	e.mustAdmin("showcase-unfeature", "moss-garden")
	tells("no longer in front", premiereAt)
	e.mustAdmin("showcase-premiere-end", "moss-garden")
	tells("ended", "")
}

// TestPremiereCountsVisits: the page of a premiere counts its visit as every other page does.
func TestPremiereCountsVisits(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	openPremiere(e, nil)
	if n := strings.Count(string(e.do("GET", premiereAt, nil).body), visitsTag); n != 0 {
		t.Errorf("without an ID the page has the script %d times", n)
	}
	e.mustAdmin("analytics-id", testAnalyticsID)
	e.clock.Advance(capTTL)
	if n := strings.Count(string(e.do("GET", premiereAt, nil).body), visitsTag); n != 1 {
		t.Errorf("with an ID the page has the script %d times", n)
	}
}

// TestDeskShowsThePremiere: before the press the desk shows the premiere as it will stand at the end of its opening, in
// the dress that the steward tries, with no script. It does so for a version that waits and for a live entry.
func TestDeskShowsThePremiere(t *testing.T) {
	t.Parallel()
	e := newDeskEnv(t)
	sent := e.sent(map[string]any{"created_with": "charcoal and rain"})
	path := "/e/" + sent.Revision
	const button = `name="view" value="premiere" aria-pressed="false">Premiere</button>`
	wantStatus(t, "a version that waits", e.at("GET", path, nil), http.StatusOK, button)
	wantStatus(t, "the view kept", e.at("GET", path+"?view=premiere", nil), http.StatusOK, `aria-pressed="true">Premiere</button>`, path+"/view/premiere?")
	a := e.at("GET", path+"/view/premiere?letters=gold&place=foot&side=40&closer=130&x=20&y=80", nil)
	wantStatus(t, "the premiere", a, http.StatusOK, "Moss Garden", "A game by", "charcoal and rain", path+"/box?closer=130&letters=gold&place=foot&side=40&x=20&y=80", "/premiere.css")
	if strings.Contains(a.page, "<script") || strings.Contains(a.page, " autofocus") {
		t.Error("the frame has a script or takes the focus")
	}
	if csp := a.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'none'") || !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Errorf("the frame's policy is %q", csp)
	}
	wantStatus(t, "its sheet", e.at("GET", "/premiere.css", nil), http.StatusOK)
	if a := e.at("GET", "/premiere.js", nil); a.Code != http.StatusNotFound {
		t.Errorf("the desk serves the script of the opening: %d", a.Code)
	}
	e.decide(sent.Revision, store.EntryLive, "", false)
	wantStatus(t, "a live entry", e.at("GET", "/n/moss-garden", nil), http.StatusOK, button)
}
