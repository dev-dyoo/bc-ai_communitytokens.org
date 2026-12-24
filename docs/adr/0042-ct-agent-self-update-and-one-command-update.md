# 0042. Self-update in ct-agent and one-command update in install.sh

## Status

Proposed

## Context

Producers run `ct-agent` on multiple macOS, Linux and Windows computers. Until this change, updating a box required downloading a new binary by hand, checking `SHA256SUMS`, replacing `~/.communitytokens/bin/ct-agent`, stopping the running process and starting it again. `deploy/install.sh` accepted only an enrollment code and re-ran `ct-agent enroll`, while Windows locks a running `.exe` against in-place overwrite.

Established Go agents such as Tailscale (`tailscale update` / `tailscale.com/clientupdate`), Cloudflare (`cloudflared update`) and Fly.io (`flyctl version update`) rely on the same small pattern built on the standard library: compare the installed binary's checksum with the published manifest, download into a temporary file in the target binary's directory, verify the checksum and run a quick version check before touching the live executable, swap atomically (using a `.old` rename on Windows), and restart any active user service after a graceful drain.

## Decision

- Add `ct-agent update [--server URL] [--check] [--no-restart] [--json] [--config PATH]` in `internal/agent/update.go` and `cmd/ct-agent/main.go`.
  - The server comes from `--server`, then the `server` field in `config.json`, then `https://communitytokens.org`. Plain HTTP is refused except for loopback test addresses (`checkServer`).
  - The updater compares the SHA-256 of the running executable (following symlinks) against `/dl/SHA256SUMS` for `ct-agent-<os>-<arch>` (with `.exe` on Windows and `darwin-arm64` when macOS reports `sysctl.proc_translated = 1` under Rosetta). When the hashes match, it downloads zero bytes and reports up to date.
  - `--check` reports whether an update is available without downloading or modifying the binary.
  - Downloads stream into a temporary file in the same directory as the target executable (capped at 128 MiB) while computing SHA-256. A mismatch deletes the temporary file and leaves the installed binary intact.
  - Before replacing the installed executable, the updater sets mode `0755` on Unix and verifies the executable format header for the target OS (Mach-O on macOS, ELF on Linux, PE/MZ on Windows). A truncated, HTML or wrong-OS download is deleted and refused without spawning any subprocess inside `internal/agent`, keeping the repository's `os/exec` restriction (`only internal/hw runs commands`) intact.
  - Replacement uses atomic `os.Rename` on Unix. On Windows, the updater moves the locked binary to `<exe>.old`, moves the verified binary into place, rolls back if the second rename fails, and cleans up stale `.old` files on later updates.
  - Unless `--no-restart` or `--check` is set, the updater drains and stops a running standalone `ct-agent run` via `SIGTERM` (ADR 0038). A user service (`launchd` on macOS or `systemd --user` on Linux) that was running is started again on the new binary (#368, since `0.1.24`): the updater sends its process one stop signal, waits up to 10 minutes 30 seconds for the calls in progress, since the gateway ends each call within 10 minutes, and then starts the service. One that its producer had stopped stays stopped, and the updater prints the command that starts it. When the service manager cannot be asked, as in a shell without the user's session, the updater leaves the running agent alone, since nothing would bring it back. Then, and when a restart fails, it says why and prints the command (`launchctl kickstart -k` or `systemctl --user restart`). `internal/hw/service.go` runs these commands, since `internal/hw` is the one package that may run any. Up to `0.1.23` the updater only printed the command, so a box stayed offline until its producer ran it.
  - Under `--json`, `ct-agent update` emits a single `event.Updated` JSON line (ADR 0038) so desktop supervisors and tray apps can trigger one-click updates.
- Extend `deploy/install.sh` with `--update` (`curl -fsSL https://communitytokens.org/install.sh | sh -s -- --update`).
  - Existing boxes running `0.1.13` or earlier lack `ct-agent update`. Running `install.sh --update` downloads, verifies `SHA256SUMS`, smoke-tests `ct-agent version`, swaps `~/.communitytokens/bin/ct-agent`, skips `enroll`, restarts an active launchd/systemd user service or stops a standalone running agent, and prints the new version.
  - Bare `install.sh` with missing or invalid codes continues to fail as before.
- Add a one-click Copy panel for updating an existing box inside `#share-your-computer` in `web/index.html`.
- Bump `agent.Version` to `0.1.14`.

## Consequences

- Box providers update any existing macOS or Linux box with one pasted command (`curl -fsSL https://communitytokens.org/install.sh | sh -s -- --update`), and update macOS, Linux or Windows boxes directly thereafter with `ct-agent update`.
- Updates stay explicitly initiated by the box provider or an opt-in supervisor: the agent executes zero remote binaries silently in the background.
- The updater relies only on the Go standard library and the existing `/dl/SHA256SUMS` layout, composing directly with #263 / PR #341 (stamped/verified releases) and #342 (GitHub releases) once release signing or attestations land.

## Options turned down

- **Third-party self-update libraries.** Pulling an external dependency adds supply-chain surface to a security-sensitive binary when the standard library covers TLS, SHA-256, same-directory temporary files and atomic rename in roughly 300 lines.
- **Silent background auto-updates on by default.** Updating a producer's local executable without explicit consent violates producer sovereignty; opt-in scheduled updates can be considered separately once signed releases ship.
- **Serving updates over the agent WebSocket.** Pushing binaries over the gateway tunnel would turn a gateway compromise into immediate remote code execution on every connected box.

