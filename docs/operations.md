# Operations

How merges, gate changes, flaky tests, the change freeze, CI outages, a way
back to SSH, switching a box off, a key that floods the boxes, DDoS protection
and AWS WAF, the showcase queue, showcase pages and disk space, counting visits,
the nightly backups, adding a region, moving a gateway, the receipt key and the
catalog refresh work.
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
`testdata/secrets/`, with `LICENSE`, `web/vendor/` and `web/fonts/`,
which a build turns into its licence texts (ADR 0067), and `web/chat/fonts/`,
which the messenger has emptied: it uses the site's fonts. They
are every file a selftest (`scripts/test/*.sh`) tests or reads, and
`GATE_FILES_RE` in `check.sh` lists them;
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

The gateway's tests run side by side: each starts with `t.Parallel()`. A test
that needs the process to itself, such as one that reads the shared log, says
why in its comment on a line that starts `Serial: `. `TestEveryTestRunsInParallel`
fails for a test that does neither.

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

## When SSH is out of reach

`deploy/deploy.sh`, with `--status` too, stops with "SSH to ubuntu@ADDRESS
failed. This computer's public address is ...". `deploy/admin.sh` ends with
ssh's own error after up to 10 s. The gateway goes on serving.

**An agent or a helper stops here, reports it, and leaves the security group
as it is**, whatever AWS access the computer has. Sev holds the AWS account and
changes the rule by hand (ADR 0073).

Read ssh's error first. A timeout fits a changed address. "Permission denied"
or "Host key verification failed" means the rule let the connection through:
leave the rule alone and look for another cause. When the site is down as well,
look at the server.

Each gateway has a security group of its own, in its own region. A changed
address closes SSH to all three, so repeat the steps for each:

| Gateway | Its file | Check |
|---|---|---|
| Vancouver, the hub | `deploy/aws/infra.env` | `deploy/deploy.sh --status` |
| Frankfurt | `deploy/aws/frankfurt.env` | `deploy/deploy.sh --target frankfurt --status` |
| Singapore | `deploy/aws/singapore.env` | `deploy/deploy.sh --target singapore --status` |

With the AWS CLI, from the repository's folder, on a network you trust:

1. Set the gateway's file, and read its values and this computer's address:

   ```
   export AWS_PROFILE=communitytokens AWS_PAGER=
   TARGET_FILE=deploy/aws/infra.env
   REGION=$(sed -n 's/^REGION=//p' "$TARGET_FILE")
   SECURITY_GROUP_ID=$(sed -n 's/^SECURITY_GROUP_ID=//p' "$TARGET_FILE")
   NEW_IP=$(curl -4 -fsS https://checkip.amazonaws.com)
   echo "$REGION $SECURITY_GROUP_ID $NEW_IP"
   ```

   For Frankfurt or Singapore, change the second line to its file from the
   table. The last line prints the region, the group and the address: check that
   the region is that gateway's, and stop if one of the three is missing.
2. List the rules, and note the `sgr-` id of the port 22 rule:

   ```
   aws --region "$REGION" ec2 describe-security-group-rules \
     --filters "Name=group-id,Values=$SECURITY_GROUP_ID" \
     --query 'SecurityGroupRules[?!IsEgress].[SecurityGroupRuleId,IpProtocol,FromPort,ToPort,CidrIpv4,CidrIpv6,Description]' \
     --output table
   ```

   When that rule names the new address already, stop: the cause is elsewhere.
3. Add the new address, beside the old one:

   ```
   aws --region "$REGION" ec2 authorize-security-group-ingress \
     --group-id "$SECURITY_GROUP_ID" \
     --ip-permissions "IpProtocol=tcp,FromPort=22,ToPort=22,IpRanges=[{CidrIp=$NEW_IP/32,Description=operator}]"
   ```

4. Run the gateway's check from the table. It prints "connected; host key
   matches deploy/aws/known_hosts". When it fails, repeat step 2 to
   read the new rule's id, remove that rule with the command in step 5, and look
   for another cause.
5. Remove the old rule, by the id from step 2:

   ```
   aws --region "$REGION" ec2 revoke-security-group-ingress \
     --group-id "$SECURITY_GROUP_ID" --security-group-rule-ids sgr-OLD
   ```

6. Repeat step 2. It lists five rules: 80 and 443, each for `0.0.0.0/0` and
   `::/0`, and 22 once, for the new address. Run the check again.

In the AWS console: open EC2 in the region the file names, then Security
Groups, the group with that `SECURITY_GROUP_ID`, Inbound rules, Edit inbound
rules. Add a rule of type SSH with source My IP and description `operator`,
and save. Run the check. Edit the rules again, delete the old SSH rule, and
save. One SSH rule stays. Run the check again.

With AWS out of reach as well, deploys and admin commands wait: ADR 0073 says
what that means.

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

## Requests for an invite

"Request an invite code" on the landing page opens a form (ADR 0099). Each request is
one mail to you, with the subject "Community Tokens: somebody asks for an invite code".
The mail is the only copy, so keep it until you have answered.

1. Press the link in the mail. The desk asks for your passkey when it has to, and shows
   the name, the address and the box name. Compare them with the mail: anybody can write
   such a link. Read the name too: your answer begins with it.
2. Press **Make the invite**. The answer is ready, with a new code in it.
3. Press **Open it in my mail program**, choose `compute@communitytokens.org` in the From
   line, and send it. **Copy the answer** is for any other way to write.

The page shows the code once. When it is gone, press the link again and make another: an
invite that nobody uses does no harm. To turn a request down, leave it or write back by
hand.

At most three requests come from a network address in 24 hours, and twenty in all. The
twentieth mail says so. The page then opens an email in place of the form, as it does on
the other gateways, when no mail ever went out, and while one has waited for 15 minutes
("No mail comes", below). The limits stand at the head of
`internal/gateway/invite_requests.go`, and a restart of the gateway begins them anew.

## Reading and enabling keys

`key-info`, `disable-key` and `enable-key` take a key by its id or by the
6-character label the ledger shows. A label that several keys share is refused,
and the refusal names their ids.

```
deploy/admin.sh key-info ID
deploy/admin.sh top-keys [DAYS]
deploy/admin.sh disable-key ID
deploy/admin.sh enable-key ID
```

- `key-info` prints the key's id, label, owner box, creation and expiry times,
  disabled flag, the vouches that count for it, and its ledger rows by box and
  status. It prints no hash, address, note or secret, and changes no row.
- `top-keys` ranks the 20 keys with the most ledger rows over DAYS UTC days,
  today included (7 by default), and counts the rest on one line. It changes
  no row. The count is of ledger rows: a unified call that fails over writes a
  row for each box it tried, and counts once against the key's limit.
- `enable-key` clears the disabled flag, and the key works again from its next
  call. A messenger key whose 24 hours are over still gets 401. It refuses the
  owner key of a box that `rotate-owner-key` gave a new one, since that key
  would hold the box's owner rights again (ADR 0047). A released box's former
  owner key holds no box, and enables as a consumer key.

