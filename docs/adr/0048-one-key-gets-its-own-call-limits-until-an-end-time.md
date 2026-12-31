# 0048. One key gets its own call limits until an end time

## Status

Proposed

## Context

ADR 0039 gives every key the same pair of call limits: 120 a minute and 2,000
in 24 hours by default, or the pair `ct-gateway admin rate-limit PER_MIN
PER_DAY` stores in the settings `rate_limit_per_minute` and
`rate_limit_per_day`. A key with no vouch, a vouched key and a box's owner key
are refused at the same count (#238).

To raise one key's limits for a batch job, the steward had to raise every
key's, and the raise stayed until the command ran again: a stored pair has no
end time. On 17 December 2026 production's `/api/site` reported 600 a minute
and 10,000 a day. The admin had no command that read the stored pair back.

## Decision

- `ct-gateway admin rate-limit --key ID PER_MIN PER_DAY --for DURATION` stores
  one key's own pair with an end time, in a table of its own,
  `key_rate_limits` (`key_id`, `per_minute`, `per_day`, `until`, `set_at`). The
  keys table is unchanged. `ID` is the key's id or its ledger label, and a
  label that several keys share is refused with their ids, as `disable-key`
  refuses it (ADR 0047).
- Until its end time, the key's own pair stands in for the gateway-wide pair
  for that key, on every route that counts against the limit: a box's
  address, the unified address, a browser tab's chat and plugin tool calls.
  One count per key still covers all of them. From the end time on, the key
  gets the gateway-wide pair again.
- `--for` is required and runs from 1 minute to 30 days, written as a Go
  duration (`90m`, `12h`) or whole days (`7d`). A forgotten limit ends within
  a month, and running the command again replaces the pair and the end time.
- A key's own pair takes the gateway-wide ranges (`PER_MIN` 1 to 10,000,
  `PER_DAY` `PER_MIN` to 1,000,000) and may sit above or below the
  gateway-wide pair. A lower pair slows one key without disabling it.
- `rate-limit --key ID --clear` ends it early.
- `rate-limit --show` prints the stored gateway-wide pair (or none), the pair
  in force, and each key's own pair in force with its end time. It changes no
  row.
- The proxy reads the keys' own pairs in force with the two settings, at most
  once in `capTTL` (2 seconds), as ADR 0009 reads settings. A pair set or
  cleared applies within 2 seconds. An end time applies from that moment: the
  proxy compares it with the call's time.
- Each `rate-limit --key` that sets a pair deletes the rows whose end time
  has passed. `--show` and the proxy skip them.
- `/api/site` reports the gateway-wide pair alone. A key's own pair stays with
  the operator.
- The gateway-wide pair takes no end time, as ADR 0039 has it.

ADR 0039 stays as written. This record adds the pair for one key.

## Consequences

- The steward can lift one batch job's key for a week, and the rest of the
  gateway keeps 120 and 2,000.
- A raise for one key ends by itself. The gateway-wide pair still has no end
  time, and `--show` makes a forgotten one visible.
- The proxy reads one more table every 2 seconds, which holds one row per key
  with its own pair.
- A disabled key may hold its own pair. It gets 401 before the limit counts.

## Alternatives considered

- Columns on the keys table. Every key would carry two figures and a time
  that few use, and the key code that other changes touch would grow.
- An end time on the gateway-wide pair. The batch case wants one key raised,
  and an event raise for everyone stays one command to set and one to clear.
- An optional `--for`, with no end time when it is left out. That brings back
  the stored limit that stays in force for good.
- Limits by kind of key (vouched, owner, consumer). That is a policy for every
  key of a kind, and #238 asks for one key.
- Read a key's own pair from the database on each call. Each counted call
  would add a read, for a figure that changes by hand.
