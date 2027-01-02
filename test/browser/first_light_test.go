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
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// lightClock lets a test stop the page's clock and move it on by so many milliseconds, so that a busy computer shows
// the same moments as a fast one.
const lightClock = `(() => {
	let ahead = 0, held = null; const now = performance.now.bind(performance), frame = requestAnimationFrame.bind(window);
	performance.now = () => (held ?? now()) + ahead;
	window.requestAnimationFrame = (f) => frame((t) => f((held ?? t) + ahead));
	window.__ahead = (ms) => { ahead += ms; return true; };
	window.__hold = () => { held = now(); return true; };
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
	const boxName = "/name-of-the-box.webp"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", string(policy[1]))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == boxName { // for firstLightName alone
			http.ServeFile(w, r, "../../web/img/showcase/first-light-logo.webp")
			return
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	addr, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", srv.Listener.Addr())
	}
	s := &site{origin: "http://" + domain + ":" + strconv.Itoa(addr.Port), port: addr.Port}
	p := lightTab(t, vp, motion, before)
	p.do("open", chromedp.Navigate(s.origin+"/"))
	return p, s
}

// lightTab is a tab that draws without a graphics card, with the visitor's setting and a clock to move.
func lightTab(t *testing.T, vp viewport, motion, before string) *tab {
	t.Helper()
	p := newTab(t, vp, chromedp.Flag("use-angle", "swiftshader"), chromedp.Flag("enable-unsafe-swiftshader", true))
	p.do("the visitor's setting and the clock", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if err := setMotion(ctx, tg, motion); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: lightClock + before})
		return err
	}))
	return p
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

// letters are the cubes that spell the line: how many lines they make, and the edges of them all in parts of the screen.
type letters struct {
	lines                    int
	top, bottom, left, right float64
}

// spelled finds the letters by their colour, which the sky, the towns and the stars lack.
func spelled(m image.Image) letters {
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	cream := func(x, y int) bool {
		r, g, bl, _ := m.At(b.Min.X+x, b.Min.Y+y).RGBA()
		return r>>8 > 0xd8 && g>>8 > 0xd0 && bl>>8 > 0x98
	}
	rows, columns := make([]int, h), make([]int, w)
	for y := range h {
		for x := range w {
			if cream(x, y) {
				rows[y]++
				columns[x]++
			}
		}
	}
	got := letters{top: 1, left: 1}
	for y, widest := 0, 0; y < h; y++ {
		if rows[y]*50 < w { // a star is far smaller
			widest = 0
			continue
		}
		if widest*10 < w && rows[y]*10 >= w { // the foot of a comma is no line of its own
			got.lines++
		}
		widest = max(widest, rows[y])
		got.top, got.bottom = min(got.top, float64(y)/float64(h)), float64(y+1)/float64(h)
	}
	for x := range w {
		if columns[x]*100 >= h {
			got.left, got.right = min(got.left, float64(x)/float64(w)), float64(x+1)/float64(w)
		}
	}
	return got
}

// spells fails unless the cubes spell the whole line in so many rows, clear of every edge and of the caption below.
func (p *tab) spells(what string, lines int) {
	p.t.Helper()
	floor := eval[float64](p, "where the caption begins", `document.getElementById("who").getBoundingClientRect().top / innerHeight`)
	eval[bool](p, "put the caption and the buttons away", `((window.__steps = document.getElementById("steps").hidden), document.getElementById("words").hidden = document.getElementById("steps").hidden = true)`)
	got := spelled(p.look())
	eval[bool](p, "bring them back", `((document.getElementById("steps").hidden = window.__steps), !(document.getElementById("words").hidden = false))`)
	if got.lines != lines || got.top < 0.05 || got.left < 0.01 || got.right > 0.99 || got.bottom > floor {
		p.t.Errorf("%s: the letters are %+v, want %d lines clear of the edges and above %.3f, where the caption begins", what, got, lines, floor)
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
	for _, vp := range []viewport{ // windows that are about as high as they are wide
		{name: "first-light-square-a", width: 1024, height: 900, scale: 1},
		{name: "first-light-square-b", width: 960, height: 940, scale: 1},
		{name: "first-light-square-c", width: 1000, height: 1000, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) { firstLightSquare(t, vp) })
	}
	for _, vp := range []viewport{
		{name: "first-light-low-a", width: 568, height: 320, scale: 2, mobile: true},
		{name: "first-light-low-b", width: 640, height: 360, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) { firstLightLow(t, vp) })
	}
	t.Run("last look", firstLightLastLook)
	t.Run("name", firstLightName)
	t.Run("turned", firstLightTurned)
	t.Run("away", firstLightAway)
	t.Run("music", firstLightMusic)
	t.Run("one file", firstLightOneFile)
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
	p.begin()
	for _, at := range []struct {
		name  string
		ahead int // milliseconds from the moment before
		words string
	}{
		{"letters", 19_000, "“A soft stretch, like a slow sunrise.” Tara the Space Red Panda Written by the AI model inkling-2-mini on the community computer sev."},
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
		if at.name == "letters" {
			p.spells(at.name, map[bool]int{true: 3, false: 5}[vp.width > vp.height])
		}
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
	p.keyboardOn("loud", "after Escape")
	p.finish(s)
}

// keyboardOn fails unless the keyboard stands on the element with that id.
func (p *tab) keyboardOn(id, when string) {
	p.t.Helper()
	if got := eval[string](p, "where the keyboard stands", `document.activeElement.id || document.activeElement.tagName`); got != id {
		p.t.Errorf("%s the keyboard stands on %s, want %s", when, got, id)
	}
}

// begin starts the piece without sound, with its clock at rest.
func (p *tab) begin() {
	p.t.Helper()
	eval[bool](p, "stop the clock", "window.__hold()")
	p.click("#quiet")
	settles(p, "the piece on its way", "!"+shown("start"))
}

// ahead moves the page's clock on and waits until the page has drawn the moment.
func (p *tab) ahead(d time.Duration) {
	p.t.Helper()
	eval[bool](p, "the clock", "window.__ahead("+strconv.FormatInt(d.Milliseconds(), 10)+")")
	pause(p.t.Context(), 1200*time.Millisecond)
}

// turn gives the window another size, as a phone does that is laid on its side.
func (p *tab) turn(width, height int64) {
	p.t.Helper()
	p.do("turn the window", chromedp.EmulateViewport(width, height, chromedp.EmulateScale(p.vp.scale)))
	settles(p, "the picture in the new shape", `(() => { const c = document.getElementById("c"); return innerWidth === `+strconv.FormatInt(width, 10)+` && Math.abs(c.width / c.height - innerWidth / innerHeight) < 0.02; })()`)
	pause(p.t.Context(), 600*time.Millisecond)
}

// firstLightSquare: the letters have room in a window of any shape, while the piece plays and as a still picture.
func firstLightSquare(t *testing.T, vp viewport) {
	p, s := firstLight(t, vp, "no-preference", "")
	lines := map[bool]int{true: 3, false: 5}[vp.width > vp.height]
	settles(p, "the start", shown("start"))
	p.begin()
	p.ahead(19 * time.Second)
	p.spells("playing", lines)
	p.snap("letters", "")
	p.do("leave with Escape", chromedp.KeyEvent("\u001b"))
	p.do("less motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "reduce") }))
	settles(p, "the offer of stills", shown("stills"))
	p.click("#stills")
	pause(t.Context(), 600*time.Millisecond)
	p.spells("the still", lines)
	p.snap("still", "")
	p.finish(s)
}

// firstLightLastLook: right before the letters part, when the camera stands nearest, each of them is still whole in
// every window. The page holds the moment that its address names.
func firstLightLastLook(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-last", width: 1280, height: 720, scale: 1}, "no-preference", "")
	p.do("leave", chromedp.Navigate("about:blank"))
	p.do("open the moment", chromedp.Navigate(s.origin+"/#at-254"))
	settles(p, "the caption", shown("who"))
	for _, size := range [][2]int64{{1280, 720}, {1440, 900}, {1920, 800}, {1024, 900}, {1000, 1000}, {768, 1024}, {390, 844}, {360, 640}, {844, 390}, {568, 320}} {
		p.turn(size[0], size[1])
		p.spells(strconv.FormatInt(size[0], 10)+"x"+strconv.FormatInt(size[1], 10), map[bool]int{true: 3, false: 5}[size[0] > size[1]])
	}
	p.finish(s)
}

// firstLightLow: in a low window the words at the foot leave the station free, and the sun where they can.
func firstLightLow(t *testing.T, vp viewport) {
	p, s := firstLight(t, vp, "reduce", "")
	settles(p, "the start", shown("start"))
	foot := func(what, id string, least float64) {
		t.Helper()
		if got := eval[float64](p, "the top of the words", `document.querySelector("#`+id+` .foot").getBoundingClientRect().top / innerHeight`); got < least {
			t.Errorf("%s: the words begin at %.3f of the height, want %.2f or lower", what, got, least)
		}
		p.fits(id)
		p.snap(id, "")
	}
	foot("the start", "start", 0.62)
	p.click("#stills")
	settles(p, "the first still", `document.getElementById("count").textContent === "1 of 4"`)
	pause(t.Context(), 300*time.Millisecond)
	p.spells("the still", 3)
	p.fits("words")
	if eval[bool](p, "the words and the buttons", `document.getElementById("by").getBoundingClientRect().right - parseFloat(getComputedStyle(document.getElementById("by")).paddingRight) > document.getElementById("steps").getBoundingClientRect().left`) {
		t.Error("the caption reaches under the buttons")
	}
	p.snap("still", "")
	for range 4 {
		p.click("#next")
	}
	settles(p, "the end", shown("end"))
	foot("the end", "end", 0.52)
	p.click("#again")
	settles(p, "the start again", shown("start"))
	p.keyboardOn("stills", "after the way back to the start")
	p.finish(s)
}

// firstLightName: the page wears the same letters as its box on the Showcase, dot for dot.
func firstLightName(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-name", width: 390, height: 844, scale: 2, mobile: true}, "no-preference", "")
	settles(p, "the start", shown("start"))
	if got := run(p, "the name beside the box's", chromedp.Evaluate[string](`(async () => {
		const box = new Image(); box.src = "/name-of-the-box.webp"; await box.decode();
		const page = document.querySelector("#start .letters"), c = document.createElement("canvas"); c.width = box.width; c.height = box.height;
		if (page.width !== box.width || page.height !== box.height) return page.width + "x" + page.height + " beside " + box.width + "x" + box.height;
		const x = c.getContext("2d"); x.drawImage(box, 0, 0);
		const a = page.getContext("2d").getImageData(0, 0, c.width, c.height).data, b = x.getImageData(0, 0, c.width, c.height).data;
		let off = 0; for (let i = 0; i < a.length; i += 4) if (a[i + 3] !== b[i + 3] || a[i + 3] && (a[i] !== b[i] || a[i + 1] !== b[i + 1] || a[i + 2] !== b[i + 2])) off++;
		return off ? off + " dots differ" : ""; })()`, chromedp.EvalAwaitPromise)); got != "" {
		t.Errorf("the name on the page and the name on the box: %s", got)
	}
	p.finish(s)
}

// firstLightTurned: a phone that is turned on its side gets a picture of the new shape, and the line in other rows.
func firstLightTurned(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-turned", width: 390, height: 844, scale: 2}, "no-preference", "")
	settles(p, "the start", shown("start"))
	p.turn(844, 390)
	p.fits("start")
	p.turn(390, 844)
	p.begin()
	p.ahead(19 * time.Second)
	p.spells("upright", 5)
	p.turn(844, 390)
	p.spells("on its side", 3)
	p.snap("side", "")
	p.turn(390, 844)
	p.spells("upright again", 5)
	p.finish(s)
}

// see makes the tab a plain one, which hides when its window is minimized, and returns two steps: go away, and come back.
func (p *tab) see() (away, back func()) {
	p.t.Helper()
	p.do("let the tab hide", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetFocusEmulationEnabled, emulation.SetFocusEmulationEnabledParams{Enabled: false})
		return err
	}))
	window := func(state cdpbrowser.WindowState, seen string) func() {
		return func() {
			p.t.Helper()
			p.do("set the window "+string(state), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				w, err := cdp.Call(ctx, tg, cdpbrowser.GetWindowForTarget, cdpbrowser.GetWindowForTargetParams{})
				if err != nil {
					return err
				}
				_, err = cdp.Call(ctx, tg, cdpbrowser.SetWindowBounds, cdpbrowser.SetWindowBoundsParams{WindowID: w.WindowID, Bounds: &cdpbrowser.Bounds{WindowState: state}})
				return err
			}))
			settles(p, "the page "+seen, `document.visibilityState === "`+seen+`"`)
		}
	}
	return window(cdpbrowser.WindowStateMinimized, "hidden"), window(cdpbrowser.WindowStateNormal, "visible")
}

// firstLightAway: a visitor who looks at another tab finds the piece where they left it.
func firstLightAway(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-away", width: 640, height: 360, scale: 1}, "no-preference", "")
	settles(p, "the start", shown("start"))
	away, back := p.see()
	p.begin()
	p.ahead(19 * time.Second)
	away()
	p.ahead(34 * time.Second)
	back()
	pause(t.Context(), 1200*time.Millisecond)
	if got := p.text("#who"); got != "Tara the Space Red Panda" {
		t.Errorf("after 34 seconds away the page says %q, want the moment that the visitor left", got)
	}
	p.spells("after the way back", 3)
	p.finish(s)
}

// soundNotes writes down when each sound of the piece begins, and lets a test move the clock of the sound.
const soundNotes = `
	window.__notes = []; window.__later = 0;
	const clock = Object.getOwnPropertyDescriptor(BaseAudioContext.prototype, "currentTime").get;
	Object.defineProperty(BaseAudioContext.prototype, "currentTime", { get() { window.__sound = this; return clock.call(this) + window.__later; } });
	for (const kind of [AudioScheduledSourceNode, AudioBufferSourceNode]) {
		const start = kind.prototype.start;
		kind.prototype.start = function (when, ...more) { window.__notes.push(when); return start.call(this, when, ...more); };
	}`

// firstLightMusic: the whole score is written, from the first bar to the last, and it rests while the page is out of sight.
func firstLightMusic(t *testing.T) {
	p, s := firstLight(t, viewport{name: "first-light-music", width: 640, height: 360, scale: 1}, "no-preference", soundNotes)
	settles(p, "the start", shown("start"))
	away, back := p.see()
	p.click("#loud")
	settles(p, "the sound", `window.__sound?.state === "running"`)
	away()
	settles(p, "the sound at rest", `window.__sound.state === "suspended"`)
	back()
	settles(p, "the sound again", `window.__sound.state === "running"`)
	eval[bool](p, "the clock of the sound", `(window.__later = 59, true)`)
	// Each bar lasts 2.5 seconds. Bars 17 and 24 are rests: there the last notes ring out.
	const bars = `[...new Set(window.__notes.map((n) => Math.floor((n - Math.min(...window.__notes) + 0.01) / 2.5)))].sort((a, b) => a - b).join(" ")`
	settles(p, "the last notes", `window.__notes.some((n) => n - Math.min(...window.__notes) > 57)`)
	if got, want := eval[string](p, "the bars", bars), "0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 18 19 20 21 22 23"; got != want {
		t.Errorf("notes begin in the bars %s, want %s", got, want)
	}
	settles(p, "the end", shown("end"))
	p.finish(s)
}

// firstLightOneFile: the file to download, opened from disk as a visitor opens it.
func firstLightOneFile(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatal("this test needs node")
		}
		t.Skip("this test needs node")
	}
	whole, err := exec.CommandContext(t.Context(), "node", "../../apps/first-light/hosting/one-file.mjs").Output()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "first-light.html")
	if err := os.WriteFile(file, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	p := lightTab(t, viewport{name: "first-light-file", width: 640, height: 360, scale: 1}, "no-preference", "")
	p.do("open it from disk", chromedp.Navigate("file://"+file))
	settles(p, "the start", shown("start"))
	p.drawn("the start", p.look())
	p.begin()
	p.ahead(19 * time.Second)
	p.spells("the file plays", 3)
	eval[bool](p, "lose the picture", loseLight)
	settles(p, "the sentence", shown("trouble"))
	if got := p.text("#trouble p"); got != "This device could not start the 3D picture (WebGL 2)." || !eval[bool](p, "a way to try again", shown("retry")) {
		t.Errorf("after a lost picture the file says %q", got)
	}
	p.mu.Lock()
	for _, u := range p.urls {
		if !strings.HasPrefix(u, "file://") || !strings.HasSuffix(u, "/first-light.html") {
			p.problems = append(p.problems, "the file asks for "+u)
		}
	}
	p.urls = nil
	p.mu.Unlock()
	p.finish(&site{})
}

// loseLight takes the picture away, as a graphics card does that is asked for too much.
const loseLight = `(document.getElementById("c").getContext("webgl2").getExtension("WEBGL_lose_context").loseContext(), true)`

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
	eval[bool](p, "lose the picture", loseLight)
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
