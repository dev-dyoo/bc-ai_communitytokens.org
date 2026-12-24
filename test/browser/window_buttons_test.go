package browser

// The title-bar buttons in headless Chrome: minimize, maximize and close on every window of the
// landing page, the dashboard and the messenger; the taskbar of minimized and closed windows; the
// keyboard and the focus; the map and charts redrawn at a maximized window's size; the dashboard's
// polls and the messenger's answers going on while a window is rolled up or closed; and the look
// of each page with every window normal. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestWindow' ./test/browser/
//
// TestWindowLook compares each page as served with the same page whose shared script is answered
// empty, pixel for pixel. With CT_LOOK_SAVE=<dir> it also saves its shots and geometry there, and
// with CT_LOOK_COMPARE=<dir> it compares them with the shots an earlier build saved there: the
// before-and-after check of a change to the window chrome.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// jsWB is the tests' view of the window chrome, by window title: a window, its parts, its state as
// a reader sees it on the screen, the taskbar's buttons, and where the focus is.
const jsWB = `const WB = {
	all: () => [...document.querySelectorAll(".window")].filter((w) => w.querySelector(":scope > .titlebar")),
	title: (w) => w.querySelector(":scope > .titlebar :is(h1, h2, .title)"),
	name: (w) => WB.title(w).textContent.trim(),
	win: (name) => WB.all().find((w) => WB.name(w) === name),
	body: (w) => w.querySelector(":scope > .window-body"),
	btn: (name, kind) => WB.win(name).querySelector(":scope > .titlebar button.tb-" + kind),
	face: (name, kind) => WB.btn(name, kind).firstElementChild,
	bar: () => document.querySelector(".taskbar"),
	shown: (el) => !!el && el.getClientRects().length > 0,
	task: (name) => [...(WB.bar() ? WB.bar().querySelectorAll("button") : [])].find((b) => b.textContent.trim() === name),
	tasks: () => WB.shown(WB.bar()) ? [...WB.bar().querySelectorAll("button")].map((b) => b.textContent.trim()) : [],
	fixed: (el) => { for (let e = el; e; e = e.parentElement) if (getComputedStyle(e).position === "fixed") return true; return false; },
	state: (name) => {
		const w = WB.win(name);
		if (!w) return "missing";
		if (!WB.shown(w)) return "closed";
		const r = w.getBoundingClientRect();
		const bottom = WB.shown(WB.bar()) ? WB.bar().getBoundingClientRect().top : innerHeight;
		if (getComputedStyle(w).position === "fixed" && Math.abs(r.left) < 0.5 && Math.abs(r.top) < 0.5 &&
			Math.abs(r.width - innerWidth) < 0.5 && Math.abs(r.bottom - bottom) < 0.5) return "max";
		if (!WB.shown(WB.body(w))) return "min";
		return "normal";
	},
	states: () => WB.all().map((w) => WB.name(w) + "=" + WB.state(WB.name(w))).join(", "),
	focus: () => {
		const a = document.activeElement;
		if (!a || a === document.body) return "body";
		return a.tagName.toLowerCase() + ":" + (a.getAttribute("aria-label") || a.textContent.trim()).slice(0, 60);
	},
	top: (name) => { const r = WB.win(name).getBoundingClientRect(); return Math.round(r.top + scrollY) + "," + Math.round(r.left + scrollX); },
};`

// wbPage is what the window checks need of a tab: its context, its size and its test.
type wbPage struct {
	t      *testing.T
	ctx    context.Context
	name   string
	width  int64
	height int64
	mobile bool
}

func wbOf(p *tab) *wbPage {
	return &wbPage{t: p.t, ctx: p.ctx, name: p.vp.name, width: p.vp.width, height: p.vp.height, mobile: p.vp.mobile}
}

func wbOfChat(p *chatTab) *wbPage {
	return &wbPage{t: p.t, ctx: p.ctx, name: p.vp.name, width: p.vp.width, height: p.vp.height, mobile: p.vp.mobile}
}

// get runs expr with WB in scope and returns its value: a string as it is, anything else as JSON.
func (w *wbPage) get(what, expr string) string {
	w.t.Helper()
	v, err := chromedp.Run(w.ctx, chromedp.Evaluate[string](`(() => { `+jsWB+`
		const v = (`+expr+`); return typeof v === "string" ? v : JSON.stringify(v); })()`))
	if err != nil {
		w.t.Fatalf("%s: %v", what, err)
	}
	return v
}

// list runs expr, which gives an array of strings: the problems a check found.
func (w *wbPage) list(what, expr string) []string {
	w.t.Helper()
	var out []string
	if err := json.Unmarshal([]byte(w.get(what, expr)), &out); err != nil {
		w.t.Fatalf("%s: %v", what, err)
	}
	return out
}

func (w *wbPage) do(what string, steps ...chromedp.Action[chromedp.Void]) {
	w.t.Helper()
	if err := chromedp.Do(w.ctx, steps...); err != nil {
		w.t.Fatalf("%s: %v", what, err)
	}
}

// wait polls predicate, with WB in scope, until it is true, for at most d.
func (w *wbPage) wait(what, predicate string, d time.Duration) {
	w.t.Helper()
	deadline := time.Now().Add(d)
	var err error
	for {
		_, err = chromedp.Run(w.ctx, chromedp.Poll[chromedp.Void](`(() => { `+jsWB+` return !!(`+predicate+`); })()`,
			chromedp.WithPollingInterval(50*time.Millisecond), chromedp.WithPollingTimeout(time.Until(deadline))))
		if err == nil || !strings.Contains(err.Error(), "Cannot find context") || time.Now().After(deadline) {
			break
		}
		pause(w.t.Context(), 50*time.Millisecond)
	}
	if err != nil {
		w.t.Fatalf("%s: waiting %v for %s: %v; windows %s; taskbar %s; focus %s; page %s", w.name, d, what, err,
			w.get("states", "WB.states()"), w.get("taskbar", "WB.tasks()"), w.get("focus", "WB.focus()"),
			w.get("page", `JSON.stringify([...document.querySelectorAll("#dash-status, #status")].map((s) => s.textContent)) +
				", fonts " + document.fonts.status + ", " + [...document.images].filter((i) => !i.complete).length + " images loading, " +
				document.querySelectorAll('#net-svg .node[data-status="online"]').length + " computers online"`))
	}
}

// open loads a page and waits until ready is true and the fonts and images are in.
func (w *wbPage) open(u, ready string) {
	w.t.Helper()
	w.do("open "+u, chromedp.Navigate(u))
	w.wait("the page at "+u, `document.fonts.status === "loaded" && [...document.images].every((i) => i.complete) && (`+ready+`)`,
		15*time.Second)
}

// point brings the element expr names onto the screen, as a reader would: it scrolls the page to
// it unless it is fixed there, and swipes the taskbar to a button of it. It returns its centre.
func (w *wbPage) point(what, expr string) (float64, float64) {
	w.t.Helper()
	var xy []float64
	got := w.get(what, `(() => { const el = `+expr+`, bar = el.closest(".taskbar");
		if (!WB.fixed(el)) el.scrollIntoView({ block: "center", inline: "nearest" });
		if (bar) {
			const r = el.getBoundingClientRect(), b = bar.getBoundingClientRect();
			if (r.left < b.left) bar.scrollLeft -= b.left - r.left + 6;
			if (r.right > b.right) bar.scrollLeft += r.right - b.right + 6;
		}
		const r = el.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; })()`)
	if err := json.Unmarshal([]byte(got), &xy); err != nil || len(xy) != 2 {
		w.t.Fatalf("%s: %s (%v)", what, got, err)
	}
	return xy[0], xy[1]
}

func (w *wbPage) click(what, expr string) {
	w.t.Helper()
	x, y := w.point(what, expr)
	w.do(what, chromedp.MouseClickXY(x, y))
}

func (w *wbPage) dblclick(what, expr string) {
	w.t.Helper()
	x, y := w.point(what, expr)
	w.do(what, chromedp.MouseClickXY(x, y), chromedp.MouseClickXY(x, y, chromedp.ClickCount(2)))
}

// pressHere clicks the element expr names, or double-clicks it when twice is set, where it stands
// on the screen: the page stays where it is. The element must be on the screen.
func (w *wbPage) pressHere(what, expr string, twice bool) {
	w.t.Helper()
	var xy []float64
	got := w.get(what, `(() => { const r = (`+expr+`).getBoundingClientRect(), x = r.left + r.width / 2, y = r.top + r.height / 2;
		return x >= 0 && y >= 0 && x < innerWidth && y < innerHeight ? [x, y] : "off the screen at " + Math.round(x) + ", " + Math.round(y); })()`)
	if err := json.Unmarshal([]byte(got), &xy); err != nil || len(xy) != 2 {
		w.t.Fatalf("%s: %s: %s (%v)", w.name, what, got, err)
	}
	steps := []chromedp.Action[chromedp.Void]{chromedp.MouseClickXY(xy[0], xy[1])}
	if twice {
		steps = append(steps, chromedp.MouseClickXY(xy[0], xy[1], chromedp.ClickCount(2)))
	}
	w.do(what, steps...)
}

