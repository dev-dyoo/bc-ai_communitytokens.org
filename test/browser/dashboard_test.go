package browser

// The dashboard against a stand-in API: any number of boxes, and answers held or slowed on
// purpose, without running an agent per box. The pages are the embedded ones (web.Handler()).
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestNetworkLabels|TestActivityFeed' ./test/browser/

import (
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/web"
)

// A box on the stand-in network: its name and its declared place ("" declares none).
type standIn struct{ name, place string }

// longest holds the longest box name allowed (32 characters) and the longest place (40), then
// right-to-left places; typical holds names like the ones producers chose in rehearsal.
var (
	longest = []standIn{
		{"strathcona-community-hub-tower-2", "Saint-Jean-sur-Richelieu"},
		{"kitsilano-library-desk", "Llanfairpwllgwyngyll-gogerychwyrndrobwll"},
		{"sevslaptop", "Vancouver"},
		{"eastvan-studio-mini", "East Vancouver"},
		{"northshore-den", "القاهرة"},
		{"burnaby-lab-tower", "North Vancouver"},
		{"richmond-garage", "Richmond"},
		{"surrey-makerspace", "תל אביב"},
	}
	typical = []standIn{
		{"sevslaptop", "Vancouver"},
		{"eastvan-studio-mini", "East Vancouver"},
		{"kitsilano-library-desk", "Kitsilano"},
		{"strathcona-hub", "Strathcona"},
		{"burnaby-lab-tower", "Burnaby"},
		{"richmond-garage", "Richmond"},
		{"northshore-den", "North Vancouver"},
		{"surrey-makerspace", "Surrey"},
	}
)

// fakeAPI answers the dashboard's API from what a test sets, and serves the pages from web.Handler()
// and the messenger at /messenger from web.Chat(), as the site does.
type fakeAPI struct {
	port int

	mu          sync.Mutex
	boxes       []standIn
	events      []map[string]any
	ledgerRows  []map[string]any
	ledgerTotal map[string]any            // the totals /api/ledger gives; nil gives no boxes and an empty all
	statsSet    map[string]any            // fields of /api/stats a test sets over the defaults; a nil value leaves the field out
	gateways    []map[string]any          // the gateways /api/constellation lists; nil lists none
	gatewayName string                    // the gateway_name /api/site gives; "" leaves it out, as an older gateway does
	boxesDelay  time.Duration             // how long /api/boxes takes to answer
	activityAt  []time.Time               // when each /api/activity request arrived
	leaderboard map[string]any            // the /api/leaderboard a test sets; nil gives an empty board
	banter      map[string]any            // the /api/banter a test sets; nil gives idle bunny
	cardSet     map[string]map[string]any // fields of a box's card a test sets over the defaults, by box
	hits        map[string]int
}

// hit is how many requests the path has had.
func (f *fakeAPI) hit(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

func startFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{hits: map[string]int{}}
	site, chat := web.Handler(), web.Chat()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/messenger" || strings.HasPrefix(r.URL.Path, "/_/") {
			chat.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			site.ServeHTTP(w, r)
			return
		}
		f.mu.Lock()
		boxes, events, ledgerRows, delay, gwName := append([]standIn(nil), f.boxes...), append([]map[string]any(nil), f.events...), append([]map[string]any(nil), f.ledgerRows...), f.boxesDelay, f.gatewayName
		board, ledgerTotal, statsSet, banter, gateways := f.leaderboard, f.ledgerTotal, maps.Clone(f.statsSet), maps.Clone(f.banter), f.gateways
		if r.URL.Path == "/api/activity" {
			f.activityAt = append(f.activityAt, time.Now())
		}
		f.hits[r.URL.Path]++
		f.mu.Unlock()
		var body any
		switch r.URL.Path {
		case "/api/boxes":
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
			body = f.cards(boxes)
		case "/api/stats":
			s := f.stats(boxes)
			for k, v := range statsSet {
				if v == nil {
					delete(s, k)
				} else {
					s[k] = v
				}
			}
			body = s
		case "/api/activity":
			after, _ := strconv.Atoi(r.URL.Query().Get("after"))
			list := []map[string]any{}
			next := after
			for _, e := range events {
				if id, _ := e["id"].(int); id > after {
					list = append(list, e)
					next = max(next, id)
				}
			}
			body = map[string]any{"events": list, "next_after": next}
		case "/api/ledger":
			rows := ledgerRows
			if rows == nil {
				rows = []map[string]any{}
			}
			totals := ledgerTotal
			if totals == nil {
				totals = map[string]any{"boxes": []any{}, "all": map[string]any{}}
			}
			body = map[string]any{"rows": rows, "totals": totals}
		case "/api/leaderboard":
			body = board
			if board == nil {
				body = map[string]any{"founding": []any{}, "contributors": []any{}, "founding_count": 0, "slots": 7}
			}
		case "/api/banter":
			body = banter
			if banter == nil {
				body = map[string]any{"speaker": "bunny", "text": ""}
			}
		case "/api/browser-nodes":
			body = []any{}
		case "/api/constellation":
			gws := gateways
			if gws == nil {
				gws = []map[string]any{}
			}
			body = map[string]any{"total_gateways": 1, "online_gateways": 1, "total_online_boxes": 0, "gateways": gws}
		case "/api/showcase", "/api/badges":
			body = []any{}
		case "/api/vouches":
			body = map[string]any{"vouchers": []any{}}
		case "/api/site":
			body = map[string]any{"donate_url": ""}
			if gwName != "" {
				body = map[string]any{"donate_url": "", "gateway_name": gwName}
			}
		default:
			name, ok := strings.CutPrefix(r.URL.Path, "/api/boxes/")
			for _, c := range f.cards(boxes) {
				if ok && c["name"] == name {
					body = c
				}
			}
			if body == nil {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(body)
	}))
	addr, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", srv.Listener.Addr())
	}
	f.port = addr.Port
	srv.Start()
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return f
}

// origin is the page's address: the .localhost domain, as the walk's gateway uses it.
func (f *fakeAPI) origin() string { return "http://" + domain + ":" + strconv.Itoa(f.port) }

