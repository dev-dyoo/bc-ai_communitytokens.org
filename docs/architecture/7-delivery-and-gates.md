# Delivery and gates

Every change to Community Tokens passes automatic checks on the laptop where it is written, and again on GitHub after each upload. The deploy script then asks GitHub whether every check passed on the exact version it is about to publish, and stops when any did not. Changes reach the main line through a pull request, and the AI agents that help write the code are blocked from merging and from the demo-day override.

Community Tokens is an initiative under the Economy of Wisdom Foundation, a not-for-profit society. This page follows a change from a branch to the gateway host. [4-deployment.md](4-deployment.md) shows the host it lands on, [6-security-privacy-and-limits.md](6-security-privacy-and-limits.md) the limits in force once it runs, and [README.md](README.md) the whole set.

In the diagrams, grey boxes are on GitHub or AWS, the systems outside the laptop, and tan cylinders are what a step stores: git branches, built files, a GitHub issue and an artifact of failing fuzz inputs.

## From a branch to production

```mermaid
flowchart TB
  author["A contributor or a Claude Code agent<br/>own worktree, type/slug branch"]

  subgraph laptop ["Laptop: worktree and hooks"]
    guard["Command guard<br/>checks each Bash and Monitor call an agent makes"]
    stopcheck["Stop and SubagentStop hooks<br/>block a stop once on a failure"]
    precommit["pre-commit hook<br/>check.sh precommit"]
    commitmsg["commit-msg hook<br/>check.sh commit-msg"]
    prepush["pre-push hook<br/>refuses refs/heads/main"]
    defaultrun["check.sh default, seven stages in parallel<br/>fmt, hygiene, lint, types, test, secrets, vulns"]
  end

  subgraph github ["GitHub: economyofwisdom/communitytokens.org"]
    branch[("Feature branch on origin")]
    subgraph ciflow ["Actions workflow ci: every push to any branch"]
      changes["changes<br/>check.sh changed-gates"]
      gatejobs["fmt-hygiene, lint, types,<br/>test, secrets, vulns"]
      selftest["selftest<br/>when a gate file changed, or on main"]
      cistatus{"ci-status"}
    end
    pr["Pull request into main<br/>template with Evidence and Gate changes"]
    mainline[("main")]
  end

  subgraph releasing ["Laptop: the release"]
    build["scripts/build.sh"]
    dist[("dist/<br/>ct-gateway, six ct-agent builds,<br/>four ct-exec builds, install.sh, SHA256SUMS, BUILDINFO")]
    gate{"deploy/deploy.sh<br/>release gate"}
  end

  subgraph aws ["AWS: the gateway host"]
    job["Deploy job<br/>backup, switch /opt/ct, restart,<br/>health check, switch back on failure"]
    live["https://communitytokens.org"]
  end

  author -->|"Bash and Monitor calls"| guard
  author -->|"agent stops"| stopcheck
  stopcheck -.->|"runs"| defaultrun
  author -->|"git commit"| precommit
  precommit -->|"passes"| commitmsg
  author -->|"git push -u origin HEAD"| prepush
  prepush -.->|"runs when the push sends commits"| defaultrun
  prepush -->|"all seven pass"| branch
  branch -->|"push"| changes
  branch -->|"push"| gatejobs
  changes -->|"gate output"| selftest
  changes --> cistatus
  gatejobs --> cistatus
  selftest --> cistatus
  cistatus -->|"green on the head commit"| pr
  pr -->|"the pull request merges"| mainline
  mainline -->|"push"| changes
  branch -->|"clean checkout of a pushed commit"| build
  mainline -->|"clean checkout of a pushed commit"| build
  build --> dist
  dist -->|"checksums, revision, agent version"| gate
  gate -.->|"GET every ci-status attempt"| cistatus
  gate -->|"SSH with the pinned host key"| job
  job -->|"restarts ct-gateway"| live
  gate -->|"site checks"| live

  classDef ext fill:#e8e8e8,stroke:#6b6b6b,color:#1c1c1c
  classDef store fill:#f3ead8,stroke:#9a7b3c,color:#1c1c1c
  class changes,gatejobs,selftest,cistatus,pr,job,live ext
  class branch,mainline,dist store
```

