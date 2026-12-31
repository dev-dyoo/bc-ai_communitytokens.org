#!/usr/bin/env bash
# Self-test for check.sh. Each case plants one defect in a throwaway copy of
# the work tree and asserts that the stage it targets fails on it; the clean
# copy passes every stage tested here.
#
# Usage: scripts/test/test_check.sh [case...]
# With arguments it runs only the named cases (function names without case_).
# The copy reuses the installed tools (its .tools links to this tree's, since
# check.sh ignores TOOLS_DIR) and the Go caches, so a warm run takes about two
# minutes. Commits inside the copy bypass the copy's own hooks on purpose:
# they plant secrets in a scratch history.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/test_check.XXXXXX")
repo="${work}/repo"
nohooks="${work}/nohooks"
out="${work}/out.txt"
case_name=setup
passed=0
rc=0

cleanup() { rm -rf "${work}"; }
trap cleanup EXIT

g() {
  git -C "${repo}" -c user.name=test_check -c user.email=test-check@example.invalid \
    -c commit.gpgsign=false -c core.hooksPath="${nohooks}" "$@"
}

fail_case() {
  echo "FAIL ${case_name}: $*"
  # A Go test that failed inside the copy: its lines and the shuffle seed, which the
  # tail below can cut off when the run logs a lot.
  grep -E -A 20 -e '^ *--- FAIL' "${out}" | sed 's/^/    /' || true
  grep -E -e '-test\.shuffle [0-9]+' "${out}" | sed 's/^/    /' || true
  echo "    (last 60 lines of the stage's output:)"
  sed 's/^/    /' "${out}" | tail -n 60
  exit 1
}

ok() {
  passed=$((passed + 1))
  echo "ok ${case_name}"
}

# run_check <stage...>: runs the copy's check.sh as on the laptop, output to
# ${out}, status to ${rc}. run_check_ci runs it as CI does (CI=true).
run_check() {
  rc=0
  (cd "${repo}" && env -u CI -u GITHUB_ACTIONS ./check.sh "$@") >"${out}" 2>&1 || rc=$?
}

run_check_ci() {
  rc=0
  (cd "${repo}" && env -u GITHUB_ACTIONS CI=true ./check.sh "$@") >"${out}" 2>&1 || rc=$?
}

must_pass() { [[ "${rc}" -eq 0 ]] || fail_case "expected exit 0, got ${rc}"; }
must_fail() { [[ "${rc}" -ne 0 ]] || fail_case "expected a failure, got exit 0"; }
must_show() { grep -q -F -- "${1}" "${out}" || fail_case "output lacks: ${1}"; }
must_lack() { if grep -q -F -- "${1}" "${out}"; then fail_case "output holds: ${1}"; fi; }

# ran_slim: the test stage ran on slim_copy's packages of both modules, and on none of the rest.
ran_slim() {
  must_show "communitytokens.org/internal/proto"
  must_lack "communitytokens.org/internal/gateway"
}

