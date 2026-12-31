package browser

// BBS.EXE (ADR 0105) in headless Chrome: the site as an old-style text menu. The tests of every page in the frame
// (frame_test.go) look at its widths, its contrast and its weight as well. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -count=1 -run 'TestBBS' ./test/browser/

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

const (
	bbsCount  = `document.getElementById("count").textContent`
	bbsAnswer = `document.getElementById("answer").innerText.trim()`
	// bbsAsked are the addresses that the page has asked for, without the frame's look at the figures each minute.
	bbsAsked = `performance.getEntriesByType("resource").map((e) => e.name).filter((n) => !n.endsWith("/api/stats")).sort().join("\n")`
	bbsFocus = `(document.activeElement.id || document.activeElement.dataset.key || document.activeElement.tagName)`
	// bbsExit says whether the way out at the foot of the window is in sight, above the taskbar.
	bbsExit = `(() => { const r = document.getElementById("foot-exit").getBoundingClientRect(); return r.top > 0 && r.bottom <= document.querySelector("nav.task").getBoundingClientRect().top; })()`
)

// startBBS is a network of three computers, one of them asleep. The newest thing that happened to a computer which the
// front page shows is a badge on 30 December. One that the front page leaves out got a badge later.
func startBBS(t *testing.T) *fakeAPI {
	t.Helper()
	f := startFakeAPI(t)
	badge := func(label, at string) any { return map[string]any{"label": label, "awarded_at": at} }
	f.gatewayName = "Vancouver Community Gateway"
	f.set([]standIn{{"moss-rig", "Vancouver"}, {"harbour-mini", "Burnaby"}, {"shy-cabin", "yonder"}}, nil)
	f.statsSet = map[string]any{"boxes_online": 2, "boxes_total": 3}
	f.cardOf = map[string]map[string]any{
		"moss-rig":     {"enrolled_at": "2026-12-11T20:00:00Z", "badges": []any{badge("Genesis Member", "2026-12-11T20:00:00Z"), badge("Network Node", "2026-12-31T06:30:00Z")}},
		"harbour-mini": {"enrolled_at": "2026-12-28T20:00:00Z", "badges": []any{badge("Genesis Member", "2026-12-28T20:00:00Z")}},
		"shy-cabin":    {"enrolled_at": "2027-01-02T20:00:00Z", "badges": []any{}},
	}
	f.heroesSet = map[string]any{"boxes": []any{map[string]any{"name": "moss-rig", "kind": "pc"}, map[string]any{"name": "harbour-mini", "kind": "mac"}}}
	return f
}

func openBBS(p *tab, address string) {
	p.t.Helper()
	openShowcase(p, address+"/bbs")
	p.wait("the count", bbsCount+` !== "Looking for shared computers."`, 10*time.Second)
}

