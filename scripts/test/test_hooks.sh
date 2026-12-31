#!/usr/bin/env bash
# Self-test for the git hooks and the Claude Code hooks. guard-bash.sh and
# stop-check.sh get sample hook JSON on stdin; the git hooks run in a scratch
# repository. Usage: scripts/test/test_hooks.sh
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# jq comes from scripts/tools.lock, as every gate tool does; tools.sh checks its SHA-256.
jq_bin=$("${root}/scripts/tools.sh" path jq)
PATH="$(dirname "${jq_bin}"):${PATH}"
work=$(mktemp -d "${TMPDIR:-/tmp}/test_hooks.XXXXXX")
work=$(cd "${work}" && pwd -P)
guard="${root}/.claude/hooks/guard-bash.sh"
stopper="${root}/.claude/hooks/stop-check.sh"
passed=0
failed=0

cleanup() { rm -rf "${work}"; }
trap cleanup EXIT

pass() { passed=$((passed + 1)); }
fail() {
  failed=$((failed + 1))
  echo "FAIL $*"
}

g() {
  git -C "${1}" -c user.name=test_hooks -c user.email=test-hooks@example.invalid \
    -c commit.gpgsign=false "${@:2}"
}

# mkrepo <dir> <branch>: a repository with one commit on <branch>, no hooks.
mkrepo() {
  mkdir -p "${1}"
  git init -q -b "${2}" "${1}"
  g "${1}" config core.hooksPath "${work}/nohooks"
  : >"${1}/seed"
  g "${1}" add seed
  g "${1}" commit -q -m seed
}

mkrepo "${work}/feat" feat/x
mkrepo "${work}/main" main

# --- guard-bash.sh launcher ----------------------------------------------------
# The rules live in tools/cmd/guard and are tested there (go -C tools test
# ./...); this checks the launcher: build on first use, allow, deny, and exit 2
# when the guard cannot be built.

# guard_json <command>: hook input for the feature repository.
guard_json() {
  jq -n --arg c "${1}" --arg d "${work}/feat" '{tool_name:"Bash",cwd:$d,tool_input:{command:$c}}'
}

# launch <launcher> <command> [PATH [VAR=value]]: runs the launcher on a hook
# input and sets l_rc, l_out and l_err.
launch() {
  local json
  json=$(guard_json "${2}")
  l_rc=0
  printf '%s' "${json}" | env PATH="${3:-${PATH}}" ${4:+"${4}"} "${1}" >"${work}/out" 2>"${work}/err" || l_rc=$?
  l_out=$(cat "${work}/out")
  l_err=$(cat "${work}/err")
}

launch "${guard}" 'git status'
if [[ "${l_rc}" -eq 0 && -z "${l_out}" ]]; then pass; else fail "launcher should allow git status (rc ${l_rc}): ${l_out} ${l_err}"; fi
launch "${guard}" 'git push origin main'
decision=$(jq -r '.hookSpecificOutput.permissionDecision' <<<"${l_out:-null}" 2>/dev/null || true)
if [[ "${l_rc}" -eq 0 && "${decision}" == deny ]]; then pass; else fail "launcher should deny a push to main (rc ${l_rc}): ${l_out} ${l_err}"; fi

# A copy of the launcher and the guard sources, with a syntax error planted.
broken="${work}/broken"
mkdir -p "${broken}/.claude/hooks" "${broken}/tools"
cp -p "${guard}" "${broken}/.claude/hooks/"
cp -R "${root}/tools/cmd" "${root}/tools/go.mod" "${root}/tools/go.sum" "${broken}/tools/"
launch "${broken}/.claude/hooks/guard-bash.sh" 'git status'
if [[ "${l_rc}" -eq 0 ]]; then pass; else fail "the launcher should build a copy of the guard (rc ${l_rc}): ${l_err}"; fi
printf 'package main\n\nfunc broken( {\n' >"${broken}/tools/cmd/guard/zz_broken.go"
launch "${broken}/.claude/hooks/guard-bash.sh" 'git status'
if [[ "${l_rc}" -eq 2 && -n "${l_err}" && -z "${l_out}" ]]; then pass; else fail "a broken build should exit 2 with a reason (rc ${l_rc}): ${l_err}"; fi

