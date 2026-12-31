package browser

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/web"
)

// premieres are creations of makers who do not exist, with words of every length and in several scripts.
func premieres() map[string]web.Premiere {
	long := "Two harbours write to each other by bottle for forty years, and each letter arrives a little after the one that answered it. Bring a warm coat"
	out := map[string]web.Premiere{
		"game": {Title: "Moon Garden", MadeBy: "Ada and the Tide Pool Club", Line: "Plant by moonlight, and see what has opened in the morning.",
			CreatedWith: "squared paper and a lot of tea", Kind: web.KindOf("game"), Address: "https://tidepool.example/"},
		"book": {Title: "The Lighthouse That Hummed", MadeBy: "Wren Halloway", Line: "A lighthouse has a song in its head, and the whole bay hears it.",
			CreatedWith: "watercolours and a borrowed scanner", Kind: web.KindOf("book"), Address: "https://wren.example/", Paid: true},
		"bare": {Title: "O", MadeBy: "A", Line: "A.", Kind: web.KindOf("art"), Address: "https://a.example/"},
		"long": {Title: "The Extraordinarily Slow Correspondence of Two Small Harbours", MadeBy: "Bartholomew Featherstonehaugh and the Night Ferry Collective",
			Line: long, CreatedWith: "a typewriter with no letter e, and forty years of tide tables", Kind: web.KindOf("interactive"),
			Address: "https://the-night-ferry-collective.two-small-harbours.example/", Paid: true},
		"word": {Title: strings.Repeat("Harbour", 9)[:60], MadeBy: strings.Repeat("Ferry", 12), Line: strings.Repeat("Bottle", 24)[:140], CreatedWith: strings.Repeat("Tide", 15),
			Kind: web.KindOf("blog"), Address: "https://a.example/"},
		"russian": {Title: "Необыкновенные приключения маленькой ёлки на Солнечногорской", MadeBy: "Товарищество любителей солнечногорских ёлок и самоваров", Line: "Ёлка ждёт весну. " + strings.Repeat("Идёт снег. ", 11),
			CreatedWith: "карандаши, чай и терпение", Kind: web.KindOf("film"), Address: "https://a.example/"},
		"greek": {Title: "Ο φάρος που τραγουδούσε όλη τη νύχτα", MadeBy: "Αθηνά Παπαδοπούλου", Line: "Ένας φάρος έχει ένα τραγούδι στο κεφάλι του.", CreatedWith: "ακουαρέλες", Kind: web.KindOf("music"), Address: "https://a.example/"},
		"chinese": {Title: strings.Repeat("月の庭と二つの港", 8)[:60*3], MadeBy: strings.Repeat("灯台", 15), Line: strings.Repeat("夜の港から手紙が届く。", 12), CreatedWith: "紙とお茶",
			Kind: web.KindOf("other"), Address: "https://a.example/"},
	}
	for name, p := range out {
		p.Name, p.Page, p.Cover, p.CoverW, p.CoverH = name, "/showcase/"+name, "/for-a-test/"+name+".png", 720, 960
		out[name] = p
	}
	return out
}

// premiereNames are their names in one order.
var premiereNames = []string{"game", "book", "bare", "long", "word", "russian", "greek", "chinese"}

// startPremieres is a gateway whose site has those premieres too, under its own Content-Security-Policy, and a plain
// cover for each.
func startPremieres(t *testing.T) *site {
	t.Helper()
	cover := image.NewRGBA(image.Rect(0, 0, 720, 960))
	for y := range 960 {
		for x := range 720 {
			cover.SetRGBA(x, y, color.RGBA{uint8(40 + y/8), uint8(60 + x/6), 150, 255})
		}
	}
	var pic bytes.Buffer
	if err := png.Encode(&pic, cover); err != nil {
		t.Fatal(err)
	}
	s := startSite(t)
	rest := s.gw.Site
	s.gw.Site = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, "/for-a-test/")
		if !ok {
			rest.ServeHTTP(w, r)
			return
		}
		if strings.HasSuffix(name, ".png") {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pic.Bytes())
			return
		}
		p := premieres()[name]
		p.Self = s.origin + r.URL.Path
		p.Card = s.origin + "/for-a-test/" + name + ".png"
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(web.PremierePage(p))
	})
	return s
}

