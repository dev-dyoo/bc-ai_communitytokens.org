# 0077. The showcase is a shelf of games and apps

## Status

Proposed. It amends ADR 0066: each entry has a page of its own, Box Fighters
plays there, and the policy of those pages lets it. Amended by ADR 0079: the landing
page has this look and the shelf, and no longer has the Box Fighters card. Amended by
ADR 0082: every page is to have this look, so shadows and gradients and the pause of
motion are for all pages in its frame. Amended by ADR 0088: books and creative media
stand on the shelves too, under tabs of their own. Amended by ADR 0113: a film of ours
stands beside the games and apps.

## Context

Seven games and apps of ours run on community computers, each at an address of
its own. `/showcase` listed nine published pages and showed Box Fighters alone.
Sev asked for a front door to them that stands beside the best stores and keeps
the site's own look, and approved the mock-up on 27 December 2026. The design is
`docs/design/2026-12-27-showcase-of-games-and-apps-design.md`, with pictures of the
mock-up in `docs/design/showcase/`. This record covers its first part, our own entries.

Two rules stood in the way. The site's style sheet has neither shadows nor
gradients, and `TestNoShadowsOrMotionUnasked` holds it to that. ADR 0066 lets the
home page and `/showcase` alone show a frame with our game.

## Decision

- **Entries are data in the repository.** `web/entries.json` holds each game or app:
  its words, who made it, its address, its pictures, and the kinds of computers with
  the day they were read. Bear, Bunny & Lizard shows the computers that the game asks
  first. One of them was away that day, so that page gives no day. The list is compiled into the gateway, so every gateway and
  every test has the same shelf. The order in the file is the order on the shelf,
  and entries on community computers come first.
- **The gateway writes the pages.** `/showcase` and `/showcase/{name}` are filled with
  `html/template`, so the boxes, their titles and Play are there without a script, and
  what an entry says is shown as it was typed. Each entry's page has a title, a line
  and a picture for sites that show shared links. Those addresses start with the
  gateway's own, so another city's gateway names itself. An unknown name answers 404.
- **Play opens the game's own address in a new tab,** with `noopener noreferrer`. The
  gateway opens none of these addresses.
- **Box Fighters plays in the page too, on `/showcase/box-fighters`.** The policy of
  every page under `/showcase/` adds the same `frame-src` as `/showcase`. The list of
  addresses is still the one constant in the gateway's code. The game loads when
  the visitor presses Play here, and closing or rolling up its window ends it. The
  home page keeps its card.
- **Shadows and gradients are for the showcase.** Its pages load `showcase.css`,
  `entry.css` and, for the form of ADR 0078, `showcase-add.css` in place of
  `style.css`. These three may draw shadows and gradients, and `style.css` still may
  not. `TestShowcaseSheets` holds the three to the other rules:
  motion only under `prefers-reduced-motion: no-preference`, and files from this site
  alone.
- **`/entries.css` is written from the entries.** It holds each entry's colours and
  scenes and the pictures of the opening, because the site's policy refuses inline
  styles.
- **What is shown is true.** The house in the opening replays what the city's own panel
  said of four characters on 27 December 2026 and gives that date. For three of them it
  named the computer that thought just then, and for Hinge Henry the last one, so his
  line says "last thought". The count of computers
  awake is `boxes_online` from `/api/stats`, and it is absent until the gateway has
  answered. Pages of games name kinds of computers. The names of volunteers' boxes
  stay off them, and the stories keep the credits they had.
- **The makers are named.** Vancouver Pixels, Solnechnogorsk Pixels and Bear, Bunny &
  Lizard are by Sev Geraskin and April Ai. Box Fighters, Project Picket, Battlehorn and
  Wisdom Orb are by Sev Geraskin.
- **The page keeps one thing in the browser:** that the visitor paused the motion
  (`ct.showcase.paused.v1`). The Security and Privacy page tells of it.
- **A font of its own.** Pixelify CT is Pixelify Sans with some letters drawn again so
  that B and G read well, and a 2 at first sight. The SIL Open Font License asks that a changed font take
  another name, and its licence stands beside it.
- **The open data gets its credits.** The pictures of the two cities are drawn from
  OpenStreetMap, the City of Vancouver's open data and Terrain Tiles on AWS, and the
  games take their weather from Open-Meteo. The foot of every page of the showcase
  gives the credits that the cities' own pages give, and `LICENSE-ARTWORK` lists them.
- **Add yours arrived with the form** (ADR 0078). This record's first part had the
  page without it, since the pages promise only what is built. A hub that runs
  without `--showcase-entries` still shows none of it.

## Consequences

- A new entry, a new picture or a corrected word takes a pull request and a deploy.
- The kinds of computers grow old. A page says on which day they were read, or that the
  game asks them first.
- Two looks have to be kept: the site's sheet, and the showcase's three.
- The strip of totals that `/showcase` had, its Refresh button and its reload every 15
  seconds are gone. The stories are read once, when the page opens, and an opened
  story gives its own count.
- The browser tests load every page of the showcase at nine widths from 320 to 1920 px.
  They check the width of the page, the size of its words and buttons, Play on the
  first screen, the contrast of the words with the pixels behind them, and the bytes
  before anybody scrolls: under 1.5 MB on a laptop and under 700 KB on a phone. They
  run in Chrome alone.
- On a phone the shelves weigh about 650 KB, so a further picture or font for the
  first screen has about 50 KB to spare.
- The other games open on servers of their own. When one is down, its box still
  stands on the shelf, and Play leads to the browser's own error.

## Options turned down

- **A new `/games` page beside the old gallery.** A visitor would have to know which of
  the two to open.
- **Entries in the database from the start.** Ours change with their art, which lives in
  the repository. The table comes with the queue for other makers.
- **Boxes drawn by a script.** A visitor without scripts, and a site that shows a
  shared link, would see an empty page.
- **Every game in a frame.** Each one needs a change of its own first, to let our pages
  frame it and to rest while its window is closed.
- **Shadows across the whole site.** The other pages keep the flat windows they have.
