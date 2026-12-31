# A test of the pool's order: plan

Sev asked whether the gateway can do better on speed, with A/B testing ahead of any change, and agreed to the outline: A is
today's order, B picks by how soon this answer should be ready with early give-ups counted, the gateway switches between
them in random ten-minute blocks, and A against A comes first. The decision is ADR 0106. It carries out issue #282 in part.

## Tasks, the test first in each

1. **The order of today, written down.** `TestOrderWithNoTest` holds draws taken from the code before the change.
2. **The store** (`internal/store/trial.go`, `performance.go`, `store.go`). The nullable column `usage.arm`, the read of a
   test's chats, the short leaves for arm B, and a setting that changes only from the value the writer read.
3. **The plan and the arms** (`internal/gateway/pool_trial.go`, `box_score.go`, `performance.go`). The seed's plan, arm B's
   clock beside today's record, and the arm in `orderPool`.
4. **The marks** (`internal/gateway/unified.go`). Each ledger row of an `auto` chat that a test covers holds its arm.
5. **The sums, the range and the rail** (`internal/gateway/pool_trial.go`).
6. **The command** (`internal/gateway/admin_trial.go`). `pool-trial start`, `stop`, `status` and `report`.
7. **The pages.** ADR 0106, `docs/operations.md`, "Testing the pool's order", and the architecture pages.
8. **What two reviews found.** Each call counts once, by its end, refusals too (`usage.arm` on failed tries). B has to pass
   without any one key. `start ab` needs a sound A/A, `start` keeps the test before it, and `box-health` shows B's shares.

## After the merge, each step Sev's

1. A release to the busiest gateway.
2. `pool-trial start aa 3`, and its report.
3. `pool-trial start ab 14`, and its report.
4. If B passes, a new ADR makes it the rule. The mark for `auto` chats then has to outlive the test, and the leaves that push
   a box down need another look.

## Left for later in issue #282

- Keeping a conversation on the box that holds its prefix.
- Failing a stream over at a deadline for its first byte.
- Taking the first box that frees when all are busy.
