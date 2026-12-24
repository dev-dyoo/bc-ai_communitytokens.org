package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// fakeClock drives the hub's queue wait, heartbeat, first-byte and total limits in tests.
type fakeClock struct {
	mu     sync.Mutex
	t      time.Time
	timers []fakeTimer
	nextID int
}

// fakeTimer sends on ch (After) or calls f (AfterFunc) at at.
type fakeTimer struct {
	at time.Time
	ch chan time.Time
	f  func()
	id int
}

func newFakeClock() *fakeClock { return &fakeClock{t: time.Unix(1_800_000_000, 0).UTC()} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.t
		return ch
	}
	c.timers = append(c.timers, fakeTimer{at: c.t.Add(d), ch: ch})
	return ch
}

// AfterFunc calls f once the clock has moved d on, unless stop runs first; stop reports whether it
// stopped the call.
func (c *fakeClock) AfterFunc(d time.Duration, f func()) (stop func() bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	id := c.nextID
	c.timers = append(c.timers, fakeTimer{at: c.t.Add(d), f: f, id: id})
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for i, tm := range c.timers {
			if tm.id == id {
				c.timers = slices.Delete(c.timers, i, i+1)
				return true
			}
		}
		return false
	}
}

// Advance moves the clock on by d and fires the timers due by then. The AfterFunc calls due have
// returned when Advance returns.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	var calls []func()
	keep := c.timers[:0]
	for _, tm := range c.timers {
		switch {
		case tm.at.After(c.t):
			keep = append(keep, tm)
		case tm.f != nil:
			calls = append(calls, tm.f)
		default:
			tm.ch <- c.t
		}
	}
	c.timers = keep
	c.mu.Unlock()
	for _, f := range calls {
		f()
	}
}

// dueIn reports whether a timer is due d from now. The node hub's tests wait on it: the hello
// timer, which nobody stops, also counts in Pending.
func (c *fakeClock) dueIn(d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	at := c.t.Add(d)
	return slices.ContainsFunc(c.timers, func(tm fakeTimer) bool { return tm.at.Equal(at) })
}

func (c *fakeClock) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

type env struct {
	t     *testing.T
	st    *store.Store
	hub   *Hub
	proxy *Proxy
	srv   *httptest.Server
	clock *fakeClock // nil when the env runs on real time
}

// emptyDB is the file store.Open makes for a fresh database, made once per test binary. Under
// -race a fresh Open takes about 20 ms, most of it making the schema, and the package opens a
// store for nearly every test.
var emptyDB = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "gateway-db-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "ct.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	// Close checkpoints the write-ahead log into the file and removes it.
	if err := st.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path) //nolint:gosec // G304: path is in this function's own temporary directory
})

// openStore opens a store on a copy of emptyDB in the test's temporary directory and returns it
// with its path. Open runs on the copy as on any existing database.
func openStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	b, err := emptyDB()
	if err != nil {
		t.Fatalf("making the empty database: %v", err)
	}
	path := filepath.Join(t.TempDir(), "ct.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, path
}

// newEnv starts a hub and proxy behind one test server. With fc set, the hub and proxy read time
// from it and the queue wait, heartbeat, first-byte and total limits run on it. tune changes hub
// limits before the server starts.
func newEnv(t *testing.T, fc *fakeClock, tune ...func(*Hub)) *env {
	t.Helper()
	st, _ := openStore(t)
	now := time.Now
	if fc != nil {
		now = fc.Now
	}
	h := NewHub(t.Context(), st, now)
	if fc != nil {
		h.After, h.AfterFunc = fc.After, fc.AfterFunc
	}
	for _, f := range tune {
		f(h)
	}
	p := NewProxy(h)
	mux := http.NewServeMux()
	mux.HandleFunc("/agent/connect", h.ServeAgent)
	mux.Handle("/", p)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(h.Close) // runs first: agents gone, so proxy handlers end and srv.Close can return
	return &env{t: t, st: st, hub: h, proxy: p, srv: srv, clock: fc}
}

func (e *env) addBox(name, token string) {
	e.t.Helper()
	if err := e.st.InsertBox(e.t.Context(), store.Box{Name: name, TokenHash: hashSecret(token), CreatedAt: time.Now()}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) addKey(id, secret, ownerBox string, disabled bool) {
	e.t.Helper()
	k := store.Key{ID: id, Hash: hashSecret(secret), OwnerBox: ownerBox, CreatedAt: time.Now(), Disabled: disabled}
	if err := e.st.InsertKey(e.t.Context(), k); err != nil {
		e.t.Fatal(err)
	}
}

type fakeAgent struct {
	t           *testing.T
	ws          *websocket.Conn
	c           *proto.Codec
	reqs        chan proto.Frame
	cancels     chan uint64
	pings       chan struct{}
	pongs       chan struct{}
	done        chan struct{} // closed when the gateway closes the connection
	answerPings bool
}

// dialAgent dials /agent/connect with token. status is the HTTP status of a refused dial, 0 when
// no response came.
func (e *env) dialAgent(token string) (ws *websocket.Conn, status int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	//nolint:bodyclose // coder/websocket: "You never need to close resp.Body yourself."
	ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/agent/connect",
		&websocket.DialOptions{HTTPHeader: h})
	if resp != nil {
		status = resp.StatusCode
	}
	return ws, status, err
}

// connect dials the hub as box's agent, says hello with models, and waits until the box is online.
func (e *env) connect(box, token string, answerPings bool, models ...proto.Model) *fakeAgent {
	e.t.Helper()
	return e.connectCard(box, token, answerPings, &proto.Card{Hostname: box + "-host", Models: models})
}

// connectCard is connect with a whole card in the hello.
func (e *env) connectCard(box, token string, answerPings bool, card *proto.Card) *fakeAgent {
	e.t.Helper()
	return e.connectAvail(box, token, answerPings, card, nil)
}

