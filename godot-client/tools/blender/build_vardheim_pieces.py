"""Own pieces of Vardheim (ART-22): longhouse, runestone, palisade section and gate, Pillar of Granvik.

Generates, one glb per piece, in assets/models/environment/custom/vardheim/:
    longhouse.glb         log walls, gable roof of overlapping planks almost to the ground, carved ridge heads
    runestone.glb         tall rough stone with a runic inscription and a knotwork border (the "Read" stones)
    palisade_section.glb  4 m module of sharpened logs with rails and a walkway (inner side toward +Y)
    palisade_gate.glb     8 m gate: two carved posts, lintel, gallery, two leaves in their own nodes, log wings
    granvik_pillar.glb    stepped base, tapering rune pillar with a capital and the stone brazier of the toast

Everything is made from scratch: no third-party mesh or texture. The textures (logs, planks, roof, rough
stone, runes and knotwork) are painted with numpy by this same script into vardheim/textures/ (512 px).

Usage, from the repo root:

    blender --background --factory-startup --python tools/blender/build_vardheim_pieces.py -- [options]

Options after "--":
    --out <folder>     output folder (default assets/models/environment/custom/vardheim)
    --blend <folder>   also saves one .blend per piece (not versioned)
    --only a,b         only those pieces

Conventions (as in build_fort_keep.py): modeled Z-up, front toward Blender's -Y (+Z in Godot), except the longhouse, whose door gable is toward -X; the
exporter converts to Y-up. Origin at ground level in the middle of the footprint. Top-level nodes of each glb:
    <Piece>_LOD0 / <Piece>_LOD1   detail levels (when the piece has LOD1); the scene sets the ranges
    <Piece>-colonly               simple collision (boxes); Godot imports it as a StaticBody3D and does not draw it
Extra nodes by name: GateLeafL / GateLeafR (origin at the hinge, so the game can swing them),
GateLeaves-colonly (the closed leaves' collision, separate so it can be disabled), Brazier (coals with
an emissive material, where the game puts a light and the fire).

Materials (by name, so the realm shader can swap them): vard_log, vard_plank, vard_roof, vard_stone,
vard_iron, vard_rune (runestone face), vard_pillar (pillar shaft), vard_coal (emissive).

It is deterministic: fixed seeds.
"""

import argparse
import math
import os
import sys

import bmesh
import bpy
import numpy as np
from mathutils import Matrix, Vector

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.normpath(os.path.join(HERE, "..", ".."))
DEFAULT_OUT = os.path.join(ROOT, "assets", "models", "environment", "custom", "vardheim")

TEX = 512
LOCATIONS = {"GateLeafL": (-2.0, 0.0, 0.0), "GateLeafR": (2.0, 0.0, 0.0)}
MAT_NAMES = ["vard_log", "vard_plank", "vard_roof", "vard_stone", "vard_iron", "vard_rune", "vard_pillar", "vard_coal"]
M = {n: i for i, n in enumerate(MAT_NAMES)}
TILE = {"vard_log": 1.0, "vard_plank": 1.2, "vard_roof": 1.6, "vard_stone": 2.0, "vard_iron": 1.0,
        "vard_rune": 1.0, "vard_pillar": 1.0, "vard_coal": 1.0}


# ---------------------------------------------------------------------------------------------
# Textures (numpy, tileable)
# ---------------------------------------------------------------------------------------------
def noise(rng, n, shape=(TEX, TEX), nx=None):
	"""Tileable value noise with n (rows) x nx (columns, default n) lattice cells, smooth-interpolated to shape."""
	nx = n if nx is None else nx
	lat = rng.random((n, nx))
	ys = np.linspace(0, n, shape[0], endpoint=False)
	xs = np.linspace(0, nx, shape[1], endpoint=False)
	y0 = np.floor(ys).astype(int)
	x0 = np.floor(xs).astype(int)
	fy = ys - y0
	fx = xs - x0
	fy = fy * fy * (3 - 2 * fy)
	fx = fx * fx * (3 - 2 * fx)
	y1 = (y0 + 1) % n
	x1 = (x0 + 1) % nx
	a = lat[y0][:, x0]
	b = lat[y0][:, x1]
	c = lat[y1][:, x0]
	d = lat[y1][:, x1]
	top = a + (b - a) * fx[None, :]
	bot = c + (d - c) * fx[None, :]
	return top + (bot - top) * fy[:, None]


def fbm(rng, base, octaves=4, shape=(TEX, TEX)):
	out = np.zeros(shape)
	amp = 1.0
	tot = 0.0
	for o in range(octaves):
		out += amp * noise(rng, base * (2 ** o), shape)
		tot += amp
		amp *= 0.5
	return out / tot


def mix(a, b, t):
	return a[None, None, :] * (1 - t[..., None]) + b[None, None, :] * t[..., None]


def col(h):
	return np.array([int(h[i:i + 2], 16) / 255.0 for i in (1, 3, 5)])


def tex_log(rng):
	"""Dark weathered pine log: the grain runs along u (the x of the image), bark ridges and cracks."""
	streak = noise(rng, 48, (TEX, TEX), nx=3) * 0.55 + noise(rng, 14, (TEX, TEX), nx=2) * 0.45
	blot = fbm(rng, 3, 3)
	t = np.clip(0.65 * streak + 0.35 * blot, 0, 1)
	img = mix(col("#3B2E24"), col("#8D7459"), t)
	crack = np.clip(1 - np.abs(noise(rng, 30, (TEX, TEX), nx=2) - 0.5) * 14, 0, 1) ** 2
	img *= (1.0 - 0.45 * crack[..., None])
	frost = np.clip((noise(rng, 18, (TEX, TEX), nx=3) - 0.78) * 6, 0, 1) * 0.3
	img = img * (1 - frost[..., None]) + frost[..., None] * np.array([0.7, 0.74, 0.76])
	return np.clip(img, 0, 1)


def tex_plank(rng):
	"""Vertical planks of weathered pine (grain along v): planks 0.25 of the tile wide."""
	img = np.zeros((TEX, TEX, 3))
	n_planks = 4
	w = TEX // n_planks
	for p in range(n_planks):
		tone = rng.uniform(0.35, 0.65)
		g = noise(rng, 2, (TEX, w))
		gr = np.repeat(noise(rng, 12, (TEX, w))[:1, :], TEX, axis=0)
		t = np.clip(tone + 0.25 * (gr - 0.5) + 0.2 * (g - 0.5), 0, 1)
		plank = mix(col("#483A2E"), col("#917B61"), t)
		plank[:, :3, :] *= 0.45
		plank[:, -3:, :] *= 0.7
		img[:, p * w:(p + 1) * w, :] = plank
	img *= (0.88 + 0.12 * fbm(rng, 4, 3))[..., None]
	return np.clip(img, 0, 1)


