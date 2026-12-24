# 0062. One set of scripts deploys every city's gateway, each at its own address

## Status

Proposed

## Context

One gateway runs today, in AWS `ca-central-1`, at `communitytokens.org`. The
deploy scripts named that server and that domain in their own lines, so a
second gateway needed a second copy of them (#56, #386). Gateways in Frankfurt
and Singapore are next.

Three things make a second gateway more than a second server:

- `install.sh` enrolls at `communitytokens.org` unless `CT_SERVER` names
  another gateway. A code from another gateway would be redeemed at the wrong
  one.
- The heartbeat to the hub (ADR 0052) calls out, and `ct-gateway.service`
  reaches loopback alone.
- The script that makes a server also writes DNS, in the zone that holds the
  hub's own address.

The maintainer approved the plan
`docs/superpowers/plans/2026-12-23-regional-gateways.md` on 23 December 2026.

## Decision

- **Each gateway stands alone.** It has its own server, region, SQLite file,
  keys, invites and backup bucket. An invite, a code or a key works at the
  gateway that issued it.
- **City addresses under `communitytokens.org`:** `frankfurt` and `singapore`
  for the new gateways, and `vancouver` as a second address of the hub. A box
  at Frankfurt is `<box>.frankfurt.communitytokens.org`. The three names are
  reserved, so no box can take one.
- **A target file names a gateway.** `deploy.sh`, `admin.sh`,
  `restore-check.sh`, `create-infra.sh` and `create-backup.sh` take
  `--target NAME` and read `deploy/aws/NAME.env` and
  `deploy/aws/NAME.backup.env`. Without it they work on the hub, and its deploy
  uploads the checkout's files as they are.
- **A target cannot take the hub's address.** `deploy/target.sh` accepts one
  domain for a target, `NAME.communitytokens.org`, and refuses the names the
  hub answers. In `create-infra.sh` one function writes DNS. It reads the names
  out of the change itself and refuses the whole change when one is not the
  gateway's domain or `*.` that domain.
  `scripts/test/test_create_infra.sh` tests both, and that a run for a new
  region leaves the hub's two records as they were.
- **A new server's host keys come from its console**, which AWS gives over its
  own signed API, and `create-infra.sh` pins them in `deploy/aws/known_hosts`.
- **The domain is filled in at deploy time.** For a target, `deploy.sh` makes a
  temporary copy of the Caddyfile, `ct-gateway.service` and `remote.sh` with
  the target's domain and name, and stops when one of them has no place for it.
- **The heartbeat has a unit of its own, `ct-beacon.service`.** It may reach
  the internet and the local gateway, and no private or cloud metadata address.
  The database folder is out of its sight; its config is in
  `/var/lib/ct-beacon`. It starts once the gateway is enrolled at the hub. A
  deploy and a rollback restart it, after the release is healthy, so it runs
  the live binary. A fault there prints a warning. The hub gets no such unit.
- **A gateway other than `communitytokens.org` names itself in its commands:**
  `curl -fsSL https://frankfurt.communitytokens.org/install.sh | CT_SERVER=https://frankfurt.communitytokens.org sh -s -- CODE`.
  The hub's command stays as it was.
- **`serve --alias HOST` answers a second address.** A page load there gets a
  temporary redirect to the same path on the site's own address, so saved keys
  and sessions stay on one origin. The API, `/install.sh`, `/dl/`, `/mcp` and
  the agents' connections answer directly, since `ct-agent` follows no
  redirect.
- **`serve --gateway-name TEXT`** gives the name the pages show until
  `admin gateway-name` sets one, so a new gateway is right from its first page.
  The pages themselves name no city.

## Consequences

- Adding a region is a target file, a reserved name and the steps in
  `docs/operations.md`, "Adding a region".
- A key, an invite or a call stays with one gateway. Routing between gateways
  is still planned (#58).
- The hub's `*.communitytokens.org` record already covers
  `vancouver.communitytokens.org`, so that address needs no DNS change.
- The new addresses are under the hub's domain. They are other origins to a
  browser, and the hub's page policy already allows calls to any host under its
  domain.
- Let's Encrypt limits new certificates for each registered domain, and all
  the gateways share one. Many new boxes in one week, over all gateways, can
  reach it.
- All gateways share one AWS account, one DNS zone and one operator. The
  scripts keep them apart; the account does not.
- A deploy goes to one gateway at a time, so gateways can run different
  releases for a while.
- The first deploy to a server has no earlier release to go back to. When its
  check fails, the release stays in place and the scripts say what to do next.
- `today` on the dashboard is counted from midnight in Vancouver on every
  gateway.

## Options turned down

- **A copy of `deploy/` for each region.** Copies drift, and a fix would need
  to land in each.
- **Templates for every deploy file.** The hub's files would then be rendered
  too, and its deploy would change for a feature it does not use.
- **One address with DNS that picks the nearest gateway.** A code or a key
  works at one gateway, so a person must land on the gateway they chose.
- **Starting the heartbeat inside `ct-gateway serve`.** ADR 0052 turned it
  down: the gateway would need to reach the internet.
- **A permanent redirect for the alias.** Browsers keep one, and Vancouver may
  get a server of its own.
- **`ssh-keyscan` for the host keys.** It trusts whoever answers first.
