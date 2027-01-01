# Community Tokens architecture

People who run a language model on their own computer can share it with others through Community Tokens. A small program on that computer calls out to a server on the internet and keeps the line open; when someone sends a question, the server passes it down that line, the computer answers, and the answer comes back the same way. The documents in this folder show each part, from the whole system down to the code that runs it.

The set describes the code at commit `9517bad` on `build/demo`: release `2d39279`, which served communitytokens.org on 11 December 2026, with the final-review fixes and the answer cap setting (`admin max-tokens`), which release `2d39279` does not carry. Where a code comment and the code disagree, the set states what the code does.

## What Community Tokens is

Community Tokens, an initiative under the Economy of Wisdom Foundation, a not-for-profit society, lets a producer share the language model on their own computer: one command installs `ct-agent`, which connects the computer out to the gateway at communitytokens.org and opens no port. A consumer gets a key on the landing page and calls the producer's box at `https://<box>.communitytokens.org/v1` from code, from Try it on the dashboard or from the messenger, and the gateway checks the key and its limits, then passes each call (chat, images, speech, transcriptions or videos) down the connection the producer's computer opened. A public ledger records each relayed call as counts and timings (box, model, tokens in and out, time to first token, duration and status) with no prompt or answer text.

The site shows the gateway as the community it serves, "Vancouver Community Gateway" until `ct-gateway admin gateway-name "TEXT"` sets another name; the gateway still runs on AWS, as described here. The same scripts deploy a gateway for another city at its own address; Frankfurt and Singapore run beside Vancouver ([ADR 0062](../adr/0062-regional-gateways-from-one-set-of-scripts.md)).

