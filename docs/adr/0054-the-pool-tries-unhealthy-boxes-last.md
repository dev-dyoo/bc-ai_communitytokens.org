# 0054. The pool tries a box that keeps failing or keeps people waiting last

## Status

Proposed. ADR 0058 replaces its cut-offs, its order, its way back and what a reset
does. Its rules on whose failure a call is, its abandoned mark and its record of
covered failures stay.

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
    answered 404 or 405 for a model and an endpoint it advertised.
  - A chat was **abandoned** when the caller left it (499) after a long wait
    with no answer. "Abandoned chats" below has the rule.
  - Any other cancel counts on neither side and is reported apart. Other 4xx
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
- **A 415 is no verdict**, on any endpoint. A Whisper server answers it for an
  audio file it cannot decode, a chat can carry an image the engine cannot
  read, and image, speech and video bodies reach the engine as the caller
  wrote them. A box whose endpoint answers every call with 415 therefore keeps
  a clean record. The pool still rests it for 5 minutes after each one, as
  before.
- **Failures the pool covered.** When a box's relay fails and another box
  answers, the ledger holds one row, the answering box's. The gateway notes
  the failure in a new table, `relay_failures`: time, box and model. A ledger
  row would change the public ledger and the activity feed. A count in memory
  would be lost at each deploy and out of reach of the admin command, which is
  a second process.
- **Abandoned chats.** A caller abandoned a chat when no answer word and no
  tool call had come, and they had waited 15 seconds for a stream or 60
  seconds for an answer in one body, which shows nothing until it ends. The
  wait runs from the box's slot, so time in the queue is not the box's. A
  stream that has sent only reasoning has not begun to answer. Image, audio
  and video calls never count, nor does a chat sent to an image, audio, video
  or embedding model. A caller who stays connected and stops reading ends the
  call themselves when a write to them times out after 30 seconds, and that
  says nothing about the box. The request's `stream` flag and the slot's time are lost
  once a call ends with no answer, so the gateway judges it when it writes the
  row, in `usage.abandoned`. Rows from before the column count as not
  abandoned.
- **Two lines on how calls end.** They have different totals:
  - failures: more than one in three of the served and failed calls. Abandoned
    chats stay out of this total, so they cannot hide a failure rate that is
    past its line.
  - failures and abandoned chats together: more than half of the served, failed
    and abandoned calls. A box with 5 failures, 5 abandoned chats and none
    served has too few calls for the first line and is caught by this one.

  Each needs at least `healthMinCalls` calls in its own total.
- **The time to the first answer word** is `first_content_ms` less `queue_ms`,
  on served, streamed chats. It starts when the box grants a slot, so a box is
  not charged for its queue, or for another box that failed the call before it.
  Answers in one body, and image, audio and video calls, give no time.
- **The cut-offs.** These values are proposed, for the maintainer to confirm or
  change. Each is a constant in `internal/gateway/box_health.go`.

  | Constant | Proposed value | Why |
  |---|---|---|
  | `healthWindow` | 24 hours | The 500 rows span about three days over every box, so a shorter window would leave most boxes with too few calls to judge. It is also the longest a box waits for its turns to return. |
  | `healthMinCalls` | 6 | One crash can fail both of a box's slots. Six is the smallest count at which two failures stay within the line. It holds for the timed chats too. |
  | `healthFaultOneIn` | 3: more than one call in three | A box that fails one call in twenty has about a 0.2% chance of 3 failures in 6. A box past the line costs a caller a failed try more than a third of the time. |
  | `healthWordLine` | 15 seconds, for the median | Five times the 3-second target. #282 measured a 10.0 s cold load on `sev`, and 4.3 s of fixed time per call on `sev-mac-mini`, 14.3 s together. A box that loads its model for each call stays inside, and a warm, modest box is far inside. The median leaves a few cold starts or long prompts out of the verdict. |
  | `healthBadOneIn` | 2: more than half the calls | Leaving is the caller's choice, a weaker sign than a failure, so its line is higher. The box in #391 stands at 14 of 16. |
  | `healthWaitLine` | 60 seconds, for a chat in one body | The caller sees nothing until the whole answer is written, so the line leaves room for a long answer on a modest box. A streamed chat uses `healthWordLine`. The 14 calls in #391 each ended at 180 seconds, the client's own limit. |
  | `healthEvery` | 15 seconds | The pool reads the ledger at most once in this time. |

