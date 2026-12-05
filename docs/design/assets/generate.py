#!/usr/bin/env python3
"""Generates the Basalith logos and visuals (README, website, icons).

All text is converted to paths (Inter font, SIL OFL license): the SVGs do not
depend on any installed font. The PNGs are rendered by rsvg-convert,
favicon.ico by ImageMagick.

    python3 -m venv /tmp/v && /tmp/v/bin/pip install fonttools
    curl -fsSLO https://github.com/rsms/inter/releases/download/v4.1/Inter-4.1.zip
    unzip Inter-4.1.zip -d inter
    /tmp/v/bin/python docs/design/assets/generate.py inter/extras/ttf

The pebble reproduces docs/design/logo/caillou-noir.svg (light background) and
caillou-noir-fond-sombre.svg (dark background), facet by facet.
"""

import os
import subprocess
import sys

from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont

OUT = os.path.dirname(os.path.abspath(__file__))

# Facets of the pebble (viewBox 80 20 370 265), from the outline to the darkest
# band; each palette gives one color per facet.
FACETS = [
    "92,178 145,86 177,55 240,38 322,32 356,44 396,74 426,120 436,170 416,236 330,273 186,273 114,246",
    "92,178 145,86 160,166 214,182 190,207 154,236 104,218",
    "145,86 177,55 242,39 322,32 348,50 337,96 306,128 336,140 333,164 300,166 270,160 279,139 218,180 160,166",
    "322,32 356,44 372,96 362,150 344,148 351,100 345,54",
    "337,96 340,122 320,126",
    "356,44 396,74 426,120 410,180 370,186 362,150 372,96",
    "426,120 436,170 416,236 404,210 378,201 410,180",
    "160,166 218,180 279,139 270,160 300,166 333,164 344,148 362,150 370,186 354,196 330,216 304,226 270,206 249,201 214,216 158,240 150,200",
    "104,218 154,236 158,240 214,216 249,201 270,206 304,226 330,216 354,196 378,201 404,210 416,236 330,273 186,273 114,246",
    "186,273 222,262 226,243 249,224 272,242 318,256 372,252 330,273",
]
STONE_ON_LIGHT = ["#1f2022", "#1a1b1d", "#2c2d30", "#3b3d41", "#46494d", "#242528", "#111214", "#1d1e20", "#161719", "#0d0d0e"]
STONE_ON_DARK = ["#3a3b3f", "#323337", "#4c4e52", "#6a6d72", "#7c8086", "#424448", "#26272a", "#38393d", "#2e2f33", "#202124"]
MARK_X, MARK_Y, MARK_W, MARK_H = 80, 20, 370, 265

# Console tokens (web/src/styles.css) for the dark theme.
DARK = {"bg": "#0e0e10", "card": "#151517", "t1": "#f2f2f3", "t2": "#b4b4ba", "t3": "#8e8e96", "stone": STONE_ON_DARK}
LIGHT = {"bg": "#ffffff", "card": "#f4f4f2", "t1": "#111214", "t2": "#4a4b50", "t3": "#6b6c72", "stone": STONE_ON_LIGHT}

TAGLINE = "A blank VPS becomes a Postgres server ready for serverless."
FEATURES = "One command · TLS pooler · backups · alerts · web console"


class Font:
    def __init__(self, path):
        self.f = TTFont(path)
        self.gs = self.f.getGlyphSet()
        self.cmap = self.f.getBestCmap()
        self.upm = self.f["head"].unitsPerEm
        self.asc = self.f["OS/2"].sCapHeight

    def text(self, s, size, x, y, fill, tracking=0.0):
        """SVG path of the text s, baseline at y; returns (element, width)."""
        scale = size / self.upm
        pen = SVGPathPen(self.gs)
        cx = 0.0
        for ch in s:
            name = self.cmap.get(ord(ch))
            if name is None:
                raise SystemExit(f"missing glyph: {ch!r}")
            self.gs[name].draw(TransformPen(pen, (scale, 0, 0, -scale, x + cx, y)))
            cx += self.gs[name].width * scale + tracking * size
        width = cx - tracking * size
        return f'<path fill="{fill}" d="{pen.getCommands()}"/>', width

    def width(self, s, size, tracking=0.0):
        return self.text(s, size, 0, 0, "#000", tracking)[1]

    def cap(self, size):
        return self.asc * size / self.upm


def mark(x, y, h, palette):
    """The pebble, height h, top left corner at (x, y)."""
    k = h / MARK_H
    polys = "".join(f'<polygon fill="{c}" points="{p}"/>' for c, p in zip(palette, FACETS))
    return f'<g transform="translate({x:.2f} {y:.2f}) scale({k:.5f}) translate({-MARK_X} {-MARK_Y})">{polys}</g>', MARK_W * k


def svg(w, h, body, label="Basalith", bg=None):
    rect = f'<rect width="{w}" height="{h}" fill="{bg}"/>' if bg else ""
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" width="{w}" height="{h}" '
            f'role="img" aria-label="{label}">{rect}{body}</svg>\n')


def write(rel, content):
    path = os.path.join(OUT, rel)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write(content)
    return path


def png(src, dst, w, h=None):
    args = ["rsvg-convert", "-w", str(w)] + (["-h", str(h)] if h else []) + ["-o", os.path.join(OUT, dst), src]
    subprocess.run(args, check=True)


