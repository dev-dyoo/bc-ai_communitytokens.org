#!/bin/bash
# shellcheck disable=SC2310 # functions used in conditions return their status explicitly
# Proves that a gateway's newest nightly copy (ADR 0061) restores: it downloads the copy from S3 into
# a new private folder on this computer, compares its SHA-256 with the one S3 holds, unpacks it, runs
# SQLite's integrity and foreign key checks, counts the rows, gives the age of the newest call, then
# opens a second copy with this checkout's ct-gateway on loopback and asks it for /api/boxes.
#
# It reads S3 and this computer, and reaches no gateway host. docs/operations.md, "Restoring a
# gateway's database", gives the steps that put a copy on a server.
#
# Usage: AWS_PROFILE=communitytokens deploy/restore-check.sh [--target NAME] [--key KEY]
#            [--keep DIR] [--config FILE]
#
#   --target NAME  the gateway in deploy/aws/NAME.backup.env (ADR 0062), where the hub is the default
#   --key KEY      check this copy (db/YYYY/MM/ct-UTC.db.gz) where the newest is the default
#   --keep DIR     leave the checked database in DIR/ct.db, as it came from S3; DIR must be new.
#                  It holds what the live database holds: delete it when you are done
#   --config FILE  the gateway's backup.env (deploy/aws/backup.env unless given)
#
# The folder is deleted at the end, on failure too, unless --keep names it and every check passed.
# bash 3.2 (macOS) or later; AWS CLI v2, sqlite3, curl and Go.
set -euo pipefail
export AWS_PAGER='' LC_ALL=C
umask 077

readonly LATE_HOURS=36
readonly KEY_RE='^[a-z0-9-]+/(monthly/)?[0-9]{4}/[0-9]{2}/ct-([0-9]{4})([0-9]{2})([0-9]{2})T([0-9]{2})([0-9]{2})([0-9]{2})Z\.db\.gz$'

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
config=
target=
key=
keep=

say() { printf '  %s\n' "$*"; }
die() {
	printf 'restore-check.sh: %s\n' "$*" >&2
	exit 1
}

# shellcheck source=deploy/target.sh
source "${root}/deploy/target.sh"

while [[ $# -gt 0 ]]; do
	case $1 in
	--target | --key | --keep | --config)
		[[ $# -ge 2 && -n "$2" ]] || die "$1 needs a value"
		printf -v "${1#--}" '%s' "$2"
		shift
		;;
	-h | --help)
		sed -n '3,/^# bash 3.2/s/^# \{0,1\}//p' "${BASH_SOURCE[0]}"
		exit 0
		;;
	*) die "unknown argument $1 (see --help)" ;;
	esac
	shift
done

[[ -z "${target}" || -z "${config}" ]] || die "--target names the config: leave out --config"
name_target "${target}" "${root}/deploy/aws"
config=${config:-${target_backup}}

BACKUP_BUCKET=
BACKUP_REGION=
BACKUP_PREFIX=
[[ -f "${config}" ]] || die "there is no ${config}"
while IFS='=' read -r name value || [[ -n "${name}" ]]; do
	case ${name} in
	BACKUP_BUCKET | BACKUP_REGION | BACKUP_PREFIX) printf -v "${name}" '%s' "${value}" ;;
	*) ;;
	esac
done <"${config}"
[[ -n "${BACKUP_BUCKET}" && -n "${BACKUP_REGION}" && -n "${BACKUP_PREFIX}" ]] || die "${config} names no bucket, region or prefix"
[[ -z "${key}" || "${key}" =~ ${KEY_RE} ]] || die "${key} is not the key of a copy"
[[ -z "${keep}" || ! -e "${keep}" ]] || die "${keep} exists already: --keep needs a new folder"

