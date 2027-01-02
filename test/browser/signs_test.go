package browser

// The neon sign over the shelves, the empty box and the strips in headless Chrome, on the landing page, on
// /showcase and on the pages of our games. Pictures of each go to dist/screenshots/play-or-watch.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestSigns ./test/browser/

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// signFaults lists what is wrong with the sign: a part of it past the edge of the screen, words outside its
// frame, words too small to read from the street, or something on the roof that stands before them.
const signFaults = `((sel) => {
	document.querySelector(sel).scrollIntoView({ block: "center", behavior: "instant" });
	const sign = document.querySelector(sel), kinds = sign.querySelector("span"), r = sign.getBoundingClientRect(), out = [];
	const size = (el) => parseFloat(getComputedStyle(el).fontSize);
	if (r.left < 4 || r.right > innerWidth - 4) out.push("it runs from " + r.left + " to " + r.right);
	const lines = (el) => { const range = document.createRange(); range.selectNodeContents(el); return [...range.getClientRects()].filter((c) => c.width > 1); };
	for (const c of lines(sign)) {
		if (c.left < r.left + 8 || c.right > r.right - 8 || c.top < r.top || c.bottom > r.bottom) out.push("words leave its frame");
		const top = document.elementsFromPoint(c.left + c.width / 2, c.top + c.height / 2).find((el) => el.tagName === "IMG");
		if (top) out.push(top.src.split("/").pop() + " stands on its words");
	}
	if (new Set(lines(kinds).map((c) => Math.round(c.top))).size > 2) out.push("the kinds stand on " + new Set(lines(kinds).map((c) => Math.round(c.top))).size + " lines");
	for (const el of document.querySelectorAll(".house, .hero .acts, .hero .say, #network-window, #home-activity, .begin, .shopwin")) {
		const o = el.getBoundingClientRect();
		if (o.width && o.left < r.right && o.right > r.left && o.top < r.bottom && o.bottom > r.top) out.push("it covers " + Math.round(Math.min(o.bottom - r.top, r.bottom - o.top)) + " px of " + (el.id || el.className));
	}
	if (size(kinds) < 18 || size(sign) < 1.6 * size(kinds)) out.push("the words are " + size(sign) + " and " + size(kinds) + " px high");
	return out;
})`

// TestSigns: the sign names the Showcase and every kind of work in it, whole and readable at each width, on the
// landing page and over the shelves. The titles of the boxes stay whole beside the wide Watch button.
func TestSigns(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	dir := filepath.Join("..", "..", "dist", "screenshots", "play-or-watch")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, vp := range []viewport{
		{name: "signs-1440", width: 1440, height: 900, scale: 1},
		{name: "signs-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "signs-320", width: 320, height: 568, scale: 2, mobile: true},
		{name: "signs-768", width: 768, height: 1024, scale: 1},
		{name: "signs-1024", width: 1024, height: 768, scale: 1},
		{name: "signs-1920", width: 1920, height: 1080, scale: 1},
		{name: "signs-720", width: 720, height: 900, scale: 1},
		{name: "signs-912", width: 912, height: 900, scale: 1},
		{name: "signs-1100", width: 1100, height: 800, scale: 1},
		{name: "signs-1280", width: 1280, height: 800, scale: 1},
		{name: "signs-1440-low", width: 1440, height: 760, scale: 1},
		{name: "signs-1600", width: 1600, height: 800, scale: 1},
		{name: "signs-1366", width: 1366, height: 768, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.dir = dir
			look := func(name, sel string) {
				t.Helper()
				p.do("scroll to "+sel, chromedp.Evaluate[chromedp.Void](`void document.querySelector(`+jsString(sel)+`).scrollIntoView({ block: "center", inline: "center", behavior: "instant" })`))
				pause(t.Context(), 300*time.Millisecond)
				p.snap(name, "")
			}
			for _, c := range []struct{ page, path, sign, room string }{
				{"home", "/", "#games-title", ".store .room-for"},
				{"showcase", "/showcase", "#sign", "#play .room-for"},
			} {
				openShowcase(p, s.origin+c.path)
				loadAll(p)
				for _, f := range eval[[]string](p, "the sign", signFaults+`(`+jsString(c.sign)+`)`) {
					t.Errorf("%s: the sign: %s", c.path, f)
				}
				if got := eval[[]string](p, "titles", brokenTitles); len(got) > 0 {
					t.Errorf("%s: titles break %q inside a word", c.path, got)
				}
				if vp.name != "signs-1440" && vp.width != 390 {
					look(c.page+"-sign", c.sign)
					continue
				}
				p.do("to the top", chromedp.Evaluate[chromedp.Void](`void scrollTo({ top: 0, behavior: "instant" })`))
				p.snap(c.page+"-first-screen", "")
				look(c.page+"-sign", c.sign)
				look(c.page+"-room", c.room)
				if c.page == "home" {
					look("home-till", ".till-bar")
				} else {
					look("showcase-note", ".pin")
					openAdd(p, s)
					p.snap("showcase-add", "")
				}
			}
			for _, name := range []string{"battlehorn", "project-picket"} { // the boxes under each are the cities and more
				openShowcase(p, s.origin+"/showcase/"+name)
				if got := eval[[]string](p, "titles", brokenTitles); len(got) > 0 {
					t.Errorf("under %s titles break %q inside a word", name, got)
				}
			}
			if vp.name == "signs-1440" || vp.width == 390 {
				for _, name := range []string{"vancouver-pixels", "battlehorn", "bear-bunny-lizard", "solnechnogorsk-pixels", "box-fighters", "project-picket", "wisdom-orb", "first-light"} {
					openShowcase(p, s.origin+"/showcase/"+name)
					p.snap(name, "")
				}
				look("back-of-the-box", ".back > .lime")
			}
			p.finish(s)
		})
	}
}
