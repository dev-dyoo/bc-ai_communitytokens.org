package gateway

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

const (
	prefixGatewayInvite = "ctgi_"
	prefixGatewayToken  = "ctg_"

	constellationSigDomain        = "ct-constellation-v1\n"
	constellationOnlineWindow     = 3 * time.Minute
	constellationHeartbeatSkew    = 5 * time.Minute
	constellationHeartbeatEvery   = 60
	constellationMaxModels        = 50
	constellationMaxHeartbeatBody = 16 << 10
)

// constellationHost is the host of a public address: labels of letters, digits and hyphens, joined
// by dots. The dashboard's policy header names it (peerOrigins), so it holds nothing else.
var constellationHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// ConstellationHeartbeat is the signed summary payload pushed by an opt-in community gateway's
// beacon to the hub. It holds aggregate counts only: zero prompt text, zero keys, zero PII.
type ConstellationHeartbeat struct {
	GatewayID      string   `json:"gateway_id"`
	Name           string   `json:"name"`
	PublicURL      string   `json:"public_url"`
	Location       string   `json:"location,omitempty"`
	Lat            *float64 `json:"lat,omitempty"` // declared degrees north, with Lon or not at all: an older beacon sends neither
	Lon            *float64 `json:"lon,omitempty"` // declared degrees east
	Version        string   `json:"version,omitempty"`
	OptInDashboard bool     `json:"opt_in_dashboard"`
	OpenToMembers  bool     `json:"open_to_members"`
	OnlineBoxes    int      `json:"online_boxes"`
	TotalBoxes     int      `json:"total_boxes"`
	Capabilities   []string `json:"capabilities,omitempty"`
	Models         []string `json:"models,omitempty"`
	Calls24h       int      `json:"calls_24h"`
	Tokens24h      int64    `json:"tokens_24h"`
	Timestamp      int64    `json:"timestamp"`
}