folder=
gateway_pid=
stop_gateway() {
	if [[ -n "${gateway_pid}" ]]; then
		kill "${gateway_pid}" 2>/dev/null || true
		wait "${gateway_pid}" 2>/dev/null || true
		gateway_pid=
	fi
}
cleanup() {
	local status=$?
	trap - EXIT
	stop_gateway
	if [[ -n "${folder}" ]]; then rm -rf "${folder}"; fi
	exit "${status}"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

aws() { command aws --region "${BACKUP_REGION}" "$@"; }

printf '== The copy\n'
account=$(aws sts get-caller-identity --query Account --output text) || die "could not read the AWS account"
from=(--bucket "${BACKUP_BUCKET}" --expected-bucket-owner "${account}")
if [[ -z "${key}" ]]; then
	keys=$(aws s3api list-objects-v2 "${from[@]}" --prefix "${BACKUP_PREFIX}/" --query 'Contents[].Key' --output text) ||
		die "could not list the copies in ${BACKUP_BUCKET}"
	newest=
	for k in ${keys}; do # the time in the name decides: monthly copies sit beside daily ones
		if [[ "${k}" =~ ${KEY_RE} && "${k##*/}" > "${newest}" ]]; then
			newest=${k##*/}
			key=${k}
		fi
	done
	[[ -n "${key}" ]] || die "there is no copy under ${BACKUP_PREFIX}/ in ${BACKUP_BUCKET}"
fi
say "s3://${BACKUP_BUCKET}/${key}"

folder=$(mktemp -d "${TMPDIR:-/tmp}/ct-restore.XXXXXX")
want=$(aws s3api get-object "${from[@]}" --key "${key}" --checksum-mode ENABLED --query ChecksumSHA256 --output text "${folder}/ct.db.gz") ||
	die "could not download the copy"
if command -v sha256sum >/dev/null; then hex=$(sha256sum "${folder}/ct.db.gz"); else hex=$(shasum -a 256 "${folder}/ct.db.gz"); fi
escaped=$(printf '%s' "${hex%% *}" | sed 's/../\\x&/g')
got=$(printf '%b' "${escaped}" | base64)
[[ "${got}" = "${want}" ]] || die "the download's SHA-256 is ${got} where S3 holds ${want}"
say "its SHA-256 is the one S3 holds"
gzip -dc "${folder}/ct.db.gz" >"${folder}/ct.db" || die "the copy does not unpack"
rm "${folder}/ct.db.gz"

printf '== The database\n'
sql() { sqlite3 -batch "${folder}/ct.db" "$1"; }
verdict=$(sql "PRAGMA integrity_check;" 2>&1) || true
[[ "${verdict}" = ok ]] || die "the copy fails its integrity check (${verdict%%$'\n'*})"
orphans=$(sql "PRAGMA foreign_key_check;") || die "sqlite3 could not check the foreign keys"
[[ -z "${orphans}" ]] || die "the copy breaks a foreign key (${orphans%%$'\n'*})"
say "integrity check ok, foreign keys ok"
tables=$(sql "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name;") || die "sqlite3 could not list the tables"
for t in boxes keys usage; do
	grep -qx "${t}" <<<"${tables}" || die "the copy has no ${t} table"
done
for t in ${tables}; do
	[[ "${t}" =~ ^[A-Za-z0-9_]+$ ]] || die "the copy has a table with an odd name"
	rows=$(sql "SELECT COUNT(*) FROM ${t};") || die "sqlite3 could not count the rows of ${t}"
	say "${t}: ${rows}"
done
age=$(sql "SELECT (strftime('%s', 'now') - MAX(ts)) / 3600 FROM usage;") || die "sqlite3 could not read the newest call"
if [[ -n "${age}" ]]; then say "newest call: ${age} hours before now"; else say "newest call: none"; fi
[[ "${key}" =~ ${KEY_RE} ]] || die "${key} is not the key of a copy"
at="${BASH_REMATCH[2]}-${BASH_REMATCH[3]}-${BASH_REMATCH[4]} ${BASH_REMATCH[5]}:${BASH_REMATCH[6]}:${BASH_REMATCH[7]}"
hours=$(sql "SELECT (strftime('%s', 'now') - strftime('%s', '${at}')) / 3600;") || die "sqlite3 could not read the copy's age"
say "the copy was taken ${hours:-unknown} hours ago"

printf '== The gateway\n'
# The gateway brings an older database up to its own schema, so it gets a copy of its own.
mkdir "${folder}/serve"
cp "${folder}/ct.db" "${folder}/serve/ct.db"
toolchain=$(sed -n 's/^toolchain \(go[0-9][0-9.]*\)$/\1/p' "${root}/go.mod")
(cd "${root}" && GOTOOLCHAIN="${toolchain:-local}" CGO_ENABLED=0 go build -o "${folder}/ct-gateway" ./cmd/ct-gateway) || die "could not build ct-gateway"
"${folder}/ct-gateway" serve --db "${folder}/serve/ct.db" --listen 127.0.0.1:0 --internal-listen 127.0.0.1:0 >"${folder}/log" 2>&1 &
gateway_pid=$!
address=
for _ in $(seq 150); do
	address=$(sed -n 's/.* serving .* on \(127\.0\.0\.1:[0-9][0-9]*\), internal on .*/\1/p' "${folder}/log")
	if [[ -n "${address}" ]] || ! kill -0 "${gateway_pid}" 2>/dev/null; then break; fi
	sleep 0.2
done
if [[ -z "${address}" ]]; then
	sed 's/^/  /' "${folder}/log" >&2
	die "this checkout's ct-gateway did not open the copy"
fi
# It serves the default domain, whichever gateway the copy came from.
boxes=$(curl -q -fsS --noproxy '*' --max-time 10 -H "Host: ${HUB_DOMAIN}" "http://${address}/api/boxes") || die "the gateway did not answer /api/boxes"
[[ "${boxes}" = '['* ]] || die "the gateway's /api/boxes is not a list"
stop_gateway
say "ct-gateway opened the copy and answered /api/boxes"

if [[ -n "${keep}" ]]; then
	mkdir -p "$(dirname "${keep}")"
	mkdir "${keep}"
	mv "${folder}/ct.db" "${keep}/ct.db"
	say "kept the database in ${keep}/ct.db: it holds what the live one holds, so delete it when you are done"
fi
printf '== The copy restores\n'
if [[ "${hours:-0}" -gt "${LATE_HOURS}" ]]; then say "WARNING: this copy is ${hours} hours old, past ${LATE_HOURS}: see deploy/deploy.sh --status"; fi
