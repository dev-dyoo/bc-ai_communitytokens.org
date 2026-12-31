# System context

Community Tokens lets people share the language model on their own computer with others over the internet. A small program on the producer's computer calls out to a server Community Tokens runs in Canada and keeps that line open; a consumer's question travels down the line to the producer's computer, and the answer comes back the same way. Community Tokens is an initiative under the Economy of Wisdom Foundation, a not-for-profit society.

This page is level 1 of the C4 model: the whole system as one box, the people who use it, and the outside systems it relies on. [2-containers.md](2-containers.md) opens the box, and [README.md](README.md) lists the whole set.

## The picture

Dark blue boxes are people, the blue box inside the dashed boundary is Community Tokens, and grey boxes are software run by others. ct-agent runs on the producer's computer too; at this level it sits inside the Community Tokens box. The dotted arrows are links that exist only when the operator sets them. The number on each arrow is its row in [Every relationship](#every-relationship).

```mermaid
flowchart LR
  subgraph people["People"]
    producer["Producer<br/>shares a language model<br/>on a computer they own"]
    consumer["Consumer<br/>uses shared models<br/>with an API key"]
    operator["Operator<br/>deploys releases and<br/>runs admin commands"]
  end

  subgraph ctb["Community Tokens, an initiative under the Economy of Wisdom Foundation"]
    ct["Community Tokens<br/>pages, gateway, Caddy, ct-agent<br/>communitytokens.org"]
  end

  subgraph producerpc["Producer's computer"]
    engine["Ollama, LM Studio, vLLM or llama-server<br/>language model engine"]
  end

  subgraph consumerpc["Consumer's computer"]
    client["OpenAI-compatible client<br/>curl, openai Python library"]
  end

  subgraph online["Online services run by others"]
    aws["AWS ca-central-1<br/>EC2 server, Elastic IP, Route 53"]
    le["Let's Encrypt<br/>certificate authority"]
    github["GitHub<br/>repository, CI, Caddy release"]
    apt["Ubuntu package mirror"]
    stripe["Stripe<br/>Donate link, unset today"]
    ga["Google Analytics<br/>visit count, unset at first"]
  end

  producer -->|"(1) enrolls a computer, HTTPS"| ct
  producer -->|"(2) runs the install command, HTTPS"| ct
  ct -->|"(3) ct-agent calls the engine, loopback HTTP"| engine
  consumer -->|"(4) key, dashboard, messenger, HTTPS"| ct
  consumer -->|"(5) uses"| client
  client -->|"(6) /v1 calls with a key, HTTPS"| ct
  operator -->|"(7) deploy and admin, SSH"| ct
  operator -->|"(8) create-infra.sh, aws CLI"| aws
  operator -->|"(9) push, release gate reads"| github
  ct -->|"(10) runs on EC2, DNS in Route 53"| aws
  ct -->|"(11) certificates, ACME"| le
  ct -->|"(12) Caddy download, HTTPS"| github
  github -->|"(13) nightly smoke checks, HTTPS"| ct
  ct -->|"(14) sqlite3 when missing, apt"| apt
  ct -.->|"(15) link shown only when set"| stripe
  ct -.->|"(16) visits counted only when set"| ga

  classDef person fill:#08427b,stroke:#052e56,color:#ffffff
  classDef system fill:#1168bd,stroke:#0b4884,color:#ffffff
  classDef ext fill:#8c8c8c,stroke:#6b6b6b,color:#ffffff
  class producer,consumer,operator person
  class ct system
  class engine,client,aws,le,github,apt,stripe,ga ext
  style people fill:#ffffff,stroke:#08427b
  style ctb fill:#eef4fb,stroke:#1168bd,stroke-dasharray:5 5
  style producerpc fill:#f4f4f4,stroke:#8c8c8c
  style consumerpc fill:#f4f4f4,stroke:#8c8c8c
  style online fill:#f4f4f4,stroke:#8c8c8c
```

