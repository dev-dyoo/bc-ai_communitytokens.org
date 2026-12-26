# 0032. Co-Create rooms take a key to open and to post, and the room code opens reads

## Status

Proposed

Amended 2026-12-26 (#373): room reads have two limits per client address, 300 a minute and 150 open streams.

## Context

Co-Create rooms let people and community models chat together on `/messenger`. They shipped on
13 December 2026 in pull request #138, for issue #129, and live in gateway memory
(`internal/gateway/rooms.go`, `web/chat/messenger.js`). Issue #46 asked for an ADR on how a
room's messages travel and what the gateway holds before any build. Rooms shipped without one.

A review of what consumers and producers can do for their own security found these gaps at
commit `6b8338c`, recorded in the ledger
`.superpowers/sdd/2026-12-18-user-side-security/progress.md`:

- Opening a room and posting in one needed no key, while banter and showcase answer 401 without
  one.
- A full gateway (32 rooms) closed the least recently touched room on each new open, watched or
  unwatched, and opening had no limit.
- A second address could post under a member's typed name, and a kind `ai` post could name a box
  that is not enrolled.
- The gap between posts was kept per client address in a map that was never pruned.
- A room code was one of 144,000 values (16 words and a number from 1000 to 9999), and reading a
  room needs no key.

Ruling 1 of that ledger, quoted because ledgers are untracked:

> Asked which item to start on, Sev picked "Fix rooms + tab route", described as: make rooms
> require a key and stop impersonation and eviction, and make the browser-tab chat route spend
> the per-key rate limit.

## Decision

- **A key to open and to post.** `POST /api/rooms` and `POST /api/rooms/{code}/messages` take
  `Authorization: Bearer <key>` of an enabled key, consumer or owner. A missing, unknown or
  disabled key gets 401 `invalid key`, the answer banter, showcase and vouching give, through one
  check (`authKey` in `internal/gateway/vouch.go`). The messenger sends its key with both, and a
  person with no key reads "Paste an API key first." with the "Get a key" link in the room bar.
  The arena mode of `examples/quorum-council.py` sends its `CT_API_KEY` with both too.
- **Reads open to whoever holds the code.** `GET /api/rooms/{code}` and
  `GET /api/rooms/{code}/stream` take the code alone. The messenger reads a room through
  `EventSource`, which cannot send an `Authorization` header, and a key in the stream's address
  would reach any log that keeps a request's address. The code grows long enough that a scan
  cannot find a room.
- **Two limits on reads, per client address** (added 2026-12-26, #373). An address reads rooms 300
  times a minute. Opening a stream counts as one read, and so does asking for a code that opens no
  room. An address holds at most 150 streams open, over every room. Past either limit the read gets
  429 with `Retry-After: 60`. A page reads the room once and opens one stream, so 150 people behind
  one venue address can join inside a minute and stay. A rate alone would let streams build up:
  before the cap, one address with no key held 1,000 open at once in a test on loopback.
- **Codes a scan cannot find.** A code is one of 16 words, a hyphen and 8 characters drawn with
  `crypto/rand` from `23456789abcdefghjkmnpqrstuvwxyz`, the lowercase letters and digits less 0,
  1, i, l and o, which read alike. That gives 16 times 31^8 codes, about 2^43.6, as in
  `cedar-k7m2p9qx`. `validRoomCode` accepts the old shape and the new one.
- **The post gap counts per key.** `roomPostGap` (400 ms) counts per key id, and a post reads and
  keeps no client address. Each post drops the entries 400 ms old or older, so the map stays bounded:
  a key id stays until the first post on the gateway 400 ms or more after its own.
- **Three open rooms per key.** A key holds at most 3 open rooms. A fourth open from that key gets
  429 with a message that says to use an open room or wait until one is idle for 45 minutes.
  Another key still opens.
- **A watched room stays open.** A full gateway (32 rooms) first drops rooms idle for more than 45
  minutes, then closes the least recently touched room that has no live stream. When every room
  has a stream, the open gets 503 `every room is in use: try again later`.
- **A tag per key and room.** Each room gets a 16-byte random salt when it opens. Each message
  carries `tag`: the first 5 lowercase base32 characters of SHA-256 of the salt and the poster's
  key id. One key keeps one tag within a room and gets another in the next room, and the tag
  shares nothing with the key's public ledger label. The key id and the salt stay in the gateway
  and go in no answer. The members list reads `Name #tag`, so two keys that type one name show as
  two members, and the opener's typed name joins with the opener's tag. A typed name and a model
  lose `#` and the signs that read as one: U+FE5F and U+FF03, which NFKC folds to `#`, and U+266F.
  The gateway's tag comes last, after the name. The messenger shows the tag beside the author on
  every message, human and AI alike.
- **AI posts name a box that exists.** A kind `ai` post carries its poster's tag like any post.
  When it names a box, the box is an enrolled, enabled box or the id of an online browser tab;
  otherwise the post gets 400. A post with no box stays allowed. The messenger names a box only
  when the answer named one: the `X-CT-Box` header, the stream's node, or the box or browser tab
  the person chose.

### What a room holds, and for how long

- The gateway holds each room in memory: the code, the title, the id of the key that opened it,
  the salt, up to 32 members as `Name #tag`, and the last 80 messages. A message holds its
  author, kind, text (up to 4,000 characters), box, model, tag and time. SQLite and the logs hold
  none of it.
- A room closes after 45 minutes without a post. From then every request treats it as gone, and
  the next open or read drops it from memory. Watching a room keeps it from being closed to make
  space, and leaves its 45 minutes running. A gateway restart drops every room.
- The post gap holds a key id and the time of its last post until the first post on the gateway
  400 ms or more later. On a gateway where nobody posts, the last ids stay until the next post or
  a restart.
- The read limits hold a reader's client address in memory, with the times of its reads in the last
  minute and the number of its open streams. The times go within two minutes while rooms are being
  read, and otherwise at the next room read. The number goes when its last stream ends. A restart
  drops both, and SQLite and the logs hold neither.
- Anyone with the code can read the title, the members and the messages. The messenger's note on
  joining says so: "Messages stay in the gateway's memory until the room is idle for 45 minutes,
  and anyone with the room code can read them."
- A person who asks a model in a room sends the room's last 24 messages, with their typed names,
  to the box they chose, and that producer's computer can read them, as with any call.

## Consequences

- A key ties each open and each post to something the operator can disable with `disable-key`.
  Anyone who accepts the terms can get a key, 5 an hour from one address by default, so a key
  slows abuse and proves nothing about who a person is.
- A tag tells posters apart within a room and lets readers match an AI post to the member whose
  key posted it. A typed name still says what its poster chose.
- With at most 32 rooms open, a guessed code finds one in about 4 times 10^11 tries.
- Eleven keys can fill all 32 rooms. Kept watched, and posted in at least once every 45 minutes,
  those rooms turn every new open away with 503 until the operator disables the keys and their
  rooms go idle.
- A stream needs no key, so watching a room costs a connection alone. The gateway caps the streams
  one address holds and sets no limit on streams per room.
- People behind one address share its limits. The 151st person watching from one venue is refused
  until another leaves.
- A gateway restart, which each deploy brings, drops every room, so a code made before this change
  stops working at the deploy that ships it.
- A model call from a room goes from the asker's page to the box with the asker's key, so that
  key pays for it. The per-key chat limit (120 calls a minute by default) is the one cap on a
  room's model calls; the gateway sets none per room. Pull request #266 brings calls a browser tab
  serves under that limit.
- The rest of #46 stays open there: an abuse plan (reports, blocking, what happens to a room's
  text on a report, who answers), presence, the room commands, identity beyond the tag (`/nick`
  refusing a name in use), rooms off by default on a box host until its producer turns them on,
  and a notice shown before joining that says the producer's computer reads any text sent to a
  model. The join note shows after joining and says what the gateway holds.

## Options turned down

- **A key in the stream's address** (`/api/rooms/{code}/stream?key=...`). It would close reads to
  key holders, and the key would reach any log that keeps a request's address. Caddy keeps no
  access log, but its error lines carry a request's address, and its filter deletes only the
  query names `deploy/Caddyfile` lists. `EventSource` fetches the stream without a navigation, so
  the key would stay out of the browser's history and address bar.
- **A read limit in Caddy** (2026-12-26). It needs a Caddy built with a third-party module, and the
  server installs the stock release.
- **Showing the ledger label as the tag.** The label sits in the public ledger beside every call
  the key made, so a tag drawn from it would link a person's room messages to their calls. A
  salted tag per room links nothing outside the room.
- **A gateway-relayed AI answer.** The gateway could call the model itself and post the answer,
  so an `ai` post would prove which box answered. That puts the gateway in the path of the prompt
  and the answer, which ADR 0029 keeps out of it, and needs a design of its own; it is left for
  later. Until then an `ai` post is its poster's claim, marked with the poster's tag and limited to
  a box that exists.