## Owners' invites

The owner of a box makes invites with their owner key, at YourBox.exe on the
box's Hero Profile, and the gateway keeps who invited whom (ADR 0086). A box
that has answered a call for another key has three places. An open invite takes
one, and so does the computer it brought until that one answers its first call
for another key. An invite works once, for 30 days, and all of them together
bring at most 50 boxes in 24 hours.

Each gateway has its own boxes, invites and numbers. These commands work on the
hub. For the other two, run them again with `--target frankfurt` and
`--target singapore` after `deploy/admin.sh`.

```
deploy/admin.sh invite-tree
deploy/admin.sh invite-tree BOX
```

Each box stands under the one that brought it, with the day it joined, "with an
invite" or "with a link", the day of its first call for another key, and how
many invites it has open. A box that left stays in the tree and says so. Look
closer when many boxes come from one owner in a few days, and stay at "no call
yet" or answer one call and go quiet: the badges count such boxes.

**Stop one box.** The first command keeps that box from making more, and the
second ends the ones that are open:

```
deploy/admin.sh invites-off BOX
deploy/admin.sh void-invites BOX
```

The owner's other boxes go on, and so do the boxes this one brought. A box that
leaves and joins again starts with its right given back.

**Stop a farm.** Find its first box in the tree. This stops that box and every
box below it, and ends their open invites, at once:

```
deploy/admin.sh invites-off BOX --branch
```

**Give the right back** to one box. Add `--branch` for all below it too:

```
deploy/admin.sh invites-on BOX
```

`disable-box`, `release-name` and `rotate-owner-key` end the box's open invites
themselves. The open invites of a box whose owner key you disabled bring nobody.

**Stop them all** on a gateway, at once. Write down the numbers that the first
command shows. The open invites bring nobody while it is 0:

```
deploy/admin.sh owner-invites
deploy/admin.sh owner-invites 0
```

**Let them go on** with the places you wrote down, here three. The open invites
work again:

```
deploy/admin.sh owner-invites 3
```

`owner-invites 5 14 100` gives each box five places, new invites 14 days, and
the gateway 100 boxes in 24 hours from all of them together. A number you leave
out stays as it is, and the open invites keep their day.
`deploy/admin.sh owner-invites --clear` sets all three back to 3, 30 and 50.
Your own invites work whatever these say. Raise the third number ahead of an
event where many people join: past it, an owner's invite answers "try this one
again tomorrow".

A computer that never answers a call for another key holds its inviter's place.
Once such a box is dead, `release-name` frees its name and the place.

## Take a box off the front page

`GET /api/heroes` tells the front page which computer is the hero of the day and
gives every enrolled computer a line. Owners are not asked first (ADR 0083). When
one minds, or a name does not belong there, take the box off:

```
deploy/admin.sh feature-off BOX
deploy/admin.sh feature-on BOX
```

- `feature-off BOX` applies from the next request on. The box leaves the hero of
  the day, the windows and the lines. When it was the day's hero, the next in the
  queue has the rest of the day. Its card, its Hero Profile, its badges and its
  row on the leaderboard stay, and it goes on answering calls.
- Within a minute the box also leaves `/sitemap.xml`, which search engines read, and
  the hint on the page for a wrong address. A search engine that knows its Hero
  Profile already may show it for longer.
- `feature-on BOX` shows it again, with its place in the queue. On the day it was
  hero it is the hero again.
- Each command prints what it did, or that the box is already in that state.
- Each gateway has its own computers: for another city's, add `--target NAME`
  before the command.

A line can hold the title of a showcase page, in the words of whoever published it.
When a title does not belong on the front page, disable the publisher's key
(`disable-key ID`) or take back its vouch (`revoke-vouch key ID`). Its titles leave
the lines within a minute, and the boxes they named stay. The page itself stays on
the showcase until `showcase-page-remove PAGE`. `enable-key ID` or a new vouch lets the titles show again.

To see what the front page is told, read `https://communitytokens.org/api/heroes`:
the day, its hero, and each computer's kind and line. The hero changes at
midnight in Vancouver. A box that nobody may see at all is a case for
`disable-box`, and one that should stop answering for a while is a case for
`box-off`, which keeps its window.

## Take a box off for its producer

A producer takes their own box off with `ct-agent leave`, which needs the
owner key and the box token on the box's computer (ADR 0069). One who lost
either asks the operator. Check that the box is theirs, then run:

```
deploy/admin.sh release-name NAME
```

Both do the same: the box, its badges, its vouches, its connection history and
its open invites go, and the name is free. The ledger rows stay public under the
name, and the showcase pages stay published. The gateway drops the agent at once after a
leave and within 15 s after `release-name`. It refuses a leave from a box that
`disable-box` disabled. Its log says `left the network` for each box that
leaves.

## Per-key call limits

Each consumer key gets 120 calls in any minute and 2,000 in any 24 hours by
default. Calls to boxes count (chat, images, speech, transcriptions and videos), and
so do a browser tab's chat calls and plugin tool calls. A key past either
figure gets 429 "rate limit". Reads of a video job have an allowance of their
own, 600 status reads and 60 downloads in any minute and 1,000 downloads in any
24 hours, which no command changes (ADR 0111). A key that meets it has one line
in the gateway's log in any minute, `key LABEL met the limit on its video reads`.
The steward sets other figures for calls, from a computer with SSH to the host:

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

One key can get its own limits for a while, for a batch job or an event,
and the rest keep the gateway-wide ones:

```
deploy/admin.sh rate-limit --key ID PER_MIN PER_DAY --for DURATION
deploy/admin.sh rate-limit --key ID --clear
deploy/admin.sh rate-limit --show
```

- `ID` is the key's id or its ledger label. A label that several keys share is
  refused, and the refusal names their ids. `PER_MIN` and `PER_DAY` take the
  same ranges as above, and may sit above or below the gateway-wide pair.
- `--for` is required: 1 minute to 30 days, written as `90m`, `12h` or `7d`.
  From the end time on, the key gets the gateway-wide pair again. Running the
  command again for the same key replaces its limits and end time.
- `--key ID --clear` ends a key's own limits early.
- A key's own limits apply within 2 seconds, like the gateway-wide pair, and
  one count still covers every box and the unified address.
- The calls count against their network address too, 6,000 a minute by default,
  so a `PER_MIN` above that needs a higher `ip-rate` (ADR 0102).
- `--show` prints the stored gateway-wide pair, the pair in force, and each
  key's own limits with their end times. It changes no row.
- `/api/site` gives the gateway-wide pair alone.

The decisions are ADR 0039 and, for one key's own limits, ADR 0048.

## A key that floods the boxes

Each gateway has its own keys, limits and ledger. These commands work on the
hub. For another gateway, put its name first, as in
`deploy/admin.sh --target frankfurt disable-key LABEL`, and read the ledger at
that gateway's address.

**Find the key.** The ledger shows a key's label, the six characters after
`ctk_`. The dashboard lists the last 50 calls. This counts the newest 500, the
most one request gives:

