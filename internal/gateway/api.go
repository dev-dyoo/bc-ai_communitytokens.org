package gateway

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	mathrand "math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

const (
	enrollTTL          = 10 * time.Minute // an enrollment code's life, and the box token window after Confirm
	sessionKeyTTL      = 24 * time.Hour   // a browser chat session key's life
	defaultKeyRate     = 5                // consumer keys per client address per hour, until admin key-rate
	maxJSONBody        = 64 << 10
	maxRedeemBody      = 1 << 20 // a redeem carries the machine's card
	maxNote            = 64      // runes kept of a display name or key label
	defaultLedgerLimit = 50
	maxLedgerLimit     = 500
	defaultEventLimit  = 50
	maxEventLimit      = 200
	statsTTL           = 2 * time.Second // /api/stats is computed at most once in this time
	cardAggTTL         = 2 * time.Second // a box's totals and connection history on /api/boxes/{name}, read once in this time
	ledgerTTL          = 2 * time.Second // the ledger's totals are read at most once in this time

	settingKeysPaused     = "keys_paused"           // "1" while admin pause-keys is on
	settingRequireVouch   = "require_vouch"         // "1" while admin require-vouch is on (Proxy.vouchRequired)
	settingToolsPaused    = "tools_paused"          // "1" while admin pause-tools is on
	settingKeyRate        = "key_rate"              // keys per address per hour, set by admin key-rate
	settingMaxTokens      = "max_tokens"            // the answer cap, set by admin max-tokens (Proxy.maxTokens)
	settingThinkingTokens = "thinking_tokens"       // the limit for a call that thinks, or "off", set by admin thinking-tokens (Proxy.chatLimits)
	settingPerMinute      = "rate_limit_per_minute" // calls per key per rolling minute, set by admin rate-limit
	settingPerDay         = "rate_limit_per_day"    // calls per key per rolling 24 hours, set by admin rate-limit
	settingHealthOrder    = "health_order"          // "0" while admin health-order is off (Gateway.orderPool)
	settingPoolTrial      = "pool_trial"            // the test of the pool's order as JSON, set by admin pool-trial (poolTrial)
	settingGatewayName    = "gateway_name"          // the community the gateway serves, set by admin gateway-name (Gateway.gatewayNameNow)
	settingGatewayPlace   = "gateway_place"         // the gateway's declared place as JSON, set by admin gateway-place (Gateway.gatewayPlaceNow)
	settingSiteOrigin     = "site_origin"           // the site's public URL, recorded by serve at each start (Gateway.RecordSite) for the admin command to name
	settingServedName     = "served_gateway_name"   // serve's --gateway-name, "" when it has none, recorded beside the site's URL (Gateway.RecordSite)
	settingAnalyticsID    = "analytics_id"          // the Google Analytics Measurement ID, set by admin analytics-id (Gateway.analyticsIDNow)
	settingDonateURL      = "donate_url"            // the Stripe payment link, set by admin donate-url (Gateway.donateLink)
	settingPageRoom       = "showcase_page_mib"     // the MiB that one publisher's showcase pages may hold, set by admin showcase-page-room (showcaseRoom)
	settingPageRoomAll    = "showcase_pages_mib"    // and those of the whole gateway
)

// Gateway is the public listener's top-level handler. Requests for the apex domain or www get the
// site: the enrollment and key APIs, cards, the ledger, downloads, the landing page, the messenger
// at /messenger and /agent/connect. Every other host is a box: GET / and /_/* are its messenger
// page (messenger.go), and everything else is served by the Proxy. Internal routes are served only
// by Internal, on a separate listener.
type Gateway struct {
	toolChecks []ToolCheck   // the rules a tool call passes before it is forwarded, set in NewGateway
	manifests  manifestCache // parsed plugin manifests by the hash of their stored text (manifestOf)

	Site  http.Handler // the landing page; nil answers 404
	Chat  http.Handler // the Public AI Messenger: its page at / and /messenger, its files at /_/{file}; nil answers 404
	DLDir string       // install.sh and the agent binaries, served at /install.sh and /dl/{file}; "" serves none

	// ShowcaseEntries says that this gateway takes the entries that makers send for the
	// showcase (entries.go). Without it the gateway refuses them and lists none.
	ShowcaseEntries bool

	// AlertDir is the folder through which the gateway mails the steward (mailbox.go); "" sends none.
	AlertDir string

	// scheme and port of the site's public URL, set by SetOrigin: the site is
	// scheme://<domain>[:port] and each box scheme://<box>.<domain>[:port]. "" is https, no port.
	scheme, port string
	alias        string     // a second host the site answers, set by SetAlias; "" is none (alias.go)
	defaultName  string     // the name until admin gateway-name sets one, set by SetDefaultName; "" is DefaultGatewayName
	donateURL    string     // a Stripe payment link, set by SetDonateURL; "" hides the page's Donate
	donateMu     sync.Mutex // held while the donate setting is read, so one read serves every request in capTTL
	donateAt     time.Time  // when donateSet was read; zero before the first read
	nameMu       sync.Mutex // held while the gateway_name setting is read, so one read serves every request in capTTL
	nameAt       time.Time  // when nameSet was read; zero before the first read
	nameSet      string     // the gateway_name setting as the settings table gave it at nameAt
	donateSet    string     // the donate_url setting as the settings table gave it at donateAt
	visitsMu     sync.Mutex // held while the analytics_id setting is read, so one read serves every page in capTTL
	visitsAt     time.Time  // when visitsID was read; zero before the first read
	visitsID     string     // the Measurement ID that visits count under, "" for none (visits.go)
	originsMu    sync.Mutex // held while the peers' addresses are read, so one read serves every dashboard in capTTL
	originsAt    time.Time  // when origins was read; zero before the first read
	origins      []string   // the peers the dashboard may read (peerOrigins)

	hub   *Hub
	proxy *Proxy
	// tallies is what the badge rules know of each box's counted calls (tallies.go).
	tallies callTallies
	nodes   *NodeHub // the Execution Node hub behind /exec/connect, set by SetNodes; nil serves neither route
	// nodeTurn counts the plugin tool calls that reached node choice, so each starts at the next
	// node in turn (toolchain.go).
	nodeTurn atomic.Uint64
	// st takes each request's context without its cancellation: a store call takes milliseconds and
	// runs to the end when the client leaves, so a write lands and a figure the cache keeps serves
	// the next reader.
	st                *store.Store
	now               func() time.Time
	mux               *http.ServeMux
	stats             statsCache
	board             statsCache // the leaderboard, cached as the stats are
	heroes            heroState  // what the lines of the front page's heroes rest on (heroes.go)
	cardAggs          cardAggCache
	banter            banterState        // ephemeral live mascot banter, in memory only
	showcase          showcaseState      // ephemeral community-built portfolios, in memory only
	rooms             roomState          // ephemeral co-creative group chat rooms, in memory only
	browserNodes      browserNodeState   // ephemeral vouched WebAssembly browser workers, in memory only
	replicaHealth     replicaHealthState // ephemeral per-(box, model) failover cooldowns, in memory only
	presence          presenceState      // which boxes' owners share that they are here, in memory only (presence.go)
	presenceRate      *rateWindow        // bounds turning that on and renewing it per box
	performance       perfState          // the boxes' scores and figures, read from the ledger in the background (box_score.go)
	random            func() float64     // the pool's draw, from 0 up to 1; tests replace it
	inviteRate        *rateWindow        // bounds the invites that owners ask for, per owner key id and per client address, and the enrollments one starts
	inviteReads       *rateWindow        // bounds the other requests about a box's invites, per owner key id
	ownerReenroll     *rateWindow        // bounds owner-key-only re-enrollment starts per owner key id
	roomReadIP        *rateWindow        // bounds Co-Create room reads per client address
	cover             coverMaker         // makes the served cover from the picture a maker sent: normalCover, and tests may replace it
	smallCovers       coverShelf         // the covers of live entries at half their size, for phones (entry_cover.go)
	drawn             drawnShelf         // the previews of shared links that stand for one box or one maker's entry (drawn.go)
	lost              lostState          // the page for an address that leads nowhere, ready to send (lost.go)
	shown             shownBoxes         // the computers that the front page shows, for the sitemap and for a hint on that page (sitemap.go)
	entryTries        *rateWindow        // bounds the entries sent for the showcase, the refused ones included, per key and per client address
	entrySends        openSends          // the entries being sent now
	steward           deskHolder         // the steward's desk on a host of its own (desk.go)
	entryBodyTime     time.Duration      // how long the body of an entry may take to arrive; tests shorten it
	inviteRequests    *inviteRequests    // what the limits on requests for an invite know, in memory only (invite_requests.go)
	enrollUninvitedIP *rateWindow        // bounds failed uninvited enrollment starts and failed leaves per client address
	trustedProxies    []netip.Prefix     // proxies in front of Caddy, whose word on who sent a request counts
	proxyNoticed      sync.Once          // says once that callers arrive under a proxy's address
	flood             *floodTable        // the calls each network address has left (hardening.go)
	open              openRequests       // the requests each network address has open (hardening.go)
	held              heldBytes          // the bytes of bodies and showcase pages in memory (hardening.go)
	pages             sharedPages        // the showcase pages that somebody reads (shared_pages.go)
	pieceWait         time.Duration      // how long a caller may take for a piece of a file or a page; tests shorten it
	packedAnswers     packedShelf        // the answers that went out under gzip last (packed_answers.go)
	wholeLedger       ledgerSums         // the ledger's totals, for whoever asks without a key
	bodyGrace         time.Duration      // how long a body may take before its size counts; tests shorten it
	ipRateMu          sync.Mutex         // held while the ip-rate setting is read
	ipRateAt          time.Time          // when it was last read
	ipRateSet         atomic.Int64       // the calls a minute that an address has
	disk              diskWatch          // the space left on the database's volume (disk_reserve.go)
}

// statsCache holds the last /api/stats body. Requests wait on mu while one computes, so each
// 2-second window computes once however many dashboards ask.
type statsCache struct {
	mu       sync.Mutex
	at       time.Time
	body     []byte
	computed int // computations so far, for tests
}

