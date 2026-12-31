#!/bin/bash
# shellcheck disable=SC2310 # functions used in conditions return their status explicitly
# Tests the order of the two renames in each of deploy/remote.sh's switches: the /opt/ct link and the
# PREVIOUS file. A job killed between them leaves the first one done. The forward switch records
# PREVIOUS first; the switch back after a failed release and the rollback switch /opt/ct first.
#
# The test sources remote.sh for its functions, points them at a temporary layout, and runs each
# switch with mv replaced by a rename that SIGKILLs the shell before its Nth call. For every kill
# point it checks the state left behind: /opt/ct names the release that was healthy or the
# rollback's target, and PREVIOUS never names a release two back while the new one is current.
# It also checks that start-rollback and rollback refuse when /opt/ct is not the release they expect,
# and that the units and Caddyfile go back with the release: after a failed health check, after a
# deploy that fails before its switch, and after a rollback, in whole deploy and rollback jobs run
# on a scratch host. The same jobs check that a release's dl/ holds the agent and ct-exec downloads
# and that an upload whose SHA256SUMS lacks the ct-exec files is refused before the switch.
# Last, the nightly copy to S3 (ADR 0061): a deploy installs it once its release is healthy, and
# with a part of it missing or broken the deploy still succeeds, a failed one still switches back,
# and a rollback still rolls back; and what status says about the last copy.
# And the heartbeat to the hub (ADR 0062): a deploy that carries ct-beacon.service installs it, starts
# it only when the gateway is enrolled, and restarts it, as a rollback does, so it runs the live
# binary; without the unit, as on the hub, a deploy leaves it alone.
#
# Usage: scripts/test/test_remote_switch.sh
# bash 3.2 (macOS) or later; python3 does the renames, as rename(2) over a symlink.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-switch-test.XXXXXX")
trap 'rm -rf "${work}"' EXIT

# shellcheck source=deploy/remote.sh
source "${root}/deploy/remote.sh" # functions only: remote.sh runs main when executed
RELEASES=${work}/opt/ct-releases
CURRENT=${work}/opt/ct
PREVIOUS=${RELEASES}/PREVIOUS
O=${RELEASES}/20261201T000000Z-0000001 # two back
P=${RELEASES}/20261202T000000Z-0000002 # previous, healthy
R=${RELEASES}/20261203T000000Z-0000003 # the new release
mkdir -p "${O}" "${P}" "${R}"
for d in "${O}" "${P}" "${R}"; do printf '#!/bin/sh\n' >"${d}/ct-gateway" && chmod 755 "${d}/ct-gateway"; done

# The host's parts a switch does not exercise.
backup() { :; }
restart_gateway() { :; }
healthy() { return 0; }
say() { :; }

passed=0
failed=0
pass() {
	printf 'ok    %s\n' "$1"
	passed=$((passed + 1))
}
fail() {
	printf 'FAIL  %s\n' "$1"
	failed=$((failed + 1))
}

layout() { # layout CURRENT PREVIOUS: /opt/ct links to CURRENT, PREVIOUS holds PREVIOUS
	ln -sfn "$1" "${CURRENT}"
	printf '%s\n' "$2" >"${PREVIOUS}"
}
state() { # prints "current=<name> previous=<name>" with names O, P, R
	local c p
	c=$(readlink "${CURRENT}")
	p=$(cat "${PREVIOUS}" 2>/dev/null || echo none)
	c=${c/#${O}/O}
	c=${c/#${P}/P}
	c=${c/#${R}/R}
	p=${p/#${O}/O}
	p=${p/#${P}/P}
	p=${p/#${R}/R}
	printf 'current=%s previous=%s' "${c}" "${p}"
}

# killed_at N COMMAND...: run COMMAND in a subshell whose mv SIGKILLs it before mv call N (0: never).
# Prints the state left behind.
killed_at() {
	local n=$1
	shift
	(
		calls=0
		# shellcheck disable=SC2329 # remote.sh's switches call it
		mv() { # the renames remote.sh's switches make, killed before call number n
			local src dst
			calls=$((calls + 1))
			if [[ "${calls}" -eq "${n}" ]]; then sh -c 'kill -KILL "${PPID}"'; fi
			while [[ $# -gt 2 ]]; do shift; done
			src=$1
			dst=$2
			python3 -I -c 'import os, sys; os.replace(sys.argv[1], sys.argv[2])' "${src}" "${dst}"
		}
		"$@" >/dev/null 2>&1
	) || true
	state
}

check() { # check NAME WANT GOT
	if [[ "$3" = "$2" ]]; then pass "$1: $3"; else fail "$1: $3, want $2"; fi
}

# The forward switch, from P (PREVIOUS O) to R: PREVIOUS first, then /opt/ct.
for kill_at in 1 2 0; do
	layout "${P}" "${O}"
	got=$(killed_at "${kill_at}" forward_switch "${R}" "${P}")
	case ${kill_at} in
	1) want="current=P previous=O" ;;
	2) want="current=P previous=P" ;;
	*) want="current=R previous=P" ;;
	esac
	check "forward switch, killed before rename ${kill_at/#0/(none)}" "${want}" "${got}"
done

# The switch back after a failed release, from R (PREVIOUS P) to P with PREVIOUS O restored:
# /opt/ct first, then PREVIOUS. Killed between, /opt/ct is on the healthy P; with R current,
# PREVIOUS still names P, so a rollback from R lands on P and never on O.
for kill_at in 1 2 0; do
	layout "${R}" "${P}"
	got=$(killed_at "${kill_at}" switch_back "${P}" "${O}")
	case ${kill_at} in
	1) want="current=R previous=P" ;;
	2) want="current=P previous=P" ;;
	*) want="current=P previous=O" ;;
	esac
	check "switch back, killed before rename ${kill_at/#0/(none)}" "${want}" "${got}"
done

# A rollback from R (PREVIOUS P), expecting R: /opt/ct first, then PREVIOUS. Killed between, the
# rollback has happened; PREVIOUS never equals R while R is current, so the target is never lost.
for kill_at in 1 2 0; do
	layout "${R}" "${P}"
	got=$(killed_at "${kill_at}" rollback "${R}")
	case ${kill_at} in
	1) want="current=R previous=P" ;;
	2) want="current=P previous=P" ;;
	*) want="current=P previous=R" ;;
	esac
	check "rollback, killed before rename ${kill_at/#0/(none)}" "${want}" "${got}"
