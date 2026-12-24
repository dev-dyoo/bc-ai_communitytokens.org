package browser

// The dashboard's map of gateways (ADR 0060): the opening view, the world, a peer's boxes, the ways
// to move it, and a peer that fails or lies. The hub is the stand-in API of dashboard_test.go and
// each peer is a loopback server of its own; TestNetworkMapLive runs two real gateways.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestNetworkMap ./test/browser/

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/internal/gateway"
)

// mapPeer is another gateway's public address: it answers /api/boxes and keeps what it was asked.
type mapPeer struct {
	id, origin string

	mu      sync.Mutex
	status  int    // the answer's status
	body    string // its body
	noCORS  bool   // leaves Access-Control-Allow-Origin out, as an older gateway does
	slow    string // "hold" never answers; "trickle" sends a byte of its body every 100 ms
	hits    int
	dropped []time.Duration // how long each slow read lasted before the page gave it up
	headers []http.Header
}

func startMapPeer(t *testing.T, id string, boxes []standIn) *mapPeer {
	t.Helper()
	p := &mapPeer{id: id, status: 200, body: peerBoxes(boxes)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/boxes" {
			http.NotFound(w, r)
			return
		}
		p.mu.Lock()
		p.hits++
		p.headers = append(p.headers, r.Header.Clone())
		status, body, noCORS, slow := p.status, p.body, p.noCORS, p.slow
		p.mu.Unlock()
		if !noCORS {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		w.Header().Set("Content-Type", "application/json")
		if slow != "" {
			p.stall(w, r, slow)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p.origin = "http://" + id + ".localhost:" + u.Port()
	return p
}

// stall answers nothing, or a list with no end a byte at a time, until the page drops the request.
func (p *mapPeer) stall(w http.ResponseWriter, r *http.Request, slow string) {
	begun := time.Now()
	for sent := 0; r.Context().Err() == nil; sent++ {
		if slow == "trickle" {
			_, _ = io.WriteString(w, map[bool]string{true: "[", false: " "}[sent == 0])
			_ = http.NewResponseController(w).Flush()
		}
		pause(r.Context(), 100*time.Millisecond)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dropped = append(p.dropped, time.Since(begun))
}

func (p *mapPeer) answer(status int, body string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status, p.body = status, body
}

// stallFrom makes the answers from here on hold or trickle, or "" come at once, and forgets the reads
// dropped so far.
func (p *mapPeer) stallFrom(slow string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.slow, p.dropped = slow, nil
}

func (p *mapPeer) drops() []time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.dropped)
}

func (p *mapPeer) hit() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hits
}

// peerBoxes is a gateway's /api/boxes: the boxes given, the last one offline when there are several.
func peerBoxes(boxes []standIn) string {
	list := []map[string]any{}
	for i, b := range boxes {
		status := "online"
		if i > 0 && i == len(boxes)-1 {
			status = "offline"
		}
		list = append(list, map[string]any{"name": b.name, "location": b.place, "status": status, "in_flight": 0})
	}
	b, _ := json.Marshal(list)
	return string(b)
}

var (
	frankfurtBoxes = []standIn{{"mainhattan-rig", "Frankfurt"}, {"sachsenhausen-lab", "Sachsenhausen"}, {"bockenheim-mini", "Bockenheim"}}
	singaporeBoxes = []standIn{{"tiong-bahru-den", "Tiong Bahru"}, {"jurong-tower", "Jurong"}}
)

// gatewayEntry is a peer's entry in /api/constellation, online with its place declared.
func gatewayEntry(id, name, place, origin string, lat, lon any, online, total int) map[string]any {
	g := map[string]any{"id": id, "self": false, "name": name, "public_url": origin, "location": place, "status": "online",
		"online_boxes": online, "total_boxes": total, "capabilities": []string{"chat"}, "models": []string{}, "calls_24h": 1, "tokens_24h": 2}
	if lat != nil {
		g["lat"], g["lon"] = lat, lon
	}
	return g
}

func vancouver() map[string]any {
	g := gatewayEntry("self", "Vancouver Community Gateway", "Vancouver, BC", "", 49.28, -123.12, 5, 5)
	g["self"] = true
	return g
}

func (f *fakeAPI) setGateways(gws ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gateways = gws
}

const (
	mapView    = `document.querySelector("#net-svg").dataset.view`
	mapLabels  = `document.fonts.status === "loaded" && document.querySelector("#dash-status").textContent.startsWith("Live")`
	markOf     = `document.querySelector('#net-svg .gw-mark[data-gateway="%s"]')`
	clusterOf  = `document.querySelector('#net-svg .cluster[data-gateway="%s"]')`
	shownMarks = `[...document.querySelectorAll("#net-svg .gw-mark")].filter((g) => g.getClientRects().length > 0)`
	optionsOf  = `[...document.querySelectorAll("#net-go option")].map((o) => o.textContent.replace(/[\u2068\u2069]/g, ""))`
	// The home cluster's drawing: where every part of it is on the screen.
	homeDrawing = `JSON.stringify([...document.querySelectorAll('#net-svg .cluster[data-gateway="self"] :is(image, text, tspan, line, .pc)')].map((e) => {
		const r = e.getBoundingClientRect(), d = document.querySelector("#net-svg").getBoundingClientRect();
		return [e.tagName, e.textContent, Math.round((r.x - d.x) * 10) / 10, Math.round((r.y - d.y) * 10) / 10, Math.round(r.width * 10) / 10, Math.round(r.height * 10) / 10];
	}))`
)

// openMap opens the dashboard and waits for the boxes and the gateways in the list.
func openMap(t *testing.T, p *tab, f *fakeAPI, boxes, gateways int) {
	t.Helper()
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the opening view", fmt.Sprintf(`%s && %s === "gateway" && document.querySelectorAll("#net-svg .node").length === %d && %s.length === %d`,
		mapLabels, mapView, boxes, optionsOf, gateways+2), 15*time.Second) // and the prompt and the world
	p.do("show the map", chromedp.Evaluate[chromedp.Void](`document.querySelector("#network-window").scrollIntoView({ block: "center", behavior: "instant" })`))
	pause(t.Context(), 200*time.Millisecond)
}

// goTo picks an entry of the list of gateways.
func (p *tab) goTo(value string) {
	p.t.Helper()
	p.do("go to "+value, chromedp.Evaluate[chromedp.Void](`(() => {
		const s = document.querySelector("#net-go");
		s.value = `+jsString(value)+`;
		s.dispatchEvent(new Event("change", { bubbles: true }));
	})()`))
}

// at is the middle of the element the expression gives, in the viewport.
func (p *tab) at(what, expr string) (x, y float64) {
	p.t.Helper()
	c := eval[[]float64](p, what, `(() => { const r = (`+expr+`).getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2]; })()`)
	return c[0], c[1]
}

// checkMap checks what the map shows now: each gateway's picture, each computer, each label and each
// control sits inside the drawing and touches no other.
func checkMap(t *testing.T, p *tab, what string) {
	t.Helper()
	bad := eval[[]string](p, "the map's geometry", `(() => {
		const R = (el) => el.getBoundingClientRect();
		const svg = document.querySelector("#net-svg"), d = R(svg);
		const shown = (el) => el.getClientRects().length > 0 && R(el).width > 0;
		const items = [];
		for (const g of svg.querySelectorAll(".gw-mark, .cluster .gateway, .node")) {
			const of = g.dataset.gateway || g.dataset.box || g.closest(".cluster").dataset.gateway;
			for (const el of g.querySelectorAll("image, .pc, text")) if (shown(el) && (el.tagName !== "text" || el.textContent)) items.push([of + "'s " + (el.tagName === "text" ? "label" : "picture"), R(el)]);
		}
		for (const el of document.querySelectorAll("#net button, #net select, #net a")) if (shown(el)) items.push(["the control " + (el.id || el.textContent), R(el)]);
		const out = [];
		items.forEach(([w, a], i) => {
			if (a.left < d.left - 0.5 || a.right > d.right + 0.5 || a.top < d.top - 0.5 || a.bottom > d.bottom + 0.5) out.push(w + " is outside the drawing");
			for (const [o, b] of items.slice(i + 1))
				if (a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5) out.push(w + " overlaps " + o);
		});
		return out;
	})()`)
	for _, b := range bad {
		t.Errorf("%s, %s: %s", p.vp.name, what, b)
	}
}

