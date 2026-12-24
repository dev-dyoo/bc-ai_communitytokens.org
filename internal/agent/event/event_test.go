package event

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func intp(n int) *int { return &n }

func int64p(n int64) *int64 { return &n }

// samples holds one report of each type, with the line and the human text it is written as. The
// lines pin every field name a supervisor reads; the texts are the lines ct-agent printed before
// these reports existed, word for word.
var samples = []struct {
	ev   Event
	line string
	text string
}{
	{&Starting{Box: "sevslaptop", Server: "https://communitytokens.org", AgentVersion: "0.1.12"},
		`"box":"sevslaptop","server":"https://communitytokens.org","agent_version":"0.1.12"`, ""},
	{&EngineDetected{Engine: Engine{Name: "Ollama", Version: "0.40.21", URL: "http://127.0.0.1:11434"},
		Models: List{"qwen2.5:0.5b"}, Capabilities: nil},
		`"engine":{"name":"Ollama","version":"0.40.21","url":"http://127.0.0.1:11434"},"models":["qwen2.5:0.5b"],"capabilities":[]`, ""},
	{&EngineLost{EngineURL: "http://127.0.0.1:11434", Reason: "a call could not reach the engine"},
		`"engine_url":"http://127.0.0.1:11434","reason":"a call could not reach the engine"`, ""},
	{&Connected{Box: "sevslaptop", API: "https://sevslaptop.communitytokens.org/v1", Models: List{"a", "b"}},
		`"box":"sevslaptop","api":"https://sevslaptop.communitytokens.org/v1","models":["a","b"]`,
		"connected: sevslaptop is online at https://sevslaptop.communitytokens.org/v1, sharing a, b. Press Ctrl-C or run ct-agent stop to stop sharing."},
	{&Disconnected{Reason: "connection closed", WasConnected: true, RetryInMS: 2000, Box: "sevslaptop", Config: "/c.json"},
		`"reason":"connection closed","was_connected":true,"token_refused":false,"retry_in_ms":2000`,
		"disconnected (connection closed); reconnecting in 2s"},
	{&Disconnected{Reason: "the gateway answered 502", RetryInMS: 30000},
		`"reason":"the gateway answered 502","was_connected":false,"token_refused":false,"retry_in_ms":30000`,
		"could not connect (the gateway answered 502); reconnecting in 30s"},
	{&Disconnected{Reason: "the gateway refused the box token", TokenRefused: true, RetryInMS: 1000, Box: "sevslaptop", Config: "/c.json"},
		`"reason":"the gateway refused the box token","was_connected":false,"token_refused":true,"retry_in_ms":1000`,
		"the gateway refused the box token for sevslaptop; reading /c.json again in 1s"},
	{&Call{Endpoint: "/v1/chat/completions", Model: "qwen2.5:0.5b", Status: 200, Outcome: OutcomeCompleted,
		TokensIn: intp(7), TokensOut: intp(3), DurationMS: 412},
		`"endpoint":"/v1/chat/completions","model":"qwen2.5:0.5b","status":200,"outcome":"completed","tokens_in":7,"tokens_out":3,"duration_ms":412`, ""},
	{&Call{Endpoint: "/v1/chat/completions", Outcome: OutcomeFailed, Error: "engine unavailable", DurationMS: 3},
		`"endpoint":"/v1/chat/completions","outcome":"failed","error":"engine unavailable","duration_ms":3`, ""},
	{&ShuttingDown{Mode: ModeDrain, InFlight: 1},
		`"mode":"drain","in_flight":1`, "draining: 1 call in flight finishes first; new calls get 503 meanwhile"},
	{&ShuttingDown{Mode: ModeDrain, InFlight: 2},
		`"mode":"drain","in_flight":2`, "draining: 2 calls in flight finish first; new calls get 503 meanwhile"},
	{&ShuttingDown{Mode: ModeDrain}, `"mode":"drain","in_flight":0`, ""},
	{&ShuttingDown{Mode: ModeAbort, InFlight: 3}, `"mode":"abort","in_flight":3`, ""},
	{&Stopped{Box: "sevslaptop", Reason: ReasonStopped}, `"box":"sevslaptop","reason":"stopped"`, "stopped: sevslaptop is offline"},
	{&Stopped{Box: "sevslaptop", Reason: ReasonDrained}, `"box":"sevslaptop","reason":"drained"`, "stopped: sevslaptop is offline"},
	{&Stopped{Box: "sevslaptop", Reason: ReasonAlreadyServing, Holder: "another ct-agent run (process 41)", Config: "/c.json"},
		`"box":"sevslaptop","reason":"already_serving"`,
		"another ct-agent run (process 41) is already serving sevslaptop from /c.json and takes any new enrollment saved there, so this run ends here"},
	{&Confirm{ConfirmCode: "7KQ-M2P", ExpiresAt: "2026-12-18T21:10:00.000Z"},
		`"confirm_code":"7KQ-M2P","expires_at":"2026-12-18T21:10:00.000Z"`,
		"\nConfirmation code: 7KQ-M2P\nType it on the page and press Confirm.\nWaiting for Confirm on the page (up to 10 minutes)."},
	{&Enrolled{Box: "sevslaptop", Server: "https://communitytokens.org", API: "https://sevslaptop.communitytokens.org/v1", Config: "/c.json"},
		`"box":"sevslaptop","server":"https://communitytokens.org","api":"https://sevslaptop.communitytokens.org/v1","config":"/c.json"`,
		"\nEnrolled sevslaptop.\nAPI: https://sevslaptop.communitytokens.org/v1\nCard: https://communitytokens.org/#sevslaptop\n" +
			"Saved the box token in /c.json\nServe it with: ct-agent run"},
	{&Enrolled{Box: "sevslaptop", Server: "https://communitytokens.org", API: "https://sevslaptop.communitytokens.org/v1", Config: "/c.json",
		BoxToken: "ctt_example"},
		`"box":"sevslaptop","server":"https://communitytokens.org","api":"https://sevslaptop.communitytokens.org/v1","config":"/c.json","box_token":"ctt_example"`,
		"\nEnrolled sevslaptop.\nAPI: https://sevslaptop.communitytokens.org/v1\nCard: https://communitytokens.org/#sevslaptop\n" +
			"Saved the configuration in /c.json without the box token\nct-box-token: ctt_example\n" +
			"Serve it with: ct-agent run --token-stdin, with the box token on standard input"},
	{&Configured{Box: "sevslaptop", Config: "/c.json"}, `"box":"sevslaptop","config":"/c.json"`,
		"Updated /c.json.\nStart or restart ct-agent run to publish the updated card."},
	{&Gateways{Hub: "https://communitytokens.org", Gateways: []Gateway{
		{ID: "self", Name: "Vancouver Community Gateway", URL: "https://communitytokens.org", Status: "online", OnlineBoxes: intp(3),
			TotalBoxes: intp(4), OpenToMembers: true, RoundTripMS: int64p(41), Quickest: true},
		{ID: "frankfurt", Name: "Frankfurt Community Gateway", Location: "Frankfurt", URL: "https://frankfurt.communitytokens.org", Status: "offline"},
	}, LeftOut: []LeftOut{{ID: "other", Reason: "its address must use https"}}},
		`"hub":"https://communitytokens.org","gateways":[{"id":"self","name":"Vancouver Community Gateway","url":"https://communitytokens.org",` +
			`"status":"online","online_boxes":3,"total_boxes":4,"open_to_members":true,"round_trip_ms":41,"quickest":true},` +
			`{"id":"frankfurt","name":"Frankfurt Community Gateway","location":"Frankfurt","url":"https://frankfurt.communitytokens.org",` +
			`"status":"offline","open_to_members":false,"quickest":false}],"left_out":[{"id":"other","reason":"its address must use https"}]`,
		"Community gateways listed by https://communitytokens.org\n\n" +
			"self (the hub)\n  Vancouver Community Gateway\n  https://communitytokens.org\n  online, 3 of 4 boxes online, 41 ms, quickest from here\n\n" +
			"frankfurt\n  Frankfurt Community Gateway, Frankfurt\n  https://frankfurt.communitytokens.org\n  offline, members chosen by its steward\n\n" +
			"Left out other: its address must use https\n\n" +
			"You choose the gateway. Get a code from its own page, then run: ct-agent enroll CODE --gateway ID"},
	{&Gateways{Hub: "https://communitytokens.org"}, `"hub":"https://communitytokens.org","gateways":[],"left_out":[]`,
		"https://communitytokens.org lists no gateway."},
	{&Updated{CurrentVersion: "ct-agent 0.1.14 (abc1234)", BinaryPath: "/bin/ct-agent", SHA256: "deadbeef", Updated: false, UpToDate: true},
		`"current_version":"ct-agent 0.1.14 (abc1234)","binary_path":"/bin/ct-agent","sha256":"deadbeef","updated":false,"up_to_date":true`,
		"ct-agent 0.1.14 (abc1234) is already up to date."},
	{&Updated{CurrentVersion: "ct-agent 0.1.13 (oldrev1)", NewVersion: "ct-agent 0.1.14 (newrev2)", BinaryPath: "/bin/ct-agent", SHA256: "cafebabe", Updated: true, Restarted: true, Service: "launchd"},
		`"current_version":"ct-agent 0.1.13 (oldrev1)","new_version":"ct-agent 0.1.14 (newrev2)","binary_path":"/bin/ct-agent","sha256":"cafebabe","updated":true,"up_to_date":false,"restarted":true,"service":"launchd"`,
		"Updated ct-agent 0.1.13 (oldrev1) -> ct-agent 0.1.14 (newrev2) at /bin/ct-agent.\nRestarted launchd service."},
	{&UpdateNotice{Level: "advisory", Code: "update_available", CurrentVersion: "0.1.16", LatestVersion: "0.1.17", Message: "ct-agent 0.1.17 is available (this box runs 0.1.16)", UpdateCommand: "ct-agent update"},
		`"level":"advisory","code":"update_available","current_version":"0.1.16","latest_version":"0.1.17","message":"ct-agent 0.1.17 is available (this box runs 0.1.16)","update_command":"ct-agent update"`,
		"update available: ct-agent 0.1.17 is available (this box runs 0.1.16)\nupdate with: ct-agent update"},
	{&UpdateNotice{Level: "required", Code: "unsupported_version", CurrentVersion: "0.1.16", MinVersion: "0.2.0", Message: "ct-agent 0.1.16 is no longer supported (minimum 0.2.0). Update with: ct-agent update", UpdateCommand: "ct-agent update"},
		`"level":"required","code":"unsupported_version","current_version":"0.1.16","min_version":"0.2.0","message":"ct-agent 0.1.16 is no longer supported (minimum 0.2.0). Update with: ct-agent update","update_command":"ct-agent update"`,
		"update required: ct-agent 0.1.16 is no longer supported (minimum 0.2.0). Update with: ct-agent update"},
	{&Failure{Code: CodeEngineUnavailable, Message: "no engine answers"},
		`"error":"engine_unavailable","message":"no engine answers"`, "ct-agent: no engine answers"},
}

