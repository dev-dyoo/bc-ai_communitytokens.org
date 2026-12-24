// Headless Chrome test of "Choose your gateway", the start of the enrollment form (#57): one gateway,
// three gateways, and a list that does not load.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestGatewayChoice ./test/browser/
package browser

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/security"
	"github.com/chromedp/chromedp"

	"github.com/past5/communitytokens.org/internal/gateway"
)

// joinHub enrolls a gateway at origin on the hub s, opted in. An online one sends a heartbeat of 2
// boxes online out of 5.
func joinHub(t *testing.T, s *chatSite, id, name, place, origin string, online bool) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := gateway.Admin(t.Context(), s.st, []string{"gateway-invite", id, "--id", id, "--url", origin}, &out); err != nil {
		t.Fatal(err)
	}
	post := func(path, token string, body any) []byte {
		b, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.server+path, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		got, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 300 {
			t.Fatalf("POST %s: %d %s", path, resp.StatusCode, got)
		}
		return got
	}
	var enrolled gateway.ConstellationEnrollResp
	if err := json.Unmarshal(post("/api/constellation/enroll", "", gateway.ConstellationEnrollReq{Invite: strings.TrimSpace(out.String()), ID: id,
		Name: name, PublicURL: origin, Location: place, PublicKey: base64.RawURLEncoding.EncodeToString(pub), OptInDashboard: true}), &enrolled); err != nil {
		t.Fatal(err)
	}
	if !online {
		return
	}
	hb, _ := json.Marshal(gateway.ConstellationHeartbeat{GatewayID: id, Name: name, PublicURL: origin, Location: place, OptInDashboard: true,
		OpenToMembers: true, OnlineBoxes: 2, TotalBoxes: 5, Timestamp: time.Now().Unix()})
	post("/api/constellation/heartbeat", enrolled.Token, gateway.ConstellationHeartbeatReq{Payload: string(hb), Signature: gateway.SignConstellationPayload(priv, hb)})
}

// choices reads the list as one line a gateway: its name, id, place, state, address, and the link's
// address or "chosen" or "no link".
const choices = `[...document.querySelectorAll("#gateway-list > li")].map((li) => {
	const a = li.querySelector("a");
	const t = (s) => li.querySelector(s) ? li.querySelector(s).textContent : "";
	return [t(".gateway-name"), t(".gateway-id"), t(".gateway-place"), t(".gateway-state"), t(".gateway-host"),
		a ? a.href + " " + a.rel + " " + (a.target || "same tab") : li.querySelector('[aria-current="true"]') ? "chosen" : "no link"].join("|");
}).join("\n")`

func TestGatewayChoice(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	const listed = `document.querySelectorAll("#gateway-list > li").length > 0`
	const enrollsOn = `document.querySelector("#enroll-gateway").textContent.replace(/\s+/g, " ").trim()`
	for _, vp := range []chatViewport{{name: "gateways-1280x900", width: 1280, height: 900, scale: 1},
		{name: "gateways-390x844", width: 390, height: 844, scale: 2, mobile: true}} {
		t.Run(vp.name, func(t *testing.T) {
			// The peer records what reaches it, to show that a choice carries nothing along.
			var mu sync.Mutex
			var reached []string
			peer := startChatSiteWith(t, func(h http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					reached = append(reached, r.Method+" "+r.URL.RequestURI()+" "+r.Referer())
					mu.Unlock()
					h.ServeHTTP(w, r)
				})
			})
			if err := gateway.Admin(t.Context(), peer.st, []string{"gateway-name", "Frankfurt Community Gateway"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			host := func(origin string) string { return strings.TrimPrefix(origin, "http://") }

			// One gateway: the page's own, chosen, and the form names it.
			s := startChatSite(t)
			p := newChatTab(t, vp)
			p.open(s.origin + "/")
			p.wait("the list", listed, 10*time.Second)
			if got, want := p.eval("choices", choices), "Vancouver Community Gateway|||Online, 0 of 0 boxes online|"+host(s.origin)+"|chosen"; got != want {
				t.Errorf("one gateway:\n%s\nwant\n%s", got, want)
			}
			if got, want := p.eval("the form's gateway", enrollsOn), "This form enrolls on Vancouver Community Gateway, "+host(s.origin)+"."; got != want {
				t.Errorf("form says %q, want %q", got, want)
			}

			// Three gateways, one of them offline, and a name that tries to turn the line around. The hub
			// has declared its place by now, and its own entry shows it.
			if err := gateway.Admin(t.Context(), s.st, []string{"gateway-place", "Vancouver, BC", "49.28", "-123.12"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			joinHub(t, s, "frankfurt", "Frankfurt Community Gateway", "Frankfurt", peer.origin, true)
			joinHub(t, s, "singapore", "<b>Singapore</b>\u202e", "Singapore", "https://singapore.example.org", false)
			p.open(s.origin + "/?ref=friendbox")
			p.wait("the list", listed, 10*time.Second)
			want := strings.Join([]string{
				"Vancouver Community Gateway||Vancouver, BC|Online, 0 of 0 boxes online|" + host(s.origin) + "|chosen",
				"Frankfurt Community Gateway|ID: frankfurt|Frankfurt|Online, 2 of 5 boxes online|" + host(peer.origin) + "|" + peer.origin + "/#share-your-computer noopener noreferrer same tab",
				"<b>Singapore</b>\u202e|ID: singapore|Singapore|Offline, 0 of 0 boxes online|singapore.example.org|no link",
			}, "\n")
			if got := p.eval("choices", choices); got != want {
				t.Errorf("three gateways:\n%s\nwant\n%s", got, want)
			}
			if !p.check("the names are isolated text", `[...document.querySelectorAll(".gateway-name, .gateway-place")].every(e => e.closest("bdi") || e.tagName === "BDI") && !document.querySelector("#gateway-list b")`) {
				t.Error("a gateway's text is markup or has no bdi around it")
			}
			if !p.check("fits the window", `document.documentElement.scrollWidth <= window.innerWidth`) {
				t.Error("the page scrolls sideways")
			}
			p.snap("three", "#enroll-form")

			// Choosing another opens its own page, with an empty form that names it.
			p.typeInto("#invite", "cti_typedhere")
			p.typeInto("#box", "typedbox")
			p.click(`#gateway-list a`)
			p.wait("the other gateway's page", `location.origin === "`+peer.origin+`" && `+listed, 10*time.Second)
			if got, want := p.eval("the form's gateway", enrollsOn), "This form enrolls on Frankfurt Community Gateway, "+host(peer.origin)+"."; got != want {
				t.Errorf("form says %q, want %q", got, want)
			}
			if got := p.eval("what came along", `[location.search, document.referrer, document.querySelector("#invite").value, document.querySelector("#box").value,
				document.querySelector("#referral-note").hidden].join("|")`); got != "||||true" {
				t.Errorf("the other page received %q", got)
			}
			mu.Lock()
			for _, r := range reached {
				if strings.Contains(r, "typed") || strings.Contains(r, "friendbox") || strings.Contains(r, s.origin) || strings.HasPrefix(r, "POST") {
					t.Errorf("the other gateway received %q", r)
				}
			}
			mu.Unlock()

			// A list that does not load: the form says where it enrolls and still works.
			broken := startChatSiteWith(t, func(h http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/constellation" {
						http.Error(w, "down", http.StatusServiceUnavailable)
						return
					}
					h.ServeHTTP(w, r)
				})
			})
			p.expect("/api/constellation", http.StatusServiceUnavailable)
			p.open(broken.origin + "/")
			p.wait("the failure", `document.querySelector("#gateway-status").textContent.includes("did not load")`, 10*time.Second)
			if got, want := p.eval("the form's gateway", enrollsOn), "This form enrolls on "+host(broken.origin)+"."; got != want {
				t.Errorf("form says %q, want %q", got, want)
			}
			var inv bytes.Buffer
			if err := gateway.Admin(t.Context(), broken.st, []string{"invite", "gateway choice"}, &inv); err != nil {
				t.Fatal(err)
			}
			p.typeInto("#invite", strings.TrimSpace(inv.String()))
			p.typeInto("#box", "typedbox")
			p.click("#start-button")
			p.wait("the command", `document.querySelector("#command").textContent.includes("/install.sh")`, 10*time.Second)
			p.collectCSP()
			p.mu.Lock()
			defer p.mu.Unlock()
			for _, pr := range append(p.problems, p.csp...) {
				t.Error(pr)
			}
		})
	}
}

