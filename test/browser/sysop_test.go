package browser

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/web"
)

// deskShots puts the pictures of a tab beside those of the other tabs of the welcome desk.
func deskShots(p *tab) {
	p.t.Helper()
	p.dir = filepath.Join(p.dir, "welcome-desk")
	if err := os.MkdirAll(p.dir, 0o750); err != nil {
		p.t.Fatal(err)
	}
}

// openSysop opens the reception desk and waits until its script is there.
func openSysop(p *tab, address string) {
	p.t.Helper()
	openShowcase(p, address)
	p.wait("the letter", `document.querySelector("#letter [data-mail]").href.includes("&body=")`, 10*time.Second)
}

// scripting turns the pages' scripts off, as some visitors do, or on.
func scripting(on bool) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: !on})
		return err
	})
}

// mayCopy lets the pages at origin write to the clipboard and the test read it.
func mayCopy(p *tab, origin string) {
	p.t.Helper()
	for _, perm := range []string{"clipboard-read", "clipboard-write"} {
		if _, err := chromedp.CallBrowser(p.ctx, cdpbrowser.SetPermission, cdpbrowser.SetPermissionParams{
			Permission: &cdpbrowser.PermissionDescriptor{Name: perm}, Setting: cdpbrowser.PermissionSettingGranted, Origin: origin}); err != nil {
			p.t.Fatal(err)
		}
	}
}

func clipboard(p *tab) string {
	p.t.Helper()
	return run(p, "clipboard", chromedp.Evaluate[string](`navigator.clipboard.readText()`, chromedp.EvalAwaitPromise))
}

// mailOf takes apart the mail link in root: its address, subject and body.
func mailOf(p *tab, root string) (to, subject, body string) {
	p.t.Helper()
	link := eval[string](p, "the mail link", `document.querySelector(`+jsString(root+" [data-mail]")+`).getAttribute("href")`)
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "mailto" {
		p.t.Fatalf("the mail link is %q: %v", link, err)
	}
	if strings.Contains(link, "+") {
		p.t.Errorf("the mail link writes a space as +, which a mail program shows: %q", link)
	}
	q := u.Query()
	return u.Opaque, q.Get("subject"), q.Get("body")
}

// stayHere keeps a press on a mail link from asking the computer for its mail program.
const stayHere = `(document.addEventListener("click", (e) => { if (e.target.closest('a[href^="mailto:"]')) e.preventDefault(); }), true)`

// noCopy makes the browser refuse to copy, as it does on an address without https.
const noCopy = `(navigator.clipboard.writeText = () => Promise.reject(new DOMException("refused", "NotAllowedError")), true)`

// TestSysopLooks: at every width the page fits the screen, everything on it is large enough to read and to
// press, and the sign and the topics are there without scrolling.
func TestSysopLooks(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	for _, vp := range []viewport{
		{name: "sysop-1920", width: 1920, height: 1080, scale: 1},
		{name: "sysop-1440", width: 1440, height: 900, scale: 1},
		{name: "sysop-1280", width: 1280, height: 720, scale: 1},
		{name: "sysop-1024", width: 1024, height: 768, scale: 1},
		{name: "sysop-768", width: 768, height: 1024, scale: 1},
		{name: "sysop-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "sysop-320", width: 320, height: 568, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			deskShots(p)
			openSysop(p, s.origin+"/sysop")
			p.snap("first", "")
			for _, f := range eval[[]string](p, "faults", pageFaults) {
				t.Error(f)
			}
			checkPage(t, p)
			if low := eval[[]string](p, "targets", `[...document.querySelectorAll("main :is(.btn, .topics label, textarea)")].filter((el) => el.checkVisibility() && el.getBoundingClientRect().height < 43.5).map((el) => el.textContent.trim() + " " + el.getBoundingClientRect().height)`); len(low) > 0 {
				t.Errorf("too low for a thumb: %q", low)
			}
			for _, sel := range []string{"#sysop-title", ".who", `label[for="topic-technical"]`, `label[for="topic-other"]`} {
				if vp.width == 320 && sel == `label[for="topic-other"]` {
					continue // the smallest phone shows the head of the menu
				}
				if !eval[bool](p, sel, `(() => { const r = document.querySelector(`+jsString(sel)+`).getBoundingClientRect(); return r.top >= 0 && r.bottom <= document.querySelector("nav.task").getBoundingClientRect().top; })()`) {
					t.Errorf("%s is not on the first screen", sel)
				}
			}
			// The lamp stands beside the terminal or under it, in sight.
			if got := eval[string](p, "the lamp", `(() => { const t = document.querySelector(".shell").getBoundingClientRect(), r = document.querySelector(".desk-lamp").getBoundingClientRect();
				return r.width < 60 || r.left < 0 ? "is cut" : r.left < t.right && r.right > t.left && r.top < t.bottom && r.bottom > t.top ? "stands behind the terminal" : ""; })()`); got != "" {
				t.Errorf("the lamp %s", got)
			}
			p.click(`label[for="topic-feedback"]`)
			p.fill("#letter-text", "The clock on the dashboard stands still.\nI use a phone.")
			eval[bool](p, "no copying", noCopy)
			p.click(`#letter [data-take="address"]`)
			p.wait("the words for a browser that does not copy", `document.querySelector("#letter [data-told]").textContent.includes("so you can copy it by hand")`, 5*time.Second)
			if got := eval[string](p, "what is selected", `getSelection().toString()`); got != web.Inbox {
				t.Errorf("selected for copying by hand: %q, want the address", got)
			}
			p.snap("written", "")
			for _, f := range eval[[]string](p, "faults", pageFaults) {
				t.Errorf("written: %s", f)
			}
			p.do("up", chromedp.Evaluate[chromedp.Void](`scrollTo({ top: 0, behavior: "instant" })`))
			p.snap("whole", "main")
			p.finish(s)
		})
	}
}

