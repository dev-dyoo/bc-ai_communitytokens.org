package browser

// The window for makers on /showcase in headless Chrome, against a gateway of the test's own that takes
// entries: the three steps with the box that shows what is typed, a refusal that leads back to its field,
// the picture, the key that stays in memory, and what became of the entries that a key sent.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestAddYours ./test/browser/

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/internal/store"
)

const makerKey = "ctk_maker_of_moss"

// startAdd is the gateway with stories on its shelf, which takes entries and knows the maker's key.
func startAdd(t *testing.T) *site {
	t.Helper()
	s := startShelves(t)
	s.gw.ShowcaseEntries = true
	addKey(t, s, makerKey)
	return s
}

func addKey(t *testing.T, s *site, raw string) {
	t.Helper()
	sum := sha256.Sum256([]byte(raw))
	if err := s.st.InsertKey(t.Context(), store.Key{ID: "key_" + raw[4:], Hash: hex.EncodeToString(sum[:]), Label: raw[4:], CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// openAdd opens the page at the window for makers and waits for the form.
func openAdd(p *tab, s *site) {
	p.t.Helper()
	p.do("leave the page", chromedp.Navigate("about:blank")) // a link to #add alone would load nothing anew
	openShowcase(p, s.origin+"/showcase#add")
	p.wait("the form", `!!document.querySelector("#add-form") && document.querySelector("#add-form").checkVisibility({ visibilityProperty: true }) && !document.querySelector("#add .window-body").inert`, 10*time.Second)
}

// atAdd reports whether the page stands at the top of the window for makers.
const atAdd = `(() => { const r = document.getElementById("add").getBoundingClientRect(); return r.top > 20 && r.top < 160; })()`

// pictureFile writes a picture for the front of a box: a sky, a sea and a sun, w by h pixels.
func pictureFile(t *testing.T, name string, w, h int) string {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(m, m.Rect, image.NewUniform(color.RGBA{R: 250, G: 170, B: 110, A: 255}), image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(0, h*2/3, w, h), image.NewUniform(color.RGBA{R: 30, G: 110, B: 140, A: 255}), image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(w*2/5, h/3, w*3/5, h/3+w/5), image.NewUniform(color.RGBA{R: 255, G: 240, B: 150, A: 255}), image.Point{}, draw.Src)
	var b bytes.Buffer
	var err error
	if strings.HasSuffix(name, ".png") {
		err = png.Encode(&b, m)
	} else {
		err = jpeg.Encode(&b, m, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return textFile(t, name, b.Bytes())
}

func textFile(t *testing.T, name string, body []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, body, 0o600); err != nil { //nolint:gosec // a name of the test's own, in the test's own folder
		t.Fatal(err)
	}
	return path
}

func (p *tab) choosePicture(path string) {
	p.t.Helper()
	p.do("choose "+filepath.Base(path), chromedp.SetUploadFiles(chromedp.CSS("#add-picture"), []string{path}))
}

// fill puts text into a field in one go, as a paste does.
func (p *tab) fill(sel, text string) {
	p.t.Helper()
	eval[bool](p, "fill "+sel, `(() => { const el = document.querySelector(`+jsString(sel)+`); el.value = `+jsString(text)+`;
		el.dispatchEvent(new Event("input", { bubbles: true })); el.dispatchEvent(new Event("change", { bubbles: true })); return true; })()`)
}

// onStep waits until the form shows step n with the focus on its name.
func (p *tab) onStep(n int) {
	p.t.Helper()
	p.wait(fmt.Sprint("step ", n), fmt.Sprintf(`document.getElementById("add-step").textContent === "Step %d of 3" && document.activeElement.tagName === "LEGEND" &&
		[...document.querySelectorAll("#add-form fieldset")].filter((f) => f.checkVisibility()).map((f) => f.dataset.step).join() === "%d"`, n, n), 5*time.Second)
}

// addFault is the fault that the form shows at the field that has the focus, or over the buttons.
func (p *tab) addFault() string {
	p.t.Helper()
	return eval[string](p, "the fault", `(() => {
		const el = document.activeElement, over = document.getElementById("add-bad").textContent;
		const bad = (el.getAttribute("aria-describedby") || "").split(" ").map((id) => document.getElementById(id)).filter((b) => b && b.classList.contains("bad") && b.checkVisibility()).map((b) => b.textContent).join(" ");
		return el.id + "|" + el.getAttribute("aria-invalid") + "|" + bad + "|" + over;
	})()`)
}

// untilFault waits until the form shows this fault.
func (p *tab) untilFault(want string) {
	p.t.Helper()
	for end := time.Now().Add(8 * time.Second); ; pause(p.t.Context(), 50*time.Millisecond) {
		got := p.addFault()
		if got == want {
			return
		}
		if time.Now().After(end) {
			p.t.Fatalf("the form shows the fault %q, want %q", got, want)
		}
	}
}

// typeEntry goes through the first two steps and stops at the key.
func typeEntry(p *tab, title, cover string) {
	p.t.Helper()
	p.click(`label[for="add-game"]`)
	p.fill("#add-link", "https://moss.example.org/play")
	p.click("#add-next")
	p.onStep(2)
	p.fill("#add-name", title)
	p.fill("#add-line", "Grow moss on a wet stone.")
	p.choosePicture(cover)
	p.wait("the picture on the box", `document.querySelector("#add-box canvas").checkVisibility()`, 5*time.Second)
	p.fill("#add-by", "Ada")
	p.click("#add-next")
	p.onStep(3)
}

func (s *site) entriesOf(t *testing.T, key string) []store.ShowcaseEntry {
	t.Helper()
	es, err := s.st.ShowcaseEntriesOf(t.Context(), "key_"+key[4:])
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func (s *site) decide(t *testing.T, revision, state, reason string) {
	t.Helper()
	if _, err := s.st.DecideShowcaseEntry(t.Context(), revision, state, reason, false, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// yoursList is what the list says of each entry: its title, its states, and the buttons on show.
func yoursList(p *tab) []string {
	p.t.Helper()
	return eval[[]string](p, "the list", `[...document.querySelectorAll("#yours-list > li")].map((li) => [li.querySelector("h3").textContent,
		...[...li.querySelectorAll(".states li")].map((s) => s.querySelector("b").textContent + ": " + s.querySelector("bdi").textContent),
		[...li.querySelectorAll(".btn")].filter((b) => b.checkVisibility()).map((b) => b.firstChild.data).join(", ")].join(" | "))`)
}

// dimWords are the lines on the screen that stand out by less than 4.5 to 1, as TestShowcasePagesReadable
// has it.
func dimWords(p *tab) []string {
	p.t.Helper()
	sheet := func(rules string) {
		eval[bool](p, "a sheet of the test's own", `(() => { const s = new CSSStyleSheet(); s.replaceSync(`+jsString(rules)+`); document.adoptedStyleSheets = [s]; return true; })()`)
	}
	// The form scrolls away under the small box and under the help, which have words of their own, so each is listed
	// without the other.
	sheet(".add-side *, .help-card * { visibility: hidden !important; }")
	list := eval[[]words](p, "the words", wordsOnScreen)
	for _, over := range eval[[][]float64](p, "the box and the help", `[["#add .add-side", 6], ["#add .help-card", 0]].map(([sel, more]) => { const s = document.querySelector(sel), r = s.getBoundingClientRect(); return s.checkVisibility() ? [r.left, r.top, r.right, r.bottom + more] : [0, 0, 0, 0]; })`) {
		list = slices.DeleteFunc(list, func(w words) bool {
			return w.X < over[2] && w.X+w.W > over[0] && w.Y < over[3] && w.Y+w.H > over[1]
		})
	}
	sheet(".add-text * { visibility: hidden !important; }")
	list = append(list, eval[[]words](p, "the words on the box", wordsOnScreen)...)
	sheet("* { color: transparent !important; text-shadow: none !important; caret-color: transparent !important; }")
	ground, err := png.Decode(bytes.NewReader(run(p, "the ground", chromedp.CaptureScreenshot())))
	eval[bool](p, "put them back", `(document.adoptedStyleSheets = [], true)`)
	if err != nil || len(list) < 5 {
		p.t.Fatalf("the test sees %d lines of text (%v)", len(list), err)
	}
	var out []string
	for _, w := range list {
		w.X, w.Y, w.W, w.H = w.X*p.vp.scale, w.Y*p.vp.scale, w.W*p.vp.scale, w.H*p.vp.scale // the picture has the screen's own dots
		if d := dim(w, ground); d > 0.1 {
			out = append(out, fmt.Sprintf("%s (%.0f%%)", w.What, 100*d))
		}
	}
	return out
}

// TestAddYoursLooks walks through every step and every state at each width. Everything fits its frame, is
// large enough to read and to press, and has a name.
func TestAddYoursLooks(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	cover := pictureFile(t, "moss-garden.png", 900, 1200)
	for i, vp := range []viewport{
		{name: "add-1440", width: 1440, height: 900, scale: 1},
		{name: "add-1024", width: 1024, height: 768, scale: 1},
		{name: "add-768", width: 768, height: 1024, scale: 1},
		{name: "add-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "add-320", width: 320, height: 568, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			key := fmt.Sprint("ctk_looks_", i)
			addKey(t, s, key)
			looks := func(state string) {
				t.Helper()
				p.snap(state, "")
				for _, f := range eval[[]string](p, "faults", pageFaults) {
					t.Errorf("%s: %s", state, f)
				}
				if got := eval[int64](p, "layout width", `innerWidth`); got != vp.width {
					t.Errorf("%s lays out %d px wide", state, got)
				}
				if small := eval[[]string](p, "targets", `[...document.querySelectorAll("#add :is(.btn, .tick, .kinds label, input:not([type=radio], [type=checkbox]), textarea)")].filter((el) => el.checkVisibility() && !el.closest(".add-side") && el.getBoundingClientRect().height < 43.5).map((el) => (el.id || el.textContent) + " " + el.getBoundingClientRect().height)`); len(small) > 0 {
					t.Errorf("%s: too low for a thumb: %q", state, small)
				}
				for _, w := range dimWords(p) {
					t.Errorf("%s: %s stands out too little from what is behind it", state, w)
				}
				checkNames(t, p)
				at := eval[float64](p, "scroll", `scrollY`)
				p.snap(state+"-whole", "#add")
				eval[bool](p, "scroll back", fmt.Sprintf(`(scrollTo({ top: %f, behavior: "instant" }), true)`, at)) // the picture of all of it moved the page
			}
			openAdd(p, s)
			// The box stands beside the form, or over it where there is no room, and the form has the rest.
			if got := eval[[]bool](p, "the places", `(() => { const [side, text, body] = [".add-side", "#add-form", ".window-body"].map((c) => document.querySelector("#add " + c).getBoundingClientRect());
				return innerWidth > 1000 ? [side.right <= text.left, Math.abs(side.top - text.top) < 12, text.right > body.right - 2] : [side.bottom <= text.top + 1, side.width > body.width - 12, text.width > body.width - 2]; })()`); !slices.Equal(got, []bool{true, true, true}) {
				t.Errorf("the box and the form stand apart as they should: %v", got)
			}
			p.wait("the page at the window that the link leads to", atAdd, 5*time.Second)
			looks("empty")
			p.click(`label[for="add-app"]`)
			p.click("#add-next")
			p.untilFault("add-link|true|Type a link that starts with https://|")
			looks("no-link")
			p.fill("#add-link", "moss.example.org/play")
			p.click("#add-next")
			p.onStep(2)
			looks("step-2")
			p.click("#add-next")
			p.untilFault("add-name|true|Give it a title.|")
			looks("step-2-faults")
			title := fmt.Sprint("Moss Garden ", i+1)
			p.fill("#add-name", title)
			p.fill("#add-line", "Grow moss on a wet stone.")
			p.fill("#add-by", "Ada")
			looks("typed")
			p.choosePicture(cover)
			p.wait("the picture", `document.querySelector("#add-box canvas").checkVisibility()`, 5*time.Second)
			p.click(`label[for="add-pool"]`)
			p.click(`label[for="add-paid"]`)
			if got := eval[[]bool](p, "the strip and the price", `[document.querySelector("#add-box .cover .lime"), document.querySelector("#add-tag .costs")].map((el) => el.checkVisibility())`); !slices.Equal(got, []bool{true, true}) {
				t.Errorf("the box shows the strip and the price: %v", got)
			}
			looks("picture")
			p.click("#add-next")
			p.onStep(3)
			looks("step-3")
			p.fill("#add-key", "ctk_nobody")
			p.click(`#add-accept`)
			p.expect("/api/showcase/entries", http.StatusUnauthorized)
			p.click("#add-next")
			p.untilFault("add-key|true|This gateway does not know this key. Look at it again.|")
			looks("wrong-key")
			p.fill("#add-key", key)
			p.click("#add-next")
			p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here" && document.getElementById("yours").checkVisibility()`, 20*time.Second)
			if !eval[bool](p, "the box", `document.querySelector("#add-tag .nm").textContent === `+jsString(title)+` && !document.querySelector("#add-box canvas").hidden`) {
				t.Error("the box that was sent is gone from the page that says thank you")
			}
			looks("sent")

			// Every state that an entry can have, one of them with a live version under its change.
			for n, state := range []string{store.EntryAsk, store.EntryLive, store.EntryDeclined, store.EntryRemoved, ""} {
				title := []string{"Neighbourhood Tides", "The Extraordinarily Long Name of a Game about Lamps", "Sea Glass", "Old Harbour", "Moss Garden Two"}[n]
				e := store.ShowcaseEntry{Revision: fmt.Sprint("rev_looks_", i, n), Name: fmt.Sprintf("looks-%d-%d", i, n), KeyID: "key_" + key[4:], Kind: "game", Title: title, Line: "A line.",
					Address: "https://moss.example.org/", By: "Ada", State: store.EntryWaiting, ClaimsPool: true, Cover: []byte("x"), CoverType: "image/png", SentAt: time.Now(), IP: fmt.Sprint("192.0.2.", 10*i+n)}
				if err := s.st.SendShowcaseEntry(t.Context(), e, store.DefaultEntryLimits); err != nil {
					t.Fatal(err)
				}
				switch state {
				case "":
				case store.EntryRemoved:
					if err := s.st.RemoveShowcaseEntry(t.Context(), e.Name, "", time.Now()); err != nil {
						t.Fatal(err)
					}
				default:
					s.decide(t, e.Revision, state, "The second level has no way out: a door that opens would do. Tell us when it has one, and we look again.")
				}
				if state == store.EntryLive {
					e.Revision += "b"
					if err := s.st.SendShowcaseEntry(t.Context(), e, store.DefaultEntryLimits); err != nil {
						t.Fatal(err)
					}
				}
			}
			p.click("#yours-new")
			p.onStep(1)
			p.click("#add-sent")
			p.wait("the list", `document.querySelectorAll("#yours-list > li").length === 6`, 10*time.Second)
			looks("states")
			p.click(`#yours-list > li:last-child [data-do="remove"]`)
			looks("sure")
			p.click(`#yours-list > li:last-child [data-do="keep"]`)
			p.click("#yours-other")
			looks("ask-for-key")
			p.expect("/api/showcase/mine", http.StatusUnauthorized)
			p.fill("#yours-key", "ctk_nobody")
			p.click("#yours-show")
			p.wait("the fault", `document.getElementById("yours-key-bad").textContent === "This gateway does not know this key. Look at it again." && document.activeElement.id === "yours-key"`, 5*time.Second)
			looks("ask-wrong-key")
			p.finish(s)
		})
	}
}

// TestAddYoursSends: what a maker typed reaches the queue whole, once, and the key leaves the page in the
// header of the calls alone. The public sees none of it.
func TestAddYoursSends(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-sends", width: 1440, height: 900, scale: 1})
	openAdd(p, s)
	p.click(`label[for="add-game"]`)
	p.fill("#add-link", "moss.example.org/play?a=1")
	p.click("#add-next")
	p.onStep(2)
	const odd = `Moss <b>"Garden"</b> & שלום`
	p.typeInto("#add-name", odd)
	p.typeInto("#add-line", "Grow moss.")
	p.fill("#add-by", "Ada <i>")
	p.fill("#add-created", "Godot & <i>two</i> brushes")
	p.fill("#add-made", "One evening.\n\nTwo mornings.")
	p.click(`label[for="add-pool"]`)
	p.choosePicture(pictureFile(t, "wide.jpg", 2400, 1200))
	p.wait("the picture", `document.querySelector("#add-box canvas").checkVisibility()`, 5*time.Second)
	box := eval[[]string](p, "the box", `[document.querySelector("#add-tag .nm").textContent, document.querySelector("#add-tag .ln").textContent, document.querySelector("#add-tag .btn").textContent.trim(),
		String(document.querySelector("#add-tag .btn").classList.contains("off")), String(document.querySelector("#add-box .cover .lime").checkVisibility()), String(document.querySelectorAll("#add-tag b, #add-tag i").length)]`)
	if want := []string{odd, "Grow moss.", "Play", "false", "true", "0"}; !slices.Equal(box, want) {
		t.Errorf("the box shows %q, want %q", box, want)
	}
	// The middle of a wide picture fills the front: its sky above, its sea below, and none of the navy.
	if got := eval[[]int](p, "the front", `[[5, 5], [715, 5], [5, 955], [715, 955]].map(([x, y]) => document.querySelector("#add-box canvas").getContext("2d").getImageData(x, y, 1, 1).data[0] > 200 ? 1 : 0)`); !slices.Equal(got, []int{1, 1, 0, 0}) {
		t.Errorf("the corners of the front are %v, want sky above and sea below", got)
	}
	p.click("#add-next")
	p.onStep(3)
	p.click("#add-next")
	p.untilFault("add-key|true|Press Make me a key. Or type the key that you have: it starts with ctk_|")
	p.typeInto("#add-key", makerKey)
	p.click("#add-next")
	p.untilFault("add-accept|true|Tick this to send it.|")
	p.do("tick with the keyboard", chromedp.KeyEvent(" "))
	if n := len(s.entriesOf(t, makerKey)); n != 0 {
		t.Fatalf("%d entries arrived before the maker sent any", n)
	}
	eval[bool](p, "press three times", `(["", "", ""].forEach(() => document.getElementById("add-next").click()), true)`)
	p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here" && document.activeElement.id === "yours-title"`, 20*time.Second)

	es := s.entriesOf(t, makerKey)
	if len(es) != 1 {
		t.Fatalf("%d entries arrived, want one", len(es))
	}
	e := es[0]
	got := []string{e.Kind, e.Title, e.Line, e.Address, e.By, e.CreatedWith, e.Made, e.State, fmt.Sprint(e.ClaimsPool, e.Paid)}
	if want := []string{"game", odd, "Grow moss.", "https://moss.example.org/play?a=1", "Ada <i>", "Godot & <i>two</i> brushes", "One evening.\n\nTwo mornings.", "waiting", "true false"}; !slices.Equal(got, want) {
		t.Errorf("the queue has %q, want %q", got, want)
	}
	if want := []string{odd + " | Waiting: We have your link and will open it. | Change it, Take it down"}; !slices.Equal(yoursList(p), want) {
		t.Errorf("the page says %q, want %q", yoursList(p), want)
	}
	if left := eval[string](p, "the key", `[...document.querySelectorAll("input")].map((i) => i.value).join() + document.documentElement.outerHTML + location.href + JSON.stringify([localStorage, sessionStorage]) + document.cookie`); strings.Contains(left, "maker_of_moss") {
		t.Error("the key is left on the page, in its address or in the browser's storage")
	}
	p.mu.Lock()
	for _, u := range p.urls {
		if strings.Contains(u, "maker_of_moss") {
			t.Errorf("the key went out in an address: %s", u)
		}
	}
	p.mu.Unlock()
	res, err := http.Get(s.server + "/showcase") //nolint:noctx // the test's own gateway
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var page bytes.Buffer
	if _, err := page.ReadFrom(res.Body); err != nil || strings.Contains(page.String(), "Grow moss.") {
		t.Errorf("the shelf shows an entry that waits (%v)", err)
	}

	// The key goes with the page, also when the browser keeps the page for the Back button.
	eval[bool](p, "leave", `(window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true })), true)`)
	if !eval[bool](p, "forgotten", `document.getElementById("yours-ask").checkVisibility() && document.querySelectorAll("#yours-list li").length === 0`) {
		t.Error("a page that the browser kept still knows the key")
	}
	p.finish(s)
}

// TestAddYoursRefused: what the gateway refuses leads to the field it is about, in the maker's words, and
// what was typed stays. A refusal that is about no field stands over the buttons.
func TestAddYoursRefused(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	addKey(t, s, "ctk_other")
	cover := pictureFile(t, "moss.png", 720, 960)
	p := newTab(t, viewport{name: "add-refused", width: 390, height: 844, scale: 1, mobile: true})
	for _, status := range []int64{400, 401, 403, 404, 409, 429, 503} {
		p.expect("/api/showcase/entries", status)
	}
	openAdd(p, s)
	typeEntry(p, "Community Tokens Racing", cover)
	p.click("#add-accept")
	p.fill("#add-key", makerKey)
	kept := func(when string) {
		t.Helper()
		got := eval[[]string](p, "what was typed", `["add-link", "add-line", "add-by", "add-key"].map((id) => document.getElementById(id).value).concat(String(document.getElementById("add-accept").checked), String(document.getElementById("add-picture").files.length))`)
		if want := []string{"https://moss.example.org/play", "Grow moss on a wet stone.", "Ada", makerKey, "true", "1"}; !slices.Equal(got, want) {
			t.Errorf("%s the form holds %q, want %q", when, got, want)
		}
	}
	p.click("#add-next")
	p.untilFault("add-name|true|The title must not claim to be Community Tokens or the Economy of Wisdom Foundation.|")
	if got := p.text("#add-step"); got != "Step 2 of 3" {
		t.Errorf("a refusal about the title leaves the form at %q", got)
	}
	kept("after a refusal")

	// A title in Russian letters makes no name for the address, so the form asks for one before it sends.
	p.fill("#add-name", "Мох")
	p.click("#add-next")
	p.untilFault("add-slug|true|Use 3 to 40 small letters, digits or hyphens, with a letter or a digit at each end.|")
	p.fill("#add-slug", "Mokh Sad")
	if err := s.st.SendShowcaseEntry(t.Context(), store.ShowcaseEntry{Revision: "rev_other", Name: "mokh-sad", KeyID: "key_other", Kind: "game", Title: "Mokh", Line: "x", Address: "https://x.example.org/",
		By: "x", State: store.EntryWaiting, SentAt: time.Now(), Cover: []byte("x"), CoverType: "image/png", IP: "192.0.2.1"}, store.DefaultEntryLimits); err != nil {
		t.Fatal(err)
	}
	p.click("#add-next")
	p.onStep(3)
	p.click("#add-next")
	p.untilFault("add-slug|true|This name is taken: choose another name for the entry's address.|")
	kept("after a name that is taken")
	p.fill("#add-slug", "mokh")
	p.click("#add-next")
	p.onStep(3)

	s.gw.ShowcaseEntries = false
	p.click("#add-next")
	p.untilFault("add-next|null||This gateway takes no entries for the showcase. The hub's showcase is at https://communitytokens.org/showcase.")
	s.gw.ShowcaseEntries = true
	p.fill("#add-key", "ctk_nobody")
	p.click("#add-next")
	p.untilFault("add-key|true|This gateway does not know this key. Look at it again.|")
	expires := time.Now().Add(time.Hour)
	sum := sha256.Sum256([]byte("ctk_guest"))
	if err := s.st.InsertKey(t.Context(), store.Key{ID: "key_guest", Hash: hex.EncodeToString(sum[:]), Label: "guest", CreatedAt: time.Now(), ExpiresAt: &expires}); err != nil {
		t.Fatal(err)
	}
	p.fill("#add-key", "ctk_guest")
	p.click("#add-next")
	p.untilFault("add-key|true|This key expires. Use an ordinary key, since you need it again to see the answer.|")

	// Three wait already for this key.
	for i := range 3 {
		if err := s.st.SendShowcaseEntry(t.Context(), store.ShowcaseEntry{Revision: fmt.Sprint("rev_", i), Name: fmt.Sprint("mine-", i), KeyID: "key_maker_of_moss", Kind: "game", Title: fmt.Sprint("Mine ", i), Line: "x",
			Address: "https://x.example.org/", By: "x", State: store.EntryWaiting, SentAt: time.Now(), Cover: []byte("x"), CoverType: "image/png", IP: "192.0.2.2"}, store.DefaultEntryLimits); err != nil {
			t.Fatal(err)
		}
	}
	p.fill("#add-key", makerKey)
	p.click("#add-next")
	p.untilFault("add-next|null||You have 3 entries waiting for an answer. Wait for one, or take one down, which removes its approved version too.")
	kept("at the limit")

	// The connection breaks: the form says so, and the same press works once it is back.
	if err := s.st.RemoveShowcaseEntry(t.Context(), "mine-0", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	offline := func(off bool) {
		p.do("connection", chromedp.Func(func(_ context.Context, _ *chromedp.Target) error { return nil }))
		eval[bool](p, "connection", fmt.Sprintf(`(() => { window.__fetch ||= window.fetch; window.fetch = %v ? () => Promise.reject(new TypeError("gone")) : window.__fetch; return true; })()`, off))
	}
	offline(true)
	p.click("#add-next")
	p.untilFault("add-next|null||Cannot reach the server. Check the connection and try again. What you typed is still here. It may have arrived, and Sent one already? shows whether it did.")
	p.snap("no-connection", "")
	kept("without a connection")
	offline(false)
	p.click("#add-next")
	p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here"`, 20*time.Second)
	if es := s.entriesOf(t, makerKey); !slices.ContainsFunc(es, func(e store.ShowcaseEntry) bool { return e.Name == "mokh" && e.Title == "Мох" }) {
		t.Error("the entry did not arrive under the name that the maker chose")
	}
	p.finish(s)
}

// TestAddYoursPicture: a file that is no picture, damaged or huge is refused before
// anything is sent, by what is in it. The next good one takes the fault away.
func TestAddYoursPicture(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-picture", width: 768, height: 1024, scale: 1})
	openAdd(p, s)
	p.click(`label[for="add-game"]`)
	p.fill("#add-link", "https://moss.example.org/play")
	p.click("#add-next")
	p.onStep(2)
	good := pictureFile(t, "good.png", 200, 100)
	raw, err := os.ReadFile(good) //nolint:gosec // the test wrote it
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, want string }{
		{textFile(t, "text.png", []byte("not a picture, whatever its name says")), "This file does not open as a picture. Choose a PNG or a JPEG."},
		{textFile(t, "cut.png", raw[:40]), "The picture is damaged. Save it again as a PNG or a JPEG."},
		{textFile(t, "huge.png", append(slices.Clone(raw), make([]byte, 50<<20)...)), "The picture is over 50 MB. Save a smaller one."},
	} {
		p.choosePicture(c.file)
		p.wait("the fault of "+filepath.Base(c.file), `document.getElementById("add-picture-bad").textContent === `+jsString(c.want)+` && document.getElementById("add-picture-bad").checkVisibility() &&
			document.getElementById("add-picture").files.length === 0 && document.getElementById("add-picture").getAttribute("aria-invalid") === "true"`, 15*time.Second)
		if eval[bool](p, "the front", `document.querySelector("#add-box canvas").checkVisibility()`) {
			t.Errorf("%s stands on the box", filepath.Base(c.file))
		}
	}
	p.choosePicture(good)
	p.wait("the good one", `document.querySelector("#add-box canvas").checkVisibility() && !document.getElementById("add-picture-bad").checkVisibility() && !document.getElementById("add-picture").hasAttribute("aria-invalid")`, 5*time.Second)
	// It is smaller than the front, so it stands in the middle as it is, on a darker copy of its sky and its sea.
	if got := eval[[]int](p, "the front", `[[10, 10], [259, 440], [260, 431], [459, 528], [460, 440]].map(([x, y]) => { const d = document.querySelector("#add-box canvas").getContext("2d").getImageData(x, y, 1, 1).data; return d[0] > 100 && d[0] < 160 && d[2] < 90 ? 0 : 1; })`); !slices.Equal(got, []int{0, 0, 1, 1, 0}) {
		t.Errorf("a small picture stands on the front as %v", got)
	}
	// The same file again after a fault, and none at all.
	p.choosePicture(textFile(t, "text.jpg", []byte("text")))
	p.wait("the fault", `document.getElementById("add-picture-bad").checkVisibility() && !document.querySelector("#add-box canvas").checkVisibility()`, 5*time.Second)
	p.fill("#add-name", "Moss")
	p.fill("#add-line", "Moss.")
	p.fill("#add-by", "Ada")
	p.click("#add-next")
	p.untilFault("add-picture|true|This file does not open as a picture. Choose a PNG or a JPEG.|")
	p.finish(s)
}

// TestAddYoursAnswers: the maker comes back with the key, reads the reason, changes the entry with the
// form filled in, sees the approved box beside the change that waits, and takes it down with a second
// press.
func TestAddYoursAnswers(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	cover := pictureFile(t, "moss.png", 720, 960)
	p := newTab(t, viewport{name: "add-answers", width: 390, height: 844, scale: 1, mobile: true})
	openAdd(p, s)
	typeEntry(p, "Moss Garden", cover)
	p.fill("#add-key", makerKey)
	p.click("#add-accept")
	p.click("#add-next")
	p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here"`, 20*time.Second)
	const reason = "The link shows an empty page.\nLook at <b>it</b>."
	s.decide(t, s.entriesOf(t, makerKey)[0].Revision, store.EntryAsk, reason)

	openAdd(p, s)
	p.click("#add-sent")
	p.wait("the field for the key", `document.getElementById("yours-key").checkVisibility() && document.activeElement.id === "yours-title"`, 5*time.Second)
	p.typeInto("#yours-key", makerKey+"\r")
	p.wait("the answer", `document.querySelectorAll("#yours-list > li").length === 1`, 10*time.Second)
	if want := []string{"Moss Garden | To change: " + reason + " | Change it, Take it down"}; !slices.Equal(yoursList(p), want) {
		t.Errorf("the page says %q, want %q", yoursList(p), want)
	}
	p.click(`[data-do="change"]`)
	p.onStep(1)
	filled := eval[[]string](p, "the form", `["add-link", "add-name", "add-slug", "add-line", "add-by", "add-key"].map((id) => document.getElementById(id).value).concat(document.querySelector("#add-asked bdi").textContent, document.getElementById("add-title").textContent, String(document.getElementById("add-accept").checked))`)
	if want := []string{"https://moss.example.org/play", "Moss Garden", "moss-garden", "Grow moss on a wet stone.", "Ada", makerKey, reason, "Change what you sent", "false"}; !slices.Equal(filled, want) {
		t.Errorf("the form opens with %q, want %q", filled, want)
	}
	p.snap("change", "")
	p.click("#add-next")
	p.onStep(2)
	p.click("#add-next")
	p.untilFault("add-picture|true|Choose a picture for the front.|")
	p.choosePicture(cover)
	p.fill("#add-name", "Moss Grove")
	p.fill("#add-slug", "moss-grove")
	p.click("#add-next")
	p.onStep(3)
	p.click("#add-accept")
	p.click("#add-next")
	p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here"`, 20*time.Second)
	// The entry went on under its new name, so the old one is no entry that was taken down.
	if want := []string{"Moss Grove | Waiting: We have your link and will open it. | Change it, Take it down"}; !slices.Equal(yoursList(p), want) {
		t.Errorf("after the change the page says %q, want %q", yoursList(p), want)
	}
	for _, e := range s.entriesOf(t, makerKey) {
		if e.State == store.EntryWaiting {
			s.decide(t, e.Revision, store.EntryLive, "")
		}
	}

	// A change to the approved one: its name stays, and the box on the shelf does too.
	p.click("#yours-new")
	p.onStep(1)
	p.click("#add-sent")
	p.wait("the answer", `document.querySelector("#yours-list .states b")?.textContent === "On the shelf"`, 10*time.Second)
	if want := []string{"Moss Grove | On the shelf: We looked at it, and it is up. | Change it, Take it down, See its page"}; !slices.Equal(yoursList(p), want) {
		t.Errorf("once approved the page says %q, want %q", yoursList(p), want)
	}
	if got := eval[string](p, "its page", `document.querySelector('[data-do="look"]').getAttribute("href")`); got != "/showcase/moss-grove" {
		t.Errorf("See its page leads to %s", got)
	}
	p.click(`[data-do="change"]`)
	p.onStep(1)
	p.click("#add-next")
	p.onStep(2)
	if eval[bool](p, "the name", `document.getElementById("add-slug").checkVisibility()`) {
		t.Error("the form offers another name for an approved entry, which keeps its own")
	}
	p.choosePicture(cover)
	p.fill("#add-line", "Grow moss on two stones.")
	p.click("#add-next")
	p.onStep(3)
	p.click("#add-accept")
	p.click("#add-next")
	p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here"`, 20*time.Second)
	if want := []string{"Moss Grove | Waiting: We have your change. What is on the shelf stays as it is until we approve it. | On the shelf: We looked at it, and it is up. | Change it, Take it down, See its page"}; !slices.Equal(yoursList(p), want) {
		t.Errorf("with a change on its way the page says %q, want %q", yoursList(p), want)
	}

	// One press asks, and the second one takes it down.
	p.click(`[data-do="remove"]`)
	if got := eval[string](p, "the focus", `document.activeElement.dataset.do`); got != "keep" {
		t.Errorf("after the first press the focus is on %q, want keep", got)
	}
	p.click(`[data-do="keep"]`)
	if got := eval[string](p, "the focus", `document.activeElement.dataset.do`); got != "remove" || !slices.ContainsFunc(s.entriesOf(t, makerKey), func(e store.ShowcaseEntry) bool { return e.State == store.EntryLive }) {
		t.Errorf("Keep it leaves the focus on %q and took the entry down", got)
	}
	p.click(`[data-do="remove"]`)
	p.click(`[data-do="yes"]`)
	p.wait("the end", `document.getElementById("yours-title").textContent === "Taken down" && document.activeElement.id === "yours-title"`, 10*time.Second)
	if want := []string{"Moss Grove | Taken down: It is gone, and you can send it again. | Send it again"}; !slices.Equal(yoursList(p), want) {
		t.Errorf("after it was taken down the page says %q, want %q", yoursList(p), want)
	}
	if slices.ContainsFunc(s.entriesOf(t, makerKey), func(e store.ShowcaseEntry) bool { return e.State == store.EntryLive || e.State == store.EntryWaiting }) {
		t.Error("a version of the entry still stands")
	}
	p.finish(s)
}

// TestAddYoursLoadsLate: the form's style and script stay away until somebody comes near the window. With
// scripts off the page says that the form needs them, and one that does not arrive says what to do.
func TestAddYoursLoadsLate(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	const asked = `performance.getEntriesByType("resource").map((e) => new URL(e.name).pathname).filter((n) => n.startsWith("/showcase-add")).sort().join()`
	p := newTab(t, viewport{name: "add-late", width: 390, height: 844, scale: 1, mobile: true})
	openShowcase(p, s.origin+"/showcase")
	pause(t.Context(), 500*time.Millisecond)
	if got := eval[string](p, "what was fetched", asked); got != "" {
		t.Errorf("the first screen fetches %s", got)
	}
	height := `document.documentElement.scrollHeight`
	before := eval[float64](p, "the height of the page", height)
	eval[bool](p, "scroll near", `(document.getElementById("add").scrollIntoView({ block: "start" }), true)`)
	p.wait("the form", `document.getElementById("add-form").checkVisibility({ visibilityProperty: true })`, 10*time.Second)
	if after := eval[float64](p, "the height with the form", height); after < before-60 || after > before+60 {
		t.Errorf("the form's arrival makes the page %.0f px high, and it was %.0f", after, before)
	}
	if got := eval[string](p, "what was fetched", asked); got != "/showcase-add.css,/showcase-add.js" {
		t.Errorf("near the window the page fetched %q", got)
	}
	p.finish(s)

	q := newTab(t, viewport{name: "add-no-script", width: 1440, height: 900, scale: 1})
	q.do("scripts off", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: true})
		return err
	}))
	q.do("open the page", chromedp.Navigate(s.origin+"/showcase#add"))
	if got := q.text("#add noscript .lede, #add .lede"); got != "The form needs JavaScript." {
		t.Errorf("without scripts the window says %q", got)
	}
	// It stands beside the box, where the form would.
	if got := eval[[]bool](q, "the places", `(() => { const side = document.querySelector("#add .add-side").getBoundingClientRect(), text = document.querySelector("#add noscript .add-text").getBoundingClientRect(); return [side.left < text.left, side.right <= text.left, Math.abs(side.top - text.top) < 20]; })()`); !slices.Equal(got, []bool{true, true, true}) {
		t.Errorf("without scripts the words stand beside the box: %v", got)
	}
	q.snap("window", "#add")

	r := newTab(t, viewport{name: "add-no-arrival", width: 390, height: 844, scale: 1, mobile: true})
	r.do("the script gets lost", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetBlockedURLs, network.SetBlockedURLsParams{URLPatterns: []*network.BlockPattern{{URLPattern: s.origin + "/showcase-add.js", Block: true}}})
		return err
	}))
	openShowcase(r, s.origin+"/showcase#add")
	r.wait("the line that says so", `document.getElementById("add-late").checkVisibility({ visibilityProperty: true }) && !document.getElementById("add-form").checkVisibility() && !document.querySelector("#add .window-body").inert`, 10*time.Second)
	r.wait("the page at the window that the link leads to", atAdd, 5*time.Second)
	r.snap("window", "")
}

