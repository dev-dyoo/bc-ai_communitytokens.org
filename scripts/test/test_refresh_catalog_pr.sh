#!/bin/bash
# shellcheck disable=SC2310 # the test calls its helpers in conditions to read their status
# Tests scripts/refresh-catalog-pr.sh, which the refresh-catalog workflow's publish job runs with a
# GitHub App's token, and a maintainer runs by hand from the refresh job's artifact. Each case gets
# a scratch bare origin whose main holds a catalog, a clone of main alone (as actions/checkout
# makes it: no ref for the refresh branch), and a fake gh first on PATH that logs its arguments and
# the body file it was given. The cases: a new branch gets pushed and a pull request created; an
# earlier bot run's branch behind a newer main gets replaced through the lease and its open pull
# request edited (the second-week case the old inline push failed with "stale info"); a fork's
# pull request from a branch of the same name left alone, with the bot's own opened or edited; a
# branch holding another person's commit, as author or as committer, stays as it was; a push that
# lost a race to another push is refused; and the refusals for a report without the attribution
# lines, a main whose catalog moved after the refresh read it, a catalog that already matches main,
# a shallow clone and a usage error.
#
# Usage: scripts/test/test_refresh_catalog_pr.sh
# bash 3.2 (macOS) or later.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
script=${root}/scripts/refresh-catalog-pr.sh
# The fake gh runs jq from scripts/tools.lock, as every gate tool does; tools.sh checks its SHA-256.
JQ=$("${root}/scripts/tools.sh" path jq)
export JQ
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-refresh-pr-test.XXXXXX")
trap 'rm -rf "${work}"' EXIT

# Git reads this file alone: no hooks, signing, identity or default branch from the computer.
mkdir -p "${work}/nohooks" "${work}/bin"
cat >"${work}/gitconfig" <<EOF
[init]
	defaultBranch = main
[commit]
	gpgsign = false
[core]
	hooksPath = ${work}/nohooks
[advice]
	detachedHead = false
EOF
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=${work}/gitconfig
unset GIT_AUTHOR_NAME GIT_AUTHOR_EMAIL GIT_COMMITTER_NAME GIT_COMMITTER_EMAIL EMAIL GH_REPO GH_HOST FAKE_PRS
real_git=$(command -v git)

cat >"${work}/bin/gh" <<'EOF'
#!/bin/bash
# Fake gh: logs each call's arguments on one line and copies a --body-file's text beside the log.
# pr list answers as GitHub does for its --head filter: FAKE_PRS (default []) is the JSON array of
# the open pull requests whose head branch has that name, from this repository or from a fork,
# newest first. The fake keeps the --json fields of each and runs the --jq expression on the result.
printf '%s\n' "$*" >>"${FAKE_GH_LOG}"
prev=
fields=
expr=
for a in "$@"; do
	case "${prev}" in
	--body-file) cat "${a}" >"${FAKE_GH_LOG}.body" ;;
	--json) fields=${a} ;;
	--jq) expr=${a} ;;
	esac
	prev=${a}
done
case "$1 $2" in
"pr list")
	listed=$("${JQ}" -c --arg f "${fields}" \
		'map(with_entries(select(.key as $k | $f | split(",") | index($k))))' <<<"${FAKE_PRS:-[]}") || exit 8
	if [[ -n "${expr}" ]]; then "${JQ}" -r "${expr}" <<<"${listed}" || exit 8; else printf '%s\n' "${listed}"; fi
	;;
"pr create") echo "https://github.com/example/catalog/pull/1" ;;
"pr edit") echo "https://github.com/example/catalog/pull/$3" ;;
*) exit 9 ;;
esac
EOF
chmod 755 "${work}/bin/gh"

branch=chore/refresh-model-catalog
target=internal/recommend/catalog.json
bot_name='refresh-bot[bot]'
bot_email='1001+refresh-bot[bot]@users.noreply.github.com'
token=selftest-app-token-4f1c9a
attribution='Source: Artificial Analysis (https://artificialanalysis.ai)'
notice='Model tiers and picks are derived by Community Tokens from Artificial Analysis data and do not represent the views or endorsement of Artificial Analysis.'
# Open pull requests as gh pr list --json gives them: the bot's own, from this repository's branch,
# and a stranger's, from a fork's branch of the same name.
own_pr='{"number":7,"isCrossRepository":false,"headRefName":"chore/refresh-model-catalog","headRepositoryOwner":{"login":"example-org"},"title":"chore(recommend): refresh Artificial Analysis model catalog"}'
fork_pr='{"number":12,"isCrossRepository":true,"headRefName":"chore/refresh-model-catalog","headRepositoryOwner":{"login":"example-squatter"},"title":"chore(recommend): refresh Artificial Analysis model catalog"}'

