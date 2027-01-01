# Security, privacy and limits

Community Tokens, an initiative under the Economy of Wisdom Foundation, a not-for-profit society, carries each question from a key holder to a language model on a producer's own computer and carries the answer back. The central server checks keys, enforces limits and writes down counts, such as how many tokens (pieces of words) a call used; the text of questions and answers stays out of its database. The producer's computer does see that text, because the model that answers runs there, and the page where a consumer gets a key says so before it issues one.

The sections below give the detail: the trust boundaries, every secret, what is kept and what is left out, every limit, what a producer can see, and the hazards the code shows. Each fact names its file and line at commit `9517bad`. For the parts and how they connect, read [2-containers.md](2-containers.md); for one call end to end, [5-dynamic-chat-call.md](5-dynamic-chat-call.md); for how a computer joins, [5-dynamic-enrollment.md](5-dynamic-enrollment.md); for the server and its network, [4-deployment.md](4-deployment.md). The set starts at [README.md](README.md).

Words used on this page:

- **Producer**: a person who shares a computer's language model through `ct-agent`.
- **Consumer**: a person or program that calls a box with a key.
- **Box**: one enrolled computer, reached at `<box>.communitytokens.org`.
- **Gateway**: the `ct-gateway` server on AWS, behind Caddy. This page describes the hub. Another city's gateway has the same guards, keys of its own and a database of its own ([ADR 0062](../adr/0062-regional-gateways-from-one-set-of-scripts.md)); the Frankfurt and Singapore gateways run that way.
- **Operator**: the person who runs the gateway host and its admin commands.

## Trust boundaries

A trust boundary is the edge of what one party controls. The diagram shows four kinds: the open internet, the gateway host on AWS, each producer's computer, and the loopback address inside a computer (127.0.0.1), which only programs on that same computer can reach. Each arrow that crosses a frame names what it carries. Blue marks people, grey marks systems outside Community Tokens, and yellow marks stored data.

```mermaid
flowchart LR
  subgraph internet [The internet]
    consumer["Consumer<br/>program, dashboard or messenger<br/>holds a ctk_ key"]
    pbrowser["Producer's browser<br/>invite, browser secret, owner key"]
    operator["Operator computer<br/>SSH key, AWS and GitHub logins"]
    letsencrypt["Let's Encrypt"]
  end
  subgraph host [Gateway host: one EC2 t4g.small in ca-central-1]
    caddy["Caddy 2.11.9, user caddy<br/>TLS on ports 80 and 443<br/>log filter, no access log"]
    admincli["ct-gateway admin<br/>run as user ct"]
    subgraph hostloop [Host loopback 127.0.0.1]
      publistener["ct-gateway public listener<br/>127.0.0.1:8080, user ct"]
      asklistener["ct-gateway internal listener<br/>127.0.0.1:8081, TLS ask"]
    end
    db[("SQLite /var/lib/ct/ct.db<br/>hashes, cards, counts")]
    backups[("Backups<br/>/var/lib/ct/backups")]
    caddydata[("Caddy data /var/lib/caddy<br/>TLS private keys")]
  end
  subgraph producer [Each producer computer]
    agent["ct-agent run<br/>dials out, opens no listening socket"]
    agentcfg[("~/.communitytokens/config.json<br/>mode 0600, holds the box token")]
    subgraph prodloop [Producer loopback]
      engine["Ollama 127.0.0.1:11434, LM Studio :1234,<br/>vLLM :8000 or llama-server :8080"]
    end
  end
  consumer -->|HTTPS 443, Bearer ctk_ key, request body| caddy
  pbrowser -->|HTTPS 443, invite, X-Browser-Secret, confirmation code| caddy
  agent -->|WSS 443 outbound, Bearer ctt_ box token, calls come back down| caddy
  operator -->|SSH 22 as ubuntu, pinned host key, sudo -u ct| admincli
  caddy -->|ACME, outbound| letsencrypt
  caddy -->|keeps certificates in| caddydata
  caddy -->|plain HTTP, every apex and box request| publistener
  caddy -->|GET /internal/tls-ask before a box certificate| asklistener
  publistener -->|SHA-256 hashes, cards, counts| db
  asklistener -->|box row lookup| db
  admincli -->|invites, disable, box off and on, release| db
  db -.->|copied before each deploy and rollback| backups
  agent -->|reads at start| agentcfg
  agent -->|plain HTTP, loopback dialer, no proxy, no redirects| engine
  classDef person fill:#e3eefc,stroke:#3b6db3,color:#1a1a1a
  classDef external fill:#eeeeee,stroke:#777777,color:#1a1a1a
  classDef store fill:#fdf1d6,stroke:#b8860b,color:#1a1a1a
  class consumer,pbrowser,operator person
  class letsencrypt,engine external
  class db,backups,caddydata,agentcfg store
```

What guards each crossing:

