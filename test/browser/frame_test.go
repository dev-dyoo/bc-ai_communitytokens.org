package browser

// Every page in the frame (ADR 0082) in headless Chrome, served by the gateway itself: how it fits the widths
// people have, its windows beside the taskbar, the Start menu, and what the frame's script does. A page that
// moves into the frame is found here by its sheet, so these tests need no line for it.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestFrame|TestShowcasePagesReadable|TestShowcaseWeight|TestShowcaseWhileSharing' ./test/browser/

import (
	"context"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/web"
)

// framedPages are the pages of the site that stand in the frame, without the Showcase's and the landing page,
// which have tests of their own (entry_test.go, home_night_test.go).
func framedPages(t *testing.T, s *site) []string {
	t.Helper()
	var out []string
	for _, p := range web.Previews() {
		if p.Path == "" || p.Path == "/" || p.Path == "/showcase" || p.Path == "/messenger" {
			continue
		}
		req, err := http.NewRequestWithContext(t.Context(), "GET", s.server+p.Path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %v", p.Path, resp.StatusCode, err)
		}
		if strings.Contains(string(body), `href="/frame.css"`) {
			out = append(out, p.Path)
		}
	}
	if len(out) == 0 {
		t.Fatal("no page stands in the frame")
	}
	return append(out, "/404") // what a wrong address gets
}

// headRow says what does not stand in the one row of the head.
const headRow = `(() => {
	const seen = [...document.querySelectorAll("header.top > *, header.top .pages li")].filter((el) => el.checkVisibility());
	const mid = (el) => { const r = el.getBoundingClientRect(); return (r.top + r.bottom) / 2; };
	const off = seen.filter((el) => Math.abs(mid(el) - mid(seen[0])) > 6).map((el) => el.textContent.trim().slice(0, 30));
	return off.length ? "the head takes more than one row: " + off.join(", ") : "";
})()`

// cutFigures are the figures under a ceiling that the edge of the screen cuts. A figure has an empty rim of up to
// a quarter of its picture.
const cutFigures = `[...document.querySelectorAll(".lintel img")].filter((i) => {
	const r = i.getBoundingClientRect();
	return i.checkVisibility() && (r.left < -r.width / 4 || r.right > innerWidth + r.width / 4);
}).map((i) => i.getAttribute("src"))`

