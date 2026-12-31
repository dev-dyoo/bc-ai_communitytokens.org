package browser

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/web"
)

// The page of questions (ADR 0095) in headless Chrome, served by the gateway itself.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'FAQ' ./test/browser/

const (
	openBooks = `[...document.querySelectorAll(".book")].filter((b) => !b.hasAttribute("hidden")).map((b) => b.dataset.book).join()`
	// heldSigns are the signs held down, on the stands and in the taskbar.
	heldSigns = `[...document.querySelectorAll('.stands [aria-current="true"], .task .parts [aria-current="true"]')].map((a) => a.hash).join()`
	atHand    = `(document.activeElement.id || document.activeElement.hash || document.activeElement.textContent.trim())`
)

// atTop says where the question with this id stands: how far below the top of the screen, and whether its drawer
// is open.
func atTop(p *tab, id string) (top float64, open bool) {
	p.t.Helper()
	got := eval[[]float64](p, "where #"+id+" stands", `(() => { const q = document.getElementById(`+jsString(id)+`); return [q.getBoundingClientRect().top, q.querySelector("details").open ? 1 : 0]; })()`)
	return got[0], got[1] == 1
}

// TestFAQBooks: one book is open at a time, and its stand and the taskbar say so. With the keyboard one goes from
// stand to stand, opens a book and is inside it with the next Tab. Back returns to the book before.
func TestFAQBooks(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "faq-books", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/faq")
	if got := eval[string](p, "the first book", openBooks+` + " " + `+heldSigns); got != "new #new,#new" {
		t.Errorf("at first %q is open and held", got)
	}
	eval[bool](p, "the first stand", `(document.querySelector(".stands a").focus(), true)`)
	p.do("two stands on", chromedp.KeyEvent(kb.Tab), chromedp.KeyEvent(kb.Tab))
	if got := eval[string](p, "the focus", atHand); got != "#share" {
		t.Errorf("two stands on the focus is at %q", got)
	}
	p.do("open it", chromedp.KeyEvent(kb.Enter))
	p.wait("the book on sharing", openBooks+` === "share" && `+heldSigns+` === "#share,#share"`, 3*time.Second)
	p.wait("its window on the screen", `Math.abs(document.getElementById("share").getBoundingClientRect().top) < 60`, 3*time.Second)
	p.do("Tab", chromedp.KeyEvent(kb.Tab))
	if !eval[bool](p, "inside the book", `!!document.activeElement.closest("#share")`) {
		t.Errorf("after the stand the focus goes to %q", eval[string](p, "the focus", atHand))
	}
	p.snap("share", "")
	eval[bool](p, "back", `(history.back(), true)`)
	p.wait("the first book again", openBooks+` === "new" && location.hash === ""`, 3*time.Second)
	for _, id := range []string{"careful", "makers", "code", "new", "share"} {
		p.click(`.task .parts a[href="#` + id + `"]`)
		p.wait("the book "+id+" from the taskbar", openBooks+` === "`+id+`" && `+heldSigns+` === "#`+id+`,#`+id+`"`, 3*time.Second)
	}
	p.finish(s)
}

// TestFAQLinks: a link to one question opens its book and the whole of its answer, and the question stands at the
// top of the screen: from outside, from a list, and from another book. The keyboard goes on from there.
func TestFAQLinks(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	for _, vp := range []viewport{
		{name: "faq-links-1440", width: 1440, height: 900, scale: 1},
		{name: "faq-links-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, c := range []struct{ id, book string }{{"private", "new"}, {"stop", "share"}, {"limits", "code"}, {"children", "careful"}} {
				p.do("leave", chromedp.Navigate("about:blank"))
				openShowcase(p, s.origin+"/faq#"+c.id)
				pause(t.Context(), 400*time.Millisecond) // what loads late has loaded
				if got := eval[string](p, "the book", openBooks); got != c.book {
					t.Errorf("a link to #%s opens %q, want %s", c.id, got, c.book)
				}
				if top, open := atTop(p, c.id); top < -1 || top > 60 || !open {
					t.Errorf("a link to #%s leads to %.0f px below the top, its answer open: %v", c.id, top, open)
				}
				p.snap("came-to-"+c.id, "")
			}
			p.click(`#careful .asks a[href="#safe"]`)
			p.wait("a question of another book", openBooks+` === "share" && `+atHand+` === "safe-asked"`, 3*time.Second)
			p.wait("the question at the top", `Math.abs(document.getElementById("safe").getBoundingClientRect().top) < 60`, 3*time.Second)
			p.click(`#all .asks a[href="#coin"]`)
			p.wait("a question from the last list", openBooks+` === "new" && `+atHand+` === "coin-asked"`, 3*time.Second)
			p.wait("the question at the top", `Math.abs(document.getElementById("coin").getBoundingClientRect().top) < 60`, 3*time.Second)
			p.finish(s)
		})
	}
}