// TestSysopAddresses: a link to a topic opens the page with that topic chosen, also one from before the topics had
// the names of today.
func TestSysopAddresses(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	p := newTab(t, viewport{name: "sysop-addresses", width: 1280, height: 800, scale: 1})
	openSysop(p, s.origin+"/sysop")
	for hash, want := range map[string]string{
		"technical": "Technical support", "joining": "Join our compute network", "showcasing": "Showcase your creation", "feedback": "Website feedback",
		"fault": "Website feedback", "partnership": "Partnership opportunities", "other": "General inquiries",
	} {
		eval[bool](p, "go to "+hash, `(location.hash = `+jsString(hash)+`, true)`)
		p.wait("the topic of #"+hash, `document.querySelector('[name="topic"]:checked').closest("label").querySelector("span").textContent === `+jsString(want), 5*time.Second)
		if _, subject, _ := mailOf(p, "#letter"); subject != "Message to the Sysop: "+want {
			t.Errorf("#%s gives the subject %q", hash, subject)
		}
	}
	// Whoever found a security problem has one press to the address for it.
	p.click(`.note a[href="/security#report"]`)
	p.wait("the address for a security problem", `location.pathname === "/security" && (() => { const a = document.querySelector('a[href^="mailto:security@"]'), r = a?.getBoundingClientRect();
		return !!a && a.checkVisibility() && r.top >= 0 && r.bottom <= document.querySelector("nav.task").getBoundingClientRect().top; })()`, 10*time.Second)
	p.finish(s)
}