// TestFramePages: at every width a page fits the screen, and nothing on it is too small to read or to press. Its
// head takes one row, and text is 20 px on a big screen. Nothing moves for a visitor who takes no motion.
func TestFramePages(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	for _, vp := range []viewport{
		{name: "frame-320", width: 320, height: 568, scale: 1, mobile: true},
		{name: "frame-375", width: 375, height: 667, scale: 1, mobile: true},
		{name: "frame-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "frame-701", width: 701, height: 900, scale: 1}, // the narrowest with the windows of a laptop
		{name: "frame-720", width: 720, height: 450, scale: 2}, // a laptop at 200 %
		{name: "frame-768", width: 768, height: 1024, scale: 1},
		{name: "frame-961", width: 961, height: 700, scale: 1}, // the narrowest with the clock and the spaces of a laptop
		{name: "frame-1024", width: 1024, height: 768, scale: 1},
		{name: "frame-1366", width: 1366, height: 768, scale: 1},
		{name: "frame-1440", width: 1440, height: 900, scale: 1}, // the narrowest head with its links
		{name: "frame-1920", width: 1920, height: 1080, scale: 1},
		{name: "frame-2560", width: 2560, height: 1440, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, path := range framedPages(t, s) {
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
				if got := eval[string](p, "the head", headRow); got != "" {
					t.Errorf("%s: %s", path, got)
				}
				if eval[bool](p, "chains", `[...document.querySelectorAll(".lintel")].some((l) => getComputedStyle(l).clipPath === "none")`) {
					t.Errorf("%s: the chains of a sign run over the ceiling", path)
				}
				if got := eval[[]string](p, "cut figures", cutFigures); len(got) > 0 {
					t.Errorf("%s: the edge of the screen cuts %q", path, got)
				}
				want := "16px"
				if vp.width >= 1920 {
					want = "20px"
				}
				if got := eval[string](p, "the text", `getComputedStyle(document.documentElement).fontSize`); got != want {
					t.Errorf("%s: the root is %s, want %s", path, got, want)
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

// TestFrameWindows: on every page in the frame a window that fills the screen leaves the taskbar in sight and
// at work, and one that somebody closed comes back from there. There is no second bar.
func TestFrameWindows(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	for _, vp := range []viewport{
		{name: "frame-windows-1440", width: 1440, height: 900, scale: 1},
		{name: "frame-windows-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, path := range append([]string{"/showcase", "/"}, framedPages(t, s)...) {
				openShowcase(p, s.origin+path)
				frameWindows(p, path)
			}
		})
	}
}

// frameWindows puts each window of the page in the tab through its states.
func frameWindows(p *tab, path string) {
	t, w := p.t, wbOf(p)
	t.Helper()
	const shown = `(() => { ` + jsWB + ` return WB.all().filter((w) => WB.shown(w) && WB.shown(WB.btn(WB.name(w), "min"))).map(WB.name); })()`
	for _, name := range eval[[]string](p, "the windows", shown) {
		what := path + ", " + name
		w.do("scroll to "+what, chromedp.Evaluate[chromedp.Void](`(() => { `+jsWB+` WB.win(`+jsString(name)+`).scrollIntoView({ block: "center" }); })()`))
		w.wait(what+" as it stays", `!WB.win(`+jsString(name)+`).classList.contains("waits")`, 10*time.Second) // the form for makers loads as one comes near
		pause(t.Context(), 200*time.Millisecond)
		if w.get("its buttons", `String(WB.shown(`+btn(name, "min")+`))`) == "false" {
			continue // on a phone the windows of the Showcase have none
		}
		// Filling the screen, by a double-click on the title: a phone has no button for it.
		w.dblclick("double-click on "+what, `WB.title(WB.win(`+jsString(name)+`))`)
		w.waitState(name, "max")
		w.expect(what+": the taskbar shown and inert, the menu inert, the head inert",
			`[WB.shown(document.querySelector("nav.task")), document.querySelector("nav.task").inert, document.querySelector("#menu").inert, document.querySelector("header").inert].join()`, "true,false,false,true")
		w.expect(what+": what stands in front of it", `(() => { const foot = document.querySelector("nav.task").getBoundingClientRect().top, over = [];
			const behind = [...document.querySelectorAll("[inert]")]; // elementFromPoint passes over what is inert
			behind.forEach((el) => { el.inert = false; });
			for (const x of [6, innerWidth / 2, innerWidth - 6]) for (const y of [4, foot / 2, foot - 4]) {
				const el = document.elementFromPoint(x, y);
				if (!WB.win(`+jsString(name)+`).contains(el)) over.push(el.tagName + "." + el.className);
			}
			behind.forEach((el) => { el.inert = true; });
			return over.join(); })()`, "")
		w.click("Start", `document.querySelector(".task .start")`)
		w.wait("the menu", `document.querySelector("#menu").matches(":popover-open")`, 3*time.Second)
		w.key("Escape", kb.Escape)
		w.wait("the menu away", `!document.querySelector("#menu").matches(":popover-open")`, 3*time.Second)
		if got := w.state(name); got != "max" {
			t.Errorf("%s: the Escape that closed the menu left the window %s", what, got)
		}
		w.key("Escape again", kb.Escape)
		w.waitState(name, "normal")

		w.click("Minimize "+name, btn(name, "min"))
		w.waitState(name, "min")
		w.expect(what+": a second bar", `String(!!document.querySelector(".taskbar, .task .reopen"))`, "false")
		w.click("Minimize again "+name, btn(name, "min"))
		w.waitState(name, "normal")

		w.click("Close "+name, btn(name, "close"))
		w.waitState(name, "closed")
		w.expect(what+": a second bar", `String(!!document.querySelector(".taskbar"))`, "false")
		w.expectOnTask(name)
		w.expect(what+": the way back on the screen", `(() => { const r = document.activeElement.getBoundingClientRect(); return String(r.left >= 0 && r.right <= innerWidth && r.height >= 24 && r.width >= 24); })()`, "true")
		p.snap("closed"+strings.ReplaceAll(path, "/", "-"), "")
		w.key("Enter", kb.Enter)
		w.waitState(name, "normal")
		w.expect(what+": its button", `String(!!document.querySelector(".task .reopen"))`, "false")
	}
	// Every window closed at once: each has a way back that one can press.
	names := eval[[]string](p, "the windows", shown)
	for _, name := range names {
		w.click("Close "+name, btn(name, "close"))
	}
	for _, f := range eval[[]string](p, "faults", pageFaults) {
		t.Errorf("%s with its windows closed: %s", path, f)
	}
	for _, name := range names {
		if w.state(name) == "closed" { // one place can bring back two
			w.do("bring back "+name, chromedp.Evaluate[chromedp.Void](`(() => { `+jsWB+` WB.task(`+jsString(name)+`).click(); })()`))
			w.waitState(name, "normal")
		}
	}
}

// TestFrameTaskbarInWindow: with the questions filling the screen, the taskbar's parts lead to places inside
// that window. A link of the Start menu to a part of the page that lies behind a window restores the page.
func TestFrameTaskbarInWindow(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "frame-taskbar", width: 1440, height: 900, scale: 1})
	w := wbOf(p)
	openShowcase(p, s.origin+"/security")
	const name = "SecurityFAQ.exe"
	w.click("Maximize", btn(name, "max"))
	w.waitState(name, "max")
	for _, part := range []string{"q-prompts", "q-governance", "community-rules"} {
		w.click(part, `document.querySelector('.task a[href="#`+part+`"]')`)
		p.wait("its button pressed in", `document.querySelector('.task a[aria-current="true"]').hash === "#`+part+`"`, 3*time.Second)
		if !eval[bool](p, "in sight", `(() => { const r = document.querySelector("#`+part+` h3").getBoundingClientRect(); return r.top >= 0 && r.bottom < innerHeight - 52; })()`) {
			t.Errorf("%s is out of sight", part)
		}
		if got := w.state(name); got != "max" {
			t.Errorf("the taskbar's %s left the window %s", part, got)
		}
	}
	p.snap("inside", "")
	w.key("Escape", kb.Escape)
	w.waitState(name, "normal")
	w.click("Close", btn(name, "close"))
	w.waitState(name, "closed")
	w.click("a part of the closed window", `document.querySelector('.task a[href="#q-prompts"]')`)
	w.waitState(name, "normal")
	p.wait("the part on the screen", `Math.abs(document.getElementById("q-prompts").getBoundingClientRect().top) < 60`, 3*time.Second)

	openShowcase(p, s.origin+"/")
	const network = "Global Compute Network"
	w.click("Maximize", btn(network, "max"))
	w.waitState(network, "max")
	w.click("Start", `document.querySelector(".task .start")`)
	w.wait("the menu", `document.querySelector("#menu").matches(":popover-open")`, 3*time.Second)
	w.click("How it works", `document.querySelector('#menu a[href$="#how-it-works"]')`)
	w.waitState(network, "normal")
}

// TestFrameTabs: the tabs of a window show one leaf at a time, in a group that a script adds later too.
func TestFrameTabs(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "frame-tabs", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/security")
	eval[bool](p, "tabs", `(() => {
		const body = document.querySelector("#security-actions .window-body");
		const tabs = document.createElement("div");
		tabs.className = "tabs small";
		tabs.dataset.tabs = "log";
		for (const word of ["one", "two"]) {
			const b = document.createElement("button"), leaf = document.createElement("p");
			b.type = "button";
			b.dataset.show = b.textContent = word;
			b.setAttribute("aria-pressed", String(word === "one"));
			tabs.append(b);
			leaf.dataset.leaf = "log:" + word;
			leaf.textContent = "leaf " + word;
			leaf.hidden = word !== "one";
			body.append(leaf);
		}
		body.prepend(tabs);
		window.sizes = 0;
		addEventListener("resize", () => window.sizes++);
		return true;
	})()`)
	const state = `[...document.querySelectorAll("[data-leaf]")].map((l) => l.checkVisibility()).join() + " " + [...document.querySelectorAll("[data-tabs] button")].map((b) => b.getAttribute("aria-pressed")).join()`
	if got := eval[string](p, "at first", state); got != "true,false true,false" {
		t.Errorf("at first %s", got)
	}
	p.click(`[data-show="two"]`)
	if got := eval[string](p, "the second", state); got != "false,true false,true" {
		t.Errorf("after a press on the second tab %s", got)
	}
	if eval[int](p, "resizes", `window.sizes`) == 0 {
		t.Error("a drawing in the leaf is not told that it has a size now")
	}
}

// TestFrameKit: what frame.css has ready for windows holds on a page that puts it to use. A window with a margin
// and a width of its own still fills the screen, a label is high enough to press, the line of a table runs under
// all its cells, and a status keeps its shape where the visitor's own colours replace ours.
func TestFrameKit(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "frame-kit", width: 1440, height: 900, scale: 1})
	w := wbOf(p)
	openShowcase(p, s.origin+"/security")
	eval[bool](p, "a kit", `(() => {
		const sheet = new CSSStyleSheet();
		sheet.replaceSync(".floor .desk .window { margin: 2rem 1rem; width: 30rem; max-width: 40rem; height: 20rem; max-height: 21rem; }");
		document.adoptedStyleSheets = [sheet];
		const add = (up, tag, cls, text) => { const e = document.createElement(tag); e.className = cls; e.textContent = text; up.append(e); return e; };
		const body = document.querySelector("#security-actions .window-body");
		add(add(body, "div", "field", ""), "label", "", "Name");
		const row = add(add(add(body, "table", "grid", ""), "tbody", "", ""), "tr", "", "");
		add(row, "th", "lead", "alpha");
		add(row, "td", "num", "120");
		for (const word of ["", "on", "off", "away", "tab", "bad"]) add(body, "span", "mark " + word, word);
		add(body, "pre", "console", "GET");
		return true;
	})()`)
	if h := eval[float64](p, "the label", `document.querySelector(".field label").getBoundingClientRect().height`); h < 24 {
		t.Errorf("a label is %.0f px high", h)
	}
	if got := eval[string](p, "the lines", `[...document.querySelectorAll(".grid tbody th, .grid tbody td")].map((c) => getComputedStyle(c).borderBottomWidth).join()`); got != "1px,1px" {
		t.Errorf("the line under a row is %s", got)
	}
	if got := eval[string](p, "the console", `getComputedStyle(document.querySelector("pre.console")).margin`); got != "0px" {
		t.Errorf("a console has a margin of %s", got)
	}
	const name = "Ready to join?"
	w.click("Maximize", btn(name, "max"))
	if got := eval[string](p, "the window", `(() => { const r = document.querySelector("#security-actions").getBoundingClientRect(); return [r.x, r.y, r.width, r.bottom].map(Math.round).join(); })()`); got != "0,0,1440,848" {
		t.Errorf("a window with a size of its own fills %s of the screen", got)
	}
	w.key("Escape", kb.Escape)
	w.waitState(name, "normal")

	p.do("the visitor's own colours", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "forced-colors", Value: "active"}}})
		return err
	}))
	if n := eval[int](p, "the shapes", `new Set([...document.querySelectorAll(".mark")].map((m) => { const s = getComputedStyle(m, "::before"); return s.backgroundColor + s.backgroundImage + s.content; })).size`); n != 6 {
		t.Errorf("five states and a status without one have %d shapes in the visitor's own colours", n)
	}
	p.click(".task .start")
	if eval[bool](p, "the page in the menu", `[getComputedStyle(document.querySelector("#menu")).backgroundColor, "rgba(0, 0, 0, 0)", "rgb(255, 255, 255)"].includes(getComputedStyle(document.querySelector("#menu a[aria-current]")).backgroundColor)`) {
		t.Error("the menu does not mark the page in the visitor's own colours")
	}
	p.snap("forced-colours", "")
}