| Crossing | What guards it | Where in the code |
|---|---|---|
| Internet to gateway host | The security group opens TCP 80 and 443 to every address and TCP 22 to the operator's address. Caddy ends TLS with Let's Encrypt certificates, registered with no account email, and speaks HTTP/1.1 and HTTP/2. A box host gets a certificate only when the internal listener answers 200: the apex, www, `gateway`, the alias `vancouver.communitytokens.org`, or a name with a box row. | `deploy/aws/create-infra.sh:218-220`; `deploy/Caddyfile:7-19`; `internal/gateway/api.go:332-358` |
| Caddy to ct-gateway, over host loopback | The gateway listens on 127.0.0.1. Its systemd unit allows traffic to and from localhost alone and lets it bind TCP 8080 and 8081 alone. Caddy's certificate question goes to a separate listener, since Caddy's proxied requests also arrive from 127.0.0.1. | `deploy/ct-gateway.service:15`, `:58-63`; `internal/gateway/api.go:205-211` |
| Browser to gateway | Apex pages send a Content-Security-Policy that allows the site and the box hosts (the dashboard's also names up to 20 opted-in peer gateways, each at the address the hub's steward approved, whose public box lists its map reads with no key or cookie; the showcase's and those of the pages under `/showcase/` also let one address of our own, Box Fighters, show in a frame, ADR 0066, ADR 0077), grant no cross-origin reads except of the public list at `GET /api/boxes` (ADR 0060) and of the pool's `/v1` (ADR 0065), and accept state-changing POSTs as `application/json` alone (415 otherwise), which forces a preflight the apex never grants. The pool's `/v1`, on `gateway.<domain>` and the apex, answers any origin without browser credentials: a web app brings a key in a header. A box's own address allows the apex origin alone. | `internal/gateway/api.go:191-197`, `:303-306`, `:417-426`; `internal/gateway/proxy.go:241-246`; `serveUnified`, `internal/gateway/unified.go` |
| Page to Google Analytics, on a gateway whose operator set `analytics-id` (ADR 0087) | Google's script runs in `/_/visit` alone, a hidden frame that each page loads once it has finished loading. That document's own policy has `sandbox allow-scripts` without `allow-same-origin`, so the browser gives it an origin that nobody shares: it reaches neither the page, its address and its fields, nor a cookie or storage. It may load from and send to Google's tag and Analytics hosts alone, without the cookies that the browser holds for them. A frame that takes the focus, and with it the keyboard, is removed. The pages keep their policies, which allow no script and no connection of Google's. `web/visits.js` gives the frame, by `postMessage`, what "At Google Analytics" below lists. A browser with Global Privacy Control or Do Not Track gets no frame. | `web/visits.js`; `web/visits-frame.js`; `VisitFrame`, `web/visits.go`; `internal/gateway/visits.go` |
| Producer computer to internet | ct-agent opens no listening socket. It dials one WebSocket out to `wss://communitytokens.org/agent/connect` with the box token, and calls arrive back down that connection. | `internal/agent/agent.go:1318-1330`, `:1437-1453` |
| ct-agent to the engine, over producer loopback | The engine address must be a loopback IP, and the agent's HTTP client dials loopback IPs alone, with no proxy and no redirects. The agent takes the routes the gateway sends: the model list, chat completions, image generations, speech, transcriptions, videos and the video job status and content paths, and sends each to the engine path of the same name. A producer's `allow_endpoints` narrows these to the chosen kinds (chat, images, speech, transcriptions, videos), and a chat that carries `integrations` or `mcp_servers`, or tool fields when `--allow-tools` is off, gets a 400 from the agent. On Ollama, a chat for a model whose card turns thinking off goes to Ollama's own `/api/chat` with thinking off. On Ollama the agent also makes calls of its own, with model names and no prompt: `GET /api/ps` to read which models are loaded, and `POST /api/generate` with the keep-alive to load the first shared model at start, and again on a later connection that finds no model loaded, and to keep models loaded. | `internal/agent/agent.go:303-345`, `:1700-1721`; `internal/agent/ollama_native.go:779-787`, `:880`; `internal/agent/keepalive.go`; `internal/agent/warm.go` |
| A city's gateway to the hub (Frankfurt, Singapore) | `ct-beacon.service` dials out over HTTPS with a bearer token and signs each heartbeat with an Ed25519 key the hub pinned at enrollment; the hub refuses one more than 5 minutes off. The unit cannot see the database folder, listens on no port, and reaches no private or metadata address except loopback. The gateway's own unit still reaches loopback alone. | `deploy/ct-beacon.service`; `internal/gateway/beacon.go`; `internal/gateway/constellation.go` |
| Operator to DNS | A run for a city's gateway can write that gateway's two names alone. `create-infra.sh` reads the names out of each DNS change and refuses the change when one is another name, and `scripts/test/test_create_infra.sh` tests that the hub's two records stay as they were. | `deploy/aws/create-infra.sh:72-88`; `deploy/target.sh` |
| Operator to gateway host | SSH as `ubuntu` with a key passed by path, batch mode, the host key pinned in `deploy/aws/known_hosts`, and no agent forwarding. Admin commands run as user `ct`. | `deploy/deploy.sh:108-119`; `deploy/admin.sh:47-56` |
| Inside the gateway host | ct-gateway runs as user `ct`, with a read-only release and `/var/lib/ct` as its one writable path. Caddy runs as user `caddy`, with `CAP_NET_BIND_SERVICE` as its one capability. | `deploy/ct-gateway.service:13-25`; `deploy/caddy.service:12-13`, `:27-29` |

## Secrets

Every secret is random bytes from `crypto/rand`. Most are written in lowercase base32 behind a prefix that secret scanners recognize (`internal/gateway/api.go:374-394`); the confirmation code uses six Crockford base32 characters (`internal/gateway/enroll.go:47-66`). The gateway stores each one as a hex SHA-256 hash and checks a presented secret by hashing it (`internal/gateway/hub.go:131-135`, `internal/gateway/api.go:403-409`). Examples write a key as `ctk_your_key`.

### Secrets of the service

| Secret | Prefix and form | Who holds it | Where it is stored | How it is checked | Lifetime | Where in the code |
|---|---|---|---|---|---|---|
| Producer invite | `cti_` and 52 characters (32 random bytes) | The operator, who prints it once with `ct-gateway admin invite NOTE`; the producer pastes it into the page's invite field, which is masked like a password until the producer presses Show | `invites.code` holds its SHA-256, beside a note saying who it is for | Its hash is looked up at start; refused once `used_at` is set. Required for brand-new boxes and box-token re-enrollment; skipped when re-enrolling an existing, enabled box with its enabled owner key alone | Until a Confirm uses it. One invite can start several enrollments, and the first Confirm wins. We haven't found an expiry time for these invites. | `internal/gateway/admin.go:90-101`; `internal/gateway/enroll.go`; `internal/store/store.go` |
| Owner's invite | the same form | The owner who made it, whose answer shows it once, and whoever they send it to. It travels in a link after the `#`, which a browser sends to no server; a script on the page can read it | `owner_invites.code` holds its SHA-256, beside the box that made it. The log names it by the first 12 digits of that hash | Its hash is looked up at start and again in Confirm's transaction. It makes a new box alone, and opens no disabled box and no disabled key | One new box, within 30 days. The owner takes it back; `void-invites`, `invites-off --branch`, `disable-box`, `rotate-owner-key`, `release-name` and a leave end it; it brings nobody while its owner key is disabled; `owner-invites 0` stops them all (ADR 0086) | `internal/gateway/invites.go`; `internal/store/invites.go` |
| Enrollment code | 52 characters, no prefix | The producer's browser page, and the install command in the producer's terminal; ct-agent takes it as an argument | `enrollments.code` holds its SHA-256 | Its hash is looked up; it travels in a JSON body or the `X-Enroll-Code` header, and a `?code=` in a URL gets 400 | 10 minutes from start to Confirm, and redeem does not extend it. Confirm moves its expiry to 10 minutes after Confirm, and until then the code, with the redeem secret, collects the box token, so a code can be in use for up to about 20 minutes after start. Once the box token is collected, the token poll answers 410. | `internal/gateway/api.go:36`; `internal/gateway/enroll.go:285-289`, `:300-319`, `:391-400`, `:492`, `:522-550`; `internal/store/store.go:843-846`, `:860` |
| Browser secret | `cts_` and 52 characters | The page that started the enrollment, in script memory | `enrollments.browser_secret_hash` | Constant-time comparison of hashes (`secretOK`) on status and confirm | Lives with its enrollment | `internal/gateway/api.go:410-415`; `internal/gateway/enroll.go:285`, `:412-415`, `:447-450` |
| Redeem secret | `cts_` and 52 characters | ct-agent, in memory during `enroll` | `enrollments.redeem_secret_hash` | `secretOK` on each token poll, sent as `X-Redeem-Secret` | Until the box token is collected or the enrollment expires | `internal/gateway/enroll.go:369-370`, `:532-535`; `internal/agent/agent.go:815-821`, `:932` |
| Presence pass | `cts_`, then a MAC, its end, the browser's random name and the box's name, in base32 | The browser of an owner who shares their own status, in `localStorage` under `ct.presence.v1`, and under `ct.presence.kept.v1` while the owner is offline | Nowhere: the MAC's key is the stored hash of the box's owner key | `hmac.Equal` on each renewal, against the box and its owner key as they stand | 90 days from the last visit, since a pass that still holds gives a fresh one (ADR 0104), or until the box gets a new owner key, is released or is disabled; Sign out removes it from the browser | `internal/gateway/presence.go`; `web/presence.js` |
| Confirmation code | 6 Crockford base32 characters (30 random bits), printed `XXX-XXX` | ct-agent prints it in the producer's terminal; the producer types it on the page | `enrollments.confirm_hash` | `secretOK` at Confirm; the fifth wrong code expires the enrollment | Inside the enrollment's 10 minutes | `internal/gateway/enroll.go:47-66`, `:462-481` |
| Box token | `ctt_` and 52 characters | ct-agent, in `~/.communitytokens/config.json` with mode 0600; after `enroll --no-save-token`, the program that supervises ct-agent, which hands it to `run` through standard input or an inherited descriptor (ADR 0021) | `boxes.token_hash` and `enrollments.box_token_hash` | Its hash is looked up on `/agent/connect`; a disabled box gets 403; the heartbeat re-reads the box row every 15 s and closes a connection whose token hash changed | Handed out once, within 10 minutes of Confirm; holds until the box is enrolled again or its name released | `internal/gateway/enroll.go:507-550`; `internal/gateway/hub.go:427-439`, `:480`, `:529-534`; `internal/agent/agent.go:79-93`, `:131-137`, `:1082-1093` |
| Owner key | `ctk_` and 32 characters (20 random bytes) | The producer; Confirm shows it once, masked behind Show, and `ct-gateway admin rotate-owner-key` prints a replacement once | `keys.hash`, with `owner_box` set to the box | Its hash is looked up on every box API call and vouch request, and a disabled key gets 401; on its own box it puts calls ahead of consumers in the queue | Kept across re-enrollment; `admin rotate-owner-key` mints a new one and disables the old one (leaving `owner_box` set so prior self-calls stay excluded from consumer totals); `disable-key` turns it off and `enable-key` back on, except a key that a rotation retired, while its box stands (ADR 0047); after `release-name` or `ct-agent leave` it works as an ordinary key. With the box token it takes the box off the network (ADR 0069). It makes invites for new boxes and takes them back (ADR 0086) | `internal/gateway/enroll.go:488-492`, `:514-519`; `internal/gateway/admin.go:232-248`; `internal/gateway/vouch.go:90-100`; `internal/gateway/proxy.go:263-270`, `:351`; `internal/store/store.go:925-949`, `:1029-1061`, `:1081` |
| Consumer key (developer) | `ctk_` and 32 characters (20 random bytes) | The consumer; `POST /api/keys` (without `"session": true`) shows it once, masked behind Show | `keys.hash`, with `owner_box` empty and `expires_at` NULL | The same lookup as the owner key | Permanent until `disable-key`; `enable-key` turns it back on | `internal/gateway/api.go`; `internal/gateway/proxy.go`; `internal/gateway/admin.go` |
| Consumer key (browser session) | `ctk_` and 32 characters (20 random bytes) | The browser on `/messenger`: `POST /api/keys` with `{"accept": true, "session": true}` returns `expires_at` (RFC3339 UTC), stays out of URL fragments, and is optionally remembered in `localStorage` (`ct.messenger.session.v1`, checked by default with a shared-device warning and a Forget session button, ADR 0041); unchecking Remember keeps it in page memory alone | `keys.hash`, with `owner_box` empty and `expires_at` set to 24 hours after creation | Every `KeyByHash` lookup checks `expires_at`; an expired key gets 401 `session ended: get a new key` (and fails owner-key enrollment proof) | 24 hours from creation, or earlier via `disable-key` | `internal/gateway/api.go`; `internal/gateway/proxy.go`; `internal/gateway/unified.go`; `internal/gateway/browser_node.go`; `internal/gateway/enroll.go`; `internal/gateway/vouch.go`; `internal/gateway/mcp_guard.go`; `internal/store/store.go`; `web/chat/messenger.js` |

### Identifiers

These name things and open nothing.

| Identifier | Form | Who sees it | Where in the code |
|---|---|---|---|
| Key label | the 6 characters after `ctk_` | public, in the ledger's Key column; `GET /api/vouches` answers anyone who names a label with the boxes (and `steward`) that vouched for its key, which links the label to those boxes | `internal/gateway/api.go:396-399`, `:1056`, `:1101`; `internal/gateway/vouch.go:295-314` |
| Key id | `key_` and 16 characters | the operator, and the key holder in the key response; the gateway log names the owner key id at Confirm | `internal/gateway/api.go:401`, `:511`; `internal/gateway/enroll.go:510` |
| Usage id | 32 hex characters | public, in the ledger | `internal/gateway/proxy.go:943-947` |
| Machine id | SHA-256 of chip, memory and operating system family | stored, shown nowhere | `internal/gateway/enroll.go:99-115` |

### Operator and host secrets

| Secret | Who holds it | Where it is kept | How it is used | Lifetime | Where in the code |
|---|---|---|---|---|---|
| SSH private key | The operator | `~/.ssh/id_rsa` or `$CT_SSH_KEY` on the operator's computer | Passed by path to ssh and scp with `IdentitiesOnly=yes` and `BatchMode=yes`, no agent forwarding | The operator's existing key; `create-infra.sh` imports its public half once | `deploy/deploy.sh:108-119`; `deploy/admin.sh:53-56`; `deploy/aws/create-infra.sh:158`, `:196-199` |
| AWS credentials | The operator | AWS CLI profile `communitytokens` | `create-infra.sh` creates the instance, address, security group and DNS records | Outside this code | `deploy/aws/create-infra.sh:8-9` |
| GitHub login | The operator | `gh`'s own store | Two read-only GETs in the release gate | Outside this code | `deploy/deploy.sh:216`, `:237` |
| GitHub workflow token | GitHub Actions | `github.token` | The nightly `smoke-issue` job | Outside this code | `.github/workflows/nightly.yml:226` |
| The server's instance role | The gateway host, once `create-backup.sh` has run | AWS hands out short-lived credentials at the instance metadata address; the nightly copy reads them for each run and passes them to curl on standard input | May only add copies under `db/` of the gateway's own bucket. `ct-gateway` cannot reach the metadata address, since its unit allows localhost alone | Hours, renewed by AWS | `deploy/ct-backup.sh:98-120`; `deploy/aws/create-backup.sh:212-242`; `deploy/ct-gateway.service:57-60` |
| The heartbeat's signing key and its `ctg_` token | A gateway other than the hub, once enrolled there | `/var/lib/ct-beacon/constellation-beacon.json`, mode 0600 in a folder of `ct` with mode 0700; the hub keeps the public key and the token's SHA-256 | Signs and sends the counts in each heartbeat | Until `beacon leave --remove`, or `admin remove-gateway` at the hub | `internal/gateway/beacon.go`; `deploy/ct-beacon.service` |
| TLS private keys and the ACME account key | Caddy | `/var/lib/caddy`, user caddy, mode 0700 | Caddy's own store | The nightly smoke job fails when the apex certificate has 14 days or fewer left | `deploy/caddy.service:22-23`; `deploy/remote.sh:329`; `check.sh:94`, `:823-846` |
| The database and its backups | The gateway host | `/var/lib/ct/ct.db` and `/var/lib/ct/backups/*.db`; folders owned by `ct` with mode 0700, backups 0600 | Hold the hashes above, client addresses and cards | Backups: the newest 20 after each healthy deploy. Nightly copies in S3, once a bucket is set up: 35 days, and each month's first for 400 (ADR 0061) | `deploy/remote.sh:60-64`, `:328`, `:384-386`, `:473-478` |

## What is stored

### About consumers

| Kept | Holds | Who can see it | Where in the code |
|---|---|---|---|
| `keys.hash` | SHA-256 of the key | the gateway, to check calls | `internal/store/store.go:39-42`; `internal/gateway/api.go:501` |
| `keys.id`, `keys.label` | the key id and the 6-character label | the label is public in the ledger; the id goes to the operator and the key holder | `internal/gateway/api.go:399-401` |
| `keys.ip` | the client address when the key was issued: the last `X-Forwarded-For` entry, the one Caddy appended | the operator; it feeds the per-address key limit. The store blanks it once the key is an hour old (`KeyRateWindow`, the window the limit counts over): each key issued blanks the addresses of keys created an hour or more before, and each opening of the database, by the serving gateway at start or by an admin command, does the same, so no address outlives its use by more than the time until the next issue or start | `internal/gateway/api.go:361-378`, `:501-502`; `internal/store/store.go:202-206`, `:880-892`, `:906-908` |
| `keys.note` | the consumer's own label for the key, up to 64 characters | the operator; left off every public page | `internal/store/store.go:129`; `internal/gateway/api.go:449-455`, `:501` |
| `keys.created_at`, `keys.expires_at`, `keys.disabled` | when the key was issued, when a 24-hour browser session key expires (NULL for permanent developer and owner keys), and whether the operator turned it off | the operator | `internal/store/store.go` |
| One `usage` row per recorded call | arrival time, box, key id, model, prompt and completion token counts from the engine's report, time to first token, duration, status; and the call's per-hop marks in milliseconds: a slot granted, the frame sent to the agent, the first byte back, the first reasoning delta, the first content delta, the last byte back, whether the answer streamed, and the agent's own times to its engine request and the engine's first answer byte; and `box_fault` and `abandoned`, whether the call failed through the box or the caller left a chat after a long wait with no answer, and `work`, the kind of work it asked for by its endpoint, and `arm` and `answer_begun`, which of two orders an `auto` chat had during a test of the pool's order and whether an answer had begun | public in the ledger, with the key label in place of the key id, except that the rows and totals of a disabled box are left out; a token count outside 0 to 10,000,000 is stored as empty; the activity journal's call events show the box, its location, the model, token counts, tokens per second and status, with no key label or key id. The per-hop marks are the operator's: `ct-gateway admin timings` reads them, and `/api/ledger`, `/api/activity`, `/api/boxes`, the MCP ledger tool and the dashboard carry none of them (ADR 0035). `box_fault` and `abandoned` are the operator's too: the pool's ordering and `ct-gateway admin box-health` read them (ADR 0054). So are `arm` and `answer_begun`: the test's own order and `ct-gateway admin pool-trial` read them (ADR 0106). A box's owner sees figures and a score made from its own rows' faults, abandoned chats, times and token counts, with a position and a count, at `GET /api/boxes/{name}/performance`; the operator sees every box's with `ct-gateway admin performance` (ADR 0056). Two public badges, Speed Tuner and Clean Streak, rest on these times and faults, and show when they were awarded, with no figure: the day beside the badge, the moment in the API and Recent Activity (ADR 0059). `GET /api/pool/order` gives any key a drawn order of boxes and no score; many draws let a key estimate the weights behind it, within its call limits (ADR 0058). An agent mark outside 0 to the call's duration is stored as empty | `internal/gateway/proxy.go:464-484`, `:771-808`, `:818-838`; `internal/gateway/api.go:1051-1067`, `:1101`, `:1519-1526`; `internal/store/store.go:511-532`, `:1239-1243`; `internal/store/hops.go`; `internal/gateway/admin_timings.go` |
| One `video_jobs` row per video job | the engine's id for the job, the box, the model, the key id, the time and whether a failed download has been counted; no prompt and no file. A row goes 30 days after the job was made, when the next job is recorded. One older than its box answers no read and goes when the gateway starts | the gateway, to answer the job's reads; no page and no command shows it | `internal/store/video_jobs.go` |
| One `relay_failures` row per failed try the pool covered on another box | the call's arrival time, the box, the model, the kind of work and its place among the journal's calls, with no key | the operator, through `ct-gateway admin box-health` (ADR 0054) and `admin performance`; the box's owner, in the count of its failed calls (ADR 0056) | `internal/store/health.go`; `internal/gateway/unified.go` |
| A `key_issued` event | the time alone, with neither key id nor label | public as the day's count | `internal/store/store.go:918`; `internal/gateway/api.go:1443-1446`, `:1502-1505` |

### About producers

| Kept | Holds | Who can see it | Where in the code |
|---|---|---|---|
| `invites.note` | who the invite is for | the operator | `internal/gateway/admin.go:92-103` |
| `boxes.referred_by`, `owner_invites` | which box's owner invited which box, and when | the inviter reads whom they brought and when each first answered a call for another key; the new box's owner reads who invited them; the operator reads all with `admin invite-tree`. It stays when a box leaves. The public routes leave it out: a badge says how many came and names none. Its date can hint at a pair (ADR 0086) | `internal/gateway/invites.go`; `internal/store/invites.go` |
| `boxes.name`, `display_name`, `location`, `description` | what the producer declared; the description is their answer to "Why do you share it?" (ADR 0100) | public on the card | `internal/store/store.go:30-34`, `:130-132` |
| `boxes.created_at` | when the box first joined | public as `enrolled_at`, on the card and on a founding player's row of the leaderboard | `internal/gateway/api.go`; `internal/gateway/leaderboard.go` |
| `boxes.feature_off`, `hero_days` | whether the steward took the box off the front page, and the days it was hero of the day | `/api/heroes` gives the day's hero with its name, place, kind, line and the date it joined, and each other computer's kind and line, with no chip, GPU or memory, and without the place when the name tells of a chip; a box taken off is missing from it (ADR 0083). Past days go to the operator alone, in the database | `internal/gateway/heroes.go`; `internal/store/heroes.go` |
| `boxes.card_json`, `enrollments.machine_json` | the card the agent sends: hostname, hardware, engine name, version and address, models, agent version, and the sharing hours with the computer's time zone when the producer set some | the public card shows hardware, engine name and version, models, agent version, and the hours with the time zone, whose name tells the region (ADR 0026); a row of the leaderboard repeats the system and the GPU; the hostname, engine address and the ThinkOff and ThinkSwitch settings stay off it; during enrollment the page holding the browser secret sees the hostname. The hub holds memory above 16,384 GB and GPU cores above 1,024 to 0 before it stores a card, drops a later `hello` that arrives within 10 s of the box's last card, and cuts a card to 64 KiB (ADR 0110). `machine_json` goes a day after its enrollment ended; a confirmed one keeps the hardware, for the dates of the badges | `internal/proto/frame.go:110-158`; `internal/gateway/api.go:514-534`; `internal/gateway/enroll.go:402-432` |
| `boxes.machine_id` | SHA-256 of chip, memory and operating system family | shown nowhere | `internal/gateway/enroll.go:99-115` |
| `boxes.computer_id` | a hash of the computer the box's agent runs on: HMAC-SHA256 keyed by the operating system's machine id, over the gateway's address, so the machine id stays on the computer and another gateway gets another value. Empty when the agent sent none: an older agent, one in a container it recognizes, or one that found no usable machine id | shown nowhere: `/api/stats` counts the hardware of boxes that share it once, and no API answer, MCP tool, activity event or log line carries it. A reader who adds up the public cards can tell from lower totals that some boxes share a computer. Each connection sets it anew, a new enrollment clears it, and it goes with the box's row when the box is released or leaves; an earlier nightly backup keeps it up to 407 days ([ADR 0076](../adr/0076-the-totals-count-each-computer-once-by-a-hashed-id.md)) | `internal/agent/computer.go`; `internal/hw/machineid.go`; `internal/gateway/hub.go` (`setComputer`); `internal/store/store.go` (`SetBoxComputer`) |
| The loaded report, in the hub's memory alone | the shared models the box's engine has loaded, from the agent's latest `loaded` frame on its open connection; cut to the names on the card, and dropped when the connection ends | shown nowhere: the router picks the model for `auto` by it. The public card, `/_/status`, `/api/stats`, the leaderboard, the activity journal, the ledger, the model lists and the MCP directory tools leave it out, since it would tell anyone when a box was last used. A caller of `auto` sees in `X-CT-Model` which model the call ran (ADR 0034) | `internal/gateway/hub.go:91-95`, `:326-364`; `internal/gateway/unified.go:130-241`; `internal/gateway/loaded_test.go` |
| The owner key row | the owner key's hash, id and the producer's client address at Confirm | the operator | `internal/gateway/enroll.go:488-492` |
| `boxes.token_hash` | SHA-256 of the current box token | the gateway, to check the agent | `internal/store/store.go:32`; `internal/gateway/hub.go:425-436` |
| `connections`, and `last_disconnect` on `boxes` | each time a box began or stopped serving, and when its connection last ended | public as hours online and last seen; the activity journal serves online and offline events for 24 hours | `internal/store/store.go:37-38`; `internal/gateway/api.go:1498-1500` |
| On the producer's own computer | `~/.communitytokens/config.json` (server, box, box token, models or `share_all`, engine address, and the producer controls `allow_tools`, `allow_endpoints` and `vouched_only`), `config.json.lock` with the run's process id and box, `config.json.update.lock`, which holds no data and serializes configuration saves, and the agent binary with `SHA256SUMS` in `~/.communitytokens/bin` | the producer | `internal/agent/agent.go:79-90`; `internal/agent/lock_unix.go` (`lockUpdate`); `deploy/install.sh:168-206` |

### About vouches

[8-peer-vouching.md](8-peer-vouching.md) describes how vouches are given and checked.

| Kept | Holds | Who can see it | Where in the code |
|---|---|---|---|
| `vouches` | one row per subject and voucher: the subject's type (`box` or `key`), the subject (a box name or a key id), the voucher (a box name or `steward`), the time of the latest vouch, and a revoke time only while that vouch stays revoked, since a new vouch clears it | a box's count of active vouches is public on its card as `vouches`. `GET /api/vouches` answers anyone who names a box, or a key by its label or id, with the box names (and `steward`) whose vouches count, so a key's public label links to the boxes that vouched for it. That answer, and the answers to `POST /api/vouches` and `POST /api/vouches/revoke`, name the subject as the caller sent it: a caller who sent a label gets the label back. `GET /api/vouches/mine` answers only the holder of a box's owner key, with the vouches that box gave that stand, each subject as a box name or a key's label and never a key id. The operator reads the whole table in the database | `internal/store/store.go:63-70`; `internal/store/vouches.go:44-153`; `internal/gateway/vouch.go:17-275`; `internal/gateway/api.go:149-152` |

### About makers on the showcase

[ADR 0078](../adr/0078-makers-send-a-link-and-the-steward-decides.md) records how an entry gets onto the showcase, and [ADR 0088](../adr/0088-the-showcase-takes-every-kind-of-creative-work.md) which kinds there are. The hub alone takes entries: its unit passes `--showcase-entries`, and `deploy.sh` takes the flag out for every other gateway.

| Kept | Holds | Who can see it | Where in the code |
|---|---|---|---|
| `showcase_entries`, the maker's words | category, title, line, address, the links to a trailer and a shop, who made it, what they created it with, how it was made, and whether it costs money | public once approved, on the shelf, the entry's page and its premiere (the public list leaves out how it was made); before that the operator, and the maker with the same key | `internal/gateway/entries.go`; `internal/gateway/showcase_entry.go`; `internal/gateway/premiere.go`; `internal/store/entries.go` |
| `showcase_entries.cover` | the picture that the gateway drew from the one sent, with none of the original's metadata; the file that was sent is not kept | as the words above | `internal/gateway/entry_cover.go` |
| `showcase_entries.key_id` | which key sent the version | the operator, with the key's label, through `ct-gateway admin showcase-queue` | `internal/gateway/admin_entries.go` |
| `showcase_entries.ip` | the client address the version came from, for the limit on what waits from one address | the operator alone, in the database; the queue, the public list and the maker's own list leave it out. It goes when the version is decided, replaced or removed; after the steward's decision Undo keeps it for 30 minutes | `internal/store/entries.go` |
| State, reason and times | what the steward decided, why and when | the maker, with the same key, and the operator; the public list has the time of approval | `internal/gateway/entries.go` |

A version that its maker changes or takes down loses its picture at once. One that the steward declines, takes down or replaces keeps it for 30 minutes, the time in which the decision can be taken back (`showcase_undo_rows`, ADR 0090). The text goes 30 days later. The row stays with its name, key id, state and times, which keeps the name with its first key. SQLite's `secure_delete` writes zeros over what a row drops (`Open`, `internal/store/store.go`), so a backup taken afterwards holds none of it. Copies in the earlier nightly backups last up to 407 days (ADR 0061). The log line for a version holds its revision and its state, and the number of the passkey that decided it.

[ADR 0090](../adr/0090-the-steward-decides-at-a-desk-behind-a-passkey.md) records the steward's desk and the mails. A mail holds the title, the line, the maker's name, the address and the links to a trailer and a shop, with each link in them broken. It waits in `/var/lib/ct-alert/out` for at most three days, goes to AWS SNS, and from there to the steward's mailbox. The steward's address lives at AWS alone. A thief of a mail can read those words; the link in it opens a page that asks for a passkey, and the one that SNS adds ends nothing once the subscription is confirmed with a signature (`create-alerts.sh --confirm`).

### Requests for an invite

[ADR 0099](../adr/0099-a-request-for-an-invite-is-one-mail-and-one-press.md) records the form on the landing page. A request goes into one mail to the steward: no row and no log line holds any of it. The mail waits in `/var/lib/ct-alert/out` like those about the Showcase. Its link has the name, the address and the box name behind a `#`, which a browser sends to no server. When the steward presses "Make the invite", the desk sends the name alone, and it becomes the invite's note (`invites.note`). The limits hold network addresses and hashes of requests in memory for 24 hours (`internal/gateway/invite_requests.go`).

### In Co-Create rooms

[ADR 0032](../adr/0032-co-create-rooms-take-a-key.md) records what a room holds and why.

| Kept | Holds | Who can see it | Where in the code |
|---|---|---|---|
| A room, in gateway memory | the code, the title, the id of the key that opened it, a 16-byte random salt, up to 32 members as `Name #tag`, and the last 80 messages, each with its author, kind, text, box, model, tag and time | anyone with the code reads the title, members and messages through `GET /api/rooms/{code}` and its stream; the opener's key id and the salt go in no answer. A room closes after 45 minutes without a post, a restart drops every room, and SQLite and the logs hold none of it | `internal/gateway/rooms.go` |
| A message's tag | 5 lowercase base32 characters of SHA-256 of the room's salt and the poster's key id | anyone with the code; one key's tag differs from room to room and shares nothing with the key's ledger label | `internal/gateway/rooms.go` |
| The post gap | each key id that has posted, with the time of its last post, until the first post on the gateway 400 ms or more after it | the gateway | `internal/gateway/rooms.go` |
| The room read limits | each client address that read a room, with the times of its reads in the last minute and the number of streams it holds open. The times go within two minutes while rooms are being read, and otherwise at the next room read; the number goes when its last stream ends; a restart drops both, and SQLite and the logs hold neither | the gateway | `internal/gateway/rooms.go`; `internal/gateway/ratewindow.go` |

### At Google Analytics

The setting `analytics_id` is empty on a new gateway, and then no page has the script or the frame. While it holds an ID, Google receives the following for each page, and the gateway itself keeps none of it ([ADR 0087](../adr/0087-google-analytics-counts-visits-from-a-sealed-frame.md)).

| Sent | Holds | Left out |
|---|---|---|
| The page | its public address and its title, both as the gateway wrote them into the page for shared links; the name of a box or of a showcase entry is part of the address. A Hero Profile is titled "Hero Profile", without the display name that the owner typed. A hero address with a name that no listed box has counts as `/hero` | the query, the part after `#`, and what the visitor typed |
| The way here | the origin of the site that led here; `utm_source`, `utm_medium` and `utm_campaign` when each is a short plain word; `came_by_invite` when `web/invite-link.js` says that an invite link led here | the page on that site; the invite; a word that looks like a key or a code |
| The visit | a random number and its start, which join the pages of the site that one tab opens one after another | any number that outlives the tab |
| Steps | names from the list `EVENTS` in `web/visits.js`, such as `share_command_shown` and `key_made` | which key, box, computer or game |
| What the browser sends by itself | the network address, from which Google works out the country and the city, browser, system, language and screen size | cookies, those that the browser holds from Google's own sites included (the frame is `credentialless` and has `Cross-Origin-Embedder-Policy: credentialless`); features for advertisers and Google signals are off |

The random number stays in the page's memory. When the tab moves to another page of the same address, it crosses in the tab's own name (`window.name`), and the next page takes it out at once. A link to another site empties the name first (`TestVisitOverPages`, `test/browser/visits_test.go`).

### What stays out of storage

| Left out | What the code does | Where in the code |
|---|---|---|
| Prompt and answer text | The ledger row holds counts and timings. While a response runs, the gateway's meter holds a non-streamed answer of up to 1 MiB, or a partial stream line, in memory to read the usage report and whether the answer carried reasoning, and the unified route holds one stream line of up to 8 MiB to add the `communitytokens` object; the ledger keeps the two token counts, the first-token time and the times of the first reasoning and first content deltas from it. The agent's `end` frame carries two times and no text, and its timer holds times alone. | `internal/gateway/proxy.go:464-484`, `:655-769`, `:818-941`; `internal/agent/timing.go:13-22`, `:86-99` |
| The consumer's key, key id, address and headers, on the way to the producer | The `req` frame carries the shaped body and a fixed `Content-Type` header. | `internal/gateway/proxy.go:404-405`; `internal/gateway/hub.go:685` |
| Secrets in clear | Every secret is stored as hex SHA-256. | `internal/gateway/hub.go:131-135` |
| Access logs | Caddy keeps none, and its log filter deletes `Authorization`, `X-Browser-Secret`, `X-Redeem-Secret`, `X-Enroll-Code` and the `code` query parameter from the lines it writes. The gateway's own log lines carry box names, the owner key id at Confirm, the public label of a key that meets the limits on video reads, and errors. | `deploy/Caddyfile:21-35`; `internal/gateway/enroll.go:510`; `internal/gateway/hub.go:478`, `:495`, `internal/gateway/wsconn.go:186-190` |
| Browser storage | `web/visits.js`, which counts visits, stores nothing (ADR 0087). Landing, dashboard, badges, donate, leaderboard, showcase, hero, and security pages keep all keys in script memory and fail tests on `localStorage`, `sessionStorage`, `indexedDB`, or `document.cookie`. Messenger keeps permanent developer keys, `#k=` hand-off keys, and owner keys out of storage, and restricts `localStorage` to one isolated helper storing optional 24-hour session keys (`{ key, expires_at }`) under `ct.messenger.session.v1` (ADR 0041). `web/presence.js`, which every page loads, keeps the presence pass and the time of the last input for an owner who is signed in (`ct.presence.v1`, `ct.presence.kept.v1`, `ct.presence.input.v1`, ADR 0070, ADR 0104). The showcase keeps one mark, that the visitor paused the motion (`ct.showcase.paused.v1`, ADR 0077). Its form for makers keeps the key in one variable, and clears it when the page goes away (`TestAddScript`, `web/showcase_add_test.go`). | `web/web_test.go:126-162`; `web/messenger_test.go:122-210`; `web/presence_test.go`; `TestShowcaseRemembersPause`, `web/showcase_page_test.go` |
| When a person was here | An owner's own status is `online` or `away`, public once the owner goes online in a browser (ADR 0070). It is in gateway memory alone and gone 3 minutes after the last renewal: no table, event or log line holds it, the answers give no time of it, and the network report leaves it out. | `internal/gateway/presence.go`; `web/dashboard.js` |
| Text in the agent's output | ct-agent prints the status, token counts and seconds for each request. | `internal/agent/agent.go:1965`; `internal/agent/ollama_native.go:887-894` |

## Limits

### Calls to a box (gateway proxy)

| Limit | Value | Enforced by | Where in the code |
|---|---|---|---|
| Chat calls per key, rolling minute | 120 by default (`rate_limit_per_minute` setting; `ct-gateway admin rate-limit PER_MIN PER_DAY` changes both live within 2 s, `--clear` restores defaults); 429 "rate limit" past it | gateway memory, per key id | `internal/gateway/proxy.go` |
| Chat calls per key, rolling 24 hours | 2000 by default (`rate_limit_per_day` setting; tunable via `ct-gateway admin rate-limit`) | gateway memory, per key id | `internal/gateway/proxy.go` |
| One key's own call limits | none by default. `ct-gateway admin rate-limit --key ID PER_MIN PER_DAY --for DURATION` gives one key, by id or ledger label, its own pair in place of the two rows above, in the same ranges, above or below them, until an end time 1 minute to 30 days away. From the end time on, the key gets the gateway-wide pair again, and `--key ID --clear` ends it early. A key's own pair applies within 2 s of the command; one key's count still covers every box and the unified address. `rate-limit --show` prints the stored gateway-wide pair, the pair in force and each key's own pair with its end time, and changes no row. `/api/site` reports the gateway-wide pair alone (ADR 0048) | the `key_rate_limits` table, read with the settings at most once in 2 s; the counts in gateway memory, per key id | `internal/gateway/proxy.go`; `internal/gateway/admin_rate_limit.go`; `internal/store/keylimits.go` |

One count per key covers chat calls to a box, to the pool at `gateway.<domain>`, to a shared browser tab through `/api/browser-nodes/{id}/v1/chat/completions`, and plugin tool calls (`internal/gateway/proxy.go:273`, `internal/gateway/unified.go:229`, `internal/gateway/browser_node.go:797`, `internal/gateway/toolchain.go:261`).
| Write to the consumer | 30 s for each write and flush of a relayed answer; a consumer who stops reading fails the write, the call ends as a departure (status 499) and the slot frees | the proxy's `Proxy.WriteTimeout` | `consumerWriter`, `internal/gateway/proxy.go` |
| Model list calls | uncounted; answered from the card without a slot | gateway proxy | `internal/gateway/proxy.go:272`, `:321-323` |
| Reads of a video job | the key that made the job and the box's owner key, on the box's address and the pool's; 404 `unknown video job` to any other key, for a job the gateway did not give out, and from 30 days after it was made. In any minute a key has 600 status reads and 60 downloads, and in any 24 hours 1,000 downloads, apart from its call limits; past them 429 with `Retry-After`. 4 of a key's reads run at once, and up to 20 more wait up to 90 s; past that 429 with `Retry-After`. A read that the gateway or the box refuses, or that finds its box offline or full, writes no ledger row, and of one job's downloads that failed through the box the first alone writes one. A key that meets its limits has one log line in any minute, with its public label (ADR 0111) | the `video_jobs` table; the counts in gateway memory, per key id | `internal/gateway/video_reads.go`; `internal/store/video_jobs.go` |
| Routes on a box host | `POST` of `/v1/chat/completions`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` and `/v1/videos`, `GET` of a video job's status and content paths, and `GET /v1/models` go to the proxy. `GET` or `HEAD` of `/` and of paths under `/_/` serve the messenger: the page and its files, `/_/status` (the box's name, display name, status, slots, calls running, queue, answer cap and models) and `/_/site` (the donate link and the answer cap). `OPTIONS` gets 204 for the browser's preflight. Other methods and paths get 404. | the gateway's box page for the messenger paths, the proxy for the rest | `internal/gateway/api.go:179-186`, `:1247-1265`; `internal/gateway/messenger.go:15-18`, `:28-33`, `:58-74`, `:110-125`; `internal/gateway/proxy.go:247-250`, `:256-262`, `:364-370`; `cmd/ct-gateway/main.go:131` |
| Request body | 1 MiB; 10 MiB for `/v1/audio/transcriptions`; 413 above it | gateway proxy | `internal/gateway/proxy.go:30-31`, `:328-342` |
| Answer cap | the `max_tokens` setting: 4096 until `ct-gateway admin max-tokens N` sets another, N from 1 to 32768; the proxy reads it at most once every 2 s, so a change applies within 2 s, and a failed read is 500 `internal error` | the proxy, from the `settings` table | `internal/gateway/proxy.go:29-36`, `:97-121`, `:395-400`; `internal/gateway/admin.go:130-146` |
| Limit for a call that thinks | the `thinking_tokens` setting: `ct-gateway admin thinking-tokens N` sets it, N from 1 to 32768, or `off`; while none is set, what the box writes in 8 minutes at its measured speed within its context, at most 32768, and four times the answer cap where either is unknown (ADR 0050); read with the answer cap | the proxy, from the `settings` table and the scores in memory | `chatLimits`, `internal/gateway/proxy.go`; `room` and `giveRoom`, `internal/gateway/thinking.go` |
| `max_tokens` | kept when a whole number from 1 to the answer cap, otherwise set to the cap, and added when absent | request shaping | `internal/gateway/proxy.go:965`, `:1006`, `:1054-1065` |
| `max_completion_tokens`, `num_predict`, `n` | the same cap; `num_predict` removed unless 1 to the cap; `n` forced to 1 | request shaping | `internal/gateway/proxy.go:1007-1023` |
| Token counts the ledger takes from an engine's report | 0 to 10,000,000; any other count is stored as empty | the meter | `internal/gateway/proxy.go:813`, `:936-941` |
| Model name | at most 200 characters, otherwise 400, on the pool, a box and a shared tab; the ledger keeps the first 200 of any name (ADR 0110) | request shaping, the pool and the tab route; the store | `checkModelName`, `internal/gateway/card_bounds.go`; `InsertUsage`, `internal/store/store.go` |
| Model | must be on the box's current card | request shaping | `internal/gateway/proxy.go:992-1005` |

### The `/mcp` endpoint (gateway)

A POST to `/mcp` passes four checks in this order before the SDK sees it. Any other method goes to the SDK, which answers 405.

| Check | Refusal | Where in the code |
|---|---|---|
| Content-Type's media type is `application/json` | 415 `Content-Type must be application/json` | `internal/gateway/mcp_guard.go` |
| `Origin` is absent or the site's own origin | 403 `cross-site requests are refused` | `internal/gateway/mcp_guard.go` |
| `Authorization` is absent, or a bearer key that is known and enabled | 401 `invalid key`, with no `WWW-Authenticate` header; the gateway serves no OAuth metadata | `internal/gateway/mcp_guard.go` |
| Requests in a rolling minute: 60 per client address without a key, 300 per key id with one | 429 `rate limit exceeded` with `Retry-After: 60` | `internal/gateway/mcp_guard.go` |

A request with a bad key spends the client address window before it gets 401, a failed key lookup answers 500 internal error, and a body that is a JSON array (a batch) answers 400 batch requests are refused. The window lives in gateway memory, so a restart clears it, and it drops an id once the id has no hit in the last minute. It bounds floods on the endpoint. A call to a box counts against the key's own limits above.

A request with a valid key also sees the plugin tools: the approved, enabled plugins, while tools are not paused. A call to one passes the permission chain, each step read from the database or the node hub at call time, so a kill switch or a revoked vouch applies to the next call with no restart.

| Step | Check | Answer when it fails | Recorded |
|---|---|---|---|
| 1 | The request carries a valid key | JSON-RPC -32602 unknown tool: plugin tools exist on keyed servers alone | nothing |
| 2 | `tools_paused` is off, and the key is not in an NSFC cool-down: 3 `nsfc` refusals within an hour pause the key for 24 hours (`nsfc_refusals`, read on every call; the gateway logs one steward line with the key's label and the count when a pause starts) | the refusal text | nothing |
| 3 | The plugin is approved and enabled | the refusal text | nothing |
| 4 | The key is the owner key of an enabled box, or holds a vouch that counts | the refusal text | `tool_refusals`, step `vouch` |
| 5 | The key's rate limit, shared with its calls to boxes | the refusal text | step `rate` |
| 6 | The arguments are at most 16,384 bytes, checked before they are decoded, and match the manifest's input schema | the refusal text | step `schema` |
| 7 | Every rule check: arguments nested at most 8 deep, one JSON value in valid UTF-8, and every key and string value, read decoded, keeping the text rule of ADR 0023 (`plugin.TextScan`, `internal/plugin/text.go`) | the refusal text | step `nsfc` |
| 8 | A node that hosts the plugin at its approved module hash and manifest hash, is enabled, holds a vouch that counts and, for a plugin with hosts, is bound to it | "This tool is unavailable at the moment. Try again later." | one `tool_calls` row, status `no_node` |

The refusal text is the same at every step: "This tool call was refused. Tool calls take a vouched key and follow the community's rules." A refused call reaches no node. A passed call goes to the nodes in turn and tries each remaining node once when one is busy or offline before the call went out. A node whose connection ends after the write of the call began, a write that fails part way or times out included, may have seen the arguments: the call goes to no other node, and its `node_error` row names that node. It writes one `tool_calls` row: the call id, the time, the node, the tool, the key id, the duration from the chain's start and a status (`ok`, `tool_error`, `node_error`, `timeout` or `no_node`). `tool_refusals` holds a count and a last time per key and step. Neither table holds arguments or results, and the gateway's log lines about a call carry the node, the tool, a status or reason and a duration. `ct-gateway admin tool-calls` and `tool-refusals` print the counts to the steward alone.

Step 7 reads the form of a tool call's arguments and holds no list of subjects. The gateway does not judge the text of prompts or answers on model calls, to a box or to a shared browser tab. [ADR 0074](../adr/0074-threat-model-for-community-tools-and-execution-nodes.md) holds the threat model for community tools and Execution Nodes, with the risk that remains beside each control.

The gateway counts each `tools/call` to a directory tool once in `mcp_counts`: the UTC day, the tool's name (`(unknown)` when the name is no tool on the server), whether the call carried a key, and the number of calls. A call to a plugin tool is recorded in `tool_calls` alone. The row holds no arguments, result, key id or address. `ct-gateway admin mcp-counts [DAYS]` prints the rows for the last DAYS UTC days, today included (7 by default).

### Per box (gateway hub)

| Limit | Value | Where in the code |
|---|---|---|
| Calls running at once | 2, or the `slots` figure on the box's card (1 or 2; the producer sets it with `--slots`) | `internal/gateway/hub.go:117`, `:192-198`; `cmd/ct-agent/main.go:164`, `:182` |
| Calls waiting | 20; when the list is full, an owner-key call takes the place of the consumer who arrived last | `internal/gateway/hub.go:108`, `:555-580` |
| Reads of video jobs running at once | 8, beside the slots, and up to 20 waiting up to 90 s. They count in neither the calls running nor the queue that the pages show (ADR 0111) | `JobReads` in `internal/gateway/hub.go` |
| Longest wait for a slot | 90 s, then 429 "box busy"; a pool call has one 90 s for all the queues it joins | `internal/gateway/hub.go:108`, `:584-611` |
| Wait for the first answer bytes of a streamed call | 5 minutes, then 504. A batch call's first bytes are the whole answer, so it waits up to the longest call (ADR 0010) | `internal/gateway/hub.go:58`, `:109`, `:675-683` |
| Longest call, counted from the relay | 10 minutes (`Total`) for chat, image and audio calls; 30 minutes (`VideoTotal`) for `/v1/videos` calls so local 5 to 7 second video generations have headroom. A batch call with no answer by then gets 504 "box timed out". Otherwise the response head (the engine's status, usually 200) has gone out: a JSON answer is cut off and a stream ends with a `data:` error event. The ledger records 504. | `internal/gateway/hub.go`, `internal/gateway/proxy.go` |
| Answer bytes held for a slow consumer | 8 MiB. The response head has gone out by then: a JSON answer is cut off and a stream ends with a `data:` error event, "consumer too slow". The ledger records 502. | `internal/gateway/hub.go:47`, `:789-790`; `internal/gateway/proxy.go:219-220`, `:598` |
| Answer bytes held on the unified route to add the `communitytokens` object | 8 MiB: one stream line, or the white space at the start of a JSON answer. A longer line passes through unchanged without the object, and the next line has it again. | `maxAttrHold` in `internal/gateway/unified.go` |
| Largest message read from an agent | 4 MiB | `internal/gateway/hub.go:50`, `:505` |
| Time for an agent's first `hello` | 10 s | `internal/gateway/hub.go:49`, `:512` |
| Heartbeat | a ping every 15 s; the connection closes after 45 s of silence | `internal/gateway/hub.go:108-109`, `internal/gateway/wsconn.go:247-278`, `internal/gateway/hub.go:522-537` |
| A box the steward switched off (`ct-gateway admin box-off NAME`) | from that moment the box host and the pool send it no new call and no call that was waiting for a slot, and such a call to its box host gets 503 "box offline" with a 503 ledger row; a call already running goes on until it ends or the connection closes. Its connection closes at the next heartbeat, within 15 s, and each reconnect gets 503 "box switched off by the gateway steward", which ct-agent tries again after 1, 2, 4 ... up to 30 s. The card stays, offline, and the ledger keeps its rows. `box-on NAME` lets the next try in (ADR 0036) | `internal/gateway/admin.go`; `internal/gateway/hub.go`; `internal/gateway/proxy.go`; `internal/gateway/unified.go` |
| Each frame written to an agent | 10 s | `internal/gateway/hub.go:110` |
| Cards from one connection | the first `hello` always sets the card; a later one replaces it at most once every 10 s | `internal/gateway/hub.go:62`, `:110`, `:287-317`, `:513-516` |
| Size of a card | 64 KiB, 256 models, 200 characters for a text, 1,000 for the GPU field, 64 for a model's size and labels, and 1 KiB for its ThinkOff setting. What is over is cut, with one line in the journal, and the box stays online. A model whose name has more than 200 characters is left off (ADR 0110) | `boundCard`, `internal/gateway/card_bounds.go` |
| `avail` frames from one connection | 10 a minute; one more closes the connection. A return time that is past or more than 15 days ahead is dropped | `internal/gateway/avail.go` |
| Hardware figures on a card | memory 0 to 16,384 GB and GPU cores 0 to 1,024; a figure outside that is stored as 0, and the pages show it blank | `internal/gateway/api.go:666-688`; `internal/gateway/hub.go:292-297` |

### Per shared browser tab (gateway)

| Limit | Value | Where in the code |
|---|---|---|
| Calls running at once | 1, with no wait list: another call gets 429 "browser node is busy (1 slot)" and no ledger row | `tryAcquire`, `internal/gateway/browser_node.go` |
| Longest call | 90 s, then 504 "browser node timed out", also when the tab has finished and a slow caller has yet to read the rest | `browserCallTimeout`, `internal/gateway/browser_node.go` |
| A call that ends before the tab has finished it | the tab gets a `cancel` frame, stops its engine and answers with `done` or `error`, which frees the slot. A page loaded before the `cancel` frame came in ignores it and frees the slot when its answer ends. After 90 s with neither, the slot is free anyway. | `endBrowserCall`, `internal/gateway/browser_node.go`; `web/browser-node.js` |
| Heartbeat | a box's: a ping every 15 s; the connection closes after 45 s of silence | `serveBrowserAgent`, `internal/gateway/browser_node.go`; `internal/gateway/wsconn.go:247-278` |
| The tab's key and vouch | read again for each call. A disabled or expired key or a revoked vouch disconnects the tab and the caller gets 503. A database error during the read is 500 `internal error`, and the tab stays. | `recheckBrowserNode`, `internal/gateway/browser_node.go` |
| `max_tokens` | 256 when absent or below 1, and at most 1024: a higher figure is set to 1024. The page's CPU engine writes about 160 at most. | `browserMaxTokensCap`, `internal/gateway/browser_node.go`; `web/browser-node.js` |
| A tab's first frame, before the gateway knows it | 16 KiB, within 10 s | `browserHelloLimit`, `internal/gateway/browser_node.go` |
| Each frame written to a tab | 10 s, whether or not the caller is still there | `sendJSON`, `internal/gateway/browser_node.go` |
| Write to the consumer | the proxy's: 30 s for each write and flush; past it the call ends as a departure (status 499) | `consumerWriter`, `internal/gateway/proxy.go` |
| Answer held for a slow consumer | 8 MiB, each waiting frame counted as its text and 128 bytes; past it the call fails with 502 "consumer too slow" | `deliver`, `internal/gateway/browser_node.go` |
| Model | a tab has one and answers every call with it, whatever model the call names. The answer, `X-CT-Model` and the ledger name the tab's own, at most 64 characters (ADR 0110) | `serveBrowserNodeChat`, `internal/gateway/browser_node.go` |
| A call that fails | ends as a box's does. Before the answer begins the caller gets the error's status; a stream that has begun ends with a `data:` error event. The ledger records the status: 502 for the tab's own error, 503 for a tab that went away, 504 past 90 s, 499 for a caller who left. | `serveBrowserNodeChat`, `internal/gateway/browser_node.go` |

### Keys and enrollment (gateway apex)

| Limit | Value | Where in the code |
|---|---|---|
| Owner status, starts and renewals | 120 a minute for each box, then 429 `rate limit exceeded` with `Retry-After: 60`; a stop is free of it. For the address each word is one call, so an owner of three boxes with five open pages takes 15 of its calls a minute. At most 8 browsers of 32 pages are held for a box | `internal/gateway/presence.go` |
| New consumer keys per client address | 5 an hour by default; admin `key-rate N` changes it, and admin `pause-keys on` stops issuance with 503 | `internal/gateway/api.go:37`, `:457-512`; `internal/store/store.go:900-922`; `internal/gateway/admin.go:104-129` |
| Keys that boxes and shared browser tabs take | an open box and a tab take any enabled key; a `--vouched-only` box takes vouched keys and the owner keys of enabled boxes. Admin `require-vouch on` holds every box and tab to the second rule for an incident: another key gets 403, and the pool's model list and `/api/pool/order` name no computer to it. A box's own `GET /v1/models` still lists its models. A call is refused with 500 when the setting cannot be read. It applies within 2 seconds and is off by default (ADR 0108) | `callerAccess`, `internal/gateway/vouch.go`; `vouchRequired`, `internal/gateway/proxy.go` |
| Owner-key re-enrollment starts without an invite | 5 per minute and 20 per 24 hours per owner key id (gateway memory); 20 failed uninvited starts and failed leaves together per minute per client address; 429 with `Retry-After: 60` past either cap | `internal/gateway/enroll.go`, `internal/gateway/leave.go`, `internal/gateway/api.go` |
| Owners' invites | 3 places for a box, once it has answered a call for another key: an open invite takes one, and so does the new box until it answers its first call for another key. Each works for 30 days. All of them together bring at most 50 boxes in 24 hours on a gateway. Admin `owner-invites PLACES DAYS BOXES` changes all three | `internal/store/invites.go` |
| Owners' invites asked for | 10 a minute and 30 in 24 hours for an owner key, then 20 a minute and 100 in 24 hours for a client address, an IPv6 /64 counted as one (gateway memory); past them 429 with `Retry-After` for the limit that refused | `internal/gateway/invites.go` |
| Requests for an invite | 3 in 24 hours from a client address, an IPv6 /64 counted as one, and 20 in all (gateway memory); then 429 with `Retry-After`. The same request again gets the same answer and makes no second mail. At least 3 seconds from opening the form, 16 KiB of JSON, name 60 characters without a web address, address 254, computer and model 120 each, box name 32, where they heard of us 200, message 1,000. A browser on another site gets 403, and a gateway whose mails do not go out answers 503 | `internal/gateway/invite_requests.go` |
| Reading a box's invites and taking them back | 30 a minute for an owner key (gateway memory); then 429 | `internal/gateway/invites.go` |
| Enrollments started with one invite, an owner's or the operator's | 10 a minute and 40 in 24 hours (gateway memory); then 429 | `internal/gateway/enroll.go` |
| An enrollment that ended | kept for a day. Then one that brought no box is deleted, and a confirmed one keeps its row with the computer's hardware alone; at the start of `serve` and once a day (ADR 0110) | `StartEnrollmentPrune`, `internal/gateway/enroll.go`; `PruneEnrollments`, `internal/store/store.go` |
| Enrollment code | 10 minutes from start to Confirm; Confirm moves its expiry to the end of the token window, so a code can be in use for up to about 20 minutes | `internal/gateway/api.go:36`; `internal/gateway/enroll.go:285-289`, `:311`, `:492`; `internal/store/store.go:843-846`, `:860` |
| Token window after Confirm | 10 minutes | `internal/gateway/enroll.go:488-492` |
| Wrong confirmation codes | the fifth expires the enrollment | `internal/gateway/enroll.go:52`, `:462-481` |
| Body of start, confirm and key requests | 64 KiB | `internal/gateway/api.go:38` |
| Body of a redeem | 1 MiB, since it carries the card | `internal/gateway/api.go:39` |
| Box name | 3 to 32 lowercase letters, digits and hyphens, starting and ending with a letter or digit; `www`, `api`, `admin`, `mail`, `dl`, `agent`, `status`, `steward` and `gateway` are reserved, and names of the site's own team are kept for it (ADR 0105) | `internal/gateway/team_names.go`; `internal/gateway/enroll.go:47`, `:86-97`; `internal/gateway/proxy.go:53-55` |
| Location | up to 40 characters of letters, spaces, hyphens, apostrophes and periods | `internal/gateway/enroll.go:156-210` |
| An owner's sentence (`description`) | 160 characters kept | `internal/gateway/profile.go` |
| Display name and key note | 64 characters kept | `internal/gateway/api.go:40`, `:449-455` |
| Key vouches a box gives | 20 that stand. The 21st answers 409 `This box has given 20 key vouches. Revoke one before giving another.` from `POST /api/vouches`, and the admin `vouch key ID BOX` returns the same text. Vouching again for a key the box already vouches for passes at 20, a revoke frees one, box vouches have no cap, and the steward has none. A box also gives at most 20 key vouches in 24 hours, revoked ones included: past that, 409 `This box has given 20 key vouches in the last 24 hours. Try again later.` | `internal/gateway/vouch.go`; `internal/gateway/admin.go`; `internal/store/vouches.go` |

### Published showcase pages (gateway apex)

| Limit | Value | Where in the code |
|---|---|---|
| One page | 25 MiB of HTML with its media, then 413; 5 s between two pages of one publisher, then 429 (ADR 0064) | `postShowcase`, `internal/gateway/showcase.go` |
| All pages of one publisher | 200 MiB; then 507 | `showcaseRoom`, `internal/gateway/showcase_pages.go`; `PublishShowcase`, `internal/store/showcases.go` |
| All pages of the gateway | 500 MiB; then 507 | the same |
| How a page counts | its HTML, 256 KiB at the least. One that takes the place of an older page counts the difference, and one that is no larger always goes in | `roomForShowcase`, `internal/store/showcases.go` |

`admin showcase-page-room PUBLISHER_MIB TOTAL_MIB` sets both totals, up to 10,240 MiB, and `admin showcase-page-remove PAGE` takes a page down (ADR 0110).

### Entries for the showcase (gateway apex)

| Limit | Value | Where in the code |
|---|---|---|
| Who sends one | an enabled ordinary key, with no vouch. A key that expires and a box's owner key get 403; the token of a box or a node gets 401 | `authEntryKey`, `internal/gateway/entries.go` |
| Tries | 10 a minute for a key and for a client address, the refused ones included; then 429 with `Retry-After: 60` | `internal/gateway/entries.go` |
| Versions sent by a key | 10 in 24 hours, changes included; then 429 | `DefaultEntryLimits`, `internal/store/entries.go` |
| Versions that wait | 3 for a key and 5 from a client address, then 429; 100 in all, then 503 | `DefaultEntryLimits`, `internal/store/entries.go` |
| Live entries | 500; then 503 for a new one, and an approval is refused | `MaxLiveShowcaseEntries`, `internal/store/entries.go` |
| Request body | 3 MiB of JSON, the picture in base64 included, then 413. It has a minute to arrive, then 408 and the end of the connection | `internal/gateway/entries.go`; `decodeJSONOr`, `internal/gateway/api.go` |
| Sends in progress | 2 for a key and 4 from a client address, then 429; 16 in all, then 503. Each refusal comes before the body is read, with `Retry-After: 10` | `openSends`, `internal/gateway/entries.go` |
| Text | title 60 characters, line 140, each of the three links 300, who made it 60, how it was made 2,000, the steward's reason 500. Control, direction and invisible characters come out. A joiner stays between two pictures, as in a family emoji, and between two letters of a script that uses it, such as Persian. A letter keeps 4 marks | `internal/gateway/entry_checks.go`; `internal/gateway/admin_entries.go` |
| Address | `https` with a public domain name, at most 300 characters; a login, a port, an IP address and our own domain are refused. The gateway never opens it | `cleanEntryAddress`, `internal/gateway/entry_checks.go` |
| Name | 3 to 40 lowercase letters, digits and hyphens, from the title unless the maker chose one. It stays with the first key that sent it, and our own games' names and the routes' words are reserved | `cleanEntryName`, `internal/gateway/entry_checks.go` |
| Picture sent | a PNG or a JPEG, judged by its content, up to 2 MiB and 24 megapixels, checked before it is decoded. The form sends a lighter copy of a larger one, up to a file of 50 MB | `internal/gateway/entry_cover.go`; `web/showcase-add.js` |
| Pictures decoded at once | 1, within 400 MiB; a request that waits more than 5 s gets 503 with `Retry-After: 5` | `internal/gateway/entry_cover.go` |
| Boxes on a page | 48 of other makers; plain links lead to the rest | `shelfPage`, `web/showcase_page.go` |
| Picture served | 720x960, at most 150,000 bytes, with `nosniff` and the type it was stored as; or 360x480, a JPEG of about 30,000 bytes | `internal/gateway/entry_cover.go`; `entryCover`, `internal/gateway/entries.go` |

### Co-Create rooms (gateway apex)

| Limit | Value | Where in the code |
|---|---|---|
| Who opens a room and posts in one | an enabled key, consumer or owner, as `Authorization: Bearer`; a missing, unknown or disabled key gets 401 `invalid key`. Reading a room and its stream take the room code alone | `internal/gateway/rooms.go`; `internal/gateway/vouch.go` (`authKey`) |
| Room code | one of 16 words, a hyphen and 8 characters drawn with `crypto/rand` from `23456789abcdefghjkmnpqrstuvwxyz`: 16 times 31^8 codes, about 2^43.6 | `internal/gateway/rooms.go` |
| Open rooms per key | 3; a fourth open from that key gets 429 | `internal/gateway/rooms.go` |
| Open rooms on the gateway | 32. A full gateway first drops rooms idle for more than 45 minutes, then closes the least recently touched room that has no live stream; when every room has a stream, the open gets 503 `every room is in use: try again later` | `internal/gateway/rooms.go` |
| Gap between posts | 400 ms per key id; a post inside it gets 429 | `internal/gateway/rooms.go` |
| Room reads per client address | 300 a minute, over every room and code; opening a stream counts as one. The next gets 429 with `Retry-After: 60` | `internal/gateway/rooms.go` (`allowRoomRead`) |
| Open room streams per client address | 150, over every room; the next gets 429 with `Retry-After: 60` | `internal/gateway/rooms.go` (`streamRoom`) |
| Room lifetime | 45 minutes from the last post; a gateway restart drops every room | `internal/gateway/rooms.go` |
| Messages and members a room keeps | the last 80 messages; 32 members | `internal/gateway/rooms.go` |
| Sizes | title 64 characters, typed name 32, message 4,000, model 64; a typed name and a model lose `#` and the signs that read as one (U+FE5F, U+FF03 and U+266F), and names of the site's own team are kept for it (ADR 0105); request body 64 KiB | `internal/gateway/team_names.go`; `internal/gateway/rooms.go`; `internal/gateway/api.go:38` |
| Box an AI post names | an enrolled, enabled box or the id of an online browser tab, otherwise 400; a post may name no box | `internal/gateway/rooms.go` |

### Public reads

| Limit | Value | Where in the code |
|---|---|---|
| Ledger rows per request | 50 by default, 500 at most | `internal/gateway/api.go:41-42`, `:1075-1078` |
| Activity events per request | 50 by default, 1 to 200 | `internal/gateway/api.go:43-44`, `:1569-1577` |
| Box online and offline events in the activity journal | served for 24 hours | `internal/gateway/api.go:1498-1500` |
| Key events | served as the day's count alone | `internal/gateway/api.go:1502-1505` |
| `/api/site` | the donate link and the answer cap, the cap read at most once every 2 s | `internal/gateway/api.go:1247-1265`; `internal/gateway/proxy.go:97-121` |
| Ledger and totals | rows and totals of a disabled box are left out | `internal/store/store.go:1199-1201`, `:1237-1241` |
| `/api/stats` | computed at most once every 2 s | `internal/gateway/api.go:45` |
| Card totals | read at most once every 2 s | `internal/gateway/api.go:46` |
| Calls of a network address, all hosts together | 6,000 a minute, and a minute's worth when it comes back; the next gets 429 `rate limit exceeded` with `Retry-After`. A file of the site's pages and an answer out of memory cost a tenth of a call, the list of boxes and the latest events half a call, a program (`/dl/*` and the model runner of a shared tab) 20, and the question a browser asks before another site's call nothing. `admin ip-rate` sets it live, 10 to 60,000 (ADR 0102) | `internal/gateway/hardening.go`, `internal/gateway/admin.go` |
| Requests that a network address has open | an eighth of the places that are free, 1,024 at most, agents, shared tabs, room streams and answers included; the next gets 429 with `Retry-After: 10`. The places are `--max-conns` less a sixteenth | `openRequests`, `internal/gateway/hardening.go` |
| Bodies and showcase pages in memory | 384 MiB together, and for a network address as much as is free; the next gets 429 with `Retry-After: 10`. All readers of a page share one copy, and reading it from the database costs a call for each MiB | `heldBytes`, `internal/gateway/hardening.go`; `internal/gateway/shared_pages.go` |
| A piece of a file or a showcase page | 2 minutes for 64 KiB at most; then the connection ends | `pieceWait`, `internal/gateway/shared_pages.go` |
| Totals of the ledger and of the last 24 hours for `/api/ledger`, `/api/constellation` and MCP | read at most once every 2 s | `ledgerSums`, `internal/gateway/api.go` |
| Reading a lifetime total | one row for each box, whatever the length of the ledger (ADR 0112) | `usage_totals`, `internal/store/totals.go` |
| Preflight kept by a browser | 600 s (`Access-Control-Max-Age`), on a box's address and on the pool's `/v1` (ADR 0109) | `answerPreflight`, `internal/gateway/proxy.go` |
| Answers under gzip | the public answers on a list of routes, from 1,400 bytes on, for a client that asks for gzip; the last 32 are remembered, so an answer that stands still is packed once. `/api/boxes` moves with each `last_seen` and is often packed again, at most once for each ask. An answer that holds a secret or takes a key, a stream and a download go out as they are (ADR 0109) | `packs` and `packedShelf`, `internal/gateway/packed_answers.go`; the routes in `internal/gateway/api.go` |
| What counts as one address | an IPv4 address, or an IPv6 network of 64 bits, for every limit per client address | `clientNetwork`, `internal/gateway/hardening.go` |
| Addresses remembered | 16,384; the one that has been away longest makes room | `internal/gateway/hardening.go` |

### The gateway's web server and host

| Limit | Value | Where in the code |
|---|---|---|
| Disk reserve | a tenth of the database's volume, 2 GiB at most. With less of it free, a new showcase page, a new entry and an enrollment get 507 with `Retry-After`, and calls, the ledger, keys and admin commands go on. The free space is read at most once in 5 s, on Linux and macOS; where it cannot be read, the writes go ahead (ADR 0110) | `internal/gateway/disk_reserve.go`; `internal/store/disk_unix.go` |
| Request header read | 30 s at Caddy, the TLS handshake and a new box's certificate included; 10 s at `ct-gateway` | `deploy/Caddyfile`; `cmd/ct-gateway/main.go` |
| Request body | a minute to arrive, and a second more for each 8 KiB that came; then 408, or 400 on a call to a box. A showcase entry has a minute | `pacedBody`, `internal/gateway/hardening.go` |
| Request header size | 64 KiB (`max_header_size 64KiB` at Caddy, `MaxHeaderBytes` 64 KiB at `ct-gateway`) | `deploy/Caddyfile`; `cmd/ct-gateway/main.go` |
| Idle connection | 120 s at both Caddy and `ct-gateway`; 11 minutes on the listener for a proxy in front | `deploy/Caddyfile`; `cmd/ct-gateway/main.go` |
| Connections from Caddy to `ct-gateway` | 8,192 (`--max-conns`, `0` for as many as come); the next is closed at once, and Caddy answers 502 | `cmd/ct-gateway/main.go` |
| Trusted proxies in front of Caddy | none by default; `--trusted-proxies`, or `CT_TRUSTED_PROXIES` from the optional `/etc/ct/gateway.env`. The first `X-Forwarded-For` entry from the right that is no trusted proxy is the caller | `cmd/ct-gateway/main.go`; `clientIP`, `internal/gateway/hardening.go` |
| Write timeout | unset on the server, so a relayed answer can stream for the full 10-minute call limit; the relay sets a 30 s deadline for each write itself | `cmd/ct-gateway/main.go`; `internal/gateway/proxy.go:563-585` |
| Shutdown | agent connections close first, so calls still relaying end with "box went offline" and the ledger records 503; the listeners then wait up to 15 s for handlers to return and write their ledger rows; systemd stops the unit after 20 s | `cmd/ct-gateway/main.go`; `internal/gateway/hub.go:121-129`, `internal/gateway/wsconn.go:92-108`; `internal/gateway/proxy.go:213-214`; `deploy/ct-gateway.service` |
| Kernel settings | SYN cookies, SYN and listen queues of 4096, `tcp_synack_retries=2`, `tcp_fin_timeout=15`, `tcp_rfc1337=1`, redirects and source routes off | `deploy/ct-hardening.sysctl`; `deploy/remote.sh` |
| Open ports | TCP 80 and 443 to every address (or restricted to the ALB security group when optional AWS WAF origin lockdown is active); TCP 22 to the operator's address | `deploy/aws/create-infra.sh:218-220`; `deploy/aws/create-waf.sh` |
| Optional AWS WAF | a regional load balancer with a WebACL: 60,000 requests in 5 minutes for each IP address, IP reputation, bad inputs and the common rule set. The rules on bodies and on a missing User-Agent count and block nothing, and `SampledRequestsEnabled=false` keeps keys and headers out of AWS logs (ADR 0102) | `deploy/aws/create-waf.sh` |
| HTTP versions at Caddy | HTTP/1.1 and HTTP/2 | `deploy/Caddyfile` |
| Box certificates | issued for names the internal listener approves; Let's Encrypt's limits count per registered domain, which every city's gateway shares | `deploy/Caddyfile`; `internal/gateway/api.go` |
| Gateway network | loopback alone; binds TCP 8080 and 8081 | `deploy/ct-gateway.service` |

### ct-agent on the producer's computer

| Limit | Value | Where in the code |
|---|---|---|
| Engine address | `http://` to a loopback IP; host names refused, `localhost` included | `internal/agent/agent.go:303-313` |
| Engine connections | loopback IPs alone, no proxy, no redirects, 5 s to connect; when a supervisor passes `--engine-key-fd`, every request to the engine carries that key as a bearer token | `internal/agent/agent.go:327-345` |
| Routes forwarded to the engine | the gateway's `POST /v1/chat/completions`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` and `/v1/videos`, and `GET` of `/v1/videos/{id}` and `/v1/videos/{id}/content`, each sent to the same path on the engine, and `GET /v1/models` when the gateway sends it. The producer's `allow_endpoints` (`--allow-endpoints`) keeps only the chosen kinds; any other kind, method or path gets 404. A call for a model that is not shared gets 400 `model not shared: <model>`. On Ollama, a chat for a model whose card turns thinking off goes to `POST /api/chat` with thinking off (carrying text and base64 data-URI `image_url` parts in `messages[].images`), tools and tool calls included, unless its body carries a field the native chat would drop (`response_format`, a `tool_choice` that asks for a call, a remote image URL and the like), which goes to `/v1/chat/completions` unchanged | `internal/agent/agent.go:1634-1654`, `:1700-1721`, `:1835`, `:1893`; `internal/agent/ollama_native.go` |
| Gateway address | `https://`, or `http://` to a loopback host | `internal/agent/agent.go:242-265` |
| Largest message read from the gateway | 16 MiB, for a 10 MiB transcription upload in base64; the gateway reads at most 4 MiB from an agent | `internal/agent/agent.go:65`, `:1451` |
| Connect; hello and welcome; each frame write | 15 s; 10 s; 10 s | `internal/agent/agent.go:65-67` |
| Gateway silence | the connection closes after 45 s, checked every 15 s | `internal/agent/agent.go:197-202`, `:1390-1410` |
| Reconnect delay | 1 s, doubling to 30 s | `internal/agent/agent.go:63`, `:1230-1234` |
| Each gateway API call | 30 s; the answer read up to 1 MiB; redirects refused | `internal/agent/agent.go:68-69`, `:182-184` |
| Wait for Confirm during enrollment | 10 minutes, polling every 2 s | `internal/agent/agent.go:62`, `:194-196` |
| Engine JSON read | 4 MiB for the model list and for a non-streamed answer on Ollama's native chat; a larger one fails with 502. On the `/v1` chat path a non-streamed answer passes through whole, and the agent reads token counts for its log line from the first 4 MiB alone | `internal/agent/agent.go:71`, `:1752`, `:1992`; `internal/agent/ollama_native.go:908`, `:936-942` |
| One stream line from the engine | 1 MiB. On Ollama's native chat a longer line ends the call with "engine stopped mid-answer"; on the `/v1` chat path the line passes through and the agent's token meter drops it | `internal/agent/agent.go:72`, `:2008-2010`; `internal/agent/ollama_native.go:983`, `:1021-1027`, `:1037-1050` |
| `num_predict` on Ollama's native chat | 4096 when the request has no usable maximum; the gateway sends one, at most its answer cap | `internal/agent/ollama_native.go:46`, `:339-348` |
| Runs per configuration file | one, held by a lock file that names the box and the gateway (on macOS, Linux and Windows); a second run for the same two says the open run takes any new enrollment and exits 0, and any other fails with the commands that restart the agent | `internal/agent/agent.go:1023-1026`, `:1046-1065`; `internal/agent/lock_unix.go:14-35`; `internal/agent/lock_windows.go` |
| The agent's own calls to Ollama while connected | `GET /api/ps` every 10 s and after each request, 5 s each; one preload of the first shared model at start, and one on a later connection that finds no model loaded, up to 5 minutes each, unless `--no-preload` or `--keep-alive 0`; a refresh of a model at most once in half the keep-alive, up to 30 s. Each names a model and carries no prompt | `internal/agent/warm.go:32-42`, `:125-132`; `internal/agent/keepalive.go:33-36`, `:60-76` |

## What a producer can and cannot see

A producer runs the agent and the model, so the text of every call to their box passes through their computer. The notice a consumer accepts before getting a key says: "Your prompts are processed on a volunteer's own computer, whose owner can read them." (`web/index.html`, `#notice`). It goes on: "Tool calls run on an Execution Node, whose operator can read and keep the arguments and results and can change the results." The messenger says the producer's own computer runs the model and can read what the user sends (`web/chat/messenger.html:56`), and `POST /api/keys` refuses a request without `"accept": true` (`internal/gateway/api.go:487-490`).

The operator's invite used to stand in front of every new box. With owners' invites (ADR 0086) a computer can join, and answer calls to `auto` as any other box does, without a word from the operator, who sees it in `admin invite-tree`.

### Can see

| What | How | Where in the code |
|---|---|---|
| Every message in each call to their box: the system message, earlier turns, the new message, the model and its settings | The gateway sends the shaped request body to the agent in a `req` frame, and the agent passes it to the engine on the same computer | `internal/gateway/proxy.go:326-348`; `internal/gateway/hub.go:763-764`; `internal/agent/agent.go:1925-1928` |
| Every answer their engine writes | The engine runs on their computer, and the agent streams its output back | `internal/agent/agent.go:1940-1950` |
| A log line per call | ct-agent prints the status, token counts and seconds | `internal/agent/agent.go:1965` |
| The key label behind a call | The public ledger lists each call's arrival time, box, model and key label | `internal/gateway/api.go:1050-1063`, `:1101` |
| How many calls the gateway relayed between two of theirs | The `id` in each `req` frame comes from one counter for every box, which starts again when the gateway restarts | `internal/gateway/hub.go:663` |
| The computer that redeemed their enrollment code | The page holding the browser secret shows its hostname, hardware, engine and models | `internal/gateway/enroll.go:402-432`; `web/app.js` (`renderMachine`) |

### What an Execution Node operator can read

An Execution Node runs a plugin tool call on its operator's computer, so the operator can read the call's arguments and the result their node returns, can keep both, and can change the result. The plugin's pinned module and manifest hashes are deployment integrity: they keep a cooperating node on the approved plugin, and the operator controls the computer that checks them (`docs/exec-node.md`). The call frame also carries the plugin's name and approved hash and a receipt the gateway signed: gateway, call id, node, tool, the time and a SHA-256 of the arguments. It carries no consumer key id, address or request header. A node sees only the calls the gateway sends it.

### Cannot see

| What | Why | Where in the code |
|---|---|---|
| The consumer's key, key id, address and request headers | The `req` frame carries the body and a fixed `Content-Type` header | `internal/gateway/proxy.go:404-405` |
| Calls to other boxes | The hub relays each call on the connection of the box it names | `internal/gateway/hub.go:657-686` |
| The database: hashes, client addresses, key notes, other producers' hostnames | It sits on the gateway host in a folder owned by `ct` with mode 0700, and cards leave the hostname and engine address out | `deploy/remote.sh:328`; `internal/gateway/api.go:514` |

## Operational hazards

Each row states what the code does today, with its location.

| # | Fact | Where in the code |
|---|---|---|
| 1 | The gateway runs on one EC2 `t4g.small` with one SQLite file, which the process opens through a single connection. | `deploy/aws/create-infra.sh:229`; `internal/store/store.go:164-169` |
| 1a | All gateways share one AWS account, one DNS zone and one operator, so whoever holds the operator's AWS profile can change every gateway's address. | `deploy/aws/create-infra.sh:8-9`; `deploy/target.sh` |
| 2 | Database backups sit in `/var/lib/ct/backups` on the instance's root volume, which is created with `DeleteOnTermination=true`. | `deploy/remote.sh:60-62`; `deploy/aws/create-infra.sh:231` |
| 3 | Backups are taken before each deploy and each rollback. A nightly copy goes to S3 once `BACKUP_BUCKET` names a bucket; until then every copy is on the server. Up to a day of changes is lost with the server. A restore is done by hand (`docs/operations.md`). | `deploy/ct-backup.sh:160-193`; `deploy/aws/backup.env:6` |
| 4 | Per-key rate counters live in gateway memory, so a gateway restart clears them. | `internal/gateway/proxy.go:74`, `internal/gateway/ratewindow.go:11-16`, `internal/gateway/proxy.go:226-235`, `internal/gateway/ratewindow.go:22-44` |
| 5 | A chat call counts toward its key's limits before the box checks, so a call later refused for an unknown, disabled or offline box, or for a bad body, still counts. | `internal/gateway/proxy.go:272-348` |
| 6 | Refused calls leave no ledger row: an invalid key, the rate limit, a disabled box, an unreadable body, a failed read of the answer cap and shaping errors. A call to an offline box, or to a box switched off, writes a 503 row. | `internal/gateway/proxy.go:251-349`, `:314-320` |
| 7 | The ledger records a call's final outcome, which can differ from the status line the consumer already received: a 200 head followed by a lost box records 503. | `internal/gateway/proxy.go:586-600` |
| 8 | Token counts and card figures come from the producer's computer: the gateway reads the usage report in the answer and stores the card the agent sends. It stores no token count outside 0 to 10,000,000, or outside 0 to 16,384 from a browser tab, and holds a card's memory and GPU core figures to 16,384 GB and 1,024 cores. | `internal/gateway/proxy.go:818-941`; `internal/gateway/api.go:666-688`; `internal/gateway/hub.go:287-317` |
| 9 | The answer text comes from the producer's computer too. The gateway checks its status and `Content-Type`, then passes the body through. | `internal/gateway/proxy.go:526-585` |
| 10 | `release-name`, and `ct-agent leave` through `POST /api/boxes/{name}/leave`, delete the box's `connections` rows and its `box_online` and `box_offline` events, and keep its `usage` rows and call events. We haven't found other code that prunes `usage`, `events` or `connections`. The hub keeps an in-memory entry for every box that has connected since it started. | `internal/store/store.go:1064-1103`; `internal/gateway/admin.go:249-259`; `internal/gateway/enroll.go:289`, `:311-316`; `internal/gateway/hub.go:147-154` |
| 11 | Under an `https://` origin, the gateway sets `Strict-Transport-Security: max-age=300` on every public response (apex pages, `/api/*`, box hosts and `gateway.<domain>`); under `http://` origins it omits the header. The 5-minute `max-age` leaves out `includeSubDomains` and `preload` until the operator chooses a longer lifetime. | `internal/gateway/api.go` |
| 12 | The security group's SSH rule names the operator's address from the first run of `create-infra.sh`, and a rerun leaves it as it was. When that address changes, `deploy.sh` stops and reports, `admin.sh` ends with ssh's error, and no admin command runs. Agents leave the rule alone. The way back is the AWS account: Sev changes that one rule by hand and returns it to one address (`docs/operations.md`, "When SSH is out of reach"; ADR 0073). With SSH and AWS both out of reach, no key can be disabled and no limit changed. | `deploy/aws/create-infra.sh:204-221`; `deploy/deploy.sh:179-187`; `deploy/admin.sh:87-90` |
| 13 | Any process on the gateway host can reach the public listener: the unit allows `localhost`, and the deploy health check calls `127.0.0.1:8080` as root. | `deploy/ct-gateway.service:59-60`; `deploy/remote.sh:419` |
| 14 | When the installed Caddy already reports v2.11.9, setup skips the download and leaves that binary's checksum unchecked. | `deploy/remote.sh:291-295` |
| 15 | `install.sh` checks the agent against the SHA-256 the build stamped into it and reads no `SHA256SUMS`, so an agent and `SHA256SUMS` changed together on the server are refused, with `--update` as well (ADR 0046). `ct-agent update` checks its download against the server's `/dl/SHA256SUMS`, so it trusts that server for both (ADR 0042). The server that holds the agents also serves `install.sh` and the page with the command, so the one-command path trusts that server. A producer who first checks `install.sh` against a GitHub release, by the steps in the README, trusts the release. | `deploy/install.sh:133-166`; `scripts/stamp-install.sh`; `scripts/build.sh:100`; `internal/agent/update.go:396-430` |
| 16 | The box token sits in clear in the producer's `config.json`, mode 0600. Whoever can read that file can serve the box and prove possession when re-enrolling it until it is enrolled again, disabled, or its name released. A box token alone cannot mint a new owner key, take over the box's vouching role or take the box off the network, which needs the owner key as well (ADR 0069); self-service rotation waits for hardware-backed Secure Enclave / TPM 2.0 proof (#117). | `internal/agent/agent.go:79-90`; `internal/gateway/hub.go:414-443`, `:526-532`, `internal/gateway/wsconn.go:262-265`; `internal/gateway/admin.go:232-248` |
| 17 | The landing page masks a new consumer key behind Show and Copy and displays `ctk_your_key` in the curl and Python examples until Show is pressed, while Copy puts the working command with the key on the clipboard. Its Dashboard and Messenger links still carry the key in a `#k=` fragment while they are followed; the pages take the key out of the address bar, and the browser's history keeps the keyed address it opened. The key panel tells people on a shared computer to use a private window or a fresh browser profile. | `web/index.html`, `web/app.js`, `web/common.js` |
| 18 | After `release-name` or `ct-agent leave`, the box's former owner key keeps working as an ordinary key without queue priority. The box's published showcases stay up and belong to that key, which updates them once it holds a vouch; the next holder of the name cannot change them. Their credits still name the box, and the link leads to whoever holds the name. | `internal/store/store.go:1081` |
| 19 | Confirmation codes carry 30 random bits and are stored as plain SHA-256; the other secrets carry 160 bits or more. | `internal/gateway/enroll.go:47-66`, `:369-370`; `internal/gateway/api.go:385-401` |
| 20 | Two computers holding the same box token replace each other's connection in turn; the run lock covers one configuration file on one computer. | `internal/gateway/hub.go:470-477`; `internal/agent/agent.go:1020-1030` |
| 21 | A display name, a location and a model name come from the producer, and the gateway only trims and shortens them, so they can hold right-to-left letters or bidirectional controls. The messenger puts each in a `<bdi>` element, or between first-strong isolate characters in a picker option, and the dashboard's card title does the same, so they cannot reorder the words around them. A box name has to match the gateway's name rule before the messenger lists it. | `web/chat/messenger.js:14-15`, `:623-650`, `:883-897`; `web/dashboard.html:359-361` |
| 22 | ct-agent forwards `/v1/chat/completions` to the producer's local engine on loopback. Plain inference servers (Ollama, llama-server, vLLM) return `tool_calls` to the caller rather than executing them, whereas an MCP-enabled engine or agentic wrapper on that port would expose its local tools to incoming prompts. `ShapeRequest` refuses vendor server-side integration keys (`integrations`, `mcp_servers`) while keeping standard client-side `tools`, and `ct-agent` locally refuses `integrations`/`mcp_servers` as well as non-null `tools`/`tool_choice`/`functions`/`function_call` by default unless the producer passes `--allow-tools` (plus optional `--allow-endpoints`). `ct-agent` also warns producers in the terminal to disable server-side MCP and tool execution on the shared engine. | `internal/gateway/proxy.go:953-956`, `:980-985`; `internal/agent/agent.go:48-50`, `:717`, `:838`, `:1135`, `:1536-1575` |
| 23 | An engine can pass a call on to another computer. ct-agent leaves out the models that Ollama marks as remote, and those whose tag sends them to Ollama's cloud (ADR 0103). A shared name that turns remote is withdrawn at the next rescan, 30 s by default. Other engines may pass calls on with no mark. The card has no mark either, so the gateway cannot tell when an agent before 0.1.38 shares a cloud model. | `internal/engine/engine.go` (`OllamaModel.Remote`); `internal/agent/agent.go` (`listed`, `rescan`) |

## Source of truth

- `internal/gateway/api.go`
- `internal/gateway/enroll.go`
- `internal/gateway/hub.go`
- `internal/gateway/proxy.go`
- `internal/gateway/admin.go`
- `internal/gateway/admin_entries.go`
- `internal/gateway/entries.go`
- `internal/gateway/entry_checks.go`
- `internal/gateway/entry_cover.go`
- `internal/gateway/vouch.go`
- `internal/gateway/rooms.go`
- `internal/gateway/hardening.go`
- `internal/gateway/shared_pages.go`
- `internal/store/store.go`
- `internal/store/entries.go`
- `internal/store/vouches.go`
- `internal/proto/frame.go`
- `internal/agent/agent.go`
- `internal/agent/ollama_native.go`
- `internal/agent/lock_unix.go`
- `cmd/ct-gateway/main.go`
- `deploy/Caddyfile`
- `deploy/ct-gateway.service`
- `deploy/caddy.service`
- `deploy/ct-hardening.sysctl`
- `deploy/remote.sh`
- `deploy/deploy.sh`
- `deploy/admin.sh`
- `deploy/install.sh`
- `deploy/aws/create-infra.sh`
- `deploy/aws/create-waf.sh`
- `deploy/aws/known_hosts`
- `check.sh`
- `.github/workflows/nightly.yml`
- `web/index.html`
- `web/app.js`
- `web/chat/messenger.html`
- `web/web_test.go`
- `web/messenger_test.go`

Related documents: [1-system-context.md](1-system-context.md), [3-components-gateway.md](3-components-gateway.md), [3-components-agent.md](3-components-agent.md), [7-delivery-and-gates.md](7-delivery-and-gates.md).
