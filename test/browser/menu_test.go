package browser

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// TestMenuOnOneLine: every page's menu links to the hero profiles, right after the leaderboard, and
// stays on one line on screens from a small laptop's 1200 px to a 1920 px projector.
func TestMenuOnOneLine(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	origin := fakeSite(t)
	p := newTab(t, badgeViewports[0])
	const nav = `document.querySelector('nav a[href="/leaderboard"]').closest("nav")`
	for _, page := range []string{"/", "/dashboard", "/hero", "/badges", "/leaderboard", "/donate", "/showcase", "/browser-node", "/security"} {
		p.do("open "+page, chromedp.Navigate(origin+page))
		p.wait("the menu of "+page, `document.fonts.status === "loaded" && !!document.querySelector('nav a[href="/leaderboard"]')`, 10*time.Second)
		links := eval[[]string](p, "the links", `[...`+nav+`.querySelectorAll("a")].map((a) => a.getAttribute("href"))`)
		if i := slices.Index(links, "/leaderboard"); i+1 >= len(links) || links[i+1] != "/hero" {
			t.Errorf("%s: the menu reads %q, want /hero after /leaderboard", page, links)
		}
		for _, width := range []int64{1200, 1280, 1366, 1440, 1536, 1920} {
			p.do("resize", chromedp.EmulateViewport(width, 900))
			if rows := eval[int](p, "the lines", `new Set([...`+nav+`.querySelectorAll("a")].map((a) => Math.round(a.getBoundingClientRect().top))).size`); rows != 1 {
				t.Errorf("%s: the menu takes %d lines at %d px, want one", page, rows, width)
			}
		}
	}
	p.do("open /hero", chromedp.Navigate(origin+"/hero"))
	if got := eval[string](p, "this page", `(document.querySelector('nav a[aria-current="page"]') || {textContent: ""}).textContent`); got != "Heroes" {
		t.Errorf("the hero page's menu marks %q as this page, want Heroes", got)
	}
}
