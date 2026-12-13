"""Builds Eldmark's wolf and its small quadruped skeleton from scratch and exports it to glTF (GLB).

Usage (Blender 5.2 headless, from the repo root):

    blender --background --factory-startup --python tools/blender/build_wolf.py -- \
        [--out assets/models/creatures/wolf] [--blend build/wolf/wolf.blend]

Writes `wolf.glb` (mesh, skeleton and the nine clips) and the three recolors of the fur texture
(`textures/wolf_gray.png`, `wolf_frost.png`, `wolf_ash.png`). Everything is original: no mesh, rig or
animation comes from a pack (the Quaternius Bestiary is QAL and cannot be redistributed, docs/art.md 6.4).
The skeleton is the "small quadruped" one of ART-78: the wolf, the boar and the deer are meant to share it
(the boar and the deer will only change the mesh and the proportions of the bone lengths).

Model convention (Blender, Z up; the exporter turns it into glTF +Y up):
- The wolf looks toward Blender -Y, which is glTF +Z (the same as the Quaternius characters). The scene
  that wraps it in Godot turns it 180 degrees so it looks toward -Z, Godot's forward.
- The origin is on the ground, under the body. The wolf stands about 1.0 m at the withers (the hips are lower, 0.88 m)
  and 2.6 m from nose to the tip of the tail (heroic proportions: bigger head and thicker legs than a real one).
- Skeleton: `root` > `hips` > `spine` > `chest` > `neck` > `head` (> `jaw`, `ear_l`, `ear_r`),
  `tail1-3` on the hips, the front legs `upper_f / lower_f / foot_f` (_l and _r) on the chest and the hind
  legs `upper_b / lower_b / foot_b` on the hips.
- No clip moves the animal across the ground: movement belongs to the shared simulation. Only the clips
  of a lunge (`Bite`) and the fall (`Death`) shift `root` a little, inside the clip.

Clips (30 fps, keys on frames 0..N, a loop of N frames lasts N / 30 s and its last key repeats the first pose):
Idle_Loop, Walk_Loop, Trot_Loop, Run_Loop, Bite, Leap, Hit, Death and Howl. The `_Loop` suffix makes Godot's
importer loop them. Contact instants at speed 1.0, which the sheet of docs/npcs.md 3.3 calls preparation:
`Bite` closes the jaws at 0.45 s ("bite 6 (0.45)") and `Leap` crouches until 0.38 s, flies (an arc only
vertical on `root`: the simulation moves the 6 m) and lands with the jaws closing at 0.70 s ("leap 6 m 12
(0.70)"); no playback speed is needed. Clip lengths: Bite 0.93 s, Leap 1.10 s.

Weights are computed here (inverse distance to the bone segments among the candidates of each piece), so
the result is identical on every run. The fur is painted in two UV domains of one 512 px texture: the torso, head,
mane and tail use the profile (y, z) of the animal (belly light, back dark, bridge of the nose and ears dark,
muzzle and throat light, tail darkening to a black tip), and the legs use a ramp from the flank color to the light
color, so that the light fur is on the inner face and from the wrist or hock down and fades in smoothly (a
profile projection cannot tell the inner face of a leg from the outer one). The eyes, nose, fangs, tongue and
claws are single texels of a palette strip at the top of the texture.

Wolf v2 (what changed after the first strips): a short, tall, wedge-shaped muzzle with a marked stop, a wider skull,
cheek ruff and shorter, wider ears; a thick mane joining head and shoulders, a deep chest (lowest part of the
body), a tucked-up belly and withers higher than the hips; thicker legs that flare out of the torso (no plates);
a bushy tail that hangs low at rest with a dark tip; `Death` ends lying on the side with the legs stretched out;
and the travel gaits are built with their feet planted (below).

Gait design speeds (m/s), the speed at which the planted foot does not move relative to the ground:
    Walk 0.48, Trot 1.15, Run 2.00
(`DESIGN_SPEEDS` below; `CreatureVisual.DESIGN_SPEED` repeats them and scales the playback by real speed / design
speed, and `tests/test_creature_visual.gd` checks on the glb that the planted foot of each gait moves less than 3 cm).
Each is the stance travel of the foot in the body frame (0.40 m) divided by the stance time (duty * cycle length):
the stride is speed * cycle length (Walk 0.58 m, Trot 0.92 m, Run 1.33 m) and the duty factors are 0.70, 0.44 and 0.30.
The legs are solved by a small numeric IK on the toe (`solve_leg`, `finish_gait`), so the stance is exact and the swing follows a
lifted arc; the body dips (`dip`) so the legs stay bent enough to reach.
"""

import argparse
import math
import os
import sys

import bmesh
import bpy
import numpy as np
from mathutils import Euler, Matrix, Vector

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))

FPS = 30

# --- Skeleton (Blender meters, the wolf looks toward -Y) --------------------------------------------


def _leg_bones(side: str, sx: float) -> dict:
	return {
		"upper_f_" + side: ((sx * 0.17, -0.45, 0.62), (sx * 0.17, -0.40, 0.38), "chest"),
		"lower_f_" + side: ((sx * 0.17, -0.40, 0.38), (sx * 0.17, -0.44, 0.14), "upper_f_" + side),
		"foot_f_" + side: ((sx * 0.17, -0.44, 0.14), (sx * 0.17, -0.52, 0.02), "lower_f_" + side),
		"upper_b_" + side: ((sx * 0.18, 0.38, 0.60), (sx * 0.18, 0.22, 0.38), "hips"),
		"lower_b_" + side: ((sx * 0.18, 0.22, 0.38), (sx * 0.18, 0.42, 0.22), "upper_b_" + side),
		"foot_b_" + side: ((sx * 0.18, 0.42, 0.22), (sx * 0.18, 0.36, 0.02), "lower_b_" + side),
	}


# name: (head, tail, parent)
BONES: dict = {
	"root": ((0, 0, 0), (0, 0, 0.12), None),
	"hips": ((0, 0.40, 0.64), (0, 0.12, 0.67), "root"),
	"spine": ((0, 0.12, 0.67), (0, -0.20, 0.70), "hips"),
	"chest": ((0, -0.20, 0.70), (0, -0.55, 0.75), "spine"),
	"neck": ((0, -0.55, 0.75), (0, -0.84, 0.92), "chest"),
	"head": ((0, -0.84, 0.92), (0, -1.12, 0.88), "neck"),
	"jaw": ((0, -1.00, 0.80), (0, -1.28, 0.77), "head"),
	"ear_l": ((0.08, -0.98, 1.03), (0.11, -0.97, 1.20), "head"),
	"ear_r": ((-0.08, -0.98, 1.03), (-0.11, -0.97, 1.20), "head"),
	"tail1": ((0, 0.52, 0.64), (0, 0.78, 0.58), "hips"),
	"tail2": ((0, 0.78, 0.58), (0, 1.02, 0.46), "tail1"),
	"tail3": ((0, 1.02, 0.46), (0, 1.24, 0.32), "tail2"),
}
BONES.update(_leg_bones("l", 1.0))
BONES.update(_leg_bones("r", -1.0))
BONE_ORDER = list(BONES.keys())

# --- Texture ----------------------------------------------------------------------------------------

