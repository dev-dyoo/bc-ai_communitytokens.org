package browser

// Every page of the showcase in headless Chrome, served by the gateway itself: the shelves and the
// page of each entry at the widths people have, what stands on the first screen, what it weighs, the
// way from a box to its page and on to the game, odd words in a title, motion, and a browser without
// scripts.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestShowcasePages|TestEntry' ./test/browser/

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// startShelves is the gateway with stories on its shelf: two with a cover of their own, and one in cloth
// with a long title and a long summary.
func startShelves(t *testing.T) *site {
	t.Helper()
	s := startSite(t)
	for i, sc := range []store.Showcase{
		{ID: "echo-thousand-lights", Title: "Echo and the Thousand Lights", Summary: "A picture story."},
		{ID: "resilience-kit", Title: "ResilienceKit.exe", Summary: "Emergency posters."},
		{ID: "plain", Title: "The Neighbourhood Handbook of Extraordinarily Long Titles", Summary: strings.Repeat("A summary that goes on for a while. ", 6)},
	} {
		sc.OwnerID, sc.OwnerBox, sc.CodeBox, sc.CodeModel, sc.ItemCount = "box:cedar-rig", "cedar-rig", "cedar-rig", "qwen3:8b", 12
		sc.HTML, sc.UpdatedAt = "<!doctype html><title>story</title><p>A story</p>", time.Now().Add(-time.Duration(i)*time.Hour)
		if err := s.st.UpsertShowcase(t.Context(), sc); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// openShowcase opens a page of the showcase and waits until its fonts, its books and the pictures on
// the screen are there.
func openShowcase(p *tab, url string) {
	p.t.Helper()
	p.do("open "+url, chromedp.Navigate(url))
	p.wait("the page "+url, `document.fonts.status === "loaded" && document.documentElement.classList.contains("js") &&
		(!document.getElementById("books") || document.querySelectorAll("#books [data-book]").length > 0) &&
		[...document.images].every((i) => i.complete || i.loading === "lazy")`, 15*time.Second)
}

// showcasePaths are the shelves and the page of every entry.
func showcasePaths() []string {
	paths := []string{"/showcase"}
	for _, e := range web.Entries() {
		paths = append(paths, "/showcase/"+e.Name)
	}
	return paths
}

// pageFaults looks at everything a visitor sees and lists what is wrong: a page wider than the screen,
// words past its edge or cut by their frame, words under 16 px, and things to press under 24 px. A link
// inside a sentence has the height of its line, as WCAG 2.5.8 allows.
const pageFaults = `(() => {
	// The tray at its widest, whatever the time and the network of this run: two digits for the hour and for the computers.
	const clock = document.querySelector("#clock"), awake = document.querySelector("#awake");
	if (clock && clock.textContent) clock.textContent = "10:58 p.m.";
	if (awake) { awake.textContent = "28 computers awake"; awake.hidden = false; }
	const out = [], wide = document.documentElement.scrollWidth;
	if (wide > innerWidth) out.push("the page is " + wide + " px wide on a screen of " + innerWidth);
	const shown = (el) => el.checkVisibility({ visibilityProperty: true, opacityProperty: true }) && !el.closest(".visually-hidden, .skip") && getComputedStyle(el).clipPath !== "inset(50%)";
	const name = (el) => el.tagName.toLowerCase() + (el.className ? "." + String(el.className).replaceAll(" ", ".") : "") + " " + JSON.stringify(el.textContent.trim().replace(/\s+/g, " ").slice(0, 40));
	const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
	while (w.nextNode()) {
		const n = w.currentNode, el = n.parentElement;
		if (!n.data.trim() || !shown(el) || el.closest("script, style, template, .cube")) continue;
		const size = parseFloat(getComputedStyle(el).fontSize);
		if (size < 16) out.push(name(el) + " is " + size + " px");
		const range = document.createRange();
		range.selectNodeContents(n);
		const signs = el.closest(".titlebar, .bar")?.querySelector(".title-buttons");
		const typed = el.matches("bdi") && getComputedStyle(el).textOverflow === "ellipsis"; // a long name ends in one there
		if (signs && signs.checkVisibility() && !signs.contains(el) && !typed && range.getBoundingClientRect().right > signs.getBoundingClientRect().left + 0.5) out.push(name(el) + " runs under the buttons of its window");
		const dots = el.closest(".task .parts span"); // half a pixel too little ends a word in an ellipsis there
		if (dots && !el.closest("bdi, .reopen") && range.getBoundingClientRect().width > dots.getBoundingClientRect().width + 0.05) out.push(name(el) + " ends in an ellipsis");
		for (const r of range.getClientRects()) {
			if (r.width < 1) continue;
			let fault = "", clamped = false;
			for (let a = el; a && a !== document.body; a = a.parentElement) {
				const s = getComputedStyle(a), b = a.getBoundingClientRect();
				clamped ||= s.webkitLineClamp !== "none"; // a long summary ends in an ellipsis
				if (s.textOverflow === "ellipsis" && el.closest("bdi, .reopen")) { fault = "-"; break; } // so does a long title in the taskbar
				if (s.position === "fixed" || s.overflowX === "auto") { fault ||= "-"; break; } // the books' row scrolls by itself
				if ((s.overflowX === "hidden" || s.overflowX === "clip") && (r.left < b.left - 1 || r.right > b.right + 1)) fault = " is cut by its frame";
				if (!clamped && (s.overflowY === "hidden" || s.overflowY === "clip") && (r.top > b.bottom - 2 || r.bottom < b.top + 2)) fault = " is cut by its frame";
			}
			if (!fault && (r.left < -0.5 || r.right > innerWidth + 0.5)) fault = " runs past the edge of the screen";
			if (fault.length > 1) { out.push(name(el) + fault); break; }
		}
	}
	for (const el of document.querySelectorAll("a[href], button, label, summary")) {
		if (!shown(el)) continue;
		const inline = getComputedStyle(el).display === "inline" && el.parentElement.textContent.trim() !== el.textContent.trim();
		const r = el.getBoundingClientRect();
		const hash = el.getAttribute("href") || "";
		if (hash.startsWith("#") && !document.getElementById(hash.slice(1))) out.push(name(el) + " leads to " + hash + ", which the page lacks");
		if (!inline && (r.width < 24 || r.height < 24)) out.push(name(el) + " is " + Math.round(r.width) + " by " + Math.round(r.height) + " px to press");
		const frame = el.closest(".clockset, .tag, .tools, .win, .window");
		if (frame && !inline) {
			const f = frame.getBoundingClientRect(), zoom = frame.currentCSSZoom || 1; // the Showcase draws its head larger on a big screen
			const from = f.left + frame.clientLeft * zoom, to = from + frame.clientWidth * zoom;
			if (r.right > to + 0.5 || r.left < from - 0.5) out.push(name(el) + " ends at " + Math.round(r.right) + ", outside its frame, which ends at " + Math.round(to));
		}
	}
	const pin = document.querySelector(".pin"), critter = document.querySelector(".critter");
	if (critter && critter.checkVisibility() && critter.getBoundingClientRect().top < pin.getBoundingClientRect().bottom) out.push("Critter stands in front of the note");
	// Figures that stand in more than one row have the ground of their game under each of them, or a plain floor.
	for (const c of document.querySelectorAll(".cast")) {
		const rows = new Set([...c.querySelectorAll(".who")].map((w) => Math.round(w.getBoundingClientRect().top))).size;
		const grounds = getComputedStyle(c.querySelector(".planks")).backgroundImage.split("url(").length - 1;
		if (rows > 1 && grounds > 0 && grounds !== rows) out.push(name(c) + " has " + rows + " rows of figures on " + grounds + " ground");
	}
	return out;
})()`

// brokenTitles are the words that a title breaks in two for want of room. A book's title may break, since
// anybody types those.
const brokenTitles = `(() => {
	const out = [], range = document.createRange();
	for (const t of document.querySelectorAll("h1, h2, h3")) {
		if (!t.checkVisibility() || t.closest("#books")) continue;
		const w = document.createTreeWalker(t, NodeFilter.SHOW_TEXT);
		while (w.nextNode()) for (const m of w.currentNode.data.matchAll(/\S+/g)) {
			const at = (i) => { range.setStart(w.currentNode, i); range.setEnd(w.currentNode, i + 1); return range.getBoundingClientRect(); };
			if (at(m.index + m[0].length - 1).top >= at(m.index).bottom - 2) out.push(m[0]);
		}
	}
	return out;
})()`

// playInSight says what keeps the first Play, Watch or Talk of a page from standing whole on the
// screen above the taskbar, and is empty when it does.
const playInSight = `(() => {
	const a = document.querySelector("main .btn.go.big"), r = a.getBoundingClientRect(), foot = document.querySelector("nav.task").getBoundingClientRect().top;
	if (scrollY !== 0) return "the page is scrolled";
	if (r.width < 24 || r.top < 0 || r.left < 0 || r.right > innerWidth || r.bottom > foot) return "it ends at " + Math.round(r.bottom) + " and the taskbar begins at " + Math.round(foot);
	const over = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2);
	return a.contains(over) ? "" : "it is under " + over.tagName + "." + over.className;
})()`

// TestShowcasePages: at every width the shelves and the page of each entry fit the screen, and nothing
// on them is too small to read or to press. On a laptop, a tablet and a phone one can play at once.
func TestShowcasePages(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	for _, vp := range []viewport{
		{name: "pages-320", width: 320, height: 568, scale: 1, mobile: true},
		{name: "pages-375", width: 375, height: 812, scale: 1, mobile: true},
		{name: "pages-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "pages-701", width: 701, height: 900, scale: 1}, // the narrowest with the long names on the tabs
		{name: "pages-768", width: 768, height: 1024, scale: 1},
		{name: "pages-901", width: 901, height: 1024, scale: 1}, // the narrowest cards beside each other
		{name: "pages-1024", width: 1024, height: 768, scale: 1},
		{name: "pages-1300", width: 1300, height: 800, scale: 1},
		{name: "pages-1440", width: 1440, height: 900, scale: 1},
		{name: "pages-1920", width: 1920, height: 1080, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, path := range showcasePaths() {
				openShowcase(p, s.origin+path)
				if got := eval[int64](p, "layout width", `innerWidth`); got != vp.width {
					t.Errorf("%s lays out %d px wide", path, got)
				}
				for _, f := range eval[[]string](p, "faults", pageFaults) {
					t.Errorf("%s: %s", path, f)
				}
				if got := eval[[]string](p, "titles", brokenTitles); len(got) > 0 {
					t.Errorf("%s breaks %q inside a word", path, got)
				}
				if why := eval[string](p, "Play", playInSight); why != "" && slices.Contains([]int64{390, 1024, 1440}, vp.width) {
					t.Errorf("%s: Play is off the first screen: %s", path, why)
				}
				if n := eval[int](p, "motion", `document.getAnimations().filter((a) => a.playState === "running").length`); n != 0 {
					t.Errorf("%s: %d animations run for a visitor who takes no motion", path, n)
				}
				p.snap("first-screen"+strings.ReplaceAll(path, "/", "-"), "")
			}
			p.finish(s)
		})
	}
}

// words is a line of text on the screen, with its colour.
type words struct {
	What       string
	X, Y, W, H float64
	R, G, B    float64
}

// wordsOnScreen lists the lines of text that are whole on the screen. The letters on a box's side stand
// at an angle; TestEntrySheet checks their colours, and TestNetworkMapSheet those of the names on the map.
const wordsOnScreen = `(() => {
	const out = [], w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
	while (w.nextNode()) {
		const n = w.currentNode, el = n.parentElement;
		if (!n.data.trim() || !el.checkVisibility({ visibilityProperty: true, opacityProperty: true }) || getComputedStyle(el).clipPath === "inset(50%)" || el.closest(".visually-hidden, .skip, .spine, .big-spine, svg")) continue;
		const c = getComputedStyle(el).color.match(/[\d.]+/g).map(Number), range = document.createRange();
		range.selectNodeContents(n);
		for (const r of range.getClientRects()) {
			if (r.width < 4 || r.height < 4 || r.top < 0 || r.bottom > innerHeight || r.left < 0 || r.right > innerWidth) continue;
			if (!el.closest("nav.task") && r.bottom > document.querySelector("nav.task").getBoundingClientRect().top) continue;
			const clamp = getComputedStyle(el), own = el.getBoundingClientRect();
			if (clamp.webkitLineClamp !== "none" && r.bottom > own.bottom + 1) continue; // past the ellipsis of a long summary
			let box = el; // what a list has scrolled out of its frame is not on the screen
			while (box !== document.body && !/auto|scroll/.test(getComputedStyle(box).overflowY)) box = box.parentElement;
			const frame = box.getBoundingClientRect();
			if (box !== document.body && (r.top < frame.top || r.bottom > frame.bottom || r.right > frame.right)) continue;
			out.push({ What: el.tagName.toLowerCase() + (el.className ? "." + String(el.className).replaceAll(" ", ".") : "") + " " + JSON.stringify(n.data.trim().slice(0, 32)),
				X: r.x, Y: r.y, W: r.width, H: r.height, R: c[0], G: c[1], B: c[2] });
		}
	}
	return out;
})()`

// light is the relative luminance of a colour whose parts go from 0 to 1, as WCAG has it.
func light(r, g, b float64) float64 {
	f := func(x float64) float64 {
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*f(r) + 0.7152*f(g) + 0.0722*f(b)
}

// dim is the part of the ground behind w that its letters do not stand out from at 4.5 to 1.
func dim(w words, ground image.Image) float64 {
	ink := light(w.R/255, w.G/255, w.B/255)
	low, all := 0, 0
	for y := int(w.Y); y < int(w.Y+w.H); y++ {
		for x := int(w.X); x < int(w.X+w.W); x++ {
			r, g, b, _ := ground.At(x, y).RGBA()
			l := light(float64(r)/65535, float64(g)/65535, float64(b)/65535)
			if (max(ink, l)+0.05)/(min(ink, l)+0.05) < 4.5 {
				low++
			}
			all++
		}
	}
	return float64(low) / float64(max(all, 1))
}

// TestShowcasePagesReadable: every line of text stands out at 4.5 to 1 from the pixels behind it, on every
// page in the frame. The pages set words on pictures, so the test takes the letters away and looks at what is
// under them.
func TestShowcasePagesReadable(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	for _, vp := range []viewport{
		{name: "readable-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "readable-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, path := range slices.Concat([]string{"/"}, showcasePaths(), framedPages(t, s)) {
				openShowcase(p, s.origin+path)
				readable(p, path)
			}
		})
	}
}

// readable goes down the page in the tab, which stands at path, and tells each line of text that the pixels behind
// it make hard to read.
func readable(p *tab, path string) {
	p.t.Helper()
	faults, lines := map[string]float64{}, 0
	for y := int64(0); ; y += p.vp.height / 2 {
		eval[bool](p, "scroll", fmt.Sprintf(`(document.adoptedStyleSheets = [], scrollTo({ top: %d, behavior: "instant" }), true)`, y))
		p.wait("the pictures", `[...document.images].every((i) => { const r = i.getBoundingClientRect(); return r.bottom < 0 || r.top > innerHeight || r.left > innerWidth || !r.width || !i.checkVisibility() || i.complete; })`, 10*time.Second)
		p.do("what follows the scroll", chromedp.Evaluate[chromedp.Void](`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))`, chromedp.EvalAwaitPromise))
		list := eval[[]words](p, "the words", wordsOnScreen)
		// A background that is cut to the letters goes with them: it paints the letters, and leaves the ground alone.
		eval[bool](p, "take the letters away", `(() => {
			for (const el of document.querySelectorAll("*")) el.toggleAttribute("data-gilt", getComputedStyle(el).backgroundClip === "text");
			const s = new CSSStyleSheet();
			s.replaceSync("* { color: transparent !important; text-shadow: none !important; } [data-gilt] { background: none !important; }");
			document.adoptedStyleSheets = [s];
			return true;
		})()`)
		ground, err := png.Decode(bytes.NewReader(run(p, "the ground", chromedp.CaptureScreenshot())))
		if err != nil {
			p.t.Fatal(err)
		}
		for _, w := range list {
			lines++
			// A line's box is taller than its letters, so a tenth of it may lie on the frame around it.
			if d := dim(w, ground); d > 0.1 {
				faults[w.What] = max(faults[w.What], d)
			}
		}
		if eval[bool](p, "the end", `scrollY + innerHeight >= document.documentElement.scrollHeight - 1`) {
			break
		}
	}
	if lines < 40 {
		p.t.Errorf("%s: the test saw %d lines of text", path, lines)
	}
	for what, d := range faults {
		p.t.Errorf("%s: %s: %.0f%% of the ground behind it is under 4.5 to 1", path, what, 100*d)
	}
}

// TestShowcaseWeight: what a visitor's browser fetches before anybody scrolls stays under 1.5 MB on a
// laptop and under 700 KB on a phone, each with the sharpest screen of its kind. The bytes are those on
// the wire from the test's own gateway, which sends every file as it is.
func TestShowcaseWeight(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	for _, c := range []struct {
		vp    viewport
		limit float64
	}{
		{viewport{name: "weight-1440", width: 1440, height: 900, scale: 2}, 1_500_000},
		{viewport{name: "weight-390", width: 390, height: 844, scale: 3, mobile: true}, 700_000},
	} {
		t.Run(c.vp.name, func(t *testing.T) {
			for _, path := range append(showcasePaths(), framedPages(t, s)...) {
				p := newTab(t, c.vp) // a Chrome of its own, so its cache is empty
				var mu sync.Mutex
				sum, at, sizes := 0.0, map[network.RequestID]string{}, map[string]float64{}
				if err := chromedp.Listen(p.ctx, func(ev any) {
					mu.Lock()
					defer mu.Unlock()
					switch e := ev.(type) {
					case *network.EventRequestWillBeSent:
						at[e.RequestID] = e.Request.URL
					case *network.EventLoadingFinished:
						sum += e.EncodedDataLength
						sizes[at[e.RequestID]] += e.EncodedDataLength
					}
				}); err != nil {
					t.Fatal(err)
				}
				openShowcase(p, s.origin+path)
				pause(t.Context(), 700*time.Millisecond) // the browser goes on to fetch what is close to the screen
				mu.Lock()
				t.Logf("%s: %.0f KB in %d files", path, sum/1000, len(sizes))
				if sum > c.limit {
					t.Errorf("%s weighs %.0f KB, over %.0f: %v", path, sum/1000, c.limit/1000, sizes)
				}
				if sizes[s.origin+"/frame.css"] < 10_000 {
					t.Errorf("%s: the test did not count the style sheet: %v", path, sizes)
				}
				mu.Unlock()
			}
		})
	}
}

// opened waits for a new tab at address and tells what the browser knows of it.
func opened(p *tab, address string) *target.Info {
	p.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); pause(p.t.Context(), 50*time.Millisecond) {
		list, err := chromedp.Targets(p.ctx)
		if err != nil {
			p.t.Fatal(err)
		}
		for _, i := range list {
			if i.Type == "page" && i.URL == address {
				return i
			}
		}
	}
	p.t.Fatalf("no tab opened at %s", address)
	return nil
}

// TestEntryFromTheShelf: a box comes off the shelf under the pointer and under the keyboard's focus. Its
// title leads to its page, and Play opens the game's own address in a new tab that cannot reach back.
// Chrome knows no address but this computer's here, so the test wakes no game.
func TestEntryFromTheShelf(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	p := newTab(t, viewport{name: "from-the-shelf", width: 1440, height: 900, scale: 1},
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE *.localhost, EXCLUDE 127.0.0.1"))
	openShowcase(p, s.origin+"/showcase")
	if got := eval[[]string](p, "the order", `[...document.querySelectorAll("#play [data-entry]")].map((b) => b.dataset.entry)`); !slices.Equal(got, entryNames()) {
		t.Errorf("the shelf holds %q, want %q", got, entryNames())
	}

	const slot = `document.querySelector('#play [data-entry="battlehorn"]')`
	const top = slot + `.querySelector(".cover").getBoundingClientRect().top`
	eval[bool](p, "scroll", `(`+slot+`.scrollIntoView({ block: "center", behavior: "instant" }), true)`)
	rest := eval[float64](p, "the box at rest", top)
	x := eval[float64](p, "x", slot+`.getBoundingClientRect().x + 150`)
	y := eval[float64](p, "y", slot+`.getBoundingClientRect().y + 250`)
	p.do("point at the box", chromedp.MouseEvent("mouseMoved", x, y))
	p.wait("the box under the pointer", fmt.Sprintf(`%s < %f - 15`, top, rest), 5*time.Second)
	p.snap("lifted", "")
	p.do("point away", chromedp.MouseEvent("mouseMoved", 2, 2))
	p.wait("the box back on the shelf", fmt.Sprintf(`Math.abs(%s - %f) < 1`, top, rest), 5*time.Second)
	// The key before Tab is what tells the browser that somebody uses the keyboard.
	eval[bool](p, "the button before", `(document.querySelector('#play [data-entry="bear-bunny-lizard"] .soft').focus({ preventScroll: true }), true)`)
	p.do("Tab", chromedp.KeyEvent("\t"))
	p.wait("the box under the focus", fmt.Sprintf(`document.activeElement === %s.querySelector("h3 a") && %s < %f - 15`, slot, top, rest), 5*time.Second)

	p.do("Enter", chromedp.KeyEvent("\r"))
	p.wait("the page of the box", `location.pathname === "/showcase/battlehorn" && !!document.querySelector("#entry-title img")`, 10*time.Second)
	e, _ := web.EntryNamed("battlehorn")
	if got := eval[string](p, "who made it", `document.querySelector(".plate .bar p").textContent`); got != "Game by "+e.By {
		t.Errorf("the page says %q", got)
	}
	p.click(".crumbs a")
	p.wait("the shelves again", `location.pathname === "/showcase" && location.hash === "#collection"`, 10*time.Second)

	for path, button := range map[string]string{
		"/showcase":                   `#play [data-entry="project-picket"] .soft`,
		"/showcase/bear-bunny-lizard": ".plate .btn.go",
	} {
		openShowcase(p, s.origin+path)
		address := eval[string](p, "the address", `document.querySelector('`+button+`').href`)
		if !strings.HasSuffix(address, ".app.communitytokens.org/") {
			t.Fatalf("%s: Play leads to %s", path, address)
		}
		p.click(button)
		if i := opened(p, address); i.CanAccessOpener {
			t.Errorf("%s: the tab of %s can reach back into the showcase", path, address)
		}
		if got := eval[string](p, "the page behind", `location.pathname`); got != path {
			t.Errorf("Play took %s itself to %s", path, got)
		}
	}
	p.finish(s)
}

func entryNames() []string {
	var names []string
	for _, e := range web.Entries() {
		names = append(names, e.Name)
	}
	return names
}

// scriptsOff opens the tab's next pages as a browser without scripts does.
func scriptsOff(p *tab) {
	p.t.Helper()
	p.do("scripts off", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: true})
		return err
	}))
}

