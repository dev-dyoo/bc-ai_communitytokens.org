#!/bin/bash
# shellcheck disable=SC2310 # the test calls the gate and its helpers in conditions to read their status
# Tests deploy/deploy.sh's release gate: a deploy goes ahead only when the commit has at least one
# ci-status check run, every attempt of every one of them completed with success, and no workflow
# run for the commit is still queued or running. A stub gh on PATH answers the two reads as
# `gh api ... --jq` prints them (check runs: "<status> <conclusion> <url>"; workflow runs:
# "<status> <name> <url>") and records the arguments of each call, so the test also checks that
# both calls are reads of the right endpoints, of every attempt and every page.
# local_checks runs with git and origin stubbed: a refused gate stops it, and a passed gate lets it
# go on to its dist/ checks. Then the origin half runs against a scratch origin and clone: before
# origin/main's deploy.sh holds the gate line, a commit on origin/main or origin/build/demo
# deploys; after, origin/main alone; a commit on another branch, on a branch origin deleted, or
# behind an origin it cannot fetch never does.
#
# Usage: scripts/test/test_deploy_gate.sh
# bash 3.2 (macOS) or later.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-deploy-gate-test.XXXXXX")
trap 'rm -rf "${work}"' EXIT

# shellcheck source=deploy/deploy.sh
source "${root}/deploy/deploy.sh" # functions only: deploy.sh runs main when executed
set +e

sha=0123456789abcdef0123456789abcdef01234567
bin=${work}/bin
mkdir -p "${bin}" "${work}/empty" # empty: a PATH without gh
cat >"${bin}/gh" <<'EOF'
#!/bin/bash
# Stub gh: records each call's arguments, then answers the check-runs read with STUB_RUNS and exit
# STUB_RC, and the workflow-runs read with STUB_WORKFLOWS and exit STUB_WRC.
{ printf '%s\n' "$@"; echo '--'; } >>"${STUB_ARGS}"
case "$*" in
*check-runs*)
	if [[ -n "${STUB_RUNS}" ]]; then printf '%s\n' "${STUB_RUNS}"; fi
	exit "${STUB_RC:-0}"
	;;
*actions/runs*)
	if [[ -n "${STUB_WORKFLOWS}" ]]; then printf '%s\n' "${STUB_WORKFLOWS}"; fi
	exit "${STUB_WRC:-0}"
	;;
*) exit 9 ;;
esac
EOF
chmod 755 "${bin}/gh"
url=https://github.com/economyofwisdom/communitytokens.org/actions/runs
done_ci="completed ci ${url}/100"
export STUB_ARGS=${work}/gh-args STUB_RUNS='' STUB_RC=0 STUB_WORKFLOWS=${done_ci} STUB_WRC=0
path_with_gh=${bin}:${PATH}

passed=0
failed=0
pass() {
	printf 'ok    %s\n' "$1"
	passed=$((passed + 1))
}
fail() {
	printf 'FAIL  %s\n' "$1"
	sed 's/^/      /' "${work}/out"
	failed=$((failed + 1))
}

# gate RUNS [RC [WORKFLOWS [WRC]]]: ci_green on sha with the stub answering RUNS (exit RC) for the
# check runs and WORKFLOWS (exit WRC) for the workflow runs.
gate() {
	: >"${STUB_ARGS}"
	STUB_RUNS=$1 STUB_RC=${2:-0} STUB_WORKFLOWS=${3-${done_ci}} STUB_WRC=${4:-0} PATH=${path_with_gh} \
		ci_green "${sha}" >"${work}/out" 2>&1
}
says() { grep -q -F -- "$1" "${work}/out"; }

if gate "completed success ${url}/1" && says "1 of 1 attempts"; then
	pass "one successful attempt passes and says how many attempts it read"
else
	fail "one successful attempt passes and says how many attempts it read"
fi
if gate "completed success ${url}/1
completed success ${url}/2" && says "2 of 2 attempts"; then
	pass "two successful attempts pass"
else
	fail "two successful attempts pass"
fi
if ! gate "completed success ${url}/1
completed failure ${url}/2" && says "${url}/2" && says "failure"; then
	pass "a failed attempt among successful ones refuses and names it"
else
	fail "a failed attempt among successful ones refuses and names it"
fi
# Attempt 1 failed and "Re-run failed jobs" passed: both attempts count.
if ! gate "completed failure ${url}/3
completed success ${url}/3" && says "1 of 2 ci-status attempts"; then
	pass "a re-run that passed does not hide the attempt that failed"
