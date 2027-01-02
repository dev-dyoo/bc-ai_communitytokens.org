# Producer schedules for ct-agent

Status: built, for review. ADR 0026 records the decision. The work comes in
two pull requests (`docs/superpowers/plans/2026-12-24-agent-schedule.md`): the
first lets a connected box say that it takes no new work, and a drain uses it;
the second adds the schedule.

## Why

Many producers have a computer with a good GPU that sits idle at night or on
weekends, and busy with their own work in the daytime. They want to put it on
the grid during off-hours only. Today a box is online while `ct-agent run`
runs and offline when it stops, so a producer who wants hours has to start
and stop the agent by hand or with an OS scheduler.

This design lets the producer give ct-agent a weekly schedule. Inside the
schedule the box serves as it does today. Outside it the agent stays
connected and takes no work. The producer can change the schedule while the
agent runs, and the gateway learns of the change. The gateway exposes the
schedule and the box's state on its read API, so the pages can show them in
a later change.

The schedule lives in the agent and travels over the agent's own
connection, instead of in a cron job or another OS scheduler that starts and
stops ct-agent. Two things follow:

- **It works the same on every platform.** One schedule string means the
  same thing on macOS, Linux and Windows, with no launchd, systemd or Task
  Scheduler setup for the producer to learn.
- **A web page can set it later.** The schedule is data that the agent and
  the gateway both hold and exchange, so a later change can let a producer
  set their hours from the site: the gateway sends the new schedule down
  the same connection and the agent applies it. An OS scheduler leaves the
  hours in a file only the computer can read, which the site can never
  reach.

## Goals

- A schedule switch on ct-agent in a well-known format: one daily window, or
  a window per weekday.
- Outside the schedule the agent keeps its connection and takes no work.
- A schedule change reaches a running agent and the gateway without a
  restart.
- The read API carries the schedule, the state and the next change, ready
  for the pages.
- Online hours, the leaderboard and the activity feed count only the hours a
  box takes work.

## Out of scope

