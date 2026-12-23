#!/usr/bin/env bash
# refresh-catalog-pr.sh: puts a refreshed model catalog on the branch chore/refresh-model-catalog,
# one commit on origin/main, and opens or updates that branch's pull request against main. The
# refresh-catalog workflow's publish job runs it with a GitHub App's token; a maintainer runs it by
# hand from the refresh job's artifact (docs/operations.md, "Catalog refresh"; ADR 0053).
#
# Usage: scripts/refresh-catalog-pr.sh CATALOG REPORT
#   CATALOG  the refreshed catalog.json from the artifact
#   REPORT   the refresh report (Markdown), the pull request's body; it must carry the attribution
#            line and the non-endorsement notice
#
# Environment:
#   REFRESH_GIT_NAME, REFRESH_GIT_EMAIL  the identity the commit carries. When origin already has
#            the branch, every commit on it that origin/main lacks must carry REFRESH_GIT_EMAIL as
#            author and committer; otherwise the script refuses and leaves the branch as it is, so
#            a maintainer's commit is never overwritten.
#   REFRESH_BASE_SHA  the commit whose catalog the refresh read. origin/main's catalog must still
#            match it, so the copy undoes no change made on main since.
#   GH_TOKEN  when set, git reaches origin through gh's credential helper with this token, which
#            stays out of remote URLs and files. Unset, git uses the clone's own credentials.
#
# Run it from a full clone with a clean work tree. The push carries
# --force-with-lease=<branch>:<the tip it read>, empty when the branch is new, so a push made by
# anyone else after the read is refused. The pull request it edits or opens is the one whose head is
# this repository's own branch; a fork's pull request from a branch of the same name is left alone.
#
# Exit 0: the branch holds the catalog and its pull request is open, or the catalog already matches
# origin/main and nothing was pushed. Exit 1: a refusal, or a git or gh call that failed. Exit 2:
# a usage error.
set -euo pipefail

readonly branch=chore/refresh-model-catalog
readonly base=main
readonly target=internal/recommend/catalog.json
readonly title="chore(recommend): refresh Artificial Analysis model catalog"
readonly attribution="Source: Artificial Analysis (https://artificialanalysis.ai)"
readonly notice="Model tiers and picks are derived by Community Tokens from Artificial Analysis data and do not represent the views or endorsement of Artificial Analysis."

say() { printf 'refresh-catalog-pr: %s\n' "$*" >&2; }
die() {
  say "$*"
  exit 1
}
usage() {
  say "$*"
  say "usage: REFRESH_GIT_NAME=... REFRESH_GIT_EMAIL=... REFRESH_BASE_SHA=... scripts/refresh-catalog-pr.sh CATALOG REPORT"
  exit 2
}

# remote_git: git for a command that reaches origin. With GH_TOKEN set, the one credential helper
# is gh's, which reads the token from the environment.
remote_git=(git)
if [[ -n "${GH_TOKEN:-}" ]]; then
  remote_git=(git -c credential.helper= -c 'credential.helper=!gh auth git-credential')
fi

# absolute PATH: PATH from the root, read before the script changes directory.
absolute() {
  local dir name
  dir=$(cd "$(dirname "$1")" && pwd) || return 1
  name=$(basename "$1")
  printf '%s/%s\n' "${dir}" "${name}"
}

# check_report REPORT: the report carries both lines; a line break inside one counts as a space.
check_report() {
  local flat line
  flat=$(tr '\n' ' ' <"$1" | tr -s ' ')
  for line in "${attribution}" "${notice}"; do
    if [[ "${flat}" != *"${line}"* ]]; then
      die "the report $1 lacks the line \"${line}\"; every surface that shows Artificial Analysis data carries it"
    fi
  done
}

# check_authors TIP: every commit on TIP that origin/main lacks is the bot's, as author and committer.
check_authors() {
  local log others
  log=$(git log --format='%h %ae %ce' "refs/remotes/origin/${base}..$1")
  others=$(awk -v want="${REFRESH_GIT_EMAIL}" '$2 != want || $3 != want' <<<"${log}")
  if [[ -n "${others}" ]]; then
    say "origin's ${branch} holds commits that ${REFRESH_GIT_EMAIL} did not make (commit, author, committer):"
    printf '    %s\n' "${others}" >&2
    die "the branch was left as it is; merge or close its pull request and delete the branch, or move those commits elsewhere, then run the refresh again"
  fi
}

