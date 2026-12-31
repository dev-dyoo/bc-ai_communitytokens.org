#!/bin/bash
# shellcheck disable=SC2310,SC2311 # functions used in conditions or $(...) return their status explicitly
# Deploys dist/, as scripts/build.sh made it from a clean pushed commit, to the gateway host named in
# deploy/aws/infra.env, then checks https://communitytokens.org from this computer.
#
# Usage: deploy/deploy.sh [--target NAME] [--dry-run] [--demo-day-override]
#        deploy/deploy.sh [--target NAME] --rollback [--demo-day-override]
#        deploy/deploy.sh [--target NAME] --status
#        deploy/deploy.sh [--target NAME] --follow JOB
#
# --target NAME works on another gateway (ADR 0062): the host in deploy/aws/NAME.env and the site
# NAME.communitytokens.org. Its domain and name are filled into a temporary copy of the Caddyfile,
# ct-gateway.service and remote.sh, and it gets deploy/ct-beacon.service too. The hub gets the files
# as they are.
#
# --dry-run makes the checks on this computer, prints what a deploy would upload and what it filled in,
# and connects to no server. It is refused with --rollback, --status and --follow.
#
# Before it touches the host, a deploy refuses: 2026-12-16 in Vancouver (the demo) without
# --demo-day-override; a working tree with changes; a commit on no branch the release gate accepts,
# as `git ls-remote` reports origin after a pruning fetch; a commit without a ci-status check run,
# with any ci-status attempt (a re-run's included) still running or not successful, or with a
# workflow run still queued or in progress (the release gate: CI's ci-status check passes only
# when every gate job passed, and gh reads the runs with GETs); a dist/ that fails its
# SHA256SUMS, holds another install.sh, or was built from another commit. The branches the gate
# accepts: once the deploy.sh on origin/main holds the line `readonly RELEASE_GATE=origin-main`,
# origin/main alone; until then origin/main or origin/build/demo. Another branch never counts. A
# rollback reads no ci-status: it goes back to a release already served.
# When CI cannot run (the organization's Actions minutes used up under a $0 spending limit), no new
# commit gets a green ci-status, so every deploy is refused, and no flag gets past that.
# docs/operations.md, "When CI cannot run", gives the way back.
# A failed or cancelled ci-status attempt refuses its commit for good, a re-run's pass included;
# the way out is a new commit. Off main, CI cancels a run still going when another starts in its
# group (ci-<ref>-latest), and a workflow_dispatch on the branch's commit does that to its push run.
#
# Then, over SSH with the host key pinned in deploy/aws/known_hosts, it uploads the release and
# deploy/remote.sh and starts a deploy job on the host: a systemd unit detached from this SSH
# session that holds the host's deploy lock for its whole life. The job runs setup (sqlite3, the
# users ct and caddy, folders, the pinned Caddy, both units, the Caddyfile; each only when missing
# or changed) and release (SQLite backup, a new folder in /opt/ct-releases, the previous release
# recorded, an atomic switch of /opt/ct, restart, health checks, a switch back on failure). The
# units and Caddyfile go back with the release: a job that fails before its release is healthy, the
# switch back included, puts back the ones the old release ran under, and a rollback puts back the
# ones of the release it returns to (deploy/remote.sh). Once the release is healthy the job installs
# the nightly copy of the database to S3 (deploy/ct-backup.sh, its unit and timer, and
# deploy/aws/backup.env); a fault there prints a warning and the release stays live. deploy.sh
# prints the job's log as it runs. A Ctrl-C here or a dropped connection leaves the job to finish on
# the host; --follow JOB prints its log again. Last, deploy.sh checks the site from here and starts
# a rollback job when that fails.
#
# --rollback starts a rollback job: /opt/ct goes back to the previous release. A rollback names the
# release it expects to leave (after a failed site check, the one this deploy made live; with
# --rollback, the one /opt/ct names when asked), and the host refuses when /opt/ct has moved on, so
# a late rollback never undoes a later deploy. --status prints the host's state, the last nightly
# copy in S3 with a warning past 36 hours, the lock and recent jobs; it and --follow work on any day.
#
# SSH is SSH_USER@SSH_HOST (by DNS name, never by IP address) with ~/.ssh/id_rsa (CT_SSH_KEY names
# another key), no agent or port forwarding. The firewall or security group admits SSH only from the
# operator's address: when that has changed, SSH fails and the script stops (docs/operations.md,
# "When SSH is out of reach").
# bash 3.2 (macOS) or later.
set -euo pipefail