- ct-exec. It is on the MCP stack (#214, #215), which has yet to merge. The
  schedule code lives in its own package so ct-exec can use it after.
- A manual pause command, which ADR 0107 adds, and holidays and dated
  exceptions.
- Setting the schedule from the site. This design keeps the path open: the
  gateway already holds each box's schedule, and a later change adds a frame
  from gateway to agent that carries a new one, sent only for the box's
  owner.

## What the repository sets

1. **Online hours come from connection rows.** `store.ConnectionStats` and
   `store.BoxConnStats` sum the `connections` rows. Those rows feed
   `hours_online` on each card, the leaderboard (`gateway/leaderboard.go`)
   and the `box_online` and `box_offline` activity events. A connection kept
   open while paused would count paused hours as online hours, a figure the
   definition of done (item 6) forbids. So a pause closes the box's
   connection row and a resume opens a new one, while the websocket stays up.
2. **A later hello is rate-limited.** `Hub.setCard` drops a hello that comes
   within `CardEvery` (10 s) of the last card. A pause or resume sent only in
   a hello could be lost, so the state travels in its own frame.
3. **The gateway drops frame types it does not know.** `Hub.read` ignores
   them, so a new frame type is safe with an older gateway. The agent also
   refuses work while paused, so an older gateway that still routes calls
   gets a clear 503.
4. **The pages treated any status other than `online` as offline**
   (`web/dashboard.js`, `web/app.js`), so a page loaded before this change
   shows a paused box as offline.
5. **Every route to a box passes through the hub.** `proxy.go` and
   `unified.go` check `Hub.Online`, take a slot through `Hub.acquire`, and
   pick boxes from `Hub.onlineSnapshots`. One gate in the hub covers them
   all.

## Approaches weighed

| Approach | What it gives | Why turned down or taken |
|---|---|---|
| A. The agent disconnects outside the schedule | Smallest change; the gateway needs nothing | Turned down: the gateway cannot tell a scheduled break from a crash, cannot say when the box returns, and learns of a schedule change only at the next connect |
| B. The agent keeps the connection and reports its state (this design) | The gateway knows the box is paused and until when; changes arrive live | Taken |
| C. The gateway holds and evaluates the schedule | The gateway decides without the agent | Turned down: the gateway would need the producer's time zone and clock rules, and a schedule edited on the computer would have to travel there anyway |
| D. The OS scheduler starts and stops ct-agent (launchd, systemd timers, Task Scheduler) | No code | Turned down: different and fiddly on each OS, calls in flight end without a grace, the gateway sees only crashes, and the hours stay in a file the site can never read or set |
| E. Cron syntax for the schedule | Familiar to developers | Turned down: cron names moments, so each window takes a start line and a stop line; an agent that starts or wakes after a start time misses it, while a window is checked against the clock each time and serves at once inside it |

## Design

### The schedule format

A subset of the OpenStreetMap `opening_hours` syntax, a documented format for
opening hours used by maps and many tools:

```
24/7
22:00-07:00
Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00
Mo-Th 19:00-07:00; Fr 17:00-24:00; Sa 00:00-24:00; Su 00:00-20:00
```

- Days are `Mo Tu We Th Fr Sa Su`, in ranges (`Mo-Fr`) and lists (`Sa,Su`),
  in any letter case. A rule without days applies every day.
- Times are `HH:MM-HH:MM`, several per day separated by commas. `24:00` ends
  a day. An end before its start runs past midnight into the next day, as in
  OpenStreetMap: `Fr 22:00-02:00` serves from Friday 22:00 to Saturday 02:00.
- Rules are separated by `;`. A later rule replaces earlier rules for the
  days it names, as in OpenStreetMap: `Mo-Fr 18:00-08:00; Fr 18:00-24:00`
  gives Friday the second window.
- `24/7` means always. Anything outside the subset is refused with a message
  that quotes the part it could not read and gives an example. Months,
  holidays, `off`, week numbers and sunrise times are outside the subset.
- A window whose start equals its end is refused, with `00:00-24:00` as the
  suggestion. So is a schedule over 256 bytes.
- The schedule runs on the computer's local clock and time zone. Daylight
  saving changes follow the zone: a window that starts at 02:30 on the night
  the clock skips 02:00 to 03:00 starts at 03:00.

A new package, `internal/schedule`, holds the parser and the clock logic and
imports nothing from the agent:

- `Parse(spec string) (Schedule, error)`
- `(Schedule) At(t time.Time) (open bool, next time.Time)`: the state at `t`
  in `t`'s location, and when it next changes, looked for 15 days ahead. `next`
  is zero for `24/7` and when that range holds no change. A week with one gap,
  Sunday 02:00 to 03:00, loses it on the night the clocks go forward, so the
  next change can be almost 14 days away.
- `(Schedule) String() string`: the normalized form, which is what the agent
  saves and reports.

### ct-agent

- A flag `--online SCHEDULE` on `enroll`, `configure` and `run`. Each of the
  three writes it to `config.json` as `"online"` (an `OnlineSet` field on
  `Env` records that it was passed). `--online 24/7` clears a saved
  schedule. A box with no schedule serves whenever it runs, as today.
  Enrolling again without the flag keeps the saved schedule.
- `configure --online` with no other setting saves the hours alone. It reads no
  engine and picks no model, so it works with the engine off. With another
  setting it runs in full and saves the hours too.
- **`config.json` is the one source of the schedule.** `run` lays
  `--allow-tools` and `--vouched-only` over the file in memory and saves
  neither (`agent.go:1197-1200`, `1224-1227`); only `Enroll` and `Configure`
  call `SaveConfig`. A schedule held that way would lose to the 2-second
  poll below, which reads the file: `run --online "22:00-07:00"` with
  nothing saved would serve all day after 2 seconds. So `run --online`
  writes the schedule to `config.json` before it takes the run lock, so it
  counts beside an agent that already runs, and the
  latest write wins: a later `configure --online` replaces it, and the
  running agent applies that within 2 seconds. A `run` without `--online`
  leaves the saved schedule as it is.
- `ct-agent status` prints the schedule, whether the box serves now, and the
  next change in local time.
- **A running agent picks up a change.** It reads the `online` field of
  `config.json` every 2 seconds (30 before
  ADR 0107). `ct-agent configure --online "..."` then
  takes effect on a running box within 2 seconds. A poll works on every OS
  ct-agent builds for; SIGHUP has no Windows equivalent. The read takes the
  schedule only: a changed token, engine or model list keeps today's rules
  (`runner.reload`). A file that does not read leaves the hours as they are,
  and one line says so. The agent reads the computer's time zone at each look
  too, so the hours follow a laptop that travels.
- **Start of a window (resume):** the agent sends `avail` with state
  `serving` and takes calls.
- **End of a window (pause):** the agent sends `avail` with state `paused`.
  It answers each new `req` with 503, the message "box is outside its sharing
  hours" and a `Retry-After`, apart from the reads of a video job it already took (see
  Routing below), which it answers as today. Calls in flight get a grace of 2 minutes. After the grace the
  agent cancels the calls still running, and each ends with an `error`
  frame. The websocket, its pings and its pongs carry on. Once the last call
  has ended, the agent asks Ollama to unload each model it had Ollama keep,
  and leaves those another program loaded. A resume preloads again.
