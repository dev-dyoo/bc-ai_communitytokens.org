package browser

// The landing page as the network at night: the taskbar, the wire from the gateway to the hall, the shelf
// that slides on a phone, the two doors, the widths, the weight, and the page without scripts.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestHome(Taskbar|Wire|Shelf|ShowsTheFilm|Doors|Widths|Weight|Motion|WithoutScript)' ./test/browser/

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/web"
)

// behindDoor presses Begin on a closed door of the landing page, "share" or "key", which opens its form.
func behindDoor(p *tab, name string) {
	p.t.Helper()
	p.click(`[data-door="` + name + `"] [data-open]`)
	p.wait("the door "+name, `document.querySelector('[data-door="`+name+`"] .steps').checkVisibility()`, 5*time.Second)
}

// overTask says what keeps an element from standing on the screen above the taskbar, and is empty when it does.
const overTask = `((el) => {
	const r = el.getBoundingClientRect(), foot = document.querySelector("nav.task").getBoundingClientRect().top;
	return r.width > 0 && r.top >= -0.5 && r.bottom <= foot + 0.5 ? "" : Math.round(r.top) + " to " + Math.round(r.bottom) + ", over a taskbar that begins at " + Math.round(foot);
})`

// TestHomeTaskbar: the taskbar names the parts of this page and leads to each, its mark follows, and the two
// parts for the forms open their doors. Nothing that one goes to or types in is under it. Pause motion, the
// count of computers and the clock stand beside it on a laptop, and a pause lasts for the next visit.
func TestHomeTaskbar(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	for _, c := range []struct {
		vp     viewport
		labels []string
	}{
		{viewport{name: "taskbar-1440x900", width: 1440, height: 900, scale: 1}, []string{"Network", "Showcase", "Heroes", "How it works", "Share your computer", "Get an API key"}},
		{viewport{name: "taskbar-390x844", width: 390, height: 844, scale: 2, mobile: true}, []string{"Network", "Showcase", "Share", "Key"}},
	} {
		t.Run(c.vp.name, func(t *testing.T) {
			p := newTab(t, c.vp)
			openHome(p, f)
			if eval[bool](p, "a pause for whoever takes no motion", `[...document.querySelectorAll(".calm")].some((b) => b.checkVisibility())`) {
				t.Error("under reduced motion a button pauses what does not move")
			}
			motion(p, "no-preference")
			if got := eval[[]string](p, "the parts", `[...document.querySelectorAll(".task .parts a")].filter((a) => a.checkVisibility()).map((a) => a.innerText.trim())`); !slices.Equal(got, c.labels) {
				t.Errorf("the taskbar names %q, want %q", got, c.labels)
			}
			if cut := eval[[]string](p, "labels cut short", taskCuts); len(cut) > 0 {
				t.Errorf("the taskbar cuts %q short", cut)
			}
			tray := eval[string](p, "the tray", `(() => { const t = document.querySelector(".tray"); return t.checkVisibility() ? t.innerText.replace(/\s+/g, " ").trim() : ""; })()`)
			motion(p, "reduce")
			if c.vp.mobile && tray != "" {
				t.Errorf("a phone's taskbar has %q", tray)
			}
			if !c.vp.mobile && (!strings.HasPrefix(tray, "Pause motion 8 computers awake ") || !strings.Contains(tray, ":")) {
				t.Errorf("beside the parts the taskbar says %q, want Pause motion, 8 computers awake and the time", tray)
			}
			for _, part := range []struct{ href, seen, door string }{
				{"#games-title", "#games-title", ""}, {"#the-heroes", "#hero-day h2", ""}, {"#how-it-works", "#how-title", ""},
				{"#share-your-computer", `[data-door="share"] .steps h2`, "share"}, {"#get-an-api-key", `[data-door="key"] .steps h2`, "key"},
				{"#network-window", "#network-title", ""},
			} {
				if !eval[bool](p, "is it there", `document.querySelector('.task a[href="`+part.href+`"]').checkVisibility()`) {
					continue
				}
				p.click(`.task a[href="` + part.href + `"]`)
				p.wait("the mark of "+part.href, `[...document.querySelectorAll('.task [aria-current="true"]')].map((a) => a.getAttribute("href")).join() === "`+part.href+`"`, 5*time.Second)
				if why := eval[string](p, "in sight", overTask+`(document.querySelector(`+jsString(part.seen)+`))`); why != "" {
					t.Errorf("%s leads to %s, which stands at %s", part.href, part.seen, why)
				}
				if part.door != "" {
					if got := eval[[]string](p, "the open doors", `[...document.querySelectorAll(".door.open")].map((d) => d.dataset.door)`); !slices.Equal(got, []string{part.door}) {
						t.Errorf("%s opens the doors %q", part.href, got)
					}
					// The focus on any part of the form brings it clear of the taskbar.
					if under := eval[[]string](p, "fields under the taskbar", `[...document.querySelectorAll('[data-door="`+part.door+`"] :is(input, button, summary, a[href]):not(:disabled)')].filter((el) => el.checkVisibility()).filter((el) => {
						el.focus();
						return `+overTask+`(el) !== "";
					}).map((el) => el.id || el.textContent.trim())`); len(under) > 0 {
						t.Errorf("with the focus on them these are under the taskbar: %q", under)
					}
				}
			}
			eval[bool](p, "to the end", `(window.scrollTo({ top: document.documentElement.scrollHeight, behavior: "instant" }), true)`)
			if why := eval[string](p, "the end of the page", overTask+`(document.querySelector("footer summary"))`); why != "" {
				t.Errorf("at the end of the page its last line stands at %s", why)
			}

			// None of its buttons is pressed in once the last of its parts is over.
			const marked = `[...document.querySelectorAll('.task [aria-current="true"]')].map((a) => a.getAttribute("href")).join()`
			for _, sel := range []string{"#join-the-community", "footer"} {
				p.do("go on to "+sel, chromedp.Evaluate[chromedp.Void](`void document.querySelector("`+sel+`").scrollIntoView({ block: "start", behavior: "instant" })`))
				p.wait("no mark at "+sel, marked+` === ""`, 5*time.Second)
			}

			// The Start menu leads to parts of this same page, and closes.
			p.click(".task .start")
			p.wait("the Start menu", `document.querySelector("#menu").matches(":popover-open")`, 5*time.Second)
			if got := p.text(`#menu [aria-current="page"]`); got != "Home" {
				t.Errorf("the Start menu marks %q as this page", got)
			}
			p.click(`#menu a[href="#how-it-works"]`)
			p.wait("How it works, and the menu gone", `!document.querySelector("#menu").matches(":popover-open") && location.hash === "#how-it-works" && `+overTask+`(document.querySelector("#how-title")) === ""`, 5*time.Second)

			// The skip link leads past the head.
			p.do("skip", chromedp.Evaluate[chromedp.Void](`void (scrollTo(0, 0), document.querySelector(".skip").focus())`), chromedp.KeyEvent(kb.Enter))
			p.wait("the page's own part", `location.hash === "#main" && `+overTask+`(document.querySelector("h1")) === ""`, 5*time.Second)

			// One pause has three switches: the ticker's own, the taskbar's and the Start menu's.
			motion(p, "no-preference")
			p.click(".hush")
			const paused = `document.documentElement.classList.contains("still") && [...document.querySelectorAll(".calm")].map((b) => b.getAttribute("aria-pressed")).join() === "true,true,true"`
			p.wait("the pause", paused, 5*time.Second)
			openHome(p, f)
			p.wait("the pause on the next visit", paused, 5*time.Second)
			p.click(".hush")
			p.wait("motion again", `!document.documentElement.classList.contains("still") && localStorage.length === 0`, 5*time.Second)
			p.finish(&site{port: f.port})
		})
	}
}

