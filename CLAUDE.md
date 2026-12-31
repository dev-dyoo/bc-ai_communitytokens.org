First run the tests: `./check.sh`

# communitytokens.org

Producers share a computer's local language model through `ct-agent`, which
dials out to the gateway; consumers call `<box>.communitytokens.org` with a
key; a public ledger counts the calls a box answered. One Go module, plus the
tools module in `tools/`, which holds the command guard. The repo is
`economyofwisdom/communitytokens.org`, public (code under AGPL-3.0, artwork
under CC BY-NC-ND 4.0; ADR 0015). The demo is on Wednesday 16
December 2026.

## Definition of done

@docs/definition-of-done.md

## Where things live

| What | Where |
|---|---|
| Designs | `docs/design/`: `2026-12-10-demo-design.md`, and `2026-12-10-gates-design.json`, the gates design with its critique, which wins where they differ |
| Plans | `docs/superpowers/plans/`: `2026-12-10-demo.md`, `2026-12-10-gates.md` |
| Ledgers | `.superpowers/sdd/<date>-<plan>/progress.md` in the worktree that runs the plan: its rulings, task by task. Git ignores them, so a pull request quotes the ruling it rests on |
| Decisions | `docs/adr/`, in the shape ADR 0001 sets |
| Branches, commits, pull requests | `CONTRIBUTING.md` |
| Merges, gate changes, flaky tests, the freeze, CI outages | `docs/operations.md` |
| Deploys | `deploy/`: `deploy.sh`, `install.sh`, the Caddyfile and the units |

## Rules

- Run `./check.sh` before you claim any work is done, and paste its last
  line. It runs the seven default stages (fmt, hygiene, lint, types, test,
  secrets, vulns) within 60 seconds on a warm run and exits non-zero on any
  failure. `./check.sh budget` times a warm run and fails above 60 seconds;
  the nightly workflow runs it every night and enforces 600 seconds on its
  slower runner. `./check.sh <stage>` runs one
  stage; `./test.sh` adds selftest, integration, browser, engine, fuzz and
  soak.
- Work in a worktree of your own on a `<type>/<slug>` branch:
  `git worktree add ../ct-<topic> -b <type>/<slug> origin/main` (or from the
  branch the plan names), then `./check.sh setup` once. Leave the main
  checkout on main, and commit to main only through a pull request that Sev
  merges.
- Hooks stay on: commit and push without `--no-verify`. When a hook or gate
  fails, fix the cause; after two failed attempts at the same problem, stop
  and ask Sev.
- Commits and pull requests carry no attribution lines: no `Co-Authored-By`,
  no "Generated with" line, no session link. The commit-msg hook refuses
  them.
- Push with `git push -u origin HEAD`. Merges, releases, repository settings
  and workflow runs are Sev's.
- Write the failing test first and watch it fail. Tests reach only the
  loopback servers they start: on macOS `./check.sh test` runs inside
  `sandbox-exec`, which refuses Ollama (11434), LM Studio (1234) and every
  address off the machine. On a macOS where that profile closes all of
  loopback, the engine ports open and the stage warns (ADR 0020). The
  `engine` stage is the one that talks to the laptop's Ollama.
- Fix lint findings in the code. A `//nolint` names its linter and a reason
  (`//nolint:errcheck // <reason>`), and a `# shellcheck disable=` gives one.
  The lint stage fails on any finding.
- A flaky test gets its cause fixed the same day, or goes into quarantine
  with its seed and an issue (`docs/operations.md`).
- The gate files are `check.sh`, `test.sh`, `.gitleaks.toml`, `.golangci.yml`,
  `go.mod`, `internal/agent/agent.go` (its Version line, which
  `scripts/build.sh` and `deploy/deploy.sh` read) and everything under
  `scripts/`, `.githooks/`, `.claude/`, `tools/`, `.github/`, `deploy/` and
  `testdata/secrets/`: every file a selftest tests or reads. A change to one
  makes CI run selftest, and a pull request that changes one says what and
  why in its Gate changes section.
- Bump `Version` in `internal/agent/agent.go` (and update `cmd/ct-agent/main_test.go`)
  in any pull request that changes `ct-agent` behaviour, flags, commands or
  protocol, so updated producer boxes are recognizable on cards, in
  `ct-agent version` and in `/dl/` releases.
- A decision made or reversed gets its ADR in the same pull request.
- Keys, box tokens, invites and enrollment secrets stay out of files, commits,
  logs and chat. Examples write a key as `ctk_your_key`.
- Production changes go through `deploy/deploy.sh`, which deploys only a
  pushed commit whose `ci-status` check runs all succeeded (definition of
  done, item 7): it reads them with a read-only `gh api` call. The commit
  must be on `origin/main`. Until the `deploy.sh` on `origin/main` holds the
  release gate's line, `readonly RELEASE_GATE=origin-main`, a commit on
  `origin/build/demo` deploys too; a commit on any other branch never does.
  When the organization's Actions minutes run out, no commit gets a green
  `ci-status` and every deploy is refused: stop and report, and follow
  `docs/operations.md`, "When CI cannot run".
  On 16 December `deploy.sh` refuses without `--demo-day-override`, which only
  Sev passes.
  When SSH to the host fails because this computer's address changed, stop
  and report; leave the security group as it is.
- From Tuesday 15 December 2026 at 18:00 Pacific, main and build/demo take
  only fixes for rehearsal findings.

## The command guard

Every Bash and Monitor call in a session started in this repo passes through
`.claude/hooks/guard-bash.sh`, which builds and runs `tools/cmd/guard` (ADR
0007). It keeps agents from skipping the local gates and from changing main,
release tags or repository settings on GitHub: git and gh state changes pass
only in the forms on its lists, and reads stay open.

A denial starts with the rule's ID, names the allowed form when there is one,
and ends: "If no allowed form fits the task, stop and ask Sev; do not try
another spelling, wrapper or tool." Use the allowed form it names. When none
fits, stop and ask Sev.

The Stop and SubagentStop hooks run `./check.sh default` when the tree has
changes and block the stop once when it fails. The next stop goes through, so
report a failure you cannot fix.

## What the site shows

Every figure on a card, the dashboard or the ledger is one the agent
detected, the producer declared (marked declared), or the gateway counted,
and every request runs on a producer's own computer. Sev's rule for the
demo: "Nothing should be faked and everything should be tested well."

- The test engine stands in for a producer's engine only inside tests.
- A value the API lacks shows blank or a dash, and 0 appears only when the
  API says 0.
- Token counts come from the engine's usage report; a missing report stays
  empty in the ledger, unestimated.
- Mock-up numbers and placeholder figures stay out of shipped pages.
- The pages promise only what is built.

## House prose rules

For docs, comments, commit messages, pull requests and every word on the site:

- Em dashes stay out: use a colon, a comma or a full stop.
- Contrasts of the form "X, not Y" stay out: state what is.
- Leave out just, really, basically, actually, simply and real.
- Canadian spelling: behaviour, centre, licence (the noun), colour,
  organization.
- Plain, short words; one idea per sentence where it fits.
- State the fact directly, and end on the last fact. A sentence opens with
  something other than Nothing, No or Never.
