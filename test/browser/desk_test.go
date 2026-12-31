package browser

// The steward's desk (ADR 0090) in headless Chrome, with Chrome's own virtual authenticator for the phone's
// face or finger: the passkey, and one entry from the mail's link to the shelf.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestDesk ./test/browser/

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/webauthn"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

const deskDomain = "steward." + domain

func deskAt(s *site, path string) string {
	return "http://" + deskDomain + ":" + strconv.Itoa(s.port) + path
}

// startDesk is a hub with the desk, a folder for mails, and entries that wait.
func startDesk(t *testing.T, list []made) (*site, []string) {
	t.Helper()
	s := startSiteAt(t, time.Now)
	s.gw.ShowcaseEntries = true
	s.gw.AlertDir = t.TempDir()
	if err := os.Mkdir(s.gw.AlertDir+"/out", 0o700); err != nil {
		t.Fatal(err)
	}
	return s, sendMade(t, s, list)
}

// phone gives the tab an authenticator like the one in a phone, whose owner says yes, or fails to when
// verified is false.
func phone(p *tab, verified bool) webauthn.AuthenticatorID {
	p.t.Helper()
	var id webauthn.AuthenticatorID
	p.do("an authenticator", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, webauthn.Enable, webauthn.EnableParams{}); err != nil {
			return err
		}
		out, err := cdp.Call(ctx, tg, webauthn.AddVirtualAuthenticator, webauthn.AddVirtualAuthenticatorParams{Options: &webauthn.VirtualAuthenticatorOptions{
			Protocol: webauthn.AuthenticatorProtocolCtap2, Ctap2version: webauthn.Ctap2versionCtap21, Transport: webauthn.AuthenticatorTransportInternal,
			HasResidentKey: true, HasUserVerification: true, AutomaticPresenceSimulation: true, IsUserVerified: verified,
			DefaultBackupEligibility: true, DefaultBackupState: true,
		}})
		id = out.AuthenticatorID
		return err
	}))
	return id
}

func deskCode(t *testing.T, s *site, label string) string {
	t.Helper()
	var out bytes.Buffer
	if err := gateway.Admin(t.Context(), s.st, []string{"desk-code", label}, &out); err != nil {
		t.Fatal(err)
	}
	code := regexp.MustCompile(`(?m)^[0-9A-Z]{4}-[0-9A-Z]{4}$`).FindString(out.String())
	if code == "" || !strings.Contains(out.String(), deskAt(s, "/register")) {
		t.Fatalf("desk-code prints %q", out.String())
	}
	return code
}

// openDesk opens a page of the desk and waits for its script, its fonts and what stands in its frame.
func openDesk(p *tab, url string) {
	p.t.Helper()
	p.do("open "+url, chromedp.Navigate(url))
	settleDesk(p)
}

func settleDesk(p *tab) {
	p.t.Helper()
	p.wait("the desk", `document.readyState === "complete" && document.documentElement.classList.contains("js") && document.fonts.status === "loaded" && [...document.images].every((i) => i.complete || i.loading === "lazy")`, 15*time.Second)
}

func register(p *tab, s *site, code string) {
	p.t.Helper()
	openDesk(p, deskAt(s, "/register"))
	p.typeInto("#code", strings.ToLower(code))
	p.click("#register button")
	p.wait("the open desk", `location.pathname === "/" && document.querySelector("#queue") !== null`, 15*time.Second)
	settleDesk(p)
}

func deskFaults(t *testing.T, p *tab, where string) {
	t.Helper()
	for _, f := range eval[[]string](p, "faults", pageFaults) {
		if strings.HasPrefix(f, "a.skip") {
			continue
		}
		t.Errorf("%s: %s", where, f)
	}
	small := eval[[]string](p, "small buttons", `[...document.querySelectorAll("button, .btn, .picks label, .chip, summary, .top-bar a, .card, .checks label, .strip")].filter((e) => e.checkVisibility() && !e.closest(".visually-hidden") && e.getBoundingClientRect().height < 43.5)
		.map((e) => e.tagName + "." + e.className + " " + e.textContent.trim().slice(0, 30) + " " + e.getBoundingClientRect().height)`)
	for _, b := range small {
		t.Errorf("%s: under 44 px: %s", where, b)
	}
	if got := eval[int64](p, "layout width", `innerWidth`); got != p.vp.width {
		t.Errorf("%s lays out %d px wide", where, got)
	}
	checkNames(t, p)
}

