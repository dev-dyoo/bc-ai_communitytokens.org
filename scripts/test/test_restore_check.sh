#!/bin/bash
# shellcheck disable=SC2310,SC2312 # check compares what a command printed, so a failed read shows as the wrong text
# Tests deploy/restore-check.sh against a stub aws, which serves copies from a folder and fails on
# any call that is not a read, and a stub go, whose build gives a small stand-in for ct-gateway. The
# cases: the newest copy by its time passes, wherever it sits; a copy with a wrong checksum, a
# damaged file, a broken foreign key or no gateway tables fails; so does a gateway that cannot open
# it. The private folder is gone after each, and --keep leaves the checked copy alone in it.
#
# Usage: scripts/test/test_restore_check.sh
# bash 3.2 (macOS) or later; python3, sqlite3 and curl.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-restore-test.XXXXXX")
trap 'rm -rf "${work}"' EXIT
mkdir -p "${work}/bin" "${work}/tmp"
config=${work}/backup.env
printf 'BACKUP_BUCKET=test-bucket\nBACKUP_REGION=ca-central-1\nBACKUP_PREFIX=db\nBACKUP_DB=/x\nBACKUP_STATE=/y\n' >"${config}"

cat >"${work}/bin/aws" <<'PY'
#!/usr/bin/env python3
"""Stub aws: reads of one bucket, kept in STUB_DIR/objects."""
import base64, hashlib, os, pathlib, shutil, sys

home = pathlib.Path(os.environ["STUB_DIR"])
args = sys.argv[1:]
with (home / "calls").open("a") as f:
    f.write(" ".join(args[2:4]) + "\n")
assert args[:2] == ["--region", "ca-central-1"], args


def opt(name):
    return args[args.index("--" + name) + 1]


call = " ".join(args[2:4])
if call == "sts get-caller-identity":
    print("111122223333")
    sys.exit(0)
assert opt("bucket") == "test-bucket" and opt("expected-bucket-owner") == "111122223333"
if call == "s3api list-objects-v2":
    keys = [str(p.relative_to(home / "objects")) for p in sorted((home / "objects").rglob("*")) if p.is_file()]
    print("\t".join(k for k in keys if k.startswith(opt("prefix"))) or "None")
elif call == "s3api get-object":
    assert opt("checksum-mode") == "ENABLED"
    source = home / "objects" / opt("key")
    shutil.copyfile(source, args[-1])
    digest = base64.b64encode(hashlib.sha256(source.read_bytes()).digest()).decode()
    print("AAAA" + digest[4:] if os.environ.get("STUB_FAULT") == "checksum" else digest)
else:
    print(f"stub aws: not a read: {args}", file=sys.stderr)
    sys.exit(2)
