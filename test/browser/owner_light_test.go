// The light of an owner who is signed in (ADR 0104): the one line of the Start menu and its form, the light beside the
// clock with its tip and its window, and the line on the last step of joining. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestOwnerLight' ./test/browser/
package browser

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/web"
)

const (
	// lightSays is what the light tells: its picture and its name for a screen reader, or "none".
	lightSays = `(() => { const l = document.querySelector(".own-light"); if (!l || !l.checkVisibility()) return "none";
		return l.querySelector("img").getAttribute("src").match(/owner-([a-z]+)-24/)[1] + ": " + l.getAttribute("aria-label").replace("Your status: ", ""); })()`
	// lightOpen is whether its window is open, and lightWindow what stands in it: the title, the lines, the choice that is
	// pressed and the buttons at its foot.
	lightOpen   = `!!document.querySelector("#own-status")?.matches(":popover-open")`
	lightWindow = `(() => { const w = document.querySelector("#own-status"), t = (s) => [...w.querySelectorAll(s)].filter((e) => e.checkVisibility()).map((e) => e.textContent.trim()).join(" / ");
		return [t("h2"), t(".own-in > p:not(.visually-hidden)"), t('.row[aria-pressed="true"]'), t(".own-foot button")].join(" | "); })()`
	lightStore = `JSON.stringify(Object.entries(localStorage))`
	lightForm  = `!!document.querySelector("#go-online")?.open`
	onlineNow  = "online: You are online, as the owner of alice"

	// lightLooks is where each part of one of its two windows stands in it, and how it is drawn, a line for each.
	lightLooks = `((sel) => { const w = document.querySelector(sel), o = w.getBoundingClientRect();
		return [w, ...w.querySelectorAll("*")].filter((e) => e.checkVisibility() && !e.closest(".visually-hidden")).map((e) => { const r = e.getBoundingClientRect(), s = getComputedStyle(e);
			return [e.tagName.toLowerCase() + "." + e.className, ...[r.left - o.left, r.top - o.top, r.width, r.height].map(Math.round), s.color, s.backgroundColor, s.fontSize, s.fontWeight, s.fontFamily.slice(0, 20), s.textDecorationLine].join(" "); }).join("\n") + "\n"; })`
)

// goesOnline signs the owner of a box in with the form of the Start menu, on the page that is open.
func (p *tab) goesOnline(box, key string) {
	p.t.Helper()
	p.click(".task .start")
	p.wait("the Start menu", `document.querySelector("#menu").matches(":popover-open")`, 5*time.Second)
	p.click("#way-in")
	p.wait("the form", lightForm+` && document.activeElement.id === "go-online-box"`, 5*time.Second)
	p.typeInto("#go-online-box", box)
	p.typeInto("#go-online-key", key)
	p.do("Enter", chromedp.KeyEvent(kb.Enter))
	p.wait("the window of the light", lightOpen+` && !`+lightForm, 10*time.Second)
}

// lightOpens opens the window of the light, and lightShuts closes it.
func (p *tab) lightOpens() {
	p.t.Helper()
	if !eval[bool](p, "the window of the light", lightOpen) {
		p.click(".own-light")
		p.wait("the window of the light", lightOpen, 5*time.Second)
	}
}

func (p *tab) lightShuts() {
	p.t.Helper()
	p.do("Escape", chromedp.KeyEvent(kb.Escape))
	p.wait("the window of the light away", `!`+lightOpen, 5*time.Second)
}

// chooses presses Online, Away or Offline in the window of the light.
func (p *tab) chooses(word string) {
	p.t.Helper()
	p.lightOpens()
	p.click(`#own-status .row[data-status="` + word + `"]`)
}

// quietFor puts the last input back in time and has the page look, as its own timer would.
func (p *tab) quietFor(minutes string) {
	p.t.Helper()
	eval[string](p, "quiet for "+minutes+" minutes", `(localStorage.setItem("ct.presence.input.v1", String(Date.now() - `+minutes+` * 60000)),
		document.dispatchEvent(new Event("visibilitychange")), "")`)
}

// moves is input that is no press: the pointer over the page.
func (p *tab) moves() {
	p.t.Helper()
	eval[string](p, "move the pointer", `(document.body.dispatchEvent(new PointerEvent("pointermove", { bubbles: true })), "")`)
}

// lit waits for the light to say want.
func (p *tab) lit(what, want string) {
	p.t.Helper()
	p.wait(what+": "+want, lightSays+` === `+jsString(want), 10*time.Second)
}

