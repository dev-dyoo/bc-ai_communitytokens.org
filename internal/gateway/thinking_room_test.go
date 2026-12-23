package gateway

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// TestThinkingOnGetsRoom: a call that thinks, by the caller's choice or because its model always
// does, gets the thinking limit, so the reasoning leaves room for the answer. Every other call
// keeps its own limit.
func TestThinkingOnGetsRoom(t *testing.T) {
	const room = 16384
	long := strings.Repeat("a", 24000)
	for _, tc := range []struct {
		name, model, extra string
		thinking           int
		key                string
		want               any // nil: absent
	}{
		{"think true", "ollama", `,"think":true,"max_tokens":700`, room, "max_tokens", 16384.0},
		{"a think level", "ollama", `,"think":"high","max_tokens":700`, room, "max_tokens", 16384.0},
		{"an effort", "enable", `,"reasoning_effort":"high","max_tokens":700`, room, "max_tokens", 16384.0},
		{"reasoning", "enable", `,"reasoning":{"enabled":true},"max_tokens":700`, room, "max_tokens", 16384.0},
		{"a template variable", "enable", `,"chat_template_kwargs":{"enable_thinking":true},"max_tokens":700`, room, "max_tokens", 16384.0},
		{"no limit of the caller's", "enable", `,"think":true`, room, "max_tokens", 16384.0},
		{"asked of a model nobody knows", "unknown", `,"think":true,"max_tokens":700`, room, "max_tokens", 16384.0},
		{"a model that always thinks", "deepseek-r1:7b", `,"max_tokens":700`, room, "max_tokens", 16384.0},
		{"a model that always thinks, asked not to", "deepseek-r1:7b", `,"think":false,"max_tokens":700`, room, "max_tokens", 16384.0},
		{"a model that thinks through Ollama's off", "gpt-oss:20b", `,"max_tokens":700`, room, "max_tokens", 16384.0},
		{"a model that thinks through Ollama's off, asked not to", "gpt-oss:20b", `,"think":false,"max_tokens":700`, room, "max_tokens", 16384.0},
		{"a switch the engine showed outweighs the name", "openai/gpt-oss-20b", `,"max_tokens":700`, room, "max_tokens", 700.0},
		{"a name that says thinking", "moonshotai/Kimi-K2-Thinking", `,"reasoning_effort":"high","max_tokens":700`, room, "max_tokens", 16384.0},
		{"a reasoning budget", "enable", `,"reasoning":{"max_tokens":2000},"max_tokens":700`, room, "max_tokens", 16384.0},
		{"max_completion_tokens", "enable", `,"think":true,"max_completion_tokens":900`, room, "max_completion_tokens", 16384.0},
		{"max_tokens beside max_completion_tokens", "enable", `,"think":true,"max_completion_tokens":900`, room, "max_tokens", 16384.0},
		{"max_completion_tokens the caller left out", "enable", `,"think":true,"max_tokens":700`, room, "max_completion_tokens", nil},
		{"a small context bounds it", "small", `,"think":true,"messages":[]`, room, "max_tokens", 8192.0 - 2 - 512},
		{"a prompt that fills the context", "small", `,"think":true,"max_tokens":700,"messages":["` + long + `"]`, room, "max_tokens", 700.0},
		{"tools count against the context", "small", `,"think":true,"max_tokens":700,"messages":[],"tools":["` + long + `"]`, room, "max_tokens", 700.0},
		{"a room below the caller's limit", "enable", `,"think":true,"max_tokens":3000`, 2000, "max_tokens", 3000.0},
		{"off", "enable", `,"think":false,"max_tokens":700`, room, "max_tokens", 700.0},
		{"nothing said", "enable", `,"max_tokens":700`, room, "max_tokens", 700.0},
		{"a model with no switch", "plain", `,"reasoning_effort":"high","max_tokens":700`, room, "max_tokens", 700.0},
		{"room turned off", "enable", `,"think":true,"max_tokens":700`, 0, "max_tokens", 700.0},
	} {
		m := shapeOn(t, `{"model":"`+tc.model+`"`+tc.extra+`}`, proto.EngineVLLM, ChatLimits{Answer: DefaultMaxTokens, Thinking: tc.thinking})
		if got := m[tc.key]; got != tc.want {
			t.Errorf("%s: %s %v, want %v", tc.name, tc.key, got, tc.want)
		}
	}
}

