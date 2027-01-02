# Dynamic view: one streamed chat call

A message to a shared model goes to the Community Tokens server, which passes it down a connection that the producer's laptop opened to the server earlier. The laptop's own model writes the answer, and each piece comes back along that connection and on to the person as it is written, while the server counts the call in a public ledger. The diagrams below follow that path, then the person who presses Stop partway through, then the laptop that goes to sleep.

This is the C4 dynamic view. It puts the containers from [2-containers.md](2-containers.md) and the components from [3-components-gateway.md](3-components-gateway.md) and [3-components-agent.md](3-components-agent.md) in the order they act for one call. How the laptop's connection came to be open is in [5-dynamic-enrollment.md](5-dynamic-enrollment.md); the limits and what stays private are in [6-security-privacy-and-limits.md](6-security-privacy-and-limits.md). The set starts at [README.md](README.md).

## How the laptop takes part

`ct-agent` makes every connection itself, and a chat call reaches the laptop over one of them:

| # | Mechanism | Code |
|---|---|---|
| 1 | We haven't found a listening socket in the agent's code: a search of `cmd/ct-agent`, `internal/agent`, `internal/engine`, `internal/hw` and `internal/proto` for `net.Listen`, `ListenAndServe` and `Serve(` outside tests finds none. | search run on commit `9517bad` |
| 2 | `ct-agent run` dials one WebSocket out to `wss://communitytokens.org/agent/connect`, with `Authorization: Bearer` and the box token, and `User-Agent: ct-agent/<version>`. | `internal/agent/agent.go:1429-1436` |
| 3 | Caddy terminates TLS for the apex and proxies the upgrade to the gateway on `127.0.0.1:8080`, where the route `/agent/connect` belongs to the hub. | `deploy/Caddyfile:38-42`, `internal/gateway/api.go:164` |
| 4 | The agent sends `hello` with its card; the hub answers `welcome`. From then on the box shows online. | `internal/agent/agent.go:1453-1465`, `internal/gateway/hub.go:512-533` |
| 5 | The gateway pushes each chat call down that WebSocket as a `req` frame. The agent calls the engine on a loopback address and streams `head`, `body` and `end` frames back up the same WebSocket. | `internal/gateway/hub.go:763-764`, `internal/agent/agent.go:1550-1566`, `internal/agent/agent.go:1700-1721`, `internal/agent/agent.go:1909-1966` |
| 6 | The engine client's dialer connects only to loopback IP addresses, uses no proxy and follows no redirect, so a relayed call reaches the engine on that computer and nowhere else. | `internal/agent/agent.go:327-342` |
| 7 | Each frame is one WebSocket text message of JSON; bodies travel base64-encoded in the `b` field. | `internal/proto/frame.go:20-30`, `internal/proto/frame.go:284-293` |

## Where the call goes

