#!/usr/bin/env bash
# Tests for scripts/tools.sh. A fake curl serves a fixture archive, or a bare
# fixture binary for a URL without .tar.gz, so no test touches the network.
# Functions here return a status and are called in conditions on purpose, and the
# explicit checks after each call replace set -e, so SC2310 and SC2312 are off.
# shellcheck disable=SC2310,SC2312
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
tools_sh="${here}/../tools.sh"
work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${1}" | cut -d' ' -f1
  else
    shasum -a 256 "${1}" | cut -d' ' -f1
  fi
}

# Fixture archive holding one executable named faketool.
mkdir -p "${work}/src/faketool-1.0.0"
printf '#!/bin/sh\necho faketool\n' >"${work}/src/faketool-1.0.0/faketool"
chmod +x "${work}/src/faketool-1.0.0/faketool"
tar -C "${work}/src" -czf "${work}/faketool.tar.gz" faketool-1.0.0
good_sha=$(sha256_of "${work}/faketool.tar.gz")
# Fixture bare binary, the form jq ships.
printf '#!/bin/sh\necho faketool bare\n' >"${work}/faketool-bare"
bare_sha=$(sha256_of "${work}/faketool-bare")

# Fake curl: copies the fixture to the -o target and logs each call.
mkdir -p "${work}/bin"
cat >"${work}/bin/curl" <<FAKE
#!/usr/bin/env bash
out=""
url=""
while [[ \$# -gt 0 ]]; do
  case "\$1" in
    -o) out=\$2; shift ;;
    https://*) url=\$1 ;;
    *) ;;
  esac
  shift
done
echo call >>"${work}/curl.log"
case "\$url" in
  *.tar.gz) cp "${work}/faketool.tar.gz" "\$out" ;;
  *) cp "${work}/faketool-bare" "\$out" ;;
esac
FAKE
chmod +x "${work}/bin/curl"

run_tools() {
  PATH="${work}/bin:${PATH}" TOOLS_LOCK="${work}/tools.lock" TOOLS_DIR="${work}/dir" \
    TOOLS_PLATFORM=test-platform "${tools_sh}" "$@"
}

write_lock() {
  printf 'faketool 1.0.0 test-platform %s https://example.invalid/faketool.tar.gz\n' "${1}" >"${work}/tools.lock"
}

test_tools_checksum_mismatch() {
  local wrong=0000000000000000000000000000000000000000000000000000000000000000
  write_lock "${wrong}"
  local out status=0
  out=$(run_tools install faketool 2>&1) || status=$?
  [[ "${status}" -ne 0 ]] || { echo "FAIL checksum_mismatch: exit 0"; return 1; }
  case "${out}" in *"expected ${wrong}"*) ;; *) echo "FAIL checksum_mismatch: no expected in: ${out}"; return 1 ;; esac
  case "${out}" in *"actual ${good_sha}"*) ;; *) echo "FAIL checksum_mismatch: no actual in: ${out}"; return 1 ;; esac
  [[ ! -e "${work}/dir/faketool-1.0.0" ]] || { echo "FAIL checksum_mismatch: tool was unpacked"; return 1; }
  echo "ok test_tools_checksum_mismatch"
}

test_tools_idempotent() {
  write_lock "${good_sha}"
  rm -rf "${work}/dir" "${work}/curl.log"
  run_tools install faketool >/dev/null
  [[ "$(wc -l <"${work}/curl.log")" -eq 1 ]] || { echo "FAIL idempotent: first install did not download once"; return 1; }
  run_tools install faketool >/dev/null
  [[ "$(wc -l <"${work}/curl.log")" -eq 1 ]] || { echo "FAIL idempotent: second install downloaded"; return 1; }
  local p
  p=$(run_tools path faketool)
  [[ "$("${p}")" = faketool ]] || { echo "FAIL idempotent: path does not run"; return 1; }
  # A tampered binary fails the re-verification.
  printf '#!/bin/sh\necho evil\n' >"${p}"
  if run_tools install faketool >/dev/null 2>&1 && [[ "$("${p}")" = evil ]]; then
    echo "FAIL idempotent: tampered binary accepted"; return 1
  fi
  echo "ok test_tools_idempotent"
}

test_tools_bare_binary() {
  printf 'faketool 1.0.0 test-platform %s https://example.invalid/faketool\n' "${bare_sha}" >"${work}/tools.lock"
  rm -rf "${work}/dir"
  local p
  p=$(run_tools path faketool) || { echo "FAIL bare_binary: install failed"; return 1; }
  [[ "$("${p}")" = "faketool bare" ]] || { echo "FAIL bare_binary: ${p} does not run the binary"; return 1; }
  # The stored record re-verifies it, as it does an unpacked one.
  printf '#!/bin/sh\necho evil\n' >"${p}"
  if run_tools path faketool >/dev/null 2>&1 && [[ "$("${p}")" = evil ]]; then
    echo "FAIL bare_binary: tampered binary accepted"; return 1
  fi
  echo "ok test_tools_bare_binary"
}

# Dependabot moves tools/go.mod and leaves scripts/tools.lock alone, so a bump of a tool built
# from the tools module needs the lock row moved by hand in the same pull request. CI restores an
# older .tools/ and stays green without it, while every fresh checkout fails at setup.
test_tools_lock_matches_tools_module() {
  local lock="${here}/../tools.lock" mod="${here}/../../tools/go.mod" tool version kind module rest have rows=0
  while read -r tool version kind module rest; do
    [[ "${kind}" = go-module ]] || continue
    rows=$((rows + 1))
    have=$(awk -v m="${module}" '$1 == m { print $2 }' "${mod}")
    [[ "${have}" = "${version}" ]] || {
      echo "FAIL lock_matches_tools_module: tools.lock pins ${tool} ${version}, tools/go.mod has ${module} ${have:-missing}"
      return 1
    }
  done <"${lock}"
  [[ "${rows}" -gt 0 ]] || { echo "FAIL lock_matches_tools_module: no go-module row in tools.lock"; return 1; }
  echo "ok test_tools_lock_matches_tools_module"
}

test_tools_checksum_mismatch
test_tools_idempotent
test_tools_bare_binary
test_tools_lock_matches_tools_module
