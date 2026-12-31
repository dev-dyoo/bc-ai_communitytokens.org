package browser

// The dashboard as a page of the frame (ADR 0084): the control room with a network in it, at the widths people
// have; the parts that lie behind tabs and the addresses that open them; and what a refresh leaves alone.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestControlRoom' ./test/browser/
//
// With CT_CONTROL_PICTURES=<dir> TestControlRoom saves the whole page there at each width.

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// chips are the computers of theFifteen as their cards describe them.
var chips = map[string]map[string]any{
	"sev":                  {"chip": "Apple M4 Pro", "memory_gb": 48, "gpu_cores": 20, "os": "macOS 15.7"},
	"apr":                  {"chip": "AMD Ryzen 7", "gpu": "NVIDIA GeForce RTX 4070", "memory_gb": 32, "os": "Windows 11"},
	"warden":               {"chip": "Intel Xeon", "gpu": "2× NVIDIA GeForce RTX 3060", "memory_gb": 64, "os": "Ubuntu 24.04"},
	"krugpalace":           {"chip": "AMD Ryzen 9", "gpu": "NVIDIA GeForce RTX 3090", "memory_gb": 64, "os": "Ubuntu 24.04"},
	"astrophage":           {"chip": "AMD Ryzen 7", "gpu": "NVIDIA GeForce RTX 3070 Ti", "memory_gb": 32, "os": "Windows 11"},
	"dread-pirate-roberts": {"chip": "Intel Core i9", "gpu": "NVIDIA GeForce RTX 3080", "memory_gb": 32, "os": "Ubuntu 24.04"},
	"treeislandai":         {"chip": "AMD Threadripper", "gpu": "NVIDIA RTX A6000", "memory_gb": 64, "os": "Ubuntu 24.04"},
}

// startControlRoom is the network of theFifteen with everything the dashboard shows: calls, a ledger, a board,
// two more gateways, a browser tab and two owners who say that they are here.
func startControlRoom(t *testing.T) *fakeAPI {
	t.Helper()
	f := startHeroesAPI(t)
	now := time.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	badge := func(id, label string) map[string]any {
		return map[string]any{"id": id, "label": label, "how_earned": "Earned by its computer.", "awarded_at": "2026-12-14T10:00:00Z",
			"image": "/img/badges/" + id + ".png", "image_2x": "/img/badges/" + id + "@2x.png"}
	}
	var online []standIn
	totals, rows, board := []any{}, []map[string]any{}, []any{}
	all := map[string]int{"requests_served": 0, "prompt_tokens": 0, "completion_tokens": 0, "tokens_served": 0}
	for i, b := range theFifteen {
		card := maps.Clone(f.cardOf[b.name])
		calls, _ := b.usage["requests_served"].(int)
		usage := maps.Clone(b.usage)
		usage["tokens_served"] = calls * 1431
		if images, ok := b.usage["images_generated"].(int); ok {
			usage["equivalent_tokens"] = images * 1500
		}
		card["usage"] = usage
		card["description"] = "Keeps watch and answers when somebody calls."
		card["capabilities"] = []any{"chat"}
		card["vouches"] = i % 4
		card["badges"] = []any{badge("genesis-member", "Genesis Member"), badge("gpu-contributor", "GPU Contributor"), badge("network-node", "Network Node"),
			badge("compute-provider", "Compute Provider"), badge("clean-streak", "Clean Streak")}
		card["hardware"] = map[string]any{"chip": "Apple M4", "memory_gb": 16, "gpu_cores": 10, "os": "macOS 15.7"}
		if chips[b.name] != nil {
			card["hardware"] = chips[b.name]
		}
		if b.name == "sev" {
			card["owner_status"] = "online"
		}
		if b.name == "warden" {
			card["owner_status"] = "away"
		}
		f.cardOf[b.name] = card
		totals = append(totals, map[string]any{"box": b.name, "requests_served": calls, "prompt_tokens": calls * 431, "completion_tokens": calls * 1000,
			"tokens_served": calls * 1431, "images_generated": b.usage["images_generated"], "videos_generated": b.usage["videos_generated"], "audio_seconds": b.usage["audio_seconds"]})
		for k, v := range map[string]int{"requests_served": calls, "prompt_tokens": calls * 431, "completion_tokens": calls * 1000, "tokens_served": calls * 1431} {
			all[k] += v
		}
		if !b.off {
			online = append(online, standIn{b.name, b.place})
		}
	}
	f.ledgerTotal = map[string]any{"boxes": totals, "all": all}
	models := []string{"qwen4:35b-a3b", "muse-glimmer-1.5:30b", "llama4:8b"}
	for i := range 50 {
		status := 200
		if i%17 == 5 {
			status = 499
		}
		rows = append(rows, map[string]any{"id": fmt.Sprintf("call-%d", 50-i), "ts": now.Add(time.Duration(-i) * 37 * time.Second).Format(time.RFC3339), "box": online[i%len(online)].name,
			"model": models[i%3], "key": "k7m2qa", "prompt_tokens": 210 + 13*i, "completion_tokens": 640 + 31*i, "ttft_ms_including_queue": 320 + 11*i, "duration_ms": 9200 + 210*i, "status": status})
	}
	f.ledgerRows = rows
	for i, b := range online[:7] {
		board = append(board, map[string]any{"rank": i + 1, "box": b.name, "display_name": b.name, "calls": 9200 - 1100*i, "tokens": 12400300 - 1200400*i, "hours_online": 80})
	}
	f.leaderboard = map[string]any{"founding": []any{}, "contributors": board, "founding_count": 0, "slots": 7}
	f.events = callsFrom(1, 24, online)
	for _, e := range f.events {
		id, _ := e["id"].(int)
		e["model"], e["completion_tokens"] = models[id%3], 700+91*id
	}
	f.events[9]["status"] = 503
	f.events[20] = map[string]any{"id": 21, "ts": now.Format(time.RFC3339), "kind": "box_online", "box": "warden", "location": "yonder"}
	gw := func(id, name, place, status string, self bool, on, total, calls, tokens int) map[string]any {
		return map[string]any{"id": id, "name": name, "location": place, "status": status, "self": self, "open_to_members": id != "singapore", "online_boxes": on, "total_boxes": total,
			"calls_24h": calls, "tokens_24h": tokens, "capabilities": []any{"chat", "images"}, "public_url": "https://" + id + ".example.org",
			"models": []any{"qwen4:35b-a3b", "muse-glimmer-1.5:30b", "llama4:8b", "gemma4:12b", "z-image-turbo", "kokoro"}}
	}
	f.gateways = []map[string]any{gw("self", "Vancouver Community Gateway", "Vancouver", "online", true, 11, 15, 2361, 3408381),
		gw("frankfurt", "Frankfurt Community Gateway", "Frankfurt", "online", false, 2, 3, 91, 118204), gw("singapore", "Singapore Community Gateway", "Singapore", "offline", false, 0, 2, 37, 40775)}
	f.tabs = []any{map[string]any{"id": "tab-kitchen", "display_name": "kitchen-laptop", "busy": false, "vouched_by": []any{"kk-m2"}, "model": "SmolLM2 360M Instruct", "engine": "WebAssembly", "calls_served": 14, "tokens_served": 3918}}
	f.statsSet = map[string]any{"boxes_online": len(online), "boxes_total": 15, "browser_tabs_online": 1, "browser_tabs_all": 2, "memory_gb_shared": 368, "memory_gb_total": 557,
		"gpus_shared": 12, "gpus_total": 16, "gpu_vram_gb_shared": 130, "gpu_cores_shared": 60, "keys_today": 3, "keys_all": 98, "calls_today": 2361, "calls_all": 47562, "tokens_today": 3408381,
		"tokens_all": 144742554, "equivalent_tokens_all": 11201520, "images_created_all": 156, "videos_created_all": 703, "seconds_transcribed_all": 14084}
	return f
}

