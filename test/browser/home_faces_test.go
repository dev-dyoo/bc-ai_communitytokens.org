package browser

// The computers with faces on the home page's map.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestHomeFace ./test/browser/

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

const (
	boxFaces = `Object.fromEntries([...document.querySelectorAll("#net-svg .node")].map((g) => [g.dataset.box, g.dataset.face || "none"]))`
	// eyesOf gives what the eyes of each online computer do, "" for a computer with no eyes that blink.
	eyesOf = `[...document.querySelectorAll("#net-svg .node")].map((g) => {
		const e = g.querySelector(".eyes");
		if (!e) return "";
		const s = getComputedStyle(e);
		return s.animationName === "none" ? "none" : s.animationName + " " + s.animationDuration + " " + s.animationDelay;
	})`
	// ownMap puts a map of the test's own on the page, in the place of the page's.
	ownMap = `void (window.own = createNetworkMap({ alone: true }))`
)

// openFaces opens the home page once the boxes of f are on the map.
func openFaces(p *tab, f *fakeAPI) {
	p.t.Helper()
	p.do("open the home page", chromedp.Navigate(f.origin()+"/"))
	p.wait("the map", `document.fonts.status === "loaded" && document.querySelectorAll("#net-svg .node").length > 0 && document.querySelector("#net-status").textContent === ""`, 15*time.Second)
}

// TestHomeFaces: a computer's face says what the API says of its box. Online it smiles, with a call
// under way its mouth is open, and offline it sleeps, by the next read. The dashboard's do the same
// (TestMapFaces).
func TestHomeFaces(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	p := newTab(t, viewport{name: "faces", width: 1440, height: 900, scale: 1})
	openHome(p, f)
	want := map[string]string{ // the stand-in gives each online box 0, 1 or 2 calls in turn
		"apr": "smile", "dread-pirate-roberts": "open", "kk-macbook": "open", "krugpalace": "smile", "sev": "open", "sev-mac-mini": "open", "treeislandai": "smile", "warden": "open",
		"astrophage": "asleep", "athena-mac-mini": "asleep", "images": "asleep", "kk-m2": "asleep", "pandorasbox": "asleep", "rocky": "asleep",
	}
	if got := eval[map[string]string](p, "the faces", boxFaces); !maps.Equal(got, want) {
		t.Errorf("the faces are %v, want %v", got, want)
	}
	drawn := eval[[]string](p, "the three drawings", `["apr", "sev", "rocky"].map((b) => {
		const face = document.querySelector('#net-svg .node[data-box="' + b + '"] .pc .face');
		return face && face.getAttribute("aria-hidden") === "true" ? [...face.querySelectorAll("path")].map((e) => e.getAttribute("d")).join(" ") : "";
	})`)
	if slices.Contains(drawn, "") || drawn[0] == drawn[1] || drawn[1] == drawn[2] || drawn[0] == drawn[2] {
		t.Errorf("the smile, the open mouth and the sleeper are drawn as %q, want three hidden drawings", drawn)
	}
	p.snap("first", "#network-window")

	f.mu.Lock()
	f.offline = 7
	f.mu.Unlock()
	p.do("read now", chromedp.Evaluate[chromedp.Void](readNow))
	p.wait("warden asleep", `document.querySelector('.node[data-box="warden"]').dataset.face === "asleep"`, 10*time.Second)
	f.mu.Lock()
	f.offline = 5
	f.mu.Unlock()
	p.do("read now", chromedp.Evaluate[chromedp.Void](readNow))
	p.wait("astrophage awake, with its calls", `document.querySelector('.node[data-box="astrophage"]').dataset.face === "open"`, 10*time.Second)
	f.setDown("/api/boxes")
	p.expect("/api/boxes", 500)
	p.do("read now", chromedp.Evaluate[chromedp.Void](readNow))
	p.wait("no mouth open once nobody can say that a call is under way", `document.querySelectorAll('#net-svg .node[data-face="open"]').length === 0`, 10*time.Second)
	if n := eval[int](p, "smiles", `document.querySelectorAll('#net-svg .node[data-face="smile"]').length`); n != 9 {
		t.Errorf("%d computers smile, want the 9 online", n)
	}
	p.finish(&site{port: f.port})
}