## What sits inside the box

Community Tokens is four pieces of software. Three are built from its repository; the fourth, Caddy, is a pinned release that the repository configures (`deploy/remote.sh:41-46`):

- the pages: the landing page, the dashboard and the messenger, embedded in the gateway program (`web/web.go` (`Handler`), `web/messenger.go:32`, `cmd/ct-gateway/main.go:130-131`);
- the gateway, one Go program with a SQLite database, on one AWS server (`cmd/ct-gateway/main.go:26`, `:114-133`);
- Caddy, which holds the certificates, passes requests for `communitytokens.org` and every box host to the gateway on the same server, and answers `www.communitytokens.org` itself with a permanent redirect to `communitytokens.org` (`deploy/Caddyfile:38-42`, `:45-47`, `:50-57`);
- ct-agent, which each producer installs on their own computer (`deploy/install.sh:2-27`).

The box therefore spans two kinds of place: the server on AWS and every producer's computer. [4-deployment.md](4-deployment.md) shows where each piece runs.

## How a producer's computer is reached

A laptop at home can answer calls from the internet because ct-agent calls out once and holds that connection open; requests come back down the same connection.

1. ct-agent opens no listening port: its code has no `net.Listen`, `ListenAndServe` or `http.Serve` outside tests (search of `cmd/ct-agent`, `internal/agent`, `internal/engine`, `internal/hw` and `internal/proto`).
2. `ct-agent run` dials one WebSocket to `wss://communitytokens.org/agent/connect`. The dial carries the box token in an `Authorization: Bearer` header and `User-Agent: ct-agent/<version>` (`internal/agent/agent.go:53`, `:1435-1437`).
3. Caddy on the server ends TLS and passes the connection to the gateway on `127.0.0.1:8080`, with `flush_interval -1` so streamed bytes pass as they arrive (`deploy/Caddyfile:38-42`). The gateway accepts it at `/agent/connect` once the token's hash matches a box (`internal/gateway/api.go:164`, `internal/gateway/hub.go:472-495`).
4. The agent sends a `hello` frame with its card (the computer's name, its hardware, the engine's name, version and address, the shared models, and the agent version) and waits for `welcome` (`internal/proto/frame.go:113-131`; `internal/agent/agent.go:1264-1265`, `:1454-1468`).
5. The gateway answers a consumer's `GET /v1/models` itself, from the box's latest card, and sends the agent nothing (`internal/gateway/proxy.go:324-325`, `:445-460`). For each `POST /v1/chat/completions` it sends a `req` frame down the connection (`internal/gateway/proxy.go:406-407`, `:353`; `internal/gateway/hub.go:763-764`). The agent accepts only the model list, chat completions, image generations, speech, transcriptions, videos and a video job's status and content paths, and only the kinds its producer allows (`allow_endpoints`); it answers 404 to any other request (`internal/agent/agent.go:1700-1721`). It passes a chat to the engine on a loopback address as `POST /v1/chat/completions`, or, for an Ollama model it serves with thinking off and a request that chat carries whole, as Ollama's native `POST /api/chat` (tools and tool calls included; a request with `response_format`, a `tool_choice` that asks for a call or another field it would drop goes to `/v1/chat/completions` unchanged), and streams the answer back as `head`, `body` and `end` frames (`internal/agent/agent.go:1843-1866`, `:1909-1966`; `internal/agent/ollama_native.go:102-117`, `:861-884`). An image, speech, transcription or video call goes to the engine path of the same name.
6. Two HTTP clients reach the engine. Relayed chats, the read of each shared model's details for ThinkOff (`/api/show`), the thinking switch of each shared model (`POST /apply-template` on llama-server, `POST /tokenize` on vLLM, `GET /api/v1/models` on LM Studio, and `POST /v1/tokenize` then `GET /api/v1/models` on a server without a name; `internal/agent/thinkswitch.go`) and the native chat check go through the agent's engine client, which connects only to loopback addresses, uses no proxy and follows no redirect (`internal/agent/agent.go:330-343`, `:395`, `:777-781`, `:1169-1189`; `internal/agent/ollama_native.go:833`). Detection at enroll and at the start of `run` (`/api/version`, `/api/tags`, `/api/ps` and `/api/show` on Ollama, `/v1/models` on LM Studio, vLLM and llama-server, with `/version` on vLLM, `/props` on llama-server, and `/api/v1/models` for the context on LM Studio and on a server without a name, which a rescan reads again) goes through Go's default HTTP client, which has no loopback-only dialer and follows redirects (`internal/engine/engine.go:173-200`; `internal/agent/agent.go:619`, `:628`, `:1169`). The address it starts from is on 127.0.0.1: a fixed default, or one the agent checks first (`internal/engine/engine.go:22-25`; `internal/agent/agent.go:303`, `:586`).