// wireFaults follows the lime wire from the gateway on the map to the computers in the hall, and lists each
// place where two of its pieces, or a piece and what it leads to, do not meet.
const wireFaults = `(() => {
	const out = [], one = (s) => document.querySelector(s), shown = (el) => !!el && el.checkVisibility({ visibilityProperty: true });
	const box = (el) => { const r = el.getBoundingClientRect(); return { x: r.left + r.width / 2, left: r.left, right: r.right, top: r.top, bottom: r.bottom }; };
	const near = (what, a, b, by = 1.6) => { if (Math.abs(a - b) > by) out.push(what + ": " + a.toFixed(1) + " and " + b.toFixed(1)); };
	const over = (what, a, b) => { if (a < b - 1) out.push(what + ": it ends at " + a.toFixed(1) + " and the next begins at " + b.toFixed(1)); };
	const ends = (path) => { // of a drawn piece, on the screen
		const m = path.getScreenCTM(), at = (n) => { const q = path.getPointAtLength(n); return { x: q.x + m.e, y: q.y + m.f }; };
		return [at(0), at(path.getTotalLength())];
	};
	const win = one("#network-window"), body = win.querySelector(".window-body"), sign = box(one("#games-title"));
	const last = ends(one(".to-games .core"));
	near("into the sign", last[1].x, sign.x);
	over("into the sign", last[1].y, sign.top);
	if (win.hidden) {
		near("from the head of the page", last[0].y, box(one(".night")).top);
	} else {
		over("out from under the window", box(win).bottom, last[0].y);
		if (!body.hidden) {
			const g = box(one("#net-svg .gateway")), map = ends(one("#net .core")), foot = ends(one(".net-base .core"));
			near("under the gateway", map[0].x, g.x);
			for (const n of document.querySelectorAll("#net-svg .node")) for (const el of n.querySelectorAll("text, .pc")) {
				const r = el.getBoundingClientRect();
				if (r.width > 0 && r.left < map[0].x + 9 && r.right > map[0].x - 9 && r.bottom > map[0].y) out.push("the wire runs through the " + (el.tagName === "text" ? "name" : "computer") + " of " + n.dataset.box);
			}
			near("under the gateway's name", map[0].y, g.bottom, 3);
			over("through the map", map[1].y, box(one(".net-base")).top);
			near("over the counts", foot[0].x, map[1].x);
			over("over the counts", map[1].y, foot[0].y);
			over("over the foot of the window", foot[1].y, box(win).bottom);
			near("out of the window", last[0].x, foot[1].x);
			if (shown(one(".net-list")) && one(".net-list").open) {
				const l = one(".net-list"), r = l.getBoundingClientRect();
				const path = one(".net-base .core"), pieces = path.getAttribute("d").match(/-?\d+/g).map(Number), y = path.getScreenCTM().f;
				if (pieces.length !== 6) out.push("the wire does not stop for the open list");
				else {
					near("the wire over the list", pieces[2] + y, r.top, 6);
					near("the wire under the list", pieces[4] + y, r.bottom, 2);
					near("the clamp over the list", one(".net-base .lead rect:last-of-type").getBoundingClientRect().bottom, r.top, 4);
				}
			}
		} else {
			near("out of the rolled window", last[0].x, box(win).x);
		}
	}
	const from = box(one(".from-sign")), awning = box(one(".store .awning"));
	near("out of the sign", from.x, sign.x);
	over("out of the sign", sign.bottom, from.top);
	over("to the shelf", from.bottom, awning.top);
	const bulbs = box(one(".strung .v")), store = box(one(".store .win")), how = one(".how");
	near("down the wall", bulbs.x, sign.x);
	over("down the wall", store.bottom, bulbs.top);
	const strung = box(one(".heroes > .v")); // behind the heroes, and on to How it works
	near("to the heroes", strung.x, bulbs.x);
	over("to the heroes", bulbs.bottom, strung.top);
	const [fork, join] = document.querySelectorAll(".fork"), trunk = box(fork.querySelector(".v:not(.left, .right)"));
	if (shown(how)) {
		over("to How it works", strung.bottom, box(how).top);
		near("into the drawing", box(one(".lines .into")).x, innerWidth > 900 ? strung.x : box(one(".art")).x, 2);
		over("out of How it works", box(how).bottom, trunk.top);
	} else {
		over("past How it works", strung.bottom, trunk.top);
	}
	near("to the doors", trunk.x, strung.x);
	const doors = [...document.querySelectorAll(".door")].sort((a, b) => box(a).top - box(b).top || box(a).left - box(b).left);
	const lid = (d) => box(d.querySelector(".awning")), foot = (d) => box(d.querySelector(".win"));
	const arm = (f, side) => { const el = f.querySelector("." + side); return shown(el) ? box(el) : null; };
	const beside = Math.abs(box(doors[0]).top - box(doors[1]).top) < 2;
	const down = box(join.querySelector(".down"));
	if (beside) {
		["left", "right"].forEach((side, i) => {
			const a = arm(fork, side), b = arm(join, side), h = box(fork.querySelector(".h")), j = box(join.querySelector(".h"));
			if (!a || !b) { out.push("no wire to the door at the " + side); return; }
			near("to the door at the " + side, a.x, lid(doors[i]).x, 2);
			over("to the door at the " + side, a.bottom, lid(doors[i]).top);
			near("the corner at the " + side, h[side], a[side]);
			near("out of the door at the " + side, b.x, a.x);
			over("out of the door at the " + side, foot(doors[i]).bottom, b.top);
			over("the corner under it", b.bottom, j.top);
			near("the corner under it", j[side], b[side]);
		});
		over("the fork", trunk.bottom, box(fork.querySelector(".h")).top);
		over("from both doors", box(join.querySelector(".h")).bottom, down.top);
	} else {
		over("to the first door", trunk.bottom, lid(doors[0]).top);
		const gap = doors.map((d) => d.querySelector(".between")).filter(shown);
		if (gap.length !== 1 || !doors[1].contains(gap[0])) out.push(gap.length + " pieces of wire between the doors");
		else {
			near("between the doors", box(gap[0]).x, trunk.x);
			over("between the doors", foot(doors[0]).bottom, box(gap[0]).top);
			over("to the second door", box(gap[0]).bottom, lid(doors[1]).top);
		}
		over("out of the doors", foot(doors[1]).bottom, down.top);
	}
	const pane = box(one(".pane")), lands = box(one(".lands"));
	over("into the hall", down.bottom, pane.top);
	near("in the hall", lands.x, down.x);
	if (lands.x < pane.left || lands.x > pane.right) out.push("the wire comes down beside the hall");
	return out;
})()`