// TestFAQForEars: what a screen reader is told. Each drawer is named after its question, without the plus sign that is
// drawn on it, and the search says how many answers it found, or that there are none.
func TestFAQForEars(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "faq-ears", width: 390, height: 844, scale: 1, mobile: true})
	openShowcase(p, s.origin+"/faq")
	names := func(role string) []string {
		t.Helper()
		tree, err := chromedp.Call(p.ctx, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, n := range tree.Nodes {
			if !n.Ignored && n.Role != nil && n.Name != nil && string(n.Role.Value) == jsString(role) {
				out = append(out, strings.Trim(string(n.Name.Value), `"`))
			}
		}
		return out
	}
	drawers := names("DisclosureTriangle")
	if len(drawers) != 11 {
		t.Errorf("the first book has %d drawers for a screen reader, want 11", len(drawers))
	}
	for _, name := range drawers {
		if !strings.HasPrefix(name, "Tell me more") || !strings.HasSuffix(name, "?") {
			t.Errorf("a drawer is called %q", name)
		}
	}
	for _, c := range []struct{ word, says string }{{"price", "1 answer found."}, {"zebra", "We found none with that word. Try another."}} {
		findsFor(p, c.word)
		if got := eval[string](p, "the live region", `document.querySelector('#find [role="status"]').textContent`); got != c.says {
			t.Errorf("looking for %q says %q, want %q", c.word, got, c.says)
		}
	}
	p.finish(s)
}

// findsFor types what somebody looks for into the search and gives the questions that it finds.
func findsFor(p *tab, text string) []string {
	p.t.Helper()
	return eval[[]string](p, "look for "+text, `(() => { const f = document.getElementById("find-word"); f.value = `+jsString(text)+`; f.dispatchEvent(new Event("input", { bubbles: true }));
		return [...document.querySelectorAll("#find-rows a")].map((a) => a.hash); })()`)
}

// TestFAQFind: people find a question in their own words, the one that is about their word first. A word that
// nobody has is said so. Enter goes to the first answer found, and Escape clears the search.
func TestFAQFind(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "faq-find", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/faq")
	for text, want := range map[string]string{
		"bitcoin": "#coin", "is this a scam": "#coin", "my kids": "#children", "grandchildren": "#children", "bill": "#power", "Is it free?": "#free", "price": "#free",
		"hacker": "#safe", "google": "#kept", "old laptop": "#can-mine", "uninstall": "#stop", "Pâssword": "#lost-key", "homework": "#trust", "curl": "#api", "no answer": "#slow", "embedding": "#model",
		"harassment": "#rules", "bullying": "#rules", "paused": "#slow", "genesis badge": "#get", "first light": "#get",
		// whole sentences: the word that few questions share counts most
		"Is it safe for my kids to use?": "#children", "who are you": "#who", "what is the cost of electricity": "#power", "is this app a virus": "#safe",
		"is this legit": "#coin", "where are the servers": "#who", "is my chat private": "#private", "how do i turn it off": "#stop", "how much money can i make": "#get",
		"how do i get an invite code": "#join", "make a picture": "#do", "is this chatgpt": "#what", "unlimited": "#limits", "will it hurt my computer": "#safe",
	} {
		if got := findsFor(p, text); len(got) == 0 || got[0] != want {
			t.Errorf("%q finds %q, want %s first", text, got, want)
		}
	}
	const says = `document.getElementById("find-count").textContent`
	if got := findsFor(p, "zebra"); len(got) != 0 || eval[string](p, "the count", says) != "We found none with that word. Try another." {
		t.Errorf("a word that nobody has finds %q and says %q", got, eval[string](p, "the count", says))
	}
	if got := findsFor(p, ""); len(got) != 0 || eval[string](p, "the count", says) != "" {
		t.Errorf("an empty search finds %q", got)
	}
	p.typeInto("#find-word", "price")
	p.wait("one answer", says+` === "1 answer found."`, 3*time.Second)
	p.snap("found", "")
	p.do("Escape", chromedp.KeyEvent(kb.Escape))
	p.wait("the search clear", `document.getElementById("find-word").value === "" && document.getElementById("find-rows").hidden && `+atHand+` === "find-word"`, 3*time.Second)
	p.typeInto("#find-word", "bill")
	p.do("Enter", chromedp.KeyEvent(kb.Enter))
	if got := eval[string](p, "the focus", atHand); got != "#power" {
		t.Errorf("Enter goes to %q, want the answer found", got)
	}
	p.do("Enter on it", chromedp.KeyEvent(kb.Enter))
	p.wait("the question open", openBooks+` === "share" && `+atHand+` === "power-asked" && document.getElementById("find-rows").hidden`, 3*time.Second)
	if _, open := atTop(p, "power"); !open {
		t.Error("the question that the search led to is shut")
	}
	p.finish(s)
}