passed=0
failed=0
pass() {
	printf 'ok    %s\n' "$1"
	passed=$((passed + 1))
}
fail() {
	printf 'FAIL  %s\n' "$1"
	sed 's/^/      /' "${case_dir}/out" 2>/dev/null
	failed=$((failed + 1))
}

# as WHO GIT-ARGS...: git in the current case's seed clone as maintainer or bot.
as() {
	local who=$1
	shift
	if [[ "${who}" = bot ]]; then
		git -c user.name="${bot_name}" -c user.email="${bot_email}" -C "${seed}" "$@"
	else
		git -c user.name='Maintainer One' -c user.email=maintainer@example.invalid -C "${seed}" "$@"
	fi
}

# new_case NAME: a scratch origin whose main holds catalog v0, a seed clone to make history with, a
# synthetic refreshed catalog (v1) and report, and base, main's commit the refresh read.
new_case() {
	case_dir=${work}/$1
	origin=${case_dir}/origin.git
	seed=${case_dir}/seed
	mkdir -p "${case_dir}"
	git init -q --bare "${origin}"
	git -C "${origin}" symbolic-ref HEAD refs/heads/main
	git clone -q "${origin}" "${seed}" 2>/dev/null
	mkdir -p "${seed}/internal/recommend"
	printf '{"snapshot":"2026-12-14","models":[{"id":"example-alpha","score":41}]}\n' >"${seed}/${target}"
	printf 'readme\n' >"${seed}/README.md"
	as maintainer add -A
	as maintainer commit -q -m "chore: seed the catalog"
	as maintainer push -q origin HEAD:refs/heads/main
	base=$(as maintainer rev-parse HEAD)
	printf '{"snapshot":"2026-12-21","models":[{"id":"example-alpha","score":44}]}\n' >"${case_dir}/catalog.json"
	printf '%s\n\n%s\n\n- example-alpha: 41 to 44\n' "${attribution}" "${notice}" >"${case_dir}/report.md"
	: >"${case_dir}/gh.log"
}

# bot_branch: an earlier bot run's branch on origin: main plus one bot commit.
bot_branch() {
	as maintainer checkout -q -B "${branch}" origin/main
	printf '{"snapshot":"2026-12-07","models":[]}\n' >"${seed}/${target}"
	as bot commit -q -a -m "chore(recommend): refresh Artificial Analysis model catalog"
	as maintainer push -q --force origin "HEAD:refs/heads/${branch}"
	as maintainer checkout -q main
}

# advance_main: a maintainer's commit on origin's main that leaves the catalog as it is.
advance_main() {
	as maintainer checkout -q main
	as maintainer pull -q --ff-only origin main
	printf 'more\n' >>"${seed}/README.md"
	as maintainer commit -q -a -m "docs: a later change on main"
	as maintainer push -q origin HEAD:refs/heads/main
}

# fresh_clone: the publish job's checkout, main alone with its full history.
fresh_clone() {
	clone=${case_dir}/clone
	rm -rf "${clone}"
	git clone -q --single-branch --branch main "${origin}" "${clone}" 2>/dev/null
}

# run_pr [ARGS...]: the script in the clone with the bot identity and the fake gh; its output in
# out and its exit status in rc. Without ARGS it gets the case's catalog and report.
run_pr() {
	if [[ "$#" -eq 0 ]]; then set -- "${case_dir}/catalog.json" "${case_dir}/report.md"; fi
	rc=0
	(cd "${clone}" && PATH=${work}/bin:${PATH} GH_TOKEN=${token} FAKE_GH_LOG=${case_dir}/gh.log \
		REFRESH_GIT_NAME=${bot_name} REFRESH_GIT_EMAIL=${bot_email} REFRESH_BASE_SHA=${base} \
		"${script}" "$@") >"${case_dir}/out" 2>&1 || rc=$?
}

