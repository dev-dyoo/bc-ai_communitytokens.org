#!/usr/bin/env python3
"""Make each icon's 24x24 pixel master, and the library's manifest.

Usage: master.py [--sheet OUT.png]

For each icon in prompts.json this reads its large source: web/img/icons/<id>.png for an icon
gen_icons.py drew, or the site image its "from" names. An icon with a "hand" credit has no larger
drawing: its "redraw" is the art, and its source is written here as the master enlarged HAND_SCALE
times, PNG and lossless WebP. It writes web/img/icons/<id>-24.png, an
8-bit RGBA PNG whose pixels are clear or opaque in a colour web/style.css names in :root, then
web/img/icons/icons.json. --sheet also writes a contact sheet of every master at 1x, 4x and 8x on
white, grey, cobalt and night, beside its source, for review.

A new icon's master is sampled from its source: every pixel maps to the nearest palette colour
in CIELAB, a grid of 24 cells lies across the longer side of the opaque art, centred on it, and
each cell takes the colour that covers the most of it, black's share weighted by OUTLINE so
outlines survive. A cell less than INK opaque is clear. The drawn art's own pixel grid is finer
than 24 cells, about 90 to 100 across, so each master pixel stands for three or four of it.

A reviewer looks at every master at 1x, 4x and 8x. A master that does not read is redrawn by
hand on the source's lines, as 24 rows of 24 palette letters under "redraw" in prompts.json
(LETTERS below), and master.py writes those as drawn. README.md records each choice.
"""
import json
import pathlib
import re
import sys

import numpy as np
from PIL import Image, ImageDraw

sys.dont_write_bytecode = True  # importing gen_icons leaves no __pycache__ in the repo
from gen_icons import prompt_sha256  # noqa: E402

HERE = pathlib.Path(__file__).resolve().parent
WEB = HERE.parent.parent / "web"
ICONS = WEB / "img" / "icons"
N = 24
SUPPLIED = "supplied"  # prompt_sha256 of an icon cut from supplied art, which no prompt drew
HAND = "hand-drawn"  # prompt_sha256 of an icon drawn by hand, which no model drew
HAND_SCALE = 8
OUTLINE = 1.5
INK = 0.5
# A redraw's letters for the palette names in web/style.css; "." is clear.
LETTERS = {"K": "black", "W": "white", "G": "grey", "L": "light", "D": "dim", "S": "shade", "R": "dark",
           "M": "muted", "C": "cobalt", "N": "navy", "T": "night", "E": "green", "H": "green-light",
           "F": "green-dark", "O": "online", "X": "error", "P": "purple", "J": "teal", "Y": "gold",
           "V": "silver", "B": "bronze"}


def palette():
    """The colours web/style.css names in :root, as (names, sRGB 0-255)."""
    root = re.search(r":root\s*\{(.*?)\}", (WEB / "style.css").read_text(encoding="utf-8"), re.S).group(1)
    found = re.findall(r"--([a-z0-9-]+):\s*#([0-9a-fA-F]{6})\s*;", root)
    return [n for n, _ in found], np.array([[int(h[i:i + 2], 16) for i in (0, 2, 4)] for _, h in found], dtype=np.uint8)


def lab(rgb):
    """sRGB 0-255 (..., 3) to CIELAB under D65."""
    c = rgb.astype(np.float64) / 255.0
    c = np.where(c > 0.04045, ((c + 0.055) / 1.055) ** 2.4, c / 12.92)
    xyz = c @ np.array([[0.4124, 0.2126, 0.0193], [0.3576, 0.7152, 0.1192], [0.1805, 0.0722, 0.9505]])
    xyz /= np.array([0.95047, 1.0, 1.08883])
    f = np.where(xyz > 0.008856, np.cbrt(xyz), 7.787 * xyz + 16 / 116)
    return np.stack([116 * f[..., 1] - 16, 500 * (f[..., 0] - f[..., 1]), 200 * (f[..., 1] - f[..., 2])], axis=-1)


