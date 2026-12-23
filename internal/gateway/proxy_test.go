package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

func TestShapeRequest(t *testing.T) {
	shared := []proto.Model{{Name: "m1"}, {Name: "qwen4:35b-a3b", ThinkOff: json.RawMessage(`{"think":false}`)}}
	// shapeCap shapes body under an answer cap of maxTokens; shape under the default cap.
	shapeCap := func(t *testing.T, body string, maxTokens int) map[string]any {
		t.Helper()
		out, model, err := ShapeRequest([]byte(body), shared, "", ChatLimits{Answer: maxTokens})
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatal(err)
		}
		if model != m["model"] {
			t.Fatalf("model %q vs body %v", model, m["model"])
		}
		return m
	}
	shape := func(t *testing.T, body string) map[string]any {
		t.Helper()
		return shapeCap(t, body, DefaultMaxTokens)
	}
	t.Run("default cap is 4096", func(t *testing.T) {
		if DefaultMaxTokens != 4096 {
			t.Fatalf("DefaultMaxTokens %d, want the demo spec's 4096", DefaultMaxTokens)
		}
	})
	t.Run("a cap the admin set", func(t *testing.T) {
		// The cap is admin max-tokens' setting: max_tokens and max_completion_tokens are held to it,
		// a request with no limit gets it, and num_predict stays only from 1 to it.
		for _, tc := range []struct {
			cap  int
			body string
			key  string
			want any // nil: removed
		}{
			{2048, `{"model":"m1","max_tokens":5000}`, "max_tokens", 2048.0},
			{2048, `{"model":"m1"}`, "max_tokens", 2048.0},
			{2048, `{"model":"m1","max_tokens":1500}`, "max_tokens", 1500.0},
			{2048, `{"model":"m1","max_tokens":2048}`, "max_tokens", 2048.0},
			{2048, `{"model":"m1","max_completion_tokens":9000}`, "max_completion_tokens", 2048.0},
			{2048, `{"model":"m1","max_completion_tokens":1500}`, "max_completion_tokens", 1500.0},
			{2048, `{"model":"m1","num_predict":2048}`, "num_predict", 2048.0},
			{2048, `{"model":"m1","num_predict":2049}`, "num_predict", nil},
			{100, `{"model":"m1","max_tokens":1024}`, "max_tokens", 100.0},
			{100, `{"model":"m1"}`, "max_tokens", 100.0},
			{100, `{"model":"m1","num_predict":500}`, "num_predict", nil},
			{100, `{"model":"m1","num_predict":100}`, "num_predict", 100.0},
			{32768, `{"model":"m1","max_tokens":32768}`, "max_tokens", 32768.0},
			{32768, `{"model":"m1","max_tokens":40000}`, "max_tokens", 32768.0},
			{32768, `{"model":"m1"}`, "max_tokens", 32768.0},
			{1, `{"model":"m1","max_tokens":5}`, "max_tokens", 1.0},
		} {
			if got := shapeCap(t, tc.body, tc.cap)[tc.key]; got != tc.want {
				t.Errorf("cap %d, %s: %s is %v, want %v", tc.cap, tc.body, tc.key, got, tc.want)
			}
		}
		m := shapeCap(t, `{"model":"m1","options":{"num_predict":3000,"temperature":0.1}}`, 2048)
		if opts, _ := m["options"].(map[string]any); opts["num_predict"] != nil || opts["temperature"] != 0.1 {
			t.Errorf("cap 2048: options %v", m["options"])
		}
		m = shapeCap(t, `{"model":"m1","options":{"num_predict":2000}}`, 2048)
		if opts, _ := m["options"].(map[string]any); opts["num_predict"] != 2000.0 {
			t.Errorf("cap 2048: options %v", m["options"])
		}
	})
	t.Run("max_tokens capped", func(t *testing.T) {
		if m := shape(t, `{"model":"m1","max_tokens":5000,"messages":[]}`); m["max_tokens"] != 4096.0 {
			t.Fatalf("%v", m["max_tokens"])
		}
		if m := shape(t, `{"model":"m1","max_completion_tokens":5000}`); m["max_completion_tokens"] != 4096.0 {
			t.Fatalf("%v", m["max_completion_tokens"])
		}
	})
	t.Run("max_tokens default", func(t *testing.T) {
		if m := shape(t, `{"model":"m1"}`); m["max_tokens"] != 4096.0 {
			t.Fatalf("%v", m["max_tokens"])
		}
	})
	t.Run("max_tokens below the cap kept", func(t *testing.T) {
		if m := shape(t, `{"model":"m1","max_tokens":50}`); m["max_tokens"] != 50.0 {
			t.Fatalf("%v", m["max_tokens"])
		}
	})
	t.Run("num_predict above the cap removed", func(t *testing.T) {
		m := shape(t, `{"model":"m1","num_predict":5000,"options":{"num_predict":5000,"temperature":0.1}}`)
		opts, _ := m["options"].(map[string]any)
		if _, ok := m["num_predict"]; ok || opts["num_predict"] != nil || opts["temperature"] != 0.1 {
			t.Fatalf("%v", m)
		}
		m = shape(t, `{"model":"m1","num_predict":-1,"options":{"num_predict":-2}}`) // Ollama's unlimited values
		opts, _ = m["options"].(map[string]any)
		if _, ok := m["num_predict"]; ok || opts["num_predict"] != nil {
			t.Fatalf("%v", m)
		}
		m = shape(t, `{"model":"m1","num_predict":500,"options":{"num_predict":1024}}`)
		opts, _ = m["options"].(map[string]any)
		if m["num_predict"] != 500.0 || opts["num_predict"] != 1024.0 {
			t.Fatalf("within the cap: %v", m)
		}
	})
	t.Run("n forced to 1", func(t *testing.T) {
		if m := shape(t, `{"model":"m1","n":3}`); m["n"] != 1.0 {
			t.Fatalf("%v", m["n"])
		}
	})
	t.Run("stream asks for usage", func(t *testing.T) {
		m := shape(t, `{"model":"m1","stream":true}`)
		so, _ := m["stream_options"].(map[string]any)
		if so["include_usage"] != true {
			t.Fatalf("%v", m["stream_options"])
		}
		m = shape(t, `{"model":"m1","stream":true,"stream_options":{"include_usage":false,"x":1}}`)
		so, _ = m["stream_options"].(map[string]any)
		if so["include_usage"] != true || so["x"] != 1.0 {
			t.Fatalf("%v", m["stream_options"])
		}
		if m := shape(t, `{"model":"m1"}`); m["stream_options"] != nil {
			t.Fatalf("unstreamed: %v", m["stream_options"])
		}
	})
	t.Run("other fields kept", func(t *testing.T) {
		m := shape(t, `{"model":"m1","messages":[{"role":"user","content":"hi"}],"temperature":0.2}`)
		messages, _ := m["messages"].([]any)
		if m["temperature"] != 0.2 || len(messages) != 1 {
			t.Fatalf("%v", m)
		}
	})
	t.Run("unshared model", func(t *testing.T) {
		if _, _, err := ShapeRequest([]byte(`{"model":"llama3:70b"}`), shared, "", ChatLimits{Answer: DefaultMaxTokens}); err == nil {
			t.Fatal("no error")
		}
		if _, _, err := ShapeRequest([]byte(`{"messages":[]}`), shared, "", ChatLimits{Answer: DefaultMaxTokens}); err == nil {
			t.Fatal("no error for a missing model")
		}
	})
	t.Run("not JSON", func(t *testing.T) {
		if _, _, err := ShapeRequest([]byte(`{"model":`), shared, "", ChatLimits{Answer: DefaultMaxTokens}); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("model named once", func(t *testing.T) {
		// The decoded map keeps "model" and drops or ignores the rest, so without this check a
		// second spelling reaches the agent, and a duplicate collapses to whichever came last.
		for _, body := range []string{
			`{"model":"m1","Model":"llama3:70b"}`,
			`{"MODEL":"llama3:70b","model":"m1"}`,
			`{"Model":"m1"}`,
			`{"model":"llama3:70b","model":"m1"}`,
			`{"model":"m1","model":"m1"}`,
			"{\"mod\\u0065l\":\"llama3:70b\",\"model\":\"m1\"}",
		} {
			_, _, err := ShapeRequest([]byte(body), shared, "", ChatLimits{Answer: DefaultMaxTokens})
			if err == nil || err.Error() != `request must name the model once, as "model"` {
				t.Errorf("%s: %v", body, err)
			}
		}
	})
	t.Run("over 1 MB", func(t *testing.T) {
		big := `{"model":"m1","messages":[{"role":"user","content":"` + strings.Repeat("x", 1<<20) + `"}]}`
		if _, _, err := ShapeRequest([]byte(big), shared, "", ChatLimits{Answer: DefaultMaxTokens}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("think off merged", func(t *testing.T) {
		if m := shape(t, `{"model":"qwen4:35b-a3b"}`); m["think"] != false {
			t.Fatalf("%v", m)
		}
		if m := shape(t, `{"model":"m1"}`); m["think"] != nil {
			t.Fatalf("model without ThinkOff: %v", m)
		}
	})
	t.Run("reasoning_effort none gets think false beside it", func(t *testing.T) {
		m := shape(t, `{"model":"qwen4:35b-a3b","reasoning_effort":"none"}`)
		if m["reasoning_effort"] != "none" || m["think"] != false {
			t.Fatalf("%v", m)
		}
	})
	t.Run("caller think kept", func(t *testing.T) {
		if m := shape(t, `{"model":"qwen4:35b-a3b","think":true}`); m["think"] != true {
			t.Fatalf("%v", m)
		}
	})
	t.Run("keys the gateway sets spelled exactly", func(t *testing.T) {
		// Ollama decodes keys as Go does: without regard to case, with Unicode folding (the Kelvin
		// sign folds to k, the long s to s), the last one winning. The re-encoded map sorts a
		// non-ASCII variant after the key the gateway set, so Ollama read the variant (probed on
		// 0.40.21: max_tokens 3 followed by a Kelvin-sign variant of 40 generated 40 tokens).
		for body, want := range map[string]string{ //nolint:gosec // G101: request bodies naming the max_tokens field, no credential
			`{"model":"m1","MAX_TOKENS":100000}`:                             `key "MAX_TOKENS" must be spelled "max_tokens"`,
			"{\"model\":\"m1\",\"max_to\\u212aens\":100000}":                 "key \"max_to\u212aens\" must be spelled \"max_tokens\"",
			"{\"model\":\"m1\",\"max_tokens\":3,\"max_to\u212aens\":100000}": "key \"max_to\u212aens\" must be spelled \"max_tokens\"",
			"{\"model\":\"m1\",\"max_completion_to\u212aens\":100000}":       "key \"max_completion_to\u212aens\" must be spelled \"max_completion_tokens\"",
			"{\"model\":\"m1\",\"stream\":true,\"\u017ftream_options\":{}}":  "key \"\u017ftream_options\" must be spelled \"stream_options\"",
			`{"model":"m1","STREAM":true}`:                                   `key "STREAM" must be spelled "stream"`,
			`{"model":"m1","N":5}`:                                           `key "N" must be spelled "n"`,
			`{"model":"qwen4:35b-a3b","Think":true}`:                         `key "Think" must be spelled "think"`,
			`{"model":"qwen4:35b-a3b","Reasoning_Effort":"none"}`:            `key "Reasoning_Effort" must be spelled "reasoning_effort"`,
			`{"model":"m1","Num_Predict":5000}`:                              `key "Num_Predict" must be spelled "num_predict"`,
			`{"model":"m1","OPTIONS":{"num_predict":5000}}`:                  `key "OPTIONS" must be spelled "options"`,
		} {
			if _, _, err := ShapeRequest([]byte(body), shared, "", ChatLimits{Answer: DefaultMaxTokens}); err == nil || err.Error() != want {
				t.Errorf("%s: %v, want %s", body, err, want)
			}
		}
		// include_usage is forced on, so its variants inside stream_options are dropped.
		m := shape(t, "{\"model\":\"m1\",\"stream\":true,\"stream_options\":{\"include_u\u017fage\":false,\"INCLUDE_USAGE\":false,\"x\":1}}")
		if so, _ := m["stream_options"].(map[string]any); len(so) != 2 || so["include_usage"] != true || so["x"] != 1.0 {
			t.Fatalf("%v", m["stream_options"])
		}
	})
}

// streamUsage runs one streamed call on a fake clock: role chunk, 250 ms, a first token in field,
// 1 s, then a usage chunk split across two frames.
func streamUsage(t *testing.T, box, field string, withUsage bool) store.Usage {
	fc := newFakeClock()
	e := newEnv(t, fc)
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)
	start := fc.Now()

	resCh := make(chan *http.Response, 1)
	go func() {
		//nolint:bodyclose // the test closes it once it comes through resCh
		resp, err := http.DefaultClient.Do(e.newRequest(t.Context(), box, "ctk_one", chatBody("m1", "q", true)))
		if err == nil {
			resCh <- resp
		}
	}()
	f := a.nextReq()
	if f.Method != "POST" || f.Path != "/v1/chat/completions" || f.Header["Authorization"] != "" {
		t.Fatalf("relayed %+v", f)
	}
	if !strings.Contains(string(f.Body), `"include_usage":true`) {
		t.Fatalf("body not shaped: %s", f.Body)
	}
	a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte(`data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"","reasoning":""}}]}` + "\n\n")})
	var resp *http.Response
	select {
	case resp = <-resCh:
	case <-time.After(5 * time.Second):
		t.Fatal("no response")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Access-Control-Allow-Origin") != "https://communitytokens.org" {
		t.Fatalf("CORS %v", resp.Header)
	}
	br := bufio.NewReader(resp.Body)
	readLine := func(want string) {
		t.Helper()
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				t.Fatalf("waiting for %q: %v", want, err)
			}
			if strings.Contains(line, want) {
				return
			}
		}
	}
	readLine(`"role"`)
	fc.Advance(250 * time.Millisecond)
	a.send(proto.Frame{T: "body", ID: f.ID, Body: []byte(`data: {"choices":[{"index":0,"delta":{"` + field + `":"Hi"}}]}` + "\n\n")})
	readLine(`"Hi"`)
	fc.Advance(time.Second)
	if withUsage {
		usage := `data: {"choices":[],"usage":{"prompt_tokens":31,"completion_tokens":78,"total_tokens":109},"timings":{"prompt_n":31}}` + "\n\n"
		a.send(proto.Frame{T: "body", ID: f.ID, Body: []byte(usage[:40])}, proto.Frame{T: "body", ID: f.ID, Body: []byte(usage[40:])})
	}
	a.send(proto.Frame{T: "body", ID: f.ID, Body: []byte("data: [DONE]\n\n")}, proto.Frame{T: "end", ID: f.ID})
	if _, err := io.ReadAll(br); err != nil {
		t.Fatal(err)
	}
	var rows []store.Usage
	waitFor(t, "ledger row", func() bool { rows, _ = e.st.ListUsage(t.Context(), box); return len(rows) == 1 })
	u := rows[0]
	if u.Box != box || u.KeyID != "k1" || u.Model != "m1" || u.Status != 200 || !u.TS.Equal(start) {
		t.Fatalf("row %+v", u)
	}
	if u.TTFTMS == nil || *u.TTFTMS != 250 || u.DurationMS != 1250 {
		t.Fatalf("ttft %v duration %d", ptr(u.TTFTMS), u.DurationMS)
	}
	return u
}