TEX = 512
# Two UV domains in one texture. Domain A (v < GRAD_V0) is the profile projection: u from y, v from z.
# Domain B (GRAD_V0 <= v < PALETTE_V) is a ramp from the flank color to the light color that the legs use:
# each leg vertex picks its v from how far it is toward the inner face and toward the wrist or hock, so the
# light fur fades in smoothly (a profile projection cannot tell the inner face of a leg from the outer one).
# The top strip (v >= PALETTE_V) is the palette of single colors.
Y_MIN, Y_MAX = -1.45, 1.45
Z_MAX = 1.3
A_SCALE = 0.78
GRAD_V0 = 0.80
PALETTE_V = 0.92
PAL = {"eye": 0.06, "nose": 0.18, "fang": 0.30, "mouth": 0.42, "claw": 0.54, "inner_ear": 0.66}

VARIANTS = {
	# back, mid, belly, muzzle/leg tint, ear/tail-tip dark
	"gray": ((0.26, 0.26, 0.28), (0.50, 0.48, 0.45), (0.80, 0.77, 0.71), (0.86, 0.83, 0.77), (0.10, 0.10, 0.11)),
	"frost": ((0.52, 0.60, 0.70), (0.76, 0.83, 0.90), (0.95, 0.97, 1.00), (0.97, 0.98, 1.00), (0.30, 0.38, 0.50)),
	"ash": ((0.36, 0.25, 0.15), (0.62, 0.47, 0.28), (0.86, 0.74, 0.52), (0.88, 0.78, 0.58), (0.15, 0.10, 0.07)),
}
PALETTE_COLORS = {
	"eye": (0.95, 0.62, 0.08), "nose": (0.04, 0.04, 0.05), "fang": (0.96, 0.94, 0.86),
	"mouth": (0.55, 0.14, 0.17), "claw": (0.10, 0.09, 0.09), "inner_ear": (0.62, 0.40, 0.38),
}


def _smooth_noise(rng: np.random.Generator, size: int, cells: int) -> np.ndarray:
	"""Value noise with smooth interpolation: `cells` random values per side, up to `size` pixels."""
	grid = rng.random((cells + 1, cells + 1))
	xs = np.linspace(0, cells, size, endpoint=False)
	x0 = np.floor(xs).astype(int)
	fx = xs - x0
	fx = fx * fx * (3 - 2 * fx)
	a = grid[x0][:, x0]
	b = grid[x0][:, x0 + 1]
	c = grid[x0 + 1][:, x0]
	d = grid[x0 + 1][:, x0 + 1]
	fxr = fx[None, :]
	fxc = fx[:, None]
	return (a * (1 - fxr) + b * fxr) * (1 - fxc) + (c * (1 - fxr) + d * fxr) * fxc


def _smoothstep(x: np.ndarray) -> np.ndarray:
	x = np.clip(x, 0, 1)
	return x * x * (3 - 2 * x)


def make_texture(variant: str) -> np.ndarray:
	back, mid, belly, light, dark = [np.array(c) for c in VARIANTS[variant]]
	rng = np.random.default_rng(78)
	# Row 0 of the array is the bottom of the image (v = 0), as bpy stores the pixels.
	vv = ((np.arange(TEX) + 0.5) / TEX)[:, None].repeat(TEX, 1)
	ys = np.linspace(Y_MIN, Y_MAX, TEX)[None, :].repeat(TEX, 0)
	zs = vv / A_SCALE * Z_MAX
	in_a = (vv < GRAD_V0)[..., None]
	# Domain A: belly light, flank mid, back dark (the torso runs from z 0.40 to 1.04).
	t = _smoothstep((zs - 0.32) / 0.55)
	body = belly[None, None, :] * (1 - t[..., None]) + back[None, None, :] * t[..., None]
	band = np.clip(1 - np.abs(t - 0.5) * 2, 0, 1)[..., None]
	body = body * (1 - 0.55 * band) + mid[None, None, :] * 0.55 * band
	# Tail: flank color on the sides, darker toward the tip.
	tail_m = (_smoothstep((ys - 0.62) / 0.15) * np.clip((0.80 - zs) / 0.05, 0, 1))[..., None]
	tail_c = mid * 0.7 + back * 0.3
	body = body * (1 - 0.85 * tail_m) + tail_c[None, None, :] * 0.85 * tail_m
	# Muzzle and lips light, the bridge of the nose keeps the body color.
	muzzle = (np.clip((-1.08 - ys) / 0.06, 0, 1) * np.clip((zs - 0.72) / 0.05, 0, 1) * np.clip((0.96 - zs) / 0.06, 0, 1))[..., None]
	body = body * (1 - 0.7 * muzzle) + light[None, None, :] * 0.7 * muzzle
	# Throat and cheek ruff a little lighter.
	ruff = (np.clip((-0.80 - ys) / 0.10, 0, 1) * np.clip((ys + 1.12) / 0.05, 0, 1) * np.clip((0.90 - zs) / 0.08, 0, 1))[..., None]
	body = body * (1 - 0.5 * ruff) + belly[None, None, :] * 0.5 * ruff
	tip = _smoothstep((ys - 1.04) / 0.12)[..., None]
	body = body * (1 - 0.9 * tip) + dark[None, None, :] * 0.9 * tip
	ear = (np.clip((zs - 1.115) / 0.03, 0, 1) * np.clip((-0.88 - ys) / 0.04, 0, 1) * np.clip((ys + 1.10) / 0.04, 0, 1))[..., None]
	body = body * (1 - 0.8 * ear) + dark[None, None, :] * 0.8 * ear
	# Domain B: leg ramp from the flank color (a little toward the back) to the light color.
	g = _smoothstep((vv - GRAD_V0) / (PALETTE_V - GRAD_V0))[..., None]
	leg_base = mid * 0.4 + back * 0.6
	ramp = leg_base[None, None, :] * (1 - g) + light[None, None, :] * g
	body = np.where(in_a, body, ramp)
	n = 0.55 * _smooth_noise(rng, TEX, 72) + 0.30 * _smooth_noise(rng, TEX, 24) + 0.15 * _smooth_noise(rng, TEX, 8)
	streak = _smooth_noise(rng, TEX, 18)
	streak = np.repeat(streak[:, :1], TEX, 1) * 0.5 + streak * 0.5
	shade = 0.80 + 0.40 * (0.6 * n + 0.4 * streak)
	img = np.clip(body * shade[..., None], 0, 1)
	row0 = int(PALETTE_V * TEX)
	img[row0:, :, :] = np.array([0.5, 0.5, 0.5])
	for name, uc in PAL.items():
		img[row0:, int((uc - 0.05) * TEX):int((uc + 0.05) * TEX), :] = np.array(PALETTE_COLORS[name])
	return img


def save_png(path: str, img: np.ndarray) -> None:
	os.makedirs(os.path.dirname(path), exist_ok=True)
	image = bpy.data.images.new(os.path.basename(path), TEX, TEX, alpha=False)
	rgba = np.ones((TEX, TEX, 4))
	rgba[..., :3] = img
	image.pixels.foreach_set(rgba.flatten().tolist())
	image.filepath_raw = path
	image.file_format = "PNG"
	image.save()


def palette_uv(name: str) -> tuple:
	return (PAL[name], (PALETTE_V + 1.0) / 2.0)


def profile_uv(p: Vector) -> tuple:
	u = (p.y - Y_MIN) / (Y_MAX - Y_MIN)
	v = (p.z / Z_MAX) * A_SCALE
	return (min(max(u, 0.0), 1.0), min(max(v, 0.004), A_SCALE - 0.01))


def ramp_uv(p: Vector, g: float) -> tuple:
	"""UV in the leg ramp: `g` 0 is the flank color, 1 the light color."""
	u = (p.y - Y_MIN) / (Y_MAX - Y_MIN) + 0.3 * p.z  # z shifts u too: no vertical streaks in the ramp
	return (min(max(u, 0.0), 1.0), GRAD_V0 + 0.008 + max(0.0, min(1.0, g)) * (PALETTE_V - GRAD_V0 - 0.016))


