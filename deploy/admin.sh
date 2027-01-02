#!/bin/bash
# Runs `ct-gateway admin COMMAND [ARG...]` on the gateway host over SSH, as the gateway's user ct,
# against the live database. Changes apply at once, the token limits, the per-key rate limit, require-vouch, the donate link and the
# gateway name within 2 seconds, health-order, box-health-reset and pool-trial stop within 15; the gateway needs no restart. An invite prints here once, with the gateway it works on: only its hash is stored.
#
# Usage: deploy/admin.sh [--target NAME] COMMAND [ARG...]     (with no COMMAND it lists the commands)
#   --target NAME works on the gateway in deploy/aws/NAME.env, where the hub is the default (ADR 0062)
#   deploy/admin.sh invite "Sev's laptop"
#   deploy/admin.sh invite-tree [BOX]              (who invited whom, with the day each box joined and its first call for another key)
#   deploy/admin.sh owner-invites [PLACES [DAYS [BOXES]]]   (the invites that box owners make: places a box has, 3 until set; days a new one works, 30 until set; boxes they all bring in 24 hours, 50 until set; 0 places turns them all off at once; alone it shows the numbers)
#   deploy/admin.sh owner-invites --clear          (back to 3, 30 and 50)
#   deploy/admin.sh invites-off BOX [--branch] | invites-on BOX [--branch]   (stops invites from one box, or from it and every box below it in the tree with their open ones ended; lets them again)
#   deploy/admin.sh void-invites BOX               (ends one box's open invites)
#   deploy/admin.sh key-rate 40
#   deploy/admin.sh max-tokens 2048     (the answer cap, 1 to 32768; 4096 until set)
#   deploy/admin.sh thinking-tokens 8192   (the limit for a call that thinks, 1 to 32768; by each box's speed and context until set)
#   deploy/admin.sh thinking-tokens off    (a call that thinks keeps the answer cap)
#   deploy/admin.sh rate-limit 600 10000   (calls per key a minute and in 24 hours; 120 and 2000 until set)
#   deploy/admin.sh rate-limit --clear     (back to 120 and 2000)
#   deploy/admin.sh rate-limit --key ID 600 10000 --for 7d   (one key's own limits until the end time; --for 1m to 30d)
#   deploy/admin.sh rate-limit --key ID --clear              (that key gets the gateway-wide limits again)
#   deploy/admin.sh rate-limit --show                        (the stored and in-force limits, and each key's own with its end time)
#   deploy/admin.sh require-vouch on|off   (for an incident: while on, every box and browser tab takes vouched keys and box owners only; off until set)
#   deploy/admin.sh disable-key ID         (by id or ledger label: box calls and /mcp answer 401 to the key)
#   deploy/admin.sh enable-key ID          (by id or ledger label; a box's retired owner key stays disabled)
#   deploy/admin.sh key-info ID            (one key's record, vouches and ledger rows by box and status; no hash, address or secret)
#   deploy/admin.sh top-keys [DAYS]        (the 20 keys with the most ledger rows over DAYS days; 7 by default)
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
#   deploy/admin.sh feature-off BOX               (takes the box off the front page from the next request: the hero of the day, the windows and the lines; its card and its Hero Profile stay)
#   deploy/admin.sh feature-on BOX                (shows it there again, with its place in the queue for hero of the day)
#   deploy/admin.sh performance                   (every shared model by kind of work, in rank order: the score the pool draws its order from, and what it is made of)
#   deploy/admin.sh box-health [HOURS]            (per box and model: calls, faults, abandoned chats, other cancels, time to the first answer word, score and share of auto; 24 hours by default)
#   deploy/admin.sh box-health-reset BOX          (puts the box back on the starting score, for all its models, as after a repair; its ledger rows stay)
#   deploy/admin.sh health-order on|off           (whether the pool draws better boxes first more often; off orders it by load alone; on until set)
#   deploy/admin.sh pool-trial start aa|ab DAYS   (tests the pool's order for "auto" chats in random blocks of ten minutes: aa runs today's order against itself, ab against one that ranks boxes by the wait for a whole answer; docs/operations.md, "Testing the pool's order")
#   deploy/admin.sh pool-trial stop [WHY] | pool-trial status | pool-trial report [last]   (ends the test; how far it is; the last test's result, from 15 minutes after its end, and with last that of the test before it)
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
#   deploy/admin.sh showcase-queue                (what makers sent that waits for a decision, each with its REVISION; docs/operations.md, "The showcase queue")
#   deploy/admin.sh showcase-picture REVISION > cover.png   (a version's cover, a PNG or a JPEG; refused when it would go to the terminal)
#   deploy/admin.sh showcase-approve REVISION [--pool]      (puts that version on the showcase; --pool gives the lime strip, once you have seen the calls)
#   deploy/admin.sh showcase-ask REVISION "REASON" | showcase-decline REVISION "REASON"   (the maker reads the reason)
#   deploy/admin.sh showcase-decline-key LABEL "REASON"     (declines every version of one key that waits or was sent back; live ones stay)
#   deploy/admin.sh showcase-remove NAME          (takes an entry off the showcase from the next request on)
#   deploy/admin.sh showcase-page-remove PAGE     (takes a page published through the API down for good, by its id or the address of its preview; docs/operations.md, "Showcase pages and disk space")
#   deploy/admin.sh showcase-page-room [PUBLISHER_MIB TOTAL_MIB]   (what the pages of one publisher and all pages may hold, 200 and 500 MiB until set, up to 10240; alone it shows the totals and what is used)
#   deploy/admin.sh showcase-page-room --clear    (back to 200 and 500)
#   deploy/admin.sh showcase-dress REVISION|NAME [--letters NAME] [--place top|foot] [--side 1-48] [--closer 100-160] [--at X,Y]   (how a maker's box looks; without values it prints that)
#   deploy/admin.sh showcase-box REVISION > box.png         (the dressed front of a version's box; refused when it would go to the terminal)
#   deploy/admin.sh showcase-feature NAME [--days N | --until-stopped] [--big] [--no-premiere] | showcase-unfeature NAME   (first of the makers' boxes, for 14 days unless you say; opens it with a premiere unless you say)
#   deploy/admin.sh showcase-premiere-end NAME    (ends an entry's premiere; its link leads to the entry's page from then on)
#   deploy/admin.sh showcase-undo NAME | showcase-forget NAME   (takes the last decision on an entry back, within 30 minutes; or deletes what it dropped at once)
#   deploy/admin.sh desk-code LABEL               (a code for one new passkey of the steward's desk; it prints here once and works for 10 minutes; docs/operations.md, "The steward's desk")
#   deploy/admin.sh desk-passkeys | desk-passkey-remove N | desk-close   (the passkeys that open the desk; ends one, as for a lost phone; ends every session)
#   deploy/admin.sh desk-log [DAYS]               (who decided what on the showcase; 30 days by default)
#   deploy/admin.sh gateway-invite NOTE --id ID --url https://HOST   (one-time invite for another community gateway to enroll in the Constellation, tied to that id and that address together; the invite is alone on standard output, and what it is tied to is on standard error)
#   deploy/admin.sh gateway-invite NOTE --untied  (one tied to neither: whoever holds it picks both, a city's id excepted)
#   deploy/admin.sh gateway-invites | withdraw-gateway-invite REF   (lists the unused gateway invites by a REF, never the invite, and takes one back)
#   deploy/admin.sh gateway-url ID https://HOST   (moves an enrolled gateway to another address; its heartbeats are refused until its beacon names that address)
#   deploy/admin.sh gateways | disable-gateway ID | enable-gateway ID | remove-gateway ID
#   deploy/admin.sh --target frankfurt beacon status   (beacon enroll, once, leave and status: a gateway's heartbeat to the hub; enroll starts its unit, and takes the hub's invite on standard input with --invite-stdin)
#
# SSH is the same as deploy/deploy.sh's: SSH_USER@SSH_HOST (by DNS name) from the target file,
# the key ~/.ssh/id_rsa (CT_SSH_KEY names another), the host key pinned in known_hosts, no agent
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
# The gateway refuses a terminal too, but over SSH it writes to a pipe.
if [[ ("${1:-}" = showcase-picture || "${1:-}" = showcase-box) && -t 1 ]]; then
	die "a picture goes to a file: deploy/admin.sh $1 REVISION > cover.png"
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
	-o StrictHostKeyChecking=yes -o CheckHostIP=no -o "Port=${SSH_PORT}" \
	-o "UserKnownHostsFile=${target_known_hosts}" -o ConnectTimeout=10 \
	-o ForwardAgent=no -o ClearAllForwardings=yes \
	"${SSH_USER}@${SSH_HOST}" "${line}"
