package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/past5/communitytokens.org/internal/gateway"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// syncBuf collects the agent's output; the agent writes from several goroutines.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		pause(t.Context(), 5*time.Millisecond)
	}
}

// waitOut waits until the agent's output contains s.
func waitOut(t *testing.T, out *syncBuf, s string) {
	t.Helper()
	waitFor(t, fmt.Sprintf("output %q (have %q)", s, out.String()), func() bool { return strings.Contains(out.String(), s) })
}

// stubEngine is an OpenAI-compatible engine that answers Ollama's detection calls and its native
// /api/chat. It exists only in tests. A chat whose first message is "endless" streams until its
// caller goes away; one whose first message is "stall" sends nothing until its caller goes away,
// as a model still reading a long prompt does; one whose first message is "crash" answers 500 with
// Ollama's error; one whose first message is "retry-after <status> <value>" answers that status
// with that Retry-After header, on both chat paths (retryAfterAnswer). nativeChat describes the
// other words /api/chat knows.
type stubEngine struct {
	srv     *httptest.Server
	mu      sync.Mutex
	hits    []string // "METHOD /path" of every request
	auths   []string // the Authorization header of every request, in order
	bodies  [][]byte // chat request bodies
	started chan string
	aborted chan string  // chats whose caller went away before the answer ended
	version atomic.Value // the release /api/version names, a string; unset is 0.40.21
	show    atomic.Int32 // how /api/show answers: showWorks, showFails or showSlow
	plain   atomic.Bool  // no native chat: /api/chat answers 404 in plain text, as a server without it does
	numCtx  atomic.Int32 // num_ctx in Qwen4's /api/show parameters; 0 sets none, as Ollama ships it
	psCtx   atomic.Int32 // Qwen4 loaded per /api/ps with this context; 0 is not loaded
	psSmall atomic.Bool  // /api/ps leaves qwen2.5 out, as after Ollama unloaded it
	// The start check (POST /api/chat with no model): checkDrops of them have their connection
	// closed with no answer, and checkSlow of them answer after 400 ms.
	checkDrops, checkSlow atomic.Int32
	checks                atomic.Int32 // start checks seen
	// POST /api/generate, which the agent sends to keep a model loaded: gens holds each body and
	// genOpen how many /v1 chats were still open when it came. With genHold set, each answers once
	// genHold closes. genStatus, when set, is the status each answers with, with Ollama's error.
	gens      [][]byte
	genOpen   []int32
	genHold   chan struct{}
	genStatus atomic.Int32
	chatsOpen atomic.Int32 // /v1 chats whose answer has not ended
	// genClock, when set before the run starts, is the agent's clock: genAt holds its reading as
	// each POST /api/generate came.
	genClock func() time.Time
	genAt    []time.Time
}

// How the stub engine's /api/show answers.
const (
	showWorks int32 = iota
	showFails       // 500
	showSlow        // the usual answer after 400 ms: past the test's ShowWait, within detection's 2 s
)

func newStubEngine(t *testing.T) *stubEngine {
	e := &stubEngine{started: make(chan string, 64), aborted: make(chan string, 64)}
	m := http.NewServeMux()
	m.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		v, _ := e.version.Load().(string)
		_, _ = io.WriteString(w, `{"version":"`+cmp.Or(v, "0.40.21")+`"}`)
	})
	m.HandleFunc("GET /api/tags", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"models":[
{"name":"qwen4:35b-a3b","details":{"parameter_size":"56.8B","quantization_level":"nvfp4"}},
{"name":"qwen2.5:0.5b","details":{"parameter_size":"494.03M","quantization_level":"Q4_K_M"}}]}`)
	})
	m.HandleFunc("POST /api/show", func(w http.ResponseWriter, r *http.Request) {
		switch e.show.Load() {
		case showFails:
			http.Error(w, `{"error":"busy"}`, http.StatusInternalServerError)
			return
		case showSlow:
			select {
			case <-time.After(400 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Model {
		case "qwen4:35b-a3b":
			params := "temperature                    1"
			if n := e.numCtx.Load(); n > 0 {
				params += fmt.Sprintf("\nnum_ctx                        %d", n)
			}
			_, _ = fmt.Fprintf(w, `{"model_info":{"qwen3moe.context_length":1048576},"parameters":%q,"capabilities":["completion","vision","tools","thinking"]}`, params)
		case "qwen2.5:0.5b":
			_, _ = io.WriteString(w, `{"model_info":{"qwen2.context_length":32768},"capabilities":["completion","tools"]}`)
		default:
			http.Error(w, `{"error":"model not found"}`, 404)
		}
	})
	m.HandleFunc("GET /api/ps", func(w http.ResponseWriter, r *http.Request) { // qwen2.5 loaded unless psSmall; Qwen4 per psCtx
		var loaded []string
		if !e.psSmall.Load() {
			loaded = append(loaded, `{"name":"qwen2.5:0.5b","model":"qwen2.5:0.5b","context_length":4096}`)
		}
		if n := e.psCtx.Load(); n > 0 {
			loaded = append(loaded, fmt.Sprintf(`{"name":"qwen4:35b-a3b","model":"qwen4:35b-a3b","context_length":%d}`, n))
		}
		_, _ = io.WriteString(w, `{"models":[`+strings.Join(loaded, ",")+`]}`)
	})
	m.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[
{"id":"qwen4:35b-a3b","object":"model","created":1782096515,"owned_by":"library"},
{"id":"qwen2.5:0.5b","object":"model","created":1782086785,"owned_by":"library"},
{"id":"llama3.2:3b","object":"model","created":1782086000,"owned_by":"library"}]}`)
	})
	m.HandleFunc("POST /v1/chat/completions", e.chat)
	m.HandleFunc("POST /v1/images/generations", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"created":1,"data":[{"b64_json":"aW1hZ2U="}]}`)
	})
	m.HandleFunc("POST /v1/audio/transcriptions", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"a cedar by the sea"}`)
	})
	m.HandleFunc("POST /api/chat", e.nativeChat)
	m.HandleFunc("POST /api/generate", e.generate)
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.hits = append(e.hits, r.Method+" "+r.URL.Path)
		e.auths = append(e.auths, r.Header.Get("Authorization"))
		e.mu.Unlock()
		m.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		e.srv.CloseClientConnections()
		e.srv.Close()
	})
	return e
}

// stubChatAnswer is the stub's /v1 answer to a chat that is not streamed, for the model it names.
const stubChatAnswer = `{"id":"c1","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"hello from the stub"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`

// The stub's tool call, for a chat whose first message is "toolcall": in the OpenAI shape Ollama's
// /v1 writes (openai.ToToolCalls: id, index, type, and the arguments as a JSON string), and in the
// native shape /api/chat answers with (an id, function.index, and the arguments as an object).
// The arguments' keys are out of alphabetical order, as a model may write them.
const (
	stubToolCallV1     = `{"id":"call_abc","index":0,"type":"function","function":{"name":"get_weather","arguments":"{\"units\":\"celsius\",\"city\":\"Tokyo\"}"}}`
	stubToolCallNative = `{"id":"call_abc","function":{"index":0,"name":"get_weather","arguments":{"units":"celsius","city":"Tokyo"}}}`
)

// toolCallV1 answers a /v1 chat whose first message is "toolcall" as Ollama's /v1 does
// (middleware.ChatWriter): one tool call, finish_reason "tool_calls", and when streamed a chunk
// with the role, empty content and the call, a finish chunk, the usage chunk and [DONE].
func toolCallV1(w http.ResponseWriter, model string, stream bool) {
	head := fmt.Sprintf(`"id":"chatcmpl-1","created":1,"model":%q,"system_fingerprint":"fp_ollama"`, model)
	usage := `"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}`
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{%s,"object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"","tool_calls":[%s]},"finish_reason":"tool_calls"}],%s}`,
			head, stubToolCallV1, usage)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: {%s,\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\",\"tool_calls\":[%s]},\"finish_reason\":null}]}\n\n",
		head, stubToolCallV1)
	_, _ = fmt.Fprintf(w, "data: {%s,\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n", head)
	_, _ = fmt.Fprintf(w, "data: {%s,\"object\":\"chat.completion.chunk\",\"choices\":[],%s}\n\n", head, usage)
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

func (e *stubEngine) chat(w http.ResponseWriter, r *http.Request) {
	e.chatsOpen.Add(1)
	defer e.chatsOpen.Add(-1)
	body, _ := io.ReadAll(r.Body)
	e.mu.Lock()
	e.bodies = append(e.bodies, body)
	e.mu.Unlock()
	var req struct {
		Model    string
		Stream   bool
		Messages []struct{ Content string }
	}
	_ = json.Unmarshal(body, &req)
	content := ""
	if len(req.Messages) > 0 {
		content = req.Messages[0].Content
	}
	e.started <- content
	if content == "stall" {
		<-r.Context().Done()
		e.aborted <- content
		return
	}
	if retryAfterAnswer(w, content) {
		return
	}
	if content == "crash" { // Ollama's OpenAI-compatible error for a model runner that stopped
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"llama runner process has terminated","type":"api_error","param":null,"code":null}}`)
		return
	}
	if content == "toolcall" {
		toolCallV1(w, req.Model, req.Stream)
		return
	}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, stubChatAnswer, req.Model)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	f, ok := w.(http.Flusher)
	if !ok {
		panic("the test server's ResponseWriter cannot flush")
	}
	for i := 0; content == "endless" || i < 3; i++ {
		select {
		case <-r.Context().Done():
			e.aborted <- content
			return
		case <-time.After(20 * time.Millisecond):
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"tok%d \"}}]}\n\n", i)
		f.Flush()
	}
	_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3,\"total_tokens\":10}}\n\n")
	f.Flush()
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// nativeChat is Ollama's /api/chat, in the shapes Ollama 0.40.21 answers with: NDJSON lines with
// message.content, then a done line with done_reason and the token counts; one JSON object when
// not streamed; {"error": ...} with a status for a refused call. By first message: "endless" and
// "stall" as for /v1; "long" stops at options.num_predict with done_reason "length"; "tagged" and
// "split" open with "</think>" tags, whole or in pieces, as Qwen4 sometimes does with thinking off;
// "blank" opens with an empty "<think></think>" block in pieces, as Qwen-family models also do;
// "ponder" sends thinking first; "nocounts" ends with a done line without its token counts; "wide"
// sends a line of 40 KiB; "unicode" sends text beyond ASCII, and "halves" sends it with each line
// in two writes cut inside a character; "missing" answers 404 and "crash" 500 with Ollama's error body;
// "garbled" answers 502 with a body that is not JSON; "midfail" sends an error line after one
// token; "cut" ends the answer without its done line. Tool calls come in Ollama's native shape
// (docs/api.md, "Chat request (Streaming with tools)"): "toolcall" answers stubToolCallNative,
// with empty content, then a done line with done_reason "stop"; "toolcut" answers the same call,
// then a done line with done_reason "length"; "toolcalls" answers two calls with no id and no
// index, as Ollama's API documentation shows them, in a line each when streamed. A chat whose
// last message has the role "tool" gets "It is 11 degrees." in two words.
// Anything else gets "tok0 tok1 tok2 ".
// retryAfterAnswer answers a chat whose first message is "retry-after <status> <value>" with that
// status, a Retry-After header holding value, and an engine error body, and reports whether it did.
func retryAfterAnswer(w http.ResponseWriter, content string) bool {
	rest, ok := strings.CutPrefix(content, "retry-after ")
	if !ok {
		return false
	}
	code, value, _ := strings.Cut(rest, " ")
	status, err := strconv.Atoi(code)
	if err != nil {
		panic("retry-after needs a status: " + content)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", value)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"error":"server busy, please try again later"}`)
	return true
}