done

# rollback and start-rollback refuse when /opt/ct is not the release they expect. Each runs in its
# own bash through run.sh, which sources remote.sh, points it at the layout and stubs the host parts.
cat >"${work}/run.sh" <<'SH'
#!/bin/bash
set -euo pipefail
source "$1"
RELEASES=$2
CURRENT=$3
PREVIOUS=$4
shift 4
backup() { :; }
refuse_if_locked() { :; }
launch() { rm -rf "$2"; echo "launch $3 $4"; }
"$@"
SH
on_layout() { bash "${work}/run.sh" "${root}/deploy/remote.sh" "${RELEASES}" "${CURRENT}" "${PREVIOUS}" "$@"; }
refused() { # refused MESSAGE COMMAND...: COMMAND exits non-zero, saying MESSAGE, and renames nothing
	local message=$1 out before after
	shift
	before=$(state)
	if out=$(on_layout "$@" 2>&1); then return 1; fi
	after=$(state)
	[[ "${before}" = "${after}" ]] || return 1
	grep -Fq -- "${message}" <<<"${out}"
}
expect_refused() {
	local name=$1
	shift
	if refused "$@"; then pass "${name}"; else fail "${name}"; fi
}
layout "${R}" "${P}"
expect_refused "rollback refuses when /opt/ct is another release than expected" \
	"where the rollback expected" rollback "${P}"
expect_refused "start-rollback refuses when /opt/ct is another release than expected" \
	"where the rollback expected" start_rollback "${P}"
expect_refused "start-rollback refuses a path outside the releases folder" \
	"is not a release in" start_rollback /etc
started=$(on_layout start_rollback "${R}" 2>&1 || true)
check "start-rollback with the current release starts a rollback job expecting it" "launch rollback ${R}" "${started}"
layout "${R}" "${R}"
expect_refused "rollback refuses when PREVIOUS is the current release" \
	"nothing to roll back to" rollback "${R}"

