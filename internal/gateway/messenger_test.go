package gateway

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/proto"
)

// The Public AI Messenger's routes (task 7e): a box host serves the page at / and its files under
// /_/ from Gateway.Chat, and the box's status at /_/status; the apex serves the same page at
// /messenger. Every other path on a box host keeps the Proxy's answer.

const wantBoxPageCSP = "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' blob:; " +
	"media-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// echoChat stands in for web.Chat: it names the path it was asked for.
var echoChat = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "messenger "+r.URL.Path)
})

var echoSite = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "landing page") })

// Which headers a response must carry: a box-host messenger page, the apex, or the Proxy (as before).
const (
	hdrBoxPage = "box page"
	hdrApex    = "apex"
	hdrProxy   = "proxy"
	hdrNone    = ""
)

func checkHeaders(t *testing.T, what string, h http.Header, kind string) {
	t.Helper()
	switch kind {
	case hdrBoxPage:
		if got := h.Get("Content-Security-Policy"); got != wantBoxPageCSP {
			t.Errorf("%s: CSP %q", what, got)
		}
		if got := h.Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s: X-Frame-Options %q", what, got)
		}
		if got := h.Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: Referrer-Policy %q", what, got)
		}
		if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options %q", what, got)
		}
		if got := h.Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s: a page answers other origins: %q", what, got)
		}
	case hdrApex:
		if got := h.Get("Content-Security-Policy"); got != wantCSP("https://*.communitytokens.org") {
			t.Errorf("%s: CSP %q", what, got)
		}
		if got := h.Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s: X-Frame-Options %q", what, got)
		}
		if got := h.Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: Referrer-Policy %q", what, got)
		}
	case hdrProxy: // the box API's headers, unchanged: CORS for the landing page and nothing of the page's
		if got := h.Get("Access-Control-Allow-Origin"); got != "https://communitytokens.org" {
			t.Errorf("%s: Access-Control-Allow-Origin %q", what, got)
		}
		for _, name := range []string{"Content-Security-Policy", "X-Frame-Options", "Referrer-Policy"} {
			if got := h.Get(name); got != "" {
				t.Errorf("%s: %s %q on a box API answer", what, name, got)
			}
		}
	}
}

