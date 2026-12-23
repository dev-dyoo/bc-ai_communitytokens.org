// Getting vouched and vouching in headless Chrome, against a running gateway: the key page shows a new
// key's label, vouch link and vouch status, and the dashboard's vouch window gives, lists and
// revokes vouches with a box's owner key. The messenger, when it picks a box itself, picks an open
// box before a vouched-only one. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run 'Vouch' ./test/browser/
package browser

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/past5/communitytokens.org/web"
)

// apiPost sends one JSON POST to the site, with bearer as the key when it is set, and returns the
// status and the body.
func apiPost(t *testing.T, s *site, path, bearer string, body any) (int, []byte) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.server+path, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// TestKeyPageVouch: after Get a key, the key page shows the key's public label with Copy, a vouch
// link to the dashboard, and the key's vouch status, which Check again reads anew. The vouch part
// never shows the key itself.
func TestKeyPageVouch(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startSite(t)
	owner := enrollOverHTTPAt(t, s, "alice", "")
	p := newTab(t, viewport{name: "vouch-key-390x844", width: 390, height: 844, scale: 2, mobile: true})
	p.do("open the key page", chromedp.Navigate(s.origin+"/#get-an-api-key"))
	p.wait("the key form", `!!document.querySelector("#key-button")`, 10*time.Second)
	p.click("#accept")
	p.click("#key-button")
	p.wait("the key's label", `/^[a-z2-7]{6}$/.test(document.querySelector("#key-public-label").textContent)`, 10*time.Second)
	if got := p.text("#key-value"); !regexp.MustCompile(`^ctk_\x{2022}{32}$`).MatchString(got) {
		t.Errorf("consumer key on screen %q, want ctk_ and 32 dots", got)
	}
	p.click("#key-show")
	key, label := p.text("#key-value"), p.text("#key-public-label")
	p.click("#key-show")
	if len(key) < 10 || label != key[4:10] {
		t.Errorf("label %q for key %q, want the 6 characters after ctk_", label, key)
	}
	if got := p.text("#key-vouch-link"); got != s.origin+"/dashboard#vouch="+label {
		t.Errorf("vouch link %q", got)
	}
	if got := p.text(`button[data-copy="key-vouch-link"]`); got != "Copy vouch link" {
		t.Errorf("vouch link button %q, want Copy vouch link", got)
	}
	p.wait("not vouched yet", `document.querySelector("#key-vouch-status").textContent === "Not vouched yet."`, 5*time.Second)
	if strings.Contains(p.text("#key-vouch"), key) {
		t.Error("the vouch part shows the key")
	}
	p.snap("key-label", "#key-vouch")

	if code, body := apiPost(t, s, "/api/vouches", owner, map[string]string{"subject_type": "key", "subject_id": label}); code != http.StatusOK {
		t.Fatalf("vouch: %d %s", code, body)
	}
	p.click("#key-vouch-refresh")
	p.wait("vouched by one box", `document.querySelector("#key-vouch-status").textContent === "Vouched by 1 box."`, 5*time.Second)
	p.snap("key-vouched", "#key-vouch")
	p.finish(s)
}

// TestDashboardVouchWindow: the dashboard's vouch window opens from a #vouch= link, from a card's
// Vouch button and from the Community trust line; it gives a vouch with an owner key, names who
// now vouches, says plainly why a vouch was refused, lists the owner's vouches with Revoke on
// each, and gives the focus back when Escape or Close shuts it. It fits a phone, and stays shut
// until opened, so the projector's layout is as before.
func TestDashboardVouchWindow(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	for _, vp := range []viewport{
		{name: "vouch-390x844", width: 390, height: 844, scale: 2, mobile: true},
		{name: "vouch-1920x1080", width: 1920, height: 1080, scale: 1},
	} {
		t.Run(vp.name, func(t *testing.T) { vouchWindowWalk(t, vp) })
	}
}