// TestAddYoursWindow: the window has the site's three buttons. Closed it takes its awning along, and a link
// to it brings it back. Maximized it fills the screen and all of the form can be reached. A gateway that
// takes no entries has the same window with a link to the one that does.
func TestAddYoursWindow(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-window", width: 1440, height: 900, scale: 1})
	openAdd(p, s)
	p.click("#add .tb-close")
	if !eval[bool](p, "closed", `!document.querySelector(".awning.amber").checkVisibility() && !document.getElementById("add").checkVisibility() && document.querySelectorAll(".task .reopen").length === 1`) {
		t.Error("the closed window left its awning, or no button")
	}
	eval[bool](p, "follow a link to it", `(() => { const a = document.createElement("a"); a.href = "#add"; document.getElementById("main").append(a); a.click(); a.remove(); return true; })()`)
	if !eval[bool](p, "back", `document.getElementById("add-form").checkVisibility() && document.querySelector(".awning.amber").checkVisibility()`) {
		t.Error("a link to the window does not bring it back")
	}
	p.click(`label[for="add-game"]`)
	p.fill("#add-link", "https://moss.example.org/")
	p.click("#add-next")
	p.onStep(2)
	p.click("#add .tb-max")
	p.click("label[for=add-paid]")
	// It fills the screen down to the taskbar, which is 52 px high.
	if got := eval[string](p, "maximized", `(() => { const r = document.getElementById("add").getBoundingClientRect(), t = document.getElementById("add-paid").getBoundingClientRect();
		const over = document.elementFromPoint(t.x + 5, t.y + 5); return [r.x, r.y, r.width, r.height].map(Math.round) + "|" + over.id + "|" + document.getElementById("add-paid").checked; })()`); got != "0,0,1440,848|add-paid|true" {
		t.Errorf("the maximized window is %q", got)
	}
	p.snap("max", "")
	p.do("press Escape", chromedp.KeyEvent("\x1b"))
	if got := eval[string](p, "what was typed", `document.getElementById("add-link").value`); got != "https://moss.example.org/" {
		t.Errorf("after all of that the link is %q", got)
	}
	p.finish(s)

	s.gw.ShowcaseEntries = false
	for _, vp := range []viewport{{name: "add-hub-1440", width: 1440, height: 900, scale: 1}, {name: "add-hub-390", width: 390, height: 844, scale: 1, mobile: true}} {
		q := newTab(t, vp)
		openShowcase(q, s.origin+"/showcase#add")
		q.wait("the link", `!!document.querySelector("#add .add-text a") && document.querySelector("#add .add-text a").checkVisibility() && !document.querySelector("#add .window-body").inert`, 10*time.Second)
		if got := eval[string](q, "where it leads", `document.querySelector("#add .add-text a").href + " " + performance.getEntriesByType("resource").some((e) => e.name.includes("showcase-add.js"))`); got != "https://communitytokens.org/showcase#add false" {
			t.Errorf("the window leads to %q", got)
		}
		for _, f := range eval[[]string](q, "faults", pageFaults) {
			t.Error(f)
		}
		q.snap("window", "#add")
		q.finish(s)
	}
}

