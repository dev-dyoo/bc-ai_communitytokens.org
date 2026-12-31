package gateway

import (
	"bytes"
	"database/sql" //nolint:depguard // rows and exec reach the database through a connection of their own, as a second process does
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// gwEnv runs the whole gateway: the public handler on srv (apex routes, /agent/connect and box
// hosts) and the internal handler on its own server.
type gwEnv struct {
	*env
	gw       *Gateway
	internal *httptest.Server
	dbPath   string
	// confirmCodes holds the confirmation code each redeem returned, by enrollment code, so
	// confirm can type it as the producer does.
	confirmCodes map[string]string
}

// newGatewayEnv starts a gateway on a fresh database. tune runs before the servers start, so it
// may change the gateway and its hub (g.hub) without racing a request.
func newGatewayEnv(t *testing.T, fc *fakeClock, tune ...func(*Gateway)) *gwEnv {
	t.Helper()
	st, dbPath := openStore(t)
	now := time.Now
	if fc != nil {
		now = fc.Now
	}
	h := NewHub(t.Context(), st, now)
	if fc != nil {
		h.After = fc.After
	}
	p := NewProxy(h)
	g := NewGateway(h, p)
	g.random = func() float64 { return 0.5 }                                    // the best score first, and equal ones by name
	g.disk.read = func() (int64, int64, error) { return 1 << 40, 1 << 40, nil } // whatever the disk under the tests has
	for _, f := range tune {
		f(g)
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	internal := httptest.NewServer(g.Internal())
	t.Cleanup(internal.Close)
	t.Cleanup(h.Close) // runs first
	return &gwEnv{env: &env{t: t, st: st, hub: h, proxy: p, srv: srv, clock: fc}, gw: g, internal: internal, dbPath: dbPath,
		confirmCodes: map[string]string{}}
}

type apiResp struct {
	status int
	body   []byte
	hdr    http.Header
}

func (r apiResp) want(t *testing.T, status int) apiResp {
	t.Helper()
	if r.status != status {
		t.Fatalf("got %d %s, want %d", r.status, r.body, status)
	}
	return r
}

func (r apiResp) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("decoding %s: %v", r.body, err)
	}
}

// wantError checks the status and that the error message contains msg.
func (r apiResp) wantError(t *testing.T, status int, msg string) {
	t.Helper()
	if r.status != status {
		t.Fatalf("got %d %s, want %d %q", r.status, r.body, status, msg)
	}
	if got := errMessage(t, string(r.body)); !strings.Contains(got, msg) {
		t.Fatalf("message %q does not name %q", got, msg)
	}
}

// do sends one request to the public server; hdr is name, value pairs. A body goes as JSON, with
// Content-Type application/json as the page and the agent send it; hdr may replace it.
func (e *gwEnv) do(method, path string, body any, hdr ...string) apiResp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.srv.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	return doReq(e.t, req)
}

func doReq(t *testing.T, req *http.Request) apiResp {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return apiResp{resp.StatusCode, b, resp.Header}
}

// serve calls the public handler in process, with Host and RemoteAddr under the test's control.
func (e *gwEnv) serve(r *http.Request) apiResp {
	rec := httptest.NewRecorder()
	e.gw.ServeHTTP(rec, r)
	return apiResp{rec.Code, rec.Body.Bytes(), rec.Header()}
}

// admin runs one admin command against the env's store, as the CLI does over SSH, on the hub's
// clock.
func (e *gwEnv) admin(args ...string) (string, error) {
	var out bytes.Buffer
	err := runAdmin(e.t.Context(), e.st, args, &out, e.hub.now)
	return out.String(), err
}

func (e *gwEnv) mustAdmin(args ...string) string {
	e.t.Helper()
	out, err := e.admin(args...)
	if err != nil {
		e.t.Fatalf("admin %v: %v", args, err)
	}
	return out
}

func (e *gwEnv) insertUsage(box, keyID string, status int, prompt, completion *int) {
	e.t.Helper()
	u := store.Usage{ID: newID(), TS: e.hub.now(), Box: box, KeyID: keyID, Model: "qwen4:35b-a3b", Status: status,
		PromptTokens: prompt, CompletionTokens: completion, DurationMS: 900, Test: strings.HasPrefix(box, "test-")}
	if err := e.st.InsertUsage(e.t.Context(), u); err != nil {
		e.t.Fatal(err)
	}
}

func intp(n int) *int { return &n }

var keyRE = regexp.MustCompile(`^ctk_[a-z2-7]{32}$`)

type keyResp struct {
	Key   string `json:"key"`
	KeyID string `json:"key_id"`
	Label string `json:"label"`
}

func TestKeyIssueLimits(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	const addr = "203.0.113.5"
	// Caddy appends the client's address last; the first entry is whatever the client sent.
	xff := func(a string) []string { return []string{"X-Forwarded-For", "10.0.0.1, " + a} }

	e.do("POST", "/api/keys", map[string]any{"label": "phone"}, xff(addr)...).wantError(t, 400, "accept")
	e.do("POST", "/api/keys", map[string]any{"accept": false}, xff(addr)...).wantError(t, 400, "accept")
	e.do("POST", "/api/keys", "not an object", xff(addr)...).want(t, 400)

	for i := 0; i < 5; i++ {
		var k keyResp
		e.do("POST", "/api/keys", map[string]any{"accept": true, "label": "phone"}, xff(addr)...).want(t, 200).decode(t, &k)
		if !keyRE.MatchString(k.Key) || k.KeyID == "" || k.Label != k.Key[4:10] {
			t.Fatalf("key %+v", k)
		}
		got, err := e.st.GetKey(t.Context(), k.KeyID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Hash != hashSecret(k.Key) || got.Label != k.Key[4:10] || got.Note != "phone" || got.IP != addr ||
			got.OwnerBox != "" || got.Disabled {
			t.Fatalf("stored %+v", got)
		}
	}
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff(addr)...).wantError(t, 429, "5 keys an hour")
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff("198.51.100.7")...).want(t, 200)
	fc.Advance(time.Hour)
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff(addr)...).want(t, 200)

	e.mustAdmin("pause-keys", "on")
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff("192.0.2.44")...).wantError(t, 503, "paused")
	e.mustAdmin("pause-keys", "off")
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff("192.0.2.44")...).want(t, 200)

	// The meetup shares one venue address: key-rate raises the limit live, with no restart.
	const venue = "198.51.100.200"
	for i := 0; i < 5; i++ {
		e.do("POST", "/api/keys", map[string]any{"accept": true}, xff(venue)...).want(t, 200)
	}
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff(venue)...).wantError(t, 429, "5 keys an hour")
	if out := e.mustAdmin("key-rate", "8"); !strings.Contains(out, "8") {
		t.Fatalf("key-rate output %q", out)
	}
	for i := 0; i < 3; i++ {
		e.do("POST", "/api/keys", map[string]any{"accept": true}, xff(venue)...).want(t, 200)
	}
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff(venue)...).wantError(t, 429, "8 keys an hour")
	for _, bad := range []string{"0", "-1", "lots", ""} {
		if _, err := e.admin("key-rate", bad); err == nil {
			t.Errorf("key-rate %q accepted", bad)
		}
	}
	if v, _ := e.st.Setting(t.Context(), "key_rate"); v != "8" {
		t.Fatalf("a refused key-rate changed the setting to %q", v)
	}

	// A key works on a box straight away: it passes the key check and finds the box offline.
	var k keyResp
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff("192.0.2.45")...).want(t, 200).decode(t, &k)
	e.addBox("test-keys", "tok")
	expectError(t, e.post("test-keys", k.Key, chatBody("m1", "q", true)), 503, "box offline")
}

// TestKeyRefusalSaysWhenToRetry: when the per-address hourly key limit refuses a request, the 429
// carries Retry-After in seconds and retry_at in RFC3339 UTC computed from the oldest key in the
// current 1-hour window, alongside the existing error message.
func TestKeyRefusalSaysWhenToRetry(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	fc := clockAt(t0)
	e := newGatewayEnv(t, fc)
	const addr = "203.0.113.99"
	xff := []string{"X-Forwarded-For", addr}

	// Keys at minutes 0, 10, 20, 30, 40.
	for i := 0; i < 5; i++ {
		if i > 0 {
			fc.Advance(10 * time.Minute)
		}
		e.do("POST", "/api/keys", map[string]any{"accept": true}, xff...).want(t, 200)
	}

	// At minute 50, the oldest key (minute 0) leaves the 1-hour window at minute 60 (600 s away).
	fc.Advance(10 * time.Minute)
	r := e.do("POST", "/api/keys", map[string]any{"accept": true}, xff...)
	r.wantError(t, http.StatusTooManyRequests, "5 keys an hour")
	if got := r.hdr.Get("Retry-After"); got != "600" {
		t.Errorf("Retry-After = %q, want %q", got, "600")
	}
	var body struct {
		RetryAt string `json:"retry_at"`
	}
	r.decode(t, &body)
	wantRetryAt := t0.Add(time.Hour).Format(time.RFC3339)
	if body.RetryAt != wantRetryAt {
		t.Errorf("retry_at = %q, want %q", body.RetryAt, wantRetryAt)
	}

	// One millisecond before minute 60, Retry-After rounds up to the 1-second minimum.
	fc.set(t0.Add(time.Hour - time.Millisecond))
	r2 := e.do("POST", "/api/keys", map[string]any{"accept": true}, xff...)
	r2.wantError(t, http.StatusTooManyRequests, "5 keys an hour")
	if got := r2.hdr.Get("Retry-After"); got != "1" {
		t.Errorf("Retry-After near boundary = %q, want %q", got, "1")
	}
	r2.decode(t, &body)
	if body.RetryAt != wantRetryAt {
		t.Errorf("retry_at near boundary = %q, want %q", body.RetryAt, wantRetryAt)
	}

	// At minute 60, the oldest key has aged out and a new key succeeds.
	fc.set(t0.Add(time.Hour))
	e.do("POST", "/api/keys", map[string]any{"accept": true}, xff...).want(t, 200)
}

