# 0105. The BBS is a menu of links, and one extra door

## Status

Proposed. It builds on ADR 0082 (the frame), ADR 0083 (which computers the front page shows), ADR 0094 (the parts of the
interface) and ADR 0096 (the voice of the site), and adds a sixteenth line to the Start menu of ADR 0082. Sev approved
the drawing on 30 December 2026.

## Context

People in the community asked for Community Tokens as a bulletin board of the old kind: in a terminal, in the browser and
on a phone. The site works for newcomers today: three presses from the front page to an answer, four to the command that
shares a computer, three to a key. Sev's rule for this change stands above its wishes: "Make sure that we're not
overwhelming the user, so they still have to have streamlined user flows. Right now, it's working, so when we add the
BBS, the goal is not to confuse."

A terminal inside a web page serves neither a thumb nor a screen reader well. Packages for bulletin boards bring accounts,
mail and boards of their own: a second community beside this one.

## Decision

**`/bbs` is one page: a window with a green screen in it, and seven lines, each a link to a page that exists.** One
clicks, taps, or types a letter and presses Enter.

- **It is an extra door.** BBS.EXE in the Start menu, with "Old-style text menu" under its name, is the only way in. The
  front page stays as it is. A quiet line near its end waits for a test with newcomers. `TestPressesToAsk` and
  `TestPressesToShareAndToAKey` count the presses of the three ways, so a later change that makes one longer fails.
- **It keeps no copy of anything.** The BBS has no chat, no list and no shelf of its own. It asks nothing, keeps nothing,
  and takes no words to other people. What somebody types in its line stays in the page (`TestBBSKeys`).
- **One table writes the page and the text.** `bbsLines` in `web/bbs.go` has a key, a name, a sentence and an address for
  each line. `/bbs` draws it, and `/bbs.txt` writes it for a terminal, with the whole addresses of the gateway that
  answers. A test compares the two. On a gateway with a long name the address stands under the name, so a line fits 80
  columns.
- **The lines are plain links in a list,** in the page that the server sends. Without scripts all of them work, and what
  needs a script is out of sight. A screen reader hears each letter as a word behind the name.
- **The focus stays where it was as the page opens.** On a computer a letter lands in the line for typing and opens nothing
  before Enter, so a stray key does no harm. On a phone no keyboard comes up by itself.
- **The way out is always in sight:** Exit in the menu and on the window, on a phone at the foot of the screen. Closing the
  window leaves as Exit does, since an empty wall would puzzle people, and the window has no Minimize.
- **Every figure is the gateway's.** The count comes from `/api/stats`, through the frame, which reads it for the
  taskbar anyway (`CTFrame.counted`). The row "Lately" has the newest day on which a computer joined or got a badge, from
  `/api/boxes`, and names only computers that the front page shows (`/api/heroes`). Without an answer the page says so.
- **The green view is Vancouver, so it stands on that gateway alone.** `tools/art/bbs.py` draws it from the site's own night
  picture.
- **The word BBS stays while boards are missing,** and the FAQ answers "Where are the boards?" The page says so too to
  whoever types B.
- **Names of the site's own team are kept for it** (`internal/gateway/team_names.go`). `/sysop` says "We never ask for your
  key."

## Consequences

- The Start menu has sixteen lines. They share the height that the browser's bars and the taskbar leave, down to 31 px a
  line, so the menu is whole on a phone of 640 px and takes no more height at 1366 by 768 than fifteen lines did. ADR 0104
  adds a seventeenth, and a line then has 28 px at the least.
- Whoever adds a line to the menu changes one table, and the page, the text and their tests follow.
- An older release after a rollback has neither page nor text: `/bbs` then shows the page for a wrong address.
- A gateway whose name begins with another word than Vancouver shows the dark screen without a view.

## Options turned down

- **A terminal in the page.** It serves neither thumbs nor screen readers well.
- **A door over SSH.** It needs an open port and a second service to look after, and phones have no `ssh`.
- **The menu in `ct-agent`.** That program is for whoever shares a computer. A small program of its own may follow, from the
  same table.
- **Boards, private messages and a public lobby in this version.** Each needs people who look after it.
- **A list of recent visitors.** ADR 0070 rules out a history of who was here.
- **A button or a window on the front page.** It would stand beside the three ways that work.
