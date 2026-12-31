package browser

// What a maker sees of the form for makers while they use it: the reason for a change, the field that has
// the focus, the box that shows what is typed, and the front that the gateway makes of a small picture.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestAddYours ./test/browser/

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/internal/store"
)

// inSight is how much of an element shows between what stays on the screen, from 0 to 1: the small box over
// the form, the strip that offers help, and the taskbar at the foot.
const inSight = `((el) => {
	const r = el.getBoundingClientRect(), side = document.querySelector("#add .add-side");
	const stays = side.checkVisibility() && getComputedStyle(side).position === "sticky" ? side.getBoundingClientRect().bottom : 0;
	const card = document.querySelector("#add .help-card").getBoundingClientRect(), strip = card.width > innerWidth / 3 && card.left < r.right && card.right > r.left ? card.bottom : 0; // the help, where it lies over the form
	const top = Math.max(0, stays, strip), bottom = document.querySelector("nav.task").getBoundingClientRect().top;
	return Math.max(0, Math.min(r.bottom, bottom) - Math.max(r.top, top)) / r.height;
})`

// enter presses the Enter key as a keyboard does, with its letter in the same event, so a page that stops the
// key stops what the browser would do with it too. KeyEvent sends the letter by itself.
func (p *tab) enter() {
	p.t.Helper()
	p.do("press Enter", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		down := input.DispatchKeyEventParams{Type: input.DispatchKeyEventTypeKeyDown, Key: "Enter", Code: "Enter", Text: "\r", WindowsVirtualKeyCode: 13}
		if _, err := cdp.Call(ctx, tg, input.DispatchKeyEvent, down); err != nil {
			return err
		}
		up := down
		up.Type, up.Text = input.DispatchKeyEventTypeKeyUp, ""
		_, err := cdp.Call(ctx, tg, input.DispatchKeyEvent, up)
		return err
	}))
}

// answered sends an entry of the maker's and answers it as the steward does.
func answered(t *testing.T, s *site, key, name, state, reason string) {
	t.Helper()
	e := store.ShowcaseEntry{Revision: "rev_" + name, Name: name, KeyID: "key_" + key[4:], Kind: "game", Title: "Moss " + name, Line: "A line.", Address: "https://moss.example.org/", By: "Ada",
		State: store.EntryWaiting, Cover: []byte("x"), CoverType: "image/png", SentAt: time.Now(), IP: "192.0.2.9"}
	if err := s.st.SendShowcaseEntry(t.Context(), e, store.DefaultEntryLimits); err != nil {
		t.Fatal(err)
	}
	s.decide(t, e.Revision, state, reason)
}

// showYours opens the page anew and lists what became of the entries that the key sent.
func showYours(p *tab, s *site, key string) {
	p.t.Helper()
	openAdd(p, s)
	p.click("#add-sent")
	p.wait("the field for the key", `document.getElementById("yours-key").checkVisibility()`, 5*time.Second)
	p.typeInto("#yours-key", key+"\r")
	p.wait("the answer", `document.querySelectorAll("#yours-list > li").length > 0 && document.getElementById("yours-list").checkVisibility()`, 10*time.Second)
}

