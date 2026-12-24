# Weekly sharing schedule: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to carry out this plan task by task. Steps use checkbox (`- [ ]`) syntax.

**Goal:** A producer gives ct-agent weekly hours. Outside them the box stays connected, takes no work and shows as `paused` (#229).

**Architecture:** `internal/schedule` answers "open now, and when does that change". The agent acts on it and tells the gateway in the hello and in a new `avail` frame. The gateway mirrors the state on the agent's connection, gates work in `Hub.acquire`, and counts serving time only.

**Tech stack:** Go standard library, `coder/websocket`, SQLite through `internal/store`. No new dependency.

**Spec:** `docs/design/2026-12-17-agent-schedule-design.md` and ADR 0026. Where they differ from "Decisions" below, the decisions win, and Task 6 amends both.

## Global constraints

- Flag: `--online SCHEDULE` on `enroll`, `configure` and `run`. `24/7` clears a saved schedule.
- Config field: `"online"`. A box with none serves whenever it runs, as today.
- Grace for calls in flight: 2 minutes. Poll of `config.json`: 30 seconds.
- More than 10 `avail` frames in a minute close the connection.
- An older agent or gateway on either end keeps working as the design's compatibility table says.
- Tests come first, reach loopback only, and use injected clocks. Load the `test-writing` skill before the first one.
- House prose rules and Canadian spelling apply to every message, comment and doc.

## Decisions added to the design

1. **One state with a reason.** `reason` is `schedule` or `drain`. A SIGTERM drain sends `avail` too, with no end time, so the pool stops choosing the box at once. `ct-agent pause` (#260) and a busy spell (#298) can add reasons later; this change adds no command for them.
2. **A typed field carries the state.** `Frame.Avail` replaces the design's header strings. Every `avail` holds the whole state, the schedule included.
3. **The state sits on the gateway's `agentConn`**, so a replacing connection brings its own.
4. **A cut call ends with an `error` frame, sent explicitly.** `relay.fail` sends none for a cancelled call today. The gateway books an agent error from a paused box as no fault. An engine failure inside the 2-minute grace is therefore booked as no fault too.
5. **The agent's own 503s carry `Retry-After`:** the seconds to the next opening for a schedule, 30 for a drain. `answerFault` then books neither as a fault.
6. **`last_seen` of an offline box is the later of `last_disconnect` and the last closed row.** A crash leaves `last_disconnect` old, while the restart closes the open rows.
7. **The gateway checks what the agent declares.** It parses the spec with `internal/schedule` and keeps the normalized form, drops a zone outside `[A-Za-z0-9_+:/-]{1,64}`, and ignores an `until` that is past or more than 8 days ahead.
8. **Model memory.** While paused, no preload or refresh runs. Once the calls in flight end, the agent unloads the shared models Ollama lists, unless the keep-alive is 0. A resume starts `warm` afresh, which preloads as ADR 0034 says.
9. **Windows reports its UTC offset as the zone.** The zone is for display alone, and a table of Windows zone names would serve nothing else.
10. **Enrolling again without `--online` keeps the saved schedule**, so a second run of the install command cannot open the box in the daytime.
11. **A window whose start equals its end is refused** as ambiguous, with `00:00-24:00` as the suggestion. A spec over 256 bytes is refused.

## Review focus

Each has a test in the task named.

- The computer sleeps through a change and wakes inside the other state: it applies within 30 seconds (Task 3).
- `config.json` is broken or half edited while the agent runs: the last good schedule stays, with one line saying so (Task 3).
- The gateway drops and the agent reconnects after a change: the hello carries the state of that moment (Task 3).
- `run --online` under a supervisor: the supervisor's token never reaches `config.json` (Task 2).
- A second connection on the same token pauses or ends: only its own row and state change (Task 4).

---

### Task 1: The schedule package

**Files:** create `internal/schedule/schedule.go`, `schedule_test.go`, `fuzz_test.go`.

**Produces:**

```go
type Schedule struct{ /* unexported */ } // the zero value is always open
func Parse(spec string) (Schedule, error)            // "24/7" gives the zero value
func (s Schedule) Always() bool                      // true also for a week with no gap
func (s Schedule) At(t time.Time) (open bool, next time.Time) // in t's location; next is zero when Always
func (s Schedule) String() string                    // normalized; "24/7" for the zero value
func Zone(t time.Time) string                        // IANA name, else the offset, such as "-07:00"
```

- [ ] **Step 1: Write the failing tests.**
  - `TestParseNormalizes`: `mo-fr 18:00-08:00;sa,su 00:00-24:00` gives `Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00`; `Sa-Mo` wraps the week.
  - `TestParseRefuses`: empty, `off`, `Mo`, `25:00-26:00`, `18:00`, `PH 10:00-12:00`, `08:00-08:00`, 257 bytes. Each error quotes the part it could not read and holds the example `Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00`.
  - `TestAt`: inside, outside, and at each boundary (open at the start, closed at the end); `Fr 22:00-02:00` on Saturday at 01:59 and 02:00; `Mo-Fr 18:00-08:00; Fr 18:00-24:00` on Saturday at 01:00 is closed; adjoining windows report the end of the joined window.
  - `TestAtDaylightSaving` in `America/Edmonton`, 2027: on 14 March a 02:30 start opens at 03:00 and `02:10-02:50` never opens; on 7 November `01:30-02:30` opens once and closes once.
  - `FuzzParse`: a spec that parses gives a `String` that parses to the same `String`, and `At` returns a `next` after `t` or zero.
- [ ] **Step 2:** `go test ./internal/schedule` fails to build.
- [ ] **Step 3: Implement.** A later rule replaces the windows of the days it names; the run past midnight belongs to the day it starts on. Turn a wall time into an instant like this, so a skipped or repeated hour causes one change at most:

  ```go
  // instant is the earliest moment the clock in loc shows wall (given as UTC fields) or later.
  // Try wall minus the offsets in force a day before and a day after. Take the earliest candidate
  // whose local reading equals wall. With none, wall falls in a skipped hour: the answer is the
  // ZoneBounds start of the candidate made with the earlier offset.
  func instant(wall time.Time, loc *time.Location) time.Time
  ```

  `At` builds the windows of the days from `t`-1 to `t`+8, drops empty ones, joins those that touch, and reads the answer off the list.
- [ ] **Step 4:** `go test -race ./internal/schedule` passes; `go test -fuzz FuzzParse -fuzztime 20s ./internal/schedule` finds nothing.
- [ ] **Step 5:** Commit `feat(schedule): parse weekly hours and find the next change`.

### Task 2: Protocol types and the `--online` setting

**Files:** modify `internal/proto/frame.go`, `internal/agent/agent.go` (`Config`, `Env`, `Enroll`, `Configure`, `Run`, `Status`, `shareSummaryLines`), `cmd/ct-agent/main.go`, and their tests.

**Produces:**

```go
// proto
type ScheduleInfo struct {
	Spec string `json:"spec"`
	Zone string `json:"zone"`
}
type Avail struct {
	State    string        `json:"state"`            // StateServing or StatePaused
	Reason   string        `json:"reason,omitempty"` // ReasonSchedule or ReasonDrain, while paused
	Until    *time.Time    `json:"until,omitempty"`  // the next change, UTC
	Schedule *ScheduleInfo `json:"schedule,omitempty"`
}
// Frame.Avail *Avail `json:"avail,omitempty"`: hello and avail. Card.Schedule *ScheduleInfo `json:"schedule,omitempty"`.
// agent
// Config.Online string `json:"online,omitempty"`; Env.Online string; Env.OnlineSet bool
```

- [ ] **Step 1: Write the failing tests.**
  - `TestOnlineSaved`: each of the three commands writes the normalized spec; `24/7` removes the field; `run` and `enroll` without the flag keep a saved one.
  - `TestRunOnlineKeepsSupervisorTokenOut`: `run --online` with `Env.Token` set leaves `token` absent from the file.
  - `TestOnlineFlagRefused` in `cmd/ct-agent`: a bad spec exits 2 with the parser's message, before any file or network use.
  - `TestStatusShowsSchedule`, at a fixed `Now`: `Schedule: Mo-Fr 18:00-08:00 (America/Edmonton)` and `Hours: paused by schedule; serving again Mon 18:00`. A box with no schedule prints neither.
- [ ] **Step 2:** Run them; they fail.
- [ ] **Step 3: Implement.** `Run` saves the flag after it holds the run lock and before it puts `env.Token` into `cfg`. A saved spec that does not parse ends `run` with `event.CodeConfigInvalid`.
- [ ] **Step 4:** `go test -race ./internal/proto ./internal/agent ./cmd/ct-agent` passes.
- [ ] **Step 5:** Commit `feat(agent): save a weekly schedule with --online`.

### Task 3: The agent pauses and resumes

**Files:** create `internal/agent/hours.go` and `hours_test.go`; modify `agent.go` (`session`, `serve`, `reply`), `warm.go`, `keepalive.go`, `event/event.go`.

**Consumes:** Tasks 1 and 2.

**Produces:** the wire behaviour Task 4 mirrors, and:

```go
// Env.PauseGrace time.Duration: 0 is 2 min
// Env.HoursAfter func(time.Duration) <-chan time.Time: the schedule's waits, on Now's clock; nil is time.After
// event.Availability{State, Reason, Until, Schedule}, type "availability"
```

- [ ] **Step 1: Write the failing tests**, with the fake gateway and an injected clock.
  - `TestHelloCarriesState`: paused and serving, with `until` and the schedule; a reconnect after a change carries the new state.
  - `TestPause`: `avail` paused with reason `schedule`; a new chat gets 503 `box is off schedule until 18:00` and `Retry-After`; the connection stays open and pings go on.
  - `TestPauseGrace`: a call still running after the grace ends at the engine, and its last frame is `error` with `box is off schedule`; one that finishes inside the grace ends normally; a resume inside the grace leaves it running.
  - `TestPausedVideoReads`: `GET /v1/videos/{id}` and `/content` are answered while paused and outlive the grace; `POST /v1/videos` gets 503.
  - `TestResume`: `avail` serving, then calls are answered.
  - `TestScheduleEdited`: a changed `online` applies at the next poll and sends `avail` even when the state stays; a broken file keeps the old schedule and prints one line across several polls.
  - `TestWakeAppliesChange`: the clock jumps past a change, and the next poll applies it.
  - `TestDrainSendsAvail`: reason `drain`, no `until`, the schedule kept; the refused call carries `Retry-After: 30`; a drain while paused still ends the run.
  - `TestPauseUnloads`: no preload or refresh while paused; after the last call ends, `/api/generate` gets `keep_alive` 0 for each shared model `/api/ps` lists and for no other; with a keep-alive of 0 it gets none; a resume preloads.
- [ ] **Step 2:** Run them; they fail.
- [ ] **Step 3: Implement** in `hours.go`: one goroutine per connection waits for the earlier of the next change and 30 s, reads the `online` field, and applies the result under `serve`'s mutex. `inflight` holds each call's `context.CancelCauseFunc` and whether it reads a video job. A cut cancels with a pause cause, and `serve` sends the `error` frame when it sees that cause. `warm` runs under a context of its own that a pause ends. The card's `Schedule` changes with the spec, so a later rescan hello keeps it.
- [ ] **Step 4:** `go test -race ./internal/agent/...` passes.
- [ ] **Step 5:** Commit `feat(agent): pause outside the schedule and stay connected`.

### Task 4: The gateway mirrors the state

**Files:** create `internal/gateway/avail.go` and `avail_test.go`; modify `hub.go`, `proxy.go`, `unified.go`, `box_health.go`, `internal/store/store.go`, `internal/store/store_test.go`.

**Consumes:** `proto.Avail`, `schedule.Parse`.

**Produces:**

```go
var ErrPaused = errors.New("box paused")
type pausedError struct{ until time.Time }    // Unwrap gives ErrPaused
func (h *Hub) Serving(box string) bool        // connected and not paused
func (h *Hub) status(box string) string       // "online", "paused" or "offline"
func (h *Hub) nextChange(box string) *time.Time
func (h *Hub) acquire(ctx context.Context, name string, owner, wait, jobRead bool) (waited bool, err error)
func (s *Store) SetLastDisconnect(ctx context.Context, box string, at time.Time) error // keeps the later time
// boxes.last_disconnect INTEGER, null until set: in schema and in addedColumns
```

- [ ] **Step 1: Write the failing tests.**
  - `TestAvailRows`: each row of the design's feed table, reading the `connections` rows and the events; `hours_online` leaves out paused time; a repeated state writes no row.
  - `TestPausedRouting`: the box host answers 503 with `Retry-After` equal to the seconds left; queued calls are turned away with the same; the pool skips the box and `/v1/models` on the shared host leaves it out; no cooldown is set.
  - `TestPausedVideoJob`: status and `/content` reach the agent on both hosts, and the `/content` ledger row holds the agent's status.
  - `TestPauseCutIsNoFault`: an `error` frame from a paused box writes `box_fault` 0; the same frame from a serving box writes 1; a 503 with `Retry-After: 30` during a drain writes 0.
  - `TestAvailChecked`: a bad spec, a bad zone and an `until` 9 days ahead are dropped and the state still applies; the eleventh frame in a minute closes the connection.
  - `TestAvailSchedule`: a new schedule reaches `card_json` inside `CardEvery`, and the models stay.
  - `TestLastDisconnect`: pause at 1 h and disconnect at 10 h reads 10 h with no event at 10 h; a crash after a serving spell reads the restart's time; a box that only ever connected paused has a `last_seen`; a database without the column reads its rows.
  - `TestReplacedConnectionAvail`: a pause on a replaced connection leaves the new one serving.
- [ ] **Step 2:** Run them; they fail.
- [ ] **Step 3: Implement.** The state on `agentConn` changes under `h.mu`. Its row id belongs to the reader goroutine, which alone opens and closes rows. A pause also clears `b.loaded`. `onlineSnapshots` skips paused boxes. The checks at `proxy.go:332` and `unified.go:1393` stay on `Online`. `statusOf` maps `ErrPaused` to 503, `isHubRelayErr` accepts it, and both `tryGroup` passes skip `recordFailure` for it.
- [ ] **Step 4:** `go test -race ./internal/gateway ./internal/store` passes.
- [ ] **Step 5:** Commit `feat(gateway): route no work to a paused box and count serving hours`.

### Task 5: The read API

**Files:** modify `internal/gateway/api.go`, `messenger.go`, `constellation.go`, `recommend.go`, and their tests.

**Consumes:** `Hub.Serving`, `Hub.status`, `Hub.nextChange`.

- [ ] **Step 1: Write the failing tests.** `TestPausedCard`: `/api/boxes` and `/api/boxes/{name}` give `status` `paused`, `schedule` and `next_change`, both null without a schedule; `last_seen` is live while paused; `/_/status` says `paused`. `TestPausedCounts`: `/api/stats` leaves the box out of `boxes_online`, the shared memory and GPU totals and `models_shared`, and counts it in `boxes_paused`; the constellation's online count, capabilities and models and the recommend supply leave it out.
- [ ] **Step 2:** Run them; they fail.
- [ ] **Step 3: Implement.** `constellation.go:599`, `recommend.go:28` and `api.go:1564` move to `Serving`; the card and `/_/status` read `status`. The card's `last_seen`, `card` and the card cache keep `Online`.
- [ ] **Step 4:** `go test -race ./internal/gateway ./web` passes, and the dashboard shows the paused box as Offline with a last-seen time.
- [ ] **Step 5:** Commit `feat(gateway): show a paused box, its hours and its next change on the API`.

### Task 6: End to end, docs and version

**Files:** create `test/integration/schedule_test.go`; modify the design, ADR 0026, `docs/architecture/3-components-agent.md` (frames, flags, events, configuration, timers), `docs/architecture/3-components-gateway.md` (routes, tables, memory), `docs/windows.md` if it lists flags, `internal/agent/agent.go` and `cmd/ct-agent/main_test.go` (Version).

- [ ] **Step 1:** `TestScheduleEndToEnd`: a gateway and an agent on loopback. `configure --online` with a window that excludes now pauses a running agent; the API says `paused` and a chat gets 503; `--online 24/7` brings it back and a chat is answered.
- [ ] **Step 2:** Try the unload against Ollama on this computer: `/api/ps` lists the model before the pause and leaves it out after.
- [ ] **Step 3:** Amend the design and ADR 0026 with the decisions above. The ADR also notes that sharing only while the computer is idle (`--when-idle`) was considered and dropped. Set `Version` to the patch after the one on `upstream/main` that day (0.1.23 on 24 December).
- [ ] **Step 4:** Rebase on `upstream/main`. Run `./check.sh`, then `./test.sh integration` and `./test.sh browser`. Have one fresh reviewer read the whole branch, and fix what holds up.
- [ ] **Step 5:** Commit `docs: record the schedule as built (#229)` and open the pull request, naming #229 and ADR 0026 in What changed.
