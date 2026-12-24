# Performance badges: design and plan

**Goal:** Award three badges for speed, reliability and time online, by rule, from what the gateway already records. Carries out part of #392. Approved by Sev on 23 December 2026.

**Architecture:** The score's reader already walks every judged call once, in the ledger's order, through `Store.PerformanceBatch`. Two small per-box folds on that same stream answer Speed Tuner and Clean Streak. Uptime Hero reads the `connections` table. The database schema stays as it is.

## The badges

| Id | Name | Rule |
|---|---|---|
| `speed-tuner` | Speed Tuner | Of the box's last 100 served chats that report their tokens, at least 90 took 10 seconds or less for a standard answer |
| `clean-streak` | Clean Streak | 100 calls in a row served, with no box error between them |
| `uptime-hero` | Uptime Hero | Connected for at least 95% of some 7-day stretch |

## Decisions

- **Standard answer:** a call's time divided by `workOf` its tokens, the measure ADR 0058 set (300 tokens and a start of 150). The mark is that ADR's 10 seconds, the time that earns half marks. Queue time is outside it. It covers streamed answers and answers in one body, because streamed chats alone are rare.
- **Fairness:** the 100 calls of Speed Tuner and of Clean Streak come from at least 3 different keys. Calls with the box's own key and test calls are left out, as `PerformanceBatch` does.
- **Clean Streak:** a fault ends the streak, a covered pool failure included. A cancelled or abandoned chat, a 429 and a caller's bad request neither end nor extend it. A row from before faults were recorded (`Judged` false) ends it, so the count starts with the records that can prove it. A covered failure holds no key, so one caused by the owner's own call can end a streak; the ADR says so.
- **Uptime Hero:** overlapping connections count once. The box must have existed for the 7 days. Time the gateway itself was down counts against the box as recorded; after a crash the open rows close at the next start, so that time counts for it.
- **Date:** the end of the call, or of the 7 days, at which the rule was first met.
- **Privacy:** the badge tells the public one dated yes. The page and the API show when it was awarded, and no speed, share or score with it. ADR 0059 records this, against ADRs 0035, 0054 and 0056.
- **Left out:** Good Handoff needs a record the ledger lacks. Back Online would tell the public that a box had done badly.
- **Artwork:** 24x24 masters by hand after April's sheets: the speed gauge, the shield and the heartbeat monitor. April's review is still to come, and the pull request says so.

## Tasks

- [x] **1. Rules.** `internal/gateway/performance.go` (the reader), a new `internal/gateway/perf_badges.go` (the folds), `internal/gateway/badges.go` (rules), `internal/store` (a read of merged connection time). Tests first: each rule one short of its mark and at its mark; 2 keys and 3 keys; own-key and test calls; a fault, a covered failure, a cancel, an abandoned chat and an unjudged row inside a streak; an image-only box earning Clean Streak; overlapping connections; a window that starts mid-connection; a box younger than 7 days; a restart that reads the ledger again and awards nothing twice; a released name.
- [x] **2. Manifest, artwork, labels.** `internal/badges/badges.json`, `badges.go` (`showOrder`), `tools/art/prompts.json`, masters through `master.py`, PNGs through `tools/cmd/badges`. Update the exact lists in the tests that hold them.
- [x] **3. Docs.** ADR 0059, `docs/design/2026-12-11-badges-design.md`, `tools/art/README.md`.

`ct-agent` does not change, so its Version stays.
