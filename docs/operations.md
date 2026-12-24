# Operations

How merges, gate changes, flaky tests, the change freeze, CI outages,
switching a box off, the nightly backups, adding a region, the receipt key and
the catalog refresh work.
`CONTRIBUTING.md` covers the everyday path.

## Merges and repository settings

- Pull request titles follow the commit subject format, because a squash merge
  takes the title as its subject. The commit-msg hook checks local commits
  only, so the title is the author's to check. A merge commit keeps each
  commit's own subject, so the hook covers those.
- CI (`.github/workflows/ci.yml`) runs on every push to every branch, and the
  pull request shows the checks of its head commit. `ci-status` is the one
  summary check: it passes only when every gate job succeeded, counting a
  skipped `selftest` as success only when no gate file changed.
- The pull request merges, with a squash merge or a merge commit, once
  `ci-status` is green on the head commit. Agents open and update pull
  requests; the command guard denies them `gh pr merge`.
- The repository settings that allow squash merges and merge commits (rebase
  merges stay off) and delete the branch on merge are applied by
  `scripts/repo-settings.sh` and recorded in `docs/repo-settings.md`. Branch
  protection and required checks wait for the nonprofit Team plan (ADR 0006).

## Gate changes

The gate files are `check.sh`, `test.sh`, `.gitleaks.toml`, `.golangci.yml`,
`go.mod`, `internal/agent/agent.go` (its Version line, which
`scripts/build.sh` and `deploy/deploy.sh` read) and everything under
`scripts/`, `.githooks/`, `.claude/`, `tools/`, `.github/`, `deploy/` and
`testdata/secrets/`. They are every file a selftest (`scripts/test/*.sh`)
tests or reads, and `GATE_FILES_RE` in `check.sh` lists them;
`scripts/test/test_check.sh` fails when a selftest reads a file the pattern
leaves out. A change to any of them makes CI run `selftest`, and the pull
request's Gate changes section says what changed and why.

- `scripts/coverage-floor` rises as coverage grows; lowering it needs an ADR.

## Flaky tests

`./check.sh test` runs `go test -race -shuffle=on -count=1`, and the nightly
soak runs the gateway's tests 20 times. A failing run prints its order as
`-test.shuffle <seed>`, and `go test -race -count=1 -shuffle=<seed> <package>`
replays that order for the whole package.

A test that fails some of the time gets its cause fixed the same day. When
that cannot happen the same day, quarantine it:

1. Open an issue with the test's name, the seed, the command that replays it
   and the failure output.
2. Skip the test with a message naming both:
   `t.Skip("flaky: #<issue>, seed <seed>")`.
3. Fix the cause from the issue, and remove the skip in the same change.

Retry loops in tests, and reruns until a run passes, are out.

## The change freeze and demo day

The demo is on Wednesday 16 December 2026 at the Vancouver AI Meetup.

- From Tuesday 15 December 2026 at 18:00 Pacific, main and build/demo take
  only fixes for findings from the rehearsal, each with a green
  `ci-status`; on main each arrives through a pull request. Other changes
  belong to the post-demo plan.
- On 16 December, Vancouver time, `deploy/deploy.sh` refuses deploys and
  rollbacks unless `--demo-day-override` is passed in a person's own terminal.
  `--status` and `--follow` work on any day. The command guard denies the
  flag to agents.
- `deploy/deploy.sh` requires at least one `ci-status` check run on the
  deployed commit, every one successful. A failed or cancelled attempt refuses
  that commit for good, a re-run's pass included, and the way out is a new
  commit; off main a `workflow_dispatch` cancels the push run still going on
  the same branch (group `ci-<ref>-latest`, `cancel-in-progress`), which
  counts as one.
- `deploy/deploy.sh` also requires the commit on `origin/main`, read with
  `git ls-remote` after a pruning fetch. Until the `deploy.sh` on
  `origin/main` holds the release gate's line,
  `readonly RELEASE_GATE=origin-main`, a commit on `origin/build/demo`
  deploys too. The rule tightens on its own when the pull request that
  carries the line merges to main; a commit on any other branch never
  deploys (definition of done, item 7; `scripts/test/test_deploy_gate.sh`).

## When CI cannot run

The organization's Actions allowance on the Free plan is 2,000 Linux
minutes a month (ADR 0006), counted from the first of the month. When they
are used up and the Actions spending limit is $0, GitHub stops running
jobs, so no new commit gets a green `ci-status`, and `deploy/deploy.sh`
refuses every deploy. `--demo-day-override` lifts only the demo-day
refusal, and no flag gets past the release gate.

The way back:

1. Read the month's use, in the organization's Billing and licensing
   settings or with the read-only call
   `gh api organizations/economyofwisdom/settings/billing/usage/summary`.