func vouchWindowWalk(t *testing.T, vp viewport) {
	s := startSite(t)
	alice := enrollOverHTTPAt(t, s, "alice", "")
	enrollOverHTTPAt(t, s, "bob", "")
	code, raw := apiPost(t, s, "/api/keys", "", map[string]any{"accept": true})
	var k struct {
		Label string `json:"label"`
	}
	if err := json.Unmarshal(raw, &k); code != http.StatusOK || err != nil || k.Label == "" {
		t.Fatalf("new key: %d %s", code, raw)
	}
	const (
		win    = `document.querySelector("#vouch-window")`
		result = `document.querySelector("#vouch-result").textContent`
		rows   = `[...document.querySelectorAll("#vouch-mine li span")].map((s) => s.textContent).join("|")`
	)
	p := newTab(t, vp)
	p.expect("/api/vouches", http.StatusUnauthorized)
	p.expect("/api/vouches", http.StatusBadRequest)

	// Shut until opened.
	p.do("open the dashboard", chromedp.Navigate(s.origin+"/dashboard"))
	p.wait("the cards", `!!document.querySelector("#box-bob [data-f=vouch]")`, 10*time.Second)
	if eval[bool](p, "the window shown", win+`.open || `+win+`.getClientRects().length > 0`) {
		t.Error("the vouch window shows before it is opened")
	}

	// A vouch link opens the window with the key's label, and leaves the address.
	p.do("follow the vouch link", chromedp.Navigate(s.origin+"/dashboard#vouch="+k.Label))
	p.wait("the window with the label", win+`.open && document.querySelector("#vouch-subject").value === "`+k.Label+`" &&
		document.querySelector("#vouch-kind-key").checked`, 10*time.Second)
	if h := eval[string](p, "the address", `location.hash`); h != "" {
		t.Errorf("the address keeps %q", h)
	}
	if !eval[bool](p, "the focus", win+`.contains(document.activeElement)`) {
		t.Error("the focus stayed outside the open window")
	}
	if !eval[bool](p, "the fit", `(() => { const d = `+win+`; const r = d.getBoundingClientRect();
		return r.left >= 0 && r.right <= innerWidth + 0.5 && d.scrollWidth <= d.clientWidth + 1; })()`) {
		t.Error("the vouch window does not fit the screen's width")
	}

	// A wrong owner key is refused in plain words; the right one vouches.
	p.typeInto("#vouch-owner-key", "ctk_wrongwrongwrong")
	p.click("#vouch-give")
	p.wait("the refusal", result+` === "That owner key was not accepted. Check it and try again."`, 5*time.Second)
	eval[bool](p, "clear the owner key", `(() => { document.querySelector("#vouch-owner-key").value = ""; return true; })()`)
	p.typeInto("#vouch-owner-key", alice)
	p.click("#vouch-give")
	p.wait("the vouch", result+` === "Key `+k.Label+` is now vouched by alice."`, 5*time.Second)
	p.wait("your vouches", rows+` === "Key `+k.Label+`"`, 5*time.Second)
	p.snap("vouched", "")

	// A box cannot vouch for itself.
	p.click("#vouch-kind-box")
	eval[bool](p, "name alice", `(() => { document.querySelector("#vouch-subject").value = "alice"; return true; })()`)
	p.click("#vouch-give")
	p.wait("the self-vouch refusal", result+` === "A box cannot vouch for itself."`, 5*time.Second)

	// Revoke on a row of Your vouches.
	p.click("#vouch-mine li button")
	p.wait("the revoke", result+` === "Revoked: key `+k.Label+` holds no vouches now." && `+rows+` === ""`, 5*time.Second)

	// Escape shuts the window.
	p.do("press Escape", chromedp.KeyEvent(kb.Escape))
	p.wait("shut", `!`+win+`.open`, 5*time.Second)

	// A card's Vouch button opens it for that box, and Close gives the focus back to the button.
	p.click("#box-bob [data-f=vouch]")
	p.wait("the window for bob", win+`.open && document.querySelector("#vouch-kind-box").checked &&
		document.querySelector("#vouch-subject").value === "bob"`, 5*time.Second)
	p.click("#vouch-give")
	p.wait("bob vouched", result+` === "Box bob is now vouched by alice."`, 5*time.Second)
	p.snap("box-vouched", "")
	p.click("#vouch-close")
	p.wait("the focus on bob's Vouch button", `!`+win+`.open && document.activeElement === document.querySelector("#box-bob [data-f=vouch]")`, 5*time.Second)

	// The Community trust line opens it too; Escape gives the focus back to its button.
	p.click("#vouch-open")
	p.wait("open from the trust line", win+`.open && `+win+`.contains(document.activeElement)`, 5*time.Second)
	p.do("press Escape", chromedp.KeyEvent(kb.Escape))
	p.wait("the focus on the trust line's button", `!`+win+`.open && document.activeElement === document.querySelector("#vouch-open")`, 5*time.Second)
	p.finish(s)
}

// TestMessengerVouchedOnlyLast: the messenger, picking a box itself, takes an open box before a
// vouched-only one that comes first in the list, and takes a vouched-only box when it is the only
// one online.
func TestMessengerVouchedOnlyLast(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	card := func(name string, vouchedOnly bool) map[string]any {
		return map[string]any{"name": name, "display_name": name, "status": "online", "slots": 2, "in_flight": 0, "queue": 0,
			"vouched_only": vouchedOnly, "models": []map[string]any{{"name": "qwen2.5:0.5b"}}}
	}
	var list atomic.Value
	list.Store([]map[string]any{card("aaa-locked", true), card("zzz-open", false)})
	chat := web.Chat()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cards, _ := list.Load().([]map[string]any)
		var body any
		switch r.URL.Path {
		case "/api/boxes":
			body = cards
		case "/api/browser-nodes":
			body = []any{}
		case "/api/constellation":
			body = map[string]any{"total_gateways": 1, "online_gateways": 1, "total_online_boxes": 0, "gateways": []any{}}
		case "/_/site", "/api/site":
			body = map[string]any{"donate_url": ""}
		default:
			for _, c := range cards {
				if name, _ := c["name"].(string); r.URL.Path == "/api/boxes/"+name {
					body = c
				}
			}
			if body == nil {
				chat.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	addr, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", srv.Listener.Addr())
	}
	srv.Start()
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	origin := "http://" + chatDomain + ":" + strconv.Itoa(addr.Port)

	p := newChatTab(t, chatViewport{name: "vouched-only-1920x1080", width: 1920, height: 1080, scale: 1})
	p.open(origin + "/messenger")
	p.wait("pool default with open box ordered before vouched-only", `(() => {
		const pick = document.querySelector("#box-pick");
		const vals = Array.from(pick.options).map((o) => o.value);
		return pick.value === "__pool__" && vals.join(",") === "__pool__,zzz-open,aaa-locked";
	})()`, 10*time.Second)
	list.Store([]map[string]any{card("aaa-locked", true)})
	p.open(origin + "/messenger")
	p.wait("vouched-only box still offered when it is the only box online", `(() => {
		const pick = document.querySelector("#box-pick");
		const vals = Array.from(pick.options).map((o) => o.value);
		return pick.value === "__pool__" && vals.join(",") === "__pool__,aaa-locked";
	})()`, 10*time.Second)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pr := range p.problems {
		t.Error(pr)
	}
}
