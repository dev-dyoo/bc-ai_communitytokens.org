# Thinking off on every engine, and room for it when it is on

Issue #356. Status: approved 22 December 2026, with the engine rules and a
setting for the room held at the gateway.

## Why

Many reasoning models think by default. Outside Ollama, a call can spend its
whole token limit on reasoning and return an empty answer. Sev, 22 December
2026: "we need thinking off for different inference engines and also extend
the budget for thinking on, keep running into this problem on different
workloads, so a solution would be handy."

## Goals

- A caller who says nothing about thinking gets an answer without it, on every
  engine that can turn it off.
- A caller who asks for thinking gets room to think and still answer.
- Existing scripts and clients gain both without a change.

Outside this change: a thinking switch in the messenger, showing progress
while a model reasons (#285), models a rescan shares (#339), and OpenAI's
Responses API.

## What engines, models and clients support

Read on 22 December 2026 from source at the releases named, official docs and
issue reports, before any engine was run. The trials are at the end. "Kwargs" is `chat_template_kwargs`.

### Engines

| Engine | Off | Limit on the thinking, per request | Can it say whether a model has a switch? |
|---|---|---|---|
| Ollama | `think: false` on `/api/chat`; `reasoning_effort: "none"` on `/v1` from 0.12.4 | none; PR 17566 is open | `/api/show` |
| llama-server | kwargs; `reasoning_effort: "none"` from about b10150 | `reasoning_budget_tokens`, from about b8287 | `/apply-template`, by comparison |
| vLLM | kwargs; `"none"` is refused before 0.18 and leaves thinking on until 0.22 | `thinking_token_budget` from 0.19, an error unless the server was started for it | `/tokenize`, by comparison |
| SGLang | kwargs; `"none"` from 0.5.10 | none on chat | `/v1/tokenize` from 0.5.4, by comparison |
| LM Studio | `reasoning_effort: "none"` from 0.4.8 (user reports); kwargs ignored (user reports) | none found | `/api/v1/models`, which spells it `off` |
| mlx_lm.server | kwargs alone | none | no |
| oMLX, vllm-mlx, KoboldCpp, TabbyAPI, LocalAI, llamafile, TensorRT-LLM | kwargs accepted by all; other fields vary | most have one, under several names | varies |

Sending every form at once fails: TensorRT-LLM refuses unknown fields, and
oMLX refuses settings that disagree.

### Models, from their chat templates

| Group | Models |
|---|---|
| Off with `enable_thinking` | Qwen3, 3.5, 3.6, 3.8 and 4, Gemma 4, GLM 4.5 to 5.2, Nemotron 3, SmolLM3 |
| Off with `thinking` | DeepSeek V3.1, Kimi K2.6, Granite 3.3 |
| Cannot be turned off | QwQ, the DeepSeek-R1 Qwen distill, Qwen3 Thinking releases, gpt-oss (lowest level is low), GLM-5.3, MiniMax M2 |
| Off when nothing is sent | Gemma 4, Qwen3.5 0.8B and 2B, DeepSeek V3.1, Granite 3.3, recent Mistral |

Effort levels differ by model. Qwen4 takes off, low, high and xhigh, and its
template raises an error on "medium" and "none". GLM-5.3 reads "none" as max.

### Clients

- Most send no thinking field unless their user sets one. Hermes sends
  `reasoning_effort: "medium"` unasked.
- `reasoning_effort` is the common field.
- OpenCode, LangChain and Zed send the limit as `max_completion_tokens`.
  LangChain renames the user's `max_tokens` to it. Aider, Goose and Roo Code
  send no limit.
- LangChain drops the reasoning, so its user sees an empty string.

## Approaches to the limit when thinking is on

| Approach | Trade-off |
|---|---|
| 1. The gateway raises the limit | Fixes every engine. An answer can run past the number the caller sent, and a call can hold a box longer. |
| 2. Raise only the ceiling | Keeps the caller's number exactly. A small limit still returns an empty answer. |
| 3. Limit the thinking itself | Leaves room for the answer with certainty. Of the engines on the network's boxes today, llama-server alone takes it without a start flag. |
| **1, with 3 on llama-server (picked)** | Room everywhere, and a sure answer where the engine allows it. |

Human left the choice to Claude. An empty answer serves no caller: the box did
the work and the caller has to ask again.

## Design

Callers choose, the gateway holds the rules and limits, and ct-agent reports
facts. An owner updates ct-agent by hand, with `ct-agent update` (#368), so a
rule kept at the gateway reaches every box with one deploy.

**ct-agent reports which switch a model has**, in a new card field beside
`think_off`. The field is absent when the agent could not find out.

| Engine | How it asks | What it reports |
|---|---|---|
| Ollama | `/api/show`, as today | `think_off`, as today |
| llama-server, vLLM, SGLang | renders one line with the variable true and false, and compares; `enable_thinking` first, then `thinking` | the variable's name, or that there is none |
| LM Studio, on any port | `/api/v1/models` allows `off` or `none` | an effort switch, or that there is none |

**The gateway turns that into the engine's own form:**

| What the card says | Form |
|---|---|
| `think_off` | those fields, as today |
| a variable's name | kwargs with that variable |
| an effort switch | `reasoning_effort: "none"` |
| no switch | none; the call is left as sent |
| the field is absent, as from older agents | by model name (Qwen 3 and 4, Gemma 4): `reasoning_effort: "none"` on LM Studio, kwargs on other engines. On Ollama, none: its agents already report `think_off` |

An Ollama call the native chat cannot carry, such as one with
`response_format`, goes to `/v1` with `reasoning_effort: "none"` on 0.12.4
and later. A caller's own "none" stays beside `think: false`, since an agent
before 0.1.17 passes the body on as it came.

**The gateway shapes the call:**

- Thinking unset or off, in any form: the serving engine's switch replaces the
  caller's form.
- Thinking on, for a model switched by kwargs: the variable is set to true and
  the effort level is dropped, since templates refuse each other's levels.
  Other models get the caller's fields as sent.
- Thinking on, or a model that always thinks (DeepSeek-R1, QwQ, gpt-oss,
  GLM-5.3, MiniMax M2 and names that say thinking or reasoning, unless
  ct-agent found a switch that works; on Ollama, gpt-oss and DeepSeek-R1 think with
  `think: false` too): `max_tokens` and
  `max_completion_tokens` both become four times the answer cap. That is
  16,384 today and at most 32,768, within the model's context, and never
  below what the caller would get now. A picture counts as 16,384 tokens of
  the context at most.
- On llama-server such a call also gets `reasoning_budget_tokens`: the raised
  limit less the caller's own, so the answer keeps the length asked for. A
  budget the caller sent stays.

**One setting for the room.** `admin thinking-tokens` sets the limit for calls
that think, from 1 to 32,768, beside `admin max-tokens`. Unset, it is four
times the answer cap. `off` leaves every limit as it is today.

**The messenger** names the count an answer stopped at when it passed the cap.

**`resilience-kit.py` and `field-guide.py`** ask for thinking off on the first
attempt and allow 4,096 tokens.

## Differences from the issue

- `reasoning_effort: "none"` goes to LM Studio and Ollama's `/v1` alone.
- Generic servers get kwargs, which mlx_lm.server needs.
- DeepSeek-R1 and QwQ get room, since they have no switch.
- A caller's "off" is translated; the issue passes it through unchanged.

## Risks

- A runaway call can hold a box until the existing 10-minute cutoff. At 30
  tokens a second, 16,384 tokens take about 9 minutes. A slow box can reach
  the cutoff where it now returns a cut answer.
- A model's name can mislead, for a renamed or fine-tuned model. An updated
  ct-agent replaces the guess with what it found.
- A caller loses the effort level on models switched by kwargs.
- vLLM and SGLang are covered by tests on their documented replies, with no
  live trial.

## Checks

Tests first for each row above. Then trials on live Ollama, llama-server and
LM Studio, an ADR, the architecture pages, a version bump and `./check.sh`.

## Trials, 22 December 2026

Each call went through a local gateway and a build of this branch's ct-agent to Qwen 3 0.6B with
`max_tokens: 300`, on an M6 Mac mini. The question needs about 500 tokens of
reasoning.

| Engine | Switch on the card | No thinking field | `reasoning_effort: "medium"` | JSON schema, no thinking field |
|---|---|---|---|---|
| Ollama 0.40.22 | `think_off` | answer, no reasoning, 27 tokens | reasoning, then the answer, 496 tokens | answer, no reasoning |
| llama-server b13642 | `enable_thinking` | answer, no reasoning, 27 tokens | reasoning, then the answer, 562 tokens | answer, no reasoning |
| LM Studio, llmster 0.1.6 | `effort` | answer, no reasoning, 27 tokens | reasoning, then the answer, 562 tokens | answer, no reasoning |

- LM Studio ignored `chat_template_kwargs`: with `enable_thinking` false it
  spent all 300 tokens on reasoning and returned an empty answer.
- LM Studio took `reasoning_effort: "none"` on Qwen 2.5 0.5B, a model without
  reasoning, with status 200 and an answer, so the rule by name stays.
- LM Studio on a port other than 1234 has no name in its replies, so the agent
  also asks a nameless server for `/api/v1/models`.
