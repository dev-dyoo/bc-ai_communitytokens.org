#!/usr/bin/env bash
# check.sh: the one definition of every gate for communitytokens.org.
#
# Usage:
#   ./check.sh                  the default set; same as ./check.sh default
#   ./check.sh <stage>...       named stages
#   ./check.sh commit-msg FILE  the commit-msg hook's check
#
# Git hooks, CI and test.sh call these stages by name and define no gate of
# their own. Several stages, or default, run in parallel once every pinned
# tool is installed (one install at a time, so no two installs race). Each
# stage writes its own log; the run prints one PASS or FAIL line per stage,
# then the log of each failed stage, and exits non-zero if any failed.
# CHECK_JOBS=1 runs them one after another. A single stage runs in the
# foreground with its output unbuffered.
#
# default stages:
#   fmt          gofmt and goimports report nothing
#   hygiene      go.mod tidy and verified in both modules; core.hooksPath is
#                .githooks (off CI); every //nolint and shellcheck directive
#                gives a reason; no text file holds merge conflict markers
#   lint         golangci-lint (.golangci.yml) on both modules for GOOS=darwin
#                and GOOS=linux, and shellcheck on every shell script; any
#                finding fails; actionlint and action pins on workflows
#   types        CGO_ENABLED=0 go build and go vet on both modules for four
#                targets
#   test         go test -race -shuffle=on with coverage, then the tools module's tests; on macOS inside
#                sandbox-exec, which refuses Ollama (11434), LM Studio (1234)
#                and every non-loopback address (the engine ports open, with
#                a warning, on a macOS where the engine rule after the
#                loopback allow closes all of loopback; issue 177, ADR 0020);
#                total coverage at or above
#                scripts/coverage-floor
#   secrets      each fixture in testdata/secrets/ fires its rule; gitleaks
#                (.gitleaks.toml) on every commit reachable from HEAD when
#                CI=true, otherwise on commits since origin/main; on staged
#                changes; on the work tree
#   vulns        govulncheck in source mode on both modules
# other stages:
#   budget       runs default twice; fails when the second run exceeds 60 s (the
#                nightly workflow runs it every night with
#                CHECK_BUDGET_SECONDS=120 on its slower 2-vCPU runner)
#   precommit    gitleaks on staged changes; gofmt on staged Go files
#   commit-msg   subject format and length (git's own "Merge " and 'Revert "'
#                subjects pass), no attribution lines, gitleaks
#   setup        sets core.hooksPath to .githooks and installs every tool
#   selftest     every scripts/test/*.sh, which test check.sh and tools.sh
#   integration  go test ./test/integration/ (sandboxed on macOS)
#   browser      go test ./test/browser/ with CT_BROWSER=1: the landing page, the
#                dashboard and the messenger in headless Chrome against an
#                in-process gateway, agent and stub engine (sandboxed on macOS);
#                the test stage runs the same tests skipped
#   engine       the integration tests against the laptop's Ollama 0.40.21 or
#                later, with CT_REAL_ENGINE=1, outside the sandbox on purpose;
#                CT_ENGINE_RUN narrows them with a go test -run pattern, as in
#                CT_ENGINE_RUN='/qwen2\.5' for the small model alone; the stage
#                fails unless at least one TestEndToEndOllama model passed
#   fuzz         each Fuzz target for ${FUZZTIME:-20s} (sandboxed on macOS)
#   soak         go test -race -count=20 on internal/gateway (sandboxed on macOS)
#   secrets-history gitleaks on every commit of every branch and tag (the
#                nightly's scan; the per-push scan covers HEAD only)
#   vulns-binary every main package built for each of the four targets, then
#                govulncheck in binary mode on each binary
#   smoke        read-only probes of the live site (CT_BASE, default
#                https://communitytokens.org): / answers 200 over a certificate
#                valid more than 14 days, /api/boxes answers a JSON array,
#                /dashboard answers 200
#   repo-settings scripts/repo-settings.sh check: the repository's merge, Actions
#                and Dependabot settings against the wanted values, read
#                through gh. Any drift fails. Settings the token cannot read
#                fail too, unless REPO_SETTINGS_ALLOW_UNREADABLE=1 (the nightly
#                job, whose workflow token cannot read them) turns that case
#                into a printed limitation
#   changed-gates prints gate=true when CI must run selftest for HEAD: always
#                on main, elsewhere when the diff from the merge-base with
#                origin/main touches a gate file (GATE_FILES_RE); gate=true on
#                any doubt. It reads git only and needs no Go toolchain.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
cd "${root}"

DEFAULT_STAGES=(fmt hygiene lint types test secrets vulns)
OTHER_STAGES=(budget precommit commit-msg setup selftest integration browser engine fuzz soak secrets-history
  vulns-binary smoke repo-settings changed-gates)
TOOLS=(golangci-lint gitleaks shellcheck actionlint govulncheck)
TARGETS=(darwin/arm64 darwin/amd64 linux/amd64 linux/arm64)
# ct-agent alone also ships for Windows (ADR 0031): types builds it and vets it and the packages
# of this module it imports for these targets, and lint checks those packages for windows/amd64.
AGENT_TARGETS=(windows/amd64 windows/arm64)
BUDGET_SECONDS="${CHECK_BUDGET_SECONDS:-60}"
OLLAMA_MIN=0.40.21
# The test the engine stage exists for: one subtest per model on the laptop's Ollama.
ENGINE_TEST=TestEndToEndOllama
SMOKE_CERT_DAYS=14
SMOKE_TLS_SECONDS=20
# Gate files: a change to any of them makes CI run selftest (changed-gates). They hold every file
# a scripts/test/*.sh tests or reads: the deploy scripts, units and Caddyfile, go.mod's toolchain
# line, the agent's Version line (scripts/build.sh and deploy/deploy.sh read it), the licence texts
# a build ships with what they cover (LICENSE, web/vendor/ and the fonts, ADR 0067) and the secret
# fixtures (scripts/test/test_check.sh fails a selftest input this pattern leaves out).
GATE_FILES_RE='^(check\.sh|test\.sh|\.gitleaks\.toml|\.golangci\.yml|go\.mod|internal/agent/agent\.go|LICENSE)$|^(scripts|\.githooks|\.claude|tools|\.github|deploy|testdata/secrets|web/vendor|web/fonts|web/chat/fonts)/'
COMMIT_TYPES="feat|fix|test|docs|build|ci|deploy|refactor|chore"
# Outbound network for go test on macOS: loopback only. SANDBOX_ENGINE_DENY adds the
# local engines' ports, so no test can reach the laptop's Ollama or LM Studio. On
# macOS 27.2.1 (issue 177) the engine rule works alone, and after the localhost:*
# allow it closes all of loopback; where the probe sees that, require_sandbox leaves
# the engine rule out and says so (ADR 0020).
SANDBOX_PROFILE='(version 1)(allow default)(deny network-outbound (remote ip "*:*"))(allow network-outbound (remote ip "localhost:*"))'
SANDBOX_ENGINE_DENY='(deny network-outbound (remote ip "localhost:11434") (remote ip "localhost:1234"))'
# A process that listens on a loopback port and connects to it: exit 0 when the
# connection opens. require_sandbox runs it under the full profile.
# shellcheck disable=SC2016 # Perl source: its $ variables are Perl's, unexpanded on purpose
SANDBOX_LOOPBACK_PROBE='use IO::Socket::INET;
my $l = IO::Socket::INET->new(Listen => 1, LocalAddr => "127.0.0.1", LocalPort => 0, Proto => "tcp") or exit 2;
IO::Socket::INET->new(PeerAddr => "127.0.0.1", PeerPort => $l->sockport, Proto => "tcp", Timeout => 3) or exit 1;
exit 0;'
GOLANGCI_RUN_FLAGS=(--config "${root}/.golangci.yml" --max-issues-per-linter=0 --max-same-issues=0
  --uniq-by-line=false --show-stats=false --output.text.path=stdout
  --output.text.print-issued-lines=false --output.text.colors=false
  --tests=true --issues-exit-code=1 --allow-parallel-runners)
