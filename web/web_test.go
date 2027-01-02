package web

import (
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestHandler: the pages and their files are served by name with their types; nothing else is.
func TestHandler(t *testing.T) {
	h := Handler()
	want := map[string]string{
		"/":                                    "text/html; charset=utf-8",
		"/dashboard":                           "text/html; charset=utf-8",
		"/badges":                              "text/html; charset=utf-8",
		"/leaderboard":                         "text/html; charset=utf-8",
		"/leaderboard.js":                      "text/javascript; charset=utf-8",
		"/donate":                              "text/html; charset=utf-8",
		"/donate.js":                           "text/javascript; charset=utf-8",
		"/showcase":                            "text/html; charset=utf-8",
		"/showcase.js":                         "text/javascript; charset=utf-8",
		"/hero":                                "text/html; charset=utf-8",
		"/hero.js":                             "text/javascript; charset=utf-8",
		"/own-box.js":                          "text/javascript; charset=utf-8",
		"/presence.js":                         "text/javascript; charset=utf-8",
		"/security":                            "text/html; charset=utf-8",
		"/security.js":                         "text/javascript; charset=utf-8",
		"/faq":                                 "text/html; charset=utf-8",
		"/faq.js":                              "text/javascript; charset=utf-8",
		"/img/faq/what.webp":                   "image/webp",
		"/bbs":                                 "text/html; charset=utf-8",
		"/bbs.js":                              "text/javascript; charset=utf-8",
		"/bbs.txt":                             "text/plain; charset=utf-8",
		"/sysop":                               "text/html; charset=utf-8",
		"/sysop.js":                            "text/javascript; charset=utf-8",
		"/letter.js":                           "text/javascript; charset=utf-8",
		"/window-buttons.js":                   "text/javascript; charset=utf-8",
		"/common.js":                           "text/javascript; charset=utf-8",
		"/app.js":                              "text/javascript; charset=utf-8",
		"/dashboard.js":                        "text/javascript; charset=utf-8",
		"/network-map.js":                      "text/javascript; charset=utf-8",
		"/badges.js":                           "text/javascript; charset=utf-8",
		"/style.css":                           "text/css; charset=utf-8",
		"/fonts/PixelifySans.ttf":              "font/ttf",
		"/fonts/VT323-Regular.ttf":             "font/ttf",
		"/fonts/OFL-PixelifySans.txt":          "text/plain; charset=utf-8",
		"/fonts/OFL-VT323.txt":                 "text/plain; charset=utf-8",
		"/vendor/LICENSE-web-llm.txt":          "text/plain; charset=utf-8",
		"/vendor/LICENSE-loglevel.txt":         "text/plain; charset=utf-8",
		"/vendor/NOTICE-tvm.txt":               "text/plain; charset=utf-8",
		"/img/stars.svg":                       "image/svg+xml",
		"/img/favicon-32.png":                  "image/png",
		"/img/apple-touch-icon.png":            "image/png",
		"/home.css":                            "text/css; charset=utf-8",
		"/home.js":                             "text/javascript; charset=utf-8",
		"/invite-link.js":                      "text/javascript; charset=utf-8",
		"/img/hall.webp":                       "image/webp",
		"/img/hall.png":                        "image/png",
		"/img/icons/icons.json":                "application/json",
		"/img/icons/globe-24.png":              "image/png",
		"/img/icons/globe.webp":                "image/webp",
		"/img/badges/genesis-member.png":       "image/png",
		"/img/badges/compute-provider@2x.png":  "image/png",
		"/img/badges/community-builder@4x.png": "image/png",
	}
	for p, ct := range want {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", p, nil))
		if rec.Code != 200 || rec.Header().Get("Content-Type") != ct || rec.Body.Len() == 0 {
			t.Errorf("%s: %d %q, %d bytes", p, rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
			continue
		}
		etag := rec.Header().Get("ETag")
		if etag == "" {
			t.Errorf("%s: no ETag", p)
			continue
		}
		r := httptest.NewRequestWithContext(t.Context(), "GET", p, nil)
		r.Header.Set("If-None-Match", etag)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotModified {
			t.Errorf("%s with its ETag: %d", p, rec.Code)
		}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "HEAD", p, nil))
		if rec.Code != 200 {
			t.Errorf("HEAD %s: %d", p, rec.Code)
		}
	}
	for _, p := range []string{"/index.html", "/dashboard.html", "/dashboard/", "/badges.html", "/badges/", "/leaderboard.html", "/leaderboard/", "/donate.html", "/donate/", "/showcase.html", "/showcase/", "/hero.html", "/hero/", "/hero/a", "/hero/a/b", "/security.html", "/security/", "/faq.html", "/faq/", "/img/faq", "/sysop.html", "/sysop/", "/bbs.html", "/bbs/", "/img/bbs/", "/fonts/", "/fonts", "/img/", "/img", "/img/icons/", "/img/icons",
		"/img/badges/", "/img/badges", "/img/badges/nope.png", "/icon.svg", "/fonts/InstrumentSans.woff2", "/web.go", "/web_test.go", "/nope", "/app.js/", "/../web.go"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", p, nil))
		if rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST /: %d, Allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}

// links are the only addresses on another site a page may carry: anchors a reader follows. The
// browser loads nothing from them (a <link rel="license"> is not fetched).
var links = map[string]bool{
	"https://fighters.app.communitytokens.org/":                                      true, // Box Fighters, our own app (ADR 0066)
	"https://vancouver-pixels.app.communitytokens.org/":                              true, // and the others on the showcase
	"https://adventure.app.communitytokens.org/":                                     true,
	"https://battlehorn.app.communitytokens.org/":                                    true,
	"https://solnechnogorsk-pixels.app.communitytokens.org/":                         true,
	"https://dronecommander.app.communitytokens.org/":                                true,
	"https://wisdomorb.app.communitytokens.org/":                                     true,
	"https://first-light.app.communitytokens.org/":                                   true,
	"https://www.openstreetmap.org/copyright":                                        true, // the credits for the open data that the two cities are drawn from
	"https://opendata.vancouver.ca/pages/licence/":                                   true,
	"https://registry.opendata.aws/terrain-tiles/":                                   true,
	"https://open-meteo.com/":                                                        true,
	"https://economyofwisdom.org/compute-community-centre/":                          true,
	"https://github.com/economyofwisdom/communitytokens.org":                         true,
	"https://github.com/economyofwisdom/communitytokens.org/security/advisories/new": true, // where a fault is told in private
	"https://github.com/economyofwisdom/communitytokens.org/blob/main/docs/adr/0012-producer-tool-and-endpoint-controls.md": true,
	"https://policies.google.com/technologies/partner-sites":                                                                true, // Google's terms ask for it where Analytics counts (ADR 0087)
	"https://www.gnu.org/licenses/agpl-3.0.en.html":                                                                         true,
	"https://creativecommons.org/licenses/by-nc-nd/4.0/":                                                                    true,
	"https://bc-ai.ca/":                                  true, // the partner the landing page's footer names (ADR 0027)
	"https://x.com/communitytokens":                      true, // our official accounts, in the foot of every page
	"https://bsky.app/profile/communitytokens.org":       true,
	"https://www.youtube.com/@communitytokens":           true,
	"https://www.twitch.tv/communitytokens":              true,
	"https://www.linkedin.com/showcase/communitytokens/": true,
	"mailto:donations@communitytokens.org":               true, // the donation page's line for giving by email
	"https://&lt;box&gt;.":                               true, // the API address that the key window shows as text, up to the site's host
	"https://gateway.":                                   true, // the one for every computer, which the FAQ shows as text
	"mailto:showcase@communitytokens.org":                true,
	"https://schema.org/FAQPage":                         true, // names of schema.org's in the FAQ, which no browser opens
	"https://schema.org/Question":                        true,
	"https://schema.org/Answer":                          true,

	"https://github.com/economyofwisdom/communitytokens.org/issues/new/choose":          true, // the Support page asks for bugs, code and words too
	"https://github.com/economyofwisdom/communitytokens.org/blob/main/CONTRIBUTING.md":  true,
	"https://github.com/economyofwisdom/communitytokens.org/blob/main/docs/windows.md":  true, // the FAQ leads to both guides
	"https://github.com/economyofwisdom/communitytokens.org/blob/main/docs/web-apps.md": true,
}

// TestPageKeepsToCSP: the pages run under script-src 'self' and style-src 'self', so they have no
// inline script, style or handler; their scripts write API values as text and keep secrets in
// memory (rulings T6-1, T6-2). The dashboard's scripts run in the head, so it can take a key from
// the address before the first paint.
func TestPageKeepsToCSP(t *testing.T) {
	for _, p := range sitePages {
		page, html := p.file, read(t, p.file)
		for _, re := range []string{`<style`, `\sstyle\s*=`, `\son[a-z]+\s*=`, `javascript:`} {
			if m := regexp.MustCompile(`(?i)` + re).FindString(html); m != "" {
				t.Errorf("%s has %q", page, m)
			}
		}
		if regexp.MustCompile(`(?is)<script\b[^>]*>\s*[^<\s]`).MatchString(html) {
			t.Errorf("%s has an inline script", page)
		}
		got := regexp.MustCompile(`(?is)<script\b[^>]*>`).FindAllString(html, -1)
		if want := p.tags(); !slices.Equal(got, want) {
			t.Errorf("%s scripts %q, want %q", page, got, want)
		}
	}
	for _, name := range siteScripts() {
		if name == "presence.js" || name == "browser-node.js" { // TestPresenceStorage; it fetches models, and TestBrowserNodeModelCatalog reads it
			continue
		}
		js := read(t, name)
		for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function",
			"setAttribute(\"style\"", "setAttribute('style'", ".style.", "cssText", "localStorage", "sessionStorage",
			"document.cookie", "http://", "https://", "indexedDB"} {
			// The one remembers the pause of motion, and the other asks for it: TestShowcaseRemembersPause, TestPremiereStartsBeforeThePaint.
			if (name == "frame.js" || name == "premiere.js") && bad == "localStorage" {
				continue
			}
			if strings.Contains(js, bad) {
				t.Errorf("%s uses %q", name, bad)
			}
		}
	}
}

