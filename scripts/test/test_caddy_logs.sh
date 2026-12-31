#!/bin/bash
# Tests deploy/Caddyfile with a local Caddy: the whole file validates and is formatted, and its
# global log block filters every logger while keeping them all. A local site proxies a request that
# carries every secret header and a `code` query parameter to two upstreams: a closed port (a proxy
# error, logged by http.log.error) and a backend that breaks off a streamed answer (logged by
# http.handlers.reverse_proxy, "aborting with incomplete response"). With the block, no line holds a
# secret value or a secret header name, other headers and query parameters stay, and ordinary lines
# such as "serving initial configuration" still appear; without it (the control), the secrets
# appear, which shows this test can see them. The copy deploy.sh makes for another gateway validates
# too, and names that gateway's hosts alone.
#
# Usage: scripts/test/test_caddy_logs.sh   (CADDY=/path/to/caddy names another binary)
# Caddy v2.11.9, the version deploy/remote.sh installs, from scripts/tools.lock through
# scripts/tools.sh, which checks its SHA-256. bash 3.2 (macOS) or later.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
caddy=${CADDY:-}
if [[ -z "${caddy}" ]]; then caddy=$("${root}/scripts/tools.sh" path caddy) || exit 2; fi
if [[ ! -x "${caddy}" ]]; then
	echo "test_caddy_logs.sh: ${caddy} is not an executable Caddy v2.11.9" >&2
	exit 2
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-caddy-test.XXXXXX")
caddy_pid=
cleanup() {
	if [[ -n "${caddy_pid}" ]]; then
		kill "${caddy_pid}" 2>/dev/null || true
		wait "${caddy_pid}" 2>/dev/null || true
	fi
	rm -rf "${work}"
}
trap cleanup EXIT
export HOME=${work} XDG_DATA_HOME=${work}/data XDG_CONFIG_HOME=${work}/config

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
expect() { # expect NAME COMMAND...: pass when COMMAND succeeds
	local name=$1
	shift
	if "$@"; then pass "${name}"; else fail "${name}"; fi
}

version=$("${caddy}" version)
printf 'caddy %s\n' "${version%% *}"

validates() { # validates FILE
	if "${caddy}" validate --config "$1" --adapter caddyfile >"${work}/validate.log" 2>&1; then return 0; fi
	cat "${work}/validate.log"
	return 1
}
formatted() { # formatted FILE
	local out file
	out=$("${caddy}" fmt "$1")
	file=$(cat "$1")
	[[ "${out}" = "${file}" ]]
}
expect "deploy/Caddyfile validates" validates "${root}/deploy/Caddyfile"
expect "deploy/Caddyfile is formatted as caddy fmt formats it" formatted "${root}/deploy/Caddyfile"

