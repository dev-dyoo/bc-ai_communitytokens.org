# Icon art

The icon library in `web/img/icons/` is made here. Each icon has a large source for display at
64 to 256 px and a 24×24 pixel master for the 88×31 badges. `web/img/icons/icons.json` lists
them: id, group, alt text, source, master, and the SHA-256 of the prompt that drew the source.
`TestIconManifest` in `web/icons_test.go` checks the manifest against the files, the palette and
`prompts.json`.

## Files

| File | What it does |
|---|---|
| `prompts.json` | The model, size and quality; the shared style; per icon its id, group, alt text, subject, and the hand redraw of its master |
| `gen_icons.py` | Draws each icon that has a subject with the model, on white and textless |
| `cut.py` | Cuts the white background with the border flood fill, then writes the large source as a 256 px palette PNG and a lossless WebP |
| `master.py` | Writes each 24×24 master and `icons.json`; `--sheet` writes a contact sheet for review |

The prompt sent for an icon is its subject, a space, then the shared style. Its SHA-256 is the
`prompt_sha256` in `icons.json`. The Economy of Wisdom logo is cut from the supplied Member banner
by `eow_logo.py`, which no prompt drew, so its `prompt_sha256` is `supplied` and its entry in
`prompts.json` names the script (`"supplied"`). `master.py` lists it as it stands.

An icon drawn by hand has a `hand` credit in `prompts.json` that names the design or the wish it follows, and
its `redraw` is the art. No model draws it. `master.py` writes its master, and its source as that
master at 8 times the size, PNG and lossless WebP. Its `prompt_sha256` is `hand-drawn`.

## Make the icons

The pipeline needs Python 3 with Pillow and numpy (built with Pillow 11.2.1 and numpy 2.2.5).
Raw drawings stay outside the repo, in a directory you name.

```sh
python3 tools/art/gen_icons.py RAW_DIR            # draws every icon whose RAW_DIR/<id>.png is missing
python3 tools/art/cut.py RAW_DIR                  # writes web/img/icons/<id>.png and <id>.webp
python3 tools/art/master.py --sheet SHEET.png     # writes the masters, icons.json and a contact sheet
go test ./web/ -run 'TestIconManifest|TestAssetsEmbedded|TestHandler'
```

`gen_icons.py RAW_DIR ID...` draws only the icons named; delete `RAW_DIR/<id>.png` to draw one
again. `gen_icons.py` reads the OpenAI key from the Economy of Wisdom repo's `.env` inside its
own process. The key is never printed, written to a file or passed on a command line, and error
bodies are scrubbed of anything shaped like a key before they are shown.

`cut.py` and `master.py` give the same bytes on each run with the same raw drawings.

## Masters

A new icon's master is sampled from its large source. Every pixel maps to the nearest colour of
`web/style.css` `:root` in CIELAB. A grid of 24 cells lies across the longer side of the art, and
each cell takes the colour covering most of it, with black weighted up so outlines survive. The
drawn art has its own pixel grid of about 90 to 100 cells across, so each master pixel stands for
three or four of the art's.

A reviewer looks at every master at 1×, 4× and 8× on white, grey, cobalt and night, beside the
source. Each master shows on light and dark grounds as drawn: its own fill inside a black outline.
`TestIconManifest` in `web/icons_test.go` requires a tenth of its opaque pixels at 3:1 or more
against each of white, grey, cobalt, navy, night and black, and against the badge faces purple,
teal and midnight.
A master that does not read is redrawn by hand on the source's lines, as 24 rows of 24 letters
under `redraw` in `prompts.json`. The letters name the palette: `K` black, `W` white, `G` grey,
`L` light, `D` dim, `S` shade, `R` dark, `M` muted, `C` cobalt, `N` navy, `T` night, `E` green,
`H` green-light, `F` green-dark, `O` online, `X` error, `P` purple, `J` teal, `Y` gold, `V` silver,
`B` bronze, `Q` rose, and `.` is clear. The contact sheet shows
the sampled master beside each redraw.

## Review of 11 December 2026

The six sources were drawn on 11 December 2026 with gpt-image-2 at 1024×1024, quality high.
SHA-256 of the raw drawings:

