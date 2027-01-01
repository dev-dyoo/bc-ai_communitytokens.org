# Containers

Community Tokens, an initiative under the Economy of Wisdom Foundation, a not-for-profit society, runs on one rented server in Canada and on each producer's own computer. On the server, a program called Caddy answers every visitor, sends `www.communitytokens.org` on to the apex, and hands each request for the apex or a box to the gateway, which keeps its records in one database file and also serves the web pages and the agent download. On a producer's computer, the agent connects out to the server, listens on no port of its own, and passes each request to the language model running beside it.

This page is level 2 of the C4 set. [1-system-context.md](1-system-context.md) draws Community Tokens as one box; this page opens that box and shows the programs and data stores inside it, the programs on each producer's computer, and every connection between them. [README.md](README.md) lists the whole set.

The containers below are the ones on the hub. Another city's gateway has the same containers on a server of its own, and one more: `ct-beacon.service`, which sends the hub a signed heartbeat ([ADR 0062](../adr/0062-regional-gateways-from-one-set-of-scripts.md)); the Frankfurt and Singapore gateways run that way. The plan for one gateway per community, linked to each other, is in [Direction: community gateways](1-system-context.md#direction-community-gateways). The planned direction for opt-in task allocation with a content-blind gateway is in [10-opt-in-task-allocation.md](10-opt-in-task-allocation.md) and [ADR 0029](../adr/0029-content-blind-gateway-and-opt-in-task-creation-nodes.md).

## The containers in one picture

```mermaid
flowchart TB
  producer(["Producer<br/>browser and terminal"])
  consumer(["Consumer<br/>browser"])
  apiclient(["Consumer's API client<br/>curl or the OpenAI Python library"])

  subgraph sys["Community Tokens"]
    subgraph pc["On each producer's computer, one per box"]
      installsh["install.sh<br/>POSIX shell, run once from the page's command"]
      agent["ct-agent<br/>Go binary, listens on no port"]
      cfg[("config.json<br/>~/.communitytokens, mode 0600<br/>holds the box token")]
    end
    pages["Web pages<br/>landing page, dashboard, messenger<br/>run in the visitor's browser<br/>served by ct-gateway from its binary"]
    subgraph host["One EC2 host in AWS ca-central-1"]
      caddy["Caddy 2.11.9<br/>TLS front, binds TCP 443 and 80"]
      subgraph gwp["ct-gateway: one Go process, user ct"]
        pub["Public listener<br/>127.0.0.1:8080<br/>site, APIs, agent WebSocket, box API"]
        intl["Internal listener<br/>127.0.0.1:8081<br/>TLS ask"]
      end
      db[("SQLite database<br/>/var/lib/ct/ct.db")]
      dl[("Agent download<br/>/opt/ct/dl")]
    end
  end

  le["Let's Encrypt<br/>certificate authority"]
  engine["Ollama, LM Studio, vLLM or llama-server<br/>the producer's model engine,<br/>on the same computer as ct-agent"]
  admin(["Administrator<br/>terminal with SSH"])

  producer -->|"in the browser: enrolls a box<br/>invite, owner key for a taken name"| pages
  consumer -->|"in the browser: gets a key,<br/>reads the dashboard, chats"| pages
  producer -->|"HTTPS, TCP 443<br/>curl GET /install.sh from the terminal<br/>no auth"| caddy
  producer -->|"pipes install.sh into sh<br/>with the enrollment code"| installsh
  installsh -->|"HTTPS, TCP 443<br/>GET /dl/ct-agent-{os}-{arch}<br/>no auth; checks the SHA-256 it carries"| caddy
  installsh -->|"installs, then runs enroll and run"| agent
  agent ==>|"WebSocket over TLS, TCP 443<br/>/agent/connect, Bearer box token<br/>dialled out, frames both ways"| caddy
  agent -->|"HTTPS, TCP 443<br/>enroll: redeem, token polls; status<br/>enrollment code, saved box token,<br/>redeem secret"| caddy
  agent -.->|"enroll, run and status read it;<br/>enroll writes it"| cfg
  agent -->|"HTTP on loopback<br/>127.0.0.1 on :11434, :1234, :8000 or :8080<br/>no auth unless a supervisor passes an engine key"| engine
  pages -->|"HTTPS, TCP 443<br/>page loads: /, /dashboard, /messenger,<br/>their files and /_/{file}; no auth"| caddy
  pages -->|"HTTPS, TCP 443<br/>apex /api/*; box /_/status, /_/site,<br/>/v1/chat/completions<br/>Bearer consumer key on /v1"| caddy
  apiclient -->|"HTTPS, TCP 443<br/>*.communitytokens.org/v1<br/>Bearer consumer key"| caddy
  caddy -->|"HTTP, reverse_proxy, flush_interval -1<br/>apex and box hosts; www gets<br/>Caddy's own 301 to the apex"| pub
  caddy -->|"HTTP GET /internal/tls-ask?domain=<br/>before a box certificate"| intl
  caddy -->|"ACME over HTTPS<br/>no account email"| le
  pub -.->|"SQL through modernc.org/sqlite<br/>WAL, one connection"| db
  intl -.->|"looks up the box name"| db
  pub -.->|"reads files through os.OpenRoot"| dl
  admin -->|"SSH, TCP 22<br/>runs ct-gateway admin as user ct"| db

  classDef ext fill:#f6ead7,stroke:#8a6d3b,color:#1c1814
  classDef store fill:#e4eef6,stroke:#3b6a8a,color:#1c1814
  classDef person fill:#ececec,stroke:#555555,color:#1c1814
  class engine,le ext
  class db,dl,cfg store
  class producer,consumer,apiclient,admin person
```

How to read it:

- Grey rounded shapes are people. Tan boxes are systems outside Community Tokens. Blue cylinders hold data.
- An arrow points from the side that starts the conversation. The label on each network arrow gives the protocol, the port, and what the caller presents to prove who it is. The two arrows into the web pages are a person typing and clicking in a browser; the browser's requests for the pages, and the pages' own requests, are the two arrows from the web pages to Caddy.
- The thick arrow is the agent's WebSocket. The agent opens it and keeps it open; requests for the box travel down it and answers travel back up.
- Dotted arrows are file reads and writes on one computer, with no network in between.
- The outer boundary is the Community Tokens system. Inside it, `install.sh`, ct-agent and its configuration run on each producer's computer, the web pages run in each visitor's browser, and the rest runs on one EC2 host in AWS ca-central-1. The innermost boundary is the one gateway process with its two listeners. The engine runs on the producer's computer beside ct-agent, and the producer installs and runs it, so it sits outside the system.

## Containers

Each table gives the container's technology, what it is responsible for, what it listens on, what it talks to, and the data it holds. The last column names the code each fact comes from.

### Caddy

| | What | Source |
|---|---|---|
| Technology | Caddy 2.11.9 for linux/arm64, installed from a release pinned by SHA-256 and SHA-512, run by systemd as user `caddy` | `deploy/remote.sh:41-46`, `deploy/caddy.service:11-15` |
| Responsibility | Holds the TLS certificates and terminates HTTPS for `communitytokens.org` and every box host; forwards each request for the apex or a box host to the gateway; answers `www.communitytokens.org` itself with a 301 to the apex, so that host never reaches the gateway; deletes secret headers and the `code` query parameter from its own log lines, and keeps no access log | `deploy/Caddyfile:21-57` |
| Listens on | TCP 443 and TCP 80 on the host's addresses, the one privilege its unit keeps; HTTP/1.1 and HTTP/2, with HTTP/3 off because UDP 443 is closed; its admin API on the socket `/run/caddy/admin.sock` | `deploy/caddy.service:27-29`, `deploy/Caddyfile:5`, `deploy/Caddyfile:16-19`, `deploy/aws/create-infra.sh:218-219` |
| Talks to | The gateway's public listener `127.0.0.1:8080`, for the apex and every other `https://` host, with `flush_interval -1` so a streamed answer passes through as it arrives. The gateway's internal listener, `http://127.0.0.1:8081/internal/tls-ask`, before it gets a certificate for a box host. Let's Encrypt over ACME, with no account email | `deploy/Caddyfile:7-14`, `deploy/Caddyfile:38-42`, `deploy/Caddyfile:49-57` |
| Data it holds | Certificates and ACME account keys in `/var/lib/caddy`, mode 0700 | `deploy/caddy.service:2-3`, `deploy/caddy.service:22-23` |

### ct-gateway

| | What | Source |
|---|---|---|
| Technology | One Go program, `ct-gateway serve`, built for linux/arm64 with Go 1.27 and run by systemd as user `ct` from `/opt/ct/ct-gateway` | `cmd/ct-gateway/main.go:135-168`, `scripts/build.sh:56`, `go.mod:3-5`, `deploy/ct-gateway.service:12-15` |
| Responsibility | Decides by host name. The apex `communitytokens.org` gets the site: enrollment, keys, cards, the ledger, stats, activity, downloads, the read-only MCP endpoint at `/mcp`, the messenger at `/messenger` and the agent WebSocket at `/agent/connect`. Any other host is a box. There `GET /` and the messenger's files under `/_/` get its messenger page, and `/_/status` and `/_/site` answer JSON: the box's status and the site's settings. Every other request goes to the box API, which takes `GET /v1/models`, `POST` of `/v1/chat/completions`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` and `/v1/videos`, and `GET` of a video job's status and content paths, and answers 404 to the rest, apart from a CORS preflight, before it reads a key. `GET /v1/models` checks the key and lists the shared models from the box's latest card; it reaches no agent, counts toward no limit and writes no ledger row. A `POST` to one of the five relayed routes checks the key and the limits, shapes the request, relays it to the box's agent and writes the ledger row | `internal/gateway/api.go:168-203`, `internal/gateway/api.go:119-164`, `internal/gateway/messenger.go:28-75`, `internal/gateway/proxy.go:238-460` |
| Listens on | Public listener `127.0.0.1:8080`, for everything Caddy forwards. Internal listener `127.0.0.1:8081`, with one route, `GET /internal/tls-ask`; the public listener answers 404 for any `/internal/` path. A request's headers must arrive within 10 s and an idle connection closes after 120 s; responses carry no write deadline, because a relayed answer streams for up to 10 minutes. systemd allows the process to bind TCP 8080 and 8081 and to connect to localhost, and denies every other bind and address | `cmd/ct-gateway/main.go:87-88`, `cmd/ct-gateway/main.go:155-170`, `cmd/ct-gateway/main.go:209-212`, `internal/gateway/api.go:163`, `internal/gateway/api.go:205-211`, `cmd/ct-gateway/main.go:171`, `deploy/ct-gateway.service:57-63` |
| Talks to | Caddy, which sends it each request for the apex or a box host. The SQLite file, read on each request for keys, box rows, settings and enrollments, so an admin change applies at once. The download folder. Each agent, as JSON frames over the WebSocket that agent opened | `internal/gateway/proxy.go:284`, `internal/gateway/admin.go:64-67`, `internal/gateway/api.go:1159-1163`, `internal/gateway/hub.go:417-499`, `internal/proto/frame.go:18-30` |
| Data it holds | In memory, gone on restart: each box's agent connection, latest card, calls running (2 slots a box) and calls waiting (20 at most, for 90 s at most, a pool call's queues taken together); each key's chat calls in the last minute and the last 24 hours (120 and 2000 by default); 2-second caches of `/api/stats` and of card totals, and the answer cap and the limit for calls that think as last read from the settings (read again at most every 2 seconds); each box, model and kind of work's performance score with the ledger sums behind it, and the calls of the last 7 days (new ledger rows are read every 15 seconds in the background, `internal/gateway/performance.go`), and during a test of the pool's order the test's plan (`internal/gateway/pool_trial.go`); the statuses box owners share of themselves, each forgotten 3 minutes after its last renewal (`internal/gateway/presence.go`). In the binary: the web pages, embedded at build time | `internal/gateway/hub.go:85-90`, `internal/gateway/hub.go:108`, `internal/gateway/proxy.go:74-121`, `internal/gateway/ratewindow.go:11-16`, `internal/gateway/api.go:45-46`, `web/web.go` (`files`), `web/messenger.go:16-17` |