// TestAddYoursReasonInSight: whoever comes to change an entry has the steward's reason on the screen, whole,
// in the first step and in the second, and first the lines about the picture and the box on the shelf.
func TestAddYoursReasonInSight(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	for i, vp := range []viewport{
		{name: "add-reason-1440", width: 1440, height: 900, scale: 1},
		{name: "add-reason-1024", width: 1024, height: 768, scale: 1},
		{name: "add-reason-768", width: 768, height: 1024, scale: 1},
		{name: "add-reason-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "add-reason-320", width: 320, height: 568, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p, key := newTab(t, vp), fmt.Sprint("ctk_reason_", i)
			addKey(t, s, key)
			answered(t, s, key, fmt.Sprint("reason-", i), store.EntryAsk, "The second level has no way out: a door that opens would do. Tell us when it has one, and we look again.")
			showYours(p, s, key)
			p.click(`[data-do="change"]`)
			p.onStep(1)
			see := func(where string, ids ...string) {
				t.Helper()
				for _, id := range ids {
					if got := eval[float64](p, id, inSight+`(document.getElementById(`+jsString(id)+`))`); got < 0.99 {
						t.Errorf("%s: %.0f%% of #%s is in sight", where, 100*got, id)
					}
				}
			}
			see("step 1", "add-title", "add-lede", "add-asked")
			p.snap("step-1", "")
			p.do("press Next", chromedp.Evaluate[chromedp.Void](`document.getElementById("add-next").click()`))
			p.onStep(2)
			see("step 2", "add-asked")
			p.snap("step-2", "")
			p.finish(s)
		})
	}
}

// TestAddYoursEnterGoesOn: the key at the foot of a phone's keyboard says Next in the fields of the second
// step, and leads to the next field. The step is judged once the maker presses the button or a tick.
func TestAddYoursEnterGoesOn(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-enter", width: 390, height: 844, scale: 1, mobile: true})
	openAdd(p, s)
	p.click(`label[for="add-game"]`)
	p.typeInto("#add-link", "https://moss.example.org/play\r")
	p.onStep(2)
	enter := func(text, want string) {
		t.Helper()
		if text != "" {
			p.do("type", chromedp.KeyEvent(text))
		}
		p.enter()
		if got := eval[string](p, "the focus and the faults", `document.activeElement.id + "|" + document.getElementById("add-step").textContent + "|" + [...document.querySelectorAll("#add-form .bad")].filter((b) => b.checkVisibility()).map((b) => b.textContent).join()`); got != want+"|Step 2 of 3|" {
			t.Errorf("after %q and Enter the form is at %q, want %s and no fault", text, got, want)
		}
	}
	eval[bool](p, "to the title", `(document.getElementById("add-name").focus(), true)`)
	enter("Moss Garden", "add-line")
	enter("Grow moss.", "add-picture")
	eval[bool](p, "past the picture", `(document.getElementById("add-by").focus(), true)`)
	enter("Ada", "add-created")
	enter("Two brushes", "add-made")
	enter("One evening.", "add-made") // a text of several lines
	if got := eval[string](p, "the text", `document.getElementById("add-made").value`); got != "One evening.\n" {
		t.Errorf("Enter in the text about how it was made leaves %q", got)
	}
	// The name in the address takes its turn once it shows.
	eval[bool](p, "a title in Russian", `(() => { document.getElementById("add-slug-field").hidden = false; document.getElementById("add-name").focus(); return true; })()`)
	enter("", "add-slug")
	enter("moss", "add-line")
	eval[bool](p, "to a tick", `(document.getElementById("add-paid").focus(), true)`)
	p.enter()
	p.untilFault("add-picture|true|Choose a picture for the front.|")
	p.finish(s)
}