// connectAvail is connectCard with the state the agent gives in its hello, nil for none.
func (e *env) connectAvail(box, token string, answerPings bool, card *proto.Card, avail *proto.Avail) *fakeAgent {
	e.t.Helper()
	ws, _, err := e.dialAgent(token)
	if err != nil {
		e.t.Fatal(err)
	}
	ws.SetReadLimit(4 << 20)
	e.t.Cleanup(func() { _ = ws.CloseNow() })
	a := &fakeAgent{t: e.t, ws: ws, c: proto.NewCodec(ws), reqs: make(chan proto.Frame, 64),
		cancels: make(chan uint64, 64), pings: make(chan struct{}, 64), pongs: make(chan struct{}, 64), done: make(chan struct{}), answerPings: answerPings}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.c.Send(ctx, proto.Frame{T: "hello", Card: card, Avail: avail}); err != nil {
		e.t.Fatal(err)
	}
	w, err := a.c.Recv(ctx)
	if err != nil || w.T != "welcome" || w.Header["box"] != box {
		e.t.Fatalf("welcome %+v %v", w, err)
	}
	go a.read()
	waitFor(e.t, "box online", func() bool { return e.hub.Online(box) })
	return a
}

func (a *fakeAgent) read() {
	defer close(a.done)
	for {
		f, err := a.c.Recv(context.Background())
		if err != nil {
			return
		}
		switch f.T {
		case "req":
			a.reqs <- f
		case "cancel":
			a.cancels <- f.ID
		case "ping":
			a.pings <- struct{}{}
			if a.answerPings {
				a.send(proto.Frame{T: "pong"})
			}
		case "pong":
			a.pongs <- struct{}{}
		}
	}
}

func (a *fakeAgent) send(fs ...proto.Frame) {
	for _, f := range fs {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := a.c.Send(ctx, f)
		cancel()
		if err != nil {
			return // the test that cares sees the result on the consumer side
		}
	}
}

func (a *fakeAgent) nextReq() proto.Frame {
	a.t.Helper()
	select {
	case f := <-a.reqs:
		return f
	case <-time.After(5 * time.Second):
		a.t.Fatal("agent got no request")
	}
	return proto.Frame{}
}

// answer completes request id with a one-chunk SSE answer.
func (a *fakeAgent) answer(id uint64, text string) {
	a.send(proto.Frame{T: "head", ID: id, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
		proto.Frame{T: "body", ID: id, Body: []byte(`data: {"choices":[{"index":0,"delta":{"content":"` + text + `"}}]}` + "\n\n")},
		proto.Frame{T: "body", ID: id, Body: []byte("data: [DONE]\n\n")},
		proto.Frame{T: "end", ID: id})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		pause(t.Context(), 2*time.Millisecond)
	}
}

func chatBody(model, marker string, stream bool) string {
	b, _ := json.Marshal(map[string]any{"model": model, "stream": stream,
		"messages": []map[string]string{{"role": "user", "content": marker}}})
	return string(b)
}

