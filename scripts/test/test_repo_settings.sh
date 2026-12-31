#!/usr/bin/env bash
# Tests for scripts/repo-settings.sh check. A fake gh on PATH serves fixture
# JSON, so no test touches the network. Usage: scripts/test/test_repo_settings.sh
# Functions here return a status and are called in conditions on purpose, and the
# explicit checks after each call replace set -e, so SC2310 and SC2312 are off.
# shellcheck disable=SC2310,SC2312
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="${here}/../repo-settings.sh"
# The fake gh runs jq from scripts/tools.lock, as every gate tool does; tools.sh checks its SHA-256.
JQ=$("${here}/../tools.sh" path jq)
export JQ
work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT
passed=0
failed=0

# Fake gh: `gh api [-X METHOD] <url> [--jq <filter>] [--input -] [-F/-f k=v]...`.
# Every call is appended to ${GHLOG} (method, url, stdin body when --input is
# given). The fixture for a url is the file fix/<url with / as _>; a file named
# <that>.err holds an error message and makes gh exit 1, as the real one does.
# A write to a url with a <that>.refuse file fails the same way. A fixture that
# is not valid JSON makes jq (${JQ}), and so gh, fail.
mkdir -p "${work}/bin"
cat >"${work}/bin/gh" <<'FAKE'
#!/usr/bin/env bash
shift
method=GET
url=""
filter=""
input=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    -X) method=$2; shift ;;
    --jq) filter=$2; shift ;;
    --input) input=$2; shift ;;
    -F | -f) shift ;;
    *) url=$1 ;;
  esac
  shift
done
name=$(printf '%s' "${url}" | tr / _)
if [[ "${method}" != GET ]]; then
  body=""
  if [[ "${input}" = "-" ]]; then body=$(cat); fi
  echo "${method} ${url} ${body}" >>"${GHLOG:-/dev/null}"
  if [[ -f "${FIX}/${name}.refuse" ]]; then
    cat "${FIX}/${name}.refuse" >&2
    exit 1
  fi
  echo '{}'
  exit 0
fi
echo "GET ${url}" >>"${GHLOG:-/dev/null}"
if [[ -f "${FIX}/${name}.err" ]]; then
  cat "${FIX}/${name}.err" >&2
  exit 1
fi
[[ -f "${FIX}/${name}" ]] || { echo "gh: no fixture ${name}" >&2; exit 1; }
if [[ -n "${filter}" ]]; then "${JQ}" -r "${filter}" "${FIX}/${name}"; else cat "${FIX}/${name}"; fi
FAKE
chmod +x "${work}/bin/gh"

# good_fixtures <dir>: every setting at its wanted value.
good_fixtures() {
  local d=$1 p="repos_economyofwisdom_communitytokens.org"
  rm -rf "${d}"
  mkdir -p "${d}"
  printf '%s' '{"allow_squash_merge":true,"allow_merge_commit":true,"allow_rebase_merge":false,"allow_auto_merge":false,"delete_branch_on_merge":true,"squash_merge_commit_title":"PR_TITLE","squash_merge_commit_message":"PR_BODY"}' >"${d}/${p}"
  printf '%s' '{"enabled":true,"allowed_actions":"selected","sha_pinning_required":true}' >"${d}/${p}_actions_permissions"
  printf '%s' '{"github_owned_allowed":true,"verified_allowed":false,"patterns_allowed":[]}' >"${d}/${p}_actions_permissions_selected-actions"
  printf '%s' '{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}' >"${d}/${p}_actions_permissions_workflow"
  printf '' >"${d}/${p}_vulnerability-alerts"
  printf '%s' '{"enabled":true,"paused":false}' >"${d}/${p}_automated-security-fixes"
  printf '%s' '{"enabled":true,"enforced_by_owner":false}' >"${d}/${p}_immutable-releases"
}

pfx="repos_economyofwisdom_communitytokens.org"

# run_check <fixture dir>: sets out and rc.
run_check() {
  rc=0
  out=$(PATH="${work}/bin:${PATH}" FIX="$1" "${script}" check 2>&1) || rc=$?
}

pass() { passed=$((passed + 1)); }
fail() {
  failed=$((failed + 1))
  echo "FAIL $*"
}