// set puts boxes on the network, all online, and events in the activity journal. It keeps copies,
// so a later append to f.boxes cannot write into the caller's array (typical[:2] once took a box
// into typical[2] that way, and every later test saw it twice).
func (f *fakeAPI) set(boxes []standIn, events []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.boxes, f.events = slices.Clone(boxes), slices.Clone(events)
}

func (f *fakeAPI) cards(boxes []standIn) []map[string]any {
	out := []map[string]any{}
	for i, b := range boxes {
		out = append(out, map[string]any{
			"name": b.name, "display_name": b.name, "status": "online", "location": b.place,
			"address": f.origin(), "api_base": "http://" + b.name + "." + domain + ":" + strconv.Itoa(f.port) + "/v1",
			"slots": 2, "in_flight": i % 3, "queue": i % 2, "hours_online": 1.5, "last_seen": time.Now().UTC().Format(time.RFC3339),
			"usage":    map[string]any{"requests_served": 10 + i, "tokens_served": 123456 - 9000*i},
			"hardware": map[string]any{"chip": "Apple M2", "memory_gb": 16, "gpu_cores": 10, "os": "macOS 15.7.4"},
			"engine":   map[string]any{"name": "Ollama", "version": "0.40.21"},
			"models": []any{map[string]any{"name": "qwen2.5:0.5b", "parameters": "494.03M", "quantization": "Q4_K_M", "context_length": 32768,
				"context_label": "served"}},
		})
		f.mu.Lock()
		maps.Copy(out[i], f.cardSet[b.name])
		f.mu.Unlock()
	}
	return out
}

func (f *fakeAPI) stats(boxes []standIn) map[string]any {
	now := time.Now().UTC().Truncate(time.Minute)
	thr := []any{}
	for i := range 60 {
		thr = append(thr, map[string]any{"minute": now.Add(time.Duration(i-59) * time.Minute).Format(time.RFC3339), "completion_tokens": 1000 + 97*i, "calls": 3})
	}
	return map[string]any{"boxes_online": len(boxes), "boxes_total": len(boxes), "browser_tabs_online": 2, "browser_tabs_all": 7, "memory_gb_shared": 16 * len(boxes),
		"memory_gb_total": 16 * len(boxes), "gpus_shared": len(boxes), "gpus_total": len(boxes), "gpu_vram_gb_shared": 0, "gpu_vram_gb_total": 0,
		"gpu_cores_shared": 10 * len(boxes), "gpu_cores_total": 10 * len(boxes),
		"models_shared": 1, "keys_today": 12, "keys_all": 42, "calls_today": 345, "calls_all": 1234,
		"tokens_today": 123456, "tokens_all": 9876543, "equivalent_tokens_today": 12345, "equivalent_tokens_all": 456789,
		"images_created_all": 4321, "videos_created_all": 56, "seconds_transcribed_all": 98765.4, "throughput": thr}
}

// callEvents is one served call per box, oldest first, ids from 1.
func callEvents(boxes []standIn) []map[string]any {
	var out []map[string]any
	for i, b := range boxes {
		out = append(out, map[string]any{"id": i + 1, "ts": time.Now().UTC().Add(time.Duration(i-len(boxes)) * time.Second).Format(time.RFC3339),
			"kind": "call", "box": b.name, "location": b.place, "model": "qwen2.5:0.5b", "prompt_tokens": 21, "completion_tokens": 1100 + i,
			"tokens_per_second": 47.7, "status": 200})
	}
	return out
}

// TestNetworkLabels puts 3, 5 and 8 online boxes on the network, with the longest names and places
// a producer can declare and with typical ones, on the projector (1920x1080), a laptop (1512x860)
// and two phones (390x844 and 412x915), where the audience may open the dashboard. No label,
// computer, the gateway or its label may overlap another, every one stays inside the drawing, and
// every declared place shows: on its label, or in the line under the drawing, or counted there as
// on the cards below. The drawing keeps its height through a layout at an odd width, and on a
// phone stays under 600 px high. The map's controls cost the labels nothing: no layout leaves more
// places off its labels, or runs more links through them, than the drawing did before it became a map.
func TestNetworkLabels(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	// Places left off the labels and links through the labels, measured on the drawing with no map
	// (b2c454b), for 3, 5 and 8 boxes with the longest names and then with typical ones, under the name
	// that drawing had.
	f.gatewayName = "Vancouver Community Gateway"
	before := map[string][6][2]int{
		"network-1920x1080": {{0, 0}, {2, 0}, {5, 0}, {0, 0}, {0, 0}, {3, 0}},
		"network-1512x860":  {{0, 0}, {0, 0}, {1, 1}, {0, 0}, {0, 0}, {0, 0}},
		"network-390x844":   {{1, 0}, {3, 0}, {5, 4}, {0, 0}, {1, 0}, {4, 4}},
		"network-412x915":   {{0, 0}, {2, 0}, {4, 3}, {0, 0}, {0, 0}, {4, 3}},
	}
	for _, vp := range []viewport{
		{name: "network-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "network-1512x860", width: 1512, height: 860, scale: 1},
		{name: "network-390x844", width: 390, height: 844, scale: 2, mobile: true},
		{name: "network-412x915", width: 412, height: 915, scale: 2.625, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "dash" // screenshots network-<size>-dash-NN-<step>.png
			for i, set := range []struct {
				name  string
				boxes []standIn
			}{{"longest", longest}, {"typical", typical}} {
				for j, n := range []int{3, 5, 8} {
					boxes := set.boxes[:n]
					f.set(boxes, callEvents(boxes))
					p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
					p.wait(fmt.Sprintf("%d boxes on the network", n), `document.fonts.status === "loaded" &&
						document.querySelectorAll('#net-svg .node[data-status="online"]').length === `+strconv.Itoa(n)+` &&
						document.querySelector("#dash-status").textContent.startsWith("Live")`, 10*time.Second)
					pause(t.Context(), 300*time.Millisecond) // the lists fit their windows on the next frame
					checkSqueeze(t, p, n)
					checkNetwork(t, p, boxes)
					off, through := clutter(p, boxes)
					if was := before[vp.name][3*i+j]; off > was[0] || through > was[1] {
						t.Errorf("%s, %d %s boxes: %d places left off the labels and %d links through them, want at most %d and %d", vp.name, n, set.name, off, through, was[0], was[1])
					}
					if txt := p.text("#box-" + boxes[0].name); !strings.Contains(txt, "qwen2.5:0.5b (494.03M, Q4_K_M, context 32,768, served)") {
						t.Errorf("card %q lacks the served context", txt)
					}
					checkPage(t, p)
					checkFits(t, p)
					checkTextSizes(t, p)
					if !vp.mobile { // a phone's screen shows the page's header
						p.snap(fmt.Sprintf("%s-%d-screen", set.name, n), "")
					}
					p.snap(fmt.Sprintf("%s-%d-network", set.name, n), "#network-window")
				}
			}
			p.finish(&site{port: f.port})
		})
	}
}

