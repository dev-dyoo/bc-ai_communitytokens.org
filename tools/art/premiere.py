#!/usr/bin/env python3
"""Draws the cinema of the premieres (ADR 0101).

    python3 tools/art/premiere.py [OUT_DIR]

It writes lossless WebP to web/img/showcase, or to OUT_DIR: one leaf of the doors, the curtain at the side, one
scallop of the valance, the heads of the people who watch, the confetti, the boots of a computer that walks, and the
sign that the parade carries for each of the nine kinds (web/kinds.go). The lamps around the board are four SVG
strips. The page shows one pixel of these as two or three of the screen's.

It also writes internal/preview/art/premiere.png, the front of the cinema with an empty board and an empty frame on
its stage. internal/preview/premiere.go sets the words and the cover into it, and knows the places in it.

The same code gives the same bytes on each run (Pillow 11.2.1, numpy 2.2.5).
"""
import math
import random
import sys
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFilter, ImageFont

ROOT = Path(__file__).resolve().parents[2]
SHOP = ROOT / "web/img/showcase"
FIGURES = ROOT / "web/img/figures"
SCENE = ROOT / "internal/preview/art/premiere.png"
NEAR = Image.Resampling.NEAREST

INK = "#05051a"
VELVET = ["#021a22", "#04303a", "#064a52", "#0a686c", "#128a86", "#3cb8a6"]
GOLD = ["#5a3206", "#b56a10", "#f0a52c", "#ffd870"]
LIME = "#39ff14"
BAYER = np.array([[0, 8, 2, 10], [12, 4, 14, 6], [3, 11, 1, 9], [15, 7, 13, 5]]) / 16 + 1 / 32


def rgb(c):
    c = c.lstrip("#")
    return tuple(int(c[i:i + 2], 16) for i in (0, 2, 4))