// TestHomeTaskbarHasRoom: on every laptop and desk screen the parts keep their whole names beside the longest
// count of computers and the widest time.
func TestHomeTaskbarHasRoom(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	p := newTab(t, viewport{name: "taskbar-room", width: 1440, height: 900, scale: 1})
	openHome(p, f)
	for _, width := range []int64{1000, 1241, 1366, 1440, 1512, 1600, 1680, 1728, 1760, 1919, 1920, 2199, 2200, 2560} {
		p.do("the width", chromedp.EmulateViewport(width, 900))
		if cut := eval[[]string](p, "labels cut short", `(() => {
			CTFrame.awake(1024);
			document.querySelector("#clock").textContent = "12:09 p.m.";
			return `+taskCuts+`;
		})()`); len(cut) > 0 {
			t.Errorf("at %d px the taskbar cuts %q short", width, cut)
		}
	}
	p.finish(&site{port: f.port})
}

// TestHomeWire: the lime wire joins the real places of the gateway, the sign, the shelf, How it works, the
// doors and the hall at every width, and goes on joining them when a window is rolled up, closed or
// maximized, when the list of boxes or a door opens, and when the network changes.
func TestHomeWire(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	p := newTab(t, viewport{name: "wire", width: 1440, height: 900, scale: 1})
	openHome(p, f)
	check := func(what string) {
		t.Helper()
		// A change of size reaches the drawing with the next frame or two.
		for deadline := time.Now().Add(5 * time.Second); ; pause(t.Context(), 60*time.Millisecond) {
			faults := eval[[]string](p, what, wireFaults)
			if len(faults) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("%s: %q", what, faults)
				return
			}
		}
	}
	act := func(what, js string) {
		t.Helper()
		p.do(what, chromedp.Evaluate[chromedp.Void](`void (`+js+`)`))
	}
	for _, w := range []int64{320, 360, 390, 700, 701, 768, 999, 1000, 1140, 1141, 1239, 1280, 1440, 1920, 2560} {
		p.do("resize", chromedp.EmulateViewport(w, 900))
		check(fmt.Sprintf("at %d px", w))
		if !slices.Contains([]int64{390, 768, 1024, 1440}, w) {
			continue
		}
		at := func(s string) string { return s + " at " + strconv.FormatInt(w, 10) + " px" }
		act("open the list", `document.querySelector("#net-list").open = true`)
		check(at("with the list open"))
		act("close the list", `document.querySelector("#net-list").open = false`)
		act("roll the map up", `document.querySelector("#network-window .tb-min").click()`)
		check(at("with the map rolled up"))
		act("close the map", `document.querySelector("#network-window .tb-close").click()`)
		check(at("with the map closed"))
		act("bring it back", `document.querySelector('.task a[href="#network-window"]').click()`)
		check(at("with the map back"))
		act("maximize the map", `document.querySelector("#network-window .tb-max").click()`)
		act("restore the map", `document.querySelector("#network-window .tb-max").click()`)
		check(at("after a maximized map"))
		act("roll the activity up", `document.querySelector("#home-activity .tb-min").click()`)
		check(at("with the activity rolled up"))
		act("roll it down", `document.querySelector("#home-activity .tb-min").click()`)
		act("close How it works", `document.querySelector(".how .tb-close").click()`)
		check(at("without How it works"))
		act("bring it back", `document.querySelector('.task a[href="#how-it-works"]').click()`)
		for _, door := range []string{"share", "key"} {
			act("open a door", `document.querySelector('.task a[href="#`+map[string]string{"share": "share-your-computer", "key": "get-an-api-key"}[door]+`"]').click()`)
			check(at("with the door " + door + " open"))
		}
		act("close the door", `document.querySelector(".door.open [data-shut]").click()`)
		act("back to the top", `scrollTo({ top: 0, behavior: "instant" })`)
		check(at("with both doors closed again"))
	}
	f.set(homeBoxes[:1], nil)
	act("read now", readNow)
	p.wait("one box", `document.querySelectorAll("#net-svg .node").length === 1`, 10*time.Second)
	check("with one box")
	p.finish(&site{port: f.port})
}

