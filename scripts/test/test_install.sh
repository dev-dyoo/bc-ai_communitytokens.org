#!/bin/bash
# Tests deploy/install.sh as a producer runs it, `curl -fsSL <server>/install.sh | sh -s -- CODE`,
# against a local ct-gateway serving --dl with stand-in agents (shell scripts that log their
# arguments) and an install.sh stamped by scripts/stamp-install.sh, as scripts/build.sh ships it.
# Covers: the right download for each platform, under sh, dash and bash --posix; a tampered
# download, alone or with SHA256SUMS changed to match, or cut short (checksum mismatch: exit
# non-zero, nothing run, nothing installed); the version and commit it prints; a download from the
# release URL it names; an unstamped copy refused; unsupported platforms; a missing or malformed
# code; no checksum tool; a script cut short; refused CT_SERVER values; the values stamp-install.sh
# refuses; --update, held to the same checks; and the command a gateway other than
# communitytokens.org prints, run as it is pasted. The code never appears in the script's output.
#
# Usage: scripts/test/test_install.sh
# bash 3.2 (macOS) or later; needs go, curl, shasum, and dash when it is installed.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-install-test.XXXXXX")
gateway_pid=
region_pid=
cleanup() {
	if [[ -n "${region_pid}" ]]; then
		kill "${region_pid}" 2>/dev/null || true
		wait "${region_pid}" 2>/dev/null || true
	fi
	if [[ -n "${gateway_pid}" ]]; then
		kill "${gateway_pid}" 2>/dev/null || true
		wait "${gateway_pid}" 2>/dev/null || true
	fi
	rm -rf "${work}"
}
trap cleanup EXIT

passed=0
failed=0
pass() {
	printf 'ok    %s\n' "$1"
	passed=$((passed + 1))
}
fail() {
	printf 'FAIL  %s\n' "$1"
	failed=$((failed + 1))
	if [[ -s "${work}/out" ]]; then sed 's/^/      | /' "${work}/out"; fi
}
expect() { # expect NAME COMMAND...: pass when COMMAND succeeds
	local name=$1
	shift
	if "$@"; then pass "${name}"; else fail "${name}"; fi
}

code=k7q2mzx4testcode3vbn6p5jw0ra9hcd # a stand-in enrollment code
agentlog=${work}/agent.log
dl=${work}/dl
platforms="darwin-arm64 darwin-amd64 linux-arm64 linux-amd64"

# The gateway, serving --dl on a free port it picks itself.
(cd "${root}" && go build -o "${work}/ct-gateway" ./cmd/ct-gateway)
mkdir -p "${dl}"
"${work}/ct-gateway" serve --db "${work}/ct.db" --listen 127.0.0.1:0 --internal-listen 127.0.0.1:0 \
	--dl "${dl}" 2>"${work}/gateway.log" &
gateway_pid=$!
port=
for _ in $(seq 50); do
	port=$(sed -n 's/.* on 127\.0\.0\.1:\([0-9][0-9]*\), internal on .*/\1/p' "${work}/gateway.log")
	if [[ -n "${port}" ]]; then break; fi
	sleep 0.1
done
if [[ -z "${port}" ]]; then
	cat "${work}/gateway.log"
	echo "the gateway did not start" >&2
	exit 1
fi
base=http://127.0.0.1:${port}

standin() { # standin PLATFORM: an agent that logs "PLATFORM ARGS..." to CT_TEST_LOG
	# shellcheck disable=SC2016 # $* and $CT_TEST_LOG belong to the stand-in script
	printf '#!/bin/sh\nprintf "%%s %%s\\n" %s "$*" >>"$CT_TEST_LOG"\n' "$1"
}
version=9.8.7
commit=abc1234
carried=${work}/carried # the checksums the stamped install.sh carries, as it installs them
stage() { # stage [URL]: the download folder as deploy.sh fills it: agents, install.sh, SHA256SUMS
	local p
	rm -rf "${dl}"
	mkdir "${dl}"
	for p in ${platforms}; do standin "${p}" >"${dl}/ct-agent-${p}"; done
	"${root}/scripts/stamp-install.sh" "${dl}" "${version}" "${commit}" "${1:-}" >"${dl}/install.sh"
	(cd "${dl}" && shasum -a 256 ct-agent-darwin-amd64 ct-agent-darwin-arm64 ct-agent-linux-amd64 ct-agent-linux-arm64 >"${carried}")
	(cd "${dl}" && shasum -a 256 ct-agent-* install.sh >SHA256SUMS)
}

