# Chat latency: proposed design

18 December 2026. A proposal for review, from Sev's ruling that day: "We want to have everything working within 3 seconds." It sets the target, budget, architecture and order of the `latency` issues. Sources are in the last table; estimates say so.

## The main point

Warm qwen3.5:4b on sev gave its first answer word in 75 to 99 ms for a 33-token prompt (S2). The relay code adds under 1 ms on loopback (S6); in production a call spends a mean 0.53 s outside the engine (S10). Three things cost the time. Default chats carry tool schemas, which on sev send them to Ollama's `/v1` path, where the model reasons first and, once loaded there, unloads 5 minutes after its last call. "auto" picks a 35 GB model that was loaded 3.7% of the time from 16 to 18 December (S1). The pool sends turns to slow or cold boxes. At 18:46Z on 18 December an 862-token chat on sev's qwen4-64k waited 13.8 s for its first token: the load took 10.8 s and pushed qwen3.5:4b out of memory, and the uncached prompt took about 2.8 s (S11).

## The target

A person's chat shows the first answer word within 3 seconds: from the send to the first content delta drawn on the page, with reasoning and tool-call deltas left out; at p90 over a week's default pool chats (`/messenger`, Community Pool, model "auto"); on a warm network, where the page already holds its connection to the gateway.

A chat that arrives on a cold box counts inside the p90: loading a model during a chat is the delay this design removes. The share of chats with a load inside them is also reported each week.

Exceptions, reported apart:

- **A long history**: the uncached prompt exceeds the prefill line, about 1,300 tokens at qwen3.5:4b's rate on sev.
- **A person's choice**: a box or model picked by hand, reasoning asked for, quorum, peer review or media.

## The baseline today

| What | Measured | Source |
|---|---|---|
| A chat today | 18:46Z, sev, qwen4-64k on `/v1`, 862 prompt tokens: first token at 13.8 s, done at 14.3 s. Ollama stopped qwen3.5:4b, loaded qwen4-64k in 10.8 s, read the prompt in about 2.8 s, and stopped the model 300 s after the call | S11 |
| Network | TCP connect 73 to 108 ms from Vancouver to ca-central-1; a new connection finishes TLS at 159 to 199 ms | S7 |
| Relay | Ledger minus engine time for batch calls on sev: mean 0.527 s (n=336), about 0.41 s before Ollama starts and 0.11 s after, clock offset unmeasured | S10 |
| Cold loads | sev: qwen4-64k median 10.2 s (n=25), qwen3.5:4b 1.41 s. First token at 32.0 s on athena-mac-mini and 6.4 s on krugpalace, after about 19 h idle | S1, S4 |
| Prefill | sev qwen3.5:4b: 885 tok/s uncached; with 957 of 963 tokens cached, answer text at 61 ms. sev qwen4-64k: 862 uncached tokens in about 2.8 s, one call right after a load (S11); a 19,020-token miss took 80 s with its load; the next turn, mostly cached, 6.97 s. sev-mac-mini: 4.3 s fixed cost per 640-token call. Other boxes unknown | S1 to S4, S11 |
| Generation, p50 | krugpalace 141.9 tok/s, astrophage 101.0, apr 63.9 to 77.3, sev (qwen4-64k) 49.7, athena-mac-mini 18.2, sev-mac-mini 15.6; warden answers in one burst | S5 |
| Tool schemas | While sev, the one box with tools on, has a free slot, default chats carry 7 schemas, skip boxes that refuse tools, and on sev go to `/v1` with no keep-alive. There Ollama ignored `think:false` on qwen3.5:4b: 64 of 64 tokens were reasoning; native `/api/chat` with the same 7 tools gave answer text at 61 ms, prompt cached. 64 of 66 qwen4-64k calls since 16 December took `/v1`, and `/v1`-only runners stopped 300 s after their last call | S1, S3, S6, S8, S9, T4, T5 |
| "auto" | The first chat model on the card: qwen4-64k, 35 GB, on sev, where only qwen3.5:4b was loaded at 18:22Z and 18:40Z. qwen4-64k was loaded 2.5 h of the 66.7 h from 16 December 00:00Z to 18:41Z on 18 December | T1, S1, S2, S3, S8 |
| Idle gaps | 55% of 121 streamed calls came after over 5 idle minutes on their box and model, 35% after over 30 | S5 |
| Slow boxes | Of 18 streamed chats of messenger size (800 to 1,200 prompt tokens) since 12:00Z on 16 December, 11 went to sev, 6 to athena-mac-mini, 1 to sev-mac-mini, and none to krugpalace, astrophage or apr. Without the tool filter, 3 of 7 online chat boxes are slow or answer in one burst | S5, S8 |