// controlRoomReady: the cards, the map, the tabs, the gateways and the ledger are in, and the sign says Live.
const controlRoomReady = `document.fonts.status === "loaded" && document.querySelector("#dash-status").textContent.startsWith("Live") &&
	document.querySelectorAll("#cards .card").length === 15 && document.querySelectorAll("#rows-body tr").length === 50 && document.querySelectorAll("#net-svg .node").length > 8 &&
	document.querySelectorAll(".constellation-card").length === 3 && document.querySelectorAll(".bn-card").length === 1 &&
	[...document.images].every((i) => i.complete || i.loading === "lazy")`

// showLeaf opens the tab whose part has the id, as a visitor does.
func (p *tab) showLeaf(id string) {
	p.t.Helper()
	p.do("open the tab of #"+id, chromedp.Evaluate[chromedp.Void](`(() => {
		const [tabs, word] = document.getElementById(`+jsString(id)+`).closest("[data-leaf]").dataset.leaf.split(":");
		document.querySelector('[data-tabs="' + tabs + '"] [data-show="' + word + '"]').click();
	})()`))
}

// snapPart saves a picture of the part with the id, and opens its tab first when it lies behind one.
func (p *tab) snapPart(name, id string) {
	p.t.Helper()
	if eval[bool](p, "behind a tab", `document.getElementById(`+jsString(id)+`).closest("[data-leaf]")?.hidden === true`) {
		p.showLeaf(id)
	}
	p.snap(name, "#"+id)
}

// TestControlRoom: with a network in it the page fits every width, each of its tabs too, and all of its text is
// whole and large enough. On a laptop and a projector the live windows end above the taskbar.
func TestControlRoom(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	for _, vp := range []viewport{
		{name: "control-320", width: 320, height: 568, scale: 1, mobile: true},
		{name: "control-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "control-720", width: 720, height: 450, scale: 1}, // a laptop at 200 %
		{name: "control-768", width: 768, height: 1024, scale: 1},
		{name: "control-1024", width: 1024, height: 768, scale: 1},
		{name: "control-1300", width: 1300, height: 800, scale: 1},
		{name: "control-1440", width: 1440, height: 900, scale: 1},
		{name: "control-1920", width: 1920, height: 1080, scale: 1},
		{name: "control-2560", width: 2560, height: 1440, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the network", controlRoomReady, 20*time.Second)
			pause(t.Context(), 300*time.Millisecond)
			look := func(what string) {
				t.Helper()
				if got := eval[int64](p, "layout width", `innerWidth`); got != vp.width {
					t.Errorf("%s: the page lays out %d px wide", what, got)
				}
				for _, fault := range eval[[]string](p, "faults", pageFaults) {
					t.Errorf("%s: %s", what, fault)
				}
				for _, word := range eval[[]string](p, "titles", brokenTitles) {
					if word != "dread-pirate-roberts" { // a name that somebody typed breaks at its hyphens
						t.Errorf("%s: breaks %q inside a word", what, word)
					}
				}
			}
			look("at first")
			wide := vp.mobile || vp.width >= 1440 // between a phone and a laptop the tables scroll sideways in their frame
			if wide {
				checkCode(t, p)
			}
			checkTextSizes(t, p)
			if vp.width >= 1440 {
				if got := eval[float64](p, "the foot of the live windows", `document.querySelector(".consoles").getBoundingClientRect().bottom - document.querySelector("nav.task").getBoundingClientRect().top`); got > 0 {
					t.Errorf("the live windows run %.0f px under the taskbar", got)
				}
			}
			p.snap("first", "")
			if dir := lookDir(t, "CT_CONTROL_PICTURES"); dir != nil {
				eval[bool](p, "load all pictures", `(document.querySelectorAll("img[loading=lazy]").forEach((i) => { i.loading = "eager"; }), true)`)
				p.wait("all pictures", `[...document.images].every((i) => i.complete)`, 20*time.Second)
				if err := dir.WriteFile("dashboard-full-"+strconv.FormatInt(vp.width, 10)+".png", run(p, "the whole page", chromedp.FullScreenshot(100)), 0o600); err != nil {
					t.Error(err)
				}
			}
			for _, leaf := range []string{"activity-window", "top-window", "people-window", "rows"} {
				p.showLeaf(leaf)
				look("with " + leaf)
			}
			if wide {
				checkCode(t, p)
			}
			checkTextSizes(t, p)
			p.snap("other-tabs", "")
			p.snap("calls", "#usage-ledger")
			p.finish(&site{port: f.port})
		})
	}
}

