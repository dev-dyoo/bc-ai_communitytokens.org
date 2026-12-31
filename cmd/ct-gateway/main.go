// Command ct-gateway runs the Community Tokens gateway (serve) and changes its database from the
// server's shell (admin).
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

const (
	defaultDB       = "/var/lib/ct/ct.db"
	shutdownTimeout = 15 * time.Second
	defaultMaxConns = 8192 // a request held open took up to 160 KB in Caddy and here together, so this fits into 2 GB
	maxHeaderBytes  = 64 << 10
)

const usage = `usage:
  ct-gateway serve [--db PATH] [--listen 127.0.0.1:8080] [--internal-listen 127.0.0.1:8081] [--dl DIR]
                   [--domain communitytokens.org] [--origin https://communitytokens.org]
                   [--alias vancouver.communitytokens.org] [--gateway-name "TEXT"]
                   [--donate-url https://buy.stripe.com/...] [--receipt-key PATH]
                   [--trusted-proxies CIDR,...] [--max-conns N] [--showcase-entries [--alert-dir PATH]]
  ct-gateway admin [--db PATH] COMMAND (run "ct-gateway admin" for the commands)
  ct-gateway beacon COMMAND (opt-in Constellation enrollment and heartbeats)
  ct-gateway version`

// version (the agent version it ships with) and revision (the commit) are stamped by
// scripts/build.sh with -ldflags "-X main.version=... -X main.revision=...".
var version, revision = "dev", "dev"

func versionLine() string { return fmt.Sprintf("ct-gateway %s (%s)", version, revision) }

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(ctx, os.Args[2:])
	case "admin":
		err = admin(ctx, os.Args[2:], os.Stdout, os.Stderr)
	case "beacon":
		err = beacon(ctx, os.Args[2:])
	case "version", "--version":
		fmt.Println(versionLine())
		return
	case "help", "-h", "--help":
		fmt.Println(usage)
		return
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ct-gateway:", err)
		os.Exit(1)
	}
}

type serveConfig struct {
	db, listen, internalListen, dl, domain, origin, donate, receiptKey string
	alias, gatewayName                                                 string
	minAgentVersion, latestAgentVersion, updateReason                  string
	showcaseEntries                                                    bool
	alertDir                                                           string
	trustedProxies                                                     string
	maxConns                                                           int
}

// receiptKeyFile is the receipt key's file name beside the database when --receipt-key is unset.
const receiptKeyFile = "receipt-ed25519.key"

// parseServe reads serve's flags. --origin defaults to https://<domain>, and --receipt-key to
// receipt-ed25519.key in the database's directory.
func parseServe(args []string) (serveConfig, error) {
	var c serveConfig
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.StringVar(&c.db, "db", defaultDB, "SQLite database")
	fs.StringVar(&c.listen, "listen", "127.0.0.1:8080", "public listener, behind Caddy")
	fs.StringVar(&c.internalListen, "internal-listen", "127.0.0.1:8081", "internal listener: Caddy's on-demand TLS ask")
	fs.StringVar(&c.dl, "dl", "", "directory holding install.sh and the agent binaries")
	fs.StringVar(&c.domain, "domain", "communitytokens.org", "apex domain; boxes are <box>.<domain>")
	fs.StringVar(&c.origin, "origin", "", "the site's public URL, scheme://<domain>[:port]; boxes get the same scheme and port\n"+
		"(default https://<domain>; for a local run: --domain communitytokens.localhost --origin http://communitytokens.localhost:8080)")
	fs.StringVar(&c.alias, "alias", "", "a second `host` the site answers: a page there goes to the same path on --origin, and the\n"+
		"API, /install.sh, /dl/ and the agents' connections answer directly")
	fs.StringVar(&c.gatewayName, "gateway-name", "", "the name the site shows until admin gateway-name sets one\n"+
		"(default "+gateway.DefaultGatewayName+")")
	fs.StringVar(&c.donate, "donate-url", "", "Stripe payment link for the page's Donate, https://buy.stripe.com/... or\n"+
		"https://donate.stripe.com/...; unset, the page shows none")
	fs.StringVar(&c.receiptKey, "receipt-key", "", "the gateway's Ed25519 receipt key, made with mode 0600 when absent\n"+
		"(default "+receiptKeyFile+" beside --db)")
	fs.BoolVar(&c.showcaseEntries, "showcase-entries", false, "take what makers send for the showcase; unset, the gateway\n"+
		"refuses them with the hub's address and lists none")
	fs.StringVar(&c.alertDir, "alert-dir", "", "the `folder` through which the gateway mails the steward what waits for the showcase: it writes\n"+
		"each mail as a file into out/ there, and ct-alert.service sends it; unset, it mails nobody")
	fs.StringVar(&c.minAgentVersion, "min-agent-version", "", "oldest ct-agent MAJOR.MINOR.PATCH accepted; unset accepts every version")
	fs.StringVar(&c.latestAgentVersion, "latest-agent-version", "", "latest published ct-agent MAJOR.MINOR.PATCH for advisory update notices\n"+
		"(default: this gateway's stamped release version)")
	fs.StringVar(&c.updateReason, "update-reason", "", "optional explanation included in required or advisory agent update notices")
	fs.StringVar(&c.trustedProxies, "trusted-proxies", "", "comma-separated networks or addresses of the proxies in front of Caddy, whose X-Forwarded-For counts\n"+
		"(default: CT_TRUSTED_PROXIES env var, or none)")
	fs.IntVar(&c.maxConns, "max-conns", defaultMaxConns, "connections open at once on the public listener; the next is closed at once (0: as many as come)")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if c.maxConns < 0 {
		return c, fmt.Errorf("--max-conns must be 0 or greater, got %d", c.maxConns)
	}
	if c.trustedProxies == "" {
		c.trustedProxies = os.Getenv("CT_TRUSTED_PROXIES")
	}
	if c.receiptKey == "" {
		c.receiptKey = filepath.Join(filepath.Dir(c.db), receiptKeyFile)
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("serve takes no arguments, got %q", fs.Args())
	}
	if c.origin == "" {
		c.origin = "https://" + c.domain
	}
	return c, nil
}

