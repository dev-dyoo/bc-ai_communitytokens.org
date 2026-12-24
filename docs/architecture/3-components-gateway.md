# Gateway components

The gateway is the one program on the Community Tokens server that serves the website, hands out keys, and keeps a line open to every producer's computer that shares its language model. Inside it, a handful of parts each do one job: one serves the pages, one signs up new computers, one gives out keys, one holds the open lines, and one passes each question down a line and writes a row in the public ledger. What they need to keep sits in one database file on the same server.

This page is level 3 of the C4 set. [2-containers.md](2-containers.md) shows `ct-gateway` as one box beside Caddy, `ct-agent` and the browser pages; this page opens that box. The agent's own parts are in [3-components-agent.md](3-components-agent.md), and the server it runs on is in [4-deployment.md](4-deployment.md). Community Tokens is an initiative under the Economy of Wisdom Foundation, a not-for-profit society.

## Where the gateway sits

`ct-gateway serve` is one Go process with two listeners, both on the loopback address. Caddy terminates TLS and forwards requests to them. In production the systemd unit lets the process bind those two ports and reach loopback only.

| Listener | Address | Who calls it | Handler | Code |
|---|---|---|---|---|
| Public | `127.0.0.1:8080` | Caddy, for `communitytokens.org` and every `<box>.communitytokens.org` | `Gateway.ServeHTTP` | `cmd/ct-gateway/main.go:87`, `cmd/ct-gateway/main.go:171`, `internal/gateway/api.go:174-209` |
| Internal | `127.0.0.1:8081` | Caddy's on-demand TLS ask | `Gateway.Internal` | `cmd/ct-gateway/main.go:88`, `cmd/ct-gateway/main.go:171`, `internal/gateway/api.go:213-217` |

- `newSite` wires the parts at start: the hub, the node hub, the proxy, the gateway, the site handler `web.Handler()` and the messenger files `web.Chat()` (`cmd/ct-gateway/main.go:114-133`).
- Caddy proxies the apex and box hosts to port 8080 with `flush_interval -1`, so a streamed answer reaches the caller as it is written (`deploy/Caddyfile:38-42`, `deploy/Caddyfile:49-57`). Caddy answers `www.communitytokens.org` with a 301 to the apex before the gateway sees it (`deploy/Caddyfile:44-47`).
- The HTTP servers set a 10-second header timeout and a 120-second idle timeout, and leave the write timeout at zero because a relayed answer streams for up to 10 minutes; the relay sets its own 30-second deadline for each write to the consumer (`internal/gateway/proxy.go:565-587`) (`cmd/ct-gateway/main.go:209-211`).
- The unit runs `/opt/ct/ct-gateway serve --db /var/lib/ct/ct.db --listen 127.0.0.1:8080 --internal-listen 127.0.0.1:8081 --dl /opt/ct/dl`, allows only `localhost` and binds only TCP 8080 and 8081 (`deploy/ct-gateway.service:15`, `deploy/ct-gateway.service:57-63`).

## Components

Arrows point from the part that starts a call to the part it calls. Tinted boxes sit outside the gateway: the tan ones are other systems and people, the blue ones hold data.

```mermaid
flowchart LR
  browser["Visitor's browser<br/>landing page, dashboard, messenger"]
  app["Consumer's app or script<br/>OpenAI-compatible client with an API key"]
  agent["ct-agent<br/>on a producer's computer"]
  execnode["ct-exec<br/>on an Execution Node"]
  opshell["Operator's shell<br/>deploy/admin.sh over SSH"]
  caddy["Caddy<br/>TLS and certificates"]

  subgraph gw["ct-gateway serve: one Go process"]
    router["Host router<br/>Gateway.ServeHTTP"]
    tlsask["TLS ask<br/>internal listener"]
    site["Site handler<br/>web.Handler"]
    msgr["Messenger handler<br/>messenger, boxPage, web.Chat"]
    readapi["Read API<br/>cards, ledger, stats, activity, site"]
    cardcache["Card cache<br/>2 seconds"]
    statscache["Stats cache<br/>2 seconds"]
    enroll["Enrollment<br/>start, redeem, status, confirm, token"]
    keyissue["Key issue<br/>POST /api/keys"]
    dlfiles["Downloads<br/>install.sh and agent binaries"]
    proxy["Proxy<br/>key, rate limit, shaping, relay, ledger row"]
    hub["Hub<br/>agent WebSockets, slots, queue, heartbeat"]
    nodehub["Node hub<br/>node WebSockets, signed calls, heartbeat"]
    unified["Pool router<br/>gateway host and apex /v1/, auto"]
    community["Community APIs<br/>vouches, badges, leaderboard, rooms, banter,<br/>showcase, browser nodes, box profile"]
    subgraph stpkg["Store: internal/store"]
      storepkg["Store<br/>SQL for every table"]
      journal["Events journal<br/>written with each row it records"]
    end
  end

  dldir[("Download folder<br/>/opt/ct/dl")]

  subgraph adm["ct-gateway admin: a second process, same binary"]
    admincmd["Admin commands<br/>invite, key and answer settings, disable-key, disable-box,<br/>box-off, box-on, release-name, badges, vouches,<br/>timings, box health, nodes and plugins"]
  end

  dbfile[("SQLite file<br/>/var/lib/ct/ct.db")]

  browser -->|"HTTPS"| caddy
  app -->|"HTTPS with an API key"| caddy
  agent -->|"WSS with its box token, frames both ways"| caddy
  execnode -->|"WSS with its node token, frames both ways"| caddy
  caddy -->|"127.0.0.1:8080"| router
  caddy -->|"127.0.0.1:8081, before a box certificate"| tlsask
  router -->|"apex pages and files"| site
  router -->|"apex /messenger; box host GET / and /_/"| msgr
  router -->|"apex GET /api/ reads"| readapi
  router -->|"apex /api/enroll/"| enroll
  router -->|"apex POST /api/keys"| keyissue
  router -->|"apex /install.sh and /dl/"| dlfiles
  router -->|"apex /agent/connect"| hub
  router -->|"apex /exec/connect and GET /api/gateway-key"| nodehub
  router -->|"box host /v1/"| proxy
  router -->|"gateway host and apex /v1/"| unified
  router -->|"apex /api/ community routes, /agent/browser"| community
  unified -->|"slot, relay, cancel on each box it tries"| hub
  community -->|"vouches, awards, showcases, profile rows"| storepkg
  readapi --> cardcache
  readapi --> statscache
  readapi -->|"online, queue, in flight"| hub
  msgr -->|"status and models"| hub
  proxy -->|"slot, relay, cancel"| hub
  enroll -->|"drop the old line at confirm"| hub
  cardcache -->|"online flag and last seen"| hub
  statscache -->|"is each box online"| hub
  cardcache -->|"totals and connections"| storepkg
  statscache -->|"boxes, ledger, events"| storepkg
  readapi -->|"boxes, ledger rows, activity"| storepkg
  msgr -->|"box row"| storepkg
  enroll -->|"invites, enrollments, boxes, owner key"| storepkg
  keyissue -->|"keys and settings"| storepkg
  proxy -->|"key, box row, usage row"| storepkg
  hub -->|"token lookup, card, connection rows"| storepkg
  nodehub -->|"node token lookup, node row"| storepkg
  tlsask -->|"is the box enrolled"| storepkg
  storepkg -->|"same transaction"| journal
  storepkg -->|"WAL, one connection"| dbfile
  dlfiles -->|"reads"| dldir
  opshell ----->|"SSH, then sudo -u ct"| admincmd
  admincmd -->|"its own connection to the same file"| dbfile

  classDef ext fill:#f3e8d6,stroke:#8a6d3b,color:#222222
  classDef data fill:#e3eef8,stroke:#3b6a8a,color:#222222
  class browser,app,agent,execnode,opshell,caddy ext
  class dbfile,dldir data
```