// TestControlRoomAddresses: an address that leads to a part behind a tab opens it, as it loads and later, also
// when its window was closed, and the browser stays on the page's own parts. A link to a box goes to its card
// when the window with the cards is closed.
func TestControlRoomAddresses(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	p := newTab(t, viewport{name: "control-addresses", width: 1440, height: 900, scale: 1})
	w := wbOf(p)
	const seen = `((el) => { const r = el.getBoundingClientRect(); return el.checkVisibility() && r.top >= -1 && r.top < innerHeight - 100; })`
	inSight := func(what, sel string) {
		t.Helper()
		p.wait(what, seen+`(document.querySelector(`+jsString(sel)+`))`, 10*time.Second)
	}
	p.do("follow the home page's link", chromedp.Navigate(f.origin()+"/dashboard#activity-window"))
	p.wait("the page", controlRoomReady, 20*time.Second)
	inSight("Recent Activity", "#activity-window")
	for _, part := range []string{"top-window", "people-window", "load-window", "rows-title", "activity-window"} {
		w.get("go to "+part, `(location.hash = `+jsString(part)+`, "")`)
		inSight(part, "#"+part)
	}
	w.click("close", btn("Boxes and people", "close"))
	w.waitState("Boxes and people", "closed")
	w.get("go to the people", `(location.hash = "people-window", "")`)
	inSight("the people in a window that was closed", "#people-window")

	w.click("close the cards", btn("Compute you can use", "close"))
	w.waitState("Compute you can use", "closed")
	w.get("go to a box", `(location.hash = "xenonite", "")`)
	p.wait("the card", cardInSight("xenonite"), 5*time.Second)

	p.do("a new page at a box", chromedp.Navigate("about:blank"))
	p.do("a new page at a box", chromedp.Navigate(f.origin()+"/dashboard#warden"))
	p.wait("its card", cardInSight("warden"), 15*time.Second)
	p.do("a new page at the ledger", chromedp.Navigate("about:blank"))
	p.do("a new page at the ledger", chromedp.Navigate(f.origin()+"/dashboard#usage-ledger"))
	p.wait("the page", controlRoomReady, 20*time.Second)
	p.wait("the ledger, with the cards above it", `Math.abs(document.querySelector("#usage-ledger").getBoundingClientRect().top) < 60`, 5*time.Second)
	p.finish(&site{port: f.port})
}

// TestControlRoomConsole: the console behind another tab goes on, and when its tab opens it stands at its end if
// it stood there, and otherwise where its reader left it.
func TestControlRoomConsole(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	p := newTab(t, viewport{name: "control-console", width: 1440, height: 900, scale: 1})
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the network", controlRoomReady, 20*time.Second)
	const gap = `(() => { const c = document.querySelector("#live-console"); return c.scrollHeight - c.scrollTop - c.clientHeight; })()`
	arrive := func(id, lines int) {
		t.Helper()
		f.mu.Lock()
		f.events = append(f.events, callsFrom(id, 10, typical[:2])...)
		f.mu.Unlock()
		p.wait("ten more lines", `document.querySelector("#console-lines").childElementCount === `+strconv.Itoa(lines), 10*time.Second)
	}
	p.showLeaf("activity-window")
	arrive(25, 34)
	p.showLeaf("live-console")
	if got := eval[float64](p, "at the end", gap); got > 1 {
		t.Errorf("the console came back %.0f px from its end", got)
	}
	eval[bool](p, "scroll up", `(document.querySelector("#live-console").scrollTop = 120, true)`)
	pause(t.Context(), 200*time.Millisecond)
	p.showLeaf("activity-window")
	eval[bool](p, "a browser that forgets", `(document.querySelector("#live-console").scrollTop = 0, true)`)
	arrive(35, 44)
	p.showLeaf("live-console")
	if got := eval[float64](p, "where it was", `document.querySelector("#live-console").scrollTop`); got != 120 {
		t.Errorf("the console came back at %.0f px, want the 120 its reader left it at", got)
	}
	p.finish(&site{port: f.port})
}

