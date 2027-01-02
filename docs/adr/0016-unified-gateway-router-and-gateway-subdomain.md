# 0016. Unified gateway /v1 router and gateway subdomain routing

## Status

Accepted

Amended 2026-12-25: a call to a browser tab fails, waits and ends as a call to a box does.

Amended 2026-12-31 by ADR 0111: a table holds the video jobs, for 30 days and through a restart, and the rule of who reads a job covers a box's own address too.

## Context

Callers on Community Tokens previously addressed one box at a time at `https://<box>.communitytokens.org/v1`. When several volunteer computers share the same model, an OpenAI SDK client had to track individual box hostnames, balance load across them and fail over by hand when a box disconnected.

Issue #166 asks for a unified OpenAI-compatible router so callers can treat the pool as a single endpoint, while Sev also requested the structured DNS layout `gateway.communitytokens.org` for the unified router and `<box>.gateway.communitytokens.org` for per-box addresses. Every existing agent, box card, browser client and direct `<box>.communitytokens.org` caller must keep working without changes.

## Decision

- **Dual unified endpoints:**
  - The gateway serves the unified OpenAI-compatible `/v1` router on both `https://gateway.<domain>/v1` and `https://<domain>/v1` (the apex domain).
  - Non-`/v1` paths on `gateway.<domain>` return HTTP 404, keeping the web site and `/api/*` routes on the apex domain.
- **Backward-compatible per-box hostnames and TLS:**
  - `Proxy.boxName` and `Gateway.boxPage` accept both `<box>.gateway.<domain>` and legacy `<box>.<domain>` identically.
  - `reservedNames` adds `"gateway"` so enrollment refuses the box name `gateway`.
  - `/internal/tls-ask` approves `gateway.<domain>` and `<box>.gateway.<domain>` (for enrolled boxes) alongside the apex, `www.<domain>` and `<box>.<domain>`. Existing Route 53 wildcard DNS (`*.communitytokens.org`) and Caddy on-demand TLS cover these hostnames with no infrastructure change required.
  - `Gateway.boxURL` keeps returning `scheme://<box>.<domain>` so existing cards, enrollment links and browser tests remain backward compatible.
- **Least-loaded fleet routing with pre-first-byte failover:**
  - `GET /v1/models` returns the deduplicated union of models across eligible online dedicated boxes with `replicas`, `nodes` and `capabilities`, plus the virtual `auto` alias and a top-level `nodes` summary listing each online node with its `node_kind`, `models` and `capabilities`.
  - `POST` calls to `/v1/chat/completions`, `/v1/images/generations`, `/v1/audio/speech`, `/v1/audio/transcriptions` and `/v1/videos` rank eligible online dedicated boxes by free slot availability first, then lowest `in_flight + queue`, with round-robin tie-breaking.
  - `model: "auto"` picks the best eligible box and capability-matching concrete model (for example `whisper` for transcriptions and `kokoro` for speech on dual-model audio boxes, while skipping legacy `capabilities: []` boxes serving only non-chat models) and rewrites the request body before relaying.
  - Chat requests carrying client-side tool-calling fields filter out agents (`0.1.8+`) whose card reports `allow_tools: false`.
  - When multiple candidates exist, Pass 1 attempts non-blocking slot acquisition (`TryDo`) across ranked healthy candidates, failing over automatically on saturation (`ErrBusy`), pre-first-byte relay failures (`ErrOffline`, `ErrWentOffline`, `ErrTimeout`, `*AgentError`), engine `5xx`/`429`/`409` responses (an engine that runs one picture or video job at a time answers `409` while it is busy, #298), or `400`/`422` rejections on multimodal (`image_url`) chat calls. When every healthy candidate is busy, Pass 2 queues on the least-loaded healthy candidate (`Do`) before falling back to any recently cooled replica.
  - Ephemeral in-memory cooldowns track per-`(box, model)` failures (30 s on `5xx`/`429`/`409`/relay failures; 2 min vision-only cooldown on multimodal `400`/`422`, leaving plain-text calls unaffected) so a fast-failing replica cannot create a least-loaded blackhole.
  - Rate limits apply once per unified request, and failed pre-first-byte failover attempts leave consumer responses clean.
- **Observability, attribution and async video follow-ups:**
  - Unified responses include `X-CT-Box`, `X-CT-Model` and `X-CT-Node-Kind` headers (exposed via `Access-Control-Expose-Headers`), inject a top-level `communitytokens` object (`{"node", "model", "node_kind"}`) into 2xx JSON and SSE responses (an SSE line longer than 8 MiB, or a JSON answer with over 8 MiB of white space before its first key, passes through unchanged without the object, and the headers still name the box), and attribute ledger rows, media metering and badge checks to the serving box.
  - Async `POST /v1/videos` responses that return a job `id` record an ephemeral in-memory mapping `jobID -> (box, model, keyID)` (pruned by TTL, storing zero prompt or media data) so subsequent `GET /v1/videos/{id}` and `GET /v1/videos/{id}/content` calls on the unified endpoint route back to the originating box only for the creating key (or box owner).
- **Opt-in `BrowserNode.exe` (`wasm-tab`) boundary:**
  - Dedicated `ct-agent` boxes handle default unified routing. Test boxes (`test-*`) stay excluded from fleet routing.
  - Callers opt into vouched `BrowserNode.exe` tabs explicitly with `X-CT-Node-Kind: wasm-tab` (or `any`), or by prefixing the model with `browser:` (for example `browser:auto`).
  - A tab's call has the safeguards of a box's call. The gateway holds up to 8 MiB of the answer for a slow caller and fails the call past that, so no word goes missing under a 200. A failed call gives the caller the error, as the reply's status or as the last event of a stream that has begun, and writes a ledger row with the status.
  - When a call ends before the tab has finished it, the gateway sends the tab `{"type":"cancel","req_id":...}` and holds its one slot until the tab's `done` or `error` for that call, for up to 90 seconds. The next caller meets a tab that is free, or a 429. A page that knows no `cancel` still sends its `done`.
  - A tab keeps a box's heartbeat: a ping every 15 seconds, and the end of the connection after 45 seconds of silence. The page does not connect again by itself, so its owner presses Share this tab.
  - A share offers the one model it began with. Loading another model on the page stops the share first and says so.

## Consequences

- Standard OpenAI SDKs pointed at `https://gateway.communitytokens.org/v1` or `https://communitytokens.org/v1` can list models, share load across replicated boxes and survive pre-first-byte box disconnects transparently.
- Every enrolled box is reachable at both `<box>.gateway.communitytokens.org` and `<box>.communitytokens.org`, with zero changes needed in `ct-agent` or existing clients.
- `model: "council"` (multi-node Mixture-of-Agents synthesis) stays deferred to a follow-up pull request so the core router ships cleanly and thoroughly tested.

## Options turned down

- **Replacing `<box>.communitytokens.org` outright:** Switching card URLs or dropping legacy per-box routing would break existing SDK configurations, bookmarks and browser tests.
- **Routing `BrowserNode.exe` tabs into the default pool:** WebAssembly browser tabs have higher latency and single-slot constraints, so keeping them opt-in avoids surprising callers expecting dedicated GPU boxes.
- **Storing async video job routes in SQLite:** Keeping `jobID -> box` in bounded gateway memory avoids schema migrations and matches the gateway's minimal-storage design.