def tex_roof(rng):
	"""Overlapping plank shingles in rows; each row has staggered vertical joints, darker under the lap."""
	img = np.zeros((TEX, TEX, 3))
	rows = 8
	rh = TEX // rows
	for r in range(rows):
		cols = 4
		cw = TEX // cols
		off = rng.integers(0, cw)
		for c in range(cols):
			tone = rng.uniform(0.3, 0.7)
			x0 = (c * cw + off) % TEX
			xs = (np.arange(cw) + x0) % TEX
			gr = noise(rng, 8, (rh, cw))
			sh = np.clip(tone + 0.3 * (gr - 0.5), 0, 1)
			blk = mix(col("#35302C"), col("#7C7367"), sh)
			blk[:, :2, :] *= 0.4
			lap = np.linspace(0.45, 1.05, rh)[:, None, None]
			blk = blk * lap
			img[r * rh:(r + 1) * rh, xs, :] = blk
	img *= (0.86 + 0.14 * fbm(rng, 4, 3))[..., None]
	snow = (fbm(rng, 10, 3) > 0.7) * 0.2
	img = img * (1 - snow[..., None]) + snow[..., None] * np.array([0.82, 0.86, 0.9])
	return np.clip(img, 0, 1)


def tex_stone(rng):
	"""Rough cold granite: grain, lichen and thin cracks."""
	f = fbm(rng, 4, 5)
	f2 = fbm(rng, 24, 3)
	t = np.clip(0.45 * f + 0.55 * f2, 0, 1)
	img = mix(col("#575B5F"), col("#A2A7A8"), t)
	lich = np.clip((fbm(rng, 5, 3) - 0.6) * 4, 0, 1) * 0.5
	img = img * (1 - lich[..., None]) + lich[..., None] * col("#76855E")
	crack = np.clip(1 - np.abs(fbm(rng, 9, 2) - 0.5) * 60, 0, 1)
	img *= (1 - 0.35 * crack[..., None])
	img += ((noise(rng, 256, (TEX, TEX)) - 0.5) * 0.08)[..., None]
	return np.clip(img, 0, 1)


def dist_seg(xx, yy, p0, p1):
	a = np.array(p0, dtype=float)
	b = np.array(p1, dtype=float)
	ab = b - a
	t = ((xx - a[0]) * ab[0] + (yy - a[1]) * ab[1]) / max(ab @ ab, 1e-9)
	t = np.clip(t, 0, 1)
	px = a[0] + t * ab[0]
	py = a[1] + t * ab[1]
	return np.hypot(xx - px, yy - py)


# Younger-futhark-like glyphs as strokes in a 0..1 x 0..1 cell (x right, y down)
GLYPHS = [
	[((0.5, 0.0), (0.5, 1.0)), ((0.5, 0.15), (0.85, 0.4)), ((0.5, 0.4), (0.85, 0.65))],
	[((0.5, 0.0), (0.5, 1.0)), ((0.5, 0.2), (0.15, 0.45)), ((0.5, 0.2), (0.85, 0.45))],
	[((0.25, 0.0), (0.25, 1.0)), ((0.25, 0.0), (0.75, 0.3)), ((0.75, 0.3), (0.25, 0.6))],
	[((0.5, 0.0), (0.5, 1.0)), ((0.2, 0.3), (0.8, 0.7))],
	[((0.5, 0.0), (0.5, 1.0)), ((0.5, 0.0), (0.85, 0.25)), ((0.5, 0.5), (0.85, 0.25)), ((0.5, 0.5), (0.15, 0.75))],
	[((0.3, 0.0), (0.3, 1.0)), ((0.7, 0.0), (0.7, 1.0)), ((0.3, 0.45), (0.7, 0.2))],
	[((0.5, 0.0), (0.5, 1.0)), ((0.5, 0.0), (0.15, 0.3)), ((0.5, 0.3), (0.15, 0.6))],
	[((0.5, 0.0), (0.5, 1.0)), ((0.15, 0.25), (0.5, 0.5)), ((0.85, 0.25), (0.5, 0.5))],
]


def carve_mask(w, h, strokes, width):
	"""strokes in pixels; returns carve depth in 0..1 (1 at the center line, soft edge). Windowed per stroke."""
	d = np.full((h, w), 1e9)
	m = int(width) + 2
	for p0, p1 in strokes:
		x0 = max(int(min(p0[0], p1[0])) - m, 0)
		x1 = min(int(max(p0[0], p1[0])) + m + 1, w)
		y0 = max(int(min(p0[1], p1[1])) - m, 0)
		y1 = min(int(max(p0[1], p1[1])) + m + 1, h)
		if x1 <= x0 or y1 <= y0:
			continue
		yy, xx = np.mgrid[y0:y1, x0:x1].astype(float)
		d[y0:y1, x0:x1] = np.minimum(d[y0:y1, x0:x1], dist_seg(xx, yy, p0, p1))
	return np.clip((width - d) / 1.6, 0, 1)


def glyph_strokes(rng, ox, oy, cw, ch):
	gl = GLYPHS[int(rng.integers(0, len(GLYPHS)))]
	return [((ox + p0[0] * cw, oy + p0[1] * ch), (ox + p1[0] * cw, oy + p1[1] * ch)) for p0, p1 in gl]


def strand(vertical, center, a0, a1, amp, cycles, phase, n=200):
	"""Wavy strand of the knotwork. vertical: runs along y at x = center; else along x at y = center."""
	t = np.linspace(a0, a1, n)
	off = center + amp * np.sin((t - a0) / (a1 - a0) * cycles * 2 * math.pi + phase)
	pts = [(off[i], t[i]) if vertical else (t[i], off[i]) for i in range(n)]
	return [(pts[i], pts[i + 1]) for i in range(n - 1)]


def tile_to(arr, w, h):
	"""Tile a TEX x TEX array (it is tileable) to h x w."""
	return arr[np.arange(h) % arr.shape[0]][:, np.arange(w) % arr.shape[1]]


def apply_carving(img, strokes, width):
	h, w = img.shape[:2]
	m = carve_mask(w, h, strokes, width)
	dark = np.array([0.06, 0.06, 0.07])
	img = img * (1 - 0.9 * m[..., None]) + dark * 0.9 * m[..., None]
	lip = np.roll(m, 2, axis=0) * (1 - m)  # lit lip under the groove
	return img + 0.2 * lip[..., None]


