# 0030. Run polls the engine's models and sends them in a later hello

## Status

Proposed

Amended 2026-12-26: on LM Studio a rescan also sends a context that changed
(ADR 0050, "What the agent reports").

Amended 2026-12-29: a model a rescan shares gets the thinking setting start-up
reads, on Ollama too (#338).

Amended 2026-12-30: on Ollama a rescan reads `/api/tags` in place of
`/v1/models`, and withdraws a model that turns out to be a cloud model
(ADR 0103).

## Context

`ct-agent run` reads the engine's models once, when it starts. It shares the
configured models the engine lists then. A model the engine stops serving
stays on the box's card, and the gateway keeps routing calls to it. A
configured model that starts serving later stays off the card until the run
restarts, and a restart drops every call in flight.

Engines change their models while they run. A model manager loads and
unloads models as its user asks; vLLM, llama-server and Ollama change what
they serve with no notice to anyone. Most engines have no way to tell another
program that their list changed, and `ct-agent` is gaining a Windows build,
where there is no SIGHUP for a supervising program to send. Issue
[#228](https://github.com/economyofwisdom/communitytokens.org/issues/228)
asks for the change to reach the box without a restart.

The gateway already takes a `hello` after a connection's first: it replaces
the box's card at most once every `CardEvery` (10 s) and drops one sooner
([`internal/gateway/hub.go`](../../internal/gateway/hub.go), `read` and
`setCard`). The proxy routes each new call on the latest card, and a
replaced card leaves calls in flight alone.

## Decision

- `ct-agent run` reads the engine's `/v1/models` again every
  `--rescan-every DURATION`, 30 s when the flag is left out. Polling is the
  one mechanism: it needs nothing from the engine or from a supervising
  program, and it works the same on Linux, macOS and Windows.
- `--rescan-every 0` turns polling off, and the run behaves as before this
  record. Any other Go duration of 0 or more is taken as given, with no floor
  or cap: the gateway's 10 s card spacing below already bounds what it gets.
  A negative value or a non-duration stops `run` with the reason.
- The default is 30 s because it is the shortest interval that costs
  nothing a producer would notice: one loopback read of a short list. A
  model that loads shows on the box within 30 s, which is small beside the
  time a model takes to load. A shorter interval buys little, since the
  gateway takes a new card at most every 10 s.
- The interval is a `run` flag only, as `--keep-alive` and `--slots` are;
  `configure` does not save it in `config.json`. It describes how this run
  watches its engine, not the box.
- A rescan shares the configured models the engine lists now. A model the
  configuration does not name stays unshared, as at start.
- When the set changed, and only then, the agent sends the new card in a
  later `hello` and logs what changed. It waits until 10 s have passed since
  the last card, so the gateway takes it. A rescan that changes nothing sends
  nothing and logs nothing, so a run that polls every 30 s keeps a quiet log.
- When the engine does not answer, the shared set stays as it was. The log
  says so once, and says once more when the engine answers again.
- The agent refuses a withdrawn model's calls itself with 400
  `model not shared: <name>`, the refusal it gives any unshared model.
- With no shared model left, the box stays online with no models and the
  log says so. The next rescan after a model loads shares it, with no
  reconnect.
- `run` starts even when the engine has none of the configured models
  loaded. It logs `<engine> at <address> has none of the shared models
  (<names>)` with the reason, goes online with no models, and the first
  rescan after a model loads shares it.
- `enroll` saves the box when the engine answers but serves no model yet,
  and prints a line that says so. Its card lists no models. The configured
  models are the names `--model` gives, which nothing can check yet, or
  none. The gateway takes a card with no models at redeem. `configure`
  does the same, and without `--model` keeps the configured models. `run`
  with no configured models goes online with none and says to name them
  with `configure --model`. An engine that does not answer at all still
  stops `enroll` and `configure`.
- `--model all` on `enroll` or `configure` is saved as a lasting choice:
  `"share_all": true` in `config.json`, a field absent before. `run` then
  shares every model the engine lists, at start and on each rescan, and
  withdraws those it stops listing. `models` still holds what the engine
  served when it was saved. Every other pick saves no such choice and clears
  one saved before: names given with `--model a,b`, an answer at the "Share
  which model?" prompt, and model 1 taken with no terminal to ask. A
  `configure` that makes no pick keeps it: one with no `--model` while the
  engine serves no model.

## Consequences

- The protocol and the gateway stay as they are. A gateway that ignores a
  later `hello` keeps the old card, and the agent still refuses withdrawn
  models, so no call for them reaches the engine.
- Every run that keeps the default reads `/v1/models` on loopback every
  30 s. An owner who does not want it passes `--rescan-every 0`.
- A change shows on the box up to one interval late; a call in that window
  for a model just unloaded gets the engine's own error.
- A model that returns after start, or starts serving after it, gets the
  thinking setting start-up reads, and on Ollama the native chat with
  thinking off when it thinks (#338). A rescan that shares such a model asks
  Ollama whether it serves that chat, and once more after 1 s when it gets no
  answer.
- The agent repeats the gateway's 10 s spacing as a constant. A change to
  `CardEvery` needs the same change in the agent.
- A box can enrol before its engine has a model loaded. A name `--model`
  gives then is unchecked: a typo stays unshared until the engine lists it.
- An agent that predates `share_all` ignores it and shares the saved
  `models`, as `--model all` behaved before, so an old agent reading a new
  `config.json` loses nothing it had.

## Alternatives

- SIGHUP to `ct-agent run` for an instant rescan, sent by a program that
  loads and unloads the engine's models. It reacts at once and costs nothing
  between changes, but only a supervising program that knows to send it
  benefits, most engines never would, and Windows has no SIGHUP. It can be
  added later beside polling as a second trigger for the same rescan.
- Polling off by default. A producer would have to know about the flag
  before a model they load reaches the box, which is the problem the issue
  reports.
- Save the interval with `configure`. Other run-time choices
  (`--keep-alive`, `--slots`) are run flags only.
- A new `models` frame. The later `hello` already carries the card, and the
  gateway already applies it.
- Expand `--model all` to names at save time only. A box saved while its
  engine served nothing would then share nothing, and a model loaded later
  would never be shared.
- Reconnect with the new list. It drops every call in flight.
- A line on standard input. It needs a pipe kept open by a supervising
  program, and it shares SIGHUP's need for one.
