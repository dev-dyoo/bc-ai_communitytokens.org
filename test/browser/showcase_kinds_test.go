package browser

// The nine categories of the showcase in headless Chrome: the form that follows the category, a key made inside
// it, the tabs with their counts, a shelf that is empty, and each object on the shelf and on its own page.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestKinds ./test/browser/

import (
	"fmt"
	"image/color"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/web"
)

// ofEveryKind is one entry of each category, all of them with the strip or none.
func ofEveryKind(t *testing.T, strip bool) []made {
	t.Helper()
	titles := map[string][3]string{
		"game": {"Tide Pools", "Turn over a stone and see who lives there.", "Ada and Grace"}, "app": {"Rain Clock", "It tells you when to leave the house.", "Bo"},
		"book": {"The Salt Road", "Two sisters walk to the sea, and the sea walks back.", "Ada Moss"}, "blog": {"Letters from the Harbour", "A page a week about boats and people.", "Grace Lee"},
		"music": {"Songs for Slow Trains", "Nine songs and one long tunnel.", "The Night Porters"}, "film": {"The Lamp Keeper", "Twelve minutes, one lighthouse, no words.", "Mei Lin"},
		"art": {"Forty Windows", "Every window of one street, at dusk.", "Noor"}, "interactive": {"Walk the Old Mill", "Open every door and hear who worked there.", "Studio Fern"},
		"other": {"A Map of Smells", "What our town smells like, street by street.", "Class 5B"},
	}
	above := []color.RGBA{{10, 60, 100, 255}, {120, 40, 60, 255}, {30, 90, 60, 255}, {90, 50, 120, 255}, {200, 90, 40, 255}, {20, 20, 60, 255}, {60, 120, 160, 255}, {150, 110, 40, 255}, {90, 90, 110, 255}}
	var list []made
	for i, k := range web.Kinds() {
		m := made{Name: k.Word + "-one", Kind: k.Word, Title: titles[k.Word][0], Line: titles[k.Word][1], By: titles[k.Word][2], Address: "https://" + k.Word + ".example.org/", Made: "Slowly, and with friends.",
			Strip: strip, Paid: i%3 == 2, Cover: dusk(t, 720, 960, above[i], color.RGBA{250, 200, 130, 255}, false)}
		if k.Trailer.Verb != "" {
			m.Trailer = "https://video.example.com/" + k.Word
		}
		if k.Shop.Verb != "" {
			m.Shop = "https://shop.example.com/" + k.Word
		}
		list = append(list, m)
	}
	return list
}

var kindsScreens = []viewport{
	{name: "kinds-1440", width: 1440, height: 900, scale: 1},
	{name: "kinds-1024", width: 1024, height: 768, scale: 1},
	{name: "kinds-768", width: 768, height: 1024, scale: 1},
	{name: "kinds-390", width: 390, height: 844, scale: 2, mobile: true},
	{name: "kinds-320", width: 320, height: 568, scale: 2, mobile: true},
}

// tabWords gives each tab as a visitor sees it, and says of one whose words leave it or are cut.
const tabWords = `[...document.querySelectorAll("[data-show]")].map((b) => {
	const r = b.getBoundingClientRect(), range = document.createRange();
	range.selectNodeContents(b);
	const w = [...range.getClientRects()].filter((c) => c.width);
	const cut = r.left < 0 || r.right > innerWidth + 0.5 || w.some((c) => c.left < r.left || c.right > r.right || c.bottom > r.bottom + 1);
	return b.innerText.trim().split(/\s+/).join(" ") + (cut ? " is cut" : "") + (r.height < 40 ? " is low" : "");
})`