// TestClientIP: the last X-Forwarded-For entry counts, and only on requests from loopback, which is
// Caddy (ruling 8 as corrected).
func TestClientIP(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ remote, xff, want string }{
		{"127.0.0.1:5555", "203.0.113.5", "203.0.113.5"},
		{"127.0.0.1:5555", "198.18.0.1, 203.0.113.5", "203.0.113.5"},
		{"127.0.0.1:5555", "198.18.0.1,203.0.113.9 ", "203.0.113.9"},
		{"127.0.0.1:5555", "", "127.0.0.1"},
		{"127.0.0.1:5555", "not an address", "127.0.0.1"},
		{"127.0.0.1:5555", "203.0.113.5, not an address", "127.0.0.1"},
		{"[::1]:5555", "198.18.0.1, 2001:db8::1", "2001:db8::1"},
		{"198.51.100.7:4444", "203.0.113.5", "198.51.100.7"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/api/keys", nil)
		r.RemoteAddr = tc.remote
		if tc.xff != "" {
			r.Header.Set("X-Forwarded-For", tc.xff)
		}
		if got := new(Gateway).clientIP(r); got != tc.want {
			t.Errorf("%s with %q: got %q want %q", tc.remote, tc.xff, got, tc.want)
		}
	}

	// From a non-loopback address a forged X-Forwarded-For does not reset the limit.
	e := newGatewayEnv(t, nil)
	for i := 0; i < 6; i++ {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/api/keys", strings.NewReader(`{"accept":true}`))
		r.Header.Set("Content-Type", "application/json")
		r.Host = "communitytokens.org"
		r.RemoteAddr = "198.51.100.7:4444"
		r.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('0'+i)))
		resp := e.serve(r)
		if want := map[bool]int{true: 200, false: 429}[i < 5]; resp.status != want {
			t.Fatalf("key %d: %d %s", i+1, resp.status, resp.body)
		}
	}
}

// rows counts a table's rows through a connection of its own.
func (e *gwEnv) rows(table string) int {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRowContext(e.t.Context(), `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// textOf is a query's one text column, a line for each row.
func (e *gwEnv) textOf(query string) string {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(e.t.Context(), query)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out strings.Builder
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		out.WriteString(s + "\n")
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out.String()
}

// dump is every row of every table, read through a connection of its own.
func (e *gwEnv) dump() string {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	read := func(query string) [][]any {
		rows, err := db.QueryContext(e.t.Context(), query)
		if err != nil {
			e.t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		cols, err := rows.Columns()
		if err != nil {
			e.t.Fatal(err)
		}
		var out [][]any
		for rows.Next() {
			vals, to := make([]any, len(cols)), make([]any, len(cols))
			for i := range vals {
				to[i] = &vals[i]
			}
			if err := rows.Scan(to...); err != nil {
				e.t.Fatal(err)
			}
			out = append(out, vals)
		}
		if err := rows.Err(); err != nil {
			e.t.Fatal(err)
		}
		return out
	}
	var b strings.Builder
	for _, table := range read(`SELECT name FROM sqlite_master WHERE type='table' ORDER BY name`) {
		name := fmt.Sprint(table[0])
		fmt.Fprintf(&b, "%s: %v\n", name, read(`SELECT * FROM "`+name+`"`))
	}
	return b.String()
}

// exec runs one statement through a connection of its own, to set up a state no route reaches.
func (e *gwEnv) exec(query string, args ...any) {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(e.t.Context(), query, args...); err != nil {
		e.t.Fatal(err)
	}
}

// TestPostsNeedJSON: every state-changing apex POST takes only Content-Type application/json. A
// page on another site can send a text/plain, form or multipart body without asking the browser
// first, so without this a visitor's browser could be made to get a key the visitor never ticked
// for; a JSON body needs the CORS preflight, which the apex never grants.
func TestPostsNeedJSON(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	bodies := map[string]string{
		"/api/keys":           `{"accept":true,"label":"x"}`,
		"/api/enroll/start":   `{"invite":"` + e.invite() + `","box":"sevslaptop"}`,
		"/api/enroll/redeem":  `{"code":"x","card":{"Hostname":"h","Models":[{"Name":"m"}]}}`,
		"/api/enroll/confirm": `{"code":"x","confirm_code":"ABC123"}`,
	}
	post := func(path, body, ct string) apiResp {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "POST", e.srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		return doReq(t, req)
	}
	for path, body := range bodies {
		for _, ct := range []string{"", "text/plain", "text/plain;charset=UTF-8", "application/x-www-form-urlencoded",
			"multipart/form-data; boundary=x", "text/json", "application/jsonp", "application/json-patch+json", ";;"} {
			post(path, body, ct).wantError(t, 415, "Content-Type must be application/json")
		}
	}
	for _, table := range []string{"keys", "enrollments"} {
		if n := e.rows(table); n != 0 {
			t.Fatalf("%d rows in %s after refused posts", n, table)
		}
	}
	for _, ct := range []string{"application/json", "application/json; charset=utf-8", "Application/JSON"} {
		post("/api/keys", bodies["/api/keys"], ct).want(t, 200)
	}
	if n := e.rows("keys"); n != 3 {
		t.Fatalf("%d keys, want 3", n)
	}
}

// TestClientAddrBehindCaddy: behind Caddy a client can put any address first in X-Forwarded-For;
// Caddy appends the address it saw last. A forged first entry neither evades the per-address
// limit nor spends another address's keys.
func TestClientAddrBehindCaddy(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	const client = "203.0.113.77"
	for i := 0; i < 6; i++ {
		forged := "198.18.0." + string(rune('1'+i)) // a new forged first entry every time
		r := e.do("POST", "/api/keys", map[string]any{"accept": true}, "X-Forwarded-For", forged+", "+client)
		if i < 5 {
			var k keyResp
			r.want(t, 200).decode(t, &k)
			if got, _ := e.st.GetKey(t.Context(), k.KeyID); got.IP != client {
				t.Fatalf("key stored under %q, want %q", got.IP, client)
			}
		} else {
			r.wantError(t, 429, "keys an hour")
		}
	}
	// The forged address's own quota is untouched.
	e.do("POST", "/api/keys", map[string]any{"accept": true}, "X-Forwarded-For", "198.18.0.1").want(t, 200)
}

func testCard(host string) proto.Card {
	return proto.Card{Hostname: host,
		Hardware: proto.Hardware{Chip: "Apple M4 Max", MemoryGB: 48, GPU: "Apple M4 Max", GPUCores: 40, OS: "macOS 26.1", Arch: "arm64"},
		Engine:   proto.EngineInfo{Name: "ollama", Version: "0.40.21", BaseURL: "http://127.0.0.1:11434"},
		Models: []proto.Model{{Name: "qwen4:35b-a3b", Parameters: "56.8B", Quantization: "nvfp4", ContextLength: 1048576,
			ContextLabel: "model maximum", ThinkOff: json.RawMessage(`{"think":false}`)}},
		AgentVersion: "0.1.0"}
}

type cardJSON struct {
	Name        string     `json:"name"`
	Address     string     `json:"address"`
	APIBase     string     `json:"api_base"`
	DisplayName string     `json:"display_name"`
	Status      string     `json:"status"`
	EnrolledAt  time.Time  `json:"enrolled_at"`
	LastSeen    *time.Time `json:"last_seen"`
	HoursOnline float64    `json:"hours_online"`
	Queue       int        `json:"queue"`
	InFlight    int        `json:"in_flight"`
	Hardware    struct {
		Chip     string `json:"chip"`
		MemoryGB int    `json:"memory_gb"`
		GPUCores int    `json:"gpu_cores"`
		OS       string `json:"os"`
	} `json:"hardware"`
	Engine struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"engine"`
	Models []struct {
		Name          string `json:"name"`
		Parameters    string `json:"parameters"`
		Quantization  string `json:"quantization"`
		ContextLength int    `json:"context_length"`
		ContextLabel  string `json:"context_label"`
	} `json:"models"`
	Usage struct {
		Requests         int   `json:"requests_served"`
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		Tokens           int64 `json:"tokens_served"`
	} `json:"usage"`
	Test bool `json:"test"`
}

func TestCardsHideTestBoxes(t *testing.T) {
	t.Parallel()
	// The clock reads second 26 with a fraction that starts with 1, so last_seen holds "26.1": the
	// leak checks below must look for the OS version and still pass on a timestamp like it.
	fc := newFakeClock()
	fc.set(time.Date(2026, 12, 18, 21, 42, 26, 148057000, time.UTC))
	e := newGatewayEnv(t, fc)
	card := testCard("sevs-mbp")
	sev := e.enroll("sevslaptop", card, "Sev's laptop")
	e.enroll("test-e2e", testCard("ci-runner"), "")
	e.enroll("aaa-offline", testCard("other-host"), "")
	e.enroll("bad-box", testCard("bad-host"), "")
	e.mustAdmin("disable-box", "bad-box")
	e.connectCard("sevslaptop", sev.token, true, &card)

	e.insertUsage("sevslaptop", "k1", 200, intp(10), intp(20))
	e.insertUsage("sevslaptop", "k1", 200, intp(5), nil)
	e.insertUsage("sevslaptop", "k1", 429, nil, nil)
	e.insertUsage("sevslaptop", "k1", 503, nil, nil)
	e.insertUsage("test-e2e", "k1", 200, intp(1), intp(2))

	r := e.do("GET", "/api/boxes", nil).want(t, 200)
	var cards []cardJSON
	r.decode(t, &cards)
	if len(cards) != 2 || cards[0].Name != "sevslaptop" || cards[1].Name != "aaa-offline" {
		t.Fatalf("cards (online first, no test or disabled boxes): %s", r.body)
	}
	c := cards[0]
	if c.Status != "online" || c.Address != "https://sevslaptop.communitytokens.org" ||
		c.APIBase != "https://sevslaptop.communitytokens.org/v1" || c.DisplayName != "Sev's laptop" || c.LastSeen == nil {
		t.Fatalf("box block %+v", c)
	}
	if c.Hardware.Chip != "Apple M4 Max" || c.Hardware.MemoryGB != 48 || c.Hardware.GPUCores != 40 || c.Hardware.OS != "macOS" ||
		c.Engine.Name != "ollama" || c.Engine.Version != "" {
		t.Fatalf("detected blocks %+v", c)
	}
	if len(c.Models) != 1 || c.Models[0].Name != "qwen4:35b-a3b" || c.Models[0].Parameters != "56.8B" ||
		c.Models[0].Quantization != "nvfp4" || c.Models[0].ContextLength != 1048576 || c.Models[0].ContextLabel != "model maximum" {
		t.Fatalf("models %+v", c.Models)
	}
	// Ruling 4: only 2xx rows count as served.
	if c.Usage.Requests != 2 || c.Usage.PromptTokens != 15 || c.Usage.CompletionTokens != 20 || c.Usage.Tokens != 35 {
		t.Fatalf("usage %+v", c.Usage)
	}
	if cards[1].Status != "offline" || cards[1].LastSeen != nil {
		t.Fatalf("never connected %+v", cards[1])
	}
	// The public card leaves out the hostname (a machine id input), exact OS/engine/agent
	// versions, the engine URL and secrets.
	for _, leak := range []string{"sevs-mbp", "hostname", "127.0.0.1", "think_off", "machine", "owner",
		"macOS 26.1", "0.40.21", "agent_version", "0.1.0",
		sev.token, sev.ownerKey, hashSecret(sev.token)} {
		if bytes.Contains(r.body, []byte(leak)) {
			t.Errorf("cards carry %q: %s", leak, r.body)
		}
	}
	// The OS patch version as a number of its own; a timestamp's seconds ("...:26.148057Z") are no leak.
	osPatch := regexp.MustCompile(`(^|[^0-9:])26\.1($|[^0-9])`)
	if !osPatch.MatchString(`"os":"26.1"`) || osPatch.MatchString(`"last_seen":"2026-12-18T21:42:26.148057Z"`) {
		t.Fatal("the OS version check matches a timestamp or misses a version")
	}
	if loc := osPatch.FindIndex(r.body); loc != nil {
		t.Errorf("cards carry the OS version 26.1 at byte %d: %s", loc[0], r.body)
	}

	r = e.do("GET", "/api/boxes?include_test=1", nil).want(t, 200)
	cards = nil
	r.decode(t, &cards)
	if len(cards) != 3 {
		t.Fatalf("with test boxes: %s", r.body)
	}
	var tc cardJSON
	e.do("GET", "/api/boxes/test-e2e", nil).want(t, 200).decode(t, &tc)
	if tc.Name != "test-e2e" || !tc.Test || tc.Status != "offline" || tc.Usage.Requests != 1 {
		t.Fatalf("test box by name %+v", tc)
	}
	singleResp := e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 200)
	singleResp.decode(t, &tc)
	if tc.Name != "sevslaptop" || tc.Test || tc.Status != "online" || tc.Hardware.OS != "macOS" || tc.Engine.Version != "" {
		t.Fatalf("by name %+v", tc)
	}
	for _, leak := range []string{"macOS 26.1", "0.40.21", "agent_version", "0.1.0"} {
		if bytes.Contains(singleResp.body, []byte(leak)) {
			t.Errorf("single card carries %q: %s", leak, singleResp.body)
		}
	}
	e.do("GET", "/api/boxes/nobody", nil).wantError(t, 404, "unknown box")
	e.do("GET", "/api/boxes/bad-box", nil).wantError(t, 404, "unknown box")
}