func (e *env) newRequest(ctx context.Context, box, key, body string) *http.Request {
	req, err := http.NewRequestWithContext(ctx, "POST", e.srv.URL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("X-CT-Box", box)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return req
}

type result struct {
	status int
	body   string
	err    error
}

// post sends one chat request and reads the whole response.
func (e *env) post(box, key, body string) result {
	resp, err := http.DefaultClient.Do(e.newRequest(context.Background(), box, key, body))
	if err != nil {
		return result{err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return result{status: resp.StatusCode, body: string(b), err: err}
}

func (e *env) postAsync(box, key, body string) <-chan result {
	ch := make(chan result, 1)
	go func() { ch <- e.post(box, key, body) }()
	return ch
}

func errMessage(t *testing.T, body string) string {
	t.Helper()
	var v struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("not an error body: %q", body)
	}
	return v.Error.Message
}

func expectError(t *testing.T, r result, status int, msg string) {
	t.Helper()
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.status != status || errMessage(t, r.body) != msg {
		t.Fatalf("got %d %q, want %d %q", r.status, r.body, status, msg)
	}
}

func recv(t *testing.T, ch <-chan result) result {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no response")
	}
	return result{}
}

var m1 = proto.Model{Name: "m1"}

func TestSlotsAndQueue(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-slots"
	e.addBox(box, "tok")
	for i := 0; i < 23; i++ {
		e.addKey(keyID(i), keySecret(i), "", false)
	}
	a := e.connect(box, "tok", true, m1)

	var results []<-chan result
	for i := 0; i < 3; i++ {
		results = append(results, e.postAsync(box, keySecret(i), chatBody("m1", "q", true)))
	}
	r1, r2 := a.nextReq(), a.nextReq()
	waitFor(t, "third request queued", func() bool { return e.hub.Queue(box) == 1 })
	select {
	case f := <-a.reqs:
		t.Fatalf("a third request ran: %d", f.ID)
	case <-time.After(100 * time.Millisecond):
	}
	if n := e.hub.running(box); n != 2 {
		t.Fatalf("running %d", n)
	}
	for i := 3; i < 22; i++ {
		results = append(results, e.postAsync(box, keySecret(i), chatBody("m1", "q", true)))
	}
	waitFor(t, "20 waiting", func() bool { return e.hub.Queue(box) == 20 })

	// The 23rd request finds 2 running and 20 waiting.
	expectError(t, e.post(box, keySecret(22), chatBody("m1", "q", true)), 429, "box busy")

	a.answer(r1.ID, "a")
	a.answer(r2.ID, "b")
	for i := 2; i < 22; i++ {
		f := a.nextReq()
		if n := e.hub.running(box); n > 2 {
			t.Fatalf("running %d", n)
		}
		a.answer(f.ID, "c")
	}
	for i, ch := range results {
		r := recv(t, ch)
		if r.err != nil || r.status != 200 || !strings.Contains(r.body, "[DONE]") {
			t.Fatalf("request %d: %d %q %v", i, r.status, r.body, r.err)
		}
	}
	waitFor(t, "slots free", func() bool { return e.hub.running(box) == 0 && e.hub.Queue(box) == 0 })
}

func keyID(i int) string     { return fmt.Sprintf("k%c", 'a'+i) }
func keySecret(i int) string { return fmt.Sprintf("ctk_secret_%c", 'a'+i) }

func TestOwnerFirst(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-owner"
	e.addBox(box, "tok")
	for i := 0; i < 4; i++ {
		e.addKey(keyID(i), keySecret(i), "", false)
	}
	e.addKey("owner", "ctk_owner", box, false)
	a := e.connect(box, "tok", true, m1)

	c1 := e.postAsync(box, keySecret(0), chatBody("m1", "c1", true))
	c2 := e.postAsync(box, keySecret(1), chatBody("m1", "c2", true))
	f1, f2 := a.nextReq(), a.nextReq()
	c3 := e.postAsync(box, keySecret(2), chatBody("m1", "c3", true))
	waitFor(t, "c3 queued", func() bool { return e.hub.Queue(box) == 1 })
	c4 := e.postAsync(box, keySecret(3), chatBody("m1", "c4", true))
	waitFor(t, "c4 queued", func() bool { return e.hub.Queue(box) == 2 })
	ow := e.postAsync(box, "ctk_owner", chatBody("m1", "owner", true))
	waitFor(t, "owner queued", func() bool { return e.hub.Queue(box) == 3 })

	a.answer(f1.ID, "x")
	next := a.nextReq()
	if !strings.Contains(string(next.Body), `"owner"`) {
		t.Fatalf("first after a slot freed: %s", next.Body)
	}
	a.answer(f2.ID, "x")
	if f := a.nextReq(); !strings.Contains(string(f.Body), `"c3"`) {
		t.Fatalf("second after the owner: %s", f.Body)
	} else {
		a.answer(f.ID, "x")
	}
	a.answer(next.ID, "x")
	a.answer(a.nextReq().ID, "x")
	for _, ch := range []<-chan result{c1, c2, c3, c4, ow} {
		if r := recv(t, ch); r.status != 200 {
			t.Fatalf("status %d %q", r.status, r.body)
		}
	}
}

func TestOwnerJoinsFullQueue(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-ownerfull"
	e.addBox(box, "tok")
	for i := 0; i < 22; i++ {
		e.addKey(keyID(i), keySecret(i), "", false)
	}
	e.addKey("owner", "ctk_owner", box, false)
	a := e.connect(box, "tok", true, m1)
	var consumers []<-chan result
	var first proto.Frame
	for i := 0; i < 22; i++ {
		consumers = append(consumers, e.postAsync(box, keySecret(i), chatBody("m1", "c", true)))
		if i == 1 {
			first = a.nextReq()
			a.nextReq()
		}
		if i >= 2 {
			n := i - 1
			waitFor(t, "queued", func() bool { return e.hub.Queue(box) == n })
		}
	}
	// The queue is full; the owner's request takes the place of the last consumer waiting.
	ow := e.postAsync(box, "ctk_owner", chatBody("m1", "owner", true))
	expectError(t, recv(t, consumers[21]), 429, "box busy")
	waitFor(t, "owner queued", func() bool { return e.hub.Queue(box) == 20 })
	a.answer(first.ID, "x")
	f := a.nextReq()
	if !strings.Contains(string(f.Body), `"owner"`) {
		t.Fatalf("first after a slot freed: %s", f.Body)
	}
	a.answer(f.ID, "x")
	if r := recv(t, ow); r.status != 200 {
		t.Fatalf("owner: %d %q", r.status, r.body)
	}
}

func TestQueueTimeout(t *testing.T) {
	fc := newFakeClock()
	e := newEnv(t, fc, func(h *Hub) { h.PingEvery = 0 }) // heartbeat off: this test moves the clock past 45 s
	const box = "test-queue"
	e.addBox(box, "tok")
	for i := 0; i < 3; i++ {
		e.addKey(keyID(i), keySecret(i), "", false)
	}
	a := e.connect(box, "tok", true, m1)
	e.postAsync(box, keySecret(0), chatBody("m1", "q", true))
	e.postAsync(box, keySecret(1), chatBody("m1", "q", true))
	a.nextReq()
	a.nextReq()
	third := e.postAsync(box, keySecret(2), chatBody("m1", "q", true))
	waitFor(t, "third queued", func() bool { return e.hub.Queue(box) == 1 })

	fc.Advance(89 * time.Second)
	select {
	case r := <-third:
		t.Fatalf("left the queue before 90 s: %d %q", r.status, r.body)
	case <-time.After(100 * time.Millisecond):
	}
	fc.Advance(2 * time.Second)
	expectError(t, recv(t, third), 429, "box busy")
	if q := e.hub.Queue(box); q != 0 {
		t.Fatalf("queue %d", q)
	}
}

func TestCancelFreesSlot(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-cancel"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	respCh := make(chan *http.Response, 1)
	go func() {
		//nolint:bodyclose // the test closes it once it comes through respCh
		resp, err := http.DefaultClient.Do(e.newRequest(ctx, box, "ctk_one", chatBody("m1", "q", true)))
		if err == nil {
			respCh <- resp
		}
	}()
	f := a.nextReq()
	a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte(`data: {"choices":[{"delta":{"content":"Hi"}}]}` + "\n\n")})
	var resp *http.Response
	select {
	case resp = <-respCh:
	case <-time.After(5 * time.Second):
		t.Fatal("no response head")
	}
	defer func() { _ = resp.Body.Close() }()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.Contains(line, "Hi") {
		t.Fatalf("first line %q %v", line, err)
	}

	cancel()
	start := time.Now()
	select {
	case id := <-a.cancels:
		if id != f.ID {
			t.Fatalf("cancel for %d, want %d", id, f.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent saw no cancel")
	}
	waitFor(t, "slot freed", func() bool { return e.hub.running(box) == 0 })
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("slot freed after %v", d)
	}
	_ = resp.Body.Close()
}