// TestNoThirdPartyRequests: everything a page loads (scripts, styles, fonts, images, icons) comes
// from the site itself; the only addresses elsewhere are the links a reader may follow.
func TestNoThirdPartyRequests(t *testing.T) {
	mailWithSubject := regexp.MustCompile(`^mailto:((sysop|compute|showcase)@communitytokens\.org\?subject=|security@communitytokens\.org$)`)
	attr := regexp.MustCompile(`(?is)<([a-z]+)\b([^>]*?)\s(src|srcset|href)="([^"]*)"`)
	for _, page := range pages {
		html := read(t, page)
		for _, m := range attr.FindAllStringSubmatch(html, -1) {
			tag, rest, name, val := strings.ToLower(m[1]), m[2], m[3], m[4]
			for _, u := range strings.Split(val, ",") {
				u = strings.Fields(strings.TrimSpace(u) + " x")[0]
				// A mail link opens the reader's mail program and loads nothing.
				if strings.HasPrefix(u, "/") || strings.HasPrefix(u, "#") ||
					tag == "a" && mailWithSubject.MatchString(u) {
					continue
				}
				external := tag == "a" && name == "href" || tag == "link" && strings.Contains(rest, `rel="license"`)
				if !external || !links[u] {
					t.Errorf("%s: <%s %s=%q> leaves the site", page, tag, name, u)
				}
			}
		}
		inPreview := map[string]bool{} // the page's own whole address and its picture's, which the browser never loads
		for _, tag := range []string{"og:url", "og:image"} {
			for _, u := range tagsOf(html)[tag] {
				inPreview[u] = strings.HasPrefix(u, firstSite+"/")
			}
		}
		for _, m := range regexp.MustCompile(`https?://[^"\s<]*`).FindAllString(html, -1) {
			if !links[m] && !inPreview[m] {
				t.Errorf("%s names %q", page, m)
			}
		}
	}
	css := read(t, "style.css")
	for _, m := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(css, -1) {
		if u := strings.Trim(m[1], `"' `); !strings.HasPrefix(u, "/fonts/") && !strings.HasPrefix(u, "/img/") {
			t.Errorf("style.css loads %q", u)
		}
	}
	for _, bad := range []string{"@import", "http://", "https://"} {
		if strings.Contains(css, bad) {
			t.Errorf("style.css has %q", bad)
		}
	}
	if strings.Contains(read(t, "img/stars.svg"), "href") {
		t.Error("stars.svg refers to another file")
	}
}

// TestAssetsEmbedded: every file a page, the stylesheet or a script names is compiled in and
// served, and every image and font compiled in is used by one of them, named by an entry of the
// showcase, or listed in the icon library's manifest (TestIconManifest checks that list).
func TestAssetsEmbedded(t *testing.T) {
	h := Handler()
	var refs []string
	attr := regexp.MustCompile(`(?is)\s(?:src|srcset|href)="(/[^"]*)"`)
	for _, page := range pages {
		for _, m := range attr.FindAllStringSubmatch(read(t, page), -1) {
			for _, u := range strings.Split(m[1], ",") {
				refs = append(refs, strings.Fields(strings.TrimSpace(u) + " x")[0])
			}
		}
	}
	for _, m := range regexp.MustCompile(`src="(/img/showcase/[^"]+)"`).FindAllStringSubmatch(addPage(Add{Takes: true}), -1) {
		refs = append(refs, m[1]) // the window for makers, on a gateway that takes entries
	}
	sheets := read(t, "style.css") + served(t, "/entries.css")
	for _, name := range lookSheets() {
		sheets += read(t, name)
	}
	for _, m := range regexp.MustCompile(`url\("?(/[^")]*)"?\)`).FindAllStringSubmatch(sheets, -1) {
		refs = append(refs, m[1])
	}
	for _, m := range regexp.MustCompile(`"(/img/showcase/book-[a-z]+)-180\.webp"`).FindAllStringSubmatch(read(t, "showcase.js"), -1) {
		for _, w := range []string{"120", "240", "360"} { // showcase.js names one width of each cover and writes the others
			refs = append(refs, m[1]+"-"+w+".webp")
		}
	}
	for _, name := range siteScripts() {
		for _, m := range regexp.MustCompile(`"(/(?:img|fonts)/[^"]+)"`).FindAllStringSubmatch(read(t, name), -1) {
			refs = append(refs, m[1])
		}
	}
	for _, p := range Previews() { // the sites that show a link to a page load these
		refs = append(refs, p.Picture)
	}
	for _, k := range Kinds() { // the pages draw these for each category, on the makers' entries too
		refs = append(refs, "/img/showcase/icon-"+k.Word+".svg", "/img/showcase/icon-"+k.Sign()+".svg", "/img/showcase/icon-"+k.Sign()+"-lime.svg",
			"/img/showcase/premiere-sign-"+k.Word+".webp")
	}
	for _, e := range Entries() { // the showcase draws these from entries.json
		refs = append(refs, e.pictures()...)
	}
	used := map[string]bool{}
	for _, u := range refs {
		u = strings.SplitN(strings.SplitN(u, "#", 2)[0], "?", 2)[0]
		if u == "/" || u == "/dashboard" || u == "/donate" {
			continue
		}
		if !strings.HasPrefix(u, "/img/") && !strings.HasPrefix(u, "/fonts/") && path.Ext(u) == "" {
			continue // a page link handled elsewhere, such as /messenger
		}
		used[u] = true
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", u, nil))
		if rec.Code != 200 {
			t.Errorf("%s is named but answers %d", u, rec.Code)
		}
	}
	for _, name := range iconFiles(t) {
		used["/"+name] = true
	}
	for _, name := range badgeFiles() {
		used["/"+name] = true
	}
	for _, p := range artPictures() { // the pages draw these from /api/badges and /api/leaderboard
		for _, f := range []string{".png", "@2x.png", ".webp", "@2x.webp"} {
			used["/img/badges/art/"+p.Name+f] = true
		}
	}
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if (strings.HasPrefix(name, "img/") || strings.HasPrefix(name, "fonts/")) && path.Ext(name) != ".txt" && !used["/"+name] {
			t.Errorf("%s is compiled in but no page, stylesheet or script uses it", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The font licences ship beside the fonts.
	for _, f := range []string{"fonts/OFL-PixelifySans.txt", "fonts/OFL-VT323.txt"} {
		if !strings.Contains(read(t, f), "SIL Open Font License, Version 1.1") {
			t.Errorf("%s is not the OFL", f)
		}
	}
	for _, page := range pages {
		for _, img := range regexp.MustCompile(`(?is)<img\b[^>]*>`).FindAllString(read(t, page), -1) {
			if !regexp.MustCompile(`\salt="[^"]+"`).MatchString(img) && !strings.Contains(img, `alt=""`) {
				t.Errorf("%s: image without alt text: %s", page, img)
			}
		}
	}
}

// TestCardIDsReserved: cards take the ids "box-<name>", so no page element may have an id that
// starts with "box-", or a producer could name a box after it and take it over. The owner key
// field is a password field, so a projector never shows a typed owner key.
func TestCardIDsReserved(t *testing.T) {
	for _, page := range pages {
		for _, m := range regexp.MustCompile(`\sid="([^"]*)"`).FindAllStringSubmatch(read(t, page), -1) {
			if strings.HasPrefix(m[1], "box-") {
				t.Errorf("%s: id %q starts with box-, which cards use", page, m[1])
			}
		}
	}
	if !strings.Contains(read(t, "dashboard.js"), `el.id = "box-" + name;`) {
		t.Error("cards do not take the box- prefix")
	}
	// The card's title is the producer's display name, so it carries the declared tag the other
	// declared fields carry, its text isolated in a <bdi> (ruling (n)).
	if want := `<h3 class="card-title"><a data-f="profile"><bdi data-f="title"></bdi></a> <span class="src">declared</span></h3>`; !strings.Contains(read(t, "dashboard.html"), want) {
		t.Errorf("dashboard.html lacks %q", want)
	}
	if !regexp.MustCompile(`<input id="owner-key" type="password"`).MatchString(read(t, "index.html")) {
		t.Error("the owner key field is not a password field")
	}
	// The invite code is masked too, with a Show button beside it: the form is on the projector
	// when a producer scrolls back to it, and anyone who reads the invite can enroll with it.
	// The recovery owner key input on the start form is also masked with its own Show button.
	html := squash(read(t, "index.html"))
	for _, want := range []string{`<input id="invite" name="invite" type="password"`,
		`<button type="button" class="btn" id="invite-show" aria-pressed="false" aria-controls="invite">Show</button>`,
		`<input id="start-owner-key" name="owner_key" type="password"`,
		`<button type="button" class="btn" id="start-owner-key-show" aria-pressed="false" aria-controls="start-owner-key">Show</button>`} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lacks %q", want)
		}
	}
	if regexp.MustCompile(`<input[^>]*id="invite"[^>]*\brequired\b`).MatchString(html) {
		t.Error("the invite field is still marked required; re-enrolling with an owner key needs no invite")
	}
}

// TestDashboardLandmarks: the dashboard's one <main> holds every window, the cards and the
// ledger, and the header and footer stay outside it, so landmark navigation reaches the cards and
// the skip link lands on all of it (ruling (i)). A part behind a tab is a section too, under the id that
// its window had, so an address such as #activity-window still leads there.
func TestDashboardLandmarks(t *testing.T) {
	dash := read(t, "dashboard.html")
	if !strings.Contains(dash, `<a class="skip" href="#main">Skip to the content</a>`) {
		t.Error("the skip link does not go to #main")
	}
	m := regexp.MustCompile(`(?s)<main\b[^>]*\bid="main"[^>]*>(.*?)</main>`).FindAllStringSubmatch(dash, -1)
	if len(m) != 1 || strings.Count(dash, "<main") != 1 {
		t.Fatalf("dashboard.html has %d main elements with id main, want 1", len(m))
	}
	main := m[0][1]
	for _, id := range []string{"stats-window", "network-window", "console-window", "activity-window", "throughput-window",
		"load-window", "top-window", "people-window", "mascots-window", "compute-you-can-use", "constellation-window",
		"browser-nodes-window", "usage-ledger"} {
		if !strings.Contains(main, `<section id="`+id+`"`) {
			t.Errorf("#%s is outside <main>", id)
		}
	}
	if strings.Contains(main, "<header") || strings.Contains(main, "<footer") {
		t.Error("the page's header or footer is inside <main>")
	}
	if n := strings.Count(dash, "<section"); n != strings.Count(main, "<section") {
		t.Errorf("%d sections, %d of them inside <main>", n, strings.Count(main, "<section"))
	}
}

// TestCopyKeepsSecretsMasked: Copy sends a masked secret to the clipboard only. When the browser
// refuses the write, the secret stays masked and the button says "Not copied"; only Show reveals
// it (ruling (c)).
func TestCopyKeepsSecretsMasked(t *testing.T) {
	handler := regexp.MustCompile(`(?s)\n  // Copy buttons copy .*?\n  \}\);\n`).FindString(read(t, "common.js"))
	if handler == "" {
		t.Fatal("common.js has no Copy handler")
	}
	if strings.Contains(handler, "revealSecret") {
		t.Error("the Copy handler reveals a masked secret")
	}
	if !strings.Contains(handler, `"Not copied"`) {
		t.Error(`the Copy handler does not say "Not copied" when the clipboard refuses a secret`)
	}
}

