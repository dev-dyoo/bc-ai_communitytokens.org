package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/gateway"
)

func TestBeaconTickReloadsOptOutAndStopsOnRemove(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(gateway.ConstellationView{
			Gateways: []gateway.ConstellationGatewayView{{Self: true, Name: "Local Hub", OnlineBoxes: 1, TotalBoxes: 1}},
		})
	}))
	t.Cleanup(local.Close)

	var lastOptIn atomic.Bool
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire gateway.ConstellationHeartbeatReq
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var hb gateway.ConstellationHeartbeat
		if err := json.Unmarshal([]byte(wire.Payload), &hb); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		lastOptIn.Store(hb.OptInDashboard)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(hub.Close)

	cfgPath := filepath.Join(t.TempDir(), "beacon.json")
	cfg := gateway.BeaconConfig{
		HubURL:         hub.URL,
		LocalURL:       local.URL,
		GatewayID:      "fraser-valley",
		Name:           "Fraser Valley",
		PublicURL:      "https://fraser.example.org",
		OptInDashboard: true,
		OpenToMembers:  true,
		PublicKey:      base64.RawURLEncoding.EncodeToString(pub),
		PrivateKey:     base64.RawURLEncoding.EncodeToString(priv.Seed()),
		Token:          "ctg_testtoken",
	}
	if err := gateway.SaveBeaconConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	// First tick pushes opt_in_dashboard=true.
	stop, err := beaconTick(t.Context(), cfgPath, hub.Client(), time.Now)
	if err != nil || stop || !lastOptIn.Load() {
		t.Fatalf("first tick: stop=%v err=%v optIn=%v, want false/nil/true", stop, err, lastOptIn.Load())
	}

	// Simulate `beacon leave` updating opt_in_dashboard=false on disk while `beacon run` is alive.
	cfg.OptInDashboard = false
	if err := gateway.SaveBeaconConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	stop, err = beaconTick(t.Context(), cfgPath, hub.Client(), time.Now)
	if err != nil || stop || lastOptIn.Load() {
		t.Fatalf("post-leave tick: stop=%v err=%v optIn=%v, want false/nil/false", stop, err, lastOptIn.Load())
	}

	// Simulate `beacon leave --remove` deleting the config file -> beaconTick signals stop=true.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	stop, err = beaconTick(t.Context(), cfgPath, hub.Client(), time.Now)
	if err != nil || !stop {
		t.Fatalf("post-remove tick: stop=%v err=%v, want true/nil", stop, err)
	}
}

// TestBeaconEnrollPlace: enroll --lat --lon saves the declared place in the config and sends it in
// the first heartbeat; without the flags neither holds one, and a value out of range, one flag
// alone or a word is refused before the one-time invite is sent.
func TestBeaconEnrollPlace(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(gateway.ConstellationView{Gateways: []gateway.ConstellationGatewayView{{Self: true}}})
	}))
	t.Cleanup(local.Close)
	var enrolls atomic.Int32
	var payload atomic.Value
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/constellation/enroll" {
			enrolls.Add(1)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(gateway.ConstellationEnrollResp{ID: "singapore", Token: "ctg_testtoken"})
			return
		}
		var wire gateway.ConstellationHeartbeatReq
		_ = json.NewDecoder(r.Body).Decode(&wire)
		payload.Store(wire.Payload)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(hub.Close)
	path := filepath.Join(t.TempDir(), "beacon.json")
	enroll := func(place ...string) error {
		return beacon(t.Context(), append(append([]string{"enroll", "--config", path, "--hub", hub.URL, "--local", local.URL,
			"--id", "singapore", "--name", "Singapore", "--url", "https://singapore.example.org"}, place...), "ctgi_test"))
	}
	for _, bad := range [][]string{{"--lat", "91", "--lon", "0"}, {"--lat", "0", "--lon", "-181"}, {"--lat", "1.35"}, {"--lon", "103.82"},
		{"--lat", "north", "--lon", "0"}, {"--lat", "NaN", "--lon", "0"}} {
		if err := enroll(bad...); err == nil {
			t.Errorf("enroll %q is taken", bad)
		}
	}
	if n := enrolls.Load(); n != 0 {
		t.Errorf("refused places reached the hub %d times", n)
	}
	if err := enroll("--lat", "-1.35", "--lon", "-103.82"); err != nil {
		t.Fatal(err)
	}
	cfg, err := gateway.LoadBeaconConfig(path)
	if err != nil || cfg.Lat == nil || cfg.Lon == nil || *cfg.Lat != -1.35 || *cfg.Lon != -103.82 {
		t.Errorf("the config holds %v, %v (%v)", cfg.Lat, cfg.Lon, err)
	}
	if p, _ := payload.Load().(string); !strings.Contains(p, `"lat":-1.35,"lon":-103.82`) {
		t.Errorf("the first heartbeat is %s", p)
	}
	if err := enroll(); err != nil {
		t.Fatal(err)
	}
	if p, _ := payload.Load().(string); p == "" || strings.Contains(p, `"lat"`) {
		t.Errorf("with no place the heartbeat is %s", p)
	}
}