// TestMessengerRouting: GET (and HEAD) / and /_/* on a box host are the messenger's; every other
// path and method there keeps the Proxy's answer; the apex serves the page at /messenger and its
// files at /_/*.
func TestMessengerRouting(t *testing.T) {
	e := newGatewayEnv(t, nil, func(g *Gateway) {
		g.Site = echoSite
		g.Chat = echoChat
	})
	e.enroll("sevslaptop", testCard("sevs-mbp"), "Studio laptop")
	const box = "sevslaptop.communitytokens.org"
	for _, tc := range []struct {
		method, host, path, xbox string
		status                   int
		body                     string // the exact body, or for a JSON error its message
		headers                  string
	}{
		{"GET", box, "/", "", 200, "messenger /", hdrBoxPage},
		{"HEAD", box, "/", "", 200, "", hdrBoxPage},
		{"GET", box, "/?from=card", "", 200, "messenger /", hdrBoxPage},
		{"GET", "SevsLaptop.CommunityTokens.org:443", "/", "", 200, "messenger /", hdrBoxPage},
		{"GET", box, "/_/messenger.js", "", 200, "messenger /_/messenger.js", hdrBoxPage},
		{"GET", box, "/_/img/bunny-128.png", "", 200, "messenger /_/img/bunny-128.png", hdrBoxPage},
		{"GET", "127.0.0.1:8080", "/", "sevslaptop", 200, "messenger /", hdrBoxPage},

		// Everything else on a box host is the Proxy's, as before.
		{"POST", box, "/", "", 404, "not found", hdrProxy},
		{"PUT", box, "/_/messenger.js", "", 404, "not found", hdrProxy},
		{"POST", box, "/_/status", "", 404, "not found", hdrProxy},
		{"GET", box, "/_", "", 404, "not found", hdrProxy},
		{"GET", box, "/messenger", "", 404, "not found", hdrProxy},
		{"GET", box, "/index.html", "", 404, "not found", hdrProxy},
		{"GET", box, "/dashboard", "", 404, "not found", hdrProxy},
		{"GET", box, "/api/boxes", "", 404, "not found", hdrProxy},
		{"GET", box, "/v1/models", "", 401, "invalid key", hdrProxy},
		{"POST", box, "/v1/chat/completions", "", 401, "invalid key", hdrProxy},
		{"OPTIONS", box, "/", "", 204, "", hdrProxy},
		{"OPTIONS", box, "/v1/chat/completions", "", 204, "", hdrProxy},

		// No messenger for a box that does not exist.
		{"GET", "nobody.communitytokens.org", "/", "", 404, "unknown box", hdrNone},
		{"GET", "nobody.communitytokens.org", "/_/messenger.js", "", 404, "unknown box", hdrNone},
		{"GET", "nobody.communitytokens.org", "/_/status", "", 404, "unknown box", hdrNone},
		{"GET", "evil.example", "/", "", 404, "unknown box", hdrNone},
		{"GET", "-bad-.communitytokens.org", "/", "", 404, "unknown box", hdrNone},

		// The apex: the page at /messenger, its files at /_/, the landing page at /.
		{"GET", "communitytokens.org", "/messenger", "", 200, "messenger /messenger", hdrApex},
		{"HEAD", "communitytokens.org", "/messenger", "", 200, "", hdrApex},
		{"GET", "www.communitytokens.org", "/messenger", "", 200, "messenger /messenger", hdrApex},
		{"GET", "communitytokens.org", "/_/messenger.css", "", 200, "messenger /_/messenger.css", hdrApex},
		{"GET", "127.0.0.1:8080", "/messenger", "", 200, "messenger /messenger", hdrApex},
		{"GET", "communitytokens.org", "/", "", 200, "landing page", hdrNone},
		{"POST", "communitytokens.org", "/messenger", "", 200, "landing page", hdrNone}, // the site's, as for any other path
	} {
		what := tc.method + " " + tc.host + tc.path
		if tc.xbox != "" {
			what += " (X-CT-Box " + tc.xbox + ")"
		}
		r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
		r.Host = tc.host
		if tc.xbox != "" {
			r.Header.Set("X-CT-Box", tc.xbox)
		}
		got := e.serve(r)
		if got.status != tc.status {
			t.Errorf("%s: got %d %s, want %d", what, got.status, got.body, tc.status)
			continue
		}
		switch {
		case tc.body == "" || tc.method == "HEAD":
		case strings.HasPrefix(got.hdr.Get("Content-Type"), "application/json"):
			if msg := errMessage(t, string(got.body)); msg != tc.body {
				t.Errorf("%s: %s, want %q", what, got.body, tc.body)
			}
		case string(got.body) != tc.body:
			t.Errorf("%s: %q, want %q", what, got.body, tc.body)
		}
		checkHeaders(t, what, got.hdr, tc.headers)
	}
}

// TestMessengerWithoutChat: a gateway with no messenger handler keeps every answer it gave before.
func TestMessengerWithoutChat(t *testing.T) {
	e := newGatewayEnv(t, nil)
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	for _, tc := range []struct {
		host, path string
		status     int
	}{
		{"sevslaptop.communitytokens.org", "/", 404},
		{"sevslaptop.communitytokens.org", "/_/messenger.js", 404},
		{"communitytokens.org", "/messenger", 404},
		{"communitytokens.org", "/_/messenger.js", 404},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", tc.path, nil)
		r.Host = tc.host
		if got := e.serve(r); got.status != tc.status {
			t.Errorf("%s%s: %d %s, want %d", tc.host, tc.path, got.status, got.body, tc.status)
		}
	}
}

type boxStatusJSON struct {
	Name         string   `json:"name"`
	DisplayName  string   `json:"display_name"`
	Status       string   `json:"status"`
	Slots        int      `json:"slots"`
	InFlight     int      `json:"in_flight"`
	Queue        int      `json:"queue"`
	MaxTokens    int      `json:"max_tokens"`
	Capabilities []string `json:"capabilities"`
	AllowTools   bool     `json:"allow_tools"`
	VouchedOnly  bool     `json:"vouched_only"`
	Models       []struct {
		Name          string `json:"name"`
		Parameters    string `json:"parameters"`
		Quantization  string `json:"quantization"`
		ContextLength int    `json:"context_length"`
		ContextLabel  string `json:"context_label"`
	} `json:"models"`
}