# The environment cannot steer the build: GOOS=linux still yields a working guard.
rm -f "${broken}/tools/cmd/guard/zz_broken.go"
rm -rf "${broken}/.tools"
launch "${broken}/.claude/hooks/guard-bash.sh" 'git push origin main' "${PATH}" GOOS=linux
decision=$(jq -r '.hookSpecificOutput.permissionDecision' <<<"${l_out:-null}" 2>/dev/null || true)
if [[ "${l_rc}" -eq 0 && "${decision}" == deny ]]; then pass; else fail "GOOS=linux should still build a working guard (rc ${l_rc}): ${l_out} ${l_err}"; fi
launch "${broken}/.claude/hooks/guard-bash.sh" 'git push origin main'
decision=$(jq -r '.hookSpecificOutput.permissionDecision' <<<"${l_out:-null}" 2>/dev/null || true)
if [[ "${l_rc}" -eq 0 && "${decision}" == deny ]]; then pass; else fail "the cached guard built under GOOS=linux should work (rc ${l_rc}): ${l_out} ${l_err}"; fi

# A planted bad .tools/guard-<hash> is rebuilt, never run: wrong platform
# (not a binary), not executable, empty. A denial must still come out.
cached=$(find "${broken}/.tools" -name 'guard-[0-9a-f]*' -type f | head -n 1)
for plant in 'garbage' 'notexec' 'empty'; do
  case "${plant}" in
    garbage) printf 'MZ not a native binary\n' >"${cached}"; chmod +x "${cached}" ;;
    notexec) chmod -x "${cached}" ;;
    empty) : >"${cached}"; chmod +x "${cached}" ;;
    *) ;;
  esac
  launch "${broken}/.claude/hooks/guard-bash.sh" 'git push origin main'
  decision=$(jq -r '.hookSpecificOutput.permissionDecision' <<<"${l_out:-null}" 2>/dev/null || true)
  if [[ "${l_rc}" -eq 0 && "${decision}" == deny ]]; then
    pass
  elif [[ "${l_rc}" -eq 2 ]]; then
    pass
  else
    fail "a planted ${plant} guard binary must be rebuilt or exit 2, never exit ${l_rc} without a denial: ${l_out} ${l_err}"
  fi
done

# No go on PATH: exit 2.
nogo="${work}/nogo"
mkdir -p "${nogo}"
for t in bash cat shasum dirname mkdir; do ln -s "$(command -v "${t}" || true)" "${nogo}/${t}"; done
launch "${guard}" 'git status' "${nogo}"
if [[ "${l_rc}" -eq 2 && "${l_err}" == *'go is not on PATH'* ]]; then pass; else fail "no go should exit 2 (rc ${l_rc}): ${l_err}"; fi

# fresh_copy <dir>: the launcher and the guard sources with no built guard.
fresh_copy() {
  rm -rf "${1}"
  mkdir -p "${1}/.claude/hooks" "${1}/tools"
  cp -p "${guard}" "${1}/.claude/hooks/"
  cp -R "${root}/tools/cmd" "${root}/tools/go.mod" "${root}/tools/go.sum" "${1}/tools/"
}

# launch_env <launcher> <command> [VAR=value...]: launch with extra variables.
launch_env() {
  local json
  json=$(guard_json "${2}")
  l_rc=0
  printf '%s' "${json}" | env "${@:3}" "${1}" >"${work}/out" 2>"${work}/err" || l_rc=$?
  l_out=$(cat "${work}/out")
  l_err=$(cat "${work}/err")
}

