package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// The statuses a person can share (ADR 0070): the owner of a box here, and a member of a chat room
// once rooms have them (#46). A person who shares none shows as blank, whether they stopped or
// never started, so offline is no status of its own.
const (
	personOnline = "online"
	personAway   = "away"
)

var personStatuses = []string{personOnline, personAway}

const (
	// presenceTTL is how long a page's word holds. The page renews it once a minute, so two lost
	// renewals pass unseen.
	presenceTTL = 3 * time.Minute
	// presenceCloseGrace is how long a closed page's word holds, so an owner who follows a link from
	// one page of the site to the next stays on the list. Turning sharing off waits for nothing.
	presenceCloseGrace = 10 * time.Second
	// presencePassTTL is how long a browser may renew before its owner needs the owner key again. A pass that
	// still holds gives a fresh one, so this counts from the last visit (ADR 0104).
	presencePassTTL = 90 * 24 * time.Hour

	maxPresenceBrowsers = 8   // browsers held for one box; the one heard from longest ago makes room
	maxPresencePages    = 32  // pages held for one browser, the same way
	presencePerMinute   = 120 // turning on and renewing, for one box
	maxPresenceBody     = 4 << 10
	presenceBrowserLen  = 10 // random characters that name a browser inside its pass
)

// presenceState is who shares their status now, in memory alone: a restart clears it, and the
// database, the log and the events hold nothing of it.
type presenceState struct {
	mu    sync.Mutex
	boxes map[string]*ownerPresence // by box name
}

// ownerPresence is the browsers in which a box's owner shares their status.
type ownerPresence struct {
	ownerKeyID string // the box's owner key when it was shared; under another key it is someone else's
	browsers   map[string]*browserPresence
}

// browserPresence is one browser's word. Its pages share one input clock and one choice of status,
// so the latest page to speak speaks for all of them.
type browserPresence struct {
	status  string
	pages   map[string]presencePage
	stopped time.Time // set when its owner went offline: until then a late renewal is refused
}

type presencePage struct {
	until  time.Time
	closed bool // it said goodbye, so a renewal it sent before that changes nothing
	silent bool // the goodbye came before any renewal, so the page stands for no status
}

// speaks reports whether a page of b still holds a status.
func (b *browserPresence) speaks() bool {
	for _, p := range b.pages {
		if !p.silent {
			return true
		}
	}
	return false
}

// room makes b able to take page, if it does not hold it yet.
func (b *browserPresence) room(page string) {
	if _, held := b.pages[page]; !held {
		makeRoom(b.pages, maxPresencePages, func(v presencePage) time.Time { return v.until })
	}
}

// live is when the last of what b holds ends.
func (b *browserPresence) live() time.Time {
	end := b.stopped
	for _, p := range b.pages {
		if p.until.After(end) {
			end = p.until
		}
	}
	return end
}

// prune forgets what has ended by now, for box alone. Callers hold p.mu.
func (p *presenceState) prune(box string, now time.Time) {
	o := p.boxes[box]
	if o == nil {
		return
	}
	for id, b := range o.browsers {
		for page, v := range b.pages {
			if !now.Before(v.until) {
				delete(b.pages, page)
			}
		}
		if !now.Before(b.live()) {
			delete(o.browsers, id)
		}
	}
	if len(o.browsers) == 0 {
		delete(p.boxes, box)
	}
}

// browser returns browser id of box's owner, making it, and room for it. Callers hold p.mu.
func (p *presenceState) browser(box, ownerKeyID, id string, now time.Time) *browserPresence {
	for name := range p.boxes {
		p.prune(name, now)
	}
	o := p.boxes[box]
	if o == nil || o.ownerKeyID != ownerKeyID {
		o = &ownerPresence{ownerKeyID: ownerKeyID, browsers: map[string]*browserPresence{}}
		if p.boxes == nil {
			p.boxes = map[string]*ownerPresence{}
		}
		p.boxes[box] = o
	}
	b := o.browsers[id]
	if b == nil {
		makeRoom(o.browsers, maxPresenceBrowsers, (*browserPresence).live)
		b = &browserPresence{pages: map[string]presencePage{}}
		o.browsers[id] = b
	}
	return b
}

