// Package gateway is the Community Tokens gateway: the hub producer agents connect to, and the
// proxy that serves each box's API to consumers.
package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// Errors Do and Stream.Next return. The proxy sends each one's text to the consumer.
var (
	ErrBusy        = errors.New("box busy")
	ErrOffline     = errors.New("box offline")
	ErrWentOffline = errors.New("box went offline")
	ErrTimeout     = errors.New("box timed out")
	errTooSlow     = errors.New("consumer too slow")
)

// leftError is ctx's error for a call whose caller left after the box granted its slot and before
// Do returned. slotAt is the hub's time for the slot, which the row's blame needs (Proxy.relayBlame).
type leftError struct {
	error
	slotAt time.Time
}

func (e *leftError) Unwrap() error { return e.error }

// AgentError is an error the agent reported for one request. Reason is set when the agent ended the
// call for a pause (proto.Frame.Reason).
type AgentError struct{ Msg, Reason string }

func (e *AgentError) Error() string {
	if e.Msg == "" {
		return "box error"
	}
	return "box error: " + e.Msg
}

// msgSwitchedOff is the text of the 503 an agent gets when it connects while its box is switched
// off.
const msgSwitchedOff = "box switched off by the gateway steward"

const (
	helloTimeout   = 10 * time.Second
	agentReadLimit = 4 << 20 // a 1 MB body in base64 plus framing fits with room to spare
	maxBuffered    = 8 << 20 // body bytes one stream holds for a consumer that reads slowly
)

// Hub holds the connected agents, each box's slots and wait list, and the heartbeat.
type Hub struct {
	// Limits. NewHub sets the production values; tests may change them before agents connect.
	Slots        int           // requests in flight per box
	JobReads     int           // reads of video jobs in flight per box, beside Slots
	MaxWaiting   int           // requests waiting per box, and as many reads of video jobs
	QueueWait    time.Duration // longest wait for a slot, in all the queues a pool call joins
	PingEvery    time.Duration // heartbeat interval; 0 turns the heartbeat off
	OfflineAfter time.Duration // silence after which a box is offline and its connection closes
	FirstByte    time.Duration // longest wait for a streamed answer's first body frame after the request is relayed
	Total        time.Duration // longest request, counted from when it is relayed; a batch call waits up to this
	VideoTotal   time.Duration // longest /v1/videos request, counted from when it is relayed (0 falls back to Total)
	SendTimeout  time.Duration // deadline for each frame written to an agent
	CardEvery    time.Duration // a hello after a connection's first replaces the box's card at most this often
	// Version policy for connecting agents (ADR 0044). Empty MinAgentVersion accepts every version.
	MinAgentVersion     string
	LatestAgentVersion  string
	LatestAgentRevision string
	UpdateReason        string
	UpdateURL           string
	// After fires after d on the hub's clock. It drives the queue wait and the heartbeat, so tests
	// can pair it with the now func passed to NewHub.
	After func(d time.Duration) <-chan time.Time
	// AfterFunc calls f after d on the same clock unless the stop it returns runs first; stop
	// reports whether it stopped the call. It drives the first-byte and total limits.
	AfterFunc func(d time.Duration, f func()) (stop func() bool)

	st     *store.Store
	now    func() time.Time
	logf   func(format string, args ...any) // the hub's lines on agent connections; log.Printf outside tests
	nextID atomic.Uint64
	// checkBadges checks a box's rule badges after something they count has changed for it; NewGateway
	// sets it to Gateway.checkBadges before the gateway serves; sweep says the sweep is asking. Nil
	// checks nothing.
	checkBadges func(ctx context.Context, box string, sweep bool)
	// resumed is called with h.mu held when a paused box takes calls again; NewGateway sets it to clear
	// the box's rests in the pool. Nil does nothing.
	resumed func(box string)
	// pickHero has the day's hero picked at the end of each sweep; NewGateway sets it to Gateway.pickHero.
	// Nil picks none.
	pickHero func(ctx context.Context)

	conns connSet       // agent connections, and ServeAgent handlers, heartbeats and the badge sweep
	quit  chan struct{} // closed by Close, which ends the badge sweep

	mu    sync.Mutex
	boxes map[string]*boxState
}

type boxState struct {
	conn    *agentConn // nil while offline
	card    *proto.Card
	cardAt  time.Time // when card last replaced the box's card
	cardCut string    // what the bounds cut from it, so the journal says so once (boundCard)
	lane              // the calls, which take the box's slots
	reads   lane      // the reads of its video jobs, which have places of their own (ADR 0111)
	// paused is whether the box last said that it is paused. It outlives the connection, so a box that
	// drains, restarts and connects again has resumed (Hub.resumeIf).
	paused bool
	// loaded holds the models on the card that the open connection's latest "loaded" frame names:
	// the models the engine has loaded. It lives in memory alone, for "auto" (pickAutoModel); no
	// table and no public view holds it. A new connection starts it empty, and so does the end of
	// one. Each frame stores a new map and none is changed once stored, so snapshots share it.
	loaded map[string]bool
}

