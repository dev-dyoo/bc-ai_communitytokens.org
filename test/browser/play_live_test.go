package browser

// The Box Fighters card on / and /showcase, served by the gateway itself in headless Chrome (ADR
// 0066). The game's address is answered here, so the test reaches no outside server: it loads when
// the visitor presses Play here, and a frame to any other address stays empty.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestPlayLive ./test/browser/

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/chromedp"
)

// outsideStub answers every https request of a tab with a small page, and keeps the addresses.
type outsideStub struct {
	mu   sync.Mutex
	urls []string
}

func (o *outsideStub) seen() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.urls)
}

func answerOutside(p *tab) *outsideStub {
	p.t.Helper()
	o := &outsideStub{}
	body := []byte("<!doctype html><title>stub</title><p>the game</p>")
	err := chromedp.Listen(p.ctx, func(ev any) {
		e, ok := ev.(*fetch.EventRequestPaused)
		if !ok {
			return
		}
		o.mu.Lock()
		o.urls = append(o.urls, e.Request.URL)
		o.mu.Unlock()
		go func(id fetch.RequestID) {
			_ = chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, _ = cdp.Call(ctx, tg, fetch.FulfillRequest, fetch.FulfillRequestParams{RequestID: id, ResponseCode: 200, Body: body,
					ResponseHeaders: []*fetch.HeaderEntry{{Name: "Content-Type", Value: "text/html"}}})
				return nil
			}))
		}(e.RequestID)
	})
	if err != nil {
		p.t.Fatal(err)
	}
	p.do("answer outside requests", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, fetch.Enable, fetch.EnableParams{Patterns: []*fetch.RequestPattern{{URLPattern: "https://*"}}})
		return err
	}))
	return o
}

func TestPlayLive(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	const game = "https://fighters.app.communitytokens.org/"
	s := startSite(t)
	for _, c := range []struct {
		path string
		vp   viewport
	}{
		{"/showcase", viewport{name: "play-showcase", width: 1280, height: 900, scale: 1}},
		{"/", viewport{name: "play-home", width: 1280, height: 900, scale: 1}},
		{"/showcase", viewport{name: "play-phone", width: 375, height: 812, scale: 1}},
	} {
		t.Run(c.vp.name, func(t *testing.T) {
			p := newTab(t, c.vp)
			out := answerOutside(p)
			p.do("open", chromedp.Navigate(s.origin+c.path))
			p.wait("the picture", `(() => { const i = document.querySelector(".play-live-screen img"); if (i) i.scrollIntoView({ block: "center" }); return !!i && i.complete && i.naturalWidth > 0; })()`, 10*time.Second)
			if got := out.seen(); len(got) != 0 {
				t.Errorf("before anyone pressed Play, the page asked for %q", got)
			}
			p.snap("card", "")
			x := eval[float64](p, "x", `(() => { const r = document.querySelector("[data-play-live]").getBoundingClientRect(); return r.x + r.width / 2 + 0.01; })()`)
			y := eval[float64](p, "y", `(() => { const r = document.querySelector("[data-play-live]").getBoundingClientRect(); return r.y + r.height / 2 + 0.01; })()`)
			p.do("press Play here", chromedp.MouseClickXY(x, y))
			settles(p, "the game's frame", `document.querySelector(".play-live-screen iframe") !== null`)
			for end := time.Now().Add(5 * time.Second); len(out.seen()) == 0 && time.Now().Before(end); pause(t.Context(), 50*time.Millisecond) {
			}
			if got := out.seen(); !slices.Equal(got, []string{game}) {
				t.Errorf("Play here asked for %q, want %q", got, game)
			}
			got := eval[string](p, "frame", `(() => { const f = document.querySelector(".play-live-screen iframe"); return [f.src, f.getAttribute("sandbox"), f.getAttribute("allow"), f.title, document.activeElement === f].join(" | "); })()`)
			if want := game + " | allow-scripts allow-same-origin | autoplay | Box Fighters | true"; got != want {
				t.Errorf("frame %q, want %q", got, want)
			}
			if eval[bool](p, "overflow", `document.documentElement.scrollWidth > innerWidth`) {
				t.Error("the page is wider than the screen")
			}
			eval[bool](p, "another address", `(() => { const f = document.createElement("iframe"); f.src = "https://example.org/"; document.body.append(f); return true; })()`)
			pause(t.Context(), 400*time.Millisecond)
			if got := strings.Join(out.seen(), " "); strings.Contains(got, "example.org") {
				t.Errorf("a frame reached another address: %s", got)
			}
		})
	}
}
