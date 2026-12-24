#!/bin/bash
# shellcheck disable=SC2310 # functions used in conditions return their status explicitly
# Copies the gateway's SQLite database to S3 (ADR 0061). ct-backup.timer starts it each night through
# ct-backup.service, as the user ct; by hand, `sudo systemctl start ct-backup.service`. A deploy
# installs it as /usr/local/lib/ct/ct-backup.sh, with its settings in /etc/ct/backup.env
# (deploy/aws/backup.env in the repository).
#
# One run: SQLite's online backup into a private folder, an integrity check, gzip, then one PUT to
# db/YYYY/MM/ct-UTC.db.gz, signed with the server's instance role. The first copy of each month goes
# to db/monthly/YYYY/MM/ct-UTC.db.gz, which the bucket keeps for longer. Two SHA-256 headers make S3
# refuse a damaged upload, and if-none-match makes it refuse to replace a copy.
# The run deletes its working copy when it ends, on failure too, and a later run deletes what a
# power cut left. Success is recorded in last-success, which `remote.sh status` reads.
#
# The role's credentials are read for each run and reach curl on standard input alone. S3's error
# answers can repeat the session token, so the log gets the HTTP status and the error code alone.
set -euo pipefail
export LC_ALL=C
umask 077

# Plain variables, and functions below, so scripts/test/test_backup.sh can replace them.
CONFIG=/etc/ct/backup.env
METADATA=http://169.254.169.254
S3_PROTO='=https'
RETRY_WAIT=30
readonly TRIES=3

say() { printf '%s\n' "$*"; }
die() {
	printf 'ct-backup: %s\n' "$*" >&2
	exit 1
}
s3_endpoint() { printf 'https://%s.s3.%s.amazonaws.com\n' "${BACKUP_BUCKET}" "${BACKUP_REGION}"; }
now() { date -u +'%s %Y %m %Y%m%dT%H%M%SZ %Y-%m-%dT%H:%M:%SZ'; }

BACKUP_BUCKET=
BACKUP_REGION=
BACKUP_PREFIX=
BACKUP_DB=
BACKUP_STATE=
load_config() { # KEY=VALUE lines, read without running them
	local key value
	[[ -f "${CONFIG}" ]] || die "there is no ${CONFIG}"
	while IFS='=' read -r key value || [[ -n "${key}" ]]; do
		case ${key} in
		BACKUP_BUCKET | BACKUP_REGION | BACKUP_PREFIX | BACKUP_DB | BACKUP_STATE) printf -v "${key}" '%s' "${value}" ;;
		*) ;;
		esac
	done <"${CONFIG}"
	if [[ -z "${BACKUP_BUCKET}" ]]; then return 0; fi
	[[ "${BACKUP_BUCKET}" =~ ^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$ ]] || die "${CONFIG} has no usable BACKUP_BUCKET"
	[[ "${BACKUP_REGION}" =~ ^[a-z]+(-[a-z]+)+-[0-9]+$ ]] || die "${CONFIG} has no usable BACKUP_REGION"
	[[ "${BACKUP_PREFIX}" =~ ^[a-z0-9-]+$ ]] || die "${CONFIG} has no usable BACKUP_PREFIX"
	[[ "${BACKUP_DB}" =~ ^/[A-Za-z0-9._/+-]+$ ]] || die "${CONFIG} has no usable BACKUP_DB"
	[[ "${BACKUP_STATE}" =~ ^/[A-Za-z0-9._/+-]+$ ]] || die "${CONFIG} has no usable BACKUP_STATE"
}

folder= # this run's working copy
cleanup() {
	local status=$?
	trap - EXIT
	if [[ -n "${folder}" ]]; then rm -rf "${folder}"; fi
	exit "${status}"
}

size() { # size FILE: its bytes, 0 when it is missing
	local n=0
	if [[ -f "$1" ]]; then n=$(wc -c <"$1"); fi
	printf '%d\n' "${n}"
}