# The copy another gateway gets, as deploy.sh --target fills it in (ADR 0062).
mkdir "${work}/region"
bash -s "${root}" "${work}/region" <<'SH'
source "$1/deploy/deploy.sh" # functions only: deploy.sh runs main when executed
ctl=$2
load_target frankfurt "$1/deploy/aws"
render_config
SH
region=${work}/region/config/Caddyfile
region_hosts() {
	local adapted hosts
	adapted=$("${caddy}" adapt --config "${region}" --adapter caddyfile 2>/dev/null) || return 1
	hosts=$(python3 -I -c 'import json, sys
servers = json.load(sys.stdin)["apps"]["http"]["servers"].values()
matches = [m for s in servers for r in s["routes"] for m in r.get("match", [])]
print(" ".join(sorted({h for m in matches for h in m.get("host", [])})))' <<<"${adapted}")
	[[ "${hosts}" = "frankfurt.communitytokens.org www.frankfurt.communitytokens.org" ]]
}
expect "Frankfurt's copy validates" validates "${region}"
expect "Frankfurt's copy is formatted" formatted "${region}"
expect "Frankfurt's copy names Frankfurt's hosts alone" region_hosts

# The adapted JSON: the filter is on the default log, and no include list narrows it.
adapted=$("${caddy}" adapt --config "${root}/deploy/Caddyfile" --adapter caddyfile 2>/dev/null)
default_log() {
	python3 -I -c 'import json, sys
d = json.load(sys.stdin).get("logging", {}).get("logs", {}).get("default", {})
print("format", d.get("encoder", {}).get("format"), "include", d.get("include"), "exclude", d.get("exclude"))
sys.exit(0 if d.get("encoder", {}).get("format") == "filter" and not d.get("include") else 1)' <<<"${adapted}"
}
expect "the default log uses the filter and includes every logger" default_log

server_limits() {
	python3 -I -c 'import json, sys
servers = list(json.load(sys.stdin)["apps"]["http"]["servers"].values())
assert servers, "no http servers"
for s in servers:
    assert s.get("read_header_timeout") == 30_000_000_000, s
    assert s.get("idle_timeout") == 120_000_000_000, s
    assert s.get("max_header_bytes") == 65536, s
    assert s.get("protocols") == ["h1", "h2"], s
' <<<"${adapted}"
}
expect "deploy/Caddyfile sets read_header 30s, idle 120s and max_header_size 64KiB" server_limits

# Optional trusted-proxies and edge-proxy drop-ins adapt cleanly with the hardened servers block.
edge_dropin() {
	local dir=${work}/edge-dropin out
	mkdir -p "${dir}"
	printf 'trusted_proxies static 172.31.0.0/16\n' >"${dir}/trusted-proxies.conf"
	cat >"${dir}/edge-proxy.conf" <<'EOF'
http://:8088 {
	@www host www.communitytokens.org
	redir @www https://communitytokens.org{uri} permanent
	reverse_proxy 127.0.0.1:8080 {
		flush_interval -1
	}
}
EOF
	# Copies that an editor or a careful person leaves beside a file are not read.
	printf 'trusted_proxies static 10.0.0.0/8\n' >"${dir}/trusted-proxies.conf.old"
	cp "${dir}/edge-proxy.conf" "${dir}/edge-proxy.conf.bak"
	sed -e "s|/etc/caddy/|${dir}/|" "${root}/deploy/Caddyfile" >"${dir}/Caddyfile"
	out=$("${caddy}" adapt --config "${dir}/Caddyfile" --adapter caddyfile 2>/dev/null) || return 1
	python3 -I -c 'import json, sys
servers = json.load(sys.stdin)["apps"]["http"]["servers"].values()
edge = [s for s in servers if ":8088" in s.get("listen", [])]
assert len(edge) == 1, edge
assert edge[0].get("trusted_proxies", {}).get("ranges") == ["172.31.0.0/16"], edge[0]
assert edge[0].get("max_header_bytes") == 65536, edge[0]
assert edge[0].get("read_header_timeout") == 30_000_000_000, edge[0]
# Longer than the 600 s for which the load balancer keeps a connection that waits.
assert edge[0].get("idle_timeout") == 660_000_000_000, edge[0]
public = [s for s in servers if ":443" in s.get("listen", [])]
assert public and all(s.get("trusted_proxies", {}).get("ranges") == ["172.31.0.0/16"] for s in public), public
' <<<"${out}"
}
expect "optional trusted-proxies and edge-proxy drop-ins inherit the server's limits, and leftover copies beside them are not read" edge_dropin

# The global log block, as deploy/Caddyfile writes it: from "\tlog {" to the next "\t}".
block=$(awk '/^\tlog \{$/ { on = 1 } on { print } on && /^\t\}$/ { exit }' "${root}/deploy/Caddyfile")
expect "deploy/Caddyfile has a global log block" test -n "${block}"

free_port() { python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; }

# An upstream that answers 200 with a streamed body, then breaks off, as a gateway restart or a box
# going offline mid-answer does. It prints its port.
cat >"${work}/abort.py" <<'PY'
import socket, sys, threading
s = socket.socket()
s.bind(("127.0.0.1", 0))
s.listen(8)
print(s.getsockname()[1], flush=True)
def serve(c):
    try:
        c.recv(65536)
        c.sendall(b"HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n")
    finally:
        c.close()
while True:
    conn, _ = s.accept()
    threading.Thread(target=serve, args=(conn,), daemon=True).start()
PY

# Each value is unique, so finding it anywhere in the log means it leaked.
browser_secret=cts_browserSECRETk7q2mzx4
redeem_secret=cts_redeemSECRETvbn6p5jw
bearer=ctk_bearerSECRET0ra9hcd3
enroll_code=enrollcodeSECRETtx8ue2
query_code=querycodeSECRETw4lm9s
secrets="${browser_secret} ${redeem_secret} ${bearer} ${enroll_code} ${query_code}"