def tex_rune_face(rng, stone):
	"""512 x 1024 face of the runestone: a knotwork frame and five lines of runes (row 0 is the top)."""
	w, h = 512, 1024
	strokes = []
	for cx in (50, w - 50):
		for ph in (0.0, math.pi):
			strokes += strand(True, cx, 70, h - 90, 13, 9, ph)
	for ph in (0.0, math.pi):
		strokes += strand(False, 64, 50, w - 50, 11, 6, ph)
		strokes += strand(False, h - 64, 50, w - 50, 11, 6, ph)
	for line in range(5):
		for i in range(5):
			strokes += glyph_strokes(rng, 105 + i * 68, 150 + line * 165, 44, 100)
	return np.clip(apply_carving(tile_to(stone, w, h), strokes, 4.6), 0, 1)


def tex_pillar(rng, stone):
	"""256 x 1280 shaft of the pillar: three bands, each a knotwork strip, a column of runes and another strip."""
	w, h = 256, 1280
	strokes = []
	for band in range(3):
		y0 = 60 + band * 420
		for ph in (0.0, math.pi):
			strokes += strand(False, y0, 8, w - 8, 9, 4, ph)
			strokes += strand(False, y0 + 340, 8, w - 8, 9, 4, ph + 1.0)
		for i in range(6):
			strokes += glyph_strokes(rng, 104, y0 + 36 + i * 48, 48, 38)
	return np.clip(apply_carving(tile_to(stone, w, h), strokes, 3.6), 0, 1)


def save_png(path, arr):
	img = bpy.data.images.new(os.path.basename(path), arr.shape[1], arr.shape[0], alpha=False)
	rgba = np.ones((arr.shape[0], arr.shape[1], 4), dtype=np.float32)
	rgba[..., :3] = np.clip(arr, 0, 1)
	rgba = rgba[::-1]  # bpy rows start at the bottom
	img.pixels.foreach_set(rgba.ravel())
	img.filepath_raw = path
	img.file_format = "PNG"
	img.save()
	return img


def make_textures(folder):
	os.makedirs(folder, exist_ok=True)
	rng = np.random.default_rng(22)
	stone = tex_stone(rng)
	arrays = {"vard_log": tex_log(rng), "vard_plank": tex_plank(rng), "vard_roof": tex_roof(rng),
		"vard_stone": stone, "vard_rune": tex_rune_face(rng, stone), "vard_pillar": tex_pillar(rng, stone)}
	paths = {}
	for name, arr in arrays.items():
		p = os.path.join(folder, name + ".png")
		save_png(p, arr)
		paths[name] = p
	return paths