check_space() { # refuse under three times the database's size: the copy, its gzip and room to spare
	local main wal need free
	main=$(size "${BACKUP_DB}")
	wal=$(size "${BACKUP_DB}-wal")
	need=$(((main + wal) * 3 / 1024 + 1))
	free=$(df -Pk "${BACKUP_STATE}" | awk 'NR == 2 { print $4 }')
	[[ "${free}" =~ ^[0-9]+$ ]] || die "could not read the free disk of ${BACKUP_STATE}"
	[[ "${free}" -ge "${need}" ]] || die "free disk is ${free} KB where the copy needs ${need} KB; nothing copied"
}

copy_database() { # copy_database FILE: SQLite's online backup, then a check of the copy
	local file=$1 verdict
	sqlite3 -batch "${BACKUP_DB}" ".timeout 10000" ".backup '${file}'" || die "SQLite's online backup failed"
	[[ -s "${file}" ]] || die "SQLite's online backup made no copy"
	verdict=$(sqlite3 -batch "${file}" "PRAGMA integrity_check;") || die "sqlite3 could not read the copy"
	[[ "${verdict}" = ok ]] || die "the copy fails its integrity check (${verdict%%$'\n'*}); nothing uploaded"
}

metadata() { # metadata TOKEN PATH: one IMDSv2 read, its token on standard input
	printf 'header = "X-aws-ec2-metadata-token: %s"\n' "$1" |
		curl -q -sS --fail --noproxy '*' --max-time 10 -K - "${METADATA}/latest/meta-data/iam/security-credentials/$2"
}

