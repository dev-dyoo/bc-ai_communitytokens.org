# Weekly sharing schedule: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to carry out this plan task by task. Steps use checkbox (`- [ ]`) syntax.

**Goal:** A producer gives ct-agent weekly hours. Outside them the box stays connected, takes no work and shows as paused (#229).

**Architecture:** Two pull requests. The first lets a connected box say "no new work for now, for this reason, until then", teaches the gateway and the pages to honour it, and uses it for the SIGTERM drain. The second adds the weekly schedule, which the agent evaluates on the producer's computer and reports through the same message.

**Tech stack:** Go standard library, `coder/websocket`, SQLite through `internal/store`. No new dependency.

**Spec:** `docs/design/2026-12-17-agent-schedule-design.md` and ADR 0026 (Proposed). Where they differ from "Decisions" below, the decisions win, and each pull request amends both for its part.

## Where this sits

| Work | How it uses this |
|---|---|
| #298, a busy or draining box | Pull request 1 delivers the draining half. A busy spell adds a reason, and keeps its connection row, since the box is still sharing |
| #260, `ct-agent pause` and `resume` | Adds the reason `manual` and a field in `config.json`, which the running agent already polls. Order when several apply: drain, manual, schedule |
| #246, jobs that run overnight | Asks `internal/schedule` whether the hours are open. Reads of finished work pass while paused, as video reads do here |
| ct-exec | Imports `internal/schedule`, which imports nothing from the agent |
| Hours set from the site | The gateway holds each box's schedule after pull request 2. Setting it needs a frame from gateway to agent and an owner-key route |
| Regional gateways (ADR 0062) | Every gateway takes pull request 1 before an agent with a schedule is released |

## What established practice says

- **Google's SRE book, "lame duck":** a backend that can serve asks clients to stop sending, calls in flight finish, and the wait is 10 to 150 s. Connected and serving are separate facts here too, and the grace is 120 s.
- **RFC 9110, 10.2.3:** `Retry-After` on a 503 says how long the service is expected to be away.
- **Nomad:** eligibility for new work is a flag of its own, apart from a drain with a deadline.
- **Ollama's scheduler (`server/sched.go`):** a request to unload waits for the running request to end.

## Decisions that change the design

1. **The schedule travels in one place, `Avail.Schedule`** (pull request 2). The design had it on the hello's card and in `avail` headers, where a rescan's later hello could bring an old one back. The gateway parses it with `internal/schedule`, keeps the normalized form, drops a zone outside `[A-Za-z0-9_+:/-]{1,64}`, and stamps both on a copy of the stored card. The public card shows `schedule` and `next_change`, as the design says. The comment at `api.go:1641`, which gives hiding a producer's schedule as the reason for the feed's 24 hours, is reworded: a producer who sets hours declares them.
2. **One state with a reason.** `drain` in pull request 1, `schedule` in 2. An unknown reason on a paused box counts as paused. An unknown state leaves the last one.
3. **A typed field, `Frame.Avail`, carries the whole state** in the first hello and in `avail` frames. A first hello without it means serving, as every older agent does. A later hello never changes the state.
4. **One goroutine in the agent decides and sends the state**, so frames leave in order, and before the first refusal they explain. On the gateway the state sits on `agentConn`, so a replaced connection cannot change its successor.
5. **The agent names the reason on the frame that ends a cut call** (`Frame.Reason` on `error`), and `relayFault` reads it there. Judging by the box's state at that moment races with a disconnect. An engine failure during the grace carries no reason and stays a fault. The trust is the same as a 503 with `Retry-After` has today.
6. **A pause leaves no mark in the pool.** `ErrPaused` records no failure. A resume clears the box's rests, which can otherwise last 30 minutes past it (`retryAfterMax`).
7. **A pause for the schedule or a drain closes the connection row**; a resume opens one. Hours, leaderboard, feed and badges then count sharing time. A box with nightly hours cannot earn Uptime Hero, which rewards sharing around the clock; its text says "online" where it said "connected".
8. **`last_seen` of an offline box is the later of `boxes.last_disconnect` and its last closed row.** The column is nullable, so a gateway rolled back to the release before ignores it.
9. **The pages say "Paused".** Telling a planned break from a crash is what the open connection buys, and #229 promised it on the card. The dashboard card, the hero profile and the messenger's contact show it with the return time in the reader's own zone. The map keeps showing the box as offline.
10. **On a schedule pause the agent frees the models it kept loaded itself** (`relay.keptAt`), and leaves a model the producer's own apps loaded. A drain unloads nothing.
11. **The agent reads the computer's time zone again at each poll**, and uses that one zone for the hours and the report. Go reads it once per process, so a laptop that travelled would keep the old hours. Windows reports its UTC offset, and a zone change there takes a restart; the docs say so.
12. **Enrolling again without `--online` keeps the saved schedule**, so a second run of the install command cannot open the box in the daytime.
13. **A window whose start equals its end is refused**, with `00:00-24:00` as the suggestion. So is a spec over 256 bytes.
14. **`configure --online` with no other setting saves the hours alone.** It reads no engine and picks no model, so it works with the engine off and leaves the shared models as they are. With another setting it runs in full and saves the hours too.
15. **`At` looks 15 days ahead, and the gateway keeps an `until` up to 15 days away.** A week with one gap, Sunday 02:00 to 03:00, loses it on the night the clocks go forward, so the next change is almost 14 days away.
16. **`run --online` saves before it takes the run lock**, and before the supervisor's token enters `cfg`. Beside an open run it would otherwise exit with success and lose the hours. The open run takes them up at its next poll.
17. **The daylight saving tests use `America/Denver`.** Current zone data keeps Edmonton on one offset all year from November 2026.

Left out: `ct-agent pause`, a busy reason, hours set from the site, an idle-only mode, holidays and dated exceptions.

## Global constraints

- Flag: `--online SCHEDULE` on `enroll`, `configure` and `run`. `24/7` clears a saved schedule. Config field: `"online"`. A box with none serves whenever it runs, as today.
- Grace for calls in flight at a schedule pause: 2 minutes. Poll of `config.json`: 30 seconds.
- More than 10 `avail` frames in a minute close the connection.
- `until` is dropped when it is past or more than 15 days ahead. `Retry-After` is whole seconds, at least 1, and absent without a valid `until`.
- Tests come first, reach loopback only and use injected clocks. Load the `test-writing` skill before the first one.
- House prose rules and Canadian spelling apply to every message, comment and doc.

## Review focus

Each has a test in the task named.

- The connection drops right after a call is cut: the box is not blamed (Task 1).
- A box resumes before the time it gave: the pool uses it at once (Task 1).
- A model rescan during a pause: the box stays paused (Tasks 1 and 3).
- The computer sleeps through a change: the right state applies within 30 seconds of waking (Task 5).
- `config.json` is broken or half edited while the agent runs: the last good schedule stays, with one line saying so (Task 5).

---

# Pull request 1: a connected box can say it takes no new work

Branch `feat/box-availability`. Older agents see no change.

### Task 1: The message, and the gateway honours it

**Files:** create `internal/gateway/avail.go`, `avail_test.go`; modify `internal/proto/frame.go`, `internal/gateway/hub.go`, `proxy.go`, `unified.go`, `box_health.go`, `internal/store/store.go`, `store_test.go`.

**Produces:**

```go
// proto
type Avail struct {
	State  string     `json:"state"`            // StateServing or StatePaused
	Reason string     `json:"reason,omitempty"` // ReasonDrain, later ReasonSchedule; while paused
	Until  *time.Time `json:"until,omitempty"`  // the next change, UTC, if known
}
// Frame.Avail *Avail `json:"avail,omitempty"`: the first hello, and avail.
// Frame.Reason string `json:"reason,omitempty"`: error only, when the agent ended the call for a pause.

// gateway
type AgentError struct{ Msg, Reason string }
type pausedError struct{ until time.Time }        // Unwrap gives ErrPaused
func (h *Hub) Serving(box string) bool            // connected and not paused
func (h *Hub) state(box string) (status string, next *time.Time) // online, paused or offline
type slotAsk struct{ owner, wait, jobRead bool }  // acquire's options
func (rh *replicaHealthState) clearBox(box string)
func (s *Store) SetLastDisconnect(ctx context.Context, box string, at time.Time) error // keeps the later time
```

- [ ] **Step 1: Write the failing tests.**
  - `TestAvailRows`: each row of the design's feed table, reading `connections` rows and events; `hours_online` leaves out paused time; a repeated state writes no row.
  - `TestPausedRouting`: the box host answers 503 with `Retry-After` equal to the seconds left; queued calls get the same; the pool skips the box and `/v1/models` on the shared host leaves its models out; no cooldown is set.
  - `TestPausedVideoJob`: status and `/content` reach the agent on both hosts, and the `/content` ledger row holds the agent's status; `POST /v1/videos` gets 503.
  - `TestPauseCutIsNoFault`: an `error` with a reason followed at once by a disconnect writes `box_fault` 0; an `error` without one from a paused box writes 1.
  - `TestEarlyResumeClearsRest`: a pool call gets the agent's own 503 with a long `Retry-After`; after `avail` serving, the next pool call reaches the box.
  - `TestAvailOrder`: a later hello without `Avail` leaves a paused box paused; `avail` on a replaced connection leaves the new one serving; an unknown reason pauses; an unknown state changes nothing.
  - `TestAvailLimits`: an `until` in the past or 9 days ahead is dropped and the state applies; the eleventh frame in a minute closes the connection.
  - `TestLastDisconnect`: pause at 1 h and disconnect at 10 h reads 10 h with no event at 10 h; a crash after a serving spell reads the restart's time; a box that only ever connected paused has a `last_seen`; a database without the column reads its rows.
- [ ] **Step 2:** Run them; they fail.
- [ ] **Step 3: Implement.** The gate sits in `Hub.acquire`; `jobRead` is a `GET` that `proto.ValidVideoJobPath` accepts. The checks at `proxy.go:332` and `unified.go:1393` stay on `Online`. The connection's reader goroutine alone opens and closes its row. A pause clears `b.loaded`, and `onlineSnapshots` skips the box.
- [ ] **Step 4:** `go test -race ./internal/proto ./internal/gateway ./internal/store` passes.
- [ ] **Step 5:** Commit `feat(gateway): route no work to a connected box that says it is paused`.

### Task 2: The API, MCP and the pages

**Files:** modify `internal/gateway/api.go`, `messenger.go`, `constellation.go`, `recommend.go`, `mcp_tools.go`, `testdata/mcp/*.golden.json`, `internal/badges/badges.json`, `badges_test.go`, `web/dashboard.js`, `web/hero.js`, `web/chat/messenger.js`, and their tests.

- [ ] **Step 1: Write the failing tests.**
  - `TestPausedCard`: `/api/boxes`, `/api/boxes/{name}` and `/_/status` give `status` `paused` and `next_change` (null when unknown and on an offline box); `last_seen` is live while paused.
  - `TestPausedCounts`: `/api/stats` counts the box in `boxes_paused` and leaves it out of `boxes_online`, the shared memory and GPU totals and `models_shared`; the constellation's figures and the recommend supply leave it out.
  - `TestMCPPausedBoxes`: `ct_list_boxes` takes `paused` as a status and returns the box under it alone, and under `all`.
  - Browser tests: the dashboard card, the hero profile and the messenger contact read `Paused, back at 18:00` (with the date when it is another day), or `Paused` without a time; a chat page offers no send to a paused box.
- [ ] **Step 2:** Run them; they fail.
- [ ] **Step 3: Implement.** `constellation.go:599`, `recommend.go:28` and `api.go:1564` move to `Serving`. Card order puts paused boxes with the offline ones.
- [ ] **Step 4:** `go test -race ./internal/gateway ./internal/badges ./web` and `./test.sh browser` pass.
- [ ] **Step 5:** Commit `feat(web): show a paused box and when it is back`.

### Task 3: A drain says so

**Files:** create `internal/agent/avail.go`, `avail_test.go`, `test/integration/avail_test.go`; modify `agent.go` (`session`, `serve`, `reply`, Version), `cmd/ct-agent/main_test.go`, `event/event.go`, the design, ADR 0026, ADR 0038's reference to a missing drain frame (a note in 0026), `docs/architecture/` 3 (agent and gateway), 6 and README.

**Produces:**

```go
// event.Availability{State, Reason, Until}, type "availability"
// One goroutine per connection owns the state: it sends avail, then lets refusals start.
// reply gains the header to send, so the agent's own 503s carry Retry-After: 30 for a drain.
```

- [ ] **Step 1: Write the failing tests.** `TestDrainSendsAvail`: SIGTERM with a call in flight sends `avail` paused with reason `drain` and no `until`, before the first refusal; the refusal carries `Retry-After: 30`; the call finishes. `TestStopSendsNone`: Ctrl-C closes at once, as today. `TestDrainEndToEnd`, with a gateway and two boxes on loopback: while one drains, pool calls go to the other and none fails.
- [ ] **Step 2:** Run them; they fail. **Step 3:** Implement. **Step 4:** `go test -race ./internal/agent/... ./cmd/ct-agent` and the integration test pass.
- [ ] **Step 5:** Amend the design and ADR 0026 with decisions 2 to 9. Rebase on `upstream/main`, set Version, run `./check.sh`, `./test.sh integration` and `./test.sh browser`, and have one fresh reviewer read the branch. Open the pull request, naming #229 and #298.

---

# Pull request 2: the weekly schedule

Branch `feat/agent-schedule`, on top of pull request 1. Every gateway runs at least pull request 1 before this agent is released: an older gateway keeps routing to a paused box, gets the agent's 503, and counts the pause as online.

### Task 4: The schedule package and the `--online` setting

**Files:** create `internal/schedule/schedule.go`, `schedule_test.go`, `fuzz_test.go`; modify `internal/agent/agent.go` (`Config`, `Env`, `Enroll`, `Configure`, `Run`, `Status`), `cmd/ct-agent/main.go`, and their tests.

**Produces:**

```go
type Schedule struct{ /* unexported */ } // the zero value is always open
func Parse(spec string) (Schedule, error)            // "24/7" gives the zero value
func (s Schedule) Always() bool                      // true also for a week with no gap
func (s Schedule) At(t time.Time) (open bool, next time.Time) // in t's location; next is zero when Always
func (s Schedule) String() string                    // normalized; "24/7" for the zero value
// agent: Config.Online string `json:"online,omitempty"`; Env.Online string; Env.OnlineSet bool
```

- [ ] **Step 1: Write the failing tests.**
  - `TestParseNormalizes`: `mo-fr 18:00-08:00;sa,su 00:00-24:00` gives `Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00`; `Sa-Mo` wraps the week.
  - `TestParseRefuses`: empty, `off`, `Mo`, `25:00-26:00`, `18:00`, `PH 10:00-12:00`, `08:00-08:00`, 257 bytes. Each error quotes the part it could not read and holds the example `Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00`.
  - `TestAt`: inside, outside, and at each boundary (open at the start, closed at the end); `Fr 22:00-02:00` on Saturday at 01:59 and 02:00; `Mo-Fr 18:00-08:00; Fr 18:00-24:00` on Saturday at 01:00 is closed; adjoining windows report the end of the joined window.
  - `TestAtDaylightSaving` in `America/Denver`, 2027: on 14 March a 02:30 start opens at 03:00 and `02:10-02:50` never opens; on 7 November `01:30-02:30` opens once and closes once; with Sunday 02:00 to 03:00 the one gap, the next change after 7 March at 03:00 is 21 March at 02:00.
  - `FuzzParse`: a spec that parses gives a `String` that parses to the same `String`, and `At` returns a `next` after `t` or zero.
  - `TestOnlineSaved`: each of the three commands writes the normalized spec; `24/7` removes the field; `run` and `enroll` without the flag keep a saved one; `run --online` with a supervisor's token leaves `token` out of the file.
  - `TestConfigureOnlineAlone`: with the engine off, the hours are saved and the models, engine and controls stay. `TestConfigureOnlineWithModel`: both are saved. `TestRunOnlineBesideRunning`: a second `run --online` saves the hours.
  - `TestOnlineFlagRefused`: a bad spec exits 2 with the parser's message, before any file or network use.
  - `TestStatusShowsSchedule`, at a fixed `Now`: `Schedule: Mo-Fr 18:00-08:00 (America/Edmonton)` and `Hours: paused by schedule; serving again Mon 18:00`. A box with no schedule prints neither.
- [ ] **Step 2:** Run them; they fail.
- [ ] **Step 3: Implement.** A later rule replaces the windows of the days it names; the run past midnight belongs to the day it starts on. `At` builds the windows of the days from `t`-1 to `t`+15, drops empty ones, joins those that touch, and reads the answer off the list. Turn a wall time into an instant like this, so a skipped or repeated hour causes one change at most:

  ```go
  // instant is the earliest moment the clock in loc shows wall (given as UTC fields) or later.
  // Try wall minus the offsets in force a day before and a day after. Take the earliest candidate
  // whose local reading equals wall. With none, wall falls in a skipped hour: the answer is the
  // ZoneBounds start of the candidate made with the earlier offset.
  func instant(wall time.Time, loc *time.Location) time.Time
  ```

  The flag's help says the box's card shows the hours. `Run` saves the flag before it takes the run lock and before it puts `env.Token` into `cfg`. A saved spec that does not parse ends `run` with `event.CodeConfigInvalid`.
- [ ] **Step 4:** `go test -race ./internal/schedule ./internal/agent ./cmd/ct-agent` passes; `go test -fuzz FuzzParse -fuzztime 20s ./internal/schedule` finds nothing.
- [ ] **Step 5:** Commit `feat(agent): save a weekly schedule with --online`.

### Task 5: The agent follows its hours, and the card shows them

**Files:** modify `internal/agent/hours.go`, `hours_test.go`, `avail.go`, `agent.go` (`serve`), `warm.go`, `keepalive.go`, `internal/proto/frame.go`, `internal/gateway/avail.go`, `api.go`, and their tests.

**Produces:** `proto.ScheduleInfo{Spec, Zone string}`, `Avail.Schedule *ScheduleInfo` and `Card.Schedule` (the stored copy); `schedule` on the public card, null without one; `Env.PauseGrace time.Duration` (0 is 2 min) and `Env.HoursAfter func(time.Duration) <-chan time.Time` (the schedule's waits; nil is `time.After`).

- [ ] **Step 1: Write the failing tests**, with the fake gateway and an injected clock.
  - `TestHelloCarriesState`: paused and serving, each with `until` and the schedule; a reconnect after a change carries the new state.
  - `TestPause`: `avail` paused with reason `schedule`, then a new chat gets 503 `box is outside its sharing hours` with `Retry-After`; the connection stays open and pings go on.
  - `TestPauseGrace`: a call still running after the grace ends at the engine, and its last frame is `error` with reason `schedule`; one that finishes inside the grace ends normally; a resume inside the grace leaves it running.
  - `TestPausedVideoReads`: status and `/content` are answered while paused and outlive the grace; `POST /v1/videos` gets 503.
  - `TestResume`: `avail` serving, then calls are answered.
  - `TestScheduleEdited`: a changed `online` applies at the next poll and sends `avail` even when the state stays; a broken file keeps the old schedule and prints one line across several polls.
  - `TestWakeAppliesChange`: the clock jumps past a change, and the next poll applies it.
  - `TestZoneChange`: the zone file changes under a running agent, and the next poll uses it.
  - `TestDrainWhilePaused`: the run still ends, and a schedule change during a drain sends no `serving`.
  - `TestAvailSchedule`, on the gateway: a new schedule reaches the card inside `CardEvery` and the models stay; a rescan's hello keeps it; an offline box still shows it; a bad spec or zone is dropped and the state applies; an `avail` without one clears it.
  - `TestAvailLimits`: a time 14 days ahead is kept and one 16 days ahead is dropped.
  - `TestPauseUnloads`: no preload or refresh while paused; after the last call ends, `/api/generate` gets `keep_alive` 0 for each model the agent kept and for no other; a resume preloads.
- [ ] **Step 2:** Run them; they fail.
- [ ] **Step 3: Implement.** The goroutine of Task 3 waits for the earlier of the next change and 30 s, reads the `online` field and the zone, and applies the result under `serve`'s mutex. A cut cancels with a pause cause (`context.CancelCauseFunc`), and `serve` sends the `error` frame when it sees that cause, since `relay.fail` sends none for a cancelled call. `warm` runs under a context of its own that a pause ends.
- [ ] **Step 4:** `go test -race ./internal/proto ./internal/agent/... ./internal/gateway` passes.
- [ ] **Step 5:** Commit `feat(agent): pause outside the schedule and stay connected`.

### Task 6: End to end, docs and version

**Files:** create `test/integration/schedule_test.go`; modify the design, ADR 0026, `web/security.html` (its FAQ says scheduling is planned) and `web/security_test.go`, `docs/architecture/3-components-agent.md`, `docs/windows.md`, `agent.go` and `cmd/ct-agent/main_test.go` (Version).

- [ ] **Step 1:** `TestScheduleEndToEnd`: a gateway and an agent on loopback. `configure --online` with a window that excludes now pauses a running agent; the API says `paused` with `schedule` and `next_change`, and a chat gets 503; `--online 24/7` brings it back and a chat is answered.
- [ ] **Step 2:** Try the unload against Ollama on this computer: `/api/ps` lists the model before the pause and leaves it out after.
- [ ] **Step 3:** Amend the design and ADR 0026 with decisions 1 and 10 to 16. The docs also say: an older `ct-agent configure` drops the `online` field when it saves, so going back a version opens the box all day; a gateway crash while a box is paused leaves its `last_seen` at the pause.
- [ ] **Step 4:** Rebase, run `./check.sh`, `./test.sh integration` and `./test.sh browser`, and have one fresh reviewer read the branch.
- [ ] **Step 5:** Open the pull request. Its description asks Sev to deploy the gateway to the hub, Frankfurt and Singapore before the agent release.