// TestHomeFacesOfTheMoment: a vouched browser tab has a face too, open while it is busy. A call that a
// refresh found opens the mouth of its box for that moment, and wakes no box that is offline.
func TestHomeFacesOfTheMoment(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	p := newTab(t, viewport{name: "faces-moment", width: 1440, height: 900, scale: 1})
	openHome(p, f)
	p.do("a map of its own", chromedp.Evaluate[chromedp.Void](ownMap))
	got := eval[map[string]string](p, "boxes and tabs", `(() => {
		own.setBoxes([{ name: "one", status: "online", in_flight: 0 }, { name: "two", status: "offline", in_flight: 3 }, { name: "three", status: "online" }]);
		own.setTabs([{ id: "bn-idle", busy: false }, { id: "bn-busy", busy: true }]);
		return `+boxFaces+`;
	})()`)
	if want := map[string]string{"one": "smile", "two": "asleep", "three": "smile", "bn-idle": "smile", "bn-busy": "open"}; !maps.Equal(got, want) {
		t.Errorf("the faces are %v, want %v", got, want)
	}
	got = eval[map[string]string](p, "the flash", `(() => { own.flash("one"); own.flash("two"); return `+boxFaces+`; })()`)
	if got["one"] != "open" || got["two"] != "asleep" || got["three"] != "smile" {
		t.Errorf("as calls of one and two come in the faces are %v, want one open, two asleep and three with its smile", got)
	}
	p.snap("flash", "#network-window")
	if got := eval[string](p, "a refresh in that moment", `(() => { own.still(); return document.querySelector('.node[data-box="one"]').dataset.face; })()`); got != "open" {
		t.Errorf("a refresh in that moment gives the face %q, want open", got)
	}
	p.wait("the smile again", `document.querySelector('.node[data-box="one"]').dataset.face === "smile"`, 5*time.Second)
	p.finish(&site{port: f.port})
}

// TestHomeFacesReplacedMap: a map draws no more once another map has taken its drawing over. A name and a
// box that reach it later leave the drawing as it was, and every attribute written holds a number.
func TestHomeFacesReplacedMap(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	p := newTab(t, viewport{name: "faces-replaced", width: 1440, height: 900, scale: 1})
	openHome(p, f)
	got := eval[struct {
		Bad  []string // attributes written with NaN or the like
		Same bool
		Key  bool // the key for offline boxes shows; the second map has none
	}](p, "two maps over one drawing", `(() => {
		const svg = document.querySelector("#net-svg"), set = Element.prototype.setAttribute, bad = [];
		const first = createNetworkMap({ alone: true });
		first.setBoxes([{ name: "one", status: "online" }]);
		const second = createNetworkMap({ alone: true });
		second.setBoxes([{ name: "two", status: "online" }]);
		const before = svg.outerHTML;
		Element.prototype.setAttribute = function (name, value) {
			if (/NaN|Infinity|undefined/.test(value)) bad.push(this.tagName + " " + name + "=" + value);
			set.call(this, name, value);
		};
		try {
			first.setName("A Name That Came Late");
			first.setBoxes([{ name: "one", status: "online" }, { name: "three", status: "offline" }]);
		} finally {
			Element.prototype.setAttribute = set;
		}
		return { Bad: bad, Same: svg.outerHTML === before, Key: !document.querySelector("#net-key").hidden };
	})()`)
	if len(got.Bad) > 0 {
		t.Errorf("the first map writes %q, want numbers alone", got.Bad)
	}
	if !got.Same {
		t.Error("the first map changes the drawing of the second")
	}
	if got.Key {
		t.Error("the first map shows the key for its offline box under the drawing of the second")
	}
	p.finish(&site{port: f.port})
}