role_key=
role_secret=
role_token=
read_role() { # the instance role's credentials, into shell variables that are never exported
	local token role answer
	token=$(curl -q -sS --fail --noproxy '*' --max-time 10 -X PUT -H 'X-aws-ec2-metadata-token-ttl-seconds: 120' \
		"${METADATA}/latest/api/token") || die "the instance metadata address gave no session token"
	[[ "${token}" =~ ^[A-Za-z0-9+/=_-]+$ ]] || die "the instance metadata address gave no usable session token"
	role=$(metadata "${token}" '') || die "the server has no instance role; deploy/aws/create-backup.sh makes one"
	[[ "${role}" =~ ^[A-Za-z0-9+=,.@_-]+$ ]] || die "the server has no instance role; deploy/aws/create-backup.sh makes one"
	answer=$(metadata "${token}" "${role}") || die "the instance metadata address gave no credentials for the role"
	if [[ "${answer}" =~ \"AccessKeyId\"[[:space:]]*:[[:space:]]*\"([A-Za-z0-9]+)\" ]]; then role_key=${BASH_REMATCH[1]}; fi
	if [[ "${answer}" =~ \"SecretAccessKey\"[[:space:]]*:[[:space:]]*\"([A-Za-z0-9+/=]+)\" ]]; then role_secret=${BASH_REMATCH[1]}; fi
	if [[ "${answer}" =~ \"Token\"[[:space:]]*:[[:space:]]*\"([A-Za-z0-9+/=_-]+)\" ]]; then role_token=${BASH_REMATCH[1]}; fi
	[[ -n "${role_key}" && -n "${role_secret}" && -n "${role_token}" ]] || die "the role's credentials are not in the form expected"
}

put_once() { # put_once FILE KEY HEX BASE64: one signed PUT; prints S3's answer, then its HTTP status
	local endpoint
	endpoint=$(s3_endpoint)
	printf 'user = "%s:%s"\nheader = "x-amz-security-token: %s"\n' "${role_key}" "${role_secret}" "${role_token}" |
		curl -q -sS -K - --proto "${S3_PROTO}" --noproxy '*' --connect-timeout 15 --max-time 1200 \
			--aws-sigv4 "aws:amz:${BACKUP_REGION}:s3" --header "x-amz-content-sha256: $3" \
			--header "x-amz-checksum-sha256: $4" --header 'if-none-match: *' \
			--upload-file "$1" --write-out '\n%{http_code}' "${endpoint}/$2"
}

upload() { # upload FILE KEY: up to TRIES tries; a lost connection or a busy S3 gets another
	local file=$1 key=$2 hex escaped base64 answer rc http code try
	hex=$(sha256sum "${file}")
	hex=${hex%% *}
	[[ "${hex}" =~ ^[0-9a-f]{64}$ ]] || die "could not work out the copy's SHA-256"
	escaped=$(printf '%s' "${hex}" | sed 's/../\\x&/g')
	base64=$(printf '%b' "${escaped}" | base64)
	for ((try = 1; try <= TRIES; try++)); do
		if [[ "${try}" -gt 1 ]]; then sleep "${RETRY_WAIT}"; fi
		rc=0
		answer=$(put_once "${file}" "${key}" "${hex}" "${base64}") || rc=$?
		http=${answer##*$'\n'}
		code=
		if [[ "${answer}" =~ \<Code\>([A-Za-z0-9]+)\</Code\> ]]; then code=${BASH_REMATCH[1]}; fi
		if [[ "${rc}" -ne 0 ]]; then
			say "try ${try}: curl could not finish the upload (exit ${rc})"
			continue
		fi
		case ${http} in
		200) return 0 ;;
		412)
			# The key holds this run's second and this server alone writes here: a try whose answer
			# was lost was stored, and S3 had checked its SHA-256.
			if [[ "${try}" -gt 1 ]]; then return 0; fi
			die "S3 holds ${key} already; nothing replaced"
			;;
		409 | 429 | 5??) say "try ${try}: S3 answered HTTP ${http} ${code}" ;;
		*) die "S3 refused the upload: HTTP ${http} ${code}" ;;
		esac
	done
	die "the upload failed ${TRIES} times"
}

record() { # record FILE VALUE: replace FILE through a rename, never half written
	printf '%s\n' "$2" >"$1.new"
	mv -f "$1.new" "$1"
}

main() {
	local clock epoch year month stamp at key bytes monthly=no last_monthly=
	load_config
	if [[ -z "${BACKUP_BUCKET}" ]]; then
		say "no bucket is configured in ${CONFIG}: nothing to do"
		return 0
	fi
	[[ -f "${BACKUP_DB}" ]] || die "there is no database at ${BACKUP_DB}"
	[[ -d "${BACKUP_STATE}" && -w "${BACKUP_STATE}" ]] || die "cannot write to ${BACKUP_STATE}"
	trap cleanup EXIT
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	rm -rf "${BACKUP_STATE}"/work.* # left by a run that a power cut or a kill ended; systemd runs one at a time
	check_space
	clock=$(now)
	read -r epoch year month stamp at <<<"${clock}"
	folder=$(mktemp -d "${BACKUP_STATE}/work.XXXXXX")
	copy_database "${folder}/ct.db"
	gzip -n -c "${folder}/ct.db" >"${folder}/ct.db.gz"
	rm -f "${folder}/ct.db"
	bytes=$(size "${folder}/ct.db.gz")

	key=${BACKUP_PREFIX}/${year}/${month}/ct-${stamp}.db.gz
	if [[ -f "${BACKUP_STATE}/monthly" ]]; then last_monthly=$(cat "${BACKUP_STATE}/monthly"); fi
	if [[ "${last_monthly}" != "${year}-${month}" ]]; then
		monthly=yes
		key=${BACKUP_PREFIX}/monthly/${year}/${month}/ct-${stamp}.db.gz
	fi
	read_role
	upload "${folder}/ct.db.gz" "${key}"
	if [[ "${monthly}" = yes ]]; then record "${BACKUP_STATE}/monthly" "${year}-${month}"; fi
	record "${BACKUP_STATE}/last-success" "${epoch} ${at} ${key} ${bytes}"
	say "copied the database to s3://${BACKUP_BUCKET}/${key} (${bytes} bytes, integrity check ok)"
}

# Run when executed; scripts/test/test_backup.sh sources this file.
if [[ "${BASH_SOURCE[0]}" = "$0" ]]; then main "$@"; fi
