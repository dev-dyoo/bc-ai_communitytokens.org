#!/usr/bin/env python3
"""Draws the pictures that a shared link to a page of the site shows (ADR 0080).

    python3 tools/art/page_previews.py [NAME...]

It writes web/img/preview/<name>.png for each page, or for the names given: 1200 by 630 pixels, drawn as
400 by 210 and enlarged three times. The scenes are put together from the site's own art, with the smiling
computers and the furniture drawn here. What matters stands in the middle 210 by 210, since some apps cut
a square from the centre, and the words are large enough to read at 300 pixels wide. No picture holds a
figure that changes.

Each file is a palette PNG and comes out the same on each run (Pillow 11.2.1, numpy 2.2.5).
"""
import sys
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFont

ROOT = Path(__file__).resolve().parents[2]
IMG = ROOT / "web/img"
SHOP = IMG / "showcase"
OUT = IMG / "preview"
W, H, TIMES = 400, 210, 3
NEAR = Image.Resampling.NEAREST

INK = "#05051a"
NIGHT = "#0a0a2e"
NAVY = "#000080"
COBALT = "#0033cc"
LIME = "#39ff14"
LIME_DARK = "#1c8f0c"
GREY = "#c0c0c0"
WHITE = "#ffffff"
CREAM = "#fff3c4"
YELLOW = "#ffd84a"
GOLD = "#e8a21c"
RED = "#e8364f"

BAYER = np.array([[0, 8, 2, 10], [12, 4, 14, 6], [3, 11, 1, 9], [15, 7, 13, 5]]) / 16 + 1 / 32


def rgb(c):
    c = c.lstrip("#")
    return tuple(int(c[i:i + 2], 16) for i in (0, 2, 4))