# Fakes for uname and sysctl, read from FAKE_UNAME_S, FAKE_UNAME_M and FAKE_TRANSLATED.
shim=${work}/shim
mkdir -p "${shim}"
cat >"${shim}/uname" <<'SH'
#!/bin/sh
case "$1" in
-s) printf '%s\n' "$FAKE_UNAME_S" ;;
-m) printf '%s\n' "$FAKE_UNAME_M" ;;
*) exec /usr/bin/uname "$@" ;;
esac
SH
cat >"${shim}/sysctl" <<'SH'
#!/bin/sh
[ -n "${FAKE_TRANSLATED:-}" ] || exit 1
printf '%s\n' "$FAKE_TRANSLATED"
SH
chmod +x "${shim}/uname" "${shim}/sysctl"

# A PATH holding only what install.sh needs, with or without each checksum tool.
minimal_path() { # minimal_path DIR TOOL...: DIR with links to the tools install.sh uses, plus TOOL...
	local dir=$1 tool found
	shift
	mkdir -p "${dir}"
	for tool in uname sysctl mkdir mktemp curl awk chmod mv rm "$@"; do
		found=$(PATH=/usr/bin:/bin:/usr/sbin:/sbin command -v "${tool}" || true)
		if [[ -n "${found}" ]]; then ln -sf "${found}" "${dir}/${tool}"; fi
	done
}
minimal_path "${work}/path-none"
minimal_path "${work}/path-sha256sum" sha256sum
minimal_path "${work}/path-shasum" shasum