# The units and the Caddyfile go back with the release. A deploy job installs the uploaded
# ct-gateway.service, caddy.service and Caddyfile before the health check; a failed health check
# (the switch back), a deploy that fails before it switches, and a later rollback each leave the
# old release running under the units and Caddyfile it ran under, so a flag only the new binary
# knows never reaches the old one. Each job runs in its own bash through job.sh, which sources
# remote.sh, points every host path at a scratch host and stubs the parts that need root, systemd,
# Caddy or SQLite.
cat >"${work}/job.sh" <<'SH'
#!/bin/bash
# job.sh REMOTE HOST BAD COMMAND...: COMMAND with remote.sh's functions on the scratch HOST; the
# release of revision BAD fails its health check.
set -euo pipefail
source "$1"
host=$2
bad=$3
shift 3
RELEASES=${host}/opt/ct-releases
CURRENT=${host}/opt/ct
PREVIOUS=${RELEASES}/PREVIOUS
JOBS=${host}/jobs
UNITS=${host}/etc/systemd/system
CADDY_ETC=${host}/etc/caddy
CADDY_HOME=${host}/var/lib/caddy
LIBDIR=${host}/usr/local/lib/ct
CT_ETC=${host}/etc/ct
STATE=${host}/var/lib/ct
DB=${STATE}/ct.db
BACKUPS=${STATE}/backups
BEACON_STATE=${host}/var/lib/ct-beacon
ALERT_STATE=${host}/var/lib/ct-alert
SYSCTL_D=${host}/etc/sysctl.d
uname() { echo "${HOST_ARCH:-aarch64}"; }
sqlite3() { :; }
sysctl() {
	printf 'sysctl %s\n' "$*" >>"${host}/calls"
	[[ -z "${FAIL_SYSCTL:-}" ]]
}
runuser() { printf 'runuser %s\n' "$*" >>"${host}/calls"; }
ensure_user() { :; }
install_caddy() { caddy_changed=0; }
take_lock() { :; }
backup() { :; }
as_caddy() { :; }
flock() { :; }
ss() { :; }
systemd-analyze() { # refuses a unit that holds the word broken, as it does a bad one
	shift
	if grep -l broken "$@"; then return 1; fi
}
sha256sum() { :; }
systemctl() { # FAIL_SYSTEMCTL names the unit whose calls fail
	printf 'systemctl %s\n' "$*" >>"${host}/calls"
	case $* in
	"is-active ct-backup.timer") echo "${TIMER:-active}" ;;
	"is-failed ct-backup.service") echo "${COPY:-inactive}" ;;
	"is-active ct-beacon.service") echo "${BEACON:-active}" ;;
	"is-active ct-alert.timer") echo "${ALERT_TIMER:-active}" ;;
	*) ;;
	esac
	[[ -z "${FAIL_SYSTEMCTL:-}" || "$*" != *"${FAIL_SYSTEMCTL}"* ]]
}
restart_gateway() { printf 'restart ct-gateway\n' >>"${host}/calls"; }
healthy() { [[ -z "${bad}" || "$1" != *-"${bad}" ]]; }
install() { # install without the owner flags, which need root
	local a=()
	while [[ $# -gt 0 ]]; do
		case $1 in
		-o | -g) shift 2 ;;
		*)
			a+=("$1")
			shift
			;;
		esac
	done
	command install "${a[@]}"
}
mv() { # the rename mv -T makes; macOS mv has no -T
	while [[ $# -gt 2 ]]; do shift; done
	python3 -I -c 'import os, sys; os.replace(sys.argv[1], sys.argv[2])' "$1" "$2"
}
"$@"
SH

# new_host DIR: a host where the release P is live under the old units and Caddyfile, and O is the
# release before it.
new_host() {
	local h=$1 d
	mkdir -p "${h}/opt/ct-releases" "${h}/etc/systemd/system" "${h}/etc/caddy" "${h}/jobs"
	for d in 20261201T000000Z-0000001 20261202T000000Z-0000002; do
		mkdir -p "${h}/opt/ct-releases/${d}"
		printf '#!/bin/sh\n' >"${h}/opt/ct-releases/${d}/ct-gateway"
		chmod 755 "${h}/opt/ct-releases/${d}/ct-gateway"
	done
	ln -s "${h}/opt/ct-releases/20261202T000000Z-0000002" "${h}/opt/ct"
	printf '%s\n' "${h}/opt/ct-releases/20261201T000000Z-0000001" >"${h}/opt/ct-releases/PREVIOUS"
	printf 'ExecStart=/opt/ct/ct-gateway\n' >"${h}/etc/systemd/system/ct-gateway.service"
	printf 'caddy unit, old\n' >"${h}/etc/systemd/system/caddy.service"
	printf 'old site\n' >"${h}/etc/caddy/Caddyfile"
}
# upload HOST ID REV [BUILT]: the deploy job folder ID as deploy.sh uploads it for REV, with a unit
# whose ExecStart passes a flag the old binary lacks, a new caddy.service and a new Caddyfile.
# BUILT is the revision BUILDINFO names (REV unless given).
upload() {
	local j=$1/jobs/$2 rev=$3 built=${4:-$3} f
	mkdir -p "${j}"
	cp "${root}/deploy/remote.sh" "${j}/remote.sh"
	printf 'ExecStart=/opt/ct/ct-gateway --new-flag\n' >"${j}/ct-gateway.service"
	printf 'caddy unit, new\n' >"${j}/caddy.service"
	printf 'new site\n' >"${j}/Caddyfile"
	printf '#!/bin/bash\necho copy %s\n' "${rev}" >"${j}/ct-backup.sh"
	printf 'copy unit %s\n' "${rev}" >"${j}/ct-backup.service"
	printf 'copy timer %s\n' "${rev}" >"${j}/ct-backup.timer"
	printf 'BACKUP_BUCKET=bucket-%s\nBACKUP_STATE=%s\n' "${rev}" "$1/var/lib/ct-backup" >"${j}/backup.env"
	for arch in arm64 amd64; do
		printf '#!/bin/sh\n# arch %s\necho "ct-gateway 0.1.0 (%s)"\n' "${arch}" "${rev}" >"${j}/ct-gateway-linux-${arch}"
		chmod 755 "${j}/ct-gateway-linux-${arch}"
	done
	: >"${j}/SHA256SUMS"
	for f in ct-gateway-linux-arm64 ct-gateway-linux-amd64 ct-agent-darwin-arm64 ct-agent-darwin-amd64 ct-agent-linux-arm64 \
		ct-agent-linux-amd64 ct-agent-windows-amd64.exe ct-agent-windows-arm64.exe ct-exec-darwin-arm64 ct-exec-darwin-amd64 ct-exec-linux-arm64 ct-exec-linux-amd64 \
		install.sh LICENSE THIRD_PARTY_NOTICES; do
		if [[ -n "${NO_EXEC:-}" && "${f}" = ct-exec-* ]]; then continue; fi
		if [[ ! -e "${j}/${f}" ]]; then printf '%s\n' "${f}" >"${j}/${f}"; fi
		printf '0  %s\n' "${f}" >>"${j}/SHA256SUMS"
	done
	printf 'revision %s\ngo version go1.27.5 linux/arm64\n' "${built}" >"${j}/BUILDINFO"
}
on_host() { # on_host HOST BAD COMMAND...: COMMAND through job.sh; its output goes to HOST/out
	local h=$1
	shift
	bash "${work}/job.sh" "${root}/deploy/remote.sh" "${h}" "$@" >"${h}/out" 2>&1
}
config() { # config HOST: the installed unit, caddy unit and Caddyfile, on one line
	local unit caddy_unit caddyfile
	unit=$(cat "$1/etc/systemd/system/ct-gateway.service")
	caddy_unit=$(cat "$1/etc/systemd/system/caddy.service")
	caddyfile=$(cat "$1/etc/caddy/Caddyfile")
	printf '%s | %s | %s' "${unit}" "${caddy_unit}" "${caddyfile}"
}
old_config='ExecStart=/opt/ct/ct-gateway | caddy unit, old | old site'
new_config='ExecStart=/opt/ct/ct-gateway --new-flag | caddy unit, new | new site'
expect_config() { # expect_config NAME HOST WANT_CONFIG WANT_CURRENT
	local got current
	got=$(config "$2")
	current=$(readlink "$2/opt/ct")
	if [[ "${got}" = "$3" && "${current##*/}" = "$4" ]]; then
		pass "$1"
	else
		fail "$1: units and Caddyfile '${got}', current ${current##*/}; want '$3', current $4"
		sed 's/^/      /' "$2/out"
	fi
}

h=${work}/host-health
new_host "${h}"
upload "${h}" 20261211T000001Z-aaaaaaa aaaaaaa
on_host "${h}" aaaaaaa job 20261211T000001Z-aaaaaaa deploy aaaaaaa || true
expect_config "a failed health check switches back and restores the units and Caddyfile" \
	"${h}" "${old_config}" 20261202T000000Z-0000002
# Between the restart of the new release and the restart of the old one: systemd reloads the old
# unit, and Caddy restarts on its old unit.
between=$(awk '/^restart ct-gateway$/ { n++; next } n == 1' "${h}/calls" | tr '\n' ';')
verdict=$(cat "${h}/jobs/20261211T000001Z-aaaaaaa/exit")
if [[ "${between}" = "systemctl daemon-reload;systemctl restart caddy.service;" && "${verdict}" != 0 ]]; then
	pass "the switch back reloads systemd and restarts Caddy before the old release starts, and the job fails"
else
	fail "the switch back reloads systemd and restarts Caddy before the old release starts, and the job fails: '${between}', exit ${verdict}"
fi

h=${work}/host-early
new_host "${h}"
upload "${h}" 20261211T000002Z-bbbbbbb bbbbbbb ccccccc
on_host "${h}" "" job 20261211T000002Z-bbbbbbb deploy bbbbbbb || true
expect_config "a deploy that fails before its switch restores the units and Caddyfile" \
	"${h}" "${old_config}" 20261202T000000Z-0000002

h=${work}/host-noexec
new_host "${h}"
NO_EXEC=1 upload "${h}" 20261211T000006Z-eeeeeee eeeeeee
on_host "${h}" "" job 20261211T000006Z-eeeeeee deploy eeeeeee || true
expect_config "an upload whose SHA256SUMS lacks a ct-exec file is refused before the switch" \
	"${h}" "${old_config}" 20261202T000000Z-0000002

h=${work}/host-rollback
new_host "${h}"
upload "${h}" 20261211T000003Z-ddddddd ddddddd
on_host "${h}" "" job 20261211T000003Z-ddddddd deploy ddddddd || true
live=$(readlink "${h}/opt/ct")
expect_config "a healthy deploy keeps its new units and Caddyfile" "${h}" "${new_config}" "${live##*/}"
dl_files=$(find "${live}/dl" -type f -exec basename {} \; 2>/dev/null | LC_ALL=C sort | tr '\n' ' ')
want_dl="LICENSE SHA256SUMS THIRD_PARTY_NOTICES ct-agent-darwin-amd64 ct-agent-darwin-arm64 ct-agent-linux-amd64 ct-agent-linux-arm64 ct-agent-windows-amd64.exe ct-agent-windows-arm64.exe ct-exec-darwin-amd64 ct-exec-darwin-arm64 ct-exec-linux-amd64 ct-exec-linux-arm64 install.sh "
if [[ "${dl_files}" = "${want_dl}" ]]; then
	pass "a healthy deploy puts the agent and ct-exec downloads into the release's dl/"
else
	fail "a healthy deploy puts the agent and ct-exec downloads into the release's dl/: got '${dl_files}', want '${want_dl}'"
fi
mkdir -p "${h}/jobs/20261211T000004Z-rollback" "${h}/jobs/20261211T000005Z-rollback" # launch makes these
on_host "${h}" "" job 20261211T000004Z-rollback rollback "${live}" || true
expect_config "a rollback restores the units and Caddyfile of the release it returns to" \
	"${h}" "${old_config}" 20261202T000000Z-0000002
on_host "${h}" "" job 20261211T000005Z-rollback rollback "${h}/opt/ct-releases/20261202T000000Z-0000002" || true
expect_config "a second rollback brings back the new release's units and Caddyfile" \
	"${h}" "${new_config}" "${live##*/}"

# The nightly copy to S3. copy_parts prints the revision each installed part names, or a dash.
copy_parts() { # copy_parts HOST
	local f out='' rev
	for f in usr/local/lib/ct/ct-backup.sh etc/systemd/system/ct-backup.service etc/systemd/system/ct-backup.timer etc/ct/backup.env; do
		rev=-
		if [[ -f "$1/${f}" ]]; then rev=$(grep -o -E '[a-f]{7}' "$1/${f}" | head -n 1 || true); fi
		out="${out}${rev:-other} "
	done
	printf '%s' "${out% }"
}
expect_copy() { # expect_copy NAME HOST WANT_PARTS WANT_CURRENT_REV
	local got current
	got=$(copy_parts "$2")
	current=$(readlink "$2/opt/ct")
	if [[ "${got}" = "$3" && "${current##*-}" = "$4" ]]; then
		pass "$1"
	else
		fail "$1: parts '${got}', current ${current##*-}; want '$3', current $4"
		sed 's/^/      /' "$2/out"
	fi
}
verdict() { cat "$1/jobs/$2/exit"; }

h=${work}/host-copy
new_host "${h}"
upload "${h}" 20261224T000001Z-aaaaaaa aaaaaaa
on_host "${h}" "" job 20261224T000001Z-aaaaaaa deploy aaaaaaa || true
expect_copy "a healthy deploy installs the nightly copy" "${h}" "aaaaaaa aaaaaaa aaaaaaa aaaaaaa" aaaaaaa
if grep -Fxq "systemctl enable --quiet ct-backup.timer" "${h}/calls" && grep -Fxq "systemctl restart ct-backup.timer" "${h}/calls"; then
	pass "a healthy deploy starts the nightly timer"
else
	fail "a healthy deploy starts the nightly timer"
fi
if [[ -x "${h}/usr/local/lib/ct/ct-backup.sh" ]]; then pass "the installed ct-backup.sh can run"; else fail "the installed ct-backup.sh can run"; fi

upload "${h}" 20261224T000002Z-bbbbbbb bbbbbbb
on_host "${h}" bbbbbbb job 20261224T000002Z-bbbbbbb deploy bbbbbbb || true
expect_copy "a deploy that switches back leaves the nightly copy as it was" "${h}" "aaaaaaa aaaaaaa aaaaaaa aaaaaaa" aaaaaaa

n=3
for part in ct-backup.sh ct-backup.service ct-backup.timer backup.env; do
	id=20261224T00000${n}Z-ccccccc
	upload "${h}" "${id}" ccccccc
	rm "${h}/jobs/${id}/${part}"
	on_host "${h}" "" job "${id}" deploy ccccccc || true
	expect_copy "a deploy without ${part} goes live and keeps the earlier copy job" "${h}" "aaaaaaa aaaaaaa aaaaaaa aaaaaaa" ccccccc
	got=$(verdict "${h}" "${id}")
	check "a deploy without ${part} succeeds" 0 "${got}"
	if grep -Fq "WARNING: the nightly copy to S3" "${h}/out"; then pass "a deploy without ${part} warns"; else fail "a deploy without ${part} warns"; fi
	n=$((n + 1))
done

for broken in script unit timer systemctl; do
	id=20261224T00000${n}Z-ddddddd
	upload "${h}" "${id}" ddddddd
	refuse=
	case ${broken} in
	script) printf 'if then\n' >"${h}/jobs/${id}/ct-backup.sh" ;;
	unit) printf 'broken\n' >"${h}/jobs/${id}/ct-backup.service" ;;
	timer) printf 'broken\n' >"${h}/jobs/${id}/ct-backup.timer" ;;
	*) refuse=ct-backup.timer ;;
	esac
	FAIL_SYSTEMCTL=${refuse} on_host "${h}" "" job "${id}" deploy ddddddd || true
	expect_copy "a deploy with a broken ${broken} goes live and puts the earlier copy job back" "${h}" "aaaaaaa aaaaaaa aaaaaaa aaaaaaa" ddddddd
	got=$(verdict "${h}" "${id}")
	check "a deploy with a broken ${broken} succeeds" 0 "${got}"
	n=$((n + 1))