GITLEAKS_FLAGS=(--config "${root}/.gitleaks.toml" --no-banner --no-color --redact --verbose
  --exit-code 1 --ignore-gitleaks-allow --log-level warn)
# Every file in testdata/secrets/ and the rule it must fire, outside the
# path allowlist that hides it from the scans.
SECRET_FIXTURES=(ct-consumer-key.txt:ct-consumer-key ct-box-token.txt:ct-box-token
  ct-box-token-long.txt:ct-box-token ct-enrollment-secret.txt:ct-enrollment-secret
  ct-invite.txt:ct-invite aws-access-key.txt:aws-access-token ct-node-token.txt:ct-node-token)
# A golangci-lint text finding: path:line[:col]: message (linter)
GO_FINDING_RE='^[^:]+:[0-9]+(:[0-9]+)?: .* \([A-Za-z0-9_-]+\)$'
# A shellcheck gcc finding: path:line:col: severity: message [SCnnnn]
SH_FINDING_RE='^[^:]+:[0-9]+:[0-9]+: (note|style|info|warning|error): .* \[SC[0-9]+\]$'

# Variables that send tests off this computer or out of the sandbox: the live walk against
# production (CT_LIVE), the laptop's engine (CT_REAL_ENGINE) and Chrome (CT_BROWSER). No stage
# inherits them from its caller; the engine and browser stages set their own.
unset CT_LIVE CT_REAL_ENGINE CT_BROWSER
# scripts/tools.sh's test hooks, which would name another lock, tools folder or platform and so
# pick the binaries the gates run. Every stage uses scripts/tools.lock and .tools/ beside this file.
unset TOOLS_LOCK TOOLS_DIR TOOLS_PLATFORM

os=$(uname -s)
stage=check
status=0
tmp=""
files=()
smoke_ok=no
# Prefix for go test commands that must not reach the network: on macOS the
# sandbox, which require_sandbox sets up, elsewhere plain env (Linux CI has no
# engine on those ports).
HERMETIC=(env)

cleanup() {
  if [[ -n "${tmp}" ]]; then rm -rf "${tmp}"; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

usage() {
  echo "usage: ./check.sh [default | <stage>... | commit-msg FILE]" >&2
  echo "stages: ${DEFAULT_STAGES[*]} ${OTHER_STAGES[*]}" >&2
  exit 2
}

die() {
  echo "check.sh ${stage}: $*" >&2
  exit 1
}

# problem <message>: records a failed check; the stage carries on and fails at the end.
problem() {
  echo "check.sh ${stage}: $*" >&2
  status=1
}

# indent <text>, indent_file <file>: print to stderr, indented under a problem line.
indent() {
  local line
  while IFS= read -r line; do printf '    %s\n' "${line}" >&2; done <<<"${1}"
}
indent_file() { sed 's/^/    /' "${1}" >&2; }

make_tmp() {
  if [[ -z "${tmp}" ]]; then tmp=$(mktemp -d "${TMPDIR:-/tmp}/check.XXXXXX"); fi
}

tool() { "${root}/scripts/tools.sh" path "${1}"; }

install_tools() {
  local t
  for t in "${TOOLS[@]}"; do "${root}/scripts/tools.sh" install "${t}" >/dev/null; done
}

# ensure_go: puts the toolchain go.mod pins first on PATH and fails on any other.
ensure_go() {
  local want goroot have
  want=$(awk '$1 == "toolchain" { print $2 }' go.mod)
  [[ -n "${want}" ]] || die "go.mod has no toolchain line"
  command -v go >/dev/null 2>&1 || die "go is not on PATH"
  goroot=$(GOTOOLCHAIN="${want}" go env GOROOT)
  PATH="${goroot}/bin:${PATH}"
  export PATH GOTOOLCHAIN=local GOWORK=off
  unset GOFLAGS
  have=$(go env GOVERSION)
  [[ "${have}" = "${want}" ]] || die "go is ${have}; go.mod pins ${want}"
}

# visible_files [pathspec...]: tracked and untracked files that git does not
# ignore and that exist on disk, one per line.
visible_files() {
  local f
  git ls-files -co --exclude-standard -- "$@" | sort -u | while IFS= read -r f; do
    if [[ -f "${f}" ]]; then printf '%s\n' "${f}"; fi
  done
}

# load_files [pathspec...]: sets the array files to visible_files' output.
load_files() {
  local f
  files=()
  visible_files "$@" >"${tmp}/file-list"
  while IFS= read -r f; do files+=("${f}"); done <"${tmp}/file-list"
}

# require_sandbox: on macOS sets HERMETIC to the sandbox. The engine ports stay
# closed where loopback stays open under the full profile; where the full
# profile closes all of loopback (issue 177) they open, and a warning names them. The
# tests read CT_SANDBOX_ENGINE_PORTS (closed or open).
require_sandbox() {
  local rc=0
  [[ "${os}" = Darwin ]] || return 0
  command -v sandbox-exec >/dev/null 2>&1 || die "sandbox-exec is missing; go test on macOS runs only inside it"
  [[ -x /usr/bin/perl ]] || die "/usr/bin/perl is missing; the sandbox's loopback probe needs it"
  sandbox-exec -p "${SANDBOX_PROFILE}${SANDBOX_ENGINE_DENY}" /usr/bin/perl -e "${SANDBOX_LOOPBACK_PROBE}" || rc=$?
  case "${rc}" in
    0) HERMETIC=(sandbox-exec -p "${SANDBOX_PROFILE}${SANDBOX_ENGINE_DENY}" env GOPROXY=off CT_SANDBOX_ENGINE_PORTS=closed) ;;
    1)
      echo "check.sh ${stage}: warning: this macOS closes all of loopback under a port rule (issue 177);" \
        "tests run with Ollama (11434) and LM Studio (1234) reachable" >&2
      HERMETIC=(sandbox-exec -p "${SANDBOX_PROFILE}" env GOPROXY=off CT_SANDBOX_ENGINE_PORTS=open)
      ;;
    *) die "the sandbox's loopback probe could not listen on 127.0.0.1 (exit ${rc})" ;;
  esac
}

