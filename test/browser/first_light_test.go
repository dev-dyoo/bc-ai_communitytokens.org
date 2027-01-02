package browser

// First Light, the small page of apps/first-light/, in headless Chrome. A plain file server stands in for
// CloudFront and sends the policy that hosting/template.mjs gives it, so a script or a style that the policy
// refuses fails here first. The page has no handle for tests: this file moves the browser's own clock ahead.
// Chrome draws with its software driver, so that a computer without a graphics card runs the same test.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestFirstLight ./test/browser/

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// lightClock lets a test move the page's clock on by so many milliseconds.
const lightClock = `(() => {
	let ahead = 0; const now = performance.now.bind(performance), frame = requestAnimationFrame.bind(window);
	performance.now = () => now() + ahead;
	window.requestAnimationFrame = (f) => frame((t) => f(t + ahead));
	window.__ahead = (ms) => { ahead += ms; return true; };
})();`

// firstLight opens the page at that size. motion is the visitor's setting, and before runs ahead of the page's scripts.
func firstLight(t *testing.T, vp viewport, motion, before string) (*tab, *site) {
	t.Helper()
	const app = "../../apps/first-light/"
	tpl, err := os.ReadFile(app + "hosting/template.mjs")
	if err != nil {
		t.Fatal(err)
	}
	policy := regexp.MustCompile(`"(default-src 'none'[^"]*)"`).FindSubmatch(tpl)
	if policy == nil {
		t.Fatal("hosting/template.mjs holds no policy")
	}
	files := http.FileServer(http.Dir(app + "web"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", string(policy[1]))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	addr, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", srv.Listener.Addr())
	}
	s := &site{origin: "http://" + domain + ":" + strconv.Itoa(addr.Port), port: addr.Port}
	p := newTab(t, vp, chromedp.Flag("use-angle", "swiftshader"), chromedp.Flag("enable-unsafe-swiftshader", true))
	p.do("the visitor's setting and the clock", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if err := setMotion(ctx, tg, motion); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: lightClock + before})
		return err
	}))
	p.do("open", chromedp.Navigate(s.origin+"/"))
	return p, s
}

// look is the screen as it stands.
func (p *tab) look() image.Image {
	p.t.Helper()
	m, err := png.Decode(bytes.NewReader(run(p, "the screen", chromedp.CaptureScreenshot())))
	if err != nil {
		p.t.Fatal(err)
	}
	return m
}

// drawn fails unless the upper two thirds of the screen show a picture: many colours, and some of it bright.
func (p *tab) drawn(what string, m image.Image) {
	p.t.Helper()
	seen, bright, all := map[[3]uint32]bool{}, 0, 0
	b := m.Bounds()
	for y := b.Min.Y; y < b.Max.Y*2/3; y += 3 {
		for x := b.Min.X; x < b.Max.X; x += 3 {
			r, g, bl, _ := m.At(x, y).RGBA()
			seen[[3]uint32{r >> 8, g >> 8, bl >> 8}] = true
			all++
			if r+g+bl > 3*0x6000 {
				bright++
			}
		}
	}
	if len(seen) < 40 || bright*200 < all {
		p.t.Errorf("%s: %d colours and %d of %d dots bright, want a picture", what, len(seen), bright, all)
	}
}

func different(a, b image.Image) int {
	n := 0
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y += 4 {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x += 4 {
			if a.At(x, y) != b.At(x, y) {
				n++
			}
		}
	}
	return n
}

// shown is whether the element with that id is on the screen.
func shown(id string) string { return `document.getElementById("` + id + `").checkVisibility()` }

func TestFirstLight(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []viewport{
		{name: "first-light-wide", width: 1280, height: 720, scale: 1},
		{name: "first-light-phone", width: 390, height: 844, scale: 2, mobile: true},
		{name: "first-light-small", width: 360, height: 640, scale: 2, mobile: true},
		{name: "first-light-side", width: 844, height: 390, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { firstLightPlays(t, vp) })
	}
	t.Run("stills", firstLightStills)
	t.Run("silent clock", firstLightSilentClock)
	t.Run("lost picture", firstLightLost)
	t.Run("without WebGL 2", firstLightWithout)
}

