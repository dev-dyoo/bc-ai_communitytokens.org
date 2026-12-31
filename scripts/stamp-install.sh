#!/bin/bash
# Prints deploy/install.sh with the release it installs filled in: the version, the commit, the
# release's download URL (empty for a build deploy.sh ships from main) and the SHA-256 of each
# ct-agent-{darwin,linux}-{arm64,amd64} in DIR. install.sh checks the agent it downloads against
# these checksums and reads no SHA256SUMS from the host (ADR 0046). scripts/build.sh writes its
# output as the install.sh it ships, and deploy/deploy.sh runs it again to compare.
#
# It fails, and prints nothing, when the version is not X.Y.Z or X.Y.Z-PRE, the commit is not 7 to
# 40 hex digits (with -dirty), the URL is neither this version's GitHub release download URL nor
# http://127.0.0.1:PORT/PATH (local tests), an agent is missing from DIR, or deploy/install.sh does
# not hold each blank field once.
#
# Usage: scripts/stamp-install.sh DIR VERSION COMMIT [URL]
# bash 3.2 (macOS) or later.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/.." && pwd)
die() {
	echo "stamp-install.sh: $1" >&2
	exit 1
}
[[ $# -eq 3 || $# -eq 4 ]] || die "usage: scripts/stamp-install.sh DIR VERSION COMMIT [URL]"
dir=$1 version=$2 commit=$3 url=${4:-}

[[ "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "${version} is not a version (X.Y.Z or X.Y.Z-PRE)"
[[ "${commit}" =~ ^[0-9a-f]{7,40}(-dirty)?$ ]] || die "${commit} is not a commit"
if [[ -n "${url}" ]]; then
	escaped=${version//./\\.}
	if [[ ! "${url}" =~ ^https://github\.com/[A-Za-z0-9-]+/[A-Za-z0-9._-]+/releases/download/v${escaped}$ &&
		! "${url}" =~ ^http://127\.0\.0\.1:[0-9]+(/[A-Za-z0-9._-]+)*$ ]]; then
		die "${url} is not the download URL of release v${version}"
	fi
fi

if command -v sha256sum >/dev/null; then sum=(sha256sum); else sum=(shasum -a 256); fi
sums=
for platform in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64; do
	file=ct-agent-${platform}
	[[ -f "${dir}/${file}" ]] || die "${dir}/${file} is missing"
	line=$("${sum[@]}" <"${dir}/${file}")
	sums="${sums}${line%% *}  ${file}"$'\n'
done

template=${root}/deploy/install.sh
for field in version commit url sums; do
	n=$(grep -c -x "release_${field}=''" "${template}" || true)
	[[ "${n}" = 1 ]] || die "deploy/install.sh holds release_${field}='' ${n} times, where once is expected"
done

# Every value is checked above to hold no quote, so each goes inside single quotes as it is. The
# values reach awk through its environment, since awk -v would read backslashes and newlines.
q="'"
STAMP_VERSION=${version} STAMP_COMMIT=${commit} STAMP_URL=${url} STAMP_SUMS=${sums%$'\n'} awk -v q="${q}" '
$0 == "release_version=" q q { print "release_version=" q ENVIRON["STAMP_VERSION"] q; next }
$0 == "release_commit=" q q { print "release_commit=" q ENVIRON["STAMP_COMMIT"] q; next }
$0 == "release_url=" q q { print "release_url=" q ENVIRON["STAMP_URL"] q; next }
$0 == "release_sums=" q q { print "release_sums=" q ENVIRON["STAMP_SUMS"] q; next }
{ print }
' "${template}"
