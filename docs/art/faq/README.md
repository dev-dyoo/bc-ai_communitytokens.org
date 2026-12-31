# The pictures of the questions

These scripts draw what `/faq` shows (ADR 0095): a picture for each question, one for the bell, and the backs of the
five stands. They need Python 3 with Pillow and no network. With Pillow 11.2.1 they write the same bytes on each run.
From the top of the repository:

```sh
python3 docs/art/faq/draw.py web/img/faq               # the 30 pictures
python3 docs/art/faq/stands.py web/img/faq             # the five backs
python3 docs/art/faq/draw.py web/img/faq sheet.png     # and one sheet with all of them, to look at
go test ./web/ -run FAQ
```

| File | What it has |
|---|---|
| `kit.py` | A canvas of 160 by 90 dots, the colours of the site, light in ordered dots, letters of 5 by 7 dots, and the cast of the city from `web/img/` |
| `scenes.py` | A function for each picture, under `@scene(name, frames)`. The name is the id of the question |
| `draw.py` | Writes each picture as a strip of its 4 or 8 frames, side by side, as lossless WebP |
| `stands.py` | The backs of the stands, 128 by 90 dots |

Rules for a picture:

- The first frame tells the idea by itself. Somebody who takes no motion sees that one alone.
- What matters stands between dots 14 and 146, since a card may cut the rest.
- `faq.css` steps through 4 or 8 frames (`of-4`, `of-8`), so a picture has as many.
- Its description in `web/faq.html` says what it shows, and changes with it.

The seven small icons (`*.svg`) were written by hand. `tools/art/page_previews.py faq` draws the picture that a shared
link shows, from these files.
