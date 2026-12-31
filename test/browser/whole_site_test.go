package browser

// Every page of the site as a visitor meets it with fifteen computers on the network, for whoever looks at the site
// as a whole: the first screen and the page from its head to its foot, on a phone and on a laptop, with nothing moving.
//
//	mkdir -p <dir>; CT_BROWSER=1 CT_SITE_SAVE=<dir> go test -count=1 -timeout 20m -run 'TestWholeSite$' ./test/browser/
//
// CT_SITE_PAGES='dashboard messenger' takes those alone.

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// startWholeSite is one address with the pages of a gateway and the figures of startControlRoom: the shelves and the
// landing page come from the gateway, which writes them for each request, and what their scripts ask for from the
// stand-in API.
func startWholeSite(t *testing.T) *fakeAPI {
	t.Helper()
	s, f := startAdd(t), startControlRoom(t)
	heroes, arcade := startHeroSite(t), startArcadeAPI(t)
	f.leaderboard = arcade.leaderboard
	for _, card := range f.cardOf {
		card["enrolled_at"] = "2026-12-11T20:00:00Z"
	}
	f.answers = map[string]any{"/api/badges": library(), "/api/vouches": heroes.answers["/api/vouches"],
		"/api/site": map[string]any{"donate_url": "https://donate.stripe.com/test_pictures", "gateway_name": f.gatewayName}}
	to := func(address string) *httputil.ReverseProxy {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		return &httputil.ReverseProxy{FlushInterval: -1, Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			r.Out.Host = u.Host
		}}
	}
	pages, figures := to(s.origin), to(f.origin())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		own := strings.HasPrefix(r.URL.Path, "/api/showcase") || slices.Contains([]string{"/api/stickers", "/api/presence"}, r.URL.Path)
		if r.URL.Path == "/messenger" || strings.HasPrefix(r.URL.Path, "/_/") || strings.HasPrefix(r.URL.Path, "/api/") && !own {
			figures.ServeHTTP(w, r)
			return
		}
		pages.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	addr, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", srv.Listener.Addr())
	}
	f.port = addr.Port // the address that the cards of the computers give
	return f
}

// inParts is a picture of the whole page, put together from strips of it: Chrome draws nothing further down than
// 16,384 px and begins again at the top there.
func inParts(p *tab) []byte {
	p.t.Helper()
	const strip = 4000
	size := eval[[]float64](p, "the size of the page", `[innerWidth, document.documentElement.scrollHeight]`)
	k := p.vp.scale
	whole := image.NewRGBA(image.Rect(0, 0, int(size[0]*k), int(size[1]*k)))
	for y := 0.0; y < size[1]; y += strip {
		shot := run(p, "a strip", chromedp.Action[[]byte](func(ctx context.Context, tg *chromedp.Target) ([]byte, error) {
			beyond := true
			r, err := cdp.Call(ctx, tg, page.CaptureScreenshot, page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatPng, CaptureBeyondViewport: &beyond,
				Clip: &page.Viewport{X: 0, Y: y, Width: size[0], Height: min(strip, size[1]-y), Scale: 1}})
			if err != nil {
				return nil, err
			}
			return r.Data, nil
		}))
		pic, err := png.Decode(bytes.NewReader(shot))
		if err != nil {
			p.t.Fatal(err)
		}
		draw.Draw(whole, pic.Bounds().Add(image.Pt(0, int(y*k))), pic, pic.Bounds().Min, draw.Src)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, whole); err != nil {
		p.t.Fatal(err)
	}
	return out.Bytes()
}

// TestWholeSite: see the top of this file.
func TestWholeSite(t *testing.T) {
	skipWithoutBrowser(t)
	save := lookDir(t, "CT_SITE_SAVE")
	if save == nil {
		t.Skip("set CT_SITE_SAVE to a folder for the pictures")
	}
	f, only := startWholeSite(t), strings.Fields(os.Getenv("CT_SITE_PAGES"))
	for _, vp := range []viewport{
		{name: "site-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "site-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			for _, pg := range []struct{ name, path, ready string }{
				{"home", "/", `document.querySelectorAll("#net-svg .node").length > 0`},
				{"showcase", "/showcase", `document.querySelectorAll("#books [data-book]").length > 0`},
				{"entry-box-fighters", "/showcase/box-fighters", `true`},
				{"dashboard", "/dashboard", controlRoomReady},
				{"badges", "/badges", `document.images.length > 20`},
				{"leaderboard", "/leaderboard", `document.querySelectorAll("#machines > li[data-box]").length === 15`},
				{"hero", "/hero", shelfReady},
				{"hero-warden", "/hero/warden", heroReady},
				{"faq", "/faq", `document.querySelectorAll(".book[hidden]").length === 4`},
				{"security", "/security", `true`},
				{"donate", "/donate", `true`},
				{"browser-node", "/browser-node", `true`},
				{"sysop", "/sysop", `true`},
				{"bbs", "/bbs", `document.querySelector("#lately").checkVisibility()`},
				{"wrong-address", "/no-such-page", `true`},
				{"messenger", "/messenger", `document.images.length > 0`},
			} {
				if len(only) > 0 && !slices.Contains(only, pg.name) {
					continue
				}
				p := newTab(t, vp)
				write := func(what string, b []byte) {
					if err := save.WriteFile(pg.name+"-"+vp.name[len("site-"):]+"-"+what+".png", b, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				p.do("open "+pg.path, chromedp.Navigate(f.origin()+pg.path))
				p.wait("the page "+pg.path, `document.readyState === "complete" && document.fonts.status === "loaded" && `+pg.ready, 20*time.Second)
				pause(t.Context(), 1200*time.Millisecond) // what the scripts ask for
				p.wait("the pictures in sight", `[...document.images].every((i) => i.complete || i.loading === "lazy")`, 20*time.Second)
				write("first", run(p, "the first screen", chromedp.CaptureScreenshot()))
				eval[bool](p, "load all pictures", `(document.querySelectorAll("img[loading=lazy]").forEach((i) => { i.loading = "eager"; }), true)`)
				for eval[bool](p, "scroll on", `(() => { const y = scrollY; scrollBy({ top: innerHeight / 2, behavior: "instant" }); return scrollY > y; })()`) {
					pause(t.Context(), 80*time.Millisecond)
				}
				p.wait("the parts that load late", `!document.querySelector(".waits")`, 10*time.Second)
				eval[bool](p, "back to the head", `(scrollTo({ top: 0, behavior: "instant" }), true)`)
				p.wait("all pictures", `[...document.images].every((i) => i.complete)`, 20*time.Second)
				if broken := eval[[]string](p, "broken pictures", `[...document.images].filter((i) => i.getAttribute("src") && !i.naturalWidth).map((i) => i.src)`); len(broken) > 0 {
					t.Errorf("%s: pictures that do not load: %q", pg.path, broken)
				}
				p.do("draw all pictures", chromedp.Evaluate[chromedp.Void](`Promise.allSettled([...document.images].map((i) => i.decode()))`, chromedp.EvalAwaitPromise))
				pause(t.Context(), 500*time.Millisecond)
				t.Logf("%s is %.0f px long", pg.path, eval[float64](p, "its length", `document.documentElement.scrollHeight`))
				write("whole", inParts(p))
			}
		})
	}
}
