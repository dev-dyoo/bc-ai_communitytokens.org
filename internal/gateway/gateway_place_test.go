package gateway

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// deg is a coordinate as a heartbeat carries it: a pointer, so a missing one differs from 0.
func deg(v float64) *float64 { return &v }

// TestAdminGatewayPlace: admin gateway-place "PLACE" LAT LON stores the gateway's declared place and
// the hub's own entry carries it within 2 seconds; a place out of range, not a number or without a
// text is refused with a message and leaves the setting as it was; --clear removes it.
func TestAdminGatewayPlace(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	if !strings.Contains(AdminUsage, "\n  gateway-place \"PLACE\" LAT LON") || !strings.Contains(AdminUsage, "gateway-place --clear") {
		t.Errorf("the usage lacks gateway-place:\n%s", AdminUsage)
	}
	self := func() string {
		t.Helper()
		var v struct {
			Gateways []map[string]any `json:"gateways"`
		}
		e.do("GET", "/api/constellation", nil).want(t, 200).decode(t, &v)
		g := v.Gateways[0]
		return fmt.Sprint(g["location"], " ", g["lat"], " ", g["lon"])
	}
	if got := self(); got != "<nil> <nil> <nil>" {
		t.Fatalf("with no place set the hub's entry gives %q, want no place at all", got)
	}
	if out := e.mustAdmin("gateway-place", "Vancouver, BC", "49.28", "-123.12"); out != "gateway place set to Vancouver, BC (49.28, -123.12)\n" {
		t.Errorf("gateway-place printed %q", out)
	}
	fc.Advance(2 * time.Second)
	const kept = "Vancouver, BC 49.28 -123.12"
	if got := self(); got != kept {
		t.Errorf("the hub's entry gives %q, want %q", got, kept)
	}
	for _, bad := range [][]string{
		{}, {"Vancouver"}, {"Vancouver", "49.28"}, {"Vancouver", "49.28", "-123.12", "x"},
		{"Vancouver", "90.01", "0"}, {"Vancouver", "-90.01", "0"}, {"Vancouver", "0", "180.01"}, {"Vancouver", "0", "-180.01"},
		{"Vancouver", "north", "0"}, {"Vancouver", "NaN", "0"}, {"Vancouver", "0", "Inf"}, {"Vancouver", "1e999", "0"},
		{"", "49.28", "-123.12"}, {"  ", "49.28", "-123.12"}, {"a\nb", "49.28", "-123.12"}, {strings.Repeat("a", 65), "49.28", "-123.12"},
	} {
		out, err := e.admin(append([]string{"gateway-place"}, bad...)...)
		if err == nil || out != "" || !strings.Contains(err.Error(), "gateway-place") {
			t.Errorf("gateway-place %q: %v, printed %q; want a refusal", bad, err, out)
		}
	}
	fc.Advance(2 * time.Second)
	if got := self(); got != kept {
		t.Errorf("a refused gateway-place changed the hub's entry to %q", got)
	}
	// 0, 0 is a place, and so is each end of the range.
	for _, c := range [][3]string{{"Null Island", "0", "0"}, {"A", "90", "180"}, {"B", "-90", "-180"}} {
		e.mustAdmin("gateway-place", c[0], c[1], c[2])
		fc.Advance(2 * time.Second)
		if got, want := self(), strings.Join(c[:], " "); got != want {
			t.Errorf("the hub's entry gives %q, want %q", got, want)
		}
	}
	if out := e.mustAdmin("gateway-place", "--clear"); out != "gateway place setting cleared\n" {
		t.Errorf("--clear printed %q", out)
	}
	fc.Advance(2 * time.Second)
	if got := self(); got != "<nil> <nil> <nil>" {
		t.Errorf("after --clear the hub's entry gives %q", got)
	}
	// A stored value the checks refuse counts as unset.
	for _, bad := range []string{`{"place":"X","lat":91,"lon":0}`, `{"place":"","lat":1,"lon":1}`, `{"place":"X","lat":1}`, `junk`} {
		if err := e.st.SetSetting(t.Context(), settingGatewayPlace, bad); err != nil {
			t.Fatal(err)
		}
		fc.Advance(2 * time.Second)
		if got := self(); got != "<nil> <nil> <nil>" {
			t.Errorf("a stored %s gives %q", bad, got)
		}
	}
}

// placePeer is a gateway enrolled at e's hub that a test sends heartbeats for.
type placePeer struct {
	e     *gwEnv
	id    string
	token string
	priv  ed25519.PrivateKey
}

