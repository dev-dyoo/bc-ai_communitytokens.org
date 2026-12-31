# 0102. Gateway DDoS hardening and optional AWS WAF

## Status

Proposed.

## Context

Each Community Tokens gateway runs Caddy in front of `ct-gateway` on one Linux host (an EC2 `t4g.small` on AWS, or any
Linux host under #493). Limits of their own guard `/v1`, `/mcp`, `/api/keys`, enrollment, invites, presence, showcase
entries, the desk and the rooms. Four gaps remained (#512):

1. Caddy had no header limit of its own, and an idle or a slow connection had Caddy's default times.
2. `ct-gateway` took headers of 1 MiB, had no ceiling on open connections or on the time a body takes, and none on the
   requests of one address for public reads, downloads and WebSocket handshakes.
3. `clientIP` took the last `X-Forwarded-For` entry alone. With a load balancer or another proxy in front of Caddy,
   every caller would have the proxy's address.
4. The deploy set no kernel settings for a flood of connections.

People share addresses. A café, a school or a meetup is one address, and so is a server that hosts apps. A first visit to
the landing page takes about 90 requests, 83 of them for files, and an open dashboard asks 180 times a minute. So a
limit that counts every request alike either stops a room full of guests or stops nobody.

AWS WAF cannot attach to an EC2 instance: it takes a load balancer or CloudFront in front. Per #493 a gateway stays
portable, so AWS WAF is an option beside what every host gets.

## Decision

- **Each network address has 6,000 calls a minute, and a minute's worth when it comes back.** A request to the API, to a
  box or to a page that is written for the visitor is one call. What comes out of memory is a tenth of one: a file of the
  site's pages, and the answers that are computed once for everybody (`/api/stats`, `/api/leaderboard`,
  `/api/browser-nodes`, `/api/banter`, `/api/site`). The list of boxes and the latest events, which every open dashboard
  asks for each 2 seconds, are half a call. A program to download is 20: whatever lies under `/dl/`, and the 7 MB model
  runner of a shared browser tab. A flood of files alone ends at 60,000 a minute. `ct-gateway admin ip-rate` sets the 6,000
  live, from 10 to 60,000. There is one bucket for each address, in a table of 16,384.
- **The whole ledger is added up at most once in 2 seconds** for the answers that take no key: `/api/ledger`,
  `/api/constellation` and the MCP tool that reads the ledger. A sum takes longer as the ledger grows, so its price in
  calls would be out of date soon. The rows themselves are still read for each request. A box that is disabled leaves the
  totals with the next sum.
- **What another site's page sees.** The question that a browser asks before a call from another site (`OPTIONS`) is free,
  since its answer is as cheap as a refusal and a refusal would end the call. A 429 carries the CORS headers of the answer
  (ADR 0065, ADR 0060), so a web app can read `Retry-After`.
- **An address is an IPv4 address or an IPv6 network of 64 bits**, for this limit and for every other limit per address: a
  provider hands a customer all of one. The keys and the showcase entries keep it in this form too.
- **An address has at most as many requests open as an eighth of the places that are free**, and never more than 1,024:
  agents, shared tabs, room streams and answers, each while it lasts. An address alone gets 850. The fuller the gateway,
  the smaller each share, so it takes about 60 addresses that hold all they get to fill it, where a fixed limit of 1,024
  fell to 8. The rule is the dynamic threshold with which switches share their memory (Choudhury and Hahne, 1998). The
  public listener takes 8,192 connections (`--max-conns`) and closes the next one at once, so Caddy answers 502 and nobody
  waits. One in 16 of them is no place, so a refusal still gets through.
- **Bodies and showcase pages hold at most 384 MiB of memory together**, and one address as much as is free: 192 MiB when
  it is alone, which is 19 of the largest sound files at a time. The gateway keeps a body until its call is answered. The
  next one gets 429 with `Retry-After`.
- **Everybody who reads a showcase page at the same time reads one copy.** A page may be 25 MiB, and ADR 0064 held one for
  each viewer. Reading it from the database costs a call for each MiB.
- **A caller has two minutes for each 64 KiB of a file or a showcase page.** Whoever takes nothing of an answer gives the
  place back.
- **A body has a minute to arrive, and a second more for each 8 KiB that came.** The largest sound file, 10 MiB, may take 21
  minutes, and the largest showcase page 64. The rest of a body that nobody wants has 2 seconds.
- **Trusted proxies.** `--trusted-proxies`, or `CT_TRUSTED_PROXIES` in the optional `/etc/ct/gateway.env`, names the
  proxies in front of Caddy. Read from the right, the first entry of `X-Forwarded-For` that is no trusted proxy is the
  caller. A network of everybody (`/0`) is refused, since a caller could then name any address. The journal says once when
  callers arrive under a proxy's or a private address.
- **Caddy** gives a request's headers 30 s and 64 KiB, and an idle connection 120 s. The 30 s are also the TLS
  handshake's, in which the first visitor to a new box waits for its certificate. Two drop-ins, `trusted-proxies*.conf`
  and `edge-proxy*.conf` in `/etc/caddy`, name a proxy in front and open a listener for it. Deploys leave them alone.
- **Kernel settings** (`deploy/ct-hardening.sysctl`): SYN cookies, longer queues, fewer SYN-ACK retries, a shorter FIN
  timeout, and no source routes or ICMP redirects. A deploy applies them and a rollback puts the earlier ones back.
- **AWS WAF by choice** (`deploy/aws/create-waf.sh`): a regional load balancer with a WebACL in front of Caddy. Its rules
  on bodies and on a missing User-Agent count and block nothing, since a prompt may hold HTML, a path or an address and a
  small program names no agent. Its limit for each address is 60,000 requests in 5 minutes, above the gateway's own. Every
  rule leaves sampling off. `--direct` leads DNS back to the server at any moment. Deploys then go to `ssh.DOMAIN`, a name that
  stays with the server.

## Consequences

- 100 people who open the landing page within two minutes behind one address, and stay, are all served
  (`TestVenueArrives`). So are 100 open dashboards, 200 computers that come back at once after a deploy, and 100 installs.
- A call with a key counts against its address too. The key's own limit, 120 a minute by default, is met first by up to 50
  keys at full use behind one address. A key whose limit the operator raises above 6,000 needs a higher `ip-rate`.
- More than about 100 dashboards that stay open behind one address need a higher `ip-rate`:
  [operations.md](../operations.md), "Before a meetup".
- A flood from many addresses still reaches the host. The limits keep each address small, and the cap keeps the gateway
  within its memory.
- A box cannot be called `ssh`.
- AWS WAF adds monthly AWS charges, and TLS for visitors then ends at Amazon.

## Options turned down

- **Every request counts one, 600 a minute.** Of 30 people who opened the landing page within a minute, 10 got a whole
  page.
- **A limit of its own for WebSocket handshakes.** With a burst of 20, the last of 200 computers behind one address came
  back four and a half minutes after a deploy. A handshake costs the gateway what any call does.
- **A listener that waits at its cap.** The kernel has accepted the connection by then, so a visitor hangs without an
  answer.
- **CloudFront in front of EC2.** Its origin response timeout, 60 s at most without a quota increase, ends streamed answers
  of ten minutes, and it leads the regions through a global configuration (ADR 0062).
- **AWS WAF for every gateway.** It breaks the portability of #493 and costs a volunteer's gateway money every month.
