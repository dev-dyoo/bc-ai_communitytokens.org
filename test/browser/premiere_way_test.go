package browser

// A premiere from its maker to its visitors (ADR 0101), each in a browser of their own.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestPremiereWay|TestPremiereSign' ./test/browser/

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// wayDir is where the pictures of the way go.
func wayDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "dist", "screenshots", "way")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	return dir
}

// deskFrameShows waits until the frame on the desk shows what sel names, with its pictures.
func deskFrameShows(p *tab, sel string) {
	p.t.Helper()
	p.wait("the frame with "+sel, `(() => { const f = document.querySelector("#stage"), d = f && f.contentDocument; return d && d.readyState === "complete" && !document.querySelector("#view").classList.contains("waits") && d.querySelector(`+jsString(sel)+`) !== null && [...d.images].every((i) => i.complete); })()`, 20*time.Second)
}

// TestPremiereWay: a maker sends a work and says what it was created with. The steward looks at its premiere, approves
// it and puts it in front with the tick as it stands. A visitor finds the sign on the landing page, the cinema opens
// and Play leads to the maker's site. The shared link has a picture of its own. The steward ends the premiere,
// and the link then leads to the entry's page.
func TestPremiereWay(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []viewport{{name: "way-390", width: 390, height: 844, scale: 2, mobile: true}, {name: "way-1440", width: 1440, height: 900, scale: 1}} {
		t.Run(vp.name, func(t *testing.T) {
			s := startAdd(t)
			as := func(who string) *tab {
				v := vp
				v.name += "-" + who
				p := newTab(t, v)
				p.dir = wayDir(t)
				return p
			}

			maker := as("1-maker")
			openAdd(maker, s)
			maker.click(`label[for="add-game"]`)
			maker.fill("#add-link", "https://moss.example.org/play")
			maker.click("#add-next")
			maker.onStep(2)
			maker.fill("#add-name", "Moss Garden")
			maker.fill("#add-line", "Grow moss on a wet stone, and wait for the rain.")
			maker.fill("#add-by", "Ada")
			maker.fill("#add-created", "charcoal, a scanner and rain")
			maker.choosePicture(textFile(t, "moss.png", dusk(t, 720, 960, color.RGBA{14, 18, 40, 255}, color.RGBA{40, 120, 70, 255}, false)))
			maker.wait("the picture on the box", `document.querySelector("#add-box canvas").checkVisibility()`, 5*time.Second)
			maker.click("#add-created")
			maker.snap("created-with", "")
			maker.click("#add-next")
			maker.onStep(3)
			maker.typeInto("#add-key", makerKey)
			maker.click("#add-accept")
			maker.click("#add-next")
			maker.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here"`, 20*time.Second)
			maker.finish(s)
			sent := s.entriesOf(t, makerKey)
			if len(sent) != 1 || sent[0].CreatedWith != "charcoal, a scanner and rain" {
				t.Fatalf("the queue has %+v", sent)
			}

			steward := as("2-steward")
			phone(steward, true)
			register(steward, s, deskCode(t, s, "Sev's phone"))
			openDesk(steward, deskAt(s, "/e/"+sent[0].Revision))
			frameReady(steward)
			steward.click(`.views [value="premiere"]`)
			deskFrameShows(steward, ".marquee h1")
			deskFaults(t, steward, "the premiere on the desk")
			if got := eval[string](steward, "the premiere in the frame", `(() => { const d = document.querySelector("#stage").contentDocument;
				const whole = (sel) => { const r = d.querySelector(sel).getBoundingClientRect(); return r.width > 0 && r.top >= 0 && r.bottom <= d.defaultView.innerHeight; };
				return [d.querySelector("h1").textContent, d.querySelector(".made").textContent, whole(".cover"), whole(".go"), d.documentElement.classList.contains("play")].join("|"); })()`); got != "Moss Garden|Created with charcoal, a scanner and rain|true|true|false" {
				t.Errorf("the desk shows the premiere as %q", got)
			}
			steward.do("to the frame", chromedp.Evaluate[chromedp.Void](`scrollTo({ top: 0, behavior: "instant" })`))
			steward.snap("desk-premiere", "")
			steward.click(".decide .big")
			steward.wait("the approval", `location.pathname === "/n/moss-garden"`, 20*time.Second)
			settleDesk(steward)
			steward.snap("approved", "")
			steward.click(`form[action$="/front"] button`)
			steward.wait("in front", `document.querySelector("#front-title").textContent === "It stands in front"`, 10*time.Second)
			settleDesk(steward)
			deskFaults(t, steward, "in front with a premiere")
			steward.snap("its-premiere", `section[aria-labelledby="premiere-title"]`)
			link := steward.text("#premiere")
			if link != s.origin+"/showcase/moss-garden/premiere" {
				t.Fatalf("the desk gives the link %q", link)
			}

			openAdd(maker, s)
			maker.click("#add-sent")
			maker.wait("the field for the key", `document.getElementById("yours-key").checkVisibility()`, 5*time.Second)
			maker.typeInto("#yours-key", makerKey+"\r")
			maker.wait("the maker's list", `document.querySelectorAll("#yours-list > li").length === 1`, 10*time.Second)
			if got, want := yoursList(maker)[0], "Moss Garden | On the shelf: We looked at it, and it is up. It opens with a premiere, a small show with a link to share. | Change it, Take it down, See its page, See its premiere"; got != want {
				t.Errorf("the maker reads %q, want %q", got, want)
			}
			if to := followed(maker, `[data-do="premiere"]`); to != link {
				t.Errorf("the maker's own list leads to the premiere at %q", to)
			}
			maker.snap("told", "#yours-list")

			visitor := as("3-visitor")
			openShowcase(visitor, s.origin+"/")
			loadAll(visitor)
			visitor.do("to the sign", chromedp.Evaluate[chromedp.Void](`document.querySelector(".now-showing").scrollIntoView({ block: "center", behavior: "instant" })`))
			visitor.snap("the-sign", "")
			visitor.do("motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") }))
			visitor.click(".now-showing")
			visitor.wait("the opening", `location.pathname === "/showcase/moss-garden/premiere" && document.documentElement.classList.contains("play")`, 10*time.Second)
			visitor.snap("the-opening", "")
			visitor.wait("the end of the opening", `!document.documentElement.classList.contains("play") && document.querySelector(".cover").naturalWidth === 720`, 15*time.Second)
			visitor.snap("the-premiere", "")
			if got := visitor.text(".marquee .panel h1") + "|" + visitor.text(".made"); got != "Moss Garden|Created with charcoal, a scanner and rain" {
				t.Errorf("the premiere says %q", got)
			}
			if to := followed(visitor, ".go"); to != "https://moss.example.org/play" {
				t.Errorf("Play leads to %q", to)
			}
			// Without motion from here on: the browser carries one page over into the next with some.
			visitor.do("no motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "reduce") }))
			visitor.click(`.ways a.share`)
			visitor.wait("the entry's page", `location.pathname === "/showcase/moss-garden" && document.readyState === "complete"`, 10*time.Second)
			openShowcase(visitor, s.origin+"/showcase/moss-garden")
			visitor.snap("the-entry", "")
			if to := followed(visitor, ".to-premiere a"); to != link {
				t.Errorf("the entry's page leads to the premiere at %q", to)
			}

			// What a site makes of the shared link: its own title, and a picture that this gateway draws.
			_, body := siteGet(t, s, "/showcase/moss-garden/premiere")
			tag := regexp.MustCompile(`<meta property="og:image" content="([^"]+)">`).FindSubmatch(body)
			if tag == nil || !bytes.Contains(body, []byte(`<meta property="og:title" content="Moss Garden: the premiere">`)) {
				t.Fatal("the link has no picture or no title")
			}
			code, pic := siteGet(t, s, strings.TrimPrefix(string(tag[1]), s.origin))
			if size, _, err := image.DecodeConfig(bytes.NewReader(pic)); code != http.StatusOK || err != nil || size.Width != 1200 || size.Height != 630 {
				t.Errorf("its picture answers %d with %+v, %v", code, size, err)
			}
			if err := os.WriteFile(filepath.Join(visitor.dir, vp.name+"-4-link.png"), pic, 0o600); err != nil {
				t.Fatal(err)
			}

			steward.click(`form[action$="/premiere-end"] button`)
			steward.wait("no premiere", `document.querySelector("#premiere") === null`, 10*time.Second)
			settleDesk(steward)
			steward.snap("ended", "")
			deskFinish(steward, s)
			openShowcase(visitor, link)
			if at := eval[string](visitor, "where the link leads", `location.pathname`); at != "/showcase/moss-garden" {
				t.Errorf("after the end the link leads to %s", at)
			}
			if eval[bool](visitor, "a way to a premiere", `document.querySelector('a[href$="/premiere"]') !== null`) {
				t.Error("the entry's page still leads to the premiere")
			}
			openShowcase(visitor, s.origin+"/")
			if n := eval[int](visitor, "the signs", `document.querySelectorAll(".now-showing").length`); n != 0 {
				t.Errorf("after the end the landing page has %d signs", n)
			}
			visitor.finish(s)
		})
	}
}

