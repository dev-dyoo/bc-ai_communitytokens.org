package gateway

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

// roomReq is a request to the room API on the site. key goes as the bearer when it is set, and a
// body goes as JSON.
func roomReq(t *testing.T, method, path, key, body string) *http.Request {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequestWithContext(t.Context(), method, path, rd)
	r.Host = "communitytokens.org"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	return r
}

func (e *gwEnv) openRoom(key, body string) apiResp {
	e.t.Helper()
	return e.serve(roomReq(e.t, http.MethodPost, "/api/rooms", key, body))
}

func (e *gwEnv) postRoom(code, key, body string) apiResp {
	e.t.Helper()
	return e.serve(roomReq(e.t, http.MethodPost, "/api/rooms/"+code+"/messages", key, body))
}

func (e *gwEnv) readRoom(code string) apiResp {
	e.t.Helper()
	return e.serve(roomReq(e.t, http.MethodGet, "/api/rooms/"+code, "", ""))
}

// newRoomKey stores a key as POST /api/keys would, with its id and ledger label, and returns it
// with its secret.
func newRoomKey(t *testing.T, e *gwEnv, disabled bool) (store.Key, string) {
	t.Helper()
	secret := newKey()
	k := store.Key{ID: newKeyID(), Label: keyLabel(secret), Hash: hashSecret(secret), CreatedAt: time.Now(), Disabled: disabled}
	if err := e.st.InsertKey(t.Context(), k); err != nil {
		t.Fatal(err)
	}
	return k, secret
}

// watchRoom opens code's event stream with no key over the env's server and returns once the
// gateway has answered 200. ended closes when the stream ends; stop ends it from this side.
func (e *gwEnv) watchRoom(code string) (ended <-chan struct{}, stop func()) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.srv.URL+"/api/rooms/"+code+"/stream", nil)
	if err != nil {
		cancel()
		e.t.Fatal(err)
	}
	req.Host = "communitytokens.org"
	resp, err := e.srv.Client().Do(req)
	if err != nil {
		cancel()
		e.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		_ = resp.Body.Close()
		cancel()
		e.t.Fatalf("stream of %s: status %d, type %q", code, resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	done := make(chan struct{})
	go drainStream(resp, done)
	e.t.Cleanup(func() { cancel(); <-done }) // before the server closes
	return done, cancel
}

// drainStream reads resp to its end, closes it, then closes done.
func drainStream(resp *http.Response, done chan<- struct{}) {
	defer close(done)
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
}

// roomSubs is the number of live streams on code, or -1 when the gateway holds no such room.
func (e *gwEnv) roomSubs(code string) int {
	e.gw.rooms.mu.Lock()
	defer e.gw.rooms.mu.Unlock()
	rm, ok := e.gw.rooms.rooms[code]
	if !ok {
		return -1
	}
	return len(rm.subs)
}

func TestRoomsCreatePostStreamAndExpire(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	e.addBox("sev", "tok-sev")
	_, sev := newRoomKey(t, e, false)

	// Create room.
	var created roomSnapshot
	e.openRoom(sev, `{"title":"Vancouver Co-Create","handle":"Sev"}`).want(t, http.StatusOK).decode(t, &created)
	if !validRoomCode(created.Code) || created.Title != "Vancouver Co-Create" || len(created.Members) != 1 ||
		!strings.HasPrefix(created.Members[0], "Sev #") {
		t.Fatalf("created room = %+v", created)
	}

	// Open real SSE stream over httptest.Server to verify live broadcast.
	ts := httptest.NewServer(e.gw)
	t.Cleanup(ts.Close)

	streamCtx, cancelStream := context.WithCancel(t.Context())
	defer cancelStream()
	sreq, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/api/rooms/"+created.Code+"/stream", nil)
	sreq.Host = "communitytokens.org"
	sresp, err := ts.Client().Do(sreq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sresp.Body.Close() }()
	if sresp.StatusCode != http.StatusOK || !strings.HasPrefix(sresp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream status=%d ct=%q", sresp.StatusCode, sresp.Header.Get("Content-Type"))
	}

	lines := make(chan string, 32)
	go func() {
		sc := bufio.NewScanner(sresp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	waitForLine := func(substr string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("SSE stream closed before seeing %q", substr)
				}
				if strings.Contains(line, substr) {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for SSE line containing %q", substr)
			}
		}
	}

	// Initial snapshot event arrives immediately.
	waitForLine("event: snapshot")
	waitForLine("Vancouver Co-Create")

	// Post a human message and confirm live SSE broadcast.
	postMsg := func(body string) apiResp { return e.postRoom(created.Code, sev, body) }
	var m1 roomMessage
	postMsg(`{"author":"April","text":"Let's design a retro badge!\nWith stars."}`).want(t, http.StatusOK).decode(t, &m1)
	if m1.ID != 1 || m1.Kind != "human" || !strings.Contains(m1.Text, "\nWith stars.") || m1.Tag == "" {
		t.Fatalf("m1 = %+v", m1)
	}
	waitForLine("event: message")
	waitForLine(`"tag":"` + m1.Tag + `"`)

	// Rapid follow-up within roomPostGap is rate-limited; after gap an AI reply succeeds.
	postMsg(`{"author":"Sev","text":"too fast"}`).want(t, http.StatusTooManyRequests)
	fc.Advance(roomPostGap)
	var m2 roomMessage
	postMsg(`{"author":"qwen4-64k","kind":"ai","box":"sev","model":"qwen4-64k","text":"Great idea!"}`).want(t, http.StatusOK).decode(t, &m2)
	if m2.ID != 2 || m2.Kind != "ai" || m2.Box != "sev" || m2.Model != "qwen4-64k" || m2.Tag != m1.Tag {
		t.Fatalf("m2 = %+v", m2)
	}
	waitForLine(`"kind":"ai"`)

	// GET snapshot reflects both messages and both human members.
	var snap roomSnapshot
	e.readRoom(created.Code).want(t, http.StatusOK).decode(t, &snap)
	if len(snap.Messages) != 2 || len(snap.Members) != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}

	// After roomTTL idle, room expires cleanly.
	cancelStream()
	fc.Advance(roomTTL + time.Second)
	e.readRoom(created.Code).want(t, http.StatusNotFound)
}

