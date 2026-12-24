# 0034. ct-agent preloads the box's first shared model, and "auto" prefers a model the box reports loaded, which the gateway keeps private

## Status

Proposed. Amended by ADR 0058: the menu label, and how the router chooses among boxes.

## Context

A chat that reaches an unloaded model waits for the load. On the one online box that shares two chat models, a qwen4-64k load takes a median 10.2 s (n=26) and a qwen3.5:4b load 1.4 s. On 18 December 2026 at 18:46Z a qwen4-64k chat there waited 13.8 s for its first token, 10.8 s of it the load. Of 121 streamed calls on the network, 55% came more than 5 minutes after the previous call on their box and model. The target is the first answer word within 3 s (`docs/design/2026-12-18-chat-latency-design.md`, on `docs/chat-latency-budget`, pull request #289; issues #279 and #280).

Before this record, `ct-agent` loaded nothing at start and sent the engine nothing while idle; PR #277 refreshes a model's keep-alive after a call through Ollama's `/v1` API. For the model name `auto`, the router took each box's first chat model in card order, whatever its size or load state (`pickAutoModel`). ADR 0016 says `auto` "picks the best eligible box and capability-matching concrete model". It leaves open which chat model that is on a box with several; the code took the first in card order. The card had no load state, and the messenger's menu called `auto` "best available".

The ruling, from the plan run's ledger (`.superpowers/sdd/2026-12-18-chat-latency/progress.md`, Ruling 3, Sev, 18 December 2026): asked about #279 and #280, Sev chose "Preload first model, keep loaded state private" and "Loaded first, then smallest". The ledger records it as: ct-agent preloads the box's first shared model at start and keeps it loaded; the gateway learns which models are loaded, for routing, and `/api/boxes` does not show it. "auto" prefers a chat model the box reports loaded, otherwise the smallest chat model, and card order where size is unknown; the menu label becomes "fastest available".

## Decision

- **Preload, on by default.** On Ollama, with a keep-alive above 0, `ct-agent run` loads the box's first shared model once the gateway has welcomed it: one `POST /api/generate` with `{"model":"<first model>","keep_alive":"<--keep-alive>"}` and no prompt, the call a refresh sends, given up to 5 minutes. `--no-preload` turns it off, for a producer whose first model is too large to hold in memory all day. `--keep-alive 0` sends none, and other engines get none. Other shared models load when a call needs them. A later connection in the same run preloads again when its first read of `/api/ps` lists no model at all, as after a sleep that outlasted the keep-alive; when Ollama lists another model, it leaves the first one to load when a call needs it.
- **Kept loaded while idle.** While connected, the agent refreshes the preloaded model when Ollama's `GET /api/ps` lists it and half the keep-alive has passed since its last refresh, preload or native chat, also when no call comes. Once `/api/ps` no longer lists it, the agent sends nothing for it on that connection, so it does not load back a model Ollama unloaded for another model's call. It also drops the model's last refresh, so a call that loads the model again gets its refresh at once, and Ollama keeps it for the keep-alive in place of its own 5 minutes.
- **The loaded report.** While connected to Ollama, the agent reads `GET /api/ps` every 10 s and after each request, and sends a new frame type, `loaded`, whose field `loaded` names the shared models Ollama lists, in card order, at each connection's start and whenever that list changes. It carries model names alone.
- **Private on the gateway.** The hub keeps the latest `loaded` frame of a box's open connection in memory, cut to the names on the box's card, and drops it when that connection ends or another replaces it. It goes into no table, so `boxes.card_json` stays as it was, and no public view reads it: the cards, `/_/status`, the stats, the leaderboard, the activity journal, the ledger, the model lists and the MCP directory tools. `TestLoadedReportStaysPrivate` checks that each of these answers byte for byte the same with and without a report, read again past the 2 s caches of the stats and the leaderboard. A frame holds the hub's lock for a read and a store; the names are matched outside it, against a set of the card's names that the connection keeps until a later `hello` replaces the card.
- **"auto" for chat.** On each box, `auto` takes a chat model the box reports loaded; then the chat model with the smallest parameter count on the card, a known count ahead of an unknown one; then card order, which decides alone when no count is known. A model whose name marks it as an embedding or reranking model (`embed`, `minilm`, `bge`, `rerank`) is no chat model, since it would win as the smallest and fail the chat. Image, speech, transcription and video calls pick as before. This settles the point ADR 0016 left open, which chat model is "best"; the choice of box and the rest of 0016 stand, and 0016 keeps its status.
- **The menu label.** The messenger names the pool's `auto` "best available" (ADR 0058, the maintainer, 23 December 2026). It said "fastest available" until the choice among boxes counted a model's size. The rule above, for the model on one box, stands.

## Consequences

- A box whose first model is loaded at start answers its first chat with no load, and keeps that model warm while `run` lasts and Ollama keeps it. Producers decide which model that is by the order of their list.
- The preloaded model holds the producer's memory all that time. On the two-model box, preloading qwen4-64k, about 35 GB against a 36.0 GiB Metal budget, pushes qwen3.5:4b out, and `auto` then runs qwen4-64k there: no load, and slower generation than qwen3.5:4b would give. Listing qwen3.5:4b first, or `--no-preload`, changes that.
- A call for another model can make Ollama unload the preloaded one. The agent then leaves it unloaded and reports the change, and `auto` follows what is loaded. A call that loads it again gets its refresh at once. An unload and a reload that both fall between two reads of `/api/ps` go unseen, and then the model may unload 5 minutes after that call.
- A producer who unloads the first model by hand gets it loaded again only when the agent reconnects with no model loaded; `--no-preload` stops that.
- An agent older than this sends no `loaded` frame, and on its box `auto` takes the smallest chat model, then card order. A gateway older than this ignores the frame, as it ignores every frame type it does not handle.
- The gateway takes the report on trust, as it takes the card: a modified agent can steer `auto` on its own box alone. Since a frame holds the hub's lock for a read and a store, a box that sends frames without pause slows its own connection's reader alone (`TestLoadedFrameCost`).
- The pages show no load state, so they cannot tell anyone when a box was last used. A caller of `auto` still sees in the `X-CT-Model` header which model its call ran, so on a box with two chat models a caller can infer which one was loaded.
- Each connected agent on Ollama makes one loopback `/api/ps` read every 10 s and one after each request.
- Which box a pool chat goes to does not yet weigh load state; that is the routing work of #282.

## Options turned down

- **The load state as a card field, sent in a later `hello`.** The hub stores the card in `boxes.card_json`, which every public card view reads, and a later `hello` replaces the card at most once in 10 s and writes the database each time. A private field there would rest on every view dropping it, and PR #252 sends later `hello` frames for its own reasons.
- **Preload every shared model.** On the two-model box the two do not fit in memory together, so the second load would push out the first.
- **Preload off by default.** The cold start would stay for every producer who does not know the flag.
- **The load state on `/api/boxes`.** It would tell anyone when a box was last used; Sev chose to keep it private.
- **Refresh the preloaded model whether or not `/api/ps` lists it.** That loads back a model Ollama unloaded for another model's call, and pushes that one out.
- **`auto` by size alone.** A small model loading from cold would win over a large one already loaded.
- **Preload again whenever Ollama lists no model.** That would load the model back within 10 s of a producer unloading it by hand. A later connection's first read is the one point where the agent loads it again.
- **Drop `loaded` frames that come faster than once a second.** A dropped frame would leave the hub with an older list until the next change. With the lock held for a read and a store, frames from one box cost that box's reader alone.
