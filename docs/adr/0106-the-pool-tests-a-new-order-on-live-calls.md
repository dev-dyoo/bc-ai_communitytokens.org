# 0106. The pool tests a new order on live calls before it takes one

## Status

Proposed. It carries out issue #282 in part. ADR 0058's order stays the pool's order. A later record makes the new one the
rule if it passes.

## Context

ADR 0058 ranks a box by the time it takes for a standard answer, and a caller who leaves before 60 s (15 s for a stream)
adds nothing to that. Many callers give up sooner, at time limits of their own. A box too slow for its callers can keep a
high rank, take the most calls and spend its seconds on answers that nobody waits for.

Issue #282 asks for an order by expected time. Whether one helps depends on the callers' patience, which the ledger does
not hold. Sev asked for a test on live calls ahead of any change, with the pass mark fixed before the start, and first a
test of today's order against itself.

Every order shares the same computers, so two groups of callers side by side would slow each other down. Calls also come
in bursts: over three days in December, 5% of the ten-minute blocks held about 40% of the public feed's chats.

## Decision

**Two arms.** A is ADR 0058's order, to the last digit. B is the same but for the seconds in the score:

`T = (50 + seconds) / (5 + answers)`, over the box's `auto` chats that a test covered.

- An answer adds 1 and its seconds from the slot to the last byte, whatever its length.
- A caller who left adds the seconds from the slot, when they were 8 or more and no answer had begun, and adds no answer.
  An answer begins with its first word or tool call, as in A. Under 8 s, cheap calls could wipe a good record.
- Any other row adds nothing. A caller who left the queue had no slot, so the box pays nothing for that wait.
- T fades as today's evidence does. It stands beside today's record (`waitClock`), which hears none of the short leaves.

**What it covers.** `auto` chats on the unified gateway. Named models, a box's own address, media, browser tabs,
`/api/pool/order`, the owners' page and `admin performance` go by A.

**The switch.** Blocks of 600 s are cut from Unix time, and two neighbours make a pair. The last bit of
`HMAC-SHA256(seed, the pair's number)` says which block of the pair is B's. The seed is 32 random bytes made at the start.
A restart changes nothing, and every 20 minutes hold one block of each arm. A call belongs to the block it arrived in, with
every box it tries.

**What is recorded.** Each covered chat has one row that tells how it ended for the caller, and that row's label, the
nullable column `usage.arm`, is `a` or `b`. A failed try that another box covered has a row too, labelled `a-try` or `b-try`.
When no other row tells the end, the last failed try's row, or the first refusal's, becomes it. `usage.answer_begun` says
for a covered chat whether an answer had begun. Public reads leave both out. One setting, `pool_trial`, holds the kind, the
seed, the dates and how the test ended, for the test and the one before it. Prompts, answers and hashes of them are neither
stored nor logged.

**Off is the default.** With no test every call goes through the same code with the same results as before
(`TestOrderWithNoTest` holds orders written down from the release before). `stop` brings that back within 15 seconds, by the
read that `health-order` uses. While `health-order` is off, no call belongs to a test.

**The pass mark,** fixed here before the first test. Every covered call counts once, by how it ended, and a 2xx is an
answer. B passes when all four hold, and otherwise A stays:

1. B answers at least 3 points more of its calls, and the 95% range lies above 0.
2. Worth per call is no lower. Worth is the size part of the model that answered, and 0 for no answer.
3. The boxes' seconds on calls with no answer are no higher per call.
4. B still answers at least 3 points more when the calls of any one key are left out. With too few calls left to tell, the
   mark does not hold.

**The range.** Calls in one block share boxes, callers and queues, so the pair of blocks is the unit. For each pair,
`e = (y_b - r_b n_b) / N_b - (y_a - r_a n_a) / N_a`: y and n are the block's sums of the measure and of calls, r is the
arm's measure for each call and N its calls. The spread is the root of the sum of `e` squared, and the range is the
difference with 1.96 spreads each way.