// TestAddYoursFocusInSight: going back through the form with Shift and Tab, whatever has the focus stands
// clear of the small box over the form and of the taskbar. In a text of several lines the browser brings the
// line with the cursor into sight, so half of that field will do.
func TestAddYoursFocusInSight(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	for _, vp := range []viewport{
		{name: "add-focus-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "add-focus-320", width: 320, height: 640, scale: 1, mobile: true},
		{name: "add-focus-768", width: 768, height: 1024, scale: 1},
		{name: "add-focus-1440", width: 1440, height: 900, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			openAdd(p, s)
			walk := func(from string) {
				t.Helper()
				eval[bool](p, "past the end", `(() => { const e = document.querySelector(`+jsString(from)+`); scrollTo({ top: document.documentElement.scrollHeight, behavior: "instant" }); e.focus({ preventScroll: true }); return true; })()`)
				seen := 0
				for range 20 {
					got := eval[[]string](p, "the focus", `(() => { const e = document.activeElement, box = e.closest("label") || e; return [e.closest("#add-form") ? e.id || e.textContent.trim() : "", String(`+inSight+`(box) > (e.type === "textarea" ? 0.5 : 0.99))]; })()`)
					if got[0] == "" {
						break
					}
					if seen++; seen > 1 && got[1] != "true" { // the first is the button that the walk starts from
						t.Errorf("%s has the focus and is out of sight", got[0])
					}
					p.do("Shift and Tab", chromedp.KeyEvent(kb.Tab, chromedp.KeyModifiers(chromedp.ModifierShift)))
					pause(t.Context(), 60*time.Millisecond)
				}
				if seen < 4 {
					t.Errorf("the walk from %s met %d things", from, seen)
				}
			}
			walk("#add-next")
			p.click(`label[for="add-game"]`)
			p.fill("#add-link", "https://moss.example.org/play")
			p.click("#add-next")
			p.onStep(2)
			p.fill("#add-made", strings.Repeat("One evening.\n", 3))
			walk("#add-next")
			p.finish(s)
		})
	}
}

// TestAddYoursBoxStays: beside the form on a laptop, the box and its card stay on the screen while one fills
// in the second step, so the strip and the price show where they are ticked. On a low screen they scroll.
func TestAddYoursBoxStays(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	for _, vp := range []viewport{
		{name: "add-stays-1440", width: 1440, height: 900, scale: 1},
		{name: "add-stays-1024", width: 1024, height: 768, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			openAdd(p, s)
			p.click(`label[for="add-game"]`)
			p.fill("#add-link", "https://moss.example.org/play")
			p.click("#add-next")
			p.onStep(2)
			p.fill("#add-name", "Moss Garden")
			p.choosePicture(pictureFile(t, "moss.png", 720, 960))
			p.click(`label[for="add-pool"]`)
			p.click(`label[for="add-paid"]`)
			for _, what := range []string{"#add-box", "#add-tag", "#add-box .cover .lime", "#add-tag .costs"} {
				least := 0.99
				if what == "#add-box" && vp.height < 800 {
					least = 0.75 // the wall ends under the last tick, so the lid is off the screen by then
				}
				if got := eval[float64](p, what, inSight+`(document.querySelector(`+jsString(what)+`))`); got < least {
					t.Errorf("at the last tick %.0f%% of %s is in sight", 100*got, what)
				}
			}
			p.snap("ticks", "")
			p.do("a low screen", chromedp.EmulateViewport(vp.width, 560))
			if got := eval[string](p, "a low screen", `getComputedStyle(document.querySelector("#add .stand")).position`); got != "relative" {
				t.Errorf("on a low screen the box is %s, and its card has no room", got)
			}
			p.finish(s)
		})
	}
}

// TestAddYoursCard: the card under the box is the one that the shelf makes: the title over the whole width,
// the site that the link names, the price, and a grey Play at its foot.
func TestAddYoursCard(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-card", width: 1440, height: 900, scale: 1})
	openAdd(p, s)
	card := func() []string {
		t.Helper()
		return eval[[]string](p, "the card", `(() => { const t = document.getElementById("add-tag"), at = (c) => t.querySelector(c).getBoundingClientRect(), site = t.querySelector(".site");
			return [site.checkVisibility() ? site.textContent : "", String(at(".btn").top >= at(".ln").bottom), String(at(".nm").width > t.clientWidth * 0.85), getComputedStyle(t.querySelector(".btn")).backgroundColor]; })()`)
	}
	const grey = "rgb(192, 192, 192)"
	if got, want := card(), []string{"", "true", "true", grey}; !slices.Equal(got, want) {
		t.Errorf("an empty card is %q, want %q", got, want)
	}
	p.fill("#add-link", "https://Moss.Example.org/play?a=1")
	p.fill("#add-name", "Moss Garden")
	if got, want := card(), []string{"moss.example.org", "true", "true", grey}; !slices.Equal(got, want) {
		t.Errorf("the card is %q, want %q", got, want)
	}
	p.fill("#add-link", "https://"+strings.Repeat("a", 60)+".games.a-studio.example/")
	if got := card(); got[0] != "...games.a-studio.example" {
		t.Errorf("a long site shows as %q", got[0])
	}
	p.finish(s)
}