// TestControlRoomHolds: a refresh leaves alone what a visitor holds: the focus on a gateway, a browser tab or a
// person, selected words in the ledger, the scroll of a list, and the leaf of each window.
func TestControlRoomHolds(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	p := newTab(t, viewport{name: "control-holds", width: 1440, height: 900, scale: 1})
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the network", controlRoomReady, 20*time.Second)
	refreshed := func(paths ...string) {
		t.Helper()
		for _, path := range paths {
			before := f.hit(path)
			for deadline := time.Now().Add(35 * time.Second); f.hit(path) < before+2; pause(t.Context(), 100*time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%s was not read again", path)
				}
			}
		}
	}
	const held = `document.activeElement.textContent.trim() + " " + document.activeElement.getAttribute("href")`
	eval[bool](p, "a tab's button", `(document.querySelector(".bn-card a").focus(), true)`)
	eval[bool](p, "words of the ledger", `(getSelection().selectAllChildren(document.querySelector("#totals-body tr:nth-child(3) td")), document.querySelector("#load-window .sheet").scrollTop = 60, true)`)
	f.mu.Lock()
	if tab, ok := f.tabs[0].(map[string]any); ok {
		tab["calls_served"] = 15
	}
	f.mu.Unlock()
	refreshed("/api/browser-nodes", "/api/ledger", "/api/boxes")
	p.wait("the new count", `document.querySelector(".bn-card").textContent.includes("Calls: 15")`, 5*time.Second)
	if got := eval[string](p, "the focus", held); got != "Chat in Messenger /messenger?tab=tab-kitchen" {
		t.Errorf("after a refresh of the browser tabs the focus is on %q", got)
	}
	if got := eval[string](p, "the selection", `String(getSelection())`); got != "kk-macbook" {
		t.Errorf("after a refresh of the ledger %q is selected, want kk-macbook", got)
	}
	if got := eval[float64](p, "the list", `document.querySelector("#load-window .sheet").scrollTop`); got != 60 {
		t.Errorf("after a refresh the list of loads stands at %.0f px, want 60", got)
	}
	p.showLeaf("people-window")
	eval[bool](p, "a person", `(document.querySelector('#people a[href="/hero/warden"]').focus(), true)`)
	f.mu.Lock()
	f.cardOf["apr"] = maps.Clone(f.cardOf["apr"])
	f.cardOf["apr"]["owner_status"] = "online"
	f.mu.Unlock()
	p.wait("a third person", `document.querySelectorAll("#people li").length === 3`, 10*time.Second)
	if got := eval[string](p, "the focus", held); got != "warden /hero/warden" {
		t.Errorf("when somebody came the focus went to %q", got)
	}
	if !eval[bool](p, "the leaf", `document.querySelector("#people-window").checkVisibility() && !document.querySelector("#load-window").checkVisibility()`) {
		t.Error("a refresh changed the tab")
	}
	eval[bool](p, "a gateway's button", `(document.querySelector('[data-gateway-id="frankfurt"] a').focus(), true)`)
	refreshed("/api/constellation")
	if got := eval[string](p, "the focus", held); got != "Visit gateway https://frankfurt.example.org/dashboard" {
		t.Errorf("after a refresh of the gateways the focus is on %q", got)
	}
	p.finish(&site{port: f.port})
}

// TestControlRoomSays: the sign over the figures says when they are old, in amber, and the figures lose their
// lime. Gateways that never came are named as such. The count in the taskbar is the one on the page.
func TestControlRoomSays(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	f.mu.Lock()
	f.down = []string{"/api/constellation"}
	f.mu.Unlock()
	p := newTab(t, viewport{name: "control-says", width: 1920, height: 1080, scale: 1})
	p.expect("/api/constellation", 500)
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("Live", `document.querySelector("#dash-status").textContent.startsWith("Live")`, 15*time.Second)
	p.wait("the gateways that did not come", `document.querySelector("#constellation-summary").textContent === "The gateways did not load. The page keeps trying."`, 10*time.Second)
	const colour = `getComputedStyle(document.querySelector('[data-stat="calls_today"]')).color`
	lime := eval[string](p, "the colour of a figure", colour)
	if got := eval[string](p, "the count", `document.querySelector("#awake").textContent`); got != "10 computers awake" {
		t.Errorf("the taskbar says %q", got)
	}
	f.mu.Lock()
	f.down = []string{"/api/constellation", "/api/stats"}
	f.mu.Unlock()
	p.expect("/api/stats", 500)
	p.wait("old figures", `document.querySelector("#dash-status").classList.contains("error") && document.querySelector("#awake").hidden`, 10*time.Second)
	if got := eval[string](p, "the colour of a figure", colour); got == lime {
		t.Errorf("figures that may be out of date keep their colour %s", got)
	}
	if got := eval[string](p, "a figure", `document.querySelector('[data-stat="calls_today"]').textContent`); got != "2,361" {
		t.Errorf("a failed read changed a figure to %q", got)
	}
	p.snap("stale", "")
	p.finish(&site{port: f.port})
}

// TestControlRoomLongFigures: figures of twelve digits fit their tiles, on one row of them on a laptop.
func TestControlRoomLongFigures(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	f.mu.Lock()
	maps.Copy(f.statsSet, map[string]any{"tokens_all": 127498059123, "tokens_today": 1708381442, "equivalent_tokens_all": 11201520377, "calls_all": 1247562, "memory_gb_total": 15570,
		"seconds_transcribed_all": 1408498.5, "boxes_total": 1215, "browser_tabs_online": 112, "browser_tabs_all": 1402})
	f.mu.Unlock()
	for _, vp := range []viewport{
		{name: "control-figures-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "control-figures-1024", width: 1024, height: 768, scale: 1},
		{name: "control-figures-1440", width: 1440, height: 900, scale: 1},
		{name: "control-figures-1920", width: 1920, height: 1080, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the figures", controlRoomReady+` && document.querySelector('[data-stat="tokens_all"]').textContent === "127,498,059,123"`, 20*time.Second)
			if cut := eval[[]string](p, "cut figures", `[...document.querySelectorAll(".stat-value")].filter((v) => v.scrollWidth > v.clientWidth + 1 || v.scrollHeight > v.clientHeight + 1).map((v) => v.textContent)`); len(cut) > 0 {
				t.Errorf("cut: %q", cut)
			}
			for _, fault := range eval[[]string](p, "faults", pageFaults) {
				t.Error(fault)
			}
			p.snap("stats", "#stats-window")
			p.finish(&site{port: f.port})
		})
	}
}

