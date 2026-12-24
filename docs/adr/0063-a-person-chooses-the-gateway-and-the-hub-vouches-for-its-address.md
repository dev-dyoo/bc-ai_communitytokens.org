# 0063. A person chooses the gateway, and the hub vouches for its address

## Status

Proposed

## Context

ADR 0052 gave the hub at communitytokens.org a list of community gateways. A
provider could read it on the dashboard, but `ct-agent` knew one built-in
address and `--server URL`, and the enrollment page spoke of one gateway. With
gateways in several cities (#57), a provider needs to see them and join one.

A box token, an enrollment code and an owner key are worth stealing, and a
gateway sees the calls it relays. So the way to a gateway has to be safe: the
person has to know which one they join, and the address has to be the one the
hub's steward approved. Before this decision, a gateway could change its
listed address in any heartbeat.

The maintainer decided on 23 December 2026: the person picks, an invite works
on one gateway, and each gateway has its own address under
communitytokens.org.

## Decision

This amends ADR 0052 on addresses.

**The person picks.** The agent never changes gateway by itself. It follows no
redirect: from the hub's list, the timing request, enrollment or the box's
connection. It obeys no message that names another gateway.

**The hub's steward approves each id and its address, together.**

- `admin gateway-invite NOTE --id ID --url https://HOST` ties the invite to one
  id and one origin. Enrollment with another of either is refused, and the
  invite stays unused.
- `vancouver`, `frankfurt` and `singapore` are held at the hub: an invite tied
  to that id is the only way to enroll it.
- `admin gateway-invite NOTE --untied` makes an invite tied to neither. Whoever
  holds it picks the id, a held one excepted, and the address. The flag has to be
  typed: a NOTE alone, one of `--id` and `--url`, an unknown flag and a bare
  address are refused.
- The command prints the invite alone on standard output, and what it is tied to
  on standard error.
- `admin gateway-invites` lists the unused invites with the id and the address
  of each, under a REF taken from the stored hash. It never shows an invite.
  `admin withdraw-gateway-invite REF` takes one back.
- The hub approves a host by the rule the agent lists one by, one function that
  both call. A name in another script goes in its ASCII form, `xn--...`.
- From enrollment on, the address is fixed. A heartbeat that names another is
  refused and changes nothing, its time included.
- `admin gateway-url ID URL` moves a gateway. Its heartbeats are refused until
  its beacon's configuration names the new address.

**The agent reads the list with care.**

- `ct-agent gateways` and `enroll --gateway ID` read `GET /api/constellation`
  over HTTPS from the hub address built into the agent, whatever the flags say.
- An answer above 1 MiB is refused, and 100 entries are read.
- Each address must be a bare `https://` origin on a public host name in ASCII
  letters, with a port from 1 to 65535 when it names one. An IP address, a name
  under an ending private networks use (`.local`, `.internal`, `.lan`,
  `.home.arpa` and the others in `internal/proto/host.go`), a path, a query or a
  user name leaves the entry out, with a line that says why. A hub on this computer may list this
  computer, for local runs.
- Names and places lose their control and direction characters and are cut at 80
  characters. A gateway declares its own name, so the id and the address are
  shown beside it, in the terminal and on the page.
- A gateway's other texts are cleaned the same way and cut at 1000 characters:
  its errors, its update notices, the version `ct-agent update` offers, why it closed a connection and a box's status.
  A confirmation code, a box name or a box token of the wrong shape ends the
  enrollment.

**Enrollment says where it goes.** `enroll --gateway` prints the gateway's id and
name, and its full address on a line of its own, before anything is sent there.
It redeems the code at that address alone. The confirmation step on the page
stays. `--server URL` works as before, and the two flags together are a usage
error. A gateway the list shows as offline is refused. A message that sends the
person back to enroll names the gateway in use.

**One token, one gateway.** A box token goes only to the server saved beside
it. That holds for a token from a supervisor too. When the configuration names
another server, enroll leaves the token out. With `--gateway`, it leaves the
token out as well when there is no configuration, and says so. With `--server`
and no configuration the token goes to that server, since the supervisor named
it. Enrolling on another gateway replaces the saved box, so enroll says so first.
A second gateway on one computer uses a second `--config`.

**A move takes a restart.** A `ct-agent run` that is open when its box moves to
another gateway goes on serving the first one, since that gateway still accepts
its token.

- The run lock's file names the gateway beside the process and the box: `PID BOX
  SERVER`.
- A second run ends with success only when the lock names its own box and its own
  gateway. The open run then takes the new enrollment by itself.
- With another box or gateway in the lock, the second run fails with the code
  `locked`. It names both gateways and prints the commands that restart the
  agent: `ct-agent stop`, then the installed service's own restart or
  `ct-agent run`.
- A lock from `ct-agent` before 0.1.23 names no gateway, so the second run cannot
  know where the box is served. It fails the same way and says so. A provider who
  enrolls again on the same gateway with an old agent open restarts it once, which
  starts the new version too.
- `enroll` prints the same words after it saves the configuration, and
  `install.sh` ends with the second run's exit status.

**Nearest is a hint.** `ct-agent gateways` times one request to each online
gateway and marks the quickest. It chooses none.

**The page asks first.** The enrollment form starts with "Choose your gateway".
The serving gateway is chosen. Another online one is a link to its own page at
its own address, sent with no referrer, so no invite, code, key or referral goes
along. A gateway's own page lists the gateways it knows, which on a gateway that
is no hub is itself.

**An invite works on one gateway.** Each gateway keeps its invites in its own
database. `admin invite` prints the invite alone on standard output, which
scripts read, and the gateway's name and address on standard error. Both come from
the settings: `serve` writes its address to `site_origin` and its
`--gateway-name` to `served_gateway_name` at each start, and `gateway_name` wins
when a steward has set it. An invite the gateway does not know is refused with
the gateway's name and advice to check which gateway sent it. A mistyped invite
gets the same words, so the answer tells a guesser nothing.

## Threats considered

| Threat | What stands against it | What is left |
|---|---|---|
| A listed gateway points its entry at another address | the steward approves the address; a heartbeat cannot change it | a steward who approves a wrong address |
| A gateway takes the id of another | an invite tied to one id and one address; the cities' ids are held | an untied invite: its holder can take any free id that is not held |
| A gateway takes the name of another | the id and the address are shown with the name, and the address has a line of its own at enrollment | a person who reads the name alone |
| Someone alters the list on the way | HTTPS to a built-in address, no redirects | the hub itself: whoever runs it decides the list |
| The list points at the person's own network | IP addresses and the names private networks use are refused | a public name that resolves to a private address: it must still present a valid certificate for that name, and it gets one plain request |
| A list or a gateway floods the terminal or writes over it | caps on size, count, text length and time; control characters removed from every text a gateway sends | a gateway's words are its own: an error or an update notice can still ask for something harmful |
| An enrollment code reaches the wrong gateway | the code goes to the chosen address alone, which is printed first and which the steward approved for that id | that gateway can redeem the code at the one that issued it and pass the confirmation code back. If the person then presses Confirm, it holds the box's token at the issuing gateway. Compare the printed address with the page's before Confirm |
| A box token reaches another gateway | it is sent to its own server alone, and no redirect is followed | with `--server`, a supervisor's token goes to the server the supervisor names |
| Calls go on through a gateway the person has left | the lock names the gateway an open run serves, and both `enroll` and the next run say so | the person has to restart the agent |
| A chosen gateway misbehaves | each gateway has its own tokens and invites, so it holds none of another's | it relays the calls to the box, and `ct-agent update` downloads the agent from it: join a gateway whose steward you trust |

## Consequences

- `ct-agent` 0.1.23 has the command and the flag. Older agents work as before.
- This needs ADR 0062's install command. A gateway other than the hub names itself
  in `CT_SERVER` in the command its page prints, so the code goes to the gateway
  that made it.
- `gateway_invites` gains the columns `public_url` and `approved_id`, empty on
  older rows. An invite made before this change is untied.
- Another city's id is held once its name is in `cityNames`
  (`internal/gateway/constellation.go`), which also keeps boxes off the name.
- A gateway that changes its address needs the hub's steward. Until then it
  shows offline after 3 minutes, at the address that was approved.
- The hub's own entry has the id `self`, as in ADR 0052, and the place that
  `admin gateway-place` set (ADR 0060).
- The dashboard's map reads a peer's boxes from the approved address (ADR 0060).
- Gateways enrolled before this change keep the address of their last heartbeat.

## Options turned down

- **The agent picks the nearest gateway.** The person would not know who relays
  their calls, and a gateway could draw boxes by answering fast.
- **Moving a box when its gateway fails.** Failover (#112) needs its own design.
- **A signed list.** The agent has one built-in address and reads the list from
  it over HTTPS. A signature by the same hub would guard against nothing more
  until the list is served from elsewhere.
- **`install.sh` stops the open run itself.** Calls may be in flight, and the
  person may want the box to stay where it is until they end.
- **The hub's page posts an invite to another gateway.** One page would then
  handle every gateway's invites.