// TestEnrollCodeNotInURL: the status poll sends the enrollment code in the X-Enroll-Code header,
// which Caddy deletes from its logs; the gateway refuses ?code= with 400.
func TestEnrollCodeNotInURL(t *testing.T) {
	js := read(t, "app.js")
	if strings.Contains(js, "code=") {
		t.Error("app.js puts a code in a URL")
	}
	if !regexp.MustCompile(`call\("GET", "/api/enroll/status", \{\s*headers: \{ "X-Enroll-Code": code, "X-Browser-Secret": en.secret \}`).
		MatchString(js) {
		t.Error("the status poll does not send the code in X-Enroll-Code")
	}
}

// TestKeyHandOff: the key goes to the messenger and the dashboard in the fragment, which never
// reaches a server, and the dashboard removes it from the address before anything is drawn.
func TestKeyHandOff(t *testing.T) {
	app, dash := read(t, "app.js"), read(t, "dashboard.js")
	for _, want := range []string{`"/messenger#k=" + `, `"/dashboard#k=" + `} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	i, j := strings.Index(dash, "history.replaceState"), strings.Index(dash, `"DOMContentLoaded"`)
	if i < 0 || j < 0 || i > j {
		t.Error("dashboard.js does not strip #k= before the page is built")
	}
	if !regexp.MustCompile(`(?m)^  const handed = takeKey\(\);\n  document\.addEventListener\("DOMContentLoaded"`).MatchString(dash) {
		t.Error("dashboard.js does not take the key as it loads, before the body exists")
	}
	if !strings.Contains(dash, `"/messenger?box=" + encodeURIComponent(name) + "#k=" + `) {
		t.Error("a card's Chat link does not carry the key")
	}
	// The key joins a link's address only while the link is followed, so hovering shows no key.
	for name, js := range map[string]string{"app.js": app, "dashboard.js": dash} {
		if m := regexp.MustCompile(`setAttribute\("href",[^)]*#k=`).FindString(js); m != "" {
			t.Errorf("%s writes a key into a link's address: %s", name, m)
		}
		if !strings.Contains(js, "keyOnClick(") {
			t.Errorf("%s does not use keyOnClick", name)
		}
	}
	// The browser records the keyed address in its history before a page can strip it (ledger
	// ruling 7e keeps the hand-off), so the page says so and the code never claims otherwise.
	if want := "Each link below carries the key in its address, and the browser's history keeps that address. " +
		"On a shared computer, use a private window or a fresh browser profile."; !strings.Contains(squash(read(t, "index.html")), want) {
		t.Errorf("index.html lacks %q", want)
	}
	files := map[string]string{"index.html": read(t, "index.html"), "chat/messenger.js": readChat(t, "messenger.js")}
	for _, name := range siteScripts() {
		files[name] = read(t, name)
	}
	for name, s := range files {
		if m := regexp.MustCompile(`(?i)\b(key|it) stays out of the history|memory only`).FindString(s); m != "" {
			t.Errorf("%s says the key stays %q; the browser's history keeps the keyed address", name, m)
		}
	}
}

// TestStaleFigures: a read that hangs ends after GET_TIMEOUT, and the dashboard's status line
// stops saying "Live" when a poll has not succeeded for STALE_AFTER, written only when it changes.
func TestStaleFigures(t *testing.T) {
	common, dash := read(t, "common.js"), read(t, "dashboard.js")
	if !regexp.MustCompile(`if \(method === "GET" && typeof AbortSignal\.timeout === "function"\) \{\s*init\.signal = AbortSignal\.timeout\(GET_TIMEOUT\);`).MatchString(common) ||
		!strings.Contains(common, "const GET_TIMEOUT = 5000;") {
		t.Error("call() puts no timeout on reads")
	}
	for _, want := range []string{"window.setInterval(", `setText(el, stale ?`, `"Waiting for the first figures."`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
	// A slow answer that arrives in time must not flip the line: the stale limit is longer than a
	// poll's pause plus the read timeout.
	figure := func(src, re string) int {
		m := regexp.MustCompile(re).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("no %s", re)
		}
		v, _ := strconv.Atoi(m[1])
		return v
	}
	stale, every, timeout := figure(dash, `const STALE_AFTER = (\d+);`), figure(dash, `const EVERY = (\d+);`), figure(common, `const GET_TIMEOUT = (\d+);`)
	if stale <= every+timeout {
		t.Errorf("STALE_AFTER %d ms is not longer than a poll's pause %d ms plus the read timeout %d ms", stale, every, timeout)
	}
	// keyOnClick puts the plain address back from what it was given, never from the link itself.
	follow := regexp.MustCompile(`(?s)const follow = \(\) => \{.*?a\.addEventListener\("click"`).FindString(common)
	if follow == "" || strings.Contains(follow, "getAttribute") {
		t.Error("keyOnClick reads the plain address back from the link")
	}
}

// TestNoKeyEvents: keys show on the dashboard only as the day's count; the page writes no line
// for a key, so a projected console cannot tie a key to a person.
func TestNoKeyEvents(t *testing.T) {
	for _, bad := range []string{"key_issued", "key issued", "A key was issued"} {
		if strings.Contains(read(t, "dashboard.js"), bad) {
			t.Errorf("dashboard.js has %q", bad)
		}
	}
}

