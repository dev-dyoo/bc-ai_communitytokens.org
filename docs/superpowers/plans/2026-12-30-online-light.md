# An owner's light beside the clock: plan

Sev said on 30 December 2026: "There is an ugly bar that it shows everywhere, and we don't really need that. We just need
a tiny, minor indicator somewhere that we're online with our statuses." The rule above it: "Make sure that we're not
overwhelming the user." The decision is ADR 0104, which amends ADR 0070.

Decided with it: whoever shares nothing sees one line in the Start menu and nothing on the page; Offline is apart from
Sign out; the browser remembers its owner for 90 days from the last visit.

## Tasks, the test first in each

1. **The pass** (`internal/gateway/presence.go`). It holds 90 days, and one that still holds gets a fresh one.
2. **The light and its window** (`web/presence.js`, `web/frame.css`), beside the clock and at the end of a phone's taskbar.
   The bar goes from every page.
3. **The way in.** One line at the foot of the Start menu, and a form that a password manager knows.
4. **The last step of joining and YourBox.exe** offer it with one press, where the page holds the owner key.
5. **Honest words.** The window says what the server has taken, and what it has not.
6. **Beside BBS.EXE** (`2026-12-30-bbs.md`, whose pull request goes in first). Both add a line to the Start menu. Its
   seventeen lines share the height of the screen under one rule, and none is lower than 28 px.
7. **Every kind of page shows the light in one place:** the front page, BBS.EXE, the messenger, a premiere and a wrong
   address (`TestOwnerLightEverywhere`).
8. **The calls of an address** (ADR 0102). Each word of a page is one call (`TestPresenceFlood`), and an Offline that meets
   the limit says that it is not confirmed.

## Later, each a change of its own

- A look at the form with a password manager by hand, and at the light with a screen reader.
- A code from the laptop that signs in on the phone, so nobody types the key there.