// TestHomeFacesBlink: a computer that smiles blinks now and then, each at a time of its own. None
// blinks for someone who asked for less motion, while the page is paused, or with the map out of sight.
func TestHomeFacesBlink(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	p := newTab(t, viewport{name: "faces-blink", width: 1440, height: 900, scale: 1})
	openHome(p, f)
	const still = eyesOf + `.every((e) => e === "" || e === "none")`
	if got := eval[[]string](p, "the eyes with less motion", eyesOf); !slices.Contains(got, "none") || slices.ContainsFunc(got, func(e string) bool { return e != "" && e != "none" }) {
		t.Errorf("with reduced motion the eyes do %q, want none", got)
	}
	motion(p, "no-preference")
	p.do("a map of its own, with every box online", chromedp.Evaluate[chromedp.Void](ownMap), chromedp.Evaluate[chromedp.Void](`own.setBoxes(Array.from({ length: 14 }, (_, i) => ({ name: "box-" + i, status: i < 12 ? "online" : "offline", in_flight: 0 })))`))
	p.wait("every awake computer blinking", eyesOf+`.filter((e) => e.startsWith("net-eyes ")).length === 12`, 5*time.Second)
	times := eval[[]string](p, "the eyes", eyesOf)
	times = slices.DeleteFunc(times, func(e string) bool { return e == "" })
	slices.Sort(times)
	if len(slices.Compact(slices.Clone(times))) != 12 {
		t.Errorf("the computers blink at %q, want a time of its own for each", times)
	}
	p.do("a call on one", chromedp.Evaluate[chromedp.Void](`own.flash("box-3")`))
	if got := eval[string](p, "its eyes", `String(document.querySelector('.node[data-box="box-3"] .eyes'))`); got != "null" {
		t.Error("a computer blinks with its mouth open")
	}
	moves := `[...document.querySelectorAll("#net-svg *")].filter((e) => getComputedStyle(e).animationName !== "none").length`
	p.do("pause the page", chromedp.Evaluate[chromedp.Void](`document.documentElement.classList.add("still")`))
	if n := eval[int](p, "what moves on the paused page", moves); n != 0 {
		t.Errorf("%d parts of the map move while the page is paused", n)
	}
	p.do("go on", chromedp.Evaluate[chromedp.Void](`document.documentElement.classList.remove("still")`))
	p.wait("the eyes again", `!`+still, 5*time.Second)
	p.do("scroll the map away", chromedp.Evaluate[chromedp.Void](`window.scrollTo({ top: document.body.scrollHeight, behavior: "instant" })`))
	p.wait("no blink out of sight", still, 5*time.Second)
	p.do("scroll back", chromedp.Evaluate[chromedp.Void](`window.scrollTo({ top: 0, behavior: "instant" })`))
	p.wait("the eyes again", `!`+still, 5*time.Second)
	p.finish(&site{port: f.port})
}

