package browser

// How visits are counted (ADR 0087), in headless Chrome. A server on this computer plays Google: Chrome
// asks it for the names of Google's hosts and knows no other address, so nothing leaves the machine.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestVisit ./test/browser/

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/gateway"
)

const visitsID = "G-TEST123456"

// googleScript plays Google's: it tries what a script of another company could try from where it stands,
// and sends what it found and every command that it was given.
const googleScript = `(() => {
	const found = { script: document.currentScript.src };
	const look = (name, f) => { try { found[name] = String(f()); } catch (e) { found[name] = "refused"; } };
	look("title of the page", () => parent.document.title);
	look("address of the page", () => parent.location.href);
	look("fields of the page", () => parent.document.querySelector("input").value);
	look("scripts of the page", () => typeof parent.CT.call);
	look("name of the tab", () => parent.name);
	look("cookies of the browser", () => Object.getOwnPropertyDescriptor(Document.prototype, "cookie").get.call(document));
	look("the notepad", () => { document.cookie = "_ga=GA1.1.7; path=/; max-age=9"; document.cookie = "_ga_X=GS2.1"; return document.cookie; });
	look("localStorage", () => localStorage.length);
	look("sessionStorage", () => sessionStorage.length);
	look("moving the page", () => { top.location = "https://www.googletagmanager.com/moved"; return "moved"; });
	look("a new window", () => (open("https://www.googletagmanager.com/popup") ? "opened" : "refused"));
	look("the way here", () => document.referrer || "refused");
	const send = (what) => fetch("https://www.google-analytics.com/g/collect", { method: "POST", mode: "no-cors", body: JSON.stringify(what) });
	const site = location.origin;
	Promise.all([[site + "/api/boxes"], ["https://elsewhere.example/collect", { mode: "no-cors" }]].map((c) => fetch(...c).then(() => "answered", () => "refused")))
		.then(([api, other]) => { found["the site's API"] = api; found["another site"] = other; send({ found }); });
	let nth = 0; // each command is a request of its own, and requests may overtake each other
	const told = (command) => send({ nth: nth++, command: [...command] });
	const layer = window.dataLayer, push = layer.push.bind(layer);
	layer.forEach(told);
	layer.push = (command) => { push(command); told(command); };
})();`

// google is the server that plays Google, and what it received.
type google struct {
	srv    *httptest.Server
	script string // what it serves as gtag.js; "" answers 404

	mu   sync.Mutex
	seen []string // each request: its host, its address, its headers and its body
	sent []string // the bodies sent to Analytics
	hits []url.Values
}

func startGoogle(t *testing.T, script string) *google {
	t.Helper()
	g := &google{script: script}
	g.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		head, _ := json.Marshal(r.Header)
		g.mu.Lock()
		defer g.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "set", Value: "by-google", Path: "/", Secure: true, SameSite: http.SameSiteNoneMode, MaxAge: 3600}) //nolint:gosec // Google's cookies go to other sites' pages, and this one plays them
		g.seen = append(g.seen, r.Host+r.URL.String()+" "+string(head)+" "+string(body))
		switch {
		case r.URL.Path == "/gtag/js" && g.script != "":
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = io.WriteString(w, g.script)
		case strings.HasSuffix(r.URL.Path, "/collect"):
			g.sent = append(g.sent, string(body))
			for line := range strings.SplitSeq(strings.TrimSpace(string(body)), "\n") { // Google's own script sends several events as lines
				v := r.URL.Query()
				more, _ := url.ParseQuery(line)
				for k, words := range more {
					v[k] = words
				}
				if v.Get("en") != "" {
					g.hits = append(g.hits, v)
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/signin":
			http.SetCookie(w, &http.Cookie{Name: "google", Value: "who-you-are", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteNoneMode, MaxAge: 3600}) //nolint:gosec // Google's cookies go to other sites' pages, and this one plays them
			_, _ = io.WriteString(w, "signed in")
		case r.URL.Path == "/moved": // a page that is moved here stays, so its test goes on
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() { g.srv.CloseClientConnections(); g.srv.Close() })
	return g
}

// options send Chrome to the stand-in for Google's hosts, and to nobody for any other.
func (g *google) options() []chromedp.ExecAllocatorOption {
	_, port, _ := strings.Cut(strings.TrimPrefix(g.srv.URL, "https://"), ":")
	var rules []string
	for _, host := range []string{"www.googletagmanager.com", "*.google-analytics.com", "analytics.google.com", "*.analytics.google.com"} {
		rules = append(rules, "MAP "+host+":443 127.0.0.1:"+port)
	}
	rules = append(rules, "MAP * ~NOTFOUND", "EXCLUDE *.localhost", "EXCLUDE 127.0.0.1")
	return []chromedp.ExecAllocatorOption{chromedp.Flag("host-resolver-rules", strings.Join(rules, ", ")), chromedp.Flag("ignore-certificate-errors", true)}
}

func (g *google) take() (seen, sent []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	seen, sent = g.seen, g.sent
	g.seen, g.sent = nil, nil
	return seen, sent
}

// told are the commands that the page gave the script, in the order in which it gave them, and found is what the script could reach.
func (g *google) told(t *testing.T) (commands [][]any, found map[string]string) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	type message struct {
		Nth     int
		Command []any
		Found   map[string]string
	}
	var all []message
	for _, body := range g.sent {
		var m message
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if m.Command != nil {
			all = append(all, m)
		}
		if m.Found != nil {
			found = m.Found
		}
	}
	slices.SortStableFunc(all, func(a, b message) int { return a.Nth - b.Nth })
	for _, m := range all {
		commands = append(commands, m.Command)
	}
	return commands, found
}