// TestSysopLetter: the topic and the words make the letter, in the visitor's mail program and as a copy. A key
// stays out of both, a long letter goes by the clipboard, and the page sends none of it anywhere.
func TestSysopLetter(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	p := newTab(t, viewport{name: "sysop-letter", width: 1280, height: 800, scale: 1})
	mayCopy(p, s.origin)
	openSysop(p, s.origin+"/sysop#fault")
	eval[bool](p, "stay", stayHere)
	says := func(want string) {
		t.Helper()
		p.wait("the words "+want, `document.querySelector("#letter [data-told]").textContent.startsWith(`+jsString(want)+`)`, 5*time.Second)
	}
	expect := func(subject, body string) {
		t.Helper()
		if to, sub, b := mailOf(p, "#letter"); to != web.Inbox || sub != subject || b != body {
			t.Errorf("the letter goes to %q, about %q, and reads %q; want %q, %q, %q", to, sub, b, web.Inbox, subject, body)
		}
	}

	expect("Message to the Sysop: Website feedback", "")
	if got := p.text("#letter-hint"); got != "If something did not work, tell us the page, what you tried and what happened." {
		t.Errorf("the hint is %q", got)
	}
	p.typeInto("#letter-text", "Hello & goodbye?\nÇa va, 100%")
	expect("Message to the Sysop: Website feedback", "Hello & goodbye?\r\nÇa va, 100%")
	p.click(`label[for="topic-partnership"]`)
	expect("Message to the Sysop: Partnership opportunities", "Hello & goodbye?\r\nÇa va, 100%")
	p.click("#letter [data-mail]")
	says("If your email app opened, read the message there and press Send.")
	p.click(`#letter [data-take="letter"]`)
	says("Copied. Paste it into a new email to " + web.Inbox)
	if got, want := clipboard(p), "To: "+web.Inbox+"\nSubject: Message to the Sysop: Partnership opportunities\n\nHello & goodbye?\nÇa va, 100%"; got != want {
		t.Errorf("copied %q, want %q", got, want)
	}
	p.click(`#letter [data-take="address"]`)
	says("Copied: " + web.Inbox)
	if got := clipboard(p); got != web.Inbox {
		t.Errorf("copied the address %q", got)
	}

	// Keys and invites, however they came in.
	p.fill("#letter-text", "My key is ctk_abcdefgh234567 and CTT_box and https://communitytokens.org/?ref=moss#invite=cti_abcdefgh done. MOSS_ctk_abcdefgh234567abcdefgh")
	if _, _, body := mailOf(p, "#letter"); body != "My key is [key left out] and [key left out] and https://communitytokens.org/?ref=moss#[key left out] done. MOSS_[key left out]" {
		t.Errorf("the letter with keys reads %q", body)
	}
	p.click(`#letter [data-take="letter"]`)
	says("Copied.")
	if got := strings.ToLower(clipboard(p)); strings.Contains(got, "ctk_") || strings.Contains(got, "ctt_") || strings.Contains(got, "cti_") {
		t.Errorf("a copy holds a key: %q", got)
	}
	if !eval[bool](p, "the note about the key", `document.getElementById("letter-guard").checkVisibility()`) {
		t.Error("nobody is told that a key was left out")
	}
	p.fill("#letter-text", "ctx_size is 4096")
	if _, _, body := mailOf(p, "#letter"); body != "ctx_size is 4096" || eval[bool](p, "the note", `document.getElementById("letter-guard").checkVisibility()`) {
		t.Errorf("a harmless word was taken for a key: %q", body)
	}

	// 700 Russian letters make a mail link of more than 4000 signs, which some systems refuse.
	long := strings.TrimSpace(strings.Repeat("привет ", 100))
	p.fill("#letter-text", long)
	if _, _, body := mailOf(p, "#letter"); body != "Paste your message here." {
		t.Errorf("the long letter has the body %q", body)
	}
	p.click("#letter [data-mail]")
	says("Your message is long, so we copied it.")
	if got := clipboard(p); got != long {
		t.Errorf("the clipboard holds %d bytes of the long message, want %d", len(got), len(long))
	}

	p.mu.Lock()
	for _, u := range p.urls {
		if strings.Contains(u, "goodbye") || strings.Contains(u, "ctk_") || strings.Contains(u, "%D0") {
			t.Errorf("the page asked for %q", u)
		}
	}
	p.mu.Unlock()
	if kept := eval[string](p, "what the browser keeps", `JSON.stringify([Object.keys(localStorage), Object.keys(sessionStorage), document.cookie])`); kept != `[[],[],""]` {
		t.Errorf("the page keeps %s", kept)
	}
	p.finish(s)
}

// webMail lists the addresses of the tabs that hold the mail page of TestLetterInMailOnTheWeb.
func webMail(p *tab) []string {
	p.t.Helper()
	all, err := chromedp.CallBrowser(p.ctx, target.GetTargets, target.GetTargetsParams{})
	if err != nil {
		p.t.Fatal(err)
	}
	var out []string
	for _, info := range all.TargetInfos {
		if strings.Contains(info.URL, "?compose=") {
			out = append(out, info.URL)
		}
	}
	return out
}