// deskFinish fails the test on what the tab recorded and on any request that left the desk's host.
func deskFinish(p *tab, s *site) {
	p.t.Helper()
	for _, v := range eval[[]string](p, "CSP violations", `window.__csp || []`) {
		p.fail("CSP violation: %s", v)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range p.urls {
		if !strings.HasPrefix(u, deskAt(s, "/")) && !strings.HasPrefix(u, "data:") {
			p.problems = append(p.problems, "request to another host: "+u)
		}
	}
	for _, pr := range p.problems {
		// The harness puts a script of its own into each document, and the frame runs none.
		if !strings.Contains(pr, "Blocked script execution in '"+deskAt(s, "/e/")) {
			p.t.Error(pr)
		}
	}
}

// frameReady waits until the box in the frame shows.
func frameReady(p *tab) {
	p.t.Helper()
	p.wait("the frame", `(() => { const f = document.querySelector("#stage"), d = f && f.contentDocument; return d && d.readyState === "complete" && !document.querySelector("#view").classList.contains("waits") && d.querySelector(".cover.sent img")?.naturalWidth > 0; })()`, 20*time.Second)
}

func deskMakers(t *testing.T) []made {
	t.Helper()
	list := dressedMakers(t)
	list[1].Made = "One winter, with charcoal and a tide table.\n\nThen a spring of trying it out."
	list[1].Paid = true
	return list[:4]
}

// TestDeskPasskey: a code makes a passkey, which opens the desk and brings the steward to the entry that the
// link named. A device that does not say yes, a wrong code, and another host's page open nothing.
func TestDeskPasskey(t *testing.T) {
	skipWithoutBrowser(t)
	s, revisions := startDesk(t, deskMakers(t)[:1])
	p := newTab(t, viewport{name: "door-390", width: 390, height: 844, scale: 2, mobile: true})
	p.dir = stewardDir(t)
	entry := "/e/" + revisions[0]
	p.expect(entry, 401)
	p.expect("/", 401)
	p.expect("/register/start", 403)
	p.expect("/sign-in/finish", 403)

	openDesk(p, deskAt(s, entry))
	deskFaults(t, p, "the closed door")
	if text := p.text("main"); strings.Contains(text, "Older") {
		t.Errorf("the closed door tells of the entry: %q", text)
	}
	p.snap("closed", "")

	openDesk(p, deskAt(s, "/register"))
	deskFaults(t, p, "the page to register on")
	p.snap("register", "")
	phone(p, true)
	p.typeInto("#code", "AAAA-AAAA")
	p.click("#register button")
	p.wait("the refusal of a wrong code", `!document.querySelector("#door-fault").hidden`, 10*time.Second)
	if text := p.text("#door-fault"); !strings.Contains(text, "This code does not work") {
		t.Errorf("a wrong code: %q", text)
	}
	register(p, s, deskCode(t, s, "Sev's phone"))
	if n := len(must1(t)(s.st.DeskPasskeys(t.Context()))); n != 1 {
		t.Fatalf("%d passkeys", n)
	}

	// Closed again, the link leads through the door to the entry.
	p.click(".leave button")
	p.wait("the closed desk", `document.querySelector("#open") !== null`, 10*time.Second)
	openDesk(p, deskAt(s, entry))
	p.click("#open button")
	p.wait("the entry", `document.querySelector(".decide") !== null`, 15*time.Second)
	if got := eval[string](p, "where", `location.pathname`); got != entry {
		t.Errorf("after the door stands %s", got)
	}
	var cookies []*network.Cookie
	p.do("cookies", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		out, err := cdp.Call(ctx, tg, network.GetCookies, network.GetCookiesParams{URLs: []string{deskAt(s, "/")}})
		cookies = out.Cookies
		return err
	}))
	i := slices.IndexFunc(cookies, func(c *network.Cookie) bool { return c.Name == "__Host-desk" })
	if i < 0 || !cookies[i].HTTPOnly || !cookies[i].Secure || cookies[i].SameSite != network.CookieSameSiteLax || cookies[i].Domain != deskDomain {
		t.Errorf("the session's cookie: %+v", cookies)
	}
	deskFinish(p, s)
}