// about is what the page said of itself, and events the names it counted.
func about(commands [][]any) (page map[string]any, events []string) {
	for _, c := range commands {
		switch c[0] {
		case "config":
			page, _ = c[2].(map[string]any)
		case "event":
			name, _ := c[1].(string)
			events = append(events, name)
		}
	}
	return page, events
}

func startVisits(t *testing.T, script string) (*chatSite, *google) {
	t.Helper()
	return startVisitsWith(t, script, nil)
}

// startVisitsWith is startVisits with the gateway's handler inside wrap, when wrap is not nil.
func startVisitsWith(t *testing.T, script string, wrap func(http.Handler) http.Handler) (*chatSite, *google) {
	t.Helper()
	s := startChatSiteWith(t, wrap)
	if err := gateway.Admin(t.Context(), s.st, []string{"analytics-id", visitsID}, io.Discard); err != nil {
		t.Fatal(err)
	}
	chatEnrollNamed(t, s, chatBox, "Studio laptop", stubEngine(t), "qwen2.5:0.5b")
	return s, startGoogle(t, script)
}

// hear waits until the stand-in has what ok asks for.
func (g *google) hear(t *testing.T, what string, ok func(page map[string]any, events []string, found map[string]string) bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); ; pause(t.Context(), 50*time.Millisecond) {
		commands, found := g.told(t)
		if page, events := about(commands); ok(page, events, found) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s in 15 s; the script was told %v and found %v", what, commands, found)
		}
	}
}