def sample(src, names, pal_rgb):
    """The master as palette indices, -1 for clear."""
    rgba = np.asarray(Image.open(src).convert("RGBA"))
    opaque = rgba[..., 3] >= 128
    d = ((lab(rgba[..., :3])[..., None, :] - lab(pal_rgb)) ** 2).sum(axis=-1)
    idx = d.argmin(axis=-1)
    weight = np.ones(len(names))
    weight[names.index("black")] = OUTLINE
    ys, xs = np.nonzero(opaque)
    side = max(xs.max() + 1 - xs.min(), ys.max() + 1 - ys.min())
    cx, cy = (xs.min() + xs.max() + 1) / 2, (ys.min() + ys.max() + 1) / 2
    gx = np.round(np.linspace(cx - side / 2, cx + side / 2, N + 1)).astype(int)
    gy = np.round(np.linspace(cy - side / 2, cy + side / 2, N + 1)).astype(int)
    grid = np.full((N, N), -1)
    for j in range(N):
        for i in range(N):
            y0, y1, x0, x1 = max(gy[j], 0), max(gy[j + 1], 0), max(gx[i], 0), max(gx[i + 1], 0)
            cell_opaque = opaque[y0:y1, x0:x1]
            if cell_opaque.size == 0 or cell_opaque.mean() < INK:
                continue
            counts = np.bincount(idx[y0:y1, x0:x1][cell_opaque], minlength=len(names)) * weight
            grid[j, i] = counts.argmax()
    return grid


def drawn(rows, names):
    """A hand-drawn master: N rows of N characters, "." clear, otherwise a letter of LETTERS."""
    if len(rows) != N or any(len(r) != N for r in rows):
        raise SystemExit(f"a redraw is {N} rows of {N} characters")
    return np.array([[-1 if ch == "." else names.index(LETTERS[ch]) for ch in r] for r in rows])