// TestRoomsNeedAKey: opening a room and posting in one take an enabled key; a missing, made-up or
// disabled key gets 401 with banter's message and opens nothing. Reads stay open to whoever holds
// the code.
func TestRoomsNeedAKey(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	_, good := newRoomKey(t, e, false)
	_, off := newRoomKey(t, e, true)
	bad := []struct{ name, key string }{{"no key", ""}, {"made-up key", "ctk_made_up"}, {"disabled key", off}}

	for _, c := range bad {
		e.openRoom(c.key, `{"title":"Keyed","handle":"Sev"}`).wantError(t, http.StatusUnauthorized, "invalid key")
	}
	e.gw.rooms.mu.Lock()
	n := len(e.gw.rooms.rooms)
	e.gw.rooms.mu.Unlock()
	if n != 0 {
		t.Fatalf("refused opens left %d rooms", n)
	}
	var rm roomSnapshot
	e.openRoom(good, `{"title":"Keyed","handle":"Sev"}`).want(t, http.StatusOK).decode(t, &rm)

	for _, c := range bad {
		e.postRoom(rm.Code, c.key, `{"author":"Sev","text":"hello"}`).wantError(t, http.StatusUnauthorized, "invalid key")
	}
	e.postRoom(rm.Code, good, `{"author":"Sev","text":"hello"}`).want(t, http.StatusOK)

	// Control: the snapshot and the stream answer with no key.
	var snap roomSnapshot
	e.readRoom(rm.Code).want(t, http.StatusOK).decode(t, &snap)
	if len(snap.Messages) != 1 {
		t.Fatalf("snapshot holds %d messages, want the keyed one alone", len(snap.Messages))
	}
	e.watchRoom(rm.Code)
}

// TestRoomsPerKeyLimit: one key holds at most maxRoomsPerKey open rooms; another key still opens,
// and a room that closes when idle frees its place.
func TestRoomsPerKeyLimit(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	_, a := newRoomKey(t, e, false)
	_, b := newRoomKey(t, e, false)
	if maxRoomsPerKey != 3 {
		t.Fatalf("maxRoomsPerKey = %d, want 3", maxRoomsPerKey)
	}
	for range maxRoomsPerKey {
		e.openRoom(a, `{"title":"Mine"}`).want(t, http.StatusOK)
	}
	e.openRoom(a, `{"title":"One more"}`).wantError(t, http.StatusTooManyRequests, "3 open rooms")
	e.openRoom(b, `{"title":"Theirs"}`).want(t, http.StatusOK)

	fc.Advance(roomTTL + time.Second)
	e.openRoom(a, `{"title":"After the idle ones closed"}`).want(t, http.StatusOK)
}

