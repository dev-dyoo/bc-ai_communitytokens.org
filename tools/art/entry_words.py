#!/usr/bin/env python3
"""Letters the pictures that a shared link to one of our games and apps shows.

    python3 tools/art/entry_words.py

It reads web/entries.json and writes two things anew on web/img/showcase/<name>-wide.png: the lime strip on the
front of the box, and the short line beside it. Both say what the visitor can do, in the entry's own words. The
box, the name and the shelf stay as they are: the wall behind the line comes from the scene that the gateway
draws makers' boxes on (internal/preview/art/shelf-lit.png). Run it after a change of a verb or a brief there.

Each file keeps its own colours and comes out the same on each run (Pillow 11.2.1, numpy 2.2.5).
"""
import json
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFont

ROOT = Path(__file__).resolve().parents[2]
SHOP = ROOT / "web/img/showcase"
FONT = str(ROOT / "web/fonts/VT323-Regular.ttf")
WHITE, SHADE, INK = (255, 255, 255), (5, 6, 42), (5, 5, 26)

# The top of the line's capitals, which follows from the height of the name over it.
TOP = {"battlehorn": 338, "bear-bunny-lizard": 400, "box-fighters": 388, "first-light": 398, "project-picket": 394, "solnechnogorsk-pixels": 356,
       "vancouver-pixels": 344, "wisdom-orb": 398}
LEFT, RIGHT = 588, 1176  # where the line begins, and how far it may go
SIZE, STEP = 40, 45  # its letters, and from one row to the next
FOOT = 458  # the wall ends below it
STRIP = (176, 484, 444, 504)  # the words on the strip, with room at both ends
PLAIN = 482  # a row of the strip above them


def strip_of(entry):
    """What Entry.StripWords in web/entries.go says."""
    if entry["kind"] == "app":
        return "Thinks on community computers"
    if entry["kind"] == "film":
        return "Made with community computers"
    return "Watch community computers play" if entry["verb"] == "Watch" else "Play with community computers"


def rows(text, font):
    """The line in one row, or in the two that are nearest to each other in length."""
    if font.getlength(text) <= RIGHT - LEFT:
        return [text]
    words = text.split()
    ways = [(" ".join(words[:i]), " ".join(words[i:])) for i in range(1, len(words))]
    return list(min(ways, key=lambda w: max(font.getlength(w[0]), font.getlength(w[1]))))


def letter(entry):
    path = SHOP / f"{entry['name']}-wide.png"
    was = Image.open(path)
    a = np.array(was.convert("RGB"))
    wall = np.array(Image.open(ROOT / "internal/preview/art/shelf-lit.png").convert("RGB"))
    top = TOP[entry["name"]]
    a[top - 4:FOOT, LEFT - 6:1196] = wall[top - 4:FOOT, LEFT - 6:1196]
    x0, y0, x1, y1 = STRIP
    a[y0:y1, x0:x1] = a[PLAIN, x0:x1]

    im = Image.fromarray(a)
    d = ImageDraw.Draw(im)
    font = ImageFont.truetype(FONT, SIZE)
    above = font.getbbox("A")[1]
    lines = rows(entry["brief"], font)
    if top + (len(lines) - 1) * STEP + SIZE * 0.8 > FOOT:
        raise SystemExit(f"{entry['name']}: the line {entry['brief']!r} is too long for the wall")
    for i, row in enumerate(lines):
        for by, colour in ((3, SHADE), (0, WHITE)):
            d.text((LEFT + by, top - above + i * STEP + by), row, font=font, fill=colour)
    small = ImageFont.truetype(FONT, 19)
    d.text((310, 498), strip_of(entry), font=small, fill=INK, anchor="ms")

    # Every pixel outside the words keeps its number in the file's list of colours, and the others take the nearest.
    colours = np.array(was.getpalette(), int).reshape(-1, 3)
    numbers = np.array(was)
    new = np.array(im)
    for box in ((LEFT - 6, top - 4, 1196, FOOT), STRIP):
        x0, y0, x1, y1 = box
        part = new[y0:y1, x0:x1].astype(int)
        numbers[y0:y1, x0:x1] = ((part[:, :, None] - colours) ** 2).sum(3).argmin(2)
    out = Image.fromarray(numbers, "P")
    out.putpalette(was.getpalette())
    out.save(path, optimize=True)
    print(entry["name"], path.stat().st_size)


for e in json.loads((ROOT / "web/entries.json").read_text()):
    letter(e)