// TestLines: each report is one line that opens with v, type and time, carries its fields under
// their pinned names, writes an empty list as [] and leaves out the fields only its text reads.
func TestLines(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.now = func() time.Time { return time.Date(2026, 12, 18, 13, 0, 0, 5e6, time.FixedZone("PST", -8*3600)) }
	for _, s := range samples {
		buf.Reset()
		if err := w.Write(s.ev); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`{"v":1,"type":%q,"time":"2026-12-18T21:00:00.005Z",%s}`+"\n", s.ev.Type(), s.line)
		if buf.String() != want {
			t.Errorf("%T line\n got %s\nwant %s", s.ev, buf.String(), want)
		}
		if !json.Valid(buf.Bytes()) {
			t.Errorf("%T: not JSON: %s", s.ev, buf.String())
		}
	}
}

// TestText: a report's human text is the lines ct-agent printed for it before, word for word.
func TestText(t *testing.T) {
	for _, s := range samples {
		if got := s.ev.Text(); got != s.text {
			t.Errorf("%T text\n got %q\nwant %q", s.ev, got, s.text)
		}
	}
}

// TestEmptyReport: a report with no field is still one whole line.
func TestEmptyReport(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.now = func() time.Time { return time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC) }
	if err := w.Write(empty{}); err != nil {
		t.Fatal(err)
	}
	if want := `{"v":1,"type":"empty","time":"2026-12-18T21:00:00.000Z"}` + "\n"; buf.String() != want {
		t.Fatalf("got %s want %s", buf.String(), want)
	}
}