// checkSqueeze narrows the drawing's box to 65 px for one layout and widens it again, as a page
// that is still settling can: the drawing must come back to the height it had. An SVG that took
// its height from its own viewBox kept the narrow layout's proportions at full width (it stuck at
// 1839 px high on a phone once).
func checkSqueeze(t *testing.T, p *tab, n int) {
	t.Helper()
	got := run(p, "squeeze the drawing", chromedp.Evaluate[[]float64](`(async () => {
		const net = document.getElementById("net");
		const svg = document.getElementById("net-svg");
		const frames = () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
		const before = svg.getBoundingClientRect().height;
		net.style.width = "65px";
		window.dispatchEvent(new Event("resize"));
		await frames();
		net.style.width = "";
		for (let i = 0; i < 2; i++) {
			window.dispatchEvent(new Event("resize"));
			await frames();
		}
		return [before, svg.getBoundingClientRect().height];
	})()`, chromedp.EvalAwaitPromise))
	if len(got) != 2 || got[1] < got[0]-1 || got[1] > got[0]+1 {
		t.Errorf("%dx%d, %d boxes: the drawing was %v px high, then after a layout 65 px wide %v px", p.vp.width, p.vp.height, n, got[0], got[1])
	}
}

// clutter counts the declared places left off the labels of the home cluster, and the links drawn
// through a box's label.
func clutter(p *tab, boxes []standIn) (off, through int) {
	p.t.Helper()
	labels := eval[map[string]string](p, "the labels", `Object.fromEntries([...document.querySelectorAll("#net-svg .node")].map((g) => [g.dataset.box, g.querySelector("text").textContent]))`)
	for _, b := range boxes {
		if b.place != "" && !netLabel(b.name, b.place).MatchString(labels[b.name]) {
			off++
		}
	}
	return off, eval[int](p, "links through labels", `(() => {
		const d = document.querySelector("#net-svg").getBoundingClientRect();
		const labels = [...document.querySelectorAll("#net-svg .node text")].filter((t) => t.textContent).map((t) => t.getBoundingClientRect());
		let count = 0;
		for (const l of document.querySelectorAll("#net-svg .link")) {
			const [x1, y1, x2, y2] = ["x1", "y1", "x2", "y2"].map((k) => Number(l.getAttribute(k)));
			count += labels.filter((r) => {
				for (let i = 0; i <= 1000; i++) {
					const x = d.left + x1 + (x2 - x1) * i / 1000, y = d.top + y1 + (y2 - y1) * i / 1000;
					if (x > r.left && x < r.right && y > r.top && y < r.bottom) return true;
				}
				return false;
			}).length;
		}
		return count;
	})()`)
}

// checkNetwork checks the drawing's geometry and that every declared place shows somewhere.
func checkNetwork(t *testing.T, p *tab, boxes []standIn) {
	t.Helper()
	var r struct {
		Height   float64 // the drawing's
		Problems []string
		Labels   map[string]string // box name -> the label's text
		Line     string            // the line under the drawing
		Isolated []string          // each place in that line, and whether it is isolated
	}
	got := eval[string](p, "the network's geometry", `JSON.stringify((() => {
		const R = (el) => el.getBoundingClientRect();
		const svg = document.querySelector("#net-svg");
		const d = R(svg);
		const items = [];
		const gw = svg.querySelector(".gateway");
		items.push({ what: "the gateway", r: R(gw.querySelector("image")) });
		items.push({ what: "the Gateway label", r: R(gw.querySelector("text")) });
		for (const t of svg.querySelectorAll(":scope > text")) {
			if (t.textContent) items.push({ what: "the note " + JSON.stringify(t.textContent), r: R(t) });
		}
		const labels = {};
		for (const g of svg.querySelectorAll(".node")) {
			items.push({ what: g.dataset.box + "'s computer", r: R(g.querySelector(".pc")) });
			const t = g.querySelector("text");
			labels[g.dataset.box] = t.textContent;
			if (t.textContent) items.push({ what: g.dataset.box + "'s label " + JSON.stringify(t.textContent), r: R(t) });
		}
		const problems = [];
		for (const it of items) {
			const r = it.r;
			if (r.left < d.left - 0.5 || r.right > d.right + 0.5 || r.top < d.top - 0.5 || r.bottom > d.bottom + 0.5)
				problems.push(it.what + " is outside the drawing");
		}
		for (let i = 0; i < items.length; i++) {
			for (let j = i + 1; j < items.length; j++) {
				const a = items[i].r, b = items[j].r;
				if (a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5)
					problems.push(items[i].what + " overlaps " + items[j].what);
			}
		}
		const line = document.querySelector("#net-places");
		return { height: d.height, problems: problems, labels: labels, line: line ? line.textContent : "no line under the drawing",
			isolated: line ? [...line.querySelectorAll("bdi")].map((b) => b.textContent + "|" + getComputedStyle(b).unicodeBidi) : [] };
	})())`)
	if err := json.Unmarshal([]byte(got), &r); err != nil {
		t.Fatal(err)
	}
	size := eval[string](p, "size", `innerWidth + "x" + innerHeight`)
	for _, pr := range r.Problems {
		t.Errorf("%s, %d boxes: %s", size, len(boxes), pr)
	}
	if p.vp.mobile && (r.Height < 160 || r.Height >= 600) {
		t.Errorf("%s, %d boxes: the drawing is %.0f px high on a phone, want 160 to 600", size, len(boxes), r.Height)
	}
	more := 0
	if m := regexp.MustCompile(`; (\d+) more on the cards\.$`).FindStringSubmatch(r.Line); m != nil {
		more, _ = strconv.Atoi(m[1])
	}
	missing := 0
	for _, b := range boxes {
		label, ok := r.Labels[b.name]
		switch {
		case !ok:
			t.Errorf("%s: %s is not on the network", size, b.name)
		case label == "":
			t.Errorf("%s, %d boxes: %s has no label", size, len(boxes), b.name)
		case !strings.HasPrefix(label, b.name) && (!strings.HasSuffix(label, "…") || !strings.HasPrefix(b.name, strings.TrimSuffix(label, "…"))):
			t.Errorf("%s: %s's label reads %q", size, b.name, label)
		}
		if b.place == "" || netLabel(b.name, b.place).MatchString(label) {
			continue
		}
		if label != b.name && !strings.HasSuffix(label, "…") {
			t.Errorf("%s: %s's label %q holds part of its place", size, b.name, label)
		}
		if !strings.Contains(r.Line, b.name+" · "+b.place) {
			missing++
		}
	}
	if r.Line == "Declared places are on the cards." {
		more = missing
	}
	if missing != more {
		t.Errorf("%s, %d boxes: places on neither a label nor the line under the drawing: %d; the line counts %d more: %q",
			size, len(boxes), missing, more, r.Line)
	}
	for _, iso := range r.Isolated {
		if !strings.HasSuffix(iso, "|isolate") {
			t.Errorf("%s: a place under the drawing is not isolated: %q", size, iso)
		}
	}
	// How long the page takes to lay the drawing out again, as on a resize.
	took := run(p, "layout time", chromedp.Evaluate[float64](`new Promise((done) => {
		let t0 = 0;
		requestAnimationFrame(() => { t0 = performance.now(); });
		window.dispatchEvent(new Event("resize"));
		requestAnimationFrame(() => done(performance.now() - t0));
	})`, chromedp.EvalAwaitPromise))
	t.Logf("%s, %d boxes (drawing %.0f px high, laid out in %.0f ms): labels %q; under the drawing %q", size, len(boxes), r.Height, took, r.Labels, r.Line)
}