// TestEntryWithoutScripts: with scripts off, or the site's own API down, the boxes, their titles and the
// ways to play are on the page, the menu opens, and a page shows its world at another time of day. What
// needs a script is absent.
func TestEntryWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	p := newTab(t, viewport{name: "no-scripts", width: 1280, height: 900, scale: 1})
	scriptsOff(p)
	p.do("open /showcase", chromedp.Navigate(s.origin+"/showcase"))
	settles(p, "the first covers", `document.querySelector("#play .cover img").naturalWidth > 0`)
	if eval[bool](p, "a script ran", `document.documentElement.classList.contains("js")`) {
		t.Fatal("the scripts ran")
	}
	for i, e := range web.Entries() {
		got := eval[[]string](p, e.Name, fmt.Sprintf(`(() => { const b = document.querySelectorAll("#play .slot")[%d], [a, play] = b.querySelectorAll("a");
			return [a.checkVisibility(), a.textContent, a.getAttribute("href"), play.checkVisibility(), play.href, play.rel].map(String); })()`, i))
		if want := []string{"true", e.Title, "/showcase/" + e.Name, "true", e.Address, "noopener noreferrer"}; !slices.Equal(got, want) {
			t.Errorf("box %d is %q, want %q", i+1, got, want)
		}
	}
	const dead = `[...document.querySelectorAll("button")].filter((b) => b.checkVisibility() && !b.hasAttribute("popovertarget")).map((b) => b.getAttribute("aria-label") || b.textContent.trim())`
	if got := eval[[]string](p, "buttons that need a script", dead); len(got) > 0 {
		t.Errorf("without scripts the shelves show %q, which do nothing", got)
	}
	if got := p.text("#stories noscript p"); got != "The stories and guides need JavaScript." {
		t.Errorf("the shelf of stories says %q", got)
	}
	p.snap("shelves", "")
	p.do("open the menu", chromedp.Click(chromedp.CSS(".btn.start")))
	settles(p, "the menu", `document.querySelector("#menu").matches(":popover-open")`)

	p.do("open a page", chromedp.Navigate(s.origin+"/showcase/vancouver-pixels"))
	settles(p, "the page", `!!document.querySelector(".plate .btn.go") && document.querySelector(".plate .btn.go").checkVisibility()`)
	const sky = `[...document.querySelectorAll(".stage .scene")].filter((s) => s.checkVisibility({ opacityProperty: true, visibilityProperty: true })).map((s) => s.dataset.scene || s.firstElementChild.dataset.scene)`
	if got := eval[[]string](p, "the sky", sky); !slices.Equal(got, []string{"vancouver-pixels-3"}) {
		t.Errorf("the page opens on %q, want the night alone", got)
	}
	p.do("choose Midday", chromedp.Click(chromedp.CSS(".clockset label:first-child")))
	settles(p, "midday", `JSON.stringify(`+sky+`) === '["vancouver-pixels-1"]'`)
	if got := eval[[]string](p, "buttons that need a script", dead); len(got) > 0 {
		t.Errorf("without scripts the page of a game shows %q, which do nothing", got)
	}
	p.snap("page", "")
}

