package browser

// What a hand and a keyboard reach in the frame of every page, and what the pages say when the gateway is away. Only
// with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -count=1 -run 'TestReach' ./test/browser/

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// TestReachMenuKeys: in the Start menu the arrows go from line to line and round, Home and End to the first and the
// last, as in the menus of 1998. A link to a part of the same page closes the menu.
func TestReachMenuKeys(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "reach-menu", width: 1366, height: 768, scale: 1})
	openShowcase(p, s.origin+"/security")
	p.click(".task .start")
	at := func(what, key, want string) {
		t.Helper()
		p.press(what, key)
		if got := eval[string](p, "the line", `document.activeElement.closest("#menu") ? document.activeElement.textContent.trim().replace(/\s+/g, " ") : "outside"`); got != want {
			t.Errorf("%s: the focus is on %q, want %q", what, got, want)
		}
	}
	at("the arrow down", kb.ArrowDown, "How it works")
	at("the arrow up", kb.ArrowUp, "Home")
	at("End", kb.End, "Pause motion")
	at("the arrow down at the end", kb.ArrowDown, "Home")
	at("the arrow up at the head", kb.ArrowUp, "Pause motion")
	at("Home", kb.Home, "Home")

	f := startHeroesAPI(t)
	h := newTab(t, viewport{name: "reach-home", width: 390, height: 844, scale: 2, mobile: true})
	openHome(h, f)
	h.click(".task .start")
	h.click(`#menu a[href="#how-it-works"]`) // home.js writes the links to parts of this page so
	h.wait("the menu shut", `!document.querySelector("#menu").matches(":popover-open") && location.hash === "#how-it-works"`, 5*time.Second)
}

// TestReachTitleButtons: on a phone each button of a title bar takes a press 21 px from its middle in every direction,
// and none of them takes one that is nearer to another.
func TestReachTitleButtons(t *testing.T) {
	skipWithoutBrowser(t)
	f := startWholeSite(t)
	p := newTab(t, viewport{name: "reach-buttons", width: 390, height: 844, scale: 2, mobile: true})
	for _, path := range []string{"/", "/showcase", "/dashboard", "/badges", "/hero", "/faq", "/security", "/donate", "/browser-node", "/sysop", "/bbs"} {
		p.do("open "+path, chromedp.Navigate(f.origin()+path))
		p.wait("the page", `document.readyState === "complete" && document.fonts.status === "loaded"`, 20*time.Second)
		for _, bad := range eval[[]string](p, "presses beside the faces", `[...document.querySelectorAll(".titlebar .title-buttons button")].filter((b) => b.checkVisibility()).slice(0, 6).flatMap((b) => {
			b.scrollIntoView({ block: "center", behavior: "instant" });
			const r = b.getBoundingClientRect(), x = r.left + r.width / 2, y = r.top + r.height / 2;
			return [[-21, 0], [21, 0], [0, -21], [0, 21]].filter(([dx, dy]) => { const at = document.elementFromPoint(x + dx, y + dy); return !at || at.closest("button") !== b; })
				.map((d) => b.getAttribute("aria-label") + " misses a press at " + d);
		})`) {
			t.Errorf("%s: %s", path, bad)
		}
	}
}

// TestReachPartInFront: while a window fills the screen, the taskbar presses in its own part.
func TestReachPartInFront(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "reach-part", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/sysop")
	p.click(".window .tb-max")
	p.wait("the window over the screen", `!!document.querySelector(".window.is-max")`, 5*time.Second)
	if got := eval[string](p, "the part held down", `[...document.querySelectorAll('.task .parts [aria-current="true"]')].map((a) => a.textContent.trim()).join()`); got != "New message" && !strings.HasPrefix(got, "New message") {
		t.Errorf("with New message over the screen the taskbar holds down %q", got)
	}
}

// TestReachNoGateway: when the gateway does not answer, each window of the dashboard that waits says so, and none says
// that it waits for a box.
func TestReachNoGateway(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "reach-away", width: 1440, height: 900, scale: 1})
	p.do("a page of the site", chromedp.Navigate(s.origin+"/security"))
	p.block(true)
	p.do("open the dashboard", chromedp.Navigate(s.origin+"/dashboard"))
	p.wait("the trouble", `document.querySelector("#dash-status").textContent.startsWith("Cannot reach the server")`, 15*time.Second)
	const away = "The gateway does not answer. This page keeps trying."
	for _, id := range []string{"net-empty", "console-empty", "load-empty", "constellation-empty"} {
		p.wait(id, `document.getElementById("`+id+`").textContent.trim() === `+jsString(away), 10*time.Second)
	}
	p.forgive()
}