// TestFAQCopyLink: the button of a question copies its address, without what came along after a "?", and tells a
// screen reader so. Where the browser refuses the clipboard, the address stands in the address bar, and the button
// points there.
func TestFAQCopyLink(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "faq-copy", width: 1440, height: 900, scale: 1})
	mayCopy(p, s.origin)
	openShowcase(p, s.origin+"/faq?utm_source=letter")
	p.click("#free .hash")
	p.wait("the button says it", `document.querySelector("#free .hash").firstChild.data === "Link copied" && document.getElementById("announce").textContent === "Link copied"`, 3*time.Second)
	if got, want := clipboard(p), s.origin+"/faq#free"; got != want {
		t.Errorf("the button copies %q, want %q", got, want)
	}
	p.wait("the button as it was", `document.querySelector("#free .hash").firstChild.data === "Copy link"`, 5*time.Second)
	if _, err := chromedp.CallBrowser(p.ctx, cdpbrowser.SetPermission, cdpbrowser.SetPermissionParams{
		Permission: &cdpbrowser.PermissionDescriptor{Name: "clipboard-write"}, Setting: cdpbrowser.PermissionSettingDenied, Origin: s.origin}); err != nil {
		t.Fatal(err)
	}
	p.click("#start .hash")
	p.wait("the way by hand", `document.querySelector("#start .hash").firstChild.data === "See the address bar" && document.getElementById("announce").textContent === "See the address bar" && location.hash === "#start"`, 3*time.Second)
	p.finish(s)
}

// TestFAQWindows: a book that somebody closed comes back from its stand, from the taskbar and from a list, and
// the window of each book fills the screen, rolls up, closes and returns as those of other pages do.
func TestFAQWindows(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "faq-windows", width: 1440, height: 900, scale: 1})
	w := wbOf(p)
	const name = "Share my computer"
	openShowcase(p, s.origin+"/faq#share")
	for _, way := range []string{`.stands a[href="#share"]`, `.task .parts a[href="#share"]`, `#all a[href="#join"]`} {
		w.click("Close", btn(name, "close"))
		w.waitState(name, "closed")
		p.click(way)
		p.wait("the book back by "+way, `document.getElementById("share").checkVisibility() && `+openBooks+` === "share"`, 3*time.Second)
	}
	p.finish(s)
	// TestFrameWindows sees the first book, and these are the others.
	for _, vp := range []viewport{
		{name: "faq-windows-1440", width: 1440, height: 900, scale: 1},
		{name: "faq-windows-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			for _, book := range []string{"careful", "share", "makers", "code"} {
				p.do("leave", chromedp.Navigate("about:blank"))
				openShowcase(p, s.origin+"/faq#"+book)
				frameWindows(p, "/faq#"+book)
			}
		})
	}
}

// TestFAQLimitsHere: the page gives the limits that this gateway sets, and the address of this gateway.
func TestFAQLimitsHere(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "faq-limits", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/faq#limits")
	p.wait("the line with the limits", `!document.querySelector("#limits [data-rate-line]").hidden`, 5*time.Second)
	want := run(p, "the limits of this gateway", chromedp.Evaluate[string](`fetch("/api/site").then((r) => r.json()).then((d) => "On this gateway that is " +
		d.rate_per_minute.toLocaleString("en-CA") + " calls a minute and " + d.rate_per_day.toLocaleString("en-CA") + " a day.")`, chromedp.EvalAwaitPromise))
	if got := p.text("#limits [data-rate-line]"); got != want {
		t.Errorf("the page says %q, want %q", got, want)
	}
	address := "https://gateway." + strings.TrimPrefix(s.origin, "http://") + "/v1"
	if got := p.text("#api .short code"); got != address {
		t.Errorf("a program is sent to %q, want %q", got, address)
	}
	if got := strings.TrimSpace(eval[string](p, "the example", `document.querySelector("#api pre").textContent`)); !strings.HasPrefix(got, "curl "+address+"/chat/completions") {
		t.Errorf("the example calls %q", got)
	}
	p.finish(s)
}

