# 0112. Lifetime totals are kept as running sums

## Status

Proposed

## Context

The cards, `/api/stats`, the leaderboard, the heroes and `/api/ledger` show what a box or the network served since the
beginning. Each figure added up the `usage` table when a page asked. The store has one connection, so a caller's key check
waits while such a sum is made, and the sum takes longer with every call the network serves. In December 2026 the ledger
holds about 57,000 rows and grows by thousands a day. Sev asked for aggregated totals in place of a recount.

Measured on loopback on a developer's Mac with 17 boxes, other work running beside it, before and after this change:

| | 60,000 rows, before | after | 1,000,000 rows, before | after |
|---|---|---|---|---|
| `/api/stats` | 106 ms | 0.6 ms | 1.7 s | 5.3 ms |
| `/api/leaderboard` | 165 ms | 0.3 ms | 5.0 s | 0.2 ms |
| `/api/boxes` | 121 ms | 0.5 ms | 2.0 s | 0.3 ms |
| `/api/heroes` | 274 ms | 0.4 ms | 4.5 s | 0.4 ms |
| A key check with two dashboards open, mean | 1.9 ms | 0.2 ms | 52 ms | 0.2 ms |
| The same, longest | 312 ms | 3.1 ms | 5.9 s | 7.2 ms |
| Writing one ledger row, median | 0.11 ms | 0.19 ms | 0.13 ms | 0.18 ms |

## Decision

- The table `usage_totals` holds the sums of the served rows (status 200 to 299), one row for each scope and box name
  (`internal/store/totals.go`). The scope `all` has every served row under a name, `public` the same without test rows,
  `box` the rows since the box that holds the name was created, and `counted` those of them that count toward the badges
  and the leaderboard.
- A SQLite trigger adds each new `usage` row to its scopes, in the transaction that writes the row. When a name gets a new
  box, a second trigger makes `box` and `counted` afresh from the rows since then, which the index `usage_box_ts` finds. A
  third does so when a box gets a new owner key and the old one has no row in `keys` to tell its calls by.
- Whether a box is disabled stays out of the sums: each read looks at the box's row, so a box that is disabled or enabled
  later leaves or joins the totals at once.
- Every answer stays equal to the recount, field for field. Whole numbers add up exactly, and a sum past the integer limit
  shows that limit, as before. A sum of seconds keeps beside it what rounding took away, as SQLite's own `TOTAL` does within
  a query. `TestTotalsMatchARecount` compares the two after each step of a random ledger.
- The first start with this table adds the ledger up once, inside the transaction of the migration: 0.6 s for 60,000 rows
  and 10 s for 1,000,000 in the measurement above. A later start compares the text of the table and the triggers in the
  file with its own and reads no more. When a part is missing or differs, it makes them all again.
- Totals over a day or 24 hours go on reading the rows of that time by the index `usage_ts`.
- `TestLifetimeTotalsReadNoLedger` holds each lifetime query to a plan that opens neither `usage` nor `events`.

## Consequences

- The triggers stand in the database file, so an older gateway after a rollback keeps the totals right without knowing of
  them, enrollments and releases included. It adds the ledger up for its own answers, as it did.
- Each served call writes up to four more small rows in its transaction.
- A change to the sums changes the triggers' text, so the start that brings it adds the whole ledger up again. The gateway
  answers when that is done. With a large ledger this can outlast the health check of a deploy, so such a change needs its
  time measured first.
- The program deletes no `usage` row and changes only the label `arm`. Code that comes to delete or change served rows, or
  an operator who does so by hand, has to bring the totals along. `DROP TRIGGER usage_totals_add` makes the next start add
  the ledger up again.
- Reads that grow with other tables stay as they are: connection times add up a box's `connections` rows.

## Options turned down

- **A mark, "summed up to row N", with the rest added at each start.** `usage` has a text key, so its row numbers may
  change when the file is compacted. A mark also misses a name that was released and enrolled again under an older gateway,
  and the rows of an older gateway count only after the next start.
- **Sums kept by the program in `InsertUsage`.** An older gateway after a rollback would leave them behind.
- **One row for each day.** The rows grow with time, and the day a box was created still needs a read of the ledger.
- **A second connection for reads.** It frees the key checks and leaves the sums as slow as they are.
- **A longer cache.** It makes the sums rarer and leaves their length alone.