// TestVisits: each kind of page says its public address, its title from our table, the site that led
// there and the campaign, and that an invite led there. It says none of the keys and invites in its address
// and its fields, and the script that plays Google's reaches neither the page nor any storage.
func TestVisits(t *testing.T) {
	skipWithoutBrowser(t)
	s, g := startVisits(t, googleScript)
	const typed = "a-question-that-somebody-typed"
	key, owner, invite := "ctk_"+strings.Repeat("k", 32), "cto_"+strings.Repeat("o", 32), "cti_"+strings.Repeat("i", 32)
	p := newTab(t, viewport{name: "visits", width: 1280, height: 900, scale: 1}, g.options()...)
	for _, c := range []struct {
		open, page, title string
		events            []string
		campaign          map[string]string
	}{
		{open: s.origin + "/?utm_source=News.letter&utm_medium=e-mail&utm_campaign=" + key + "&q=" + typed + "#invite=" + invite, page: s.origin + "/",
			title: "AI that runs on computers people share", events: []string{"came_by_invite", "share_opened"}, campaign: map[string]string{"source": "News.letter", "medium": "e-mail"}},
		{open: s.origin + "/dashboard#k=" + key, page: s.origin + "/dashboard", title: "Watch the community's computers at work"},
		{open: s.origin + "/messenger#k=" + key, page: s.origin + "/messenger", title: "Ask public AI a question"},
		{open: s.origin + "/messenger#room=" + typed, page: s.origin + "/messenger", title: "Ask public AI a question"},
		{open: s.boxOrigin + "/#k=" + key, page: s.boxOrigin + "/", title: "Ask " + chatBox + " a question"},
		{open: s.origin + "/hero/" + chatBox + "?utm_source=" + url.QueryEscape("sev@example.org"), page: s.origin + "/hero/" + chatBox, title: "Hero Profile"},
		{open: s.origin + "/hero/" + typed, page: s.origin + "/hero", title: "Meet the heroes behind the answers"},
		{open: s.origin + "/showcase?page=1&k=" + key + "#add", page: s.origin + "/showcase", title: "Play, or watch home computers play"},
		{open: s.origin + "/showcase/battlehorn", page: s.origin + "/showcase/battlehorn", title: "Battlehorn"},
		{open: s.origin + "/badges?box=" + typed, page: s.origin + "/badges", title: "Earn badges for sharing your computer"},
		{open: s.origin + "/leaderboard", page: s.origin + "/leaderboard", title: "See who tops the community leaderboard"},
		{open: s.origin + "/security", page: s.origin + "/security", title: "What happens to what you ask?"},
		{open: s.origin + "/faq#stop", page: s.origin + "/faq", title: "Questions, with short answers"},
		{open: s.origin + "/donate", page: s.origin + "/donate", title: "Support public AI"},
		{open: s.origin + "/browser-node", page: s.origin + "/browser-node", title: "Run AI in a browser tab"},
	} {
		g.take()
		p.do("leave", chromedp.Navigate("about:blank"))
		p.do("open "+c.open, chromedp.Navigate(c.open))
		// Every field of the page holds something that is nobody's business.
		p.wait("the page", `document.readyState === "complete"`, 15*time.Second)
		eval[bool](p, "fill the fields", `(() => { for (const el of document.querySelectorAll("input:not([type=checkbox]):not([type=radio]):not([type=file]), textarea")) el.value = `+jsString(owner)+` + `+jsString(typed)+`; window.name || (window.name = "mine"); return true; })()`)
		g.hear(t, "count of "+c.page, func(page map[string]any, events []string, found map[string]string) bool {
			return page != nil && found != nil && len(events) >= len(c.events)
		})
		commands, found := g.told(t)
		page, events := about(commands)
		if page["page_location"] != c.page || page["page_title"] != c.title || page["page_referrer"] != "" {
			t.Errorf("%s counts as %v %q from %q, want %s %q", c.open, page["page_location"], page["page_title"], page["page_referrer"], c.page, c.title)
		}
		if !slices.Equal(events, c.events) {
			t.Errorf("%s counts %q, want %q", c.page, events, c.events)
		}
		for name, field := range map[string]string{"source": "campaign_source", "medium": "campaign_medium", "campaign": "campaign_name"} {
			if got, _ := page[field].(string); got != c.campaign[name] {
				t.Errorf("%s: %s is %q, want %q", c.page, field, got, c.campaign[name])
			}
		}
		for name, value := range page {
			if !slices.Contains([]string{"page_location", "page_title", "page_referrer", "client_id", "session_id", "campaign_source", "campaign_medium",
				"campaign_name", "allow_google_signals", "allow_ad_personalization_signals"}, name) {
				t.Errorf("%s says %s, %v", c.page, name, value)
			}
		}
		number, _ := page["client_id"].(string)
		if page["allow_google_signals"] != false || page["allow_ad_personalization_signals"] != false || !regexp.MustCompile(`^\d+\.\d{10}$`).MatchString(number) {
			t.Errorf("%s: %v", c.page, page)
		}
		for what, got := range found {
			want := "refused"
			switch what {
			case "the notepad":
				want = "_ga=GA1.1.7; _ga_X=GS2.1"
			case "script":
				want = "https://www.googletagmanager.com/gtag/js?id=" + visitsID
			}
			if got != want {
				t.Errorf("%s: from the frame, %s is %q, want %q", c.page, what, got, want)
			}
		}
		if len(found) < 14 {
			t.Errorf("%s: the script tried %d things alone: %v", c.page, len(found), found)
		}
		seen, _ := g.take()
		for _, r := range seen {
			if strings.Contains(r, `"Cookie"`) || strings.Contains(r, "/collect") && !strings.Contains(r, `"Origin":["null"]`) {
				t.Errorf("%s: a request carries a cookie, or the origin of the page: %s", c.page, r)
			}
			for _, secret := range []string{key[4:], owner[4:], invite[4:], typed, "sev@example", "sev%40", "Referer"} {
				if strings.Contains(r, secret) {
					t.Errorf("%s: %q went to Google: %s", c.page, secret, r)
				}
			}
		}
		if got := eval[string](p, "the page's cookies", `document.cookie`); got != "" {
			t.Errorf("%s: the page has the cookies %q", c.page, got)
		}
		if at := eval[string](p, "the address", `location.origin + location.pathname`); !strings.HasPrefix(c.open, at) {
			t.Errorf("%s: the page moved to %s", c.open, at)
		}
		if n := eval[int](p, "the frames", `document.querySelectorAll('iframe[src="/_/visit"]').length + [...document.querySelectorAll('iframe[src="/_/visit"]')].filter((f) => f.getClientRects().length).length`); n != 1 {
			t.Errorf("%s has %d frames for the count, or shows it", c.page, n)
		}
		if v := eval[[]string](p, "policy", `window.__csp`); len(v) != 0 {
			t.Errorf("%s: the page's policy refused %q", c.page, v)
		}
	}
}