func firstLightPlays(t *testing.T, vp viewport) {
	p, s := firstLight(t, vp, "no-preference", "")
	settles(p, "the start", shown("start"))
	if eval[bool](p, "the offer of stills", shown("stills")) {
		t.Error("the start offers stills to a visitor who asked for no less motion")
	}
	p.fits("start")
	p.drawn("the start", p.look())
	p.snap("start", "")
	p.click("#quiet")
	settles(p, "the piece on its way", "!"+shown("start"))
	for _, at := range []struct {
		name  string
		ahead int // milliseconds from the moment before
		words string
	}{
		{"letters", 18_000, "“A soft stretch, like a slow sunrise.” Tara the Space Red Panda Written by the AI model inkling-2-mini on the community computer sev."},
		{"thanks", 32_000, "Thank you to the computers that answered runeweave-ai, treeislandai, krugpalace, wall-e, sev"},
	} {
		eval[bool](p, "the clock", "window.__ahead("+strconv.Itoa(at.ahead)+")")
		pause(t.Context(), 1200*time.Millisecond)
		if got := eval[string](p, "the words", `document.getElementById("words").innerText.replace(/\s+/g, " ").trim()`); got != at.words {
			t.Errorf("%s: the page says %q, want %q", at.name, got, at.words)
		}
		if light := eval[string](p, "the light of the words", `getComputedStyle(document.getElementById("words")).opacity`); light != "1" {
			t.Errorf("%s: the words have %s of their light", at.name, light)
		}
		p.fits("words")
		p.drawn(at.name, p.look())
		p.snap(at.name, "")
	}
	eval[bool](p, "the clock", "window.__ahead(20000)")
	settles(p, "the end", shown("end"))
	if got := p.text("#pace"); !regexp.MustCompile(`^This device drew \d+ pictures? a second\. \d+ of \d+ came late\.$`).MatchString(got) {
		t.Errorf("the end says %q of the pictures", got)
	}
	if !eval[bool](p, "where the keyboard stands", `document.activeElement.id === "again"`) {
		t.Error("Play again has no focus")
	}
	p.fits("end")
	p.snap("end", "")
	p.click("#again")
	settles(p, "the piece again", "!"+shown("end"))
	p.do("leave with Escape", chromedp.KeyEvent("\u001b"))
	settles(p, "the start again", shown("start"))
	p.finish(s)
}

// fits fails when a part of the page reaches over an edge of the screen.
func (p *tab) fits(id string) {
	p.t.Helper()
	if over := eval[string](p, "the edges of "+id, `(() => {
		const out = [];
		for (const e of [document.getElementById("`+id+`"), ...document.querySelectorAll("#`+id+` *")]) {
			if (!e.checkVisibility() || e.className === "unseen") continue;
			const r = e.getBoundingClientRect();
			if (r.width && (r.left < 0 || r.top < 0 || r.right > innerWidth + 0.5 || r.bottom > innerHeight + 0.5)) out.push(e.tagName + "#" + e.id + " " + [r.left, r.top, r.right, r.bottom].map(Math.round));
		}
		return out.join("; "); })()`); over != "" {
		p.t.Errorf("%s reaches over the edge: %s", id, over)
	}
}

