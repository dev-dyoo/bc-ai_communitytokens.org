package browser

import (
	"bytes"
	"context"
	"image/png"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// holdBack keeps the answers for those files of the site to itself until release is called.
func holdBack(t *testing.T, s *site, files ...string) (release func()) {
	t.Helper()
	rest, open := s.gw.Site, make(chan struct{})
	s.gw.Site = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(files, r.URL.Path) {
			select {
			case <-open:
			case <-r.Context().Done():
				return
			}
		}
		rest.ServeHTTP(w, r)
	})
	return func() { close(open) }
}

// startPlaying opens a premiere for a visitor who takes motion, and leaves the page to itself.
func startPlaying(p *tab, url string) {
	p.t.Helper()
	p.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
	p.do("open", chromedp.Evaluate[chromedp.Void](`void setTimeout(() => { location.href = `+jsString(url)+`; }, 0)`))
	p.wait("the first picture", `location.href === `+jsString(url)+` && !!document.querySelector(".skips") && !!document.querySelector(".rows-ahead") && document.styleSheets.length > 1`, 10*time.Second)
}

// paradeAt is how far the parade has walked, in milliseconds.
const paradeAt = `(() => { const a = document.querySelector(".mac-walks").getAnimations()[0]; return a ? Math.round(a.currentTime) : -1; })()`

// TestPremiereWaits: on a slow line the first picture stands until the doors, the parade and the cover are there,
// and its doors are shut also while their picture is on its way. It waits three seconds at the most, and Skip ends
// it at any time.
func TestPremiereWaits(t *testing.T) {
	skipWithoutBrowser(t)
	const cover, doors, bear = "/for-a-test/game.png", "/img/showcase/premiere-doors.webp", "/img/showcase/cast-bear.webp"
	for _, vp := range []viewport{{name: "premiere-waits-1440", width: 1440, height: 900, scale: 1}, {name: "premiere-waits-390", width: 390, height: 844, scale: 1, mobile: true}} {
		t.Run(vp.name, func(t *testing.T) {
			s := startPremieres(t)
			release := holdBack(t, s, cover, doors, bear)
			p := newTab(t, vp)
			startPlaying(p, s.origin+"/for-a-test/game")
			pause(t.Context(), time.Second)
			if at := eval[float64](p, "the parade", paradeAt); at != 0 {
				t.Errorf("without the cover the parade is %v ms on its way", at)
			}
			if got := eval[premiereState](p, "the first picture", premiereNow); !got.Play || got.Skip != "Skip" {
				t.Errorf("while it waits the page is %+v", got)
			}
			// The doorway shows shut doors: red, where the light behind them is yellow.
			shot, err := png.Decode(bytes.NewReader(run(p, "the picture", chromedp.CaptureScreenshot())))
			if err != nil {
				t.Fatal(err)
			}
			mid := eval[[]float64](p, "the doorway", `(() => { const r = document.querySelector(".door").getBoundingClientRect(); return [r.left + r.width * 0.3, r.top + r.height * 0.4]; })()`)
			if r, g, b, _ := shot.At(int(mid[0]), int(mid[1])).RGBA(); g > r/2 || b > r {
				t.Errorf("before the doors arrive the doorway has the colour %d %d %d", r>>8, g>>8, b>>8)
			}
			p.snap("shut", "")
			release()
			p.wait("the parade on its way", paradeAt+` > 0`, 1500*time.Millisecond)
			p.wait("the end of the opening", `!document.documentElement.classList.contains("play")`, 10*time.Second)
			if n := eval[int](p, "the cover", `document.querySelector(".cover").naturalWidth`); n != 720 {
				t.Errorf("at the end the cover is %d wide", n)
			}

			// A cover that never comes.
			never := startPremieres(t)
			holdBack(t, never, cover)
			vp.name += "-never"
			q := newTab(t, vp)
			q.before(`window.__first = 0; requestAnimationFrame(function look() {
				const a = document.querySelector(".mac-walks") && document.querySelector(".mac-walks").getAnimations()[0];
				if (a && !window.__first) window.__first = performance.now();
				if (a && a.currentTime > 0) window.__waited = performance.now() - window.__first; else requestAnimationFrame(look);
			});`)
			startPlaying(q, never.origin+"/for-a-test/game")
			q.wait("the parade on its way", `window.__waited > 0`, 6*time.Second)
			if got := eval[float64](q, "the wait", `window.__waited`); got < 2000 || got > 3600 {
				t.Errorf("the opening waited %.0f ms for a cover that never came, want 3000 at the most", got)
			}
			q.do("leave", chromedp.Navigate("about:blank"))
			startPlaying(q, never.origin+"/for-a-test/game")
			q.do("Skip", chromedp.Evaluate[chromedp.Void](`document.querySelector(".skips").click()`))
			pause(t.Context(), 3500*time.Millisecond)
			if got := eval[premiereState](q, "after Skip", premiereNow); got != (premiereState{Skip: "Again"}) {
				t.Errorf("Skip while it waits leaves the page %+v", got)
			}
		})
	}
}