func (e *stubEngine) nativeChat(w http.ResponseWriter, r *http.Request) {
	if e.plain.Load() {
		http.NotFound(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var named struct{ Model string }
	if err := json.Unmarshal(body, &named); err != nil || named.Model == "" { // as Ollama 0.40.21 answers, loading nothing
		e.checks.Add(1)
		if e.checkDrops.Add(-1) >= 0 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				panic("the test server's ResponseWriter cannot hijack")
			}
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
			return
		}
		if e.checkSlow.Add(-1) >= 0 {
			select {
			case <-time.After(400 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"model is required"}`)
		return
	}
	e.mu.Lock()
	e.bodies = append(e.bodies, body)
	e.mu.Unlock()
	var req struct {
		Model    string
		Stream   bool
		Messages []struct{ Role, Content string }
		Options  struct {
			NumPredict int `json:"num_predict"`
		}
	}
	_ = json.Unmarshal(body, &req)
	content := ""
	if len(req.Messages) > 0 {
		content = req.Messages[0].Content
		if req.Messages[len(req.Messages)-1].Role == "tool" {
			content = "toolresult"
		}
	}
	e.started <- content
	if retryAfterAnswer(w, content) {
		return
	}
	line := func(v map[string]any) []byte {
		v["model"], v["created_at"] = req.Model, "2026-12-11T10:00:00Z"
		b, _ := json.Marshal(v)
		return append(b, '\n')
	}
	msg := func(content, thinking string) map[string]any {
		m := map[string]any{"role": "assistant", "content": content}
		if thinking != "" {
			m["thinking"] = thinking
		}
		return map[string]any{"message": m, "done": false}
	}
	final := func(reason string, eval int) map[string]any {
		v := map[string]any{"message": map[string]any{"role": "assistant", "content": ""}, "done": true, "done_reason": reason,
			"total_duration": 100, "prompt_eval_count": 7, "eval_count": eval}
		if content == "nocounts" { // a done line with no counts: the answer has no usage report
			delete(v, "prompt_eval_count")
			delete(v, "eval_count")
		}
		return v
	}
	switch content {
	case "stall":
		<-r.Context().Done()
		e.aborted <- content
		return
	case "missing":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, `{"error":"model '%s' not found"}`, req.Model)
		return
	case "crash":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"llama runner process has terminated"}`)
		return
	case "garbled":
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "<html>bad gateway</html>")
		return
	case "toolcall", "toolcut", "toolcalls":
		calls := []json.RawMessage{json.RawMessage(stubToolCallNative)}
		if content == "toolcalls" {
			calls = []json.RawMessage{json.RawMessage(`{"function":{"name":"get_weather","arguments":{"city":"Paris, FR"}}}`),
				json.RawMessage(`{"function":{"name":"get_time","arguments":{}}}`)}
		}
		reason := "stop"
		if content == "toolcut" {
			reason = "length"
		}
		call := func(cs ...json.RawMessage) map[string]any {
			return map[string]any{"message": map[string]any{"role": "assistant", "content": "", "tool_calls": cs}, "done": false}
		}
		if !req.Stream {
			v := final(reason, 3)
			v["message"] = call(calls...)["message"]
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(line(v))
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		for _, c := range calls {
			_, _ = w.Write(line(call(c)))
		}
		_, _ = w.Write(line(final(reason, 3)))
		return
	}
	words := []string{"tok0 ", "tok1 ", "tok2 "}
	reason := "stop"
	switch content {
	case "tagged":
		words = []string{"</think>", "</think>", "\n\n", "Hello", " there"}
	case "split":
		words = []string{"</", "think", ">", " Hi"}
	case "blank":
		words = []string{"<think>", "\n\n</th", "ink>\n\n", "Hello"}
	case "long":
		words, reason = nil, "length"
		for i := 0; i < req.Options.NumPredict; i++ {
			words = append(words, fmt.Sprintf("w%d ", i))
		}
	case "wide":
		words = []string{strings.Repeat("wide ", 8<<10) + "end"} // one line of 40 KiB
	case "unicode", "halves":
		words = []string{"Café ", "日本語 ", "🌲 ", "<b>&</b>"}
	case "toolresult":
		words = []string{"It is ", "11 degrees."}
	}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		v := final(reason, len(words))
		message := map[string]any{"role": "assistant", "content": strings.Join(words, "")}
		if content == "ponder" {
			message["thinking"] = "Hmm."
		}
		v["message"] = message
		_, _ = w.Write(line(v))
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	f, ok := w.(http.Flusher)
	if !ok {
		panic("the test server's ResponseWriter cannot flush")
	}
	if content == "ponder" {
		_, _ = w.Write(line(msg("", "Hmm.")))
		f.Flush()
	}
	for i := 0; content == "endless" || i < len(words); i++ {
		select {
		case <-r.Context().Done():
			e.aborted <- content
			return
		case <-time.After(5 * time.Millisecond):
		}
		word := fmt.Sprintf("tok%d ", i)
		if i < len(words) {
			word = words[i]
		}
		b := line(msg(word, ""))
		if content == "halves" { // each line in two writes, cut inside a character where there is one
			cut := len(b) / 2
			if j := bytes.IndexFunc(b, func(r rune) bool { return r > 127 }); j >= 0 {
				cut = j + 1
			}
			_, _ = w.Write(b[:cut])
			f.Flush()
			pause(context.WithoutCancel(r.Context()), 10*time.Millisecond)
			b = b[cut:]
		}
		_, _ = w.Write(b)
		f.Flush()
		switch content {
		case "midfail":
			_, _ = w.Write([]byte(`{"error":"an error was encountered while running the model"}` + "\n"))
			return
		case "cut":
			return
		}
	}
	_, _ = w.Write(line(final(reason, len(words))))
}

// generate is Ollama's POST /api/generate as Ollama's server answers a call with no prompt: it
// loads the model, or keeps it loaded, for the call's keep_alive, and answers one JSON object with
// done_reason "load". It records the body, and how many /v1 chats were still open when it came.
// With genHold set it answers once genHold closes; with genStatus set it answers that status and
// Ollama's error.
func (e *stubEngine) generate(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	e.mu.Lock()
	e.gens = append(e.gens, body)
	e.genOpen = append(e.genOpen, e.chatsOpen.Load())
	if e.genClock != nil {
		e.genAt = append(e.genAt, e.genClock())
	}
	hold := e.genHold
	e.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if s := e.genStatus.Load(); s != 0 {
		w.WriteHeader(int(s))
		_, _ = io.WriteString(w, `{"error":"llama runner process has terminated"}`)
		return
	}
	var req struct{ Model string }
	_ = json.Unmarshal(body, &req)
	_, _ = fmt.Fprintf(w, `{"model":%q,"created_at":"2026-12-18T10:00:00Z","response":"","done":true,"done_reason":"load"}`, req.Model)
}

// genList is the bodies of the POST /api/generate calls the engine got, decoded.
func (e *stubEngine) genList(t *testing.T) []map[string]any {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]map[string]any, 0, len(e.gens))
	for _, b := range e.gens {
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("POST /api/generate body %q: %v", b, err)
		}
		out = append(out, m)
	}
	return out
}

// waitGens waits until the engine has got n POST /api/generate calls and returns their bodies.
func (e *stubEngine) waitGens(t *testing.T, n int) []map[string]any {
	t.Helper()
	waitFor(t, fmt.Sprintf("%d POST /api/generate", n), func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return len(e.gens) >= n
	})
	return e.genList(t)
}

// count is how many requests the engine saw for "METHOD /path".
func (e *stubEngine) count(hit string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, h := range e.hits {
		if h == hit {
			n++
		}
	}
	return n
}

func (e *stubEngine) hitList() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.hits...)
}

// waitStarted waits for a chat with this first message to reach the engine.
func (e *stubEngine) waitStarted(t *testing.T, content string) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case c := <-e.started:
			if c == content {
				return
			}
		case <-timeout:
			t.Fatalf("chat %q never reached the engine", content)
		}
	}
}

// waitStartedAll waits for chats with each of these first messages to reach the engine.
func (e *stubEngine) waitStartedAll(t *testing.T, contents ...string) {
	t.Helper()
	want := map[string]bool{}
	for _, c := range contents {
		want[c] = true
	}
	timeout := time.After(5 * time.Second)
	for len(want) > 0 {
		select {
		case c := <-e.started:
			delete(want, c)
		case <-timeout:
			t.Fatalf("chats %v never reached the engine", want)
		}
	}
}

// waitAborted waits up to 2 s for the engine to see the callers of these chats go away.
func (e *stubEngine) waitAborted(t *testing.T, contents ...string) {
	t.Helper()
	want := map[string]bool{}
	for _, c := range contents {
		want[c] = true
	}
	timeout := time.After(2 * time.Second)
	for len(want) > 0 {
		select {
		case c := <-e.aborted:
			delete(want, c)
		case <-timeout:
			t.Fatalf("the engine kept generating %v", want)
		}
	}
}

// fakeGateway speaks the agent side of the relay protocol and lets a test drive it frame by frame.
type fakeGateway struct {
	t       *testing.T
	srv     *httptest.Server
	conns   chan *gwConn
	refuse  atomic.Int32 // dials still to answer with 503
	revoked sync.Map     // Authorization headers to answer with 401, as a replaced or released token gets
	dials   atomic.Int32
	silent  atomic.Bool // never answer the agent's pings
	auth    chan string

	mu  sync.Mutex
	all []*websocket.Conn
}