done

# A rollback brings back the copy job of the release it returns to and keeps the host's settings:
# the bucket belongs to the host, and an older release may name none.
upload "${h}" 20261224T000101Z-eeeeeee eeeeeee
on_host "${h}" "" job 20261224T000101Z-eeeeeee deploy eeeeeee || true
upload "${h}" 20261224T000102Z-fffffff fffffff
on_host "${h}" "" job 20261224T000102Z-fffffff deploy fffffff || true
live=$(readlink "${h}/opt/ct")
mkdir -p "${h}/jobs/20261224T000103Z-rollback" "${h}/jobs/20261224T000104Z-rollback"
on_host "${h}" "" job 20261224T000103Z-rollback rollback "${live}" || true
expect_copy "a rollback brings back the release's copy job and keeps the bucket" "${h}" "eeeeeee eeeeeee eeeeeee fffffff" eeeeeee
back=$(readlink "${h}/opt/ct")
FAIL_SYSTEMCTL=ct-backup.timer on_host "${h}" "" job 20261224T000104Z-rollback rollback "${back}" || true
got=$(verdict "${h}" 20261224T000104Z-rollback)
current=$(readlink "${h}/opt/ct")
check "a rollback succeeds when the nightly copy cannot be put back" "0 ${live}" "${got} ${current}"
printf 'broken\n' >"${back}/config/ct-backup.service"
mkdir -p "${h}/jobs/20261224T000105Z-rollback"
on_host "${h}" "" job 20261224T000105Z-rollback rollback "${live}" || true
expect_copy "a rollback to a release with a broken copy job keeps the one installed" "${h}" "eeeeeee eeeeeee eeeeeee fffffff" eeeeeee