// TestKindsOnTheShelves: at every width each entry stands under its tab as the object that it is, the tabs show
// their counts whole, and links to the stories lead to the books.
func TestKindsOnTheShelves(t *testing.T) {
	skipWithoutBrowser(t)
	for _, strip := range []bool{false, true} {
		s := startShelves(t)
		putOnShelf(t, s, ofEveryKind(t, strip))
		for _, vp := range kindsScreens {
			vp.name = "shelves-of-" + vp.name
			if strip {
				vp.name += "-lit"
			}
			t.Run(vp.name, func(t *testing.T) {
				p := newTab(t, vp)
				look := func(state string) {
					t.Helper()
					for _, f := range append(eval[[]string](p, "faults", pageFaults), eval[[]string](p, "the makers' boxes", guestFaults)...) {
						t.Errorf("%s: %s", state, f)
					}
				}
				openShowcase(p, s.origin+"/showcase")
				loadAll(p)
				p.wait("the counts", `document.querySelector('[data-show="all"] span').textContent !== ""`, 10*time.Second)
				look("the shelves")
				// All of ours are games, but for one app and one film.
				ours, stories := len(web.Entries()), eval[int](p, "the stories", `document.querySelectorAll("#books [data-book]").length`)
				want := []string{fmt.Sprint("Everything ", ours+9+stories), fmt.Sprint("Games ", ours-1), "Apps 2", fmt.Sprint("Books ", 2+stories), "Creative media 6"}
				if vp.width <= 700 {
					want[0], want[4] = strings.Replace(want[0], "Everything", "All", 1), "Media 6"
				}
				// The stories come after the page, and stand before the empty book. A shelf that slides starts at the first.
				if at := eval[float64](p, "the start of the shelf", `document.getElementById("books").scrollLeft`); at != 0 {
					t.Errorf("the shelf of books opens %.0f px along", at)
				}
				if got := eval[[]string](p, "the tabs", tabWords); !slices.Equal(got, want) {
					t.Errorf("the tabs are %q, want %q", got, want)
				}
				if vp.width == 1440 || vp.width == 390 {
					p.snap("everything", "#collection .shop")
				}
				const shown = `[...document.querySelectorAll(".shop .slot[data-entry].guest")].filter((b) => b.checkVisibility()).map((b) => b.dataset.kind).join()`
				for _, c := range [][2]string{{"games", "game"}, {"apps", "app"}, {"books", "blog,book"}, {"media", "other,interactive,art,film,music"}} {
					p.click(`[data-show="` + c[0] + `"]`)
					if got := eval[string](p, "what stands there", shown); got != c[1] {
						t.Errorf("%s shows %q, want %q", c[0], got, c[1])
					}
					look(c[0])
					if eval[bool](p, "the line over it", `document.getElementById("empty").checkVisibility()`) {
						t.Errorf("%s says that it is empty", c[0])
					}
					p.snap(c[0], "")
				}
				if strip || vp.width != 390 && vp.width != 1440 {
					return
				}
				p.do("an old link to the stories", chromedp.Navigate(s.origin+"/showcase?show=stories"))
				p.wait("the books", `document.querySelector('[data-show="books"]').getAttribute("aria-pressed") === "true" && document.getElementById("stories").checkVisibility() && !document.getElementById("games").checkVisibility()`, 10*time.Second)
				p.do("leave the page", chromedp.Navigate("about:blank"))
				p.do("an old link to their place", chromedp.Navigate(s.origin+"/showcase#stories"))
				p.wait("the books in sight", `document.getElementById("stories").getBoundingClientRect().top < innerHeight && document.querySelectorAll("#books [data-book]").length > 0`, 10*time.Second)
				p.finish(s)
			})
		}
	}
}

// TestKindsPages: the page of each category at every width, with its verb and its extra links in sight.
func TestKindsPages(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	putOnShelf(t, s, ofEveryKind(t, true))
	for _, vp := range kindsScreens {
		vp.name = "pages-of-" + vp.name
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, k := range web.Kinds() {
				openShowcase(p, s.origin+"/showcase/"+k.Word+"-one")
				loadAll(p)
				for _, f := range append(eval[[]string](p, "faults", pageFaults), eval[[]string](p, "the box", guestFaults)...) {
					t.Errorf("%s: %s", k.Word, f)
				}
				want := []string{}
				for _, o := range []web.Offer{k.Trailer, k.Shop} {
					if o.Verb != "" {
						want = append(want, o.Verb)
					}
				}
				got := eval[[]string](p, "the extra links", `[...document.querySelectorAll(".extras .btn")].filter((b) => b.checkVisibility() && b.getBoundingClientRect().height > 43).map((b) => b.firstChild.data)`)
				if !slices.Equal(got, want) {
					t.Errorf("%s offers %q, want %q", k.Word, got, want)
				}
				if why := eval[string](p, "the button", playInSight); why != "" && (vp.width == 1440 || vp.width == 390) {
					t.Errorf("%s: its button is off the first screen: %s", k.Word, why)
				}
				if vp.width == 1440 || vp.width == 390 {
					p.snap("page-"+k.Word, "")
					p.snap("page-"+k.Word+"-whole", "main")
				}
			}
			p.finish(s)
		})
	}
}