// TestLetterInMailOnTheWeb: for many people the program that opens a mail link is a web page, such as Gmail in
// Chrome. It opens in a tab of its own, so the desk, the form for makers and what was typed in them stay. The page
// of the mail gets the letter, also one with signs that a mail link uses itself, and a long one waits on the
// clipboard.
func TestLetterInMailOnTheWeb(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "letter-web-mail", width: 1280, height: 800, scale: 1})
	mayCopy(p, s.origin)
	type letter struct{ to, body string }
	written := func(to, body string) {
		t.Helper()
		want := letter{to, body}
		var got []letter
		for range 50 {
			got = nil
			for _, info := range webMail(p) {
				u, err := url.Parse(info)
				if err != nil {
					t.Fatal(err)
				}
				mail, err := url.Parse(u.Query().Get("compose"))
				if err != nil {
					t.Fatalf("the mail page got %q: %v", info, err)
				}
				if len(mail.Query()) != 2 {
					t.Errorf("the mail page got a letter to %q with %v", mail.Opaque, mail.Query())
				}
				got = append(got, letter{mail.Opaque, mail.Query().Get("body")})
			}
			if slices.Contains(got, want) {
				return
			}
			pause(t.Context(), 100*time.Millisecond)
		}
		t.Fatalf("the mail page got %q, want %q", got, want)
	}

	openSysop(p, s.origin+"/sysop")
	p.do("a mail program on the web", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.SetRPHRegistrationMode, page.SetRPHRegistrationModeParams{Mode: page.SetRPHRegistrationModeModeAutoAccept})
		return err
	}))
	eval[bool](p, "register it", `(navigator.registerProtocolHandler("mailto", location.origin + "/badges?compose=%s"), true)`)
	pause(t.Context(), 500*time.Millisecond) // the browser tells nobody when it has done so
	const hostile = "a&bcc=x@example.org?subject=y#z \"q\" 'r' <b> 100% +1\n\nпривет 👋"
	p.fill("#letter-text", hostile)
	p.click("#letter [data-mail]")
	written(web.Inbox, strings.ReplaceAll(hostile, "\n", "\r\n"))
	if got := eval[string](p, "the desk", `location.pathname + " " + document.getElementById("letter-text").value`); got != "/sysop "+hostile {
		t.Errorf("after the mail page opened, this tab has %q", got)
	}

	openAdd(p, s)
	p.wait("the help", `document.getElementById("help-open").getAttribute("aria-haspopup") === "dialog"`, 10*time.Second)
	p.fill("#add-link", "https://moss.example.org/")
	p.click("#help-open")
	long := strings.TrimSpace(strings.Repeat("Moss grows here. ", 150))
	p.fill("#help-text", long)
	p.click("#help-letter [data-mail]")
	written(web.ShowcaseInbox, "Paste your message here.")
	if got := eval[string](p, "the form", `document.getElementById("add-link").value`); got != "https://moss.example.org/" {
		t.Errorf("after the mail page opened, the form has the link %q", got)
	}
	p.do("back to this tab", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.BringToFront, cdp.Empty{})
		return err
	}))
	if got := clipboard(p); got != long {
		t.Errorf("the clipboard holds %d bytes of the long message, want %d", len(got), len(long))
	}
	p.finish(s)
}

// TestWayToAHuman: from the landing page a visitor reaches the message with one press on a computer and two on a
// phone, without scrolling, and one press more takes it along. Whoever is in the middle of joining has one press to
// the desk, which opens with their topic in a tab of its own, and the steps stay.
func TestWayToAHuman(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	for _, vp := range []viewport{
		{name: "way-1440", width: 1440, height: 900, scale: 1},
		{name: "way-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			deskShots(p)
			mayCopy(p, s.origin)
			openSteps(p, s, "/")
			link := `.menubar a[href="/sysop"]`
			press := func(sel string) {
				t.Helper()
				if !eval[bool](p, sel+" in sight", `(() => { const r = document.querySelector(`+jsString(sel)+`).getBoundingClientRect(); return scrollY === 0 && r.top >= 0 && r.bottom <= innerHeight && r.height > 0; })()`) {
					t.Errorf("%s is not on the first screen", sel)
				}
				p.click(sel)
			}
			if vp.mobile {
				press("#menu-toggle")
				link = `#menu a[href="/sysop"]`
			}
			press(link)
			p.wait("the desk", `location.pathname === "/sysop" && !!document.querySelector("#letter [data-mail]")?.href.includes("&body=")`, 10*time.Second)
			p.fill("#letter-text", "Hello")
			p.click(`#letter [data-take="letter"]`)
			p.wait("the copy", `document.querySelector("#letter [data-told]").textContent.startsWith("Copied.")`, 5*time.Second)
			if got, want := clipboard(p), "To: "+web.Inbox+"\nSubject: Message to the Sysop: Technical support\n\nHello"; got != want {
				t.Errorf("copied %q, want %q", got, want)
			}

			openSteps(p, s, "/#share-your-computer")
			p.toCommand(invited(t, s), "way-"+strconv.FormatInt(vp.width, 10))
			p.snap("joining", "#share-your-computer")
			p.click(".need-help a")
			opened := ""
			for range 50 {
				all, err := chromedp.CallBrowser(p.ctx, target.GetTargets, target.GetTargetsParams{})
				if err != nil {
					t.Fatal(err)
				}
				for _, info := range all.TargetInfos {
					if strings.HasSuffix(info.URL, "/sysop#joining") {
						opened = info.URL
					}
				}
				if opened != "" {
					break
				}
				pause(t.Context(), 100*time.Millisecond)
			}
			if opened == "" {
				t.Error("the help in the steps opens no desk")
			}
			if got := eval[string](p, "the steps", `location.pathname + " " + (document.querySelector("#command .cmd-code") !== null)`); got != "/ true" {
				t.Errorf("after the press the steps are at %q", got)
			}
			openSysop(p, s.origin+"/sysop#joining")
			if got := eval[string](p, "the topic", `document.querySelector('[name="topic"]:checked').value`); got != "joining" {
				t.Errorf("the help in the steps chooses the topic %q", got)
			}
			p.finish(s)
		})
	}
}

