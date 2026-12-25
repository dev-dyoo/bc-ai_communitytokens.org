package web

import (
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var (
	pages   = []string{"index.html", "dashboard.html", "badges.html", "donate.html", "leaderboard.html", "showcase.html", "hero.html", "security.html"}
	scripts = []string{"common.js", "app.js", "dashboard.js", "network-map.js", "badges.js", "donate.js", "leaderboard.js", "showcase.js", "hero.js", "security.js", "window-buttons.js"}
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
		"/security":                            "text/html; charset=utf-8",
		"/security.js":                         "text/javascript; charset=utf-8",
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
		"/img/stars.svg":                       "image/svg+xml",
		"/img/favicon-32.png":                  "image/png",
		"/img/apple-touch-icon.png":            "image/png",
		"/img/hero.webp":                       "image/webp",
		"/img/hero.png":                        "image/png",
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
	for _, p := range []string{"/index.html", "/dashboard.html", "/dashboard/", "/badges.html", "/badges/", "/leaderboard.html", "/leaderboard/", "/donate.html", "/donate/", "/showcase.html", "/showcase/", "/hero.html", "/hero/", "/hero/a", "/hero/a/b", "/security.html", "/security/", "/fonts/", "/fonts", "/img/", "/img", "/img/icons/", "/img/icons",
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

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(files, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// links are the only addresses on another site a page may carry: anchors a reader follows. The
// browser loads nothing from them (a <link rel="license"> is not fetched).
var links = map[string]bool{
	"https://fighters.app.communitytokens.org/":              true, // Box Fighters, our own app (ADR 0066)
	"https://economyofwisdom.org/compute-community-centre/":  true,
	"https://github.com/economyofwisdom/communitytokens.org": true,
	"https://www.gnu.org/licenses/agpl-3.0.en.html":          true,
	"https://creativecommons.org/licenses/by-nc-nd/4.0/":     true,
	"https://bc-ai.ca/":              true, // the partner the landing page's footer names (ADR 0027)
	"mailto:sev@economyofwisdom.com": true, // the donation page's line for giving by email
	"https://&lt;box&gt;.":           true, // the API address the AI user section shows as text, up to the site's host
}

// TestPageKeepsToCSP: the pages run under script-src 'self' and style-src 'self', so they have no
// inline script, style or handler; their scripts write API values as text and keep secrets in
// memory (rulings T6-1, T6-2). The dashboard's scripts run in the head, so it can take a key from
// the address before the first paint.
func TestPageKeepsToCSP(t *testing.T) {
	wantScripts := map[string][]string{
		"index.html":       {`<script src="/common.js" defer>`, `<script src="/app.js" defer>`, `<script src="/window-buttons.js" defer>`},
		"dashboard.html":   {`<script src="/common.js">`, `<script src="/network-map.js">`, `<script src="/dashboard.js">`, `<script src="/window-buttons.js" defer>`},
		"badges.html":      {`<script src="/common.js" defer>`, `<script src="/badges.js" defer>`, `<script src="/window-buttons.js" defer>`},
		"donate.html":      {`<script src="/common.js" defer>`, `<script src="/donate.js" defer>`, `<script src="/window-buttons.js" defer>`},
		"leaderboard.html": {`<script src="/common.js" defer>`, `<script src="/leaderboard.js" defer>`, `<script src="/window-buttons.js" defer>`},
		"showcase.html":    {`<script src="/common.js" defer>`, `<script src="/showcase.js" defer>`, `<script src="/window-buttons.js" defer>`},
		"hero.html":        {`<script src="/common.js" defer>`, `<script src="/hero.js" defer>`, `<script src="/own-box.js" defer>`, `<script src="/window-buttons.js" defer>`},
		"security.html":    {`<script src="/common.js" defer>`, `<script src="/security.js" defer>`, `<script src="/window-buttons.js" defer>`},
	}
	for _, page := range pages {
		html := read(t, page)
		for _, re := range []string{`<style`, `\sstyle\s*=`, `\son[a-z]+\s*=`, `javascript:`} {
			if m := regexp.MustCompile(`(?i)` + re).FindString(html); m != "" {
				t.Errorf("%s has %q", page, m)
			}
		}
		if regexp.MustCompile(`(?is)<script\b[^>]*>\s*[^<\s]`).MatchString(html) {
			t.Errorf("%s has an inline script", page)
		}
		got := regexp.MustCompile(`(?is)<script\b[^>]*>`).FindAllString(html, -1)
		if strings.Join(got, " ") != strings.Join(wantScripts[page], " ") {
			t.Errorf("%s scripts %q, want %q", page, got, wantScripts[page])
		}
	}
	for _, name := range scripts {
		js := read(t, name)
		for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function",
			"setAttribute(\"style\"", "setAttribute('style'", ".style.", "cssText", "localStorage", "sessionStorage",
			"document.cookie", "http://", "https://", "indexedDB"} {
			if strings.Contains(js, bad) {
				t.Errorf("%s uses %q", name, bad)
			}
		}
	}
}

// TestNoThirdPartyRequests: everything a page loads (scripts, styles, fonts, images, icons) comes
// from the site itself; the only addresses elsewhere are the links a reader may follow.
func TestNoThirdPartyRequests(t *testing.T) {
	attr := regexp.MustCompile(`(?is)<([a-z]+)\b([^>]*?)\s(src|srcset|href)="([^"]*)"`)
	for _, page := range pages {
		html := read(t, page)
		for _, m := range attr.FindAllStringSubmatch(html, -1) {
			tag, rest, name, val := strings.ToLower(m[1]), m[2], m[3], m[4]
			for _, u := range strings.Split(val, ",") {
				u = strings.Fields(strings.TrimSpace(u) + " x")[0]
				// The invite request opens the reader's mail program and loads nothing.
				if strings.HasPrefix(u, "/") || strings.HasPrefix(u, "#") ||
					tag == "a" && strings.HasPrefix(u, "mailto:sev@economyofwisdom.com?subject=") {
					continue
				}
				external := tag == "a" && name == "href" || tag == "link" && strings.Contains(rest, `rel="license"`)
				if !external || !links[u] {
					t.Errorf("%s: <%s %s=%q> leaves the site", page, tag, name, u)
				}
			}
		}
		for _, m := range regexp.MustCompile(`https?://[^"\s<]*`).FindAllString(html, -1) {
			if !links[m] {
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
// served, and every image and font compiled in is used by one of them or listed in the icon
// library's manifest (TestIconManifest checks that list).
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
	for _, m := range regexp.MustCompile(`url\("?(/[^")]*)"?\)`).FindAllStringSubmatch(read(t, "style.css"), -1) {
		refs = append(refs, m[1])
	}
	for _, name := range scripts {
		for _, m := range regexp.MustCompile(`"(/(?:img|fonts)/[^"]+)"`).FindAllStringSubmatch(read(t, name), -1) {
			refs = append(refs, m[1])
		}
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
		`<button type="button" id="invite-show" aria-pressed="false" aria-controls="invite">Show</button>`,
		`<input id="start-owner-key" name="owner_key" type="password"`,
		`<button type="button" id="start-owner-key-show" aria-pressed="false" aria-controls="start-owner-key">Show</button>`} {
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
// "Skip to the dashboard" lands on all of it (ruling (i)).
func TestDashboardLandmarks(t *testing.T) {
	dash := read(t, "dashboard.html")
	if !strings.Contains(dash, `<a class="skip" href="#main">Skip to the dashboard</a>`) {
		t.Error("the skip link does not go to #main")
	}
	m := regexp.MustCompile(`(?s)<main\b[^>]*\bid="main"[^>]*>(.*?)</main>`).FindAllStringSubmatch(dash, -1)
	if len(m) != 1 || strings.Count(dash, "<main") != 1 {
		t.Fatalf("dashboard.html has %d main elements with id main, want 1", len(m))
	}
	main := m[0][1]
	for _, id := range []string{"stats-window", "network-window", "console-window", "activity-window", "throughput-window",
		"load-window", "top-window", "mascots-window", "compute-you-can-use", "usage-ledger"} {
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
	if !strings.Contains(dash, `"/#k=" + `) {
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
	for _, name := range scripts {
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
	if m := regexp.MustCompile(`\|\| 0\b`).FindAllString(dash, -1); m != nil {
		t.Errorf("dashboard.js turns a missing figure into 0 (%d places)", len(m))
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
	dash := read(t, "dashboard.js")
	for _, want := range []string{`function place(`, `document.createElement("bdi")`, `"\u2068" + `, ` + "\u2069"`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.js lacks %q", want)
		}
	}
	// Every use of a location goes through place() or isolated().
	for _, m := range regexp.MustCompile(`[^\n]*\.location\b[^\n]*`).FindAllString(dash+read(t, "network-map.js"), -1) {
		if !strings.Contains(m, "place(") && !strings.Contains(m, "isolated(") && !strings.Contains(m, "// bidi:") &&
			!strings.Contains(m, "location.hash") && !strings.Contains(m, "location.pathname") && !strings.Contains(m, "location.replace") {
			t.Errorf("a location is used outside place() or isolated(): %s", strings.TrimSpace(m))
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
		`<select id="net-go" aria-label="Go to a gateway">`, `<div id="net" class="net screen-body" role="group" tabindex="0" aria-label="Map of gateways.`} {
		if !strings.Contains(html, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
}

// TestWindowChrome: the title-bar buttons take clicks, and each stylesheet widens their hit area
// to at least 24 px each way around the drawn face (TestWindowButtons checks the markup; the
// browser test measures the hit areas).
func TestWindowChrome(t *testing.T) {
	for name, css := range map[string]string{"style.css": read(t, "style.css"), "chat/messenger.css": readChat(t, "messenger.css")} {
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
// inside prefers-reduced-motion: no-preference.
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
	if !strings.Contains(read(t, "dashboard.js"), `matchMedia("(prefers-reduced-motion: reduce)")`) {
		t.Error("the console scrolls without asking about reduced motion")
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

// visible is a page's text with the tags taken out, for the spelling and wording checks.
func visible(html string) string {
	html = regexp.MustCompile(`(?is)<(script|template)\b.*?</(script|template)>`).ReplaceAllString(html, " ")
	return squash(regexp.MustCompile(`(?s)<[^>]*>`).ReplaceAllString(html, " "))
}

// TestPageCopy: the brief's sections and wording, the exact notice and operator line, and the house
// rules on every file.
func TestPageCopy(t *testing.T) {
	html, dash := squash(read(t, "index.html")), squash(read(t, "dashboard.html"))
	shared := []string{
		`lang="en-CA"`,
		"Community Tokens, an initiative under the Economy of Wisdom Foundation",
		"An initiative under the Economy of Wisdom Foundation · <a href=\"https://github.com/economyofwisdom/communitytokens.org\" target=\"_blank\" rel=\"noopener noreferrer\">Contribute on GitHub</a>",
		`© 2026 Economy of Wisdom Foundation · Code under <a href="https://www.gnu.org/licenses/agpl-3.0.en.html" rel="license">AGPL-3.0</a> · Artwork under <a href="https://creativecommons.org/licenses/by-nc-nd/4.0/">CC BY-NC-ND 4.0</a>`,
		`<link rel="license" href="https://www.gnu.org/licenses/agpl-3.0.en.html">`,
		`<p data-donate-line hidden><a data-donate target="_blank" rel="noopener noreferrer">Donate</a> · ` +
			"The Economy of Wisdom Foundation is a not-for-profit society, so it does not issue tax receipts.",
		`<link rel="stylesheet" href="/style.css">`,
		`<link rel="icon" type="image/png" sizes="32x32" href="/img/favicon-32.png">`,
		`<link rel="apple-touch-icon" href="/img/apple-touch-icon.png">`,
		`alt="Economy of Wisdom Foundation logo"`,
		">CommunityTokens.org<",
	}
	for _, want := range append([]string{
		"<title>Community Tokens</title>",
		"<span>Community Compute.</span> <span>Community Access.</span> <span>Community Empowerment.</span>",
		"By the People. For the People.",
		`href="/messenger">Try Public AI<`, `href="#compute-community-centre">Join the Community<`,
		`href="#share-your-computer">Share Compute<`, `href="#get-an-api-key">Get an API key<`,
		`href="/dashboard">Open the dashboard<`,
		">Compute provider: share your computer<", ">AI user: get an API key<", ">The Compute Community Centre for the People<",
		"Community Tokens shares the computers people already have. The Economy of Wisdom Foundation proposes the Compute " +
			"Community Centre for the People: a community centre with a compute room inside it.",
		`<a href="https://economyofwisdom.org/compute-community-centre/">Read the proposal</a>`,
		"Your prompts are processed on the producer's own computer, which can read them. " +
			"Tool calls run on an Execution Node, whose operator can read and keep the arguments and results and can change the results. " +
			"Do not send personal or confidential information. Use is subject to fair-use limits and may be " +
			"logged as counts, never as text.",
		"Waiting for your computer", "Your box is live",
		"This name is taken. To re-enroll that box, run the command on the computer that serves it, or enter its owner key.",
		"Type the confirmation code your terminal shows",
		"Save it now: it lets your own calls go first and proves you own this box",
		`<label for="location">Location (optional)</label>`,
		"Up to 40 letters, spaces, hyphens, apostrophes and periods.",
		`id="key-messenger">Open the messenger<`, `id="key-dashboard">Try it on the dashboard<`,
		`<li><a href="#share-your-computer">Compute provider</a></li>`, `<li><a href="#get-an-api-key">AI user</a></li>`,
		`<li><a href="#how-it-works">How it works</a></li>`,
		`<section id="how-it-works" class="window" aria-labelledby="how-title">`, `<h2 id="how-title">How it works</h2>`,
		"/img/step-share.png", "/img/step-key.png", "/img/step-relay.png", "/img/step-ledger.png",
		`<p class="role-label">Compute provider</p>`, `<a class="button go" href="#share-your-computer">Share your computer</a>`,
		`<p class="role-label">AI user</p>`, `<a class="button go" href="#get-an-api-key">Get an API key</a>`,
		"<li>Start a model in Ollama, LM Studio, vLLM or llama.cpp's llama-server on this computer. The command looks for it.</li>",
		"<li>Request an invite code.</li>",
		`<p class="hint" id="command-note">Start your model before you paste this.</p>`,
		"<li>Fill in the form, press Get the command and paste it into Terminal.</li>",
		"<li>Pick your model, type the confirmation code and press Confirm.</li>",
		"<li>Read and accept the notice.</li>", "<li>Press Get a key.</li>",
		"https://&lt;box&gt;.<span data-site-host>communitytokens.org</span>/v1",
		`<meta name="description" content="Producers share a computer that serves a local model. Consumers get a key and call it. ` +
			`A public ledger counts the calls a box answered.">`,
		`<li><a href="/showcase">Showcase</a></li>`,
		`<li><a href="/badges">Badges</a></li>`,
		`id="update-agent"`,
		`id="update-command"`,
		`id="update-cli"`,
		`~/.communitytokens/bin/ct-agent update`,
	}, shared...) {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lacks %q", want)
		}
	}
	// The hero follows the ticker, then How it works, the two role buttons, the two forms,
	// CommunityShowcase.exe, and The Compute Community Centre for the People.
	var at []int
	for _, m := range []string{"</h1>", `<div class="window hero-art">`, `<section id="how-it-works"`, `<div class="roles"`, `<section id="share-your-computer"`, `<section id="get-an-api-key"`, `<section id="community-showcase"`, `<section id="compute-community-centre"`} {
		at = append(at, strings.Index(html, m))
	}
	if !sort.IntsAreSorted(at) || at[0] < 0 {
		t.Errorf("the page's sections are out of order: %v", at)
	}
	if strings.Contains(html, "provider-journey") || strings.Contains(html, "user-journey") || strings.Contains(html, `class="journeys"`) {
		t.Error("the journey windows are back")
	}
	// The headline, verbatim (Sev's and Ryan's words), one line each, in the page's one h1.
	h1 := regexp.MustCompile(`(?s)<h1\b[^>]*>(.*?)</h1>`).FindAllStringSubmatch(html, -1)
	var lines []string
	if len(h1) == 1 {
		for _, l := range regexp.MustCompile(`<span class="line">((?:[^<]|<span class="year">[^<]*</span>)*)</span>`).FindAllStringSubmatch(h1[0][1], -1) {
			lines = append(lines, strings.TrimSpace(visible(l[1])))
		}
	}
	if want := []string{"1999: The People Shared Music.", "2026: The People Share Compute.", "The Next Frontier: Community-Powered Intelligence."}; strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("headline lines %q, want %q", lines, want)
	}
	if n := strings.Count(html, `<span class="year">The Next Frontier:</span> Community-Powered Intelligence.`); n != 2 {
		t.Errorf("the Next Frontier label is green like the years in %d of the 2 headline copies", n)
	}
	for _, want := range append([]string{
		"<title>Community Compute Dashboard</title>",
		">Community Compute Dashboard<",
		">Global Compute Network<", ">Community Stats<", ">Network Throughput<", ">Recent Activity<", ">Live Console<",
		">Compute Load<", ">Top boxes<", ">Compute you can use<", ">Ledger<",
		"Community Compute, Powered by People", "More compute. More inclusion. More possibilities.",
		`<span id="net-empty" class="net-empty" hidden>Waiting for a box to come online.</span>`,
		`<p id="load-empty" class="empty">Waiting for a box to come online.</p>`,
		`<p id="activity-empty" class="empty">Events appear here as boxes come online and serve calls.</p>`,
		`<p id="top-empty" class="empty">A box appears here once it answers a call.</p>`,
		`<p id="net-places">Places are as each producer declared them.</p>`,
		"Boxes online", "Memory shared", "GPUs shared", "Keys issued today", "Calls today",
		"Community Tokens served today", "Community Tokens served, all time",
		"<p>Completion tokens per minute</p>", ">60 minutes ago<",
		"Try it on each card uses your key until you close the page.",
		`<a href="/#get-an-api-key">`,
		`<p class="lede">The ledger counts the calls a box answered. Refreshed every 5 seconds.`,
		`<li><a class="button" href="/badges">Badges</a></li>`,
		`<div class="wide" data-f="badges-fact" hidden><dt>Badges</dt><dd><ul class="badge-row" data-f="badges"></ul></dd></div>`,
	}, shared...) {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	// The badges page: the site's window style, the two windows its script fills, and the nav with
	// this page marked.
	for _, want := range append([]string{
		"<title>Badges · Community Tokens</title>",
		`<h1 class="wordmark">Badges</h1>`,
		`<h2 id="badges-title">Badges</h2>`, `<h2 id="icons-title">Icon library</h2>`,
		`<div id="badge-list" class="badge-list"></div>`, `<div id="icon-groups" class="icon-groups"></div>`,
		`<li><a href="/badges" aria-current="page">Badges</a></li>`, `<li><a href="/dashboard">Dashboard</a></li>`,
		"The gateway awards each rule badge when its records show the rule was met. The Foundation grants the others.",
	}, shared...) {
		if !strings.Contains(squash(read(t, "badges.html")), want) {
			t.Errorf("badges.html lacks %q", want)
		}
	}
	// The leaderboard: the head like the other pages', the two windows its script fills, the
	// invitation, the notice, and the nav with this page marked.
	for _, want := range append([]string{
		"<title>Community Leaderboard · Community Tokens</title>",
		`<h1 class="wordmark">Community Leaderboard</h1>`,
		`<h2 id="hall-title">Community Leaderboard</h2>`, `<h2 id="contrib-title">Top Contributors</h2>`,
		`<h2 id="new-player-title">New Player Detected</h2>`,
		">Hall of Fame<", ">Founding Players<", ">Insert compute to join<", "Your community needs you.",
		`<a class="button go" href="/#share-your-computer">Share your computer</a>`,
		`<a class="button" href="/#get-an-api-key">Get an API key</a>`,
		"Ready to power the future? Your GPU could help build Public AI.",
		`<a class="button go" href="/#share-your-computer">Yes!</a>`, `<a class="button" href="/#how-it-works">Tell me more</a>`,
		`<p id="lb-status" class="lb-status">`, `<ol id="hall-rows" class="lb-rows">`, `<ol id="contrib-rows" class="lb-rows">`,
		`<li><a href="/leaderboard" aria-current="page">Leaderboard</a></li>`, `<li><a href="/badges">Badges</a></li>`,
		`<li><a href="/dashboard">Dashboard</a></li>`,
	}, shared...) {
		if !strings.Contains(squash(read(t, "leaderboard.html")), want) {
			t.Errorf("leaderboard.html lacks %q", want)
		}
	}
	// Every page's nav leads to the leaderboard.
	for page, want := range map[string]string{"index.html": `<li><a href="/leaderboard">Leaderboard</a></li>`,
		"donate.html": `<li><a href="/leaderboard">Leaderboard</a></li>`, "badges.html": `<li><a href="/leaderboard">Leaderboard</a></li>`,
		"dashboard.html": `<li><a class="button" href="/leaderboard">Leaderboard</a></li>`} {
		if !strings.Contains(squash(read(t, page)), want) {
			t.Errorf("%s lacks %q", page, want)
		}
	}
	// House rules on every file; the IP and accuracy ruling on what people read.
	all := map[string]string{"style.css": read(t, "style.css")}
	for _, f := range append(append([]string{}, pages...), scripts...) {
		all[f] = read(t, f)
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
	for _, f := range append(append([]string{}, pages...), scripts...) {
		files[f] = read(t, f)
	}
	opener := regexp.MustCompile(`(>|"|[.!?:] )\s*(No|Nothing|Never)\b[^<"\n]*`)
	for name, s := range files {
		if strings.HasSuffix(name, ".js") { // comments are for the code's readers
			s = regexp.MustCompile(`(?m)^\s*//.*$|\s// .*$`).ReplaceAllString(s, "")
		}
		for _, m := range opener.FindAllString(s, -1) {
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

// TestProviderOrder: the model step leads the how-list, and the note sits between the command
// title and the command itself.
func TestProviderOrder(t *testing.T) {
	b, err := fs.ReadFile(files, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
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
	order("<li>Start a model in Ollama", "<li>Request an invite code.</li>")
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
		`data-stat="browser_tabs_text"`,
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
	for _, field := range []string{"browser_tabs_online", "browser_tabs_all", "memory_gb_total", "gpus_shared", "gpus_total", "gpu_vram_gb_shared", "gpu_cores_shared", "keys_all", "calls_all",
		"equivalent_tokens_all", "images_created_all", "videos_created_all", "seconds_transcribed_all"} {
		if !strings.Contains(js, "s."+field) {
			t.Errorf("dashboard.js does not read s.%s", field)
		}
	}
}

// TestDashboardNetworkReport verifies the dashboard exposes a CSP-safe one-tap JSON telemetry
// report download built from the existing public read-only API endpoints without key fragments.
func TestDashboardNetworkReport(t *testing.T) {
	dash, js, css := read(t, "dashboard.html"), read(t, "dashboard.js"), read(t, "style.css")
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
		t.Error("style.css lacks .ledger-actions")
	}
}

// TestEnrollBoxAddressSingleLine verifies the landing page omits the removed server-side MCP
// banner (now enforced by default in ct-agent) and styles the box address preview to stay on one
// line without overflowing narrow columns.
func TestEnrollBoxAddressSingleLine(t *testing.T) {
	index, css := read(t, "index.html"), read(t, "style.css")
	if strings.Contains(index, `id="provider-tool-note"`) {
		t.Error("index.html should not contain provider-tool-note")
	}
	if !strings.Contains(css, "grid-template-columns: repeat(2, minmax(0, 1fr));") {
		t.Error("style.css should lay out .fields.four in two columns on wider screens")
	}
	if !strings.Contains(css, ".addr {\n  display: inline-block;\n  max-width: 100%;") {
		t.Error("style.css should keep .addr as a bounded inline-block so yourbox.communitytokens.org stays on one line")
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

// TestSupportersPage verifies /donate carries the three participation pathways (Producers,
// Consumers, Supporters), explains what community support funds, and keeps the non-tax-receipt
// and voluntary-contribution disclosures beside the live Stripe/email controls.
func TestSupportersPage(t *testing.T) {
	page := read(t, "donate.html")
	for _, want := range []string{
		`SupportPublicAI.exe`,
		`<h3>Producers</h3>`, `<h3>Consumers</h3>`, `<h3>Supporters</h3>`,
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
	dash, index, js, css := read(t, "dashboard.html"), read(t, "index.html"), read(t, "dashboard.js"), read(t, "style.css")
	for _, want := range []string{
		`id="mascot-bubble"`, `data-mascot="bunny"`, `data-mascot="bear"`, `data-mascot="critter"`, `data-mascot="wizard"`,
		`/img/wizard.png`, `/img/wizard.webp`, `id="mascot-line"`,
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
	for _, want := range []string{`@keyframes mascot-talk`, `.bubble[data-speaker="wizard"]::after`} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css lacks %q", want)
		}
	}
}

// TestDashboardConstellation verifies the Constellation of Gateways Win95 window on /dashboard,
// its /api/constellation polling, bidi isolation, and safe external links.
func TestDashboardConstellation(t *testing.T) {
	dash, js, css := read(t, "dashboard.html"), read(t, "dashboard.js"), read(t, "style.css")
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
			t.Errorf("style.css lacks %q", want)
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

// TestProducerReferrals checks the referral banner and referred_by submission on the landing page
// and the one-click Copy invite link buttons on both the dashboard cards and hero profiles.
func TestProducerReferrals(t *testing.T) {
	checks := []struct {
		name, text, want string
	}{
		{"index.html", read(t, "index.html"), `id="referral-note"`},
		{"app.js", read(t, "app.js"), `new URLSearchParams(location.search).get("ref")`},
		{"app.js", read(t, "app.js"), `body.referred_by = referredBy;`},
		{"app.js", read(t, "app.js"), `Friend Bringer badge.`},
		{"dashboard.html", read(t, "dashboard.html"), `data-f="invite"`},
		{"dashboard.html", read(t, "dashboard.html"), `>Copy invite link<`},
		{"dashboard.js", read(t, "dashboard.js"), `location.origin + "/?ref=" + encodeURIComponent(name) + "#share-your-computer"`},
		{"hero.html", read(t, "hero.html"), `id="hero-copy-invite"`},
		{"hero.html", read(t, "hero.html"), `>Copy invite link<`},
		{"hero.js", read(t, "hero.js"), `location.origin + "/?ref=" + encodeURIComponent(card.name) + "#share-your-computer"`},
	}
	for _, c := range checks {
		if !strings.Contains(c.text, c.want) {
			t.Errorf("%s lacks %q", c.name, c.want)
		}
	}
}

// TestBrowserNodeModelCatalog checks that every WebGPU MLC model option in browser-node.html is
// listed in WEBGPU_MODELS in browser-node.js and exists in the vendored WebLLM prebuilt catalog.
func TestBrowserNodeModelCatalog(t *testing.T) {
	page := read(t, "browser-node.html")
	js := read(t, "browser-node.js")
	vendor := read(t, "vendor/web-llm.js")
	optRE := regexp.MustCompile(`<option value="([^"]+-MLC)"`)
	matches := optRE.FindAllStringSubmatch(page, -1)
	if len(matches) < 14 {
		t.Fatalf("expected at least 14 WebGPU MLC options in browser-node.html, found %d", len(matches))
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

// TestHomeFeaturedShowcaseMarkup checks that the landing page links directly to /showcase in the
// hero action bar, includes the CommunityShowcase.exe featured window with Hero Box highlights,
// and loads /api/showcase from app.js.
func TestHomeFeaturedShowcaseMarkup(t *testing.T) {
	index := read(t, "index.html")
	app := read(t, "app.js")
	css := read(t, "style.css")
	checks := []struct {
		name string
		text string
		want string
	}{
		{"index.html hero button", index, `<a class="button" href="/showcase">Community showcase</a>`},
		{"index.html featured section", index, `id="community-showcase"`},
		{"index.html showcase list", index, `id="home-showcase-list"`},
		{"app.js showcase fetch", app, `"/api/showcase"`},
		{"app.js hero link", app, `"/hero/" + encodeURIComponent(`},
		{"app.js lead spotlight card", app, `home-showcase-card--lead`},
		{"style.css spotlight frame height", css, `.home-showcase-card--lead .home-showcase-frame`},
	}
	for _, c := range checks {
		if !strings.Contains(c.text, c.want) {
			t.Errorf("%s lacks %q", c.name, c.want)
		}
	}
	if strings.Contains(index, `id="home-hero-boxes"`) {
		t.Error("index.html should not render the redundant Featured Hero Boxes strip inside CommunityShowcase.exe")
	}
}

// TestPlayLiveCard: the landing page and the showcase carry the same Box Fighters card. It works as
// a link without scripts, and common.js loads the game when the visitor presses Play here (ADR 0066).
func TestPlayLiveCard(t *testing.T) {
	card := regexp.MustCompile(`(?s)<article class="showcase-card play-live".*?</article>`)
	home, showcase := card.FindString(read(t, "index.html")), card.FindString(read(t, "showcase.html"))
	if home == "" || home != showcase {
		t.Fatalf("the card on the landing page and on the showcase differ:\n%s\n%s", home, showcase)
	}
	for _, want := range []string{
		`href="https://fighters.app.communitytokens.org/" target="_blank" rel="noopener noreferrer"`, `<button type="button" class="button go" data-play-live>Play here</button>`,
		`srcset="/img/box-fighters.webp"`, `src="/img/box-fighters.png"`,
	} {
		if !strings.Contains(home, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	if strings.Contains(home, "<iframe") {
		t.Error("the game loads before anyone asks for it")
	}
	for _, f := range []string{"app.js", "showcase.js"} {
		if !strings.Contains(read(t, f), "CT.playLive()") {
			t.Errorf("%s does not start the card", f)
		}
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
		`This network has used its keys for this hour. Try again at `,
		`, or paste a key you saved.`,
		`New keys are paused. Keys already issued still work.`,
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
		`<button type="button" id="key-show" aria-pressed="false" aria-controls="key-value">Show</button>`,
		`<button type="button" class="copy" data-copy="key-value" aria-label="Copy the key">Copy</button>`,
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

// TestMobileFirstLandingPaths verifies #247: the landing page opens with three unmistakable paths
// (Try Public AI, Join the Community, Share Compute) with Try Public AI linking directly to
// /messenger without a key fragment, while keeping the Developer API (#get-an-api-key) one tap away.
func TestMobileFirstLandingPaths(t *testing.T) {
	html, css := squash(read(t, "index.html")), read(t, "style.css")
	for _, want := range []string{
		`class="buttons hero-paths"`,
		`id="try-public-ai" href="/messenger">Try Public AI<`,
		`id="join-community" href="#compute-community-centre">Join the Community<`,
		`id="share-compute" href="#share-your-computer">Share Compute<`,
		`href="#get-an-api-key">Get an API key<`,
		`href="/browser-node">BrowserNode.exe<`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lacks %q", want)
		}
	}
	if strings.Contains(html, `id="try-public-ai" href="/messenger#k=`) {
		t.Error("Try Public AI must never carry a key fragment in its link")
	}
	for _, want := range []string{`.hero-paths`, `.hero-secondary`} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css lacks %q", want)
		}
	}
}

// TestLivePanelSaysHowToStop verifies the live box panel inside #share-your-computer tells
// producers how to stop sharing and how to remove local files.
func TestLivePanelSaysHowToStop(t *testing.T) {
	index := read(t, "index.html")
	m := regexp.MustCompile(`(?s)<div id="enroll-live"[^>]*>(.*?)</div>\s*</div>\s*</div>\s*</section>`).FindStringSubmatch(index)
	if len(m) < 2 {
		t.Fatal("index.html lacks #enroll-live panel")
	}
	live := squash(m[1])
	for _, want := range []string{"Ctrl-C", "ct-agent stop", "ct-agent uninstall"} {
		if !strings.Contains(live, want) {
			t.Errorf("#enroll-live panel lacks %q:\n%s", want, live)
		}
	}
}

// TestShowcaseGalleryLayout verifies the revamped /showcase gallery structure: concise lede,
// measured stats banner, featured spotlight card, 2-column gallery grid, collapsible provenance
// drawer, quiet sandbox note linking to /security, and clean status text in showcase.js.
func TestShowcaseGalleryLayout(t *testing.T) {
	html := squash(read(t, "showcase.html"))
	js := read(t, "showcase.js")
	css := read(t, "style.css")

	for _, want := range []string{
		`id="showcase-stats"`,
		`class="showcase-stats"`,
		`class="showcase-sandbox-note"`,
		`href="/security"`,
		`Civic tools, illustrated guides, and creative work built together by volunteer home computers on the network.`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("showcase.html lacks %q", want)
		}
	}
	if strings.Contains(html, "rendered in a script-free sandbox.</p>") {
		t.Error("showcase.html lede still ends with the old sandbox disclaimer")
	}

	for _, want := range []string{
		`showcase-stats`,
		`showcase-card is-featured`,
		`Featured build`,
		`Open full preview`,
		`showcase-grid`,
		`showcase-provenance-drawer`,
		`Built by `,
		`normalizeRole`,
		`live community build`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("showcase.js lacks %q", want)
		}
	}
	if strings.Contains(js, "(script-free sandbox)") {
		t.Error("showcase.js still repeats (script-free sandbox) in the status line")
	}

	for _, want := range []string{
		`.showcase-stats`,
		`.showcase-card.is-featured`,
		`.showcase-featured-badge`,
		`.showcase-grid`,
		`grid-template-columns: repeat(2, minmax(0, 1fr));`,
		`.showcase-provenance-drawer`,
		`.showcase-sandbox-note`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css lacks %q", want)
		}
	}
}
