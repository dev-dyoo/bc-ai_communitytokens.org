# 0006. One gate script defines every check, and on the Free plan the release is the gate

## Status

Proposed. Amended 2026-12-31 on Sev's word: the nightly's soak runs in five
parts, its budget is 600 seconds, and the settings check moved from the
nightly to an owner's laptop (#308).

## Context

Sev, 2026-12-10, quoted in `docs/superpowers/plans/2026-12-10-gates.md`: "set
up all the gates, all the practices on communitytokens.org, and the tests
... world-class, not taking any shortcuts, except the reviewer rules ... I'm
the only one developing."

- Sev works with Claude Code agents, which act with his GitHub token, so
  GitHub cannot tell an agent's push from his (gates design, the gate "Claude
  Code guard on Bash commands").
- The repo, `economyofwisdom/communitytokens.org`, is private, in an
  organization on GitHub's Free plan. There, branch protection and rulesets
  answer 403, and Actions has 2,000 minutes a month; Actions permissions,
  immutable releases and Dependabot alerts work (gates critique, item 1).
- Sev's rule for every repo: `./check.sh` typechecks, lints and runs the fast
  tests in under 60 seconds and exits non-zero on any failure.

The gates design (`docs/design/2026-12-10-gates-design.json`) and its
critique, which wins where they differ, set the details. The plan's ledger
(`.superpowers/sdd/2026-12-10-gates/progress.md` in the ct-gates worktree)
holds the rulings made while building them.

## Decision

- `check.sh` defines every gate, and the git hooks, CI and `test.sh` call its
  stages by name. With no argument it installs the pinned tools one at a time,
  then runs the default stages in parallel: fmt, hygiene, lint, types, test,
  secrets and vulns. The `budget` stage times a warm run and fails above 60
  seconds, and the nightly workflow's `budget` job runs it every night with
  600 seconds on GitHub's slower runner. That figure was 120 until the
  gateway's tests grew from 280 on 18 December 2026 to 818 on the 31st. The
  stage stays out of `ci-status`: a timing on a shared runner, slower than
  the laptop the budget is set for, would refuse a commit for good.
- Every tool is pinned by version and SHA-256 in `scripts/tools.lock`
  (golangci-lint 2.15.0, gitleaks 8.30.1, shellcheck 0.11.0, actionlint
  1.7.12) or in the tools module (govulncheck v1.11.0), and `go.mod`'s
  toolchain line pins go1.27.5. A new version waits until it is 14 days old
  unless it fixes a security issue; Dependabot proposes updates weekly under
  the same cooldown.
- Lint runs the pre-demo set of bug-finding linters in `.golangci.yml` for
  GOOS=darwin and GOOS=linux, on the root module and the tools module, and
  fails on any finding. Gates Task G7 fixed the findings older than the gate
  on 11 December 2026 and removed their baseline.
  The switch to `default: all` is one pull request in the post-demo plan.
- Tests run with `-race` and `-shuffle=on`. On macOS they run inside
  `sandbox-exec`, which refuses Ollama's port 11434, LM Studio's port 1234 and
  every address off the machine. Total coverage stays at or above
  `scripts/coverage-floor`, and lowering the floor needs an ADR.
- Git hooks live in `.githooks/`; `./check.sh setup` points
  `core.hooksPath` at them, and on the laptop the hygiene stage fails when it
  points elsewhere. pre-commit runs the `precommit` stage, commit-msg runs
  the `commit-msg` stage, and pre-push refuses `refs/heads/main` and, when
  the push sends commits, runs the default stages.
- Claude Code hooks live in `.claude/settings.json`: the command guard on
  every Bash call (ADR 0007), and a Stop and SubagentStop hook that runs
  `./check.sh default` when the tree has changes and blocks the stop when it
  fails.