The parts inside the gateway (hub, proxy, enrollment, site handlers) are on [3-components-gateway.md](3-components-gateway.md).

The hub answers a second host, `vancouver.communitytokens.org` (`serve --alias`). A page load there gets a 307 to the same path on `communitytokens.org`. The API, `/v1/`, `/mcp`, `/install.sh`, `/dl/` and the agents' connections answer on it directly (`internal/gateway/alias.go`, `deploy/ct-gateway.service:17`).

### Heartbeat to the hub (ct-beacon)

This container runs on a gateway other than the hub, so it runs nowhere until the first of those is made.

| | What | Source |
|---|---|---|
| Technology | The gateway's own binary, as `ct-gateway beacon run`, in the systemd unit `ct-beacon.service`, user `ct` | `deploy/ct-beacon.service:15-19` |
| Responsibility | Reads the gateway's own counts and sends them to the hub, signed with an Ed25519 key, once a minute by default. The unit starts once the gateway is enrolled at the hub, and a deploy or a rollback restarts it | `internal/gateway/beacon.go`, `deploy/remote.sh:357-393` |
| Listens on | No port: the unit denies every bind | `deploy/ct-beacon.service` |
| Talks to | `GET /api/constellation` on `127.0.0.1:8080`, and `POST /api/constellation/heartbeat` at `https://gateway.communitytokens.org`, with a bearer token. The unit denies private, link-local and cloud metadata addresses | `internal/gateway/beacon.go`, `deploy/ct-beacon.service` |
| Data it holds | `/var/lib/ct-beacon/constellation-beacon.json`, mode 0600: its signing key and its `ctg_` token. A heartbeat holds counts, model names and the gateway's declared name, place and address, with no prompt, answer or key. The database folder is hidden from the unit | `internal/gateway/beacon.go`, `deploy/ct-beacon.service` |

### SQLite database

| | What | Source |
|---|---|---|
| Technology | SQLite through `modernc.org/sqlite`, a pure Go driver; WAL journal; a 5 s wait when the file is busy; one open connection per process, so the gateway's writes run one at a time | `internal/store/store.go:14`, `internal/store/store.go:163-170` |
| Responsibility | The lasting record: producer invites, enrollments, boxes, agent connection periods, keys, the usage ledger, settings and the activity journal | `internal/store/store.go:19-119`, `internal/store/store.go:1361-1376` |
| Listens on | A file, `/var/lib/ct/ct.db`, with no network port; each process that uses it opens the file directly | `deploy/ct-gateway.service:15`, `cmd/ct-gateway/main.go:26` |
| Talks to | Opened by the serving gateway, and by `ct-gateway admin`, a second process on the same file, when the administrator runs `deploy/admin.sh` over SSH. Before each deploy or rollback, the deploy job copies it with SQLite's online backup into `/var/lib/ct/backups`. Each night `ct-backup.service` copies it the same way and sends the copy to S3, once a bucket is set up (ADR 0061) | `internal/store/store.go:155-158`, `deploy/admin.sh:47-56`, `deploy/remote.sh:378-389` |
| Data it holds | Thirty-eight tables: `invites`, `owner_invites`, `enrollments`, `boxes`, `connections`, `keys`, `usage`, `usage_totals`, `relay_failures`, `settings`, `events`, `badge_awards`, `hero_days`, `vouches`, `showcases`, `showcase_entries`, `showcase_looks`, `showcase_features`, `showcase_premieres`, `showcase_undo`, `showcase_undo_rows`, `showcase_alerts`, `desk_log`, `desk_passkeys`, `desk_sessions`, `desk_codes`, `browser_tabs`, `mcp_counts`, `exec_nodes`, `plugins`, `plugin_nodes`, `tool_calls`, `tool_refusals`, `nsfc_refusals`, `key_rate_limits`, `video_jobs`, `gateway_invites` and `constellation_gateways`. Keys, box tokens, invites, enrollment codes, browser and redeem secrets, confirmation codes, and the codes and sessions of the steward's desk are stored as SHA-256 hashes. Private fields: the address a key was requested from (blanked once the key is an hour old), the key's note, the producer's machine card with its hostname and engine address, and the network address a showcase entry came from (kept while it waits and for 30 minutes after the answer, ADR 0078 and ADR 0090). The ledger holds counts and timings and keeps no prompt or answer text | `internal/store/store.go:19-119`, `internal/store/store.go:880-882`, `internal/gateway/hub.go:131-135`, `internal/gateway/proxy.go:464-484` |

### Web pages