| Step | What happens | What holds it | Where |
|---|---|---|---|
| 1 | Work starts in a worktree of its own on a `<type>/<slug>` branch from `origin/main`; `./check.sh setup` turns the git hooks on and installs the pinned tools | convention; `setup` sets `core.hooksPath` to `.githooks` | `CONTRIBUTING.md:64-69`, `check.sh:698-702` |
| 2 | Every Bash command and every Monitor command an agent runs passes the command guard first. The hook command ends `|| exit 2`, so a launcher that is missing or not executable (sh exits 127 or 126) blocks the call as well, and the hook fails closed. A Monitor that opens a WebSocket runs no shell command and passes. The settings also deny agents reading `~/.communitytokens/**` and the release key `~/.ssh/ct_release_ed25519*` | Claude Code PreToolUse hook, matcher `Bash\|Monitor`; `permissions.deny` | `.claude/settings.json:2-20`, `.claude/hooks/guard-bash.sh:1-12`, `tools/cmd/guard/main.go:1-5`, `:29-32`, `:66-80` |
| 3 | When an agent stops with changes in the tree, `./check.sh default` runs, and a failure blocks the stop once | Stop and SubagentStop hooks | `.claude/settings.json:21-42`, `.claude/hooks/stop-check.sh:20-39` |
| 4 | `git commit` runs `check.sh precommit`, then `check.sh commit-msg` | `.githooks/pre-commit`, `.githooks/commit-msg` | `.githooks/pre-commit:6`, `.githooks/commit-msg:6` |
| 5 | `git push -u origin HEAD`: the pre-push hook refuses any update to `main`, and runs `./check.sh default` when the push sends commits | `.githooks/pre-push`; guard rules G3 (`--no-verify`), G4 (hooks on) and G5 to G8 (push forms) | `.githooks/pre-push:11-18`, `tools/cmd/guard/git.go:200`, `tools/cmd/guard/git.go:1048-1087`, `tools/cmd/guard/push.go:17-44` |
| 6 | The push starts the `ci` workflow: eight gate jobs and `ci-status` | GitHub Actions | `.github/workflows/ci.yml:25-28`, `.github/workflows/ci.yml:46-236` |
| 7 | A pull request into `main`, merged (squash or merge commit) once `ci-status` is green on the head commit, one maintainer has approved and the review threads are resolved | the `main` ruleset; repository settings allow squash merges and merge commits, and rebase merges stay off; guard rule H2 denies agents `gh pr merge` | `CONTRIBUTING.md:86`, `docs/operations.md:7-23`, `scripts/repo-settings.sh:36-42`, `tools/cmd/guard/tables.go:214`, `tools/cmd/guard/gh.go:56-58` |
| 8 | A release is built on the laptop into `dist/` | `scripts/build.sh` | `scripts/build.sh:39-88` |
| 9 | `deploy/deploy.sh` runs the release gate, deploys over SSH and checks the site from the laptop | the release gate | `deploy/deploy.sh:213-299`, `deploy/deploy.sh:430-442` |
| 10 | Every night a second workflow runs the slow stages, probes the live site and compares the repository settings with their wanted values | GitHub Actions |
| 11 | A maintainer's pushed tag `vX.Y.Z-PRE` or `vX.Y.Z` runs the `release` workflow, which publishes the agent builds on GitHub (ADR 0037) | `deploy/release-gate.sh`, GitHub Actions | `.github/workflows/nightly.yml:18-22`, `.github/workflows/nightly.yml:36-253` |

The organization is on GitHub's Free plan. While the repository was private, branch protection and rulesets answered HTTP 403 (`docs/repo-settings.md:26-38`, `docs/adr/0006-gates-and-the-free-plan.md:17-20`). The repository is public (ADR 0015), and two active rulesets hold the rules there: `main` requires a pull request, one approving review, resolved review threads and a green `ci-status`, with repository administrators able to bypass it, and `release tags` stops deleting or moving a `v*` tag (`docs/repo-settings.md:40-80`, `CONTRIBUTING.md:86`). Four things hold the rules together: the pre-push hook and the command guard refuse a push to `main` from the laptop, the `main` ruleset, the release gate that refuses to deploy a commit without a green `ci-status`, and the tag gate described under "Tagged releases" (`docs/adr/0006-gates-and-the-free-plan.md:72-83`).

Production comes from commits on `origin/main` with a green `ci-status`. The `deploy.sh` on `origin/main` holds the line `readonly RELEASE_GATE=origin-main` (`deploy/deploy.sh:56`), so the release gate accepts a commit on `origin/main` and a commit on no other branch (`deploy/deploy.sh:10-22`, `:53-57`, `:169-203`, `:259-276`).

## check.sh: one definition of every gate

`check.sh` holds the logic of every check. The git hooks, both workflows, `test.sh` and the Stop hook call its stages by name and add none of their own (`check.sh:2`, `check.sh:9-10`, `.github/workflows/ci.yml:1-4`, `test.sh:7`). Before every stage but `changed-gates`, it switches to the Go toolchain `go.mod` pins and refuses any other; `changed-gates` reads git only and runs first, so CI's `changes` job needs no Go toolchain (`check.sh:195-206`, `check.sh:1060`, `check.sh:1042-1048`, `check.sh:1038`).

With no argument, `./check.sh` installs the pinned tools one at a time, runs the seven default stages in parallel, prints `PASS` or `FAIL` for each, and ends with `check.sh: 7 stages passed in N s (budget 60 s)`, or with `check.sh: failed: <stages>` and exit 1 (`check.sh:83`, `check.sh:993-1031`). The `budget` stage is the one that fails a warm run over the budget: 60 seconds on the laptop, or the number of seconds `CHECK_BUDGET_SECONDS` names, which the nightly workflow sets to 120 for its slower 2-vCPU runner (`check.sh:39-43`, `check.sh:91`, `check.sh:624-645`).

### The seven default stages

They run from `./check.sh`, the pre-push hook, the Stop and SubagentStop hooks, the first entry of `test.sh`, and in CI as six jobs (`.githooks/pre-push:18`, `.claude/hooks/stop-check.sh:33`, `test.sh:14`, `.github/workflows/ci.yml:74-194`).