// TestSysopWindow: the message window rolls up, fills the screen and closes like every window, comes back from the
// page's own taskbar, and keeps what was typed.
func TestSysopWindow(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	for _, vp := range []viewport{
		{name: "sysop-window-1440", width: 1440, height: 900, scale: 1},
		{name: "sysop-window-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			deskShots(p)
			openSysop(p, s.origin+"/sysop")
			p.fill("#letter-text", "Hello")
			seen := func(want bool) {
				t.Helper()
				p.wait(fmt.Sprint("the message to show: ", want), fmt.Sprintf(`document.getElementById("letter-text").checkVisibility() === %t`, want), 5*time.Second)
			}
			p.click("#message .tb-close")
			seen(false)
			p.snap("closed", "")
			if eval[bool](p, "a second taskbar", `!!document.querySelector(".taskbar button")`) {
				t.Error("the closed window has a button in a second taskbar")
			}
			p.click(`nav.task [data-window="message"]`)
			seen(true)
			p.click("#message .tb-min")
			seen(false)
			p.click("#message .tb-min")
			seen(true)
			biggest := func() { // a phone has no button for it, as in all of the frame
				t.Helper()
				wbOf(p).dblclick("fill the screen", `document.getElementById("message-title")`)
			}
			biggest()
			if got := eval[[]float64](p, "the window's edges", `(() => { const r = document.getElementById("message").getBoundingClientRect(); return [r.left, r.top, innerWidth - r.right, document.querySelector("nav.task").getBoundingClientRect().top - r.bottom]; })()`); !slices.Equal(got, []float64{0, 0, 0, 0}) {
				t.Errorf("maximized, the window leaves %v of the screen above the taskbar free", got)
			}
			for _, sel := range []string{"#message .tb-min", "#letter-text"} {
				if !eval[bool](p, sel, `(() => { const el = document.querySelector(`+jsString(sel)+`), r = el.getBoundingClientRect(); return document.elementFromPoint((r.left + r.right) / 2, (r.top + r.bottom) / 2)?.closest(`+jsString(sel)+`) === el; })()`) {
					t.Errorf("maximized, %s lies under something", sel)
				}
			}
			p.snap("whole-screen", "")
			biggest()
			if got := eval[string](p, "the text", `document.getElementById("letter-text").value`); got != "Hello" {
				t.Errorf("the message became %q", got)
			}
			p.finish(s)
		})
	}
}

// TestSysopWithoutScripts: the address stands there as text, with a link that opens the mail program, and what
// needs a script is away.
func TestSysopWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	p := newTab(t, viewport{name: "sysop-plain", width: 390, height: 844, scale: 1, mobile: true})
	deskShots(p)
	p.do("open /sysop", scripting(false), chromedp.Navigate(s.origin+"/sysop"))
	p.wait("the page", `!!document.querySelector("#letter")`, 10*time.Second)
	if to, subject, _ := mailOf(p, "#letter"); to != web.Inbox || subject != "Message to the Sysop" {
		t.Errorf("the mail link goes to %q about %q", to, subject)
	}
	if got := eval[[]string](p, "what shows", `[...document.querySelectorAll("#letter :is([data-address], [data-mail], button, textarea, .topics)")].filter((el) => el.checkVisibility()).map((el) => el.textContent)`); !slices.Equal(got, []string{"Open in email app", web.Inbox}) {
		t.Errorf("without scripts the window shows %q", got)
	}
	p.snap("first", "")
}

// helpAt is what is wrong with the help's place on the screen, or "". A field that has the focus must stay clear
// of it.
const helpAt = `((field) => {
	const b = document.getElementById("help-open"), r = b.getBoundingClientRect(), task = document.querySelector("nav.task").getBoundingClientRect().top;
	if (!b.checkVisibility() || r.top < 0 || r.bottom > task || r.left < 0 || r.right > innerWidth) return "the help is off the screen at " + Math.round(r.top);
	const over = document.elementFromPoint((r.left + r.right) / 2, (r.top + r.bottom) / 2);
	if (over !== b && !b.contains(over)) return "the help lies under " + over.tagName + "." + over.className;
	const card = document.querySelector(".help-card").getBoundingClientRect(), f = field.getBoundingClientRect();
	return f.top < card.bottom - 0.5 && f.bottom > card.top + 0.5 && f.left < card.right && f.right > card.left ? "the help covers " + field.id : "";
})`

