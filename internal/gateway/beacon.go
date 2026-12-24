package gateway

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BeaconConfig holds a community steward's opt-in Constellation beacon credentials and settings.
// Stored on disk with mode 0600; never logged or exposed on public routes.
type BeaconConfig struct {
	HubURL         string   `json:"hub_url"`
	LocalURL       string   `json:"local_url"`
	GatewayID      string   `json:"gateway_id"`
	Name           string   `json:"name"`
	PublicURL      string   `json:"public_url"`
	Location       string   `json:"location,omitempty"`
	Lat            *float64 `json:"lat,omitempty"` // declared degrees north, with Lon or not at all
	Lon            *float64 `json:"lon,omitempty"` // declared degrees east
	OptInDashboard bool     `json:"opt_in_dashboard"`
	OpenToMembers  bool     `json:"open_to_members"`
	PublicKey      string   `json:"public_key"`  // base64url 32-byte Ed25519 public key
	PrivateKey     string   `json:"private_key"` // base64url 32-byte Ed25519 seed
	Token          string   `json:"token"`       // ctg_... bearer token from hub enrollment
	IntervalSec    int      `json:"interval_seconds,omitempty"`
}

// BeaconEnrollOptions holds the inputs for enrolling a community gateway at a Constellation hub.
type BeaconEnrollOptions struct {
	HubURL         string
	LocalURL       string
	Invite         string
	ID             string
	Name           string
	PublicURL      string
	Location       string
	Lat, Lon       *float64 // the declared place in degrees, or neither
	OptInDashboard bool
	OpenToMembers  bool
	Client         *http.Client
}

// LoadBeaconConfig reads a beacon config file from path.
func LoadBeaconConfig(path string) (BeaconConfig, error) {
	b, err := os.ReadFile(path) //nolint:gosec // operator-specified config path
	if err != nil {
		return BeaconConfig{}, err
	}
	var cfg BeaconConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return BeaconConfig{}, fmt.Errorf("parse beacon config: %w", err)
	}
	return cfg, nil
}