# The steward's mails (ADR 0090), which the hub alone sends.
with_alert() { # with_alert HOST ID REV: upload, and the parts of the mails as a deploy to the hub adds them
	upload "$@"
	printf '#!/bin/bash\necho mail %s\n' "$3" >"$1/jobs/$2/ct-alert.sh"
	printf 'mail unit %s\n' "$3" >"$1/jobs/$2/ct-alert.service"
	printf 'mail timer %s\n' "$3" >"$1/jobs/$2/ct-alert.timer"
	printf 'ALERT_TOPIC=topic-%s\n' "$3" >"$1/jobs/$2/alert.env"
}
alert_parts() { # alert_parts HOST: the revision that each installed part names, or a dash
	local f out='' rev
	for f in usr/local/lib/ct/ct-alert.sh etc/systemd/system/ct-alert.service etc/systemd/system/ct-alert.timer etc/ct/alert.env; do
		rev=-
		if [[ -f "$1/${f}" ]]; then rev=$(grep -o -E '[a-f]{7}' "$1/${f}" | head -n 1 || true); fi
		out="${out}${rev:-other} "
	done
	printf '%s' "${out% }"
}
h=${work}/host-alert
new_host "${h}"
upload "${h}" 20261228T000001Z-aaaaaaa aaaaaaa
on_host "${h}" "" job 20261228T000001Z-aaaaaaa deploy aaaaaaa || true
got=$(alert_parts "${h}")
check "a deploy without the mails, as on another gateway, installs none of them" "- - - -" "${got}"
if [[ -e "${h}/var/lib/ct-alert" ]]; then fail "it makes no folder for them"; else pass "it makes no folder for them"; fi
if grep -Fq "WARNING: the steward's mails" "${h}/out"; then fail "it does not warn of them"; else pass "it does not warn of them"; fi

with_alert "${h}" 20261228T000002Z-bbbbbbb bbbbbbb
: >"${h}/calls"
on_host "${h}" "" job 20261228T000002Z-bbbbbbb deploy bbbbbbb || true
got=$(alert_parts "${h}")
check "a healthy deploy installs the mails" "bbbbbbb bbbbbbb bbbbbbb bbbbbbb" "${got}"
if [[ -d "${h}/var/lib/ct-alert/out" && -d "${h}/var/lib/ct-alert/refused" ]]; then pass "the folders are there"; else fail "the folders are there"; fi
if grep -Fxq "systemctl restart ct-alert.timer" "${h}/calls" && grep -Fxq "systemctl enable --quiet ct-alert.timer" "${h}/calls"; then pass "its timer runs"; else fail "its timer runs"; fi

with_alert "${h}" 20261228T000003Z-ccccccc ccccccc
printf 'if then\n' >"${h}/jobs/20261228T000003Z-ccccccc/ct-alert.sh"
on_host "${h}" "" job 20261228T000003Z-ccccccc deploy ccccccc || true
live=$(readlink "${h}/opt/ct")
got=$(alert_parts "${h}")
check "a deploy with a broken part goes live and keeps the earlier mails" "ccccccc bbbbbbb bbbbbbb bbbbbbb bbbbbbb" "${live##*-} ${got}"
if grep -Fq "WARNING: the steward's mails" "${h}/out"; then pass "it warns"; else fail "it warns"; fi
rm "${live}/config/ct-alert.sh"
with_alert "${h}" 20261228T000004Z-ddddddd ddddddd
rm "${h}/jobs/20261228T000004Z-ddddddd/alert.env"
on_host "${h}" "" job 20261228T000004Z-ddddddd deploy ddddddd || true
if grep -Fq "the upload has no alert.env" "${h}/out"; then pass "a deploy that lacks a part names it"; else fail "a deploy that lacks a part names it"; fi