| Stage | What it checks | Line |
|---|---|---|
| fmt | `gofmt -l` on every visible Go file, then `golangci-lint fmt --diff` (gofmt and goimports) | `check.sh:248-265` |
| hygiene | `go mod tidy -diff` and `go mod verify` in the root and `tools` modules; off CI, `core.hooksPath` must be `.githooks`; every `//nolint` names its linter and a reason; every `# shellcheck disable=` gives a reason | `check.sh:267-310` |
| lint | `golangci-lint config verify`, then golangci-lint with the 17 linters in `.golangci.yml` for darwin/arm64 and linux/amd64 in both modules, and for windows/amd64 on ct-agent and the packages it imports; shellcheck on every shell script and hook; actionlint on every workflow; every `uses:` must be an `actions/` or `github/` action pinned to a 40-character SHA, or a local action; any finding fails | `check.sh:309-445`, `.golangci.yml:20-39` |
| types | `go build` and `go vet` in both modules for darwin/arm64, darwin/amd64, linux/amd64 and linux/arm64: 8 builds and 8 vets; then `go build` of ct-agent and `go vet` of it and the packages it imports for windows/amd64 and windows/arm64 (ADR 0031): 2 builds and 2 vets | `check.sh:87`, `check.sh:447-463` |
| test | `go test -race -shuffle=on -count=1` in both modules, with 300 s for each package; root-module coverage at or above `scripts/coverage-floor` (78.8); on macOS inside `sandbox-exec`, which allows loopback only and refuses the Ollama (11434) and LM Studio (1234) ports; where a probe shows the profile closes all of loopback, the engine ports open and the stage warns (ADR 0020) | `check.sh:108-109`, `check.sh:225-243`, `check.sh:506-527`, `scripts/coverage-floor:6` |
| secrets | each fake token in `testdata/secrets/` must fire its gitleaks rule; then gitleaks on commits (since the merge-base with `origin/main` on the laptop, every commit reachable from HEAD in CI), on staged changes and on the visible work tree | `check.sh:529-568`, `check.sh:584-612` |
| vulns | `govulncheck ./...` in both modules | `check.sh:614-620` |

Tests that need a flag skip without it, and `check.sh` unsets all three flags at start, and the three test hooks of `scripts/tools.sh` (`TOOLS_LOCK`, `TOOLS_DIR`, `TOOLS_PLATFORM`), which would name another lock, tools folder or platform and so pick the binaries the gates run: browser tests need `CT_BROWSER=1`, `TestEndToEndOllama` needs `CT_REAL_ENGINE=1`, and `TestLiveWalk` needs `CT_LIVE=1` (`check.sh:133-136`, `test/browser/browser_test.go:72-73`, `test/integration/integration_test.go:276-278`, `test/browser/live_test.go:48-49`).

### The other fifteen stages

| Stage | What it checks | Runs from | Line |
|---|---|---|---|
| precommit | gitleaks on staged changes; each staged Go file, read from the index, through `gofmt -l` | `.githooks/pre-commit` | `check.sh:647-663` |
| commit-msg | the subject reads `type: text` or `type(scope): text` with a listed type, at most 72 characters (subjects starting `Merge ` or `Revert "` pass); refuses a `Co-Authored-By:` line, a "generated with" line and `claude.ai/code`; gitleaks on the message | `.githooks/commit-msg` | `check.sh:102`, `check.sh:665-696` |
| changed-gates | prints `gate=true` when the branch changed a gate file since its merge-base with `origin/main`, on `main`, and on any doubt; `gate=false` otherwise; never fails | CI job `changes` | `check.sh:97-101`, `check.sh:915-939` |
| selftest | the ten `scripts/test/*.sh` scripts that test the gates themselves: `check.sh`, the hooks, `tools.sh`, `repo-settings.sh`, the deploy gate, the release gate, the build, the installer, the host switch and Caddy's log filter. Its cases for the test stage run that stage on a slim copy with three small packages (`slim_copy` in `scripts/test/test_check.sh`); the test job runs it on the whole tree | CI when `gate=true`, nightly, `test.sh` | `check.sh:704-717`, `scripts/test/` |
| integration | `go test -race ./test/integration/`, inside the sandbox | `test.sh` | `check.sh:719-726` |
| browser | headless Chrome tests in `./test/browser/`, inside the sandbox | `test.sh` | `check.sh:728-732` |
| engine | needs Ollama 0.40.21 or later at `127.0.0.1:11434`; at least one `TestEndToEndOllama` subtest must pass; runs outside the sandbox on purpose | `test.sh` | `check.sh:92-94`, `check.sh:734-764` |
| fuzz | every `Fuzz` target, nine today (three each in `internal/proto` and `internal/gateway`, two in `internal/plugin`, one in `internal/fetch`), for `FUZZTIME` each (20 s by default) | nightly (60 s), `test.sh` | `check.sh:766-779`, `internal/*/fuzz_test.go` |
| soak | the gateway package's tests 20 times with `-race -shuffle=on`, 25-minute limit | nightly, `test.sh` | `check.sh:781-784` |
| secrets-history | gitleaks over every branch and tag the clone holds | nightly | `check.sh:572-579` |
| vulns-binary | builds each main package for the four targets and runs `govulncheck -mode=binary` on each binary | nightly | `check.sh:789-821` |
| smoke | the live site: `GET /` answers 200, the certificate stays valid more than 14 days, `GET /api/boxes` answers a JSON array, `GET /dashboard` answers 200 | nightly | `check.sh:95-96`, `check.sh:850-888` |
| repo-settings | `scripts/repo-settings.sh check`: 17 GitHub settings against their wanted values | nightly | `check.sh:892-906`, `scripts/repo-settings.sh:36-52` |
| budget | runs `./check.sh default` twice; fails when the second run fails or takes over the budget, 60 s by default | by hand at 60 s; nightly at 120 s | `check.sh:39-43`, `check.sh:91`, `check.sh:624-645` |
| setup | sets `core.hooksPath` to `.githooks` and installs the five pinned tools | once per worktree | `check.sh:86`, `check.sh:698-702` |