// TestControlRoomPause: Pause motion stops what the page's scripts move as well as what its sheet does: the map
// goes to the world at once, and whoever speaks on the desk stands still.
func TestControlRoomPause(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	p := newTab(t, viewport{name: "control-pause", width: 1440, height: 900, scale: 1})
	p.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the network", controlRoomReady, 20*time.Second)
	p.click(".tray .calm")
	f.mu.Lock()
	f.banter = map[string]any{"speaker": "bear", "text": "Good evening from the desk.", "box": "apr", "turn": 7}
	f.mu.Unlock()
	p.wait("the bear speaks", `document.querySelector('[data-mascot="bear"]').dataset.speaking === "true"`, 10*time.Second)
	if n := eval[int](p, "motion", `document.getAnimations().filter((a) => a.playState === "running").length`); n != 0 {
		t.Errorf("%d animations run after a pause", n)
	}
	if got := eval[string](p, "the view after a press on Home from the world", `(() => {
		for (let i = 0; i < 9; i++) document.querySelector("#net-out").click();
		const out = document.querySelector("#net-svg").dataset.view;
		document.querySelector("#net-home").click();
		return out + " " + document.querySelector("#net-svg").dataset.view;
	})()`); got != "world gateway" {
		t.Errorf("with motion paused the map showed %q right after each press, want world gateway", got)
	}
	p.finish(&site{port: f.port})
}

// TestControlRoomCards: each card has its box's own computer, awake while the box is online, and whoever stands
// beside it.
func TestControlRoomCards(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	for _, vp := range []viewport{
		{name: "control-cards-1440", width: 1440, height: 900, scale: 1},
		{name: "control-cards-1920", width: 1920, height: 1080, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the network", controlRoomReady, 20*time.Second)
			for box, want := range map[string]string{"sev": "computer-mac", "krugpalace": "computer-pc", "athena-mac-mini": "computer-mac-asleep", "warden": "computer-station character-warden"} {
				if got := eval[string](p, box, `[...document.querySelectorAll("#box-`+box+` .card-stage img")].map((i) => i.getAttribute("src").split("/").pop().replace(".webp", "")).join(" ")`); got != want {
					t.Errorf("%s stands on its card as %q, want %q", box, got, want)
				}
			}
			p.finish(&site{port: f.port})
		})
	}
}

// TestControlRoomOneGreen: with many computers and two browser tabs that answer, each window shows one green
// button at the most (ADR 0094): Chat on the card in view.
func TestControlRoomOneGreen(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	first, ok := f.tabs[0].(map[string]any)
	if !ok {
		t.Fatal("the control room has no browser tab")
	}
	second := maps.Clone(first)
	second["id"], second["display_name"] = "tab-porch", "porch-tablet"
	f.tabs = append(f.tabs, second)
	p := newTab(t, viewport{name: "control-green-1440", width: 1440, height: 900, scale: 1})
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the cards", `document.querySelectorAll(".bn-card").length === 2 && document.querySelectorAll("#cards .card").length === 15`, 20*time.Second)
	sameParts(p, "/dashboard with two browser tabs")
	if got := eval[string](p, "the green one", `[...document.querySelectorAll("#compute-you-can-use .btn.go")].filter((b) => b.checkVisibility()).map((b) => b.textContent).join()`); got != "Chat" {
		t.Errorf("the green buttons beside the list are %q, want Chat alone", got)
	}
	p.finish(&site{port: f.port})
}

// TestControlRoomReadable: with a network in the page all of its words stand on a ground that they can be read
// on, on every floor, and on the amber sign too.
func TestControlRoomReadable(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	for _, vp := range []viewport{
		{name: "control-readable-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "control-readable-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the network", controlRoomReady, 20*time.Second)
			sameParts(p, "/dashboard with its cards")
			eval[bool](p, "stop the reads", `(window.fetch = () => new Promise(() => {}), true)`)
			look := func(what string) int {
				t.Helper()
				list := eval[[]words](p, "the words", wordsOnScreen)
				eval[bool](p, "take the letters away", `(() => { const s = new CSSStyleSheet(); s.replaceSync("* { color: transparent !important; text-shadow: none !important; }"); document.adoptedStyleSheets = [s]; return true; })()`)
				ground, err := png.Decode(bytes.NewReader(run(p, "the ground", chromedp.CaptureScreenshot())))
				if err != nil {
					t.Fatal(err)
				}
				eval[bool](p, "put them back", `(document.adoptedStyleSheets = [], true)`)
				for _, w := range list {
					if d := dim(w, ground); d > 0.1 {
						t.Errorf("%s: %s: %.0f%% of the ground behind it is under 4.5 to 1", what, w.What, 100*d)
					}
				}
				return len(list)
			}
			for _, leaf := range []string{"activity-window", "top-window", "people-window"} {
				p.showLeaf(leaf)
				eval[bool](p, "go there", `(document.getElementById("`+leaf+`").scrollIntoView({ block: "center", behavior: "instant" }), true)`)
				look(leaf)
			}
			p.wait("the amber sign", `document.querySelector("#dash-status").classList.contains("error")`, 12*time.Second)
			lines := 0
			for y := int64(0); ; y += vp.height * 3 / 4 {
				eval[bool](p, "scroll", fmt.Sprintf(`(scrollTo({ top: %d, behavior: "instant" }), true)`, y))
				p.do("what follows the scroll", chromedp.Evaluate[chromedp.Void](`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))`, chromedp.EvalAwaitPromise))
				p.wait("the pictures", `[...document.images].every((i) => { const r = i.getBoundingClientRect(); return r.bottom < 0 || r.top > innerHeight || !r.width || i.complete; })`, 10*time.Second)
				lines += look(fmt.Sprintf("at %d px", y))
				if eval[bool](p, "the end", `scrollY + innerHeight >= document.documentElement.scrollHeight - 1`) {
					break
				}
			}
			if lines < 300 {
				t.Errorf("the test saw %d lines of text", lines)
			}
		})
	}
}