# --- default stages -------------------------------------------------------

stage_fmt() {
  local gl out
  gl=$(tool golangci-lint)
  load_files '*.go'
  if [[ "${#files[@]}" -gt 0 ]]; then
    if ! out=$(gofmt -l "${files[@]}" 2>&1); then
      problem "gofmt failed:"
      indent "${out}"
    elif [[ -n "${out}" ]]; then
      problem "gofmt would reformat:"
      indent "${out}"
    fi
  fi
  if ! out=$("${gl}" fmt --config .golangci.yml --diff 2>&1); then
    problem "gofmt or goimports would change these files:"
    indent "${out}"
  fi
}

stage_hygiene() {
  local mod out hooks re rc=0 cr=$'\r'
  for mod in . tools; do
    if ! out=$(go -C "${mod}" mod tidy -diff 2>&1); then
      problem "go mod tidy would change ${mod}/go.mod or go.sum:"
      indent "${out}"
    fi
    if ! out=$(go -C "${mod}" mod verify 2>&1); then
      problem "go mod verify failed in ${mod}:"
      indent "${out}"
    fi
  done

  if [[ "${GITHUB_ACTIONS:-}" != true && "${CI:-}" != true ]]; then
    hooks=$(git config --get core.hooksPath || true)
    if [[ "${hooks}" != .githooks ]]; then
      problem "git config core.hooksPath is '${hooks}'; want .githooks (run ./check.sh setup)"
    fi
  fi

  # Every //nolint names its linters and gives a reason: //nolint:errcheck // why.
  load_files '*.go'
  out=$(grep -n -E '//[[:space:]]*nolint' /dev/null ${files[@]+"${files[@]}"} |
    grep -v -E '//nolint:[a-z0-9_-]+(,[a-z0-9_-]+)* // [^[:space:]]' || true)
  if [[ -n "${out}" ]]; then
    problem "nolint directives without a linter and a reason (//nolint:<linter> // <reason>):"
    indent "${out}"
  fi

  # Every shellcheck disable directive gives a reason on its line or the comment line above.
  load_files '*.sh' '.githooks/*'
  out=$(awk '
    FNR == 1 { prev = "" }
    /^[[:space:]]*#[[:space:]]*shellcheck[[:space:]]+disable=/ {
      same = ($0 ~ /disable=[^[:space:]]+[[:space:]]+#[[:space:]]*[^[:space:]]/)
      above = (prev ~ /^[[:space:]]*#/ && prev !~ /^#!/ && prev !~ /shellcheck[[:space:]]+disable=/)
      if (!same && !above) printf "%s:%d: %s\n", FILENAME, FNR, $0
    }
    { prev = $0 }' /dev/null ${files[@]+"${files[@]}"})
  if [[ -n "${out}" ]]; then
    problem "shellcheck directives without a reason:"
    indent "${out}"
  fi

  # A text file keeps none of a merge conflict's markers: a line that starts with seven <, |,
  # = or >, as git writes them, with LF or CRLF line endings. A grep error fails the stage.
  load_files
  re="^(<{7}( |${cr}?\$)|[|]{7}( |${cr}?\$)|={7}${cr}?\$|>{7}( |${cr}?\$))"
  out=$(grep -n -I -E -e "${re}" -- /dev/null ${files[@]+"${files[@]}"} 2>&1) || rc=$?
  if [[ "${rc}" -eq 0 ]]; then
    problem "merge conflict markers left in the tree:"
    indent "${out}"
  elif [[ "${rc}" -ne 1 ]]; then
    problem "conflict-marker scan failed (grep exit ${rc}):"
    indent "${out}"
  fi
}

stage_lint() {
  local gl sc al
  gl=$(tool golangci-lint)
  sc=$(tool shellcheck)
  al=$(tool actionlint)
  : >"${tmp}/raw"
  lint_go "${gl}"
  lint_shell "${sc}"
  lint_report
  lint_workflows "${al}" "${sc}"
}

# LINT_RUNS: golangci-lint runs once per module and target: <module dir>:<GOOS>/<GOARCH>, on
# ./..., or with :agent after it on ct-agent's packages alone (agent_packages).
LINT_RUNS=(.:darwin/arm64 .:linux/amd64 tools:darwin/arm64 tools:linux/amd64 .:windows/amd64:agent)

# agent_packages GOOS GOARCH: ct-agent and the packages of this module it imports on GOOS, as
# ./relative paths, one per line. When go list fails it prints ./cmd/ct-agent alone, and the
# build of ct-agent reports the cause.
agent_packages() {
  local mod=github.com/past5/communitytokens.org list
  list=$(GOOS=${1} GOARCH=${2} go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./cmd/ct-agent 2>/dev/null) || list=
  list=$(sed -n "s#^${mod}\(/.*\)\{0,1\}\$#.\1#p" <<<"${list}")
  if [[ -z "${list}" ]]; then list=./cmd/ct-agent; fi
  printf '%s\n' "${list}"
}

# lint_go: golangci-lint for each of LINT_RUNS, in parallel; findings go to
# ${tmp}/raw with paths from the repository root.
lint_go() {
  local gl=${1} out run mod target rest p i rc pids=() pkgs=()
  # The config file decides; no environment override may change the run.
  out=$(compgen -e)
  while IFS= read -r out; do
    case "${out}" in GOLANGCI_*) unset "${out}" ;; *) ;; esac
  done <<<"${out}"
  export GOPACKAGESDRIVER=off

  if ! out=$("${gl}" config verify --config .golangci.yml 2>&1); then
    problem "golangci-lint config verify failed:"
    indent "${out}"
    return 0
  fi

  for i in "${!LINT_RUNS[@]}"; do
    run=${LINT_RUNS[${i}]}
    mod=${run%%:*}
    rest=${run#*:}
    target=${rest%%:*}
    pkgs=(./...)
    if [[ "${rest}" = *:agent ]]; then
      out=$(cd "${mod}" && agent_packages "${target%/*}" "${target#*/}")
      pkgs=()
      while IFS= read -r p; do pkgs+=("${p}"); done <<<"${out}"
    fi
    (cd "${mod}" && GOOS=${target%/*} GOARCH=${target#*/} "${gl}" run "${GOLANGCI_RUN_FLAGS[@]}" "${pkgs[@]}") \
      >"${tmp}/lint-${i}.out" 2>"${tmp}/lint-${i}.err" &
    pids+=("$!")
  done
  for i in "${!LINT_RUNS[@]}"; do
    run=${LINT_RUNS[${i}]}
    mod=${run%%:*}
    rc=0
    wait "${pids[${i}]}" || rc=$?
    # Exit 1 means findings; anything else means golangci-lint did not finish.
    target=${run#*:}
    target=${target%%:*}
    if [[ "${rc}" -ne 0 && "${rc}" -ne 1 ]]; then
      problem "golangci-lint failed in ${mod} for ${target} (exit ${rc}):"
      indent_file "${tmp}/lint-${i}.err"
      indent_file "${tmp}/lint-${i}.out"
    fi
    out=$(grep -v -E "${GO_FINDING_RE}" "${tmp}/lint-${i}.out" | grep -v '^$' || true)
    if [[ -n "${out}" ]]; then
      problem "golangci-lint printed lines that are not findings in ${mod} for ${target}:"
      indent "${out}"
    fi
    # Paths are relative to the module; the tools module's gain its folder.
    grep -E "${GO_FINDING_RE}" "${tmp}/lint-${i}.out" |
      if [[ "${mod}" = . ]]; then cat; else sed "s#^#${mod}/#"; fi >>"${tmp}/found" || true
  done
  # The two platforms report a shared file's findings twice; keep one.
  if [[ -f "${tmp}/found" ]]; then sort -u "${tmp}/found" >>"${tmp}/raw"; fi
}

# lint_shell: shellcheck on every shell script; findings go to ${tmp}/raw.
lint_shell() {
  local sc=${1} out rc=0
  unset SHELLCHECK_OPTS
  load_files '*.sh' '.githooks/*'
  if [[ "${#files[@]}" -eq 0 ]]; then return 0; fi
  "${sc}" --norc --enable=all --severity=style --external-sources --format=gcc "${files[@]}" \
    >"${tmp}/shellcheck.out" 2>&1 || rc=$?
  # Exit 1 means findings; anything else means shellcheck did not finish.
  if [[ "${rc}" -ne 0 && "${rc}" -ne 1 ]]; then
    problem "shellcheck failed (exit ${rc}):"
    indent_file "${tmp}/shellcheck.out"
    return 0
  fi
  out=$(grep -v -E "${SH_FINDING_RE}" "${tmp}/shellcheck.out" | grep -v '^$' || true)
  if [[ -n "${out}" ]]; then
    problem "shellcheck printed lines that are not findings:"
    indent "${out}"
  fi
  grep -E "${SH_FINDING_RE}" "${tmp}/shellcheck.out" >>"${tmp}/raw" || true
}

# lint_report: every golangci-lint and shellcheck finding fails the stage. A
# finding is fixed in the code; a //nolint or # shellcheck disable= names its
# rule and gives a reason (hygiene checks the reason is there).
lint_report() {
  local total
  total=$(wc -l <"${tmp}/raw" | tr -d ' ')
  if [[ "${total}" -gt 0 ]]; then
    problem "${total} golangci-lint and shellcheck findings; fix each in the code:"
    indent_file "${tmp}/raw"
  else
    echo "check.sh lint: no golangci-lint or shellcheck findings"
  fi
}

lint_workflows() {
  local al=${1} sc=${2} out
  load_files '.github/workflows/*.yml' '.github/workflows/*.yaml'
  if [[ "${#files[@]}" -gt 0 ]]; then
    if ! out=$("${al}" -no-color -oneline -shellcheck="${sc}" -pyflakes= "${files[@]}" 2>&1); then
      problem "actionlint:"
      indent "${out}"
    fi
  fi
  # Every uses: names a GitHub-owned action (actions/ or github/) pinned to a
  # 40-character commit SHA with its version in a comment, or a local ./ action.
  load_files '.github/*.yml' '.github/*.yaml'
  if [[ "${#files[@]}" -eq 0 ]]; then return 0; fi
  out=$(awk '
    /^[[:space:]]*(-[[:space:]]+)?uses:/ {
      line = $0
      sub(/^[[:space:]]*(-[[:space:]]+)?uses:[[:space:]]*/, "", line)
      ref = line
      sub(/[[:space:]].*$/, "", ref)
      gsub(/["\047]/, "", ref)
      if (ref ~ /^\.\//) next
      at = index(ref, "@")
      name = (at > 0) ? substr(ref, 1, at - 1) : ref
      sha = (at > 0) ? substr(ref, at + 1) : ""
      if (name !~ /^(actions|github)\/[A-Za-z0-9._-]+(\/[A-Za-z0-9._\/-]+)?$/) {
        printf "%s:%d: %s is not a GitHub-owned action (actions/ or github/)\n", FILENAME, FNR, ref
      } else if (length(sha) != 40 || sha !~ /^[0-9a-f]+$/) {
        printf "%s:%d: %s is not pinned to a 40-character commit SHA\n", FILENAME, FNR, ref
      } else if (line !~ /[[:space:]]#[[:space:]]*[^[:space:]]/) {
        printf "%s:%d: %s needs its version in a comment (# vX.Y.Z)\n", FILENAME, FNR, ref
      }
    }' "${files[@]}")
  if [[ -n "${out}" ]]; then
    problem "action references:"
    indent "${out}"
  fi
}

stage_types() {
  local target goos goarch mod out
  for mod in . tools; do
    for target in "${TARGETS[@]}"; do
      goos=${target%/*}
      goarch=${target#*/}
      if ! out=$(CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" go -C "${mod}" build -o /dev/null ./... 2>&1); then
        problem "go build failed in ${mod} for ${target}:"
        indent "${out}"
      fi
      if ! out=$(CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" go -C "${mod}" vet ./... 2>&1); then
        problem "go vet failed in ${mod} for ${target}:"
        indent "${out}"
      fi
    done
  done
  local p pkgs=()
  for target in "${AGENT_TARGETS[@]}"; do
    goos=${target%/*}
    goarch=${target#*/}
    if ! out=$(CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" go build -o /dev/null ./cmd/ct-agent 2>&1); then
      problem "go build failed in . for ${target}:"
      indent "${out}"
      continue
    fi
    out=$(agent_packages "${goos}" "${goarch}")
    pkgs=()
    while IFS= read -r p; do pkgs+=("${p}"); done <<<"${out}"
    if ! out=$(CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" go vet "${pkgs[@]}" 2>&1); then
      problem "go vet failed in . for ${target}:"
      indent "${out}"
    fi
  done
}

stage_test() {
  local floor total rc=0
  floor=$(grep -v -E '^[[:space:]]*(#|$)' scripts/coverage-floor | head -n 1 || true)
  [[ "${floor}" =~ ^[0-9]+(\.[0-9]+)?$ ]] || die "scripts/coverage-floor holds no number"
  require_sandbox
  "${HERMETIC[@]}" go test -race -shuffle=on -count=1 -timeout=480s -coverprofile="${tmp}/cover.out" ./... || rc=$?
  if [[ "${rc}" -ne 0 ]]; then
    problem "go test failed (exit ${rc})"
    return 0
  fi
  # The tools module (tools/cmd/guard) is a separate module; ./... above skips it.
  if ! "${HERMETIC[@]}" go -C tools test -race -shuffle=on -count=1 -timeout=480s ./...; then
    problem "go test failed in the tools module"
    return 0
  fi
  total=$(go tool cover -func="${tmp}/cover.out" | awk '$1 == "total:" { sub(/%$/, "", $NF); print $NF }')
  if ! awk -v t="${total}" -v f="${floor}" 'BEGIN { exit !(t + 0 >= f + 0) }'; then
    problem "total coverage ${total}% is below the floor of ${floor}% in scripts/coverage-floor"
  else
    echo "check.sh test: total coverage ${total}% (floor ${floor}%)"
  fi
}

stage_secrets() {
  local gk base scope="every commit reachable from HEAD" out
  gk=$(tool gitleaks)
  secret_fixtures "${gk}"

  # CI scans every commit reachable from HEAD on every run: on a push straight
  # to main, origin/main is the pushed commit and a range from it would hold
  # nothing. Other branches belong to the nightly's secrets-history stage, so
  # one branch's finding does not fail every branch. The laptop scans the
  # commits since origin/main, or every commit without it.
  set -- --log-opts=HEAD
  if [[ "${CI:-}" != true ]]; then
    if git rev-parse -q --verify origin/main >/dev/null; then
      base=$(git merge-base origin/main HEAD)
      set -- --log-opts="${base}..HEAD"
      scope="commits since ${base:0:12}"
    else
      set --
      scope="every commit"
    fi
  fi
  if ! out=$("${gk}" git "${GITLEAKS_FLAGS[@]}" "$@" . 2>&1); then
    problem "gitleaks found secrets in ${scope}:"
    indent "${out}"
  fi
  if ! out=$("${gk}" git "${GITLEAKS_FLAGS[@]}" --pre-commit --staged . 2>&1); then
    problem "gitleaks found secrets in staged changes:"
    indent "${out}"
  fi

  # The work tree as git sees it: tracked and untracked files, ignored ones left out.
  mkdir -p "${tmp}/tree"
  visible_files >"${tmp}/files"
  # COPYFILE_DISABLE keeps macOS tar from adding AppleDouble ._ files.
  COPYFILE_DISABLE=1 tar -cf - -T "${tmp}/files" | tar -xf - -C "${tmp}/tree"
  if ! out=$(cd "${tmp}/tree" && "${gk}" dir "${GITLEAKS_FLAGS[@]}" . 2>&1); then
    problem "gitleaks found secrets in the work tree:"
    indent "${out}"
  fi
}

# stage_secrets_history: gitleaks on every commit of every branch and tag the
# clone holds; in CI, a checkout with fetch-depth 0 fetches them all.
stage_secrets_history() {
  local gk out
  gk=$(tool gitleaks)
  if ! out=$("${gk}" git "${GITLEAKS_FLAGS[@]}" --log-opts=--all . 2>&1); then
    problem "gitleaks found secrets on a branch or tag:"
    indent "${out}"
  fi
}

# secret_fixtures <gitleaks>: every fixture in testdata/secrets/ is listed in
# SECRET_FIXTURES, every listed fixture exists, and each one, copied outside the
# path allowlist, fires its rule. A rule edit that stops a rule firing fails here.
secret_fixtures() {
  local gk=${1} f pair fixture rule listed rc n=0
  for f in testdata/secrets/* testdata/secrets/.[!.]*; do
    if [[ ! -e "${f}" ]]; then continue; fi
    listed=no
    for pair in "${SECRET_FIXTURES[@]}"; do
      if [[ "${pair%%:*}" = "${f##*/}" ]]; then listed=yes; fi
    done
    if [[ "${listed}" = no ]]; then problem "${f} is not listed in SECRET_FIXTURES in check.sh"; fi
  done
  for pair in "${SECRET_FIXTURES[@]}"; do
    fixture=${pair%%:*}
    rule=${pair#*:}
    n=$((n + 1))
    if [[ ! -f "testdata/secrets/${fixture}" ]]; then
      problem "testdata/secrets/${fixture} is missing; it proves rule ${rule}"
      continue
    fi
    mkdir -p "${tmp}/fixture-${n}"
    cp "testdata/secrets/${fixture}" "${tmp}/fixture-${n}/${fixture}"
    rc=0
    "${gk}" dir --config "${root}/.gitleaks.toml" --no-banner --no-color --log-level error \
      --ignore-gitleaks-allow --exit-code 1 --report-format json \
      --report-path "${tmp}/fixture-${n}.json" "${tmp}/fixture-${n}" >/dev/null 2>&1 || rc=$?
    if [[ "${rc}" -ne 1 ]] || ! grep -q -E "\"RuleID\": *\"${rule}\"" "${tmp}/fixture-${n}.json"; then
      problem "rule ${rule} does not fire on testdata/secrets/${fixture} (gitleaks exit ${rc})"
    fi
  done
}

stage_vulns() {
  local gv mod
  gv=$(tool govulncheck)
  for mod in . tools; do
    (cd "${mod}" && "${gv}" ./...) || problem "govulncheck reported vulnerabilities in ${mod}, or failed"
  done
}

# --- other stages ---------------------------------------------------------

stage_budget() {
  local i t0 t1 secs rc
  for i in 1 2; do
    rc=0
    t0=$(date +%s)
    "${root}/check.sh" default >"${tmp}/run-${i}.log" 2>&1 </dev/null || rc=$?
    t1=$(date +%s)
    secs=$((t1 - t0))
    if [[ "${i}" -eq 1 ]]; then
      echo "check.sh budget: warm-up run ${secs} s (exit ${rc})"
      continue
    fi
    echo "check.sh budget: timed run ${secs} s (exit ${rc}; budget ${BUDGET_SECONDS} s)"
    if [[ "${rc}" -ne 0 ]]; then
      problem "the timed run of ./check.sh failed:"
      indent_file "${tmp}/run-2.log"
    fi
    if [[ "${secs}" -gt "${BUDGET_SECONDS}" ]]; then
      problem "the timed run took ${secs} s; the budget is ${BUDGET_SECONDS} s"
    fi
  done
}

stage_precommit() {
  local gk out f
  gk=$(tool gitleaks)
  if ! out=$("${gk}" git "${GITLEAKS_FLAGS[@]}" --pre-commit --staged . 2>&1); then
    problem "gitleaks found secrets in staged changes:"
    indent "${out}"
  fi
  git diff --cached --name-only --diff-filter=ACMR -- '*.go' >"${tmp}/staged-go"
  while IFS= read -r f; do
    if ! out=$(git show ":${f}" | gofmt -l 2>&1); then
      problem "gofmt cannot parse the staged ${f}:"
      indent "${out}"
    elif [[ -n "${out}" ]]; then
      problem "the staged ${f} is not gofmt-formatted"
    fi
  done <"${tmp}/staged-go"
}

stage_commit_msg() {
  local file=${1} gk msg subject re out
  [[ -f "${file}" ]] || die "no such file: ${file}"
  gk=$(tool gitleaks)
  # Git strips comment lines and everything below the scissors line after this hook.
  msg=$(sed -e '/^# -* >8 -*$/,$d' -e '/^#/d' "${file}")
  subject=$(awk 'NF { print; exit }' <<<"${msg}")
  re="^(${COMMIT_TYPES})(\([a-z0-9-]+\))?: [^[:space:]]"
  # Git's own merge and revert subjects pass as written: a merge of build/demo
  # or a revert must not need --no-verify.
  case "${subject}" in
    "Merge "* | "Revert \""*) ;;
    *)
      if [[ ! "${subject}" =~ ${re} ]]; then
        problem "subject '${subject}' does not match <type>(<scope>)?: <summary> with type in ${COMMIT_TYPES//|/, }"
      fi
      if [[ "${#subject}" -gt 72 ]]; then
        problem "subject is ${#subject} characters; the limit is 72"
      fi
      ;;
  esac
  if grep -q -i -E '^[[:space:]]*co-authored-by:' <<<"${msg}"; then
    problem "remove the Co-Authored-By line"
  fi
  if grep -q -i -E '^[^[:alnum:]]*generated with|claude\.ai/code' <<<"${msg}"; then
    problem "remove the generated-with line or session link"
  fi
  if ! out=$("${gk}" stdin "${GITLEAKS_FLAGS[@]}" <<<"${msg}" 2>&1); then
    problem "gitleaks found a secret in the message:"
    indent "${out}"
  fi
}

stage_setup() {
  git config core.hooksPath .githooks
  install_tools
  echo "check.sh setup: core.hooksPath is .githooks; tools installed under .tools/"
}

stage_selftest() {
  local f rc
  load_files 'scripts/test/*.sh'
  if [[ "${#files[@]}" -eq 0 ]]; then
    problem "no scripts in scripts/test/"
    return 0
  fi
  for f in "${files[@]}"; do
    echo "check.sh selftest: ${f}"
    rc=0
    "${root}/${f}" </dev/null || rc=$?
    if [[ "${rc}" -ne 0 ]]; then problem "${f} failed (exit ${rc})"; fi
  done
}

stage_integration() {
  if [[ ! -d test/integration ]]; then
    problem "test/integration/ does not exist yet"
    return 0
  fi
  require_sandbox
  "${HERMETIC[@]}" go test -race -count=1 -timeout=300s ./test/integration/ || problem "integration tests failed"
}

# stage_browser: the browser walks, which start headless Chrome. Screenshots go to dist/screenshots/.
stage_browser() {
  require_sandbox
  "${HERMETIC[@]}" CT_BROWSER=1 go test -count=1 -timeout=1200s ./test/browser/ || problem "browser tests failed"
}

stage_engine() {
  local version rc=0 n
  if [[ ! -d test/integration ]]; then
    problem "test/integration/ does not exist yet"
    return 0
  fi
  version=$(curl -fsS --max-time 5 http://127.0.0.1:11434/api/version |
    sed -n 's/.*"version":"\([^"]*\)".*/\1/p' || true)
  if ! awk -v have="${version}" -v want="${OLLAMA_MIN}" 'BEGIN {
      n = split(have, h, "."); split(want, w, ".")
      if (n < 3) exit 1
      for (i = 1; i <= 3; i++) { if (h[i] + 0 > w[i] + 0) exit 0; if (h[i] + 0 < w[i] + 0) exit 1 }
      exit 0 }'; then
    problem "Ollama ${OLLAMA_MIN} or later must answer on 127.0.0.1:11434 (found '${version}')"
    return 0
  fi
  echo "check.sh engine: Ollama ${version}"
  CT_REAL_ENGINE=1 go test -count=1 -timeout=600s -v -run "${CT_ENGINE_RUN:-.}" ./test/integration/ 2>&1 |
    tee "${tmp}/engine.out" || rc=$?
  if [[ "${rc}" -ne 0 ]]; then
    problem "engine tests failed"
    return 0
  fi
  # go test passes when -run matches nothing; a pass here must mean the engine answered a test.
  n=$(grep -c -E "^ *--- PASS: ${ENGINE_TEST}/" "${tmp}/engine.out" || true)
  if [[ "${n}" -eq 0 ]]; then
    problem "no engine test ran: CT_ENGINE_RUN='${CT_ENGINE_RUN:-.}' matched no ${ENGINE_TEST} model"
  else
    echo "check.sh engine: ${n} ${ENGINE_TEST} models passed"
  fi
}

stage_fuzz() {
  local pkg fuzz n=0
  require_sandbox
  go test -list '^Fuzz' ./... |
    awk '/^Fuzz/ { names[n++] = $1; next } /^ok/ { for (i = 0; i < n; i++) print $2, names[i]; n = 0 }' \
      >"${tmp}/fuzz"
  while read -r pkg fuzz; do
    n=$((n + 1))
    echo "check.sh fuzz: ${pkg} ${fuzz} for ${FUZZTIME:-20s}"
    "${HERMETIC[@]}" go test -run '^$' -fuzz "^${fuzz}\$" -fuzztime "${FUZZTIME:-20s}" "${pkg}" </dev/null ||
      problem "${fuzz} in ${pkg} failed"
  done <"${tmp}/fuzz"
  if [[ "${n}" -eq 0 ]]; then problem "no Fuzz targets found"; fi
}

stage_soak() {
  require_sandbox
  "${HERMETIC[@]}" go test -race -shuffle=on -count=20 -timeout=25m ./internal/gateway/ || problem "soak failed"
}

# stage_vulns_binary: every main package of the root module, built for each
# target as a release builds it (CGO_ENABLED=0, -trimpath), then govulncheck
# in binary mode on each binary. No main package to build is a failure.
stage_vulns_binary() {
  local gv target goos goarch pkg name out n=0
  gv=$(tool govulncheck)
  if ! go list -f '{{if eq .Name "main"}}{{.ImportPath}}{{end}}' ./... >"${tmp}/packages" 2>"${tmp}/list.err"; then
    problem "go list failed:"
    indent_file "${tmp}/list.err"
    return 0
  fi
  grep -v '^$' "${tmp}/packages" >"${tmp}/mains" || true
  if [[ ! -s "${tmp}/mains" ]]; then
    problem "no main packages to build"
    return 0
  fi
  mkdir -p "${tmp}/bin"
  for target in "${TARGETS[@]}"; do
    goos=${target%/*}
    goarch=${target#*/}
    while IFS= read -r pkg; do
      name=${pkg##*/}
      if ! out=$(CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" go build -trimpath \
        -o "${tmp}/bin/${name}-${goos}-${goarch}" "${pkg}" 2>&1); then
        problem "go build failed for ${pkg} on ${target}:"
        indent "${out}"
        continue
      fi
      n=$((n + 1))
      echo "check.sh vulns-binary: ${name} ${target}"
      "${gv}" -mode=binary "${tmp}/bin/${name}-${goos}-${goarch}" </dev/null ||
        problem "govulncheck reported vulnerabilities in ${name} for ${target}, or failed"
    done <"${tmp}/mains"
  done
  echo "check.sh vulns-binary: ${n} binaries scanned"
}

# smoke_get <url> <type>: GETs the URL (curl checks the certificate chain and
# name) and records a problem unless it answers 200 with a content type
# starting with <type> (any type when empty). The body lands in ${tmp}/body;
# smoke_ok says whether every check passed.
smoke_get() {
  local url=${1} want=${2} out code type
  smoke_ok=no
  : >"${tmp}/body"
  if ! out=$(curl --silent --show-error --proto '=https' --max-time 20 --retry 2 \
    --output "${tmp}/body" --write-out '%{http_code} %{content_type}' "${url}" 2>"${tmp}/curl.err"); then
    problem "GET ${url} failed:"
    indent_file "${tmp}/curl.err"
    return 0
  fi
  read -r code type <<<"${out}"
  echo "check.sh smoke: GET ${url}: ${code} ${type}"
  if [[ "${code}" != 200 ]]; then
    problem "GET ${url} answered ${code}; want 200"
  elif [[ -n "${want}" && "${type}" != "${want}"* ]]; then
    problem "GET ${url} answered ${type:-no content type}; want ${want}"
  else
    smoke_ok=yes
  fi
}

# stage_smoke: read-only probes of the live site; it sends GETs and a TLS
# handshake, nothing else.
stage_smoke() {
  local base=${CT_BASE:-https://communitytokens.org} hostport host port=443 out deadline jq
  [[ "${base}" =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?$ ]] ||
    die "CT_BASE must be https://<host>[:<port>] with no path (got '${base}')"
  jq=$(tool jq) # the smoke stage reads JSON with the pinned jq
  command -v openssl >/dev/null 2>&1 || die "openssl is missing; the smoke stage reads the certificate with it"
  hostport=${base#https://}
  host=${hostport%:*}
  if [[ "${hostport}" == *:* ]]; then port=${hostport##*:}; fi

  # The TLS handshake gets SMOKE_TLS_SECONDS, so a stalled server fails the
  # stage: GNU timeout where it exists (Linux CI), else perl's alarm, which
  # survives the exec (macOS ships no timeout).
  if command -v timeout >/dev/null 2>&1; then
    deadline=(timeout "${SMOKE_TLS_SECONDS}")
  else
    # shellcheck disable=SC2016 # the single-quoted text is a perl program
    deadline=(perl -e 'alarm shift @ARGV; exec { $ARGV[0] } @ARGV or die "exec $ARGV[0]: $!\n"' "${SMOKE_TLS_SECONDS}")
  fi

  smoke_get "${base}/" ""
  # The certificate the site serves stays valid for SMOKE_CERT_DAYS more days.
  if ! out=$("${deadline[@]}" openssl s_client -connect "${host}:${port}" \
    -servername "${host}" </dev/null 2>/dev/null |
    openssl x509 -noout -enddate -checkend $((SMOKE_CERT_DAYS * 86400)) 2>&1); then
    problem "the certificate of ${host}:${port} expires within ${SMOKE_CERT_DAYS} days, or could not be read:"
    indent "${out}"
  else
    echo "check.sh smoke: certificate ${out%%$'\n'*}, valid more than ${SMOKE_CERT_DAYS} days"
  fi

  smoke_get "${base}/api/boxes" application/json
  if [[ "${smoke_ok}" = yes ]] && ! out=$("${jq}" -e 'type == "array"' "${tmp}/body" 2>&1); then
    problem "GET ${base}/api/boxes answered a body that is not a JSON array:"
    indent "${out}"
  fi

  smoke_get "${base}/dashboard" ""
}

# stage_repo_settings: the repository settings against scripts/repo-settings.sh's
# wanted values. Its exit 3 means no drift but unreadable settings.
stage_repo_settings() {
  local rc=0
  "${root}/scripts/repo-settings.sh" check || rc=$?
  case "${rc}" in
    0) ;;
    3)
      if [[ "${REPO_SETTINGS_ALLOW_UNREADABLE:-}" = 1 ]]; then
        echo "check.sh repo-settings: this token cannot read every setting; no drift in the rest"
      else
        problem "some settings could not be read with this token"
      fi
      ;;
    *) problem "repository settings drifted or could not be read" ;;
  esac
}

# stage_changed_gates: prints gate=true when CI must run selftest for HEAD.
# On main selftest runs on every push. On any other branch it runs when the
# diff from the merge-base with origin/main touches a gate file: the whole
# branch counts, whatever an earlier run of it concluded. Renames count as a
# deletion and an addition, so a gate file moved out of its folder counts.
# Any doubt (no branch, no origin/main, a git or grep error) prints gate=true;
# the stage itself never fails.
stage_changed_gates() {
  local branch base rc=0 gate=true
  branch=$(git branch --show-current 2>/dev/null) || branch=""
  if [[ -z "${branch}" ]]; then
    echo "check.sh changed-gates: HEAD is on no branch; selftest runs"
  elif [[ "${branch}" = main ]]; then
    echo "check.sh changed-gates: on main, selftest runs on every push"
  elif ! base=$(git merge-base origin/main HEAD 2>/dev/null); then
    echo "check.sh changed-gates: no merge-base with origin/main; selftest runs"
  elif ! git diff --no-renames --name-only "${base}" HEAD >"${tmp}/changed" 2>"${tmp}/diff.err"; then
    echo "check.sh changed-gates: git diff failed; selftest runs"
  else
    grep -E "${GATE_FILES_RE}" "${tmp}/changed" >"${tmp}/gate-files" || rc=$?
    if [[ "${rc}" -eq 0 ]]; then
      echo "check.sh changed-gates: gate files changed on ${branch} since ${base:0:12}, its merge-base with origin/main:"
      sed 's/^/    /' "${tmp}/gate-files"
    elif [[ "${rc}" -eq 1 ]]; then
      gate=false
      echo "check.sh changed-gates: no gate file changed on ${branch} since ${base:0:12}; selftest can be skipped"
    else
      echo "check.sh changed-gates: grep failed (exit ${rc}); selftest runs"
    fi
  fi
  echo "gate=${gate}"
}

# --- runner ---------------------------------------------------------------

# run_one <stage> [arg]: runs one stage in this process and exits with its result.
run_one() {
  local t0 t1
  stage=${1}
  make_tmp
  t0=$(date +%s)
  case "${stage}" in
    fmt) stage_fmt ;;
    hygiene) stage_hygiene ;;
    lint) stage_lint ;;
    types) stage_types ;;
    test) stage_test ;;
    secrets) stage_secrets ;;
    vulns) stage_vulns ;;
    budget) stage_budget ;;
    precommit) stage_precommit ;;
    commit-msg) stage_commit_msg "${2}" ;;
    setup) stage_setup ;;
    selftest) stage_selftest ;;
    integration) stage_integration ;;
    browser) stage_browser ;;
    engine) stage_engine ;;
    fuzz) stage_fuzz ;;
    soak) stage_soak ;;
    secrets-history) stage_secrets_history ;;
    vulns-binary) stage_vulns_binary ;;
    smoke) stage_smoke ;;
    repo-settings) stage_repo_settings ;;
    changed-gates) stage_changed_gates ;;
    *) usage ;;
  esac
  t1=$(date +%s)
  if [[ "${status}" -ne 0 ]]; then
    echo "check.sh ${stage}: failed ($((t1 - t0)) s)" >&2
    exit 1
  fi
  echo "check.sh ${stage}: ok ($((t1 - t0)) s)"
}