```
curl -fsS 'https://communitytokens.org/api/ledger?limit=500' |
  jq -r '.rows[].key' | sort | uniq -c | sort -rn | head
```

Calls refused with 401, 403 or 429 "rate limit" leave no row. A call that a full
box turns away, 429 "box busy", has one.

`deploy/admin.sh top-keys 1` counts every row of the UTC day by key, past those
500, and `deploy/admin.sh key-info LABEL` shows which box a key owns and which
boxes it called.

**Stop that key.** Check the label first.

```
deploy/admin.sh disable-key LABEL
```

- The key's next call gets 401. Calls already running or waiting in a box's
  queue finish.
- When two keys share a label, it disables neither and lists their ids. Give it
  the id.
- `deploy/admin.sh enable-key LABEL` undoes it. The key works again from its next
  call and still has its vouches, and the calls it made before still count toward
  its limits.
- A box whose owner key is disabled stays online, and the vouches it gave stop
  counting. The invites its owner has out bring nobody. `enable-key` brings both
  back. When someone else has the owner key,
  `deploy/admin.sh rotate-owner-key NAME` prints a new one once, and those
  vouches count again. The old key stays off, and `enable-key` refuses it. The
  rotation ends the open invites for good, since whoever had the old key may
  have made some.

**Lower the limit for everyone**, when the flood comes from many keys. Write
down the figures in force first:

```
curl -fsS https://communitytokens.org/api/site | jq '{rate_per_minute, rate_per_day}'
deploy/admin.sh rate-limit PER_MIN PER_DAY
```

- It applies to every key, box owners' included, within 2 seconds. A key past
  either figure gets 429.
- Calls made earlier still count, so a lower daily figure can refuse a key at
  once.
- To undo it, set the figures you wrote down.
  `deploy/admin.sh rate-limit --clear` returns to 120 and 2,000, which may
  differ from them.

**Stop new keys**, when the caller keeps asking for more:

```
deploy/admin.sh pause-keys on
```

While it is on, the site refuses every new consumer key with 503, the
messenger's 24-hour keys included. Keys made before keep working, and boxes can
still enroll. To undo it:

```
deploy/admin.sh pause-keys off
```

**Serve vouched keys alone**, when the calls come from many keys and the steps
above are too slow (ADR 0108):

```
deploy/admin.sh require-vouch on
```

- Within 2 seconds every box and shared browser tab refuses a key without a
  vouch with 403, at its own address and through the pool. The message says that
  the gateway takes vouched keys and box owners only for now, and how to get a
  vouch.
- Vouched keys and the owner keys of enabled boxes keep working. Calls already
  running or waiting in a box's queue finish.
- Everybody else is shut out: visitors who chat with the messenger's 24-hour
  keys, and apps whose key has no vouch. `deploy/admin.sh vouch key LABEL` lets
  one key in.
- A key without a vouch cannot fetch a video that it asked for before. After
  `off` it can again, for up to 2 hours from when it asked.
- A box's card still shows what its producer chose, and the pages still offer
  the free chat, which then shows the message.
- It works on one gateway. Run it with `--target frankfurt` and
  `--target singapore` too when the calls go there.

It stays on until you turn it off, over a restart too:

```
deploy/admin.sh require-vouch off
```

Each box then takes the keys its producer chose, within 2 seconds.

**What a producer can do.** With `--vouched-only`, a box refuses consumer keys
without a vouch with 403, and the pool sends it none of their calls. Vouched
keys and the owner keys of enabled boxes still pass. Stop the open run first,
since a second one ends at once and leaves the first as it was:

```
ct-agent stop
ct-agent run --vouched-only
```

The flag lasts for that run. To undo it, stop that run and start `ct-agent run`
without the flag.

To save the setting for later runs, a service's included, use
`ct-agent configure --vouched-only --model all`, then start the run or the
service again. `--model` names the models to share: put their names in place of
`all` when the box shares some of them, because without `--model` the command
asks, and Enter saves the first model alone.
`ct-agent configure --vouched-only=false --model all` takes the setting back the
same way.

**Afterwards**, count the ledger again. When the flood is over, undo
`require-vouch`, `pause-keys` and `rate-limit`.

## The showcase queue

Makers send games, apps, books and creative media with the form at the foot of the
Showcase page, and each version waits until the steward decides on it (ADR 0078,
ADR 0088). The hub alone
takes them: `deploy/ct-gateway.service` has the flag `--showcase-entries`, and
`deploy/deploy.sh --target` takes it out for every other gateway, whose page
links to the hub's form. Without the flag a gateway refuses what makers send and
lists none, whatever its database holds. These commands work on the hub.

A mail tells the steward when an entry arrives, and the desk shows it on a phone
("The steward's desk", below). The commands here do the same from a terminal, and
work when the desk and the mails do not. The form tells makers that a person
looks at each entry, and names no time for the answer.

**See what waits**, the oldest first:

```
deploy/admin.sh showcase-queue
```

Each version has a REVISION of its own, and every decision names one. A line
marked `check` asks for a second look: a title or a maker's name that mixes
alphabets or has letters that the checks do not know, with its letters spelled
out, an address or another link that the live version lacks, or a category that
this gateway does not know. The last comes from a newer release before a rollback, and
stands on the shelf as another creative project.

**Look at it.** Save the picture to a file and open it. It is a PNG or a JPEG,
as the queue says:

```
deploy/admin.sh showcase-picture REVISION > cover.png
```

Then open the address in a private window, with no key and no account in it, and
play, read, watch or listen. Open the `trailer` and the `shop` too, where the queue
has them. The gateway never opened any of them. `with` is what the maker used, in
their words, and is there when they gave it. Check that:

- it is what the title, the line, the picture and the category say, and the two
  other links lead where their names say;
- it follows the Community Rules at
  `https://communitytokens.org/security#community-rules`, the picture included;
- one that costs money says so: the queue has `costs money`;
- it is its maker's to show, as far as you can tell.

**Decide.** The maker reads the state and the reason with the key they sent it
with. A reason is at most 500 characters:

```
deploy/admin.sh showcase-approve REVISION
deploy/admin.sh showcase-ask REVISION "REASON"
deploy/admin.sh showcase-decline REVISION "REASON"
```

- An approval shows at the next request, in place of the version that was live:
  as a box on the shelf, and at `/showcase/NAME`, where a shared link shows its
  title, line and picture. Boxes with the strip stand first, then the newest.
- When the maker sends a new version while you look, the old REVISION is
  refused and the answer names the one that waits. Look at that one first.
- `showcase-ask` leaves the entry's live version on the showcase, and so does
  `showcase-decline`. A declined version loses its picture after 30 minutes and its
  text after 30 days.
- An approval sets the title on the picture of a game, an app or another box, and
  gives the side a colour near the picture's. The cover of a book, a blog, music, a
  film or an artwork stays as it is, since it nearly always has its title in it.
  `showcase-dress`, below, chooses both beforehand or afterwards.