// finishMap is finish for a page that reads peers: those reads are allowed, and counted.
func (p *tab) finishMap(f *fakeAPI, peers ...*mapPeer) {
	p.t.Helper()
	p.mu.Lock()
	p.urls = slices.DeleteFunc(p.urls, func(u string) bool {
		return slices.ContainsFunc(peers, func(o *mapPeer) bool { return u == o.origin+"/api/boxes" })
	})
	p.mu.Unlock()
	p.finish(&site{port: f.port})
}

func skipWithoutBrowser(t *testing.T) {
	t.Helper()
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
}

// mapViewports are the projector, a laptop and a phone. what starts the names of the screenshots.
func mapViewports(what string) []viewport {
	return []viewport{
		{name: "map-" + what + "-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "map-" + what + "-1512x860", width: 1512, height: 860, scale: 1},
		{name: "map-" + what + "-390x844", width: 390, height: 844, scale: 2, mobile: true},
	}
}

// checkMapText checks that at 1920 wide every text of the map's window is at least 20 px.
func checkMapText(t *testing.T, p *tab) {
	t.Helper()
	if p.vp.width < 1920 {
		return
	}
	if small := eval[[]string](p, "the map's text sizes", `[...document.querySelectorAll("#network-window *")]
		.filter((el) => [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim()) && el.getClientRects().length && !el.closest(".visually-hidden") && parseFloat(getComputedStyle(el).fontSize) < 20)
		.map((el) => el.tagName + " " + el.textContent.slice(0, 30))`); len(small) > 0 {
		t.Errorf("text under 20 px in the map's window: %q", small)
	}
}

// startMapAPI is startFakeAPI with the gateway's name on /api/site, as the hub gives it.
func startMapAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := startFakeAPI(t)
	f.gatewayName = "Vancouver Community Gateway"
	return f
}

// TestNetworkMapAlone: with no peers the page opens on the gateway and its boxes at full size. The
// controls work: out to the world with the gateway marked, in again, and home to the same drawing.
func TestNetworkMapAlone(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:5], callEvents(typical[:5]))
	for _, vp := range mapViewports("alone") {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "alone"
			openMap(t, p, f, 5, 1)
			if tr := eval[string](p, "the cluster's scale", `(() => { const m = `+fmt.Sprintf(clusterOf, "self")+`.transform.baseVal.consolidate().matrix; return [m.a, m.d, m.e, m.f].join(" "); })()`); tr != "1 1 0 0" {
				t.Errorf("the opening view is drawn at %q, want 1 1 0 0", tr)
			}
			before := eval[string](p, "the opening drawing", homeDrawing)
			checkMap(t, p, "opening view")
			checkNetwork(t, p, typical[:5])
			p.snap("opening", "#network-window")
			for i := 0; i < 8 && eval[string](p, "out", `document.querySelector("#net-out").getAttribute("aria-disabled")`) != "true"; i++ {
				p.click("#net-out")
			}
			p.wait("the world", mapView+` === "world" && `+shownMarks+`.length === 1`, 5*time.Second)
			checkMap(t, p, "the world")
			if got := eval[string](p, "the mark", shownMarks+`[0].querySelector("text").textContent`); !strings.Contains(strings.ReplaceAll(got, "Community", " Community "), "Vancouver") || !strings.Contains(got, "Place not declared") || !strings.Contains(got, "5 of 5 boxes online") {
				t.Errorf("a gateway with no declared place is marked %q", got)
			}
			p.snap("world", "#network-window")
			p.click("#net-home")
			p.wait("home", mapView+` === "gateway"`, 5*time.Second)
			if after := eval[string](p, "the drawing after home", homeDrawing); after != before {
				t.Errorf("home gives another drawing than the opening view:\n%s\n%s", after, before)
			}
			checkPage(t, p)
			checkFits(t, p)
			p.finish(&site{port: f.port})
		})
	}
}

// TestNetworkMapWorld: with one and two peers the page still opens on its own gateway; the world
// shows each gateway's picture, name, declared place and boxes online, joined to the hub by a still
// dashed line, with nothing touching. Going to a peer reads its boxes from it, every 2 seconds and
// with no key or cookie, draws them, and links to its dashboard; leaving stops the reads.
func TestNetworkMapWorld(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:5], callEvents(typical[:5]))
	frankfurt, singapore := startMapPeer(t, "frankfurt", frankfurtBoxes), startMapPeer(t, "singapore", singaporeBoxes)
	all := []map[string]any{vancouver(),
		gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", frankfurt.origin, 50.11, 8.68, 2, 3),
		gatewayEntry("singapore", "Singapore Community Gateway", "Singapore", singapore.origin, 1.35, 103.82, 1, 2)}
	for _, vp := range mapViewports("world") {
		for _, n := range []int{2, 3} {
			t.Run(fmt.Sprintf("%s-%d", vp.name, n), func(t *testing.T) {
				f.setGateways(all[:n]...)
				vp := vp
				vp.name = fmt.Sprintf("%s-%d", vp.name, n)
				p := newTab(t, vp)
				p.name = "gateways"
				openMap(t, p, f, 5, n)
				p.do("a cookie the peer must not get", chromedp.Evaluate[chromedp.Void](`void (document.cookie = "probe=1; domain=localhost")`))
				before := eval[string](p, "the opening drawing", homeDrawing)
				checkMap(t, p, "opening view")
				p.snap("opening", "#network-window")
				if vp.width == 1920 {
					p.snap("opening-screen", "")
				}
				reads := frankfurt.hit()

				p.goTo("world")
				p.wait("the world", fmt.Sprintf(`%s === "world" && %s.length === %d`, mapView, shownMarks, n), 5*time.Second)
				checkMap(t, p, "the world")
				for _, g := range all[:n] {
					id, _ := g["id"].(string)
					got := eval[string](p, "the mark of "+id, `[...`+fmt.Sprintf(markOf, id)+`.querySelectorAll("tspan")].map((e) => e.textContent).join(" ").replace(/[\u2068\u2069]/g, "")`)
					want := fmt.Sprintf("%s %s %v of %v boxes online", g["name"], g["location"], g["online_boxes"], g["total_boxes"])
					if got != want {
						t.Errorf("%s is marked %q, want %q", id, got, want)
					}
				}
				if got := eval[string](p, "the heartbeat lines", `[...document.querySelectorAll("#net-svg .beat")].map((l) => { const s = getComputedStyle(l); return s.strokeDasharray !== "none" && s.animationName; }).join(" ")`); got != strings.TrimSpace(strings.Repeat("none ", n-1)) {
					t.Errorf("the lines to the hub are %q, want %d still dashed ones", got, n-1)
				}
				if got := p.text("#net-places"); !strings.Contains(got, "heartbeat") {
					t.Errorf("the line under the world reads %q", got)
				}
				checkFits(t, p)
				checkMapText(t, p)
				p.snap("world", "#network-window")
				if vp.width != 1512 {
					p.snap("world-screen", "")
				}
				if frankfurt.hit() != reads {
					t.Error("the page read a peer's boxes before it was in view at cluster size")
				}

				p.goTo("frankfurt")
				peer := fmt.Sprintf(clusterOf, "frankfurt")
				p.wait("Frankfurt's boxes", peer+`.querySelectorAll(".node").length === 3 && `+peer+`.querySelectorAll('.node[data-status="online"]').length === 2`, 8*time.Second)
				checkMap(t, p, "Frankfurt")
				checkFits(t, p)
				checkMapText(t, p)
				if got := eval[string](p, "the link", `(() => { const a = document.querySelector("#net-visit"); return [a.hidden, a.href, a.target, a.rel].join(" "); })()`); got != "false "+frankfurt.origin+"/dashboard _blank noopener noreferrer" {
					t.Errorf("the link to the peer's dashboard is %q", got)
				}
				if eval[bool](p, "Try it", `[...document.querySelectorAll("#cards [data-f=box]")].some((e) => e.textContent.includes("mainhattan"))`) {
					t.Error("a peer's box has a card on this dashboard")
				}
				p.snap("peer", "#network-window")
				if vp.width != 1512 {
					p.snap("peer-screen", "")
				}
				reads = frankfurt.hit()
				pause(t.Context(), 4500*time.Millisecond)
				if d := frankfurt.hit() - reads; d < 1 || d > 3 {
					t.Errorf("%d reads of the peer in 4.5 s, want one every 2 s", d)
				}

				p.click("#net-home")
				p.wait("home", mapView+` === "gateway" && document.querySelector("#net-visit").hidden`, 5*time.Second)
				pause(t.Context(), 300*time.Millisecond)
				reads = frankfurt.hit()
				if after := eval[string](p, "the drawing after home", homeDrawing); after != before {
					t.Errorf("home gives another drawing than the opening view:\n%s\n%s", after, before)
				}
				pause(t.Context(), 3*time.Second)
				if d := frankfurt.hit() - reads; d != 0 {
					t.Errorf("%d reads of the peer after leaving it", d)
				}
				if n == 2 && singapore.hit() != 0 {
					t.Error("a gateway outside the constellation was read")
				}
				if !eval[bool](p, "storage", `localStorage.length === 0 && sessionStorage.length === 0`) {
					t.Error("the map writes browser storage")
				}
				p.do("drop the cookie", chromedp.Evaluate[chromedp.Void](`void (document.cookie = "probe=; domain=localhost; max-age=0")`))
				checkPage(t, p)
				p.finishMap(f, frankfurt, singapore)
			})
		}
	}
	for _, h := range frankfurt.headers {
		if h.Get("Cookie") != "" || h.Get("Authorization") != "" || h.Get("Referer") != "" {
			t.Errorf("the peer was sent %v", h)
		}
	}
}