## The budget

| Line | Budget | Today | Requirement |
|---|---|---|---|
| 1. Browser to gateway and back | 0.10 s | 0.07 to 0.11 s (S7) | Page: one open connection; cached CORS preflight on box hosts |
| 2. Gateway work | 0.05 s | under 1 ms on loopback (S6); part of 0.41 s (S10) | Per-hop times locate the 0.41 s, in the gateway or the agent; gateway work stays within 0.05 s |
| 3. Frame to the agent and back, agent work | 0.15 s | 73 to 108 ms round trip from sev (S7), plus part of 0.41 s | Chat frames never wait behind large frames |
| 4. Queue | 0.25 s | sev's engine runs one call at a time (S1): a chat would wait out a batch call, p50 2.4 s (S4), or up to 90 s on a full box (T3) | Routing: a free engine slot; interactive first |
| 5. Model load | 0 | 10.2 s for qwen4-64k (S1) | Boxes: loaded before the chat |
| 6. Prefill | 1.50 s | 1.09 s for the 961-token default prompt at 885 tok/s on qwen3.5:4b (arithmetic, S2, S3); about 2.8 s for 862 tokens on qwen4-64k (S11) | Requests: about 1,300 uncached tokens on qwen3.5:4b, about 470 on qwen4-64k (estimate); routing keeps the cache |
| 7. Reasoning | 0 | 64 of 64 tokens on `/v1` (S3) | Requests: thinking off |
| 8. First token | 0.20 s | 0.02 to 0.06 s at 49.7 to 15.6 tok/s (arithmetic, S5) | Boxes: a decode floor |
| 9. Page draw and p90 reserve | 0.75 s | | Page: draws the first delta on arrival |
| **Total** | **3.00 s** | | |

Today a cold qwen4-64k on sev adds 10.2 s; such `/v1` chats took a median 14.3 s at the engine (n=8, S1, S5). After P1, warm qwen3.5:4b at sev with a free engine slot, lines 2 and 3 at budget and the prompt uncached gives 0.08 + 0.20 + 1.09 + 0.02 = 1.39 s (estimate).

## The architecture

**1. Warm models.** The agent sends Ollama a keep-alive on every path; the refresh after a `/v1` call is PR #277. It preloads each shared model at start and after an eviction with a prompt-less `/api/generate`, and the card reports loaded models and their expiry from `/api/ps`. A loaded model holds the producer's memory: sev's Metal budget is 36.0 GiB, and loading qwen4-64k there pushed qwen3.5:4b out (S1, S11). So each box keeps one interactive model warm.

**2. Request shape.** Default chat runs with thinking off. The agent carries `tools` through native `/api/chat`, where `think:false` and the keep-alive apply (S2, S3); whether tool calls come back there is untested. The messenger attaches tools on a command or detected intent, keeps one fixed system prompt per preset (about 100 characters, S9), and caps history by tokens.

**3. Routing.** The pool scores each box by expected time to the first answer word: queue wait, load time if cold, uncached prompt over prefill rate, one token over decode rate, and the relay. It prefers loaded models and keeps a conversation on the box holding its prefix; today 2,617 of 2,642 prompts of 500 tokens or more on sev matched under 90% of their tokens in the cache (S1). A first token that misses its deadline fails over to the next warm box. "auto" takes a loaded or small chat model. Slow boxes follow decisions 2 and 3.

**4. Queueing.** Interactive calls go ahead of batch calls. Slots come from the engine: sev's MLX runner logs `parallel=1` on all 53 starts (S1); its card offers 2 (S8). An interactive call waits briefly, then moves.

**5. Measurement.** The ledger records per-hop times as counts, with no prompt or answer text: queue wait, frame sent, engine request, engine first byte, first reasoning, first content, last byte, route, agent path and a tools flag. Today a reasoning delta sets the ledger's first-token time (T2). `/api/boxes` publishes each box's rolling p50 first-content time and tok/s, which the router reads.

## The order of work

| Phase | Issue |
|---|---|
| P1 | #278 messenger: default pool chats carry tool schemas, which turns reasoning on and lets models unload |
| P1 | #279 agent: keep shared models loaded, preload them, and report what is loaded |
| P1 | #280 gateway: pick a loaded or small chat model for "auto" |
| P1 | #281 ledger: record per-hop timings and the first answer word |
| P2 | #282 gateway: route pool chats by expected time to the first answer word |
| P2 | #283 gateway: put interactive chats ahead of batch calls, and size slots from the engine |
| P2 | #284 messenger: keep chat prompts short and stable |
| P3 | #285 messenger: show progress while a model reasons, and count the first answer word |
| P3 | #286 messenger: stream quorum, council and peer review, with a deadline per box |
| P3 | #287 messenger: send media requests without a chat round first, and poll the pool less often |
| P3 | #288 gateway: cache CORS preflights, compress responses, and keep large frames from holding up chat tokens |

