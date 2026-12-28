#!/usr/bin/env python3
"""Makes core/mapregions.json.gz: the regions whose maps can be downloaded, where each is, and
roughly how big its map is.

  python3 -I tools/map-regions.py <folder>

The folder holds two outlines from Natural Earth (public domain, naturalearthdata.com) and the size
index of the VersaTiles map:

  ne_50m_admin_0_countries.json, ne_50m_admin_1_states_provinces.json, sizes.json

A region is a set of squares of the web map at zoom 11, some 15 km across: every one within about 6 km
of it, so that a drive along a border has its streets on both sides.
"""
import base64, gzip, json, math, pathlib, re, sys, unicodedata

Z, N, MARGIN = 11, 2048, 6.0
KEPT = 0.85  # what is left of a download without buildings, shops and house numbers, packed for Go
src, out = pathlib.Path(sys.argv[1]), pathlib.Path(__file__).parent.parent / "core" / "mapregions.json.gz"
load = lambda n: json.loads((src / n).read_text())


def world(lon, lat):
    lat = math.radians(max(-85.05, min(85.05, lat)))
    return (lon + 180) / 360 * N, (1 - math.asinh(math.tan(lat)) / math.pi) / 2 * N


def cells(geometry):
    polys = geometry["coordinates"] if geometry["type"] == "MultiPolygon" else [geometry["coordinates"]]
    got = set()
    for poly in polys:
        rings = [[world(*p[:2]) for p in ring] for ring in poly]
        ys = [p[1] for ring in rings for p in ring]
        for k in range(int(min(ys) * 4), int(max(ys) * 4) + 1):  # four lines through each row
            y = (k + 0.5) / 4
            xs = sorted(a[0] + (y - a[1]) / (b[1] - a[1]) * (b[0] - a[0])
                        for ring in rings for a, b in zip(ring, ring[1:]) if (a[1] <= y) != (b[1] <= y))
            for a, b in zip(xs[::2], xs[1::2]):
                got.update((x, k // 4) for x in range(int(a), int(b) + 1))
        for ring in rings:
            for a, b in zip(ring, ring[1:]):
                steps = max(1, int(math.hypot(b[0] - a[0], b[1] - a[1]) * 4))
                for i in range(steps + 1):
                    x, y = a[0] + (b[0] - a[0]) * i / steps, a[1] + (b[1] - a[1]) * i / steps
                    lat = math.atan(math.sinh(math.pi * (1 - 2 * y / N)))
                    m = MARGIN / (40075 / N * math.cos(lat))
                    got.update((cx % N, cy) for cx in range(math.floor(x - m), math.floor(x + m) + 1)
                               for cy in range(max(0, int(y - m)), min(N - 1, int(y + m)) + 1))
    return {(x, y) for x, y in got if 0 <= x < N and 0 <= y < N}


# The size index: per zoom level a tree of quarters, down to squares of 16 by 16 tiles. Each number
# is how many bytes a tile there takes on average; one in place of four quarters goes for them all.
sizes = load("sizes.json")


def grid(tree, depth):
    g = {}
    def walk(t, x, y, d):
        if d == depth:
            g[x, y] = t
        elif isinstance(t, list):
            for i, q in enumerate(t):
                walk(q, 2 * x + i % 2, 2 * y + i // 2, d + 1)
        elif t:
            for i in range(4):
                walk(t, 2 * x + i % 2, 2 * y + i // 2, d + 1)
    walk(tree, 0, 0, 0)
    return g


GRIDS = [(max(0, z - 4), grid(sizes["levels"][str(z)], max(0, z - 4))) for z in range(15)]


def size(cs):
    total = 0
    for z, (depth, g) in enumerate(GRIDS):
        s = Z - depth
        if z < Z:  # whole tiles, however little of them is wanted
            total += sum(g.get((x >> z - depth, y >> z - depth), 0) for x, y in {(x >> Z - z, y >> Z - z) for x, y in cs})
        else:
            total += sum(g.get((x >> s, y >> s), 0) for x, y in cs) * 4 ** (z - Z)
    return total


def pack(cs):
    """Rows of runs: down, how many runs, then for each how far on it begins and how long it is."""
    out, rows = bytearray(), {}
    def put(n):
        while n > 127:
            out.append(n & 127 | 128)
            n >>= 7
        out.append(n)
    for x, y in cs:
        rows.setdefault(y, []).append(x)
    was = 0
    for y in sorted(rows):
        runs = []
        for x in sorted(rows[y]):
            if runs and runs[-1][1] == x:
                runs[-1][1] = x + 1
            else:
                runs.append([x, x + 1])
        put(y - was)
        put(len(runs))
        at, was = 0, y
        for a, b in runs:
            put(a - at)
            put(b - a)
            at = b
    return base64.b64encode(bytes(out)).decode()


def slug(s):
    s = unicodedata.normalize("NFKD", s).encode("ascii", "ignore").decode().lower()
    return re.sub(r"[^a-z0-9]+", "-", s).strip("-")


ELSEWHERE = {"Mauritius": "Africa", "Seychelles": "Africa", "Saint Helena": "Africa", "Maldives": "Asia"}
NOBODY = {"Heard Island and McDonald Islands", "French Southern and Antarctic Lands", "Antarctica", "Siachen Glacier",
          "South Georgia and the South Sandwich Islands", "Ashmore and Cartier Islands", "British Indian Ocean Territory"}
SPLIT = {"USA", "CAN", "AUS", "BRA", "IND", "IDN", "ZAF"}

regions = []
def add(id, name, within, geometry=None):
    r = {"id": id, "name": name}
    if within:
        r["in"] = within
    if geometry:
        cs = cells(geometry)
        r["get"] = round(size(cs) / 1e6, 1)  # MB to download
        r["cells"] = pack(cs)
    regions.append(r)

states = {}
for f in load("ne_50m_admin_1_states_provinces.json")["features"]:
    states.setdefault(f["properties"]["adm0_a3"], []).append(f)
for c in ("Africa", "Asia", "Europe", "North America", "Oceania", "South America"):
    add(slug(c), c, "")
for f in sorted(load("ne_50m_admin_0_countries.json")["features"], key=lambda f: f["properties"]["NAME_EN"]):
    p = f["properties"]
    name, a3 = p["NAME_EN"], p["ADM0_A3"]
    name = {"United States of America": "United States", "People's Republic of China": "China", "The Bahamas": "Bahamas", "The Gambia": "Gambia"}.get(name, name)
    if p["ADMIN"] in NOBODY or p["NAME_EN"] in NOBODY:
        continue
    within = slug(ELSEWHERE.get(p["NAME_EN"], p["CONTINENT"]))
    id = a3.lower()
    if a3 not in SPLIT:
        add(id, name, within, f["geometry"])
        continue
    add(id, name, within)
    ss = sorted(states[a3], key=lambda s: s["properties"]["name_en"] or s["properties"]["name"])
    if a3 == "USA":
        for g in ("Midwest", "Northeast", "South", "West"):
            add(id + "-" + g.lower(), g, id)
    for s in ss:
        q = s["properties"]
        nm = q["name_en"] or q["name"]
        nm = {"US-DC": "District of Columbia", "RU-MOS": "Moscow Oblast", "RU-ALT": "Altai Krai"}.get(q["iso_3166_2"], nm)
        add(id + "-" + slug(nm), nm, id + "-" + q["region"].lower() if a3 == "USA" else id, s["geometry"])
ids = [r["id"] for r in regions]
assert len(ids) == len(set(ids)), [i for i in ids if ids.count(i) > 1]
data = json.dumps({"kept": KEPT, "regions": regions}, ensure_ascii=False, separators=(",", ":")).encode()
out.write_bytes(gzip.compress(data, 9, mtime=0))
print(len(regions), "regions,", len(out.read_bytes()), "bytes")