func (w *wbPage) key(what, k string) {
	w.t.Helper()
	w.do(what, chromedp.KeyEvent(k))
}

// wheel turns the mouse wheel over the element expr names.
func (w *wbPage) wheel(what, expr string, dy float64) {
	w.t.Helper()
	x, y := w.point(what, expr)
	// CDP wants both deltas and the parameters leave out a zero one, so the wheel also turns 1 px
	// sideways, where nothing on the pages scrolls.
	w.do(what, chromedp.MouseEvent(chromedp.MouseWheel, x, y, func(p *input.DispatchMouseEventParams) { p.DeltaX, p.DeltaY = 1, dy }))
}

func btn(name, kind string) string { return `WB.btn(` + jsString(name) + `, "` + kind + `")` }

func (w *wbPage) state(name string) string {
	w.t.Helper()
	return w.get("state of "+name, `WB.state(`+jsString(name)+`)`)
}

func (w *wbPage) waitState(name, want string) {
	w.t.Helper()
	w.wait(name+" "+want, `WB.state(`+jsString(name)+`) === "`+want+`"`, 3*time.Second)
}

func (w *wbPage) expect(what, expr, want string) {
	w.t.Helper()
	if got := w.get(what, expr); got != want {
		w.t.Errorf("%s: %s is %q, want %q", w.name, what, got, want)
	}
}

func (w *wbPage) expectTasks(want ...string) {
	w.t.Helper()
	if want == nil {
		want = []string{}
	}
	b, _ := json.Marshal(want)
	w.expect("the taskbar", "WB.tasks()", string(b))
}

func (w *wbPage) expectFocus(want string) {
	w.t.Helper()
	w.expect("the focus", "WB.focus()", want)
}

// face is the drawn button's size in rem and its bevel, as the page drew it before the buttons
// worked.
type face struct {
	w, h  float64
	bevel string // the border colours: top right bottom left
}

var (
	siteFace      = face{1.45, 1.3, "rgb(255, 255, 255) rgb(0, 0, 0) rgb(0, 0, 0) rgb(255, 255, 255)"}
	messengerFace = face{1.35, 1.2, "rgb(255, 255, 255) rgb(64, 64, 64) rgb(64, 64, 64) rgb(255, 255, 255)"}
)

// checkChrome checks every window's three buttons: plain buttons with their labels, Minimize's
// state and the body it controls, a hit area of at least 24 by 24 px that no other control
// shares, and the drawn face at its Win98 size and bevel; and that the taskbar is away.
func (w *wbPage) checkChrome(windows int, f face) {
	w.t.Helper()
	for _, p := range w.list("window buttons", `(() => {
		const out = [];
		if (WB.all().length !== `+strconv.Itoa(windows)+`) out.push(WB.all().length + " windows");
		for (const win of WB.all()) {
			const name = WB.name(win);
			const btns = [...win.querySelector(":scope > .titlebar").querySelectorAll("button")];
			const got = btns.map((b) => b.getAttribute("aria-label")).join("|");
			if (got !== ["Minimize ", "Maximize ", "Close "].map((v) => v + name).join("|")) out.push(name + ": buttons " + got);
			for (const b of btns) {
				if (b.type !== "button" || b.closest("[aria-hidden]") || b.tabIndex !== 0 || b.disabled)
					out.push(name + ": " + b.getAttribute("aria-label") + " is not a plain button");
			}
			const min = btns[0], body = WB.body(win);
			if (!min || min.getAttribute("aria-expanded") !== "true" || !body.id || min.getAttribute("aria-controls") !== body.id)
				out.push(name + ": Minimize has aria-expanded " + (min && min.getAttribute("aria-expanded")) + ", aria-controls " +
					(min && min.getAttribute("aria-controls")) + ", body id " + body.id);
		}
		if (WB.tasks().length) out.push("the taskbar shows " + WB.tasks());
		return out;
	})()`) {
		w.t.Errorf("%s: %s", w.name, p)
	}
	rem := `parseFloat(getComputedStyle(document.documentElement).fontSize)`
	// The hit area is measured where the browser hits it: from the face's centre outwards in each
	// direction, the farthest point (to 0.01 px) that still reaches this button and no other; then
	// the corners of that rectangle must reach it too.
	for _, p := range w.list("hit areas and faces", `(() => {
		const out = [], rem = `+rem+`;
		for (const b of document.querySelectorAll(".titlebar button")) {
			if (!WB.shown(b)) continue;
			b.scrollIntoView({ block: "center" });
			const name = b.getAttribute("aria-label"), f = b.firstElementChild.getBoundingClientRect();
			const cx = f.left + f.width / 2, cy = f.top + f.height / 2;
			const mine = (x, y) => { const h = document.elementFromPoint(x, y); return !!h && h.closest("button") === b; };
			const reach = (dx, dy) => { let lo = 0, hi = 20; for (let i = 0; i < 12; i++) { const m = (lo + hi) / 2; if (mine(cx + dx * m, cy + dy * m)) lo = m; else hi = m; } return lo; };
			const l = reach(-1, 0), r = reach(1, 0), u = reach(0, -1), d = reach(0, 1);
			if (l + r < 24 || u + d < 24) out.push(name + ": hit area " + (l + r).toFixed(2) + "x" + (u + d).toFixed(2));
			for (const [x, y] of [[cx - l + 0.1, cy - u + 0.1], [cx + r - 0.1, cy - u + 0.1], [cx - l + 0.1, cy + d - 0.1], [cx + r - 0.1, cy + d - 0.1]]) {
				if (!mine(x, y)) out.push(name + ": the corner (" + x.toFixed(1) + ", " + y.toFixed(1) + ") of its hit area reaches something else");
			}
			const fc = b.firstElementChild, fr = fc ? fc.getBoundingClientRect() : null, cs = fc ? getComputedStyle(fc) : null;
			if (!fc || Math.abs(fr.width - `+fmt.Sprint(f.w)+` * rem) > 0.05 || Math.abs(fr.height - `+fmt.Sprint(f.h)+` * rem) > 0.05)
				out.push(name + ": face " + (fr ? fr.width.toFixed(2) + "x" + fr.height.toFixed(2) : "missing") + " at rem " + rem);
			else {
				const bevel = [cs.borderTopColor, cs.borderRightColor, cs.borderBottomColor, cs.borderLeftColor].join(" ");
				if (bevel !== `+jsString(f.bevel)+`) out.push(name + ": bevel " + bevel);
				if (cs.backgroundColor !== "rgb(192, 192, 192)") out.push(name + ": face " + cs.backgroundColor);
				for (const cs of [getComputedStyle(b), getComputedStyle(b, "::after")])
					if (cs.backgroundColor !== "rgba(0, 0, 0, 0)" || parseFloat(cs.borderTopWidth) > 0) out.push(name + ": hit area drawn " + cs.backgroundColor);
			}
		}
		return out;
	})()`) {
		w.t.Errorf("%s: %s", w.name, p)
	}
}

// checkMotion checks that nothing about the windows or the taskbar moves, with or without reduced
// motion.
func (w *wbPage) checkMotion() {
	w.t.Helper()
	for _, motion := range []string{"no-preference", "reduce"} {
		w.do("motion "+motion, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, motion) }))
		for _, p := range w.list("motion", `[...document.querySelectorAll(".window, .window > *, .titlebar button, .titlebar button > *, .taskbar, .taskbar button")]
			.map((el) => [el, getComputedStyle(el)]).filter(([, cs]) => cs.animationName !== "none" || cs.transitionDuration.split(",").some((d) => parseFloat(d) > 0))
			.map(([el, cs]) => el.className + ": " + cs.animationName + " " + cs.transitionDuration)`) {
			w.t.Errorf("%s, %s: %s moves", w.name, motion, p)
		}
	}
}

// checkFocusRing tabs to a button and checks its focus ring: dotted black, drawn on the grey face
// inside its bevel, where the navy title bar cannot hide it.
func (w *wbPage) checkFocusRing(name string) {
	w.t.Helper()
	w.focusTitle(name)
	w.key("Tab to Minimize", kb.Tab)
	w.expectFocus("button:Minimize " + name)
	w.expect("the focus ring", `(() => { const b = document.activeElement, f = getComputedStyle(b.firstElementChild);
		return [b.matches(":focus-visible"), getComputedStyle(b).outlineStyle, f.outlineStyle, f.outlineColor,
			parseFloat(f.outlineWidth) >= 1, -parseFloat(f.outlineOffset) >= parseFloat(f.outlineWidth), f.backgroundColor].join(" "); })()`,
		"true none dotted rgb(0, 0, 0) true true rgb(192, 192, 192)")
}