The gate files are `check.sh`, `test.sh`, `.gitleaks.toml`, `.golangci.yml`, `go.mod`, `internal/agent/agent.go` (its `Version` line is read by `scripts/build.sh` and `deploy/deploy.sh`) and everything under `scripts/`, `.githooks/`, `.claude/`, `tools/`, `.github/`, `deploy/` and `testdata/secrets/`, with `LICENSE`, `web/vendor/`, `web/fonts/` and `web/chat/fonts/`, which are the files a `scripts/test/*.sh` tests or reads (`check.sh:97-101`). A change to one makes CI run `selftest`.

`test.sh` runs `default`, `selftest`, `integration`, `browser`, `engine`, `fuzz` and `soak` in turn, each as a separate `./check.sh <stage>` call, and ends with `test.sh: 7 stages passed in N s` (`test.sh:14-27`).

## CI jobs

`.github/workflows/ci.yml` runs on a push to any branch, on pull requests from forks targeting `main`, and by hand. Same-repo pull requests are already covered by their branch pushes, so `pull_request` jobs run only when `head.repo.full_name != github.repository` (`.github/workflows/ci.yml:6-9`, `.github/workflows/ci.yml:23-30`). Its token reads contents only and every job runs on `ubuntu-24.04`. Each of the eight gate jobs checks out the commit with `actions/checkout`, restores a cache with `actions/cache` (all but `changes`), and calls `env --default-signal=PIPE ./check.sh <stage>`; `ci-status` checks out nothing and runs `jq` alone. The workflow references no repository secret, AWS or SSH (`.github/workflows/ci.yml:14-17`, `.github/workflows/ci.yml:32-33`, `.github/workflows/ci.yml:46`, `.github/workflows/ci.yml:50-60`, `.github/workflows/ci.yml:79-90`, `.github/workflows/ci.yml:221-236`). On `main` each commit has a concurrency group of its own, so runs there are never cancelled; on other branches a newer push cancels the older run (`.github/workflows/ci.yml:35-40`). Line references in this table are to `.github/workflows/ci.yml`.

| Job | Needs | Time limit | Runs | Line |
|---|---|---|---|---|
| changes | | 3 min | `./check.sh changed-gates` on the full history; output `gate`, set to `true` when the stage fails or prints no answer | `ci.yml:49-72` |
| fmt-hygiene | | 10 min | `./check.sh fmt`, then `./check.sh hygiene`, which runs even when fmt fails (`if: !cancelled()`) | `ci.yml:74-95` |
| lint | | 10 min | `./check.sh lint` | `ci.yml:97-115` |
| types | | 10 min | `./check.sh types` | `ci.yml:117-134` |
| test | | 10 min | `./check.sh test`; on Linux it runs without the macOS sandbox | `ci.yml:136-153`, `check.sh:150` |
| secrets | | 5 min | `./check.sh secrets` with `CI=true` on the full history | `ci.yml:155-175` |
| vulns | | 10 min | `./check.sh vulns` | `ci.yml:177-194` |
| selftest | changes | 45 min | `./check.sh selftest`, only when `gate` is `true` | `ci.yml:196-216` |
| ci-status | all eight above; runs always | 3 min | `jq` over the results of every needed job | `ci.yml:218-236` |

`ci-status` is the one summary check. It passes when every job it needs succeeded, with one exception: `selftest` skipped because `changes` succeeded and found no gate file (`.github/workflows/ci.yml:218-236`). The release gate reads this check on the commit it deploys (`deploy/deploy.sh:219`).

## Review and merge

Work reaches `main` through a pull request that one maintainer approves; the gates, the hooks and CI carry the other checks (`CONTRIBUTING.md:86`, `docs/repo-settings.md:40-60`).