// TestFramePause: Pause motion stops everything that moves on a page in the frame, and the next page is still
// from the start.
func TestFramePause(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	const running = `document.getAnimations().filter((a) => a.playState === "running").length`
	for _, path := range framedPages(t, s) {
		p := newTab(t, viewport{name: "frame-pause", width: 1440, height: 600, scale: 1}) // so low that every page has its street out of sight
		p.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
		openShowcase(p, s.origin+path)
		p.wait("something that moves", running+" > 0", 5*time.Second)
		p.wait("what nobody sees at rest", `[...document.querySelectorAll(".ground .pet")].every((i) => getComputedStyle(i).animationName === "pet" && getComputedStyle(i).animationPlayState === "paused")`, 3*time.Second)
		p.click(".tray .calm")
		p.wait("everything still", running+" === 0", 3*time.Second)
		openShowcase(p, s.origin+path)
		if n := eval[int](p, "motion", running); n != 0 {
			t.Errorf("%s: %d animations run on the page after a pause", path, n)
		}
		if got := eval[string](p, "the switch", `document.querySelector(".tray .calm").getAttribute("aria-pressed")`); got != "true" {
			t.Errorf("%s: the switch says %s after a pause", path, got)
		}
	}
}

// TestFrameMenu: the Start menu stands above its button with every place and its picture, on a phone and a low
// screen too, and the focus goes to its first line. Its pause and the taskbar's are one.
func TestFrameMenu(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	for _, vp := range []viewport{
		{name: "frame-menu-1440", width: 1440, height: 900, scale: 1},
		{name: "frame-menu-1024", width: 1024, height: 600, scale: 1},
		{name: "frame-menu-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, path := range framedPages(t, s) {
				openShowcase(p, s.origin+path)
				p.click(".task .start")
				p.wait("the menu", `document.querySelector("#menu").matches(":popover-open")`, 3*time.Second)
				p.wait("its pictures", `[...document.querySelectorAll("#menu a img")].every((i) => i.complete && i.naturalWidth > 0)`, 3*time.Second)
				got := eval[string](p, "the menu", `(() => {
					const m = document.querySelector("#menu"), r = m.getBoundingClientRect(), a = [...m.querySelectorAll("a")];
					const bad = a.filter((x) => !x.querySelector("img") || x.getBoundingClientRect().height < 24).map((x) => x.textContent);
					return [a.length, r.top >= 0 && r.bottom <= document.querySelector("nav.task").getBoundingClientRect().top, document.activeElement === a[0], bad.join()].join();
				})()`)
				if got != "16,true,true," {
					t.Errorf("%s: places, on the screen, focus on the first, those without a picture: %s", path, got)
				}
				p.snap("menu"+strings.ReplaceAll(path, "/", "-"), "")
				p.click("#menu .calm")
				p.wait("everything still", `document.documentElement.classList.contains("still") && [...document.querySelectorAll(".calm")].every((b) => b.getAttribute("aria-pressed") === "true")`, 3*time.Second)
				p.click("#menu .calm")
				p.do("close the menu", chromedp.KeyEvent(kb.Escape))
				p.wait("the menu away", `!document.querySelector("#menu").matches(":popover-open")`, 3*time.Second)
				if !eval[bool](p, "a Menu button", `document.querySelector(".menu-door").checkVisibility()`) {
					continue // the head has room for its links
				}
				p.click(".menu-door")
				p.wait("the menu under its button", `(() => { const m = document.querySelector("#menu"), r = m.getBoundingClientRect(), d = document.querySelector(".menu-door").getBoundingClientRect();
					return m.matches(":popover-open") && r.top >= d.bottom - 8 && r.top <= d.bottom + 24 && r.right <= innerWidth && r.right >= d.left; })()`, 3*time.Second)
				p.snap("menu-from-the-head"+strings.ReplaceAll(path, "/", "-"), "")
			}
		})
	}
}

