# Regional gateways: design and plan

**Goal:** The same scripts deploy Vancouver, Frankfurt and Singapore. Advances #56 and #386. Approved by Sev on 23 December 2026.

**Architecture:** Each gateway is a separate server with its own SQLite file, domain, keys and backup bucket. A target file in `deploy/aws/` names it. The hub stays the default target and its deploy uploads the same bytes as before. Built on `feat/offsite-backup`.

| Target | Region | Domain | Name | Id |
|---|---|---|---|---|
| (default) | ca-central-1 | communitytokens.org, also vancouver.communitytokens.org | Vancouver Community Gateway | the hub |
| `frankfurt` | eu-central-1 | frankfurt.communitytokens.org | Frankfurt Community Gateway | frankfurt |
| `singapore` | ap-southeast-1 | singapore.communitytokens.org | Singapore Community Gateway | singapore |

## Decisions

- **Targets:** `deploy.sh`, `admin.sh`, `create-infra.sh` and the backup scripts take `--target NAME` and read `deploy/aws/NAME.env`, which adds `DOMAIN`. Without it they read `infra.env` as today.
- **The hub's address is safe:** `create-infra.sh` refuses to write any DNS name that is not the target's domain or `*.` that domain, and refuses the apex for any target but the hub. A test proves a `frankfurt` run cannot change `communitytokens.org` or `*.communitytokens.org`. `--dry-run` prints each change and makes none.
- **Order for a new host:** server, address, DNS, host keys, then deploy, because the first health check needs a certificate. A failed first deploy has no release to go back to, so the script says what to do next.
- **Rendering:** for a target other than the hub, the domain is filled into a temporary copy of the Caddyfile, the unit and `remote.sh`.
- **Beacon:** `deploy/ct-beacon.service` runs `beacon run` as its own unit with egress, as ADR 0052 asks, started only when its config exists, and restarted by a deploy so it runs the new binary. The gateway's unit keeps its egress closed.
- **Install command:** a gateway other than the default prints a command that names itself: `curl -fsSL https://frankfurt.communitytokens.org/install.sh | CT_SERVER=https://frankfurt.communitytokens.org sh -s -- CODE`. The update notice and the page's update command do the same. The hub's command is unchanged.
- **City addresses, .org only.** Sev set `vancouver`, `frankfurt` and `singapore` on 23 December 2026. communitytokens.com belongs to someone else, so it appears nowhere in code, pages or scripts.
- **Vancouver's address:** `serve --alias HOST` answers a second name. On it a page load goes to the same path on `communitytokens.org`, so saved keys and sessions stay on one origin. The API, `/install.sh`, `/dl/` and the agent's connection answer there directly, since the agent follows no redirect. The hub's unit passes `--alias vancouver.communitytokens.org`, and the certificate check approves that name. Every address in use today goes on working.
- **Names:** `vancouver`, `frankfurt` and `singapore` are reserved as box names.
- **Page copy:** text that names Vancouver or the hub on every gateway takes the gateway's own name.

## Tasks

- [ ] **1. Targets and guards.** The scripts above, with tests against stub `aws`, `ssh` and `curl`. The hub's uploads are compared byte for byte with those of the previous scripts.
- [ ] **2. Beacon unit.** Unit, install, restart, rollback, tests in `scripts/test/test_remote_switch.sh`.
- [ ] **3. Install command, the alias, reserved names, copy.** Tests first in `internal/gateway`, `web` and `scripts/test/test_install.sh`.
- [ ] **4. Docs.** ADR 0062, a runbook in `docs/operations.md` for adding a region, and the diagrams: `docs/architecture/1-system-context.md` (enrollment, heartbeats and listing are built, routing between gateways is planned), `2-containers.md`, `4-deployment.md`, `6-security-privacy-and-limits.md`. Frankfurt and Singapore are marked planned until they run.

Nothing in this plan creates an AWS resource. Sev sees the exact list first.