// TestActivityFeed checks the activity poll on its own. Recent Activity keeps the newest events
// it has a line for, whatever else the journal sends. And a box that comes online while /api/boxes
// is slow gets its console line at the activity poll's own pace; the hardware joins the line when
// the box's card arrives.
func TestActivityFeed(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	at := func(sec int) string {
		return time.Now().UTC().Add(time.Duration(sec) * time.Second).Format(time.RFC3339)
	}
	events := []map[string]any{
		{"id": 1, "ts": at(-60), "kind": "box_online", "box": "sevslaptop", "location": "Vancouver"},
		{"id": 2, "ts": at(-50), "kind": "call", "box": "sevslaptop", "location": "Vancouver", "model": "qwen2.5:0.5b",
			"prompt_tokens": 21, "completion_tokens": 11, "tokens_per_second": 17.7, "status": 200},
	}
	// Newer events Recent Activity has no line for: key counts, which this gateway still sends,
	// and a kind a later gateway might add.
	for id := 3; id <= 8; id++ {
		events = append(events, map[string]any{"id": id, "ts": at(-40 + id), "kind": "key_issued"})
	}
	events = append(events, map[string]any{"id": 9, "ts": at(-30), "kind": "box_renamed", "box": "sevslaptop"})
	f.set(typical[:2], events)

	p := newTab(t, viewport{name: "activity-1920x1080", width: 1920, height: 1080, scale: 1})
	p.name = "dash"
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("Live", `document.querySelector("#dash-status").textContent.startsWith("Live") &&
		[...document.querySelectorAll("#console-lines .line")].length === 2`, 10*time.Second)
	recent := eval[[]string](p, "recent activity", `[...document.querySelectorAll("#activity li")].map((li) => li.textContent)`)
	if len(recent) != 2 || !strings.HasSuffix(recent[0], "sevslaptop served 32 tokens") || !strings.HasSuffix(recent[1], "sevslaptop · Vancouver came online") {
		t.Errorf("Recent Activity reads %q, want the call and the box coming online", recent)
	}
	p.snap("recent-activity", "#activity-window")

	// A new box comes online while every /api/boxes answer takes 4.5 s.
	f.mu.Lock()
	f.boxesDelay = 4500 * time.Millisecond
	f.boxes = append(f.boxes, standIn{"burnaby-lab-tower", "Burnaby"})
	f.events = append(f.events, map[string]any{"id": 10, "ts": at(0), "kind": "box_online", "box": "burnaby-lab-tower", "location": "Burnaby"})
	published := time.Now()
	f.mu.Unlock()
	line := `[...document.querySelectorAll("#console-lines .line")].map((l) => l.textContent).find((l) => l.includes("burnaby-lab-tower · Burnaby connected")) || ""`
	p.wait("the console line while the cards are slow", line, 4*time.Second)
	t.Logf("console line %.1f s after the box came online, with /api/boxes answering in 4.5 s", time.Since(published).Seconds())
	p.wait("the hardware on the line", `(`+line+`).endsWith("burnaby-lab-tower · Burnaby connected (Apple M2, 16 GB)")`, 9*time.Second)
	t.Logf("hardware on the line %.1f s after the box came online", time.Since(published).Seconds())
	f.mu.Lock()
	var gap time.Duration
	for i := 1; i < len(f.activityAt); i++ {
		if f.activityAt[i].After(published) {
			gap = max(gap, f.activityAt[i].Sub(f.activityAt[i-1]))
		}
	}
	f.boxesDelay = 0
	f.mu.Unlock()
	t.Logf("longest pause between activity polls while /api/boxes was slow: %.1f s", gap.Seconds())
	if gap > 3500*time.Millisecond { // the 2 s pause, the answer and slack
		t.Errorf("the activity poll paused %.1f s while /api/boxes was slow; it waited for the cards", gap.Seconds())
	}
	p.snap("console-hardware", "#console-window")
	p.finish(&site{port: f.port})
}