// makeRoom drops the entries of m that end first until one more fits in limit.
func makeRoom[V any](m map[string]V, limit int, ends func(V) time.Time) {
	for len(m) >= limit {
		first := ""
		for id, v := range m {
			if first == "" || ends(v).Before(ends(m[first])) {
				first = id
			}
		}
		delete(m, first)
	}
}

// renew takes a page's word that its owner is status, and holds it for presenceTTL. It reports
// false for a browser in which sharing was turned off.
func (p *presenceState) renew(box, ownerKeyID, browser, page, status string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.browser(box, ownerKeyID, browser, now)
	if !b.stopped.IsZero() {
		return false
	}
	if b.pages[page].closed {
		return true
	}
	b.room(page)
	b.status, b.pages[page] = status, presencePage{until: now.Add(presenceTTL)}
	return true
}

// closePage ends one page's word after presenceCloseGrace. The goodbye of a page not heard before is
// held as long: its first renewal can still be on its way.
func (p *presenceState) closePage(box, ownerKeyID, browser, page string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.browser(box, ownerKeyID, browser, now)
	v, held := b.pages[page]
	if end := now.Add(presenceCloseGrace); !held || end.Before(v.until) {
		v.until = end
	}
	v.closed, v.silent = true, v.silent || !held
	b.room(page)
	b.pages[page] = v
}

// stop turns sharing off in a browser: every page of it ends at once. The browser is remembered for
// presenceTTL, so a renewal already on its way cannot bring the status back.
func (p *presenceState) stop(box, ownerKeyID, browser string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.browser(box, ownerKeyID, browser, now)
	b.pages, b.stopped = map[string]presencePage{}, now.Add(presenceTTL)
}

// successor is the name of the browser that a fresh pass speaks for: the same one, or a new one once its owner
// went offline in it. A word or a goodbye that the old pass sent before then changes nothing for the new one.
func (p *presenceState) successor(box, ownerKeyID, browser string, now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune(box, now)
	if o := p.boxes[box]; o != nil && o.ownerKeyID == ownerKeyID {
		if b := o.browsers[browser]; b != nil && !b.stopped.IsZero() {
			return newPresenceBrowser()
		}
	}
	return browser
}

func newPresenceBrowser() string { return randomB32(presenceBrowserLen)[:presenceBrowserLen] }

// status is what the owner of box shares now, "" for nothing. Of several browsers, one that says
// online stands over those that say away. A status turned on with another owner key than
// ownerKeyID, the box's now, belongs to the name's earlier holder or a replaced key, and goes.
func (p *presenceState) status(box, ownerKeyID string, now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune(box, now)
	o := p.boxes[box]
	if o == nil {
		return ""
	}
	if o.ownerKeyID != ownerKeyID {
		delete(p.boxes, box)
		return ""
	}
	got := ""
	for _, b := range o.browsers {
		if b.speaks() && (got == "" || b.status == personOnline) {
			got = b.status
		}
	}
	return got
}

// forget drops what is held of box, whose owner key or box is disabled or gone.
func (p *presenceState) forget(box string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.boxes, box)
}

// A presence pass is what a browser keeps in place of the owner key: cts_, then a MAC, when it
// ends, the browser's random name and the box's name. The MAC's key is the stored hash of the box's
// owner key, so the gateway keeps no list of passes and a new owner key ends every one. A pass sets
// its owner's status and opens nothing else.
const (
	presenceMACLen  = sha256.Size
	presenceHeadLen = presenceMACLen + 8 + presenceBrowserLen
)

func presenceMAC(ownerKeyHash string, body []byte) []byte {
	m := hmac.New(sha256.New, []byte(ownerKeyHash))
	m.Write([]byte("communitytokens presence pass 1\x00"))
	m.Write(body)
	return m.Sum(nil)
}

func newPresencePass(box, browser, ownerKeyHash string, ends time.Time) string {
	body := binary.BigEndian.AppendUint64(nil, uint64(ends.Unix())) //nolint:gosec // G115: 90 days from now is a positive number of seconds
	body = append(append(body, browser...), box...)
	return prefixSecret + strings.ToLower(b32.EncodeToString(append(presenceMAC(ownerKeyHash, body), body...)))
}