func must1(t *testing.T) func(k []store.DeskPasskey, err error) []store.DeskPasskey {
	return func(k []store.DeskPasskey, err error) []store.DeskPasskey {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
}

// TestDeskPasskeyRefusals: a passkey works on the desk's host alone, needs the owner's face or finger, and an
// answer of an earlier challenge opens nothing.
func TestDeskPasskeyRefusals(t *testing.T) {
	skipWithoutBrowser(t)
	s, _ := startDesk(t, nil)
	enrollOverHTTP(t, s, box)
	p := newTab(t, viewport{name: "refused-1024", width: 1024, height: 768, scale: 1})
	p.dir = stewardDir(t)
	p.expect("/", 401)
	p.expect("/sign-in/finish", 403)
	id := phone(p, true)
	register(p, s, deskCode(t, s, "a laptop"))
	p.click(".leave button")
	p.wait("the closed desk", `document.querySelector("#open") !== null`, 10*time.Second)

	// An answer taken from the page and sent a second time.
	got := run(p, "an answer sent twice", chromedp.Evaluate[string](`(async () => {
		const bytes = (t) => Uint8Array.from(atob(t.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
		const post = (path, body) => fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body });
		const o = await (await post("/sign-in/start", "{}")).json();
		const c = await navigator.credentials.get({ publicKey: { ...o, challenge: bytes(o.challenge) } });
		const answer = JSON.stringify(c.toJSON());
		const first = await post("/sign-in/finish", answer);
		await post("/sign-in/start", "{}");
		const second = await post("/sign-in/finish", answer);
		return first.status + " " + second.status;
	})()`, chromedp.EvalAwaitPromise))
	if got != "200 403" {
		t.Errorf("an answer sent twice gets %q, want 200 403", got)
	}

	// The owner does not say yes.
	p.do("another person", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, webauthn.SetUserVerified, webauthn.SetUserVerifiedParams{AuthenticatorID: id, IsUserVerified: false})
		return err
	}))
	p.do("forget the session", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.ClearBrowserCookies, cdp.Empty{})
		return err
	}))
	openDesk(p, deskAt(s, "/"))
	p.click("#open button")
	p.wait("the refusal", `!document.querySelector("#door-fault").hidden`, 30*time.Second)

	// Another host of the same site cannot ask for this passkey at all.
	p.expect("/", 0)
	p.do("a box's page", chromedp.Navigate("http://"+box+"."+domain+":"+strconv.Itoa(s.port)+"/"))
	got = run(p, "a box asks for the passkey", chromedp.Evaluate[string](`navigator.credentials.get({ publicKey: { challenge: new Uint8Array(32), rpId: "`+deskDomain+`", userVerification: "required" } }).then(() => "it answered", (e) => e.name)`, chromedp.EvalAwaitPromise))
	if got != "SecurityError" {
		t.Errorf("a box's page that asks for the desk's passkey gets %q, want SecurityError", got)
	}
	if n := must1(t)(s.st.DeskPasskeys(t.Context())); len(n) != 1 {
		t.Errorf("%d passkeys", len(n))
	}
}