type empty struct{}

func (empty) Type() string { return "empty" }
func (empty) Text() string { return "" }

// TestWholeLines: lines written from many goroutines at once stay whole.
func TestWholeLines(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			_ = w.Write(&Call{Endpoint: "/v1/chat/completions", Outcome: OutcomeCompleted, DurationMS: int64(i)})
		})
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 50 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, l := range lines {
		if !json.Valid([]byte(l)) {
			t.Fatalf("broken line %q", l)
		}
	}
}

// TestCode: the code set nearest the cause wins, a cancelled context reads stopped, any other
// error internal, and the wrapped error stays reachable.
func TestCode(t *testing.T) {
	base := errors.New("no engine answers")
	err := WithCode(CodeEngineUnavailable, base)
	if Code(err) != CodeEngineUnavailable || err.Error() != "no engine answers" || !errors.Is(err, base) {
		t.Fatalf("WithCode: %q %q", Code(err), err)
	}
	if outer := WithCode(CodeInternal, fmt.Errorf("enroll: %w", err)); Code(outer) != CodeEngineUnavailable {
		t.Errorf("an outer code replaced the inner one: %q", Code(outer))
	}
	if WithCode(CodeUsage, nil) != nil || Code(nil) != "" {
		t.Error("nil gained a code")
	}
	if c := Code(fmt.Errorf("detecting: %w", context.Canceled)); c != CodeStopped {
		t.Errorf("a cancelled context reads %q", c)
	}
	// The code a call site gives an error that a stop caused, such as an engine read cut off by
	// Ctrl-C, gives way to stopped: a supervisor must not read its own stop as a missing engine.
	if c := Code(WithCode(CodeEngineUnavailable, fmt.Errorf("no engine answers: %w", context.Canceled))); c != CodeStopped {
		t.Errorf("a stop during an engine read reads %q", c)
	}
	if c := Code(base); c != CodeInternal {
		t.Errorf("an uncoded error reads %q", c)
	}
}

