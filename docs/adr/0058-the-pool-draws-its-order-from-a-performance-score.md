# 0058. The pool draws its order at random, weighted by each box's performance score

## Status

Proposed. It replaces the cut-offs, the order, the way back and the reset of
ADR 0054, whose rules on whose failure a call is stay. It amends ADR 0034's
menu label.

## Context

Since ADR 0054 the pool tries a box last once its record passes a cut-off, and
orders the rest by load. The first live reports (#408) showed three gaps:

- Speed was judged on streamed chats alone, and nearly every call is answered
  in one body.
- A slow box gets the same share as a fast one until it passes a line. At
  about 90 chats a day few boxes have the 6 calls a line needs.
- A card that lists no endpoints is read as a chat box, whatever its model
  does. `kk-macbook`, an image box, took 72 chats and served none.

The maintainer decided on 23 December 2026: boxes are ranked by overall
performance and the best get the most work. A box that does badly sinks, stays
online, and climbs back as it does better. Model size counts when the caller
lets the pool choose. Quorum and peer review take their boxes the same way.

## Decision

- **One score for each box and model**, 0 to 100
  (`internal/gateway/box_score.go`):

  - Work of an answer = (150 + its tokens) / 450. 1 is an answer of 300 tokens.
  - T, the seconds for a standard answer = (50 + seconds spent) / (5 + work).
  - R, the share answered = (4.5 + served) / (5 + served + failed).
  - Score = 100 x R x 10 / (10 + T).

  The 5 made-up calls at 10 s and 90% start a new box at 45. Every call then
  moves the score, and no count of calls is needed first.
- **The other kinds of work** use the same formula with their own standard job:

  | Kind | Standard job | Seconds for half marks |
  |---|---|---|
  | Images | one image | 60 |
  | Speech | 300 characters, or 20 s of audio when the ledger holds seconds | 3 |
  | Transcription | 10 s of audio, with 10 s added to each clip | 5 |
  | Video | none: its calls return before the work is done, so R alone counts | |

- **What a call adds:**

  | Call | Adds |
  |---|---|
  | Served | its work, and the time from the slot to the last byte (`duration_ms` on a row without those marks) |
  | Served, with no token count or size | one served call |
  | Abandoned chat, by ADR 0054's mark | the seconds the caller waited, from the slot |
  | A 499 after 60 s on a chat, from before that mark | the same |
  | Failed through the box, or covered by another box | one failure |
  | A 400 from a box and model that has never served, when the next box answers | one failure |
  | Any other cancel, 4xx, 429, 415 or planned rest | nothing |

  Test calls and calls with an owner key of the box count for nothing. A 5xx
  from before `usage.box_fault` counts as a failure, as in ADR 0054.
- **Evidence fades.** It halves every 2 days, and each counted call leaves 49
  parts in 50 of what came before. A repaired box climbs back with no operator.
  `box-health-reset` puts it on 45 at once.
- **The order.** The filters stay: vouched keys, tools, fit for a media
  `auto`, cooldown and `Retry-After`. Among the boxes with a free slot, T is
  multiplied by 1 + calls running or waiting for each slot, a box's weight is
  its score cubed, and a random draw by weight gives the order. The lowest
  weight is 1% of the best one's. Failover follows the same order. Full boxes
  come next, and when every box is full the call queues where the loaded score
  is best. A box alone in serving a model gets every call.
- **Model size counts for `auto` chat.** The score is multiplied by part / 90,
  where part = 39 + 10.4 x log2(billions of parameters), from 10 to 90. The
  size comes from the card, then from the name, and is 70 when neither gives
  it. Without this a 1B model took about 30% of the simulated calls. A caller
  who names a model leaves size out. The messenger's menu says "best
  available". Which model `auto` picks on a box with several stays as ADR 0034
  has it.
- **A blank card** counts as chat when a model on it has a chat model's name.
  `kk-macbook` leaves the pool's chat and the pool's model list, and keeps its
  own address. The owner's window, `admin performance` and `box-health` say
  why.
- **A 400 from a box and model that has never served goes to the next box.**
  When one answers, the 400 was a failure. When none does, the caller gets a
  400 of their own request and no box is blamed. A box that has served gives
  its 400 to the caller, as before.
- **A queue that runs out of time sets no rest.** The box was busy.
- **Where it lives.** The gateway reads what is new in the ledger every 15
  seconds in the background, in batches, and swaps in a finished book of
  scores. A pool call reads that book with no lock and makes no store call for
  it. The owner's page reads the same sums. The admin commands run the same
  code over the ledger in their own process.
- **One order of reading.** The fade depends on the order of the calls. A
  covered failure therefore records the newest journal id when it is noted
  (`relay_failures.after_event`), and the reader places it there. The ledger
  read in one pass or in many gives the same sums. Older failures got their
  place from their time.
- **A reset by the second process** is seen at the next read, by the box's
  `health_since`. Calls that arrived up to that second count for nothing.
- **When a read fails**, the pool keeps the scores it has and logs one line.
  Before the first read ends, every box holds its starting score.
- **`admin health-order off`** orders the pool by load alone, as ADR 0016 set
  out, within 15 seconds.
- **`GET /api/pool/order?kind=chat`** gives any key the pool takes the boxes
  and models in a freshly drawn order, with the pool's filters and no score.
  The messenger's quorum and peer review take their boxes from it and keep the
  deadlines of ADR 0055. Without an answer in 2 seconds they choose as before.

## Measured

The read, on an Apple laptop with 12 boxes, 3 models each and 40 keys:

| Rows | First read after a start | Longest hold of the connection | Next read |
|---|---|---|---|
| 3,000 | 6 ms | 4 ms | under 1 ms |
| 30,000 | 56 ms | 3 ms | under 1 ms |
| 300,000 | 851 ms | 6 ms | 2 ms |

Ordering 12 boxes took about 5 microseconds. The calls of the last 7 days stay
in memory for the owners' figures: 300,000 of them took 62 MB. Revisit this as
traffic nears a million calls a week.

The simulation replays the public journal's chats against the live boxes'
measured speeds, with this code making the choices. Speeds for `warden` and
`treeislandai` are guesses, and every call is taken as `auto`.

| Traffic | Rule | Median | p90 | No answer |
|---|---|---|---|---|
| Since 20 December, 60 runs | ADR 0054 | 8.3 s | 39.4 s | 4.25% |
| | this one | 7.0 s | 29.3 s | 1.29% |
| Ten times that, 20 runs | ADR 0054 | 8.0 s | 31.7 s | 0.79% |
| | this one | 6.9 s | 27.6 s | 0.66% |
| The busy week times ten, 10 runs | ADR 0054 | 3.0 s | 20.3 s | 0.87% |
| | this one | 2.2 s | 20.7 s | 0.97% |

On the busiest traffic this rule loses slightly more calls: 0.11 points more,
with a standard error of 0.04, and more in 8 of 10 runs. The cause is the 1%
floor. A box that hangs keeps getting calls while others are free, and ADR 0054
gave it almost none. With the floor at 0 the same runs lose 0.09 points fewer
than ADR 0054's rule. The floor is what lets a repaired box show itself.

## Consequences

- Better boxes carry more, and every box keeps some work.
- A call that names a model only one box serves goes to that box, whatever its
  score. Each live chat box serves a different model name, so the score acts on
  `auto`, quorum and peer review.
- Trial calls to a poor box are callers' own calls: about 1 in 100 at today's
  traffic.
- One caller can lower a box's score by leaving chats after the wait. The fade
  and the reset bound it.
- The score trusts the engine's token count. A box that overstates it gets more
  work. `box-health` shows the tokens a second.
- A caller who leaves a stream 14 s in, with no word yet, costs the box
  nothing, since the wait is under ADR 0054's line.
- A key can ask for many orders and estimate the weights from them. Each
  request counts against the key's limits, and the `X-CT-Box` header of `auto`
  calls already shows as much.
- A 400 that goes on costs the caller the time of the next try, and adds a
  ledger row for each box that refused.
- `relay_failures` grows by one integer a row.

## Options turned down

- **Always the best box first.** It gave the shortest waits in the simulation,
  nearly idled the slowest boxes and was slower to notice a repair.
- **Taking a bad box out of the pool.** The maintainer ruled it out.
- **A floor of 0.** See "Measured": a box at the bottom would have no way to show
  that it works again.
- **A table of model tiers.** The size formula needs no upkeep.
- **Queueing on a good full box while another is free.** An image call could
  then wait behind a long job where today it moves on.
- **Updating the scores as each ledger row is written.** The admin commands run
  in a second process, and the live and the rebuilt sums would have to agree.
- **Short cancels as evidence.** A quorum ends its slower calls after a few
  seconds, and those boxes would sink for it.