| Rule | What holds it | Where |
|---|---|---|
| Work reaches `main` through a pull request | the pre-push hook refuses `refs/heads/main`; the guard refuses `main`, `master`, `HEAD`, ref paths and tag-like names as push targets | `.githooks/pre-push:12-15`, `tools/cmd/guard/push.go:17-44` |
| The pull request lists the eight definition-of-done items, the gate files it changes and why, and Evidence: the runners' own summary lines and the `ci-status` link | the template; the author ticks each box or writes `n/a` with a reason | `.github/pull_request_template.md:1-24`, `docs/definition-of-done.md:3` |
| A change to a gate file or to `internal/gateway/hub.go`, `proxy.go` or `enroll.go` gets a fresh agent, with no part in the change, to run the new tests on the base and on the head | the template's Verify it yourself section | `.github/pull_request_template.md:26-28` |
| The pull request merges, with a squash merge or a merge commit, once `ci-status` is green on the head commit, one maintainer approves and the review threads are resolved | the `main` ruleset, in which repository administrators hold bypass authority | `docs/operations.md:17-19`, `docs/repo-settings.md:38` |
| Agents are denied `gh pr merge` | guard rule H2: the pair is off the guard's list | `tools/cmd/guard/tables.go:214`, `tools/cmd/guard/gh.go:56-58` |
| Squash merges (with the pull request's title and body) and merge commits; rebase merges are off; the branch is deleted on merge; auto-merge is off | repository settings, compared every night | `scripts/repo-settings.sh:36-42`, `.github/workflows/nightly.yml:210-222` |
| Lowering the coverage floor needs an ADR | written rule | `docs/operations.md:37`, `scripts/coverage-floor:1-5` |

## The release gate in deploy.sh

`deploy/deploy.sh` runs on the operator's laptop. In deploy mode it makes every check below before it opens an SSH connection, and stops at the first refusal (`deploy/deploy.sh:405`, `deploy/deploy.sh:430-435`).

```mermaid
sequenceDiagram
  autonumber
  participant op as Operator terminal
  participant dep as deploy/deploy.sh
  participant origin as origin on GitHub
  participant api as GitHub REST API
  participant dist as dist/ on the laptop
  participant host as Gateway host on AWS
  participant site as communitytokens.org
  op->>dep: deploy/deploy.sh
  dep->>dep: refuse on 2026-12-16 in Vancouver without the override flag
  dep->>dep: refuse a working tree with changes
  dep->>origin: git fetch --prune, then git ls-remote --heads
  origin-->>dep: every branch head
  dep->>dep: refuse unless HEAD is on origin/main<br/>(origin/main's deploy.sh holds the gate line)
  dep->>api: GET check runs named ci-status, every attempt
  api-->>dep: status and conclusion of each attempt
  dep->>dep: refuse with none, or with any attempt short of completed and success
  dep->>api: GET workflow runs for the commit
  api-->>dep: status of each run
  dep->>dep: refuse while a run is queued or in progress
  dep->>dist: check sixteen files, SHA256SUMS, install.sh, BUILDINFO, agent version
  dep->>host: SSH with the host key pinned in deploy/aws/known_hosts
  dep->>host: scp 24 files, then sudo remote.sh start
  Note over host: a detached job holds the deploy lock and runs setup, release folder, backup, switch, restart and health checks
  alt health check fails
    host-->>dep: job failed, the host switched back to the previous release if there was one
  else healthy
    host-->>dep: job log and the release it made live
    dep->>site: GET /api/boxes, up to 30 tries 2 s apart
    dep->>site: GET /install.sh and /dl/SHA256SUMS, compared byte for byte with dist/
    opt a site check fails
      dep->>host: rollback job naming the release this deploy made live
    end
  end
```

| # | Check | Refuses when | Line |
|---|---|---|---|
| 1 | Host address | the target file (`deploy/targets/` or `deploy/aws/`), read as text and left unexecuted, lacks a DNS `SSH_HOST`, valid `SSH_PORT`, or valid `SSH_USER` | `deploy/target.sh`; `deploy/deploy.sh` |
| 2 | Demo day | today in America/Vancouver is 2026-12-16 and `--demo-day-override` is absent; guard rule C9 denies the flag to agents | `deploy/deploy.sh:53`, `deploy/deploy.sh:94-101`, `deploy/deploy.sh:431`, `tools/cmd/guard/tables.go:274` |
| 3 | Clean tree | `git status --porcelain` shows any change | `deploy/deploy.sh:263-264` |
| 4 | On the gate's branch | after `git fetch --prune`, HEAD is on no branch the gate accepts, or origin cannot be reached. The gate reads the branch heads from `git ls-remote --heads origin`, and a local ref counts for nothing. The `deploy.sh` on `origin/main` holds the exact line `readonly RELEASE_GATE=origin-main` (`deploy/deploy.sh:56`), so only `origin/main` is accepted. The script still carries a fallback to `origin/build/demo` for a `main` whose `deploy.sh` lacks that line; `scripts/test/test_deploy_gate.sh` tests both cases | `deploy/deploy.sh:53-57`, `deploy/deploy.sh:169-203`, `deploy/deploy.sh:259-276` |
| 5 | ci-status | `gh` is missing; the paginated GET of check runs named `ci-status` with `filter=all` fails or returns none; or any attempt, a re-run included, ends short of `completed` with `success` | `deploy/deploy.sh:213-239` |
| 6 | Workflow runs | the paginated GET of workflow runs for the commit fails, or any run is still queued or in progress | `deploy/deploy.sh:240-253` |
| 7 | Files | any of the sixteen files in `dist/` is missing | `deploy/deploy.sh:281-283` |
| 8 | Checksums | `shasum -a 256 --check SHA256SUMS` fails in `dist/` | `deploy/deploy.sh:284` |
| 9 | Installer | `dist/install.sh` differs from `deploy/install.sh` stamped with this commit, the agent version and `dist/`'s agents (ADR 0046) | `deploy/deploy.sh:341-347` |
| 10 | Revision | `BUILDINFO` names a revision other than HEAD, so a build from a changed tree (stamped `-dirty`) fails here | `deploy/deploy.sh:286-287`, `scripts/build.sh:39-41` |
| 11 | Agent version | this laptop's `dist/ct-agent-<os>-<arch> version` prints another version or revision | `deploy/deploy.sh:288-299` |

A failed or cancelled `ci-status` attempt refuses its commit for good, a re-run's pass included, and the way out is a new commit. When CI cannot run (the organization's Actions minutes used up under a $0 spending limit), no new commit gets a green `ci-status`, every deploy is refused, and no flag gets past that; `docs/operations.md`, "When CI cannot run", gives the way back (`deploy/deploy.sh:21-23`, `docs/adr/0006-gates-and-the-free-plan.md`). A `workflow_dispatch` on a branch's commit cancels the push run still going on it, which counts the same way (`deploy/deploy.sh:24-26`, `.github/workflows/ci.yml:35-40`). Both reads are GETs made with the operator's own `gh` login (`deploy/deploy.sh:219`, `deploy/deploy.sh:240`).