- **Connecting:** the hello carries the state at that moment (below), so the
  gateway never routes a call to a box that connects while paused.
- **A schedule change** sends `avail` with the new schedule, even when the
  state stays the same, so the gateway has the new schedule and next change.
- **Resume during the grace.** When the next window opens before the grace
  ends, the grace ends and the calls in flight carry on.
- **The producer's own calls** are refused while paused, the same as every
  caller's. A producer who wants to test a paused box sets
  `--online 24/7` for the test.
- Status lines, in the existing format: `08:00:00 paused by schedule;
  serving again Mon 18:00` and `18:00:00 serving by schedule; pausing Tue
  08:00`.

### Protocol (`internal/proto`)

- `Avail.Schedule *ScheduleInfo`, JSON `schedule`, omitted when empty. It
  travels in `avail` alone, since a rescan's later hello could bring an old one
  back. The gateway parses it, normalizes it and puts it on the card it stores:

  ```json
  {"spec": "Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00", "zone": "America/Edmonton"}
  ```

  `zone` is the IANA name from `TZ` or the target of `/etc/localtime` on
  Unix. When none is found, as on Windows, it is the UTC offset, such as
  `-07:00`, and a zone change takes a restart of the agent. The card is stored
  in `boxes.card_json`, so the gateway keeps the schedule while the box is
  offline. A zone that is neither a known name nor such an offset keeps the
  schedule off the card (#553).
- `Frame.Avail`, JSON `avail`, holds the box's state: `state` (`serving` or
  `paused`), `reason` (why it is paused: `drain`, and `schedule` with the
  second pull request) and `until` (RFC 3339 in UTC, the next change; absent
  when the agent knows none). An older gateway ignores it.
- The first hello of a connection carries it. A first hello without it means
  serving, as from every older agent. A later hello leaves the state alone.
- A new frame type, `avail`, from agent to gateway, carries it at each change.
  With the second pull request it holds the schedule too (`spec` and `zone`),
  so a change never waits on the hello limit (`CardEvery`).
- An unknown `reason` still pauses the box. An unknown `state` changes nothing.
- `Frame.Reason`, JSON `reason`, on an `error` frame says that the agent ended
  the call for a pause. The gateway then counts no failure against the box.

### Gateway

- Each `agentConn` holds the state its agent gave and its own connection row
  id (0 while paused), so a replaced connection changes neither the state nor
  the row of the one after it.
- `ServeAgent` reads `avail` from the first hello. It opens a connection row
  only for a serving box.
- `until` is dropped when it is past or more than 15 days ahead.
- `Hub.read` handles `avail` and applies each one at once: the state,
  `until`, and the schedule on the card (in memory and in `card_json`). An
  `avail` that repeats the state writes no connection row. An honest agent
  sends a few a day, so an agent that sends more than 10 in a minute is
  misbehaving: the gateway closes its connection with that reason. Every
  frame is applied, so the gateway's state never lags the agent's last
  word.
- **Accounting.** A pause closes the connection's row (`CloseConnection`). A
  resume opens a new one (`OpenConnection`). The store records `box_online`
  when a box's first open row opens and `box_offline` when its last open
  row closes, so the feed reads:

  | What happens | Rows | Feed |
  |---|---|---|
  | Pause | the row closes | `box_offline` |
  | Resume | a row opens | `box_online` |
  | Disconnect while paused | none open; `last_disconnect` set | nothing |
  | Connect while paused | none opened | nothing |
  | A new connection replaces a serving one, both serving | new opens, old closes | nothing |
  | A new connection that is paused replaces a serving one | old closes | `box_offline` |

  `hours_online`, the leaderboard and the activity feed then count serving
  hours only.