// TestHomeShelf: on a phone the shelf slides under two buttons and a finger, and a bar says which box is in
// sight, up to the empty one, which is yours. A laptop shows every box, and no bar.
func TestHomeShelf(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	s.gw.ShowcaseEntries = true // so the empty box is there
	p := newTab(t, viewport{name: "shelf-390", width: 390, height: 844, scale: 1, mobile: true})
	openShowcase(p, s.origin+"/")
	const at = `document.querySelector("#shelf-at").textContent + "|" + [...document.querySelectorAll("[data-slide]")].map((b) => b.disabled).join()`
	n := len(web.Entries()) - 1 // the last of ours makes room for the empty box
	want := func(k int) string { return fmt.Sprintf("%d of %d|%v,false", k, n, k == 1) }
	p.wait("the first box", at+` === "`+want(1)+`"`, 5*time.Second)
	for k := 2; k <= 4; k++ {
		p.click(`[data-slide="1"]`)
		p.wait(fmt.Sprintf("box %d", k), at+` === "`+want(k)+`"`, 5*time.Second)
	}
	p.click(`[data-slide="-1"]`)
	p.wait("back to box 3", at+` === "`+want(3)+`"`, 5*time.Second)
	p.snap("third", "")
	p.do("slide to the end", chromedp.Evaluate[chromedp.Void](`void document.querySelector(".store .shop").scrollTo({ left: 1e5, behavior: "instant" })`))
	p.wait("the end", `document.querySelector('[data-slide="1"]').disabled && document.querySelector(".store .room-for").getBoundingClientRect().right <= innerWidth + 1`, 5*time.Second)
	p.wait("the empty box", `document.querySelector("#shelf-at").textContent === "Yours"`, 5*time.Second)
	p.click(`[data-slide="-1"]`)
	p.wait("a box before it", `/^[4-7] of `+strconv.Itoa(n)+`$/.test(document.querySelector("#shelf-at").textContent) && !document.querySelector('[data-slide="1"]').disabled`, 5*time.Second)
	if got := eval[float64](p, "sideways scroll", `document.documentElement.scrollWidth - innerWidth`); got > 0 {
		t.Errorf("the page itself scrolls sideways by %.0f px", got)
	}
	p.do("a laptop's width", chromedp.EmulateViewport(1280, 900))
	p.wait("every box in sight", `!document.querySelector(".turn").checkVisibility() && [...document.querySelectorAll(".store .slot")].every((b) => { const r = b.querySelector(".box").getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth; })`, 5*time.Second)
	p.finish(s)
}