// focusTitle puts the focus on a window's title, so the next Tab reaches its first button.
func (w *wbPage) focusTitle(name string) {
	w.t.Helper()
	w.get("focus the title of "+name, `(() => { const t = WB.title(WB.win(`+jsString(name)+`)); t.setAttribute("tabindex", "-1");
		t.focus({ preventScroll: true }); return ""; })()`)
}

// minimizeWalk rolls a window up with its Minimize button and down again: in place, its title bar
// alone, Minimize saying so, the taskbar holding its button while it is rolled up.
func (w *wbPage) minimizeWalk(name string) {
	w.t.Helper()
	n := jsString(name)
	frame := `(() => { const win = WB.win(` + n + `), r = win.getBoundingClientRect(), b = win.querySelector(":scope > .titlebar").getBoundingClientRect();
		return WB.top(` + n + `) + " " + Math.round(r.height - b.height); })()`
	before := w.get("frame", frame)
	w.click("minimize "+name, btn(name, "min"))
	w.waitState(name, "min")
	top, rest, _ := strings.Cut(w.get("frame", frame), " ")
	if t0, _, _ := strings.Cut(before, " "); top != t0 {
		w.t.Errorf("%s: %s moved from %s to %s when minimized", w.name, name, t0, top)
	}
	if px, _ := strconv.Atoi(rest); px > 12 {
		w.t.Errorf("%s: minimized, %s is %d px taller than its title bar", w.name, name, px)
	}
	w.expect("Minimize's aria-expanded", btn(name, "min")+`.getAttribute("aria-expanded")`, "false")
	w.expectTasks(name)
	w.expectFocus("button:Minimize " + name)
	w.click("minimize "+name+" again", btn(name, "min"))
	w.waitState(name, "normal")
	w.expect("the frame after", frame, before)
	w.expect("Minimize's aria-expanded", btn(name, "min")+`.getAttribute("aria-expanded")`, "true")
	w.expectTasks()
	w.expectFocus("button:Minimize " + name)

	// The taskbar button restores it too, and the focus goes to its title.
	w.click("minimize "+name, btn(name, "min"))
	w.waitState(name, "min")
	w.click("the taskbar's "+name, `WB.task(`+n+`)`)
	w.waitState(name, "normal")
	w.expectTasks()
	w.expectFocus(w.get("title", `(() => { const t = WB.title(WB.win(`+n+`)); return t.tagName.toLowerCase() + ":" + t.textContent.trim(); })()`))
}

// closeWalk closes two windows, a before b on the page: each leaves the page, the focus goes to its
// taskbar button, the taskbar lists them in page order, and each comes back where it was.
func (w *wbPage) closeWalk(a, b string) {
	w.t.Helper()
	topA, topB := w.get("place", `WB.top(`+jsString(a)+`)`), w.get("place", `WB.top(`+jsString(b)+`)`)
	w.click("close "+b, btn(b, "close"))
	w.waitState(b, "closed")
	w.expectFocus("button:" + b)
	w.expectTasks(b)
	w.click("close "+a, btn(a, "close"))
	w.waitState(a, "closed")
	w.expectFocus("button:" + a)
	w.expectTasks(a, b)
	w.key("Enter on the taskbar's "+a, kb.Enter)
	w.waitState(a, "normal")
	w.expectFocus(w.titleOf(a))
	w.expectTasks(b)
	w.click("the taskbar's "+b, `WB.task(`+jsString(b)+`)`)
	w.waitState(b, "normal")
	w.expectFocus(w.titleOf(b))
	w.expectTasks()
	w.expect("where "+a+" came back", `WB.top(`+jsString(a)+`)`, topA)
	w.expect("where "+b+" came back", `WB.top(`+jsString(b)+`)`, topB)
}

func (w *wbPage) titleOf(name string) string {
	w.t.Helper()
	return w.get("title of "+name, `(() => { const t = WB.title(WB.win(`+jsString(name)+`)); return t.tagName.toLowerCase() + ":" + t.textContent.trim(); })()`)
}

// maximizeWalk maximizes a window with its button: it covers the screen above the page, its
// button turns to Restore, the page behind is out of reach and does not scroll, and Escape, the
// Restore button and a double-click on the title bar each restore it. When scrolls is set, the
// window's body is taller than the screen, and the wheel must scroll it.
func (w *wbPage) maximizeWalk(name string, scrolls bool) {
	w.t.Helper()
	n := jsString(name)
	glyph := `getComputedStyle(WB.face(` + n + `, "max"), "::before").content + getComputedStyle(WB.face(` + n + `, "max"), "::after").content`
	normalGlyph := w.get("the Maximize glyph", glyph)
	x, y := w.point("maximize "+name, btn(name, "max"))
	sy := w.get("page scroll", `String(scrollY)`)
	w.do("maximize "+name, chromedp.MouseClickXY(x, y))
	w.waitState(name, "max")
	w.expect("the page's scroll behind the maximized window", `String(scrollY)`, sy)
	w.expect("the button's label", btn(name, "max")+`.getAttribute("aria-label")`, "Restore "+name)
	if w.get("the Restore glyph", glyph) == normalGlyph {
		w.t.Errorf("%s: maximized, %s's button keeps the Maximize glyph", w.name, name)
	}
	w.expectFocus("button:Restore " + name)
	w.expect("controls behind the window that are in reach", `[...document.querySelectorAll("a[href], button, input, select, textarea, [tabindex]")]
		.filter((el) => !WB.win(`+n+`).contains(el) && !el.closest(".taskbar") && !el.closest("[inert]") && WB.shown(el))
		.map((el) => el.outerHTML.slice(0, 60))`, "[]")
	// The wheel scrolls the window's body; the page behind it stays where it was.
	scrollable := w.get("body scrolls", `(() => { const b = WB.body(WB.win(`+n+`)); return String(b.scrollHeight > b.clientHeight + 1); })()`)
	// The wheel turns over the body's first part that scrolls nothing of its own: over a transcript
	// it would scroll the transcript, and a status line that wraps moves where the body's middle is.
	w.wheel("the wheel over "+name, `([...WB.body(WB.win(`+n+`)).children].find((e) => e.offsetHeight > 0 && e.scrollHeight <= e.clientHeight + 1) || WB.body(WB.win(`+n+`)))`, 1500)
	pause(w.t.Context(), 400*time.Millisecond)
	w.expect("the page's scroll under the wheel", `String(scrollY)`, sy)
	if scrollable == "true" {
		w.expect("the body's scroll under the wheel", `String(WB.body(WB.win(`+n+`)).scrollTop > 0)`, "true")
	}
	if scrolls && scrollable != "true" {
		w.t.Errorf("%s: maximized, %s's body does not scroll, so the wheel check proves less", w.name, name)
	}
	w.key("Escape", kb.Escape)
	w.waitState(name, "normal")
	w.expect("the button's label", btn(name, "max")+`.getAttribute("aria-label")`, "Maximize "+name)
	w.expectFocus("button:Maximize " + name)
	w.expect("inert elements", `String(document.querySelectorAll("[inert]").length)`, "0")
	w.expect("the page's scroll after Restore", `String(scrollY)`, sy)
	w.expect("the Maximize glyph", glyph, normalGlyph)

	w.click("maximize "+name, btn(name, "max"))
	w.waitState(name, "max")
	w.click("restore "+name, btn(name, "max"))
	w.waitState(name, "normal")
	w.expectFocus("button:Maximize " + name)

	w.dblclick("double-click "+name+"'s title bar", `WB.title(WB.win(`+n+`))`)
	w.waitState(name, "max")
	w.dblclick("double-click "+name+"'s title bar again", `WB.title(WB.win(`+n+`))`)
	w.waitState(name, "normal")
	w.expect("text selected by the double-clicks", `String(getSelection())`, "")
}

