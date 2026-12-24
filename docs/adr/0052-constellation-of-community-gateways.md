# 0052. Constellation of Community Gateways

## Status

Accepted. Amended by ADR 0060: the dashboard reads a peer's public box list from the
peer, and a heartbeat may carry the peer's declared place. Amended by ADR 0063: the hub's
steward approves each gateway's id and address together, and a heartbeat cannot change them.

## Context

Community Tokens is designed for independent communities (cities, campuses, co-ops, and regional networks) to run their own `ct-gateway` instances under local stewards (#55, #57, #58, #167). Until now, each gateway stood alone and `/dashboard` displayed only local boxes.

At the same time, `deploy/ct-gateway.service` runs `ct-gateway serve` with `IPAddressDeny=any` so the gateway process makes zero outbound network requests. Any Constellation listing mechanism needs to keep `ct-gateway serve` zero-egress on both the hub (`gateway.communitytokens.org`) and every participating steward's gateway, prevent uninvited spam entries, keep dashboard visibility strictly opt-in, and carry aggregate counts only without prompts, keys, or personal data.

## Decision

- **Invite-only enrollment at `gateway.communitytokens.org` (and apex):**
  - Hub stewards issue one-time invites (`ctgi_...`, stored only as SHA-256 hex in `gateway_invites`) via `ct-gateway admin gateway-invite NOTE`, which takes `--id ID --url URL`, or `--untied`, since ADR 0063.
  - `POST /api/constellation/enroll` (served on both `gateway.<domain>` and apex) consumes the invite atomically, validates the gateway slug (`3..32` lowercase letters, digits, hyphens) and bare `https://` origin URL, pins the steward gateway's 32-byte Ed25519 public key in `constellation_gateways`, and returns a scoped bearer token (`ctg_...`, stored only as SHA-256 hex) once.
  - Hub stewards manage enrolled gateways with `admin gateways`, `admin disable-gateway ID`, `admin enable-gateway ID`, and `admin remove-gateway ID`.
- **Separate opt-in `ct-gateway beacon` command keeps `ct-gateway serve` zero-egress:**
  - `ct-gateway beacon enroll|once|run|leave|status` runs as a separate opt-in command (storing its Ed25519 seed and `ctg_...` token with mode `0600`).
  - On each heartbeat, the beacon reads aggregate self counts from its local gateway's loopback `GET /api/constellation`, signs the exact UTF-8 JSON payload with domain separator `ct-constellation-v1\n`, and pushes `POST /api/constellation/heartbeat` to `https://gateway.communitytokens.org`.
  - The hub verifies the bearer token, enabled flag, Ed25519 signature against the pinned public key, matching `gateway_id`, and a 5-minute timestamp window before updating the gateway's summary.
- **Explicit opt-in dashboard visibility:**
  - `opt_in_dashboard` defaults to `false`. A gateway appears in public `GET /api/constellation`, MCP `ct_list_gateways`, and the `/dashboard` **Constellation of Gateways** Win95 window only while `opt_in_dashboard` is `true` and `disabled` is `false`.
  - Gateways whose last signed heartbeat is within 3 minutes show `online`; older entries show `offline` with `0` online boxes.
  - Stewards can opt out or delete their enrollment at any time via `ct-gateway beacon leave [--remove]` (`POST /api/constellation/leave`).
- **Counts only, zero prompts or personal data:**
  - Heartbeats carry aggregate counts, capabilities, deduplicated model names, declared gateway name, region, and `https://` origin URL. Prompt text, answer text, user keys, and personal identifiers stay strictly out of the protocol.
  - `/dashboard` isolates declared names, locations, and models in `<bdi>` elements and validates external gateway links as `https:` origins with `rel="noopener noreferrer"`.

## Consequences

- `ct-gateway serve` keeps `IPAddressDeny=any` and zero SSRF surface on both the hub and every participating community gateway.
- Community stewards can join `gateway.communitytokens.org` with one invite code and appear live on `/dashboard` and `/mcp` (`ct_list_gateways`), or withdraw immediately without coordination.
- The signed heartbeat format provides an authenticated foundation for future cross-gateway discovery and bounded spillover routing (#58, #167).

## Options turned down

- Hub polling each peer's `/.well-known/communitytokens.json` on a timer: requires lifting `IPAddressDeny=any` on the hub and introduces outbound SSRF risk against arbitrary operator-supplied URLs.
- Open uninvited self-registration directly onto the public dashboard: exposes the Constellation map to spam and spoofed gateways before vouching governance (#381) ships.
- Running outbound heartbeat loops inside `ct-gateway serve`: mixes network egress into the hardened gateway daemon instead of isolating egress to an explicit opt-in `beacon` process.