```
96876935abb7f9cf27fcfde71f6d3d1a422eb9159dc4decae3a7c7da86101eae  globe.png
0ca2d5a783631ec7c01960d2736d30b765bf44b39d48a06344ecbc579ade5437  gpu-card.png
3bdf9b27c75a29ac93a9d530f95dab0e1702e84b8fee98c09f26e0295761fd73  gpu-chip.png
2674405a2f771d265688673be17061e992deee5ff7d9d5295c61fc7286dcb2e6  laurel.png
ca83c3b8d35ac9d0b98cfc1acd732afc9326383f08e26e1e45b689ab8a7e5ff6  server-stack.png
fda6ef486056f93cd2d2a834a2e93fc1b58b2323b7839a0cd626f281e4a79f2d  tools.png
```

The laurel's drawing trapped small pockets of white background between its leaves, which the
flood fill keeps as interior white. The laurel has no white in its design, so it carries
`white_is_background` and `cut.py` clears all of its white.

Every sampled master was looked at and all seven were redrawn:

| Icon | Sampled master | Redraw |
|---|---|---|
| gpu-chip | Seven pins a side fall between grid cells and break into a ragged black and grey fringe | Five pins a side, two pixels wide, grey with a shade edge; navy package, cobalt die, green core |
| laurel | Reads at 4× and 8×, a speckled green ring at 1× | Two branches drawn as mirror images: dark green stem, green leaves, black outline, open at the top |
| gpu-card | Reads; fans are noise and the top edge has no outline | Bracket, grey shroud with two eight-pixel fans and cobalt hubs, green board, grey pins |
| server-stack | Reads; one unit of three keeps its green lights | Three matching units, each with three green lights and two navy vent lines |
| globe | The white lines vanish and leave a plain blue ball | Cobalt disc, black outline, white equator, two parallels and three meridians, navy shade at the lower right |
| tools | The wrench's jaw breaks apart and the cobalt handle has no outline | Grey wrench with an open jaw; screwdriver with a grey blade and a cobalt handle, both outlined in black |
| eow-logo | The figure is unreadable at every ink threshold tried | The large source is cut from the supplied Founder shield by `eow_logo.py`: the round logo on its dark ground, square, at 192 and 96 px. The master is drawn by hand: a white ring, the globe at its upper right, a figure reaching up to it, a black outline |

The logo's first redraw was black alone: 2.35:1 on cobalt, 1.31:1 on navy and 1.02:1 on night
(`#000020`), where it vanished. The white mark measures 8.95:1 on
cobalt and 20.57:1 on night, and its outline carries it on white (21:1) and grey (11.54:1). The
ring meets the left edge of the 24-pixel square, so the outline stops there.

## Icons after April's sheets, 23 December 2026