func ptr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestUsageFromStream(t *testing.T) {
	for _, field := range []string{"content", "reasoning_content", "reasoning"} {
		t.Run(field, func(t *testing.T) {
			u := streamUsage(t, "demo", field, true)
			if ptr(u.PromptTokens) != 31 || ptr(u.CompletionTokens) != 78 || u.Test {
				t.Fatalf("row %+v prompt %v completion %v", u, ptr(u.PromptTokens), ptr(u.CompletionTokens))
			}
		})
	}
}

func TestLedgerNullUsage(t *testing.T) {
	u := streamUsage(t, "test-nullusage", "content", false)
	if u.PromptTokens != nil || u.CompletionTokens != nil || !u.Test {
		t.Fatalf("row %+v prompt %v completion %v", u, ptr(u.PromptTokens), ptr(u.CompletionTokens))
	}
}

func TestUsageFromJSON(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-json"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)
	res := e.postAsync(box, "ctk_one", chatBody("m1", "q", false))
	f := a.nextReq()
	answer := `{"choices":[{"message":{"role":"assistant","content":"Hi"}}],"usage":{"prompt_tokens":9,"completion_tokens":3}}`
	a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "application/json", "Content-Length": "999"}},
		proto.Frame{T: "body", ID: f.ID, Body: []byte(answer[:20])}, proto.Frame{T: "body", ID: f.ID, Body: []byte(answer[20:])},
		proto.Frame{T: "end", ID: f.ID})
	r := recv(t, res)
	if r.status != 200 || r.body != answer {
		t.Fatalf("%d %q", r.status, r.body)
	}
	var rows []store.Usage
	waitFor(t, "ledger row", func() bool { rows, _ = e.st.ListUsage(t.Context(), box); return len(rows) == 1 })
	if u := rows[0]; ptr(u.PromptTokens) != 9 || ptr(u.CompletionTokens) != 3 || u.TTFTMS != nil || !u.Test {
		t.Fatalf("row %+v", u)
	}
}