type gwConn struct {
	t      *testing.T
	ws     *websocket.Conn
	c      *proto.Codec
	hello  proto.Frame
	frames chan proto.Frame // everything after hello except pings, loaded and avail frames
	loaded chan []string    // the models each loaded frame names
	avails chan proto.Frame // the avail frames
	pings  atomic.Int32
	done   chan struct{} // closed when the connection ends
	ended  error         // what ended the gateway's read; set before done closes
}

func newFakeGateway(t *testing.T) *fakeGateway {
	g := &fakeGateway{t: t, conns: make(chan *gwConn, 16), auth: make(chan string, 64)}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/connect" {
			http.NotFound(w, r)
			return
		}
		g.dials.Add(1)
		select {
		case g.auth <- r.Header.Get("Authorization"):
		default:
		}
		if g.refuse.Load() > 0 {
			g.refuse.Add(-1)
			http.Error(w, "gateway down", http.StatusServiceUnavailable)
			return
		}
		if _, ok := g.revoked.Load(r.Header.Get("Authorization")); ok {
			http.Error(w, "unknown box token", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ws.SetReadLimit(4 << 20)
		g.mu.Lock()
		g.all = append(g.all, ws)
		g.mu.Unlock()
		c := &gwConn{t: t, ws: ws, c: proto.NewCodec(ws), frames: make(chan proto.Frame, 1024), loaded: make(chan []string, 256), avails: make(chan proto.Frame, 16),
			done: make(chan struct{})}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		hello, err := c.c.Recv(ctx)
		if err != nil || hello.T != "hello" {
			_ = ws.CloseNow()
			return
		}
		c.hello = hello
		if err := c.c.Send(ctx, proto.Frame{T: "welcome", Header: map[string]string{"box": "sevslaptop"}}); err != nil {
			_ = ws.CloseNow()
			return
		}
		g.conns <- c
		c.read(r.Context(), g)
	}))
	t.Cleanup(func() {
		g.mu.Lock()
		for _, ws := range g.all {
			_ = ws.CloseNow()
		}
		g.mu.Unlock()
		g.srv.Close()
	})
	return g
}

func (c *gwConn) read(ctx context.Context, g *fakeGateway) {
	defer close(c.done)
	for {
		f, err := c.c.Recv(ctx)
		if err != nil {
			c.ended = err
			return
		}
		if f.T == "ping" {
			c.pings.Add(1)
			if !g.silent.Load() {
				c.sendOn(ctx, proto.Frame{T: "pong"})
			}
			continue
		}
		if f.T == "loaded" {
			c.loaded <- f.Loaded
			continue
		}
		if f.T == "avail" {
			c.avails <- f
			continue
		}
		c.frames <- f
	}
}

// next waits for the agent's next connection, after its hello.
func (g *fakeGateway) next(t *testing.T) *gwConn {
	t.Helper()
	select {
	case c := <-g.conns:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("the agent did not connect")
	}
	return nil
}

func (c *gwConn) send(f proto.Frame) { c.sendOn(c.t.Context(), f) }

func (c *gwConn) sendOn(ctx context.Context, f proto.Frame) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = c.c.Send(ctx, f)
}

type answer struct {
	head   proto.Frame
	bodies [][]byte
	last   proto.Frame // end or error
}

func (a answer) body() string { return string(bytes.Join(a.bodies, nil)) }

// do relays one request to the agent and waits for its whole answer.
func (c *gwConn) do(id uint64, method, path, body string) answer {
	c.t.Helper()
	c.send(proto.Frame{T: "req", ID: id, Method: method, Path: path, Body: []byte(body),
		Header: map[string]string{"Content-Type": "application/json"}})
	return c.collect(id)
}

// collect gathers the frames for id until end or error. Frames for other ids are dropped.
func (c *gwConn) collect(id uint64) answer {
	c.t.Helper()
	var a answer
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f := <-c.frames:
			if f.ID != id {
				continue
			}
			switch f.T {
			case "head":
				a.head = f
			case "body":
				a.bodies = append(a.bodies, f.Body)
			case "end", "error":
				a.last = f
				return a
			}
		case <-timeout:
			c.t.Fatalf("no answer for request %d (so far %+v)", id, a)
		}
	}
}

// waitHead waits for the head of request id.
func (c *gwConn) waitHead(id uint64) proto.Frame {
	c.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f := <-c.frames:
			if f.ID == id && f.T == "head" {
				return f
			}
		case <-timeout:
			c.t.Fatalf("no head for request %d", id)
		}
	}
}

var testHardware = proto.Hardware{Chip: "Apple M4 Max", MemoryGB: 48, GPU: "Apple M4 Max", GPUCores: 40, OS: "macOS 26.1", Arch: "arm64"}

// newTestEnv is an agent environment with this machine's hardware and hostname stood in for, its
// configuration in a temporary folder, and engineURL as the engine enroll finds.
func newTestEnv(t *testing.T, engineURL string) (Env, *syncBuf) {
	out := &syncBuf{}
	return Env{
		ConfigPath: filepath.Join(t.TempDir(), ".communitytokens", "config.json"),
		Out:        out,
		EngineURL:  engineURL,
		Hardware:   func(context.Context) (proto.Hardware, error) { return testHardware, nil },
		Hostname:   func() string { return "sevs-mbp" },
		PollEvery:  10 * time.Millisecond,
	}, out
}

func saveTestConfig(t *testing.T, env Env, server, engineURL string, models ...string) {
	t.Helper()
	if err := SaveConfig(env.ConfigPath, Config{Server: server, Box: "sevslaptop", Token: "ctt_test",
		Models: models, EngineBaseURL: engineURL}); err != nil {
		t.Fatal(err)
	}
}

// startRun runs the agent until the test ends or stop is called; stop returns Run's error.
func startRun(t *testing.T, env Env) (stop func() error) {
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- Run(ctx, env) }()
	var once sync.Once
	var err error
	stop = func() error {
		once.Do(func() {
			cancel()
			select {
			case err = <-errc:
			case <-time.After(10 * time.Second):
				t.Error("Run did not return")
			}
		})
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

func chatJSON(model, content string, stream bool) string {
	return fmt.Sprintf(`{"model":%q,"stream":%v,"messages":[{"role":"user","content":%q}],"max_tokens":64}`, model, stream, content)
}

const onceMsg = `request must name the model once, as "model"`

// TestRejectsUnsharedModel: a chat for a model the producer did not share gets 400 from the
// agent, and the engine never sees it.
func TestRejectsUnsharedModel(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen2.5:0.5b")
	startRun(t, env)
	c := gw.next(t)
	if ms := c.hello.Card.Models; len(ms) != 1 || ms[0].Name != "qwen2.5:0.5b" || len(ms[0].ThinkOff) != 0 ||
		ms[0].ContextLength != 4096 || ms[0].ContextLabel != "served" {
		t.Fatalf("card models %+v", ms)
	}

	for i, tc := range []struct{ body, msg string }{
		{chatJSON("qwen4:35b-a3b", "hi", false), "model not shared: qwen4:35b-a3b"},
		{chatJSON("llama3.2:3b", "hi", true), "model not shared: llama3.2:3b"},
		{`{"messages":[{"role":"user","content":"hi"}]}`, "model is required"},
		{`["qwen2.5:0.5b"]`, "request body must be a JSON object"},
		{`not json`, "request body must be a JSON object"},
		// Ollama decodes keys without regard to case and keeps the last value, so a second spelling
		// of model, or model twice, could run a model the check never saw.
		{`{"model":"qwen2.5:0.5b","Model":"llama3.2:3b","messages":[{"role":"user","content":"hi"}]}`, onceMsg},
		{`{"MODEL":"llama3.2:3b","model":"qwen2.5:0.5b","messages":[]}`, onceMsg},
		{`{"model":"qwen2.5:0.5b","mODEL":"llama3.2:3b"}`, onceMsg},
		{`{"Model":"qwen2.5:0.5b","messages":[]}`, onceMsg},
		{`{"model":"llama3.2:3b","model":"qwen2.5:0.5b","messages":[]}`, onceMsg},
		{`{"model":"qwen2.5:0.5b","model":"qwen2.5:0.5b"}`, onceMsg},
		{`{"model":"qwen2.5:0.5b"} {"model":"llama3.2:3b"}`, "request body must be a JSON object"},
	} {
		a := c.do(uint64(i+1), "POST", "/v1/chat/completions", tc.body)
		if a.head.Status != 400 || a.last.T != "end" {
			t.Errorf("%s: head %+v body %q last %+v", tc.body, a.head, a.body(), a.last)
		}
		var e struct { // the message itself, decoded: it may hold JSON-escaped quotes
			Error struct{ Message string }
		}
		if err := json.Unmarshal([]byte(a.body()), &e); err != nil || e.Error.Message != tc.msg {
			t.Errorf("%s: error body %q", tc.body, a.body())
		}
	}
	if n := eng.count("POST /v1/chat/completions"); n != 0 {
		t.Fatalf("the engine saw %d chats", n)
	}
	// The shared model passes.
	if a := c.do(9, "POST", "/v1/chat/completions", chatJSON("qwen2.5:0.5b", "hi", false)); a.head.Status != 200 {
		t.Fatalf("shared model: %+v %q", a.head, a.body())
	}
}

// TestOnlyAllowedPaths: the agent forwards GET /v1/models and POST /v1/chat/completions and
// answers 404 to everything else without calling the engine.
func TestOnlyAllowedPaths(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	env.KeepAlive = DefaultKeepAlive
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	startRun(t, env)
	c := gw.next(t)
	if ms := c.hello.Card.Models; len(ms) != 1 || string(ms[0].ThinkOff) != `{"think":false}` ||
		ms[0].ContextLength != 1048576 || ms[0].ContextLabel != "model maximum" { // not loaded, and no num_ctx of its own
		t.Fatalf("card models %+v: Qwen4 thinks, so its card turns thinking off", ms)
	}
	before := eng.hitList()

	if a := c.do(1, "GET", "/v1/models", ""); a.head.Status != 200 || a.last.T != "end" {
		t.Fatalf("models: %+v %q", a.head, a.body())
	}
	if a := c.do(2, "POST", "/v1/chat/completions", chatJSON("qwen4:35b-a3b", "hi", false)); a.head.Status != 200 ||
		!strings.Contains(a.body(), "tok0 tok1 tok2") {
		t.Fatalf("chat: %+v %q", a.head, a.body())
	}
	if got := eng.lastBody(t); !reflect.DeepEqual(got, map[string]any{"model": "qwen4:35b-a3b", "stream": false, "think": false,
		"keep_alive": "30m0s", "messages": []any{map[string]any{"role": "user", "content": "hi"}},
		"options": map[string]any{"num_predict": 64.0}}) {
		t.Fatalf("Ollama got %v", got)
	}
	id := uint64(3)
	for _, r := range [][2]string{
		{"POST", "/api/pull"}, {"DELETE", "/api/delete"}, {"POST", "/v1/embeddings"}, {"POST", "/api/generate"},
		{"POST", "/api/chat"}, {"GET", "/api/tags"}, {"POST", "/api/show"}, {"GET", "/v1/chat/completions"},
		{"POST", "/v1/models"}, {"POST", "/v1/completions"}, {"POST", "/v1/chat/completions/../../api/pull"},
		{"POST", "/v1/../api/pull"}, {"POST", "//v1/chat/completions"}, {"POST", "/V1/CHAT/COMPLETIONS"},
		{"POST", "/v1/chat/completions?x=1"}, {"POST", ""},
	} {
		a := c.do(id, r[0], r[1], `{"model":"qwen4:35b-a3b","name":"qwen4:35b-a3b"}`)
		if a.head.Status != 404 || a.last.T != "end" || !strings.Contains(a.body(), "not found") {
			t.Errorf("%s %s: head %+v body %q", r[0], r[1], a.head, a.body())
		}
		id++
	}
	after := withoutLoadedReads(eng.hitList()[len(before):])
	// Qwen4's chat goes to Ollama's native chat, with thinking off.
	if want := []string{"GET /v1/models", "POST /api/chat"}; !reflect.DeepEqual(after, want) {
		t.Fatalf("the engine saw %q, want %q", after, want)
	}
}

// TestModelsListFiltered: the engine's model list goes out with the shared models only.
func TestModelsListFiltered(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	startRun(t, env)
	c := gw.next(t)
	a := c.do(1, "GET", "/v1/models", "")
	if a.head.Status != 200 || !strings.HasPrefix(a.head.Header["Content-Type"], "application/json") {
		t.Fatalf("head %+v", a.head)
	}
	var list struct {
		Object string
		Data   []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
			Created int64  `json:"created"`
		}
	}
	if err := json.Unmarshal([]byte(a.body()), &list); err != nil {
		t.Fatalf("%q: %v", a.body(), err)
	}
	if list.Object != "list" || len(list.Data) != 1 || list.Data[0].ID != "qwen4:35b-a3b" ||
		list.Data[0].OwnedBy != "library" || list.Data[0].Created != 1782096515 {
		t.Fatalf("list %+v", list)
	}
	if strings.Contains(a.body(), "qwen2.5") || strings.Contains(a.body(), "llama") {
		t.Fatalf("unshared models listed: %s", a.body())
	}
}