// TestBBSFigures: the count is the gateway's, the city stands on Vancouver's gateway alone, and the row Lately has the
// newest thing that happened to a computer of the front page, by the day in Vancouver. A gateway without computers and
// one that gives no answer say so.
func TestBBSFigures(t *testing.T) {
	skipWithoutBrowser(t)
	const (
		lately = `(() => { const l = document.getElementById("lately"); return l.checkVisibility() ? l.textContent : ""; })()`
		view   = `(document.getElementById("gateway").checkVisibility() ? document.getElementById("gateway").textContent : "") + "|" + (getComputedStyle(document.querySelector(".view")).backgroundImage.includes("/img/bbs/view.webp") ? "city" : "dark")`
		lineA  = `document.querySelector('[data-key="A"] .about').textContent`
	)
	p := newTab(t, viewport{name: "bbs-figures", width: 1440, height: 900, scale: 1})
	is := func(what, js, want string) {
		t.Helper()
		if got := eval[string](p, what, js); got != want {
			t.Errorf("%s reads %q, want %q", what, got, want)
		}
	}
	f := startBBS(t)
	openBBS(p, f.origin())
	p.wait("the row Lately", lately+` !== ""`, 5*time.Second)
	is("the count", bbsCount, "2 of 3 shared computers are awake.")
	is("the row Lately", lately, "Lately, Dec 30: the computer moss-rig earned the Network Node badge.")
	is("the view", view, "Vancouver Community Gateway|city")
	is("the line A", lineA, "A volunteer's computer answers.")
	for _, path := range []string{"/api/stats", "/api/boxes", "/api/heroes", "/api/site"} {
		if n := f.hit(path); n != 1 {
			t.Errorf("the page asks for %s %d times, want once", path, n)
		}
	}
	p.snap("vancouver", "")

	f.change("boxes", []any{map[string]any{"name": "harbour-mini", "kind": "mac"}})
	f.statsSet = map[string]any{"boxes_online": 1, "boxes_total": 3}
	openBBS(p, f.origin())
	p.wait("the row Lately", lately+` !== ""`, 5*time.Second)
	is("the count", bbsCount, "1 of 3 shared computers is awake.")
	is("the row Lately of a computer that joined", lately, "Lately, Dec 28: the computer harbour-mini joined.")

	empty := startFakeAPI(t)
	empty.gatewayName = "Frankfurt Community Gateway"
	openBBS(p, empty.origin())
	is("the count", bbsCount, "This gateway waits for its first computer.")
	is("the line A", lineA, "It answers when a computer is awake.")
	is("the view", view, "Frankfurt Community Gateway|dark")
	is("the row Lately", lately, "")
	p.snap("no-computers", "")
	p.press("ask for news", "n", kb.Enter)
	is("the answer about news", bbsAnswer, "We have no news to show right now.")

	silent := startBBS(t)
	silent.setDown("/api/stats", "/api/boxes", "/api/heroes", "/api/site")
	for _, path := range []string{"/api/stats", "/api/boxes", "/api/heroes", "/api/site"} {
		p.expect(path, 500)
	}
	openBBS(p, silent.origin())
	is("the count", bbsCount, "The gateway gives no answer. The lines below still work.")
	is("the line A", lineA, "A volunteer's computer answers.")
	is("the view", view, "|dark")
	is("the row Lately", lately, "")
}