// newSite wires the hub, the node hub, the box proxy and the gateway, with the landing page, the
// dashboard and the messenger, for c on st. The node hub signs receipts with key.
func newSite(ctx context.Context, st *store.Store, c serveConfig, key ed25519.PrivateKey) (*gateway.Hub, *gateway.NodeHub, *gateway.Gateway, error) {
	hub := gateway.NewHub(ctx, st, time.Now)
	hub.MinAgentVersion = c.minAgentVersion
	hub.LatestAgentVersion = c.latestAgentVersion
	if hub.LatestAgentVersion == "" && version != "dev" {
		hub.LatestAgentVersion = version
	}
	if revision != "" && revision != "dev" {
		hub.LatestAgentRevision = revision
	}
	hub.UpdateReason = c.updateReason
	hub.UpdateURL = c.origin
	proxy := gateway.NewProxy(hub)
	proxy.Domain = c.domain
	gw := gateway.NewGateway(hub, proxy)
	if err := gw.SetOrigin(c.origin); err != nil {
		hub.Close()
		return nil, nil, nil, err
	}
	if err := gw.SetAlias(c.alias); err != nil {
		hub.Close()
		return nil, nil, nil, err
	}
	if err := gw.SetDefaultName(c.gatewayName); err != nil {
		hub.Close()
		return nil, nil, nil, err
	}
	if err := gw.SetDonateURL(c.donate); err != nil {
		hub.Close()
		return nil, nil, nil, err
	}
	if c.trustedProxies != "" {
		if err := gw.SetTrustedProxies([]string{c.trustedProxies}); err != nil {
			hub.Close()
			return nil, nil, nil, err
		}
	}
	gw.SetMaxConns(c.maxConns)
	if err := gw.RecordSite(ctx); err != nil {
		hub.Close()
		return nil, nil, nil, err
	}
	nodes := gateway.NewNodeHub(st, time.Now, key, c.domain)
	gw.SetNodes(nodes)
	gw.DLDir = c.dl
	gw.ShowcaseEntries, gw.AlertDir = c.showcaseEntries, c.alertDir
	gw.Site = web.Handler()
	gw.Chat = web.Chat()
	return hub, nodes, gw, nil
}