# ---------------------------------------------------------------------------------------------
# Geometry collector
# ---------------------------------------------------------------------------------------------
class Geo:
	"""Triangles/quads with per-loop UVs and a material index; flat or smooth per face."""

	def __init__(self):
		self.verts = []
		self.faces = []   # (indices, mat, uvs, smooth)

	def v(self, p):
		self.verts.append(tuple(p))
		return len(self.verts) - 1

	def face(self, pts, mat, uvs, smooth=False):
		idx = [self.v(p) for p in pts]
		self.faces.append((idx, M[mat], uvs, smooth))

	def face_idx(self, idx, mat, uvs, smooth=False):
		self.faces.append((list(idx), M[mat], uvs, smooth))

	def box(self, mat, center, size, rot=None, tile=None, jitter=0.0, rng=None, uvscale=None):
		"""Box with box-projected UVs in meters / tile. rot: 3x3 or 4x4 rotation about the center."""
		t = tile or TILE[mat]
		sx, sy, sz = size
		hx, hy, hz = sx / 2, sy / 2, sz / 2
		c = [Vector((x * hx, y * hy, z * hz)) for z in (-1, 1) for y in (-1, 1) for x in (-1, 1)]
		# c index = x + 2*y + 4*z with signs -1 / +1 mapped to 0 / 1
		if jitter and rng is not None:
			c = [p + Vector((rng.uniform(-jitter, jitter), rng.uniform(-jitter, jitter), rng.uniform(-jitter, jitter))) for p in c]
		r = rot if rot is not None else Matrix.Identity(3)
		r = r.to_3x3()
		cen = Vector(center)
		P = [cen + r @ p for p in c]
		quads = [((0, 2, 3, 1), (0, 0, -1)), ((4, 5, 7, 6), (0, 0, 1)), ((0, 1, 5, 4), (0, -1, 0)),
			((2, 6, 7, 3), (0, 1, 0)), ((0, 4, 6, 2), (-1, 0, 0)), ((1, 3, 7, 5), (1, 0, 0))]
		for qi, n in quads:
			pts = [P[i] for i in qi]
			nl = Vector(n)
			ax = [abs(n[0]), abs(n[1]), abs(n[2])]
			sz_ax = [sx, sy, sz]
			# local axes of the face
			if ax[2] == 1:
				ua, va = 0, 1
			elif ax[1] == 1:
				ua, va = 0, 2
			else:
				ua, va = 1, 2
			loc = [c[i] for i in qi]
			uvs = [((p[ua] + sz_ax[ua] / 2) / t, (p[va] + sz_ax[va] / 2) / t) for p in loc]
			if uvscale:
				uvs = [(u * uvscale[0], v * uvscale[1]) for u, v in uvs]
			self.face(pts, mat, uvs)

	def log(self, mat, p0, p1, r0, r1=None, sides=8, tip=0.0, rng=None, wobble=0.0, tile=None, smooth=True):
		"""Round log from p0 to p1. tip>0 adds a pointed end of that length. Smooth sides, flat caps."""
		t = tile or TILE[mat]
		r1 = r0 if r1 is None else r1
		a = Vector(p0)
		b = Vector(p1)
		axis = (b - a)
		length = axis.length
		axis.normalize()
		up = Vector((0, 0, 1)) if abs(axis.z) < 0.9 else Vector((1, 0, 0))
		ex = axis.cross(up).normalized()
		ey = axis.cross(ex).normalized()
		rings = []
		w = [rng.uniform(-wobble, wobble) if (rng is not None and wobble) else 0.0 for _ in range(sides)]
		for (pc, rr) in ((a, r0), (b, r1)):
			ring = []
			for i in range(sides):
				ang = 2 * math.pi * i / sides
				ring.append(pc + (ex * math.cos(ang) + ey * math.sin(ang)) * (rr + w[i]))
			rings.append(ring)
		circ = 2 * math.pi * max(r0, 0.01)
		base = len(self.verts)
		for ring in rings:
			for p in ring:
				self.v(p)
		for i in range(sides):
			j = (i + 1) % sides
			i0, i1 = base + i, base + j
			i2, i3 = base + sides + j, base + sides + i
			u0 = i / sides * circ / t
			u1 = (i + 1) / sides * circ / t
			self.face_idx([i0, i1, i2, i3], mat, [(0, u0), (0, u1), (length / t, u1), (length / t, u0)], smooth)
		cap_uv = lambda ring: [(0.5 + 0.5 * math.cos(2 * math.pi * k / sides), 0.5 + 0.5 * math.sin(2 * math.pi * k / sides)) for k in range(sides)]
		self.face(list(reversed(rings[0])), mat, list(reversed(cap_uv(rings[0]))))
		if tip > 0:
			tp = b + axis * tip
			for i in range(sides):
				j = (i + 1) % sides
				self.face([rings[1][i], rings[1][j], tp], mat, [(0, 0), (1, 0), (0.5, 1)])
		else:
			self.face(rings[1], mat, cap_uv(rings[1]))

	def extrude(self, mat, pts2d, thickness, plane="XZ", center=(0, 0, 0), taper=1.0, uv_box=None, front_mat=None, tile=None):
		"""Extrude a convex-or-star polygon (list of (a, b)) with thickness; plane XZ extrudes along Y.
		taper scales the back face about the polygon centroid. The front (-Y) face uses front_mat with UVs
		spread over uv_box = (minx, minz, maxx, maxz), otherwise box-projected."""
		t = tile or TILE[mat]
		area = sum(pts2d[i][0] * pts2d[(i + 1) % len(pts2d)][1] - pts2d[(i + 1) % len(pts2d)][0] * pts2d[i][1] for i in range(len(pts2d)))
		if area > 0:  # the faces below assume a clockwise outline in (a, b)
			pts2d = list(reversed(pts2d))
		cx = sum(p[0] for p in pts2d) / len(pts2d)
		cz = sum(p[1] for p in pts2d) / len(pts2d)

		def P(p, d, k):
			a, b = p
			if k != 1.0:
				a = cx + (a - cx) * k
				b = cz + (b - cz) * k
			if plane == "XZ":
				return Vector((center[0] + a, center[1] + d, center[2] + b))
			return Vector((center[0] + d, center[1] + a, center[2] + b))
		n = len(pts2d)
		front = [P(p, -thickness / 2, 1.0) for p in pts2d]
		back = [P(p, thickness / 2, taper) for p in pts2d]
		fm = front_mat or mat
		minx, minz, maxx, maxz = uv_box or (min(p[0] for p in pts2d), min(p[1] for p in pts2d), max(p[0] for p in pts2d), max(p[1] for p in pts2d))
		fuv = [((p[0] - minx) / (maxx - minx), (p[1] - minz) / (maxz - minz)) for p in pts2d]
		# front: fan from the centroid so star-shaped outlines work
		fc = P((cx, cz), -thickness / 2, 1.0)
		fcuv = ((cx - minx) / (maxx - minx), (cz - minz) / (maxz - minz))
		for i in range(n):
			j = (i + 1) % n
			self.face([front[j], front[i], fc], fm, [fuv[j], fuv[i], fcuv])
		bc = P((cx, cz), thickness / 2, taper)
		for i in range(n):
			j = (i + 1) % n
			self.face([back[i], back[j], bc], mat, [(back[i].x / t, back[i].z / t), (back[j].x / t, back[j].z / t), (bc.x / t, bc.z / t)])
		for i in range(n):
			j = (i + 1) % n
			l = (back[i] - front[i]).length
			e = (front[j] - front[i]).length
			self.face([front[i], front[j], back[j], back[i]], mat, [(0, 0), (e / t, 0), (e / t, l / t), (0, l / t)])

	def prism_frustum(self, mat, center, half0, half1, z0, z1, rot=0.0, sides=4, tile=None, grain_up=False):
		"""Tapered prism (square for sides=4, octagon for 8) from z0 to z1; halves are the circumradius-ish size."""
		t = tile or TILE[mat]
		ring0, ring1 = [], []
		for i in range(sides):
			ang = rot + 2 * math.pi * (i + 0.5) / sides if sides == 4 else rot + 2 * math.pi * i / sides
			ca, sa = math.cos(ang), math.sin(ang)
			ring0.append(Vector((center[0] + ca * half0, center[1] + sa * half0, z0)))
			ring1.append(Vector((center[0] + ca * half1, center[1] + sa * half1, z1)))
		for i in range(sides):
			j = (i + 1) % sides
			w0 = (ring0[j] - ring0[i]).length
			h = math.hypot(z1 - z0, half0 - half1)
			uvs = [(0, 0), (0, w0 / t), (h / t, w0 / t), (h / t, 0)] if grain_up else [(0, 0), (w0 / t, 0), (w0 / t, h / t), (0, h / t)]
			self.face([ring0[i], ring0[j], ring1[j], ring1[i]], mat, uvs)
		self.face(list(reversed(ring0)), mat, [(p.x / t, p.y / t) for p in reversed(ring0)])
		self.face(ring1, mat, [(p.x / t, p.y / t) for p in ring1])

	def to_object(self, name, mats):
		mesh = bpy.data.meshes.new(name)
		bm = bmesh.new()
		bverts = [bm.verts.new(v) for v in self.verts]
		uv_layer = bm.loops.layers.uv.new("UVMap")
		for idx, mat, uvs, smooth in self.faces:
			try:
				f = bm.faces.new([bverts[i] for i in idx])
			except ValueError:
				continue
			f.material_index = mat
			f.smooth = smooth
			for loop, uv in zip(f.loops, uvs):
				loop[uv_layer].uv = uv
		bm.normal_update()
		bm.to_mesh(mesh)
		bm.free()
		for mt in mats:
			mesh.materials.append(mt)
		obj = bpy.data.objects.new(name, mesh)
		bpy.context.scene.collection.objects.link(obj)
		return obj

	def tris(self):
		return sum(len(f[0]) - 2 for f in self.faces)


def rotz(a):
	return Matrix.Rotation(a, 3, "Z")


def rotx(a):
	return Matrix.Rotation(a, 3, "X")


def roty(a):
	return Matrix.Rotation(a, 3, "Y")


# ---------------------------------------------------------------------------------------------
# Materials
# ---------------------------------------------------------------------------------------------
def make_materials(tex_paths):
	mats = []
	for name in MAT_NAMES:
		mat = bpy.data.materials.new(name)
		mat.use_nodes = True
		nt = mat.node_tree
		bsdf = nt.nodes["Principled BSDF"]
		bsdf.inputs["Roughness"].default_value = 0.92
		if name in tex_paths:
			tn = nt.nodes.new("ShaderNodeTexImage")
			tn.image = bpy.data.images.load(tex_paths[name])
			nt.links.new(tn.outputs["Color"], bsdf.inputs["Base Color"])
		elif name == "vard_iron":
			bsdf.inputs["Base Color"].default_value = (0.045, 0.047, 0.052, 1)
			bsdf.inputs["Metallic"].default_value = 0.7
			bsdf.inputs["Roughness"].default_value = 0.55
		elif name == "vard_coal":
			bsdf.inputs["Base Color"].default_value = (0.08, 0.03, 0.02, 1)
			bsdf.inputs["Emission Color"].default_value = (1.0, 0.45, 0.12, 1)
			bsdf.inputs["Emission Strength"].default_value = 3.0
		mats.append(mat)
	return mats


