package browser

// The landing page's ticker: its three lines run from right to left on a wide screen and take turns on a
// phone, in headless Chrome at 1920x1080 and 390x844. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run TestTicker ./test/browser/
//
// With CT_HOVER_SHOTS=<dir> it also saves the ticker, moving and at rest, into <dir>.

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

func TestTicker(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []viewport{
		{name: "ticker-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "ticker-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { tickerWalk(t, vp) })
	}
}

func motion(p *tab, value string) {
	p.t.Helper()
	p.do("motion "+value, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, value) }))
	pause(p.t.Context(), 100*time.Millisecond)
}

// tickerX is the left edge of the first line now.
func tickerX(p *tab) float64 {
	return eval[float64](p, "ticker position", `document.querySelector(".ticker .line").getBoundingClientRect().left`)
}

// drift is how far the ticker moves in 500 ms, in px; a seam in the loop gets a second try.
func drift(p *tab) float64 {
	p.t.Helper()
	for i := 0; i < 3; i++ {
		a := tickerX(p)
		pause(p.t.Context(), 500*time.Millisecond)
		if d := tickerX(p) - a; d > -200 && d < 1 {
			return d
		}
	}
	return 1000
}

var tickerLines = []string{"1999: The People Shared Music.", "2026: The People Share Compute.", "The Next Frontier: Community-Powered Intelligence."}

// linesInSight are the lines of the ticker that a visitor sees, whole, once each.
const linesInSight = `[...document.querySelectorAll(".ticker .line")].filter((l) => l.checkVisibility({ opacityProperty: true })).filter((l) => {
	const r = l.getBoundingClientRect(), t = document.querySelector(".ticker").getBoundingClientRect();
	return r.left >= t.left - 1 && r.right <= t.right + 1 && r.top >= t.top - 1 && r.bottom <= t.bottom + 1 && l.scrollWidth <= l.clientWidth + 1;
}).map((l) => l.textContent)`

func tickerWalk(t *testing.T, vp viewport) {
	s := startSiteOn(t, inApril) // a day without the greeting of TestNewYear
	p := newTab(t, vp)
	finePointer(p)
	p.do("open the landing page", chromedp.Navigate(s.origin+"/"))
	p.wait("fonts", `document.fonts.status === "loaded"`, 10*time.Second)
	overflow := func(when string) {
		t.Helper()
		if o := eval[float64](p, "overflow", `document.documentElement.scrollWidth - window.innerWidth`); o > 0 {
			t.Errorf("%s the page scrolls sideways by %.0f px", when, o)
		}
	}

	motion(p, "no-preference")
	if h := eval[float64](p, "its height", `document.querySelector(".zipper").getBoundingClientRect().height / parseFloat(getComputedStyle(document.documentElement).fontSize)`); h > 3.1 {
		t.Errorf("the moving ticker is %.1f rem high, want one strip", h)
	}
	overflow("while the ticker moves")
	hoverShot(p, vp, "ticker", "moving", ".zipper")
	// The three lines read once to a screen reader: the copy is hidden from it.
	text := eval[string](p, "accessible text", `(() => { const c = document.querySelector(".ticker").cloneNode(true);
		c.querySelectorAll("[aria-hidden=true]").forEach((e) => e.remove()); return c.textContent.replace(/\s+/g, " "); })()`)
	for _, w := range tickerLines {
		if n := strings.Count(text, w); n != 1 {
			t.Errorf("%q is in the accessible ticker %d times: %q", w, n, text)
		}
	}

	if vp.mobile {
		// Every line has its turn, alone and whole.
		var seen []string
		for end := time.Now().Add(20 * time.Second); len(seen) < 3 && time.Now().Before(end); pause(t.Context(), 200*time.Millisecond) {
			got := eval[[]string](p, "the line in sight", linesInSight)
			if len(got) > 1 {
				t.Fatalf("a phone shows %q at once", got)
			}
			if len(got) == 1 && !slices.Contains(seen, got[0]) {
				seen = append(seen, got[0])
			}
		}
		slices.SortFunc(seen, func(a, b string) int { return slices.Index(tickerLines, a) - slices.Index(tickerLines, b) })
		if !slices.Equal(seen, tickerLines) {
			t.Errorf("in twenty seconds a phone showed %q", seen)
		}
	} else {
		const run = `getComputedStyle(document.querySelector(".ticker .run"))`
		if got := eval[[]string](p, "the run", `[`+run+`.animationName, `+run+`.animationPlayState, String(document.querySelector(".ticker .copy").getClientRects().length > 0)]`); !slices.Equal(got, []string{"ticker", "running", "true"}) {
			t.Errorf("the ticker does not run with its copy behind it: %q", got)
		}
		// It holds at 1999 for four seconds, then moves leftwards at a readable speed.
		if got := eval[[]string](p, "the first lines", linesInSight); len(got) == 0 || got[0] != tickerLines[0] {
			t.Errorf("the ticker opens with %q", got)
		}
		begin := tickerX(p)
		p.wait("it to move", `document.querySelector(".ticker .line").getBoundingClientRect().left < `+strconv.FormatFloat(begin-5, 'f', 1, 64), 10*time.Second)
		if speed := -drift(p) * 2; speed < 50 || speed > 90 {
			t.Errorf("the ticker moves at %.0f px a second, want 60 to 80", speed)
		}
		pointer(p, ".ticker")
		p.wait("the pause under the pointer", run+`.animationPlayState === "paused"`, 5*time.Second)
		if d := drift(p); d != 0 {
			t.Errorf("under the pointer the ticker moved %.1f px", d)
		}
		pointerAway(p)
		p.wait("the ticker going on", run+`.animationPlayState === "running"`, 5*time.Second)
	}

	// Its own button stops it, by the keyboard too, and the three lines then stand whole.
	if !tabTo(p, ".hush") {
		t.Error("Tab never reached the button that pauses the ticker")
	}
	p.do("press it", chromedp.KeyEvent(kb.Enter))
	atRest := func(when string) {
		t.Helper()
		inSight := tickerLines
		if vp.mobile { // the strip is one line high there, and a finger brings the others
			inSight = tickerLines[:1]
		}
		settles(p, "the lines "+when, `JSON.stringify(`+linesInSight+`) === `+jsString(`["`+strings.Join(inSight, `","`)+`"]`))
		if vp.mobile {
			const slide = `document.querySelector(".ticker").scrollTo({ behavior: "instant", left: `
			p.do("to the end of the strip", chromedp.Evaluate[chromedp.Void](slide+`9999 })`))
			settles(p, "the end of the last line "+when, `document.querySelectorAll(".ticker .line")[2].getBoundingClientRect().right <= document.querySelector(".ticker").getBoundingClientRect().right + 1`)
			p.do("back to its start", chromedp.Evaluate[chromedp.Void](slide+`0 })`))
		}
		if d := drift(p); d != 0 {
			t.Errorf("%s the ticker moved %.1f px", when, d)
		}
		overflow(when)
	}
	atRest("after a press on Pause motion")
	p.do("press it again", chromedp.KeyEvent(kb.Enter))
	p.wait("motion again", `!document.documentElement.classList.contains("still")`, 5*time.Second)
	motion(p, "reduce")
	atRest("under reduced motion")
	hoverShot(p, vp, "ticker", "at-rest", ".zipper")
}

// num reads a number out of a map that came back from the page.
func num(m map[string]any, k string) float64 {
	v, _ := m[k].(float64)
	return v
}
