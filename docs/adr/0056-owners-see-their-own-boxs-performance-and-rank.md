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
ranking, opened with the same key.

## Decision

This extends ADR 0035 and ADR 0054: a box's own figures also reach its owner.

- **One computation.** `perfLedger.report` in `internal/gateway/performance.go`
  makes every figure and rank. `GET /api/boxes/{name}/performance` shows one
  box's part of it, and `admin performance` prints all of it. What a call is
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
  so the gateway cannot tell whether the owner made the call, and they bring a
  box no closer to the 100 calls or the 3 keys.
- **All time** runs from the box's creation. A `box-health-reset` starts the
  pool's reading afresh and leaves these figures alone, or a box could shed a
  bad record. The page says which figures a reset affects.
- **Rows from before the record.** The gateway has judged faults and abandoned
  chats since ADR 0054's `usage.box_fault`. An older row leaves it empty. An
  older 5xx may be a planned rest or an offline box, an older 499 may be an
  abandoned chat, and covered failures had no record at all. Counting the
  older answered calls as clean would raise every older box's reliability. So
  older rows count toward neither the reliability nor the 100 calls. They
  still support two things: how many calls the box answered before the record,
  shown as that count, and the time to the first word where ADR 0035's marks
  exist.
- **The dates come from the box's own rows:** its first judged call or covered
  failure, and its first timed chat. A figure with no record is null in the
  answer and a dash on the page. 0 is a count of none.
- **The rank.** Reliability first, then, for boxes that chat, the share of
  first answer words within 3 seconds of the slot. Both compare to a tenth of
  a percent, rounded down, which is the precision shown: what ranks two boxes
  is on their pages, and 100% means every call. Boxes equal on both share a
  rank and the next one skips (1, 2, 2, 4). A share needs 6 calls or timed
  chats, `healthMinCalls`. A box without a share of quick words ranks after
  those of equal reliability that have one.
- **Who ranks.** A box with 100 counted calls made with 3 keys, in each window
  on its own. Disabled boxes and test boxes stay out.
- **Media boxes.** A box whose card lists no chat endpoint ranks among such
  boxes, on reliability alone. A box that serves both ranks with the chat
  boxes: every call counts toward its reliability, and its streamed chats give
  its speed. The latest card decides, for both windows.
- **A position shows from 3 ranked boxes.** With 2, "2nd of 2" gives away how
  the other box stands. The answer then says only that the count is short,
  with no number. The operator's list shows every rank.
- **Access.** The route takes the owner key of the box in the address. Any
  other enabled key gets one 403, the same for a box with figures, without
  any, or that does not exist. A missing, unknown, disabled or expired key gets
  401. Refusals never read the figures. Every answer under `/api/` carries
  `Cache-Control: no-store`. The other owner routes have no rate limit of
  their own and neither has this one: a request costs a key lookup, a box
  lookup and a share of one read a minute.
- **The cost.** The store has one connection, so a long read would hold up
  every call. The serving gateway keeps what it has read in memory and reads
  only new rows, at most once in 60 seconds and only when an owner asks. It
  reads in batches of 2,000 journal ids and lets the connection go between
  them. The journal's ids rise in commit order and are never given twice.
  Pool calls take no part in this. Each model's pool turns come from the copy
  the router already keeps, so an owner's request makes at most the read that
  the next pool call would have made.

  Measured on an Apple laptop with 12 boxes, 3 models each and 40 keys:

  | Rows | First read after a start | Longest hold of the connection | Next read | Ranking |
  |---|---|---|---|---|
  | 3,000 | 4 ms | 2 ms | under 1 ms | under 1 ms |
  | 30,000 | 44 ms | 3 ms | under 1 ms | 3 ms |
  | 300,000 | 721 ms | 6 ms | under 1 ms | 31 ms |

  The rows of the last 7 days stay in memory whole: 300,000 of them took
  50 MB, and 300,000 spread over 60 days took 13 MB. Revisit this as traffic
  nears a million calls a week.
- **The page.** `YourBox.exe` on the hero profile takes the key, in a password
  field and in memory alone. It opens `PerformanceRanking.exe`, with the
  box's detected hardware at its top, and `HardwareProfiler.exe`. The second
  shows `GET /api/boxes/{name}/recommendations` with the attribution and the
  notice ADR 0053 requires. Forget key, closing both windows and leaving the
  page each clear the key and what it opened.
- **The two routes differ.** The recommendations route takes any box's owner
  key and keeps doing so. The page asks for the performance first, so a key
  for another box opens neither window.

## Consequences

- On the day faults are first recorded, every box starts at 0 of 100 counted
  calls. Ranks appear as calls arrive.
- An owner who watches their rank over time can tell that some other box moved,
  and the count tells how many boxes rank. Neither names a box.
- Anyone can make several consumer keys, so 3 keys keep out chance more than
  intent. The owner's figures and the operator's list are where a rank shows,
  which leaves little to gain.
- An owner's own pool calls that failed over to another box count against
  their box, since the record holds no key.
- The first owner to ask after a deploy waits for the whole ledger to be read.
- The operator's command reads the whole ledger in a process of its own, and
  the gateway goes on serving meanwhile.
- The page can be up to a minute behind the operator's command.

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
- **Reliability compared to the last call.** 4,999 of 5,000 would then rank
  below 100 of 100 by a difference the page does not show.
- **Rank among all boxes in one list.** A box that makes images has no first
  word to time.