// TestHelpInTheForm: a maker can ask for help at each step without leaving the form or losing a word. The message
// says what they make, its link and the step, and they can change it. It holds nothing that looks like a key, with
// a key typed in every field.
func TestHelpInTheForm(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	cover := pictureFile(t, "moss-help.png", 900, 1200)
	for _, vp := range []viewport{
		{name: "help-1440", width: 1440, height: 900, scale: 1},
		{name: "help-1024", width: 1024, height: 768, scale: 1},
		{name: "help-768", width: 768, height: 1024, scale: 1},
		{name: "help-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "help-320", width: 320, height: 568, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			deskShots(p)
			mayCopy(p, s.origin)
			openAdd(p, s)
			p.wait("the help", `document.getElementById("help-open").getAttribute("aria-haspopup") === "dialog"`, 10*time.Second)
			inReach := func(when string) {
				t.Helper()
				for _, id := range eval[[]string](p, "the fields", `[...document.querySelectorAll("#add-form :is(input, textarea, #add-next)")].filter((el) => el.checkVisibility()).map((el) => el.id)`) {
					if why := eval[string](p, "the help at "+id, `(() => { const f = document.getElementById(`+jsString(id)+`); f.focus(); return `+helpAt+`(f); })()`); why != "" {
						t.Errorf("%s, at %s: %s", when, id, why)
					}
				}
			}
			ask := func() string {
				t.Helper()
				eval[bool](p, "ask for help", `(document.getElementById("help-open").click(), true)`)
				p.wait("the message", `document.getElementById("help-letter").open`, 5*time.Second)
				return eval[string](p, "the message", `document.getElementById("help-text").value`)
			}
			closeIt := func() {
				t.Helper()
				p.click("#help-close")
				p.wait("the form again", `!document.getElementById("help-letter").open`, 5*time.Second)
			}
			letter := func(what, link, where string) string {
				if link != "" {
					link = "Its link: " + link + "\n"
				}
				if what != "" { // nothing is chosen for the maker
					what = "What it is: " + what + "\n"
				}
				return "Hello, I need help showcasing my creation.\n\n" + what + link + "Where I am in the form: " + where + "\n\nMy question: "
			}

			inReach("step 1")
			if got, want := ask(), letter("", "", "Step 1 of 3, Start here"); got != want {
				t.Errorf("the first message is %q, want %q", got, want)
			}
			p.snap("message", "")
			for _, f := range eval[[]string](p, "faults", pageFaults) {
				t.Errorf("the message: %s", f)
			}
			for _, sel := range []string{"#help-close", "#help-letter [data-mail]"} {
				if !eval[bool](p, sel, `(() => { const r = document.querySelector(`+jsString(sel)+`).getBoundingClientRect(); return r.top >= 0 && r.left >= 0 && r.right <= innerWidth && (r.bottom <= innerHeight || innerHeight < 600); })()`) {
					t.Errorf("%s is off the screen", sel)
				}
			}
			closeIt()

			p.click(`label[for="add-app"]`)
			p.fill("#add-link", "moss.example.org/@ada?level=2")
			p.click("#add-next")
			p.onStep(2)
			p.fill("#add-name", "Moss Garden")
			inReach("step 2")
			p.snap("step-2", "")
			const link = "https://moss.example.org/@ada?level=2"
			if got, want := ask(), letter("App", link, "Step 2 of 3, What will people see?"); got != want {
				t.Errorf("the message at step 2 is %q, want %q", got, want)
			}
			p.fill("#help-text", "Which picture fits?")
			if to, subject, body := mailOf(p, "#help-letter"); to != web.ShowcaseInbox || subject != "Help with showcasing my creation" || body != "Which picture fits?" {
				t.Errorf("the changed message goes to %q about %q and reads %q", to, subject, body)
			}
			closeIt()
			if got := eval[string](p, "the form", `document.getElementById("add-name").value + "|" + document.getElementById("add-link").value + "|" + document.getElementById("add-step").textContent`); got != "Moss Garden|"+link+"|Step 2 of 3" {
				t.Errorf("after the help the form has %q", got)
			}
			if got := ask(); got != "Which picture fits?" {
				t.Errorf("the maker's own words became %q", got)
			}
			p.fill("#help-text", "") // an empty message is written anew
			closeIt()

			// A key in every field, and in the link.
			p.fill("#add-line", "A line.")
			p.fill("#add-by", "Ada")
			p.choosePicture(cover)
			p.click("#add-next")
			p.onStep(3)
			inReach("step 3")
			looksLikeAKey := "ctk_" + strings.Repeat("moss", 4)
			eval[bool](p, "a key everywhere", `([...document.querySelectorAll("#add :is(input, textarea)")].filter((el) => !["radio", "checkbox", "file"].includes(el.type) && el.id !== "help-text").forEach((el) => { el.value = (el.id === "add-link" ? "https://moss.example.org/?key=" : "") + `+jsString(looksLikeAKey)+`; }), true)`)
			got := ask()
			if want := letter("App", "", "Step 3 of 3, Your key"); got != want {
				t.Errorf("with a key in every field the message is %q, want %q", got, want)
			}
			p.fill("#help-text", got+looksLikeAKey+" and https://communitytokens.org/#invite=cti_abc")
			p.click(`#help-letter [data-take="letter"]`)
			p.wait("the copy", `document.querySelector("#help-letter [data-told]").textContent.startsWith("Copied.")`, 5*time.Second)
			_, _, body := mailOf(p, "#help-letter")
			for what, s := range map[string]string{"mail link": body, "copy": clipboard(p)} {
				if strings.Contains(s, "ctk_") || strings.Contains(s, "cti_") {
					t.Errorf("the %s holds a key: %q", what, s)
				}
			}
			if !eval[bool](p, "the note", `document.getElementById("help-guard").checkVisibility()`) {
				t.Error("nobody is told that a key was left out")
			}
			closeIt()
			p.finish(s)
		})
	}
}

