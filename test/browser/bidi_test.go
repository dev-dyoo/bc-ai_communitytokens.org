// The messenger with a producer's display name and location that carry bidi controls, in headless
// Chrome against a stand-in API. Only with CT_BROWSER=1:
//
//	CT_BROWSER=1 go test -v -count=1 -run ChatBidi ./test/browser/
package browser

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/web"
)

// TestChatBidi: an invited producer sets a display name that ends in a right-to-left override
// (U+202E) and a location that starts with one. The messenger shows each producer string isolated,
// so the override cannot reverse the box name after it: the box picker's option holds each string
// between first-strong isolates, and a box host's box line, its status bar and the contacts' lines
// hold each one in a <bdi>, with the box name drawn to the right of the display name (ruling (f)).
func TestChatBidi(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	const (
		display = "Sev's laptop (sevslaptop)\u202e"
		place   = "\u202eVancouver"
		name    = "xyz"
		model   = "m1"
		// gatewayName is what the stand-in site first gives the messenger's status bar; the phone's
		// run at the end takes the default.
		gatewayName = "Fraser Valley Community Gateway"
		defaultName = "Vancouver Community Gateway"
	)
	var served atomic.Value // the gateway_name the stand-in site gives now
	served.Store(gatewayName)
	card := map[string]any{"name": name, "display_name": display, "location": place, "status": "online", "slots": 2,
		"in_flight": 0, "queue": 0, "models": []map[string]any{{"name": model}}}
	chat := web.Chat()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body any
		switch r.URL.Path {
		case "/_/status", "/api/boxes/" + name:
			body = card
		case "/api/boxes":
			body = []any{card}
		case "/api/browser-nodes":
			body = []any{}
		case "/api/constellation":
			body = map[string]any{"total_gateways": 1, "online_gateways": 1, "total_online_boxes": 0, "gateways": []any{}}
		case "/_/site", "/api/site":
			body = map[string]any{"donate_url": "", "gateway_name": served.Load()}
		default:
			chat.ServeHTTP(w, r)
			return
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

	p := newChatTab(t, chatViewport{name: "bidi-1920x1080", width: 1920, height: 1080, scale: 1})
	// The site: the box picker's option (after the Community Pool default).
	p.open(origin + "/messenger")
	p.wait("the box listed", `!!document.querySelector('#box-pick option[value="`+name+`"]')`, 10*time.Second)
	p.wait("the site's status names the gateway", `document.querySelector("#status").textContent === "Connected to the `+gatewayName+`"`, 10*time.Second)
	want := "\u2068" + display + "\u2069 (\u2068" + name + "\u2069) · \u2068" + place + "\u2069"
	if got := p.eval("the option", `document.querySelector('#box-pick option[value="`+name+`"]').textContent`); got != want {
		t.Errorf("box option %q, want %q", got, want)
	}
	// A box host: the box line, the status bar and the contacts' lines.
	p.open(origin + "/")
	p.wait("the box line", `document.querySelector("#box-name").textContent !== ""`, 10*time.Second)
	if got := p.eval("the box line", `JSON.stringify([...document.querySelector("#box-name").childNodes].map(n => n.nodeName + ":" + n.textContent))`); got !=
		mustJSON(t, []string{"BDI:" + display, "#text: (", "BDI:" + name, "#text:)"}) {
		t.Errorf("box line %s", got)
	}
	// The status bar names the gateway as the site's setting gives it, on a box host and on the site.
	p.wait("the status names the gateway", `document.querySelector("#status").textContent === "Connected to the `+gatewayName+`"`, 10*time.Second)
	// The box name is drawn after the display name, left to right, whatever the override says.
	if !p.check("the box name's place", `(() => { const b = document.querySelectorAll("#box-name bdi");
		return b.length === 2 && b[1].getBoundingClientRect().left >= b[0].getBoundingClientRect().right - 1; })()`) {
		t.Error("the box name is not drawn to the right of the display name")
	}
	for _, sel := range []string{"#chat-runs", `.contact[data-preset="coding"] [data-f=runs]`} {
		if got := p.eval(sel, `JSON.stringify([...document.querySelector(`+jsString(sel)+`).childNodes].map(n => n.nodeName + ":" + n.textContent))`); got !=
			mustJSON(t, []string{"#text:on ", "BDI:" + name, "#text: · ", "BDI:" + model}) {
			t.Errorf("%s %s", sel, got)
		}
	}
	p.mu.Lock()
	for _, pr := range p.problems {
		t.Error(pr)
	}
	p.mu.Unlock()

	// A phone: the status bar holds the whole line, wrapped.
	served.Store(defaultName)
	m := newChatTab(t, chatViewport{name: "gateway-390x844", width: 390, height: 844, scale: 2, mobile: true})
	m.open(origin + "/")
	m.wait("the status names the gateway", `document.querySelector("#status").textContent === "Connected to the `+defaultName+`" && document.fonts.status === "loaded"`, 10*time.Second)
	if !m.check("the status fits its pane", `(() => { const s = document.querySelector("#status"); return s.scrollWidth <= s.clientWidth + 1; })()`) {
		t.Error("the status line runs past its pane on a phone")
	}
	m.snap("status", ".statusbar")
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
