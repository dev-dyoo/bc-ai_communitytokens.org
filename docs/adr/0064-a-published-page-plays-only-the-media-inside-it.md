# 0064. A published page plays only the media inside it, up to 25 MiB

## Status

Proposed

## Context

A page published to `/showcase` is HTML that a member or a model wrote. The
gateway serves it with a Content-Security-Policy that puts it in a full
sandbox: no scripts, no connections, an origin of its own. `img-src data:`
lets it show pictures embedded in the page. Video and sound fell under
`default-src 'none'`, so a narrated story showed a player that could not play
(#422).

## Decision

- The preview and download policy adds `media-src data:`. Each other rule
  stays as it was.
- Media from an address stays blocked, those on the gateway's own domain
  included. A page that plays a file from elsewhere would tell that server who
  is looking.
- A page may hold 25 MiB, media included, up from 4 MiB. The old limit came
  with the first showcase, before pages could play media, and no record gave a
  reason for it. A limit stays because the gateway reads a whole page into
  memory for each viewer, on a server with 2 GiB of memory and a 20 GB disk.
  It serves the page without making a second copy.
- `TestShowcasePolicyAllowsOnlyEmbeddedMedia` pins every rule of the policy.
  `TestShowcaseMedia` opens a page that the gateway serves in Chrome: embedded
  sound plays when the visitor presses play, and outside media, scripts and
  autoplay stay off.

## Consequences

- A story can carry its narration. The first one, two minutes of still pictures
  with slow camera moves, is a page of just under 4 MiB, so 25 MiB holds about
  12 minutes of the same kind.
- The showcase gallery and the home page load previews by themselves, and the
  answers carry `Cache-Control: no-store`. A visitor fetches a large page
  again on each visit.
- The nightly backup grows with the pages. All of them together hold at most
  500 MiB, twenty pages at the limit, and those of one publisher 200 MiB, until
  the steward sets other totals (ADR 0110).
- The browser's video and sound decoders now read data that a publisher made.
  Publishing takes a box owner key or a vouched key, which limits who can.
- Media waits for the visitor: a sandbox without `allow-scripts` blocks autoplay,
  so a visitor who scrolls past a preview hears no sound.
- The tests run in Chrome alone. Safari and Firefox are unverified.

## Options turned down

- **Media files stored beside the page.** That needs storage, limits and a
  route of its own, for pages that fit in 25 MiB today.
- **`blob:` as a source.** A page makes a blob with a script, and scripts are
  off.
- **`allow-scripts` for a custom player.** The browser's own controls play the
  media with no code.
