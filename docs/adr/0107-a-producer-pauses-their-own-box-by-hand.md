# 0107. A producer pauses their own box by hand, and the pause is a saved setting

## Status

Proposed. It carries out the last part of issue #260. It adds a reason to the
pause of ADR 0026, and shortens the time between two looks at the
configuration there from 30 seconds to 2. It amends ADR 0002: the agent can
run as a user service, which PR #318 built, and it can pause.

## Context

A producer who wants the computer back for an hour has `ct-agent stop` and
Ctrl-C. Both take the box offline, and a caller cannot tell that from a
crash. Issue #260 asks for `pause` and `resume`: keep the connection, take no
new work, let the calls in flight finish and show as paused.

ADR 0026 built most of it for the weekly hours. The agent sends `avail` with
`paused` and a reason, the gateway pauses the box for any reason, and the
card and the pages show it. What was open is how a command reaches a running
agent, which listens on no port (ADR 0002).

## Decision

- `ct-agent pause` sets `paused` in `config.json`, and `ct-agent resume`
  clears it. Each changes that field alone, under the lock that every command
  takes to save (`updateConfig`). A running agent reads the file
  again every 2 seconds, so both count within 2 seconds. The hours and the
  computer's time zone are read at the same look.
- The pause holds until `resume`. A restart, an update, a reboot and a new
  enrollment keep it. An agent that starts paused says so in its first hello
  and in its start lines.
- A pause by hand outranks the hours. Hours that begin leave the box paused.
  After `resume` the hours decide again, and `resume` prints what they say.
- The reason on `avail` is `producer`, with no time of return. The hours stay
  on the card. A call that the agent still refuses carries `Retry-After: 30`,
  as in a drain. Without it, the gateway counts the refusal as a failure of
  the box. `resume` ends the box's rest in the pool at once.
- Calls in flight have no limit of their own: the gateway's call limits end
  one that runs long (ADR 0038). When the hours end during the pause, their 2
  minutes apply. Once the last call has ended, Ollama unloads what the agent
  had it keep, as at the end of the hours.
- A paused box refuses its owner's calls too, as it does outside its hours.
- `ct-agent status` says that the box is paused by hand, and names `resume`.

## Consequences

- The commands work the same on macOS, Linux and Windows, with an agent in a
  terminal, under a service or under a supervisor.
- The gateway needs no change. One from before this record pauses the box, as
  it does for any reason it does not know.
- An agent from before 0.1.41 that is still running ignores the pause.
  `pause` says to restart one.
- A `ct-agent configure` from before 0.1.41 drops `paused` when it saves, so
  going back a version can end a pause.
- `ct-agent enroll` and `ct-agent configure` can wait minutes for a person.
  Each reads the file again under the lock and saves its own fields alone, so
  a pause made meanwhile holds.
- The gateway ends a connection that sends more than 10 `avail` frames in a
  minute. The agent sends 8 changes a minute at most. One over that waits up
  to a minute, and then the latest state goes out.
- A pause closes the box's connection row, so paused time adds nothing to
  online hours (ADR 0026).
- The agent reads one small file 30 times a minute.

## Options turned down

- **A signal**, as `stop` sends. Windows has none to send to another process,
  and a restart would forget the pause.
- **A socket or a port on this computer.** The agent listens on nothing today,
  and each system would need its own guard on who may connect.
- **A file of its own beside the configuration.** Leave and uninstall would
  have one more file to delete, and a run one more to read.
- **The 2 minutes of ADR 0026 for calls in flight.** The hours end at a time
  the producer chose ahead. A pause comes at any moment, and #260 asks that
  the calls finish. `ct-agent stop` and Ctrl-C are there for a producer who
  needs the computer sooner.
- **A pause with an end, such as `pause --for 20m`.** #298 asks for one, and
  it stays with that issue. The weekly hours cover regular breaks. The frame
  has a field for the time, so it can follow.
