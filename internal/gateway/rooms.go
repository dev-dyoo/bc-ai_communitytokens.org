package gateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/past5/communitytokens.org/internal/store"
)

// Co-Create rooms (ADR 0032): opening a room and posting in one take an enabled key; reading a
// room and its stream take the room code alone, inside two limits per client address (#373).
const (
	maxRooms        = 32
	maxRoomsPerKey  = 3
	roomTTL         = 45 * time.Minute
	maxRoomMessages = 80
	maxRoomMembers  = 32
	maxRoomTitle    = 64
	maxRoomAuthor   = 32
	maxRoomText     = 4000
	maxRoomModel    = 64
	roomPostGap     = 400 * time.Millisecond
	// A page reads the room once and opens one stream, so 150 people behind one venue address can
	// join inside a minute and stay.
	roomReadsIPPerMinute = 300
	maxRoomStreamsPerIP  = 150
	roomKeepalive        = 20 * time.Second
	roomSaltBytes        = 16
	roomTagLen           = 5
	roomCodeLen          = 8
	// roomCodeAlphabet is the lowercase letters and digits less 0, 1, i, l and o, which read
	// alike. A word and 8 of these give 16 * 31^8 codes, about 2^43.6.
	roomCodeAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"
)

var roomWords = []string{
	"cedar", "maple", "birch", "spruce", "hemlock", "arbutus", "alder", "willow",
	"orca", "raven", "heron", "salmon", "otter", "eagle", "harbor", "cove",
}

var roomCodeRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,31}$`)

func validRoomCode(s string) bool { return roomCodeRE.MatchString(s) }

// roomMessage is one ephemeral message inside a co-creative group room. Kept strictly in memory;
// never written to SQLite or logged. Tag marks the key that posted it (chatRoom.tag).
type roomMessage struct {
	ID     int64     `json:"id"`
	Author string    `json:"author"`
	Kind   string    `json:"kind"` // "human" or "ai"
	Text   string    `json:"text"`
	Box    string    `json:"box,omitempty"`
	Model  string    `json:"model,omitempty"`
	Tag    string    `json:"tag"`
	TS     time.Time `json:"ts"`
}

// roomSnapshot is a room as readers see it. Each member reads "Name #tag".
type roomSnapshot struct {
	Code      string        `json:"code"`
	Title     string        `json:"title"`
	Members   []string      `json:"members"`
	Messages  []roomMessage `json:"messages"`
	CreatedAt time.Time     `json:"created_at"`
}

// chatRoom is one open room. opener (the id of the key that opened it) and salt stay in the
// gateway and go in no answer.
type chatRoom struct {
	code      string
	title     string
	opener    string
	salt      []byte
	createdAt time.Time
	touchedAt time.Time
	nextID    int64
	members   []string
	messages  []roomMessage
	subs      map[chan roomMessage]struct{}
}

// roomState holds ephemeral co-creative group chat rooms in memory only.
type roomState struct {
	mu     sync.Mutex
	rooms  map[string]*chatRoom
	lastBy map[string]time.Time // key id -> last post time, dropped by the first post a gap or more later
	// streamsBy counts the open streams of each client address. An address with none is not in it.
	streamsBy map[string]int
}

func randomRoomCode() string {
	var b strings.Builder
	b.WriteString(roomWords[randInt(len(roomWords))])
	b.WriteByte('-')
	for range roomCodeLen {
		b.WriteByte(roomCodeAlphabet[randInt(len(roomCodeAlphabet))])
	}
	return b.String()
}

func randInt(maxN int) int {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(maxN)))
	if err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return int(n.Int64())
}

func newRoomSalt() []byte {
	b := make([]byte, roomSaltBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return b
}

// tag is the mark keyID's posts carry in this room: 5 lowercase base32 characters of
// SHA-256(salt, key id). Each room has its own salt, so one key's tag differs from room to room
// and shares nothing with the key's ledger label.
func (rm *chatRoom) tag(keyID string) string {
	sum := sha256.Sum256(append(append([]byte{}, rm.salt...), keyID...))
	return strings.ToLower(b32.EncodeToString(sum[:]))[:roomTagLen]
}

// cleanRoomName cleans a typed name or a model as banter cleans a line, and drops '#' and the
// signs that read as one: U+FE5F and U+FF03, which NFKC folds to '#', and U+266F. The gateway's
// tag then comes last and alone.
func cleanRoomName(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '#', '\ufe5f', '\uff03', '\u266f':
			return -1
		}
		return r
	}, s)
	return cleanBanterText(s, limit)
}

// cleanRoomMessage strips control and bidi formatting characters while preserving intentional
// newlines and spaces for multi-line messages and code snippets.
func cleanRoomMessage(s string, limit int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	runes := []rune(out)
	if len(runes) > limit {
		return strings.TrimSpace(string(runes[:limit]))
	}
	return out
}

// closeLocked ends code's streams and drops the room.
func (rs *roomState) closeLocked(code string) {
	for ch := range rs.rooms[code].subs {
		close(ch)
	}
	delete(rs.rooms, code)
}

// expireLocked drops every room idle for longer than roomTTL.
func (rs *roomState) expireLocked(now time.Time) {
	for code, rm := range rs.rooms {
		if now.Sub(rm.touchedAt) > roomTTL {
			rs.closeLocked(code)
		}
	}
}

// makeSpaceLocked closes the least recently touched room that has no live stream until fewer than
// maxRooms remain. It reports false when every room has a stream: a watched room stays open.
func (rs *roomState) makeSpaceLocked() bool {
	for len(rs.rooms) >= maxRooms {
		var code string
		var at time.Time
		for c, rm := range rs.rooms {
			if len(rm.subs) > 0 {
				continue
			}
			if code == "" || rm.touchedAt.Before(at) {
				code, at = c, rm.touchedAt
			}
		}
		if code == "" {
			return false
		}
		rs.closeLocked(code)
	}
	return true
}

// openedByLocked counts the open rooms that keyID opened.
func (rs *roomState) openedByLocked(keyID string) int {
	n := 0
	for _, rm := range rs.rooms {
		if rm.opener == keyID {
			n++
		}
	}
	return n
}

// pruneGapsLocked drops each post time roomPostGap old or older. Each post calls it, so a key id
// stays in lastBy until the first post on the gateway a gap or more after its own.
func (rs *roomState) pruneGapsLocked(now time.Time) {
	for id, at := range rs.lastBy {
		if now.Sub(at) >= roomPostGap {
			delete(rs.lastBy, id)
		}
	}
}

// addMember lists name with its poster's tag, once.
func (rm *chatRoom) addMember(name, tag string) {
	if name == "" {
		return
	}
	member := name + " #" + tag
	for _, m := range rm.members {
		if strings.EqualFold(m, member) {
			return
		}
	}
	if len(rm.members) >= maxRoomMembers {
		rm.members = rm.members[1:]
	}
	rm.members = append(rm.members, member)
}

func (rm *chatRoom) snapshot() roomSnapshot {
	members := append([]string{}, rm.members...)
	msgs := append([]roomMessage{}, rm.messages...)
	return roomSnapshot{
		Code:      rm.code,
		Title:     rm.title,
		Members:   members,
		Messages:  msgs,
		CreatedAt: rm.createdAt,
	}
}

// roomBoxKnown reports whether name is an enrolled, enabled box or an online browser tab.
func (g *Gateway) roomBoxKnown(ctx context.Context, name string) (bool, error) {
	g.browserNodes.mu.Lock()
	_, online := g.browserNodes.nodes[name]
	g.browserNodes.mu.Unlock()
	if online {
		return true, nil
	}
	b, err := g.st.GetBox(ctx, name)
	if errors.Is(err, store.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !b.Disabled, nil
}

// createRoom opens a new ephemeral co-creative group room (POST /api/rooms). It takes an enabled
// key, and one key holds at most maxRoomsPerKey open rooms.
func (g *Gateway) createRoom(w http.ResponseWriter, r *http.Request) {
	k, ok := g.authKey(context.WithoutCancel(r.Context()), w, r, "room auth")
	if !ok {
		return
	}
	var req struct {
		Title  string `json:"title"`
		Handle string `json:"handle"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, maxJSONBody, &req) {
			return
		}
	}
	title := cleanBanterText(req.Title, maxRoomTitle)
	if title == "" {
		title = "Co-Create Room"
	}
	handle := cleanRoomName(req.Handle, maxRoomAuthor)
	if teamName(handle) || teamTitle(title) {
		writeError(w, http.StatusBadRequest, errMsgTeamName)
		return
	}
	now := g.now().UTC()

	g.rooms.mu.Lock()
	if g.rooms.rooms == nil {
		g.rooms.rooms = map[string]*chatRoom{}
	}
	g.rooms.expireLocked(now)
	if g.rooms.openedByLocked(k.ID) >= maxRoomsPerKey {
		g.rooms.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf(
			"this key has %d open rooms: use one of them, or wait until one is idle for %d minutes",
			maxRoomsPerKey, int(roomTTL/time.Minute)))
		return
	}
	if !g.rooms.makeSpaceLocked() {
		g.rooms.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "every room is in use: try again later")
		return
	}
	var code string
	for range 10 {
		cand := randomRoomCode()
		if _, exists := g.rooms.rooms[cand]; !exists {
			code = cand
			break
		}
	}
	if code == "" {
		g.rooms.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "could not allocate room code")
		return
	}
	rm := &chatRoom{
		code:      code,
		title:     title,
		opener:    k.ID,
		salt:      newRoomSalt(),
		createdAt: now,
		touchedAt: now,
		members:   []string{},
		messages:  []roomMessage{},
		subs:      map[chan roomMessage]struct{}{},
	}
	rm.addMember(handle, rm.tag(k.ID))
	g.rooms.rooms[code] = rm
	snap := rm.snapshot()
	g.rooms.mu.Unlock()

	writeJSON(w, http.StatusOK, snap)
}

