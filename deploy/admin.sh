#!/bin/bash
# Runs `ct-gateway admin COMMAND [ARG...]` on the gateway host over SSH, as the gateway's user ct,
# against the live database. Changes apply at once, the token limits, the per-key rate limit, the donate link and the
# gateway name within 2 seconds, health-order and box-health-reset within 15; the gateway needs no restart. An invite prints here once, with the gateway it works on: only its hash is stored.
#
# Usage: deploy/admin.sh [--target NAME] COMMAND [ARG...]     (with no COMMAND it lists the commands)
#   --target NAME works on the gateway in deploy/aws/NAME.env, where the hub is the default (ADR 0062)
#   deploy/admin.sh invite "Sev's laptop"
#   deploy/admin.sh key-rate 40
#   deploy/admin.sh max-tokens 2048     (the answer cap, 1 to 32768; 4096 until set)
#   deploy/admin.sh thinking-tokens 8192   (the limit for a call that thinks, 1 to 32768; 4 times the answer cap until set)
#   deploy/admin.sh thinking-tokens off    (a call that thinks keeps the answer cap)
#   deploy/admin.sh rate-limit 600 10000   (calls per key a minute and in 24 hours; 120 and 2000 until set)
#   deploy/admin.sh rate-limit --clear     (back to 120 and 2000)
#   deploy/admin.sh disable-key ID         (by id or ledger label: box calls and /mcp answer 401 to the key)
#   deploy/admin.sh donate-url https://buy.stripe.com/...   (the Stripe Donate button; https://donate.stripe.com/... also)
#   deploy/admin.sh donate-url --clear                       (the --donate-url flag applies again)
#   deploy/admin.sh gateway-name "Fraser Valley Community Gateway"   (the name the site shows for the gateway: 1 to 40 letters, digits, spaces, hyphens, apostrophes)
#   deploy/admin.sh gateway-name --clear                              (back to Vancouver Community Gateway)
#   deploy/admin.sh gateway-place "Vancouver, BC" 49.28 -123.12       (the declared place on the dashboard's map: a text of 1 to 64 characters, degrees north, degrees east)
#   deploy/admin.sh gateway-place --clear                             (no declared place: the map draws the gateway beside it)
#   deploy/admin.sh title BOX "Infra Architect"   (the leaderboard's player class, at most 24 characters)
#   deploy/admin.sh title BOX --clear             (the class comes from the box's badges again)
#   deploy/admin.sh box-off BOX                   (drops the box's agent within 15 s and refuses it with 503; the card shows offline and the ledger keeps its rows)
#   deploy/admin.sh box-on BOX                    (a running agent connects again at its next try, within 30 s)
#   deploy/admin.sh performance                   (every shared model by kind of work, in rank order: the score the pool draws its order from, and what it is made of)
#   deploy/admin.sh box-health [HOURS]            (per box and model: calls, faults, abandoned chats, other cancels, time to the first answer word, score and share of auto; 24 hours by default)
#   deploy/admin.sh box-health-reset BOX          (puts the box back on the starting score, for all its models, as after a repair; its ledger rows stay)
#   deploy/admin.sh health-order on|off           (whether the pool draws better boxes first more often; off orders it by load alone; on until set)
#   deploy/admin.sh mcp-counts [DAYS]             (directory tool calls by tool, with and without a key, over DAYS days; 7 by default)
#   deploy/admin.sh add-node NAME                 (makes an Execution Node and prints its cte_ token once; only its hash is stored)
#   deploy/admin.sh disable-node NAME | enable-node NAME | nodes   (a disabled node gets no tool call from the next one on)
#   deploy/admin.sh approve-plugin FILE           (approves the manifest in FILE, in place of an earlier one of that name; new hosts remove its bindings)
#   deploy/admin.sh disable-plugin NAME | enable-plugin NAME | plugins   (a disabled plugin's next call is refused)
#   deploy/admin.sh bind-plugin NAME NODE | unbind-plugin NAME NODE   (which nodes may run a plugin that has outbound hosts, from the next call)
#   deploy/admin.sh pause-tools on|off            (pauses or resumes every plugin tool call, from the next call)
#   deploy/admin.sh tool-calls [DAYS]             (plugin tool calls by tool, node and status; 7 days by default)
#   deploy/admin.sh tool-refusals                 (refusals by key label and step, with the boxes that vouched for each key)
#   deploy/admin.sh vouch node NODE [BY]          (vouch and revoke-vouch take box, key or node)
#   deploy/admin.sh gateway-invite NOTE --id ID --url https://HOST   (one-time invite for another community gateway to enroll in the Constellation, tied to that id and that address together; the invite is alone on standard output, and what it is tied to is on standard error)
#   deploy/admin.sh gateway-invite NOTE --untied  (one tied to neither: whoever holds it picks both, a city's id excepted)
#   deploy/admin.sh gateway-invites | withdraw-gateway-invite REF   (lists the unused gateway invites by a REF, never the invite, and takes one back)
#   deploy/admin.sh gateway-url ID https://HOST   (moves an enrolled gateway to another address; its heartbeats are refused until its beacon names that address)
#   deploy/admin.sh gateways | disable-gateway ID | enable-gateway ID | remove-gateway ID
#   deploy/admin.sh --target frankfurt beacon status   (beacon enroll, once, leave and status: a gateway's heartbeat to the hub; enroll starts its unit, and takes the hub's invite on standard input with --invite-stdin)
#
# SSH is the same as deploy/deploy.sh's: ubuntu@ELASTIC_IP from the target file, the key
# ~/.ssh/id_rsa (CT_SSH_KEY names another), the host key pinned in deploy/aws/known_hosts, no agent
# or port forwarding.
# bash 3.2 (macOS) or later.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
die() {
	printf 'admin.sh: %s\n' "$*" >&2
	exit 1
}
# shellcheck source=deploy/target.sh
source "${here}/target.sh"
name=
if [[ "${1:-}" = --target ]]; then # before the command alone: what follows the command is the command's
	[[ -n "${2:-}" ]] || die "--target needs a name, as in deploy/aws/NAME.env"
	name=$2
	shift 2
fi
load_target "${name}" "${here}/aws"
need_server

line="sudo -u ct /opt/ct/ct-gateway admin"
after=
if [[ "${1:-}" = beacon ]]; then
	[[ -n "${name}" ]] || die "the hub sends no heartbeat: name a gateway with --target"
	case ${2:-} in
	enroll) after=" && sudo systemctl restart ct-beacon.service" ;;
	once | leave | status) ;;
	*) die "beacon takes enroll, once, leave or status" ;;
	esac
	line="sudo -u ct /opt/ct/ct-gateway beacon $2 --config /var/lib/ct-beacon/constellation-beacon.json"
	shift 2
fi
for a in "$@"; do
	printf -v quoted '%q' "${a}"
	line="${line} ${quoted}"
done
line="${line}${after}"
# shellcheck disable=SC2029 # line is quoted for the remote shell above
exec ssh -i "${CT_SSH_KEY:-${HOME}/.ssh/id_rsa}" -o IdentitiesOnly=yes -o BatchMode=yes \
	-o StrictHostKeyChecking=yes -o "UserKnownHostsFile=${here}/aws/known_hosts" -o ConnectTimeout=10 \
	-o ForwardAgent=no -o ClearAllForwardings=yes \
	"${SSH_USER}@${ELASTIC_IP}" "${line}"