# ---------------------------------------------------------------------------------------------
# Pieces. Each builder returns {node_name: Geo}. Z-up, front toward -Y, origin on the ground.
# ---------------------------------------------------------------------------------------------
def head_profile():
	"""Carved ridge head (profile in the x-z plane, x forward = outward, z up): a beast with a long snout,
	a flaring jaw and two ears."""
	return [(0.0, 0.0), (0.18, 0.35), (0.12, 0.75), (0.28, 1.05), (0.12, 1.3), (0.34, 1.62), (0.48, 1.38),
		(0.62, 1.52), (0.74, 1.2), (1.05, 1.1), (1.12, 0.95), (0.8, 0.9), (0.78, 0.78), (0.9, 0.7),
		(0.66, 0.58), (0.45, 0.62), (0.4, 0.3), (0.36, 0.0)]


def build_longhouse(lod):
	rng = np.random.default_rng(220)
	g = Geo()
	L, W = 14.0, 6.0          # wall rectangle
	hw, hl = W / 2, L / 2
	rad = 0.17
	wall_top = 1.42
	# stone footing: rough blocks around the base
	n_x = int(L / 0.9)
	n_y = int(W / 0.9)
	if lod == 0:
		for i in range(n_x + 1):
			x = -hl + i * L / n_x
			for sy in (-hw - 0.05, hw + 0.05):
				g.box("vard_stone", (x, sy, 0.13), (0.95, 0.5, 0.3 + rng.uniform(0, 0.08)), rot=rotz(rng.uniform(-0.06, 0.06)), jitter=0.03, rng=rng)
		for i in range(n_y + 1):
			y = -hw + i * W / n_y
			for sx in (-hl - 0.05, hl + 0.05):
				g.box("vard_stone", (sx, y, 0.13), (0.5, 0.95, 0.3 + rng.uniform(0, 0.08)), rot=rotz(rng.uniform(-0.06, 0.06)), jitter=0.03, rng=rng)
	else:
		g.box("vard_stone", (0, 0, 0.14), (L + 0.9, W + 0.9, 0.3))
	# log courses: long walls run along x, gable walls along y, notched at the corners (ends stick out)
	courses = int((wall_top - 0.3) / (2 * rad))
	for k in range(courses):
		z = 0.3 + rad + k * 2 * rad
		ext = 0.28 + (0.04 if k % 2 else 0.0)
		if lod == 0:
			for sy in (-hw, hw):
				g.log("vard_log", (-hl - ext, sy, z), (hl + ext, sy, z), rad, sides=8, rng=rng, wobble=0.012)
			for sx in (-hl, hl):
				if sx < 0:   # the -X gable has the door: two halves with the opening between
					g.log("vard_log", (sx, -hw - ext, z), (sx, -0.66, z), rad, sides=8, rng=rng, wobble=0.012)
					g.log("vard_log", (sx, 0.66, z), (sx, hw + ext, z), rad, sides=8, rng=rng, wobble=0.012)
				else:
					g.log("vard_log", (sx, -hw - ext, z), (sx, hw + ext, z), rad, sides=8, rng=rng, wobble=0.012)
	if lod == 1:
		g.box("vard_log", (0, 0, 0.3 + courses * rad), (L + 0.5, W + 0.5, courses * 2 * rad), tile=0.7)
	# timber gable ends: vertical boards from the top logs up to the roof
	ridge_z = 5.4
	eave_z, eave_y = 0.9, 3.55
	for sx in (-hl, hl):
		base_z = 0.3 + courses * 2 * rad
		tri = [(-hw, base_z - 0.02), (hw, base_z - 0.02), (0.0, ridge_z - 0.12)]
		g.extrude("vard_plank", tri, 0.22, "YZ", center=(sx, 0, 0), tile=1.2)
	# roof: overlapping rows of planks along the slope, on both sides
	run = eave_y
	rise = ridge_z - eave_z
	slope_len = math.hypot(run, rise)
	ang = math.atan2(rise, run)
	rows = 12 if lod == 0 else 4
	row_h = slope_len / rows
	roof_len = L + 1.5
	for side in (-1, 1):
		for r in range(rows):
			s_mid = (r + 0.5) * row_h
			# from the eave (s=0) up to the ridge (s=slope_len)
			y = side * (eave_y - s_mid * math.cos(ang))
			z = eave_z + s_mid * math.sin(ang)
			rot = rotx(-side * ang) if side == -1 else rotx(ang)
			# a slab whose long side follows the slope; lower rows overlap the ones above (steps outward)
			lift = 0.035 * (rows - r) if lod == 0 else 0.0
			off = Vector((0, 0, 0))
			n_dir = Vector((0, side * math.sin(ang), math.cos(ang)))
			c = Vector((0, y, z)) + n_dir * (0.09 + (0.035 if r % 2 == 0 else 0.0) * (1 if lod == 0 else 0))
			size = (roof_len, 0.14, row_h * (1.18 if lod == 0 else 1.05))
			g.box("vard_roof", c, size, rot=rot_slope(side, ang), tile=1.3, uvscale=None)
	# ridge cap beam and smoke louvre
	g.box("vard_log", (0, 0, ridge_z + 0.05), (roof_len + 0.2, 0.34, 0.26), tile=0.6)
	if lod == 0:
		g.box("vard_plank", (0, 0, ridge_z + 0.4), (1.6, 0.9, 0.45), tile=1.0)
		g.extrude("vard_plank", [(-0.9, 0.0), (0.9, 0.0), (0.0, 0.5)], 0.9, "XZ", center=(0, 0, ridge_z + 0.6), tile=1.0)
		# ridge heads
		for sx in (-1, 1):
			prof = [(sx * x, z) for (x, z) in head_profile()]
			if sx == 1:
				prof = list(reversed(prof))
			# thick and tapering toward the snout: seen from the gable it reads as a wedge, not as a cross
			g.extrude("vard_log", prof, 0.44, "XZ", center=(sx * (roof_len / 2 + 0.08), 0, ridge_z + 0.05), taper=0.7, tile=0.6)
		# rafter ends sticking out on the gable overhang (bargeboards)
		for side in (-1, 1):
			for sx in (-1, 1):
				a = Vector((sx * (hl + 0.1), side * 0.1, ridge_z + 0.0))
				b = Vector((sx * (hl + 0.1), side * (eave_y + 0.1), eave_z - 0.02))
				g.log("vard_log", a, b, 0.07, sides=6, tile=0.5)
	# door in the -X gable, in front of the planked wall: frame posts, lintel, leaf with iron straps
	dx = -hl - 0.22
	if lod == 0:
		for sy in (-0.68, 0.68):
			g.log("vard_log", (dx, sy, 0.1), (dx, sy, 2.3), 0.1, 0.09, sides=8, rng=rng, wobble=0.01)
		g.box("vard_log", (dx, 0, 2.34), (0.24, 1.62, 0.2), tile=0.6)
		g.box("vard_plank", (dx, 0, 1.08), (0.07, 1.16, 2.04), tile=1.0)
		for z in (0.55, 1.6):
			g.box("vard_iron", (dx - 0.05, 0, z), (0.03, 1.12, 0.08))
		for sy in (-0.45, 0.45):
			g.box("vard_iron", (dx - 0.05, sy, 1.08), (0.03, 0.06, 1.7))
		g.box("vard_stone", (dx - 0.35, 0, 0.08), (0.9, 1.6, 0.16), jitter=0.02, rng=rng, tile=1.5)
		# two carved posts flanking the gable end
		for sy in (-1.7, 1.7):
			g.log("vard_log", (dx - 0.12, sy, 0.0), (dx - 0.12, sy, 2.6), 0.14, 0.12, sides=8, rng=rng, wobble=0.012)
			g.box("vard_log", (dx - 0.12, sy, 2.72), (0.32, 0.32, 0.22), tile=0.5)
	else:
		g.box("vard_plank", (dx, 0, 1.08), (0.1, 1.3, 2.04), tile=1.0)
	return {"Longhouse": g}