// TestNetworkGatewayName: the gateway's node on the map is labelled with the name /api/site gives
// (Community Gateway when it gives none, and the longest name a setting takes), the label fits
// the drawing and touches nothing on the projector (1920x1080) and a phone (390x844), and a name
// the setting changes while the page is open replaces the label. The text is set through
// textContent, so markup in a name stays text.
func TestNetworkGatewayName(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	const long = "Fraser Valley Community Gateway Networks" // 40 characters
	const word = "WWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWW" // 40 wide letters, no space to wrap at
	label := `[...document.querySelectorAll("#net-svg .gateway text tspan")].map((e) => e.textContent).join(" ")`
	for _, vp := range []viewport{
		{name: "gateway-name-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "gateway-name-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "dash"
			boxes := typical[:5]
			for _, c := range []struct{ set, want string }{
				{"", "Community Gateway"},
				{"Vancouver Community Gateway", "Vancouver Community Gateway"},
				{long, long},
				{word, word},
				{"<b>x</b> Gateway", "<b>x</b> Gateway"},
			} {
				f.mu.Lock()
				f.gatewayName = c.set
				f.mu.Unlock()
				f.set(boxes, callEvents(boxes))
				p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
				p.wait("the gateway's label", `document.fonts.status === "loaded" &&
					document.querySelectorAll('#net-svg .node[data-status="online"]').length === 5 &&
					`+label+` === `+jsString(c.want), 10*time.Second)
				pause(t.Context(), 300*time.Millisecond)
				t.Logf("gateway name %q", c.want)
				checkNetwork(t, p, boxes)
				if got := eval[string](p, "the label", label); got != c.want {
					t.Errorf("%s: gateway label %q, want %q", vp.name, got, c.want)
				}
				if c.set == "" {
					p.snap("gateway-name-map", "#network-window")
				}
			}
			// A name the setting changes while the page is open replaces the label.
			f.mu.Lock()
			f.gatewayName = "Surrey Community Gateway"
			f.mu.Unlock()
			p.wait("the label follows the setting", label+` === "Surrey Community Gateway"`, 20*time.Second)
			p.finish(&site{port: f.port})
		})
	}
}

// TestDashboardNetworkReportDownload clicks the dashboard's Download network report (.json) button
// on a mobile viewport and verifies the exported JSON contains live stats, boxes, status counts,
// explicit coverage metadata, null for unreported token counts, and zero key fragments.
func TestDashboardNetworkReportDownload(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	ts := time.Now().UTC().Format(time.RFC3339)
	f.mu.Lock()
	f.ledgerRows = []map[string]any{
		{"id": "req_1", "ts": ts, "box": "sevslaptop", "model": "qwen4:35b-a3b", "key": "abc123",
			"prompt_tokens": 120, "completion_tokens": 40, "ttft_ms_including_queue": 350, "duration_ms": 1500, "status": 200},
		{"id": "req_2", "ts": ts, "box": "sevslaptop", "model": "z-image-turbo", "key": "def456",
			"prompt_tokens": nil, "completion_tokens": nil, "ttft_ms_including_queue": nil, "duration_ms": 21000, "status": 200},
		{"id": "req_3", "ts": ts, "box": "sevslaptop", "model": "z-image-turbo", "key": "ghi789",
			"prompt_tokens": nil, "completion_tokens": nil, "ttft_ms_including_queue": nil, "duration_ms": 50, "status": 503},
	}
	f.mu.Unlock()
	f.set(typical[:2], callEvents(typical[:2]))

	p := newTab(t, viewport{name: "report-390x844", width: 390, height: 844, scale: 2, mobile: true})
	p.name = "dash"
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("Live", `document.querySelector("#dash-status").textContent.startsWith("Live")`, 10*time.Second)

	// Capture the generated JSON blob without triggering an OS save dialog.
	eval[string](p, "capture blob", `(() => {
		window.__capturedReport = null;
		const orig = URL.createObjectURL.bind(URL);
		URL.createObjectURL = (blob) => {
			blob.text().then((txt) => { window.__capturedReport = txt; });
			return orig(blob);
		};
		return "ok";
	})()`)
	p.do("click download report", chromedp.Click(chromedp.CSS("#download-report")))
	p.wait("report downloaded", `!!window.__capturedReport && document.querySelector("#report-status").textContent.includes("Downloaded communitytokens-report-")`, 10*time.Second)

	raw := eval[string](p, "read captured report", `window.__capturedReport`)
	for _, secret := range []string{"abc123", "def456", "ghi789", `"key":`} {
		if strings.Contains(raw, secret) {
			t.Errorf("exported report leaked %q", secret)
		}
	}
	var report struct {
		SchemaVersion int    `json:"schema_version"`
		GeneratedAt   string `json:"generated_at"`
		GatewayName   string `json:"gateway_name"`
		Window        struct {
			LedgerLimit     int  `json:"ledger_limit"`
			LedgerRowCount  int  `json:"ledger_row_count"`
			LedgerTruncated bool `json:"ledger_truncated"`
		} `json:"reporting_window"`
		Boxes  []map[string]any `json:"boxes"`
		Ledger struct {
			StatusCounts struct {
				Succeeded2xx   int `json:"succeeded_2xx"`
				Unavailable503 int `json:"unavailable_503"`
			} `json:"status_counts"`
			Rows []map[string]any `json:"rows"`
		} `json:"ledger"`
	}
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("invalid exported JSON: %v\n%s", err, raw)
	}
	if report.SchemaVersion != 1 || report.GatewayName != "Community Gateway" {
		t.Errorf("metadata: %+v", report)
	}
	if _, err := time.Parse(time.RFC3339Nano, report.GeneratedAt); err != nil {
		t.Errorf("generated_at %q: %v", report.GeneratedAt, err)
	}
	if report.Window.LedgerLimit != 500 || report.Window.LedgerRowCount != 3 || report.Window.LedgerTruncated {
		t.Errorf("reporting_window: %+v", report.Window)
	}
	if len(report.Boxes) != 2 {
		t.Errorf("boxes count %d, want 2", len(report.Boxes))
	}
	if report.Ledger.StatusCounts.Succeeded2xx != 2 || report.Ledger.StatusCounts.Unavailable503 != 1 {
		t.Errorf("status_counts: %+v", report.Ledger.StatusCounts)
	}
	if len(report.Ledger.Rows) != 3 || report.Ledger.Rows[1]["prompt_tokens"] != nil || report.Ledger.Rows[1]["ttft_ms_including_queue"] != nil {
		t.Errorf("unreported image metrics must remain null: %+v", report.Ledger.Rows)
	}
	p.finish(&site{port: f.port})
}