else
	fail "a re-run that passed does not hide the attempt that failed"
fi
if ! gate "in_progress none ${url}/4" && says "${url}/4"; then
	pass "a ci-status still in progress refuses"
else
	fail "a ci-status still in progress refuses"
fi
if ! gate "completed cancelled ${url}/5"; then pass "a cancelled attempt refuses"; else fail "a cancelled attempt refuses"; fi
if ! gate "" && says "no ci-status check run"; then
	pass "no ci-status at all refuses"
else
	fail "no ci-status at all refuses"
fi
if ! gate "" 1 && says "could not read the ci-status"; then
	pass "a failed check-runs read refuses"
else
	fail "a failed check-runs read refuses"
fi
# A second CI run on the same commit counts before its ci-status job exists.
if ! gate "completed success ${url}/6" 0 "${done_ci}
in_progress ci ${url}/7" && says "${url}/7" && says "in_progress"; then
	pass "a workflow run still in progress refuses, though every ci-status so far succeeded"
else
	fail "a workflow run still in progress refuses, though every ci-status so far succeeded"
fi
if ! gate "completed success ${url}/6" 0 "queued ci ${url}/8" && says "${url}/8"; then
	pass "a queued workflow run refuses"
else
	fail "a queued workflow run refuses"
fi
if ! gate "completed success ${url}/6" 0 "" 1 && says "could not read the workflow runs"; then
	pass "a failed workflow-runs read refuses"
else
	fail "a failed workflow-runs read refuses"
fi
if ! PATH=${work}/empty ci_green "${sha}" >"${work}/out" 2>&1 && says "gh is not installed"; then
	pass "a missing gh refuses"
else
	fail "a missing gh refuses"
fi

# Both calls are reads of every page: gh api --paginate on the commit's ci-status check runs, every
# attempt (filter=all), and on its workflow runs, with no method, field or input flag.
gate "completed success ${url}/1" >/dev/null 2>&1
want_runs="repos/economyofwisdom/communitytokens.org/commits/${sha}/check-runs?check_name=ci-status&filter=all&per_page=100"
want_workflows="repos/economyofwisdom/communitytokens.org/actions/runs?head_sha=${sha}&per_page=100"
calls=$(grep -c -x -- '--' "${STUB_ARGS}")
pages=$(grep -c -x -- '--paginate' "${STUB_ARGS}")
apis=$(grep -c -x -- 'api' "${STUB_ARGS}")
if [[ "${calls}" = 2 && "${apis}" = 2 && "${pages}" = 2 ]] &&
	grep -q -x -F -- "${want_runs}" "${STUB_ARGS}" && grep -q -x -F -- "${want_workflows}" "${STUB_ARGS}" &&
	! grep -q -E -- '^(-X|--method|-f|-F|--field|--raw-field|--input)' "${STUB_ARGS}"; then
	pass "the gate reads every attempt and every workflow run of the commit, all pages, with GETs"
else
	cp "${STUB_ARGS}" "${work}/out"
	fail "the gate reads every attempt and every workflow run of the commit, all pages, with GETs"
fi

# The release workflow (deploy/release-gate.sh) names its repository and its own run: the gate reads
# that repository, and the run asking is the one in-progress run it leaves out.
: >"${STUB_ARGS}"
if STUB_RUNS="completed success ${url}/1" STUB_WORKFLOWS="in_progress release ${url}/42" PATH=${path_with_gh} \
	ci_green "${sha}" example/fork 42 >"${work}/out" 2>&1 &&
	grep -q -x -F -- "repos/example/fork/commits/${sha}/check-runs?check_name=ci-status&filter=all&per_page=100" "${STUB_ARGS}" &&
	grep -q -x -F -- "repos/example/fork/actions/runs?head_sha=${sha}&per_page=100" "${STUB_ARGS}"; then
	pass "a named repository is the one read, and the asking run does not count as still going"
else
	fail "a named repository is the one read, and the asking run does not count as still going"
fi
if ! STUB_RUNS="completed success ${url}/1" STUB_WORKFLOWS="in_progress release ${url}/42
in_progress ci ${url}/420" PATH=${path_with_gh} ci_green "${sha}" example/fork 42 >"${work}/out" 2>&1 &&
	says "${url}/420"; then
	pass "another run still going refuses beside the asking run"
else
	fail "another run still going refuses beside the asking run"
fi