# A rollback to a release without the desk says what stops, and leaves neither pictures nor sessions behind.
: >"${h}/calls"
mkdir -p "${h}/jobs/20261228T000005Z-rollback"
live=$(readlink "${h}/opt/ct")
older=$(cat "${h}/opt/ct-releases/PREVIOUS")
rm -f "${older}"/config/ct-alert.*
on_host "${h}" "" job 20261228T000005Z-rollback rollback "${live}" || true
if grep -Fq "the steward gets no mails and has no desk until the next deploy: look at the queue with deploy/admin.sh showcase-queue" "${h}/out"; then
	pass "a rollback past the desk says what stops"
else
	fail "a rollback past the desk says what stops"
fi
if grep -Fq "DELETE FROM showcase_undo_rows" "${h}/calls" && grep -Fq "DELETE FROM desk_sessions" "${h}/calls"; then
	pass "it deletes what Undo kept and the sessions"
else
	fail "it deletes what Undo kept and the sessions"
fi
: >"${h}/calls"
mkdir -p "${h}/jobs/20261228T000006Z-rollback"
older=$(readlink "${h}/opt/ct")
on_host "${h}" "" job 20261228T000006Z-rollback rollback "${older}" || true
if grep -Fq "DELETE FROM" "${h}/calls"; then fail "a rollback to a release with the desk deletes nothing"; else pass "a rollback to a release with the desk deletes nothing"; fi

alert_says() { # alert_says NAME TEXT [ENV=VALUE...]: status prints TEXT about the mails
	local name=$1 text=$2
	shift 2
	env "$@" bash "${work}/job.sh" "${root}/deploy/remote.sh" "${h}" "" status >"${h}/out" 2>&1 || true
	if grep -Fq -- "${text}" "${h}/out" && grep -Fxq "listening:" "${h}/out"; then pass "${name}"; else
		fail "${name}: want '${text}'"
		sed 's/^/      /' "${h}/out"
	fi
}
printf 'ALERT_TOPIC=\n' >"${h}/etc/ct/alert.env"
alert_says "status says when the mails have no topic" "steward's mails:  no topic is configured"
printf 'ALERT_TOPIC=arn:x\n' >"${h}/etc/ct/alert.env"
alert_says "status says when none went yet" "steward's mails:  none sent yet, 0 waiting"
touch "${h}/var/lib/ct-alert/last-sent"
printf 'a\n\nb' >"${h}/var/lib/ct-alert/out/new.mail"
printf 'a\n\nb' >"${h}/var/lib/ct-alert/refused/old.mail"
alert_says "status gives the last mail and how many wait" ", 1 waiting"
alert_says "status warns of a refused mail" "WARNING: AWS refused 1 of them"
alert_says "status warns when the timer is off" "WARNING: ct-alert.timer is inactive" ALERT_TIMER=inactive
printf 'ALERT_SMTP_URL=smtps://mail.example.org:465\nALERT_CREDENTIALS_FILE=/etc/ct/alert.credentials\n' >"${h}/etc/ct/alert.env"
alert_says "status reports SMTP alerts as configured" ", 1 waiting"
alert_says "status warns of a mail delivery refusal under SMTP" "WARNING: mail delivery refused 1 of them"
rm -r "${h}/etc/ct/alert.env"
alert_says "status says when the mails are not installed" "steward's mails:  none on this server"
h=${work}/host-copy

# What status says about the last copy.
says() { # says NAME TEXT [ENV=VALUE...]: status prints TEXT
	local name=$1 text=$2
	shift 2
	env "$@" bash "${work}/job.sh" "${root}/deploy/remote.sh" "${h}" "" status >"${h}/out" 2>&1 || true
	if grep -Fq -- "${text}" "${h}/out" && grep -Fxq "listening:" "${h}/out"; then pass "${name}"; else
		fail "${name}: want '${text}'"
		sed 's/^/      /' "${h}/out"
	fi
}
mkdir -p "${h}/var/lib/ct-backup"
last=${h}/var/lib/ct-backup/last-success
says "status warns when no copy has succeeded" "WARNING: no copy has reached S3 yet"
now=$(date +%s)
printf '%s 2026-12-24T09:20:00Z db/2026/12/ct-20261224T092000Z.db.gz 1234\n' "$((now - 7300))" >"${last}"
says "status gives the last copy" "last copy 2026-12-24T09:20:00Z, 2 hours ago: db/2026/12/ct-20261224T092000Z.db.gz"
if grep -q WARNING "${h}/out"; then fail "a fresh copy gets no warning"; else pass "a fresh copy gets no warning"; fi
says "status warns when the last run failed" "WARNING: the last run failed" COPY=failed
says "status warns when the timer is off" "WARNING: ct-backup.timer is inactive" TIMER=inactive
printf '%s 2026-12-22T09:20:00Z db/2026/12/ct-20261222T092000Z.db.gz 1234\n' "$((now - 37 * 3600))" >"${last}"
says "status warns past 36 hours" "WARNING: the last copy is more than 36 hours old"
printf '%s 2026 x\n' "x[\$(touch ${h}/ran)]" >"${last}"
says "status refuses a record that is not one" "WARNING: no copy has reached S3 yet"
if [[ -e "${h}/ran" ]]; then fail "status runs nothing from the record"; else pass "status runs nothing from the record"; fi
printf 'BACKUP_BUCKET=\n' >"${h}/etc/ct/backup.env"
says "status says when no bucket is configured" "no bucket is configured"
rm "${h}/etc/ct/backup.env"
says "status says when the nightly copy is not installed" "not installed"