// TestStalledConsumerFreesSlot: a consumer that keeps its connection open and stops reading frees
// the box's slot once one write to it has waited WriteTimeout. The agent's answer is larger than
// the sockets between them hold, so a write blocks; the agent is told to cancel.
func TestStalledConsumerFreesSlot(t *testing.T) {
	e := newEnv(t, nil)
	e.proxy.WriteTimeout = 300 * time.Millisecond // before connect: the hub's lock orders it before any request
	const box = "test-stalled"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)

	addr := strings.TrimPrefix(e.srv.URL, "http://")
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(4 << 10)
	}
	body := chatBody("m1", "q", true)
	if _, err := fmt.Fprintf(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: %s\r\nX-CT-Box: %s\r\n"+
		"Authorization: Bearer ctk_one\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
		addr, box, len(body), body); err != nil {
		t.Fatal(err)
	}
	f := a.nextReq()
	a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}})
	chunk := []byte("data: " + strings.Repeat("x", 64<<10) + "\n\n")
	for range 256 { // 16 MB, read by nobody
		a.send(proto.Frame{T: "body", ID: f.ID, Body: chunk})
	}
	waitFor(t, "slot freed", func() bool { return e.hub.running(box) == 0 })
	select {
	case id := <-a.cancels:
		if id != f.ID {
			t.Fatalf("cancel for %d, want %d", id, f.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent saw no cancel")
	}
}

func TestAgentDropEndsStreams(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-drop"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)

	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
	f := a.nextReq()
	first := `data: {"choices":[{"delta":{"content":"Hi"}}]}` + "\n\n"
	a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte(first)})
	pause(t.Context(), 50*time.Millisecond)
	_ = a.ws.CloseNow()

	r := recv(t, res)
	want := first + `data: {"error":{"message":"box went offline"}}` + "\n\n"
	if r.status != 200 || r.body != want {
		t.Fatalf("got %d %q, want %q", r.status, r.body, want)
	}
	if e.hub.Online(box) {
		t.Fatal("box still online")
	}
	waitFor(t, "slot freed", func() bool { return e.hub.running(box) == 0 })
	expectError(t, e.post(box, "ctk_one", chatBody("m1", "q", true)), 503, "box offline")
	waitFor(t, "disconnect recorded", func() bool {
		cs, _ := e.st.ListConnections(t.Context(), box)
		return len(cs) == 1 && cs[0].DisconnectedAt != nil
	})
}

func TestHeartbeatOffline(t *testing.T) {
	t.Run("silent agent", func(t *testing.T) {
		fc := newFakeClock()
		e := newEnv(t, fc)
		const box = "test-silent"
		e.addBox(box, "tok")
		a := e.connect(box, "tok", false, m1)
		for i := 0; i < 2; i++ { // pings at 15 s and 30 s go unanswered
			waitFor(t, "heartbeat timer", func() bool { return fc.Pending() == 1 })
			fc.Advance(15 * time.Second)
			select {
			case <-a.pings:
			case <-time.After(5 * time.Second):
				t.Fatal("no ping")
			}
		}
		waitFor(t, "heartbeat timer", func() bool { return fc.Pending() == 1 })
		fc.Advance(14 * time.Second)
		pause(t.Context(), 50*time.Millisecond)
		if !e.hub.Online(box) {
			t.Fatal("offline before 45 s")
		}
		fc.Advance(time.Second)
		waitFor(t, "offline", func() bool { return !e.hub.Online(box) })
		select {
		case <-a.done:
		case <-time.After(5 * time.Second):
			t.Fatal("connection not closed")
		}
		waitFor(t, "disconnect recorded", func() bool {
			cs, _ := e.st.ListConnections(t.Context(), box)
			return len(cs) == 1 && cs[0].DisconnectedAt != nil &&
				cs[0].DisconnectedAt.Sub(cs[0].ConnectedAt) == 45*time.Second
		})
	})
	t.Run("answering agent", func(t *testing.T) {
		fc := newFakeClock()
		e := newEnv(t, fc)
		const box = "test-alive"
		e.addBox(box, "tok")
		a := e.connect(box, "tok", true, m1)
		for i := 0; i < 8; i++ {
			waitFor(t, "heartbeat timer", func() bool { return fc.Pending() == 1 })
			fc.Advance(15 * time.Second)
			select {
			case <-a.pings:
			case <-time.After(5 * time.Second):
				t.Fatal("no ping")
			}
			now := fc.Now()
			waitFor(t, "pong seen", func() bool { return e.hub.lastSeen(box).Equal(now) })
		}
		if !e.hub.Online(box) {
			t.Fatal("answering agent went offline")
		}
	})
}

// TestTotalTimeout: a request ends Total after it was relayed (10 minutes in production), however
// steadily its answer streams: an engine that never finishes cannot hold one of the box's slots.
// The consumer gets the answer so far and "box timed out", the ledger records 504, and the agent
// is told to cancel.
func TestTotalTimeout(t *testing.T) {
	if h := NewHub(t.Context(), newEnv(t, nil).st, nil); h.Total != 10*time.Minute {
		t.Fatalf("production total %v, want 10m", h.Total)
	}
	e := newEnv(t, nil, func(h *Hub) { h.Total = 300 * time.Millisecond })
	const box = "test-total"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)

	start := time.Now() // before the post: the hub's timer starts at the relay, so the floor holds
	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
	f := a.nextReq()
	a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}})
	stop := make(chan struct{})
	defer close(stop)
	go func() { // a token every 20 ms, never the end
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			a.send(proto.Frame{T: "body", ID: f.ID, Body: []byte(`data: {"choices":[{"delta":{"content":"x"}}]}` + "\n\n")})
		}
	}()
	r := recv(t, res)
	if d := time.Since(start); d < 300*time.Millisecond || d > 3*time.Second {
		t.Errorf("ended after %v, want about 300ms", d)
	}
	if r.status != 200 || !strings.Contains(r.body, `"content":"x"`) ||
		!strings.HasSuffix(r.body, `data: {"error":{"message":"box timed out"}}`+"\n\n") {
		t.Fatalf("got %d %q", r.status, r.body)
	}
	select {
	case id := <-a.cancels:
		if id != f.ID {
			t.Fatalf("cancel for %d, want %d", id, f.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent saw no cancel")
	}
	waitFor(t, "slot freed", func() bool { return e.hub.running(box) == 0 })
	var rows []store.Usage
	waitFor(t, "ledger row", func() bool { rows, _ = e.st.ListUsage(t.Context(), box); return len(rows) == 1 })
	if rows[0].Status != 504 {
		t.Fatalf("ledger status %d, want 504", rows[0].Status)
	}
}

func TestFirstByteTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		head bool // the agent sends head, then nothing
	}{{"no head", false}, {"head only", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, nil, func(h *Hub) { h.FirstByte = 200 * time.Millisecond })
			const box = "test-firstbyte"
			e.addBox(box, "tok")
			e.addKey("k1", "ctk_one", "", false)
			a := e.connect(box, "tok", true, m1)

			res := e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
			f := a.nextReq()
			if tc.head {
				a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}})
			}
			expectError(t, recv(t, res), 504, "box timed out")
			select {
			case id := <-a.cancels:
				if id != f.ID {
					t.Fatalf("cancel %d want %d", id, f.ID)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("agent saw no cancel")
			}
			waitFor(t, "slot freed", func() bool { return e.hub.running(box) == 0 })

			// Late frames for the timed-out request are dropped and the box keeps serving.
			a.send(proto.Frame{T: "head", ID: f.ID, Status: 200}, proto.Frame{T: "body", ID: f.ID, Body: []byte("late")})
			res = e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
			a.answer(a.nextReq().ID, "ok")
			if r := recv(t, res); r.status != 200 || strings.Contains(r.body, "late") {
				t.Fatalf("after timeout: %d %q", r.status, r.body)
			}
			// A response that ends with no body is complete, not a timeout.
			res = e.postAsync(box, "ctk_one", chatBody("m1", "q", false))
			g := a.nextReq()
			a.send(proto.Frame{T: "head", ID: g.ID, Status: 200, Header: map[string]string{"Content-Type": "application/json"}},
				proto.Frame{T: "end", ID: g.ID})
			if r := recv(t, res); r.status != 200 || r.body != "" {
				t.Fatalf("empty body: %d %q", r.status, r.body)
			}
		})
	}
}