| | What | Source |
|---|---|---|
| Technology | HTML, CSS and plain JavaScript, embedded in the gateway binary with `go:embed`. Three pages: the landing page (`web/index.html`, `web/invite-link.js`, `web/app.js`, `web/home.js`, `web/home-heroes.js`), the dashboard (`web/dashboard.html`, `web/dashboard.js`, `web/dashboard.css`; ADR 0084) and the messenger (`web/chat/messenger.html`, `web/chat/messenger.js`). The landing page and the dashboard both load `web/common.js` and take their shared helpers from it, among them `call`, `poller` and the words for an activity event. Both draw the network with `web/network-map.js` and `web/network-map.css`, and on the landing page its computers have faces. The landing page has the showcase's look, from `web/showcase.css` and a sheet of its own, `web/home.css`, and the gateway fills it with the same boxes (ADR 0079). Its heroes have a sheet of their own, `web/home-heroes.css`, and the figures in `web/img/figures/`, which `CT.figure` in `web/common.js` picks for a card (ADR 0083). The showcase (`web/showcase.html`, `web/entry.html`, `web/entries.json`) is filled by the server, has style sheets of its own (`web/showcase.css`, `web/entry.css`) and shows its games without a script (ADR 0077). Its form for makers (`web/showcase-add.html`, `web/showcase-add.css`, `web/showcase-add.js`) needs one (ADR 0078), and speaks to each maker in the words of their category, from `web/kinds.go` (ADR 0088). Beside it stands help from the community team (`web/showcase-help.css`, `web/showcase-help.js`). The reception desk at `/sysop` (`web/sysop.html`, `web/sysop.css`, `web/sysop.js`) stands in the frame (ADR 0082). It and the help write a message with `web/letter.js`, which leaves in the visitor's own mail program, so the gateway sees none of it (ADR 0089). The questions that everybody asks stand at `/faq` (`web/faq.go`, `web/faq.html`, `web/faq.css`, `web/faq.js`), each with a picture from `web/img/faq/`, which `docs/art/faq/` draws. All answers are in the page, its search runs in the browser, and the limits of a key come from `/api/site` (ADR 0095). BBS.EXE at `/bbs` is the site as an old-style text menu (`web/bbs.go`, `web/bbs.html`, `web/bbs.css`, `web/bbs.js`): seven links from one table, which `/bbs.txt` writes for a terminal too (ADR 0105) | `web/web.go` (`files`), `web/home_page.go`, `web/sysop.go`, `web/messenger.go:16`, `web/index.html`, `web/dashboard.go`, `web/dashboard.html`, `web/dashboard.js` |
| Responsibility | Landing page: the live map of this gateway's boxes with three figures (ADR 0071), and what the boxes did in the last hour beside it (ADR 0075); the shelf of our games and apps and of what makers sent; the hero of the day and a window for each computer (ADR 0083); a producer enrolls a box and a consumer gets a key, one step at a time (ADR 0079). Dashboard: cards, figures, recent activity and the ledger, with Try it on each card. Messenger: a chat with one box | `web/index.html`, `web/dashboard.html`, `web/chat/messenger.js:68` |
| Listens on | They run in the visitor's browser. The gateway serves them through Caddy from the files in its binary: `/` and `/dashboard` and `/messenger` on the apex, `/` on each box host, and the messenger's own files under `/_/` | `internal/gateway/api.go:154-164`, `internal/gateway/messenger.go:29-34`, `web/web.go` (`Handler`), `web/messenger.go:28-31` |
| Talks to | Same origin: the apex `/api/*`, which the pages poll every 2 to 10 seconds: the landing page reads `/api/boxes`, `/api/stats` and `/api/activity` together every 10 seconds while its tab is visible, the newest 200 events first and then those after `next_after` (`web/app.js`, ADR 0071, ADR 0075), and `/api/heroes` once a minute (`web/home-heroes.js`, ADR 0083). BBS.EXE reads `/api/boxes` and `/api/heroes` once, and `/api/stats` through the frame (`web/bbs.js`). The pages of the heroes read `/api/boxes` and `/api/heroes` once, and the page of one computer reads its card, the leaderboard, the badges, its vouches and `/api/showcase` with them, then its card again every 5 seconds (`web/hero.js`) (the messenger counts a read that has not finished in 5 seconds as failed, so a dead connection shows in its status bar within seconds), and on a box host its own `/_/status`, `/_/site` and `/v1/chat/completions`. Across origins: the dashboard's Try it and the apex messenger call `https://<box>.communitytokens.org/v1/chat/completions` with the consumer's key; the box API allows the origin `https://communitytokens.org`, and the apex page policy allows `connect-src https://*.communitytokens.org`. The dashboard's map reads an opted-in peer's `GET /api/boxes` from the peer while the map shows it, with no key or cookie (`web/network-map.js`, ADR 0060) | `web/common.js` (`call`, `poller`), `web/dashboard.js` (`tryIt`), `web/chat/messenger.js:72-74`, `web/chat/messenger.js:722-728`, `web/chat/messenger.js:5135-5141`, `internal/gateway/proxy.go:242-244`, `internal/gateway/api.go:303-305` |
| Data it holds | Permanent developer keys, owner keys, and enrollment secrets live in script variables and go when the page reloads or closes, except that the browser's history keeps the address of a keyed Dashboard or Messenger link and of an owner's invite link. On `/messenger`, a 24-hour browser session key may be saved in `localStorage` under `ct.messenger.session.v1` when the visitor leaves Remember checked (ADR 0041), with automatic expiry cleanup, 401 clearing, and a one-tap Forget session button. Every page loads `web/presence.js`. Once a box's owner goes online, it keeps a pass for 90 days after the last visit under `ct.presence.v1`, which sets that status and opens nothing else, and the time of the last input under `ct.presence.input.v1`; while the owner is offline, and until a fresh pass comes after that, it stands under `ct.presence.kept.v1`, and Sign out removes all of them (ADR 0070, ADR 0104). `web/frame.js` keeps whether motion is paused, a 1 or nothing, under `ct.showcase.paused.v1` (ADR 0082). Every other script of the pages uses zero `localStorage`, and every page uses zero `sessionStorage`, `indexedDB` or cookies, enforced by `TestPageKeepsToCSP`, `TestChatKeepsToCSP`, `TestPresenceStorage` and `TestShowcaseRemembersPause` | `web/web_test.go:126-162`, `web/messenger_test.go:122-210`, `web/presence_test.go` |