A planned direction, one gateway in each community centre, aggregating local compute and linking to the gateways of other communities, is described in [Direction: community gateways](1-system-context.md#direction-community-gateways). It is marked as planned there, with the issue that tracks each part.

## The system on one page

This picture folds the first two C4 levels into one view. [1-system-context.md](1-system-context.md) and [2-containers.md](2-containers.md) draw each level in full.

```mermaid
flowchart LR
    producer["Producer<br/>shares a computer"]
    consumer["Consumer<br/>code, dashboard Try it, messenger"]
    operator["Operator<br/>Community Tokens"]

    subgraph laptop ["Producer's computer: macOS, Linux or Windows"]
        agent["ct-agent<br/>Go program, opens no port"]
        engine["Ollama, LM Studio, vLLM or llama-server<br/>127.0.0.1 on 11434, 1234, 8000 or 8080"]
    end

    subgraph aws ["AWS EC2 host, ca-central-1"]
        caddy["Caddy<br/>TLS on ports 80 and 443<br/>redirects www to the apex"]
        gateway["ct-gateway serve<br/>Go, 127.0.0.1:8080<br/>internal listener 127.0.0.1:8081"]
        db[("SQLite<br/>/var/lib/ct/ct.db")]
    end

    producer -->|"enrolls in the browser"| caddy
    producer -->|"runs the install command"| agent
    agent -->|"HTTP to a loopback address only"| engine
    agent -->|"enroll and status: HTTPS API calls<br/>/api/enroll/redeem, /api/enroll/token, /api/boxes/box-name"| caddy
    agent -->|"run: dials out, WebSocket over TLS<br/>/agent/connect with the box token"| caddy
    consumer -->|"HTTPS: box-name.communitytokens.org/v1<br/>with a consumer key"| caddy
    caddy -->|"HTTP to 127.0.0.1:8080"| gateway
    caddy -->|"HTTP to 127.0.0.1:8081<br/>/internal/tls-ask before a box certificate"| gateway
    gateway -->|"reads and writes"| db
    operator -->|"SSH: ct-gateway admin"| db

    classDef person fill:#dbe9f7,stroke:#2f6fb0,color:#111111
    classDef ext fill:#e6e6e6,stroke:#6b6b6b,color:#111111
    classDef store fill:#fff1c7,stroke:#a07800,color:#111111
    class producer,consumer,operator person
    class engine ext
    class db store
```

| Part | What it does | Code |
|---|---|---|
| `ct-agent` | Runs on the producer's computer (macOS, Linux or Windows, arm64 or amd64; `install.sh` serves macOS and Linux, and Windows takes the binary by hand). Enrolls the computer, then dials out to the gateway and relays each call to the engine. | `cmd/ct-agent/main.go:43-49`, `internal/agent/agent.go:1318-1362`, `deploy/install.sh:115-132` |
| Ollama, LM Studio, vLLM or llama.cpp's llama-server | The producer's engine, software outside this repository, reached at `http://127.0.0.1:11434`, `http://127.0.0.1:1234`, `http://127.0.0.1:8000` or `http://127.0.0.1:8080`. The agent probes the four ports together; when more than one answers, the producer chooses, and with no terminal the engine that has a model loaded wins (`--engine URL` names one). | `internal/engine/engine.go:22-25` |
| Caddy | Holds the TLS certificates and binds ports 80 and 443, which the security group opens to the internet. It answers `www.communitytokens.org` itself with a permanent redirect to `https://communitytokens.org` and passes the apex and every box host to the gateway on `127.0.0.1:8080`. Before it gets a certificate for a box host, it asks the gateway's internal listener at `127.0.0.1:8081/internal/tls-ask`, which answers 200 only for the apex, www and enrolled box names. | `deploy/Caddyfile:12-14`, `:38-57`, `deploy/caddy.service:27-29`, `deploy/aws/create-infra.sh:218-219`, `internal/gateway/api.go:332-358` |
| `ct-gateway serve` | One Go process with two listeners. `127.0.0.1:8080` serves the landing page, dashboard and messenger, the enrollment and key APIs, every box address, the agent connections and the ledger; `127.0.0.1:8081` answers only Caddy's certificate check. | `cmd/ct-gateway/main.go:87-88`, `:112-131`, `:155-172`, `internal/gateway/api.go:115-165`, `deploy/ct-gateway.service:15` |
| SQLite database | One database, `/var/lib/ct/ct.db`, in WAL mode, so SQLite keeps `ct.db-wal` and `ct.db-shm` beside it. It holds invites, enrollments, boxes, keys, connections, the ledger (`usage`), the relay failures the pool covered (`relay_failures`), settings, the activity journal (`events`), badge awards, the days each box was hero (`hero_days`), vouches, showcases, the games and apps that makers send (`showcase_entries`), browser tabs, MCP counts, the Execution Node, plugin and tool-call tables, and the Constellation's gateways and their invites (24 tables in all). | `cmd/ct-gateway/main.go:26`, `internal/store/store.go:19-119`, `:170`, `:1361-1376` |
| `ct-gateway admin` | The operator's commands (among them `invite`, `owner-invites`, `invite-tree`, `pause-keys`, `require-vouch`, `key-rate`, `max-tokens`, `thinking-tokens`, `donate-url`, `gateway-name`, `gateway-place`, `disable-key`, `enable-key`, `key-info`, `top-keys`, `disable-box`, `box-off`, `box-on`, `feature-off`, `feature-on`, `rotate-owner-key`, `release-name`, `award`, `revoke`, `badges`, `title`, `profile`, `vouch`, `revoke-vouch`, `timings`, `performance`, `box-health`, `box-health-reset`, `health-order`, `pool-trial`, the showcase queue's commands and the Execution Node and plugin commands), run on the host over SSH against the same database. | `deploy/admin.sh:47-56`, `internal/gateway/admin.go:21-154` |

## How the agent reaches the network

The agent opens every connection it uses. We haven't found a listening socket anywhere in the agent's code (`cmd/ct-agent`, `internal/agent`, `internal/engine`, `internal/hw`, `internal/proto`), so the producer's router forwards no port. Each command reaches the gateway in its own way:

| Command | What it sends to the gateway | Code |
|---|---|---|
| `ct-agent enroll CODE` | `POST /api/enroll/redeem` with the enrollment code, the machine's card and, when the computer already holds a box token for the same server, that token. Then `GET /api/enroll/token` every 2 s, with the code and the redeem secret in the `X-Enroll-Code` and `X-Redeem-Secret` headers, until the producer presses Confirm or 10 minutes pass; the answer to the last poll carries the box token. | `internal/agent/agent.go:63`, `:194-195`, `:760-765`, `:874-912`, `internal/gateway/api.go:126`, `:129` |
| `ct-agent status` | `GET /api/boxes/<box>`, to show whether the box is online, paused or offline. | `internal/agent/agent.go:962`, `internal/gateway/api.go:126` |
| `ct-agent leave` | `POST /api/boxes/<box>/leave` with the owner key in `Authorization` and the box token in the body, to take the box off the network ([ADR 0069](../adr/0069-a-producer-takes-their-own-box-off-the-network.md)). | `internal/agent/leave.go`, `internal/gateway/leave.go` |
| `ct-agent run` | One WebSocket to `wss://<server host>/agent/connect`, which it keeps open and dials again when it drops. | `internal/agent/agent.go:1010`, `:1208-1254`, `:1318-1362`, `internal/gateway/api.go:164` |