// TestNetworkMapNeighbours: gateways in one city, beside a declared place on the far side of the
// world and two that declare none. The marks keep apart, the two with no place sit beside the map,
// and at cluster size each gateway has room of its own.
func TestNetworkMapNeighbours(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	surrey, unplaced := startMapPeer(t, "surrey", singaporeBoxes), startMapPeer(t, "roaming", frankfurtBoxes)
	f.setGateways(vancouver(),
		gatewayEntry("surrey", "Surrey Community Gateway", "Surrey, BC", surrey.origin, 49.19, -122.85, 1, 2),
		gatewayEntry("suva", "Suva Community Gateway", "Suva", surrey.origin, -18.14, 178.44, 1, 2),
		gatewayEntry("roaming", "Roaming Gateway", "Somewhere in Vancouver", unplaced.origin, nil, nil, 2, 3),
		gatewayEntry("quiet", "Quiet Gateway", "", unplaced.origin, nil, nil, 2, 3))
	for _, vp := range mapViewports("near") {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "neighbours"
			openMap(t, p, f, 3, 5)
			p.goTo("world")
			p.wait("the world", mapView+` === "world"`, 5*time.Second)
			p.snap("world", "#network-window")
			checkMap(t, p, "neighbours in the world")
			if n := eval[int](p, "the marks", shownMarks+`.length`); n != 5 {
				t.Errorf("%d gateways are marked, want 5", n)
			}
			if out := eval[[]string](p, "gateways with no place", `(() => {
				const b = document.querySelector("#net-svg .beside").getBoundingClientRect();
				return ["self", "surrey", "suva", "roaming", "quiet"].filter((id) => {
					const r = document.querySelector('#net-svg .gw-mark[data-gateway="' + id + '"] image').getBoundingClientRect();
					const within = r.left >= b.left - 1 && r.right <= b.right + 1 && r.top >= b.top - 1 && r.bottom <= b.bottom + 1;
					return within !== (id === "roaming" || id === "quiet");
				});
			})()`); len(out) > 0 {
				t.Errorf("on the wrong side of the map's edge: %q", out)
			}
			p.goTo("surrey")
			p.wait("Surrey's boxes", fmt.Sprintf(clusterOf, "surrey")+`.querySelectorAll(".node").length === 2`, 8*time.Second)
			checkMap(t, p, "Surrey beside Vancouver")
			p.goTo("roaming")
			p.wait("the boxes of a gateway with no place", fmt.Sprintf(clusterOf, "roaming")+`.querySelectorAll(".node").length === 3`, 8*time.Second)
			checkMap(t, p, "a gateway with no place")
			p.finishMap(f, surrey, unplaced)
		})
	}
}

// TestNetworkMapCrowd: 25 peers, most of them close together in Europe. The map draws the 20 the
// page may read, says how many more there are, and keeps the pictures, the texts and the controls it
// draws apart; a gateway with no room for its picture keeps its dot and its place in the list.
func TestNetworkMapCrowd(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	all := []map[string]any{vancouver()}
	for i := range 25 {
		id := fmt.Sprintf("peer-%02d", i)
		all = append(all, gatewayEntry(id, "Peer "+strconv.Itoa(i)+" Community Gateway", "Town "+strconv.Itoa(i), "https://"+id+".example.org",
			45+float64(i%5), 2+1.5*float64(i), 1, 2))
	}
	f.setGateways(all...)
	for _, vp := range mapViewports("crowd") {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "crowd"
			openMap(t, p, f, 3, 21)
			p.goTo("world")
			p.wait("the world", mapView+` === "world"`, 5*time.Second)
			checkMap(t, p, "a crowd")
			checkFits(t, p)
			if got := p.text("#net-places"); !strings.Contains(got, "5 more gateways are listed below") {
				t.Errorf("the line under the world reads %q", got)
			}
			if over := eval[int](p, "the line under a crowd", `(() => { const l = document.querySelector("#net-places"); return l.scrollWidth - l.clientWidth; })()`); over > 0 {
				t.Errorf("the line under the world is cut %d px short: %q", over, p.text("#net-places"))
			}
			if n := eval[int](p, "the dots", `[...document.querySelectorAll("#net-svg .dot")].filter((d) => d.getClientRects().length > 0).length`); n != 21 {
				t.Errorf("%d dots, want one for each of the 21 gateways", n)
			}
			if ms := run(p, "the time to draw it", chromedp.Evaluate[float64](`new Promise((done) => {
				let t0 = 0;
				requestAnimationFrame(() => { t0 = performance.now(); });
				window.dispatchEvent(new Event("resize"));
				requestAnimationFrame(() => done(performance.now() - t0));
			})`, chromedp.EvalAwaitPromise)); ms > 250 {
				t.Errorf("the crowd takes %.0f ms to draw", ms)
			} else {
				t.Logf("the crowd takes %.0f ms to draw", ms)
			}
			p.snap("world", "#network-window")
			p.finish(&site{port: f.port})
		})
	}
}