// TestGatewayChoiceBadAddresses: on an https page, as production serves it, an entry of the list
// becomes a link only when its address is a bare https origin. An http one, one with a user, a path,
// a query or a fragment, and a javascript: or data: one are left out and counted.
func TestGatewayChoiceBadAddresses(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	entries := []map[string]any{{"id": "self", "self": true, "name": "Vancouver Community Gateway", "public_url": "https://communitytokens.org",
		"status": "online", "open_to_members": true}}
	for id, u := range map[string]string{
		"good":       "https://frankfurt.example.org",
		"plain-http": "http://frankfurt.example.org",
		"with-user":  "https://communitytokens.org@evil.example.org",
		"with-path":  "https://frankfurt.example.org/enroll",
		"with-query": "https://frankfurt.example.org/?a=b",
		"with-hash":  "https://frankfurt.example.org/#x",
		"script":     "javascript:document.title='owned'",
		"data":       "data:text/html,owned",
		"relative":   "/enroll",
		"empty":      "",
	} {
		entries = append(entries, map[string]any{"id": id, "name": id, "public_url": u, "status": "online", "open_to_members": true})
	}
	list, err := json.Marshal(map[string]any{"gateways": entries})
	if err != nil {
		t.Fatal(err)
	}
	var site http.Handler
	startChatSiteWith(t, func(h http.Handler) http.Handler {
		site = h
		return h
	})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/constellation" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(list)
			return
		}
		site.ServeHTTP(w, r)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // Chrome's first tries refuse the test certificate
	srv.StartTLS()
	t.Cleanup(srv.Close)
	p := newChatTab(t, chatViewport{name: "gateways-bad-1280x900", width: 1280, height: 900, scale: 1})
	p.do("accept the test server's certificate", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, security.SetIgnoreCertificateErrors, security.SetIgnoreCertificateErrorsParams{Ignore: true})
		return err
	}))
	p.open("https://" + chatDomain + ":" + srv.URL[strings.LastIndex(srv.URL, ":")+1:] + "/")
	p.wait("the list", `document.querySelectorAll("#gateway-list > li").length > 0`, 10*time.Second)
	if got := p.eval("the page's scheme", `location.protocol`); got != "https:" {
		t.Fatalf("the page is on %s", got)
	}
	got := p.eval("the links", `[...document.querySelectorAll("#gateway-list > li")].map((li) => li.querySelector(".gateway-name").textContent + " " +
		(li.querySelector("a") ? li.querySelector("a").href : "no link")).join("\n")`)
	if want := "Vancouver Community Gateway no link\ngood https://frankfurt.example.org/#share-your-computer"; got != want {
		t.Errorf("the list shows:\n%s\nwant\n%s", got, want)
	}
	if got, want := p.text("#gateway-status"), "9 more gateways are listed on the dashboard."; got != want {
		t.Errorf("status %q, want %q", got, want)
	}
}
