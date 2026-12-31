# 0103. A box shares only models that run on its computer

## Status

Proposed

## Context

The site tells people that a member's own computer answers their question. Ollama can list cloud models beside the local
ones and passes the calls for them on to a server of its own. `ct-agent` read that list and did not look at the mark, so
an owner who once tried a cloud model could share it without noticing
([issue #526](https://github.com/economyofwisdom/communitytokens.org/issues/526)). Sev said yes to the issue on
30 December 2026.

What Ollama does, read on 30 December 2026:

- `GET /api/tags` gives a remote model `remote_model`, "Name of the upstream model, if the model is remote", and
  `remote_host`, "URL of the upstream Ollama host, if the model is remote" ([docs](https://docs.ollama.com/api/tags)). Both
  are left out for a local model (`api/types.go`). They came with 0.12.0, the first release with cloud models.
- A model that somebody makes from a cloud model carries the mark under its own name (`server/create.go`), so a name
  such as `helper:latest` can stand for a cloud model.
- `GET /v1/models` lists the same models with no mark (`openai/openai.go`, `ToListCompletion`).
- From 0.18.0 on, Ollama passes on every call whose model has the tag `cloud` or a tag that ends in `-cloud`, whether its
  list has the model or not (`internal/modelref/modelref.go`, `parseSourceSuffix`; 0.17.7 has no such file).
- `OLLAMA_NO_CLOUD=1`, or `"disable_ollama_cloud": true` in `~/.ollama/server.json`, switches the cloud features off
  ([docs](https://docs.ollama.com/faq)).

The source was read at release 0.40.26 and on the main branch of that day.

## Decision

- **A model that Ollama passes on stays off the box.** That is one with `remote_host` or `remote_model`, and on Ollama
  0.18.0 or later one whose tag is `cloud` or ends in `-cloud`. The rule is `OllamaModel.Remote` in
  `internal/engine/engine.go`. It holds for `enroll`, `configure`, `run`, each rescan and `--model all`.
- **The local models are shared as before.** An Ollama before 0.12.0 sends no mark, and every model in its list is shared.
- **The owner reads it once, in one line,** with the names and the reason: in `enroll` and `configure`, at the start of
  `run`, and at a rescan that finds a further one. `ct-agent status` has the line too, and takes those names out of
  "Shared models".
- **A name given with `--model` is refused** with the reason and the local models to choose from, code
  `model_unavailable`. The saved configuration stays as it was.
- **A saved configuration that names a cloud model stays as it is.** `run` leaves the model out and shares the others. The
  model is shared once its name stands for a local model.
- **A rescan catches a model that turns remote under its name,** within `--rescan-every`, 30 s when the flag is left out.
  On Ollama a rescan reads `/api/tags` in place of `/v1/models`: one read, as before, and the one with the mark. The
  agent refuses the model's calls as soon as it has read the list, before it reads the details of any other model.
- **A withdrawn model gets no keep-alive call.** Ollama would pass that call on too.
- **An Ollama that fails to give its list is asked once more, and then the command ends with the reason.** That is a
  server that answers `/api/version` and whose `/api/tags` gives no answer, half of one, none within 2 s, or a status of
  500 or more. Its `/v1/models` has no mark, so the agent does not fall back on it. A server that has no `/api/tags`,
  or answers it with something else, is another engine, and its models are shared as before.

## Consequences

- For up to one interval after an owner puts a cloud model under the name of a shared one, a call for it can leave the
  computer. The interval counts from the last rescan or from the start of the connection, whichever came later. With
  `--rescan-every 0` the window lasts until `run` starts again. A rescan that gets no answer keeps the shared set, as
  ADR 0030 says. Calls that Ollama already has carry on.
- On Ollama 0.18.0 or later, an owner's own local model with a tag such as `mine:my-cloud` is left out. Ollama itself
  sends calls for that name away. A copy under another tag is shared.
- The gateway cannot tell. A card holds a model's name and no mark, so a box with a `ct-agent` older than 0.1.38 goes on
  sharing a cloud model until its owner updates.
- `run` reads Ollama's version once, at its start. When Ollama moves from a release before 0.18.0 to a later one while
  `run` goes on, a tag alone counts from the next start of `run`. The mark counts at every rescan.
- A proxy in front of Ollama that drops the two fields hides the mark; the tag still counts when it passes the version
  on. A proxy with no `/api/version`, or with no `/api/tags`, is another engine to the agent, and its models have no mark.
- Other engines may pass calls on with no mark. The page on security and privacy says so.
- A box that serves a hosted model on purpose, with a label that callers can see, is the subject of
  [#218](https://github.com/economyofwisdom/communitytokens.org/issues/218) and stays open.

## Options turned down

- **A check before each call.** It costs a read of Ollama's list or of the model's details for every question, to close
  a window of 30 s that opens only when an owner replaces a shared model by a cloud one under the same name.
- **Going online with no models while Ollama cannot give its list.** The owner would see a box that is online and shares
  nothing. A `run` that cannot reach its engine at the start ends with the reason today, and this is the same case.
- **The mark alone.** Ollama 0.18.0 and later sends a call away by its tag, so a model of that name with no mark would
  still leave the computer.
- **The name alone.** A cloud model can have any name.
- **Refusing to start when the configuration names a cloud model.** The owner's local models would go offline with it.
- **Taking the name out of `config.json`.** The owner wrote it there, and `run` changes no configuration.
