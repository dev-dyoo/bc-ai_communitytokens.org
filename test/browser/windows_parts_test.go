package browser

// The parts of the interface (ADR 0094) in headless Chrome, on every page in the frame: one bevel, one title
// bar, one grey, buttons that go down when pressed, and buttons that a thumb can press.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestWindowsParts|TestButton' ./test/browser/

import (
	"context"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
)

// partFaults measures the parts of a page, those behind a closed door too, and lists what differs from the
// frame's. narrow tells whether the screen is a phone's.
const partFaults = `((narrow) => {
	const out = [], of = (el, p) => getComputedStyle(el, p);
	const name = (el) => el.tagName.toLowerCase() + (el.id ? "#" + el.id : "") + "." + [...el.classList].join(".") + " " + JSON.stringify(el.textContent.trim().replace(/\s+/g, " ").slice(0, 30));
	const edge = (el) => (of(el).borderImageSource.match(/edge-[a-z-]+(?=\.svg)/) || ["none"])[0];
	const all = (sel) => [...document.querySelectorAll(sel)];
	const want = (el, what, got, ...ok) => { if (!ok.includes(got)) out.push(name(el) + ": " + what + " " + got); };
	for (const w of all(".win, .window:not(.top, .headbar)")) {
		want(w, "the edge of a window is", edge(w), "edge-raised");
		const face = w.matches(".netwin") ? w.querySelector(".net-base") : w; // the city shines through the map
		want(w, "the face of a window is", of(face).backgroundColor, "rgb(192, 192, 192)");
	}
	const bars = all(".bar, .titlebar");
	for (const b of bars) {
		want(b, "a title bar is", of(b).backgroundImage, "linear-gradient(90deg, rgb(0, 0, 128), rgb(16, 132, 208) calc(100% + 48px))", "linear-gradient(90deg, rgb(0, 0, 128), rgb(16, 132, 208) calc(100% + 60px))");
		want(b, "the words of a title bar are", of(b).color, "rgb(255, 255, 255)");
	}
	for (const b of all(".btn")) {
		const s = of(b), on = b.getAttribute("aria-current") === "true", green = s.backgroundColor === "rgb(57, 255, 20)";
		if (on) want(b, "the edge of the part one is on is", edge(b), b.closest(".task") ? "none" : "edge-raised-down"); // a stand of the FAQ is held down as a button is
		else want(b, "the edge of a button is", edge(b), ...(green ? ["edge-go"] : ["edge-raised", "edge-thin"]));
		if (b.matches(".go:not(.soft)") && !b.disabled) want(b, "the face of a green button is", s.backgroundColor, "rgb(57, 255, 20)");
		if (!b.closest(".tag") && /57, 255, 20/.test(s.boxShadow)) out.push(name(b) + ": lime light under a button");
		if (b.matches(".default, .go:not(.soft)") && !b.disabled && !/^rgb\((0, 0, 0|5, 6, 26)\) 0px 0px 0px 1px$/.test(s.boxShadow)) out.push(name(b) + ": no black line round the main choice, " + s.boxShadow);
		if (narrow && !b.closest(".add-side")) {
			const h = b.checkVisibility() ? b.getBoundingClientRect().height : parseFloat(s.minHeight);
			if (!b.closest(".task") && h < 43.5) out.push(name(b) + ": " + h + " px high on a phone");
		}
	}
	for (const b of all(".title-buttons button")) want(b, "the edge of a title bar's button is", edge(b), "edge-thin");
	for (const w of all(".win, .window")) {
		const go = [...w.querySelectorAll(".btn.go:not(.soft)")].filter((b) => b.checkVisibility());
		if (go.length > 1) out.push(name(w) + ": " + go.length + " green buttons at once");
	}
	for (const f of all(':is(.win, .window) :is([type="text"], [type="url"], [type="search"], [type="password"], [type="email"], [type="checkbox"], .tick [type="radio"], select, textarea):not([aria-invalid="true"], #bbs #typed)')) { // the prompt of the BBS stands on its dark screen, without an edge (ADR 0105)
		const s = of(f);
		want(f, "the edge of a field is", [s.borderTopWidth, s.borderTopColor, s.borderBottomColor].join(" "), "2px rgb(128, 128, 128) rgb(255, 255, 255)");
		want(f, "the inner edge of a field is", s.boxShadow, "rgb(10, 10, 10) 2px 2px 0px 0px inset, rgb(223, 223, 223) -2px -2px 0px 0px inset");
	}
	for (const f of all(':is(.win, .window) .tick input')) if (of(f).width !== "26px" || of(f).height !== "26px") out.push(name(f) + ": a tick of " + of(f).width + " by " + of(f).height);
	for (const b of all(".btn:is(:disabled, [aria-disabled='true'])")) want(b, "the label of a button that is off has", of(b).textShadow, "rgb(255, 255, 255) 1px 1px 0px");
	if (!bars.length) out.push("the page has no title bar");
	return out;
})`