// TestShowcaseMotion: for a visitor who takes motion the page moves where one looks and rests where
// nobody does. Pause motion stops all of it, on the next page too, and a second press starts it again.
func TestShowcaseMotion(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	p := newTab(t, viewport{name: "motion", width: 1440, height: 900, scale: 1})
	p.do("take motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
	// running lists the endless animations that run now, each as the part of the page it is in.
	const running = `[...new Set(document.getAnimations().filter((a) => a.playState === "running" && a.effect.getTiming().iterations === Infinity)
		.map((a) => { const e = a.effect.target.closest(".hero, .roof, .slot, .bulbs, .pane, .ground, .stage, .plate, .cast, .shots"); return e ? e.className.split(" ")[0] : a.effect.target.className; }))].sort()`
	openShowcase(p, s.origin+"/showcase")
	p.wait("the opening moves and the street rests", `(() => { const r = `+running+`; return r.includes("hero") && !r.includes("ground") && !r.includes("pane"); })()`, 5*time.Second)
	p.do("go to the street", chromedp.Evaluate[chromedp.Void](`scrollTo({ top: document.body.scrollHeight, behavior: "instant" })`))
	p.wait("the street moves and the opening rests", `(() => { const r = `+running+`; return r.includes("ground") && !r.includes("hero"); })()`, 5*time.Second)

	const still = `document.getAnimations().filter((a) => a.playState === "running").length === 0`
	p.click(".tray .calm")
	p.wait("all of it stops", still, 5*time.Second)
	openShowcase(p, s.origin+"/showcase/vancouver-pixels")
	p.wait("the next page is still", still+` && document.querySelector(".tray .calm").getAttribute("aria-pressed") === "true"`, 5*time.Second)
	p.click(".tray .calm")
	p.wait("the page moves again", running+`.length > 0`, 5*time.Second)
	p.finish(s)
}

// TestEntryOddWords: what a maker types stays inside its place at every width: sixty wide letters
// without a space, a title in two alphabets, right-to-left words, markup, and an entry that gives the
// least it can.
func TestEntryOddWords(t *testing.T) {
	skipWithoutBrowser(t)
	plain := web.Entry{Kind: "game", Line: "One line.", By: "A Maker", Verb: "Play", Address: "https://a.example.org/", Side: "#0a1040", Ink: "#ffffff"}
	entry := func(title, line, by string) web.Entry {
		e := plain
		e.Title, e.Line, e.By = title, line, by
		return e
	}
	odd := map[string]web.Entry{
		"wide":   entry(strings.Repeat("W", 60), strings.Repeat("M", 140), strings.Repeat("W", 60)),
		"mixed":  entry("Солнечногорск and the Extraordinarily Long Winter of Ш Щ Ж Ю", "Две строки, two lines.", "Мария and Ann"),
		"rtl":    entry("שלום עולם של מחשבים", "משחק על מחשבים של שכנים", "דנה"),
		"markup": entry(`<img src=x onerror="document.title='taken'"><b>bold</b> & "quotes"`, "<h1>line</h1>", "<i>me</i>"),
	}
	wide := odd["wide"]
	wide.Address = "https://" + strings.Repeat("w", 60) + "." + strings.Repeat("m", 60) + ".example.org/"
	wide.About, wide.Made = []string{strings.Repeat("W", 400)}, []string{strings.Repeat("M", 400)}
	odd["wide"] = wide
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{}`)
	})
	mux.HandleFunc("GET /showcase/{name}", func(w http.ResponseWriter, r *http.Request) {
		e, ok := odd[r.PathValue("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		e.Name = r.PathValue("name")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(web.EntryPage(web.EntryHead{Title: e.Title, Line: e.Line, Body: web.EntryBody(e)}))
	})
	mux.Handle("/", web.Handler())
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	for _, vp := range []viewport{
		{name: "odd-320", width: 320, height: 568, scale: 1, mobile: true},
		{name: "odd-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "odd-1024", width: 1024, height: 768, scale: 1},
		{name: "odd-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for name, e := range odd {
				openShowcase(p, srv.URL+"/showcase/"+name)
				got := eval[[]string](p, "what the page says", `[document.querySelector("h1").textContent, document.querySelector(".plate .say").textContent, document.querySelector(".plate .bar bdi").textContent, document.title]`)
				if want := []string{e.Title, e.Line, e.By, e.Title + " · Community Tokens Showcase"}; !slices.Equal(got, want) {
					t.Errorf("%s: the page says %q, want %q", name, got, want)
				}
				if got := eval[int64](p, "layout width", `innerWidth`); got != vp.width {
					t.Errorf("%s lays out %d px wide", name, got)
				}
				for _, f := range eval[[]string](p, "faults", pageFaults) {
					t.Errorf("%s: %s", name, f)
				}
				p.snap(name, "")
			}
		})
	}
}
