#!/usr/bin/env python3
"""Draws the pictures of the README from the site's own art and from screenshots of the live games.

    python3 docs/art/readme/draw.py docs/img                 # the banner and the three ways on
    python3 docs/art/readme/draw.py docs/img SHOTS           # and the shelf, from the screenshots in SHOTS
    python3 docs/art/readme/draw.py --profile DIR SHOTS      # a smaller set for a page of its own

README.md in this folder names each screenshot and says how it was taken. The canvas, the letters, the
smiling computers and the boxes come from tools/art/page_previews.py. The film needs img2webp.
"""
import json
import subprocess
import sys
import tempfile
from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tools/art"))
import page_previews as site  # noqa: E402

from page_previews import COBALT, GREY, INK, LIME, LIME_DARK, NAVY, NEAR, Scene, cast, computer, fit  # noqa: E402

NIGHT = ROOT / "web/img/showcase/city-night.webp"
SIGN = "#05071f"


def canvas(w, h, ground=INK):
    """An empty picture of w by h pixels. The site's scenes take their size from two names in their module."""
    site.W, site.H = w, h
    return Scene(ground)


def save(im, out, times=2, **how):
    im = im.convert("RGB").resize((im.width * times, im.height * times), NEAR)
    im.save(out, method=6, **(how or {"lossless": True, "quality": 100}))
    print(out, im.size, out.stat().st_size)


def sign(s, x, y, w, h):
    s.box(x - 4, y - 4, w + 8, h + 8, INK)
    s.box(x - 3, y - 3, w + 6, h + 6, "#3b3150")
    s.box(x, y, w, h, SIGN)
    s.d.rectangle((x + 2, y + 2, x + w - 3, y + h - 3), outline="#1f9c12", width=4)
    s.d.rectangle((x + 3, y + 3, x + w - 4, y + h - 4), outline=LIME, width=2)


def city(s, x, y):
    s.im.paste(Image.open(NIGHT).convert("RGBA").crop((x, y, x + site.W, y + site.H)), (0, 0))