# The heartbeat to the hub.
with_beacon() { # with_beacon HOST ID REV: upload, and the beacon's unit as a target's deploy adds it
	upload "$@"
	printf 'beacon unit %s\n' "$3" >"$1/jobs/$2/ct-beacon.service"
}
beacon() { # beacon HOST: the revision its unit names, and what systemctl was told since the last look
	local unit=$1/etc/systemd/system/ct-beacon.service rev=none told
	if [[ -f "${unit}" ]]; then rev=$(sed 's/^beacon unit //' "${unit}"); fi
	told=$(grep -E '^(systemctl (restart|enable|start) .*ct-beacon|restart ct-gateway)' "$1/calls" | tr '\n' ';' || true)
	: >"$1/calls"
	printf '%s | %s' "${rev}" "${told}"
}
h=${work}/host-beacon
new_host "${h}"
upload "${h}" 20261225T000001Z-aaaaaaa aaaaaaa
on_host "${h}" "" job 20261225T000001Z-aaaaaaa deploy aaaaaaa || true
got=$(beacon "${h}")
check "a deploy without the beacon's unit, as on the hub, touches none" "none | restart ct-gateway;" "${got}"

with_beacon "${h}" 20261225T000002Z-bbbbbbb bbbbbbb
on_host "${h}" "" job 20261225T000002Z-bbbbbbb deploy bbbbbbb || true
got=$(beacon "${h}")
check "a deploy to a gateway that is not enrolled installs the unit and starts nothing" \
	"bbbbbbb | restart ct-gateway;systemctl enable --quiet ct-beacon.service;" "${got}"
if [[ -d "${h}/var/lib/ct-beacon" ]]; then pass "the folder for the beacon's config is there"; else fail "the folder for the beacon's config is there"; fi

printf '{}\n' >"${h}/var/lib/ct-beacon/constellation-beacon.json"
with_beacon "${h}" 20261225T000003Z-ccccccc ccccccc
on_host "${h}" "" job 20261225T000003Z-ccccccc deploy ccccccc || true
got=$(beacon "${h}")
check "a deploy to an enrolled gateway restarts the beacon after the gateway" \
	"ccccccc | restart ct-gateway;systemctl enable --quiet ct-beacon.service;systemctl restart ct-beacon.service;" "${got}"

with_beacon "${h}" 20261225T000004Z-ddddddd ddddddd
on_host "${h}" ddddddd job 20261225T000004Z-ddddddd deploy ddddddd || true
got=$(beacon "${h}")
check "a deploy that switches back leaves the beacon as it was" "ccccccc | restart ct-gateway;restart ct-gateway;" "${got}"

with_beacon "${h}" 20261225T000005Z-eeeeeee eeeeeee
printf 'broken\n' >"${h}/jobs/20261225T000005Z-eeeeeee/ct-beacon.service"
on_host "${h}" "" job 20261225T000005Z-eeeeeee deploy eeeeeee || true
got=$(verdict "${h}" 20261225T000005Z-eeeeeee)
current=$(readlink "${h}/opt/ct")
check "a deploy with a broken beacon unit goes live" "0 eeeeeee" "${got} ${current##*-}"
got=$(beacon "${h}")
check "it puts the earlier unit back and restarts it, so it runs the live binary" \
	"ccccccc | restart ct-gateway;systemctl enable --quiet ct-beacon.service;systemctl restart ct-beacon.service;" "${got}"
if grep -Fq "WARNING: the heartbeat to the hub" "${h}/out"; then pass "it warns"; else fail "it warns"; fi

mkdir -p "${h}/jobs/20261225T000006Z-rollback"
on_host "${h}" "" job 20261225T000006Z-rollback rollback "${current}" || true
got=$(beacon "${h}")
check "a rollback puts back the release's unit and restarts it" \
	"ccccccc | restart ct-gateway;systemctl enable --quiet ct-beacon.service;systemctl restart ct-beacon.service;" "${got}"

# From ccccccc back to a release whose config/ holds no beacon unit.
live=$(readlink "${h}/opt/ct")
rm "${live}/config/ct-beacon.service"
with_beacon "${h}" 20261225T000007Z-fffffff fffffff
on_host "${h}" "" job 20261225T000007Z-fffffff deploy fffffff || true
beacon "${h}" >/dev/null
newest=$(readlink "${h}/opt/ct")
mkdir -p "${h}/jobs/20261225T000008Z-rollback" "${h}/jobs/20261225T000009Z-rollback"
on_host "${h}" "" job 20261225T000008Z-rollback rollback "${newest}" || true
got=$(beacon "${h}")
check "a rollback to a release without the unit keeps the installed one and restarts it" \
	"fffffff | restart ct-gateway;systemctl enable --quiet ct-beacon.service;systemctl restart ct-beacon.service;" "${got}"
FAIL_SYSTEMCTL=ct-beacon.service on_host "${h}" "" job 20261225T000009Z-rollback rollback "${live}" || true
got=$(verdict "${h}" 20261225T000009Z-rollback)
current=$(readlink "${h}/opt/ct")
check "a rollback succeeds when the beacon cannot be restarted" "0 ${newest}" "${got} ${current}"

says "status gives the heartbeat's state" "heartbeat to hub: active"
says "status warns when the heartbeat is down" "WARNING: ct-beacon.service is failed" BEACON=failed
rm "${h}/var/lib/ct-beacon/constellation-beacon.json"
says "status says when the gateway is not enrolled" "heartbeat to hub: not enrolled"
rm "${h}/etc/systemd/system/ct-beacon.service"
says "status says when there is no beacon, as on the hub" "heartbeat to hub: none on this server"

# A first deploy that fails has no release to go back to.
h=${work}/host-first
new_host "${h}"
rm "${h}/opt/ct" "${h}/opt/ct-releases/PREVIOUS"
rm -r "${h}/opt/ct-releases/20261201T000000Z-0000001" "${h}/opt/ct-releases/20261202T000000Z-0000002"
upload "${h}" 20261225T000001Z-aaaaaaa aaaaaaa
on_host "${h}" aaaaaaa job 20261225T000001Z-aaaaaaa deploy aaaaaaa || true
got=$(verdict "${h}" 20261225T000001Z-aaaaaaa)
if [[ "${got}" != 0 ]] && grep -Fq "no earlier release to go back to" "${h}/out" && grep -Fq "then deploy again" "${h}/out"; then
	pass "a failed first deploy says what to do next"