def centre(grid):
    """Trim clear rows and columns, then centre the art in N x N."""
    rows, cols = np.nonzero(grid >= 0)
    art = grid[rows.min():rows.max() + 1, cols.min():cols.max() + 1]
    out = np.full((N, N), -1)
    h, w = art.shape
    out[(N - h) // 2:(N - h) // 2 + h, (N - w) // 2:(N - w) // 2 + w] = art
    return out


def to_image(grid, pal_rgb):
    out = np.zeros((N, N, 4), dtype=np.uint8)
    on = grid >= 0
    out[on, :3] = pal_rgb[grid[on]]
    out[on, 3] = 255
    return Image.fromarray(out, "RGBA")


def sheet(rows, dst):
    """Every master at 1x, 4x and 8x on white, grey, cobalt and night, then what sampling the
    source gives at 4x (blank when the master is sampled), then the source at 128 px."""
    grounds = [(255, 255, 255), (192, 192, 192), (0, 51, 204), (0, 0, 32)]
    pad, label_w = 8, 110
    row_h = max(8 * N, 128) + 2 * pad
    col_w = N * (1 + 4 + 8) + 4 * pad
    out = Image.new("RGB", (label_w + len(grounds) * col_w + 4 * N + 128 + 4 * pad, row_h * len(rows)), (255, 255, 255))
    draw = ImageDraw.Draw(out)
    for r, (icon_id, im, sampled, src) in enumerate(rows):
        y = r * row_h
        draw.text((pad, y + pad), icon_id, fill=(0, 0, 0))
        x = label_w
        for g in grounds:
            draw.rectangle([x, y, x + col_w - 1, y + row_h - 1], fill=g)
            cx = x + pad
            for k in (1, 4, 8):
                big = im.resize((N * k, N * k), Image.Resampling.NEAREST)
                out.paste(big, (cx, y + pad), big)
                cx += N * k + pad
            x += col_w
        if sampled is not None:
            big = sampled.resize((N * 4, N * 4), Image.Resampling.NEAREST)
            out.paste(big, (x + pad, y + pad), big)
        x += N * 4 + pad
        s = Image.open(src).convert("RGBA").resize((128, 128), Image.Resampling.LANCZOS)
        out.paste(s, (x + pad, y + pad), s)
    out.save(dst)


def main():
    args = sys.argv[1:]
    sheet_path = None
    if args[:1] == ["--sheet"] and len(args) == 2:
        sheet_path = pathlib.Path(args[1])
    elif args:
        sys.exit(__doc__)
    spec = json.loads((HERE / "prompts.json").read_text(encoding="utf-8"))
    names, pal_rgb = palette()
    manifest, rows = [], []
    for ic in spec["icons"]:
        is_drawn = bool(ic.get("subject"))
        if ic.get("supplied"):
            # Supplied art: the script it names wrote the source (and the master, unless it is redrawn here).
            src = ICONS / (ic["id"] + ".png")
            if "redraw" in ic:
                # The large source is cut from the art; the master is drawn by hand for 24 pixels.
                im = to_image(drawn(ic["redraw"], names), pal_rgb)
                im.save(ICONS / (ic["id"] + "-24.png"))
            else:
                im = Image.open(ICONS / (ic["id"] + "-24.png")).convert("RGBA")
            rows.append((ic["id"], im, None, src))
            manifest.append({
                "id": ic["id"],
                "group": ic["group"],
                "alt": ic["alt"],
                "source": "/" + src.relative_to(WEB).as_posix(),
                "master": "/img/icons/" + ic["id"] + "-24.png",
                "prompt_sha256": SUPPLIED,
            })
            print(f"{ic['id']}: supplied art, made by {ic['supplied']}")
            continue
        if ic.get("hand"):
            im = to_image(centre(drawn(ic["redraw"], names)), pal_rgb)
            im.save(ICONS / (ic["id"] + "-24.png"))
            src = ICONS / (ic["id"] + ".png")
            big = im.resize((N * HAND_SCALE, N * HAND_SCALE), Image.Resampling.NEAREST)
            big.save(src)
            big.save(ICONS / (ic["id"] + ".webp"), lossless=True)
            rows.append((ic["id"], im, None, src))
            manifest.append({
                "id": ic["id"],
                "group": ic["group"],
                "alt": ic["alt"],
                "source": "/" + src.relative_to(WEB).as_posix(),
                "master": "/img/icons/" + ic["id"] + "-24.png",
                "prompt_sha256": HAND,
            })
            print(f"{ic['id']}: drawn by hand after {ic['hand']}")
            continue
        src = ICONS / (ic["id"] + ".png") if is_drawn else WEB.parent / ic["from"]
        sampled = centre(sample(src, names, pal_rgb))
        redrawn = "redraw" in ic
        grid = centre(drawn(ic["redraw"], names)) if redrawn else sampled
        im = to_image(grid, pal_rgb)
        im.save(ICONS / (ic["id"] + "-24.png"))
        how = "redrawn by hand" if redrawn else "sampled"
        print(f"{ic['id']}: {how}; colours {', '.join(sorted({names[i] for i in grid[grid >= 0]}))}")
        rows.append((ic["id"], im, to_image(sampled, pal_rgb) if redrawn else None, src))
        manifest.append({
            "id": ic["id"],
            "group": ic["group"],
            "alt": ic["alt"],
            "source": "/" + src.relative_to(WEB).as_posix(),
            "master": "/img/icons/" + ic["id"] + "-24.png",
            "prompt_sha256": prompt_sha256(spec, ic) if is_drawn else "",
        })
    (ICONS / "icons.json").write_text(json.dumps(manifest, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    if sheet_path:
        sheet(rows, sheet_path)
        print("sheet", sheet_path)


if __name__ == "__main__":
    main()