readonly DEMO_DAY=2026-12-16
# The release gate's line: once the deploy.sh on origin/main holds it, a deploy needs its commit on
# origin/main (origin_gate). Until then it needs the commit on origin/main or origin/INTERIM_BRANCH.
readonly RELEASE_GATE=origin-main
readonly INTERIM_BRANCH=build/demo
readonly REPO=economyofwisdom/communitytokens.org
readonly GATEWAYS="ct-gateway-linux-arm64 ct-gateway-linux-amd64"
readonly AGENTS="ct-agent-darwin-arm64 ct-agent-darwin-amd64 ct-agent-linux-arm64 ct-agent-linux-amd64
	ct-agent-windows-amd64.exe ct-agent-windows-arm64.exe"
readonly EXECS="ct-exec-darwin-arm64 ct-exec-darwin-amd64 ct-exec-linux-arm64 ct-exec-linux-amd64"
# The licence texts scripts/build.sh ships with the binaries (ADR 0067).
readonly LICENCES="LICENSE THIRD_PARTY_NOTICES"
readonly REMOTE=/usr/local/lib/ct/deploy-remote.sh
readonly JOBS=/var/lib/ct-deploy

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "${here}/.." && pwd)
dist=${root}/dist # the release to upload
config=${here}    # remote.sh, the Caddyfile and the units to upload; render_config moves it for a target

step() { printf '\n== %s\n' "$*"; }
say() { printf '  %s\n' "$*"; }
die() {
	printf 'deploy.sh: %s\n' "$*" >&2
	exit 1
}

# shellcheck source=deploy/target.sh
source "${here}/target.sh"
target=
self=deploy/deploy.sh # this script with its --target, for the messages that say what to run
load_infra() { # load_infra NAME: the gateway to work on, "" for the hub
	load_target "$1" "${here}/aws"
	need_server
	target=${SSH_USER}@${SSH_HOST}
	if [[ -n "${target_name}" ]]; then self="${self} --target ${target_name}"; fi
}

# render_config: for a target, copy the files a host gets to a temporary folder with the target's
# domain and name filled in, and upload those. The hub alone takes entries for the showcase and mails its
# steward about them, so a target's unit loses both flags (ADR 0078, 0090). When the hub uses
# deploy/targets/hub.env with its own backup or alert file, stage those under aws/ names too.
render_config() {
	local out=${ctl}/config f line
	if [[ -z "${target_name}" ]]; then
		if [[ "${target_backup}" = "${here}/aws/backup.env" && "${target_alert}" = "${here}/aws/alert.env" ]]; then
			return 0
		fi
		mkdir -p "${out}/aws"
		for f in remote.sh Caddyfile ct-gateway.service caddy.service ct-backup.sh ct-backup.service ct-backup.timer \
			ct-alert.sh ct-alert.service ct-alert.timer; do
			if [[ -f "${here}/${f}" ]]; then cp "${here}/${f}" "${out}/${f}"; fi
		done
		if [[ -f "${target_backup}" ]]; then cp "${target_backup}" "${out}/aws/backup.env"; fi
		if [[ -f "${target_alert}" ]]; then cp "${target_alert}" "${out}/aws/alert.env"; fi
		config=${out}
		return 0
	fi
	mkdir -p "${out}/aws"
	for f in caddy.service ct-beacon.service ct-hardening.sysctl ct-backup.sh ct-backup.service ct-backup.timer; do
		if [[ -f "${here}/${f}" ]]; then cp "${here}/${f}" "${out}/${f}"; fi
	done
	if [[ -f "${target_backup}" ]]; then cp "${target_backup}" "${out}/aws/backup.env"; fi
	sed "s/${HUB_DOMAIN//./\\.}/${DOMAIN}/g" "${here}/Caddyfile" >"${out}/Caddyfile"
	sed "s/^readonly DOMAIN=${HUB_DOMAIN//./\\.}\$/readonly DOMAIN=${DOMAIN}/" "${here}/remote.sh" >"${out}/remote.sh"
	sed -e '/^ExecStart=/s/ --showcase-entries / /' -e '/^ExecStart=/s# --alert-dir /var/lib/ct-alert # #' \
		-e "/^ExecStart=/s/ --alias ${HUB_ALIAS//./\\.}\$/ --domain ${DOMAIN} --gateway-name \"${GATEWAY_NAME}\"/" \
		"${here}/ct-gateway.service" >"${out}/ct-gateway.service"
	for line in "Caddyfile:${DOMAIN} {" "Caddyfile:www.${DOMAIN} {" "remote.sh:readonly DOMAIN=${DOMAIN}"; do
		grep -qxF -- "${line#*:}" "${out}/${line%%:*}" || die "deploy/${line%%:*} has no place for the domain ${DOMAIN}"
	done
	grep -q -- "^ExecStart=.* --domain ${DOMAIN} --gateway-name \"${GATEWAY_NAME}\"\$" "${out}/ct-gateway.service" ||
		die "deploy/ct-gateway.service has no place for the domain ${DOMAIN}"
	if grep -q -- '^ExecStart=.*--showcase-entries' "${out}/ct-gateway.service"; then
		die "deploy/ct-gateway.service leaves --showcase-entries in: a gateway other than the hub takes entries for the showcase"
	fi
	if grep -q -- '^ExecStart=.*--alert-dir' "${out}/ct-gateway.service"; then
		die "deploy/ct-gateway.service leaves --alert-dir in: a gateway other than the hub mails the steward"
	fi
	config=${out}
}