// TestDeskWalk: on a phone, a small laptop and a wide screen the steward looks at an entry, dresses its box,
// writes to a maker, approves, puts the box in front and takes it back. The pictures go to
// dist/screenshots/steward.
func TestDeskWalk(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []viewport{
		{name: "desk-1440", width: 1440, height: 900, scale: 1},
		{name: "desk-1024", width: 1024, height: 768, scale: 1},
		{name: "desk-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "desk-320", width: 320, height: 568, scale: 2, mobile: true},
		{name: "desk-1920", width: 1920, height: 1080, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			s, revisions := startDesk(t, deskMakers(t))
			adminCommand(t, s, "showcase-approve", revisions[0])
			p := newTab(t, vp)
			p.dir = stewardDir(t)
			phone(p, true)
			register(p, s, deskCode(t, s, "Sev's phone"))
			deskFaults(t, p, "the first page")
			p.snap("home", "")
			p.snap("home-whole", "main")

			// One entry, seen in each of its four ways.
			path := "/e/" + revisions[1]
			openDesk(p, deskAt(s, path))
			frameReady(p)
			deskFaults(t, p, "the entry")
			p.snap("entry", "")
			p.snap("entry-whole", "main")
			for _, off := range eval[[]string](p, "the answers", `[...document.querySelectorAll(innerWidth < 800 ? ".yes .btn" : ".decide .btn")].filter((e) => { const r = e.getBoundingClientRect(); return r.bottom > innerHeight || r.top < 0 || r.left < 0 || r.right > innerWidth; }).map((e) => e.textContent.trim())`) {
				t.Errorf("%s runs off the screen", off)
			}
			for _, view := range []string{"laptop", "page", "premiere"} {
				p.click(`.views [value="` + view + `"]`)
				if view == "premiere" {
					deskFrameShows(p, ".marquee h1")
				} else {
					frameReady(p)
				}
				p.snap("view-"+view, ".stage-win")
				if over := eval[string](p, "the laptop's page in its window", `(() => { const v = document.querySelector("#view").getBoundingClientRect(), f = document.querySelector("#stage").getBoundingClientRect(); return f.right > v.right + 1 || f.left < v.left - 1 || f.bottom < v.bottom - 2 ? f.left + " to " + f.right + " in " + v.left + " to " + v.right : ""; })()`); over != "" {
					t.Errorf("the frame is wider than its window: %s", over)
				}
			}
			if eval[bool](p, "the title under the views", `(() => { const range = document.createRange(), v = document.querySelector(".views").getBoundingClientRect(); range.selectNodeContents(document.querySelector("#stage-title"));
				return [...range.getClientRects()].some((r) => r.right > v.left && r.left < v.right && r.bottom > v.top + 1 && r.top < v.bottom - 1); })()`) {
				t.Error("the views lie on the title of their window")
			}
			p.click(`.views [value="phone"]`)
			frameReady(p)

			// Dressed: the frame follows each choice.
			if !eval[bool](p, "the form for the box", `document.querySelector(".dress").open`) {
				p.click(".dress > summary")
			}
			p.click(`input[name="letters"][value="steel"]`)
			p.click(`input[name="place"][value="foot"]`)
			p.click(".more summary")
			p.click(`input[name="side"][value="32"]`)
			eval[bool](p, "closer", `(() => { const c = document.querySelector("#closer"); c.value = 140; c.dispatchEvent(new Event("input", { bubbles: true })); return true; })()`)
			p.wait("the frame with the new dress", `document.querySelector("#stage").contentDocument?.querySelector(".cover.sent img")?.currentSrc.includes("closer=140&letters=steel&place=foot&side=32") && !document.querySelector("#view").classList.contains("waits")`, 20*time.Second)
			frameReady(p)
			if got := p.text("#so"); got != "Steel, at the foot" {
				t.Errorf("the bar of the form says %q", got)
			}
			if got := eval[string](p, "the side in the frame", `document.querySelector("#stage").contentDocument.querySelector(".guest").dataset.side`); got != "32" {
				t.Errorf("the box in the frame has side %s", got)
			}
			deskFaults(t, p, "the form for the box")
			p.snap("dress", ".dress")
			p.snap("dressed-frame", ".stage-win")

			// A sheet, which closes without a decision.
			p.click(`[data-sheet="ask"]`)
			p.wait("the sheet", `document.querySelector("#sheet-ask").open`, 5*time.Second)
			p.click(`#sheet-ask [data-ready]`)
			deskFaults(t, p, "the sheet")
			p.snap("ask", "")
			if n := p.text(`#sheet-ask [data-count]`); !strings.HasSuffix(n, " of 500 letters.") {
				t.Errorf("the count says %q", n)
			}
			p.click(`#sheet-ask [data-close]`)
			p.wait("no sheet", `!document.querySelector("#sheet-ask").open`, 5*time.Second)

			p.click(`input[name="pool"]`)
			p.click(".decide .big")
			p.wait("the approval", `location.pathname === "/n/quiet-water"`, 20*time.Second)
			settleDesk(p)
			frameReady(p)
			live := must2(t)(s.st.LiveShowcaseEntry(t.Context(), "quiet-water"))
			if !live.Pool || live.Look.Letters != "steel" || live.Look.Place != "foot" || live.Look.Side != 32 || live.Look.Closer != 140 {
				t.Errorf("the box went live as %+v, the strip %v", live.Look, live.Pool)
			}
			deskFaults(t, p, "the approved entry")
			p.snap("approved", "")
			p.snap("approved-whole", "main")

			if !eval[bool](p, "the tick", `document.querySelector('input[name="premiere"]').checked`) {
				t.Error("the tick for a premiere is off at the start")
			}
			p.click(`input[name="big"]`)
			p.click(`form[action$="/front"] button`)
			p.wait("in front", `document.querySelector("#front-title").textContent === "It stands in front"`, 10*time.Second)
			settleDesk(p)
			deskFaults(t, p, "the entry in front")
			p.snap("in-front", `section[aria-labelledby="front-title"]`)

			// The same press opened it with a premiere, whose link stands above the entry's and goes to the clipboard.
			p.snap("premiere", `section[aria-labelledby="premiere-title"]`)
			link := p.text("#premiere")
			if !strings.HasSuffix(link, "/showcase/quiet-water/premiere") || !eval[bool](p, "the order", `document.querySelector("#premiere").getBoundingClientRect().top < document.querySelector("#share").getBoundingClientRect().top`) {
				t.Errorf("the premiere's link is %q, or stands below the entry's", link)
			}
			eval[bool](p, "a clipboard", `(() => { navigator.clipboard.writeText = (text) => { window.__copied = text; return Promise.resolve(); }; return true; })()`)
			p.click(`[data-copy="premiere"]`)
			p.wait("the link in the clipboard", `window.__copied === document.querySelector("#premiere").textContent && document.querySelector('[data-copy="premiere"]').textContent === "Copied"`, 5*time.Second)
			p.click(`form[action$="/premiere-end"] button`)
			p.wait("no premiere", `document.querySelector("#premiere") === null && !document.querySelector('input[name="premiere"]').checked`, 10*time.Second)
			if e := must2(t)(s.st.LiveShowcaseEntry(t.Context(), "quiet-water")); !e.Premiere.IsZero() || e.Front.Since.IsZero() {
				t.Errorf("after the end of the premiere: %v, in front %+v", e.Premiere, e.Front)
			}
			settleDesk(p)
			p.click(`form[action$="/remove"] button`)
			p.wait("taken down", `document.querySelector("#after-title")?.textContent === "Taken down"`, 10*time.Second)
			settleDesk(p)
			deskFaults(t, p, "the entry taken down")
			p.snap("taken-down", "")
			p.click(`form[action$="/undo"] button`)
			p.wait("undone", `location.pathname === "/n/quiet-water"`, 10*time.Second)
			settleDesk(p)

			// The next one is declined.
			openDesk(p, deskAt(s, "/e/"+revisions[3]))
			p.click(`[data-sheet="decline"]`)
			p.typeInto("#reason-decline", "The link does not work.")
			p.click(`#sheet-decline form button.go`)
			p.wait("declined", `document.querySelector("#after-title")?.textContent === "Declined"`, 10*time.Second)
			settleDesk(p)
			deskFaults(t, p, "the declined entry")
			p.snap("declined", "")
			openDesk(p, deskAt(s, "/"))
			p.click("#mails button")
			p.wait("the test mail", `document.querySelector(".good-word") !== null`, 10*time.Second)
			settleDesk(p)
			p.snap("home-later", "main")
			deskFinish(p, s)
		})
	}
}

