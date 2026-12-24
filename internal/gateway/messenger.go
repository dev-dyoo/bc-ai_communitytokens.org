package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// The Public AI Messenger. A box host serves the messenger page at / and its files under /_/
// (from Chat), the box's status at /_/status and the site's settings at /_/site; the apex serves
// the same page at /messenger and its files under /_/. Only GET and HEAD reach it: every other
// method and path on a box host keeps the Proxy's answer, /v1/* included.

// boxPageCSP is the policy on a box host's messenger: everything from the box host itself, plus
// same-origin blob: URLs created by messenger.js for generated images and speech audio. The page
// calls only its own host (/v1/* with the consumer's key, /_/status and /_/site), and it submits
// no form, so a page whose script failed cannot send a typed key or message anywhere.
const boxPageCSP = "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' blob:; " +
	"media-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// isMessengerPath reports whether a box host's request is the messenger's: GET or HEAD of / or
// of anything under /_/.
func isMessengerPath(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/_/")
}

// boxPage serves the messenger on a box host: the page and its files from Chat, /_/status and
// /_/site. A name that is not an enrolled box gets the Proxy's "unknown box".
func (g *Gateway) boxPage(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", boxPageCSP)
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("Referrer-Policy", "no-referrer")
	name := g.proxy.boxName(r)
	if name == "" {
		writeError(w, http.StatusNotFound, "unknown box")
		return
	}
	b, err := g.st.GetBox(sctx, name)
	if errors.Is(err, store.ErrNoRows) {
		writeError(w, http.StatusNotFound, "unknown box")
		return
	}
	if err != nil {
		internalError(w, "box", err)
		return
	}
	switch r.URL.Path {
	case "/_/status":
		n, err := g.proxy.maxTokens(sctx)
		if err != nil {
			internalError(w, "max_tokens setting", err)
			return
		}
		hd.Set("Cache-Control", "no-store")
		v := g.boxStatus(b)
		v.MaxTokens = n
		writeJSON(w, http.StatusOK, v)
	case "/_/site": // the site's settings: the page cannot ask the apex, which allows no other origin
		hd.Set("Cache-Control", "no-store")
		g.siteInfo(w, r)
	default:
		g.Chat.ServeHTTP(w, r)
	}
}

// boxStatus is b's /_/status. A disabled box is offline and shows nothing of its card: no display
// name, models or calls, as /api/boxes/{name} shows no card for it.
func (g *Gateway) boxStatus(b store.Box) boxStatusView {
	v := boxStatusView{Name: b.Name, Status: statusOffline, Slots: g.hub.Slots, Models: []modelView{}, Capabilities: []string{}}
	if b.Disabled {
		return v
	}
	v.DisplayName, v.Slots, v.InFlight, v.Queue = b.DisplayName, g.hub.slotsFor(b.Name), g.hub.running(b.Name), g.hub.Queue(b.Name)
	v.Status, v.NextChange = g.hub.state(b.Name)
	models := g.hub.models(b.Name)
	caps := g.hub.capabilities(b.Name)
	allowTools := g.hub.allowTools(b.Name)
	vouchedOnly := g.hub.vouchedOnly(b.Name)
	if models == nil && b.CardJSON != "" { // offline since the gateway started: the card saved at the last hello
		var c proto.Card
		if err := json.Unmarshal([]byte(b.CardJSON), &c); err != nil {
			log.Printf("box %s: card: %v", b.Name, err)
		}
		models = c.Models
		caps = c.Capabilities
		allowTools = allowToolsOf(c)
		vouchedOnly = c.VouchedOnly
	}
	v.Models = modelsOf(models)
	v.Capabilities = capabilitiesOf(caps)
	v.AllowTools = allowTools
	v.VouchedOnly = vouchedOnly
	return v
}

// boxStatusView is /_/status: the figures of the box's card that the messenger's status bar and
// model list read, so the page needs no call to another host, and the answer cap its cut-off line
// names. Public, like the card.
type boxStatusView struct {
	Name         string      `json:"name"`
	DisplayName  string      `json:"display_name"` // declared by the producer
	Status       string      `json:"status"`       // online, paused or offline
	NextChange   *time.Time  `json:"next_change"`  // when the status changes next (cardView.NextChange)
	Slots        int         `json:"slots"`
	InFlight     int         `json:"in_flight"`
	Queue        int         `json:"queue"`
	MaxTokens    int         `json:"max_tokens"` // the answer cap, the site's (admin max-tokens): a disabled box shows it too
	Models       []modelView `json:"models"`
	Capabilities []string    `json:"capabilities"`
	AllowTools   *bool       `json:"allow_tools,omitempty"` // left out for agents before 0.1.8 (allowToolsOf)
	VouchedOnly  bool        `json:"vouched_only"`
}

// messenger serves the messenger on the apex: the page at /messenger and its files under /_/,
// with the site's headers and no framing.
func (g *Gateway) messenger(w http.ResponseWriter, r *http.Request) {
	if g.Chat == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Frame-Options", "DENY")
	g.Chat.ServeHTTP(w, r)
}
