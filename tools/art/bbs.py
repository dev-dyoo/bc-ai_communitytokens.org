#!/usr/bin/env python3
"""Draws the view of Vancouver at the head of BBS.EXE (ADR 0105): the site's own night picture in the greens of an old screen.

    python3 tools/art/bbs.py [OUT_DIR]

It writes view.webp and view-phone.webp, lossless, to web/img/bbs or to OUT_DIR. The same code gives the same bytes on
each run (Pillow 11.2.1). The icon beside them, icon.svg, was written by hand.
"""
import sys
from pathlib import Path

from PIL import Image

IMG = Path(__file__).resolve().parents[2] / "web/img"
BAYER = [[0, 8, 2, 10], [12, 4, 14, 6], [3, 11, 1, 9], [15, 7, 13, 5]]
RAMP = [(2, 10, 4), (6, 38, 12), (10, 82, 22), (20, 150, 34), (57, 235, 40), (190, 255, 170)]


def light(pixel, depth):
    """How bright a dot is on the green screen, from 0 to 1. depth goes from 0 at the head to 1 at the foot."""
    r, g, b = pixel
    v = (0.42 * r + 0.42 * g + 0.16 * b) / 255
    if depth < 0.585:  # the mountains: their snow comes up
        return min(1, max(0, v - 0.17) * 2.1)
    warm = max(0, r - b) / 255  # the city: its windows come up, and the walls stay dark
    return min(1, max(0, v - 0.13) * 1.1 + warm * 0.95)


def view(city, box):
    im = city.crop(box)
    w, h = im.size
    out = Image.new("RGB", (w, h))
    top = len(RAMP) - 1
    for y in range(h):
        fade = min(1, max(0, y - h * 0.02) / (h * 0.2))
        for x in range(w):
            q = light(im.getpixel((x, y)), y / h) * (0.25 + 0.75 * fade) * top
            step = int(q)
            if q - step > (BAYER[y % 4][x % 4] + 0.5) / 16:
                step += 1
            out.putpixel((x, y), RAMP[min(top, step)])
    return out


def main(out):
    city = Image.open(IMG / "showcase/city-night.webp").convert("RGB")
    out.mkdir(parents=True, exist_ok=True)
    for name, box in (("view", (0, 98, 960, 338)), ("view-phone", (420, 112, 820, 322))):
        path = out / f"{name}.webp"
        view(city, box).save(path, lossless=True)
        print(name, path.stat().st_size)


if __name__ == "__main__":
    main(Path(sys.argv[1]) if len(sys.argv) > 1 else IMG / "bbs")
