package browser

// A first visit, when the browser has nothing of the site yet: the figures come first. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -count=1 -run 'TestFirstVisit' ./test/browser/

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// patient stands before the site and holds back whatever the figures must not wait for, so the test sees the order
// in which a page asks and needs no clock. A script waits until the page has asked for its figures. A picture,
// every other call and a second one for the same figures wait until the test opens the gate.
type patient struct {
	site  http.Handler
	early []string // what the page asks the API for ahead of its scripts

	mu    sync.Mutex
	asked map[string]int
	all   chan struct{} // closed once each of early was asked for
	gate  chan struct{} // closed by the test
	held  []string      // the scripts that waited for those calls
}

const patience = 20 * time.Second // how long the test waits for what never comes

func (p *patient) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hold := func(until <-chan struct{}) {
		select {
		case <-until:
		case <-r.Context().Done():
		}
	}
	switch ext := path.Ext(r.URL.Path); {
	case strings.HasPrefix(r.URL.Path, "/api/"):
		p.mu.Lock()
		p.asked[r.URL.Path]++
		again := p.asked[r.URL.Path] > 1
		if !again && len(p.missing()) == 0 {
			select {
			case <-p.all:
			default:
				close(p.all)
			}
		}
		p.mu.Unlock()
		if again || !slices.Contains(p.early, r.URL.Path) {
			hold(p.gate)
		}
	case ext == ".js":
		p.mu.Lock()
		if len(p.missing()) > 0 {
			p.held = append(p.held, r.URL.Path)
		}
		p.mu.Unlock()
		hold(p.all)
	case ext == ".webp" || ext == ".png" || ext == ".svg":
		hold(p.gate)
	}
	p.site.ServeHTTP(w, r)
}

// missing are the calls of early that have not come yet. The caller holds mu.
func (p *patient) missing() []string {
	var out []string
	for _, a := range p.early {
		if p.asked[a] == 0 {
			out = append(out, a)
		}
	}
	return out
}

// TestFirstVisit: each page with figures on its first screen asks for them ahead of its scripts, shows them while
// every picture and every other answer is still on the way, and uses that first answer. Six connections are all that
// a browser opens to a server without HTTP/2, so a picture that takes one before its turn stops the page here.
func TestFirstVisit(t *testing.T) {
	skipWithoutBrowser(t)
	const digits = `/\d/.test(document.querySelector("%s")?.textContent) && `
	const boxes = `document.querySelectorAll("#net-svg .node").length > 0`
	for _, vp := range []viewport{
		{name: "first-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "first-1440", width: 1440, height: 900, scale: 1},
	} {
		for _, pg := range []struct {
			name, path string
			early      []string
			shown      string
		}{
			{"home", "/", []string{"/api/stats", "/api/boxes"}, fmt.Sprintf(digits, "[data-net-figure=tokens_all]") + boxes + ` && document.querySelector("#net-status").textContent === ""`},
			{"dashboard", "/dashboard", []string{"/api/stats", "/api/boxes"}, fmt.Sprintf(digits, "[data-stat=tokens_all]") + boxes},
			{"heroes", "/hero", []string{"/api/boxes", "/api/heroes"}, `document.querySelectorAll("#hero-dir-list .hero-dir-card").length === 15`},
			{"bbs", "/bbs", []string{"/api/stats", "/api/boxes"}, `/^\d+ of \d+ shared computers are awake\.$/.test(document.querySelector("#count")?.textContent)`},
			{"messenger", "/messenger", []string{"/api/boxes", "/api/browser-nodes"}, `!!document.querySelector("#status")?.textContent.startsWith("Connected to ")`},
		} {
			t.Run(vp.name+"-"+pg.name, func(t *testing.T) {
				to, err := url.Parse(startWholeSite(t).origin())
				if err != nil {
					t.Fatal(err)
				}
				door := &patient{early: pg.early, asked: map[string]int{}, all: make(chan struct{}), gate: make(chan struct{}),
					site: &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(to); r.Out.Host = to.Host },
						ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) }}} // for a call that the page gave up
				srv := httptest.NewServer(door)
				t.Cleanup(srv.Close)
				open := sync.OnceFunc(func() { close(door.gate) })
				t.Cleanup(open) // ahead of srv.Close, which waits for every answer

				p := newTab(t, vp)
				p.before(`AbortSignal.timeout = null`)                                                                // no call of common.js gives up, so what waits for one shows
				p.do("open "+pg.path, chromedp.Evaluate[chromedp.Void]("location.href = "+jsString(srv.URL+pg.path))) // Navigate would wait for the pictures
				select {
				case <-door.all:
				case <-time.After(patience):
					door.mu.Lock()
					defer door.mu.Unlock()
					t.Fatalf("%s waits for its scripts %q before it asks for %q", pg.path, door.held, door.missing())
				}
				p.wait("the figures of "+pg.path+", with the pictures and all other answers still on the way", pg.shown, patience)
				open()
				p.wait("the whole page", `document.readyState === "complete"`, 20*time.Second)
				if bad := eval[[]string](p, "CSP violations", `window.__csp || []`); len(bad) > 0 {
					t.Errorf("%s breaks the policy: %q", pg.path, bad)
				}
			})
		}
	}
}

// TestFirstVisitLater: a tab that opens in the background asks for its figures with the page, and shows none. When
// somebody comes to it, maybe an hour later, it asks anew.
func TestFirstVisitLater(t *testing.T) {
	skipWithoutBrowser(t)
	for _, pg := range []struct {
		name, path, shown string
		early             []string
	}{
		{"home", "/", `document.querySelectorAll("#net-svg .node").length > 0`, []string{"/api/stats", "/api/boxes"}},
		{"dashboard", "/dashboard", `document.querySelectorAll("#net-svg .node").length > 0`, []string{"/api/stats", "/api/boxes"}},
		{"messenger", "/messenger", `document.querySelector("#status").textContent.startsWith("Connected to ")`, []string{"/api/boxes", "/api/browser-nodes"}},
	} {
		t.Run(pg.name, func(t *testing.T) {
			var mu sync.Mutex
			asked := map[string]int{}
			count := func() []int {
				mu.Lock()
				defer mu.Unlock()
				return []int{asked[pg.early[0]], asked[pg.early[1]]}
			}
			srv := siteHeldBack(t, func(p string) <-chan struct{} {
				mu.Lock()
				defer mu.Unlock()
				asked[p]++
				return nil
			})
			p := newTab(t, viewport{name: "later-1440", width: 1440, height: 900, scale: 1})
			p.before(`window.__away = true; Object.defineProperty(document, "hidden", { get: () => window.__away });`)
			p.do("open "+pg.path, chromedp.Navigate(srv.URL+pg.path))
			p.wait("the early answers", `document.readyState === "complete" && `+hasAnswers(pg.early), patience)
			if got := count(); !slices.Equal(got, []int{1, 1}) {
				t.Errorf("in the background %s asked for %q %d times, want once each", pg.path, pg.early, got)
			}
			p.do("come to the tab", chromedp.Evaluate[chromedp.Void](`window.__away = false; document.dispatchEvent(new Event("visibilitychange"))`))
			p.wait("the figures", pg.shown, patience)
			if got := count(); slices.Min(got) < 2 {
				t.Errorf("%s shows what it asked for in the background: %q asked %d times", pg.path, pg.early, got)
			}
		})
	}
}
