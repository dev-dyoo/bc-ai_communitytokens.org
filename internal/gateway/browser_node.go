package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/past5/communitytokens.org/internal/store"
)

const (
	nodeKindDedicated = "dedicated"
	nodeKindWasmTab   = "wasm-tab"

	maxBrowserNodes          = 32
	maxBrowserTickets        = 64
	browserTicketTTL         = 45 * time.Second
	browserAuthTimeout       = 10 * time.Second
	browserCallTimeout       = 90 * time.Second
	browserCancelWait        = 90 * time.Second // longest wait for a tab to finish a call it was told to cancel
	browserReadLimit         = 1 << 20
	browserHelloLimit        = 16 << 10 // of the first frame, which anybody may send
	browserMaxTokensCap      = 1024
	browserMaxReportedTokens = 16_384
	browserMaxChatBody       = 256 << 10
	browserMaxTextField      = 64
	browserMaxEngineText     = 64
	browserFrameCost         = 128 // what a waiting frame counts toward maxBuffered beside its text
)

type browserNodeTicket struct {
	ID          string
	KeyID       string
	KeyHash     string
	OwnerBox    string
	VouchedBy   []string
	TrustLabel  string
	DisplayName string
	Model       string
	Engine      string
	ExpiresAt   time.Time
}

// browserNodeEvent is one frame from a tab. A nil token count is one the tab's engine reported none of.
type browserNodeEvent struct {
	Type             string `json:"type"`
	ReqID            string `json:"req_id,omitempty"`
	Delta            string `json:"delta,omitempty"`
	Content          string `json:"content,omitempty"`
	FinishReason     string `json:"finish_reason,omitempty"`
	Message          string `json:"message,omitempty"`
	PromptTokens     *int   `json:"prompt_tokens,omitempty"`
	CompletionTokens *int   `json:"completion_tokens,omitempty"`

	at time.Time // when the gateway read the frame
}

// tokens returns the counts the tab reported, nil for one it left out or one outside 0 to
// browserMaxReportedTokens.
func (ev browserNodeEvent) tokens() (prompt, completion *int) {
	plausible := func(n *int) *int {
		if n == nil || *n < 0 || *n > browserMaxReportedTokens {
			return nil
		}
		return n
	}
	return plausible(ev.PromptTokens), plausible(ev.CompletionTokens)
}

// withBrowserUsage adds usage to a reply: the counts the tab reported, and their total when it
// reported both. A reply with neither count gets no usage (ADR 0014).
func withBrowserUsage(reply map[string]any, prompt, completion *int) map[string]any {
	usage := map[string]any{}
	if prompt != nil {
		usage["prompt_tokens"] = *prompt
	}
	if completion != nil {
		usage["completion_tokens"] = *completion
	}
	if prompt != nil && completion != nil {
		usage["total_tokens"] = *prompt + *completion
	}
	if len(usage) > 0 {
		reply["usage"] = usage
	}
	return reply
}

type browserNode struct {
	id           string
	keyID        string
	keyHash      string
	ownerBox     string
	vouchedBy    []string
	trustLabel   string
	displayName  string
	model        string
	engine       string
	gpu          string
	capabilities []string
	connectedAt  time.Time

	conn   *wsConn // ws, as the hubs hold theirs
	ws     *websocket.Conn
	cancel context.CancelFunc

	callMu sync.Mutex
	call   *browserCall // the call that holds the tab's one slot, nil when it is free

	callsServed  atomic.Int64
	tokensServed atomic.Int64
}

// sendJSON writes v, a frame of type typ, to the tab as wsConn.send does.
func (n *browserNode) sendJSON(ctx context.Context, timeout time.Duration, typ string, v any) error {
	return n.conn.send(ctx, timeout, typ, func(ctx context.Context) error { return wsjson.Write(ctx, n.ws, v) })
}

// tabError is why a tab's call failed: the status for the caller and the ledger, and the message.
type tabError struct {
	status int
	msg    string
}

func (e *tabError) Error() string { return e.msg }

var (
	errTabTimeout     = &tabError{http.StatusGatewayTimeout, "browser node timed out"}
	errTabUnreachable = &tabError{http.StatusServiceUnavailable, "could not reach browser node"}
)

