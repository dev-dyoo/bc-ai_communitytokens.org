package web

import (
	"regexp"
	"strings"
	"testing"
)

// ourStorage is every line of js outside comments that names the browser's storage.
func ourStorage(js string) []string {
	var out []string
	for _, line := range strings.Split(regexp.MustCompile(`(?m)^\s*//.*$|\s// .*$`).ReplaceAllString(js, ""), "\n") {
		if strings.Contains(line, "Storage") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

// TestPresenceOnEveryPage (#436, ADR 0070): an owner's status is renewed from whichever page of the
// site is open, so each one loads presence.js, the messenger of a box from its own folder.
func TestPresenceOnEveryPage(t *testing.T) {
	for _, page := range pages {
		if !strings.Contains(read(t, page), `<script src="/presence.js" defer`) {
			t.Errorf("%s does not load presence.js", page)
		}
	}
	for path, want := range map[string]string{"/messenger": "/presence.js", "/": "/_/presence.js"} {
		if !strings.Contains(chatAnswer(t, path), `<script src="`+want+`" defer`) {
			t.Errorf("the messenger at %s does not load %s", path, want)
		}
	}
}

// TestPresenceStorage: presence.js is the one script of the site's pages that keeps a secret in the
// browser, in localStorage and through one pair of helpers: the pass and the time of the last input.
// (frame.js keeps whether motion is paused: TestShowcaseRemembersPause.) The owner key goes in one Authorization header and is kept nowhere.
func TestPresenceStorage(t *testing.T) {
	js := read(t, "presence.js")
	got := ourStorage(js)
	// An owner who chose Offline keeps their passes under a key that an older release does not read. That one shares
	// whatever it finds under ct.presence.v1, so after a rollback they stay offline.
	for _, want := range []string{`const PASSES = "ct.presence.v1";`, `const KEPT = "ct.presence.kept.v1";`} {
		if !strings.Contains(js, want) {
			t.Errorf("presence.js lacks %q", want)
		}
	}
	want := []string{"window.localStorage.getItem(key)", "window.localStorage.setItem(key, value)", "window.localStorage.removeItem(key)"}
	if len(got) != len(want) {
		t.Errorf("presence.js names storage on %d lines, want %d: %q", len(got), len(want), got)
	}
	for _, w := range want {
		if !strings.Contains(strings.Join(got, "\n"), w) {
			t.Errorf("presence.js lacks %q", w)
		}
	}
	for _, bad := range []string{"document.cookie", "indexedDB", "http://", "https://", "console.", "sendBeacon", ".style.", "cssText"} {
		if strings.Contains(js, bad) {
			t.Errorf("presence.js uses %q", bad)
		}
	}
	for _, m := range regexp.MustCompile(`write\([^)]*\)`).FindAllString(js, -1) {
		if strings.Contains(strings.ToLower(m), "ownerkey") {
			t.Errorf("presence.js keeps the owner key: %s", m)
		}
	}
}

// TestPresenceTimes: the page renews well inside the gateway's three minutes, says away after ten
// quiet minutes and pauses after an hour.
func TestPresenceTimes(t *testing.T) {
	js := read(t, "presence.js")
	for _, want := range []string{"const RENEW = 60 * 1000;", "const AWAY_AFTER = 10 * 60 * 1000;", "const PAUSE_AFTER = 60 * 60 * 1000;"} {
		if !strings.Contains(js, want) {
			t.Errorf("presence.js lacks %q", want)
		}
	}
}

// TestPresenceCopy: the form and the box's page say who sees the status before anyone goes online, the card and
// the profile label the box's status and the owner's apart, and the dashboard lists the people.
func TestPresenceCopy(t *testing.T) {
	hero, dash, js := squash(read(t, "hero.html")), squash(read(t, "dashboard.html")), read(t, "presence.js")
	for _, want := range []string{
		`<h3>Show that you are here</h3>`,
		`<span id="own-share-line">Everyone can then see it, beside your box.</span>`,
		`<button type="button" class="btn" id="own-share" aria-describedby="own-share-line">Go online</button>`,
		`<span id="hero-owner" class="hero-status" hidden></span>`,
	} {
		if !strings.Contains(hero, want) {
			t.Errorf("hero.html lacks %q", want)
		}
	}
	for _, want := range []string{
		`<h3 id="people-title" class="visually-hidden">People online</h3>`,
		`<ul id="people" class="people-list" role="list" aria-labelledby="people-title"></ul>`,
		`<p class="status owner" data-f="owner" hidden><span class="dot" aria-hidden="true"></span><span data-f="owner-status"></span></p>`,
	} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard.html lacks %q", want)
		}
	}
	if people := regexp.MustCompile(`(?s)<section id="people-window".*?</section>`).FindString(read(t, "dashboard.html")); strings.Contains(people, "aria-live") ||
		strings.Contains(people, `role="status"`) {
		t.Error("the list of people is a live region, which would speak each time someone comes or goes")
	}
	for name, wants := range map[string][]string{
		"dashboard.js": {`"Box: " + `, `"Owner: " + `, "An owner shows here once they go online."},
		"hero.js":      {`"Box: " + `, `"Owner: " + `},
		"presence.js":  {`"Everyone can see it."`, "We keep no history of it.", "This browser remembers you for 90 days after your last visit", "On a shared computer, sign out when you leave."},
	} {
		for _, want := range wants {
			if !strings.Contains(read(t, name), want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
	report := regexp.MustCompile(`(?s)async function downloadNetworkReport.*?const filename`).FindString(read(t, "dashboard.js"))
	if !strings.Contains(report, "delete box.owner_status") {
		t.Error("the network report saves people's statuses to a file")
	}
	sec := visible(read(t, "security.html"))
	for _, want := range []string{"A box owner's own status", "It keeps no history", "for 90 days after the last visit", "Sign out"} {
		if !strings.Contains(sec, want) {
			t.Errorf("security.html does not say %q of an owner's status", want)
		}
	}
	for name, text := range map[string]string{"hero.html": hero, "security.html": sec, "dashboard.js": read(t, "dashboard.js"), "own-box.js": read(t, "own-box.js"), "presence.js": js} {
		for _, gone := range []string{"Stop sharing", "Show when I am online", "I'm away", "The bar at the top", "sharing on"} {
			if strings.Contains(text, gone) {
				t.Errorf("%s still says %q", name, gone)
			}
		}
	}
}

// TestPresenceNoBar (ADR 0104): the bar across every page is gone, with its rules in every sheet.
func TestPresenceNoBar(t *testing.T) {
	names := append(lookSheets(), siteScripts()...)
	for _, name := range append(names, "style.css", "home.css", "dashboard.css", "hero.css") {
		if m := regexp.MustCompile(`presence-(?:bar|text|actions)`).FindString(read(t, name)); m != "" {
			t.Errorf("%s still has %s", name, m)
		}
	}
}

// TestPresenceWayIn (ADR 0104): whoever shares nothing finds one line, at the foot of the Start menu, and nothing
// else of it on the page. It needs the script, so it waits for one. A box's own address has another store, so the
// messenger there leaves the line out.
func TestPresenceWayIn(t *testing.T) {
	for file, page := range inFrame(t) {
		menu := page.find(byID("menu"))[0]
		lines := menu.find(byTag("li"))
		last := lines[len(lines)-1]
		if !last.is("needs-js") || !last.is("first-of") || last.textContent() == "" {
			t.Errorf("%s: the last line of the Start menu is %q", file, last.textContent())
			continue
		}
		b := last.find(byTag("button"))
		if len(b) != 1 || b[0].attr["id"] != "way-in" || strings.Join(strings.Fields(b[0].textContent()), " ") != "Go online yourselfFor owners of a box" {
			t.Errorf("%s: the way in is %q", file, last.textContent())
		}
		if n := len(page.find(func(n *node) bool { return strings.Contains(n.attr["src"], "/owner-") })); n != 1 {
			t.Errorf("%s shows a visitor %d pictures of the light, want the one in the menu", file, n)
		}
	}
	if site, box := chatAnswer(t, "/messenger"), chatAnswer(t, "/"); !strings.Contains(site, `id="way-in"`) || strings.Contains(box, "way-in") || strings.Contains(box, "Go online") {
		t.Error("the messenger on the site lacks the way in, or a box's own address has it")
	}
}