// maximizeAtEnd maximizes a window with the page scrolled to its end, where the page is shorter
// without the window in it, and restores it with Escape, the Restore button and a double-click on
// its title bar. While the window is maximized the browser scrolls the shorter page behind it up
// to its new end, out of sight; once restored, the page is back where it was and the window where
// it stood on the screen. Minimize and Close on the maximized window leave the page scrolled where
// they leave it from a normal window.
func (w *wbPage) maximizeAtEnd(name string) {
	w.t.Helper()
	n := jsString(name)
	// Scroll as far toward the end of the page as keeps this window's title bar on screen. When the
	// window and footer fit inside the viewport this reaches the very end; on a phone, where they
	// exceed viewport height, it puts the title bar near the top while maximizing still shortens
	// the page behind the window past scrollY.
	toEnd := `(() => { const r = WB.win(` + n + `).querySelector(":scope > .titlebar").getBoundingClientRect(); ` +
		`const maxY = Math.max(0, document.documentElement.scrollHeight - innerHeight); ` +
		`const topY = Math.max(0, Math.floor(r.top + scrollY) - 8); ` +
		`scrollTo({ top: Math.min(maxY, topY), behavior: "instant" }); return ""; })()`
	const scroll = `String(Math.round(scrollY))`
	place := `(() => { const r = WB.win(` + n + `).querySelector(":scope > .titlebar").getBoundingClientRect();
		return "page at " + Math.round(scrollY) + ", title bar at " + Math.round(r.top); })()`
	title := `WB.title(WB.win(` + n + `))`
	for _, how := range []string{"Escape", "Restore", "a double-click"} {
		w.get("scroll to the end", toEnd)
		before := w.get("the window's place", place)
		if how == "a double-click" {
			w.pressHere("double-click "+name+"'s title bar", title, true)
		} else {
			w.pressHere("maximize "+name, btn(name, "max"), false)
		}
		w.waitState(name, "max")
		switch how {
		case "Escape":
			w.key("Escape", kb.Escape)
		case "Restore":
			w.pressHere("restore "+name, btn(name, "max"), false)
		default:
			w.pressHere("double-click "+name+"'s title bar again", title, true)
		}
		w.waitState(name, "normal")
		w.expect(name+"'s place at the page's end, restored with "+how, place, before)
	}
	for _, kind := range []string{"min", "close"} {
		want := map[string]string{"min": "min", "close": "closed"}[kind]
		w.get("scroll to the end", toEnd)
		w.pressHere(kind+" "+name, btn(name, kind), false)
		w.waitState(name, want)
		direct := w.get("the page's scroll", scroll)
		w.click("the taskbar's "+name, `WB.task(`+n+`)`)
		w.waitState(name, "normal")
		w.get("scroll to the end", toEnd)
		w.pressHere("maximize "+name, btn(name, "max"), false)
		w.waitState(name, "max")
		w.pressHere(kind+" maximized "+name, btn(name, kind), false)
		w.waitState(name, want)
		w.expect("the page's scroll after "+kind+" on maximized "+name+" at the page's end", scroll, direct)
		w.click("the taskbar's "+name, `WB.task(`+n+`)`)
		w.waitState(name, "normal")
	}
}

// doubleClickWalk double-clicks each kind of window button, as a reader used to double-clicking
// might, and each acts once and keeps the focus where one click puts it. b stands under a, so b's
// Close button moves up under the pointer when a closes: Close takes a off the page and leaves b
// open. b's taskbar button moves under the pointer when a's goes: a's brings a back and leaves b
// closed. Minimize leaves a rolled up. Maximize leaves the site head maximized; its Restore button
// comes up under the pointer on the dashboard and on a phone.
func (w *wbPage) doubleClickWalk(a, b, head string) {
	w.t.Helper()
	w.dblclick("double-click Close on "+a, btn(a, "close"))
	w.waitState(a, "closed")
	w.expect("the state of "+b+" after a double-click on Close on "+a, `WB.state(`+jsString(b)+`)`, "normal")
	w.expectTasks(a)
	w.expectFocus("button:" + a)
	w.click("close "+b, btn(b, "close"))
	w.waitState(b, "closed")
	w.expectTasks(a, b)
	w.dblclick("double-click the taskbar's "+a, `WB.task(`+jsString(a)+`)`)
	w.waitState(a, "normal")
	w.expect("the state of "+b+" after a double-click on the taskbar's "+a, `WB.state(`+jsString(b)+`)`, "closed")
	w.expectTasks(b)
	w.expectFocus(w.titleOf(a))
	w.click("the taskbar's "+b, `WB.task(`+jsString(b)+`)`)
	w.waitState(b, "normal")
	w.expectTasks()

	w.dblclick("double-click Minimize on "+a, btn(a, "min"))
	w.waitState(a, "min")
	w.expect("the state of "+a+" after a double-click on Minimize", `WB.state(`+jsString(a)+`)`, "min")
	w.expectFocus("button:Minimize " + a)
	w.click("minimize "+a+" again", btn(a, "min"))
	w.waitState(a, "normal")

	w.dblclick("double-click Maximize on "+head, btn(head, "max"))
	w.waitState(head, "max")
	w.expect("the state of "+head+" after a double-click on Maximize", `WB.state(`+jsString(head)+`)`, "max")
	w.key("Escape", kb.Escape)
	w.waitState(head, "normal")
}

// keyboardWalk tabs from a window's title to each button and presses it with Enter and Space;
// Escape restores the maximized window, and the focus follows each action.
func (w *wbPage) keyboardWalk(name string) {
	w.t.Helper()
	w.focusTitle(name)
	w.key("Tab", kb.Tab)
	w.expectFocus("button:Minimize " + name)
	w.key("Enter", kb.Enter)
	w.waitState(name, "min")
	w.expectFocus("button:Minimize " + name)
	w.key("Space", " ")
	w.waitState(name, "normal")
	w.expectFocus("button:Minimize " + name)
	w.key("Tab", kb.Tab)
	w.expectFocus("button:Maximize " + name)
	w.key("Space", " ")
	w.waitState(name, "max")
	w.expectFocus("button:Restore " + name)
	w.key("Escape", kb.Escape)
	w.waitState(name, "normal")
	w.expectFocus("button:Maximize " + name)
	w.key("Enter", kb.Enter)
	w.waitState(name, "max")
	w.key("Enter", kb.Enter)
	w.waitState(name, "normal")
	w.expectFocus("button:Maximize " + name)
	w.key("Tab", kb.Tab)
	w.expectFocus("button:Close " + name)
	w.key("Enter", kb.Enter)
	w.waitState(name, "closed")
	w.expectFocus("button:" + name)
	w.key("Space", " ")
	w.waitState(name, "normal")
	w.expectFocus(w.titleOf(name))
	w.expectTasks()
}

// oneAtATime: a taskbar button pressed while another window is maximized restores both, so one
// window at most is maximized and the one brought back is in reach.
func (w *wbPage) oneAtATime(a, b string) {
	w.t.Helper()
	w.click("minimize "+b, btn(b, "min"))
	w.waitState(b, "min")
	w.click("maximize "+a, btn(a, "max"))
	w.waitState(a, "max")
	w.click("the taskbar's "+b, `WB.task(`+jsString(b)+`)`)
	w.waitState(b, "normal")
	w.waitState(a, "normal")
	w.expectFocus(w.titleOf(b))
	w.expect("maximized windows", `String(WB.all().filter((x) => WB.state(WB.name(x)) === "max").length)`, "0")
	w.expect("inert elements", `String(document.querySelectorAll("[inert]").length)`, "0")
}

// taskbarWalk closes the windows named, then checks the taskbar: one button each in page order,
// fixed to the bottom of the screen, scrolling sideways when they do not fit while the page does
// not, and never over the page's last line; then reopens them all and checks it goes away.
func (w *wbPage) taskbarWalk(names ...string) {
	w.t.Helper()
	for _, n := range names {
		w.click("close "+n, btn(n, "close"))
		w.waitState(n, "closed")
	}
	w.expectTasks(names...)
	w.expect("the taskbar's place", `(() => { const r = WB.bar().getBoundingClientRect(), cs = getComputedStyle(WB.bar());
		return [cs.position, Math.round(r.left), Math.round(r.right - innerWidth), Math.round(r.bottom - innerHeight), cs.overflowX].join(" "); })()`,
		"fixed 0 0 0 auto")
	if w.mobile {
		w.expect("the taskbar scrolls sideways", `String(WB.bar().scrollWidth > WB.bar().clientWidth)`, "true")
	}
	w.expect("the page's sideways scroll", `String(document.documentElement.scrollWidth - innerWidth)`, "0")
	if w.width >= 1920 {
		w.expect("taskbar text under 20 px", `[...WB.bar().querySelectorAll("button")].filter((b) => parseFloat(getComputedStyle(b).fontSize) < 20).length`, "0")
	}
	// At the bottom of the page the last line sits above the taskbar.
	w.expect("the last line under the taskbar", `(() => {
		window.scrollTo(0, document.documentElement.scrollHeight);
		let last = null;
		const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
		while (walk.nextNode()) {
			const n = walk.currentNode, el = n.parentElement;
			if (n.data.trim() && el && !el.closest(".taskbar, .visually-hidden, template, .skip") && WB.shown(el)) last = n;
		}
		const range = document.createRange();
		range.selectNodeContents(last);
		const r = range.getBoundingClientRect(), bar = WB.bar().getBoundingClientRect();
		return r.bottom <= bar.top + 0.5 ? "above" : JSON.stringify(last.data.trim().slice(0, 30)) + " ends at " + r.bottom + ", the taskbar starts at " + bar.top;
	})()`, "above")
	for _, n := range names {
		w.click("the taskbar's "+n, `WB.task(`+jsString(n)+`)`)
		w.waitState(n, "normal")
	}
	w.expectTasks()
	w.expect("the page's bottom padding", `getComputedStyle(document.body).paddingBottom`, "0px")
}