// sameParts reports what the page in the tab draws otherwise than the frame does.
func sameParts(p *tab, page string) {
	p.t.Helper()
	for _, f := range eval[[]string](p, "the parts of "+page, partFaults+`(`+map[bool]string{true: "true", false: "false"}[p.vp.mobile]+`)`) {
		p.t.Errorf("%s: %s", page, f)
	}
}

// TestWindowsPartsMeasures: every page in the frame has the same parts with the same measures.
func TestWindowsPartsMeasures(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	for _, vp := range []viewport{
		{name: "parts-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "parts-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, path := range append([]string{"/", "/showcase", "/showcase/box-fighters"}, framedPages(t, s)...) {
				openShowcase(p, s.origin+path)
				if path == "/showcase" { // the form for makers loads as one comes near
					eval[bool](p, "the form for makers", `(document.querySelector("#add").scrollIntoView({ behavior: "instant" }), true)`)
					p.wait("the form for makers", `!document.querySelector("#add").classList.contains("waits")`, 10*time.Second)
				}
				sameParts(p, path)
			}
		})
	}
}

// buttonPlace is where a button and its label stand, in px, and its edge.
const buttonPlace = `((sel) => {
	const b = document.querySelector(sel), r = b.getBoundingClientRect(), range = document.createRange();
	range.selectNodeContents(b);
	const l = range.getBoundingClientRect(), s = getComputedStyle(b);
	return [r.x, r.y, r.width, r.height, l.x, l.y].map((v) => v.toFixed(2)).join() + " " + s.borderImageSource.split("/").pop().replace(/\W*$/, "");
})`