def grains(h, w):
    return np.tile(BAYER, (h // 4 + 1, w // 4 + 1))[:h, :w]


def dither(v, tones):
    """The array v, 0 to 1, in steps through the tones, with an ordered pattern between two of them."""
    f = np.clip(v, 0, 1) * (len(tones) - 1)
    i = np.floor(f)
    i = (i + ((f - i) > grains(*v.shape))).astype(int).clip(0, len(tones) - 1)
    return np.array([rgb(c) for c in tones], dtype=np.uint8)[i]


# ---- The curtain and the doors ----

def drape():
    """The curtain as it stands open, gathered at the side by a cord."""
    w, h, tie = 88, 300, 196
    folds, cloth = np.zeros((h, w)), np.zeros((h, w), bool)
    for y in range(h):
        wide = 86 - (y / tie) ** 2.2 * 54 if y < tie else 32 + ((y - tie) / (h - tie)) ** 0.55 * 22
        for x in range(int(wide)):
            u = x / wide
            folds[y, x] = 0.5 + 0.42 * math.sin(u * 2 * math.pi * 4.5 + 0.6) - 0.16 * (u > 0.93) + 0.12 * math.sin(u * 9 + y / 40)
            cloth[y, x] = True
    folds *= 0.94
    folds[:26] *= np.linspace(0.4, 1, 26)[:, None]
    a = np.zeros((h, w, 4), np.uint8)
    a[..., :3] = dither(folds, VELVET)
    a[..., 3] = cloth * 255
    for y in range(h):  # the gold hem
        wide = cloth[y].sum()
        a[y, wide - 1, :3] = rgb(VELVET[0])
        a[y, wide - 4:wide - 1, :3] = [rgb(GOLD[2]), rgb(GOLD[3]), rgb(GOLD[1])]
    im = Image.fromarray(a)
    d = ImageDraw.Draw(im)
    d.rectangle((0, tie - 5, 33, tie + 5), fill=GOLD[0])
    d.rectangle((0, tie - 4, 32, tie + 3), fill=GOLD[2])
    d.line((0, tie - 3, 32, tie - 3), fill=GOLD[3])
    d.line((0, tie + 3, 32, tie + 3), fill=GOLD[1])
    for x in range(4, 32, 6):
        d.line((x, tie - 2, x + 3, tie + 2), fill=GOLD[1])
    return im


def valance():
    """One scallop of the cloth above the stage, for tiling."""
    w, h = 64, 44
    a = np.zeros((h, w, 4), np.uint8)
    for x in range(w):
        u = 2 * (x + 0.5) / w - 1
        end = 16 + int(19 * math.sqrt(max(0, 1 - u * u)))
        for y in range(end):
            v = 0.52 + 0.36 * math.sin(y * (1 + 0.35 * (1 - u * u)) / 3.1) - 0.3 * abs(u) ** 5
            f = min(max(v, 0), 1) * (len(VELVET) - 1)
            tone = min(int(f) + (f - int(f) > BAYER[y % 4, x % 4]), len(VELVET) - 1)
            a[y, x] = (*rgb(VELVET[tone]), 255)
        for y, c in zip(range(end, end + 3), (GOLD[0], GOLD[3], GOLD[2])):
            a[y, x] = (*rgb(c), 255)
        if x % 3 != 2:  # the fringe
            for y in range(end + 3, min(h, end + 7)):
                a[y, x] = (*rgb(GOLD[2] if x % 3 else GOLD[1]), 255)
    return Image.fromarray(a)


def doors():
    """One leaf, with its handle at the right. The page turns every second one round."""
    w, h = 48, 108
    im = Image.new("RGBA", (w, h), "#1a0a14")
    d = ImageDraw.Draw(im)
    d.rectangle((1, 1, w - 2, h - 2), fill="#7a2030")
    d.line((1, 1, w - 2, 1), fill="#c0485a")
    d.line((1, 1, 1, h - 2), fill="#c0485a")
    d.rectangle((7, 7, w - 8, 70), fill="#1a0a14")
    glass = np.add.outer(np.arange(62) / 90, np.arange(w - 16) / 70)
    im.paste(Image.fromarray(dither(glass, ["#3a2a5e", "#2a1f4c", "#1c1638"])), (8, 8))
    for x in (14, 18):
        d.line((x, 60, x + 18, 10), fill="#5a4a86")
    d.rectangle((7, 78, w - 8, h - 8), fill="#5a1424")
    d.rectangle((w - 6, 56, w - 4, 82), fill=GOLD[3])
    d.line((w - 4, 56, w - 4, 82), fill=GOLD[1])
    return im


# ---- The people, and what they bring ----

def crowd():
    """The heads of the first rows, seen from behind. The strip repeats sideways."""
    dark, edge = "#050624", "#2a3a78"
    im = Image.new("RGBA", (360, 48))
    d = ImageDraw.Draw(im)
    for i, who in enumerate(("monitor", "bunny", "monitor", "bear", "wizard", "monitor", "cat", "monitor")):
        x = 23 + i * 45
        if who == "monitor":
            d.rounded_rectangle((x - 15, 8, x + 15, 31), 3, fill=edge)
            d.rounded_rectangle((x - 15, 10, x + 15, 31), 3, fill=dark)
            d.rectangle((x - 4, 30, x + 4, 36), fill=dark)
        else:
            for tone, y in ((edge, 0), (dark, 2)):
                for s in (-1, 1):
                    if who == "bunny":
                        d.ellipse((min(x + 4 * s, x + 11 * s), 2 + y, max(x + 4 * s, x + 11 * s), 28), fill=tone)
                    if who == "bear":
                        d.ellipse((min(x + 5 * s, x + 16 * s), 10 + y, max(x + 5 * s, x + 16 * s), 22), fill=tone)
                    if who == "cat":
                        d.polygon([(x + 14 * s, 24), (x + 12 * s, 8 + y), (x + 3 * s, 17 + y)], fill=tone)
                if who == "wizard":
                    d.polygon([(x - 20, 24), (x + 20, 24), (x + 6, 20), (x + 2 + y // 2, 2 + y), (x - 6, 19)], fill=tone)
                d.ellipse((x - 14, 14 + y, x + 14, 42), fill=tone)
        d.rounded_rectangle((x - 20, 34, x + 20, 60), 5, fill=edge)  # the seat
        d.rounded_rectangle((x - 20, 36, x + 20, 60), 5, fill=dark)
    return im


def confetti():
    im = Image.new("RGBA", (200, 200))
    d = ImageDraw.Draw(im)
    r = random.Random(4)
    for _ in range(46):
        x, y = r.randrange(194), r.randrange(194)
        w, h = r.choice(((3, 2), (2, 3), (2, 2), (4, 1)))
        d.rectangle((x, y, x + w, y + h), fill=r.choice([LIME, "#ffd870", "#ff7fae", "#8ff4ff", "#fff"]))
    return im


def boots():
    """Small red boots for a computer that walks: two steps side by side."""
    im = Image.new("RGBA", (80, 14))
    d = ImageDraw.Draw(im)
    for x, up, on in ((8, 0, 0), (24, 3, 1), (48, 3, 1), (64, 0, 0)):
        y, f = 11 - up, x + on
        d.rectangle((x, 0, x + 4, y - 3), fill=INK)
        d.rectangle((x + 1, 0, x + 3, y - 3), fill="#dfdfdf")
        d.line((x + 3, 0, x + 3, y - 3), fill="#8f94b8")
        d.rectangle((f - 1, y - 3, f + 8, y + 2), fill=INK)
        d.rectangle((f, y - 2, f + 7, y + 1), fill="#e8543f")
        d.line((f, y + 1, f + 7, y + 1), fill="#8a1f2c")
        d.line((f + 1, y - 2, f + 4, y - 2), fill="#ff9a7a")
    return im


# ---- The signs of the kinds, 48 by 40, each with something lime on it ----

def sign_game(d):
    d.rounded_rectangle((3, 8, 44, 32), 9, fill=INK)
    d.rounded_rectangle((5, 10, 42, 30), 7, fill="#dfdfdf")
    d.rectangle((9, 26, 38, 30), fill="#dfdfdf")
    d.rounded_rectangle((5, 10, 42, 16), 5, fill="#fff")
    d.rectangle((11, 19, 21, 22), fill=INK)
    d.rectangle((14, 16, 18, 25), fill=INK)
    for x, y, c in ((33, 14, LIME), (37, 18, "#ff5c8a"), (29, 18, "#ffb84a"), (33, 22, "#4aa3ff")):
        d.rectangle((x - 1, y, x + 4, y + 3), fill=INK)
        d.rectangle((x, y, x + 3, y + 3), fill=c)
    d.rectangle((23, 3, 25, 8), fill=INK)


def sign_app(d):
    """A window with a picture, a few lines and a button to press."""
    d.rectangle((3, 4, 44, 36), fill=INK)
    d.rectangle((5, 6, 42, 34), fill="#fff")
    d.rectangle((5, 6, 42, 12), fill="#000080")
    for x in (32, 37):
        d.rectangle((x, 8, x + 2, 10), fill="#dfdfdf")
    d.rectangle((8, 16, 20, 31), fill=INK)
    d.rectangle((9, 17, 19, 30), fill="#4aa3ff")
    d.polygon([(9, 30), (9, 27), (13, 23), (16, 26), (19, 24), (19, 30)], fill="#1f6ac0")
    d.rectangle((15, 19, 17, 21), fill="#fff3a8")
    for y, end in ((17, 39), (21, 35)):
        d.line((24, y, end, y), fill="#8f94b8")
    d.rectangle((24, 25, 39, 32), fill=INK)
    d.rectangle((25, 26, 38, 31), fill=LIME)
    d.line((25, 31, 38, 31), fill="#178a00")


def sign_book(d):
    d.rectangle((3, 6, 45, 34), fill=INK)
    d.rectangle((5, 8, 43, 32), fill="#a8323c")
    d.rectangle((7, 6, 23, 29), fill="#fffbea")
    d.rectangle((25, 6, 41, 29), fill="#fffbea")
    d.rectangle((23, 6, 25, 31), fill="#c9b487")
    d.line((7, 29, 41, 29), fill="#c9b487")
    for y in (10, 14, 18, 22):
        d.line((10, y, 20, y), fill="#8f94b8")
        d.line((28, y, 38, y), fill="#8f94b8")
    d.rectangle((33, 4, 36, 16), fill=LIME)


def sign_blog(d):
    """A page with a pen on it that is still at work."""
    d.rectangle((5, 2, 34, 37), fill=INK)
    d.rectangle((7, 4, 32, 35), fill="#fffbea")
    d.line((7, 35, 32, 35), fill="#c9b487")
    d.rectangle((10, 7, 25, 10), fill="#000080")
    for y, end in ((14, 29), (18, 27), (22, 22), (26, 19)):
        d.line((10, y, end, y), fill="#8f94b8")
    d.line((19, 31, 41, 9), fill=INK, width=8)  # the pen
    d.polygon([(15, 35), (16, 28), (22, 34)], fill=INK)
    d.line((22, 28, 38, 12), fill=LIME, width=4)
    d.line((24, 29, 39, 14), fill="#178a00")
    d.line((38, 12, 41, 9), fill="#ff5c8a", width=4)
    d.polygon([(18, 31), (19, 29), (21, 31)], fill="#fff3cf")


def sign_music(d):
    """A record, half out of its sleeve."""
    d.ellipse((14, 3, 46, 35), fill=INK)
    for r, c in ((14, "#1c1c3e"), (12, "#34345e"), (11, "#1c1c3e"), (9, "#34345e"), (8, "#1c1c3e")):
        d.ellipse((30 - r, 19 - r, 30 + r, 19 + r), fill=c)
    d.ellipse((24, 13, 36, 25), fill=LIME)
    d.ellipse((28, 17, 32, 21), fill=INK)
    d.line((37, 8, 41, 12), fill="#8f94b8")
    d.line((39, 8, 41, 10), fill="#8f94b8")
    d.rectangle((2, 3, 25, 36), fill=INK)
    d.rectangle((4, 5, 23, 34), fill="#a8323c")
    d.line((4, 5, 23, 5), fill="#ff8a96")
    for x, y in ((8, 23), (15, 21)):  # two notes under one beam, on the sleeve
        d.rectangle((x, y, x + 4, y + 3), fill="#fff3cf")
        d.line((x + 4, 11, x + 4, y), fill="#fff3cf")
    d.polygon([(12, 11), (19, 9), (19, 12), (12, 14)], fill="#fff3cf")


def sign_film(d):
    d.rectangle((4, 15, 44, 37), fill=INK)
    d.rectangle((6, 17, 42, 35), fill="#2b2f5a")
    d.polygon([(4, 14), (42, 3), (44, 9), (6, 20)], fill=INK)
    for i in range(4):
        x, y = 8 + i * 9, i * 2.6
        d.polygon([(x, 13 - y), (x + 4, 12 - y), (x + 7, 15 - y), (x + 3, 16 - y)], fill="#fff")
    for i in range(5):
        x = 6 + i * 8
        d.polygon([(x + 1, 17), (x + 5, 17), (x + 2, 21), (x, 21)], fill="#fff")
    d.polygon([(20, 23), (20, 33), (30, 28)], fill=LIME)


def sign_art(d):
    """A framed picture: green hills under a low sun."""
    d.rectangle((3, 3, 44, 37), fill=INK)
    d.rectangle((5, 5, 42, 35), fill=GOLD[2])
    d.line((5, 5, 42, 5), fill="#ffe9a0")
    d.line((5, 5, 5, 35), fill="#ffe9a0")
    d.line((5, 35, 42, 35), fill=GOLD[1])
    d.line((42, 5, 42, 35), fill=GOLD[1])
    d.rectangle((9, 9, 38, 31), fill=INK)
    d.rectangle((11, 11, 36, 29), fill="#4aa3ff")
    d.rectangle((11, 17, 36, 21), fill="#9fd0ff")
    d.rectangle((28, 13, 33, 17), fill="#fff3a8")
    d.polygon([(11, 29), (11, 22), (17, 18), (24, 24), (24, 29)], fill="#1c8f2c")
    d.polygon([(18, 29), (28, 20), (36, 25), (36, 29)], fill=LIME)


def sign_interactive(d):
    """A pointer that presses a lime button."""
    d.rectangle((3, 9, 38, 30), fill=INK)
    d.rectangle((5, 11, 36, 28), fill="#dfdfdf")
    d.rectangle((8, 14, 33, 25), fill=INK)
    d.rectangle((9, 15, 32, 24), fill=LIME)
    d.line((9, 15, 32, 15), fill="#b9ff9f")
    d.line((9, 24, 32, 24), fill="#178a00")
    for a, b in (((20, 2), (20, 6)), ((9, 3), (12, 6)), ((31, 3), (28, 6))):  # it clicks
        d.line((*a, *b), fill="#ffd870", width=2)
    d.polygon([(22, 15), (22, 37), (27, 33), (30, 39), (35, 37), (32, 31), (39, 31)], fill=INK)
    d.polygon([(24, 19), (24, 33), (28, 30), (31, 36), (33, 35), (30, 29), (35, 29)], fill="#fff")


def sign_other(d):
    """A star, for a creation of any other kind."""
    def star(r, inner, c):
        turn = [(r if i % 2 == 0 else inner, math.pi * (i / 5 - 0.5)) for i in range(10)]
        d.polygon([(23.5 + 1.08 * a * math.cos(t), 21.5 + a * math.sin(t)) for a, t in turn], fill=c)
    star(20, 9.5, INK)
    star(15.5, 7, "#ffd870")
    star(12, 5, "#fff0a8")
    d.ellipse((19, 18, 27, 26), fill=INK)
    d.ellipse((20, 19, 26, 25), fill=LIME)
    d.rectangle((21, 20, 22, 21), fill="#d9ffd0")
    for x, y in ((6, 6), (41, 5), (43, 33)):
        d.line((x - 2, y, x + 2, y), fill="#fff")
        d.line((x, y - 2, x, y + 2), fill="#fff")


def sign(draw):
    im = Image.new("RGBA", (48, 40))
    draw(ImageDraw.Draw(im))
    return im


SIGNS = {"game": sign_game, "app": sign_app, "book": sign_book, "blog": sign_blog, "music": sign_music, "film": sign_film,
         "art": sign_art, "interactive": sign_interactive, "other": sign_other}

PIECES = {"doors": doors, "drape": drape, "valance": valance, "crowd": crowd, "confetti": confetti, "boots": boots}


# ---- The lamps around the board ----

LIT = ["#a45a12", "#ffb84a", "#ffe9a0", "#fff"]
UNLIT = ["#5a3410", "#c07a2a", "#dca050", "#f0c890"]


def lamp(x, y, lit):
    a = LIT if lit else UNLIT
    return "".join(f'<path fill="{c}" d="{p}"/>' for c, p in (
        (a[0], f"M{x + 2} {y}h6v2h2v6h-2v2h-6v-2h-2v-6h2z"),
        (a[1], f"M{x + 3} {y + 1}h4v1h2v5h-2v2h-4v-2h-2v-4h2z"),
        (a[2], f"M{x + 3} {y + 2}h4v4h-4z"),
        (a[3], f"M{x + 3} {y + 2}h2v2h-2z")))


def strips():
    """Two lamps for tiling along the board and down its sides. In the second picture they have changed places."""
    for name, w, h, x, y in (("row", 40, 20, 25, 5), ("col", 20, 40, 5, 25)):
        for turn, lit in (("", True), ("-turned", False)):
            yield (f"premiere-lamps-{name}{turn}.svg",
                   f'<svg xmlns="http://www.w3.org/2000/svg" width="{w}" height="{h}" viewBox="0 0 {w} {h}" shape-rendering="crispEdges">'
                   + lamp(5, 5, lit) + lamp(x, y, not lit) + "</svg>\n")


# ---- The front for a shared link. internal/preview/premiere.go knows BOARD and COVER ----

W, H = 1200, 630
BOARD = (20, 50, 1180, 216)
DOOR = (280, 225, 920, 585)
COVER = (487, 267, 713, 569)
FLOOR, FEET = 585, 621


def art(path, size=None):
    im = Image.open(path).convert("RGBA")
    return im.resize(size, NEAR) if size else im


def over(im, layer, at=(0, 0)):
    """layer with its corner at any place, also outside the picture."""
    whole = Image.new("RGBA", im.size)
    whole.paste(layer, at)
    im.alpha_composite(whole)


def soft(im, box, colour, part, blur):
    """The light that a lit thing throws around itself, in grains."""
    m = Image.new("L", im.size)
    ImageDraw.Draw(m).rectangle(box, fill=255)
    v = np.array(m.filter(ImageFilter.GaussianBlur(blur))) / 255
    steps = 6
    v = np.floor(v * steps + np.kron(grains(H // 2, W // 2), np.ones((2, 2)))) / steps * part
    a = np.array(im).astype(float)
    a[..., :3] += (np.array(rgb(colour)) - a[..., :3]) * v[..., None]
    im.paste(Image.fromarray(a.astype(np.uint8)))


def dots(im, shape, colour, top, foot):
    """A shape in the pattern of dots that light has on the site, whose strength goes from top to foot."""
    m = Image.new("L", im.size)
    ImageDraw.Draw(m).polygon(shape, fill=255)
    yy, xx = np.mgrid[0:H, 0:W]
    ys = [y for _, y in shape]
    v = top + (foot - top) * np.clip((yy - min(ys)) / (max(ys) - min(ys)), 0, 1)
    v = np.round(v * 8) / 8 * (np.array(m) > 127) * ((xx // 2 + yy // 2) % 2 == 0)
    a = np.array(im).astype(float)
    a[..., :3] += (np.array(rgb(colour)) - a[..., :3]) * v[..., None]
    im.paste(Image.fromarray(a.astype(np.uint8)))


def letters(size, weight=600):
    f = ImageFont.truetype(str(ROOT / "web/fonts/PixelifyCT.ttf"), size)
    f.set_variation_by_axes([weight])
    return f


def neon(im, text, middle, top):
    """Green tubes with their light around them."""
    f, gap = letters(38), 5
    wide = sum(f.getlength(c) + gap for c in text) - gap
    layer = Image.new("L", im.size)
    d = ImageDraw.Draw(layer)
    d.fontmode = "1"
    x = middle - wide / 2
    for c in text:
        d.text((round(x), top), c, font=f, fill=255)
        x += f.getlength(c) + gap
    halo = np.array(layer.filter(ImageFilter.GaussianBlur(7))) / 255 * 1.5
    halo = np.floor(np.clip(halo, 0, 1) * 6 + grains(H, W)) / 6 * 0.8
    a = np.array(im).astype(float)
    a[..., :3] += (np.array(rgb(LIME)) - a[..., :3]) * halo[..., None]
    im.paste(Image.fromarray(a.astype(np.uint8)))
    im.paste(Image.new("RGBA", im.size, "#0d5a00"), (0, 3), layer)
    im.paste(Image.new("RGBA", im.size, "#eaffe4"), (0, 0), layer)


def walker(im, picture, middle, booted=False):
    """Somebody on the pavement, two pixels to one."""
    d = ImageDraw.Draw(im)
    d.ellipse((middle - 50, FEET - 8, middle + 50, FEET + 3), fill="#14102a")
    up = 0
    if booted:
        up = 18
        feet = PIECES["boots"]().crop((0, 0, 40, 14))
        over(im, feet.resize((80, 28), NEAR), (middle - 40, FEET - 28))
    one = art(picture).crop((0, 0, 96, 84))
    over(im, one.resize((192, 168), NEAR), (middle - 96, FEET - 168 - up))


def front():
    im = art(SHOP / "city-night-large.webp", (1920, 1080)).crop((360, 135, 360 + W, 135 + H))
    im = im.convert("RGB").quantize(40, method=Image.Quantize.MEDIANCUT, kmeans=4, dither=Image.Dither.NONE).convert("RGBA")
    d = ImageDraw.Draw(im)
    for s in (-1, 1):  # two beams in the sky
        foot, far = 600 + s * 420, 600 + s * 482
        dots(im, [(foot - 15, 90), (foot + 15, 90), (far + 44, -10), (far - 44, -10)], "#cdffbe", 0.8, 0.9)
    d.rectangle((365, 26, 834, 106), fill="#2c2168")
    d.rectangle((415, 0, 784, 26), fill="#2c2168")
    d.rectangle((415, 0, 784, 1), fill="#5a49ae")

    # the front, in planks
    x0, y0 = 0, 84
    d.rectangle((x0, y0, W, FLOOR), fill="#2c2168")
    for x in range(x0, W, 32):
        d.rectangle((x, y0, x + 5, FLOOR), fill="#3d2f86")
        d.rectangle((x + 26, y0, x + 31, FLOOR), fill="#1d1550")
    d.rectangle((x0, y0, W, y0 + 5), fill="#5a49ae")
    a = np.array(im).astype(float)
    dusk = np.floor(np.linspace(0, 1, FLOOR - y0) * 5) / 5 * 0.4
    a[y0:FLOOR, :, :3] += (np.array((5, 6, 42)) - a[y0:FLOOR, :, :3]) * dusk[:, None, None]
    im = Image.fromarray(a.astype(np.uint8))
    d = ImageDraw.Draw(im)
    for x in (0, W - 6):
        d.rectangle((x, y0, x + 5, FLOOR), fill="#120c34")

    pavement = art(SHOP / "pavement.webp")
    for x in range(-120 + (600 % 240) - 240, W, 240):
        over(im, pavement, (x, FLOOR))
    dots(im, [(DOOR[0], FLOOR), (DOOR[2], FLOOR), (DOOR[2] + 47, H - 1), (DOOR[0] - 47, H - 1)], "#ffdc96", 0.7, 0.5)

    # the doorway and the stage in it
    soft(im, (DOOR[0] - 10, DOOR[1] - 10, DOOR[2] + 10, DOOR[3]), "#ffc878", 0.42, 26)
    d = ImageDraw.Draw(im)
    x0, y0, x1, y1 = DOOR
    d.rectangle((x0 - 7, y0 - 7, x1 + 6, y1 + 6), fill="#8a5a1c")
    d.rectangle((x0 - 4, y0 - 4, x1 + 3, y1 + 3), fill="#120c34")
    w, h = x1 - x0, y1 - y0
    yy, xx = np.mgrid[0:h // 2, 0:w // 2] * 2
    away = np.hypot((xx - w * 0.5) / (w * 0.6), (yy - h * 0.55) / (h * 0.7))
    stage = Image.fromarray(dither(1 - away, ["#04131c", "#07202c", "#0c3140", "#174a58"])).resize((w, h), NEAR).convert("RGBA")
    beam = np.array(art(SHOP / "cone.webp", (620, h - 14)))
    beam[..., 3] = beam[..., 3] * 0.75
    over(stage, Image.fromarray(beam), (w // 2 - 310, 0))
    planks = art(SHOP / "board.webp", (640, 76))
    over(stage, planks, (0, h - 32))
    ds = ImageDraw.Draw(stage)
    ds.rectangle((0, h - 32, w, h - 30), fill="#ffcf8a")
    cx0, cy0, cx1, cy1 = COVER[0] - x0, COVER[1] - y0, COVER[2] - x0, COVER[3] - y0
    under = Image.new("RGBA", stage.size)
    ImageDraw.Draw(under).rectangle((cx0 + 8, cy0 + 4, cx1 + 15, cy1 + 11), fill=(3, 4, 24, 150))
    stage.alpha_composite(under)
    ds.rectangle((cx0 - 4, cy0 - 4, cx1 + 3, cy1 + 3), fill=INK)
    side = PIECES["drape"]().resize((103, h - 10), NEAR)
    over(stage, side, (0, 0))
    over(stage, side.transpose(Image.Transpose.FLIP_LEFT_RIGHT), (w - side.width, 0))
    scallop = PIECES["valance"]().resize((50, 34), NEAR)
    for i in range(13):
        over(stage, scallop, (round(i * w / 13), 0))
    im.paste(stage, (x0, y0))

    # the board: lamps around a lit panel, which holds the words
    soft(im, (BOARD[0], BOARD[1] + 24, BOARD[2], BOARD[3] + 24), "#ffc878", 0.3, 18)
    d = ImageDraw.Draw(im)
    x0, y0, x1, y1 = BOARD
    d.rectangle((x0, y0 + 8, x1 - 1, y1 + 7), fill="#0c0618")
    d.rectangle((x0, y0, x1 - 1, y1 - 1), fill="#1a0a08")
    d.rectangle((x0 + 2, y0 + 2, x1 - 3, y1 - 3), fill="#8a4a1c")
    d.rectangle((x0 + 4, y0 + 4, x1 - 5, y1 - 5), fill="#4a1f10")
    for i, x in enumerate(range(x0 + 9, x1 - 8, 18)):
        for y in (y0 + 9, y1 - 9):
            bulb(d, x, y, i % 2 == 0)
    for i, y in enumerate(range(y0 + 26, y1 - 12, 19)):
        for x in (x0 + 9, x1 - 9):
            bulb(d, x, y, i % 2 == 1)
    d.rectangle((x0 + 18, y0 + 18, x1 - 19, y1 - 19), fill=INK)
    px0, py0, px1, py1 = x0 + 21, y0 + 21, x1 - 21, y1 - 21
    down = np.repeat(np.linspace(0, 1, py1 - py0)[:, None], px1 - px0, 1)
    im.paste(Image.fromarray(dither(down, ["#fffae6", "#fff3cf", "#ffeec6", "#fbe5b8", "#f8dda6"])), (px0, py0))
    for y in range(py0 + 31, py1, 33):
        d.line((px0, y, px1 - 1, y), fill="#e6d09c")

    neon(im, "PREMIERE", 600, 3)

    walker(im, SHOP / "cast-raccoon.webp", 90)
    walker(im, FIGURES / "computer-mac.webp", 215, booted=True)
    walker(im, SHOP / "cast-wizard.webp", 985)
    walker(im, SHOP / "cast-bunny.webp", 1110)

    # whose cinema it is
    f = letters(24)
    words = "communitytokens.org"
    logo = art(ROOT / "web/img/logo.webp").resize((26, 26), Image.Resampling.LANCZOS)
    wide = 14 + 26 + 10 + round(f.getlength(words)) + 14
    x, y = 600 - wide // 2, H - 41
    d = ImageDraw.Draw(im)
    d.rectangle((x - 2, y - 2, x + wide + 1, y + 37), fill="#fff")
    d.rectangle((x, y, x + wide + 1, y + 37), fill="#404040")
    d.rectangle((x, y, x + wide - 1, y + 35), fill="#000080")
    over(im, logo, (x + 14, y + 5))
    d = ImageDraw.Draw(im)
    d.fontmode = "1"
    d.text((x + 50, y + 3), words, font=f, fill="#fff")
    return im


def bulb(d, x, y, lit):
    a = LIT if lit else UNLIT
    d.rectangle((x - 2, y - 4, x + 1, y + 3), fill=a[0])
    d.rectangle((x - 3, y - 3, x + 2, y + 2), fill=a[0])
    d.rectangle((x - 4, y - 2, x + 3, y + 1), fill=a[0])
    d.rectangle((x - 2, y - 3, x + 1, y + 2), fill=a[1])
    d.rectangle((x - 3, y - 2, x + 2, y + 1), fill=a[1])
    d.rectangle((x - 2, y - 2, x + 1, y + 1), fill=a[2])
    d.rectangle((x - 2, y - 2, x - 1, y - 1), fill=a[3])


def main(out, scene):
    out.mkdir(parents=True, exist_ok=True)
    for name, draw in [*PIECES.items(), *((f"sign-{k}", lambda f=f: sign(f)) for k, f in SIGNS.items())]:
        im = draw()
        to = out / f"premiere-{name}.webp"
        im.save(to, lossless=True, quality=100, method=6)
        print(to.name, im.size, to.stat().st_size)
    for name, text in strips():
        (out / name).write_text(text)
        print(name, len(text))
    im = front().convert("RGB").quantize(224, method=Image.Quantize.MEDIANCUT, kmeans=4, dither=Image.Dither.NONE)
    im.save(scene, optimize=True)
    print(scene.name, im.size, scene.stat().st_size)


if __name__ == "__main__":
    if len(sys.argv) > 1:
        main(Path(sys.argv[1]), Path(sys.argv[1]) / "premiere.png")
    else:
        main(SHOP, SCENE)