// TestUsageCountsInRange: a count the engine reports goes into the ledger only from 0 to
// 10,000,000; outside that range the row stores none, as for a missing report.
func TestUsageCountsInRange(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-range"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1)
	seen := map[string]bool{}
	for i, tc := range []struct {
		prompt, completion string
		want               [2]any
	}{
		{"9223372036854775807", "1", [2]any{nil, 1}},
		{"-1", "5", [2]any{nil, 5}},
		{"10000000", "10000001", [2]any{10000000, nil}},
		{"0", "-9223372036854775808", [2]any{0, nil}},
	} {
		res := e.postAsync(box, "ctk_one", chatBody("m1", "q", false))
		f := a.nextReq()
		answer := `{"choices":[],"usage":{"prompt_tokens":` + tc.prompt + `,"completion_tokens":` + tc.completion + `}}`
		a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "application/json"}},
			proto.Frame{T: "body", ID: f.ID, Body: []byte(answer)}, proto.Frame{T: "end", ID: f.ID})
		if r := recv(t, res); r.status != 200 {
			t.Fatalf("call %d: %d %q", i, r.status, r.body)
		}
		var rows []store.Usage
		waitFor(t, "ledger row", func() bool { rows, _ = e.st.ListUsage(t.Context(), box); return len(rows) == i+1 })
		var u store.Usage
		for _, r := range rows { // rows within a second come back in id order: take the new one
			if !seen[r.ID] {
				u, seen[r.ID] = r, true
			}
		}
		if got := [2]any{ptr(u.PromptTokens), ptr(u.CompletionTokens)}; got != tc.want {
			t.Errorf("reported %s and %s: stored %v, want %v", tc.prompt, tc.completion, got, tc.want)
		}
	}
	if _, err := e.st.LedgerTotals(t.Context(), true); err != nil {
		t.Fatalf("totals: %v", err)
	}
}