// TestNetworkMapMoves: a drag, the wheel, the keys, a double-click, a click on a gateway and two
// fingers move the map; a plain wheel and one finger leave it to the page, and a maximized window
// takes the plain wheel.
func TestNetworkMapMoves(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	frankfurt := startMapPeer(t, "frankfurt", frankfurtBoxes)
	f.setGateways(vancouver(), gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", frankfurt.origin, 50.11, 8.68, 2, 3))
	home := fmt.Sprintf(clusterOf, "self")
	matrix := `(() => { const m = ` + home + `.transform.baseVal.consolidate().matrix; return [m.a, m.e, m.f].map((v) => Math.round(v * 100) / 100); })()`

	p := newTab(t, viewport{name: "map-moves-1920x1080", width: 1920, height: 1080, scale: 1})
	p.name = "moves"
	openMap(t, p, f, 3, 2)
	x, y := p.at("the drawing", `document.querySelector("#net-svg")`)
	// next lets the frame a move asked for be drawn.
	next := func() {
		p.do("a frame", chromedp.Evaluate[chromedp.Void](`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done())))`, chromedp.EvalAwaitPromise))
	}
	goHome := func() {
		t.Helper()
		p.click("#net-home")
		next()
		if m := eval[[]float64](p, "home", matrix); !slices.Equal(m, []float64{1, 0, 0}) {
			t.Fatalf("home gives %v", m)
		}
	}
	left := chromedp.ButtonType(input.MouseButtonLeft)
	held := func(e *input.DispatchMouseEventParams) { e.Buttons = 1 }
	p.do("drag", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x+200, y+40),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x+200, y+40, left, chromedp.ClickCount(1)),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x+180, y+40, left, held),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x+140, y+50, left, held),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, x+140, y+50, left, chromedp.ClickCount(1)))
	next()
	if m := eval[[]float64](p, "after the drag", matrix); !slices.Equal(m, []float64{1, -60, 10}) {
		t.Errorf("a drag of -60, 10 moves the map to %v", m)
	}
	goHome()

	// wheel sends one turn over the drawing and tells whether the page kept it from scrolling.
	wheel := func(mod string, dy int) bool {
		t.Helper()
		took := eval[bool](p, "wheel "+mod, fmt.Sprintf(`!document.querySelector("#net-svg").dispatchEvent(new WheelEvent("wheel",
			{ deltaY: %d, clientX: %f, clientY: %f, bubbles: true, cancelable: true, %s }))`, dy, x, y, mod))
		next()
		return took
	}
	if wheel("ctrlKey: false", 100) || !slices.Equal(eval[[]float64](p, "after a plain wheel", matrix), []float64{1, 0, 0}) {
		t.Error("a plain wheel over the map does not go to the page")
	}
	for _, mod := range []string{"ctrlKey: true", "metaKey: true"} {
		if !wheel(mod, -40) || eval[[]float64](p, "after "+mod, matrix)[0] <= 1 {
			t.Errorf("the wheel with %s does not zoom the map in", mod)
		}
		goHome()
	}
	for i := 0; i < 12; i++ {
		wheel("ctrlKey: true", 120)
	}
	if got := eval[string](p, "zoomed out by the wheel", mapView); got != "world" {
		t.Errorf("the wheel leaves the view at %q", got)
	}

	// A click on a gateway goes to it.
	mx, my := p.at("Frankfurt's picture", fmt.Sprintf(markOf, "frankfurt")+`.querySelector("image")`)
	p.do("click Frankfurt", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, mx, my),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, mx, my, left, chromedp.ClickCount(1)),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, mx, my, left, chromedp.ClickCount(1)))
	p.wait("Frankfurt's boxes", fmt.Sprintf(clusterOf, "frankfurt")+`.querySelectorAll(".node").length === 3`, 8*time.Second)
	if got := eval[string](p, "the list", `document.querySelector("#net-go").value`); got != "frankfurt" {
		t.Errorf("the list shows %q", got)
	}

	// Keys, while the map has the focus.
	p.do("focus the map", chromedp.Evaluate[chromedp.Void](`document.querySelector("#net").focus({ preventScroll: true })`))
	key := func(k string) bool {
		t.Helper()
		took := eval[bool](p, "key "+k, `!document.activeElement.dispatchEvent(new KeyboardEvent("keydown", { key: `+jsString(k)+`, bubbles: true, cancelable: true }))`)
		next()
		return took
	}
	if !key("0") || !slices.Equal(eval[[]float64](p, "after 0", matrix), []float64{1, 0, 0}) {
		t.Error("0 does not go home")
	}
	for k, want := range map[string]func(m []float64) bool{
		"ArrowLeft":  func(m []float64) bool { return m[1] > 0 && m[2] == 0 },
		"ArrowRight": func(m []float64) bool { return m[1] < 0 && m[2] == 0 },
		"ArrowUp":    func(m []float64) bool { return m[2] > 0 && m[1] == 0 },
		"ArrowDown":  func(m []float64) bool { return m[2] < 0 && m[1] == 0 },
		"+":          func(m []float64) bool { return m[0] == 2 },
		"=":          func(m []float64) bool { return m[0] == 2 },
	} {
		if !key(k) || !want(eval[[]float64](p, "after "+k, matrix)) {
			t.Errorf("the key %s gives %v", k, eval[[]float64](p, "after "+k, matrix))
		}
		key("0")
	}
	key("-")
	if got := eval[string](p, "after minus", mapView); got != "world" {
		t.Errorf("minus leaves the view at %q", got)
	}
	if key("a") || key("Tab") {
		t.Error("the map takes keys it does not use")
	}
	key("0")
	if eval[bool](p, "a key with Ctrl", `!document.activeElement.dispatchEvent(new KeyboardEvent("keydown", { key: "+", ctrlKey: true, bubbles: true, cancelable: true }))`) {
		t.Error("the map takes the browser's own zoom keys")
	}

	// A double-click zooms in where it lands.
	pause(t.Context(), 600*time.Millisecond) // past the click on Frankfurt above
	x, y = p.at("the drawing", `document.querySelector("#net-svg")`)
	p.do("double-click", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x+100, y),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x+100, y, left, chromedp.ClickCount(1)),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, x+100, y, left, chromedp.ClickCount(1)),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x+100, y, left, chromedp.ClickCount(2)),
		chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, x+100, y, left, chromedp.ClickCount(2)))
	next()
	if m := eval[[]float64](p, "after a double-click", matrix); m[0] != 2 {
		t.Errorf("a double-click gives %v, want twice the size", m)
	}
	p.snap("double-click", "#network-window")
	goHome()

	p.click("#network-window .tb-max")
	next()
	x, y = p.at("the drawing, maximized", `document.querySelector("#net-svg")`)
	if !wheel("ctrlKey: false", -40) || eval[[]float64](p, "maximized", matrix)[0] <= 1 {
		t.Error("a plain wheel over the maximized map does not zoom it")
	}
	p.goTo("world")
	next()
	checkMap(t, p, "maximized world")
	p.snap("maximized-world", "")
	p.goTo("frankfurt")
	p.wait("Frankfurt's boxes, maximized", fmt.Sprintf(clusterOf, "frankfurt")+`.querySelectorAll(".node").length === 3`, 8*time.Second)
	checkMap(t, p, "maximized peer")
	p.snap("maximized-peer", "")
	// A closed window reads no peer.
	p.click("#network-window .tb-close")
	pause(t.Context(), 300*time.Millisecond)
	reads := frankfurt.hit()
	pause(t.Context(), 2500*time.Millisecond)
	if d := frankfurt.hit() - reads; d != 0 {
		t.Errorf("%d reads of the peer while the map's window is closed", d)
	}
	p.finishMap(f, frankfurt)

	q := newTab(t, viewport{name: "map-moves-390x844", width: 390, height: 844, scale: 2, mobile: true})
	q.name = "moves"
	openMap(t, q, f, 3, 2)
	x, y = q.at("the drawing", `document.querySelector("#net-svg")`)
	touch := func(kind input.DispatchTouchEventType, points ...float64) {
		t.Helper()
		var at []*input.TouchPoint
		for i := 0; i+1 < len(points); i += 2 {
			id := float64(i / 2)
			at = append(at, &input.TouchPoint{X: points[i], Y: points[i+1], ID: &id})
		}
		q.do("touch", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			_, err := cdp.Call(ctx, tg, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: kind, TouchPoints: at})
			return err
		}))
	}
	still := eval[[]float64](q, "before a finger", matrix)
	scroll := eval[float64](q, "the page's scroll", `scrollY`)
	touch(input.DispatchTouchEventTypeTouchStart, x, y+60)
	for i := 1.0; i <= 6; i++ {
		touch(input.DispatchTouchEventTypeTouchMove, x, y+60-20*i)
	}
	touch(input.DispatchTouchEventTypeTouchEnd)
	pause(t.Context(), 400*time.Millisecond)
	if m := eval[[]float64](q, "after one finger", matrix); !slices.Equal(m, still) {
		t.Errorf("one finger moved the map from %v to %v", still, m)
	}
	if now := eval[float64](q, "the page's scroll", `scrollY`); now <= scroll {
		t.Errorf("one finger over the map left the page at %v, want it scrolled", now)
	}
	x, y = q.at("the drawing", `document.querySelector("#net-svg")`)
	touch(input.DispatchTouchEventTypeTouchStart, x-20, y, x+20, y)
	for i := 1.0; i <= 5; i++ {
		touch(input.DispatchTouchEventTypeTouchMove, x-20-4*i, y+6*i, x+20+4*i, y+6*i)
	}
	touch(input.DispatchTouchEventTypeTouchEnd)
	pause(t.Context(), 100*time.Millisecond)
	if m := eval[[]float64](q, "after two fingers", matrix); m[0] < 1.8 || m[0] > 2.2 || m[2] >= 0 {
		t.Errorf("two fingers spread to twice their distance give %v, want about twice the size", m)
	}
	q.finishMap(f, frankfurt)
}

