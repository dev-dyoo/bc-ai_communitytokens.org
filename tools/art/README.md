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

An icon drawn by hand has a `hand` credit in `prompts.json` that names the design it follows, and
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
against each of white, grey, cobalt, navy, night and black, and against the badge faces purple
and teal.
A master that does not read is redrawn by hand on the source's lines, as 24 rows of 24 letters
under `redraw` in `prompts.json`. The letters name the palette: `K` black, `W` white, `G` grey,
`L` light, `D` dim, `S` shade, `R` dark, `M` muted, `C` cobalt, `N` navy, `T` night, `E` green,
`H` green-light, `F` green-dark, `O` online, `X` error, `P` purple, `J` teal, `Y` gold, `V` silver,
`B` bronze, and `.` is clear. The contact sheet shows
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