// TestCardEnrolledAt: every card says when its box joined, in the list and by name: a founding box's,
// as its row on the leaderboard has it, a test box's, and one's that joined after the Genesis
// deadline. A box that enrolls again keeps the time it first joined. A name enrolled anew after a
// release is a new box, with a time of its own.
func TestCardEnrolledAt(t *testing.T) {
	t.Parallel()
	fc := clockAt(beforeDeadline)
	e := newGatewayEnv(t, fc, quietHub)
	e.seedBox("founder", "Founder", beforeDeadline, "genesis-member")
	fc.set(afterDeadline)
	first := e.enroll("newcomer", testCard("new-host"), "Newcomer")
	e.enroll("test-late", testCard("test-host"), "")

	check := func(when string, want map[string]time.Time) {
		t.Helper()
		var list []cardJSON
		e.do("GET", "/api/boxes?include_test=1", nil).want(t, 200).decode(t, &list)
		if len(list) != len(want) {
			t.Fatalf("%s: %d cards, want %d", when, len(list), len(want))
		}
		for _, c := range list {
			var one cardJSON
			e.do("GET", "/api/boxes/"+c.Name, nil).want(t, 200).decode(t, &one)
			if w := want[c.Name]; !c.EnrolledAt.Equal(w) || !one.EnrolledAt.Equal(w) {
				t.Errorf("%s: %s joined at %v in the list and %v by name, want %v", when, c.Name, c.EnrolledAt, one.EnrolledAt, w)
			}
		}
	}
	want := map[string]time.Time{"founder": beforeDeadline, "newcomer": afterDeadline, "test-late": afterDeadline}
	check("after joining", want)

	const at = `"enrolled_at":"2026-12-11T20:00:00Z"`
	for _, path := range []string{"/api/boxes/founder", "/api/leaderboard"} {
		if r := e.do("GET", path, nil).want(t, 200); !strings.Contains(string(r.body), at) {
			t.Errorf("%s does not hold %s: %s", path, at, r.body)
		}
	}

	fc.Advance(10 * 24 * time.Hour)
	e.enrollWith("newcomer", testCard("new-host"), "", proof{boxToken: first.token})
	check("after enrolling again", want)

	e.mustAdmin("release-name", "newcomer")
	e.enroll("newcomer", testCard("other-host"), "")
	want["newcomer"] = afterDeadline.Add(10 * 24 * time.Hour)
	check("after a release", want)
}