P1 brings a default chat on a warm, fast box under 3 s (the 1.39 s estimate). Dropping default tools widens the pool from 2 boxes to 7, 3 of them slow or answering in one burst (S8), so the p90 needs P2's routing: ship the two close together, or set the speed floor with P1.

Built ahead of its phase (#396, ADR 0055): the deadline half of #286 and the media half of #287. Streaming the consensus and the slower pool poll stay with those issues.

## Decisions for Sev

1. **Tools by default.** (a) Only on a command or detected intent: unprompted tool use waits for the person to ask. (b) On every chat, carried natively: five schemas raised a 33-token question to 576 tokens (S2), about 0.6 s of prefill on qwen3.5:4b (estimate), and the pool keeps only boxes with tools (T4). (c) Today, with no code: sev turns tool-calling off, so the page sends none (S8, S9) and tool features pause.
2. **Speed floor** at 3 s to the first answer word for a default prompt. sev-mac-mini, at 4.3 s of fixed cost per warm call (S4), misses it; athena-mac-mini's prefill rate is unknown. Their producers get fewer chats, and chat rests on fewer boxes (apr was offline at 18:35Z, S8).
3. **Slow boxes.** Excluded: their producers lose counts. Tried last: the p90 holds while load stays low. Hedged across two boxes: the safest p90, for a second call's compute and a counting rule.
4. **Batch traffic and sev's models.** Keys crutj3 and dcjrnn, owner unknown, held one sev slot an estimated 41 to 55% of the time (S4, S5). Moving, capping or deprioritizing them cuts their throughput. Listing qwen3.5:4b first on sev makes it "auto" (T1), the model batch keeps loaded, at the price of qwen4-64k's answers.

## How to check progress

Each week:

1. **End to end.** Twenty default chats from `/messenger` on a warm connection, five after 30 idle minutes, timing send, first reasoning and first content. The p90 to first content must be 3.0 s or under, cold chats included; long-history chats are listed apart, and so is the share of chats with a load inside them.
2. **Ledger**, once P1 lands. p50 and p90 first-content time for streamed pool chats; the shares with a load inside the call, through `/v1`, with reasoning first, and on boxes under the floor; ledger time outside the engine at 0.20 s or under (lines 2 and 3).
3. **Engine.** The S2 and S3 probes on sev: native first content under 0.1 s for a short prompt.

Today 2 of the 1,000 public ledger rows in S4 carry a first-token time.

## Sources

Measured 18 December 2026; code read and tested at 6b8338c. The scripts, logs and scratch tests behind each source were kept outside the repository.

| ID | Produced by |
|---|---|
| S1 | Ollama's log on sev, 10 December to 18:41Z on 18 December, recounted by the refuting pass |
| S2 | `measure.py` and `ollama list` on sev: eight calls to warm qwen3.5:4b, 18:22Z |
| S3 | `probe.py`: the messenger's prompt and 7 tools, `/v1` against native, 18:40Z |
| S4 | `/api/ledger`, two 500-row windows on 17 and 18 December |
| S5 | `/api/activity`, 9,019 events, 11 to 18 December |
| S6 | Loopback stub-engine test through gateway and agent, n=25 |
| S7 | `curl -w` from sev's Mac in Vancouver, four sets of runs |
| S8 | `/api/boxes`, 18:17Z and 18:35Z |
| S9 | `sizes.js` on the messenger's own builders, with a busy-box control |
| S10 | Ledger durations paired with Ollama's log |
| S11 | `/api/ledger` and `/api/activity` read at 19:29Z: the sev row at 18:46:33Z, paired with Ollama's log lines for the same call |
| T1 to T4 | Scratch tests at 6b8338c with controls: "auto" takes the first non-media model on the card; a reasoning delta sets the ledger's first-token time; the hub's slot, wait-list, queue-wait and first-byte limits; chats with tools reach only the box that allows tools |
| T5 | Scratch agent test at 6b8338c: on a box with tools allowed, a chat with tools goes to `/v1/chat/completions` with no keep-alive; control: without tools, to `/api/chat` with a 30-minute keep-alive |