// browserCall is the call that holds a tab's slot, with the frames that wait for a caller who
// reads slowly, up to maxBuffered. The tab's callMu guards the fields after notify.
type browserCall struct {
	reqID  string
	notify chan struct{}

	events   []browserNodeEvent
	buffered int
	err      error // why the call failed, given to the caller after events
	tabDone  bool  // the tab has sent its done or error frame
	ended    bool  // the caller's side is over, and the slot waits for tabDone
}

func (c *browserCall) poke() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (n *browserNode) tryAcquire(reqID string) (*browserCall, bool) {
	n.callMu.Lock()
	defer n.callMu.Unlock()
	if n.call != nil {
		return nil, false
	}
	n.call = &browserCall{reqID: reqID, notify: make(chan struct{}, 1)}
	return n.call, true
}

func (n *browserNode) release(c *browserCall) {
	n.callMu.Lock()
	defer n.callMu.Unlock()
	if n.call == c {
		n.call = nil
	}
}

// end is the end of the caller's side of c. The slot is free once the tab has finished the call too,
// and end reports whether it still works on it.
func (n *browserNode) end(c *browserCall) (working bool) {
	n.callMu.Lock()
	defer n.callMu.Unlock()
	c.ended, c.events = true, nil
	if n.call == c && c.tabDone {
		n.call = nil
	}
	return n.call == c
}

// endBrowserCall ends c. A tab still at work on it is told to cancel, as an agent is (Stream.Close),
// and keeps its slot until it sends the call's done or error frame. A page from before the cancel
// frame ignores it and sends its done when the answer ends. After browserCancelWait the slot is free
// whatever the tab says.
func (g *Gateway) endBrowserCall(ctx context.Context, node *browserNode, c *browserCall) {
	if !node.end(c) {
		return
	}
	g.hub.AfterFunc(browserCancelWait, func() { node.release(c) })
	go func() {
		_ = node.sendJSON(ctx, g.hub.SendTimeout, "cancel", map[string]any{"type": "cancel", "req_id": c.reqID}) // a failed write closes the websocket
	}()
}

func (n *browserNode) isBusy() bool {
	n.callMu.Lock()
	defer n.callMu.Unlock()
	return n.call != nil
}

// deliver takes a frame from the tab for the call that holds its slot. A call whose waiting frames
// outgrow maxBuffered fails, as a box's stream does.
func (n *browserNode) deliver(ev browserNodeEvent) {
	n.callMu.Lock()
	defer n.callMu.Unlock()
	c := n.call
	if c == nil || ev.ReqID != c.reqID || c.tabDone {
		return
	}
	c.tabDone = ev.Type != "chunk"
	if c.ended {
		if c.tabDone {
			n.call = nil
		}
		return
	}
	cost := browserFrameCost + len(ev.Delta) + len(ev.Content)
	switch {
	case c.err != nil, ev.Type == "chunk" && ev.Delta == "":
		return
	case ev.Type == "error":
		c.err = &tabError{http.StatusBadGateway, cleanBrowserText(ev.Message, 160, "browser node error")}
	case c.buffered+cost > maxBuffered:
		c.err, c.events = errTooSlow, nil
	default:
		c.events = append(c.events, ev)
		c.buffered += cost
	}
	c.poke()
}

// next is the call's next chunk or done frame. After the last one it returns why the call failed,
// or ctx's error if ctx ends first.
func (n *browserNode) next(ctx context.Context, c *browserCall) (browserNodeEvent, error) {
	for {
		n.callMu.Lock()
		if len(c.events) > 0 {
			ev := c.events[0]
			c.events[0] = browserNodeEvent{}
			c.events = c.events[1:]
			c.buffered -= browserFrameCost + len(ev.Delta) + len(ev.Content)
			n.callMu.Unlock()
			return ev, nil
		}
		err := c.err
		n.callMu.Unlock()
		if err != nil {
			return browserNodeEvent{}, err
		}
		select {
		case <-c.notify:
		case <-ctx.Done():
			return browserNodeEvent{}, ctx.Err()
		}
	}
}

// fail ends c with err, unless the tab has finished it or it has failed already.
func (n *browserNode) fail(c *browserCall, err error) {
	n.callMu.Lock()
	defer n.callMu.Unlock()
	if !c.tabDone && c.err == nil {
		c.err = err
		c.poke()
	}
}