// TestRelaysRetryAfter (#298): an engine's Retry-After in whole seconds reaches the gateway on a
// 503 or a 429, through the /v1 passthrough (qwen2.5) and Ollama's native chat (Qwen4). A date,
// a value that is not whole seconds, or another status leaves it out.
func TestRelaysRetryAfter(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen2.5:0.5b", "qwen4:35b-a3b")
	startRun(t, env)
	c := gw.next(t)
	id := uint64(1)
	for _, model := range []string{"qwen2.5:0.5b", "qwen4:35b-a3b"} {
		for _, tc := range []struct {
			status      int
			value, want string
		}{
			{503, "600", "600"},
			{429, "30", "30"},
			{503, "0", "0"},
			{503, "Wed, 23 Dec 2026 07:28:00 GMT", ""},
			{503, "-5", ""},
			{503, "1.5", ""},
			{503, "12345678901", ""},
			{500, "600", ""},
		} {
			a := c.do(id, "POST", "/v1/chat/completions", chatJSON(model, fmt.Sprintf("retry-after %d %s", tc.status, tc.value), false))
			id++
			got, has := a.head.Header["Retry-After"]
			if a.head.Status != tc.status || got != tc.want || has != (tc.want != "") {
				t.Errorf("%s, %d with Retry-After %q: head %+v, want Retry-After %q", model, tc.status, tc.value, a.head, tc.want)
			}
		}
	}
}

// TestStreamsAndCancels: a streamed answer arrives as head, several body frames and end; a cancel
// aborts the engine's request; the connection serves on. Through the /v1 passthrough (qwen2.5)
// and through Ollama's native chat (Qwen4, thinking off).
func TestStreamsAndCancels(t *testing.T) {
	for _, model := range []string{"qwen2.5:0.5b", "qwen4:35b-a3b"} {
		t.Run(model, func(t *testing.T) { streamsAndCancels(t, model) })
	}
}

func streamsAndCancels(t *testing.T, model string) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, model)
	startRun(t, env)
	c := gw.next(t)

	a := c.do(1, "POST", "/v1/chat/completions", chatJSON(model, "hi", true))
	if a.head.T != "head" || a.head.Status != 200 || !strings.HasPrefix(a.head.Header["Content-Type"], "text/event-stream") {
		t.Fatalf("head %+v", a.head)
	}
	if len(a.bodies) < 3 || a.last.T != "end" {
		t.Fatalf("%d body frames, last %+v", len(a.bodies), a.last)
	}
	for _, s := range []string{"tok0", "tok1", "tok2", `"usage"`, "data: [DONE]"} {
		if !strings.Contains(a.body(), s) {
			t.Fatalf("stream lacks %q: %q", s, a.body())
		}
	}
	waitOut(t, out, "request 1: "+model)
	waitOut(t, out, "request 1 done: 200, 7 prompt + 3 completion tokens")

	c.send(proto.Frame{T: "req", ID: 2, Method: "POST", Path: "/v1/chat/completions",
		Body: []byte(chatJSON(model, "endless", true))})
	c.waitHead(2)
	eng.waitStarted(t, "endless")
	c.send(proto.Frame{T: "cancel", ID: 2})
	eng.waitAborted(t, "endless")
	waitOut(t, out, "request 2 cancelled")
	quiet := time.After(300 * time.Millisecond)
	for done := false; !done; {
		select {
		case f := <-c.frames:
			if f.ID == 2 && (f.T == "end" || f.T == "error") {
				t.Fatalf("frame after cancel: %+v", f)
			}
		case <-quiet:
			done = true
		}
	}
	if a := c.do(3, "POST", "/v1/chat/completions", chatJSON(model, "again", false)); a.head.Status != 200 {
		t.Fatalf("after a cancel: %+v %q", a.head, a.body())
	}
	if strings.Contains(out.String(), "endless") || strings.Contains(out.String(), "hello from the stub") || strings.Contains(out.String(), "tok0") {
		t.Fatalf("the agent printed prompt or answer text: %s", out)
	}
}

// TestAbortsOnDisconnect: when the gateway connection closes, every engine call in flight is
// aborted, so nothing keeps generating on the producer's computer. Through the /v1 passthrough
// and through Ollama's native chat.
func TestAbortsOnDisconnect(t *testing.T) {
	for _, model := range []string{"qwen2.5:0.5b", "qwen4:35b-a3b"} {
		t.Run(model, func(t *testing.T) { abortsOnDisconnect(t, model) })
	}
}

func abortsOnDisconnect(t *testing.T, model string) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	env.Sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, model)
	startRun(t, env)
	c := gw.next(t)
	// One answer streaming, and one with nothing sent yet: only aborting the engine call stops that one.
	for id, content := range map[uint64]string{1: "endless", 2: "stall"} {
		c.send(proto.Frame{T: "req", ID: id, Method: "POST", Path: "/v1/chat/completions",
			Body: []byte(chatJSON(model, content, true))})
	}
	eng.waitStartedAll(t, "endless", "stall")
	c.waitHead(1)
	_ = c.ws.CloseNow()
	eng.waitAborted(t, "endless", "stall")
	gw.next(t) // and it reconnects
}

// testClock is a clock the test moves by hand.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// TestReconnectBackoff: after the gateway drops the connection the agent waits 1, 2, 4 ... up to
// 30 s between tries and says hello again. Only a connection that lived 15 s starts the delays
// again at 1 s; one dropped right after welcome (another agent on the same token replacing it,
// say) keeps them growing.
func TestReconnectBackoff(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	clock := &testClock{t: time.Date(2026, 12, 16, 19, 0, 0, 0, time.UTC)}
	env.Now = clock.Now
	sleeps := make(chan time.Duration, 64)
	env.Sleep = func(ctx context.Context, d time.Duration) error {
		sleeps <- d
		return ctx.Err()
	}
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	startRun(t, env)
	c1 := gw.next(t)
	if a := <-gw.auth; a != "Bearer ctt_test" {
		t.Fatalf("authorization %q", a)
	}
	gw.refuse.Store(6)
	_ = c1.ws.CloseNow()
	c2 := gw.next(t)
	var got []time.Duration
	for len(got) < 7 {
		select {
		case d := <-sleeps:
			got = append(got, d)
		case <-time.After(5 * time.Second):
			t.Fatalf("delays so far %v", got)
		}
	}
	s := time.Second
	if want := []time.Duration{s, 2 * s, 4 * s, 8 * s, 16 * s, 30 * s, 30 * s}; !reflect.DeepEqual(got, want) {
		t.Fatalf("delays %v, want %v", got, want)
	}
	if n := gw.dials.Load(); n != 8 {
		t.Fatalf("%d dials, want 8", n)
	}
	if c2.hello.T != "hello" || c2.hello.Card == nil || !reflect.DeepEqual(c2.hello.Card, c1.hello.Card) {
		t.Fatalf("hello again %+v, first %+v", c2.hello.Card, c1.hello.Card)
	}
	connected := func(n int) {
		t.Helper()
		waitFor(t, fmt.Sprintf("connection %d welcomed", n), func() bool { return strings.Count(out.String(), "connected: ") == n })
	}
	connected(2)
	_ = c2.ws.CloseNow() // dropped right after welcome: the delay keeps growing
	c3 := gw.next(t)
	if d := <-sleeps; d != 30*time.Second {
		t.Fatalf("after a connection that lived 0 s the delay is %v, want 30s", d)
	}
	connected(3)
	clock.Advance(14 * time.Second)
	_ = c3.ws.CloseNow() // 14 s is still short
	c4 := gw.next(t)
	if d := <-sleeps; d != 30*time.Second {
		t.Fatalf("after a connection that lived 14 s the delay is %v, want 30s", d)
	}
	connected(4)
	clock.Advance(15 * time.Second)
	_ = c4.ws.CloseNow() // a connection that lived 15 s starts the delays again
	gw.next(t)
	if d := <-sleeps; d != time.Second {
		t.Fatalf("after a connection that lived 15 s the delay is %v, want 1s", d)
	}
	waitOut(t, out, "reconnecting in 1s")
	waitOut(t, out, "reconnecting in 30s")
	if strings.Contains(out.String(), "ctt_test") {
		t.Fatal("the box token was printed")
	}
}