else
	fail "a failed first deploy says what to do next"
	sed 's/^/      /' "${h}/out"
fi
upload "${h}" 20261225T000002Z-bbbbbbb bbbbbbb
on_host "${h}" "" job 20261225T000002Z-bbbbbbb deploy bbbbbbb || true
got=$(verdict "${h}" 20261225T000002Z-bbbbbbb)
check "the next deploy goes live" 0 "${got}"

# x86_64 host gets the linux/amd64 gateway binary; unsupported architectures are refused.
h=${work}/host-amd64
new_host "${h}"
upload "${h}" 20261229T000001Z-aaaaaaa aaaaaaa
HOST_ARCH=x86_64 on_host "${h}" "" job 20261229T000001Z-aaaaaaa deploy aaaaaaa || true
got=$(verdict "${h}" 20261229T000001Z-aaaaaaa)
check "an x86_64 host deploys cleanly" 0 "${got}"
live=$(readlink "${h}/opt/ct")
if grep -Fq "# arch amd64" "${live}/ct-gateway"; then
	pass "an x86_64 host installs ct-gateway-linux-amd64"
else
	fail "an x86_64 host installs ct-gateway-linux-amd64"
fi
upload "${h}" 20261229T000002Z-bbbbbbb bbbbbbb
HOST_ARCH=s390x on_host "${h}" "" job 20261229T000002Z-bbbbbbb deploy bbbbbbb || true
got=$(verdict "${h}" 20261229T000002Z-bbbbbbb)
if [[ "${got}" != 0 ]] && grep -Fq "s390x" "${h}/out"; then
	pass "an unsupported architecture is refused"
else
	fail "an unsupported architecture is refused"
fi

# Kernel sysctl hardening: installed and applied after a healthy deploy, warns without failing the
# release if sysctl fails, and restored from the previous release's config/ on rollback.
h=${work}/host-sysctl
new_host "${h}"
upload "${h}" 20261229T000001Z-aaaaaaa aaaaaaa
printf 'net.ipv4.tcp_syncookies = 1\n# rev aaaaaaa\n' >"${h}/jobs/20261229T000001Z-aaaaaaa/ct-hardening.sysctl"
on_host "${h}" "" job 20261229T000001Z-aaaaaaa deploy aaaaaaa || true
if [[ -f "${h}/etc/sysctl.d/99-ct-hardening.conf" ]] && grep -Fq "rev aaaaaaa" "${h}/etc/sysctl.d/99-ct-hardening.conf" &&
	grep -Fq "sysctl -e -p ${h}/etc/sysctl.d/99-ct-hardening.conf" "${h}/calls"; then
	pass "a healthy deploy installs and applies ct-hardening.sysctl"
else
	fail "a healthy deploy installs and applies ct-hardening.sysctl"
fi

upload "${h}" 20261229T000002Z-bbbbbbb bbbbbbb
printf 'net.ipv4.tcp_syncookies = 1\n# rev bbbbbbb\n' >"${h}/jobs/20261229T000002Z-bbbbbbb/ct-hardening.sysctl"
FAIL_SYSCTL=1 on_host "${h}" "" job 20261229T000002Z-bbbbbbb deploy bbbbbbb || true
got=$(verdict "${h}" 20261229T000002Z-bbbbbbb)
if [[ "${got}" = 0 ]] && grep -Fq "WARNING: the kernel settings" "${h}/out"; then
	pass "a sysctl failure warns and keeps the healthy release live"
else
	fail "a sysctl failure warns and keeps the healthy release live"
fi

live=$(readlink "${h}/opt/ct")
mkdir -p "${h}/jobs/20261229T000003Z-rollback"
on_host "${h}" "" job 20261229T000003Z-rollback rollback "${live}" || true
if grep -Fq "rev aaaaaaa" "${h}/etc/sysctl.d/99-ct-hardening.conf"; then
	pass "a rollback restores the previous release's ct-hardening.sysctl"
else
	fail "a rollback restores the previous release's ct-hardening.sysctl"
fi

# A release from before the kernel settings knows none, so a rollback to it takes the file away and says that what is
# set already stays until the computer restarts.
h=${work}/host-sysctl-first
new_host "${h}"
upload "${h}" 20261229T000004Z-ccccccc ccccccc
on_host "${h}" "" job 20261229T000004Z-ccccccc deploy ccccccc || true
upload "${h}" 20261229T000005Z-ddddddd ddddddd
printf 'net.ipv4.tcp_syncookies = 1\n' >"${h}/jobs/20261229T000005Z-ddddddd/ct-hardening.sysctl"
on_host "${h}" "" job 20261229T000005Z-ddddddd deploy ddddddd || true
live=$(readlink "${h}/opt/ct")

# Such a release knows no proxy in front either, so with one in front the site would be gone.
printf 'http://:8088 {\n}\n' >"${h}/etc/caddy/edge-proxy.conf"
mkdir -p "${h}/jobs/20261229T000007Z-rollback"
on_host "${h}" "" job 20261229T000007Z-rollback rollback "${live}" || true
after=$(readlink "${h}/opt/ct")
if [[ "${after}" = "${live}" ]] && grep -Fq "knows no proxy in front of Caddy" "${h}/out"; then
	pass "a rollback to a release that knows no proxy in front stops while there is one"
else
	fail "a rollback to a release that knows no proxy in front stops while there is one"
fi
rm "${h}/etc/caddy/edge-proxy.conf"

mkdir -p "${h}/jobs/20261229T000006Z-rollback"
on_host "${h}" "" job 20261229T000006Z-rollback rollback "${live}" || true
if [[ ! -e "${h}/etc/sysctl.d/99-ct-hardening.conf" ]] && grep -Fq "until the computer restarts" "${h}/out"; then
	pass "a rollback to a release without ct-hardening.sysctl takes it away and says what stays"
else
	fail "a rollback to a release without ct-hardening.sysctl takes it away and says what stays"
fi

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