// TestBoxStatus: /_/status on a box host gives the card's status, slots, requests in flight,
// queue and models, the same figures /api/boxes/{name} gives, the answer cap (admin max-tokens),
// and nothing private.
func TestBoxStatus(t *testing.T) {
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Chat = echoChat })
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "Studio laptop")
	e.enroll("test-e2e", testCard("e2e-host"), "")
	e.addKey("key_consumer", "ctk_consumer", "", false)

	status := func(host string) (apiResp, boxStatusJSON) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/_/status", nil)
		r.Host = host
		got := e.serve(r)
		var v boxStatusJSON
		if got.status == 200 {
			got.decode(t, &v)
		}
		return got, v
	}
	cardOf := func(name string) cardView {
		t.Helper()
		var c cardView
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/boxes/"+name, nil)
		r.Host = "communitytokens.org"
		e.serve(r).want(t, 200).decode(t, &c)
		return c
	}
	same := func(what string, v boxStatusJSON, c cardView) {
		t.Helper()
		if v.Name != c.Name || v.DisplayName != c.DisplayName || v.Status != c.Status || v.Slots != c.Slots ||
			v.InFlight != c.InFlight || v.Queue != c.Queue || len(v.Models) != len(c.Models) {
			t.Errorf("%s: status %+v, card %+v", what, v, c)
		}
	}

	// Offline before the agent connects; the models come from the card saved at enrollment.
	got, v := status("sevslaptop.communitytokens.org")
	got.want(t, 200)
	if v.Status != "offline" || v.Name != "sevslaptop" || v.DisplayName != "Studio laptop" || v.Slots != 2 ||
		len(v.Models) != 1 || v.Models[0].Name != "qwen4:35b-a3b" || v.Models[0].ContextLength != 1048576 ||
		v.Models[0].ContextLabel != "model maximum" || v.MaxTokens != 4096 {
		t.Errorf("before connect: %s", got.body)
	}
	same("before connect", v, cardOf("sevslaptop"))
	if ct, cc := got.hdr.Get("Content-Type"), got.hdr.Get("Cache-Control"); ct != "application/json" || cc != "no-store" {
		t.Errorf("Content-Type %q, Cache-Control %q", ct, cc)
	}
	checkHeaders(t, "/_/status", got.hdr, hdrBoxPage)
	var raw map[string]json.RawMessage
	got.decode(t, &raw)
	var keys []string
	for k := range raw {
		keys = append(keys, k)
	}
	// The test card's agent is 0.1.0, which predates allow_tools, so that field is left out
	// (TestAllowToolsByAgentVersion).
	if len(raw) != 11 {
		t.Errorf("fields %q, want name, display_name, status, next_change, slots, in_flight, queue, max_tokens, models, capabilities, vouched_only", keys)
	}
	// The answer cap's key is the one place "token" may appear.
	public := strings.Replace(string(got.body), `"max_tokens":4096,`, "", 1)
	for _, private := range []string{"sevs-mbp", "127.0.0.1", "11434", "think", "hostname", "owner", "token", "hash"} {
		if strings.Contains(public, private) {
			t.Errorf("status shows %q: %s", private, got.body)
		}
	}

	// Online, with both slots taken and one call waiting.
	a := e.connectCard("sevslaptop", en.token, true, &card)
	body := chatBody("qwen4:35b-a3b", "hello", true)
	calls := []<-chan result{e.postAsync("sevslaptop", "ctk_consumer", body), e.postAsync("sevslaptop", "ctk_consumer", body)}
	ids := []uint64{a.nextReq().ID, a.nextReq().ID}
	calls = append(calls, e.postAsync("sevslaptop", "ctk_consumer", body))
	waitFor(t, "a call waiting", func() bool { return e.hub.Queue("sevslaptop") == 1 })
	got, v = status("sevslaptop.communitytokens.org")
	if v.Status != "online" || v.InFlight != 2 || v.Queue != 1 || v.Slots != 2 {
		t.Errorf("busy: %s", got.body)
	}
	same("busy", v, cardOf("sevslaptop"))
	for _, id := range ids {
		a.answer(id, "hi")
	}
	a.answer(a.nextReq().ID, "hi")
	for _, c := range calls {
		if r := recv(t, c); r.status != 200 {
			t.Errorf("call: %d %s", r.status, r.body)
		}
	}
	waitFor(t, "slots free", func() bool { return e.hub.running("sevslaptop") == 0 })
	if _, v = status("sevslaptop.communitytokens.org"); v.Status != "online" || v.InFlight != 0 || v.Queue != 0 {
		t.Errorf("idle: %+v", v)
	}

	// The agent goes away: offline, and the models stay listed.
	_ = a.ws.CloseNow()
	waitFor(t, "box offline", func() bool { return !e.hub.Online("sevslaptop") })
	if _, v = status("sevslaptop.communitytokens.org"); v.Status != "offline" || len(v.Models) != 1 {
		t.Errorf("after the agent left: %+v", v)
	}

	// A test box has a page and a status too; a disabled box is offline; an unknown one is 404.
	if got, v = status("test-e2e.communitytokens.org"); got.status != 200 || v.Name != "test-e2e" {
		t.Errorf("test box: %d %s", got.status, got.body)
	}
	// A disabled box is offline with nothing of its card: no display name, models or calls, even
	// with its agent still connected and a call in flight. The answer cap is the site's, so it stays.
	a = e.connectCard("sevslaptop", en.token, true, &card)
	held := e.postAsync("sevslaptop", "ctk_consumer", body)
	heldID := a.nextReq().ID
	e.mustAdmin("disable-box", "sevslaptop")
	if got, v = status("sevslaptop.communitytokens.org"); got.status != 200 || v.Status != "offline" || v.Name != "sevslaptop" ||
		v.DisplayName != "" || len(v.Models) != 0 || v.InFlight != 0 || v.Queue != 0 || v.Slots != 2 || v.MaxTokens != 4096 ||
		!strings.Contains(string(got.body), `"display_name":""`) || !strings.Contains(string(got.body), `"models":[]`) {
		t.Errorf("disabled box: %d %s", got.status, got.body)
	}
	a.answer(heldID, "hi")
	recv(t, held)
	got, _ = status("nobody.communitytokens.org")
	got.wantError(t, 404, "unknown box")
}