def street(s, floor, computers, people):
    """Computers with their cable, and the cast of the city, on the edge of a roof."""
    s.tile(site.art("showcase/cornice.webp", 2), 0, floor, site.W, site.H)
    s.box(0, floor - 1, site.W, 1, INK)
    s.glow(site.W // 2, floor, site.W // 2, 14, LIME, 0.5)
    for x, face, size, _ in computers:
        s.stand(computer(face, w=size), x, floor + 3)
    for who, x, flip in people:
        s.stand(fit(who + ".webp", 62) if who == "critter" else cast(who, 0, flip), x, floor + 3)


def cables(s, computers, foot, floor):
    """A lime line from the sign to each computer, and the parcel on its way there."""
    for x, _, size, at in computers:
        top = floor + 3 - size
        s.line([(x, foot), (x, top)])
        s.parcel((x, foot), (x, top), at)


def banner(out):
    s = canvas(640, 282)
    city(s, 170, 112)
    s.light(320, 80, 420, 120, "#1d2a8c", 0.3)
    computers = [(152, "smile", 56, 0.35), (320, "happy", 66, 0.6), (488, "wink", 56, 0.45)]
    cables(s, computers, 116, 262)
    sign(s, 62, 12, 516, 106)
    s.words("Community Tokens", 320, 26, 5)
    s.words("AI that runs on computers people share", 320, 84, 2, "#8dff7a", LIME_DARK)
    street(s, 262, computers, [("wizard", 34, False), ("bunny", 96, False), ("ghost", 208, False), ("critter", 258, False),
                               ("cat", 384, False), ("bear", 432, False), ("robot", 548, False), ("dragon", 604, False)])
    save(s.im, out / "banner.webp", lossless=False, quality=82)
    s = canvas(360, 316)
    city(s, 330, 118)
    s.light(180, 90, 260, 140, "#1d2a8c", 0.3)
    computers = [(110, "smile", 52, 0.4), (250, "happy", 52, 0.6)]
    cables(s, computers, 180, 298)
    sign(s, 14, 10, 332, 172)
    s.words("Community", 180, 18, 5)
    s.words("Tokens", 180, 72, 5)
    s.words("AI that runs on", 180, 130, 2, "#8dff7a", LIME_DARK)
    s.words("computers people share", 180, 152, 2, "#8dff7a", LIME_DARK)
    street(s, 298, computers, [("wizard", 40, False), ("bunny", 180, False), ("bear", 320, False)])
    save(s.im, out / "banner-phone.webp", lossless=False, quality=82)


def key(out, name, lines, icon, lime=False):
    """One of the three ways on: a wide button of 1998 with its picture over its words."""
    s = canvas(248, 150)
    face = LIME if lime else GREY
    s.box(0, 0, 248, 150, INK)
    s.box(2, 2, 244, 146, "#1c8f0c" if lime else "#7a7a86")
    s.box(2, 2, 241, 143, "#d6ffcc" if lime else "#ffffff")
    s.box(5, 5, 238, 140, face)
    s.stand(icon, 124, 70)
    for i, words in enumerate(lines):
        s.words(words, 124, (72 if len(lines) > 1 else 88) + i * 33, 3, INK, None, None)
    save(s.im, out / f"{name}.webp")


def ways(out):
    key(out, "way-try", ["Try it"], computer("laugh", w=62), lime=True)
    key(out, "way-share", ["Share your", "computer"], computer("happy", w=62))
    key(out, "way-build", ["Build with it"], fit("step-key.webp", 60))


LINES = {  # the words beside each box, in lines that fit
    "vancouver-pixels": ["Follow AI characters", "through a living city."],
    "solnechnogorsk-pixels": ["Visit a Russian town,", "with English below."],
    "battlehorn": ["Lead a medieval battle", "by horn."],
    "box-fighters": ["Pick two computers.", "Their AI fights it out."],
    "bear-bunny-lizard": ["Watch a story", "that does not end."],
    "project-picket": ["You command.", "AI flies the drones."],
    "wisdom-orb": ["Talk, and it listens."],
    "first-light": ["Watch a sunrise,", "drawn live."],
}
ENTRIES = {e["name"]: e for e in json.loads((ROOT / "web/entries.json").read_text())}
GAMES = {n: (ENTRIES[n]["title"], ENTRIES[n]["side"], lines) for n, lines in LINES.items()}  # title and colour as on the site


def frame(shot, name, title, side, lines):
    """A window that shows a game, with its box at the foot and its line beside it. Drawn at the size it has."""
    w, h, bar, foot, edge = 748, 414, 42, 130, 6
    s = canvas(w, h + bar + foot + edge)
    s.box(0, 0, w, site.H, INK)
    s.box(2, 2, w - 4, site.H - 4, "#7a7a86")
    s.box(2, 2, w - 6, site.H - 6, "#ffffff")
    s.box(4, 4, w - 8, site.H - 8, GREY)
    for i in range(w - 12):
        t = int(i / (w - 12) * 12) / 12
        s.box(6 + i, 6, 1, bar - 8, tuple(round(a + (b - a) * t) for a, b in zip(site.rgb(NAVY), site.rgb(COBALT))))
    s.words(title, 16, 3, 3, site.WHITE, None, None, centre=False)
    for i, mark in enumerate("_ox"):
        x = w - 6 - 30 * (3 - i)
        s.box(x, 10, 27, 26, INK)
        s.box(x, 10, 25, 24, "#ffffff")
        s.box(x + 2, 12, 23, 22, GREY)
        if mark == "_":
            s.box(x + 7, 28, 10, 3, INK)
        elif mark == "o":
            s.d.rectangle((x + 6, 16, x + 19, 29), outline=INK, width=2)
            s.box(x + 6, 16, 14, 4, INK)
        else:
            for j in range(12):
                s.box(x + 6 + j, 17 + j, 3, 1, INK)
                s.box(x + 17 - j, 17 + j, 3, 1, INK)
    s.im.paste(shot.convert("RGBA").resize((w - 2 * edge, h), Image.Resampling.LANCZOS), (edge, bar))
    box = site.game_box(name, side, 90)
    floor = site.H - 8
    s.box(18 + 4, floor - box.height + 8, box.width, box.height - 6, "#22243c")
    s.put(box, 16, floor - box.height)
    for i, words in enumerate(lines):
        s.words(words, 140, bar + h + (22 if len(lines) > 1 else 44) + i * 42, 3, INK, None, None, centre=False)
    return s.im.convert("RGB")


def shelf(out, shots):
    for name, (title, side, lines) in GAMES.items():
        if name in ("vancouver-pixels", "first-light"):
            continue  # the film below, and the window that apps/first-light/art/draw.py writes
        shot = Image.open(shots / f"{name}.png").convert("RGB")
        save(frame(shot, name, title, side, lines), out / f"{name}.webp", 1, quality=78)
    film(out, shots / "vancouver-pixels")


def film(out, shots, width=748):
    """The living city: the clips one after the other, and one picture of it for whoever takes no motion."""
    plan = json.loads((shots / "film.json").read_text())
    title, side, lines = GAMES["vancouver-pixels"]
    with tempfile.TemporaryDirectory() as tmp:
        args = []
        for i, (file, ms) in enumerate(plan["frames"]):
            im = frame(Image.open(shots / file), "vancouver-pixels", title, side, lines)
            if i == plan["still"]:
                save(im, out / "vancouver-pixels.webp", 1, quality=80)
            if width != im.width:
                im = im.resize((width, im.height * width // im.width), Image.Resampling.LANCZOS)
            im.save(f"{tmp}/{i:04d}.png")
            args += ["-d", str(ms), "-lossy", "-q", str(plan["quality"]), "-m", "6", f"{tmp}/{i:04d}.png"]
        file = out / "vancouver-pixels-film.webp"
        subprocess.run(["img2webp", "-loop", "0", "-min_size", *args, "-o", str(file)], check=True, stdout=subprocess.DEVNULL)
        print(file, len(plan["frames"]), "frames", sum(ms for _, ms in plan["frames"]) / 1000, "s", file.stat().st_size)


def profile(out, shots):
    """The banner, two games in their windows, and all the boxes, for the profile page of somebody who makes them."""
    banner(out)
    film(out, shots / "vancouver-pixels", 560)
    title, side, lines = GAMES["battlehorn"]
    save(frame(Image.open(shots / "battlehorn.png"), "battlehorn", title, side, lines), out / "battlehorn.webp", 1, quality=78)
    for name, side in ((n, g[1]) for n, g in GAMES.items()):
        file = out / f"box-{name.removeprefix('box-')}.webp"
        site.game_box(name, side, 208).save(file, method=6, quality=84)
        print(file, file.stat().st_size)


if __name__ == "__main__":
    small = sys.argv[1] == "--profile"
    folder, *rest = map(Path, sys.argv[2 if small else 1:])
    folder.mkdir(exist_ok=True)
    if small:
        profile(folder, rest[0])
    else:
        banner(folder)
        ways(folder)
        if rest:
            shelf(folder, rest[0])
