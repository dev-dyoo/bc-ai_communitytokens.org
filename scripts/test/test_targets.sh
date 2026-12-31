#!/bin/bash
# shellcheck disable=SC2310,SC2312 # check compares what a command printed, so a failed read shows as the wrong text
# Tests which gateway the deploy scripts work on (ADR 0062). Without --target it is the hub, with the
# bytes in this checkout; with --target frankfurt it is Frankfurt's server, with Frankfurt's domain in
# the Caddyfile, the gateway's unit and remote.sh. ssh, scp and curl are stubs on PATH that write down
# what they were asked, so no case reaches a server. Each script runs from a copy of deploy/ whose
# target files the test fills in. deploy.sh runs with local_checks stubbed: test_deploy_gate.sh
# tests the release gate.
#
# Usage: scripts/test/test_targets.sh
# bash 3.2 (macOS) or later; python3.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-targets-test.XXXXXX")
trap 'rm -rf "${work}"' EXIT
mkdir -p "${work}/bin" "${work}/repo/dist"
cp -R "${root}/deploy" "${work}/repo/deploy"
deploy=${work}/repo/deploy
hub=ubuntu@communitytokens.org
far=ubuntu@frankfurt.communitytokens.org

cat >"${work}/bin/ssh" <<'SH'
#!/bin/bash
# Stub ssh: writes "HOST COMMAND" to ${STUB_DIR}/ssh and answers as the host's remote.sh does. With
# STUB_SSH=down it fails as ssh does when the host is out of reach.
while [[ $# -gt 0 ]]; do
	case $1 in
	-i | -o) shift 2 ;;
	-O) exit 0 ;;
	*) break ;;
	esac
done
printf '%s %s\n' "$1" "$2" >>"${STUB_DIR}/ssh"
if [[ "${STUB_SSH:-}" = down ]]; then exit 255; fi
case $2 in
*mktemp*) echo /tmp/ct-deploy.stub ;;
*start-rollback*) echo 20261224T000001Z-rollback ;;
*" start "*) echo 20261224T000000Z-1234567 ;;
*"follow 20261224T000001Z-rollback"*) exit "${STUB_ROLLBACK:-0}" ;;
*" follow "*) exit "${STUB_JOB:-0}" ;;
*readlink*) # /opt/ct, which a server lacks before its first deploy
	if [[ "${STUB_READLINK:-0}" != 0 ]]; then exit "${STUB_READLINK}"; fi
	echo /opt/ct-releases/20261224T000000Z-1234567
	;;
*"/release") echo /opt/ct-releases/20261224T000000Z-1234567 ;;
*) ;;
esac
SH
cat >"${work}/bin/scp" <<'SH'
#!/bin/bash
# Stub scp: copies the files to ${STUB_DIR}/up and writes the destination to ${STUB_DIR}/scp.
files=()
while [[ $# -gt 0 ]]; do
	case $1 in
	-i | -o) shift 2 ;;
	-q) shift ;;
	*)
		files+=("$1")
		shift
		;;
	esac
done
last=$((${#files[@]} - 1))
printf '%s\n' "${files[last]}" >>"${STUB_DIR}/scp"
for ((i = 0; i < last; i++)); do cp "${files[i]}" "${STUB_DIR}/up/"; done
SH
cat >"${work}/bin/curl" <<'SH'
#!/bin/bash
# Stub curl: writes each address to ${STUB_DIR}/curl and gives back the file dist/ holds for it.
out=/dev/null
url=
while [[ $# -gt 0 ]]; do
	case $1 in
	-o)
		out=$2
		shift
		;;
	https://*) url=$1 ;;
	*) ;;
	esac
	shift
done
printf '%s\n' "${url}" >>"${STUB_DIR}/curl"
case ${url} in
*/install.sh) cat "${STUB_DIR}/repo/dist/install.sh" >"${out}" ;;
*/dl/SHA256SUMS) printf '%s\n' "${STUB_SUMS:-SHA256SUMS}" >"${out}" ;;
*) ;;
esac
SH
chmod 755 "${work}/bin/ssh" "${work}/bin/scp" "${work}/bin/curl"