**The safety stop.** At each block's end the gateway ends the test when the difference in calls answered, plus 3.5 spreads,
is under 0. It looks for harm alone, so looking often cannot help B pass. It needs 300 counted calls in each arm and 24 pairs
of blocks with calls. From a few pairs the spread comes out too small: with coins thrown on past calls and equal arms, it
stopped up to 4 tests in 100 without that line. With it, it stops 1 or 2 in 100 over 14 days. Its reason gives the
difference without the one key that matters most, so one caller's doing shows.

**Peeking.** `status` tells the days gone and the calls in each arm. `report` refuses until 15 minutes after the end, and a
test stopped early gets no verdict. Too few calls get none either, nor do more than 1 row in 1000 whose label differs from
the plan. Up to that share such rows are left out and counted in the report.

**The order of work.** A against A for 3 days, then A against B for 14. `start ab` refuses until an A/A has run to its end
with enough calls, right labels and no difference in the three measures. `start` also waits the 15 minutes, and
`report last` gives the test that the running one replaced.

## Consequences

- On past calls the spread is 1.1 to 2.6 points over 3 days, so up to about 1.2 over 14. At 1.2 mark 1 holds about 1 time
  in 100 with no true gain, half the time with a gain of 3 points, 4 times in 5 with 4 points and 19 in 20 with 5. Mark 4
  costs a little of that: on past calls laid out over 14 days with a gain of 3.8 points, 86 runs in 100 passed in place
  of 92.
- An A/A shows a difference in one of its three measures by chance in about 1 run in 13, and then has to run again.
- One key can end a test, by leaving its calls in the blocks of one arm. Alone it cannot make B pass, and two keys together
  can.
- On a gateway where one key makes nearly all the calls, mark 4 cannot hold. The A/A's report says so before the A/B.
- In a simulation with made-up boxes and callers, B answered 90% of the calls and A 74%, with a third fewer seconds of
  computer time per call. The size of that gain rests on guesses. Two of its rules leaked little into each other's blocks:
  the switched test gave 17.7 points where the rules alone differ by 16.6.
- B sends more calls to smaller models. When callers are patient it gives smaller models for no gain, and marks 1 and 2 keep
  A. Some boxes work more seconds than under A while the total falls. `report` shows it for each box, and `box-health` shows
  each box's share under B while an A/B runs.
- The gateway stores no answer, so the test cannot judge one. `report` gives each model's share of the answers by arm, to
  read beside the models' known test scores.
- An A/A shows that the labels and the ranges are sound. It cannot show how blocks of different orders leak into each other.
- A result covers the weeks tested on one gateway.
- The ledger cannot tell a named chat from an `auto` chat that missed its label, as one does between a restart and the
  gateway's first read. `report` counts all the chats with no label together.
- A failed try that another box covered has no slot time on its row, so its seconds are missing from both arms. A call that
  hung until the gateway gave up has none either, and all its time counts as its box's.
- A call that finds no box online leaves no row, so neither arm counts it. The order made no difference to it.
- A key can push a box down in B by leaving `auto` chats after 8 s, also during an A/A, when B's clock listens already. The
  box comes back as ordinary answers come in, half of them from A's blocks. A limit for each key would also mute the leaves
  of a busy app, which are what B learns from. A lasting rule has to look at this again.
- An older release leaves the column empty, ignores the setting and orders as today.

## Options turned down

- **Half of the callers on each order at the same time.** Both halves share the boxes and their queues, so each one's
  result would hold part of the other's.
- **A mark that joins a caller's repeats of one question.** Callers write their prompts afresh for each try, so a hash of the
  body misses many, and it would keep a trace of the prompt.
- **Time to the answer as a pass mark.** It looks at the answers that came, so an order that loses its slow calls looks
  faster.
- **A test that stops when B looks good.** Looking often and stopping on a good day finds a gain where there is none.
- **A table for the test.** The block follows from the arrival time, and the seed and the dates fit a setting.
- **A gap between blocks.** It changed the simulation's result by nothing and cost a tenth of the calls.