// expire ends c at its time limit, with any of the answer that still waits for its caller, so a slow
// caller holds the slot no longer. A call that has failed already keeps its reason.
func (n *browserNode) expire(c *browserCall) {
	n.callMu.Lock()
	defer n.callMu.Unlock()
	if c.err == nil {
		c.err = errTabTimeout
	}
	c.events = nil
	c.poke()
}

// failActive ends the call on a tab that is going away, if there is one, and frees the slot.
func (n *browserNode) failActive(msg string) {
	n.callMu.Lock()
	c := n.call
	n.call = nil
	n.callMu.Unlock()
	if c != nil {
		n.fail(c, &tabError{http.StatusServiceUnavailable, msg})
	}
}

type browserNodeState struct {
	mu      sync.Mutex
	tickets map[string]browserNodeTicket
	nodes   map[string]*browserNode
	byKey   map[string]string // keyID -> node ID (enforces 1 active tab per vouched key)
}

func (s *browserNodeState) initLocked() {
	if s.tickets == nil {
		s.tickets = map[string]browserNodeTicket{}
	}
	if s.nodes == nil {
		s.nodes = map[string]*browserNode{}
	}
	if s.byKey == nil {
		s.byKey = map[string]string{}
	}
}

func (s *browserNodeState) pruneTicketsLocked(now time.Time) {
	for tok, t := range s.tickets {
		if now.After(t.ExpiresAt) {
			delete(s.tickets, tok)
		}
	}
}

type browserNodeView struct {
	ID           string    `json:"id"`
	NodeKind     string    `json:"node_kind"`
	TrustLabel   string    `json:"trust_label"`
	DisplayName  string    `json:"display_name"`
	VouchedBy    []string  `json:"vouched_by"`
	Model        string    `json:"model"`
	Engine       string    `json:"engine"`
	GPU          string    `json:"gpu"`
	Capabilities []string  `json:"capabilities"`
	Slots        int       `json:"slots"`
	Busy         bool      `json:"busy"`
	CallsServed  int64     `json:"calls_served"`
	TokensServed int64     `json:"tokens_served"`
	ConnectedAt  time.Time `json:"connected_at"`
	APIBase      string    `json:"api_base"`
	Endpoint     string    `json:"endpoint"`
}