// TestKindsFirstOnTheShelf: the shelf of creative media holds our film alone until a maker adds to it. It has no line
// for an empty shelf, its count is the 1 that the gateway counted, and the place for a maker's own stands beside it.
func TestKindsFirstOnTheShelf(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	for _, vp := range []viewport{kindsScreens[0], kindsScreens[4]} {
		vp.name = "first-" + vp.name
		p := newTab(t, vp)
		openShowcase(p, s.origin+"/showcase?show=media")
		got := eval[[]string](p, "the shelf", `[document.querySelector('[data-show="media"] span').textContent, [...document.querySelectorAll("#play .slot[data-entry]")].filter((b) => b.checkVisibility()).map((b) => b.dataset.entry).join() + document.getElementById("empty").innerText, document.querySelector("#play .room-for .blank").innerText.trim(), String(document.querySelector("#play .room-for").checkVisibility())]`)
		if want := []string{"1", "first-light", "Your creation here", "true"}; !slices.Equal(got, want) {
			t.Errorf("the shelf says %q, want %q", got, want)
		}
		for _, f := range eval[[]string](p, "faults", pageFaults) {
			t.Error(f)
		}
		p.click(`[data-show="media"]`)
		if got := eval[string](p, "said aloud", `document.getElementById("announce").textContent`); got != "" {
			settles(p, "said aloud", `document.getElementById("announce").textContent === "Creative media: 1."`)
		}
		p.snap("media", "")
		p.click(`[data-show="books"]`)
		eval[bool](p, "to the empty book", `(document.querySelector("#books .room-for").scrollIntoView({ block: "center", inline: "center" }), true)`)
		p.snap("empty-book", "")
		p.click("#books .room-for h3 a")
		p.wait("the form", `document.getElementById("add-form").checkVisibility({ visibilityProperty: true }) && `+atAdd, 10*time.Second)
		p.finish(s)
	}
}

// forGamesAlone are the words that fit a game or an app alone, as web/kinds_test.go has them.
var forGamesAlone = regexp.MustCompile(`(?i)\b(games?|apps?|play|plays|played|level|box|boxes)\b`)