def lockup(semibold, theme, h_mark=96):
    """Pebble + "basalith" on one line, no background (transparent background)."""
    size = h_mark * 0.78
    pad = 8
    g, mw = mark(pad, pad, h_mark, theme["stone"])
    gap = h_mark * 0.26
    cap = semibold.cap(size)
    base = pad + h_mark / 2 + cap / 2  # text centered on the pebble (ascenders of "b", "l", "h")
    t, tw = semibold.text("basalith", size, pad + mw + gap, base, theme["t1"], tracking=-0.025)
    w = pad + mw + gap + tw + pad
    return svg(round(w), round(h_mark + 2 * pad), g + t)


def banner(semibold, regular, theme, w=1280, h=320):
    """README banner: pebble, name, tagline, solid background."""
    hm = 150
    g, mw = mark(96, (h - hm) / 2, hm, theme["stone"])
    x = 96 + mw + 48
    t, _ = semibold.text("basalith", 96, x, 148, theme["t1"], tracking=-0.03)
    s, _ = regular.text(TAGLINE, 26, x, 204, theme["t2"])
    f, _ = regular.text(FEATURES, 20, x, 246, theme["t3"])
    return svg(w, h, g + t + s + f, bg=theme["bg"])


def og(semibold, regular, medium, w=1200, h=630):
    """Preview image for shared links (website): dark theme, text on the
    left, pebble on the right."""
    th = DARK
    x = 80
    t, _ = semibold.text("basalith", 112, x, 218, th["t1"], tracking=-0.035)
    body = t
    for k, line in enumerate(("A blank VPS becomes", "a Postgres server ready", "for serverless.")):
        s, _ = regular.text(line, 40, x, 302 + 52 * k, th["t2"])
        body += s
    px, y = x, 472
    for tag in ("Postgres 18", "PgBouncer", "TLS", "Backups"):
        tw = medium.width(tag, 24)
        body += f'<rect x="{px}" y="{y}" width="{tw + 40:.1f}" height="48" rx="24" fill="{th["card"]}"/>'
        txt, _ = medium.text(tag, 24, px + 20, y + 32, th["t2"])
        body += txt
        px += tw + 40 + 12
    hm = 300
    mw = MARK_W * hm / MARK_H
    g, _ = mark(w - 72 - mw, (h - hm) / 2, hm, th["stone"])
    return svg(w, h, body + g, bg=th["bg"])


def favicon_svg():
    """Pebble alone, following the browser theme (light or dark tab)."""
    light = "".join(f".f{i}{{fill:{c}}}" for i, c in enumerate(STONE_ON_LIGHT))
    dark = "".join(f".f{i}{{fill:{c}}}" for i, c in enumerate(STONE_ON_DARK))
    polys = "".join(f'<polygon class="f{i}" points="{p}"/>' for i, p in enumerate(FACETS))
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{MARK_X} {MARK_Y - 52} {MARK_W} {MARK_W}" '
            f'role="img" aria-label="Basalith"><style>{light}@media (prefers-color-scheme: dark){{{dark}}}</style>'
            f'{polys}</svg>\n')


def app_icon(size):
    """Full icon (home screen, manifest): light pebble on a dark background."""
    hm = size * 0.52
    mw = MARK_W * hm / MARK_H
    g, _ = mark((size - mw) / 2, (size - hm) / 2 + size * 0.02, hm, STONE_ON_DARK)
    return svg(size, size, g, bg=DARK["bg"])


def main():
    if len(sys.argv) != 2:
        raise SystemExit(__doc__)
    ttf = sys.argv[1]
    semibold = Font(os.path.join(ttf, "Inter-SemiBold.ttf"))
    medium = Font(os.path.join(ttf, "Inter-Medium.ttf"))
    regular = Font(os.path.join(ttf, "Inter-Regular.ttf"))

    for name, theme in (("clair", LIGHT), ("sombre", DARK)):
        g, _ = mark(0, 0, MARK_H, theme["stone"])
        p = write(f"logo/galet-fond-{name}.svg", svg(MARK_W, MARK_H, g))
        png(p, f"logo/galet-fond-{name}.png", 512)
        p = write(f"logo/basalith-fond-{name}.svg", lockup(semibold, theme))
        png(p, f"logo/basalith-fond-{name}.png", 1200)
        p = write(f"readme/banniere-{name}.svg", banner(semibold, regular, theme))
        png(p, f"readme/banniere-{name}.png", 2560)

    p = write("site/og-image.svg", og(semibold, regular, medium))
    png(p, "site/og-image.png", 1200, 630)
    write("site/favicon.svg", favicon_svg())
    for size in (180, 192, 512):
        p = write(f"site/icon-{size}.svg", app_icon(size))
        png(p, f"site/{'apple-touch-icon' if size == 180 else f'icon-{size}'}.png", size)
        os.remove(p)
    for size in (16, 32, 48):
        png(os.path.join(OUT, "site/favicon.svg"), f"site/.fav-{size}.png", size, size)
    subprocess.run(["magick"] + [os.path.join(OUT, f"site/.fav-{s}.png") for s in (16, 32, 48)]
                   + [os.path.join(OUT, "site/favicon.ico")], check=True)
    for size in (16, 32, 48):
        os.remove(os.path.join(OUT, f"site/.fav-{size}.png"))


if __name__ == "__main__":
    main()