// limitsOnTheClock starts an env whose first-byte and total limits run at their production values
// on fc, with no heartbeat, since the clock jumps minutes at a time. lines collects the hub's log.
func limitsOnTheClock(t *testing.T, fc *fakeClock, box string) (*env, *fakeAgent, *logLines) {
	t.Helper()
	if h := NewHub(t.Context(), newEnv(t, nil).st, nil); h.FirstByte != 5*time.Minute || h.Total != 10*time.Minute {
		t.Fatalf("production first byte %v and total %v, want 5m and 10m", h.FirstByte, h.Total)
	}
	lines := &logLines{}
	e := newEnv(t, fc, func(h *Hub) { h.PingEvery, h.logf = 0, lines.logf })
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	return e, e.connect(box, "tok", true, m1), lines
}

// expectCancel waits for the agent to be told to cancel request id.
func expectCancel(t *testing.T, a *fakeAgent, id uint64) {
	t.Helper()
	select {
	case got := <-a.cancels:
		if got != id {
			t.Fatalf("cancel %d want %d", got, id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent saw no cancel")
	}
}

// TestFirstByteStreamsOnly: FirstByte bounds the wait for the first body frame of a streamed
// answer only. A batch answer's first body frame is the whole answer, which a large model can take
// two minutes or more to write, so a batch call waits up to Total: one answered 121 s after it was
// relayed, on the hub's clock, gets 200, and its ledger row has a duration and no first-token time.
// A stream with no first byte within FirstByte (5 minutes) still gets 504, and not a second sooner.
// Each limit is a timer on the hub's clock, so the clock's pending timers show which have fired.
func TestFirstByteStreamsOnly(t *testing.T) {
	fc := newFakeClock()
	const box = "test-batch"
	e, a, _ := limitsOnTheClock(t, fc, box)

	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", false))
	f := a.nextReq() // the limits are set before the request goes out
	if n := fc.Pending(); n != 2 {
		t.Fatalf("%d timers for a batch call, want 2: Total, and the line at FirstByte", n)
	}
	fc.Advance(121 * time.Second)
	if n := fc.Pending(); n != 2 {
		t.Fatalf("%d timers 121 s into a batch call, want 2: none has fired", n)
	}
	const whole = `{"choices":[{"index":0,"message":{"role":"assistant","content":"Hi"}}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`
	a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "application/json"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte(whole)}, proto.Frame{T: "end", ID: f.ID})
	if r := recv(t, res); r.status != 200 || r.body != whole {
		t.Fatalf("batch answer after 121 s: %d %q", r.status, r.body)
	}
	var rows []store.Usage
	waitFor(t, "ledger row", func() bool { rows, _ = e.st.ListUsage(t.Context(), box); return len(rows) == 1 })
	if u := rows[0]; u.Status != 200 || u.TTFTMS != nil || u.DurationMS != 121_000 || u.CompletionTokens == nil || *u.CompletionTokens != 1 {
		t.Fatalf("batch ledger row %+v", u)
	}
	waitFor(t, "the finished call's timers stopped", func() bool { return fc.Pending() == 0 })

	res = e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
	g := a.nextReq()
	fc.Advance(5*time.Minute - time.Second)
	if n := fc.Pending(); n != 2 {
		t.Fatalf("%d timers a second before FirstByte, want 2: FirstByte and Total", n)
	}
	select {
	case r := <-res:
		t.Fatalf("stream ended before FirstByte: %d %q", r.status, r.body)
	default:
	}
	fc.Advance(time.Second) // FirstByte fires within Advance
	expectError(t, recv(t, res), 504, "box timed out")
	expectCancel(t, a, g.ID)
	waitFor(t, "ledger row", func() bool { rows, _ = e.st.ListUsage(t.Context(), box); return len(rows) == 2 })
	for _, u := range rows {
		if u.Status == 504 && u.DurationMS != 300_000 {
			t.Fatalf("stream ledger row %+v", u)
		}
	}
	waitFor(t, "the timed-out call's timers stopped", func() bool { return fc.Pending() == 0 })
}

// TestBatchTotalTimeout: a batch call the agent never answers ends at Total (10 minutes), which
// bounds every slot, and not a second sooner; FirstByte does not end it. At FirstByte the gateway
// logs that the call is still waiting, so an operator sees an engine that hangs while it holds a
// slot.
func TestBatchTotalTimeout(t *testing.T) {
	fc := newFakeClock()
	const box = "test-batch-total"
	e, a, lines := limitsOnTheClock(t, fc, box)

	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", false))
	f := a.nextReq()
	fc.Advance(5 * time.Minute)
	want := fmt.Sprintf("box %s: batch call %d has had no answer for 5m0s; the 10m0s limit ends it", box, f.ID)
	lines.mu.Lock()
	logged := slices.Contains(lines.lines, want)
	lines.mu.Unlock()
	if !logged {
		t.Fatalf("lines %q, want %q", lines.lines, want)
	}
	fc.Advance(5*time.Minute - time.Second)
	if n := fc.Pending(); n != 1 {
		t.Fatalf("%d timers a second before Total, want 1: Total", n)
	}
	select {
	case r := <-res:
		t.Fatalf("batch call ended before Total: %d %q", r.status, r.body)
	default:
	}
	fc.Advance(time.Second) // Total fires within Advance
	expectError(t, recv(t, res), 504, "box timed out")
	expectCancel(t, a, f.ID)
	waitFor(t, "slot freed", func() bool { return e.hub.running(box) == 0 })
	var rows []store.Usage
	waitFor(t, "ledger row", func() bool { rows, _ = e.st.ListUsage(t.Context(), box); return len(rows) == 1 })
	if u := rows[0]; u.Status != 504 || u.DurationMS != 600_000 || u.TTFTMS != nil {
		t.Fatalf("ledger row %+v", u)
	}
}