// NewGateway returns the gateway for h and p, sharing their store, clock and domain. The hub and
// the proxy check rule badges through it from then on.
func NewGateway(h *Hub, p *Proxy) *Gateway {
	g := &Gateway{
		hub: h, proxy: p, st: h.st, now: h.now, mux: http.NewServeMux(), toolChecks: baseToolChecks(),
		ownerReenroll:     newRateWindow(24 * time.Hour),
		inviteRate:        newRateWindow(24 * time.Hour),
		inviteReads:       newRateWindow(time.Minute),
		inviteRequests:    newInviteRequests(),
		random:            mathrand.Float64, // it spreads calls over boxes and guards no secret
		enrollUninvitedIP: newRateWindow(time.Minute),
		roomReadIP:        newRateWindow(time.Minute),
		entryTries:        newRateWindow(time.Minute),
		entryBodyTime:     entryBodyTime,
		cover:             normalCover,
		presenceRate:      newRateWindow(time.Minute),
		flood:             newFloodTable(floodAddresses),
		open:              openRequests{most: openPerNetwork},
		held:              heldBytes{most: heldMost},
		bodyGrace:         bodyGrace,
		pieceWait:         pieceWait,
		disk:              diskWatch{read: h.st.Disk},
	}
	g.ipRateSet.Store(DefaultIPRatePerMinute)
	h.checkBadges = g.checkBadges
	h.resumed = g.replicaHealth.clearBox
	h.pickHero = g.pickHero
	p.speed = func(box, model string) float64 { return g.performance.book.Load().of(box, model, proto.CapChat).speed }
	m := g.mux
	m.HandleFunc("POST /api/enroll/start", g.enrollStart)
	m.HandleFunc("POST /api/enroll/redeem", g.enrollRedeem)
	m.HandleFunc("GET /api/enroll/status", g.enrollStatus)
	m.HandleFunc("POST /api/enroll/confirm", g.enrollConfirm)
	m.HandleFunc("GET /api/enroll/token", g.enrollToken)
	m.HandleFunc("POST "+inviteRequestsPath, g.requestInvite)
	m.HandleFunc("POST /api/keys", g.issueKey)
	m.HandleFunc("GET /api/boxes", g.packs(g.listCards))
	m.HandleFunc("GET /api/boxes/{name}", g.packs(g.getCard))
	m.HandleFunc("GET /api/boxes/{name}/recommendations", g.boxRecommendations)
	m.HandleFunc("GET /api/boxes/{name}/performance", g.boxPerformance)
	m.HandleFunc("POST /api/recommend", g.postRecommend)
	m.HandleFunc("PATCH /api/boxes/{name}", g.updateBoxProfile)
	m.HandleFunc("POST /api/boxes/{name}/leave", g.leaveNetwork)
	m.HandleFunc("GET /api/boxes/{name}/invites", g.listInvites)
	m.HandleFunc("POST /api/boxes/{name}/invites", g.makeInvite)
	m.HandleFunc("DELETE /api/boxes/{name}/invites/{id}", g.takeBackInvite)
	m.HandleFunc("POST /api/presence", g.startPresence)
	m.HandleFunc("PUT /api/presence", g.renewPresence)
	m.HandleFunc("DELETE /api/presence", g.stopPresence)
	m.HandleFunc("GET /api/pool/order", g.poolOrder)
	m.HandleFunc("GET /api/ledger", g.packs(g.ledger))
	m.HandleFunc("GET /api/stats", g.packs(g.serveStats))
	m.HandleFunc("GET /api/banter", g.getBanter)
	m.HandleFunc("POST /api/banter", g.postBanter)
	m.HandleFunc("GET /api/showcase", g.packs(g.listShowcase))
	m.HandleFunc("POST /api/showcase", g.postShowcase)
	m.HandleFunc("GET /api/showcase/{id}/preview", g.previewShowcase)
	m.HandleFunc("GET /api/showcase/{id}/download", g.downloadShowcase)
	m.HandleFunc("GET /api/showcase/entries", g.packs(g.listEntries))
	m.HandleFunc("POST /api/showcase/entries", g.sendEntry)
	m.HandleFunc("PUT /api/showcase/entries/{name}", g.sendEntry)
	m.HandleFunc("DELETE /api/showcase/entries/{name}", g.removeEntry)
	m.HandleFunc("GET /api/showcase/entries/{name}/cover", g.entryCover)
	m.HandleFunc("GET /api/showcase/mine", g.myEntries)
	m.HandleFunc("POST /api/rooms", g.createRoom)
	m.HandleFunc("GET /api/rooms/{code}", g.getRoom)
	m.HandleFunc("POST /api/rooms/{code}/messages", g.postRoomMessage)
	m.HandleFunc("GET /api/rooms/{code}/stream", g.streamRoom)
	m.HandleFunc("GET /api/browser-nodes", g.listBrowserNodes)
	m.HandleFunc("POST /api/browser-nodes/session", g.postBrowserNodeSession)
	m.HandleFunc("GET /api/browser-nodes/{id}/v1/models", g.listBrowserNodeModels)
	m.HandleFunc("POST /api/browser-nodes/{id}/v1/chat/completions", g.proxyBrowserNodeChat)
	m.Handle("/mcp", g.newMCPHandler())
	m.HandleFunc("GET /api/activity", g.packs(g.activity))
	m.HandleFunc("GET /api/badges", g.packs(g.badgeLibrary))
	m.HandleFunc("GET /api/stickers", g.stickerLibrary)
	m.HandleFunc("GET /api/leaderboard", g.packs(g.serveLeaderboard))
	m.HandleFunc("GET /api/heroes", g.packs(g.serveHeroes))
	m.HandleFunc("GET /api/vouches", g.getVouches)
	m.HandleFunc("GET /api/vouches/mine", g.myVouches)
	m.HandleFunc("POST /api/vouches", g.addVouch)
	m.HandleFunc("POST /api/vouches/revoke", g.revokeVouch)
	m.HandleFunc("GET /api/site", g.siteInfo)
	m.HandleFunc("GET /api/constellation", g.packs(g.listConstellation))
	m.HandleFunc("POST /api/constellation/enroll", g.enrollConstellation)
	m.HandleFunc("POST /api/constellation/heartbeat", g.heartbeatConstellation)
	m.HandleFunc("POST /api/constellation/leave", g.leaveConstellation)
	m.HandleFunc("GET /{$}", g.home)
	m.HandleFunc("GET /showcase", g.showcaseShelves)
	m.HandleFunc("GET /showcase/{name}", g.showcaseEntry)
	m.HandleFunc("GET /showcase/{name}/preview.png", g.makerPreview)
	m.HandleFunc("GET /showcase/{name}/premiere", g.premiere)
	m.HandleFunc("GET /showcase/{name}/premiere.png", g.premierePreview)
	m.HandleFunc("GET /hero/{box}", g.heroPage)
	m.HandleFunc("GET /hero/{box}/preview.png", g.heroPreview)
	m.HandleFunc("GET /messenger", g.messenger)
	m.HandleFunc("GET /_/", g.messenger)
	m.HandleFunc("GET /_/visit", g.visitFrame)
	m.HandleFunc("GET /robots.txt", g.robots)
	m.HandleFunc("GET /sitemap.xml", g.sitemap)
	m.HandleFunc("GET /install.sh", g.installScript)
	m.HandleFunc("GET /dl/{file}", g.download)
	m.HandleFunc("/agent/connect", h.ServeAgent)
	m.HandleFunc("/agent/browser", g.serveBrowserAgent)
	m.HandleFunc("/exec/connect", g.serveNode)
	m.HandleFunc("GET /api/gateway-key", g.gatewayKey)
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeError(w, http.StatusNotFound, "not found") })
	m.HandleFunc("/internal/", http.NotFound) // never the site's, whatever the site serves
	m.HandleFunc("/", g.site)
	return g
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(g.baseURL(), "https://") {
		w.Header().Set("Strict-Transport-Security", "max-age=300")
	}
	if admitted, done := g.admit(w, r); admitted != nil {
		defer done()
		g.route(w, admitted)
	}
}

// route hands r to the host and the path it asks for.
func (g *Gateway) route(w http.ResponseWriter, r *http.Request) {
	if g.isDesk(r) {
		g.theDesk().ServeHTTP(w, r)
		return
	}
	if g.isGatewayHost(r) {
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			g.serveUnified(w, r)
			return
		}
		if r.URL.Path == "/api/constellation" || strings.HasPrefix(r.URL.Path, "/api/constellation/") {
			g.handleConstellationOnGatewayHost(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if !g.isApex(r) {
		if g.Chat != nil && isMessengerPath(r) {
			g.boxPage(w, r)
			return
		}
		g.proxy.ServeHTTP(w, r)
		return
	}
	if g.redirectAlias(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		g.serveUnified(w, r)
		return
	}
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	switch path := r.URL.Path; {
	case path == "/browser-node", path == "/browser-node-worker.js":
		hd.Set("Content-Security-Policy", g.browserNodeCSP())
	case path == "/dashboard":
		hd.Set("Content-Security-Policy", g.dashboardCSP(context.WithoutCancel(r.Context())))
	case path == "/showcase", strings.HasPrefix(path, "/showcase/"):
		hd.Set("Content-Security-Policy", g.csp()+"; frame-src 'self' "+liveAppURL)
	default:
		hd.Set("Content-Security-Policy", g.csp())
	}
	hd.Set("Referrer-Policy", "no-referrer")
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp" {
		w.Header().Set("Cache-Control", "no-store") // responses carry secrets shown once
	} else {
		r = g.counting(r)
	}
	g.mux.ServeHTTP(w, r)
}

// Internal is the handler for the internal listener (127.0.0.1:8081): Caddy's on-demand TLS ask.
// Caddy's proxied requests also arrive from 127.0.0.1, so this never shares the public listener.
func (g *Gateway) Internal() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /internal/tls-ask", g.tlsAsk)
	return m
}

// isGatewayHost reports whether r targets the unified gateway subdomain (gateway.<Domain>).
func (g *Gateway) isGatewayHost(r *http.Request) bool {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	return host == "gateway."+g.proxy.Domain
}

// isApex reports whether r is for the site: the apex domain, www or the alias. For local runs, an IP address
// or localhost is the site too, unless X-CT-Box names a box.
func (g *Gateway) isApex(r *http.Request) bool {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	if d := g.proxy.Domain; host == d || host == "www."+d || g.isAlias(r) {
		return true
	}
	return (net.ParseIP(host) != nil || host == "localhost") && r.Header.Get("X-CT-Box") == ""
}

