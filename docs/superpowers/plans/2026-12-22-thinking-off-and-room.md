# Thinking off on every engine, and room when it is on: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A call that does not ask for thinking gets none on any engine that can turn it off, and a call that thinks gets room to answer.

**Architecture:** ct-agent reports which switch a model has in a new card field. The gateway holds the engine rules: it turns the caller's choice into the serving engine's form, and raises the token limit for calls that think. One admin setting controls that limit.

**Tech Stack:** Go (gateway, agent), JavaScript (messenger), Python 3 (example scripts).

**Spec:** `docs/design/2026-12-22-thinking-off-and-room-design.md` (issue #356)

## Global Constraints

- Work in `/Volumes/RockyData/repos/ct-think-off`, branch `feat/think-off-engines`.
- Thinking is off unless the caller asks for it. The caller's limit stays when thinking is off.
- Thinking limit: unset is `min(4 * answer cap, 32768)`; a number from 1 to 32768; `off` raises nothing.
- Prompt and answer text stays out of logs and storage.
- `thinkOff` keeps its signature `(off, numCtx, read)`, so draft #339 still fits.
- House prose: no em dashes, no "X, not Y", Canadian spelling. No attribution lines in commits.
- Load the `test-writing` skill before touching tests. Watch each new test fail first.
- The two uncommitted draft test files predate the final design. Tasks 1 to 4 rewrite them.

## Review Focus

1. A box on an older ct-agent: the gateway goes by engine and model name (Task 1).
2. `chat_template_kwargs` that is null, an array or a string: passed on as sent, no panic (Task 1).
3. A caller sending both an "on" and an "off" form: on wins, and the engine gets one form (Task 1).
4. A long prompt on a small context: the limit stays at the caller's own (Task 2).
5. An engine that hangs on the render: startup goes on within `ShowWait`, switch unknown (Task 3).

---

### Task 1: The gateway turns thinking off in each engine's form

**Files:**
- Modify: `internal/proto/frame.go` (Model)
- Create: `internal/gateway/thinking.go`
- Modify: `internal/gateway/proxy.go` (`shapedKeys`, `ShapeRequest`, `prepareRelay`), `internal/gateway/hub.go` (beside `models`)
- Test: `internal/gateway/thinking_test.go` (rewrite), `proxy_test.go`, `fuzz_test.go`

**Interfaces:**
- Produces, in `proto`: `Model.ThinkSwitch string` with tag `json:"think_switch,omitempty"`, and constants `SwitchEnableThinking = "enable_thinking"`, `SwitchThinking = "thinking"`, `SwitchEffort = "effort"`, `SwitchNone = "none"`. Empty means unknown. An unlisted value counts as unknown.
- Produces, in `gateway`:
  - `type ChatLimits struct { Answer, Thinking int }`. `Thinking` 0 raises nothing.
  - `ShapeRequest(body []byte, shared []proto.Model, engineName string, lim ChatLimits) ([]byte, string, error)`
  - `func (h *Hub) modelsAndEngine(box string) (models []proto.Model, engine string)`, read under one lock.
  - `func shapeThinking(req map[string]json.RawMessage, m proto.Model, engine string) (thinks bool)`

**Rules for `shapeThinking`:**

- Forms read: `think`, `reasoning_effort`, `reasoning` (`enabled`, `effort`), and `enable_thinking` and `thinking` inside `chat_template_kwargs`. `false`, `"none"` and `"off"` mean off. `null` and `""` mean unset. Any other value means on. One "on" outweighs any "off".
- Switch, in order: `ThinkOff`; `ThinkSwitch`; for Ollama, none; else by name. `qwen-?[34]` or `gemma-?4` in the lower-cased name, without `coder`, `instruct`, `thinking`, `embed` or `rerank`, gives the effort switch on LM Studio and `enable_thinking` elsewhere.
- Off or unset, with a switch: remove every form above, then merge the switch's fields. Other kwargs stay. An emptied kwargs object is removed.
- On, with a kwargs switch: remove every form, then set that variable to true.
- Any other case, or kwargs that are not an object: leave the body as sent.
- `thinks` is true when the caller asked for thinking and the switch is not none, or when the switch is none or unknown and the name matches `deepseek-?r1`, `qwq`, `gpt-?oss`, `glm-?5\.3`, `minimax-?m2` or `qwen3.*thinking`.
- Add `chat_template_kwargs` and `reasoning` to `shapedKeys`.

- [ ] **Step 1: Write the failing tests** in `thinking_test.go`:
  - `TestThinkingOffInTheEnginesOwnForm`: keep the draft's caller forms, and add `"reasoning":{"enabled":false}`. Models: `ThinkOff`, each `ThinkSwitch`, and none. `max_tokens` stays 4096.
  - `TestThinkingOffByName`: no card field. `Qwen/Qwen4-35B-A3B` gives `{"enable_thinking":false}` on vLLM and on `OpenAI-compatible server`, `reasoning_effort: "none"` on LM Studio, and no field on Ollama. `qwen3-coder` gives no field anywhere.
  - `TestThinkingOnInTheEnginesOwnForm`: `reasoning_effort: "medium"` on an `enable_thinking` model gives kwargs true and no effort. On an effort model it stays. `think:false` with effort `"high"` counts as on.
  - `TestTemplateKwargsLeftWhenMalformed`: `null`, `[]` and `"x"` cause no error and no panic; shaping twice gives the same bytes.
  - Keep `TestTemplateKwargsSpelledExactly`.
- [ ] **Step 2: Update the existing tests.** Pass `ChatLimits{Answer: n}` at each call in `proxy_test.go` and `fuzz_test.go`. Change "reasoning_effort left alone" to expect `think: false` and no `reasoning_effort`. Add fuzz seeds for each form and models with each switch.
- [ ] **Step 3: Run** `go test ./internal/gateway -run 'Thinking|TemplateKwargs|ShapeRequest' -count=1`. Expected: build failure, undefined `ChatLimits`.
- [ ] **Step 4: Implement**, with `prepareRelay` passing the engine from `modelsAndEngine`.
- [ ] **Step 5: Run** the same command, then `go test ./internal/gateway -run '^$' -fuzz FuzzShapeRequest -fuzztime 20s`. Expected: both pass.
- [ ] **Step 6: Commit** `feat(gateway): turn thinking off in each engine's own form`

### Task 2: Room for calls that think, and the setting

**Files:**
- Modify: `internal/gateway/thinking.go`, `proxy.go` (`maxTokens` cache, `prepareRelay`), `api.go:52` (setting name), `admin.go`, `deploy/admin.sh` (usage comment)
- Test: `thinking_test.go`, `proxy_test.go`, `api_test.go`, `fuzz_test.go`

**Interfaces:**
- Consumes: `shapeThinking`, `ChatLimits`.
- Produces:
  - `settingThinkingTokens = "thinking_tokens"`
  - `func thinkingTokensOf(v string, answer int) int`: `"off"` is 0; 1 to 32768 is itself; anything else is `min(4*answer, maxTokensCeiling)`
  - `func (p *Proxy) chatLimits(ctx context.Context) (ChatLimits, error)`: both settings, read at most once in `capTTL`. `maxTokens` stays for the pages.
  - `func giveRoom(req map[string]json.RawMessage, m proto.Model, engineName string, limit int)`, called when `thinks` is true and `lim.Thinking > 0`

**Rules for `giveRoom`:**

- `own` is the caller's limit after today's capping: the smaller of `max_tokens` and `max_completion_tokens` when both were sent, otherwise the one sent, otherwise the cap.
- `room` is `lim.Thinking`. With a known context it is at most `ContextLength - half the bytes of messages and tools - 512`. Measure those bytes after `json.Marshal`, so shaping twice agrees.
- When `room` is at most `own`, change nothing. Otherwise set `max_tokens` to `room`, and `max_completion_tokens` too when it was sent.
- On `llama.cpp llama-server`, also set `reasoning_budget_tokens` to `room - own`, unless the caller sent it or `thinking_budget_tokens`.

- [ ] **Step 1: Write the failing tests:**
  - `TestThinkingOnGetsRoom`, with `Thinking: 16384`: a limit of 700 becomes 16384 for each "on" form and for `deepseek-r1:7b` with no switch. `max_completion_tokens: 900` becomes 16384 in both fields. A context of 8192 with `"messages":[]` gives 7679. A 24,000-byte prompt there keeps 700. Off keeps 700. A `SwitchNone` model named `plain` keeps 700 with effort `"high"`. `Thinking: 0` keeps 700.
  - `TestThinkingBudgetOnLlamaServer`: `max_tokens: 700` gives `reasoning_budget_tokens` 15684; a caller's budget of 50 stays; vLLM gets none.
  - `TestThinkingTokensSetting`, on the pattern of `TestMaxTokensSetting`: 16384 by default; 8192 within 2 s of `admin thinking-tokens 8192`; the caller's own limit after `off`; `/api/site` still shows the answer cap.
  - `TestAdminThinkingTokens`: prints `8192 tokens for a call that thinks` and `calls that think keep the answer cap`; refuses 0, 32769 and `lots`, naming `1 to 32768, or off`.
  - `checkShaped` in the fuzz test allows up to the thinking limit when the body thinks, and the fuzz limits set `Thinking: 16384`.
- [ ] **Step 2: Run** `go test ./internal/gateway -run 'Thinking|MaxTokens|Admin' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement.** Usage line: `  thinking-tokens N|off    allow N tokens to a call that thinks, 1 to 32768 (default 4 times max-tokens); off raises no limit`
- [ ] **Step 4: Run** the same command and the 20 s fuzz run. Expected: pass.
- [ ] **Step 5: Commit** `feat(gateway): give calls that think room to answer, with an admin setting`

### Task 3: ct-agent reports each model's switch

**Files:**
- Create: `internal/agent/thinkswitch.go`
- Modify: `internal/agent/agent.go` (enroll loop near line 944, `prepare` near line 1417 and its start lines)
- Test: `internal/agent/thinkoff_test.go` (rewrite), `engines_test.go` (a `render http.HandlerFunc` field served for `/tokenize`)

**Interfaces:**
- Consumes: `proto.Model.ThinkSwitch` and its constants.
- Produces: `func thinkSwitch(ctx context.Context, client *http.Client, info proto.EngineInfo, model string, wait time.Duration) string`

**Rules:**

- llama-server: `POST /apply-template`, comparing `prompt`. vLLM: `POST /tokenize`. Other servers: `POST /v1/tokenize`. The last two compare `tokens`. The body holds `model`, one user message `hi`, and `chat_template_kwargs` with the variable true, then false.
- Try `enable_thinking`, then `thinking`. The first whose two replies differ is the switch. If neither differs, `SwitchNone`. Any failed or empty reply gives `""`.
- LM Studio: `GET /api/v1/models`, matching `key` or a loaded instance's `id`. `allowed_options` holding `off` or `none` gives `SwitchEffort`. A listed model without it gives `SwitchNone`. An unlisted model or a failed read gives `""`.
- Ollama: `""`, with no request.
- `wait` bounds the whole function.

- [ ] **Step 1: Write the failing tests:**
  - `TestThinkSwitchPerEngine`: the draft's table, with these expected switch names and `""` where the engine cannot say.
  - `TestThinkSwitchGivesUp`: a handler that blocks until the test ends; with a wait of 100 ms the result is `""` within 3 s.
  - `TestThinkSwitchOnTheCard`: the hello card holds `enable_thinking`, and run prints `qwen2.5-7b: thinking off unless a caller asks for it`.
- [ ] **Step 2: Run** `go test ./internal/agent -run ThinkSwitch -count=1`. Expected: build failure, undefined `thinkSwitch`.
- [ ] **Step 3: Implement**, and set the field in both loops.
- [ ] **Step 4: Run** `go test ./internal/agent -run 'ThinkSwitch|OpenAIEngines|Native|ThinkOff' -count=1`. Expected: pass.
- [ ] **Step 5: Commit** `feat(agent): report how each model's thinking turns off`

### Task 4: Ollama calls the native chat cannot carry

**Files:**
- Modify: `internal/agent/agent.go` (`relay` struct, `prepare`, `chat`, `Version` to the next free number, 0.1.17 today), `cmd/ct-agent/main_test.go:248`
- Test: `internal/agent/thinkoff_test.go`

**Interfaces:**
- Produces: `relay.v1Off bool`, true for Ollama 0.12.4 and later; `func atLeast(version string, major, minor, patch int) bool`, false for a version it cannot read.

- [ ] **Step 1: Write the failing tests:** keep `TestV1KeepsThinkingOff` (a `response_format` call with `think: false` reaches `/v1` with `reasoning_effort: "none"` and no `think`). Add an Ollama 0.12.3 case where the body arrives as sent, and a `think: true` case that arrives as sent. `TestAtLeast`: `0.12.4`, `0.40.21` and `1.0.0` true; `0.12.3`, `0.9.0`, `""` and `dev` false.
- [ ] **Step 2: Run** `go test ./internal/agent -run 'V1Keeps|AtLeast' -count=1`. Expected: FAIL.
- [ ] **Step 3: Implement** in the `gap != ""` branch of `chat`, only when the body's `think` is false.
- [ ] **Step 4: Run** `go test ./internal/agent ./cmd/ct-agent -count=1`. Expected: pass.
- [ ] **Step 5: Commit** `fix(agent): keep thinking off when a call goes through Ollama's /v1`

### Task 5: The messenger's line and the example scripts

**Files:**
- Modify: `web/chat/messenger.js` (near line 5161), `examples/resilience-kit.py` (`Pool.chat`, `_chat_once`, the retry counts), `examples/field-guide.py` (the same)
- Test: `test/browser/limits_test.go`, `examples/test_resilience_kit.py`, `examples/test_field_guide.py`

- [ ] **Step 1: Write the failing tests:**
  - Browser: an answer with `finish: "length"` and `completion: 16384` under a 4096 cap shows `cutLine("16,384")`.
  - Python, both scripts, on a loopback server: the first request holds `chat_template_kwargs.enable_thinking` false and `max_tokens` 4096 when the caller passes 700. A reply with `finish_reason: "stop"` and 5,000 completion tokens is accepted. A spent reply is sent once, and the next try goes to another box.
- [ ] **Step 2: Run** `python3 examples/test_resilience_kit.py`, `python3 examples/test_field_guide.py` and `./test.sh browser`. Expected: the new cases fail.
- [ ] **Step 3: Implement.** The messenger passes `Math.max(cap, completion)` when `cap` is known. The scripts send `max(max_tokens, 4096)` and `THINKING_OFF` on every call. The same-box retry and its `thinking_retry` counts go, since a retry would repeat the same request. `capped` reads `finish_reason`, and compares counts only when that is missing.
- [ ] **Step 4: Run** the same three commands. Expected: pass.
- [ ] **Step 5: Commit** `fix(examples): ask for thinking off first, and name the limit an answer stopped at`

### Task 6: Records, live trials and the full checks

**Files:**
- Create: `docs/adr/NNNN-the-gateway-holds-the-thinking-rules.md`, the next number free on main and in open pull requests
- Modify: `docs/architecture/3-components-agent.md`, `3-components-gateway.md` (settings row, line 252), `1-system-context.md` (admin list, line 118), `5-dynamic-chat-call.md` (lines 115, 142, 346), `6-security-privacy-and-limits.md` (line 190), the comments on `ThinkOff` in `frame.go` and on `uncarried`, and the spec with the trial results

- [ ] **Step 1: Write the ADR and doc edits.** The ADR records the split (callers choose, the gateway holds rules and limits, ct-agent reports facts), the setting, and the options turned down: rules in ct-agent, a ceiling alone, `max_completion_tokens` as a strict total, and the gateway reading prompts.
- [ ] **Step 2: Live trials**, each through a local gateway and ct-agent, on Ollama, llama-server and LM Studio with a small Qwen 3 model:
  1. No thinking field and `max_tokens: 300`: an answer, and no reasoning.
  2. `reasoning_effort: "medium"` and `max_tokens: 300`: reasoning, then an answer.
  3. On LM Studio, `reasoning_effort: "none"` to a model without reasoning: record the status.

  An engine that cannot run here is reported to Human as untried before a pull request opens. If trial 3 returns an error, drop the by-name guess on LM Studio.
- [ ] **Step 3: Run** `./check.sh`, `./test.sh selftest`, `./test.sh integration` and `./test.sh browser`, one at a time on an idle machine. Expected: all pass.
- [ ] **Step 4: Commit** `docs: record the thinking rules and the trials`
- [ ] **Step 5: Draft the pull request text and the reply to MrScripty on #356** on a page for Human. Recheck #356, #339 and open pull requests before posting.