demo_day_override=0
refuse_on_demo_day() {
	local today
	today=$(TZ=America/Vancouver date +%F)
	if [[ "${today}" = "${DEMO_DAY}" && "${demo_day_override}" = 0 ]]; then
		die "today is the demo (${DEMO_DAY} in Vancouver): deploys and rollbacks are refused without --demo-day-override"
	fi
}

# SSH: one connection for the whole run, the host key pinned, no prompts, nothing forwarded.
ctl=
ssh_opts=()
staging=
job_id=
job_done=0
init_ssh() {
	ctl=$(mktemp -d "${TMPDIR:-/tmp}/ct-deploy.XXXXXX")
	ssh_opts=(-i "${CT_SSH_KEY:-${HOME}/.ssh/id_rsa}" -o IdentitiesOnly=yes -o BatchMode=yes
		-o StrictHostKeyChecking=yes -o CheckHostIP=no -o "Port=${SSH_PORT}"
		-o "UserKnownHostsFile=${target_known_hosts}"
		-o ForwardAgent=no -o ClearAllForwardings=yes
		-o ConnectTimeout=10 -o ServerAliveInterval=15 -o ControlMaster=auto
		-o "ControlPath=${ctl}/ssh" -o ControlPersist=300)
	trap cleanup EXIT
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
}

cleanup() {
	local status=$?
	if [[ -n "${job_id}" && "${job_done}" = 0 ]]; then
		printf '\ndeploy.sh: stopped following job %s. The host carries on: the job finishes, switches back if its checks fail, and holds the deploy lock until then.\nFollow it with: %s --follow %s\n' \
			"${job_id}" "${self}" "${job_id}" >&2
	fi
	if [[ -n "${staging}" ]]; then on_host rm -rf "${staging}" 2>/dev/null || true; fi
	if [[ -n "${ctl}" ]]; then
		ssh "${ssh_opts[@]}" -O exit "${target}" 2>/dev/null || true
		rm -rf "${ctl}"
	fi
	exit "${status}"
}

on_host() { # on_host COMMAND [ARG...]: run COMMAND on the host, each argument quoted for its shell
	local line='' quoted a
	for a in "$@"; do
		printf -v quoted '%q' "${a}"
		line="${line} ${quoted}"
	done
	# shellcheck disable=SC2029 # line is quoted for the remote shell above
	ssh "${ssh_opts[@]}" "${target}" "${line}"
}