The landing page, the showcase, the dashboard, the badges, the leaderboard, the heroes, BrowserNode.exe, Support, the questions, Security, the reception desk, BBS.EXE and the messenger stand in one frame (ADR 0082): `web/frame.go` and `web/frame.html` write their head, Start menu, street and taskbar, `web/frame.css` draws them, and `web/frame.js` has what they do. On a box's own address the messenger takes the same files from `/_/`, and its links lead to the site (`web/messenger.go`).

### Agent download

| | What | Source |
|---|---|---|
| Technology | A folder in the current release, `/opt/ct/dl`, where `/opt/ct` links to the live folder under `/opt/ct-releases` | `deploy/ct-gateway.service:15`, `deploy/remote.sh:52-54`, `deploy/remote.sh:502-504` |
| Responsibility | Gives a producer's computer the installer and the agent binary that the page's install command asks for | `internal/gateway/enroll.go:293-295`, `deploy/install.sh:1-27` |
| Listens on | Served through the gateway's public listener at `GET /install.sh` and `GET /dl/{file}`. A name must match `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`, and `os.OpenRoot` refuses any path that resolves outside the folder, symlinks included | `internal/gateway/api.go:162-163`, `internal/gateway/api.go:1146-1188` |
| Talks to | Read by the gateway; fetched by `curl` in the producer's terminal and then by `install.sh` | `deploy/install.sh:105`, `:151-154` |
| Data it holds | `install.sh`, stamped with the version, commit and agent checksums of its build (ADR 0046), `SHA256SUMS`, the licence texts `LICENSE` and `THIRD_PARTY_NOTICES` (ADR 0067), six agent builds (`ct-agent-darwin-arm64`, `ct-agent-darwin-amd64`, `ct-agent-linux-arm64`, `ct-agent-linux-amd64`, `ct-agent-windows-amd64.exe`, `ct-agent-windows-arm64.exe`) and four Execution Node builds (`ct-exec-darwin-arm64`, `ct-exec-darwin-amd64`, `ct-exec-linux-arm64`, `ct-exec-linux-amd64`) | `deploy/remote.sh:65-67`, `scripts/build.sh:58-66` |

### ct-agent

| | What | Source |
|---|---|---|
| Technology | One Go binary per platform (macOS, Linux and Windows, arm64 and amd64), installed by `install.sh` as `~/.communitytokens/bin/ct-agent` on macOS and Linux, and by hand on Windows, and run as the producer's own user, with no administrator rights | `scripts/build.sh:58-66`, `deploy/install.sh:16-18`, `deploy/install.sh:143`, `deploy/install.sh:168-202` |
| Responsibility | Enrolls the computer once (`ct-agent enroll CODE`), then serves the box (`ct-agent run`): keeps one WebSocket open to the gateway, takes each request frame, calls the engine on the same computer, and streams the answer back as frames. It relays `GET /v1/models`, `POST` of `/v1/chat/completions`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` and `/v1/videos`, and `GET` of a video job's status and content paths, only for the kinds its producer allows (`allow_endpoints`), and answers 404 to anything else; the gateway sends it the relayed calls and answers the model list itself from the card | `cmd/ct-agent/main.go:31-43`, `internal/agent/agent.go:1001-1037`, `internal/agent/agent.go:1700-1721`, `internal/gateway/proxy.go:256-262`, `internal/gateway/proxy.go:364-370` |
| Listens on | Opens no listening socket: we haven't found `net.Listen`, `ListenAndServe` or `http.Serve` in its non-test code, and every connection it makes starts on the producer's computer | `internal/agent/agent.go:1328`, `internal/agent/agent.go:283-295` |
| Talks to | The gateway: one WebSocket to `wss://communitytokens.org/agent/connect` with `Authorization: Bearer <box token>`, 15 s to connect, a ping every 15 s, closed after 45 s of silence, and a reconnect after 1 s that doubles up to 30 s; HTTPS calls to `/api/enroll/redeem` and `/api/enroll/token` during enroll and `/api/boxes/{name}` for `ct-agent status`, 30 s each, redirects refused. The engine, over plain HTTP to a loopback address, through two clients. Detection at `enroll`, `run` and `status` reads `/api/version`, `/api/tags`, `/api/ps` and `/api/show` on Ollama, or `/v1/models` on LM Studio, vLLM and llama-server (`/version` on vLLM, `/props` on llama-server), through Go's default HTTP client, which has no loopback-only dialler and follows redirects; it starts from `127.0.0.1:11434`, `127.0.0.1:1234`, `127.0.0.1:8000` and `127.0.0.1:8080`, or from a configured address checked first as `http://` to a loopback IP. Relayed calls, the thinking check and the native chat check go through a client whose dialler refuses any address off the computer, with no proxy and no redirects | `internal/agent/agent.go:53`, `internal/agent/agent.go:61-73`, `internal/agent/agent.go:182-184`, `internal/agent/agent.go:194-202`, `internal/agent/agent.go:1225-1234`, `internal/agent/agent.go:1318-1330`, `internal/agent/agent.go:1390-1410`, `internal/engine/engine.go:22-25`, `internal/engine/engine.go:183-200`, `internal/agent/agent.go:566-572`, `internal/agent/agent.go:945-947`, `internal/agent/agent.go:945`, `internal/agent/agent.go:571`, `internal/agent/agent.go:283-295`, `internal/agent/agent.go:69`, `internal/agent/agent.go:214` |
| Data it holds | `~/.communitytokens/config.json`, mode 0600 in a 0700 folder: the server, the box name, the box token (empty after `enroll --no-save-token`), the shared model names, the engine address and the producer's controls `allow_tools`, `allow_endpoints` and `vouched_only`. A run lock, `config.json.lock`, which holds the run's process id, box and gateway. An update lock, `config.json.update.lock`, which holds no data and serializes commands that save the configuration. In memory, the card it sends in `hello`: hostname, hardware, engine and models. Its log shows model names, statuses, token counts and timings, and no prompt or answer text | `internal/agent/agent.go:79-90`, `internal/agent/agent.go:92-99`, `internal/agent/agent.go:118-126`, `internal/agent/agent.go:1023`, `internal/agent/agent.go:1169`, `internal/agent/agent.go:1965`, `internal/agent/ollama_native.go:894`, `internal/agent/lock_unix.go` (`lockUpdate`) |