2. An organization owner raises the organization's Actions spending limit
   above $0, or the allowance resets on the first of the month.
3. Push a new commit. A failed attempt refuses its commit for good, so a
   re-run of the old one cannot pass the gate. When the code needs no
   change, an empty commit serves:
   `git commit --allow-empty -m "ci: run the gates again"`. On main it
   arrives through a pull request.
4. Wait for `ci-status` to pass on the new commit, then deploy.

A CI run bills 14 to 15 minutes: nine jobs, each rounded up to the whole
minute (read on 11 December 2026, when December's use stood at 353
minutes). Read the remaining minutes before the freeze on Tuesday 15
December 2026.

## Raising the key limit before an event

The gateway allows 5 new consumer keys per client address each hour by
default. Attendees at a meetup or workshop share the venue Wi-Fi address, so
the sixth person hits a 429 refusal unless the steward raises the limit first.

Before an event starts, run:

```
deploy/admin.sh key-rate 100
```

Pick a whole number `N` that covers the expected room size. The setting writes
to SQLite and applies to the next `POST /api/keys` call without restarting the
gateway. Once the event ends, return the limit to its default:

```
deploy/admin.sh key-rate 5
```

## Switch a box off

Switch a box off to stop its calls until a problem is understood, and bring
it back later: wrong answers, text from one caller showing up in another's
answer, or a producer who asks for a pause. The steward runs, from a
computer with SSH to the host:

```
deploy/admin.sh box-off NAME
deploy/admin.sh box-on NAME
```

- `box-off NAME` applies to new calls at once, and to calls waiting in the
  box's queue: the box host answers 503 "box offline" and writes a 503 ledger
  row, and the pool sends the box no call. A call already running goes on
  until it ends or the hub closes the connection. Within 15 s the hub closes
  the agent's connection, and the site shows the box offline, the way it
  draws any box whose agent has gone. Its card, badges and ledger rows stay.
- The agent's reconnects get 503 "box switched off by the gateway steward".
  ct-agent keeps trying, 1, 2, 4 and up to 30 s apart, and the producer's
  terminal prints
  `disconnected (connection closed); reconnecting in 1s`, then
  `could not connect (the gateway answered 503); reconnecting in 2s` and so
  on. The producer does nothing.
- `box-on NAME` clears the switch. A running agent connects at its next try,
  within 30 s, and the box shows online again.
- Each command prints what it did, or that the box is already in that state.
  The error `no box NAME` means that name is not enrolled.

`disable-box NAME` is for a box that leaves for good: it hides the card and
the ledger rows, ct-agent stops at its next connect with "the operator has
disabled NAME", and no command undoes it. `box-off` and `box-on` refuse a
disabled box. The decision is ADR 0036.

## Per-key call limits

Each consumer key gets 120 calls in any minute and 2,000 in any 24 hours by
default. Calls to boxes count (chat, images, speech, transcriptions and videos), and
so do a browser tab's chat calls and plugin tool calls. A key past either
figure gets 429 "rate limit". The steward sets other figures, from a computer
with SSH to the host:

```
deploy/admin.sh rate-limit PER_MIN PER_DAY
deploy/admin.sh rate-limit --clear
```

- `PER_MIN` is 1 to 10,000 and `PER_DAY` is `PER_MIN` to 1,000,000. The
  command writes `rate_limit_per_minute` and `rate_limit_per_day` to the
  settings table.
- The gateway reads the setting at most once in 2 seconds, so a change applies
  within that time, with no restart. The counts themselves live in the
  gateway's memory, and a restart clears them.
- `--clear` returns to the defaults.
- `/api/site` gives the limits in force as `rate_per_minute` and
  `rate_per_day`, and the landing page shows them.
- `/mcp` counts each key in its own window, 300 requests a minute, and this
  setting leaves it as it is.

The decision is ADR 0039.

## Tools and nodes

The steward runs these with `deploy/admin.sh`. Each writes its record to the
database. The permission chain reads it on every plugin tool call, so each
switch applies on the next call, with no restart.

| Command | Its effect on the next call |
|---|---|
| `pause-tools on` | Sets `tools_paused` in the settings table. Every plugin tool call is refused and keyed tool lists show no plugin tool. `pause-tools off` sets it back. |
| `disable-plugin NAME` | Marks the plugin disabled. Calls to it are refused and lists leave it out. `enable-plugin NAME` clears the mark. |
| `disable-node NAME` | Marks the node disabled. The chain sends it no call, and its connection closes at its next heartbeat, within 15 s, and it cannot connect. `enable-node NAME` lets it connect again. |
| `unbind-plugin NAME NODE` | Removes the record that NODE may run that plugin. A plugin with hosts runs on bound nodes alone. |
| `revoke-vouch key ID [BY]` | Revokes one voucher's vouch for a key. A key with no vouch that counts, and no enabled box of its own, is refused. |
| `revoke-vouch node NAME [BY]` | Revokes one voucher's vouch for a node. A node with no vouch that counts gets no call. |
| `disable-key ID` | Marks the key disabled: `/mcp` answers 401 to it. |