// lane is a box's places for one kind of request: how many are taken, and who waits for one.
type lane struct {
	running int
	waiting []*waiter // owners first, then arrival order
}

// lane returns the places of b's calls, or those of its job reads, and how many there are. The caller
// holds h.mu.
func (h *Hub) lane(b *boxState, jobRead bool) (l *lane, places int) {
	if jobRead {
		return &b.reads, h.JobReads
	}
	return &b.lane, h.boxSlots(b)
}

type waiter struct {
	owner bool
	ready chan struct{} // closed when the waiter gets a slot or, with err set, is turned away
	err   error
}

// afterFunc is Hub.AfterFunc on the wall clock.
func afterFunc(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }

// NewHub returns a hub with the production limits. now is the clock for timestamps and timers; ctx
// carries the startup write that closes stale connection rows.
func NewHub(ctx context.Context, st *store.Store, now func() time.Time) *Hub {
	if now == nil {
		now = time.Now
	}
	h := &Hub{Slots: 2, JobReads: 8, MaxWaiting: 20, QueueWait: 90 * time.Second, PingEvery: 15 * time.Second,
		OfflineAfter: 45 * time.Second, FirstByte: 5 * time.Minute, Total: 10 * time.Minute,
		VideoTotal: 30 * time.Minute, SendTimeout: 10 * time.Second, CardEvery: 10 * time.Second,
		After: time.After, AfterFunc: afterFunc,
		st: st, now: now, logf: log.Printf, boxes: map[string]*boxState{}, quit: make(chan struct{})}
	// No agent is connected to a hub that is starting, so rows a previous run left open end now.
	if err := st.CloseOpenConnections(ctx, now()); err != nil {
		log.Printf("hub: closing stale connection rows: %v", err)
	}
	return h
}

// Close closes every agent connection, stops the badge sweep and waits until each ServeAgent,
// heartbeat and sweep under way has returned, so their last ledger, connection and award writes are
// done. Requests still relaying end with "box went offline"; agents that connect afterwards get
// 503. It is the gateway's shutdown hook, and safe to call more than once.
func (h *Hub) Close() {
	if h.conns.shut() {
		close(h.quit)
	}
	h.conns.wg.Wait()
}

// hashSecret is how box tokens and consumer keys are stored: hex SHA-256.
func hashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func bearer(r *http.Request) (string, bool) {
	a := r.Header.Get("Authorization")
	if len(a) < 7 || !strings.EqualFold(a[:7], "Bearer ") {
		return "", false
	}
	tok := strings.TrimSpace(a[7:])
	return tok, tok != ""
}

// box returns name's state, creating it. Callers hold h.mu.
func (h *Hub) box(name string) *boxState {
	b := h.boxes[name]
	if b == nil {
		b = &boxState{}
		h.boxes[name] = b
	}
	return b
}

// Online reports whether box has an agent connected, paused or not. Serving says whether it takes
// new work.
func (h *Hub) Online(box string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.boxes[box]
	return b != nil && b.conn != nil
}

// Queue returns how many requests wait for one of box's slots.
func (h *Hub) Queue(box string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.boxes[box]; b != nil {
		return len(b.waiting)
	}
	return 0
}

func (h *Hub) running(box string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.boxes[box]; b != nil {
		return b.running
	}
	return 0
}

// boxSlots returns the concurrent-call limit for b (caller holds h.mu): the card's Slots when
// between 1 and h.Slots, otherwise h.Slots.
func (h *Hub) boxSlots(b *boxState) int {
	if b != nil && b.card != nil && b.card.Slots >= 1 && b.card.Slots <= h.Slots {
		return b.card.Slots
	}
	return h.Slots
}

// slotsFor returns the active slot cap for box: the card's Slots (1..h.Slots) when set, else h.Slots.
func (h *Hub) slotsFor(box string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.boxSlots(h.boxes[box])
}

func (h *Hub) lastSeen(box string) time.Time {
	h.mu.Lock()
	var ac *agentConn
	if b := h.boxes[box]; b != nil {
		ac = b.conn
	}
	h.mu.Unlock()
	if ac == nil {
		return time.Time{}
	}
	return ac.lastSeen()
}

// models returns the models box's agent shares, from the card in its latest hello.
func (h *Hub) models(box string) []proto.Model {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.boxes[box]; b != nil && b.card != nil {
		return slices.Clone(b.card.Models)
	}
	return nil
}

