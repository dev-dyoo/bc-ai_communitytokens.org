# 0056. An owner sees their own box's performance and rank, and the operator sees every box's

## Status

Proposed

## Context

A box's card and the leaderboard show how much it contributed. ADR 0035 keeps
the per-hop timings for the operator, and ADR 0054 does the same for faults,
abandoned chats and the pool's order. A provider therefore cannot see how well
their own box does.

The maintainer decided on 23 December 2026 (#404): performance rankings are
private. An owner enters the box's owner key on its hero profile and sees that
box in detail, with its rank as a position and a count. The operator sees
every box. The maintainer then asked for a hardware profiler beside the
ranking, opened with the same key. Later that day the score of ADR 0058 took
the place of the first ranking rule, which went by reliability from 100 calls.

## Decision

This extends ADR 0035 and ADR 0054: a box's own figures also reach its owner.

- **One reading.** `perfLedger` in `internal/gateway/performance.go` holds every
  figure, score and rank. The pool orders by it, `GET
  /api/boxes/{name}/performance` shows one box's part of it, and `admin
  performance` prints all of it. What a call is
  (served, failed through the box, abandoned) and the time to the first answer
  word come from two SQL expressions, `sqlOutcome` and `sqlWordMS`, which the
  pool's health record reads too.
- **Which calls count.** Test calls and calls made with an owner key of the
  box, a replaced one included, are left out, as the leaderboard leaves them
  out. So are calls from before the box was created, which belong to the
  name's earlier holder.
- **Reliability** is served / (served + failed + abandoned). Other cancels,
  429 and the caller's own errors count on neither side, as in ADR 0054.
- **Failures the pool covered** count as failures. Their record holds no key,
  so the gateway cannot tell whether the owner made the call. They count toward
  the score and toward the 20 calls a position needs.
- **All time** runs from the box's creation. A `box-health-reset` starts the
  score and its counts afresh and leaves this history alone. The page says so.
- **Rows from before the record.** The gateway has judged faults and abandoned
  chats since ADR 0054's `usage.box_fault`. An older row leaves it empty. An
  older 5xx may be a planned rest or an offline box, an older 499 may be an
  abandoned chat, and covered failures had no record at all. Counting the
  older answered calls as clean would raise every older box's reliability. So
  older rows stay out of the reliability. They
  still support two things: how many calls the box answered before the record,
  shown as that count, and the time to the first word where ADR 0035's marks
  exist.
- **The dates come from the box's own rows:** its first judged call or covered
  failure, and its first timed chat. A figure with no record is null in the
  answer and a dash on the page. 0 is a count of none.
- **What an owner sees of the score.** For each model on the box's card: the
  score, the calls it rests on, how many were answered, the seconds the box took
  for a standard answer, the time callers lost to waits they gave up on, and for chat
  the size part and the score with it. Below that is the history: reliability,
  calls answered, failed and abandoned, and the times to the first word, all
  time and over the last 7 days. A share needs 6 calls, and so does the time for a
  standard answer. That time comes from the box's own calls alone. The score's own
  time also holds 5 assumed calls (ADR 0058), and the page never shows it.
- **A model at two kinds of work** has a score, a position and a history for each.
- **The rank** is by box and model, in a list for each kind of work, by the
  score the pool weighs: with the size part for chat. Equal scores share a rank
  and the next one skips. A model on the card ranks from 20 counted calls,
  whether its box is online or not. Disabled boxes, test boxes and models the
  pool does not send that work stay out.
- **A position shows from 5 ranked boxes** on the list. Below that the answer
  says only that the list is short, with no number. The operator's list shows
  every rank.
- **The top boxes.** The first decision was that an owner sees nothing about
  any other box. On 23 December 2026 the maintainer relaxed it: "It's limited to
  each provider's own box only and maybe high-level rankings for other boxes."
  An owner therefore sees who holds the first five places for the kinds of work
  their box does: a position and a display name each, with their own row marked.
  The answer leaves out every other box's score, share, speed, reliability, model
  and reason, and names nobody below the fifth place. The list shows from 5
  ranked boxes, behind the owner key, with `no-store`, and stays off
  public routes, MCP and logs. A box in two of those places is named once, at its better
  one.
- **Access.** The route takes the owner key of the box in the address. Any
  other enabled key gets one 403, the same for a box with figures, without
  any, or that does not exist. A missing, unknown, disabled or expired key gets
  401. Refusals never read the figures. Every answer under `/api/` carries
  `Cache-Control: no-store`. The other owner routes have no rate limit of
  their own and neither has this one: a request costs a key lookup and a box
  lookup, and the figures come from memory. ADR 0058 has the cost of reading
  the ledger.
- **The page.** `YourBox.exe` on the hero profile takes the key, in a password
  field and in memory alone. It opens `PerformanceRanking.exe`, with the
  box's detected hardware at its top, and `HardwareProfiler.exe`. The second
  shows `GET /api/boxes/{name}/recommendations` with the attribution and the
  notice ADR 0053 requires. Forget key, closing both windows and leaving the
  page each clear the key and what it opened.
- **The recommendations route is as narrow.** It carries the box's hardware
  profile, so since 23 December 2026 it takes the box's own owner key alone,
  with the same refusals. The hardware-profiler skill used it for boxes of other
  providers, and now asks their owners or posts a profile to `/api/recommend`.

## Consequences

- An owner who watches their position over time can tell that some other box
  moved, and the count tells how many models rank.
- Someone who holds the owner keys of all the other ranked boxes can work out
  the last one's position, and between which of their own scores its score
  lies. A longer list makes that need more boxes of one's own. The 5-box line is
  the maintainer's answer to it.
- With the top boxes an owner knows who does best, and that each named box scores
  above or below their own. A gap in the positions shows that one box holds two
  of them. Two owners who compare their windows learn both boxes' positions and
  which one scores higher. A box missing from the list is new, below the fifth
  place, or out of the pool for that work, and the list does not say which.
- Anyone can make several consumer keys, so an owner can raise their own score
  with one. The gain is more work for their box.
- An owner's own pool calls that failed over to another box count against
  their box, since the record holds no key.
- The page is up to 15 seconds behind the ledger.

## Options turned down

- **An SQL sum over the whole ledger, cached.** ADR 0054 measured about
  820 ms for 300,000 rows in one read. All time grows without end, and each
  refresh would hold up every call for that long.
- **Totals stored in a table.** They would need a migration, a rebuild for
  each change of rule and care at each release of a name. Reading the ledger
  again at a start takes under a second at 300,000 rows.
- **Older rows counted as clean**, or a 5xx in them counted as the box's.
  Each would show a figure the ledger cannot support.
- **A key on each covered failure.** It would let the figures leave out the
  owner's calls. It would also store one more link between a key and a box,
  for a rare case.
- **100 calls from 3 keys before a rank.** Most boxes would have had none while
  the pool already ordered them.
- **Rank among all boxes in one list.** A box that makes images has no first
  word to time.
