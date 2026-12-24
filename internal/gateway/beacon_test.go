package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

// TestConstellationTwoGatewaysBeaconEndToEnd runs two independent localhost gateways (a hub and a
// community steward's gateway) and verifies the full opt-in beacon lifecycle:
//  1. Hub steward mints a one-time gateway invite.
//  2. Community steward enrolls with EnrollBeacon and saves 0600 config.
//  3. Community gateway has 1 online box sharing chat + images; PushBeaconHeartbeat reads local
//     stats, signs the heartbeat with Ed25519, and pushes it to the hub.
//  4. Hub's GET /api/constellation reports both gateways online with accurate aggregate box counts.
//  5. LeaveBeacon opts the community gateway out immediately.
func TestConstellationTwoGatewaysBeaconEndToEnd(t *testing.T) {
	fc := newFakeClock()
	hub := newGatewayEnv(t, fc)
	peer := newGatewayEnv(t, fc)

	// Put one online box on the community peer gateway.
	card := testCard("fraser-gpu")
	card.Capabilities = []string{proto.CapChat, proto.CapImages}
	card.Models = []proto.Model{{Name: "gemma4:26b"}, {Name: "flux-schnell"}}
	box := peer.enroll("fraser-box", card, "Fraser GPU")
	peer.connectCard("fraser-box", box.token, true, &card)

	// 1. Hub steward issues a gateway invite.
	var out bytes.Buffer
	if err := runAdmin(t.Context(), hub.st, []string{"gateway-invite", "Fraser Valley", "--id", "fraser-valley", "--url", "https://fraser.example.org"}, &out, fc.Now); err != nil {
		t.Fatal(err)
	}
	invite := strings.TrimSpace(out.String())

	// 2. Enroll beacon against the hub and round-trip config through disk (0600).
	cfg, err := EnrollBeacon(t.Context(), BeaconEnrollOptions{
		HubURL:         hub.srv.URL,
		LocalURL:       peer.srv.URL,
		Invite:         invite,
		ID:             "fraser-valley",
		Name:           "Fraser Valley Community Gateway",
		PublicURL:      "https://fraser.example.org",
		Location:       "Abbotsford, BC",
		OptInDashboard: true,
		OpenToMembers:  true,
		Client:         hub.srv.Client(),
	})
	if err != nil {
		t.Fatalf("EnrollBeacon: %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "beacon.json")
	if err := SaveBeaconConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveBeaconConfig: %v", err)
	}
	loaded, err := LoadBeaconConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadBeaconConfig: %v", err)
	}

	// 3. Push signed heartbeat from peer -> hub.
	hb, err := PushBeaconHeartbeat(t.Context(), loaded, hub.srv.Client(), fc.Now)
	if err != nil {
		t.Fatalf("PushBeaconHeartbeat: %v", err)
	}
	if hb.OnlineBoxes != 1 || hb.TotalBoxes != 1 || len(hb.Capabilities) != 2 || len(hb.Models) != 2 {
		t.Fatalf("unexpected pushed heartbeat: %+v", hb)
	}

	// 4. Hub's public GET /api/constellation shows self + fraser-valley online.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, hub.srv.URL+"/api/constellation", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := hub.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var view ConstellationView
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view.TotalGateways != 2 || view.OnlineGateways != 2 || view.TotalOnlineBoxes != 1 {
		t.Fatalf("hub constellation view = %+v", view)
	}
	if view.Gateways[1].ID != "fraser-valley" || view.Gateways[1].Location != "Abbotsford, BC" || view.Gateways[1].OnlineBoxes != 1 {
		t.Fatalf("hub peer view = %+v", view.Gateways[1])
	}

	// 5. Leave opts out immediately.
	if err := LeaveBeacon(t.Context(), loaded, false, hub.srv.Client()); err != nil {
		t.Fatalf("LeaveBeacon: %v", err)
	}
	req2, err := http.NewRequestWithContext(t.Context(), http.MethodGet, hub.srv.URL+"/api/constellation", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp2, err := hub.srv.Client().Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp2.Body.Close() }()
	var viewAfter ConstellationView
	if err := json.NewDecoder(resp2.Body).Decode(&viewAfter); err != nil {
		t.Fatal(err)
	}
	if viewAfter.TotalGateways != 1 {
		t.Fatalf("hub constellation after leave = %+v, want 1", viewAfter)
	}
}