def leg_light(p: Vector, c: Vector, a: float, sx: float, wrist_z: float) -> float:
	"""How light the fur is at a vertex of a leg: the inner face, and from the wrist or hock down, fading in."""
	inner = -sx * (p.x - c.x) / max(a, 1e-6)
	e = max(0.0, min(1.0, (inner + 0.15) / 0.95))
	g_inner = e * e * (3 - 2 * e) * 0.9 * max(0.0, min(1.0, (0.85 - p.z) / 0.2))
	w = max(0.0, min(1.0, (wrist_z - p.z) / 0.20))
	g_wrist = 0.72 * w * w * (3 - 2 * w)
	return max(g_inner, g_wrist)


# --- Geometry ---------------------------------------------------------------------------------------

def segment_distance(p: Vector, a: Vector, b: Vector) -> float:
	ab = b - a
	t = max(0.0, min(1.0, (p - a).dot(ab) / ab.length_squared))
	return (p - (a + ab * t)).length


def weights_for(p: Vector, candidates: list) -> list:
	raw = []
	for name in candidates:
		h, t, _ = BONES[name]
		d = segment_distance(p, Vector(h), Vector(t))
		raw.append((name, 1.0 / (max(d, 0.03) ** 4)))
	raw.sort(key=lambda x: -x[1])
	raw = raw[:3]
	total = sum(w for _, w in raw)
	out = [(n, w / total) for n, w in raw]
	out = [(n, w) for n, w in out if w >= 0.04]
	total = sum(w for _, w in out)
	return [(n, w / total) for n, w in out]


class Builder:
	def __init__(self) -> None:
		self.bm = bmesh.new()
		self.groups = {name: i for i, name in enumerate(BONE_ORDER)}
		self.dl = self.bm.verts.layers.deform.verify()
		self.uvl = self.bm.loops.layers.uv.verify()

	def loft(self, stations: list, n: int, candidates: list, uv_fixed: str = "", fixed_bone: str = "",
			up: Vector = Vector((1, 0, 0)), leg: tuple = ()) -> None:
		"""A closed tube through `stations` = [(center, a, b)] (a along `up`, b across). `leg` = (side, wrist_z)
		paints it with the leg ramp (inner face and lower leg light) instead of the profile projection."""
		bm = self.bm
		centers = [Vector(s[0]) for s in stations]
		rings = []
		light = {}
		for i, st in enumerate(stations):
			c, a, b = Vector(st[0]), st[1], st[2]
			t = (centers[min(i + 1, len(stations) - 1)] - centers[max(i - 1, 0)]).normalized()
			u = up.copy()
			if abs(u.dot(t)) > 0.95:
				u = Vector((0, 1, 0))
			u = (u - t * u.dot(t)).normalized()
			v = u.cross(t).normalized()
			ring = []
			for k in range(n):
				ang = 2 * math.pi * k / n
				p = c + u * (a * math.cos(ang)) + v * (b * math.sin(ang))
				vert = bm.verts.new(p)
				if leg:
					light[vert] = leg_light(p, c, a, leg[0], leg[1])
				if fixed_bone:
					vert[self.dl][self.groups[fixed_bone]] = 1.0
				else:
					for name, w in weights_for(p, candidates):
						vert[self.dl][self.groups[name]] = w
				ring.append(vert)
			rings.append(ring)
		faces = []
		for i in range(len(rings) - 1):
			for k in range(n):
				k2 = (k + 1) % n
				faces.append(bm.faces.new((rings[i][k], rings[i][k2], rings[i + 1][k2], rings[i + 1][k])))
		faces.append(bm.faces.new(list(reversed(rings[0]))))
		faces.append(bm.faces.new(rings[-1]))
		bmesh.ops.recalc_face_normals(bm, faces=faces)
		for f in faces:
			f.smooth = True
			for loop in f.loops:
				if uv_fixed:
					loop[self.uvl].uv = palette_uv(uv_fixed)
				elif leg:
					loop[self.uvl].uv = ramp_uv(loop.vert.co, light[loop.vert])
				else:
					loop[self.uvl].uv = profile_uv(loop.vert.co)


