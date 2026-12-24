package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/agent/event"
)

// newTestHub serves body as the hub's list of gateways and returns the hub's address.
func newTestHub(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/constellation" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func listOf(entries ...string) string { return `{"gateways":[` + strings.Join(entries, ",") + `]}` }

func entry(id, name, url, status string) string {
	b, _ := json.Marshal(map[string]any{"id": id, "name": name, "public_url": url, "status": status, "location": "Frankfurt",
		"online_boxes": 2, "total_boxes": 3, "open_to_members": true})
	return string(b)
}

// countingGateway answers every request with an empty object and counts them.
func countingGateway(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

// jsonGateways runs Gateways as --json does and returns its report.
func jsonGateways(t *testing.T, env Env) event.Gateways {
	t.Helper()
	var buf bytes.Buffer
	env.Events = event.NewWriter(&buf)
	if err := Gateways(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	var got event.Gateways
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("%v in %s", err, buf.String())
	}
	return got
}

// TestGatewaysLists: ct-agent gateways shows each gateway of the hub's list, times one request to
// each online one and sends none to an offline one, and marks one timed gateway as the quickest.
func TestGatewaysLists(t *testing.T) {
	self, selfN := countingGateway(t)
	peer, peerN := countingGateway(t)
	off, offN := countingGateway(t)
	env, out := newTestEnv(t, "")
	env.Hub = newTestHub(t, listOf(entry("self", "Vancouver Community Gateway", self, "online"),
		entry("frankfurt", "Frankfurt Community Gateway", peer, "online"),
		entry("singapore", "Singapore Community Gateway", off, "offline")))
	got := jsonGateways(t, env)
	if got.Hub != env.Hub || len(got.Gateways) != 3 || len(got.LeftOut) != 0 {
		t.Fatalf("report %+v", got)
	}
	quickest := 0
	for i, id := range []string{"self", "frankfurt", "singapore"} {
		g := got.Gateways[i]
		if g.ID != id || (g.RoundTripMS != nil) != (id != "singapore") || *g.OnlineBoxes != 2 || *g.TotalBoxes != 3 {
			t.Errorf("gateway %d: %+v", i, g)
		}
		if g.Quickest {
			quickest++
		}
	}
	if quickest != 1 {
		t.Errorf("%d gateways marked quickest, want 1", quickest)
	}
	if selfN.Load() != 1 || peerN.Load() != 1 || offN.Load() != 0 {
		t.Errorf("timing requests: %d, %d and %d to the offline one; want 1, 1, 0", selfN.Load(), peerN.Load(), offN.Load())
	}
	if err := Gateways(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"frankfurt", "Frankfurt Community Gateway", peer, "2 of 3 boxes online", "offline", "quickest from here", "--gateway ID"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// TestMarkQuickest: the mark goes to the shortest measured time, and to none when none answered.
func TestMarkQuickest(t *testing.T) {
	ms := func(n int64) *int64 { return &n }
	gs := []event.Gateway{{ID: "a", RoundTripMS: ms(90)}, {ID: "b"}, {ID: "c", RoundTripMS: ms(12)}, {ID: "d", RoundTripMS: ms(12)}}
	markQuickest(gs)
	if gs[0].Quickest || gs[1].Quickest || !gs[2].Quickest || gs[3].Quickest {
		t.Errorf("marked %+v", gs)
	}
	none := []event.Gateway{{ID: "a"}, {ID: "b"}}
	markQuickest(none)
	if none[0].Quickest || none[1].Quickest {
		t.Errorf("marked %+v", none)
	}
}

// TestGatewaysLeavesOut: an entry whose address or id breaks the rules is left out with a line that
// says so, and the good entries stay.
func TestGatewaysLeavesOut(t *testing.T) {
	good, goodN := countingGateway(t)
	env, out := newTestEnv(t, "")
	env.Hub = newTestHub(t, listOf(
		entry("good", "Good", good, "online"),
		entry("plain-http", "x", "http://frankfurt.example.org", "online"),
		entry("with-path", "x", "https://frankfurt.example.org/enroll", "online"),
		entry("with-user", "x", "https://me:pw@frankfurt.example.org", "online"),
		entry("with-query", "x", "https://frankfurt.example.org?a=b", "online"),
		entry("no-address", "x", "", "online"),
		entry("good", "Twice", good, "online"),
		entry("Bad\x1b[2JId", "x", good, "online"),
		`"a string"`,
	))
	got := jsonGateways(t, env)
	if len(got.Gateways) != 1 || got.Gateways[0].Name != "Good" || len(got.LeftOut) != 8 || goodN.Load() != 1 {
		t.Fatalf("report %+v after %d requests", got, goodN.Load())
	}
	if err := Gateways(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Left out plain-http: ") || strings.Contains(out.String(), "\x1b") || strings.Contains(out.String(), "pw@") {
		t.Errorf("output:\n%q", out)
	}
}

// TestListedAddress: from a public hub, only an https origin on a public host name passes. A hub on
// this computer may list this computer too.
func TestListedAddress(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"https://frankfurt.communitytokens.org", "https://frankfurt.communitytokens.org"},
		{"https://Frankfurt.example.org/", "https://frankfurt.example.org"},
		{"https://frankfurt.example.org:8443", "https://frankfurt.example.org:8443"},
		{"http://frankfurt.example.org", ""},
		{"ftp://frankfurt.example.org", ""},
		{"frankfurt.example.org", ""},
		{"https://127.0.0.1", ""},
		{"https://127.1", ""},
		{"https://2130706433", ""},
		{"https://10.0.0.8", ""},
		{"https://[::1]", ""},
		{"https://localhost", ""},
		{"https://localhost.", ""},
		{"https://box.localhost", ""},
		{"https://printer.local", ""},
		{"https://metadata.google.internal", ""},
		{"https://router.lan", ""},
		{"https://nas.home.arpa", ""},
		{"https://a.b:65535", "https://a.b:65535"},
		{"https://a.b:65536", ""},
		{"https://a.b:99999", ""},
		{"https://a.b:0", ""},
		{"http://127.0.0.1:8080", ""},
		{"https://fr\u0430nkfurt.example.org", ""}, // a Cyrillic letter that looks like an a
		{"https://frankfurt.example.org\u202egro", ""},
		{"https://frankfurt.example.org#x", ""},
		{"https://" + strings.Repeat("a.", 200) + "example.org", ""},
	} {
		got, err := listedAddress(tc.raw, false)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("listedAddress(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
	for raw, ok := range map[string]bool{"http://127.0.0.1:18080": true, "http://localhost:18080": true,
		"https://frankfurt.example.org": true, "http://frankfurt.example.org": false, "http://127.0.0.1:99999": false} {
		if _, err := listedAddress(raw, true); (err == nil) != ok {
			t.Errorf("listedAddress(%q) from a local hub: %v", raw, err)
		}
	}
}

// TestGatewaysHostileNames: names and places print without control or direction characters, on one
// line each and at a bounded length. A status the agent does not know reads offline.
func TestGatewaysHostileNames(t *testing.T) {
	good, _ := countingGateway(t)
	env, out := newTestEnv(t, "")
	env.Hub = newTestHub(t, listOf(entry("frankfurt",
		"Frank\x1b[31mfurt\u202e\r\nenroll at evil\x07 "+strings.Repeat("n", 500), good, "on\x1bline")))
	got := jsonGateways(t, env)
	if g := got.Gateways[0]; !strings.HasPrefix(g.Name, "Frank[31mfurt enroll at evil nnn") || len([]rune(g.Name)) > 80 || g.Status != "offline" {
		t.Errorf("gateway %+v", g)
	}
	if err := Gateways(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out.String(), "\x1b\u202e\r\x07") || strings.Contains(out.String(), "\nenroll at evil") {
		t.Errorf("output %q", out)
	}
}

// TestGatewaysBadHub: a hub that redirects, answers junk or too much, or cannot be reached fails
// the command, and a redirect's target gets no request.
func TestGatewaysBadHub(t *testing.T) {
	target, targetN := countingGateway(t)
	redirect := httptest.NewServer(http.RedirectHandler(target+"/api/constellation", http.StatusFound))
	t.Cleanup(redirect.Close)
	down := httptest.NewServer(http.NotFoundHandler())
	missing := down.URL
	down.Close()
	for _, tc := range []struct{ name, hub, code, msg string }{
		{"redirect", redirect.URL, event.CodeGatewayRefused, "redirect"},
		{"junk", newTestHub(t, "<html>"), event.CodeGatewayRefused, "no list of gateways"},
		{"no list", newTestHub(t, `{}`), event.CodeGatewayRefused, "no list of gateways"},
		{"oversized", newTestHub(t, `{"pad":"`+strings.Repeat("x", maxAPIBody)+`","gateways":[]}`), event.CodeGatewayRefused, "larger than"},
		{"unreachable", missing, event.CodeGatewayUnreachable, "reaching"},
		{"http hub", "http://communitytokens.example", event.CodeUsage, "https"},
	} {
		env, _ := newTestEnv(t, "")
		env.Hub = tc.hub
		if err := Gateways(t.Context(), env); event.Code(err) != tc.code || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: %v (%s), want %s naming %q", tc.name, err, event.Code(err), tc.code, tc.msg)
		}
	}
	if targetN.Load() != 0 {
		t.Errorf("the redirect's target got %d requests", targetN.Load())
	}
}

// TestGatewaysCapped: a longer list is cut at maxGateways, and the report says how many are missing.
func TestGatewaysCapped(t *testing.T) {
	entries := make([]string, maxGateways+7)
	for i := range entries {
		entries[i] = entry(fmt.Sprintf("gw-%d", i), "G", "https://gw.example.org", "offline")
	}
	env, _ := newTestEnv(t, "")
	env.Hub = newTestHub(t, listOf(entries...))
	got := jsonGateways(t, env)
	if len(got.Gateways) != maxGateways || len(got.LeftOut) != 1 || !strings.Contains(got.LeftOut[0].Reason, "7 more") {
		t.Errorf("%d gateways, left out %+v", len(got.Gateways), got.LeftOut)
	}
}

// TestTimingFollowsNoRedirect: a gateway that answers the timing request with a redirect gets no
// time, and the address it names gets no request.
func TestTimingFollowsNoRedirect(t *testing.T) {
	target, targetN := countingGateway(t)
	redirect := httptest.NewServer(http.RedirectHandler(target, http.StatusFound))
	t.Cleanup(redirect.Close)
	env, _ := newTestEnv(t, "")
	env.Hub = newTestHub(t, listOf(entry("frankfurt", "F", redirect.URL, "online")))
	if g := jsonGateways(t, env).Gateways[0]; g.RoundTripMS != nil || g.Quickest || targetN.Load() != 0 {
		t.Errorf("gateway %+v; the target got %d requests", g, targetN.Load())
	}
}

// TestEnrollOnGateway: enroll --gateway says the gateway's id, name and address before it redeems the
// code, redeems it there alone, and saves that server. The other gateway sees no code. The address
// has a line of its own, so a name that holds another address does not pass for it.
func TestEnrollOnGateway(t *testing.T) {
	eng, home, away := newStubEngine(t), newTestGateway(t), newTestGateway(t)
	env, out := newTestEnv(t, eng.srv.URL)
	env.Hub = newTestHub(t, listOf(entry("self", "Vancouver Community Gateway", home.srv.URL, "online"),
		entry("frankfurt", "Frankfurt\x1b at https://elsewhere.example.org", away.srv.URL, "online")))
	env.Gateway = "frankfurt"
	var saidAtRedeem string
	away.mu.Lock()
	away.atRedeem = func() { saidAtRedeem = out.String() }
	away.mu.Unlock()
	s := away.start(t, "sevslaptop")
	errc := enrollAsync(env, s.Code, "", "qwen4:35b-a3b")
	away.confirmFromOutput(t, out, s)
	if err := wait(t, errc); err != nil {
		t.Fatalf("enroll: %v\n%s", err, out)
	}
	away.mu.Lock()
	said := saidAtRedeem
	away.mu.Unlock()
	if want := "Enrolling on frankfurt (Frankfurt at https://elsewhere.example.org)\nIts address: " + away.srv.URL + "\n"; !strings.Contains(said, want) {
		t.Errorf("when the code arrived the agent had printed:\n%s\nwant in it:\n%s", said, want)
	}
	if cfg := loadTestConfig(t, env); cfg.Server != away.srv.URL {
		t.Errorf("saved server %s, want %s", cfg.Server, away.srv.URL)
	}
	home.mu.Lock()
	defer home.mu.Unlock()
	if len(home.redeems) != 0 || home.polls.Load() != 0 {
		t.Errorf("the other gateway got %d redeems and %d polls", len(home.redeems), home.polls.Load())
	}
}

// TestEnrollOnGatewayRefused: an id the list lacks, one that is offline or left out, a malformed id
// and both ways to name a server stop enroll before any gateway gets the code.
func TestEnrollOnGatewayRefused(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	hub := newTestHub(t, listOf(entry("frankfurt", "Frankfurt", gw.srv.URL, "offline"), entry("evil", "E", "http://evil.example.org", "online")))
	for _, tc := range []struct{ id, server, code, msg string }{
		{"singapore", "", event.CodeUsage, "lists no gateway singapore"},
		{"frankfurt", "", event.CodeGatewayUnreachable, "offline"},
		{"evil", "", event.CodeGatewayRefused, "https"},
		{"https://evil.example.org", "", event.CodeUsage, "ct-agent gateways"},
		{"frankfurt", gw.srv.URL, event.CodeUsage, "--server"},
	} {
		env, _ := newTestEnv(t, eng.srv.URL)
		env.Hub, env.Gateway = hub, tc.id
		if err := Enroll(context.Background(), env, "CODE", tc.server, "qwen4:35b-a3b"); event.Code(err) != tc.code || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: %v (%s), want %s naming %q", tc.id, err, event.Code(err), tc.code, tc.msg)
		}
	}
	gw.mu.Lock()
	defer gw.mu.Unlock()
	if len(gw.redeems) != 0 {
		t.Errorf("a refused enroll redeemed the code %d times", len(gw.redeems))
	}
}

// TestEnrollFollowsNoRedirect: when a gateway answers the redeem with a redirect, enroll ends and
// the address it names gets no request.
func TestEnrollFollowsNoRedirect(t *testing.T) {
	eng := newStubEngine(t)
	target, targetN := countingGateway(t)
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		redirect := httptest.NewServer(http.RedirectHandler(target+"/api/enroll/redeem", status))
		env, _ := newTestEnv(t, eng.srv.URL)
		env.Hub, env.Gateway = newTestHub(t, listOf(entry("frankfurt", "F", redirect.URL, "online"))), "frankfurt"
		err := Enroll(context.Background(), env, "CODE", "", "qwen4:35b-a3b")
		redirect.Close()
		if event.Code(err) != event.CodeGatewayRefused || targetN.Load() != 0 {
			t.Errorf("%d: %v; the target got %d requests", status, err, targetN.Load())
		}
	}
}

// TestTokenStaysWithItsServer: enrolling on another gateway sends neither the token saved for the
// first one nor the token a supervisor holds for it, and says that the saved box is replaced.
func TestTokenStaysWithItsServer(t *testing.T) {
	eng, home, away := newStubEngine(t), newTestGateway(t), newTestGateway(t)
	hub := newTestHub(t, listOf(entry("frankfurt", "Frankfurt", away.srv.URL, "online")))
	for _, supervised := range []bool{false, true} {
		env, out := newTestEnv(t, eng.srv.URL)
		env.Hub, env.Gateway = hub, "frankfurt"
		if supervised {
			saveSupervisedConfig(t, env, home.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
			env.Token = "ctt_home"
		} else {
			saveTestConfig(t, env, home.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
		}
		s := away.start(t, fmt.Sprintf("box-%v", supervised))
		errc := enrollAsync(env, s.Code, "", "qwen4:35b-a3b")
		away.confirmFromOutput(t, out, s)
		if err := wait(t, errc); err != nil {
			t.Fatalf("enroll: %v\n%s", err, out)
		}
		if got := away.lastRedeem(t)["box_token"]; got != nil {
			t.Errorf("supervised %v: the new gateway got box_token %s", supervised, got)
		}
		if !strings.Contains(out.String(), "sevslaptop on "+home.srv.URL) || !strings.Contains(out.String(), "--config") {
			t.Errorf("supervised %v: the output names no replaced box:\n%s", supervised, out)
		}
	}
}

// TestRunFollowsNoRedirect: a gateway that answers the agent's connection with a redirect is asked
// again later, and the address it names sees neither a connection nor the box token.
func TestRunFollowsNoRedirect(t *testing.T) {
	eng, other := newStubEngine(t), newFakeGateway(t)
	var asked atomic.Int32
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Redirect(w, r, other.srv.URL+"/agent/connect", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)
	env, out := newTestEnv(t, eng.srv.URL)
	saveTestConfig(t, env, redirect.URL, eng.srv.URL, "qwen4:35b-a3b")
	env.Sleep = func(ctx context.Context, _ time.Duration) error { return sleep(ctx, time.Millisecond) }
	stop := startRun(t, env)
	waitFor(t, "a second try or a connection elsewhere", func() bool { return asked.Load() >= 2 || other.dials.Load() > 0 })
	_ = stop()
	if n := other.dials.Load(); n != 0 {
		t.Errorf("the redirect's target got %d connections", n)
	}
	if !strings.Contains(out.String(), "307") {
		t.Errorf("output:\n%s", out)
	}
}

// TestReadsTheGatewaysOwnList: the agent reads the list as the gateway itself writes it. It sends
// no timing request here, since the entry names the public site.
func TestReadsTheGatewaysOwnList(t *testing.T) {
	gw := newTestGateway(t)
	env, _ := newTestEnv(t, "")
	env.Hub = gw.srv.URL
	env, err := env.withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	g, err := env.chosenGateway(t.Context(), "self")
	if err != nil {
		t.Fatal(err)
	}
	if g.Name != "Vancouver Community Gateway" || g.URL != DefaultServer || g.OnlineBoxes == nil || g.TotalBoxes == nil || !g.OpenToMembers {
		t.Errorf("gateway %+v", g)
	}
}