PY
cat >"${work}/bin/go" <<'SH'
#!/bin/bash
# Stub go: `go build ... -o OUT ./cmd/ct-gateway` gives the stand-in.
while [[ $# -gt 0 ]]; do
	if [[ "$1" = -o ]]; then out=$2; fi
	last=$1
	shift
done
[[ "${last}" = ./cmd/ct-gateway ]] || exit 2
cp "${STUB_DIR}/gateway.py" "${out}"
chmod 755 "${out}"
SH
cat >"${work}/gateway.py" <<'PY'
#!/usr/bin/env python3
"""Stand-in for ct-gateway serve: it changes its database, as a migration would, and answers /api/boxes."""
import http.server, os, pathlib, sqlite3, sys

args = sys.argv[1:]
opts = dict(zip(args[1::2], args[2::2]))
assert args[0] == "serve" and opts["--listen"] == "127.0.0.1:0" and opts["--internal-listen"] == "127.0.0.1:0", args
if os.environ.get("STUB_FAULT") == "gateway":
    sys.exit("ct-gateway: no such column")
db = sqlite3.connect(opts["--db"])
db.execute("CREATE TABLE migrated (x)")
db.commit()
home = pathlib.Path(os.environ["STUB_DIR"])
(home / "gateway.pid").write_text(str(os.getpid()))


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        pass

    def do_GET(self):
        ok = self.path == "/api/boxes" and self.headers["Host"] == "communitytokens.org"
        self.send_response(200 if ok else 404)
        self.end_headers()
        self.wfile.write(b"[]\n")


server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
print(f"2026/12/24 01:02:03 ct-gateway dev (dev) serving https://communitytokens.org on 127.0.0.1:{server.server_port}, internal on 127.0.0.1:1", file=sys.stderr, flush=True)
server.serve_forever()
PY
chmod 755 "${work}/bin/aws" "${work}/bin/go"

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
now=$(date +%s)
stamp() { python3 -I -c 'import sys, time; print(time.strftime("%Y/%m/ct-%Y%m%dT%H%M%SZ", time.gmtime(int(sys.argv[1]))))' "$1"; }
store() { # store KEY SQL: a copy whose database holds SQL's rows beside the gateway's tables
	local file=${work}/make.db
	rm -f "${file}"
	sqlite3 "${file}" "CREATE TABLE boxes(name TEXT PRIMARY KEY); CREATE TABLE keys(id TEXT PRIMARY KEY, box TEXT REFERENCES boxes(name)); CREATE TABLE usage(id INTEGER PRIMARY KEY, ts INTEGER); $2"
	mkdir -p "$(dirname "${work}/objects/$1")"
	gzip -n -c "${file}" >"${work}/objects/$1"
}
run() { # run FAULT [ARG...]
	local fault=$1
	shift
	rc=0
	: >"${work}/calls"
	rm -f "${work}/gateway.pid"
	env PATH="${work}/bin:${PATH}" TMPDIR="${work}/tmp" STUB_DIR="${work}" STUB_FAULT="${fault}" \
		"${root}/deploy/restore-check.sh" --config "${config}" "$@" >"${work}/out" 2>&1 || rc=$?
}
tidy() { # tidy NAME: the private folder is gone and the gateway has stopped
	check "$1: the private folder is gone" "" "$(ls -A "${work}/tmp")"
	if [[ -f "${work}/gateway.pid" ]] && kill -0 "$(cat "${work}/gateway.pid")" 2>/dev/null; then
		fail "$1: the gateway has stopped"
	else
		pass "$1: the gateway has stopped"
	fi
}

mkdir -p "${work}/objects"
run ''
check "an empty bucket fails" 1 "${rc}"
says "an empty bucket says so" "no copy"

old=db/monthly/$(stamp "$((now - 90000))").db.gz
new=db/$(stamp "$((now - 7300))").db.gz
store "${old}" "INSERT INTO boxes VALUES ('old');"
store "${new}" "INSERT INTO boxes VALUES ('a'),('b'); INSERT INTO usage(ts) VALUES ($((now - 11000)));"
mkdir -p "${work}/objects/db/9999/01"
printf 'x' >"${work}/objects/db/9999/01/notes.txt"
run ''
check "a good copy passes" 0 "${rc}"
says "the newest copy by its time is the one checked" "${new}"
says "the rows are counted" "boxes: 2"
says "the newest call's age is given" "newest call: 3 hours before now"
says "the gateway opened it" "ct-gateway opened the copy"
check "every call to aws is a read" "s3api get-object;s3api list-objects-v2;sts get-caller-identity;" "$(sort -u "${work}/calls" | tr '\n' ';')"
if grep -q WARNING "${work}/out"; then fail "a fresh copy gets no warning"; else pass "a fresh copy gets no warning"; fi
tidy "a good copy"

run '' --keep "${work}/kept"
check "--keep passes" 0 "${rc}"
check "--keep leaves the copy alone in its folder" "ct.db" "$(ls -A "${work}/kept")"
check "the kept copy is as it was before the gateway opened it" "" "$(sqlite3 "${work}/kept/ct.db" "SELECT name FROM sqlite_master WHERE name = 'migrated'")"
check "the kept copy is private" "drwx------ -rw-------" "$(find "${work}/kept" -maxdepth 0 -exec ls -ld {} \; | cut -c1-10) $(find "${work}/kept/ct.db" -exec ls -l {} \; | cut -c1-10)"
run '' --keep "${work}/kept"
check "--keep refuses a folder that exists" 1 "${rc}"

run '' --key "${old}"
check "--key checks an older copy" 0 "${rc}"
says "--key names it" "${old}"
run '' --key ../../etc/passwd
check "--key takes only a copy's key" 1 "${rc}"

run checksum
check "a wrong checksum fails" 1 "${rc}"
says "a wrong checksum says so" "SHA-256"
tidy "a wrong checksum"

run gateway
check "a gateway that cannot open the copy fails" 1 "${rc}"
says "the gateway's own words are shown" "no such column"
tidy "a gateway that cannot open the copy"

bad=db/$(stamp "$((now - 3600))").db.gz
store "${bad}" "INSERT INTO keys VALUES ('k','gone');"
run ''
check "a broken foreign key fails" 1 "${rc}"
says "a broken foreign key says so" "foreign key"
tidy "a broken foreign key"

python3 -I - "${work}/make.db" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
db.execute("DELETE FROM keys")
db.execute("CREATE INDEX usage_ts ON usage(ts)")
db.executemany("INSERT INTO usage(ts) VALUES (?)", [(i,) for i in range(5000)])
db.commit()
root = db.execute("SELECT rootpage FROM sqlite_master WHERE name = 'usage_ts'").fetchone()[0]
size = db.execute("PRAGMA page_size").fetchone()[0]
db.close()
with open(sys.argv[1], "r+b") as f:
    f.seek((root - 1) * size)
    f.write(b"\xff" * 400)
PY
gzip -n -c "${work}/make.db" >"${work}/objects/${bad}"
run ''
check "a damaged database fails" 1 "${rc}"
says "a damaged database says so" "integrity check"

printf 'junk' >"${work}/objects/${bad}"
run ''
check "a file that is not gzip fails" 1 "${rc}"
tidy "a file that is not gzip"

rm "${work}/make.db"
sqlite3 "${work}/make.db" "CREATE TABLE other(x);"
gzip -n -c "${work}/make.db" >"${work}/objects/${bad}"
run ''
check "a database without the gateway's tables fails" 1 "${rc}"

rm -r "${work}/objects"
store "db/$(stamp "$((now - 200000))").db.gz" "INSERT INTO boxes VALUES ('a');"
run ''
check "an old copy still passes" 0 "${rc}"
says "an old copy gets a warning" "WARNING: this copy is 55 hours old"
says "a ledger without calls says so" "newest call: none"

printf 'BACKUP_BUCKET=\nBACKUP_REGION=ca-central-1\nBACKUP_PREFIX=db\n' >"${config}"
run ''
check "a config without a bucket fails" 1 "${rc}"
check "a config without a bucket calls nothing" "" "$(cat "${work}/calls")"

# --target names another gateway's config, from a copy of deploy/ whose file has no bucket yet.
cp -R "${root}/deploy" "${work}/deploy"
printf 'BACKUP_BUCKET=\nBACKUP_REGION=eu-central-1\nBACKUP_PREFIX=db\n' >"${work}/deploy/aws/frankfurt.backup.env"
: >"${work}/calls"
target_run() { # target_run WANT ARG...: restore-check.sh ARG... stops before it calls aws, and says WANT
	local want=$1
	shift
	rc=0
	env PATH="${work}/bin:${PATH}" STUB_DIR="${work}" "${work}/deploy/restore-check.sh" "$@" >"${work}/out" 2>&1 || rc=$?
	says "$*: ${want}" "${want}"
	check "$*: stops before a call to aws" "1 " "${rc} $(cat "${work}/calls")"
}
target_run "frankfurt.backup.env names no bucket" --target frankfurt
target_run "there is no" --target atlantis
target_run "belongs to the hub" --target vancouver
target_run "leave out --config" --target frankfurt --config /dev/null
target_run "--target needs a value" --target

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