func TestHubClose(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-close"
	e.addBox(box, "tok")
	e.addBox("test-hello", "tok-hello")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)
	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
	f := a.nextReq()
	a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte(`data: {"choices":[{"delta":{"content":"Hi"}}]}` + "\n\n")})
	// A second agent has connected and not yet said hello; Close must not wait out its hello timeout.
	silent, _, err := e.dialAgent("tok-hello")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.CloseNow() }()

	closed := make(chan struct{})
	go func() { e.hub.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	// Close has waited for ServeAgent, so the disconnect is on record already.
	if e.hub.Online(box) {
		t.Fatal("box online after Close")
	}
	if cs, _ := e.st.ListConnections(t.Context(), box); len(cs) != 1 || cs[0].DisconnectedAt == nil {
		t.Fatalf("connections %+v", cs)
	}
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatal("agent connection not closed")
	}
	if r := recv(t, res); !strings.Contains(r.body, `"box went offline"`) {
		t.Fatalf("stream: %q", r.body)
	}
	if _, status, err := e.dialAgent("tok"); err == nil || status != 503 {
		t.Fatalf("connect after Close: status %d %v", status, err)
	}
}

func TestAgentAuthAndCard(t *testing.T) {
	e := newEnv(t, nil)
	e.addBox("sevslaptop", "tok")
	if err := e.st.InsertBox(e.t.Context(), store.Box{Name: "test-off", TokenHash: hashSecret("tok-off"), CreatedAt: time.Now(), Disabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, status, err := e.dialAgent("wrong"); err == nil || status != 401 {
		t.Fatalf("bad token: status %d %v", status, err)
	}
	if _, status, err := e.dialAgent("tok-off"); err == nil || status != 403 {
		t.Fatalf("disabled box: status %d %v", status, err)
	}
	think := proto.Model{Name: "qwen4:35b-a3b", ThinkOff: json.RawMessage(`{"think":false}`)}
	e.connect("sevslaptop", "tok", true, think)
	b, err := e.st.GetBox(t.Context(), "sevslaptop")
	if err != nil {
		t.Fatal(err)
	}
	var card proto.Card
	if err := json.Unmarshal([]byte(b.CardJSON), &card); err != nil {
		t.Fatalf("card_json %q: %v", b.CardJSON, err)
	}
	if card.Hostname != "sevslaptop-host" || len(card.Models) != 1 || string(card.Models[0].ThinkOff) != `{"think":false}` {
		t.Fatalf("card %+v", card)
	}
	if ms := e.hub.models("sevslaptop"); len(ms) != 1 || ms[0].Name != "qwen4:35b-a3b" {
		t.Fatalf("models %+v", ms)
	}
	cs, _ := e.st.ListConnections(t.Context(), "sevslaptop")
	if len(cs) != 1 || cs[0].DisconnectedAt != nil {
		t.Fatalf("connections %+v", cs)
	}
}

func TestReconnectReplacesConnection(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-replace"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	old := e.connect(box, "tok", true, m1)
	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
	f := old.nextReq()
	old.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}})
	fresh := e.connect(box, "tok", true, m1)
	select {
	case <-old.done:
	case <-time.After(5 * time.Second):
		t.Fatal("old connection not closed")
	}
	if r := recv(t, res); !strings.Contains(r.body, "box went offline") {
		t.Fatalf("stream on the old connection: %q", r.body)
	}
	if !e.hub.Online(box) {
		t.Fatal("box offline after reconnect")
	}
	res = e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
	fresh.answer(fresh.nextReq().ID, "ok")
	if r := recv(t, res); r.status != 200 {
		t.Fatalf("on the new connection: %d %q", r.status, r.body)
	}
}

// logLines collects the hub's lines on agent connections.
type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

// closed waits for box's first "connection closed" line and returns it.
func (l *logLines) closed(t *testing.T, box string) string {
	t.Helper()
	var line string
	waitFor(t, box+"'s close line", func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, s := range l.lines {
			if strings.HasPrefix(s, "box "+box+": connection closed") {
				line = s
				return true
			}
		}
		return false
	})
	return line
}

// stallListener hands out server connections whose writes hang once stalled is set, as a write to
// an agent whose network has stopped taking data does, until the connection is closed. closing,
// when set, runs once as a connection's Close begins, before its reader can see it closed.
type stallListener struct {
	net.Listener
	stalled atomic.Bool
	closing func()
}

func (l *stallListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &stallConn{Conn: c, stalled: &l.stalled, closing: l.closing, gone: make(chan struct{})}, nil
}

type stallConn struct {
	net.Conn
	stalled *atomic.Bool
	closing func()
	gone    chan struct{} // closed by Close
	once    sync.Once
}

func (c *stallConn) Write(p []byte) (int, error) {
	if c.stalled.Load() {
		<-c.gone
		return 0, net.ErrClosed
	}
	return c.Conn.Write(p)
}

func (c *stallConn) Close() error {
	c.once.Do(func() {
		if c.closing != nil {
			c.closing()
		}
		close(c.gone)
	})
	return c.Conn.Close()
}