func TestKeyLimits(t *testing.T) {
	fc := newFakeClock()
	e := newEnv(t, fc)
	if e.proxy.PerMinute != DefaultPerMinute || e.proxy.PerDay != DefaultPerDay {
		t.Fatalf("NewProxy defaults: got %d/min %d/day, want %d/min %d/day",
			e.proxy.PerMinute, e.proxy.PerDay, DefaultPerMinute, DefaultPerDay)
	}
	const box = "test-limits" // no agent: requests pass the limits and find the box offline
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	e.addKey("k2", "ctk_off", "", true)
	body := chatBody("m1", "q", true)

	for i := 1; i <= 25; i++ { // model lists do not count toward the limits
		expectError(t, e.get(box, "/v1/models", "ctk_one"), 503, "box offline")
	}
	for i := 1; i <= DefaultPerMinute; i++ {
		expectError(t, e.post(box, "ctk_one", body), 503, "box offline")
	}
	expectError(t, e.post(box, "ctk_one", body), 429, "rate limit")
	expectError(t, e.get(box, "/v1/models", "ctk_one"), 503, "box offline")
	expectError(t, e.get(box, "/v1/models", "ctk_off"), 401, "invalid key")

	// Verify the rolling 24-hour cap and 24-hour reset with a tighter PerDay so the test stays fast.
	e.proxy.PerDay = DefaultPerMinute * 2
	fc.Advance(61 * time.Second)
	for i := 1; i <= DefaultPerMinute; i++ {
		expectError(t, e.post(box, "ctk_one", body), 503, "box offline")
	}
	fc.Advance(61 * time.Second)
	expectError(t, e.post(box, "ctk_one", body), 429, "rate limit")
	fc.Advance(24 * time.Hour)
	expectError(t, e.post(box, "ctk_one", body), 503, "box offline")

	expectError(t, e.post(box, "ctk_off", body), 401, "invalid key")
	expectError(t, e.post(box, "ctk_unknown", body), 401, "invalid key")
	expectError(t, e.post(box, "", body), 401, "invalid key")
}