- CI (`.github/workflows/ci.yml`) runs on a push to any branch and by hand,
  one job per group of stages, plus `selftest` when a gate file changed since
  the merge-base with `origin/main` (on main, on every push), and
  `ci-status`, which passes only when every gate job succeeded, counting a
  skipped `selftest` as success only when no gate file changed. A pull
  request shows the checks of its head commit. The nightly workflow runs
  soak, fuzz, vulns-binary, secrets-history, selftest, budget and a read-only
  smoke of the live site, and opens or updates an issue when smoke fails. The
  soak's 20 rounds run in five parallel jobs of 4. An owner compares the
  repository's settings on a laptop each week, since a workflow's token can
  read none of them (`docs/repo-settings.md`).
- Reviewer rules stay off: the repo has no required reviewers, CODEOWNERS or
  approval rules.
- While the organization is on the Free plan, the release is the gate:
  `deploy/deploy.sh` requires at least one `ci-status` check run on the
  deployed SHA and every `ci-status` run on it successful, read with a
  read-only `gh api` call (gates Task G7), and the commit on `origin/main`.
  Until the `deploy.sh` on `origin/main` holds the release gate's line,
  `readonly RELEASE_GATE=origin-main`, a commit on `origin/build/demo`
  deploys too: requiring `origin/main` before build/demo merges would block
  every deploy before the demo. The rule tightens on its own when the pull
  request that carries the line merges to main, and a commit on any other
  branch never deploys (final review ruling, 11 December 2026). `deploy.sh`
  reads origin's branches with `git ls-remote` after a pruning fetch, and
  also refuses a dirty tree and 16 December without `--demo-day-override`.
- The repository settings the Free plan allows are planned in gates Task G6:
  squash merges only, with the pull request's title and body (on 11 December
  2026 Sev also allowed merge commits, after merging pull request #33 with
  one so every commit landed on main; rebase merges stay off); delete the
  branch on merge; auto-merge off; GitHub-owned actions only, pinned by SHA;
  a read-only default token; Dependabot alerts and security updates; and
  immutable releases. A ruleset on main with a required `ci-status` check
  follows when the organization's nonprofit Team plan arrives.

## Consequences

- The laptop, the hooks and CI run one definition of each gate, so a gate
  changes in one file. CI's test job runs on Linux without the sandbox; the
  runner has no engine on those ports.
- GitHub itself accepts a push or an API write to main from anyone with Sev's
  token. The pre-push hook refuses main on the laptop, the guard refuses it
  for agents, CI runs every gate on whatever reaches main, and the release
  gate keeps a commit without a green `ci-status`, or on a branch it does
  not accept, off production. A push from Sev's own terminal with `--no-verify` meets CI
  alone.
- A CI run costs about 8 billed minutes, about 12 when selftest runs, and the
  nightly about 11 to 15 (measured in gates Task G4), against the Free plan's
  2,000 a month. The nine-job runs of 11 December 2026 billed 14 to 15
  minutes each, with every job rounded up to the whole minute.
- When the month's minutes run out under a $0 spending limit, no new commit
  gets a green `ci-status`, and the release gate refuses every deploy. The
  gate has no flag that skips it; `docs/operations.md`, "When CI cannot run",
  gives the way back: raise the spending limit or wait for the month's
  reset, then push a new commit.
- `selftest`, the tests of the gate scripts themselves, runs on gate changes,
  on every push to main and every night, and skips other pushes.
- A failed or cancelled `ci-status` attempt refuses its commit for good, a
  re-run's pass included; the way out is a new commit. Off main, a
  `workflow_dispatch` cancels the push run still going on the same branch
  (group `ci-<ref>-latest`, `cancel-in-progress`), and that counts as one.
- The known holes in the command guard are listed in ADR 0007.

## Options turned down

- GitHub Team at US$4 per seat per month, at once (critique item 1, option
  a). The organization waits for the nonprofit Team plan, which brings the
  same rulesets and required checks.
- A `pull_request` trigger beside `push`: every push to a pull request's
  branch would run CI twice on the Free plan's minutes (ruling in gates Task
  G4).
- Required reviewers, CODEOWNERS and approvals: Sev excluded them as the only
  developer.
