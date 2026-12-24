package gateway

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// constellationPost sends one POST to the hub's gateway host, as a beacon does.
func constellationPost(t *testing.T, e *gwEnv, path string, body any, token string) apiResp {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, bytes.NewReader(b))
	r.Host = "gateway.communitytokens.org"
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return e.serve(r)
}

// adminOut runs an admin command and returns what it printed, without the last newline.
func adminOut(t *testing.T, e *gwEnv, args ...string) string {
	t.Helper()
	return strings.TrimSpace(e.mustAdmin(args...))
}

// enrollGateway redeems invite for the gateway id at publicURL and returns the hub's answer.
func enrollGateway(t *testing.T, e *gwEnv, invite, id, publicURL, pubKey string) apiResp {
	t.Helper()
	return constellationPost(t, e, "/api/constellation/enroll", ConstellationEnrollReq{Invite: invite, ID: id, Name: "Frankfurt",
		PublicURL: publicURL, Location: "Frankfurt", PublicKey: pubKey, OptInDashboard: true}, "")
}

func signedHeartbeat(priv ed25519.PrivateKey, hb ConstellationHeartbeat) ConstellationHeartbeatReq {
	raw, _ := json.Marshal(hb)
	return ConstellationHeartbeatReq{Payload: string(raw), Signature: SignConstellationPayload(priv, raw)}
}

// TestGatewayInviteURL: gateway-invite --id --url ties the invite to one origin. Enrolling another host,
// port or scheme is refused and leaves the invite unused; the approved origin, however it is
// spelled, enrolls. An invite made with --untied takes the address it is used with.
func TestGatewayInviteURL(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock())
	_, _, pub := genConstellationKey(t)
	invite := adminOut(t, e, "gateway-invite", "Frankfurt steward", "--id", "frankfurt", "--url", "https://Frankfurt.example.org:443/")
	if !strings.HasPrefix(invite, prefixGatewayInvite) || strings.ContainsAny(invite, " \n") {
		t.Fatalf("gateway-invite printed %q, want the invite alone", invite)
	}
	for _, other := range []string{"https://fraser.example.org", "https://frankfurt.example.org.evil.example", "https://frankfurt.example.org:8443"} {
		enrollGateway(t, e, invite, "frankfurt", other, pub).wantError(t, http.StatusForbidden, "another address")
	}
	enrollGateway(t, e, invite, "frankfurt", "http://frankfurt.example.org", pub).wantError(t, http.StatusBadRequest, "https://")
	enrollGateway(t, e, invite, "frankfurt", "https://frankfurt.example.org/", pub).want(t, http.StatusCreated)

	open := adminOut(t, e, "gateway-invite", "Fraser steward", "--untied")
	enrollGateway(t, e, open, "fraser", "https://fraser.example.org", pub).want(t, http.StatusCreated)

	invites, err := e.st.ListGatewayInvites(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, inv := range invites {
		want := map[string]string{"Frankfurt steward": "https://frankfurt.example.org", "Fraser steward": ""}
		if u, ok := want[inv.Note]; !ok || inv.PublicURL != u {
			t.Errorf("invite %q is for %q", inv.Note, inv.PublicURL)
		}
	}
}