// TestNetworkMapTrouble: a peer that fails, answers something else, answers too much, lets no other
// site read it or is offline shows its last heartbeat's totals or grey, and the rest of the page goes
// on. Its names and places stay text, cut to length, and at most 16 of its boxes are drawn.
func TestNetworkMapTrouble(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	peer := startMapPeer(t, "frankfurt", frankfurtBoxes)
	entry := gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", peer.origin, 50.11, 8.68, 2, 3)
	f.setGateways(vancouver(), entry)
	p := newTab(t, viewport{name: "map-trouble-1920x1080", width: 1920, height: 1080, scale: 1})
	p.name = "trouble"
	p.expect("/api/boxes", 500)
	cluster := fmt.Sprintf(clusterOf, "frankfurt")
	words := `[...` + cluster + `.querySelectorAll(".gateway tspan")].map((e) => e.textContent).join(" ")`
	failed := cluster + `.querySelectorAll(".node").length === 0 && ` + words + `.includes("2 of 3 boxes online at its last heartbeat") && ` + words + `.includes("could not be read")`

	openMap(t, p, f, 3, 2)
	p.goTo("frankfurt")
	p.wait("its boxes", cluster+`.querySelectorAll(".node").length === 3`, 8*time.Second)
	for _, c := range []struct {
		name, body string
		status     int
	}{
		{"an error", `{"error":{"message":"no"}}`, 500},
		{"a page", `<html><script>window.__owned = 1</script></html>`, 200},
		{"an object", `{"boxes":[]}`, 200},
		{"nothing", ``, 200},
		{"too much", `[{"name":"big","location":"` + strings.Repeat("a", 2<<20) + `","status":"online"}]`, 200},
	} {
		peer.answer(c.status, c.body)
		p.wait(c.name, failed, 15*time.Second)
		checkMap(t, p, c.name)
		if c.status == 500 {
			p.snap("unreadable", "#network-window")
			checkFits(t, p)
			checkMapText(t, p)
		}
		peer.answer(200, peerBoxes(frankfurtBoxes))
		p.wait("its boxes again after "+c.name, cluster+`.querySelectorAll(".node").length === 3`, 15*time.Second)
	}
	if got := p.text("#dash-status"); !strings.HasPrefix(got, "Live") {
		t.Errorf("a peer's trouble changes this gateway's status line to %q", got)
	}

	// Names and places a peer makes up.
	var many []any
	for i := range 30 {
		many = append(many, map[string]any{"name": fmt.Sprintf("box-%02d", i), "location": "Frankfurt", "status": "online"})
	}
	hostile := append([]any{
		map[string]any{"name": "<img src=x onerror=window.__owned=1>", "location": "x", "status": "online"},
		map[string]any{"name": strings.Repeat("a", 5000), "location": "x", "status": "online"},
		map[string]any{"name": "ok-box", "location": "<b>\u2069\u202eevil</b>" + strings.Repeat("w", 500), "status": "<i>", "in_flight": "9"},
		map[string]any{"name": "ok-box", "location": "a twin", "status": "online"},
		map[string]any{"name": "test-box", "location": "x", "status": "online", "test": true},
		nil, 7, "text", []any{}, map[string]any{"name": 3},
	}, many...)
	b, _ := json.Marshal(hostile)
	peer.answer(200, string(b))
	p.wait("16 of its boxes", cluster+`.querySelectorAll(".node").length === 16`, 15*time.Second)
	p.snap("hostile", "#network-window")
	if got := eval[string](p, "the box with a hostile place", `(() => {
		const g = `+cluster+`.querySelector('.node[data-box="ok-box"]');
		return [g.dataset.status, g.querySelectorAll("b, img, i").length, /[\u202a-\u202e]/.test(g.textContent), g.querySelector("title").textContent.length < 120, typeof window.__owned].join(" ");
	})()`); got != "offline 0 false true undefined" {
		t.Errorf("a hostile place gives %q", got)
	}
	if got := eval[string](p, "the count of the rest", cluster+`.querySelector(".net-more").textContent`); got != "and 15 more boxes on its dashboard" {
		t.Errorf("the boxes left out read %q", got)
	}
	if n := eval[int](p, "elements in the map", `document.querySelectorAll("#net-svg b, #net-svg img, #net-svg script, #net-svg foreignObject").length`); n != 0 {
		t.Errorf("a peer's text made %d elements", n)
	}

	// A hostile name in the constellation itself, then the same gateway offline.
	entry = gatewayEntry("frankfurt", "<b>\u202e"+strings.Repeat("W", 60), "<i>x</i>", peer.origin, 50.11, 8.68, 2, 3)
	entry["status"], entry["online_boxes"] = "offline", 0
	peer.answer(200, peerBoxes(frankfurtBoxes))
	f.setGateways(vancouver(), entry)
	p.wait("the offline peer", cluster+`.dataset.status === "offline" && `+cluster+`.querySelectorAll(".node").length === 0 && `+words+`.includes("Offline")`, 25*time.Second)
	checkMap(t, p, "an offline peer")
	p.snap("offline-peer", "#network-window")
	pause(t.Context(), 300*time.Millisecond)
	reads := peer.hit()
	pause(t.Context(), 2500*time.Millisecond)
	if d := peer.hit() - reads; d != 0 {
		t.Errorf("an offline peer was read %d times", d)
	}
	p.goTo("world")
	p.wait("the offline mark", fmt.Sprintf(markOf, "frankfurt")+`.dataset.status === "offline" && getComputedStyle(`+fmt.Sprintf(markOf, "frankfurt")+`.querySelector("image")).filter.includes("grayscale")`, 5*time.Second)
	checkMap(t, p, "an offline peer in the world")
	p.snap("offline-world", "#network-window")

	// A peer that leaves the constellation while the map shows it: the map goes home.
	p.goTo("frankfurt")
	f.setGateways(vancouver())
	p.wait("home after the peer left", optionsOf+`.length === 3 && `+mapView+` === "gateway" && document.querySelector("#net-go").value === "self"`, 25*time.Second)
	p.finishMap(f, peer)

	// An older gateway lets no other site read it. The browser logs each refusal, so this tab's log is
	// left unchecked.
	peer.mu.Lock()
	peer.noCORS = true
	peer.mu.Unlock()
	f.setGateways(vancouver(), gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", peer.origin, 50.11, 8.68, 2, 3))
	q := newTab(t, viewport{name: "map-old-peer-390x844", width: 390, height: 844, scale: 2, mobile: true})
	q.name = "trouble"
	openMap(t, q, f, 3, 2)
	q.goTo("frankfurt")
	q.wait("an older peer", failed, 15*time.Second)
	checkMap(t, q, "an older peer")
	q.snap("older-peer", "#network-window")
}

// TestNetworkMapMotion: a move is animated only for a person who has not asked for less motion.
func TestNetworkMapMotion(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	frankfurt := startMapPeer(t, "frankfurt", frankfurtBoxes)
	f.setGateways(vancouver(), gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", frankfurt.origin, 50.11, 8.68, 2, 3))
	for motion, moves := range map[string]bool{"reduce": false, "no-preference": true} {
		t.Run(motion, func(t *testing.T) {
			p := newTab(t, viewport{name: "map-motion-1920x1080", width: 1920, height: 1080, scale: 1})
			p.name = motion
			p.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, motion) }))
			openMap(t, p, f, 3, 2)
			frames := run(p, "the views on the way", chromedp.Evaluate[[]string](`new Promise((done) => {
				const s = document.querySelector("#net-go"), seen = [];
				s.value = "frankfurt";
				s.dispatchEvent(new Event("change", { bubbles: true }));
				const t0 = performance.now();
				const look = () => {
					const v = `+mapView+` + (`+fmt.Sprintf(clusterOf, "frankfurt")+`?.getClientRects().length ? " there" : "");
					if (seen[seen.length - 1] !== v) seen.push(v);
					if (performance.now() - t0 < 2500) requestAnimationFrame(look); else done(seen);
				};
				look();
			})`, chromedp.EvalAwaitPromise))
			if moves != slices.Contains(frames, "world") || frames[len(frames)-1] != "gateway there" {
				t.Errorf("with prefers-reduced-motion %s the map goes through %q", motion, frames)
			}
			p.finishMap(f, frankfurt)
		})
	}
}

