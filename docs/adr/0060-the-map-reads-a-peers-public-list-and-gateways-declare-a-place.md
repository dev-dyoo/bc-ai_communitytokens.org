# 0060. The map reads a peer's public list, and gateways declare a place

## Status

Accepted. The maintainer approved the design on 23 December 2026. It amends ADR
0052: a page now reads a peer's public box list from the peer, and a heartbeat
may carry a place. Its rule that `ct-gateway serve` makes no outbound call stays.

## Context

The dashboard's Global Compute Network drew one gateway and its boxes. The
constellation (ADR 0052) lists other gateways with totals alone, in a window
below. People asked for one map: open on the gateway that serves the page, zoom
out to every gateway, zoom in on any of them and see its boxes (#386, #58).

Each gateway keeps its own SQLite file, so the hub holds no peer's boxes. A
heartbeat gives a city as free text and no position.

## Decision

- **The browser reads a peer's boxes from the peer.** While a peer is in view at
  the size where boxes are drawn, the page reads `GET <peer>/api/boxes` every 2
  seconds, and stops when the peer leaves the view, the window closes or the tab
  is hidden. After a failed read it waits 10 seconds. The hub's process still
  makes no outbound call.
- **`GET /api/boxes` answers any origin**, with `Access-Control-Allow-Origin: *`
  and no credentials. The list is public already. Every other apex route stays
  as it was.
- **The dashboard's `connect-src` names the opted-in peers**: enabled ones, the
  first 20 by id. Other pages keep their policy. A peer's address is a scheme, a
  host of letters, digits, hyphens and dots, and a port, checked at enrollment
  and again when the header is written. It is the address the hub's steward
  approved: a heartbeat that names another is refused, and `admin gateway-url`
  alone moves a peer (ADR 0063). A peer that joins or moves
  after the page opened is on the map within 15 seconds, and its boxes can be
  read after a reload.
- **A gateway declares its place in degrees.** `ct-gateway beacon enroll` takes
  `--lat` and `--lon`; the beacon's config keeps them and the signed heartbeat
  carries them as optional numbers. An older beacon leaves them out, and an
  older hub ignores them. The hub's own place is a setting,
  `admin gateway-place "PLACE" LAT LON`. Its text is also the place of the
  gateway's own entry on the enrollment form and in `ct-agent gateways`. A
  latitude outside -90 to 90, a longitude outside -180 to 180, or one without the
  other is refused, and a heartbeat that holds such a place is refused whole.
- **A place is never worked out from its text.** A gateway that declares none is
  drawn in a strip beside the map.
- **A peer is untrusted.** The page takes at most 1 MiB from it, waits at most 5
  seconds, follows no redirect and sends no key, cookie or referrer. It keeps
  valid box names, cuts texts to 64 characters, drops control characters, the
  ones that turn the direction of text and the ones a reader cannot see, keeps at
  most four accents in a row, and writes them through `textContent`. A name with
  no visible character gives way to the gateway's id. The joiners that Persian,
  the Indic scripts and emoji need stay between the characters they join.
  It draws at most 16 of a peer's boxes and gives them no Try it.
- **What the map shows.** The opening view is the serving gateway's cluster at
  full size. Below 0.6 of that size each gateway is a picture with its name, its
  declared place and its boxes online from the heartbeat. A still, dashed line
  joins each peer to the hub: it stands for the heartbeat, and calls do not
  travel on it. An offline peer is grey, and a peer whose list could not be read
  shows its last heartbeat's totals and says so.
- **One transform moves the map**, `{k, x, y}`, as d3-zoom and web maps have it,
  over Web Mercator. Moves follow the path of van Wijk and Nuij, and only under
  `prefers-reduced-motion: no-preference`. The land is a 120-column mask of
  cells kept in `web/network-map.js`.
- **The controls stand under the drawing**, so the opening view keeps the layout
  it had before the map. At 1700 pixels and wider they share the row of the keys
  and the window keeps its height; on a narrower screen they take a row of their
  own.
- **The page scrolls as before.** A plain wheel and one finger belong to the
  page. Ctrl or Command with the wheel, two fingers, a drag, a double-click, the
  keys, the buttons and the list move the map. Over the maximized window the
  plain wheel zooms.

## Consequences

- A visitor who zooms in on a peer sends that peer a request, so the peer's
  server sees the visitor's address, as it would on a visit to its dashboard.
- Each open map on a peer adds a request every 2 seconds to that peer, on the
  route its own dashboard polls.
- A peer on an older version has no open list. Its cluster shows the totals and
  says its boxes could not be read.
- The page reads a peer at its approved address alone. A steward who approves a
  wrong address points the page at it, and `admin disable-gateway` removes it.
- Two gateways in one city are drawn apart so that each has room for its boxes.
  On the world the shift is a few pixels, and a line joins a mark that moved to
  its place.
- The stats, the console, the cards and the activity still describe the serving
  gateway alone.

## Options turned down

- The hub reads its peers and serves their boxes: `ct-gateway serve` would call
  addresses that others declare, which ADR 0052 rules out.
- Heartbeats carry every box: the hub would keep and serve other gateways'
  boxes, up to a minute old, and heartbeats would grow with each gateway.
- A map service or a map library: a download from another site on each visit, and
  a wider policy, for a drawing that needs coarse land alone.
- Coordinates looked up from the declared city: a wrong guess would show as a
  fact.