The server is `https://communitytokens.org` unless `enroll --server` names another, and the configuration file keeps it for `run` and `status`. On communitytokens.org each request goes through Caddy's apex block. Each carries `User-Agent: ct-agent/<version>`, and the HTTPS calls use a client with a 30 s timeout that follows no redirect. (`internal/agent/agent.go:53`, `:68`, `:183`, `:298-325`, `:1328-1329`, `cmd/ct-agent/main.go:89`, `deploy/Caddyfile:38-42`)

While `run` holds the connection, the gateway sends each consumer's chat call down it, the agent asks the engine on the same computer, and the answer travels back up the same connection. The gateway answers `GET /v1/models` itself from the box's latest card; that call sends nothing to the agent and takes no slot. (`internal/gateway/proxy.go:322-323`, `:443-460`, `:512`) The sequence below follows `ct-agent run` and one chat call.

```mermaid
sequenceDiagram
    autonumber
    participant engine as Ollama on 127.0.0.1
    participant agent as ct-agent
    participant caddy as Caddy
    participant gateway as ct-gateway
    participant consumer as Consumer

    agent->>caddy: WebSocket dial to wss://communitytokens.org/agent/connect, box token in Authorization
    caddy->>gateway: passes the upgrade to 127.0.0.1:8080
    agent->>gateway: hello frame with the card
    gateway->>agent: welcome frame
    Note over agent,gateway: the connection stays open, and each side sends a ping frame every 15 s
    consumer->>caddy: POST /v1/chat/completions, consumer key in Authorization
    caddy->>gateway: passes the call to 127.0.0.1:8080
    gateway->>gateway: checks the key and its limits, shapes the body, takes a slot
    gateway->>agent: req frame down the open connection
    agent->>engine: POST to the engine on a loopback address
    engine-->>agent: the answer, streamed
    agent-->>gateway: head frame, body frames, end frame
    gateway-->>consumer: each chunk written and flushed at once, through Caddy
    gateway->>gateway: one ledger row with counts and timings
```