// modelsAndEngine returns the models box's agent shares and the engine that serves them, both
// from the card in its latest hello.
func (h *Hub) modelsAndEngine(box string) ([]proto.Model, proto.EngineInfo) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.boxes[box]; b != nil && b.card != nil {
		return slices.Clone(b.card.Models), b.card.Engine
	}
	return nil, proto.EngineInfo{}
}

// capabilities returns the normalized endpoint capabilities from box's latest hello card.
func (h *Hub) capabilities(box string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.boxes[box]; b != nil && b.card != nil {
		return slices.Clone(b.card.Capabilities)
	}
	return nil
}

// allowTools is allowToolsOf box's latest hello card: whether the producer opted into client-side
// tool calls, or nil when allowToolsOf leaves the field out or the hub holds no card.
func (h *Hub) allowTools(box string) *bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.boxes[box]; b != nil && b.card != nil {
		return allowToolsOf(*b.card)
	}
	return nil
}

// vouchedOnly reports whether box's latest hello card restricts callers to vouched keys and box owner keys.
func (h *Hub) vouchedOnly(box string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.boxes[box]; b != nil && b.card != nil {
		return b.card.VouchedOnly
	}
	return false
}

type boxSnapshot struct {
	name         string
	models       []proto.Model
	capabilities []string
	allowTools   *bool
	vouchedOnly  bool
	running      int
	queue        int
	slots        int
	loaded       map[string]bool // models the box reports loaded; for routing alone
	until        time.Time       // when its state changes, zero when unknown
}

// onlineSnapshots returns a point-in-time view of every box in the hub that takes new work.
func (h *Hub) onlineSnapshots() []boxSnapshot { return h.snapshots(false) }

// snapshots returns a point-in-time view of the connected boxes that are paused, or of those that are
// not.
func (h *Hub) snapshots(paused bool) []boxSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]boxSnapshot, 0, len(h.boxes))
	for name, b := range h.boxes {
		if b == nil || b.conn == nil || b.card == nil || b.conn.avail.paused != paused {
			continue
		}
		out = append(out, boxSnapshot{
			name:         name,
			models:       slices.Clone(b.card.Models),
			capabilities: capabilitiesForCard(*b.card),
			allowTools:   allowToolsOf(*b.card),
			vouchedOnly:  b.card.VouchedOnly,
			running:      b.running,
			queue:        len(b.waiting),
			slots:        h.boxSlots(b),
			loaded:       b.loaded, // never changed once stored (setLoaded)
			until:        b.conn.avail.until,
		})
	}
	return out
}

// setCard makes c box's card, in the hub and in the database, held to the gateway's bounds (boundCard)
// and its hardware figures to what a computer can have (plausibleHardware). The hello that opens a connection always sets the
// card (opening is true); a later hello sets it only CardEvery or more after the box's card was
// last set, and is dropped otherwise, so an agent cannot keep the one database connection busy
// writing cards. The box's sharing hours come from its avail frames alone (setAvail), so a later hello
// leaves those on the card as they are, and hours that it carries itself take no room on it.
func (h *Hub) setCard(ctx context.Context, box string, c *proto.Card, opening bool) {
	given := *c
	if !opening {
		given.Schedule = nil
	}
	card, cut := boundCard(given)
	card.Hardware = plausibleHardware(card.Hardware)
	if card.Slots < 1 || card.Slots > h.Slots {
		card.Slots = 0
	}
	now := h.now()
	h.mu.Lock()
	b := h.box(box)
	if !opening && !b.cardAt.IsZero() && now.Sub(b.cardAt) < h.CardEvery {
		h.mu.Unlock()
		return
	}
	if !opening && b.card != nil {
		card.Schedule = b.card.Schedule
	}
	news := cut != "" && cut != b.cardCut
	b.card, b.cardAt, b.cardCut = &card, now, cut
	h.mu.Unlock()
	if news {
		h.logf("box %s: its card is past the gateway's bounds: %s", box, cut)
	}
	if err := h.saveCard(ctx, box, &card); err != nil {
		log.Printf("box %s: saving card: %v", box, err)
		return
	}
	h.checkBox(ctx, box) // the card may report a GPU
}

func (h *Hub) saveCard(ctx context.Context, box string, card *proto.Card) error {
	js, err := json.Marshal(card)
	if err != nil {
		return err
	}
	return h.st.SetBoxCard(ctx, box, string(js))
}

// computerIDRE is the form of the id that ct-agent sends of its computer (proto.Frame.ComputerID).
var computerIDRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// setComputer keeps the id that the hello opening a connection to box gave of its computer, for the
// stats alone (computers). An agent that sends none, as an older one does, leaves the box with none.
// An id in another form counts as none: it may be the computer's own machine id, which is not to be
// stored.
func (h *Hub) setComputer(ctx context.Context, box store.Box, id string) {
	if !computerIDRE.MatchString(id) {
		id = ""
	}
	if err := h.st.SetBoxComputer(ctx, box.Name, box.TokenHash, id); err != nil {
		log.Printf("box %s: saving its computer: %v", box.Name, err)
	}
}