Once the gate passes, `deploy.sh` opens one SSH connection with the host key pinned in `deploy/aws/known_hosts` and agent and port forwarding off (`deploy/deploy.sh:109-120`). When SSH fails, it prints this laptop's public address, names the runbook (`docs/operations.md`, "When SSH is out of reach") and stops, leaving the security group as it is (`deploy/deploy.sh:174-182`). It uploads sixteen files from `dist/` (the gateway, six agent builds, four `ct-exec` builds, `install.sh`, `LICENSE`, `THIRD_PARTY_NOTICES`, `SHA256SUMS` and `BUILDINFO`) with its files from `deploy/`, and starts a deploy job that runs on the host detached from the SSH session and holds the host's deploy lock (`deploy/deploy.sh:303-323`, `deploy/remote.sh:100-109`, `deploy/remote.sh:122-145`). The job installs the release in a new folder, backs up the SQLite database, switches `/opt/ct` to it, restarts `ct-gateway` and runs six health checks; on a failed check it switches back to the previous release, and puts back the units and Caddyfile it replaced, when there is one (`deploy/remote.sh:423-459`, `deploy/remote.sh:485-542`). Back on the laptop, `deploy.sh` asks `https://communitytokens.org/api/boxes` up to 30 times, 2 s apart, then compares the served `/install.sh` and `/dl/SHA256SUMS` byte for byte with `dist/`; a failure starts a rollback job (`deploy/deploy.sh:347-379`, `deploy/deploy.sh:436-439`). [4-deployment.md](4-deployment.md) walks the host side step by step.

`deploy/deploy.sh --rollback` reads no `ci-status`: it returns `/opt/ct` to the release served before (`deploy/deploy.sh:19-20`, `deploy/deploy.sh:420-429`).

Two live checks sit outside every gate script and run by hand: `test/e2e/e2e.sh` enrolls the hidden test box `test-e2e` on the live site and ends with `E2E PASS`, and `TestLiveWalk` walks the onboarding in headless Chrome with `CT_LIVE=1` (`test/e2e/e2e.sh:2-19`, `test/browser/live_test.go:25-49`).

## Tagged releases

A maintainer pushes a tag `vX.Y.Z-PRE` (a pre-release, such as `v0.1.0-pre.1`) or `vX.Y.Z`. `.github/workflows/release.yml` runs three jobs in turn, with the workflow token reading contents only except in `publish` and no cache restored (ADR 0037; `.github/workflows/release.yml:1-17`, `.github/workflows/release.yml:20-27`):

| Job | Time limit | Runs | Line |
|---|---|---|---|
| gate | 5 min | `deploy/release-gate.sh TAG`, which sources the release gate of `deploy.sh`: the tag reads as a version, its commit is on `origin/main` (`build/demo` does not count), the commit has a `ci-status` check run with every attempt successful, and no other workflow run on it is still going | `release.yml:35-56` |
| build | 20 min | `scripts/build.sh` with the tag's version stamped in, then `./check.sh vulns-binary` | `release.yml:58-78` |
| publish | 5 min | checks `SHA256SUMS`, records build provenance for the binaries with `actions/attest-build-provenance`, and creates the GitHub release with the files `SHA256SUMS` lists: a published pre-release for a `-PRE` tag, a draft for a `vX.Y.Z` tag that a maintainer signs and publishes | `release.yml:79-115` |

The assets carry the file names the site serves under `/dl/`, and `scripts/release-assets.sh` reads them from `SHA256SUMS`, so the list follows `scripts/build.sh`. The `release tags` ruleset keeps a pushed tag from being deleted or moved (`docs/repo-settings.md:62-75`). A tag release leaves the gateway host alone: production changes still go through `deploy/deploy.sh`.

## Nightly jobs

```mermaid
flowchart LR
  cron["Schedule 17 10 * * *<br/>10:17 UTC, or by hand"]

  subgraph nightly ["Actions workflow nightly"]
    soak["soak<br/>gateway tests 20 times"]
    fuzz["fuzz<br/>60 s a target"]
    vulnsbin["vulns-binary<br/>govulncheck on built binaries"]
    sechist["secrets-history<br/>every branch and tag"]
    selftestn["selftest<br/>the ten gate tests"]
    budget["budget<br/>warm default run, 120 s"]
    smoke["smoke<br/>read-only probes"]
    reposet["repo-settings<br/>17 settings against wanted values"]
    smokeissue["smoke-issue<br/>runs when smoke fails"]
  end

  live["https://communitytokens.org"]
  restapi["GitHub REST API"]
  issue[("Issue: Nightly smoke failed")]
  inputs[("Artifact fuzz-inputs, kept 14 days")]

  cron --> soak
  cron --> fuzz
  cron --> vulnsbin
  cron --> sechist
  cron --> selftestn
  cron --> budget
  cron --> smoke
  cron --> reposet
  smoke -->|"GET /, /api/boxes, /dashboard and a TLS handshake"| live
  smoke -->|"last 40 lines on failure"| smokeissue
  smokeissue -->|"comment, or open the issue"| issue
  reposet -->|"GET with the workflow token"| restapi
  fuzz -->|"failing inputs"| inputs

  classDef ext fill:#e8e8e8,stroke:#6b6b6b,color:#1c1c1c
  classDef store fill:#f3ead8,stroke:#9a7b3c,color:#1c1c1c
  class cron,soak,fuzz,vulnsbin,sechist,selftestn,budget,smoke,reposet,smokeissue,live,restapi ext
  class issue,inputs store
```