func firstLightStills(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-still", width: 390, height: 844, scale: 1, mobile: true}, "reduce", "")
	settles(p, "the start", shown("start"))
	if got := eval[string](p, "the first button", `[...document.querySelectorAll("#start button")].find((b) => b.checkVisibility()).textContent`); got != "See it as still pictures" {
		t.Errorf("the first button is %q", got)
	}
	if !eval[bool](p, "the warning", shown("calm")) || !eval[bool](p, "the other two", shown("loud")+" && "+shown("quiet")) {
		t.Error("the start lacks its warning or a play button")
	}
	p.fits("start")
	p.snap("start", "")
	p.click("#stills")
	var before image.Image
	for i := 1; i <= 4; i++ {
		n := strconv.Itoa(i)
		settles(p, "still "+n, `document.getElementById("count").textContent === "`+n+` of 4"`)
		pause(t.Context(), 300*time.Millisecond)
		m := p.look()
		p.drawn("still "+n, m)
		p.fits("steps")
		p.snap("still-"+n, "")
		if before != nil && different(before, m) < 1000 {
			t.Errorf("still %d is much the same as the one before it", i)
		}
		pause(t.Context(), 300*time.Millisecond)
		if moved := different(m, p.look()); moved > 0 {
			t.Errorf("still %d moves: %d dots changed", i, moved)
		}
		before = m
		if i < 4 {
			p.click("#next")
		}
	}
	p.click("#back")
	settles(p, "the still before", `document.getElementById("count").textContent === "3 of 4"`)
	p.click("#next")
	p.click("#next")
	settles(p, "the end", shown("end"))
	if got := eval[string](p, "the count", `document.getElementById("pace").innerText`); got != "" {
		t.Errorf("the end counts pictures after the stills: %q", got)
	}
	p.click("#again")
	settles(p, "the start again", shown("start"))
	p.finish(s)
}

// firstLightSilentClock: on a phone that holds the sound back, the clock of the sound stands still. The piece goes on without it.
func firstLightSilentClock(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-silent", width: 640, height: 360, scale: 1}, "no-preference",
		`Object.defineProperty(BaseAudioContext.prototype, "currentTime", { get: () => 0 });`)
	settles(p, "the start", shown("start"))
	p.click("#loud")
	pause(t.Context(), 2500*time.Millisecond)
	eval[bool](p, "the clock", "window.__ahead(70000)")
	settles(p, "the end", shown("end"))
	p.finish(s)
}

func firstLightLost(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-lost", width: 640, height: 360, scale: 1}, "no-preference", "")
	settles(p, "the start", shown("start"))
	p.click("#quiet")
	pause(t.Context(), 300*time.Millisecond)
	eval[bool](p, "lose the picture", `(document.getElementById("c").getContext("webgl2").getExtension("WEBGL_lose_context").loseContext(), true)`)
	p.trouble()
	if !eval[bool](p, "a way to try again", shown("retry")) {
		t.Error("a lost picture leaves no way to try again")
	}
	p.finish(s)
}

func firstLightWithout(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-without", width: 390, height: 844, scale: 1, mobile: true}, "no-preference",
		`HTMLCanvasElement.prototype.getContext = ((old) => function (kind, ...more) { return kind === "webgl2" ? null : old.call(this, kind, ...more); })(HTMLCanvasElement.prototype.getContext);`)
	p.trouble()
	p.finish(s)
}

// trouble waits for the sentence, the still picture behind it and the way to our site.
func (p *tab) trouble() {
	p.t.Helper()
	settles(p, "the sentence", shown("trouble"))
	settles(p, "the still picture", `(() => { const i = document.getElementById("still"); return i.checkVisibility() && i.complete && i.naturalWidth > 0; })()`)
	if got := p.text("#trouble p"); got != "This device could not start the 3D picture (WebGL 2)." {
		p.t.Errorf("the page says %q", got)
	}
	if !eval[bool](p, "the link", `document.querySelector('#trouble a[href^="https://communitytokens.org/"]').checkVisibility()`) {
		p.t.Error("the sentence comes without the link to our site")
	}
	for _, id := range []string{"start", "end", "words", "note", "steps"} {
		if eval[bool](p, id, shown(id)) {
			p.t.Errorf("%s is still on the screen", id)
		}
	}
	p.fits("trouble")
	p.snap("trouble", "")
}
