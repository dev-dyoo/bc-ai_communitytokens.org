package gateway

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

// thinkShared is one model per switch a card can report, and others that have none.
var thinkShared = []proto.Model{
	{Name: "ollama", ThinkOff: json.RawMessage(`{"think":false}`)},
	{Name: "enable", ThinkSwitch: proto.SwitchEnableThinking},
	{Name: "variable", ThinkSwitch: proto.SwitchThinking},
	{Name: "effort", ThinkSwitch: proto.SwitchEffort},
	{Name: "plain", ThinkSwitch: proto.SwitchNone},
	{Name: "unknown"},
	{Name: "Qwen/Qwen4-35B-A3B"},
	{Name: "qwen3-coder"},
	{Name: "Qwen3-Next-80B-A3B-Instruct"},
	{Name: "gemma4:e4b"},
	{Name: "newer", ThinkSwitch: "a switch this gateway does not know"},
	{Name: "deepseek-r1:7b"},
	{Name: "deepseek-ai/DeepSeek-R1-0528-Qwen3-8B"},
	{Name: "deepseek/deepseek-r1-0528-qwen3-8b"},
	{Name: "llama3.1:8b"},
	{Name: "moonshotai/Kimi-K2-Thinking", ThinkSwitch: proto.SwitchNone},
	{Name: "gpt-oss:20b", ThinkOff: json.RawMessage(`{"think":false}`)},
	{Name: "openai/gpt-oss-20b", ThinkSwitch: proto.SwitchEnableThinking},
	{Name: "small", ThinkSwitch: proto.SwitchEnableThinking, ContextLength: 8192},
}