// TestControlRoomByKeyboard: from the head Tab reaches the figures' windows in the order they stand, tabs take
// Enter and Space, and a list that scrolls takes the focus, so that arrows move it.
func TestControlRoomByKeyboard(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	p := newTab(t, viewport{name: "control-keys", width: 1440, height: 900, scale: 1})
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the network", controlRoomReady, 20*time.Second)
	eval[bool](p, "start at the map's window", `(document.querySelector("#network-window .tb-close").focus(), true)`)
	var got []string
	for range 11 {
		p.do("Tab", chromedp.KeyEvent(kb.Tab))
		got = append(got, eval[string](p, "the focus", `((a) => a.id || a.dataset.show || a.className || a.tagName)(document.activeElement)`))
	}
	if want := []string{"skip net-skip", "net", "net-in", "net-out", "net-home", "net-go", "tb-min", "tb-max", "tb-close", "console", "activity"}; !slices.Equal(got, want) {
		t.Errorf("Tab goes to %q, want %q", got, want)
	}
	p.do("Space", chromedp.KeyEvent(" "))
	p.do("Tab", chromedp.KeyEvent(kb.Tab))
	if got := eval[string](p, "the focus", `document.activeElement.className + " " + document.activeElement.parentElement.id`); got != "sheet sunk activity-window" {
		t.Errorf("after the tab the focus is on %q, want the list that it opened", got)
	}
	p.do("End", chromedp.KeyEvent(kb.End))
	p.wait("the list at its end", `(() => { const s = document.activeElement; return s.scrollTop > 0 && s.scrollHeight - s.scrollTop - s.clientHeight < 2; })()`, 3*time.Second)
	p.finish(&site{port: f.port})
}

// on28December are the figures that the site gave on the evening of 28 December 2026.
var on28December = map[string]any{"boxes_online": 6, "boxes_total": 15, "browser_tabs_online": 0, "browser_tabs_all": 2, "memory_gb_shared": 294, "memory_gb_total": 557,
	"gpus_shared": 8, "gpus_total": 16, "gpu_vram_gb_shared": 103, "gpu_cores_shared": 28, "keys_today": 2, "keys_all": 100, "calls_today": 1296, "calls_all": 43300,
	"tokens_today": 1732970, "tokens_all": 150651785, "equivalent_tokens_all": 11213684, "images_created_all": 156, "videos_created_all": 703, "seconds_transcribed_all": 14086.5}

// TestControlRoomOnALaptop: with the figures of 28 December 2026, and as they grow, the figures keep to one row
// on a laptop, so the map keeps the room to name each of its computers. When they need a second row after all, the
// console stays at its end.
func TestControlRoomOnALaptop(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	set := func(s map[string]any) {
		f.mu.Lock()
		maps.Copy(f.statsSet, s)
		f.mu.Unlock()
	}
	set(on28December)
	f.mu.Lock()
	for _, b := range theFifteen { // who was online that evening
		f.cardOf[b.name]["status"] = "offline"
		if slices.Contains([]string{"dread-pirate-roberts", "krugpalace", "sev", "sev-mac-mini", "treeislandai", "warden"}, b.name) {
			f.cardOf[b.name]["status"] = "online"
		}
	}
	f.tabs = nil
	f.mu.Unlock()
	p := newTab(t, viewport{name: "control-laptop", width: 1440, height: 900, scale: 1})
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the network", `document.fonts.status === "loaded" && document.querySelectorAll("#net-svg .node").length === 15 && document.querySelectorAll("#rows-body tr").length === 50 && document.querySelector('[data-stat="tokens_all"]').textContent === "150,651,785"`, 20*time.Second)
	const rows = `new Set([...document.querySelectorAll(".when")].map((w) => Math.round(w.getBoundingClientRect().top))).size`
	const unnamed = `[...document.querySelectorAll("#net-svg .node")].filter((n) => /none|cut/.test(n.dataset.label)).map((n) => n.dataset.box)`
	pause(t.Context(), 300*time.Millisecond)
	if got := eval[int](p, "rows", rows); got != 1 {
		t.Errorf("the figures of 28 December take %d rows, want 1", got)
	}
	if got := eval[[]string](p, "computers", unnamed); len(got) > 0 {
		t.Errorf("the map has no room for the names of %q", got)
	}
	p.snap("first", "")
	set(map[string]any{"calls_all": 143300, "tokens_today": 11732970, "tokens_all": 1150651785})
	p.wait("more", `document.querySelector('[data-stat="tokens_all"]').textContent === "1,150,651,785"`, 10*time.Second)
	if got := eval[int](p, "rows", rows); got != 1 {
		t.Errorf("when the figures have grown they take %d rows, want 1", got)
	}
	set(map[string]any{"tokens_all": 127498059123, "tokens_today": 1708381442, "equivalent_tokens_all": 11201520377, "calls_all": 1247562, "memory_gb_total": 15570})
	p.wait("a second row", rows+` === 2`, 10*time.Second)
	pause(t.Context(), 300*time.Millisecond)
	if got := eval[float64](p, "the console", `(() => { const c = document.querySelector("#live-console"); return c.scrollHeight - c.scrollTop - c.clientHeight; })()`); got > 1 {
		t.Errorf("when the figures took a second row the console was left %.0f px from its end", got)
	}
	for _, w := range []int64{1310, 1366, 1440, 1536, 1920} {
		p.do("a width", chromedp.EmulateViewport(w, 900))
		if got := eval[[]string](p, "titles", `[...document.querySelectorAll(".consoles .titlebar")].filter((b) => b.querySelector("h2").getClientRects().length && b.querySelector("h2").offsetHeight > 1.6 * parseFloat(getComputedStyle(b.querySelector("h2")).fontSize)).map((b) => b.textContent.trim())`); len(got) > 0 {
			t.Errorf("at %d px the titles %q take a second line", w, got)
		}
	}
	p.finish(&site{port: f.port})
}