// TestKeyLimitsZeroRefuses: a proxy built with a per-minute or per-day limit of 0 refuses every
// counted request.
func TestKeyLimitsZeroRefuses(t *testing.T) {
	for _, tc := range []struct {
		name           string
		perMin, perDay int
	}{
		{"per day 0", DefaultPerMinute, 0},
		{"per minute 0", 0, DefaultPerDay},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, newFakeClock())
			e.proxy.PerMinute, e.proxy.PerDay = tc.perMin, tc.perDay
			const box = "test-zero"
			e.addBox(box, "tok")
			e.addKey("k1", "ctk_one", "", false)
			expectError(t, e.post(box, "ctk_one", chatBody("m1", "q", true)), 429, "rate limit")
		})
	}
}

// TestRateLimitSetting verifies admin rate-limit changes per-key limits on a live gateway within
// capTTL (2 s) without restarting, works on both per-box and unified /v1 paths, and --clear
// restores the defaults (120/min and 2000/day).
func TestRateLimitSetting(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc)
	e.enroll("sevslaptop", testCard("sevs-mbp"), "")
	e.addKey("key_consumer", "ctk_consumer", "", false)
	body := chatBody("qwen4:35b-a3b", "hi", false)

	if e.proxy.PerMinute != 120 || e.proxy.PerDay != 2000 {
		t.Fatalf("production defaults: got %d/min %d/day, want 120/min 2000/day", e.proxy.PerMinute, e.proxy.PerDay)
	}
	if out := e.mustAdmin("rate-limit", "2", "3"); out != "2/min and 3/day per key\n" {
		t.Fatalf("admin output %q", out)
	}
	fc.Advance(2 * time.Second)

	// Per-box endpoint respects the new 2/min limit.
	expectError(t, e.post("sevslaptop", "ctk_consumer", body), 503, "box offline")
	expectError(t, e.post("sevslaptop", "ctk_consumer", body), 503, "box offline")
	expectError(t, e.post("sevslaptop", "ctk_consumer", body), 429, "rate limit")

	// Next minute: 3rd request succeeds, 4th hits the 3/day limit (including on unified gateway).
	fc.Advance(61 * time.Second)
	expectError(t, e.post("sevslaptop", "ctk_consumer", body), 503, "box offline")
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Host = "gateway.communitytokens.org"
	r.Header.Set("Authorization", "Bearer ctk_consumer")
	r.Header.Set("Content-Type", "application/json")
	if got := e.serve(r); got.status != 429 || !strings.Contains(string(got.body), "rate limit") {
		t.Fatalf("unified 4th request past 3/day: got %d %s, want 429 rate limit", got.status, got.body)
	}

	// Clearing restores the default 120/min and 2000/day limits within 2 seconds.
	if out := e.mustAdmin("rate-limit", "--clear"); out != "rate limit cleared (default 120/min and 2000/day per key)\n" {
		t.Fatalf("clear output %q", out)
	}
	fc.Advance(2 * time.Second)
	expectError(t, e.post("sevslaptop", "ctk_consumer", body), 503, "box offline")
}

// TestModelKeyBeforeQueue: the gateway refuses a body that names its model in a second spelling or
// twice before the request takes a slot or a place in the queue, so with both slots busy it still
// answers at once, and the agent never sees it.
func TestModelKeyBeforeQueue(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-model-key"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, m1, proto.Model{Name: "m2"})
	busy := []<-chan result{e.postAsync(box, "ctk_one", chatBody("m1", "a", true)), e.postAsync(box, "ctk_one", chatBody("m1", "b", true))}
	held := []uint64{a.nextReq().ID, a.nextReq().ID} // both slots taken, unanswered

	for _, body := range []string{
		`{"model":"m1","Model":"m2","messages":[]}`,
		`{"MODEL":"m2","model":"m1"}`,
		`{"Model":"m1"}`,
		`{"model":"m2","model":"m1"}`,
	} {
		ch := e.postAsync(box, "ctk_one", body)
		select {
		case r := <-ch:
			expectError(t, r, 400, `request must name the model once, as "model"`)
		case <-time.After(3 * time.Second):
			t.Fatalf("%s waited for a slot", body)
		}
	}
	if q := e.hub.Queue(box); q != 0 {
		t.Fatalf("queue %d", q)
	}
	select {
	case f := <-a.reqs:
		t.Fatalf("the agent got %s", f.Body)
	case <-time.After(50 * time.Millisecond):
	}
	for _, id := range held {
		a.answer(id, "done")
	}
	for i, ch := range busy {
		if r := recv(t, ch); r.status != 200 {
			t.Fatalf("held request %d: %d %s", i, r.status, r.body)
		}
	}
}

