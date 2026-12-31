package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/engine"
	"github.com/past5/communitytokens.org/internal/proto"
)

// renderer answers a template render as an engine does for a template that reads variable, or
// that reads none when variable is "". field is the reply's field: prompt text or token ids.
func renderer(variable, field string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string           `json:"model"`
			Messages []map[string]any `json:"messages"`
			Kwargs   map[string]bool  `json:"chat_template_kwargs"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model == "" || len(req.Messages) == 0 {
			http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
			return
		}
		on, set := req.Kwargs[variable]
		off := variable != "" && set && !on
		switch {
		case field == "prompt" && off:
			_, _ = io.WriteString(w, `{"prompt":"<|im_start|>assistant\n<think>\n\n</think>\n\n"}`)
		case field == "prompt":
			_, _ = io.WriteString(w, `{"prompt":"<|im_start|>assistant\n"}`)
		case off:
			_, _ = io.WriteString(w, `{"count":4,"max_model_len":32768,"tokens":[1,2,3,4]}`)
		default:
			_, _ = io.WriteString(w, `{"count":2,"max_model_len":32768,"tokens":[1,2]}`)
		}
	}
}

// answers is a handler that always sends body.
func answers(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }
}

// lmModels is LM Studio's GET /api/v1/models (lmstudio.ai/docs/developer/rest/list), cut to the
// fields the agent reads.
const lmModels = `{"models":[
{"type":"llm","key":"google/gemma-4-e4b","loaded_instances":[{"id":"gemma-4-e4b-it"}],"capabilities":{"vision":true,"reasoning":{"allowed_options":["off","on"],"default":"on"}}},
{"type":"llm","key":"qwen4-levels","loaded_instances":[],"capabilities":{"reasoning":{"allowed_options":["none","low","high"],"default":"high"}}},
{"type":"llm","key":"qwen3-fixed","loaded_instances":[],"capabilities":{"reasoning":{"allowed_options":["on"],"default":"on"}}},
{"type":"llm","key":"muse-levels","loaded_instances":[],"capabilities":{"reasoning":{"allowed_options":["low","medium","high"],"default":"medium"}}},
{"type":"llm","key":"no-options","loaded_instances":[],"capabilities":{"reasoning":{"allowed_options":[]}}},
{"type":"llm","key":"qwen3-coder","loaded_instances":[],"capabilities":{"vision":false}},
{"type":"embedding","key":"nomic","loaded_instances":[]}]}`

// TestThinkSwitchPerEngine: the agent asks the engine which switch a model has, and reports "" when
// the engine cannot say.
func TestThinkSwitchPerEngine(t *testing.T) {
	const llama, vllm, generic, lm = "POST /apply-template", "POST /tokenize", "POST /v1/tokenize", "GET /api/v1/models"
	for _, tc := range []struct {
		name, engine, path string
		h                  http.HandlerFunc // nil: the engine has no such endpoint
		model, want        string
	}{
		{"vLLM, enable_thinking", engine.NameVLLM, vllm, renderer("enable_thinking", "tokens"), "m", proto.SwitchEnableThinking},
		{"vLLM, thinking", engine.NameVLLM, vllm, renderer("thinking", "tokens"), "m", proto.SwitchThinking},
		{"vLLM, a template that reads neither", engine.NameVLLM, vllm, renderer("", "tokens"), "m", proto.SwitchNone},
		{"vLLM, no render", engine.NameVLLM, "", nil, "Qwen/Qwen3.5-9B", ""},
		{"vLLM, an empty reply", engine.NameVLLM, vllm, answers(`{}`), "m", ""},
		{"vLLM, a null in place of tokens", engine.NameVLLM, vllm, answers(`{"tokens":null}`), "m", ""},
		{"vLLM, no tokens", engine.NameVLLM, vllm, answers(`{"tokens":[]}`), "m", ""},
		{"vLLM, a reply that is no JSON", engine.NameVLLM, vllm, answers(`<html>`), "m", ""},
		{"llama-server, enable_thinking", engine.NameLlama, llama, renderer("enable_thinking", "prompt"), "m", proto.SwitchEnableThinking},
		{"llama-server, thinking", engine.NameLlama, llama, renderer("thinking", "prompt"), "m", proto.SwitchThinking},
		{"llama-server, a template that reads neither", engine.NameLlama, llama, renderer("", "prompt"), "m", proto.SwitchNone},
		{"llama-server, no render", engine.NameLlama, "", nil, "gemma-4-e4b-it", ""},
		{"llama-server, an empty prompt", engine.NameLlama, llama, answers(`{"prompt":""}`), "m", ""},
		{"SGLang", engine.NameGeneric, generic, renderer("enable_thinking", "tokens"), "m", proto.SwitchEnableThinking},
		{"a generic server, no render", engine.NameGeneric, "", nil, "gemma4:e4b", ""},
		{"LM Studio, a loaded instance", engine.NameLMStudio, lm, answers(lmModels), "gemma-4-e4b-it", proto.SwitchEffort},
		{"LM Studio, a model's key", engine.NameLMStudio, lm, answers(lmModels), "google/gemma-4-e4b", proto.SwitchEffort},
		{"LM Studio, off spelled none", engine.NameLMStudio, lm, answers(lmModels), "qwen4-levels", proto.SwitchEffort},
		{"LM Studio, always on", engine.NameLMStudio, lm, answers(lmModels), "qwen3-fixed", proto.SwitchAlways},
		{"LM Studio, levels without off", engine.NameLMStudio, lm, answers(lmModels), "muse-levels", proto.SwitchAlways},
		{"LM Studio, an empty list of options", engine.NameLMStudio, lm, answers(lmModels), "no-options", proto.SwitchNone},
		{"LM Studio, no reasoning", engine.NameLMStudio, lm, answers(lmModels), "qwen3-coder", proto.SwitchNone},
		{"LM Studio, a model it does not list", engine.NameLMStudio, lm, answers(lmModels), "elsewhere", ""},
		{"LM Studio, an older release", engine.NameLMStudio, "", nil, "qwen3-8b", ""},
		{"LM Studio on another port, which no reply names", engine.NameGeneric, lm, answers(lmModels), "gemma-4-e4b-it", proto.SwitchEffort},
		{"LM Studio on another port, always on", engine.NameGeneric, lm, answers(lmModels), "qwen3-fixed", proto.SwitchAlways},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := http.NewServeMux()
			if tc.h != nil {
				m.HandleFunc(tc.path, tc.h)
			}
			srv := httptest.NewServer(m)
			defer srv.Close()
			info := proto.EngineInfo{Name: tc.engine, BaseURL: srv.URL}
			if got := thinkSwitch(t.Context(), srv.Client(), info, tc.model, 5*time.Second); got != tc.want {
				t.Fatalf("switch %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("Ollama is not asked", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Errorf("asked %s", r.URL.Path) }))
		defer srv.Close()
		if got := thinkSwitch(t.Context(), srv.Client(), proto.EngineInfo{Name: "Ollama", BaseURL: srv.URL}, "m", time.Second); got != "" {
			t.Fatalf("switch %q", got)
		}
	})
}

// TestThinkSwitchLoadsNoModel: llama-server can route to several models, and loads the one a render
// names unless the request says autoload=false (llama.cpp b13642). A model that is not loaded
// reports no switch.
func TestThinkSwitchLoadsNoModel(t *testing.T) {
	render := renderer("enable_thinking", "prompt")
	m := http.NewServeMux()
	m.HandleFunc("POST /apply-template", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("autoload") != "false" {
			t.Errorf("%s would load the model", r.URL)
		}
		http.Error(w, `{"error":{"code":400,"message":"model is not loaded","type":"invalid_request_error"}}`, http.StatusBadRequest)
	})
	m.HandleFunc("POST /loaded/apply-template", render)
	srv := httptest.NewServer(m)
	defer srv.Close()
	for base, want := range map[string]string{srv.URL: "", srv.URL + "/loaded": proto.SwitchEnableThinking} {
		if got := thinkSwitch(t.Context(), srv.Client(), proto.EngineInfo{Name: engine.NameLlama, BaseURL: base}, "m", 5*time.Second); got != want {
			t.Errorf("%s: switch %q, want %q", base, got, want)
		}
	}
}

// TestThinkSwitchGivesUp: an engine that never answers holds the agent's start up for the wait it
// was given, in all.
func TestThinkSwitchGivesUp(t *testing.T) {
	for _, name := range []string{engine.NameVLLM, engine.NameLlama, engine.NameLMStudio} {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			<-release
		}))
		got := make(chan string, 1)
		go func() {
			got <- thinkSwitch(t.Context(), srv.Client(), proto.EngineInfo{Name: name, BaseURL: srv.URL}, "m", 100*time.Millisecond)
		}()
		select {
		case s := <-got:
			if s != "" {
				t.Errorf("%s: switch %q from an engine that never answered", name, s)
			}
		case <-time.After(3 * time.Second):
			t.Errorf("%s: no answer within 3 s of a 100 ms wait", name)
		}
		close(release)
		srv.Close()
	}
}

// TestThinkSwitchOnTheCard: a box whose engine can say reports the switch on its card, and run's
// start lines tell the producer what callers get.
func TestThinkSwitchOnTheCard(t *testing.T) {
	const line = "qwen2.5-7b: thinking off unless a caller asks for it"
	for variable, want := range map[string]string{"enable_thinking": proto.SwitchEnableThinking, "": proto.SwitchNone} {
		eng, gw := newOpenAIEngine(t, "vllm"), newFakeGateway(t)
		eng.render = renderer(variable, "tokens")
		env, out := newTestEnv(t, "")
		saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen2.5-7b")
		stop := startRun(t, env)
		c := gw.next(t)
		if ms := c.hello.Card.Models; len(ms) != 1 || ms[0].ThinkSwitch != want || len(ms[0].ThinkOff) != 0 {
			t.Errorf("template variable %q: card models %+v, want switch %q", variable, ms, want)
		}
		if got := strings.Contains(out.String(), line); got != (variable != "") {
			t.Errorf("template variable %q: run says %q: %v\n%s", variable, line, got, out)
		}
		_ = stop()
	}
}

// TestV1KeepsThinkingOff: a call the native chat cannot carry, such as one with a response format,
// goes through Ollama's /v1, which ignores think and, from 0.12.4, reads reasoning_effort "none".
// The agent writes the second for the first, so a JSON answer does not spend its tokens on
// reasoning. An older Ollama and a caller who asked for thinking get the body as it came.
func TestV1KeepsThinkingOff(t *testing.T) {
	const format = `"response_format":{"type":"json_object"}`
	for _, tc := range []struct {
		name, version, thinking string
		think, effort           any // what the engine gets; nil: absent
	}{
		{"off", "0.40.21", `"think":false`, nil, "none"},
		{"off, the first release that reads it", "0.12.4", `"think":false`, nil, "none"},
		{"off, an older release", "0.12.3", `"think":false`, false, nil},
		{"on", "0.40.21", `"think":true`, true, nil},
		{"an effort", "0.40.21", `"reasoning_effort":"high"`, nil, "high"},
		{"an effort beside off", "0.40.21", `"think":false,"reasoning_effort":"high"`, false, "high"},
		{"off, as a gateway writes a caller's none", "0.40.21", `"think":false,"reasoning_effort":"none"`, false, "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng, gw := newStubEngine(t), newFakeGateway(t)
			eng.version.Store(tc.version)
			env, _ := newTestEnv(t, "")
			saveTestConfig(t, env, gw.srv.URL, eng.srv.URL, "qwen4:35b-a3b")
			startRun(t, env)
			c := gw.next(t)
			sent := `{"model":"qwen4:35b-a3b","messages":[{"role":"user","content":"hi"}],` + format + `,` + tc.thinking + `}`
			if a := c.do(1, "POST", "/v1/chat/completions", sent); a.head.Status != 200 {
				t.Fatalf("head %+v", a.head)
			}
			if !slices.Contains(eng.hitList(), "POST /v1/chat/completions") {
				t.Fatalf("the call did not go through /v1")
			}
			var want map[string]any
			if err := json.Unmarshal([]byte(sent), &want); err != nil {
				t.Fatal(err)
			}
			for k, v := range map[string]any{"think": tc.think, "reasoning_effort": tc.effort} {
				delete(want, k)
				if v != nil {
					want[k] = v
				}
			}
			if got := eng.lastBody(t); !reflect.DeepEqual(got, want) {
				t.Fatalf("the engine got %v, want %v", got, want)
			}
		})
	}
}

func TestAtLeast(t *testing.T) {
	for v, want := range map[string]bool{
		"0.12.4": true, "0.12.10": true, "0.13.0": true, "0.40.21": true, "1.0.0": true, "0.13.0-rc1": true,
		"0.12.3": false, "0.9.0": false, "0.9.99": false, "": false, "dev": false, "0.12": false, "0.12.x": false,
	} {
		if got := engine.AtLeast(v, 0, 12, 4); got != want {
			t.Errorf("engine.AtLeast(%q, 0, 12, 4) = %v", v, got)
		}
	}
}