// TestAddYoursLinks: a link that will not do says why in the first step, before the maker goes through the
// others: one with other letters in it, one that names no public site, and one that starts otherwise.
func TestAddYoursLinks(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-links", width: 1440, height: 900, scale: 1})
	openAdd(p, s)
	const copied, full = "Open the page and copy the link from the address bar.", "Type the full link, such as https://example.org/name"
	p.click(`label[for="add-game"]`)
	for link, want := range map[string]string{
		"https://мох.example.org/":      copied,
		"https://moss.example.org/а б":  copied,
		"https://localhost/x":           full,
		"https://":                      full,
		"http://moss.example.org:8080/": "Type a link that starts with https://",
		"ftp://moss.example.org/":       "Type a link that starts with https://",
		"http://moss.example.org/":      "", // it becomes the https address
		"":                              "Type a link that starts with https://",
		"https://xn--b1ap.example.org/": "",
	} {
		p.fill("#add-link", link)
		p.click("#add-next")
		if want == "" {
			p.onStep(2)
			p.click("#add-back")
			p.onStep(1)
			continue
		}
		p.untilFault("add-link|true|" + want + "|")
	}
	p.finish(s)
}

// TestAddYoursSmallPicture: a picture that is smaller than the front stands on a soft copy of itself, the
// form says so under the field, and the front beside the form is the one that the gateway makes.
func TestAddYoursSmallPicture(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-small", width: 1440, height: 900, scale: 1})
	openAdd(p, s)
	const hint = `document.getElementById("add-picture-hint").textContent`
	usual := eval[string](p, "the hint", hint)
	typeEntry(p, "Moss Garden", pictureFile(t, "wide.png", 600, 315))
	if got := eval[string](p, "the hint", hint); got != "This picture is smaller than the front, so a soft copy of it fills the rest. One of 720 by 960 pixels or more fills the front." {
		t.Errorf("under a small picture stands %q", got)
	}
	points := []image.Point{{5, 5}, {360, 40}, {714, 200}, {360, 300}, {80, 400}, {360, 480}, {700, 700}, {5, 954}, {714, 954}}
	list := make([]string, len(points))
	for i, at := range points {
		list[i] = fmt.Sprint(4 * (720*at.Y + at.X))
	}
	front := eval[[][]int](p, "the front", `(() => { const d = document.querySelector("#add-box canvas").getContext("2d").getImageData(0, 0, 720, 960).data; return [`+strings.Join(list, ",")+`].map((i) => [d[i], d[i + 1], d[i + 2]]); })()`)
	p.snap("front", "")
	p.fill("#add-key", makerKey)
	p.click("#add-accept")
	p.click("#add-next")
	p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here"`, 20*time.Second)
	e, err := s.st.ShowcaseEntryAt(t.Context(), s.entriesOf(t, makerKey)[0].Revision)
	if err != nil {
		t.Fatal(err)
	}
	made, _, err := image.Decode(bytes.NewReader(e.Cover))
	if err != nil {
		t.Fatal(err)
	}
	for i, at := range points {
		c, _ := color.RGBAModel.Convert(made.At(at.X, at.Y)).(color.RGBA)
		for j, v := range []uint8{c.R, c.G, c.B} {
			if d := front[i][j] - int(v); d < -14 || d > 14 {
				t.Errorf("at %v the front is %v and the gateway's cover %v", at, front[i], c)
				break
			}
		}
	}
	if front[0][2] > 90 && front[0][0] < 60 {
		t.Errorf("the corner of a sunny picture is %v, which is blue", front[0])
	}
	p.click("#yours-new")
	p.onStep(1)
	if got := eval[string](p, "the hint", hint); got != usual {
		t.Errorf("for the next entry the hint stays %q", got)
	}
	p.finish(s)
}

