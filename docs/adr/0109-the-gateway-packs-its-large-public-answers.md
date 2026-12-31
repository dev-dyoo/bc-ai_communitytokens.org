# 0109. The gateway packs its large public answers, and a browser keeps a preflight for ten minutes

## Status

Proposed. It builds on ADR 0065 (who may call), ADR 0079 (our own files go out packed) and ADR 0102 (the price of a
request).

## Context

Issue #288 measured two costs of an open page.

- **Preflights.** The messenger calls a box or the pool with a key in a header, so the browser asks first (`OPTIONS`).
  Those answers had no `Access-Control-Max-Age`. In headless Chrome three calls at 0, 1 and 7 seconds drew two
  preflights, and one with `Access-Control-Max-Age: 600`. Each costs a trip to the gateway and back, 76 to 82 ms from
  where it was measured.
- **Size.** Every open dashboard asks for `/api/boxes` each 2 seconds. On 31 December 2026 that answer had 60,663 bytes,
  and 5,868 under gzip. The leaderboard had 18,929 and 1,888, the ledger 16,066 and 2,967, the latest events 10,913 and
  1,122.

The site's style sheets, scripts and fonts have gone out packed since ADR 0079, each packed once, and its pages go out
packed as well (ADR 0082). The program that runs a model in a browser tab, `web/vendor/web-llm.js`, went out whole,
6.8 MB, while the page names the size of a first download with 2.3 MB for it, the packed size (ADR 0093).

## Decision

- **A browser may keep the answer to a preflight for 600 seconds**, on a box's address, its `gateway.` address, and the
  pool's `/v1`. Who may call stays as ADR 0065 has it. The header stands on answers to `OPTIONS` alone.
- **The gateway packs the answers on a list, with gzip, for a client that asks for it.** `packs` wraps a route where
  `NewGateway` lists the routes: the boxes, one box, the ledger, the stats, the leaderboard, the heroes, the latest
  events, the badges, the published pages, the entries of makers and the constellation, on `gateway.<domain>`
  too. Each reads no key and shows everybody the same.
- **Every other route stays as it is.** An answer under gzip has a size that depends on what is in it, which can give a
  secret away to somebody who listens and can choose a part of the answer (the BREACH attack). So whatever makes a key,
  takes a key or answers an owner stays off the list, and so do `/v1`, `/mcp`, the connections of agents and nodes, and
  every stream. `/install.sh` and `/dl/` stay as they are too, since people and `deploy.sh` compare their bytes.
- **An answer below 1,400 bytes goes out as it is**, and so does an error. Either fits one packet.
- **The same answer is packed once while the gateway remembers it.** It keeps the last 32 packed answers by the SHA-256
  of what is in them. Whoever asks for one that is being packed waits for it, and another answer holds up nobody.
- **The headers say what came.** Each route on the list sends `Vary: Accept-Encoding`, packed or not. A packed answer has
  its own `Content-Length`, on `HEAD` too. `Cache-Control: no-store`, the CORS headers and the security headers stay. A
  request for a part (`Range`) gets plain bytes.
- **The program that runs a model in a tab goes out packed too**, once per run of the gateway, so the size that the page
  names is the size that comes.

## Consequences

- An open dashboard downloads about a tenth of what it did for the list of boxes.
- A change to who may call reaches a page that stays open within ten minutes.
- **`/api/boxes` is often packed again.** Each card holds `last_seen`, which moves with every frame from an online box.
  Twelve asks of the live gateway, about a second apart, brought 10 different answers on 31 December 2026. The shelf
  spares work where the answer stands still: for asks at the same moment, and for the stats and the leaderboard, which
  are computed at most once in 2 seconds. Each new list of boxes takes a place among the 32, so a busy gateway packs
  those again too.
- **One ask costs one packing at most, and the calls of an address bound the asks.** On an Apple M4 Pro, packing a list
  of boxes the size of the live one, 63 KB to 6 KB, took 0.21 ms. The list costs half a call (ADR 0102), so an address
  gets 12,000 a minute: about 0.04 s of one core each second. 100 open dashboards ask 50 times a second, about
  0.01 s. The gateway's own host was not measured. Finding a packed answer took 0.02 ms (`BenchmarkPackAnswer`).
- Questions that differ, such as `/api/ledger?limit=` with another number each time, cost a packing each as well, on top
  of the read from the database. The prices of ADR 0102 stay.
- The 32 answers take about 200 KB at the sizes of today, and the packed program 2.3 MB.
- A new public route with a large answer goes out plain until somebody wraps it. `TestSecretsAndStreamsStayPlain` holds
  routes that give or take a key, and the streams, to plain answers. `TestEveryListedRoutePacks` holds the list.
- Large request frames, the third part of #288, wait for a change of their own.

## Options turned down

- **`encode` in the Caddyfile.** It would pack each answer anew, and need a second list of what to leave alone beside the
  routes. The gateway packs its files and pages already, and a gateway behind another proxy (ADR 0102) keeps the gain.
- **zstd.** Go's standard library has no encoder for it, and gzip already leaves a tenth.
- **An hour or a day for a preflight.** It saves at most six questions an hour, and a mistake in who may call would stay in
  open pages as long.
- **An ETag on the API's answers.** They are `no-store`, so a browser keeps none to ask about.
