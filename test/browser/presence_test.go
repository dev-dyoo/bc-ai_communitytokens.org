// An owner's own status in headless Chrome, against a running gateway: one browser goes online, and another browser sees
// it. The way in, the light beside the clock and its window have tests of their own in owner_light_test.go. Only with
// CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestOwnerStatus' ./test/browser/
package browser

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/web"
)

// TestOwnerStatus (#436, ADR 0070, ADR 0104): an owner goes online with the name of the box and its owner key, which the
// site does not keep. A visitor in another browser then sees the box's status and the owner's side by side on the card
// and the profile, and the owner in the list of people. Away, ten quiet minutes, an hour of quiet, input in another tab,
// a closed tab, Offline and Sign out each show there. Everything fits a phone.
func TestOwnerStatus(t *testing.T) {
	skipWithoutBrowser(t)
	for _, vp := range []viewport{
		{name: "presence-1440x900", width: 1440, height: 900, scale: 1},
		{name: "presence-360x740", width: 360, height: 740, scale: 2, mobile: true},
	} {
		t.Run(vp.name, func(t *testing.T) {
			s := startSite(t)
			s.gw.Chat = web.Chat()
			alice := enrollOverHTTPAt(t, s, "alice", "Vancouver")
			bob := enrollOverHTTPAt(t, s, "bob", "Whistler")

			owner := newTab(t, vp)
			owner.expect("/api/presence", http.StatusForbidden)
			owner.expect("/api/presence", http.StatusUnauthorized) // a word still on its way when the other tab signs out
			owner.do("open the hero profile", chromedp.Navigate(s.origin+"/hero/alice"))
			owner.wait("YourBox.exe", `!document.querySelector("#own-window").hidden`, 10*time.Second)
			seen := vp
			seen.name = "presence-visitor" + strings.TrimPrefix(vp.name, "presence")
			visitor := newTab(t, seen) // a Chrome of its own, so a store of its own
			profile := visitor.openTab("profile")
			visitor.do("open the dashboard", chromedp.Navigate(s.origin+"/dashboard"))
			profile.do("open the same profile", chromedp.Navigate(s.origin+"/hero/alice"))

			// everywhere waits until the card, the profile and the list all show status; "" is blank.
			everywhere := func(what, status string) {
				t.Helper()
				card, row := `document.querySelector("#box-alice .status.owner")`, `document.querySelector('#people a[href="/hero/alice"]')`
				pill := `document.querySelector("#hero-owner")`
				if status == "" {
					visitor.wait(what+": the card and the list blank", card+`?.hidden === true && !`+row+` && !document.querySelector("#people-empty").hidden`, 20*time.Second)
					profile.wait(what+": the profile blank", pill+`.hidden && document.querySelector("#hero-status").textContent === "Box: offline"`, 20*time.Second)
					return
				}
				visitor.wait(what+": the card and the list", card+`?.hidden === false && `+card+`.textContent.trim() === "Owner: `+status+`" &&
					document.querySelector("#box-alice .status").textContent.trim() === "Box: offline" &&
					`+row+`?.closest("li").textContent.toLowerCase() === "owner of alice`+status+`"`, 20*time.Second)
				profile.wait(what+": the profile", `!`+pill+`.hidden && `+pill+`.textContent === "Owner: `+status+`" &&
					document.querySelector("#hero-status").textContent === "Box: offline"`, 20*time.Second)
			}
			// ago puts the last input back in time, as quiet minutes would, from a page that takes none.
			ago := func(p *tab, minutes string) {
				t.Helper()
				eval[string](p, "quiet for "+minutes+" minutes", `(localStorage.setItem("ct.presence.input.v1", String(Date.now() - `+minutes+` * 60000)), "")`)
			}

			everywhere("before", "")
			if got := eval[string](owner, "the light and the store", lightSays+` + `+lightStore); got != "none[]" {
				t.Errorf("before going online: %s, want no light and an empty store", got)
			}
			if got := owner.text(".own-share"); !strings.Contains(got, "Everyone can then see it, beside your box.") {
				t.Errorf("the box's page does not say who sees the status: %q", got)
			}

			// With the key in its field one press is enough. A key that does not fit is told there.
			owner.typeInto("#own-key", bob)
			owner.click("#own-share")
			owner.wait("the refusal", `document.querySelector("#own-share-result").textContent === "This owner key does not fit the box. Check the key and the name of the box, and try again." &&
				document.activeElement.id === "own-share"`, 5*time.Second)
			everywhere("after a refusal", "")
			owner.click("#own-forget")
			owner.typeInto("#own-key", alice)
			owner.do("focus the button", chromedp.Focus(chromedp.CSS("#own-share")))
			owner.do("press it", chromedp.KeyEvent(kb.Enter))
			owner.lit("on", onlineNow)
			where := map[bool]string{false: "beside the clock.", true: "at the foot of the screen."}[vp.mobile]
			if got, want := eval[string](owner, "the box's page", `document.querySelector("#own-share-row").innerText.trim()`), "You are online. To change it, press this picture "+where; got != want {
				t.Errorf("the box's page says %q, want %q", got, want)
			}
			everywhere("on", "online")
			if got := eval[string](owner, "the store", lightStore); strings.Contains(got, alice) || strings.Contains(got, "ctk_") || !strings.Contains(got, "cts_") {
				t.Error("the store holds the owner key, or no pass")
			}
			owner.wait("the owner's own profile", `document.querySelector("#hero-owner").textContent === "Owner: online"`, 10*time.Second)
			for _, p := range []*tab{owner, visitor, profile} {
				if w := eval[int64](p, "layout width", `window.innerWidth`); w != vp.width {
					t.Errorf("a page lays out %d px wide on a %d px screen: something is too wide", w, vp.width)
				}
			}
			checkNames(t, visitor)
			owner.lightOpens()
			owner.wait("the window", lightWindow+` === "You are online | Everyone can see that you are here, beside your box alice. | Online | Add a box / Sign out"`, 5*time.Second)
			owner.snap("window", "")
			owner.lightShuts()
			owner.snap("your-box", "#own-window")
			visitor.pick("alice")
			visitor.snap("card-online", "#box-alice")
			visitor.snapPart("people-online", "people-window") // its tab stays open, for the focus below
			profile.snap("profile-online", "#hero-window")

			owner.chooses("away")
			owner.lit("away by hand", "away: You are away, as the owner of alice")
			everywhere("away by hand", "away")

			// Bob comes online: he stands before alice, who is away. The focus stays on her link.
			visitor.do("focus alice", chromedp.Focus(chromedp.CSS(`#people a[href="/hero/alice"]`)))
			say := func(method, secret, body string) string {
				t.Helper()
				req, err := http.NewRequestWithContext(t.Context(), method, s.server+"/api/presence", strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Host = strings.TrimPrefix(s.origin, "http://")
				req.Header.Set("Authorization", "Bearer "+secret)
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = resp.Body.Close() }()
				var v struct {
					Pass string `json:"pass"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || resp.StatusCode != http.StatusOK {
					t.Fatalf("%s /api/presence: %d, %v", method, resp.StatusCode, err)
				}
				return v.Pass
			}
			const rows = `[...document.querySelectorAll("#people a")].map((a) => a.pathname).join(" ")`
			pass := say("POST", bob, `{"box":"bob"}`)
			say("PUT", pass, `{"page":"bbbbbbbbbbbbbbbb","status":"online"}`)
			visitor.wait("online before away", rows+` === "/hero/bob /hero/alice" && document.activeElement.pathname === "/hero/alice"`, 10*time.Second)
			visitor.snap("people-two", "#people-window")
			say("DELETE", pass, "")
			visitor.wait("bob gone at once", rows+` === "/hero/alice"`, 10*time.Second)
			visitor.snap("card-away", "#box-alice")
			visitor.snap("people-away", "#people-window")
			profile.snap("profile-away", "#hero-window")
			owner.chooses("online")
			everywhere("back by hand", "online")
			owner.lightShuts()

			// A second page of the same browser shares the clock: a quiet stretch shows as away, an hour
			// as blank, and input in either page brings the status back. The clock is the same at every
			// width, so the phone takes only the messenger of it.
			second := owner.openTab("second")
			second.expect("/api/presence", http.StatusUnauthorized)
			second.do("open the badges", chromedp.Navigate(s.origin+"/badges"))
			second.lit("the light there", onlineNow)
			if vp.mobile {
				second.do("to the messenger", chromedp.Navigate(s.origin+"/messenger"))
				second.lit("the light in the messenger", onlineNow)
				second.snap("messenger", "")
			} else {
				ago(second, "11")
				everywhere("ten quiet minutes", "away")
				owner.click("#own-title")
				everywhere("input in the first page", "online")
				ago(second, "61")
				owner.lit("an hour of quiet", "offline: You are offline for now")
				// The second page reloads, as a browser that restores its tabs does: that is no input.
				second.do("reload", chromedp.Reload())
				second.lit("still paused", "offline: You are offline for now")
				everywhere("an hour of quiet", "")
				owner.click("#own-title")
				everywhere("back after the hour", "online")

				// A page kept in the browser's cache and shown again after an hour says what holds now.
				eval[string](owner, "into the cache and out again", `(window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true })),
					localStorage.setItem("ct.presence.input.v1", String(Date.now() - 61 * 60000)),
					window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true })), "")`)
				owner.lit("after the cache", "offline: You are offline for now")
				owner.click("#own-title")
				everywhere("back from the cache", "online")

				// The first page leaves the site; the second still renews. Then the messenger, alone.
				second.lit("the second page", onlineNow)
				owner.do("leave the site", chromedp.Navigate("about:blank"))
				pause(t.Context(), 12*time.Second) // past the grace a closed page has
				everywhere("one page closed", "online")
				second.do("to the messenger", chromedp.Navigate(s.origin+"/messenger"))
				second.lit("the light in the messenger", onlineNow)
				second.snap("messenger", "")
				pause(t.Context(), 12*time.Second)
				everywhere("in the messenger alone", "online")
				second.do("leave the site too", chromedp.Navigate("about:blank"))
				everywhere("every page closed", "")
			}

			// Coming back takes no press: this browser is still signed in. Offline ends the status everywhere, and the
			// light stays to come back with. An older release would find nothing to share in its place of the store.
			owner.do("back to the profile", chromedp.Navigate(s.origin+"/hero/alice"))
			second.do("and to the badges", chromedp.Navigate(s.origin+"/badges"))
			everywhere("back on the site", "online")
			second.lit("on both pages", onlineNow)
			second.chooses("offline")
			second.wait("the words after Offline", lightWindow+` === "You are offline | Others see your box alice and nothing of you. On a shared computer, sign out when you leave. | Offline | Add a box / Sign out" &&
				document.activeElement.dataset.status === "offline"`, 5*time.Second)
			owner.lit("the other page follows", "offline: You are offline")
			everywhere("offline", "")
			if got := eval[string](second, "what an older release finds", `String(localStorage.getItem("ct.presence.v1")) + localStorage.getItem("ct.presence.input.v1")`); got != "nullnull" {
				t.Error("an older release would show this owner as online")
			}
			second.snap("offline", "")
			visitor.snap("people-nobody", "#people-window")

			// Online again at once, well within the three minutes in which the gateway refuses the old pass.
			second.chooses("online")
			everywhere("online again", "online")
			second.lightOpens()
			second.click(".own-foot button:last-child")
			second.wait("signed out", lightSays+` === "none" && !`+lightOpen, 5*time.Second)
			owner.wait("the other page follows", lightSays+` === "none" && document.querySelector("#own-share").checkVisibility()`, 5*time.Second)
			everywhere("signed out", "")
			if got := eval[string](second, "the store after Sign out", lightStore); got != "[]" {
				t.Errorf("Sign out leaves %d characters in the store", len(got))
			}
			for _, p := range []*tab{owner, second, visitor, profile} {
				p.finish(s)
			}
		})
	}
}

// TestOwnerStatusTwoBrowsers (#436, ADR 0070): an owner is signed in on a laptop and on a phone. The window of each says
// what everyone sees, also when that is the other browser's word, and the light shows that something is off. After a
// quiet stretch a press does what it says, with the pointer and with the keyboard. A dashboard that loses the server
// shows no owner as here.
func TestOwnerStatusTwoBrowsers(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	alice := enrollOverHTTPAt(t, s, "alice", "Vancouver")
	laptop := newTab(t, viewport{name: "presence-laptop", width: 1440, height: 900, scale: 1})
	phone := newTab(t, viewport{name: "presence-phone", width: 360, height: 740, scale: 2, mobile: true})
	visitor := newTab(t, viewport{name: "presence-watcher", width: 1440, height: 900, scale: 1})
	visitor.do("open the dashboard", chromedp.Navigate(s.origin+"/dashboard"))
	const card = `document.querySelector("#box-alice .status.owner")`

	// One after the other: the phone signs in while the laptop is online.
	for _, one := range []struct {
		name string
		p    *tab
	}{{"laptop", laptop}, {"phone", phone}} {
		p := one.p
		openShowcase(p, s.origin+"/hero/alice")
		p.goesOnline("alice", alice)
		p.lit("signed in", onlineNow)
		for press, choose := range map[string]func(string){
			"a click": func(word string) { p.chooses(word) },
			"Enter": func(word string) {
				p.do("focus "+word, chromedp.Focus(chromedp.CSS(`#own-status .row[data-status="`+word+`"]`)))
				p.do("press Enter", chromedp.KeyEvent(kb.Enter))
			},
		} {
			p.lightOpens()
			for _, step := range []struct {
				what string
				do   func()
				want string // the title of the window and the choice that is pressed
			}{
				{"ten quiet minutes", func() { p.quietFor("11") }, "You are away for now, Online"},
				{"a move", p.moves, "You are online, Online"},
				{"a press on Away", func() { choose("away") }, "You are away, Away"},
				{"an hour of quiet, away by hand", func() { p.quietFor("61") }, "You are offline for now, Away"},
				{"a move after the hour", p.moves, "You are away, Away"},
				{"a press on Online", func() { choose("online") }, "You are online, Online"},
				{"ten quiet minutes again", func() { p.quietFor("11") }, "You are away for now, Online"},
				{"a press on Away with no move before it", func() { choose("away") }, "You are away, Away"},
				{"a second press", func() { choose("online") }, "You are online, Online"},
			} {
				step.do()
				const state = `document.querySelector("#own-status-title").textContent + ", " + document.querySelector('#own-status .row[aria-pressed="true"]').textContent`
				// Once the gateway has answered the phone, its window says that everyone still sees the laptop's word.
				other := step.want
				if one.name == "phone" && !strings.HasPrefix(other, "You are online") {
					other = strings.Replace(strings.Replace(other, " for now", "", 1), ",", " here,", 1)
				}
				p.wait(one.name+", with "+press+", after "+step.what+": "+step.want, `[`+jsString(step.want)+`, `+jsString(other)+`].includes(`+state+`)`, 5*time.Second)
			}
		}
	}

	// Away on the phone: everyone still sees the laptop's word.
	phone.chooses("away")
	const elsewhere = "Everyone still sees you as online, from another browser of yours."
	phone.wait("away here, online there", lightWindow+` === `+jsString("You are away here | "+elsewhere+" | Away | Add a box / Sign out"), 10*time.Second)
	phone.lit("the light", "trouble: You are away here")
	phone.wait("the profile on the same screen", `document.querySelector("#hero-owner").textContent === "Owner: online"`, 10*time.Second)
	phone.snap("away-here", "")
	phone.quietFor("61")
	phone.quietFor("61") // the first look after the hour says goodbye, and the next one asks
	phone.wait("paused here, online there", lightWindow+` === `+jsString("You are offline here | An hour went by without a touch. "+elsewhere+" | Away | Add a box / Sign out"), 20*time.Second)
	phone.chooses("offline")
	phone.wait("offline here, online there", lightWindow+` === `+jsString("You are offline here | "+elsewhere+" Go offline there too. | Offline | Add a box / Sign out"), 10*time.Second)
	phone.snap("offline-here", "")
	phone.do("another page", chromedp.Navigate(s.origin+"/badges"))
	phone.lit("the light of the next page", "trouble: You are offline here")

	// The dashboard loses the server: neither the card nor the list says that anyone is here.
	visitor.wait("the card", card+`?.textContent.trim() === "Owner: online" && !`+card+`.hidden`, 10*time.Second)
	eval[string](visitor, "lose the server", `(window.kept = window.fetch, window.fetch = () => Promise.reject(new TypeError("offline")), "")`)
	visitor.wait("the list is waiting", `document.querySelector("#people-empty").textContent === "The list is waiting for the server."`, 10*time.Second)
	if !eval[bool](visitor, "the card without the server", card+`.hidden`) {
		t.Error("a card says that its owner is online while the cards do not load")
	}
	eval[string](visitor, "the server is back", `(window.fetch = window.kept, "")`)
	visitor.wait("the card again", card+`.hidden === false`, 20*time.Second)

	// Sign out on the phone, where nothing is shared: its window says once more that the laptop still shows them, and the
	// light goes with it. On the laptop, with a slow answer and the pointer still moving, it goes with the answer.
	phone.lightOpens()
	phone.click(".own-foot button:last-child")
	phone.wait("signed out on the phone, online on the laptop", lightWindow+` === `+jsString("You are signed out | "+elsewhere+" Go offline there too. |  | "), 5*time.Second)
	phone.lightShuts()
	phone.wait("the light goes with its window", lightSays+` === "none"`, 5*time.Second)
	eval[string](laptop, "slow the goodbye", `(window.kept = window.fetch, window.fetch = (url, init) => init && init.method === "DELETE" ?
		new Promise((go) => setTimeout(go, 1000)).then(() => window.kept(url, init)) : window.kept(url, init), "")`)
	laptop.lightOpens()
	laptop.click(".own-foot button:last-child")
	laptop.moves()
	laptop.lit("on its way", "offline: Signing out")
	laptop.wait("signed out", lightSays+` === "none"`, 10*time.Second)
	if got := eval[string](laptop, "the store after Sign out", lightStore); got != "[]" {
		t.Error("Sign out leaves something in the store")
	}
	visitor.wait("blank on the card", card+`.hidden`, 10*time.Second)
	for _, p := range []*tab{laptop, phone, visitor} {
		p.finish(s)
	}
}