Step 0 happens when `ct-agent run` starts, and again after every disconnect or failed dial once the reconnect delay has passed, as steps 18 to 27 of [the laptop that goes to sleep](#the-laptop-that-goes-to-sleep) show (`internal/agent/agent.go:1311-1360`, `internal/agent/agent.go:1427-1437`). Steps 1 to 11 happen for every call.

```mermaid
flowchart LR
    subgraph device ["Consumer device"]
        consumer["Consumer: messenger, dashboard Try it, curl or an OpenAI SDK"]
    end
    subgraph host ["AWS EC2 host"]
        caddy["Caddy: TLS on port 443"]
        subgraph gw ["ct-gateway process"]
            proxy["Proxy: checks, shaping, SSE relay"]
            hub["Hub: slots, frames, heartbeat"]
        end
        db[("SQLite: usage and events")]
    end
    subgraph laptop ["Producer computer"]
        agent["ct-agent"]
        ollama["Ollama on 127.0.0.1:11434"]
    end
    agent ==>|"0: WebSocket dialled out to /agent/connect"| caddy
    caddy ==>|"0: upgrade passed to the hub"| hub
    consumer -->|"1: POST /v1/chat/completions"| caddy
    caddy -->|"2: HTTP to 127.0.0.1:8080"| proxy
    proxy -->|"3: Do: slot, then req"| hub
    hub -->|"4: req frame on the step 0 WebSocket"| agent
    agent -->|"5: HTTP on loopback"| ollama
    ollama -.->|"6: answer as it is written"| agent
    agent -.->|"7: head, body and end frames"| hub
    hub -.->|"8: pieces in order"| proxy
    proxy -.->|"9: SSE, flushed per piece"| caddy
    caddy -.->|"10: SSE"| consumer
    proxy -->|"11: one usage row, counts and timings"| db
    classDef ext fill:#ececec,stroke:#6b6b6b,color:#1c1814
    classDef store fill:#fbf1d9,stroke:#9a7a1c,color:#1c1814
    class consumer,ollama ext
    class db store
```

Grey marks the external systems at each end: the consumer's client and the producer's engine. The yellow cylinder is the data store. Frames in steps 4 and 7 pass through Caddy on the step 0 WebSocket.

## One streamed chat call

```mermaid
sequenceDiagram
    autonumber
    participant consumer as Consumer
    participant caddy as Caddy
    participant proxy as Gateway proxy
    participant hub as Gateway hub
    participant agent as ct-agent
    participant ollama as Ollama
    participant ledger as Ledger (SQLite)

    Note over hub,agent: Open before the call: the WebSocket ct-agent dialled out.<br/>Its frames pass through Caddy, which these arrows leave out.
    consumer->>caddy: POST {box}.communitytokens.org/v1/chat/completions<br/>Bearer key, stream true
    Note right of caddy: First visit to a box name: Caddy asks the gateway's<br/>internal tls-ask, then gets a certificate
    caddy->>proxy: reverse proxy to 127.0.0.1:8080, flush_interval -1
    proxy->>proxy: box name, route, key, rate limit, box enabled and online
    proxy->>proxy: read the answer cap (at most once in 2 s), shape the body:<br/>max_tokens at most the cap, include_usage true
    proxy->>hub: Do(box, owner, req)
    hub->>hub: take one of 2 slots, or wait in line up to 90 s
    hub->>agent: req frame: id, POST, /v1/chat/completions, shaped body
    agent->>agent: goroutine for this id, model shared?
    agent->>ollama: POST /api/chat with think false (native)<br/>or POST /v1/chat/completions (passthrough, and any chat<br/>the native chat cannot carry whole)
    ollama-->>agent: answer streams as it is generated
    agent->>hub: head frame: status 200, text/event-stream
    agent->>hub: body frame: first piece
    hub-->>proxy: Do returns: head and first body within 5 min (streamed)
    proxy-->>caddy: 200 text/event-stream, headers flushed
    caddy-->>consumer: headers passed on at once
    loop each piece, starting with the one from step 12
        hub-->>proxy: Stream.Next returns the piece
        proxy-->>caddy: meter reads it, then write and flush, within 30 s
        caddy-->>consumer: SSE event passed on at once
        agent->>hub: next body frame
    end
    Note over agent,ollama: The last pieces carry the usage report<br/>and data: [DONE]
    agent->>hub: end frame
    Note over agent: Terminal line: request done, status, token counts, seconds
    hub-->>proxy: Stream.Next returns EOF
    proxy->>hub: Stream.Close: slot freed, no cancel needed
    proxy->>ledger: one usage row and one call event
    proxy-->>caddy: response complete
    caddy-->>consumer: response complete
```

| Step | What happens | Code |
|---|---|---|
| 1 | The consumer's client sends the call with its key in `Authorization: Bearer`. The messenger, the dashboard's Try it, and the curl and Python examples the landing page writes all ask for `stream: true`. | `web/chat/messenger.js:4673-4679`, `web/dashboard.js` (`tryIt`), `web/app.js` (`renderExamples`) |
| Note | On the first visit to a box name, Caddy asks `http://127.0.0.1:8081/internal/tls-ask` and gets a certificate on demand; the gateway answers 200 only for the apex, `www`, `gateway` and enrolled boxes. The live test measured 4.94 s for that first call. | `deploy/Caddyfile:10-14`, `deploy/Caddyfile:49-53`, `internal/gateway/api.go:330-353`, `docs/demo/test-log.md:22` |
| 2 | Caddy's box-host block proxies to the gateway's public listener with `flush_interval -1`. A POST on a box host goes to the proxy. | `deploy/Caddyfile:49-57`, `internal/gateway/api.go:185-191` |
| 3 | Checks in order: box name from the host (404 `unknown box`), route (404), key found by its SHA-256 and enabled (401 `invalid key`), 120 calls a minute and 2000 a day per key by default (429 `rate limit`), box row (404), box enabled (503 `box offline`), a caller without a vouch on a `--vouched-only` box, or on any box while admin `require-vouch` is on (403), box not switched off and online in the hub (503 `box offline`, which writes a ledger row). | `internal/gateway/proxy.go:251-322` |
| 4 | `ShapeRequest`: the body is a JSON object of at most 1 MiB, names `model` once and the model is shared; `max_tokens` stays when it is 1 to the answer cap and is set to the cap otherwise (the cap is the `max_tokens` setting, 1 to 32768 and 4096 while `admin max-tokens` has set none, which the proxy reads from the database at most once in 2 s; a failed read is 500 `internal error`); `n` becomes 1 when sent; `stream_options.include_usage` becomes true; unless the caller asks for thinking, it is turned off in the form the serving model takes, and a call that thinks gets a higher limit (see "Thinking, and the room for it" below). | `internal/gateway/proxy.go:328-350`, `internal/gateway/proxy.go:29-36`, `internal/gateway/proxy.go:97-121`, `internal/gateway/proxy.go:951-1067` |
| 5 | The proxy builds the `req` frame and hands it to the hub. `owner` is true when the key is this box's owner key. | `internal/gateway/proxy.go:406-407`, `:353`, `internal/gateway/proxy.go:514` |
| 6 | Two calls run at once per box, or one when the producer starts the agent with `--slots 1`. When the slots are busy the call waits in a list of up to 20, owners ahead of consumers, for up to 90 s, then gets 429 `box busy`. A pool call has one 90 s for all the queues it joins ([ADR 0115](../adr/0115-a-pool-call-waits-90-seconds-in-all.md)). | `internal/gateway/hub.go:117`, `internal/gateway/hub.go:192-198`, `internal/gateway/hub.go:601-687` |
| 7 | The hub gives the call a new id, starts the 10 minute Total timer (30 minutes for a `/v1/videos` call) and writes the frame with a 10 s deadline (a failed write is 503 `box went offline`). The frame carries the method, path, `Content-Type` and shaped body; the consumer's key and other headers stay at the gateway. The hub notes when the slot was granted and when the frame went out. | `internal/gateway/hub.go:737-772`, `internal/gateway/proxy.go:406-407` |
| 8 | The agent starts a timer for the call, starts a goroutine and keeps its cancel function under the id, then checks the body again: a JSON object, `model` named once, the model shared. A refusal goes back as `head`, `body`, `end` with status 400. | `internal/agent/agent.go:1550-1571`, `internal/agent/agent.go:1815-1866`, `internal/agent/timing.go:26-37` |
| 9 | An Ollama model whose card turns thinking off takes the native path when Ollama passed the native chat check, at start-up or in the rescan that shared the model, and the body holds only fields the native chat carries: the agent rebuilds the body for `POST /api/chat` with `think: false`, `keep_alive`, the tools and the turns' tool calls and results, and, when the model's Modelfile sets one, `num_ctx`. Every other shared model, those on LM Studio, vLLM and llama-server included, goes to `POST /v1/chat/completions` byte for byte, and so does a native model's chat whose body asks for thinking or carries `response_format`, a `tool_choice` that asks for a call, a remote image URL or another field the native chat would drop, except that `think: false` goes as `reasoning_effort: "none"` on Ollama 0.12.4 and later. | `internal/agent/agent.go:1166-1214`, `internal/agent/agent.go:1243`, `internal/agent/agent.go:1843-1866`, `internal/agent/ollama_native.go:102-280`, `internal/agent/ollama_native.go:779-787`, `internal/agent/ollama_native.go:857-880`, `internal/engine/engine.go:22-25` |
| 10 | Ollama streams NDJSON lines on `/api/chat`, or SSE on `/v1/chat/completions`. | `internal/agent/ollama_native.go:977-984`, `internal/agent/agent.go:1940-1950` |
| 11 | `head` carries the engine's status and `Content-Type`. For a streamed call on the native path, a 200 from the engine goes out as 200 `text/event-stream`. | `internal/agent/agent.go:1931-1936`, `internal/agent/ollama_native.go:977` |
| 12 | `body` carries up to 32 KiB of what the engine sent (passthrough) or one translated SSE event (native). | `internal/agent/agent.go:73`, `internal/agent/agent.go:1940-1950`, `internal/agent/ollama_native.go:980` |
| 13 | `Do` returns once a head and a first body have arrived. For a streamed call, 5 minutes without them is 504 `box timed out`. A batch call's first body is the whole answer, so it waits up to the 10 minute Total (ADR 0010). | `internal/gateway/hub.go:773-795` |
| 14 | The proxy keeps the head's status, keeps `Content-Type` only when it is JSON or SSE (anything else goes out as JSON), adds `Cache-Control: no-cache` for SSE, then writes and flushes the headers, within a 30 s write deadline that every later write and flush gets too (`Proxy.WriteTimeout`). | `internal/gateway/proxy.go:529-590`, `internal/gateway/proxy.go:66-68`, `internal/gateway/proxy.go:164` |
| 15 | Caddy passes the headers on at once. | `deploy/Caddyfile:54-56` |
| 16 | `Stream.Next` returns the buffered pieces in order. | `internal/gateway/hub.go:902-928` |
| 17 | The hub notes when the first and the latest body frames arrived. The meter reads each `data:` line before the write: the first piece with content or reasoning sets the first-token time, the first reasoning piece and the first content piece (the first answer word) set marks of their own, and the last `usage` object sets the token counts. The proxy then writes and flushes the piece within the 30 s deadline; a consumer who stops reading fails that write, which ends the call as a departure (status 499) and frees the slot. | `internal/gateway/hub.go:872-875`, `internal/gateway/proxy.go:603-606`, `internal/gateway/proxy.go:699-771` |
| 18 | Caddy flushes each piece to the consumer. | `deploy/Caddyfile:54-56` |
| 19 | The agent sends the next piece. The hub holds up to 8 MiB for a consumer who reads slowly, then fails the call with 502 `consumer too slow`. | `internal/gateway/hub.go:863-876` |
| Note | The native path writes the finish, usage and `data: [DONE]` events itself; the passthrough relays the engine's own. The gateway asked for the usage report at step 4. | `internal/agent/ollama_native.go:1011-1017`, `internal/gateway/proxy.go:1026-1037` |
| 20 | `end` follows the engine's last byte. It carries the agent's timing: milliseconds from the `req` frame's arrival to the request sent to the engine, and to the first byte of the engine's answer body, both on the agent's clock. The agent's terminal prints the request number, status, token counts and seconds, and prints no prompt or answer text. After a call through the passthrough on Ollama with a 2xx answer, the agent then sends Ollama its own `POST /api/generate` with the model and `keep_alive` and no prompt, at most once per model in half the keep-alive, so the model stays loaded for `--keep-alive` as after a native chat ([3-components-agent.md](3-components-agent.md#keeping-a-model-loaded)). On Ollama the agent then reads `/api/ps`, and when the shared models Ollama has loaded changed, sends the gateway a `loaded` frame, which the router reads for `auto` ([3-components-agent.md](3-components-agent.md#reporting-the-loaded-models)). | `internal/agent/agent.go:1925-1928`, `internal/agent/agent.go:1960-1968`, `internal/agent/timing.go:31-36`, `internal/agent/timing.go:68-99`, `internal/agent/ollama_native.go:881-884`, `internal/agent/ollama_native.go:1017-1018`, `internal/agent/keepalive.go:70-98`, `internal/agent/agent.go:1566`, `internal/agent/warm.go:106-137` |
| 21 | `Stream.Next` returns `io.EOF`, which ends the relay loop. | `internal/gateway/hub.go:913-919`, `internal/gateway/proxy.go:590-591` |
| 22 | `Stream.Close` stops the Total timer, removes the stream and hands the slot to the first waiter. The agent has ended the request, so no `cancel` goes out. | `internal/gateway/hub.go:879-896`, `internal/gateway/proxy.go:528` |
| 23 | One `usage` row: id, arrival time, box, key id, model, prompt and completion tokens (NULL without a usage report, and for a count outside 0 to 10,000,000, which only a modified agent or another server on the engine port could send), time to first token counted from arrival so it includes the queue, duration, status and test flag, and the per-hop marks of steps 7, 17 and 20 in milliseconds, which `ct-gateway admin timings` reads and no public route serves (ADR 0035). The same transaction writes a `call` event. The ledger keeps no prompt or answer text. | `internal/gateway/proxy.go:355`, `internal/gateway/proxy.go:464-485`, `internal/gateway/proxy.go:773-810`, `internal/store/store.go:514-535` |
| 24, 25 | The handler returns and the response closes. | `internal/gateway/proxy.go:353-360` |

Measured on production on 11 December 2026: the first streamed token reached the gateway's ledger in 0.10 to 0.92 s and curl on the test laptop in 0.37 to 1.19 s (`docs/demo/test-log.md:15-16`, `docs/demo/test-log.md:68-69`). `qwen4:35b-a3b`, loaded cold, took 11.35 s to its first token in the browser walk (`docs/demo/test-log.md:39`).

### Thinking, and the room for it

`ShapeRequest` reads the caller's choice from `think`, `reasoning_effort`, `reasoning` and `chat_template_kwargs`, then writes one form (`shapeThinking`, `internal/gateway/thinking.go`; ADR 0050):

| The card says | A call that names no choice, or asks for off | A call that asks for thinking |
|---|---|---|
| `think_off` (Ollama) | those fields, with `reasoning_effort: "none"` beside them when the caller sent it | the caller's fields |
| `think_switch` `enable_thinking` or `thinking` | `chat_template_kwargs` with that variable false | that variable true, without the effort level |
| `think_switch` `effort` (LM Studio) | `reasoning_effort: "none"` | the caller's fields |
| `think_switch` `none` or `always` | as sent | as sent |
| neither, as from an older agent | by the model's name (Qwen 3 and 4, Gemma 4): `reasoning_effort: "none"` on LM Studio, `enable_thinking` false on other engines, and as sent on Ollama | by the same rule |

A call thinks when its caller asks for it, unless the card says `none`, when the card says `always`, and when its model is known by name to think on every call and the card names no `think_switch` that works: DeepSeek-R1, QwQ, gpt-oss, GLM 5.3, MiniMax M2 and names that say thinking or reasoning. It also thinks when the gateway has seen that model reason, on that box, on a call judged not to think. That lasts until the card says something else about the model, its context apart, or about its engine. After three plain answers in a row to calls that did not ask for thinking, it holds only for calls that ask. The gateway keeps that fact in memory and none of the text (`sights`, `internal/gateway/thinking.go`).

A call that thinks gets a higher `max_tokens` and `max_completion_tokens`, within what the prompt leaves of the model's context (a token for every two letters or one other byte, at most 16,384 for a picture, and a third more for the part of a limit above four times the answer cap), and never less than it would get otherwise. The limit is what the box writes in 8 minutes at its measured writing speed, from the answer cap up to four times that cap, or up to 32,768 when the card says the engine serves that context. With no measured speed or no context on the card it is four times the answer cap, at most 32,768 (`room`, `internal/gateway/thinking.go`; the speed is `scoreRecord.speed`, `internal/gateway/box_score.go`). `ct-gateway admin thinking-tokens N` sets one fixed limit for every box, from 1 to 32,768, and `off` turns the room off; the proxy reads it with the answer cap, at most once in 2 s (`giveRoom`, `internal/gateway/thinking.go`; `chatLimits`, `internal/gateway/proxy.go`). On llama-server such a call also gets `reasoning_budget_tokens`, the raised limit less the caller's own, unless the caller sent a budget.

### When an answer reaches the cap

The answer cap is one setting for the whole site: `max_tokens` in the `settings` table, which `ct-gateway admin max-tokens N` writes (1 to 32768; 4096 while none is set). The proxy reads it at most once every 2 s, so a change applies within 2 s without a restart (`internal/gateway/proxy.go:97-121`, `internal/gateway/admin.go:132-146`). The messenger learns the cap from `/api/site` on the apex, which it asks every 10 s, and from `/_/status` on a box host, which it asks every 2 s (`internal/gateway/api.go:1228-1241`, `internal/gateway/messenger.go:58-68`, `web/chat/messenger.js:72-73`, `:531-533`, `:5534-5549`).

When an answer ends with the engine's `finish_reason` `length`, or with completion tokens equal to the cap, the messenger puts a line under it, "This answer stopped at the 4,096-token limit.", which names the cap it last heard, or the answer's own count when a call that thinks passed the cap, and a Continue button. Continue sends "Continue from where you stopped." as the next message, with the cut answer still in the conversation; the button goes once it is used or any other message is sent. Once a conversation's prompt and answer tokens reach 80% of the model's context from its card, the messenger adds a second line, once per conversation: "This conversation is near the model's 32,768-token context." The line needs the engine's usage report, and says nothing without one (`web/chat/messenger.js:4398-4410`, `:4883-4894`).

### What the consumer gets when the relay fails

| Error | Status | Text the consumer sees | Raised at |
|---|---|---|---|
| Both slots busy past 90 s, or the wait list full | 429 | `box busy` | `internal/gateway/hub.go:618`, `internal/gateway/hub.go:653` |
| Box has no connection | 503 | `box offline` | `internal/gateway/proxy.go:315-319`, `internal/gateway/hub.go:609`, `internal/gateway/hub.go:744` |
| Box is paused: connected and taking no new work | 503, with `Retry-After` when the box said when it is back | `box paused` | `internal/gateway/avail.go`, `internal/gateway/hub.go` (`acquire`) |
| Connection lost during the call | 503 | `box went offline` | `internal/gateway/hub.go:549`, `internal/gateway/hub.go:767` |
| First byte or Total timer fired | 504 | `box timed out` | `internal/gateway/hub.go:751`, `internal/gateway/hub.go:792` |
| Agent sent an `error` frame, a body before its head, or `end` before its head | 502 | `box error: <message>` | `internal/gateway/hub.go:34-42`, `internal/gateway/hub.go:781-786`, `internal/gateway/hub.go:865-881` |
| Over 8 MiB held for a slow reader | 502 | `consumer too slow` | `internal/gateway/hub.go:867-868` |
| Consumer left, or a write to the consumer took over 30 s | 499, ledger only | none, the consumer is gone | `internal/gateway/proxy.go:217-218`, `internal/gateway/proxy.go:565-587` |

Before the first body these go out as a JSON error with that status. Once the headers have gone out, the proxy ends an SSE stream with the event `data: {"error":{"message":"<text>"}}`, and cuts a JSON answer off so a partial body cannot look complete; either way the ledger records the error's status (`internal/gateway/proxy.go:207-223`, `internal/gateway/proxy.go:357-359`, `internal/gateway/proxy.go:593-601`).

## The consumer who leaves mid-answer

```mermaid
sequenceDiagram
    autonumber
    participant consumer as Consumer
    participant caddy as Caddy
    participant proxy as Gateway proxy
    participant hub as Gateway hub
    participant agent as ct-agent
    participant ollama as Ollama
    participant ledger as Ledger (SQLite)

    Note over consumer,ollama: The answer is streaming, as in steps 16 to 19 above
    consumer->>consumer: Stop pressed: AbortController.abort()
    consumer-xcaddy: connection or HTTP/2 stream closes
    Note over consumer: The messenger keeps the partial answer and shows "Stopped."
    caddy-xproxy: upstream request ends, request context cancelled
    proxy->>proxy: relay loop: Stream.Next returns the context error, status 499
    proxy->>hub: Stream.Close: Total timer stopped, slot to the first waiter
    par at the same time
        hub->>agent: cancel frame with the id, 10 s send deadline
    and
        proxy->>ledger: usage row, status 499
    end
    agent->>agent: the cancel function kept for that id runs
    agent-xollama: engine request aborted, connection closed
    agent->>agent: prints request N cancelled, sends no error frame
    opt a body frame was already on its way
        agent->>hub: body frame for that id
        hub->>hub: dropped, since no stream holds that id
    end
```

| Step | What happens | Code |
|---|---|---|
| 1 | The messenger's Stop button aborts the fetch, and so does the dashboard's Try it form when it is submitted again while its call runs. A curl or SDK client leaves by ending its process or closing the connection. | `web/chat/messenger.js:4550`, `web/chat/messenger.js:5473-5477`, `web/dashboard.js` (`makeCard`) |
| 2 | The browser closes the connection or the HTTP/2 stream. | browser behaviour |
| Note | The messenger keeps any partial answer in the conversation, notes `Stopped.` or `Stopped before the first token.`, and asks for the slot count again at once. | `web/chat/messenger.js:4753-4763`, `web/chat/messenger.js:4900` |
| 3 | Caddy ends its upstream request, which ends the gateway's request context. This rests on Caddy and Go's `net/http`; the Caddyfile configures a plain `reverse_proxy`. | `deploy/Caddyfile:54-56` |
| 4 | `Stream.Next` returns the context error, or the next write fails; either way the status is 499. | `internal/gateway/hub.go:921-926`, `internal/gateway/proxy.go:593-596`, `internal/gateway/proxy.go:605`, `internal/gateway/proxy.go:217-218` |
| 5 | The deferred `Stream.Close` stops the Total timer, removes the stream and frees the slot at once, to the first waiter when there is one. | `internal/gateway/proxy.go:527`, `internal/gateway/hub.go:932-945` |
| 6 | The agent has not ended the request, so `Close` sends `{"t":"cancel","id":N}` from a goroutine, with the hub's 10 s send deadline. | `internal/gateway/hub.go:938`, `internal/gateway/hub.go:946-948`, `internal/gateway/hub.go:410-412`, `internal/gateway/wsconn.go:193-222` |
| 7 | The ledger row records 499. It keeps the first-token time when one arrived; the token counts stay NULL unless the usage event had arrived, and that event comes at the end of a stream. | `internal/gateway/proxy.go:355`, `internal/gateway/proxy.go:468-484` |
| 8 | The agent finds the cancel function stored under that id and calls it. | `internal/agent/agent.go:1572-1578` |
| 9 | The engine request's context ends, and the deferred close shuts the engine connection. The code comment says this ends the generation; that part rests on Ollama. | `internal/agent/agent.go:1930`, `internal/agent/ollama_native.go:886` |
| 10 | The failed read reaches `fail`, which sees the cancelled context, prints `request N cancelled` and sends no `error` frame. | `internal/agent/agent.go:1803-1811` |
| 11, 12 | A frame still arriving for that id finds no stream and is dropped. | `internal/gateway/hub.go:448-455` |

Tests: the agent sees `cancel` and the slot frees within 2 s (`TestCancelFreesSlot`, `internal/gateway/hub_test.go:571`); the ledger records 499 mid-stream and 200 after `[DONE]` (`TestLedgerWhenTheConsumerLeaves`, `internal/gateway/proxy_test.go:549`); the agent side is `TestStreamsAndCancels` (`internal/agent/agent_test.go:988`).

The consumer can also leave earlier:

| Where the call was | What happens | Reaches the agent | Ledger | Code |
|---|---|---|---|---|
| Waiting for a slot | removed from the wait list | none | 499, no counts | `internal/gateway/hub.go:654-655`, `internal/gateway/hub.go:628-634`, `internal/gateway/proxy.go:515-520` |
| `req` sent, first body not yet back | `Do` sees the context end and closes the stream | `cancel` | 499 | `internal/gateway/hub.go:793-795`, `internal/gateway/hub.go:946-948` |
| Streaming | the diagram above | `cancel` | 499 | as above |

The gateway sends `cancel` on its own when the First byte or Total timer fires and when a slow consumer passes 8 MiB (`internal/gateway/hub.go:751`, `internal/gateway/hub.go:791-792`, `internal/gateway/hub.go:867-868`, `internal/gateway/hub.go:938-948`).

## The laptop that goes to sleep

```mermaid
sequenceDiagram
    autonumber
    participant consumer as Consumer
    participant proxy as Gateway proxy
    participant hub as Gateway hub
    participant store as SQLite
    participant agent as ct-agent

    Note over consumer,agent: Caddy carries every arrow to and from the gateway, left out here for room
    loop every 15 s while the laptop is awake
        hub->>agent: ping
        agent-->>hub: pong
        agent->>hub: ping
        hub-->>agent: pong
    end
    Note over agent: The laptop sleeps: ct-agent sends and reads nothing
    hub-xagent: pings every 15 s go unanswered
    Note over hub: For up to 45 s the card still shows online
    consumer->>proxy: chat call in that window
    proxy->>hub: Do: slot taken
    hub-xagent: req frame, unanswered
    hub->>hub: 45 s since the last frame: close the socket, reason no heartbeat
    hub->>hub: read loop ends, box marked offline
    hub-->>proxy: open streams fail: box went offline
    proxy->>store: usage row, status 503
    proxy-->>consumer: 503 box went offline
    hub->>store: connection row closed, box_offline event
    consumer->>proxy: next chat call
    proxy->>store: usage row, status 503, empty model
    proxy-->>consumer: 503 box offline
    Note over agent: The laptop wakes
    agent->>agent: read fails on the closed connection, or the silence check closes it
    agent->>agent: engine calls cancelled, then wait 1 s before dialling
    agent->>hub: dial wss://communitytokens.org/agent/connect with the box token
    hub->>hub: token hash known, box enabled, WebSocket accepted
    agent->>hub: hello with the card
    hub->>store: card saved in boxes.card_json
    hub-->>agent: welcome with the box name
    hub->>store: connection row opened, box_online event
    hub->>hub: box marked online
    agent->>agent: prints connected: the box is online, sharing its models
```

| Step | What happens | Code |
|---|---|---|
| 1 to 4 | Each side sends `ping` every 15 s and answers a `ping` with `pong`, one outstanding at a time. Any frame received, of any type, counts as a sign of life. The heartbeat is these JSON frames: we haven't found a WebSocket control ping (`.Ping(`) in `internal/` or `cmd/`. | `internal/gateway/hub.go:570-571`, `internal/gateway/wsconn.go:224-233`, `internal/gateway/hub.go:540`, `internal/gateway/wsconn.go:272`, `internal/agent/agent.go:1517-1521`, `internal/agent/agent.go:1541-1549` |
| 5 | The gateway keeps pinging on its 15 s schedule, and the pings get no answer. | `internal/gateway/wsconn.go:247-276`, `internal/gateway/hub.go:583-602` |
| 6 to 8 | A call in this window takes a slot and its `req` goes to a connection that cannot answer. It waits for its first body until the close at step 9. The live test sent no call in this window. | `internal/gateway/hub.go:731-795`, `docs/demo/test-log.md:88` |
| 9 | The gateway's heartbeat waits the smaller of 15 s and the time left until 45 s of silence. At 45 s it closes the socket with the reason `no heartbeat`. | `internal/gateway/wsconn.go:250-263` |
| 10 | The hub's read loop ends and the box's connection is cleared, so the box shows offline. The gateway logs `box <name>: connection closed after <time up>: <reason>`. The reason is the hub's own when the hub closed the socket: `no heartbeat`, a send past the 10 s send timeout, a newer connection on the same box token, a disabled, released or re-enrolled box, Confirm, or shutdown. Otherwise it is how the agent's side ended: the agent's close frame and its status (`StatusNormalClosure` on Ctrl-C; from agent 0.1.3, `StatusGoingAway` when its own heartbeat ends the connection, and the agent's own output names why), or a connection that ended without one (the agent's process ended, a write timed out, or the network cut it), or a frame the gateway cannot read. The line carries no text the agent sent: the close frame's text and a read error's detail stay out of the log. | `wsConn.closeReason` in `internal/gateway/wsconn.go` |
| 11 | Every open stream on that connection fails with `box went offline`. | `internal/gateway/hub.go:549`, `internal/gateway/hub.go:457-467` |
| 12, 13 | The proxy writes the ledger row with 503 and answers 503 `box went offline` as JSON, since no head had arrived. A call that was already streaming gets the final SSE error event instead. | `internal/gateway/proxy.go:213-214`, `internal/gateway/proxy.go:353-355`, `internal/gateway/proxy.go:515-520`, `internal/gateway/proxy.go:593-601` |
| 14 | `CloseConnection` sets `disconnected_at` and, when no other row is open for the box, writes a `box_offline` event. | `internal/gateway/hub.go:551-553`, `internal/store/store.go:398-426` |
| 15 to 17 | A new call finds the box offline before shaping: 503 `box offline`, with a ledger row whose model is empty. The card shows `offline` with the disconnect time as last seen, and the messenger shows `<box> is offline`; a status read that has not finished within 5 seconds counts as failed (`READ_TIMEOUT`), so a phone that leaves the Wi-Fi shows a failed check in the status bar within seconds. | `internal/gateway/proxy.go:315-319`, `internal/gateway/api.go:885`, `internal/gateway/api.go:891-900`, `web/chat/messenger.js:76`, `:710`, `:758-768` |
| 18 | On wake, a read on the closed connection fails, or the agent's own check finds 45 s or more since the last frame. That check runs every 15 s, so it closes at the first check at or after 45 s, with a close frame that says so. | `internal/agent/agent.go:1509-1516`, `internal/agent/agent.go:1536-1538` |
| 19 | The agent cancels every engine call and waits for them to return. The connection lasted more than 15 s past its welcome, so the reconnect delay starts again at 1 s; failed dials double it up to 30 s. | `internal/agent/agent.go:1581-1585`, `internal/agent/agent.go:1329-1347`, `internal/agent/agent.go:64`, `internal/agent/agent.go:74` |
| 20 | The agent dials with `Authorization: Bearer` and the box token, within 15 s. | `internal/agent/agent.go:1427-1437` |
| 21 | The hub looks up the token's SHA-256, refuses a disabled box (403) and a switched-off box (503 `box switched off by the gateway steward`, ADR 0036), and accepts the WebSocket with a 4 MiB read limit for the agent's frames. | `internal/gateway/hub.go:472-518` |
| 22 | The agent sends `hello` with the card it built when `run` started; the hub waits up to 10 s for it. | `internal/agent/agent.go:1453-1454`, `internal/gateway/hub.go:512-518` |
| 23 | The hub keeps the card in memory and saves it in `boxes.card_json`. | `internal/gateway/hub.go:519`, `internal/gateway/hub.go:298-328` |
| 24 | The hub sends `welcome` with the box name; the agent waits up to 10 s for it. | `internal/gateway/hub.go:520`, `internal/agent/agent.go:1455-1465` |
| 25 | `OpenConnection` inserts a `connections` row and, when no other row is open, a `box_online` event. | `internal/gateway/hub.go:523-528`, `internal/store/store.go:370-396` |
| 26 | The hub sets the box's connection, closes any older one, logs `box <name>: online` and starts the heartbeat. | `internal/gateway/hub.go:528-540` |
| 27 | The agent prints `connected: <box> is online at <address>, sharing <models>`. | `internal/agent/agent.go:1466-1468` |

Measured on production with the agent frozen by `SIGSTOP` to stand in for sleep: the card went offline after 45.1 to 45.3 s, and came back online 1.4 to 1.45 s after the process was thawed (`docs/demo/test-log.md:40-41`, `docs/demo/test-log.md:72`). A frozen process differs from a closed lid. Whether the agent's silence check counts time asleep depends on the operating system's clock, since it measures with `time.Now` differences (`internal/agent/agent.go:1511`).

When SIGTERM drains the agent, it sends `avail` with `paused` first. The card shows the box as paused, new calls go to other boxes or get 503 `box paused`, the calls in flight finish, and the connection closes (`internal/agent/avail.go`, `TestDrainEndToEnd` in `test/integration/avail_test.go`).

When the producer stops the agent with Ctrl-C, the WebSocket closes with the reason `ct-agent stopped` and the gateway marks the box offline when its read ends; measured at 0.16 to 0.42 s (`internal/agent/agent.go:1524-1531`, `internal/gateway/hub.go:542-549`, `docs/demo/test-log.md:17`, `docs/demo/test-log.md:43`, `docs/demo/test-log.md:70`).

A drop too short for the gateway to notice ends differently. The agent dials again while the hub still holds the old socket: the hub records the new connection first, points the box at it and closes the old socket. The box stays online throughout, the old connection's streams fail with `box went offline`, and the journal writes neither `box_offline` nor `box_online` (`internal/gateway/hub.go:523-536`, `internal/gateway/hub.go:544-553`, `internal/store/store.go:398-400`, `TestReconnectReplacesConnection` at `internal/gateway/hub_test.go:1055`).

What the agent does with each answer to its dial:

| Answer | Agent does | Code |
|---|---|---|
| 101 upgrade, then `welcome` | serves frames: the box is online | `internal/agent/agent.go:1463-1469` |
| 401 | reads its config file again, up to three times, for a new token after a re-enrollment; ends when none is there | `internal/agent/agent.go:1441-1442`, `internal/agent/agent.go:1342-1359`, `internal/agent/agent.go:1374-1409` |
| 403 | ends with `the operator has disabled <box>` | `internal/agent/agent.go:1443-1444` |
| any other status, a network error, or no `welcome` within 10 s | tries again after the reconnect delay | `internal/agent/agent.go:1446-1448`, `internal/agent/agent.go:1337-1347` |

## Frames

Every frame is one WebSocket text message holding a JSON object. Keys other than `t` are left out when empty, `b` is base64, and either side closes the connection on a frame it cannot decode. The gateway reads at most 4 MiB per message from an agent, and the agent at most 16 MiB from the gateway, since a `req` frame carries up to 10 MiB of multipart audio in base64 (`internal/proto/frame.go:20-35`, `internal/proto/frame.go:256-300`, `internal/gateway/hub.go:50`, `internal/agent/agent.go:65`).

| Type (`t`) | Direction | Fields | When it is sent | Code |
|---|---|---|---|---|
| `hello` | agent to gateway | `card`, `computer_id`, `avail` (absent means serving) | first frame on every connection, within 10 s of the upgrade | `internal/agent/agent.go:1347`, `internal/gateway/hub.go:453-458` |
| `hello` (later) | agent to gateway | `card` | after a rescan (a `--rescan-every` tick, every 30 s by default), when it changed the shared models or, on LM Studio, a context; the hub replaces the card at most once every 10 s, so new calls route on the new models and calls in flight finish | `internal/agent/agent.go` (`serve`), `internal/gateway/hub.go` (`read`, `setCard`) |
| `welcome` | gateway to agent | `h.box` | after the hello is accepted and the card saved | `internal/gateway/hub.go:461` |
| `req` | gateway to agent | `id`, `m`, `p`, `h` (`Content-Type: application/json`), `b` | once per relayed chat call, after a slot is taken | `internal/gateway/proxy.go:404-405`, `internal/gateway/hub.go:685-686` |
| `head` | agent to gateway | `id`, `s`, `h` (`Content-Type`, and `Retry-After` in whole seconds on a 503 or 429) | when the engine answers, once per request | `internal/agent/agent.go:1931-1936`, `internal/agent/ollama_native.go:977` |
| `body` | agent to gateway | `id`, `b` | passthrough: each engine read of up to 32 KiB; native: one SSE event per frame | `internal/agent/agent.go:1940-1950`, `internal/agent/ollama_native.go:980` |
| `end` | agent to gateway | `id`, `timing` (when the request reached the engine) | after the last `body` | `internal/agent/agent.go:1961`, `internal/agent/ollama_native.go:1017-1018`, `internal/agent/timing.go:31-36` |
| `error` | agent to gateway | `id`, `e`, `reason` (when the agent ended the call for a pause, which counts as no failure of the box) | `engine unavailable`: the engine call failed before an answer came, or on the native path the engine answered a status other than 200 and its error body could not be read. `engine stopped mid-answer`: a read of the answer failed partway; on the native path that includes an answer ending without its done line and a line over 1 MiB. `engine sent an answer ct-agent cannot read`: on the native path, a streamed line was not JSON, after the 200 `head` had gone out. `the box's sharing hours are over`, with the reason `schedule`: the agent ended a call 2 minutes after its hours did. Held back for a request the gateway cancelled | `internal/agent/agent.go:1804-1811`, `internal/agent/agent.go:1927`, `internal/agent/agent.go:1954`, `internal/agent/ollama_native.go:883`, `internal/agent/ollama_native.go:910`, `internal/agent/ollama_native.go:938`, `internal/agent/ollama_native.go:983-987`, `internal/agent/ollama_native.go:1021-1027`, `internal/agent/agent.go:72` |
| `cancel` | gateway to agent | `id` | `Stream.Close` while the agent has not ended the request: the consumer left, the First byte or Total timer fired, or the consumer read too slowly | `internal/gateway/hub.go:938`, `internal/gateway/hub.go:946-948` |
| `ping` | both ways | none | every 15 s from each side | `internal/gateway/hub.go:540`, `internal/gateway/wsconn.go:272`, `internal/agent/agent.go:1517` |
| `pong` | both ways | none | in answer to a `ping`, one outstanding at a time | `internal/gateway/hub.go:570-571`, `internal/gateway/wsconn.go:224-233`, `internal/agent/agent.go:1541-1549` |
| `avail` | agent to gateway | `avail`: `state`, `reason`, `until`, `schedule` (the box's weekly hours; absent means none) | when the box starts or stops taking new work while connected, and when its hours or the time of the next change differ from those last sent; a pause and a drain send it before the first refusal. More than 10 in a minute close the connection | `internal/agent/avail.go`, `internal/gateway/avail.go` |
| `loaded` | agent to gateway | `loaded` | on Ollama, at each connection's start and whenever the list of shared models Ollama has loaded changes; the hub keeps it in memory for `auto` alone | `internal/agent/warm.go:134-139`, `internal/gateway/hub.go:330-368`, `internal/gateway/hub.go:576-577` |

The request id comes from one counter the hub shares across all boxes (`internal/gateway/hub.go:77`, `internal/gateway/hub.go:741`). The agent reads only `t` from `welcome` and ignores frame types other than `ping`, `req` and `cancel` (`internal/agent/agent.go:1379`, `internal/agent/agent.go:1450-1485`).

## Timers

| Timer | Value | Side | Counts from | When it fires | What follows | Code |
|---|---|---|---|---|---|---|
| Heartbeat | 15 s | both | the welcome, then each ping | each interval | sends `ping`; the gateway also reads the box row and closes the connection when the box was disabled, released, enrolled again or switched off | `internal/gateway/hub.go:117`, `internal/gateway/wsconn.go:264-275`, `internal/gateway/hub.go:587-602`, `internal/agent/agent.go:228-230`, `internal/agent/agent.go:1503-1523` |
| Offline | 45 s | both | the last frame received | no frame for 45 s | the gateway closes at 45 s and marks the box offline; the agent closes at its first 15 s check at or after 45 s, with the close frame `no word from the gateway for 45s`, and reconnects; open calls get 503 `box went offline` | `internal/gateway/hub.go:117-119`, `internal/gateway/wsconn.go:250-263`, `internal/agent/agent.go:231-233`, `internal/agent/agent.go:1511-1516` |
| Queue wait | 90 s, for all the queues of a pool call together | gateway | the call joining the wait list | no slot in 90 s | 429 `box busy`; nothing reaches the agent | `internal/gateway/hub.go:117`, `internal/gateway/hub.go:646`, `internal/gateway/hub.go:652-653` |
| First byte | 5 min, streamed calls only | gateway | the `req` frame being sent | no head with a first body in 5 min | 504 `box timed out`; `cancel` to the agent. A batch call waits up to Total (ADR 0010) | `internal/gateway/hub.go:117-119`, `internal/gateway/hub.go:753-756`, `internal/gateway/hub.go:791-792` |
| Total | 10 min; 30 min for `/v1/videos` | gateway | the `req` frame being sent; queue time is left out | the call still running at 10 minutes | the final SSE event `box timed out`, or 504 `box timed out` for a batch call with no answer yet; a ledger row with 504, and `cancel` to the agent. A batch call with no answer at 5 minutes gets the log line `box <name>: batch call <id> has had no answer for 5m0s; the 10m0s limit ends it` | `internal/gateway/hub.go:63`, `internal/gateway/hub.go:117-119`, `internal/gateway/hub.go:751`, `internal/gateway/hub.go:938-948` |

Other limits on this path:

| Limit | Value | Code |
|---|---|---|
| Frame write deadline | 10 s per frame, on both sides | `internal/gateway/hub.go:119`, `internal/gateway/hub.go:411-413`, `internal/agent/agent.go:68`, `internal/agent/agent.go:1481-1485` |
| Hello and welcome | 10 s: the gateway's wait for `hello`, and the agent's for sending `hello` and receiving `welcome` | `internal/gateway/hub.go:49`, `internal/gateway/hub.go:512-518`, `internal/agent/agent.go:67`, `internal/agent/agent.go:1453-1459` |
| Dial | 15 s | `internal/agent/agent.go:66`, `internal/agent/agent.go:1433` |
| Reconnect delay | 1 s, doubling to 30 s; back to 1 s after a connection that lasted 15 s past its welcome | `internal/agent/agent.go:64`, `internal/agent/agent.go:74`, `internal/agent/agent.go:1329-1341` |
| Slots and wait list | 2 running and 20 waiting per box; the agent's `--slots 1` lowers the running count to 1 | `internal/gateway/hub.go:117` |
| Body held for a slow reader | 8 MiB per call, then 502 `consumer too slow` | `internal/gateway/hub.go:51`, `internal/gateway/hub.go:867-868` |
| Rate limit | 120 chat calls a minute and 2000 a day per key by default, changed live by `ct-gateway admin rate-limit`, for every key or for one key until an end time (ADR 0048), counted in memory | `internal/gateway/proxy.go:163`, `internal/gateway/proxy.go:226-235`, `internal/gateway/ratewindow.go:22-44` |
| Request body and `max_tokens` | 1 MiB, and the answer cap: 4096 until `admin max-tokens` sets another, from 1 to 32768, read at most once in 2 s; for a call that thinks, up to 32768 by the box's speed and context, until `admin thinking-tokens` sets a fixed limit | `internal/gateway/proxy.go:29-36`, `internal/gateway/proxy.go:97-121` |
| Write to the consumer | 30 s for each write and flush of a relayed answer, and of a Co-Create room's stream (`internal/gateway/rooms.go`) | `internal/gateway/proxy.go:66-68`, `internal/gateway/proxy.go:164`, `internal/gateway/proxy.go:565-587` |
| Gateway HTTP server | write timeout left at zero, so an answer can stream for its 10 minutes; the relay sets a 30 s deadline for each write itself | `cmd/ct-gateway/main.go:209-212` |

## Source of truth

- `deploy/Caddyfile`
- `cmd/ct-gateway/main.go`
- `internal/gateway/api.go`
- `internal/gateway/proxy.go`
- `internal/gateway/hub.go`
- `internal/store/store.go`
- `internal/proto/frame.go`
- `internal/agent/agent.go`
- `internal/agent/ollama_native.go`
- `internal/engine/engine.go`
- `web/chat/messenger.js`
- `web/dashboard.js`
- `web/app.js`
- `internal/gateway/hub_test.go`
- `internal/gateway/proxy_test.go`
- `internal/agent/agent_test.go`
- `docs/demo/test-log.md`
