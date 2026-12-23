# 0044. Gateway-to-node update notices and version compatibility

Date: 2026-12-22
Status: Accepted

## Context

Compute providers and downstream supervisors (such as Pumas) run `ct-agent` across many machines while the network iterates rapidly through `0.x` releases. Feedback from providers highlighted two requirements:

1. Distinguish a stable core connection interface (WebSocket handshake, request relay, `--events json` lifecycle stream, supervisor flags) from optional additive metadata so older agents continue connecting whenever changes are additive.
2. When an agent is outdated or falls below a required minimum version, the gateway must still be able to tell that node why it cannot serve and how to update so the operator does not mistake an unsupported version for a broken node.

## Decision

1. **Additive `notice` protocol frame (`internal/proto/frame.go`):**
   - `proto.Frame` adds an optional `Notice` payload (`level`, `code`, `current_version`, `min_version`, `latest_version`, `message`, `update_command`, `docs_url`) carried on `welcome` (advisory) or on a dedicated `notice` frame (live broadcast or required-update refusal).
   - Additive fields on `proto.Frame`, `proto.Card` and `proto.Hardware` keep `omitempty` so older agents stay compatible whenever no minimum version is enforced.
2. **Gateway version policy and legacy-safe refusal (`internal/gateway/notice.go`, `internal/gateway/hub.go`):**
   - `Hub` supports `MinAgentVersion` (default empty, accepting all versions), `LatestAgentVersion` (defaulting to the gateway's stamped build version), `UpdateReason` and `UpdateURL`, exposed on `ct-gateway serve` via `--min-agent-version`, `--latest-agent-version` and `--update-reason`.
   - When a connecting agent is below `MinAgentVersion`:
     - Agents on `0.1.16` or later receive a structured `notice` frame (`level: "required"`, `code: "unsupported_version"`) followed by a `StatusPolicyViolation` close.
     - Legacy agents (`< 0.1.16`, which expect `welcome` as the first frame and would discard a `notice` payload) receive an immediate `StatusPolicyViolation` close whose reason fits RFC 6455's 123-byte limit and states the current version, minimum version, optional reason and update command. Legacy `ct-agent` prints that exact close reason in its terminal log and `--events json` `disconnected` event.
   - When a connecting agent is supported but older than `LatestAgentVersion`, `welcome` attaches an advisory `Notice` (`level: "advisory"`, `code: "update_available"`). Legacy agents ignore the unknown JSON field and serve normally.
   - `Hub.NotifyBox` and `Hub.NotifyAll` allow live gateway notices to connected boxes, closing connected legacy boxes with the concise close reason when `level` is `required`.
3. **Agent and supervisor handling (`internal/agent/agent.go`, `internal/agent/event/event.go`):**
   - `ct-agent` `0.1.16` emits `update_notice` events (`--events json`) and clear human messages for advisory, live and required notices.
   - A required notice (or HTTP `426 Upgrade Required` on dial) stops `ct-agent run` with error code `unsupported_version` instead of looping endlessly on reconnect, giving supervisors a deterministic trigger to prompt or run `ct-agent update --json`.

## Consequences

- Even already-deployed older agents (`0.1.0` through `0.1.15`) explain to their operator why a future minimum-version cutoff refused them and how to update.
- Modern agents (`0.1.16+`) and supervisors receive structured advisory and required update notices with zero polling overhead.
- Gateway operators keep full backward compatibility by leaving `--min-agent-version` unset during additive releases, and can enforce clean cutoffs with an explicit reason when a breaking protocol change is required.