func serve(ctx context.Context, args []string) error {
	c, err := parseServe(args)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, c.db)
	if err != nil {
		return err
	}
	key, err := gateway.LoadOrCreateReceiptKey(c.receiptKey)
	if err != nil {
		_ = st.Close()
		return err
	}
	hub, nodes, gw, err := newSite(ctx, st, c, key)
	if err != nil {
		_ = st.Close()
		return err
	}

	var lc net.ListenConfig
	pubLn, err := lc.Listen(ctx, "tcp", c.listen)
	if err != nil {
		hub.Close()
		nodes.Close()
		_ = st.Close()
		return err
	}
	intLn, err := lc.Listen(ctx, "tcp", c.internalListen)
	if err != nil {
		_ = pubLn.Close()
		hub.Close()
		nodes.Close()
		_ = st.Close()
		return err
	}
	if c.maxConns > 0 {
		pubLn = limitListener(pubLn, c.maxConns)
	}
	pub, internal := newServer(gw), newServer(gw.Internal())
	// Badges the records show were earned are awarded now, at the times they show, then every 10
	// minutes the sweep looks again. hub.Close stops it.
	hub.StartBadgeSweep(ctx)
	// The boxes' scores, which order the pool: read from the ledger now and every 15 seconds.
	gw.StartScores(ctx)
	// The text of showcase entries that went away 30 days ago is cleared now and once a day.
	gw.StartEntryPrune(ctx)
	// What an enrollment that ended a day ago said of its computer goes now and once a day.
	gw.StartEnrollmentPrune(ctx)
	// The steward's desk: mails for what waits, and an end to what Undo no longer needs.
	gw.StartSteward(ctx)
	errc := make(chan error, 2)
	go func() { errc <- pub.Serve(pubLn) }()
	go func() { errc <- internal.Serve(intLn) }()
	log.Printf("%s serving %s on %s, internal on %s", versionLine(), c.origin, pubLn.Addr(), intLn.Addr())

	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	var serveErr error
	select {
	case <-sigCtx.Done():
		log.Printf("shutting down")
	case serveErr = <-errc:
		log.Printf("listener stopped: %v", serveErr)
	}
	// Agents and nodes first: relays still running end with "box went offline" and write their
	// ledger rows, and tool calls in flight end with the node offline. Then the listeners wait for
	// their handlers. Then the store, which nothing uses any more.
	hub.Close()
	nodes.Close()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	for _, s := range []*http.Server{pub, internal} {
		if err := s.Shutdown(sctx); err != nil {
			log.Printf("shutdown: %v", err)
			_ = s.Close()
		}
	}
	if err := st.Close(); err != nil {
		log.Printf("closing the database: %v", err)
	}
	log.Printf("stopped")
	return serveErr
}

// newServer leaves WriteTimeout at zero: a relayed answer streams for up to 10 minutes.
// MaxHeaderBytes is tightened to 64 KiB to limit header memory amplification.
func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// limitListener keeps at most max connections of ln open and closes the next one at once. Left waiting, it would hang
// without an answer, since the kernel has accepted it already.
func limitListener(ln net.Listener, max int) net.Listener {
	return &boundedListener{Listener: ln, open: make(chan struct{}, max)}
}

type boundedListener struct {
	net.Listener
	open chan struct{}
	said time.Time // when the journal last said that a connection was refused; Accept has one caller
}

func (l *boundedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.open <- struct{}{}:
			return &boundedConn{Conn: c, release: func() { <-l.open }}, nil
		default:
			_ = c.Close()
			if now := time.Now(); now.Sub(l.said) >= time.Minute {
				l.said = now
				log.Printf("%d connections are open, the most that --max-conns allows: new ones are refused", cap(l.open))
			}
		}
	}
}

type boundedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

// CloseWrite is what http.Server asks for after a refusal, so that a caller who is sending still reads the answer.
func (c *boundedConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}

func (c *boundedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// admin runs one admin command. out takes its result, and note says where a new invite
// works, or which gateway it enrolls.
func admin(ctx context.Context, args []string, out, note io.Writer) error {
	fs := flag.NewFlagSet("admin", flag.ContinueOnError)
	db := fs.String("db", defaultDB, "SQLite database the gateway serves from")
	fs.Usage = func() { _, _ = fmt.Fprintln(fs.Output(), gateway.AdminUsage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(*db); err != nil { // never create a fresh database from a mistyped path
		return fmt.Errorf("no database at %s: %w", *db, err)
	}
	st, err := store.Open(ctx, *db)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if err := gateway.Admin(ctx, st, fs.Args(), out); err != nil {
		return err
	}
	var line string
	switch fs.Arg(0) {
	case "invite":
		line, err = gateway.InviteNote(ctx, st)
	case "gateway-invite":
		line, err = gateway.GatewayInviteNote(ctx, st, fs.Args()[1:])
	default:
		return nil
	}
	if err != nil {
		return fmt.Errorf("the invite is made and works; reading what to say about it failed: %w", err)
	}
	_, _ = fmt.Fprintln(note, line)
	return nil
}
