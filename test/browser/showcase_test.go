package browser

// The shelves of /showcase in headless Chrome, against a stub /api/showcase with three published stories
// by several volunteer boxes, beside the embedded site files under the gateway's
// Content-Security-Policy: the tabs, the books with their sandboxed preview and credits, a read that
// fails, and the house with its window buttons.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestShowcase ./test/browser/

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/web"
)

const showcasePreviewCSP = "sandbox; default-src 'none'; img-src data:; media-src data:; style-src 'unsafe-inline'; " +
	"font-src 'none'; script-src 'none'; connect-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

// showcaseStub serves the site with three published stories. While broken is set, reading them fails.
type showcaseStub struct {
	origin string
	broken atomic.Bool
	silent atomic.Bool // /api/stats gives no count
}

func startShowcaseStub(t *testing.T) *showcaseStub {
	t.Helper()
	story := func(id, title, summary string, items int, more map[string]any) map[string]any {
		s := map[string]any{"id": id, "title": title, "summary": summary, "item_count": items, "updated_at": "2026-12-22T16:15:00Z",
			"preview_url": "/api/showcase/" + id + "/preview", "download_url": "/api/showcase/" + id + "/download"}
		for k, v := range more {
			s[k] = v
		}
		return s
	}
	payload, err := json.Marshal([]map[string]any{
		story("pnw-field-guide", "FieldGuide.exe", "Illustrated guide to coastal trees and cedar trails.", 48, map[string]any{"nodes": []map[string]any{
			{"box": "cedar-rig", "model": "qwen3:32b", "role": "code"},
			{"box": "harbour-gpu", "model": "flux-schnell", "role": "images"},
			{"box": "kits-studio", "model": "qwen2.5-vl:7b", "role": "vision+ocr (4"},
			{"box": "cedar-rig", "model": "qwen3:14b", "role": "editing"},
		}}),
		story("civic-transit-atlas", "Civic Transit Atlas", "Plain-language transit guide.", 19, map[string]any{"nodes": []map[string]any{{"box": "eastvan-mini"}}}),
		story("community-seed-swap", "Community Seed Swap", "Printable heirloom seed cards.", 33,
			map[string]any{"code_box": "surrey-node", "code_model": "qwen3:8b", "image_box": "harbour-gpu", "image_model": "flux-schnell"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &showcaseStub{}
	mux := http.NewServeMux()
	answer := func(path, body string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, body)
		})
	}
	answer("/api/site", `{"donate_url":""}`)
	mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, _ *http.Request) {
		if s.silent.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"boxes_online":3}`)
	})
	mux.HandleFunc("GET /api/showcase", func(w http.ResponseWriter, _ *http.Request) {
		if s.broken.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	})
	mux.HandleFunc("GET /api/showcase/{id}/preview", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", showcasePreviewCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<!doctype html><html><body><h1>A story</h1></body></html>")
	})
	mux.Handle("/", web.Handler())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/showcase/") {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; "+
				"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.origin = srv.URL
	return s
}

// shownBoxes are the titles on the shelves that a visitor sees, in order.
func shownBoxes(p *tab) []string {
	p.t.Helper()
	return eval[[]string](p, "the boxes on show", `[...document.querySelectorAll(".shelf h3 a")].filter((a) => a.offsetParent).map((a) => a.textContent.trim())`)
}

func TestShowcaseShelves(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	stub := startShowcaseStub(t)
	var all, games, apps, media []string
	for _, e := range web.Entries() {
		all = append(all, e.Title)
		switch e.Kind {
		case "app":
			apps = append(apps, e.Title)
		case "film":
			media = append(media, e.Title)
		default:
			games = append(games, e.Title)
		}
	}
	stories := []string{"FieldGuide.exe", "Civic Transit Atlas", "Community Seed Swap"}
	all = append(all, stories...) // ours stand first, in the order of entries.json

	for _, vp := range []viewport{
		{name: "showcase-1280x900", width: 1280, height: 900, scale: 1},
		{name: "showcase-375x812", width: 375, height: 812, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open /showcase", chromedp.Navigate(stub.origin+"/showcase"))
			p.wait("the books", `document.fonts.status === "loaded" && document.querySelectorAll("#books [data-book]").length === 3`, 10*time.Second)
			if got := shownBoxes(p); !slices.Equal(got, all) {
				t.Errorf("the shelves hold %q, want %q", got, all)
			}
			if got := eval[string](p, "the count of computers", `document.getElementById("awake").textContent`); got != "3 computers awake" {
				t.Errorf("the taskbar says %q", got)
			}

			// The tabs filter by pointer and by keyboard, and the address keeps the choice.
			for _, c := range []struct {
				tab, count, query string
				want              []string
				key               bool
			}{
				{"games", "6", "?show=games", games, false}, {"apps", "1", "?show=apps", apps, true},
				{"books", "3", "?show=books", stories, false}, {"media", "1", "?show=media", media, false}, {"all", "11", "", all, true},
			} {
				button := `[data-show="` + c.tab + `"]`
				if c.key {
					eval[bool](p, "focus", `(document.querySelector('`+button+`').focus(), true)`)
					p.do("press Enter", chromedp.KeyEvent("\r"))
				} else {
					p.click(button)
				}
				if got := shownBoxes(p); !slices.Equal(got, c.want) {
					t.Errorf("%s shows %q, want %q", c.tab, got, c.want)
				}
				got := eval[[]string](p, "the state", `[document.querySelector('`+button+`').getAttribute("aria-pressed"), document.querySelector('`+button+` span').textContent,
					location.search, String(document.querySelectorAll('[data-show][aria-pressed="true"]').length)]`)
				if want := []string{"true", c.count, c.query, "1"}; !slices.Equal(got, want) {
					t.Errorf("%s: pressed, count, address and pressed tabs are %q, want %q", c.tab, got, want)
				}
			}
			p.do("open the link to the games", chromedp.Navigate(stub.origin+"/showcase?show=games"))
			p.wait("the counts", `document.querySelector('[data-show="books"] span').textContent === "3"`, 10*time.Second)
			if got := shownBoxes(p); !slices.Equal(got, games) {
				t.Errorf("?show=games opens with %q", got)
			}
			// The taskbar leads to the books from a tab that hides them.
			p.click(`.task a[href="#stories"]`)
			if got := shownBoxes(p); !slices.Equal(got, all) {
				t.Errorf("after Books in the taskbar the shelves hold %q", got)
			}
			// A tab that the page lacks shows everything.
			p.do("open a link to a tab that is no tab", chromedp.Navigate(stub.origin+"/showcase?show=nope"))
			p.wait("the counts", `document.querySelector('[data-show="books"] span').textContent === "3"`, 10*time.Second)
			if got := shownBoxes(p); !slices.Equal(got, all) {
				t.Errorf("?show=nope opens with %q", got)
			}
			if got := eval[string](p, "the tab", `document.querySelector('[data-show][aria-pressed="true"]').dataset.show`); got != "all" {
				t.Errorf("?show=nope presses the tab %q", got)
			}

			if over := eval[float64](p, "sideways scroll", `document.documentElement.scrollWidth - innerWidth`); over > 0 {
				t.Errorf("the page scrolls sideways by %.0f px", over)
			}
			if n := eval[int](p, "running animations", `document.getAnimations().filter((a) => a.playState === "running").length`); n != 0 {
				t.Errorf("%d animations run for a visitor who takes no motion", n)
			}
			p.snap("shelves", "")
			assertNoBrowserIssues(t, p, stub.origin)
		})
	}
}

// TestShowcaseStory: a book opens in a window with its preview in a sandbox that runs no script, the
// boxes that made it as links to their hero profiles, and the way to the page itself. Closing it gives
// the focus back and takes the preview away.
func TestShowcaseStory(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	stub := startShowcaseStub(t)
	p := newTab(t, viewport{name: "showcase-story", width: 1280, height: 900, scale: 1})
	p.do("open /showcase", chromedp.Navigate(stub.origin+"/showcase"))
	p.wait("the books", `document.querySelectorAll("#books [data-book]").length === 3`, 10*time.Second)
	bands := eval[[]string](p, "who made the books", `[...document.querySelectorAll("#books .cover .band")].map((b) => b.textContent.trim())`)
	if want := []string{"Made by 3 computers", "Made by 1 computer", "Made by 2 computers"}; !slices.Equal(bands, want) {
		t.Errorf("the books say %q, want %q", bands, want)
	}
	covers := eval[[]bool](p, "covers", `[...document.querySelectorAll("#books [data-book]")].map((s) => !s.querySelector("img").hidden && s.querySelector(".cloth").hidden)`)
	if want := []bool{true, false, false}; !slices.Equal(covers, want) {
		t.Errorf("books with a cover of their own: %v, want %v", covers, want)
	}

	eval[bool](p, "focus the book", `(document.querySelector("#books h3 a").focus(), true)`)
	p.do("press Enter", chromedp.KeyEvent("\r"))
	// The focus goes to the title: on the Close button, the rest of that same press would close it again.
	p.wait("the story", `document.getElementById("reader").open && !!document.querySelector("#reader iframe") && document.activeElement.id === "reader-title"`, 5*time.Second)
	got := eval[[]string](p, "the window", `(() => {
		const r = document.getElementById("reader"), f = r.querySelector("iframe"), a = document.getElementById("reader-open"), d = document.getElementById("reader-save");
		return [document.getElementById("reader-title").textContent, f.hasAttribute("sandbox") + "|" + f.getAttribute("sandbox"), new URL(f.src).pathname, a.getAttribute("href"), a.rel, d.getAttribute("href"),
			r.querySelector("summary").textContent, r.querySelector("#reader-made p").textContent];
	})()`)
	want := []string{"FieldGuide.exe", "true|", "/api/showcase/pnw-field-guide/preview", "/api/showcase/pnw-field-guide/preview", "noopener noreferrer", "/api/showcase/pnw-field-guide/download",
		"Made by 3 community computers", "48 items · Updated 22 December 2026"}
	if !slices.Equal(got, want) {
		t.Errorf("the window holds %q, want %q", got, want)
	}
	p.click("#reader summary")
	credits := eval[[]string](p, "the credits", `[...document.querySelectorAll("#reader .credits li")].map((li) => li.textContent + " " + li.querySelector("a").getAttribute("href"))`)
	if want := []string{"Code: cedar-rig (qwen3:32b) /hero/cedar-rig", "Images: harbour-gpu (flux-schnell) /hero/harbour-gpu",
		"Vision+ocr: kits-studio (qwen2.5-vl:7b) /hero/kits-studio", "Editing: cedar-rig (qwen3:14b) /hero/cedar-rig"}; !slices.Equal(credits, want) {
		t.Errorf("credits %q, want %q", credits, want)
	}
	p.snap("open", "")
	p.do("press Escape", chromedp.KeyEvent("\x1b"))
	p.wait("the story to close", `!document.getElementById("reader").open && !document.querySelector("#reader iframe")`, 5*time.Second)
	if !eval[bool](p, "focus", `document.activeElement === document.querySelector("#books h3 a")`) {
		t.Error("the focus did not go back to the book")
	}
	assertNoBrowserIssues(t, p, stub.origin)
}

// TestShowcaseReadFails: without the published stories the games and apps stay on the shelf, the page
// says what is missing, aloud too, and another try brings the books and takes the keyboard to the first
// of them. A count of computers that the gateway did not give stays away.
func TestShowcaseReadFails(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	stub := startShowcaseStub(t)
	stub.broken.Store(true)
	stub.silent.Store(true)
	p := newTab(t, viewport{name: "showcase-fails", width: 1440, height: 900, scale: 1}) // wide enough for the count
	p.expect("/api/showcase", http.StatusServiceUnavailable)
	p.expect("/api/stats", http.StatusServiceUnavailable)
	const spoken = `document.getElementById("announce").textContent`
	const failed = "The stories and guides did not load."
	p.do("open /showcase", chromedp.Navigate(stub.origin+"/showcase"))
	p.wait("the note", `!document.getElementById("books-note").hidden`, 10*time.Second)
	if got := p.text("#books-note p"); got != failed {
		t.Errorf("the page says %q", got)
	}
	settles(p, "the note aloud", spoken+` === "`+failed+`"`)
	if got := shownBoxes(p); len(got) != len(web.Entries()) {
		t.Errorf("the shelves hold %q", got)
	}
	settles(p, "the answer without a count", `performance.getEntriesByName(location.origin + "/api/stats").length > 0`)
	if !eval[bool](p, "no count", `!document.getElementById("awake").checkVisibility() && document.getElementById("awake").textContent === ""`) {
		t.Errorf("the gateway gave no count, and the taskbar says %q", p.text("#awake"))
	}

	eval[bool](p, "focus the button", `(document.querySelector("#books-note button").focus(), document.getElementById("announce").textContent = "", true)`)
	p.do("try again", chromedp.KeyEvent("\r"))
	settles(p, "the second failure aloud", spoken+` === "`+failed+`"`)
	if got := eval[string](p, "the focus", `document.activeElement.textContent`); got != "Try again" {
		t.Errorf("after a second failure the focus is on %q", got)
	}
	stub.broken.Store(false)
	p.do("try once more", chromedp.KeyEvent("\r"))
	p.wait("the books", `document.querySelectorAll("#books [data-book]").length === 3 && document.getElementById("books-note").hidden`, 10*time.Second)
	settles(p, "the books aloud", spoken+` === "3 stories and guides are on the shelf."`)
	if got := eval[string](p, "the focus", `document.activeElement.textContent`); got != "FieldGuide.exe" {
		t.Errorf("after the books came the focus is on %q", got)
	}
	assertNoBrowserIssues(t, p, stub.origin)
}

// TestShowcaseHouse: the window of the house has the site's three buttons. Maximized it shows the whole
// house; closed it leaves a button in the taskbar that brings it back. The pause of motion is kept for
// the next visit.
func TestShowcaseHouse(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	stub := startShowcaseStub(t)
	p := newTab(t, viewport{name: "showcase-house", width: 1440, height: 900, scale: 1})
	p.do("open /showcase", chromedp.Navigate(stub.origin+"/showcase"))
	p.wait("the house", `!!document.querySelector("#house .wire .trunk").getAttribute("d")`, 10*time.Second)
	if got := p.text("#house .now"); got != "Typhoon Raccoon was thinking on a Mac.From the city, 27 December 2026" {
		t.Errorf("the house says %q", got)
	}
	p.click("#house .tb-max")
	if !eval[bool](p, "the whole house", `document.querySelector(".whole").offsetHeight > 500 && !document.querySelector(".rooms").offsetParent`) {
		t.Error("the maximized window does not show the whole house")
	}
	p.do("press Escape", chromedp.KeyEvent("\x1b"))
	p.click("#house .tb-close")
	if !eval[bool](p, "closed", `document.getElementById("house").hidden && document.querySelectorAll(".task .reopen").length === 1`) {
		t.Error("the closed window left no button")
	}
	p.click(".task .reopen")
	if !eval[bool](p, "open again", `!document.getElementById("house").hidden && !!document.querySelector(".rooms").offsetParent`) {
		t.Error("the window did not come back")
	}

	motion(p, "no-preference")
	p.click(".tray .calm")
	p.do("come again", chromedp.Navigate(stub.origin+"/showcase"))
	p.wait("the pause", `document.querySelector(".tray .calm").getAttribute("aria-pressed") === "true" && document.documentElement.classList.contains("still")`, 5*time.Second)
	assertNoBrowserIssues(t, p, stub.origin)
}

// TestShowcaseHouseHoldsStill: the four moments that the house replays take the same room, so Play and
// all that follows stay where they are, and the wire keeps clear of the words that it passes. With motion
// on, the house goes on to its next moment by itself.
func TestShowcaseHouseHoldsStill(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	stub := startShowcaseStub(t)
	for _, vp := range []viewport{
		{name: "house-320", width: 320, height: 568, scale: 1, mobile: true},
		{name: "house-375", width: 375, height: 812, scale: 1, mobile: true},
		{name: "house-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "house-430", width: 430, height: 932, scale: 1, mobile: true},
		{name: "house-701", width: 701, height: 1000, scale: 1},
		{name: "house-768", width: 768, height: 1024, scale: 1},
		{name: "house-1024", width: 1024, height: 768, scale: 1},
		{name: "house-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open /showcase", chromedp.Navigate(stub.origin+"/showcase"))
			p.wait("the house", `document.fonts.status === "loaded" && !!document.querySelector("#house .wire .trunk").getAttribute("d")`, 10*time.Second)
			// Each line in turn, with the wire drawn again: the window's height, Play's place, and the room between the
			// wire and the words. A wire that ends at the room, as on a phone, passes no words.
			got := eval[[]string](p, "the four moments", `[...document.querySelectorAll(".room[data-who]")].map((r) => {
				document.getElementById("now").textContent = r.dataset.line;
				dispatchEvent(new Event("resize"));
				const h = document.getElementById("house"), box = h.getBoundingClientRect(), range = document.createRange();
				range.selectNodeContents(document.getElementById("now"));
				range.setEndAfter(h.querySelector(".dated"));
				const words = Math.max(...[...range.getClientRects()].map((c) => c.right));
				const across = h.querySelector(".wire .trunk").getAttribute("d").split("H"), wire = box.left + h.clientLeft + parseFloat(across.at(-1));
				const clear = across.length < 3 || wire - 4 - words >= 16;
				return Math.round(box.height) + " " + Math.round(document.querySelector(".hero .btn.go").getBoundingClientRect().top) + " " + clear;
			})`)
			if len(got) != 4 || !strings.HasSuffix(got[0], " true") || slices.ContainsFunc(got, func(s string) bool { return s != got[0] }) {
				t.Errorf("height of the window, top of Play and a clear wire in the four moments: %q", got)
			}
		})
	}

	p := newTab(t, viewport{name: "house-goes-on", width: 1440, height: 900, scale: 1})
	p.do("take motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
	p.do("open /showcase", chromedp.Navigate(stub.origin+"/showcase"))
	p.wait("the first moment", `document.getElementById("now").textContent === "Typhoon Raccoon was thinking on a Mac."`, 5*time.Second)
	p.wait("the second moment", `document.getElementById("now").textContent === "Wizard Lizard was thinking on a gaming PC." &&
		document.querySelector('.room[data-on]').dataset.who === "Wizard Lizard" && document.querySelector(".think [data-on]").textContent.includes("RTX 3090")`, 12*time.Second)
}

func assertNoBrowserIssues(t *testing.T, p *tab, origin string) {
	t.Helper()
	for _, v := range eval[[]string](p, "CSP violations", `window.__csp || []`) {
		t.Errorf("CSP violation: %s", v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range p.urls {
		if !strings.HasPrefix(u, origin) && !strings.HasPrefix(u, "data:") {
			t.Errorf("request to another site: %s", u)
		}
	}
	for _, pr := range p.problems {
		t.Error(pr)
	}
}