func enrollPlacePeer(t *testing.T, e *gwEnv, id, publicURL string) placePeer {
	t.Helper()
	_, priv, pub := genConstellationKey(t)
	body, _ := json.Marshal(ConstellationEnrollReq{Invite: adminOut(t, e, "gateway-invite", id, "--id", id, "--url", publicURL), ID: id, Name: id,
		PublicURL: publicURL, PublicKey: pub, OptInDashboard: true})
	var out ConstellationEnrollResp
	p := placePeer{e: e, id: id, priv: priv}
	p.post(t, "/api/constellation/enroll", string(body)).want(t, http.StatusCreated).decode(t, &out)
	p.token = out.Token
	return p
}

func (p placePeer) post(t *testing.T, path, body string) apiResp {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, bytes.NewBufferString(body))
	r.Host = "gateway.communitytokens.org"
	r.Header.Set("Content-Type", "application/json")
	if p.token != "" {
		r.Header.Set("Authorization", "Bearer "+p.token)
	}
	return p.e.serve(r)
}

// beat signs payload as the peer's beacon does and sends it.
func (p placePeer) beat(t *testing.T, payload string) apiResp {
	t.Helper()
	wire, _ := json.Marshal(ConstellationHeartbeatReq{Payload: payload, Signature: SignConstellationPayload(p.priv, []byte(payload))})
	return p.post(t, "/api/constellation/heartbeat", string(wire))
}

// TestHeartbeatPlace: a signed heartbeat may carry lat and lon, which the public entry then gives. An
// older beacon sends neither and its entry has neither. One without the other, or either out of
// range, is refused and the entry keeps the last good heartbeat's.
func TestHeartbeatPlace(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	p := enrollPlacePeer(t, e, "frankfurt", "https://frankfurt.example.org")
	payload := func(extra string) string {
		return fmt.Sprintf(`{"gateway_id":"frankfurt","name":"Frankfurt","public_url":"https://frankfurt.example.org","location":"Frankfurt","opt_in_dashboard":true,"timestamp":%d%s}`,
			fc.Now().Unix(), extra)
	}
	entry := func() string {
		t.Helper()
		var v struct {
			Gateways []map[string]any `json:"gateways"`
		}
		e.do("GET", "/api/constellation", nil).want(t, 200).decode(t, &v)
		return fmt.Sprint(v.Gateways[1]["lat"], " ", v.Gateways[1]["lon"])
	}
	p.beat(t, payload("")).want(t, 200)
	if got := entry(); got != "<nil> <nil>" {
		t.Errorf("an older beacon's entry gives %q", got)
	}
	p.beat(t, payload(`,"lat":0,"lon":0`)).want(t, 200)
	if got := entry(); got != "0 0" {
		t.Errorf("0, 0 gives %q", got)
	}
	p.beat(t, payload(`,"lat":50.11,"lon":8.68`)).want(t, 200)
	for _, bad := range []string{`,"lat":90.01,"lon":0`, `,"lat":-91,"lon":0`, `,"lat":0,"lon":180.5`, `,"lat":0,"lon":-181`, `,"lat":50.11`, `,"lon":8.68`,
		`,"lat":"50.11","lon":"8.68"`, `,"lat":1e999,"lon":0`} {
		p.beat(t, payload(bad)).wantError(t, 400, "")
	}
	if got := entry(); got != "50.11 8.68" {
		t.Errorf("after refused heartbeats the entry gives %q, want the last good one's", got)
	}
	// A stored heartbeat from before the check gives no place when it is out of range.
	if err := e.st.UpdateConstellationHeartbeat(t.Context(), "frankfurt", "Frankfurt", "https://frankfurt.example.org", "", true, true,
		`{"lat":200,"lon":8.68}`, "sig", fc.Now()); err != nil {
		t.Fatal(err)
	}
	if got := entry(); got != "<nil> <nil>" {
		t.Errorf("a stored place out of range gives %q", got)
	}
}