// TestFAQWithoutScripts: every question and its short answer is on the page, the longer answers open, and no button
// does nothing. The search is out of sight.
func TestFAQWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	for _, vp := range []viewport{
		{name: "faq-no-scripts-1440", width: 1440, height: 900, scale: 1},
		{name: "faq-no-scripts-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			scriptsOff(p)
			p.do("open", chromedp.Navigate(s.origin+"/faq"))
			settles(p, "all questions", `document.querySelectorAll(".q[id]").length === 28 && [...document.querySelectorAll(".q[id]")].every((q) => q.querySelector("h3").checkVisibility() && q.querySelector(".short").checkVisibility())`)
			if eval[bool](p, "the search", `document.getElementById("find").checkVisibility()`) {
				t.Error("the search shows, and does nothing without a script")
			}
			if got := eval[[]string](p, "buttons that need a script", `[...document.querySelectorAll("button, input, .hash")].filter((b) => b.checkVisibility() && !b.hasAttribute("popovertarget")).map((b) => b.getAttribute("aria-label") || b.textContent.trim())`); len(got) > 0 {
				t.Errorf("without scripts the page shows %q, which do nothing", got)
			}
			if got := p.text("#limits .short"); !regexp.MustCompile(`On this gateway that is [\d,]+ calls a minute and [\d,]+ a day\.`).MatchString(got) {
				t.Errorf("without scripts the answer on limits reads %q", got)
			}
			p.do("tell me more", chromedp.Click(chromedp.CSS("#power summary")))
			settles(p, "the longer answer", `document.querySelector("#power .more").checkVisibility()`)
			p.snap("page", "")
		})
	}
}

// TestFAQAllOpen: with every book and every answer open the page fits each width, all of it is large enough to read
// and to press, the letters stand out from what is behind them, and no title breaks inside a word. The other tests
// of the frame see the first book alone.
func TestFAQAllOpen(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "faq-all-open", width: 1440, height: 900, scale: 1})
	openAll := func(width int64) {
		p.do("resize", chromedp.EmulateViewport(width, 900))
		openShowcase(p, s.origin+"/faq")
		eval[bool](p, "open all of it", `(document.querySelectorAll(".book").forEach((b) => b.removeAttribute("hidden")), document.querySelectorAll("details").forEach((d) => { d.open = true; }), true)`)
	}
	for _, width := range []int64{320, 360, 390, 430, 700, 701, 768, 800, 801, 960, 961, 1024, 1240, 1241, 1290, 1439, 1440, 1919, 1920, 2560} {
		openAll(width)
		for _, f := range eval[[]string](p, "faults", pageFaults) {
			t.Errorf("at %d px: %s", width, f)
		}
		if got := eval[[]string](p, "titles", brokenTitles); len(got) > 0 {
			t.Errorf("at %d px a title breaks %q inside a word", width, got)
		}
		if got := eval[[]string](p, "low buttons", `innerWidth > 700 ? [] : [...document.querySelectorAll("main .btn, main summary, main .asks a")].filter((b) => b.checkVisibility() && b.getBoundingClientRect().height < 43.5).map((b) => b.textContent.trim().slice(0, 30))`); len(got) > 0 {
			t.Errorf("at %d px %q are lower than 44 px", width, got)
		}
	}
	openAll(1440)
	readable(p, "/faq with all of it open, at 1440 px")
	openAll(390)
	readable(p, "/faq with all of it open, at 390 px")
	p.finish(s)
}

// TestFAQPicturesWhole: a picture may lose up to 14 of its 160 dots on each side, where the drawings keep nothing
// that matters. A dot more, and a word in it is cut. That holds in every book, on old screens and on sharp ones.
func TestFAQPicturesWhole(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	for _, scale := range []float64{1, 1.25, 2, 3} {
		t.Run(fmt.Sprintf("at %g dots to a pixel", scale), func(t *testing.T) {
			p := newTab(t, viewport{name: fmt.Sprintf("faq-whole-%g", scale), width: 1440, height: 900, scale: scale})
			for _, width := range []int64{320, 360, 375, 390, 430, 540, 700, 701, 768, 800, 960, 961, 1024, 1240, 1241, 1280, 1366, 1440, 1536, 1920, 2560} {
				p.do("resize", chromedp.EmulateViewport(width, 900, chromedp.EmulateScale(scale)))
				openShowcase(p, s.origin+"/faq")
				if got := eval[[]string](p, "pictures cut", `(document.querySelectorAll(".book").forEach((b) => b.removeAttribute("hidden")), [...document.querySelectorAll(".pic")].flatMap((f) => {
					const i = f.querySelector("img").getBoundingClientRect(), c = getComputedStyle(f);
					const page = f.getBoundingClientRect().width - parseFloat(c.borderLeftWidth) - parseFloat(c.borderRightWidth);
					const lost = (1 - page / Math.max(i.width, i.height * 16 / 9)) * 160 / 2;
					return lost > 14.05 ? [f.closest(".q").id + " " + lost.toFixed(1)] : [];
				}))`); len(got) > 0 {
					t.Errorf("at %d px these pictures lose more than 14 dots on each side: %q", width, got)
				}
			}
			p.finish(s)
		})
	}
}

