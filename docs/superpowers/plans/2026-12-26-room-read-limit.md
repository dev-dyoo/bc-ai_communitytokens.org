# Room read limit: plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One client address can read Co-Create rooms at most 300 times a minute and hold at most 150 room streams open, and a page that is refused says what to do next. Carries out #373, and adds the stream cap, which #373 does not ask for.

**Architecture:** A third `rateWindow` on `Gateway`, beside `enrollUninvitedIP`, keyed by `clientIP(r)`. `getRoom` and `streamRoom` ask it first. `roomState` counts open streams per address under its own mutex. The messenger's stream handler tells a closed stream from a dropped one.

**Tech stack:** Go, the messenger's plain JavaScript, chromedp for the browser test.

**Spec:** issue #373 and ADR 0032.

## Decisions

- **300 reads a minute.** Joining costs two reads: the room, then its stream. So 150 people behind one venue address can join within the same minute. Addresses shared by many people meet rate limits more often than others (Cloudflare, October 2025), so the figure sits well above normal use and still stops a loop. A read of a full room sends 0.3 to 1.3 MB and takes under 1 ms, measured on 26 December 2026.
- **150 open streams per address.** A rate alone slows a build-up of streams and does not stop it: on `a4a2b69` one address with no key held 1,000 at once. OWASP's WebSocket cheat sheet asks for a cap per user, or per address where users are not identified. The figure matches the 150 joins above. A refused stream gets `429`, `Retry-After: 60`, and `too many open room streams from this address: close one and try again`.
- **Every GET counts once, before the code is looked at.** A wrong or malformed code spends a read too, so guessing codes is limited as well.
- **A stream counts when it opens.** Messages on an open stream cost nothing.
- **Refused reads do not count,** as `rateWindow` works today. Service returns as the minute rolls on.
- **The answer** is `429`, `Retry-After: 60`, and `too many room reads from this address: try again in a minute`.
- **Posting and opening a room keep their own limits** and spend none of this one.
- **ADR 0032 is amended.** It says rooms read and keep no client address. That changes: the gateway now holds a reader's address in memory for the window. No new ADR number is taken.
- **The page needs a change.** By the HTML standard, an `EventSource` that gets anything but 200 closes for good. The page then says "Reconnecting..." forever, and a later post of one's own flips it to "Connected live". A 404 after a gateway restart does the same today.

## Global constraints

- Canadian spelling, no em dashes, and the house prose rules in `CLAUDE.md`.
- No gate file changes, and no `ct-agent` version bump: the agent is untouched.
- The room code, the address and message text go in no log line.

## Out of scope

- A key to read a room. It would count people instead of addresses and end keyless watching, which ADR 0032 chose. That is Sev's decision.
- A limit in Caddy. It needs a build with a third-party module, and the server installs the stock release.
- The `RateLimit` header fields, still an IETF draft in November 2026.
- Limits by IPv6 subnet. #242 holds that question for key minting, and this limit follows `clientIP` as the others do.

## Review focus

1. A venue: 150 people behind one address join within a minute. All get in. (Task 1, `TestRoomPageStaysUnderReadLimit`)
2. A page whose stream drops and reconnects every 3 seconds for a minute. It is never refused. (Task 1, same test)
3. A reader at the limit who also posts. The post goes through. (Task 1, `TestRoomReadsLimitedPerAddress`)
4. A page whose stream is refused. The room bar says updates stopped and how to return, and a post leaves that line in place. (Task 2, `TestChatRoomStreamRefused`)
5. Streams that end, by the reader leaving or the room closing. Each gives its place back. (Task 1, `TestRoomStreamsCappedPerAddress`)

---

### Task 1: The limit in the gateway

**Files:**
- Modify: `internal/gateway/rooms.go` (constant, helper, `getRoom`, `streamRoom`), `internal/gateway/api.go` (field and constructor)
- Test: `internal/gateway/rooms_test.go`
- Docs: `docs/adr/0032-co-create-rooms-take-a-key.md`, `docs/architecture/6-security-privacy-and-limits.md`, `docs/architecture/3-components-gateway.md`

**Interfaces:**
- `roomReadsIPPerMinute = 300` and `maxRoomStreamsPerIP = 150` in the `rooms.go` constants
- `roomState.streamsBy map[string]int`: open streams per client address; an address with none leaves the map
- `Gateway.roomReadIP *rateWindow`, made with `newRateWindow(time.Minute)`
- `func (g *Gateway) allowRoomRead(w http.ResponseWriter, r *http.Request) bool`: writes the 429 itself and returns false

- [ ] **Step 1: Write the failing tests.** All use the fake clock. A helper `readRoomFrom(addr, path string) apiResp` sends the GET from loopback with `X-Forwarded-For: addr`. For a stream it passes a context that is already cancelled, so the handler returns after its snapshot and a missing limit fails the test instead of hanging it.