for f in ct-gateway-linux-arm64 ct-gateway-linux-amd64 ct-agent-darwin-arm64 ct-agent-darwin-amd64 ct-agent-linux-arm64 ct-agent-linux-amd64 \
	ct-agent-windows-amd64.exe ct-agent-windows-arm64.exe ct-exec-darwin-arm64 ct-exec-darwin-amd64 ct-exec-linux-arm64 \
	ct-exec-linux-amd64 install.sh LICENSE THIRD_PARTY_NOTICES SHA256SUMS BUILDINFO; do
	printf '%s\n' "${f}" >"${work}/repo/dist/${f}"
done
cat >"${work}/deploy.sh" <<'SH'
#!/bin/bash
# deploy.sh without the checks that need git and GitHub.
source "$1/deploy/deploy.sh"
shift
local_checks() { rev=1234567; }
refuse_on_demo_day() { :; }
main "$@"
SH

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
check() { # check NAME WANT GOT
	if [[ "$3" = "$2" ]]; then pass "$1"; else fail "$1: got '$3', want '$2'"; fi
}
says() { # says NAME TEXT
	if grep -Fq -- "$2" "${work}/out"; then pass "$1"; else fail "$1: the output lacks '$2'"; fi
}
clean() {
	rm -rf "${work}/up"
	mkdir "${work}/up"
	: >"${work}/ssh"
	: >"${work}/scp"
	: >"${work}/curl"
}
run() { # run [VAR=VALUE...] COMMAND...: with the stubs first on PATH; sets rc, output in out
	clean
	rc=0
	env PATH="${work}/bin:${PATH}" HOME="${work}" STUB_DIR="${work}" "$@" >"${work}/out" 2>&1 </dev/null || rc=$?
}
deploy_run() { run "${stub[@]}" bash "${work}/deploy.sh" "${work}/repo" "$@"; }
stub=(STUB_JOB=0)
hosts() { cut -d ' ' -f 1 "${work}/ssh" | sort -u | tr '\n' ' '; }
sites() { sed 's#^https://\([^/]*\)/.*#\1#' "${work}/curl" | sort -u | tr '\n' ' '; }
target_env() { # target_env NAME DOMAIN SSH_HOST: a target file, and its backup file
	printf '# a comment\nDOMAIN=%s\nGATEWAY_NAME=Test Town Gateway\nREGION=eu-central-1\nSSH_HOST=%s\nSSH_USER=ubuntu\n' "$2" "$3" >"${deploy}/aws/$1.env"
	printf 'BACKUP_BUCKET=bucket-%s\n' "$1" >"${deploy}/aws/$1.backup.env"
}

# The hub: the files this checkout holds, byte for byte, and the hub's host and site.
deploy_run
check "a deploy without --target succeeds" 0 "${rc}"
check "it goes to the hub's host" "${hub} " "$(hosts)"
check "it uploads to the hub's host" "${hub}:/tmp/ct-deploy.stub/" "$(cat "${work}/scp")"
check "it checks the hub's site" "communitytokens.org " "$(sites)"
different=
for f in remote.sh Caddyfile ct-gateway.service caddy.service ct-hardening.sysctl ct-backup.sh ct-backup.service ct-backup.timer ct-alert.sh ct-alert.service ct-alert.timer; do
	cmp -s "${work}/up/${f}" "${root}/deploy/${f}" || different="${different} ${f}"