// TestAddYoursGone: an entry that was taken down before anybody approved it never stood on the shelf, and the
// page does not say that it did. Sending it again is no change to something that stands.
func TestAddYoursGone(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-gone", width: 390, height: 844, scale: 1, mobile: true})
	answered(t, s, makerKey, "tides", store.EntryAsk, "The link shows an empty page.")
	showYours(p, s, makerKey)
	p.click(`[data-do="remove"]`)
	p.click(`[data-do="yes"]`)
	p.wait("the end", `document.getElementById("yours-title").textContent === "Taken down"`, 10*time.Second)
	if want := []string{"Moss tides | Taken down: It is gone, and you can send it again. | Send it again"}; !slices.Equal(yoursList(p), want) {
		t.Errorf("the page says %q, want %q", yoursList(p), want)
	}
	if got := eval[string](p, "the page's words", `document.getElementById("yours").innerText`); strings.Contains(got, "shelf") || strings.Count(strings.ToLower(got), "taken down") != 2 {
		t.Errorf("the page says %q", got)
	}
	p.click(`[data-do="change"]`)
	p.onStep(1)
	if got := eval[[]string](p, "the form", `["add-title", "add-lede"].map((id) => document.getElementById(id).textContent)`); !slices.Equal(got, []string{"Send it again", "The form asks for the picture again."}) {
		t.Errorf("the form opens with %q", got)
	}

	answered(t, s, makerKey, "lamps", store.EntryDeclined, "It is a shop.")
	showYours(p, s, makerKey)
	p.click(`#yours-list > li:first-child [data-do="change"]`)
	p.onStep(1)
	if got := p.text("#add-asked"); got != "Why we declined itIt is a shop." && got != "Why we declined it\n\nIt is a shop." {
		t.Errorf("the reason stands as %q", got)
	}
	p.finish(s)
}

// TestAddYoursKeepsItsPlace: the window has its height before its style and its script arrive, whichever of
// its two forms the gateway shows, so the page stays where it is as somebody comes near.
func TestAddYoursKeepsItsPlace(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	for _, takes := range []bool{true, false} {
		for _, vp := range []viewport{
			{name: "add-place-1440", width: 1440, height: 900, scale: 1},
			{name: "add-place-1024", width: 1024, height: 768, scale: 1},
			{name: "add-place-768", width: 768, height: 1024, scale: 1},
			{name: "add-place-390", width: 390, height: 844, scale: 1, mobile: true},
			{name: "add-place-320", width: 320, height: 640, scale: 1, mobile: true},
		} {
			s.gw.ShowcaseEntries = takes
			p := newTab(t, vp)
			openShowcase(p, s.origin+"/showcase")
			pause(t.Context(), 300*time.Millisecond)
			const height = `document.querySelector("#add .window-body").getBoundingClientRect().height`
			if !eval[bool](p, "far from the window", `document.getElementById("add").classList.contains("waits")`) {
				t.Fatalf("%s: the window came before anybody was near", vp.name)
			}
			before := eval[float64](p, "the height that is held", height)
			eval[bool](p, "scroll near", `(document.getElementById("add").scrollIntoView({ block: "start" }), true)`)
			p.wait("the window", `!document.getElementById("add").classList.contains("waits")`, 10*time.Second)
			if after := eval[float64](p, "the height it takes", height); after < before-48 || after > before+48 {
				t.Errorf("%s, takes entries %v: the window is %.0f px high and held %.0f", vp.name, takes, after, before)
			}
			p.finish(s)
		}
	}
}