- `deploy/admin.sh showcase-undo NAME` takes the last decision on an entry back for
  30 minutes, until its maker sends another version.

**Give the strip** once you have seen the calls to community computers. It says
"Play with" them on a game, "Thinks on" them on an app or an interactive
experience, "Written with" them on a book or a blog, and "Made with" them on the
rest. Calls from a page show in the browser's network panel, at an address under
`communitytokens.org`. Calls from the maker's own server show in the ledger while
you play. A finished work such as a book makes no calls any more: look in the
ledger for those of the maker's key, by the label that the queue shows. When it
has none, ask the maker which key made it. The maker's word alone is no ground
for the strip:

```
deploy/admin.sh showcase-approve REVISION --pool
```

The same command gives the strip to a version that is live already. A later
version keeps it at the same address, and a new address drops it.

**Take an entry down.** It goes at the next request, with a version that waits,
and the name stays with its maker's key. Copies of it stay in the nightly
backups for up to 407 days:

```
deploy/admin.sh showcase-remove NAME
```

A maker who lost their key has to ask for this, since the key alone changes an
entry or takes it down. Our own games and apps come with the site's code, and a
pull request takes one off.

**Before a game of ours is added,** check that no maker has its name. The gateway
refuses our names to makers when they send, so one that a maker held before stays
theirs: then both boxes stand on the shelf, and `/showcase/NAME` shows our page in
place of the maker's. Look for the name in `showcase-queue` and in the live list
that the monthly look below prints. When it is there, give our game another name.

**A key that sends junk.** Disable it first, so that it sends no more, then
decline what it has waiting. The queue shows the key's label and id:

```
deploy/admin.sh disable-key LABEL
deploy/admin.sh showcase-decline-key LABEL "REASON"
```

`disable-key` stops the key's calls to the boxes too. A disabled key can no
longer read the reason, and the answer to `showcase-decline-key` says so. It also
names the key's live entries, which stay until `showcase-remove`. `enable-key LABEL`
turns the key back on, and what was declined stays declined.

**Once a month, look over the live addresses.** A site can change after it was
approved. This lists each name, its address, its trailer and its shop, and the
approval, with `strip` on those that have it:

```
curl -fsS https://communitytokens.org/api/showcase/entries |
  jq -r '.[] | [.name, .address, .trailer // "", .shop // "", .approved_at, (if .pool then "strip" else "" end)] | @tsv'
```

Open each in a private window. Take down one that is gone, that became another
site or that breaks the Community Rules. The strip has no command of its own to
take it off: when a game stopped calling community computers, take the entry down
and ask its maker to send it again.

## Showcase pages and disk space

A page published with `POST /api/showcase` goes on the showcase at once, without a
decision by the steward. Two totals hold how much such pages take: 200 MiB for one
publisher and 500 MiB for the gateway (ADR 0110). A publisher past one of them gets
507, with the total in the answer.

**See what is used, and set the totals:**

```
deploy/admin.sh showcase-page-room
deploy/admin.sh showcase-page-room 300 600
deploy/admin.sh showcase-page-room --clear
```

- The first figure is for one publisher and the second for all pages, in MiB, and
  they hold from the next page on. Pages that are published stay.
- Each deploy leaves a copy of the database beside it, and 20 of them stay. Before
  you raise the second figure, multiply it by 21 and compare that with the volume.

**Take a page down.** The id is in the list, and the address of the preview works too:

```
curl -fsS https://communitytokens.org/api/showcase | jq -r '.[] | [.id, .publisher, .updated_at, .title] | @tsv'
deploy/admin.sh showcase-page-remove PAGE
```

- The page and its download answer 404 from the next request on. There is no undo.
- Its publisher can publish it again. `deploy/admin.sh disable-key LABEL` stops an
  ordinary key, whose label is the page's publisher. For a page of a box, the
  publisher is the box's name.
- The database fills the room of the page again. The file stays as large as it was.
- `showcase-remove NAME`, above, is for an entry that a maker sent.

**When the disk is short.** With less than a tenth of the volume free, or 2 GiB on a
volume over 20 GB, the gateway answers 507 to new pages, entries and enrollments.
Calls, keys, the ledger and the admin commands go on. The journal has one line that
says "the database's volume is short of space". On the server:

```
df -h /var/lib/ct
sudo du -sh /var/lib/ct /var/lib/ct/backups /opt/ct /var/log
```

The copies in `/var/lib/ct/backups` are the first to go, the oldest ones before the
others: the nightly copy in S3 is the one to restore from ("Nightly backups"). The
gateway looks again within 5 seconds and needs no restart.

## The steward's desk

`https://steward.communitytokens.org` shows what waits, as visitors would see it, and
decides on it: approve, ask for a change, decline, or take it down. **Undo** takes any of
these four back for 30 minutes (ADR 0090). It also dresses the box, puts it in front and
opens it with a premiere. Those have no Undo: dress it again, or press **Stop it** or
**End the premiere**. A passkey opens the desk.
The hub alone has it, since the hub alone takes entries.

### Setting it up, once

The coordinator, with Sev's yes:

1. Merge and deploy. The desk is closed until a passkey exists, and mails wait in
   their folder on the server for up to three days.
2. Make the topic for the mails. Read what the first command prints, then run the
   second. It asks for the address that gets the mails, and shows it nowhere:

   ```
   AWS_PROFILE=communitytokens deploy/aws/create-alerts.sh --dry-run
   AWS_PROFILE=communitytokens deploy/aws/create-alerts.sh
   ```

3. Commit `deploy/aws/alert.env`, which names the topic now, and deploy again.

Sev:

1. **At a terminal,** confirm the mails. Open the mail from AWS Notifications, copy the
   address of its **Confirm subscription** link without pressing it, and paste it here.
   It works for two days:

   ```
   AWS_PROFILE=communitytokens deploy/aws/create-alerts.sh --confirm
   ```

   Pressed in the mail, the link confirms too, and then each mail holds a link with
   which whoever reads it, or a program that opens links, ends the mails. `--check`
   says which of the two happened.

2. **At a terminal,** make a code. It works once, for 10 minutes. It goes from the
   screen to the phone, and stays out of chats:

   ```
   deploy/admin.sh desk-code "Sev's phone"
   ```

3. **On the phone,** open `https://steward.communitytokens.org/register`, type the code
   and say yes to the passkey.
4. **On the desk,** press **Send me a test mail**, at the foot of the first page. When
   it lands in spam, mark it as wanted.

From then on the phone is enough. A mail program may open the link in a browser of its
own, which asks for the passkey once too. Another device of the same Apple or Google account
has the passkey already. On any other computer the browser shows a code for the
phone's camera.

### Every day