def rot_slope(side, ang):
	"""Rotation about X that turns a slab's local Z along the roof slope of that side (-1 = the -Y slope)."""
	return rotx(-side * (ang - math.pi / 2))


def build_longhouse_collision():
	g = Geo()
	g.box("vard_log", (0, 0, 0.75), (14.8, 6.3, 1.5))
	# roof prism approximated with two tilted slabs
	run, rise = 3.55, 4.5
	ang = math.atan2(rise, run)
	slope = math.hypot(run, rise)
	for side in (-1, 1):
		y = side * run / 2
		z = 0.9 + rise / 2
		g.box("vard_roof", (0, y, z), (15.2, 0.3, slope), rot=rot_slope(side, ang))
	g.box("vard_plank", (0, 0, 2.2), (14.4, 3.0, 3.4))
	return g


def runestone_outline(rng):
	pts = [(-0.62, 0.0), (-0.7, 0.8), (-0.62, 1.7), (-0.72, 2.5), (-0.5, 3.1), (-0.2, 3.35), (0.15, 3.2), (0.5, 3.4),
		(0.62, 2.6), (0.7, 1.6), (0.64, 0.7), (0.72, 0.0)]
	return [(x + rng.uniform(-0.02, 0.02), z) for x, z in pts]


def build_runestone(lod):
	rng = np.random.default_rng(221)
	g = Geo()
	pts = runestone_outline(rng)
	# the stone slab: face toward -Y with the rune texture, rest rough granite, back tapers inward
	g.extrude("vard_stone", pts, 0.55, "XZ", center=(0, 0, 0), taper=0.88, uv_box=(-0.75, 0.0, 0.75, 3.45), front_mat="vard_rune", tile=1.8)
	# buried foot and a few packed stones at its base
	for i in range(5):
		a = -0.9 + i * 0.45
		g.box("vard_stone", (a, rng.uniform(-0.3, 0.3), 0.1), (rng.uniform(0.35, 0.6), rng.uniform(0.35, 0.55), rng.uniform(0.2, 0.38)),
			rot=rotz(rng.uniform(0, 3)), jitter=0.04, rng=rng, tile=1.0)
	return {"Runestone": g}


def build_runestone_collision():
	g = Geo()
	g.box("vard_stone", (0, 0, 1.7), (1.35, 0.7, 3.4))
	g.box("vard_stone", (0, 0, 0.2), (2.2, 1.2, 0.4))
	return g


def log_wall(g, rng, x0, x1, y, count, h_lo, h_hi, r=0.17, tip=0.45, wobble=0.015):
	"""Row of sharpened logs along x at depth y, from the ground (buried 0.6 m) to heights in [h_lo, h_hi]."""
	for i in range(count):
		x = x0 + (i + 0.5) * (x1 - x0) / count
		h = rng.uniform(h_lo, h_hi)
		lean = rng.uniform(-0.015, 0.015)
		g.log("vard_log", (x, y, -0.6), (x + lean * h, y + rng.uniform(-0.02, 0.02), h - tip), r, r * 0.92, sides=8, tip=tip, rng=rng, wobble=wobble, smooth=False)


def build_palisade_section(lod):
	rng = np.random.default_rng(222)
	g = Geo()
	W = 4.0
	log_wall(g, rng, -W / 2, W / 2, 0.0, 11 if lod == 0 else 8, 4.3, 4.9, tip=0.5 if lod == 0 else 0.35)
	# rails on the inner (+Y) side, lashed
	for z in (1.0, 3.2):
		g.box("vard_log", (0, 0.25, z), (W + 0.1, 0.16, 0.18), tile=0.6)
		if lod == 0:
			for x in np.linspace(-W / 2 + 0.2, W / 2 - 0.2, 6):
				g.box("vard_iron", (x, 0.17, z), (0.07, 0.04, 0.24))
	# walkway on the inner side at 2.7 m: planks, posts and braces
	g.box("vard_plank", (0, 1.05, 2.62), (W, 1.5, 0.12), tile=1.0)
	for x in (-W / 2 + 0.25, W / 2 - 0.25):
		g.log("vard_log", (x, 1.7, -0.3), (x, 1.7, 2.58), 0.11, sides=6, tile=0.6)
		g.log("vard_log", (x, 1.65, 1.2), (x, 0.3, 2.5), 0.06, sides=5, tile=0.6)
	return {"PalisadeSection": g}


def build_palisade_section_collision():
	g = Geo()
	g.box("vard_log", (0, 0, 2.2), (4.0, 0.45, 4.4))
	g.box("vard_plank", (0, 1.05, 2.62), (4.0, 1.5, 0.14))
	return g