- **`Online` keeps its meaning: connected.** Enrollment's check of the
  connection (`enroll.go`), `lastSeen`, the card's `last_seen` and the
  card cache read `Online` as today.
- **`last_seen` of an offline box.** An offline card takes `last_seen` from
  `MAX(disconnected_at)` (`store.go:1240`, read at `api.go:893`). A paused
  box's last row closed at the pause, so a box that pauses at 1 h and
  disconnects at 10 h would show 1 h. A new column, `boxes.last_disconnect`
  (Unix seconds, null until first set), holds the time the box's connection
  last ended. The hub writes it at every disconnect, paused or serving, and
  at gateway shutdown for each connected box. The offline card's `last_seen`
  is the later of the column and `MAX(disconnected_at)`, which also covers a
  box with no value yet and a gateway that was rolled back for a while. A
  serving box's disconnect writes the same time to both, so its
  card reads as today. A zero-length connection row at the disconnect would
  fix `last_seen` too, but it adds a `box_online` and `box_offline` pair to
  the feed, so this design keeps the time on the box.
- **Routing.** `Hub.Serving(box)` means connected and not paused. The pause
  gate sits in `Hub.acquire`, which every call to a box passes through
  (`Hub.do`). `acquire` gains a `jobRead bool`: `do` sets it from the
  request frame when the call is a `GET` that `proto.ValidVideoJobPath`
  accepts. `acquire` refuses a paused box with a new error, `ErrPaused`,
  unless `jobRead` is set. The proxy answers `ErrPaused` with 503 and a
  `Retry-After` header counting the seconds to `until` (left out when
  `until` is unknown). A pause turns away the requests waiting in the box's
  queue with `ErrPaused`, apart from video job reads.
- The box proxy's check before the call (`proxy.go:314`) stays on `Online`:
  a paused box is connected, so its calls reach `acquire`. Moved to
  `Serving`, that check would answer a paused box's video job reads with
  503 "box offline" and no `Retry-After`, and `ErrPaused` would come up only
  in a race. The unified host's video read keeps its `Online` check
  (`unified.go:1236`) for the same reason.
- **The pool.** `ErrPaused` and a call the agent ends for a pause count as no
  failure of the box. A resume ends the box's rests, which can otherwise
  outlast the pause by 30 minutes. A new connection that serves after a pause
  is a resume too. A pool call gets `box paused`, or a `Retry-After`, only
  when every box that fits it is paused; the time is the first of theirs.
- Checks that choose a box for new work move to `Serving`:
  `onlineSnapshots` skips paused boxes, so the unified router never picks
  one, `POST /v1/videos` among its calls (`unified.go`), and the
  messenger's choice of box (`messenger.go`) passes a paused box by. The
  card's status and `/api/stats` read both (`online`, `paused`, `offline`).
  Calls in flight finish, or end when the agent cancels them after the grace.
- **Video job reads pass while paused.** A video job is async: once
  `POST /v1/videos` answers with a job id, the box has no call in flight,
  and the status (`GET /v1/videos/{id}`) and `/content` arrive later as new
  `req`s (`proto.ValidVideoJobPath`). The grace never covers them. A job
  taken at 17:55 runs on in the engine past 18:00. Refusing its reads would
  leave the consumer waiting for the next window on the box host, and on the
  unified host the gateway forgets the job 2 hours after the POST
  (`videoJobTTL`) and answers 404. So both GETs pass while paused, on the
  box host and the unified host: each keeps its `Online` check, `acquire`
  lets the read through, and the agent answers it. The `/content` read
  writes its ledger row with the agent's status. A new `POST /v1/videos` is
  new work and gets 503.

### A drain

SIGTERM drains `ct-agent run` (ADR 0038): the calls in flight finish and new
ones are refused. The agent now sends `avail` with `paused` and the reason
`drain` before the first refusal, so the gateway routes new calls elsewhere at
once. A drain has no known end, so the frame has no `until`, and a call that
the agent still refuses carries `Retry-After: 30`. Ctrl-C stops at once, as
before.