A mail names what waits and leads to it. (One about an invite code: "Requests for an
invite", above.) The link decides nothing: the desk asks for
the passkey the first time, and a device then stays signed in for 30 days after each
use. **Sign out** at the foot of the first page ends that at once, and `desk-close` ends
it on every device. A burst of entries makes one mail. Mails are 15 minutes apart, at most 12 go out in 24 hours, and an entry that still
waits after a day gets one reminder.

- **Look:** the first screen on a phone has the box, the button that opens the game, and
  **Approve**. Yellow notes above the box ask for a second look. Open the game, and keep
  the four checks of "The showcase queue" in mind. They stand further down, with the box
  on a laptop, its own page, and the two other answers. When a note says that it claims
  community computers, look for the calls and tick the strip before you approve. When it says
  that there are more links, such as a trailer or a shop, open those too.
- **Dress the box:** the title in one of five letterings, or none for a picture that has
  its title in it; the title at the top or the foot; the colour of the side; and the
  picture closer. The automatic choice is on it already, so Approve alone gives a
  full box.
- **Put it in front:** the entry stands first of the makers' boxes on the landing page
  and the Showcase, for 14 days unless you choose another time. Three may stand
  there at once. As the big box it takes the landing page's first place.
- **Open it with a premiere:** a tick beside the place in front, on from the start, so the
  same press does both. The premiere is a page of its own at `/showcase/NAME/premiere`.
  **Premiere**, beside **Its page** under the box, shows how it will look at the end of its
  opening. While the entry stands in front, a sign on its box leads visitors there.
  After the press its link stands on the entry's page of the desk, with **Copy** and
  **Share**. It works as long as the entry is on the shelf, also after the time in front
  is over or you pressed **Stop it**. **End the premiere** takes it away, and the link then
  leads to the entry's page. An entry that is taken down loses its premiere once Undo is over;
  Undo brings both back. For an entry that stands in front without one, set the tick and
  press **Change it**.
- **Undo** lasts 30 minutes, and takes back the answer that the page shows. It ends sooner
  when the maker sends another version. When another device decided again since, the desk
  says so. **Forget it now** deletes a declined picture at once.

The terminal has the same powers, and works without the desk:

```
deploy/admin.sh showcase-dress REVISION --letters gold --place foot --side 7 --closer 120 --at 50,40
deploy/admin.sh showcase-box REVISION > box.png
deploy/admin.sh showcase-feature NAME --days 7
deploy/admin.sh showcase-feature NAME --big
deploy/admin.sh showcase-feature NAME --no-premiere
deploy/admin.sh showcase-unfeature NAME
deploy/admin.sh showcase-premiere-end NAME
deploy/admin.sh showcase-undo NAME
deploy/admin.sh showcase-forget NAME
```

### When something is wrong

**A lost phone.** End its passkey, which ends its sessions too, and make a code for the
next one:

```
deploy/admin.sh desk-passkeys
deploy/admin.sh desk-passkey-remove 1
```

**Somebody may have the desk open.** This ends every session at once. The log says what
was decided, and `showcase-undo` takes it back:

```
deploy/admin.sh desk-close
deploy/admin.sh desk-log
```

**No mail comes.** `deploy/deploy.sh --status` has a line for the mails: when the last
one went, how many wait, whether AWS refused one, and whether the last run failed. A
mail stays in its folder while AWS refuses the server, as for a missing right, and
goes once it is taken. `deploy/aws/create-alerts.sh --check` says how the subscription
stands, and **Send me a test mail** on the desk tries the whole way. The desk and
`deploy/admin.sh showcase-queue` show what waits either way.

**Another address for the mails.** End the old subscription in the AWS console, under SNS
in `ca-central-1`, then run `create-alerts.sh` again. It asks for an address when the
topic has none.

**After a rollback** to a release from before the desk, mails and desk are gone until the
next deploy, boxes show the makers' plain pictures, and `showcase-queue` shows what
waits. The next deploy brings all of it back, with a mail for what came meanwhile.

**After a rollback** to a release from before the premieres, their links answer 404 until the
next deploy, which brings back those of the entries that are still live. Entries keep what
their makers created them with, and the older release shows it nowhere. An entry that the older
release took down and approved again has its old premiere after the next deploy: press
**End the premiere** if it is to have none.

## Counting visits

A gateway can have Google Analytics count the visits to its pages (ADR 0087).
It counts nothing until its steward gives it a Measurement ID.

### Making the property

1. Sign in at `analytics.google.com` with the Google account that is to own the
   figures.
2. Open Admin, press Create, then Property. Name it, for instance "Community
   Tokens", and pick the time zone.
3. In the new property open Data streams, press Add stream, then Web. Give the
   site's address, `https://communitytokens.org`, and a name.
4. Turn Enhanced measurement off. It watches scrolls, clicks and searches in the
   document that holds Google's script, and that document is empty.
5. In Admin, Data collection, turn the collection of granular location and
   device data off for the regions where the country is enough. With it on,
   Google works out each visitor's city.
6. In Admin, Data retention, choose 2 months. The other choice is 14.
7. Copy the Measurement ID. It stands with the details of the stream and starts
   with `G-`. It is no secret: every page that counts visits hands it to the
   browser.

Leave Google signals off, and link no Google Ads account. The pages turn both
features off anyway.

### Before switching it on

The page on security and privacy says what Google hears and links to Google's own
words, which its terms ask for. What a steward should know:

- The count sets no cookie. It reads the screen size and sends the visitor's
  network address to Google, from which Google works out country and city.
- The figures leave the country of the gateway.
- Google's terms take no name of a person. The name of a box, which its owner
  chose, is in the address of its pages.

Sev decided on 28 December 2026 to count on all three gateways.

In Google Analytics accept the data processing terms: Admin, Account settings,
Account details.

### Switching it on and off

```sh
deploy/admin.sh analytics-id G-XXXXXXXXXX
deploy/admin.sh analytics-id off
```

A change applies within 2 seconds, with no restart. A page that is open already
goes on as it began, until it is closed or reloaded. Each gateway has a setting of its own:

```sh
deploy/admin.sh --target frankfurt analytics-id G-XXXXXXXXXX
deploy/admin.sh --target singapore analytics-id G-XXXXXXXXXX
```

One ID can serve all three, and the reports then tell them apart by Hostname.
A box's own address, `<box>.communitytokens.org`, shows there too.

To check it, open the site in a browser without an ad blocker and without a
do-not-track setting. The visit shows in Google Analytics under Reports,
Realtime.

### What the figures mean

| Figure | What it is here |
|---|---|
| Views | Pages opened, by address. The page of a box and that of a game count under their public addresses. |
| Users and sessions | Visits: the pages of the site that one tab opened, one after another. The two come out close to each other. |
| Country and city | Worked out by Google from the visitor's network address. |
| Device, browser and system | What the browser says of itself. |
| Session source, medium and campaign | The site that led here, without its page, or `utm_source`, `utm_medium` and `utm_campaign` in the link. |
| Event count, by event name | Steps on the way: `came_by_invite`, `share_opened`, `share_step_2` to `share_step_4`, `share_command_shown`, `share_command_ran`, `share_computer_confirmed`, `key_opened`, `key_made`, `chat_key_made`, `try_public_ai` and `game_opened`. A friend's invite link opens the share door by itself, so it counts `share_opened` too. |

- **A user is a visit.** Somebody who comes back tomorrow, opens a second tab or
  uses another browser counts again, so fewer people came than the report has
  users. Its figures on returning users and retention mean nothing.
- **Some visits are missing.** An ad blocker, a do-not-track setting or leaving
  before the page has settled keeps a visit out.
- **Engagement time, engaged sessions and bounce rate mean nothing.** Google's
  script measures them in a hidden frame that never has the focus.
- **Anybody can send false figures.** The Measurement ID stands in every page, so a
  sudden jump may be somebody's script. The public ledger is the count to trust
  for calls and boxes.
- **Every page sends `first_visit` and `session_start`.** Read Users and Sessions,
  and leave the counts of those two events alone.
- **A link that you post can name its campaign:**
  `https://communitytokens.org/?utm_source=linkedin&utm_medium=social&utm_campaign=launch`.
  A word may have 40 letters, digits, spaces, dots, hyphens and underscores. One
  that looks like a key or a code is dropped.

### When Google changes its script

Google's script writes its visitor number in a cookie, and sends nothing when it
cannot. The frame gives it a notepad in memory instead (ADR 0087). When visits
stop in Realtime, run Google's script of that day in the frame, against a server
on this computer that plays Google:

```sh
curl -o /tmp/gtag.js 'https://www.googletagmanager.com/gtag/js?id=G-XXXXXXXXXX'
CT_GTAG_JS=/tmp/gtag.js CT_BROWSER=1 go test -v -count=1 -run TestVisitsWithGooglesScript ./test/browser/
```

`test/browser/visits_hostile_test.go` holds the frame against a script that means
harm.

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
| `disable-key ID` | Marks the key disabled: `/mcp` answers 401 to it. `enable-key ID` clears the mark. |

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
  a look. While `thinking-tokens` is unset, a call that thinks may write for 8
  minutes at the box's recent speed, within its context and at most 32,768
  tokens (ADR 0050). `deploy/admin.sh thinking-tokens N` sets one limit for
  every box.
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

## Testing the pool's order

`deploy/admin.sh pool-trial` compares two ways to order the boxes for `auto`
chats on live calls (ADR 0106). A is today's order. B ranks a box by how long
its callers wait for a whole answer, with the callers who gave up counted in.
The gateway switches between them in random blocks of ten minutes. With no
test running, the pool goes by A alone.

```
deploy/admin.sh pool-trial start aa 3
deploy/admin.sh pool-trial status
deploy/admin.sh pool-trial report
deploy/admin.sh pool-trial start ab 14
deploy/admin.sh pool-trial report last
deploy/admin.sh pool-trial stop WHY
```

1. **A against A first, for 3 days.** Both arms use today's order, so the test
   itself is on trial: `report` should show 0 rows whose label differs from the
   plan and three differences inside their ranges. With equal arms about 1 test in
   13 shows one of the three by chance. Look for a fault and run it again.
2. **Read the spread.** Above 1.6 points on calls answered over 14 days, which is
   3.5 over 3, an A/B of 14 days is likely to miss a gain of 4 points. Decide on
   the length before the next step.
3. **Read the line on the busiest key.** When the other keys make too few calls,
   the report says so. An A/B on such traffic cannot pass its fourth mark.
4. **Save the report.** `report last` gives the test before the present one, and
   the next `start` drops the one before that.
5. **A against B, for 14 days.** `start ab` refuses until an A/A has run to its
   end with enough calls, right labels and no difference. `status` tells the days
   gone and the calls in each arm, and leaves out how the test stands, so nobody
   stops on a good day.
6. **Read the verdict.** `report` and `start` wait until 15 minutes after the end,
   when nearly all the last calls have ended.

A test begins at the next pair of blocks, within 21 minutes. `stop` brings
today's order back within 15 seconds, and so does `health-order off`, under
which no call belongs to a test. Each gateway has its own test.

B passes when all four hold, and otherwise today's order stays:

- it answers at least 3 points more of its calls, and the 95% range lies above 0;
- its worth per call is no lower: 100 for an answer of a model from about 30B up,
  less for a smaller one, and 0 for no answer;
- it wastes no more of the boxes' seconds per call on calls with no answer;
- it answers at least 3 points more without the calls of any one key too. With
  too few calls left to tell, this mark does not hold.

The safety stop looks once in each block. When arm b answers clearly fewer
calls, it ends the test, and the gateway's log says `pool-trial: the safety stop
ended the test` with the reason. The reason gives the difference without the one
key that matters most: near 0, the loss is one caller's doing. It needs 300
counted calls in each arm and 24 pairs of blocks with calls, so it acts after 8
hours at the earliest. For a quicker way out use `stop`. With equal arms it stops
1 or 2 tests in 100 by chance over 14 days.

While an A/B runs, `box-health` prints a line about it and the column `AUTO B`,
each box's share of first tries in B's blocks. Read it when a box seems swamped.

In the report:

- Each call counts once, by how it ended for the caller: an answer, a caller who
  gave up (499), a full queue (429), a failure (5xx) or a refusal (another 4xx).
  Failed tries that another box took over stand on a line of their own.
- `rows whose label differs from the plan` are left out. More than 1 in 1000 of
  them void the verdict.
- `chats with no label` are those that name a model or go to a box's own address.
  The ledger cannot tell them from an `auto` chat that missed its label after a
  restart, before the gateway's first read.
- `BOX S` is a box's own seconds, from the slot on. A failed try that another
  box covered has no slot time on its row, so its seconds are missing in both
  arms. A call that hung until the gateway gave up counts with all its time.
- `SHARE` is a model's part of the arm's answers. Read it beside the models'
  known test scores: the gateway keeps no answer, so it cannot judge one.
- The boxes' lines are for the operator alone.

A new A/B may follow an earlier one without another A/A. After a repair,
`box-health-reset` starts a box's record afresh for both arms.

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
   - A key, box, node or plugin disabled since is enabled again, one enabled since
     is disabled again, and a revoked vouch counts again. Repeat each with `deploy/admin.sh`.
   - An invite used since can be used once more, and an owner's invite that was
     taken back or void since is open again. Repeat `invites-off` and
     `void-invites` for a box you had stopped.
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
the hub's address for the new names. Confirm each `dig` answers with the new
server's address before deploying:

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

1. Make the first nightly copy now, then prove that it restores (connect by DNS
   name with the pinned host keys):

   ```sh
   ssh -o StrictHostKeyChecking=yes -o CheckHostIP=no -o UserKnownHostsFile=deploy/aws/known_hosts ubuntu@frankfurt.communitytokens.org sudo systemctl start ct-backup.service
   ssh -o StrictHostKeyChecking=yes -o CheckHostIP=no -o UserKnownHostsFile=deploy/aws/known_hosts ubuntu@singapore.communitytokens.org sudo systemctl start ct-backup.service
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

## Moving the gateway

Every gateway is reached by its DNS name, never by an IP address (ADR 0097).
The hub or any regional gateway can move from Amazon Web Services to a Canadian
hosting provider, a colocation server, or an on-premises Linux host (Ubuntu
24.04 on either `arm64` or `x86-64`) in an afternoon, with every box coming
back on its own.

The nightly S3 copy leaves out `/var/lib/ct/receipt-ed25519.key` (see "The
receipt key") and, on regional gateways,
`/var/lib/ct-beacon/constellation-beacon.json`. Moving the gateway copies the
database and the receipt key together so receipts signed before the move still
verify and Execution Nodes stay enrolled.

### Steps in order

1. **Lower the DNS time to live a day before.** Drop the TTL on the gateway's
   `A`/`AAAA` records (`communitytokens.org` and the wildcard
   `*.communitytokens.org`, or `NAME.communitytokens.org` and
   `*.NAME.communitytokens.org`) from 300 s to 60 s at least 24 hours ahead.
2. **Prepare the new server.** Provision an Ubuntu 24.04 host (`arm64` or
   `x86-64`), copy your SSH public key for the deploy user, and give the host a
   DNS name (for example a staging name before DNS switches, or the final
   domain once tested).
   - Set up the host firewall with `deploy/firewall.sh`, matching the security
     group rules (TCP 80 and 443 open, SSH restricted to the operator's CIDR):

     ```sh
     sudo deploy/firewall.sh --dry-run --ssh-from OPERATOR_CIDR
     sudo deploy/firewall.sh --ssh-from OPERATOR_CIDR
     ```

   - Pin the new server's SSH host keys under its DNS name in
     `deploy/targets/known_hosts` (read them from the host's console or
     out-of-band provider panel).
   - Create a non-AWS target file in `deploy/targets/` (`hub.env` for the hub,
     or `NAME.env` for another gateway) with `SSH_HOST`, `SSH_USER` and
     optional `SSH_PORT` (and `DOMAIN` and `GATEWAY_NAME` for a regional
     gateway). Amazon IDs stay out.
   - Configure off-server backups in `deploy/targets/hub.backup.env` (or
     `NAME.backup.env`) with `BACKUP_ENDPOINT` (an `https://` DNS hostname for
     any S3-compatible store) and
     `BACKUP_CREDENTIALS_FILE=/etc/ct/backup.credentials`. On the new server,
     create `/etc/ct/backup.credentials` owned by `ct:ct` with mode `0600`
     containing `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`.
   - On the hub, configure steward mail alerts in
     `deploy/targets/hub.alert.env` with `ALERT_SMTP_URL` (`smtps://HOST:465`
     or `smtp://HOST:587`) and
     `ALERT_CREDENTIALS_FILE=/etc/ct/alert.credentials`. On the new server,
     create `/etc/ct/alert.credentials` owned by `ct-alert:ct-alert` with mode
     `0600` containing `SMTP_USER`, `SMTP_PASS`, `SMTP_FROM` and `SMTP_TO`.
3. **Deploy on the new server.** Build both server architectures with
   `scripts/build.sh` and deploy with `deploy/deploy.sh` (or
   `deploy/deploy.sh --target NAME`). `deploy/remote.sh` detects `arm64` or
   `x86-64` on the host, installs the matching pinned Caddy binary and
   `ct-gateway` binary, and creates `/var/lib/ct` and the systemd units.
4. **Copy the database and the receipt key.** Stop the gateway on both servers
   so only one copy writes to the database at any moment, take a clean SQLite
   online backup on the old server, and copy both `/var/lib/ct/ct.db` and
   `/var/lib/ct/receipt-ed25519.key` to the new server:

   ```sh
   # On the old server:
   sudo systemctl stop ct-gateway.service
   sudo -u ct sqlite3 /var/lib/ct/ct.db ".backup '/tmp/ct-move.db'"
   ```

   Transfer `/tmp/ct-move.db` and `/var/lib/ct/receipt-ed25519.key` (plus
   `/var/lib/ct-beacon/constellation-beacon.json` on a regional gateway) over
   SSH, then delete the temporary copies from `/tmp` on both hosts:

   ```sh
   # On the new server:
   sudo systemctl stop ct-gateway.service
   sudo rm -f /var/lib/ct/ct.db-wal /var/lib/ct/ct.db-shm
   sudo install -m 0600 -o ct -g ct /tmp/ct-move.db /var/lib/ct/ct.db
   sudo install -m 0600 -o ct -g ct /tmp/receipt-ed25519.key /var/lib/ct/receipt-ed25519.key
   sudo rm -f /tmp/ct-move.db /tmp/receipt-ed25519.key
   sudo systemctl start ct-gateway.service
   ```

5. **Switch the DNS names.** Update the `A`/`AAAA` records for `DOMAIN` and the
   wildcard `*.DOMAIN` (every box subdomain, `www`, `gateway` and `vancouver`)
   to point to the new server. To move DNS away from Route 53, copy all zone
   records including the wildcard `*.communitytokens.org` to the new DNS
   provider first, verify answers against the new nameservers, and then update
   the registrar's NS records.
6. **Watch the boxes return.** `ct-agent` dials out to port 443 by DNS name
   with backoff of 1, 2, 4 and up to 30 seconds, resolving the name anew on
   each try. Box tokens moved inside `/var/lib/ct/ct.db`, so producers stay
   enrolled. Check `deploy/deploy.sh --status`, confirm `/api/boxes` shows the
   boxes back online, run `sudo systemctl start ct-backup.service`, and verify
   with `deploy/restore-check.sh`. Raise the DNS TTL back to 300 s once steady.
7. **Update the Security & Privacy page.** Edit "Where the gateways run" in
   `web/security.html` (and its test in `web/security_test.go`) to state the
   new host location, merge through a pull request, and deploy.
8. **Keep the old server for one week.** Leave `ct-gateway.service` stopped on
   the old server for one week so the old copy stays intact while never
   handling live traffic alongside the new server. Decommission it after a
   clean week.

### Going back

If the new server fails after the DNS switch:

1. Stop `ct-gateway.service` on the new server so both copies never serve at
   once.
2. Point `DOMAIN` and `*.DOMAIN` back to the old server.
3. If the new server already served calls you want to keep, copy
   `/var/lib/ct/ct.db` back to the old server using step 4 before starting it.
4. Start `ct-gateway.service` on the old server and check `/api/boxes` and
   `deploy/deploy.sh --status` as boxes reconnect within 30 seconds.

### Running on your own premises

Running a gateway on hardware in an office or home adds four operational
considerations:

- **Ports from the internet:** forward TCP 80 and 443 from the router to the
  gateway host (80 for ACME HTTP-01 and redirects, 443 for HTTPS and agent
  WebSockets). Producers' `ct-agent` boxes need zero inbound ports because they
  dial out to port 443.
- **When the site's IP address changes:** run a small dynamic DNS updater on
  the host or router that updates both `DOMAIN` and the wildcard `*.DOMAIN`
  through your DNS provider's API whenever the WAN address changes.
- **Power or network cut:** a power or ISP outage takes the gateway offline
  until connectivity returns. SQLite WAL recovers cleanly on boot, and
  connected `ct-agent` boxes reconnect automatically within about 30 seconds
  once the gateway is reachable again.
- **Nightly copies in another building:** point `BACKUP_ENDPOINT` and
  `BACKUP_CREDENTIALS_FILE` at an S3-compatible bucket hosted in another
  building or region so a local fire, flood, or hardware loss leaves an
  off-site copy intact.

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

## DDoS protection and AWS WAF

Every gateway, on AWS or elsewhere, has the limits below from its next deploy on. An AWS gateway can have AWS WAF in
front as well (ADR 0102).

### What every gateway has

- **`ct-gateway`**: each network address has 6,000 calls a minute. A page's file costs a tenth of a call and a download
  20. An address alone may have about 850 requests open, and fewer when the gateway is full. A body has a minute to arrive
  and more when it is long, bodies and showcase pages hold 384 MiB of memory at most, and the gateway takes 8,192 connections
  (`--max-conns`).
- **Caddy (`deploy/Caddyfile`)**: 30 s and 64 KiB for a request's headers, 120 s for an idle connection.
- **Linux (`deploy/ct-hardening.sysctl`)**: `deploy/remote.sh` installs it as `/etc/sysctl.d/99-ct-hardening.conf`: SYN
  cookies, longer queues, shorter waits for connections that go nowhere. A rollback puts the earlier file back, or takes
  the file away when the earlier release has none. What it had set then stays until the computer restarts.
- **AWS Shield Standard**: at no cost on Elastic IPs and Route 53.

An IPv6 network of 64 bits counts as one address, here and in every other limit per address.

### During a flood

When it comes from a few addresses, lower the limit. It applies within two seconds:

```
deploy/admin.sh ip-rate 600
```

A visitor still gets the whole site under 600. An open dashboard costs 60 calls a minute, so more than ten of them behind
one address meet 429. Go back afterwards:

```
deploy/admin.sh ip-rate --clear
```

Put `--target frankfurt` or `--target singapore` before `ip-rate` for a regional gateway. A flood that carries keys has its
own section: "A key that floods the boxes".

### Before a meetup

The default holds 100 people who arrive within two minutes behind one Wi-Fi, 100 installs of `ct-agent`, or 100 open
dashboards. Raise the limit when you expect more: 60 for each dashboard that stays open, 75 for each other visitor.
For 200 dashboards:

```
deploy/admin.sh ip-rate 12000
```

`key-rate` is a limit of its own: 5 keys an hour from one address unless it is raised. Raise it when guests make their own
keys. Afterwards set both back:

```
deploy/admin.sh ip-rate --clear
deploy/admin.sh key-rate 5
```

### Putting AWS WAF in front (a regional load balancer)

`deploy/aws/create-waf.sh` puts an Application Load Balancer with an AWS WAFv2 WebACL in front of Caddy, in the gateway's
own region. Nobody has run it against AWS yet: its test runs against a stub. Try it on a regional gateway first.

The rules that read a body, and the one that wants a User-Agent, count and block nothing, since a prompt may hold HTML, a
path or an address. Every rule leaves sampling off, so AWS keeps no `Authorization` header and no cookie.

1. See what it would change (`--target NAME` for a regional gateway):

   ```
   AWS_PROFILE=communitytokens deploy/aws/create-waf.sh --dry-run
   ```

2. Make the certificate, the WebACL, the load balancer and their rules. Visitors still go to the server itself:

   ```
   AWS_PROFILE=communitytokens deploy/aws/create-waf.sh
   ```

   The first run ends while Amazon checks the certificate's DNS records. Run it again once `--status` says `ISSUED`: it
   adds the HTTPS listener and prints the `VPC CIDR`, for example `172.31.0.0/16`.
3. Move SSH to the name `ssh.DOMAIN`, which the script pointed at the server. After step 6 the other names lead to the load
   balancer, and that takes no SSH. In the target file (`deploy/aws/infra.env` for the hub) write
   `SSH_HOST=ssh.DOMAIN`. In `deploy/aws/known_hosts` write the server's three lines once more under that name. Merge both,
   and check that `deploy/deploy.sh --status` answers.
4. On the host, name the load balancer to Caddy and to the gateway. Deploys leave these files alone:

   - `/etc/caddy/trusted-proxies.conf`: `trusted_proxies static <VPC_CIDR>`
   - `/etc/caddy/edge-proxy.conf`, with the gateway's own domain:

     ```
     http://:8088 {
     	@www host www.communitytokens.org
     	redir @www https://communitytokens.org{uri} permanent
     	reverse_proxy 127.0.0.1:8080 {
     		flush_interval -1
     	}
     }
     ```

   - `/etc/ct/gateway.env` (mode 0644): `CT_TRUSTED_PROXIES=<VPC_CIDR>`

   Then `sudo systemctl reload caddy.service` and `sudo systemctl restart ct-gateway.service`. A network that the gateway
   cannot read stops it at its start, so look at once: `systemctl is-active ct-gateway.service` says `active`, or
   `journalctl -u ct-gateway.service -n 5` names the mistake.
5. Check that the certificate is `ISSUED` and the target is `healthy`:

   ```
   AWS_PROFILE=communitytokens deploy/aws/create-waf.sh --status
   ```

6. Point DNS at the load balancer. The script refuses while `SSH_HOST` leads there too:

   ```
   AWS_PROFILE=communitytokens deploy/aws/create-waf.sh --cutover
   ```

7. Close ports 80 and 443 of the server to everybody else, once visits and agents are well. Port 22 stays as it is:

   ```
   AWS_PROFILE=communitytokens deploy/aws/create-waf.sh --lock-origin
   ```

### Going back to the direct address

```
AWS_PROFILE=communitytokens deploy/aws/create-waf.sh --direct
```

It works at every step above. It opens ports 80 and 443 again and points DNS at the Elastic IP (`ALLOCATION_ID` in the
target file). Afterwards remove `/etc/caddy/trusted-proxies.conf`, `/etc/caddy/edge-proxy.conf` and `/etc/ct/gateway.env`,
reload Caddy and restart `ct-gateway`. Caddy renews a box's certificate when somebody visits, so after months behind the
load balancer the first visit to each box waits some seconds for a new one.

Run `--direct` before a rollback to a release from before ADR 0102. Such a release knows no proxy in front, and
`deploy.sh --rollback` stops while `/etc/caddy/edge-proxy.conf` is there.

### Another proxy in front

HAProxy, nginx, Cloudflare Tunnel or any other proxy takes the same files from step 4, with the proxy's network in
`trusted-proxies.conf` and in `CT_TRUSTED_PROXIES`. Both have to name it. With one of them missing, every visitor has the
proxy's address, and all share one limit. The gateway's journal says so once: "a caller has the address". A tunnel that
runs on the gateway's own computer arrives from `127.0.0.1`, so name `127.0.0.1` in both.

Name the proxy's own network and no more: whoever is inside it can give any address as a visitor's.