done
cmp -s "${work}/up/backup.env" "${root}/deploy/aws/backup.env" || different="${different} backup.env"
cmp -s "${work}/up/alert.env" "${root}/deploy/aws/alert.env" || different="${different} alert.env"
check "the hub gets this checkout's files byte for byte" "" "${different}"
check "the hub gets the release, its licence texts and its configuration" \
	"BUILDINFO Caddyfile LICENSE SHA256SUMS THIRD_PARTY_NOTICES alert.env backup.env caddy.service ct-agent-darwin-amd64 ct-agent-darwin-arm64 ct-agent-linux-amd64 ct-agent-linux-arm64 ct-agent-windows-amd64.exe ct-agent-windows-arm64.exe ct-alert.service ct-alert.sh ct-alert.timer ct-backup.service ct-backup.sh ct-backup.timer ct-exec-darwin-amd64 ct-exec-darwin-arm64 ct-exec-linux-amd64 ct-exec-linux-arm64 ct-gateway-linux-amd64 ct-gateway-linux-arm64 ct-gateway.service ct-hardening.sysctl install.sh remote.sh " \
	"$(cd "${work}/up" && printf '%s\n' * | sort | tr '\n' ' ')"
check "the hub's unit answers the Vancouver address too" 1 "$(grep -c '^ExecStart=.* --alias vancouver\.communitytokens\.org$' "${work}/up/ct-gateway.service")"
check "the hub's unit mails the steward" 1 "$(grep -c '^ExecStart=.* --alert-dir /var/lib/ct-alert ' "${work}/up/ct-gateway.service")"
check "the hub's unit takes the games and apps that makers send" 1 "$(grep -c '^ExecStart=.* --showcase-entries ' "${work}/up/ct-gateway.service")"

# Another gateway.
target_env frankfurt frankfurt.communitytokens.org frankfurt.communitytokens.org
deploy_run --target frankfurt
check "a deploy to frankfurt succeeds" 0 "${rc}"
check "it reaches frankfurt's host alone" "${far} " "$(hosts)"
check "it uploads to frankfurt's host alone" "${far}:/tmp/ct-deploy.stub/" "$(cat "${work}/scp")"
check "it checks frankfurt's site alone" "frankfurt.communitytokens.org " "$(sites)"
check "the unit serves frankfurt's domain and name, and drops the Vancouver address" \
	'ExecStart=/opt/ct/ct-gateway serve --db /var/lib/ct/ct.db --listen 127.0.0.1:8080 --internal-listen 127.0.0.1:8081 --dl /opt/ct/dl --domain frankfurt.communitytokens.org --gateway-name "Test Town Gateway"' \
	"$(grep '^ExecStart=' "${work}/up/ct-gateway.service")"
check "frankfurt gets no part of the steward's mails" "" "$(find "${work}/up" -name '*alert*')"
check "frankfurt takes no entries for the showcase" 0 "$(grep -c '^[^#].*--showcase-entries' "${work}/up/ct-gateway.service")"
check "remote.sh checks frankfurt's domain" "readonly DOMAIN=frankfurt.communitytokens.org" "$(grep '^readonly DOMAIN=' "${work}/up/remote.sh")"
check "remote.sh differs from the checkout in that one line" 1 "$(diff "${root}/deploy/remote.sh" "${work}/up/remote.sh" | grep -c '^>')"
check "every address in the Caddyfile is frankfurt's" "" "$(grep -E '(^|[^.])(www\.)?communitytokens\.org' "${work}/up/Caddyfile" | grep -v 'frankfurt\.communitytokens\.org' || true)"
check "the Caddyfile differs from the checkout in the address alone" "" \
	"$(sed 's/frankfurt\.communitytokens\.org/communitytokens.org/g' "${work}/up/Caddyfile" | diff - "${root}/deploy/Caddyfile")"
check "frankfurt gets its own backup settings" "BACKUP_BUCKET=bucket-frankfurt" "$(cat "${work}/up/backup.env")"
check "frankfurt gets the beacon's unit" 0 "$(cmp "${work}/up/ct-beacon.service" "${root}/deploy/ct-beacon.service" >/dev/null 2>&1; echo $?)"
check "frankfurt gets the host sysctl hardening file" 0 "$(cmp "${work}/up/ct-hardening.sysctl" "${root}/deploy/ct-hardening.sysctl" >/dev/null 2>&1; echo $?)"
check "the checkout's files stay as they were" "" "$(diff -r "${root}/deploy" "${deploy}" | grep -v -E 'aws: frankfurt|aws/frankfurt|^[<>0-9-]' || true)"