| Component | What it does | Code |
|---|---|---|
| Host router | Sends each request by its host. The apex goes to the apex route table with the site's security headers; `/v1/` on the apex and on `gateway.communitytokens.org` goes to the pool router, `/api/constellation` and the paths under it on the gateway host go to the constellation routes (ADR 0052), and any other path on the gateway host gets 404; a box host's GET or HEAD of `/` or `/_/...` goes to the messenger handler; every other box-host request goes to the proxy. | `internal/gateway/api.go:174-209`, `internal/gateway/api.go:231-241` |
| Site handler | Serves the landing page at `/`, the dashboard at `/dashboard`, and their embedded scripts, styles, fonts and images, each with an ETag. Any other path gets 404. | `internal/gateway/api.go:243-249`, `web/web.go:65-128` |
| Messenger handler | On the apex, serves the messenger page at `/messenger` and its files under `/_/`. On a box host, checks that the box has a row, then serves the same page at `/`, the box's status, with the answer cap, at `/_/status` and the Donate setting and the answer cap at `/_/site`. | `internal/gateway/messenger.go:38-76`, `internal/gateway/messenger.go:80-108`, `internal/gateway/messenger.go:129-136`, `web/messenger.go:32` |
| Read API | Public JSON for the pages: the cards, one box's card, the ledger, the dashboard counts, the activity journal, and the Donate link with the answer cap. The ledger and its totals leave out the rows of a disabled box. | `internal/gateway/api.go:862`, `internal/gateway/api.go:907`, `internal/gateway/api.go:1096`, `internal/gateway/api.go:1391`, `internal/gateway/api.go:1599`, `internal/gateway/api.go:1247` |
| Card cache | Holds each box's ledger totals and connection history for 2 seconds, so a room of phones polling one box reads those tables once per window. Each read also records the hub's online flag and last-seen time for the box. | `internal/gateway/api.go:46`, `internal/gateway/api.go:944-1032`, `internal/gateway/api.go:988`, `internal/gateway/api.go:1060` |
| Stats cache | Holds the whole `/api/stats` answer for 2 seconds. Callers wait on one lock, so each window computes once however many dashboards ask. Each computation asks the hub whether each box is online. | `internal/gateway/api.go:45`, `internal/gateway/api.go:106-113`, `internal/gateway/api.go:1405-1424`, `internal/gateway/api.go:1454` |
| Enrollment | Five steps that sign up a producer's computer: start (browser), redeem (agent), status (browser), confirm (browser, with the code the agent prints), token (agent). Confirm closes any line still open with the box's old token. | `internal/gateway/enroll.go:220-372`, `internal/gateway/enroll.go:596-598`, `internal/gateway/enroll.go:657-667` |
| Key issue | Issues a consumer API key once the notice is accepted, at most `key_rate` keys an hour from one address (5 unless the admin sets another), and refuses while keys are paused. The key is shown once; the gateway keeps its hash. | `internal/gateway/api.go:463-518` |
| Downloads | Serves `install.sh` (a copy of `deploy/install.sh` made by the build) and the agent binaries from the `--dl` folder, opened with `os.OpenRoot` so a path cannot leave it. | `internal/gateway/api.go:1146-1188`, `scripts/build.sh:76` |
| Proxy | The box API at `<box>.communitytokens.org/v1`: `GET /v1/models` from the card, and relayed `POST /v1/chat/completions`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` (up to 10 MiB multipart audio) and `/v1/videos`, plus the video job reads `GET /v1/videos/{id}` and `/v1/videos/{id}/content`. Checks the key, counts the rate limit (120 chat calls a minute and 2000 a day per key by default, set at `internal/gateway/proxy.go:35-36`), checks the box (a box that is disabled, switched off or offline answers 503, and so does a paused one, with `Retry-After` when it said when it is back; reads of a video job it took still pass) and the shared model, refuses a caller without a vouch on a `--vouched-only` box with 403, shapes chat requests to the answer cap, limits image `n` to 4, enforces per-endpoint non-executable response content types with `nosniff`, streams answers back with a 30-second write deadline, and writes one ledger row. | `internal/gateway/proxy.go` |
| Pool router | The pool-level `/v1/` API on `gateway.communitytokens.org` and on the apex: `GET /v1/models`, the relayed endpoints and the video job reads, with the model `auto` or a model name. Checks the key, counts one rate-limit hit per call, picks a box that is online, not paused, and serves the endpoint, takes no queue place on a busy box and tries the next candidate when a box is busy, offline or fails (a failing box and model pair rests for a cooldown), draws the order at random, weighted by each box's performance score ([How the pool orders the boxes](#how-the-pool-orders-the-boxes)), and writes one ledger row for the box that answered or the last one tried (`auto` is explained below). A box host's `<box>.gateway.communitytokens.org` name goes to the proxy. | `internal/gateway/unified.go:246`, `internal/gateway/api.go:174-209` |
| Community APIs | JSON routes for the community pages, all on the apex: box profile edits (`PATCH /api/boxes/{name}`, owner key), vouches (ADR 0013), the badge and sticker libraries, the leaderboard, the banter line (post with an owner key, kept in memory for 5 minutes), showcases (the published HTML sits in the `showcases` table), Co-Create rooms (opening a room and posting take a consumer or owner key, reading takes the room code; dropped once idle for 45 minutes, ADR 0032) and browser nodes (`/api/browser-nodes`, and `/agent/browser` for the tab's WebSocket). Room messages and banter lines stay in memory and in no table. | `internal/gateway/profile.go:21`, `internal/gateway/vouch.go:192-306`, `internal/gateway/api.go:1678-1690`, `internal/gateway/leaderboard.go:79`, `internal/gateway/banter.go:77-92`, `internal/gateway/showcase.go:140-314`, `internal/gateway/rooms.go:277-482`, `internal/gateway/browser_node.go:299-629` |
| Hub | Accepts each agent's WebSocket after checking its box token, reads frames of up to 4 MiB from it, keeps the latest machine card (a `hello` after the first on a connection replaces it at most once every 10 seconds, and its memory and GPU figures are held to what a computer can have), runs 2 slots and a 20-place queue per box with owners first, sends a `ping` every 15 seconds and closes a line silent for 45 seconds. At each ping it reads the box's row and closes the line of a box disabled, released, enrolled again or switched off; it answers a switched-off box's connect with 503 (ADR 0036). Keeps in memory the models the agent's latest `loaded` frame names, for `auto` alone ([How "auto" picks a model on a box](#how-auto-picks-a-model-on-a-box)). For each relayed call it notes, on its own clock, when the slot was granted, when the request frame went out, and when the first and the last body frames came back, and it keeps the timing the agent sends on its `end` frame; the proxy writes them to the call's `usage` row (ADR 0035). | `internal/gateway/hub.go`, `internal/gateway/wsconn.go:247-278` |
| Node hub | Accepts each Execution Node's WebSocket after checking its node token, keeps the plugins its latest `hello` lists whose name, module hash and manifest hash a manifest could carry, pings every 15 seconds and closes a line silent for 45 seconds or whose node the database shows disabled, deleted or given another token. Forwards each tool call with the plugin's approved hash and a signed receipt, and waits for its result until the plugin's timeout plus 2 seconds. | `internal/gateway/nodehub.go:52`, `internal/gateway/nodehub.go:222`, `internal/gateway/nodehub.go:275-276`, `:342`, `internal/gateway/nodehub.go:364` |
| Permission chain | Every call to a plugin tool on a keyed `/mcp` server passes it. The chain reads each fact at call time, in step order, and stops at the first that fails: tools not paused and the key not in its NSFC cool-down (3 refusals in an hour pause it for 24 hours), the plugin approved and enabled, the key an owner key or vouched (`keyTrustOf`), the key's rate limit (`Proxy.allow`), arguments of at most 16 384 bytes that match the manifest's schema, every `ToolCheck`, and a node that hosts the plugin at its approved module hash and manifest hash, is enabled, holds a vouch that counts and, for a plugin with hosts, is bound to it. `toolChain` lists the steps as one ordered table, and `decideToolCall` walks it and runs no step after the first that fails. Steps 2 to 7 answer one fixed refusal text; steps 4 to 7 add one to the key's count at that step. A call with no node gets one `no_node` row. A passed call goes to the nodes in turn, tries each remaining node once when one is busy or offline, and writes one `tool_calls` row. | `internal/gateway/toolchain.go` |
| Store | Every SQL statement, on one SQLite connection in WAL mode with a 5-second busy wait. Migrations run at each open, in one transaction; a fresh database gets every column from the schema. | `internal/store/store.go:154-209` |
| Events journal | The `events` table: `box_online`, `box_offline`, `call`, `key_issued` and `badge_awarded`, each written in the same transaction as the row it records. `/api/activity` pages through it; `key_issued` is counted and kept off that page; a `badge_awarded` event shows on it. | `internal/store/store.go:1345-1581`, `internal/gateway/api.go:1531-1639` |
| Admin | `ct-gateway admin`, a second process started from the server's shell. It changes the same database file, which the serving process reads on each request, so a change applies without a restart. `box-off` and `box-on` set a box's `switched_off` column: the routes read it on each call, the hub reads it again for a call that waited for a slot, and at each heartbeat (ADR 0036). `timings [HOURS]` changes nothing: it reads the per-hop marks of the `usage` rows and prints their p50 and p90 per box and model, for the operator (ADR 0035). `box-health [HOURS]` prints how each box and model's calls ended with the score the pool orders by, `performance` lists every shared model in rank order, `box-health-reset BOX` puts one box back on the starting score, and `health-order`, with `on` or `off`, sets whether the pool orders by score or by load alone (ADR 0058). | `cmd/ct-gateway/main.go:214-230`, `internal/gateway/admin.go:21-154`, `internal/gateway/admin_timings.go`, `internal/gateway/box_health.go`, `deploy/admin.sh:47` |
| TLS ask | On the internal listener only. Answers Caddy 200 for the apex, `www`, `gateway` and every enrolled box name (as `<box>.communitytokens.org` or `<box>.gateway.communitytokens.org`), and 404 for anything else, before Caddy gets a certificate for that host. | `internal/gateway/api.go:213-217`, `internal/gateway/api.go:330-353`, `deploy/Caddyfile:12-14` |

How a chat call moves through the proxy and the hub, step by step, is in [5-dynamic-chat-call.md](5-dynamic-chat-call.md). The five enrollment steps are drawn in [5-dynamic-enrollment.md](5-dynamic-enrollment.md).

## How a request finds its handler

The host decides first. The path and method decide second.

```mermaid
flowchart TD
  pub["Request on 127.0.0.1:8080<br/>from Caddy"] --> isgw{"Host gateway.communitytokens.org?"}
  isgw -->|"yes, path /v1/"| pool["Pool router<br/>/v1/ paths"]
  isgw -->|"yes, /api/constellation"| constel["Constellation routes<br/>list, enroll, heartbeat, leave"]
  isgw -->|"yes, any other path"| gw404["JSON 404"]
  isgw -->|"no"| isapex{"Apex or www host?<br/>Or an IP or localhost<br/>without X-CT-Box?"}
  isapex -->|"yes, path /v1/"| pool
  isapex -->|"yes, any other path"| apexhdr["Apex headers<br/>CSP, nosniff, no-referrer;<br/>no-store on /api/ and /mcp"]
  apexhdr --> mux["Apex route table<br/>NewGateway"]
  isapex -->|"no: a box host"| ismsg{"GET or HEAD<br/>of / or /_/?"}
  ismsg -->|"yes"| boxpage["Messenger handler<br/>page, /_/status, /_/site"]
  ismsg -->|"no"| prx["Proxy<br/>OPTIONS, /v1/models, the relayed<br/>/v1/ endpoints and video jobs"]
  intl["Request on 127.0.0.1:8081<br/>from Caddy"] --> ask["Internal route table<br/>GET /internal/tls-ask only"]

  classDef ext fill:#f3e8d6,stroke:#8a6d3b,color:#222222
  class pub,intl ext