func (n *browserNode) view(baseURL string) browserNodeView {
	vouchers := slices.Clone(n.vouchedBy)
	if vouchers == nil {
		vouchers = []string{}
	}
	caps := slices.Clone(n.capabilities)
	if len(caps) == 0 {
		caps = []string{"chat"}
	}
	return browserNodeView{
		ID:           n.id,
		NodeKind:     nodeKindWasmTab,
		TrustLabel:   n.trustLabel,
		DisplayName:  n.displayName,
		VouchedBy:    vouchers,
		Model:        n.model,
		Engine:       n.engine,
		GPU:          n.gpu,
		Capabilities: caps,
		Slots:        1,
		Busy:         n.isBusy(),
		CallsServed:  n.callsServed.Load(),
		TokensServed: n.tokensServed.Load(),
		ConnectedAt:  n.connectedAt,
		APIBase:      baseURL + "/api/browser-nodes/" + n.id + "/v1",
		Endpoint:     "/api/browser-nodes/" + n.id + "/v1/chat/completions",
	}
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func cleanBrowserText(s string, maxLen int, fallback string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if b.Len() >= maxLen {
			break
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return fallback
	}
	return out
}

// verifyBrowserWorkerKeyHash checks that keyHash belongs to an active key that is either an
// enabled box owner key or a consumer key with at least one active Community KYC peer vouch.
func (g *Gateway) verifyBrowserWorkerKeyHash(ctx context.Context, keyHash string) (key store.Key, vouchers []string, trustLabel string, status int, msg string) {
	k, err := g.st.KeyByHash(ctx, keyHash)
	if errors.Is(err, store.ErrNoRows) || (err == nil && k.Disabled) {
		return store.Key{}, nil, "", http.StatusUnauthorized, "invalid or disabled key"
	}
	if err == nil && k.IsExpired(g.now()) {
		return store.Key{}, nil, "", http.StatusUnauthorized, errMsgSessionEnded
	}
	if err != nil {
		log.Printf("browser node key lookup: %v", err)
		return store.Key{}, nil, "", http.StatusInternalServerError, "internal error"
	}
	trust, err := keyTrustOf(ctx, g.st, k)
	if err != nil {
		log.Printf("browser node trust lookup: %v", err)
		return store.Key{}, nil, "", http.StatusInternalServerError, "internal error"
	}
	switch {
	case trust == trustOwner:
		return k, []string{k.OwnerBox}, "Box owner browser tab", http.StatusOK, ""
	case k.OwnerBox != "":
		// The owner key of a disabled or missing box shares no tab, whatever vouches it holds.
		return store.Key{}, nil, "", http.StatusForbidden, "box is disabled"
	case trust == trustNone:
		return store.Key{}, nil, "", http.StatusForbidden, "sharing a browser tab requires a peer-vouched key or a box owner key"
	}
	vs, err := g.st.ActiveVouchers(ctx, store.VouchSubjectKey, k.ID)
	if err != nil {
		log.Printf("browser node vouch lookup: %v", err)
		return store.Key{}, nil, "", http.StatusInternalServerError, "internal error"
	}
	if len(vs) == 0 { // revoked between the two reads
		return store.Key{}, nil, "", http.StatusForbidden, "sharing a browser tab requires a peer-vouched key or a box owner key"
	}
	return k, vs, "Vouched browser tab", http.StatusOK, ""
}

// postBrowserNodeSession validates a peer-vouched consumer key or box owner key and mints a
// short-lived single-use session token for upgrading GET /agent/browser.
func (g *Gateway) postBrowserNodeSession(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	raw, ok := bearer(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "a peer-vouched key or box owner key is required")
		return
	}
	keyHash := hashSecret(raw)
	k, vouchers, trustLabel, status, msg := g.verifyBrowserWorkerKeyHash(sctx, keyHash)
	if status != http.StatusOK {
		writeError(w, status, msg)
		return
	}

	var req struct {
		DisplayName string `json:"display_name"`
		Model       string `json:"model"`
		Engine      string `json:"engine"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
	if err != nil {
		bodyFailed(w, err)
		return
	}
	if len(body) > maxJSONBody {
		writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}

	now := g.now()
	g.browserNodes.mu.Lock()
	g.browserNodes.initLocked()
	g.browserNodes.pruneTicketsLocked(now)
	_, replacing := g.browserNodes.byKey[k.ID]
	if !replacing && len(g.browserNodes.nodes) >= maxBrowserNodes {
		g.browserNodes.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "browser node pool is full")
		return
	}
	if len(g.browserNodes.tickets) >= maxBrowserTickets {
		g.browserNodes.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, "too many pending browser node sessions")
		return
	}
	id := "tab-" + randomHex(4)
	tok := "ctb_" + randomHex(24)
	defaultName := "Browser Tab (" + vouchers[0] + ")"
	ticket := browserNodeTicket{
		ID:          id,
		KeyID:       k.ID,
		KeyHash:     keyHash,
		OwnerBox:    k.OwnerBox,
		VouchedBy:   vouchers,
		TrustLabel:  trustLabel,
		DisplayName: cleanBrowserText(req.DisplayName, browserMaxTextField, defaultName),
		Model:       cleanBrowserText(req.Model, browserMaxTextField, "browser-wasm"),
		Engine:      cleanBrowserText(req.Engine, browserMaxEngineText, "WebAssembly"),
		ExpiresAt:   now.Add(browserTicketTTL),
	}
	g.browserNodes.tickets[tok] = ticket
	g.browserNodes.mu.Unlock()

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":                 id,
		"session_token":      tok,
		"ws_path":            "/agent/browser",
		"node_kind":          nodeKindWasmTab,
		"trust_label":        trustLabel,
		"vouched_by":         vouchers,
		"expires_in_seconds": int(browserTicketTTL / time.Second),
	})
}

// serveBrowserAgent upgrades GET /agent/browser and authenticates the browser worker using its
// first JSON frame so session tokens stay out of URLs and server logs.
func (g *Gateway) serveBrowserAgent(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(browserHelloLimit)

	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()

	authCtx, authCancel := context.WithTimeout(ctx, browserAuthTimeout)
	var hello struct {
		Type        string `json:"type"`
		Token       string `json:"token"`
		Model       string `json:"model"`
		DisplayName string `json:"display_name"`
		Engine      string `json:"engine"`
		GPU         string `json:"gpu"`
	}
	err = wsjson.Read(authCtx, ws, &hello)
	authCancel()
	if err != nil || hello.Type != "auth" || strings.TrimSpace(hello.Token) == "" {
		_ = ws.Close(websocket.StatusPolicyViolation, "auth frame required")
		return
	}

	now := g.now()
	g.browserNodes.mu.Lock()
	g.browserNodes.initLocked()
	g.browserNodes.pruneTicketsLocked(now)
	ticket, ok := g.browserNodes.tickets[hello.Token]
	if ok {
		delete(g.browserNodes.tickets, hello.Token)
	}
	g.browserNodes.mu.Unlock()
	if !ok || now.After(ticket.ExpiresAt) {
		_ = ws.Close(websocket.StatusPolicyViolation, "invalid or expired session token")
		return
	}

	// Re-verify the underlying key and active peer vouches before admitting the tab.
	_, vouchers, trustLabel, status, _ := g.verifyBrowserWorkerKeyHash(ctx, ticket.KeyHash)
	if status != http.StatusOK {
		_ = ws.Close(websocket.StatusPolicyViolation, "key or vouch no longer active")
		return
	}

	ws.SetReadLimit(browserReadLimit)
	node := &browserNode{
		id:           ticket.ID,
		keyID:        ticket.KeyID,
		keyHash:      ticket.KeyHash,
		ownerBox:     ticket.OwnerBox,
		vouchedBy:    vouchers,
		trustLabel:   trustLabel,
		displayName:  cleanBrowserText(hello.DisplayName, browserMaxTextField, ticket.DisplayName),
		model:        cleanBrowserText(hello.Model, browserMaxTextField, ticket.Model),
		engine:       cleanBrowserText(hello.Engine, browserMaxEngineText, ticket.Engine),
		gpu:          cleanBrowserText(hello.GPU, browserMaxEngineText, "Browser CPU/GPU"),
		capabilities: []string{"chat"},
		connectedAt:  now,
		conn:         newWSConn(ws, "tab", "browser node "+ticket.ID, browserReadLimit),
		ws:           ws,
		cancel:       cancel,
	}

	var replaced *browserNode
	g.browserNodes.mu.Lock()
	if oldID, exists := g.browserNodes.byKey[node.keyID]; exists {
		if old := g.browserNodes.nodes[oldID]; old != nil {
			replaced = old
			delete(g.browserNodes.nodes, oldID)
		}
	}
	if len(g.browserNodes.nodes) >= maxBrowserNodes {
		g.browserNodes.mu.Unlock()
		_ = ws.Close(websocket.StatusTryAgainLater, "browser node pool is full")
		return
	}
	g.browserNodes.nodes[node.id] = node
	g.browserNodes.byKey[node.keyID] = node.id
	g.browserNodes.mu.Unlock()

	if err := g.st.RecordBrowserTab(context.WithoutCancel(ctx), node.id, node.keyID, node.displayName, node.model, now); err != nil {
		log.Printf("browser node %s: record tab: %v", node.id, err)
	}

	if replaced != nil {
		replaced.failActive("replaced by a newer browser tab on the same key")
		replaced.cancel()
		_ = replaced.ws.Close(websocket.StatusNormalClosure, "replaced by newer tab")
	}

	defer func() {
		_ = ws.CloseNow() // first, so a call that takes the slot after failActive fails at its write
		node.failActive("browser tab disconnected")
		g.browserNodes.mu.Lock()
		if cur := g.browserNodes.nodes[node.id]; cur == node {
			delete(g.browserNodes.nodes, node.id)
		}
		if curID := g.browserNodes.byKey[node.keyID]; curID == node.id {
			delete(g.browserNodes.byKey, node.keyID)
		}
		g.browserNodes.mu.Unlock()
	}()

	if err := node.sendJSON(ctx, g.hub.SendTimeout, "welcome", map[string]any{
		"type":        "welcome",
		"id":          node.id,
		"node_kind":   nodeKindWasmTab,
		"trust_label": node.trustLabel,
		"vouched_by":  node.vouchedBy,
		"api_base":    g.baseURL() + "/api/browser-nodes/" + node.id + "/v1",
		"endpoint":    "/api/browser-nodes/" + node.id + "/v1/chat/completions",
	}); err != nil {
		return
	}

	// The hub's heartbeat: a ping every PingEvery, and the end of a tab silent for OfflineAfter. A
	// call checks the tab's key and vouch itself.
	var beat sync.WaitGroup
	node.conn.open(g.now())
	node.conn.startHeartbeat(&beat, g.hub.pulse(), func() string { return "" }, func() error {
		return node.sendJSON(ctx, g.hub.SendTimeout, "ping", map[string]any{"type": "ping"}) // a failed write closes the websocket
	})
	defer func() {
		cancel()
		close(node.conn.done)
		beat.Wait()
	}()

	for {
		var ev browserNodeEvent
		if err := wsjson.Read(ctx, ws, &ev); err != nil {
			return
		}
		ev.at = g.now()
		node.conn.touch(ev.at)
		switch ev.Type {
		case "pong", "ping":
		case "chunk", "done", "error":
			node.deliver(ev)
		}
	}
}

func (g *Gateway) listBrowserNodeViews() []browserNodeView {
	base := g.baseURL()
	g.browserNodes.mu.Lock()
	defer g.browserNodes.mu.Unlock()
	out := make([]browserNodeView, 0, len(g.browserNodes.nodes))
	for _, n := range g.browserNodes.nodes {
		out = append(out, n.view(base))
	}
	slices.SortFunc(out, func(a, b browserNodeView) int {
		if !a.ConnectedAt.Equal(b.ConnectedAt) {
			if a.ConnectedAt.Before(b.ConnectedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (g *Gateway) countOnlineBrowserTabs() int {
	g.browserNodes.mu.Lock()
	defer g.browserNodes.mu.Unlock()
	return len(g.browserNodes.nodes)
}

// recordBrowserUsage writes the ledger row of a call that reached a tab, with the status it ended
// with. A served one also counts in the tab's totals.
func (g *Gateway) recordBrowserUsage(ctx context.Context, node *browserNode, keyID, model string, started, firstTokenAt time.Time, status int, prompt, completion *int) {
	var ttft *int
	if !firstTokenAt.IsZero() {
		ms := max(int(firstTokenAt.Sub(started).Milliseconds()), 0)
		ttft = &ms
	}
	durMS := max(int(g.now().Sub(started).Milliseconds()), 0)
	if status == http.StatusOK {
		node.callsServed.Add(1)
		for _, n := range []*int{prompt, completion} {
			if n != nil {
				node.tokensServed.Add(int64(*n))
			}
		}
	}
	if err := g.st.InsertUsage(ctx, store.Usage{
		ID:               newID(),
		TS:               started,
		Box:              node.id,
		KeyID:            keyID,
		Model:            model,
		PromptTokens:     prompt,
		CompletionTokens: completion,
		TTFTMS:           ttft,
		DurationMS:       durMS,
		Status:           status,
	}); err != nil {
		log.Printf("browser node %s: usage: %v", node.id, err) //nolint:gosec // G706: node.id is generated server-side as tab-<hex>
	}
}

func (g *Gateway) listBrowserNodes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, g.listBrowserNodeViews())
}

// listBrowserNodeModels answers GET /api/browser-nodes/{id}/v1/models in OpenAI list format so
// standard OpenAI SDKs configured with base_url=https://<host>/api/browser-nodes/<id>/v1 can
// discover the browser tab's model cleanly.
func (g *Gateway) listBrowserNodeModels(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	g.browserNodes.mu.Lock()
	node := g.browserNodes.nodes[id]
	g.browserNodes.mu.Unlock()
	if node == nil {
		writeError(w, http.StatusNotFound, "browser node is not online")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data": []map[string]any{{
			"id":       node.model,
			"object":   "model",
			"created":  node.connectedAt.Unix(),
			"owned_by": node.id,
		}},
	})
}

// recheckBrowserNode checks the key and vouches behind a tab for a call and returns its vouchers and
// the status of verifyBrowserWorkerKeyHash. A refusal, 401 or 403, disconnects the tab. A database
// error, 500, says nothing about the tab, which stays.
func (g *Gateway) recheckBrowserNode(ctx context.Context, node *browserNode) (vouchers []string, status int) {
	_, vouchers, _, status, _ = g.verifyBrowserWorkerKeyHash(ctx, node.keyHash)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		node.failActive("vouch or key revoked")
		node.cancel()
		_ = node.ws.Close(websocket.StatusPolicyViolation, "vouch or key revoked")
	}
	return vouchers, status
}

// mayCallTab reports whether the caller may call a browser tab, and answers the call when not. A
// tab takes any key until admin require-vouch is on, when it takes the keys a box does.
func (g *Gateway) mayCallTab(ctx context.Context, w http.ResponseWriter, ca *callerAccess) bool {
	ok, err := ca.mayCall(ctx, "", false)
	if err != nil {
		internalError(w, "browser node caller vouch", err)
		return false
	}
	if !ok {
		writeError(w, http.StatusForbidden, ca.refusal())
	}
	return ok
}

// proxyBrowserNodeChat relays an explicit opt-in OpenAI-compatible chat completion to one live
// vouched browser node. It never intercepts default box routing and enforces slots=1 + live vouch
// revocation checks before forwarding.
func (g *Gateway) proxyBrowserNodeChat(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	rawKey, ok := bearer(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "API key required")
		return
	}
	callerKey, err := g.st.KeyByHash(sctx, hashSecret(rawKey))
	if errors.Is(err, store.ErrNoRows) || (err == nil && callerKey.Disabled) {
		writeError(w, http.StatusUnauthorized, "invalid API key")
		return
	}
	if err == nil && callerKey.IsExpired(g.now()) {
		writeError(w, http.StatusUnauthorized, errMsgSessionEnded)
		return
	}
	if err != nil {
		internalError(w, "browser node caller auth", err)
		return
	}
	// A call to a tab spends the caller's per-key rate limit, the same count a box call spends.
	ok, err = g.proxy.allow(sctx, callerKey.ID, g.now())
	if err != nil {
		internalError(w, "browser node rate limit", err)
		return
	}
	if !ok {
		writeError(w, http.StatusTooManyRequests, "rate limit")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	g.browserNodes.mu.Lock()
	node := g.browserNodes.nodes[id]
	g.browserNodes.mu.Unlock()
	if node == nil {
		writeError(w, http.StatusNotFound, "browser node is not online")
		return
	}
	if !g.mayCallTab(sctx, w, g.proxy.accessOf(callerKey)) {
		return
	}

	// Re-check that the browser worker's key and vouch(es) are still active before forwarding.
	vouchers, vStatus := g.recheckBrowserNode(sctx, node)
	switch vStatus {
	case http.StatusOK:
	case http.StatusInternalServerError:
		writeError(w, vStatus, "internal error")
		return
	default:
		writeError(w, http.StatusServiceUnavailable, "browser node is no longer vouched")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, browserMaxChatBody+1))
	if err != nil {
		bodyFailed(w, err)
		return
	}
	if len(body) > browserMaxChatBody {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	g.serveBrowserNodeChat(w, r, node, callerKey, vouchers, body)
}

func (g *Gateway) listOnlineBrowserNodes() []*browserNode {
	g.browserNodes.mu.Lock()
	defer g.browserNodes.mu.Unlock()
	out := make([]*browserNode, 0, len(g.browserNodes.nodes))
	for _, n := range g.browserNodes.nodes {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b *browserNode) int {
		return strings.Compare(a.id, b.id)
	})
	return out
}

// serveBrowserNodeChat relays body to node and answers its caller. A tab has one model and answers with it
// whatever model the call names, so the answer, its header and the ledger name the tab's own.
func (g *Gateway) serveBrowserNodeChat(w http.ResponseWriter, r *http.Request, node *browserNode, callerKey store.Key, vouchers []string, body []byte) {
	sctx := context.WithoutCancel(r.Context())
	if len(body) > browserMaxChatBody {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	var req struct {
		Model       string            `json:"model"`
		Messages    []json.RawMessage `json:"messages"`
		MaxTokens   int               `json:"max_tokens"`
		Temperature *float64          `json:"temperature,omitempty"`
		Stream      bool              `json:"stream"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "messages are required")
		return
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = 256
	}
	req.MaxTokens = min(req.MaxTokens, browserMaxTokensCap)
	if err := checkModelName(req.Model); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	model := node.model

	reqID := "breq_" + randomHex(8)
	call, acquired := node.tryAcquire(reqID)
	if !acquired {
		writeError(w, http.StatusTooManyRequests, "browser node is busy (1 slot)")
		return
	}
	defer g.endBrowserCall(sctx, node, call)

	ctx := r.Context()
	started := g.now()
	stopTimer := g.hub.AfterFunc(browserCallTimeout, func() { node.expire(call) })
	defer stopTimer()

	var firstTokenAt time.Time
	record := func(status int, prompt, completion *int) {
		g.recordBrowserUsage(sctx, node, callerKey.ID, model, started, firstTokenAt, status, prompt, completion)
	}
	out := g.proxy.consumerWriter(w)
	// left records a caller who has gone, which a failed write says, with any counts the tab reported.
	left := func(prompt, completion *int) { record(statusOf(context.Canceled), prompt, completion) }
	begun := false // the stream's first event has gone out
	// fail ends the call as the hub's relay ends a box's (Proxy.relayStream): a caller still there gets
	// the error, as the reply's status or as the last event of a stream that has begun, and the ledger
	// gets the status.
	fail := func(err error) {
		if ctx.Err() != nil {
			record(statusOf(ctx.Err()), nil, nil)
			return
		}
		status := statusOf(err)
		var te *tabError
		if errors.As(err, &te) {
			status = te.status
		}
		if begun {
			_ = out([]byte("data: " + string(errorJSON(err.Error())) + "\n\n"))
		} else {
			writeError(w, status, err.Error())
		}
		record(status, nil, nil)
	}

	if err := node.sendJSON(sctx, g.hub.SendTimeout, "req", map[string]any{
		"type":        "req",
		"req_id":      reqID,
		"model":       model,
		"messages":    req.Messages,
		"max_tokens":  req.MaxTokens,
		"temperature": req.Temperature,
		"stream":      req.Stream,
	}); err != nil {
		fail(errTabUnreachable)
		return
	}

	created := started.Unix()
	completionID := "chatcmpl-" + randomHex(8)
	setHeaders := func() {
		w.Header().Set("X-CT-Box", node.id)
		w.Header().Set("X-CT-Model", model)
		w.Header().Set("X-CT-Node-Kind", nodeKindWasmTab)
	}
	reply := func(object string, choice map[string]any) map[string]any {
		choice["index"] = 0
		return map[string]any{
			"id":              completionID,
			"object":          object,
			"created":         created,
			"model":           model,
			"communitytokens": unifiedAttribution{Node: node.id, Model: model, NodeKind: nodeKindWasmTab},
			"ct_node_kind":    nodeKindWasmTab,
			"ct_vouched_by":   vouchers,
			"choices":         []map[string]any{choice},
		}
	}
	finishOf := func(ev browserNodeEvent) string {
		if ev.FinishReason == "" {
			return "stop"
		}
		return ev.FinishReason
	}

	if req.Stream {
		event := func(v map[string]any, after string) error {
			if !begun {
				begun = true
				setHeaders()
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("X-Accel-Buffering", "no")
			}
			b, _ := json.Marshal(v)
			return out([]byte("data: " + string(b) + "\n\n" + after))
		}
		words := func(text string, at time.Time) error {
			if firstTokenAt.IsZero() {
				firstTokenAt = at
			}
			return event(reply("chat.completion.chunk", map[string]any{"delta": map[string]any{"content": text}}), "")
		}
		for {
			ev, err := node.next(ctx, call)
			if err != nil {
				fail(err)
				return
			}
			if ev.Type == "chunk" {
				if words(ev.Delta, ev.at) != nil {
					left(nil, nil)
					return
				}
				continue
			}
			prompt, completion := ev.tokens()
			if !begun && ev.Content != "" && words(ev.Content, ev.at) != nil {
				left(prompt, completion)
				return
			}
			if event(withBrowserUsage(reply("chat.completion.chunk", map[string]any{
				"delta":         map[string]any{},
				"finish_reason": finishOf(ev),
			}), prompt, completion), "data: [DONE]\n\n") != nil {
				left(prompt, completion)
				return
			}
			record(http.StatusOK, prompt, completion)
			return
		}
	}

	var buf strings.Builder
	for {
		ev, err := node.next(ctx, call)
		if err != nil {
			fail(err)
			return
		}
		if ev.Type == "chunk" {
			if firstTokenAt.IsZero() {
				firstTokenAt = ev.at
			}
			buf.WriteString(ev.Delta)
			continue
		}
		content := buf.String()
		if content == "" {
			content = ev.Content
		}
		prompt, completion := ev.tokens()
		setHeaders()
		w.Header().Set("Content-Type", "application/json")
		b, _ := json.Marshal(withBrowserUsage(reply("chat.completion", map[string]any{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": finishOf(ev),
		}), prompt, completion))
		if out(append(b, '\n')) != nil {
			left(prompt, completion)
			return
		}
		record(http.StatusOK, prompt, completion)
		return
	}
}
