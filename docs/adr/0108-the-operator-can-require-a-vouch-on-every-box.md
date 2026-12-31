# 0108. The operator can require a vouch on every box for an incident

## Status

Proposed. It carries out proposal 4 of issue #241. It amends ADR 0013 (whom the boxes take during an incident) and ADR 0009
(a call is refused when `require_vouch` cannot be read, in place of the setting's default).

## Context

ADR 0013 lets a producer close a box to keys without a vouch, with `ct-agent --vouched-only`. Boxes are open by default, and
on 17 December 2026 every box on the hub was. In an incident the operator could disable one key (`disable-key`), stop new
ones (`pause-keys`) and lower the limits for everyone (`rate-limit`), which slows vouched keys and box owners as well. To keep
the computers for people that somebody vouches for, each producer had to start their agent again.

Issue #241 also proposes a shared budget for keys without a vouch.

## Decision

- `ct-gateway admin require-vouch on|off` stores the setting `require_vouch`, as `pause-keys` stores `keys_paused`. It is off
  by default, stays as set over a restart, and works on one gateway.
- While it is on, every box takes the keys that a `--vouched-only` box takes under ADR 0013: a vouched key, and the owner key
  of any enabled box, the box's own included.
- Shared browser tabs take the same keys while it is on. They are people's computers too, and a pool call may ask for either
  kind, so calls that the boxes refuse would otherwise move to the tabs.
- One check, `callerAccess.mayCall` in `internal/gateway/vouch.go`, decides for every route that sends a call to a box or a
  tab: a box's address, the pool, the video job reads and a tab's address. The pool's model list and `/api/pool/order` ask it
  too and leave out what the key cannot call. A box's own `GET /v1/models` still lists its models to every key, as it does on
  a `--vouched-only` box. Plugin tools, sharing a tab and the showcase ask for a vouch at all times and stay as they are.
- The refusal is the 403 of ADR 0013 with words that hold for the gateway: `This gateway takes vouched keys and box owners
  only for now. Share your key's label, abc123, with someone who runs a box and ask them to vouch for it.` The messenger shows
  them as they come. The pool gives it too when paused boxes are all that match the call, since a key without a vouch would
  gain nothing from the wait. A vouched key gets the 503 of a paused pool, with `Retry-After` when a box gave a time.
- `vouched_only` on the cards and in `/_/status` stays what the producer declared.
- The proxy reads the setting together with the call limits, at most once in `capTTL` (2 seconds). A change applies within
  that time, and a call adds no read of the setting.
- **When the setting cannot be read, the call is refused** with 500 `internal error`, and the next call reads again. ADR 0009
  has an unreadable setting fall back to its default. Here the default is off, which would send calls to the computers that
  the operator is guarding. The call limits come from the same read and refuse the call in the same way, so for chats and
  other counted calls this adds no new failure. A 403 in the words of the switch would claim something that the gateway has
  not read.

## Consequences

- One command guards every computer on a gateway, and vouched keys and box owners go on as before.
- It shuts out everybody else, the messenger's visitors and apps without a vouch included, so it is for an incident. It has
  no end time: the runbook in `docs/operations.md` names the command that ends it.
- While it is on, each call reads the caller's trust, as a call to a `--vouched-only` box does.
- Calls already running or queued finish. A key without a vouch cannot read its video job until the switch is off.
- The pages do not know of the switch. They still offer the free chat and call a box open as its producer declared, and a
  visitor learns of the switch from the 403.
- The video job reads and the pool's model list count against no limit and read no settings before. They now fail when the
  settings cannot be read.
- A gateway rolled back to an earlier release ignores the setting.

The shared budget of issue #241 waits for its size, which the maintainer sets. Keys without a vouch keep the full limits
until then.

## Options turned down

- **Mark every card `vouched_only`.** The card says what the producer declared (definition of done, item 6).
- **Leave the browser tabs open.** Refused calls would move to them.
- **Keep the last value read when a read fails.** A gateway has none until its first read, and the call limits refuse the call
  anyway.
- **An end time, as `rate-limit --key` has.** An incident has no known length, and a switch that ends by itself could open the
  boxes in the middle of one.