// ownerShownBy is what the public card of a box says of its owner, "" for nothing.
func ownerShownBy(t *testing.T, s *site, name string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.server+"/api/boxes/"+name, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = strings.TrimPrefix(s.origin, "http://")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var card struct {
		OwnerStatus string `json:"owner_status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the card of %s: %d, %v", name, resp.StatusCode, err)
	}
	return card.OwnerStatus
}

// newOwnerKeyOf gives a box another owner key, as the steward does for an owner who lost theirs.
func newOwnerKeyOf(t *testing.T, s *site, name string) string {
	t.Helper()
	var out bytes.Buffer
	if err := gateway.Admin(t.Context(), s.st, []string{"rotate-owner-key", name}, &out); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out.String())
}

// TestOwnerStatusHonest (ADR 0070, ADR 0104): when the server does not take a status, or does not hear that it ended, the
// window says so and the light shows that something is off. When one of two passes ends, it names the box, and one
// sign-in puts it right.
func TestOwnerStatusHonest(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	keys := map[string]string{"alice": enrollOverHTTPAt(t, s, "alice", "Vancouver"), "bob": enrollOverHTTPAt(t, s, "bob", "Whistler")}
	p := newTab(t, viewport{name: "presence-honest", width: 1440, height: 900, scale: 1})
	p.expect("/api/presence", http.StatusUnauthorized)
	openShowcase(p, s.origin+"/badges")
	p.goesOnline("alice", keys["alice"])
	const (
		away   = `(window.kept = window.kept || window.fetch, window.fetch = () => Promise.reject(new TypeError("away")), "")`
		back   = `(window.fetch = window.kept, "")`
		look   = `(document.dispatchEvent(new Event("visibilitychange")), "")`
		onlyMe = "You are online | Everyone can see that you are here, beside your box alice. | Online | Add a box / Sign out"
	)
	says := func(what, want string) {
		t.Helper()
		p.wait(what, lightWindow+` === `+jsString(want), 10*time.Second)
	}
	says("at first", onlyMe)

	eval[string](p, "the server away", away)
	eval[string](p, "the next look", look)
	says("on its way", "Your status is on its way | The server has not taken it yet, so you may show as offline. This page tries again every minute. | Online | Add a box / Sign out")
	p.lit("the light", "trouble: Your status is on its way")
	p.snap("on-its-way", "")
	eval[string](p, "the server back", back)
	eval[string](p, "the next look", look)
	says("taken", onlyMe)

	const late = "The server has not confirmed it yet, so your status may show for up to 3 more minutes."
	eval[string](p, "the server away", away)
	p.chooses("offline")
	says("offline, unheard", "You are offline here | "+late+" | Offline | Add a box / Sign out")
	eval[string](p, "the server back", back)
	openShowcase(p, s.origin+"/security")
	p.lightOpens()
	says("the next page knows", "You are offline here | "+late+" | Offline | Add a box / Sign out")
	// Sign out ends it now that the server answers, and says no more than that.
	p.click(".own-foot button:last-child")
	p.wait("signed out, heard", lightSays+` === "none" && document.querySelector("#announce").textContent === "You are signed out."`, 5*time.Second)
	if got := ownerShownBy(t, s, "alice"); got != "" {
		t.Errorf("after an Offline that the server did not hear, Sign out leaves the owner %s", got)
	}
	p.goesOnline("alice", keys["alice"])
	says("online again", onlyMe)

	// An address that has spent its calls gets 429 (ADR 0102), also for an Offline. The server did not take it.
	eval[string](p, "a server that has no room", `(window.kept = window.fetch, window.fetch = () => Promise.resolve(new Response('{"error":{"message":"rate limit exceeded: try again shortly"}}', { status: 429 })), "")`)
	p.chooses("offline")
	says("offline, refused", "You are offline here | "+late+" | Offline | Add a box / Sign out")
	eval[string](p, "the server back", back)
	p.chooses("online")
	says("online after the refusal", onlyMe)

	// Offline, and the page is left before the answer: the next one knows that it is not confirmed.
	eval[string](p, "a server that never answers", `(window.fetch = () => new Promise(() => {}), "")`)
	p.chooses("offline")
	says("on its way", "Going offline | Telling the server. | Offline | Add a box / Sign out")
	openShowcase(p, s.origin+"/badges")
	p.lightOpens()
	says("the next page", "You are offline here | "+late+" | Offline | Add a box / Sign out")
	p.chooses("online")
	says("online once more", onlyMe)
	// The same with an answer on its way: the next page sees that everybody sees nothing, and says so.
	eval[string](p, "Offline and away at once", `(document.querySelector('#own-status .row[data-status="offline"]').click(), location.href = "/security", "")`)
	p.wait("the next page", `location.pathname === "/security" && document.readyState === "complete"`, 20*time.Second)
	p.lit("the next page of an Offline that landed", "offline: You are offline")
	p.chooses("online")
	says("online after that", onlyMe)

	// A second box joins the first, and its pass is spoiled.
	p.click(".own-foot button:nth-child(2)")
	p.wait("the form for one more", lightForm+` && document.querySelector("#go-online-title").textContent === "Add a box"`, 5*time.Second)
	p.snap("add-a-box", "")
	p.typeInto("#go-online-box", "http://Bob.communitytokens.org/ ") // the address that joining gave
	p.typeInto("#go-online-key", keys["bob"])
	p.click("#go-online .btn.default")
	says("two boxes", "You are online | Everyone can see that you are here, beside your boxes alice and bob. | Online | Add a box / Sign out")
	p.lit("the light of two", "online: You are online, as the owner of alice and bob")
	eval[string](p, "spoil bob's pass", `(() => { const s = JSON.parse(localStorage.getItem("ct.presence.v1")); const was = s.boxes.bob.pass;
		s.boxes.bob.pass = was.slice(0, 5) + (was[5] === "a" ? "b" : "a") + was.slice(6);
		localStorage.setItem("ct.presence.v1", JSON.stringify(s)); document.dispatchEvent(new Event("visibilitychange")); return ""; })()`)
	const again = "This browser can no longer show you beside bob. Sign in once more with the owner key, or leave it out."
	says("bob's ended", "Please sign in again | Everyone can see that you are here, beside your box alice. / "+again+" | Online | Sign in again / Leave bob out / Sign out")
	p.lit("the light", "trouble: Please sign in again")
	p.snap("one-ended", "")
	openShowcase(p, s.origin+"/badges")
	p.lit("the next page knows", "trouble: Please sign in again")
	p.lightOpens()
	p.click(".own-foot button:first-child")
	p.wait("the form for bob", lightForm+` && document.querySelector("#go-online-title").textContent === "Sign in again" && document.querySelector("#go-online-box").value === "bob" && document.activeElement.id === "go-online-key"`, 5*time.Second)
	p.typeInto("#go-online-key", keys["bob"])
	p.do("Enter", chromedp.KeyEvent(kb.Enter))
	says("both again", "You are online | Everyone can see that you are here, beside your boxes alice and bob. | Online | Add a box / Sign out")

	// Both owner keys are replaced: every pass has ended, so no choice is left to press.
	newOwnerKeyOf(t, s, "bob")
	fresh := newOwnerKeyOf(t, s, "alice")
	eval[string](p, "the next look", look)
	says("all ended", "Please sign in again | This browser can no longer show you beside alice and bob. Each box takes its own owner key: start with alice, or leave it out. |  | Sign in again / Leave alice out / Sign out")
	p.snap("all-ended", "")
	p.click(".own-foot button:last-child")
	p.wait("signed out", lightSays+` === "none" && localStorage.length === 0`, 5*time.Second)

	// Sign out with the server away: its window says what may stand, and the light goes with it.
	p.goesOnline("alice", fresh)
	says("with the new key", onlyMe)
	eval[string](p, "the server away", away)
	p.click(".own-foot button:last-child")
	says("signed out, unheard", "You are signed out | "+late+" |  | ")
	p.snap("signed-out-late", "")
	p.lightShuts()
	p.wait("the light goes with its window", lightSays+` === "none"`, 5*time.Second)
	eval[string](p, "the server back", back)
	p.finish(s)
}

// TestOwnerStatusComesBack (ADR 0104): a pass of an earlier day is traded for a fresh one on a visit, so its owner stays
// signed in without the key. One that an older release wrote is taken over. The pages of one browser trade it once.
func TestOwnerStatusComesBack(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSite(t)
	alice := enrollOverHTTPAt(t, s, "alice", "Vancouver")
	p := newTab(t, viewport{name: "presence-back", width: 390, height: 844, scale: 1, mobile: true})
	openShowcase(p, s.origin+"/badges")
	p.goesOnline("alice", alice)
	p.lit("signed in", onlineNow)
	const (
		held = `(JSON.parse(localStorage.getItem("ct.presence.v1") || localStorage.getItem("ct.presence.kept.v1")).boxes.alice.pass)`
		aged = `(() => { for (const k of ["ct.presence.v1", "ct.presence.kept.v1"]) { const s = JSON.parse(localStorage.getItem(k)); if (s) { for (const v of Object.values(s.boxes)) { AGE; } localStorage.setItem(k, JSON.stringify(s)); } } return ""; })()`
		day  = "v.at -= 25 * 3600000"
	)
	first := eval[string](p, "the pass", held)
	openShowcase(p, s.origin+"/security")
	p.lit("the next page", onlineNow)
	if got := eval[string](p, "the pass", held); got != first {
		t.Error("the next page of the same day traded the pass")
	}
	for _, one := range []struct{ what, age string }{{"signed in yesterday", day}, {"signed in with an older release", "delete v.at; delete v.again"}} {
		was := eval[string](p, "the pass", held)
		pause(t.Context(), 1100*time.Millisecond) // two passes of the same second are the same
		eval[string](p, one.what, strings.Replace(aged, "AGE", one.age, 1))
		openShowcase(p, s.origin+"/badges")
		p.wait(one.what+": a fresh one", held+` !== `+jsString(was), 10*time.Second)
		p.lit(one.what, onlineNow)
	}

	// Offline for a day: the visit counts all the same, and shows nobody.
	p.chooses("offline")
	p.wait("offline", lightWindow+`.startsWith("You are offline | Others see")`, 5*time.Second)
	was := eval[string](p, "the pass", held)
	pause(t.Context(), 1100*time.Millisecond)
	eval[string](p, "a day later", strings.Replace(aged, "AGE", day, 1))
	openShowcase(p, s.origin+"/security")
	p.wait("a fresh one while offline", held+` !== `+jsString(was), 10*time.Second)
	p.lit("still offline", "offline: You are offline")
	p.chooses("online")
	p.wait("online", lightWindow+`.startsWith("You are online | Everyone")`, 5*time.Second)

	// Two pages look at the same moment: they end with one pass between them, and Offline leaves nothing behind.
	q := p.openTab("second")
	openShowcase(q, s.origin+"/badges")
	q.lit("the second page", onlineNow)
	eval[string](p, "a day later", strings.Replace(aged, "AGE", day, 1))
	for _, one := range []*tab{p, q} {
		eval[string](one, "look", `(document.dispatchEvent(new Event("visibilitychange")), "")`)
	}
	pause(t.Context(), time.Second)
	q.chooses("offline")
	q.wait("offline for everyone", lightWindow+` === "You are offline | Others see your box alice and nothing of you. On a shared computer, sign out when you leave. | Offline | Add a box / Sign out"`, 5*time.Second)
	q.finish(s)
	p.finish(s)
}