```

- The IP and `localhost` case serves local runs and tests; there the `X-CT-Box` header names the box (`internal/gateway/api.go:240`, `internal/gateway/proxy.go:170-188`).
- A box name must be 3 to 32 lowercase letters, digits and hyphens, starting and ending with a letter or digit; any other name gets 404 "unknown box". A host that is neither the apex nor under it reaches the proxy and gets the same 404 (`internal/gateway/proxy.go:53-55`, `internal/gateway/proxy.go:251-255`).

## Routes

Every route the gateway serves. Hosts: **apex** is `communitytokens.org`; **box** is `<box>.communitytokens.org`; **internal** is `127.0.0.1:8081`. A `GET` route also answers `HEAD`, except `/v1/models` on a box host, where `HEAD` gets 404 "not found": the messenger check takes `HEAD` only for `/` and `/_/`, and the proxy takes `/v1/models` only as `GET` (`internal/gateway/messenger.go:28-33`, `internal/gateway/proxy.go:258-262`). Apex routes are registered in `internal/gateway/api.go:117-171`. Examples write a key as `ctk_your_key`.

| Method | Path | Host | Auth | Handler (file:line) | What it does |
|---|---|---|---|---|---|
| POST | `/api/enroll/start` | apex | producer invite in the body; owner key in the body when re-enrolling a taken name | `enrollStart`, `internal/gateway/enroll.go:220` | Starts an enrollment for a box name. Returns the one-time install command, a browser secret and the expiry, 10 minutes ahead. |
| POST | `/api/enroll/redeem` | apex | enrollment code in the body; the box token when re-enrolling a taken name | `enrollRedeem`, `internal/gateway/enroll.go:397` | The agent hands in the code with its machine card. Returns a redeem secret and the confirmation code the agent prints. |
| GET | `/api/enroll/status` | apex | `X-Enroll-Code` and `X-Browser-Secret` headers | `enrollStatus`, `internal/gateway/enroll.go:485` | The page polls. Shows the computer that redeemed the code. A `?code=` query gets 400. |
| POST | `/api/enroll/confirm` | apex | `X-Browser-Secret` header; the code and the typed confirmation code in the body | `enrollConfirm`, `internal/gateway/enroll.go:517` | Creates or re-points the box, issues the owner key once, and drops any agent line on the old token. The fifth wrong code expires the enrollment. |
| GET | `/api/enroll/token` | apex | `X-Enroll-Code` and `X-Redeem-Secret` headers | `enrollToken`, `internal/gateway/enroll.go:611` | The agent polls. 202 until the producer confirms, then the box token, once. |
| POST | `/api/keys` | apex | none; the body must say `"accept": true` | `issueKey`, `internal/gateway/api.go:478` | Issues a consumer API key, shown once, within the hourly per-address limit. |
| GET | `/api/boxes` | apex | none | `listCards`, `internal/gateway/api.go:862` | Cards of enabled boxes, online first. `status` is `online`, `paused` or `offline`, and `next_change` is when the agent says that changes, else null. `include_test=1` adds `test-` boxes. Any origin may read it, without credentials: another gateway's dashboard draws it on its map (ADR 0060). |
| GET | `/api/boxes/{name}` | apex | none | `getCard`, `internal/gateway/api.go:907` | One box's card; 404 for an unknown or disabled box. |
| GET | `/api/boxes/{name}/performance` | apex | that box's own owner key as `Authorization: Bearer` | `boxPerformance`, `internal/gateway/performance.go` | Each model's score, what it is made of and its position, and the box's history all time and over 7 days (ADR 0056). One 403 for every other key. |
| GET | `/api/boxes/{name}/recommendations` | apex | that box's own owner key as `Authorization: Bearer` | `boxRecommendations`, `internal/gateway/recommend.go` | The box's hardware profile and what suits it (ADR 0043), with the same refusals. |
| GET | `/api/pool/order` | apex | any key as `Authorization: Bearer`; counts against its limits | `poolOrder`, `internal/gateway/unified.go` | The boxes and models an `auto` call of the `kind` in the query would try, in a freshly drawn order, with no score (ADR 0058). |
| PATCH | `/api/boxes/{name}` | apex | the box's owner key as `Authorization: Bearer` | `updateBoxProfile`, `internal/gateway/profile.go:21` | Changes the box's display name, location or description; 403 for another box's owner key. |
| GET | `/api/ledger` | apex | none | `ledger`, `internal/gateway/api.go:1096` | Newest ledger rows (50 by default, 500 at most) and totals per box, leaving out the rows of disabled boxes. |
| GET | `/api/stats` | apex | none | `serveStats`, `internal/gateway/api.go:1391` | Dashboard counts, paused boxes apart in `boxes_paused`, and the 60-minute throughput, through the stats cache. |
| GET | `/api/activity` | apex | none | `activity`, `internal/gateway/api.go:1599` | A page of the events journal, `?after=<id>&limit=<1 to 200>`. |
| GET | `/api/badges` | apex | none | `badgeLibrary`, `internal/gateway/api.go:1678` | The badge library. |
| GET | `/api/stickers` | apex | none | `stickerLibrary`, `internal/gateway/api.go:1690` | The sticker library. |
| GET | `/api/leaderboard` | apex | none | `serveLeaderboard`, `internal/gateway/leaderboard.go:79` | The leaderboard, through a cache of 2 seconds. |
| GET | `/api/vouches` | apex | none | `getVouches`, `internal/gateway/vouch.go:306` | The vouches a box or key holds; [8-peer-vouching.md](8-peer-vouching.md). |
| GET | `/api/vouches/mine` | apex | owner key as `Authorization: Bearer` | `myVouches`, `internal/gateway/vouch.go:287` | The vouches the key's box gave that stand. |
| POST | `/api/vouches` | apex | owner key as `Authorization: Bearer` | `addVouch`, `internal/gateway/vouch.go:192` | Records a vouch for a box or key. |
| POST | `/api/vouches/revoke` | apex | owner key as `Authorization: Bearer` | `revokeVouch`, `internal/gateway/vouch.go:242` | Takes a vouch back. |
| GET | `/api/banter` | apex | none | `getBanter`, `internal/gateway/banter.go:77` | The mascot's latest line, held in memory for 5 minutes. |
| POST | `/api/banter` | apex | owner key as `Authorization: Bearer` | `postBanter`, `internal/gateway/banter.go:92` | Sets the line: a speaker (`bunny`, `bear`, `critter` or `wizard`) and at most 140 characters. |
| GET | `/api/showcase` | apex | none | `listShowcase`, `internal/gateway/showcase.go:140` | The published portfolios, without their HTML. |
| POST | `/api/showcase` | apex | owner key or a vouched consumer key | `postShowcase`, `internal/gateway/showcase.go:156` | Publishes or updates a portfolio. |
| GET | `/api/showcase/{id}/preview` and `/download` | apex | none | `previewShowcase`, `downloadShowcase`, `internal/gateway/showcase.go:297`, `internal/gateway/showcase.go:314` | The portfolio's HTML, with its own Content-Security-Policy, inline or as a download. Pictures, video and sound load only from `data:` URLs inside it (ADR 0064). |
| POST | `/api/rooms` | apex | consumer or owner key | `createRoom`, `internal/gateway/rooms.go:277` | Opens a Co-Create room and returns its code (ADR 0032). |
| GET | `/api/rooms/{code}` | apex | the room code | `getRoom`, `internal/gateway/rooms.go:348` | The room's members and messages. |
| POST | `/api/rooms/{code}/messages` | apex | consumer or owner key | `postRoomMessage`, `internal/gateway/rooms.go:375` | Posts a message to the room. |
| GET | `/api/rooms/{code}/stream` | apex | the room code | `streamRoom`, `internal/gateway/rooms.go:482` | The room's messages as server-sent events. |
| GET | `/api/browser-nodes` | apex | none | `listBrowserNodes`, `internal/gateway/browser_node.go:599` | The live browser nodes. |
| POST | `/api/browser-nodes/session` | apex | peer-vouched key or owner key | `postBrowserNodeSession`, `internal/gateway/browser_node.go:299` | Starts a browser node session for the tab's WebSocket. |
| GET | `/api/browser-nodes/{id}/v1/models` | apex | none | `listBrowserNodeModels`, `internal/gateway/browser_node.go:606` | The model of one live browser node. |
| POST | `/api/browser-nodes/{id}/v1/chat/completions` | apex | API key | `proxyBrowserNodeChat`, `internal/gateway/browser_node.go:629` | Relays one chat call to that browser node, when its vouch stands. |
| GET | `/api/site` | apex | none | `siteInfo`, `internal/gateway/api.go:1247` | The Donate link, the answer cap, the gateway's name and the per-key rate limits the landing page shows, `{"donate_url": ..., "max_tokens": N, "gateway_name": ..., "rate_per_minute": N, "rate_per_day": N}`. |
| GET | `/api/constellation` | apex and gateway host | none | `listConstellation`, `internal/gateway/constellation.go` | This gateway and the opted-in peers: name, declared place with `lat` and `lon` when declared, status, box counts, capabilities, models and address (ADR 0052, ADR 0060). |
| POST | `/api/constellation/enroll` | apex and gateway host | one-time gateway invite in the body | `enrollConstellation`, `internal/gateway/constellation.go` | Enrolls a peer with its address and public key, and returns its token once. |
| POST | `/api/constellation/heartbeat` | apex and gateway host | gateway token as `Authorization: Bearer`, and a payload signed with the peer's key | `heartbeatConstellation`, `internal/gateway/constellation.go` | Stores the peer's latest totals and declared place. A place out of range is refused with 400. |
| POST | `/api/constellation/leave` | apex and gateway host | gateway token as `Authorization: Bearer` | `leaveConstellation`, `internal/gateway/constellation.go` | Opts the peer out, or removes its enrollment. |
| POST | `/mcp` | apex | none | `newMCPHandler`, `internal/gateway/mcp.go:69` | The MCP Go SDK's stateless handler: JSON-RPC 2.0 over POST, answering `initialize`, `ping`, `tools/list` and `tools/call` for the seven read-only directory tools (`internal/gateway/mcp_tools.go`). A request with a valid key also lists the approved, enabled plugin tools, while tools are not paused, and its list result carries `cacheScope` `private`. Each call to a plugin tool passes the permission chain (`internal/gateway/toolchain.go`). A request with `Accept: application/json` alone, or none, gets a JSON answer. `GET` and `DELETE` get 405 with `Allow: POST`. Every answer carries `Cache-Control: no-store`. |
| GET | `/messenger` | apex | none | `messenger`, `internal/gateway/messenger.go:129` | The messenger page, with `X-Frame-Options: DENY`. |
| GET | `/_/` and below | apex | none | `messenger`, `internal/gateway/messenger.go:129` | The messenger's script, styles, images and fonts. |
| GET | `/install.sh` | apex | none | `installScript`, `internal/gateway/api.go:1148` | The install script (`deploy/install.sh` in the repository) from the download folder. |
| GET | `/dl/{file}` | apex | none | `download`, `internal/gateway/api.go:1152` | One agent binary or checksum file from the download folder. |
| any | `/agent/connect` | apex | box token as `Authorization: Bearer` | `Hub.ServeAgent`, `internal/gateway/hub.go:472` | Upgrades to the agent's WebSocket. 401 without a known token, 403 for a disabled box, 503 "box switched off by the gateway steward" for a box switched off, 503 while the gateway shuts down. |
| any | `/agent/browser` | apex | the token the tab sends in its first message | `serveBrowserAgent`, `internal/gateway/browser_node.go:380` | Upgrades to a browser node's WebSocket, with a 1 MiB read limit. |
| GET | `/api/gateway-key` | apex | none | `gatewayKey`, `internal/gateway/nodehub.go:472` | The key receipts are signed with: `{"alg":"ed25519","key_id":...,"public_key":...}`, the public key in base64 (ADR 0023). 404 when the gateway runs no node hub. |
| any | `/exec/connect` | apex | node token as `Authorization: Bearer` | `NodeHub.ServeNode`, `internal/gateway/nodehub.go:222` | Upgrades to an Execution Node's WebSocket. 401 without a known token, 403 for a disabled node, 503 while the gateway shuts down, 404 when the gateway runs no node hub. |
| any | `/api/` (any other) | apex | none | inline, `internal/gateway/api.go:168` | JSON 404 "not found". |
| any | `/internal/` and below | apex | none | `http.NotFound`, `internal/gateway/api.go:169` | 404 on the public listener, whatever the site serves. |
| any | `/` (everything else) | apex | none | `site`, `internal/gateway/api.go:243`, then `web.Handler`, `web/web.go:65` | The landing page, the dashboard and their files; 404 for an unknown path, 405 for a method other than GET or HEAD. |
| OPTIONS | any | box | none | `Proxy.ServeHTTP`, `internal/gateway/proxy.go:247-250` | CORS preflight: 204 with the CORS headers, before any box check. It allows the gateway's own site alone. |
| OPTIONS | `/v1/` and below | apex and `gateway.<domain>` | none | `serveUnified`, `internal/gateway/unified.go` | CORS preflight: 204. The pool's `/v1` answers any origin, without browser credentials (ADR 0065). |
| GET | `/` | box | none | `boxPage`, `internal/gateway/messenger.go:38` | The messenger page for this box; 404 "unknown box" for a name with no row. |
| GET | `/_/status` | box | none | `boxPage`, `internal/gateway/messenger.go:60`, view at `internal/gateway/messenger.go:80` | Status (`online`, `paused` or `offline`), `next_change`, slots, in flight, queue, the answer cap as `max_tokens` and models, with `Cache-Control: no-store`. |
| GET | `/_/site` | box | none | `boxPage`, `internal/gateway/messenger.go:70`, then `siteInfo`, `internal/gateway/api.go:1247` | The Donate link and the answer cap; the page cannot ask the apex cross-origin. |
| GET | `/_/<file>` | box | none | `boxPage`, `internal/gateway/messenger.go:73`, then `web.Chat`, `web/messenger.go:32` | The messenger's files. |
| GET | `/v1/models` | box | API key as `Authorization: Bearer ctk_your_key` | `Proxy.ServeHTTP`, `internal/gateway/proxy.go:238`, then `writeModels`, `internal/gateway/proxy.go:447` | The model list from the box's latest card. Takes no slot, writes no ledger row and does not count toward the rate limit; 503 while the box is offline. |
| POST | `/v1/chat/completions` | box | API key as `Authorization: Bearer ctk_your_key` | `Proxy.ServeHTTP`, `internal/gateway/proxy.go:238`, then `relay`, `internal/gateway/proxy.go:512` | Shapes the request, relays it to the producer's computer through the hub, streams the answer back and writes one ledger row. |
| POST | `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions`, `/v1/videos` | box | API key as `Authorization: Bearer ctk_your_key` | `Proxy.ServeHTTP`, `internal/gateway/proxy.go:238`, then `relay`, `internal/gateway/proxy.go:512` | The same path as chat: checks, shaping for the endpoint, relay through the hub, one ledger row. Transcriptions take up to 10 MiB of body, the others 1 MiB. |
| GET | `/v1/videos/{id}` and `/v1/videos/{id}/content` | box | API key as `Authorization: Bearer ctk_your_key` | `Proxy.ServeHTTP`, `internal/gateway/proxy.go:238` | Relays the video job's status or file to the agent that holds it. The rate limit leaves these reads out, and only `/content` writes a ledger row. |
| GET, POST | `/v1/models` and the relayed endpoints above | gateway host, and apex `/v1/` | API key as `Authorization: Bearer ctk_your_key` | `serveUnified`, `internal/gateway/unified.go:246` | The pool router: any model name, or `auto`, across the online boxes. The gateway host also serves the constellation routes above; any other path on it is JSON 404 "not found". |
| any | any other | box | none | `Proxy.ServeHTTP`, `internal/gateway/proxy.go:258-262` | JSON 404 "not found". |
| GET | `/internal/tls-ask?domain=<name>` | internal | none; the listener is loopback only | `tlsAsk`, `internal/gateway/api.go:332` | 200 for the apex, `www`, `gateway` and every enrolled box name, under the apex or under `gateway.`; 500 on a database error; 404 otherwise. |
| any other | any other | internal | none | Go `ServeMux`, `internal/gateway/api.go:214-216` | 405 for another method on `/internal/tls-ask`; 404 for any other path. |

Apex answers carry `X-Content-Type-Options: nosniff`, the site's Content-Security-Policy (on `/dashboard` its `connect-src` also names up to 20 opted-in peers, `internal/gateway/gateway_place.go`) and `Referrer-Policy: no-referrer`, plus `Cache-Control: no-store` on `/api/` because those answers carry secrets shown once (`internal/gateway/api.go:197-204`, `internal/gateway/api.go:205-207`). Every apex POST takes only `Content-Type: application/json` (`internal/gateway/api.go:423-432`). Box API answers carry CORS headers for `https://communitytokens.org` only (`internal/gateway/proxy.go:241-246`, `internal/gateway/proxy.go:163`). The headers and limits in full are in [6-security-privacy-and-limits.md](6-security-privacy-and-limits.md).