// TestRoomsKeepWatchedRooms: a full gateway closes the least recently touched room nobody is
// watching. When every room has a live stream, the open gets 503 and every stream stays open.
func TestRoomsKeepWatchedRooms(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	openers := make([]string, (maxRooms+maxRoomsPerKey-1)/maxRoomsPerKey)
	for i := range openers {
		_, openers[i] = newRoomKey(t, e, false)
	}
	_, late := newRoomKey(t, e, false)

	codes := make([]string, maxRooms)
	ended := make([]<-chan struct{}, maxRooms)
	stops := make([]func(), maxRooms)
	for i := range maxRooms {
		var rm roomSnapshot
		e.openRoom(openers[i/maxRoomsPerKey], `{"title":"Watched"}`).want(t, http.StatusOK).decode(t, &rm)
		codes[i] = rm.Code
		ended[i], stops[i] = e.watchRoom(rm.Code)
		fc.Advance(time.Second) // room 0 is the least recently touched
	}
	stillOpen := func(skip int) {
		t.Helper()
		for i, code := range codes {
			if i == skip {
				continue
			}
			select {
			case <-ended[i]:
				t.Fatalf("the stream of room %d (%s) ended", i, code)
			default:
			}
			if n := e.roomSubs(code); n != 1 {
				t.Fatalf("room %d (%s) has %d streams, want 1", i, code, n)
			}
			e.readRoom(code).want(t, http.StatusOK)
		}
	}

	e.openRoom(late, `{"title":"No space"}`).wantError(t, http.StatusServiceUnavailable, "every room")
	stillOpen(-1)

	// Room 5 goes unwatched. Room 0 is older and watched, so room 5 alone closes.
	const quiet = 5
	stops[quiet]()
	waitFor(t, "room 5's stream to end", func() bool { return e.roomSubs(codes[quiet]) == 0 })
	e.openRoom(late, `{"title":"Space made"}`).want(t, http.StatusOK)
	e.readRoom(codes[quiet]).want(t, http.StatusNotFound)
	stillOpen(quiet)
}

var roomTagRE = regexp.MustCompile(`^[a-z2-7]{5}$`)