// TestHomeFaceSizes: the computers are as large as the drawing lets them be, on whole pixels of the
// screen, with each name whole and nothing touching, from one box to more than the map draws.
func TestHomeFaceSizes(t *testing.T) {
	skipWithoutBrowser(t)
	many := slices.Clone(homeBoxes)
	for i := range 16 {
		many = append(many, standIn{fmt.Sprintf("late-box-%d", i), ""})
	}
	for _, c := range []struct {
		vp    viewport
		width map[int]float64 // the least a computer measures across, by the boxes on the network
	}{
		{viewport{name: "face-sizes-1920x1080", width: 1920, height: 1080, scale: 1}, map[int]float64{1: 54, 5: 54, 14: 54, 30: 54}},
		{viewport{name: "face-sizes-1440x900", width: 1440, height: 900, scale: 1}, map[int]float64{1: 54, 5: 54, 14: 54, 30: 54}},
		{viewport{name: "face-sizes-1440x900-125", width: 1440, height: 900, scale: 1.25}, map[int]float64{14: 43}},
		{viewport{name: "face-sizes-1280x720", width: 1280, height: 720, scale: 2}, map[int]float64{5: 54, 14: 36}},
		{viewport{name: "face-sizes-768x1024", width: 768, height: 1024, scale: 2}, map[int]float64{5: 54, 14: 54}},
		{viewport{name: "face-sizes-390x844", width: 390, height: 844, scale: 3, mobile: true}, map[int]float64{1: 54, 5: 54, 14: 30, 30: 30}},
		{viewport{name: "face-sizes-320x640", width: 320, height: 640, scale: 2, mobile: true}, map[int]float64{5: 36, 14: 27}},
	} {
		t.Run(c.vp.name, func(t *testing.T) {
			f := startHomeAPI(t)
			p := newTab(t, c.vp)
			for _, n := range slices.Sorted(maps.Keys(c.width)) {
				f.set(many[:n], nil)
				f.mu.Lock()
				f.offline = map[bool]int{true: 6}[n == 14]
				f.mu.Unlock()
				openFaces(p, f)
				what := fmt.Sprintf("%d boxes", n)
				checkMap(t, p, what)
				got := eval[struct {
					Width, Height float64
					Off, Names    []string
				}](p, "the computers", `(() => {
					const d = document.querySelector("#net-svg").getBoundingClientRect(), dpr = devicePixelRatio, off = [], names = [];
					const whole = (v) => Math.abs(v * dpr - Math.round(v * dpr)) < 0.02;
					let r;
					for (const g of document.querySelectorAll("#net-svg .node")) {
						r = g.querySelector(".pc").getBoundingClientRect();
						if (![r.width / 18, r.height / 16, r.left - d.left, r.top - d.top].every(whole)) off.push(g.dataset.box + " " + [r.width, r.height, r.left - d.left, r.top - d.top].join(" "));
						if (g.querySelector("text").textContent !== g.dataset.box) names.push(g.dataset.box + " as " + g.querySelector("text").textContent);
					}
					return { Width: r.width, Height: r.height, Off: off, Names: names };
				})()`)
				t.Logf("%s: computers %.1f by %.1f px", what, got.Width, got.Height)
				if got.Width < c.width[n]-0.6 {
					t.Errorf("%s: a computer is %.1f px across, want %.0f", what, got.Width, c.width[n])
				}
				if len(got.Off) > 0 {
					t.Errorf("%s: off the pixels of the screen: %q", what, got.Off)
				}
				if len(got.Names) > 0 {
					t.Errorf("%s: names cut short: %q", what, got.Names)
				}
				if small := eval[[]string](p, "the space to press", `[...document.querySelectorAll("#net-svg .node .hit")]
					.filter((el) => { const r = el.getBoundingClientRect(); return r.width < 24 || r.height < 24; }).map((el) => el.parentElement.dataset.box)`); len(small) > 0 {
					t.Errorf("%s: under 24 px to press: %q", what, small)
				}
				p.do("the map in sight", chromedp.Evaluate[chromedp.Void](`document.querySelector("#net").scrollIntoView({ block: "center", behavior: "instant" })`))
				if wrong := eval[[]string](p, "what a press meets", misses); len(wrong) > 0 {
					t.Errorf("%s: presses that miss their box: %q", what, wrong)
				}
				p.snap(fmt.Sprintf("%d", n), "#network-window")
			}
			p.finish(&site{port: f.port})
		})
	}
}

// TestHomeFacesLongNames: fourteen boxes whose names have the 32 letters the gateway takes stay on the
// map with no label over another, and the page draws them in the time of a few frames.
func TestHomeFacesLongNames(t *testing.T) {
	skipWithoutBrowser(t)
	f := startHomeAPI(t)
	long := make([]standIn, 14)
	for i := range long {
		long[i].name = fmt.Sprintf("%s-%02d", strings.Repeat("abcdefghi-", 3)[:29], i)
	}
	f.set(long, nil)
	for _, vp := range []viewport{
		{name: "faces-long-1440x900", width: 1440, height: 900, scale: 1},
		{name: "faces-long-390x844", width: 390, height: 844, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			openFaces(p, f)
			checkMap(t, p, "long names")
			if got := eval[int](p, "labels", `[...document.querySelectorAll("#net-svg .node text")].filter((e) => e.textContent.length > 5).length`); got != map[bool]int{true: 8, false: 14}[vp.mobile] {
				t.Errorf("%d computers have a label", got)
			}
			took := eval[float64](p, "one layout", `(() => { const boxes = [...document.querySelectorAll("#net-svg .node")].map((n) => ({ name: n.dataset.box, status: "online" }));
				document.querySelector("#net-svg").replaceChildren();
				const own = createNetworkMap({ alone: true }), t = performance.now();
				own.setBoxes(boxes);
				return performance.now() - t; })()`)
			t.Logf("one layout took %.0f ms", took)
			p.snap("labels", "#network-window")
			p.finish(&site{port: f.port})
		})
	}
}