// setLoaded keeps the models a "loaded" frame from ac names that are on the box's card, as the
// box's loaded models. A frame from a connection the box no longer uses counts for nothing. The
// hub's lock is held for a read and a store alone: the names are matched outside it, against a set
// of the card's names that ac keeps until a later hello replaces the card. So a frame costs work in
// proportion to the names it carries, and a box that sends many frames slows its own reader alone.
// ac's reader, the only caller, owns that set.
func (h *Hub) setLoaded(ac *agentConn, names []string) {
	h.mu.Lock()
	b := h.boxes[ac.box]
	var card *proto.Card
	if b != nil && b.conn == ac {
		card = b.card
	}
	h.mu.Unlock()
	if card == nil {
		return
	}
	if ac.namesOf != card {
		ac.cardNames = make(map[string]bool, len(card.Models))
		for _, m := range card.Models {
			if m.Name != "" {
				ac.cardNames[m.Name] = true
			}
		}
		ac.namesOf = card
	}
	loaded := map[string]bool{}
	for _, n := range names {
		if ac.cardNames[n] {
			loaded[n] = true
		}
	}
	h.mu.Lock()
	if b.conn == ac && b.card == card {
		b.loaded = loaded
	}
	h.mu.Unlock()
}

// checkBox has the gateway check box's rule badges.
func (h *Hub) checkBox(ctx context.Context, box string) {
	if h.checkBadges != nil {
		h.checkBadges(ctx, box, false)
	}
}

// sweepBadges checks every box's rule badges once, and has the day's hero picked.
func (h *Hub) sweepBadges(ctx context.Context) {
	boxes, err := h.st.ListBoxes(ctx)
	if err != nil {
		log.Printf("badge sweep: %v", err)
		return
	}
	for _, b := range boxes {
		if h.checkBadges != nil {
			h.checkBadges(ctx, b.Name, true)
		}
	}
	if h.pickHero != nil {
		h.pickHero(ctx)
	}
}

// StartBadgeSweep checks every box's rule badges now, in the background, and again every 10
// minutes on the hub's clock until Close. On a database with history the first sweep awards what
// the records show was earned, at the times they show. ctx gives its values and none of its
// cancellation: Close ends the sweep.
func (h *Hub) StartBadgeSweep(ctx context.Context) {
	if !h.conns.enter() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer h.conns.wg.Done()
		for {
			h.sweepBadges(ctx)
			select {
			case <-h.quit:
				return
			case <-h.After(badgeSweepEvery):
			}
		}
	}()
}

// send writes f to the agent as wsConn.send does.
func (h *Hub) send(ctx context.Context, ac *agentConn, f proto.Frame) error {
	return ac.send(ctx, h.SendTimeout, f.T, func(ctx context.Context) error { return ac.codec.Send(ctx, f) })
}

// agentConn is one agent's websocket and the streams in flight on it.
type agentConn struct {
	*wsConn
	box       string
	tokenHash string // the box token it authenticated with
	codec     *proto.Codec

	mu      sync.Mutex
	streams map[uint64]*Stream
	closed  bool

	// namesOf is the card whose model names cardNames holds, for the "loaded" frames (setLoaded).
	// Only the connection's reader touches the two.
	namesOf   *proto.Card
	cardNames map[string]bool

	avail availability // whether the box takes new work; written by the reader under Hub.mu

	// The open connection row, 0 while paused; when it ended, once a close has failed; and when the
	// avail frames of the last minute came. Only the connection's handler, which is its reader, touches
	// the three.
	row     int64
	rowEnd  time.Time
	availAt []time.Time
}

func (ac *agentConn) add(s *Stream) bool {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	if ac.closed {
		return false
	}
	ac.streams[s.id] = s
	return true
}

func (ac *agentConn) remove(id uint64) {
	ac.mu.Lock()
	delete(ac.streams, id)
	ac.mu.Unlock()
}

func (ac *agentConn) route(f proto.Frame) {
	ac.mu.Lock()
	s := ac.streams[f.ID]
	ac.mu.Unlock()
	if s != nil { // frames for a request already closed are dropped
		s.deliver(f)
	}
}

// failAll ends every stream on the connection with err and refuses new ones.
func (ac *agentConn) failAll(err error) {
	ac.mu.Lock()
	ss := ac.streams
	ac.streams = map[uint64]*Stream{}
	ac.closed = true
	ac.mu.Unlock()
	for _, s := range ss {
		s.finish(err, true)
	}
}