// TestOwnerLightWayIn: a visitor finds one line at the foot of the Start menu and nothing else. It opens a form that a
// password manager knows: the box is the user's name, the owner key the password. The form says who sees the status
// before the first time, names what is missing, and forgets the key as it closes.
func TestOwnerLightWayIn(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []viewport{
		{name: "light-in-1440", width: 1440, height: 900, scale: 1},
		{name: "light-in-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "light-in-320", width: 320, height: 568, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			s := startSite(t)
			alice := enrollOverHTTPAt(t, s, "alice", "Vancouver")
			p := newTab(t, vp)
			p.expect("/api/presence", http.StatusUnauthorized)
			p.expect("/api/presence", http.StatusForbidden)
			openShowcase(p, s.origin+"/dashboard")
			p.snap("nobody", "")
			if got := eval[string](p, "what a visitor has of it", lightSays+` + " " + document.querySelectorAll(".own-light, .own-tip, #own-status, #go-online").length`); got != "none 0" {
				t.Errorf("a visitor's page has %s", got)
			}
			p.click(".task .start")
			p.wait("the Start menu", `document.querySelector("#menu").matches(":popover-open")`, 5*time.Second)
			p.do("to the last line", chromedp.Evaluate[chromedp.Void](`document.querySelector("#way-in").scrollIntoView({ block: "nearest" })`))
			p.snap("menu", "")
			p.click("#way-in")
			p.wait("the form", lightForm+` && document.activeElement.id === "go-online-box" && !document.querySelector("#menu").matches(":popover-open")`, 5*time.Second)
			p.snap("form", "")
			if got := eval[string](p, "the form", `(() => { const f = document.querySelector("#go-online form"), i = [...f.querySelectorAll("input")];
				return i.map((e) => [e.labels[0].textContent, e.type, e.name, e.autocomplete].join(" ")).join(", ") + " | " + f.querySelector("p").textContent + " | " + f.querySelector("[type=submit]").textContent + " | " +
					f.querySelector(".acts a").textContent + " " + f.querySelector(".acts a").getAttribute("href") + " " + f.querySelector(".acts a").target; })()`); got !=
				"Name of your box text username username, Owner key password password current-password | Show that you are here, beside your box. Everyone can see it. | Go online | Lost the key? Message the Sysop /sysop _blank" {
				t.Errorf("the form reads %q", got)
			}
			p.click("#go-online summary")
			for _, f := range eval[[]string](p, "faults", pageFaults) {
				t.Errorf("with the form open: %s", f)
			}
			p.snap("form-open", "")
			p.click("#go-online summary")

			// The browser's own password manager is offered the key once it has opened the box, and nothing of ours has it.
			eval[string](p, "a password manager", `(window.__offered = [], window.PasswordCredential = function (d) { Object.assign(this, d); },
				Object.defineProperty(navigator, "credentials", { value: { store: async (c) => { window.__offered.push(c.id + " " + c.password.slice(0, 4)); } } }), "")`)
			const answer = `document.querySelector("#go-online .message").textContent + " " + document.activeElement.id`
			for _, step := range []struct{ box, key, want string }{
				{"", "", "Type the name of your box first. go-online-box"},
				{"alice", "", "Paste the owner key first. go-online-key"},
				{"al ice", "", "We found no computer with this name. Check the name and try again. go-online-box"},
				{"alice", "ctk_••••••", "We do not know this key. Check that you copied all of it, and try again. go-online-key"}, // the dots that hide one
				{"alice", "ctk_nobody", "We do not know this key. Check that you copied all of it, and try again. go-online-key"},
				{"cedar", alice, "This owner key does not fit the box. Check the key and the name of the box, and try again. go-online-key"},
			} {
				p.fill("#go-online-box", step.box)
				p.fill("#go-online-key", step.key)
				p.do("submit", chromedp.Evaluate[chromedp.Void](`document.querySelector("#go-online form").requestSubmit()`))
				p.wait(step.want, answer+` === `+jsString(step.want), 5*time.Second)
			}
			p.snap("form-refused", "")
			if got := eval[string](p, "the store and the password manager", lightStore+` + window.__offered.join()`); got != "[]" {
				t.Error("a sign-in that did not go through leaves something in the store, or offers its key to be saved")
			}
			p.do("Escape", chromedp.KeyEvent(kb.Escape))
			p.wait("the form away", `!`+lightForm+` && document.querySelector("#go-online-key").value === ""`, 5*time.Second)

			p.goesOnline("alice", alice)
			p.lit("signed in", onlineNow)
			if got := eval[[]string](p, "what it was offered", `window.__offered`); !slices.Equal(got, []string{"alice ctk_"}) {
				t.Errorf("the password manager was offered %q", got)
			}
			if eval[bool](p, "the owner key", `(location.href + document.cookie + `+lightStore+` + JSON.stringify(sessionStorage) + document.querySelector("#go-online-key").value).includes("ctk_")`) {
				t.Error("the owner key stays in the address, the store or the form")
			}
			p.snap("online", "")
			p.lightShuts()
			p.click(".task .start")
			p.wait("the line once signed in", `document.querySelector("#way-in").textContent.trim() === "You are onlineOwner of alice"`, 5*time.Second)
			p.do("to the last line", chromedp.Evaluate[chromedp.Void](`document.querySelector("#way-in").scrollIntoView({ block: "nearest" })`))
			p.snap("menu-online", "")
			p.click("#way-in")
			p.wait("it opens the window of the light", lightOpen, 5*time.Second)
			p.finish(s)
		})
	}
}