// TestBBSKeys: nothing takes the focus as the page opens. A letter lands in the line for typing, marks the line that it
// means and opens it at Enter alone. The arrows go from line to line. What is not on the menu gets an answer.
func TestBBSKeys(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	p := newTab(t, viewport{name: "bbs-keys", width: 1440, height: 900, scale: 1})
	openBBS(p, f.origin())
	if got := eval[string](p, "the focus", bbsFocus); got != "BODY" {
		t.Errorf("as the page opens the focus is on %s", got)
	}
	const near = `[...document.querySelectorAll(".menu-lines .is-near")].map((a) => a.dataset.key).join()`
	p.press("w", "w")
	if got := eval[string](p, "the typed letter", bbsFocus+` + " " + document.getElementById("typed").value + " " + `+near+` + " " + location.pathname`); got != "typed w W /bbs" {
		t.Errorf("after a letter: %q", got)
	}
	// The block of light stands behind the letters, on a phone too, whose field has larger letters than the glass.
	const gap = `(() => { const i = document.getElementById("typed"), r = i.getBoundingClientRect(), s = getComputedStyle(i), c = document.createElement("canvas").getContext("2d"); c.font = s.fontSize + " VT323";
		return document.querySelector(".cursor").getBoundingClientRect().left - r.left - parseFloat(s.paddingLeft) - c.measureText(i.value).width; })()`
	phone := newTab(t, viewport{name: "bbs-keys-390", width: 390, height: 844, scale: 1, mobile: true})
	openBBS(phone, f.origin())
	phone.typeInto("#typed", "how do i make")
	for _, q := range []*tab{p, phone} {
		if got := eval[float64](q, "the cursor", gap); got < -2 || got > 5 {
			t.Errorf("%s: the block of light stands %.1f px from the end of the letters", q.vp.name, got)
		}
	}
	asked := eval[string](p, "what the page asked for", bbsAsked)
	for typed, want := range map[string]string{
		"[z]": "That is not on the menu. Try A, or ? for help.", "z": "That is not on the menu. Try A, or ? for help.", "hello": "That is not on the menu. Try A, or ? for help.",
		"b": "We have no boards yet. To write to a person, press S.", "bulletin boards": "We have no boards yet. To write to a person, press S.",
		"private mail": "We have no private messages. To write to a person, press S.", "c": "Chat rooms open with a code, in the Messenger. Press A.",
		"news":               "The newest thing stands in the line that begins with Lately.",
		"how do i make soup": "That looks like a question. To ask the AI, press A.", "soup?": "That looks like a question. To ask the AI, press A.",
		"constructor": "That is not on the menu. Try A, or ? for help.",
	} {
		eval[bool](p, "an empty line", `(document.getElementById("typed").value = "", true)`)
		p.press("type "+typed, typed)
		p.press("Enter", kb.Enter)
		if got := eval[string](p, "the answer", bbsAnswer); got != want {
			t.Errorf("%q gets %q, want %q", typed, got, want)
		}
	}
	// What somebody types stays in the page (ADR 0105).
	pause(t.Context(), 300*time.Millisecond)
	if now := eval[string](p, "what the page asked for", bbsAsked); now != asked {
		t.Errorf("the page asked for more while somebody typed:\n%s\nbefore\n%s", now, asked)
	}
	// Back shows the page as it was, from the browser's cache, and the line is empty there too.
	eval[bool](p, "back from another page", `window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }))`)
	if got := eval[string](p, "the line for typing", `document.getElementById("typed").value + `+bbsAnswer); got != "" {
		t.Errorf("back on the page the line has %q", got)
	}
	p.press("type a question", "how do i make soup")
	p.press("Enter", kb.Enter)
	p.snap("question", "")

	for _, step := range []struct{ key, want string }{{kb.ArrowUp, "X"}, {kb.ArrowUp, "?"}, {kb.ArrowDown, "X"}, {kb.ArrowDown, "typed"}, {kb.ArrowDown, "A"}} {
		p.press("an arrow", step.key)
		if got := eval[string](p, "the focus", bbsFocus); got != step.want {
			t.Errorf("an arrow goes to %s, want %s", got, step.want)
		}
	}
	p.press("a letter on a line", "g")
	if got := eval[string](p, "the focus", bbsFocus); got != "A" {
		t.Errorf("a letter typed on a line moves the focus to %s", got)
	}

	// Letters belong to the Start menu while it is open.
	openBBS(p, f.origin())
	p.click(".task .start")
	p.press("a letter in the Start menu", "w")
	if got := eval[string](p, "the line for typing", `document.getElementById("typed").value`); got != "" {
		t.Errorf("a letter in the Start menu lands in the line as %q", got)
	}

	for typed, path := range map[string]string{"a": "/messenger", "?": "/faq", "play": "/showcase", "ask the ai": "/messenger", "h": "/hero", "d": "/dashboard", "q": "/", "/x": "/", "[a]": "/messenger", "A.": "/messenger", "s)": "/sysop", "[?]": "/faq",
		"goodbye": "/", "logoff": "/", "exit bbs": "/", "doors": "/showcase"} {
		openBBS(p, f.origin())
		p.press("type "+typed, typed)
		if got := eval[string](p, "the page", `location.pathname`); got != "/bbs" {
			t.Fatalf("%q opens %s before Enter", typed, got)
		}
		p.press("Enter", kb.Enter)
		p.wait(typed+" leads to "+path, `location.pathname === `+jsString(path), 10*time.Second)
	}
}