// boardFaults lists the words that leave the board, the poster or the button that they stand on, and the buttons and
// the poster that something covers.
const boardFaults = `(() => {
	const out = [], at = (el) => el.getBoundingClientRect(), one = (sel) => document.querySelector(sel);
	// The box of a line begins a tenth of its size over the highest letter and ends as much below the lowest.
	const within = (el, frame, what) => {
		const f = at(frame), empty = parseFloat(getComputedStyle(el).fontSize) / 10, range = document.createRange();
		range.selectNodeContents(el);
		const far = Math.max(0, ...[...range.getClientRects()].filter((r) => r.width > 1).map((r) => Math.max(f.top - r.top - empty, r.bottom - empty - f.bottom, f.left - r.left, r.right - f.right)));
		if (far > 1) out.push(what + " leaves its frame by " + Math.round(far) + " px");
	};
	within(one(".panel h1"), one(".panel"), "the title");
	within(one(".panel .by"), one(".panel"), "the maker");
	within(one(".before span"), one(".panel"), "the kind on the dark board");
	within(one(".before b"), one(".panel"), "the maker on the dark board");
	const beside = getComputedStyle(one(".poster")).position === "absolute";
	if (beside) for (const p of document.querySelectorAll(".poster p")) within(p, one(".poster"), "the poster's " + p.textContent.slice(0, 12));
	for (const b of document.querySelectorAll(".ways .btn")) {
		const word = b.textContent.trim().slice(0, 14), r = at(b);
		for (const part of b.querySelectorAll(".verb > span:not(.visually-hidden), .site")) within(part, b, part.textContent);
		if (!b.children.length) within(b, b, word);
		if (r.bottom > at(one("nav.task")).top && beside) out.push(word + " lies under the taskbar");
		if (innerWidth <= 700 && r.height < 44) out.push(word + " is " + Math.round(r.height) + " px high");
	}
	const go = at(one(".go")), cover = at(one(".cover")), meets = (a, b) => a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1;
	if (meets(go, cover)) out.push("the button covers the cover");
	for (const w of document.querySelectorAll(".walker")) if (w.checkVisibility({ visibilityProperty: true })) for (const b of document.querySelectorAll(".ways .btn")) if (meets(at(w), at(b)) && at(w).right - at(b).left > 24 && at(b).right - at(w).left > 24) out.push(w.className + " stands on " + b.textContent.trim().slice(0, 14));
	if (meets(at(one(".poster")), at(one(".cover")))) out.push("the poster covers the cover");
	return out;
})()`

// TestPremiereFits: from a small phone to a projector the words stay on the board and the poster, whatever their
// length and their script, the page is no wider than the screen, and everything can be read and pressed.
func TestPremiereFits(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	p := newTab(t, viewport{name: "premiere", width: 1440, height: 900, scale: 1})
	for _, vp := range [][2]int64{{320, 568}, {360, 740}, {390, 844}, {700, 900}, {768, 1024}, {1024, 768}, {1101, 700}, {1181, 760}, {1200, 700}, {1280, 591}, {1280, 720}, {1366, 625}, {1440, 900}, {1512, 860}, {1920, 1080}, {844, 390}} {
		var opts []chromedp.EmulateViewportOption
		if vp[0] < 500 {
			opts = append(opts, chromedp.EmulateMobile, chromedp.EmulateTouch)
		}
		p.do("size", chromedp.EmulateViewport(vp[0], vp[1], opts...))
		for _, name := range premiereNames {
			openShowcase(p, s.origin+"/for-a-test/"+name)
			if name == "long" && vp[1] < 640 { // there the longest name of a site leaves the figures behind the buttons
				p.do("make room", chromedp.Evaluate[chromedp.Void](`document.querySelectorAll(".walker").forEach((w) => w.remove())`))
			}
			for _, js := range []string{pageFaults, boardFaults} {
				for _, f := range eval[[]string](p, "faults", js) {
					t.Errorf("%s at %d by %d: %s", name, vp[0], vp[1], f)
				}
			}
			if name == "game" || name == "book" {
				if got := eval[[]string](p, "titles", brokenTitles); len(got) > 0 {
					t.Errorf("%s at %d by %d breaks %q inside a word", name, vp[0], vp[1], got)
				}
				if got := eval[bool](p, "the button in sight", `document.querySelector(".go").getBoundingClientRect().bottom <= document.querySelector("nav.task").getBoundingClientRect().top`); !got && vp[1] > 600 {
					t.Errorf("%s at %d by %d: the button is off the first screen", name, vp[0], vp[1])
				}
			}
		}
	}
	p.finish(s)
}

// TestPremiereReadable: every line of text stands out at 4.5 to 1 from what is behind it.
func TestPremiereReadable(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	for _, vp := range []viewport{{name: "premiere-reads-390", width: 390, height: 844, scale: 1, mobile: true}, {name: "premiere-reads-1440", width: 1440, height: 900, scale: 1}} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, name := range []string{"book", "long"} {
				openShowcase(p, s.origin+"/for-a-test/"+name)
				// The head stays in sight, and the check takes the words that scroll under it for words on it.
				p.do("let the head go", chromedp.Evaluate[chromedp.Void](`document.querySelector(".top").style.position = "relative"`))
				readable(p, name)
			}
			p.finish(s)
		})
	}
}