// TestFAQMotion: the pictures of the open book move where somebody sees them, and stand on their first frame for
// whoever takes no motion.
func TestFAQMotion(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "faq-motion", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/faq")
	if !eval[bool](p, "the first frames", `[...document.querySelectorAll(".pic img")].every((i) => getComputedStyle(i).objectPosition === "0px 0px" && getComputedStyle(i).animationName === "none")`) {
		t.Error("a picture moves for a visitor who takes no motion")
	}
	motion(p, "no-preference")
	openShowcase(p, s.origin+"/faq")
	const moving = `document.getAnimations().filter((a) => a.playState === "running" && a.effect.target.closest(".pic"))`
	p.wait("the pictures on the screen move, and the others rest", `(() => { const n = `+moving+`.length; return n > 0 && n < 7; })()`, 5*time.Second)
	if got := eval[int](p, "pictures that move in a shut book", moving+`.filter((a) => a.effect.target.closest(".book[hidden]")).length`); got != 0 {
		t.Errorf("%d pictures move in books that are shut", got)
	}
	p.click(".tray .calm")
	p.wait("all of it still", `document.getAnimations().filter((a) => a.playState === "running").length === 0`, 3*time.Second)
	p.click(".tray .calm")
	p.finish(s)
}

// TestWaysToTheFAQ: the head of the landing page has the word on one row with the others, and each way on the other
// pages arrives at the questions.
func TestWaysToTheFAQ(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	s.gw.Chat = web.Chat()
	p := newTab(t, viewport{name: "faq-ways", width: 1440, height: 900, scale: 1})
	for _, width := range []int64{1250, 1279, 1280, 1339, 1340, 1366, 1439, 1440, 1479, 1480, 1919, 1920} {
		p.do("resize", chromedp.EmulateViewport(width, 900))
		openShowcase(p, s.origin+"/")
		if got := eval[string](p, "the head", `(() => {
			const bar = document.getElementById("menubar"), links = [...bar.querySelectorAll("a")], r = links.map((a) => a.getBoundingClientRect());
			if (new Set(r.slice(0, -2).map((b) => Math.round(b.top))).size > 1) return "more than one row";
			if (bar.scrollWidth > bar.clientWidth + 1) return bar.scrollWidth + " px of words in " + bar.clientWidth;
			for (let i = 1; i < r.length - 1; i++) if (r[i].left < r[i - 1].right - 0.5) return links[i].textContent + " lies on the word before it";
			return links.slice(-4, -2).map((a) => a.textContent).join();
		})()`); got != "FAQ,Security" {
			t.Errorf("the head of the landing page at %d px: %s", width, got)
		}
		p.snap(fmt.Sprintf("head-%d", width), "header")
	}
	p.do("resize", chromedp.EmulateViewport(1440, 900))
	openShowcase(p, s.origin+"/messenger")
	p.click(".task .start")
	p.click(`#menu a[href="/faq"]`)
	p.wait("the questions from the messenger", `location.pathname === "/faq" && !!window.CTFrame && `+openBooks+` === "new"`, 10*time.Second)
	openShowcase(p, s.origin+"/faq#start")
	p.click(`#start a[href="/messenger"]`)
	p.wait("the button that the answer names", `location.pathname === "/messenger" && [...document.querySelectorAll("button")].some((b) => b.checkVisibility() && b.textContent.trim() === "Accept & Start Chatting")`, 10*time.Second)
	for _, c := range []struct{ page, way string }{
		{"/", `#menubar a[href="/faq"]`},
		{"/security", `.opening a[href="/faq"]`},
		{"/sysop", `.note a[href="/faq"]`},
		{"/badges", `footer a[href="/faq"]`},
	} {
		openShowcase(p, s.origin+c.page)
		p.click(c.way)
		p.wait("the questions from "+c.page, `location.pathname === "/faq" && !!window.CTFrame && `+openBooks+` === "new"`, 10*time.Second)
	}
	p.finish(s)
}