on_origin() { git -C "${origin}" rev-parse -q --verify "refs/heads/${branch}" 2>/dev/null; }
origin_main() { git -C "${origin}" rev-parse refs/heads/main; }
says() { grep -q -F -- "$1" "${case_dir}/out"; }
gh_called() { grep -q -E -- "$1" "${case_dir}/gh.log"; }
# branch_is_bot_refresh: origin's branch is one bot commit on origin's main holding the case's catalog.
branch_is_bot_refresh() {
	local tip parent main who
	tip=$(on_origin) || return 1
	parent=$(git -C "${origin}" rev-parse "${tip}^") || return 1
	main=$(origin_main) || return 1
	[[ "${parent}" = "${main}" ]] || return 1
	who=$(git -C "${origin}" log -1 --format='%an|%ae|%cn|%ce' "${tip}") || return 1
	[[ "${who}" = "${bot_name}|${bot_email}|${bot_name}|${bot_email}" ]] || return 1
	git -C "${origin}" show "${tip}:${target}" | cmp -s - "${case_dir}/catalog.json"
}
# branch_at SHA: origin's branch points at SHA.
branch_at() {
	local tip
	tip=$(on_origin) || return 1
	[[ "${tip}" = "$1" ]]
}

# (a) First week: no branch on origin.
new_case a
fresh_clone
run_pr
if [[ "${rc}" -eq 0 ]] && branch_is_bot_refresh &&
	gh_called "^pr list .*--head ${branch}" &&
	gh_called "^pr create .*--base main" && gh_called "^pr create .*--head ${branch}" &&
	! gh_called '^pr edit' && cmp -s "${case_dir}/gh.log.body" "${case_dir}/report.md"; then
	pass "a new branch: one bot commit on main is pushed and a pull request created with the report as its body"
else
	cat "${case_dir}/gh.log" >>"${case_dir}/out"
	fail "a new branch: one bot commit on main is pushed and a pull request created with the report as its body"
fi
url=$(git -C "${clone}" remote get-url origin)
if [[ "${url}" = "${origin}" ]] &&
	! grep -r -q -F -- "${token}" "${clone}/.git" "${origin}"; then
	pass "the token stays out of the remote URL and every file in the clone and origin"
else
	fail "the token stays out of the remote URL and every file in the clone and origin"
fi

# (b) Second week: an earlier bot run's branch, behind a newer main, with an open pull request.
new_case b
bot_branch
advance_main
fresh_clone
FAKE_PRS="[${own_pr}]" run_pr
if [[ "${rc}" -eq 0 ]] && branch_is_bot_refresh && gh_called '^pr edit 7 .*--body-file' &&
	! gh_called '^pr create' && cmp -s "${case_dir}/gh.log.body" "${case_dir}/report.md"; then
	pass "an earlier bot branch behind main, its pull request open: the push succeeds and gh pr edit sets the body"
else
	cat "${case_dir}/gh.log" >>"${case_dir}/out"
	fail "an earlier bot branch behind main, its pull request open: the push succeeds and gh pr edit sets the body"
fi
# Third week: the branch this script pushed, main moved on again.
: >"${case_dir}/gh.log"
printf '{"snapshot":"2026-12-28","models":[{"id":"example-alpha","score":47}]}\n' >"${case_dir}/catalog.json"
advance_main
fresh_clone
FAKE_PRS="[${own_pr}]" run_pr
if [[ "${rc}" -eq 0 ]] && branch_is_bot_refresh && gh_called '^pr edit 7 ' && ! gh_called '^pr create'; then
	pass "the branch this script pushed a week before is replaced the same way"
else
	fail "the branch this script pushed a week before is replaced the same way"
fi

# (b2) A fork's pull request from a branch named chore/refresh-model-catalog. gh pr list --head
# matches the branch name in every repository, so GitHub lists it beside the bot's own.
new_case b2
fresh_clone
FAKE_PRS="[${fork_pr}]" run_pr
if [[ "${rc}" -eq 0 ]] && branch_is_bot_refresh && gh_called "^pr create .*--head ${branch}" &&
	! gh_called '^pr edit'; then
	pass "a fork's pull request from a branch of the same name is left alone, and gh pr create opens the bot's own"
else
	cat "${case_dir}/gh.log" >>"${case_dir}/out"
	fail "a fork's pull request from a branch of the same name is left alone, and gh pr create opens the bot's own"