// TestVisitScriptReaches: the same script in a frame without the sandbox reads the page, its fields and its
// storage, and the count hears of them. So what TestVisits finds refused is refused by the frame.
func TestVisitScriptReaches(t *testing.T) {
	skipWithoutBrowser(t)
	g := startGoogle(t, googleScript)
	const secret = "the-secret-of-the-page"
	open := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/frame" {
			_, _ = io.WriteString(w, `<script>window.dataLayer = [];</script><script src="https://www.googletagmanager.com/gtag/js?id=`+visitsID+`"></script>`)
			return
		}
		_, _ = io.WriteString(w, `<title>A page</title><input value="`+secret+`"><script>window.CT = { call() {} }; document.cookie = "a=`+secret+`";</script><iframe src="/frame"></iframe>`)
	}))
	t.Cleanup(open.Close)
	p := newTab(t, viewport{name: "visits-open", width: 800, height: 600, scale: 1}, g.options()...)
	at := strings.Replace(open.URL, "127.0.0.1", "elsewhere.localhost", 1) + "/#k=" + secret
	p.do("open", chromedp.Navigate(at))
	g.hear(t, "word of what the script found", func(_ map[string]any, _ []string, found map[string]string) bool { return found != nil })
	_, found := g.told(t)
	for what, want := range map[string]string{"title of the page": "A page", "address of the page": at, "fields of the page": secret, "scripts of the page": "function",
		"cookies of the browser": "a=" + secret, "localStorage": "0", "sessionStorage": "0", "moving the page": "moved"} {
		if found[what] != want {
			t.Errorf("without the sandbox, %s is %q, want %q", what, found[what], want)
		}
	}
}