// TestReachHeroesLastRow: the free place on the heroes' shelf takes what is left of its row and stands in the middle of
// it, so the shelf ends without a hole at any width.
func TestReachHeroesLastRow(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHeroSite(t)
	for _, w := range []int64{1024, 1366, 1440, 1920, 2560} {
		p := newTab(t, viewport{name: "reach-heroes", width: w, height: 1000, scale: 1})
		p.do("open the heroes", chromedp.Navigate(f.origin()+"/hero"))
		p.wait("the shelf", shelfReady, 20*time.Second)
		got := eval[[]float64](p, "the room beside the free place", `(() => { const l = document.querySelector("#hero-dir-list").getBoundingClientRect(), r = document.querySelector("#hero-dir-list > .free").getBoundingClientRect(),
			c = document.querySelector("#hero-dir-list > .free .carton").getBoundingClientRect(); return [Math.round(l.right - r.right), Math.round(c.left + c.width / 2 - r.left - r.width / 2)]; })()`)
		if len(got) != 2 || got[0] > 24 || !slices.Contains([]bool{got[1] > -20 && got[1] < 20}, true) {
			t.Errorf("at %d px the last row ends %.0f px before the shelf, and the free place stands %.0f px from the middle of its own", w, got[0], got[1])
		}
	}
}

// TestReachWithoutScripts: with scripts off no page says that it waits for something, and none shows a field or a
// button that a script would have to serve.
func TestReachWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	f := startWholeSite(t)
	p := newTab(t, viewport{name: "reach-plain", width: 1366, height: 768, scale: 1})
	scriptsOff(p)
	for _, path := range []string{"/", "/showcase", "/dashboard", "/messenger", "/badges", "/leaderboard", "/hero", "/faq", "/security", "/donate", "/browser-node", "/sysop", "/bbs"} {
		p.do("open "+path, chromedp.Navigate(f.origin()+path))
		for _, bad := range eval[[]string](p, "what waits for a script", `[...document.querySelectorAll("main .needs-js, main p, main li")].filter((e) => e.checkVisibility() && (e.matches(".needs-js") || /^Waiting for/.test(e.innerText.trim())))
			.map((e) => (e.id || e.className) + ": " + e.textContent.trim().replace(/\s+/g, " ").slice(0, 60))`) {
			t.Errorf("%s shows %q", path, bad)
		}
	}
}

// TestReachSmallForm: on the smallest phone each kind of creation keeps its words inside its button, and the strip that
// stays over the form asks its question.
func TestReachSmallForm(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "reach-form", width: 320, height: 568, scale: 2, mobile: true})
	openAdd(p, s)
	if got := eval[[]string](p, "words out of their button", `[...document.querySelectorAll(".kinds label")].filter((l) => { const r = document.createRange(); r.selectNodeContents(l);
		return Math.max(...[...r.getClientRects()].map((b) => b.right)) > l.getBoundingClientRect().right - 3; }).map((l) => l.textContent.trim())`); len(got) > 0 {
		t.Errorf("out of their buttons: %q", got)
	}
	if got := eval[string](p, "the strip", `[...document.querySelectorAll(".help-card .help-ask, .help-card a span")].filter((e) => e.checkVisibility()).map((e) => e.innerText.trim()).join("|")`); got != "Need help?|Message us" {
		t.Errorf("the strip over the form says %q", got)
	}
	p.snap("strip", "")
}

// TestReachBothNames: a computer whose display name differs from its box name, which the maps use, shows both on its
// machine at the leaderboard, and neither runs out of the machine.
func TestReachBothNames(t *testing.T) {
	skipWithoutBrowser(t)
	f := startWholeSite(t)
	for _, vp := range []viewport{{name: "reach-names-390", width: 390, height: 844, scale: 2, mobile: true}, {name: "reach-names-1440", width: 1440, height: 900, scale: 1}} {
		p := newTab(t, vp)
		p.do("open the leaderboard", chromedp.Navigate(f.origin()+"/leaderboard"))
		p.wait("the machines", `document.fonts.status === "loaded" && document.querySelectorAll("#machines > li[data-box]").length > 3`, 15*time.Second)
		for _, bad := range eval[[]string](p, "the names", `[...document.querySelectorAll("#machines > li[data-box]")].flatMap((li) => {
			const box = li.dataset.box, small = li.querySelector(".cab-box"), want = li.querySelector(".cab-name").textContent.toLowerCase() === box ? "" : box;
			if ((small ? small.textContent : "") !== want) return [box + " shows " + (small ? small.textContent : "one name")];
			return small && small.scrollWidth > small.clientWidth + 1 ? [box + " runs out of its machine"] : [];
		})`) {
			t.Errorf("%s: %s", vp.name, bad)
		}
		p.do("the machines in sight", chromedp.Evaluate[chromedp.Void](`document.querySelector("#machines").scrollIntoView({ block: "center", behavior: "instant" })`))
		p.snap("machines", "")
	}
}