// TestControlRoomHardware: a card names the GPU that its computer has beside its processor, once, and leaves out
// what nvidia-smi said in place of one. What strangers type cannot turn round the words and figures beside it.
func TestControlRoomHardware(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	const turned = "\u202eabc"
	f.mu.Lock()
	for box, hw := range map[string]map[string]any{
		"krugpalace": {"chip": "13th Gen Intel(R) Core(TM) i7-13700", "gpu": "NVIDIA GeForce RTX 3090 (24 GB)", "memory_gb": 31, "os": "Linux"},
		"sev":        {"chip": "Apple M4 Pro", "gpu": "Apple M4 Pro", "memory_gb": 48, "gpu_cores": 20, "os": "macOS"},
		"apr":        {"chip": "AMD Ryzen 7", "gpu": "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver", "memory_gb": 32, "os": "Linux"},
		"warden":     {"chip": turned, "gpu": turned, "memory_gb": 64, "os": turned},
	} {
		f.cardOf[box]["hardware"] = hw
	}
	f.cardOf["warden"]["engine"] = map[string]any{"name": turned, "version": "1.4"}
	f.cardOf["warden"]["models"] = []any{map[string]any{"name": turned, "parameters": turned, "context_length": 32768, "context_label": "served"}}
	f.tabs = []any{map[string]any{"id": "tab-kitchen", "display_name": turned, "vouched_by": []any{"kk-m2"}, "trust_label": turned, "model": turned, "engine": turned, "calls_served": 14, "tokens_served": 3918}}
	f.mu.Unlock()
	p := newTab(t, viewport{name: "control-hardware", width: 1440, height: 900, scale: 1})
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the network", controlRoomReady, 20*time.Second)
	for box, want := range map[string]string{
		"krugpalace": "NVIDIA GeForce RTX 3090 (24 GB), 13th Gen Intel(R) Core(TM) i7-13700, 31 GB memory, Linux",
		"sev":        "Apple M4 Pro, 48 GB memory, 20 GPU cores, macOS",
		"apr":        "AMD Ryzen 7, 32 GB memory, Linux",
	} {
		if got := eval[string](p, box, `document.querySelector('#box-`+box+` [data-f="hardware"]').textContent`); got != want {
			t.Errorf("the hardware of %s reads %q, want %q", box, got, want)
		}
	}
	// Each typed text stands alone in an element that keeps its direction to itself.
	if got := eval[[]string](p, "loose words", `[...document.querySelectorAll("#box-warden .facts, .bn-card")].flatMap((part) => {
		const walk = document.createTreeWalker(part, NodeFilter.SHOW_TEXT), loose = [];
		while (walk.nextNode()) {
			const text = walk.currentNode.data, at = walk.currentNode.parentElement;
			if (text.includes("\u202e") && (at.textContent !== "\u202eabc" || getComputedStyle(at).unicodeBidi !== "isolate")) loose.push(at.textContent);
		}
		return loose;
	})`); len(got) > 0 {
		t.Errorf("a typed text can turn its neighbours round: %q", got)
	}
	p.finish(&site{port: f.port})
}

// TestControlRoomChoices: lime marks a box that answers now. The Chat of a box that is offline keeps its link and
// is grey, and so are the buttons that lead nowhere without a key or away to another gateway.
func TestControlRoomChoices(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	p := newTab(t, viewport{name: "control-choices", width: 1440, height: 900, scale: 1})
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the network", controlRoomReady, 20*time.Second)
	if got := eval[[]string](p, "lime buttons", `[...document.querySelectorAll("#cards .btn.go, #constellation-list .btn.go")].map((b) => (b.closest(".card") || b).id + " " + b.textContent)`); len(got) != 10 || !slices.Contains(got, "box-sev Chat") {
		t.Errorf("the lime buttons are %q, want the Chat of each of the 10 boxes online", got)
	}
	if got := eval[int](p, "ways to chat", `document.querySelectorAll('#cards a[data-f="chat"][href]').length`); got != 15 {
		t.Errorf("%d of 15 cards lead to their messenger", got)
	}
	p.finish(&site{port: f.port})
}