# one_error <label>: exit 2 with exactly one launcher line on stderr.
one_error() {
  local lines
  lines=$(grep -c '' <<<"${l_err}" || true)
  if [[ "${l_rc}" -eq 2 && "${lines}" -eq 1 && "${l_err}" == guard-bash:* && -z "${l_out}" ]]; then
    pass
  else
    fail "${1}: want exit 2 and one message, got rc ${l_rc}, ${lines} lines: ${l_err}"
  fi
}

# GOENV naming a file that sets GOOS still yields a working guard (L1).
lc="${work}/lc"
fresh_copy "${lc}"
printf 'GOOS=linux\nGOARCH=amd64\n' >"${work}/goenv"
launch_env "${lc}/.claude/hooks/guard-bash.sh" 'git push origin main' GOENV="${work}/goenv"
decision=$(jq -r '.hookSpecificOutput.permissionDecision' <<<"${l_out:-null}" 2>/dev/null || true)
if [[ "${l_rc}" -eq 0 && "${decision}" == deny ]]; then pass; else fail "a GOENV file with GOOS should still build a working guard (rc ${l_rc}): ${l_out} ${l_err}"; fi

# Pruning (L3): after a build, guard binaries for other sources over a minute
# old go; a young one and the current one stay.
stale="${lc}/.tools/guard-$(printf '0%.0s' {1..64})"
young="${lc}/.tools/guard-$(printf '1%.0s' {1..64})"
printf 'old\n' >"${stale}"
touch -t 202001010000 "${stale}"
printf 'young\n' >"${young}"
current=$(find "${lc}/.tools" -name 'guard-*' -type f ! -name "${stale##*/}" ! -name "${young##*/}" | head -n 1)
rm -f "${current}"
launch_env "${lc}/.claude/hooks/guard-bash.sh" 'git status'
if [[ "${l_rc}" -eq 0 && ! -e "${stale}" && -e "${young}" && -x "${current}" ]]; then
  pass
else
  fail "a build should prune the stale guard and keep the young one (rc ${l_rc}): $(ls "${lc}/.tools" || true) ${l_err}"
fi

# A directory at the binary's path exits 2 naming it (L4).
rm -f "${current}"
mkdir -p "${current}"
launch_env "${lc}/.claude/hooks/guard-bash.sh" 'git status'
if [[ "${l_rc}" -eq 2 && "${l_err}" == *"${current}"* ]]; then pass; else fail "a directory at ${current} should exit 2 naming it (rc ${l_rc}): ${l_err}"; fi
# House prose: the message states what is there, with no "X, not Y" contrast.
if [[ "${l_err}" != *", not "* ]]; then pass; else fail "the launcher's directory message uses an X, not Y contrast: ${l_err}"; fi
rmdir "${current}"

# A read-only .tools exits 2 naming it (L4).
lr="${work}/lr"
fresh_copy "${lr}"
mkdir -p "${lr}/.tools"
chmod 555 "${lr}/.tools"
launch_env "${lr}/.claude/hooks/guard-bash.sh" 'git status'
chmod 755 "${lr}/.tools"
if [[ "${l_rc}" -eq 2 && "${l_err}" == *"${lr}/.tools"* ]]; then pass; else fail "a read-only .tools should exit 2 naming it (rc ${l_rc}): ${l_err}"; fi

# The build deadline (L2): a go that never finishes is stopped and exits 2.
slowgo="${work}/slowgo"
mkdir -p "${slowgo}"
printf '#!/bin/sh\nexec sleep 30\n' >"${slowgo}/go"
chmod +x "${slowgo}/go"
fresh_copy "${lr}"
started=${SECONDS}
launch_env "${lr}/.claude/hooks/guard-bash.sh" 'git status' PATH="${slowgo}:${PATH}" GUARD_BUILD_DEADLINE=1
if [[ "${l_rc}" -eq 2 && "${l_err}" == *'longer than 1 s'* && $((SECONDS - started)) -lt 10 ]]; then
  pass