Setting up a node:

1. `add-node NAME` prints the node's `cte_` token once. Give it to the node's
   operator by a private route; the gateway stores its hash alone.
2. `vouch node NAME` records the steward's vouch, and `vouch node NAME BOX`
   records a box's.
3. `approve-plugin FILE` approves a manifest that passes `plugin.Parse`. It
   refuses an input schema that holds a `$ref`, `$dynamicRef` or `$defs` key,
   in any case, or nests deeper than 32 levels, and the error names the tool and the rule
   (ADR 0025). Approving again replaces the
   earlier manifest of that name and keeps its disabled mark. When the new
   manifest's hosts, schemes, ports or methods differ, the plugin's bindings
   are removed and the command names the nodes. The command prints the
   module hash and the manifest hash. A node runs the plugin only with a
   byte-for-byte copy of that manifest (ADR 0023).
4. `bind-plugin NAME NODE` records that NODE may run a plugin that has
   outbound hosts.

Reading the counts:

- `plugins` lists each plugin's module hash, its hosts and its bound nodes,
  with disabled ones marked. `nodes` lists each node's active vouches.
- `tool-calls [DAYS]` counts calls by tool, node and status over DAYS UTC days, today included
  (7 by default). `mcp-counts [DAYS]` counts the directory tools.
- `tool-refusals` counts refusals by key label and chain step, with every box
  that has vouched for each key: a revoked vouch is marked `(revoked)` and a
  box whose vouches no longer count `(not counting)`, so a box stays on the
  record after it revokes. It shows labels, never key ids, and no arguments
  or results: the ledger holds counts and timings only.

## Reading call timings

`deploy/admin.sh timings [HOURS]` prints where relayed calls spend their
time, per box and model, over the 2xx calls of the last HOURS hours (24 by
default, 8760 at most), test boxes left out. It reads the `usage` table and
changes nothing. These figures are the operator's: the ledger, the activity
feed, the box cards and the dashboard show none of them (ADR 0035).

- The line for each box and model gives its calls, how many streamed, and
  how many of the calls with a first content mark had it within 3 s. That
  share is the 3-second rule's figure for the first answer word.
- Each mark's line gives how many calls have it and its p50 and p90 in
  milliseconds, by nearest rank. A dash stands for a mark that no call has.
- The gateway's marks count from the call's arrival: `queue (slot
  granted)`, `frame sent`, `first byte`, `first reasoning`, `first content`
  and `last byte`. A call answered in one body uses its first byte for the
  first reasoning and the first content.
- The agent's marks count from its receipt of the call, on its own clock:
  `agent: engine request` and `agent: engine first byte`. Calls from agents
  older than these marks have neither.
- For one call, the time from `frame sent` to `first byte`, less the agent's
  `engine first byte`, is the trip to the agent and back. The agent's
  `engine first byte` less its `engine request` is the engine's own wait,
  a model load and the prompt included. These differences hold for one call
  at a time: one mark's p50 less another's is no call's figure.

## Reading box health

`deploy/admin.sh box-health [HOURS]` prints, for each box and model, how its
calls of the last HOURS hours ended (24 by default, 8760 at most), and the
score the pool orders by. Test boxes are left out, and so are rows from before the
box was created. The figures are the operator's, as the timings are (ADR
0035, ADR 0054).

- `CALLS` is every call, with the failed tries the pool covered on another
  box. Those have no ledger row.
- `FAULTS` is the calls that failed through the box, out of those it served or
  failed: a 5xx, a relay that broke, or a 404 or 405 for a model and endpoint
  it advertised. A 415 counts under `OTHER`, since the caller's file can cause
  it.
- `ABANDONED` is the chats the caller left with no answer word and no tool
  call, after 15 s for a stream or 60 s for an answer in one body, counted
  from the box's slot. Its total adds them to the served and failed calls.
- `CANCELS` is the other calls the caller left: sooner, after an answer began,
  from the queue, or an image, audio or video call. They do not move a box.
- `OTHER` is bad requests, 429, 409 from a busy engine, planned rests (503 with `Retry-After`) and
  calls that the gateway or the steward cut short. They do not move a box.
- `CHATS` is the streamed chats behind `P50 MS` and `P90 MS`, the time from
  the box's slot to the first answer word, by nearest rank.
