package gateway

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
	"github.com/past5/communitytokens.org/web"
)

// What makers send for the showcase: games, apps, books and creative media. Each version sent waits in the store until
// the steward decides on it with an admin command, and the public sees the approved ones alone.

const (
	maxEntryBody        = 3 << 20             // the JSON of an entry, with a cover of up to 2 MiB in base64
	entryTriesPerMinute = 10                  // for a key and for a client address, the refused ones included
	entryTextKept       = 30 * 24 * time.Hour // how long the text of a declined, removed or replaced version stays
	entryPruneEvery     = 24 * time.Hour
	entryBodyTime       = time.Minute // for a body to arrive: 3 MiB at 420 kbit/s

	// The sends in progress, from the first byte of the body to the answer. Each holds up to about
	// 10 MiB, so all of them take under a tenth of the server's memory.
	maxEntrySendsKey     = 2
	maxEntrySendsAddress = 4
	maxEntrySends        = 16
)

// entryView is a live entry on GET /api/showcase/entries. Pool is the strip that the steward gave.
type entryView struct {
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Title       string    `json:"title"`
	Line        string    `json:"line"`
	Address     string    `json:"address"`
	By          string    `json:"by"`
	Pool        bool      `json:"pool"`
	Paid        bool      `json:"paid"`
	Trailer     string    `json:"trailer,omitempty"`
	Shop        string    `json:"shop,omitempty"`
	CreatedWith string    `json:"created_with,omitempty"`
	Cover       string    `json:"cover"`
	ApprovedAt  time.Time `json:"approved_at"`
}

// myEntryView is one version of an entry as its maker sees it. ClaimsPool is the maker's own word
// for the strip, and Cover is there while the version is live.
type myEntryView struct {
	Revision    string    `json:"revision"`
	Name        string    `json:"name"`
	State       string    `json:"state"`
	Reason      string    `json:"reason,omitempty"`
	Kind        string    `json:"kind"`
	Title       string    `json:"title"`
	Line        string    `json:"line"`
	Address     string    `json:"address"`
	By          string    `json:"by"`
	Made        string    `json:"made"`
	Pool        bool      `json:"pool"`
	ClaimsPool  bool      `json:"claims_pool"`
	Paid        bool      `json:"paid"`
	Trailer     string    `json:"trailer,omitempty"`
	Shop        string    `json:"shop,omitempty"`
	CreatedWith string    `json:"created_with,omitempty"`
	Cover       string    `json:"cover,omitempty"`
	Premiere    string    `json:"premiere,omitempty"` // the path of its page, while the entry has one
	SentAt      time.Time `json:"sent_at"`
	DecidedAt   time.Time `json:"decided_at,omitzero"`
}

func myEntryViewOf(e store.ShowcaseEntry) myEntryView {
	v := myEntryView{Revision: e.Revision, Name: e.Name, State: e.State, Reason: e.Reason, Kind: e.Kind, Title: e.Title, Line: e.Line,
		Address: e.Address, By: e.By, Made: e.Made, Pool: e.Pool, ClaimsPool: e.ClaimsPool, Paid: e.Paid, Trailer: e.Trailer, Shop: e.Shop,
		CreatedWith: e.CreatedWith, SentAt: e.SentAt, DecidedAt: e.DecidedAt}
	if e.State == store.EntryLive {
		v.Cover = entryCoverPath(e)
	}
	if !e.Premiere.IsZero() {
		v.Premiere = premierePath(e.Name)
	}
	return v
}

// entryCoverPath is the address of a live entry's cover. It changes with the version and with how the
// steward dressed the box, so a browser may keep the picture.
func entryCoverPath(e store.ShowcaseEntry) string {
	return "/api/showcase/entries/" + e.Name + "/cover?v=" + entryVersion(e)
}

