#!/usr/bin/env bash
# shellcheck disable=SC2310 # functions used in conditions return their status explicitly
# The server side of deploy/deploy.sh, run as root on the gateway host (Ubuntu 24.04, arm64 or amd64).
# deploy.sh uploads it with each release; a deploy installs it as /usr/local/lib/ct/deploy-remote.sh
# for status, rollback and following a job by hand.
#
# Deploys and rollbacks run as jobs: a transient systemd unit, ct-deploy-ID, detached from the SSH
# session that started it, writing its log to /var/lib/ct-deploy/ID/log and its exit status to
# /var/lib/ct-deploy/ID/exit. A job holds the deploy lock (flock on /run/ct-deploy.lock) for its
# whole life, so a Ctrl-C on the operator's side or a dropped connection leaves it to finish: the
# health verdict, and a switch back to the previous release when the checks fail.
#
#   remote.sh start DIR REV     move the uploaded DIR into a job folder and start a deploy job;
#                               prints the job id
#   remote.sh start-rollback EXPECTED
#                               start a rollback job, when /opt/ct is the release EXPECTED (a full
#                               path in /opt/ct-releases); prints the job id
#   remote.sh follow ID         print the job's log until the job ends; exit with its status
#   remote.sh status            releases, backups, the last copy in S3, the steward's mails, the lock,
#                               recent jobs, services, versions, ports
#
# A deploy job runs setup (sqlite3, the users ct and caddy, folders, the pinned Caddy; it saves the
# installed units and Caddyfile to the job folder's before/, then installs both units and the
# Caddyfile from the job folder, each only when missing or changed), then release (check the
# folder against SHA256SUMS, BUILDINFO and the gateway's revision, back up the database, install a
# new release with its units and Caddyfile in config/, record the previous one, switch /opt/ct,
# restart, check health; on failure switch back, put back the units and Caddyfile from before/,
# and restart), and writes the release it made live to the job folder's `release` file. A deploy
# job that fails before its release is healthy puts back the units and Caddyfile from before/ as
# it ends, so the old release never runs under a unit or Caddyfile made for the new one. A healthy
# release whose previous release has no config/ (one made before releases kept it) records
# before/ there. A rollback job checks /opt/ct is still EXPECTED, backs up the database, switches
# /opt/ct to the previous release, records the release it left, puts back the units and Caddyfile
# from the previous release's config/ (when it has one), restarts and checks health.
#
# The nightly copy of the database to S3 (ADR 0061), ct-backup.sh with its unit, timer and
# backup.env, is installed after the release is healthy, and put back after a rollback is. Each
# happens in a subshell whose failure prints a warning: the job's verdict is the release's alone.
# The steward's mails (ADR 0090), ct-alert.sh with its unit, timer and alert.env, go the same way on the
# hub, whose deploy alone uploads them.
# The heartbeat to the hub, ct-beacon.service, goes the same way on a gateway other than the hub
# (ADR 0062), and is restarted each time so it runs the live release's binary.
#
# Each switch is two renames, the /opt/ct link and the PREVIOUS file. A job killed between them
# leaves the first done, so the order is chosen for that case: a forward switch records PREVIOUS
# first, a switch back or rollback moves /opt/ct first (scripts/test/test_remote_switch.sh).
set -euo pipefail
export LC_ALL=C

readonly CADDY_VERSION=2.11.9
# caddy_2.11.9_linux_{arm64,amd64}.tar.gz from github.com/caddyserver/caddy/releases/tag/v2.11.9:
# each SHA-256 is the release asset's digest on GitHub, and each SHA-512 is its line in the
# release's caddy_2.11.9_checksums.txt. Both must match before the binary is installed.
readonly CADDY_ARM64_SHA256=5e377cff994fc9362a6fcf695c53f226cfca3a3ef85bd3a3687cf252d6310165
readonly CADDY_ARM64_SHA512=9e5e76d7888542924de2c25353ae87c5f77e2a22c5b1198633cae13688922282e05383d142599205c88d8d80eee5e967d291214d7abce4835329a191b20dd6e0
readonly CADDY_AMD64_SHA256=5b8cb7faf8726a2028ad96a66e54e6e81e8f361bc6175e5d22bbd997cc5177fb
readonly CADDY_AMD64_SHA512=0e85544340290a16ce4bfb76fe7d65e9de1bf3a6e67f5ccfff30b30d27ea4c73e078077b7bf3e58ae60b6b12e44327705287059c775bca5782e8ee85ea7edd75
readonly DOMAIN=communitytokens.org
readonly LOCK=/run/ct-deploy.lock
readonly OWNER=/run/ct-deploy.owner
readonly KEEP_JOBS=20
# Host paths, plain variables so scripts/test/test_remote_switch.sh can move them.
RELEASES=/opt/ct-releases
CURRENT=/opt/ct
PREVIOUS=${RELEASES}/PREVIOUS
JOBS=/var/lib/ct-deploy
UNITS=/etc/systemd/system
CADDY_ETC=/etc/caddy
CADDY_HOME=/var/lib/caddy
LIBDIR=/usr/local/lib/ct
CT_ETC=/etc/ct
STATE=/var/lib/ct
DB=${STATE}/ct.db
BACKUPS=${STATE}/backups
BEACON_STATE=/var/lib/ct-beacon
ALERT_STATE=/var/lib/ct-alert
SYSCTL_D=/etc/sysctl.d
readonly KEEP_RELEASES=5
readonly KEEP_BACKUPS=20
readonly COPY_LATE_SECONDS=$((36 * 3600))
readonly GATEWAYS="ct-gateway-linux-arm64 ct-gateway-linux-amd64"
readonly AGENTS="ct-agent-darwin-arm64 ct-agent-darwin-amd64 ct-agent-linux-arm64 ct-agent-linux-amd64
	ct-agent-windows-amd64.exe ct-agent-windows-arm64.exe"
readonly EXECS="ct-exec-darwin-arm64 ct-exec-darwin-amd64 ct-exec-linux-arm64 ct-exec-linux-amd64"
# The licence texts scripts/build.sh ships with the binaries (ADR 0067).
readonly LICENCES="LICENSE THIRD_PARTY_NOTICES"

say() { printf '  %s\n' "$*"; }
die() {
	printf 'remote.sh: %s\n' "$*" >&2
	exit 1
}
utc() { date -u +%Y%m%dT%H%M%SZ; }