- **The order.** ADR 0016's rule on fit comes first: for `auto` on an image,
  audio or video endpoint, a box whose model fits goes ahead of one whose
  model does not, whatever their records. A box with the wrong kind of model
  can answer 400, which reaches the caller. Among boxes that fit alike, a box
  and model past a line sorts after every ordinary one, and ADR 0016's rules
  on free slots and load then order each part. It stays a candidate: it serves
  when it is the only one able to, and when every ordinary box is busy the
  call goes to it at once and joins no queue.
- **When every box is busy**, the call queues by fit and load alone, as before
  this change, so a record makes no caller wait in a longer queue. The cost: a
  box that goes last can still draw a queued call when its queue is the
  shorter, and a slow or stuck one then keeps that caller waiting.
- **What stays the same.** Cooldowns work as before, so a box in a cooldown is
  still tried after one that goes last and is not resting. A call to a box's
  own host is unchanged.
- **The way back.** Results older than the window count for nothing, so the
  box gets normal turns again until new results say otherwise. A box that goes
  last gets few calls, so that can take the full 24 hours.
- **The reset.** After a repair, `admin box-health-reset BOX` starts the box's
  record afresh, for all its models, and the pool follows within 15 seconds.
  It sets `boxes.health_since`, and the record skips the calls and covered
  failures that arrived up to that second. The ledger keeps every row, and no
  public figure changes. New failures count as usual. The mark goes with the
  box's row when its name is released.
- **The cost.** One pool call in 15 seconds reads the record, by the time
  index, while the others order by the copy before it. The read holds the
  store's one connection (`SetMaxOpenConns(1)`), so every other store call,
  the key check of each request among them, waits until it ends. Measured on an
  Apple laptop, the read took 6 ms with 3,000 calls in the window, about 65 ms
  with 30,000 and about 820 ms with 300,000. The 500 rows in #391 span about
  three days, so today's cost is small. Revisit this as traffic nears tens of
  thousands of calls a day. When the read fails, the pool orders as ADR 0016
  says and logs one line for that read.
- **The switch.** `admin health-order off` gives every box normal turns within
  15 seconds, with no deploy. It is the `health_order` setting (ADR 0009), on
  while unset.
- **The operator's view.** `admin box-health [HOURS]` prints the record of
  each box and model and why it goes last. Public routes, pages and MCP tools
  carry none of it.

## Consequences

- One bad box stops slowing people who never chose it, as long as another box
  can serve.
- The verdict covers a model as a whole. A model that thinks before it answers
  can pass the 15-second line on every box that serves it. Those boxes then
  keep their order among themselves, and `auto` prefers other models.
- One caller can push a box's record down, with requests that make its engine
  answer 5xx or by leaving chats after the wait. The live case in #391 came
  from one key, so the rule does not ask for several. The cost to the box is
  its place in the order, and the 24-hour window and the reset bound it.
- A caller whose client gives up sooner than 60 seconds on an answer in one
  body leaves no mark against the box. Those show under `CANCELS`.
- A ct-agent that is shutting down answers 503 without `Retry-After`, which
  counts as a failure.
- `usage` grows by two integers a row and `boxes` by one. `relay_failures` grows by one small row
  for each covered failure, and nothing prunes it.

## Options turned down

- **Leaving unhealthy boxes out of the pool.** A model with one box would go
  dark, and the box would have no way to show it has recovered.
- **A line on the p90.** One cold start in ten calls could move a box that is
  quick when warm.
- **A shorter window.** It brings a box back sooner and, at today's traffic,
  finds most boxes with too few calls to judge.
- **Counting every cancel.** People close a tab for many reasons. A long wait
  with no answer is the one the box had a part in.
- **One total for both lines.** Abandoned chats would then dilute a box's
  failure rate.
- **Covered failures as ledger rows.** They would change the public figures.
- **A public health mark on the card.** ADR 0035 keeps the timings with the
  operator.