// TestLedgerMedia: the Ledger's token columns hold only the counts an engine reported, "none" where
// it reported none. An image or audio call shows its media units, and the disclosed
// equivalent labelled eq. tokens, in a Media column of its own, blank on chat rows. The totals'
// Tokens column is the engine count alone, and their Media column holds the media totals, the
// characters of compressed speech included. On the
// projector's table and in the phone's labelled cells.
func TestLedgerMedia(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	ts := time.Now().UTC().Format(time.RFC3339)
	row := func(id, model string, prompt, completion any, status int, media ...any) map[string]any {
		r := map[string]any{"id": id, "ts": ts, "box": "sevslaptop", "model": model, "key": "abc123",
			"prompt_tokens": prompt, "completion_tokens": completion, "ttft_ms_including_queue": nil, "duration_ms": 1500, "status": status}
		if len(media) == 4 {
			r["media_kind"], r["media_unit"], r["media_qty"] = media[0], media[1], media[2]
			if media[3] != nil {
				r["equivalent_tokens"] = media[3]
			}
		}
		return r
	}
	mediaTotals := map[string]any{"requests_served": 5, "prompt_tokens": 240, "completion_tokens": 55, "tokens_served": 295,
		"images_generated": 2, "audio_seconds": 7.7, "speech_characters": 1000, "equivalent_tokens": 3346}
	all := map[string]any{"requests_served": 8, "prompt_tokens": 840, "completion_tokens": 355, "tokens_served": 1195,
		"images_generated": 2, "audio_seconds": 7.7, "speech_characters": 1000, "equivalent_tokens": 3346}
	boxTotals := map[string]any{"box": "sevslaptop"}
	for k, v := range mediaTotals {
		boxTotals[k] = v
	}
	f.mu.Lock()
	f.ledgerRows = []map[string]any{
		row("r1", "qwen4:35b-a3b", 120, 40, 200),
		row("r2", "z-image-turbo", nil, nil, 200, "image", "image", 2, 3000),
		row("r3", "whisper-large-v3", 120, 15, 200, "transcription", "second", 4.5, nil),
		row("r4", "kokoro-82m", nil, nil, 200, "speech", "second", 3.2, 96),
		row("r5", "kokoro-82m", nil, nil, 200, "speech", "character", 1000, 250),
		row("r6", "z-image-turbo", nil, nil, 503),
	}
	f.ledgerTotal = map[string]any{
		"boxes": []any{boxTotals, map[string]any{"box": "studio", "requests_served": 3, "prompt_tokens": 600, "completion_tokens": 300, "tokens_served": 900}},
		"all":   all,
	}
	f.mu.Unlock()
	f.set(typical[:2], callEvents(typical[:2]))

	cells := func(body string, labels ...string) string {
		return `[...document.querySelectorAll("` + body + ` tr")].map((tr) => ` + jsString(strings.Join(labels, "|")) + `.split("|")
			.map((l) => { const c = tr.querySelector('[data-label="' + l + '"]'); return c ? c.textContent : "(no " + l + " cell)"; }).join("|"))`
	}
	wantRows := []string{
		"120|40|",
		"none|none|2 images · 3,000 eq. tokens",
		"120|15|4.5 s transcribed",
		"none|none|3.2 s of speech · 96 eq. tokens",
		"none|none|1,000 characters · 250 eq. tokens",
		"none|none|",
	}
	mediaAll := "2 images, 7.7 s of audio, 1,000 characters · 3,346 eq. tokens"
	wantTotals := []string{"295|" + mediaAll, "900|"}
	wantFoot := []string{"1,195|" + mediaAll}
	for _, vp := range []viewport{
		{name: "ledger-media-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "ledger-media-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.name = "dash"
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the ledger", `document.fonts.status === "loaded" && document.querySelectorAll("#rows-body tr").length === 6 &&
				document.querySelectorAll("#totals-body tr").length === 2`, 15*time.Second)
			heads := eval[[]string](p, "headers", `["#totals", "#rows"].map((t) => [...document.querySelectorAll(t + " thead th")].map((th) => th.textContent).join("|"))`)
			if want := "Box|Requests|Prompt tokens|Completion tokens|Tokens|Media"; heads[0] != want {
				t.Errorf("totals headers %q, want %q", heads[0], want)
			}
			if want := "Time|Box|Model|Key|Prompt tokens|Completion tokens|Media|First token|Duration|Status"; heads[1] != want {
				t.Errorf("rows headers %q, want %q", heads[1], want)
			}
			if got := eval[[]string](p, "rows", cells("#rows-body", "Prompt tokens", "Completion tokens", "Media")); !slices.Equal(got, wantRows) {
				t.Errorf("rows:\n got %q\nwant %q", got, wantRows)
			}
			if got := eval[[]string](p, "totals", cells("#totals-body", "Tokens", "Media")); !slices.Equal(got, wantTotals) {
				t.Errorf("totals:\n got %q\nwant %q", got, wantTotals)
			}
			if got := eval[[]string](p, "all boxes", cells("#totals-foot", "Tokens", "Media")); !slices.Equal(got, wantFoot) {
				t.Errorf("all boxes:\n got %q\nwant %q", got, wantFoot)
			}
			if vp.mobile {
				if got := eval[string](p, "phone label", `getComputedStyle(document.querySelector('#rows-body tr:nth-child(2) [data-label="Media"]'), "::before").content`); got != `"Media"` {
					t.Errorf("the phone's Media cell is labelled %s", got)
				}
			}
			checkPage(t, p)
			p.snap("ledger-media", "#usage-ledger")
			p.finish(&site{port: f.port})
		})
	}
}

// TestStatsMedia: Community Stats shows equivalent tokens (all time) in its own column as a
// clean figure without a "+" or "eq." suffix, and images created and seconds transcribed in one
// tile ("Media, all time", "N images · M s transcribed"), as /api/stats gives them.
// A field the API lacks shows a dash, and 0 shows only when the API says 0. The tiles stay one row
// on the projector and a laptop, align cleanly across top and bottom edges, keep the live windows
// fitting the projector (the taskbar showing on a 1040-high screen included), and show every label
// and figure whole on a phone.
func TestStatsMedia(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	setStats := func(s map[string]any) {
		f.mu.Lock()
		f.statsSet = s
		f.mu.Unlock()
	}
	eq := `document.querySelector('[data-stat="equivalent_tokens_all"]').textContent`
	eqTile := `document.querySelector('[data-stat="equivalent_tokens_all"]').closest("li")`
	images := `document.querySelector('[data-stat="images_created_all"]').textContent`
	videos := `document.querySelector('[data-stat="videos_created_all"]').textContent`
	secs := `document.querySelector('[data-stat="seconds_transcribed_all"]').textContent`
	tile := `document.querySelector('[data-stat="images_created_all"]').closest("li")`
	value := tile + `.querySelector(".stat-value").textContent.replace(/\s+/g, " ")`
	for _, vp := range []viewport{
		{name: "stats-media-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "stats-media-1512x860", width: 1512, height: 860, scale: 1},
		{name: "stats-media-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			setStats(nil)
			p := newTab(t, vp)
			p.name = "dash"
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the media figures", `document.fonts.status === "loaded" && `+eq+` === "456,789" && `+images+` === "4,321" && `+videos+` === "56" && `+secs+` === "98,765.4"`, 15*time.Second)
			pause(t.Context(), 300*time.Millisecond)
			if got := eval[[]string](p, "the equivalent tokens tile", `[`+eqTile+`.querySelector(".stat-label").textContent, `+eq+`]`); !slices.Equal(got, []string{"Equivalent tokens, all time", "456,789"}) {
				t.Errorf("the equivalent tokens tile reads %q", got)
			}
			if got := eval[[]string](p, "the token tiles", `[document.querySelector('[data-stat="tokens_today"]').textContent, document.querySelector('[data-stat="tokens_all"]').textContent]`); !slices.Equal(got, []string{"123,456", "9,876,543"}) {
				t.Errorf("the token tiles read %q", got)
			}
			if got := eval[[]string](p, "the media tile", `[`+tile+`.querySelector(".stat-label").textContent, `+value+`]`); !slices.Equal(got, []string{"Media, all time", "4,321 images · 56 videos · 98,765.4 s transcribed"}) {
				t.Errorf("the media tile reads %q", got)
			}
			if !vp.mobile {
				if rows := eval[int](p, "tile rows", `new Set([...document.querySelectorAll(".stat-tiles li")].map((li) => Math.round(li.getBoundingClientRect().top))).size`); rows != 1 {
					t.Errorf("the stat tiles take %d rows at %dx%d, want 1", rows, vp.width, vp.height)
				}
				if tops := eval[int](p, "value tops", `new Set([...document.querySelectorAll(".stat-tiles .stat-value")].map((el) => Math.round(el.getBoundingClientRect().top))).size`); tops != 1 {
					t.Errorf("the stat values align to %d top edges at %dx%d, want 1", tops, vp.width, vp.height)
				}
			}
			if cut := eval[[]string](p, "cut tiles", `[...document.querySelectorAll(".stat-tiles .stat-label, .stat-tiles .stat-value")]
				.filter((s) => s.scrollWidth > s.clientWidth + 1 || s.scrollHeight > s.clientHeight + 1 ||
					s.getBoundingClientRect().right > document.querySelector("#stats-window").getBoundingClientRect().right + 0.5)
				.map((s) => s.textContent)`); len(cut) > 0 {
				t.Errorf("cut off at %dx%d: %q", vp.width, vp.height, cut)
			}
			checkPage(t, p)
			checkFits(t, p)
			checkTextSizes(t, p)
			p.snap("stats", "#stats-window")
			if !vp.mobile {
				p.snap("screen", "")
			}

			setStats(map[string]any{"equivalent_tokens_all": 0, "images_created_all": 0, "videos_created_all": 0, "seconds_transcribed_all": 0})
			p.wait("0 where the API says 0", eq+` === "0" && `+images+` === "0" && `+videos+` === "0" && `+secs+` === "0" && `+value+` === "0 images · 0 videos · 0 s transcribed"`, 15*time.Second)
			setStats(map[string]any{"images_created_all": 1, "videos_created_all": 1, "seconds_transcribed_all": 2.5})
			p.wait("one image and one video", value+` === "1 image · 1 video · 2.5 s transcribed"`, 15*time.Second)
			setStats(map[string]any{"equivalent_tokens_all": nil, "images_created_all": nil, "videos_created_all": nil, "seconds_transcribed_all": nil})
			p.wait("a dash where the API lacks the field", eq+` === "–" && `+images+` === "–" && `+videos+` === "–" && `+secs+` === "–"`, 15*time.Second)

			if vp.width == 1920 {
				// A 1080 projector less a browser's bar, with the taskbar showing: the live windows
				// still fit, and the network drawing keeps its floor.
				setStats(nil)
				p.wait("the media figures again", images+` === "4,321"`, 15*time.Second)
				p.do("close the Ledger", chromedp.Click(chromedp.CSS("#usage-ledger .tb-close")))
				p.wait("the taskbar", `!!document.querySelector(".taskbar") && document.querySelector(".taskbar").getClientRects().length > 0`, 5*time.Second)
				p.do("resize to 1920x1040", chromedp.EmulateViewport(1920, 1040, chromedp.EmulateScale(vp.scale)))
				p.wait("the layout at 1920x1040", `innerWidth === 1920 && innerHeight === 1040`, 5*time.Second)
				pause(t.Context(), 300*time.Millisecond)
				checkFits(t, p)
				p.snap("taskbar-1920x1040", "")
			}
			p.finish(&site{port: f.port})
		})
	}
}

// contributorRows is the contributors of /api/leaderboard as the gateway serves them: each box with
// its calls from consumers, its tokens and its hours online, ranked in the order given.
func contributorRows(rows ...struct {
	box           string
	calls, tokens int
}) []any {
	out := []any{}
	for i, r := range rows {
		out = append(out, map[string]any{"rank": i + 1, "box": r.box, "display_name": r.box, "calls": r.calls, "tokens": r.tokens, "hours_online": 2.5})
	}
	return out
}

// TestTopBoxesFollowLeaderboard: the dashboard's Top boxes are the first five of the leaderboard's
// Top Contributors, in its order and with its figures (calls from consumers, then tokens), whatever
// order the cards' own totals would give. The stand-in cards rank sevslaptop first by tokens served,
// and the leaderboard leaves it out, as it leaves out calls a producer makes to their own box. A new
// order on the leaderboard reaches the dashboard, and an empty board shows the empty line.
func TestTopBoxesFollowLeaderboard(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	type row = struct {
		box           string
		calls, tokens int
	}
	f := startFakeAPI(t)
	boxes := typical
	f.set(boxes, callEvents(boxes))
	board := []row{
		{"richmond-garage", 120, 26186},
		{"strathcona-hub", 72, 56833},
		{"eastvan-studio-mini", 54, 57105},
		{"burnaby-lab-tower", 46, 42150},
		{"kitsilano-library-desk", 11, 7226},
		{"northshore-den", 6, 199932},
	}
	setBoard := func(rows ...row) {
		f.mu.Lock()
		f.leaderboard = map[string]any{"founding": []any{}, "contributors": contributorRows(rows...), "founding_count": 0, "slots": 7}
		f.mu.Unlock()
	}
	tops := `[...document.querySelectorAll("#tops li")]`
	order := tops + `.map((li) => li.dataset.box).join(",")`
	want := func(rows []row) string {
		names := []string{}
		for _, r := range rows {
			names = append(names, r.box)
		}
		return strings.Join(names, ",")
	}

	// On the projector the window has a fixed height and fit keeps the rows it shows, the first ones;
	// on a phone the window grows and shows all five.
	prefix := `((o, w) => o.length > 0 && (w + ",").startsWith(o + ","))(` + order + `, ` + jsString(want(board[:5])) + `)`
	proj := newTab(t, viewport{name: "top-boxes-1920x1080", width: 1920, height: 1080, scale: 1})
	proj.name = "dash"
	setBoard(board...)
	proj.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	proj.wait("the leaderboard's first rows", prefix, 15*time.Second)
	t.Logf("projector shows %q", eval[string](proj, "the rows", order))
	proj.snap("top-boxes", "#top-window")
	proj.finish(&site{port: f.port})

	p := newTab(t, viewport{name: "top-boxes-390x844", width: 390, height: 844, scale: 2, mobile: true})
	p.name = "dash"
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the leaderboard's first five", order+` === `+jsString(want(board[:5])), 15*time.Second)
	texts := eval[[]string](p, "the rows", tops+`.map((li) => li.textContent)`)
	for i, r := range board[:5] {
		calls, tokens := commas(r.calls)+" calls", commas(r.tokens)+" tokens"
		if i >= len(texts) || !strings.Contains(texts[i], r.box) || !strings.Contains(texts[i], calls) || !strings.Contains(texts[i], tokens) {
			t.Errorf("row %d: %q, want %s with %s and %s", i+1, texts[i], r.box, calls, tokens)
		}
	}
	if eval[bool](p, "the empty line", `!document.querySelector("#top-empty").hidden`) {
		t.Error("the empty line shows beside a full list")
	}

	// A new order on the leaderboard reaches the dashboard.
	next := []row{board[1], board[0], board[3], board[2], board[5]}
	setBoard(next...)
	p.wait("the leaderboard's new order", order+` === `+jsString(want(next)), 15*time.Second)

	// An empty board empties the list and shows the empty line.
	setBoard()
	p.wait("the empty line", tops+`.length === 0 && !document.querySelector("#top-empty").hidden`, 15*time.Second)
	p.finish(&site{port: f.port})
}

// TestMascotBanterLive: Powered by People shows all four mascots (bunny, bear, critter, wizard
// lizard), defaults cleanly to the static motto when /api/banter is idle, and updates live when
// /api/banter serves a new turn (moving the speech bubble pointer and setting data-speaking on
// the active mascot).
func TestMascotBanterLive(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	f := startFakeAPI(t)
	f.set(typical[:3], callEvents(typical[:3]))
	setBanter := func(b map[string]any) {
		f.mu.Lock()
		f.banter = b
		f.mu.Unlock()
	}
	for _, vp := range []viewport{
		{name: "banter-1920x1080", width: 1920, height: 1080, scale: 1},
		{name: "banter-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			setBanter(nil)
			p := newTab(t, vp)
			p.name = "dash"
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("all four mascots loaded", `document.fonts.status === "loaded" &&
				document.querySelectorAll(".mascot-row img").length === 4 &&
				[...document.querySelectorAll(".mascot-row img")].every((img) => img.complete && img.naturalWidth > 0)`, 15*time.Second)

			setBanter(map[string]any{
				"speaker": "wizard",
				"text":    "Keep your VRAM warm, friends, fresh pixels ahead!",
				"box":     "apr",
				"turn":    1,
			})
			p.wait("wizard live banter", `document.querySelector("#mascot-bubble").dataset.speaker === "wizard" &&
				document.querySelector("#mascot-bubble").textContent.includes("Keep your VRAM warm") &&
				document.querySelector('.mascot-row picture[data-mascot="wizard"]').dataset.speaking === "true" &&
				document.querySelector("#mascot-line").textContent === "Live banter via apr"`, 15*time.Second)
			pause(t.Context(), 250*time.Millisecond)
			checkPage(t, p)
			checkFits(t, p)
			checkTextSizes(t, p)
			p.snap("mascots-wizard", "#mascots-window")
			p.finish(&site{port: f.port})
		})
	}
}

// commas writes n as en-CA does: 26186 as 26,186.
func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