func TestOSFamilyRedaction(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"":                   "",
		"macOS 26.5.2":       "macOS",
		"Darwin 25.0":        "macOS",
		"Ubuntu 24.04.5 LTS": "Linux",
		"Arch Linux":         "Linux",
		"Windows 11 Pro":     "Windows",
	}
	for in, want := range cases {
		if got := osFamily(in); got != want {
			t.Errorf("osFamily(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCardHoursAndLastSeen(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, func(g *Gateway) { g.hub.PingEvery = 0 })
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "")
	t0 := fc.Now()
	a := e.connectCard("sevslaptop", en.token, true, &card)
	fc.Advance(90 * time.Minute)
	var c cardJSON
	e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 200).decode(t, &c)
	if c.Status != "online" || c.HoursOnline != 1.5 || c.LastSeen == nil || !c.LastSeen.Equal(t0) {
		t.Fatalf("online card %+v", c)
	}
	_ = a.ws.CloseNow()
	waitFor(t, "offline", func() bool { return !e.hub.Online("sevslaptop") })
	waitFor(t, "disconnect recorded", func() bool {
		cs, _ := e.st.ListConnections(t.Context(), "sevslaptop")
		return len(cs) == 1 && cs[0].DisconnectedAt != nil
	})
	fc.Advance(time.Hour)
	c = cardJSON{}
	e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 200).decode(t, &c)
	if c.Status != "offline" || c.HoursOnline != 1.5 || c.LastSeen == nil || !c.LastSeen.Equal(t0.Add(90*time.Minute)) {
		t.Fatalf("offline card %+v", c)
	}
}

type ledgerJSON struct {
	Rows []map[string]any `json:"rows"`
	// Totals: requests and tokens served, 2xx rows only.
	Totals struct {
		All   totalsJSON   `json:"all"`
		Boxes []totalsJSON `json:"boxes"`
	} `json:"totals"`
}