// TestHomeShowsTheFilm: First Light stands second on the shelf of the landing page, with a box of another maker on it
// and without one. A laptop shows it in the first row with its cover, and a phone one step along the shelf.
func TestHomeShowsTheFilm(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	s.gw.ShowcaseEntries = true // so the empty box is there
	const film = `document.querySelectorAll(".store .slot")[1]`
	for makers := range 2 {
		if makers == 1 {
			putOnShelf(t, s, oddMakers(t)[:1])
		}
		for _, vp := range []viewport{{name: "film-1440", width: 1440, height: 900, scale: 1}, {name: "film-390", width: 390, height: 844, scale: 2, mobile: true}} {
			vp.name = fmt.Sprintf("%s-makers-%d", vp.name, makers)
			p := newTab(t, vp)
			openShowcase(p, s.origin+"/")
			if got := eval[int](p, "boxes of makers", `document.querySelectorAll(".store .slot.guest").length`); got != makers {
				t.Errorf("%s: %d boxes of other makers, want %d", vp.name, got, makers)
			}
			if vp.mobile {
				p.click(`[data-slide="1"]`)
			} else {
				eval[bool](p, "to the shelf", `(`+film+`.scrollIntoView({ block: "center" }), true)`)
			}
			p.wait("the film in sight", `(() => { const s = `+film+`, r = s.querySelector(".box").getBoundingClientRect(), i = s.querySelector(".cover img");
				return s.dataset.entry === "first-light" && r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.top < innerHeight && i.complete && i.naturalWidth > 0; })()`, 5*time.Second)
			p.snap("shelf", "")
			p.finish(s)
		}
	}
}