// TestRoomTagsSeparatePosters: each message carries a tag drawn from the room's salt and the
// poster's key id. Two keys typing one name get two tags and show as two members; one key keeps
// its tag within a room and gets another in the next room. Every answer leaves out key ids, key
// hashes, salts and ledger labels.
func TestRoomTagsSeparatePosters(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	ka, a := newRoomKey(t, e, false)
	kb, b := newRoomKey(t, e, false)
	var bodies []string
	keep := func(r apiResp) apiResp {
		bodies = append(bodies, string(r.body))
		return r
	}

	var rm roomSnapshot
	keep(e.openRoom(a, `{"title":"Tags","handle":"Sev"}`).want(t, http.StatusOK)).decode(t, &rm)
	var m1, m2, m3 roomMessage
	keep(e.postRoom(rm.Code, a, `{"author":"April","text":"one"}`).want(t, http.StatusOK)).decode(t, &m1)
	keep(e.postRoom(rm.Code, b, `{"author":"April","text":"two"}`).want(t, http.StatusOK)).decode(t, &m2)
	fc.Advance(roomPostGap)
	keep(e.postRoom(rm.Code, a, `{"author":"April","text":"three"}`).want(t, http.StatusOK)).decode(t, &m3)

	for _, m := range []roomMessage{m1, m2, m3} {
		if !roomTagRE.MatchString(m.Tag) {
			t.Fatalf("message %d has tag %q, want 5 lowercase base32 characters", m.ID, m.Tag)
		}
	}
	if m1.Tag == m2.Tag {
		t.Fatalf("two keys share tag %q", m1.Tag)
	}
	if m3.Tag != m1.Tag {
		t.Fatalf("one key has tags %q and %q in one room", m1.Tag, m3.Tag)
	}
	for _, k := range []store.Key{ka, kb} {
		for _, tag := range []string{m1.Tag, m2.Tag} {
			if strings.Contains(k.Label, tag) || strings.Contains(tag, k.Label) {
				t.Fatalf("tag %q shares its letters with ledger label %q", tag, k.Label)
			}
		}
	}

	var snap roomSnapshot
	keep(e.readRoom(rm.Code).want(t, http.StatusOK)).decode(t, &snap)
	wantMembers := []string{"Sev #" + m1.Tag, "April #" + m1.Tag, "April #" + m2.Tag}
	if !slices.Equal(snap.Members, wantMembers) {
		t.Fatalf("members = %q, want %q", snap.Members, wantMembers)
	}

	// The same key gets another tag in another room.
	var other roomSnapshot
	keep(e.openRoom(a, `{"title":"Other"}`).want(t, http.StatusOK)).decode(t, &other)
	fc.Advance(roomPostGap)
	var m4 roomMessage
	keep(e.postRoom(other.Code, a, `{"author":"April","text":"four"}`).want(t, http.StatusOK)).decode(t, &m4)
	if !roomTagRE.MatchString(m4.Tag) || m4.Tag == m1.Tag {
		t.Fatalf("key a has tag %q in one room and %q in another", m1.Tag, m4.Tag)
	}

	// A message shows these fields alone.
	var fields map[string]any
	if err := json.Unmarshal([]byte(bodies[1]), &fields); err != nil {
		t.Fatal(err)
	}
	if got, want := fieldsOf(fields), []string{"author", "id", "kind", "tag", "text", "ts"}; !slices.Equal(got, want) {
		t.Fatalf("message fields %q, want %q", got, want)
	}

	e.gw.rooms.mu.Lock()
	var secrets []string
	for _, r := range e.gw.rooms.rooms {
		if len(r.salt) < 16 {
			t.Errorf("room %s has a %d-byte salt", r.code, len(r.salt))
		}
		secrets = append(secrets, hex.EncodeToString(r.salt), b32.EncodeToString(r.salt), strings.ToLower(b32.EncodeToString(r.salt)))
	}
	e.gw.rooms.mu.Unlock()
	secrets = append(secrets, ka.ID, kb.ID, ka.Hash, kb.Hash, ka.Label, kb.Label, a, b)
	for _, body := range bodies {
		for _, s := range secrets {
			if strings.Contains(body, s) {
				t.Fatalf("answer %s holds %q", body, s)
			}
		}
	}
}

// TestRoomNamesCarryNoTag: a handle, a typed name and a model lose '#' and the signs that read as
// one (U+FF03, U+FE5F and U+266F), so the gateway's tag is the one tag beside a name.
func TestRoomNamesCarryNoTag(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	e.addBox("apr", "tok-apr")
	_, a := newRoomKey(t, e, false)
	var rm roomSnapshot
	e.openRoom(a, `{"title":"Signs","handle":"Sev #abcde"}`).want(t, http.StatusOK).decode(t, &rm)

	var tag string
	for _, typed := range []string{"Sev #abcde", "Sev \uff03abcde", "Sev \ufe5fabcde", "Sev \u266fabcde"} {
		fc.Advance(roomPostGap)
		var m roomMessage
		e.postRoom(rm.Code, a, `{"author":"`+typed+`","text":"hi"}`).want(t, http.StatusOK).decode(t, &m)
		if m.Author != "Sev abcde" {
			t.Errorf("typed %q gives author %q, want %q", typed, m.Author, "Sev abcde")
		}
		tag = m.Tag
	}
	fc.Advance(roomPostGap)
	var ai roomMessage
	e.postRoom(rm.Code, a, `{"author":"qwen \uff03abcde","kind":"ai","box":"apr","model":"qwen #abcde","text":"An answer."}`).
		want(t, http.StatusOK).decode(t, &ai)
	if ai.Author != "qwen abcde" || ai.Model != "qwen abcde" {
		t.Errorf("ai post author %q, model %q, want %q for both", ai.Author, ai.Model, "qwen abcde")
	}

	var snap roomSnapshot
	e.readRoom(rm.Code).want(t, http.StatusOK).decode(t, &snap)
	if want := []string{"Sev abcde #" + tag}; !slices.Equal(snap.Members, want) {
		t.Errorf("members = %q, want %q", snap.Members, want)
	}
}

