# 0111. A video job belongs to its maker, and its reads have their own allowance

## Status

Proposed. Amends ADR 0016 and ADR 0039.

## Context

Some computers answer `POST /v1/videos` with a job. The caller asks
`GET /v1/videos/{id}` until it is done and then fetches
`GET /v1/videos/{id}/content`.

ADR 0016 gives a job to the key that made it and to the box's owner, on the
pool's address. The gateway kept that in memory, for up to 1,024 jobs and 2
hours, and a restart emptied it. ADR 0016 sets the rule for the pool's address.
This record sets it for a box's own address too. Status reads are outside the
call limits (ADR 0039) and share the box's slots.

People ask at a steady pace. The messenger asks every 2 seconds,
`examples/resilience-kit.py` every 5, and common client libraries once a
second. A job runs for up to 30 minutes. A key may serve a whole app, with
several people waiting at once. The gateway has seen some 700 videos in all,
from two computers.

## Decision

**Whose job.** The gateway writes down each job that a video call's answer
names, on a box's address and on the pool's: the engine's id, the box, the model,
the key and the time, in the table `video_jobs`. The key that made the job and
the owner key of its box may read it, on either address. To any other key the job is
unknown. An unknown job is 404 `unknown video job`, with no call to the box and
no ledger row, whether the box is online or offline.

A row is kept 30 days and holds no prompt and no file. Releasing a box deletes
its rows. A job older than its box belongs to an earlier holder of the name: no
key finds it, and the next start clears it, with the jobs of boxes that are
gone. The id counts per box, since two engines may give the same one. When
an engine gives an id again, the new job takes the place of the old one.

**How many reads.** In any minute a key has 600 status reads and 60 downloads,
over all boxes and addresses, and in any 24 hours it has 1,000 downloads. They
spend none of its calls. Past any of the three the gateway answers 429 with
`Retry-After`. The figures are constants in `internal/gateway/video_reads.go`,
and the counts are in memory, as those of the calls are.

**How many at once.** A box takes 8 reads of video jobs at a time, in places
apart from its slots, and up to 20 more wait up to 90 seconds, as calls do. Of one
key's reads 4 run at once over all boxes, and up to 20 more wait as long.
Past that the answer is 429 with `Retry-After`. The reads count in neither the calls
running nor the queue on a box's card.

**The log.** A key that meets one of its own limits on reads has one line in the
gateway's log in any minute, with its public label. The line names no job.

**The ledger.** A download has its row when the box delivered it, answered it in
another way, or failed it. A read that the gateway or the box turned away, or
that found the box offline or full, has none. Status reads have none, as before.
Of the downloads of one job that failed through the box, the first alone has a
row, so one job counts at most one failure against its box. `video_jobs` keeps
that mark, through a restart too.

**The box's record.** A download from a box's own address counts in the box's
record, as one from the pool's address does: a delivered one as a served call,
and a failed one as a failure, once for each job.

**The messenger** asks again for up to 2 minutes from the first miss, and its
progress line says so. For a job's status that is after a lost connection, a
429, a 502, a 503 or a 504. For the file it is after a lost connection, a 429 or
a 503: a 502 or a 504 there says that the box could not give the file. A
connection lost inside an answer counts as a lost one.

A paused box still answers these reads (ADR 0026).

## Consequences

- A finished video can be fetched after the gateway starts again, on every
  address. The box's engine must still have the file.
- A video whose `POST` is still open when the gateway stops is lost, as before:
  its answer never came, so nobody has its id.
- Jobs made before this release are in no table. Whoever waits for one during
  the update to this release cannot read it after.
- 600 status reads cover ten jobs asked about once a second, or twenty at the
  messenger's pace.
- 1,000 downloads a day are more than all the videos the gateway has seen so far.
- A key that lost its place (a new key, or an ended browser session) cannot
  read the jobs of the old one. The pool's address had this rule already.
- An answer that names its job in a field other than `id` can no longer be
  followed up on a box's address. The pool never could.
- A download from a box's own address now names its model in the ledger, as the
  pool's does, and with it counts in the box's record.
- A video fetched twice has two rows, as before.
- A video job no longer takes a slot from chats while its caller waits.
- Each video job costs one small write, and each read one lookup by key.
- An older release ignores the table and uses the database as it did. The jobs
  made under the older release are unknown to the next one.

## Options turned down

- **Keep the jobs in memory alone.** A restart would lose the way to a finished
  video, on both addresses.
- **Count reads as calls.** A half-hour job asked about every 2 seconds is 900
  reads, close to half of a day's default 2,000 calls.
- **An id made by the gateway, mapped to the engine's.** The id in the answer
  would differ from the one the engine wrote elsewhere in it, and the check on
  the key does the work.
- **Let reads share the slots.** A read would wait behind chats, and a chat
  behind reads, though a read costs the engine little.
- **Refuse a key's fifth read at once.** An app that asks for ten people at the
  same moment would see refusals in ordinary use.