func must2(t *testing.T) func(e store.ShowcaseEntry, err error) store.ShowcaseEntry {
	return func(e store.ShowcaseEntry, err error) store.ShowcaseEntry {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
}

// biggerText gives the tab's pages words of twice the size, as a phone's own setting does.
func biggerText(p *tab) {
	p.t.Helper()
	p.do("bigger words", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
			Source: `document.addEventListener("DOMContentLoaded", () => { document.documentElement.style.fontSize = "200%"; })`})
		return err
	}))
}

// onScreen reports whether an element shows whole on the screen without a scroll, above the bar of answers.
func onScreen(p *tab, sel string) bool {
	p.t.Helper()
	return eval[bool](p, sel+" in sight", `(() => { const e = document.querySelector(`+jsString(sel)+`); if (!e) return false; const r = e.getBoundingClientRect(), bar = document.querySelector(".yes"); return r.height > 0 && r.top >= 0 && r.left >= 0 && r.right <= innerWidth && r.bottom <= (bar && !bar.contains(e) ? bar.getBoundingClientRect().top : innerHeight); })()`)
}

// deskWords are the words on the screen of an entry's page beside those of the shelf in its frame.
const deskWords = `[...document.querySelectorAll(".top-bar p, .top-bar a:not(p a), .notices p, .stage-win h2, .yes .btn, .no .btn, .views button, .slip, .dress, .checks")].filter((e) => {
	const r = e.getBoundingClientRect(), bar = document.querySelector(".yes");
	return e.checkVisibility() && (bar.contains(e) || r.top < bar.getBoundingClientRect().top - 12);
}).map((e) => e.innerText.trim().replace(/\s+/g, " ").replace(/ in a new tab$/, ""))`