// TestNetworkMapSteady: with motion allowed, a move that keeps a peer in view leaves its computers
// drawn on every frame, and a move that leaves the peer behind ends its reads.
func TestNetworkMapSteady(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	frankfurt := startMapPeer(t, "frankfurt", frankfurtBoxes)
	f.setGateways(vancouver(), gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", frankfurt.origin, 50.11, 8.68, 2, 3))
	p := newTab(t, viewport{name: "map-steady-1920x1080", width: 1920, height: 1080, scale: 1})
	p.name = "steady"
	p.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
	openMap(t, p, f, 3, 2)
	peer := fmt.Sprintf(clusterOf, "frankfurt")
	key := func(k string) string {
		return `document.querySelector("#net").dispatchEvent(new KeyboardEvent("keydown", { key: ` + jsString(k) + `, bubbles: true, cancelable: true }))`
	}
	for _, c := range []struct{ name, act string }{
		{"the + button", `document.querySelector("#net-in").click()`},
		{"the - key", key("-")}, // back from where + ended
		{"an arrow key", key("ArrowRight")},
		{"a double-click", `{ const s = document.querySelector("#net-svg"), r = s.getBoundingClientRect();
			s.dispatchEvent(new MouseEvent("dblclick", { clientX: r.x + r.width / 2, clientY: r.y + r.height / 2, bubbles: true })); }`},
	} {
		if c.name != "the - key" {
			p.goTo("frankfurt")
		}
		p.wait("Frankfurt's boxes before "+c.name, peer+`?.querySelectorAll(".node").length === 3 && document.querySelector("#net-go").value === "frankfurt"`, 10*time.Second)
		pause(t.Context(), 1200*time.Millisecond) // past the last move
		got := run(p, "the frames of "+c.name, chromedp.Evaluate[struct {
			Views, Fewest int
			Notes         []string
		}](`new Promise((done) => {
			const g = `+peer+`, views = new Set(), notes = new Set();
			let fewest = 99;
			const t0 = performance.now();
			`+c.act+`;
			const look = () => {
				views.add(g.getAttribute("transform"));
				fewest = Math.min(fewest, g.querySelectorAll(".node").length);
				notes.add(g.querySelector(".gateway .place").textContent);
				if (performance.now() - t0 < 1200) requestAnimationFrame(look); else done({ Views: views.size, Fewest: fewest, Notes: [...notes] });
			};
			requestAnimationFrame(look);
		})`, chromedp.EvalAwaitPromise))
		if got.Views < 4 {
			t.Errorf("%s: %d views on the way, want an animated move", c.name, got.Views)
		}
		if got.Fewest != 3 || !slices.Equal(got.Notes, []string{""}) {
			t.Errorf("%s: the peer's computers fall to %d of 3 on the way, with the notes %q", c.name, got.Fewest, got.Notes)
		}
	}
	p.goTo("self")
	// The end of the move: on its way the peer is in view for a while, and may be read.
	p.wait("home", fmt.Sprintf(clusterOf, "self")+`.getAttribute("transform") === "translate(0.00 0.00) scale(1.0000)"`, 5*time.Second)
	pause(t.Context(), 300*time.Millisecond)
	reads := frankfurt.hit()
	pause(t.Context(), 2500*time.Millisecond)
	if d := frankfurt.hit() - reads; d != 0 {
		t.Errorf("%d reads of the peer after leaving it", d)
	}
	p.finishMap(f, frankfurt)
}

// threeGateways is the hub with Frankfurt and Singapore, each a loopback server of its own.
func threeGateways(t *testing.T) (f *fakeAPI, frankfurt, singapore *mapPeer) {
	t.Helper()
	f = startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	frankfurt, singapore = startMapPeer(t, "frankfurt", frankfurtBoxes), startMapPeer(t, "singapore", singaporeBoxes)
	f.setGateways(vancouver(),
		gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", frankfurt.origin, 50.11, 8.68, 2, 3),
		gatewayEntry("singapore", "Singapore Community Gateway", "Singapore", singapore.origin, 1.35, 103.82, 1, 2))
	return f, frankfurt, singapore
}

// panRight presses the right arrow n times on the map.
func (p *tab) panRight(n int) {
	p.t.Helper()
	p.do("pan right", chromedp.Evaluate[chromedp.Void](fmt.Sprintf(`(() => {
		for (let i = 0; i < %d; i++) document.querySelector("#net").dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true, cancelable: true }));
	})()`, n)))
}

// TestNetworkMapLostDrag: a drag that leaves the drawing before the map has taken hold of the pointer
// ends with the button. The map stays where it is when the pointer comes back, with no button held or
// with one pressed elsewhere on the page, and when the page never heard the release.
func TestNetworkMapLostDrag(t *testing.T) {
	skipWithoutBrowser(t)
	f, frankfurt, singapore := threeGateways(t)
	state := `(() => { const m = ` + fmt.Sprintf(clusterOf, "self") + `.transform.baseVal.consolidate().matrix;
		return [m.a, m.e, m.f].map((v) => Math.round(v)).join(" ") + (document.querySelector("#net").classList.contains("dragging") ? " dragging" : ""); })()`
	left := chromedp.ButtonType(input.MouseButtonLeft)
	held := func(e *input.DispatchMouseEventParams) { e.Buttons = 1 }
	for _, c := range []struct {
		name           string
		heard, pressed bool // the page hears the release; the button is pressed again outside the drawing
	}{{"no-button", true, false}, {"pressed-outside", true, true}, {"release-unheard", false, false}} {
		t.Run(c.name, func(t *testing.T) {
			p := newTab(t, viewport{name: "map-lost-drag-1920x1080", width: 1920, height: 1080, scale: 1})
			p.name = "lost-drag"
			openMap(t, p, f, 3, 3)
			edge := eval[[]float64](p, "the drawing's bottom edge", `(() => { const r = document.querySelector("#net-svg").getBoundingClientRect(); return [r.x + r.width / 2, r.bottom]; })()`)
			x, y := edge[0], edge[1]
			p.do("a drag out of the drawing", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y-3),
				chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x, y-3, left, chromedp.ClickCount(1)),
				chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x, y+27, left, held))
			if c.heard {
				p.do("release outside", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseReleased, x, y+27, left, chromedp.ClickCount(1)))
			}
			var back []chromedp.MouseOption
			if c.pressed {
				back = []chromedp.MouseOption{left, held}
				p.do("press outside", chromedp.MouseEvent(input.DispatchMouseEventTypeMousePressed, x, y+27, left, chromedp.ClickCount(1)))
			}
			p.do("back over the map", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x-60, y-60, back...),
				chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, x-150, y-120, back...),
				chromedp.Evaluate[chromedp.Void](`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done())))`, chromedp.EvalAwaitPromise))
			if got := eval[string](p, "the map", state); got != "1 0 0" {
				t.Errorf("after a drag that ended outside, the pointer takes the map to %q, want 1 0 0", got)
			}
			p.finishMap(f, frankfurt, singapore)
		})
	}
}

// TestNetworkMapEmptyPart: moved away from every gateway, the map says so in a line that fits, and the
// list stands on its prompt, so that picking any gateway, the last one too, is a change and goes there.
func TestNetworkMapEmptyPart(t *testing.T) {
	skipWithoutBrowser(t)
	f, frankfurt, singapore := threeGateways(t)
	for _, vp := range mapViewports("empty") {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "empty"
			openMap(t, p, f, 3, 3)
			there := fmt.Sprintf(clusterOf, "frankfurt") + `?.querySelectorAll(".node").length === 3 && document.querySelector("#net-go").value === "frankfurt"`
			p.goTo("frankfurt")
			p.wait("Frankfurt's boxes", there, 8*time.Second)
			p.panRight(16)
			if got, want := p.text("#net-places"), "This part of the map is empty. Pick a gateway, or press Home."; got != want {
				t.Errorf("the line under an empty part reads %q, want %q", got, want)
			}
			if over := eval[int](p, "the line's width", `(() => { const l = document.querySelector("#net-places"); return l.scrollWidth - l.clientWidth; })()`); over > 0 {
				t.Errorf("the line is cut %d px short", over)
			}
			if got := eval[string](p, "the list and the link", `document.querySelector("#net-go").value + "|" + document.querySelector("#net-visit").hidden`); got != "|true" {
				t.Errorf("over an empty part the list and the hidden link are %q, want the prompt and true", got)
			}
			checkFits(t, p)
			p.snap("part", "#network-window")
			p.goTo("frankfurt")
			p.wait("Frankfurt again", there, 8*time.Second)
			p.finishMap(f, frankfurt, singapore)
		})
	}
}