// allowRoomRead spends one of the client address's room reads, whatever code it asks for. It
// answers 429 and reports false when the address has none left this minute.
func (g *Gateway) allowRoomRead(w http.ResponseWriter, r *http.Request) bool {
	if g.roomReadIP.allow(g.clientNetwork(r), g.now(), roomReadsIPPerMinute, 0) {
		return true
	}
	w.Header().Set("Retry-After", "60")
	writeError(w, http.StatusTooManyRequests, "too many room reads from this address: try again in a minute")
	return false
}

// getRoom returns the current snapshot of a room (GET /api/rooms/{code}).
func (g *Gateway) getRoom(w http.ResponseWriter, r *http.Request) {
	if !g.allowRoomRead(w, r) {
		return
	}
	code := strings.ToLower(strings.TrimSpace(r.PathValue("code")))
	if !validRoomCode(code) {
		writeError(w, http.StatusBadRequest, "invalid room code")
		return
	}
	now := g.now().UTC()
	g.rooms.mu.Lock()
	rm, ok := g.rooms.rooms[code]
	if ok && now.Sub(rm.touchedAt) > roomTTL {
		g.rooms.closeLocked(code)
		ok = false
	}
	if !ok {
		g.rooms.mu.Unlock()
		writeError(w, http.StatusNotFound, "room not found or expired")
		return
	}
	snap := rm.snapshot()
	g.rooms.mu.Unlock()

	writeJSON(w, http.StatusOK, snap)
}

// postRoomMessage appends a human or AI message to a room and broadcasts it to all live listeners
// (POST /api/rooms/{code}/messages). It takes an enabled key, and the message carries that key's
// tag in this room.
func (g *Gateway) postRoomMessage(w http.ResponseWriter, r *http.Request) {
	sctx := context.WithoutCancel(r.Context())
	k, ok := g.authKey(sctx, w, r, "room auth")
	if !ok {
		return
	}
	code := strings.ToLower(strings.TrimSpace(r.PathValue("code")))
	if !validRoomCode(code) {
		writeError(w, http.StatusBadRequest, "invalid room code")
		return
	}
	var req struct {
		Author string `json:"author"`
		Text   string `json:"text"`
		Kind   string `json:"kind"`
		Box    string `json:"box"`
		Model  string `json:"model"`
	}
	if !decodeJSON(w, r, maxJSONBody, &req) {
		return
	}
	author := cleanRoomName(req.Author, maxRoomAuthor)
	if author == "" {
		writeError(w, http.StatusBadRequest, "author is required")
		return
	}
	text := cleanRoomMessage(req.Text, maxRoomText)
	if text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "human"
	}
	if kind != "human" && kind != "ai" {
		writeError(w, http.StatusBadRequest, `kind must be "human" or "ai"`)
		return
	}
	model := cleanRoomName(req.Model, maxRoomModel)
	switch {
	case kind == "human" && teamName(author):
		writeError(w, http.StatusBadRequest, errMsgTeamName)
		return
	case kind == "ai": // the page sends what the model is called, which the asker cannot change, so the answer goes in
		if teamTitle(author) {
			author = "AI"
		}
		if teamTitle(model) {
			model = ""
		}
	}
	box := strings.ToLower(strings.TrimSpace(req.Box))
	if box != "" {
		if !validBoxName(box) {
			writeError(w, http.StatusBadRequest, "invalid box name")
			return
		}
		known, err := g.roomBoxKnown(sctx, box)
		if err != nil {
			internalError(w, "room box", err)
			return
		}
		if !known {
			writeError(w, http.StatusBadRequest, "unknown box: name an enrolled box or an online browser tab, or leave the box out")
			return
		}
	}
	now := g.now().UTC()

	g.rooms.mu.Lock()
	if g.rooms.lastBy == nil {
		g.rooms.lastBy = map[string]time.Time{}
	}
	g.rooms.pruneGapsLocked(now)
	if _, seen := g.rooms.lastBy[k.ID]; seen {
		g.rooms.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, "slow down between room messages")
		return
	}
	rm, ok := g.rooms.rooms[code]
	if !ok || now.Sub(rm.touchedAt) > roomTTL {
		g.rooms.mu.Unlock()
		writeError(w, http.StatusNotFound, "room not found or expired")
		return
	}
	g.rooms.lastBy[k.ID] = now
	rm.touchedAt = now
	rm.nextID++
	msg := roomMessage{
		ID:     rm.nextID,
		Author: author,
		Kind:   kind,
		Text:   text,
		Box:    box,
		Model:  model,
		Tag:    rm.tag(k.ID),
		TS:     now,
	}
	if kind == "human" {
		rm.addMember(author, msg.Tag)
	}
	rm.messages = append(rm.messages, msg)
	if len(rm.messages) > maxRoomMessages {
		rm.messages = rm.messages[len(rm.messages)-maxRoomMessages:]
	}
	for ch := range rm.subs {
		select {
		case ch <- msg:
		default:
			// Slow subscriber drops rather than blocking the room.
		}
	}
	g.rooms.mu.Unlock()

	writeJSON(w, http.StatusOK, msg)
}