// TestRoomPostGapPerKey: the gap between posts counts per key id. The gap map holds key ids alone
// and drops each entry once its gap has passed.
func TestRoomPostGapPerKey(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	ka, a := newRoomKey(t, e, false)
	kb, b := newRoomKey(t, e, false)
	var rm roomSnapshot
	e.openRoom(a, `{"title":"Gap"}`).want(t, http.StatusOK).decode(t, &rm)

	e.postRoom(rm.Code, a, `{"author":"A","text":"first"}`).want(t, http.StatusOK)
	e.postRoom(rm.Code, a, `{"author":"A","text":"too soon"}`).wantError(t, http.StatusTooManyRequests, "slow down")
	e.postRoom(rm.Code, b, `{"author":"B","text":"another key"}`).want(t, http.StatusOK)
	gapKeys := func() []string {
		e.gw.rooms.mu.Lock()
		defer e.gw.rooms.mu.Unlock()
		var ks []string
		for k := range e.gw.rooms.lastBy {
			ks = append(ks, k)
		}
		slices.Sort(ks)
		return ks
	}
	want := []string{ka.ID, kb.ID}
	slices.Sort(want)
	if got := gapKeys(); !slices.Equal(got, want) {
		t.Fatalf("gap map holds %q, want key ids %q", got, want)
	}

	fc.Advance(roomPostGap)
	e.postRoom(rm.Code, a, `{"author":"A","text":"after the gap"}`).want(t, http.StatusOK)
	if got := gapKeys(); !slices.Equal(got, []string{ka.ID}) {
		t.Fatalf("gap map holds %q after the gap, want %q alone", got, ka.ID)
	}
}

// TestRoomAIBoxMustExist: a kind "ai" post that names a box names an enrolled, enabled box or an
// online browser tab; a post with no box stays allowed.
func TestRoomAIBoxMustExist(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	e.addBox("apr", "tok-apr")
	if err := e.st.InsertBox(t.Context(), store.Box{Name: "off", TokenHash: hashSecret("tok-off"), CreatedAt: time.Now(), Disabled: true}); err != nil {
		t.Fatal(err)
	}
	const tab = "tab-0a1b2c3d"
	e.gw.browserNodes.mu.Lock()
	e.gw.browserNodes.initLocked()
	e.gw.browserNodes.nodes[tab] = &browserNode{id: tab}
	e.gw.browserNodes.mu.Unlock()
	_, a := newRoomKey(t, e, false)
	var rm roomSnapshot
	e.openRoom(a, `{"title":"Boxes"}`).want(t, http.StatusOK).decode(t, &rm)

	ai := func(box string) apiResp {
		t.Helper()
		fc.Advance(roomPostGap)
		body := `{"author":"qwen4","kind":"ai","model":"qwen4","text":"An answer."`
		if box != "" {
			body += `,"box":"` + box + `"`
		}
		return e.postRoom(rm.Code, a, body+"}")
	}
	for _, box := range []string{"nobody", "off", "tab-ffffffff"} {
		ai(box).wantError(t, http.StatusBadRequest, "unknown box")
	}
	for _, box := range []string{"apr", tab, ""} {
		var m roomMessage
		ai(box).want(t, http.StatusOK).decode(t, &m)
		if m.Box != box || m.Kind != "ai" || !roomTagRE.MatchString(m.Tag) {
			t.Fatalf("ai post naming %q = %+v", box, m)
		}
	}
}

// TestRoomCodeSpace: a room code is a word, a hyphen and roomCodeLen characters from an alphabet
// of unambiguous letters and digits, at least 2^40 codes in all.
func TestRoomCodeSpace(t *testing.T) {
	shape := regexp.MustCompile(`^(` + strings.Join(roomWords, "|") + `)-[23456789abcdefghjkmnpqrstuvwxyz]{8}$`)
	seen := map[string]bool{}
	for range 2000 {
		c := randomRoomCode()
		if !shape.MatchString(c) || !validRoomCode(c) {
			t.Fatalf("room code %q has the wrong shape", c)
		}
		if seen[c] {
			t.Fatalf("room code %q came twice in 2,000", c)
		}
		seen[c] = true
	}
	if len(roomCodeAlphabet) < 31 || strings.ContainsAny(roomCodeAlphabet, "01ilo") {
		t.Fatalf("room code alphabet %q: want 31 or more characters, none of 0, 1, i, l, o", roomCodeAlphabet)
	}
	if space := float64(len(roomWords)) * math.Pow(float64(len(roomCodeAlphabet)), roomCodeLen); space < math.Pow(2, 40) {
		t.Fatalf("room code space %.3g, want at least 2^40", space)
	}
}