// TestControlRoomEmpty: a gateway that begins, as Frankfurt did, shows computers asleep where boxes and browser
// tabs will stand, each with the words that say what wakes them.
func TestControlRoomEmpty(t *testing.T) {
	skipWithoutBrowser(t)
	f := startFakeAPI(t)
	for _, vp := range []viewport{
		{name: "control-empty-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "control-empty-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the empty shelf", `document.querySelector("#cards-empty").checkVisibility()`, 15*time.Second)
			for id, words := range map[string]string{
				"cards-empty":   "A card appears here when somebody shares a computer.",
				"dash-bn-empty": "A shared tab appears here while somebody keeps BrowserNode.exe open.",
			} {
				eval[bool](p, "go there", `(document.getElementById("`+id+`").scrollIntoView({ block: "center", behavior: "instant" }), true)`)
				p.wait("a computer asleep in "+id, `(() => { const i = document.querySelector("#`+id+` img"); return !!i && i.src.includes("asleep") && i.complete && i.naturalWidth > 0; })()`, 10*time.Second)
				if got := eval[string](p, id, `document.getElementById("`+id+`").innerText.trim()`); got != words {
					t.Errorf("#%s says %q, want %q", id, got, words)
				}
				p.snap(id, "#"+id)
			}
			for _, fault := range eval[[]string](p, "faults", pageFaults) {
				t.Error(fault)
			}
			p.finish(&site{port: f.port})
		})
	}
}

// TestControlRoomPeopleWords: People online keeps the words that its list gave, for as long as nobody shares.
func TestControlRoomPeopleWords(t *testing.T) {
	skipWithoutBrowser(t)
	f := startFakeAPI(t)
	p := newTab(t, viewport{name: "control-people", width: 1440, height: 900, scale: 1})
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	const words = `document.querySelector("#people-empty").textContent`
	p.wait("the list", words+`.startsWith("The list is empty right now.")`, 15*time.Second)
	eval[bool](p, "write down what else it says", `(window.said = [], new MutationObserver(() => window.said.push(`+words+`)).observe(document.querySelector("#people-empty"), { childList: true, characterData: true, subtree: true }), true)`)
	pause(t.Context(), 3*time.Second) // the page looks at its figures once a second
	if got := eval[[]string](p, "what else it said", `window.said`); len(got) > 0 {
		t.Errorf("People online changes its words: %q", got)
	}
}

// TestControlRoomWithoutScripts: with scripts off the page says why it has no figures, and its sign is no empty box.
func TestControlRoomWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	p := newTab(t, viewport{name: "control-no-scripts", width: 1440, height: 900, scale: 1})
	scriptsOff(p)
	p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
	p.wait("the page", `document.readyState === "complete"`, 10*time.Second)
	if got := eval[string](p, "the signs", `[...document.querySelectorAll(".control .lintel .led")].filter((s) => s.checkVisibility()).map((s) => s.textContent.trim()).join("|")`); got != "The live figures need JavaScript." {
		t.Errorf("the signs over the figures say %q", got)
	}
	p.finish(&site{port: f.port})
}

// TestControlRoomLedgerWhole: Ledger in the taskbar brings the whole window in sight on a laptop, down to the time
// of its last read.
func TestControlRoomLedgerWhole(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	for _, vp := range []viewport{
		{name: "control-ledger-1440", width: 1440, height: 900, scale: 1},
		{name: "control-ledger-1920", width: 1920, height: 1080, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the network", controlRoomReady, 20*time.Second)
			p.click(`nav.task [data-window="usage-ledger"]`)
			p.wait("the ledger", `document.querySelector("#usage-ledger").getBoundingClientRect().top < 100`, 10*time.Second)
			if got := eval[float64](p, "its foot", `document.querySelector("#ledger-updated").getBoundingClientRect().bottom - document.querySelector("nav.task").getBoundingClientRect().top`); got > 0 {
				t.Errorf("the ledger's last line runs %.0f px under the taskbar", got)
			}
			p.snap("ledger", "")
			p.finish(&site{port: f.port})
		})
	}
}

// TestControlRoomWindowsAway: a window that somebody closes takes nothing with it: the map, the console and the lists
// keep most of their height. One that is rolled up is its title bar, as on every page, and no empty box.
func TestControlRoomWindowsAway(t *testing.T) {
	skipWithoutBrowser(t)
	f := startControlRoom(t)
	for _, vp := range []viewport{{name: "away-1440", width: 1440, height: 900, scale: 1}, {name: "away-1920", width: 1920, height: 1080, scale: 1}} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.do("open the dashboard", chromedp.Navigate(f.origin()+"/dashboard"))
			p.wait("the control room", controlRoomReady, 20*time.Second)
			for _, bad := range eval[[]string](p, "windows put away one by one", `(() => {
				const out = [], all = [...document.querySelectorAll("main .window")], high = (w) => Math.round(w.getBoundingClientRect().height);
				const press = (w, kind) => w.querySelector(":scope > .titlebar .tb-" + kind).click();
				for (const w of all) {
					const before = new Map(all.map((o) => [o, high(o)]));
					press(w, "min");
					const bar = w.querySelector(":scope > .titlebar").getBoundingClientRect().height;
					if (high(w) > bar + 12) out.push(w.id + " rolled up is " + high(w) + " px high, and its bar " + Math.round(bar));
					press(w, "min");
					press(w, "close");
					for (const o of all) if (o !== w && high(o) < before.get(o) * 0.6) out.push(o.id + " shrinks from " + before.get(o) + " to " + high(o) + " px when " + w.id + " closes");
					w.dispatchEvent(new CustomEvent("ct-window", { detail: "open" }));
					if (high(w) !== before.get(w)) out.push(w.id + " comes back " + high(w) + " px high, and was " + before.get(w));
				}
				return out; })()`) {
				t.Errorf("%s: %s", vp.name, bad)
			}
		})
	}
}
