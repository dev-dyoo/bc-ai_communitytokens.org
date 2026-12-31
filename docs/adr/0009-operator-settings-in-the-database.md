# 0009. Operator settings live in the database

## Status

Proposed. Amended by ADR 0108: a call is refused when `require_vouch` cannot be read, in place of the setting's default.

## Context

The gateway's operator values began as `serve` flags, which a systemd unit
sets: a change means editing the unit and restarting the gateway, which drops
open connections and the boxes' tunnels. PR #61 added the donate link as a
setting. Three values are meant to change while the gateway runs: the
Stripe donate link (`donate_url`), the answer cap (`max_tokens`) and the
gateway's display name (`gateway_name`). A fourth, the key rate, was already a
setting.

## Decision

- The `settings` table (`name TEXT PRIMARY KEY, value TEXT NOT NULL`) holds
  operator values. `SetSetting` upserts one and `Setting` reads one.
- The operator sets a value with `ct-gateway admin`: `donate-url`,
  `max-tokens` and `gateway-name`. `--clear` empties `donate_url` and
  `gateway_name`.
- The gateway reads a setting from the database at most once in `capTTL`
  (2 seconds), so a change applies within that time and needs no restart.
- Validation runs on write, in the admin command, and again on read:
  - `donate_url` passes `checkDonateURL`: https, host `buy.stripe.com` or
    `donate.stripe.com`, a path of letters, digits, `_`, `-` and `/`, no query
    string or fragment. The pages carry the same pattern as `DONATE_RE`, and a
    test compares the three copies.
  - `max_tokens` is a whole number from 1 to `maxTokensCeiling`.
  - `gateway_name` is 1 to 40 letters, digits, spaces, hyphens and
    apostrophes, with no space at either end.
- A setting that is unset, unreadable or holds a value the checks refuse falls
  back to the flag's value (`--donate-url`) or the built-in default.

## Consequences

- The operator changes a value in one command with the gateway running.
- The database is the one place the live values sit, so a backup of it carries
  them.
- A value written by another route, such as direct SQL, passes through the
  read-side check before a page sees it.
- A flag still sets the starting value. A setting overrides it while set.

## Alternatives considered

- A systemd flag only. Each change restarts the gateway, and the unit file
  holds the value apart from the database that the rest of the operator state
  uses (ADR 0003).
- A config file reloaded on a signal. It adds a second store and its own
  validation path for three values.
