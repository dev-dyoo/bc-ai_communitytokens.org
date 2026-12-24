package browser

// Buttons rest grey and light up on hover and keyboard focus, in headless Chrome at 1920x1080 and
// 390x844. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run TestButtonHover ./test/browser/
//
// With CT_HOVER_SHOTS=<dir> (and CT_HOVER_LABEL=before|after) it also saves the landing page's
// buttons and the messenger's compose row, at rest and hovered, into <dir>.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/past5/communitytokens.org/web"
)

const (
	hoverGrey  = "rgb(192, 192, 192)"
	hoverGreen = "rgb(57, 255, 20)"
	hoverInk   = "rgb(0, 0, 0)"
)

func TestButtonHover(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []viewport{
		{name: "hover-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "hover-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { hoverWalk(t, vp) })
	}
}

// btnLook is the face of a button as drawn: its colours and its four border colours.
type btnLook struct {
	Bg, Color, Top, Right, Bottom, Left, Weight, Transition string
	Hover                                                   bool
}

func (l btnLook) String() string {
	return fmt.Sprintf("bg %s text %s borders %s %s %s %s", l.Bg, l.Color, l.Top, l.Right, l.Bottom, l.Left)
}

func lookOf(p *tab, sel string) btnLook {
	p.t.Helper()
	js := `(() => { const e = document.querySelector(` + jsString(sel) + `), s = getComputedStyle(e);
		return JSON.stringify({ Bg: s.backgroundColor, Color: s.color, Top: s.borderTopColor, Right: s.borderRightColor,
			Bottom: s.borderBottomColor, Left: s.borderLeftColor, Weight: s.fontWeight, Transition: s.transitionDuration,
			Hover: matchMedia("(hover: hover)").matches }); })()`
	var l btnLook
	if err := json.Unmarshal([]byte(eval[string](p, "look of "+sel, js)), &l); err != nil {
		p.t.Fatal(err)
	}
	return l
}

// pointer moves the mouse to the middle of sel, scrolled into view.
func pointer(p *tab, sel string) {
	p.t.Helper()
	c := eval[[]float64](p, "centre of "+sel, `(() => { const e = document.querySelector(`+jsString(sel)+`);
		e.scrollIntoView({ block: "center", behavior: "instant" }); const r = e.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; })()`)
	p.do("move to "+sel, chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, c[0], c[1]))
	pause(p.t.Context(), 50*time.Millisecond)
}

func pointerAway(p *tab) {
	p.t.Helper()
	p.do("move away", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, 1, 1))
	pause(p.t.Context(), 50*time.Millisecond)
}

// tabTo presses Tab until sel has the focus, and says whether it got there by the keyboard.
func tabTo(p *tab, sel string) bool {
	p.t.Helper()
	eval[bool](p, "reset focus", `(() => { document.activeElement.blur(); window.scrollTo(0, 0); return true; })()`)
	for i := 0; i < 80; i++ {
		p.do("tab", chromedp.KeyEvent(kb.Tab))
		if eval[bool](p, "focus", `document.activeElement === document.querySelector(`+jsString(sel)+`) && document.activeElement.matches(":focus-visible")`) {
			return true
		}
	}
	return false
}

func hoverShot(p *tab, vp viewport, page, state, sel string) {
	p.t.Helper()
	dir := os.Getenv("CT_HOVER_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // G703: a developer's own CT_HOVER_SHOTS directory
		p.t.Fatal(err)
	}
	b := run(p, "screenshot "+page+" "+state, chromedp.Screenshot(chromedp.CSS(sel)))
	label := os.Getenv("CT_HOVER_LABEL")
	if label == "" {
		label = "shot"
	}
	if err := os.WriteFile(filepath.Join(dir, //nolint:gosec // G703: a developer's own CT_HOVER_SHOTS directory
		fmt.Sprintf("%s-%s-%s-%s.png", label, vp.name[strings.Index(vp.name, "-")+1:], page, state)), b, 0o600); err != nil {
		p.t.Fatal(err)
	}
}