// TestBoxSite: /_/site on a box host gives the messenger there the site's settings, as /api/site
// gives them on the apex: the donate link, "" when unset, and the answer cap. The apex has no
// /_/site.
func TestBoxSite(t *testing.T) {
	const link = "https://donate.stripe.com/abc123"
	for _, donate := range []string{"", link} {
		e := newGatewayEnv(t, nil, func(g *Gateway) {
			g.Chat = chat404
			if err := g.SetDonateURL(donate); err != nil {
				t.Fatal(err)
			}
		})
		e.enroll("sevslaptop", testCard("sevs-mbp"), "")
		get := func(method, host, path string) apiResp {
			r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
			r.Host = host
			return e.serve(r)
		}
		got := get("GET", "sevslaptop.communitytokens.org", "/_/site").want(t, 200)
		var site map[string]any
		got.decode(t, &site)
		if len(site) != 5 || site["donate_url"] != donate || site["max_tokens"] != 4096.0 || site["gateway_name"] != "Vancouver Community Gateway" ||
			site["rate_per_minute"] != 120.0 || site["rate_per_day"] != 2000.0 {
			t.Errorf("donate %q: %s", donate, got.body)
		}
		if ct, cc := got.hdr.Get("Content-Type"), got.hdr.Get("Cache-Control"); ct != "application/json" || cc != "no-store" {
			t.Errorf("Content-Type %q, Cache-Control %q", ct, cc)
		}
		checkHeaders(t, "/_/site", got.hdr, hdrBoxPage)
		if apex := get("GET", "communitytokens.org", "/api/site"); string(apex.body) != string(got.body) {
			t.Errorf("box host %s, apex %s", got.body, apex.body)
		}
		get("GET", "nobody.communitytokens.org", "/_/site").wantError(t, 404, "unknown box")
		get("POST", "sevslaptop.communitytokens.org", "/_/site").wantError(t, 404, "not found")
		if r := get("GET", "communitytokens.org", "/_/site"); r.status != 404 {
			t.Errorf("apex /_/site: %d %s", r.status, r.body)
		}
	}
}