// TestWindowButtons walks the buttons on the landing page and the dashboard at the projector's
// size and a phone's, against the stand-in API.
func TestWindowButtons(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	boxes := typical[:5]
	f.set(boxes, callEvents(boxes))
	for _, vp := range []viewport{
		{name: "buttons-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "buttons-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			w := wbOf(p)
			landingButtons(t, p, w, f)
			dashboardButtons(t, p, w, f, len(boxes))
			p.finish(&site{port: f.port})
		})
	}
}

func landingButtons(t *testing.T, p *tab, w *wbPage, f *fakeAPI) {
	w.open(f.origin()+"/", "true")
	w.checkChrome(7, siteFace)
	w.checkMotion()
	head, art, how, share, key := "CommunityTokens.org", "Community Compute", "How it works", "Compute provider: share your computer", "AI user: get an API key"
	centre := "The Compute Community Centre for the People"
	w.checkFocusRing(how)
	w.minimizeWalk(head)
	w.minimizeWalk(share)
	w.closeWalk(how, key)
	w.maximizeWalk(head, false)
	w.maximizeWalk(share, w.mobile)
	w.maximizeAtEnd(centre)
	w.doubleClickWalk(how, share, head)
	w.click("maximize "+art, btn(art, "max"))
	w.waitState(art, "max")
	p.snap("art-maximized", "")
	w.key("Escape", kb.Escape)
	w.waitState(art, "normal")
	w.keyboardWalk(share)
	w.oneAtATime(head, key)
	// A link to a closed window brings it back; a link out of a maximized window restores it.
	w.click("close "+share, btn(share, "close"))
	w.waitState(share, "closed")
	w.click("the menu's Compute provider", `document.querySelector('.menubar a[href="#share-your-computer"]')`)
	w.waitState(share, "normal")
	w.expectTasks()
	w.click("maximize "+head, btn(head, "max"))
	w.waitState(head, "max")
	w.click("the menu's AI user", `document.querySelector('.menubar a[href="#get-an-api-key"]')`)
	w.waitState(head, "normal")
	w.click("minimize "+how, btn(how, "min"))
	w.click("close "+key, btn(key, "close"))
	w.waitState(key, "closed")
	p.snap("taskbar", "")
	w.click("the taskbar's "+how, `WB.task(`+jsString(how)+`)`)
	w.click("the taskbar's "+key, `WB.task(`+jsString(key)+`)`)
	w.waitState(key, "normal")
	if w.mobile {
		w.taskbarWalk(head, art, how, share, key)
	} else {
		w.taskbarWalk(art, share)
	}
	checkPage(t, p)
	// A reload shows every window normal.
	w.click("close "+share, btn(share, "close"))
	w.click("minimize "+art, btn(art, "min"))
	w.waitState(art, "min")
	w.open(f.origin()+"/", "true")
	w.expect("windows after a reload", `WB.all().filter((x) => WB.state(WB.name(x)) !== "normal").length`, "0")
	w.expectTasks()
}

// drawn is a drawing's size on the screen and the size it was drawn at (its viewBox).
func (w *wbPage) drawn(sel string) string {
	w.t.Helper()
	return w.get("the drawing "+sel, `(() => { const s = document.querySelector(`+jsString(sel)+`);
		return s.clientWidth + "x" + s.clientHeight + " drawn " + (s.getAttribute("viewBox") || "").split(" ").slice(2).join("x"); })()`)
}

// redrawWalk maximizes a window and checks that its drawing is drawn at the new size, then restores
// it and checks that it is drawn back at the old one.
func (w *wbPage) redrawWalk(name, sel string) {
	w.t.Helper()
	before := w.drawn(sel)
	size, _, _ := strings.Cut(before, " ")
	if before != size+" drawn "+size {
		w.t.Errorf("%s: %s is %s before the test", w.name, sel, before)
	}
	drawnAtSize := `(() => { const s = document.querySelector(` + jsString(sel) + `), v = (s.getAttribute("viewBox") || "").split(" ");
		return v[2] === String(s.clientWidth) && v[3] === String(s.clientHeight); })()`
	w.click("maximize "+name, btn(name, "max"))
	w.waitState(name, "max")
	w.wait(sel+" drawn at its maximized size", drawnAtSize+` && document.querySelector(`+jsString(sel)+`).clientWidth + "x" + document.querySelector(`+jsString(sel)+`).clientHeight !== `+jsString(size), 3*time.Second)
	w.t.Logf("%s: %s %s, maximized %s", w.name, name, before, w.drawn(sel))
	w.key("Escape", kb.Escape)
	w.waitState(name, "normal")
	w.wait(sel+" drawn back at its own size", `(() => { const s = document.querySelector(`+jsString(sel)+`);
		return s.clientWidth + "x" + s.clientHeight === `+jsString(size)+`; })() && `+drawnAtSize, 3*time.Second)
}

func dashboardButtons(t *testing.T, p *tab, w *wbPage, f *fakeAPI, n int) {
	online := `document.querySelectorAll('#net-svg .node[data-status="online"]').length === ` + strconv.Itoa(n)
	w.open(f.origin()+"/dashboard", `document.querySelector("#dash-status").textContent.startsWith("Live") && `+online)
	pause(t.Context(), 300*time.Millisecond)
	w.checkChrome(13, siteFace)
	head, stats, net, consoleW, thr, top := "CommunityTokens.org", "Community Stats", "Global Compute Network", "Live Console", "Network Throughput", "Top boxes"
	cards, ledger := "Compute you can use", "Ledger"

	w.redrawWalk(net, "#net-svg")
	w.expect("computers on the map", `String(`+online+`)`, "true")
	w.redrawWalk(thr, "#thr-svg")

	// While the map is rolled up the polls go on, and it is drawn at its size when it comes back.
	netBefore := w.drawn("#net-svg")
	w.get("keep the window", `(window.__net = WB.win(`+jsString(net)+`), "")`)
	boxes, statsHits := f.hit("/api/boxes"), f.hit("/api/stats")
	w.click("minimize "+net, btn(net, "min"))
	w.waitState(net, "min")
	for deadline := time.Now().Add(10 * time.Second); f.hit("/api/boxes") < boxes+2 || f.hit("/api/stats") < statsHits+2; pause(t.Context(), 100*time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: the polls stopped while the map was minimized", w.name)
		}
	}
	w.expect("the map after two polls", `WB.state(`+jsString(net)+`) + " " + (window.__net === WB.win(`+jsString(net)+`))`, "min true")
	w.click("minimize "+net+" again", btn(net, "min"))
	w.waitState(net, "normal")
	w.wait("the map drawn at its size again", `(() => { const s = document.querySelector("#net-svg"), v = (s.getAttribute("viewBox") || "").split(" ");
		return v[2] === String(s.clientWidth) && v[3] === String(s.clientHeight); })() && `+online, 3*time.Second)
	if got := w.drawn("#net-svg"); got != netBefore {
		t.Errorf("%s: the map was %s before it was minimized and %s after", w.name, netBefore, got)
	}

	// Several windows in several states through several polls of each kind.
	w.get("keep the windows", `(window.__wins = WB.all(), "")`)
	w.click("minimize "+consoleW, btn(consoleW, "min"))
	w.click("close "+ledger, btn(ledger, "close"))
	w.click("maximize "+stats, btn(stats, "max"))
	w.waitState(stats, "max")
	ledgerHits, boxes := f.hit("/api/ledger"), f.hit("/api/boxes")
	for deadline := time.Now().Add(12 * time.Second); f.hit("/api/ledger") < ledgerHits+1 || f.hit("/api/boxes") < boxes+3; pause(t.Context(), 100*time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: the polls stopped", w.name)
		}
	}
	pause(t.Context(), 300*time.Millisecond)
	w.expect("the windows after the polls", `[WB.state(`+jsString(consoleW)+`), WB.state(`+jsString(ledger)+`), WB.state(`+jsString(stats)+`),
		WB.all().every((x, i) => x === window.__wins[i]) && WB.all().length === window.__wins.length].join(" ")`, "min closed max true")
	w.expectTasks(consoleW, ledger)
	p.snap("states-through-polls", "")
	w.key("Escape", kb.Escape)
	w.waitState(stats, "normal")
	w.click("the taskbar's "+consoleW, `WB.task(`+jsString(consoleW)+`)`)
	w.click("the taskbar's "+ledger, `WB.task(`+jsString(ledger)+`)`)
	w.waitState(ledger, "normal")
	w.expectTasks()

	w.maximizeWalk(head, false)
	w.maximizeWalk(net, false)
	w.maximizeAtEnd(ledger)
	w.minimizeWalk(stats)
	w.closeWalk(cards, ledger)
	// The windows stand in one column on a phone; on the projector the last two do.
	if w.mobile {
		w.doubleClickWalk(stats, net, head)
	} else {
		w.doubleClickWalk(cards, ledger, head)
	}
	w.keyboardWalk(top)
	if w.mobile {
		w.taskbarWalk(head, stats, net, consoleW, thr, top)
	} else {
		w.taskbarWalk(consoleW, cards, ledger)
	}
	// The dashboard fits its lists to their windows in the animation frame after a window changes
	// state, and a list fitted while its window was rolled up or closed keeps every item until
	// then. Headless Chrome can run that frame after the checks, so two frames draw first.
	w.twoFrames()
	checkPage(t, p)
	checkFits(t, p)
	if !w.mobile {
		clearOfTaskbar(t, p, w)
	}
}