[3-components-agent.md](3-components-agent.md) covers the agent's parts, and [5-dynamic-chat-call.md](5-dynamic-chat-call.md) follows one call from end to end.

## People and outside systems

| Element | Kind | What it is | Source |
|---|---|---|---|
| Producer | Person | Someone who shares a language model engine on a computer they own. They start on the landing page with an invite from the operator or from the owner of another box, run the install command it gives, and leave `ct-agent run` serving. | `web/index.html` (`#share-your-computer`); `deploy/install.sh:2-27`; `internal/gateway/enroll.go:215-296` |
| Consumer | Person | Someone who uses a shared model. They take an API key from the landing page, then call a box from their own code, from the dashboard's Try it, or in the messenger. | `web/index.html` (`#get-an-api-key`); `internal/gateway/api.go:478-518`; `web/dashboard.js` (`tryIt`); `web/chat/messenger.js:1537-1540` |
| Operator | Person | Whoever holds the server's SSH key and the AWS profile. Creates the AWS resources, deploys releases and runs the admin commands. | `deploy/aws/create-infra.sh:8-9`; `deploy/deploy.sh:6-9`; `deploy/admin.sh:1-13`; `internal/gateway/admin.go:22-62` |
| Community Tokens | The system | The pages, the gateway with its database, Caddy, and ct-agent. | `cmd/ct-gateway/main.go:114-133`; `deploy/Caddyfile:38-57`; `cmd/ct-agent/main.go:29-45` |
| Ollama, LM Studio, vLLM or llama.cpp's llama-server | Outside system, on the producer's computer | The language model engine. ct-agent looks for Ollama at `http://127.0.0.1:11434`, then LM Studio at `http://127.0.0.1:1234`, vLLM at `http://127.0.0.1:8000` and llama.cpp's llama-server at `http://127.0.0.1:8080`. It probes the four ports together; when more than one answers, the producer chooses, and with no terminal the engine that has a model loaded wins (`--engine URL` names one). It names each engine from the server's own replies. | `internal/engine/engine.go:22-40` |
| OpenAI-compatible client | Outside system, on the consumer's computer | Any program that speaks the OpenAI chat completions API. The landing page shows two, filled in with the new key: a `curl` command and the `openai` Python library. | `web/app.js` (`renderExamples`); `internal/gateway/proxy.go:258-262` |
| AWS | Outside system | For the hub, region `ca-central-1` (Canada): one EC2 `t4g.small` server (Ubuntu 24.04, arm64, 20 GB disk), an Elastic IP, a security group, and Route 53 records for `communitytokens.org` and `*.communitytokens.org`. | `deploy/aws/create-infra.sh:3-6`, `:177`, `:202-237`, `:242-267` |
| Let's Encrypt | Outside system | The certificate authority Caddy uses, with no account email. | `deploy/Caddyfile:7-8` |
| GitHub | Outside system | Holds the public repository `economyofwisdom/communitytokens.org`, runs CI on every push and the nightly checks, and hosts the Caddy release the server installs. | `deploy/deploy.sh:59`; `.github/workflows/ci.yml:23-26`; `.github/workflows/nightly.yml:18-22`; `deploy/remote.sh:297` |
| Ubuntu package mirror | Outside system | The package source the server's Ubuntu image comes set up with; we haven't found apt settings in the repository. | `deploy/remote.sh:320-324` |
| Stripe | Outside system, optional | Hosts a payment link for a Donate button. The gateway accepts only a `buy.stripe.com` or `donate.stripe.com` link, and production starts the gateway without one. | `cmd/ct-gateway/main.go:93-94`; `internal/gateway/api.go:1203-1220`; `deploy/ct-gateway.service:15` |
| Google Analytics | Outside system, optional | Counts the visits to the pages of a gateway whose operator gave it a Measurement ID (ADR 0087). | `internal/gateway/visits.go`; `web/visits.go` |