// pressed says whether a face is drawn pressed: dark edges on the top and left, light on the bottom
// and right, the reverse of a resting face.
func pressed(p *tab, sel string) bool {
	return eval[bool](p, "bevel of "+sel, `(() => { const s = getComputedStyle(document.querySelector(`+jsString(sel)+`));
		const v = (c) => c.match(/\d+/g).slice(0, 3).reduce((a, b) => a + +b, 0);
		return v(s.borderTopColor) < v(s.borderBottomColor) && v(s.borderLeftColor) < v(s.borderRightColor); })()`)
}

// checkButton walks one primary button through rest, hover, keyboard focus and mousedown.
func checkButton(t *testing.T, p *tab, what, sel string, fine bool) {
	t.Helper()
	pointerAway(p)
	rest := lookOf(p, sel)
	if rest.Bg != hoverGrey {
		t.Errorf("%s rests %s, want the grey face %s", what, rest.Bg, hoverGrey)
	}
	if pressed(p, sel) {
		t.Errorf("%s rests with a pressed bevel", what)
	}
	if rest.Transition != "0s" && rest.Transition != "" {
		t.Errorf("%s has a transition %q under reduced motion", what, rest.Transition)
	}

	if tabTo(p, sel) {
		f := lookOf(p, sel)
		if f.Bg != hoverGreen || f.Color != hoverInk {
			t.Errorf("%s with keyboard focus is %s, want green %s and dark text", what, f, hoverGreen)
		}
		if got := eval[string](p, "focus ring", `getComputedStyle(document.querySelector(`+jsString(sel)+`)).outlineStyle`); got == "none" {
			t.Errorf("%s with keyboard focus has no focus ring", what)
		}
		eval[bool](p, "blur", `(() => { document.activeElement.blur(); return true; })()`)
	} else {
		t.Errorf("%s: Tab never reached it", what)
	}

	if !fine {
		t.Logf("%s: this viewport reports no hover, so only focus and press are checked", what)
	} else {
		pointer(p, sel)
		h := lookOf(p, sel)
		if h.Bg != hoverGreen || h.Color != hoverInk {
			t.Errorf("%s hovered is %s, want green %s and dark text", what, h, hoverGreen)
		}
		if h.Top == h.Bottom {
			t.Errorf("%s hovered lost its bevel: %s", what, h)
		}
		if pressed(p, sel) {
			t.Errorf("%s hovered shows the pressed bevel before the mouse goes down", what)
		}
	}

	c := eval[[]float64](p, "centre", `(() => { const e = document.querySelector(`+jsString(sel)+`); e.scrollIntoView({ block: "center", behavior: "instant" });
		const r = e.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; })()`)
	p.do("mouse down", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, c[0], c[1]), chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, c[0], c[1], chromedp.ButtonType(input.MouseButtonLeft), chromedp.ClickCount(1)))
	if !pressed(p, sel) {
		t.Errorf("%s on mousedown does not show the pressed bevel: %s", what, lookOf(p, sel))
	}
	// Release away from the button so that no click follows.
	p.do("mouse up", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, 1, 1), chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, 1, 1, chromedp.ButtonType(input.MouseButtonLeft), chromedp.ClickCount(1)))
	pointerAway(p)
}