status=0
# run_install HOME SHELL [VAR=VALUE...] -- [ARG...]: pipe install.sh from the gateway into SHELL (a
# command line such as "bash --posix") with the variables set, as a producer's terminal does.
# Sets status; the output is in ${work}/out and the stand-in's log in ${agentlog}.
run_install() {
	local home=$1 shell=$2
	local -a shellcmd vars
	shift 2
	read -r -a shellcmd <<<"${shell}"
	vars=("HOME=${home}" "CT_SERVER=${base}" "CT_TEST_LOG=${agentlog}")
	while [[ $# -gt 0 && "$1" != -- ]]; do
		vars+=("$1")
		shift
	done
	shift
	: >"${agentlog}"
	set +e
	curl -fsS "${base}/install.sh" | env "${vars[@]}" "${shellcmd[@]}" -s -- "$@" >"${work}/out" 2>&1
	status=$?
	set -e
}
n=0
newhome() { # a fresh home folder, path in $home
	n=$((n + 1))
	home=${work}/home-${n}
	mkdir -p "${home}"
}

ran() { # ran LINE...: the stand-in logged exactly these lines
	local want got
	want=$(printf '%s\n' "$@")
	got=$(cat "${agentlog}")
	[[ "${got}" = "${want}" ]]
}
installed() { # installed PLATFORM: ~/.communitytokens/bin/ct-agent is that stand-in, mode 0755
	local bin=${home}/.communitytokens/bin
	local mode
	mode=$(stat -c %a "${bin}/ct-agent" 2>/dev/null || stat -f %Lp "${bin}/ct-agent")
	cmp -s "${bin}/ct-agent" "${dl}/ct-agent-$1" && [[ "${mode}" = 755 ]] && cmp -s "${bin}/SHA256SUMS" "${carried}"
}
no_leftovers() {
	local left
	left=$(find "${home}/.communitytokens" -name '.download.*' 2>/dev/null)
	[[ -z "${left}" ]]
}
said() { grep -Fq -- "$1" "${work}/out"; }
code_unseen() { ! grep -Fq -- "${code}" "${work}/out"; }
failed_with() { # failed_with MESSAGE: exit non-zero and MESSAGE in the output
	[[ "${status}" -ne 0 ]] || return 1
	said "$1"
}
untouched() { # nothing downloaded, nothing run, and no command from a code ran
	[[ ! -e "${home}/.communitytokens" && ! -s "${agentlog}" && ! -e "${work}/pwned" ]]
}
kept_out() { # nothing run, no agent installed, no download folder left
	[[ ! -s "${agentlog}" && ! -e "${home}/.communitytokens/bin/ct-agent" ]] || return 1
	no_leftovers
}
failed_kept_out() {
	[[ "${status}" -ne 0 ]] || return 1
	kept_out
}

stage

for shell in /bin/sh /bin/dash "/bin/bash --posix"; do
	if [[ ! -x "${shell%% *}" ]]; then
		fail "${shell} is not installed"
		continue
	fi
	newhome
	run_install "${home}" "${shell}" "PATH=${shim}:${PATH}" FAKE_UNAME_S=Darwin FAKE_UNAME_M=arm64 -- "${code}"
	expect "${shell}: exits 0" test "${status}" -eq 0
	expect "${shell}: enrolls with the code and the server, then runs" \
		ran "darwin-arm64 enroll ${code} --server ${base}" "darwin-arm64 run"
	expect "${shell}: installs the checked agent, mode 0755, and the checksums it carries" installed darwin-arm64
	expect "${shell}: leaves no download folder" no_leftovers
	expect "${shell}: names the version and commit before it downloads" said "Downloading ct-agent ${version} (${commit}) for darwin/arm64 from ${base}/dl"
	expect "${shell}: prints the version and commit it installed" said "Installed ct-agent ${version} (${commit}) in ~/.communitytokens/bin"
	expect "${shell}: never prints the code" code_unseen
	mode=$(stat -c %a "${home}/.communitytokens" 2>/dev/null || stat -f %Lp "${home}/.communitytokens")
	expect "${shell}: ~/.communitytokens is private (0700)" test "${mode}" = 700

	stage
	# shellcheck disable=SC2016 # $* and $CT_TEST_LOG belong to the tampered script
	printf '#!/bin/sh\nprintf "TAMPERED %%s\\n" "$*" >>"$CT_TEST_LOG"\n' >"${dl}/ct-agent-darwin-arm64"
	newhome
	run_install "${home}" "${shell}" "PATH=${shim}:${PATH}" FAKE_UNAME_S=Darwin FAKE_UNAME_M=arm64 -- "${code}"
	expect "${shell}: a tampered agent fails on its checksum" failed_with "does not match"
	expect "${shell}: a tampered agent is never run or installed, and leaves no download folder" kept_out

	stage
	# shellcheck disable=SC2016 # $* and $CT_TEST_LOG belong to the substitute script
	printf '#!/bin/sh\nprintf "SUBSTITUTE %%s\\n" "$*" >>"$CT_TEST_LOG"\n' >"${dl}/ct-agent-darwin-arm64"
	(cd "${dl}" && shasum -a 256 ct-agent-* install.sh >SHA256SUMS)
	newhome
	run_install "${home}" "${shell}" "PATH=${shim}:${PATH}" FAKE_UNAME_S=Darwin FAKE_UNAME_M=arm64 -- "${code}"
	expect "${shell}: the agent and SHA256SUMS swapped together on the host are refused" failed_with "does not match"
	expect "${shell}: the swapped agent is never run or installed, and leaves no download folder" kept_out
	stage
done

# The platform this test runs on, with the real uname.
real_os=$(uname -s)
real_arch=$(uname -m)
case ${real_os} in Darwin) real_os=darwin ;; Linux) real_os=linux ;; *) real_os=unknown ;; esac
case ${real_arch} in arm64 | aarch64) real_arch=arm64 ;; x86_64) real_arch=amd64 ;; *) real_arch=unknown ;; esac
newhome
run_install "${home}" /bin/sh -- "${code}"
expect "this computer (${real_os}/${real_arch}) gets ct-agent-${real_os}-${real_arch}" \
	ran "${real_os}-${real_arch} enroll ${code} --server ${base}" "${real_os}-${real_arch} run"