// presenceHolder is whom a pass speaks for.
type presenceHolder struct {
	box     store.Box
	keyHash string // of the box's owner key
	browser string
}

const errMsgPresenceEnded = "sharing has ended: turn it on again with the box's owner key"

// readPresencePass is the bytes of a pass: its MAC and what the MAC covers.
func readPresencePass(pass string) (mac, body []byte, ok bool) {
	text, ok := strings.CutPrefix(pass, prefixSecret)
	raw, err := b32.DecodeString(strings.ToUpper(text))
	if !ok || err != nil || len(raw) <= presenceHeadLen {
		return nil, nil, false
	}
	return raw[:presenceMACLen], raw[presenceMACLen:], true
}

// presencePass checks a pass against the box it names as that box stands now: enabled, with the
// owner key the pass was made for, itself enabled. With ended, a pass past its 90 days passes too.
// It costs two reads by primary key and no write. The error is a read that failed.
func (g *Gateway) presencePass(ctx context.Context, pass string, ended bool) (presenceHolder, bool, error) {
	mac, body, ok := readPresencePass(pass)
	if !ok {
		return presenceHolder{}, false, nil
	}
	name := string(body[presenceHeadLen-presenceMACLen:])
	ends := time.Unix(int64(binary.BigEndian.Uint64(body)), 0) //nolint:gosec // G115: a number past an int64 turns negative, which reads as ended
	if !validBoxName(name) || !ended && !g.now().Before(ends) {
		return presenceHolder{}, false, nil
	}
	b, err := g.st.GetBox(ctx, name)
	var k store.Key
	if err == nil && !b.Disabled {
		k, err = g.st.GetKey(ctx, b.OwnerKeyID)
	}
	gone := errors.Is(err, store.ErrNoRows)
	if err != nil && !gone {
		return presenceHolder{}, false, err
	}
	if gone || b.Disabled || k.Disabled {
		g.presence.forget(name)
		return presenceHolder{}, false, nil
	}
	if !hmac.Equal(mac, presenceMAC(k.Hash, body)) {
		return presenceHolder{}, false, nil
	}
	return presenceHolder{box: b, keyHash: k.Hash, browser: string(body[8 : 8+presenceBrowserLen])}, true, nil
}

// authPresence passes the pass in Authorization: Bearer, and answers 401 to anything else.
func (g *Gateway) authPresence(ctx context.Context, w http.ResponseWriter, r *http.Request, ended bool) (presenceHolder, bool) {
	raw, _ := bearer(r)
	h, ok, err := g.presencePass(ctx, raw, ended)
	switch {
	case err != nil:
		internalError(w, "presence", err)
	case !ok:
		writeError(w, http.StatusUnauthorized, errMsgPresenceEnded)
	}
	return h, ok
}

// presenceRequest is the word of an open page. Page is a name the page makes up for itself.
type presenceRequest struct {
	Page   string `json:"page"`
	Status string `json:"status"`
}

var presencePageRE = regexp.MustCompile(`^[a-z0-9]{16,32}$`)

const errMsgPresencePage = "page must be 16 to 32 lowercase letters and digits"

// readPresence reads the body and checks the page and the status in it.
func readPresence(w http.ResponseWriter, r *http.Request) (presenceRequest, bool) {
	var req presenceRequest
	if !decodeJSON(w, r, maxPresenceBody, &req) {
		return req, false
	}
	if !slices.Contains(personStatuses, req.Status) {
		writeError(w, http.StatusBadRequest, `status must be "online" or "away"`)
		return req, false
	}
	if !presencePageRE.MatchString(req.Page) {
		writeError(w, http.StatusBadRequest, errMsgPresencePage)
		return req, false
	}
	return req, true
}

// presenceView answers all three routes with what everyone sees of the owner now. It gives no time
// of a status: ends_at is the pass's.
type presenceView struct {
	Pass        string     `json:"pass,omitempty"`
	EndsAt      *time.Time `json:"ends_at,omitempty"`
	OwnerStatus string     `json:"owner_status,omitempty"`
}