// TestSingleRunPerConfig: a second run on the same configuration never connects, so the first
// one's connection is left alone; two runs on one box token would take turns replacing each
// other's connection. When the first run serves the box the configuration names, as after the
// install command runs again while run is open, the second run says so and exits cleanly (0, so
// install.sh exits 0): the first run takes a new enrollment from the configuration itself. When
// the configuration now names another box, the second run fails and names the box being served.
func TestSingleRunPerConfig(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, _ := newTestEnv(t, "")
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	stop := startRun(t, env)
	c := gw.next(t)

	second := env
	secondOut := &syncBuf{}
	second.Out = secondOut
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := Run(ctx, second)
	cancel()
	want := fmt.Sprintf("another ct-agent run (process %d) is already serving sevslaptop from %s and takes any new "+
		"enrollment saved there, so this run ends here\n", os.Getpid(), env.ConfigPath)
	if err != nil || secondOut.String() != want {
		t.Fatalf("second run: %v, output %q, want nil and %q", err, secondOut, want)
	}

	other := loadTestConfig(t, env)
	other.Box, other.Token = "studio", "ctt_studio"
	if err := SaveConfig(env.ConfigPath, other); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	err = Run(ctx, second)
	cancel()
	want = fmt.Sprintf("another ct-agent run (process %d) is serving sevslaptop on %s. %s now names studio on %s. To serve that, "+
		"restart ct-agent:\n", os.Getpid(), gw.srv.URL, env.ConfigPath, gw.srv.URL)
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("second run for another box: %v, want %q", err, want)
	}
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b") // back to the box the first run serves
	if n := gw.dials.Load(); n != 1 {
		t.Fatalf("%d dials: the second run connected", n)
	}
	select {
	case <-c.done:
		t.Fatal("the first run's connection was dropped")
	case <-time.After(50 * time.Millisecond):
	}
	if a := c.do(1, "GET", "/v1/models", ""); a.head.Status != 200 {
		t.Fatalf("first run after the refusal: %+v", a.head)
	}

	// Once the first run stops, the configuration is free again.
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	startRun(t, second)
	gw.next(t)
}

// TestHeartbeat: the agent pings every PingEvery; a gateway silent for Silence is gone, so the
// agent closes and reconnects. Its close frame says why, so the gateway's log shows which side
// ended the connection. The heartbeat runs on Env.After at the production figures.
func TestHeartbeat(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	clock := &afterClock{testClock: testClock{t: time.Date(2026, 12, 16, 19, 0, 0, 0, time.UTC)}}
	env.Now, env.After = clock.Now, clock.After // PingEvery 15 s and Silence 45 s, as they ship
	env.Sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	startRun(t, env)
	c1 := gw.next(t)
	for i := int32(1); i <= 4; i++ { // a minute of answered pings
		if !clock.step(t, 15*time.Second, c1.done) {
			t.Fatal("closed while the gateway answers")
		}
		waitFor(t, "ping answered", func() bool { return c1.pings.Load() >= i })
	}
	select {
	case <-c1.done:
		t.Fatal("closed while the gateway answers")
	default:
	}
	gw.silent.Store(true)
	for i := 0; clock.step(t, 15*time.Second, c1.done); i++ { // unanswered pings, then the close at 45 s
		if i == 4 {
			t.Fatal("kept a silent connection")
		}
	}
	var ce websocket.CloseError
	if !errors.As(c1.ended, &ce) || ce.Code != websocket.StatusGoingAway || ce.Reason != "no word from the gateway for 45s" {
		t.Fatalf("the gateway read %v, want the agent's close frame with its reason", c1.ended)
	}
	waitOut(t, out, "no word from the gateway for 45s")
	gw.next(t)
}

// afterClock is a testClock with timers, for the agent's heartbeat.
type afterClock struct {
	testClock
	tmu    sync.Mutex
	timers []afterTimer
}

type afterTimer struct {
	at time.Time
	ch chan time.Time
}

func (c *afterClock) After(d time.Duration) <-chan time.Time {
	c.tmu.Lock()
	defer c.tmu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, afterTimer{c.Now().Add(d), ch})
	return ch
}

// step waits for the heartbeat's timer, then moves the clock on by d and fires the timers due. It
// reports false, and moves nothing, when the connection ends first.
func (c *afterClock) step(t *testing.T, d time.Duration, done <-chan struct{}) bool {
	t.Helper()
	ended := false
	waitFor(t, "the heartbeat's timer", func() bool {
		select {
		case <-done:
			ended = true
			return true
		default:
		}
		c.tmu.Lock()
		defer c.tmu.Unlock()
		return len(c.timers) > 0
	})
	if ended {
		return false
	}
	c.Advance(d)
	now := c.Now()
	c.tmu.Lock()
	defer c.tmu.Unlock()
	keep := c.timers[:0]
	for _, tm := range c.timers {
		if tm.at.After(now) {
			keep = append(keep, tm)
		} else {
			tm.ch <- now
		}
	}
	c.timers = keep
	return true
}

