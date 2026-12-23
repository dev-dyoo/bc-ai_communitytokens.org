package agent

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/past5/communitytokens.org/internal/engine"
	"github.com/past5/communitytokens.org/internal/proto"
)

// openAIEngine is a vLLM or llama-server box built from the documented replies (see
// internal/engine's tests): /v1/models, /version or /props, and the OpenAI chat. It answers none of
// Ollama's paths, and records every request.
type openAIEngine struct {
	srv    *httptest.Server
	mu     sync.Mutex
	hits   []string
	render http.HandlerFunc // answers POST /tokenize, set before the agent runs; nil: 404
}

func newOpenAIEngine(t *testing.T, kind string) *openAIEngine {
	e := &openAIEngine{}
	m := http.NewServeMux()
	switch kind {
	case "vllm":
		m.HandleFunc("GET /version", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"version":"0.10.2"}`) })
		m.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen2.5-7b","object":"model","created":1782096515,"owned_by":"vllm","root":"qwen2.5-7b","parent":null,"max_model_len":32768,"permission":[]}]}`)
		})
	case "llama":
		m.HandleFunc("GET /props", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"default_generation_settings":{"id":0,"n_ctx":8192},"total_slots":1,"model_path":"../models/llama-3.1-8b.gguf"}`)
		})
		m.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"llama-3.1-8b","object":"model","created":1735142223,"owned_by":"llamacpp","meta":{"n_ctx_train":131072}}]}`)
		})
	case "strata":
		m.HandleFunc("GET /version", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"version":"0.4.1"}`) })
		m.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen4-35b-a3b-unlocked","object":"model","owned_by":"strata","context_length":131072}]}`)
		})
	}
	m.HandleFunc("POST /tokenize", func(w http.ResponseWriter, r *http.Request) {
		if e.render == nil {
			http.NotFound(w, r)
			return
		}
		e.render(w, r)
	})
	m.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"hello from the stub"},"finish_reason":"stop"}]}`)
	})
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.hits = append(e.hits, r.Method+" "+r.URL.Path)
		e.mu.Unlock()
		m.ServeHTTP(w, r)
	}))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *openAIEngine) seen(hit string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, h := range e.hits {
		if h == hit {
			return true
		}
	}
	return false
}

// TestOpenAIEnginesRelayThroughV1: a vLLM or llama-server box answers a chat through the /v1
// passthrough, never through an Ollama path, and its card carries the engine's name and the context
// the server reports, labelled "served".
func TestOpenAIEnginesRelayThroughV1(t *testing.T) {
	for _, tc := range []struct {
		kind, name, version, model string
		ctx                        int
		line                       string
	}{
		{"vllm", engine.NameVLLM, "0.10.2", "qwen2.5-7b", 32768, "Engine: vLLM 0.10.2 at "},
		{"llama", engine.NameLlama, "", "llama-3.1-8b", 8192, "Engine: llama.cpp llama-server at "},
		{"strata", engine.NameStrata, "0.4.1", "qwen4-35b-a3b-unlocked", 131072, "Engine: Strata 0.4.1 at "},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			eng, gw := newOpenAIEngine(t, tc.kind), newFakeGateway(t)

			// Enroll's own screen.
			tgw := newTestGateway(t)
			env, out := newTestEnv(t, eng.srv.URL)
			s := tgw.start(t, "sevslaptop")
			errc := enrollAsync(env, s.Code, tgw.srv.URL, tc.model)
			tgw.confirmFromOutput(t, out, s)
			if err := wait(t, errc); err != nil {
				t.Fatalf("enroll: %v\n%s", err, out)
			}
			for _, want := range []string{tc.line + eng.srv.URL + "\n", serverSideToolWarning + "\n", "Sharing " + tc.model + ": context " + strconv.Itoa(tc.ctx) + " (served).\n"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("enroll output lacks %q:\n%s", want, out)
				}
			}

			// Run: the hello's card, then a chat.
			runEnv, runOut := newTestEnv(t, "")
			saveTestConfig(t, runEnv, gw.srv.URL, eng.srv.URL, tc.model)
			startRun(t, runEnv)
			c := gw.next(t)
			card := c.hello.Card
			if card.Engine.Name != tc.name || card.Engine.Version != tc.version || len(card.Models) != 1 ||
				card.Models[0].ContextLength != tc.ctx || card.Models[0].ContextLabel != "served" {
				t.Fatalf("card %+v", card)
			}
			a := c.do(1, "POST", "/v1/chat/completions", chatJSON(tc.model, "hi", false))
			if a.head.Status != 200 || !strings.Contains(a.body(), "hello from the stub") {
				t.Fatalf("answer %d %s", a.head.Status, a.body())
			}
			if !eng.seen("POST /v1/chat/completions") || eng.seen("POST /api/chat") || eng.seen("POST /api/show") {
				t.Errorf("hits %v", eng.hits)
			}
			if want := "keep-alive cannot be set on " + tc.name; !strings.Contains(runOut.String(), want) {
				t.Errorf("run output lacks %q:\n%s", want, runOut)
			}
		})
	}
}

// TestNoEngineErrorListsEngines: with no engine found, the enroll error names the four engines
// the agent looks for, on this computer, and each address it tried.
func TestNoEngineErrorListsEngines(t *testing.T) {
	if _, _, err := engine.Detect(t.Context()); err == nil {
		t.Skip("an engine runs on this computer; the sandboxed check.sh run covers this")
	}
	env, _ := newTestEnv(t, "")
	err := Enroll(context.Background(), env, "somecode", "http://127.0.0.1:1", "")
	if err == nil {
		t.Skip("an engine runs on this computer")
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	if first != "no AI model is running on this computer." {
		t.Fatalf("first line %q", first)
	}
	if !strings.Contains(err.Error(), "Start Ollama, LM Studio, vLLM or llama.cpp's llama-server with a model, then run this command again") {
		t.Fatalf("error %q lacks the action", err)
	}
	for _, port := range []string{"11434", "1234", "8000", "8080"} {
		if !strings.Contains(err.Error(), port) {
			t.Errorf("error %q does not name port %s", err, port)
		}
	}
}

// TestEnrollClosedEngineURL: an engine address with nothing behind it says how to fix it once.
func TestEnrollClosedEngineURL(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := "http://" + l.Addr().String()
	_ = l.Close()
	env, _ := newTestEnv(t, u)
	err = Enroll(context.Background(), env, "somecode", "http://127.0.0.1:1", "")
	if err == nil {
		t.Fatal("expected an error")
	}
	if n := strings.Count(err.Error(), "run the command again"); n != 1 {
		t.Fatalf("%d mentions of running the command again in %q", n, err)
	}
}

// TestChooseModelLatestTag: a model name without a tag resolves to <name>:latest when no exact
// match exists; an explicit wrong tag still fails.
func TestChooseModelLatestTag(t *testing.T) {
	env, _ := newTestEnv(t, "")
	info := proto.EngineInfo{Name: "Ollama"}
	models := []proto.Model{{Name: "embed:latest"}, {Name: "qwen4-35b-a3b-unlocked:latest"}}
	got, err := chooseModels(env, info, models, "qwen4-35b-a3b-unlocked")
	if err != nil || len(got) != 1 || got[0].Name != "qwen4-35b-a3b-unlocked:latest" {
		t.Fatalf("got (%+v, %v), want [qwen4-35b-a3b-unlocked:latest]", got, err)
	}
	if _, err := chooseModels(env, info, models, "qwen4-35b-a3b-unlocked:q8"); err == nil {
		t.Fatal("explicit missing tag should fail")
	}
}

// TestChooseEngine: when multiple engines answer, --model picks the matching engine; with no
// terminal an active/loaded engine beats an idle one; with a terminal the producer picks.
func TestChooseEngine(t *testing.T) {
	idleOllama := engine.Detected{
		Info:      proto.EngineInfo{Name: "Ollama", Version: "0.40.21", BaseURL: "http://127.0.0.1:11434"},
		Models:    []proto.Model{{Name: "embed-tiny:latest"}},
		HasLoaded: false,
	}
	activeStrata := engine.Detected{
		Info:      proto.EngineInfo{Name: engine.NameStrata, BaseURL: "http://127.0.0.1:8080"},
		Models:    []proto.Model{{Name: "qwen4-35b-a3b-unlocked", ContextLength: 131072, ContextLabel: engine.ContextServed}},
		HasLoaded: true,
	}
	both := []engine.Detected{idleOllama, activeStrata}

	// 1. --model matches the second engine automatically.
	env, _ := newTestEnv(t, "")
	got, err := chooseEngine(env, both, "qwen4-35b-a3b-unlocked")
	if err != nil || got.Info.Name != engine.NameStrata {
		t.Fatalf("by model: got %+v %v", got, err)
	}

	// 2. No terminal prefers the engine that has a model loaded/serving.
	env, out := newTestEnv(t, "")
	env.In = nil
	got, err = chooseEngine(env, both, "")
	if err != nil || got.Info.Name != engine.NameStrata {
		t.Fatalf("no terminal loaded preference: got %+v %v\n%s", got, err, out)
	}

	// 3. Interactive terminal lets the producer choose engine 2.
	env, _ = newTestEnv(t, "")
	env.In = strings.NewReader("2\n")
	got, err = chooseEngine(env, both, "")
	if err != nil || got.Info.Name != engine.NameStrata {
		t.Fatalf("interactive pick 2: got %+v %v", got, err)
	}
}

// TestConfigureUpdatesWithoutCode: Configure updates engine_base_url and models in an existing
// config while keeping server, box and token intact, without burning an enrollment code.
func TestConfigureUpdatesWithoutCode(t *testing.T) {
	strata := newOpenAIEngine(t, "strata")
	env, out := newTestEnv(t, strata.srv.URL)
	// Before enrollment: ErrNotEnrolled.
	if err := Configure(context.Background(), env, ""); err == nil || !strings.Contains(err.Error(), "not enrolled") {
		t.Fatalf("missing config: got %v, want ErrNotEnrolled", err)
	}
	// Existing enrollment on Ollama.
	orig := Config{
		Server:        "https://communitytokens.org",
		Box:           "archlinux",
		Token:         "tok_keep_existing_secret_token",
		Models:        []string{"embed-tiny:latest"},
		EngineBaseURL: "http://127.0.0.1:11434",
	}
	if err := SaveConfig(env.ConfigPath, orig); err != nil {
		t.Fatal(err)
	}
	// Reconfigure to Strata without any enrollment code.
	if err := Configure(context.Background(), env, "qwen4-35b-a3b-unlocked"); err != nil {
		t.Fatalf("Configure: %v\n%s", err, out)
	}
	after, err := LoadConfig(env.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if after.Server != orig.Server || after.Box != orig.Box || after.Token != orig.Token {
		t.Fatalf("identity changed: got %+v, want server/box/token preserved", after)
	}
	if after.EngineBaseURL != strata.srv.URL || len(after.Models) != 1 || after.Models[0] != "qwen4-35b-a3b-unlocked" {
		t.Fatalf("engine/models not updated: %+v", after)
	}
	if strings.Contains(out.String(), orig.Token) {
		t.Error("Configure printed the box token")
	}
	// Non-loopback --engine URL is refused.
	badEnv, _ := newTestEnv(t, "http://192.168.1.5:8080")
	badEnv.ConfigPath = env.ConfigPath
	if err := Configure(context.Background(), badEnv, ""); err == nil || !strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("non-loopback engine: got %v", err)
	}

	// Bare port shorthand (--engine <port> or :<port>) resolves to http://127.0.0.1:<port>.
	_, port, err := net.SplitHostPort(strings.TrimPrefix(strata.srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{port, ":" + port} {
		portEnv, _ := newTestEnv(t, spec)
		portEnv.ConfigPath = env.ConfigPath
		if err := Configure(context.Background(), portEnv, "qwen4-35b-a3b-unlocked"); err != nil {
			t.Fatalf("Configure --engine %q: %v", spec, err)
		}
		gotCfg, err := LoadConfig(env.ConfigPath)
		if err != nil || gotCfg.EngineBaseURL != "http://127.0.0.1:"+port {
			t.Fatalf("--engine %q saved %+v %v", spec, gotCfg, err)
		}
	}
	for _, bad := range []string{"0", "70000", ":0"} {
		portEnv, _ := newTestEnv(t, bad)
		portEnv.ConfigPath = env.ConfigPath
		if err := Configure(context.Background(), portEnv, ""); err == nil {
			t.Fatalf("invalid port %q should fail", bad)
		}
	}
}