## Every relationship

| # | From | To | Protocol and port | What crosses it | Source |
|---|---|---|---|---|---|
| 1 | Producer | Community Tokens | HTTPS, TCP 443, in a browser | Up: the invite, a box name, an optional display name and location, an optional owner key, then the confirmation code ct-agent prints. Down: the install command with the enrollment code, a browser secret, the facts of the computer that redeemed the code, and the owner key, shown once. | `web/app.js` (`start`, `pollStatus`, `confirm-form`); `internal/gateway/api.go:119`, `:121-122`; `internal/gateway/enroll.go:215-296`, `:402-432` |
| 2 | Producer | Community Tokens | HTTPS, TCP 443, `curl` in a terminal | `GET /install.sh` and `/dl/ct-agent-<os>-<arch>`, or the agent from the GitHub release a release's `install.sh` names. The script checks the SHA-256 the build stamped into it (ADR 0046), installs to `~/.communitytokens/bin`, then runs `ct-agent enroll` with the code and `ct-agent run`. | `deploy/install.sh:151-166`, `:202-203`, `:210-212`; `internal/gateway/api.go:162`, `:1148-1150` |
| 3 | Community Tokens (ct-agent) | Ollama, LM Studio, vLLM or llama.cpp's llama-server | HTTP on a loopback address: `127.0.0.1:11434`, `127.0.0.1:1234`, `127.0.0.1:8000` or `127.0.0.1:8080` | At enroll and at the start of `run` (and again when a new enrollment changes the shared models or the engine address): the engine's version, model list and model details, read through Go's default HTTP client; on engines other than Ollama, each shared model's thinking switch, and on Ollama, each shared model's details again and, in `run` only, when one turns thinking off, a native chat check, through the agent's loopback-only engine client. Every 30 s, or as `--rescan-every` says: the model list, and for a model that `run` shares anew, the same details and check. Per call: the chat request with its prompt (or an image, speech, transcription or video request), as `POST /v1/chat/completions` (or the path of the same name), or as Ollama's native `POST /api/chat` for a model the agent serves with thinking off, when the request holds only fields that chat carries; the answer streams back. A consumer's model list request stops at the gateway. | `internal/engine/engine.go:21-24`, `:84-106`, `:112-144`; `internal/agent/agent.go:330-343`, `:395`, `:619`, `:628`, `:777-781`, `:1169`, `:1241-1244`, `:1272-1290`; `internal/agent/ollama_native.go:825-844`, `:861-884`; `internal/gateway/proxy.go:324-325` |
| 4 | Consumer | Community Tokens | HTTPS, TCP 443, in a browser | `POST /api/keys` with `"accept": true` and a private label; the key comes back once. The landing page reads `/api/boxes` and `/api/stats` every ten seconds for its map and figures. The dashboard reads `/api/stats`, `/api/boxes`, `/api/activity` and `/api/ledger`. The messenger and the dashboard's Try it send chat calls with the key to `<box>.communitytokens.org/v1/chat/completions`. | `web/app.js` (`pollNetwork`, `key-form`); `internal/gateway/api.go:130-135`, `:151`, `:174-182`; `web/dashboard.js` (`tryIt`); `web/chat/messenger.js:1537-1540` |
| 5 | Consumer | OpenAI-compatible client | Outside the system | The key and a box's API address, which the landing page writes into its `curl` and Python examples. | `web/app.js` (`renderExamples`) |
| 6 | OpenAI-compatible client | Community Tokens | HTTPS, TCP 443, to `<box>.communitytokens.org` | `GET /v1/models`, `POST /v1/chat/completions` and, for boxes that share them, `POST /v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` and `/v1/videos` with `GET` of a video job, each with `Authorization: Bearer ctk_your_key`. The answer comes back as JSON or as a server-sent event stream. Each key gets 120 chat calls in any minute and 2000 in any 24 hours by default. | `internal/gateway/proxy.go:35-36`, `:164`, `:225-236`, `internal/gateway/ratewindow.go:22-44`, `internal/gateway/proxy.go:238-358`, `:537-560` |
| 7 | Operator | Community Tokens | SSH, TCP 22, as `ubuntu`, host key pinned in `deploy/aws/known_hosts`; HTTPS GETs | `deploy.sh` uploads a release and starts a deploy job. `admin.sh` runs `ct-gateway admin` with one of `invite`, `owner-invites`, `invites-off`, `invites-on`, `void-invites`, `invite-tree`, `pause-keys`, `key-rate`, `max-tokens`, `thinking-tokens`, `disable-key`, `enable-key`, `key-info`, `top-keys`, `disable-box`, `box-off`, `box-on`, `feature-off`, `feature-on`, `rotate-owner-key`, `release-name`, `donate-url`, `analytics-id`, `gateway-name`, `gateway-place`, `award`, `revoke`, `badges`, `title`, `profile`, `timings`, `box-health`, `box-health-reset`, `health-order`, `pool-trial`, `mcp-counts`, `vouch` and `revoke-vouch` (for a box, key or node), `add-node`, `disable-node`, `enable-node`, `nodes`, `approve-plugin`, `disable-plugin`, `enable-plugin`, `bind-plugin`, `unbind-plugin`, `plugins`, `pause-tools`, `tool-calls` or `tool-refusals`; an invite prints once on the operator's terminal. After a deploy, `deploy.sh` reads `/api/boxes`, `/install.sh` and `/dl/SHA256SUMS` over HTTPS. | `deploy/aws/create-infra.sh:100`; `deploy/deploy.sh:303-312`, `:347`, `:366-375`; `deploy/admin.sh:47-56`; `internal/gateway/admin.go:22-62` |
| 8 | Operator | AWS | HTTPS through the `aws` CLI, profile `communitytokens` | `create-infra.sh` imports the SSH public key and creates the security group, the server, the Elastic IP and the two DNS records. A GET of `checkip.amazonaws.com` reads the operator's address for the SSH rule. | `deploy/aws/create-infra.sh:8-9`, `:196-267`; `deploy/deploy.sh:149-150` |
| 9 | Operator | GitHub | git to the `origin` remote; HTTPS through `gh api` | Pushes; `git fetch` and `git ls-remote` to prove the commit is pushed; two kinds of read-only GET, every page of the commit's `ci-status` check runs and of its workflow runs, which make up the release gate. | `CLAUDE.md:50`; `deploy/deploy.sh:177-203`, `:206-255` |
| 10 | Community Tokens | AWS | Hosting; DNS | The server runs on the EC2 instance, behind a security group with TCP 80 and 443 open to all and TCP 22 open to the operator's address. Route 53 answers `communitytokens.org` and `*.communitytokens.org` with the Elastic IP (TTL 300), so every box name reaches the same server. | `deploy/aws/create-infra.sh:202-237`, `:63-70` |
| 11 | Community Tokens (Caddy) | Let's Encrypt | ACME over HTTPS | Certificate requests for `communitytokens.org` and `www.communitytokens.org`, and for each box host on its first visit once the gateway's ask endpoint answers 200 for that name. | `deploy/Caddyfile:7-14`, `:38-57`; `internal/gateway/api.go:332-358` |
| 12 | Community Tokens (deploy job on the server) | GitHub | HTTPS | Caddy 2.11.9 for linux/arm64, checked against a pinned SHA-256 and SHA-512, fetched only when the installed Caddy is another version. | `deploy/remote.sh:41-46`, `:291-308` |
| 13 | GitHub (Actions) | Community Tokens | HTTPS, TCP 443 | Every night at 10:17 UTC: `GET /`, `GET /api/boxes`, `GET /dashboard`, and a TLS handshake that checks the certificate has more than 14 days left. | `.github/workflows/nightly.yml:18-22`, `:172-201`; `check.sh:95`, `:823-890` |
| 14 | Community Tokens (deploy job on the server) | Ubuntu package mirror | apt | Only when `sqlite3` is missing: `apt-get update`, which downloads the package indexes, then `apt-get install sqlite3`, for database backups. | `deploy/remote.sh:320-324` |
| 14a | Community Tokens (nightly copy on the server) | AWS S3 | HTTPS, signed with the server's instance role | Each night, one compressed copy of the database to the gateway's own bucket in its own region, once `deploy/aws/backup.env` names one (ADR 0061). | `deploy/ct-backup.sh:112-120`, `:160-193` |
| 14b | Community Tokens (the steward's mails, on the hub) | AWS SNS | HTTPS, signed with the server's instance role | When something waits for the Showcase, a mail for the steward with what the maker typed, and one for each request for an invite (ADR 0099), once `deploy/aws/alert.env` names a topic. SNS mails it to the address that confirmed the subscription, which this server cannot read (ADR 0090). | `deploy/ct-alert.sh`, `deploy/ct-alert.service` |
| 15 | Community Tokens (pages) | Stripe | A link in the page | Shown only when the gateway starts with `--donate-url`. The visitor's browser follows the link, and the gateway sends Stripe nothing. Production passes no link: `GET https://communitytokens.org/api/site` answered `{"donate_url":""}` on 11 December 2026, so the pages show no Donate button; the answer cap adds a `max_tokens` field to that answer. | `cmd/ct-gateway/main.go:93-94`; `internal/gateway/api.go:1167-1213`; `web/common.js` (`siteInfo`); `deploy/ct-gateway.service:15` |
| 16 | Community Tokens (pages, in the visitor's browser) | Google Analytics | HTTPS, from a sandboxed frame | Only after `admin analytics-id`. The page's public address and title, the origin of the site that led there, a campaign's short words, a random number for the visit and the names of a few steps. [6-security-privacy-and-limits.md](6-security-privacy-and-limits.md) lists what is left out. | `web/visits.js`; `web/visits-frame.js`; `internal/gateway/visits.go` |

## Boundaries worth knowing

- The gateway program exchanges packets with loopback addresses only: its systemd unit sets `IPAddressDeny=any` and `IPAddressAllow=localhost`, and binds ports 8080 and 8081 (`deploy/ct-gateway.service:57-63`). Caddy is the piece that faces the internet and talks to Let's Encrypt.
- Prompts and answers pass through the gateway without being stored: a ledger row holds counts and timings (`internal/gateway/proxy.go:464-484`). Caddy keeps no access log, and its logger deletes keys, enrollment secrets and the enrollment code from any request it writes (`deploy/Caddyfile:21-35`).
- We haven't found AWS or SSH access in the GitHub workflow files. Deploys and admin commands run from the operator's computer (`.github/workflows/ci.yml`, `.github/workflows/nightly.yml`, `deploy/deploy.sh`, `deploy/admin.sh`).
- The invite reaches the producer outside the system: `admin.sh invite` prints it once on the operator's terminal, or the owner of a box makes one with their owner key and sends it on (ADR 0086), and the producer types it into the landing page's masked invite field (`internal/gateway/admin.go:92-103`; `web/app.js`, `invited` and `start`).

[6-security-privacy-and-limits.md](6-security-privacy-and-limits.md) covers secrets and limits in full, and [7-delivery-and-gates.md](7-delivery-and-gates.md) covers CI and deploys.

## Direction: community gateways

Part of this section is built and part is a plan. Three gateways run today, in Vancouver, Frankfurt and Singapore. The one on the AWS host described above is shown on the site as the "Vancouver Community Gateway" (the `gateway_name` setting, [ADR 0009](../adr/0009-operator-settings-in-the-database.md)). It is also the hub: the other gateways enroll with it, and its dashboard lists them ([ADR 0052](../adr/0052-constellation-of-community-gateways.md)). Every producer's agent dials out to the gateway its box enrolled at.

### City gateways

The same scripts deploy each city's gateway ([ADR 0062](../adr/0062-regional-gateways-from-one-set-of-scripts.md)). Each is a server of its own with its own database, keys, invites and backup bucket. A person picks a gateway by its address, and an invite, a code or a key works at the gateway that issued it.

| Gateway | Address | AWS region | Status |
|---|---|---|---|
| Vancouver Community Gateway, the hub | `communitytokens.org`; `vancouver.communitytokens.org` sends a page load there and answers the API and the agents directly | `ca-central-1` | Running |
| Frankfurt Community Gateway | `frankfurt.communitytokens.org` | `eu-central-1` | Running since 24 December 2026 |
| Singapore Community Gateway | `singapore.communitytokens.org` | `ap-southeast-1` | Running since 24 December 2026 |

```mermaid
flowchart LR
  subgraph vanc["Vancouver, ca-central-1"]
    hub["Vancouver Community Gateway<br/>communitytokens.org, the hub"]
  end
  subgraph fra["Frankfurt, eu-central-1"]
    fgate["Frankfurt Community Gateway<br/>frankfurt.communitytokens.org"]
  end
  subgraph sin["Singapore, ap-southeast-1"]
    sgate["Singapore Community Gateway<br/>singapore.communitytokens.org"]
  end
  vbox["Boxes enrolled at Vancouver"]
  fbox["Boxes enrolled at Frankfurt"]
  sbox["Boxes enrolled at Singapore"]
  vbox -->|"agent dials out"| hub
  fbox -->|"agent dials out"| fgate
  sbox -->|"agent dials out"| sgate
  fgate -->|"signed heartbeat, counts only"| hub
  sgate -->|"signed heartbeat, counts only"| hub

  classDef planned fill:#fff1c7,stroke:#a07800,color:#111111
  class fbox,sbox planned
```

Yellow boxes are still to come: both cities opened with no computer enrolled. Enrollment at the hub, heartbeats and the list of gateways are built. Sending a call from one gateway to another is planned ([#58](https://github.com/economyofwisdom/communitytokens.org/issues/58)).

### Gateways in community centres

The plan is one gateway per community ([#55](https://github.com/economyofwisdom/communitytokens.org/issues/55)). A community gateway sits in a community centre and aggregates the compute its community has nearby, from a small data centre to the computers people share. An AI user connects to the gateway of their own community. Community gateways are also planned to network with each other, so an AI user in one community can reach compute in another.

```mermaid
flowchart LR
  subgraph van["Vancouver community centre"]
    vgw["Vancouver Community Gateway"]
    vdc["Small data centre<br/>compute provider"]
    vpc["People's computers<br/>compute providers"]
    vuser(["AI users in Vancouver"])
  end

  subgraph fv["Fraser Valley community centre"]
    fgw["Fraser Valley gateway"]
    fdc["Small data centre<br/>compute provider"]
    fpc["People's computers<br/>compute providers"]
    fuser(["AI users in the Fraser Valley"])
  end

  vdc -->|"shares compute"| vgw
  vpc -->|"shares compute"| vgw
  vuser -->|"connects to the local gateway"| vgw
  fdc -->|"shares compute"| fgw
  fpc -->|"shares compute"| fgw
  fuser -->|"connects to the local gateway"| fgw
  vgw <-->|"gateway-to-gateway link"| fgw

  classDef planned fill:#fff1c7,stroke:#a07800,color:#111111
  class fgw,vdc,fdc planned
```

Yellow boxes are planned. The Vancouver Community Gateway and the people's computers run today, with the gateway on AWS outside any community centre, as the Frankfurt and Singapore gateways are. The Fraser Valley gateway is the second example named in [#2](https://github.com/economyofwisdom/communitytokens.org/issues/2); its display name is open. The community centres, the small data centres and the links between gateways are planned.

| Part of the plan | Status | Tracked in |
|---|---|---|
| One gateway per community, each in its community centre, aggregating local compute | Planned | [#55](https://github.com/economyofwisdom/communitytokens.org/issues/55) |
| Deploy a gateway for a named community | Built for city gateways: Frankfurt and Singapore run ([ADR 0062](../adr/0062-regional-gateways-from-one-set-of-scripts.md)) | [#56](https://github.com/economyofwisdom/communitytokens.org/issues/56) |
| A gateway enrolls at the hub, sends signed heartbeats and appears in the hub's list | Built ([ADR 0052](../adr/0052-constellation-of-community-gateways.md)) | [#56](https://github.com/economyofwisdom/communitytokens.org/issues/56) |
| An AI user or compute provider finds and joins the local gateway | Partly built: a compute provider chooses a gateway on the enrollment form or from `ct-agent gateways` ([ADR 0063](../adr/0063-a-person-chooses-the-gateway-and-the-hub-vouches-for-its-address.md)) | [#57](https://github.com/economyofwisdom/communitytokens.org/issues/57) |
| Community gateways send calls to each other | Planned | [#58](https://github.com/economyofwisdom/communitytokens.org/issues/58) |
| Who runs a community gateway | Planned | [#59](https://github.com/economyofwisdom/communitytokens.org/issues/59) |
| A direct encrypted tunnel becomes the default connection, with gateways based in communities | Planned | [#2](https://github.com/economyofwisdom/communitytokens.org/issues/2) |

Until the tunnel ships, the call path is the one drawn above: Caddy ends HTTPS on the gateway host, and each call crosses the gateway.

## Links that leave the site

The pages also carry plain links: the Creative Commons licence (`web/index.html`, the footer), and the Compute Community Centre for the People proposal on the Foundation's site, `https://economyofwisdom.org/compute-community-centre/` (`web/index.html`, `#compute-community-centre`). A visitor's browser opens them when clicked; the system sends those sites nothing.

## Source of truth

- `cmd/ct-gateway/main.go`
- `cmd/ct-agent/main.go`
- `internal/agent/agent.go`
- `internal/agent/ollama_native.go`
- `internal/engine/engine.go`
- `internal/gateway/api.go`
- `internal/gateway/admin.go`
- `internal/gateway/enroll.go`
- `internal/gateway/hub.go`
- `internal/gateway/proxy.go`
- `web/web.go`
- `web/messenger.go`
- `web/index.html`
- `web/app.js`
- `web/common.js`
- `web/dashboard.js`
- `web/chat/messenger.js`
- `deploy/Caddyfile`
- `deploy/ct-gateway.service`
- `deploy/install.sh`
- `deploy/deploy.sh`
- `deploy/admin.sh`
- `deploy/remote.sh`
- `deploy/aws/create-infra.sh`
- `deploy/aws/known_hosts`
- `.github/workflows/ci.yml`
- `.github/workflows/nightly.yml`
- `check.sh`
- `CLAUDE.md`
