#!/usr/bin/env python3
"""A contact sheet: sheet.py OUT.png COLUMNS CELL_WIDTH IN.png... (GdkPixbuf, so it runs where the session runs)."""
import sys
import gi

gi.require_version("GdkPixbuf", "2.0")
from gi.repository import GdkPixbuf  # noqa: E402

out, columns, cell = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
pictures = [GdkPixbuf.Pixbuf.new_from_file(path) for path in sys.argv[4:]]
scaled = [p.scale_simple(cell, max(1, p.get_height() * cell // p.get_width()), GdkPixbuf.InterpType.BILINEAR) for p in pictures]
rows = (len(scaled) + columns - 1) // columns
row_heights = [max(p.get_height() for p in scaled[r * columns:(r + 1) * columns]) for r in range(rows)]
sheet = GdkPixbuf.Pixbuf.new(GdkPixbuf.Colorspace.RGB, True, 8, columns * (cell + 4), sum(h + 4 for h in row_heights))
sheet.fill(0x808080FF)
for index, p in enumerate(scaled):
    x, y = (index % columns) * (cell + 4), sum(h + 4 for h in row_heights[: index // columns])
    p.copy_area(0, 0, p.get_width(), p.get_height(), sheet, x, y)
sheet.savev(out, "png", [], [])