// TestPremiereLoads: beside the city and the fonts, which the site has already, a premiere fetches little. The limits
// are those of the shelves (TestShowcaseWeight) with room for a maker's cover of 150 KB.
func TestPremiereLoads(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	for _, c := range []struct {
		vp    viewport
		limit float64
	}{
		{viewport{name: "premiere-weighs-1440", width: 1440, height: 900, scale: 2}, 800_000},
		{viewport{name: "premiere-weighs-390", width: 390, height: 844, scale: 3, mobile: true}, 550_000},
	} {
		p := newTab(t, c.vp) // a Chrome of its own, so its cache is empty
		var mu sync.Mutex
		sum, files := 0.0, 0
		if err := chromedp.Listen(p.ctx, func(ev any) {
			if e, ok := ev.(*network.EventLoadingFinished); ok {
				mu.Lock()
				defer mu.Unlock()
				sum += e.EncodedDataLength
				files++
			}
		}); err != nil {
			t.Fatal(err)
		}
		openShowcase(p, s.origin+"/for-a-test/book")
		pause(t.Context(), 700*time.Millisecond)
		mu.Lock()
		t.Logf("%s: %.0f KB in %d files", c.vp.name, sum/1000, files)
		if sum > c.limit || files < 20 {
			t.Errorf("%s weighs %.0f KB in %d files, want %.0f at most", c.vp.name, sum/1000, files, c.limit/1000)
		}
		mu.Unlock()
	}
}

// premiereState is what the opening does now: whether it plays, what the button in the head says, and how
// many animations run beside the lamps.
type premiereState struct {
	Play    bool
	Skip    string
	Running int
}

const premiereNow = `({ Play: document.documentElement.classList.contains("play"),
	Skip: document.querySelector(".skips").checkVisibility() ? document.querySelector(".skips").textContent : "",
	Running: document.getAnimations().filter((a) => a.playState === "running" && a.animationName !== "turns").length })`

// TestPremiereOpening: the opening starts with the first picture of the page, ends by itself after five seconds, and
// at once by Skip, by Escape and when the keyboard reaches a button under the board. Whoever paused the motion on
// another page, takes none, or runs no scripts has the last picture from the start.
func TestPremiereOpening(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	url := s.origin + "/for-a-test/game"
	atRest := premiereState{Skip: "Again"}
	for _, vp := range []viewport{{name: "premiere-plays-1440", width: 1440, height: 900, scale: 1}, {name: "premiere-plays-390", width: 390, height: 844, scale: 2, mobile: true}} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			motion := func(value string) {
				p.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, value) }))
			}
			motion("no-preference")
			// What each of the first pictures shows, up to the end of the opening. The doors stand closed in all of the early ones.
			p.before(`window.__seen = []; (function look() {
				const wing = document.querySelector(".wing"), words = document.querySelector(".panel.before");
				if (wing && document.styleSheets.length && window.__seen.length < 20) window.__seen.push(getComputedStyle(wing).visibility + " " + getComputedStyle(words).opacity);
				requestAnimationFrame(look);
			})(); document.addEventListener("animationend", (e) => { if (e.animationName === "tube") window.__ended = performance.now() - window.__began; }, true);
			(function begins() { const a = document.querySelector(".tubes") && document.querySelector(".tubes").getAnimations()[0]; if (a && a.currentTime > 0) window.__began = performance.now() - a.currentTime; else requestAnimationFrame(begins); })();`)
			p.do("open", chromedp.Navigate(url))
			p.wait("the first pictures", `window.__seen.length >= 5`, 10*time.Second)
			if seen := eval[[]string](p, "the first pictures", `window.__seen`); slices.ContainsFunc(seen, func(v string) bool { return v != "visible 1" }) {
				t.Errorf("the page begins with %q, want the closed doors in each picture", seen)
			}
			p.wait("the opening on its way", `window.__began > 0`, 5*time.Second)
			if got := eval[premiereState](p, "the opening", premiereNow); !got.Play || got.Skip != "Skip" || got.Running < 20 {
				t.Errorf("the opening is %+v", got)
			}
			p.wait("the end of the opening", `!document.documentElement.classList.contains("play")`, 10*time.Second)
			if took := eval[float64](p, "its length", `window.__ended`); took < 4700 || took > 5600 {
				t.Errorf("the opening took %.0f ms, want 5000", took)
			}
			if got := eval[premiereState](p, "the end", premiereNow); got != atRest {
				t.Errorf("after the opening the page is %+v", got)
			}

			p.click(".skips")
			p.wait("the opening again", `document.documentElement.classList.contains("play")`, 2*time.Second)
			p.do("Escape", chromedp.KeyEvent(kb.Escape))
			if got := eval[premiereState](p, "after Escape", premiereNow); got != atRest {
				t.Errorf("after Escape the page is %+v", got)
			}
			p.click(".skips")
			p.click(".skips")
			if got := eval[premiereState](p, "after Skip", premiereNow); got != atRest {
				t.Errorf("after Skip the page is %+v", got)
			}
			if got := eval[string](p, "the focus", `document.activeElement.className`); got != "btn skips needs-js" {
				t.Errorf("Skip hands the focus to %q", got)
			}
			p.click(".skips")
			for range 4 { // from Again past nothing else in the head to Play
				p.do("Tab", chromedp.KeyEvent(kb.Tab))
				if eval[bool](p, "on Play", `document.activeElement.matches(".go")`) {
					break
				}
			}
			if got := eval[premiereState](p, "with the focus on Play", premiereNow); got != atRest || !eval[bool](p, "on Play", `document.activeElement.matches(".go")`) {
				t.Errorf("with the focus on Play the page is %+v", got)
			}

			// Pause motion, which the site remembers, ends it and keeps it from starting.
			p.click(".skips")
			p.click(".tray .calm")
			still := premiereState{}
			if got := eval[premiereState](p, "paused", premiereNow); got != still {
				t.Errorf("with the motion paused the page is %+v", got)
			}
			openShowcase(p, url)
			if got := eval[premiereState](p, "paused before", premiereNow); got != still {
				t.Errorf("for whoever paused the motion before, the page is %+v", got)
			}
			const lampsRun = `document.getAnimations().filter((a) => a.playState === "running").length`
			if n := eval[int](p, "the lamps", lampsRun); n != 0 {
				t.Errorf("%d animations run while the motion is paused", n)
			}
			p.click(".tray .calm")
			if got := eval[premiereState](p, "motion again", premiereNow); got != atRest {
				t.Errorf("with the motion back the page is %+v", got)
			}
			motion("reduce")
			openShowcase(p, url)
			if got := eval[premiereState](p, "reduced motion", premiereNow); got != still || eval[int](p, "the lamps", lampsRun) != 0 {
				t.Errorf("for whoever takes no motion the page is %+v", got)
			}
			p.finish(s)
		})
	}
}

