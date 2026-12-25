# 0066. The showcase and the home page may show our own live app in a frame

## Status

Proposed

## Context

Sev asked to play Box Fighters (#432), a game in which two boxes fight and each
box's model picks the moves, on the showcase and the home page. Both pages show
published builds, which members and models write, in a sandbox without scripts
(ADR 0064). A live game needs scripts, its own server and sound. The site's
Content-Security-Policy had no `frame-src`, so `default-src 'self'` refused
every frame from another address.

## Decision

- The policy of `/` and `/showcase` adds
  `frame-src 'self' https://fighters.app.communitytokens.org`. Every other page
  keeps the policy it had. The address is a constant in the gateway's code: a
  second app takes a pull request.
- Both pages carry the same card: a picture, a link that opens the game in its
  own page, and a Play here button. The frame is made when the visitor presses
  the button, so a visit to the page loads none of the game and costs the boxes
  no call.
- The frame has `sandbox="allow-scripts allow-same-origin"` and
  `allow="autoplay"`. The game keeps its own origin because its server answers
  that origin alone. The game's origin differs from the site's, so
  `allow-same-origin` gives it no reach into the site. Popups, forms, downloads
  and moving the top page stay off.
- The game lets the pages of `communitytokens.org` and its subdomains frame it,
  by `frame-ancestors`, and no other site.
- Published builds keep the rules of ADR 0064: no scripts, and media inside the
  page alone.
- `TestLiveAppFrame` pins both policies. `TestPlayLive` presses the button in
  Chrome with the game's address answered by the test, and checks that a frame
  to another address stays empty.

## Consequences

- A visitor who presses Play here reaches a second server of ours, on
  CloudFront and Lambda. The Security and Privacy page says so.
- The game runs outside this repository, at `past5/box-fighters`. When it is
  down, the frame shows the browser's own error, and the rest of the page works.
- The city gateways serve the same pages, so they show the card too.
- A gateway on another domain, a local run included, shows the card, and the
  game refuses its frame there. The link still opens the game.
- The game's own code stops its music and starts no further fight while its
  frame is out of sight, because closing a window on our pages only hides it.
- The tests run in Chrome alone.

## Options turned down

- **The game as a published build.** It would need `allow-scripts` and
  connections for every build, and strangers write those.
- **The game's files in the gateway.** Its server needs a key and daily limits,
  and the gateway would call its own boxes in a loop.
- **A frame that loads with the page.** Each visit would fetch the game, and a
  sound could start without a click.
