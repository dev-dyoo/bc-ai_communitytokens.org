# Choosing a gateway safely: design and plan

**Goal:** A provider sees the community gateways, picks one, and the agent joins that one alone. Advances #57. Approved in outline by Sev on 23 December 2026: the person picks, and it has to be secure.

**Architecture:** The hub's `GET /api/constellation` is the list. `ct-agent gateways` shows it, and `ct-agent enroll CODE --gateway ID` turns an id into an address through it. The hub vouches for each address by tying the invite to it.

## Decisions

- **The person picks.** The agent never changes gateway by itself. It follows no redirect and obeys no message from a gateway that names another. Failover (#112) has its own design to come.
- **The id and the address are approved by the hub's steward, together.** `admin gateway-invite NOTE --id ID --url https://HOST` ties the invite to one id and one origin, and enrollment with any other is refused. The ids `vancouver`, `frankfurt` and `singapore` are held, so only an invite tied to that id enrolls it. `--untied` makes an invite tied to neither, and it has to be typed. What an invite is tied to goes to standard error. `admin gateway-invites` lists the unused ones without showing them, and `admin withdraw-gateway-invite REF` takes one back. A heartbeat that names another address is refused and changes nothing. A steward moves a gateway with `admin gateway-url ID URL`.
- **The list comes over HTTPS from the built-in hub address.** The agent checks every entry as it checks `--server`: https, a bare origin, no credentials; loopback only for a loopback hub. An entry that fails is left out, with a line that says so. Answers are capped in size and count. Names from the list are printed with control characters removed.
- **It says where you are going.** Before the code is redeemed, `enroll --gateway` prints the gateway's id and name, and its full address on a line of its own. The code is redeemed at that address alone, and the page's confirmation step stays.
- **One token, one gateway.** A box token goes only to the server saved beside it, as today; a test holds that. With `--gateway`, a supervisor's token goes along only when the configuration names that same server. A second gateway on one computer uses a second `--config`.
- **Nearest is a hint.** `ct-agent gateways` times one HTTPS request to each online gateway and marks the quickest. It chooses nothing. `--json` gives the same facts.
- **Old names stay:** `--server URL` works as before, and with `--gateway` it is a usage error.
- **The page asks first.** The enrollment form on `communitytokens.org` starts with "Choose your gateway": Vancouver, Frankfurt, Singapore, each with its state and boxes online, an enrolled one with its id and its place too, and the serving gateway chosen. The serving gateway's own entry has no place in this branch: `feat/zoomable-gateway-map` adds it with `admin gateway-place`, and the form shows it from then on. Picking another opens that gateway's own enrollment page at its own address (`https://frankfurt.communitytokens.org`), and its form names the gateway. No code, key or invite goes along, and no page posts an invite to another gateway.
- **An invite works on one gateway.** Each gateway keeps its invites in its own database, so this holds today; a test with two gateways pins it. `admin invite` prints the gateway's name and address with the invite, so the person knows where it goes. An invite the gateway does not know is refused with the gateway's name and advice to check which gateway sent it. The answer is the same for a mistyped invite, so it tells a guesser nothing.
- **Domain:** addresses are on communitytokens.org. communitytokens.com belongs to someone else and appears nowhere.

## Tasks

- [x] **1. The hub ties addresses.** `internal/store/constellation.go` (an added column with a default), `internal/gateway/constellation.go`, `admin.go`, `deploy/admin.sh` usage. Tests first: matching, other host, other port, other scheme, an old invite, a heartbeat that changes the address, a steward's move.
- [x] **2. The agent lists and enrolls.** A new `internal/agent/gateways.go`, `cmd/ct-agent/main.go`, `Version` to 0.1.23 with its test. Tests first: unknown id, offline gateway, http entry, entry with a path or user, redirect from the hub and from the gateway, oversized answer, hostile names, both flags together, the token staying with its server.
- [x] **3. The page.** The enrollment form in `web/`, with browser tests for one gateway, three gateways and a failed list.
- [x] **4. Docs.** ADR 0063 with the threats considered, `README.md`, `docs/architecture/5-*` or the page that covers enrollment.
- [x] **5. Review findings.** `feat/second-gateway` is merged in, for its install command with `CT_SERVER`. Invites tied to an id and an address, held city ids, the list and the withdrawal, one host rule for the hub and the agent, a gateway's texts cleaned, the supervisor's token, messages that name the gateway in use, the name `serve` was given in `admin invite`'s note, and tests for the line before the redeem and for bad addresses on the page.
- [x] **5b. Second review.** The run lock names the gateway, so a box moved while a run is open gets the commands that restart the agent, from `enroll` and from the run `install.sh` starts. The Windows steps take the gateway in `$server`. The version `ct-agent update` offers is cleaned. The host rule refuses the names private networks use, and ports outside 1 to 65535.
- [ ] **6. The hub's place on its own entry.** Done on `feat/zoomable-gateway-map`, which lands after this.
