#!/bin/bash
# Builds a release into OUT (default dist/): the gateway for the server (linux/arm64 and
# linux/amd64), the agent and the Execution Node (ct-exec) for every platform install.sh supports,
# the agent alone for windows/amd64 and windows/arm64 (ct-agent-windows-ARCH.exe, ADR 0031),
# install.sh, and SHA256SUMS listing them all. install.sh is deploy/install.sh with the release filled
# in by scripts/stamp-install.sh: the version, the commit, CT_RELEASE_URL and the agents' checksums
# (ADR 0046).
#
# Builds are reproducible: the same commit gives the same bytes on any machine. GOTOOLCHAIN is pinned
# to go.mod's toolchain line, CGO is off, paths are trimmed, VCS stamping is off, and the agent
# version (from internal/agent) and the commit are stamped into every binary with -ldflags -X. A
# tree with changes is stamped <commit>-dirty, which deploy/deploy.sh refuses. BUILDINFO records the
# commit, the agent version and `go version`; it names the builder's platform, so SHA256SUMS leaves
# it out.
#
# LICENSE and THIRD_PARTY_NOTICES go with the binaries and are listed in SHA256SUMS. The notices
# hold the licence texts of every module linked into any of them, of the Go standard library and of
# what the gateway embeds; scripts/third-party-notices.sh makes them from the module cache, and a
# linked module with no licence file fails the build (ADR 0067).
#
# Other files in OUT (dist/screenshots/, say) are left alone.
#
# Usage: scripts/build.sh [OUT]     (OUT is relative to the repository root)
#        CT_VERSION=X.Y.Z[-PRE] [CT_RELEASE_URL=URL] scripts/build.sh [OUT]
# bash 3.2 (macOS) or later.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "${root}"
out=${1:-dist}
mod=github.com/past5/communitytokens.org

# CT_VERSION (the release workflow sets it from its tag) replaces the version in internal/agent.
version=${CT_VERSION:-}
if [[ -n "${version}" && ! "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
	echo "build.sh: CT_VERSION ${version} is not a version (X.Y.Z or X.Y.Z-PRE)" >&2
	exit 1
fi
if [[ -z "${version}" ]]; then
	version=$(sed -n 's/^[[:space:]]*Version[[:space:]]*= "\([^"]*\)"$/\1/p' internal/agent/agent.go)
fi
if [[ -z "${version}" ]]; then
	echo "build.sh: could not read Version from internal/agent/agent.go" >&2
	exit 1
fi
# CT_RELEASE_URL (the release workflow sets it to the tag's download URL) is where the install.sh
# of this build downloads the agent; unset, it downloads from the server's /dl/.
release_url=${CT_RELEASE_URL:-}
if [[ -n "${release_url}" && ! "${release_url}" =~ ^https://github\.com/[A-Za-z0-9-]+/[A-Za-z0-9._-]+/releases/download/v${version//./\\.}$ ]]; then
	echo "build.sh: CT_RELEASE_URL ${release_url} is not the GitHub download URL of release v${version}" >&2
	exit 1
fi
revision=$(git rev-parse --short=7 HEAD)
changes=$(git status --porcelain)
if [[ -n "${changes}" ]]; then revision=${revision}-dirty; fi

toolchain=$(sed -n 's/^toolchain \(go[0-9][0-9.]*\)$/\1/p' go.mod)
if [[ -z "${toolchain}" ]]; then
	echo "build.sh: go.mod has no toolchain line" >&2
	exit 1
fi
export LC_ALL=C GOTOOLCHAIN=${toolchain} CGO_ENABLED=0 GOFLAGS=-mod=readonly GOAMD64=v1 GOARM64=v8.0 GOEXPERIMENT=
goversion=$(go version)
if [[ "${goversion}" != "go version ${toolchain} "* ]]; then
	echo "build.sh: ${goversion} is not the toolchain go.mod names, ${toolchain}" >&2
	exit 1
fi

mkdir -p "${out}"
stage=$(mktemp -d "${out}/.build.XXXXXX")
trap 'rm -rf "${stage}"' EXIT

# One line per linked package for scripts/third-party-notices.sh: module, version, its folder, the
# package's folder. The standard library's folder is GOROOT: go list gives the packages vendored in it
# another .Root.
goroot=$(go env GOROOT)
linked="{{if .Standard}}Go standard library	${toolchain}	${goroot}	{{.Dir}}
{{else}}{{with .Module}}{{if not .Main}}{{.Path}}	{{.Version}}	{{.Dir}}	{{\$.Dir}}
{{end}}{{end}}{{end}}"
build() { # build GOOS GOARCH PACKAGE NAME LDFLAGS
	echo "building ${4}"
	GOOS=$1 GOARCH=$2 go build -trimpath -buildvcs=false -ldflags "$5" -o "${stage}/$4" "$3"
	GOOS=$1 GOARCH=$2 go list -deps -f "${linked}" "$3" >>"${stage}/.linked"
}
gateway_flags="-s -w -X main.version=${version} -X main.revision=${revision}"
agent_flags="-s -w -X ${mod}/internal/agent.Version=${version} -X ${mod}/internal/agent.Revision=${revision}"

for arch in arm64 amd64; do
	build linux "${arch}" ./cmd/ct-gateway "ct-gateway-linux-${arch}" "${gateway_flags}"
done
for platform in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
	os=${platform%/*}
	arch=${platform#*/}
	build "${os}" "${arch}" ./cmd/ct-agent "ct-agent-${os}-${arch}" "${agent_flags}"
	build "${os}" "${arch}" ./cmd/ct-exec "ct-exec-${os}-${arch}" "${gateway_flags}"
done
for arch in amd64 arm64; do
	build windows "${arch}" ./cmd/ct-agent "ct-agent-windows-${arch}.exe" "${agent_flags}"
done
scripts/stamp-install.sh "${stage}" "${version}" "${revision}" "${release_url}" >"${stage}/install.sh"
chmod 0755 "${stage}"/ct-*
chmod 0644 "${stage}/install.sh"

cp LICENSE "${stage}/LICENSE"
scripts/third-party-notices.sh <"${stage}/.linked" >"${stage}/THIRD_PARTY_NOTICES"
chmod 0644 "${stage}/LICENSE" "${stage}/THIRD_PARTY_NOTICES"

if command -v sha256sum >/dev/null; then sum=(sha256sum); else sum=(shasum -a 256); fi
(cd "${stage}" && "${sum[@]}" ct-agent-* ct-exec-* ct-gateway-* install.sh LICENSE THIRD_PARTY_NOTICES >SHA256SUMS)
printf 'revision %s\nagent version %s\n%s\n' "${revision}" "${version}" "${goversion}" >"${stage}/BUILDINFO"
chmod 0644 "${stage}/SHA256SUMS" "${stage}/BUILDINFO"

rm -f "${out}"/ct-agent-* "${out}"/ct-exec-* "${out}"/ct-gateway-* "${out}/install.sh" "${out}/SHA256SUMS" "${out}/BUILDINFO" \
	"${out}/LICENSE" "${out}/THIRD_PARTY_NOTICES"
mv "${stage}"/* "${out}/"

printf '\n%s\nversion %s, revision %s, in %s:\n' "${goversion}" "${version}" "${revision}" "${out}"
cat "${out}/SHA256SUMS"