// The limits on reading rooms, per client address.
const (
	wantRoomReads   = 300 // a minute
	wantRoomStreams = 150 // open at once
)

// roomGet is a GET that reaches the gateway through Caddy from the client at addr.
func roomGet(t *testing.T, ctx context.Context, addr, path string) *http.Request {
	t.Helper()
	r := roomReq(t, http.MethodGet, path, "", "").WithContext(ctx)
	r.RemoteAddr = "127.0.0.1:40000"
	r.Header.Set("X-Forwarded-For", addr)
	return r
}

// readRoomFrom reads path from addr. The request's context is already done, so a stream the
// gateway lets in returns after its snapshot.
func (e *gwEnv) readRoomFrom(addr, path string) apiResp {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.t.Context())
	cancel()
	return e.serve(roomGet(e.t, ctx, addr, path))
}

// holdStream opens code's stream from addr and leaves it open. ended closes when the gateway ends
// it; stop ends it from this side.
func (e *gwEnv) holdStream(addr, code string) (ended <-chan struct{}, stop func()) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.t.Context())
	r := roomGet(e.t, ctx, addr, "/api/rooms/"+code+"/stream")
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.gw.ServeHTTP(httptest.NewRecorder(), r)
	}()
	e.t.Cleanup(func() { cancel(); <-done })
	return done, cancel
}

// wantRoomLimit checks a refused read: 429, Retry-After 60 and a message that holds msg.
func wantRoomLimit(t *testing.T, r apiResp, msg string) {
	t.Helper()
	r.wantError(t, http.StatusTooManyRequests, msg)
	if got := r.hdr.Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}
}

const (
	tooManyRoomReads   = "too many room reads from this address: try again in a minute"
	tooManyRoomStreams = "too many open room streams from this address: close one and try again"
)

// TestRoomReadsLimitedPerAddress: an address reads rooms 300 times a minute (#373). Another
// address, and a post from the same one, go through.
func TestRoomReadsLimitedPerAddress(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	_, k := newRoomKey(t, e, false)
	var rm roomSnapshot
	e.openRoom(k, `{"title":"Reads"}`).want(t, http.StatusOK).decode(t, &rm)
	const addr, other = "203.0.113.7", "203.0.113.8"
	path := "/api/rooms/" + rm.Code

	for range wantRoomReads {
		e.readRoomFrom(addr, path).want(t, http.StatusOK)
	}
	wantRoomLimit(t, e.readRoomFrom(addr, path), tooManyRoomReads)
	e.readRoomFrom(other, path).want(t, http.StatusOK)
	post := roomReq(t, http.MethodPost, path+"/messages", k, `{"author":"A","text":"still here"}`)
	post.RemoteAddr = "127.0.0.1:40000"
	post.Header.Set("X-Forwarded-For", addr)
	e.serve(post).want(t, http.StatusOK)

	fc.Advance(time.Minute)
	e.readRoomFrom(addr, path).want(t, http.StatusOK)
}

// TestRoomStreamSpendsOneRead: opening a stream spends one read, and a refused stream joins no
// room.
func TestRoomStreamSpendsOneRead(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock())
	_, k := newRoomKey(t, e, false)
	var rm roomSnapshot
	e.openRoom(k, `{"title":"Stream"}`).want(t, http.StatusOK).decode(t, &rm)
	const addr = "203.0.113.7"
	path := "/api/rooms/" + rm.Code

	e.readRoomFrom(addr, path+"/stream").want(t, http.StatusOK)
	for range wantRoomReads - 1 {
		e.readRoomFrom(addr, path).want(t, http.StatusOK)
	}
	wantRoomLimit(t, e.readRoomFrom(addr, path), tooManyRoomReads)
	wantRoomLimit(t, e.readRoomFrom(addr, path+"/stream"), tooManyRoomReads)
	if n := e.roomSubs(rm.Code); n != 0 {
		t.Fatalf("the room has %d streams, want 0", n)
	}
}

