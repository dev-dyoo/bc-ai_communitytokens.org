# 0059. Performance badges tell the public one dated yes and no figure

## Status

Proposed. It adds a public fact to what ADR 0035, ADR 0054 and ADR 0056 keep
for the operator and the box's owner. Those records stand.

## Context

A box that answers quickly, seldom fails and stays online earns no badge for it
(#392). The gateway already records what such a badge needs: the time and tokens
of each call, whose failure a call was, and when a box was connected.

Those figures are private. ADR 0035 keeps the per-hop timings for the operator,
ADR 0054 does the same for faults and abandoned chats, and ADR 0056 shows a box's
own figures to its owner. A badge is public, so its rule draws a public fact from
private records. The maintainer approved three badges on 23 December 2026, in
`docs/superpowers/plans/2026-12-23-performance-badges.md`.

## Decision

- **What the public sees.** The badge and when it was awarded, as with every
  badge: the page shows the day beside the badge, and the API, MCP and Recent
  Activity show the moment. For Speed Tuner and Clean Streak that is the end of
  the call that met the rule. All four show no speed, share, count or score with
  it. The rule's text gives the marks, which are the same for every box.
- **Fixed marks, so any number of boxes can hold a badge.** Position on the
  private ranking plays no part.

  | Badge | Rule |
  |---|---|
  | Speed Tuner | Of the box's last 100 served chats that report their tokens, at least 90 took 10 seconds or less for a standard answer |
  | Clean Streak | 100 calls in a row served, with no failure of the box between them |
  | Uptime Hero | Connected for at least 95% of some 7 days in a row |

- **A standard answer** is ADR 0058's: a call's time from its slot to its last
  byte, divided by its work, (150 + tokens) / 450. The mark is the 10 seconds
  that earn half marks there. The badge keeps its own copy of that number, so a
  later change to the score leaves the badge alone. Streamed answers and answers
  in one body both count, since few calls are streamed. #392 had proposed the time to the
  first word of streamed chats.
- **Three keys.** The 100 calls of Speed Tuner, and those of Clean Streak, come
  from at least 3 different keys. Calls with the box's own key and test calls
  are left out by the reader (`Store.PerformanceBatch`).
- **What ends a streak.** A failure through the box, by ADR 0054's rule, one the
  pool covered included. A cancelled or abandoned chat, a 429 and a caller's bad
  request neither end nor extend it. A row from before the gateway recorded
  faults ends it, so the count starts with records that can prove it.
- **Seven days online.** Connections that overlap count once. The 7 days all lie
  after the box was enrolled, so a new box waits for them.
- **The date** is the end of the call, or of the 7 days, at which the rule was
  first met. An earned badge stays when the box slows down later. A
  `box-health-reset` changes neither the badge nor the way to it.
- **Where it runs.** `internal/gateway/perf_badges.go` follows each box along the
  calls the score's reader walks, in the ledger's order, so the ledger is read
  once. It keeps the last 100 calls of each box for a badge it has yet to earn,
  in memory, and builds them again from the ledger at a start. The finished
  dates travel in the score book, which a check after a call reads with no lock.
  A badge can therefore arrive up to 10 minutes late, at the next sweep, and
  carries the right date. The sweep alone reads the connections. The database
  schema stays as it is.

## Consequences

- A badge says that a box once met a public mark. A box with many calls and no
  badge has yet to meet it, and a reader can work that out.
- A covered failure's record holds no key (ADR 0054). One caused by the owner's
  own pool call can therefore end the box's streak.
- Anyone can hold several consumer keys, so 3 keys show that calls came in under
  3 keys and prove no more. The gain from it is a badge.
- Speed Tuner trusts the engine's token count, as the score does. A box that
  overstates it looks quicker. On an older row with no slot mark, the time
  includes the queue, which counts against the box.
- Time the gateway itself was down counts against a box, since no connection was
  recorded. After a crash the open rows close at the next start, so that time
  counts for the box.
- The two folds took about 0.8 microseconds a call on an Apple laptop, for a box
  that never meets either rule: 0.25 s more on a first read of 300,000 calls.
  Once a badge's rule is met its fold does no more work.
- Uptime Hero reads all of a box's connections at each sweep until the box holds
  it.

## Options turned down

- **Good Handoff**, for answering calls another box had failed. The ledger holds
  no link between a covered failure and the call that answered it.
- **Back Online**, for a return after the pool had put a box last. It would tell
  the public that the box had done badly.
- **A figure or a level on the badge.** It would publish what ADR 0035 and
  ADR 0056 keep private.
- **A badge for a place on the ranking.** It would publish the ranking, and one
  box could hold it only by taking it from another.
- **A table of progress.** It would need a migration and care at each release of
  a name, for what the ledger already gives.