retry() { # retry SECONDS COMMAND...: run COMMAND each second until it succeeds; the last try's error shows
	local seconds=$1 i
	shift
	for ((i = 1; i < seconds; i++)); do
		if "$@" 2>/dev/null; then return 0; fi
		sleep 1
	done
	"$@"
}

write_state() { # write_state FILE VALUE: replace FILE through a rename, never half written
	printf '%s\n' "$2" >"$1.new"
	mv -f "$1.new" "$1"
}

lock_is_free() { flock -n "${LOCK}" true; }

refuse_if_locked() {
	local holder
	if lock_is_free; then return 0; fi
	holder=$(cat "${OWNER}" 2>/dev/null || true)
	die "another job holds the deploy lock (${holder:-unknown}); see remote.sh status"
}

take_lock() { # take_lock WHO: hold the deploy lock on fd 9 until this process ends
	local holder
	exec 9<>"${LOCK}"
	if ! flock -n 9; then
		holder=$(cat "${OWNER}" 2>/dev/null || true)
		die "another job holds the deploy lock (${holder:-unknown}); it is released when that job ends"
	fi
	write_state "${OWNER}" "$1, pid $$"
	say "took the deploy lock ${LOCK}"
}

prune_jobs() { # keep the newest job folders; a job without a verdict stays
	local i
	local -a all
	shopt -s nullglob
	all=("${JOBS}"/2*) # named by UTC time, so the glob lists them oldest first
	shopt -u nullglob
	for ((i = 0; i < ${#all[@]} - KEEP_JOBS; i++)); do
		if [[ -f "${all[i]}/exit" ]]; then rm -rf "${all[i]}"; fi
	done
}

launch() { # launch ID DIR KIND [REV]: DIR becomes the job folder and the job starts, detached
	local id=$1 dir=$2 job=${JOBS}/$1
	shift 2
	install -d -m 0700 -o root -g root "${JOBS}"
	[[ ! -e "${job}" ]] || die "job ${id} exists already"
	mv -T "${dir}" "${job}"
	chown -R root:root "${job}"
	chmod 0700 "${job}"
	: >"${job}/log"
	systemd-run --quiet --collect --unit="ct-deploy-${id}" --description="Community Tokens deploy job ${id}" \
		--property="StandardOutput=append:${job}/log" --property="StandardError=append:${job}/log" \
		/bin/bash "${job}/remote.sh" job "${id}" "$@"
	prune_jobs
	printf '%s\n' "${id}"
}

start() { # start DIR REV
	local dir=$1 rev=$2 id
	[[ "${rev}" =~ ^[0-9a-f]{7}$ ]] || die "revision ${rev} is not a 7-character commit"
	[[ -f "${dir}/remote.sh" ]] || die "${dir} holds no remote.sh"
	refuse_if_locked
	id=$(utc)-${rev}
	launch "${id}" "${dir}" deploy "${rev}"
}

current_is() { # current_is EXPECTED: /opt/ct links to EXPECTED, or die naming both
	local current
	current=$(readlink "${CURRENT}" || true)
	[[ "${current}" = "$1" ]] ||
		die "the current release is ${current:-none} where the rollback expected $1; nothing done"
}

start_rollback() { # start_rollback EXPECTED
	local expected=$1 tmp id
	[[ "${expected}" = "${RELEASES}"/2* && "${expected}" != */../* ]] || die "${expected} is not a release in ${RELEASES}"
	current_is "${expected}"
	refuse_if_locked
	tmp=$(mktemp -d)
	install -m 0700 "${BASH_SOURCE[0]}" "${tmp}/remote.sh"
	id=$(utc)-rollback
	launch "${id}" "${tmp}" rollback "${expected}"
}

follow() { # follow ID: print the job's log until the job ends; exit with its status
	local id=$1 job pid status
	[[ "${id}" =~ ^[0-9]{8}T[0-9]{6}Z-[a-z0-9]+$ ]] || die "${id} is not a job id"
	job=${JOBS}/${id}
	[[ -f "${job}/log" ]] || die "there is no job ${id}"
	pid=$(systemctl show --property MainPID --value "ct-deploy-${id}.service" 2>/dev/null || true)
	if [[ "${pid}" =~ ^[1-9][0-9]*$ ]]; then
		tail -n +1 -f --pid="${pid}" "${job}/log"
	else
		cat "${job}/log"
	fi
	for _ in 1 2 3 4 5; do
		if [[ -f "${job}/exit" ]]; then break; fi
		sleep 1
	done
	[[ -f "${job}/exit" ]] || die "job ${id} ended without a verdict; its log is ${job}/log"
	status=$(cat "${job}/exit")
	exit "${status}"
}

job_dir=
restore_on_failure= # a folder of saved units and Caddyfile, set from setup until the release is healthy
finish() { # finish STATUS: write the verdict where follow reads it, and drop the uploaded files
	local status=$1
	trap - EXIT
	if [[ "${status}" != 0 && -n "${restore_on_failure}" ]]; then
		say "putting back the units and Caddyfile the live release runs under"
		restore_config "${restore_on_failure}" || say "could not put back the units and Caddyfile from ${restore_on_failure}"
	fi
	if [[ "${status}" = 0 ]]; then say "verdict: success"; else say "verdict: failed (exit ${status})"; fi
	find "${job_dir}" -maxdepth 1 -type f ! -name log ! -name exit ! -name remote.sh ! -name release -delete 2>/dev/null || true
	write_state "${job_dir}/exit" "${status}"
	exit "${status}"
}

job() { # job ID KIND [REV]: the body of the unit ct-deploy-ID
	local id=$1 kind=$2 started
	job_dir=${JOBS}/${id}
	trap 'finish "$?"' EXIT
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	started=$(date -u +%FT%TZ)
	say "job ${id}: ${kind}, started ${started}"
	take_lock "job ${id} (${kind}) since ${started}"
	case ${kind} in
	deploy)
		[[ $# -eq 3 ]] || die "usage: remote.sh job ID deploy REV"
		setup "${job_dir}"
		release "${job_dir}" "$3"
		(install_copy "${job_dir}") ||
			say "WARNING: the nightly copy to S3 was not updated (the reason is above); the release is live without the change"
		(install_alert "${job_dir}") ||
			say "WARNING: the steward's mails were not updated (the reason is above); the release is live without the change"
		(install_beacon "${job_dir}") ||
			say "WARNING: the heartbeat to the hub was not updated (the reason is above); the release is live without the change"
		(install_sysctl "${job_dir}") ||
			say "WARNING: the kernel settings were not updated (the reason is above); the release is live without the change"
		;;
	rollback)
		[[ $# -eq 3 ]] || die "usage: remote.sh job ID rollback EXPECTED"
		rollback "$3"
		;;
	*) die "unknown job kind ${kind}" ;;
	esac
}

put_changed=0
put() { # put SRC DEST MODE: install SRC as DEST, owned by root, when they differ; sets put_changed
	put_changed=0
	if [[ -f "$2" ]] && cmp -s "$1" "$2"; then return 0; fi
	install -m "$3" -o root -g root "$1" "$2"
	put_changed=1
	say "installed $2"
}

# The files a deploy installs from its upload and a release keeps in its config/ folder.
readonly CONFIG_FILES="ct-gateway.service caddy.service Caddyfile"
config_dest() { # config_dest NAME: where the host keeps NAME
	if [[ "$1" = Caddyfile ]]; then printf '%s/Caddyfile\n' "${CADDY_ETC}"; else printf '%s/%s\n' "${UNITS}" "$1"; fi
}

save_config() { # save_config DIR: copy the installed units and Caddyfile, those that exist, into DIR
	local dir=$1 f dest
	install -d -m 0700 -o root -g root "${dir}"
	for f in ${CONFIG_FILES}; do
		dest=$(config_dest "${f}")
		if [[ -f "${dest}" ]]; then install -m 0644 -o root -g root "${dest}" "${dir}/${f}"; fi
	done
}

# restore_config DIR: put back the units and Caddyfile DIR holds, then reload what changed: systemd
# for a unit, and Caddy for its unit (a restart) or the Caddyfile (a reload).
restore_config() {
	local dir=$1 f dest units=0 caddy_unit=0 caddyfile=0
	if [[ ! -d "${dir}" ]]; then
		say "no saved units or Caddyfile in ${dir}; the installed ones stay"
		return 0
	fi
	for f in ${CONFIG_FILES}; do
		if [[ ! -f "${dir}/${f}" ]]; then continue; fi
		dest=$(config_dest "${f}")
		put "${dir}/${f}" "${dest}" 0644
		case ${f} in
		ct-gateway.service) units=${put_changed} ;;
		caddy.service) caddy_unit=${put_changed} ;;
		*) caddyfile=${put_changed} ;;
		esac
	done
	if [[ "$((units + caddy_unit))" -gt 0 ]]; then systemctl daemon-reload; fi
	if [[ "${caddy_unit}" = 1 ]]; then
		systemctl restart caddy.service
		say "restarted caddy"
	elif [[ "${caddyfile}" = 1 ]]; then
		if systemctl reload caddy.service; then say "reloaded caddy"; else
			systemctl restart caddy.service
			say "restarted caddy (reload failed)"
		fi
	fi
}

# The two scripts that a timer starts: the nightly copy to S3 (ct-backup, ADR 0061) and the steward's mails
# (ct-alert, ADR 0090). Each has a script, a service, a timer and a setting named after it. These run where
# errexit is off, in a subshell under ||, so each step checks its own result.
readonly COPY_FILES="ct-backup.sh ct-backup.service ct-backup.timer"
readonly ALERT_FILES="ct-alert.sh ct-alert.service ct-alert.timer"
timed_files() { printf '%s.sh %s.service %s.timer\n' "$1" "$1" "$1"; }
timed_dest() { # timed_dest NAME: where the host keeps NAME
	case $1 in
	*.sh) printf '%s/%s\n' "${LIBDIR}" "$1" ;;
	*.env) printf '%s/%s\n' "${CT_ETC}" "$1" ;;
	*) printf '%s/%s\n' "${UNITS}" "$1" ;;
	esac
}

put_timed() { # put_timed NAME DIR: install the parts of ct-backup or ct-alert that DIR holds, and start the timer they set
	local name=$1 dir=$2 f dest mode files units=0
	files=$(timed_files "${name}")
	for f in ${files} "${name#ct-}.env"; do
		if [[ ! -f "${dir}/${f}" ]]; then continue; fi
		dest=$(timed_dest "${f}")
		mode=0644
		if [[ "${f}" = *.sh ]]; then mode=0755; fi
		put "${dir}/${f}" "${dest}" "${mode}"
		cmp -s "${dir}/${f}" "${dest}" || return 1
		if [[ "${f}" = *.service || "${f}" = *.timer ]]; then units=$((units + put_changed)); fi
	done
	if [[ ! -f "${UNITS}/${name}.timer" ]]; then return 0; fi
	if [[ "${units}" -gt 0 ]]; then systemctl daemon-reload || return 1; fi
	systemd-analyze verify "${UNITS}/${name}.service" "${UNITS}/${name}.timer" || return 1
	systemctl enable --quiet "${name}.timer" || return 1
	if [[ "${units}" -gt 0 ]] || ! systemctl is-active --quiet "${name}.timer"; then
		systemctl restart "${name}.timer" || return 1
		say "started ${name}.timer"
	fi
}

replace_timed() { # replace_timed NAME DIR: put the parts DIR holds, or the earlier ones again when one is bad
	local name=$1 dir=$2 f dest files any=0
	local before=${job_dir}/before-${name}
	files=$(timed_files "${name}")
	for f in ${files}; do
		if [[ -f "${dir}/${f}" ]]; then any=1; fi
	done
	if [[ "${any}" = 0 ]]; then return 0; fi # a release from before this one had them: the installed ones stay
	if [[ -f "${dir}/${name}.sh" ]] && ! bash -n "${dir}/${name}.sh"; then
		say "${name}.sh does not parse"
		return 1
	fi
	install -d -m 0700 -o root -g root "${before}" || return 1
	for f in ${files} "${name#ct-}.env"; do
		dest=$(timed_dest "${f}")
		if [[ -f "${dest}" ]]; then install -m 0644 -o root -g root "${dest}" "${before}/${f}" || return 1; fi
	done
	if put_timed "${name}" "${dir}"; then return 0; fi
	say "putting back the earlier files of ${name}"
	put_timed "${name}" "${before}" || say "could not put all of them back"
	return 1
}

install_timed() { # install_timed NAME DIR: the uploaded parts, which must all be there
	local name=$1 dir=$2 f files
	files=$(timed_files "${name}")
	for f in ${files} "${name#ct-}.env"; do
		if [[ ! -s "${dir}/${f}" ]]; then
			say "the upload has no ${f}"
			return 1
		fi
	done
	install -d -m 0755 -o root -g root "${CT_ETC}" || return 1
	replace_timed "${name}" "${dir}"
}

install_copy() { install_timed ct-backup "$1"; }

has_mails() { [[ -f "$1/ct-alert.service" || -f "$1/ct-alert.sh" || -f "$1/ct-alert.timer" ]]; }
install_alert() { # install_alert DIR: the steward's mails, on the hub alone, whose deploy uploads them
	has_mails "$1" || return 0
	install_timed ct-alert "$1"
}

# A release from before the desk leaves the desk's tables alone, so what a decision dropped for Undo and the
# open sessions go here. Undo's pictures were promised to go after 30 minutes.
forget_desk() {
	runuser -u ct -- sqlite3 "${DB}" ".timeout 10000" "PRAGMA secure_delete=1; DELETE FROM showcase_undo_rows; DELETE FROM showcase_undo;
DELETE FROM showcase_looks WHERE revision NOT IN (SELECT revision FROM showcase_entries WHERE state IN ('waiting','ask','live')); DELETE FROM desk_sessions; DELETE FROM desk_codes;" >/dev/null
}

# The heartbeat to the hub (ADR 0062). As with the nightly copy, these run where errexit is off.
beacon_enrolled() { [[ -f "${BEACON_STATE}/constellation-beacon.json" ]]; }

put_beacon() { # put_beacon FILE: install FILE, when it is there, and restart an enrolled gateway's beacon
	local unit=${UNITS}/ct-beacon.service
	if [[ -f "$1" ]]; then
		put "$1" "${unit}" 0644
		cmp -s "$1" "${unit}" || return 1
		if [[ "${put_changed}" = 1 ]]; then systemctl daemon-reload || return 1; fi
	fi
	systemd-analyze verify "${unit}" || return 1
	systemctl enable --quiet ct-beacon.service || return 1
	if ! beacon_enrolled; then
		say "ct-beacon.service waits: this gateway is not enrolled at the hub"
		return 0
	fi
	systemctl restart ct-beacon.service || return 1
	say "restarted ct-beacon"
}

install_beacon() { # install_beacon DIR: the unit DIR holds, or else the installed one; the hub has neither
	local file=$1/ct-beacon.service unit=${UNITS}/ct-beacon.service before=${job_dir}/before-beacon
	if [[ ! -f "${file}" && ! -f "${unit}" ]]; then return 0; fi
	install -d -m 0700 -o ct -g ct "${BEACON_STATE}" || return 1
	if [[ -f "${unit}" ]]; then install -m 0644 -o root -g root "${unit}" "${before}" || return 1; fi
	if put_beacon "${file}"; then return 0; fi
	if [[ ! -f "${before}" ]]; then
		rm -f "${unit}"
		systemctl daemon-reload || true
		return 1
	fi
	say "putting back the earlier ct-beacon.service"
	put_beacon "${before}" || say "could not put it back"
	return 1
}

# Kernel settings against floods (ADR 0102). sysctl -e passes over a key that this kernel lacks, such as IPv6's.
install_sysctl() { # install_sysctl DIR: apply DIR's ct-hardening.sysctl, keeping the earlier copy on error; take the file away when DIR has none
	local file=$1/ct-hardening.sysctl dest=${SYSCTL_D}/99-ct-hardening.conf before=${job_dir}/before-sysctl
	if [[ ! -f "${file}" ]]; then
		if [[ -f "${dest}" ]]; then
			rm -f "${dest}" || return 1
			say "took away ${dest}, which this release has none of: what it set stays until the computer restarts"
		fi
		return 0
	fi
	install -d -m 0755 -o root -g root "${SYSCTL_D}" || return 1
	if [[ -f "${dest}" ]]; then install -m 0644 -o root -g root "${dest}" "${before}" || return 1; fi
	put "${file}" "${dest}" 0644 || return 1
	if sysctl -e -p "${dest}" >/dev/null; then
		say "applied the kernel settings (${dest})"
		return 0
	fi
	if [[ -f "${before}" ]]; then
		say "putting back the earlier ${dest}"
		put "${before}" "${dest}" 0644 || true
		sysctl -e -p "${dest}" >/dev/null || true
	else
		rm -f "${dest}"
		say "took away ${dest}: a setting that did apply stays until the computer restarts"
	fi
	return 1
}

as_caddy() {
	runuser -u caddy -- env XDG_DATA_HOME=/var/lib XDG_CONFIG_HOME=/var/lib/caddy/config /usr/local/bin/caddy "$@"
}

ensure_user() { # ensure_user NAME HOME: a system user and group with no login
	if id -u "$1" >/dev/null 2>&1; then return 0; fi
	useradd --system --user-group --home-dir "$2" --no-create-home --shell /usr/sbin/nologin "$1"
	say "created the system user $1"
}

host_arch() { # arm64 or amd64 for this host, or stop
	local machine
	machine=$(uname -m)
	case ${machine} in
	aarch64 | arm64) printf 'arm64\n' ;;
	x86_64 | amd64) printf 'amd64\n' ;;
	*) die "this host is ${machine}; the gateway builds are linux/arm64 and linux/amd64" ;;
	esac
}

caddy_changed=0
install_caddy() {
	local have='' tmp url arch sha256 sha512
	caddy_changed=0
	if [[ -x /usr/local/bin/caddy ]]; then have=$(/usr/local/bin/caddy version 2>/dev/null || true); fi
	if [[ "${have}" = "v${CADDY_VERSION} "* ]]; then
		say "caddy v${CADDY_VERSION} is installed"
		return 0
	fi
	arch=$(host_arch)
	case ${arch} in
	arm64)
		sha256=${CADDY_ARM64_SHA256}
		sha512=${CADDY_ARM64_SHA512}
		;;
	amd64)
		sha256=${CADDY_AMD64_SHA256}
		sha512=${CADDY_AMD64_SHA512}
		;;
	*) die "no pinned Caddy checksums for ${arch}" ;;
	esac
	tmp=$(mktemp -d)
	url=https://github.com/caddyserver/caddy/releases/download/v${CADDY_VERSION}/caddy_${CADDY_VERSION}_linux_${arch}.tar.gz
	curl -fsSL --proto '=https' --proto-redir '=https' --retry 3 -o "${tmp}/caddy.tar.gz" "${url}"
	if ! printf '%s  %s\n' "${sha256}" "${tmp}/caddy.tar.gz" | sha256sum --check --quiet --strict -; then
		rm -rf "${tmp}"
		die "the Caddy download does not match the pinned SHA-256; nothing installed"
	fi
	if ! printf '%s  %s\n' "${sha512}" "${tmp}/caddy.tar.gz" | sha512sum --check --quiet --strict -; then
		rm -rf "${tmp}"
		die "the Caddy download does not match the release's SHA-512; nothing installed"
	fi
	tar -xzf "${tmp}/caddy.tar.gz" -C "${tmp}" caddy
	install -m 0755 -o root -g root "${tmp}/caddy" /usr/local/bin/caddy
	rm -rf "${tmp}"
	have=$(/usr/local/bin/caddy version)
	say "installed caddy ${have%% *} (${arch}) in /usr/local/bin, checked against the pinned SHA-256 and SHA-512"
	caddy_changed=1
}

setup() {
	local dir=$1 units_changed=0 caddyfile_changed=0 caddy_unit_changed=0 errors
	host_arch >/dev/null

	if ! command -v sqlite3 >/dev/null; then
		DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 apt-get -qq -o DPkg::Lock::Timeout=120 update
		DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 apt-get -qq -o DPkg::Lock::Timeout=120 install -y sqlite3 >/dev/null
		say "installed sqlite3 (database backups)"
	fi
	ensure_user ct "${STATE}"
	ensure_user caddy "${CADDY_HOME}"
	install -d -m 0755 -o root -g root "${RELEASES}" "${CADDY_ETC}" "${LIBDIR}"
	install -d -m 0700 -o ct -g ct "${STATE}" "${BACKUPS}"
	install -d -m 0700 -o caddy -g caddy "${CADDY_HOME}"
	if has_mails "${dir}"; then # before the gateway starts, whose unit may write there when the folder exists
		ensure_user ct-alert /nonexistent
		# The gateway writes there, and the unit's user reads, moves and deletes as the group. The set-group-ID bit
		# gives each file that group, and nobody else may look.
		install -d -m 2770 -o ct -g ct-alert "${ALERT_STATE}" "${ALERT_STATE}/out" "${ALERT_STATE}/refused"
	fi
	install_caddy

	put "${dir}/remote.sh" "${LIBDIR}/deploy-remote.sh" 0755
	# The units and Caddyfile the live release runs under, put back when this job fails before its
	# release is healthy (finish, and the switch back in release).
	save_config "${dir}/before"
	restore_on_failure=${dir}/before
	put "${dir}/ct-gateway.service" "${UNITS}/ct-gateway.service" 0644
	units_changed=${put_changed}
	put "${dir}/caddy.service" "${UNITS}/caddy.service" 0644
	caddy_unit_changed=${put_changed}
	if [[ "$((units_changed + caddy_unit_changed))" -gt 0 ]]; then systemctl daemon-reload; fi
	if ! errors=$(systemd-analyze verify "${UNITS}/caddy.service" 2>&1); then
		die "systemd-analyze verify caddy.service: ${errors}"
	fi
	say "systemd-analyze verify caddy.service: clean"

	# The Caddyfile is validated by Caddy, as the caddy user, before it replaces the running one.
	install -m 0644 -o root -g root "${dir}/Caddyfile" "${CADDY_ETC}/Caddyfile.new"
	if ! errors=$(as_caddy validate --config "${CADDY_ETC}/Caddyfile.new" --adapter caddyfile 2>&1); then
		rm -f "${CADDY_ETC}/Caddyfile.new"
		die "the Caddyfile does not validate: ${errors}"
	fi
	if cmp -s "${CADDY_ETC}/Caddyfile.new" "${CADDY_ETC}/Caddyfile"; then
		rm -f "${CADDY_ETC}/Caddyfile.new"
	else
		mv "${CADDY_ETC}/Caddyfile.new" "${CADDY_ETC}/Caddyfile"
		caddyfile_changed=1
		say "installed ${CADDY_ETC}/Caddyfile (validated)"
	fi

	systemctl enable --quiet caddy.service ct-gateway.service
	if [[ "$((caddy_changed + caddy_unit_changed))" -gt 0 ]]; then
		systemctl restart caddy.service
		say "restarted caddy"
	elif [[ "${caddyfile_changed}" = 1 ]]; then
		if systemctl reload caddy.service; then say "reloaded caddy"; else
			systemctl restart caddy.service
			say "restarted caddy (reload failed)"
		fi
	elif ! systemctl is-active --quiet caddy.service; then
		systemctl start caddy.service
		say "started caddy"
	else
		say "caddy is running with this Caddyfile"
	fi
}

backup() { # backup REV: copy the database with SQLite's online backup, then check the copy
	local rev=$1 file check
	if [[ ! -f "${DB}" ]]; then
		say "no database yet, so nothing to back up"
		return 0
	fi
	file=${BACKUPS}/ct-$(utc)-before-${rev}.db
	runuser -u ct -- sqlite3 "${DB}" ".timeout 10000" ".backup '${file}'"
	chmod 0600 "${file}"
	check=$(runuser -u ct -- sqlite3 "${file}" "PRAGMA integrity_check;")
	[[ "${check}" = ok ]] || die "the backup ${file} fails its integrity check (${check}); nothing switched"
	say "backed up the database to ${file} (integrity check ok)"
	last_backup=${file}
}

switch() { # switch RELEASE: point /opt/ct at RELEASE in one rename
	ln -sfn "$1" "${CURRENT}.new"
	mv -T "${CURRENT}.new" "${CURRENT}"
	say "switched ${CURRENT} to $1"
}

# The three switches. Killed between their two renames:
forward_switch() { # forward_switch RELEASE LEAVING: /opt/ct stays on LEAVING, which PREVIOUS names
	if [[ -n "$2" ]]; then write_state "${PREVIOUS}" "$2"; fi
	switch "$1"
}
switch_back() { # switch_back RELEASE OLD_PREVIOUS: /opt/ct is back on RELEASE; PREVIOUS names it too
	switch "$1"
	if [[ -n "$2" ]]; then write_state "${PREVIOUS}" "$2"; else rm -f "${PREVIOUS}"; fi
}
rollback_switch() { # rollback_switch TARGET LEAVING: the rollback has happened; PREVIOUS names TARGET
	switch "$1"
	write_state "${PREVIOUS}" "$2"
}

restart_gateway() { # clears a failed state first, so a crash loop never blocks the restart
	systemctl reset-failed ct-gateway.service 2>/dev/null || true
	systemctl restart ct-gateway.service
	say "restarted ct-gateway"
}

gateway_answers() { curl -fsS -o /dev/null --max-time 5 -H "Host: ${DOMAIN}" http://127.0.0.1:8080/api/boxes; }
caddy_answers() { curl -fsS -o /dev/null --max-time 5 --resolve "${DOMAIN}:443:127.0.0.1" "https://${DOMAIN}/api/boxes"; }

healthy() { # healthy RELEASE: ct-gateway runs RELEASE's binary and answers, directly and through Caddy
	local rel=$1 pid exe later errors
	if ! retry 30 systemctl is-active --quiet ct-gateway.service; then
		say "ct-gateway is not active"
		journalctl -u ct-gateway.service -n 20 --no-pager || true
		return 1
	fi
	pid=$(systemctl show --property MainPID --value ct-gateway.service)
	exe=$(readlink "/proc/${pid}/exe" || true)
	if [[ "${exe}" != "${rel}/ct-gateway" ]]; then
		say "ct-gateway runs ${exe:-nothing}, expected ${rel}/ct-gateway"
		return 1
	fi
	sleep 3
	later=$(systemctl show --property MainPID --value ct-gateway.service)
	if [[ "${later}" != "${pid}" ]]; then
		say "ct-gateway restarted on its own (pid ${pid}, then ${later})"
		journalctl -u ct-gateway.service -n 20 --no-pager || true
		return 1
	fi
	say "ct-gateway is active, pid ${pid}, running ${exe}"
	if ! errors=$(systemd-analyze verify "${UNITS}/ct-gateway.service" 2>&1); then
		say "systemd-analyze verify ct-gateway.service: ${errors}"
		return 1
	fi
	say "systemd-analyze verify ct-gateway.service: clean"
	if ! retry 20 gateway_answers; then
		say "the gateway does not answer /api/boxes on 127.0.0.1:8080"
		return 1
	fi
	say "the gateway answers /api/boxes on 127.0.0.1:8080"
	if ! retry 120 caddy_answers; then
		say "Caddy does not answer https://${DOMAIN}/api/boxes on this host"
		return 1
	fi
	say "Caddy answers https://${DOMAIN}/api/boxes on this host, with a certificate curl accepts"
}

prune() { # keep the newest releases (and the current and previous ones) and backups
	local current previous r i
	local -a all
	current=$(readlink "${CURRENT}" || true)
	previous=$(cat "${PREVIOUS}" 2>/dev/null || true)
	shopt -s nullglob
	all=("${RELEASES}"/2*) # named by UTC time, so the glob lists them oldest first
	for ((i = 0; i < ${#all[@]} - KEEP_RELEASES; i++)); do
		r=${all[i]}
		if [[ "${r}" = "${current}" || "${r}" = "${previous}" ]]; then continue; fi
		rm -rf "${r}"
		say "removed the old release ${r}"
	done
	all=("${BACKUPS}"/ct-*.db)
	shopt -u nullglob
	for ((i = 0; i < ${#all[@]} - KEEP_BACKUPS; i++)); do
		rm -f "${all[i]}"
		say "removed the old backup ${all[i]}"
	done
}

last_backup=
release() {
	local dir=$1 rev=$2 arch gw said name rel prev old_previous f now built goversion
	[[ "${rev}" =~ ^[0-9a-f]{7}$ ]] || die "revision ${rev} is not a 7-character commit"
	arch=$(host_arch)
	gw=ct-gateway-linux-${arch}
	cd "${dir}"
	sha256sum --check --quiet --strict SHA256SUMS || die "the uploaded files do not match SHA256SUMS; nothing switched"
	for f in ${GATEWAYS} ${AGENTS} ${EXECS} install.sh ${LICENCES}; do
		grep -q "  ${f}\$" SHA256SUMS || die "SHA256SUMS does not list ${f}; nothing switched"
	done
	said=$(./"${gw}" version)
	[[ "${said}" = "ct-gateway "*" (${rev})" ]] || die "the uploaded gateway says '${said}' where revision ${rev} was expected; nothing switched"
	say "the upload matches SHA256SUMS; the gateway (${arch}) says: ${said}"
	[[ -f BUILDINFO ]] || die "the upload has no BUILDINFO; nothing switched"
	built=$(sed -n 's/^revision //p' BUILDINFO)
	[[ "${built}" = "${rev}" ]] || die "BUILDINFO names revision ${built:-none} where ${rev} was expected; nothing switched"
	goversion=$(grep '^go version ' BUILDINFO || true)
	[[ -n "${goversion}" ]] || die "BUILDINFO has no go version line; nothing switched"
	say "built with ${goversion}"

	name=$(utc)-${rev}
	rel=${RELEASES}/${name}
	install -d -m 0755 -o root -g root "${rel}" "${rel}/dl" "${rel}/config"
	install -m 0755 -o root -g root "${gw}" "${rel}/ct-gateway"
	for f in ${AGENTS} ${EXECS} install.sh ${LICENCES} SHA256SUMS; do install -m 0644 -o root -g root "${f}" "${rel}/dl/${f}"; done
	# The units and Caddyfile this release runs under, which a rollback to it puts back.
	for f in ${CONFIG_FILES}; do install -m 0644 -o root -g root "${f}" "${rel}/config/${f}"; done
	# The nightly copy's script and units too, and the mails'. Their backup.env and alert.env stay the host's:
	# the bucket and the topic outlive a release, and an older release may name none.
	for f in ${COPY_FILES} ${ALERT_FILES} ct-beacon.service ct-hardening.sysctl; do
		if [[ -f "${f}" ]]; then install -m 0644 -o root -g root "${f}" "${rel}/config/${f}" || say "could not keep ${f} with the release"; fi
	done
	now=$(date -u +%FT%TZ)
	printf 'revision %s\ninstalled %s\n%s\n%s\n' "${rev}" "${now}" "${said}" "${goversion}" >"${rel}/RELEASE"
	say "installed the release ${rel}"
	cd /

	prev=$(readlink "${CURRENT}" || true)
	old_previous=$(cat "${PREVIOUS}" 2>/dev/null || true)
	backup "${rev}"
	forward_switch "${rel}" "${prev}"
	restart_gateway
	if healthy "${rel}"; then
		restore_on_failure= # the new units and Caddyfile stay with the live release
		# A release made before releases kept their config/ gets the units and Caddyfile it ran
		# under, so a rollback to it puts them back.
		if [[ -n "${prev}" && ! -d "${prev}/config" && -d "${dir}/before" ]]; then
			install -d -m 0755 -o root -g root "${prev}/config"
			for f in ${CONFIG_FILES}; do
				if [[ -f "${dir}/before/${f}" ]]; then install -m 0644 -o root -g root "${dir}/before/${f}" "${prev}/config/${f}"; fi
			done
			say "recorded the units and Caddyfile ${prev} ran under in ${prev}/config"
		fi
		prune
		write_state "${dir}/release" "${rel}"
		say "release ${name} is live; previous release: ${prev:-none}; database backup: ${last_backup:-none}"
		return 0
	fi
	if [[ -z "${prev}" ]]; then
		say "this was the first deploy, so there is no earlier release to go back to and the new one stays in place"
		say "fix what the check above names, make sure ${DOMAIN} leads to this server and ports 80 and 443 are open, then deploy again"
		die "the health check of the first release failed"
	fi
	say "the health check failed: switching back to ${prev}"
	switch_back "${prev}" "${old_previous}"
	restore_config "${dir}/before"
	restore_on_failure=
	restart_gateway
	rm -rf "${rel}"
	if healthy "${prev}"; then die "the health check failed; rolled back to ${prev} and removed ${rel}"; fi
	die "the health check failed, and failed again after rolling back to ${prev}"
}

rollback() { # rollback EXPECTED: from EXPECTED, which /opt/ct must still be, to the previous release
	local expected=$1 current previous
	current_is "${expected}"
	current=${expected}
	previous=$(cat "${PREVIOUS}" 2>/dev/null || true)
	[[ -n "${previous}" && -x "${previous}/ct-gateway" ]] || die "there is no previous release to roll back to"
	[[ "${previous}" != "${current}" ]] || die "the previous release is the current one, ${current}; nothing to roll back to"
	if compgen -G "${CADDY_ETC}/edge-proxy*.conf" >/dev/null && ! grep -Fq edge-proxy "${previous}/config/Caddyfile" 2>/dev/null; then
		die "${previous} knows no proxy in front of Caddy, and ${CADDY_ETC} has one: point DNS straight at this host first (docs/operations.md, \"Going back to the direct address\")"
	fi
	backup rollback
	rollback_switch "${previous}" "${current}"
	restore_config "${previous}/config"
	restart_gateway
	healthy "${previous}" || die "the previous release ${previous} is not healthy either"
	(replace_timed ct-backup "${previous}/config") ||
		say "WARNING: the nightly copy to S3 was not put back (the reason is above); see remote.sh status"
	(replace_timed ct-alert "${previous}/config") ||
		say "WARNING: the steward's mails were not put back (the reason is above); see remote.sh status"
	(install_beacon "${previous}/config") ||
		say "WARNING: the heartbeat to the hub was not put back (the reason is above); see remote.sh status"
	(install_sysctl "${previous}/config") ||
		say "WARNING: the kernel settings were not put back (the reason is above); see remote.sh status"
	if has_mails "${current}/config" && ! has_mails "${previous}/config"; then
		(forget_desk) || say "WARNING: what the desk kept for Undo could not be deleted: it goes with the next deploy"
		say "this release is older than the desk, so the steward gets no mails and has no desk until the next deploy: look at the queue with deploy/admin.sh showcase-queue"
	fi
	say "rolled back to ${previous}; ${current} is now the previous release, so a second rollback returns to it"
}

copy_status() { # the last nightly copy to S3, with a warning for each thing that is wrong
	local env=${CT_ETC}/backup.env key value bucket='' state='' line='' now age timer result
	if [[ ! -f "${env}" ]]; then
		printf 'nightly S3 copy:  not installed\n'
		return 0
	fi
	while IFS='=' read -r key value || [[ -n "${key}" ]]; do
		case ${key} in
		BACKUP_BUCKET) bucket=${value} ;;
		BACKUP_STATE) state=${value} ;;
		*) ;;
		esac
	done <"${env}"
	if [[ -z "${bucket}" ]]; then
		printf 'nightly S3 copy:  no bucket is configured, so there are no copies off this server\n'
		return 0
	fi
	# ct writes the record, so root takes it only in the form ct-backup.sh gives it.
	if [[ -f "${state}/last-success" ]]; then read -r line <"${state}/last-success" || true; fi
	if [[ "${line}" =~ ^([0-9]{1,11})\ ([0-9TZ:-]+)\ ([a-zA-Z0-9/.-]+)\ [0-9]+$ ]]; then
		now=$(date +%s)
		age=$((now - 10#${BASH_REMATCH[1]}))
		printf 'nightly S3 copy:  last copy %s, %d hours ago: %s\n' "${BASH_REMATCH[2]}" "$((age / 3600))" "${BASH_REMATCH[3]}"
		if [[ "${age}" -gt "${COPY_LATE_SECONDS}" ]]; then
			printf '  WARNING: the last copy is more than %d hours old\n' "$((COPY_LATE_SECONDS / 3600))"
		fi
	else
		printf 'nightly S3 copy:  WARNING: no copy has reached S3 yet\n'
	fi
	timer=$(systemctl is-active ct-backup.timer || true)
	if [[ "${timer}" != active ]]; then printf '  WARNING: ct-backup.timer is %s\n' "${timer:-unknown}"; fi
	result=$(systemctl is-failed ct-backup.service || true)
	if [[ "${result}" = failed ]]; then
		printf '  WARNING: the last run failed; read it with: sudo journalctl -u ct-backup.service -n 20\n'
	fi
}

alert_status() { # when the last mail to the steward went, and how many wait
	local env=${CT_ETC}/alert.env key value topic='' smtp='' last='none sent yet' waiting refused timer result
	if [[ ! -f "${env}" ]]; then
		printf "steward's mails:  none on this server\n"
		return 0
	fi
	while IFS='=' read -r key value || [[ -n "${key}" ]]; do
		case ${key} in
		ALERT_TOPIC) topic=${value} ;;
		ALERT_SMTP_URL) smtp=${value} ;;
		*) ;;
		esac
	done <"${env}"
	waiting=$(find "${ALERT_STATE}/out" -maxdepth 1 -type f -name '*.mail' 2>/dev/null | wc -l)
	refused=$(find "${ALERT_STATE}/refused" -maxdepth 1 -type f -name '*.mail' 2>/dev/null | wc -l)
	if [[ -z "${topic}" && -z "${smtp}" ]]; then
		printf "steward's mails:  no topic is configured, %d waiting\n" "${waiting}"
		return 0
	fi
	if [[ -f "${ALERT_STATE}/last-sent" ]]; then last="last sent $(date -u -r "${ALERT_STATE}/last-sent" +%FT%TZ)"; fi
	printf "steward's mails:  %s, %d waiting\n" "${last}" "${waiting}"
	if [[ "${refused}" -gt 0 ]]; then
		if [[ -n "${topic}" ]]; then
			printf '  WARNING: AWS refused %d of them; they are in %s, and the reason is in: sudo journalctl -u ct-alert.service -n 20\n' "${refused}" "${ALERT_STATE}/refused"
		else
			printf '  WARNING: mail delivery refused %d of them; they are in %s, and the reason is in: sudo journalctl -u ct-alert.service -n 20\n' "${refused}" "${ALERT_STATE}/refused"
		fi
	fi
	timer=$(systemctl is-active ct-alert.timer || true)
	if [[ "${timer}" != active ]]; then printf '  WARNING: ct-alert.timer is %s\n' "${timer:-unknown}"; fi
	result=$(systemctl is-failed ct-alert.service || true)
	if [[ "${result}" = failed ]]; then
		printf '  WARNING: the last run failed; read it with: sudo journalctl -u ct-alert.service -n 20\n'
	fi
}

beacon_status() { # whether this gateway's heartbeat to the hub runs
	local state
	if [[ ! -f "${UNITS}/ct-beacon.service" ]]; then
		printf 'heartbeat to hub: none on this server\n'
	elif ! beacon_enrolled; then
		printf 'heartbeat to hub: not enrolled\n'
	else
		state=$(systemctl is-active ct-beacon.service || true)
		printf 'heartbeat to hub: %s\n' "${state:-unknown}"
		if [[ "${state}" != active ]]; then printf '  WARNING: ct-beacon.service is %s\n' "${state:-unknown}"; fi
	fi
}

status() {
	local current previous gateway caddy gateway_state caddy_state holder j verdict first
	local -a jobs
	current=$(readlink "${CURRENT}" || true)
	previous=$(cat "${PREVIOUS}" 2>/dev/null || true)
	gateway=$("${CURRENT}/ct-gateway" version 2>/dev/null || true)
	caddy=$(/usr/local/bin/caddy version 2>/dev/null || true)
	printf 'current release:  %s\nprevious release: %s\ngateway:          %s\ncaddy:            %s\n' \
		"${current:-none}" "${previous:-none}" "${gateway:-none}" "${caddy%% *}"
	gateway_state=$(systemctl is-active ct-gateway.service || true)
	caddy_state=$(systemctl is-active caddy.service || true)
	printf 'services:         ct-gateway %s, caddy %s\n' "${gateway_state}" "${caddy_state}"
	(copy_status) || printf 'nightly S3 copy:  WARNING: could not read its state\n'
	(alert_status) || printf "steward's mails:  WARNING: could not read their state\n"
	beacon_status
	if lock_is_free; then
		printf 'deploy lock:      free\n'
	else
		holder=$(cat "${OWNER}" 2>/dev/null || true)
		printf 'deploy lock:      held by %s\n' "${holder:-unknown}"
	fi
	printf 'recent jobs:\n'
	shopt -s nullglob
	jobs=("${JOBS}"/2*)
	shopt -u nullglob
	first=$((${#jobs[@]} > 5 ? ${#jobs[@]} - 5 : 0))
	for j in "${jobs[@]:first}"; do
		if [[ -f "${j}/exit" ]]; then
			verdict=$(cat "${j}/exit")
			if [[ "${verdict}" = 0 ]]; then verdict=success; else verdict="failed (exit ${verdict})"; fi
		elif systemctl is-active --quiet "ct-deploy-${j##*/}.service"; then
			verdict=running
		else
			verdict="ended without a verdict"
		fi
		printf '  %s: %s (log %s/log)\n' "${j##*/}" "${verdict}" "${j}"
	done
	printf 'releases:\n'
	find "${RELEASES}" -mindepth 1 -maxdepth 1 -type d -name '2*' | sort | sed 's/^/  /'
	printf 'backups:\n'
	find "${BACKUPS}" -mindepth 1 -maxdepth 1 -type f -name 'ct-*.db' | sort | sed 's/^/  /'
	printf 'listening:\n'
	ss -Htlnp | sed 's/^/  /'
}

main() {
	local uid cmd
	umask 022
	cd /
	uid=$(id -u)
	[[ "${uid}" = 0 ]] || die "run as root (sudo)"
	cmd=${1:-}
	case ${cmd} in
	start)
		[[ $# -eq 3 ]] || die "usage: remote.sh start DIR REV"
		start "$2" "$3"
		;;
	start-rollback)
		[[ $# -eq 2 ]] || die "usage: remote.sh start-rollback EXPECTED"
		start_rollback "$2"
		;;
	follow)
		[[ $# -eq 2 ]] || die "usage: remote.sh follow ID"
		follow "$2"
		;;
	job)
		[[ $# -ge 3 ]] || die "usage: remote.sh job ID KIND [ARG]"
		shift
		job "$@"
		;;
	status)
		[[ $# -eq 1 ]] || die "usage: remote.sh status"
		status
		;;
	*) die "usage: remote.sh start DIR REV | start-rollback EXPECTED | follow ID | status" ;;
	esac
}

# Run when executed; scripts/test/test_remote_switch.sh sources this file for its functions.
if [[ "${BASH_SOURCE[0]}" = "$0" ]]; then main "$@"; fi