// streamRoom streams room updates over Server-Sent Events (GET /api/rooms/{code}/stream). Opening
// one spends a room read and holds one of its address's open streams until it ends.
func (g *Gateway) streamRoom(w http.ResponseWriter, r *http.Request) {
	if !g.allowRoomRead(w, r) {
		return
	}
	code := strings.ToLower(strings.TrimSpace(r.PathValue("code")))
	if !validRoomCode(code) {
		writeError(w, http.StatusBadRequest, "invalid room code")
		return
	}
	if r.Method == http.MethodHead {
		g.headRoomStream(w, code)
		return
	}
	if _, ok := w.(http.Flusher); !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	now := g.now().UTC()
	addr := g.clientNetwork(r)
	ch := make(chan roomMessage, 16)

	g.rooms.mu.Lock()
	rm, exists := g.rooms.rooms[code]
	if !exists || now.Sub(rm.touchedAt) > roomTTL {
		g.rooms.mu.Unlock()
		writeError(w, http.StatusNotFound, "room not found or expired")
		return
	}
	if g.rooms.streamsBy[addr] >= maxRoomStreamsPerIP {
		g.rooms.mu.Unlock()
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "too many open room streams from this address: close one and try again")
		return
	}
	if g.rooms.streamsBy == nil {
		g.rooms.streamsBy = map[string]int{}
	}
	g.rooms.streamsBy[addr]++
	rm.subs[ch] = struct{}{}
	snap := rm.snapshot()
	g.rooms.mu.Unlock()

	defer func() {
		g.rooms.mu.Lock()
		if cur, ok := g.rooms.rooms[code]; ok {
			delete(cur.subs, ch)
		}
		if g.rooms.streamsBy[addr]--; g.rooms.streamsBy[addr] == 0 {
			delete(g.rooms.streamsBy, addr)
		}
		g.rooms.mu.Unlock()
	}()

	writeRoomStreamHead(w)
	// The stream ends when its reader leaves, when the room closes, and at the first write that
	// fails or takes longer than the proxy's WriteTimeout.
	out := g.proxy.consumerWriter(w)
	send := func(event string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		// A piece holds 64 KiB at most, so a slow reader gets the whole of a full room.
		for b = fmt.Appendf(nil, "event: %s\ndata: %s\n\n", event, b); err == nil && len(b) > 0; {
			n := min(len(b), 64<<10)
			err, b = out(b[:n]), b[n:]
		}
		return err
	}
	if send("snapshot", snap) != nil {
		return
	}

	ticker := time.NewTicker(roomKeepalive)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if out([]byte(": ping\n\n")) != nil {
				return
			}
		case msg, open := <-ch:
			if !open || send("message", msg) != nil {
				return
			}
		}
	}
}

// headRoomStream answers a HEAD of a room's stream with the head a GET would get. It opens no
// stream: the answer has no body to write one to.
func (g *Gateway) headRoomStream(w http.ResponseWriter, code string) {
	now := g.now().UTC()
	g.rooms.mu.Lock()
	rm, exists := g.rooms.rooms[code]
	open := exists && now.Sub(rm.touchedAt) <= roomTTL
	g.rooms.mu.Unlock()
	if !open {
		writeError(w, http.StatusNotFound, "room not found or expired")
		return
	}
	writeRoomStreamHead(w)
}

func writeRoomStreamHead(w http.ResponseWriter) {
	hd := w.Header()
	hd.Set("Content-Type", "text/event-stream")
	hd.Set("Cache-Control", "no-cache")
	hd.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
}