// TestRoomByEngine: a switch guessed from the name is no proof that it works, so a model that always
// thinks gets room beside it. On Ollama a card without ThinkOff is a model that cannot think, so
// an effort its client sends unasked leaves the caller's limit alone.
func TestRoomByEngine(t *testing.T) {
	for _, tc := range []struct {
		engine, model, extra string
		want                 float64
	}{
		{proto.EngineVLLM, "deepseek-ai/DeepSeek-R1-0528-Qwen3-8B", ``, 16384},
		{proto.EngineLMStudio, "deepseek/deepseek-r1-0528-qwen3-8b", ``, 16384},
		{proto.EngineVLLM, "Qwen/Qwen4-35B-A3B", ``, 300},
		{proto.EngineOllama, "llama3.1:8b", `,"reasoning_effort":"medium"`, 300},
		{proto.EngineOllama, "llama3.1:8b", `,"think":true`, 300},
		{proto.EngineOllama, "deepseek-r1:7b", ``, 16384},
		{proto.EngineVLLM, "llama3.1:8b", `,"reasoning_effort":"medium"`, 16384},
	} {
		m := shapeOn(t, `{"model":"`+tc.model+`","max_tokens":300`+tc.extra+`}`, tc.engine, ChatLimits{Answer: DefaultMaxTokens, Thinking: 16384})
		if m["max_tokens"] != tc.want {
			t.Errorf("%s on %s with %q: max_tokens %v, want %v", tc.model, tc.engine, tc.extra, m["max_tokens"], tc.want)
		}
	}
}

// TestRoomFitsTheContext: an engine refuses a call whose prompt and limit together pass the
// context, and Qwen's tokenizer reads each digit as a token of its own.
func TestRoomFitsTheContext(t *testing.T) {
	const context, digits = 32768, 20000
	shared := []proto.Model{{Name: "m", ContextLength: context, ThinkSwitch: proto.SwitchEnableThinking}}
	body := `{"model":"m","think":true,"messages":[{"role":"user","content":"` + strings.Repeat("3,", digits/2) + `"}]}`
	out, _, err := ShapeRequest([]byte(body), shared, proto.EngineVLLM, ChatLimits{Answer: DefaultMaxTokens, Thinking: 16384})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got.MaxTokens <= DefaultMaxTokens || digits+got.MaxTokens > context {
		t.Errorf("max_tokens %d beside a prompt of %d tokens in a context of %d", got.MaxTokens, digits, context)
	}
}

// TestPictureLeavesRoom: a picture in a message is base64 text many times longer than the tokens
// the model reads it as, so it counts as pictureTokens at most.
func TestPictureLeavesRoom(t *testing.T) {
	picture := func(kind string, n int) string {
		return `{"type":"image_url","image_url":{"url":"data:` + kind + `;base64,` + strings.Repeat("A", n) + `"}}`
	}
	for _, tc := range []struct {
		name, parts string
		context     int
		want        float64
	}{
		{"a photo", picture("image/jpeg", 400_000), 131072, 16384},
		{"two photos", picture("image/jpeg", 400_000) + "," + picture("image/png", 400_000), 131072, 16384},
		{"slashes escaped", strings.ReplaceAll(picture("image/jpeg", 400_000), "/", `\/`), 131072, 16384},
		{"more photos than the context holds", strings.Repeat(picture("image/jpeg", 40_000)+",", 8) + picture("image/jpeg", 40_000), 131072, 300},
		{"a context one photo can fill", picture("image/jpeg", 400_000), 16384, 300},
		{"a picture the engine fetches", `{"type":"image_url","image_url":{"url":"https://example.org/a.png"}}`, 20000, 20000 - 16384 - 512},
		{"text as long as a photo", `{"type":"text","text":"` + strings.Repeat("A", 400_000) + `"}`, 131072, 300},
	} {
		shared := []proto.Model{{Name: "seer", ContextLength: tc.context, ThinkSwitch: proto.SwitchEnableThinking}}
		body := `{"model":"seer","think":true,"max_tokens":300,"messages":[{"role":"user","content":[` + tc.parts + `]}]}`
		out, _, err := ShapeRequest([]byte(body), shared, proto.EngineVLLM, ChatLimits{Answer: DefaultMaxTokens, Thinking: 16384})
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		var got map[string]any
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		// The rest of the message counts for a few tokens.
		const slack = 200
		if n, ok := got["max_tokens"].(float64); !ok || n > tc.want || n < tc.want-slack {
			t.Errorf("%s: max_tokens %v, want %v or up to %d less", tc.name, n, tc.want, slack)
		}
	}
}

// TestThinkingBudgetOnLlamaServer: llama-server takes a limit on the reasoning alone, so the
// answer keeps the length the caller asked for.
func TestThinkingBudgetOnLlamaServer(t *testing.T) {
	for _, tc := range []struct {
		engine, extra string
		want          any // nil: absent
	}{
		{proto.EngineLlama, `,"think":true,"max_tokens":700`, 15684.0},
		{proto.EngineLlama, `,"think":true,"max_tokens":700,"reasoning_budget_tokens":50`, 50.0},
		{proto.EngineLlama, `,"think":true,"max_tokens":700,"thinking_budget_tokens":50`, nil},
		{proto.EngineLlama, `,"max_tokens":700`, nil},
		{proto.EngineVLLM, `,"think":true,"max_tokens":700`, nil},
	} {
		m := shapeOn(t, `{"model":"enable"`+tc.extra+`}`, tc.engine, ChatLimits{Answer: DefaultMaxTokens, Thinking: 16384})
		if got := m["reasoning_budget_tokens"]; got != tc.want {
			t.Errorf("%s with %s: reasoning_budget_tokens %v, want %v", tc.engine, tc.extra, got, tc.want)
		}
	}
}