func (g *Gateway) site(w http.ResponseWriter, r *http.Request) {
	if g.Site == nil {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/faq" {
		r = g.allowing(r)
	}
	g.Site.ServeHTTP(g.steady(w), web.Nowhere(web.At(r, g.baseURL()), g.notFound))
}

// allowing is r with the limits of a key, for a page that says them. While they cannot be read the page leaves
// them out.
func (g *Gateway) allowing(r *http.Request) *http.Request {
	perMin, perDay, err := g.proxy.rateLimits(context.WithoutCancel(r.Context()))
	if err != nil {
		log.Printf("rate limit setting: %v", err)
		return r
	}
	return web.Allowing(r, grouped(int64(perMin)), grouped(int64(perDay)))
}

// SetOrigin sets the site's public URL: http or https on the gateway's domain, with an optional
// port, as `ct-gateway serve --origin` gives it. Boxes are then served at
// scheme://<box>.<domain>[:port]; the install command, the boxes' allowed origin and the page's
// connect-src follow. A default port is dropped, as a browser's Origin header drops it.
func (g *Gateway) SetOrigin(origin string) error {
	bad := func(why string) error { return fmt.Errorf("origin %q: %s", origin, why) }
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil {
		return bad(err.Error())
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return bad("must start with https:// or http://")
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return bad("must be scheme://host[:port] with nothing after it")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host != g.proxy.Domain {
		return bad("its host must be the domain, " + g.proxy.Domain)
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return bad("port must be a number from 1 to 65535")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return bad("port must be a number from 1 to 65535")
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	g.scheme, g.port = scheme, port
	g.proxy.AllowOrigin = g.baseURL()
	return nil
}

// RecordSite stores the site's public URL and serve's --gateway-name, "" included, in the settings
// table. The admin command is another process, which has the database and none of serve's flags.
func (g *Gateway) RecordSite(ctx context.Context) error {
	if err := g.st.SetSetting(ctx, settingServedName, g.defaultName); err != nil {
		return err
	}
	return g.st.SetSetting(ctx, settingSiteOrigin, g.baseURL())
}

// hostURL is scheme://host[:port] on the site's scheme and port.
func (g *Gateway) hostURL(host string) string {
	scheme := g.scheme
	if scheme == "" {
		scheme = "https"
	}
	if g.port != "" {
		host = net.JoinHostPort(host, g.port)
	}
	return scheme + "://" + host
}

// baseURL is the site's public URL, used in the install command.
func (g *Gateway) baseURL() string { return g.hostURL(g.proxy.Domain) }

// boxURL is a box's public URL; its API is at boxURL + "/v1".
func (g *Gateway) boxURL(name string) string { return g.hostURL(name + "." + g.proxy.Domain) }

// liveAppURL is Box Fighters, the one app that the showcase and its page for each entry may show in a
// frame (ADR 0066). It is our own, runs on an address of its own, and holds no key of a visitor.
const liveAppURL = "https://fighters.app.communitytokens.org"

// csp is the site's Content-Security-Policy: every resource from the site itself, and calls to
// the boxes, which the page's Try it makes from the browser.
func (g *Gateway) csp() string { return g.cspWith(nil) }

// cspWith is csp with more origins the page may call. Each comes from validConstellationURL.
func (g *Gateway) cspWith(origins []string) string {
	connect := strings.Join(append([]string{"'self'", g.hostURL("*." + g.proxy.Domain)}, origins...), " ")
	return "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data: blob:; " +
		"media-src 'self' blob:; connect-src " + connect + "; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
}

// browserNodeCSP scopes WebAssembly instantiation ('wasm-unsafe-eval') and WebSocket / model weight
// fetches strictly to /browser-node so the rest of the site keeps its minimal CSP.
func (g *Gateway) browserNodeCSP() string {
	wsScheme := "wss://"
	if g.scheme == "http" {
		wsScheme = "ws://"
	}
	wsSelf := wsScheme + g.proxy.Domain
	if g.port != "" {
		wsSelf = wsScheme + net.JoinHostPort(g.proxy.Domain, g.port)
	}
	return "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; worker-src 'self' blob:; style-src 'self'; font-src 'self'; img-src 'self' data: blob:; " +
		"media-src 'self' blob:; connect-src 'self' blob: " + wsSelf + " https://huggingface.co https://*.huggingface.co https://hf.co https://*.hf.co https://raw.githubusercontent.com; " +
		"frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
}

// tlsAsk answers Caddy before it gets a certificate on demand: 200 for the apex, www, gateway, the alias,
// the steward's desk where there is one, and every enrolled box name (under <box>.<domain> or <box>.gateway.<domain>), 404 otherwise.
func (g *Gateway) tlsAsk(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("domain"))), ".")
	apex := g.proxy.Domain
	if d == apex || d == "www."+apex || d == "gateway."+apex || (g.alias != "" && d == g.alias) || g.ShowcaseEntries && d == g.deskHost() {
		w.WriteHeader(http.StatusOK)
		return
	}
	name := ""
	if sub, ok := strings.CutSuffix(d, ".gateway."+apex); ok {
		name = sub
	} else if sub, ok := strings.CutSuffix(d, "."+apex); ok {
		name = sub
	}
	if validBoxName(name) {
		_, err := g.st.GetBox(sctx, name)
		if err == nil {
			w.WriteHeader(http.StatusOK)
			return
		}
		if !errors.Is(err, store.ErrNoRows) {
			log.Printf("tls-ask: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
}

// Secrets are random bytes in lowercase base32 behind a prefix secret scanners can recognise.
const (
	prefixKey       = "ctk_"                // consumer and owner keys
	prefixToken     = "ctt_"                // box tokens
	prefixSecret    = "cts_"                // enrollment browser and redeem secrets
	prefixInvite    = "cti_"                // producer invites
	prefixNodeToken = proto.NodeTokenPrefix // Execution Node tokens (ADR 0023)
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func randomB32(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return strings.ToLower(b32.EncodeToString(b))
}

// newSecret is 32 random bytes (52 characters) behind prefix; an enrollment code has no prefix.
func newSecret(prefix string) string { return prefix + randomB32(32) }

// newKey is ctk_ plus 32 base32 characters (20 random bytes). Its label is the 6 after ctk_.
func newKey() string { return prefixKey + randomB32(20) }

func keyLabel(key string) string { return key[len(prefixKey) : len(prefixKey)+6] }

func newKeyID() string { return "key_" + randomB32(10) }

// secretOK compares a presented secret with a stored hash in constant time.
func secretOK(presented, storedHash string) bool {
	if presented == "" || storedHash == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashSecret(presented)), []byte(storedHash)) == 1
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decodeJSON reads a JSON body of at most limit bytes into v, or writes the error and returns false.
// Every state-changing apex POST reads its body here, so each one takes only Content-Type
// application/json (415 otherwise): another site's page can send a text/plain, form or multipart
// body without the browser asking first, while a JSON one needs a CORS preflight, which the apex
// never grants.
func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	return decodeJSONOr(w, r, limit, v, "request too large")
}

// decodeJSONOr is decodeJSON with the route's own words for a body over limit. A route that sets a
// read deadline gets 408 when the body misses it.
func decodeJSONOr(w http.ResponseWriter, r *http.Request, limit int64, v any, tooLarge string) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
	case errors.Is(err, errHeldFull):
		bodyFailed(w, err)
	case errors.Is(err, os.ErrDeadlineExceeded):
		writeError(w, http.StatusRequestTimeout, "the request took too long to arrive: try again")
	case err != nil:
		writeError(w, http.StatusBadRequest, "request body must be a JSON object")
	default:
		return true
	}
	return false
}