deploy_run --rollback --target frankfurt
check "a rollback of frankfurt succeeds" 0 "${rc}"
check "a rollback reaches frankfurt's host and site alone" "${far} frankfurt.communitytokens.org " "$(hosts)$(sites)"
check "a rollback runs a remote.sh for frankfurt's domain" "readonly DOMAIN=frankfurt.communitytokens.org" "$(grep '^readonly DOMAIN=' "${work}/up/remote.sh")"
deploy_run --target frankfurt --status
check "--status reads frankfurt's host" "0 ${far} " "${rc} $(hosts)"

# A dry run says what a deploy would do and reaches nobody.
deploy_run --target frankfurt --dry-run
check "a dry run for frankfurt succeeds and reaches no host or site" "0 " "${rc} $(cat "${work}/ssh" "${work}/scp" "${work}/curl")"
for text in "upload 27 files to ${far}" "ct-beacon.service" "ct-hardening.sysctl" "+readonly DOMAIN=frankfurt.communitytokens.org" "+frankfurt.communitytokens.org {" \
	"--gateway-name \"Test Town Gateway\"" "https://frankfurt.communitytokens.org"; do
	says "the dry run prints ${text}" "${text}"
done
deploy_run --dry-run
check "a dry run for the hub succeeds and reaches no host or site" "0 " "${rc} $(cat "${work}/ssh" "${work}/scp" "${work}/curl")"
says "it names the hub's 30 files and host" "upload 30 files to ${hub}"
if grep -q '^[+-]' "${work}/out"; then fail "it fills nothing in for the hub"; else pass "it fills nothing in for the hub"; fi

# A dry run is of a deploy: with another mode, in either order, it stops before the first connection.
for mode in "--rollback" "--status" "--follow 20261224T000000Z-1234567"; do
	read -r -a words <<<"${mode}"
	for order in before after; do
		if [[ "${order}" = before ]]; then deploy_run --dry-run "${words[@]}"; else deploy_run "${words[@]}" --dry-run; fi
		check "--dry-run ${order} ${words[0]} is refused and reaches no host or site" "1 " "${rc} $(cat "${work}/ssh" "${work}/scp" "${work}/curl")"
		says "--dry-run ${order} ${words[0]}: the message" "--dry-run goes with a deploy alone"
	done
done

# A first deploy that fails has no release to go back to.
stub=(STUB_JOB=1)
deploy_run --target frankfurt
check "a failed job fails the deploy" 1 "${rc}"
says "the message names the command that reads the job again" "deploy/deploy.sh --target frankfurt --status"
stub=(STUB_SUMS=other STUB_ROLLBACK=1 STUB_READLINK=1)
deploy_run --target frankfurt
check "a failed site check fails the deploy" 1 "${rc}"
says "with no earlier release it says what to do next" "a first deploy has no earlier release to go back to"

# With an earlier release, a rollback that fails has another cause, which its log gives.
stub=(STUB_SUMS=other STUB_ROLLBACK=1)
for name in "" frankfurt; do
	deploy_run ${name:+--target "${name}"}
	check "a failed rollback fails the ${name:-hub}'s deploy" 1 "${rc}"
	says "it says that the rollback failed and how to look" "the rollback failed (the reason is above): see deploy/deploy.sh${name:+ --target ${name}} --status"
	if grep -q 'a first deploy' "${work}/out"; then fail "it speaks of no first deploy"; else pass "it speaks of no first deploy"; fi
done
stub=(STUB_SUMS=other)
deploy_run
check "a rollback that works still fails the deploy" 1 "${rc}"
if grep -qE 'a first deploy|the rollback failed' "${work}/out"; then fail "it reports no failed rollback"; else pass "it reports no failed rollback"; fi
stub=(STUB_READLINK=255)
deploy_run
check "a connection lost before the upload stops the deploy" "1 " "${rc} $(cat "${work}/scp")"
says "it says what could not be read" "could not read /opt/ct on the host"

