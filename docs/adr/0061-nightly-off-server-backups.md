# 0061. Each gateway copies its database to its own S3 bucket every night

## Status

Proposed

## Context

ADR 0003 keeps a gateway's state in one SQLite file on one server. The copies
a deploy takes sit on the same volume, which goes when the server goes. ADR
0003 left a nightly copy to S3, with a restore test, for after the demo. More
gateways are planned, each with its own server and community.

The maintainer approved the plan
`docs/superpowers/plans/2026-12-23-offsite-backup.md` on 23 December 2026.

A copy holds what the database holds:

- keys, tokens, invites and enrollment codes, as SHA-256 hashes;
- box names and cards, declared places, and private fields: the producer's
  hostname and engine address, a key's own note, and the address a key was
  asked for from, which the gateway blanks once the key is an hour old;
- the ledger's counts and timings, settings, vouches, plugins and nodes;
- the showcase pages people chose to publish.

Prompt and answer text is in no table, so it is in no copy. The receipt key is
a file of its own and stays on the server.

## Decision

- **One bucket for each gateway, in the gateway's own region.** A community's
  data stays where its server is. The bucket blocks all public access,
  requires TLS, encrypts with SSE-S3 and keeps versions.
  `deploy/aws/create-backup.sh` makes it, prints its changes under
  `--dry-run`, and is safe to run again.
- **The bucket and the role carry the gateway's name:**
  `communitytokens-backup-GATEWAY-REGION`, with `hub` for the hub, so two
  gateways in one region stay apart. When the bucket exists and the gateway's
  own config does not name it, the script stops before its first change. A run
  that failed halfway leaves it so, and `--bucket NAME` lets the next run take
  that bucket.
- **Copies stay 35 days, and each month's first copy 400 days.** Lifecycle
  rules pick by prefix, and S3 takes the shorter time when two rules match. So
  daily copies go to `db/YYYY/MM/ct-UTC.db.gz` and the first copy of a month
  to `db/monthly/YYYY/MM/ct-UTC.db.gz`. A deleted copy stays 7 more days as an
  old version.
- **The server may add copies and do no more.** Its instance role allows
  `s3:PutObject` under `db/` of that bucket in that account, and only with
  `if-none-match`, so S3 refuses to replace a copy. The server can neither
  read, list, replace nor delete one. The operator's AWS profile restores.
- **A systemd timer starts one run each night** at 09:20 UTC, with a random
  delay of up to 20 minutes. A missed night runs at the next start. The run,
  `deploy/ct-backup.sh`, works as the user `ct`:
  - it stops when free disk is under three times the database's size;
  - it takes SQLite's online backup, runs `PRAGMA integrity_check` on the copy
    and compresses it;
  - it reads the role's credentials through IMDSv2 and hands them to
    `curl --aws-sigv4` on standard input, so they are in no argument, file or
    log. S3's error answers can repeat the session token, so the log gets the
    HTTP status and the error code alone;
  - it sends the SHA-256 in the signed headers, so S3 refuses a damaged upload;
  - it deletes its working copy at the end, on failure too.
- **A failure is visible.** The unit fails, and `deploy/deploy.sh --status`
  prints the last copy and warns past 36 hours.
- **A deploy depends on none of it.** The job installs the nightly copy after
  the release is healthy, in a step whose failure prints a warning and puts the
  earlier parts back. A rollback puts back the older release's script and
  units in the same way. It keeps the server's `backup.env`: a release from
  before the bucket would name none, and the copies would stop.
- **`deploy/restore-check.sh` proves a copy restores.** It checks the newest
  copy's SHA-256, integrity and foreign keys, and opens it with this checkout's
  `ct-gateway` on loopback, all on the operator's computer.
- **`deploy/aws/backup.env` holds the bucket, the region, the prefix and the
  paths.** With no bucket named, the run says there is nothing to do.

## Consequences

- A lost server costs up to a day of calls, keys and enrollments, where it
  cost all of them.
- A restore is done by hand, with the steps in `docs/operations.md`. It
  brings back keys, boxes and vouches that were disabled or revoked after the
  copy, so the steward repeats those.
- Personal details in a row live on in copies for up to 407 days after they
  leave the live database.
- Every program on the server that can reach the instance metadata address can
  take the role. `ct-gateway` cannot: its unit allows loopback alone. A thief
  of the role can add files under `db/`, a false newest copy among them, and
  the earlier copies stay as they are.
- The copy holds hashes and private fields, so whoever holds the operator's
  AWS profile can read them.
- One PUT takes 5 GB at most. A compressed copy near that size needs a
  multipart upload.
- Each gateway costs one more bucket and role to look after.

Look again at the choice when a day's loss is no longer acceptable, when the
database takes longer than a few minutes to copy, or when a gateway runs on
more than one server.

## Options turned down

- **Litestream.** It streams every write, so a lost server costs seconds. It
  is another pinned program, with standing access to the database and a role
  that lists and deletes.
- **EBS snapshots.** They hold the whole disk, the TLS and receipt keys
  included, and restore a volume where one file is wanted.
- **The AWS CLI on the server.** It is a large install for one PUT, and curl
  is there already.
- **A role that may also list and read.** A run could then check its own
  upload, and a break-in on the server could read every old copy. The checksum
  in the request gives the first without the second.
