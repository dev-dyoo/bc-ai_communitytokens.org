#!/bin/bash
# Tests scripts/build.sh: every artefact for its platform, a SHA256SUMS that verifies, the version
# and commit stamped into every binary, an install.sh carrying the release and the agents'
# checksums, other files in the output folder left alone, and the same bytes from two builds in
# different folders.
#
# Usage: scripts/test/test_build.sh
#   CT_TEST_CLEAN_CACHE=1 makes the second build use an empty Go build cache, so every package is
#   compiled again (slower; proves the bytes do not depend on the cache).
# It also checks that LICENSE and THIRD_PARTY_NOTICES are in the build, and that the notices name
# every module `go version -m` finds in any binary.
# bash 3.2 (macOS) or later.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-build-test.XXXXXX")
cleanup() {
	chmod -R u+w "${work}" 2>/dev/null || true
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
}
expect() { # expect NAME COMMAND...: pass when COMMAND succeeds
	local name=$1
	shift
	if "$@"; then pass "${name}"; else fail "${name}"; fi
}

sha=$(git -C "${root}" rev-parse --short=7 HEAD)
changes=$(git -C "${root}" status --porcelain)
revision=${sha}
if [[ -n "${changes}" ]]; then revision=${sha}-dirty; fi
version=$(sed -n 's/^[[:space:]]*Version[[:space:]]*= "\([^"]*\)"$/\1/p' "${root}/internal/agent/agent.go")
toolchain=$(sed -n 's/^toolchain \(go[0-9][0-9.]*\)$/\1/p' "${root}/go.mod")
printf 'expecting version %s, revision %s, toolchain %s\n' "${version}" "${revision}" "${toolchain}"
expect "go.mod names a toolchain" test -n "${toolchain}"

agents="ct-agent-darwin-amd64 ct-agent-darwin-arm64 ct-agent-linux-amd64 ct-agent-linux-arm64 ct-agent-windows-amd64.exe ct-agent-windows-arm64.exe"
execs="ct-exec-darwin-amd64 ct-exec-darwin-arm64 ct-exec-linux-amd64 ct-exec-linux-arm64"
gateways="ct-gateway-linux-amd64 ct-gateway-linux-arm64"
want_files="BUILDINFO LICENSE SHA256SUMS THIRD_PARTY_NOTICES ${agents} ${execs} ${gateways} install.sh"

build() { # build OUT LOG [ENV...]: run scripts/build.sh OUT with ENV, its output in LOG
	local out=$1 logfile=$2
	shift 2
	if env "$@" "${root}/scripts/build.sh" "${out}" >"${logfile}" 2>&1; then
		pass "build into ${out##*/}"
	else
		fail "build into ${out##*/}"
		cat "${logfile}"
		exit 1
	fi
}

# A first build into a folder that already holds other files and a stale artefact.
a=${work}/a
mkdir -p "${a}/screenshots"
printf 'keep\n' >"${a}/screenshots/page.png"
printf 'stale\n' >"${a}/ct-agent-windows-amd64"
build "${a}" "${work}/a.log" CT_UNUSED=1