fi
# The next week, the fork's pull request is the newer of the two and comes first in the list.
: >"${case_dir}/gh.log"
printf '{"snapshot":"2026-12-28","models":[{"id":"example-alpha","score":47}]}\n' >"${case_dir}/catalog.json"
advance_main
fresh_clone
FAKE_PRS="[${fork_pr},${own_pr}]" run_pr
if [[ "${rc}" -eq 0 ]] && branch_is_bot_refresh && gh_called '^pr edit 7 .*--body-file' &&
	! gh_called '^pr edit 12' && ! gh_called '^pr create'; then
	pass "with a newer fork pull request listed first, gh pr edit sets the body of the bot's own"
else
	cat "${case_dir}/gh.log" >>"${case_dir}/out"
	fail "with a newer fork pull request listed first, gh pr edit sets the body of the bot's own"
fi

# (c) A maintainer's commit on the branch, as author, then as committer of an amended bot commit.
new_case c
bot_branch
as maintainer fetch -q origin
as maintainer checkout -q -B "${branch}" "origin/${branch}"
printf '{"snapshot":"2026-12-14","models":[],"note":"hand edit"}\n' >"${seed}/${target}"
as maintainer commit -q -a -m "fix(recommend): a maintainer's edit"
as maintainer push -q origin "HEAD:refs/heads/${branch}"
before=$(on_origin)
fresh_clone
run_pr
if [[ "${rc}" -eq 1 ]] && branch_at "${before}" && says "maintainer@example.invalid" &&
	! gh_called '^pr (create|edit)'; then
	pass "a branch holding another author's commit is refused, exit 1, and stays as it was on origin"
else
	fail "a branch holding another author's commit is refused, exit 1, and stays as it was on origin"
fi
new_case c2
bot_branch
as maintainer fetch -q origin
as maintainer checkout -q -B "${branch}" "origin/${branch}"
printf '{"snapshot":"2026-12-14","models":[],"note":"amended"}\n' >"${seed}/${target}"
as maintainer commit -q -a --amend --no-edit
as maintainer push -q --force origin "HEAD:refs/heads/${branch}"
before=$(on_origin)
fresh_clone
run_pr
if [[ "${rc}" -eq 1 ]] && branch_at "${before}" && says "maintainer@example.invalid" &&
	! gh_called '^pr (create|edit)'; then
	pass "a bot commit a maintainer amended (bot author, maintainer committer) is refused the same way"
else
	fail "a bot commit a maintainer amended (bot author, maintainer committer) is refused the same way"
fi

# (d) Another push moves origin's branch after the script read it: the lease refuses the push.
new_case d
bot_branch
racer=${case_dir}/racer
git clone -q "${origin}" "${racer}" 2>/dev/null
git -C "${racer}" checkout -q -B "${branch}" origin/main
printf '{"snapshot":"2026-12-21","models":[],"note":"the other run"}\n' >"${racer}/${target}"
git -C "${racer}" -c user.name="${bot_name}" -c user.email="${bot_email}" commit -q -a -m "chore: the other run"
raced=$(git -C "${racer}" rev-parse HEAD)
cat >"${case_dir}/git" <<EOF
#!/bin/bash
# git, except that a push first lets the racer push to origin's branch.
for a in "\$@"; do
	if [[ "\${a}" = push ]]; then
		"${real_git}" -C "${racer}" push -q --force origin "HEAD:refs/heads/${branch}"
		break
	fi
done
exec "${real_git}" "\$@"
EOF
chmod 755 "${case_dir}/git"
fresh_clone
rc=0
(cd "${clone}" && PATH=${case_dir}:${work}/bin:${PATH} GH_TOKEN=${token} FAKE_GH_LOG=${case_dir}/gh.log \
	REFRESH_GIT_NAME=${bot_name} REFRESH_GIT_EMAIL=${bot_email} REFRESH_BASE_SHA=${base} \
	"${script}" "${case_dir}/catalog.json" "${case_dir}/report.md") >"${case_dir}/out" 2>&1 || rc=$?
if [[ "${rc}" -ne 0 ]] && branch_at "${raced}" && ! gh_called '^pr (create|edit)'; then
	pass "a push that lost a race to another push is refused, and origin keeps the other push"
else
	fail "a push that lost a race to another push is refused, and origin keeps the other push"
fi