else
  fail "a build past the deadline should exit 2 within seconds (rc ${l_rc}, $((SECONDS - started)) s): ${l_err}"
fi

# An unexpected error in a function (chmod in build) and in $(...) (the
# source hash) each give one message and exit 2 (L1).
badtool="${work}/badtool"
mkdir -p "${badtool}"
printf '#!/bin/sh\nexit 1\n' >"${badtool}/chmod"
chmod +x "${badtool}/chmod"
fresh_copy "${lr}"
launch_env "${lr}/.claude/hooks/guard-bash.sh" 'git status' PATH="${badtool}:${PATH}"
one_error "an error inside a function"
rm -f "${badtool}/chmod"
printf '#!/bin/sh\nexit 3\n' >"${badtool}/shasum"
chmod +x "${badtool}/shasum"
launch_env "${guard}" 'git status' PATH="${badtool}:${PATH}"
one_error "an error inside \$(...)"

# --- stop-check.sh -----------------------------------------------------------

stoprepo="${work}/stop"
mkrepo "${stoprepo}" feat/x
cat >"${stoprepo}/check.sh" <<'EOF'
#!/usr/bin/env bash
echo "ran: $*" >>"${PWD}/check.calls"
if [[ -f "${PWD}/make-fail" ]]; then
  echo "FAIL lint (1 s)"
  echo "check.sh: failed: lint test"
  exit 1
fi
echo "check.sh: 7 stages passed"
EOF
chmod +x "${stoprepo}/check.sh"
printf 'check.calls\nmake-fail\n' >"${stoprepo}/.git/info/exclude"
g "${stoprepo}" add check.sh
g "${stoprepo}" commit -q -m stub

# run_stop <json>: sets stop_out, stop_rc, and calls (the stub's call count).
# The input's cwd is a subdirectory of the stub repository; CLAUDE_PROJECT_DIR
# names another repository, so the hook must follow the cwd. ${JQ_BIN} picks
# the pinned jq or the python3 fallback.
mkdir -p "${stoprepo}/sub"
run_stop() {
  local json
  stop_rc=0
  rm -f "${stoprepo}/check.calls"
  json=$(jq -c --arg d "${stoprepo}/sub" '. + {cwd:$d}' <<<"${1}")
  stop_out=$(printf '%s' "${json}" | JQ="${JQ_BIN:-${jq_bin}}" CLAUDE_PROJECT_DIR="${work}/feat" "${stopper}" 2>/dev/null) || stop_rc=$?
  calls=0
  if [[ -f "${stoprepo}/check.calls" ]]; then calls=$(grep -c '' "${stoprepo}/check.calls"); fi
}

expect_stop() { # expect_stop <label> <calls> <blocked: yes|no>
  local blocked=no
  if [[ -n "${stop_out}" ]] && jq -e '.decision == "block"' <<<"${stop_out}" >/dev/null 2>&1; then blocked=yes; fi
  if [[ "${stop_rc}" -eq 0 && "${calls}" == "${2}" && "${blocked}" == "${3}" ]]; then
    pass
  else
    fail "stop-check ${1}: rc ${stop_rc}, calls ${calls}, blocked ${blocked}, out ${stop_out}"
  fi
}

run_stop '{"hook_event_name":"Stop","stop_hook_active":false}'
expect_stop "clean tree skips the check" 0 no
echo change >"${stoprepo}/dirty"
run_stop '{"hook_event_name":"Stop","stop_hook_active":false}'
expect_stop "dirty tree passes" 1 no
run_stop '{"hook_event_name":"SubagentStop"}'
expect_stop "SubagentStop on a dirty tree runs the check" 1 no
touch "${stoprepo}/make-fail"
run_stop '{"hook_event_name":"Stop","stop_hook_active":true}'
expect_stop "stop_hook_active skips the check" 0 no
run_stop '{"hook_event_name":"Stop","stop_hook_active":false}'
expect_stop "dirty tree failing blocks" 1 yes
reason=$(jq -r '.reason' <<<"${stop_out}")
if [[ "${reason}" == "./check.sh failed: lint test; fix before stopping" ]]; then
  pass