// TestHelpWithoutItsScript: when the script of the help does not arrive, the form is as it was, and the button
// leads to the reception desk in a tab of its own, so what is typed stays.
func TestHelpWithoutItsScript(t *testing.T) {
	skipWithoutBrowser(t)
	s := startAdd(t)
	p := newTab(t, viewport{name: "help-late", width: 1280, height: 800, scale: 1})
	p.do("no scripts", scripting(false), chromedp.Navigate(s.origin+"/showcase"))
	got := eval[string](p, "the link", `(() => { const a = document.getElementById("help-open"); return [a.getAttribute("href"), a.target, a.rel].join(" "); })()`)
	if want := "/sysop#showcasing _blank noopener"; got != want {
		t.Errorf("before its script the help leads to %q, want %q", got, want)
	}
	p.do("scripts again", scripting(true))
	openSysop(p, s.origin+"/sysop#showcasing")
	if got := eval[string](p, "the topic", `document.querySelector('[name="topic"]:checked').value`); got != "showcasing" {
		t.Errorf("the link chooses the topic %q", got)
	}
	p.finish(s)
}

// menuPages are the pages whose menus lead to the sysop and to the page for giving.
var menuPages = []string{"/", "/dashboard", "/hero", "/badges", "/leaderboard", "/donate", "/showcase", "/browser-node", "/faq", "/security", "/sysop", "/bbs"}

// TestHelpAndSupportInEveryMenu: from 320 to 1920 px each page's head shows "Support Public AI" and "Message the
// Sysop", or has one button that does. Both are whole, and nothing in the head lies on anything else.
func TestHelpAndSupportInEveryMenu(t *testing.T) {
	skipWithoutBrowser(t)
	origin := fakeSite(t)
	for _, vp := range []viewport{
		{name: "menus-wide", width: 1440, height: 900, scale: 1},
		{name: "menus-phone", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			p := newTab(t, vp)
			deskShots(p)
			widths := []int64{1920, 1600, 1536, 1440, 1439, 1366, 1280, 1250, 1249, 1200, 1199, 1100, 1024, 900, 841, 768, 701}
			if vp.mobile {
				widths = []int64{700, 600, 430, 390, 360, 320}
			}
			for _, page := range menuPages {
				p.do("open "+page, chromedp.Navigate(origin+page))
				p.wait("the menu of "+page, `document.fonts.status === "loaded" && document.readyState === "complete" && !!document.querySelector('header a[href="/sysop"]')`, 10*time.Second)
				for _, width := range widths {
					opts := []chromedp.EmulateViewportOption{}
					if vp.mobile {
						opts = append(opts, chromedp.EmulateMobile, chromedp.EmulateTouch)
					}
					p.do("resize", chromedp.EmulateViewport(width, vp.height, opts...))
					for _, fault := range eval[[]string](p, "the menu", menuFaults) {
						t.Errorf("%s at %d px: %s", page, width, fault)
					}
					if fault := eval[string](p, "the row", `document.querySelector("header.top") ? `+headRow+` : ""`); fault != "" {
						t.Errorf("%s at %d px: %s", page, width, fault)
					}
					if slices.Contains([]int64{1440, 768, 390}, width) {
						p.snap(fmt.Sprintf("menu%s-%d", strings.ReplaceAll(page, "/", "-"), width), "header")
					}
				}
			}
		})
	}
}