## How "auto" picks a model on a box

A pool call that names the model `auto`, on `gateway.communitytokens.org/v1` or the apex `/v1`, goes to the online boxes that serve the endpoint, and on each the router picks one model of the card (`pickAutoModel`, `internal/gateway/unified.go:152`, `:619`). For a chat it takes the model quickest to start (ADR 0034):

1. A chat model the box reports loaded, so the chat waits for no load. The agent sends a `loaded` frame with the shared models Ollama has loaded, at each connection's start and when the list changes ([3-components-agent.md](3-components-agent.md#reporting-the-loaded-models)).
2. Then the chat model with the smallest parameter count on the card: the `Parameters` figure the agent read from the engine, such as `56.8B` or `494.03M`. A model with a count goes ahead of one without.
3. Then card order, which decides alone when no chat model's count is known.

A model whose name marks it as an image, speech, transcription or video model is no chat model, loaded or not, and for a chat neither is one whose name marks it as an embedding or reranking model (`embed`, `minilm`, `bge`, `rerank`), which would win as the smallest. Image, speech, transcription and video calls pick as before (`internal/gateway/unified.go:130-241`). Producers order their list, and ct-agent preloads the first model, so on a box that keeps it loaded `auto` runs that model. The messenger's menu calls `auto` "best available", since the choice among boxes counts more than speed (ADR 0058).