// TestVisitOverPages: pages of the site that follow one another in a tab are one visit. A page opened anew,
// one in another tab and one after another site each begin a visit, and no other site finds a trace of it.
func TestVisitOverPages(t *testing.T) {
	skipWithoutBrowser(t)
	s, g := startVisits(t, googleScript)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<a id="back" href="`+s.origin+`/donate" referrerpolicy="unsafe-url">back</a>`)
	}))
	t.Cleanup(other.Close)
	elsewhere := strings.Replace(other.URL, "127.0.0.1", "elsewhere.localhost", 1) + "/a/private/page?q=1"
	p := newTab(t, viewport{name: "visit-pages", width: 1280, height: 900, scale: 1}, g.options()...)
	visit := func(path string) (number, from string) {
		t.Helper()
		g.hear(t, "count of "+path, func(page map[string]any, _ []string, _ map[string]string) bool {
			return page != nil && page["page_location"] == s.origin+path
		})
		commands, _ := g.told(t)
		page, _ := about(commands)
		g.take()
		if got := eval[string](p, "the tab's name", `window.name`); got != "" {
			t.Errorf("%s leaves the tab named %q", path, got)
		}
		number, _ = page["client_id"].(string)
		from, _ = page["page_referrer"].(string)
		if _, start, _ := strings.Cut(number, "."); page["session_id"] != start {
			t.Errorf("%s: the session is %v of the visit %s", path, page["session_id"], number)
		}
		return number, from
	}
	link := func(to string) {
		t.Helper()
		p.do("go to "+to, chromedp.Evaluate[chromedp.Void](`(() => { const a = document.createElement("a"); a.href = `+jsString(to)+`; document.body.append(a); a.click(); })()`))
	}
	p.do("open", chromedp.Navigate(s.origin+"/badges"))
	first, _ := visit("/badges")
	link("/leaderboard")
	if second, _ := visit("/leaderboard"); second != first {
		t.Errorf("a link on the site began the visit %s after %s", second, first)
	}
	eval[bool](p, "reload", `(() => { setTimeout(() => location.reload(), 0); return true; })()`)
	if again, _ := visit("/leaderboard"); again != first {
		t.Errorf("a reload began the visit %s after %s", again, first)
	}
	link(elsewhere)
	p.wait("the other site", `document.getElementById("back") !== null`, 10*time.Second)
	if got := eval[string](p, "the tab's name", `window.name`); got != "" {
		t.Errorf("another site finds the tab named %q", got)
	}
	p.do("come back", chromedp.Click(chromedp.CSS("#back")))
	back, from := visit("/donate")
	if back == first {
		t.Error("coming back from another site goes on with the visit")
	}
	if want := strings.TrimSuffix(elsewhere, "a/private/page?q=1"); from != want {
		t.Errorf("the way here is %q, want %q", from, want)
	}
	q := p.openTab("second")
	q.do("open", chromedp.Navigate(s.origin+"/donate"))
	if tab, _ := visit("/donate"); tab == back || tab == first {
		t.Error("another tab goes on with the visit")
	}
}

// TestVisitEvents: the presses and the steps count by name alone, also when the press leaves the page, and
// a name that is not on the list goes nowhere.
func TestVisitEvents(t *testing.T) {
	skipWithoutBrowser(t)
	s, g := startVisits(t, googleScript)
	shelf := &site{origin: s.origin, st: s.st, gw: s.gw}
	for _, revision := range sendMade(t, shelf, dressedMakers(t)[1:2]) {
		adminCommand(t, shelf, "showcase-approve", revision)
	}
	adminCommand(t, shelf, "showcase-feature", "quiet-water")
	p := newTab(t, viewport{name: "visit-events", width: 1280, height: 900, scale: 1}, g.options()...)
	want := func(names ...string) {
		t.Helper()
		g.hear(t, strings.Join(names, " and "), func(_ map[string]any, events []string, _ map[string]string) bool {
			return slices.Equal(events, names)
		})
	}
	open := func(path string) {
		t.Helper()
		g.take()
		p.do("open "+path, chromedp.Navigate(s.origin+path))
		g.hear(t, "count of "+path, func(page map[string]any, _ []string, _ map[string]string) bool { return page != nil })
	}
	open("/")
	eval[bool](p, "a name of nobody's", `CT.visit("something typed") || true`)
	p.click(`[data-open="share"]`)
	want("share_opened")
	door := &site{origin: s.origin, server: s.server, port: s.port, st: s.st}
	p.toCommand(invited(t, door), "studio")
	shared := []string{"share_opened", "share_step_2", "share_step_3", "share_command_shown", "share_step_4"}
	want(shared...)
	code := p.runs(door)
	shared = append(shared, "share_command_ran")
	want(shared...)
	p.fill("#confirm-code", code)
	p.click("#confirm-button")
	shared = append(shared, "share_computer_confirmed")
	want(shared...)
	p.click(`.task a[href="#get-an-api-key"]`)
	p.click(`.task a[href="#share-your-computer"]`) // a door that opens again counts once
	p.click(`.task a[href="#get-an-api-key"]`)
	want(append(shared, "key_opened")...)

	open("/")
	p.click(`.task a[href="#get-an-api-key"]`)
	p.fill("#key-label", "a visitor")
	p.click("#accept")
	p.click("#key-button")
	want("key_opened", "key_made")
	p.click("#try-public-ai")
	want("key_opened", "key_made", "try_public_ai")

	for path, button := range map[string]string{"/showcase": `.slot[data-entry="battlehorn"] a[target]`, "/showcase/battlehorn": ".plate .acts a[target]", "/showcase/box-fighters": "[data-play-here]", "/showcase/quiet-water/premiere": ".premiere .go"} {
		open(path)
		eval[bool](p, "press "+button, `(() => { const el = document.querySelector(`+jsString(button)+`); el.addEventListener("click", (e) => e.preventDefault()); el.click(); return true; })()`)
		want("game_opened")
	}
}

// TestVisitsRefused: a browser that says "do not track me" gets no frame, and a page on a gateway that
// counts nothing has neither the frame nor the script.
func TestVisitsRefused(t *testing.T) {
	skipWithoutBrowser(t)
	s, g := startVisits(t, googleScript)
	for _, says := range []string{"globalPrivacyControl: true", `doNotTrack: "1"`} {
		p := newTab(t, viewport{name: "visits-refused", width: 1280, height: 900, scale: 1}, g.options()...)
		addScript(p, `for (const [k, v] of Object.entries({ `+says+` })) Object.defineProperty(Navigator.prototype, k, { get: () => v, configurable: true });`)
		p.do("open", chromedp.Navigate(s.origin+"/badges"))
		p.wait("the page", `document.readyState === "complete"`, 10*time.Second)
		pause(t.Context(), 1500*time.Millisecond)
		if n := eval[int](p, "frames", `document.querySelectorAll("iframe").length`); n != 0 {
			t.Errorf("%s: the page has %d frames", says, n)
		}
	}
	if err := gateway.Admin(t.Context(), s.st, []string{"analytics-id", "off"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	pause(t.Context(), 2200*time.Millisecond) // the gateway reads the setting every 2 s
	p := newTab(t, viewport{name: "visits-off", width: 1280, height: 900, scale: 1}, g.options()...)
	p.do("open", chromedp.Navigate(s.origin+"/badges"))
	p.wait("the page", `document.readyState === "complete"`, 10*time.Second)
	pause(t.Context(), 1500*time.Millisecond)
	if n := eval[int](p, "traces", `document.querySelectorAll('iframe, script[src*="visits"]').length`); n != 0 {
		t.Errorf("a gateway that counts nothing serves %d traces of it", n)
	}
	if seen, _ := g.take(); len(seen) != 0 {
		t.Errorf("Google heard %q", seen)
	}
}

// TestSecurityPageSaysWhetherVisitsCount: the page on security and privacy says so while its gateway counts, and
// keeps quiet otherwise.
func TestSecurityPageSaysWhetherVisitsCount(t *testing.T) {
	skipWithoutBrowser(t)
	s, g := startVisits(t, googleScript)
	p := newTab(t, viewport{name: "visits-said", width: 1280, height: 900, scale: 1}, g.options()...)
	for _, c := range []struct {
		id   string
		says bool
	}{{visitsID, true}, {"off", false}} {
		if err := gateway.Admin(t.Context(), s.st, []string{"analytics-id", c.id}, io.Discard); err != nil {
			t.Fatal(err)
		}
		pause(t.Context(), 2200*time.Millisecond) // the gateway reads the setting every 2 s
		p.do("open", chromedp.Navigate(s.origin+"/security"))
		p.wait("the page", `document.readyState === "complete"`, 10*time.Second)
		if got := eval[bool](p, "what it says", `document.getElementById("visits-now").getClientRects().length > 0`); got != c.says {
			t.Errorf("with analytics-id %s the page says that its gateway counts: %v", c.id, got)
		}
	}
}

// TestVisitsWithoutGoogle: with Google's hosts out of reach, as behind a blocker, a page works as before
// and says nothing of it, and the frame waited until the page had loaded.
func TestVisitsWithoutGoogle(t *testing.T) {
	skipWithoutBrowser(t)
	s, _ := startVisits(t, "")
	p := newTab(t, viewport{name: "visits-blocked", width: 1280, height: 900, scale: 1},
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE *.localhost, EXCLUDE 127.0.0.1"))
	addScript(p, `window.__errors = []; addEventListener("error", (e) => window.__errors.push(String(e.message)));
		addEventListener("unhandledrejection", (e) => window.__errors.push(String(e.reason)));
		addEventListener("load", () => { window.__loaded = performance.now(); window.__early = document.querySelectorAll("iframe").length; });`)
	p.do("open", chromedp.Navigate(s.origin+"/"))
	p.wait("the frame", `document.querySelector('iframe[src="/_/visit"]') !== null`, 10*time.Second)
	if early := eval[int](p, "frames at load", `window.__early`); early != 0 {
		t.Errorf("the page had %d frames as it finished loading", early)
	}
	if first := eval[bool](p, "order", `performance.getEntriesByType("resource").find((e) => e.name.endsWith("/_/visit")).startTime >= window.__loaded`); !first {
		t.Error("the frame was asked for before the page had loaded")
	}
	p.click(`[data-open="key"]`)
	p.click("#accept")
	p.click("#key-button")
	p.wait("a key", `!document.getElementById("key-result").hidden`, 10*time.Second)
	if e := eval[[]string](p, "errors", `window.__errors`); len(e) != 0 {
		t.Errorf("the page saw %q", e)
	}
}

// TestVisitsWithGooglesScript runs Google's own script, from a copy that whoever runs the test fetched, in
// the frame against the stand-in, to see what it sends today. The repository holds no copy:
//
//	curl -o /tmp/gtag.js 'https://www.googletagmanager.com/gtag/js?id=G-XXXXXXXXXX'
//	CT_GTAG_JS=/tmp/gtag.js CT_BROWSER=1 go test -v -count=1 -run TestVisitsWithGooglesScript ./test/browser/
func TestVisitsWithGooglesScript(t *testing.T) {
	skipWithoutBrowser(t)
	from := os.Getenv("CT_GTAG_JS")
	if from == "" {
		t.Skip("set CT_GTAG_JS to a copy of Google's gtag.js")
	}
	script, err := os.ReadFile(from) //nolint:gosec // the person who runs the test names the file
	if err != nil {
		t.Fatal(err)
	}
	s, g := startVisits(t, "")
	p := newTab(t, viewport{name: "visits-google", width: 1280, height: 900, scale: 1}, g.options()...)
	g.mu.Lock()
	g.script = strings.ReplaceAll(string(script), "G-XXXXXXXXXX", visitsID)
	g.mu.Unlock()
	p.do("open", chromedp.Navigate(s.origin+"/?utm_source=newsletter&utm_medium=email&utm_campaign=launch#invite=cti_"+strings.Repeat("i", 32)))
	p.wait("the frame", `document.querySelector('iframe[src="/_/visit"]') !== null`, 10*time.Second)
	pause(t.Context(), 3*time.Second)
	p.click(`.task a[href="#get-an-api-key"]`)
	p.click("#try-public-ai")
	pause(t.Context(), 8*time.Second)
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range g.seen {
		t.Logf("request: %s", r)
	}
	var got []string
	visits := map[string]bool{}
	for _, h := range g.hits {
		t.Logf("hit: %v", h)
		got = append(got, h.Get("en"))
		visits[h.Get("cid")+" "+h.Get("sid")] = true
		if h.Get("tid") != visitsID || !strings.HasPrefix(h.Get("dl"), s.origin+"/") || strings.Contains(h.Encode(), "cti_") {
			t.Errorf("an odd hit: %v", h)
		}
	}
	for _, want := range []string{"page_view", "came_by_invite", "key_opened", "try_public_ai"} {
		if !slices.Contains(got, want) {
			t.Errorf("Google's script sent %q, which lacks %s", got, want)
		}
	}
	if len(visits) != 1 {
		t.Errorf("two pages in a tab make %d visits: %v", len(visits), visits)
	}
}

// addScript runs source in every document that the tab opens from now on, before its own scripts.
func addScript(p *tab, source string) {
	p.t.Helper()
	p.do("add a script", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: source})
		return err
	}))
}