// chat404 stands in for web.Chat where a test needs its 404 for paths it has no file for.
var chat404 = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })

// TestBoxPageKeepsAPI: with the messenger on a box host, a streamed chat completion on the same
// host still streams through the Proxy with its own headers.
func TestBoxPageKeepsAPI(t *testing.T) {
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Chat = echoChat })
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "")
	e.addKey("key_consumer", "ctk_consumer", "", false)
	a := e.connectCard("sevslaptop", en.token, true, &card)

	req, err := http.NewRequestWithContext(t.Context(), "POST", e.srv.URL+"/v1/chat/completions", strings.NewReader(chatBody("qwen4:35b-a3b", "hi", true)))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "sevslaptop.communitytokens.org"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer ctk_consumer")
	done := make(chan *http.Response, 1)
	go func() {
		//nolint:bodyclose // the test closes it once it comes through done
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			close(done)
			return
		}
		done <- resp
	}()
	id := a.nextReq().ID
	a.send(proto.Frame{T: "head", ID: id, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
		proto.Frame{T: "body", ID: id, Body: []byte(`data: {"choices":[{"index":0,"delta":{"content":"first"}}]}` + "\n\n")})
	resp := <-done
	if resp == nil {
		t.FailNow()
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("%d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	checkHeaders(t, "stream", resp.Header, hdrProxy)
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.Contains(line, `"first"`) {
		t.Fatalf("first line before the end %q %v", line, err)
	}
	a.send(proto.Frame{T: "body", ID: id, Body: []byte("data: [DONE]\n\n")}, proto.Frame{T: "end", ID: id})
}

// TestBoxCapabilities verifies the gateway sanitizes agent-reported capabilities, exposes them on
// /api/boxes, /api/boxes/{name} and /_/status, and returns an empty JSON array (never null) for
// older agents that report none.
func TestBoxCapabilities(t *testing.T) {
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Chat = echoChat })
	legacyCard := testCard("legacy-host")
	e.enroll("legacybox", legacyCard, "Legacy")

	mediaCard := testCard("media-host")
	mediaCard.Capabilities = []string{"images", "bogus", "chat", "images"}
	mediaCard.AllowTools = true
	mediaCard.AgentVersion = "0.1.8" // the first agent to report allow_tools
	en := e.enroll("mediabox", mediaCard, "Media")

	// Legacy card without capabilities reports [] on both /api/boxes/{name} and /_/status.
	var legacyView cardView
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/boxes/legacybox", nil)
	r.Host = "communitytokens.org"
	resp := e.serve(r).want(t, 200)
	if !strings.Contains(string(resp.body), `"capabilities":[]`) {
		t.Fatalf("legacy card lacks empty capabilities array: %s", resp.body)
	}
	resp.decode(t, &legacyView)
	if len(legacyView.Capabilities) != 0 {
		t.Fatalf("legacy capabilities %v", legacyView.Capabilities)
	}

	// Media box connects with unsanitized capabilities; gateway normalizes and exposes them.
	a := e.connectCard("mediabox", en.token, true, &mediaCard)
	defer func() { _ = a.ws.CloseNow() }()

	var mediaView cardView
	r = httptest.NewRequestWithContext(t.Context(), "GET", "/api/boxes/mediabox", nil)
	r.Host = "communitytokens.org"
	e.serve(r).want(t, 200).decode(t, &mediaView)
	if !slices.Equal(mediaView.Capabilities, []string{proto.CapChat, proto.CapImages}) || mediaView.AllowTools == nil || !*mediaView.AllowTools {
		t.Fatalf("card capabilities %v allow_tools %v, want [chat images] true", mediaView.Capabilities, mediaView.AllowTools)
	}

	var st boxStatusJSON
	r = httptest.NewRequestWithContext(t.Context(), "GET", "/_/status", nil)
	r.Host = "mediabox.communitytokens.org"
	e.serve(r).want(t, 200).decode(t, &st)
	if !slices.Equal(st.Capabilities, []string{proto.CapChat, proto.CapImages}) || !st.AllowTools {
		t.Fatalf("status capabilities %v allow_tools %v, want [chat images] true", st.Capabilities, st.AllowTools)
	}
}