// TestBBSWayOut: Exit, the close button and the browser's Back work, and there is always a way out in sight. The window
// fills the screen and comes back. It has no Minimize, since an empty wall helps nobody.
func TestBBSWayOut(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	for _, vp := range []viewport{
		{name: "bbs-out-1440", width: 1440, height: 900, scale: 1},
		{name: "bbs-out-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			// chromedp waits for ever on a page that Chrome takes back whole from its cache for Back.
			p := newTab(t, vp, chromedp.Flag("disable-features", "BackForwardCache,Translate"))
			for _, way := range []string{"#foot-exit", "#bbs .tb-close"} {
				openBBS(p, f.origin())
				if !eval[bool](p, "the way out in sight", bbsExit) {
					t.Error("Exit is out of sight")
				}
				p.press("a letter", "z")
				p.click(way)
				p.wait(way+" leaves", `location.pathname === "/"`, 10*time.Second)
				p.do("Back", chromedp.NavigateBack())
				p.wait("the menu again, with an empty line", `location.pathname === "/bbs" && document.getElementById("typed")?.value === "" && document.getElementById("so-far").textContent === ""`, 10*time.Second)
			}
			if eval[bool](p, "Minimize", `document.querySelector("#bbs .tb-min").checkVisibility()`) {
				t.Error("the window has a Minimize button")
			}
			w := wbOf(p)
			w.dblclick("double-click on the title", `WB.title(WB.win("BBS.EXE"))`)
			w.waitState("BBS.EXE", "max")
			if !eval[bool](p, "the way out in sight", bbsExit) {
				t.Error("over the whole screen Exit is out of sight")
			}
			for _, fault := range eval[[]string](p, "faults", pageFaults) {
				t.Errorf("over the whole screen: %s", fault)
			}
			p.snap("max", "")
			w.key("Escape", kb.Escape)
			w.waitState("BBS.EXE", "normal")
		})
	}
}

// TestBBSFits: at every size, and with text twice as large, the screen is whole: nothing is cut in the glass, the lines
// of a phone have the height of a thumb, and the way out stays in sight there. The foot covers no field.
func TestBBSFits(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	const cut = `[...document.querySelectorAll(".glass *")].filter((e) => e.checkVisibility({ visibilityProperty: true }) && !e.closest(".visually-hidden") && e.getBoundingClientRect().width > 1 &&
		(e.getBoundingClientRect().right > document.getElementById("glass").getBoundingClientRect().right + 1 || e.scrollWidth > e.clientWidth + 2 && getComputedStyle(e).display !== "inline" && e.tagName !== "INPUT"))
		.map((e) => (e.className || e.tagName) + ": " + e.textContent.trim().slice(0, 30))`
	for _, vp := range []viewport{
		{width: 320, height: 568, mobile: true}, {width: 360, height: 640, mobile: true}, {width: 390, height: 664, mobile: true}, {width: 390, height: 844, mobile: true},
		{width: 700, height: 900, mobile: true}, {width: 768, height: 1024}, {width: 941, height: 700}, {width: 960, height: 700}, {width: 1024, height: 768}, {width: 1366, height: 650}, {width: 1440, height: 900}, {width: 1920, height: 1080},
	} {
		vp.name, vp.scale = "bbs-fits", 1
		p := newTab(t, vp)
		for _, size := range []string{"", "200%"} {
			openBBS(p, f.origin())
			eval[bool](p, "the size of the text", `(document.documentElement.style.fontSize = `+jsString(size)+`, true)`)
			pause(t.Context(), 150*time.Millisecond)
			at := func(what string, got any) {
				t.Helper()
				t.Errorf("%d by %d, text %q: %s: %v", vp.width, vp.height, size, what, got)
			}
			if wide := eval[float64](p, "the width", `document.querySelector("main").scrollWidth - innerWidth`); wide > 0 {
				at("wider than the screen by", wide)
			}
			if got := eval[[]string](p, "what is cut", cut); len(got) > 0 {
				at("cut", got)
			}
			if got := eval[float64](p, "the head", `document.querySelector(".welcome").getBoundingClientRect().top - document.querySelector(".view h1").getBoundingClientRect().bottom`); got < 0 {
				at("the name lies on the welcome by", got)
			}
			if tall := eval[int](p, "lines that break", `[...document.querySelectorAll(".menu-lines a")].filter((a) => a.getBoundingClientRect().height > parseFloat(getComputedStyle(a).fontSize) * 1.9).length`); vp.width > 700 && size == "" && tall > 0 {
				at("lines of the menu that break", tall)
			}
			if vp.width > 700 {
				continue
			}
			if low := eval[float64](p, "the lines", `Math.min(...[...document.querySelectorAll(".menu-lines a, .foot .btn")].filter((a) => a.checkVisibility()).map((a) => a.getBoundingClientRect().height))`); low < 44 {
				at("a line for the thumb has a height of", low)
			}
			if !eval[bool](p, "the way out", bbsExit) {
				at("the way out", "out of sight")
			}
			eval[bool](p, "the field", `(document.getElementById("typed").focus(), true)`)
			pause(t.Context(), 150*time.Millisecond)
			if !eval[bool](p, "the field in sight", `(() => { const r = document.getElementById("typed").getBoundingClientRect(); return document.elementFromPoint(r.left + 20, r.top + r.height / 2)?.id === "typed"; })()`) {
				at("the field for typing", "covered")
			}
		}
	}
}

