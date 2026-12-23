package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/proto"
)

// withEvents makes env write its reports as JSON lines to the returned buffer, as --json and
// --events json do.
func withEvents(env *Env) *syncBuf {
	buf := &syncBuf{}
	env.Events = event.NewWriter(buf)
	return buf
}

// lines decodes every JSON line in buf, and fails on anything else there.
func lines(t *testing.T, buf *syncBuf) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not a JSON line: %q", l)
		}
		if m["v"] != 1.0 {
			t.Fatalf("line without v 1: %q", l)
		}
		out = append(out, m)
	}
	return out
}

func ofType(t *testing.T, buf *syncBuf, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, m := range lines(t, buf) {
		if m["type"] == typ {
			out = append(out, m)
		}
	}
	return out
}

// waitType waits for the n-th line of type typ and returns it.
func waitType(t *testing.T, buf *syncBuf, typ string, n int) map[string]any {
	t.Helper()
	var got []map[string]any
	waitFor(t, "a "+typ+" line", func() bool {
		got = ofType(t, buf, typ)
		return len(got) >= n
	})
	return got[n-1]
}

func types(t *testing.T, buf *syncBuf) []string {
	t.Helper()
	var out []string
	for _, m := range lines(t, buf) {
		out = append(out, str(m["type"]))
	}
	return out
}

func sameList(v any, want ...string) bool {
	_, ok := v.([]any)
	return ok && slices.Equal(list(v), want)
}

// list is v as a list of strings, or nil when it is none.
func list(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, str(x))
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// frontEngine stands before a stub engine: while down it closes every connection unanswered, as a
// stopped engine's port does, and while hold is set it keeps each chat until release closes.
type frontEngine struct {
	srv     *httptest.Server
	down    atomic.Bool
	hold    atomic.Bool
	held    chan struct{}
	release chan struct{}
	once    sync.Once
}

// unhold lets every held chat go on to the engine.
func (f *frontEngine) unhold() { f.once.Do(func() { close(f.release) }) }

