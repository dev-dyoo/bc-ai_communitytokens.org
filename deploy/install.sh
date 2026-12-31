#!/bin/sh
# Installs ct-agent for this user, enrolls this computer with the code from the page, and starts
# serving. The page at https://communitytokens.org gives the command:
#
#   curl -fsSL https://communitytokens.org/install.sh | sh -s -- CODE
#
# To update an already-installed ct-agent binary in one command without re-enrolling:
#
#   curl -fsSL https://communitytokens.org/install.sh | sh -s -- --update
#
# It names one release: scripts/build.sh fills in the version, the commit, the release's download
# URL and the SHA-256 of each agent below (scripts/stamp-install.sh, ADR 0046). It downloads
# ct-agent for this system from that release, or from the server's /dl/ when the build names no
# release URL, into ~/.communitytokens/bin and checks it against the checksum it carries, so an
# agent and SHA256SUMS changed together on the server are refused, with --update as well. Then it
# runs `ct-agent enroll CODE` and `ct-agent run`. It needs no administrator rights and writes only
# inside ~/.communitytokens. To serve again later, run ~/.communitytokens/bin/ct-agent run. When a
# ct-agent run is already serving this computer's box on this gateway, it takes the new enrollment
# from the configuration, and the run here says so and exits 0. When it serves another box or
# gateway, or is too old to say which gateway, it stays there: the run here prints the commands that
# restart the agent and exits 1.
#
# The copy in the repository, deploy/install.sh, leaves the release blank and refuses to run.
#
# CT_SERVER names another gateway: https://HOST[:PORT], or http://127.0.0.1:PORT in local tests.
#
# Everything happens in main, called on the last line, so a download cut short runs nothing.

set -eu

release_version=''
release_commit=''
release_url=''
release_sums=''

fail() {
	printf 'install.sh: %s\n' "$1" >&2
	exit 1
}