connect() {
	step "SSH to ${target}"
	if ! on_host true; then
		local address
		address=$(curl -fsS --max-time 5 https://checkip.amazonaws.com || echo unknown)
		die "SSH to ${target} failed. This computer's public address is ${address}; the security group admits SSH only from the operator's address. An agent or a helper stops here, reports this, and leaves the security group as it is. Sev follows docs/operations.md, \"When SSH is out of reach\"."
	fi
	say "connected; host key matches ${target_known_hosts#"${root}/"}"
}

valid_job_id() { [[ "$1" =~ ^[0-9]{8}T[0-9]{6}Z-[a-z0-9]+$ ]]; }

follow_job() { # follow_job ID: print the job's log until it ends; succeeds when the job succeeded
	local status=0
	valid_job_id "$1" || die "${1:-an empty string} is not a job id"
	job_id=$1
	job_done=0
	on_host sudo bash "${JOBS}/${job_id}/remote.sh" follow "${job_id}" || status=$?
	if [[ "${status}" = 255 ]]; then die "lost the SSH connection while following job ${job_id}"; fi
	job_done=1
	return "${status}"
}

# origin_gate COMMIT: the origin half of the release gate. Origin's branches come from
# `git ls-remote` after a pruning fetch, so a local ref to a deleted or moved branch counts for
# nothing. Once the deploy.sh on origin/main holds the line `readonly RELEASE_GATE=origin-main`,
# COMMIT must be on origin/main. Until then COMMIT must be on origin/main or on
# origin/${INTERIM_BRANCH}; another branch never counts. Sets gate_branch to the branch that holds
# COMMIT and gate_main to yes when origin/main holds the gate line. Returns 1 when no branch the
# gate accepts holds COMMIT, 2 when origin cannot be fetched or listed.
gate_branch=
gate_main=no
origin_gate() {
	local commit=$1 heads sha ref main='' interim='' script
	gate_branch=
	gate_main=no
	git fetch --quiet --prune origin || return 2
	heads=$(git ls-remote --heads origin) || return 2
	while read -r sha ref; do
		case ${ref} in
		refs/heads/main) main=${sha} ;;
		"refs/heads/${INTERIM_BRANCH}") interim=${sha} ;;
		*) ;;
		esac
	done <<<"${heads}"
	if [[ -n "${main}" ]] && script=$(git show "${main}:deploy/deploy.sh" 2>/dev/null) &&
		grep -q -x -F "readonly RELEASE_GATE=${RELEASE_GATE}" <<<"${script}"; then
		gate_main=yes
	fi
	if [[ -n "${main}" ]] && git merge-base --is-ancestor "${commit}" "${main}" 2>/dev/null; then
		gate_branch=main
		return 0
	fi
	if [[ "${gate_main}" = no && -n "${interim}" ]] && git merge-base --is-ancestor "${commit}" "${interim}" 2>/dev/null; then
		gate_branch=${INTERIM_BRANCH}
		return 0
	fi
	return 1
}

# ci_green COMMIT: the release gate. COMMIT needs at least one ci-status check run; every attempt of
# every ci-status run completed with success, a re-run included (filter=all keeps each attempt, so
# a pass on "Re-run failed jobs" does not hide the attempt that failed); and no workflow run for
# COMMIT is queued or in progress, since a later CI run counts before its ci-status job exists. gh
# reads both with GETs, every page. Says how many attempts it read, and why it refuses.
# deploy/release-gate.sh passes REPO, the repository its workflow runs in, and RUN, its own run's id,
# which ci_green leaves out of the runs still going.
ci_green() { # ci_green COMMIT [REPO [RUN]]
	local commit=$1 repo=${2:-${REPO}} own_run=${3:-} runs workflows n=0 bad=0 busy=0 status conclusion name url
	if ! command -v gh >/dev/null 2>&1; then
		say "gh is not installed: the release gate reads ci-status with it"
		return 1
	fi
	if ! runs=$(gh api --paginate "repos/${repo}/commits/${commit}/check-runs?check_name=ci-status&filter=all&per_page=100" \
		--jq '.check_runs[] | "\(.status) \(.conclusion // "none") \(.html_url)"'); then
		say "could not read the ci-status check runs of ${commit} with gh api"
		return 1
	fi
	while read -r status conclusion url; do
		if [[ -z "${status}" ]]; then continue; fi
		n=$((n + 1))
		if [[ "${status}" != completed || "${conclusion}" != success ]]; then
			bad=$((bad + 1))
			say "ci-status ${status}, ${conclusion}: ${url}"
		fi
	done <<<"${runs}"
	if [[ "${n}" -eq 0 ]]; then
		say "commit ${commit} has no ci-status check run: CI has not run on it yet"
		return 1
	fi
	if [[ "${bad}" -gt 0 ]]; then
		say "${bad} of ${n} ci-status attempts on ${commit} did not succeed"
		return 1
	fi
	if ! workflows=$(gh api --paginate "repos/${repo}/actions/runs?head_sha=${commit}&per_page=100" \
		--jq '.workflow_runs[] | "\(.status) \(.name) \(.html_url)"'); then
		say "could not read the workflow runs of ${commit} with gh api"
		return 1
	fi
	while read -r status name url; do
		if [[ -z "${status}" || "${status}" = completed ]]; then continue; fi
		if [[ -n "${own_run}" && "${url}" = */actions/runs/"${own_run}" ]]; then continue; fi
		busy=$((busy + 1))
		say "workflow ${name} ${status}: ${url}"
	done <<<"${workflows}"
	if [[ "${busy}" -gt 0 ]]; then
		say "${busy} workflow runs on ${commit} have not finished: wait for them, then deploy"
		return 1
	fi
	say "ci-status succeeded on ${commit} (${n} of ${n} attempts; no workflow run still going)"
}