entry= # the logged lines for the request with the secrets
logfile=
backend_pid=
# run_case NAME BLOCK UPSTREAM: Caddy with BLOCK in its global options, proxying to UPSTREAM (closed:
# a closed port, 502; abort: the breaking backend, 200 then a cut body); sends one request with
# every secret and sets entry and logfile.
run_case() {
	local name=$1 log_block=$2 upstream=$3 port upstream_port code want
	port=$(free_port)
	if [[ "${upstream}" = abort ]]; then
		python3 -I "${work}/abort.py" >"${work}/${name}.port" &
		backend_pid=$!
		for _ in $(seq 50); do
			if [[ -s "${work}/${name}.port" ]]; then break; fi
			sleep 0.1
		done
		upstream_port=$(cat "${work}/${name}.port")
		want=200
	else
		upstream_port=$(free_port)
		want=502
	fi
	logfile=${work}/${name}.log
	cat >"${work}/${name}.Caddyfile" <<EOF
{
	admin off
	auto_https off
${log_block}
}

http://127.0.0.1:${port} {
	reverse_proxy 127.0.0.1:${upstream_port} {
		flush_interval -1
	}
}
EOF
	"${caddy}" run --config "${work}/${name}.Caddyfile" --adapter caddyfile >"${logfile}" 2>&1 &
	caddy_pid=$!
	code=
	for _ in $(seq 50); do
		code=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${port}/ready" || true)
		if [[ "${code}" = "${want}" ]]; then break; fi
		sleep 0.1
	done
	code=$(curl -s -o /dev/null -w '%{http_code}' \
		-H "X-Browser-Secret: ${browser_secret}" -H "X-Redeem-Secret: ${redeem_secret}" \
		-H "Authorization: Bearer ${bearer}" -H "X-Enroll-Code: ${enroll_code}" -H "X-Visible: kept-header" -H "Cookie: __Host-desk=${bearer}" \
		"http://127.0.0.1:${port}/v1/chat/completions?code=${query_code}&box=kept-param" || true)
	sleep 0.5
	kill "${caddy_pid}"
	wait "${caddy_pid}" 2>/dev/null || true
	caddy_pid=
	if [[ -n "${backend_pid}" ]]; then
		kill "${backend_pid}" 2>/dev/null || true
		wait "${backend_pid}" 2>/dev/null || true
		backend_pid=
	fi
	expect "${name}: the request gets ${want}" test "${code}" = "${want}"
	entry=$(grep -F 'kept-param' "${logfile}" || true)
}

leaked() { # leaked: names each secret value found anywhere in the log; prints nothing when none is
	local s
	for s in ${secrets}; do
		if grep -Fq -- "${s}" "${logfile}"; then printf '%s ' "${s}"; fi
	done
}
leaks() { # succeeds when a secret reached the log
	local found
	found=$(leaked)
	if [[ -n "${found}" ]]; then printf '      found %s\n' "${found}"; fi
	[[ -n "${found}" ]]
}
no_leaks() { # succeeds when no secret reached the log
	local found
	found=$(leaked)
	if [[ -n "${found}" ]]; then printf '      leaked %s\n' "${found}"; fi
	[[ -z "${found}" ]]
}
names_absent() { # no line of the log names a secret header
	local h
	for h in X-Browser-Secret X-Redeem-Secret Authorization X-Enroll-Code Cookie; do
		if grep -Fq -- "\"${h}\"" "${logfile}"; then
			printf '      header %s is in the log\n' "${h}"
			return 1
		fi
	done
}
contains() { grep -Fq -- "$1" <<<"${entry}"; }
logged() { grep -Fq -- "$1" "${logfile}"; }
loggers() { grep -o '"logger":"[^"]*"' "${logfile}" | sort -u | tr '\n' ' '; }

run_case closed "${block}" closed
expect "closed: http.log.error records the request" contains '"logger":"http.log.error"'
expect "closed: no secret value in any line" no_leaks
expect "closed: no secret header name in any line" names_absent
expect "closed: other headers stay (X-Visible)" contains 'kept-header'
expect "closed: other query parameters stay (box=kept-param)" contains 'box=kept-param'
expect "closed: ordinary lines stay (serving initial configuration)" logged 'serving initial configuration'
names=$(loggers)
printf '      loggers: %s\n      the entry: %s\n' "${names}" "${entry}"

run_case abort "${block}" abort
expect "abort: reverse_proxy records the broken stream" contains 'aborting with incomplete response'
expect "abort: no secret value in any line" no_leaks
expect "abort: no secret header name in any line" names_absent
expect "abort: other headers stay (X-Visible)" contains 'kept-header'
expect "abort: other query parameters stay (box=kept-param)" contains 'box=kept-param'
expect "abort: ordinary lines stay (serving initial configuration)" logged 'serving initial configuration'
names=$(loggers)
printf '      loggers: %s\n      the entry: %s\n' "${names}" "${entry}"

run_case closed-control "" closed
expect "control, closed upstream (no log block): the secrets reach the log" leaks
run_case abort-control "" abort
expect "control, broken stream (no log block): the secrets reach the log" leaks

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