func (w *wbPage) twoFrames() {
	w.t.Helper()
	w.do("two frames", chromedp.Evaluate[chromedp.Void](`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))`,
		chromedp.EvalAwaitPromise))
}

// clearOfTaskbar checks the dashboard's first screen while the taskbar shows, on screens near the
// projector's. With the Ledger, below the first screen, closed, every live window ends above the
// taskbar as checkFits reads it, with nothing cut off; with the bottom row rolled up as well, its
// title bars end above the taskbar too.
func clearOfTaskbar(t *testing.T, p *tab, w *wbPage) {
	t.Helper()
	ledger := "Ledger"
	row := []string{"Network Throughput", "Compute Load", "Top boxes", "Powered by People"}
	resize := func(width, height int64) {
		name := fmt.Sprintf("%dx%d", width, height)
		w.do("resize to "+name, chromedp.EmulateViewport(width, height, chromedp.EmulateScale(p.vp.scale)))
		w.wait("the layout at "+name, `innerWidth === `+strconv.FormatInt(width, 10)+` && innerHeight === `+strconv.FormatInt(height, 10), 5*time.Second)
		pause(t.Context(), 300*time.Millisecond) // the drawings lay out again on the next frame
		w.twoFrames()
	}
	w.click("close "+ledger, btn(ledger, "close"))
	w.waitState(ledger, "closed")
	for _, sz := range [][2]int64{{1920, 1080}, {1903, 1080}, {1800, 1080}, {2560, 1440}, {1920, 1040}, {1700, 1040}} {
		resize(sz[0], sz[1])
		checkFits(t, p)
	}
	resize(w.width, w.height)
	checkFits(t, p)
	p.snap("taskbar-first-screen", "")
	for _, n := range row {
		w.click("minimize "+n, btn(n, "min"))
		w.waitState(n, "min")
	}
	w.twoFrames()
	checkFits(t, p)
	p.snap("taskbar-bottom-row-rolled-up", "")
	for _, n := range append(row, ledger) {
		w.click("the taskbar's "+n, `WB.task(`+jsString(n)+`)`)
		w.waitState(n, "normal")
	}
	w.expectTasks()
}

// callsFrom is n served calls, oldest first, with ids from id, spread over the boxes.
func callsFrom(id, n int, boxes []standIn) []map[string]any {
	out := make([]map[string]any, 0, n)
	for i := range n {
		b := boxes[(id+i)%len(boxes)]
		out = append(out, map[string]any{"id": id + i, "ts": time.Now().UTC().Add(time.Duration(i-n) * time.Second).Format(time.RFC3339),
			"kind": "call", "box": b.name, "location": b.place, "model": "qwen2.5:0.5b", "prompt_tokens": 21, "completion_tokens": 1100 + i,
			"tokens_per_second": 47.7, "status": 200})
	}
	return out
}

// TestWindowScrolls follows the Live Console on the projector through the buttons. The console
// follows new calls while it is at its end, and after each button it is at its end when its window
// shows and follows the next call: a console too short to scroll, rolled up or maximized while
// calls arrive; a console at its end, maximized and restored with calls arriving between or none;
// a maximized console one line short of its end when Escape restores it; and a console at its end
// while another window brings the taskbar and takes it away. A console a reader scrolled up 200 px
// comes back where it was.
func TestWindowScrolls(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	boxes := typical[:5]
	p := newTab(t, viewport{name: "scrolls-1920x1080", width: 1920, height: 1080, scale: 1})
	w := wbOf(p)
	name := "Live Console"
	const (
		lines     = `document.querySelector("#console-lines").childElementCount`
		console   = `document.querySelector("#live-console")`
		gap       = `Math.round(` + console + `.scrollHeight - ` + console + `.scrollTop - ` + console + `.clientHeight)`
		overflows = `String(` + console + `.scrollHeight > ` + console + `.clientHeight + 1)`
	)
	calls := 0
	open := func(n int) {
		t.Helper()
		f.set(boxes, callsFrom(1, n, boxes))
		calls = n
		w.open(f.origin()+"/dashboard", `document.querySelector("#dash-status").textContent.startsWith("Live") && `+lines+` === `+strconv.Itoa(n))
		w.get("the console at its end", `(`+console+`.scrollTop = `+console+`.scrollHeight, "")`)
	}
	arrive := func(n int) {
		t.Helper()
		f.mu.Lock()
		f.events = append(f.events, callsFrom(calls+1, n, boxes)...)
		f.mu.Unlock()
		calls += n
		w.wait(strconv.Itoa(calls)+" console lines", lines+` === `+strconv.Itoa(calls), 10*time.Second)
	}
	// at checks the console's distance from its end, within a pixel.
	at := func(what string, want int) {
		t.Helper()
		got, err := strconv.Atoi(w.get("the console's distance from its end", gap))
		if err != nil || got < want-1 || got > want+1 {
			t.Errorf("%s: %s, the console is %d px from its end (%v), want %d", w.name, what, got, err, want)
		}
	}
	minimize := func() {
		t.Helper()
		w.click("minimize "+name, btn(name, "min"))
		w.waitState(name, "min")
	}
	restore := func() {
		t.Helper()
		w.click("restore "+name, btn(name, "min"))
		w.waitState(name, "normal")
	}
	maximize := func() {
		t.Helper()
		w.click("maximize "+name, btn(name, "max"))
		w.waitState(name, "max")
	}
	escape := func() {
		t.Helper()
		w.key("Escape", kb.Escape)
		w.waitState(name, "normal")
	}

	// A console too short to scroll, rolled up while 30 calls arrive.
	open(1)
	w.expect("one call's console overflowing", overflows, "false")
	minimize()
	arrive(30)
	restore()
	at("rolled up while 30 calls arrived", 0)
	arrive(1)
	at("the next call after it came back", 0)

	// A console too short to scroll, maximized while 20 calls arrive, then restored.
	open(1)
	maximize()
	arrive(20)
	w.expect("21 calls' maximized console overflowing", overflows, "false")
	escape()
	at("maximized while 20 calls arrived, then restored", 0)
	arrive(1)
	at("the next call after it came back", 0)

	// The projector's five calls: the console scrolls at its size and fits when maximized.
	open(5)
	w.expect("five calls' console overflowing", overflows, "true")
	maximize()
	w.expect("five calls' maximized console overflowing", overflows, "false")
	escape()
	at("maximized and restored", 0)
	p.snap("console-restored", "#console-window")
	arrive(1)
	at("the next call after it came back", 0)

	// A full console, maximized while 5 calls arrive, then restored.
	open(40)
	maximize()
	w.expect("40 calls' maximized console overflowing", overflows, "true")
	arrive(5)
	at("maximized, after 5 calls", 0)
	escape()
	at("maximized while 5 calls arrived, then restored", 0)
	arrive(1)
	at("the next call after it came back", 0)

	// A reader scrolled up 200 px finds the console there after Minimize and back.
	w.get("scroll up 200 px", `(`+console+`.scrollTop = `+console+`.scrollHeight - `+console+`.clientHeight - 200, "")`)
	minimize()
	restore()
	at("scrolled up 200 px, rolled up and back", 200)

	// A maximized console one line short of its end, where its smooth scroll to a new call starts
	// on the projector, comes back at its end. (Headless Chrome runs that scroll at once, so the
	// test puts the console there.)
	open(40)
	maximize()
	w.get("one line short of the end", `(`+console+`.scrollTop = `+console+`.scrollHeight - `+console+`.clientHeight -
		document.querySelector("#console-lines").lastElementChild.offsetHeight, "")`)
	at("one line short of its end", 32)
	escape()
	at("restored one line short of its end", 0)
	arrive(1)
	at("the next call after it came back", 0)

	// A console at its end while another window's button brings the taskbar and takes it away:
	// the first screen makes room for the taskbar, and the console changes height with it.
	open(40)
	w.click("close Ledger", btn("Ledger", "close"))
	w.waitState("Ledger", "closed")
	at("at its end when the taskbar came", 0)
	w.click("the taskbar's Ledger", `WB.task("Ledger")`)
	w.waitState("Ledger", "normal")
	w.expectTasks()
	at("at its end when the taskbar went", 0)
	arrive(1)
	at("the next call after the taskbar went", 0)
	p.finish(&site{port: f.port})
}