# All good.
good_fixtures "${work}/good"
run_check "${work}/good"
if [[ "${rc}" -eq 0 && "${out}" == *"matches"* ]]; then pass; else fail "all good: rc ${rc}: ${out}"; fi

# One drift: merge commits turned off. Exactly that setting is named.
good_fixtures "${work}/drift"
sed -i.bak 's/"allow_merge_commit":true/"allow_merge_commit":false/' "${work}/drift/${pfx}"
run_check "${work}/drift"
if [[ "${rc}" -eq 1 && "${out}" == *"DRIFT merge commits allowed: expected true, found false"* && "${out}" != *"DRIFT squash"* ]]; then
  pass
else
  fail "one drift: rc ${rc}: ${out}"
fi

# Dependabot alerts off: the 404 body names it disabled.
good_fixtures "${work}/vuln"
printf '%s' '{"message":"Vulnerability alerts are disabled."} (HTTP 404)' >"${work}/vuln/${pfx}_vulnerability-alerts.err"
run_check "${work}/vuln"
if [[ "${rc}" -eq 1 && "${out}" == *"DRIFT Dependabot alerts: expected on, found off"* ]]; then pass; else fail "alerts off: rc ${rc}: ${out}"; fi

# An API error fails closed: a 500 on the Actions policy counts as drift.
good_fixtures "${work}/err"
printf '%s' 'gh: Server Error (HTTP 500)' >"${work}/err/${pfx}_actions_permissions.err"
run_check "${work}/err"
if [[ "${rc}" -eq 1 && "${out}" == *"DRIFT allowed actions: UNREADABLE"*"HTTP 500"* ]]; then pass; else fail "api error: rc ${rc}: ${out}"; fi

# A missing fixture (gh itself failing) also fails closed.
good_fixtures "${work}/gone"
rm "${work}/gone/${pfx}_immutable-releases"
run_check "${work}/gone"
if [[ "${rc}" -ne 0 ]]; then pass; else fail "missing read passed: ${out}"; fi

# A token that cannot read the Actions settings: exit 3 and the limitation.
good_fixtures "${work}/token"
printf '%s' 'gh: Resource not accessible by integration (HTTP 403)' >"${work}/token/${pfx}_actions_permissions.err"
run_check "${work}/token"
if [[ "${rc}" -eq 3 && "${out}" == *"UNREAD allowed actions"* && "${out}" == *"could not be read"* ]]; then pass; else fail "403: rc ${rc}: ${out}"; fi

# Drift outranks an unreadable setting.
printf '%s' 'gh: Resource not accessible by integration (HTTP 403)' >"${work}/drift/${pfx}_actions_permissions.err"
run_check "${work}/drift"
if [[ "${rc}" -eq 1 ]]; then pass; else fail "drift and 403: rc ${rc}: ${out}"; fi

# A null field is a failure of its own, apart from a 403: a renamed API field
# must fail even where unreadable settings are tolerated.
good_fixtures "${work}/null"
printf '%s' '{"allow_squash_merge":true}' >"${work}/null/${pfx}"
run_check "${work}/null"
if [[ "${rc}" -eq 1 && "${out}" == *"DRIFT merge commits allowed: UNREADABLE:"*"no value"* && "${out}" != *"UNREAD "* ]]; then pass; else fail "null field: rc ${rc}: ${out}"; fi

# A token that cannot read the repository's merge rows has checked nothing: drift.
good_fixtures "${work}/merge403"
printf '%s' 'gh: Resource not accessible by integration (HTTP 403)' >"${work}/merge403/${pfx}.err"
run_check "${work}/merge403"
if [[ "${rc}" -eq 1 && "${out}" == *"DRIFT squash merges allowed"* ]]; then pass; else fail "merge rows 403: rc ${rc}: ${out}"; fi

# jq failing on a body that is not JSON fails closed.
good_fixtures "${work}/badjson"
printf '%s' 'not json' >"${work}/badjson/${pfx}_actions_permissions_workflow"
run_check "${work}/badjson"
if [[ "${rc}" -eq 1 && "${out}" == *"DRIFT default workflow permissions: UNREADABLE"* ]]; then pass; else fail "jq failure: rc ${rc}: ${out}"; fi