// internalError logs what failed and answers 500. Callers pass a constant for what, and store errors
// and encoding/json errors on cards the gateway decoded or stored for err, so the log holds no secret
// and no request text.
func internalError(w http.ResponseWriter, what string, err error) {
	log.Printf("%s: %v", what, err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// clip trims s and keeps at most maxNote runes.
func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxNote {
		s = string(r[:maxNote])
	}
	return s
}

// keyRate is the per-address keys an hour, from the database so admin key-rate applies live.
func (g *Gateway) keyRate(ctx context.Context) (int, error) {
	v, err := g.st.Setting(ctx, settingKeyRate)
	if err != nil || v == "" {
		return defaultKeyRate, err
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 1 {
		return n, nil
	}
	return defaultKeyRate, nil // a value that is not a whole number of 1 or more counts as unset
}

// issueKey issues a consumer key once the consumer accepts the notice. Limits: admin pause-keys,
// and key_rate keys an hour from one client address. The key keeps that address for the hour the
// limit counts, and the store blanks it after.
func (g *Gateway) issueKey(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	var req struct {
		Accept  bool   `json:"accept"`
		Label   string `json:"label"`
		Session bool   `json:"session"`
	}
	if !decodeJSON(w, r, maxJSONBody, &req) {
		return
	}
	if !req.Accept {
		writeError(w, http.StatusBadRequest, "accept the notice to get a key")
		return
	}
	paused, err := g.st.Setting(sctx, settingKeysPaused)
	if err != nil {
		internalError(w, "keys", err)
		return
	}
	if paused == "1" {
		writeError(w, http.StatusServiceUnavailable, "key issuance is paused")
		return
	}
	rate, err := g.keyRate(sctx)
	if err != nil {
		internalError(w, "keys", err)
		return
	}
	now := g.now()
	var exp *time.Time
	if req.Session {
		t := now.UTC().Truncate(time.Second).Add(sessionKeyTTL)
		exp = &t
	}
	key := newKey()
	k := store.Key{ID: newKeyID(), Label: keyLabel(key), Hash: hashSecret(key), CreatedAt: now, ExpiresAt: exp, IP: g.clientNetwork(r), Note: clip(req.Label)}
	ok, retryAt, err := g.st.InsertKeyLimitedRetry(sctx, k, now.Add(-store.KeyRateWindow), rate)
	if err != nil {
		internalError(w, "keys", err)
		return
	}
	if !ok {
		if retryAt.IsZero() {
			retryAt = now.UTC().Add(store.KeyRateWindow)
		}
		secs := int(math.Ceil(retryAt.Sub(now).Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		var resp struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			RetryAt string `json:"retry_at"`
		}
		resp.Error.Message = "key limit reached: " + strconv.Itoa(rate) + " keys an hour from one address"
		resp.RetryAt = retryAt.UTC().Format(time.RFC3339)
		writeJSON(w, http.StatusTooManyRequests, resp)
		return
	}
	resp := map[string]string{"key": key, "key_id": k.ID, "label": k.Label}
	if exp != nil {
		resp["expires_at"] = exp.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}

// Card JSON. The hostname (a machine id input), the engine's URL, ThinkOff and ThinkSwitch stay private.
type cardView struct {
	Name        string `json:"name"`
	NodeKind    string `json:"node_kind"` // "dedicated" for enrolled ct-agent boxes
	Address     string `json:"address"`
	APIBase     string `json:"api_base"`
	DisplayName string `json:"display_name"` // declared by the producer
	Description string `json:"description"`  // declared by the producer
	Status      string `json:"status"`       // the box's: online, paused or offline
	// NextChange is when the status changes next, as the agent said; null when unknown or offline.
	NextChange *time.Time `json:"next_change"`
	// Schedule is the weekly hours the producer set, on their computer's clock; null when they set none.
	Schedule *proto.ScheduleInfo `json:"schedule"`
	// EnrolledAt is when the box joined, as its row among the founding players has it. A box that
	// enrolls again keeps it.
	EnrolledAt time.Time `json:"enrolled_at"`
	// OwnerStatus is what the box's owner shares of themselves now, online or away, and left out when
	// they share nothing (ADR 0070). The MCP tools leave it out always.
	OwnerStatus  string       `json:"owner_status,omitempty"`
	LastSeen     *time.Time   `json:"last_seen"`
	HoursOnline  float64      `json:"hours_online"`
	Queue        int          `json:"queue"`
	InFlight     int          `json:"in_flight"`
	Location     string       `json:"location"`     // declared by the producer at enrollment; "" when none
	Slots        int          `json:"slots"`        // requests the box serves at once; in_flight of slots are in use
	Hardware     hardwareView `json:"hardware"`     // detected by the agent
	Engine       engineView   `json:"engine"`       // detected by the agent
	Models       []modelView  `json:"models"`       // detected from the engine
	Capabilities []string     `json:"capabilities"` // OpenAI endpoints detected on the engine; empty from older agents
	// AllowTools is the producer's opt-in for client-side tool calls, left out for agents before 0.1.8.
	AllowTools       *bool         `json:"allow_tools,omitempty"`
	Vouches          int           `json:"vouches"`           // active vouches, the steward's included (store.CountActiveVouches)
	VouchedOnly      bool          `json:"vouched_only"`      // producer restricts callers to vouched keys or box owners
	Usage            totalsView    `json:"usage"`             // from the ledger: 2xx rows since the box was created
	Badges           []badgeView   `json:"badges"`            // the badges the box holds, in award order; none on a test box's card
	ModalityStickers []stickerView `json:"modality_stickers"` // live capability stickers derived from Capabilities (older agents default to text)
	Test             bool          `json:"test"`
}

// stickerView is one modality sticker on /api/stickers and on a box's card.
type stickerView struct {
	ID           string   `json:"id"`
	Modality     string   `json:"modality"`
	Label        string   `json:"label"`
	Alt          string   `json:"alt"`
	Description  string   `json:"description"`
	Capabilities []string `json:"capabilities"`
	Image        string   `json:"image"`
	Image2x      string   `json:"image_2x"`
	Image4x      string   `json:"image_4x"`
}

func stickerViewOf(s badges.Sticker) stickerView {
	return stickerView{
		ID:           s.ID,
		Modality:     s.Modality,
		Label:        s.Label,
		Alt:          s.Alt,
		Description:  s.Description,
		Capabilities: s.Capabilities,
		Image:        badgeImage(s.ID, ""),
		Image2x:      badgeImage(s.ID, "@2x"),
		Image4x:      badgeImage(s.ID, "@4x"),
	}
}

func stickerViews(caps []string) []stickerView {
	all := badges.StickersForCapabilities(caps)
	out := make([]stickerView, 0, len(all))
	for _, s := range all {
		out = append(out, stickerViewOf(s))
	}
	return out
}

// badgeView is a badge a box holds, on its card: the badge, how it is earned, when it was
// awarded, and its 88×31 image with the 2× beside it.
type badgeView struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	HowEarned string    `json:"how_earned"`
	AwardedAt time.Time `json:"awarded_at"`
	Image     string    `json:"image"`
	Image2x   string    `json:"image_2x"`
	// ShowOrder is the badge's place when a page has room for a few (badges.ShowOrder).
	ShowOrder int `json:"show_order"`
}

// badgeImage is where web/ serves a badge's image at a scale: "" for 88×31, "@2x" or "@4x".
func badgeImage(id, scale string) string { return "/img/badges/" + id + scale + ".png" }

// badgeViews is the card's list of box's awards as: in their order, each badge the manifest still
// lists. A test box's card lists none: the rules award test boxes as any other, and the pages show
// none of them.
func badgeViews(box string, as []store.Award) []badgeView {
	out := []badgeView{}
	if isTest(box) {
		return out
	}
	for _, a := range as {
		b, ok := badges.Get(a.Badge)
		if !ok {
			continue
		}
		out = append(out, badgeView{ID: b.ID, Label: b.Label, HowEarned: b.HowEarned, AwardedAt: a.AwardedAt.UTC(),
			Image: badgeImage(b.ID, ""), Image2x: badgeImage(b.ID, "@2x"), ShowOrder: badges.ShowOrder(b.ID)})
	}
	return out
}

type hardwareView struct {
	Chip     string `json:"chip"`
	MemoryGB int    `json:"memory_gb"`
	GPU      string `json:"gpu"`
	GPUCores *int   `json:"gpu_cores"` // nil (JSON null) when undetected, such as on Linux/NVIDIA
	OS       string `json:"os"`
	Arch     string `json:"arch"`
}

type engineView struct {
	Name string `json:"name"`
}

type modelView struct {
	Name          string `json:"name"`
	Parameters    string `json:"parameters"`
	Quantization  string `json:"quantization"`
	ContextLength int    `json:"context_length"`
	ContextLabel  string `json:"context_label"` // "served" or "model maximum"; empty from an agent older than 8b
}

// totalsView counts served requests (2xx rows), engine-reported tokens, media units (images,
// videos, audio seconds, and the characters of speech whose audio length the gateway cannot read),
// and disclosed equivalent tokens for media rows.
type totalsView struct {
	Box              string  `json:"box,omitempty"`
	Requests         int     `json:"requests_served"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Tokens           int64   `json:"tokens_served"`
	Images           int64   `json:"images_generated,omitempty"`
	Videos           int64   `json:"videos_generated,omitempty"`
	AudioSeconds     float64 `json:"audio_seconds,omitempty"`
	SpeechCharacters int64   `json:"speech_characters,omitempty"`
	EquivalentTokens int64   `json:"equivalent_tokens,omitempty"`
}

func totalsOf(t store.Totals) totalsView {
	return totalsView{
		Box:              t.Box,
		Requests:         t.Requests,
		PromptTokens:     t.PromptTokens,
		CompletionTokens: t.CompletionTokens,
		Tokens:           t.PromptTokens + t.CompletionTokens,
		Images:           t.Images,
		Videos:           t.Videos,
		AudioSeconds:     store.RoundTenth(t.AudioSeconds),
		SpeechCharacters: t.SpeechCharacters,
		EquivalentTokens: t.EquivalentTokens,
	}
}

// The largest hardware figures a card may report. The agent reads memory from the system and GPU
// cores from macOS (80 on the largest Apple chip); a figure past these came from a modified agent.
const (
	maxMemoryGB     = 16384 // 16 TB
	maxGPUCores     = 1024
	maxGPUsPerBox   = 16
	maxVRAMGBPerGPU = 1024
)

var (
	gpuCountPrefixRE = regexp.MustCompile(`^(\d+)\s*[×xX]\s+`)
	gpuVRAMGBRE      = regexp.MustCompile(`\((\d+)\s*GB\)\s*$`)
)

// plausibleHardware is h with a memory or GPU core figure outside 1 to its maximum set to 0, which
// the pages show blank and the shared totals add as nothing.
func plausibleHardware(h proto.Hardware) proto.Hardware {
	if h.MemoryGB < 0 || h.MemoryGB > maxMemoryGB {
		h.MemoryGB = 0
	}
	if h.GPUCores < 0 || h.GPUCores > maxGPUCores {
		h.GPUCores = 0
	}
	return h
}

// countHardwareGPUs counts GPUs and discrete GPU VRAM (GB) reported by a card across Apple
// Silicon and Linux/NVIDIA rigs, rejecting implausible counts so spoofed cards cannot distort
// dashboard totals.
func countHardwareGPUs(h proto.Hardware) (gpus, vramGB int) {
	h = plausibleHardware(h)
	if h.GPUCount > 0 && h.GPUCount <= maxGPUsPerBox && h.GPUVRAMGB >= 0 && h.GPUVRAMGB <= h.GPUCount*maxVRAMGBPerGPU {
		return h.GPUCount, h.GPUVRAMGB
	}
	raw := strings.TrimSpace(h.GPU)
	if raw == "" {
		if h.GPUCores > 0 {
			return 1, 0
		}
		return 0, 0
	}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		n := 1
		if m := gpuCountPrefixRE.FindStringSubmatch(entry); len(m) == 2 {
			parsed, err := strconv.Atoi(m[1])
			if err != nil || parsed <= 0 || parsed > maxGPUsPerBox {
				return 0, 0
			}
			n = parsed
		}
		vram := 0
		if m := gpuVRAMGBRE.FindStringSubmatch(entry); len(m) == 2 {
			parsed, err := strconv.Atoi(m[1])
			if err != nil || parsed < 0 || parsed > maxVRAMGBPerGPU {
				return 0, 0
			}
			vram = parsed
		}
		gpus += n
		vramGB += n * vram
		if gpus > maxGPUsPerBox {
			return 0, 0
		}
	}
	return gpus, vramGB
}

// hardwareOf is the card's hardware block. A card stored before the hub checked its figures, or
// the machine an enrollment redeemed with, is held to plausibleHardware here too.
func hardwareOf(h proto.Hardware) hardwareView {
	h = plausibleHardware(h)
	var cores *int
	if h.GPUCores > 0 {
		c := h.GPUCores
		cores = &c
	}
	return hardwareView{Chip: h.Chip, MemoryGB: h.MemoryGB, GPU: h.GPU, GPUCores: cores, OS: osFamily(h.OS), Arch: h.Arch}
}

func modelsOf(ms []proto.Model) []modelView {
	out := make([]modelView, 0, len(ms))
	for _, m := range ms {
		label := m.ContextLabel
		if label != "served" && label != "model maximum" { // the agent's two words, nothing else on the page
			label = ""
		}
		out = append(out, modelView{Name: m.Name, Parameters: m.Parameters, Quantization: m.Quantization,
			ContextLength: m.ContextLength, ContextLabel: label})
	}
	return out
}

func capabilitiesOf(caps []string) []string {
	out := proto.NormalizeCapabilities(caps)
	if out == nil {
		return []string{}
	}
	return out
}

// capabilitiesForCard normalizes a box's reported capabilities and strips false media endpoints
// emitted by pre-fix agents probing engines whose global JSON body parser answers 415 on every
// POST path (such as LM Studio, which serves chat and models only).
func capabilitiesForCard(c proto.Card) []string {
	caps := capabilitiesOf(c.Capabilities)
	if strings.EqualFold(strings.TrimSpace(c.Engine.Name), "LM Studio") {
		out := make([]string, 0, len(caps))
		for _, name := range caps {
			if name == proto.CapChat {
				out = append(out, name)
			}
		}
		return out
	}
	return caps
}

// allowToolsSince is the first agent version whose hello card reports allow_tools (ADR 0012).
var allowToolsSince = [3]int{0, 1, 8}

// allowToolsOf is the allow_tools a view shows for card c: the agent's report from 0.1.8 on, and
// nil, which leaves the field out, for an older agent or a version it cannot read. An older agent
// sends no allow_tools and enforces no tool policy, so false would misstate its box.
func allowToolsOf(c proto.Card) *bool {
	if !versionAtLeast(c.AgentVersion, allowToolsSince) {
		return nil
	}
	allow := c.AllowTools
	return &allow
}

// versionAtLeast reports whether v, a MAJOR.MINOR.PATCH version of digits, is min or later. A
// version in another form is not.
func versionAtLeast(v string, min [3]int) bool {
	parts := strings.Split(v, ".")
	if len(parts) != len(min) {
		return false
	}
	var got [3]int
	for i, p := range parts {
		if p == "" || strings.Trim(p, "0123456789") != "" {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return false
		}
		got[i] = n
	}
	for i := range got {
		if got[i] != min[i] {
			return got[i] > min[i]
		}
	}
	return true
}

func isTest(box string) bool { return strings.HasPrefix(box, "test-") }

// cards returns the cards of the enabled boxes keep accepts, online first, then by name.
func (g *Gateway) cards(ctx context.Context, keep func(store.Box) bool) ([]cardView, error) {
	boxes, err := g.st.ListBoxes(ctx)
	if err != nil {
		return nil, err
	}
	aggs, err := g.cardAggsAll(ctx)
	if err != nil {
		return nil, err
	}
	out := []cardView{}
	for _, b := range boxes {
		if b.Disabled || !keep(b) {
			continue
		}
		out = append(out, g.card(b, aggs[b.Name])) // a box enrolled since the read has none yet
	}
	slices.SortStableFunc(out, func(a, b cardView) int {
		if (a.Status == statusOnline) != (b.Status == statusOnline) {
			if a.Status == statusOnline {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// listCards serves the cards; test boxes only with include_test=1. The boxes' rows are read on
// each request, and their ledger totals, connection histories and badges through cardAggs,
// together, at most once every 2 seconds. A page on any site may read the list, without
// credentials: it is public, and another gateway's dashboard draws it on its map (ADR 0060).
func (g *Gateway) listCards(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	withTest := includeTest(r)
	cs, err := g.cards(sctx, func(b store.Box) bool { return withTest || !isTest(b.Name) })
	if err != nil {
		internalError(w, "cards", err)
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

// sentCard is the latest card b's agent sent, empty when it sent none or the stored one does not read.
func sentCard(b store.Box) proto.Card {
	var c proto.Card
	if b.CardJSON != "" {
		if err := json.Unmarshal([]byte(b.CardJSON), &c); err != nil {
			log.Printf("box %s: card: %v", b.Name, err)
		}
	}
	return c
}

// cardOf is b's card: what the producer declared and the agent detected, from b; the ledger
// totals t, connection history cs and badge awards as; and from the hub, its status, its calls in
// flight and waiting, and when it was last seen.
func (g *Gateway) cardOf(b store.Box, t store.Totals, cs store.ConnStats, as []store.Award) cardView {
	c := sentCard(b)
	caps := capabilitiesForCard(c)
	v := cardView{Name: b.Name, NodeKind: nodeKindDedicated, Address: g.boxURL(b.Name), APIBase: g.boxURL(b.Name) + "/v1",
		DisplayName: b.DisplayName, Description: b.Description, Location: b.Location, Slots: g.hub.slotsFor(b.Name),
		EnrolledAt:  b.CreatedAt.UTC(),
		HoursOnline: math.Round(cs.Online.Hours()*100) / 100, Queue: g.hub.Queue(b.Name),
		InFlight: g.hub.running(b.Name), Hardware: hardwareOf(c.Hardware),
		Engine: engineView{Name: c.Engine.Name}, Models: modelsOf(c.Models),
		Capabilities: caps, AllowTools: allowToolsOf(c), VouchedOnly: c.VouchedOnly, Schedule: c.Schedule,
		Usage: totalsOf(t), Badges: badgeViews(b.Name, as), ModalityStickers: stickerViews(caps), Test: isTest(b.Name)}
	v.Usage.Box = ""
	v.Status, v.NextChange = g.hub.state(b.Name)
	if v.Status != statusOffline {
		if seen := g.hub.lastSeen(b.Name); !seen.IsZero() {
			seen = seen.UTC()
			v.LastSeen = &seen
		}
	} else {
		v.LastSeen = cs.Disconnected
	}
	return v
}

// getCard serves one box's card, a test box's too. It reads that box alone: its row by name each
// time, so what was declared, the models and the status are current, and its ledger totals,
// connection history and badges through cardAggs, at most once every 2 seconds.
func (g *Gateway) getCard(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	b, err := g.st.GetBox(sctx, r.PathValue("name"))
	if errors.Is(err, store.ErrNoRows) || (err == nil && b.Disabled) {
		writeError(w, http.StatusNotFound, "unknown box")
		return
	}
	if err != nil {
		internalError(w, "card", err)
		return
	}
	agg, err := g.cardAgg(sctx, b.Name)
	if err != nil {
		internalError(w, "card", err)
		return
	}
	writeJSON(w, http.StatusOK, g.card(b, agg))
}

// card is b's card from its row now and agg, its ledger totals, connection history, badges and
// vouches as read.
func (g *Gateway) card(b store.Box, agg cardAgg) cardView {
	cs := agg.conns
	if agg.online && !g.hub.Online(b.Name) && !agg.seen.IsZero() {
		// Gone since the history was read, which has no disconnect yet: last seen at the
		// heartbeat the hub had then.
		seen := agg.seen
		cs.Disconnected = &seen
	}
	v := g.cardOf(b, agg.totals, cs, agg.awards)
	v.Vouches = agg.vouches
	v.OwnerStatus = g.presence.status(b.Name, b.OwnerKeyID, g.now()) // read each time, so a stop shows at once
	if g.hub.Online(b.Name) {
		v.VouchedOnly = g.hub.vouchedOnly(b.Name)
	}
	return v
}

// cardAggCache holds the parts of a card read from whole tables: a box's ledger totals, its
// connection history and its badges. Requests wait on mu while one reads, so a room of phones on
// /messenger polling one box, or of dashboards polling the list, reads them once every 2 seconds.
// One box's are read alone for /api/boxes/{name}; entries older than that are dropped at each
// read, so the map holds only boxes asked for in the last 2 seconds. Every box's are read together
// for /api/boxes.
type cardAggCache struct {
	mu       sync.Mutex
	boxes    map[string]cardAgg // one box's, for /api/boxes/{name}
	computed int                // one-box reads so far, for tests
	all      map[string]cardAgg // every box's, for /api/boxes
	allAt    time.Time          // when all was read
	allReads int                // every-box reads so far, for tests
}

type cardAgg struct {
	at      time.Time
	totals  store.Totals
	conns   store.ConnStats
	awards  []store.Award // live awards, in award order
	vouches int           // active peer vouches for this box
	online  bool          // the box was online when this was read
	seen    time.Time     // and the hub had last heard from it then
}

func (g *Gateway) invalidateCardAgg(box string) {
	c := &g.cardAggs
	c.mu.Lock()
	delete(c.boxes, box)
	c.all = nil
	c.mu.Unlock()
}

// cardAgg returns box's cached totals, connection history and awards, reading them when they are
// older than cardAggTTL.
func (g *Gateway) cardAgg(ctx context.Context, box string) (cardAgg, error) {
	c := &g.cardAggs
	c.mu.Lock()
	defer c.mu.Unlock()
	now := g.now()
	fresh := func(a cardAgg) bool { return !now.Before(a.at) && now.Sub(a.at) < cardAggTTL }
	if a, ok := c.boxes[box]; ok && fresh(a) {
		return a, nil
	}
	a := cardAgg{at: now, online: g.hub.Online(box), seen: g.hub.lastSeen(box).UTC()}
	var err error
	if a.totals, err = g.st.BoxTotal(ctx, box); err != nil {
		return a, err
	}
	if a.conns, err = g.st.BoxConnStats(ctx, box, now); err != nil {
		return a, err
	}
	if a.awards, err = g.st.Awards(ctx, box); err != nil {
		return a, err
	}
	if a.vouches, err = g.st.CountActiveVouches(ctx, store.VouchSubjectBox, box); err != nil {
		return a, err
	}
	if c.boxes == nil {
		c.boxes = map[string]cardAgg{}
	}
	maps.DeleteFunc(c.boxes, func(_ string, old cardAgg) bool { return !fresh(old) })
	c.boxes[box] = a
	c.computed++
	return a, nil
}

// cardAggsAll returns every box's totals, connection history and awards, by box, reading them
// together when they are older than cardAggTTL. The map it returns is never changed afterwards: a
// later read makes a new one.
func (g *Gateway) cardAggsAll(ctx context.Context) (map[string]cardAgg, error) {
	c := &g.cardAggs
	c.mu.Lock()
	defer c.mu.Unlock()
	now := g.now()
	if c.all != nil && !now.Before(c.allAt) && now.Sub(c.allAt) < cardAggTTL {
		return c.all, nil
	}
	totals, err := g.st.BoxTotals(ctx)
	if err != nil {
		return nil, err
	}
	conns, err := g.st.ConnectionStats(ctx, now)
	if err != nil {
		return nil, err
	}
	awards, err := g.st.AwardsAll(ctx)
	if err != nil {
		return nil, err
	}
	vouches, err := g.st.BoxVouchCountsAll(ctx)
	if err != nil {
		return nil, err
	}
	all := map[string]cardAgg{}
	for name, t := range totals {
		a := all[name]
		a.totals = t
		all[name] = a
	}
	for name, cs := range conns { // a box that has only ever been paused is here once it leaves
		a := all[name]
		a.conns = cs
		all[name] = a
	}
	for name, as := range awards { // a box can hold badges with no call or connection, from Confirm or an admin
		a := all[name]
		a.awards = as
		all[name] = a
	}
	for name, n := range vouches {
		a := all[name]
		a.vouches = n
		all[name] = a
	}
	for name, a := range all {
		a.at, a.online, a.seen = now, g.hub.Online(name), g.hub.lastSeen(name).UTC()
		all[name] = a
	}
	c.all, c.allAt = all, now
	c.allReads++
	return all, nil
}

func includeTest(r *http.Request) bool {
	v := r.URL.Query().Get("include_test")
	return v == "1" || v == "true"
}

// ledgerRowView is one public ledger row: counts and timings, never text, and the key's label.
type ledgerRowView struct {
	ID               string    `json:"id"`
	TS               time.Time `json:"ts"`
	Box              string    `json:"box"`
	Model            string    `json:"model"`
	Key              string    `json:"key"`
	PromptTokens     *int      `json:"prompt_tokens"`
	CompletionTokens *int      `json:"completion_tokens"`
	TTFTMS           *int      `json:"ttft_ms_including_queue"` // from arrival at the gateway
	DurationMS       int       `json:"duration_ms"`
	Status           int       `json:"status"`
	Test             bool      `json:"test"`
	MediaKind        string    `json:"media_kind,omitempty"`
	MediaUnit        string    `json:"media_unit,omitempty"`
	MediaQty         *float64  `json:"media_qty,omitempty"`
	EquivalentTokens *int      `json:"equivalent_tokens,omitempty"`
}

// ledgerSums holds the ledger's totals, for the answers that need no key: each is read at most
// once in ledgerTTL, however many ask. Whoever comes during a read waits for it.
type ledgerSums struct {
	totals, withTest, day lately[[]store.Totals]
	reads                 atomic.Int64 // so far, for tests
}

type lately[T any] struct {
	mu sync.Mutex
	at time.Time
	v  T
}

func (l *lately[T]) get(now func() time.Time, read func() (T, error)) (T, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if age := now().Sub(l.at); !l.at.IsZero() && age >= 0 && age < ledgerTTL {
		return l.v, nil
	}
	v, err := read()
	if err == nil {
		l.v, l.at = v, now()
	}
	return v, err
}

// ledgerTotals is the store's LedgerTotals, at most ledgerTTL old. Callers leave the slice as it is.
func (g *Gateway) ledgerTotals(ctx context.Context, withTest bool) ([]store.Totals, error) {
	s := &g.wholeLedger.totals
	if withTest {
		s = &g.wholeLedger.withTest
	}
	return s.get(g.now, func() ([]store.Totals, error) {
		g.wholeLedger.reads.Add(1)
		return g.st.LedgerTotals(ctx, withTest)
	})
}

// dayTotals is the totals of the last 24 hours, at most ledgerTTL old.
func (g *Gateway) dayTotals(ctx context.Context, now time.Time) ([]store.Totals, error) {
	return g.wholeLedger.day.get(g.now, func() ([]store.Totals, error) {
		g.wholeLedger.reads.Add(1)
		return g.st.LedgerTotalsSince(ctx, now.Add(-24*time.Hour), false)
	})
}

// ledger serves the newest rows (limit, default 50) and totals per box. Every call a box answered,
// and every call to an offline box, has a row with its status; a call the proxy refuses before
// that (rate limit, disabled box, a body it cannot pass on) has none. Totals count only 2xx rows.
// Test boxes only with include_test=1.
func (g *Gateway) ledger(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	limit := defaultLedgerLimit
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, maxLedgerLimit)
	}
	withTest := includeTest(r)
	rows, err := g.st.LedgerRows(sctx, limit, withTest)
	if err != nil {
		internalError(w, "ledger", err)
		return
	}
	totals, err := g.ledgerTotals(sctx, withTest)
	if err != nil {
		internalError(w, "ledger", err)
		return
	}
	var resp struct {
		EquivalentFormula store.EquivalentFormula `json:"equivalent_formula"`
		Rows              []ledgerRowView         `json:"rows"`
		Totals            struct {
			All   totalsView   `json:"all"`
			Boxes []totalsView `json:"boxes"`
		} `json:"totals"`
	}
	resp.EquivalentFormula = store.CurrentEquivalentFormula()
	resp.Rows = make([]ledgerRowView, 0, len(rows))
	for _, u := range rows {
		resp.Rows = append(resp.Rows, ledgerRowView{ID: u.ID, TS: u.TS, Box: u.Box, Model: u.Model, Key: u.KeyLabel,
			PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, TTFTMS: u.TTFTMS,
			DurationMS: u.DurationMS, Status: u.Status, Test: u.Test,
			MediaKind: u.MediaKind, MediaUnit: u.MediaUnit, MediaQty: u.MediaQty, EquivalentTokens: u.EquivalentTokens})
	}
	resp.Totals.Boxes = make([]totalsView, 0, len(totals))
	var all store.Totals
	for _, t := range totals {
		resp.Totals.Boxes = append(resp.Totals.Boxes, totalsOf(t))
		all.Requests += t.Requests
		all.PromptTokens += t.PromptTokens
		all.CompletionTokens += t.CompletionTokens
		all.Images += t.Images
		all.Videos += t.Videos
		all.AudioSeconds += t.AudioSeconds
		all.SpeechCharacters += t.SpeechCharacters
		all.EquivalentTokens += t.EquivalentTokens
	}
	resp.Totals.All = totalsOf(all)
	writeJSON(w, http.StatusOK, resp)
}

var dlName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func (g *Gateway) installScript(w http.ResponseWriter, r *http.Request) {
	g.serveFile(w, r, "install.sh")
}

func (g *Gateway) download(w http.ResponseWriter, r *http.Request) {
	g.serveFile(w, r, r.PathValue("file"))
}

// serveFile serves one regular file from DLDir. The name is one path element (the mux hands over
// "../x" for /dl/..%2Fx, so it is checked here), and os.Root refuses anything, symlinks included,
// that resolves outside the directory.
func (g *Gateway) serveFile(w http.ResponseWriter, r *http.Request, name string) {
	if g.DLDir == "" || !dlName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(g.DLDir)
	if err != nil {
		log.Printf("downloads: %v", err)
		http.NotFound(w, r)
		return
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	ct := "application/octet-stream"
	if strings.HasSuffix(name, ".sh") || strings.HasSuffix(name, ".txt") ||
		name == "SHA256SUMS" || name == "LICENSE" || name == "THIRD_PARTY_NOTICES" {
		ct = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	if g.hub != nil {
		if rel := g.hub.agentReleaseLabel(); rel != "" {
			w.Header().Set("X-CT-Agent-Version", rel)
		}
	}
	http.ServeContent(g.steady(w), r, name, fi.ModTime(), f)
}

// SetDonateURL sets the Stripe payment link GET /api/site gives the page, as `ct-gateway serve
// --donate-url` passes it; "" leaves the page without a Donate link. The link is the value while
// admin donate-url has set nothing; a setting overrides it.
func (g *Gateway) SetDonateURL(link string) error {
	if link != "" {
		if err := checkDonateURL(link); err != nil {
			return err
		}
	}
	g.donateURL = link
	return nil
}

// donateLinkNow is the donate link the pages get: admin donate-url's setting, or the --donate-url
// flag's value while the setting is unset, unreadable or holds a link the checks refuse. It reads
// the database at most once in capTTL, so a change applies within capTTL.
func (g *Gateway) donateLinkNow(ctx context.Context) (string, error) {
	g.donateMu.Lock()
	defer g.donateMu.Unlock()
	now := g.now()
	if age := now.Sub(g.donateAt); g.donateAt.IsZero() || age < 0 || age >= capTTL {
		v, err := g.st.Setting(ctx, settingDonateURL)
		if err != nil {
			// The flag's link answers, and the next read waits a full capTTL so an outage does
			// not make every request retry under donateMu.
			log.Printf("donate_url setting: %v", err)
			v = ""
		}
		g.donateSet, g.donateAt = v, now
	}
	if g.donateSet != "" && checkDonateURL(g.donateSet) == nil {
		return g.donateSet, nil
	}
	return g.donateURL, nil
}

// donateLink is the pages' DONATE_RE (web/chat/messenger.js, and 7d's common.js): https, the host
// buy.stripe.com or donate.stripe.com, and a path of letters, digits, _, - and /. The gateway takes
// exactly the links a page will show.
var donateLink = regexp.MustCompile(`^https://(buy|donate)\.stripe\.com/[A-Za-z0-9_/-]+$`)

// checkDonateURL accepts a Stripe payment link only, as donateLink describes it. A query string or
// a fragment is refused with its own message: it would ride on every visitor's link (a prefilled
// email, a reference), so the link goes up as Stripe gives it.
func checkDonateURL(link string) error {
	if strings.ContainsAny(link, "?#") {
		return fmt.Errorf("donate URL %q: must have no query string or fragment (nothing from ? or #)", link)
	}
	if !donateLink.MatchString(link) {
		//nolint:staticcheck // ST1005: the message ends with the link shape the operator types, dots included
		return fmt.Errorf("donate URL %q: must be a Stripe payment link, https://buy.stripe.com/... or https://donate.stripe.com/...", link)
	}
	return nil
}

// siteInfo gives the page the operator's settings: the donate link, "" when unset, and the answer
// cap, which the messenger names when an answer stops at it.
func (g *Gateway) siteInfo(w http.ResponseWriter, r *http.Request) {
	n, err := g.proxy.maxTokens(context.WithoutCancel(r.Context())) // store calls run to the end (Gateway.st)
	if err != nil {
		internalError(w, "max_tokens setting", err)
		return
	}
	link, err := g.donateLinkNow(context.WithoutCancel(r.Context()))
	if err != nil {
		internalError(w, "donate_url setting", err)
		return
	}
	perMin, perDay, err := g.proxy.rateLimits(context.WithoutCancel(r.Context()))
	if err != nil {
		internalError(w, "rate limit setting", err)
		return
	}
	writeJSON(w, http.StatusOK, siteView{DonateURL: link, MaxTokens: n, GatewayName: g.gatewayNameNow(context.WithoutCancel(r.Context())),
		RatePerMinute: perMin, RatePerDay: perDay})
}

// siteView is /api/site, and /_/site on a box host.
type siteView struct {
	DonateURL string `json:"donate_url"`
	MaxTokens int    `json:"max_tokens"` // the answer cap: admin max-tokens' setting, 4096 until it is set
	// GatewayName is the community the gateway serves: admin gateway-name's setting, serve's --gateway-name or DefaultGatewayName.
	GatewayName string `json:"gateway_name"`
	// RatePerMinute and RatePerDay are the calls each key may make, as the proxy enforces them:
	// admin rate-limit's setting, or DefaultPerMinute and DefaultPerDay. The landing page shows them.
	RatePerMinute int `json:"rate_per_minute"`
	RatePerDay    int `json:"rate_per_day"`
}

// DefaultGatewayName is the name the pages show for the gateway until serve --gateway-name or admin
// gateway-name sets another.
const DefaultGatewayName = "Vancouver Community Gateway"

// SetDefaultName sets the name the pages show while admin gateway-name has set none, as `ct-gateway
// serve --gateway-name` passes it; "" keeps DefaultGatewayName.
func (g *Gateway) SetDefaultName(name string) error {
	if name != "" {
		if err := checkGatewayName(name); err != nil {
			return err
		}
	}
	g.defaultName = name
	return nil
}

const maxGatewayName = 40 // characters in a gateway name

// checkGatewayName accepts 1 to maxGatewayName characters that are letters, digits, spaces, hyphens
// or apostrophes, with no space at either end.
func checkGatewayName(s string) error {
	if n := utf8.RuneCountInString(s); n < 1 || n > maxGatewayName {
		return fmt.Errorf("a gateway name is 1 to %d characters, and this one has %d", maxGatewayName, n)
	}
	if s != strings.TrimSpace(s) {
		return errors.New("a gateway name has no space at either end")
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '-' && r != '\'' && r != '\u2019' {
			return fmt.Errorf("a gateway name holds letters, digits, spaces, hyphens and apostrophes, and %q is none of them", r)
		}
	}
	return nil
}

// gatewayNameNow is the name the pages show for the gateway: admin gateway-name's setting, or
// serve's --gateway-name, or DefaultGatewayName (shownGatewayName). It reads the database at most
// once in capTTL, so a change applies within capTTL.
func (g *Gateway) gatewayNameNow(ctx context.Context) string {
	g.nameMu.Lock()
	defer g.nameMu.Unlock()
	now := g.now()
	if age := now.Sub(g.nameAt); g.nameAt.IsZero() || age < 0 || age >= capTTL {
		v, err := g.st.Setting(ctx, settingGatewayName)
		if err != nil {
			log.Printf("gateway_name setting: %v", err)
			v = ""
		}
		g.nameSet, g.nameAt = v, now
	}
	return shownGatewayName(g.nameSet, g.defaultName)
}

// shownGatewayName is the first of these the name checks accept: set, which is admin gateway-name's
// setting; served, which is serve's --gateway-name; DefaultGatewayName.
func shownGatewayName(set, served string) string {
	for _, name := range []string{set, served} {
		if checkGatewayName(name) == nil {
			return name
		}
	}
	return DefaultGatewayName
}

// vancouverTZif is America/Vancouver from IANA tzdata 2026f (copied from a system zoneinfo
// directory; SHA-256 e182e20e...7bed31), where British Columbia keeps UTC-7 all year from
// 1 November 2026. The Go toolchain's own copy (2025a) and an older tzdata package on the server
// still have PST in winter, which would start "today" an hour late.
//
//go:embed vancouver.tzif
var vancouverTZif []byte

// vancouver is where the dashboard's "today" is counted.
var vancouver = func() *time.Location {
	l, err := time.LoadLocationFromTZData("America/Vancouver", vancouverTZif)
	if err != nil {
		panic(err) // the data is compiled in
	}
	return l
}()

// dayStart is the start of t's day in Vancouver.
func dayStart(t time.Time) time.Time {
	l := t.In(vancouver)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, vancouver).UTC()
}

// statsView is /api/stats: counted from the database and the hub, never estimated. Live hardware
// totals (memory_gb_shared, gpu_cores_shared) come from the cards of boxes online now; enrolled
// hardware totals (memory_gb_total, gpu_cores_total) come from every enrolled box. Both count a
// computer that runs several boxes once (computers). Keys are consumer keys issued (today and all
// time). Calls and tokens count served calls (2xx) and the
// tokens their engines reported (prompt plus completion), both today and all time; "today" is
// since midnight in Vancouver, by when the call arrived. Equivalent tokens (all time), images
// created and seconds transcribed (all time) sum the media accounting recorded on the same served
// rows as tokens_all: the images the gateway counted, the seconds it measured in the upload or,
// for an upload it cannot measure, the engine reported, and the disclosed v1 equivalent tokens.
// Throughput is the last 60 minutes, oldest first, by the minute each served call finished; the
// last minute is the current one, still filling. Test boxes and disabled boxes are left out of
// every figure.
type statsView struct {
	BoxesOnline           int          `json:"boxes_online"` // connected and serving
	BoxesPaused           int          `json:"boxes_paused"` // connected, and taking no new work
	BoxesTotal            int          `json:"boxes_total"`
	BrowserTabsOnline     int          `json:"browser_tabs_online"`
	BrowserTabsAll        int          `json:"browser_tabs_all"`
	MemoryGBShared        int          `json:"memory_gb_shared"`
	MemoryGBTotal         int          `json:"memory_gb_total"`
	GPUsShared            int          `json:"gpus_shared"`
	GPUsTotal             int          `json:"gpus_total"`
	GPUVRAMGBShared       int          `json:"gpu_vram_gb_shared"`
	GPUVRAMGBTotal        int          `json:"gpu_vram_gb_total"`
	GPUCoresShared        int          `json:"gpu_cores_shared"`
	GPUCoresTotal         int          `json:"gpu_cores_total"`
	ModelsShared          int          `json:"models_shared"` // distinct model names
	KeysToday             int          `json:"keys_today"`
	KeysAll               int          `json:"keys_all"`
	CallsToday            int          `json:"calls_today"`
	CallsAll              int          `json:"calls_all"`
	TokensToday           int64        `json:"tokens_today"`
	TokensAll             int64        `json:"tokens_all"`
	EquivalentTokensToday int64        `json:"equivalent_tokens_today,omitempty"`
	EquivalentTokensAll   int64        `json:"equivalent_tokens_all"`
	ImagesCreatedAll      int64        `json:"images_created_all"`
	VideosCreatedAll      int64        `json:"videos_created_all"`
	SecondsTranscribedAll float64      `json:"seconds_transcribed_all"` // rounded to 0.1 s
	Throughput            []minuteView `json:"throughput"`
}

type minuteView struct {
	Minute           time.Time `json:"minute"` // the minute's start, UTC
	CompletionTokens int64     `json:"completion_tokens"`
	Calls            int       `json:"calls"`
}

func (g *Gateway) serveStats(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	b, err := g.statsBody(sctx)
	if err != nil {
		internalError(w, "stats", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// statsBody returns the cached stats, computing them when the cache is older than statsTTL. The
// lock is held while computing and released before the response is written, so a slow client
// never holds up the others.
func (g *Gateway) statsBody(ctx context.Context) ([]byte, error) {
	c := &g.stats
	c.mu.Lock()
	defer c.mu.Unlock()
	now := g.now()
	if c.body != nil && !now.Before(c.at) && now.Sub(c.at) < statsTTL {
		return c.body, nil
	}
	v, err := g.computeStats(ctx, now)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	c.body, c.at = append(b, '\n'), now
	c.computed++
	return c.body, nil
}

// hardwareFigures are the hardware figures the stats add up.
type hardwareFigures struct{ memoryGB, gpus, vramGB, gpuCores int }

// computers holds the figures of each computer that boxes stand on, so the stats count one that runs
// several boxes once (ADR 0076). A box whose agent named no computer is one of its own.
type computers map[string]hardwareFigures

// add counts what b's card reports. Each figure is the largest that any box on the computer reports,
// so the order of the boxes changes nothing and no box lowers what another one adds.
func (c computers) add(b store.Box, has hardwareFigures) {
	id := b.ComputerID
	if id == "" {
		id = "box " + b.Name // no id has a space (computerIDRE)
	}
	most := c[id]
	c[id] = hardwareFigures{memoryGB: max(most.memoryGB, has.memoryGB), gpus: max(most.gpus, has.gpus),
		vramGB: max(most.vramGB, has.vramGB), gpuCores: max(most.gpuCores, has.gpuCores)}
}

// sum adds the computers up.
func (c computers) sum() hardwareFigures {
	var all hardwareFigures
	for _, has := range c {
		all.memoryGB += has.memoryGB
		all.gpus += has.gpus
		all.vramGB += has.vramGB
		all.gpuCores += has.gpuCores
	}
	return all
}

func (g *Gateway) computeStats(ctx context.Context, now time.Time) (statsView, error) {
	v := statsView{Throughput: make([]minuteView, 60)}
	boxes, err := g.st.ListBoxes(ctx)
	if err != nil {
		return v, err
	}
	disabled := map[string]bool{}
	models := map[string]bool{}
	enrolled, online := computers{}, computers{}
	for _, b := range boxes {
		if b.Disabled {
			disabled[b.Name] = true
		}
		if b.Disabled || isTest(b.Name) {
			continue
		}
		v.BoxesTotal++
		var c proto.Card
		if b.CardJSON != "" {
			if err := json.Unmarshal([]byte(b.CardJSON), &c); err != nil {
				log.Printf("box %s: card: %v", b.Name, err)
			}
		}
		hw := plausibleHardware(c.Hardware)
		gpus, vramGB := countHardwareGPUs(hw)
		has := hardwareFigures{memoryGB: hw.MemoryGB, gpus: gpus, vramGB: vramGB, gpuCores: hw.GPUCores}
		enrolled.add(b, has)
		switch status, _ := g.hub.state(b.Name); status {
		case statusPaused:
			v.BoxesPaused++
			continue
		case statusOffline:
			continue
		}
		v.BoxesOnline++
		online.add(b, has)
		for _, m := range c.Models {
			models[m.Name] = true
		}
	}
	total, shared := enrolled.sum(), online.sum()
	v.MemoryGBTotal, v.GPUsTotal, v.GPUVRAMGBTotal, v.GPUCoresTotal = total.memoryGB, total.gpus, total.vramGB, total.gpuCores
	v.MemoryGBShared, v.GPUsShared, v.GPUVRAMGBShared, v.GPUCoresShared = shared.memoryGB, shared.gpus, shared.vramGB, shared.gpuCores
	hidden := func(box string) bool { return isTest(box) || disabled[box] }
	v.ModelsShared = len(models)
	v.BrowserTabsOnline = g.countOnlineBrowserTabs()
	if v.BrowserTabsAll, err = g.st.CountBrowserTabs(ctx); err != nil {
		return v, err
	}
	if v.BrowserTabsAll < v.BrowserTabsOnline {
		v.BrowserTabsAll = v.BrowserTabsOnline
	}

	day := dayStart(now)
	if v.KeysToday, err = g.st.CountEvents(ctx, store.EventKeyIssued, day); err != nil {
		return v, err
	}
	if v.KeysAll, err = g.st.CountEvents(ctx, store.EventKeyIssued, time.Unix(0, 0)); err != nil {
		return v, err
	}
	today, err := g.st.LedgerTotalsSince(ctx, day, false)
	if err != nil {
		return v, err
	}
	for _, t := range today {
		if !hidden(t.Box) {
			v.CallsToday += t.Requests
			v.TokensToday += t.PromptTokens + t.CompletionTokens
			v.EquivalentTokensToday += t.EquivalentTokens
		}
	}
	all, err := g.st.LedgerTotals(ctx, false)
	if err != nil {
		return v, err
	}
	for _, t := range all {
		if !hidden(t.Box) {
			v.CallsAll += t.Requests
			v.TokensAll += t.PromptTokens + t.CompletionTokens
			v.EquivalentTokensAll += t.EquivalentTokens
			v.ImagesCreatedAll += t.Images
			v.VideosCreatedAll += t.Videos
			v.SecondsTranscribedAll += t.TranscribedSeconds
		}
	}
	v.SecondsTranscribedAll = store.RoundTenth(v.SecondsTranscribedAll)

	first := now.UTC().Truncate(time.Minute).Add(-time.Duration(len(v.Throughput)-1) * time.Minute)
	for i := range v.Throughput {
		v.Throughput[i].Minute = first.Add(time.Duration(i) * time.Minute)
	}
	served, err := g.st.ServedSince(ctx, first)
	if err != nil {
		return v, err
	}
	for _, s := range served {
		i := int(s.Finished.Sub(first) / time.Minute)
		if hidden(s.Box) || i < 0 || i >= len(v.Throughput) {
			continue
		}
		v.Throughput[i].Calls++
		if s.CompletionTokens != nil {
			v.Throughput[i].CompletionTokens += int64(*s.CompletionTokens)
		}
	}
	return v, nil
}

// boxEventsServed is how long /api/activity serves a box_online or box_offline event, so the journal
// shows no habits of a producer who set no hours. Hours a producer sets are on the card (cardView).
const boxEventsServed = 24 * time.Hour

// Activity events. Every event has id, ts and kind; box events add the box and its declared
// location; a call adds its usage row's figures; a badge award adds the box and the badge's id
// and label from the manifest. No event carries prompt or answer text. Keys issued are counted in
// /api/stats and never served here: a key event's place between exactly timed neighbours, or its
// arrival on the next poll, would tie the key to the person a projected console saw take it.
type eventView struct {
	ID   int64     `json:"id"`
	TS   time.Time `json:"ts"`
	Kind string    `json:"kind"` // box_online, box_offline, call or badge_awarded
}

type boxEventView struct {
	eventView
	Box      string `json:"box"`
	Location string `json:"location"`
}

type callEventView struct {
	boxEventView
	Model            string   `json:"model"`
	PromptTokens     *int     `json:"prompt_tokens"`     // null without the engine's usage report
	CompletionTokens *int     `json:"completion_tokens"` // null without the engine's usage report
	TokensPerSecond  *float64 `json:"tokens_per_second"` // completion tokens over the time after the first byte; null when unknown
	Status           int      `json:"status"`
}

// badgeEventView is a badge award: the box and the badge it received. The award's note and who
// granted it stay private.
type badgeEventView struct {
	eventView
	Box   string `json:"box"`
	Badge string `json:"badge"`
	Label string `json:"label"`
}

// activityEvent is e as /api/activity serves it, and false for an award of a badge the manifest
// no longer lists, which is not served.
func activityEvent(e store.Event) (any, bool) {
	base := eventView{ID: e.ID, TS: e.TS, Kind: e.Kind}
	switch e.Kind {
	case store.EventCall:
		return callEventView{boxEventView: boxEventView{base, e.Box, e.Location}, Model: e.Model, PromptTokens: e.PromptTokens,
			CompletionTokens: e.CompletionTokens, TokensPerSecond: tokensPerSecond(e), Status: e.Status}, true
	case store.EventBadgeAwarded:
		b, ok := badges.Get(e.Badge)
		return badgeEventView{base, e.Box, b.ID, b.Label}, ok
	}
	return boxEventView{base, e.Box, e.Location}, true
}

// tokensPerSecond is completion_tokens / ((duration_ms - ttft_ms) / 1000) to one decimal, or nil
// when either count is unknown or no time passed after the first byte.
func tokensPerSecond(e store.Event) *float64 {
	if e.CompletionTokens == nil || e.TTFTMS == nil || e.DurationMS-*e.TTFTMS <= 0 {
		return nil
	}
	v := math.Round(float64(*e.CompletionTokens)*10000/float64(e.DurationMS-*e.TTFTMS)) / 10
	return &v
}

// activity serves the journal: GET /api/activity?after=<id>&limit=<1 to 200, default 50>. With
// after, the events after that id, oldest first, at most limit; without it, the newest limit,
// oldest first. next_after is the cursor for the next call: the last id returned when a full page
// came back, otherwise the journal's end, past any events this page does not show.
func (g *Gateway) activity(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	q := r.URL.Query()
	limit := defaultEventLimit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxEventLimit {
			writeError(w, http.StatusBadRequest, "limit must be 1 to 200")
			return
		}
		limit = n
	}
	var after int64
	newest := true
	if v := q.Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "after must be an event id: a whole number, 0 or more")
			return
		}
		after, newest = n, false
	}
	evs, end, err := g.st.Activity(sctx, after, limit, newest, g.now().Add(-boxEventsServed))
	if err != nil {
		internalError(w, "activity", err)
		return
	}
	resp := struct {
		Events    []any `json:"events"`
		NextAfter int64 `json:"next_after"`
	}{Events: make([]any, 0, len(evs)), NextAfter: end}
	if !newest && len(evs) == limit {
		resp.NextAfter = evs[len(evs)-1].ID
	}
	for _, e := range evs {
		if v, ok := activityEvent(e); ok {
			resp.Events = append(resp.Events, v)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// libraryBadgeView is one badge of the library on /api/badges: what it is, whether a rule or the
// Foundation awards it, how it is earned, and its image at 88×31, 2× and 4×.
type libraryBadgeView struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Kind      string `json:"kind"` // rule or admin
	HowEarned string `json:"how_earned"`
	Image     string `json:"image"`
	Image2x   string `json:"image_2x"`
	Image4x   string `json:"image_4x"`
	// LastDay is the last day, in Vancouver, on which a computer that joins receives the badge, as 2026-12-31,
	// and Over says that the day has passed. Only a badge for the day a computer joined has one.
	LastDay string `json:"last_day,omitempty"`
	Over    bool   `json:"over,omitempty"`
	// Picture is the badge's large picture, set only for a badge with supplied art.
	Picture *pictureView `json:"picture,omitempty"`
}

// pictureView is a picture of a badge's artwork in web/img/badges/art: its PNG and WebP at 1x and
// 2x, its size at 1x, and the words it shows as alt text.
type pictureView struct {
	PNG    string `json:"png"`
	PNG2x  string `json:"png_2x"`
	WebP   string `json:"webp"`
	WebP2x string `json:"webp_2x"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Alt    string `json:"alt"`
}

// pictureOf is the view of p, with the badge's label as its alt text; nil when the badge has none.
func pictureOf(p *badges.Picture, alt string) *pictureView {
	if p == nil {
		return nil
	}
	base := "/img/badges/art/" + p.Name
	return &pictureView{PNG: base + ".png", PNG2x: base + "@2x.png", WebP: base + ".webp", WebP2x: base + "@2x.webp",
		Width: p.Width, Height: p.Height, Alt: alt}
}

// badgeLibrary serves GET /api/badges: every badge in the manifest, in its order, a badge for the day a computer
// joined from its first day on. It names no box.
func (g *Gateway) badgeLibrary(w http.ResponseWriter, r *http.Request) {
	all, now := badges.All(), g.now()
	out := make([]libraryBadgeView, 0, len(all))
	for _, b := range all {
		v := libraryBadgeView{ID: b.ID, Label: b.Label, Kind: b.Kind, HowEarned: b.HowEarned,
			Image: badgeImage(b.ID, ""), Image2x: badgeImage(b.ID, "@2x"), Image4x: badgeImage(b.ID, "@4x"),
			Picture: pictureOf(b.Picture, b.Label)}
		if tellsOfJoining(b) {
			from, until := joinDays(b.Params)
			if now.Before(from) {
				continue
			}
			v.LastDay, v.Over = lastDay(until).Format(time.DateOnly), !now.Before(until)
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// stickerLibrary serves GET /api/stickers: every modality sticker in manifest order.
func (g *Gateway) stickerLibrary(w http.ResponseWriter, r *http.Request) {
	all := badges.Stickers()
	out := make([]stickerView, 0, len(all))
	for _, s := range all {
		out = append(out, stickerViewOf(s))
	}
	writeJSON(w, http.StatusOK, out)
}