April designed the badge sheets these icons follow (#148). Sev approved the redraws; April has yet to review them. Each was redrawn by hand at 24×24 in the
site's palette and looked at at 1× and 5× on white, grey, purple, teal and night.

| Icon | April's design | Changes for 24 pixels |
|---|---|---|
| robot | AI Worker | Fewer shades; the green eyes and smile stay |
| picture | Image Generator | One mountain range, one spark |
| film-frame | Video Generator | Five holes a side, a purple play mark |
| sound-wave | Voice Generator | Seven bars, white with green tips; the palette has no cyan or pink |
| transcript | Transcribe Bot | The bars stand on a page above lines of writing, so it reads apart from sound-wave |
| lightning-bolt | CUDA Runner | April's yellow bolt in gold; the maker's mark in the sheet's list stays out |
| gpu-trio | Multi-GPU Operator | One fan and two vents a card, since two fans read as eyes |
| memory-module | Memory Contributor | 17 rows tall, so "Contributor" fits under it |
| seedling | Seed Recruiter | As drawn |
| linked-computers | Network Weaver | Screens without stands |
| people-star | Growth Ambassador | 17 rows tall; white in place of cyan; the star is the middle person's head |

Three more followed the same day for the performance badges (#392). They take their ideas from the
sheets as #392 lists them, and were drawn from that list with the sheets out of sight. Each was
looked at at 1×, 4× and 8× on white, grey, cobalt and night, and on its finished badge. April's
review of the three is still to come.

| Icon | April's design | As drawn |
|---|---|---|
| speed-gauge | Performance Tuner, the speed gauge | A half dial in red, gold and green, its needle in the green |
| shield-check | Safety Guardian, the shield | A green shield with a white rim; the white check mark says the calls were answered |
| heartbeat-monitor | Uptime Hero, the heartbeat monitor | One beat on a dark screen, on a stand, so it reads apart from robot and linked-computers |

`first-light` followed on 29 December 2026, after a wish of Sev's: an arched window that looks out on the
first light of morning. The sun rises between the Lions, the two peaks north of Vancouver, and its light lies
on the inlet and on the window's sill. Three windows were drawn and laid beside Genesis Member and four other
badges, at 88×31 and at 24 pixels: this one, a flat arch with its curtains drawn aside, and a narrow arch
between two open shutters. This one has the largest panes: at 24 pixels its white frame, its bars of one
pixel and its wide sill say window, and the sun, the rose and the night still show behind them. Its badge has a face of its own, `midnight`, and the glow is `rose`; both joined
`web/style.css` with it.

`owner-online`, `owner-away`, `owner-offline` and `owner-trouble` followed on 30 December 2026, after a wish of Sev's for a
tiny light in the taskbar (ADR 0104): one window in four states, each with a shape of its own. Somebody sits at the lime
one, the blind is half down before an empty room, the moon stands in the third, and the grey figure of the fourth has an
exclamation mark in front. Three pictures were drawn and laid beside each other in the tray: this window, a person, and a
lamp.

The four modality stickers are drawn in `tools/cmd/badges/stickers.go`, each on the lines of one of
April's designs: Chat Buddy, Pixel Creator, Sound Crafter and Film Maker. They take the sheets'
eight-sided frame, dithered ground and bold label. The slant stays out: at seven pixels tall it
turns C and B into G. The clear corners let them sit on light and dark pages.

## Economy of Wisdom badge art

`eow_badges.py SOURCE.png` splits the supplied image of the EoW emblem, the EoW Member banner and
the EoW Founder shield into three artworks, cutting the black around each with the border flood
fill on near-black and keeping the black inside. It writes the full-size cuts to
`tools/art/src/`, which `tools/cmd/badges` reads (a badge's `art` in
`internal/badges/badges.json`), and the pictures the pages show to `web/img/badges/art/`
as PNG and lossless WebP at 1x and 2x: the emblem 120 px wide, the Member banner 264 px wide, the
Founder shield 180 px wide and 40 px tall (`eow-founder-40`). Run it with `python3 -I`; the
output is the same bytes each time.

`eow_founder.py` makes the 88x31 EoW Founder from the Member cut: the same logo, "EoW" and frame
shape, with the frame's light and blue rings recoloured to a gold ramp and the face to black, and
"Member" replaced by "Founder" in Pixelify Sans Bold, set at the height of Member's capitals,
drawn at 4x and scaled down. It writes `tools/art/src/eow-founder-banner.png`, which the composer
scales to each size with the filter it uses for Member. `eow_logo.py` cuts the library's eow-logo
from the Founder cut: the round logo on its dark ground, 192 px for the source and 96 px for the Marks
tile (the master is drawn by hand, in prompts.json). Each takes `--check`, which compares the file on disk with what the script would
write, byte for byte.

## Figures of the computers

`web/img/figures/` holds how a page draws a computer (ADR 0083). `CT.figure` in `web/common.js` picks the
files for a card. Three scripts draw them, with Pillow and numpy, and give the same bytes on each run:

```sh
python3 tools/art/figures.py OUT_DIR             # the three kinds, awake and asleep, and warden's knight
python3 tools/art/figures.py OUT_DIR --review    # and a GIF of each loop and one sheet to look at
python3 tools/art/heroes.py                      # the capes, the roof with the light, the stone
python3 tools/art/wall.py                        # the picture first-light on the wall of a room
go test ./web/ -run 'TestAssetsEmbedded|TestFiguresLicensed'
```

- `figures.py` writes PNG and lossless WebP. The site has its WebP files `computer-*` and
  `character-warden`; copy those to `web/img/figures/`. A strip is eight steps of 96 by 84 pixels side
  by side, with the feet on row 82, as the cast of the showcase has them.
- `heroes.py` reads the computers from `web/img/figures/`, so run it after them. In its cape a computer has
  steps of 144 by 84 pixels.
- The rooms, such as `room-pictures-1.webp` and `room-pictures-1-dark.webp`, are 138 by 108 pixels, and
  `laurel.webp` is 28 by 26. The painter of A Thousand Windows in Vancouver Pixels drew them (`furnish` and
  `Light` in its `room.js`), and it stays outside this repository. One line of it was changed for them: a
  single thing stands at the side of its room, at the right in the odd numbers and at the left in the even
  ones. `web/home-heroes.js` moves the computer away from it by the same rule.
- `wall.py` draws `first-light.webp`, a picture for the same place on the wall as `laurel.webp`, in the same
  frame and of the same size.
- To give a computer a character, draw its strip in `figures.py`, add the file, and name the box in
  `CHARACTERS` in `web/common.js`.

## The reception desk

`desk.py` draws the furniture of `/sysop` (ADR 0089): the wallpaper, the desk in three parts that tile, the
lamp, the rack for letters, the bell, the mug and the letters. It writes lossless WebP to
`web/img/showcase/desk-*.webp`, and the same bytes on each run. The page shows one pixel of them as two of the
screen's. `page_previews.py` uses the same files for the page's preview, so run it after a change:

```sh
python3 tools/art/desk.py
python3 tools/art/page_previews.py sysop
```

## The view of BBS.EXE

`bbs.py` draws the green view at the head of `/bbs` (ADR 0105) from `web/img/showcase/city-night.webp`, in two sizes, as
lossless WebP in `web/img/bbs/`, and the same bytes on each run. The preview of the page uses it, so run both after a
change:

```sh
python3 tools/art/bbs.py
python3 tools/art/page_previews.py bbs
```

## The cinema of the premieres

`premiere.py` draws the cinema that opens for a creation (ADR 0101): one leaf of the doors, the curtain, one scallop
of the cloth above the stage, the heads of the first rows, the confetti, the boots of a computer that walks, and the
sign that the parade carries for each of the nine kinds in `web/kinds.go`. It writes lossless WebP and four strips of
lamps as SVG to `web/img/showcase/premiere-*`, and the same bytes on each run. The figures, the rooms and the street
are the site's own. A new kind needs a sign of 48 by 40 pixels there, with a dark outline and something lime on it.

It also draws `internal/preview/art/premiere.png`, the scene behind the picture of a premiere's link. The places in
it, the board and the frame for the cover, stand in `internal/preview/premiere.go` too, so change both together, and
raise `Look` in `internal/preview/preview.go`.

```sh
python3 tools/art/premiere.py
go test ./internal/preview/ ./web/ -run 'Premiere|Assets'
```

## Previews of the pages

`page_previews.py` draws the picture that a shared link to a page shows in WhatsApp, on LinkedIn and
elsewhere (ADR 0080), and writes it to `web/img/preview/`. Give it names to draw only those:

```sh
python3 tools/art/page_previews.py               # draws all of them
python3 tools/art/page_previews.py badges donate # draws two
go test ./web/ -run Preview
```

A new page needs both of these, and `TestEveryPageHasAPreview` fails without them:

1. An entry in the table in `web/preview.go`: the page's path, a title and a line of its own that begin
   with what the visitor can do there, the picture, and what the picture shows. The gateway writes the
   tags into the page. A page that is a template of its own calls `web.PreviewTags(path, site)`, and a page that
   stands for one thing among many, such as one computer, gives `web.As` a preview of its own.
2. A scene in `page_previews.py`, a function under `@scene` named after the picture. It draws on 400 by
   210 pixels, which the script enlarges three times to 1200 by 630.

A scene follows these rules:

- What matters stands in the middle 210 by 210, since WhatsApp may cut a square from the centre.
- Its few words are two or three times the size of the font's own pixels, so they read when the picture
  is 300 pixels wide. Look at it at that size.
- It has a place of its own, built from the site's art, and holds no figure that changes.
- The file stays under 300 KB, above which WhatsApp shows no picture.

## The pictures of our own games and apps

`entry_words.py` letters `web/img/showcase/<name>-wide.png`, which a shared link to one of our entries
shows: the lime strip on the box, and the short line beside it. Run it after a change of a `verb` or a
`brief` in `web/entries.json`, and look at the pictures. The box and the name in them stay as they are.

```sh
python3 tools/art/entry_words.py
go test ./web/ -run 'Preview|Invite'
```

## Previews that the gateway draws

A Hero Profile and a maker's entry have a picture that the gateway draws while it runs
(`internal/preview`, ADR 0081). `previews.py` makes the scenes behind them from the site's art: the
roof with the smiling computer and the empty sign, and the shelf with and without the lime light. The
places in them, such as the face of the sign, stand in the Go code too, so change both together, and
raise `Look` in `internal/preview/preview.go`.

```sh
python3 tools/art/previews.py
go test ./internal/preview/
```