// TestLedgerWhenTheConsumerLeaves: the proxy writes the ledger row after the relay, often after the
// consumer has gone, so the store gets the request's context without its cancellation (Proxy.st).
// A consumer who leaves mid-stream still gets a row, with 499; one who closes the connection right
// after [DONE] keeps a 200 row.
func TestLedgerWhenTheConsumerLeaves(t *testing.T) {
	const box = "sevslaptop"
	for _, tc := range []struct {
		name      string
		afterDone bool
		want      int
	}{
		{"mid-stream", false, 499},
		{"right after [DONE]", true, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, nil)
			e.addBox(box, "tok")
			e.addKey("k1", "ctk_one", "", false)
			a := e.connect(box, "tok", true, m1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			resCh := make(chan *http.Response, 1)
			go func() {
				//nolint:bodyclose // the test closes it once it comes through resCh
				resp, err := http.DefaultClient.Do(e.newRequest(ctx, box, "ctk_one", chatBody("m1", "q", true)))
				if err == nil {
					resCh <- resp
				}
			}()
			f := a.nextReq()
			a.send(proto.Frame{T: "head", ID: f.ID, Status: 200, Header: map[string]string{"Content-Type": "text/event-stream"}},
				proto.Frame{T: "body", ID: f.ID, Body: []byte(`data: {"choices":[{"index":0,"delta":{"content":"Hi"}}]}` + "\n\n")})
			var resp *http.Response
			select {
			case resp = <-resCh:
			case <-time.After(5 * time.Second):
				t.Fatal("no response")
			}
			defer func() { _ = resp.Body.Close() }()
			br := bufio.NewReader(resp.Body)
			readTo := func(want string) {
				t.Helper()
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						t.Fatalf("waiting for %q: %v", want, err)
					}
					if strings.Contains(line, want) {
						return
					}
				}
			}
			readTo(`"Hi"`)
			if tc.afterDone {
				a.send(proto.Frame{T: "body", ID: f.ID, Body: []byte("data: [DONE]\n\n")}, proto.Frame{T: "end", ID: f.ID})
				readTo("[DONE]")
				// The relay frees the box's slot once it has taken the end frame; leaving after that is
				// leaving after the answer ended, whichever frame the hub read first.
				waitFor(t, "the relay to take the end frame", func() bool { return e.hub.running(box) == 0 })
			}
			cancel() // the consumer goes away
			_ = resp.Body.Close()
			var rows []store.Usage
			waitFor(t, "the ledger row", func() bool { rows, _ = e.st.ListUsage(t.Context(), box); return len(rows) == 1 })
			if rows[0].Status != tc.want || rows[0].KeyID != "k1" || rows[0].Model != "m1" {
				t.Fatalf("ledger row %+v, want status %d", rows[0], tc.want)
			}
		})
	}
}

func TestProxyErrors(t *testing.T) {
	e := newEnv(t, nil)
	e.addBox("test-errs", "tok")
	e.addKey("k1", "ctk_one", "", false)
	e.connect("test-errs", "tok", true, m1)

	expectError(t, e.post("test-nobox", "ctk_one", chatBody("m1", "q", true)), 404, "unknown box")
	expectError(t, e.post("test-errs", "ctk_one", chatBody("other", "q", true)), 400, "model not shared: other")
	big := chatBody("m1", strings.Repeat("x", 1<<20), true)
	expectError(t, e.post("test-errs", "ctk_one", big), 413, "request too large")

	req, _ := http.NewRequestWithContext(t.Context(), "OPTIONS", e.srv.URL+"/v1/chat/completions", nil)
	req.Header.Set("X-CT-Box", "test-errs")
	req.Header.Set("Origin", "https://communitytokens.org")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "https://communitytokens.org" ||
		resp.Header.Get("Access-Control-Allow-Headers") != "Authorization, Content-Type" {
		t.Fatalf("preflight %d %v", resp.StatusCode, resp.Header)
	}

	req, _ = http.NewRequestWithContext(t.Context(), "GET", e.srv.URL+"/api/pull", nil)
	req.Header.Set("X-CT-Box", "test-errs")
	req.Header.Set("Authorization", "Bearer ctk_one")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 404 || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("other path %d %v", resp.StatusCode, resp.Header)
	}
	if rows, _ := e.st.ListUsage(t.Context(), "test-errs"); len(rows) != 0 {
		t.Fatalf("rows for requests that never reached the box: %+v", rows)
	}
}

func TestBoxFromHost(t *testing.T) {
	p := &Proxy{Domain: "communitytokens.org"}
	for host, want := range map[string]string{
		"sevslaptop.communitytokens.org":     "sevslaptop",
		"SevsLaptop.communitytokens.org:443": "sevslaptop",
		"communitytokens.org":                "",
		"a.b.communitytokens.org":            "",
		"evilcommunitytokens.org":            "",
	} {
		r, _ := http.NewRequestWithContext(t.Context(), "GET", "http://x/v1/models", nil)
		r.Host = host
		r.Header.Set("X-CT-Box", "ignored")
		if got := p.boxName(r); got != want {
			t.Errorf("%s: got %q want %q", host, got, want)
		}
	}
	r, _ := http.NewRequestWithContext(t.Context(), "GET", "http://127.0.0.1:8080/v1/models", nil)
	r.Header.Set("X-CT-Box", "test-box")
	if got := p.boxName(r); got != "test-box" {
		t.Errorf("X-CT-Box: got %q", got)
	}
}

