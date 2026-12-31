# 0079. The landing page is the network at night

## Status

Proposed. It amends ADR 0071: the page around the map is new, and the map's
computers have faces. It amends ADR 0075 (the place of the Recent Activity window
and its number of lines), ADR 0066 (the page shows no game in a frame) and ADR 0077
(the page has the showcase's look and its shelf). Amended by ADR 0082: the head of the
document, the street, the menu and the taskbar come from the frame of all pages, and a
window that fills the screen leaves the taskbar in sight. Amended by ADR 0089: the menu has
"Support Public AI" and "Message the Sysop", and folds up to 1200 px, and the steps for
joining lead to the sysop too.

## Context

The landing page was 7,200 px tall. A first visitor met a live map, a long
explanation, two long forms and a list of builds, and the line that says what the
site is ran past in a ticker. The showcase next door (ADR 0077) looked better than
the front door. Sev asked for "another world-class polish on the landing page" with
the new boxes in place of the old section, and chose this look and its wording from
three mock-ups on 28 December 2026. The design is
`docs/design/2026-12-28-landing-page-at-night-design.md`, with pictures in
`docs/design/landing/`.

## Decision

- **The showcase's look.** The page loads `showcase.css`, `entries.css` and a sheet of
  its own, `home.css`, in place of `style.css`. Like the showcase's sheets it may draw
  shadows and gradients, and `TestShowcaseSheets` holds it to the other rules. The
  taskbar and the Start menu are the showcase's. The parts in the taskbar are those of
  this page, and the two for the forms open them.
- **One taskbar.** A closed window comes back from the page's own taskbar: the map and
  How it works from their buttons there, and Recent Activity from a small button that is
  there while it is closed. A phone lacks the room for that one, so there it comes back
  with Network. A rolled-up window still stands on the page and gets no button.
- **Large letters on a large screen.** From 1920 px on the page counts 20 px to the rem,
  as the old page did, and its boxes, its hall and its width grow with it.
- **What it is, first.** The first screen has the headline "AI that runs on computers
  people share", the live map, its three figures and Try Public AI, which needs no
  sign-up. On a laptop the other three ways in and Recent Activity stand there too. On
  a phone the taskbar has Share and Key, and Join the Community is further down.
- **The games stand under the map.** The gateway writes the page for each request with
  `html/template`, as it writes `/showcase`: our entries in the order of `entries.json`,
  the four newest live entries of makers, then the empty box where a form takes one. A
  row holds four, so with one, two or three boxes of makers the last of ours make room
  for them and eight boxes stand there, and with four there are twelve. When the store
  cannot be read, all of ours stay. The featured stories and the player of Box
  Fighters left the page, since the showcase has both.
- **The page holds no frame.** `/` has the site's own policy, without the `frame-src` of ADR 0066.
- **Recent Activity has five lines, three on a phone or a low screen, and two on a small
  laptop,** which is 1000 to 1359 px wide and at most 800 px high. The rest is on the
  dashboard.
- **The computers have faces.** `createNetworkMap({ alone: true })` draws a smile for a
  box that is online, an open mouth while the API says that a call is under way or has
  told of one it answered, and closed eyes for one that is offline. The key, the lines
  and the summary for screen readers also give the status. The dashboard's map got
  the same faces with ADR 0084.
- **Each form shows one step at a time.** The two forms stand behind doors, one of them
  open at most. Sharing a computer has four steps, and getting a key has two. The
  answer to a field opens the step that holds it. What was typed stays when somebody
  goes back, closes the door or opens the other one. A command that waits goes on
  waiting behind a closed door, and what happens to it shows on that door and lights up
  its button in the taskbar. The open door stands first in the document, so the Tab key
  goes down the page. `/#share-your-computer` and `/#get-an-api-key` open
  their door, also from an invite link. The list of gateways (ADR 0063) stands in the
  second step, "Where will it join?". Every field kept its id and its rules, and the
  protocol of the enrolment is unchanged.
- **An owner's link fills in the invite.** `/?ref=<box>#invite=<code>` (ADR 0086) opens
  the share door at its first step with the code in the masked field.
  `web/invite-link.js` runs before every other script and puts `#share-your-computer` in
  the address in place of the code. The second step then says who sent the invite and has
  a button to see or change it. The list of gateways stays out of it, since an invite
  works on one gateway alone. The page stores no code, so after a reload it says to open
  the link again. The field empties once the box is live. On a phone the first step asks
  to open the link on the computer to share, since the last step is a command for it.
- **The mail address stands as text** wherever the page offers to write for a code, since a
  mail link opens nothing on a computer without a mail program.
- **The share door names the last day for founding members** while that day lasts. The
  gateway writes the line by its clock and Genesis Member's rule, so it goes by itself. ADR 0098 has the badge that the door offers
  after it.
- **One lime wire** runs from the gateway on the map through the sign, the shelf and the
  steps to the community hall. `home.js` draws the part above the sign, because its way
  depends on where the map puts the gateway. The rest is in `home.css`. On this page the
  map keeps the column under the gateway free for it, so no name and no computer stands
  in its way. The computers on a phone are smaller for that: 30 px across at 390, where
  36 had fitted.
- **A box's name in the address leads to the box.** `ct-agent` prints the site's address
  with `#<box>`. The page keeps the fragments of its own parts, which `app.js` lists, and
  sends every other name to the dashboard, whatever ids the page has.
- **The menu folds below 1160 px,** where its eleven words lack the room for one row.
- **Our own files go out packed.** `web.Handler` sends the site's style sheets, scripts
  and fonts with gzip to a browser that takes it, on every page. Each is packed once,
  when it is first asked for, and has a weak ETag. Pictures go out as they are, and so
  did the vendored engine until ADR 0109.
- **A limit on the weight.** The first screen may weigh 900 KB on a laptop and 700 KB on
  a phone. `TestHomeWeight` measures both.
- **Two pictures moved.** The banner and the picture of the relay were on this page and
  in the README. They moved to `docs/img/`, for the README alone. On 29 December
  2026 the README got pictures of its own (`docs/art/readme/`), and both left.

## Consequences

- On 28 December 2026 the first screen weighed 587 KB at 1440x900 and 494 KB at 390x844,
  and without gzip the page would have been over both limits. `TestHomeWeight` counts the
  page itself as it is, 56 KB, and the gateway packs that too, so a visitor fetches less.
- `/api/boxes`, the page's main cost while it stays open, went out as it is until ADR 0109
  (#288).
- Two pages share the shelf's templates and `showcase.css`, so a change to a box shows on
  both.
- A visitor on a phone scrolls to find Join the Community, which ADR 0071 had on the
  first screen.
- The two forms, the map and the slide buttons of the shelf need the script. The words,
  the boxes and the links work without it, and each form says what it needs.
- The dashboard, the messenger and the other pages keep the grey windows on blue, so the
  site has two looks until they follow.
- The steps stay out of the browser's history: Back leaves the page, as it does anywhere.
- A reload forgets the steps and what was typed, as it did before.

## Options turned down

- **The community desktop:** the blue page, tidied. It is the least change, and the step
  from it into the showcase is abrupt.
- **The street:** a building front with doors. It has the most charm, and the map loses
  its room.
- **Each step in the browser's history.** Its Back button would then walk through the form
  where on any other page it leaves.