def build_mesh() -> bpy.types.Object:
	b = Builder()
	V = Vector
	# Torso, mane and neck in one tube: (center, half width, half height). The withers (z 1.04) are higher than the
	# hips (0.88), the chest is the deepest part (bottom z 0.40, the elbows) and the belly tucks up toward the
	# loins (bottom 0.53). The last three stations are the thick mane that joins the shoulders to the head.
	torso = [
		(V((0, 0.58, 0.64)), 0.06, 0.07), (V((0, 0.50, 0.65)), 0.14, 0.16), (V((0, 0.36, 0.68)), 0.20, 0.20),
		(V((0, 0.14, 0.70)), 0.175, 0.17), (V((0, -0.08, 0.70)), 0.20, 0.23), (V((0, -0.30, 0.70)), 0.235, 0.30),
		(V((0, -0.50, 0.755)), 0.225, 0.285), (V((0, -0.66, 0.85)), 0.20, 0.21), (V((0, -0.80, 0.915)), 0.22, 0.22),
		(V((0, -0.90, 0.935)), 0.19, 0.19), (V((0, -0.98, 0.945)), 0.13, 0.13),
	]
	b.loft(torso, 12, ["hips", "spine", "chest", "neck", "head", "tail1", "upper_f_l", "upper_f_r", "upper_b_l", "upper_b_r"])
	# Head: wide skull, a marked stop at the forehead and a short, tall, wedge-shaped muzzle.
	head = [
		(V((0, -0.84, 0.93)), 0.15, 0.16), (V((0, -0.95, 0.95)), 0.17, 0.17), (V((0, -1.04, 0.94)), 0.16, 0.16),
		(V((0, -1.10, 0.90)), 0.115, 0.125), (V((0, -1.17, 0.88)), 0.10, 0.10), (V((0, -1.24, 0.865)), 0.085, 0.082),
		(V((0, -1.28, 0.86)), 0.06, 0.06),
	]
	b.loft(head, 12, ["neck", "head"])
	jaw = [
		(V((0, -1.02, 0.80)), 0.10, 0.045), (V((0, -1.12, 0.795)), 0.085, 0.04), (V((0, -1.20, 0.79)), 0.065, 0.035),
		(V((0, -1.26, 0.785)), 0.04, 0.03),
	]
	b.loft(jaw, 8, [], fixed_bone="jaw")
	b.loft([(V((0, -1.05, 0.822)), 0.04, 0.012), (V((0, -1.20, 0.817)), 0.03, 0.01), (V((0, -1.26, 0.812)), 0.015, 0.008)],
		6, [], uv_fixed="mouth", fixed_bone="jaw")
	b.loft([(V((0, -1.275, 0.862)), 0.03, 0.03), (V((0, -1.305, 0.862)), 0.046, 0.04), (V((0, -1.335, 0.858)), 0.026, 0.024)],
		8, [], uv_fixed="nose", fixed_bone="head")
	for sx in (1, -1):
		s = "l" if sx > 0 else "r"
		b.loft([(V((sx * 0.13, -1.035, 0.955)), 0.014, 0.014), (V((sx * 0.142, -1.065, 0.955)), 0.026, 0.026), (V((sx * 0.13, -1.095, 0.95)), 0.014, 0.014)],
			6, [], uv_fixed="eye", fixed_bone="head")
		# Ears: shorter and wider at the base than v1.
		b.loft([(V((sx * 0.10, -0.97, 1.05)), 0.066, 0.04), (V((sx * 0.12, -0.965, 1.12)), 0.05, 0.03), (V((sx * 0.135, -0.96, 1.19)), 0.012, 0.008)],
			6, [], fixed_bone="ear_" + s)
		# Cheek ruff: tufts swept back from the cheeks into the mane.
		b.loft([(V((sx * 0.13, -1.05, 0.91)), 0.04, 0.05), (V((sx * 0.17, -0.97, 0.87)), 0.055, 0.065),
			(V((sx * 0.19, -0.90, 0.82)), 0.045, 0.055), (V((sx * 0.17, -0.84, 0.77)), 0.008, 0.01)], 8, ["head", "neck"])
		b.loft([(V((sx * 0.11, -1.02, 0.85)), 0.035, 0.04), (V((sx * 0.15, -0.92, 0.78)), 0.045, 0.05),
			(V((sx * 0.16, -0.82, 0.70)), 0.008, 0.01)], 8, ["head", "neck"])
		# Fangs: hidden inside the jaw and the muzzle with the mouth closed.
		b.loft([(V((sx * 0.045, -1.19, 0.83)), 0.014, 0.014), (V((sx * 0.045, -1.19, 0.775)), 0.002, 0.002)],
			5, [], uv_fixed="fang", fixed_bone="head")
		b.loft([(V((sx * 0.04, -1.17, 0.805)), 0.012, 0.012), (V((sx * 0.04, -1.17, 0.855)), 0.002, 0.002)],
			5, [], uv_fixed="fang", fixed_bone="jaw")
		# Legs: the thigh and shoulder start inside the torso and flare out of it (no plates); the body color goes
		# down to the wrist or hock and the inner face is light (painted by `leg`).
		fl = [
			(V((sx * 0.05, -0.42, 0.78)), 0.09, 0.11), (V((sx * 0.13, -0.42, 0.62)), 0.10, 0.13), (V((sx * 0.16, -0.41, 0.46)), 0.09, 0.115),
			(V((sx * 0.17, -0.42, 0.33)), 0.062, 0.075), (V((sx * 0.17, -0.44, 0.17)), 0.054, 0.064), (V((sx * 0.17, -0.50, 0.07)), 0.07, 0.10),
			(V((sx * 0.17, -0.555, 0.04)), 0.036, 0.04),
		]
		b.loft(fl, 12, ["chest", "upper_f_" + s, "lower_f_" + s, "foot_f_" + s], leg=(sx, 0.30))
		bl = [
			(V((sx * 0.05, 0.38, 0.76)), 0.09, 0.12), (V((sx * 0.14, 0.34, 0.60)), 0.115, 0.15), (V((sx * 0.17, 0.26, 0.42)), 0.09, 0.115),
			(V((sx * 0.18, 0.31, 0.30)), 0.06, 0.075), (V((sx * 0.18, 0.42, 0.22)), 0.075, 0.085), (V((sx * 0.18, 0.39, 0.12)), 0.05, 0.06),
			(V((sx * 0.18, 0.345, 0.07)), 0.065, 0.09), (V((sx * 0.18, 0.30, 0.04)), 0.036, 0.04),
		]
		b.loft(bl, 12, ["hips", "upper_b_" + s, "lower_b_" + s, "foot_b_" + s], leg=(sx, 0.30))
		for dx in (-0.025, 0.025):
			b.loft([(V((sx * 0.17 + dx, -0.575, 0.045)), 0.012, 0.012), (V((sx * 0.17 + dx, -0.625, 0.03)), 0.002, 0.002)],
				4, [], uv_fixed="claw", fixed_bone="foot_f_" + s)
			b.loft([(V((sx * 0.18 + dx, 0.285, 0.05)), 0.012, 0.012), (V((sx * 0.18 + dx, 0.24, 0.03)), 0.002, 0.002)],
				4, [], uv_fixed="claw", fixed_bone="foot_b_" + s)
	# Tail: thick and bushy, dark tip (painted by the texture).
	tail = [
		(V((0, 0.55, 0.64)), 0.075, 0.085), (V((0, 0.78, 0.58)), 0.125, 0.135), (V((0, 1.02, 0.46)), 0.145, 0.155),
		(V((0, 1.20, 0.34)), 0.10, 0.11), (V((0, 1.30, 0.27)), 0.012, 0.012),
	]
	b.loft(tail, 10, ["hips", "tail1", "tail2", "tail3"])

	mesh = bpy.data.meshes.new("WolfMesh")
	b.bm.to_mesh(mesh)
	b.bm.free()
	obj = bpy.data.objects.new("Wolf", mesh)
	bpy.context.scene.collection.objects.link(obj)
	for name in BONE_ORDER:
		obj.vertex_groups.new(name=name)
	return obj


# --- Armature ---------------------------------------------------------------------------------------

def build_armature() -> bpy.types.Object:
	arm = bpy.data.armatures.new("WolfRig")
	obj = bpy.data.objects.new("WolfRig", arm)
	bpy.context.scene.collection.objects.link(obj)
	bpy.context.view_layer.objects.active = obj
	obj.select_set(True)
	bpy.ops.object.mode_set(mode="EDIT")
	for name in BONE_ORDER:
		head, tail, parent = BONES[name]
		eb = arm.edit_bones.new(name)
		eb.head = Vector(head)
		eb.tail = Vector(tail)
		eb.roll = 0.0
		if parent:
			eb.parent = arm.edit_bones[parent]
	bpy.ops.object.mode_set(mode="OBJECT")
	return obj


# --- Animation --------------------------------------------------------------------------------------
# Angles are degrees about the ARMATURE axes. Conventions (the wolf looks toward -Y):
#   legs (bones pointing down): negative rx swings the foot forward, positive backward;
#   spine, neck, head and jaw (pointing toward -Y): positive rx dips the tip (nose down, jaw open);
#   tail (pointing toward +Y): positive rx lifts the tip; rz swings sideways; ry rolls the body.

def ease(x: float) -> float:
	x = max(0.0, min(1.0, x))
	return x * x * (3 - 2 * x)


def lerp(a: float, b: float, t: float) -> float:
	return a + (b - a) * t


def curve(t: float, pts: list) -> float:
	"""Smooth interpolation through (time, value) points."""
	if t <= pts[0][0]:
		return pts[0][1]
	for (t0, v0), (t1, v1) in zip(pts, pts[1:]):
		if t <= t1:
			return lerp(v0, v1, ease((t - t0) / max(t1 - t0, 1e-6)))
	return pts[-1][1]