listing=
shopt -s nullglob dotglob
for f in "${a}"/*; do
	if [[ "${f##*/}" != screenshots ]]; then listing="${listing}${f##*/} "; fi
done
shopt -u nullglob dotglob
expect "artefacts are exactly: ${want_files}" test "${listing}" = "${want_files} "
expect "other files in the output folder stay" test -f "${a}/screenshots/page.png"
expect "a stale artefact is removed" test ! -e "${a}/ct-agent-windows-amd64"

filetype() { # filetype FILE PATTERN: file(1) describes FILE with PATTERN (a grep -E pattern)
	local desc
	desc=$(file -b "$1")
	if grep -Eq "$2" <<<"${desc}"; then return 0; fi
	printf '      %s: %s\n' "${1##*/}" "${desc}"
	return 1
}
expect "linux/arm64 gateway is a static ELF" filetype "${a}/ct-gateway-linux-arm64" 'ELF 64-bit LSB executable, ARM aarch64.*statically linked'
expect "linux/amd64 gateway is a static ELF" filetype "${a}/ct-gateway-linux-amd64" 'ELF 64-bit LSB executable, x86-64.*statically linked'
expect "linux/arm64 agent is a static ELF" filetype "${a}/ct-agent-linux-arm64" 'ELF 64-bit LSB executable, ARM aarch64.*statically linked'
expect "linux/amd64 agent is a static ELF" filetype "${a}/ct-agent-linux-amd64" 'ELF 64-bit LSB executable, x86-64.*statically linked'
expect "darwin/arm64 agent is Mach-O arm64" filetype "${a}/ct-agent-darwin-arm64" '^Mach-O 64-bit (executable arm64|arm64 executable)'
expect "darwin/amd64 agent is Mach-O x86_64" filetype "${a}/ct-agent-darwin-amd64" '^Mach-O 64-bit (executable x86_64|x86_64 executable)'
expect "windows/amd64 agent is a PE32+ x86-64 console program" filetype "${a}/ct-agent-windows-amd64.exe" '^PE32\+ executable \(console\) x86-64'
expect "windows/arm64 agent is a PE32+ Aarch64 console program" filetype "${a}/ct-agent-windows-arm64.exe" '^PE32\+ executable \(console\) Aarch64'
expect "linux/arm64 ct-exec is a static ELF" filetype "${a}/ct-exec-linux-arm64" 'ELF 64-bit LSB executable, ARM aarch64.*statically linked'
expect "linux/amd64 ct-exec is a static ELF" filetype "${a}/ct-exec-linux-amd64" 'ELF 64-bit LSB executable, x86-64.*statically linked'
expect "darwin/arm64 ct-exec is Mach-O arm64" filetype "${a}/ct-exec-darwin-arm64" '^Mach-O 64-bit (executable arm64|arm64 executable)'
expect "darwin/amd64 ct-exec is Mach-O x86_64" filetype "${a}/ct-exec-darwin-amd64" '^Mach-O 64-bit (executable x86_64|x86_64 executable)'
carries() { # carries DIR VERSION URL: DIR/install.sh is deploy/install.sh stamped with DIR's agents
	local want have
	want=$("${root}/scripts/stamp-install.sh" "$1" "$2" "${revision}" "$3") || return 1
	have=$(<"$1/install.sh")
	[[ "${have}" = "${want}" ]] || return 1
	grep -Fqx "release_version='$2'" "$1/install.sh" && grep -Fqx "release_url='$3'" "$1/install.sh"
}
expect "install.sh is deploy/install.sh stamped with ${version}, ${revision} and the agents' checksums" carries "${a}" "${version}" ""

# BUILDINFO records the build: the commit, the agent version and `go version` of the pinned toolchain.
goversion=$(cd "${root}" && GOTOOLCHAIN=${toolchain} go version)
buildinfo=$(cat "${a}/BUILDINFO")
expect "BUILDINFO is: revision, agent version, go version (${goversion})" \
	test "${buildinfo}" = "$(printf 'revision %s\nagent version %s\n%s' "${revision}" "${version}" "${goversion}")"
built_with() { # built_with BINARY: go version -m names the go.mod toolchain
	local info
	info=$(go version -m "$1")
	[[ "${info}" = *": ${toolchain}"$'\n'* ]]
}
expect "linux/arm64 gateway built with ${toolchain}" built_with "${a}/ct-gateway-linux-arm64"
expect "linux/amd64 gateway built with ${toolchain}" built_with "${a}/ct-gateway-linux-amd64"
expect "darwin/arm64 agent built with ${toolchain}" built_with "${a}/ct-agent-darwin-arm64"
expect "darwin/arm64 ct-exec built with ${toolchain}" built_with "${a}/ct-exec-darwin-arm64"

# The licence texts: the project's own, and one section for each module linked into any binary, for
# the Go standard library and for each third-party file the gateway embeds.
expect "LICENSE is the repository's" cmp -s "${a}/LICENSE" "${root}/LICENSE"
notices_have() { # notices_have LINE...: each LINE is a whole line of THIRD_PARTY_NOTICES
	local line
	for line in "$@"; do
		if ! grep -Fqx -- "${line}" "${a}/THIRD_PARTY_NOTICES"; then
			printf '      THIRD_PARTY_NOTICES lacks: %s\n' "${line}"
			return 1
		fi
	done
}
modules_noticed() { # modules_noticed BINARY: each module go version -m finds in it has a section
	local info deps line
	local -a modules=()
	info=$(go version -m "$1")
	deps=$(awk -F '\t' '$2 == "dep" { print $3 " " $4 }' <<<"${info}")
	[[ -n "${deps}" ]] || return 1
	while IFS= read -r line; do modules+=("${line}"); done <<<"${deps}"
	notices_have "${modules[@]}"
}
for f in ${agents} ${execs} ${gateways}; do
	expect "THIRD_PARTY_NOTICES names every module in ${f}" modules_noticed "${a}/${f}"
done
expect "it has the Go standard library's licence" notices_have "Go standard library ${toolchain}" \
	"Copyright 2009 The Go Authors." "Additional IP Rights Grant (Patents)"
expect "it has wazero's NOTICE and SQLite's own licence file" notices_have "--- NOTICE ---" "--- LICENSE-SQLITE ---"
expect "it has the vendored scripts and fonts the gateway embeds" notices_have "web/vendor/LICENSE-web-llm.txt" \
	"web/vendor/LICENSE-loglevel.txt" "web/vendor/NOTICE-tvm.txt" "Apache TVM" "web/fonts/OFL-PixelifySans.txt" "web/fonts/OFL-VT323.txt"

sums_verify() { (cd "$1" && shasum -a 256 -c SHA256SUMS >/dev/null); }
expect "SHA256SUMS verifies" sums_verify "${a}"
summed=$(awk '{print $2}' "${a}/SHA256SUMS" | tr '\n' ' ')
expect "SHA256SUMS lists every artefact" test "${summed}" = "${agents} ${execs} ${gateways} install.sh LICENSE THIRD_PARTY_NOTICES "

# The release workflow uploads the files scripts/release-assets.sh names: each file SHA256SUMS
# lists, then SHA256SUMS. Copied alone into a folder of their own, they verify.
assets=$("${root}/scripts/release-assets.sh" "${a}" 2>&1 | tr '\n' ' ') || true
expect "release assets are every file SHA256SUMS lists, then SHA256SUMS" test "${assets}" = "${summed}SHA256SUMS "
r=${work}/release
mkdir -p "${r}"
for f in ${assets}; do
	if [[ -f "${a}/${f}" ]]; then cp "${a}/${f}" "${r}/"; fi
done
expect "the release assets alone verify" sums_verify "${r}"
refuses() { # refuses DIR: scripts/release-assets.sh DIR fails and prints no asset name
	local said
	if said=$("${root}/scripts/release-assets.sh" "$1" 2>/dev/null); then return 1; fi
	test -z "${said}"
}
e=${work}/assets-missing
mkdir -p "${e}"
cp "${a}/SHA256SUMS" "${e}/"
expect "release assets refuse a SHA256SUMS whose files are absent" refuses "${e}"
e=${work}/assets-path
mkdir -p "${e}/sub"
printf 'x\n' >"${e}/sub/x"
printf '%064d  sub/x\n' 0 >"${e}/SHA256SUMS"
expect "release assets refuse a name with a folder in it" refuses "${e}"
mkdir -p "${work}/assets-none"
expect "release assets refuse a folder with no SHA256SUMS" refuses "${work}/assets-none"

# With -trimpath, go version -m leaves -ldflags out, so the stamped strings are looked for in the
# binary itself; the native agent's `version` and the deploy's `ct-gateway version` read them back.
stamped() { # stamped BINARY STRING...: each STRING is in BINARY, built with -trimpath and no CGO
	local bin=$1 info s
	shift
	info=$(go version -m "${bin}")
	for s in "build	-trimpath=true" "build	CGO_ENABLED=0"; do
		if ! grep -Fq -- "${s}" <<<"${info}"; then
			printf '      go version -m lacks %s\n' "${s}"
			return 1
		fi
	done
	for s in "$@"; do
		if ! LC_ALL=C grep -aFq -- "${s}" "${bin}"; then
			printf '      missing %s\n' "${s}"
			return 1
		fi
	done
}
for f in ${gateways} ${agents} ${execs}; do
	expect "${f} carries the version and revision" stamped "${a}/${f}" "${version}" "${revision}"
done

host_os=$(uname -s | tr '[:upper:]' '[:lower:]')
host_arch=$(uname -m)
case ${host_arch} in
aarch64) host_arch=arm64 ;;
x86_64) host_arch=amd64 ;;
*) ;;
esac
native=${a}/ct-agent-${host_os}-${host_arch}
if [[ -x "${native}" ]]; then
	said=$("${native}" version)
	expect "the native agent says: ct-agent ${version} (${revision})" test "${said}" = "ct-agent ${version} (${revision})"