// SaveBeaconConfig writes cfg atomically with mode 0600 so private keys and tokens stay owner-only.
func SaveBeaconConfig(path string, cfg BeaconConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ") //nolint:gosec // writes beacon credentials atomically with mode 0600 on disk
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func beaconHTTPClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c BeaconConfig) privateKey() (ed25519.PrivateKey, error) {
	seed, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(c.PrivateKey))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("beacon config holds an invalid Ed25519 private key seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// EnrollBeacon generates an Ed25519 identity keypair, redeems opts.Invite at opts.HubURL, and
// returns the populated BeaconConfig ready to save and push signed heartbeats.
func EnrollBeacon(ctx context.Context, opts BeaconEnrollOptions) (BeaconConfig, error) {
	hubURL := strings.TrimRight(strings.TrimSpace(opts.HubURL), "/")
	if hubURL == "" {
		return BeaconConfig{}, errors.New("hub URL is required")
	}
	if err := checkCoords(opts.Lat, opts.Lon); err != nil { // before the one-time invite is spent
		return BeaconConfig{}, err
	}
	localURL := strings.TrimRight(strings.TrimSpace(opts.LocalURL), "/")
	if localURL == "" {
		localURL = "http://127.0.0.1:8080"
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return BeaconConfig{}, err
	}
	pubB64 := base64.RawURLEncoding.EncodeToString(pub)
	openMem := opts.OpenToMembers
	reqBody, err := json.Marshal(ConstellationEnrollReq{
		Invite:         strings.TrimSpace(opts.Invite),
		ID:             strings.ToLower(strings.TrimSpace(opts.ID)),
		Name:           strings.TrimSpace(opts.Name),
		PublicURL:      strings.TrimSpace(opts.PublicURL),
		Location:       strings.TrimSpace(opts.Location),
		PublicKey:      pubB64,
		OptInDashboard: opts.OptInDashboard,
		OpenToMembers:  &openMem,
	})
	if err != nil {
		return BeaconConfig{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/api/constellation/enroll", bytes.NewReader(reqBody))
	if err != nil {
		return BeaconConfig{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := beaconHTTPClient(opts.Client).Do(req)
	if err != nil {
		return BeaconConfig{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody))
	if resp.StatusCode != http.StatusCreated {
		return BeaconConfig{}, fmt.Errorf("hub enroll returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out ConstellationEnrollResp
	if err := json.Unmarshal(body, &out); err != nil {
		return BeaconConfig{}, fmt.Errorf("decode enroll response: %w", err)
	}
	if out.Token == "" || out.ID == "" {
		return BeaconConfig{}, errors.New("hub enroll response lacked token or id")
	}
	interval := out.HeartbeatIntervalSeconds
	if interval <= 0 {
		interval = constellationHeartbeatEvery
	}
	return BeaconConfig{
		HubURL:         hubURL,
		LocalURL:       localURL,
		GatewayID:      out.ID,
		Name:           strings.TrimSpace(opts.Name),
		PublicURL:      strings.TrimRight(strings.TrimSpace(opts.PublicURL), "/"),
		Location:       strings.TrimSpace(opts.Location),
		Lat:            opts.Lat,
		Lon:            opts.Lon,
		OptInDashboard: out.OptInDashboard,
		OpenToMembers:  openMem,
		PublicKey:      pubB64,
		PrivateKey:     base64.RawURLEncoding.EncodeToString(priv.Seed()),
		Token:          out.Token,
		IntervalSec:    interval,
	}, nil
}

// PushBeaconHeartbeat reads aggregate self stats from cfg.LocalURL, signs a ConstellationHeartbeat
// with cfg's Ed25519 key, and pushes it to cfg.HubURL.
func PushBeaconHeartbeat(ctx context.Context, cfg BeaconConfig, client *http.Client, now func() time.Time) (ConstellationHeartbeat, error) {
	if now == nil {
		now = time.Now
	}
	priv, err := cfg.privateKey()
	if err != nil {
		return ConstellationHeartbeat{}, err
	}
	if err := checkCoords(cfg.Lat, cfg.Lon); err != nil {
		return ConstellationHeartbeat{}, fmt.Errorf("beacon config: %w", err)
	}
	hc := beaconHTTPClient(client)
	localURL := strings.TrimRight(strings.TrimSpace(cfg.LocalURL), "/")
	if localURL == "" {
		localURL = "http://127.0.0.1:8080"
	}

	// Read aggregate counts from the local gateway's self view (no prompts, no keys, no SQLite lock).
	lreq, err := http.NewRequestWithContext(ctx, http.MethodGet, localURL+"/api/constellation", nil)
	if err != nil {
		return ConstellationHeartbeat{}, err
	}
	lresp, err := hc.Do(lreq)
	if err != nil {
		return ConstellationHeartbeat{}, fmt.Errorf("read local gateway %s: %w", localURL, err)
	}
	defer func() { _ = lresp.Body.Close() }()
	lbody, _ := io.ReadAll(io.LimitReader(lresp.Body, 256<<10))
	if lresp.StatusCode != http.StatusOK {
		return ConstellationHeartbeat{}, fmt.Errorf("local gateway %s returned %d", localURL, lresp.StatusCode)
	}
	var localView ConstellationView
	if err := json.Unmarshal(lbody, &localView); err != nil {
		return ConstellationHeartbeat{}, fmt.Errorf("decode local gateway summary: %w", err)
	}
	var self ConstellationGatewayView
	for _, g := range localView.Gateways {
		if g.Self {
			self = g
			break
		}
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = self.Name
	}
	hb := ConstellationHeartbeat{
		GatewayID:      cfg.GatewayID,
		Name:           name,
		PublicURL:      cfg.PublicURL,
		Location:       cfg.Location,
		Lat:            cfg.Lat,
		Lon:            cfg.Lon,
		Version:        self.Version,
		OptInDashboard: cfg.OptInDashboard,
		OpenToMembers:  cfg.OpenToMembers,
		OnlineBoxes:    self.OnlineBoxes,
		TotalBoxes:     self.TotalBoxes,
		Capabilities:   self.Capabilities,
		Models:         self.Models,
		Calls24h:       self.Calls24h,
		Tokens24h:      self.Tokens24h,
		Timestamp:      now().UTC().Unix(),
	}
	payload, err := json.Marshal(hb)
	if err != nil {
		return ConstellationHeartbeat{}, err
	}
	wire, err := json.Marshal(ConstellationHeartbeatReq{
		Payload:   string(payload),
		Signature: SignConstellationPayload(priv, payload),
	})
	if err != nil {
		return ConstellationHeartbeat{}, err
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/api/constellation/heartbeat", bytes.NewReader(wire))
	if err != nil {
		return ConstellationHeartbeat{}, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+cfg.Token)
	hresp, err := hc.Do(hreq)
	if err != nil {
		return ConstellationHeartbeat{}, fmt.Errorf("push heartbeat to %s: %w", hubURL, err)
	}
	defer func() { _ = hresp.Body.Close() }()
	hbody, _ := io.ReadAll(io.LimitReader(hresp.Body, maxJSONBody))
	if hresp.StatusCode != http.StatusOK {
		return ConstellationHeartbeat{}, fmt.Errorf("hub heartbeat returned %d: %s", hresp.StatusCode, strings.TrimSpace(string(hbody)))
	}
	return hb, nil
}

// LeaveBeacon opts the gateway out of the hub's Constellation dashboard (or deletes its enrollment
// when remove is true).
func LeaveBeacon(ctx context.Context, cfg BeaconConfig, remove bool, client *http.Client) error {
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	wire, err := json.Marshal(ConstellationLeaveReq{Remove: remove})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/api/constellation/leave", bytes.NewReader(wire))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	resp, err := beaconHTTPClient(client).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("hub leave returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