The hub keeps the latest `loaded` frame of each box's open connection in memory, cut to the names on the box's card, and drops it when that connection ends or another replaces it; a frame from a replaced connection counts for nothing (`internal/gateway/hub.go:95-99`, `:330-368`, `:532`, `:546`, `:576-577`). A frame holds the hub's lock for a read and a store. The names are matched outside the lock, against a set of the card's names that the connection keeps until a later `hello` replaces the card, so frames from one box slow that box's reader alone (`TestLoadedFrameCost`). It goes into no table and no log, and no public view reads it: `/api/boxes`, `/api/boxes/{name}`, `/_/status`, `/api/stats`, `/api/leaderboard`, `/api/activity`, `/api/ledger`, the model lists and the MCP directory tools answer byte for byte the same with or without it, read again past the 2 s caches of the stats and the leaderboard (`TestLoadedReportStaysPrivate`, `internal/gateway/loaded_test.go`). The model a pool call ran comes back in its `X-CT-Model` header, as before.

## How the pool orders the boxes

The boxes that can serve a pool call are ordered by these rules, in turn (`orderPool`, `internal/gateway/box_score.go`; ADR 0058):

1. Boxes in a cooldown come after all the others.
2. For `auto` on an image, audio or video endpoint, a model whose name fits the endpoint goes first.
3. A box with a free slot goes ahead of a full one.
4. Among the free ones the order is drawn at random. A box's weight is its score cubed. One under 1% of the best free weight stays out of the draw and follows the other free boxes, so it gets the calls they have no room for. The score, 0 to 100, joins the share of calls the box and model answered at that kind of work with the time it takes for a standard answer, its running and waiting calls counted in. For `auto` chat it counts the model's size too.
5. Full boxes follow, best score first.