// TestFrameOneAnswer: a page asks the gateway for its settings once, whoever wants them.
func TestFrameOneAnswer(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "frame-settings", width: 1440, height: 900, scale: 1})
	for _, path := range append([]string{"/", "/showcase"}, framedPages(t, s)...) {
		p.do("leave the page", chromedp.Navigate("about:blank"))
		p.mu.Lock()
		p.urls = nil
		p.mu.Unlock()
		p.do("open "+path, chromedp.Navigate(s.origin+path))
		p.wait("the settings", `!!window.CTFrame && performance.getEntriesByType("resource").some((r) => r.name.endsWith("/api/site"))`, 10*time.Second)
		p.do("ask again", chromedp.Evaluate[chromedp.Void](`CT.siteInfo()`, chromedp.EvalAwaitPromise))
		pause(t.Context(), 300*time.Millisecond)
		p.mu.Lock()
		n := 0
		for _, u := range p.urls {
			if strings.HasSuffix(u, "/api/site") {
				n++
			}
		}
		p.mu.Unlock()
		if n != 1 {
			t.Errorf("%s asks for the site's settings %d times", path, n)
		}
	}
}

// TestFrameTwo: the 2 of the pixel font is open where an 8 is closed, at every weight. With a hook there it read as
// an 8: "MBP M5 32GB" as 38GB, and the second place on the podium as the eighth.
func TestFrameTwo(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "frame-two", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/security")
	// Whether there is ink in the right-hand stroke of a figure: in its lower half, and in its upper one.
	const ink = `(async (figure, weight) => {
		await document.fonts.load(weight + " 100px 'Pixelify CT'", figure);
		const c = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
		c.canvas.width = c.canvas.height = 100;
		c.font = weight + " 100px 'Pixelify CT'";
		c.fillText(figure, 0, 80);
		return [65, 35].map((y) => c.getImageData(47, y, 1, 1).data[3] > 128 ? "ink" : "open").join(" ");
	})`
	for _, weight := range []string{"400", "500", "700"} {
		for figure, want := range map[string]string{"2": "open ink", "8": "ink ink"} {
			if got := run(p, "the figure "+figure, chromedp.Evaluate[string](ink+`("`+figure+`", `+weight+`)`, chromedp.EvalAwaitPromise)); got != want {
				t.Errorf("the right-hand stroke of a %s at weight %s is %s, want %s", figure, weight, got, want)
			}
		}
	}
	p.finish(s)
}