// TestCloseReasonLogged: the hub's line for a closed agent connection says how long it was up
// and why it closed, so a box that keeps dropping shows its cause in the gateway's log.
func TestCloseReasonLogged(t *testing.T) {
	const box = "test-why"
	start := func(t *testing.T, fc *fakeClock, tune ...func(*Hub)) (*env, *logLines) {
		lines := &logLines{}
		e := newEnv(t, fc, append([]func(*Hub){func(h *Hub) { h.logf = lines.logf }}, tune...)...)
		e.addBox(box, "tok")
		return e, lines
	}
	want := func(t *testing.T, line, suffix string) {
		t.Helper()
		if !strings.HasPrefix(line, "box "+box+": connection closed after ") || !strings.HasSuffix(line, suffix) {
			t.Fatalf("close line %q, want it to end %q", line, suffix)
		}
	}

	t.Run("agent stopped", func(t *testing.T) {
		e, lines := start(t, nil)
		a := e.connect(box, "tok", true, m1)
		_ = a.ws.Close(websocket.StatusNormalClosure, "ct-agent stopped")
		want(t, lines.closed(t, box), ": the agent closed it with status StatusNormalClosure")
	})
	t.Run("no close frame", func(t *testing.T) {
		e, lines := start(t, nil)
		a := e.connect(box, "tok", true, m1)
		_ = a.ws.CloseNow()
		want(t, lines.closed(t, box), ": the connection ended without a close frame")
	})
	t.Run("replaced", func(t *testing.T) {
		e, lines := start(t, nil)
		old := e.connect(box, "tok", true, m1)
		e.connect(box, "tok", true, m1)
		<-old.done
		want(t, lines.closed(t, box), ": replaced by a new connection on the same box token")
	})
	t.Run("heartbeat", func(t *testing.T) {
		fc := newFakeClock()
		e, lines := start(t, fc)
		e.connect(box, "tok", false, m1)
		for _, d := range []time.Duration{15 * time.Second, 15 * time.Second, 15 * time.Second} {
			waitFor(t, "heartbeat timer", func() bool { return fc.Pending() == 1 })
			fc.Advance(d)
		}
		if line := lines.closed(t, box); line != "box "+box+": connection closed after 45s: no heartbeat: no frame from the agent for 45s" {
			t.Fatalf("close line %q", line)
		}
	})
	t.Run("send timeout", func(t *testing.T) {
		fc := newFakeClock()
		e, lines := start(t, fc, func(h *Hub) { h.SendTimeout = 100 * time.Millisecond })
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		sl := &stallListener{Listener: l}
		srv := httptest.NewUnstartedServer(http.HandlerFunc(e.hub.ServeAgent))
		_ = srv.Listener.Close()
		srv.Listener = sl
		srv.Start()
		t.Cleanup(srv.Close)
		t.Cleanup(e.hub.Close) // runs first, so srv.Close has no agent to wait for
		via := *e
		via.srv = srv
		a := via.connect(box, "tok", true, m1)
		sl.stalled.Store(true)
		waitFor(t, "heartbeat timer", func() bool { return fc.Pending() == 1 })
		fc.Advance(15 * time.Second) // the ping's write hangs
		want(t, lines.closed(t, box), "after 15s: a ping frame took longer than the 100ms send timeout")
		select {
		case <-a.done:
		case <-time.After(5 * time.Second):
			t.Fatal("connection not closed")
		}
	})
}

// TestSendEncodeErrorKeepsTheConnection: a frame that cannot be encoded never reaches the socket, so
// send fails it and leaves the connection, and every call in flight on it, alone.
func TestSendEncodeErrorKeepsTheConnection(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-encode"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)
	e.hub.mu.Lock()
	ac := e.hub.boxes[box].conn
	e.hub.mu.Unlock()
	bad := proto.Frame{T: "hello", Card: &proto.Card{Models: []proto.Model{{Name: "m1", ThinkOff: json.RawMessage("{")}}}}
	if err := e.hub.send(t.Context(), ac, bad); err == nil {
		t.Fatal("an invalid frame was sent")
	}
	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
	a.answer(a.nextReq().ID, "ok")
	if r := recv(t, res); r.status != 200 {
		t.Fatalf("after the encode error: %d %q", r.status, r.body)
	}
	select {
	case <-a.done:
		t.Fatal("the connection closed")
	default:
	}
}

// TestHelloCardWrites: a hello after the one that opens the connection replaces the box's card
// at most once every CardEvery; one sooner is dropped, so an agent sending hellos without pause
// cannot keep the database busy writing cards.
func TestHelloCardWrites(t *testing.T) {
	fc := newFakeClock()
	e := newEnv(t, fc)
	const box = "test-hellos"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)
	stored := func() string {
		b, err := e.st.GetBox(t.Context(), box)
		if err != nil {
			t.Fatal(err)
		}
		var c proto.Card
		_ = json.Unmarshal([]byte(b.CardJSON), &c)
		return c.Hostname
	}
	models := func() string {
		ms := e.hub.models(box)
		if len(ms) != 1 {
			return fmt.Sprint(ms)
		}
		return ms[0].Name
	}

	// Hellos right after the first, then an answer: the hub reads frames in order, so by the time
	// the answer arrives it has read every hello.
	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", true))
	f := a.nextReq()
	for i := range 50 {
		a.send(proto.Frame{T: "hello", Card: &proto.Card{Hostname: fmt.Sprintf("spam-%d", i), Models: []proto.Model{{Name: "m2"}}}})
	}
	a.answer(f.ID, "ok")
	if r := recv(t, res); r.status != 200 {
		t.Fatalf("answer: %d %q", r.status, r.body)
	}
	if got, want := stored()+" "+models(), box+"-host m1"; got != want {
		t.Fatalf("after hellos within %v: card %s, want %s", e.hub.CardEvery, got, want)
	}

	fc.Advance(e.hub.CardEvery)
	a.send(proto.Frame{T: "hello", Card: &proto.Card{Hostname: "later", Models: []proto.Model{{Name: "m3"}}}})
	waitFor(t, "the later card", func() bool { return stored() == "later" && models() == "m3" })
}