rev=
local_checks() { # sets rev
	local changes found=0 commit version os arch said built f url stamped have
	step "Checks on this computer"
	cd "${root}"
	changes=$(git status --porcelain)
	[[ -z "${changes}" ]] || die "the working tree has changes: commit them, push, run scripts/build.sh, then deploy"
	rev=$(git rev-parse --short=7 HEAD)
	origin_gate HEAD || found=$?
	case ${found} in
	0) say "commit ${rev} is on origin/${gate_branch}" ;;
	2) die "could not fetch or list origin to check that ${rev} is on origin/main" ;;
	*)
		if [[ "${gate_main}" = yes ]]; then
			die "commit ${rev} is not on origin/main: origin/main's deploy.sh holds the release gate, so a deploy needs a commit that Sev merged to main"
		fi
		die "commit ${rev} is on neither origin/main nor origin/${INTERIM_BRANCH}: until origin/main's deploy.sh holds the release gate, a deploy needs a commit on one of them"
		;;
	esac
	commit=$(git rev-parse HEAD)
	ci_green "${commit}" ||
		die "commit ${rev} has not passed CI: deploy a commit whose ci-status check runs all succeeded (definition of done, item 7)"

	for f in ${GATEWAYS} ${AGENTS} ${EXECS} install.sh ${LICENCES} SHA256SUMS BUILDINFO; do
		[[ -f "${dist}/${f}" ]] || die "dist/${f} is missing: run scripts/build.sh"
	done
	(cd "${dist}" && shasum -a 256 --check --quiet SHA256SUMS) || die "dist/ does not match dist/SHA256SUMS: run scripts/build.sh"
	built=$(sed -n 's/^revision //p' "${dist}/BUILDINFO")
	[[ "${built}" = "${rev}" ]] || die "dist/BUILDINFO names revision ${built:-none} where HEAD is ${rev}: run scripts/build.sh"
	version=$(sed -n 's/^[[:space:]]*Version[[:space:]]*= "\([^"]*\)"$/\1/p' internal/agent/agent.go)
	# dist/install.sh is deploy/install.sh stamped with this release and dist/'s agents (ADR 0046).
	url=$(sed -n "s/^release_url='\(.*\)'\$/\1/p" "${dist}/install.sh")
	stamped=$("${root}/scripts/stamp-install.sh" "${dist}" "${version}" "${rev}" "${url}") ||
		die "dist/install.sh could not be stamped again from deploy/install.sh: run scripts/build.sh"
	have=$(<"${dist}/install.sh")
	[[ "${have}" = "${stamped}" ]] ||
		die "dist/install.sh is not deploy/install.sh stamped with ${version} (${rev}) and dist/'s agents: run scripts/build.sh"
	os=$(uname -s | tr '[:upper:]' '[:lower:]')
	arch=$(uname -m)
	case ${arch} in
	x86_64) arch=amd64 ;;
	aarch64) arch=arm64 ;;
	*) ;;
	esac
	said=$("${dist}/ct-agent-${os}-${arch}" version)
	[[ "${said}" = "ct-agent ${version} (${rev})" ]] ||
		die "dist/ct-agent-${os}-${arch} says '${said}' where HEAD needs 'ct-agent ${version} (${rev})': run scripts/build.sh"
	say "dist/ matches SHA256SUMS and was built from ${rev} (${said})"
}