main() {
  [[ "$#" -eq 2 ]] || usage "two arguments, CATALOG and REPORT, are needed"
  [[ -n "${REFRESH_GIT_NAME:-}" ]] || usage "REFRESH_GIT_NAME must name the commit's author"
  [[ -n "${REFRESH_GIT_EMAIL:-}" ]] || usage "REFRESH_GIT_EMAIL must give the commit's author email"
  [[ -n "${REFRESH_BASE_SHA:-}" ]] || usage "REFRESH_BASE_SHA must give the commit whose catalog the refresh read"
  [[ -f "$1" && -r "$1" ]] || die "no readable catalog at $1"
  [[ -f "$2" && -r "$2" ]] || die "no readable report at $2"
  local catalog report top shallow heads lease="" existing
  catalog=$(absolute "$1")
  report=$(absolute "$2")
  check_report "${report}"

  top=$(git rev-parse --show-toplevel) || die "run it inside the repository's work tree"
  cd "${top}"
  shallow=$(git rev-parse --is-shallow-repository)
  if [[ "${shallow}" != false ]]; then
    die "this clone is shallow; finding the commits on ${branch} that main lacks needs main's full history, so use a full clone (actions/checkout fetch-depth: 0)"
  fi
  if ! git diff --quiet || ! git diff --cached --quiet; then
    die "the work tree has changes; commit or remove them first"
  fi

  "${remote_git[@]}" fetch -q --no-tags origin "+refs/heads/${base}:refs/remotes/origin/${base}"
  heads=$("${remote_git[@]}" ls-remote origin "refs/heads/${branch}")
  heads=$(awk -v ref="refs/heads/${branch}" '$2 == ref { print $1 }' <<<"${heads}")
  if [[ -n "${heads}" ]]; then
    "${remote_git[@]}" fetch -q --no-tags origin "+refs/heads/${branch}:refs/remotes/origin/${branch}"
    lease=$(git rev-parse --verify "refs/remotes/origin/${branch}^{commit}")
    check_authors "${lease}"
    say "origin's ${branch} is at ${lease:0:12}; every commit on it beyond main is ${REFRESH_GIT_EMAIL}'s"
  else
    say "origin has no ${branch}; the push creates it"
  fi

  git cat-file -e "${REFRESH_BASE_SHA}^{commit}" 2>/dev/null ||
    die "the refresh's base commit ${REFRESH_BASE_SHA} is not in this clone; fetch origin first"
  if ! git diff --quiet "${REFRESH_BASE_SHA}" "refs/remotes/origin/${base}" -- "${target}"; then
    die "origin/main's ${target} changed after ${REFRESH_BASE_SHA:0:12}, the commit the refresh read; run the refresh again"
  fi
  if git show "refs/remotes/origin/${base}:${target}" | cmp -s - "${catalog}"; then
    say "the catalog matches origin/main's ${target}; there is nothing to propose"
    exit 0
  fi

  git checkout -q --no-track -B "${branch}" "refs/remotes/origin/${base}"
  cp "${catalog}" "${target}"
  git add -- "${target}"
  GIT_AUTHOR_NAME=${REFRESH_GIT_NAME} GIT_AUTHOR_EMAIL=${REFRESH_GIT_EMAIL} \
    GIT_COMMITTER_NAME=${REFRESH_GIT_NAME} GIT_COMMITTER_EMAIL=${REFRESH_GIT_EMAIL} \
    git commit -q -m "${title}"
  if ! "${remote_git[@]}" push -q --force-with-lease="${branch}:${lease}" origin "HEAD:refs/heads/${branch}"; then
    die "the push was refused: origin's ${branch} is no longer ${lease:-absent}, as read before the push, or origin refused it; run the refresh again"
  fi
  say "pushed ${branch}"

  # gh pr list --head matches the branch name in every repository, forks included, and lists the
  # newest first. The filter keeps the pull requests from this repository's own branch, so a fork's
  # pull request from a branch of the same name is left alone.
  existing=$(gh pr list --head "${branch}" --base "${base}" --state open --json number,isCrossRepository \
    --jq 'map(select(.isCrossRepository | not)) | .[0].number // ""')
  if [[ -n "${existing}" ]]; then
    gh pr edit "${existing}" --body-file "${report}"
    say "set the body of pull request ${existing} to the report"
  else
    gh pr create --base "${base}" --head "${branch}" --title "${title}" --body-file "${report}"
  fi
}

main "$@"