// get sends one GET with the box header and reads the whole response.
func (e *env) get(box, path, key string) result {
	r, _ := e.getResp(box, path, key)
	return r
}

func (e *env) getResp(box, path, key string) (result, http.Header) {
	req, _ := http.NewRequestWithContext(e.t.Context(), "GET", e.srv.URL+path, nil)
	req.Header.Set("X-CT-Box", box)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return result{err: err}, nil
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return result{status: resp.StatusCode, body: string(b), err: err}, resp.Header
}

// TestRelayedContentTypes pins which content types the agent may choose: only JSON and SSE are
// served on a box name, so an agent cannot serve a page from the Foundation's domain.
func TestRelayedContentTypes(t *testing.T) {
	e := newEnv(t, nil)
	e.addBox("test-types", "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect("test-types", "tok", true, m1)
	for _, tc := range []struct{ sent, served string }{
		{"application/json", "application/json"},
		{"Application/JSON; charset=utf-8", "Application/JSON; charset=utf-8"},
		{"text/html; charset=utf-8", "application/json"},
		{"", "application/json"},
	} {
		type out struct {
			r result
			h http.Header
		}
		ch := make(chan out, 1)
		go func() {
			resp, err := http.DefaultClient.Do(e.newRequest(context.Background(), "test-types", "ctk_one", chatBody("m1", "q", false)))
			if err != nil {
				ch <- out{r: result{err: err}}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			b, err := io.ReadAll(resp.Body)
			ch <- out{result{status: resp.StatusCode, body: string(b), err: err}, resp.Header}
		}()
		f := a.nextReq()
		if f.Method != "POST" || f.Path != "/v1/chat/completions" {
			t.Fatalf("relayed %+v", f)
		}
		head := proto.Frame{T: "head", ID: f.ID, Status: 200}
		if tc.sent != "" {
			head.Header = map[string]string{"Content-Type": tc.sent}
		}
		page := `<html><body>{"choices":[]}</body></html>`
		a.send(head, proto.Frame{T: "body", ID: f.ID, Body: []byte(page)}, proto.Frame{T: "end", ID: f.ID})
		var o out
		select {
		case o = <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("no response")
		}
		if o.r.status != 200 || o.r.body != page {
			t.Fatalf("%q: %d %q", tc.sent, o.r.status, o.r.body)
		}
		if got := o.h.Get("Content-Type"); got != tc.served {
			t.Errorf("sent %q: served %q, want %q", tc.sent, got, tc.served)
		}
		if o.h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("sent %q: no nosniff", tc.sent)
		}
	}
}

// TestModelsFromCard: the gateway answers GET /v1/models from the box's latest card, listing the
// shared models in OpenAI's shape. It needs a valid key, sends nothing to the agent, takes no slot
// and writes no ledger row (ruling 6).
func TestModelsFromCard(t *testing.T) {
	e := newEnv(t, nil)
	const box = "test-list"
	e.addBox(box, "tok")
	e.addKey("k1", "ctk_one", "", false)
	a := e.connect(box, "tok", true, proto.Model{Name: "qwen4:35b-a3b", ThinkOff: json.RawMessage(`{"think":false}`)}, m1)

	// Both slots busy with chats the agent has not answered.
	var pending []<-chan result
	var ids []uint64
	for i := 0; i < 2; i++ {
		pending = append(pending, e.postAsync(box, "ctk_one", chatBody("m1", "q", true)))
		ids = append(ids, a.nextReq().ID)
	}
	r, h := e.getResp(box, "/v1/models", "ctk_one")
	want := `{"object":"list","data":[{"id":"qwen4:35b-a3b","object":"model","owned_by":"test-list"},` +
		`{"id":"m1","object":"model","owned_by":"test-list"}]}`
	if r.status != 200 || strings.TrimSpace(r.body) != want {
		t.Fatalf("models %d %s", r.status, r.body)
	}
	if h.Get("Content-Type") != "application/json" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers %v", h)
	}
	select {
	case f := <-a.reqs:
		t.Fatalf("model list relayed to the agent: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
	if n := e.hub.running(box); n != 2 {
		t.Fatalf("running %d", n)
	}
	expectError(t, e.get(box, "/v1/models", "ctk_wrong"), 401, "invalid key")
	for i, id := range ids {
		a.answer(id, "ok")
		if r := recv(t, pending[i]); r.status != 200 {
			t.Fatalf("chat %d: %d", i, r.status)
		}
	}
	waitFor(t, "ledger rows", func() bool { rows, _ := e.st.ListUsage(t.Context(), box); return len(rows) == 2 })
	pause(t.Context(), 50*time.Millisecond)
	if rows, _ := e.st.ListUsage(t.Context(), box); len(rows) != 2 {
		t.Fatalf("model list wrote a ledger row: %+v", rows)
	}
}

// TestMaxTokensSetting: admin max-tokens changes the answer cap the serving gateway applies, with
// no restart. The gateway reads the setting at most once in 2 seconds, so a chat completion adds no
// database read of its own, and a change applies to the calls and the pages within those 2 seconds.
// A value outside 1 to 32768 in the database counts as unset: the default, 4096.
func TestMaxTokensSetting(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, func(g *Gateway) {
		g.Chat = chat404
		g.proxy.PerMinute = 1000 // every call here falls in one minute of the fake clock
	})
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "")
	e.addKey("key_consumer", "ctk_consumer", "", false)
	a := e.connectCard("sevslaptop", en.token, true, &card)

	// sent is the max_tokens the agent gets for a call that asks for ask tokens (0: no limit).
	sent := func(ask int) any {
		t.Helper()
		req := map[string]any{"model": "qwen4:35b-a3b", "messages": []map[string]string{{"role": "user", "content": "hi"}}}
		if ask > 0 {
			req["max_tokens"] = ask
		}
		b, _ := json.Marshal(req)
		ch := e.postAsync("sevslaptop", "ctk_consumer", string(b))
		f := a.nextReq()
		a.answer(f.ID, "ok")
		if r := recv(t, ch); r.status != 200 {
			t.Fatalf("call: %d %s", r.status, r.body)
		}
		var got map[string]any
		if err := json.Unmarshal(f.Body, &got); err != nil {
			t.Fatal(err)
		}
		return got["max_tokens"]
	}
	// pages is max_tokens as /_/status on the box host and /api/site on the apex give it.
	pages := func() (status, site any) {
		t.Helper()
		var v [2]map[string]any
		for i, hp := range [][2]string{{"sevslaptop.communitytokens.org", "/_/status"}, {"communitytokens.org", "/api/site"}} {
			r := httptest.NewRequestWithContext(t.Context(), "GET", hp[1], nil)
			r.Host = hp[0]
			e.serve(r).want(t, 200).decode(t, &v[i])
		}
		return v[0]["max_tokens"], v[1]["max_tokens"]
	}
	check := func(when string, capped float64) {
		t.Helper()
		for _, tc := range []struct {
			ask  int
			want float64
		}{{0, capped}, {9000, capped}, {int(capped), capped}, {50, min(50, capped)}} {
			if got := sent(tc.ask); got != tc.want {
				t.Errorf("%s: a call asking for %d tokens went out with max_tokens %v, want %v", when, tc.ask, got, tc.want)
			}
		}
		if status, site := pages(); status != capped || site != capped {
			t.Errorf("%s: /_/status max_tokens %v, /api/site max_tokens %v, want %v", when, status, site, capped)
		}
	}

	check("before any admin max-tokens", 4096)
	if out := e.mustAdmin("max-tokens", "2048"); out != "2048 tokens per answer\n" {
		t.Errorf("admin output %q", out)
	}
	check("at the moment of the change, read less than 2 s ago", 4096)
	fc.Advance(2 * time.Second)
	check("2 s after the change", 2048)

	e.mustAdmin("max-tokens", "100")
	fc.Advance(2 * time.Second)
	check("2 s after max-tokens 100", 100)

	for _, bad := range []string{"32769", "0", "lots", ""} {
		if err := e.st.SetSetting(t.Context(), "max_tokens", bad); err != nil {
			t.Fatal(err)
		}
		fc.Advance(2 * time.Second)
		if got := sent(0); got != 4096.0 {
			t.Errorf("setting %q: max_tokens %v, want the default 4096", bad, got)
		}
		if status, site := pages(); status != 4096.0 || site != 4096.0 {
			t.Errorf("setting %q: /_/status %v, /api/site %v, want the default 4096", bad, status, site)
		}
	}
}