make_copy() {
  local f dir
  mkdir -p "${repo}" "${nohooks}"
  git -C "${root}" ls-files -z -co --exclude-standard >"${work}/files"
  while IFS= read -r -d '' f; do
    [[ -f "${root}/${f}" ]] || continue
    dir=.
    if [[ "${f}" == */* ]]; then dir=${f%/*}; fi
    mkdir -p "${repo}/${dir}"
    cp -p "${root}/${f}" "${repo}/${f}"
  done <"${work}/files"
  # check.sh installs and finds tools in .tools/ beside it; the link reuses this tree's. It is
  # committed with the copy, so reset_copy's clean leaves it alone.
  ln -s "${root}/.tools" "${repo}/.tools"
  g init -q -b main
  g add -A
  g commit -q -m "base"
  g tag base
}

reset_copy() {
  g reset -q --hard base
  g clean -qfdx
  g config core.hooksPath .githooks
  g update-ref refs/remotes/origin/main base
}

plant() { # plant <path>: writes stdin to <path> in the copy
  mkdir -p "${repo}/${1%/*}"
  cat >"${repo}/${1}"
}

# slim_copy: leaves internal/proto, the internal/plugin it imports and tools/cmd/guard as the
# copy's only Go packages, with a coverage floor they pass. The cases of the test stage ask what
# check.sh does with a run's result, and two small packages answer that as well as the whole tree
# with -race, which took each case over five minutes on CI. The test job runs the whole tree.
slim_copy() {
  find "${repo}" -name '*.go' ! -path "${repo}/internal/proto/*" ! -path "${repo}/internal/plugin/*" \
    ! -path "${repo}/tools/cmd/guard/*" -delete
  printf '1.0\n' >"${repo}/scripts/coverage-floor"
}

# --- runner ---------------------------------------------------------------

case_runner_reports_each_stage() {
  case_name=runner_reports_each_stage
  reset_copy
  printf 'package proto\n\nfunc plantedFmt( ) {\n}\n' | plant internal/proto/zz_planted.go
  run_check fmt hygiene
  must_fail
  must_show "PASS hygiene"
  must_show "FAIL fmt"
  must_show "zz_planted.go"
  ok
}

case_unknown_stage_exits_2() {
  case_name=unknown_stage_exits_2
  reset_copy
  run_check no-such-stage
  [[ "${rc}" -eq 2 ]] || fail_case "expected exit 2, got ${rc}"
  ok
}

# --- fmt ------------------------------------------------------------------

case_fmt_clean() {
  case_name=fmt_clean
  reset_copy
  run_check fmt
  must_pass
  ok
}

case_fmt_unformatted_file() {
  case_name=fmt_unformatted_file
  reset_copy
  printf 'package proto\n\nfunc plantedFmt( ) {\n}\n' | plant internal/proto/zz_planted.go
  run_check fmt
  must_fail
  must_show "zz_planted.go"
  ok
}

case_fmt_goimports_grouping() {
  case_name=fmt_goimports_grouping
  reset_copy
  printf 'package proto\n\nimport (\n\t"fmt"\n\t"github.com/coder/websocket"\n)\n\nvar (\n\t_ = fmt.Sprint\n\t_ websocket.MessageType\n)\n' | plant internal/proto/zz_planted.go
  run_check fmt
  must_fail
  must_show "zz_planted.go"
  ok
}

# sha256 <file>: the file's SHA-256, with whichever tool the system has.
sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "${1}" | cut -d' ' -f1; else shasum -a 256 "${1}" | cut -d' ' -f1; fi
}

# A caller's TOOLS_LOCK, TOOLS_DIR and TOOLS_PLATFORM (scripts/tools.sh's test hooks) never pick
# the binary a gate runs. They name a lock and a folder whose golangci-lint is a script that
# leaves a mark and exits 0, recorded as verified; fmt must run the pinned golangci-lint, find
# the import grouping and fail, and the script must never run.
case_tools_env_ignored() {
  case_name=tools_env_ignored
  local fake="${work}/fake-tools" ran="${work}/fake-ran" bin zero sum
  reset_copy
  rm -rf "${fake}" "${ran}"
  mkdir -p "${fake}/golangci-lint-0.0.0"
  bin="${fake}/golangci-lint-0.0.0/golangci-lint"
  printf '#!/bin/sh\n: >"%s"\n' "${ran}" >"${bin}"
  chmod 755 "${bin}"
  zero=0000000000000000000000000000000000000000000000000000000000000000
  printf 'golangci-lint 0.0.0 fake-platform %s https://example.invalid/fake.tar.gz\n' "${zero}" >"${fake}/tools.lock"
  sum=$(sha256 "${bin}")
  printf '%s %s golangci-lint\n' "${zero}" "${sum}" >"${fake}/golangci-lint-0.0.0/.verified"
  printf 'package proto\n\nimport (\n\t"fmt"\n\t"github.com/coder/websocket"\n)\n\nvar (\n\t_ = fmt.Sprint\n\t_ websocket.MessageType\n)\n' | plant internal/proto/zz_planted.go
  TOOLS_LOCK="${fake}/tools.lock" TOOLS_DIR="${fake}" TOOLS_PLATFORM=fake-platform run_check fmt
  must_fail
  must_show "zz_planted.go"
  [[ ! -e "${ran}" ]] || fail_case "check.sh ran the golangci-lint the caller's TOOLS_* named"
  ok
}

# --- hygiene --------------------------------------------------------------

case_hygiene_clean() {
  case_name=hygiene_clean
  reset_copy
  run_check hygiene
  must_pass
  ok
}

case_hygiene_nolint_without_reason() {
  case_name=hygiene_nolint_without_reason
  reset_copy
  printf 'package proto\n\nimport "os"\n\nfunc plantedNolint() {\n\tos.Remove("a") //nolint:errcheck\n\tos.Remove("b") //nolint\n}\n' | plant internal/proto/zz_planted.go
  run_check hygiene
  must_fail
  must_show "internal/proto/zz_planted.go:6"
  must_show "internal/proto/zz_planted.go:7"
  ok
}

case_hygiene_nolint_with_reason() {
  case_name=hygiene_nolint_with_reason
  reset_copy
  printf 'package proto\n\nimport "os"\n\nfunc plantedNolint() {\n\tos.Remove("a") //nolint:errcheck // planted: a reason is given\n}\n' | plant internal/proto/zz_planted.go
  run_check hygiene
  must_pass
  ok
}

unquoted_echo() {
  cat <<'EOF'
echo $1
EOF
}

case_hygiene_shellcheck_directive_without_reason() {
  case_name=hygiene_shellcheck_directive_without_reason
  reset_copy
  # The directive is built from fragments so this file passes its own hygiene scan.
  { printf '#!/usr/bin/env bash\nset -eu\n\n# shellcheck %s\n' disable=SC2086; unquoted_echo; } |
    plant scripts/planted.sh
  run_check hygiene
  must_fail
  must_show "scripts/planted.sh:4"
  ok
}

case_hygiene_conflict_markers() {
  case_name=hygiene_conflict_markers
  reset_copy
  printf '# Planted\n\n<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>> 1234567 (planted)\n' | plant docs/zz_planted.md
  run_check hygiene
  must_fail
  must_show "docs/zz_planted.md:3"
  must_show "docs/zz_planted.md:5"
  must_show "docs/zz_planted.md:7"
  ok
}

# A file whose name reads as a grep option leaves the scan as it is.
case_hygiene_conflict_markers_option_names() {
  case_name=hygiene_conflict_markers_option_names
  reset_copy
  printf 'quiet\n' >"${repo}/-q"
  printf '# Planted\n\n<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>> 1234567 (planted)\n' | plant docs/zz_planted.md
  run_check hygiene
  must_fail
  must_show "docs/zz_planted.md:3"
  must_show "docs/zz_planted.md:5"
  must_show "docs/zz_planted.md:7"
  reset_copy
  printf 'inverted\n' >"${repo}/-v"
  run_check hygiene
  must_pass
  ok
}

# A file grep cannot read fails the stage. Root reads every file, so the case needs another user.
case_hygiene_conflict_scan_error() {
  case_name=hygiene_conflict_scan_error
  reset_copy
  printf '# Planted\n' | plant docs/zz_planted.md
  chmod 000 "${repo}/docs/zz_planted.md"
  if [[ -r "${repo}/docs/zz_planted.md" ]]; then
    echo "skip ${case_name}: this user reads a file of mode 000"
    return 0
  fi
  run_check hygiene
  must_fail
  must_show "conflict-marker scan failed (grep exit 2)"
  must_show "docs/zz_planted.md"
  ok
}

# Markers in a file with CRLF line endings count too, with or without a label. A longer rule of =
# is no marker.
case_hygiene_conflict_markers_crlf() {
  case_name=hygiene_conflict_markers_crlf
  reset_copy
  printf '<<<<<<< HEAD\r\nours\r\n||||||| base\r\n=======\r\ntheirs\r\n>>>>>>> 1234567 (planted)\r\n' | plant docs/zz_labels.md
  printf '<<<<<<<\r\n|||||||\r\n=======\r\n>>>>>>>\r\n' | plant docs/zz_bare.md
  run_check hygiene
  must_fail
  must_show "docs/zz_labels.md:1"
  must_show "docs/zz_labels.md:3"
  must_show "docs/zz_labels.md:4"
  must_show "docs/zz_labels.md:6"
  must_show "docs/zz_bare.md:1"
  must_show "docs/zz_bare.md:2"
  must_show "docs/zz_bare.md:3"
  must_show "docs/zz_bare.md:4"
  reset_copy
  printf 'Title\r\n========\r\n\r\n======= text\r\n' | plant docs/zz_planted.md
  run_check hygiene
  must_pass
  ok
}

case_hygiene_hooks_path_unset() {
  case_name=hygiene_hooks_path_unset
  reset_copy
  g config --unset core.hooksPath
  run_check hygiene
  must_fail
  must_show "core.hooksPath"
  ok
}

# --- lint -----------------------------------------------------------------

case_lint_clean() {
  case_name=lint_clean
  reset_copy
  run_check lint
  must_pass
  ok
}

case_lint_new_go_finding() {
  case_name=lint_new_go_finding
  reset_copy
  printf 'package proto\n\nimport "os"\n\nfunc plantedLint() {\n\tos.Remove("x")\n}\n' | plant internal/proto/zz_planted.go
  run_check lint
  must_fail
  must_show "internal/proto/zz_planted.go:6"
  must_show "errcheck"
  ok
}

case_lint_tools_finding() {
  case_name=lint_tools_finding
  reset_copy
  # The tools module (the guard) is a module of its own; ./... at the root skips it.
  printf 'package main\n\nimport "os"\n\nfunc plantedLint() {\n\tos.Remove("x")\n}\n' | plant tools/cmd/guard/zz_planted.go
  run_check lint
  must_fail
  must_show "tools/cmd/guard/zz_planted.go:6"
  must_show "errcheck"
  ok
}

case_lint_windows_finding() {
  case_name=lint_windows_finding
  reset_copy
  # A file only Windows builds: the windows/amd64 run on ct-agent's packages finds it.
  printf 'package agent\n\nimport "os"\n\nfunc plantedLint() {\n\tos.Remove("x")\n}\n' | plant internal/agent/zz_planted_windows.go
  run_check lint
  must_fail
  must_show "internal/agent/zz_planted_windows.go:6"
  must_show "errcheck"
  ok
}

case_lint_nolint_without_reason() {
  case_name=lint_nolint_without_reason
  reset_copy
  printf 'package proto\n\nimport "os"\n\nfunc plantedNolint() {\n\tos.Remove("x") //nolint:errcheck\n}\n' | plant internal/proto/zz_planted.go
  run_check lint
  must_fail
  must_show "nolintlint"
  ok
}

case_lint_shellcheck_finding() {
  case_name=lint_shellcheck_finding
  reset_copy
  { printf '#!/usr/bin/env bash\nset -eu\n'; unquoted_echo; } | plant scripts/planted.sh
  run_check lint
  must_fail
  must_show "scripts/planted.sh"
  must_show "SC2086"
  ok
}

workflow() { # workflow <uses-line>
  printf 'name: planted\non: push\npermissions:\n  contents: read\njobs:\n  planted:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: %s\n' "${1}"
}

case_lint_unpinned_action() {
  case_name=lint_unpinned_action
  reset_copy
  workflow 'actions/checkout@v4' | plant .github/workflows/planted.yml
  run_check lint
  must_fail
  must_show "actions/checkout@v4"
  ok
}

case_lint_third_party_action() {
  case_name=lint_third_party_action
  reset_copy
  workflow 'docker/login-action@74a5d142397b4f367a81961eba4e8cd7edddf772 # v3.4.0' | plant .github/workflows/planted.yml
  run_check lint
  must_fail
  must_show "docker/login-action"
  ok
}

case_lint_pinned_action() {
  case_name=lint_pinned_action
  reset_copy
  workflow 'actions/checkout@11bd71901bbe5b1630ceea73d27597364c9af683 # v4.2.2' | plant .github/workflows/planted.yml
  run_check lint
  must_pass
  ok
}

# --- types ----------------------------------------------------------------

case_types_clean() {
  case_name=types_clean
  reset_copy
  run_check types
  must_pass
  ok
}

case_types_linux_only_error() {
  case_name=types_linux_only_error
  reset_copy
  printf 'package proto\n\nvar plantedLinux int = "x"\n' | plant internal/proto/zz_planted_linux.go
  run_check types
  must_fail
  must_show "zz_planted_linux.go"
  must_show "linux/amd64"
  ok
}

case_types_windows_error() {
  case_name=types_windows_error
  reset_copy
  printf 'package agent\n\nvar plantedWindows int = "x"\n' | plant internal/agent/zz_planted_windows.go
  run_check types
  must_fail
  must_show "zz_planted_windows.go"
  must_show "windows/amd64"
  must_show "windows/arm64"
  ok
}

case_types_tools_vet() {
  case_name=types_tools_vet
  reset_copy
  printf 'package main\n\nimport "fmt"\n\nfunc plantedVet() string {\n\treturn fmt.Sprintf("%%d", "x")\n}\n' |
    plant tools/cmd/guard/zz_planted.go
  run_check types
  must_fail
  must_show "go vet failed in tools"
  must_show "zz_planted.go"
  ok
}

# --- test -----------------------------------------------------------------

sandbox_probe() {
  cat <<'EOF'
package zzsandbox

import (
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestSandboxedNetwork(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on loopback: %v", err)
	}
	defer l.Close()
	c, err := net.DialTimeout("tcp", l.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatalf("dial own loopback listener: %v", err)
	}
	c.Close()
	refused := []string{"1.1.1.1:443"}
	switch ports := os.Getenv("CT_SANDBOX_ENGINE_PORTS"); ports {
	case "closed":
		refused = append(refused, "127.0.0.1:11434", "127.0.0.1:1234")
	case "open":
	default:
		t.Fatalf("CT_SANDBOX_ENGINE_PORTS is %q, want closed or open", ports)
	}
	for _, addr := range refused {
		c, err := net.DialTimeout("tcp", addr, 3*time.Second)
		if err == nil {
			c.Close()
		}
		if !errors.Is(err, syscall.EPERM) {
			t.Errorf("dial %s: %v, want EPERM from the sandbox", addr, err)
		}
	}
}
EOF
}

case_test_clean_and_sandboxed() {
  case_name=test_clean_and_sandboxed
  reset_copy
  slim_copy
  local os
  os=$(uname -s)
  if [[ "${os}" != Darwin ]]; then
    run_check test
    must_pass
    ran_slim
    ok
    return
  fi
  sandbox_probe | plant internal/zzsandbox/sandbox_test.go
  run_check test
  must_pass
  ran_slim
  must_show "internal/zzsandbox"
  # The engine ports open only with the warning that says so (issue 177).
  if grep -q -F "closes all of loopback" "${out}"; then must_show "11434"; fi
  # Control: the same probe outside the sandbox does not see EPERM, even with
  # the engine ports out of its list.
  rc=0
  (cd "${repo}" && CT_SANDBOX_ENGINE_PORTS=open go test -count=1 ./internal/zzsandbox/) >"${out}" 2>&1 || rc=$?
  [[ "${rc}" -ne 0 ]] || fail_case "the probe passed outside the sandbox, so it proves nothing"
  ok
}

case_test_failing_test() {
  case_name=test_failing_test
  reset_copy
  slim_copy
  printf 'package proto\n\nimport "testing"\n\nfunc TestPlantedFailure(t *testing.T) {\n\tt.Fatal("planted failure")\n}\n' | plant internal/proto/zz_planted_test.go
  run_check test
  must_fail
  ran_slim
  must_show "planted failure"
  ok
}

case_test_coverage_floor() {
  case_name=test_coverage_floor
  reset_copy
  slim_copy
  printf '100.0\n' >"${repo}/scripts/coverage-floor"
  run_check test
  must_fail
  ran_slim
  must_show "below the floor"
  ok
}

case_test_package_time_limit() {
  local runs
  case_name=test_package_time_limit
  reset_copy
  : >"${out}"
  # GitHub's runners differ: internal/gateway took 277 s on one and passed 480 s on a slower one, with its
  # tests still passing. The CI job ends after 20 minutes, so the limit stays below that. Both modules' runs
  # carry it.
  runs=$(grep -c -E 'go (-C tools )?test -race -shuffle=on -count=1 -timeout=720s ' "${repo}/check.sh" || true)
  [[ "${runs}" -eq 2 ]] || fail_case "check.sh test does not give each package 720 s in both modules"
  ok
}

case_test_keeps_live_variables_out() {
  case_name=test_keeps_live_variables_out
  reset_copy
  slim_copy
  # A caller's CT_LIVE would start the live walk against production; CT_REAL_ENGINE and
  # CT_BROWSER would reach the laptop's engine and Chrome. No stage inherits them.
  plant internal/proto/zz_planted_env_test.go <<'EOF'
package proto

import (
	"os"
	"testing"
)

func TestPlantedEnv(t *testing.T) {
	for _, v := range []string{"CT_LIVE", "CT_REAL_ENGINE", "CT_BROWSER"} {
		if s, ok := os.LookupEnv(v); ok {
			t.Errorf("%s=%q reached the test stage", v, s)
		}
	}
}
EOF
  CT_LIVE=1 CT_REAL_ENGINE=1 CT_BROWSER=1 run_check test
  must_pass
  ok
}

# --- engine ---------------------------------------------------------------

case_engine_needs_an_engine_test() {
  case_name=engine_needs_an_engine_test
  reset_copy
  # A stub curl answers the version probe, so the stage reaches go test; a pattern that matches
  # no engine test must fail, since a pass would say the engine was tested when nothing ran.
  mkdir -p "${work}/stubbin"
  printf '#!/bin/sh\necho %s\n' "'{\"version\":\"0.40.21\"}'" >"${work}/stubbin/curl"
  chmod 755 "${work}/stubbin/curl"
  PATH="${work}/stubbin:${PATH}" CT_ENGINE_RUN=NoSuchEngineTest run_check engine
  must_fail
  must_show "no engine test ran"
  ok
}

# --- secrets --------------------------------------------------------------

# The secrets stage feeds each fixture to its rule; these cases break that proof.
case_secrets_fixture_rule_stops_firing() {
  case_name=secrets_fixture_rule_stops_firing
  reset_copy
  # A box-token rule of exactly 32 characters misses the 52-character token.
  sed 's/ctt_\[A-Z2-7\]{32,}/ctt_[A-Z2-7]{32}/' "${repo}/.gitleaks.toml" >"${work}/gitleaks.toml"
  cp "${work}/gitleaks.toml" "${repo}/.gitleaks.toml"
  run_check secrets
  must_fail
  must_show "ct-box-token-long.txt"
  ok
}

case_secrets_fixture_missing() {
  case_name=secrets_fixture_missing
  reset_copy
  rm "${repo}/testdata/secrets/ct-box-token-long.txt"
  run_check secrets
  must_fail
  must_show "ct-box-token-long.txt"
  ok
}

case_secrets_fixture_unlisted() {
  case_name=secrets_fixture_unlisted
  reset_copy
  cp "${repo}/testdata/secrets/ct-invite.txt" "${repo}/testdata/secrets/unlisted.txt"
  run_check secrets
  must_fail
  must_show "unlisted.txt"
  ok
}

case_secrets_clean() {
  case_name=secrets_clean
  reset_copy
  run_check secrets
  must_pass
  ok
}

case_secrets_token_in_work_tree() {
  case_name=secrets_token_in_work_tree
  reset_copy
  cp "${repo}/testdata/secrets/ct-consumer-key.txt" "${repo}/docs/planted-key.txt"
  run_check secrets
  must_fail
  must_show "docs/planted-key.txt"
  must_show "ct-consumer-key"
  ok
}

case_secrets_allowlist_only_at_root() {
  case_name=secrets_allowlist_only_at_root
  reset_copy
  mkdir -p "${repo}/internal/proto/testdata/secrets"
  cp "${repo}/testdata/secrets/ct-consumer-key.txt" "${repo}/internal/proto/testdata/secrets/key.txt"
  run_check secrets
  must_fail
  must_show "internal/proto/testdata/secrets/key.txt"
  ok
}

case_secrets_token_in_commit_range() {
  case_name=secrets_token_in_commit_range
  reset_copy
  # A fixture edit committed under testdata/secrets/ stays allowlisted in history.
  tail -n 1 "${repo}/testdata/secrets/ct-consumer-key.txt" >>"${repo}/testdata/secrets/ct-invite.txt"
  g add testdata/secrets/ct-invite.txt
  g commit -q -m "test: planted fixture"
  run_check secrets
  must_pass
  # A token committed elsewhere and deleted again is still caught in the range.
  cp "${repo}/testdata/secrets/ct-consumer-key.txt" "${repo}/docs/planted-key.txt"
  g add docs/planted-key.txt
  g commit -q -m "docs: planted key"
  g rm -q docs/planted-key.txt
  g commit -q -m "docs: remove planted key"
  run_check secrets
  must_fail
  must_show "ct-consumer-key"
  ok
}

case_secrets_ci_full_history() {
  case_name=secrets_ci_full_history
  reset_copy
  cp "${repo}/testdata/secrets/ct-consumer-key.txt" "${repo}/docs/planted-key.txt"
  g add docs/planted-key.txt
  g commit -q -m "docs: planted key"
  g rm -q docs/planted-key.txt
  g commit -q -m "docs: remove planted key"
  # A push straight to main: CI fetches origin/main at the pushed commit.
  g update-ref refs/remotes/origin/main HEAD
  run_check_ci secrets
  must_fail
  must_show "ct-consumer-key"
  ok
}

case_secrets_staged_token() {
  case_name=secrets_staged_token
  reset_copy
  cp "${repo}/testdata/secrets/ct-consumer-key.txt" "${repo}/docs/planted-key.txt"
  g add docs/planted-key.txt
  # The index holds the token; the work tree no longer does.
  printf 'nothing to see\n' >"${repo}/docs/planted-key.txt"
  run_check secrets
  must_fail
  must_show "ct-consumer-key"
  ok
}

case_secrets_history_scans_every_branch() {
  case_name=secrets_history_scans_every_branch
  reset_copy
  run_check secrets-history
  must_pass
  # A token on another branch: CI's per-push scan covers what HEAD reaches,
  # and the nightly's history scan covers every branch.
  g switch -q -c zz-other
  cp "${repo}/testdata/secrets/ct-consumer-key.txt" "${repo}/docs/planted-key.txt"
  g add docs/planted-key.txt
  g commit -q -m "docs: planted key"
  g switch -q main
  run_check_ci secrets
  must_pass
  run_check secrets-history
  must_fail
  must_show "ct-consumer-key"
  g branch -q -D zz-other
  ok
}

case_secrets_caddy_log_test_allowlisted() {
  case_name=secrets_caddy_log_test_allowlisted
  reset_copy
  mkdir -p "${repo}/scripts/test/zz"
  cp "${repo}/testdata/secrets/ct-consumer-key.txt" "${repo}/scripts/test/test_caddy_logs.sh"
  run_check secrets
  must_pass
  # The allowlist names that one path: the same file one folder down is caught.
  mv "${repo}/scripts/test/test_caddy_logs.sh" "${repo}/scripts/test/zz/test_caddy_logs.sh"
  run_check secrets
  must_fail
  must_show "scripts/test/zz/test_caddy_logs.sh"
  ok
}

# --- vulns ----------------------------------------------------------------

case_vulns_clean() {
  case_name=vulns_clean
  reset_copy
  run_check vulns
  must_pass
  ok
}

case_vulns_binary_scans_each_target() {
  case_name=vulns_binary_scans_each_target
  reset_copy
  printf 'package main\n\nfunc main() {}\n' | plant cmd/zzplanted/main.go
  run_check vulns-binary
  must_pass
  must_show "zzplanted darwin/arm64"
  must_show "zzplanted linux/arm64"
  ok
}

case_vulns_binary_no_main_package() {
  case_name=vulns_binary_no_main_package
  reset_copy
  local f
  # Every main package of the root module becomes a library: nothing is left to build.
  grep -rl --include='*.go' --exclude-dir=tools --exclude-dir=.git '^package main$' "${repo}" \
    >"${work}/mains" || true
  while IFS= read -r f; do
    sed 's/^package main$/package notmain/' "${f}" >"${work}/edited.go"
    cp "${work}/edited.go" "${f}"
  done <"${work}/mains"
  run_check vulns-binary
  must_fail
  must_show "no main packages to build"
  ok
}

# --- soak -----------------------------------------------------------------

# soak runs the gateway's tests SOAK_COUNT times. A count that go test would take as "run nothing"
# fails, so a soak that passes ran.
case_soak_runs_its_rounds() {
  case_name=soak_runs_its_rounds
  local n bad
  reset_copy
  slim_copy
  plant internal/gateway/zz_planted_soak_test.go <<'GO'
package gateway

import "testing"

func TestPlantedSoak(t *testing.T) { t.Error("planted") }
GO
  SOAK_COUNT=3 run_check soak
  must_fail
  n=$(grep -c -e '--- FAIL: TestPlantedSoak' "${out}" || true)
  [[ "${n}" -eq 3 ]] || fail_case "SOAK_COUNT=3 ran ${n} rounds"
  for bad in 0 -1 x; do
    SOAK_COUNT="${bad}" run_check soak
    must_fail
    must_show "SOAK_COUNT is a whole number of 1 or more"
    must_lack "TestPlantedSoak"
  done
  ok
}

# The nightly's soak is split over parallel jobs, since one round takes 2 to 4 minutes on GitHub's
# runners and 20 in a row pass every limit. The parts add up to the 20 rounds of ./check.sh soak.
case_soak_nightly_parts_make_20_rounds() {
  case_name=soak_nightly_parts_make_20_rounds
  local job parts rounds
  : >"${out}"
  job=$(awk '/^  [a-z-]+:$/ { on = ($1 == "soak:") } on' "${root}/.github/workflows/nightly.yml")
  parts=$(sed -n 's/^ *part: \[\(.*\)\]$/\1/p' <<<"${job}" | tr ',' '\n' | grep -c '[0-9]' || true)
  rounds=$(sed -n 's/^ *SOAK_COUNT: "\([0-9]*\)"$/\1/p' <<<"${job}")
  [[ $((parts * ${rounds:-0})) -eq 20 ]] || fail_case "the nightly soaks ${parts} parts of ${rounds:-no} rounds; want 20 rounds in all"
  grep -q 'fail-fast: false' <<<"${job}" || fail_case "a failed part of the nightly's soak stops the others"
  if grep -q -E 'continue-on-error|\|\| *true' <<<"${job}"; then fail_case "the nightly lets a failed soak pass"; fi
  ok
}

# --- repo-settings --------------------------------------------------------

# A workflow's token can read none of the settings the stage compares (issue 308), so no workflow runs it.
case_repo_settings_in_no_workflow() {
  case_name=repo_settings_in_no_workflow
  if grep -n -e 'check\.sh .*repo-settings' "${root}"/.github/workflows/*.yml >"${out}"; then
    fail_case "a workflow runs ./check.sh repo-settings"
  fi
  ok
}

# --- budget ---------------------------------------------------------------

# A CI job runs ./check.sh budget, which fails when the warm run of the default stages takes longer
# than 60 s, and nothing in that job lets the failure pass: no continue-on-error and no `|| true`.
case_budget_runs_in_ci() {
  case_name=budget_runs_in_ci
  local jobs j
  reset_copy
  : >"${out}"
  # Each line of each workflow, after the name of the job it sits in (a two-space key with no value).
  awk '
    FNR == 1 { job = "" }
    /^  [A-Za-z0-9_-]+:[[:space:]]*$/ { job = FILENAME ":" $1 }
    job != "" { print job "\t" $0 }' "${repo}"/.github/workflows/*.yml >"${work}/job-lines"
  jobs=$(awk -F '\t' '$2 ~ /run: .*\.\/check\.sh budget([[:space:]]|$)/ { print $1 }' "${work}/job-lines" | sort -u)
  [[ -n "${jobs}" ]] || fail_case "no CI job runs ./check.sh budget"
  while IFS= read -r j; do
    if awk -F '\t' -v j="${j}" '$1 == j && ($2 ~ /continue-on-error/ || $2 ~ /\|\| *true/)' "${work}/job-lines" |
      grep -q .; then
      fail_case "${j##*/} lets a failed budget pass"
    fi
  done <<<"${jobs}"
  grep -q -F -x "BUDGET_SECONDS=\"\${CHECK_BUDGET_SECONDS:-60}\"" "${repo}/check.sh" || fail_case "check.sh's budget is not 60 s by default"
  grep -q 'CHECK_BUDGET_SECONDS: "600"' "${repo}/.github/workflows/nightly.yml" || fail_case "the nightly budget job does not set 600 s"
  # The stage runs the default stages twice, the first time with cold caches: a job limit below 30
  # minutes cancelled it before it measured anything.
  j=$(awk '/^  [a-z-]+:$/ { on = ($1 == "budget:") } on && $1 == "timeout-minutes:" { print $2 }' "${repo}/.github/workflows/nightly.yml")
  [[ "${j:-0}" -ge 30 ]] || fail_case "the nightly budget job ends after ${j:-no} minutes; two runs need 30"
  ok
}

# --- changed-gates --------------------------------------------------------

# want_gate <true|false>: changed-gates passes in the copy and prints gate=<want>.
want_gate() {
  run_check changed-gates
  must_pass
  must_show "gate=${1}"
}

# on_branch <name>: a new branch from base; leave_branch <name> returns to main.
on_branch() { g switch -q -c "${1}" base; }
leave_branch() {
  g switch -q main
  g branch -q -D "${1}"
}

commit_file() { # commit_file <path> <message>: plants a comment line in <path> and commits it
  printf '# planted: %s\n' "${2}" >>"${repo}/${1}"
  g add -- "${1}"
  g commit -q -m "${2}"
}

case_changed_gates_main_always_runs() {
  case_name=changed_gates_main_always_runs
  reset_copy
  commit_file docs/zz-note.md "docs: a note"
  want_gate true
  must_show "on main"
  ok
}

case_changed_gates_first_push_of_a_branch() {
  case_name=changed_gates_first_push_of_a_branch
  reset_copy
  on_branch zz-first
  commit_file scripts/zz-helper.sh "build: a helper"
  want_gate true
  must_show "scripts/zz-helper.sh"
  leave_branch zz-first
  ok
}

case_changed_gates_non_gate_change() {
  case_name=changed_gates_non_gate_change
  reset_copy
  on_branch zz-docs
  commit_file docs/zz-note.md "docs: a note"
  commit_file internal/proto/zz_note.go "feat: a note"
  want_gate false
  leave_branch zz-docs
  ok
}

# A gate change, then a Go-only push: the branch's whole diff still holds the
# gate change, whatever the first push's run concluded.
case_changed_gates_several_commits() {
  case_name=changed_gates_several_commits
  reset_copy
  on_branch zz-several
  commit_file check.sh "build: edit the gates"
  commit_file internal/proto/zz_note.go "feat: a note"
  commit_file docs/zz-note.md "docs: a note"
  want_gate true
  must_show "check.sh"
  leave_branch zz-several
  ok
}

case_changed_gates_force_push() {
  case_name=changed_gates_force_push
  reset_copy
  on_branch zz-force
  commit_file .github/workflows/zz.yml "ci: a workflow"
  # Rewritten tip: the old one is gone and the gate change stays.
  printf 'more\n' >>"${repo}/docs/zz-note.md"
  g add docs/zz-note.md
  g commit -q --amend -m "ci: a workflow and a note"
  want_gate true
  must_show ".github/workflows/zz.yml"
  # Rewritten again without the gate change.
  g reset -q --hard base
  commit_file docs/zz-note.md "docs: a note"
  want_gate false
  leave_branch zz-force
  ok
}

case_changed_gates_rename_out_of_folder() {
  case_name=changed_gates_rename_out_of_folder
  reset_copy
  on_branch zz-rename
  g mv scripts/test/test_tools.sh docs/test_tools.sh
  g commit -q -m "docs: move a test"
  want_gate true
  must_show "scripts/test/test_tools.sh"
  leave_branch zz-rename
  ok
}

# A change to a file a selftest tests makes CI run selftest: the deploy scripts and the
# Caddyfile, go.mod's toolchain line, the agent's Version line and the secret fixtures, as well as
# the gate scripts. Every path a scripts/test/*.sh names as ${root}/<path> must match
# GATE_FILES_RE, so a new selftest input cannot slip past changed-gates.
case_changed_gates_selftest_inputs() {
  case_name=changed_gates_selftest_inputs
  local re f
  reset_copy
  : >"${out}"
  re=$(sed -n "s/^GATE_FILES_RE='\(.*\)'\$/\1/p" "${repo}/check.sh")
  [[ -n "${re}" ]] || fail_case "check.sh has no GATE_FILES_RE line"
  # shellcheck disable=SC2016 # the pattern matches the text ${root}/ in the selftests
  grep -h -o -E '\$\{root\}/[A-Za-z0-9_./-]+' "${repo}"/scripts/test/*.sh | cut -d/ -f2- | sort -u >"${work}/inputs"
  [[ -s "${work}/inputs" ]] || fail_case "found no \${root}/<path> in scripts/test/*.sh"
  while IFS= read -r f; do
    case "${f}" in .tools | .tools/*) continue ;; *) ;; esac # the installed tools, which git ignores
    [[ -e "${repo}/${f}" ]] || fail_case "a selftest reads ${f}, which is not in the tree"
    if [[ -d "${repo}/${f}" ]]; then f="${f%/}/x"; fi
    grep -q -E "${re}" <<<"${f}" || fail_case "a selftest reads ${f}; GATE_FILES_RE leaves it out"
  done <"${work}/inputs"
  for f in deploy/install.sh deploy/Caddyfile deploy/deploy.sh deploy/remote.sh deploy/ct-gateway.service \
    go.mod internal/agent/agent.go testdata/secrets/ct-invite.txt; do
    on_branch zz-input
    commit_file "${f}" "build: change ${f}"
    want_gate true
    must_show "    ${f}"
    leave_branch zz-input
  done
  ok
}

case_changed_gates_doubt_runs_selftest() {
  case_name=changed_gates_doubt_runs_selftest
  reset_copy
  on_branch zz-doubt
  commit_file docs/zz-note.md "docs: a note"
  g update-ref -d refs/remotes/origin/main
  want_gate true
  must_show "no merge-base with origin/main"
  g update-ref refs/remotes/origin/main base
  g switch -q --detach
  want_gate true
  must_show "HEAD is on no branch"
  g switch -q zz-doubt
  leave_branch zz-doubt
  ok
}

# --- smoke ----------------------------------------------------------------

case_smoke_unreachable_site() {
  case_name=smoke_unreachable_site
  reset_copy
  # Port 9 on loopback refuses the connection; no request leaves the machine.
  export CT_BASE=https://127.0.0.1:9
  run_check smoke
  unset CT_BASE
  must_fail
  must_show "GET https://127.0.0.1:9/ failed"
  must_show "GET https://127.0.0.1:9/api/boxes failed"
  must_show "GET https://127.0.0.1:9/dashboard failed"
  ok
}

case_smoke_base_must_be_https() {
  case_name=smoke_base_must_be_https
  reset_copy
  export CT_BASE=http://127.0.0.1:9
  run_check smoke
  unset CT_BASE
  must_fail
  must_show "CT_BASE must be https://"
  ok
}

# --- precommit ------------------------------------------------------------

case_precommit_clean() {
  case_name=precommit_clean
  reset_copy
  run_check precommit
  must_pass
  ok
}

case_precommit_staged_token() {
  case_name=precommit_staged_token
  reset_copy
  cp "${repo}/testdata/secrets/ct-consumer-key.txt" "${repo}/docs/planted-key.txt"
  g add docs/planted-key.txt
  run_check precommit
  must_fail
  must_show "ct-consumer-key"
  ok
}

case_precommit_staged_unformatted_go() {
  case_name=precommit_staged_unformatted_go
  reset_copy
  printf 'package proto\n\nfunc plantedFmt( ) {\n}\n' | plant internal/proto/zz_planted.go
  g add internal/proto/zz_planted.go
  run_check precommit
  must_fail
  must_show "internal/proto/zz_planted.go"
  ok
}

# --- commit-msg -----------------------------------------------------------

msg_case() { # msg_case <expect pass|fail> <must-show or ""> <message>
  printf '%s\n' "${3}" >"${work}/msg"
  run_check commit-msg "${work}/msg"
  if [[ "${1}" = pass ]]; then must_pass; else must_fail; fi
  if [[ -n "${2}" ]]; then must_show "${2}"; fi
}

case_commit_msg() {
  case_name=commit_msg
  reset_copy
  msg_case pass "" "build: check.sh, test.sh, lint and secret configs"
  msg_case pass "" "$(printf 'fix(gateway): close the socket on shutdown\n\nThe body explains why.\n# Please enter the commit message for your changes.\n# Co-Authored-By: lines in comments are stripped by git.')"
  # Git's own merge and revert subjects pass, whatever their length.
  msg_case pass "" "Merge branch 'build/demo' into build/gates"
  msg_case pass "" "Revert \"build: check.sh, test.sh, lint and secret configs\""
  msg_case pass "" "Revert \"$(printf 'feat: %066d' 0)\""
  msg_case fail "subject" "Revert the ledger"
  msg_case fail "Co-Authored-By" "$(printf 'Merge branch '\''x'\''\n\nCo-Authored-By: Someone <someone@example.invalid>')"
  msg_case fail "Co-Authored-By" "$(printf 'feat: add the ledger\n\nCo-Authored-By: Someone <someone@example.invalid>')"
  msg_case fail "generated" "$(printf 'feat: add the ledger\n\nGenerated with a tool')"
  msg_case fail "subject" "update the ledger"
  msg_case fail "subject" "feature: add the ledger"
  msg_case fail "72" "feat: $(printf '%067d' 0)"
  local token_line
  token_line=$(tail -n 1 "${repo}/testdata/secrets/ct-consumer-key.txt")
  msg_case fail "ct-consumer-key" "$(printf 'feat: add the ledger\n\n%s' "${token_line}")"
  ok
}

main() {
  local c
  make_copy
  if [[ $# -gt 0 ]]; then
    for c in "$@"; do "case_${c}"; done
    echo "test_check.sh: ${passed} cases passed"
    return 0
  fi
  case_runner_reports_each_stage
  case_unknown_stage_exits_2
  case_fmt_clean
  case_fmt_unformatted_file
  case_fmt_goimports_grouping
  case_tools_env_ignored
  case_hygiene_clean
  case_hygiene_nolint_without_reason
  case_hygiene_nolint_with_reason
  case_hygiene_shellcheck_directive_without_reason
  case_hygiene_conflict_markers
  case_hygiene_conflict_markers_option_names
  case_hygiene_conflict_scan_error
  case_hygiene_conflict_markers_crlf
  case_hygiene_hooks_path_unset
  case_lint_clean
  case_lint_new_go_finding
  case_lint_tools_finding
  case_lint_windows_finding
  case_lint_nolint_without_reason
  case_lint_shellcheck_finding
  case_lint_unpinned_action
  case_lint_third_party_action
  case_lint_pinned_action
  case_types_clean
  case_types_linux_only_error
  case_types_windows_error
  case_types_tools_vet
  case_test_clean_and_sandboxed
  case_test_failing_test
  case_test_coverage_floor
  case_test_package_time_limit
  case_test_keeps_live_variables_out
  case_engine_needs_an_engine_test
  case_secrets_clean
  case_secrets_fixture_rule_stops_firing
  case_secrets_fixture_missing
  case_secrets_fixture_unlisted
  case_secrets_token_in_work_tree
  case_secrets_allowlist_only_at_root
  case_secrets_token_in_commit_range
  case_secrets_ci_full_history
  case_secrets_staged_token
  case_secrets_history_scans_every_branch
  case_secrets_caddy_log_test_allowlisted
  case_vulns_clean
  case_vulns_binary_scans_each_target
  case_vulns_binary_no_main_package
  case_smoke_unreachable_site
  case_smoke_base_must_be_https
  case_soak_runs_its_rounds
  case_soak_nightly_parts_make_20_rounds
  case_repo_settings_in_no_workflow
  case_budget_runs_in_ci
  case_changed_gates_main_always_runs
  case_changed_gates_first_push_of_a_branch
  case_changed_gates_non_gate_change
  case_changed_gates_several_commits
  case_changed_gates_force_push
  case_changed_gates_rename_out_of_folder
  case_changed_gates_selftest_inputs
  case_changed_gates_doubt_runs_selftest
  case_precommit_clean
  case_precommit_staged_token
  case_precommit_staged_unformatted_go
  case_commit_msg
  echo "test_check.sh: ${passed} cases passed"
}

main "$@"
