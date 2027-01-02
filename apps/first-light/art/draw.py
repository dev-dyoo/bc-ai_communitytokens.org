#!/usr/bin/env python3
"""Draws the box of First Light for the Showcase, and the pictures of its page, from the film itself.

    python3 apps/first-light/art/draw.py

plates.mjs beside this file takes pictures of the film at the size of pixel art, with a camera of our own. This script
puts the sky, the Earth, the station and the sun of the cover together from them, letters the name, and writes
web/img/showcase/first-light-*. Look at the pictures after a run, then run:

    go test ./web/ -run 'Entr|Showcase|Preview'

It needs Node, Google Chrome, Pillow and numpy. The same files come out on each run (Chrome 148, Pillow 11.2.1,
numpy 2.2.5).
"""
import json
import subprocess
import sys
import tempfile
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFont

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
SHOP = ROOT / "web/img/showcase"
NEAR, FINE = Image.Resampling.NEAREST, Image.Resampling.LANCZOS
BAYER = np.array([[0, 8, 2, 10], [12, 4, 14, 6], [3, 11, 1, 9], [15, 7, 13, 5]]) / 16 + 1 / 32
MAGENTA = np.array([255, 0, 255])


def rgb(c):
    return np.array([int(c[i:i + 2], 16) for i in (1, 3, 5)], float)


def plates(list_):
    """The pictures of plates.mjs by their names, as arrays."""
    with tempfile.TemporaryDirectory() as tmp:
        at = Path(tmp)
        (at / "list.json").write_text(json.dumps(list_))
        subprocess.run(["node", str(HERE / "plates.mjs"), str(at / "list.json"), tmp], check=True)
        return {p["name"]: np.array(Image.open(at / f"{p['name']}.png").convert("RGB")) for p in list_}