// TestReloadsTokenOn401: re-enrolling the box in another terminal while run is open saves a new
// box token in the configuration, and the gateway then refuses the old one with 401. Run reads the
// configuration once and reconnects with the new token. Refused again with nothing new in the
// file, or with the file now for another box, run ends.
func TestReloadsTokenOn401(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	env.Sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	run := func() <-chan error {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		errc := make(chan error, 1)
		go func() { errc <- Run(ctx, env) }()
		return errc
	}
	ended := func(errc <-chan error) error {
		t.Helper()
		select {
		case err := <-errc:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("run kept going")
		}
		return nil
	}
	nextAuth := func() string {
		t.Helper()
		select {
		case a := <-gw.auth:
			return a
		case <-time.After(5 * time.Second):
			t.Fatal("no dial")
		}
		return ""
	}
	const gone = "the gateway no longer accepts this computer's box token for sevslaptop"

	errc := run()
	c1 := gw.next(t)
	if a := nextAuth(); a != "Bearer ctt_test" {
		t.Fatalf("authorization %q", a)
	}
	cfg := loadTestConfig(t, env)
	cfg.Token = "ctt_new" // what enroll saves after Confirm
	if err := SaveConfig(env.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	gw.revoked.Store("Bearer ctt_test", true)
	_ = c1.ws.CloseNow() // Confirm drops the old connection
	c2 := gw.next(t)
	for _, want := range []string{"Bearer ctt_test", "Bearer ctt_new"} {
		if a := nextAuth(); a != want {
			t.Fatalf("authorization %q, want %q", a, want)
		}
	}
	if !reflect.DeepEqual(c2.hello.Card, c1.hello.Card) {
		t.Fatalf("hello %+v, first %+v", c2.hello.Card, c1.hello.Card)
	}
	if a := c2.do(1, "GET", "/v1/models", ""); a.head.Status != 200 {
		t.Fatalf("after the new token: %+v", a.head)
	}
	waitOut(t, out, "the gateway refused the box token for sevslaptop; reading "+env.ConfigPath+" again in 2s")
	waitOut(t, out, env.ConfigPath+" has a new box token; connecting with it")

	// Refused again, and the file holds the same token: a read and two rereads, then run ends.
	gw.revoked.Store("Bearer ctt_new", true)
	_ = c2.ws.CloseNow()
	if err := ended(errc); err == nil || !strings.HasPrefix(err.Error(), gone) {
		t.Fatalf("run ended with %v", err)
	}
	if n := gw.dials.Load(); n != 4 {
		t.Fatalf("%d dials, want 4", n)
	}
	if o := out.String(); strings.Contains(o, "ctt_new") || strings.Contains(o, "ctt_test") {
		t.Fatal("a box token was printed")
	}

	// Refused while the file now holds another box's token: run ends and says to start it again.
	gw.revoked.Delete("Bearer ctt_new")
	errc = run()
	c3 := gw.next(t)
	other := loadTestConfig(t, env)
	other.Box, other.Token = "studio", "ctt_studio"
	if err := SaveConfig(env.ConfigPath, other); err != nil {
		t.Fatal(err)
	}
	gw.revoked.Store("Bearer ctt_new", true)
	_ = c3.ws.CloseNow()
	err := ended(errc)
	if err == nil || !strings.HasPrefix(err.Error(), gone) || !strings.Contains(err.Error(), "start ct-agent run again") {
		t.Fatalf("run ended with %v", err)
	}
drain:
	for {
		select {
		case a := <-gw.auth:
			if a == "Bearer ctt_studio" {
				t.Fatal("run took another box's token")
			}
		default:
			break drain
		}
	}
}

// TestAdoptsNewEnrollment: enrolling the box again with another model while run is open saves a
// new token and model list. Refused the old token, run takes both: it reads the engine again for
// the new model, says hello with it under the new token, serves it, and no longer shares the old
// one. Request numbers carry on.
func TestAdoptsNewEnrollment(t *testing.T) {
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	env.Sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	startRun(t, env)
	c1 := gw.next(t)
	if a := c1.do(1, "POST", "/v1/chat/completions", chatJSON("qwen4:35b-a3b", "hi", false)); a.head.Status != 200 {
		t.Fatalf("before: %+v", a.head)
	}
	cfg := loadTestConfig(t, env)
	cfg.Token, cfg.Models = "ctt_new", []string{"qwen2.5:0.5b"} // what enroll saves after Confirm
	if err := SaveConfig(env.ConfigPath, cfg); err != nil {
		t.Fatal(err)
	}
	gw.revoked.Store("Bearer ctt_test", true)
	_ = c1.ws.CloseNow() // Confirm drops the old connection
	c2 := gw.next(t)
	if ms := c2.hello.Card.Models; len(ms) != 1 || ms[0].Name != "qwen2.5:0.5b" || len(ms[0].ThinkOff) != 0 {
		t.Fatalf("hello after the new enrollment: %+v", ms)
	}
	if a := c2.do(2, "POST", "/v1/chat/completions", chatJSON("qwen2.5:0.5b", "hi", false)); a.head.Status != 200 ||
		!strings.Contains(a.body(), "hello from the stub") {
		t.Fatalf("the new model: %+v %q", a.head, a.body())
	}
	var e struct{ Error struct{ Message string } }
	if a := c2.do(3, "POST", "/v1/chat/completions", chatJSON("qwen4:35b-a3b", "hi", false)); a.head.Status != 400 ||
		json.Unmarshal([]byte(a.body()), &e) != nil || e.Error.Message != "model not shared: qwen4:35b-a3b" {
		t.Fatalf("the old model: %+v %q", a.head, a.body())
	}
	for _, line := range []string{
		env.ConfigPath + " holds a new enrollment for sevslaptop, sharing qwen2.5:0.5b; reading the engine again\n",
		"qwen2.5:0.5b: Ollama's own setting decides how long it stays loaded after each call\n",
		env.ConfigPath + " has a new box token; connecting with it\n",
		"request 2: qwen2.5:0.5b\n",
	} {
		waitOut(t, out, line)
	}
	if o := out.String(); strings.Contains(o, "ctt_new") || strings.Contains(o, "ctt_test") {
		t.Fatal("a box token was printed")
	}
}

// TestRereadsTokenOn401: when the gateway refuses the box token and the configuration still holds
// it, run reads the configuration again after the enrollment poll interval plus 1 s, at most twice,
// then exits as before. Enrolling again while run is open saves the new token at enroll's next
// poll after Confirm, which a slow network can push past run's first read.
func TestRereadsTokenOn401(t *testing.T) {
	const gone = "the gateway no longer accepts this computer's box token for sevslaptop"
	for _, tc := range []struct {
		name   string
		saveAt int  // the reread wait during which enroll saves the new token; 0 never
		stop   bool // ctx ends during the first reread wait
	}{
		{"saved during the first wait", 1, false},
		{"saved during the second wait", 2, false},
		{"never saved", 0, false},
		{"stopped while waiting", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng, gw := newStubEngine(t), newFakeGateway(t)
			env, out := newTestEnv(t, "")
			saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
			reread := env.PollEvery + time.Second
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			var mu sync.Mutex
			var sleeps []time.Duration
			waits := 0
			env.Sleep = func(ctx context.Context, d time.Duration) error {
				mu.Lock()
				defer mu.Unlock()
				sleeps = append(sleeps, d)
				if d == reread {
					waits++
					if waits == tc.saveAt {
						cfg := loadTestConfig(t, env)
						cfg.Token = "ctt_new" // what enroll saves after Confirm
						if err := SaveConfig(env.ConfigPath, cfg); err != nil {
							t.Error(err)
						}
					}
					if tc.stop {
						cancel()
					}
				}
				return ctx.Err()
			}
			errc := make(chan error, 1)
			go func() { errc <- Run(ctx, env) }()
			c1 := gw.next(t)
			gw.revoked.Store("Bearer ctt_test", true)
			_ = c1.ws.CloseNow() // Confirm drops the old connection

			wantSleeps := []time.Duration{time.Second, 2 * time.Second, reread, reread}
			switch {
			case tc.saveAt > 0:
				c2 := gw.next(t)
				if a := c2.do(1, "GET", "/v1/models", ""); a.head.Status != 200 {
					t.Fatalf("after the new token: %+v", a.head)
				}
				waitOut(t, out, env.ConfigPath+" has a new box token; connecting with it")
				wantSleeps = wantSleeps[:2+tc.saveAt]
				cancel()
				t.Logf("run after cancel: %v", <-errc)
			case tc.stop:
				select {
				case err := <-errc:
					if err != nil {
						t.Fatalf("stopped run returned %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("run kept going")
				}
				waitOut(t, out, "stopped: sevslaptop is offline")
				wantSleeps = wantSleeps[:3]
			default:
				select {
				case err := <-errc:
					if err == nil || !strings.HasPrefix(err.Error(), gone) {
						t.Fatalf("run ended with %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("run kept going")
				}
				if n := gw.dials.Load(); n != 2 {
					t.Fatalf("%d dials, want 2: rereads do not dial", n)
				}
			}
			mu.Lock()
			got := slices.Clone(sleeps)
			mu.Unlock()
			if tc.saveAt > 0 {
				got = got[:min(len(got), len(wantSleeps))] // the waits until it reconnected
			}
			if !slices.Equal(got, wantSleeps) {
				t.Fatalf("waits %v, want %v", got, wantSleeps)
			}
			line := env.ConfigPath + " still holds the refused box token; reading it again in " + reread.String()
			if n, want := strings.Count(out.String(), line), len(wantSleeps)-2; n != want {
				t.Fatalf("%d lines %q, want %d, in:\n%s", n, line, want, out)
			}
			if o := out.String(); strings.Contains(o, "ctt_new") || strings.Contains(o, "ctt_test") {
				t.Fatal("a box token was printed")
			}
		})
	}
}

// TestShowFailureVisible: when the engine's /api/show fails, or takes longer than ShowWait (5 s
// unless a test sets it), the agent cannot tell whether a model thinks; it says so in one line,
// and the model is shared without ThinkOff.
func TestShowFailureVisible(t *testing.T) {
	const line = "could not read qwen4:35b-a3b's details; thinking stays on"
	for _, mode := range []int32{showFails, showSlow} {
		eng, gw := newStubEngine(t), newFakeGateway(t)
		eng.show.Store(mode)
		env, out := newTestEnv(t, "")
		env.ShowWait = 200 * time.Millisecond
		saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
		startRun(t, env)
		c := gw.next(t)
		if ms := c.hello.Card.Models; len(ms) != 1 || len(ms[0].ThinkOff) != 0 {
			t.Fatalf("mode %d: card models %+v", mode, ms)
		}
		if n := strings.Count(out.String(), line); n != 1 {
			t.Fatalf("mode %d: %d lines %q in:\n%s", mode, n, line, out)
		}

		// enroll probes the same way and says the same.
		redeemed := make(chan struct{}, 1)
		gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redeemed <- struct{}{}
			http.Error(w, `{"error":{"message":"enrollment code expired"}}`, http.StatusGone)
		}))
		t.Cleanup(gwSrv.Close)
		eout := &syncBuf{}
		eenv := env
		eenv.Out, eenv.EngineURL, eenv.ConfigPath = eout, eng.srv.URL, filepath.Join(t.TempDir(), "config.json")
		if err := Enroll(context.Background(), eenv, "somecode", gwSrv.URL, "qwen4:35b-a3b"); err == nil {
			t.Fatal("enroll against a refusing gateway succeeded")
		}
		<-redeemed
		if !strings.Contains(eout.String(), "Could not read qwen4:35b-a3b's details; thinking stays on.\n") {
			t.Fatalf("mode %d: enroll output:\n%s", mode, eout)
		}
	}

	// A quick, readable answer prints nothing.
	eng, gw := newStubEngine(t), newFakeGateway(t)
	env, out := newTestEnv(t, "")
	saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
	startRun(t, env)
	if c := gw.next(t); string(c.hello.Card.Models[0].ThinkOff) != `{"think":false}` {
		t.Fatalf("think_off %s", c.hello.Card.Models[0].ThinkOff)
	}
	if strings.Contains(strings.ToLower(out.String()), "could not read") {
		t.Fatalf("output:\n%s", out)
	}
}

// TestEngineLoopbackOnly: the agent forwards only to an engine on a loopback address; enroll and
// run refuse any other.
func TestEngineLoopbackOnly(t *testing.T) {
	for raw, ok := range map[string]bool{
		"http://127.0.0.1:11434": true, "http://127.0.0.1:1234/": true, "http://[::1]:11434": true,
		"http://127.0.0.2:11434": true,
		"http://localhost:11434": false, "http://192.0.2.10:11434": false, "http://10.0.0.5:11434": false,
		"http://example.com:11434": false, "http://0.0.0.0:11434": false, "http://127.0.0.1.nip.io:11434": false,
		"ftp://127.0.0.1:11434": false, "http://user@127.0.0.1:11434": false, "http://127.0.0.1:11434/v1": false,
		"http://127.0.0.1:11434?x=1": false, "127.0.0.1:11434": false, "": false, "http://[::ffff:192.0.2.10]:11434": false,
	} {
		if err := checkEngineURL(raw); (err == nil) != ok {
			t.Errorf("%q: %v", raw, err)
		}
	}

	// enroll: refused before the code is redeemed.
	var calls atomic.Int32
	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer gwSrv.Close()
	env, _ := newTestEnv(t, "http://192.0.2.10:11434")
	err := Enroll(context.Background(), env, "somecode", gwSrv.URL, "")
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("enroll: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("enroll called the gateway")
	}
	if _, err := os.Stat(env.ConfigPath); !os.IsNotExist(err) {
		t.Fatalf("config written: %v", err)
	}

	// run: refused before it dials.
	gw := newFakeGateway(t)
	for _, engineURL := range []string{"http://192.0.2.10:11434", "http://localhost:11434", "http://example.com:11434"} {
		env, _ := newTestEnv(t, "")
		saveTestConfig(t, env, gw.srv.URL, engineURL, "qwen4:35b-a3b")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := Run(ctx, env)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "127.0.0.1") {
			t.Fatalf("run with %s: %v", engineURL, err)
		}
	}
	if n := gw.dials.Load(); n != 0 {
		t.Fatalf("run dialled the gateway %d times", n)
	}
}

// testGateway is the real gateway (Task 4's handlers) on a temporary database, with the redeem
// bodies and token polls it received recorded.
type testGateway struct {
	srv       *httptest.Server
	st        *store.Store
	mu        sync.Mutex
	redeems   []map[string]json.RawMessage
	polls     atomic.Int32
	answered  atomic.Int32 // token polls the gateway has answered, counted after it wrote the answer
	pollCodes []string     // each token poll's query string and X-Enroll-Code header, as "query|header"
	atRedeem  func()       // called as a redeem arrives, before the gateway reads it; nil calls nothing
}

func newTestGateway(t *testing.T) *testGateway {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := gateway.NewHub(t.Context(), st, nil)
	g := gateway.NewGateway(h, gateway.NewProxy(h))
	tg := &testGateway{st: st}
	tg.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/enroll/redeem":
			b, _ := io.ReadAll(r.Body)
			var m map[string]json.RawMessage
			_ = json.Unmarshal(b, &m)
			tg.mu.Lock()
			tg.redeems = append(tg.redeems, m)
			if tg.atRedeem != nil {
				tg.atRedeem()
			}
			tg.mu.Unlock()
			r.Body = io.NopCloser(bytes.NewReader(b))
		case "/api/enroll/token":
			tg.polls.Add(1)
			tg.mu.Lock()
			tg.pollCodes = append(tg.pollCodes, r.URL.RawQuery+"|"+r.Header.Get("X-Enroll-Code"))
			tg.mu.Unlock()
		}
		g.ServeHTTP(w, r)
		if r.URL.Path == "/api/enroll/token" {
			tg.answered.Add(1)
		}
	}))
	t.Cleanup(tg.srv.Close)
	t.Cleanup(h.Close) // runs first
	return tg
}