// TestOwnerLightKeys: the light, its tip and its window work with the keyboard. Enter opens the window on the choice that
// stands, Tab and Enter change it, Escape goes back to the light. It works over a window that fills the screen as well.
func TestOwnerLightKeys(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	alice := enrollOverHTTPAt(t, s, "alice", "Vancouver")
	p := newTab(t, viewport{name: "light-keys", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/dashboard")
	p.goesOnline("alice", alice)
	p.lit("signed in", onlineNow)
	p.lightShuts()
	const (
		tip   = `(() => { const t = document.querySelector(".own-tip"); return t.checkVisibility() ? t.textContent : "no tip"; })()`
		focus = `(document.activeElement.dataset.status || document.activeElement.className || document.activeElement.textContent.trim())`
	)
	p.do("elsewhere", chromedp.Evaluate[chromedp.Void](`document.activeElement.blur()`))
	p.do("the pointer on the light", chromedp.Evaluate[chromedp.Void](`document.querySelector(".own-light").dispatchEvent(new PointerEvent("pointerenter", { pointerType: "mouse" }))`))
	if got := eval[string](p, "the tip", tip); got != "You are online, as the owner of alice" {
		t.Errorf("the tip says %q", got)
	}
	p.snap("tip", "")
	p.do("the pointer away", chromedp.Evaluate[chromedp.Void](`document.querySelector(".own-light").dispatchEvent(new PointerEvent("pointerleave"))`))
	if got := eval[string](p, "the tip", tip); got != "no tip" {
		t.Errorf("with the pointer away the tip says %q", got)
	}

	at := func(what, key, want string) {
		t.Helper()
		p.press(what, key)
		p.wait(what+": the focus on "+want, focus+` === `+jsString(want), 5*time.Second)
	}
	p.do("to the last part", chromedp.Evaluate[chromedp.Void](`[...document.querySelectorAll(".task .parts a")].at(-1).focus()`))
	for range 4 {
		p.press("Tab", kb.Tab)
		if eval[string](p, "the focus", focus) == "own-light" {
			break
		}
	}
	p.wait("the tip with the Tab key", tip+` === "You are online, as the owner of alice"`, 5*time.Second)
	at("Enter", kb.Enter, "online")
	if got := eval[string](p, "the tip", tip); got != "no tip" {
		t.Errorf("over its open window the tip says %q", got)
	}
	at("Tab", kb.Tab, "away")
	p.press("Enter on Away", kb.Enter)
	p.lit("away", "away: You are away, as the owner of alice")
	p.wait("the choice is said", `document.querySelector("#own-status .visually-hidden").textContent === "You are away. Everyone can see that you are away, beside your box alice."`, 5*time.Second)
	at("Escape", kb.Escape, "own-light")
	at("Enter again", kb.Enter, "away")
	at("Escape again", kb.Escape, "own-light")

	// A screen reader hears the lines of the window as it opens. Tab past its last button goes on, and the window shuts.
	p.press("Enter once more", kb.Enter)
	p.wait("the window", lightOpen, 5*time.Second)
	if got := eval[string](p, "what describes the window", `document.querySelector("#own-status").getAttribute("aria-describedby").split(" ").map((id) => document.getElementById(id).textContent).join("|")`); got != "Everyone can see that you are away, beside your box alice.|" {
		t.Errorf("the window is described by %q", got)
	}
	for range 4 {
		p.press("Tab", kb.Tab)
	}
	p.wait("the window shut behind the focus", `!`+lightOpen+` && !document.activeElement.closest("#own-status")`, 5*time.Second)

	p.click(".window .tb-max")
	p.wait("a window over the screen", `!!document.querySelector(".window.is-max")`, 5*time.Second)
	p.chooses("online")
	p.lit("over a window that fills the screen", onlineNow)
	p.snap("over-a-window", "")
	p.lightShuts()
	if !eval[bool](p, "the window still fills the screen", `!!document.querySelector(".window.is-max")`) {
		t.Error("Escape in the window of the light shrank the window behind it")
	}
	p.finish(s)
}

// TestOwnerLightAtTheEnd (ADR 0100): the last step of joining has the owner key and the question. Once the question is
// answered or left out, one line with one button takes its place: a press goes online with the key that the page has.
// The next computer starts afresh.
func TestOwnerLightAtTheEnd(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []viewport{
		{name: "light-join-1440", width: 1440, height: 900, scale: 1},
		{name: "light-join-390", width: 390, height: 844, scale: 1, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			const (
				offered = `document.querySelector("#live-online").checkVisibility()`
				line    = `document.querySelector("#live-online").innerText.replace(/\s+/g, " ").trim()`
			)
			s := startSite(t)
			p := newTab(t, vp)
			openSteps(p, s, "/#share-your-computer")
			p.toCommand(invited(t, s), "studio")
			p.joins(s)
			settles(p, "the question", whyAsked)
			if eval[bool](p, "a third task", offered) {
				t.Error("beside the key and the question the page asks for one more thing")
			}
			p.snap("question", "#enroll-live")
			p.click("#why-leave")
			settles(p, "the line", `!`+whyAsked+` && `+offered)
			if got := eval[string](p, "the line", line); got != "You can also show everyone when you are here yourself. Go online" {
				t.Errorf("the line says %q", got)
			}
			p.noFaults("with the line")
			p.centres("#live-online")
			p.snap("offered", "")
			p.block(true)
			p.click("#live-online button")
			settles(p, "the server away", `document.querySelector("#live-online-result").textContent === "Cannot reach the server. Check the connection and try again." && `+offered)
			p.block(false)
			p.click("#live-online button")
			p.lit("one press", "online: You are online, as the owner of studio")
			where := map[bool]string{false: "beside the clock.", true: "at the foot of the screen."}[vp.mobile]
			if got := eval[string](p, "the line", line+` + document.querySelector("#live-online-result").textContent`); got != "You are online. To change it, press this picture "+where {
				t.Errorf("once online the line says %q", got)
			}
			if eval[bool](p, "its window", lightOpen) {
				t.Error("a window opens over the owner key")
			}
			p.noFaults("online")
			p.centres("#live-online")
			p.snap("online", "")

			// Signed out again, the line is back, and the page has forgotten the key: it asks for it.
			p.lightOpens()
			p.click(".own-foot button:last-child")
			settles(p, "the line once signed out", offered+` && `+line+`.endsWith("Go online")`)
			p.click("#owner-key-show")
			key := eval[string](p, "the key that the page shows", `document.querySelector("#owner-key-value").textContent`)
			p.click("#live-online button")
			p.wait("the form asks for the key", lightForm+` && document.querySelector("#go-online-box").value === "studio" && document.activeElement.id === "go-online-key"`, 5*time.Second)
			p.typeInto("#go-online-key", key)
			p.do("Enter", chromedp.KeyEvent(kb.Enter))
			p.wait("signed in once more", lightOpen+` && !`+lightForm, 10*time.Second)
			p.lightShuts()

			p.click("#share-another")
			p.toCommand(invited(t, s), "porch")
			p.joins(s)
			settles(p, "the question for the next one", whyAsked+` && !`+offered)
			p.typeInto("#why", "For the porch.")
			p.click("#why-save")
			settles(p, "the line for the next one", offered+` && `+line+`.endsWith("Go online")`)
			p.click("#live-online button")
			p.lit("both boxes", "online: You are online, as the owner of porch and studio")
			p.forgive()
			p.finish(s)
		})
	}
}

// TestOwnerLightAfterComingBack: a computer that comes back with its owner key and has its sentence is asked nothing, and
// its owner is offered the line at once.
func TestOwnerLightAfterComingBack(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	owner := enrollOverHTTPAt(t, s, "cedar", "Burnaby")
	admin(t, s, "profile", "cedar", "--description", "It would only gather dust.")
	p := newTab(t, viewport{name: "light-join-back", width: 1440, height: 900, scale: 1})
	openSteps(p, s, "/#share-your-computer")
	p.next()
	p.click(".again summary")
	p.fill("#start-owner-key", owner)
	p.next()
	p.fill("#box", "cedar")
	p.click("#start-button")
	p.stands("share 4; Step 4 of 4; Run one command on it")
	p.joins(s)
	settles(p, "the line without the question", `document.querySelector("#live-online").checkVisibility() && !`+whyAsked)
	p.click("#live-online button")
	p.lit("one press", "online: You are online, as the owner of cedar")
	p.finish(s)
}

// TestOwnerLightFits: with the light in the taskbar every page still fits the screen, from a small phone to a projector,
// and the light can be pressed. The tray of a phone holds it alone.
func TestOwnerLightFits(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	s.gw.Chat = web.Chat()
	for _, vp := range []viewport{
		{name: "light-320", width: 320, height: 568, scale: 1, mobile: true},
		{name: "light-375", width: 375, height: 667, scale: 1, mobile: true},
		{name: "light-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "light-430", width: 430, height: 932, scale: 1, mobile: true},
		{name: "light-701", width: 701, height: 900, scale: 1},
		{name: "light-768", width: 768, height: 1024, scale: 1},
		{name: "light-1024", width: 1024, height: 768, scale: 1},
		{name: "light-1241", width: 1241, height: 800, scale: 1},
		{name: "light-1440", width: 1440, height: 900, scale: 1},
		{name: "light-1920", width: 1920, height: 1080, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) {
			name := vp.name // a box of its own, since the gateway takes 120 words a minute for one
			key := enrollOverHTTPAt(t, s, name, "Vancouver")
			p := newTab(t, vp)
			openShowcase(p, s.origin+"/security")
			p.goesOnline(name, key)
			looks := ""
			for _, path := range append([]string{"/", "/messenger", "/hero/" + name, "/showcase", "/showcase/box-fighters"}, framedPages(t, s)...) {
				p.do("open "+path, chromedp.Navigate(s.origin+path))
				p.wait("the light on "+path, `document.readyState === "complete" && document.fonts.status === "loaded" && `+lightSays+` === "online: You are online, as the owner of `+name+`"`, 20*time.Second)
				if path != "/messenger" { // its own tests look at the chat
					for _, f := range eval[[]string](p, "faults", pageFaults) {
						t.Errorf("%s: %s", path, f)
					}
				}
				if got := eval[string](p, "the light", `(() => { const l = document.querySelector(".own-light"), r = l.getBoundingClientRect(), t = document.querySelector("nav.task").getBoundingClientRect(), out = [];
					if (r.left < 0 || r.right > innerWidth || r.top < t.top || r.bottom > t.bottom + 1) out.push("stands outside the taskbar");
					if (document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)?.closest("button") !== l) out.push("is covered");
					if (r.width < 32 || r.height < 32) out.push("is " + r.width + " by " + r.height + " px");
					if (innerWidth <= 700 && [...document.querySelectorAll(".tray > *")].filter((e) => e.checkVisibility()).length !== 1) out.push("has company in a phone's tray");
					return out.join(", "); })()`); got != "" {
					t.Errorf("%s: the light %s", path, got)
				}
				p.snap("taskbar"+strings.ReplaceAll(path, "/", "-"), "")

				// The sheets of the pages draw their own rows, fields and lines. None of that reaches in here.
				p.lightOpens()
				now := eval[string](p, "the window", lightLooks+`("#own-status")`)
				p.click(".own-foot button:nth-child(2)")
				p.wait("the form", lightForm, 5*time.Second)
				now += eval[string](p, "the form", lightLooks+`("#go-online")`)
				p.do("Escape", chromedp.KeyEvent(kb.Escape))
				p.wait("the form away", `!`+lightForm, 5*time.Second)
				if looks == "" {
					looks = now
				}
				if strings.HasPrefix(path, "/showcase") && vp.width >= 1920 {
					continue // those pages have a size of their own there
				}
				if a, b := strings.Split(looks, "\n"), strings.Split(now, "\n"); len(a) == len(b) {
					for i := range a {
						if a[i] != b[i] {
							t.Errorf("%s draws the light's window its own way:\n%s\nwant\n%s", path, b[i], a[i])
						}
					}
				} else {
					t.Errorf("%s: the light's window has %d parts, want %d", path, len(b), len(a))
				}
			}
			p.lightOpens()
			for _, f := range eval[[]string](p, "faults", pageFaults) {
				t.Errorf("with its window open: %s", f)
			}
			if got := eval[string](p, "the window in sight", overTask+`(document.querySelector("#own-status"))`); got != "" {
				t.Errorf("the window of the light stands from %s", got)
			}
			p.finish(s)
		})
	}
}

// TestOwnerLightBoxAddress: the messenger at a box's own address has another store, so it has neither the line of the
// Start menu nor a light.
func TestOwnerLightBoxAddress(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	s.gw.Chat = web.Chat()
	enrollOverHTTPAt(t, s, box, "Vancouver")
	p := newTab(t, viewport{name: "light-box", width: 390, height: 844, scale: 1, mobile: true})
	p.do("open the box's own address", chromedp.Navigate(strings.Replace(s.origin, "://", "://"+box+".", 1)+"/"))
	p.wait("the page", `document.readyState === "complete" && !!window.CTPresence`, 20*time.Second)
	if got := eval[string](p, "what it has", lightSays+` + " " + !!document.querySelector("#way-in") + " " + CTPresence.status()`); got != "none false off" {
		t.Errorf("the box's own address has %s", got)
	}
	p.finish(s)
}

// adds signs the owner in for one more box with "Add a box" in the window of the light.
func (p *tab) adds(box, key string) {
	p.t.Helper()
	p.lightOpens()
	p.click(".own-foot button:nth-child(2)")
	p.wait("the form for one more", lightForm+` && document.querySelector("#go-online [type=submit]").textContent === "Add a box"`, 5*time.Second)
	p.typeInto("#go-online-box", box)
	p.typeInto("#go-online-key", key)
	p.do("Enter", chromedp.KeyEvent(kb.Enter))
	p.wait("the window of the light", lightOpen+` && !`+lightForm, 10*time.Second)
}

// TestOwnerLightKeyStaysIn: some password managers send a form by themselves, past the page's own listener. The owner
// key then stays out of the address.
func TestOwnerLightKeyStaysIn(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	p := newTab(t, viewport{name: "light-submit", width: 390, height: 844, scale: 1, mobile: true})
	openShowcase(p, s.origin+"/badges")
	p.click(".task .start")
	p.click("#way-in")
	p.wait("the form", lightForm, 5*time.Second)
	p.fill("#go-online-box", "alice")
	p.fill("#go-online-key", "ctk_your_key")
	p.do("send the form by script", chromedp.Evaluate[chromedp.Void](`void setTimeout(() => HTMLFormElement.prototype.submit.call(document.querySelector("#go-online form")), 0)`))
	pause(t.Context(), 1500*time.Millisecond)
	if got := eval[string](p, "the address", `location.pathname + location.search`); got != "/badges" {
		t.Errorf("a form that is sent by itself opens %d characters of address with the owner key in it", len(got))
	}
	p.finish(s)
}

// TestOwnerLightWaits: before the server has taken a status, neither the light's window nor its tip says that everyone
// sees it.
func TestOwnerLightWaits(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	alice := enrollOverHTTPAt(t, s, "alice", "Vancouver")
	p := newTab(t, viewport{name: "light-waits", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/badges")
	p.goesOnline("alice", alice)
	p.lit("signed in", onlineNow)
	const slow = `(window.kept = window.fetch, window.fetch = (u, i) => new Promise((go) => { window.__go = go; }).then(() => window.kept(u, i)), "")`
	eval[string](p, "slow the server", slow)
	for _, step := range []struct{ press, title, choice, say string }{
		{"away", "You are away", "Away", "Everyone can see that you are away, beside your box alice."},
		{"online", "You are online", "Online", "Everyone can see that you are here, beside your box alice."},
	} {
		p.chooses(step.press)
		p.wait(step.press+", before the answer", lightWindow+` === `+jsString(step.title+" | Telling the server. | "+step.choice+" | Add a box / Sign out"), 5*time.Second)
		eval[string](p, "the server answers", `(window.__go(), "")`)
		p.wait(step.press+", after the answer", lightWindow+` === `+jsString(step.title+" | "+step.say+" | "+step.choice+" | Add a box / Sign out"), 5*time.Second)
	}
	p.finish(s)
}

// TestOwnerLightNames: the form takes the name of the box, its address and the address of its Hero Profile. The address
// of the site itself names no box.
func TestOwnerLightNames(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	alice := enrollOverHTTPAt(t, s, "alice", "Vancouver")
	p := newTab(t, viewport{name: "light-names", width: 390, height: 844, scale: 1, mobile: true})
	openShowcase(p, s.origin+"/badges")
	p.click(".task .start")
	p.click("#way-in")
	p.wait("the form", lightForm, 5*time.Second)
	host := eval[string](p, "the site's own name", `location.hostname`)
	if got := eval[string](p, "the hint", `document.getElementById(document.querySelector("#go-online-box").getAttribute("aria-describedby"))?.textContent || ""`); got != "The short one, as in alice."+host {
		t.Errorf("the hint for the name says %q", got)
	}
	for _, typed := range []string{host, s.origin + "/", "https://" + host + "/dashboard", "Alice's Studio"} {
		p.fill("#go-online-box", typed)
		p.fill("#go-online-key", "ctk_your_key")
		p.do("submit", chromedp.Evaluate[chromedp.Void](`document.querySelector("#go-online form").requestSubmit()`))
		p.wait(typed+" is no box", `document.querySelector("#go-online .message").textContent === "We found no computer with this name. Check the name and try again."`, 5*time.Second)
		eval[string](p, "clear the answer", `(document.querySelector("#go-online .message").textContent = "", "")`)
	}
	p.do("Escape", chromedp.KeyEvent(kb.Escape))
	for _, typed := range []string{"Alice", "http://ALICE." + host + "/", s.origin + "/hero/alice", "communitytokens.org/hero/alice#your-box"} {
		p.wait("the form away", `!`+lightForm, 5*time.Second)
		p.goesOnline(typed, alice)
		p.lit(typed, onlineNow)
		p.click(".own-foot button:last-child")
		p.wait("signed out", lightSays+` === "none"`, 5*time.Second)
	}
	p.finish(s)
}

// TestOwnerLightLeavesOne: an owner of several boxes adds one and takes one away, and their status stands meanwhile. The
// Hero Profile of a box has the button, and the window has it for a box whose sign-in ended. The line there tells where
// the light is: beside the clock where the taskbar has one.
func TestOwnerLightLeavesOne(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	keys := map[string]string{}
	for _, name := range []string{"alice", "bob", "cedar"} {
		keys[name] = enrollOverHTTPAt(t, s, name, "Vancouver")
	}
	p := newTab(t, viewport{name: "light-leaves", width: 768, height: 1024, scale: 1})
	p.expect("/api/presence", http.StatusUnauthorized)
	openShowcase(p, s.origin+"/hero/bob")
	p.wait("YourBox.exe", `!document.querySelector("#own-window").hidden`, 10*time.Second)
	const (
		row    = `document.querySelector("#own-share-row").innerText.replace(/\s+/g, " ").trim()`
		result = `document.querySelector("#own-share-result").textContent`
	)
	shown := func(what string, want ...string) {
		t.Helper()
		got := []string{}
		for _, name := range []string{"alice", "bob", "cedar"} {
			got = append(got, ownerShownBy(t, s, name))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: everyone sees %q, want %q", what, got, want)
		}
	}
	p.goesOnline("bob", keys["bob"])
	p.lightShuts()
	p.wait("the line of the one box", row+` === "You are online. To change it, press this picture at the foot of the screen."`, 5*time.Second)
	p.chooses("away")
	p.wait("away", lightWindow+`.startsWith("You are away | Everyone")`, 5*time.Second)
	p.adds("alice", keys["alice"])
	p.wait("still away, beside both", lightWindow+` === "You are away | Everyone can see that you are away, beside your boxes alice and bob. | Away | Add a box / Sign out"`, 5*time.Second)
	shown("one more box while away", "away", "away", "")
	p.chooses("offline")
	p.wait("offline", lightWindow+`.startsWith("You are offline | Others see")`, 5*time.Second)
	p.adds("cedar", keys["cedar"])
	p.wait("still offline", lightWindow+`.startsWith("You are offline | Others see your boxes alice, bob and cedar and nothing of you.")`, 5*time.Second)
	shown("one more box while offline", "", "", "")
	p.chooses("online")
	p.wait("online beside three", lightWindow+`.startsWith("You are online | Everyone can see that you are here, beside your boxes alice, bob and cedar.")`, 10*time.Second)
	shown("online beside three", "online", "online", "online")
	p.lightShuts()

	p.wait("the line of one of three", row+` === "You are online. To change it, press this picture at the foot of the screen. Leave bob out"`, 5*time.Second)
	p.snap("three", "#own-window")
	p.click("#own-share-row button")
	p.wait("bob left out", result+` === "You no longer show beside bob." && `+row+` === "Everyone can then see it, beside your box. Go online"`, 5*time.Second)
	p.lit("the light of two", "online: You are online, as the owner of alice and cedar")
	shown("bob left out", "online", "", "online")

	// The server is away as cedar is left out: the page says what may still show.
	openShowcase(p, s.origin+"/hero/cedar")
	p.wait("YourBox.exe", `!document.querySelector("#own-window").hidden`, 10*time.Second)
	p.wait("the line of cedar", row+`.endsWith("Leave cedar out")`, 5*time.Second)
	eval[string](p, "the server away", `(window.kept = window.fetch, window.fetch = () => Promise.reject(new TypeError("away")), "")`)
	p.click("#own-share-row button")
	p.wait("unheard", result+` === "The server has not confirmed it yet, so your status may show for up to 3 more minutes."`, 5*time.Second)
	eval[string](p, "the server back", `(window.fetch = window.kept, "")`)

	// Cedar joins again and its owner gives the name up: the window offers to leave it out, and the light is quiet again.
	p.adds("cedar", keys["cedar"])
	p.wait("beside two", lightWindow+`.startsWith("You are online | Everyone can see that you are here, beside your boxes alice and cedar.")`, 5*time.Second)
	admin(t, s, "release-name", "cedar")
	eval[string](p, "the next look", `(document.dispatchEvent(new Event("visibilitychange")), "")`)
	p.wait("cedar has ended", lightWindow+`.endsWith("Sign in again / Leave cedar out / Sign out")`, 10*time.Second)
	p.snap("ended", "")
	p.click(".own-foot button:nth-child(3)")
	p.wait("cedar left out", lightWindow+` === "You are online | Everyone can see that you are here, beside your box alice. | Online | Add a box / Sign out" &&
		document.activeElement.dataset.status === "online"`, 5*time.Second)
	openShowcase(p, s.origin+"/badges")
	p.lit("the next page", onlineNow)
	p.forgive()
	p.finish(s)

	wide := newTab(t, viewport{name: "light-leaves-wide", width: 1024, height: 768, scale: 1})
	openShowcase(wide, s.origin+"/hero/alice")
	wide.wait("YourBox.exe", `!document.querySelector("#own-window").hidden`, 10*time.Second)
	wide.goesOnline("alice", keys["alice"])
	wide.wait("the line where the taskbar has a clock", row+` === "You are online. To change it, press this picture beside the clock."`, 5*time.Second)
	if !eval[bool](wide, "the clock", `document.querySelector("#clock").checkVisibility()`) {
		t.Error("the line points at a clock that is not there")
	}
	wide.finish(s)
}

// TestOwnerLightOldPage: a page of the release before stays open in another tab of the browser, and shares whatever it
// finds under ct.presence.v1. Online after Offline puts nothing there that the server refuses, and a box that this page
// kept for Offline stays offline when the old page goes online beside another.
func TestOwnerLightOldPage(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	alice, bob := enrollOverHTTPAt(t, s, "alice", "Vancouver"), enrollOverHTTPAt(t, s, "bob", "Whistler")
	p := newTab(t, viewport{name: "light-old-page", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/badges")
	old := p.openTab("old")
	openShowcase(old, s.origin+"/security")
	p.goesOnline("alice", alice)
	p.adds("bob", bob)
	p.lit("beside both", "online: You are online, as the owner of alice and bob")
	const inStore = `Object.values(JSON.parse(localStorage.getItem("ct.presence.v1") || localStorage.getItem("ct.presence.kept.v1")).boxes).map((v) => v.pass)`
	before := eval[[]string](p, "the passes", inStore)
	eval[string](old, "an old page looks", `(window.__found = [], window.addEventListener("storage", (ev) => { if (ev.key === "ct.presence.v1" && ev.newValue) window.__found.push(ev.newValue); }), "")`)
	p.chooses("offline")
	p.wait("offline", lightWindow+`.startsWith("You are offline | Others see")`, 5*time.Second)
	kept := eval[string](p, "what waits", `localStorage.getItem("ct.presence.kept.v1")`)
	p.chooses("online")
	p.wait("online", lightWindow+`.startsWith("You are online | Everyone can see")`, 5*time.Second)
	old.wait("the old page finds both", `window.__found.length > 0 && Object.keys(JSON.parse(window.__found.at(-1)).boxes).length === 2`, 5*time.Second)
	found := eval[string](old, "what the old page found", `window.__found.join()`)
	for _, pass := range before {
		if strings.Contains(found, pass) {
			t.Error("the old page finds a pass that ended with Offline, and would sign the owner out")
		}
	}

	eval[string](p, "the old page went online beside alice alone", `(localStorage.setItem("ct.presence.kept.v1", `+jsString(kept)+`), (() => {
		const now = JSON.parse(localStorage.getItem("ct.presence.v1")); delete now.boxes.bob; localStorage.setItem("ct.presence.v1", JSON.stringify(now)); })(), "")`)
	openShowcase(p, s.origin+"/security")
	p.lit("beside alice alone", onlineNow)
	p.lightOpens()
	p.wait("the server has it", lightWindow+`.startsWith("You are online | Everyone can see that you are here, beside your box alice.")`, 5*time.Second)
	if got := eval[string](p, "the passes that share", `Object.keys(JSON.parse(localStorage.getItem("ct.presence.v1")).boxes).join()`); got != "alice" {
		t.Errorf("this browser shares beside %s, and its owner went online beside alice", got)
	}
	old.finish(s)
	p.finish(s)
}

// TestOwnerLightWithoutStore (ADR 0070): in a browser that refuses to keep anything, going online works in that page.
func TestOwnerLightWithoutStore(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	alice := enrollOverHTTPAt(t, s, "alice", "Vancouver")
	p := newTab(t, viewport{name: "light-no-store", width: 1440, height: 900, scale: 1})
	openShowcase(p, s.origin+"/badges")
	eval[string](p, "refuse to keep anything", `(Object.defineProperty(window, "localStorage", { get() { throw new DOMException("no", "SecurityError"); } }), "")`)
	p.goesOnline("alice", alice)
	p.lit("online", onlineNow)
	for _, step := range []struct{ press, want, everyone string }{
		{"away", "You are away | Everyone", "away"},
		{"offline", "You are offline | Others", ""},
		{"online", "You are online | Everyone", "online"},
	} {
		p.chooses(step.press)
		p.wait(step.press, lightWindow+`.startsWith(`+jsString(step.want)+`)`, 5*time.Second)
		if got := ownerShownBy(t, s, "alice"); got != step.everyone {
			t.Errorf("after %s everyone sees %q", step.press, got)
		}
	}
	p.click(".own-foot button:last-child")
	p.wait("signed out", lightSays+` === "none"`, 5*time.Second)
	if got := ownerShownBy(t, s, "alice"); got != "" {
		t.Errorf("after Sign out everyone sees %q", got)
	}
	p.finish(s)
}

// TestOwnerLightMenuFits: the Start menu with its seventeen lines, signed out and signed in with the longest name a box
// can have, is whole on every common screen, down to Pause motion. On a phone of 320 by 568 it scrolls by less than two
// lines, and what is below the edge comes up with it. No line is lower than 28 px, so a thumb hits it. The shelves have
// a size of their own on a big screen, where the menu fits too. The button Menu in the head opens the same menu below
// itself. There it ends above the taskbar as well, so the light stays in sight, and has the height of the head less.
func TestOwnerLightMenuFits(t *testing.T) {
	skipWithoutBrowser(t)
	s := startShelves(t)
	const box = "a-very-long-name-for-a-small-box"
	key := enrollOverHTTPAt(t, s, box, "Vancouver")
	for _, c := range []struct {
		width, height int64
		mobile        bool
		over          float64 // how far it may scroll
		below         float64 // the same below the button Menu, -1 where the head has none
	}{
		{1920, 945, false, 0, -1},
		{1920, 880, false, 0, -1},
		{1440, 900, false, 0, -1},
		{1366, 768, false, 0, -1},
		{1366, 650, false, 0, -1},
		{1280, 600, false, 0, 40},
		{768, 1024, false, 0, 0},
		{412, 780, true, 0, 0},
		{390, 844, true, 0, 0},
		{390, 664, true, 0, 0},
		{360, 640, true, 0, 12},
		{320, 568, true, 56, 84},
	} {
		size := strconv.FormatInt(c.width, 10) + "x" + strconv.FormatInt(c.height, 10)
		p := newTab(t, viewport{name: "light-menu-" + size, width: c.width, height: c.height, scale: 1, mobile: c.mobile})
		opens := func(who, path, door string, over float64) {
			t.Helper()
			who += map[bool]string{true: ", from the head"}[door == ".menu-door"]
			p.click(door)
			p.wait("the Start menu", `document.querySelector("#menu").matches(":popover-open")`, 5*time.Second)
			p.snap("menu "+strings.ReplaceAll(who, ",", ""), "")
			got := eval[[]float64](p, "the menu", `(() => { const m = document.getElementById("menu"), z = m.currentCSSZoom || 1, r = m.getBoundingClientRect(), t = document.querySelector("nav.task").getBoundingClientRect().top;
				const lines = [...m.querySelectorAll("a, button")].filter((e) => e.checkVisibility()).map((e) => e.getBoundingClientRect().height);
				return [r.height, (m.scrollHeight - m.clientHeight) * z, r.top, t - r.bottom, Math.min(...lines), Math.max(...lines), lines.length]; })()`)
			t.Logf("%s %s, %s: %.0f px high, scrolls by %.0f, lines from %.1f to %.1f px", size, path, who, got[0], got[1], got[4], got[5])
			if got[1] > over || got[2] < 0 || got[3] < 0 || got[6] != 18 {
				t.Errorf("%s %s, %s: the menu has %.0f lines, scrolls by %.0f px, begins at %.0f and ends %.0f px above the taskbar", size, path, who, got[6], got[1], got[2], got[3])
			}
			if got[4] < 27.9 {
				t.Errorf("%s %s, %s: a line is %.1f px high", size, path, who, got[4])
			}
			if cut := eval[float64](p, "the letters of the last line", `(() => { const l = document.querySelector("#way-in small"), r = document.createRange(); r.selectNodeContents(l);
				return r.getBoundingClientRect().bottom - l.getBoundingClientRect().bottom; })()`); cut > 0.1 {
				t.Errorf("%s %s, %s: the last line cuts %.1f px off letters such as g and y", size, path, who, cut)
			}
			if away := eval[string](p, "what is out of reach", `[...document.querySelectorAll('#menu a[href="/sysop"], #way-in, #menu .calm')].filter((e) => { e.scrollIntoView({ block: "nearest" });
				const r = e.getBoundingClientRect(), at = (y) => document.elementFromPoint(r.left + r.width / 2, y)?.closest("a, button") === e; return !at(r.top + 2) || !at(r.bottom - 2); }).map((e) => e.textContent.trim()).join(", ")`); away != "" {
				t.Errorf("%s %s, %s: out of reach: %s", size, path, who, away)
			}
			p.do("Escape", chromedp.KeyEvent(kb.Escape))
			p.wait("the menu away", `!document.querySelector("#menu").matches(":popover-open")`, 3*time.Second)
		}
		fits := func(who, path string) {
			t.Helper()
			opens(who, path, ".task .start", c.over)
			if door := eval[bool](p, "the button Menu", `document.querySelector(".menu-door").checkVisibility()`); door != (c.below >= 0) {
				t.Errorf("%s %s: the head has the button Menu: %v", size, path, door)
			} else if door {
				opens(who, path, ".menu-door", c.below)
			}
		}
		openShowcase(p, s.origin+"/showcase")
		fits("signed out", "/showcase")
		openShowcase(p, s.origin+"/bbs")
		fits("signed out", "/bbs")
		p.goesOnline(box, key)
		p.lightShuts()
		if got := eval[string](p, "the last line", `[...document.querySelectorAll("#way-in b, #way-in small")].map((e) => e.textContent).join(" / ")`); got != "You are online / Owner of "+box {
			t.Errorf("%s: the last line says %q", size, got)
		}
		fits("signed in", "/bbs")
		p.finish(s)
	}
}

// TestOwnerLightEverywhere: the light stands in one place on every kind of page: BBS.EXE, the messenger, a premiere and a
// wrong address, and on the front page, whose tray is a little closer, within 10 px of it. On a phone the premiere keeps
// Pause motion beside it, and BBS.EXE its Exit.
func TestOwnerLightEverywhere(t *testing.T) {
	skipWithoutBrowser(t)
	s := startPremieres(t)
	s.gw.Chat = web.Chat()
	key := enrollOverHTTPAt(t, s, "alice", "Vancouver")
	for _, vp := range []viewport{
		{name: "light-where-320", width: 320, height: 568, scale: 1, mobile: true},
		{name: "light-where-360", width: 360, height: 640, scale: 1, mobile: true},
		{name: "light-where-390", width: 390, height: 844, scale: 1, mobile: true},
		{name: "light-where-768", width: 768, height: 1024, scale: 1},
		{name: "light-where-1366", width: 1366, height: 768, scale: 1},
		{name: "light-where-1920", width: 1920, height: 1080, scale: 1},
	} {
		p := newTab(t, vp)
		p.do("take motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error { return setMotion(ctx, tg, "no-preference") })) // a premiere has its Pause motion then
		openShowcase(p, s.origin+"/")
		p.goesOnline("alice", key)
		p.lightShuts()
		var first []int
		for _, path := range []string{"/bbs", "/messenger", "/for-a-test/game", "/for-a-test/long", "/404", "/"} {
			p.do("open "+path, chromedp.Navigate(s.origin+path))
			p.wait("the page "+path, `document.readyState === "complete" && document.fonts.status === "loaded" && !!document.querySelector(".own-light") && !document.querySelector(".own-light").hidden`, 20*time.Second)
			p.snap("where"+strings.ReplaceAll(path, "/", "-"), "")
			at := eval[[]int](p, "the light", `(() => { const l = document.querySelector(".own-light"), r = l.getBoundingClientRect(), t = document.querySelector("nav.task").getBoundingClientRect();
				if (document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)?.closest("button") !== l) return [];
				return [innerWidth - r.right, innerHeight - r.bottom, r.width, r.height, t.height].map(Math.round); })()`)
			t.Logf("%s %s: from the right, from the foot, width, height, height of the taskbar: %v", vp.name, path, at)
			if first == nil {
				first = at
			}
			if path == "/" && vp.width > 700 && len(at) > 0 && at[0] <= first[0] && at[0] >= first[0]-10 { // about 8.5, which rounds either way with the width of the time
				at[0] = first[0]
			}
			if len(at) == 0 || !slices.Equal(at, first) {
				t.Errorf("%s %s: the light stands at %v, want %v as on the BBS (nothing: out of sight)", vp.name, path, at, first)
				continue
			}
			if path == "/bbs" && vp.width <= 700 && !eval[bool](p, "Exit", bbsExit) {
				t.Errorf("%s: Exit of the BBS is out of sight", vp.name)
			}
			if strings.HasPrefix(path, "/for-a-test") && vp.width <= 700 {
				if got := eval[string](p, "the taskbar of a premiere", `(() => { const c = document.querySelector(".tray .calm"), b = [...document.querySelectorAll(".task > .start, .task .parts, .tray .calm, .tray .own-light")].map((e) => e.getBoundingClientRect());
					const out = []; if (b.some((r, i) => i > 0 && r.left < b[i - 1].right - 1)) out.push("its parts lie on each other"); if (b.at(-1).right > innerWidth) out.push("wider than the screen");
					if (!c.checkVisibility()) out.push("no Pause motion"); return out.join(", "); })()`); got != "" {
					t.Errorf("%s %s: the taskbar: %s", vp.name, path, got)
				}
			}
			p.lightOpens()
			p.lightShuts()
		}
		p.finish(s)
	}
}