// TestNetworkMapLineOnTheWay: with motion allowed, the line under the drawing calls no part of the map
// empty on a frame that shows a gateway's boxes, nor on any frame of a move between two gateways.
func TestNetworkMapLineOnTheWay(t *testing.T) {
	skipWithoutBrowser(t)
	f, frankfurt, singapore := threeGateways(t)
	for _, vp := range []viewport{
		{name: "map-line-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "map-line-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "line"
			p.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
			openMap(t, p, f, 3, 3)
			for _, c := range []struct {
				to    string
				empty bool // the move starts over an empty part, which the line may say until a gateway shows
			}{{"frankfurt", false}, {"singapore", false}, {"self", false}, {"frankfurt", true}} {
				if c.empty {
					p.panRight(16)
					p.wait("an empty part", `document.querySelector("#net-places").textContent.startsWith("This part of the map is empty")`, 5*time.Second)
				}
				frames := run(p, "the frames to "+c.to, chromedp.Evaluate[[]string](`new Promise((done) => {
					const s = document.querySelector("#net-go"), seen = [];
					s.value = `+jsString(c.to)+`;
					s.dispatchEvent(new Event("change", { bubbles: true }));
					const t0 = performance.now();
					const look = () => {
						const on = [...document.querySelectorAll("#net-svg .cluster")].filter((g) => g.getClientRects().length > 0).map((g) => g.dataset.gateway);
						const v = `+mapView+` + " [" + on.join(" ") + "] " + document.querySelector("#net-places").textContent;
						if (seen[seen.length - 1] !== v) seen.push(v);
						if (performance.now() - t0 < 2500) requestAnimationFrame(look); else done(seen);
					};
					requestAnimationFrame(look);
				})`, chromedp.EvalAwaitPromise))
				if (!c.empty && !slices.ContainsFunc(frames, func(s string) bool { return strings.HasPrefix(s, "world") })) || !strings.HasPrefix(frames[len(frames)-1], "gateway ["+c.to+"] ") {
					t.Errorf("the move to %s goes through %q, want the world on the way and %s at the end", c.to, frames, c.to)
				}
				for _, s := range frames {
					if strings.Contains(s, "map is empty") && (!c.empty || !strings.HasPrefix(s, "gateway [] ")) {
						t.Errorf("on the way to %s the map shows %q", c.to, s)
					}
				}
			}
			p.finishMap(f, frankfurt, singapore)
		})
	}
}

// TestNetworkMapSlowPeer: a peer that never answers, or whose answer never ends, is given up after 5
// seconds: the request is dropped, and the map says its boxes could not be read.
func TestNetworkMapSlowPeer(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	peer := startMapPeer(t, "frankfurt", frankfurtBoxes)
	f.setGateways(vancouver(), gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", peer.origin, 50.11, 8.68, 2, 3))
	words := `[...` + fmt.Sprintf(clusterOf, "frankfurt") + `.querySelectorAll(".gateway tspan")].map((e) => e.textContent).join(" ")`
	for _, slow := range []string{"hold", "trickle"} {
		t.Run(slow, func(t *testing.T) {
			p := newTab(t, viewport{name: "map-slow-1920x1080", width: 1920, height: 1080, scale: 1})
			p.name = slow
			openMap(t, p, f, 3, 2)
			peer.stallFrom(slow)
			p.goTo("frankfurt")
			begun := time.Now()
			p.wait("the read under way", words+`.includes("Reading its boxes.")`, 2*time.Second)
			p.wait("the read given up", words+`.includes("could not be read")`, 10*time.Second)
			if d := time.Since(begun); d < 4*time.Second || d > 7*time.Second {
				t.Errorf("the map gives up after %.1f s, want about 5", d.Seconds())
			}
			for i := 0; i < 20 && len(peer.drops()) == 0; i++ {
				pause(t.Context(), 100*time.Millisecond)
			}
			if d := peer.drops(); len(d) != 1 || d[0] > 7*time.Second {
				t.Errorf("the peer saw its requests dropped after %v, want one after about 5 s", d)
			}
			checkMap(t, p, slow)
			// The peer recovers, and its boxes come back.
			peer.stallFrom("")
			p.wait("its boxes again", fmt.Sprintf(clusterOf, "frankfurt")+`.querySelectorAll(".node").length === 3`, 15*time.Second)
			p.finishMap(f, peer)
		})
	}
}

// TestNetworkMapHiddenTab: while the tab is hidden the page reads no peer, and it goes on when the tab
// shows again.
func TestNetworkMapHiddenTab(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	peer := startMapPeer(t, "frankfurt", frankfurtBoxes)
	f.setGateways(vancouver(), gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", peer.origin, 50.11, 8.68, 2, 3))
	p := newTab(t, viewport{name: "map-hidden-1920x1080", width: 1920, height: 1080, scale: 1})
	p.name = "hidden"
	openMap(t, p, f, 3, 2)
	p.goTo("frankfurt")
	p.wait("Frankfurt's boxes", fmt.Sprintf(clusterOf, "frankfurt")+`.querySelectorAll(".node").length === 3`, 8*time.Second)
	window := func(state cdpbrowser.WindowState) {
		t.Helper()
		p.do("set the window "+string(state), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			w, err := cdp.Call(ctx, tg, cdpbrowser.GetWindowForTarget, cdpbrowser.GetWindowForTargetParams{})
			if err != nil {
				return err
			}
			_, err = cdp.Call(ctx, tg, cdpbrowser.SetWindowBounds, cdpbrowser.SetWindowBoundsParams{WindowID: w.WindowID, Bounds: &cdpbrowser.Bounds{WindowState: state}})
			return err
		}))
	}
	// setUp keeps every tab visible; this one hides when its window is minimized, as a person's does.
	p.do("let the tab hide", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetFocusEmulationEnabled, emulation.SetFocusEmulationEnabledParams{Enabled: false})
		return err
	}))
	window(cdpbrowser.WindowStateMinimized)
	p.wait("the tab hidden", `document.visibilityState === "hidden"`, 5*time.Second)
	pause(t.Context(), 300*time.Millisecond)
	reads := peer.hit()
	pause(t.Context(), 5*time.Second)
	if d := peer.hit() - reads; d != 0 {
		t.Errorf("%d reads of the peer in 5 s while the tab is hidden", d)
	}
	window(cdpbrowser.WindowStateNormal)
	p.wait("the tab shown", `document.visibilityState === "visible"`, 5*time.Second)
	pause(t.Context(), 3*time.Second)
	if peer.hit() == reads {
		t.Error("the peer is not read again once the tab shows")
	}
	p.finishMap(f, peer)
}