# local_checks: a clean tree at a pushed commit. The gate decides whether it reaches dist/.
local_check_run() { # local_check_run RUNS: local_checks in a subshell with git and origin stubbed
	(
		git() {
			case "$1" in
			status) return 0 ;;
			rev-parse) if [[ "$*" = *--short* ]]; then echo "${sha:0:7}"; else echo "${sha}"; fi ;;
			*) command git "$@" ;;
			esac
		}
		origin_gate() { gate_branch=build/demo; }
		dist=${work}/no-dist
		STUB_RUNS=$1 PATH=${path_with_gh} local_checks
	) >"${work}/out" 2>&1
}
if ! local_check_run "completed failure ${url}/9" && says "ci-status" && ! says "dist/"; then
	pass "local_checks stops at a refused gate, before dist/"
else
	fail "local_checks stops at a refused gate, before dist/"
fi
if ! local_check_run "completed success ${url}/10" && says "dist/ct-gateway-linux-arm64 is missing"; then
	pass "local_checks goes on to dist/ once the gate passes"
else
	fail "local_checks goes on to dist/ once the gate passes"
fi

# Past the gate, dist/install.sh must be deploy/install.sh stamped with this commit, the agent
# version and dist/'s agents (ADR 0046). A stamped copy passes on to the agent's version line,
# which the stand-in agents here do not print.
fake_dist() { # fake_dist DIR: every file deploy.sh needs, with SHA256SUMS and BUILDINFO to match
	local f version
	mkdir -p "$1"
	for f in ${GATEWAYS} ${AGENTS} ${EXECS}; do printf '#!/bin/sh\necho %s\n' "${f}" >"$1/${f}"; done
	chmod 0755 "$1"/ct-*
	version=$(sed -n 's/^[[:space:]]*Version[[:space:]]*= "\([^"]*\)"$/\1/p' "${root}/internal/agent/agent.go")
	"${root}/scripts/stamp-install.sh" "$1" "${version}" "${sha:0:7}" >"$1/install.sh"
	for f in ${LICENCES}; do printf 'licence texts\n' >"$1/${f}"; done
	(cd "$1" && shasum -a 256 ct-* install.sh LICENSE THIRD_PARTY_NOTICES >SHA256SUMS)
	printf 'revision %s\n' "${sha:0:7}" >"$1/BUILDINFO"
}
dist_check_run() { # dist_check_run DIR: local_checks with a green gate, on dist DIR
	(
		git() {
			case "$1" in
			status) return 0 ;;
			rev-parse) if [[ "$*" = *--short* ]]; then echo "${sha:0:7}"; else echo "${sha}"; fi ;;
			*) command git "$@" ;;
			esac
		}
		origin_gate() { gate_branch=build/demo; }
		dist=$1
		STUB_RUNS="completed success ${url}/11" PATH=${path_with_gh} local_checks
	) >"${work}/out" 2>&1
}
fake_dist "${work}/dist-stamped"
if ! dist_check_run "${work}/dist-stamped" && says "where HEAD needs" && ! says "dist/install.sh"; then
	pass "a dist/install.sh stamped with this commit and dist/'s agents passes"
else
	fail "a dist/install.sh stamped with this commit and dist/'s agents passes"
fi
fake_dist "${work}/dist-raw"
cp "${root}/deploy/install.sh" "${work}/dist-raw/install.sh"
(cd "${work}/dist-raw" && shasum -a 256 ct-* install.sh >SHA256SUMS)
if ! dist_check_run "${work}/dist-raw" && says "dist/install.sh is not deploy/install.sh stamped"; then
	pass "an unstamped dist/install.sh is refused"
else
	fail "an unstamped dist/install.sh is refused"
fi
fake_dist "${work}/dist-swapped"
printf '#!/bin/sh\necho swapped\n' >"${work}/dist-swapped/ct-agent-linux-amd64"
(cd "${work}/dist-swapped" && shasum -a 256 ct-* install.sh >SHA256SUMS)
if ! dist_check_run "${work}/dist-swapped" && says "dist/install.sh is not deploy/install.sh stamped"; then
	pass "a dist/ whose agent differs from the checksum its install.sh carries is refused"
else
	fail "a dist/ whose agent differs from the checksum its install.sh carries is refused"
fi