class Rig:
	def __init__(self, obj: bpy.types.Object) -> None:
		self.obj = obj
		self.rest_q = {n: obj.data.bones[n].matrix_local.to_quaternion() for n in BONE_ORDER}
		obj.animation_data_create()
		for pb in obj.pose.bones:
			pb.rotation_mode = "QUATERNION"

	def key_frame(self, frame: int, pose: dict, root_loc: Vector) -> None:
		for name in BONE_ORDER:
			pb = self.obj.pose.bones[name]
			rx, ry, rz = pose.get(name, (0.0, 0.0, 0.0))
			w = Euler((math.radians(rx), math.radians(ry), math.radians(rz)), "XYZ").to_quaternion()
			r = self.rest_q[name]
			pb.rotation_quaternion = r.inverted() @ w @ r
			pb.keyframe_insert("rotation_quaternion", frame=frame)
			if name == "root":
				pb.location = r.inverted() @ root_loc
				pb.keyframe_insert("location", frame=frame)

	def clip(self, name: str, frames: int, fn, loop: bool) -> None:
		action = bpy.data.actions.new(name)
		action.use_fake_user = True
		self.obj.animation_data.action = action
		last = frames if loop else frames - 1
		prev = None
		first = None
		LAST_SOLUTION.clear()
		if loop:
			for f in range(frames):  # warm-up cycle: the keyed one then starts where the previous frame left the legs
				fn(f / frames)
		for f in range(0, last + 1):
			t = f / frames if loop else f / (frames - 1)
			if loop and f == frames:
				t = 0.0
			pose, loc = fn(t)
			if loop and f == 0:
				first = (pose, loc)
			if loop and f == frames and first is not None:
				pose, loc = first  # the loop closes on exactly its first pose
			if prev is not None:
				jump = max((abs(pose.get(n, (0, 0, 0))[0] - prev.get(n, (0, 0, 0))[0]), n) for n in BONE_ORDER)
				if name.endswith("_Loop") and jump[0] > 40:
					print("WOLF warning: %s frame %d: %s turns %.0f degrees in one frame" % (name, f, jump[1], jump[0]))
			prev = dict(pose)
			# Keys sit on frame f (the scene starts at frame 0): a clip of N frames lasts N / 30 s and the
			# loop's last key (the first pose again) is on the frame N, not duplicated by the importer.
			self.key_frame(f, pose, Vector(loc))


def legs_pose(pose: dict, side: str, front: bool, p: float, amp: float, flex: float) -> None:
	"""Cyclic leg, the first guess that `solve_leg` refines: `p` in cycles, 0 = foot furthest forward."""
	c = math.cos(2 * math.pi * p)
	lift = max(0.0, -math.sin(2 * math.pi * p))
	if front:
		pose["upper_f_" + side] = (-amp * c, 0, 0)
		pose["lower_f_" + side] = (flex * lift, 0, 0)
		pose["foot_f_" + side] = (0.35 * flex * lift + 4 * c, 0, 0)
	else:
		pose["upper_b_" + side] = (-amp * c, 0, 0)
		pose["lower_b_" + side] = (flex * lift + 6, 0, 0)
		pose["foot_b_" + side] = (-0.75 * flex * lift - 6 + 4 * c, 0, 0)


class Kinematics:
	"""Forward kinematics of the pose in armature space, the same composition Blender uses
	(parent pose @ parent rest^-1 @ rest @ local pose), so the foot placement is solved without evaluating the rig."""

	def __init__(self, arm_obj: bpy.types.Object) -> None:
		self.rest = {n: arm_obj.data.bones[n].matrix_local.copy() for n in BONE_ORDER}
		self.rest_q = {n: self.rest[n].to_quaternion() for n in BONE_ORDER}
		self.link = {n: (self.rest[BONES[n][2]].inverted() @ self.rest[n]) if BONES[n][2] else self.rest[n] for n in BONE_ORDER}

	def matrices(self, pose: dict, root_loc: Vector) -> dict:
		out: dict = {}
		for name in BONE_ORDER:
			rx, ry, rz = pose.get(name, (0.0, 0.0, 0.0))
			w = Euler((math.radians(rx), math.radians(ry), math.radians(rz)), "XYZ").to_quaternion()
			r = self.rest_q[name]
			basis = (r.inverted() @ w @ r).to_matrix().to_4x4()
			if name == "root":
				basis.translation = r.inverted() @ Vector(root_loc)
			parent = BONES[name][2]
			out[name] = (out[parent] if parent else Matrix.Identity(4)) @ self.link[name] @ basis
		return out

	def toe(self, pose: dict, root_loc: Vector, foot: str) -> Vector:
		m = self.matrices(pose, root_loc)[foot]
		return m @ (self.rest[foot].inverted() @ Vector(BONES[foot][1]))


# Gait design: the planted foot of each leg is placed by a small numeric IK so that it does not move relative to
# the ground while the animal travels at the design speed. In the body frame the foot moves back at exactly that
# speed during the stance (`duty` of the cycle) and swings forward with a lifted arc the rest of the time.
# The stance travel is speed * duty * cycle length; the stride (what the body covers in one cycle) is speed * cycle length.
TOE_Z = 0.02
GAITS = {
	"Walk": dict(frames=36, speed=0.48, duty=0.70, lift=0.07, dip=0.09, amp=(24, 20), flex=38, bend=3.0, flex_spine=1.5,
		bob=0.008, nod=2.0, tail_up=6, offs={"bl": 0.0, "fl": 0.25, "br": 0.5, "fr": 0.75}),
	"Trot": dict(frames=24, speed=1.15, duty=0.44, lift=0.09, dip=0.09, amp=(30, 27), flex=52, bend=2.5, flex_spine=2.5,
		bob=0.022, nod=2.0, tail_up=12, offs={"fl": 0.0, "br": 0.0, "fr": 0.5, "bl": 0.5}),
	"Run": dict(frames=20, speed=2.0, duty=0.30, lift=0.12, dip=0.11, amp=(44, 46), flex=70, bend=0.0, flex_spine=0.0,
		bob=0.0, nod=0.0, tail_up=22, offs={"fl": 0.0, "fr": 0.10, "bl": 0.50, "br": 0.60}),
}
DESIGN_SPEEDS = {name: g["speed"] for name, g in GAITS.items()}
FRONT_TOE_Y = -0.525
HIND_TOE_Y = 0.31
KIN: "Kinematics" = None
WORST_FOOT_ERROR = [0.0]


def stance_travel(spec: dict) -> float:
	"""Meters the planted foot travels back in the body frame: design speed * duty * cycle length."""
	return spec["speed"] * spec["duty"] * spec["frames"] / FPS


def toe_target(spec: dict, front: bool, p: float) -> tuple:
	"""Where the toe of a leg whose phase is `p` (0 = touchdown) has to be, as (y, z) in armature meters."""
	yc = FRONT_TOE_Y if front else HIND_TOE_Y
	e = stance_travel(spec)
	duty = spec["duty"]
	if p < duty:
		return yc - e / 2 + e * p / duty, TOE_Z
	s = (p - duty) / (1 - duty)
	k = 0.7 * ease(s) + 0.3 * s
	return yc + e / 2 - e * k, TOE_Z + spec["lift"] * math.sin(math.pi * s) ** 0.6


LAST_SOLUTION: dict = {}


def leg_names(side: str, front: bool) -> tuple:
	k = "f" if front else "b"
	return "upper_%s_%s" % (k, side), "lower_%s_%s" % (k, side), "foot_%s_%s" % (k, side)


def set_leg(pose: dict, side: str, front: bool, u: float, l: float, foot_pitch: float) -> None:
	"""Sets the three leg angles; the foot angle keeps the paw at `foot_pitch` whatever the leg above does."""
	un, ln, fn = leg_names(side, front)
	chain = pose["hips"][0] + (pose["spine"][0] + pose["chest"][0] if front else 0.0)
	pose[un] = (u, 0.0, 0.0)
	pose[ln] = (l, 0.0, 0.0)
	pose[fn] = (foot_pitch - u - l - chain, 0.0, 0.0)