// TestGatewayInviteURLRefused: --url takes one bare https origin, and the note is still needed.
func TestGatewayInviteURLRefused(t *testing.T) {
	e := newGatewayEnv(t, nil)
	for _, args := range [][]string{
		{"gateway-invite", "--id", "frankfurt", "--url", "https://frankfurt.example.org"},
		{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--url"},
		{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", ""},
		{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", "http://frankfurt.example.org"},
		{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", "https://frankfurt.example.org/enroll"},
		{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", "https://me@frankfurt.example.org"},
		{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", "https://127.0.0.1"},
		{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--url", "https://a.example.org", "--url", "https://b.example.org"},
		{"gateway-invite", "Frankfurt", "--id", "frankfurt", "--uri", "https://a.example.org"},
	} {
		var out bytes.Buffer
		if err := runAdmin(t.Context(), e.st, args, &out, time.Now); err == nil || out.Len() > 0 {
			t.Errorf("%q: err %v, printed %q", args, err, out.String())
		}
	}
	if invites, err := e.st.ListGatewayInvites(t.Context()); err != nil || len(invites) != 0 {
		t.Errorf("refused commands left %d invites, err %v", len(invites), err)
	}
}

// TestHeartbeatKeepsTheAddress: a heartbeat that names another address is refused and changes
// nothing, whichever invite the gateway came in with. A steward moves the gateway with gateway-url,
// and from then on the old address is the refused one.
func TestHeartbeatKeepsTheAddress(t *testing.T) {
	for _, tied := range []bool{true, false} {
		fc := newFakeClock()
		e := newGatewayEnv(t, fc)
		_, priv, pub := genConstellationKey(t)
		id, args := "fraser", []string{"gateway-invite", "Frankfurt", "--untied"}
		if tied {
			id, args = "frankfurt", []string{"gateway-invite", "Frankfurt", "--id=frankfurt", "--url=https://frankfurt.example.org"}
		}
		var enrolled ConstellationEnrollResp
		enrollGateway(t, e, adminOut(t, e, args...), id, "https://frankfurt.example.org", pub).want(t, http.StatusCreated).decode(t, &enrolled)
		beat := func(url, name string) apiResp {
			return constellationPost(t, e, "/api/constellation/heartbeat", signedHeartbeat(priv, ConstellationHeartbeat{GatewayID: id,
				Name: name, PublicURL: url, OptInDashboard: true, OnlineBoxes: 2, TotalBoxes: 2, Timestamp: fc.Now().Unix()}), enrolled.Token)
		}
		listed := func() ConstellationGatewayView {
			var v ConstellationView
			e.do("GET", "/api/constellation", nil).want(t, 200).decode(t, &v)
			if len(v.Gateways) != 2 {
				t.Fatalf("listed %+v", v.Gateways)
			}
			return v.Gateways[1]
		}
		beat("https://frankfurt.example.org:443/", "Frankfurt").want(t, http.StatusOK)
		before := listed()
		fc.Advance(time.Minute)
		for _, other := range []string{"https://elsewhere.example.org", "https://frankfurt.example.org:8443"} {
			beat(other, "Renamed").wantError(t, http.StatusForbidden, "gateway-url")
		}
		if after := listed(); after.PublicURL != before.PublicURL || after.Name != before.Name || after.LastHeartbeat != before.LastHeartbeat {
			t.Fatalf("a refused heartbeat changed the gateway from %+v to %+v", before, after)
		}
		beat("", "Frankfurt").want(t, http.StatusOK) // a heartbeat that names none keeps the approved one

		if got := adminOut(t, e, "gateway-url", id, "https://new.example.org/"); !strings.Contains(got, "https://new.example.org") {
			t.Errorf("gateway-url printed %q", got)
		}
		if v := listed(); v.PublicURL != "https://new.example.org" {
			t.Fatalf("after gateway-url the hub lists %s", v.PublicURL)
		}
		beat("https://frankfurt.example.org", "Frankfurt").wantError(t, http.StatusForbidden, "gateway-url")
		beat("https://new.example.org", "Frankfurt").want(t, http.StatusOK)
	}
}

// TestGatewayURLRefused: gateway-url takes an enrolled id and one bare https origin.
func TestGatewayURLRefused(t *testing.T) {
	e := newGatewayEnv(t, nil)
	_, _, pub := genConstellationKey(t)
	enrollGateway(t, e, adminOut(t, e, "gateway-invite", "F", "--id", "frankfurt", "--url", "https://frankfurt.example.org"), "frankfurt", "https://frankfurt.example.org", pub).want(t, http.StatusCreated)
	for _, args := range [][]string{{"frankfurt"}, {"missing", "https://a.example.org"}, {"frankfurt", "http://a.example.org"},
		{"frankfurt", "https://a.example.org/x"}, {"frankfurt", "https://localhost"}} {
		if err := runAdmin(t.Context(), e.st, append([]string{"gateway-url"}, args...), &bytes.Buffer{}, time.Now); err == nil {
			t.Errorf("gateway-url %q was accepted", args)
		}
	}
	if gw, err := e.st.GetConstellationGateway(t.Context(), "frankfurt"); err != nil || gw.PublicURL != "https://frankfurt.example.org" {
		t.Errorf("gateway %+v, err %v", gw, err)
	}
}

// TestAdminHTTPAddressOnALocalHub: a hub served over http, as local runs are, takes http addresses
// from its steward. The admin command knows it from the origin serve recorded.
func TestAdminHTTPAddressOnALocalHub(t *testing.T) {
	e := newGatewayEnv(t, nil, func(g *Gateway) {
		if err := g.SetOrigin("http://communitytokens.org:8080"); err != nil {
			t.Fatal(err)
		}
	})
	if err := e.gw.RecordSite(t.Context()); err != nil {
		t.Fatal(err)
	}
	adminOut(t, e, "gateway-invite", "local", "--id", "local", "--url", "http://127.0.0.1:18080")
}

// TestInviteNamesItsGateway: the note printed beside a new invite names the gateway and its address,
// which serve records. Before serve recorded one, it says so and guesses none.
func TestInviteNamesItsGateway(t *testing.T) {
	e := newGatewayEnv(t, nil)
	if err := e.st.SetSetting(t.Context(), settingGatewayName, "Frankfurt Community Gateway"); err != nil {
		t.Fatal(err)
	}
	note, err := InviteNote(t.Context(), e.st)
	if err != nil || !strings.Contains(note, "Frankfurt Community Gateway") || strings.Contains(note, "https://") {
		t.Errorf("before serve recorded its address: %q, %v", note, err)
	}
	if err := e.gw.RecordSite(t.Context()); err != nil {
		t.Fatal(err)
	}
	note, err = InviteNote(t.Context(), e.st)
	if err != nil || !strings.Contains(note, "Frankfurt Community Gateway") || !strings.Contains(note, "https://communitytokens.org") {
		t.Errorf("note %q, %v", note, err)
	}
}

// TestInviteWorksOnOneGateway: an invite works on the gateway that made it and nowhere else. The
// other gateway names itself and says to check who sent the invite, in the same words it has for a
// mistyped one, and its refusal leaves the invite good at home.
func TestInviteWorksOnOneGateway(t *testing.T) {
	home, other := newGatewayEnv(t, nil), newGatewayEnv(t, nil)
	if err := other.st.SetSetting(t.Context(), settingGatewayName, "Frankfurt Community Gateway"); err != nil {
		t.Fatal(err)
	}
	invite := home.invite()
	start := func(e *gwEnv, inv string) apiResp {
		return e.do("POST", "/api/enroll/start", map[string]string{"invite": inv, "box": "sevslaptop"})
	}
	away := start(other, invite)
	away.wantError(t, http.StatusForbidden, "Frankfurt Community Gateway")
	away.wantError(t, http.StatusForbidden, "which gateway sent")
	if typo := start(other, prefixInvite+"mistyped"); typo.status != away.status || !bytes.Equal(typo.body, away.body) {
		t.Errorf("a mistyped invite gets %d %s, another gateway's gets %d %s", typo.status, typo.body, away.status, away.body)
	}
	start(home, invite).want(t, http.StatusOK)
}