// TestButtonPress: a pressed button turns its bevel round and its label goes down by one pixel each way, while
// the button keeps its place. A disabled one stays as it is, with its label etched. The keyboard's place shows as
// dots inside the button and the ring around it.
func TestButtonPress(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	for _, vp := range []viewport{
		{name: "press-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "press-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			openShowcase(p, s.origin+"/security")
			eval[bool](p, "four buttons", `(() => {
				const body = document.querySelector("#security-actions .window-body");
				for (const [id, cls] of [["plain", ""], ["green", "go"], ["small", "sm"], ["off", ""]]) {
					const b = document.createElement("button");
					b.type = "button"; b.id = "b-" + id; b.className = "btn " + cls; b.textContent = "Label"; b.disabled = id === "off";
					body.prepend(b);
				}
				body.scrollIntoView({ block: "center", behavior: "instant" });
				return true;
			})()`)
			for sel, want := range map[string][3]string{
				"#b-plain": {"edge-raised.svg", "edge-raised-down.svg", "1.00,1.00"},
				"#b-green": {"edge-go.svg", "edge-go-down.svg", "1.00,1.00"},
				"#b-small": {"edge-thin.svg", "edge-thin-down.svg", "1.00,1.00"},
				"#b-off":   {"edge-raised.svg", "edge-raised.svg", "0.00,0.00"},
			} {
				place := buttonPlace + `(` + jsString(sel) + `)`
				rest := eval[string](p, sel+" at rest", place)
				c := eval[[]float64](p, "its middle", `(() => { const r = document.querySelector(`+jsString(sel)+`).getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2]; })()`)
				p.do("press "+sel, chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, c[0], c[1]), chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, c[0], c[1], chromedp.ButtonType(input.MouseButtonLeft), chromedp.ClickCount(1)))
				down := eval[string](p, sel+" pressed", place)
				p.do("let go elsewhere", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, 1, 1), chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, 1, 1, chromedp.ButtonType(input.MouseButtonLeft), chromedp.ClickCount(1)))
				got := eval[[]string](p, "what changed", `((a, b) => {
					const [pa, ea] = a.split(" "), [pb, eb] = b.split(" "), x = pa.split(",").map(Number), y = pb.split(",").map(Number);
					return [ea, eb, [4, 5].map((i) => (y[i] - x[i]).toFixed(2)).join(), [0, 1, 2, 3].map((i) => (y[i] - x[i]).toFixed(2)).join()];
				})(`+jsString(rest)+`, `+jsString(down)+`)`)
				if got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != "0.00,0.00,0.00,0.00" {
					t.Errorf("%s goes from %s to %s, its label by %s and the button by %s; want %v and a button that stays", sel, got[0], got[1], got[2], got[3], want)
				}
			}
			if got := eval[string](p, "the etched label", `(() => { const s = getComputedStyle(document.querySelector("#b-off")); return s.textShadow + " " + s.cursor; })()`); got != "rgb(255, 255, 255) 1px 1px 0px default" {
				t.Errorf("a disabled button has %s", got)
			}
			if !tabTo(p, "#b-plain") {
				t.Fatal("Tab does not reach the button")
			}
			if got := eval[string](p, "the focus", `(() => { const s = getComputedStyle(document.querySelector("#b-plain")); return [s.outlineStyle, parseFloat(s.outlineOffset) < -4, /57, 255, 20/.test(s.boxShadow)].join(); })()`); got != "dotted,true,true" {
				t.Errorf("the focus on a button is dotted, inside, with the ring around it: %s", got)
			}
			p.snap("buttons", "")

			// The visitor's own colours take our shadows away, so the focus is a line of theirs, and a tick is the browser's.
			p.do("the visitor's own colours", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "forced-colors", Value: "active"}}})
				return err
			}))
			if got := eval[string](p, "the focus in the visitor's colours", `(() => { const s = getComputedStyle(document.querySelector("#b-plain")); return s.outlineStyle + " " + s.outlineWidth; })()`); got != "solid 3px" {
				t.Errorf("in the visitor's own colours the focus is %s", got)
			}
			if got := eval[string](p, "a tick in the visitor's colours", `(() => { const i = document.createElement("input"); i.type = "checkbox"; document.querySelector("#security-actions .window-body").append(i); return getComputedStyle(i).appearance; })()`); got == "none" {
				t.Error("in the visitor's own colours a tick is drawn as a picture, which they take away")
			}
		})
	}
}

// TestStatusBarList: the list of boxes in the foot of the map opens under its own name, on a line of its own.
func TestStatusBarList(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHeroesAPI(t)
	f.setGateways(vancouver())
	for _, vp := range []viewport{
		{name: "list-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "list-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			openShowcase(p, f.origin()+"/")
			p.wait("the network", `document.querySelectorAll("#net-svg .node").length >= 8 && document.querySelector(".net-list").checkVisibility()`, 15*time.Second)
			if got := eval[string](p, "the open list", `(() => {
				const list = document.querySelector(".net-list"), name = list.querySelector("summary").getBoundingClientRect();
				list.open = true;
				const all = list.getBoundingClientRect(), items = list.querySelector("ul").getBoundingClientRect(), head = list.querySelector("summary").getBoundingClientRect();
				return [name.height >= 24, items.top >= head.bottom, items.width > all.width * 0.8, all.width > list.parentElement.clientWidth * 0.9].join();
			})()`); got != "true,true,true,true" {
				t.Errorf("a name to press, the boxes under it, over the whole width, on a line of their own: %s", got)
			}
		})
	}
}