- A dash stands for fewer than 6 calls.
- `SCORE` is 0 to 100, from the share of calls answered and the time for a
  standard answer (ADR 0058), for the kind of `WORK` beside it. A model that does
  two kinds has a second line, with dashes where the calls stand above. It rests on `COUNTED` calls since the box was
  created or reset, whatever HOURS is. A new box starts at 45, and a call counts
  half as much after 2 days.
- `TOK/S` is the engine's own token count over the time its answers took. The
  score trusts that count, so a figure far above the hardware's reach is worth
  a look.
- `AUTO` is the share of first tries for `auto` a connected box gets while every
  box is idle. A box far below the best shows 0.0%: it gets the calls the others
  have no room for.
- `NOTE` says how many of the 20 calls a rank needs a model has, or why the pool
  sends it none.

A box with a low score stays online and climbs back by itself: a call counts
less each day, and it still gets calls when the better boxes are full. After a repair, put it back on the
starting score, for all its models:

```
deploy/admin.sh box-health-reset BOX
```

The pool follows within 15 seconds, and new failures count as usual. The
ledger keeps its rows. To order the pool by load alone within 15 seconds, with
no deploy, turn the order off, and later on again:

```
deploy/admin.sh health-order off
deploy/admin.sh health-order on
```

The gateway's log says `box scores:` with the error when it cannot read the
ledger. The pool then keeps the scores it has.

## Reading the performance ranking

`deploy/admin.sh performance` lists every model the enabled boxes share, by kind
of work and in rank order. An owner sees their own box's lines in
`PerformanceRanking.exe` on the hero profile. The other lines are for the
operator alone (ADR 0056).

- `RANK` goes by `RANKED`: for chat the score with the model's `SIZE` part in
  it, and for other work the score. A model ranks from 20 counted calls. An
  owner sees a position once 5 boxes rank on that list.
- `SERVED`, `FAILED`, `LEFT` (chats callers gave up on) and `WAITED` (the time
  they spent on them) run since the box was created or last reset. `FAILED`
  includes the failures the pool covered on another box.
- `STANDARD` is the seconds the box took for a standard job, from 6 timed calls: 300 answer tokens, one image,
  300 characters of speech or 10 s of audio.
- `RELIABLE`, `7 DAYS`, `IN 3 S`, `P50 MS` and `P90 MS` are the history: the
  share of calls answered, all time and over 7 days, and the times to the first
  answer word. A reset leaves them alone.
- Test calls and calls with the box's own key count for nothing.
- A dash stands for no record, or for fewer than 6 calls.

The command reads the whole ledger in its own process, about a second for
300,000 calls, and the gateway goes on serving.

## Nightly backups

Each night at 09:20 UTC, or up to 20 minutes later, `ct-backup.service` on the
gateway's server takes SQLite's online backup of `ct.db`, checks it,
compresses it and sends it to the gateway's own S3 bucket (ADR 0061).
Copies stay 35 days, and the first of each month 400 days.

`deploy/deploy.sh --status` prints the last copy's time and key, and a
`WARNING` line when no copy has arrived, the last one is more than 36 hours
old, the last run failed or the timer is off. On the server,
`sudo journalctl -u ct-backup.service -n 20` gives the reason.

### Setting it up for a gateway

Until a bucket is named, the nightly run says there is nothing to do.

1. Print what will be made, and read it:
   `AWS_PROFILE=communitytokens deploy/aws/create-backup.sh --dry-run`.
2. Run it again without `--dry-run`. It makes the bucket and the server's
   role, both named `communitytokens-backup-hub-ca-central-1`, and writes
   `BACKUP_BUCKET` into `deploy/aws/backup.env`. It is safe to run again. When
   a run fails halfway, the bucket exists and the config does not name it yet.
   The next run then stops and prints the `--bucket` flag that finishes the
   work. Use that flag for a bucket this gateway's own run left, since another
   gateway's bucket holds another community's data.
3. Commit `deploy/aws/backup.env` through a pull request, then deploy.
4. On the server, make the first copy now:
   `sudo systemctl start ct-backup.service`. The command returns when the copy
   is in S3, or fails.
5. Run the restore check below.

For another gateway, add `--target NAME` to `create-backup.sh`,
`restore-check.sh` and `deploy.sh`. The bucket is then named
`communitytokens-backup-NAME-REGION` and written into
`deploy/aws/NAME.backup.env`.

### Checking that a copy restores

```sh
AWS_PROFILE=communitytokens deploy/restore-check.sh
```

It downloads the newest copy into a private folder on this computer, compares
its SHA-256 with the one S3 holds, runs SQLite's integrity and foreign key
checks, counts the rows, gives the age of the newest call, and opens a second
copy with this checkout's `ct-gateway` on loopback. It ends with
`== The copy restores` and deletes the folder. Run it after the set-up, after
a change to the schema, and once a month.

### Restoring a gateway's database