// TestRoomGuessesSpendReads: a read of a code that opens no room, or is no code, spends a read.
func TestRoomGuessesSpendReads(t *testing.T) {
	e := newGatewayEnv(t, newFakeClock())
	_, k := newRoomKey(t, e, false)
	var rm roomSnapshot
	e.openRoom(k, `{"title":"Guess"}`).want(t, http.StatusOK).decode(t, &rm)
	const addr = "203.0.113.7"

	for range wantRoomReads / 2 {
		e.readRoomFrom(addr, "/api/rooms/cedar-22222222").want(t, http.StatusNotFound)
		e.readRoomFrom(addr, "/api/rooms/no_code/stream").want(t, http.StatusBadRequest)
	}
	wantRoomLimit(t, e.readRoomFrom(addr, "/api/rooms/"+rm.Code), tooManyRoomReads)
}

// TestRoomPageStaysUnderReadLimit: a venue of 150 people behind one address joins a room within a
// minute, each page reading the room and opening its stream. In the next minute one page
// reconnects every 3 seconds. The gateway refuses none of them.
func TestRoomPageStaysUnderReadLimit(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	_, k := newRoomKey(t, e, false)
	var rm roomSnapshot
	e.openRoom(k, `{"title":"Venue"}`).want(t, http.StatusOK).decode(t, &rm)
	const addr = "203.0.113.7"
	path := "/api/rooms/" + rm.Code

	for range wantRoomStreams {
		e.readRoomFrom(addr, path).want(t, http.StatusOK)
		e.readRoomFrom(addr, path+"/stream").want(t, http.StatusOK)
	}
	fc.Advance(time.Minute)
	for range 20 {
		e.readRoomFrom(addr, path+"/stream").want(t, http.StatusOK)
		fc.Advance(3 * time.Second)
	}
}

// TestRoomStreamsCappedPerAddress: an address holds 150 room streams open at once, over every
// room. A stream gives its place back when its reader leaves and when its room closes.
func TestRoomStreamsCappedPerAddress(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	_, k := newRoomKey(t, e, false)
	var a, b roomSnapshot
	e.openRoom(k, `{"title":"A"}`).want(t, http.StatusOK).decode(t, &a)
	e.openRoom(k, `{"title":"B"}`).want(t, http.StatusOK).decode(t, &b)
	const addr, other = "203.0.113.7", "203.0.113.8"
	open := func(want int) {
		t.Helper()
		waitFor(t, "the open streams to be counted", func() bool { return e.roomSubs(a.Code)+e.roomSubs(b.Code) == want })
	}

	_, stop := e.holdStream(addr, a.Code)
	for i := range wantRoomStreams - 1 {
		e.holdStream(addr, []string{a.Code, b.Code}[i%2])
	}
	open(wantRoomStreams)
	e.gw.rooms.mu.Lock()
	held := e.gw.rooms.streamsBy[addr]
	e.gw.rooms.mu.Unlock()
	if held != wantRoomStreams {
		t.Fatalf("the address holds %d streams, want %d over both rooms", held, wantRoomStreams)
	}
	wantRoomLimit(t, e.readRoomFrom(addr, "/api/rooms/"+b.Code+"/stream"), tooManyRoomStreams)
	e.readRoomFrom(addr, "/api/rooms/"+b.Code).want(t, http.StatusOK)
	e.readRoomFrom(other, "/api/rooms/"+b.Code+"/stream").want(t, http.StatusOK)

	stop()
	open(wantRoomStreams - 1)
	e.readRoomFrom(addr, "/api/rooms/"+b.Code+"/stream").want(t, http.StatusOK)

	// Both rooms go idle, and the next open drops them with their streams.
	fc.Advance(roomTTL + time.Second)
	e.openRoom(k, `{"title":"Next"}`).want(t, http.StatusOK)
	waitFor(t, "every address to leave the stream count", func() bool {
		e.gw.rooms.mu.Lock()
		defer e.gw.rooms.mu.Unlock()
		return len(e.gw.rooms.streamsBy) == 0
	})
}