// TestWindowButtonsMessenger walks the messenger's one window on a box host: an answer streams on
// while the window is rolled up and while it is closed, and the status poll goes on; a transcript
// too short to scroll when the window rolls up follows the rest of an answer once it comes back;
// closing the window leaves the desktop and the taskbar.
func TestWindowButtonsMessenger(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []chatViewport{
		{name: "buttons-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "buttons-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { messengerButtons(t, vp) })
	}
}

func messengerButtons(t *testing.T, vp chatViewport) {
	s := startChatSite(t)
	eng, cp := chatBoxHost(t, vp, s)
	w := wbOfChat(cp)
	name := "Public AI Messenger"
	w.get("timing buffer", `(performance.setResourceTimingBufferSize(100000), "")`)
	polls := `performance.getEntriesByType("resource").filter((e) => e.name.endsWith("/_/status")).length`
	w.checkChrome(1, messengerFace)
	w.checkMotion()
	w.checkFocusRing(name)
	lastAnswer := `[...document.querySelectorAll(".convo:not([hidden]) .them .text")].pop()`
	atEnd := `(() => { const t = document.querySelector("#transcript"); return t.scrollHeight > t.clientHeight + 1 && t.scrollHeight - t.scrollTop - t.clientHeight < 2; })()`
	step := func() {
		t.Helper()
		select {
		case eng.step <- struct{}{}:
		case <-time.After(5 * time.Second):
			t.Fatal("the engine did not take the next step")
		}
	}

	// A transcript too short to scroll, rolled up after an answer's first words and back while the
	// answer streams on, follows the rest of it.
	eng.answer("Roll up while short.", true, "First words.\n\n", strings.Repeat("A line of the tall part.\n\n", 40), "Last words.")
	cp.send("Roll up while short.", false)
	w.wait("the first words", lastAnswer+`?.textContent.startsWith("First words.")`, 10*time.Second)
	w.expect("the short transcript overflowing", `(() => { const t = document.querySelector("#transcript"); return String(t.scrollHeight > t.clientHeight + 1); })()`, "false")
	w.click("minimize", btn(name, "min"))
	w.waitState(name, "min")
	step()
	w.wait("the tall part", lastAnswer+`.textContent.includes("A line of the tall part.")`, 10*time.Second)
	w.click("minimize again", btn(name, "min"))
	w.waitState(name, "normal")
	w.expect("the transcript at its end when the window comes back", atEnd, "true")
	step()
	cp.waitAnswered(1, 10*time.Second)
	w.expect("the transcript at its end after the last words", atEnd, "true")

	// A long answer fills the transcript, and the reader scrolls to its end.
	long := strings.Repeat("A line of the long answer.\n\n", 60)
	eng.answer("Fill the transcript.", false, long)
	cp.send("Fill the transcript.", false)
	cp.waitAnswered(2, 15*time.Second)
	w.get("scroll to the end", `(() => { const t = document.querySelector("#transcript"); t.scrollTop = t.scrollHeight; return ""; })()`)
	w.wait("the transcript at its end", atEnd, 3*time.Second)

	// An answer streams on while the window is rolled up, and the transcript is at its end after.
	eng.answer("Stream while minimized.", true, "One ", "two ", "three ", "four.")
	cp.send("Stream while minimized.", false)
	w.wait("the first words", lastAnswer+`.textContent.startsWith("One")`, 10*time.Second)
	w.click("minimize", btn(name, "min"))
	w.waitState(name, "min")
	w.expectTasks(name)
	before, _ := strconv.Atoi(w.get("status polls", `String(`+polls+`)`))
	for range 3 {
		step()
	}
	cp.waitAnswered(3, 10*time.Second)
	w.expect("the answer streamed while minimized", lastAnswer+`.textContent`, "One two three four.")
	w.wait("two status polls while minimized", polls+` >= `+strconv.Itoa(before+2), 8*time.Second)
	w.expect("the window", `WB.state(`+jsString(name)+`)`, "min")
	w.click("minimize again", btn(name, "min"))
	w.waitState(name, "normal")
	w.wait("the transcript at its end after the window comes back", atEnd, 3*time.Second)

	// Closing the only window leaves the desktop and the taskbar; the answer and the polls go on.
	eng.answer("Stream while closed.", true, "Five ", "six.")
	cp.send("Stream while closed.", false)
	w.wait("the first words", lastAnswer+`.textContent.startsWith("Five")`, 10*time.Second)
	w.click("close", btn(name, "close"))
	w.waitState(name, "closed")
	w.expectFocus("button:" + name)
	w.expectTasks(name)
	w.expect("the desktop", `[getComputedStyle(document.body).backgroundColor, WB.shown(document.querySelector(".desktop")),
		WB.shown(document.querySelector(".foot"))].join(" ")`, "rgb(0, 51, 204) true true")
	cp.snap("closed", "")
	before, _ = strconv.Atoi(w.get("status polls", `String(`+polls+`)`))
	step()
	cp.waitAnswered(4, 10*time.Second)
	w.wait("two status polls while closed", polls+` >= `+strconv.Itoa(before+2), 8*time.Second)
	w.key("Enter on the taskbar button", kb.Enter)
	w.waitState(name, "normal")
	w.expectFocus("h1:" + name)
	w.expect("the answer streamed while closed", lastAnswer+`.textContent`, "Five six.")
	w.wait("the transcript at its end after the window comes back", atEnd, 3*time.Second)
	w.expectTasks()

	w.minimizeWalk(name)
	w.maximizeWalk(name, false) // Messenger fits the fixed 100dvh viewport on both desktop and mobile (#190); only #transcript scrolls
	w.click("maximize", btn(name, "max"))
	w.waitState(name, "max")
	cp.snap("maximized", "")
	w.key("Escape", kb.Escape)
	w.waitState(name, "normal")
	w.keyboardWalk(name)
	checkChatPage(t, cp)
	cp.mu.Lock()
	defer cp.mu.Unlock()
	for _, pr := range cp.problems {
		t.Error(pr)
	}
}

// lookPage is a page for the look check and what says it has settled.
type lookPage struct{ name, path, ready string }

var lookPages = []lookPage{
	{"landing", "/", "true"},
	{"dashboard", "/dashboard", `document.querySelector("#dash-status").textContent.startsWith("Live") &&
		document.querySelectorAll('#net-svg .node[data-status="online"]').length === 5 && document.querySelectorAll("#cards .card").length === 5 &&
		document.querySelectorAll("#thr-svg .bar").length === 60`},
	{"messenger", "/messenger", `document.querySelector("#status").textContent === "Connected to the Community Gateway" &&
		document.querySelector("#model-pick").options.length > 0`},
}

// jsSteady hides what changes from one load to the next (clock times, ages, the test server's
// port, and the two 1536 px pictures, which Chrome scales down a little differently from one load
// of the same page to the next), takes the focus off the page, waits until every picture is
// decoded, and gives the page two frames to draw. Hidden things keep their place, so the frames
// around them are still compared.
const jsSteady = `(async () => {
	if (document.activeElement && document.activeElement !== document.body) document.activeElement.blur();
	await Promise.all([...document.images].map((i) => i.decode().catch(() => null)));
	const hide = new Set(document.querySelectorAll("#console-lines, #activity, #ledger-updated, [data-f=seen], [data-f=hours]"));
	for (const img of document.images) if (img.naturalWidth >= 1000) hide.add(img);
	const port = ":" + location.port;
	const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
	while (walk.nextNode()) if (walk.currentNode.data.includes(port) && walk.currentNode.parentElement) hide.add(walk.currentNode.parentElement);
	for (const el of hide) el.style.visibility = "hidden";
	await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
	return hide.size;
})()`