The parts inside the agent are on [3-components-agent.md](3-components-agent.md).

### ct-exec

| | What | Source |
|---|---|---|
| Technology | One Go binary per platform (macOS and Linux, arm64 and amd64), downloaded from `/dl/` and checked against `SHA256SUMS` by the operator, and run as a user of its own; on Linux, under `deploy/ct-exec.service` with the binary in a root-owned `/opt/ct-exec` | `scripts/build.sh`, `docs/exec-node.md`, `deploy/ct-exec.service` |
| Responsibility | The Execution Node. It enrols once (`ct-exec enroll`), then serves plugin calls (`ct-exec run`): keeps one WebSocket open to the gateway, checks each call's signed receipt, runs the plugin in the WebAssembly sandbox and sends back the text. It stops with exit status 78 on a fatal error: a changed gateway key, an unknown node token or a configuration it cannot read | `cmd/ct-exec/main.go`, `internal/execnode/node.go` (`Run`, `admit`, `checkReceipt`) |
| Listens on | Opens no listening socket: every connection it makes starts on the node's computer | `internal/execnode/node.go` (`session`) |
| Talks to | The gateway: one WebSocket to `wss://communitytokens.org/exec/connect` with `Authorization: Bearer <node token>`, 15 s to connect, closed after 45 s with no frame, and a reconnect after 1 s that doubles up to 60 s; a 401 stops the node and a 403 retries. The hosts a plugin's manifest names, over HTTPS through the checked fetch, which refuses private, loopback and link-local addresses | `internal/execnode/node.go` (`session`, `watch`, `backoff`), `internal/fetch/fetch.go`, `internal/gateway/nodehub.go` (`ServeNode`) |
| Data it holds | In the node directory (`~/.communitytokens/exec`, or `/var/lib/ct-exec` under the unit): `config.json` (server, node token, pinned gateway key, enabled plugins, `max_calls`) and `secrets.json` (operator secrets), both mode 0600; `plugins/<name>.wasm` and `<name>.json`; and `receipts.jsonl`, one signed receipt per call with no argument text, which grows until the operator rotates it | `internal/execnode/config.go`, `internal/execnode/node.go` (`keepReceipt`), `docs/exec-node.md` |

The node's design is ADR 0023 and ADR 0024; its concepts and packages are on [9-tools-domain-model.md](9-tools-domain-model.md).

### Ollama, LM Studio, vLLM or llama.cpp's llama-server

