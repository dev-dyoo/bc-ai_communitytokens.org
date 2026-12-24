# Choosing a gateway safely: design and plan

**Goal:** A provider sees the community gateways, picks one, and the agent joins that one alone. Advances #57. Approved in outline by Sev on 23 December 2026: the person picks, and it has to be secure.

**Architecture:** The hub's `GET /api/constellation` is the list. `ct-agent gateways` shows it, and `ct-agent enroll CODE --gateway ID` turns an id into an address through it. The hub vouches for each address by tying the invite to it.

## Decisions

- **The person picks.** The agent never changes gateway by itself. It follows no redirect and obeys no message from a gateway that names another. Failover (#112) has its own design to come.
- **The address is approved by the hub's steward.** `admin gateway-invite NOTE --url https://HOST` ties the invite to one origin, and enrollment from any other is refused. A heartbeat that names another address is refused and changes nothing. A steward moves a gateway with `admin gateway-url ID URL`. An invite made without `--url` works as today and fixes the address at enrollment.
- **The list comes over HTTPS from the built-in hub address.** The agent checks every entry as it checks `--server`: https, a bare origin, no credentials; loopback only for a loopback hub. An entry that fails is left out, with a line that says so. Answers are capped in size and count. Names from the list are printed with control characters removed.
- **It says where you are going.** Before the code is redeemed, `enroll --gateway` prints the gateway's name and full address. The code is redeemed at that address alone, and the page's confirmation step stays.
- **One token, one gateway.** A box token goes only to the server saved beside it, as today; a test holds that. A second gateway on one computer uses a second `--config`.
- **Nearest is a hint.** `ct-agent gateways` times one HTTPS request to each online gateway and marks the quickest. It chooses nothing. `--json` gives the same facts.
- **Old names stay:** `--server URL` works as before, and with `--gateway` it is a usage error.
- **The page asks first.** The enrollment form on `communitytokens.org` starts with "Choose your gateway": Vancouver, Frankfurt, Singapore, each with its place, state and boxes online, and the serving gateway chosen. Picking another opens that gateway's own enrollment page at its own address (`https://frankfurt.communitytokens.org`), and its form names the gateway. No code, key or invite goes along, and no page posts an invite to another gateway.
- **An invite works on one gateway.** Each gateway keeps its invites in its own database, so this holds today; a test with two gateways pins it. `admin invite` prints the gateway's name and address with the invite, so the person knows where it goes. An invite the gateway does not know is refused with the gateway's name and advice to check which gateway sent it. The answer is the same for a mistyped invite, so it tells a guesser nothing.
- **Domain:** addresses are on communitytokens.org. communitytokens.com belongs to someone else and appears nowhere.

## Tasks

- [ ] **1. The hub ties addresses.** `internal/store/constellation.go` (an added column with a default), `internal/gateway/constellation.go`, `admin.go`, `deploy/admin.sh` usage. Tests first: matching, other host, other port, other scheme, an old invite, a heartbeat that changes the address, a steward's move.
- [ ] **2. The agent lists and enrolls.** A new `internal/agent/gateways.go`, `cmd/ct-agent/main.go`, `Version` to 0.1.23 with its test. Tests first: unknown id, offline gateway, http entry, entry with a path or user, redirect from the hub and from the gateway, oversized answer, hostile names, both flags together, the token staying with its server.
- [ ] **3. The page.** The enrollment form in `web/`, with browser tests for one gateway, three gateways and a failed list.
- [ ] **4. Docs.** ADR 0063 with the threats considered, `README.md`, `docs/architecture/5-*` or the page that covers enrollment.