// TestNetworkMapNames: a peer's name with no visible character gives way to its id, invisible
// characters and piles of accents are dropped, and the joiners that scripts and emoji need stay.
func TestNetworkMapNames(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	gws := []map[string]any{vancouver()}
	names := []struct{ id, name, want string }{
		{"zero-width", "\u200b\u200b", "zero-width"},
		{"joiners", "\u200d\u200c \u2060", "joiners"},
		{"filler", "\u3164\u115f\u2800", "filler"},
		{"tags", "\U000e0041\U000e0042", "tags"},
		{"accents-alone", "\u0301\u0301", "accents-alone"},
		{"hidden-inside", "Ber\u200blin\u00ad \u2066Hub\ufeff", "Berlin Hub"},
		{"joined", "a\u200d\u200d\u200d b\u200d", "a b"},
		{"pile", "Z" + strings.Repeat("\u0301", 80) + "urich", "Z" + strings.Repeat("\u0301", 4) + "urich"},
		{"joined-pile", "Z" + strings.Repeat("\u0301\u200d", 30), "Z" + strings.Repeat("\u0301", 4)},
		{"persian", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"},
		{"sinhala", "\u0dc1\u0dca\u200d\u0dbb\u0dd3", "\u0dc1\u0dca\u200d\u0dbb\u0dd3"},
		{"bengali", "\u09b0\u200d\u09cd\u09af\u09be", "\u09b0\u200d\u09cd\u09af\u09be"},
		{"emoji", "\U0001f469\u200d\U0001f467 \u2764\ufe0f\u200d\U0001f525", "\U0001f469\u200d\U0001f467 \u2764\ufe0f\u200d\U0001f525"},
	}
	for i, c := range names {
		gws = append(gws, gatewayEntry(c.id, c.name, c.name, "https://"+c.id+".example.org", 50.0-80*float64(i%2), -150+22*float64(i), 1, 2))
	}
	f.setGateways(gws...)
	p := newTab(t, viewport{name: "map-names-1920x1080", width: 1920, height: 1080, scale: 1})
	p.name = "names"
	openMap(t, p, f, 3, len(gws))
	p.goTo("world")
	p.wait("the world", mapView+` === "world"`, 5*time.Second)
	for _, c := range names {
		if got := eval[string](p, "the name of "+c.id, `document.querySelector('#net-go option[value="`+c.id+`"]').textContent.replace(/[\u2068\u2069]/g, "")`); got != c.want {
			t.Errorf("%s is listed as %+q, want %+q", c.id, got, c.want)
		}
		tip := eval[string](p, "the tip of "+c.id, fmt.Sprintf(markOf, c.id)+`.querySelector("title").textContent.replace(/[\u2068\u2069]/g, "")`)
		if c.want == c.id && tip != c.id+" · 1 of 2 boxes online" {
			t.Errorf("%s, whose place cannot be seen either, has the tip %+q", c.id, tip)
		}
	}
	checkMap(t, p, "names")
	p.snap("world", "#network-window")
	p.finish(&site{port: f.port})
}

// checkList checks that the list of gateways has room for the first word of the name it shows, or on
// the narrowest phone most of it, and ends a longer name with dots.
func checkList(t *testing.T, p *tab, where string) {
	t.Helper()
	if got := eval[string](p, "the list", `(() => {
		const s = document.querySelector("#net-go"), c = getComputedStyle(s), x = document.createElement("canvas").getContext("2d");
		x.font = c.fontWeight + " " + c.fontSize + " " + c.fontFamily;
		const word = s.selectedOptions[0].textContent.replace(/[\u2068\u2069]/g, "").split(" ")[0];
		const room = s.clientWidth - parseFloat(c.paddingLeft) - parseFloat(c.paddingRight) - 18; // the arrow
		const need = x.measureText((innerWidth < 360 ? word.slice(0, 5) : word) + "…").width;
		return need <= room && c.textOverflow === "ellipsis" ? "" : c.textOverflow + ", " + Math.round(room) + " px of room for " + Math.round(need);
	})()`); got != "" {
		t.Errorf("the list cuts its name %s: %s", where, got)
	}
}

// TestNetworkMapControls: the controls stand clear of the drawing and take no height from it on the
// projector, on this gateway and on a peer. Tab goes through them, each shows the focus, and the list
// shows a readable name.
func TestNetworkMapControls(t *testing.T) {
	skipWithoutBrowser(t)
	f := startMapAPI(t)
	f.set(typical[:5], callEvents(typical[:5]))
	frankfurt := startMapPeer(t, "frankfurt", frankfurtBoxes)
	f.setGateways(vancouver(), gatewayEntry("frankfurt", "Frankfurt Community Gateway", "Frankfurt, Germany", frankfurt.origin, 50.11, 8.68, 2, 3))
	const height = `document.querySelector("#net-svg").getBoundingClientRect().height`
	for _, vp := range append(mapViewports("controls"),
		viewport{name: "map-controls-1700x1080", width: 1700, height: 1080, scale: 1},
		viewport{name: "map-controls-1280x860", width: 1280, height: 860, scale: 1},
		viewport{name: "map-controls-320x640", width: 320, height: 640, scale: 2, mobile: true}) {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "controls"
			openMap(t, p, f, 5, 2)
			checkList(t, p, "at home")
			before := eval[float64](p, "the drawing's height", height)
			if vp.width >= 1700 {
				p.do("hide the controls", chromedp.Evaluate[chromedp.Void](`void (document.querySelector("#net-controls").hidden = true)`))
				if got := eval[float64](p, "its height with no controls", height); got != before {
					t.Errorf("the drawing is %.1f px high, and %.1f with no controls", before, got)
				}
				p.do("show the controls", chromedp.Evaluate[chromedp.Void](`void (document.querySelector("#net-controls").hidden = false)`))
			}
			p.goTo("frankfurt")
			p.wait("Frankfurt's boxes", fmt.Sprintf(clusterOf, "frankfurt")+`.querySelectorAll(".node").length === 3`, 8*time.Second)
			if got := eval[float64](p, "the drawing's height on a peer", height); got != before {
				t.Errorf("the drawing is %.1f px high at home and %.1f on a peer", before, got)
			}
			// The map, then every control, the link to the peer among them: its box, and what the focus draws.
			p.do("focus the map", chromedp.Evaluate[chromedp.Void](`document.querySelector("#net").focus({ preventScroll: true })`))
			var order []string
			for range 6 {
				p.do("a key", chromedp.KeyEvent(kb.Shift)) // the last thing a person used is the keyboard
				c := eval[struct {
					ID              string
					Contrast, W, H  float64
					Inside, Covered bool
				}](p, "the focus", `(() => {
					const el = document.activeElement, s = getComputedStyle(el), r = el.getBoundingClientRect();
					const d = document.querySelector("#net").getBoundingClientRect(), w = document.querySelector("#network-window .window-body").getBoundingClientRect();
					const light = (c) => {
						const [a, b, e] = c.match(/[\d.]+/g).slice(0, 3).map((v) => v / 255).map((v) => v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4));
						return 0.2126 * a + 0.7152 * b + 0.0722 * e;
					};
					let under = el.parentElement;
					while (getComputedStyle(under).backgroundColor === "rgba(0, 0, 0, 0)") under = under.parentElement;
					const [lo, hi] = [light(s.outlineColor), light(getComputedStyle(under).backgroundColor)].sort((a, b) => a - b);
					return { ID: el.id, W: r.width, H: r.height, Contrast: s.outlineStyle !== "none" && parseFloat(s.outlineWidth) >= 2 ? (hi + 0.05) / (lo + 0.05) : 0,
						Inside: r.left >= w.left && r.right <= w.right + 0.5 && r.top >= w.top && r.bottom <= w.bottom + 0.5,
						Covered: el.id !== "net" && r.left < d.right && d.left < r.right && r.top < d.bottom && d.top < r.bottom };
				})()`)
				order = append(order, c.ID)
				if c.Contrast < 3 {
					t.Errorf("the focus on #%s is drawn at a contrast of %.1f to 1, want 3", c.ID, c.Contrast)
				}
				least := 24.0
				if vp.mobile {
					least = 36
				}
				if c.W < least || c.H < least {
					t.Errorf("#%s is %.0f x %.0f px, want at least %.0f each way", c.ID, c.W, c.H, least)
				}
				if !c.Inside || c.Covered {
					t.Errorf("#%s: inside its window %v, over the drawing %v", c.ID, c.Inside, c.Covered)
				}
				p.do("the next control", chromedp.KeyEvent(kb.Tab))
			}
			if want := []string{"net", "net-in", "net-out", "net-home", "net-go", "net-visit"}; !slices.Equal(order, want) {
				t.Errorf("Tab goes through %q, want %q", order, want)
			}
			checkList(t, p, "on a peer")

			p.snap("peer", "#network-window")
			checkPage(t, p)
			checkFits(t, p)
			p.finishMap(f, frankfurt)
		})
	}
}

// TestNetworkMapLive runs two real gateways: the hub's dashboard, under its real policy, reads the
// peer's public list from the peer once the peer has enrolled, opted in and sent a signed heartbeat
// with its place.
func TestNetworkMapLive(t *testing.T) {
	skipWithoutBrowser(t)
	hub, peer := startSite(t), startSite(t)
	enrollOverHTTPAt(t, hub, "sevslaptop", "Vancouver")
	enrollOverHTTPAt(t, peer, "mainhattan-rig", "Frankfurt")
	admin := func(s *site, args ...string) string {
		t.Helper()
		var out strings.Builder
		if err := gateway.Admin(t.Context(), s.st, args, &out); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	admin(hub, "gateway-place", "Vancouver, BC", "49.28", "-123.12")
	lat, lon := 50.11, 8.68
	cfg, err := gateway.EnrollBeacon(t.Context(), gateway.BeaconEnrollOptions{HubURL: hub.server, LocalURL: peer.server,
		Invite: admin(hub, "gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", peer.origin), ID: "frankfurt", Name: "Frankfurt Community Gateway", PublicURL: peer.origin,
		Location: "Frankfurt, Germany", Lat: &lat, Lon: &lon, OptInDashboard: true, OpenToMembers: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gateway.PushBeaconHeartbeat(t.Context(), cfg, nil, time.Now); err != nil {
		t.Fatal(err)
	}
	p := newTab(t, viewport{name: "map-live-1920x1080", width: 1920, height: 1080, scale: 1})
	p.name = "live"
	p.do("open the dashboard", chromedp.Navigate(hub.origin+"/dashboard"))
	p.wait("the opening view", mapLabels+` && `+optionsOf+`.join("|") === "Go to|World|Vancouver Community Gateway|Frankfurt Community Gateway"`, 15*time.Second)
	p.goTo("frankfurt")
	p.wait("the peer's box, read from the peer", fmt.Sprintf(clusterOf, "frankfurt")+`.querySelector('.node[data-box="mainhattan-rig"][data-status="offline"]') !== null`, 8*time.Second)
	p.snap("peer", "#network-window")
	if got := eval[[]string](p, "the peer's own pill", `[...document.querySelectorAll(".constellation-pill")].map((e) => e.textContent)`); !slices.Equal(got, []string{"This gateway", "ONLINE"}) {
		t.Errorf("the constellation's pills read %q", got)
	}
	p.mu.Lock()
	p.urls = slices.DeleteFunc(p.urls, func(u string) bool { return u == peer.origin+"/api/boxes" })
	p.mu.Unlock()
	p.finish(hub)
}