fi
native_exec=${a}/ct-exec-${host_os}-${host_arch}
if [[ -x "${native_exec}" ]]; then
	said=$("${native_exec}" version)
	expect "the native ct-exec says: ct-exec ${version} (${revision})" test "${said}" = "ct-exec ${version} (${revision})"
fi
if [[ "${host_os}" = darwin ]] && command -v codesign >/dev/null; then
	expect "darwin/arm64 agent carries a valid ad-hoc signature" codesign -v "${a}/ct-agent-darwin-arm64"
	expect "darwin/arm64 ct-exec carries a valid ad-hoc signature" codesign -v "${a}/ct-exec-darwin-arm64"
fi

# A second build into another folder, with the module cache alone (GOPROXY=off): the same bytes.
b=${work}/b
if [[ "${CT_TEST_CLEAN_CACHE:-}" = 1 ]]; then
	build "${b}" "${work}/b.log" "GOCACHE=${work}/gocache" GOPROXY=off
else
	build "${b}" "${work}/b.log" GOPROXY=off
fi
expect "a second build gives the same SHA256SUMS" cmp -s "${a}/SHA256SUMS" "${b}/SHA256SUMS"

# CT_VERSION, which the release workflow sets from its tag, replaces the version from
# internal/agent; a malformed one is refused before anything is built.
c=${work}/c
# CT_RELEASE_URL, which it sets to the tag's download URL, is where that build's install.sh
# downloads the agent.
release=https://github.com/economyofwisdom/communitytokens.org/releases/download/v9.8.7-pre.1
build "${c}" "${work}/c.log" CT_VERSION=9.8.7-pre.1 "CT_RELEASE_URL=${release}"
expect "CT_VERSION is stamped into the agents" stamped "${c}/ct-agent-linux-amd64" "9.8.7-pre.1" "${revision}"
expect "BUILDINFO names CT_VERSION" grep -q -x -F 'agent version 9.8.7-pre.1' "${c}/BUILDINFO"
expect "install.sh carries CT_VERSION, CT_RELEASE_URL and the agents' checksums" carries "${c}" 9.8.7-pre.1 "${release}"
for bad in https://github.com/economyofwisdom/communitytokens.org/releases/download/v9.8.8 \
	"https://example.com/releases/download/v9.8.7-pre.1" "http://127.0.0.1:8080/dl"; do
	rm -rf "${work}/e"
	if env CT_VERSION=9.8.7-pre.1 "CT_RELEASE_URL=${bad}" "${root}/scripts/build.sh" "${work}/e" >"${work}/e.log" 2>&1; then
		fail "CT_RELEASE_URL ${bad} is refused"
	else
		expect "CT_RELEASE_URL ${bad} is refused, before any build" test ! -e "${work}/e/ct-agent-linux-amd64"
	fi
done
if env CT_VERSION='1.2; rm -rf /' "${root}/scripts/build.sh" "${work}/d" >"${work}/d.log" 2>&1; then
	fail "a malformed CT_VERSION is refused"
else
	expect "a malformed CT_VERSION is refused, before any build" test ! -e "${work}/d/ct-agent-linux-amd64"
fi
leftover=$(find "${a}" "${b}" "${c}" -name '.build.*')
expect "no staging folder is left behind" test -z "${leftover}"

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