# run_logged <stage>: runs a stage in a child process, output to its log.
run_logged() {
  local t0 t1 rc=0
  t0=$(date +%s)
  "${root}/check.sh" "${1}" >"${tmp}/${1}.log" 2>&1 </dev/null || rc=$?
  t1=$(date +%s)
  echo "${rc} $((t1 - t0))" >"${tmp}/${1}.status"
}

# run_many <stage>...: installs the tools, runs the stages (in parallel unless
# CHECK_JOBS=1), prints PASS or FAIL per stage and the logs of failed stages.
run_many() {
  local s rc secs t0 t1 failed=() passed=0
  install_tools
  make_tmp
  t0=$(date +%s)
  for s in "$@"; do
    if [[ "${CHECK_JOBS:-}" = 1 ]]; then
      run_logged "${s}"
    else
      run_logged "${s}" &
    fi
  done
  wait
  t1=$(date +%s)
  for s in "$@"; do
    rc=1
    secs="?"
    if [[ -f "${tmp}/${s}.status" ]]; then read -r rc secs <"${tmp}/${s}.status"; fi
    if [[ "${rc}" -eq 0 ]]; then
      echo "PASS ${s} (${secs} s)"
      passed=$((passed + 1))
    else
      echo "FAIL ${s} (${secs} s)"
      failed+=("${s}")
    fi
  done
  if [[ "${#failed[@]}" -eq 0 ]]; then
    echo "check.sh: ${passed} stages passed in $((t1 - t0)) s (budget ${BUDGET_SECONDS} s)"
    return 0
  fi
  for s in "${failed[@]}"; do
    echo
    echo "--- ${s} log ---"
    cat "${tmp}/${s}.log"
  done
  echo
  echo "check.sh: failed: ${failed[*]}"
  exit 1
}

main() {
  local s stages=()
  if [[ $# -eq 0 ]]; then set -- default; fi
  if [[ "${1}" = commit-msg ]]; then
    [[ $# -eq 2 ]] || usage
    ensure_go
    run_one commit-msg "${2}"
    return 0
  fi
  # changed-gates reads git only, so it runs before ensure_go: CI's changes
  # job asks it without fetching a Go toolchain.
  if [[ "${1}" = changed-gates ]]; then
    [[ $# -eq 1 ]] || usage
    run_one changed-gates
    return 0
  fi
  for s in "$@"; do
    case " default ${DEFAULT_STAGES[*]} ${OTHER_STAGES[*]} " in
      *" ${s} "*) ;;
      *) usage ;;
    esac
    case "${s}" in
      default) stages+=("${DEFAULT_STAGES[@]}") ;;
      commit-msg) usage ;;
      *) stages+=("${s}") ;;
    esac
  done
  ensure_go
  if [[ "${#stages[@]}" -eq 1 ]]; then
    run_one "${stages[0]}"
  else
    run_many "${stages[@]}"
  fi
}

main "$@"