func hoverWalk(t *testing.T, vp viewport) {
	s := startSite(t)
	s.gw.Chat = web.Chat()
	p := newTab(t, vp)
	finePointer(p)
	p.do("open the landing page", chromedp.Navigate(s.origin+"/"))
	p.wait("fonts", `document.fonts.status === "loaded"`, 10*time.Second)
	fine := eval[bool](p, "hover media", `matchMedia("(hover: hover)").matches`)

	// No button on the page rests green.
	green := eval[[]string](p, "resting faces", `[...document.querySelectorAll("button:not([class^=tb-]), a.button")]
		.filter((e) => getComputedStyle(e).backgroundColor !== "`+hoverGrey+`")
		.map((e) => e.tagName.toLowerCase() + "." + e.className + "#" + e.id + " " + getComputedStyle(e).backgroundColor)`)
	if len(green) > 0 {
		t.Errorf("landing page buttons that do not rest grey: %q", green)
	}

	hoverShot(p, vp, "landing", "rest", ".buttons")
	checkButton(t, p, "Join the Community", `.buttons a.button[href="#share-your-computer"]`, fine)
	if fine {
		pointer(p, `.buttons a.button[href="#share-your-computer"]`)
		hoverShot(p, vp, "landing", "hover", ".buttons")
		pointerAway(p)
	}

	// The DONATE image shows a cue on hover.
	if fine {
		pointer(p, "a.donate-head")
		if got := eval[string](p, "donate hover", `getComputedStyle(document.querySelector("a.donate-head img")).outlineStyle`); got == "none" {
			t.Error("the DONATE image shows no cue on hover")
		}
		pointerAway(p)
		if got := eval[string](p, "donate rest", `getComputedStyle(document.querySelector("a.donate-head img")).outlineStyle`); got != "none" {
			t.Errorf("the DONATE image rests with an outline %q", got)
		}
	}

	// The messenger: Send, a disabled Stop, and the title-bar buttons.
	p.do("open the messenger", chromedp.Navigate(s.origin+"/messenger"))
	p.wait("the messenger", `!!document.querySelector("#send") && document.fonts.status === "loaded"`, 10*time.Second)
	fine = eval[bool](p, "hover media", `matchMedia("(hover: hover)").matches`)

	// Every button rests grey but the chosen one of a pair of modes, which is navy.
	green = eval[[]string](p, "resting faces", `[...document.querySelectorAll("button.btn")]
		.filter((e) => getComputedStyle(e).backgroundColor !== (e.matches('.btn-mode[aria-pressed="true"]') ? "rgb(0, 0, 128)" : "`+hoverGrey+`"))
		.map((e) => "#" + e.id + " " + getComputedStyle(e).backgroundColor)`)
	if len(green) > 0 {
		t.Errorf("messenger buttons that do not rest grey, or navy for the chosen mode: %q", green)
	}

	hoverShot(p, vp, "messenger", "rest", ".compose")
	checkButton(t, p, "Send", "#send", fine)
	if fine {
		pointer(p, "#send")
		hoverShot(p, vp, "messenger", "hover", ".compose")
		pointerAway(p)

		// Stop shares the Send slot inside the unified prompt box and stays hidden while idle.
		if !eval[bool](p, "stop hidden at rest", `document.querySelector("#stop").hidden && document.querySelector("#stop").disabled`) {
			t.Error("#stop should be hidden and disabled while idle")
		}

		rest := eval[string](p, "title button", `getComputedStyle(document.querySelector(".tb-min .wb")).backgroundColor`)
		pointer(p, ".tb-min")
		hov := eval[string](p, "title button", `getComputedStyle(document.querySelector(".tb-min .wb")).backgroundColor`)
		if rest != hoverGrey || hov == rest || hov == hoverGreen {
			t.Errorf("the title-bar button goes from %s to %s on hover, want grey to a lighter face and not green", rest, hov)
		}
		pointerAway(p)
	}
}

// finePointer gives a phone emulation the mouse the test drives: it reports a coarse pointer and no
// hover otherwise.
func finePointer(p *tab) {
	p.t.Helper()
	p.do("fine pointer", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, emulation.SetTouchEmulationEnabled, emulation.SetTouchEmulationEnabledParams{Enabled: false}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"},
				{Name: "hover", Value: "hover"}, {Name: "any-hover", Value: "hover"},
				{Name: "pointer", Value: "fine"}, {Name: "any-pointer", Value: "fine"}}})
		return err
	}))
}