func (g *testGateway) lastRedeem(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.redeems) == 0 {
		t.Fatal("no redeem")
	}
	return g.redeems[len(g.redeems)-1]
}

func (g *testGateway) call(t *testing.T, method, path string, body any, hdr ...string) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(t.Context(), method, g.srv.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (g *testGateway) invite(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := gateway.Admin(t.Context(), g.st, []string{"invite", "agent test"}, &b); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(b.String())
}

type started struct {
	Code          string `json:"code"`
	BrowserSecret string `json:"browser_secret"`
	Taken         bool   `json:"taken"`
}

// start begins an enrollment as the page does.
func (g *testGateway) start(t *testing.T, box string) started {
	t.Helper()
	status, b := g.call(t, "POST", "/api/enroll/start", map[string]string{"invite": g.invite(t), "box": box, "display_name": "Sev's laptop"})
	var s started
	if status != 200 || json.Unmarshal(b, &s) != nil {
		t.Fatalf("start: %d %s", status, b)
	}
	return s
}

func (g *testGateway) state(t *testing.T, s started) string {
	t.Helper()
	_, b := g.call(t, "GET", "/api/enroll/status", nil, "X-Enroll-Code", s.Code, "X-Browser-Secret", s.BrowserSecret)
	var st struct{ State string }
	_ = json.Unmarshal(b, &st)
	return st.State
}

var confirmLineRE = regexp.MustCompile(`Confirmation code: ([0-9A-HJKMNP-TV-Z]{3}-[0-9A-HJKMNP-TV-Z]{3})\n`)

// confirmFromOutput waits for the agent to print its confirmation code and for the gateway to have
// answered one of its token polls since this call began, then types the code on the page and
// presses Confirm. It returns the Confirm response. Waiting for that answer orders Confirm after
// the agent has started waiting for it, as a person reading the code does: pressed at once, it
// could commit before the agent's first poll, which then got the token at the first try.
func (g *testGateway) confirmFromOutput(t *testing.T, out *syncBuf, s started) map[string]any {
	t.Helper()
	answered := g.answered.Load()
	var code string
	waitFor(t, "the confirmation code", func() bool {
		m := confirmLineRE.FindStringSubmatch(out.String())
		if m != nil {
			code = m[1]
		}
		return m != nil
	})
	waitFor(t, "a token poll answered before Confirm", func() bool { return g.answered.Load() > answered })
	status, b := g.call(t, "POST", "/api/enroll/confirm", map[string]string{"code": s.Code, "confirm_code": code},
		"X-Browser-Secret", s.BrowserSecret)
	var c map[string]any
	if status != 200 || json.Unmarshal(b, &c) != nil {
		t.Fatalf("confirm: %d %s", status, b)
	}
	return c
}

// enrollAsync runs Enroll in the background and returns its result channel.
func enrollAsync(env Env, code, server, model string) <-chan error {
	errc := make(chan error, 1)
	go func() { errc <- Enroll(context.Background(), env, code, server, model) }()
	return errc
}

func wait(t *testing.T, errc <-chan error) error {
	t.Helper()
	select {
	case err := <-errc:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("enroll did not return")
	}
	return nil
}

func loadTestConfig(t *testing.T, env Env) Config {
	t.Helper()
	c, err := LoadConfig(env.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestEnrollFlow: against the real gateway, enroll prints the machine, asks which model to share,
// prints the confirmation code, polls for the token until Confirm, and writes the config with mode
// 0600. Run then serves the box through the gateway.
func TestEnrollFlow(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	env, out := newTestEnv(t, eng.srv.URL)

	// A model the engine does not have: refused before the code is spent.
	s := gw.start(t, "sevslaptop")
	if err := Enroll(context.Background(), env, s.Code, gw.srv.URL, "nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("enroll with an unknown model: %v", err)
	}
	if st := gw.state(t, s); st != "waiting" {
		t.Fatalf("state %q after a refused model", st)
	}

	env.In = strings.NewReader("9\nqwen4:35b-a3b\n") // a number out of range, then a name
	errc := enrollAsync(env, s.Code, gw.srv.URL, "")
	c := gw.confirmFromOutput(t, out, s)
	if err := wait(t, errc); err != nil {
		t.Fatalf("enroll: %v\n%s", err, out)
	}
	if c["box"] != "sevslaptop" || c["owner_key"] == nil {
		t.Fatalf("confirm %+v", c)
	}
	if gw.polls.Load() < 2 {
		t.Fatalf("%d token polls: the agent did not wait for Confirm", gw.polls.Load())
	}
	gw.mu.Lock()
	for _, p := range gw.pollCodes { // the code goes in the X-Enroll-Code header, never in the URL
		if p != "|"+s.Code {
			t.Errorf("token poll %q, want no query and the code in X-Enroll-Code", p)
		}
	}
	gw.mu.Unlock()
	for _, line := range []string{
		"This computer: sevs-mbp\n",
		"Apple M4 Max, 48 GB memory, 40 GPU cores, macOS 26.1, arm64\n",
		"Engine: Ollama 0.40.21 at " + eng.srv.URL + "\n",
		"  1. qwen2.5:0.5b: 494.03M, Q4_K_M, context 4096 (served)\n", // loaded first, per the stub's /api/ps
		"  2. qwen4:35b-a3b: 56.8B, nvfp4, context 1048576 (model maximum)\n",
		"Share which model? [1] ",
		"Type a number from 1 to 2, or press Enter for 1.\n",
		"Sharing qwen4:35b-a3b: context 1048576 (model maximum).\n", // as listed: not loaded, no num_ctx of its own
		"Type it on the page and press Confirm.\n",
		"Waiting for Confirm on the page (up to 10 minutes).\n",
		"Enrolled sevslaptop.\n",
		"Serve it with: ct-agent run\n",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
	if gw.lastRedeem(t)["box_token"] != nil {
		t.Fatal("a first enrollment sent a box token")
	}

	fi, err := os.Stat(env.ConfigPath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("config %v %v", fi.Mode(), err)
	}
	cfg := loadTestConfig(t, env)
	if cfg.Server != gw.srv.URL || cfg.Box != "sevslaptop" || !strings.HasPrefix(cfg.Token, "ctt_") ||
		!reflect.DeepEqual(cfg.Models, []string{"qwen4:35b-a3b"}) || cfg.EngineBaseURL != eng.srv.URL {
		t.Fatalf("config %+v", cfg)
	}
	raw, _ := os.ReadFile(env.ConfigPath)
	for _, k := range []string{`"server"`, `"box"`, `"token"`, `"models"`, `"engine_base_url"`} {
		if !bytes.Contains(raw, []byte(k)) {
			t.Fatalf("config file lacks %s: %s", k, raw)
		}
	}
	if strings.Contains(out.String(), cfg.Token) {
		t.Fatal("the box token was printed")
	}

	// The saved token serves the box through the gateway.
	stop := startRun(t, env)
	cardStatus := func() string {
		_, b := gw.call(t, "GET", "/api/boxes/sevslaptop", nil)
		var card struct{ Status string }
		_ = json.Unmarshal(b, &card)
		return card.Status
	}
	waitFor(t, "box online", func() bool { return cardStatus() == "online" })
	waitOut(t, out, "connected: sevslaptop is online")
	var st syncBuf
	senv := env
	senv.Out = &st
	if err := Status(context.Background(), senv); err != nil || !strings.Contains(st.String(), "online") ||
		strings.Contains(st.String(), cfg.Token) {
		t.Fatalf("status %v:\n%s", err, st.String())
	}
	_, kb := gw.call(t, "POST", "/api/keys", map[string]any{"accept": true})
	var key struct{ Key string }
	_ = json.Unmarshal(kb, &key)
	status, b := gw.call(t, "POST", "/v1/chat/completions", json.RawMessage(chatJSON("qwen4:35b-a3b", "hi", false)),
		"Authorization", "Bearer "+key.Key, "X-CT-Box", "sevslaptop", "Content-Type", "application/json")
	if status != 200 || !bytes.Contains(b, []byte("tok0 tok1 tok2")) { // Qwen4 answers through Ollama's native chat
		t.Fatalf("chat through the gateway: %d %s", status, b)
	}
	eng.mu.Lock()
	last := eng.bodies[len(eng.bodies)-1]
	eng.mu.Unlock()
	if !bytes.Contains(last, []byte(`"think":false`)) {
		t.Fatalf("Qwen4's thinking is not off: %s", last)
	}
	if err := stop(); err != nil {
		t.Fatalf("run: %v", err)
	}
	waitFor(t, "box offline", func() bool { return cardStatus() == "offline" })
}

// TestEnrollServedContext: the card enroll sends, which the Confirm page shows, reports the context
// the first hello reports when the model's load state is the same: what the engine serves, the
// Modelfile's num_ctx or, for a loaded model, the context /api/ps reports, "served"; else the
// model's maximum. The native chat changes none of it, since the agent asks it for no context the
// engine would not choose. The terminal's Sharing line says the same.
func TestEnrollServedContext(t *testing.T) {
	for _, tc := range []struct {
		name          string
		numCtx, psCtx int32
		plain         bool // the engine serves no native chat
		model         string
		ctx           int
		label         string
	}{
		{"Qwen4 not loaded", 0, 0, false, "qwen4:35b-a3b", 1048576, "model maximum"},
		{"Qwen4 loaded", 0, 32768, false, "qwen4:35b-a3b", 32768, "served"},
		{"Qwen4 loaded at another size", 0, 4096, false, "qwen4:35b-a3b", 4096, "served"},
		{"Qwen4 with its own num_ctx", 8192, 0, false, "qwen4:35b-a3b", 8192, "served"},
		{"no native chat", 0, 0, true, "qwen4:35b-a3b", 1048576, "model maximum"},
		{"a model that does not think", 0, 0, false, "qwen2.5:0.5b", 4096, "served"}, // loaded, per the stub's /api/ps
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng, gw := newStubEngine(t), newTestGateway(t)
			eng.numCtx.Store(tc.numCtx)
			eng.psCtx.Store(tc.psCtx)
			eng.plain.Store(tc.plain)
			env, out := newTestEnv(t, eng.srv.URL)
			s := gw.start(t, "sevslaptop")
			errc := enrollAsync(env, s.Code, gw.srv.URL, tc.model)
			want := fmt.Sprintf("%s %d %s", tc.model, tc.ctx, tc.label)
			waitOut(t, out, "Confirmation code: ")
			var card proto.Card
			if err := json.Unmarshal(gw.lastRedeem(t)["card"], &card); err != nil || len(card.Models) != 1 {
				t.Fatalf("redeemed card %s: %v", gw.lastRedeem(t)["card"], err)
			}
			if m := card.Models[0]; fmt.Sprintf("%s %d %s", m.Name, m.ContextLength, m.ContextLabel) != want {
				t.Errorf("enroll's card: %+v, want %s", m, want)
			}
			// What the Confirm page shows.
			_, b := gw.call(t, "GET", "/api/enroll/status", nil, "X-Enroll-Code", s.Code, "X-Browser-Secret", s.BrowserSecret)
			var st struct {
				Machine struct {
					Models []struct {
						Name          string `json:"name"`
						ContextLength int    `json:"context_length"`
						ContextLabel  string `json:"context_label"`
					} `json:"models"`
				} `json:"machine"`
			}
			if json.Unmarshal(b, &st) != nil || len(st.Machine.Models) != 1 {
				t.Fatalf("enroll status %s", b)
			}
			if m := st.Machine.Models[0]; fmt.Sprintf("%s %d %s", m.Name, m.ContextLength, m.ContextLabel) != want {
				t.Errorf("the Confirm page's model: %+v, want %s", m, want)
			}
			gw.confirmFromOutput(t, out, s)
			if err := wait(t, errc); err != nil {
				t.Fatalf("enroll: %v\n%s", err, out)
			}
			if line := fmt.Sprintf("Sharing %s: context %d (%s).\n", tc.model, tc.ctx, tc.label); !strings.Contains(out.String(), line) {
				t.Errorf("output lacks %q:\n%s", line, out)
			}
			// The first hello's card, as the dashboard shows it once the box is online.
			startRun(t, env)
			var boxCard struct {
				Status string `json:"status"`
				Models []struct {
					Name          string `json:"name"`
					ContextLength int    `json:"context_length"`
					ContextLabel  string `json:"context_label"`
				} `json:"models"`
			}
			waitFor(t, "box online", func() bool {
				_, b := gw.call(t, "GET", "/api/boxes/sevslaptop", nil)
				return json.Unmarshal(b, &boxCard) == nil && boxCard.Status == "online"
			})
			if len(boxCard.Models) != 1 {
				t.Fatalf("card models %+v", boxCard.Models)
			}
			if m := boxCard.Models[0]; fmt.Sprintf("%s %d %s", m.Name, m.ContextLength, m.ContextLabel) != want {
				t.Errorf("the hello's card: %+v, want %s", m, want)
			}
		})
	}
}

// TestReenrollSendsBoxToken: enrolling a taken name again from the computer that holds its box
// token sends the token at redeem, and the gateway accepts it. Without the token, the gateway's
// 409 message is printed as it is.
func TestReenrollSendsBoxToken(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	env, out := newTestEnv(t, eng.srv.URL)
	s := gw.start(t, "sevslaptop")
	errc := enrollAsync(env, s.Code, gw.srv.URL, "qwen4:35b-a3b")
	gw.confirmFromOutput(t, out, s)
	if err := wait(t, errc); err != nil {
		t.Fatal(err)
	}
	first := loadTestConfig(t, env)
	box0, _ := gw.st.GetBox(t.Context(), "sevslaptop")

	// The same computer again: its saved token proves the name.
	out = &syncBuf{}
	env.Out = out
	s = gw.start(t, "sevslaptop")
	if !s.Taken {
		t.Fatal("the name is not taken")
	}
	errc = enrollAsync(env, s.Code, gw.srv.URL, "qwen4:35b-a3b")
	c := gw.confirmFromOutput(t, out, s)
	if err := wait(t, errc); err != nil {
		t.Fatalf("re-enroll: %v\n%s", err, out)
	}
	if got := string(gw.lastRedeem(t)["box_token"]); got != `"`+first.Token+`"` {
		t.Fatalf("redeem box_token %s", got)
	}
	if c["owner_key_kept"] != true {
		t.Fatalf("confirm %+v", c)
	}
	second := loadTestConfig(t, env)
	if second.Token == first.Token || !strings.HasPrefix(second.Token, "ctt_") || second.Box != "sevslaptop" {
		t.Fatalf("config after re-enrolling %+v", second)
	}
	if box1, _ := gw.st.GetBox(t.Context(), "sevslaptop"); box1.OwnerKeyID != box0.OwnerKeyID {
		t.Fatal("the box lost its owner key")
	}

	// Another computer, with no config: 409, the gateway's message as it is, and nothing saved.
	other, _ := newTestEnv(t, eng.srv.URL)
	s = gw.start(t, "sevslaptop")
	err := wait(t, enrollAsync(other, s.Code, gw.srv.URL, "qwen4:35b-a3b"))
	const msg = "box name is taken: enroll it again with its owner key, or from the agent that holds its box token; " +
		"to free the name, the operator runs ct-gateway admin release-name sevslaptop"
	if err == nil || err.Error() != msg {
		t.Fatalf("got %v, want %q", err, msg)
	}
	if gw.lastRedeem(t)["box_token"] != nil {
		t.Fatal("a computer with no config sent a box token")
	}
	if _, err := os.Stat(other.ConfigPath); !os.IsNotExist(err) {
		t.Fatalf("config written after a refused redeem: %v", err)
	}

	// A config for another server: its token stays home.
	elsewhere, _ := newTestEnv(t, eng.srv.URL)
	if err := SaveConfig(elsewhere.ConfigPath, Config{Server: "https://other.example", Box: "sevslaptop",
		Token: second.Token, Models: []string{"qwen4:35b-a3b"}, EngineBaseURL: eng.srv.URL}); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, enrollAsync(elsewhere, s.Code, gw.srv.URL, "qwen4:35b-a3b")); err == nil || err.Error() != msg {
		t.Fatalf("got %v", err)
	}
	if gw.lastRedeem(t)["box_token"] != nil {
		t.Fatal("a token saved for another server was sent")
	}
}

// TestReenrollWhileRunning: against the gateway's own handlers, running the install command again
// in another terminal while run is open, with production's waits on both sides, and sharing
// another model this time. Confirm drops run's connection and voids its token; enroll saves the
// new token and model at its next poll, up to 2 s later; install.sh's own run then finds the open
// run serving the box and exits cleanly. The open run reconnects after 1 s, is refused, waits
// 2 s, reads the file, takes the new token and model, and serves the box again with the new model.
func TestReenrollWhileRunning(t *testing.T) {
	eng, gw := newStubEngine(t), newTestGateway(t)
	env, out := newTestEnv(t, eng.srv.URL)
	s := gw.start(t, "sevslaptop")
	errc := enrollAsync(env, s.Code, gw.srv.URL, "qwen4:35b-a3b")
	gw.confirmFromOutput(t, out, s)
	if err := wait(t, errc); err != nil {
		t.Fatal(err)
	}
	first := loadTestConfig(t, env)

	runOut := &syncBuf{}
	renv := env
	renv.Out = runOut
	startRun(t, renv)
	cardStatus := func() string {
		_, b := gw.call(t, "GET", "/api/boxes/sevslaptop", nil)
		var card struct{ Status string }
		_ = json.Unmarshal(b, &card)
		return card.Status
	}
	waitFor(t, "box online", func() bool { return cardStatus() == "online" })

	eout := &syncBuf{}
	eenv := env
	eenv.Out = eout
	eenv.PollEvery = 2 * time.Second // as in production: the new token lands in the file up to 2 s after Confirm
	s = gw.start(t, "sevslaptop")
	errc = enrollAsync(eenv, s.Code, gw.srv.URL, "qwen2.5:0.5b")
	gw.confirmFromOutput(t, eout, s)
	if err := wait(t, errc); err != nil {
		t.Fatalf("re-enroll: %v\n%s", err, eout)
	}
	if second := loadTestConfig(t, env); second.Token == first.Token || !slices.Equal(second.Models, []string{"qwen2.5:0.5b"}) {
		t.Fatalf("enroll saved %+v", second.Models)
	}

	// install.sh's `exec ct-agent run`, while the open run waits to reconnect.
	iout := &syncBuf{}
	ienv := env
	ienv.Out = iout
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := Run(ctx, ienv)
	cancel()
	if err != nil || !strings.Contains(iout.String(), "is already serving sevslaptop from "+env.ConfigPath+" and takes any new enrollment") {
		t.Fatalf("install.sh's run: %v\n%s", err, iout)
	}

	deadline := time.Now().Add(10 * time.Second) // 1 s to reconnect, 2 s before reading the file again
	for !strings.Contains(runOut.String(), "has a new box token; connecting with it") || strings.Count(runOut.String(), "connected: ") < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("run did not take the new enrollment:\n%s", runOut)
		}
		pause(t.Context(), 20*time.Millisecond)
	}
	for _, line := range []string{
		env.ConfigPath + " holds a new enrollment for sevslaptop, sharing qwen2.5:0.5b; reading the engine again",
		"connected: sevslaptop is online at " + gw.srv.URL + "/v1 (with the header X-CT-Box: sevslaptop), sharing qwen2.5:0.5b",
	} {
		if !strings.Contains(runOut.String(), line) {
			t.Errorf("run's output lacks %q:\n%s", line, runOut)
		}
	}
	waitFor(t, "box online again", func() bool { return cardStatus() == "online" })
	_, kb := gw.call(t, "POST", "/api/keys", map[string]any{"accept": true})
	var key struct{ Key string }
	_ = json.Unmarshal(kb, &key)
	call := func(model string) (int, []byte) {
		return gw.call(t, "POST", "/v1/chat/completions", json.RawMessage(chatJSON(model, "hi", false)),
			"Authorization", "Bearer "+key.Key, "X-CT-Box", "sevslaptop", "Content-Type", "application/json")
	}
	if status, b := call("qwen2.5:0.5b"); status != 200 || !bytes.Contains(b, []byte("hello from the stub")) {
		t.Fatalf("chat after re-enrolling: %d %s", status, b)
	}
	if status, b := call("qwen4:35b-a3b"); status != 400 || !bytes.Contains(b, []byte("model not shared: qwen4:35b-a3b")) {
		t.Fatalf("the model shared before: %d %s", status, b)
	}
}

// TestStatusNotEnrolled: status without a config says how to enroll.
func TestStatusNotEnrolled(t *testing.T) {
	env, out := newTestEnv(t, "")
	err := Status(context.Background(), env)
	if err == nil || !strings.Contains(out.String(), "Not enrolled") || !strings.Contains(out.String(), env.ConfigPath) {
		t.Fatalf("%v: %s", err, out)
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