// menuFaults opens the menu where it is folded, and lists what is wrong with the two links and the head.
const menuFaults = `(() => {
	const out = [], head = document.querySelector("header"), menu = document.getElementById("menu"), fold = document.getElementById("menu-toggle");
	if (document.documentElement.scrollWidth > document.documentElement.clientWidth) out.push("the page is " + document.documentElement.scrollWidth + " px wide");
	const seen = (el) => !!el && el.checkVisibility();
	const both = (root) => ["/donate", "/sysop"].map((h) => [...root.querySelectorAll('a[href="' + h + '"]')].find((a) => !a.classList.contains("donate-head") && seen(a)));
	let folded = "";
	let links = both(head.querySelector("nav"));
	if (!links.every(Boolean) && seen(fold)) {
		if (!menu.matches(":popover-open")) fold.click();
		folded = "home";
		links = both(menu);
	} else if (!links.every(Boolean) && menu) {
		if (!seen(head.querySelector(".menu-door"))) out.push("the head has no Menu button");
		menu.showPopover();
		folded = "start";
		links = both(menu);
	}
	["Support Public AI", "Message the Sysop"].forEach((name, i) => {
		const a = links[i];
		if (!a) { out.push(name + " is in no menu"); return; }
		const r = a.getBoundingClientRect();
		if (!a.textContent.startsWith(name)) out.push(name + " reads " + a.textContent);
		if (r.left < 0 || r.right > innerWidth + 0.5 || a.scrollWidth > a.clientWidth + 1) out.push(name + " is cut: " + Math.round(r.left) + " to " + Math.round(r.right));
		if (r.height < 24) out.push(name + " is " + r.height.toFixed(1) + " px high");
	});
	const small = links[1] && links[1].querySelector("small");
	if (!small || small.textContent !== "Contact our human team") out.push("the second line is missing");
	else if (folded && !seen(small)) out.push("the folded menu does not say whom one reaches");
	else if (!folded && !seen(small) && links[1].title !== "Contact our human team") out.push("the link does not say whom one reaches");
	const parts = [...head.querySelectorAll("a, button")].filter((el) => seen(el) && !el.closest(".title-buttons"));
	parts.forEach((a, i) => parts.slice(i + 1).forEach((b) => {
		const x = a.getBoundingClientRect(), y = b.getBoundingClientRect();
		if (x.left < y.right - 1 && y.left < x.right - 1 && x.top < y.bottom - 1 && y.top < x.bottom - 1) out.push(JSON.stringify(a.textContent.trim()) + " lies on " + JSON.stringify(b.textContent.trim()));
	}));
	const mid = (el) => { const r = el.getBoundingClientRect(); return (r.top + r.bottom) / 2; };
	const row = [...head.querySelectorAll("nav li")].filter((li) => seen(li) && li.getBoundingClientRect().height);
	const aid = row.find((li) => li.className === "aid");
	if (!folded && aid) row.filter((li) => li !== aid && li.getBoundingClientRect().bottom > aid.getBoundingClientRect().top).forEach((li) => {
		const off = (mid(aid.firstElementChild) + mid(aid.lastElementChild)) / 2 - mid(li.querySelector("a"));
		if (Math.abs(off) > 3) out.push(li.textContent.trim() + " stands " + off.toFixed(1) + " px over the middle of the two beside it");
	});
	const buttons = [...head.querySelectorAll("nav .button")].filter(seen);
	buttons.forEach((b) => {
		const r = b.getBoundingClientRect(), high = Math.max(...buttons.map((o) => o.getBoundingClientRect()).filter((o) => Math.abs(o.top - r.top) < 2).map((o) => o.height));
		if (high - r.height > 1) out.push(b.textContent + " is lower than the buttons beside it");
	});
	if (folded === "start") menu.hidePopover();
	if (folded === "home") fold.click();
	return out;
})()`
