# 0026. A producer's schedule pauses work and keeps the connection

## Status

Proposed. Amended 2026-12-24 (#229): one message carries the state with a reason, a drain uses
it too, and the pages show a paused box. Amended 2026-12-30: the pages of
ADR 0094 show it on the shelf of heroes, the leaderboard and the map's list
too. Amended 2026-12-30 (#229), with the schedule built: where the schedule
travels, what a pause unloads, and how far ahead a change is looked for.
Amended by ADR 0107 (#260): a producer can pause the box by hand too, and a
running agent reads `config.json` every 2 seconds.

## Context

Producers want to share a computer during off-hours only. Today a box serves
while `ct-agent run` runs, so hours mean starting and stopping the agent.
The design `docs/design/2026-12-17-agent-schedule-design.md` adds a weekly
schedule to ct-agent.

The schedule belongs in the agent and its connection, instead of in a cron
job or another OS scheduler that starts and stops ct-agent. One schedule
string then works the same on macOS, Linux and Windows. And because the
agent and the gateway both hold the schedule and exchange it, a later change
can let a producer set their hours from a web page: the gateway sends the new
schedule down the same connection. Hours kept by an OS scheduler sit in a
file only the computer can read.

Three facts in the code shape the choice. Online hours, the leaderboard and
the `box_online` and `box_offline` events all come from the `connections`
rows (`store.ConnectionStats`). A later hello is dropped within `CardEvery`
of the last card (`Hub.setCard`). The gateway ignores frame types it does
not know (`Hub.read`).

## Decision

- ct-agent takes `--online SCHEDULE` in a subset of the OpenStreetMap
  `opening_hours` syntax, such as `Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00`,
  on the computer's local clock. `config.json` keeps it, and a running agent
  reads it again every 2 seconds. `enroll`, `configure` and `run` each
  write the flag to the file, so the latest write wins. `run` writes it
  before it takes the run lock, so a second `run --online` still changes the
  hours of the first. `configure --online` with no other setting saves the
  hours alone. Enrolling again without the flag keeps them.
- The agent reads the computer's time zone again at each look too, so the
  hours follow a laptop to another zone.
- The schedule travels in one place, `avail`, as `spec` and `zone`. The
  gateway parses it, keeps the normalized form on the card it stores, and
  drops one that does not read. It drops one whose zone is neither a name
  in the time zone database nor an offset such as `-07:00` too, since the
  card is public (#553). The pause applies all the same.
- A change is looked for 15 days ahead. Daylight saving can skip the one gap
  in a week, and the next change is then almost 14 days away.
- When the hours end and the last call has ended, the agent asks Ollama to
  unload the models it had Ollama keep, and leaves those another program
  loaded. A drain unloads none.
- Outside the schedule the agent keeps its websocket and takes no work. It
  reports its state in one field, `avail`, on the first hello of a connection
  and on a new `avail` frame: `serving` or `paused`, the reason for a pause,
  and the time of the next change when it knows one. The agent is the
  authority for its state; the gateway mirrors it. A first hello without the
  field means serving, as from every older agent, and a later hello leaves
  the state alone. An unknown reason still pauses the box, and an unknown
  state changes nothing.
- A drain (ADR 0038) is a pause with the reason `drain` and no time. The
  agent says so before its first refusal, and each call it refuses carries
  `Retry-After: 30`.
- At the end of a window, calls in flight get 2 minutes, then the agent
  cancels them. The `error` frame that ends such a call names the reason, so
  the gateway counts no failure against the box.
- The gateway routes no new work to a paused box and answers 503 with
  `Retry-After`. The gate sits in `Hub.acquire`, which every call passes
  through; the checks before it keep reading `Online` (connected). Reads of a video job the box already took (its status and
  `/content`) pass, since an async job outlives the grace. A pause closes
  the box's connection row and a resume opens a new one, so online hours
  count serving time only. The box keeps the time its connection last ended
  in its own column, and an offline card's `last_seen` is the later of that
  and its last closed row, so it stays right after a paused disconnect.
- A pause leaves no mark in the pool: a refusal, or a call the agent ends for
  the pause, counts as no failure, and a resume ends the box's rests. A box
  resumes with an `avail` frame or with a new connection that serves.
- A pool call hears of a pause only when every box that fits it is paused. The
  503 then gives the first time one of them is back, when one is known.
- The card in the public API carries the schedule (declared), the status
  `paused` and the next change. The pages do not draw the hours yet. The
  dashboard, the profile page and the messenger say that the box is paused,
  and when it is back in the reader's own time zone. The shelf of heroes, the
  leaderboard and the map's list and summary say that it is paused. The map
  draws it dark, as it draws a box that is offline. Where tabs show the boxes
  online or offline, a paused box is under All alone.
- The parser lives in `internal/schedule`, apart from the agent, so ct-exec
  (ADR 0017) can use it.

## Consequences

- A connection row now means a serving period. A box that pauses each night
  has one row per window.
- A paused box holds an open websocket on the gateway, as an online box does.
- ADR 0038 says that the relay protocol has no frame for a draining box. It has
  one now, and the pool passes a draining box by from its first moment. A
  drain closes the connection row when it begins.
- ADR 0054 says that a ct-agent that is shutting down answers 503 without
  `Retry-After`, which counts as a failure. The answer carries one now, so it
  counts as none.
- Uptime Hero counts the time a box serves, so a box with nightly hours
  cannot earn it.
- With an older gateway a paused box answers 503 itself, and its online
  hours include paused time until the gateway updates.
- A schedule change takes up to 2 seconds to apply.
- Anyone can read a box's hours and time zone in the public API, so they
  show when its producer shares the computer, and the zone's name tells the
  region even when the producer declared no place.
- A `ct-agent configure` from before this change drops the `online` field
  when it saves, so going back a version opens the box all day.
- A gateway that crashes while a box is paused leaves the box's `last_seen`
  at the pause.
- Windows tells the agent its offset from UTC and no zone name. There, and
  where `/etc/localtime` is a copied file, a zone change takes a restart of
  the agent.
- Sharing only while the computer is idle was weighed as the next step and is
  dropped.
- The gateway holds every box's schedule, so setting it from the site later
  needs one new frame from gateway to agent, and this decision stands as
  written.
- The schedule is limited to weekly windows. Holidays and dated exceptions
  need a new record.

## Options turned down

- **The agent disconnects outside the schedule.** The gateway cannot tell a
  scheduled break from a crash or say when the box returns, and a schedule
  change reaches it only at the next connect.
- **The gateway evaluates the schedule.** It would need each producer's time
  zone and daylight saving rules, and a schedule edited on the computer
  would have to travel there anyway.
- **An OS scheduler starts and stops ct-agent** (cron, launchd, systemd
  timers, Task Scheduler). Each OS needs its own setup, calls in flight end
  at once, the gateway sees only crashes, and the hours stay in a file that
  a web page can never read or set.
- **Cron syntax.** Cron names moments; a schedule names windows, and a cron
  pair per window is harder to read and to check. A moment is also easy to
  miss: an agent that starts, wakes or reconnects after 18:00 never sees an
  18:00 start fire. A window is checked against the clock each time, so the
  agent serves at once inside it, and the nights the clock skips or repeats
  an hour cannot skip or repeat a change.
- **The state in later hellos only.** `Hub.setCard` drops a hello within
  10 seconds of the last card, so a pause could be lost.
