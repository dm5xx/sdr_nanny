"""Makes app/world.bin, the countries on the world map, from Natural Earth (public domain).

    python tools/gen_map.py ne_50m_admin_0_countries.geojson

Source: https://github.com/nvkelso/natural-earth-vector (geojson/). Little endian:
countries u16, each: name length u8, name (UTF-8, German), label lon/lat i16, zoom of the label * 10 u8,
rings u16, each: points u16, then lon/lat i16. 32767 is 180 degrees.
"""
import json
import os
import struct
import sys


def pos(p):
    return struct.pack("<2h", round(p[0] / 180 * 32767), round(p[1] / 180 * 32767))


with open(sys.argv[1], encoding="utf-8") as f:
    countries = json.load(f)["features"]
out = struct.pack("<H", len(countries))
for c in countries:
    a, g = c["properties"], c["geometry"]
    name = (a["NAME_DE"] or a["ADMIN"]).encode()
    rings = [r for p in ([g["coordinates"]] if g["type"] == "Polygon" else g["coordinates"]) for r in p]
    out += struct.pack("<B", len(name)) + name + pos((a["LABEL_X"], a["LABEL_Y"])) + struct.pack("<BH", round(a["MIN_LABEL"] * 10), len(rings))
    for r in rings:
        out += struct.pack("<H", len(r)) + b"".join(map(pos, r))
target = os.path.join(os.path.dirname(__file__), "..", "app", "world.bin")
with open(target, "wb") as f:
    f.write(out)
print(len(countries), "countries,", len(out), "bytes")