// TestShapeRequestBlocksServerSideIntegrations verifies ShapeRequest refuses vendor-specific
// server-side MCP/integration keys (including case variants) while allowing standard client-side
// OpenAI "tools" definitions to pass through.
func TestShapeRequestBlocksServerSideIntegrations(t *testing.T) {
	shared := []proto.Model{{Name: "qwen4:35b-a3b"}}
	for _, key := range []string{"integrations", "Integrations", "integration\u017f", "mcp_servers", "MCP_SERVERS", "mcp_\u017ferver\u017f"} {
		body := fmt.Sprintf(`{"model":"qwen4:35b-a3b","messages":[{"role":"user","content":"hi"}],%q:[{"type":"ephemeral_mcp"}]}`, key)
		if _, _, err := ShapeRequest([]byte(body), shared, "", ChatLimits{Answer: 4096}); err == nil || !strings.Contains(err.Error(), "not permitted") {
			t.Errorf("key %q: err %v, want not permitted", key, err)
		}
	}
	clientTools := `{"model":"qwen4:35b-a3b","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"weather"}}]}`
	shaped, model, err := ShapeRequest([]byte(clientTools), shared, "", ChatLimits{Answer: 4096})
	if err != nil || model != "qwen4:35b-a3b" || !strings.Contains(string(shaped), `"tools"`) {
		t.Fatalf("standard client-side tools must pass through: model=%q err=%v body=%s", model, err, shaped)
	}
}