// TestDeskFirstScreen: the approval is simple. On a phone the first screen after the mail's link has the front of
// the box, the button that opens the work, and Approve. Everything else waits below, but for what asks for a
// second look, which stands above the box in few words. 664 pixels are what Safari leaves of an iPhone's 844.
func TestDeskFirstScreen(t *testing.T) {
	skipWithoutBrowser(t)
	list := deskMakers(t)
	list[2].Claims = true
	list[3].Trailer = "https://video.example.org/yard"
	const front = `(() => { const f = document.querySelector("#stage"), at = f.getBoundingClientRect(), c = f.contentDocument.querySelector(".cover.sent").getBoundingClientRect(), by = at.width / f.offsetWidth;
		return at.top + c.bottom * by <= document.querySelector(".yes").getBoundingClientRect().top && at.top + c.top * by >= 0; })()`
	for _, size := range [][2]int64{{390, 664}, {390, 844}, {360, 640}, {320, 568}, {1440, 900}} {
		t.Run(fmt.Sprintf("first-%d-%d", size[0], size[1]), func(t *testing.T) {
			s, revisions := startDesk(t, list)
			adminCommand(t, s, "showcase-approve", revisions[1])
			changed := changeLive(t, s, "quiet-water", revisions[2])
			p := newTab(t, viewport{name: t.Name()[strings.LastIndex(t.Name(), "/")+1:], width: size[0], height: size[1], scale: 2, mobile: size[0] < 800})
			p.dir = stewardDir(t)
			phone(p, true)
			register(p, s, deskCode(t, s, "Sev's phone"))
			for _, c := range []struct {
				name, path string
				words      []string
			}{
				{"game", "/e/" + revisions[0], []string{"Steward's desk", "4 wait", "New game by Cy", "Play the game", "Approve"}},
				{"claims", "/e/" + revisions[2], []string{"Steward's desk", "4 wait", "Claims community computers. Check", "New app by Bo", "Open the app", "Approve"}},
				{"links", "/e/" + revisions[3], []string{"Steward's desk", "4 wait", "One more link: Watch the trailer. Open it", "New game by Мария", "Play the game", "Approve"}},
				{"change", "/e/" + changed + "?newer=1", []string{"Steward's desk", "4 wait", "This is a newer version.", `Look twice: the title mixes alphabets: "Quiet W\u0430ter".`,
					"Look twice: the address is new: it was https://water.example.org/.", "New: title, address, picture. Compare", "A change by Ada", "Play the game", "Approve"}},
			} {
				openDesk(p, deskAt(s, c.path))
				frameReady(p)
				deskFaults(t, p, c.name)
				p.snap(c.name, "")
				for _, sel := range []string{".yes .open", ".yes .big"} {
					if !onScreen(p, sel) {
						t.Errorf("%s: %s is out of sight", c.name, sel)
					}
				}
				if c.name != "change" && !eval[bool](p, "the front of the box in sight", front) {
					t.Errorf("%s: the front of the box is out of sight", c.name)
				}
				if size[0] >= 800 {
					continue
				}
				got := eval[[]string](p, "the words on the first screen", deskWords)
				got = slices.DeleteFunc(got, func(w string) bool { // a taller phone has room for a row more
					return size[1] == 844 && slices.Contains([]string{"Phone", "Laptop", "Its page", "Premiere"}, w)
				})
				if size[0] == 320 && c.name == "change" {
					continue // the warnings fill it
				}
				if !slices.Equal(got, c.words) {
					t.Errorf("%s: the first screen says %q, want %q", c.name, got, c.words)
				}
			}
			deskFinish(p, s)
		})
	}
}

// changeLive sends a new version of a live entry past the API: with a letter of another alphabet in its title,
// at a new address, and with the picture of the version other.
func changeLive(t *testing.T, s *site, name, other string) string {
	t.Helper()
	e := must2(t)(s.st.LiveShowcaseEntry(t.Context(), name))
	e.Revision, e.State, e.SentAt, e.Look, e.Front = "rev_again", store.EntryWaiting, time.Now().UTC(), store.ShowcaseLook{}, store.ShowcaseFront{}
	e.Title, e.Address = "Quiet W\u0430ter", "https://other.example.org/"
	e.Cover = must2(t)(s.st.ShowcaseEntryAt(t.Context(), other)).Cover
	if err := s.st.SendShowcaseEntry(t.Context(), e, store.DefaultEntryLimits); err != nil {
		t.Fatal(err)
	}
	return e.Revision
}