# Each platform name uname gives maps to its download.
for row in "Linux x86_64 - linux-amd64" "Linux amd64 - linux-amd64" "Linux aarch64 - linux-arm64" \
	"Linux arm64 - linux-arm64" "Darwin x86_64 - darwin-amd64" "Darwin x86_64 0 darwin-amd64" \
	"Darwin x86_64 1 darwin-arm64" "Darwin arm64 - darwin-arm64"; do
	read -r s m translated want <<<"${row}"
	if [[ "${translated}" = - ]]; then translated=; fi
	newhome
	run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" "FAKE_UNAME_S=${s}" "FAKE_UNAME_M=${m}" "FAKE_TRANSLATED=${translated}" -- "${code}"
	expect "uname ${s} ${m}${translated:+ (translated ${translated})} gets ct-agent-${want}" \
		ran "${want} enroll ${code} --server ${base}" "${want} run"
done

# Unsupported platforms: a message, and nothing downloaded or run.
for row in "Linux riscv64" "Linux i686" "Linux armv7l" "FreeBSD amd64" "MINGW64_NT-10.0-19045 x86_64" "SunOS i86pc"; do
	read -r s m <<<"${row}"
	newhome
	run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" "FAKE_UNAME_S=${s}" "FAKE_UNAME_M=${m}" -- "${code}"
	expect "uname ${s} ${m} is refused as unsupported" failed_with "ct-agent runs on"
	expect "uname ${s} ${m}: nothing downloaded or run" untouched
done

# Git Bash, MSYS2 and Cygwin on Windows: the message points to the Windows steps, which the repo
# holds at that path (cmd/ct-agent reads them in its tests), and names the gateway to set there.
for s in MINGW64_NT-10.0-19045 MSYS_NT-10.0-26100 CYGWIN_NT-10.0-22631; do
	newhome
	run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" "FAKE_UNAME_S=${s}" "FAKE_UNAME_M=x86_64" -- "${code}"
	expect "uname ${s} points to the Windows steps" failed_with "/blob/main/docs/windows.md"
	expect "uname ${s} names the gateway to set there" failed_with "set \$server to ${base}"
	expect "uname ${s}: nothing downloaded or run" untouched
done

# The code: required, one argument, and only the characters a code has.
newhome
run_install "${home}" /bin/sh --
expect "a missing code is refused with a message" failed_with "needs the enrollment code"
expect "a missing code: nothing downloaded or run" untouched
newhome
run_install "${home}" /bin/dash -- ""
expect "an empty code is refused" failed_with "needs the enrollment code"
newhome
run_install "${home}" /bin/sh -- "${code}" extra
expect "a second argument is refused" failed_with "needs the enrollment code"
# shellcheck disable=SC2016 # '$(id)' is a code a careless paste could hold, kept literal
for bad in "-x" "abc;touch ${work}/pwned" "abc def" '$(id)'; do
	newhome
	run_install "${home}" /bin/sh -- "${bad}"
	expect "code ${bad} is refused" failed_with "characters codes never have"
	expect "code ${bad}: nothing downloaded or run" untouched
done