// TestHomeDoors: the two forms stand behind doors, of which one at most is open. A door opens by its button,
// by the page's links and by an address that names it, takes the focus in, and gives it back when it closes.
// What was typed stays.
func TestHomeDoors(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	p := newTab(t, viewport{name: "doors", width: 1440, height: 900, scale: 1})
	openHome(p, f)
	const open = `[...document.querySelectorAll(".door")].filter((d) => d.querySelector(".steps").checkVisibility()).map((d) => d.dataset.door).join()`
	if got := eval[string](p, "the doors", open); got != "" {
		t.Errorf("the page opens with %q open", got)
	}
	behindDoor(p, "share")
	if got := eval[string](p, "the focus", `document.activeElement.textContent`); got != "Do you have a model running?" {
		t.Errorf("behind the door the focus is on %q", got)
	}
	p.next()
	p.typeInto("#invite", "cti_typed")
	p.next()
	p.typeInto("#box", "cedar")
	p.click(`.begin a[href="#get-an-api-key"]`)
	p.wait("the other door", open+` === "key"`, 5*time.Second)
	p.click(`[data-door="key"] [data-shut]`)
	p.wait("both closed", open+` === ""`, 5*time.Second)
	if got := eval[string](p, "the focus", `document.activeElement.dataset.open || ""`); got != "key" {
		t.Errorf("after Close the focus is on the button of %q", got)
	}
	p.click(`.menubar a[href="#share-your-computer"]`)
	p.wait("the first door again", open+` === "share"`, 5*time.Second)
	if got := eval[string](p, "the name", `document.querySelector("#box").value`); got != "cedar" {
		t.Errorf("the name typed before is %q", got)
	}
	for fragment, want := range map[string]string{"get-an-api-key": "key", "share-your-computer": "share", "how-it-works": ""} {
		p.do("leave", chromedp.Navigate("about:blank"))
		p.do("come by the address", chromedp.Navigate(f.origin()+"/#"+fragment))
		p.wait("the page", homeReady, 15*time.Second)
		if got := eval[string](p, "the doors", open); got != want {
			t.Errorf("/#%s opens %q, want %q", fragment, got, want)
		}
	}
	p.finish(&site{port: f.port})
}

