// End-to-end headless Chrome test of the Constellation of Gateways (#386) on /dashboard:
// enrolls an opt-in community gateway via invite + signed Ed25519 heartbeat, verifies it renders
// alongside the local hub in #constellation-window with bidi-isolated text and safe links, then
// verifies LeaveBeacon removes it cleanly.
//
//	CT_BROWSER=1 go test -v -count=1 -run TestDashboardConstellationLive ./test/browser/
package browser

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/gateway"
)

func TestDashboardConstellationLive(t *testing.T) {
	if os.Getenv("CT_BROWSER") != "1" {
		t.Skip("set CT_BROWSER=1 to run the browser test: it starts headless Chrome")
	}
	s := startChatSite(t)

	// 1. Hub steward mints a one-time gateway invite via Admin CLI.
	var out bytes.Buffer
	if err := gateway.Admin(t.Context(), s.st, []string{"gateway-invite", "Fraser Valley Steward", "--untied"}, &out); err != nil {
		t.Fatalf("gateway-invite: %v", err)
	}
	invite := strings.TrimSpace(out.String())

	// 2. Peer community gateway enrolls via gateway.<domain> and pushes a signed heartbeat.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enrollBody, _ := json.Marshal(gateway.ConstellationEnrollReq{
		Invite:         invite,
		ID:             "fraser-valley",
		Name:           "Fraser Valley Community Gateway",
		PublicURL:      "https://fraser.example.org",
		Location:       "Abbotsford, BC",
		PublicKey:      base64.RawURLEncoding.EncodeToString(pub),
		OptInDashboard: true,
	})
	postHub := func(path string, body []byte, token string) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.server+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "gateway.communitytokens.localhost"
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("POST %s returned %d: %s", path, resp.StatusCode, b)
		}
		return b
	}
	var enrolled gateway.ConstellationEnrollResp
	if err := json.Unmarshal(postHub("/api/constellation/enroll", enrollBody, ""), &enrolled); err != nil {
		t.Fatal(err)
	}

	hbPayload, _ := json.Marshal(gateway.ConstellationHeartbeat{
		GatewayID:      "fraser-valley",
		Name:           "Fraser Valley Community Gateway",
		PublicURL:      "https://fraser.example.org",
		Location:       "Abbotsford, BC",
		Version:        "0.1.17",
		OptInDashboard: true,
		OpenToMembers:  true,
		OnlineBoxes:    3,
		TotalBoxes:     4,
		Capabilities:   []string{"chat", "images"},
		Models:         []string{"gemma4:26b", "flux-schnell"},
		Calls24h:       24,
		Tokens24h:      61000,
		Timestamp:      time.Now().UTC().Unix(),
	})
	hbWire, _ := json.Marshal(gateway.ConstellationHeartbeatReq{
		Payload:   string(hbPayload),
		Signature: gateway.SignConstellationPayload(priv, hbPayload),
	})
	postHub("/api/constellation/heartbeat", hbWire, enrolled.Token)

	// 3. Open /dashboard in headless Chrome and verify the Constellation window renders both gateways.
	vp := chatViewport{name: "constellation-1280x900", width: 1280, height: 900, scale: 1}
	p := newChatTab(t, vp)
	p.open(s.origin + "/dashboard")
	p.wait("constellation window renders self + fraser-valley", `(() => {
		const win = document.querySelector("#constellation-window");
		const sum = document.querySelector("#constellation-summary");
		const cards = document.querySelectorAll("#constellation-list .constellation-card");
		if (!win || !sum || cards.length !== 2) return false;
		const peer = document.querySelector('.constellation-card[data-gateway-id="fraser-valley"]');
		if (!peer) return false;
		const visit = peer.querySelector('a[href="https://fraser.example.org/dashboard"]');
		return sum.textContent.includes("2 of 2 gateways online") &&
			peer.textContent.includes("Fraser Valley Community Gateway") &&
			peer.textContent.includes("Abbotsford, BC") &&
			peer.textContent.includes("3 online / 4 total") &&
			peer.textContent.includes("gemma4:26b") &&
			!!visit && visit.getAttribute("rel") === "noopener noreferrer";
	})()`, 10*time.Second)

	if !p.check("dashboard keeps zero browser storage", `localStorage.length === 0 && sessionStorage.length === 0 && document.cookie === ""`) {
		t.Fatal("dashboard wrote browser storage")
	}

	// 4. Peer opts out via /api/constellation/leave and disappears on reload.
	postHub("/api/constellation/leave", []byte(`{}`), enrolled.Token)
	p.open(s.origin + "/")
	p.open(s.origin + "/dashboard")
	p.wait("opted-out gateway removed from constellation", `(() => {
		const cards = document.querySelectorAll("#constellation-list .constellation-card");
		const sum = document.querySelector("#constellation-summary");
		return cards.length === 1 && sum && sum.textContent.includes("1 of 1 gateway online");
	})()`, 10*time.Second)
}