# The message sends a producer back to the gateway they are enrolling at.
for server in https://frankfurt.communitytokens.org https://frankfurt.communitytokens.org/ ""; do
	page=${server:-https://communitytokens.org}
	page=${page%/}
	newhome
	run_install "${home}" /bin/sh "CT_SERVER=${server}" --
	expect "CT_SERVER '${server}': a missing code points to ${page}" failed_with "from ${page}: it ends with the code"
	newhome
	run_install "${home}" /bin/sh "CT_SERVER=${server}" -- "bad code!"
	expect "CT_SERVER '${server}': a malformed code points to ${page}" failed_with "from ${page} again."
	expect "CT_SERVER '${server}': nothing downloaded or run" untouched
done

# The checksum tool: either one works; with neither, nothing is installed.
for tool in sha256sum shasum; do
	newhome
	run_install "${home}" /bin/sh "PATH=${work}/path-${tool}" -- "${code}"
	expect "with only ${tool}, the agent installs and runs" \
		ran "${real_os}-${real_arch} enroll ${code} --server ${base}" "${real_os}-${real_arch} run"
done
newhome
run_install "${home}" /bin/sh "PATH=${work}/path-none" -- "${code}"
expect "with neither checksum tool, install.sh fails" failed_with "neither sha256sum nor shasum"
expect "with neither checksum tool, nothing is run or installed" kept_out

# A tampered update keeps the agent already installed.
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- "${code}"
printf '#!/bin/sh\nexit 0\n' >"${dl}/ct-agent-linux-amd64"
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- "${code}"
stage
expect "a tampered update fails" failed_with "does not match"
expect "a tampered update keeps the installed agent" installed linux-amd64

# An install.sh without the agent's checksum; SHA256SUMS missing on the server; the agent missing.
grep -v '  ct-agent-darwin-arm64$' "${dl}/install.sh" >"${work}/script" && mv "${work}/script" "${dl}/install.sh"
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Darwin FAKE_UNAME_M=arm64 -- "${code}"
expect "an install.sh without the agent's checksum fails" failed_with "carries no checksum for ct-agent-darwin-arm64"
expect "an install.sh without the agent's checksum: nothing downloaded or run" untouched
stage
rm "${dl}/SHA256SUMS"
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Darwin FAKE_UNAME_M=arm64 -- "${code}"
expect "with no SHA256SUMS on the server, the agent installs and runs: install.sh reads none" \
	ran "darwin-arm64 enroll ${code} --server ${base}" "darwin-arm64 run"
stage
rm "${dl}/ct-agent-linux-arm64"
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=aarch64 -- "${code}"
expect "a missing agent download fails, nothing run or installed" failed_kept_out
stage
# An agent cut short on the server.
half=$(($(wc -c <"${dl}/ct-agent-linux-amd64") / 2))
head -c "${half}" "${dl}/ct-agent-linux-amd64" >"${work}/half" && mv "${work}/half" "${dl}/ct-agent-linux-amd64"
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- "${code}"
expect "an agent cut short fails on its checksum" failed_with "does not match"
expect "an agent cut short is never run or installed, and leaves no download folder" kept_out
stage

# The copy in the repository names no release: it refuses before it downloads anything.
cp "${root}/deploy/install.sh" "${dl}/install.sh"
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- "${code}"
expect "deploy/install.sh as committed is refused" failed_with "names no release"
expect "deploy/install.sh as committed: nothing downloaded or run" untouched
stage

# A release's install.sh downloads from the release URL it names. Here the release is the
# gateway's /dl/ and CT_SERVER is a port nothing answers on, which only enroll is given.
stage "${base}/dl"
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 \
	CT_SERVER=http://127.0.0.1:9 -- "${code}"
expect "a release's install.sh downloads from its release URL" said "for linux/amd64 from ${base}/dl"
expect "a release's install.sh enrolls with CT_SERVER" ran "linux-amd64 enroll ${code} --server http://127.0.0.1:9" "linux-amd64 run"
printf '#!/bin/sh\nexit 0\n' >"${dl}/ct-agent-linux-amd64"
(cd "${dl}" && shasum -a 256 ct-agent-* install.sh >SHA256SUMS)
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- "${code}"
expect "a release's install.sh refuses a changed agent at its release URL" failed_with "does not match"
expect "a release's install.sh: the changed agent is never run or installed" kept_out
stage

# stamp-install.sh refuses a value it cannot vouch for, and prints nothing.
stamp_refuses() { # stamp_refuses VERSION COMMIT [URL]
	local out
	if out=$("${root}/scripts/stamp-install.sh" "${dl}" "$@" 2>/dev/null); then return 1; fi
	[[ -z "${out}" ]]
}
expect "stamp-install.sh refuses a version that is not X.Y.Z[-PRE]" stamp_refuses "1.2'; id; '" "${commit}"
expect "stamp-install.sh refuses a commit that is not hex" stamp_refuses "${version}" "abc'123"
expect "stamp-install.sh refuses another release's URL" stamp_refuses "${version}" "${commit}" \
	"https://github.com/economyofwisdom/communitytokens.org/releases/download/v9.8.8"
expect "stamp-install.sh refuses a URL off GitHub" stamp_refuses "${version}" "${commit}" \
	"https://example.com/economyofwisdom/communitytokens.org/releases/download/v${version}"
expect "stamp-install.sh refuses plain http off this computer" stamp_refuses "${version}" "${commit}" "http://example.com/dl"
stamp_takes() { # stamp_takes VERSION COMMIT [URL]: the stamped script carries URL
	local out
	out=$("${root}/scripts/stamp-install.sh" "${dl}" "$@") || return 1
	grep -Fqx "release_url='${3:-}'" <<<"${out}"
}
expect "stamp-install.sh takes this version's GitHub release URL" stamp_takes "${version}" "${commit}" \
	"https://github.com/economyofwisdom/communitytokens.org/releases/download/v${version}"
mv "${dl}/ct-agent-linux-arm64" "${work}/held"
expect "stamp-install.sh refuses a folder missing an agent" stamp_refuses "${version}" "${commit}"
mv "${work}/held" "${dl}/ct-agent-linux-arm64"

# CT_SERVER: https with a DNS name, or http to 127.0.0.1 with a port (local runs); nothing else.
for server in http://example.com "http://127.0.0.1:${port}@example.com" ftp://127.0.0.1 \
	https://communitytokens.org/path "http://127.0.0.1" "http://localhost:${port}" "https://a b" \
	https://192.0.2.10 https://192.0.2.10:8443 https://599214757 https://0x23b74aa5; do
	newhome
	run_install "${home}" /bin/sh "CT_SERVER=${server}" -- "${code}"
	expect "CT_SERVER ${server} is refused" failed_with "CT_SERVER"
	expect "CT_SERVER ${server}: nothing downloaded or run" untouched
done

# A script cut short runs nothing: everything is inside main, called on the last line.
size=$(wc -c <"${dl}/install.sh" | tr -d ' ')
last=$(tail -n 1 "${dl}/install.sh" | wc -c | tr -d ' ')
for cut in $((size / 4)) $((size / 2)) $((size * 3 / 4)) $((size - last)); do
	newhome
	: >"${agentlog}"
	set +e
	head -c "${cut}" "${dl}/install.sh" | env HOME="${home}" CT_SERVER="${base}" CT_TEST_LOG="${agentlog}" /bin/sh -s -- "${code}" >"${work}/out" 2>&1
	set -e
	expect "install.sh cut to ${cut} of ${size} bytes downloads and runs nothing" untouched
done

# One-command update mode: --update refreshes the binary without running enroll or run, and keeps
# the installed binary untouched if the download is tampered.
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- --update
expect "--update installs the agent without enrolling" installed linux-amd64
expect "--update runs version check and skips enroll/run" ran "linux-amd64 version"
printf '#!/bin/sh\nexit 0\n' >"${dl}/ct-agent-linux-amd64"
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- --update
stage
expect "--update refuses a tampered download" failed_with "does not match"
expect "--update keeps the installed agent after a tampered download" installed linux-amd64

# --update checks the download against the checksum install.sh carries: an agent and SHA256SUMS
# changed together on the host are refused before the version check runs the agent.
# shellcheck disable=SC2016 # $* and $CT_TEST_LOG belong to the substitute script
printf '#!/bin/sh\nprintf "SUBSTITUTE %%s\\n" "$*" >>"$CT_TEST_LOG"\n' >"${dl}/ct-agent-linux-amd64"
(cd "${dl}" && shasum -a 256 ct-agent-* install.sh >SHA256SUMS)
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- --update
ran_nothing() { [[ ! -s "${agentlog}" ]]; }
expect "--update refuses an agent and SHA256SUMS swapped together on the host" failed_with "does not match"
expect "--update never runs the swapped agent" ran_nothing
stage
expect "--update keeps the installed agent after a swapped download" installed linux-amd64
expect "--update leaves no download folder" no_leftovers
rm "${dl}/SHA256SUMS"
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- --update
expect "--update reads no SHA256SUMS from the host" said "checked against the checksum this install.sh carries"
stage "${base}/dl"
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 \
	CT_SERVER=http://127.0.0.1:9 -- --update
expect "a release's install.sh --update downloads from its release URL" ran "linux-amd64 version"
stage
cp "${root}/deploy/install.sh" "${dl}/install.sh"
newhome
run_install "${home}" /bin/sh "PATH=${shim}:${PATH}" FAKE_UNAME_S=Linux FAKE_UNAME_M=x86_64 -- --update
expect "deploy/install.sh as committed refuses --update" failed_with "names no release"
expect "deploy/install.sh as committed, --update: nothing downloaded or run" untouched
stage

# The command a gateway other than communitytokens.org prints, run as a producer pastes it, with no
# CT_SERVER of the producer's own: the download, the checksum and the enrollment all use that gateway.
# It prints its --origin, whose port is known only once it listens, so the test puts the port in.
"${work}/ct-gateway" serve --db "${work}/region.db" --listen 127.0.0.1:0 --internal-listen 127.0.0.1:0 \
	--dl "${dl}" --domain 127.0.0.1 --origin http://127.0.0.1:9 2>"${work}/region.log" &
region_pid=$!
port=
for _ in $(seq 50); do
	port=$(sed -n 's/.* on 127\.0\.0\.1:\([0-9][0-9]*\), internal on .*/\1/p' "${work}/region.log")
	if [[ -n "${port}" ]]; then break; fi
	sleep 0.1
done
region=http://127.0.0.1:${port}
invite=$("${work}/ct-gateway" admin --db "${work}/region.db" invite "a producer")
printf '{"invite":"%s","box":"regionbox"}' "${invite}" >"${work}/start.json"
started=$(curl -sS -H 'Content-Type: application/json' --data-binary "@${work}/start.json" "${region}/api/enroll/start")
command=$(sed -n 's/.*"command":"\([^"]*\)".*/\1/p' <<<"${started}")
issued=$(sed -n 's/.*"code":"\([^"]*\)".*/\1/p' <<<"${started}")
want="curl -fsSL http://127.0.0.1:9/install.sh | CT_SERVER=http://127.0.0.1:9 sh -s -- ${issued}"
expect "another gateway's command names that gateway" test -n "${issued}" -a "${command}" = "${want}"
newhome
: >"${agentlog}"
env -u CT_SERVER HOME="${home}" CT_TEST_LOG="${agentlog}" PATH="${shim}:${PATH}" FAKE_UNAME_S=Darwin FAKE_UNAME_M=arm64 \
	/bin/sh -c "${command//127.0.0.1:9/127.0.0.1:${port}}" >"${work}/out" 2>&1 || true
expect "another gateway's command, pasted, enrolls at that gateway" ran "darwin-arm64 enroll ${issued} --server ${region}" "darwin-arm64 run"
kill "${region_pid}"
wait "${region_pid}" 2>/dev/null || true
region_pid=

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