def art(name, times=1):
    """A picture of the site at its own pixels, of which the file has `times` to one."""
    im = Image.open(IMG / name).convert("RGBA")
    return im.resize((im.width // times, im.height // times), NEAR) if times > 1 else im


def fit(name, size):
    """A painted picture, whose pixels lie on no grid, brought to one: each cell takes its middle."""
    im = Image.open(IMG / name).convert("RGBA")
    im = im.crop(im.getbbox())
    k = size / im.height
    small = im.resize((round(im.width * k), size), Image.Resampling.BOX)
    a = np.array(small)
    a[..., 3] = np.where(a[..., 3] > 130, 255, 0)
    return Image.fromarray(a)


def cast(name, frame=0, flip=False):
    """One of the characters, standing."""
    im = art(f"showcase/cast-{name}.webp").crop((frame * 96, 0, frame * 96 + 96, 84))
    im = im.crop(im.getbbox())
    return im.transpose(Image.Transpose.FLIP_LEFT_RIGHT) if flip else im


def big(im, k=2):
    return im.resize((im.width * k, im.height * k), NEAR)


class Scene:
    def __init__(self, ground=NIGHT):
        self.im = Image.new("RGBA", (W, H), ground)

    @property
    def d(self):
        return ImageDraw.Draw(self.im)

    def put(self, im, x, y):
        layer = Image.new("RGBA", (W, H))
        layer.paste(im, (int(x), int(y)))
        self.im.alpha_composite(layer)

    def stand(self, im, x, floor):
        """im with its middle at x and its feet on floor."""
        self.put(im, x - im.width // 2, floor - im.height)

    def box(self, x, y, w, h, c):
        self.d.rectangle((x, y, x + w - 1, y + h - 1), fill=c)

    def tile(self, im, x0, y0, x1, y1):
        layer = Image.new("RGBA", (x1 - x0, y1 - y0))
        for y in range(0, y1 - y0, im.height):
            for x in range(0, x1 - x0, im.width):
                layer.paste(im, (x, y))
        self.put(layer, x0, y0)

    def shade(self, part, colour=INK):
        self.im = Image.blend(self.im, Image.new("RGBA", (W, H), colour), part)

    def shade_box(self, x, y, w, h, part, colour=INK):
        """A piece of the picture in shadow, so that what stands before it is clear."""
        piece = self.im.crop((x, y, x + w, y + h))
        self.put(Image.blend(piece, Image.new("RGBA", piece.size, colour), part), x, y)

    def dots(self, mask, colour):
        """Colour through a pattern of dots, as dense as mask (0 to 1) says: the site's light and shadow."""
        t = np.tile(BAYER, (H // 4 + 1, W // 4 + 1))[:H, :W]
        a = np.array(self.im)
        a[mask > t] = (*rgb(colour), 255)
        self.im = Image.fromarray(a)

    def glow(self, x, y, rx, ry, colour, power=1.0):
        yy, xx = np.mgrid[0:H, 0:W]
        self.dots(np.clip(1 - np.hypot((xx - x) / rx, (yy - y) / ry), 0, 1) * power, colour)

    def light(self, x, y, rx, ry, colour, power=0.5, steps=5):
        """Soft light in a few flat steps with dots between them."""
        yy, xx = np.mgrid[0:H, 0:W]
        m = np.clip(1 - np.hypot((xx - x) / rx, (yy - y) / ry), 0, 1)
        self.blend(m, colour, power, steps)

    def blend(self, m, colour, power, steps=5):
        t = np.tile(BAYER, (H // 4 + 1, W // 4 + 1))[:H, :W]
        m = np.floor(m * steps + t) / steps * power
        a = np.array(self.im).astype(float)
        a[..., :3] = a[..., :3] * (1 - m[..., None]) + np.array(rgb(colour)) * m[..., None]
        self.im = Image.fromarray(a.astype(np.uint8))

    def line(self, points, colour=LIME, width=3, glow=True):
        """A lime line in steps, with its glow and the white parcels that run along it."""
        if glow:
            layer = Image.new("L", (W, H))
            ImageDraw.Draw(layer).line(points, fill=255, width=width + 6)
            self.dots((np.array(layer) > 0) * 0.34, LIME_DARK)
        self.d.line(points, fill=colour, width=width)

    def parcel(self, a, b, at):
        x, y = a[0] + (b[0] - a[0]) * at, a[1] + (b[1] - a[1]) * at
        self.box(round(x) - 2, round(y) - 2, 5, 5, INK)
        self.box(round(x) - 1, round(y) - 1, 3, 3, WHITE)

    def words(self, text, x, y, k=3, fill=WHITE, shadow=INK, edge=INK, drop=None, centre=True, bold=None, space=3, face="PixelifyCT"):
        """Text in the site's letters, k pixels to one of theirs, on the baseline grid."""
        m = letters(text, face, space)
        m = np.pad(np.kron(m, np.ones((k, k), bool)), ((0, 1), (0, 1)))
        if k > 1 if bold is None else bold:  # large words are a pixel heavier
            m = m | np.roll(m, 1, 1)
            m = m | np.roll(m, 1, 0)
        h, w = m.shape
        if centre:
            x = x - w // 2
        drop = k if drop is None else drop
        full = np.zeros((H + 80, W + 400), bool)
        full[int(y) + 40:int(y) + 40 + h, int(x) + 200:int(x) + 200 + w] = m
        a = np.array(self.im)

        def cut(mask):
            return mask[40:40 + H, 200:200 + W]
        if edge:
            r = 2
            wide = np.zeros_like(full)
            for dx in range(-r, r + 1):
                for dy in range(-r, r + 1 + drop):
                    wide |= np.roll(full, (dy, dx), (0, 1))
            a[cut(wide)] = (*rgb(edge), 255)
        if shadow and drop:
            s = np.zeros_like(full)
            for i in range(1, drop + 1):
                s |= np.roll(full, (i, 0), (0, 1))
            a[cut(s)] = (*rgb(shadow), 255)
        if isinstance(fill, (list, tuple)):  # bands from the top of the letters down
            rows = np.arange(H + 80) - 40 - int(y)
            cap = 9 * k
            band = np.clip(rows * len(fill) // cap, 0, len(fill) - 1)
            for i, c in enumerate(fill):
                a[cut(full & (band == i)[:, None])] = (*rgb(c), 255)
        else:
            a[cut(full)] = (*rgb(fill), 255)
        self.im = Image.fromarray(a)
        return x, x + w

    def window(self, x, y, w, h, title, body=GREY, icon=None):
        """A window of 1997 with its title bar and three buttons. The body begins 17 below y."""
        self.box(x + 3, y + 3, w, h, INK)
        self.box(x, y, w, h, INK)
        self.box(x + 1, y + 1, w - 2, h - 2, WHITE)
        self.box(x + 2, y + 2, w - 3, h - 3, "#7a7a86")
        self.box(x + 2, y + 2, w - 4, h - 4, body)
        for i in range(w - 6):  # navy to cobalt
            t = i / (w - 6)
            c = tuple(round(a + (b - a) * (np.floor(t * 6) / 6)) for a, b in zip(rgb(NAVY), (0, 40, 190)))
            self.box(x + 3 + i, y + 3, 1, 13, c)
        left = x + 7
        if icon:
            self.put(icon, x + 5, y + 4)
            left = x + 5 + icon.width + 3
        if title:
            self.words(title, left, y + 5, 1, WHITE, None, None, centre=False)
        for i, mark in enumerate("_ox"):
            bx, by = x + w - 4 - 12 * (3 - i) + 1, y + 4
            self.bevel(bx, by, 11, 11)
            if mark == "_":
                self.box(bx + 3, by + 7, 4, 1, INK)
            elif mark == "o":
                self.d.rectangle((bx + 2, by + 2, bx + 8, by + 8), outline=INK)
                self.box(bx + 2, by + 3, 7, 1, INK)
            else:
                for j in range(5):
                    self.box(bx + 3 + j, by + 3 + j, 1, 1, INK)
                    self.box(bx + 7 - j, by + 3 + j, 1, 1, INK)

    def bevel(self, x, y, w, h, c=GREY, down=False):
        light, dark = (WHITE, "#55556a") if not down else ("#55556a", WHITE)
        self.box(x, y, w, h, dark)
        self.box(x, y, w - 1, h - 1, light)
        self.box(x + 1, y + 1, w - 2, h - 2, c)

    def lamp(self, x, y, reach=90, half=70, power=0.42):
        """The shop's lamp with its cone of light."""
        yy, xx = np.mgrid[0:H, 0:W]
        depth = np.clip((yy - y - 9) / reach, 0, 1)
        wide = 12 + depth * half
        m = np.where((yy > y + 9) & (np.abs(xx - x) < wide), (1 - depth) * (1 - (np.abs(xx - x) / wide) ** 2 * 0.7), 0)
        self.blend(m, "#ffd98a", power, 6)
        self.stand(art("showcase/spot.webp", 3), x, y + 10)

    def save(self, name):
        im = self.im.convert("RGB")
        im = im.quantize(255, Image.Quantize.MEDIANCUT, kmeans=4, dither=Image.Dither.NONE)
        im = im.resize((W * TIMES, H * TIMES), NEAR)
        OUT.mkdir(exist_ok=True)
        im.save(OUT / f"{name}.png", optimize=True)


# Two signs that the font draws so that they read as others when small: its 2 as an S, its & as an 8.
CLEAR = {
    "2": (".###.", "#...#", "....#", "..##.", ".#...", "#....", "#####"),
    "&": (".##..", "#..#.", "#.#..", ".#...", "#.#.#", "#..#.", ".##.#"),
}


def letters(text, face="PixelifyCT", space=3):
    """Text as cells of the font's own grid."""
    cell, up = {"PixelifyCT": (88, 1000), "VT323-Regular": (40, 1000)}[face]
    font = ImageFont.truetype(IMG.parent / f"fonts/{face}.ttf", round(up / cell * 8))
    cols = []
    for ch in text:
        if ch == " ":
            cols.append(np.zeros((13, space), bool))
            continue
        if ch in CLEAR and face == "PixelifyCT":
            a = np.zeros((13, 6), bool)
            a[2:9, :5] = [[c == "#" for c in row] for row in CLEAR[ch]]
            cols.append(a)
            continue
        im = Image.new("L", (140, 13 * 8))
        # the capitals stand on row 9 of 13, eight cells tall
        ImageDraw.Draw(im).text((8, 9 * 8), ch, font=font, fill=255, anchor="ls")
        a = np.array(im)[4::8, :] > 127
        on = np.flatnonzero(a.any(0))
        a = a[:, on[0]:on[-1] + 1]
        n = max(1, round(a.shape[1] / 8))
        a = a[:, [min(a.shape[1] - 1, int((i + 0.5) * a.shape[1] / n)) for i in range(n)]]
        cols.append(np.hstack([a, np.zeros((13, 1), bool)]))
    return np.hstack(cols)[:, :-1]


def computer(face="smile", on=True, w=46, shell="#d8cfb4", scale=1):
    """A computer that smiles. w is its width; the face grows with it."""
    lit = {"#d8cfb4": ("#fbf5de", "#a0967a")}.get(shell, ("#f4f6fb", "#8f95a6"))
    h = round(w * 0.74)
    im = Image.new("RGBA", (w, h + max(9, round(w * 0.2))))
    d = ImageDraw.Draw(im)

    def r(x, y, ww, hh, c):
        d.rectangle((x, y, x + ww - 1, y + hh - 1), fill=c)
    neck = round(w * 0.3)
    r((w - neck) // 2, h - 1, neck, im.height - h - 2, INK)
    r((w - neck) // 2 + 1, h - 1, neck - 2, im.height - h - 3, lit[1])
    foot = round(w * 0.62)
    r((w - foot) // 2, im.height - 6, foot, 6, INK)
    r((w - foot) // 2 + 1, im.height - 5, foot - 2, 4, shell)
    r((w - foot) // 2 + 1, im.height - 5, foot - 2, 1, lit[0])
    r(1, 0, w - 2, h, INK)
    r(0, 1, w, h - 2, INK)
    r(1, 1, w - 2, h - 2, shell)
    r(1, 1, w - 2, 1, lit[0])
    r(1, 1, 1, h - 2, lit[0])
    r(1, h - 2, w - 2, 1, lit[1])
    r(w - 2, 1, 1, h - 2, lit[1])
    m = max(3, w // 11)
    sx, sy, sw, sh = m, m, w - 2 * m, h - 2 * m - max(1, w // 16)
    r(sx, sy, sw, sh, INK)
    glass = LIME if on else "#1a1f4a"
    r(sx + 1, sy + 1, sw - 2, sh - 2, glass)
    if on:
        r(sx + 1, sy + 1, sw - 2, 1, "#a6ff94")
        r(sx + 1, sy + 1, 1, sh - 2, "#a6ff94")
        r(sx + 1, sy + sh - 2, sw - 2, 1, "#22c40a")
    r(w - m - 3, h - m + (0 if w < 40 else 0), 2, 1, LIME if on else "#55556a")
    u = max(1, round(w / 23))  # one step of the face
    cx, cy = w // 2, sy + sh // 2
    ex = round(sw * 0.24)
    ink = INK if on else "#7d86c4"

    def f(x, y, ww, hh, c=None):
        r(cx + x, cy + y, ww, hh, c or ink)
    ey = -round(sh * 0.26)
    left, right = -ex - u, ex
    if face == "sleep":
        f(left - u // 2, 0, 2 * u, u)
        f(right - u // 2, 0, 2 * u, u)
        return big(im, scale) if scale > 1 else im
    if face == "wink":
        f(left, ey, u, 2 * u)
        f(right - u // 2, ey + u, 2 * u, u)
    elif face == "happy":  # eyes closed with joy
        for x in (left, right):
            f(x - u, ey + u, u, u)
            f(x, ey, u, u)
            f(x + u, ey + u, u, u)
    elif face == "cool":
        f(left - u, ey, ex * 2 + 3 * u, u)
        f(left - u, ey, 3 * u, 3 * u)
        f(right - u, ey, 3 * u, 3 * u)
        f(left, ey + u, u, u, "#4b57b8")
        f(right, ey + u, u, u, "#4b57b8")
    elif face == "mask":  # as heroes wear them
        f(left - 2 * u, ey - u, right - left + 5 * u, 3 * u)
        f(left - u, ey + 2 * u, 3 * u, u)
        f(right - u, ey + 2 * u, 3 * u, u)
        for x in (left, right - u):
            f(x, ey, 2 * u, 2 * u, WHITE)
            f(x + u // 2 + 1, ey + u // 2, u, u + u // 2)
    else:
        f(left, ey, u, 2 * u)
        f(right, ey, u, 2 * u)
    my = round(sh * 0.16)
    mw = round(sw * 0.22)
    if face in ("laugh", "happy"):
        f(-mw, my, 2 * mw, u)
        f(-mw, my, 2 * mw, 2 * u)
        f(-mw + u, my + 2 * u, 2 * mw - 2 * u, u)
        f(-mw + 2 * u, my + 2 * u, 2 * mw - 4 * u, u, RED)
    else:
        f(-mw - u, my, u, u)
        f(mw, my, u, u)
        f(-mw, my + u, 2 * mw, u)
    return big(im, scale) if scale > 1 else im


def city(x, y, dark=0.0, name="showcase/city-night-large.webp"):
    s = Scene()
    s.im = art(name).crop((x, y, x + W, y + H))
    if dark:
        s.shade(dark)
    return s


def roof(s, y=186):
    s.tile(art("showcase/cornice.webp", 2), 0, y, W, H)
    s.box(0, y - 1, W, 1, INK)


def token(size):
    """The community's lime token, cut from the logo."""
    im = Image.open(IMG / "logo.webp").convert("RGBA").crop((78, 88, 202, 182))
    a = np.array(im).astype(int)
    lime = (a[..., 1] > 170) & (a[..., 0] < 130) & (a[..., 2] < 110)
    ys, xs = np.nonzero(lime)
    im = im.crop((xs.min(), ys.min(), xs.max() + 1, ys.max() + 1)).resize((size, size), Image.Resampling.BOX)
    yy, xx = np.mgrid[0:size, 0:size]
    a = np.array(im)
    a[..., 3] = np.where(np.hypot(xx - (size - 1) / 2, yy - (size - 1) / 2) <= size / 2 - 1.2, 255, 0)
    return Image.fromarray(a)


def stars(s, n, seed, bottom=90, top=0):
    r = np.random.default_rng(seed)
    for _ in range(n):
        x, y = int(r.integers(0, W)), int(r.integers(top, bottom))
        c = ["#8f98e8", WHITE, "#c9cffb"][int(r.integers(0, 3))]
        s.box(x, y, 1, 1, c)
        if r.random() < 0.12:
            s.box(x - 1, y, 3, 1, c)
            s.box(x, y - 1, 1, 3, c)


SCENES = {}


def scene(f):
    SCENES[f.__name__.replace("_", "-")] = f
    return f


@scene
def home():
    s = city(440, 246, 0.1)
    s.light(200, 120, 260, 130, "#1d2a8c", 0.35)
    roof(s, 194)
    s.glow(200, 194, 170, 12, LIME, 0.5)
    x0, y0, x1, y1 = 88, 82, 312, 194  # the sign, whose frame stands outside the middle square
    hub = (200, 46)
    places = [((38, 40), "smile", 60), ((362, 40), "happy", 60), ((112, 34), "laugh", 40), ((288, 34), "wink", 40),
              ((46, 108), "wink", 50), ((354, 108), "laugh", 50)]
    for (p, _, _), at in zip(places, (0.3, 0.3, 0.5, 0.5, 0.42, 0.42)):
        if p[1] < 40 or p[1] > 100:
            s.line([hub, p])
            s.parcel(hub, p, at)
    for a, b in (((112, 40), (38, 46)), ((288, 40), (362, 46))):  # the outer two hang on the inner two
        s.line([a, b])
        s.parcel(a, b, 0.42)
    s.box(x0 - 3, y0 - 3, x1 - x0 + 6, y1 - y0 + 3, INK)
    s.box(x0 - 2, y0 - 2, x1 - x0 + 4, y1 - y0 + 2, "#3b3150")
    s.box(x0, y0, x1 - x0, y1 - y0, "#05071f")
    s.d.rectangle((x0 + 2, y0 + 2, x1 - 3, y1 - 5), outline="#1f9c12", width=4)
    s.d.rectangle((x0 + 3, y0 + 3, x1 - 4, y1 - 6), outline=LIME, width=2)
    for (x, y), f, w in places:
        c = computer(f, w=w)
        s.put(c, x - c.width // 2, y - c.height // 2)
    logo = fit("logo.webp", 82)
    s.put(logo, 200 - logo.width // 2, 2)
    s.words("AI that runs on", 200, 88, 2)
    s.words("computers", 200, 110, 3, "#8dff7a", LIME_DARK)
    s.words("people share", 200, 147, 3)
    for n, x, h in (("bunny", 26, 60), ("critter", 66, 44), ("bear", 339, 58)):
        s.stand(fit(n + ".webp", h), x, 197)
    s.stand(cast("cat", 1), 380, 197)
    return s


def game_box(name, side, w=84):
    """A box of the showcase, seen from the left as on the pictures of our games: the cover in front, its
    side and its lid running back."""
    cover = Image.open(SHOP / f"{name}-640.webp").convert("RGBA").resize((160, 200), NEAR)
    h = w * 200 // 160
    cover = cover.resize((w, h), Image.Resampling.LANCZOS)
    deep, up = 11, 7
    im = Image.new("RGBA", (w + deep, h + up))
    d = ImageDraw.Draw(im)
    lid = tuple(round(c + (t - c) * 0.38) for c, t in zip(rgb(side), (255, 225, 160)))
    dark = tuple(round(c * 0.75) for c in rgb(side))
    for x in range(deep):  # the side, a pixel column at a time
        top = round(up * x / deep)
        foot = h - round((deep - x) * 0.9)
        d.line((x, top, x, foot + up - 1), fill=dark if x else INK)
        d.line((x, foot + up - 9, x, foot + up - 1), fill="#22c40a")
        d.point((x, foot + up - 1), fill=INK)
    for y in range(up):  # the lid
        x0 = round(deep * y / up)
        d.line((x0, y, w + x0 - 1, y), fill=lid if y else INK)
    im.paste(cover, (deep, up))
    d.rectangle((deep, h + up - 9, w + deep - 1, h + up - 1), fill=LIME)
    d.line((deep, h + up - 9, w + deep - 1, h + up - 9), fill="#a6ff94")
    d.line((deep, up, deep, h + up - 1), fill=lid)
    d.line((deep, up, w + deep - 1, up), fill=lid)
    d.line((w + deep - 1, up, w + deep - 1, h + up - 1), fill=INK)
    return im


def shop_wall(s, dark=0.0):
    s.tile(art("showcase/wall.webp", 3), 0, 0, W, H)
    if dark:
        s.shade(dark)


def cloth_book(name, side, w=62):
    """A book of the showcase: the block of its pages above, the back in cloth, and the groove of the cover."""
    h = w * 4 // 3
    cover = Image.open(SHOP / f"{name}-360.webp").convert("RGBA").resize((w, h), Image.Resampling.LANCZOS)
    deep, up = 9, 6
    im = Image.new("RGBA", (w + deep, h + up))
    d = ImageDraw.Draw(im)
    dark = tuple(round(c * 0.8) for c in rgb(side))
    for x in range(deep):  # the back, with two gold bands
        top, foot = round(up * x / deep), h - round((deep - x) * 0.9) + up - 1
        d.line((x, top, x, foot), fill=dark if x else INK)
        for y in (top + 10, foot - 12):
            d.line((x, y, x, y + 1), fill=GOLD)
        d.point((x, foot), fill=INK)
    for y in range(up):  # the pages, between two boards
        x0 = round(deep * y / up)
        d.line((x0, y, w + x0 - 1, y), fill=INK if y == 0 else side if y == up - 1 else ("#fffdf2" if y % 2 else "#d8c9a0"))
    im.paste(cover, (deep, up))
    d.line((deep + 3, up, deep + 3, h + up - 1), fill=INK)
    d.line((deep + 4, up, deep + 4, h + up - 1), fill="#8fa4d8")
    d.rectangle((deep, up, w + deep - 1, h + up - 1), outline=INK)
    return im


def gold_frame(name, at, w=78, h=82):
    """A picture of the site in a gold frame, as artwork stands on the shelf. at is the piece of it shown."""
    im = Image.new("RGBA", (w, h), INK)
    d = ImageDraw.Draw(im)
    for i, c in enumerate(("#ffe9a0", "#ffd84a", "#e8a21c", "#e8a21c", "#b87a10", "#6a4208")):
        d.rectangle((1 + i, 1 + i, w - 2 - i, h - 2 - i), outline=c)
    for x, y in ((3, 3), (w - 6, 3), (3, h - 6), (w - 6, h - 6)):
        d.rectangle((x, y, x + 2, y + 2), fill="#fff3c4")
    pw, ph = w - 18, h - 18
    d.rectangle((7, 7, w - 8, h - 8), fill="#f4efe0")
    piece = art(name, 2).crop(at).resize((pw, ph), Image.Resampling.LANCZOS)
    d.rectangle((8, 8, w - 9, h - 9), fill=INK)
    im.paste(piece, (9, 9))
    return im


@scene
def showcase():
    """The sign says what one can do there. A story and a picture stand between the games, inside the middle square."""
    s = Scene()
    shop_wall(s, 0.15)
    s.light(200, 40, 250, 110, LIME, 0.5, 7)
    board = art("showcase/board.webp", 2)
    s.tile(board, 0, 170, W, H)
    s.light(200, 210, 260, 46, INK, 0.35)
    floor = 185
    row = [(game_box("vancouver-pixels", "#241a6a", 66), 3, True), (game_box("battlehorn", "#4a1d3a", 66), 82, True),
           (cloth_book("book-echo", "#1c2f6e", 66), 163, False), (gold_frame("showcase/solnechnogorsk-evening.webp", (200, 62, 290, 158)), 241, False),
           (game_box("box-fighters", "#3a1a6a", 66), 323, True)]
    for im, x, lit in row:
        if lit:
            s.glow(x + im.width // 2 + 3, floor - 1, 50, 15, LIME, 0.95)
        else:
            s.light(x + im.width // 2, floor, 48, 12, INK, 0.7)
        s.put(im, x, floor - im.height)
    x0, y0, x1, y1 = 88, 6, 312, 83
    s.box(x0 - 3, y0 - 3, x1 - x0 + 6, y1 - y0 + 6, INK)
    s.box(x0 - 2, y0 - 2, x1 - x0 + 4, y1 - y0 + 4, "#3b3150")
    s.box(x0, y0, x1 - x0, y1 - y0, "#05071f")
    s.d.rectangle((x0 + 1, y0 + 1, x1 - 2, y1 - 2), outline="#1f9c12", width=4)
    s.d.rectangle((x0 + 2, y0 + 2, x1 - 3, y1 - 3), outline=LIME, width=2)
    s.words("Play, watch,", 200, 7, 3, WHITE, LIME_DARK, None, drop=2, space=2)
    s.words("read, make", 200, 41, 3, "#8dff7a", LIME_DARK, None, drop=2, space=2)
    s.stand(cast("cat", 1), 366, floor - 88)
    return s


@scene
def dashboard():
    s = Scene("#10123a")
    for x in range(0, W, 40):
        s.box(x, 0, 1, H, "#1a1d55")
    s.box(0, 6, W, 2, "#1a1d55")

    def screen(x, y, w, h, ground="#04102a"):
        s.box(x - 4, y - 4, w + 8, h + 8, INK)
        s.box(x - 3, y - 3, w + 6, h + 6, "#5b5f8c")
        s.box(x - 2, y - 2, w + 5, h + 5, "#2c2f5a")
        s.box(x - 1, y - 1, w + 2, h + 2, INK)
        s.box(x, y, w, h, ground)
    # left: the city, and a radar
    screen(10, 18, 74, 52)
    s.put(art("showcase/back-rooftop.webp").crop((8, 48, 82, 100)), 10, 18)
    screen(10, 86, 74, 46)
    for r in (20, 13, 6):
        s.d.ellipse((47 - r, 109 - r, 47 + r, 109 + r), outline="#1c8f0c")
    s.d.pieslice((27, 89, 67, 129), 285, 325, fill="#1fae0a")
    s.d.line((47, 109, 57, 92), fill=LIME)
    for x, y in ((38, 100), (59, 115), (44, 121)):
        s.box(x, y, 2, 2, WHITE)
    # right: a globe and a heartbeat
    screen(316, 18, 74, 52)
    for w in (21, 13, 4):
        s.d.ellipse((353 - w, 23, 353 + w, 65), outline="#2f6fd0")
    for y, w in ((33, 18), (44, 21), (55, 18)):
        s.box(353 - w, y, 2 * w + 1, 1, "#2f6fd0")
    s.d.line([(341, 33), (353, 29), (366, 38), (357, 55), (341, 33)], fill=LIME)
    for x, y in ((341, 33), (353, 29), (366, 38), (357, 55)):
        s.box(x - 2, y - 2, 5, 5, INK)
        s.box(x - 1, y - 1, 3, 3, "#a6ff94")
    screen(316, 86, 74, 46)
    s.d.line([(318, 110), (332, 110), (337, 98), (343, 122), (349, 104), (353, 110), (388, 110)], fill=YELLOW, width=2)
    # the big screen
    screen(100, 14, 200, 122, "#030a24")
    for x in range(104, 300, 12):
        for y in range(18, 134, 12):
            s.box(x, y, 1, 1, "#16305e")
    hub = (200, 100)
    ends = [((122, 84), "smile"), ((278, 84), "wink"), ((122, 118), "laugh"), ((278, 118), "happy")]
    for p, _ in ends:
        s.line([hub, p], width=2)
        s.parcel(hub, p, 0.5)
    for (x, y), f in ends:
        c = computer(f, w=28)
        s.put(c, x - 14, y - 13)
    logo = fit("logo.webp", 48)
    s.put(logo, 200 - logo.width // 2, 78)
    s.words("The network", 200, 18, 2)
    s.d.ellipse((156, 48, 170, 62), fill=RED, outline="#5a0a18")
    s.box(160, 51, 4, 3, "#ffc0c8")
    s.words("live", 212, 38, 3, LIME, LIME_DARK)
    # the desk and who works there
    s.light(200, 150, 220, 60, "#39ff14", 0.18)
    for who, x, fr in (("raccoon", 132, 1), ("robot", 200, 1), ("wizard", 268, 1), ("bear", 60, 1), ("bunny", 340, 1)):
        s.stand(cast(who, fr), x, 190)
    s.box(0, 174, W, 36, INK)
    s.box(0, 175, W, 3, "#8f95c6")
    s.box(0, 178, W, 32, "#2c2f5a")
    s.box(0, 186, W, 1, "#5b5f8c")
    r = np.random.default_rng(4)
    for i in range(0, W, 9):
        s.box(i + 3, 190, 4, 3, [LIME, YELLOW, RED, "#4b8cff", "#1a1d55"][int(r.integers(0, 5))])
        s.box(i + 3, 198, 4, 3, [LIME, "#4b8cff", "#1a1d55", "#1a1d55"][int(r.integers(0, 4))])
    for x in (100, 200, 300):
        s.bevel(x - 24, 180, 48, 8, "#d8cfb4")
        for k in range(10):
            s.box(x - 20 + k * 4, 183, 3, 2, "#a0967a")
    return s


def bubble(s, x, y, w, h, c, tail=None):
    s.box(x + 2, y, w - 4, h, INK)
    s.box(x, y + 2, w, h - 4, INK)
    s.box(x + 1, y + 1, w - 2, h - 2, INK)
    s.box(x + 3, y + 1, w - 6, h - 2, c)
    s.box(x + 1, y + 3, w - 2, h - 6, c)
    s.box(x + 2, y + 2, w - 4, h - 4, c)
    if tail:
        tx, side = tail
        for i in range(9):
            s.box(tx + (i * side if side < 0 else 0) + (0 if side > 0 else 0), y + h - 2 + i, 12 - i, 1, INK)
        for i in range(8):
            s.box(tx + 1 + (i * side if side < 0 else 0), y + h - 2 + i, 10 - i, 1, c)


def chat(name, frame=0):
    """A picture of the messenger's own (web/chat/img), and of one of its characters the frame."""
    im = Image.open(IMG.parent / "chat/img" / name).convert("RGBA")
    if name.startswith("cast-"):
        im = im.crop((frame * 96, 0, frame * 96 + 96, 84))
        im = im.crop(im.getbbox())
    return im


@scene
def messenger():
    """The house at night: each assistant is at home behind a window, and a lime line runs from there to the chat."""
    s = Scene("#251322")
    s.tile(art("showcase/brick.webp"), 0, 0, W, H)
    s.shade(0.2)
    s.tile(art("showcase/cornice.webp", 2), 0, 0, W, 24)
    # four windows, each a piece of a room with whoever lives there
    homes = ((6, 34, "engineering", cast("bear"), 60), (6, 122, "coding", chat("cast-lime.webp"), 80),
             (318, 34, "research", cast("wizard"), 60), (318, 122, "common", cast("robot"), 150))
    for x, y, room, who, left in homes:
        s.light(x + 38, y + 30, 64, 52, "#ffbe6e", 0.6)
        side = x + 76 if x < 200 else x
        s.line([(side, y + 30), (200, y + 30)])
        s.box(x, y, 76, 72, INK)
        s.box(x + 1, y + 1, 74, 70, "#6a5a80")
        s.box(x + 3, y + 3, 70, 66, INK)
        s.put(chat(f"room-{room}.webp").crop((left, 78, left + 68, 140)), x + 4, y + 4)
        k = min(1, 56 / who.height)
        s.stand(who.resize((round(who.width * k), round(who.height * k)), NEAR) if k < 1 else who, x + 38, y + 64)
        s.box(x + 37, y + 1, 2, 6, "#6a5a80")
        s.bevel(x - 2, y + 70, 80, 5, "#6a5a80")
    # the chat, in the room of the one who is asked
    s.window(94, 16, 212, 184, "Messenger")
    s.bevel(100, 36, 200, 158, "#0a1550", True)
    s.put(chat("room-creative.webp").resize((468, 182), NEAR).crop((40, 26, 238, 182)), 101, 37)
    s.shade_box(101, 37, 198, 156, 0.28)
    bunny = cast("bunny")
    s.light(136, 150, 60, 60, "#ffd98a", 0.4)
    s.stand(big(bunny) if bunny.height < 50 else bunny, 138, 186)
    bubble(s, 107, 41, 186, 66, WHITE, (142, -1))
    s.words("Ask", 200, 40, 3, NAVY, None, None)
    s.words("public AI", 201, 69, 3, NAVY, None, None)
    bubble(s, 236, 116, 56, 28, LIME)
    for i in range(3):
        s.box(250 + i * 10, 127, 6, 6, INK)
    s.bevel(188, 160, 106, 26, WHITE, True)
    s.box(194, 166, 2, 14, INK)
    s.bevel(252, 162, 40, 22, LIME)
    s.d.polygon([(266, 167), (266, 179), (278, 173)], fill=INK)
    return s


def medal(s, name, x, y, ring, k=1, r=24):
    """An icon of the badges on a round medal with ribbons."""
    for dx, c in ((-9, "#c22b52"), (9, "#2a5bd8")):
        s.d.polygon([(x + dx - 7, y + 10), (x + dx + 7, y + 10), (x + dx + 7 + dx // 3, y + r + 14), (x + dx + dx // 3, y + r + 8),
                     (x + dx - 7 + dx // 3, y + r + 14)], fill=c, outline=INK)
    s.d.ellipse((x - r, y - r, x + r, y + r), fill=INK)
    s.d.ellipse((x - r + 1, y - r + 1, x + r - 1, y + r - 1), fill=ring)
    s.d.arc((x - r + 2, y - r + 2, x + r - 2, y + r - 2), 150, 300, fill=WHITE)
    s.d.ellipse((x - r + 4, y - r + 4, x + r - 4, y + r - 4), fill="#0b1560", outline=INK)
    icon = art(f"icons/{name}.webp", 8)
    icon = big(icon, k) if k > 1 else icon
    s.put(icon, x - icon.width // 2, y - icon.height // 2)


@scene
def badges():
    s = Scene("#3a2012")
    board = art("showcase/board.webp", 2)
    s.tile(board, 0, 0, W, H)
    s.shade(0.35, "#2a1208")
    s.box(10, 8, 380, 194, INK)
    s.box(12, 10, 376, 190, "#e0b070")
    s.box(14, 12, 374, 188, "#6a3a18")
    s.box(18, 16, 364, 178, INK)
    s.box(20, 18, 360, 174, "#101a6a")
    for y in range(18, 192, 4):
        for x in range(20 + (y // 4 % 2) * 2, 380, 4):
            s.box(x, y, 1, 1, "#17238a")
    for x in (72, 200, 328):
        s.lamp(x, 18, 130, 60, 0.42)
    s.light(200, 88, 90, 80, "#ffd98a", 0.35)
    laurel = fit("icons/laurel.webp", 112)
    s.put(laurel, 200 - laurel.width // 2, 28)
    medal(s, "lightning-bolt", 200, 76, YELLOW, 2, 31)
    for n, x, y, c in (("heartbeat-monitor", 62, 66, "#c0c0c0"), ("seedling", 116, 98, "#e8a21c"), ("shield-check", 284, 98, "#c0c0c0"),
                       ("people-star", 338, 66, "#e8a21c")):
        medal(s, n, x, y, c)
    s.bevel(86, 146, 228, 42, GOLD)
    s.box(88, 148, 224, 38, "#f4c65a")
    for x, y in ((92, 152), (306, 152), (92, 180), (306, 180)):
        s.box(x, y, 3, 3, "#8a5a10")
    s.words("Earn a badge", 200, 149, 3, "#3a1c08", "#ffe9a8", None, drop=1)
    # the light on the glass
    yy, xx = np.mgrid[0:H, 0:W]
    glass = (((xx + yy) % 230 < 14) | ((xx + yy) % 230 > 222)) & (xx > 20) & (xx < 379) & (yy > 18) & (yy < 142)
    s.blend(glass * 0.6, WHITE, 0.16, 5)
    return s


def rays(s, x, y, n, a, b, bottom):
    yy, xx = np.mgrid[0:H, 0:W]
    ang = np.arctan2(yy - y, xx - x)
    part = np.floor((ang / (2 * np.pi) + 0.5) * n * 2) % 2 == 0
    im = np.array(s.im)
    im[(yy < bottom) & part] = (*rgb(a), 255)
    im[(yy < bottom) & ~part] = (*rgb(b), 255)
    s.im = Image.fromarray(im)


@scene
def leaderboard():
    s = Scene("#1a0b3a")
    rays(s, 200, 120, 14, "#2a1260", "#3b1a80", H)
    s.light(200, 110, 170, 110, "#ff5ac8", 0.45)
    for x, c in ((0, "#0a0a2e"), (376, "#0a0a2e")):
        s.box(x, 0, 24, H, c)
        for y in range(6, H, 14):
            on = (y // 14) % 2
            s.box(x + 9, y, 6, 6, YELLOW if on else "#ff5ac8")
            s.box(x + 10, y + 1, 2, 2, WHITE)
    s.box(80, 6, 240, 46, INK)
    s.d.rectangle((82, 8, 317, 49), outline=YELLOW, width=2)
    s.words("Leaderboard", 200, 11, 3, [WHITE, "#fff0a0", YELLOW, "#ffb02e", "#ff7a2e"], "#8a1a5a", INK)
    for x, y, w, n, c, li in ((123, 162, 74, "2", "#8f95c6", "#c9cffb"), (277, 172, 74, "3", "#b0662a", "#e8a060"), (200, 146, 80, "1", "#e8a21c", "#ffe08a")):
        s.box(x - w // 2 - 1, y - 1, w + 2, H, INK)
        s.box(x - w // 2, y, w, H, c)
        s.box(x - w // 2, y, w, 4, li)
        s.words(n, x, y + 1, 3, INK, None, None)
    for x, y, f, w in ((125, 162, "smile", 58), (275, 172, "wink", 58), (200, 146, "happy", 74)):
        s.stand(computer(f, w=w), x, y)
    # the crown
    cx, cy = 200, 61
    s.d.polygon([(cx - 16, cy + 14), (cx - 18, cy), (cx - 9, cy + 6), (cx, cy - 5), (cx + 9, cy + 6), (cx + 18, cy), (cx + 16, cy + 14)], fill=YELLOW, outline=INK)
    s.box(cx - 14, cy + 10, 29, 2, GOLD)
    for dx in (-9, 0, 9):
        s.box(cx + dx - 1, cy + 6, 3, 3, RED if dx else LIME)
    r = np.random.default_rng(11)
    for _ in range(70):
        x, y = int(r.integers(28, 370)), int(r.integers(54, 150))
        if 150 < x < 250 and y > 60 or 76 < x < 324 and y > 96:
            continue
        s.box(x, y, int(r.integers(2, 4)), int(r.integers(2, 4)), [LIME, YELLOW, "#ff5ac8", "#6fd0ff", WHITE][int(r.integers(0, 5))])
    return s


def cape(s, x, top, w, colour, dark, light, way=1):
    """A cape behind a computer whose middle is x and whose top edge is top. The wind lifts it on one side."""
    def at(points):
        return [(round(x + way * w * a), round(top + w * b)) for a, b in points]
    hem = [(1.0, 0.62), (0.86, 0.78), (0.74, 0.72), (0.62, 0.9), (0.46, 0.84), (0.3, 0.95), (-0.3, 0.95), (-0.44, 0.86), (-0.56, 0.93), (-0.66, 0.84), (-0.8, 0.88)]
    edge = at([(-0.4, -0.04), (0.4, -0.04), (0.56, 0.12), (0.74, 0.3), (0.94, 0.4), (1.12, 0.4)] + hem + [(-0.64, 0.5), (-0.55, 0.16)])
    s.d.polygon(edge, fill=colour)
    for a, b, c in (((0.5, 0.14), (0.68, 0.46), (0.8, 0.72)), ((0.5, 0.4), (0.56, 0.66), (0.54, 0.84)), ((-0.52, 0.2), (-0.56, 0.6), (-0.66, 0.82))):
        s.d.line(at([a, b, c]), fill=dark, width=3)
    s.d.line(at([(0.56, 0.18), (0.76, 0.42), (0.98, 0.5)]), fill=light, width=2)
    s.d.line(edge + edge[:1], fill=INK, width=2)


def arms(s, x, top, w, shell="#d8cfb4"):
    """Hands on hips."""
    for way in (-1, 1):
        p = [(x + way * round(w * 0.5), top + round(w * 0.36)), (x + way * round(w * 0.7), top + round(w * 0.58)), (x + way * round(w * 0.44), top + round(w * 0.76))]
        s.d.line(p, fill=INK, width=9, joint="curve")
        s.d.line(p, fill=shell, width=5, joint="curve")
        hx, hy = p[2]
        s.box(hx - 5, hy - 5, 11, 11, INK)
        s.box(hx - 4, hy - 4, 9, 9, WHITE)
        s.box(hx - 4, hy + 2, 9, 3, "#b9c0e0")


@scene
def heroes():
    s = city(420, 192, 0.12)
    # the signal
    yy, xx = np.mgrid[0:H, 0:W]
    t = np.clip((200 - yy) / 165, 0, 1)
    mid = 330 + (200 - 330) * t
    beam = np.where((np.abs(xx - mid) < 4 + 32 * t) & (yy > 34), 0.75 - 0.4 * t, 0)
    s.blend(beam, LIME, 0.6, 6)
    s.light(200, 38, 80, 52, LIME, 0.55)
    s.d.ellipse((160, 3, 240, 69), fill="#7dff5e")
    s.d.ellipse((163, 6, 237, 66), fill="#d8ffc8")
    s.put(token(52), 174, 10)
    s.words("Meet the heroes", 200, 72, 2)
    s.tile(art("showcase/cornice.webp", 2), 0, 186, W, H)
    for x, w, f, c, dk, li, way in ((76, 56, "smile", "#e8364f", "#96142e", "#ff8a96", -1), (324, 56, "mask", "#3f6fff", "#1a37a8", "#8fb0ff", 1),
                                     (200, 74, "mask", "#e8364f", "#96142e", "#ff8a96", 1)):
        im = computer(f, w=w)
        top = 188 - im.height
        cape(s, x, top, w, c, dk, li, way)
        arms(s, x, top, w)
        s.stand(im, x, 188)
    return s


def stones(s, y0, y1, seed=5):
    r = np.random.default_rng(seed)
    s.box(0, y0, W, y1 - y0, "#1a1a3c")
    for j, y in enumerate(range(y0, y1, 14)):
        x = -int(r.integers(0, 20))
        while x < W:
            w = int(r.integers(20, 38))
            c = ["#3a3a66", "#40406e", "#353560", "#464676"][int(r.integers(0, 4))]
            s.box(x, y, w - 1, 13, c)
            s.box(x, y, w - 1, 1, "#5a5a8c")
            s.box(x, y + 12, w - 1, 1, "#2a2a50")
            x += w


@scene
def security():
    s = Scene()
    stones(s, 0, 196)
    s.box(0, 196, W, 14, "#24243f")
    s.box(0, 196, W, 2, "#6a6a98")
    s.shade(0.18)
    for x in (142, 258):
        s.light(x, 100, 90, 90, "#ff9a3c", 0.6)
    s.light(200, 140, 90, 90, "#ffd98a", 0.35)
    door = big(cast("door", 1))
    s.stand(door, 200, 202)
    for x in (142, 258):
        s.box(x - 2, 104, 5, 22, INK)
        s.box(x - 1, 105, 3, 20, "#8a5a2a")
        s.d.polygon([(x - 6, 104), (x + 6, 104), (x + 4, 94), (x + 1, 84), (x - 3, 93)], fill="#ff7a1e")
        s.d.polygon([(x - 3, 103), (x + 4, 103), (x + 1, 92)], fill=YELLOW)
    s.stand(big(cast("knight", 1)), 100, 204)
    s.stand(big(cast("knight", 1, True)), 300, 204)
    s.words("Security", 200, 8, 3)
    s.words("and privacy", 200, 44, 2, CREAM)
    return s


def gift_hands(size):
    """The hands and the heart of the Donate button, cut from its ground."""
    from collections import deque
    im = Image.open(IMG / "donate/donate-button-880.png").convert("RGBA").crop((50, 44, 308, 238))
    im = im.resize((round(im.width * size / im.height), size), Image.Resampling.BOX)
    a = np.array(im).astype(int)
    r, g, b = a[..., 0], a[..., 1], a[..., 2]
    ground = (b > r + 30) & (b > g + 50) & (b > 60)
    h, w = ground.shape
    out = np.zeros((h, w), bool)
    q = deque((y, x) for y in range(h) for x in range(w) if (y == 0 or x in (0, w - 1)) and ground[y, x])
    for y, x in q:
        out[y, x] = True
    while q:
        y, x = q.popleft()
        for dy, dx in ((1, 0), (-1, 0), (0, 1), (0, -1)):
            ny, nx = y + dy, x + dx
            if 0 <= ny < h and 0 <= nx < w and ground[ny, nx] and not out[ny, nx]:
                out[ny, nx] = True
                q.append((ny, nx))
    # what is left in small pieces at the edge is the button's, and the stars are drawn anew
    left, seen = ~out, np.zeros((h, w), bool)
    for y0, x0 in zip(*np.nonzero(left)):
        if seen[y0, x0]:
            continue
        seen[y0, x0], piece, q = True, [(y0, x0)], deque([(y0, x0)])
        while q:
            y, x = q.popleft()
            for ny in range(max(0, y - 1), min(h, y + 2)):
                for nx in range(max(0, x - 1), min(w, x + 2)):
                    if left[ny, nx] and not seen[ny, nx]:
                        seen[ny, nx] = True
                        piece.append((ny, nx))
                        q.append((ny, nx))
        if len(piece) < 400:
            ys, xs = zip(*piece)
            gold = np.median([a[p][0] - a[p][2] for p in piece]) > 90
            if not (gold and len(piece) > 20) or min(xs) > w * 0.9:
                out[ys, xs] = True
    a[..., 3] = np.where(out, 0, 255)
    return Image.fromarray(a.astype(np.uint8))


@scene
def donate():
    s = city(446, 250, 0.25)
    s.light(200, 62, 170, 100, "#b03aff", 0.6)
    s.light(200, 56, 90, 60, "#ff7ad8", 0.5)
    for x, y, r in ((112, 22, 5), (290, 26, 6), (92, 60, 4), (310, 66, 4), (60, 30, 3), (344, 40, 3), (128, 6, 2), (270, 8, 2)):
        s.d.polygon([(x - r, y), (x - 1, y - 1), (x, y - r), (x + 1, y - 1), (x + r, y), (x + 1, y + 1), (x, y + r), (x - 1, y + 1)], fill=WHITE)
    hands = gift_hands(114)
    hands.paste((0, 0, 0, 0), (hands.width - 9, 98, hands.width, hands.height))
    s.put(hands, 200 - hands.width // 2, 6)
    for x in (173, 202):  # the sleeves, whose blue went with the ground
        s.box(x, 105, 26, 14, INK)
        s.box(x + 2, 107, 22, 10, "#2f7be8")
        s.box(x + 2, 107, 22, 3, "#8fd6ff")
        s.box(x + 2, 115, 22, 2, "#1a4fae")
    s.blend(np.clip((np.mgrid[0:H, 0:W][0] - 104) / 40, 0, 1), INK, 0.7, 6)
    s.words("Support", 200, 124, 3, WHITE, "#19b4ff", "#060a4a")
    s.words("public AI", 200, 162, 3, WHITE, "#19b4ff", "#060a4a")
    return s


def taskbar(s, y=190, name="BrowserNode", icon=None):
    """The bar at the foot of the site's desktop, with its Start button and one open window."""
    s.box(0, y, W, H - y, GREY)
    s.box(0, y, W, 1, INK)
    s.box(0, y + 1, W, 1, WHITE)
    s.bevel(3, y + 3, 56, H - y - 5)
    logo = fit("logo.webp", 13)
    s.put(logo, 6, y + 4)
    s.words("Start", 21, y + 5, 1, INK, None, None, centre=False)
    s.bevel(66, y + 3, 100, H - y - 5, WHITE, True)
    s.put(icon or logo, 70, y + 4)
    s.words(name, 86, y + 5, 1, INK, None, None, centre=False)
    s.bevel(W - 52, y + 3, 49, H - y - 5, GREY, True)
    for i in range(4):  # what stays awake
        s.box(W - 46 + i * 10, y + 6, 8, 7, INK)
        s.box(W - 45 + i * 10, y + 7, 6, 5, LIME)
        s.box(W - 44 + i * 10, y + 14, 4, 1, INK)


@scene
def browser_node():
    s = city(690, 190, 0.05)
    s.light(200, 110, 250, 140, "#2a3aa8", 0.4)
    s.window(66, 4, 268, 180, "")
    s.box(70, 7, 96, 14, GREY)
    s.box(70, 7, 96, 1, WHITE)
    s.box(166, 7, 1, 13, INK)
    s.put(fit("logo.webp", 13), 73, 8)
    s.words("BrowserNode", 88, 9, 1, INK, None, None, centre=False)
    s.box(70, 21, 260, 14, GREY)
    s.bevel(74, 22, 252, 13, WHITE, True)
    s.words("communitytokens.org/browser-node", 80, 24, 1, INK, None, None, centre=False)
    s.bevel(70, 37, 260, 143, NIGHT, True)
    view = s.im.copy()
    # a room at night, lit by one lamp and the computer that works in it
    s.box(71, 38, 258, 141, "#1b2470")
    for y in range(44, 160, 14):
        for x in range(76 + (y // 14 % 2) * 9, 329, 18):
            s.box(x - 1, y, 3, 1, "#2a369a")
            s.box(x, y - 1, 1, 3, "#2a369a")
    s.box(71, 160, 258, 2, INK)
    s.tile(art("showcase/board.webp", 2), 71, 162, 329, 179)
    s.light(200, 150, 130, 74, "#ffd98a", 0.5, 6)
    s.light(200, 136, 74, 52, LIME, 0.4, 5)
    for x, side in ((78, 0), (270, 1)):  # shelves with books
        r = np.random.default_rng(3 + side)
        for y in (134, 158):
            s.box(x, y, 52, 4, INK)
            s.box(x + 1, y + 1, 50, 2, "#a0602c")
            at = x + 3
            while at < x + 46:
                w, h = int(r.integers(3, 6)), int(r.integers(12, 18))
                if r.random() < 0.85:
                    s.box(at, y - h, w + 1, h, INK)
                    s.box(at + 1, y - h + 1, w - 1, h - 1, ["#d8213b", "#3f8f4a", "#e8a21c", "#3f6fff", "#b86ad8", "#d8cfb4"][int(r.integers(0, 6))])
                    s.box(at + 1, y - h + 4, w - 1, 1, WHITE)
                at += w + 1
    s.words("AI in a", 200, 39, 3)
    s.words("browser tab", 200, 72, 3, "#8dff7a", LIME_DARK)
    s.stand(computer("happy", w=68), 200, 174)
    for box in ((0, 0, 71, H), (329, 0, W, H), (0, 0, W, 38), (0, 179, W, H)):
        s.im.paste(view.crop(box), box[:2])
    taskbar(s)
    s.stand(fit("bunny.webp", 74), 33, 191)
    s.stand(fit("bear.webp", 72), 367, 191)
    return s


@scene
def sysop():
    s = city(500, 300, 0.12)
    for x in (0, 98, 302, 394):  # the wide window behind the desk
        s.box(x, 0, 6, 122, INK)
        s.box(x + 1, 0, 4, 122, "#57301a")
    s.box(0, 118, W, 92, INK)
    s.box(0, 119, W, 4, "#784724")
    s.tile(art("showcase/desk-wall.webp"), 0, 124, W, 176)
    s.light(48, 126, 120, 80, "#ffd98a", 0.75, 7)
    s.tile(art("showcase/desk-top.webp"), 0, 166, W, H)
    s.light(48, 172, 110, 26, "#fff0ae", 0.45, 6)
    s.stand(big(art("showcase/desk-lamp.webp")).resize((96, 93), NEAR), 50, 174)
    s.stand(art("showcase/desk-rack.webp"), 354, 172)
    s.stand(big(art("showcase/desk-bell.webp")), 338, 180)
    s.box(158, 158, 84, 16, INK)
    s.box(160, 158, 80, 14, "#a0967a")
    s.box(93, 14, 214, 146, INK)  # the terminal
    s.box(95, 16, 210, 142, "#d8cfb4")
    s.box(95, 16, 210, 2, "#fbf5de")
    s.box(95, 156, 210, 2, "#a0967a")
    s.box(285, 150, 10, 4, INK)
    s.box(286, 151, 8, 2, LIME)
    s.box(101, 22, 198, 125, INK)
    s.box(103, 24, 194, 121, "#02041c")
    for y in range(25, 145, 3):
        s.box(103, y, 194, 1, "#06112a")
    s.light(200, 84, 120, 70, LIME, 0.16)
    s.words("Message", 200, 27, 3, WHITE, LIME_DARK, None)
    s.words("the Sysop", 200, 66, 3, WHITE, LIME_DARK, None)
    s.words("our human team", 200, 112, 2, YELLOW, None, None, drop=0)
    s.stand(cast("cat", 1), 352, 88)
    return s


@scene
def faq():
    """The booth of questions: its sign on two poles, and the five keepers under the awning."""
    s = city(560, 150, 0.2)
    s.light(200, 40, 230, 90, LIME, 0.3, 7)
    s.box(12, 100, 376, 110, INK)
    s.box(14, 100, 372, 110, "#2c150c")
    keepers = (("new", "bunny"), ("careful", "bear"), ("share", "step-share"), ("makers", "critter"), ("code", "wizard"))
    for i, (stand, who) in enumerate(keepers):
        x = 17 + i * 74
        s.put(art(f"faq/stand-{stand}.webp").crop((29, 4, 99, 88)), x, 104)
        s.stand(fit(who + ".webp", 66), x + 35, 187)
        s.box(x, 187, 70, 4, LIME if i == 0 else "#c98a3f")
        s.box(x, 191, 70, 1, INK)
    s.tile(art("showcase/desk-front.webp"), 14, 193, 386, H)
    s.box(12, 192, 376, 1, INK)
    for x in (110, 282):
        s.box(x, 80, 8, 22, INK)
        s.box(x + 2, 80, 4, 22, "#6d6088")
    s.tile(art("showcase/awning.webp", 2), 4, 92, 396, 122)
    s.box(80, 4, 240, 82, INK)
    s.box(82, 6, 236, 78, "#3b3150")
    s.box(84, 8, 232, 74, "#05071f")
    s.d.rectangle((85, 9, 314, 80), outline="#1f9c12", width=4)
    s.d.rectangle((86, 10, 313, 79), outline=LIME, width=2)
    s.words("Questions?", 200, 11, 3, WHITE, LIME_DARK, None, drop=2, space=2)
    s.words("Short answers", 200, 50, 2, "#8dff7a", LIME_DARK, None, drop=1)
    s.stand(cast("cat", 1), 356, 95)
    return s


def green_screen():
    """web/img/bbs/icon.svg, 14 by 13: a computer with a green prompt on its screen."""
    im = Image.new("RGBA", (14, 13))
    d = ImageDraw.Draw(im)
    for x, y, w, h, c in ((0, 0, 14, 11, INK), (1, 11, 12, 2, INK), (1, 1, 12, 9, "#efe9d2"), (12, 2, 1, 8, "#b9ae8c"), (2, 9, 11, 1, "#b9ae8c"),
                          (2, 12, 10, 1, "#d8cfb4"), (2, 2, 10, 6, "#021006"), (3, 3, 1, 1, LIME), (4, 4, 1, 1, LIME), (3, 5, 1, 1, LIME), (6, 5, 3, 1, LIME)):
        d.rectangle((x, y, x + w - 1, y + h - 1), fill=c)
    return im


@scene
def bbs():
    """The green screen in its window, with the view that BBS.EXE has at its head (tools/art/bbs.py)."""
    s = city(690, 190, 0.1)
    s.light(200, 96, 250, 130, LIME, 0.3, 7)
    icon = green_screen()
    s.window(58, 5, 284, 178, "BBS.EXE", icon=icon)
    s.box(62, 22, 276, 157, INK)
    s.box(64, 24, 272, 153, "#03140a")
    s.light(200, 120, 170, 70, "#0a5a16", 0.5, 7)
    s.put(art("bbs/view.webp").crop((500, 34, 772, 110)), 64, 24)
    s.words("Call our BBS", 200, 40, 3, "#e6ffe0", LIME_DARK, INK, space=2)
    for i, (key, name) in enumerate((("A", "Ask the AI"), ("G", "Play a game"), ("J", "Join in"))):
        y = 100 + i * 24
        s.words(f"[{key}]", 100, y, 2, LIME, None, None, centre=False)
        s.words(name, 142, y, 2, "#c9ffc0", None, None, centre=False)
    s.box(234, 150, 10, 16, LIME)
    for y in range(25, 177, 3):  # the lines of the tube
        s.shade_box(64, y, 272, 1, 0.3, INK)
    taskbar(s, name="BBS.EXE", icon=icon)
    return s


@scene
def any_page():
    s = city(560, 200, 0.15)
    s.light(200, 60, 200, 90, "#ffd98a", 0.25)
    s.tile(art("showcase/cornice.webp", 2), 0, 186, W, H)
    for x in (112, 284):
        s.box(x, 80, 8, 108, INK)
        s.box(x + 1, 80, 6, 108, "#6a3a18")
    board = art("showcase/board.webp", 2)
    s.box(88, 10, 224, 84, INK)
    s.tile(board, 90, 12, 310, 50)
    s.tile(board, 90, 50, 310, 92)
    s.words("Community", 200, 14, 3, CREAM, "#3a1c08", "#3a1c08")
    s.words("Tokens", 200, 50, 3, "#b8ff9e", "#1a4a08", "#3a1c08")
    logo = fit("logo.webp", 88)
    s.put(logo, 200 - logo.width // 2, 188 - logo.height)
    for n, x, h in (("bunny", 128, 76), ("bear", 274, 74), ("critter", 60, 70), ("wizard", 346, 84)):
        s.stand(fit(n + ".webp", h), x, 189)
    return s


def main(names):
    for name in names or SCENES:
        SCENES[name]().save(name)
        print(name, (OUT / f"{name}.png").stat().st_size)


if __name__ == "__main__":
    main(sys.argv[1:])
