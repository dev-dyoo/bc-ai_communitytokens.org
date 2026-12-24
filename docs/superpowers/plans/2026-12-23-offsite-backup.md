# Nightly off-server backups: design and plan

**Goal:** Each gateway copies its SQLite database to S3 every night, and a script proves a copy restores. ADR 0003 promised this for after the demo. Approved by Sev on 23 December 2026.

**Architecture:** A systemd timer runs one oneshot service on the host. It takes SQLite's online backup, checks it, compresses it and uploads it with the server's instance role. A second script, run by the operator, downloads the newest copy and checks it.

## Decisions

- **One bucket per gateway,** in the gateway's own region, so each community's data stays where its server is. Private, all public access blocked, TLS required, SSE-S3, versioning on, copies kept 35 days and the first of each month for 400 days. The first copy of a month goes under `db/monthly/`, since a lifecycle rule picks by prefix.
- **Names:** the bucket, the role and the instance profile are `communitytokens-backup-GATEWAY-REGION`, with `hub` for the hub. `create-backup.sh` stops before its first change when that bucket exists and the gateway's config does not name it, unless `--bucket` names it.
- **Least access:** the instance role may only `s3:PutObject` under `db/` of its own bucket, to a key that is free. The host can neither read, list, replace nor delete copies. The operator's profile restores.
- **Credentials:** IMDSv2 role credentials, read for each run, handed to `curl --aws-sigv4` on standard input. They never reach a command line, a file or a log.
- **Upload:** `db/YYYY/MM/ct-UTC.db.gz` with its SHA-256 checksum header, so S3 refuses a damaged upload. The local working copy is deleted at the end, on failure too. The run refuses to start when free disk is under three times the database's size.
- **Time:** 09:20 UTC with a random delay of 20 minutes, `Persistent=true`, so a missed night runs at the next start.
- **Failure is visible:** the service fails, `remote.sh status` shows the last success and warns past 36 hours, and `deploy.sh --status` prints it.
- **No bucket configured:** the timer is installed and the run says there is nothing to do, so a gateway without a bucket deploys as today.
- **Litestream** was considered: it streams every write, at the price of another pinned program with standing access to the database. A night's loss is acceptable today; the ADR says when to look again.
- **What a copy holds:** key hashes, box names, declared places, counts and timings. Prompt and answer text is in no table.

## Tasks

- [x] **1. Host.** `deploy/ct-backup.sh`, `deploy/ct-backup.service`, `deploy/ct-backup.timer`, installed by `deploy/remote.sh` and `deploy.sh`, included in saved and restored config; `backup.env` stays the host's on a rollback, so an older release cannot unset the bucket. `scripts/test/test_backup.sh` with stubs for `curl`, the metadata address and `sqlite3` where needed: success, failed integrity check, refused upload, no role, no bucket, low disk, credentials absent from arguments and output, the working copy gone after each.
- [x] **2. Bucket.** `deploy/aws/create-backup.sh`: bucket, policy, lifecycle, role and instance profile, safe to run again, `--dry-run` that prints each change and makes none. Tested against a stub `aws`. It is written and tested here and is not run.
- [x] **3. Restore check.** `deploy/restore-check.sh`: newest copy into a new private folder, checksum, `integrity_check`, foreign keys, row counts, the age of the newest call, then opens it with this build's `ct-gateway` on loopback. It never writes to a live host.
- [x] **4. Docs.** ADR 0061, `docs/operations.md` (restore steps), `docs/architecture/4-deployment.md`.