func newFrontEngine(t *testing.T, eng *stubEngine) *frontEngine {
	f := &frontEngine{held: make(chan struct{}, 16), release: make(chan struct{})}
	target, _ := url.Parse(eng.srv.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.down.Load() {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
			return
		}
		if f.hold.Load() && (r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/api/chat") {
			f.held <- struct{}{}
			select {
			case <-f.release:
			case <-r.Context().Done():
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		f.unhold() // a held handler reads no body, so it would not see its client go
		f.srv.CloseClientConnections()
		f.srv.Close()
	})
	return f
}

func (f *frontEngine) waitHeld(t *testing.T) {
	t.Helper()
	select {
	case <-f.held:
	case <-time.After(5 * time.Second):
		t.Fatal("no chat reached the engine")
	}
}

// TestRunReports: with Events, run writes starting, engine_detected and connected; a call line
// per relayed call with its endpoint, model, status, outcome, the engine's token counts and its
// duration, and never a word of a prompt or an answer; disconnected with the reason and the
// retry delay; and on a stop, shutting_down and stopped last. A report goes out as its line
// alone, while the lines that are no report stay on Out.
func TestRunReports(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	evs := withEvents(&env)
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen2.5:0.5b")
	stop := startRun(t, env)
	c := gw.next(t)
	waitType(t, evs, "connected", 1)
	if got := types(t, evs); !slices.Equal(got, []string{"starting", "engine_detected", "connected"}) {
		t.Fatalf("first lines %q", got)
	}
	if st := ofType(t, evs, "starting")[0]; st["box"] != "sevslaptop" || st["server"] != gw.srv.URL || st["agent_version"] != Version {
		t.Errorf("starting %v", st)
	}
	ed := ofType(t, evs, "engine_detected")[0]
	if e, _ := ed["engine"].(map[string]any); e["name"] != "Ollama" || e["version"] != "0.40.21" || e["url"] != eng.srv.URL ||
		!sameList(ed["models"], "qwen2.5:0.5b") || !slices.Contains(list(ed["capabilities"]), "chat") {
		t.Errorf("engine_detected %v", ed)
	}
	if cn := ofType(t, evs, "connected")[0]; cn["box"] != "sevslaptop" || !strings.HasPrefix(str(cn["api"]), gw.srv.URL+"/v1") ||
		!sameList(cn["models"], "qwen2.5:0.5b") {
		t.Errorf("connected %v", cn)
	}

	if a := c.do(1, "POST", "/v1/chat/completions", chatJSON("qwen2.5:0.5b", "secret prompt words", false)); a.head.Status != 200 {
		t.Fatalf("chat: %+v", a)
	}
	call := waitType(t, evs, "call", 1)
	if call["endpoint"] != "/v1/chat/completions" || call["model"] != "qwen2.5:0.5b" || call["status"] != 200.0 ||
		call["outcome"] != "completed" || call["tokens_in"] == nil || call["tokens_out"] == nil {
		t.Errorf("call %v", call)
	}
	if _, ok := call["duration_ms"].(float64); !ok {
		t.Errorf("call without duration_ms: %v", call)
	}
	if a := c.do(2, "POST", "/v1/chat/completions", chatJSON("llama3.2:3b", "hi", false)); a.head.Status != 400 {
		t.Fatalf("unshared: %+v", a)
	}
	if ref := waitType(t, evs, "call", 2); ref["outcome"] != "refused" || ref["status"] != 400.0 || ref["model"] != "llama3.2:3b" ||
		ref["tokens_in"] != nil {
		t.Errorf("refused call %v", ref)
	}
	for _, words := range []string{"secret prompt words", "hello from the stub"} {
		if strings.Contains(evs.String(), words) || strings.Contains(out.String(), words) {
			t.Errorf("a line carries %q", words)
		}
	}

	_ = c.ws.Close(4000, "replaced by a test")
	dc := waitType(t, evs, "disconnected", 1)
	if dc["was_connected"] != true || dc["token_refused"] != false || dc["retry_in_ms"] != 1000.0 ||
		!strings.Contains(str(dc["reason"]), "replaced by a test") {
		t.Errorf("disconnected %v", dc)
	}
	gw.next(t)
	waitType(t, evs, "connected", 2)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	all := lines(t, evs)
	sd, last := all[len(all)-2], all[len(all)-1]
	if sd["type"] != "shutting_down" || sd["mode"] != "abort" || sd["in_flight"] != 0.0 {
		t.Errorf("shutting_down %v", sd)
	}
	if last["type"] != "stopped" || last["box"] != "sevslaptop" || last["reason"] != "stopped" {
		t.Errorf("last line %v", last)
	}
	for _, report := range []string{"connected: ", "disconnected (", "stopped: "} {
		if strings.Contains(out.String(), report) {
			t.Errorf("Out holds a report's human line %q as well as its JSON line:\n%s", report, out)
		}
	}
	if !strings.Contains(out.String(), "request 1: qwen2.5:0.5b") {
		t.Errorf("Out lost the lines that are no report:\n%s", out)
	}
}

// TestRunReportsEngineLost: a call that finds the engine gone fails and writes engine_lost once;
// the next call the engine answers writes engine_detected again.
func TestRunReportsEngineLost(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	front := newFrontEngine(t, eng)
	env, _ := newTestEnv(t, "")
	evs := withEvents(&env)
	saveTestConfig(t, env, gw.srv.URL, front.srv.URL, "qwen2.5:0.5b")
	startRun(t, env)
	c := gw.next(t)
	waitType(t, evs, "connected", 1)

	front.down.Store(true)
	for id := uint64(1); id <= 2; id++ {
		if a := c.do(id, "POST", "/v1/chat/completions", chatJSON("qwen2.5:0.5b", "hi", false)); a.last.T != "error" {
			t.Fatalf("chat with the engine down: %+v", a)
		}
	}
	call := waitType(t, evs, "call", 2)
	if call["outcome"] != "failed" || call["error"] != "engine unavailable" || call["status"] != nil {
		t.Errorf("failed call %v", call)
	}
	// callEnded writes call before engine_lost, so wait for engine_lost before checking it or
	// bringing the engine back.
	lost := waitType(t, evs, "engine_lost", 1)
	if lost["engine_url"] != front.srv.URL {
		t.Errorf("engine_lost %v", lost)
	}
	if allLost := ofType(t, evs, "engine_lost"); len(allLost) != 1 {
		t.Errorf("engine_lost lines %v", allLost)
	}

	front.down.Store(false)
	if a := c.do(3, "POST", "/v1/chat/completions", chatJSON("qwen2.5:0.5b", "hi", false)); a.head.Status != 200 {
		t.Fatalf("chat with the engine back: %+v", a)
	}
	back := waitType(t, evs, "engine_detected", 2)
	if e, _ := back["engine"].(map[string]any); e["url"] != front.srv.URL || !sameList(back["models"], "qwen2.5:0.5b") {
		t.Errorf("engine_detected after engine_lost %v", back)
	}
}

// startDrainable runs the agent with a drain channel, as main gives run for SIGTERM.
func startDrainable(t *testing.T, env Env) (drain func(), stop func() error) {
	ch := make(chan struct{})
	env.Drain = ch
	stop = startRun(t, env)
	return func() { close(ch) }, stop
}

// TestDrain: after a drain request, a new call gets 503 and the engine never sees it, the call in
// flight finishes with its whole answer, and run then closes the connection with "ct-agent
// stopped" and returns nil. Without Events, the drain prints its one line.
func TestDrain(t *testing.T) {
	for _, withJSON := range []bool{true, false} {
		t.Run(map[bool]string{true: "events", false: "human"}[withJSON], func(t *testing.T) {
			eng, gw := newStubEngine(t), newFakeGateway(t)
			front := newFrontEngine(t, eng)
			env, out := newTestEnv(t, "")
			evs := &syncBuf{}
			if withJSON {
				evs = withEvents(&env)
			}
			saveTestConfig(t, env, gw.srv.URL, front.srv.URL, "qwen2.5:0.5b")
			drain, stop := startDrainable(t, env)
			c := gw.next(t)

			front.hold.Store(true)
			c.send(proto.Frame{T: "req", ID: 1, Method: "POST", Path: "/v1/chat/completions",
				Body: []byte(chatJSON("qwen2.5:0.5b", "hi", false)), Header: map[string]string{"Content-Type": "application/json"}})
			front.waitHeld(t)
			drain()
			if withJSON {
				if sd := waitType(t, evs, "shutting_down", 1); sd["mode"] != "drain" || sd["in_flight"] != 1.0 {
					t.Errorf("shutting_down %v", sd)
				}
			} else {
				waitOut(t, out, "draining: 1 call in flight finishes first; new calls get 503 meanwhile\n")
			}
			if a := c.do(2, "POST", "/v1/chat/completions", chatJSON("qwen2.5:0.5b", "late", false)); a.head.Status != 503 ||
				!strings.Contains(a.body(), "box is shutting down") {
				t.Fatalf("a call during the drain: %+v %s", a.head, a.body())
			}
			select {
			case <-c.done:
				t.Fatal("the connection closed while a call was in flight")
			case <-time.After(50 * time.Millisecond):
			}
			front.unhold()
			if a := c.collect(1); a.head.Status != 200 || a.last.T != "end" {
				t.Fatalf("the call in flight: %+v", a)
			}
			select {
			case <-c.done:
			case <-time.After(5 * time.Second):
				t.Fatal("the connection stayed open after the drain")
			}
			var ce websocket.CloseError
			if !errors.As(c.ended, &ce) || ce.Code != websocket.StatusNormalClosure || ce.Reason != "ct-agent stopped" {
				t.Errorf("the connection ended with %v", c.ended)
			}
			if withJSON { // run returns by itself: the stop below finds it ended
				waitType(t, evs, "stopped", 1)
			} else {
				waitOut(t, out, "stopped: sevslaptop is offline\n")
			}
			if err := stop(); err != nil {
				t.Fatal(err)
			}
			if !withJSON {
				return
			}
			calls := ofType(t, evs, "call")
			if len(calls) != 2 || calls[0]["outcome"] != "refused" || calls[0]["status"] != 503.0 ||
				calls[1]["outcome"] != "completed" || calls[1]["status"] != 200.0 {
				t.Errorf("call lines %v", calls)
			}
			all := lines(t, evs)
			if last := all[len(all)-1]; last["type"] != "stopped" || last["reason"] != "drained" {
				t.Errorf("last line %v", last)
			}
			if n := len(ofType(t, evs, "shutting_down")); n != 1 {
				t.Errorf("%d shutting_down lines", n)
			}
		})
	}
}

// TestDrainThenStop: a stop during a drain stops the call in flight at once.
func TestDrainThenStop(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	front := newFrontEngine(t, eng)
	env, _ := newTestEnv(t, "")
	evs := withEvents(&env)
	saveTestConfig(t, env, gw.srv.URL, front.srv.URL, "qwen2.5:0.5b")
	drain, stop := startDrainable(t, env)
	c := gw.next(t)
	front.hold.Store(true)
	c.send(proto.Frame{T: "req", ID: 1, Method: "POST", Path: "/v1/chat/completions",
		Body: []byte(chatJSON("qwen2.5:0.5b", "hi", false)), Header: map[string]string{"Content-Type": "application/json"}})
	front.waitHeld(t)
	drain()
	waitType(t, evs, "shutting_down", 1)
	done := make(chan error, 1)
	go func() { done <- stop() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stop waited for the call in flight")
	}
	if call := waitType(t, evs, "call", 1); call["outcome"] != "cancelled" {
		t.Errorf("call %v", call)
	}
	all := lines(t, evs)
	if last := all[len(all)-1]; last["type"] != "stopped" || last["reason"] != "stopped" {
		t.Errorf("last line %v", last)
	}
}

// TestDrainWhileReconnecting: a drain while run waits to connect again ends it at once, since no
// call is in flight.
func TestDrainWhileReconnecting(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	evs := withEvents(&env)
	gw.refuse.Store(1000)
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen2.5:0.5b")
	env.Sleep = func(ctx context.Context, d time.Duration) error { return sleep(ctx, time.Hour) }
	drain, stop := startDrainable(t, env)
	waitType(t, evs, "disconnected", 1)
	drain()
	waitType(t, evs, "stopped", 1) // run returns by itself, at once
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	all := lines(t, evs)
	if sd, last := all[len(all)-2], all[len(all)-1]; sd["type"] != "shutting_down" || sd["mode"] != "drain" || last["reason"] != "drained" {
		t.Errorf("last lines %v %v", sd, last)
	}
}

// confirmFromLine types the code of enroll's confirm line on the page and presses Confirm.
func (g *testGateway) confirmFromLine(t *testing.T, evs *syncBuf, s started) {
	t.Helper()
	answered := g.answered.Load()
	code := str(waitType(t, evs, "confirm", 1)["confirm_code"])
	waitFor(t, "a token poll answered before Confirm", func() bool { return g.answered.Load() > answered })
	if status, b := g.call(t, "POST", "/api/enroll/confirm", map[string]string{"code": s.Code, "confirm_code": code},
		"X-Browser-Secret", s.BrowserSecret); status != 200 {
		t.Fatalf("confirm: %d %s", status, b)
	}
}

// TestEnrollReports: with Events, enroll writes confirm before it waits, then enrolled, and with
// --no-save-token the box token goes in the enrolled line alone, never on Out.
func TestEnrollReports(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	env, out := newTestEnv(t, eng.srv.URL)
	evs := withEvents(&env)
	env.NoSaveToken = true
	s := gw.start(t, "sevslaptop")
	before := time.Now()
	errc := enrollAsync(env, s.Code, gw.srv.URL, "qwen2.5:0.5b")
	gw.confirmFromLine(t, evs, s)
	if err := wait(t, errc); err != nil {
		t.Fatalf("enroll: %v\n%s", err, out)
	}
	if got := types(t, evs); !slices.Equal(got, []string{"confirm", "enrolled"}) {
		t.Fatalf("lines %q", got)
	}
	cf := ofType(t, evs, "confirm")[0]
	exp, err := time.Parse(event.TimeFormat, str(cf["expires_at"]))
	if err != nil || exp.Before(before.Add(enrollWait-time.Minute)) || exp.After(time.Now().Add(enrollWait)) {
		t.Errorf("expires_at %v %v", cf["expires_at"], err)
	}
	en := ofType(t, evs, "enrolled")[0]
	token := str(en["box_token"])
	if en["box"] != "sevslaptop" || en["server"] != gw.srv.URL || en["config"] != env.ConfigPath ||
		!strings.HasPrefix(str(en["api"]), gw.srv.URL+"/v1") || !strings.HasPrefix(token, "ctt_") {
		t.Errorf("enrolled %v", en)
	}
	if strings.Contains(out.String(), token) || strings.Contains(out.String(), "Confirmation code") {
		t.Errorf("Out holds a report's human lines:\n%s", out)
	}
	if !strings.Contains(out.String(), "Sharing qwen2.5:0.5b") {
		t.Errorf("Out lost the lines that are no report:\n%s", out)
	}
	if cfg := loadTestConfig(t, env); cfg.Token != "" || !cfg.TokenFromSupervisor {
		t.Errorf("saved %+v", cfg)
	}
}

// TestConfigureReports: with Events, configure writes one configured line.
func TestConfigureReports(t *testing.T) {
	eng := newStubEngine(t)
	env, out := newTestEnv(t, eng.srv.URL)
	evs := withEvents(&env)
	saveTestConfig(t, env, "https://communitytokens.org", eng.srv.URL, "qwen4:35b-a3b")
	if err := Configure(t.Context(), env, "qwen2.5:0.5b"); err != nil {
		t.Fatal(err)
	}
	l := lines(t, evs)
	if len(l) != 1 || l[0]["type"] != "configured" || l[0]["box"] != "sevslaptop" || l[0]["config"] != env.ConfigPath {
		t.Errorf("lines %v", l)
	}
	if strings.Contains(out.String(), "Updated ") {
		t.Errorf("Out holds configured's human lines:\n%s", out)
	}
}

// newStallEngine answers nothing: each request waits for its client to go, and held hears of it.
func newStallEngine(t *testing.T) (url string, held <-chan struct{}) {
	ch := make(chan struct{}, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // a handler that reads no body would not see its client go
		select {
		case ch <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return srv.URL, ch
}

// stalled points env at an engine that answers nothing, and gives a context that a stop ends
// once the command is reading that engine.
func stalled(t *testing.T, env *Env) context.Context {
	url, held := newStallEngine(t)
	env.EngineURL = url
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		select {
		case <-held:
			stop()
		case <-ctx.Done():
		}
	}()
	return ctx
}

// TestStopDuringPrepare: a drain or a stop while run reads the engine, at start or for a new
// enrollment after the gateway refused the token, ends run as a stop does anywhere else:
// shutting_down and stopped last, and Run returns nil. It is no engine_unavailable error.
func TestStopDuringPrepare(t *testing.T) {
	for _, at := range []string{"start", "reload"} {
		for _, mode := range []string{event.ModeDrain, event.ModeAbort} {
			t.Run(at+"/"+mode, func(t *testing.T) {
				eng, gw := newStubEngine(t), newFakeGateway(t)
				stall, held := newStallEngine(t)
				env, _ := newTestEnv(t, "")
				evs := withEvents(&env)
				env.Sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
				first := eng.srv.URL
				if at == "start" {
					first = stall
				}
				saveTestConfig(t, env, gw.srv.URL, first, "qwen2.5:0.5b")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				drain := make(chan struct{})
				env.Drain = drain
				errc := make(chan error, 1)
				go func() { errc <- Run(ctx, env) }()
				if at == "reload" { // enrolled again at another engine address while run is open
					c1 := gw.next(t)
					cfg := loadTestConfig(t, env)
					cfg.Token, cfg.EngineBaseURL = "ctt_new", stall
					if err := SaveConfig(env.ConfigPath, cfg); err != nil {
						t.Fatal(err)
					}
					gw.revoked.Store("Bearer ctt_test", true)
					_ = c1.ws.CloseNow()
				}
				select {
				case <-held:
				case <-time.After(5 * time.Second):
					t.Fatal("run did not read the engine")
				}
				if mode == event.ModeDrain {
					close(drain)
				} else {
					cancel()
				}
				select {
				case err := <-errc:
					if err != nil {
						t.Fatalf("Run: %v (code %s)", err, event.Code(err))
					}
				case <-time.After(5 * time.Second):
					t.Fatal("Run did not return")
				}
				want := map[string]string{event.ModeDrain: event.ReasonDrained, event.ModeAbort: event.ReasonStopped}[mode]
				all := lines(t, evs)
				if sd, last := all[len(all)-2], all[len(all)-1]; sd["type"] != "shutting_down" || sd["mode"] != mode ||
					last["type"] != "stopped" || last["reason"] != want {
					t.Errorf("last lines %v %v", sd, last)
				}
			})
		}
	}
}

// TestErrorCodes: each failure a supervisor tells apart carries its code.
func TestErrorCodes(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, eng.srv.URL)
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen2.5:0.5b")
	nowhere := httptest.NewServer(http.NotFoundHandler())
	nowhere.Close()

	gwEnroll := newTestGateway(t)
	cases := []struct {
		name string
		code string
		do   func(env Env) error
	}{
		{"no configuration", event.CodeNotEnrolled, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "none.json")
			return Run(t.Context(), env)
		}},
		{"configuration lacks a server", event.CodeConfigInvalid, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "bad.json")
			if err := SaveConfig(env.ConfigPath, Config{}); err != nil {
				t.Fatal(err)
			}
			return Run(t.Context(), env)
		}},
		{"engine off loopback", event.CodeEngineAddress, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "c.json")
			if err := SaveConfig(env.ConfigPath, Config{Server: gw.srv.URL, Box: "sevslaptop", Token: "ctt_test",
				Models: []string{"m"}, EngineBaseURL: "http://192.0.2.1:11434"}); err != nil {
				t.Fatal(err)
			}
			return Run(t.Context(), env)
		}},
		{"engine down at run", event.CodeEngineUnavailable, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "c.json")
			saveTestConfig(t, env, gw.srv.URL, nowhere.URL, "qwen2.5:0.5b")
			return Run(t.Context(), env)
		}},
		{"unknown model at configure", event.CodeModelUnavailable, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "c.json")
			saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen2.5:0.5b")
			return Configure(t.Context(), env, "gone:1b")
		}},
		{"malformed enrollment code", event.CodeUsage, func(env Env) error {
			return Enroll(t.Context(), env, "bad code", gwEnroll.srv.URL, "qwen2.5:0.5b")
		}},
		{"unknown model at enroll", event.CodeModelUnavailable, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "c.json")
			return Enroll(t.Context(), env, "ABCD", gwEnroll.srv.URL, "nope")
		}},
		{"gateway unreachable", event.CodeGatewayUnreachable, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "c.json")
			return Enroll(t.Context(), env, "ABCD", nowhere.URL, "qwen2.5:0.5b")
		}},
		{"unknown enrollment code", event.CodeGatewayRefused, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "c.json")
			return Enroll(t.Context(), env, "ABCD", gwEnroll.srv.URL, "qwen2.5:0.5b")
		}},
		{"configure without enrollment", event.CodeNotEnrolled, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "none.json")
			return Configure(t.Context(), env, "qwen2.5:0.5b")
		}},
		{"enroll stopped while it reads the engine", event.CodeStopped, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "c.json")
			return Enroll(stalled(t, &env), env, "ABCD", gwEnroll.srv.URL, "qwen2.5:0.5b")
		}},
		{"configure stopped while it reads the engine", event.CodeStopped, func(env Env) error {
			return Configure(stalled(t, &env), env, "qwen2.5:0.5b")
		}},
		{"enroll stopped while it reaches the gateway", event.CodeStopped, func(env Env) error {
			env.ConfigPath = filepath.Join(t.TempDir(), "c.json")
			engineURL := env.EngineURL
			ctx := stalled(t, &env) // the stalled server stands in for the gateway here
			server := env.EngineURL
			env.EngineURL = engineURL
			return Enroll(ctx, env, "ABCD", server, "qwen2.5:0.5b")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.do(env)
			if got := event.Code(err); got != c.code {
				t.Errorf("%v: code %q, want %q", err, got, c.code)
			}
		})
	}

	// Another run serving another box from the configuration.
	startRun(t, env)
	gw.next(t)
	other := loadTestConfig(t, env)
	other.Box = "studio"
	if err := SaveConfig(env.ConfigPath, other); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), env); event.Code(err) != event.CodeLocked {
		t.Errorf("locked: %v, code %q", err, event.Code(err))
	}
}