else
  fail "stop-check reason: ${stop_out}"
fi
run_stop '{"hook_event_name":"SubagentStop","stop_hook_active":false}'
expect_stop "SubagentStop failing blocks" 1 yes
rm -f "${stoprepo}/make-fail"

# The python3 fallback for reading the input.
JQ_BIN=/nonexistent
run_stop '{"hook_event_name":"Stop","stop_hook_active":true}'
expect_stop "python3 fallback honours stop_hook_active" 0 no
run_stop '{"hook_event_name":"Stop","stop_hook_active":false}'
expect_stop "python3 fallback runs the check on a dirty tree" 1 no
touch "${stoprepo}/make-fail"
run_stop '{"hook_event_name":"Stop","stop_hook_active":false}'
expect_stop "python3 fallback blocks a failing check" 1 yes
JQ_BIN=${jq_bin}
rm -f "${stoprepo}/dirty" "${stoprepo}/make-fail"

# --- git hooks in a scratch repository ---------------------------------------

hooks="${root}/.githooks"
for h in pre-commit commit-msg pre-push; do
  if [[ -x "${hooks}/${h}" ]]; then pass; else fail ".githooks/${h} is not executable"; fi
done

# githook_repo <dir>: a repository on feat/y that uses this tree's hooks and
# check.sh, with the installed tools: check.sh ignores TOOLS_DIR, so the
# repository's .tools links to this tree's.
githook_repo() {
  local d=${1} f
  mkdir -p "${d}/scripts" "${d}/.githooks"
  git init -q -b feat/y "${d}"
  for f in check.sh .gitleaks.toml .golangci.yml go.mod go.sum scripts/tools.sh scripts/tools.lock; do
    cp -p "${root}/${f}" "${d}/${f}"
  done
  ln -s "${root}/.tools" "${d}/.tools"
  cp -p "${hooks}"/* "${d}/.githooks/"
  mkdir -p "${d}/testdata/secrets"
  git -C "${d}" config core.hooksPath .githooks
  git -C "${d}" config user.name test_hooks
  git -C "${d}" config user.email test-hooks@example.invalid
  git -C "${d}" config commit.gpgsign false
}

gr="${work}/gr"
githook_repo "${gr}"
cp "${root}/testdata/secrets/ct-consumer-key.txt" "${gr}/leak.txt"
git -C "${gr}" add leak.txt
rc=0
out=$(git -C "${gr}" commit -m "chore: add a file" 2>&1) || rc=$?
if [[ "${rc}" -ne 0 ]] && grep -q -i -E 'gitleaks|secret' <<<"${out}"; then
  pass
else
  fail "pre-commit should block a staged ctk_ token (rc ${rc}): ${out}"
fi
if [[ -z "$(git -C "${gr}" rev-parse -q --verify HEAD 2>/dev/null || true)" ]]; then pass; else fail "the blocked commit landed"; fi

git -C "${gr}" rm -q -f --cached leak.txt
rm -f "${gr}/leak.txt"
echo hello >"${gr}/hello.txt"
git -C "${gr}" add hello.txt
rc=0
out=$(git -C "${gr}" commit -m "chore: add hello" 2>&1) || rc=$?
if [[ "${rc}" -eq 0 ]]; then pass; else fail "a clean commit should pass the hooks (rc ${rc}): ${out}"; fi

echo more >>"${gr}/hello.txt"
git -C "${gr}" add hello.txt
rc=0
out=$(git -C "${gr}" commit -m "chore: more" -m "Co-Authored-By: Someone <a@example.invalid>" 2>&1) || rc=$?
if [[ "${rc}" -ne 0 ]] && grep -q -i 'co-authored-by' <<<"${out}"; then
  pass
else
  fail "commit-msg should block a Co-Authored-By line (rc ${rc}): ${out}"
fi
rc=0
out=$(git -C "${gr}" commit -m "wip stuff" 2>&1) || rc=$?
if [[ "${rc}" -ne 0 ]]; then pass; else fail "commit-msg should block a subject without a type"; fi

# pre-push, with a stub check.sh that records its arguments.
pp="${work}/pp"
mkdir -p "${pp}/.githooks"
git init -q -b feat/y "${pp}"
cp -p "${hooks}/pre-push" "${pp}/.githooks/pre-push"
printf '#!/usr/bin/env bash\necho "$*" >>"%s/pp.calls"\n[[ ! -f "%s/pp.fail" ]]\n' "${work}" "${work}" >"${pp}/check.sh"
chmod +x "${pp}/check.sh"
zero=0000000000000000000000000000000000000000
sha=1111111111111111111111111111111111111111

# run_prepush <stdin lines>: sets pp_rc, pp_out and pp_calls.
run_prepush() {
  pp_rc=0
  rm -f "${work}/pp.calls"
  pp_out=$(cd "${pp}" && printf '%b' "${1}" | .githooks/pre-push origin file:///x 2>&1) || pp_rc=$?
  pp_calls=0
  if [[ -f "${work}/pp.calls" ]]; then pp_calls=$(grep -c '' "${work}/pp.calls"); fi
}

run_prepush "refs/heads/feat/y ${sha} refs/heads/main ${zero}\n"
if [[ "${pp_rc}" -ne 0 && "${pp_calls}" -eq 0 ]] && grep -q 'pull request' <<<"${pp_out}"; then
  pass
else
  fail "pre-push should refuse main with a pull-request message (rc ${pp_rc}, calls ${pp_calls}): ${pp_out}"
fi
run_prepush "refs/heads/a ${sha} refs/heads/feat/y ${zero}\nrefs/heads/b ${sha} refs/heads/main ${sha}\n"
if [[ "${pp_rc}" -ne 0 && "${pp_calls}" -eq 0 ]]; then pass; else fail "pre-push should refuse when any ref is main (rc ${pp_rc}, calls ${pp_calls})"; fi
run_prepush "${zero} ${zero} refs/heads/main ${sha}\n"
if [[ "${pp_rc}" -ne 0 ]]; then pass; else fail "pre-push should refuse deleting main"; fi
run_prepush "refs/heads/feat/y ${sha} refs/heads/feat/y ${zero}\n"
if [[ "${pp_rc}" -eq 0 && "${pp_calls}" -eq 1 ]] && grep -q '^default$' "${work}/pp.calls"; then
  pass
else
  fail "pre-push should run ./check.sh default once (rc ${pp_rc}, calls ${pp_calls})"
fi
run_prepush "(delete) ${zero} refs/heads/old ${sha}\n"
if [[ "${pp_rc}" -eq 0 ]]; then pass; else fail "pre-push should allow deleting a branch (rc ${pp_rc}): ${pp_out}"; fi
run_prepush "refs/heads/a ${sha} refs/heads/a ${zero}\nrefs/heads/b ${sha} refs/heads/b ${zero}\n"
if [[ "${pp_rc}" -eq 0 && "${pp_calls}" -eq 1 ]]; then pass; else fail "pre-push should run the check once for two refs (calls ${pp_calls})"; fi
touch "${work}/pp.fail"
run_prepush "refs/heads/a ${sha} refs/heads/a ${zero}\n"
if [[ "${pp_rc}" -ne 0 ]]; then pass; else fail "pre-push should fail when check.sh fails"; fi
rm -f "${work}/pp.fail"

echo "test_hooks: ${passed} passed, ${failed} failed"
[[ "${failed}" -eq 0 ]]