// roomForPresence counts a request against box's share of a minute, or answers 429.
func (g *Gateway) roomForPresence(w http.ResponseWriter, box string) bool {
	if g.presenceRate.allow(box, g.now(), presencePerMinute, 0) {
		return true
	}
	w.Header().Set("Retry-After", "60")
	writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
	return false
}

// startPresence serves POST /api/presence: a box's owner key gets one browser a pass to share its
// owner's status with, and a pass that still holds gets a fresh one. The status itself starts with that
// browser's next renewal. If this answer is lost, everyone still sees what they saw, since nobody would hold
// the pass that ends it.
func (g *Gateway) startPresence(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context()) // store calls run to the end (Gateway.st)
	var req struct {
		Box string `json:"box"`
	}
	if !decodeJSON(w, r, maxPresenceBody, &req) {
		return
	}
	b, keyHash, browser, ok := g.presenceOwner(sctx, w, r, req.Box)
	if !ok || !g.roomForPresence(w, b.Name) {
		return
	}
	now := g.now()
	ends := now.Add(presencePassTTL).UTC().Truncate(time.Second)
	writeJSON(w, http.StatusOK, presenceView{Pass: newPresencePass(b.Name, browser, keyHash, ends), EndsAt: &ends,
		OwnerStatus: g.presence.status(b.Name, b.OwnerKeyID, now)})
}

// presenceOwner is the box that a POST names, when its bearer is the box's owner key or a pass for it, with the
// hash of that key and the name of the browser that the next pass is for.
func (g *Gateway) presenceOwner(ctx context.Context, w http.ResponseWriter, r *http.Request, box string) (b store.Box, keyHash, browser string, ok bool) {
	const notOwner = "this takes the owner key of the box it names"
	if raw, _ := bearer(r); strings.HasPrefix(raw, prefixSecret) {
		h, ok := g.authPresence(ctx, w, r, false)
		if ok && h.box.Name != box {
			writeError(w, http.StatusForbidden, notOwner)
			ok = false
		}
		if !ok {
			return b, "", "", false
		}
		return h.box, h.keyHash, g.presence.successor(h.box.Name, h.box.OwnerKeyID, h.browser, g.now()), true
	}
	b, k, ok := g.authOwnerOf(ctx, w, r, box, notOwner, "presence")
	if ok && k.ID != b.OwnerKeyID { // the pass is checked against the box's key as it stands
		writeError(w, http.StatusForbidden, notOwner)
		ok = false
	}
	return b, k.Hash, newPresenceBrowser(), ok
}

// renewPresence serves PUT /api/presence: an open page says its owner is still online, or away.
func (g *Gateway) renewPresence(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	h, ok := g.authPresence(sctx, w, r, false)
	if !ok {
		return
	}
	req, ok := readPresence(w, r)
	if !ok || !g.roomForPresence(w, h.box.Name) {
		return
	}
	now := g.now()
	if !g.presence.renew(h.box.Name, h.box.OwnerKeyID, h.browser, req.Page, req.Status, now) {
		writeError(w, http.StatusUnauthorized, errMsgPresenceEnded)
		return
	}
	writeJSON(w, http.StatusOK, presenceView{OwnerStatus: g.presence.status(h.box.Name, h.box.OwnerKeyID, now)})
}

// stopPresence serves DELETE /api/presence: the owner is offline in this browser at once, or, with
// ?page=, that page has closed. It is free of the box's limit. The calls of the caller's address count it as
// any other (ADR 0102).
func (g *Gateway) stopPresence(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	h, ok := g.authPresence(sctx, w, r, true)
	if !ok {
		return
	}
	now := g.now()
	if r.URL.Query().Has("page") {
		page := r.URL.Query().Get("page")
		if !presencePageRE.MatchString(page) {
			writeError(w, http.StatusBadRequest, errMsgPresencePage)
			return
		}
		g.presence.closePage(h.box.Name, h.box.OwnerKeyID, h.browser, page, now)
	} else {
		g.presence.stop(h.box.Name, h.box.OwnerKeyID, h.browser, now)
	}
	writeJSON(w, http.StatusOK, presenceView{OwnerStatus: g.presence.status(h.box.Name, h.box.OwnerKeyID, now)})
}
