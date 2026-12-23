package gateway

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

var fuzzShared = []proto.Model{{Name: "m1"}, {Name: "qwen4:35b-a3b", ThinkOff: json.RawMessage(`{"think":false}`)},
	{Name: "enable", ThinkSwitch: proto.SwitchEnableThinking}, {Name: "variable", ThinkSwitch: proto.SwitchThinking},
	{Name: "effort", ThinkSwitch: proto.SwitchEffort}, {Name: "plain", ThinkSwitch: proto.SwitchNone}, {Name: "qwen3-8b"},
	{Name: "deepseek-r1:7b"}, {Name: "small", ThinkSwitch: proto.SwitchEnableThinking, ContextLength: 8192}}

var fuzzLimits = ChatLimits{Answer: DefaultMaxTokens, Thinking: 16384}

// FuzzShapeRequest: whatever body a consumer sends, a body ShapeRequest passes holds to the box
// limits as an engine that decodes as Go does reads it (Ollama: keys without regard to case,
// Unicode folding, the last one winning), and shaping it again changes nothing.
//
//	go test ./internal/gateway/ -run '^$' -fuzz FuzzShapeRequest -fuzztime 20s
func FuzzShapeRequest(f *testing.F) {
	for _, s := range []string{
		`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`,
		`{"model":"m1","max_tokens":5000,"max_completion_tokens":9999,"n":3}`,
		`{"model":"m1","max_tokens":50,"temperature":0.2}`,
		`{"model":"qwen4:35b-a3b","stream":true,"stream_options":{"include_usage":false,"x":1}}`,
		`{"model":"qwen4:35b-a3b","think":true}`,
		`{"model":"qwen4:35b-a3b","reasoning_effort":"none"}`,
		`{"model":"enable","think":false,"reasoning_effort":"high"}`,
		`{"model":"enable","chat_template_kwargs":{"enable_thinking":true,"custom":1}}`,
		`{"model":"enable","chat_template_kwargs":[]}`, `{"model":"variable","chat_template_kwargs":null}`,
		`{"model":"variable","reasoning":{"enabled":false,"effort":"low"}}`,
		`{"model":"effort","chat_template_kwargs":{"thinking":false},"reasoning":{"effort":"none"}}`,
		`{"model":"plain","reasoning_effort":"medium"}`, `{"model":"qwen3-8b","think":"off"}`,
		`{"model":"deepseek-r1:7b","max_tokens":700}`, `{"model":"enable","think":true,"max_completion_tokens":900}`,
		`{"model":"small","think":true,"max_tokens":700,"messages":[{"role":"user","content":"<b>hi</b>"}],"tools":[]}`,
		`{"model":"m1","num_predict":-1,"options":{"num_predict":-2,"temperature":0.1}}`,
		`{"model":"m1","Model":"llama3:70b"}`,
		`{"model":"llama3:70b","model":"m1"}`,
		"{\"mod\\u0065l\":\"llama3:70b\",\"model\":\"m1\"}",
		`{"model":"m1","MAX_TOKENS":100000}`,
		"{\"model\":\"m1\",\"max_tokens\":3,\"max_to\u212aens\":100000}",
		"{\"model\":\"m1\",\"max_completion_to\\u212aens\":100000}",
		"{\"model\":\"m1\",\"stream\":true,\"\u017ftream_options\":{\"include_usage\":false}}",
		"{\"model\":\"m1\",\"stream\":true,\"stream_options\":{\"include_u\u017fage\":false}}",
		`{"model":"m1","STREAM":true}`,
		`{"model":"m1","max_tokens":1e3}`, `{"model":"m1","max_tokens":1024.0}`, `{"model":"m1","max_tokens":"9"}`,
		`{"model":"m1","stream":"yes"}`, `{"model":"m1","options":[]}`,
		`[]`, `null`, `{"model":`, `{"model":"m1"} {"model":"m2"}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		out, model, err := ShapeRequest(body, fuzzShared, proto.EngineLlama, fuzzLimits)
		if err != nil {
			if out != nil {
				t.Fatalf("an error with a body: %v", err)
			}
			return
		}
		checkShaped(t, body, out, model)
		again, model2, err := ShapeRequest(out, fuzzShared, proto.EngineLlama, fuzzLimits)
		if err != nil || model2 != model || !bytes.Equal(again, out) {
			t.Fatalf("shaping again changed it:\n%s\n%s\n%q %v", out, again, model2, err)
		}
	})
}

// checkShaped checks a body ShapeRequest passed, as the engine and the agent will read it.
func checkShaped(t *testing.T, in, out []byte, model string) {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(out, &top); err != nil || top == nil {
		t.Fatalf("not a JSON object: %s (%v)", out, err)
	}
	if !proto.ModelKeyOnce(out) {
		t.Fatalf("the agent would refuse it: %s", out)
	}
	var engine struct { // what Ollama reads; RawMessage fields cannot fail on type
		Model               json.RawMessage `json:"model"`
		MaxTokens           json.RawMessage `json:"max_tokens"`
		MaxCompletionTokens json.RawMessage `json:"max_completion_tokens"`
		N                   json.RawMessage `json:"n"`
		Stream              json.RawMessage `json:"stream"`
		StreamOptions       json.RawMessage `json:"stream_options"`
	}
	if err := json.Unmarshal(out, &engine); err != nil {
		t.Fatal(err)
	}
	var name string
	if json.Unmarshal(engine.Model, &name) != nil || name != model ||
		!slices.ContainsFunc(fuzzShared, func(m proto.Model) bool { return m.Name == name }) {
		t.Fatalf("the engine reads model %s, ShapeRequest said %q: %s", engine.Model, model, out)
	}
	var req map[string]json.RawMessage
	_ = json.Unmarshal(in, &req)
	quiet := true // the caller said nothing about thinking
	for _, k := range []string{"think", "reasoning_effort", "reasoning", "chat_template_kwargs"} {
		_, set := req[k]
		quiet = quiet && !set
	}
	// The thinking limit is for a caller who speaks of thinking, on a model that has a switch, and
	// for a model that always thinks.
	limit := fuzzLimits.Answer
	if model == "deepseek-r1:7b" || !quiet && model != "plain" {
		limit = fuzzLimits.Thinking
	}
	if !withinCap(engine.MaxTokens, limit) {
		t.Fatalf("the engine reads max_tokens %s: %s", engine.MaxTokens, out)
	}
	if engine.MaxCompletionTokens != nil && !withinCap(engine.MaxCompletionTokens, limit) {
		t.Fatalf("the engine reads max_completion_tokens %s: %s", engine.MaxCompletionTokens, out)
	}
	if engine.N != nil && string(engine.N) != "1" {
		t.Fatalf("the engine reads n %s: %s", engine.N, out)
	}
	if stream := false; json.Unmarshal(engine.Stream, &stream) == nil && stream {
		var so struct {
			IncludeUsage json.RawMessage `json:"include_usage"`
		}
		if json.Unmarshal(engine.StreamOptions, &so) != nil || string(so.IncludeUsage) != "true" {
			t.Fatalf("a stream without its usage report: %s", out)
		}
	}
	if !quiet {
		return
	}
	for name, off := range map[string]string{"qwen4:35b-a3b": `"think":false`, "effort": `"reasoning_effort":"none"`,
		"enable": `"chat_template_kwargs":{"enable_thinking":false}`, "variable": `"chat_template_kwargs":{"thinking":false}`,
		"qwen3-8b": `"chat_template_kwargs":{"enable_thinking":false}`} {
		if model == name && !bytes.Contains(out, []byte(off)) {
			t.Fatalf("thinking left on, want %s: %s", off, out)
		}
	}
}

// meterClock ticks a millisecond each time the meter reads it.
type meterClock struct{ t time.Time }

func (c *meterClock) now() time.Time { c.t = c.t.Add(time.Millisecond); return c.t }

// FuzzMeter: the token counts the ledger stores do not depend on how the stream was cut into body
// frames, and a usage report at the end of any stream is the one counted.
//
//	go test ./internal/gateway/ -run '^$' -fuzz FuzzMeter -fuzztime 20s
func FuzzMeter(f *testing.F) {
	for _, name := range []string{"sse-qwen2.5-0.5b.txt", "sse-qwen4-35b-a3b.txt"} {
		b, err := fs.ReadFile(os.DirFS("testdata"), name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b, []byte{7, 200, 3, 0, 91}, true)
	}
	f.Add([]byte("data: {\"choices\":[{\"delta\":{\"reasoning\":\"hm\"}}]}\r\n\r\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2}}\r\n\r\n"), []byte{1, 1, 30}, true)
	f.Add([]byte("data: {\"usage\":{\"prompt_tokens\":1}}\ndata:{\"usage\":null}\ndata: [DONE]"), []byte{9}, true)
	f.Add([]byte("event: x\n: comment\ndata: {not json}\ndata: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n"), []byte{}, true)
	f.Add([]byte(`{"choices":[{"message":{"content":"Hi"}}],"usage":{"prompt_tokens":9,"completion_tokens":3}}`), []byte{20, 5}, false)
	f.Add([]byte(`{"usage":{"prompt_tokens":-1,"completion_tokens":1e3}}`), []byte{}, false)
	f.Fuzz(func(t *testing.T, data, cuts []byte, sse bool) {
		if len(data) > maxLine {
			t.Skip("a line over the limit is cut where the frames end")
		}
		// relay sets jsonBody on every application/json answer; without it the body is never read.
		whole := &meter{sse: sse, jsonBody: !sse, now: (&meterClock{}).now}
		whole.feed(data)
		pieces := &meter{sse: sse, jsonBody: !sse, now: (&meterClock{}).now}
		rest := data
		for _, c := range cuts {
			n := min(int(c), len(rest))
			pieces.feed(rest[:n])
			rest = rest[n:]
		}
		pieces.feed(rest)
		wp, wc := whole.tokens()
		pp, pc := pieces.tokens()
		if !sameCount(wp, pp) || !sameCount(wc, pc) || whole.first.IsZero() != pieces.first.IsZero() {
			t.Fatalf("whole: %v %v first %v; in pieces: %v %v first %v", ptr(wp), ptr(wc), !whole.first.IsZero(),
				ptr(pp), ptr(pc), !pieces.first.IsZero())
		}
		if !sse {
			// A JSON body's usage report reaches the parser: a plausible prompt count is read.
			var v struct {
				Usage *usageReport `json:"usage"`
			}
			if json.Unmarshal(data, &v) == nil && v.Usage != nil && plausibleCount(v.Usage.PromptTokens) != nil && wp == nil {
				t.Fatalf("a JSON body's usage report went unread: %s", data)
			}
			return
		}
		pieces.feed([]byte("\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":9}}\n"))
		if p, c := pieces.tokens(); ptr(p) != 7 || ptr(c) != 9 {
			t.Fatalf("a closing usage report read as %v %v", ptr(p), ptr(c))
		}
	})
}

func sameCount(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// TestMeterCapturedStreams: streams captured from Ollama 0.40.21 on 2026-12-11, cut into frames
// of a few sizes, give the counts the engine reported; Qwen4's first token is its first
// reasoning chunk.
func TestMeterCapturedStreams(t *testing.T) {
	for name, want := range map[string][2]int{"sse-qwen2.5-0.5b.txt": {33, 6}, "sse-qwen4-35b-a3b.txt": {26, 28}} {
		b, err := fs.ReadFile(os.DirFS("testdata"), name)
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []int{1, 7, 64, 4096, len(b)} {
			m := &meter{sse: true, now: (&meterClock{}).now}
			for rest := b; len(rest) > 0; {
				n := min(size, len(rest))
				m.feed(rest[:n])
				rest = rest[n:]
			}
			p, c := m.tokens()
			if ptr(p) != want[0] || ptr(c) != want[1] || m.first.IsZero() {
				t.Errorf("%s in frames of %d: %v prompt, %v completion, first token %v", name, size, ptr(p), ptr(c), m.first)
			}
		}
	}
}

// FuzzBaseToolChecks: whatever bytes a tool call carries, the base rules do not panic or fail, pass
// only empty arguments or one valid JSON value, and give the same answer twice.
//
//	go test ./internal/gateway/ -run '^$' -fuzz FuzzBaseToolChecks -fuzztime 20s
func FuzzBaseToolChecks(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `null`, `{"a":"b"}`, `{"a":`, `{"a":"\u202e"}`, `{"a":"\u00`, `{"a":"\`, `"\u`,
		"{\"a\":\"\x00\"}", "{\"\u202e\":1}", `[[[[[[[[[]]]]]]]]]`, `{"a":"\\u202e"}`, "\xe2\x80", "\xff\xfe",
		`{"a":"\ud800"}`, `{} {}`, strings.Repeat("[", 20000),
	} {
		f.Add([]byte(s))
	}
	checks := baseToolChecks()
	f.Fuzz(func(t *testing.T, args []byte) {
		refuse, err := runToolChecks(t.Context(), checks, "tool", args)
		if err != nil {
			t.Fatalf("a base rule failed: %v", err)
		}
		if !refuse && len(bytes.TrimSpace(args)) > 0 && !json.Valid(args) {
			t.Fatalf("passed %q, which is no JSON value", args)
		}
		if f2, _ := runToolChecks(t.Context(), checks, "tool", args); f2 != refuse {
			t.Fatalf("second answer differs: %v then %v", refuse, f2)
		}
	})
}
