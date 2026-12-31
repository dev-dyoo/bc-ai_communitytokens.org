# 0110. What the gateway stores and shows has a size

## Status

Proposed

## Context

Everybody reads the same few answers, such as the list of boxes, the latest
calls and the showcase, and one SQLite file on a 20 GB volume holds all of it.
The gateway bounds the number of calls (ADR 0048, ADR 0102), the memory they take
and one showcase page (ADR 0064). This record does the same for what stays: a
computer's card, a model's name in the ledger, all showcase pages together, the
enrollments of the steward's invites, and the space left on the volume. It also
gives the steward a command that takes down a page published through
`POST /api/showcase`, as `showcase-remove` does for a maker's entry.

On 31 December 2026 the 17 computers on the hub had 3 models at most, the longest
model name in the lists had 38 characters, and the largest entry of `/api/boxes`,
badges and counts included, 6 KB. Nine published pages held 15 MiB, six of them
by one publisher with 11 MiB, and the largest page 4 MiB.

## Decision

- **A card holds at most 64 KiB, 256 models and 200 characters for a text**, 1,000
  for the GPU field, which lists every kind of GPU, and 64 for a model's size and
  labels. The gateway cuts what is over, at redeem, in the hello that opens a
  connection and in every later one, and the journal says so once. The box stays
  online and serves the models at the head of its list. Sharing hours that a card
  itself carries are dropped first, since they come over the agent's connection.
- **A model's name has at most 200 characters.** A model with a longer one is left
  off the card, since a shortened name would call no model. A call that names a
  longer one gets 400 with the same words on every route: the pool, a box and a
  shared tab. `InsertUsage`, the one place that writes a ledger row, keeps the
  first 200 characters whatever it is given.
- **A shared tab's answer and its row name the tab's own model.** A call to a tab
  goes on whatever model it asks for, as before.
- **Showcase pages have two totals**, 200 MiB for one publisher and 500 MiB for
  the gateway. `ct-gateway admin showcase-page-room` sets both, up to 10 GiB, and
  shows what is used. Both change in one transaction and are read in one statement.
  The pages are added up in the transaction that writes the page. A
  page in place of an older one counts the difference, and one that is no larger
  always goes in, also after the steward lowered a total. A page counts 256 KiB at
  the least, so the totals bound the list of pages too. Past a total the answer is
  507, with the total and what still works in words.
- **500 MiB is what the volume has room for.** A server keeps 20 copies of its
  database from its deploys beside the live one, so 500 MiB of pages take 10.5 GB
  of the 20.
- **The steward's invite starts as many enrollments as an owner's**: 10 a minute
  and 40 in 24 hours.
- **What an enrollment said of a computer goes a day after it ended**, at the start
  of `serve` and once a day. One that brought no box goes whole. A confirmed one
  keeps its row, since the box stands on it, and of the card the hardware, from
  which the badges read the day a computer joined. The box has a card of its own.
- **A tenth of the database's volume stays free, 2 GiB at most.** Below that the
  gateway answers 507 to a new showcase page, a new entry for the showcase and an
  enrollment. Calls, the ledger, keys, admin commands and everything published go
  on. 2 GiB is the room that the nightly copy needs for a database with all the
  pages the totals allow: three times its size (ADR 0061), and some beside it. The
  free space is read at most once in 5 seconds, on Linux and macOS. Where it cannot
  be read, writes go ahead. An enrollment refused for space uses up none of the
  starts of its invite or its owner key.
- **`ct-gateway admin showcase-page-remove` takes a published page down** by its id
  or by the address of its preview.

## Consequences

- The database keeps its form: no column, table or index is new, so an older
  gateway opens it after a rollback, and the new one again after that. An older one
  shows a confirmed enrollment that is more than a day old with its hardware alone.
- A computer that shares more than 256 models shows and serves the first 256. The
  producer sees which in the box's model list.
- A program that reads `model` from a tab's answer gets the tab's model where it
  used to get back the name it sent.
- A person whose install command meets a server short of space runs the same command
  again later, within the ten minutes of its code.
- `showcase-page-remove` has no undo. SQLite keeps the room of a removed page inside
  the file and fills it again, so the file stays as large as it was.
- The journal gets a line when the space runs short, and `df` on the server shows it.
  [operations.md](../operations.md), "Showcase pages and disk space", says what to
  clear.

## Options turned down

- **Refuse a card that is too large.** The computer would be offline over a list
  that is a little long, and its owner would have to find out why.
- **Refuse a tab's call that names another model.** Programs that send a fixed name
  work with a tab today.
- **A limit on the number of pages beside the totals.** One figure for the steward
  to think about does both.
- **Delete every old enrollment.** A badge's date rests on the confirmed ones.
- **Keep a running sum of the pages.** The rows are few and the sum reads their heads
  alone, so a second figure would be one more thing to hold true. The sum for each
  publisher takes the sizes out before it groups them, since SQLite would sort the
  pages along with their owners.
- **A setting for the reserve.** A tenth of the volume fits a small server and a large
  one.
