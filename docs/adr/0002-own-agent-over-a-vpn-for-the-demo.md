# 0002. Producers connect through an outbound agent of our own for the demo

## Status

Accepted by Sev, 2026-12-10 (demo design, "Decided in conversation", item 4)

## Context

Sev, 2026-12-10, in `docs/design/2026-12-10-demo-design.md`: "I run an LLM on
my laptop. I go to [communitytokens.org]. I enroll my computer in it and then
I have an API that anyone else can use." The demo is on Wednesday 16 December
2026 at the Vancouver AI Meetup, one week after the design.

A producer's computer sits behind a home router or venue Wi-Fi, where a
consumer cannot reach it. The design counts as a failure, even if the demo
works, a demo that depends on "a port forwarded at home". The earlier private
access one-pager proposed Headscale for production.

The enrollment rulings below come from the demo plan's ledger
(`.superpowers/sdd/2026-12-10-demo/progress.md` in the ct-demo worktree,
rulings of 2026-12-10 for Tasks 4 and 5). Both answer the same risk: the
producer's enrollment is shown on a projector.

## Decision

- Producers run `ct-agent`, a Go binary of our own, built with
  `CGO_ENABLED=0` for darwin/arm64, darwin/amd64, linux/arm64 and
  linux/amd64.
- The landing page shows one command,
  `curl -fsSL https://communitytokens.org/install.sh | sh -s -- <code>`.
  `install.sh` downloads the agent into `~/.communitytokens/`, checks it
  against `SHA256SUMS`, enrolls and starts serving. It needs no administrator
  rights and writes only inside `~/.communitytokens`.
- The agent dials out to the gateway over HTTPS on port 443 and holds a
  WebSocket at `/agent/connect`. The producer's computer opens no port, and
  its address appears in no DNS record.
- Over that socket the gateway relays requests as JSON frames multiplexed by
  request id. The agent forwards `GET /v1/models` and
  `POST /v1/chat/completions` only, only to an engine on 127.0.0.1, and only
  for the models the producer chose to share.
- The agent sends a heartbeat every 15 seconds. The gateway marks the box
  offline after 45 seconds without one, or when the connection closes. The
  agent reconnects by itself with backoff.
- Enrollment takes an invite code from Sev and a single-use enrollment code
  that lives 10 minutes. Redeeming the code returns a 6-character
  confirmation code (Crockford base32, stored hashed) to the agent, which
  prints it; the producer types it at Confirm in the browser that started the
  enrollment, and five wrong codes expire the enrollment. The box goes live
  only after Confirm.
- A taken box name is claimed by possession: the agent presents the box's
  current box token, or the browser presents the box's owner key. Without
  either the gateway answers 409 and names `ct-gateway admin release-name`.
  The `machine_id` the agent reports is information only.

## Consequences

- A producer's computer needs the engine and the agent, and one command
  enrolls it.
- Every call passes through the gateway, which carries the bandwidth and sees
  each request on its way to the box. The gateway stores no prompt or answer
  text (definition of done, item 5); the producer's computer can read the
  prompts, and the landing page says so before it issues a key.
- The relay protocol is ours: framing, cancel, heartbeat and reconnect are our
  code and need our tests. Fuzz targets cover the frame decoder, the model-key
  check, the request shaper and the usage meter; the nightly runs each for
  60 s.
- The agent runs in the foreground, so closing its terminal takes the box
  offline, which the demo shows. A launchd or systemd user service comes
  after the demo (design, "After the demo"). Amended by ADR 0107:
  `ct-agent service install` writes that service, and `ct-agent pause` keeps
  the connection and takes no calls.
- A producer who loses both the agent's configuration and the owner key needs
  Sev to release the name. Amended by ADR 0069: a producer who holds both takes
  the box off the network themselves with `ct-agent leave`, and one who lost
  either needs the operator to release the name.

## Options turned down

- Headscale with Tailscale: kept as the direction for production, out of the
  one-week, one-command demo (design item 4).
- frp: turned down for the same reason (design item 4).
- WireGuard or any other VPN (design, "Out of the demo").