// ConstellationEnrollReq is sent to POST /api/constellation/enroll with a one-time steward invite.
type ConstellationEnrollReq struct {
	Invite         string `json:"invite"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	PublicURL      string `json:"public_url"`
	Location       string `json:"location,omitempty"`
	PublicKey      string `json:"public_key"`
	OptInDashboard bool   `json:"opt_in_dashboard"`
	OpenToMembers  *bool  `json:"open_to_members,omitempty"`
}

// ConstellationEnrollResp is returned once on enrollment; Token is shown nowhere else.
type ConstellationEnrollResp struct {
	ID                       string `json:"id"`
	Token                    string `json:"token"`
	OptInDashboard           bool   `json:"opt_in_dashboard"`
	HubURL                   string `json:"hub_url"`
	HeartbeatIntervalSeconds int    `json:"heartbeat_interval_seconds"`
}

// ConstellationHeartbeatReq carries the exact signed heartbeat payload and base64url Ed25519 signature.
type ConstellationHeartbeatReq struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

// ConstellationLeaveReq opts a gateway out of the Constellation dashboard, or removes its enrollment.
type ConstellationLeaveReq struct {
	Remove bool `json:"remove,omitempty"`
}

// ConstellationGatewayView is one public entry in GET /api/constellation and MCP ct_list_gateways.
type ConstellationGatewayView struct {
	ID            string   `json:"id"`
	Self          bool     `json:"self"`
	Name          string   `json:"name"`
	PublicURL     string   `json:"public_url"`
	Location      string   `json:"location,omitempty"`
	Lat           *float64 `json:"lat,omitempty"` // declared degrees north; absent with Lon when no place is declared
	Lon           *float64 `json:"lon,omitempty"` // declared degrees east
	Status        string   `json:"status"`
	OpenToMembers bool     `json:"open_to_members"`
	OnlineBoxes   int      `json:"online_boxes"`
	TotalBoxes    int      `json:"total_boxes"`
	Capabilities  []string `json:"capabilities"`
	Models        []string `json:"models"`
	Calls24h      int      `json:"calls_24h"`
	Tokens24h     int64    `json:"tokens_24h"`
	Version       string   `json:"version,omitempty"`
	LastHeartbeat string   `json:"last_heartbeat,omitempty"`
}

// ConstellationView is the public directory response for GET /api/constellation.
type ConstellationView struct {
	Hub              string                     `json:"hub"`
	HubURL           string                     `json:"hub_url"`
	EnrollURL        string                     `json:"enroll_url"`
	TotalGateways    int                        `json:"total_gateways"`
	OnlineGateways   int                        `json:"online_gateways"`
	TotalOnlineBoxes int                        `json:"total_online_boxes"`
	Gateways         []ConstellationGatewayView `json:"gateways"`
}

// SignConstellationPayload signs a raw heartbeat JSON payload with priv using domain separation.
func SignConstellationPayload(priv ed25519.PrivateKey, payload []byte) string {
	msg := make([]byte, 0, len(constellationSigDomain)+len(payload))
	msg = append(msg, constellationSigDomain...)
	msg = append(msg, payload...)
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, msg))
}

// VerifyConstellationPayload checks a base64url Ed25519 signature against pubB64 and payload.
func VerifyConstellationPayload(pubB64 string, payload []byte, sigB64 string) bool {
	pub, err := base64.RawURLEncoding.DecodeString(pubB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	msg := make([]byte, 0, len(constellationSigDomain)+len(payload))
	msg = append(msg, constellationSigDomain...)
	msg = append(msg, payload...)
	return ed25519.Verify(ed25519.PublicKey(pub), msg, sig)
}

// validConstellationURL validates and normalizes a community gateway's public origin URL.
// Public hubs require https:// and a public domain name by the rule ct-agent lists one by
// (proto.PublicHost); local http:// hubs accept loopback URLs for tests.
func validConstellationURL(raw string, allowHTTP bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 256 {
		return "", errors.New("public_url must be a valid https:// origin")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("public_url must be a bare origin URL without credentials, query, or fragment")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("public_url must be a bare origin URL without a path")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && (!allowHTTP || scheme != "http") {
		return "", errors.New("public_url must use https://")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("public_url host is required")
	}
	ip := net.ParseIP(host)
	if !allowHTTP {
		if ip != nil {
			return "", errors.New("public_url must use a domain name")
		}
		if !proto.PublicHost(host) {
			return "", errors.New("public_url must use a public domain name in ASCII letters, digits and hyphens: " +
				"a name in another script goes in its ASCII form, which starts with xn--")
		}
	}
	if ip == nil && !constellationHost.MatchString(host) {
		return "", errors.New("public_url host must be letters, digits, hyphens and dots")
	}
	port := u.Port()
	if port != "" || strings.HasSuffix(u.Host, ":") {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", errors.New("public_url port must be a number from 1 to 65535")
		}
	}
	if port != "" && ((scheme == "https" && port != "443") || (scheme == "http" && port != "80")) {
		return scheme + "://" + net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") { // an IPv6 address
		host = "[" + host + "]"
	}
	return scheme + "://" + host, nil
}

func validConstellationID(id string) bool {
	if !validBoxName(id) {
		return false
	}
	return id != "self" && id != "gateway" && id != "www" && id != "api"
}

// cityNames are the gateways this repository deploys (ADR 0062). A box cannot take one, since the
// name is the gateway's address, and at the hub only an invite tied to that id enrolls it (ADR 0063).
var cityNames = map[string]bool{"vancouver": true, "frankfurt": true, "singapore": true}

func sanitizeCapabilities(in []string) []string {
	allowed := map[string]bool{
		proto.CapChat:           true,
		proto.CapImages:         true,
		proto.CapSpeech:         true,
		proto.CapTranscriptions: true,
		proto.CapVideos:         true,
	}
	seen := map[string]bool{}
	out := []string{}
	for _, c := range in {
		c = strings.ToLower(strings.TrimSpace(c))
		if allowed[c] && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

func sanitizeModels(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range in {
		m = clip(m)
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
			if len(out) >= constellationMaxModels {
				break
			}
		}
	}
	slices.Sort(out)
	return out
}

func (g *Gateway) allowHTTPConstellation() bool {
	return strings.HasPrefix(g.baseURL(), "http://")
}

func (g *Gateway) gatewayHostOrigin() string {
	scheme := g.scheme
	if scheme == "" {
		scheme = "https"
	}
	host := "gateway." + g.proxy.Domain
	if g.port != "" {
		return scheme + "://" + net.JoinHostPort(host, g.port)
	}
	return scheme + "://" + host
}

// handleConstellationOnGatewayHost routes /api/constellation* requests arriving at gateway.<domain>.
func (g *Gateway) handleConstellationOnGatewayHost(w http.ResponseWriter, r *http.Request) {
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("Cache-Control", "no-store")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/constellation":
		g.listConstellation(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/constellation/enroll":
		g.enrollConstellation(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/constellation/heartbeat":
		g.heartbeatConstellation(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/constellation/leave":
		g.leaveConstellation(w, r)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (g *Gateway) enrollConstellation(w http.ResponseWriter, r *http.Request) {
	var req ConstellationEnrollReq
	if !decodeJSON(w, r, maxJSONBody, &req) {
		return
	}
	invite := strings.TrimSpace(req.Invite)
	if invite == "" {
		writeError(w, http.StatusBadRequest, "invite is required")
		return
	}
	id := strings.ToLower(strings.TrimSpace(req.ID))
	if !validConstellationID(id) {
		writeError(w, http.StatusBadRequest, "id must be 3 to 32 lowercase letters, digits, or hyphens")
		return
	}
	name := clip(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNote {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	pubURL, err := validConstellationURL(req.PublicURL, g.allowHTTPConstellation())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	pubKey := strings.TrimSpace(req.PublicKey)
	if rawPub, err := base64.RawURLEncoding.DecodeString(pubKey); err != nil || len(rawPub) != ed25519.PublicKeySize {
		writeError(w, http.StatusBadRequest, "public_key must be a base64url-encoded 32-byte Ed25519 public key")
		return
	}
	openToMembers := true
	if req.OpenToMembers != nil {
		openToMembers = *req.OpenToMembers
	}
	token := newSecret(prefixGatewayToken)
	gw := store.ConstellationGateway{
		ID:             id,
		Name:           name,
		PublicURL:      pubURL,
		Location:       clip(req.Location),
		PublicKey:      pubKey,
		TokenHash:      hashSecret(token),
		OptInDashboard: req.OptInDashboard,
		OpenToMembers:  openToMembers,
	}
	sctx := context.WithoutCancel(r.Context())
	if err := g.st.EnrollConstellationGateway(sctx, hashSecret(invite), gw, cityNames[id], g.now()); err != nil {
		switch {
		case errors.Is(err, store.ErrNoRows):
			writeError(w, http.StatusUnauthorized, "unknown gateway invite")
		case errors.Is(err, store.ErrGatewayInviteUsed):
			writeError(w, http.StatusConflict, "gateway invite was already used")
		case errors.Is(err, store.ErrGatewayAddress):
			writeError(w, http.StatusForbidden, "this gateway invite is for another address than "+pubURL+": ask the hub's steward which address it was made for")
		case errors.Is(err, store.ErrGatewayID):
			writeError(w, http.StatusForbidden, "this gateway invite is for another id than "+id+": ask the hub's steward which id it was made for")
		case errors.Is(err, store.ErrGatewayHeld):
			writeError(w, http.StatusForbidden, "the id "+id+" is held at this hub: it takes a gateway invite made for that id")
		case errors.Is(err, store.ErrGatewayTaken):
			writeError(w, http.StatusConflict, "gateway id is already enrolled")
		default:
			internalError(w, "enroll constellation gateway", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, ConstellationEnrollResp{
		ID:                       id,
		Token:                    token,
		OptInDashboard:           gw.OptInDashboard,
		HubURL:                   g.gatewayHostOrigin(),
		HeartbeatIntervalSeconds: constellationHeartbeatEvery,
	})
}

func (g *Gateway) authConstellation(w http.ResponseWriter, r *http.Request) (store.ConstellationGateway, bool) {
	tok, ok := bearer(r)
	if !ok || !strings.HasPrefix(tok, prefixGatewayToken) {
		writeError(w, http.StatusUnauthorized, "missing or invalid gateway token")
		return store.ConstellationGateway{}, false
	}
	sctx := context.WithoutCancel(r.Context())
	gw, err := g.st.ConstellationGatewayByTokenHash(sctx, hashSecret(tok))
	if errors.Is(err, store.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "invalid gateway token")
		return store.ConstellationGateway{}, false
	}
	if err != nil {
		internalError(w, "lookup constellation gateway", err)
		return store.ConstellationGateway{}, false
	}
	if gw.Disabled {
		writeError(w, http.StatusForbidden, "gateway is disabled on this hub")
		return store.ConstellationGateway{}, false
	}
	return gw, true
}

func (g *Gateway) heartbeatConstellation(w http.ResponseWriter, r *http.Request) {
	gw, ok := g.authConstellation(w, r)
	if !ok {
		return
	}
	var req ConstellationHeartbeatReq
	if !decodeJSON(w, r, constellationMaxHeartbeatBody, &req) {
		return
	}
	if req.Payload == "" || req.Signature == "" {
		writeError(w, http.StatusBadRequest, "payload and signature are required")
		return
	}
	if !VerifyConstellationPayload(gw.PublicKey, []byte(req.Payload), req.Signature) {
		writeError(w, http.StatusUnauthorized, "invalid heartbeat signature")
		return
	}
	var hb ConstellationHeartbeat
	if err := json.Unmarshal([]byte(req.Payload), &hb); err != nil {
		writeError(w, http.StatusBadRequest, "heartbeat payload must be valid JSON")
		return
	}
	if hb.GatewayID != gw.ID {
		writeError(w, http.StatusForbidden, "heartbeat gateway_id does not match enrolled gateway")
		return
	}
	now := g.now().UTC()
	hbTime := time.Unix(hb.Timestamp, 0).UTC()
	if skew := now.Sub(hbTime); skew < -constellationHeartbeatSkew || skew > constellationHeartbeatSkew {
		writeError(w, http.StatusBadRequest, "heartbeat timestamp is outside the allowed 5-minute window")
		return
	}
	name := clip(hb.Name)
	if name == "" {
		name = gw.Name
	}
	// The hub's steward approved the address, so a heartbeat may repeat it and never change it.
	moved := func() {
		writeError(w, http.StatusForbidden, "heartbeat public_url is not the address this hub approved for "+gw.ID+
			": the hub's steward moves a gateway with ct-gateway admin gateway-url")
	}
	if strings.TrimSpace(hb.PublicURL) != "" {
		validated, err := validConstellationURL(hb.PublicURL, g.allowHTTPConstellation())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if validated != gw.PublicURL {
			moved()
			return
		}
	}
	if err := checkCoords(hb.Lat, hb.Lon); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if hb.OnlineBoxes < 0 {
		hb.OnlineBoxes = 0
	}
	if hb.TotalBoxes < hb.OnlineBoxes {
		hb.TotalBoxes = hb.OnlineBoxes
	}
	if hb.Calls24h < 0 {
		hb.Calls24h = 0
	}
	if hb.Tokens24h < 0 {
		hb.Tokens24h = 0
	}
	hb.Name = name
	hb.PublicURL = gw.PublicURL
	hb.Location = clip(hb.Location)
	hb.Version = clip(hb.Version)
	hb.Capabilities = sanitizeCapabilities(hb.Capabilities)
	hb.Models = sanitizeModels(hb.Models)

	sctx := context.WithoutCancel(r.Context())
	cleanJSON, _ := json.Marshal(hb)
	if err := g.st.UpdateConstellationHeartbeat(
		sctx, gw.ID, hb.Name, hb.PublicURL, hb.Location, hb.OptInDashboard, hb.OpenToMembers,
		string(cleanJSON), req.Signature, now,
	); errors.Is(err, store.ErrGatewayAddress) { // the steward moved the gateway since authConstellation read it
		moved()
		return
	} else if err != nil {
		internalError(w, "update constellation heartbeat", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"id":               gw.ID,
		"opt_in_dashboard": hb.OptInDashboard,
		"status":           "online",
	})
}

func (g *Gateway) leaveConstellation(w http.ResponseWriter, r *http.Request) {
	gw, ok := g.authConstellation(w, r)
	if !ok {
		return
	}
	var req ConstellationLeaveReq
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, maxJSONBody, &req) {
			return
		}
	}
	sctx := context.WithoutCancel(r.Context())
	if req.Remove {
		if err := g.st.DeleteConstellationGateway(sctx, gw.ID); err != nil && !errors.Is(err, store.ErrNoRows) {
			internalError(w, "delete constellation gateway", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": gw.ID, "removed": true})
		return
	}
	if err := g.st.SetConstellationOptIn(sctx, gw.ID, false); err != nil {
		internalError(w, "opt out constellation gateway", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": gw.ID, "opt_in_dashboard": false})
}

func (g *Gateway) listConstellation(w http.ResponseWriter, r *http.Request) {
	view, err := g.constellationView(context.WithoutCancel(r.Context()))
	if err != nil {
		internalError(w, "list constellation", err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (g *Gateway) constellationView(ctx context.Context) (ConstellationView, error) {
	now := g.now().UTC()
	selfView, err := g.selfConstellationView(ctx, now)
	if err != nil {
		return ConstellationView{}, err
	}
	peers, err := g.st.ListConstellationGateways(ctx)
	if err != nil {
		return ConstellationView{}, err
	}
	entries := make([]ConstellationGatewayView, 0, 1+len(peers))
	entries = append(entries, selfView)
	onlineGateways := 1
	totalOnlineBoxes := selfView.OnlineBoxes
	for _, p := range peers {
		if p.Disabled || !p.OptInDashboard {
			continue
		}
		var hb ConstellationHeartbeat
		if p.HeartbeatJSON != "" {
			_ = json.Unmarshal([]byte(p.HeartbeatJSON), &hb)
		}
		if checkCoords(hb.Lat, hb.Lon) != nil {
			hb.Lat, hb.Lon = nil, nil
		}
		status := "offline"
		lastHB := ""
		if p.LastHeartbeatAt != nil {
			lastHB = p.LastHeartbeatAt.UTC().Format(time.RFC3339)
			if now.Sub(*p.LastHeartbeatAt) <= constellationOnlineWindow {
				status = "online"
			}
		}
		caps := sanitizeCapabilities(hb.Capabilities)
		models := sanitizeModels(hb.Models)
		onlineBoxes := hb.OnlineBoxes
		if status == "offline" {
			onlineBoxes = 0
		} else {
			onlineGateways++
			totalOnlineBoxes += onlineBoxes
		}
		entries = append(entries, ConstellationGatewayView{
			ID:            p.ID,
			Self:          false,
			Name:          p.Name,
			PublicURL:     p.PublicURL,
			Location:      p.Location,
			Lat:           hb.Lat,
			Lon:           hb.Lon,
			Status:        status,
			OpenToMembers: p.OpenToMembers,
			OnlineBoxes:   onlineBoxes,
			TotalBoxes:    hb.TotalBoxes,
			Capabilities:  caps,
			Models:        models,
			Calls24h:      hb.Calls24h,
			Tokens24h:     hb.Tokens24h,
			Version:       hb.Version,
			LastHeartbeat: lastHB,
		})
	}
	return ConstellationView{
		Hub:              selfView.Name,
		HubURL:           g.baseURL(),
		EnrollURL:        g.gatewayHostOrigin() + "/api/constellation/enroll",
		TotalGateways:    len(entries),
		OnlineGateways:   onlineGateways,
		TotalOnlineBoxes: totalOnlineBoxes,
		Gateways:         entries,
	}, nil
}

func (g *Gateway) selfConstellationView(ctx context.Context, now time.Time) (ConstellationGatewayView, error) {
	boxes, err := g.st.ListBoxes(ctx)
	if err != nil {
		return ConstellationGatewayView{}, err
	}
	var totalBoxes, onlineBoxes int
	disabled := map[string]bool{}
	capSet := map[string]bool{}
	modelSet := map[string]bool{}
	for _, b := range boxes {
		if b.Disabled {
			disabled[b.Name] = true
		}
		if b.Disabled || isTest(b.Name) {
			continue
		}
		totalBoxes++
		if g.hub.Online(b.Name) {
			onlineBoxes++
			if b.CardJSON != "" {
				var c proto.Card
				if json.Unmarshal([]byte(b.CardJSON), &c) == nil {
					for _, capName := range capabilitiesForCard(c) {
						capSet[capName] = true
					}
					for _, m := range c.Models {
						if m.Name != "" {
							modelSet[m.Name] = true
						}
					}
				}
			}
		}
	}
	caps := make([]string, 0, len(capSet))
	for c := range capSet {
		caps = append(caps, c)
	}
	models := make([]string, 0, len(modelSet))
	for m := range modelSet {
		models = append(models, m)
	}
	totals, err := g.st.LedgerTotalsSince(ctx, now.Add(-24*time.Hour), false)
	if err != nil {
		return ConstellationGatewayView{}, err
	}
	var calls24h int
	var tokens24h int64
	for _, t := range totals {
		if !isTest(t.Box) && !disabled[t.Box] {
			calls24h += t.Requests
			tokens24h += t.PromptTokens + t.CompletionTokens + t.EquivalentTokens
		}
	}
	place := g.gatewayPlaceNow(ctx)
	return ConstellationGatewayView{
		ID:            "self",
		Self:          true,
		Name:          g.gatewayNameNow(ctx),
		PublicURL:     g.baseURL(),
		Location:      place.Place,
		Lat:           place.Lat,
		Lon:           place.Lon,
		Status:        "online",
		OpenToMembers: true,
		OnlineBoxes:   onlineBoxes,
		TotalBoxes:    totalBoxes,
		Capabilities:  sanitizeCapabilities(caps),
		Models:        sanitizeModels(models),
		Calls24h:      calls24h,
		Tokens24h:     tokens24h,
		Version:       g.hub.LatestAgentVersion,
	}, nil
}
