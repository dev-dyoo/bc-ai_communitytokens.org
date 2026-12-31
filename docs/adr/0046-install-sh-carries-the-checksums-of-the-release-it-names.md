# 0046. install.sh carries the version, commit and agent checksums of the release it names

## Status

Proposed

## Context

Issue #263 reads hazard 15 in `docs/architecture/6-security-privacy-and-limits.md`:
`install.sh` downloads `SHA256SUMS` and the agent from the same server. The gateway serves
`install.sh`, `SHA256SUMS` and the agents from one download folder (`deploy/remote.sh`,
`internal/gateway/api.go`), so an agent and its `SHA256SUMS` line changed together there install
and run. The script names no version and prints none.

The gates design (`docs/design/2026-12-10-gates-design.json`, "Laptop reproduces and SSH-signs
each release; install.sh verifies") planned an SSH-signed `SHA256SUMS` with
`deploy/sign-release.sh` and `deploy/allowed_signers`. Neither exists. ADR 0037 publishes tagged
releases with build provenance from `actions/attest-build-provenance` and leaves `install.sh` as
it was.

The options weighed in #263 were: fetch from the GitHub release; stamp the release into
`install.sh`; check GitHub's artifact attestations with `gh attestation verify`; an SSH signature;
minisign or cosign; and the version alone. The proposal comment on #263 holds the table.

On the one-command path the same host serves `install.sh`, the agents and the page that shows the
command. A host that can change the download folder can serve an `install.sh` that checks
nothing, so no check inside the script defends that path against the host itself. A producer
defends against the host by checking `install.sh` against a release before running it.

## Decision

- `deploy/install.sh` holds four blank fields: `release_version`, `release_commit`, `release_url`
  and `release_sums`. `scripts/stamp-install.sh DIR VERSION COMMIT [URL]` prints it with the
  version, the commit, the URL and the SHA-256 of each `ct-agent-{darwin,linux}-{arm64,amd64}` in
  DIR filled in. It refuses a version, commit or URL of another form, and a folder missing an
  agent.
- `scripts/build.sh` ships that output as `install.sh`, before it writes `SHA256SUMS`, so
  `SHA256SUMS` and the release's provenance cover the stamped script. `CT_RELEASE_URL`, when set,
  must be `https://github.com/OWNER/REPO/releases/download/vVERSION` for the version built.
- `.github/workflows/release.yml` sets `CT_RELEASE_URL` to the tag's download URL. A build that
  `deploy/deploy.sh` ships from main leaves it empty.
- `install.sh` refuses to run with the fields blank. It looks up the agent's checksum in
  `release_sums`, downloads the agent from `release_url`, or from `CT_SERVER/dl/` when that is
  empty, and refuses a download whose SHA-256 differs. It fetches no `SHA256SUMS`. It prints the
  version and commit before the download and once installed, and writes the carried checksums to
  `~/.communitytokens/bin/SHA256SUMS`.
- `install.sh --update` (ADR 0042) makes the same check before it runs the new agent's `version`
  or replaces the installed one. ADR 0042 has it read `/dl/SHA256SUMS`; this decision replaces
  that step. `ct-agent update` stays as ADR 0042 leaves it.
- `deploy/deploy.sh` stamps `deploy/install.sh` again from `dist/`'s agents, this commit and the
  agent version, and refuses a `dist/install.sh` that differs.
- The README and `docs/windows.md` give a second path: download `install.sh` (or the Windows
  agent) and `SHA256SUMS` from a release, check one against the other, read the script, run it.
  `gh attestation verify` (gh 2.49.0 or later) adds the provenance check for whoever has gh.

## Consequences

- An agent and `SHA256SUMS` changed together on the host are refused, as long as `install.sh` is
  the one the build stamped.
- `ct-agent update` reads `/dl/SHA256SUMS` and the agent from the same server, so an agent and
  `SHA256SUMS` changed together there still pass its check. A producer who wants the check above
  updates with `install.sh --update`.
- A release's `install.sh` downloads from GitHub, so it works after `/dl/` moves to a newer
  build. Its checksums decide, wherever the bytes come from.
- `/dl/` stays unversioned. `/dl/SHA256SUMS` stays for `ct-agent update`, the Windows steps and
  operators.
- Producers need no new tool and the project holds no new key.
- Without immutable releases, anyone with `contents: write` can replace a release asset after
  publishing. Turning them on is a repository setting for Sev (`docs/repo-settings.md`).
- The one-command path still trusts the host that serves `install.sh`. The enrollment panel shows
  one command for each system (ADR 0002); a link to the second path there waits for Sev's decision.
- A signature, as the gates design plans, can come later and covers the same `SHA256SUMS`.
  `ct-agent update`, the second path and programs that install ct-agent can check it;
  `install.sh` needs no change.
- ADR 0037's "deploy.sh and install.sh behave as before" no longer holds for `install.sh`.

## Options turned down

- Fetch `SHA256SUMS` from the GitHub release inside `install.sh`: a build `deploy.sh` ships from
  main has no release to fetch from.
- `gh attestation verify` inside `install.sh`: most producers have no gh, and Ubuntu 24.04's
  packaged gh 2.45.0 has no `attestation` command.
- minisign or cosign: macOS, Linux and Windows ship neither, so each producer installs one first.
- An SSH signature now: it needs a key Sev holds and a signing step per release, and
  `ssh-keygen -Y verify` is missing on minimal Linux installs and optional on Windows. It stays
  open as a later layer.
- The version alone: it says nothing about the bytes.