A restore takes the gateway back to the moment of the copy. Before you start,
look in `/var/lib/ct/backups` on the server: a copy made before a deploy may
be newer than last night's.

1. On a new server, deploy first, so the users, folders and units exist.
2. On your computer, get a checked copy. `--key KEY` takes an older one:

   ```sh
   AWS_PROFILE=communitytokens deploy/restore-check.sh --keep "${HOME}/ct-restore"
   ```

3. Copy `ct-restore/ct.db` to the server as `/tmp/ct-restore.db`, with `scp` as
   `ubuntu` and the host key pinned in `deploy/aws/known_hosts`.
4. On the server, stop the gateway, set the present files aside, put the copy
   in place and start again:

   ```sh
   sudo systemctl stop ct-gateway.service
   sudo install -d -m 0700 -o ct -g ct /var/lib/ct/replaced
   sudo find /var/lib/ct -maxdepth 1 -name 'ct.db*' -exec mv --backup=numbered -t /var/lib/ct/replaced {} +
   sudo install -m 0600 -o ct -g ct /tmp/ct-restore.db /var/lib/ct/ct.db
   sudo rm /tmp/ct-restore.db
   sudo systemctl start ct-gateway.service
   ```

   The `-wal` and `-shm` files belong to the old database, so they must go with
   it.
5. Check the site, then run `deploy/deploy.sh --status`.
6. Go over what the copy does not know:
   - Calls, keys and enrollments made since are gone. Those keys get 401, and
     those boxes enroll again.
   - A key, box, node or plugin disabled since is enabled again, and a revoked
     vouch counts again. Repeat each with `deploy/admin.sh`.
   - An invite used since can be used once more.
   - The receipt key is outside the copy. On a new server the gateway makes a
     new one, and each node's operator re-enrolls (see "The receipt key").
7. Delete `ct-restore` on your computer, and `/var/lib/ct/replaced` once the
   gateway has run well for a few days.

## Adding a region

Each city's gateway is a server of its own, made and deployed by the same
scripts with `--target NAME` (ADR 0062). Without `--target` every script works
on the hub, `communitytokens.org`.

| Target | Region | Address |
|---|---|---|
| none, the hub | `ca-central-1` | `communitytokens.org`, also `vancouver.communitytokens.org` |
| `frankfurt` | `eu-central-1` | `frankfurt.communitytokens.org` |
| `singapore` | `ap-southeast-1` | `singapore.communitytokens.org` |