// shapeOn shapes body under lim, checks that shaping again changes nothing, and returns the
// shaped body.
func shapeOn(t *testing.T, body, engineName string, lim ChatLimits) map[string]any {
	t.Helper()
	out, _, err := ShapeRequest([]byte(body), thinkShared, engineName, lim)
	if err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	again, _, err := ShapeRequest(out, thinkShared, engineName, lim)
	if err != nil || !bytes.Equal(again, out) {
		t.Fatalf("shaping again changed it:\n%s\n%s\n%v", out, again, err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// thinkingFields are the fields of a shaped body that speak of thinking.
func thinkingFields(m map[string]any) map[string]any {
	got := map[string]any{}
	for _, k := range []string{"think", "reasoning_effort", "reasoning", "chat_template_kwargs"} {
		if v, ok := m[k]; ok {
			got[k] = v
		}
	}
	return got
}

func kwargs(name string, v any) map[string]any {
	return map[string]any{"chat_template_kwargs": map[string]any{name: v}}
}

// offForms are the ways a caller says nothing about thinking, or turns it off.
var offForms = []string{
	``,
	`,"think":false`,
	`,"think":null`,
	`,"think":"off"`,
	`,"think":0`,
	`,"reasoning_effort":"none"`,
	`,"reasoning_effort":"off"`,
	`,"reasoning_effort":""`,
	`,"reasoning":{"enabled":false}`,
	`,"reasoning":{"enabled":0}`,
	`,"reasoning":{"effort":"none"}`,
	`,"reasoning":null`,
	`,"chat_template_kwargs":null`,
	`,"chat_template_kwargs":{"enable_thinking":false}`,
	`,"chat_template_kwargs":{"thinking":false}`,
	`,"chat_template_kwargs":{"enable_thinking":0}`,
	`,"chat_template_kwargs":{"thinking":0.0}`,
	`,"chat_template_kwargs":{"enable_thinking":false},"reasoning_effort":"none"`,
}

// TestThinkingOffInTheEnginesOwnForm: a caller that says nothing about thinking, or turns it off
// in any form the engines define, reaches the engine with the model's own switch alone. An engine
// can refuse a form it lacks: vLLM 0.11 takes only low, medium and high as reasoning_effort.
func TestThinkingOffInTheEnginesOwnForm(t *testing.T) {
	engineName, lim := proto.EngineVLLM, ChatLimits{Answer: DefaultMaxTokens}
	for model, want := range map[string]map[string]any{
		"ollama":   {"think": false},
		"enable":   kwargs("enable_thinking", false),
		"variable": kwargs("thinking", false),
		"effort":   {"reasoning_effort": "none"},
	} {
		for _, extra := range offForms {
			if model == "ollama" && strings.Contains(extra, `"none"`) {
				continue // TestOllamaKeepsTheCallersNone
			}
			m := shapeOn(t, `{"model":"`+model+`"`+extra+`}`, engineName, lim)
			if got := thinkingFields(m); !reflect.DeepEqual(got, want) {
				t.Errorf("%s with %q: thinking fields %v, want %v", model, extra, got, want)
			}
			if m["max_tokens"] != 4096.0 {
				t.Errorf("%s with %q: max_tokens %v, want the answer cap", model, extra, m["max_tokens"])
			}
		}
	}
	t.Run("other template variables stay", func(t *testing.T) {
		m := shapeOn(t, `{"model":"enable","chat_template_kwargs":{"custom":1}}`, engineName, lim)
		want := map[string]any{"chat_template_kwargs": map[string]any{"custom": 1.0, "enable_thinking": false}}
		if got := thinkingFields(m); !reflect.DeepEqual(got, want) {
			t.Errorf("%v, want %v", got, want)
		}
		m = shapeOn(t, `{"model":"effort","chat_template_kwargs":{"custom":1,"thinking":false}}`, engineName, lim)
		want = map[string]any{"chat_template_kwargs": map[string]any{"custom": 1.0}, "reasoning_effort": "none"}
		if got := thinkingFields(m); !reflect.DeepEqual(got, want) {
			t.Errorf("%v, want %v", got, want)
		}
	})
	t.Run("a model with no switch gets the body as the caller wrote it", func(t *testing.T) {
		for _, model := range []string{"plain", "unknown"} {
			m := shapeOn(t, `{"model":"`+model+`","reasoning_effort":"none","think":false}`, engineName, lim)
			if got, want := thinkingFields(m), (map[string]any{"reasoning_effort": "none", "think": false}); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %v, want %v", model, got, want)
			}
		}
	})
}

// TestOllamaKeepsTheCallersNone: ct-agent sends a call its native chat cannot carry through
// Ollama's /v1, which ignores think and reads the effort. An agent before 0.1.17 leaves the body
// as it comes, so the caller's "none" stays beside think.
func TestOllamaKeepsTheCallersNone(t *testing.T) {
	engineName, lim := proto.EngineOllama, ChatLimits{Answer: DefaultMaxTokens, Thinking: 16384}
	want := map[string]any{"think": false, "reasoning_effort": "none"}
	for _, extra := range []string{
		`,"reasoning_effort":"none"`,
		`,"reasoning_effort":"none","think":false`,
		`,"reasoning":{"effort":"none"}`,
		`,"reasoning_effort":"none","chat_template_kwargs":{"enable_thinking":false}`,
	} {
		m := shapeOn(t, `{"model":"ollama","response_format":{"type":"json_object"},"max_tokens":300`+extra+`}`, engineName, lim)
		if got := thinkingFields(m); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: thinking fields %v, want %v", extra, got, want)
		}
		if m["max_tokens"] != 300.0 {
			t.Errorf("%s: max_tokens %v, want the caller's 300", extra, m["max_tokens"])
		}
	}
}

// TestThinkingOffByName: a card from an older agent says nothing about the switch, so the engine
// and the model's name decide. On Ollama an older agent already reports ThinkOff for a model that
// thinks, so its silence means the model does not.
func TestThinkingOffByName(t *testing.T) {
	enable, effort, none := kwargs("enable_thinking", false), map[string]any{"reasoning_effort": "none"}, map[string]any{}
	for _, tc := range []struct {
		engine, model string
		want          map[string]any
	}{
		{proto.EngineVLLM, "Qwen/Qwen4-35B-A3B", enable},
		{proto.EngineLlama, "Qwen/Qwen4-35B-A3B", enable},
		{proto.EngineGeneric, "Qwen/Qwen4-35B-A3B", enable},
		{proto.EngineLMStudio, "Qwen/Qwen4-35B-A3B", effort},
		{proto.EngineOllama, "Qwen/Qwen4-35B-A3B", none},
		{proto.EngineVLLM, "gemma4:e4b", enable},
		{proto.EngineLMStudio, "gemma4:e4b", effort},
		{proto.EngineVLLM, "qwen3-coder", none},
		{proto.EngineLMStudio, "qwen3-coder", none},
		{proto.EngineVLLM, "Qwen3-Next-80B-A3B-Instruct", none},
		{proto.EngineVLLM, "newer", none}, // an unlisted switch counts as unknown, and the name says nothing
		{proto.EngineVLLM, "unknown", none},
	} {
		m := shapeOn(t, `{"model":"`+tc.model+`"}`, tc.engine, ChatLimits{Answer: DefaultMaxTokens})
		if got := thinkingFields(m); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s on %s: %v, want %v", tc.model, tc.engine, got, tc.want)
		}
	}
}