# A host out of reach: the script stops there, and its message leads to the runbook, whose heading
# TestOperationsRunbooks checks.
stub=(STUB_SSH=down)
for name in "" frankfurt; do
	deploy_run ${name:+--target "${name}"} --status
	check "the ${name:-hub}'s host out of reach stops the script after one try" "1 1" "${rc} $(grep -c . "${work}/ssh")"
	says "it tells an agent to stop and leave the rule" "An agent or a helper stops here, reports this, and leaves the security group as it is."
	says "it points the operator to the runbook" 'Sev follows docs/operations.md, "When SSH is out of reach".'
done
stub=(STUB_JOB=0)

# Refusals: each stops before the first connection.
refuse() { # refuse NAME TEXT [ARG...]: deploy.sh ARG... stops, says TEXT and reaches no host
	local name=$1 text=$2
	shift 2
	deploy_run "$@"
	check "${name}: refused before any connection" "1 " "$([[ "${rc}" = 0 ]] || echo 1) $(cat "${work}/ssh" "${work}/scp" "${work}/curl")"
	says "${name}: the message" "${text}"
}
target_env singapore singapore.communitytokens.org ""
refuse "a target without a server" "create-infra.sh --target singapore" --target singapore
target_env singapore singapore.communitytokens.org 192.0.2.10
refuse "a target with an IPv4 SSH_HOST" "DNS name" --target singapore
target_env singapore singapore.communitytokens.org 2001:db8::1
refuse "a target with an IPv6 SSH_HOST" "DNS name" --target singapore
refuse "a target without a file" "there is no" --target atlantis
refuse "--target without a name" "--target needs a name" --target
refuse "an empty name" "--target needs a name" --target ""
refuse "a name that is a path" "is not a target's name" --target ../aws/infra
refuse "the hub's file as a target" "names no DOMAIN" --target infra
for name in www gateway vancouver; do
	target_env "${name}" "${name}.communitytokens.org" "${name}.communitytokens.org"
	refuse "the hub's own address ${name}" "belongs to the hub" --target "${name}"
done
for domain in communitytokens.org www.communitytokens.org singapore.communitytokens.org "*.communitytokens.org" frankfurt.example.org; do
	target_env frankfurt "${domain}" frankfurt.communitytokens.org
	refuse "frankfurt with the domain ${domain}" "must be frankfurt.communitytokens.org" --target frankfurt
done
target_env frankfurt frankfurt.communitytokens.org frankfurt.communitytokens.org
printf 'GATEWAY_NAME=Bad" --db /tmp/x\n' >>"${deploy}/aws/frankfurt.env"
refuse "a gateway name with a quote" "GATEWAY_NAME" --target frankfurt
target_env frankfurt frankfurt.communitytokens.org frankfurt.communitytokens.org
cp "${deploy}/ct-gateway.service" "${work}/unit"
sed 's/ --alias [^ ]*$//' "${work}/unit" >"${deploy}/ct-gateway.service"
refuse "a unit the domain has no place in" "ct-gateway.service" --target frankfurt
sed 's/ --showcase-entries / --showcase-entries=true /' "${work}/unit" >"${deploy}/ct-gateway.service"
refuse "a unit that would have frankfurt take entries" "takes entries for the showcase" --target frankfurt
cp "${work}/unit" "${deploy}/ct-gateway.service"

# admin.sh.
admin() { run bash "${deploy}/admin.sh" "$@"; }
admin gateway-name "It's here"
check "admin.sh without --target reaches the hub" "0 ${hub} sudo -u ct /opt/ct/ct-gateway admin gateway-name It\\'s\\ here" "${rc} $(cat "${work}/ssh")"
admin --target frankfurt invite "a laptop"
check "admin.sh --target frankfurt reaches frankfurt" "0 ${far} sudo -u ct /opt/ct/ct-gateway admin invite a\\ laptop" "${rc} $(cat "${work}/ssh")"
admin invite --target frankfurt
check "--target after the command belongs to the command" "0 ${hub} sudo -u ct /opt/ct/ct-gateway admin invite --target frankfurt" "${rc} $(cat "${work}/ssh")"
admin --target singapore invite x
check "admin.sh refuses a target without a server" "1 " "${rc} $(cat "${work}/ssh")"
admin showcase-picture rev_a
check "admin.sh showcase-picture runs when its output goes to a file" "0 ${hub} sudo -u ct /opt/ct/ct-gateway admin showcase-picture rev_a" "${rc} $(cat "${work}/ssh")"
# Over SSH the server sees a pipe, so admin.sh itself looks for the terminal: here a pseudo-terminal.
run python3 -I -c 'import os, pty, sys; sys.exit(os.waitstatus_to_exitcode(pty.spawn(sys.argv[1:])))' \
	bash "${deploy}/admin.sh" --target frankfurt showcase-picture rev_a
