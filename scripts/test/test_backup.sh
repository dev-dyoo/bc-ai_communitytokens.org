#!/bin/bash
# shellcheck disable=SC2310,SC2312 # check compares what a command printed, so a failed read shows as the wrong text
# Tests deploy/ct-backup.sh, the nightly copy of a gateway's database to S3, with real sqlite3, gzip
# and curl against a loopback stand-in for the metadata address and S3 (fake_s3.py), which checks
# the request's signature and checksums for itself. Stubs on PATH record curl's arguments and
# environment, and make an integrity check fail or a disk look full.
#
# Each case checks the exit status, what was stored, what the run said, that the working copy is
# gone, and that the credentials are in no argument, no environment, no output and no file.
#
# Usage: scripts/test/test_backup.sh
# bash 3.2 (macOS) or later; python3, sqlite3 and curl.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-backup-test.XXXXXX")
server_pid=
cleanup() {
	if [[ -n "${server_pid}" ]]; then kill "${server_pid}" 2>/dev/null || true; fi
	rm -rf "${work}"
}
trap cleanup EXIT

s3=${work}/s3
bin=${work}/bin
state=${work}/state
db=${work}/live/ct.db
config=${work}/backup.env
mkdir -p "${s3}" "${bin}" "${work}/live"
real_curl=$(command -v curl)
real_sqlite3=$(command -v sqlite3)

passed=0
failed=0
pass() {
	printf 'ok    %s\n' "$1"
	passed=$((passed + 1))
}
fail() {
	printf 'FAIL  %s\n' "$1"
	if [[ -f "${work}/out" ]]; then sed 's/^/      /' "${work}/out"; fi
	failed=$((failed + 1))
}
check() { # check NAME WANT GOT
	if [[ "$3" = "$2" ]]; then pass "$1"; else fail "$1: got '$3', want '$2'"; fi
}

printf 'ok\n' >"${s3}/mode"
python3 -I "${root}/scripts/test/fake_s3.py" "${s3}" 2>"${work}/server.err" &
server_pid=$!
disown
for _ in $(seq 100); do
	if [[ -f "${s3}/port" ]]; then break; fi
	sleep 0.1
done
port=$(cat "${s3}/port")

cat >"${bin}/curl" <<SH
#!/bin/bash
{ printf '%s\n' "\$@"; env; } >>"${work}/curl.args"
exec "${real_curl}" "\$@"
SH
cat >"${bin}/sqlite3" <<SH
#!/bin/bash
if [[ -n "\${BAD_CHECK:-}" && "\$*" = *integrity_check* ]]; then
	echo "row 3 missing from index usage_ts"
	exit 0
fi
exec "${real_sqlite3}" "\$@"
SH
cat >"${bin}/df" <<'SH'
#!/bin/bash
printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/x 100 1 %s 1%% /\n' "${FREE_KB:-99999999}"
SH
chmod 755 "${bin}/curl" "${bin}/sqlite3" "${bin}/df"

# run.sh sources ct-backup.sh, points it at the stand-in and the clock at NOW, and runs it.
cat >"${work}/run.sh" <<'SH'
#!/bin/bash
source "$1"
CONFIG=$2
METADATA=http://127.0.0.1:$3
S3_PROTO='=http'
RETRY_WAIT=0
s3_endpoint() { printf 'http://127.0.0.1:%s\n' "${port}"; }
port=$3
now() { printf '%s\n' "${NOW}"; }
main
SH

configure() { # configure BUCKET
	printf '# a comment\nBACKUP_BUCKET=%s\nBACKUP_REGION=ca-central-1\nBACKUP_PREFIX=db\nBACKUP_DB=%s\nBACKUP_STATE=%s\n' \
		"$1" "${db}" "${state}" >"${config}"
}
reset() { # reset MODE: an empty bucket and state folder
	printf '%s\n' "$1" >"${s3}/mode"
	rm -rf "${s3}/objects" "${s3}/puts" "${state}" "${work}/curl.args"
	mkdir -p "${state}"
	: >"${work}/curl.args"
}
NOW='1798104000 2026 12 20261224T092000Z 2026-12-24T09:20:00Z'
run() { # run [NAME=VALUE...]: one backup; its status goes to rc and its output to ${work}/out
	rc=0
	env PATH="${bin}:${PATH}" NOW="${NOW}" "$@" bash "${work}/run.sh" "${root}/deploy/ct-backup.sh" "${config}" "${port}" \
		>"${work}/out" 2>&1 || rc=$?
}
objects() { (cd "${s3}" && find objects -type f 2>/dev/null | sort | tr '\n' ' '); }
says() { # says NAME TEXT
	if grep -Fq -- "$2" "${work}/out"; then pass "$1"; else fail "$1: the output lacks '$2'"; fi
}
clean() { # clean NAME: the working copy is gone and the credentials leaked nowhere
	local left leaks=0 secret
	left=$(find "${state}" -mindepth 1 ! -name last-success ! -name monthly)
	check "$1: the working copy is gone" "" "${left}"
	while read -r secret; do
		if grep -RFq -- "${secret}" "${work}/out" "${work}/curl.args" "${state}"; then leaks=$((leaks + 1)); fi
	done <"${s3}/creds"
	check "$1: the credentials are in no argument, environment, output or file" 0 "${leaks}"
}

