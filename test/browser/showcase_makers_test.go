package browser

// The boxes of other makers in headless Chrome, beside ours: sent through the gateway's own API with
// pictures of every shape and with odd words, approved, and looked at on the shelf and on their pages.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestMakers ./test/browser/

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// made is an entry as a maker sends it.
type made struct {
	Name, Kind, Title, Line, Address, By, Made string
	Trailer, Shop                              string
	Paid, Strip, Claims                        bool // Claims is what the maker says of community computers, and Strip what the steward gives
	Cover                                      []byte
}

// dusk is a picture of w by h: a sky from one colour to another, a sun, hills, and a white edge all the
// way round, so that a cut or stretched picture shows. grain makes it as heavy as a photograph.
func dusk(t *testing.T, w, h int, above, below color.RGBA, grain bool) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	seed := uint32(7)
	size := float64(min(w, h))
	for y := range h {
		for x := range w {
			at := float64(y) / float64(h)
			mix := func(a, b uint8) float64 { return float64(a) + (float64(b)-float64(a))*at }
			r, g, b := mix(above.R, below.R), mix(above.G, below.G), mix(above.B, below.B)
			if math.Hypot(float64(x-w/2), float64(y)-float64(h)*0.42) < size*0.2 {
				r, g, b = 255, 236, 170
			}
			if float64(y) > float64(h)*(0.72+0.07*math.Sin(float64(x)/size*7)) {
				r, g, b = r*0.35, g*0.4, b*0.45
			}
			if grain {
				seed = seed*1664525 + 1013904223
				n := float64(seed>>25) - 64
				r, g, b = r+n, g+n, b+n
			}
			if e := int(size) / 60; x < e || y < e || x >= w-e || y >= h-e {
				r, g, b = 255, 255, 255
			}
			part := func(v float64) uint8 { return uint8(max(0, min(255, v))) }
			m.SetRGBA(x, y, color.RGBA{part(r), part(g), part(b), 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, m); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// oddMakers are entries that try the shelf: a wide cover and a tall one, titles of sixty letters with and
// without a space, two alphabets, right-to-left words, markup, a price, and a site with a long name.
func oddMakers(t *testing.T) []made {
	t.Helper()
	plum, gold := color.RGBA{60, 20, 90, 255}, color.RGBA{240, 140, 70, 255}
	sea, foam := color.RGBA{10, 60, 100, 255}, color.RGBA{150, 220, 210, 255}
	return []made{
		{Name: "tide-pools", Kind: "game", Title: "Tide Pools", Line: "Turn over a stone and see who lives there.", Address: "https://tidepools.example.org/", By: "Ada and Grace",
			Made: "Two weekends, one tide table and a lot of tea.\nThe crabs are drawn by hand.\n\nCommunity computers play the octopus.", Strip: true, Cover: dusk(t, 1200, 400, sea, foam, false)},
		{Name: "lighthouse", Kind: "app", Title: "Lighthouse Keeper", Line: "It reads the weather aloud, in the voice of an old keeper.", Address: "https://keeper.example.com/app", By: "Ada", Paid: true, Cover: dusk(t, 360, 1300, plum, gold, false)},
		{Name: "sixty", Kind: "game", Title: "The Extraordinary Adventures of a Raccoon in a City of Rain", Line: strings.Repeat("A line of one hundred and forty letters. ", 4)[:139] + ".",
			Address: "https://raccoon.games.a-long-name-for-a-studio.example.org/play/now", By: strings.Repeat("Ada of the Long Name ", 3)[:59] + "a", Paid: true, Strip: true, Cover: dusk(t, 720, 960, gold, plum, true)},
		{Name: "moon-garden", Kind: "game", Title: "Лунный сад / Moon Garden", Line: "Сажайте цветы at night.", Address: "https://xn--80ak6aa92e.example.org/", By: "Мария and Ann", Cover: dusk(t, 100, 90, plum, sea, false)},
		{Name: "markup", Kind: "game", Title: `<b>Bold</b> & "quoted"`, Line: `<img src=x onerror="document.title='taken'">`, Address: "https://b.example.org/?a=1&b=2", By: "<i>me</i>", Cover: dusk(t, 900, 900, foam, sea, false)},
		{Name: "rtl", Kind: "app", Title: "שלום עולם של מחשבים", Line: "משחק על מחשבים של שכנים", Address: "https://shalom.example.org/", By: "דנה", Made: "ערב אחד.", Cover: dusk(t, 960, 720, sea, gold, false)},
		{Name: "wide-letters", Kind: "game", Title: strings.Repeat("W", 60), Line: strings.Repeat("M", 140), Address: "https://" + strings.Repeat("w", 60) + "." + strings.Repeat("m", 60) + ".example.org/", By: strings.Repeat("W", 60),
			Made: strings.Repeat("W", 400), Paid: true, Strip: true, Cover: dusk(t, 720, 960, foam, plum, false)},
	}
}

// putOnShelf sends each entry through the API with a key of its own, from an address of its own, and
// approves it as the steward does. The last one sent is the newest.
func putOnShelf(t *testing.T, s *site, list []made) {
	t.Helper()
	at := time.Now()
	for i, revision := range sendMade(t, s, list) {
		if _, err := s.st.DecideShowcaseEntry(t.Context(), revision, store.EntryLive, "", list[i].Strip, at.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
}

// sendMade sends the entries, which wait then, and returns the revision of each.
func sendMade(t *testing.T, s *site, list []made) []string {
	t.Helper()
	s.gw.ShowcaseEntries = true
	var revisions []string
	for i, m := range list {
		send := func(path, key string, body any) []byte {
			t.Helper()
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, bytes.NewReader(b))
			r.Host, r.RemoteAddr = domain, "127.0.0.1:1"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.%d.%d", 113+i/200, 1+i%200))
			if key != "" {
				r.Header.Set("Authorization", "Bearer "+key)
			}
			w := httptest.NewRecorder()
			s.gw.ServeHTTP(w, r)
			out, _ := io.ReadAll(w.Body)
			if w.Code != http.StatusOK && w.Code != http.StatusCreated {
				t.Fatalf("%s %s: %d %s", path, m.Name, w.Code, out)
			}
			return out
		}
		var k struct{ Key string }
		if err := json.Unmarshal(send("/api/keys", "", map[string]any{"accept": true, "label": m.Name}), &k); err != nil || k.Key == "" {
			t.Fatalf("no key for %s: %v", m.Name, err)
		}
		var sent struct{ Revision string }
		if err := json.Unmarshal(send("/api/showcase/entries", k.Key, map[string]any{"name": m.Name, "kind": m.Kind, "title": m.Title, "line": m.Line, "address": m.Address, "by": m.By, "made": m.Made, "trailer": m.Trailer, "shop": m.Shop,
			"paid": m.Paid, "pool": m.Claims, "accept": true, "cover": base64.StdEncoding.EncodeToString(m.Cover)}), &sent); err != nil {
			t.Fatal(err)
		}
		revisions = append(revisions, sent.Revision)
	}
	return revisions
}

// guestFaults looks at each maker's box: its cover whole and undistorted on the front and clear of the
// strip, a side in a colour of its own, the title within its card, and Play with the site beside it.
const guestFaults = `(() => {
	const out = [];
	for (const s of document.querySelectorAll(".slot.guest, .pick")) {
		if (!s.checkVisibility()) continue;
		const say = (what) => out.push((s.dataset.entry || "the page's box") + ": " + what);
		const cover = s.querySelector(".cover"), img = cover.querySelector("img"), strip = cover.querySelector(".lime");
		const box = { w: cover.offsetWidth, h: cover.offsetHeight }; // the layout's sizes, which no lift or lean changes
		if (!img.naturalWidth) { say("the cover did not load"); continue; }
		if (Math.abs(img.naturalWidth / img.naturalHeight - 0.75) > 0.01) say("the cover is " + img.naturalWidth + " by " + img.naturalHeight);
		const fit = Math.min(img.offsetWidth / 3, img.offsetHeight / 4), framed = s.querySelector(".as-frame");
		const bare = (strip ? strip.offsetTop : cover.clientHeight) - img.offsetHeight;
		if (bare > 1) say("the cover leaves " + bare + " px of the front bare");
		if (getComputedStyle(img).objectFit !== (framed ? "contain" : "cover")) say(framed ? "the frame cuts its picture" : "the cover does not fill the front");
		if (framed && getComputedStyle(cover).backgroundColor !== "rgb(239, 227, 196)") say("the frame has no mat");
		if (!framed) {
			// The letters of a dressed front stand in the middle 600 by 864 of its 720 by 960 (internal/preview/cover.go).
			const scale = Math.max(img.offsetWidth / 720, img.offsetHeight / 960);
			if (img.offsetWidth / scale < 600 || img.offsetHeight / scale < 864) say("the front shows " + Math.round(img.offsetWidth / scale) + " by " + Math.round(img.offsetHeight / scale) + " of the cover, which cuts a title");
		}
		if (getComputedStyle(img).objectFit === "fill" && Math.abs(img.offsetWidth / 3 - img.offsetHeight / 4) > 0.5) say("the cover is stretched to " + img.offsetWidth + " by " + img.offsetHeight);
		if (img.offsetLeft < 0 || img.offsetTop < 0 || img.offsetLeft + img.offsetWidth > box.w || img.offsetTop + img.offsetHeight > (strip ? strip.offsetTop : box.h) + 0.5) say("the cover is cut");
		if (fit * 3 < box.w * (s.querySelector(".as-frame") ? 0.85 : 0.9)) say("the cover fills " + Math.round(fit * 300 / box.w) + "% of the width");
		if (getComputedStyle(img).imageRendering !== "auto") say("the cover is scaled as pixels");
		const says = strip?.querySelector(":scope > span");
		if (says?.checkVisibility() && says.offsetWidth > strip.clientWidth - 2) say("the strip has no room for its words: " + says.offsetWidth + " of " + strip.clientWidth);
		const side = getComputedStyle(s.querySelector(".spine")).backgroundColor;
		if (side === "rgba(0, 0, 0, 0)" || side === "rgb(34, 34, 51)") say("the side has no colour");
		const name = s.querySelector(".spine b"), low = s.querySelector(".spine .lime");
		if (name.checkVisibility() && name.offsetTop + name.offsetHeight > (low ? low.offsetTop : box.h)) say("the name on the side runs on for " + name.offsetHeight + " px");
		if (!s.matches(".guest")) continue;
		const tag = s.querySelector(".tag").getBoundingClientRect(), play = s.querySelector(".btn").getBoundingClientRect(), site = s.querySelector(".site");
		if (!site.checkVisibility() || !site.textContent.trim()) say("the card does not name the site");
		for (const el of s.querySelectorAll(".tag h3, .tag p, .tag .btn")) {
			if (!el.checkVisibility()) continue;
			const r = el.getBoundingClientRect();
			if (r.left < tag.left || r.right > tag.right || r.bottom > tag.bottom || r.top < tag.top) say(el.className + " leaves the card");
			if (el.matches("p") && r.width && r.bottom > play.top + 1 && r.right > play.left + 1) say(el.className + " lies on Play");
		}
	}
	return out;
})()`

// loadAll has the browser fetch the pictures that wait for somebody to scroll.
func loadAll(p *tab) {
	p.t.Helper()
	eval[bool](p, "ask for every picture", `(document.querySelectorAll("img[loading=lazy]").forEach((i) => { i.loading = "eager"; }), true)`)
	p.wait("every picture", `[...document.images].every((i) => i.complete)`, 15*time.Second)
}

// TestMakersBoxes: at every width the boxes of other makers stand after ours, whole and in order, and
// each has its page, with Play on the first screen. What they typed is text wherever it shows.
func TestMakersBoxes(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	list := oddMakers(t)
	putOnShelf(t, s, list)
	want := []string{"wide-letters", "sixty", "tide-pools", "rtl", "markup", "moon-garden", "lighthouse"} // the strip first, then the newest
	for _, vp := range []viewport{
		{name: "makers-1440", width: 1440, height: 900, scale: 1},
		{name: "makers-1024", width: 1024, height: 768, scale: 1},
		{name: "makers-768", width: 768, height: 1024, scale: 1},
		{name: "makers-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "makers-320", width: 320, height: 568, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			look := func(path string) {
				t.Helper()
				openShowcase(p, s.origin+path)
				loadAll(p)
				for _, f := range append(eval[[]string](p, "faults", pageFaults), eval[[]string](p, "the makers' boxes", guestFaults)...) {
					t.Errorf("%s: %s", path, f)
				}
				if got := eval[int64](p, "layout width", `innerWidth`); got != vp.width {
					t.Errorf("%s lays out %d px wide", path, got)
				}
				if got := eval[string](p, "the page's title", `document.title`); got == "taken" {
					t.Errorf("%s ran a maker's markup", path)
				}
			}
			look("/showcase")
			if got := eval[[]string](p, "the order", `[...document.querySelectorAll("#play .slot")].filter((s) => s.dataset.entry).map((s) => s.dataset.entry)`); !slices.Equal(got, append(entryNames(), want...)) {
				t.Errorf("the shelf holds %q", got)
			}
			p.snap("shelf", "#games")
			for _, m := range list {
				look("/showcase/" + m.Name)
				got := eval[[]string](p, "the page", `[document.querySelector("h1").textContent, document.querySelector(".plate .say").textContent, document.querySelector(".plate .bar bdi").textContent, document.querySelector(".plate .go").href]`)
				if want := []string{m.Title, m.Line, m.By, m.Address}; !slices.Equal(got, want) {
					t.Errorf("%s: the page says %q, want %q", m.Name, got, want)
				}
				if site, host := eval[string](p, "the site", `(() => { const e = document.querySelector(".plate .site"); return e.checkVisibility() ? e.querySelector("b").textContent : ""; })()`), strings.Split(m.Address, "/")[2]; site != host {
					t.Errorf("%s: beside Play stands %q, want %q", m.Name, site, host)
				}
				if why := eval[string](p, "Play", playInSight); why != "" && (vp.width == 1440 || vp.width == 390) && m.Name != "wide-letters" {
					t.Errorf("%s: Play is off the first screen: %s", m.Name, why)
				}
				p.snap(m.Name, "")
				p.snap(m.Name+"-whole", "main")
			}
			p.finish(s)
		})
	}
}

// TestMakersReadable: the words on a maker's page and on the cards stand out at 4.5 to 1 from what is
// behind them, whatever the colours of the cover are.
func TestMakersReadable(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	white, black := color.RGBA{255, 255, 255, 255}, color.RGBA{0, 0, 0, 255}
	putOnShelf(t, s, []made{
		{Name: "white", Kind: "game", Title: "White as Snow", Line: "All of it is white.", Address: "https://white.example.org/", By: "Ada", Made: "With snow.", Paid: true, Cover: dusk(t, 720, 960, white, white, false)},
		{Name: "black", Kind: "app", Title: "Black as Night", Line: "All of it is black.", Address: "https://black.example.org/", By: "Ada", Strip: true, Cover: dusk(t, 720, 960, black, black, false)},
	})
	p := newTab(t, viewport{name: "makers-readable", width: 1280, height: 900, scale: 1})
	for _, path := range []string{"/showcase/white", "/showcase/black", "/showcase"} {
		openShowcase(p, s.origin+path)
		loadAll(p)
		seen := 0
		for _, sel := range []string{".plate", ".back", ".report", ".slot.guest:nth-last-child(3) .tag", ".slot.guest:nth-last-child(4) .tag"} {
			if !eval[bool](p, "scroll to "+sel, `(() => { document.adoptedStyleSheets = []; const e = document.querySelector(`+jsString(sel)+`); e?.scrollIntoView({ block: "center", behavior: "instant" }); return !!e; })()`) {
				continue
			}
			lines := eval[[]words](p, "the words", wordsOnScreen)
			eval[bool](p, "take the letters away", `(() => { const s = new CSSStyleSheet(); s.replaceSync("* { color: transparent !important; text-shadow: none !important; }"); document.adoptedStyleSheets = [s]; return true; })()`)
			ground, err := png.Decode(bytes.NewReader(run(p, "the ground", chromedp.CaptureScreenshot())))
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range lines {
				seen++
				if d := dim(w, ground); d > 0.1 {
					t.Errorf("%s: %s: %.0f%% of the ground behind it is under 4.5 to 1", path, w.What, 100*d)
				}
			}
		}
		if seen < 15 {
			t.Errorf("%s: the test saw %d lines of text", path, seen)
		}
	}
}

// TestMakersFullShelf: with more boxes than a page holds the first screen stays under the byte limits, a
// maker's page too, though each cover is as heavy as a cover may be. The tabs count and filter the
// makers' boxes, and the links to the other pages keep the tab.
func TestMakersFullShelf(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	heavy := dusk(t, 640, 853, color.RGBA{90, 30, 60, 255}, color.RGBA{230, 160, 90, 255}, true)
	var list []made
	for i := range 100 {
		m := made{Name: fmt.Sprintf("game-%03d", i), Kind: "game", Title: fmt.Sprintf("Game of the Week %02d", i), Line: "A line about this game, as long as most of them are.", Address: "https://play.example.org/", By: "Ada", Cover: heavy}
		if i%10 == 0 {
			m.Kind = "app"
		}
		list = append(list, m)
	}
	putOnShelf(t, s, list[:1])
	// The other 99 have the cover that the gateway made of the first one, and go past the API.
	first, err := s.st.LiveShowcaseEntry(t.Context(), list[0].Name)
	if err != nil || len(first.Cover) < 100_000 {
		t.Fatalf("the cover has %d bytes, too few for the test: %v", len(first.Cover), err)
	}
	for i, m := range list[1:] {
		e := first
		e.Revision, e.Name, e.KeyID, e.Kind, e.Title = "rev_"+m.Name, m.Name, "key_"+m.Name, m.Kind, m.Title
		if err := s.st.SendShowcaseEntry(t.Context(), e, store.DefaultEntryLimits); err != nil {
			t.Fatal(err)
		}
		if _, err := s.st.DecideShowcaseEntry(t.Context(), e.Revision, store.EntryLive, "", false, first.DecidedAt.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		vp    viewport
		limit float64
	}{
		{viewport{name: "makers-weight-1440", width: 1440, height: 900, scale: 2}, 1_500_000},
		{viewport{name: "makers-weight-390", width: 390, height: 844, scale: 3, mobile: true}, 700_000},
	} {
		for _, path := range []string{"/showcase", "/showcase?page=2", "/showcase/game-007"} {
			p := newTab(t, c.vp)
			var mu sync.Mutex
			sum, covers, at := 0.0, 0.0, map[network.RequestID]string{}
			if err := chromedp.Listen(p.ctx, func(ev any) {
				mu.Lock()
				defer mu.Unlock()
				switch e := ev.(type) {
				case *network.EventRequestWillBeSent:
					at[e.RequestID] = e.Request.URL
				case *network.EventLoadingFinished:
					sum += e.EncodedDataLength
					if strings.Contains(at[e.RequestID], "/cover?v=") {
						covers += e.EncodedDataLength
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			openShowcase(p, s.origin+path)
			pause(t.Context(), 700*time.Millisecond)
			mu.Lock()
			t.Logf("%s %s: %.0f KB, %.0f KB of them makers' covers", c.vp.name, path, sum/1000, covers/1000)
			if sum > c.limit {
				t.Errorf("%s: %s weighs %.0f KB, over %.0f", c.vp.name, path, sum/1000, c.limit/1000)
			}
			mu.Unlock()
		}
	}

	p := newTab(t, viewport{name: "makers-tabs", width: 1280, height: 900, scale: 1})
	openShowcase(p, s.origin+"/showcase")
	const shown = `[...document.querySelectorAll("#play .slot")].filter((s) => s.dataset.entry && s.checkVisibility()).length`
	const state = `[document.querySelector('[data-show="all"] span').textContent, document.querySelector('[data-show="games"] span').textContent, document.querySelector('[data-show="apps"] span').textContent, ...[...document.querySelectorAll(".turn")].map((a) => a.getAttribute("href").replace(location.origin, ""))]`
	p.wait("the counts", `document.querySelector('[data-show="all"] span').textContent !== ""`, 10*time.Second)
	if got, want := eval[[]string](p, "the state", state), []string{"111", "96", "11", "/showcase?page=2#collection"}; !slices.Equal(got, want) {
		t.Errorf("the tabs and links are %q, want %q", got, want)
	}
	p.click(`[data-show="apps"]`)
	if n := eval[int](p, "the apps", shown); n != 5 { // ours, and four of the 48 newest
		t.Errorf("Apps shows %d boxes, want 5", n)
	}
	eval[bool](p, "to the link", `(document.querySelector(".turn").scrollIntoView({ block: "center", behavior: "instant" }), true)`)
	p.snap("apps-and-the-link", "")
	p.click(".turn")
	p.wait("the second page", `location.search === "?page=2&show=apps" && !!window.CTFrame && document.querySelectorAll(".slot.guest").length === 48`, 10*time.Second)
	if n := eval[int](p, "the apps", shown); n != 5 {
		t.Errorf("Apps on the second page shows %d boxes, want 5", n)
	}
	p.click(`[data-show="all"]`)
	if got, want := eval[[]string](p, "the state", state+`.slice(3)`), []string{"/showcase#collection", "/showcase?page=3#collection"}; !slices.Equal(got, want) {
		t.Errorf("the second page has the links %q, want %q", got, want)
	}
	p.snap("second-page", "#games")
	p.finish(s)
}

// TestMakersWithoutScripts: the boxes of other makers, the way to their pages and to the site, and the
// link to the older boxes are there without a script.
func TestMakersWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	putOnShelf(t, s, oddMakers(t)[:2])
	p := newTab(t, viewport{name: "makers-no-scripts", width: 1280, height: 900, scale: 1})
	p.do("scripts off", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: true})
		return err
	}))
	p.do("open /showcase", chromedp.Navigate(s.origin+"/showcase"))
	settles(p, "the boxes", `document.querySelectorAll(".slot.guest").length === 2`)
	got := eval[[]string](p, "the last box", `(() => { const b = document.querySelectorAll(".slot.guest")[1], [a, play] = b.querySelectorAll("a"); return [a.checkVisibility(), a.textContent, a.getAttribute("href"), play.checkVisibility(), play.href, play.rel].map(String); })()`)
	if want := []string{"true", "Lighthouse Keeper", "/showcase/lighthouse", "true", "https://keeper.example.com/app", "noopener noreferrer nofollow"}; !slices.Equal(got, want) {
		t.Errorf("the box is %q, want %q", got, want)
	}
	if n := len(web.Entries()); eval[int](p, "ours", `document.querySelectorAll("#play .slot[data-entry]:not(.guest)").length`) != n {
		t.Errorf("our own %d boxes are not all there", n)
	}
}