type totalsJSON struct {
	Box              string `json:"box"`
	Requests         int    `json:"requests_served"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	Tokens           int64  `json:"tokens_served"`
}

func TestLedgerTotalsExcludeTest(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	e.addKey("k1", "ctk_abcdefsecret", "", false)
	if err := e.st.InsertKey(e.t.Context(), store.Key{ID: "k2", Label: "qrstuv", Hash: "h2", CreatedAt: fc.Now()}); err != nil {
		t.Fatal(err)
	}
	k1, _ := e.st.GetKey(t.Context(), "k1")
	ttft := 300
	u := store.Usage{ID: "u1", TS: fc.Now(), Box: "sevslaptop", KeyID: "k2", Model: "qwen4:35b-a3b",
		PromptTokens: intp(10), CompletionTokens: intp(20), TTFTMS: &ttft, DurationMS: 1500, Status: 200}
	if err := e.st.InsertUsage(e.t.Context(), u); err != nil {
		t.Fatal(err)
	}
	fc.Advance(time.Second)
	e.insertUsage("sevslaptop", "k1", 200, nil, nil) // the engine reported no usage
	fc.Advance(time.Second)
	e.insertUsage("sevslaptop", "k1", 429, nil, nil)
	fc.Advance(time.Second)
	e.insertUsage("sevslaptop", "k1", 503, nil, nil)
	fc.Advance(time.Second)
	e.insertUsage("other", "k2", 200, intp(3), intp(4))
	fc.Advance(time.Second)
	e.insertUsage("test-e2e", "k2", 200, intp(100), intp(200))

	var l ledgerJSON
	r := e.do("GET", "/api/ledger", nil).want(t, 200)
	r.decode(t, &l)
	if len(l.Rows) != 5 {
		t.Fatalf("rows without test boxes: %s", r.body)
	}
	if l.Rows[0]["box"] != "other" || l.Rows[4]["box"] != "sevslaptop" {
		t.Fatalf("not newest first: %s", r.body)
	}
	first := l.Rows[4]
	if first["key"] != "qrstuv" || first["model"] != "qwen4:35b-a3b" || first["prompt_tokens"] != 10.0 ||
		first["completion_tokens"] != 20.0 || first["ttft_ms_including_queue"] != 300.0 || first["duration_ms"] != 1500.0 ||
		first["status"] != 200.0 {
		t.Fatalf("row %v", first)
	}
	if _, ok := first["ttft_ms"]; ok {
		t.Fatalf("ttft must be labelled as including the queue: %v", first)
	}
	if _, ok := first["key_id"]; ok {
		t.Fatalf("row carries the key id: %v", first)
	}
	if nul := l.Rows[3]; nul["prompt_tokens"] != nil || nul["completion_tokens"] != nil || nul["key"] != k1.Label {
		t.Fatalf("missing usage must stay null: %v", nul)
	}
	if l.Rows[2]["status"] != 429.0 || l.Rows[1]["status"] != 503.0 {
		t.Fatalf("a relayed 429 and an offline 503 keep their rows and statuses: %s", r.body)
	}
	want := []totalsJSON{{"sevslaptop", 2, 10, 20, 30}, {"other", 1, 3, 4, 7}}
	if len(l.Totals.Boxes) != 2 || l.Totals.Boxes[0] != want[0] || l.Totals.Boxes[1] != want[1] {
		t.Fatalf("totals %+v", l.Totals.Boxes)
	}
	if l.Totals.All != (totalsJSON{"", 3, 13, 24, 37}) {
		t.Fatalf("all %+v", l.Totals.All)
	}

	l = ledgerJSON{}
	e.do("GET", "/api/ledger?limit=2", nil).want(t, 200).decode(t, &l)
	if len(l.Rows) != 2 || l.Totals.All.Requests != 3 {
		t.Fatalf("limit 2: %+v", l)
	}
	l = ledgerJSON{}
	e.do("GET", "/api/ledger?include_test=1", nil).want(t, 200).decode(t, &l)
	if len(l.Rows) != 6 || l.Rows[0]["box"] != "test-e2e" || l.Rows[0]["test"] != true || l.Totals.All.Requests != 4 {
		t.Fatalf("include_test: %+v", l)
	}
	for _, q := range []string{"limit=0", "limit=-3", "limit=x", "limit=100000"} {
		e.do("GET", "/api/ledger?"+q, nil).want(t, 200)
	}
}

// TestLedgerHidesDisabledBoxes: once admin disable-box hides a box from the cards, the stats and
// the activity feed, its rows and totals leave /api/ledger too, so the ledger's "All boxes" total
// matches the stats' tokens_all. A released name's rows stay, as on the activity feed.
func TestLedgerHidesDisabledBoxes(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	e.addKey("k1", "ctk_abcdefsecret", "", false)
	for _, name := range []string{"sevslaptop", "rude"} {
		if err := e.st.InsertBox(t.Context(), store.Box{Name: name, CreatedAt: fc.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	e.insertUsage("sevslaptop", "k1", 200, intp(10), intp(20))
	fc.Advance(time.Second)
	e.insertUsage("rude", "k1", 200, intp(1000), intp(2000))
	fc.Advance(time.Second)
	e.insertUsage("gone", "k1", 200, intp(3), intp(4)) // a released name: no box row
	ledger := func() ledgerJSON {
		var l ledgerJSON
		e.do("GET", "/api/ledger", nil).want(t, 200).decode(t, &l)
		return l
	}
	if l := ledger(); len(l.Rows) != 3 || l.Totals.All.Requests != 3 {
		t.Fatalf("before disable-box: %+v", l)
	}
	e.mustAdmin("disable-box", "rude")
	for _, row := range ledger().Rows { // its rows are gone at once, and its totals with the next sum
		if row["box"] == "rude" {
			t.Errorf("a disabled box's row at once: %v", row)
		}
	}
	fc.Advance(ledgerTTL)
	l := ledger()
	for _, row := range l.Rows {
		if row["box"] == "rude" {
			t.Errorf("a disabled box's row: %v", row)
		}
	}
	for _, tot := range l.Totals.Boxes {
		if tot.Box == "rude" {
			t.Errorf("a disabled box's totals: %+v", tot)
		}
	}
	if len(l.Rows) != 2 || l.Totals.All != (totalsJSON{"", 2, 13, 24, 37}) {
		t.Fatalf("after disable-box: rows %v, all %+v", l.Rows, l.Totals.All)
	}
	fc.Advance(statsTTL)
	var s statsJSON
	e.do("GET", "/api/stats", nil).want(t, 200).decode(t, &s)
	if s.TokensAll != l.Totals.All.Tokens {
		t.Fatalf("stats tokens_all %d, ledger all %d", s.TokensAll, l.Totals.All.Tokens)
	}
}

// TestTLSAsk: Caddy asks before it gets a certificate on demand; only the apex and enrolled boxes
// get one. The route is on the internal listener only (ruling 7).
func TestTLSAsk(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	ask := func(domain string) int {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", e.internal.URL+"/internal/tls-ask?domain="+domain, nil)
		return doReq(t, req).status
	}
	for domain, want := range map[string]int{
		"communitytokens.org":               200,
		"www.communitytokens.org":           200,
		"sevslaptop.communitytokens.org":    200,
		"SevsLaptop.CommunityTokens.org":    200,
		"nobody.communitytokens.org":        404,
		"api.communitytokens.org":           404,
		"a.sevslaptop.communitytokens.org":  404,
		"sevslaptop.communitytokens.org.ru": 404,
		"evil.example":                      404,
		"":                                  404,
	} {
		if got := ask(domain); got != want {
			t.Errorf("%q: got %d want %d", domain, got, want)
		}
	}
	// The public listener has no such route, on the apex or any other host.
	e.do("GET", "/internal/tls-ask?domain=communitytokens.org", nil).want(t, 404)
	for _, host := range []string{"communitytokens.org", "sevslaptop.communitytokens.org"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/internal/tls-ask?domain=communitytokens.org", nil)
		r.Host = host
		if got := e.serve(r); got.status != 404 {
			t.Errorf("public %s: %d %s", host, got.status, got.body)
		}
	}
}

// TestRouting: the apex (and www) gets the site's routes; every other host is a box (ruling 2).
func TestRouting(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	for _, tc := range []struct {
		host, path, xbox string
		status           int
		msg              string // error message, or "" for a JSON list
	}{
		{"communitytokens.org", "/api/boxes", "", 200, ""},
		{"www.communitytokens.org", "/api/boxes", "", 200, ""},
		{"CommunityTokens.org:443", "/api/boxes", "", 200, ""},
		{"127.0.0.1:8080", "/api/boxes", "", 200, ""}, // local runs: an address without X-CT-Box is the apex
		{"sevslaptop.communitytokens.org", "/api/boxes", "", 404, "not found"},
		{"sevslaptop.communitytokens.org", "/v1/models", "", 401, "invalid key"},
		{"sevslaptop.gateway.communitytokens.org", "/v1/models", "", 401, "invalid key"},
		{"127.0.0.1:8080", "/v1/models", "sevslaptop", 401, "invalid key"},
		{"communitytokens.org", "/v1/models", "", 401, "invalid key"},
		{"gateway.communitytokens.org", "/v1/models", "", 401, "invalid key"},
		{"gateway.communitytokens.org", "/api/boxes", "", 404, "not found"},
		{"communitytokens.org", "/agent/connect", "", 401, ""},
		{"sevslaptop.communitytokens.org", "/agent/connect", "", 404, "not found"},
		{"evil.example", "/api/boxes", "", 404, "unknown box"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", tc.path, nil)
		r.Host = tc.host
		if tc.xbox != "" {
			r.Header.Set("X-CT-Box", tc.xbox)
		}
		got := e.serve(r)
		if got.status != tc.status {
			t.Errorf("%s%s: got %d %s, want %d", tc.host, tc.path, got.status, got.body, tc.status)
			continue
		}
		if tc.msg != "" && errMessage(t, string(got.body)) != tc.msg {
			t.Errorf("%s%s: %s, want %q", tc.host, tc.path, got.body, tc.msg)
		}
		if tc.status == 200 && !bytes.HasPrefix(got.body, []byte("[")) {
			t.Errorf("%s%s: %s", tc.host, tc.path, got.body)
		}
	}
}

// TestDownloads: /install.sh and /dl/{file} come from the --dl directory and nothing outside it
// (ruling 3).
func TestDownloads(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dl := filepath.Join(root, "dl")
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(dl, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dl, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dl, "install.sh"), "#!/bin/sh\nset -eu\n")
	write(filepath.Join(dl, "ct-agent-darwin-arm64"), "\x7fELF-ish binary")
	write(filepath.Join(dl, "SHA256SUMS"), "abc  ct-agent-darwin-arm64\n")
	write(filepath.Join(dl, "LICENSE"), "LICENSE text\n")
	write(filepath.Join(dl, "THIRD_PARTY_NOTICES"), "THIRD_PARTY_NOTICES text\n")
	write(filepath.Join(dl, ".hidden"), "hidden")
	write(filepath.Join(root, "secret.txt"), "the secret")
	if err := os.Symlink(filepath.Join(root, "secret.txt"), filepath.Join(dl, "link")); err != nil {
		t.Fatal(err)
	}
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.DLDir = dl })

	r := e.do("GET", "/install.sh", nil).want(t, 200)
	if string(r.body) != "#!/bin/sh\nset -eu\n" || !strings.HasPrefix(r.hdr.Get("Content-Type"), "text/plain") {
		t.Fatalf("install.sh %q %v", r.body, r.hdr)
	}
	if r := e.do("GET", "/dl/ct-agent-darwin-arm64", nil).want(t, 200); string(r.body) != "\x7fELF-ish binary" {
		t.Fatalf("agent %q", r.body)
	}
	e.do("GET", "/dl/SHA256SUMS", nil).want(t, 200)
	// The licence texts scripts/build.sh ships open in a browser as text.
	for _, name := range []string{"LICENSE", "THIRD_PARTY_NOTICES"} {
		r := e.do("GET", "/dl/"+name, nil).want(t, 200)
		if string(r.body) != name+" text\n" || r.hdr.Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("%s: %q as %q", name, r.body, r.hdr.Get("Content-Type"))
		}
	}
	for _, p := range []string{"/dl/..%2Fsecret.txt", "/dl/..%2fsecret.txt", "/dl/%2e%2e%2fsecret.txt", "/dl/link",
		"/dl/sub", "/dl/.hidden", "/dl/missing", "/dl/", "/dl/sub%2f..%2f..%2fsecret.txt"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", p, nil)
		r.Host = "communitytokens.org"
		got := e.serve(r)
		if got.status != 404 || bytes.Contains(got.body, []byte("the secret")) || bytes.Contains(got.body, []byte("hidden")) {
			t.Errorf("%s: %d %q", p, got.status, got.body)
		}
	}

	bare := newGatewayEnv(t, nil) // no --dl directory
	bare.do("GET", "/install.sh", nil).want(t, 404)
	bare.do("GET", "/dl/ct-agent-darwin-arm64", nil).want(t, 404)
}

// TestAdminTakesEffect: the admin CLI is a second process on the same database; the serving
// process reads pause, disabled keys and disabled boxes from it per request (rulings 1 and 9).
func TestAdminTakesEffect(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "")
	a := e.connectCard("sevslaptop", en.token, true, &card)
	var k1, k2 keyResp
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200).decode(t, &k1)
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200).decode(t, &k2)

	other, err := store.Open(t.Context(), e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := Admin(t.Context(), other, args, &out); err != nil {
			t.Fatalf("admin %v: %v", args, err)
		}
		return out.String()
	}

	res := e.postAsync("sevslaptop", k1.Key, chatBody("qwen4:35b-a3b", "q", true))
	a.answer(a.nextReq().ID, "ok")
	if r := recv(t, res); r.status != 200 {
		t.Fatalf("before: %d %s", r.status, r.body)
	}
	run("disable-key", k1.KeyID)
	expectError(t, e.post("sevslaptop", k1.Key, chatBody("qwen4:35b-a3b", "q", true)), 401, "invalid key")
	run("disable-key", k2.Label) // by the label the ledger shows
	expectError(t, e.post("sevslaptop", k2.Key, chatBody("qwen4:35b-a3b", "q", true)), 401, "invalid key")

	run("pause-keys", "on")
	e.do("POST", "/api/keys", map[string]any{"accept": true}).wantError(t, 503, "paused")
	run("pause-keys", "off")
	var k3 keyResp
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200).decode(t, &k3)

	run("disable-box", "sevslaptop")
	expectError(t, e.post("sevslaptop", k3.Key, chatBody("qwen4:35b-a3b", "q", true)), 503, "box offline")
	e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 404)
	if r := e.do("GET", "/api/boxes", nil).want(t, 200); string(r.body) != "[]\n" {
		t.Fatalf("cards %s", r.body)
	}

	for _, args := range [][]string{{}, {"invite"}, {"pause-keys", "maybe"}, {"disable-key", "nope"},
		{"disable-box", "nobody"}, {"release-name", "nobody"}, {"frobnicate"}} {
		var out bytes.Buffer
		if err := Admin(t.Context(), other, args, &out); err == nil {
			t.Errorf("admin %v: no error", args)
		}
	}
}

// failingWriter stands in for a closed stdout or a full disk.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write /dev/stdout: broken pipe")
}

// TestAdminOutputFails: Admin prints an invite once, and it is the only copy anyone gets, so a
// write that fails ends the command with an error that says so; every other command's
// confirmation line fails the command the same way.
func TestAdminOutputFails(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	err = Admin(t.Context(), st, []string{"invite", "for a test"}, failingWriter{})
	if err == nil || !strings.Contains(err.Error(), "broken pipe") || !strings.Contains(err.Error(), "make another") {
		t.Errorf("invite with a failing writer: %v", err)
	}
	for _, args := range [][]string{{"pause-keys", "on"}, {"key-rate", "3"}, {"max-tokens", "2048"}} {
		if err := Admin(t.Context(), st, args, failingWriter{}); err == nil || !strings.Contains(err.Error(), "broken pipe") {
			t.Errorf("admin %v with a failing writer: %v", args, err)
		}
	}
}

// TestAdminMaxTokens: admin max-tokens N stores the answer cap, a whole number from 1 to 32768, and
// prints "N tokens per answer"; anything else is refused with a message that names the range and
// leaves the setting as it was. The usage lists the command.
func TestAdminMaxTokens(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	if line := "\n  max-tokens N             cap each answer at N tokens, 1 to 32768 (default 4096)\n"; !strings.Contains(AdminUsage, line) {
		t.Errorf("the usage lacks %q:\n%s", line, AdminUsage)
	}
	for n, want := range map[string]string{"1": "1 token per answer\n", "32768": "32768 tokens per answer\n", "4096": "4096 tokens per answer\n"} {
		if out := e.mustAdmin("max-tokens", n); out != want {
			t.Errorf("max-tokens %s printed %q, want %q", n, out, want)
		}
		if v, _ := e.st.Setting(t.Context(), "max_tokens"); v != n {
			t.Errorf("max-tokens %s stored %q", n, v)
		}
	}
	e.mustAdmin("max-tokens", "2048")
	for _, bad := range [][]string{{"0"}, {"32769"}, {"-1"}, {"1.5"}, {"2k"}, {"1e3"}, {"lots"}, {""}, {}, {"10", "20"},
		{"99999999999999999999"}} {
		out, err := e.admin(append([]string{"max-tokens"}, bad...)...)
		if err == nil || !strings.Contains(err.Error(), "1 to 32768") || out != "" {
			t.Errorf("max-tokens %q: %v, printed %q; want a refusal naming 1 to 32768", bad, err, out)
		}
	}
	if v, _ := e.st.Setting(t.Context(), "max_tokens"); v != "2048" {
		t.Errorf("a refused max-tokens changed the setting to %q", v)
	}
}

// TestAdminRateLimit verifies admin rate-limit validates bounds, persists both settings, supports
// --clear, and refuses invalid arguments without modifying stored values.
func TestAdminRateLimit(t *testing.T) {
	t.Parallel()
	e := newGatewayEnv(t, nil)
	if !strings.Contains(AdminUsage, "rate-limit PER_MIN PER_DAY") {
		t.Errorf("AdminUsage lacks rate-limit:\n%s", AdminUsage)
	}
	if out := e.mustAdmin("rate-limit", "150", "3000"); out != "150/min and 3000/day per key\n" {
		t.Errorf("rate-limit printed %q", out)
	}
	if v, _ := e.st.Setting(t.Context(), settingPerMinute); v != "150" {
		t.Errorf("per-minute setting %q, want 150", v)
	}
	if v, _ := e.st.Setting(t.Context(), settingPerDay); v != "3000" {
		t.Errorf("per-day setting %q, want 3000", v)
	}
	for _, bad := range [][]string{{}, {"100"}, {"0", "100"}, {"100", "50"}, {"10001", "20000"}, {"100", "1000001"}, {"-1", "100"}, {"abc", "100"}, {"100", "200", "300"}} {
		out, err := e.admin(append([]string{"rate-limit"}, bad...)...)
		if err == nil || out != "" {
			t.Errorf("rate-limit %q: err=%v out=%q; want refusal", bad, err, out)
		}
	}
	if v, _ := e.st.Setting(t.Context(), settingPerMinute); v != "150" {
		t.Errorf("refused rate-limit changed per-minute to %q", v)
	}
	if v, _ := e.st.Setting(t.Context(), settingPerDay); v != "3000" {
		t.Errorf("refused rate-limit changed per-day to %q", v)
	}
	if out := e.mustAdmin("rate-limit", "--clear"); out != "rate limit cleared (default 120/min and 2000/day per key)\n" {
		t.Errorf("rate-limit --clear printed %q", out)
	}
	if v, _ := e.st.Setting(t.Context(), settingPerMinute); v != "" {
		t.Errorf("after --clear, per-minute setting %q, want empty", v)
	}
	if v, _ := e.st.Setting(t.Context(), settingPerDay); v != "" {
		t.Errorf("after --clear, per-day setting %q, want empty", v)
	}
}

// TestInternalRoutesNotProxied: the public handler answers 404 for internal routes on every host,
// even with a landing page that would answer any path (ruling 7).
func TestInternalRoutesNotProxied(t *testing.T) {
	t.Parallel()
	catchAll := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("landing page")) })
	e := newGatewayEnv(t, nil, func(g *Gateway) { g.Site = catchAll })
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	for _, host := range []string{"communitytokens.org", "www.communitytokens.org", "sevslaptop.communitytokens.org",
		"127.0.0.1:8080", "nobody.communitytokens.org"} {
		for _, path := range []string{"/internal/tls-ask?domain=sevslaptop.communitytokens.org", "/internal/tls-ask",
			"/internal/", "/internal/anything"} {
			r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
			r.Host = host
			if got := e.serve(r); got.status != 404 {
				t.Errorf("public %s%s: %d %q", host, path, got.status, got.body)
			}
		}
	}
	if r := e.do("GET", "/dashboard", nil).want(t, 200); string(r.body) != "landing page" {
		t.Fatalf("site %q", r.body)
	}
	req, _ := http.NewRequestWithContext(t.Context(), "GET", e.internal.URL+"/internal/tls-ask?domain=sevslaptop.communitytokens.org", nil)
	doReq(t, req).want(t, 200)
	req, _ = http.NewRequestWithContext(t.Context(), "GET", e.internal.URL+"/api/boxes", nil)
	doReq(t, req).want(t, 404) // and the internal listener serves nothing else
}

// TestSecretPrefixes: each kind of secret carries its own prefix, so secret scanners recognise it.
func TestSecretPrefixes(t *testing.T) {
	t.Parallel()
	b32 := `[a-z2-7]`
	keyPat := regexp.MustCompile(`^ctk_` + b32 + `{32}$`)
	secretPat := func(prefix string) *regexp.Regexp { return regexp.MustCompile(`^` + prefix + b32 + `{52}$`) }
	e := newGatewayEnv(t, nil)

	inv := e.invite()
	if !secretPat("cti_").MatchString(inv) {
		t.Errorf("invite %q", inv)
	}
	var st startJSON
	e.start(inv, "sevslaptop", "").want(t, 200).decode(t, &st)
	if !secretPat("cts_").MatchString(st.BrowserSecret) {
		t.Errorf("browser secret %q", st.BrowserSecret)
	}
	card := testCard("sevs-mbp")
	var rd struct {
		RedeemSecret string `json:"redeem_secret"`
	}
	e.redeem(st.Code, &card).want(t, 200).decode(t, &rd)
	if !secretPat("cts_").MatchString(rd.RedeemSecret) {
		t.Errorf("redeem secret %q", rd.RedeemSecret)
	}
	var c confirmJSON
	e.confirm(st.Code, st.BrowserSecret).want(t, 200).decode(t, &c)
	if !keyPat.MatchString(c.OwnerKey) {
		t.Errorf("owner key %q", c.OwnerKey)
	}
	var tk tokenJSON
	e.token(st.Code, rd.RedeemSecret).want(t, 200).decode(t, &tk)
	if !secretPat("ctt_").MatchString(tk.Token) {
		t.Errorf("box token %q", tk.Token)
	}
	var k keyResp
	e.do("POST", "/api/keys", map[string]any{"accept": true}).want(t, 200).decode(t, &k)
	if !keyPat.MatchString(k.Key) {
		t.Errorf("consumer key %q", k.Key)
	}
}

// TestContextLabels: a card's context label reaches the page only as one of the two the agent
// writes, so a modified agent cannot put its own words on the projected dashboard.
func TestContextLabels(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"served": "served", "model maximum": "model maximum", "": "",
		"Served": "", "served by a friend": "", "model maximum\u202e": ""} {
		if got := modelsOf([]proto.Model{{Name: "m", ContextLength: 4096, ContextLabel: in}}); got[0].ContextLabel != want {
			t.Errorf("%q: %q, want %q", in, got[0].ContextLabel, want)
		}
	}
}

// fieldsOf is the sorted keys of a decoded JSON object.
func fieldsOf(m map[string]any) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// cardBadges is the badges of the card named box in a /api/boxes list, decoded loosely; nil when
// the list has no such card.
func cardBadges(t *testing.T, body []byte, box string) []map[string]any {
	t.Helper()
	var cards []map[string]any
	if err := json.Unmarshal(body, &cards); err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	for _, c := range cards {
		if c["name"] == box {
			return badgesOf(t, c)
		}
	}
	return nil
}

func badgesOf(t *testing.T, card map[string]any) []map[string]any {
	t.Helper()
	list, ok := card["badges"].([]any)
	if !ok {
		t.Fatalf("card %v: badges %#v is not a list", card["name"], card["badges"])
	}
	out := []map[string]any{}
	for _, b := range list {
		m, ok := b.(map[string]any)
		if !ok {
			t.Fatalf("card %v: badge %#v is not an object", card["name"], b)
		}
		out = append(out, m)
	}
	return out
}

// TestCardBadges: each card carries the badges its box holds, in award order, each as its id,
// label, how it is earned, when it was awarded, its place when a page has room for a few, and its
// 1x and 2x images, on /api/boxes and on
// /api/boxes/{name}. A revoked badge is left out, and so is an award of a badge the manifest no
// longer lists. A box with none has an empty list, and a test box's card carries none, though the
// rules award it. A new award shows once the card's cached figures are read again.
func TestCardBadges(t *testing.T) {
	t.Parallel()
	fc := newFakeClock() // after the last day of a badge for joining
	e := newGatewayEnv(t, fc, quietHub)
	enrolled := fc.Now()
	e.enroll("sevslaptop", testCard("sevs-mbp"), "") // GPU Contributor at Confirm
	e.enroll("studio", noGPU("studio-host"), "")
	e.enroll("test-e2e", testCard("ci-runner"), "") // GPU Contributor, on no card
	wantHeld(t, e, "test-e2e", "gpu-contributor")
	fc.Advance(time.Minute)
	e.mustAdmin("award", "sevslaptop", "eow-founder", "first producer")
	e.mustAdmin("award", "sevslaptop", "community-builder")
	e.mustAdmin("revoke", "sevslaptop", "community-builder")
	fc.Advance(time.Hour)
	call := fc.Now().Add(-30 * time.Minute)
	e.ledgerRow("c1", "sevslaptop", "k-consumer", call, 1500, 200, false)
	e.hub.sweepBadges(t.Context())
	e.exec(`INSERT INTO badge_awards(box,badge,awarded_at,source) VALUES('sevslaptop','retired-badge',?,'admin')`, enrolled.UnixMilli())

	want := []struct {
		id string
		at time.Time
	}{{"gpu-contributor", enrolled}, {"eow-founder", enrolled.Add(time.Minute)}, {"compute-provider", call.Add(1500 * time.Millisecond)}}
	check := func(where string, got []map[string]any) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: badges %v, want %d", where, got, len(want))
		}
		for i, w := range want {
			b, _ := badges.Get(w.id)
			g := got[i]
			if f := fieldsOf(g); !slices.Equal(f, []string{"awarded_at", "how_earned", "id", "image", "image_2x", "label", "show_order"}) {
				t.Errorf("%s: badge %d fields %q", where, i, f)
			}
			if g["id"] != w.id || g["label"] != b.Label || g["how_earned"] != b.HowEarned ||
				g["image"] != "/img/badges/"+w.id+".png" || g["image_2x"] != "/img/badges/"+w.id+"@2x.png" ||
				g["show_order"] != float64(badges.ShowOrder(w.id)) {
				t.Errorf("%s: badge %d is %v, want %s", where, i, g, w.id)
			}
			if at, _ := g["awarded_at"].(string); at != w.at.UTC().Format(time.RFC3339Nano) {
				t.Errorf("%s: %s awarded_at %q, want %s", where, w.id, at, w.at.UTC().Format(time.RFC3339Nano))
			}
		}
	}
	list := e.do("GET", "/api/boxes", nil).want(t, 200).body
	check("/api/boxes", cardBadges(t, list, "sevslaptop"))
	if got := cardBadges(t, list, "studio"); got == nil || len(got) != 0 {
		t.Errorf("a box with no badges: %v, want an empty list", got)
	}
	if !bytes.Contains(list, []byte(`"badges":[]`)) {
		t.Errorf("a box with no badges is not given an empty list: %s", list)
	}
	var one map[string]any
	e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 200).decode(t, &one)
	check("/api/boxes/sevslaptop", badgesOf(t, one))

	withTest := e.do("GET", "/api/boxes?include_test=1", nil).want(t, 200).body
	if got := cardBadges(t, withTest, "test-e2e"); got == nil || len(got) != 0 {
		t.Errorf("a test box's card in the list carries %v, want none", got)
	}
	e.do("GET", "/api/boxes/test-e2e", nil).want(t, 200).decode(t, &one)
	if got := badgesOf(t, one); len(got) != 0 {
		t.Errorf("a test box's own card carries %v, want none", got)
	}
	for _, leak := range []string{"first producer", "retired-badge", `"source"`, `"note"`, `"revoked`} {
		if bytes.Contains(list, []byte(leak)) || bytes.Contains(withTest, []byte(leak)) {
			t.Errorf("the cards carry %q", leak)
		}
	}

	// A new award joins the cards once their figures are read again.
	e.mustAdmin("award", "studio", "community-builder")
	fc.Advance(cardAggTTL)
	if got := cardBadges(t, e.do("GET", "/api/boxes", nil).want(t, 200).body, "studio"); len(got) != 1 || got[0]["id"] != "community-builder" {
		t.Errorf("studio's badges after an award %v", got)
	}
	e.do("GET", "/api/boxes/studio", nil).want(t, 200).decode(t, &one)
	if got := badgesOf(t, one); len(got) != 1 || got[0]["id"] != "community-builder" {
		t.Errorf("studio's own card after an award %v", got)
	}
}