// TestThinkingOnInTheEnginesOwnForm: a caller that asks for thinking gets it, and an "off" beside
// the "on" goes. Chat templates refuse each other's effort levels, so a model switched by a
// template variable loses the level.
func TestThinkingOnInTheEnginesOwnForm(t *testing.T) {
	for _, tc := range []struct {
		model, extra string
		want         map[string]any
	}{
		{"enable", `,"reasoning_effort":"medium"`, kwargs("enable_thinking", true)},
		{"enable", `,"think":true`, kwargs("enable_thinking", true)},
		{"enable", `,"chat_template_kwargs":{"enable_thinking":1}`, kwargs("enable_thinking", true)},
		{"enable", `,"reasoning":{"enabled":true}`, kwargs("enable_thinking", true)},
		{"enable", `,"reasoning":{"effort":"low"}`, kwargs("enable_thinking", true)},
		{"enable", `,"reasoning":{"max_tokens":2000}`, kwargs("enable_thinking", true)},
		{"enable", `,"reasoning":{"max_tokens":0}`, kwargs("enable_thinking", false)},
		{"enable", `,"chat_template_kwargs":{"thinking":true}`, kwargs("enable_thinking", true)},
		{"enable", `,"think":false,"reasoning_effort":"high"`, kwargs("enable_thinking", true)},
		{"variable", `,"reasoning_effort":"medium"`, kwargs("thinking", true)},
		{"effort", `,"reasoning_effort":"medium"`, map[string]any{"reasoning_effort": "medium"}},
		{"effort", `,"think":false,"reasoning_effort":"high"`, map[string]any{"reasoning_effort": "high"}},
		{"ollama", `,"think":true`, map[string]any{"think": true}},
		{"ollama", `,"think":false,"reasoning_effort":"high"`, map[string]any{"reasoning_effort": "high"}},
		{"plain", `,"reasoning_effort":"high"`, map[string]any{"reasoning_effort": "high"}},
	} {
		m := shapeOn(t, `{"model":"`+tc.model+`"`+tc.extra+`}`, proto.EngineVLLM, ChatLimits{Answer: DefaultMaxTokens})
		if got := thinkingFields(m); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s with %s: %v, want %v", tc.model, tc.extra, got, tc.want)
		}
	}
}

// TestTemplateKwargsLeftWhenMalformed: kwargs that are no object go to the engine as sent, which
// answers for them.
func TestTemplateKwargsLeftWhenMalformed(t *testing.T) {
	for _, model := range []string{"ollama", "enable", "variable", "effort", "plain", "unknown"} {
		for raw, want := range map[string]any{`[]`: []any{}, `"x"`: "x", `5`: 5.0, `true`: true} {
			m := shapeOn(t, `{"model":"`+model+`","chat_template_kwargs":`+raw+`}`, proto.EngineVLLM, ChatLimits{Answer: DefaultMaxTokens})
			if !reflect.DeepEqual(m["chat_template_kwargs"], want) {
				t.Errorf("%s: kwargs %s became %v", model, raw, m["chat_template_kwargs"])
			}
		}
	}
}

func TestTemplateKwargsSpelledExactly(t *testing.T) {
	for body, want := range map[string]string{
		`{"model":"enable","Chat_Template_Kwargs":{"enable_thinking":true}}`: `key "Chat_Template_Kwargs" must be spelled "chat_template_kwargs"`,
		`{"model":"enable","Reasoning":{"enabled":true}}`:                    `key "Reasoning" must be spelled "reasoning"`,
	} {
		_, _, err := ShapeRequest([]byte(body), thinkShared, proto.EngineVLLM, ChatLimits{Answer: DefaultMaxTokens})
		if err == nil || err.Error() != want {
			t.Errorf("%s: err %v, want %s", body, err, want)
		}
	}
}

// TestRelayedCallTurnsThinkingOff: a call relayed to a box carries the switch of the engine its
// card names, for a card from an agent too old to report one.
func TestRelayedCallTurnsThinkingOff(t *testing.T) {
	for name, want := range map[string]map[string]any{
		proto.EngineLMStudio: {"reasoning_effort": "none"},
		proto.EngineVLLM:     kwargs("enable_thinking", false),
	} {
		e := newEnv(t, nil)
		const box = "test-think"
		e.addBox(box, "tok")
		e.addKey("k1", "ctk_one", "", false)
		a := e.connectCard(box, "tok", true, &proto.Card{Hostname: "h", Engine: proto.EngineInfo{Name: name},
			Models: []proto.Model{{Name: "qwen3-8b"}}})
		ch := e.postAsync(box, "ctk_one", chatBody("qwen3-8b", "hi", false))
		f := a.nextReq()
		a.answer(f.ID, "ok")
		if r := recv(t, ch); r.status != 200 {
			t.Fatalf("%s: %d %s", name, r.status, r.body)
		}
		var got map[string]any
		if err := json.Unmarshal(f.Body, &got); err != nil {
			t.Fatal(err)
		}
		if fields := thinkingFields(got); !reflect.DeepEqual(fields, want) {
			t.Errorf("%s: %v, want %v", name, fields, want)
		}
	}
}