// TestBBSForEars: a screen reader hears the seven lines as a list of links, each with its name, its letter and what one
// finds there, and the field by its label.
func TestBBSForEars(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	p := newTab(t, viewport{name: "bbs-ears", width: 1440, height: 900, scale: 1})
	openBBS(p, f.origin())
	tree, err := chromedp.Call(p.ctx, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{})
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, n := range tree.Nodes {
		if !n.Ignored && n.Role != nil && n.Name != nil && slices.Contains([]string{`"link"`, `"textbox"`}, string(n.Role.Value)) {
			said = append(said, strings.ReplaceAll(strings.Trim(string(n.Name.Value), `"`), " ,", ",")) // Chrome puts a space between two boxes
		}
	}
	for _, want := range []string{
		"Ask the AI, letter A. A volunteer's computer answers.", "Which computers are awake, letter W. Volunteers share them.",
		"Games and Showcase, letter G. See what people made.", "Join with a computer, letter J. Share yours, with an invite code.",
		"Message the Sysop, letter S. By email. A person reads it.", "Help and rules, question mark. Short answers, and our rules.",
		"Exit, letter X. Back to the main page.", "Click a line, or type its letter and press Enter:",
	} {
		if !slices.Contains(said, want) {
			t.Errorf("a screen reader does not hear %q", want)
		}
	}
	if t.Failed() {
		t.Logf("it hears %q", said)
	}
}

// TestBBSWithoutScripts: without scripts the seven lines and Exit are there and lead on, and neither the count nor the
// line for typing is.
func TestBBSWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	for _, vp := range []viewport{
		{name: "bbs-plain-1440", width: 1440, height: 900, scale: 1},
		{name: "bbs-plain-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		p := newTab(t, vp)
		scriptsOff(p)
		p.do("open the menu", chromedp.Navigate(f.origin()+"/bbs"))
		want := 7
		if vp.mobile {
			want = 6 // the button at the foot is the seventh
		}
		if n := eval[int](p, "the lines", `[...document.querySelectorAll(".menu-lines a")].filter((a) => a.checkVisibility()).length`); n != want {
			t.Errorf("%s: %d lines without scripts, want %d", vp.name, n, want)
		}
		if got := eval[string](p, "what a script serves", `[...document.querySelectorAll("#count, #line, #lately, #gateway")].filter((e) => e.checkVisibility()).map((e) => e.id).join()`); got != "" {
			t.Errorf("%s: without scripts the page shows %s", vp.name, got)
		}
		p.snap("plain", "")
		p.do("a line", chromedp.Click(chromedp.CSS(`.menu-lines a[data-key="S"]`))) // p.click waits for a frame, which needs scripts
		p.wait("the reception desk", `location.pathname === "/sysop"`, 10*time.Second)
	}
}

// TestBBSMotion: the screen arrives line by line within a second and can be pressed at once, a beam and the block of
// light move, and Pause stops both.
func TestBBSMotion(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	p := newTab(t, viewport{name: "bbs-motion", width: 1440, height: 900, scale: 1})
	motion(p, "no-preference")
	openBBS(p, f.origin())
	p.wait("every line there", `[...document.querySelectorAll(".menu-lines li, .line")].every((l) => getComputedStyle(l).opacity === "1")`, 2*time.Second)
	const moving = `document.getAnimations().filter((a) => a.playState === "running" && document.getElementById("glass").contains(a.effect.target)).length`
	if n := eval[int](p, "what moves in the glass", moving); n < 2 {
		t.Errorf("%d things move in the glass, want the beam and the block of light", n)
	}
	p.click(".tray .calm")
	p.wait("everything still", moving+` === 0`, 3*time.Second)
}