// TestHomeWidths: at every width, and at twice the size on a laptop, the page fits the screen and nothing on
// it is cut, too small to read or too small to press, with the list of boxes open and with each door open.
func TestHomeWidths(t *testing.T) {
	skipWithoutBrowser(t)
	f := startActivityAPI(t, busyEvents()...)
	for _, vp := range []viewport{
		{name: "night-320", width: 320, height: 568, scale: 1, mobile: true},
		{name: "night-360", width: 360, height: 740, scale: 1, mobile: true},
		{name: "night-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "night-768", width: 768, height: 1024, scale: 1},
		{name: "night-1024", width: 1024, height: 768, scale: 1},
		{name: "night-1280", width: 1280, height: 800, scale: 1},
		{name: "night-1440", width: 1440, height: 900, scale: 1},
		{name: "night-1920", width: 1920, height: 1080, scale: 1},
		{name: "night-2560", width: 2560, height: 1440, scale: 1},
		{name: "night-zoom", width: 720, height: 450, scale: 2}, // 1440x900 at 200 %
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			openHome(p, f)
			p.wait("the gateways", `document.querySelector(".gateway-host") !== null`, 5*time.Second)
			p.do("the site's own host", chromedp.Evaluate[chromedp.Void](shortHost))
			if got := eval[int64](p, "layout width", `innerWidth`); got != vp.width {
				t.Errorf("the page lays out %d px wide", got)
			}
			look := func(what string) {
				t.Helper()
				faults := eval[[]string](p, what, pageFaults)
				for end := time.Now().Add(3 * time.Second); len(faults) > 0 && time.Now().Before(end); pause(t.Context(), 100*time.Millisecond) {
					faults = eval[[]string](p, what, pageFaults) // the map is laid out again with the next frame
				}
				for _, bad := range faults {
					t.Errorf("%s: %s", what, bad)
				}
				if got := eval[[]string](p, "titles", brokenTitles); len(got) > 0 {
					t.Errorf("%s: titles break %q inside a word", what, got)
				}
				checkNames(t, p)
			}
			look("the page")
			p.snap("first-screen", "")
			p.do("open the list", chromedp.Evaluate[chromedp.Void](`void (document.querySelector("#net-list").open = true)`))
			look("the list of boxes")
			p.do("close it", chromedp.Evaluate[chromedp.Void](`void (document.querySelector("#net-list").open = false)`))
			for _, door := range []string{"share", "key"} {
				p.do("open the door", chromedp.Evaluate[chromedp.Void](`void document.querySelector('[data-open="`+door+`"]').click()`))
				p.do("open what is folded", chromedp.Evaluate[chromedp.Void](`document.querySelectorAll(".door.open details").forEach((d) => { d.open = true; })`))
				look("the door " + door)
				p.snap("door-"+door, "")
				p.do("close the door", chromedp.Evaluate[chromedp.Void](`void document.querySelector(".door.open [data-shut]").click()`))
			}
			if n := eval[int](p, "motion", `document.getAnimations().filter((a) => a.playState === "running").length`); n != 0 {
				t.Errorf("%d animations run for a visitor who takes no motion", n)
			}
			p.finish(&site{port: f.port})
		})
	}
}

// TestHomeWeight: what a visitor's browser fetches before anybody scrolls stays under 900 KB on a laptop and
// under 700 KB on a phone, each with the sharpest screen of its kind. The bytes are those on the wire from
// the test's own server, which packs the files as the gateway does, but for the page itself: that one counts
// here as it is, and the gateway packs it too.
func TestHomeWeight(t *testing.T) {
	skipWithoutBrowser(t)
	f := startActivityAPI(t, busyEvents()...)
	for _, c := range []struct {
		vp    viewport
		limit float64
	}{
		{viewport{name: "night-weight-1440", width: 1440, height: 900, scale: 2}, 900_000},
		{viewport{name: "night-weight-390", width: 390, height: 844, scale: 3, mobile: true}, 700_000},
	} {
		t.Run(c.vp.name, func(t *testing.T) {
			p := newTab(t, c.vp)
			var mu sync.Mutex
			sum, at, sizes := 0.0, map[network.RequestID]string{}, map[string]float64{}
			if err := chromedp.Listen(p.ctx, func(ev any) {
				mu.Lock()
				defer mu.Unlock()
				switch e := ev.(type) {
				case *network.EventRequestWillBeSent:
					at[e.RequestID] = strings.TrimPrefix(e.Request.URL, f.origin())
				case *network.EventLoadingFinished:
					sum += e.EncodedDataLength
					sizes[at[e.RequestID]] += e.EncodedDataLength
				}
			}); err != nil {
				t.Fatal(err)
			}
			openHome(p, f)
			pause(t.Context(), 700*time.Millisecond) // the browser goes on to fetch what is close to the screen
			mu.Lock()
			defer mu.Unlock()
			t.Logf("%.0f KB in %d files: %v", sum/1000, len(sizes), sizes)
			if sum > c.limit {
				t.Errorf("the page weighs %.0f KB, over %.0f", sum/1000, c.limit/1000)
			}
			if sizes["/home.css"] < 10_000 || sizes["/style.css"] != 0 {
				t.Errorf("home.css weighs %.0f and style.css %.0f bytes, want the first alone", sizes["/home.css"], sizes["/style.css"])
			}
		})
	}
}