// listEntries answers GET /api/showcase/entries: the live entries, those with the strip first and
// then the newest.
func (g *Gateway) listEntries(w http.ResponseWriter, r *http.Request) {
	out := []entryView{}
	if g.ShowcaseEntries {
		es, err := g.liveEntries(context.WithoutCancel(r.Context()))
		if err != nil {
			internalError(w, "list showcase entries", err)
			return
		}
		for _, e := range es {
			out = append(out, entryView{Name: e.Name, Kind: e.Kind, Title: e.Title, Line: e.Line, Address: e.Address, By: e.By,
				Pool: e.Pool, Paid: e.Paid, Trailer: e.Trailer, Shop: e.Shop, CreatedWith: e.CreatedWith,
				Cover: entryCoverPath(e), ApprovedAt: e.DecidedAt})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// entryCover serves the cover of a live entry at the address that names its version, and 404 at any
// other, a version that waits included. With w=360 it is the cover at half its size.
func (g *Gateway) entryCover(w http.ResponseWriter, r *http.Request) {
	if !g.ShowcaseEntries {
		writeError(w, http.StatusNotFound, "unknown cover")
		return
	}
	e, err := g.st.LiveShowcaseEntry(context.WithoutCancel(r.Context()), r.PathValue("name"))
	if err != nil && !errors.Is(err, store.ErrNoRows) {
		internalError(w, "showcase cover", err)
		return
	}
	if err != nil || r.URL.Query().Get("v") != entryVersion(e) {
		writeError(w, http.StatusNotFound, "unknown cover")
		return
	}
	if e.Look.ID != "" {
		e.Cover, e.CoverType = e.Look.Cover, e.Look.CoverType
	}
	switch size := r.URL.Query().Get("w"); size {
	case "":
	case strconv.Itoa(smallCoverW):
		if e.Cover, err = g.smallCovers.small(entryVersion(e), e.Cover); err != nil {
			internalError(w, "small showcase cover", err)
			return
		}
		e.CoverType = "image/jpeg"
	default:
		writeError(w, http.StatusNotFound, "a cover has the whole size, or w="+strconv.Itoa(smallCoverW))
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", e.CoverType)
	hd.Set("Content-Length", strconv.Itoa(len(e.Cover)))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(e.Cover) //nolint:gosec // G705: a PNG or a JPEG that the gateway encoded itself, sent with its type and nosniff
}

// myEntries answers GET /api/showcase/mine: the versions that the caller's key sent, the newest
// first, each with its state and the steward's reason.
func (g *Gateway) myEntries(w http.ResponseWriter, r *http.Request) {
	out := []myEntryView{}
	if g.ShowcaseEntries {
		sctx := context.WithoutCancel(r.Context())
		k, ok := g.authEntryKey(sctx, w, r)
		if !ok {
			return
		}
		es, err := g.st.ShowcaseEntriesOf(sctx, k.ID)
		if err != nil {
			internalError(w, "list a key's showcase entries", err)
			return
		}
		for _, e := range es {
			out = append(out, myEntryViewOf(e))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// takesEntries reports whether this gateway takes entries, and otherwise answers with the hub's
// address.
func (g *Gateway) takesEntries(w http.ResponseWriter) bool {
	if !g.ShowcaseEntries {
		writeError(w, http.StatusNotFound, "this gateway takes no entries for the showcase: the hub's showcase is at https://"+hubDomain+"/showcase")
	}
	return g.ShowcaseEntries
}

// authEntryKey returns the maker's key: an enabled, ordinary one. The maker needs the same key again
// to read the answer, so one that expires, and a box's owner key, which changes when it is renewed,
// are refused.
func (g *Gateway) authEntryKey(ctx context.Context, w http.ResponseWriter, r *http.Request) (store.Key, bool) {
	if raw, _ := bearer(r); strings.HasPrefix(raw, prefixNodeToken) || strings.HasPrefix(raw, prefixToken) {
		writeError(w, http.StatusUnauthorized, "this is the token of a node or a box: use an ordinary key, which starts with "+prefixKey)
		return store.Key{}, false
	}
	k, ok := g.authKey(ctx, w, r, "showcase entry auth")
	switch {
	case !ok:
		return store.Key{}, false
	case k.ExpiresAt != nil:
		writeError(w, http.StatusForbidden, "this key expires: use an ordinary key, since you need it again to see the answer")
		return store.Key{}, false
	case k.OwnerBox != "":
		writeError(w, http.StatusForbidden, "this is a box's owner key, which changes when it is renewed: use an ordinary key, since you need it again to see the answer")
		return store.Key{}, false
	}
	return k, true
}

// sendEntry answers POST /api/showcase/entries, which sends a new entry, and PUT with the name of one
// of the caller's own, which sends a new version of it. Both put the version in the queue, and a
// version that is live stays on the shelf. A PUT may give the entry another name until one of its
// versions is live.
func (g *Gateway) sendEntry(w http.ResponseWriter, r *http.Request) {
	if !g.takesEntries(w) {
		return
	}
	sctx := context.WithoutCancel(r.Context())
	k, ok := g.authEntryKey(sctx, w, r) // before the body is read
	if !ok || !g.diskHasRoom(w, "no new entry") {
		return
	}
	// The deadline is on the connection, so it is wall-clock time, never g.now. It stays until the
	// answer, since the server reads on after a refusal and after the JSON, and the server sets its own
	// for the next request. An error means a connection that is gone, which the read reports, or a
	// test's recorder.
	if b, ok := r.Body.(*pacedBody); ok {
		r.Body = b.ReadCloser // whose deadline moves on as bytes come
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(g.entryBodyTime))
	ip, now := g.clientNetwork(r), g.now()
	if !g.entryTries.allow("key "+k.ID, now, entryTriesPerMinute, 0) || !g.entryTries.allow("address "+ip, now, entryTriesPerMinute, 0) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("slow down: %d tries a minute, so wait a minute", entryTriesPerMinute))
		return
	}
	done, status, why := g.entrySends.begin(k.ID, ip)
	if done == nil {
		w.Header().Set("Retry-After", "10")
		writeError(w, status, why)
		return
	}
	defer done()
	var req struct {
		entryInput
		Accept bool   `json:"accept"` // the tick
		Cover  string `json:"cover"`  // the picture in base64
	}
	if !decodeJSONOr(w, r, maxEntryBody, &req, "the entry is over 3 MiB: the picture may be at most 2 MiB, so save a smaller one") {
		return
	}
	// The body may take a minute to arrive, and the key can be disabled meanwhile.
	if k, ok = g.authEntryKey(sctx, w, r); !ok {
		return
	}
	own, err := g.st.ShowcaseEntriesOf(sctx, k.ID)
	if err != nil {
		internalError(w, "send showcase entry", err)
		return
	}
	old := r.PathValue("name") // "" for a new entry
	if old != "" && !slices.ContainsFunc(own, func(e store.ShowcaseEntry) bool { return e.Name == old }) {
		writeError(w, http.StatusNotFound, errMsgNoEntry)
		return
	}
	if req.Name == "" {
		req.Name = old
	}
	req.Domain = g.proxy.Domain
	e, err := cleanEntry(req.entryInput)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !req.Accept {
		writeError(w, http.StatusBadRequest, "accept is required: tick that the entry is yours to show and follows the Community Rules")
		return
	}
	if e.Name != old {
		if len(standingEntries(own, old, store.EntryLive)) > 0 { // the store checks again, after the cover is made
			refuseEntry(w, store.ErrEntryNameKept)
			return
		}
		if len(standingEntries(own, e.Name)) > 0 {
			writeError(w, http.StatusConflict, "you have an entry with this name: change that one, or choose another name")
			return
		}
	}
	if e.Cover, e.CoverType, ok = g.takeCover(w, req.Cover, web.KindOf(e.Kind).Whole()); !ok {
		return
	}
	e.Revision, e.KeyID, e.IP, e.State, e.SentAt = "rev_"+randomB32(10), k.ID, ip, store.EntryWaiting, g.now().UTC()
	status = http.StatusOK
	if old == "" {
		status, old = http.StatusCreated, e.Name
	}
	if err := g.st.RenameShowcaseEntry(sctx, e, old, store.DefaultEntryLimits); err != nil {
		refuseEntry(w, err)
		return
	}
	logEntry(e.Revision, e.State)
	if e.Name != old {
		for _, gone := range standingEntries(own, old) {
			logEntry(gone.Revision, store.EntryRemoved)
		}
	}
	writeJSON(w, status, myEntryViewOf(e))
}

const errMsgNoEntry = "your key has no entry with this name"

// openSends counts the entries whose bodies are arriving or whose covers are being made, in all and
// for each key and network address.
type openSends struct {
	mu  sync.Mutex
	all int
	by  map[string]int
}

// begin counts a send of this key from this address until done is called. When too many are in
// progress, done is nil, and status and why are the answer.
func (o *openSends) begin(key, address string) (done func(), status int, why string) {
	key, address = "key "+key, "address "+address
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.by[key] >= maxEntrySendsKey:
		return nil, http.StatusTooManyRequests, fmt.Sprintf("a key sends %d entries at a time: try again once one of yours has arrived", maxEntrySendsKey)
	case o.by[address] >= maxEntrySendsAddress:
		return nil, http.StatusTooManyRequests, fmt.Sprintf("a network address sends %d entries at a time: try again in a moment", maxEntrySendsAddress)
	case o.all >= maxEntrySends:
		return nil, http.StatusServiceUnavailable, "the gateway is busy with other entries: try again in a moment"
	}
	if o.by == nil {
		o.by = map[string]int{}
	}
	o.all++
	o.by[key]++
	o.by[address]++
	return func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.all--
		for _, id := range []string{key, address} {
			if o.by[id]--; o.by[id] == 0 {
				delete(o.by, id)
			}
		}
	}, 0, ""
}

// standingEntries returns the versions of name that are in one of the states, or, with no state
// given, those that are live, wait or were asked to change.
func standingEntries(es []store.ShowcaseEntry, name string, states ...string) []store.ShowcaseEntry {
	if len(states) == 0 {
		states = []string{store.EntryLive, store.EntryWaiting, store.EntryAsk}
	}
	var out []store.ShowcaseEntry
	for _, e := range es {
		if e.Name == name && slices.Contains(states, e.State) {
			out = append(out, e)
		}
	}
	return out
}

// coverMaker makes the served cover from the picture a maker sent, as normalCover does.
type coverMaker func(raw []byte, whole bool) (out []byte, ctype string, err error)

// takeCover makes the served cover from the base64 text a maker sent, or answers what is wrong.
func (g *Gateway) takeCover(w http.ResponseWriter, sent string, whole bool) (cover []byte, ctype string, ok bool) {
	raw, err := base64.StdEncoding.DecodeString(sent)
	if err != nil {
		writeError(w, http.StatusBadRequest, "cover must be a picture in base64")
		return nil, "", false
	}
	if len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "cover is required: a PNG or a JPEG in base64")
		return nil, "", false
	}
	cover, ctype, err = g.cover(raw, whole)
	switch {
	case err == nil:
		return cover, ctype, true
	case errors.Is(err, errCoverBusy):
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, errCoverSize):
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
	return nil, "", false
}

// refuseEntry answers why the store took no entry.
func refuseEntry(w http.ResponseWriter, err error) {
	lim := store.DefaultEntryLimits
	switch {
	case errors.Is(err, store.ErrShowcaseOwner):
		writeError(w, http.StatusConflict, "this name is taken: choose another name for the entry's address")
	case errors.Is(err, store.ErrEntryNameKept):
		writeError(w, http.StatusConflict, "an approved entry keeps its name: leave the name as it is")
	case errors.Is(err, store.ErrEntryKeyDisabled):
		writeError(w, http.StatusUnauthorized, "invalid key")
	case errors.Is(err, store.ErrEntryKeyWaiting):
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("you have %d entries waiting for an answer: wait for one, or take one down, "+
			"which removes its approved version too", lim.KeyWaiting))
	case errors.Is(err, store.ErrEntryKeyDay):
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("you have sent %d entries in 24 hours, changes included: try again tomorrow", lim.KeyDay))
	case errors.Is(err, store.ErrEntryAddressWaiting):
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("%d entries from your network address are waiting for an answer: try again after one of them has it", lim.AddressWaiting))
	case errors.Is(err, store.ErrEntryQueueFull):
		writeError(w, http.StatusServiceUnavailable, fmt.Sprintf("the queue is full, with %d entries waiting: try again in a few days", lim.Waiting))
	case errors.Is(err, store.ErrEntryShelfFull):
		writeError(w, http.StatusServiceUnavailable, fmt.Sprintf("the showcase is full, with %d entries: it has no room for a new one now", lim.Live))
	default:
		internalError(w, "send showcase entry", err)
	}
}