def dots(h, w):
    """The pattern that decides which of two colours a pixel takes."""
    return np.tile(BAYER, (h // 4 + 1, w // 4 + 1))[:h, :w]


def ramp(level, colours):
    """Level, from 0 to 1, as the colours in their order, with a pattern of dots between each two."""
    h, w = level.shape
    at = np.clip(level, 0, 1) * (len(colours) - 1)
    i = np.minimum(np.floor(at + dots(h, w)).astype(int), len(colours) - 1)
    return np.array([rgb(c) for c in colours])[i]


def grown(mask, reach=1, corners=False):
    """Mask and the pixels beside it."""
    for _ in range(reach):
        m = np.pad(mask, 1)
        out = m[1:-1, 1:-1] | m[:-2, 1:-1] | m[2:, 1:-1] | m[1:-1, :-2] | m[1:-1, 2:]
        if corners:
            out |= m[:-2, :-2] | m[:-2, 2:] | m[2:, :-2] | m[2:, 2:]
        mask = out
    return mask


def moved(mask, dx, dy):
    h, w = mask.shape
    out = np.zeros_like(mask)
    out[max(0, dy):h + min(0, dy), max(0, dx):w + min(0, dx)] = mask[max(0, -dy):h + min(0, -dy), max(0, -dx):w + min(0, -dx)]
    return out


# ---- The name ----

CAP, UP, BAR = 22, 7, 6  # the height of the letters, and the width of their upright and level strokes


def glyph(c):
    """One letter of the name, built from bars with cut corners."""
    w = {"F": 21, "I": 8, "R": 24, "S": 23, "T": 23, "L": 21, "G": 24, "H": 24}[c]
    im = Image.new("1", (w, CAP))
    d = ImageDraw.Draw(im)
    r, b, mid = w - 1, CAP - 1, 9

    def bar(x0, y0, x1, y1, fill=1):
        d.rectangle((x0, y0, x1, y1), fill=fill)

    def cut(x, y, sx, sy, n=3):
        for i in range(n):
            for j in range(n - i):
                if 0 <= x + sx * i < w and 0 <= y + sy * j < CAP:
                    im.putpixel((x + sx * i, y + sy * j), 0)
    if c in "FIRLH":
        bar(0, 0, UP - 1, b)
    if c == "F":
        bar(0, 0, r, BAR - 1)
        bar(0, mid, r - 4, mid + BAR - 2)
    if c == "I":
        bar(0, 0, w - 1, b)
    if c == "L":
        bar(0, b - BAR + 1, r, b)
    if c == "H":
        bar(r - UP + 1, 0, r, b)
        bar(0, 8, r, 8 + BAR - 1)
    if c == "T":
        bar(0, 0, r, BAR - 1)
        bar((w - UP) // 2, 0, (w - UP) // 2 + UP - 1, b)
    if c == "R":
        bar(0, 0, r - 1, BAR - 1)
        bar(r - UP, 0, r - 1, 13)
        bar(0, 9, r - 1, 13)
        d.polygon([(9, 12), (9 + UP, 12), (r, b), (r - UP - 1, b)], fill=1)
        cut(r - 1, 0, -1, 1)
        cut(r - 1, 13, -1, -1, 2)
    if c == "G":
        bar(0, 0, UP - 1, b)
        bar(0, 0, r, BAR - 1)
        bar(0, b - BAR + 1, r, b)
        bar(r - UP + 1, 11, r, b)
        bar(12, 11, r, 11 + 4)
        for x, y, sx, sy in ((0, 0, 1, 1), (r, 0, -1, 1), (0, b, 1, -1), (r, b, -1, -1)):
            cut(x, y, sx, sy)
    if c == "S":
        bar(0, 0, r, BAR - 1)
        bar(0, 0, UP - 1, 12)
        bar(0, 8, r, 13)
        bar(r - UP + 1, 8, r, b)
        bar(0, b - BAR + 1, r, b)
        for x, y, sx, sy in ((0, 0, 1, 1), (r, 0, -1, 1), (0, b, 1, -1), (r, b, -1, -1)):
            cut(x, y, sx, sy)
        cut(0, 13, 1, -1)
        cut(r, 8, -1, 1)
    return np.array(im)


def word(text, space=4):
    parts = []
    for c in text:
        parts += [glyph(c), np.zeros((CAP, space), bool)]
    return np.hstack(parts[:-1])


DAWN = ["#fffbe6", "#fff0a8", "#ffd84e", "#ffae2e", "#ff7a2c", "#f0463c"]
DEEP, UNDER, EDGE = rgb("#8a1f4a"), rgb("#4a1038"), rgb("#0b0620")


def name():
    """FIRST over LIGHT in the colours of a sunrise, as an RGBA picture on a clear ground."""
    rows = [word("FIRST"), word("LIGHT")]
    w, edge, drop, gap = max(r.shape[1] for r in rows), 2, 3, 6
    h = CAP * 2 + gap + edge * 2 + drop
    out = np.zeros((h, w + edge * 2, 4))
    whole = np.zeros((h, w + edge * 2), bool)
    tops = []
    for i, r in enumerate(rows):
        y, x = edge + i * (CAP + gap), edge + (w - r.shape[1]) // 2
        whole[y:y + CAP, x:x + r.shape[1]] = r
        tops.append(y)
    under = np.zeros_like(whole)
    for i in range(1, drop + 1):
        under |= moved(whole, 0, i)
    outline = grown(whole | under, 1, True)
    outline = grown(outline, 1)
    out[outline] = (*EDGE, 255)
    out[under] = (*DEEP, 255)
    out[under & ~moved(under, 0, -1)] = (*UNDER, 255)
    level = np.zeros_like(whole, float)
    for y in tops:
        level[y:y + CAP] = (np.arange(CAP) / (CAP - 1))[:, None]
    face = ramp(level ** 0.92, DAWN)
    lit = whole & ~moved(whole, 0, 1)  # the upper edges catch the light, the right and the lower ones lose it
    lit &= moved(lit, 1, 0) | moved(lit, -1, 0)
    face[lit] = rgb("#ffffff")
    left = whole & ~moved(whole, 1, 0) & ~lit
    face[left] = face[left] * 0.45 + rgb("#ffffff") * 0.55
    right = whole & ~moved(whole, -1, 0) & ~lit
    face[right] = face[right] * 0.8 + rgb("#c02a3c") * 0.2
    foot = whole & ~moved(whole, 0, -1)
    face[foot] = face[foot] * 0.62 + rgb("#a8203f") * 0.38
    out[whole] = np.dstack([face, np.full(whole.shape, 255.0)])[whole]
    return Image.fromarray(np.round(out).astype(np.uint8), "RGBA")


# ---- The cover ----

W, H = 160, 200
SKY = {"name": "sky", "w": W, "h": H, "t": 46.6, "shot": [0.0, 0.86, 4, 1.2], "over": 0.9, "turn": -0.07, "bare": True}
SHIP = {"name": "ship", "w": 220 * 4, "h": 160 * 4, "t": 52, "shot": [0, 1.0, 0, 0], "spin": [209, 31], "over": 8, "turn": 0.5, "clear": True}
NIGHT = ["#070718", "#0d0b2b", "#1a1146", "#341559", "#611c68", "#9c2c62", "#d84c4a", "#f98a35", "#ffc653", "#ffeaa0"]


def edge_of_earth(a):
    """For each column the row where the Earth begins: the brightest line of the sky's lower part."""
    bright = a.astype(float).sum(2)
    rows = np.arange(a.shape[0])[:, None]
    step = np.where(rows > a.shape[0] // 2, bright - np.roll(bright, -2, 0), -1e9)
    first = np.argmax(step, 0)
    x = np.arange(a.shape[1])
    good = np.abs(first - np.median(first)) < 20
    return np.round(np.polyval(np.polyfit(x[good], first[good], 2), x)).astype(int)


def over(a, b, part):
    return a + (b - a) * part


def small(shot, wide, colours=40):
    """The cubes of a large picture, brought to `wide` pixels across: a pixel is there where half of it is covered, and
    takes the middle of what covers it."""
    clear = (shot == MAGENTA).all(2)
    ys, xs = np.where(~clear)
    box = slice(ys.min(), ys.max() + 1), slice(xs.min(), xs.max() + 1)
    part, on = shot[box].astype(float), (~clear[box]).astype(float)
    size = wide, round(wide * on.shape[0] / on.shape[1])

    def fit(m):
        return np.array(Image.fromarray(m.astype(np.float32)).resize(size, Image.Resampling.BOX))
    there = fit(on)
    a = np.dstack([fit(part[..., i] * on) for i in range(3)]) / np.maximum(there, 1e-6)[..., None]
    on = there > 0.5
    flat = Image.fromarray(np.round(np.clip(a, 0, 255)).astype(np.uint8)[on][None])
    few = flat.quantize(colours, method=Image.Quantize.MEDIANCUT, kmeans=4, dither=Image.Dither.NONE).convert("RGB")
    a[on] = np.array(few, float)[0]
    return np.pad(a, ((3, 3), (3, 3), (0, 0))), np.pad(on, 3)


def ship_of(shot, wide):
    """The station cut out of its picture: its colours made warm and clear, a dark line round it, and the light of the
    sun along its lower edges."""
    a, on = small(shot, wide)
    grey = a.mean(2, keepdims=True)
    a = np.clip(grey + (a - grey) * 1.35, 0, 255)
    a = 255 * (a / 255) ** 0.86
    low = (np.arange(a.shape[0]) / a.shape[0])[:, None, None]
    a = np.clip(over(a, a * np.array([1.16, 0.95, 0.72]) + np.array([22, 6, 0]), low * 0.9), 0, 255)
    # the sun stands below and behind: gold on the edges that look down
    rim = on & ~moved(on, 0, -1)
    a[rim] = rgb("#ffd76a")
    second = moved(rim, 0, -1) & on & ~rim
    a[second] = over(a[second], rgb("#ff9a3c"), 0.45)
    line = grown(on, 1) & ~on
    return a, on, line


def cover(shots):
    """The picture on the front, without the name: 160 by 200."""
    sky = shots["sky"].astype(float)
    edge = edge_of_earth(shots["sky"])
    y, x = np.mgrid[:H, :W]
    sun = (80, edge[80] - 2)
    bright = sky.max(2)

    far = np.hypot((x - sun[0]) / 1.3, (y - sun[1]))
    glow = np.clip(1 - far / 125, 0, 1) ** 1.5
    low = np.clip(1 - (edge[None, :] - y) / 70, 0, 1) ** 2.2 * 0.42
    a = ramp(np.clip(0.03 + glow + low * (1 - glow), 0, 1) * 0.96, NIGHT)
    stars = (bright > 95) & (far > 74) & (y < edge[None, :] - 12)
    a[stars] = np.where((bright[stars] > 150)[:, None], rgb("#ffffff"), rgb("#a89be0"))

    ground = y >= edge[None, :]
    deep = y - edge[None, :]
    dusk = np.clip(1 - np.hypot((x - sun[0]) / 1.9, deep * 1.5) / 62, 0, 1)
    cloud = np.clip((sky.sum(2) / 3 - 12) / 62, 0, 1)
    earth = ramp(np.clip(cloud * 0.55 + dusk * 0.55, 0, 1), ["#080a22", "#0f1438", "#1c2050", "#3a2a62", "#6a3560", "#a84a52", "#e07a44"])
    lamps = ground & (sky[..., 0] > 120) & (sky[..., 0] - sky[..., 2] > 45) & (dusk < 0.62)
    earth[lamps] = np.where((sky[lamps][:, 0] > 190)[:, None], rgb("#ffe08a"), rgb("#f0a43c"))
    a[ground] = earth[ground]
    for i, c in enumerate(["#fff6cf", "#ffc35a", "#d8583f"]):  # the line of light along the edge of the Earth
        reach = [66, 88, 78][i]
        on = (deep == i) & (np.abs(x - sun[0]) + dots(H, W) * 14 < reach)
        a[on] = rgb(c)

    star = np.clip((bright - 118) / 120, 0, 1) * np.clip(1.25 - far / 90, 0, 1) * ~lamps
    star[stars] = 0
    a = over(a, rgb("#fffdf0"), star[..., None])
    return a, sun


def front(shots):
    a, _ = cover(shots)
    ship, on, line = ship_of(shots["ship"], 156)
    h, w = on.shape
    y0, x0 = 66, (W - w) // 2
    ys, xs = np.where(line | on)
    for dy, dx in zip(ys, xs):
        y, x = y0 + dy, x0 + dx
        if 0 <= y < H and 0 <= x < W:
            a[y, x] = ship[dy, dx] if on[dy, dx] else EDGE
    im = Image.fromarray(np.round(a).astype(np.uint8), "RGB").convert("RGBA")
    n = name()
    im.alpha_composite(n, ((W - n.width) // 2, 7))
    return im.convert("RGB").quantize(72, method=Image.Quantize.MEDIANCUT, kmeans=6, dither=Image.Dither.NONE).convert("RGB")


# ---- The box on the lit shelf, for a shared link ----

FRONT = (150, 76, 470, 510)  # the front with its lime strip, as internal/preview/maker.go has it
BACK_X, BACK_TOP, BACK_FOOT, LID_X, STRIP, STRIP_BACK = 108, 58, 453, 401, 34, 425
LIME, INK, WHITE = rgb("#39ff14"), rgb("#05051a"), rgb("#ffffff")


def spine(title, high):
    """The title as it runs down the side, in the site's letters: a mask of 86 by `high`."""
    font = ImageFont.truetype(str(ROOT / "web/fonts/PixelifyCT.ttf"), 44)
    font.set_variation_by_axes([600])
    m = Image.new("1", (high, 86))
    ImageDraw.Draw(m).text((18, 43), title, font=font, fill=1, anchor="lm")
    return np.rot90(np.array(m), -1)


def wide(art, entry):
    """The box on the shelf with its name beside it, 1200 by 630. entry_words.py letters the strip and the line."""
    a = np.array(Image.open(ROOT / "internal/preview/art/shelf-lit.png").convert("RGB"), float)
    x0, y0, x1, y1 = FRONT
    side, ink = rgb(entry["side"]), rgb(entry["ink"])
    lid = over(side, rgb("#ffe1a0"), 0.34)
    for y in range(BACK_TOP, y0):
        part = (y - BACK_TOP) / (y0 - BACK_TOP)
        row = slice(BACK_X + int(part * (x0 - BACK_X)), LID_X + int(part * (x1 - LID_X)))
        a[y, row] = over(lid, INK, 0.5) if y == BACK_TOP else lid
    dark, letters = over(side, rgb("#000014"), 0.18), spine(entry["title"], y1 - y0)
    for x in range(BACK_X, x0):
        part = (x - BACK_X + 0.5) / (x0 - BACK_X)
        top, foot, strip = (b + part * (f - b) for b, f in ((BACK_TOP, y0), (BACK_FOOT, y1), (STRIP_BACK, y1 - STRIP)))
        for y in range(int(top), int(foot)):
            c = dark
            if y >= int(strip) + 2:
                c = over(LIME, np.zeros(3), 0.18)
                if y >= int(foot) - 3:
                    c = over(c, INK, 0.4)
            elif y >= int(strip):
                c = over(WHITE, LIME, 0.4)
            elif letters[min(int((y - top) / (foot - top) * (y1 - y0)), y1 - y0 - 1), int(part * 86)]:
                c = ink
            a[y, x] = c
    a[y0:y1 - STRIP, x0:x1] = np.array(art.resize((320, 400), NEAR), float)
    a[y1 - STRIP:y1, x0:x1] = LIME
    a[y1 - STRIP:y1 - STRIP + 3, x0:x1] = over(WHITE, LIME, 0.2)
    for y in range(y0, y1):  # the lamp: a warm gleam from the left, dusk on the right, and the edges
        for x in range(x0, x1):
            across, c = (x - x0 + (y - y0) * 0.25) / (x1 - x0 + (y1 - y0) * 0.25), a[y, x]
            if across < 0.24:
                c = over(c, rgb("#fff0c8"), 0.13 if across < 0.12 else 0.07)
            elif across > 0.88:
                c = over(c, rgb("#000014"), 0.14)
            if x < x0 + 2 or y < y0 + 2:
                c = over(c, WHITE, 0.45)
            elif x >= x1 - 2 or y >= y1 - 2:
                c = over(c, np.zeros(3), 0.45)
            a[y, x] = c
    im = Image.fromarray(np.round(a).astype(np.uint8), "RGB").convert("RGBA")
    n = name()
    im.alpha_composite(n.resize((n.width * 4, n.height * 4), NEAR), (580, 122))
    return im.convert("RGB").quantize(256, method=Image.Quantize.MEDIANCUT, kmeans=4, dither=Image.Dither.NONE)


# ---- The moments of the film ----

WORLD = {"w": 640, "h": 180, "turn": 0.0}
CUBES = {**WORLD, "name": "cubes", "t": 11.8, "shot": [-0.25, 1.0, 4, -3.5]}
STATION = {**WORLD, "name": "station", "t": 35.6, "shot": [0.7, 1.25, 7, -2.5]}
FRAMES = 16
SUNRISE = [{**WORLD, "name": f"sunrise-{i}", "t": 47.5, "over": 0.75, "shot": [0.42 + 0.05 * np.sin(i / FRAMES * 2 * np.pi), 1.2, 4, -2.5]}
           for i in range(FRAMES)]  # the camera sways, so that the last picture leads to the first
WALK = [{**SHIP, "name": f"walk-{i}", "spin": [209 + 9 * np.sin(i / 8 * 2 * np.pi), 24]} for i in range(8)]
BACKS = [{"name": "back-" + n, "w": 320, "h": 180, **how} for n, how in (
    ("sunrise", {"t": 47.5}), ("line", {"t": 21, "shot": [0.07, 1.36, 3, -2.4]}), ("station", {"t": 35.4}))]
README = {"name": "readme", "w": 368, "h": 207, "t": 47.5}


def walker(shots):
    """The station in eight steps of 96 by 84, side by side, as it turns a little to and fro."""
    out = np.zeros((84, 768, 4), np.uint8)
    for i, step in enumerate(WALK):
        a, on, line = ship_of(shots[step["name"]], 84)
        h, w = on.shape
        y, x = 81 - h + round(1.5 * np.cos(i / 8 * 2 * np.pi)), i * 96 + 48 - w // 2
        part = out[y:y + h, x:x + w]
        part[on] = np.dstack([a, np.full(on.shape, 255.0)])[on].round()
        part[line] = (*EDGE.astype(int), 255)
    return Image.fromarray(out, "RGBA")


def readme(shot):
    """The window for the README, as docs/art/readme/draw.py draws those of the other entries."""
    sys.path.insert(0, str(ROOT / "docs/art/readme"))
    import draw as windows
    at = ROOT / "docs/img/first-light.webp"
    windows.save(windows.frame(Image.fromarray(shot).resize((736, 414), NEAR), "first-light", *windows.GAMES["first-light"]), at, 1, quality=82)


def keep(im, file, **how):
    """Writes a picture, without loss unless told otherwise."""
    at = SHOP / f"first-light-{file}"
    im.save(at, **({"lossless": True, "quality": 100, "method": 6} if at.suffix == ".webp" and not how else how))
    print(at.relative_to(ROOT), im.size, at.stat().st_size)


def main():
    entry = next(e for e in json.loads((ROOT / "web/entries.json").read_text()) if e["name"] == "first-light")
    shots = plates([SKY, SHIP, CUBES, STATION, *SUNRISE, *WALK, *BACKS, README])
    art = front(shots)
    for w in (160, 320, 480, 640):  # each pixel of the art is a whole number of the picture's
        keep(art.resize((w, w * 5 // 4), NEAR), f"{w}.webp")
    keep(art.resize((480, 600), NEAR).resize((240, 300), Image.Resampling.BOX), "240.webp", quality=88, method=6)
    keep(name(), "logo.webp")
    keep(wide(art, entry), "wide.png", optimize=True)
    subprocess.run([sys.executable, str(ROOT / "tools/art/entry_words.py")], check=True, stdout=subprocess.DEVNULL)

    for moment in ("cubes", "station"):
        keep(Image.fromarray(shots[moment]), f"{moment}.webp")
    keep(Image.fromarray(np.vstack([shots[p["name"]] for p in SUNRISE])), "sunrise.webp")
    for p in BACKS:
        keep(Image.fromarray(shots[p["name"]]).resize((640, 360), NEAR), p["name"] + ".webp")
    keep(walker(shots), "walker.webp")
    readme(shots["readme"])


if __name__ == "__main__":
    sys.exit(main())