// TestHomeMotion: for a visitor who takes motion the wire, the ticker and the street move where one looks and
// rest where nobody does. The pause stops all of it.
func TestHomeMotion(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	p := newTab(t, viewport{name: "night-motion", width: 1440, height: 900, scale: 1})
	motion(p, "no-preference")
	openHome(p, f)
	// running lists the endless animations that run now, each as the part of the page it is in.
	const running = `[...new Set(document.getAnimations().filter((a) => a.playState === "running" && a.effect.getTiming().iterations === Infinity)
		.map((a) => { const e = a.effect.target.closest(".night, .ticker, .strung, .how, .fork, .pane, .ground, .slot"); return e ? e.className.split(" ")[0] : a.effect.target.className; }))]`
	p.wait("the first screen moves and the street rests", `(() => { const r = `+running+`; return r.includes("night") && r.includes("ticker") && !r.includes("ground") && !r.includes("pane") && !r.includes("fork"); })()`, 10*time.Second)
	p.do("go to the street", chromedp.Evaluate[chromedp.Void](`void scrollTo({ top: document.body.scrollHeight, behavior: "instant" })`))
	p.wait("the street moves and the first screen rests", `(() => { const r = `+running+`; return r.includes("ground") && !r.includes("night"); })()`, 10*time.Second)
	p.click(".tray .calm")
	p.wait("all of it stops", `document.getAnimations().filter((a) => a.playState === "running").length === 0`, 5*time.Second)
	p.finish(&site{port: f.port})
}

// TestHomeWithoutScript: with scripts off the words, the boxes and every link are on the page, on a phone
// with the menu open. The forms and the map say that they need a script, and no button does nothing.
func TestHomeWithoutScript(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	s.gw.ShowcaseEntries = true
	for _, vp := range []viewport{
		{name: "night-no-script-1440", width: 1440, height: 900, scale: 1},
		{name: "night-no-script-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("scripts off", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: true})
				return err
			}))
			p.do("open the page", chromedp.Navigate(s.origin+"/"))
			settles(p, "the logo", `document.querySelector(".headbar .logo").naturalWidth > 0`)
			if eval[bool](p, "a script ran", `document.documentElement.classList.contains("js")`) {
				t.Fatal("the scripts ran")
			}
			if vp.mobile {
				p.do("the Start menu, which opens without a script", chromedp.Click(chromedp.CSS("#menu-toggle")))
				settles(p, "the Start menu", `document.querySelector("#menu").matches(":popover-open")`)
			}
			hrefs := eval[[]string](p, "the links on show", `[...document.querySelectorAll("a[href]")].filter((a) => a.checkVisibility()).flatMap((a) => [a.getAttribute("href"), a.getAttribute("href").replace(/^\/#/, "#")])`)
			want := []string{"/messenger", "/dashboard", "#share-your-computer", "#get-an-api-key", "#join-the-community", "/dashboard#activity-window", "/dashboard#usage-ledger", "/showcase", "/showcase#add", "/leaderboard",
				"/security", "/faq", "/browser-node", "https://github.com/economyofwisdom/communitytokens.org", "https://economyofwisdom.org/compute-community-centre/", "https://bc-ai.ca/", "/hero", "/badges", "#how-it-works"}
			for _, e := range web.Entries()[:7] { // the last of ours makes room for the empty box
				want = append(want, "/showcase/"+e.Name, e.Address)
			}
			for _, href := range want {
				if !slices.Contains(hrefs, href) {
					t.Errorf("without scripts no link leads to %s", href)
				}
			}
			text := eval[string](p, "the words", `document.body.innerText.replace(/\s+/g, " ")`)
			for _, line := range []string{"AI that runs on computers people share", "The live map needs JavaScript.", "The four steps need JavaScript.", "The two steps need JavaScript.", "Whoever shares it can read what you send.", "There is room at the table"} {
				if !strings.Contains(text, line) {
					t.Errorf("without scripts the page lacks %q", line)
				}
			}
			if dead := eval[[]string](p, "buttons that need a script", `[...document.querySelectorAll("button, input")].filter((b) => b.checkVisibility() && !b.hasAttribute("popovertarget")).map((b) => b.getAttribute("aria-label") || b.id || b.textContent.trim())`); len(dead) > 0 {
				t.Errorf("without scripts the page shows %q, which do nothing", dead)
			}
			p.snap("page", "")
		})
	}
}
