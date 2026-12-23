# 0050. The gateway turns thinking off in each engine's form, and gives calls that think room

## Status

Proposed

## Context

Many reasoning models think unless a call says otherwise. ct-agent reports `think_off` for an Ollama model that thinks, and the gateway merges it into a call that names no choice. On every other engine a call could spend its whole token limit on reasoning and return an empty answer (issue #356).

Each engine spells "off" its own way. llama-server, vLLM and SGLang read a template variable in `chat_template_kwargs`, named `enable_thinking` for most models and `thinking` for DeepSeek V3.1 and a few others. LM Studio ignores that field and reads `reasoning_effort: "none"`, and so does Ollama's `/v1` from 0.12.4. Sending every form at once fails on engines that refuse unknown or conflicting fields. Some models, such as DeepSeek-R1, QwQ and gpt-oss, have no switch.

A caller who wants reasoning meets the other half of the problem: `max_tokens` counts reasoning and answer together, so a limit chosen for the answer leaves too little for both.

Owners update ct-agent by hand. A rule kept at the gateway reaches every box with one deploy.

## Decision

- Callers choose, the gateway holds the rules and the limits, and ct-agent reports facts.
- ct-agent finds each model's switch when it starts, without generating a token. On llama-server, vLLM and SGLang it renders one line through the model's template with the variable on and off, and compares. On LM Studio it reads the reasoning options in `/api/v1/models`. The card carries the result as `think_switch`: `enable_thinking`, `thinking`, `effort`, `none`, or absent when the engine could not say.
- The gateway writes "off" in the form the serving model takes, for a call that names no choice and for one that asks for off in any form: `false`, `0`, `"none"` or `"off"`. For a card without `think_switch`, it goes by the model's name (Qwen 3 and 4, Gemma 4) and the engine's.
- For a call that asks for thinking on a model with a template variable, the gateway sets the variable and drops the effort level, since templates refuse each other's levels.
- An Ollama call whose caller sent "none" keeps it beside `think: false`: an agent before 0.1.17 passes such a call to `/v1` as it came, and `/v1` reads only the effort.
- A call that thinks gets a higher limit: four times the answer cap, at most 32,768, within the model's context, and never less than it would get otherwise. On llama-server it also gets `reasoning_budget_tokens`, the raised limit less the caller's own, so the answer keeps the length asked for. A call thinks when its caller asks, unless the card says `none`, and when its model is known by name to think on every call (DeepSeek-R1, QwQ, gpt-oss, GLM 5.3, MiniMax M2, and names that say thinking or reasoning), unless ct-agent found a switch that works. Ollama's `think_off` is no such proof: on 0.40.22, gpt-oss 20B and DeepSeek-R1 1.5B reason with `think: false`.
- `ct-gateway admin thinking-tokens N` sets that limit, from 1 to 32,768, and `off` turns the room off. For an N at or below the answer cap, the command says that only a call that asks for fewer than N tokens gets more room.
- ct-agent writes `think: false` as `reasoning_effort: "none"` when a call goes through Ollama's `/v1`, on 0.12.4 and later.

## Consequences

- Scripts and clients get answers without a change. Trials on 22 December 2026 with a Qwen 3 0.6B model and `max_tokens: 300`, on Ollama 0.40.22, llama-server b13642 and LM Studio's llmster 0.1.6: each engine answered with no reasoning by default, and reasoned and then answered when asked to. Before the switch was found, LM Studio returned 300 tokens of reasoning and an empty answer to the same call.
- With `think: false`, `max_tokens: 300` and an arithmetic question on Ollama, DeepSeek-R1 1.5B gave an empty answer in 3 of 3 calls and gpt-oss 20B in 1 of 3. With 16,384 tokens all six answered.
- vLLM and SGLang are covered by tests on their documented replies. They have had no live trial.
- An answer to a call that thinks can run past the number the caller sent. The messenger names the count such an answer stopped at.
- A call that thinks can hold a slot longer, up to the existing 10 minute cutoff. At 30 tokens a second, 16,384 tokens take about 9 minutes.
- The gateway deploys before anyone runs the new example scripts. They send `chat_template_kwargs` on the first try, and today's gateway leaves it in, which sends a call on an Ollama box to `/v1` with thinking on.
- ct-agent asks llama-server with `autoload=false`, since a server that routes to several models would load each one to render it. A model that is not loaded gets the rule by name.
- A renamed model on an older agent can be guessed wrongly. An updated agent replaces the guess with what it found.
- `ct-agent` becomes 0.1.17.

## Options turned down

- **Keep the rules in ct-agent.** Each rule would wait for every owner to update.
- **Fold `think_off` into `think_switch`.** Agents up to 0.1.16 send `think_off` alone, and ct-agent reads it to choose Ollama's native chat, so both fields stay.
- **Raise the ceiling alone.** A caller's small limit still returns an empty answer.
- **Treat `max_completion_tokens` as a strict total.** OpenCode, LangChain and Zed send a user's answer limit under that name, so their users would keep getting empty answers.
- **Limit the thinking on every engine.** Of the engines read, llama-server alone takes a budget per request without a start flag.
- **Have the gateway read prompts to judge how much room a call needs.** The gateway stays content-blind (ADR 0029).
