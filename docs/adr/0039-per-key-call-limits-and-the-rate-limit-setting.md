# 0039. Per-key call limits, and the rate-limit setting

## Status

Proposed. Amended 2026-12-31 by ADR 0111: reads of a video job, its status and
its file, spend none of a key's calls and have an allowance of their own.

## Context

Until 15 December 2026 a consumer key got 20 calls a minute and 200 a day,
fixed in code. PR #176 (commit `ae1aae3`) raised the defaults and added
`ct-gateway admin rate-limit`, for parallel batch work across several boxes
(#169). It said the setting follows ADR 0009. The records gave none of the
figures, the reason or the command, and ADR 0009 names three settings and the
key rate (#243).

On 17 December 2026 production's `/api/site` reported 600 calls a minute and
10,000 a day.

## Decision

- A key gets 120 calls in any minute and 2,000 in any 24 hours by default:
  `DefaultPerMinute` and `DefaultPerDay` in `internal/gateway/proxy.go`.
- Calls to boxes count against the limit (chat, images, speech,
  transcriptions and videos), and so do a browser tab's chat calls and plugin tool calls.
  A unified call counts once, whatever boxes failover tries. Model lists and
  video status reads are free. A key past either figure gets 429 "rate limit".
- `ct-gateway admin rate-limit PER_MIN PER_DAY` writes the settings
  `rate_limit_per_minute` (1 to 10,000) and `rate_limit_per_day` (`PER_MIN`
  to 1,000,000). `--clear` removes both, and the defaults apply again.
- The settings follow ADR 0009: the gateway reads them at most once in
  `capTTL` (2 seconds), checks them again on read, and needs no restart.
- The counts live in the gateway's memory, in rolling windows. A restart
  clears them.
- `/api/site` gives the limits in force as `rate_per_minute` and
  `rate_per_day`, and the landing page reads them from there. Docs give the
  defaults and point to `/api/site` for the figures in force.
- `/mcp` keeps its own window per key, 300 requests a minute, apart from this
  setting.

ADR 0009 stays as written: its list of settings records what existed when it
was accepted. This record adds the two.

## Consequences

- One key can run batch work across several boxes at once without a 429 at
  the 21st call.
- The steward raises or lowers the limits for an event in one command, with
  the gateway running.
- A key can spend more of a producer's time than before. Each box's slots
  (two by default) and its queue (up to 20 waiting) still bound what one box
  takes.
- `TestKeyLimitFigures` in `docs/keylimits_test.go` fails when a line under
  `docs/design/`, `docs/architecture/` or `docs/demo/` gives other figures as
  the default.

## Alternatives considered

- Keep 20 and 200. A batch job across a pool reaches 20 calls in seconds.
- A `serve` flag. Each change restarts the gateway, which drops the boxes'
  tunnels (ADR 0009).
- Store the counts in the database, so a restart keeps them. Each call would
  write a row, for a limit that a restart resets by at most one window.