# (e) A report without the attribution and non-endorsement lines.
new_case e
fresh_clone
printf '%s\n\n- example-alpha: 41 to 44\n' "${attribution}" >"${case_dir}/report.md"
run_pr
if [[ "${rc}" -eq 1 ]] && ! on_origin >/dev/null && says "do not represent the views" && [[ ! -s "${case_dir}/gh.log" ]]; then
	pass "a report without the non-endorsement notice is refused before any push"
else
	fail "a report without the non-endorsement notice is refused before any push"
fi
printf '%s\n\n- example-alpha: 41 to 44\n' "${notice}" >"${case_dir}/report.md"
run_pr
if [[ "${rc}" -eq 1 ]] && ! on_origin >/dev/null && says "${attribution}" && [[ ! -s "${case_dir}/gh.log" ]]; then
	pass "a report without the attribution line is refused before any push"
else
	fail "a report without the attribution line is refused before any push"
fi
# A notice wrapped over two lines still counts.
printf '%s\n\nModel tiers and picks are derived by Community Tokens from Artificial Analysis data\nand do not represent the views or endorsement of Artificial Analysis.\n' "${attribution}" >"${case_dir}/report.md"
run_pr
if [[ "${rc}" -eq 0 ]] && branch_is_bot_refresh; then
	pass "a notice wrapped over two lines is accepted"
else
	fail "a notice wrapped over two lines is accepted"
fi

# (f) main's catalog changed after the commit the refresh read.
new_case f
as maintainer checkout -q main
printf '{"snapshot":"2026-12-14","models":[{"id":"example-alpha","score":41},{"id":"example-beta","score":30}]}\n' >"${seed}/${target}"
as maintainer commit -q -a -m "feat(recommend): add a model by hand"
as maintainer push -q origin HEAD:refs/heads/main
fresh_clone
run_pr
if [[ "${rc}" -eq 1 ]] && ! on_origin >/dev/null && says "${base:0:12}" && [[ ! -s "${case_dir}/gh.log" ]]; then
	pass "a main whose catalog changed after the refresh read it is refused, so no edit on main is undone"
else
	fail "a main whose catalog changed after the refresh read it is refused, so no edit on main is undone"
fi
new_case f2
advance_main
fresh_clone
run_pr
if [[ "${rc}" -eq 0 ]] && branch_is_bot_refresh; then
	pass "a main that moved after the refresh, its catalog unchanged, is accepted"
else
	fail "a main that moved after the refresh, its catalog unchanged, is accepted"
fi

# (g) A catalog that matches main's.
new_case g
git -C "${origin}" show "refs/heads/main:${target}" >"${case_dir}/catalog.json"
fresh_clone
run_pr
if [[ "${rc}" -eq 0 ]] && ! on_origin >/dev/null && says "matches origin/main" && [[ ! -s "${case_dir}/gh.log" ]]; then
	pass "a catalog that matches main's pushes nothing and calls no gh"
else
	fail "a catalog that matches main's pushes nothing and calls no gh"
fi

# (h) A shallow clone cannot tell which commits on the branch main lacks.
new_case h
clone=${case_dir}/shallow
git clone -q --depth 1 --single-branch --branch main "file://${origin}" "${clone}" 2>/dev/null
run_pr
if [[ "${rc}" -eq 1 ]] && says "shallow" && ! on_origin >/dev/null && [[ ! -s "${case_dir}/gh.log" ]]; then
	pass "a shallow clone is refused"
else
	fail "a shallow clone is refused"
fi

# (i) Usage errors exit 2.
new_case i
fresh_clone
run_pr "${case_dir}/catalog.json"
rc_one=${rc}
rc=0
(cd "${clone}" && PATH=${work}/bin:${PATH} FAKE_GH_LOG=${case_dir}/gh.log REFRESH_GIT_NAME=${bot_name} \
	REFRESH_BASE_SHA=${base} "${script}" "${case_dir}/catalog.json" "${case_dir}/report.md") \
	>"${case_dir}/out" 2>&1 || rc=$?
if [[ "${rc_one}" -eq 2 && "${rc}" -eq 2 ]] && says "REFRESH_GIT_EMAIL" && ! on_origin >/dev/null; then
	pass "one argument, or no REFRESH_GIT_EMAIL, is a usage error (exit 2)"
else
	fail "one argument, or no REFRESH_GIT_EMAIL, is a usage error (exit 2)"
fi

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