// TestBeaconPlace: the beacon puts its config's lat and lon in the payload it signs, leaves them out
// when the config has none (what an older hub and an older beacon exchange), and sends no heartbeat
// for a place out of range.
func TestBeaconPlace(t *testing.T) {
	fc := newFakeClock()
	hub, local := newGatewayEnv(t, fc), newGatewayEnv(t, fc)
	enroll := func(id string, lat, lon *float64) (BeaconConfig, error) {
		origin := "https://" + id + ".example.org"
		return EnrollBeacon(t.Context(), BeaconEnrollOptions{HubURL: hub.srv.URL, LocalURL: local.srv.URL,
			Invite: adminOut(t, hub, "gateway-invite", id, "--id", id, "--url", origin), ID: id, Name: id, PublicURL: origin,
			Lat: lat, Lon: lon, OptInDashboard: true, Client: hub.srv.Client()})
	}
	for _, bad := range [][2]*float64{{deg(91), deg(0)}, {deg(0), deg(-181)}, {deg(1), nil}, {nil, deg(1)}} {
		if _, err := enroll("bad", bad[0], bad[1]); err == nil || !strings.Contains(err.Error(), "lat") {
			t.Errorf("enroll with a bad place: %v", err)
		}
	}
	cfg, err := enroll("singapore", deg(1.35), deg(103.82))
	if err != nil {
		t.Fatal(err)
	}
	hb, err := PushBeaconHeartbeat(t.Context(), cfg, hub.srv.Client(), fc.Now)
	if err != nil {
		t.Fatal(err)
	}
	if hb.Lat == nil || hb.Lon == nil || *hb.Lat != 1.35 || *hb.Lon != 103.82 {
		t.Errorf("the heartbeat carries %v, %v", hb.Lat, hb.Lon)
	}
	cfg.Lat = deg(-90.5)
	if _, err := PushBeaconHeartbeat(t.Context(), cfg, hub.srv.Client(), fc.Now); err == nil || !strings.Contains(err.Error(), "lat") {
		t.Errorf("a config edited out of range: %v", err)
	}
	cfg.Lat, cfg.Lon = nil, nil
	hb, err = PushBeaconHeartbeat(t.Context(), cfg, hub.srv.Client(), fc.Now)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(hb); strings.Contains(string(b), `"lat"`) || strings.Contains(string(b), `"lon"`) {
		t.Errorf("a beacon with no place sends %s", b)
	}
	path := filepath.Join(t.TempDir(), "beacon.json")
	if err := SaveBeaconConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	if saved, err := LoadBeaconConfig(path); err != nil || saved.Lat != nil || saved.Lon != nil {
		t.Errorf("a config with no place comes back with %v, %v (%v)", saved.Lat, saved.Lon, err)
	}
}

// TestBoxesOpenRead: any site's page may read the public box list, with no credentials; every other
// API route keeps refusing other origins, and no preflight is granted.
func TestBoxesOpenRead(t *testing.T) {
	e := newGatewayEnv(t, nil)
	h := e.do("GET", "/api/boxes", nil).want(t, 200).hdr
	if h.Get("Access-Control-Allow-Origin") != "*" || h.Get("Access-Control-Allow-Credentials") != "" {
		t.Errorf("/api/boxes: Allow-Origin %q, Allow-Credentials %q", h.Get("Access-Control-Allow-Origin"), h.Get("Access-Control-Allow-Credentials"))
	}
	for _, path := range []string{"/api/boxes/nobody", "/api/stats", "/api/ledger", "/api/constellation", "/api/site", "/api/vouches/mine"} {
		if got := e.do("GET", path, nil).hdr.Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s: Allow-Origin %q", path, got)
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, "/api/boxes", nil)
	r.Host = "communitytokens.org"
	if h := e.serve(r).hdr; h.Get("Access-Control-Allow-Methods") != "" || h.Get("Access-Control-Allow-Headers") != "" {
		t.Errorf("a preflight is granted: %v", h)
	}
}

// TestDashboardPolicy: the dashboard's connect-src names the origin of each enabled, opted-in peer,
// the first 20 by id, and drops one that is disabled or opts out; every other page keeps its policy.
func TestDashboardPolicy(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	policy := func(path string) string {
		t.Helper()
		fc.Advance(2 * time.Second)
		return e.do("GET", path, nil).hdr.Get("Content-Security-Policy")
	}
	base := policy("/badges") // the landing page and the showcase add one frame (TestLiveAppFrame)
	const own = "connect-src 'self' https://*.communitytokens.org"
	if !strings.Contains(base, own+";") {
		t.Fatalf("the site's policy is %q", base)
	}
	with := func(origins ...string) string {
		return strings.Replace(base, own, strings.Join(append([]string{own}, origins...), " "), 1)
	}
	check := func(what string, origins ...string) {
		t.Helper()
		if got, want := policy("/dashboard"), with(origins...); got != want {
			t.Errorf("%s: the dashboard's policy is\n%s\nwant\n%s", what, got, want)
		}
		for _, path := range []string{"/badges", "/leaderboard", "/api/boxes"} {
			if got := policy(path); got != base {
				t.Errorf("%s: %s has the policy %q", what, path, got)
			}
		}
	}
	check("no peer")
	first := enrollPlacePeer(t, e, "peer-00", "https://peer-00.example.org:8443/")
	check("one peer", "https://peer-00.example.org:8443")
	e.mustAdmin("disable-gateway", "peer-00")
	check("a disabled peer")
	e.mustAdmin("enable-gateway", "peer-00")
	first.post(t, "/api/constellation/leave", `{}`).want(t, 200)
	check("an opted-out peer")
	var twenty []string
	for i := 1; i <= 21; i++ {
		id := fmt.Sprintf("peer-%02d", i)
		enrollPlacePeer(t, e, id, "https://"+id+".example.org")
		if i <= 20 {
			twenty = append(twenty, "https://"+id+".example.org")
		}
	}
	check("21 peers", twenty...)

	// A stored address the checks refuse stays out of the policy, and the rest keep their places.
	if err := e.st.SetConstellationURL(t.Context(), "peer-01", "https://peer;x.example.org"); err != nil {
		t.Fatal(err)
	}
	check("a stored address that is refused", append(twenty[1:], "https://peer-21.example.org")...)
}