// removeEntry answers DELETE /api/showcase/entries/{name}: the caller's own entry goes at once, its
// live version and one that waits.
func (g *Gateway) removeEntry(w http.ResponseWriter, r *http.Request) {
	if !g.takesEntries(w) {
		return
	}
	sctx := context.WithoutCancel(r.Context())
	k, ok := g.authEntryKey(sctx, w, r)
	if !ok {
		return
	}
	own, err := g.st.ShowcaseEntriesOf(sctx, k.ID)
	if err != nil {
		internalError(w, "remove showcase entry", err)
		return
	}
	standing := standingEntries(own, r.PathValue("name"))
	if len(standing) == 0 {
		writeError(w, http.StatusNotFound, errMsgNoEntry)
		return
	}
	err = g.st.RemoveShowcaseEntry(sctx, standing[0].Name, k.ID, g.now())
	if err != nil && !errors.Is(err, store.ErrNoRows) {
		internalError(w, "remove showcase entry", err)
		return
	}
	if err == nil { // otherwise another request removed it first
		for _, e := range standing {
			logEntry(e.Revision, store.EntryRemoved)
		}
		if _, err := g.liveEntries(sctx); err != nil { // its small cover goes now, before anybody asks for the shelf
			g.hub.logf("showcase entries: %v; the small cover goes with the next look at the shelf", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// logEntry logs what became of a version. The entry's name comes from the maker's words, so it stays
// out.
func logEntry(revision, state string) { log.Printf("showcase entry %s: %s", revision, state) }

// StartEntryPrune clears the text of the versions that were declined, removed or replaced 30 days
// ago, now and once a day until the hub closes. It runs without ShowcaseEntries too, for a gateway
// that took entries once.
func (g *Gateway) StartEntryPrune(ctx context.Context) {
	g.startRepeating(ctx, entryPruneEvery, func(ctx context.Context) {
		if err := g.st.PruneShowcaseEntries(ctx, g.now().Add(-entryTextKept)); err != nil {
			g.hub.logf("showcase entries: %v; the old text stays until tomorrow", err)
		}
	})
}

// startRepeating calls do now and once each every, in the background, until the hub closes. ctx gives its
// values and none of its cancellation.
func (g *Gateway) startRepeating(ctx context.Context, every time.Duration, do func(context.Context)) {
	if !g.hub.conns.enter() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer g.hub.conns.wg.Done()
		for {
			do(ctx)
			select {
			case <-g.hub.quit:
				return
			case <-g.hub.After(every):
			}
		}
	}()
}