def build_palisade_gate(lod):
	rng = np.random.default_rng(223)
	g = Geo()
	leaves = {"GateLeafL": Geo(), "GateLeafR": Geo()}
	gw = 2.0             # half opening
	post_x = gw + 0.45
	# wings of logs on both sides
	for sx in (-1, 1):
		x0 = sx * (post_x + 0.45)
		x1 = sx * (post_x + 0.45 + 2.6)
		a, b = sorted((x0, x1))
		log_wall(g, rng, a, b, 0.0, 7 if lod == 0 else 5, 4.3, 4.8, tip=0.5 if lod == 0 else 0.35)
		for z in (1.0, 3.2):
			g.box("vard_log", ((a + b) / 2, 0.25, z), (b - a, 0.16, 0.18), tile=0.6)
		g.box("vard_plank", ((a + b) / 2, 1.05, 2.62), (b - a, 1.5, 0.12), tile=1.0)
	# gate posts: tapered square timbers on stone plinths with carved heads
	for sx in (-1, 1):
		x = sx * post_x
		g.box("vard_stone", (x, 0, 0.18), (1.35, 1.35, 0.5), rot=rotz(0.04 * sx), jitter=0.03, rng=rng, tile=1.8)
		g.prism_frustum("vard_log", (x, 0), 0.88, 0.74, 0.4, 6.4, rot=0.0, tile=0.9, grain_up=True)
		if lod == 0:
			prof = [(-0.36, 0.0), (0.36, 0.0), (0.3, 0.45), (0.19, 0.85), (0.0, 1.3), (-0.19, 0.85), (-0.3, 0.45)]   # a spear-point finial
			g.extrude("vard_log", prof, 0.6, "XZ", center=(x, 0, 6.4), taper=0.7, tile=0.7)
			for z in (2.2, 5.4):
				w_iron = 1.26 - 0.2 * (z / 6.0)
				g.box("vard_iron", (x, 0, z), (w_iron, w_iron, 0.08))
	# lintel with carved ends, and the gallery above
	g.box("vard_log", (0, 0, 4.55), (2 * post_x + 0.5, 0.55, 0.55), tile=0.8)
	for sx in (-1, 1):
		g.log("vard_log", (sx * (post_x + 0.2), -0.28, 4.55), (sx * (post_x + 0.2), -0.7, 4.55), 0.22, 0.16, sides=8)
	g.box("vard_plank", (0, 0.2, 5.6), (2 * post_x + 0.6, 1.4, 0.14), tile=1.0)
	for sy in (-0.55, 0.95):
		g.box("vard_log", (0, sy, 6.1), (2 * post_x + 0.4, 0.12, 0.14), tile=0.6)
		for x in np.linspace(-post_x + 0.3, post_x - 0.3, 5):
			g.log("vard_log", (x, sy, 5.65), (x, sy, 6.1), 0.055, sides=5, tile=0.5)
	# leaves in their own nodes. Each node's origin is the hinge (at x = +-gw); the geometry runs toward the center
	for name, sx in (("GateLeafL", -1), ("GateLeafR", 1)):
		lg = leaves[name]
		dr = -sx          # direction from the hinge toward the center
		w = gw - 0.03
		h = 4.15
		n = 6
		for i in range(n):
			px = dr * (i + 0.5) * w / n
			lg.box("vard_plank", (px, 0, h / 2 + 0.1), (w / n - 0.012, 0.16, h), tile=1.0)
		for z in (0.7, 2.1, 3.5):
			lg.box("vard_iron", (dr * w / 2, -0.1, z), (w, 0.04, 0.16))
		d = math.atan2(h - 0.8, w)
		lg.box("vard_log", (dr * w / 2, -0.12, h / 2 + 0.1), (math.hypot(w, h - 0.8), 0.07, 0.16), rot=roty(-d * dr), tile=0.6)
		lg.box("vard_iron", (dr * 0.08, -0.14, 0.9), (0.14, 0.05, 0.14))
		lg.box("vard_iron", (dr * w * 0.92, -0.12, 1.4), (0.16, 0.06, 0.16))
	return {"PalisadeGate": g, **leaves}, post_x, gw


def build_palisade_gate_collision(post_x, gw):
	g = Geo()
	for sx in (-1, 1):
		g.box("vard_log", (sx * (post_x + 1.75), 0.1, 2.35), (2.6 + 0.9, 0.5, 4.9))
		g.box("vard_log", (sx * post_x, 0, 3.4), (1.25, 1.25, 6.8))
	g.box("vard_log", (0, 0, 4.55), (2 * post_x, 0.6, 0.6))
	g.box("vard_plank", (0, 0.2, 5.62), (2 * post_x + 0.6, 1.4, 0.18))
	return g


def build_gate_leaves_collision(gw):
	g = Geo()
	g.box("vard_plank", (0, 0, 2.2), (2 * gw, 0.25, 4.3))
	return g


