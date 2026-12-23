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
