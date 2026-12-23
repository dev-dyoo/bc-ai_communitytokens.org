# 0054. The pool tries a box that keeps failing or keeps people waiting last

## Status

Proposed

## Context

ADR 0016 ranks the pool's candidates by a free slot, then load, with turns
shared by rotation. A box that fails rests for 30 seconds, or for its
engine's `Retry-After` (#298), and then gets its turns back. The gateway keeps
no record across calls, so a box that fails half its calls, or takes 20
seconds to its first answer word, gets the same turns as a good one.

Issue #391 read the newest 500 public ledger rows, 20 to 23 December 2026:
one box and model answered 0 of 5 calls, and on another the caller gave up on
14 of 16. It asks for a profile of each box and model, for unhealthy ones to
go last, and for a way back. Issue #282 asks for boxes under a speed floor to
be tried last; its ranking of healthy boxes by speed stays open.

ADR 0035 keeps the per-hop timings with the operator, and this record keeps
to it.

## Decision

- **The record.** Each box and model is judged on its calls of the last 24
  hours. Test rows, and rows from before the box was created, are left out.
  - A call **served** answered 2xx.
  - A call **failed through the box** when the answer was a 5xx, when the box
    reported an error, timed out or dropped its connection, or when it
    answered 404, 405 or 415 for a model and an endpoint it advertised.
  - A cancel (499) counts on neither side and is reported apart. Other 4xx
    and 429 count on neither side too: they say nothing about the box.
- **Whose failure a 5xx is.** A status alone cannot say, so the gateway writes
  its judgement in a new column, `usage.box_fault`, when it writes the row.
  These are recorded as no fault of the box:
  - an engine's 503 with `Retry-After`: a planned rest, which the pool honours;
  - 503 for a box that was offline or switched off, which took no call;
  - 503 for a call that the steward's `box-off` or the gateway's own shutdown
    cut short;
  - 502 "consumer too slow", which is the caller's side.

  A row from before the column counts a 5xx as the box's failure, and a 404 as
  none.
- **Advertised.** A card lists its endpoints and its models apart. A 404 counts
  when the card has the endpoint and the model's name fits it, or when the
  endpoint is the card's only one. A chat sent to an image model is the
  caller's mistake.
- **Failures the pool covered.** When a box's relay fails and another box
  answers, the ledger holds one row, the answering box's. The gateway notes
  the failure in a new table, `relay_failures`: time, box and model. A ledger
  row would change the public ledger and the activity feed. A count in memory
  would be lost at each deploy and out of reach of the admin command, which is
  a second process.
- **The time to the first answer word** is `first_content_ms` less `queue_ms`,
  on served, streamed chats. It starts when the box grants a slot, so a box is
  not charged for its queue, or for another box that failed the call before it.
  Answers in one body, and image, audio and video calls, give no time and are
  judged on failures alone.
- **The cut-offs.** These values are proposed, for the maintainer to confirm or
  change. Each is a constant in `internal/gateway/box_health.go`.

  | Constant | Proposed value | Why |
  |---|---|---|
  | `healthWindow` | 24 hours | The 500 rows span about three days over every box, so a shorter window would leave most boxes with too few calls to judge. It is also the longest a box waits for its turns to return. |
  | `healthMinCalls` | 6 | One crash can fail both of a box's slots. Six is the smallest count at which two failures stay within the line. It holds for the timed chats too. |
  | `healthFaultOneIn` | 3: more than one call in three | A box that fails one call in twenty has about a 0.2% chance of 3 failures in 6. A box past the line costs a caller a failed try more than a third of the time. |
  | `healthWordLine` | 15 seconds, for the median | Five times the 3-second target. #282 measured a 10.0 s cold load on `sev`, and 4.3 s of fixed time per call on `sev-mac-mini`, 14.3 s together. A box that loads its model for each call stays inside, and a warm, modest box is far inside. The median leaves a few cold starts or long prompts out of the verdict. |
  | `healthEvery` | 15 seconds | The pool reads the ledger at most once in this time. |

- **The order.** A box and model past a line sorts after every ordinary
  candidate, ahead of ADR 0016's rules on fit, free slots and load, which then
  order each part. It stays a candidate: it serves when it is the only one
  able to, and when every ordinary box is busy the call goes to it at once
  and joins no queue. Cooldowns work as before, so a box in a cooldown is
  still tried after one that goes last and is not resting. A call to a box's
  own host is unchanged.
- **The way back.** Results older than the window count for nothing, so the
  box gets normal turns again until new results say otherwise.
- **The cost.** One pool call in 15 seconds reads the record, by the time
  index, while the others order by the copy before it. When the read fails,
  the pool orders as ADR 0016 says and logs one line for that read.
- **The switch.** `admin health-order off` gives every box normal turns within
  15 seconds, with no deploy. It is the `health_order` setting (ADR 0009), on
  while unset.
- **The operator's view.** `admin box-health [HOURS]` prints the record of
  each box and model and why it goes last. Public routes, pages and MCP tools
  carry none of it.

## Known limits

Both are open, and a later change may add a rule for either.

- **Calls the caller gave up on do not move a box.** The box in #391 on which
  callers gave up on 14 of 16 calls keeps its normal turns on that record. A
  caller who leaves before the first word also leaves no time to judge. The
  operator sees such a box under `CANCELS`.
- **A repaired box can wait up to 24 hours for its normal turns.** It gets few
  calls while it goes last, so its old results have to age out. Today
  `health-order off` returns the turns of every box at once, and there is no
  reset for one box.

## Consequences

- One bad box stops slowing people who never chose it, as long as another box
  can serve.
- The verdict covers a model as a whole. A model that thinks before it answers
  can pass the 15-second line on every box that serves it. Those boxes then
  keep their order among themselves, and `auto` prefers other models.
- A caller can push a box's record down with requests that make its engine
  answer 5xx. The cost to the box is its place in the order.
- A ct-agent that is shutting down answers 503 without `Retry-After`, which
  counts as a failure.
- `usage` grows by one integer a row. `relay_failures` grows by one small row
  for each covered failure, and nothing prunes it.
- On a test database with 30,000 calls in the window, the read took about
  55 ms on an Apple laptop.

## Options turned down

- **Leaving unhealthy boxes out of the pool.** A model with one box would go
  dark, and the box would have no way to show it has recovered.
- **A line on the p90.** One cold start in ten calls could move a box that is
  quick when warm.
- **A shorter window.** It brings a box back sooner and, at today's traffic,
  finds most boxes with too few calls to judge.
- **Covered failures as ledger rows.** They would change the public figures.
- **A public health mark on the card.** ADR 0035 keeps the timings with the
  operator.
