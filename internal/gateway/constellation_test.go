package gateway

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

func genConstellationKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv, base64.RawURLEncoding.EncodeToString(pub)
}

func TestConstellationEnrollHeartbeatLeaveAndDirectory(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)

	// Connect one local box so the hub's self entry reports real live capacity.
	card := testCard("hub-mac")
	card.Capabilities = []string{proto.CapChat, proto.CapImages}
	card.Models = []proto.Model{{Name: "qwen4:35b-a3b"}, {Name: "flux-schnell"}}
	sev := e.enroll("sev", card, "Sev Hub Box")
	e.connectCard("sev", sev.token, true, &card)

	// 1. Admin issues a one-time gateway invite.
	var out bytes.Buffer
	if err := runAdmin(t.Context(), e.st, []string{"gateway-invite", "Fraser Valley Steward", "--untied"}, &out, fc.Now); err != nil {
		t.Fatalf("gateway-invite: %v", err)
	}
	invite := strings.TrimSpace(out.String())
	if !strings.HasPrefix(invite, prefixGatewayInvite) {
		t.Fatalf("invite = %q, want %s prefix", invite, prefixGatewayInvite)
	}

	_, priv, pubB64 := genConstellationKey(t)

	// 2. Bad invite, bad URL (http on https hub, bare IP), and reserved id are rejected on gateway.communitytokens.org.
	postGW := func(path, body, token string) apiResp {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		r.Host = "gateway.communitytokens.org"
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		return e.serve(r)
	}

	postGW("/api/constellation/enroll", `{"invite":"ctgi_wrong","id":"fraser-valley","name":"Fraser Valley","public_url":"https://fraser.example.org","public_key":"`+pubB64+`","opt_in_dashboard":true}`, "").
		wantError(t, http.StatusUnauthorized, "unknown gateway invite")
	postGW("/api/constellation/enroll", `{"invite":"`+invite+`","id":"fraser-valley","name":"Fraser Valley","public_url":"http://fraser.example.org","public_key":"`+pubB64+`","opt_in_dashboard":true}`, "").
		wantError(t, http.StatusBadRequest, "https://")
	postGW("/api/constellation/enroll", `{"invite":"`+invite+`","id":"fraser-valley","name":"Fraser Valley","public_url":"https://127.0.0.1","public_key":"`+pubB64+`","opt_in_dashboard":true}`, "").
		wantError(t, http.StatusBadRequest, "domain name")
	postGW("/api/constellation/enroll", `{"invite":"`+invite+`","id":"self","name":"Fraser Valley","public_url":"https://fraser.example.org","public_key":"`+pubB64+`","opt_in_dashboard":true}`, "").
		wantError(t, http.StatusBadRequest, "3 to 32")

	// 3. Valid enrollment on gateway.communitytokens.org succeeds once and consumes the invite.
	enrollBody, _ := json.Marshal(ConstellationEnrollReq{
		Invite:         invite,
		ID:             "fraser-valley",
		Name:           "Fraser Valley Community Gateway",
		PublicURL:      "https://fraser.example.org/",
		Location:       "Abbotsford, BC",
		PublicKey:      pubB64,
		OptInDashboard: false, // starts opted out until heartbeat opts in
	})
	var enrolled ConstellationEnrollResp
	postGW("/api/constellation/enroll", string(enrollBody), "").want(t, http.StatusCreated).decode(t, &enrolled)
	if enrolled.ID != "fraser-valley" || !strings.HasPrefix(enrolled.Token, prefixGatewayToken) || enrolled.OptInDashboard {
		t.Fatalf("unexpected enroll response: %+v", enrolled)
	}
	// Reusing the same invite is refused.
	postGW("/api/constellation/enroll", string(enrollBody), "").wantError(t, http.StatusConflict, "already used")

	// While opt_in_dashboard is false, GET /api/constellation shows only self.
	getConstellation := func(host string) ConstellationView {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/constellation", nil)
		r.Host = host
		var v ConstellationView
		e.serve(r).want(t, http.StatusOK).decode(t, &v)
		return v
	}
	v0 := getConstellation("communitytokens.org")
	if v0.TotalGateways != 1 || len(v0.Gateways) != 1 || !v0.Gateways[0].Self || v0.Gateways[0].OnlineBoxes != 1 {
		t.Fatalf("constellation before opt-in = %+v", v0)
	}

	// 4. Forged signature, wrong gateway_id, and stale timestamp are rejected.
	makeSignedHB := func(hb ConstellationHeartbeat, signer ed25519.PrivateKey) string {
		raw, _ := json.Marshal(hb)
		req, _ := json.Marshal(ConstellationHeartbeatReq{
			Payload:   string(raw),
			Signature: SignConstellationPayload(signer, raw),
		})
		return string(req)
	}
	_, otherPriv, _ := genConstellationKey(t)
	hb := ConstellationHeartbeat{
		GatewayID:      "fraser-valley",
		Name:           "Fraser Valley Community Gateway",
		PublicURL:      "https://fraser.example.org",
		Location:       "Abbotsford, BC",
		Version:        "0.1.17",
		OptInDashboard: true,
		OpenToMembers:  true,
		OnlineBoxes:    3,
		TotalBoxes:     4,
		Capabilities:   []string{"chat", "images", "bogus-cap"},
		Models:         []string{"gemma4:26b", "qwen4:35b-a3b"},
		Calls24h:       19,
		Tokens24h:      42000,
		Timestamp:      fc.Now().Unix(),
	}
	postGW("/api/constellation/heartbeat", makeSignedHB(hb, otherPriv), enrolled.Token).
		wantError(t, http.StatusUnauthorized, "invalid heartbeat signature")

	wrongID := hb
	wrongID.GatewayID = "other-gw"
	postGW("/api/constellation/heartbeat", makeSignedHB(wrongID, priv), enrolled.Token).
		wantError(t, http.StatusForbidden, "does not match")

	staleHB := hb
	staleHB.Timestamp = fc.Now().Add(-10 * time.Minute).Unix()
	postGW("/api/constellation/heartbeat", makeSignedHB(staleHB, priv), enrolled.Token).
		wantError(t, http.StatusBadRequest, "5-minute window")

	// 5. Valid signed heartbeat opts in and shows up on BOTH apex and gateway.<domain> and MCP ct_list_gateways.
	postGW("/api/constellation/heartbeat", makeSignedHB(hb, priv), enrolled.Token).want(t, http.StatusOK)

	for _, host := range []string{"communitytokens.org", "gateway.communitytokens.org"} {
		v := getConstellation(host)
		if v.TotalGateways != 2 || v.OnlineGateways != 2 || v.TotalOnlineBoxes != 4 {
			t.Fatalf("%s constellation = %+v, want 2 online gateways and 4 total online boxes", host, v)
		}
		peer := v.Gateways[1]
		if peer.ID != "fraser-valley" || peer.Status != "online" || peer.PublicURL != "https://fraser.example.org" ||
			len(peer.Capabilities) != 2 || peer.Capabilities[0] != "chat" || peer.Capabilities[1] != "images" {
			t.Fatalf("%s peer entry = %+v", host, peer)
		}
	}

	// Verify MCP ct_list_gateways returns the same public constellation data without a key.
	mcpRes := mcpPost(t, e, `{"jsonrpc":"2.0","id":42,"method":"tools/call","params":{"name":"ct_list_gateways","arguments":{}}}`)
	if !strings.Contains(string(mcpRes), "fraser-valley") || !strings.Contains(string(mcpRes), "Fraser Valley Community Gateway") {
		t.Fatalf("MCP ct_list_gateways = %s", mcpRes)
	}

	// 6. Advancing the clock past 3 minutes marks the peer offline without dropping its opted-in card.
	fc.Advance(4 * time.Minute)
	vOffline := getConstellation("communitytokens.org")
	if vOffline.TotalGateways != 2 || vOffline.OnlineGateways != 1 || vOffline.Gateways[1].Status != "offline" || vOffline.Gateways[1].OnlineBoxes != 0 {
		t.Fatalf("offline transition = %+v", vOffline)
	}

	// 7. Admin disable-gateway hides it and refuses heartbeats; enable-gateway restores it.
	out.Reset()
	if err := runAdmin(t.Context(), e.st, []string{"gateways"}, &out, fc.Now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "fraser-valley") || !strings.Contains(out.String(), "yes") {
		t.Fatalf("admin gateways = %q", out.String())
	}
	if err := runAdmin(t.Context(), e.st, []string{"disable-gateway", "fraser-valley"}, &out, fc.Now); err != nil {
		t.Fatal(err)
	}
	if v := getConstellation("communitytokens.org"); v.TotalGateways != 1 {
		t.Fatalf("disabled gateway still visible: %+v", v)
	}
	hbNow := hb
	hbNow.Timestamp = fc.Now().Unix()
	postGW("/api/constellation/heartbeat", makeSignedHB(hbNow, priv), enrolled.Token).wantError(t, http.StatusForbidden, "disabled")

	if err := runAdmin(t.Context(), e.st, []string{"enable-gateway", "fraser-valley"}, &out, fc.Now); err != nil {
		t.Fatal(err)
	}
	postGW("/api/constellation/heartbeat", makeSignedHB(hbNow, priv), enrolled.Token).want(t, http.StatusOK)
	if v := getConstellation("communitytokens.org"); v.TotalGateways != 2 {
		t.Fatalf("re-enabled gateway not visible: %+v", v)
	}

	// 8. Steward opts out via POST /api/constellation/leave -> hidden immediately; remove-gateway deletes it.
	postGW("/api/constellation/leave", `{}`, enrolled.Token).want(t, http.StatusOK)
	if v := getConstellation("communitytokens.org"); v.TotalGateways != 1 {
		t.Fatalf("opted-out gateway still visible: %+v", v)
	}
	if err := runAdmin(t.Context(), e.st, []string{"remove-gateway", "fraser-valley"}, &out, fc.Now); err != nil {
		t.Fatal(err)
	}
	postGW("/api/constellation/heartbeat", makeSignedHB(hbNow, priv), enrolled.Token).wantError(t, http.StatusUnauthorized, "invalid gateway token")
}

// TestConstellationSelfFiltersLMStudioCapabilities verifies selfConstellationView applies
// capabilitiesForCard just like /api/boxes, dropping false media endpoints reported by older
// agents for LM Studio.
func TestConstellationSelfFiltersLMStudioCapabilities(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)

	lmsCard := testCard("lms-box")
	lmsCard.Engine.Name = "LM Studio"
	lmsCard.Capabilities = []string{proto.CapChat, proto.CapImages, proto.CapSpeech}
	lmsCard.Models = []proto.Model{{Name: "qwen3-8b"}}
	box := e.enroll("lms", lmsCard, "LMS Rig")
	e.connectCard("lms", box.token, true, &lmsCard)

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/constellation", nil)
	r.Host = "communitytokens.org"
	var view ConstellationView
	e.serve(r).want(t, http.StatusOK).decode(t, &view)
	if len(view.Gateways) != 1 || len(view.Gateways[0].Capabilities) != 1 || view.Gateways[0].Capabilities[0] != proto.CapChat {
		t.Fatalf("self LM Studio capabilities = %v, want [chat]", view.Gateways[0].Capabilities)
	}
}