// ServeAgent accepts an agent's websocket at /agent/connect. The agent authenticates with
// "Authorization: Bearer <box token>" and sends hello with its card first; the hub answers
// welcome (header "box" holds the box name). A hello may say that the box starts paused. The handler
// returns when the connection ends.
func (h *Hub) ServeAgent(w http.ResponseWriter, r *http.Request) {
	token, ok := bearer(r)
	if !ok {
		http.Error(w, "box token required", http.StatusUnauthorized)
		return
	}
	// The connection's context ends when its reader does, whatever happens to the request: the
	// connect and disconnect rows are written in full.
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	box, err := h.st.BoxByTokenHash(ctx, hashSecret(token))
	if errors.Is(err, store.ErrNoRows) {
		http.Error(w, "unknown box token", http.StatusUnauthorized)
		return
	}
	if err != nil {
		log.Printf("agent connect: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if box.Disabled {
		http.Error(w, "box disabled", http.StatusForbidden)
		return
	}
	if box.SwitchedOff { // ct-agent takes 503 as a reason to try again, so it comes back after box-on (ADR 0036)
		http.Error(w, msgSwitchedOff, http.StatusServiceUnavailable)
		return
	}
	if !h.conns.enter() {
		http.Error(w, "gateway shutting down", http.StatusServiceUnavailable)
		return
	}
	defer h.conns.wg.Done()
	c, end, ok := h.conns.accept(w, r, "agent", "box "+box.Name, agentReadLimit)
	if !ok {
		return
	}
	defer end()
	ac := &agentConn{wsConn: c, box: box.Name, tokenHash: box.TokenHash, codec: proto.NewCodec(c.ws), streams: map[uint64]*Stream{}}

	hctx, hcancel := context.WithTimeout(ctx, helloTimeout)
	hello, err := ac.codec.Recv(hctx)
	hcancel()
	if err != nil || hello.T != "hello" || hello.Card == nil {
		_ = ac.ws.Close(websocket.StatusPolicyViolation, "expected hello with a card")
		return
	}
	hello.Card.AgentVersion = store.FirstRunes(hello.Card.AgentVersion, maxCardText) // a refusal logs it
	notice, closeReason, unsupported := h.evaluateAgentVersion(hello.Card.AgentVersion)
	if unsupported {
		if versionAtLeast(hello.Card.AgentVersion, noticeFrameSince) && notice != nil {
			_ = h.send(ctx, ac, proto.Frame{T: "notice", Notice: notice})
		}
		_ = ac.ws.Close(websocket.StatusPolicyViolation, closeReason)
		h.logf("box %s: refused unsupported ct-agent %q (min %s)", box.Name, hello.Card.AgentVersion, h.MinAgentVersion)
		return
	}
	hello.Card.Schedule = scheduleOf(hello.Avail)
	h.setCard(ctx, box.Name, hello.Card, true)
	h.setComputer(ctx, box, hello.ComputerID)
	welcome := proto.Frame{T: "welcome", Header: map[string]string{"box": box.Name}}
	if notice != nil {
		welcome.Notice = notice
	}
	if err := h.send(ctx, ac, welcome); err != nil {
		return
	}
	connected := h.now()
	ac.open(connected)
	ac.avail, _ = availabilityOf(hello.Avail, connected)
	online := "online"
	if ac.avail.paused {
		online = "connected, paused"
	} else {
		h.openRow(ctx, ac)
	}
	h.mu.Lock()
	b := h.box(box.Name)
	old := b.conn
	h.resumeIf(box.Name, b, ac.avail.paused)
	b.conn, b.loaded = ac, nil // the new connection has reported nothing loaded yet
	if ac.avail.paused {
		b.turnAway()
	}
	h.mu.Unlock()
	if old != nil { // the agent reconnected, or a second agent runs on the token; the old connection's reader cleans up
		old.closeWith("replaced by a new connection on the same box token")
	}
	h.logf("box %s: %s", box.Name, online)
	bctx := context.WithoutCancel(ctx) // the heartbeat may outlast ctx by one check after the reader ends
	ac.startHeartbeat(&h.conns.wg, h.pulse(), func() string { return h.recheck(bctx, ac) },
		func() error { return h.send(bctx, ac, proto.Frame{T: "ping"}) })

	readErr := h.read(ctx, ac)

	h.mu.Lock()
	if b.conn == ac {
		b.conn, b.loaded = nil, nil
	}
	h.mu.Unlock()
	ac.failAll(ErrWentOffline) // after the box shows offline, so a consumer who sees the error sees it offline
	close(ac.done)
	h.closeRow(ctx, ac)
	if err := h.st.SetLastDisconnect(ctx, box.Name, h.now()); err != nil {
		log.Printf("box %s: recording when it was last here: %v", box.Name, err)
	}
	h.logf("%s", ac.closedLine(h.now(), readErr))
	h.checkBox(ctx, box.Name) // the time online may have passed a threshold
}

// read routes the agent's frames until the connection ends, and returns the error that ended it.
// It is the connection's only reader.
func (h *Hub) read(ctx context.Context, ac *agentConn) error {
	for {
		f, err := ac.codec.Recv(ctx)
		if err != nil {
			return err
		}
		ac.touch(h.now())
		switch f.T {
		case "head", "body", "end", "error":
			ac.route(f)
		case "ping":
			ac.pong(func() error { return h.send(ctx, ac, proto.Frame{T: "pong"}) })
		case "hello": // a later hello: setCard drops it within CardEvery of the last card
			if f.Card != nil {
				h.setCard(ctx, ac.box, f.Card, false)
			}
		case "loaded":
			h.setLoaded(ac, f.Loaded)
		case "avail":
			if ac.tooManyAvails(h.now()) {
				ac.closeWith(tooManyAvailsReason) // the next Recv fails
				continue
			}
			h.setAvail(ctx, ac, f.Avail)
		}
	}
}

// pulse is the hub's heartbeat settings on its clock.
func (h *Hub) pulse() pulse {
	return pulse{every: h.PingEvery, offline: h.OfflineAfter, now: h.now, after: h.After}
}

// recheck is the heartbeat's read of the box's row: it closes the connection when the box has
// been disabled, released (admin release-name, from another process) or given a new token by
// re-enrollment, or when the gateway steward has switched it off (admin box-off).
func (h *Hub) recheck(ctx context.Context, ac *agentConn) string {
	b, err := h.st.GetBox(ctx, ac.box)
	switch {
	case errors.Is(err, store.ErrNoRows) || err == nil && (b.Disabled || b.TokenHash != ac.tokenHash):
		return "the box was disabled, released or enrolled again"
	case err == nil && b.SwitchedOff:
		return "the gateway steward switched the box off"
	}
	return ""
}

// acquire takes one of box's slots, waiting up to ask.wait behind the requests already waiting.
// An owner's request waits ahead of every consumer's; when the wait list is full it takes the
// place of the consumer who arrived last. The reads of a video job take places of their own in the
// same way, and a paused box still gives them. waited says the call joined the wait list.
func (h *Hub) acquire(ctx context.Context, name string, ask slotAsk) (waited bool, err error) {
	h.mu.Lock()
	b := h.boxes[name]
	if b == nil || b.conn == nil {
		h.mu.Unlock()
		return false, ErrOffline
	}
	if b.conn.avail.paused && !ask.jobRead {
		err := &pausedError{b.conn.avail.until}
		h.mu.Unlock()
		return false, err
	}
	l, places := h.lane(b, ask.jobRead)
	if l.running < places && len(l.waiting) == 0 {
		l.running++
		h.mu.Unlock()
		return false, nil
	}
	if ask.wait == nil || *ask.wait <= 0 {
		h.mu.Unlock()
		return false, ErrBusy
	}
	if len(l.waiting) >= h.MaxWaiting {
		last := -1 // the consumer who arrived last
		for i := len(l.waiting) - 1; ask.owner && i >= 0; i-- {
			if !l.waiting[i].owner {
				last = i
				break
			}
		}
		if last < 0 {
			h.mu.Unlock()
			return false, ErrBusy
		}
		v := l.waiting[last]
		l.waiting = slices.Delete(l.waiting, last, last+1)
		v.err = ErrBusy
		close(v.ready)
	}
	w := &waiter{owner: ask.owner, ready: make(chan struct{})}
	pos := len(l.waiting)
	if ask.owner {
		pos = 0
		for pos < len(l.waiting) && l.waiting[pos].owner {
			pos++
		}
	}
	l.waiting = slices.Insert(l.waiting, pos, w)
	from := h.now()
	defer func() { *ask.wait -= h.now().Sub(from) }()
	timeout := h.After(*ask.wait) // registered before Queue can count this waiter
	h.mu.Unlock()

	select {
	case <-w.ready:
		return true, w.err
	case <-timeout:
		err = ErrBusy
	case <-ctx.Done():
		err = ctx.Err()
	}
	h.mu.Lock()
	select {
	case <-w.ready: // a slot or a refusal arrived as the wait ended
		h.mu.Unlock()
		if w.err != nil {
			return true, w.err
		}
		if ctx.Err() != nil {
			h.release(name, ask.jobRead)
			return true, ctx.Err()
		}
		return true, nil
	default:
	}
	if i := slices.Index(l.waiting, w); i >= 0 {
		l.waiting = slices.Delete(l.waiting, i, i+1)
	}
	h.mu.Unlock()
	return true, err
}

// outOfService reads box's row again for a call that waited for a slot: the steward may have
// switched the box off, disabled it or released its name while the call waited (ADR 0036). A
// failed read lets the call go, as the heartbeat's recheck does.
func (h *Hub) outOfService(ctx context.Context, box string) bool {
	b, err := h.st.GetBox(ctx, box)
	return errors.Is(err, store.ErrNoRows) || err == nil && (b.Disabled || b.SwitchedOff)
}

// release frees one of box's slots, or one of its places for job reads, and hands it to the first
// waiter if there is one.
func (h *Hub) release(name string, jobRead bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	l, places := h.lane(h.boxes[name], jobRead)
	if len(l.waiting) > 0 && l.running <= places {
		w := l.waiting[0]
		l.waiting = slices.Delete(l.waiting, 0, 1)
		close(w.ready)
		return
	}
	l.running--
}

// Do relays req to box's agent and returns once the response head and its first body frame have
// arrived, or the response has ended. It waits for a slot first (owner requests ahead of
// consumers). stream says the call asked for a streamed answer: only then does FirstByte bound the
// wait for the first body frame. A batch answer's first body frame is the whole answer, which a
// large model can take minutes to write, so a batch call waits up to Total, as every call's slot
// does. A call that waited for a slot gets ErrOffline when the box was switched off, disabled or
// released during the wait. Errors: ErrOffline, ErrPaused, ErrBusy, ErrWentOffline, ErrTimeout (a stream with
// no body within FirstByte, even after a head, or any call past Total), *AgentError, or ctx's
// error. Nothing has reached the consumer when Do fails, so the proxy can still answer with an
// error status. The caller reads the body with Next and must Close the stream.
func (h *Hub) Do(ctx context.Context, box string, owner, stream bool, req proto.Frame) (*Stream, error) {
	wait := h.QueueWait
	return h.do(ctx, box, owner, stream, req, &wait)
}

// DoWithin is Do for a call that may join several boxes' queues in turn: wait is the time it has left for all of
// them, and the time it waits here comes off it. With no time left it is TryDo.
func (h *Hub) DoWithin(ctx context.Context, box string, owner, stream bool, req proto.Frame, wait *time.Duration) (*Stream, error) {
	return h.do(ctx, box, owner, stream, req, wait)
}

func isVideoRelayPath(path string) bool {
	if path == pathVideos {
		return true
	}
	_, _, ok := proto.ValidVideoJobPath(path)
	return ok
}

// TryDo is Do without waiting in the box's queue: when every slot is busy it returns ErrBusy at
// once so the unified router can fail over to another online box.
func (h *Hub) TryDo(ctx context.Context, box string, owner, stream bool, req proto.Frame) (*Stream, error) {
	return h.do(ctx, box, owner, stream, req, nil)
}

func (h *Hub) do(ctx context.Context, box string, owner, stream bool, req proto.Frame, wait *time.Duration) (*Stream, error) {
	jobRead := req.IsVideoJobRead()
	waited, err := h.acquire(ctx, box, slotAsk{owner: owner, wait: wait, jobRead: jobRead})
	if err != nil {
		return nil, err
	}
	if waited && h.outOfService(ctx, box) { // the routes read the row before the wait began
		h.release(box, jobRead)
		return nil, ErrOffline
	}
	slotAt := h.now()
	h.mu.Lock()
	ac := h.boxes[box].conn
	h.mu.Unlock()
	s := &Stream{h: h, ac: ac, box: box, jobRead: jobRead, id: h.nextID.Add(1), notify: make(chan struct{}, 1), ctx: context.WithoutCancel(ctx), slotAt: slotAt}
	if ac == nil || !ac.add(s) {
		h.release(box, jobRead)
		return nil, ErrOffline
	}
	total := h.Total
	if h.VideoTotal > 0 && isVideoRelayPath(req.Path) {
		total = h.VideoTotal
	}
	s.mu.Lock()
	s.stopTotal = h.AfterFunc(total, func() { s.finish(ErrTimeout, false) })
	s.mu.Unlock()
	firstByte := make(chan struct{}) // closed at FirstByte for a stream; a batch call's stays open
	var stop func() bool
	if stream {
		stop = h.AfterFunc(h.FirstByte, func() { close(firstByte) })
	} else { // an engine that hangs holds this slot until total: the operator's log says so at FirstByte
		stop = h.AfterFunc(h.FirstByte, func() {
			h.logf("box %s: batch call %d has had no answer for %v; the %v limit ends it", box, s.id, h.FirstByte, total)
		})
	}
	defer stop()
	req.T, req.ID = "req", s.id
	if err := h.send(ctx, ac, req); err != nil {
		s.finish(ErrWentOffline, true)
		s.Close()
		return nil, ErrWentOffline
	}
	sentAt := h.now()
	s.mu.Lock()
	s.sentAt = sentAt
	s.mu.Unlock()
	for {
		s.mu.Lock()
		head, body, done, err := s.head, len(s.chunks) > 0, s.done, s.err
		s.mu.Unlock()
		if head != nil && (body || done && err == nil) {
			s.Head = *head
			return s, nil
		}
		if done {
			s.Close()
			if err == nil {
				err = &AgentError{Msg: "response ended before its head"}
			}
			return nil, err
		}
		select {
		case <-s.notify:
		case <-firstByte:
			s.Close()
			return nil, ErrTimeout
		case <-ctx.Done():
			s.Close()
			return nil, &leftError{ctx.Err(), slotAt}
		}
	}
}

// Stream is one relayed response. Head is the agent's head frame.
type Stream struct {
	Head proto.Frame

	h   *Hub
	ac  *agentConn
	box string
	id  uint64
	// jobRead says that it holds a place for job reads in place of a slot.
	jobRead bool
	ctx     context.Context // the request's values, for the cancel frame Close sends

	mu        sync.Mutex
	head      *proto.Frame
	chunks    [][]byte
	buffered  int
	done      bool        // no more chunks will arrive
	err       error       // why: nil after a clean end
	agentDone bool        // the agent has finished this request, so Close sends no cancel
	stopTotal func() bool // stops the Total limit's timer
	notify    chan struct{}
	closeOnce sync.Once

	// The call's marks on the hub's clock (marks), zero until each happens, and the agent's own
	// timing from its end frame.
	slotAt, sentAt      time.Time
	firstByte, lastByte time.Time
	timing              *proto.Timing
}

// hopMarks are a relayed call's times on the hub's clock: when its slot was granted, when the
// request frame went to the agent, and when the first and the last body frames came back, each
// zero when it did not happen; and the timing the agent sent on its end frame, nil from an agent
// that sent none.
type hopMarks struct {
	slot, sent, firstByte, lastByte time.Time
	timing                          *proto.Timing
}

// marks returns the stream's hopMarks so far.
func (s *Stream) marks() hopMarks {
	s.mu.Lock()
	defer s.mu.Unlock()
	return hopMarks{slot: s.slotAt, sent: s.sentAt, firstByte: s.firstByte, lastByte: s.lastByte, timing: s.timing}
}

func (s *Stream) poke() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *Stream) deliver(f proto.Frame) {
	at := s.h.now()
	s.mu.Lock()
	if s.done {
		s.mu.Unlock()
		return
	}
	switch f.T {
	case "head":
		if s.head == nil {
			s.head = &f
		}
	case "body":
		switch {
		case s.head == nil:
			s.done, s.err = true, &AgentError{Msg: "body before head"}
		case s.buffered+len(f.Body) > maxBuffered:
			s.done, s.err, s.chunks, s.buffered = true, errTooSlow, nil, 0
		default:
			s.chunks = append(s.chunks, f.Body)
			s.buffered += len(f.Body)
			if s.firstByte.IsZero() {
				s.firstByte = at
			}
			s.lastByte = at
		}
	case "end":
		s.done, s.agentDone = true, true
		s.timing = f.Timing
	case "error":
		s.done, s.agentDone, s.err = true, true, &AgentError{Msg: f.Err, Reason: f.Reason}
	}
	s.mu.Unlock()
	s.poke()
}