`.github/workflows/nightly.yml` runs at 10:17 UTC every day (cron `17 10 * * *`) and by hand. Its token reads contents only. `smoke-issue` sets a permissions block of its own that names `issues: write` alone and replaces the workflow's for that job, and the job checks out nothing. Runs share one concurrency group per ref, and a new run waits for the one in progress (`.github/workflows/nightly.yml:18-29`, `.github/workflows/nightly.yml:224-233`). Line references in this table are to `.github/workflows/nightly.yml`.

| Job | Needs | Time limit | Runs | Line |
|---|---|---|---|---|
| soak | | 30 min | `./check.sh soak` | `nightly.yml:36-52` |
| fuzz | | 30 min | `./check.sh fuzz` with `FUZZTIME=60s`; on failure uploads `**/testdata/fuzz/**` as the artifact `fuzz-inputs`, kept 14 days | `nightly.yml:54-82` |
| vulns-binary | | 15 min | `./check.sh vulns-binary` | `nightly.yml:84-100` |
| secrets-history | | 5 min | `./check.sh secrets-history` on the full history | `nightly.yml:102-119` |
| selftest | | 20 min | `./check.sh selftest`, every night whatever changed | `nightly.yml:121-138` |
| budget | | 15 min | `./check.sh budget` with `CHECK_BUDGET_SECONDS=120`: the default stages twice, and the warm run must finish within 120 s on the 2-vCPU runner (the laptop's target is 60 s). It stays off `ci-status`, since a timing on shared runners could refuse a commit for good and each run bills about four minutes of the Free plan's allowance. A failure means running `./check.sh budget` on the laptop and pasting its lines in the pull request that fixes the cause | `nightly.yml:140-170` |
| smoke | | 5 min (step 3 min) | `./check.sh smoke`; on failure the last 40 lines become the job's output | `nightly.yml:172-201` |
| repo-settings | | 5 min | `./check.sh repo-settings` with the workflow token and `REPO_SETTINGS_ALLOW_UNREADABLE=1`, so a setting the token cannot read passes when nothing readable has drifted | `nightly.yml:210-222`, `check.sh:892-906` |
| smoke-issue | smoke | 3 min | when smoke fails, comments on the open issue titled "Nightly smoke failed" or opens it; checks out and runs no repository code | `nightly.yml:224-253` |

## Pinned tools

A row in `scripts/tools.lock` is the only way a tool binary reaches a gate (`scripts/tools.lock:2`). `scripts/tools.sh` downloads over HTTPS, refuses an archive whose SHA-256 differs from its row, installs into `.tools/<tool>-<version>/`, and hashes the binary again on every use (`scripts/tools.sh:68-109`, `scripts/tools.sh:124-138`). Rows exist for darwin-arm64 and linux-amd64; another platform stops with "no lock row" (`scripts/tools.sh:126`).

| Tool | Version | Pinned in | How the pin is checked | Line |
|---|---|---|---|---|
| Go toolchain | go1.27.5 | `go.mod`, `tools/go.mod` | `check.sh` and `scripts/build.sh` refuse any other toolchain | `go.mod:5`, `tools/go.mod:5`, `check.sh:195-206`, `scripts/build.sh:43-53` |
| golangci-lint | 2.15.0 | `scripts/tools.lock` | SHA-256 of the archive, then of the binary on every use | `scripts/tools.lock:10-11` |
| gitleaks | 8.30.1 | `scripts/tools.lock` | same | `scripts/tools.lock:12-13` |
| shellcheck | 0.11.0 | `scripts/tools.lock` | same | `scripts/tools.lock:14-15` |
| actionlint | 1.7.12 | `scripts/tools.lock` | same | `scripts/tools.lock:16-17` |
| govulncheck | v1.10.0 | `tools/go.mod`, named by a go-module row in `scripts/tools.lock` | `go.sum`; built with `-mod=readonly` from the tools module | `scripts/tools.lock:18`, `tools/go.mod:17`, `scripts/tools.sh:111-121` |
| Caddy, for one selftest | 2.11.9 | `scripts/tools.lock` | SHA-256; used only by `scripts/test/test_caddy_logs.sh` | `scripts/tools.lock:6-8`, `scripts/tools.lock:19-20` |
| Caddy on the host | 2.11.9, linux-arm64 and linux-amd64 | `deploy/remote.sh` | SHA-256 and SHA-512 before install | `deploy/remote.sh` |
| actions/checkout | v7.0.1 | both workflows, by 40-character SHA | the lint stage refuses an unpinned or third-party action, and the repository setting requires SHA pinning | `.github/workflows/ci.yml:56`, `check.sh:433-469`, `scripts/repo-settings.sh:44` |
| actions/cache | v6.1.0 | both workflows, by SHA | same | `.github/workflows/ci.yml:82` |
| actions/upload-artifact | v7.0.2 | `nightly.yml`, by SHA | same | `.github/workflows/nightly.yml:77` |

Dependabot proposes Go module updates (root and `tools`) and GitHub Actions updates every Monday at 06:00 America/Vancouver, once a release is 14 days old; security updates skip the wait. Minor and patch updates arrive grouped, each major alone, at most three open pull requests per ecosystem (`.github/dependabot.yml:1-43`). The binaries in `scripts/tools.lock` stay outside Dependabot and move by hand (`.github/dependabot.yml:5-6`). ADR 0006 sets the same 14-day wait for them; we haven't found code that checks a release's age (`docs/adr/0006-gates-and-the-free-plan.md:41-43`).

## Decisions on record

Each ADR follows the shape ADR 0001 sets: a numbered file, and a Status of `Proposed`, `Accepted by Sev, YYYY-MM-DD` or `Superseded by NNNN` (`docs/adr/0001-record-architecture-decisions.md:24-36`). Seven of the eight below read Proposed.

| ADR | Decision | Status | What it sets for delivery | File |
|---|---|---|---|---|
| 0001 | Decisions are recorded as numbered ADRs in docs/adr | Proposed | the record shape | `docs/adr/0001-record-architecture-decisions.md` |
| 0002 | Producers connect through an outbound agent of our own for the demo | Accepted by Sev, 2026-12-10 | | `docs/adr/0002-own-agent-over-a-vpn-for-the-demo.md` |
| 0003 | One gateway binary on one host keeps its state in SQLite | Proposed | | `docs/adr/0003-sqlite-and-one-gateway.md` |
| 0004 | Caddy issues each box's certificate on demand, approved by the gateway | Proposed | Caddy's version and checksums pinned in `deploy/remote.sh`, outside Dependabot (`:54-55`) | `docs/adr/0004-caddy-on-demand-tls.md` |
| 0005 | Every secret the gateway issues carries a ct prefix | Proposed | one gitleaks rule per prefix, proved on its fixture (`:36-39`) | `docs/adr/0005-token-prefixes.md` |
| 0006 | One gate script defines every check, and on the Free plan the release is the gate | Proposed | `check.sh`, the pins, the sandbox, the hooks, CI, the nightly and the release gate | `docs/adr/0006-gates-and-the-free-plan.md` |
| 0007 | The Claude Code guard allows git and gh state changes only in listed forms | Proposed | the command guard | `docs/adr/0007-command-guard.md` |
| 0008 | The coverage floor is set again from the tree with the demo code merged | Proposed | the floor of 78.8: 80.8% at `1576ab1`, less 2 points (`:28-29`) | `docs/adr/0008-coverage-floor-after-the-demo-merge.md` |
| 0020 | The sandbox closes the engine ports only where a probe shows loopback still works | Proposed | the `test` stage's sandbox | `docs/adr/0020-sandbox-engine-ports-follow-a-loopback-probe.md` |
| 0031 | ct-agent ships for Windows | Proposed | the windows builds in `types` and `scripts/build.sh` | `docs/adr/0031-ct-agent-ships-for-windows.md` |
| 0037 | A pushed version tag publishes ct-agent as a GitHub release, gated like a deploy | Proposed | the `release` workflow and `deploy/release-gate.sh` | `docs/adr/0037-tagged-agent-pre-releases-on-github.md` |

## Where the written rules and the code differ

The tables above describe the code. These documents read differently in places.

| Document | What it says | What the code does | Code |
|---|---|---|---|
| `docs/definition-of-done.md:24` | the gate refuses a dirty tree, an unpushed commit, and a missing or unsuccessful `ci-status` | it also refuses while any workflow run on the commit is queued or in progress | `deploy/deploy.sh:240-253` |
| `deploy/deploy.sh:15-16` | `ci-status` passes only when every gate job passed | it also passes with `selftest` skipped when no gate file changed | `.github/workflows/ci.yml:218-236` |
| `docs/adr/0006-gates-and-the-free-plan.md:67-69` | the nightly runs soak, fuzz, vulns-binary, secrets-history, selftest, budget and smoke | it also runs `repo-settings` | `.github/workflows/nightly.yml:210-222` |
| `CLAUDE.md:50-51` | workflow runs are Sev's | the guard allows agents `gh run rerun` and denies `gh workflow run` | `tools/cmd/guard/tables.go:216`, `tools/cmd/guard/tables.go:219`, `tools/cmd/guard/gh.go:56-58` |

## Source of truth

- `check.sh`, `test.sh`, `scripts/coverage-floor`
- `scripts/tools.lock`, `scripts/tools.sh`, `scripts/build.sh`, `scripts/repo-settings.sh`, `scripts/test/`
- `.githooks/pre-commit`, `.githooks/commit-msg`, `.githooks/pre-push`
- `.claude/settings.json`, `.claude/hooks/guard-bash.sh`, `.claude/hooks/stop-check.sh`
- `tools/cmd/guard/git.go`, `tools/cmd/guard/push.go`, `tools/cmd/guard/gh.go`, `tools/cmd/guard/tables.go`
- `.github/workflows/ci.yml`, `.github/workflows/nightly.yml`, `.github/workflows/release.yml`, `.github/dependabot.yml`, `.github/pull_request_template.md`
- `.golangci.yml`, `.gitleaks.toml`, `go.mod`, `tools/go.mod`
- `deploy/deploy.sh`, `deploy/remote.sh`, `deploy/release-gate.sh`, `scripts/release-assets.sh`
- `test/e2e/e2e.sh`, `test/browser/live_test.go`, `test/browser/browser_test.go`, `test/integration/integration_test.go`, `internal/proto/fuzz_test.go`, `internal/gateway/fuzz_test.go`
- `docs/adr/0001-record-architecture-decisions.md` to `docs/adr/0008-coverage-floor-after-the-demo-merge.md`, `docs/adr/0020-sandbox-engine-ports-follow-a-loopback-probe.md`, `docs/adr/0031-ct-agent-ships-for-windows.md` and `docs/adr/0037-tagged-agent-pre-releases-on-github.md`
- `docs/definition-of-done.md`, `docs/repo-settings.md`, `CONTRIBUTING.md`, `CLAUDE.md`