files=()
upload_files() { # the files a deploy uploads, into files
	local f
	files=()
	for f in ${GATEWAYS} ${AGENTS} ${EXECS} install.sh ${LICENCES} SHA256SUMS BUILDINFO; do files+=("${dist}/${f}"); done
	for f in remote.sh Caddyfile ct-gateway.service caddy.service ct-hardening.sysctl; do files+=("${config}/${f}"); done
	# The nightly copy to S3 (ADR 0061). A missing part leaves the deploy to go on, and the host warns.
	for f in ct-backup.sh ct-backup.service ct-backup.timer aws/backup.env; do
		if [[ -f "${config}/${f}" ]]; then files+=("${config}/${f}"); else say "WARNING: deploy/${f} is missing"; fi
	done
	# The steward's mails (ADR 0090), from the hub alone, which takes the entries that they tell of.
	if [[ -z "${target_name}" ]]; then
		for f in ct-alert.sh ct-alert.service ct-alert.timer aws/alert.env; do
			if [[ -f "${config}/${f}" ]]; then files+=("${config}/${f}"); else say "WARNING: deploy/${f} is missing"; fi
		done
	fi
	# The hub lists the other gateways and sends no heartbeat, so it gets no beacon.
	if [[ -n "${target_name}" && -f "${config}/ct-beacon.service" ]]; then files+=("${config}/ct-beacon.service"); fi
}

show_deploy() { # what a deploy would do, for --dry-run
	local f
	step "Dry run: a deploy would"
	upload_files
	say "upload ${#files[@]} files to ${target}:"
	for f in "${files[@]}"; do say "  ${f##*/}"; done
	say "start a deploy job there for ${rev}, then check https://${DOMAIN}"
	if [[ -n "${target_name}" ]]; then
		step "Filled in for ${DOMAIN}"
		for f in Caddyfile ct-gateway.service remote.sh; do diff -u "${here}/${f}" "${config}/${f}" || true; done
	fi
}

deployed=
host_deploy() { # host_deploy REV: upload the release, start the deploy job, follow it; sets deployed
	local release=$1 id
	step "Upload"
	staging=$(on_host mktemp -d /tmp/ct-deploy.XXXXXX)
	upload_files
	scp -q "${ssh_opts[@]}" "${files[@]}" "${target}:${staging}/"
	say "uploaded ${#files[@]} files to ${target}:${staging}"

	step "Deploy job on the host"
	id=$(on_host sudo bash "${staging}/remote.sh" start "${staging}" "${release}") ||
		die "the host did not start the deploy job (the reason is above)"
	valid_job_id "${id}" || die "the host answered '${id}' where a job id belongs"
	staging= # the job folder holds the upload now
	say "job ${id} runs as ct-deploy-${id}; its log follows"
	follow_job "${id}" || die "deploy job ${id} failed on the host (its log is above); see ${self} --status"
	deployed=$(on_host sudo cat "${JOBS}/${id}/release") || die "job ${id} recorded no release"
	[[ "${deployed}" = /opt/ct-releases/2* ]] || die "job ${id} recorded '${deployed}' as its release"
}

host_rollback() { # host_rollback EXPECTED: roll back from EXPECTED, if /opt/ct still names it
	local expected=$1 id
	step "Rollback job on the host"
	say "rolling back from ${expected}"
	# This checkout's remote.sh runs the rollback, so the host's helper may be any version.
	if ! staging=$(on_host mktemp -d /tmp/ct-deploy.XXXXXX) ||
		! scp -q "${ssh_opts[@]}" "${config}/remote.sh" "${target}:${staging}/remote.sh"; then
		say "could not upload remote.sh for the rollback"
		return 1
	fi
	if ! id=$(on_host sudo bash "${staging}/remote.sh" start-rollback "${expected}"); then
		say "the host did not start the rollback job (the reason is above)"
		return 1
	fi
	if ! valid_job_id "${id}"; then
		say "the host answered '${id}' where a job id belongs"
		return 1
	fi
	say "job ${id} runs as ct-deploy-${id}; its log follows"
	follow_job "${id}"
}

