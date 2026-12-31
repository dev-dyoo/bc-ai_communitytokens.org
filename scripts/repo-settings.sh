#!/usr/bin/env bash
# repo-settings.sh: apply and verify the repository settings that GitHub's Free
# organization plan allows for economyofwisdom/communitytokens.org.
#
# Usage:
#   scripts/repo-settings.sh apply   set every setting through gh api
#   scripts/repo-settings.sh check   read every setting and name each drift
#
# REPO overrides the repository (default economyofwisdom/communitytokens.org).
# apply tries each setting once and prints every refusal with its status and
# message; it does not retry variants. A refusal exits non-zero. docs/repo-settings.md
# records what the Free plan refuses and the command to run on the Team plan.
#
# check exit codes:
#   0  every setting matches
#   1  drift, or a read that failed for any reason other than the one below
#   3  no drift found, but some settings could not be read with this token
#      (every merge row must still read; a null or missing field is drift;
#      HTTP 403 "Resource not accessible by integration", which is what the
#      workflow's default GITHUB_TOKEN gets for the Actions, Dependabot and
#      immutable-release settings). ./check.sh repo-settings fails on it.
#
# Functions here return a status on purpose and are called in conditions, so
# SC2310 and SC2312 are off, as in the other scripts.
# shellcheck disable=SC2310,SC2312
set -euo pipefail

repo=${REPO:-economyofwisdom/communitytokens.org}
api="repos/${repo}"

# Each row: label|path|jq filter|expected value. A path of "-" is the repository
# itself. The vulnerability alerts row has no body: 204 means on, and a 404
# whose message says disabled means off; see read_value.
rows=(
  'squash merges allowed|-|.allow_squash_merge|true'
  'merge commits allowed|-|.allow_merge_commit|true'
  'rebase merges allowed|-|.allow_rebase_merge|false'
  'auto-merge allowed|-|.allow_auto_merge|false'
  'delete branch on merge|-|.delete_branch_on_merge|true'
  'squash commit title|-|.squash_merge_commit_title|PR_TITLE'
  'squash commit message|-|.squash_merge_commit_message|PR_BODY'
  'allowed actions|actions/permissions|.allowed_actions|selected'
  'SHA pinning required|actions/permissions|.sha_pinning_required|true'
  'GitHub-owned actions allowed|actions/permissions/selected-actions|.github_owned_allowed|true'
  'verified creators allowed|actions/permissions/selected-actions|.verified_allowed|false'
  'allowed action patterns|actions/permissions/selected-actions|.patterns_allowed|length|0'
  'default workflow permissions|actions/permissions/workflow|.default_workflow_permissions|read'
  'Actions approve pull requests|actions/permissions/workflow|.can_approve_pull_request_reviews|false'
  'Dependabot alerts|vulnerability-alerts||on'
  'Dependabot security updates|automated-security-fixes|.enabled|true'
  'immutable releases|immutable-releases|.enabled|true'
)

# read_value <path> <jq>: prints the value, or "UNREADABLE: <message>" and
# returns 1, or "UNREADABLE-403: <message>" and returns 2.
read_value() {
  local path=$1 filter=$2 out rc=0 url
  if [[ "${path}" = "-" ]]; then url="${api}"; else url="${api}/${path}"; fi
  if [[ "${path}" = "vulnerability-alerts" ]]; then
    out=$(gh api "${url}" 2>&1) || rc=$?
    if [[ "${rc}" -eq 0 ]]; then
      echo on
      return 0
    fi
    case "${out}" in
      *"Vulnerability alerts are disabled"*) echo off; return 0 ;;
      *) ;;
    esac
  else
    out=$(gh api "${url}" --jq "${filter}" 2>&1) || rc=$?
    if [[ "${rc}" -eq 0 ]]; then
      if [[ "${out}" = "null" || -z "${out}" ]]; then
        echo "UNREADABLE: ${path} returned no value for ${filter}"
        return 1
      fi
      echo "${out}"
      return 0
    fi
  fi
  out=$(printf '%s' "${out}" | tr '\n' ' ')
  case "${out}" in
    *"Resource not accessible by integration"*) echo "UNREADABLE-403: ${out}"; return 2 ;;
    *) ;;
  esac
  echo "UNREADABLE: ${out}"
  return 1
}

do_check() {
  local row label path filter expected got rc drift=0 unread=0 extra
  for row in "${rows[@]}"; do
    IFS='|' read -r label path filter expected extra <<<"${row}"
    # A filter such as ".patterns_allowed|length" holds a pipe: re-join.
    if [[ -n "${extra}" ]]; then
      filter="${filter}|${expected}"
      expected=${extra}
    fi
    rc=0
    got=$(read_value "${path}" "${filter}") || rc=$?
    case "${rc}" in
      0)
        if [[ "${got}" != "${expected}" ]]; then
          echo "DRIFT ${label}: expected ${expected}, found ${got}"
          drift=1
        else
          echo "ok    ${label}: ${got}"
        fi
        ;;
      2)
        # The repository read carries the merge rows. A token that cannot
        # read them has checked nothing the nightly job exists for, so that
        # counts as drift.
        if [[ "${path}" = "-" ]]; then
          echo "DRIFT ${label}: ${got}"
          drift=1
        else
          echo "UNREAD ${label}: ${got#UNREADABLE-403: }"
          unread=1
        fi
        ;;
      *)
        echo "DRIFT ${label}: ${got}"
        drift=1
        ;;
    esac
  done
  if [[ "${drift}" -ne 0 ]]; then
    echo "repo-settings: drift in ${repo}"
    return 1
  fi
  if [[ "${unread}" -ne 0 ]]; then
    echo "repo-settings: some settings of ${repo} could not be read with this token"
    return 3
  fi
  echo "repo-settings: ${repo} matches"
}

refused=0
# put <label> <gh api args...>: one attempt; a refusal prints status and message.
try() {
  local label=$1 out rc=0
  shift
  out=$(gh api "$@" 2>&1) || rc=$?
  if [[ "${rc}" -eq 0 ]]; then
    echo "applied ${label}"
  else
    echo "REFUSED ${label}: $(printf '%s' "${out}" | tr '\n' ' ')"
    refused=1
  fi
}

do_apply() {
  try "merge settings" -X PATCH "${api}" \
    -F allow_squash_merge=true -F allow_merge_commit=true -F allow_rebase_merge=false \
    -F allow_auto_merge=false -F delete_branch_on_merge=true \
    -f squash_merge_commit_title=PR_TITLE -f squash_merge_commit_message=PR_BODY
  try "actions policy (selected, SHA pinning)" -X PUT "${api}/actions/permissions" \
    -F enabled=true -f allowed_actions=selected -F sha_pinning_required=true
  printf '%s' '{"github_owned_allowed":true,"verified_allowed":false,"patterns_allowed":[]}' |
    try "selected actions (GitHub-owned only, no patterns)" -X PUT \
      "${api}/actions/permissions/selected-actions" --input -
  try "default workflow permissions" -X PUT "${api}/actions/permissions/workflow" \
    -f default_workflow_permissions=read -F can_approve_pull_request_reviews=false
  try "Dependabot alerts" -X PUT "${api}/vulnerability-alerts"
  try "Dependabot security updates" -X PUT "${api}/automated-security-fixes"
  try "immutable releases" -X PUT "${api}/immutable-releases"
  return "${refused}"
}

case "${1:-}" in
  apply) do_apply ;;
  check) do_check ;;
  *)
    echo "usage: scripts/repo-settings.sh apply|check" >&2
    exit 2
    ;;
esac