main() {
	server=${CT_SERVER:-https://communitytokens.org}
	server=${server%/}
	case ${server} in
	https://*)
		proto='=https'
		hostport=${server#https://}
		;;
	http://127.0.0.1:*)
		proto='=http'
		hostport=${server#http://}
		case ${hostport#127.0.0.1:} in
		'' | *[!0-9]*) fail "CT_SERVER must be https://HOST[:PORT] or http://127.0.0.1:PORT" ;;
		*) ;;
		esac
		;;
	*) fail "CT_SERVER must be https://HOST[:PORT] or http://127.0.0.1:PORT" ;;
	esac
	case ${hostport} in
	'' | *[!A-Za-z0-9.:-]*) fail "CT_SERVER must be https://HOST[:PORT] or http://127.0.0.1:PORT" ;;
	*) ;;
	esac
	host=${hostport%%:*}
	case ${hostport} in
	*:*)
		portpart=${hostport#*:}
		case ${portpart} in
		'' | *[!0-9]*) fail "CT_SERVER must be https://HOST[:PORT] or http://127.0.0.1:PORT" ;;
		*) ;;
		esac
		;;
	*) ;;
	esac
	# Gateways are reached by DNS name, loopback aside.
	if [ "${proto}" = "=https" ] && [ "${host}" != "127.0.0.1" ]; then
		lastlabel=${host##*.}
		case ${lastlabel} in
		'' | *[!0-9]*) ;;
		*) fail "CT_SERVER must name a host by DNS, such as https://communitytokens.org" ;;
		esac
		case ${host} in
		0[xX]*[!0-9A-Fa-f]* | *[!.0-9xXa-fA-F]*) ;;
		0[xX]*) fail "CT_SERVER must name a host by DNS, such as https://communitytokens.org" ;;
		*) ;;
		esac
	fi

	if [ "$#" -ne 1 ] || [ -z "$1" ]; then
		fail "install.sh needs the enrollment code as its one argument. Copy the whole command from ${server}: it ends with the code."
	fi
	mode=enroll
	code=$1
	if [ "${code}" = "--update" ]; then
		mode=update
	else
		case ${code} in
		-* | *[!A-Za-z0-9_-]*) fail "the enrollment code has characters codes never have. Copy the whole command from ${server} again." ;;
		*) ;;
		esac
	fi

	if [ -z "${release_version}" ] || [ -z "${release_commit}" ] || [ -z "${release_sums}" ]; then
		fail "this copy of install.sh names no release, so nothing was installed. scripts/build.sh fills one in; use the command from ${server}."
	fi
	source=${server}/dl
	if [ -n "${release_url}" ]; then
		# scripts/stamp-install.sh takes a GitHub release over https, or 127.0.0.1 for local tests.
		source=${release_url}
		case ${source} in
		http://127.0.0.1:*) proto='=http' ;;
		*) proto='=https' ;;
		esac
	fi

	system=$(uname -s)
	machine=$(uname -m)
	case ${system} in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	MINGW* | MSYS* | CYGWIN*) fail "install.sh is for macOS and Linux; ct-agent runs on Windows from the steps at https://github.com/economyofwisdom/communitytokens.org/blob/main/docs/windows.md: set \$server to ${server} there." ;;
	*) fail "ct-agent runs on macOS and Linux; this system reports ${system}." ;;
	esac
	case ${machine} in
	arm64 | aarch64) arch=arm64 ;;
	x86_64 | amd64) arch=amd64 ;;
	*) fail "ct-agent runs on arm64 and x86_64 processors; this one reports ${machine}." ;;
	esac
	if [ "${os}" = darwin ] && [ "${arch}" = amd64 ]; then
		# A shell running under Rosetta on Apple silicon reports x86_64: install the native agent.
		translated=$(sysctl -n sysctl.proc_translated 2>/dev/null || true)
		if [ "${translated}" = 1 ]; then arch=arm64; fi
	fi
	file=ct-agent-${os}-${arch}
	want=$(printf '%s\n' "${release_sums}" | awk -v f="${file}" '$2 == f { print $1 }')
	case ${want} in
	*[!0-9a-f]* | '') fail "this install.sh carries no checksum for ${file}, so nothing was installed." ;;
	*) ;;
	esac
	if [ "${#want}" -ne 64 ]; then fail "this install.sh carries no checksum for ${file}, so nothing was installed."; fi

	if [ -z "${HOME:-}" ]; then fail "HOME is not set, so there is no folder to install into."; fi
	umask 077
	dir=${HOME}/.communitytokens/bin
	mkdir -p "${dir}"
	tmp=$(mktemp -d "${dir}/.download.XXXXXX")
	trap 'rm -rf "${tmp}"' EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM

	if [ -t 2 ]; then progress=--progress-bar; else progress=--silent; fi
	printf 'Downloading ct-agent %s (%s) for %s from %s\n' "${release_version}" "${release_commit}" "${os}/${arch}" "${source}"
	# A GitHub release download answers with a redirect to its asset host, over HTTPS only.
	curl --fail "${progress}" --show-error --proto "${proto}" --proto-redir =https --location --tlsv1.2 \
		--retry 2 --output "${tmp}/${file}" "${source}/${file}"

	if command -v sha256sum >/dev/null 2>&1; then
		got=$(sha256sum <"${tmp}/${file}")
	elif command -v shasum >/dev/null 2>&1; then
		got=$(shasum -a 256 <"${tmp}/${file}")
	else
		fail "found neither sha256sum nor shasum to check the download, so nothing was installed."
	fi
	got=${got%% *}
	if [ "${got}" != "${want}" ]; then
		fail "the downloaded ${file} does not match the checksum this install.sh carries for ct-agent ${release_version}, so nothing was installed or run."
	fi

	chmod 0755 "${tmp}/${file}"
	if [ "${mode}" = update ]; then
		if ! ver=$("${tmp}/${file}" version 2>&1); then
			fail "the downloaded ${file} failed its version check, so nothing was installed."
		fi
		mv -f "${tmp}/${file}" "${dir}/ct-agent"
		printf '%s\n' "${release_sums}" >"${dir}/SHA256SUMS"
		rm -rf "${tmp}"
		trap - EXIT INT TERM
		printf 'Updated %s in ~/.communitytokens/bin, checked against the checksum this install.sh carries.\n' "${ver:-ct-agent}"
		restarted=0
		if [ "${os}" = darwin ] && [ -f "${HOME}/Library/LaunchAgents/org.communitytokens.agent.plist" ] && command -v launchctl >/dev/null 2>&1; then
			uid=$(id -u)
			if launchctl print "gui/${uid}/org.communitytokens.agent" >/dev/null 2>&1; then
				if launchctl kickstart -k "gui/${uid}/org.communitytokens.agent" >/dev/null 2>&1; then
					printf 'Restarted launchd service org.communitytokens.agent.\n'
					restarted=1
				fi
			fi
		elif [ "${os}" = linux ] && [ -f "${HOME}/.config/systemd/user/ct-agent.service" ] && command -v systemctl >/dev/null 2>&1; then
			if systemctl --user is-active --quiet ct-agent.service >/dev/null 2>&1; then
				if systemctl --user restart ct-agent.service >/dev/null 2>&1; then
					printf 'Restarted systemd user service ct-agent.service.\n'
					restarted=1
				fi
			fi
		fi
		if [ "${restarted}" -eq 0 ] && [ -f "${HOME}/.communitytokens/config.json.lock" ]; then
			"${dir}/ct-agent" stop </dev/null || true
			printf 'Start serving again with: ~/.communitytokens/bin/ct-agent run\n'
		fi
		printf 'Future updates: ~/.communitytokens/bin/ct-agent update\n'
		return 0
	fi
	mv -f "${tmp}/${file}" "${dir}/ct-agent"
	printf '%s\n' "${release_sums}" >"${dir}/SHA256SUMS"
	rm -rf "${tmp}"
	trap - EXIT INT TERM
	printf 'Installed ct-agent %s (%s) in ~/.communitytokens/bin, checked against the checksum this install.sh carries.\n\n' "${release_version}" "${release_commit}"

	# The agent reads answers from the terminal itself; its standard input stays off the pipe
	# this script arrived on.
	"${dir}/ct-agent" enroll "${code}" --server "${server}" </dev/null
	printf '\nTo serve again later, run: ~/.communitytokens/bin/ct-agent run\n\n'
	exec "${dir}/ct-agent" run </dev/null
}

main "$@"