def solve_leg(pose: dict, root_loc: tuple, side: str, front: bool, target: tuple, foot_pitch: float, guess: tuple) -> tuple:
	"""Gauss-Newton on the angles of the upper and lower leg until the toe is at `target` (y, z): (upper, lower, error)."""
	rl = Vector(root_loc)
	foot = leg_names(side, front)[2]

	def toe(u: float, l: float) -> Vector:
		set_leg(pose, side, front, u, l, foot_pitch)
		return KIN.toe(pose, rl, foot)

	def solve(u: float, l: float) -> tuple:
		err = 1.0
		for _ in range(40):
			p0 = toe(u, l)
			ey, ez = target[0] - p0.y, target[1] - p0.z
			err = math.hypot(ey, ez)
			if err < 2e-4:
				break
			pu, pl = toe(u + 0.5, l), toe(u, l + 0.5)
			j = ((pu.y - p0.y) / 0.5, (pl.y - p0.y) / 0.5, (pu.z - p0.z) / 0.5, (pl.z - p0.z) / 0.5)
			a, b = j[0] * j[0] + j[2] * j[2] + 2e-5, j[0] * j[1] + j[2] * j[3]
			d = j[1] * j[1] + j[3] * j[3] + 2e-5
			r0, r1 = j[0] * ey + j[2] * ez, j[1] * ey + j[3] * ez
			det = a * d - b * b
			du, dl = (d * r0 - b * r1) / det, (a * r1 - b * r0) / det
			m = max(abs(du), abs(dl))
			if m > 10.0:
				du, dl = du * 10.0 / m, dl * 10.0 / m
			u, l = u + du, l + dl
		return err, u, l

	best = solve(*guess)
	if best[0] > 2e-4:
		# The guess fell in a bad basin: try a grid of starts, nearest to the guess first.
		starts = sorted(((gu, gl) for gu in range(-60, 61, 15) for gl in range(-90, 91, 20)),
			key=lambda g: (g[0] - guess[0]) ** 2 + (g[1] - guess[1]) ** 2)
		for gu, gl in starts:
			cand = solve(float(gu), float(gl))
			if cand[0] < best[0]:
				best = cand
			if best[0] < 2e-4:
				break
	return best[1], best[2], best[0]


def gait(t: float, name: str) -> tuple:
	spec = GAITS[name]
	offs = spec["offs"]
	amp_f, amp_b = spec["amp"]
	pose: dict = {}
	for side in ("l", "r"):
		legs_pose(pose, side, True, t + offs["f" + side], amp_f, spec["flex"])
		legs_pose(pose, side, False, t + offs["b" + side], amp_b, spec["flex"])
	ph = 2 * math.pi * t
	bend, flex_spine, nod = spec["bend"], spec["flex_spine"], spec["nod"]
	pose["spine"] = (flex_spine * math.sin(ph), 0, bend * math.sin(ph))
	pose["chest"] = (flex_spine * 0.6 * math.sin(ph + 0.4), 0, -bend * 0.6 * math.sin(ph))
	pose["hips"] = (-flex_spine * 0.5 * math.sin(ph), 1.2 * math.sin(ph), 0)
	pose["neck"] = (nod * math.sin(2 * ph), 0, -bend * 0.8 * math.sin(ph))
	pose["head"] = (-nod * 0.6 * math.sin(2 * ph) + 4, 0, 0)
	pose["tail1"] = (spec["tail_up"], 0, 8 * math.sin(ph))
	pose["tail2"] = (spec["tail_up"] * 0.5, 0, 12 * math.sin(ph - 0.7))
	pose["tail3"] = (0, 0, 14 * math.sin(ph - 1.4))
	pose["ear_l"] = (-6, 0, 0)
	pose["ear_r"] = (-6, 0, 0)
	loc = (0.0, 0.0, spec["bob"] * math.cos(2 * ph) - spec["dip"])
	return pose, loc


def finish_gait(name: str, t: float, pose: dict, loc: tuple) -> tuple:
	"""Plants the feet: each toe is placed on its target (the stance line on the ground, then the lifted arc of the
	swing) by solving the leg frame after frame from the previous frame's angles, which keeps the knee on one side."""
	spec = GAITS[name]
	duty = spec["duty"]
	amp_f, amp_b = spec["amp"]
	for side in ("l", "r"):
		for front in (True, False):
			key = "%s%s%s" % (name, side, front)
			p = (t + spec["offs"][("f" if front else "b") + side]) % 1.0
			pn = 0.5 * p / duty if p < duty else 0.5 + 0.5 * (p - duty) / (1 - duty)
			lift = max(0.0, -math.sin(2 * math.pi * pn))
			pitch = 0.35 * spec["flex"] * lift if front else -6 - 0.75 * spec["flex"] * lift
			ref: dict = {}
			legs_pose(ref, side, front, pn, amp_f if front else amp_b, spec["flex"])
			un, ln, _ = leg_names(side, front)
			guess = LAST_SOLUTION.get(key, (ref[un][0], ref[ln][0]))
			u, l, err = solve_leg(pose, loc, side, front, toe_target(spec, front, p), pitch, guess)
			LAST_SOLUTION[key] = (u, l)
			WORST_FOOT_ERROR[0] = max(WORST_FOOT_ERROR[0], err)
			set_leg(pose, side, front, u, l, pitch)
	return pose, loc


def clip_idle(t: float) -> tuple:
	ph = 2 * math.pi * t
	twitch = curve(((t - 0.55) / 0.3) % 1.0 if 0.55 < t < 0.85 else 0.0, [(0, 0), (0.25, 14), (0.5, -4), (0.75, 0), (1, 0)])
	pose = {
		"chest": (1.4 * math.sin(ph), 0, 0), "spine": (0.8 * math.sin(ph + 0.5), 0, 1.5 * math.sin(ph)),
		"neck": (3 + 2.0 * math.sin(ph + 0.8), 0, 4 * math.sin(ph)),
		"head": (-2 + 1.5 * math.sin(ph + 1.2), 0, -3 * math.sin(ph)),
		"jaw": (1.0, 0, 0),
		"tail1": (-14, 0, 7 * math.sin(ph)), "tail2": (-14, 0, 10 * math.sin(ph - 0.8)), "tail3": (-10, 0, 12 * math.sin(ph - 1.6)),
		"ear_l": (twitch, 0, 0), "ear_r": (-3 * math.sin(ph), 0, 0),
		"upper_f_l": (-2, 0, 0), "upper_f_r": (-2, 0, 0), "lower_f_l": (2, 0, 0), "lower_f_r": (2, 0, 0),
		"upper_b_l": (-1.5 * math.sin(ph), 0, 0), "lower_b_l": (1.5 * math.sin(ph), 0, 0),
	}
	return pose, (0, 0, 0)


def clip_walk(t: float) -> tuple:
	pose, loc = gait(t, "Walk")
	return finish_gait("Walk", t, pose, loc)


def clip_trot(t: float) -> tuple:
	pose, loc = gait(t, "Trot")
	return finish_gait("Trot", t, pose, loc)


def clip_run(t: float) -> tuple:
	pose, loc = gait(t, "Run")
	ph = 2 * math.pi * t
	pose["spine"] = (9 * math.sin(ph + 0.3), 0, 0)
	pose["chest"] = (6 * math.sin(ph + 0.6), 0, 0)
	pose["hips"] = (-8 * math.sin(ph + 0.3), 0, 0)
	pose["neck"] = (-6 + 4 * math.sin(ph), 0, 0)
	pose["head"] = (6 + 3 * math.sin(ph), 0, 0)
	pose["tail1"] = (26, 0, 4 * math.sin(ph))
	pose["tail2"] = (14, 0, 6 * math.sin(ph - 0.8))
	pose["tail3"] = (6, 0, 8 * math.sin(ph - 1.6))
	pose["ear_l"] = (-22, 0, 0)
	pose["ear_r"] = (-22, 0, 0)
	loc = (0.0, 0.0, 0.05 * (0.5 + 0.5 * math.cos(ph - 0.9)) - GAITS["Run"]["dip"])
	return finish_gait("Run", t, pose, loc)