// TestAllowToolsByAgentVersion: /api/boxes, /api/boxes/{name} and /_/status show allow_tools as an
// agent of 0.1.8 or later reported it. They leave the field out for an older agent, which sends
// none and enforces no tool policy, and for an agent version the gateway cannot read (ADR 0012).
// The status of a connected box, read from the hub's card, follows the same rule.
func TestAllowToolsByAgentVersion(t *testing.T) {
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Chat = echoChat })
	cases := []struct {
		box, version string
		allow        bool
		want         string // the raw allow_tools value; "" when the field is left out
	}{
		{"oldbox", "0.1.7", false, ""},
		{"oldclaimbox", "0.1.7", true, ""},
		{"firstbox", "0.1.8", false, "false"},
		{"optinbox", "0.1.8", true, "true"},
		{"patchbox", "0.1.10", false, "false"},
		{"minorbox", "0.2.0", true, "true"},
		{"majorbox", "1.0.0", false, "false"},
		{"emptybox", "", false, ""},
		{"devbox", "dev", true, ""},
		{"shortbox", "0.2", true, ""},
	}
	field := func(what string, body []byte) string {
		t.Helper()
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatalf("%s: %v: %s", what, err, body)
		}
		return string(raw["allow_tools"])
	}
	get := func(host, path string) []byte {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Host = host
		return e.serve(r).want(t, 200).body
	}
	cards := map[string]proto.Card{}
	tokens := map[string]string{}
	for _, c := range cases {
		card := testCard(c.box + "-host")
		card.AgentVersion, card.AllowTools = c.version, c.allow
		cards[c.box] = card
		tokens[c.box] = e.enroll(c.box, card, "").token
	}

	check := func(when string) {
		t.Helper()
		var list []json.RawMessage
		if err := json.Unmarshal(get("communitytokens.org", "/api/boxes"), &list); err != nil {
			t.Fatalf("%s: list: %v", when, err)
		}
		listed := map[string]string{}
		for _, raw := range list {
			var n struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(raw, &n); err != nil {
				t.Fatalf("%s: list entry: %v", when, err)
			}
			listed[n.Name] = field(when+" list", raw)
		}
		for _, c := range cases {
			if got, ok := listed[c.box]; !ok || got != c.want {
				t.Errorf("%s: /api/boxes %s (agent %q, allow %v): allow_tools %q (listed %v), want %q", when, c.box, c.version, c.allow, got, ok, c.want)
			}
			if got := field(when+" card", get("communitytokens.org", "/api/boxes/"+c.box)); got != c.want {
				t.Errorf("%s: /api/boxes/%s (agent %q, allow %v): allow_tools %q, want %q", when, c.box, c.version, c.allow, got, c.want)
			}
			if got := field(when+" status", get(c.box+".communitytokens.org", "/_/status")); got != c.want {
				t.Errorf("%s: /_/status on %s (agent %q, allow %v): allow_tools %q, want %q", when, c.box, c.version, c.allow, got, c.want)
			}
		}
	}

	check("offline")
	for _, c := range cases {
		card := cards[c.box]
		a := e.connectCard(c.box, tokens[c.box], true, &card)
		defer func() { _ = a.ws.CloseNow() }()
	}
	check("online")
}

// TestAllowToolsReadsAgentVersion: the gateway reads the version this repository's agent sends as
// one that reports allow_tools. An agent version in a form versionAtLeast cannot read would leave
// allow_tools off every card of the boxes that run it.
func TestAllowToolsReadsAgentVersion(t *testing.T) {
	if !versionAtLeast(agent.Version, allowToolsSince) {
		t.Fatalf("agent version %q: the gateway leaves allow_tools out for it; want %d.%d.%d or later in MAJOR.MINOR.PATCH digits",
			agent.Version, allowToolsSince[0], allowToolsSince[1], allowToolsSince[2])
	}
}