### Read API and pages

On `GET /api/boxes` and `GET /api/boxes/{name}`, each card gains:

| Field | Values | Source |
|---|---|---|
| `status` | `online`, `paused` or `offline`; `paused` means connected and taking no new work | counted by the gateway |
| `schedule` | `{"spec": ..., "zone": ...}` or null | declared by the producer |
| `next_change` | RFC 3339 time of the next pause or resume while connected, else null | reported live by the agent |

`GET /api/stats` counts serving boxes in `boxes_online` and adds
`boxes_paused`. The memory and GPU totals there count serving boxes. The
`box_online` and `box_offline` events on `/api/activity` follow the
connection rows above. A box host's `/_/status` gains `next_change` and the
same `status` values, and the MCP directory tools list a paused box as
`paused`.

The dashboard card, the profile page and the messenger say "Paused", with the
time the box is back in the reader's own zone when it gave one. The messenger
takes no message for a paused box. The heroes, the leaderboard and the map's list say "Paused" too, and the map draws the box dark.

## Compatibility

| Agent | Gateway | Result |
|---|---|---|
| older | newer | No schedule, no `avail`: serves as today |
| newer, no schedule | older or newer | Serves as today |
| newer, with schedule | older | The gateway ignores `avail` and the hello's state and keeps routing; the agent answers 503 while paused; online hours count paused time until the gateway updates |
| newer, with schedule | newer | This design |

## Tests

- `internal/schedule`: a table test for each form of the syntax, the run
  past midnight, a later rule replacing an earlier one, both daylight saving
  changes in a zone that has them, `24/7`, and each refusal. `Parse` gets a
  fuzz target.
- Agent, with the fake clock and fake gateway the agent tests use: the hello
  carries the state; a pause sends `avail paused`, answers a new call with
  503 and cancels a running call after the grace; a resume sends `avail
  serving`; a schedule change in `config.json` is picked up at the next
  check; a reconnect while paused stays paused; a video job's status and
  `/content` reads are answered while paused, and a `POST /v1/videos` gets
  503; `run --online "22:00-07:00"` writes the schedule to `config.json`,
  and the box is still paused at noon after the next poll; a
  `configure --online 24/7` that follows it makes the running box serve
  within one poll; a `run` without `--online` keeps the saved schedule.
- Gateway, with the hub's injected clock: a pause closes the connection row
  and a resume opens one; `hours_online` leaves out paused time; `acquire`
  returns `ErrPaused` and the proxy sets `Retry-After`; queued requests are
  turned away; the unified router, the video path, the box proxy and the
  messenger skip a paused box; a card from an older agent shows no
  schedule; an `avail` updates the stored schedule inside the hello limit;
  the eleventh `avail` in a minute closes the connection; each row of the
  feed table above; with a video job taken and then the box paused, its
  status and `/content` reads reach the agent on the box host and the
  unified host, and the `/content` ledger row holds the agent's status; a
  box that pauses at
  1 h and disconnects at 10 h shows `last_seen` at 10 h, and the feed gains
  no event at 10 h; a box that serves to its disconnect shows `last_seen` as
  today; a database from before the column reads `last_seen` from its
  connection rows.
- API: a card shows `status: "paused"`, `schedule` and `next_change`;
  `/api/stats` counts paused boxes apart.
- End to end: an integration case with a gateway and an agent on loopback
  and a one-minute window.

## Questions for reviewers

- Should the producer's own calls reach a paused box? This design refuses
  them, which keeps the agent's gate simple: the agent cannot tell an owner's
  call from a consumer's without a new marker on `req`.
- Is 2 minutes the right grace for calls in flight at the end of a window?
  It applies to calls that hold a stream or wait for one answer, such as
  chat, images, speech and transcription. Video jobs pass by the rule in
  Routing.

## Left to the builder

- The parser's exact error messages, within the rule above.
- How `zone` is found on each OS, within the rule above.
- Where the schedule check sits in the runner's loop.
- Whether the 2-minute grace is a constant or an `Env` field for tests (a
  field, so tests do not wait).