// TestAddYoursByKeyboard: the whole form goes with the keyboard alone. Each step starts at its name, the
// arrows choose the category, Enter goes on, and Tab meets the fields in the order they stand.
func TestAddYoursByKeyboard(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "add-keyboard", width: 1440, height: 900, scale: 1})
	openAdd(p, s)
	eval[bool](p, "start before the form", `(document.querySelector("#add .tb-close").focus(), true)`)
	keys := func(s string) { p.do("press keys", chromedp.KeyEvent(s)) }
	on := func(id string) {
		t.Helper()
		if got := eval[string](p, "the focus", `document.activeElement.id || document.activeElement.textContent.trim()`); got != id {
			t.Fatalf("the focus is on %q, want %q", got, id)
		}
	}
	keys("\t")
	on("help-open")
	keys("\t")
	on("add-game")
	keys(kb.ArrowDown)
	on("add-app")
	if !eval[bool](p, "an app", `document.getElementById("add-app").checked && document.querySelector("#add-box .blank span").textContent === "Your app here"`) {
		t.Error("the arrow does not choose the app")
	}
	keys("\t")
	on("add-link")
	keys("https://moss.example.org/\r")
	p.onStep(2)
	for _, id := range []string{"add-name", "add-line", "add-picture", "add-by", "add-created", "add-made", "add-pool", "add-paid", "add-sent", "add-back", "add-next"} {
		keys("\t")
		on(id)
	}
	keys("\r")
	p.untilFault("add-name|true|Give it a title.|")
	keys("Moss Garden\tGrow moss.\t")
	p.choosePicture(pictureFile(t, "moss.png", 720, 960))
	p.wait("the picture", `document.querySelector("#add-box canvas").checkVisibility()`, 5*time.Second)
	p.wait("the news of it", `document.getElementById("announce").textContent === "The picture is in its place."`, 5*time.Second)
	eval[bool](p, "back to the picture", `(document.getElementById("add-picture").focus(), true)`)
	keys("\tAda")
	p.enter() // to the next field, and from a tick to the next step
	on("add-created")
	keys("\t\t\t")
	on("add-paid")
	keys("\r")
	p.onStep(3)
	keys("\t" + makerKey + "\t")
	on("add-first-open")
	keys("\t ")
	on("add-accept")
	keys("\r") // in a tick, too, Enter sends
	p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here" && document.activeElement.id === "yours-title"`, 20*time.Second)
	if es := s.entriesOf(t, makerKey); len(es) != 1 || es[0].Kind != "app" || es[0].Title != "Moss Garden" {
		t.Errorf("the queue has %d entries", len(es))
	}
	p.finish(s)
}