// TestDeskInOneHand: on phones of three widths, with words of the usual size and of twice that, every page
// fits the screen. What asks for a second look stands above the box, the answers stay in sight, and after an
// approval the first screen has Undo and the place in front.
func TestDeskInOneHand(t *testing.T) {
	skipWithoutBrowser(t)
	for _, size := range [][2]int64{{320, 568}, {390, 844}, {430, 932}} {
		for _, big := range []bool{false, true} {
			name := fmt.Sprintf("hand-%d", size[0])
			if big {
				name += "-big"
			}
			t.Run(name, func(t *testing.T) {
				s, revisions := startDesk(t, deskMakers(t))
				adminCommand(t, s, "showcase-approve", revisions[1])
				changed := changeLive(t, s, "quiet-water", revisions[2])
				p := newTab(t, viewport{name: name, width: size[0], height: size[1], scale: 2, mobile: true})
				p.dir = stewardDir(t)
				if big {
					biggerText(p)
				}
				see := func(what string) {
					t.Helper()
					settleDesk(p)
					deskFaults(t, p, what)
					p.snap(what, "")
				}
				p.expect("/e/"+changed, 401)
				openDesk(p, deskAt(s, "/e/"+changed))
				see("door")
				phone(p, true)
				openDesk(p, deskAt(s, "/register"))
				see("register")
				register(p, s, deskCode(t, s, "Sev's phone"))
				see("home")
				openDesk(p, deskAt(s, "/e/"+changed+"?newer=1"))
				frameReady(p)
				see("entry")
				p.snap("entry-whole", "main")
				for _, sel := range []string{".yes .big", ".yes .open", ".notices .check"} {
					if !onScreen(p, sel) && (sel != ".notices .check" || !big || size[0] > 320) {
						t.Errorf("%s is out of sight on the entry", sel)
					}
				}
				p.click(".dress > summary")
				see("dress")
				p.click(`[data-sheet="decline"]`)
				p.wait("the sheet", `document.querySelector("#sheet-decline").open`, 5*time.Second)
				see("decline")
				p.click(`#sheet-decline [data-close]`)
				p.click(".decide .big")
				p.wait("the approval", `location.pathname === "/n/quiet-water"`, 20*time.Second)
				see("approved")
				p.snap("approved-whole", "main")
				if !onScreen(p, ".btn.undo") && (!big || size[0] > 320) {
					t.Error("Undo is out of sight after an approval")
				}
				if !big && size[0] > 320 && !onScreen(p, `form[action$="/front"] button`) {
					t.Error("the button that puts the box in front is out of sight after an approval")
				}
				p.click(`form[action$="/front"] button`)
				p.wait("in front", `document.querySelector("#front-title").textContent === "It stands in front"`, 10*time.Second)
				see("in-front")
				p.click(`form[action$="/unfront"] button`)
				p.wait("not in front", `document.querySelector("#front-title").textContent === "Put it in front"`, 10*time.Second)
				p.click(`form[action$="/remove"] button`)
				p.wait("taken down", `document.querySelector("#after-title")?.textContent === "Taken down"`, 10*time.Second)
				see("taken-down")
				p.click(`form[action$="/undo"] button`)
				p.wait("undone", `location.pathname === "/n/quiet-water"`, 10*time.Second)
				deskFinish(p, s)
			})
		}
	}
}