// TestKindsAnAuthor: somebody with a book, a website and no key goes from the first step to the shelf. The form
// speaks of a book, makes the key where they stand, loses nothing they typed, and says no word that is for games
// or apps alone, in a fault and in the thanks too.
func TestKindsAnAuthor(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []viewport{{name: "author-1440", width: 1440, height: 900, scale: 1}, {name: "author-390", width: 390, height: 844, scale: 2, mobile: true}} {
		t.Run(vp.name, func(t *testing.T) {
			s := startAdd(t)
			p := newTab(t, vp)
			// reads looks at what an author sees of the window, without the names of the other categories.
			reads := func(state string) {
				t.Helper()
				text := eval[string](p, "the words", `document.querySelector("#add .window-body").innerText`)
				for _, k := range web.Kinds() {
					text = strings.Replace(text, k.Choice, "", 1)
				}
				if m := forGamesAlone.FindString(text); m != "" {
					t.Errorf("%s: an author reads %q in %q", state, m, text)
				}
				for _, f := range eval[[]string](p, "faults", pageFaults) {
					t.Errorf("%s: %s", state, f)
				}
				if n := eval[int](p, "letters that the pixel font joins", `[...document.querySelectorAll("#add *")].filter((el) => getComputedStyle(el).fontVariantLigatures !== "none").length`); n > 0 {
					t.Errorf("%s: %d parts join f and i into a letter that reads as an A", state, n)
				}
				for _, w := range dimWords(p) {
					t.Errorf("%s: %s stands out too little from what is behind it", state, w)
				}
				p.snap(state, "")
			}
			openAdd(p, s)
			reads("opens")
			p.click("#add-next")
			p.wait("the fault", `document.getElementById("add-kind-bad").textContent === "Choose what you made." && document.activeElement.name === "kind"`, 5*time.Second)
			reads("no-category")
			p.click(`label[for="add-book"]`)
			if got := p.text("#add-kind-bad"); got != "" {
				t.Errorf("after the choice the fault stays: %q", got)
			}
			got := eval[[]string](p, "the box", `[document.querySelector("#add-box .blank span").textContent, document.querySelector("#add-tag .nm").textContent, String(document.getElementById("add-box").classList.contains("as-book")), document.getElementById("add-link-hint").textContent]`)
			if want := []string{"Your book here", "Your book", "true", web.KindOf("book").Where}; !slices.Equal(got, want) {
				t.Errorf("for a book the form shows %q, want %q", got, want)
			}
			reads("book")
			p.fill("#add-link", "ada-moss.example.org/")
			p.click("#add-next")
			p.onStep(2)
			labels := eval[[]string](p, "the labels", `[...document.querySelectorAll('[data-step="2"] label')].filter((l) => l.checkVisibility()).map((l) => l.innerText.trim())`)
			if want := []string{"Title of the book or series", "Short description", "Cover", "Author", "Created with (if you like)", "How it was written (if you like)", "Link to a trailer (if you like)", "Link to buy or read it (if you like)",
				"Community computers helped to write it", "It costs money"}; !slices.Equal(labels, want) {
				t.Errorf("the second step asks for %q, want %q", labels, want)
			}
			p.click("#add-next")
			p.untilFault("add-name|true|Give it a title.|")
			reads("faults")
			p.fill("#add-name", "The Salt Road")
			p.fill("#add-line", "Two sisters walk to the sea.")
			p.fill("#add-by", "Ada Moss")
			p.fill("#add-created", "A pencil and Scrivener")
			p.choosePicture(pictureFile(t, "salt.png", 900, 1200))
			p.wait("the cover", `document.querySelector("#add-box canvas").checkVisibility()`, 5*time.Second)
			p.fill("#add-trailer", "not a link")
			p.click(`label[for="add-pool"]`)
			p.click("#add-next")
			p.untilFault("add-trailer|true|Open the page and copy the link from the address bar.|")
			p.fill("#add-trailer", "video.example.org/salt")
			p.fill("#add-shop", "https://communitytokens.org/salt")
			reads("typed")
			p.click("#add-next")
			p.onStep(3)
			reads("key")

			// They have no key yet, and the form makes one.
			p.click("#add-first-open")
			p.click("#add-first-make")
			p.wait("the fault", `document.getElementById("add-notice-bad").textContent === "Tick this to get a key." && document.activeElement.id === "add-notice"`, 5*time.Second)
			reads("notice")
			p.click("#add-notice")
			p.click("#add-first-make")
			p.wait("the key", `/^ctk_.{10,}/.test(document.getElementById("add-key").value) && document.getElementById("add-new").checkVisibility() && document.activeElement.id === "add-new-says"`, 10*time.Second)
			if got := p.text("#add-new-code"); !strings.HasPrefix(got, "ctk_•") {
				t.Errorf("the page shows the key at once: %q", got)
			}
			p.click("#add-new-show")
			if !eval[bool](p, "the key shown", `document.getElementById("add-new-code").textContent === document.getElementById("add-key").value`) {
				t.Error("Show does not show the key that is in the field")
			}
			p.click("#add-new-show")
			eval[bool](p, "save the key", `(() => {
				const make = URL.createObjectURL, press = HTMLAnchorElement.prototype.click;
				let blob, name;
				URL.createObjectURL = (b) => { blob = b; return make.call(URL, b); };
				HTMLAnchorElement.prototype.click = function () { name = this.download; };
				document.getElementById("add-new-save").click();
				URL.createObjectURL = make;
				HTMLAnchorElement.prototype.click = press;
				blob.text().then((text) => { window.__file = name + "|" + text.includes(document.getElementById("add-key").value); });
				return true;
			})()`)
			settles(p, "the file with the key", `window.__file === "community-tokens-key.txt|true"`)
			reads("key-made")

			p.click("#add-accept")
			p.expect("/api/showcase/entries", http.StatusBadRequest)
			p.click("#add-next")
			p.untilFault("add-shop|true|This link must be on another site: this one is ours.|")
			reads("refused")
			p.fill("#add-shop", "https://books.example.com/salt")
			p.click("#add-next")
			p.onStep(3)
			p.click("#add-next")
			p.wait("the thanks", `document.getElementById("yours-title").textContent === "Thank you, it is here"`, 20*time.Second)
			if !eval[bool](p, "the key still there to save", `!!document.querySelector("#yours #add-new") && document.querySelector("#yours #add-new").checkVisibility()`) {
				t.Error("after sending, the key that was made here can no longer be saved")
			}
			reads("thanks")

			queue, err := s.st.ShowcaseQueue(t.Context())
			if err != nil || len(queue) != 1 {
				t.Fatalf("the queue has %d entries, %v", len(queue), err)
			}
			e := queue[0]
			if got, want := []string{e.Kind, e.Title, e.By, e.Address, e.CreatedWith, e.Trailer, e.Shop}, []string{"book", "The Salt Road", "Ada Moss", "https://ada-moss.example.org/", "A pencil and Scrivener", "https://video.example.org/salt", "https://books.example.com/salt"}; !slices.Equal(got, want) {
				t.Errorf("the queue has %q, want %q", got, want)
			}
			// A change opens as a book again, with both links.
			p.click(`[data-do="change"]`)
			p.onStep(1)
			if got := eval[[]string](p, "the form", `["add-created", "add-trailer", "add-shop"].map((id) => document.getElementById(id).value).concat(document.querySelector('[name="kind"]:checked').value)`); !slices.Equal(got, []string{e.CreatedWith, e.Trailer, e.Shop, "book"}) {
				t.Errorf("the form opens with %q", got)
			}
			reads("change")

			// The key goes with the page.
			eval[bool](p, "leave", `(window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true })), true)`)
			left := eval[string](p, "what is left", `[...document.querySelectorAll("input")].map((i) => i.value).join() + document.documentElement.outerHTML + JSON.stringify([localStorage, sessionStorage])`)
			if regexp.MustCompile(`ctk_[a-z2-7]{10}`).MatchString(left) {
				t.Error("a page that the browser kept still has the key that it made")
			}
			p.finish(s)
		})
	}
}