// TestPremiereSign: at every width the sign stands whole on its card, clear of the title and Play, large enough
// to press and to read, and a press on it opens the premiere where the link of the box lies under it. That holds on
// the landing page, for the big box too, and on the shelves, with a book among the books.
func TestPremiereSign(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	list := dressedMakers(t)
	list[2].Kind = "book"
	for _, revision := range sendMade(t, s, list) {
		adminCommand(t, s, "showcase-approve", revision)
	}
	adminCommand(t, s, "showcase-feature", "paper-moons")
	adminCommand(t, s, "showcase-feature", "long-one", "--big")
	adminCommand(t, s, "showcase-feature", "quiet-water", "--no-premiere")
	const signFaults = `(() => {
		const out = [], signs = [...document.querySelectorAll(".now-showing")];
		if (signs.length !== 2) out.push(signs.length + " signs");
		for (const s of signs) {
			s.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
			const slot = s.closest(".slot"), r = s.getBoundingClientRect(), card = slot.querySelector(".tag").getBoundingClientRect(), say = (what) => out.push(slot.dataset.entry + ": " + what);
			if (r.left < card.left || r.right > card.right || r.top < card.top || r.bottom > card.bottom) say("the sign leaves its card");
			if (r.height < (innerWidth <= 700 ? 44 : 36)) say("the sign is " + r.height + " px high");
			if (s.scrollWidth > s.clientWidth) say("the word is wider than the sign");
			if (document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2) !== s) say("something lies over the sign");
			for (const o of slot.querySelectorAll("h3, .line, .site, .costs, .btn")) {
				const b = o.getBoundingClientRect();
				if (o.checkVisibility() && b.width && b.top < r.bottom - 1 && b.bottom > r.top + 1 && b.left < r.right - 1 && b.right > r.left + 1) say("the sign lies on " + o.className + " " + o.tagName);
			}
		}
		return out;
	})()`
	for _, vp := range []viewport{
		{name: "sign-320", width: 320, height: 568, scale: 2, mobile: true}, {name: "sign-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "sign-768", width: 768, height: 1024, scale: 1}, {name: "sign-1024", width: 1024, height: 768, scale: 1},
		{name: "sign-1440", width: 1440, height: 900, scale: 1}, {name: "sign-1920", width: 1920, height: 1080, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			p.dir = wayDir(t)
			for path, shelf := range map[string]string{"/": "#community-showcase", "/showcase": "#collection"} {
				openShowcase(p, s.origin+path)
				loadAll(p)
				for _, js := range []string{pageFaults, guestFaults, signFaults} {
					for _, f := range eval[[]string](p, "faults", js) {
						t.Errorf("%s: %s", path, f)
					}
				}
				p.snap("shelf"+strings.ReplaceAll(path, "/", "-"), shelf)
			}
			openShowcase(p, s.origin+"/showcase/paper-moons")
			for _, f := range eval[[]string](p, "faults", pageFaults) {
				t.Errorf("the entry's page: %s", f)
			}
			p.snap("entry", ".plate")
			p.finish(s)
		})
	}
}