| Test | Asserts |
|---|---|
| `TestRoomReadsLimitedPerAddress` | 300 reads from `203.0.113.7` get 200. The 301st gets 429, `Retry-After` `60` and the message. `203.0.113.8` still gets 200. A post with a key from the first address gets 200. After `fc.Advance(time.Minute)` the first address gets 200. |
| `TestRoomStreamSpendsOneRead` | One stream and 299 reads get 200. The next read and the next stream both get 429 with `Retry-After` `60`, and `roomSubs(code)` is 0. |
| `TestRoomGuessesSpendReads` | 150 unknown codes get 404 and 150 malformed codes get 400. The next read of an open room gets 429. |
| `TestRoomPageStaysUnderReadLimit` | From one address, 150 joins (a read and a stream each) get 200. In the next minute, a stream every 3 seconds, 20 in all, gets 200 each time. |
| `TestRoomStreamsCappedPerAddress` | With 150 streams held open from one address, over two rooms, the 151st gets 429 with `Retry-After` `60` and the message, and another address gets 200. One stream ends and the next open gets 200. When every stream has ended, `streamsBy` is empty. |

- [ ] **Step 2: See them fail.** `go test ./internal/gateway -run 'TestRoom(Reads|Stream|Guesses|Page)' -count=1`. All but one fail with 200, 404 or 400 where 429 is wanted. `TestRoomPageStaysUnderReadLimit` passes, since it guards against a limit set too low. Prove it later by setting the constant to 200 and seeing it fail.
- [ ] **Step 3: Add the constant, the field and `allowRoomRead`,** and call it first in `getRoom` and `streamRoom`.
- [ ] **Step 4: See them pass.** Same command, then `go test ./internal/gateway -run TestRoom -race -count=1`. Run the constant-at-200 check, and put 300 back.
- [ ] **Step 5: Update the docs.**
  - ADR 0032: a dated amendment line under Status naming #373. "Reads open to whoever holds the code" gains the limit. "Rooms read and keep no client address" becomes true of posts alone. The consequence "the gateway sets no limit on streams per room" names the cap per address.
  - Page 6: "Reads per client address" and "Open streams per client address" rows in the rooms limits table. In the "Kept" table, a row for the reader's address: in gateway memory, dropped by the first read a minute or more later, or by a restart. Remove "rooms keep no client address" from the post gap row.
  - Page 3: the two GET rows name the limit, and the `rooms.go` line numbers match the new file.
- [ ] **Step 6: Commit.** `feat(gateway): limit room reads and open streams per address (#373)`

### Task 2: The page says when live updates have stopped

**Files:**
- Modify: `web/chat/messenger.js` (`joinRoom`, `postToRoom`, one new function)
- Test: `web/messenger_test.go`, `test/browser/chat_test.go`

**Interfaces:**
- `function roomLiveText()`: returns `"Live updates stopped. Leave the room, wait a minute, then join again."` when `state.room.es` is closed (`EventSource.CLOSED`), `"Reconnecting..."` when it is connecting, and `"Connected live"` otherwise

Changed after the branch review: that advice is wrong for a room that is gone, since leaving clears the last copy of its messages, and for the stream cap, where a join a minute later can be refused again. The browser hides the stream's status, so the page reads the room once and `roomStoppedText(status)` words the advice: 404 says the room has closed and to copy first, 429 keeps the text above, 200 says too many people may be watching from this address, and any other answer says the room may have closed and to copy first. `joinRoom` also puts the code in the code box, so a refused first read keeps a new room's code (`TestChatRoomKeepsCodeWhenRefused`), and it closes a stream that a second press on Join opened.

- [ ] **Step 1: Write the failing tests.**
  - `TestChatRoomStreamRefused` in `test/browser`: the test spends 299 reads against the test site, then the page joins. Its read is the 300th, and its stream the 301st. Within 5 seconds `#room-meta` starts with "Live updates stopped." The page then posts a line, and `#room-meta` still starts with that text. `p.expect` allows the 429 on the stream's path.
  - `TestChatRoomLiveText` in `web`: `roomLiveText` holds the three texts and `EventSource.CLOSED`. The `error` handler and `postToRoom` both use `updateRoomUI(roomLiveText())`. This one runs in the default stages.
- [ ] **Step 2: See them fail.** `go test ./web -run TestChatRoomLiveText -count=1` and `CT_BROWSER=1 go test ./test/browser -run 'TestChatRoomStreamRefused$' -count=1`. The browser test shows "Reconnecting..." where the new text is wanted.
- [ ] **Step 3: Add `roomLiveText`** and use it in the `error` handler and in `postToRoom`.
- [ ] **Step 4: See them pass,** with `TestChatRooms` beside them, since it checks "Connected live" after a post.
- [ ] **Step 5: Commit.** `fix(messenger): say when a room's live updates have stopped (#373)`

### Final checks

- [ ] `./check.sh` passes. Keep its last line for the pull request.
- [ ] `./check.sh integration`: the arena script reads rooms, so its test must still pass.
- [ ] One fresh reviewer reads the whole branch. Fix what they find and rerun the affected tests.
- [ ] Look again for new work on #373 and for merges that touch `rooms.go`, then rebase.
- [ ] Human reads the pull request text on a page. Then push and open it.