# A database in WAL mode with rows that a connection still holds in the write-ahead log, as the
# gateway's is while it serves.
"${real_sqlite3}" "${db}" "PRAGMA journal_mode=WAL; CREATE TABLE usage(id INTEGER PRIMARY KEY, ts INTEGER); INSERT INTO usage(ts) VALUES (1),(2);" >/dev/null
mkfifo "${work}/hold"
"${real_sqlite3}" "${db}" <"${work}/hold" >/dev/null &
exec 8>"${work}/hold"
printf 'INSERT INTO usage(ts) VALUES (3);\n' >&8
for _ in $(seq 50); do
	rows=$("${real_sqlite3}" "${db}" 'SELECT COUNT(*) FROM usage;')
	if [[ "${rows}" = 3 ]]; then break; fi
	sleep 0.1
done

configure test-bucket

# The first copy of a month goes under monthly/, which the bucket keeps for longer.
reset ok
mkdir "${state}/work.left" # what a run that lost its power leaves behind
printf 'old\n' >"${state}/work.left/copy.db"
run
check "a run succeeds" 0 "${rc}"
check "the first copy of a month is the monthly one" "objects/db/monthly/2026/12/ct-20261224T092000Z.db.gz " "$(objects)"
gzip -dc "${s3}/objects/db/monthly/2026/12/ct-20261224T092000Z.db.gz" >"${work}/restored.db" || true
check "the stored copy holds every row, those in the write-ahead log too" 3 \
	"$("${real_sqlite3}" "${work}/restored.db" 'SELECT COUNT(*) FROM usage;' 2>&1)"
bytes=$(find "${s3}/objects/db/monthly" -type f -exec cat {} + | wc -c | tr -d " ")
check "the success is recorded" \
	"1798104000 2026-12-24T09:20:00Z db/monthly/2026/12/ct-20261224T092000Z.db.gz ${bytes}" "$(cat "${state}/last-success" 2>/dev/null)"
clean "a run"
NOW='1798190400 2026 12 20261225T092000Z 2026-12-25T09:20:00Z'
run
check "the month's later copies are daily ones" \
	"objects/db/2026/12/ct-20261225T092000Z.db.gz objects/db/monthly/2026/12/ct-20261224T092000Z.db.gz " "$(objects)"
NOW='1798795200 2027 01 20270101T092000Z 2027-01-01T09:20:00Z'
run
if [[ -f "${s3}/objects/db/monthly/2027/01/ct-20270101T092000Z.db.gz" ]]; then
	pass "the next month's first copy is monthly again"
else
	fail "the next month's first copy is monthly again"
fi

reset ok
run BAD_CHECK=1
check "a copy that fails its integrity check fails the run" 1 "${rc}"
check "a copy that fails its integrity check is not uploaded" "" "$(objects)"
says "the failure names the integrity check" "integrity check"
clean "a failed integrity check"

reset refuse
run
check "a refused upload fails the run" 1 "${rc}"
check "a refused upload is tried once" 1 "$(wc -l <"${s3}/puts" | tr -d ' ')"
says "the failure gives S3's code" "HTTP 403 AccessDenied"
check "a refused upload records no success" "" "$(cat "${state}/last-success" 2>/dev/null)"
check "a refused upload leaves the month's first copy to a later run" "" "$(cat "${state}/monthly" 2>/dev/null)"
clean "a refused upload"

reset busy
run
check "a busy S3 is tried again" "0 2" "${rc} $(wc -l <"${s3}/puts" | tr -d ' ')"
clean "a busy S3"

reset lost
run
check "an upload whose answer is lost counts once S3 says it holds the key" 0 "${rc}"
clean "a lost answer"

reset norole
run
check "a server without a role fails the run" 1 "${rc}"
says "the failure names the role" "no instance role"
clean "no role"

reset ok
run FREE_KB=1
check "a full disk fails the run" 1 "${rc}"
says "the failure names the disk" "free disk"
check "a full disk uploads nothing" "" "$(objects)"
clean "a full disk"

reset ok
mv "${db}" "${db}.away"
run
check "a missing database fails the run" 1 "${rc}"
if [[ -e "${db}" ]]; then fail "a missing database is not made"; else pass "a missing database is not made"; fi
mv "${db}.away" "${db}"

reset ok
configure ''
run
check "no bucket configured is a success" 0 "${rc}"
says "no bucket configured says so" "no bucket is configured"
check "no bucket configured calls nothing" "" "$(cat "${work}/curl.args")"
clean "no bucket"

reset ok
configure 'Bad_Bucket/../x'
run
check "a bucket name S3 does not allow fails the run" 1 "${rc}"
check "a bucket name S3 does not allow calls nothing" "" "$(cat "${work}/curl.args")"

exec 8>&-
printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