// TestKindsKeyRefused: when the gateway makes no key, the form says why in plain words and keeps what was typed.
func TestKindsKeyRefused(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "key-refused", width: 390, height: 844, scale: 1, mobile: true})
	openAdd(p, s)
	typeEntry(p, "Moss Garden", pictureFile(t, "moss.png", 720, 960))
	if err := s.st.SetSetting(t.Context(), "keys_paused", "1"); err != nil {
		t.Fatal(err)
	}
	p.expect("/api/keys", http.StatusServiceUnavailable)
	p.click("#add-first-open")
	p.click("#add-notice")
	p.click("#add-first-make")
	p.wait("the reason", `document.getElementById("add-notice-bad").textContent === "New keys are paused for now. A key that you have already still works."`, 5*time.Second)
	if got := eval[string](p, "what was typed", `document.getElementById("add-name").value`); got != "Moss Garden" {
		t.Errorf("the title is %q", got)
	}
	p.snap("paused", "")
	p.finish(s)
}

// TestKindsChooseInTheForm: every category changes the box and the words as it is chosen, and choosing another
// one keeps what was typed.
func TestKindsChooseInTheForm(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	for _, vp := range []viewport{kindsScreens[0], kindsScreens[4]} {
		vp.name = "form-of-" + vp.name
		p := newTab(t, vp)
		openAdd(p, s)
		p.fill("#add-link", "https://moss.example.org/")
		for _, k := range web.Kinds() {
			p.click(`label[for="add-` + k.Word + `"]`)
			got := eval[[]string](p, "the box", `[document.querySelector("#add-box .blank span").textContent, document.querySelector("#add-tag .nm").textContent, document.querySelector("#add-tag .btn").textContent.trim(),
				[...document.getElementById("add-box").classList].filter((c) => c.startsWith("as-")).join(), document.getElementById("add-link").value]`)
			as := "as-" + k.Object
			if k.Object == "box" {
				as = ""
			}
			if want := []string{k.Yours + " here", k.Yours, k.Verb, as, "https://moss.example.org/"}; !slices.Equal(got, want) {
				t.Errorf("%s: the box shows %q, want %q", k.Word, got, want)
			}
			for _, f := range eval[[]string](p, "faults", pageFaults) {
				t.Errorf("%s: %s", k.Word, f)
			}
			p.snap("form-"+k.Word, "")
		}
	}
}