// TestDashboardReadsTheApprovedAddress: the address the page may read a peer's boxes from is the one
// the hub's steward approved, and the one the list gives the page. A heartbeat that names another is
// refused and changes neither, and after gateway-url both are the new address alone.
func TestDashboardReadsTheApprovedAddress(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	p := enrollPlacePeer(t, e, "frankfurt", "https://frankfurt.example.org")
	beat := func(origin string) apiResp {
		t.Helper()
		return p.beat(t, fmt.Sprintf(`{"gateway_id":"frankfurt","name":"Frankfurt","public_url":%q,"opt_in_dashboard":true,"timestamp":%d}`, origin, fc.Now().Unix()))
	}
	check := func(what, want string) {
		t.Helper()
		fc.Advance(2 * time.Second)
		var v ConstellationView
		e.do("GET", "/api/constellation", nil).want(t, 200).decode(t, &v)
		_, policy, _ := strings.Cut(e.do("GET", "/dashboard", nil).hdr.Get("Content-Security-Policy"), "connect-src ")
		policy, _, _ = strings.Cut(policy, ";")
		if v.Gateways[1].PublicURL != want || policy != "'self' https://*.communitytokens.org "+want {
			t.Errorf("%s: the list gives %s and the page may read %s, want %s", what, v.Gateways[1].PublicURL, policy, want)
		}
	}
	beat("https://frankfurt.example.org").want(t, 200)
	check("the address the invite was made for", "https://frankfurt.example.org")
	beat("https://elsewhere.example.org").wantError(t, http.StatusForbidden, "gateway-url")
	check("after a heartbeat that names another", "https://frankfurt.example.org")
	e.mustAdmin("gateway-url", "frankfurt", "https://new.example.org")
	check("after the steward's move", "https://new.example.org")
	beat("https://frankfurt.example.org").wantError(t, http.StatusForbidden, "gateway-url")
	check("after a heartbeat from the old address", "https://new.example.org")
	beat("https://new.example.org").want(t, 200)
	check("after one from the new address", "https://new.example.org")
}

// TestConstellationURLHost: a public address is a plain host name: letters, digits, hyphens and dots.
func TestConstellationURLHost(t *testing.T) {
	for _, c := range [][2]string{
		{"https://frankfurt.communitytokens.org", "https://frankfurt.communitytokens.org"},
		{"https://Fraser.Example.org/", "https://fraser.example.org"},
		{"https://xn--mnchen-3ya.example.org:443", "https://xn--mnchen-3ya.example.org"},
		{"https://a.example.org:8443", "https://a.example.org:8443"},
	} {
		if got, err := validConstellationURL(c[0], false); err != nil || got != c[1] {
			t.Errorf("%s: %q, %v", c[0], got, err)
		}
	}
	for _, raw := range []string{"https://*.example.org", "https://a;b.example.org", "https://a,b.example.org", "https://a'b.example.org", "https://a b.example.org",
		"https://a_b.example.org", "https://-a.example.org", "https://a..example.org", "https://.example.org", "https://example.org.", "https://münchen.example.org",
		"https://a.example.org:0", "https://a.example.org:65536", "https://a.example.org:", "https://" + strings.Repeat("a", 64) + ".example.org"} {
		if got, err := validConstellationURL(raw, false); err == nil {
			t.Errorf("%s is taken as %q", raw, got)
		}
	}
	for raw, want := range map[string]string{"http://127.0.0.1:8080": "http://127.0.0.1:8080", "http://[::1]:8080": "http://[::1]:8080", "http://[::1]": "http://[::1]",
		"http://frankfurt.localhost:8080": "http://frankfurt.localhost:8080"} {
		if got, err := validConstellationURL(raw, true); err != nil || got != want {
			t.Errorf("a local hub, %s: %q, %v", raw, got, err)
		}
	}
}