| Step | What happens | Code |
|---|---|---|
| 1 | `ct-agent run` dials `wss://<server host>/agent/connect` within 15 s, sending `Authorization: Bearer <box token>` and `User-Agent: ct-agent/<version>`. | `internal/agent/agent.go:65`, `:1322-1330` |
| 2 | Caddy's apex block proxies the upgrade to the gateway, whose route `/agent/connect` goes to the hub. The hub looks the token up by its hash and refuses a disabled box. | `deploy/Caddyfile:38-42`, `internal/gateway/api.go:164`, `internal/gateway/hub.go:472-495` |
| 3 | The agent's first frame is `hello` with its card; the gateway waits up to 10 s for it and saves the card. | `internal/agent/agent.go:1347`, `internal/gateway/hub.go:45`, `:453-458` |
| 4 | The gateway answers `welcome`, and the box shows online. | `internal/gateway/hub.go:461-477`, `internal/agent/agent.go:1356-1361` |
| 5 | A consumer calls the box address with a key, from code, the dashboard's Try it or the messenger. | `web/app.js` (`renderExamples`), `web/dashboard.js` (`tryIt`), `web/chat/messenger.js:1537-1540` |
| 6 | Caddy's box-host block, with a certificate issued on demand, proxies the call to the gateway. | `deploy/Caddyfile:49-57` |
| 7 | The box proxy checks the key, the rate limit, the box and the body, reads the answer cap (the `max_tokens` setting, 4096 until `admin max-tokens` sets another, read at most once in 2 s), then the hub gives the call one of the box's slots (2 by default). | `internal/gateway/proxy.go:238-348`, `internal/gateway/hub.go:540-611` |
| 8 | The hub sends a `req` frame carrying the method, the path, one `Content-Type` header and the shaped body; the consumer's key and other headers stay at the gateway. | `internal/gateway/proxy.go:404-405`, `internal/gateway/hub.go:660-690` |
| 9 | The agent serves each `req` in its own goroutine, accepts only `GET /v1/models`, `POST` of `/v1/chat/completions`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` and `/v1/videos`, and `GET` of a video job's status or content, narrowed by the producer's `allow_endpoints`, and calls the engine through a client that connects only to loopback addresses, with no proxy and no redirects. | `internal/agent/agent.go:1437-1453`, `:1577-1598`, `:281-295` |
| 10 | The engine streams its answer. For an Ollama model with thinking turned off, and a request whose fields that chat carries, the agent calls Ollama's `/api/chat` and turns the answer back into the OpenAI shape; tools and tool calls go there too, and a request with `response_format`, a `tool_choice` that asks for a call or another field it would drop goes to `/v1/chat/completions`, with `think: false` written as `reasoning_effort: "none"` on Ollama 0.12.4 and later. | `internal/agent/agent.go:1843-1866`, `internal/agent/ollama_native.go:861-884` |
| 11 | The agent sends the engine's status and `Content-Type` in a `head` frame, each read of up to 32 KiB in a `body` frame, then `end`. | `internal/agent/agent.go:72`, `:1803-1830`, `internal/gateway/hub.go:781-803` |
| 12 | The gateway writes and flushes each chunk as it arrives, each write within 30 s, and Caddy passes each flush on. | `internal/gateway/proxy.go:562-605`, `deploy/Caddyfile:54-56` |
| 13 | The gateway writes one `usage` row: box, key id, model, token counts from the engine's usage report, time to first token, duration and status. | `internal/gateway/proxy.go:353`, `:464-484`, `internal/store/store.go:511-532` |

Keeping the line open:

- Each frame is one JSON object in one WebSocket text message; its field `t` names the type. (`internal/proto/frame.go:18-30`, `:281-290`)
- Each side sends a `ping` frame every 15 s, and any frame counts as a sign of life. After 45 s of silence the gateway closes the connection and the box shows offline; the agent closes it after 45 s without a frame from the gateway. (`internal/gateway/hub.go:108`, `internal/gateway/wsconn.go:247-278`, `internal/gateway/hub.go:522-524`; `internal/agent/agent.go:140-141`, `:197-202`, `:1390-1410`, `:1426`)
- When the connection drops, the agent dials again after 1 s, doubling the wait up to 30 s. (`internal/agent/agent.go:63`, `:1208-1254`)

[3-components-agent.md](3-components-agent.md) shows the agent's parts, [5-dynamic-chat-call.md](5-dynamic-chat-call.md) follows one call in full, and [6-security-privacy-and-limits.md](6-security-privacy-and-limits.md) lists each secret and limit on this path.

## How to read the set

The C4 model draws software as a set of maps at different zoom levels, the way an atlas has a country map, a city map and a street map. Each document here is one of those maps, or one of the C4 model's supporting views. The model is described at [c4model.com](https://c4model.com).

| View | Zoom | What it shows | Document |
|---|---|---|---|
| System context, level 1 | the whole system as one box | the people who use Community Tokens and the outside systems it relies on | [1-system-context.md](1-system-context.md) |
| Containers, level 2 | inside the system | the programs and data stores, and how they talk to each other | [2-containers.md](2-containers.md) |
| Components, level 3 | inside one program | the main parts of `ct-gateway` and of `ct-agent` | [3-components-gateway.md](3-components-gateway.md), [3-components-agent.md](3-components-agent.md) |
| Deployment | where each piece runs | the AWS host and its services, and the producer's computer | [4-deployment.md](4-deployment.md) |
| Dynamic | one flow over time | numbered steps for an enrollment and for one chat call | [5-dynamic-enrollment.md](5-dynamic-enrollment.md), [5-dynamic-chat-call.md](5-dynamic-chat-call.md) |

C4's fourth level, code, is the source files themselves: every document names the file and line behind each box and arrow. Three documents cover topics that cross the levels: security and limits, delivery, and peer vouching.

## The documents

| Document | What it answers |
|---|---|
| [README.md](README.md) | What is Community Tokens, how does the agent reach the network, and where is each topic covered? |
| [1-system-context.md](1-system-context.md) | Who uses Community Tokens, and which outside systems does it depend on? |
| [2-containers.md](2-containers.md) | Which programs and data stores make up the system, and how do they connect? |
| [3-components-gateway.md](3-components-gateway.md) | What are the parts inside `ct-gateway`, and what does each one do with a request? |
| [3-components-agent.md](3-components-agent.md) | What are the parts inside `ct-agent`, and how does it reach the gateway and the engine? |
| [4-deployment.md](4-deployment.md) | Where does each piece run, and how is it installed and kept running? |
| [5-dynamic-enrollment.md](5-dynamic-enrollment.md) | What happens, step by step, from an invite to a box card showing online? |
| [5-dynamic-chat-call.md](5-dynamic-chat-call.md) | What happens, step by step, when a consumer sends one chat message? |
| [6-security-privacy-and-limits.md](6-security-privacy-and-limits.md) | Which secrets exist, where is each kept, what stays private, and which limits apply? |
| [7-delivery-and-gates.md](7-delivery-and-gates.md) | Which checks does a change pass on its way from a branch to production? |
| [8-peer-vouching.md](8-peer-vouching.md) | How do box owners and the steward vouch for boxes and keys, and which keys does a vouched-only box take? |
| [9-tools-domain-model.md](9-tools-domain-model.md) | Which concepts make up the MCP tools work, which package owns each, and which way may packages import? |
| [10-opt-in-task-allocation.md](10-opt-in-task-allocation.md) | Planned: how does opt-in multi-node task allocation work while keeping the gateway content-blind ([ADR 0029](../adr/0029-content-blind-gateway-and-opt-in-task-creation-nodes.md))? |

The words that visitors read follow [voice.md](../voice.md): whom the site talks to, its word list, and what stays as plain as it is.

For a first explanation, read this page, then [1-system-context.md](1-system-context.md) and [5-dynamic-chat-call.md](5-dynamic-chat-call.md).

## Glossary

| Term | Meaning | Code |
|---|---|---|
| producer | A person who enrolls a computer that runs a language model engine and shares one of its models. | `internal/gateway/enroll.go:19-43` |
| consumer | A person or program that holds a consumer key and calls a box. | `internal/gateway/proxy.go:238-358` |
| compute provider, AI user | The words the site uses for producer and consumer where it names them. The landing page names what they do: Share your computer and Get an API key. The code and these documents keep producer and consumer. | `web/index.html` |
| community gateway | Planned, not built. A gateway that sits in a community centre, aggregates the community's local compute (small data centres and computers people share) and can network with the gateways of other communities. Today three city gateways run on AWS: Vancouver, Frankfurt and Singapore. See [Direction: community gateways](1-system-context.md#direction-community-gateways), [#55](https://github.com/economyofwisdom/communitytokens.org/issues/55) and [#58](https://github.com/economyofwisdom/communitytokens.org/issues/58). | none (planned) |
| community centre | The place in a community where its gateway sits. Planned, as above. | none (planned) |
| task creation node | Planned. A dedicated opt-in node or client-side sidecar that inspects explicitly opted-in workloads, splits work into subtasks, dispatches them through the content-blind gateway and assembles results. See [10-opt-in-task-allocation.md](10-opt-in-task-allocation.md), [ADR 0029](../adr/0029-content-blind-gateway-and-opt-in-task-creation-nodes.md) and [#144](https://github.com/economyofwisdom/communitytokens.org/issues/144). | none (planned) |
| box | An enrolled computer's public name, which is also its address, `https://<box>.communitytokens.org`. A name is 3 to 32 lowercase letters, digits and hyphens; `www`, `api`, `admin`, `mail`, `dl`, `agent`, `status`, `steward` and `gateway` are reserved. | `internal/store/store.go:30-36`, `internal/gateway/enroll.go:45`, `:86-97` |
| card | The public description of a box: the hardware and engine the agent detected, the shared models, the name and location the producer declared, when the box joined, and the gateway's counts. The agent sends its machine card (hostname, hardware, engine, models and agent version) when it redeems the enrollment code and in each `hello` frame; the hostname and the engine's address stay off the public card. | `internal/proto/frame.go:109-146`, `internal/agent/agent.go:760-761`, `:1347`, `internal/gateway/api.go:39`, `:514-565` |
| agent | `ct-agent`, the Go program on the producer's computer, with the commands `enroll`, `configure`, `run`, `status` and `version`, and `help` for its usage text. | `cmd/ct-agent/main.go:26-36`, `:67-78` |
| gateway | `ct-gateway serve`, the one Go process on the AWS host, behind Caddy, that serves the site, the APIs, every box address and the agent connections. | `cmd/ct-gateway/main.go:112-131` |
| hub | The part of the gateway that holds each box's agent connection, its slots and wait list, and the heartbeat. | `internal/gateway/hub.go:50-118` |
| slot | Room for one call in progress on a box. Each box has 2 by default (a card's `slots` of 1 lowers it); up to 20 more calls wait up to 90 s, owner calls ahead of consumer calls. A pool call has one 90 s for all the queues it joins. A call still waiting after 90 s gets 429 `box busy`, and so does a consumer call that finds the wait list full. An owner call that finds the list full takes the place of the consumer who arrived last, and that consumer gets 429; when all 20 waiting calls are owners', the owner call gets 429. | `internal/gateway/hub.go:108`, `:536-626`, `internal/gateway/proxy.go:211-212` |
| wait list | The calls waiting for one of a box's slots, owner calls first, then in order of arrival. Also called the queue: the cards and `/_/status` report its length as `queue`. | `internal/gateway/hub.go:50`, `:54-55`, `:90`, `:166-171`, `internal/gateway/api.go:525`, `internal/gateway/messenger.go:119` |
| owner key | A `ctk_` key shown once when a producer confirms a new box. Its calls to that box wait ahead of consumer calls, and it proves the producer holds the box when they enroll its name again. | `internal/gateway/enroll.go:489-490`, `:128-141`, `internal/gateway/proxy.go:351` |
| consumer key | A `ctk_` key from `POST /api/keys`, shown once after the consumer accepts the notice. The landing page calls it an API key. Each key gets 120 chat calls a minute and 2000 a day by default. | `internal/gateway/api.go:478-518`, `internal/gateway/proxy.go:164`, `web/index.html` (`#get-an-api-key`) |
| box token | A `ctt_` secret the agent collects after Confirm and keeps in `~/.communitytokens/config.json` with mode 0600. The agent sends it each time it dials the gateway. | `internal/gateway/enroll.go:551-564`, `internal/agent/agent.go:79-87`, `:1328-1329` |
| invite | A `cti_` code the operator makes with `ct-gateway admin invite NOTE`, or the owner of a box with their owner key (ADR 0086). A producer needs one to start an enrollment, and Confirm marks it used. | `internal/gateway/admin.go:92-103`, `internal/gateway/enroll.go:232-244`, `internal/store/store.go:780` |
| enrollment code | A 52-character code, 32 random bytes in base32, that the landing page gets from `POST /api/enroll/start` and puts in the install command. It lasts 10 minutes. | `internal/gateway/enroll.go:284-295`, `internal/gateway/api.go:36`, `:393-394` |
| confirmation code | Six characters the agent prints as `XXX-XXX` after it redeems the enrollment code. The producer types them on the page to confirm that computer; the fifth wrong code expires the enrollment. | `internal/gateway/enroll.go:47-66`, `internal/agent/agent.go:779-781` |
| ledger | The `usage` table: one row for each relayed call (chat, image, speech, transcription or the creation of a video) the box proxy hands to the hub, whatever the outcome, and one for each such call sent to an offline box. A video's download has a row when its box answered it, and one for each job when its box failed it. Calls the hub turns away before anything reaches the agent get a row too: 429 `box busy`, or 499 when the consumer left while waiting. The ledger and its totals leave out the rows of a disabled box. A row holds the box, the key, the model, token counts from the engine's usage report (empty when a count is outside 0 to 10,000,000), time to first token, duration and status. `GET /api/ledger` publishes it with the key's 6-character label in place of the key id. | `internal/store/store.go:43-50`, `internal/gateway/proxy.go:207-223`, `:314-320`, `:351-353`, `:464-484`, `:513-518`, `internal/gateway/api.go:1050-1067` |
| frame | One message on the agent connection: a JSON object in one WebSocket text message, whose field `t` is `hello`, `welcome`, `req`, `head`, `body`, `end`, `error`, `cancel`, `ping`, `pong` or `loaded`. | `internal/proto/frame.go:18-48`, `:281-290` |

## Source-of-truth files

The set rests on these files. A path ending in `/` means every file in that folder.

| Area | Files | Main document |
|---|---|---|
| Agent | `cmd/ct-agent/main.go`, `internal/agent/agent.go`, `internal/agent/ollama_native.go`, `internal/agent/lock_unix.go`, `internal/engine/engine.go`, `internal/hw/`, `internal/proto/frame.go` | [3-components-agent.md](3-components-agent.md) |
| Gateway | `cmd/ct-gateway/main.go`, `internal/gateway/api.go`, `internal/gateway/hub.go`, `internal/gateway/proxy.go`, `internal/gateway/enroll.go`, `internal/gateway/messenger.go`, `internal/gateway/admin.go` | [3-components-gateway.md](3-components-gateway.md) |
| Store | `internal/store/store.go` | [2-containers.md](2-containers.md) |
| Web pages | `web/web.go`, `web/messenger.go`, `web/index.html`, `web/app.js`, `web/common.js`, `web/dashboard.html`, `web/dashboard.js`, `web/chat/messenger.html`, `web/chat/messenger.js` | [2-containers.md](2-containers.md) |
| Deployment | `deploy/Caddyfile`, `deploy/ct-gateway.service`, `deploy/caddy.service`, `deploy/install.sh`, `deploy/deploy.sh`, `deploy/remote.sh`, `deploy/admin.sh`, `deploy/aws/create-infra.sh`, `scripts/build.sh` | [4-deployment.md](4-deployment.md) |
| Gates | `check.sh`, `test.sh`, `.githooks/`, `.claude/settings.json`, `.claude/hooks/`, `tools/cmd/guard/`, `.github/workflows/ci.yml`, `.github/workflows/nightly.yml`, `.gitleaks.toml`, `scripts/tools.lock` | [7-delivery-and-gates.md](7-delivery-and-gates.md) |
| Decisions | `docs/adr/` | every document |
| Measurements on production | `docs/demo/test-log.md` | [5-dynamic-enrollment.md](5-dynamic-enrollment.md), [5-dynamic-chat-call.md](5-dynamic-chat-call.md) |

## Previewing the diagrams

- GitHub renders `mermaid` code blocks in Markdown files, so each document shows its diagrams on the repository's file page.
- To preview on a computer, use a viewer built on Mermaid 10 or later, such as the Mermaid Live Editor at [mermaid.live](https://mermaid.live) or the Mermaid CLI (`mmdc`, from the npm package `@mermaid-js/mermaid-cli`).
- The diagrams use two Mermaid types only, `flowchart` and `sequenceDiagram`. Subgraph frames mark the C4 boundaries, and labelled arrows name each connection.
- Colour key on this page: blue for people, grey for software outside this repository, yellow for the data store.

## Source of truth

- `CLAUDE.md:5-7`
- `web/index.html` (`#share-your-computer`, `#get-an-api-key`)
- `cmd/ct-agent/main.go:26-46`, `:67-78`, `:89`
- `cmd/ct-gateway/main.go:26`, `:87-88`, `:112-131`, `:155-172`
- `internal/agent/agent.go:53`, `:62-68`, `:72`, `:79-87`, `:139-141`, `:183`, `:194-202`, `:281-325`, `:760-765`, `:779-781`, `:874-912`, `:962`, `:1010`, `:1208-1254`, `:1318-1362`, `:1390-1410`, `:1388`, `:1426`, `:1437-1453`, `:1577-1598`, `:1731-1740`, `:1803-1830`
- `internal/agent/ollama_native.go:861-884`
- `internal/engine/engine.go:22-25`
- `internal/proto/frame.go:18-80`, `:281-290`
- `internal/gateway/api.go:36`, `:39`, `:115-165`, `:324-347`, `:393-394`, `:472-512`, `:514-565`, `:884-901`, `:1050-1067`
- `internal/gateway/hub.go:45`, `:50-118`, `:164-169`, `:417-478`, `internal/gateway/wsconn.go:247-278`, `internal/gateway/hub.go:522-524`, `:536-690`, `:781-803`
- `internal/gateway/proxy.go:164`, `:207-223`, `:238-482`, `:513-518`, `:562-605`
- `internal/gateway/enroll.go:19-66`, `:86-97`, `:128-141`, `:232-244`, `:284-295`, `:489-490`, `:551-564`
- `internal/gateway/messenger.go:119`
- `internal/gateway/admin.go:21-154`
- `internal/store/store.go:19-119`, `:170`, `:511-532`, `:780`, `:1361-1376`
- `web/app.js` (`renderExamples`), `web/dashboard.js` (`tryIt`), `web/chat/messenger.js:1537-1540`
- `deploy/Caddyfile:12-14`, `:38-57`, `deploy/caddy.service:27-29`, `deploy/ct-gateway.service:15`, `deploy/install.sh:115-132`, `deploy/admin.sh:47-56`, `deploy/aws/create-infra.sh:218-219`