// TestBadgesLastDay: /api/badges gives the last day of each badge that tells of the day a computer joined, as its
// rule has it, and says from the next midnight in Vancouver on that the day is over. Such a badge is on the list from
// its first day on.
func TestBadgesLastDay(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{newYear.Add(-time.Second), genesisBadge + " 2026-12-31 <nil>"},
		{newYear, genesisBadge + " 2026-12-31 true, " + firstLight + " 2027-03-31 <nil>"},
		{aprilOne.Add(-time.Second), genesisBadge + " 2026-12-31 true, " + firstLight + " 2027-03-31 <nil>"},
		{aprilOne, genesisBadge + " 2026-12-31 true, " + firstLight + " 2027-03-31 true"},
	} {
		fc.Advance(c.at.Sub(fc.Now()))
		var got []map[string]any
		e.do("GET", "/api/badges", nil).want(t, 200).decode(t, &got)
		var dated []string
		for _, b := range got {
			if b["last_day"] != nil || b["over"] != nil {
				dated = append(dated, fmt.Sprint(b["id"], " ", b["last_day"], " ", b["over"]))
			}
		}
		if s := strings.Join(dated, ", "); s != c.want {
			t.Errorf("at %s the badges with a last day are %q, want %q", c.at, s, c.want)
		}
		if n := len(badges.All()) - len(got); n != 0 && (n != 1 || !c.at.Before(newYear)) {
			t.Errorf("at %s the library leaves out %d badges", c.at, n)
		}
	}
}