check "admin.sh showcase-picture refuses a terminal" "1 " "${rc} $(cat "${work}/ssh")"
says "the refusal shows the redirect" "showcase-picture REVISION > cover.png"
beacon_config=/var/lib/ct-beacon/constellation-beacon.json
admin --target frankfurt beacon status
check "admin.sh runs a beacon command with the unit's config" \
	"0 ${far} sudo -u ct /opt/ct/ct-gateway beacon status --config ${beacon_config}" "${rc} $(cat "${work}/ssh")"
admin --target frankfurt beacon enroll --id frankfurt --invite-stdin
check "beacon enroll starts the unit once it is enrolled" \
	"0 ${far} sudo -u ct /opt/ct/ct-gateway beacon enroll --config ${beacon_config} --id frankfurt --invite-stdin && sudo systemctl restart ct-beacon.service" "${rc} $(cat "${work}/ssh")"
admin beacon status
check "the hub sends no heartbeat, so it takes no beacon command" "1 " "${rc} $(cat "${work}/ssh")"

# Non-AWS target in deploy/targets/: needs no AWS id at all, reaches host by DNS name.
mkdir -p "${deploy}/targets"
cat >"${deploy}/targets/montreal.env" <<'ENV'
DOMAIN=montreal.communitytokens.org
GATEWAY_NAME=Montreal Community Gateway
SSH_HOST=montreal-box.example.org
SSH_PORT=2222
SSH_USER=deploy
ENV
printf 'BACKUP_BUCKET=ct-montreal\nBACKUP_ENDPOINT=https://s3.example.org\n' >"${deploy}/targets/montreal.backup.env"
: >"${deploy}/targets/known_hosts"
deploy_run --target montreal
check "a non-AWS target in deploy/targets/ deploys with no AWS id" 0 "${rc}"
check "a non-AWS target reaches SSH_HOST by DNS name" "deploy@montreal-box.example.org " "$(hosts)"
check "a non-AWS target checks its DOMAIN" "montreal.communitytokens.org " "$(sites)"
check "a non-AWS target gets its backup.env" "BACKUP_BUCKET=ct-montreal" "$(head -n 1 "${work}/up/backup.env")"
admin --target montreal invite "bare metal"
check "admin.sh reaches a non-AWS target by DNS name" "0 deploy@montreal-box.example.org sudo -u ct /opt/ct/ct-gateway admin invite bare\\ metal" "${rc} $(cat "${work}/ssh")"
rm -rf "${deploy}/targets"

# The target files this checkout holds.
for name in frankfurt singapore; do
	check "deploy/aws/${name}.env names its own domain" "DOMAIN=${name}.communitytokens.org" "$(grep '^DOMAIN=' "${root}/deploy/aws/${name}.env")"
	check "deploy/aws/${name}.env reaches its host by DNS name" "SSH_HOST=${name}.communitytokens.org" "$(grep '^SSH_HOST=' "${root}/deploy/aws/${name}.env")"
	check "${name}'s copies stay in its own region" "$(sed -n 's/^REGION=//p' "${root}/deploy/aws/${name}.env")" \
		"$(sed -n 's/^BACKUP_REGION=//p' "${root}/deploy/aws/${name}.backup.env")"
done
check "deploy/aws/infra.env reaches the hub by DNS name" "SSH_HOST=communitytokens.org" "$(grep '^SSH_HOST=' "${root}/deploy/aws/infra.env")"

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