// TestThinkingTokensOf: unset, or a value admin thinking-tokens would refuse, is four times the
// answer cap, up to the ceiling.
func TestThinkingTokensOf(t *testing.T) {
	for _, tc := range []struct {
		setting      string
		answer, want int
	}{
		{"", 4096, 16384}, {"", 100, 400}, {"", 8192, 32768}, {"", 20000, 32768},
		{"off", 4096, 0}, {"1", 4096, 1}, {"32768", 4096, 32768},
		{"0", 4096, 16384}, {"32769", 4096, 16384}, {"-1", 4096, 16384}, {"lots", 4096, 16384},
	} {
		if got := thinkingTokensOf(tc.setting, tc.answer); got != tc.want {
			t.Errorf("setting %q under a cap of %d: %d, want %d", tc.setting, tc.answer, got, tc.want)
		}
	}
}

// TestThinkingTokensSetting: admin thinking-tokens changes the limit of a relayed call that
// thinks within 2 s, and leaves the answer cap the pages show alone.
func TestThinkingTokensSetting(t *testing.T) {
	fc := newFakeClock()
	e := newGatewayEnv(t, fc, func(g *Gateway) { g.Chat = chat404 })
	card := testCard("sevs-mbp")
	en := e.enroll("sevslaptop", card, "")
	e.addKey("key_consumer", "ctk_consumer", "", false)
	a := e.connectCard("sevslaptop", en.token, true, &card)
	sent := func() any {
		t.Helper()
		ch := e.postAsync("sevslaptop", "ctk_consumer", `{"model":"qwen4:35b-a3b","messages":[],"think":true,"max_tokens":700}`)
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
	if got := sent(); got != 16384.0 {
		t.Errorf("before any admin thinking-tokens: max_tokens %v, want 16384", got)
	}
	for _, tc := range []struct {
		arg  string
		want float64
	}{{"8192", 8192}, {"off", 700}} {
		e.mustAdmin("thinking-tokens", tc.arg)
		fc.Advance(2 * time.Second)
		if got := sent(); got != tc.want {
			t.Errorf("2 s after thinking-tokens %s: max_tokens %v, want %v", tc.arg, got, tc.want)
		}
	}
	var site map[string]any
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/site", nil)
	r.Host = "communitytokens.org"
	e.serve(r).want(t, 200).decode(t, &site)
	if site["max_tokens"] != 4096.0 {
		t.Errorf("/api/site max_tokens %v, want the answer cap", site["max_tokens"])
	}
}

func TestAdminThinkingTokens(t *testing.T) {
	e := newGatewayEnv(t, nil)
	if line := "\n  thinking-tokens N|off    allow N tokens to a call that thinks, 1 to 32768 (default 4 times max-tokens); off raises no limit\n"; !strings.Contains(AdminUsage, line) {
		t.Errorf("the usage lacks %q:\n%s", line, AdminUsage)
	}
	// A limit no higher than the answer cap leaves a call that asks for the whole cap as it was.
	const belowCap = "the answer cap is 4096 tokens, so only a call that asks for fewer than this limit gets more room\n"
	for arg, want := range map[string]string{
		"1":     "1 token for a call that thinks\n" + belowCap,
		"4096":  "4096 tokens for a call that thinks\n" + belowCap,
		"4097":  "4097 tokens for a call that thinks\n",
		"8192":  "8192 tokens for a call that thinks\n",
		"32768": "32768 tokens for a call that thinks\n",
		"off":   "calls that think keep the answer cap\n",
	} {
		if out := e.mustAdmin("thinking-tokens", arg); out != want {
			t.Errorf("thinking-tokens %s printed %q, want %q", arg, out, want)
		}
		if v, _ := e.st.Setting(t.Context(), "thinking_tokens"); v != arg {
			t.Errorf("thinking-tokens %s stored %q", arg, v)
		}
	}
	e.mustAdmin("max-tokens", "1000")
	if out, want := e.mustAdmin("thinking-tokens", "2048"), "2048 tokens for a call that thinks\n"; out != want {
		t.Errorf("thinking-tokens 2048 under a cap of 1000 printed %q, want %q", out, want)
	}
	for _, bad := range []string{"0", "32769", "-1", "1.5", "lots"} {
		out, err := e.admin("thinking-tokens", bad)
		if err == nil || !strings.Contains(err.Error(), "1 to 32768, or off") || out != "" {
			t.Errorf("thinking-tokens %q: %v, printed %q; want a refusal naming 1 to 32768, or off", bad, err, out)
		}
	}
	for _, bad := range [][]string{{""}, {}, {"10", "20"}} {
		out, err := e.admin(append([]string{"thinking-tokens"}, bad...)...)
		if err == nil || !strings.Contains(err.Error(), "needs one argument") || out != "" {
			t.Errorf("thinking-tokens %q: %v, printed %q; want a refusal", bad, err, out)
		}
	}
	if v, _ := e.st.Setting(t.Context(), "thinking_tokens"); v != "2048" {
		t.Errorf("a refused thinking-tokens changed the setting to %q", v)
	}
}