// declared reads event.go for the names a supervisor relies on: each report type's "type" and
// each error code. The test lists them from the source, so a new one cannot miss the checks.
func declared(t *testing.T) (types, codes []string) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "event.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Name.Name != "Type" || d.Recv == nil || len(d.Body.List) != 1 {
				continue
			}
			if r, ok := d.Body.List[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
				if lit, ok := r.Results[0].(*ast.BasicLit); ok {
					s, _ := strconv.Unquote(lit.Value)
					types = append(types, s)
				}
			}
		case *ast.GenDecl:
			for _, sp := range d.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok || len(vs.Names) != 1 || !strings.HasPrefix(vs.Names[0].Name, "Code") || len(vs.Values) != 1 {
					continue
				}
				if lit, ok := vs.Values[0].(*ast.BasicLit); ok {
					s, _ := strconv.Unquote(lit.Value)
					codes = append(codes, s)
				}
			}
		}
	}
	if len(types) == 0 || len(codes) == 0 {
		t.Fatal("found no report types or codes in event.go")
	}
	return types, codes
}

// TestEveryTypeSampled: every report type has a pinned line above.
func TestEveryTypeSampled(t *testing.T) {
	types, _ := declared(t)
	for _, typ := range types {
		if !slices.ContainsFunc(samples, func(s struct {
			ev   Event
			line string
			text string
		}) bool {
			return s.ev.Type() == typ
		}) {
			t.Errorf("type %q has no sample in TestLines", typ)
		}
	}
}

// TestDocsNameEveryTypeAndCode: the agent's architecture page names each type and each code, so
// the documentation follows the source.
func TestDocsNameEveryTypeAndCode(t *testing.T) {
	b, err := os.ReadFile("../../../docs/architecture/3-components-agent.md")
	if err != nil {
		t.Fatal(err)
	}
	types, codes := declared(t)
	for _, name := range append(types, codes...) {
		if !bytes.Contains(b, []byte("| `"+name+"` |")) {
			t.Errorf("docs/architecture/3-components-agent.md has no table row for `%s`", name)
		}
	}
}