// TestPremiereBehind: a premiere that opens in a tab behind another one plays when somebody first looks at it.
func TestPremiereBehind(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	front := newTab(t, viewport{name: "premiere-behind", width: 1280, height: 800, scale: 1})
	openShowcase(front, s.origin+"/for-a-test/book")
	var id target.ID
	background := true
	front.do("a tab behind", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		r, err := cdp.Call(ctx, tg, target.CreateTarget, target.CreateTargetParams{URL: s.origin + "/for-a-test/game", Background: &background})
		id = r.TargetID
		return err
	}))
	ctx, cancel := chromedp.NewContext(front.ctx, chromedp.WithTargetID(id))
	t.Cleanup(cancel)
	behind := &tab{t: t, ctx: ctx, vp: front.vp, dir: front.dir}
	behind.wait("the page", `document.readyState === "complete" && document.querySelector(".cover").naturalWidth === 720`, 10*time.Second)
	pause(t.Context(), 6*time.Second)
	if got := eval[string](behind, "the tab behind", `document.visibilityState + " " + document.documentElement.classList.contains("play") + " " + `+paradeAt); got != "hidden true 0" {
		t.Fatalf("after six seconds behind, the tab is %q, want it hidden with the opening at its start", got)
	}
	front.do("turn to it", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, target.ActivateTarget, target.ActivateTargetParams{TargetID: id})
		return err
	}))
	behind.wait("the opening", `document.visibilityState === "visible" && `+paradeAt+` > 0`, 2*time.Second)
	behind.wait("its end", `!document.documentElement.classList.contains("play")`, 8*time.Second)
}

// TestPremiereEarlyPress: the button to the maker's site takes no press while nobody can see it, and takes one from the moment
// that it stands there.
func TestPremiereEarlyPress(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	for _, size := range [][2]int64{{1440, 900}, {1200, 700}, {1024, 768}, {844, 390}, {390, 844}, {320, 568}} {
		p := newTab(t, viewport{name: "premiere-early", width: size[0], height: size[1], scale: 1})
		startPlaying(p, s.origin+"/for-a-test/game")
		p.wait("the opening on its way", paradeAt+` > 0`, 5*time.Second)
		for _, at := range []string{"300", "1500", "2500", "3400", "4600"} {
			got := eval[string](p, "at "+at, `(() => {
				for (const a of document.getAnimations()) { a.pause(); a.currentTime = `+at+`; }
				const seen = (el) => { let o = 1; for (; el; el = el.parentElement) o *= getComputedStyle(el).opacity; return o; };
				let hits = 0;
				for (let y = 2; y < innerHeight; y += 6) for (let x = 2; x < innerWidth; x += 6) { const el = document.elementFromPoint(x, y), b = el && el.closest(".ways .btn"); if (b) hits++; }
				return hits + " " + Math.round(seen(document.querySelector(".go")) * 100);
			})()`)
			if at != "4600" && got != "0 0" {
				t.Errorf("%d by %d after %s ms: the buttons take a press on %s in a hundred of their colour", size[0], size[1], at, got)
			}
			if at == "4600" && (len(got) < 5 || got[len(got)-4:] != " 100") && size[1] > 600 {
				t.Errorf("%d by %d after %s ms: the buttons take a press on %s in a hundred of their colour", size[0], size[1], at, got)
			}
		}
	}
}