// TestBadgesAPI: GET /api/badges lists the badge library in the manifest's order, each badge as
// its id, label, kind, how it is earned and its 1x, 2x and 4x images, which web/ holds. It
// carries nothing about any box, a test box's awards included, and is never cached.
func TestBadgesAPI(t *testing.T) {
	t.Parallel()
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, quietHub)
	e.enroll("test-e2e", testCard("ci-runner"), "")
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	e.mustAdmin("award", "sevslaptop", "eow-founder", "first producer")
	r := e.do("GET", "/api/badges", nil).want(t, 200)
	if cc, ct := r.hdr.Get("Cache-Control"), r.hdr.Get("Content-Type"); cc != "no-store" || ct != "application/json" {
		t.Errorf("Cache-Control %q, Content-Type %q", cc, ct)
	}
	var got []map[string]any
	r.decode(t, &got)
	all := badges.All()
	if len(got) != len(all) {
		t.Fatalf("%d badges, want %d: %s", len(got), len(all), r.body)
	}
	for i, b := range all {
		g := got[i]
		wantFields := []string{"how_earned", "id", "image", "image_2x", "image_4x", "kind", "label"}
		if b.Picture != nil {
			wantFields = []string{"how_earned", "id", "image", "image_2x", "image_4x", "kind", "label", "picture"}
		}
		if tellsOfJoining(b) { // a last day, which the tests' clock is past: TestBadgesLastDay
			wantFields = []string{"how_earned", "id", "image", "image_2x", "image_4x", "kind", "label", "last_day", "over"}
		}
		if f := fieldsOf(g); !slices.Equal(f, wantFields) {
			t.Errorf("badge %d fields %q, want %q", i, f, wantFields)
		}
		images := map[string]string{"image": "/img/badges/" + b.ID + ".png", "image_2x": "/img/badges/" + b.ID + "@2x.png",
			"image_4x": "/img/badges/" + b.ID + "@4x.png"}
		if g["id"] != b.ID || g["label"] != b.Label || g["kind"] != b.Kind || g["how_earned"] != b.HowEarned {
			t.Errorf("badge %d is %v, want %s", i, g, b.ID)
		}
		for k, p := range images {
			if g[k] != p {
				t.Errorf("%s %s %v, want %s", b.ID, k, g[k], p)
			}
			if _, err := os.Stat(filepath.Join("..", "..", "web", filepath.FromSlash(p))); err != nil {
				t.Errorf("%s %s: %v", b.ID, k, err)
			}
		}
	}
	// A badge with supplied art carries its picture: PNG and WebP at 1x and 2x, the size, and the
	// words the picture shows as its alt text.
	pictures := map[string]map[string]any{
		"eow-founder": {"png": "/img/badges/art/eow-founder.png", "png_2x": "/img/badges/art/eow-founder@2x.png",
			"webp": "/img/badges/art/eow-founder.webp", "webp_2x": "/img/badges/art/eow-founder@2x.webp", "width": 180.0, "height": 157.0, "alt": "EoW Founder"},
		"eow-member": {"png": "/img/badges/art/eow-member.png", "png_2x": "/img/badges/art/eow-member@2x.png",
			"webp": "/img/badges/art/eow-member.webp", "webp_2x": "/img/badges/art/eow-member@2x.webp", "width": 264.0, "height": 126.0, "alt": "EoW Member"},
	}
	seen := 0
	for _, g := range got {
		id, _ := g["id"].(string)
		want, ok := pictures[id]
		if !ok {
			if _, has := g["picture"]; has {
				t.Errorf("%v carries a picture", g["id"])
			}
			continue
		}
		seen++
		pic, _ := g["picture"].(map[string]any)
		if fmt.Sprint(pic) != fmt.Sprint(want) {
			t.Errorf("%v picture %v, want %v", g["id"], pic, want)
		}
		for _, k := range []string{"png", "png_2x", "webp", "webp_2x"} {
			name, _ := want[k].(string)
			if _, err := os.Stat(filepath.Join("..", "..", "web", filepath.FromSlash(name))); err != nil {
				t.Errorf("%v %s: %v", g["id"], k, err)
			}
		}
	}
	if seen != len(pictures) {
		t.Errorf("%d badges with pictures, want %d", seen, len(pictures))
	}
	for _, leak := range []string{"test-e2e", "sevslaptop", "first producer", "awarded", "params"} {
		if bytes.Contains(r.body, []byte(leak)) {
			t.Errorf("/api/badges carries %q: %s", leak, r.body)
		}
	}
	e.do("POST", "/api/badges", map[string]any{}).want(t, 404)
}