// TestBBSAnswer: the answer to a typed word stands in sight, above the taskbar and the way out, on a low laptop and on a
// phone. Whoever types a question on a phone gets a link to tap, as high as a thumb, and the keyboard goes away.
func TestBBSAnswer(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	for _, vp := range []viewport{
		{width: 1366, height: 768}, {width: 1366, height: 650}, {width: 1366, height: 600}, {width: 1440, height: 900},
		{width: 412, height: 780, mobile: true}, {width: 360, height: 640, mobile: true}, {width: 320, height: 568, mobile: true}, {width: 844, height: 390, mobile: true},
	} {
		vp.name, vp.scale = "bbs-answer", 1
		p := newTab(t, vp)
		openBBS(p, f.origin())
		p.wait("the row Lately", `document.getElementById("lately").checkVisibility()`, 5*time.Second)
		if vp.mobile {
			p.typeInto("#typed", "what is a good soup recipe"+kb.Enter)
		} else {
			p.press("a question", "w", "hat is a good soup recipe", kb.Enter)
		}
		p.wait("the answer in sight", `(() => { const a = document.getElementById("answer"), r = a.getBoundingClientRect(), foot = document.querySelector(".foot").getBoundingClientRect();
			const low = getComputedStyle(document.querySelector(".foot")).position === "sticky" ? foot.top : document.querySelector("nav.task").getBoundingClientRect().top;
			return a.innerText.startsWith("That looks like a question.") && r.top > 0 && r.bottom <= low; })()`, 3*time.Second)
		p.snap(strconv.FormatInt(vp.width, 10)+"x"+strconv.FormatInt(vp.height, 10), "")
		const way = `[...document.querySelectorAll("#answer a")].filter((a) => a.checkVisibility())`
		want := "ask the AI"
		if vp.mobile {
			want = "Ask the AI"
			if tall := eval[float64](p, "the link", way+`[0]?.getBoundingClientRect().height ?? 0`); tall < 44 {
				t.Errorf("%d by %d: the link in the answer is %.0f px high", vp.width, vp.height, tall)
			}
			if on := eval[string](p, "the focus", bbsFocus); on == "typed" {
				t.Errorf("%d by %d: the keyboard stays over the answer", vp.width, vp.height)
			}
		}
		if got := eval[string](p, "the links", way+`.map((a) => a.textContent + " " + a.pathname).join()`); got != want+" /messenger" {
			t.Errorf("%d by %d: the answer links %q", vp.width, vp.height, got)
			continue
		}
		p.click(`#answer a` + map[bool]string{true: ".by-thumb", false: ""}[vp.mobile])
		p.wait("the messenger", `location.pathname === "/messenger"`, 10*time.Second)
	}
}

// TestBBSFieldFocus: whoever comes to the field for typing by Tab sees that the focus is there.
func TestBBSFieldFocus(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	p := newTab(t, viewport{name: "bbs-field", width: 1440, height: 900, scale: 1})
	openBBS(p, f.origin())
	const frame = `(() => { const s = getComputedStyle(document.querySelector(".prompt")); return s.outlineStyle + " " + s.outlineWidth; })()`
	if got := eval[string](p, "the frame", frame); got != "none 0px" && !strings.HasPrefix(got, "none") {
		t.Errorf("without the focus the field has the frame %q", got)
	}
	eval[bool](p, "the last line", `(document.querySelector('.menu-lines a[data-key="X"]').focus(), true)`)
	p.press("Tab", kb.Tab)
	if got := eval[string](p, "the focus and the frame", bbsFocus+` + " " + `+frame); got != "typed solid 2px" {
		t.Errorf("after Tab: %q", got)
	}
	p.snap("focus", "")
}