// TestActivityPoll: the activity poll keeps its own pace and never waits for the cards; a box that
// comes online before its card arrives gets its hardware on its line later. Recent Activity's
// buffer takes only events it has a line for, so other events cannot push those out.
func TestActivityPoll(t *testing.T) {
	dash := read(t, "dashboard.js")
	body := func(name string) string {
		return regexp.MustCompile(`(?s)\n  async function ` + name + `\(\) \{\n.*?\n  \}\n`).FindString(dash)
	}
	activity, boxes := body("pollActivity"), body("pollBoxes")
	if activity == "" || boxes == "" {
		t.Fatal("dashboard.js has no pollActivity or no pollBoxes")
	}
	if strings.Contains(activity, "pollBoxes(") {
		t.Error("pollActivity waits for pollBoxes")
	}
	if strings.Contains(boxes, "activityPoller") {
		t.Error("pollBoxes starts the activity poller, so activity waits for the first cards")
	}
	for _, want := range []string{"boxesPoller.now();", "hw.dataset.pending = e.box;", `"#console-lines .hw[data-pending]"`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
	if !regexp.MustCompile(`if \(recentText\(e\)\) \{\s*recent\.push\(e\);\s*\}`).MatchString(activity) {
		t.Error("events Recent Activity has no line for enter its buffer")
	}
}

// TestNoMadeUpFigures: a figure the API did not give shows as a dash, never as a 0 the page made.
func TestNoMadeUpFigures(t *testing.T) {
	dash := read(t, "dashboard.js")
	for _, name := range []string{"dashboard.js", "hero.js"} {
		if m := regexp.MustCompile(`\|\| 0\b`).FindAllString(read(t, name), -1); m != nil {
			t.Errorf("%s turns a missing figure into 0 (%d places)", name, len(m))
		}
	}
	if !strings.Contains(squash(read(t, "dashboard.html")), `<p id="thr-figures">This minute: <span id="thr-now" class="label">–</span> · Peak: <span id="thr-peak" class="label">–</span></p>`) {
		t.Error("the throughput figures do not start as dashes")
	}
	for _, want := range []string{`values.some((v) => v !== null) ? num(peak) : DASH`, `finite(r.status) ? String(r.status) : DASH`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
}

// TestBidiIsolation: a declared location can hold right-to-left letters, so every place that
// shows one isolates it: a <bdi> in the page, first-strong isolate characters in SVG text.
func TestBidiIsolation(t *testing.T) {
	dash, common := read(t, "dashboard.js"), read(t, "common.js")
	for _, want := range []string{`function place(`, `document.createElement("bdi")`, `"\u2068" + `, ` + "\u2069"`} {
		if !strings.Contains(common, want) {
			t.Errorf("common.js lacks %q", want)
		}
	}
	// Every use of a location goes through place() or isolated().
	for _, m := range regexp.MustCompile(`[^\n]*\.location\b[^\n]*`).FindAllString(dash+common+read(t, "network-map.js")+read(t, "hero.js"), -1) {
		if !strings.Contains(m, "place(") && !strings.Contains(m, "isolated(") && !strings.Contains(m, "// bidi:") &&
			!strings.Contains(m, "location.hash") && !strings.Contains(m, "location.pathname") && !strings.Contains(m, "location.replace") {
			t.Errorf("a location is used outside place() or isolated(): %s", strings.TrimSpace(m))
		}
	}
}

// TestEventsShareTheirWords: the dashboard and the home page word an event with the same code, in
// common.js, and neither keeps words of its own for one (ADR 0075).
func TestEventsShareTheirWords(t *testing.T) {
	common := read(t, "common.js")
	for _, words := range []string{`" came online"`, `" went offline"`, `" served a call; its engine reported no token counts"`, `" ended with status "`} {
		if strings.Count(common, words) != 1 {
			t.Errorf("common.js has %q %d times, want once", words, strings.Count(common, words))
		}
		for _, name := range []string{"dashboard.js", "app.js"} {
			if strings.Contains(read(t, name), words) {
				t.Errorf("%s words an event itself: %q", name, words)
			}
		}
	}
	for _, name := range []string{"dashboard.js", "app.js"} {
		js := read(t, name)
		if taken := regexp.MustCompile(`const \{[^}]*\bserved, [^}]*\beventText\b[^}]*\} = CT;`); !taken.MatchString(js) || strings.Contains(js, "function served(") {
			t.Errorf("%s does not take served and eventText from common.js", name)
		}
	}
}

// TestMapReadsPeers: the dashboard's map reads a peer with no cookie, referrer or key, follows no
// redirect, bounds what it reads, and draws as many peers as the gateway's policy names. Its text goes
// in through textContent (TestNoHTMLSinks), a missing figure shows as a dash, and it stores nothing.
func TestMapReadsPeers(t *testing.T) {
	js := read(t, "network-map.js")
	for _, want := range []string{`credentials: "omit"`, `referrerPolicy: "no-referrer"`, `redirect: "error"`, `size > PEER_BYTES`, `const PEER_MAX = 20;`,
		`matchMedia("(prefers-reduced-motion: no-preference)")`, `finite(v) ? num(v) : DASH`} {
		if !strings.Contains(js, want) {
			t.Errorf("network-map.js lacks %q", want)
		}
	}
	if n := strings.Count(js, "fetch("); n != 1 {
		t.Errorf("network-map.js calls fetch in %d places, want the one that reads a peer's list", n)
	}
	for _, bad := range []string{"localStorage", "sessionStorage", "indexedDB", "document.cookie", "Authorization", "consumerKey", "|| 0;", "ctk_"} {
		if strings.Contains(js, bad) {
			t.Errorf("network-map.js has %q", bad)
		}
	}
	html := squash(read(t, "dashboard.html"))
	for _, want := range []string{`id="net-in" aria-label="Zoom in"`, `id="net-out" aria-label="Zoom out"`, `id="net-home" aria-label="Home: this gateway"`,
		`<select id="net-go" aria-label="Go to a gateway">`, `<div id="net" class="net screen-body well picture" role="group" tabindex="0" aria-label="Map of gateways.`} {
		if !strings.Contains(html, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
}

// TestWindowChrome: in the older look the title-bar buttons take clicks, and the sheet widens their hit area
// to at least 24 px each way around the drawn face (TestWindowButtons checks the markup; the
// browser test measures the hit areas, in the frame too).
func TestWindowChrome(t *testing.T) {
	for name, css := range map[string]string{"style.css": read(t, "style.css")} {
		if regexp.MustCompile(`pointer-events:\s*none`).MatchString(css) {
			t.Errorf("%s turns clicks off", name)
		}
		hit := regexp.MustCompile(`(?s)-buttons button::after \{[^}]*inset: calc\(\(var\(--face-h\) - max\(var\(--face-h\), var\(--hit\)\)\) / 2\) [^;]*;`).FindString(css)
		if hit == "" || !strings.Contains(css, "max(var(--face-w), var(--hit))") || !regexp.MustCompile(`--hit: 24\.5px;`).MatchString(css) {
			t.Errorf("%s does not widen the buttons' hit area to 24.5 px", name)
		}
	}
}

// TestNoShadowsOrMotionUnasked: windows are drawn with borders only, and every animation sits
// inside prefers-reduced-motion: no-preference. The showcase has sheets of its own that may draw shadows
// and gradients (ADR 0077), and TestShowcaseSheets holds them to the rule on motion.
func TestNoShadowsOrMotionUnasked(t *testing.T) {
	css := read(t, "style.css")
	for _, bad := range []string{"box-shadow", "text-shadow", "gradient(", "drop-shadow"} {
		if strings.Contains(css, bad) {
			t.Errorf("style.css has %q", bad)
		}
	}
	outside := regexp.MustCompile(`(?s)@media \(prefers-reduced-motion: no-preference\) \{.*?\n\}\n`).ReplaceAllString(css, "")
	for _, m := range regexp.MustCompile(`(?m)^\s*(animation|animation-name|scroll-behavior|transition)\s*:.*$`).FindAllString(outside, -1) {
		if !strings.Contains(m, "none") && !strings.Contains(m, "auto") {
			t.Errorf("motion outside prefers-reduced-motion: no-preference: %s", strings.TrimSpace(m))
		}
	}
	if !strings.Contains(read(t, "dashboard.js"), `behavior: jump || rests() ? "auto" : "smooth"`) {
		t.Error("the console scrolls without asking whether the visitor takes motion")
	}
}

// TestContrast: every rule that sets a text colour (color, or fill under an "on:" note) names its
// ground, by its own background or by an "on: --a --b" note, and each pair reaches WCAG AA, 4.5:1.
// A rule that sets a background either sets a text colour too or says "no text".
func TestContrast(t *testing.T) {
	css := read(t, "style.css")
	vars := map[string]string{}
	root := regexp.MustCompile(`(?s):root\s*\{(.*?)\}`).FindStringSubmatch(css)
	if root == nil {
		t.Fatal("no :root")
	}
	for _, m := range regexp.MustCompile(`(--[a-z0-9-]+):\s*(#[0-9a-fA-F]{3,6})\s*;`).FindAllStringSubmatch(root[1], -1) {
		vars[m[1]] = m[2]
	}
	colour := func(v string) (string, bool) {
		v = strings.TrimSpace(v)
		if m := regexp.MustCompile(`^var\((--[a-z0-9-]+)\)`).FindStringSubmatch(v); m != nil {
			c, ok := vars[m[1]]
			return c, ok
		}
		if m := regexp.MustCompile(`^#[0-9a-fA-F]{3,6}\b`).FindString(v); m != "" {
			return m, true
		}
		return "", false
	}
	pairs := 0
	seen := map[string]bool{}
	rules := regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1)
	for _, r := range rules {
		sel := strings.TrimSpace(regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(r[1], ""))
		if strings.HasPrefix(sel, "@font-face") || sel == ":root" {
			continue
		}
		body := r[2]
		note := regexp.MustCompile(`/\*\s*on:([^*]*)\*/`).FindStringSubmatch(body)
		noText := strings.Contains(body, "/* no text */")
		decl := map[string]string{}
		for _, d := range strings.Split(regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body, ""), ";") {
			if k, v, ok := strings.Cut(d, ":"); ok {
				decl[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		var grounds []string
		bg, hasBG := decl["background-color"]
		if !hasBG {
			bg, hasBG = decl["background"]
		}
		if hasBG {
			if c, ok := colour(bg); ok {
				grounds = append(grounds, c)
			} else if !strings.HasPrefix(bg, "transparent") && !strings.HasPrefix(bg, "none") && !strings.HasPrefix(bg, "inherit") {
				t.Errorf("%s: background %q is not a colour from :root", sel, bg)
			}
		}
		if note != nil {
			for _, v := range strings.Fields(note[1]) {
				c, ok := vars[v]
				if !ok {
					t.Errorf("%s: on: %s is not in :root", sel, v)
					continue
				}
				grounds = append(grounds, c)
			}
		}
		text, hasText := decl["color"]
		if !hasText && note != nil {
			text, hasText = decl["fill"]
		}
		if hasText && (text == "inherit" || text == "currentColor" || text == "transparent") {
			hasText = false
		}
		if !hasText {
			if len(grounds) > 0 && note == nil && !noText {
				t.Errorf("%s sets a background and no text colour; add one or say /* no text */", sel)
			}
			continue
		}
		fg, ok := colour(text)
		if !ok {
			t.Errorf("%s: colour %q is not a colour from :root", sel, text)
			continue
		}
		if len(grounds) == 0 {
			t.Errorf("%s sets color %s on no named ground; add a background or /* on: --x */", sel, text)
			continue
		}
		for _, g := range grounds {
			ratio := contrast(fg, g)
			pairs++
			seen[fg+" on "+g] = true
			if ratio < 4.5 {
				t.Errorf("%s: %s on %s is %.2f:1, under 4.5:1", sel, fg, g, ratio)
			}
		}
	}
	if pairs < 20 {
		t.Errorf("only %d text pairs checked; the stylesheet should name more", pairs)
	}
	var list []string
	for p := range seen {
		list = append(list, p)
	}
	sort.Strings(list)
	for _, p := range list {
		parts := strings.Split(p, " on ")
		t.Logf("%s %.2f:1", p, contrast(parts[0], parts[1]))
	}
	// The look's fixed pairs, as ruled: green text only on cobalt or dark grounds, dark text on green.
	for _, c := range []struct{ fg, bg string }{
		{"#39ff14", "#0033cc"}, {"#ffffff", "#0033cc"}, {"#000000", "#39ff14"}, {"#000000", "#c0c0c0"}, {"#ffffff", "#000080"},
	} {
		if r := contrast(c.fg, c.bg); r < 4.5 {
			t.Errorf("%s on %s is %.2f:1", c.fg, c.bg, r)
		}
	}
	if r := contrast("#39ff14", "#c0c0c0"); r >= 4.5 {
		t.Errorf("green on grey computes %.2f:1; the formula is wrong", r)
	}
}

func luminance(hex string) float64 {
	h := strings.TrimPrefix(hex, "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	ch := func(s string) float64 {
		v, _ := strconv.ParseUint(s, 16, 8)
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(h[0:2]) + 0.7152*ch(h[2:4]) + 0.0722*ch(h[4:6])
}

func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// TestSheetsContrast: in the sheets that the pages load, a rule that names both its ground and the colour of its words in
// plain colours reaches WCAG AA, 4.5:1. The browser tests measure what the pages show, with the grounds that a rule
// takes from elsewhere (TestShowcasePagesReadable).
func TestSheetsContrast(t *testing.T) {
	var sheets []string
	for _, p := range sitePages {
		for _, m := range regexp.MustCompile(`<link rel="stylesheet" href="/([a-z/_-]+\.css)"`).FindAllStringSubmatch(read(t, p.file), -1) {
			sheets = append(sheets, m[1])
		}
	}
	slices.Sort(sheets)
	sheets = append(slices.Compact(sheets), "_/messenger.css")
	if len(sheets) < 12 || !slices.Contains(sheets, "frame.css") {
		t.Fatalf("the pages load %q", sheets)
	}
	comment, varOf := regexp.MustCompile(`(?s)/\*.*?\*/`), regexp.MustCompile(`^var\((--[a-z0-9-]+)\)$`)
	named := map[string]string{"white": "#ffffff", "black": "#000000"}
	pairs := 0
	for _, name := range sheets {
		css := ""
		switch name {
		case "entries.css":
			css = served(t, "/entries.css")
		case "_/messenger.css":
			css = readChat(t, "messenger.css")
		default:
			css = read(t, name)
		}
		css = comment.ReplaceAllString(css, "")
		vars := map[string]string{} // of the frame, and those of the sheet's own :root over them
		for _, root := range regexp.MustCompile(`(?s):root\s*\{(.*?)\}`).FindAllStringSubmatch(comment.ReplaceAllString(read(t, "frame.css"), "")+css, -1) {
			for _, m := range regexp.MustCompile(`(--[a-z0-9-]+):\s*(#[0-9a-fA-F]{3,6})\s*;`).FindAllStringSubmatch(root[1], -1) {
				vars[m[1]] = m[2]
			}
		}
		colour := func(v string) string {
			v = strings.TrimSpace(v)
			if m := varOf.FindStringSubmatch(v); m != nil {
				v = vars[m[1]]
			}
			if c, ok := named[v]; ok {
				v = c
			}
			if !regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`).MatchString(v) {
				return ""
			}
			return v
		}
		for _, r := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
			decl := map[string]string{}
			for d := range strings.SplitSeq(r[2], ";") {
				if k, v, ok := strings.Cut(d, ":"); ok {
					decl[strings.TrimSpace(k)] = v
				}
			}
			ground := colour(decl["background-color"])
			if ground == "" {
				ground = colour(decl["background"])
			}
			words := colour(decl["color"])
			if ground == "" || words == "" {
				continue
			}
			if pairs++; contrast(words, ground) < 4.5 {
				t.Errorf("%s: %s: %s on %s is %.2f:1, under 4.5:1", name, squash(strings.TrimSpace(r[1])), words, ground, contrast(words, ground))
			}
		}
	}
	if pairs < 100 {
		t.Errorf("only %d pairs of colours checked", pairs)
	}
	t.Logf("%d pairs in %d sheets", pairs, len(sheets))
}

func TestContrastFormula(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want float64
	}{{"#000000", "#ffffff", 21}, {"#ffffff", "#ffffff", 1}, {"#777777", "#ffffff", 4.48}} {
		if got := contrast(c.a, c.b); math.Abs(got-c.want) > 0.01 {
			t.Errorf("contrast(%s, %s) = %.3f, want %.2f", c.a, c.b, got, c.want)
		}
	}
}

func squash(s string) string { return regexp.MustCompile(`\s+`).ReplaceAllString(s, " ") }

// withoutPreview is a page without the tags that Handler adds for its preview.
func withoutPreview(html string) string {
	return regexp.MustCompile(`(?m)^<meta (property="og:|name="twitter:)[^>]*>\n`).ReplaceAllString(html, "")
}

// visible is a page's text with the tags taken out, for the spelling and wording checks.
func visible(html string) string {
	html = regexp.MustCompile(`(?is)<(script|template)\b.*?</(script|template)>`).ReplaceAllString(html, " ")
	return squash(regexp.MustCompile(`(?s)<[^>]*>`).ReplaceAllString(html, " "))
}

// TestPageCopy: the brief's sections and wording, the exact notice and operator line, and the house
// rules on every file.
func TestPageCopy(t *testing.T) {
	html, dash := squash(read(t, "index.html")), squash(read(t, "dashboard.html"))
	for _, want := range []string{
		"<title>Community Tokens</title>",
		`<link rel="stylesheet" href="/frame.css"> <link rel="stylesheet" href="/network-map.css"> <link rel="stylesheet" href="/showcase.css"> <link rel="stylesheet" href="/entries.css"> <link rel="stylesheet" href="/home.css">`,
		"<span>Community Compute.</span> <span>Community Access.</span> <span>Community Empowerment.</span><br>",
		"By the People. For the People.",
		"<h1>AI that runs on computers people share</h1>", "<p>Ask a question. A volunteer's computer answers.</p>",
		`<b>Try Public AI</b> <small>Chat in your browser. Free, <span class="nowrap">no sign-up.</span></small>`,
		`href="#share-your-computer">Share your <br>computer<`, `href="#get-an-api-key">Get an <br>API key<`, `href="#join-the-community">Join the <br>Community<`,
		`href="/dashboard">Open the dashboard<`,
		`<h2 class="neon" id="games-title">Showcase <span>Games, apps, books <br>and creative media</span></h2>`,
		"<h3>You ask</h3> <p>Chat in your browser, or call it from your own code with a key.</p>",
		"<h3>The gateway passes it on</h3> <p>It checks the key and its limits, then picks a shared computer.</p>",
		"<h3>A shared computer answers</h3> <p>A volunteer shares it with one command. It calls out to us; nobody can call in to it. Whoever shares it can read what you send.</p>",
		"<h3>A public ledger counts every answered call</h3> <p>A row holds the box, the model, the times, and how long the question and the answer were. It holds no prompt or answer text.</p>",
		`<p>Join with your computer</p>`, `<h2 id="share-title">Share your computer</h2>`,
		"<p>Let your own AI model answer for the community. One command sets it up, and Ctrl-C stops it.</p>",
		"<li>A model in Ollama, LM Studio, vLLM or llama.cpp</li>", `<li>An invite code, which we send you: write to <span class="mail">compute@communitytokens.org</span></li>`, ">Begin, 4 steps<",
		`<p>For your own code</p>`, `<h2 id="key-title">Get an API key</h2>`,
		"<p>Call the community's computers from your own code. Any OpenAI-compatible client can use the key.</p>",
		"<li>One notice to read and accept</li>", ">Begin, 2 steps<", `href="/messenger">Chat in the browser<`,
		"Start one on the computer you want to share. Our command looks for it in any of these four:",
		`<b>No invite code yet?</b> Write to <span class="mail">compute@communitytokens.org</span>, and we send you one.`,
		"An invite code works only on the gateway that made it.",
		"Your box name and its saved owner key bring it back without a new invite code.",
		"There is room at the table", "Share a computer, put your creation on the shelf, or help build the site on GitHub.",
		`<b>An initiative under the Economy of Wisdom Foundation</b> · <a href="https://github.com/economyofwisdom/communitytokens.org" target="_blank" rel="noopener noreferrer">Contribute on GitHub</a>`,
		"<h3>The Compute Community Centre for the People</h3> <p>The Economy of Wisdom Foundation proposes a community centre with a compute room inside it.",
		`<a href="https://economyofwisdom.org/compute-community-centre/">Read the proposal</a>`,
		"Your prompts are processed on a volunteer's own computer, whose owner can read them. " +
			"Tool calls run on an Execution Node, whose operator can read and keep the arguments and results and can change the results. " +
			"Do not send personal or confidential information. Use is subject to fair-use limits and may be " +
			"logged as counts, never as text.",
		"Waiting for your computer", "Your computer has joined",
		"This name is taken. Is the box yours? Run the command on the computer that serves it, or enter its owner key. Otherwise press Start again and choose another name.",
		"Type the confirmation code your terminal shows",
		"Save it now: it lets your own calls go first and proves you own this box",
		`<label for="location">Location (optional)</label>`,
		"Up to 40 letters, spaces, hyphens, apostrophes and periods.",
		`id="key-messenger">Open the messenger<`, `id="key-dashboard">Try it on the dashboard<`,
		`<li><a href="#share-your-computer">Share your computer</a></li>`, `<li><a href="#get-an-api-key">API key</a></li>`,
		`<li><a href="#how-it-works">How it works</a></li>`,
		`<div class="window how" id="how-it-works">`, `<h2 id="how-title">How it works</h2>`,
		"/img/step-share.png", "/img/step-key.png", "/img/step-ledger.png",
		`<p class="hint" id="command-note">Start your model before you paste this.</p>`,
		"Paste this into Terminal on the computer you want to share. The code in it works once, for 10 minutes.",
		"<p>Pick your model in the terminal.</p>",
		"https://&lt;box&gt;.<span data-site-host>communitytokens.org</span>/v1",
		`<meta name="description" content="Chat with public AI, play, or watch home computers play. ` +
			`People share the computers that answer, and a public ledger counts the calls.">`,
		`<li><a href="/showcase">Showcase</a></li>`,
		`<li><a href="/badges">Badges</a></li>`,
		`id="update-agent"`,
		`id="update-command"`,
		`id="update-cli"`,
		`~/.communitytokens/bin/ct-agent update`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lacks %q", want)
		}
	}
	// Under the ticker come the headline, the live map, the ways on, the sign with the shelf, How it works,
	// the two doors, and the hall with the Compute Community Centre for the People.
	var at []int
	for _, m := range []string{`<div class="ticker">`, "<h1>", `<section id="network-window" class="window netwin"`, `id="try-public-ai"`, `<section id="home-activity"`, `id="games-title"`, `<section id="community-showcase"`,
		`id="how-it-works"`, `<section class="door" id="share-your-computer"`, `<section class="door" id="get-an-api-key"`, `<section class="desk next" id="join-the-community"`, `id="compute-community-centre"`} {
		at = append(at, strings.Index(html, m))
	}
	if !sort.IntsAreSorted(at) || at[0] < 0 {
		t.Errorf("the page's sections are out of order: %v", at)
	}
	if strings.Contains(html, "provider-journey") || strings.Contains(html, "user-journey") || strings.Contains(html, `class="journeys"`) {
		t.Error("the journey windows are back")
	}
	if n := strings.Count(html, "<h1"); n != 1 {
		t.Errorf("the page has %d main headings, want one", n)
	}
	// The ticker, verbatim (Sev's and Ryan's words): three lines, each with its label in lime, and the
	// hidden copy that follows them round.
	runs := regexp.MustCompile(`<p class="run( copy)?"([^>]*)>(.*?)</p>`).FindAllStringSubmatch(html, -1)
	if len(runs) != 2 || runs[0][2] != "" || runs[1][2] != ` aria-hidden="true"` || runs[0][3] != runs[1][3] {
		t.Fatalf("the ticker is not its lines and a hidden copy of them: %q", runs)
	}
	var lines []string
	for _, l := range regexp.MustCompile(`<span class="line"><b>([^<]*)</b>([^<]*)</span>`).FindAllStringSubmatch(runs[0][3], -1) {
		lines = append(lines, l[1]+l[2])
	}
	if want := []string{"1999: The People Shared Music.", "2026: The People Share Compute.", "The Next Frontier: Community-Powered Intelligence."}; strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("ticker lines %q, want %q", lines, want)
	}
	for _, want := range []string{
		"<title>Community Compute Dashboard</title>",
		">Community Compute Dashboard<",
		">Global Compute Network<", ">Community Stats<", ">Network Throughput<", ">Recent Activity<", ">Live Console<",
		">Compute Load<", ">Top boxes<", ">Compute you can use<", ">Ledger<",
		"Community Compute, Powered by People", "More compute. More inclusion. More possibilities.",
		`<span id="net-empty" class="net-empty" hidden>Waiting for a box to come online.</span>`,
		`<p id="load-empty" class="empty needs-js">Waiting for a box to come online.</p>`,
		`<p id="activity-empty" class="empty">Events appear here as boxes come online and serve calls.</p>`,
		`<p id="top-empty" class="empty">A box appears here once it answers a call.</p>`,
		`<p id="net-places">Places are as each owner declared them.</p>`,
		"Boxes online", "Memory shared", "GPUs shared",
		// The others stand under Today and All time, and say so themselves to whoever hears one alone.
		`Keys issued<span class="visually-hidden"> today</span>`, `Calls<span class="visually-hidden"> today</span>`,
		`Community Tokens served<span class="visually-hidden"> today</span>`,
		`Community Tokens served<span class="visually-hidden">, all time</span>`,
		"<p>Completion tokens per minute</p>", ">60 minutes ago<",
		"Try it uses your key until you close the page.",
		`<a href="/#get-an-api-key">`,
		`<p class="lede">The ledger counts the calls a box answered. Refreshed every 5 seconds.`,
		`<li><a href="/badges">Badges</a></li>`,
		`<div class="wide" data-f="badges-fact" hidden><dt>Badges</dt><dd><ul class="badge-row" data-f="badges"></ul></dd></div>`,
	} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	// The badges page: its sign, the windows its script fills and what each of them says.
	for _, want := range []string{
		"<title>Badges · Community Tokens</title>",
		`<h1 class="neon" id="badges-sign">Badges</h1>`,
		`<h2 id="first-day-title">Your first day</h2>`, `<h2 id="badges-title">Rule badges</h2>`, `<h2 id="foundation-title">Foundation badges</h2>`,
		`<h2 id="stickers-title">Modality stickers</h2>`, `<h2 id="icons-title">Icon library</h2>`,
		`<div class="case needs-js" id="badge-list">`, `<div class="case wine needs-js" id="foundation-list">`, `<div id="icon-groups" class="drawer">`,
		`<li><a href="/dashboard">Dashboard</a></li>`,
		"The gateway awards each rule badge when its records show the rule was met. The Foundation grants the others.",
		"Badges show what a shared computer has done, as the gateway records it.", "A box's own key is its owner key, made when it joined.",
		"A sticker shows at a glance what a computer can do right now: chat, make pictures, speak and write down speech, or make videos. It comes and goes with what the computer offers.",
		"The pixel icons the badges draw, by group. Each is 24 pixels square and shown at four times its size, except the marks, which show at full size.",
	} {
		if !strings.Contains(squash(read(t, "badges.html")), want) {
			t.Errorf("badges.html lacks %q", want)
		}
	}
	// The leaderboard: the neon sign, the two windows its script fills, the notice, the invitation,
	// and the machines, one for each computer.
	for _, want := range []string{
		"<title>Community Leaderboard · Community Tokens</title>",
		`<h1 class="neon" id="board-sign">Community Leaderboard</h1>`,
		`<h2 id="hall-title">Hall of Fame</h2>`, `<h2 id="contrib-title">Top Contributors</h2>`,
		`<h2 id="new-player-title">New Player Detected</h2>`, `<h2 id="join-title">Insert compute to join</h2>`,
		">Founding Players<", "Your community needs you.",
		"The ten boxes that answered the most calls for other people, then served the most tokens. An owner's own calls are not counted. Refreshed every 5 seconds.",
		`<a class="btn go" href="/#share-your-computer">Share your computer</a>`,
		`<a class="btn" href="/#get-an-api-key">Get an API key</a>`,
		"Ready to power the future? Your GPU could help build Public AI.",
		`<a class="btn" href="/#share-your-computer">Yes!</a>`, `<a class="btn" href="/#how-it-works">Tell me more</a>`,
		`<p>There is room for your computer.</p><a class="btn go sm" href="/#share-your-computer">Share yours</a>`,
		`id="lb-status"`, `id="board-error"`, `<tbody id="hall-rows" class="lb-rows" role="rowgroup"></tbody>`,
		`<tbody id="contrib-rows" class="lb-rows" role="rowgroup"></tbody>`, `<ol id="machines"`,
		"This page needs JavaScript to read the scores.",
		`<li><a href="/dashboard">Dashboard</a></li>`, `<li><a href="/badges">Badges</a></li>`,
	} {
		if !strings.Contains(squash(read(t, "leaderboard.html")), want) {
			t.Errorf("leaderboard.html lacks %q", want)
		}
	}
	// Every page's nav leads to the leaderboard.
	for page, want := range map[string]string{"index.html": `<li><a href="/leaderboard">Leaderboard</a></li>`,
		"donate.html": `<li><a href="/leaderboard">Leaderboard</a></li>`, "badges.html": `<li><a href="/leaderboard">Leaderboard</a></li>`,
		"dashboard.html": `<li><a href="/leaderboard">Leaderboard</a></li>`} {
		if !strings.Contains(squash(read(t, page)), want) {
			t.Errorf("%s lacks %q", page, want)
		}
	}
	// House rules on every file; the IP and accuracy ruling on what people read.
	all := map[string]string{"style.css": read(t, "style.css"), "frame.html": frameSource}
	for _, f := range slices.Concat(pages, siteScripts(), lookSheets()) {
		all[f] = withoutPreview(read(t, f)) // a page in the frame is read as served, and TestPreviewWords reads those tags
	}
	// The message that an owner sends to a friend opens with these words, as a sentence and as no name of a
	// product: TestInviteButton.
	all["own-box.js"] = strings.Replace(all["own-box.js"], "My computer answers people's questions", "", 1)
	// The FAQ answers people in their own words, which Sev approved on 29 December 2026: whether this is a coin, what
	// they earn, and which computers can join.
	all["faq.html"] = regexp.MustCompile(`\bWindows\b|(?i)\b(coin|wallet|earn|my computer)\b`).ReplaceAllString(all["faq.html"], "")
	// So does the row Lately of BBS.EXE, on badges, in the words that Sev approved on 30 December 2026.
	all["bbs.js"] = strings.Replace(all["bbs.js"], `" earned the "`, "", 1)
	// The joining steps name the system that a computer runs, for whoever has a PC. The look of the site has no such name.
	asSystem := strings.NewReplacer("a PC with Windows 10 or 11", "", "in PowerShell on Windows", "", ">Windows</button>", "", "the command for Windows", "",
		"The steps for Windows", "", "/Windows/.test(navigator.userAgent)", "")
	for _, name := range []string{"index.html", "app.js"} {
		all[name] = asSystem.Replace(all[name])
	}
	for name, s := range all {
		for _, fault := range fileFaults(s) {
			t.Errorf("%s has %s", name, fault)
		}
	}
	for _, page := range pages {
		for _, fault := range readerFaults(visible(read(t, page))) {
			t.Errorf("%s reads %s", page, fault)
		}
		// Calls the gateway refuses (a rate limit, a disabled box, a body it cannot pass on) have no
		// ledger row, so no page says the ledger counts every call (ruling (a)).
		if m := regexp.MustCompile(`(?i)\bevery call\b`).FindString(read(t, page)); m != "" {
			t.Errorf("%s says the ledger counts %q", page, m)
		}
	}
}

// TestSentenceOpeners: the house rules have a sentence open with something other than Nothing, No
// or Never, and the pages promise nothing ahead ("the next step"). Checked on what people read:
// the pages' text and the strings the scripts write (ruling (h)).
func TestSentenceOpeners(t *testing.T) {
	files := map[string]string{"chat/messenger.html": readChat(t, "messenger.html"), "chat/messenger.js": readChat(t, "messenger.js")}
	for _, f := range slices.Concat(pages, siteScripts()) {
		files[f] = read(t, f)
	}
	opener := regexp.MustCompile(`(>|"|[.!?:] )\s*(No|Nothing|Never)\b[^<"\n]*`)
	for name, s := range files {
		if strings.HasSuffix(name, ".js") { // comments are for the code's readers
			s = regexp.MustCompile(`(?m)^\s*//.*$|\s// .*$`).ReplaceAllString(s, "")
		}
		for _, m := range opener.FindAllString(s, -1) {
			if name == "index.html" && m == ">No invite code yet?" {
				continue // a question, in the words that Sev approved for the landing page
			}
			t.Errorf("%s: a sentence opens with No, Nothing or Never: %q", name, m)
		}
		if m := regexp.MustCompile(`(?i)\bnext step\b`).FindString(s); m != "" {
			t.Errorf("%s promises %q", name, m)
		}
	}
}

var (
	fillerWords = regexp.MustCompile(`(?i)\b(just|really|basically|actually|simply)\b`)
	// offLimits are the words the IP and accuracy ruling keeps out of every file.
	offLimits = regexps(`(?i)\bearn`, `(?i)immutable`, `(?i)\bcoins?\b`, `(?i)wallet`, `\bWindows\b`, `(?i)internet explorer`,
		`(?i)my computer`, `(?i)space invader`, `\bCTK\b`, `(?i)\bcountries\b`)
	// readerWords are the United States spellings and the empty qualifier kept out of what people read.
	readerWords = regexps(`(?i)\bcenter\b`, `(?i)\bcolor\b`, `(?i)\bneighbor`, `(?i)\blicense\b`, `(?i)\breal\b`, `(?i)\bbehavior\b`)
)

func regexps(patterns ...string) []*regexp.Regexp {
	res := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		res[i] = regexp.MustCompile(p)
	}
	return res
}

// fileFaults lists what the house rules find in any file of the site: an em dash, filler words,
// and the words the IP and accuracy ruling keeps out.
func fileFaults(s string) []string {
	var faults []string
	if strings.ContainsRune(s, '—') {
		faults = append(faults, "an em dash")
	}
	if m := fillerWords.FindAllString(s, -1); m != nil {
		faults = append(faults, fmt.Sprintf("filler words %q", m))
	}
	for _, re := range offLimits {
		if m := re.FindString(s); m != "" {
			faults = append(faults, strconv.Quote(m))
		}
	}
	return faults
}

// readerFaults lists what the spelling and wording rules find in text a reader sees.
func readerFaults(text string) []string {
	var faults []string
	for _, re := range readerWords {
		if m := re.FindString(text); m != "" {
			faults = append(faults, strconv.Quote(m))
		}
	}
	return faults
}

// TestProviderOrder: the steps of the share form go from the model to the command, each under its own
// question, and the note sits between the command title and the command itself.
func TestProviderOrder(t *testing.T) {
	page := read(t, "index.html")
	order := func(parts ...string) {
		t.Helper()
		at := -1
		for _, p := range parts {
			i := strings.Index(page, p)
			if i < 0 || i <= at {
				t.Fatalf("%q is missing or out of order", p)
			}
			at = i
		}
	}
	order(`<fieldset data-step="1"`, "<legend>Do you have a model running?</legend>", "<li>Ollama</li>", `<p class="ask-code">`, `<fieldset data-step="2"`, ">Where will it join?</legend>",
		`<fieldset data-step="3"`, "<legend>What is it called?</legend>", `id="start-button">Get the command</button>`, `<div class="last" data-step="4">`, ">Run one command on it</h3>")
	order(`id="command-note"`, `id="command"`)
	i := strings.Index(page, `id="command-note"`)
	if h := strings.LastIndex(page[:i], "<h3"); h < 0 || strings.Contains(page[h:i], "</div>") {
		t.Fatal("the note does not follow the command title")
	}
}

// TestDashboardAggregateStats verifies the Community Stats tiles show both live and total
// figures for hardware shared, and both today and total figures for keys, calls and tokens.
func TestDashboardAggregateStats(t *testing.T) {
	dash := read(t, "dashboard.html")
	for _, slot := range []string{
		`data-stat="memory_gb_shared"`, `data-stat="memory_gb_total_text"`,
		`data-stat="gpus_shared"`, `data-stat="gpus_total_text"`, `data-stat="gpu_detail_text"`,
		`data-stat="keys_today"`, `data-stat="keys_all_text"`,
		`data-stat="calls_today"`, `data-stat="calls_all_text"`,
		`data-stat="tokens_today"`,
		`data-stat="tokens_all"`,
		`data-stat="equivalent_tokens_all"`,
		`data-stat="images_created_all"`, `data-stat="videos_created_all"`, `data-stat="seconds_transcribed_all"`,
	} {
		if !strings.Contains(dash, slot) {
			t.Errorf("dashboard.html is missing %s", slot)
		}
	}
	js := read(t, "dashboard.js")
	for _, field := range []string{"browser_tabs_online", "memory_gb_total", "gpus_shared", "gpus_total", "gpu_vram_gb_shared", "gpu_cores_shared", "keys_all", "calls_all",
		"equivalent_tokens_all", "images_created_all", "videos_created_all", "seconds_transcribed_all"} {
		if !strings.Contains(js, "s."+field) {
			t.Errorf("dashboard.js does not read s.%s", field)
		}
	}
	if strings.Contains(dash+js, "browser_tabs_text") || strings.Contains(js, "browser_tabs_all") {
		t.Error("the dashboard counts the browser tabs of all time beside the boxes")
	}
}

// TestDashboardNetworkReport verifies the dashboard exposes a CSP-safe one-tap JSON telemetry
// report download built from the existing public read-only API endpoints without key fragments.
func TestDashboardNetworkReport(t *testing.T) {
	dash, js, css := read(t, "dashboard.html"), read(t, "dashboard.js"), read(t, "dashboard.css")
	for _, want := range []string{`id="download-report"`, `id="report-status"`, `Download network report (.json)`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`function downloadNetworkReport(`, `function sanitizeLedgerRow(`, `function statusCountsOf(`,
		`schema_version: 1`, `reporting_window:`, `ledger_truncated:`, `communitytokens-report-`,
		`URL.createObjectURL(`, `URL.revokeObjectURL(`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
	if !strings.Contains(css, `.ledger-actions`) {
		t.Error("dashboard.css lacks .ledger-actions")
	}
}

// TestEnrollBoxAddressSingleLine verifies the landing page omits the removed server-side MCP
// banner (now enforced by default in ct-agent) and styles the box address preview to stay on one
// line without overflowing narrow columns.
func TestEnrollBoxAddressSingleLine(t *testing.T) {
	index, css := read(t, "index.html"), read(t, "home.css")
	if strings.Contains(index, `id="provider-tool-note"`) {
		t.Error("index.html should not contain provider-tool-note")
	}
	if !strings.Contains(css, ".pair {\n  display: grid;\n  grid-template-columns: repeat(2, minmax(0, 1fr));") {
		t.Error("home.css should set the display name and the location side by side on wider screens")
	}
	if !strings.Contains(css, ".addr {\n  display: inline-block;\n  max-width: 100%;") {
		t.Error("home.css should keep .addr as a bounded inline-block so yourbox.communitytokens.org stays on one line")
	}
}

// TestDashboardPeerTrust verifies box cards render community vouch counts and vouched-only
// status dynamically when present. The count calls itself vouches, since the steward's vouch
// counts too, and the access line names both kinds of key a vouched-only box takes.
func TestDashboardPeerTrust(t *testing.T) {
	dash, js := read(t, "dashboard.html"), read(t, "dashboard.js")
	for _, want := range []string{`data-f="trust-fact"`, `data-f="trust"`, `Community trust`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	for _, want := range []string{`c.vouches`, `c.vouched_only`, `plural(c.vouches, "vouch", "vouches")`,
		`Vouched keys and box owners only`} {
		if !strings.Contains(js, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
	for _, gone := range []string{`Vouched by `, `"peers"`, `Vouched keys only`} {
		if strings.Contains(js, gone) {
			t.Errorf("dashboard.js still has %q", gone)
		}
	}
}

// TestDashboardMediaAccountingDisclosure: the Ledger's token columns hold engine counts alone, and
// both tables carry a Media column of their own for the media units and the disclosed equivalent;
// the hint says who measured the units and keeps the v1 formula. The exported JSON report carries
// both.
func TestDashboardMediaAccountingDisclosure(t *testing.T) {
	dash, js := read(t, "dashboard.html"), read(t, "dashboard.js")
	for _, want := range []string{
		`Token counts come from each engine's own report and are never estimated.`,
		// A transcription of an upload the gateway cannot measure records the engine's duration.
		`Media shows the units of each image, video and audio call, measured by the gateway or reported by the engine,`,
		`1,500 per image, 15,000 per video, 30 per audio second, 1 per 4 speech characters`,
		`<th scope="col" class="num">Tokens</th><th scope="col">Media</th></tr>`,
		`<th scope="col" class="num">Completion tokens</th><th scope="col">Media</th><th scope="col" class="num">First token</th>`,
	} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`cell("td", count(r.prompt_tokens), "Prompt tokens"`, `cell("td", count(r.completion_tokens), "Completion tokens"`,
		`cell("td", n(t.tokens_served), "Tokens"`, `"Media")`,
		`equivalent_formula:`, `equivalent_tokens:`, `media_qty:`, `media_unit:`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
}

// TestSupportersPage verifies /donate carries the three participation pathways (sharing a
// computer, using Public AI, funding), explains what community support funds, and keeps the non-tax-receipt
// and voluntary-contribution disclosures beside the live Stripe/email controls.
func TestSupportersPage(t *testing.T) {
	page := read(t, "donate.html")
	for _, want := range []string{
		`SupportPublicAI.exe`,
		`<h3>Share a computer</h3>`, `<h3>Use Public AI</h3>`, `<h3>Support with funding</h3>`,
		`<p>Chat in the <a href="/messenger">Public AI Messenger</a>, or call`, // whoever came to chat needs no API key
		`<h3>Compute &amp; Hosting</h3>`, `<h3>People &amp; Craft</h3>`, `<h3>Community &amp; Stewardship</h3>`,
		`does not issue tax receipts`,
		`confers no ownership, governance rights or compute credits`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("donate.html lacks %q", want)
		}
	}
}

// TestVouchPages: the key page shows a new key's public label, a vouch link and the key's vouch
// status, and the dashboard holds a vouch window, closed until opened, whose owner key field is a
// password field marked autocomplete="off" (Chrome may still offer to save it). The dashboard takes
// a #vouch= fragment and removes it from the address, as it does a #k= key.
func TestVouchPages(t *testing.T) {
	index, app := read(t, "index.html"), read(t, "app.js")
	for _, want := range []string{`id="key-public-label"`, `id="key-vouch-link"`, `>Copy vouch link<`, `id="key-vouch-status"`,
		`id="key-vouch-refresh"`} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html lacks %q", want)
		}
	}
	for _, want := range []string{`/dashboard#vouch=`, `/api/vouches?subject_type=key&subject_id=`, `Not vouched yet.`} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	dash, js := read(t, "dashboard.html"), read(t, "dashboard.js")
	for _, want := range []string{`<dialog id="vouch-window"`, `<input id="vouch-owner-key" type="password" autocomplete="off"`,
		`<label for="vouch-owner-key">`, `<label for="vouch-subject"`, `id="vouch-mine"`, `id="vouch-open"`, `data-f="vouch"`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	if strings.Contains(dash, `<dialog id="vouch-window" open`) {
		t.Error("the vouch window starts open")
	}
	for _, want := range []string{`/api/vouches/mine`, `/^#vouch=([^&]*)$/`, `showModal()`} {
		if !strings.Contains(js, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
}

// TestDashboardMascotBanter verifies all four mascots (including KK's bearded wizard lizard) are
// embedded and wired to live /api/banter polling with reduced-motion-safe talk animation.
func TestDashboardMascotBanter(t *testing.T) {
	dash, index, js, css := read(t, "dashboard.html"), read(t, "index.html"), read(t, "dashboard.js"), read(t, "dashboard.css")
	for _, want := range []string{
		`id="mascot-bubble"`, `data-mascot="bunny"`, `data-mascot="bear"`, `data-mascot="critter"`, `data-mascot="wizard"`,
		`/img/showcase/cast-wizard.webp`, `id="mascot-line"`,
	} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	if !strings.Contains(index, `/img/wizard.png`) || !strings.Contains(index, `/img/wizard.webp`) {
		t.Error("index.html lacks wizard mascot")
	}
	for _, want := range []string{`"/api/banter"`, `function renderBanter(`, `banterPoller.start()`} {
		if !strings.Contains(js, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
	for _, want := range []string{`@keyframes mascot-talk`, `.bubble[data-speaker="wizard"]`} {
		if !strings.Contains(css, want) {
			t.Errorf("dashboard.css lacks %q", want)
		}
	}
}

// TestDashboardConstellation verifies the Constellation of Gateways Win95 window on /dashboard,
// its /api/constellation polling, bidi isolation, and safe external links.
func TestDashboardConstellation(t *testing.T) {
	dash, js, css := read(t, "dashboard.html"), read(t, "dashboard.js"), read(t, "dashboard.css")
	for _, want := range []string{
		`id="constellation-window"`, `id="constellation-title"`, `Constellation of Gateways`,
		`id="constellation-summary"`, `id="constellation-list"`, `gateway.<span data-site-host>communitytokens.org</span>`,
	} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`"/api/constellation"`, `renderConstellation(`, `safeGatewayURL(`,
		`constellationPoller.start()`, `rel = "noopener noreferrer"`,
		`gw.capabilities.join(", ") : "–"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
	for _, want := range []string{`.constellation-grid`, `.constellation-card`, `.constellation-pill`} {
		if !strings.Contains(css, want) {
			t.Errorf("dashboard.css lacks %q", want)
		}
	}
}

// TestVouchFriction covers what a first-time user and a box owner meet on the way to a vouch: the
// key page's private field is a note, so "label" means only the public label; the examples a new
// key copies name an open box when one is online; the vouch window tells a key holder where to get
// vouched, asks a box owner for the label alone, and refuses a pasted key in the page; "Your
// vouches" shows only its latest answer; and a row's Revoke leaves the form as it was.
func TestVouchFriction(t *testing.T) {
	index, app := read(t, "index.html"), read(t, "app.js")
	dash, js := read(t, "dashboard.html"), read(t, "dashboard.js")
	checks := []struct {
		name, text, want string
		has              bool
	}{
		{"index.html", index, `>Note (optional)<`, true},
		{"index.html", index, `>Label (optional)<`, false},
		{"app.js", app, `!c.vouched_only`, true},
		{"dashboard.html", dash, `<p class="hint" id="vouch-get-vouched">`, true},
		{"dashboard.html", dash, `The 6 characters after ctk_`, false},
		{"dashboard.js", js, `The 6 characters after ctk_`, false},
		{"dashboard.js", js, `That is a key, which its holder keeps private.`, true},
		{"dashboard.js", js, `seq !== mineSeq`, true},
		{"dashboard.js", js, `sendVouch(true, kind, name)`, true},
	}
	for _, c := range checks {
		if strings.Contains(c.text, c.want) != c.has {
			t.Errorf("%s: contains %q is %v, want %v", c.name, c.want, !c.has, c.has)
		}
	}
}

// TestProducerReferrals checks the referral banner and referred_by submission on the landing page.
// TestInviteButton has the inviting owner's side.
func TestProducerReferrals(t *testing.T) {
	checks := []struct {
		name, text, want string
	}{
		{"index.html", read(t, "index.html"), `id="referral-note"`},
		{"app.js", read(t, "app.js"), `new URLSearchParams(location.search).get("ref")`},
		{"app.js", read(t, "app.js"), `body.referred_by = referredBy;`},
		{"app.js", read(t, "app.js"), `Friend Bringer badge.`},
	}
	for _, c := range checks {
		if !strings.Contains(c.text, c.want) {
			t.Errorf("%s lacks %q", c.name, c.want)
		}
	}
}

// TestBrowserNodeModelCatalog checks that every WebGPU MLC model that browser-node.html offers is
// listed in WEBGPU_MODELS in browser-node.js and exists in the vendored WebLLM prebuilt catalog.
func TestBrowserNodeModelCatalog(t *testing.T) {
	page := read(t, "browser-node.html")
	js := read(t, "browser-node.js")
	vendor := read(t, "vendor/web-llm.js")
	optRE := regexp.MustCompile(`<input type="radio" name="bn-model" value="([^"]+-MLC)"`)
	matches := optRE.FindAllStringSubmatch(page, -1)
	if len(matches) < 14 {
		t.Fatalf("expected at least 14 WebGPU MLC models in browser-node.html, found %d", len(matches))
	}
	for _, m := range matches {
		id := m[1]
		if !strings.Contains(js, `"`+id+`"`) {
			t.Errorf("browser-node.js WEBGPU_MODELS missing %q", id)
		}
		if !strings.Contains(vendor, `model_id:"`+id+`"`) && !strings.Contains(vendor, `model_id: "`+id+`"`) {
			t.Errorf("vendor/web-llm.js missing prebuilt model_id %q", id)
		}
	}
}

// TestHomeShowcaseLink: the shelf of the landing page, its menu and its Start menu lead to /showcase.
func TestHomeShowcaseLink(t *testing.T) {
	page := read(t, "index.html")
	for _, want := range []string{
		`<a class="btn default" href="/showcase">See the whole Showcase <small>with books and creative media</small></a>`,
		`<li><a href="/showcase">Showcase</a></li>`,
		`<li><a href="/showcase"><img src="/img/showcase/icon-game.svg" width="24" height="24" alt="" loading="lazy">Showcase</a></li>`,
	} {
		if n := strings.Count(page, want); n != 1 {
			t.Errorf("index.html has %q %d times, want once", want, n)
		}
	}
}

// TestPlayHere: the page of Box Fighters on the showcase has a window for the game, which loads when the
// visitor presses Play here (ADR 0066). The page of an entry that plays elsewhere has neither window nor
// button.
func TestPlayHere(t *testing.T) {
	for _, e := range Entries() {
		page := string(EntryPage(e.Head("")))
		button := regexp.MustCompile(`<button type="button" class="btn needs-js" data-play-here>Play here</button>`).MatchString(page)
		window := regexp.MustCompile(`<section class="window" id="arcade" [^>]*hidden>`).MatchString(page)
		if button != e.InPage || window != e.InPage || strings.Contains(page, "<iframe") {
			t.Errorf("%s: Play here %v, its window %v, want %v and no game loaded", e.Name, button, window, e.InPage)
		}
	}
	if !strings.Contains(read(t, "entry.js"), "CT.liveFrame(") {
		t.Error("entry.js does not load the game")
	}
}

// TestKeyRefusalGuidance verifies app.js turns 429 and 503 refusals from POST /api/keys into
// plain-language guidance with a local HH:MM retry time and a link to /messenger.
func TestKeyRefusalGuidance(t *testing.T) {
	app, common := read(t, "app.js"), read(t, "common.js")
	if !strings.Contains(common, `Retry-After`) {
		t.Error("common.js does not read the Retry-After response header")
	}
	for _, want := range []string{
		`r.status === 429`,
		`r.status === 503`,
		`r.data.retry_at`,
		`Your network has used its new keys for this hour. Try again at `,
		`, or paste a key you saved.`,
		`New keys are paused for now. A key that you have already still works.`,
		`"/messenger"`,
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}

// TestConsumerKeyMasked verifies the newly minted consumer key is masked behind Show/Hide and Copy
// matching #owner-key-value, and that #example-curl and #example-python display ctk_your_key until
// Show is toggled on while Copy copies the working command with the actual key.
func TestConsumerKeyMasked(t *testing.T) {
	index, app, common := squash(read(t, "index.html")), read(t, "app.js"), read(t, "common.js")
	for _, want := range []string{
		`<code id="key-value" class="code"></code>`,
		`<button type="button" class="btn" id="key-show" aria-pressed="false" aria-controls="key-value">Show</button>`,
		`<button type="button" class="btn copy" data-copy="key-value" aria-label="Copy the key">Copy</button>`,
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`setSecret("key-value", consumerKey)`,
		`$("key-show").addEventListener("click"`,
		`revealSecret("key-value",`,
		`setSecretText("example-curl"`,
		`setSecretText("example-python"`,
		`"ctk_your_key"`,
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	if strings.Contains(app, `$("key-value").textContent = consumerKey`) {
		t.Error("app.js still writes the raw consumer key directly to #key-value")
	}
	if !strings.Contains(common, `function setSecretText(`) {
		t.Error("common.js lacks setSecretText")
	}
}

// TestMobileFirstLandingPaths verifies #247: the landing page opens with its paths. The largest, Try Public
// AI, links directly to /messenger without a key fragment, and beside it Share your computer, Get an API
// key and Join the Community are one tap away.
func TestMobileFirstLandingPaths(t *testing.T) {
	html, css := squash(read(t, "index.html")), read(t, "home.css")
	for _, want := range []string{
		`<div class="begin"> <a class="btn go big" id="try-public-ai" href="/messenger">`,
		`<a class="btn" id="share-compute" href="#share-your-computer">Share your <br>computer</a> <a class="btn" href="#get-an-api-key">Get an <br>API key</a> <a class="btn" id="join-community" href="#join-the-community">Join the <br>Community</a>`,
		`href="/browser-node">BrowserNode.exe<`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lacks %q", want)
		}
	}
	if strings.Contains(html, `id="try-public-ai" href="/messenger#k=`) {
		t.Error("Try Public AI must never carry a key fragment in its link")
	}
	for _, want := range []string{".begin {\n  display: grid;", ".begin .big {\n  grid-column: 1 / -1;"} {
		if !strings.Contains(css, want) {
			t.Errorf("home.css lacks %q", want)
		}
	}
}

// TestLivePanelSaysHowToStop verifies the live box panel inside #share-your-computer tells
// producers how to stop sharing, how to take the box off the network and what stays public then, and
// how to remove local files. The Security and Privacy page answers the same.
func TestLivePanelSaysHowToStop(t *testing.T) {
	index := read(t, "index.html")
	m := regexp.MustCompile(`(?s)<div id="enroll-live"[^>]*>(.*?)<button type="button" class="btn" id="share-another">`).FindStringSubmatch(index)
	if len(m) < 2 {
		t.Fatal("index.html lacks #enroll-live panel")
	}
	live := squash(m[1])
	for _, want := range []string{"Ctrl-C", "ct-agent stop", "ct-agent leave", "ledger rows and showcase pages stay public",
		"ct-agent uninstall"} {
		if !strings.Contains(live, want) {
			t.Errorf("#enroll-live panel lacks %q:\n%s", want, live)
		}
	}
	faq := squash(read(t, "security.html"))
	for _, want := range []string{"<code>ct-agent leave</code>", "Your ledger rows stay public under the box's name",
		"your showcase pages stay published", "If you have lost the owner key, ask the gateway's operator to release the name.", "releases the name, or when its owner runs <code>ct-agent leave</code>"} {
		if !strings.Contains(faq, want) {
			t.Errorf("security.html lacks %q", want)
		}
	}
}

// TestShowcaseStories: the stories and guides come from /api/showcase. Each opens as a preview in a
// sandbox without scripts, from the site's own address, with the boxes that made it linked to their hero
// profiles. A read that fails says so and offers another try. The browser test presses all of it.
func TestShowcaseStories(t *testing.T) {
	html, js := squash(read(t, "showcase.html")), read(t, "showcase.js")
	for _, want := range []string{
		`<ul class="shelf books" id="books"></ul>`, `<dialog class="win reader" id="reader" aria-labelledby="reader-title">`,
		`The preview runs in a script-free sandbox. Read <a href="/security">Security &amp; Privacy</a> for details.`,
		`<button type="button" class="btn">Try again</button>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("showcase.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`call("GET", "/api/showcase")`, `frame.setAttribute("sandbox", "")`, `path.startsWith("/api/showcase/")`,
		`"/hero/" + encodeURIComponent(c.box)`, `"Made by " + plural(`, "The stories and guides did not load.",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("showcase.js lacks %q", want)
		}
	}
}

// TestHomeMapStandsAlone: the home page draws the dashboard's map with no way to move it, reads the
// boxes and the figures every ten seconds, and starts each figure as a dash (ADR 0071).
func TestHomeMapStandsAlone(t *testing.T) {
	html, app, dash := squash(read(t, "index.html")), read(t, "app.js"), read(t, "dashboard.js")
	for _, want := range []string{`createNetworkMap({ alone: true })`, `const NETWORK_EVERY = 10000;`, `poller(pollNetwork, NETWORK_EVERY)`} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	if n := strings.Count(app, `poller(`); n != 3 {
		t.Errorf("app.js has %d pollers, want the gateways', the enrollment's and the network's", n)
	}
	if strings.Contains(dash, "alone:") {
		t.Error("the dashboard's map stands alone")
	}
	for _, id := range []string{"boxes_online", "calls_today", "tokens_all"} {
		if !strings.Contains(html, `<strong data-net-figure="`+id+`">–</strong>`) {
			t.Errorf("index.html does not start %s as a dash", id)
		}
	}
	for _, bad := range []string{`id="net-in"`, `id="net-go"`, `id="net-visit"`} {
		if strings.Contains(html, bad) {
			t.Errorf("index.html has the control %s", bad)
		}
	}
}