// TestActivityBadgeLine: each badge award is an activity event of kind badge_awarded: the box, the
// badge's id and label, at the time the award carries, in id order among the other events, with no
// location, note or source. A revoke takes the line away and an admin's restore brings a new one.
// A test box's awards and a disabled box's are hidden, as their other events are, and so is an
// award of a badge the manifest no longer lists; the cursor moves past them all.
func TestActivityBadgeLine(t *testing.T) {
	t.Parallel()
	fc := clockAt(demoNow) // before the Genesis deadline
	e := newGatewayEnv(t, fc, quietHub)
	e.enrollLoc("sevslaptop", cardWith("sevs-mbp", 48, 40, "qwen4:35b-a3b"), strp("Vancouver"), "") // Genesis Member, GPU Contributor
	e.enroll("test-e2e", cardWith("ci-runner", 8, 0, "m"), "")
	e.enroll("bad-box", cardWith("bad-host", 8, 0, "m"), "")
	e.mustAdmin("disable-box", "bad-box")
	fc.Advance(time.Minute)
	e.mustAdmin("award", "sevslaptop", "eow-founder", "first producer")
	e.mustAdmin("award", "test-e2e", "community-builder")
	e.mustAdmin("award", "bad-box", "community-builder")
	e.exec(`INSERT INTO events(ts,kind,box,ref) VALUES(?,'badge_awarded','sevslaptop','retired-badge')`, fc.Now().UnixMilli())

	type line struct {
		badge string
		at    time.Time
	}
	check := func(a activityJSON, want []line) {
		t.Helper()
		if len(a.Events) != len(want) {
			t.Fatalf("events %q, want %d badge lines", evKinds(a.Events), len(want))
		}
		for i, w := range want {
			ev := a.Events[i]
			b, _ := badges.Get(w.badge)
			if f := evFields(ev); !slices.Equal(f, []string{"badge", "box", "id", "kind", "label", "ts"}) {
				t.Errorf("event %d fields %q", i, f)
			}
			if ev["kind"] != "badge_awarded" || ev["box"] != "sevslaptop" || ev["badge"] != w.badge || ev["label"] != b.Label ||
				ev["ts"] != w.at.UTC().Format(time.RFC3339Nano) {
				t.Errorf("event %d is %v, want %s at %v", i, ev, w.badge, w.at)
			}
			if i > 0 && evID(ev) <= evID(a.Events[i-1]) {
				t.Errorf("event %d out of order: %v", i, ev)
			}
		}
	}
	a, body := e.activity("")
	want := []line{{"genesis-member", demoNow}, {"gpu-contributor", demoNow}, {"eow-founder", demoNow.Add(time.Minute)}}
	check(a, want)
	if a.NextAfter <= evID(a.Events[2]) {
		t.Errorf("next_after %d stops before the hidden events after id %d", a.NextAfter, evID(a.Events[2]))
	}
	end := a.NextAfter
	for _, leak := range []string{"first producer", "test-e2e", "bad-box", "retired-badge", "Vancouver", `"source"`, `"note"`, "admin"} {
		if bytes.Contains(body, []byte(leak)) {
			t.Errorf("activity carries %q: %s", leak, body)
		}
	}
	a, _ = e.activity("?after=" + strconv.FormatInt(evID(a.Events[1]), 10))
	check(a, want[2:])
	if a.NextAfter != end {
		t.Errorf("after the GPU line: next_after %d, want %d", a.NextAfter, end)
	}

	e.mustAdmin("revoke", "sevslaptop", "eow-founder")
	a, _ = e.activity("")
	check(a, want[:2])
	fc.Advance(time.Minute)
	e.mustAdmin("award", "sevslaptop", "eow-founder")
	a, _ = e.activity("")
	check(a, append(want[:2:2], line{"eow-founder", demoNow.Add(2 * time.Minute)}))
	if evID(a.Events[2]) <= end {
		t.Errorf("the restore's line has id %d, not past the journal's end %d", evID(a.Events[2]), end)
	}
}

// TestActivityHidesOldAwards: on a first start over a database with history, the sweep's awards
// carry the times their rules were met, and the activity serves only those from the last 24
// hours, as it serves box events: an award exactly 24 hours old is served and one a millisecond
// older is not. The cards list every award, whatever its age, and calls stay in the activity
// however old they are.
func TestActivityHidesOldAwards(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	fc := clockAt(now)
	e := newGatewayEnv(t, fc, quietHub)
	t0 := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC) // 10:00 on 12 December in Vancouver
	e.enrollAt("sevslaptop", testCard("sevs-mbp"), t0)   // Genesis Member and GPU Contributor at t0
	e.ledgerRow("old", "sevslaptop", "k-consumer", t0.Add(time.Hour), 500, 200, false)
	edge := now.Add(-boxEventsServed) // 17:00 on 31 December in Vancouver, in time for Genesis Member
	e.enrollAt("edge", noGPU("edge-host"), edge)
	t2 := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC) // 00:00 on 1 January in Vancouver, in time for the next one
	e.enrollAt("studio", noGPU("studio-host"), t2)
	e.ledgerRow("new", "studio", "k-consumer", t2.Add(time.Hour), 500, 200, false)

	e.hub.StartBadgeSweep(t.Context())
	waitFor(t, "the start sweep", func() bool {
		return len(e.held("sevslaptop")) == 3 && len(e.held("edge")) == 1 && len(e.held("studio")) == 2
	})
	lines := func() ([]string, []string) {
		a, _ := e.activity("")
		var awards, calls []string
		for _, ev := range a.Events {
			switch ev["kind"] {
			case "badge_awarded":
				awards = append(awards, fmt.Sprintf("%s %s %s", ev["box"], ev["badge"], ev["ts"]))
			case "call":
				calls = append(calls, fmt.Sprintf("%s %s", ev["box"], ev["ts"]))
			}
		}
		return awards, calls
	}
	wantAwards := []string{"edge genesis-member 2027-01-01T00:00:00Z", "studio compute-provider 2027-01-01T09:00:00.5Z", "studio " + firstLight + " 2027-01-01T08:00:00Z"}
	wantCalls := []string{"sevslaptop 2026-12-12T19:00:00.5Z", "studio 2027-01-01T09:00:00.5Z"}
	awards, calls := lines()
	if !slices.Equal(awards, wantAwards) || !slices.Equal(calls, wantCalls) {
		t.Fatalf("awards %q and calls %q, want %q and %q", awards, calls, wantAwards, wantCalls)
	}
	var c map[string]any
	e.do("GET", "/api/boxes/sevslaptop", nil).want(t, 200).decode(t, &c)
	var ids []string
	for _, b := range badgesOf(t, c) {
		id, _ := b["id"].(string)
		ids = append(ids, id)
	}
	if want := []string{"genesis-member", "gpu-contributor", "compute-provider"}; !slices.Equal(ids, want) {
		t.Errorf("sevslaptop's card lists %q, want %q", ids, want)
	}

	fc.Advance(time.Millisecond)
	awards, calls = lines()
	if !slices.Equal(awards, wantAwards[1:]) || !slices.Equal(calls, wantCalls) {
		t.Fatalf("a millisecond later: awards %q and calls %q, want %q and %q", awards, calls, wantAwards[1:], wantCalls)
	}
}