The router first tries each box without waiting for a slot. When all are busy, the call queues on the box with the best score, its queue counted in. A call to a box's own host skips these rules. A card that lists no endpoints counts as chat when a model on it has a chat model's name (`poolCapabilities`).

A 400 from a box and model that has never served a call goes on to the next box. When that one answers, the 400 counts as the first box's failure. When none does, the caller gets the 400. Such a call waits in no queue.

The gateway reads what is new in the ledger every 15 s in the background (`StartScores`), in batches of 2,000 rows, and swaps in a finished book of scores. The router loads that book with no lock and no store call. When a read fails the router keeps the book it has. After `admin health-order off` it orders by free slot and load, and equal boxes take turns.

## Database tables

One SQLite file, `/var/lib/ct/ct.db`, created and migrated by `store.Open` (`cmd/ct-gateway/main.go:140`, `internal/store/store.go:154-209`). Times are Unix seconds, except `events.ts`, which is Unix milliseconds. The tables below the first nine serve the community pages and the plugin tools. Every key, token, invite and enrollment secret is stored as a SHA-256 hash (`internal/gateway/hub.go:141-144`). Columns marked private stay off every public page.

| Table | One row per | Main columns | Written by | Read by | Code |
|---|---|---|---|---|---|
| `invites` | producer invite | `code` (hash of the invite), `note` (who it is for, private), `used_at` | admin `invite`; enrollment confirm sets `used_at` | enrollment start | `internal/store/store.go:20-21`, `internal/gateway/admin.go:100`, `internal/store/store.go:788`, `internal/gateway/enroll.go:248` |
| `enrollments` | enrollment code | `code` (hash), `box`, `display_name`, `state` (waiting, redeemed, confirmed, expired), `expires_at`, hashes of the browser secret, redeem secret, confirmation code and box token, `machine_json` (private), `invite`, `proof`, `confirm_tries`, `location`, `referred_by` (the box whose invite link referred it) | enrollment start, redeem, confirm and token; expiry on first access after the deadline; admin `release-name` | enrollment | `internal/store/store.go:22-29`, `internal/store/store.go:125-131`, `internal/gateway/enroll.go:365`, `internal/gateway/enroll.go:388`, `internal/gateway/enroll.go:453`, `internal/gateway/enroll.go:554`, `internal/gateway/enroll.go:574`, `internal/gateway/enroll.go:641`, `internal/store/store.go:1121` |
| `boxes` | enrolled box | `name` (the subdomain), `display_name`, `description`, `owner_key_id`, `token_hash`, `machine_id` (private), `card_json` (latest machine card; hostname and engine address private), `created_at`, `disabled`, `enrollment`, `location`, `title` (the player class the admin set for the leaderboard), `referred_by`, `switched_off` (1 from `box-off` to `box-on`), `health_since` (private: when `box-health-reset` last started its health record afresh, 0 for never), `last_disconnect` (when its connection last ended, empty before the first; an offline card's last seen is the later of this and its last closed connection row) | enrollment confirm and token; hub on each `hello`; box profile edits (`PATCH /api/boxes/{name}`, admin `profile`) for the display name, location and description; admin `title`, `disable-box`, `box-off`, `box-on`, `box-health-reset` and `release-name` | hub connect and heartbeat, proxy, cards, stats, messenger handler, TLS ask, enrollment; activity, joined to each event for its location and to drop disabled boxes | `internal/store/store.go:30-36`, `internal/store/store.go:807`, `internal/store/store.go:832`, `internal/store/store.go:871`, `internal/gateway/hub.go:310`, `internal/store/store.go:954`, `internal/store/store.go:1075`, `internal/gateway/hub.go:427`, `internal/gateway/hub.go:530`, `internal/gateway/proxy.go:284`, `internal/gateway/api.go:886`, `internal/store/store.go:1124`, `internal/store/store.go:1159`, `internal/gateway/messenger.go:50`, `internal/gateway/api.go:341`, `internal/gateway/enroll.go:255`, `internal/store/store.go:1239-1242`, `internal/store/store.go:1573` |
| `connections` | stretch of time a box served: a pause closes the row and a resume opens one (ADR 0026) | `box`, `connected_at`, `disconnected_at` (empty while serving) | hub on connect, pause, resume and disconnect; hub start closes rows a previous run left open; admin `release-name` deletes | card cache (time online, last seen) | `internal/store/store.go:37-38`, `internal/gateway/hub.go:123`, `internal/gateway/hub.go:525`, `internal/gateway/hub.go:551`, `internal/store/store.go:1111`, `internal/gateway/api.go:993`, `internal/gateway/api.go:1026` |
| `keys` | consumer or owner key | `id`, `label` (6 characters, public), `hash`, `owner_box` (empty for a consumer key), `created_at`, `ip` (private; blanked once the key is an hour old), `disabled`, `note` (private) | key issue; enrollment confirm (owner key); admin `disable-key`; `release-name` clears `owner_box` | proxy on every call; enrollment start, to prove a taken name; key issue, to count an address's consumer keys in the past hour; ledger, joined to each row for its label | `internal/store/store.go:39-42`, `internal/gateway/api.go:508`, `internal/store/store.go:804`, `internal/store/store.go:844`, `internal/store/store.go:965`, `internal/store/store.go:1108`, `internal/gateway/proxy.go:492`, `internal/gateway/enroll.go:138`, `internal/store/store.go:932`, `internal/store/store.go:1267` |
| `usage` | ledger row | `id`, `ts` (arrival), `box`, `key_id`, `model`, `prompt_tokens` and `completion_tokens` (from the engine's report, empty without one or when a count is outside 0 to 10,000,000), `ttft_ms` (the first delta with content or reasoning, counted from arrival), `duration_ms`, `status`, `test`; for an image, speech or transcription call, `media_kind`, `media_unit` and `media_qty` (the measured count or length) and `equivalent_tokens` (a disclosed token equivalent, in place of an engine count); the per-hop marks, private and empty when unknown: `queue_ms`, `sent_ms`, `first_byte_ms`, `first_reasoning_ms`, `first_content_ms`, `last_byte_ms` and `streamed` from the gateway's clock, `agent_engine_sent_ms` and `agent_engine_first_byte_ms` from the agent's; `box_fault`, private, 1 when the call failed through the box, 0 when it did not, and empty on rows from before it; `abandoned`, private, 1 when the caller left a chat after a long wait with no answer; `work`, private, the kind of work the call asked for by its endpoint, empty on older rows | proxy | ledger, stats, card cache; activity, joined to each `call` event; admin `timings` reads the per-hop marks; the score behind the pool's ordering, admin `box-health` and `performance` and the owner's performance route reads `box_fault`, `abandoned` and the queue, first content and last byte marks; no public route reads any of these | `internal/store/store.go:43-50`, `internal/store/store.go:521`, `internal/gateway/proxy.go:468-484`, `internal/gateway/proxy.go:773-810`, `internal/store/store.go:1266-1269`, `internal/store/store.go:1232`, `internal/store/store.go:1186`, `internal/store/store.go:1308`, `internal/store/store.go:1600` |
| `relay_failures` | relay failure the pool covered on another box | `ts` (the call's arrival), `box`, `model`, `after_event` (the newest `events.id` when it was noted, its place among the calls), `work` (the kind of work asked for), all private | the pool router | the pool's ordering, admin `box-health`, the owner's performance route, admin `performance` | `internal/store/health.go`, `internal/store/performance.go` |
| `settings` | named setting | `name`, `value`: `keys_paused`, `tools_paused`, `key_rate`, `max_tokens`, `thinking_tokens`, `rate_limit_per_minute`, `rate_limit_per_day`, `health_order`, `donate_url`, `gateway_name`, `gateway_place`, `site_origin` and `served_gateway_name` | `serve` writes `site_origin`, its public URL, and `served_gateway_name`, its `--gateway-name`, at each start; admin `pause-keys`, `pause-tools`, `key-rate`, `max-tokens`, `thinking-tokens`, `rate-limit`, `health-order`, `donate-url`, `gateway-name` and `gateway-place` | key issue; the permission chain, for paused tools; the proxy and the site and box-status answers, for the answer cap; the proxy, for the limit of a call that thinks and the per-key call limits; the pool router, for whether unhealthy boxes go last; the site answers, for the Donate link and the gateway's name; the constellation list, for the gateway's own declared place; admin `invite`, for the gateway's name and address | `internal/store/store.go:55`, `internal/gateway/admin.go:115`, `internal/gateway/admin.go:128`, `internal/gateway/api.go:52-53`, `internal/gateway/api.go:465`, `internal/gateway/api.go:491`, `internal/gateway/admin.go:149-173` |
| `events` | thing that happened | `id` (rises in commit order), `ts` (milliseconds), `kind` (`box_online`, `box_offline`, `call`, `key_issued`, `badge_awarded`), `box`, `ref` (the usage id for a call, the badge for an award) | the store, inside the transaction that writes a connection, usage, consumer key or badge award row; `release-name` deletes the box's online, offline and badge events | activity; stats (keys today, throughput) | `internal/store/store.go:1388-1403`, `internal/store/store.go:390-394`, `internal/store/store.go:420-424`, `internal/store/store.go:530-533`, `internal/store/store.go:939-941`, `internal/store/store.go:1117`, `internal/gateway/api.go:1477-1481`, `internal/gateway/api.go:1599` |
| `badge_awards` | box and badge | `box`, `badge`, `awarded_at`, `source` (`rule` or `admin`), `note`, `revoked_at` | the badge sweep and the rules, which award at the times the records show (from a tally of each box's counted calls kept in memory, `internal/gateway/tallies.go`, and from the score's reading of the ledger, `internal/gateway/perf_badges.go`, ADR 0059); admin `award` and `revoke`; `release-name` deletes | cards, leaderboard, badge pages | `internal/store/store.go:59-62`, `internal/store/store.go:1667` |
| `vouches` | subject and voucher | `subject_type` (`box`, `key` or `node`), `subject_id`, `voucher`, `vouched_at`, `revoked_at` | vouch routes, admin `vouch` and `revoke-vouch`; `release-name` revokes the box's | the proxy for a vouched-only box, the permission chain, cards ([8-peer-vouching.md](8-peer-vouching.md)) | `internal/store/store.go:63-70`, `internal/store/vouches.go:44` |
| `showcases` | published portfolio | `id`, `owner_id`, `owner_box`, `publisher`, `title`, `summary`, the code and image box and model, `nodes_json`, `item_count`, `updated_at`, `html` | `POST /api/showcase` | the showcase routes | `internal/store/store.go:71-86`, `internal/store/showcases.go:34` |
| `browser_tabs` | browser node session | `id`, `key_id`, `display_name`, `model`, `connected_at` | a browser node's connect | stats, for the count of tabs | `internal/store/store.go:87-92`, `internal/store/store.go:1895`, `internal/gateway/api.go:1469` |
| `mcp_counts` | UTC day, tool and keyed flag | `day`, `tool`, `keyed`, `calls` (counts only) | each `/mcp` directory tool call | admin `mcp-counts` | `internal/store/store.go:93-98`, `internal/store/mcpcounts.go:17` |
| `exec_nodes` | Execution Node | `name`, `token_hash`, `created_at`, `disabled` | admin `add-node`, `disable-node` and `enable-node` | node hub, permission chain | `internal/store/store.go:99-102`, `internal/store/tools.go:50` |
| `plugins` | approved plugin | `name`, `manifest_json`, `sha256`, `approved_at`, `disabled` | admin `approve-plugin`, `disable-plugin` and `enable-plugin` | `/mcp` tool list, permission chain | `internal/store/store.go:103-105`, `internal/store/tools.go:117` |
| `plugin_nodes` | plugin and node pair | `plugin`, `node` | admin `bind-plugin` and `unbind-plugin`; a new approval with new hosts clears a plugin's rows | permission chain | `internal/store/store.go:106-107`, `internal/store/tools.go:117` |
| `tool_calls` | plugin tool call | `id`, `ts`, `node`, `tool`, `key_id`, `duration_ms`, `status` (`ok`, `tool_error`, `node_error`, `timeout` or `no_node`) | permission chain, after a passed call | admin `tool-calls` | `internal/store/store.go:108-112`, `internal/store/tools.go:186` |
| `tool_refusals` | key and chain step | `key_id`, `step` (`vouch`, `rate`, `schema` or `nsfc`), `n`, `last_at` | permission chain, at a refusal | admin `tool-refusals` | `internal/store/store.go:113-115`, `internal/store/tools.go:213` |
| `nsfc_refusals` | NSFC refusal | `key_id`, `at` | permission chain, at an NSFC refusal | the cool-down check (3 refusals in an hour) | `internal/store/store.go:116-119`, `internal/store/tools.go:213` |

- The ledger holds counts and timings; prompt and answer text stay out of every table (`internal/gateway/proxy.go:464`).
- The per-hop marks on `usage` count milliseconds. The gateway's count from the call's arrival: a slot granted (`queue_ms`, the queue wait with the checks before it), the request frame sent to the agent, the first body frame back, the first reasoning delta, the first content delta (the first answer word), and the last body frame back. A 2xx answer in one body has no deltas: its first byte stands in for the first reasoning and the first content, and `streamed` is 0. The agent's count from when its `req` frame arrived, on its own clock: the request sent to the engine, and the engine's first answer byte. An agent older than these marks sends none, and its columns stay empty. The store's ledger reads leave the marks out; `HopTimings` reads them for admin `timings`, and `BoxHealth` reads the queue and first content marks for the pool's ordering and admin `box-health` (ADR 0035, ADR 0054; `internal/store/hops.go`, `internal/store/health.go`, `internal/gateway/proxy.go`, `internal/gateway/admin_timings.go`).
- Columns added after the first schema (`invite`, `proof`, `confirm_hash`, `confirm_tries`, `location` and `referred_by` on `enrollments`, `note` on `keys`, `enrollment`, `location`, `title`, `referred_by`, `switched_off` and `health_since` on `boxes`, the media and per-hop columns, `box_fault` and `abandoned` on `usage`, `nodes_json` on `showcases`, `public_url` and `approved_id` on `gateway_invites`) are added at open when missing (`internal/store/store.go:125-141`).
- The schema declares no foreign keys. Enrollment confirm leaves `boxes.description` empty, and a box profile edit writes it (`internal/store/store.go:19-119`, `internal/store/store.go:820`, `internal/store/store.go:853`).
- Admin `release-name` deletes the box's `connections` rows, its `badge_awards` rows and its `box_online`, `box_offline` and `badge_awarded` events, revokes the vouches for and by the box, and keeps its `usage` rows in the ledger. We haven't found code that prunes `usage` or `relay_failures`, or code apart from `release-name` that prunes `connections` or `events` (`internal/store/store.go:1091-1121`, `internal/gateway/admin.go:38`).

## What the gateway holds in memory

These live inside the process and start empty after a restart.

| State | Holds | After a restart | Code |
|---|---|---|---|
| Card cache | each box's ledger totals, connection history, online flag and last-seen time | read again from the database on the next request | `internal/gateway/api.go:944-1032` |
| Stats cache | the marshalled `/api/stats` answer | computed again on the next request | `internal/gateway/api.go:106-113`, `internal/gateway/api.go:1405-1424` |
| Rate counters | admitted chat request times per key id, within 24 hours | every key's count starts at zero | `internal/gateway/proxy.go:74`, `internal/gateway/ratewindow.go:11-16`, `internal/gateway/proxy.go:226-235`, `internal/gateway/ratewindow.go:22-44` |
| Answer cap and thinking limit | the `max_tokens` and `thinking_tokens` settings as the proxy last read them, and when | read again from the database on the next request | `chatLimits`, `internal/gateway/proxy.go` |
| Leaderboard cache | the marshalled `/api/leaderboard` answer | computed again on the next request | `internal/gateway/leaderboard.go:79-93` |
| Co-Create rooms | up to 32 open rooms, 3 per key: each room's members and its last 80 messages, dropped once idle for 45 minutes | every room is gone; a room's messages are in no table | `internal/gateway/rooms.go:20-40` |
| Banter line | the mascot's latest line, kept 5 minutes | the line is gone | `internal/gateway/banter.go:10-16` |
| Browser nodes | each live browser tab's session and model | a tab connects again; the `browser_tabs` rows stay as a record | `internal/gateway/browser_node.go:299`, `internal/gateway/browser_node.go:380` |
| Replica cooldowns | per box and model, the rest a failing replica takes after a pool call's failure: 30 s, or the box's `Retry-After` in whole seconds on a 503 or 429, held between 30 s and 30 minutes | every replica is tried again | `internal/gateway/unified.go:53-147` |
| Box scores | each box, model and kind of work's faded sums and counts, its history, the calls of the last 7 days, and how far the ledger was read; and the finished book of scores and ranks the pool reads | read again from the whole ledger, in batches, at the start; until then every box holds its starting score | `internal/gateway/performance.go`, `internal/gateway/box_score.go` |
| Enrollment limits | per owner key, the uninvited starts in 24 hours; per client address, the failed uninvited starts in a minute | every count starts at zero | `internal/gateway/api.go:102-103`, `internal/gateway/api.go:121-124` |
| Hub box state | per box: the open line, the latest card and when it was set, the running count, the queue, the models the open line reports loaded, and whether the box is paused and until when | filled as each agent connects and sends its card and its `loaded` and `avail` frames; connection rows left open are closed at start | `internal/gateway/hub.go:86`, `internal/gateway/hub.go:89-100`, `internal/gateway/hub.go:122-125`, `internal/gateway/hub.go:330-368` |

Keys, box rows, settings and enrollments are read from the database on every request, so an admin change applies at once; the answer cap, the per-key call limits, `health_order` and `health_since` are the exceptions. The proxy reads the first two at most once in 2 seconds each, and the background read of the ledger takes the last two every 15 seconds, so a change to them applies within that time (`internal/gateway/box_health.go`, `internal/gateway/proxy.go:126-150`, `internal/gateway/proxy.go:284`, `internal/gateway/proxy.go:492`, `internal/gateway/api.go:465`, `internal/gateway/enroll.go:377`).

## Source of truth

- `cmd/ct-gateway/main.go`
- `internal/gateway/api.go`
- `internal/gateway/enroll.go`
- `internal/gateway/messenger.go`
- `internal/gateway/proxy.go`
- `internal/gateway/hub.go`
- `internal/gateway/avail.go`
- `internal/gateway/unified.go`
- `internal/gateway/box_health.go`
- `internal/gateway/box_score.go`
- `internal/gateway/performance.go`
- `internal/gateway/vouch.go`
- `internal/gateway/rooms.go`
- `internal/gateway/browser_node.go`
- `internal/gateway/admin.go`
- `internal/store/store.go`
- `web/web.go`
- `web/messenger.go`
- `deploy/Caddyfile`
- `deploy/ct-gateway.service`
- `deploy/admin.sh`
- `deploy/install.sh`
- `scripts/build.sh`

The rest of the set starts at [README.md](README.md), with the system context in [1-system-context.md](1-system-context.md) and how a change reaches production in [7-delivery-and-gates.md](7-delivery-and-gates.md).