# Contact instants (seconds from the start of the clip at speed 1.0), what npcs.md 3.3 calls preparation.
BITE_LENGTH = 28 / FPS
BITE_CONTACT = 0.45
LEAP_LENGTH = 33 / FPS
LEAP_TAKEOFF = 0.38
LEAP_CONTACT = 0.70


def clip_bite(t: float) -> tuple:
	# Wind-up (head back, jaws open) to 0.30 s, lunge to 0.43 s and the jaws close on BITE_CONTACT (0.45 s,
	# the preparation of the "bite 6 (0.45)" sheet), then recover.
	s = t * BITE_LENGTH
	wind = curve(s, [(0, 0), (0.30, 1), (BITE_CONTACT, 0), (BITE_LENGTH, 0)])
	lunge = curve(s, [(0, 0), (0.30, 0), (0.43, 1), (0.50, 1), (0.78, 0.1), (BITE_LENGTH, 0)])
	jaw = curve(s, [(0, 0), (0.24, 38), (0.38, 44), (BITE_CONTACT, 2), (0.52, 6), (0.78, 0), (BITE_LENGTH, 0)])
	pose = {
		"jaw": (jaw, 0, 0),
		"neck": (-22 * wind + 20 * lunge, 0, 0), "head": (-14 * wind + 12 * lunge, 0, 0),
		"chest": (-6 * wind + 5 * lunge, 0, 0), "spine": (-4 * wind + 5 * lunge, 0, 0), "hips": (8 * wind - 6 * lunge, 0, 0),
		"upper_f_l": (-6 * wind - 32 * lunge, 0, 0), "upper_f_r": (-10 * wind - 38 * lunge, 0, 0),
		"lower_f_l": (8 * wind + 18 * lunge, 0, 0), "lower_f_r": (10 * wind + 22 * lunge, 0, 0),
		"upper_b_l": (12 * wind + 8 * lunge, 0, 0), "upper_b_r": (12 * wind + 8 * lunge, 0, 0),
		"lower_b_l": (-14 * wind - 4 * lunge, 0, 0), "lower_b_r": (-14 * wind - 4 * lunge, 0, 0),
		"foot_b_l": (6 * wind, 0, 0), "foot_b_r": (6 * wind, 0, 0),
		"tail1": (14 * lunge, 0, 0), "tail2": (8 * lunge, 0, 0),
		"ear_l": (-28 * lunge - 10 * wind, 0, 0), "ear_r": (-28 * lunge - 10 * wind, 0, 0),
	}
	return pose, (0, 0.10 * wind - 0.20 * lunge, -0.05 * wind)


def clip_leap(t: float) -> tuple:
	# The heavy attack ("leap 6 m 12 (0.70)"): crouch to 0.38 s, take off, an arc that is vertical only on `root`
	# (the simulation moves the 6 m), and the landing with the jaws closing on LEAP_CONTACT (0.70 s).
	s = t * LEAP_LENGTH
	crouch = curve(s, [(0, 0), (0.34, 1), (LEAP_TAKEOFF, 0.9), (0.44, 0), (LEAP_LENGTH, 0)])
	ext = curve(s, [(0, 0), (LEAP_TAKEOFF, 0), (0.46, 1), (0.60, 1), (LEAP_CONTACT, 0.5), (0.80, 0), (LEAP_LENGTH, 0)])
	land = curve(s, [(0, 0), (0.62, 0), (LEAP_CONTACT, 1), (0.84, 0.35), (LEAP_LENGTH, 0)])
	jaw = curve(s, [(0, 0), (0.42, 0), (0.52, 40), (0.66, 44), (LEAP_CONTACT, 2), (0.78, 6), (0.95, 0), (LEAP_LENGTH, 0)])
	pose = {
		"jaw": (jaw, 0, 0),
		"neck": (14 * crouch - 12 * ext + 10 * land, 0, 0), "head": (-8 * crouch - 6 * ext + 6 * land, 0, 0),
		"chest": (8 * crouch - 6 * ext + 4 * land, 0, 0), "spine": (6 * crouch - 8 * ext, 0, 0),
		"hips": (-4 * crouch + 10 * ext, 0, 0),
		"upper_f_l": (-30 * crouch - 46 * ext - 10 * land, 0, 0), "upper_f_r": (-34 * crouch - 50 * ext - 10 * land, 0, 0),
		"lower_f_l": (52 * crouch - 38 * ext + 14 * land, 0, 0), "lower_f_r": (56 * crouch - 38 * ext + 14 * land, 0, 0),
		"foot_f_l": (12 * crouch + 8 * ext, 0, 0), "foot_f_r": (12 * crouch + 8 * ext, 0, 0),
		"upper_b_l": (34 * crouch + 36 * ext, 0, 0), "upper_b_r": (34 * crouch + 36 * ext, 0, 0),
		"lower_b_l": (-50 * crouch + 30 * ext, 0, 0), "lower_b_r": (-50 * crouch + 30 * ext, 0, 0),
		"foot_b_l": (24 * crouch - 30 * ext, 0, 0), "foot_b_r": (24 * crouch - 30 * ext, 0, 0),
		"tail1": (-6 * crouch + 22 * ext, 0, 0), "tail2": (10 * ext, 0, 0), "tail3": (6 * ext, 0, 0),
		"ear_l": (-30 * ext - 12 * crouch, 0, 0), "ear_r": (-30 * ext - 12 * crouch, 0, 0),
	}
	air = 0.0
	if LEAP_TAKEOFF < s < LEAP_CONTACT:
		air = 0.55 * math.sin(math.pi * (s - LEAP_TAKEOFF) / (LEAP_CONTACT - LEAP_TAKEOFF))
	return pose, (0, 0, air - 0.15 * crouch)


def clip_hit(t: float) -> tuple:
	k = curve(t, [(0, 0), (0.18, 1), (0.45, 0.55), (1, 0)])
	wobble = math.sin(t * 2 * math.pi * 2) * (1 - t)
	pose = {
		"neck": (-18 * k, 0, 10 * k), "head": (-14 * k, 0, 8 * k + 4 * wobble), "jaw": (10 * k, 0, 0),
		"chest": (-8 * k, 4 * k, 0), "spine": (-5 * k, 3 * k, 3 * wobble), "hips": (6 * k, 0, 0),
		"upper_f_l": (-8 * k, 0, 0), "upper_f_r": (10 * k, 0, 0), "lower_f_l": (14 * k, 0, 0), "lower_f_r": (8 * k, 0, 0),
		"upper_b_l": (6 * k, 0, 0), "upper_b_r": (6 * k, 0, 0), "lower_b_l": (-8 * k, 0, 0), "lower_b_r": (-8 * k, 0, 0),
		"tail1": (20 * k, 0, 6 * wobble), "tail2": (10 * k, 0, 10 * wobble), "tail3": (0, 0, 12 * wobble),
		"ear_l": (-30 * k, 0, 0), "ear_r": (-30 * k, 0, 0),
	}
	return pose, (0, 0.10 * k, -0.03 * k)


