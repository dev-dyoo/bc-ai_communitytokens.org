// The light of an owner who is signed in (ADR 0104): the one line of the Start menu and its form, the light beside the
// clock with its tip and its window, and the line on the last step of joining. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestOwnerLight' ./test/browser/
package browser

import (
	"net/http"
	"slices"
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
				return i.map((e) => [e.labels[0].textContent, e.type, e.name, e.autocomplete].join(" ")).join(", ") + " | " + f.querySelector(".own-lead p").textContent + " | " + f.querySelector("[type=submit]").textContent + " | " +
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

			const answer = `document.querySelector("#go-online .message").textContent + " " + document.activeElement.id`
			for _, step := range []struct{ box, key, want string }{
				{"", "", "Type the name of your box first. go-online-box"},
				{"alice", "", "Paste the owner key first. go-online-key"},
				{"al ice", "", "We found no computer with this name. Check the name and try again. go-online-box"},
				{"alice", "ctk_nobody", "We do not know this key. Check that you copied all of it, and try again. go-online-key"},
				{"cedar", alice, "This owner key does not fit the box. Check the key and the name of the box, and try again. go-online-key"},
			} {
				p.fill("#go-online-box", step.box)
				p.fill("#go-online-key", step.key)
				p.do("submit", chromedp.Evaluate[chromedp.Void](`document.querySelector("#go-online form").requestSubmit()`))
				p.wait(step.want, answer+` === `+jsString(step.want), 5*time.Second)
			}
			p.snap("form-refused", "")
			if got := eval[string](p, "the store", lightStore); got != "[]" {
				t.Error("a sign-in that did not go through leaves something in the store")
			}
			p.do("Escape", chromedp.KeyEvent(kb.Escape))
			p.wait("the form away", `!`+lightForm+` && document.querySelector("#go-online-key").value === ""`, 5*time.Second)

			// The browser's own password manager is offered the key once it has opened the box, and nothing of ours has it.
			eval[string](p, "a password manager", `(window.__offered = [], window.PasswordCredential = function (d) { Object.assign(this, d); },
				Object.defineProperty(navigator, "credentials", { value: { store: async (c) => { window.__offered.push(c.id + " " + c.password.slice(0, 4)); } } }), "")`)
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

			p.click("#share-another")
			p.toCommand(invited(t, s), "porch")
			p.joins(s)
			settles(p, "the question for the next one", whyAsked+` && !`+offered)
			p.typeInto("#why", "For the porch.")
			p.click("#why-save")
			settles(p, "the line for the next one", offered+` && `+line+`.endsWith("Go online")`)
			p.click("#live-online button")
			p.lit("both boxes", "online: You are online, as the owner of studio and porch")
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