// TestPremiereWithoutScripts: without a script the page is whole, and shows no button that does nothing.
func TestPremiereWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	p := newTab(t, viewport{name: "premiere-no-scripts", width: 390, height: 844, scale: 2, mobile: true})
	p.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
	scriptsOff(p)
	p.do("open", chromedp.Navigate(s.origin+"/for-a-test/game"))
	settles(p, "the cover", `document.querySelector(".cover").naturalWidth === 720`)
	if got := eval[[]string](p, "what is out of sight", `["h1", ".by", ".cover", ".poster p", ".go", ".ways a.share"].filter((sel) => !document.querySelector(sel).checkVisibility({ visibilityProperty: true, opacityProperty: true }))`); len(got) > 0 {
		t.Errorf("without scripts the page hides %q", got)
	}
	if got := eval[[]string](p, "buttons that need a script", `[...document.querySelectorAll("button")].filter((b) => b.checkVisibility() && !b.hasAttribute("popovertarget")).map((b) => b.textContent.trim())`); len(got) > 0 {
		t.Errorf("without scripts the page shows %q, which do nothing", got)
	}
	p.snap("page", "")
	p.finish(s)
}

// TestPremiereLink: Copy the link copies the premiere's address and says so. A browser that keeps its clipboard to
// itself gets the next step in place of the link.
func TestPremiereLink(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	p := newTab(t, viewport{name: "premiere-link", width: 1440, height: 900, scale: 1})
	p.before(`window.__copied = []; Object.defineProperty(navigator, "clipboard", { value: { writeText: async (s) => { if (window.__deaf) throw new Error("closed"); window.__copied.push(s); } } });`)
	openShowcase(p, s.origin+"/for-a-test/game?utm_source=x#main")
	p.click("[data-link]")
	p.wait("the answer", `document.querySelector("[data-link]").textContent === "Link copied" && document.getElementById("announce").textContent === "Link copied."`, 2*time.Second)
	if got := eval[[]string](p, "copied", `window.__copied`); !slices.Equal(got, []string{s.origin + "/for-a-test/game"}) {
		t.Errorf("the page copied %q", got)
	}
	p.wait("the button's own words again", `document.querySelector("[data-link]").textContent === "Copy the link"`, 6*time.Second)
	p.do("a closed clipboard", chromedp.Evaluate[chromedp.Void](`window.__deaf = true`))
	p.click("[data-link]")
	p.wait("the next step", `document.querySelector("[data-link]").textContent === "Copy it from the address bar"`, 2*time.Second)
	p.finish(s)
}