// TestAddYoursOddWords: the longest words that the gateway takes stay inside the box and its card, and the
// form counts them as the gateway does: letters and pictures, whatever they take to store. While an entry
// is on its way the form says so and its fields rest.
func TestAddYoursOddWords(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	for _, vp := range []viewport{{name: "add-odd-1440", width: 1440, height: 900, scale: 1}, {name: "add-odd-390", width: 390, height: 844, scale: 2, mobile: true}} {
		p, key := newTab(t, vp), "ctk_of_"+vp.name
		addKey(t, s, key)
		openAdd(p, s)
		p.click(`label[for="add-game"]`)
		p.fill("#add-link", "https://moss.example.org/")
		p.click("#add-next")
		p.onStep(2)
		p.choosePicture(pictureFile(t, "moss.png", 720, 960))
		p.wait("the picture", `document.querySelector("#add-box canvas").checkVisibility()`, 5*time.Second)
		p.fill("#add-by", strings.Repeat("🦎", 60))
		p.fill("#add-line", strings.Repeat("Щ", 141))
		p.fill("#add-created", strings.Repeat("Ю", 61))
		p.fill("#add-name", vp.name[len(vp.name)-4:]+strings.Repeat("W", 56))
		if got := eval[[]string](p, "the counts", `["add-name", "add-line", "add-by", "add-created", "add-made"].map((id) => document.getElementById(id).closest(".field").querySelector(".count").textContent)`); !slices.Equal(got, []string{"60 of 60", "141 of 140", "60 of 60", "61 of 60", ""}) {
			t.Errorf("the counts are %q", got)
		}
		p.click("#add-next")
		p.untilFault("add-line|true|This line must be 140 characters or fewer. This has 141.|")
		for _, f := range eval[[]string](p, "faults", pageFaults) {
			t.Errorf("%s: %s", vp.name, f)
		}
		p.snap("long", "")
		p.fill("#add-picture", "") // as a visitor who opens the list of files and chooses none
		p.wait("the title on the front", `document.querySelector("#add-box .titled").checkVisibility()`, 5*time.Second)
		if got := eval[bool](p, "the title in its frame", `(() => { const t = document.querySelector("#add-box .titled bdi").getBoundingClientRect(), f = document.querySelector("#add-box .cover").getBoundingClientRect(); return t.right <= f.right + 1 && t.bottom <= f.bottom + 1; })()`); !got {
			t.Errorf("%s: a long title leaves the front of the box", vp.name)
		}
		p.snap("long-title", "")
		p.fill("#add-line", "Moss.")
		p.choosePicture(pictureFile(t, "moss.png", 720, 960))
		p.click("#add-next")
		p.untilFault("add-created|true|This line must be 60 characters or fewer. This has 61.|")
		p.fill("#add-created", strings.Repeat("Ю", 60))
		p.click("#add-next")
		p.onStep(3)
		p.fill("#add-key", key)
		p.click("#add-accept")
		eval[bool](p, "a slow connection", `(() => { const go = window.fetch; window.fetch = () => new Promise((done) => {
			window.fetch = go;
			window.__answer = () => done(new Response('{"error":{"message":"the gateway is busy with other pictures: try again in a moment"}}', { status: 503 }));
		}); return true; })()`)
		p.do("press Enter", chromedp.KeyEvent("\r"))
		p.wait("the form at rest", `document.getElementById("add-next").textContent === "Sending" && document.querySelector('[data-step="3"]').inert && document.activeElement.id === "add-next" && document.getElementById("announce").textContent === "Sending."`, 5*time.Second)
		p.snap("sending", "")
		eval[bool](p, "press again", `(document.getElementById("add-next").click(), true)`)
		eval[bool](p, "the gateway is busy", `(window.__answer(), true)`)
		p.untilFault("add-next|null||The gateway is busy with other pictures. Try again in a moment.")
		if !eval[bool](p, "the words in sight", `(() => { const r = document.getElementById("add-bad").getBoundingClientRect(), n = document.getElementById("add-next").getBoundingClientRect(); return r.top > 146 && n.bottom < document.querySelector("nav.task").getBoundingClientRect().top; })()`) {
			t.Errorf("%s: the answer or the button to press again is off the screen", vp.name)
		}
		p.snap("busy", "")
		if n := len(s.entriesOf(t, key)); n != 0 {
			t.Errorf("%d entries arrived while the gateway was busy", n)
		}
		p.click("#add-next")
		p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here"`, 20*time.Second)
	}
}