`create-infra.sh` makes these in the target's region, each named
`ct-gateway-NAME`: a key pair from the operator's public key, a security group
(80 and 443 open, 22 for the operator's address alone), one `t4g.small` server
with a 20 GB disk, one Elastic IP, and two DNS records,
`NAME.communitytokens.org` and `*.NAME.communitytokens.org`. It refuses to
change any other DNS name. `create-backup.sh` makes one S3 bucket, one role and
one instance profile. All of them add to the monthly bill.

Run the steps from the root of a checkout of `main`, on the operator's
computer. The commands below are for Frankfurt and Singapore. Every step is
safe to run again. Read each dry run before you run the command after it.

### 1. Check the names and deploy the hub

The hub's release reserves the city names and answers
`vancouver.communitytokens.org`. First see that no box holds one of the names.
Each line must print 404:

```sh
curl -s -o /dev/null -w '%{http_code}\n' https://communitytokens.org/api/boxes/vancouver
curl -s -o /dev/null -w '%{http_code}\n' https://communitytokens.org/api/boxes/frankfurt
curl -s -o /dev/null -w '%{http_code}\n' https://communitytokens.org/api/boxes/singapore
```

A disabled box prints 404 too. The hub has a certificate for every box, so
`curl -sS https://frankfurt.communitytokens.org/` fails with a TLS error when no
box ever held the name. Stop when a box holds one: its owner needs another name
first. Then deploy the hub:

```sh
scripts/build.sh
deploy/deploy.sh --dry-run
deploy/deploy.sh
curl -sI https://vancouver.communitytokens.org/dashboard
```

The last command shows a 307 to `https://communitytokens.org/dashboard`. The
address needs no DNS change: the hub's `*.communitytokens.org` record covers it.

### 2. Make the servers

```sh
AWS_PROFILE=communitytokens deploy/aws/create-infra.sh --target frankfurt --dry-run
AWS_PROFILE=communitytokens deploy/aws/create-infra.sh --target frankfurt
AWS_PROFILE=communitytokens deploy/aws/create-infra.sh --target singapore --dry-run
AWS_PROFILE=communitytokens deploy/aws/create-infra.sh --target singapore
```

The dry run reads AWS and changes nothing. Its DNS line must name the target's
own two names and no other. The run makes the server, its address and its DNS
records, writes the ids into `deploy/aws/NAME.env`, waits some minutes for the
server's console, and pins the host keys it shows in `deploy/aws/known_hosts`.
When the console is still empty the script says so: run it again later, and it
picks up the keys and makes nothing twice.

### 3. Make the backup buckets

```sh
AWS_PROFILE=communitytokens deploy/aws/create-backup.sh --target frankfurt --dry-run
AWS_PROFILE=communitytokens deploy/aws/create-backup.sh --target frankfurt
AWS_PROFILE=communitytokens deploy/aws/create-backup.sh --target singapore --dry-run
AWS_PROFILE=communitytokens deploy/aws/create-backup.sh --target singapore
```

### 4. Commit what the scripts wrote

`git status --short` shows five changed files: `deploy/aws/known_hosts`,
`frankfurt.env`, `frankfurt.backup.env`, `singapore.env` and
`singapore.backup.env`. None of them is secret. Commit them on a branch and
merge the pull request, since a deploy takes a clean tree at a commit on
`origin/main` whose `ci-status` is green.

### 5. Deploy

Wait at least five minutes after step 2. Until then a resolver may still hold
the hub's address for the new names. Each `dig` must print the `ELASTIC_IP` of
the target's file:

```sh
dig +short frankfurt.communitytokens.org
dig +short singapore.communitytokens.org
git switch main && git pull --ff-only
scripts/build.sh
deploy/deploy.sh --target frankfurt --dry-run
deploy/deploy.sh --target frankfurt
deploy/deploy.sh --target singapore --dry-run
deploy/deploy.sh --target singapore
```

The dry run prints the files and what it filled in, and connects to no server.
It is of a deploy: with `--rollback`, `--status` or `--follow` it is refused.
The first health check waits for a certificate, up to some minutes.

A first deploy that fails its check has no earlier release to go back to. The
new release stays in place, and the log says which check failed. See that the
address leads to the server and that ports 80 and 443 are open, then deploy
again. `deploy/deploy.sh --target NAME --status` shows the state of the server.

### 6. Set the places and enroll at the hub

First each gateway declares its own place: a text, degrees north and degrees
east. Its own dashboard and enrollment form show it on their next read, and
`ct-agent gateways` shows the hub's:

```sh
deploy/admin.sh gateway-place "Vancouver, BC" 49.28 -123.12
deploy/admin.sh --target frankfurt gateway-place "Frankfurt, Germany" 50.11 8.68
deploy/admin.sh --target singapore gateway-place "Singapore" 1.35 103.82
```

Then enroll the two cities, which lists them on the hub. The first command of
each pair makes a one-time invite at the hub, tied to that id and that address
together, and the pipe hands it over without showing it. The hub holds the
cities' ids, so an invite without `--id` cannot enroll one. `--location`, `--lat`
and `--lon` are the place the heartbeat carries to the hub, the same as above:

```sh
deploy/admin.sh gateway-invite "Frankfurt Community Gateway" \
  --id frankfurt --url https://frankfurt.communitytokens.org |
  deploy/admin.sh --target frankfurt beacon enroll --invite-stdin --opt-in-dashboard \
    --id frankfurt --name "Frankfurt Community Gateway" \
    --url https://frankfurt.communitytokens.org --location "Frankfurt, Germany" --lat 50.11 --lon 8.68
deploy/admin.sh gateway-invite "Singapore Community Gateway" \
  --id singapore --url https://singapore.communitytokens.org |
  deploy/admin.sh --target singapore beacon enroll --invite-stdin --opt-in-dashboard \
    --id singapore --name "Singapore Community Gateway" \
    --url https://singapore.communitytokens.org --location "Singapore" --lat 1.35 --lon 103.82
deploy/admin.sh gateways
deploy/admin.sh gateway-invites
```

Each invite command says on the terminal what the invite is tied to. The last
command lists the invites still unused, with a REF for each and never the invite.
After both gateways enrolled it lists neither. When an enrollment failed, take
its invite back with `deploy/admin.sh withdraw-gateway-invite REF` and run the
pair of commands again.

Enrolling starts `ct-beacon.service`, which sends a heartbeat each minute. A
deploy restarts it. `deploy/admin.sh --target NAME beacon leave` takes the
gateway off the dashboard. The config with its key is
`/var/lib/ct-beacon/constellation-beacon.json` on the server, and it is outside
the nightly copy: on a new server, remove the gateway at the hub with
`deploy/admin.sh remove-gateway NAME` and enroll again. An enrolled gateway's
place at the hub is `location`, `lat` and `lon` in that config, and the next
heartbeat carries a change. A gateway with no `lat` and `lon` is drawn beside
the map.

### 7. Check it

1. Make the first nightly copy now, then prove that it restores. `IP` is the
   `ELASTIC_IP` in the target's file:

   ```sh
   ssh -o StrictHostKeyChecking=yes -o UserKnownHostsFile=deploy/aws/known_hosts ubuntu@IP sudo systemctl start ct-backup.service
   AWS_PROFILE=communitytokens deploy/restore-check.sh --target frankfurt
   AWS_PROFILE=communitytokens deploy/restore-check.sh --target singapore
   ```

2. `deploy/deploy.sh --target NAME --status` shows the last copy, and
   `heartbeat to hub: active`.
3. `ct-agent gateways` lists the three gateways, each with its place. On
   `https://communitytokens.org/dashboard` zoom out to see them on the map, then
   go to Frankfurt and to Singapore: the page reads their boxes from the address
   the hub approved.
4. Make a producer invite with `deploy/admin.sh --target NAME invite "NOTE"`,
   and enroll a computer at the gateway's address. The command on the page
   names that gateway in `CT_SERVER`. An invite works at the gateway that made
   it.
5. Mark the gateway as running in `docs/architecture/1-system-context.md` and
   `docs/architecture/4-deployment.md`.

### Another city

Reserve its name in `cityNames` in `internal/gateway/constellation.go`, which
keeps boxes off it and holds the id at the hub, and add
`deploy/aws/NAME.env` and `deploy/aws/NAME.backup.env` in the shape of
Frankfurt's, with the ids and the bucket empty. `TestRegionNamesReserved` fails
until the name is reserved. Then follow the steps above. A city may share a
region with another gateway: its bucket and role carry its own name. S3 takes
63 characters, so a name of more than 25 can need `--bucket` with a shorter
one.

## The receipt key

The gateway signs a receipt for each tool call it sends an Execution Node
(ADR 0023). The key is an Ed25519 seed in base64 in one file, mode 0600,
owned by the gateway's user.

- Where it lives: `receipt-ed25519.key` beside the database, which is
  `/var/lib/ct/receipt-ed25519.key` on the host, unless
  `ct-gateway serve --receipt-key PATH` names another file. The gateway makes
  the file at its first start.
- The gateway refuses to start when group or others can read the file. Set it
  back with `chmod 600` and start again.
- Backups: the deploy job's copies in `/var/lib/ct/backups` and the nightly
  copies in S3 hold `ct.db` alone. A backup of `/var/lib/ct` holds the key, and a copy of the key is as
  secret as the key: anyone with one signs receipts as this gateway.
- Rotation stops every node. A node pins the key from its first `welcome`
  and runs no call after a `welcome` with another key. To rotate, tell each
  node's operator first, then replace the file with a new key, or remove it
  so the gateway makes one, and restart the gateway. Each operator then
  re-runs `ct-exec enroll`, which clears the pin, and the node pins the new
  key at its next `welcome`. `GET /api/gateway-key` shows the new key id.
  Receipts signed before the rotation verify under the old public key alone,
  so keep that public key where whoever checks old receipts can find it.

## Catalog refresh

`.github/workflows/refresh-catalog.yml` reads Artificial Analysis scores into
`internal/recommend/catalog.json` and proposes the change as a pull request
(ADR 0053). It runs on Mondays at 11:23 UTC (03:23 in Vancouver under PST,
04:23 under PDT), and by `workflow_dispatch`.

- `refresh` holds the Artificial Analysis key and a read-only token. It runs
  `go run ./cmd/ct-catalog-refresh --catalog internal/recommend/catalog.json --report-out "${RUNNER_TEMP}/refresh-summary.md"`,
  adds the report to the job summary, and runs
  `go test -race -count=1 ./internal/recommend/... ./cmd/ct-profile ./cmd/ct-catalog-refresh`.
  When the catalog changed, it uploads `catalog.json` and
  `refresh-summary.md` as the artifact `refresh-catalog`, kept for 7 days.
- `publish` runs when the catalog changed, and holds no Artificial Analysis
  key. With the refresh App set up, it runs `scripts/refresh-catalog-pr.sh`,
  which pushes `chore/refresh-model-catalog` and opens or updates its pull
  request. Without the App, its job summary gives the commands that open the
  pull request by hand.

### The Artificial Analysis key

The repository secret `ARTIFICIAL_ANALYSIS_API_KEY` was set on 23 December
2026. It is a free-tier key, allowed 100 requests a day: the responses carry
`X-Ratelimit-Limit`, `X-Ratelimit-Remaining` and `X-Ratelimit-Reset`. A run
makes about 9 requests: the 5 pages of `/language/models/free`, and one each
for text-to-image, text-to-speech, text-to-video and speech-to-text. A run
without the secret passes with a notice and changes nothing. To replace the
key, run `gh secret set ARTIFICIAL_ANALYSIS_API_KEY --repo economyofwisdom/communitytokens.org`,
which prompts for the value.

### The refresh GitHub App

The App is optional. A push made with its token starts the `ci` workflow, so
the pull request gets a `ci-status`, and the App is the pull request's author,
so a maintainer can approve it. To set it up, an organization owner:

1. Opens the organization's Settings, then Developer settings, GitHub Apps,
   New GitHub App. Names the App (for example
   `communitytokens-catalog-refresh`), gives the repository's URL as its
   homepage, and clears the Active box under Webhook.
2. Under Repository permissions, sets Contents to "Read and write" and Pull
   requests to "Read and write". Metadata stays "Read-only", and every other
   permission stays at "No access".
3. Chooses "Only on this account" and creates the App. On the App's page,
   notes its Client ID and generates a private key, which downloads a `.pem`
   file.
4. Installs the App on the organization with "Only select repositories" and
   picks `economyofwisdom/communitytokens.org` alone.
5. Sets the two secrets, then deletes the `.pem` file:

```sh
gh secret set CT_REFRESH_APP_ID --repo economyofwisdom/communitytokens.org
gh secret set CT_REFRESH_APP_PRIVATE_KEY --repo economyofwisdom/communitytokens.org <PATH-TO-THE-PEM-FILE
```

The first command prompts for the Client ID; the App ID works there too. The
next run that changes the catalog opens the pull request, and its commits
carry `<app-slug>[bot]` and that bot's noreply address. To rotate the private
key, generate a new one on the App's page, set `CT_REFRESH_APP_PRIVATE_KEY`
again, and delete the old key there.

### Opening the pull request by hand

Without the App, the `publish` job's summary gives these commands with the
run's id and commit filled in. Run them within 7 days, from a full clone with
a clean work tree:

```sh
gh run download RUN_ID --repo economyofwisdom/communitytokens.org --name refresh-catalog --dir /tmp/refresh-catalog-RUN_ID
git fetch origin
REFRESH_GIT_NAME="$(git config user.name)" REFRESH_GIT_EMAIL="$(git config user.email)" \
  REFRESH_BASE_SHA=RUN_COMMIT scripts/refresh-catalog-pr.sh /tmp/refresh-catalog-RUN_ID/catalog.json /tmp/refresh-catalog-RUN_ID/refresh-summary.md
```

`gh run list --workflow refresh-catalog.yml --limit 5 --json databaseId,headSha,conclusion`
gives a run's id and commit. The script checks out
`chore/refresh-model-catalog` from `origin/main`, commits the catalog with
the given identity, pushes, and opens the pull request with the report as its
body. When the branch already has an open pull request, the script sets that
pull request's body to the report. It reads only pull requests whose head is
this repository's own branch: `gh pr list --head` also lists a fork's pull
request from a branch of the same name, and the script leaves that one alone.
A pull request opened this way is the maintainer's own, and GitHub lets no
author approve their own pull request, so where a review is required another
maintainer approves it.

`scripts/refresh-catalog-pr.sh` exits 1 and leaves origin's branch as it was
when:

- a commit on `chore/refresh-model-catalog` that `main` lacks has an author or
  committer other than the identity it commits with. Merge or close the pull
  request and delete the branch, or move the commit elsewhere, then run the
  refresh again;
- `main`'s `catalog.json` changed after the commit the refresh read: run the
  refresh again;
- origin's branch moved between the script's read and its push, which the
  lease refuses: run the script again;
- the report lacks the attribution line or the notice;
- the clone is shallow, or the work tree has changes.

It exits 0 and pushes nothing when the catalog already matches `main`'s.

### Attribution

Every surface that shows figures from Artificial Analysis carries these two
lines:

```
Source: Artificial Analysis (https://artificialanalysis.ai)
Model tiers and picks are derived by Community Tokens from Artificial Analysis data and do not represent the views or endorsement of Artificial Analysis.
```

The refresh report opens with both, so the job summary and the pull request
body carry them, and `scripts/refresh-catalog-pr.sh` refuses a report that
lacks either. A new page or output that shows these figures carries both
lines too.

### A red run

- `refresh` red at "refresh the catalog from Artificial Analysis": an
  endpoint failed, or the input was invalid. `ct-catalog-refresh` exited 1,
  wrote nothing to the catalog, and the job uploaded nothing, so no pull
  request changed. The report in the job summary names each failure. Run the
  workflow again once the cause clears. When the day's 100 requests are
  spent, wait for the time `X-Ratelimit-Reset` gives.
- `refresh` red at "recommender tests on the refreshed catalog": the
  refreshed catalog breaks a recommender test, and the job uploaded nothing.
  The fix goes through a pull request.
- `publish` red: `scripts/refresh-catalog-pr.sh` refused, or a git or `gh`
  call failed, and its log names the reason. The artifact stays for 7 days,
  so the commands above still open the pull request by hand.