def clip_death(t: float) -> tuple:
	# Stagger, buckle, roll onto the left flank (a 90 degree turn of `root` about the body axis) and settle lying on
	# the side with the legs stretched out sideways: `buck` bends the legs while the animal falls, `ext` stretches them
	# stiff once it is down, each leg also raised (ry) so that the ones under the body clear the ground.
	stagger = curve(t, [(0, 0), (0.15, 1), (0.35, 1)])
	phi = curve(t, [(0, 0), (0.30, 0.0), (0.62, 1.0), (1, 1)])
	sag = curve(t, [(0, 0), (0.28, 1), (1, 1)])
	settle = curve(t, [(0.62, 0), (0.72, 1), (0.82, 0.8), (1, 1)])
	buck = sag * (1 - phi)
	ext = phi
	roll = 90 * phi
	pose = {
		"neck": (22 * stagger + 10 * settle, 0, 14 * settle), "head": (18 * stagger, 0, 18 * settle),
		"jaw": (4 * stagger + 14 * settle, 0, 0),
		"chest": (6 * stagger, 0, 0), "spine": (4 * stagger, 0, 0), "hips": (-6 * stagger, 0, 0),
		"upper_f_l": (-18 * buck - 22 * ext, 16 * ext, 0), "upper_f_r": (14 * buck - 34 * ext, 24 * ext, 0),
		"lower_f_l": (34 * buck + 8 * ext, 0, 0), "lower_f_r": (30 * buck + 12 * ext, 0, 0),
		"foot_f_l": (10 * buck, 0, 0), "foot_f_r": (10 * buck, 0, 0),
		"upper_b_l": (-24 * buck + 16 * ext, 14 * ext, 0), "upper_b_r": (-30 * buck + 26 * ext, 22 * ext, 0),
		"lower_b_l": (40 * buck - 6 * ext, 0, 0), "lower_b_r": (46 * buck - 10 * ext, 0, 0),
		"foot_b_l": (-26 * buck, 0, 0), "foot_b_r": (-30 * buck, 0, 0),
		"tail1": (-10 * sag, 0, 14 * settle), "tail2": (-12 * sag, 0, 22 * settle), "tail3": (-8 * sag, 0, 20 * settle),
		"ear_l": (18 * sag, 0, 0), "ear_r": (22 * sag, 0, 0),
		"root": (0, roll, 0),
	}
	sphi = math.radians(roll)
	return pose, (-0.66 * math.sin(sphi), 0, 0.25 * math.sin(sphi) - 0.14 * sag * (1 - phi))


def clip_howl(t: float) -> tuple:
	up = curve(t, [(0, 0), (0.25, 1), (0.78, 1), (1, 0)])
	jaw = curve(t, [(0, 0), (0.22, 0), (0.32, 1), (0.74, 1), (0.82, 0), (1, 0)])
	trem = math.sin(t * 2 * math.pi * 9) * up
	pose = {
		"neck": (-30 * up, 0, 0), "head": (-52 * up + 1.5 * trem, 0, 0), "jaw": (16 * jaw + 2 * trem, 0, 0),
		"chest": (-10 * up + 1.5 * math.sin(t * 2 * math.pi * 2) * up, 0, 0), "spine": (-4 * up, 0, 0), "hips": (3 * up, 0, 0),
		"upper_f_l": (6 * up, 0, 0), "upper_f_r": (6 * up, 0, 0), "lower_f_l": (-4 * up, 0, 0), "lower_f_r": (-4 * up, 0, 0),
		"upper_b_l": (8 * up, 0, 0), "upper_b_r": (8 * up, 0, 0), "lower_b_l": (-10 * up, 0, 0), "lower_b_r": (-10 * up, 0, 0),
		"foot_b_l": (3 * up, 0, 0), "foot_b_r": (3 * up, 0, 0),
		"tail1": (-6 * up, 0, 0), "tail2": (-14 * up, 0, 0), "tail3": (-10 * up, 0, 0),
		"ear_l": (-16 * up, 0, 0), "ear_r": (-16 * up, 0, 0),
	}
	return pose, (0, 0.04 * up, 0)


CLIPS = [
	("Idle_Loop", 60, clip_idle, True),
	("Walk_Loop", GAITS["Walk"]["frames"], clip_walk, True),
	("Trot_Loop", GAITS["Trot"]["frames"], clip_trot, True),
	("Run_Loop", GAITS["Run"]["frames"], clip_run, True),
	("Bite", 29, clip_bite, False),
	("Leap", 34, clip_leap, False),
	("Hit", 18, clip_hit, False),
	("Death", 54, clip_death, False),
	("Howl", 66, clip_howl, False),
]


# --- Main -------------------------------------------------------------------------------------------

def main() -> None:
	argv = sys.argv[sys.argv.index("--") + 1:] if "--" in sys.argv else []
	ap = argparse.ArgumentParser()
	ap.add_argument("--out", default=os.path.join(ROOT, "assets", "models", "creatures", "wolf"))
	ap.add_argument("--blend", default="")
	args = ap.parse_args(argv)
	out = os.path.abspath(args.out)
	os.makedirs(out, exist_ok=True)

	bpy.ops.wm.read_factory_settings(use_empty=True)
	bpy.context.scene.render.fps = FPS
	bpy.context.scene.frame_start = 0

	tex_paths = {}
	for variant in VARIANTS:
		path = os.path.join(out, "textures", "wolf_%s.png" % variant)
		save_png(path, make_texture(variant))
		tex_paths[variant] = path

	rig = build_armature()
	mesh_obj = build_mesh()
	mat = bpy.data.materials.new("WolfFur")
	mat.use_nodes = True
	nt = mat.node_tree
	bsdf = nt.nodes["Principled BSDF"]
	img_node = nt.nodes.new("ShaderNodeTexImage")
	img_node.image = bpy.data.images.load(tex_paths["gray"])
	nt.links.new(img_node.outputs["Color"], bsdf.inputs["Base Color"])
	bsdf.inputs["Roughness"].default_value = 0.92
	mesh_obj.data.materials.append(mat)
	mesh_obj.parent = rig
	mod = mesh_obj.modifiers.new("Armature", "ARMATURE")
	mod.object = rig

	bpy.context.view_layer.objects.active = rig
	bpy.ops.object.mode_set(mode="POSE")
	r = Rig(rig)
	global KIN
	KIN = Kinematics(rig)
	for name, frames, fn, loop in CLIPS:
		r.clip(name, frames, fn, loop)
	bpy.ops.object.mode_set(mode="OBJECT")
	rig.animation_data.action = None
	for pb in rig.pose.bones:
		pb.rotation_quaternion = (1, 0, 0, 0)
		pb.location = (0, 0, 0)

	if args.blend:
		os.makedirs(os.path.dirname(os.path.abspath(args.blend)), exist_ok=True)
		bpy.ops.wm.save_as_mainfile(filepath=os.path.abspath(args.blend))

	bpy.ops.export_scene.gltf(
		filepath=os.path.join(out, "wolf.glb"), export_format="GLB", export_yup=True,
		export_apply=False, export_animations=True, export_animation_mode="ACTIONS",
		export_force_sampling=True, export_optimize_animation_size=False, export_skins=True,
		export_image_format="NONE", export_texcoords=True, export_normals=True,
	)
	tris = sum(len(p.vertices) - 2 for p in mesh_obj.data.polygons)
	print("WOLF feet: worst toe error %.4f m; design speeds %s; stance travel %s" % (
		WORST_FOOT_ERROR[0], DESIGN_SPEEDS, {k: round(stance_travel(v), 3) for k, v in GAITS.items()}))
	print("WOLF verts=%d tris=%d bones=%d clips=%d" % (len(mesh_obj.data.vertices), tris, len(BONE_ORDER), len(CLIPS)))


main()