// TestDeskWithoutScripts: with the desk open, every choice works as a plain form.
func TestDeskWithoutScripts(t *testing.T) {
	skipWithoutBrowser(t)
	s, revisions := startDesk(t, deskMakers(t)[:2])
	p := newTab(t, viewport{name: "desk-plain-390", width: 390, height: 844, scale: 1, mobile: true})
	p.dir = stewardDir(t)
	phone(p, true)
	register(p, s, deskCode(t, s, "Sev's phone"))
	p.do("no scripts", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.SetBlockedURLs, network.SetBlockedURLsParams{URLPatterns: []*network.BlockPattern{{URLPattern: "*://*:*/desk.js", Block: true}}})
		return err
	}))
	open := func(path, sel string) {
		t.Helper()
		p.do("open "+path, chromedp.Navigate(deskAt(s, path)))
		p.wait(sel, `document.readyState === "complete" && document.querySelector(`+jsString(sel)+`) !== null && !document.documentElement.classList.contains("js")`, 15*time.Second)
	}
	path := "/e/" + revisions[1]
	open(path, ".show-it")
	p.click(".dress > summary")
	p.click(`input[name="letters"][value="leaf"]`)
	p.click(".show-it")
	p.wait("the box with the choice", `location.search.includes("letters=leaf") && document.querySelector("#so").textContent.startsWith("Leaf")`, 10*time.Second)
	p.click(`.views [value="laptop"]`)
	p.wait("the other view with the choice kept", `location.search.includes("view=laptop") && location.search.includes("letters=leaf")`, 10*time.Second)
	p.snap("tried", "")
	p.click(`.decide a[href$="/ask"]`)
	p.wait("the sheet as a page", `location.pathname.endsWith("/ask") && document.querySelector("textarea") !== null`, 10*time.Second)
	p.snap("ask", "")
	open(path+"?letters=leaf&view=phone", ".decide .big")
	p.click(".decide .big")
	p.wait("the approval", `location.pathname === "/n/quiet-water"`, 15*time.Second)
	if e := must2(t)(s.st.LiveShowcaseEntry(t.Context(), "quiet-water")); e.Look.Letters != "leaf" {
		t.Errorf("approved in %q", e.Look.Letters)
	}
}

// TestDeskKinds: each of the nine categories has its page on the desk, on a phone and a laptop, with its own
// words, its extra links as buttons, and its object in the frame. Approve alone leaves the cover of a book as its
// maker sent it.
func TestDeskKinds(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []viewport{
		{name: "desk-kinds-1440", width: 1440, height: 900, scale: 1},
		{name: "desk-kinds-390", width: 390, height: 844, scale: 2, mobile: true},
		{name: "desk-kinds-320", width: 320, height: 568, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			s, revisions := startDesk(t, ofEveryKind(t, false))
			p := newTab(t, vp)
			p.dir = stewardDir(t)
			phone(p, true)
			register(p, s, deskCode(t, s, "Sev's phone"))
			p.snap("home", "main")
			for i, k := range web.Kinds() {
				openDesk(p, deskAt(s, "/e/"+revisions[i]))
				frameReady(p)
				deskFaults(t, p, k.Word)
				want := []string{k.Opens()}
				for _, o := range []web.Offer{k.Trailer, k.Shop} {
					if o.Verb != "" {
						want = append(want, o.Verb)
					}
				}
				if got := eval[[]string](p, "the buttons that open it", `[document.querySelector(".yes a.btn"), ...document.querySelectorAll(".under .btn")].filter((b) => b.checkVisibility()).map((b) => b.innerText.split("\n")[0].trim())`); !slices.Equal(got, want) {
					t.Errorf("%s: the buttons say %q, want %q", k.Word, got, want)
				}
				if k.Object != "box" && !eval[bool](p, "the object in the frame", `document.querySelector("#stage").contentDocument.querySelector(".as-`+k.Object+`") !== null`) {
					t.Errorf("a %s stands as a box in the frame", k.Word)
				}
				for _, sel := range []string{".yes .big", ".yes .open"} {
					if !onScreen(p, sel) {
						t.Errorf("%s: %s is out of sight", k.Word, sel)
					}
				}
				if high := eval[float64](p, "the bar", `document.querySelector(".yes").getBoundingClientRect().height`); high > 110 {
					t.Errorf("%s: the bar is %v px high", k.Word, high)
				}
				p.snap(k.Word, "main")
				p.click(`.views [value="page"]`)
				frameReady(p)
				p.snap(k.Word+"-page", ".stage-win")
			}
			openDesk(p, deskAt(s, "/e/"+revisions[2]))
			p.click(".decide .big")
			p.wait("the approval", `location.pathname === "/n/book-one"`, 20*time.Second)
			settleDesk(p)
			deskFaults(t, p, "the live book")
			p.snap("book-live", "main")
			if e := must2(t)(s.st.LiveShowcaseEntry(t.Context(), "book-one")); e.Look.Letters != "none" || !bytes.Equal(e.Look.Cover, e.Cover) {
				t.Errorf("the book went live as %q with a cover of its own: %v", e.Look.Letters, !bytes.Equal(e.Look.Cover, e.Cover))
			}
			deskFinish(p, s)
		})
	}
}