site_answers() { curl -fsS -o /dev/null --max-time 10 "https://${DOMAIN}/api/boxes"; }
served_matches() { # served_matches PATH FILE: https://DOMAIN/PATH has FILE's bytes
	local got
	got=$(mktemp "${ctl}/served.XXXXXX")
	curl -fsS --max-time 30 -o "${got}" "https://${DOMAIN}/$1" && cmp -s "${got}" "$2"
}

site_checks() { # site_checks MODE: the site answers from here; after a deploy it serves dist/
	local mode=$1 ok=0 pair
	step "Checks from this computer"
	for _ in $(seq 30); do
		if site_answers 2>/dev/null; then
			ok=1
			break
		fi
		sleep 2
	done
	if [[ "${ok}" = 0 ]]; then
		site_answers || true
		say "https://${DOMAIN}/api/boxes does not answer from here"
		return 1
	fi
	say "https://${DOMAIN}/api/boxes answers"
	if [[ "${mode}" = deploy ]]; then
		for pair in install.sh:install.sh dl/SHA256SUMS:SHA256SUMS; do
			if ! served_matches "${pair%%:*}" "${dist}/${pair#*:}"; then
				say "https://${DOMAIN}/${pair%%:*} differs from dist/${pair#*:}"
				return 1
			fi
			say "https://${DOMAIN}/${pair%%:*} is dist/${pair#*:}"
		done
	fi
}

main() {
	local mode=deploy dry_run=0 follow_id='' name='' current
	while [[ $# -gt 0 ]]; do
		case $1 in
		--demo-day-override) demo_day_override=1 ;;
		--rollback) mode=rollback ;;
		--dry-run) dry_run=1 ;;
		--status) mode=status ;;
		--target)
			[[ $# -ge 2 && -n "$2" ]] || die "--target needs a name, as in deploy/aws/NAME.env"
			name=$2
			shift
			;;
		--follow)
			[[ $# -ge 2 ]] || die "--follow needs a job id"
			mode=follow
			follow_id=$2
			shift
			;;
		-h | --help)
			sed -n '3,/^# bash 3.2/s/^# \{0,1\}//p' "${BASH_SOURCE[0]}"
			exit 0
			;;
		*)
			echo "deploy.sh: unknown argument $1 (see deploy/deploy.sh --help)" >&2
			exit 2
			;;
		esac
		shift
	done
	if [[ "${dry_run}" = 1 ]]; then
		[[ "${mode}" = deploy ]] || die "--dry-run goes with a deploy alone: leave out --${mode}, or --dry-run"
		mode=dry-run
	fi
	load_infra "${name}"

	case ${mode} in
	dry-run)
		local_checks
		init_ssh # for its temporary folder: this mode makes no connection
		render_config
		show_deploy
		;;
	status)
		init_ssh
		connect
		step "Host state"
		on_host sudo bash "${REMOTE}" status
		;;
	follow)
		init_ssh
		connect
		step "Job ${follow_id}"
		follow_job "${follow_id}"
		;;
	rollback)
		refuse_on_demo_day
		init_ssh
		render_config
		connect
		current=$(on_host readlink /opt/ct) || die "could not read /opt/ct on the host"
		host_rollback "${current}" || die "the rollback job failed on the host (its log is above)"
		site_checks rollback || die "the site failed its checks from this computer"
		step "Done"
		on_host sudo bash "${REMOTE}" status
		;;
	deploy)
		refuse_on_demo_day
		local_checks
		init_ssh
		render_config
		connect
		# Empty on a first deploy: readlink exits 1 when there is no /opt/ct, and ssh 255 when it fails.
		current=$(on_host readlink /opt/ct) || [[ $? -eq 1 ]] || die "could not read /opt/ct on the host"
		host_deploy "${rev}"
		if ! site_checks deploy; then
			if ! host_rollback "${deployed}"; then
				if [[ -z "${current}" ]]; then
					say "a first deploy has no earlier release to go back to: check that ${DOMAIN} leads to ${SSH_HOST}, then deploy again"
				else
					say "the rollback failed (the reason is above): see ${self} --status"
				fi
			fi
			die "the site failed its checks from this computer"
		fi
		step "Done"
		on_host sudo bash "${REMOTE}" status
		;;
	*) die "unknown mode ${mode}" ;;
	esac
}

# Run when executed; a test may source this file for its functions.
if [[ "${BASH_SOURCE[0]}" = "$0" ]]; then main "$@"; fi