// jsGeometry is every window's frame, title bar, title and drawn buttons, in page coordinates. It
// reads the buttons as spans (before they worked) and as buttons with a face inside (after).
const jsGeometry = `JSON.stringify((() => {
	const r = (el) => { const b = el.getBoundingClientRect(); return [b.left + scrollX, b.top + scrollY, b.width, b.height].map((v) => Math.round(v * 100) / 100); };
	return [...document.querySelectorAll(".window")].map((w) => {
		const bar = w.querySelector(":scope > .titlebar");
		if (!bar) return { window: r(w) };
		const title = bar.querySelector(":is(h1, h2, .title)");
		return { title: title.textContent.trim(), window: r(w), bar: r(bar), heading: r(title),
			faces: [...bar.querySelectorAll(".title-buttons > span, .title-buttons > button > span, .window-buttons > .wb, .window-buttons > button > .wb")].map(r) };
	});
})(), null, 1)`

// look is one load of a page, steadied: its full-length screenshot and its window geometry.
type look struct {
	png      []byte
	geometry string
}

func takeLook(t *testing.T, p *tab, f *fakeAPI, pg lookPage) look {
	t.Helper()
	w := wbOf(p)
	w.open(f.origin()+pg.path, pg.ready)
	pause(t.Context(), 600*time.Millisecond) // the dashboard's lists fit their windows on the next frame
	run(p, "steady "+pg.name, chromedp.Evaluate[int](jsSteady, chromedp.EvalAwaitPromise))
	return look{png: run(p, "screenshot "+pg.name, chromedp.FullScreenshot(100)), geometry: run(p, "geometry", chromedp.Evaluate[string](jsGeometry))}
}

// stubScript answers the shared window script with an empty one while on, as when it fails to load.
type stubScript struct {
	p  *tab
	mu sync.Mutex
}

func newStubScript(p *tab) *stubScript {
	s := &stubScript{p: p}
	err := chromedp.Listen(p.ctx, func(ev any) {
		e, ok := ev.(*fetch.EventRequestPaused)
		if !ok {
			return
		}
		go func(id fetch.RequestID) {
			_ = chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, fetch.FulfillRequest, fetch.FulfillRequestParams{RequestID: id, ResponseCode: 200,
					ResponseHeaders: []*fetch.HeaderEntry{{Name: "Content-Type", Value: "text/javascript; charset=utf-8"}},
					Body:            []byte("\"use strict\";\n")})
				return err
			}))
		}(e.RequestID)
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return s
}

func (s *stubScript) set(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.p.do("stub the window script", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if !on {
			_, err := cdp.Call(ctx, tg, fetch.Disable, cdp.Empty{})
			return err
		}
		_, err := cdp.Call(ctx, tg, fetch.Enable, fetch.EnableParams{Patterns: []*fetch.RequestPattern{{URLPattern: "*/window-buttons.js"}}})
		return err
	}))
}

// TestWindowLook: with every window normal, each page looks the same with the window script and
// without it, and (given CT_LOOK_COMPARE) the same as the build that saved the shots there.
func TestWindowLook(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	boxes := typical[:5]
	f.set(boxes, callEvents(boxes))
	save, compare := lookDir(t, "CT_LOOK_SAVE"), lookDir(t, "CT_LOOK_COMPARE")
	for _, vp := range []viewport{
		{name: "look-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "look-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			stub := newStubScript(p)
			for _, pg := range lookPages {
				stem := strings.TrimPrefix(vp.name, "look-") + "-" + pg.name
				got := takeLook(t, p, f, pg)
				if save != nil {
					saveLook(t, save, stem, got)
				}
				if compare != nil {
					out := save
					if out == nil {
						out = compare
					}
					compareLook(t, compare, out, stem, got)
				}
				stub.set(true)
				bare := takeLook(t, p, f, pg)
				stub.set(false)
				if n, why, pic := pngDiff(t, got.png, bare.png); n != 0 {
					t.Errorf("%s: the page with the window script differs from the page without it: %s", stem, why)
					if err := os.WriteFile(filepath.Join(p.dir, vp.name+"-"+pg.name+"-script-diff.png"), pic, 0o600); err == nil {
						t.Logf("differences in %s", filepath.Join(p.dir, vp.name+"-"+pg.name+"-script-diff.png"))
					}
				}
				if got.geometry != bare.geometry {
					t.Errorf("%s: the window geometry differs with the window script:\n%s\nwithout:\n%s", stem, got.geometry, bare.geometry)
				}
			}
			p.finish(&site{port: f.port})
		})
	}
}

// lookDir opens the directory the environment variable names, as a root, so the look check reads
// and writes inside it only; nil when the variable is unset. The directory must exist.
func lookDir(t *testing.T, env string) *os.Root {
	t.Helper()
	dir := os.Getenv(env)
	if dir == "" {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("%s: %v", env, err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

// saveLook writes a look's screenshot, its geometry, and a crop of each title bar.
func saveLook(t *testing.T, dir *os.Root, stem string, l look) {
	t.Helper()
	if err := dir.WriteFile(stem+".png", l.png, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteFile(stem+".json", []byte(l.geometry), 0o600); err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(l.png))
	if err != nil {
		t.Fatal(err)
	}
	var geo []struct {
		Title string    `json:"title"`
		Bar   []float64 `json:"bar"`
	}
	if err := json.Unmarshal([]byte(l.geometry), &geo); err != nil {
		t.Fatal(err)
	}
	scale := 1.0
	if strings.HasPrefix(stem, "390x844") {
		scale = 2
	}
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return
	}
	for i, g := range geo {
		if g.Bar == nil {
			continue
		}
		r := image.Rect(int(g.Bar[0]*scale), int(g.Bar[1]*scale), int((g.Bar[0]+g.Bar[2])*scale+0.999), int((g.Bar[1]+g.Bar[3])*scale+0.999))
		var buf bytes.Buffer
		if err := png.Encode(&buf, sub.SubImage(r)); err != nil {
			t.Fatal(err)
		}
		if err := dir.WriteFile(fmt.Sprintf("%s-titlebar-%02d.png", stem, i), buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("saved %s to %s", stem, dir.Name())
}

// compareLook compares a look with the one saved in dir: the geometry exactly, the screenshot
// pixel for pixel. A picture of the differences goes to out when there are any.
func compareLook(t *testing.T, dir, out *os.Root, stem string, l look) {
	t.Helper()
	want, err := dir.ReadFile(stem + ".png")
	if err != nil {
		t.Fatal(err)
	}
	geo, err := dir.ReadFile(stem + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if string(geo) != l.geometry {
		t.Errorf("%s: the window geometry changed:\nbefore %s\nafter %s", stem, geo, l.geometry)
	}
	n, why, pic := pngDiff(t, want, l.png)
	if n == 0 {
		t.Logf("%s: the page is the same, pixel for pixel, as the one saved in %s", stem, dir.Name())
		return
	}
	t.Errorf("%s: the page changed: %s", stem, why)
	if pic != nil && out.WriteFile(stem+"-diff.png", pic, 0o600) == nil {
		t.Logf("differences in %s", filepath.Join(out.Name(), stem+"-diff.png"))
	}
}

// pngDiff counts the pixels that differ between two PNGs. When any do, it also returns a picture
// of them: red where they differ, the second image faded elsewhere.
func pngDiff(t *testing.T, a, b []byte) (int, string, []byte) {
	t.Helper()
	ia, err := png.Decode(bytes.NewReader(a))
	if err != nil {
		t.Fatal(err)
	}
	ib, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if ia.Bounds() != ib.Bounds() {
		return -1, fmt.Sprintf("sizes %v and %v", ia.Bounds().Size(), ib.Bounds().Size()), nil
	}
	var differ []image.Point
	box := image.Rectangle{}
	for y := ib.Bounds().Min.Y; y < ib.Bounds().Max.Y; y++ {
		for x := ib.Bounds().Min.X; x < ib.Bounds().Max.X; x++ {
			ar, ag, ab, aa := ia.At(x, y).RGBA()
			br, bg, bb, ba := ib.At(x, y).RGBA()
			if ar != br || ag != bg || ab != bb || aa != ba {
				differ = append(differ, image.Pt(x, y))
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	n := len(differ)
	if n == 0 {
		return 0, "", nil
	}
	diff := image.NewRGBA(ib.Bounds())
	draw.Draw(diff, diff.Bounds(), ib, ib.Bounds().Min, draw.Src)
	draw.Draw(diff, diff.Bounds(), image.NewUniform(color.NRGBA{255, 255, 255, 192}), image.Point{}, draw.Over)
	for _, pt := range differ {
		diff.Set(pt.X, pt.Y, color.RGBA{255, 0, 0, 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, diff); err != nil {
		t.Fatal(err)
	}
	return n, fmt.Sprintf("%d pixels differ, within %v", n, box), buf.Bytes()
}
