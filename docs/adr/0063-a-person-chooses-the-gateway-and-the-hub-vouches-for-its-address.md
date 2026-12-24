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

**The hub's steward approves each address.**

- `admin gateway-invite NOTE --url https://HOST` ties the invite to one origin,
  and enrollment from another is refused with the invite left unused. An invite
  made without `--url` takes the address it is used with.
- From enrollment on, the address is fixed. A heartbeat that names another is
  refused and changes nothing, its time included.
- `admin gateway-url ID URL` moves a gateway. Its heartbeats are refused until
  its beacon's configuration names the new address.

**The agent reads the list with care.**

- `ct-agent gateways` and `enroll --gateway ID` read `GET /api/constellation`
  over HTTPS from the hub address built into the agent, whatever the flags say.
- An answer above 1 MiB is refused, and 100 entries are read.
- Each address must be a bare `https://` origin on a public host name in ASCII
  letters. An IP address, a local name, a path, a query or a user name leaves
  the entry out, with a line that says why. A hub on this computer may list this
  computer, for local runs.
- Names and places lose their control and direction characters and are cut at 80
  characters. A gateway declares its own name, so the id and the address are
  shown beside it.

**Enrollment says where it goes.** `enroll --gateway` prints the gateway's name
and full address before anything is sent there, and redeems the code at that
address alone. The confirmation step on the page stays. `--server URL` works as
before, and the two flags together are a usage error. A gateway the list shows
as offline is refused.

**One token, one gateway.** A box token goes only to the server saved beside
it. That now holds for a token from a supervisor too: when the configuration
names another server, enroll leaves the token out. Enrolling on another gateway
replaces the saved box, so enroll says so first. A second gateway on one
computer uses a second `--config`.

**Nearest is a hint.** `ct-agent gateways` times one request to each online
gateway and marks the quickest. It chooses none.

**The page asks first.** The enrollment form starts with "Choose your gateway".
The serving gateway is chosen. Another online one is a link to its own page at
its own address, sent with no referrer, so no invite, code, key or referral goes
along. A gateway's own page lists the gateways it knows, which on a gateway that
is no hub is itself.

**An invite works on one gateway.** Each gateway keeps its invites in its own
database. `admin invite` prints the invite alone on standard output, which
scripts read, and the gateway's name and address on standard error. The address
comes from the `site_origin` setting, which `serve` writes at each start. An
invite the gateway does not know is refused with the gateway's name and advice
to check which gateway sent it. A mistyped invite gets the same words, so the
answer tells a guesser nothing.

## Threats considered

| Threat | What stands against it | What is left |
|---|---|---|
| A listed gateway points its entry at another address | the steward approves the address; a heartbeat cannot change it | a steward who approves a wrong address |
| A gateway takes the name of another | the id and the address are shown with the name | a person who reads the name alone |
| Someone alters the list on the way | HTTPS to a built-in address, no redirects | the hub itself: whoever runs it decides the list |
| The list points at the person's own network | IP addresses and local names are refused | a public name that resolves to a private address: it must still present a valid certificate for that name, and it gets one plain request |
| A list floods the agent or the terminal | caps on size, count, text length and time; control characters removed | |
| An enrollment code reaches the wrong gateway | the code goes to the chosen address alone, and means nothing elsewhere | |
| A box token reaches another gateway | it is sent to its own server alone, and no redirect is followed | |
| A chosen gateway misbehaves | each gateway has its own tokens and invites, so it holds none of another's | it relays the calls to the box, and `ct-agent update` downloads the agent from it: join a gateway whose steward you trust |

## Consequences

- `ct-agent` 0.1.23 has the command and the flag. Older agents work as before.
- `gateway_invites` gains the column `public_url`, empty on older rows.
- A gateway that changes its address needs the hub's steward. Until then it
  shows offline after 3 minutes, at the address that was approved.
- The hub's own entry has the id `self`, as in ADR 0052.
- Gateways enrolled before this change keep the address of their last heartbeat.

## Options turned down

- **The agent picks the nearest gateway.** The person would not know who relays
  their calls, and a gateway could draw boxes by answering fast.
- **Moving a box when its gateway fails.** Failover (#112) needs its own design.
- **A signed list.** The agent has one built-in address and reads the list from
  it over HTTPS. A signature by the same hub would guard against nothing more
  until the list is served from elsewhere.
- **The hub's page posts an invite to another gateway.** One page would then
  handle every gateway's invites.