| | What | Source |
|---|---|---|
| Technology | The producer's own model server, installed and run by the producer; the release holds the gateway, the six agent builds and `install.sh`. The agent looks for Ollama at `http://127.0.0.1:11434`, LM Studio at `http://127.0.0.1:1234`, vLLM at `http://127.0.0.1:8000` and llama.cpp's llama-server at `http://127.0.0.1:8080` together; when more than one answers, the producer chooses, and with no terminal the engine that has a model loaded wins | `scripts/build.sh:56-62`, `internal/engine/engine.go:22-25` |
| Responsibility | Runs the model and writes the answer, with the token counts the ledger records | `internal/gateway/proxy.go:464-484` |
| Listens on | A loopback address on the producer's computer; the agent accepts an engine address only as `http://` to a loopback IP | `internal/agent/agent.go:267-279` |
| Talks to | Answers the agent: detection (`/api/version`, `/api/tags`, `/api/ps` and `/api/show` on Ollama, `/v1/models` on LM Studio, vLLM and llama-server, with `/version` on vLLM, `/props` on llama-server, and `/api/v1/models` for the context on LM Studio and on a server without a name), the model list (`/v1/models`, and `/api/tags` for a rescan on Ollama), the thinking switch of each shared model (`POST /apply-template` on llama-server, `POST /tokenize` on vLLM, `GET /api/v1/models` on LM Studio, and `POST /v1/tokenize` then `GET /api/v1/models` on a server without a name; `internal/agent/thinkswitch.go`), and chat (`/v1/chat/completions`, or Ollama's own `/api/chat` for a thinking model whose request that chat can carry whole, where the agent turns thinking off) | `internal/engine/engine.go:188-292`, `internal/engine/engine.go:390-478`, `internal/agent/agent.go:395`, `internal/agent/agent.go:1865`, `internal/agent/ollama_native.go:880` |
| Data it holds | The models the producer has pulled; the agent shares the ones named in its configuration, and leaves out those that Ollama passes on to another computer (ADR 0103) | `internal/agent/agent.go:722-726`, `internal/agent/agent.go:787` |

### People and outside services

| Who or what | What they use | How they connect | Source |
|---|---|---|---|
| Producer | The landing page to enroll, a terminal for the install command, and the page again to type the confirmation code the agent prints | HTTPS, TCP 443 | `web/index.html` (`#share-your-computer`), `internal/agent/agent.go:779-781` |
| Consumer | The landing page for a key, then the dashboard and messenger in a browser, or an API client such as `curl` or the OpenAI Python library, the two examples the landing page shows | HTTPS, TCP 443 | `web/index.html` (`#get-an-api-key`), `web/app.js` (`renderExamples`) |
| Administrator | `deploy/admin.sh`, which runs `ct-gateway admin` for Community Tokens: invites, the key limit, the answer cap, the limit for calls that think, disabling a key or a box, and deciding on what waits for the showcase. The same decisions are open on the steward's desk, `https://steward.communitytokens.org`, behind a passkey (ADR 0090) | SSH, TCP 22, from the one address the security group allows | `internal/gateway/admin.go:22-34`, `deploy/aws/create-infra.sh:220` |
| Let's Encrypt | Issues Caddy's certificates | ACME over HTTPS, from Caddy | `deploy/Caddyfile:7-8` |

## Each arrow, with its source

The numbers follow the order of the arrows in the picture's source.

| # | From | To | Protocol and port | What the caller presents | Source |
|---|---|---|---|---|---|
| 1 | Producer | Web pages | Typing and clicking in a browser on the landing page; the page's own requests are arrows 11 and 12 | The invite on the start form, and the box's owner key when the name is already taken; then the confirmation code the agent prints | `web/app.js` (`start`, `confirm-form`), `internal/gateway/enroll.go:215-296` |
| 2 | Consumer | Web pages | Typing and clicking in a browser on the landing page, the dashboard and the messenger; the pages' own requests are arrows 11 and 12 | The consumer key, held in page memory for Try it and chat, or remembered for up to 24 hours in Messenger `localStorage` for browser session keys (ADR 0041) | `web/dashboard.js` (`takeKey`), `web/chat/messenger.js:24-36`, `web/chat/messenger.js:250-310` |
| 3 | Producer | Caddy | HTTPS, TCP 443: the `curl -fsSL https://communitytokens.org/install.sh` at the start of the pasted command, run in the producer's terminal before `install.sh` is on the computer; the gateway answers from the download folder | An open download | `internal/gateway/enroll.go:369-370`, `internal/gateway/api.go:162`, `internal/gateway/api.go:1159-1163` |
| 4 | Producer | install.sh | The same command, `curl -fsSL https://communitytokens.org/install.sh \| sh -s -- CODE`, pipes the script into `sh` | The enrollment code, as the script's argument | `internal/gateway/enroll.go:293-294`, `deploy/install.sh:88-100` |
| 5 | install.sh | Caddy | HTTPS, TCP 443, TLS 1.2 or later: `GET /dl/ct-agent-<os>-<arch>`. A release's `install.sh` fetches the same file from its GitHub release instead | An open download; `install.sh` checks the binary against the SHA-256 the build stamped into it before it runs it, and reads no `SHA256SUMS` (ADR 0046) | `deploy/install.sh:102-113`, `deploy/install.sh:133-166` |
| 6 | install.sh | ct-agent | Runs `ct-agent enroll CODE --server <server>`, then `exec ct-agent run` | | `deploy/install.sh:210-212` |
| 7 | ct-agent | Caddy | WebSocket over TLS, TCP 443, `GET wss://communitytokens.org/agent/connect`; dialled out and kept open, with frames both ways | `Authorization: Bearer <box token>` | `internal/agent/agent.go:1322-1330`, `internal/gateway/api.go:164`, `internal/gateway/hub.go:472-495` |
| 8 | ct-agent | Caddy | HTTPS, TCP 443: `POST /api/enroll/redeem`, then `GET /api/enroll/token` every 2 s until Confirm; `GET /api/boxes/{name}` for `ct-agent status` | The enrollment code in the redeem body, with the saved box token as `box_token` when `config.json` holds one for the same server: for a name already taken, that token proves this computer serves the box. Then the `X-Enroll-Code` and `X-Redeem-Secret` headers on each token poll. The status call sends none | `internal/agent/agent.go:670-672`, `internal/agent/agent.go:877-914`, `internal/agent/agent.go:962-974`, `internal/gateway/enroll.go:323-363` |
| 9 | ct-agent | config.json | File reads and writes on the computer. `enroll` reads it for a saved box token and writes it once after Confirm; `run` reads it at the start, and again, up to three times, each time the gateway refuses the box token; `status` reads it | File mode 0600 | `internal/agent/agent.go:102-126`, `internal/agent/agent.go:762`, `internal/agent/agent.go:787-790`, `internal/agent/agent.go:1006`, `internal/agent/agent.go:921`, `internal/agent/agent.go:1267-1277` |
| 10 | ct-agent | Ollama, LM Studio, vLLM or llama.cpp's llama-server | HTTP on loopback, `127.0.0.1:11434`, `127.0.0.1:1234`, `127.0.0.1:8000` or `127.0.0.1:8080` | The engine asks for no credential unless a supervisor passes an engine key with `--engine-key-fd`; then every request to the engine carries it as a bearer token. Relayed calls, the thinking check and the native chat check go through a client whose dialler refuses any address that is not loopback, with no proxy and no redirects. Detection at `enroll`, `run` and `status` (`/api/version`, `/api/tags`, `/api/ps`, `/api/show`, or `/v1/models` on the other three (and `/version` or `/props`)) goes through Go's default HTTP client, which has no such dialler and follows redirects; it starts from a loopback address | `internal/agent/agent.go:283-295`, `internal/agent/agent.go:330-343`, `internal/engine/engine.go:194`, `internal/engine/engine.go:22-25`, `internal/engine/engine.go:183-200`, `internal/agent/agent.go:566-572`, `internal/agent/agent.go:945-947`, `internal/agent/agent.go:945`, `internal/agent/agent.go:571` |
| 11 | Web pages | Caddy | HTTPS, TCP 443: the browser loads the pages. On the apex, `GET /`, `/dashboard`, each page file at its own path, `/messenger` and `/_/<file>`; on a box host, `GET /` and `/_/<file>`. The gateway serves them from the files in its binary | An open read, with no credential | `internal/gateway/api.go:154-164`, `internal/gateway/api.go:168-190`, `internal/gateway/messenger.go:27-34`, `web/web.go` (`Handler`), `web/messenger.go:28-75`, `deploy/Caddyfile:38-57` |
| 12 | Web pages | Caddy | HTTPS, TCP 443: the apex `/api/*`; on a box host, the messenger's same-origin `/_/status`, `/_/site` and `/v1/chat/completions`; `https://<box>.communitytokens.org/v1/chat/completions` from Try it and the apex messenger | Reads carry no credential, `/_/status` and `/_/site` included. During enrollment: the invite in the start body, with the owner key as `owner_key` for a name already taken; then `X-Enroll-Code` and `X-Browser-Secret` on each status poll, and `X-Browser-Secret` with the code and the confirmation code at Confirm. `Authorization: Bearer ctk_your_key` on the box API | `web/common.js` (`call`, `poller`), `web/app.js` (`start`, `pollStatus`, `confirm-form`), `web/dashboard.js` (`tryIt`), `web/chat/messenger.js:753`, `web/chat/messenger.js:1537-1540`, `web/chat/messenger.js:5468`, `internal/gateway/messenger.go:59-72`, `internal/gateway/enroll.go:221`, `internal/gateway/enroll.go:262-272` |
| 13 | API client | Caddy | HTTPS, TCP 443: `https://<box>.communitytokens.org/v1`, with `POST /chat/completions`, `/images/generations`, `/audio/speech`, `/audio/transcriptions` and `/videos`, `GET` of a video job, and `GET /models` | `Authorization: Bearer ctk_your_key` | `internal/gateway/proxy.go:256-262`, `web/app.js` (`renderExamples`) |
| 14 | Caddy | Public listener | HTTP to `127.0.0.1:8080`, `reverse_proxy` with `flush_interval -1`, for the apex and every box host. Caddy answers `www.communitytokens.org` itself with a 301 to the apex | Caddy appends the client's address to `X-Forwarded-For`; the gateway reads the last entry when the request comes from loopback | `deploy/Caddyfile:38-57`, `internal/gateway/api.go:361-378` |
| 15 | Caddy | Internal listener | HTTP to `127.0.0.1:8081`, `GET /internal/tls-ask?domain=<name>`, before a certificate for a box host | The call stays on loopback; the gateway answers 200 for the apex, `www` and enrolled boxes, and 404 for any other name | `deploy/Caddyfile:10-14`, `internal/gateway/api.go:332-358` |
| 16 | Caddy | Let's Encrypt | ACME over HTTPS | An ACME account key, with no account email | `deploy/Caddyfile:7-8`, `deploy/caddy.service:2-3` |
| 17 | Public listener | SQLite database | SQL inside the process, through `modernc.org/sqlite` | File permissions: `/var/lib/ct` belongs to `ct` with mode 0700 | `internal/store/store.go:14`, `internal/store/store.go:163-179`, `deploy/remote.sh:328` |
| 18 | Internal listener | SQLite database | A lookup of the asked box name, inside the process | | `internal/gateway/api.go:340-353` |
| 19 | Public listener | Agent download | File read through `os.OpenRoot`, on each request | The name pattern check | `internal/gateway/api.go:1146-1188` |
| 20 | Administrator | SQLite database | SSH, TCP 22, then `sudo -u ct /opt/ct/ct-gateway admin` | An SSH key, with the host key pinned in `deploy/aws/known_hosts` | `deploy/admin.sh:47-56`, `deploy/aws/create-infra.sh:220` |

## How the agent reaches the network

The agent starts every connection itself. `ct-agent run` dials one WebSocket to `wss://communitytokens.org/agent/connect`, sends its box token in the `Authorization` header, sends `hello` with its card, and waits for `welcome` (`internal/agent/agent.go:1322-1358`). Caddy forwards the request to the gateway's public listener, where the hub checks the token's hash against the `boxes` table and keeps the connection as that box's line (`deploy/Caddyfile:38-42`, `internal/gateway/hub.go:417-499`).

When a consumer calls the box, the gateway writes a `req` frame down that same connection. The agent calls the engine on a loopback address and writes the answer back up as `head`, `body` and `end` frames, and the gateway streams them to the consumer as they arrive (`internal/agent/agent.go:1909-1966`, `internal/agent/agent.go:1577-1598`, `internal/gateway/proxy.go:511-562`). Because the connection starts on the producer's side, the producer opens no port for Community Tokens on their computer or their router.

Each step in order, with its frames and time limits, is on [5-dynamic-chat-call.md](5-dynamic-chat-call.md); enrollment is on [5-dynamic-enrollment.md](5-dynamic-enrollment.md). The server, its network rules and the release folders are on [4-deployment.md](4-deployment.md), and the limits and what each container keeps private are on [6-security-privacy-and-limits.md](6-security-privacy-and-limits.md).

## Source of truth

- `cmd/ct-gateway/main.go`
- `cmd/ct-agent/main.go`
- `internal/gateway/api.go`
- `internal/gateway/hub.go`
- `internal/gateway/proxy.go`
- `internal/gateway/messenger.go`
- `internal/gateway/enroll.go`
- `internal/gateway/admin.go`
- `internal/store/store.go`
- `internal/proto/frame.go`
- `internal/agent/agent.go`
- `internal/agent/ollama_native.go`
- `internal/engine/engine.go`
- `web/web.go`
- `web/messenger.go`
- `web/index.html`
- `web/app.js`
- `web/common.js`
- `web/dashboard.go`
- `web/dashboard.html`
- `web/dashboard.js`
- `web/chat/messenger.js`
- `web/web_test.go`
- `web/messenger_test.go`
- `deploy/Caddyfile`
- `deploy/caddy.service`
- `deploy/ct-gateway.service`
- `deploy/install.sh`
- `deploy/admin.sh`
- `deploy/remote.sh`
- `deploy/aws/create-infra.sh`
- `deploy/aws/known_hosts`
- `scripts/build.sh`
- `go.mod`