// TestBBSOnItsSide: a phone held sideways shows the first lines of the menu as the page opens.
func TestBBSOnItsSide(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	p := newTab(t, viewport{name: "bbs-side", width: 844, height: 390, scale: 1, mobile: true})
	openBBS(p, f.origin())
	const seen = `[...document.querySelectorAll(".menu-lines a")].filter((a) => a.getBoundingClientRect().bottom <= document.querySelector("nav.task").getBoundingClientRect().top).length`
	if n := eval[int](p, "the lines in sight", seen); n < 2 {
		t.Errorf("%d lines of the menu are in sight", n)
	}
	p.snap("side", "")
}

// TestBBSDoorInTheMenu: the Start menu with its sixteen lines is whole on a laptop, on a big screen with the browser's
// own bars, on a tablet and on the usual phones, down to Pause motion. At 1366 by 768 it is no higher than it was with
// fifteen lines (687 px). Where a screen is lower still it scrolls, with Message the Sysop in sight. BBS.EXE opens the
// menu of the BBS.
func TestBBSDoorInTheMenu(t *testing.T) {
	skipWithoutBrowser(t)
	f := startBBS(t)
	for _, c := range []struct {
		vp   viewport
		over float64 // how far it may scroll
	}{
		{viewport{name: "bbs-door-1920", width: 1920, height: 1080, scale: 1}, 0},
		{viewport{name: "bbs-door-1920-bars", width: 1920, height: 945, scale: 1}, 0},
		{viewport{name: "bbs-door-1920-low", width: 1920, height: 880, scale: 1}, 0},
		{viewport{name: "bbs-door-1440", width: 1440, height: 900, scale: 1}, 0},
		{viewport{name: "bbs-door-1366", width: 1366, height: 768, scale: 1}, 0},
		{viewport{name: "bbs-door-1366-low", width: 1366, height: 650, scale: 1}, 0},
		{viewport{name: "bbs-door-1280", width: 1280, height: 720, scale: 1}, 0},
		{viewport{name: "bbs-door-1280-low", width: 1280, height: 600, scale: 1}, 24},
		{viewport{name: "bbs-door-1024", width: 1024, height: 768, scale: 1, mobile: true}, 0},
		{viewport{name: "bbs-door-412", width: 412, height: 780, scale: 1, mobile: true}, 0},
		{viewport{name: "bbs-door-360", width: 360, height: 640, scale: 1, mobile: true}, 0},
		{viewport{name: "bbs-door-390", width: 390, height: 844, scale: 1, mobile: true}, 0},
		{viewport{name: "bbs-door-390-low", width: 390, height: 664, scale: 1, mobile: true}, 0},
	} {
		p := newTab(t, c.vp)
		openBBS(p, f.origin())
		p.click(".task .start")
		p.wait("the menu", `document.querySelector("#menu").matches(":popover-open")`, 3*time.Second)
		got := eval[[]float64](p, "the menu", `(() => { const m = document.getElementById("menu"), r = m.getBoundingClientRect(), s = m.querySelector('a[href="/sysop"]').getBoundingClientRect();
			return [m.scrollHeight - m.clientHeight, r.top, r.height, document.querySelector("nav.task").getBoundingClientRect().top - s.bottom]; })()`)
		t.Logf("%d by %d: the menu is %.0f px high and scrolls by %.0f", c.vp.width, c.vp.height, got[2], got[0])
		if got[0] > c.over || got[1] < 0 || got[3] < 0 {
			t.Errorf("%s: the menu scrolls by %.0f px, begins at %.0f, and Message the Sysop ends %.0f px above the taskbar", c.vp.name, got[0], got[1], got[3])
		}
		if c.vp.height == 768 && got[2] > 687 {
			t.Errorf("%s: the menu is %.0f px high, more than with fifteen lines", c.vp.name, got[2])
		}
		p.snap("menu", "")
		p.do("another page", chromedp.Navigate(f.origin()+"/security"))
		p.wait("its script", `!!window.CTFrame`, 10*time.Second)
		p.click(".task .start")
		p.click(`#menu a[href="/bbs"]`)
		p.wait("the BBS", `location.pathname === "/bbs"`, 10*time.Second)
	}
}
