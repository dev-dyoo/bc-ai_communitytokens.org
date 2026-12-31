#!/usr/bin/env bash
# Pinned gate tools: install and locate them by exact version.
#
# Usage:
#   scripts/tools.sh install <tool>   download, verify, unpack into .tools/<tool>-<version>/
#                                     (a URL without .tar.gz is the binary itself, as jq ships)
#   scripts/tools.sh path <tool>      print the verified binary path
#
# Rows in scripts/tools.lock name the version, per-platform URL and SHA-256.
# Every run re-verifies the stored checksums before it reports success.
# Test hooks: TOOLS_LOCK, TOOLS_DIR and TOOLS_PLATFORM override the defaults.
# check.sh unsets all three, so they never pick the binaries a gate runs.
# Functions here return a status and are called in conditions on purpose, and the
# explicit checks after each call replace set -e, so SC2310 and SC2312 are off.
# shellcheck disable=SC2310,SC2312
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
lock=${TOOLS_LOCK:-${root}/scripts/tools.lock}
dir=${TOOLS_DIR:-${root}/.tools}

die() {
  echo "tools.sh: $*" >&2
  exit 1
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${1}" | cut -d' ' -f1
  else
    shasum -a 256 "${1}" | cut -d' ' -f1
  fi
}

detect_platform() {
  if [[ -n "${TOOLS_PLATFORM:-}" ]]; then
    echo "${TOOLS_PLATFORM}"
    return
  fi
  local os arch
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  arch=$(uname -m)
  case "${arch}" in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) ;;
  esac
  echo "${os}-${arch}"
}

# lock_row <tool> <platform>: prints "version sha256 url" for the tool, or the
# go-module row ("version go-module module-path -") when one exists.
lock_row() {
  local tool=${1} platform=${2} t v p s u
  while read -r t v p s u; do
    case "${t}" in '' | '#'*) continue ;; *) ;; esac
    if [[ "${t}" = "${tool}" ]] && { [[ "${p}" = "${platform}" ]] || [[ "${p}" = go-module ]]; }; then
      echo "${v} ${p} ${s} ${u}"
      return 0
    fi
  done <"${lock}"
  return 1
}

find_binary() {
  find "${1}" -type f -name "${2}" -perm -u+x 2>/dev/null | head -n 1
}

# verified_binary <tool-dir> <tool> <archive-sha>: prints the binary path when
# the stored record matches the lock row and the binary on disk.
verified_binary() {
  local tdir=${1} tool=${2} want=${3} rec a b rel
  rec="${tdir}/.verified"
  [[ -f "${rec}" ]] || return 1
  read -r a b rel <"${rec}" || return 1
  [[ "${a}" = "${want}" ]] || return 1
  [[ -f "${tdir}/${rel}" ]] || return 1
  [[ "$(sha256_of "${tdir}/${rel}")" = "${b}" ]] || return 1
  [[ "$(basename "${rel}")" = "${tool}" ]] || return 1
  echo "${tdir}/${rel}"
}

record() {
  local tdir=${1} archive_sha=${2} bin=${3}
  printf '%s %s %s\n' "${archive_sha}" "$(sha256_of "${bin}")" "${bin#"${tdir}"/}" >"${tdir}/.verified"
}

install_archive() {
  local tool=${1} version=${2} sha=${3} url=${4} tdir=${5}
  local tmp archive actual bin
  mkdir -p "${dir}"
  tmp=$(mktemp -d "${dir}/.tmp.XXXXXX")
  archive="${tmp}/archive"
  curl --fail --silent --show-error --location --proto '=https' \
    --connect-timeout 10 --max-time 600 --retry 3 -o "${archive}" "${url}" ||
    { rm -rf "${tmp}"; die "download failed for ${tool} ${version}: ${url}"; }
  actual=$(sha256_of "${archive}")
  if [[ "${actual}" != "${sha}" ]]; then
    rm -rf "${tmp}"
    die "checksum mismatch for ${tool} ${version}: expected ${sha}, actual ${actual} (${url})"
  fi
  mkdir -p "${tmp}/unpack"
  case "${url}" in
    *.tar.gz) tar -xzf "${archive}" -C "${tmp}/unpack" || { rm -rf "${tmp}"; die "unpack failed for ${tool} ${version}"; } ;;
    *) { mv "${archive}" "${tmp}/unpack/${tool}" && chmod +x "${tmp}/unpack/${tool}"; } || { rm -rf "${tmp}"; die "install failed for ${tool} ${version}"; } ;;
  esac
  bin=$(find_binary "${tmp}/unpack" "${tool}")
  [[ -n "${bin}" ]] || { rm -rf "${tmp}"; die "no ${tool} binary in archive for ${version}"; }
  rm -rf "${tdir}"
  mv "${tmp}/unpack" "${tdir}"
  rm -rf "${tmp}"
  record "${tdir}" "${sha}" "${tdir}/${bin#"${tmp}/unpack"/}"
}

install_go_module() {
  local tool=${1} version=${2} module=${3} tdir=${4}
  grep -Eq "^[[:space:]]*${module} ${version}( //.*)?\$" "${root}/tools/go.mod" ||
    die "tools/go.mod does not pin ${module} ${version}"
  command -v go >/dev/null 2>&1 || die "go is required to build ${tool}"
  rm -rf "${tdir}"
  mkdir -p "${tdir}"
  (cd "${root}/tools" && GOFLAGS=-mod=readonly go build -o "${tdir}/${tool}" "${module}/cmd/${tool}") ||
    die "build failed for ${tool} ${version}"
  record "${tdir}" "${version}" "${tdir}/${tool}"
}

ensure() {
  local tool=${1} platform row version kind sha url tdir bin
  platform=$(detect_platform)
  row=$(lock_row "${tool}" "${platform}") || die "no lock row for ${tool} on ${platform}"
  read -r version kind sha url <<<"${row}"
  tdir="${dir}/${tool}-${version}"
  if [[ "${kind}" = go-module ]]; then
    # kind=go-module, sha holds the module path, version is the archive key.
    if bin=$(verified_binary "${tdir}" "${tool}" "${version}"); then echo "${bin}"; return; fi
    install_go_module "${tool}" "${version}" "${sha}" "${tdir}"
    verified_binary "${tdir}" "${tool}" "${version}"
    return
  fi
  if bin=$(verified_binary "${tdir}" "${tool}" "${sha}"); then echo "${bin}"; return; fi
  install_archive "${tool}" "${version}" "${sha}" "${url}" "${tdir}"
  verified_binary "${tdir}" "${tool}" "${sha}"
}

main() {
  [[ $# -eq 2 ]] || die "usage: tools.sh install|path <tool>"
  case "${1}" in
    install) ensure "${2}" >/dev/null; echo "tools.sh: ${2} ok" ;;
    path) ensure "${2}" ;;
    *) die "usage: tools.sh install|path <tool>" ;;
  esac
}

main "$@"