// finish ends the stream with err unless it has ended already.
func (s *Stream) finish(err error, agentDone bool) {
	s.mu.Lock()
	if !s.done {
		s.done, s.err = true, err
	}
	if agentDone {
		s.agentDone = true
	}
	s.mu.Unlock()
	s.poke()
}

// Next returns the next body chunk. After the last one it returns io.EOF for a clean end, or
// ErrWentOffline, ErrTimeout or *AgentError; ctx's error if ctx ends first.
func (s *Stream) Next(ctx context.Context) ([]byte, error) {
	for {
		s.mu.Lock()
		if len(s.chunks) > 0 {
			c := s.chunks[0]
			s.chunks[0] = nil
			s.chunks = s.chunks[1:]
			s.buffered -= len(c)
			s.mu.Unlock()
			return c, nil
		}
		if s.done {
			err := s.err
			s.mu.Unlock()
			if err == nil {
				err = io.EOF
			}
			return nil, err
		}
		s.mu.Unlock()
		select {
		case <-s.notify:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Close frees the stream's slot and, if the agent is still working on the request, tells it to
// cancel. It is safe to call more than once.
func (s *Stream) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		if s.stopTotal != nil {
			s.stopTotal()
		}
		cancel := !s.agentDone
		if !s.done {
			s.done, s.err = true, context.Canceled
		}
		s.agentDone, s.chunks, s.buffered = true, nil, 0
		s.mu.Unlock()
		s.ac.remove(s.id)
		s.h.release(s.box, s.jobRead)
		if cancel {
			go func() { _ = s.h.send(s.ctx, s.ac, proto.Frame{T: "cancel", ID: s.id}) }() // a failed write closes the websocket
		}
	})
}