// TestVideoCallUses30MinuteTimeout verifies POST /v1/videos gets a generous 30-minute VideoTotal
// timeout (so 13-20 minute local video generations complete cleanly), expires at 30 minutes, while
// chat calls keep the 10-minute Total timeout.
func TestVideoCallUses30MinuteTimeout(t *testing.T) {
	fc := newFakeClock()
	e := newEnv(t, fc)
	e.hub.PingEvery = 0
	if e.hub.Total != 10*time.Minute || e.hub.VideoTotal != 30*time.Minute {
		t.Fatalf("NewHub timeouts: Total=%v VideoTotal=%v, want 10m and 30m", e.hub.Total, e.hub.VideoTotal)
	}
	const box = "test-video-timeout"
	e.addBox(box, "tok")
	a := e.connect(box, "tok", true, proto.Model{Name: "ltx-video"})

	// 1. A 20-minute POST /v1/videos generation succeeds (past the 10-minute chat Total).
	vidCh := make(chan struct {
		s   *Stream
		err error
	}, 1)
	go func() {
		s, err := e.hub.Do(t.Context(), box, false, false, proto.Frame{
			Method: http.MethodPost,
			Path:   "/v1/videos",
			Body:   []byte(`{"model":"ltx-video","prompt":"waves"}`),
		})
		vidCh <- struct {
			s   *Stream
			err error
		}{s, err}
	}()
	f := a.nextReq()
	fc.Advance(20 * time.Minute)
	select {
	case got := <-vidCh:
		t.Fatalf("video call ended early at 20m: err=%v", got.err)
	case <-time.After(50 * time.Millisecond):
	}
	a.send(
		proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "video/mp4"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte("ftypmp42")},
		proto.Frame{T: "end", ID: f.ID},
	)
	got := <-vidCh
	if got.err != nil {
		t.Fatalf("video call at 20m failed: %v", got.err)
	}
	got.s.Close()

	// 2. A hung POST /v1/videos call times out after 30 minutes.
	vidTimeoutCh := make(chan error, 1)
	go func() {
		s, err := e.hub.Do(t.Context(), box, false, false, proto.Frame{
			Method: http.MethodPost,
			Path:   "/v1/videos",
			Body:   []byte(`{"model":"ltx-video","prompt":"stuck"}`),
		})
		if s != nil {
			s.Close()
		}
		vidTimeoutCh <- err
	}()
	_ = a.nextReq()
	fc.Advance(30*time.Minute + time.Second)
	if err := <-vidTimeoutCh; !errors.Is(err, ErrTimeout) {
		t.Fatalf("hung video call after 30m: got %v, want ErrTimeout", err)
	}

	// 3. Regular chat calls still time out at 10 minutes.
	chatTimeoutCh := make(chan error, 1)
	go func() {
		s, err := e.hub.Do(t.Context(), box, false, false, proto.Frame{
			Method: http.MethodPost,
			Path:   "/v1/chat/completions",
			Body:   []byte(`{"model":"ltx-video","messages":[{"role":"user","content":"hi"}]}`),
		})
		if s != nil {
			s.Close()
		}
		chatTimeoutCh <- err
	}()
	_ = a.nextReq()
	fc.Advance(10*time.Minute + time.Second)
	if err := <-chatTimeoutCh; !errors.Is(err, ErrTimeout) {
		t.Fatalf("hung chat call after 10m: got %v, want ErrTimeout", err)
	}
}

// pause waits d on a timer, or less when ctx ends first.
func pause(ctx context.Context, d time.Duration) {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-tm.C:
	case <-ctx.Done():
	}
}

// TestSendAfterCloseIsOffline: once the hub has closed an agent's connection, a prompt for that
// box answers as an offline box does, reaches no agent and adds no answered call to the ledger.
// The node hub needed its shut state for the window between the close and the reader's end; the
// second case holds the reader in that window.
func TestSendAfterCloseIsOffline(t *testing.T) {
	const box = "test-after-close"
	noAnswer := func(t *testing.T, e *env, a *fakeAgent) {
		t.Helper()
		select {
		case f := <-a.reqs:
			t.Fatalf("the agent got request %d after the close", f.ID)
		default:
		}
		rows, err := e.st.ListUsage(t.Context(), box)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range rows {
			if u.Status == http.StatusOK {
				t.Fatalf("ledger counts an answered call after the close: %+v", u)
			}
		}
	}

	t.Run("after the gateway's close hook", func(t *testing.T) {
		e := newEnv(t, nil)
		e.addBox(box, "tok")
		e.addBox("test-never", "tok-never")
		e.addKey("k1", "ctk_one", "", false)
		offline := e.post("test-never", "ctk_one", chatBody("m1", "q", true))
		expectError(t, offline, http.StatusServiceUnavailable, ErrOffline.Error())
		a := e.connect(box, "tok", true, m1)
		e.hub.Close()
		expectError(t, e.post(box, "ctk_one", chatBody("m1", "q", true)), offline.status, errMessage(t, offline.body))
		noAnswer(t, e, a)
	})

	t.Run("after closeWith, before the reader ends", func(t *testing.T) {
		// The reader stamps each frame it reads with the hub's clock; the test holds it there, so
		// the reader has not ended when the prompt arrives.
		var hold atomic.Pointer[chan struct{}]
		entered, gate := make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(gate) }) }
		t.Cleanup(release)
		e := newEnv(t, nil, func(h *Hub) {
			h.PingEvery = 0
			h.now = func() time.Time {
				if g := hold.Swap(nil); g != nil {
					close(entered)
					<-*g
				}
				return time.Now()
			}
		})
		e.addBox(box, "tok")
		e.addKey("k1", "ctk_one", "", false)
		a := e.connect(box, "tok", true, m1)
		e.hub.mu.Lock()
		ac := e.hub.boxes[box].conn
		e.hub.mu.Unlock()
		hold.Store(&gate)
		a.send(proto.Frame{T: "pong"})
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the reader did not reach the hub's clock within 5 s of the agent's frame")
		}
		ac.closeWith("closed by the test")
		if !e.hub.Online(box) {
			t.Fatal("the box went offline while its reader was held")
		}
		_, err := e.hub.Do(t.Context(), box, false, true, proto.Frame{Method: "POST", Path: "/v1/chat/completions"})
		if !errors.Is(err, ErrOffline) && !errors.Is(err, ErrWentOffline) {
			t.Fatalf("Do after closeWith: %v, want ErrOffline or ErrWentOffline", err)
		}
		if statusOf(err) != http.StatusServiceUnavailable {
			t.Fatalf("Do after closeWith: %v answers %d, want 503", err, statusOf(err))
		}
		t.Logf("Do after closeWith, before the reader ended: %v", err)
		release()
		waitFor(t, "box offline", func() bool { return !e.hub.Online(box) })
		noAnswer(t, e, a)
	})
}