# check.sh's repo-settings stage, with and without REPO_SETTINGS_ALLOW_UNREADABLE.
# check.sh asks go for the pinned toolchain before any stage; a fake go answers
# with the version go.mod pins, so the test needs no toolchain download.
want=$(awk '$1 == "toolchain" { print $2 }' "${here}/../../go.mod")
cat >"${work}/bin/go" <<GOFAKE
#!/usr/bin/env bash
case "\$1 \$2" in
  "env GOROOT") echo "${work}/goroot" ;;
  "env GOVERSION") echo "${want}" ;;
  *) exit 1 ;;
esac
GOFAKE
chmod +x "${work}/bin/go"
run_stage() {
  local fix=$1 allow=$2
  rc=0
  out=$(cd "${here}/../.." && PATH="${work}/bin:${PATH}" FIX="${fix}" REPO_SETTINGS_ALLOW_UNREADABLE="${allow}" ./check.sh repo-settings 2>&1) || rc=$?
}
run_stage "${work}/good" ""
if [[ "${rc}" -eq 0 ]]; then pass; else fail "stage all good: rc ${rc}: ${out}"; fi
run_stage "${work}/drift" 1
if [[ "${rc}" -ne 0 ]]; then pass; else fail "stage drift passed with allow: ${out}"; fi
# Actions rows unreadable, merge rows readable.
run_stage "${work}/token" ""
if [[ "${rc}" -ne 0 ]]; then pass; else fail "stage unreadable passed without allow: ${out}"; fi
run_stage "${work}/token" 1
if [[ "${rc}" -eq 0 && "${out}" == *"cannot read every setting"* ]]; then pass; else fail "stage merge rows readable with allow: rc ${rc}: ${out}"; fi
# Every read refused: nothing was checked, so the stage fails even with allow.
good_fixtures "${work}/all403"
for f in "${work}"/all403/*; do
  mv "${f}" "${f}.keep"
  printf '%s' 'gh: Resource not accessible by integration (HTTP 403)' >"${f}.err"
done
run_stage "${work}/all403" 1
if [[ "${rc}" -ne 0 ]]; then pass; else fail "stage all unreadable passed with allow: ${out}"; fi
run_stage "${work}/null" 1
if [[ "${rc}" -ne 0 ]]; then pass; else fail "stage null field passed with allow: ${out}"; fi
run_stage "${work}/merge403" 1
if [[ "${rc}" -ne 0 ]]; then pass; else fail "stage merge rows 403 passed with allow: ${out}"; fi

# apply: seven calls, patterns_allowed sent as an empty array, a second run
# repeats the same calls and succeeds, and a refusal gives a non-zero exit.
run_apply() {
  rc=0
  : >"${work}/gh.log"
  out=$(PATH="${work}/bin:${PATH}" FIX="$1" GHLOG="${work}/gh.log" "${script}" apply 2>&1) || rc=$?
}
good_fixtures "${work}/apply"
run_apply "${work}/apply"
first=$(cat "${work}/gh.log")
if [[ "${rc}" -eq 0 && "$(grep -c . "${work}/gh.log")" -eq 7 ]]; then pass; else fail "apply: rc ${rc}: ${out}"; fi
if grep -q '/actions/permissions/selected-actions {"github_owned_allowed":true,"verified_allowed":false,"patterns_allowed":\[\]}' "${work}/gh.log"; then pass; else fail "apply did not send patterns_allowed []: ${first}"; fi
run_apply "${work}/apply"
if [[ "${rc}" -eq 0 && "$(cat "${work}/gh.log")" == "${first}" ]]; then pass; else fail "apply second run differs: rc ${rc}"; fi
printf '%s' 'gh: Upgrade (HTTP 403)' >"${work}/apply/${pfx}_immutable-releases.refuse"
run_apply "${work}/apply"
if [[ "${rc}" -ne 0 && "${out}" == *"REFUSED immutable releases"*"HTTP 403"* && "$(grep -c . "${work}/gh.log")" -eq 7 ]]; then pass; else fail "apply refusal: rc ${rc}: ${out}"; fi

# No subcommand is a usage error.
rc=0
"${script}" >/dev/null 2>&1 || rc=$?
if [[ "${rc}" -ne 0 ]]; then pass; else fail "no subcommand passed"; fi

echo "test_repo_settings: ${passed} passed, ${failed} failed"
[[ "${failed}" -eq 0 ]]