def build_pillar(lod):
	rng = np.random.default_rng(224)
	g = Geo()
	# stepped base (octagons)
	z = -0.2
	for r, h in ((2.7, 0.35), (2.2, 0.35), (1.7, 0.35)):
		g.prism_frustum("vard_stone", (0, 0), r, r * 0.97, z, z + h, rot=math.pi / 8, sides=8, tile=1.8)
		z += h
	base_top = z
	# shaft: tapered square, faces carry the rune bands (vard_pillar)
	shaft_h = 6.2
	h0, h1 = 0.62, 0.42
	pts_bot = []
	# build the four faces by hand to map the rune texture once per face
	ring0 = [Vector((sx * h0, sy * h0, base_top)) for sx, sy in ((-1, -1), (1, -1), (1, 1), (-1, 1))]
	ring1 = [Vector((sx * h1, sy * h1, base_top + shaft_h)) for sx, sy in ((-1, -1), (1, -1), (1, 1), (-1, 1))]
	for i in range(4):
		j = (i + 1) % 4
		g.face([ring0[i], ring0[j], ring1[j], ring1[i]], "vard_pillar", [(0, 0), (1, 0), (1, 1), (0, 1)])
	# collar bands and the capital
	for zc, hh, ext in ((base_top + 0.0, 0.16, 0.16), (base_top + shaft_h * 0.5, 0.1, 0.1), (base_top + shaft_h - 0.35, 0.18, 0.14)):
		half = h0 + (h1 - h0) * ((zc - base_top) / shaft_h) + ext
		g.box("vard_stone", (0, 0, zc + hh / 2), (2 * half, 2 * half, hh), tile=1.4)
	cap_z = base_top + shaft_h
	g.box("vard_stone", (0, 0, cap_z + 0.1), (1.35, 1.35, 0.4), tile=1.5)
	if lod == 0:
		# four horns on the capital and a ring of fangs
		for k in range(4):
			a = k * math.pi / 2 + math.pi / 4
			dx, dy = math.cos(a), math.sin(a)
			prof = [(0.0, 0.0), (0.18, 0.0), (0.4, 0.5), (0.52, 0.95), (0.3, 0.55), (0.0, 0.2)]
			rot_pts = prof
			g.log("vard_stone", (dx * 0.55, dy * 0.55, cap_z + 0.3), (dx * 0.95, dy * 0.95, cap_z + 0.95), 0.1, 0.07, sides=6, tip=0.25, tile=1.2)
		g.log("vard_stone", (0, 0, cap_z + 0.3), (0, 0, cap_z + 1.15), 0.2, 0.1, sides=8, tip=0.5, tile=1.2)
	else:
		g.log("vard_stone", (0, 0, cap_z + 0.3), (0, 0, cap_z + 1.15), 0.2, 0.1, sides=6, tip=0.5, tile=1.2)
	# fallen stones around the base
	if lod == 0:
		for i in range(7):
			a = rng.uniform(0, 2 * math.pi)
			r = rng.uniform(2.8, 3.1)
			g.box("vard_stone", (math.cos(a) * r, math.sin(a) * r, 0.1), (rng.uniform(0.3, 0.55),) * 3, rot=rotz(a), jitter=0.04, rng=rng, tile=1.0)
	# the brazier of the toast, 3.4 m in front of the pillar (toward -Y): stone drum, iron bowl on three legs
	bz = Geo()
	bx, by = 0.0, -4.0
	bz.prism_frustum("vard_stone", (bx, by), 0.62, 0.55, 0, 0.5, rot=math.pi / 8, sides=8, tile=1.4)
	for k in range(3):
		a = k * 2 * math.pi / 3
		bz.log("vard_iron", (bx + math.cos(a) * 0.5, by + math.sin(a) * 0.5, 0.5), (bx + math.cos(a) * 0.28, by + math.sin(a) * 0.28, 1.0), 0.04, sides=5, tile=1.0)
	bz.prism_frustum("vard_iron", (bx, by), 0.42, 0.62, 0.95, 1.25, rot=math.pi / 8, sides=8, tile=1.0)
	bz.log("vard_coal", (bx, by, 1.12), (bx, by, 1.32), 0.5, 0.3, sides=8, tip=0.12, rng=rng, wobble=0.05, tile=1.0)
	return {"GranvikPillar": g, "Brazier": bz}, (bx, by)


def build_pillar_collision(bpos):
	g = Geo()
	g.box("vard_stone", (0, 0, 0.53), (4.9, 4.9, 1.06))
	g.box("vard_stone", (0, 0, 4.2), (1.5, 1.5, 6.4))
	g.box("vard_stone", (bpos[0], bpos[1], 0.6), (1.2, 1.2, 1.2))
	return g


# ---------------------------------------------------------------------------------------------
# Assembly and export
# ---------------------------------------------------------------------------------------------
def clear_scene():
	for o in list(bpy.data.objects):
		bpy.data.objects.remove(o, do_unlink=True)


def export(piece, out_dir, blend_dir):
	path = os.path.join(out_dir, piece + ".glb")
	bpy.ops.object.select_all(action="SELECT")
	bpy.ops.export_scene.gltf(filepath=path, export_format="GLB", export_yup=True, export_apply=True,
		export_animations=False, export_image_format="NONE", export_texcoords=True, export_normals=True,
		use_selection=True)
	if blend_dir:
		os.makedirs(blend_dir, exist_ok=True)
		bpy.ops.wm.save_as_mainfile(filepath=os.path.join(blend_dir, piece + ".blend"), copy=True)


def main():
	argv = sys.argv[sys.argv.index("--") + 1:] if "--" in sys.argv else []
	ap = argparse.ArgumentParser()
	ap.add_argument("--out", default=DEFAULT_OUT)
	ap.add_argument("--blend", default="")
	ap.add_argument("--only", default="")
	args = ap.parse_args(argv)
	out = os.path.abspath(args.out)
	tex_dir = os.path.join(out, "textures")
	os.makedirs(out, exist_ok=True)
	bpy.ops.wm.read_factory_settings(use_empty=True)
	tex_paths = make_textures(tex_dir)
	mats = make_materials(tex_paths)
	only = set(x for x in args.only.split(",") if x)

	def wanted(n):
		return not only or n in only

	def emit(piece, nodes, collision, lods=(0,)):
		clear_scene()
		tris = {}
		for name, geo in nodes.items():
			for lod, g in (geo.items() if isinstance(geo, dict) else [(None, geo)]):
				node_name = name if lod is None else "%s_LOD%d" % (name, lod)
				obj = g.to_object(node_name, mats)
				obj.location = LOCATIONS.get(name, (0, 0, 0))
				tris[node_name] = g.tris()
		if collision:
			for cname, cg in collision.items():
				cg.to_object(cname, mats[:1])
				tris[cname] = cg.tris()
		export(piece, out, args.blend and os.path.join(os.path.abspath(args.blend)))
		print("PIECE %s %s" % (piece, tris))

	if wanted("longhouse"):
		emit("longhouse", {"Longhouse": {0: build_longhouse(0)["Longhouse"], 1: build_longhouse(1)["Longhouse"]}},
			{"Longhouse-colonly": build_longhouse_collision()})
	if wanted("runestone"):
		emit("runestone", {"Runestone": {0: build_runestone(0)["Runestone"]}}, {"Runestone-colonly": build_runestone_collision()})
	if wanted("palisade_section"):
		emit("palisade_section", {"PalisadeSection": {0: build_palisade_section(0)["PalisadeSection"], 1: build_palisade_section(1)["PalisadeSection"]}},
			{"PalisadeSection-colonly": build_palisade_section_collision()})
	if wanted("palisade_gate"):
		(nodes0, px, gw) = build_palisade_gate(0)
		(nodes1, _px, _gw) = build_palisade_gate(1)
		emit("palisade_gate", {"PalisadeGate": {0: nodes0["PalisadeGate"], 1: nodes1["PalisadeGate"]},
			"GateLeafL": nodes0["GateLeafL"], "GateLeafR": nodes0["GateLeafR"]},
			{"PalisadeGate-colonly": build_palisade_gate_collision(px, gw), "GateLeaves-colonly": build_gate_leaves_collision(gw)})
	if wanted("granvik_pillar"):
		nodes0, bpos = build_pillar(0)
		nodes1, _ = build_pillar(1)
		emit("granvik_pillar", {"GranvikPillar": {0: nodes0["GranvikPillar"], 1: nodes1["GranvikPillar"]}, "Brazier": nodes0["Brazier"]},
			{"GranvikPillar-colonly": build_pillar_collision(bpos)})


main()