# The origin half of the gate, in a scratch origin and clone. Once origin/main's deploy.sh holds
# the gate line, a deploy needs its commit on origin/main; until then, on origin/main or
# origin/build/demo, and never on another branch. origin's branches come from `git ls-remote`
# after a pruning fetch. local_checks runs in the clone with ci-status green, so a commit the
# origin half accepts reaches the dist/ checks.
gate_line='readonly RELEASE_GATE=origin-main'
deploy_sh=${root}/deploy/deploy.sh
lines=$(grep -c -x -F -- "${gate_line}" "${deploy_sh}")
if [[ "${lines}" = 1 ]]; then
	pass "deploy/deploy.sh holds the gate line once, so the gate tightens when it reaches origin/main"
else
	: >"${work}/out"
	fail "deploy/deploy.sh holds the gate line once, so the gate tightens when it reaches origin/main"
fi
gitc() {
	git -c user.name=test_deploy_gate -c user.email=test-deploy-gate@example.invalid -c commit.gpgsign=false \
		-c core.hooksPath="${work}/nohooks" -C "${clone}" "$@"
}
origin=${work}/origin.git
clone=${work}/clone
git init -q --bare "${origin}"
git -C "${origin}" symbolic-ref HEAD refs/heads/main
git clone -q "${origin}" "${clone}" 2>/dev/null
gitc symbolic-ref HEAD refs/heads/main # whatever init.defaultBranch says
mkdir -p "${clone}/deploy"
# deploy.sh as main holds it before this gate reaches it: the gate line left out.
grep -v -x -F -- "${gate_line}" "${deploy_sh}" >"${clone}/deploy/deploy.sh"
gitc add deploy/deploy.sh
gitc commit -q -m "base"
gitc push -q origin HEAD:refs/heads/main
gitc checkout -q -b build/demo
gitc commit -q --allow-empty -m "demo work"
gitc push -q origin HEAD:refs/heads/build/demo
demo=$(gitc rev-parse HEAD)
gitc checkout -q -b fix/x main
gitc commit -q --allow-empty -m "unmerged work"
gitc push -q origin HEAD:refs/heads/fix/x
unmerged=$(gitc rev-parse HEAD)
main_before=$(gitc rev-parse main)

deploy_at() { # deploy_at COMMIT: local_checks in the clone at COMMIT, every ci-status attempt green
	gitc checkout -q --detach "$1"
	(
		root=${clone}
		dist=${work}/no-dist
		STUB_RUNS="completed success ${url}/20" PATH=${path_with_gh} local_checks
	) >"${work}/out" 2>&1
}
reached_dist() { says "dist/ct-gateway-linux-arm64 is missing"; }
expect_deploy() { # expect_deploy NAME COMMIT accepted|refused [MESSAGE]
	local name=$1 commit=$2 want=$3 message=${4:-}
	deploy_at "${commit}"
	if [[ "${want}" = accepted ]] && reached_dist && says "${message}"; then
		pass "${name}"
	elif [[ "${want}" = refused ]] && ! reached_dist && ! says "ci-status" && says "${message}"; then
		pass "${name}"
	else
		fail "${name}"
	fi
}

expect_deploy "before main holds the gate: a commit on origin/build/demo deploys" "${demo}" accepted \
	"is on origin/build/demo"
expect_deploy "before main holds the gate: a commit on origin/main deploys" "${main_before}" accepted \
	"is on origin/main"
expect_deploy "before main holds the gate: a commit on another branch is refused" "${unmerged}" refused \
	"is on neither origin/main nor origin/build/demo"
# origin drops build/demo; the clone's origin/build/demo ref stays until a pruning fetch.
git -C "${origin}" update-ref -d refs/heads/build/demo
expect_deploy "a branch origin deleted counts for nothing, whatever the clone's refs say" "${demo}" refused \
	"is on neither origin/main nor origin/build/demo"
gitc push -q origin "${demo}:refs/heads/build/demo"
gitc remote set-url origin "${work}/no-such-origin.git"
expect_deploy "an origin it cannot fetch refuses" "${demo}" refused "could not fetch or list origin"
gitc remote set-url origin "${origin}"

# main gains this deploy.sh, with the gate line.
gitc checkout -q main
cp "${deploy_sh}" "${clone}/deploy/deploy.sh"
gitc commit -q --allow-empty -a -m "the release gate reaches main"
gitc push -q origin HEAD:refs/heads/main
main_after=$(gitc rev-parse HEAD)
expect_deploy "once main holds the gate: a commit on origin/main deploys" "${main_after}" accepted \
	"is on origin/main"
expect_deploy "once main holds the gate: a commit only on origin/build/demo is refused" "${demo}" refused \
	"is not on origin/main"
expect_deploy "once main holds the gate: a commit on another branch is refused" "${unmerged}" refused \
	"is not on origin/main"

printf '%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