// TestFrameLigatures: the pixel font joins f and i into something that reads as an A, so "first" became "Arst". On
// every page in the frame its letters stand apart, in what a sheet writes before and after an element too, and
// after a font shorthand, which turns the joining on again.
func TestFrameLigatures(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "frame-letters", width: 1440, height: 900, scale: 1})
	for _, path := range append([]string{"/", "/showcase", "/showcase/box-fighters", "/hero/sevslaptop"}, framedPages(t, s)...) {
		openShowcase(p, s.origin+path)
		if path == "/showcase" { // the form for makers loads as one comes near
			eval[bool](p, "the form for makers", `(document.querySelector("#add").scrollIntoView({ behavior: "instant" }), true)`)
			p.wait("the form for makers", `!document.querySelector("#add").classList.contains("waits")`, 10*time.Second)
		}
		got := eval[struct {
			Seen   int
			Joined []string
			Widths []float64
		}](p, "the letters", `(() => {
			const joined = new Set();
			let seen = 0;
			const look = (el, part, name) => {
				const cs = getComputedStyle(el, part);
				if (!/^"?Pixelify/.test(cs.fontFamily)) return;
				seen++;
				if (cs.fontVariantLigatures !== "none") joined.add(name + (part || ""));
			};
			for (const el of document.body.querySelectorAll("*")) for (const part of [null, "::before", "::after", "::placeholder", "::file-selector-button"]) look(el, part, el.tagName.toLowerCase() + "." + [...el.classList].join("."));
			// A part that a sheet still to come writes with a shorthand.
			const sheet = new CSSStyleSheet();
			sheet.replaceSync('.probe::before { content: "fi"; font: 40px var(--pixel); }');
			document.adoptedStyleSheets = [sheet];
			const probe = document.createElement("p"), wide = (html, css) => {
				const e = document.createElement("span");
				e.textContent = html;
				e.style.cssText = "position: absolute; white-space: nowrap; font: 40px var(--pixel);" + css;
				document.querySelector("#main").append(e);
				const w = e.getBoundingClientRect().width;
				e.remove();
				return w;
			};
			probe.className = "probe";
			document.querySelector("#main").append(probe);
			look(probe, "::before", "a part to come");
			const widths = [wide("fi", ""), wide("f", "") + wide("i", ""), wide("fi", "font-variant-ligatures: normal !important")];
			probe.remove();
			document.adoptedStyleSheets = [];
			return { Seen: seen, Joined: [...joined], Widths: widths };
		})()`)
		if len(got.Joined) > 0 {
			t.Errorf("%s: the letters may join in %q", path, got.Joined)
		}
		if got.Seen < 10 {
			t.Errorf("%s: the test saw %d parts in the pixel font", path, got.Seen)
		}
		if len(got.Widths) != 3 || math.Abs(got.Widths[0]-got.Widths[1]) > 0.5 || math.Abs(got.Widths[2]-got.Widths[0]) < 1 {
			t.Errorf("%s: fi is as wide as %v; want f and i beside each other, and another width where they join", path, got.Widths)
		}
	}
}
