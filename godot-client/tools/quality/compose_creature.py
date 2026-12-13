#!/usr/bin/env python
"""Joins the frames of `sc_lobo.gd` into one strip per clip, a GIF and an MP4 per clip (ART-78).

    python tools/quality/compose_creature.py --frames build/lobo_frames --out <folder> [--poses 8] | --variants <dir_gray> <dir_frost> <dir_ash>
    python tools/quality/compose_creature.py --out <folder> --compare <before_frames> <after_frames>

For each clip folder in --frames (with `side_NNN.png` and `front_NNN.png`) it writes to --out:
  <clip>_strip.png   two rows (side, front three-quarter) of N poses evenly spread over the clip, labeled
  <clip>.gif         both cameras side by side (loops; the looping clips are repeated 3 times in the mp4)
  <clip>.mp4         same, H.264, for the devlog
--compare writes antes_despues.png: the frames of two captures (made with the same cameras) side by side, Idle and Run,
side and three-quarter view. It needs Pillow and ffmpeg on the PATH.
"""
import argparse
import glob
import os
import shutil
import subprocess
import sys

from PIL import Image, ImageDraw

LOOPING = ("Idle", "Walk", "Trot", "Run")
CELL = (480, 270)


def strip(clip_dir: str, clip: str, poses: int, out: str) -> None:
	side = sorted(glob.glob(os.path.join(clip_dir, "side_*.png")))
	front = sorted(glob.glob(os.path.join(clip_dir, "front_*.png")))
	n = len(side)
	idx = [round(i * (n - 1) / (poses - 1)) for i in range(poses)]
	sheet = Image.new("RGB", (CELL[0] * poses, CELL[1] * 2), (40, 42, 46))
	draw = ImageDraw.Draw(sheet)
	for col, i in enumerate(idx):
		for row, files in enumerate((side, front)):
			im = Image.open(files[i]).convert("RGB")
			w, h = im.size
			# Crop the middle band where the animal is, then fit the cell.
			box = (int(w * 0.12), int(h * 0.08), int(w * 0.88), int(h * 0.92))
			im = im.crop(box).resize(CELL, Image.LANCZOS)
			sheet.paste(im, (col * CELL[0], row * CELL[1]))
		draw.text((col * CELL[0] + 8, 6), "%s  %d/%d  %.2fs" % (clip, i + 1, n, i / 30.0), fill=(255, 255, 255))
	sheet.save(os.path.join(out, "%s_strip.png" % clip))


def video(clip_dir: str, clip: str, out: str) -> None:
	ff = shutil.which("ffmpeg")
	if ff is None:
		print("ffmpeg not found: no gif/mp4")
		return
	loops = 3 if clip in LOOPING else 1
	common = ["-framerate", "30", "-stream_loop", str(loops - 1)]
	inputs = common + ["-i", os.path.join(clip_dir, "side_%03d.png")] + common + ["-i", os.path.join(clip_dir, "front_%03d.png")]
	flt = "[0:v]crop=iw*0.76:ih*0.84:iw*0.12:ih*0.08,scale=640:-2[a];[1:v]crop=iw*0.76:ih*0.84:iw*0.12:ih*0.08,scale=640:-2[b];[a][b]hstack=inputs=2"
	subprocess.run([ff, "-y", "-loglevel", "error"] + inputs + ["-filter_complex", flt + ",format=yuv420p",
			"-c:v", "libx264", "-crf", "20", os.path.join(out, "%s.mp4" % clip)], check=True)
	subprocess.run([ff, "-y", "-loglevel", "error"] + inputs + ["-filter_complex",
			flt.replace("scale=640", "scale=420") + ",split[s0][s1];[s0]palettegen=max_colors=96[p];[s1][p]paletteuse=dither=bayer:bayer_scale=4",
			"-loop", "0", os.path.join(out, "%s.gif" % clip)], check=True)


def variants_sheet(dirs: list, out: str) -> None:
	"""One sheet with the side and front view of the first frame of Idle for each recolor (a folder per variant)."""
	sheet = Image.new("RGB", (CELL[0] * 2, CELL[1] * len(dirs)), (40, 42, 46))
	draw = ImageDraw.Draw(sheet)
	for row, d in enumerate(dirs):
		for col, cam in enumerate(("side", "front")):
			im = Image.open(os.path.join(d, "Idle", "%s_000.png" % cam)).convert("RGB")
			w, h = im.size
			im = im.crop((int(w * 0.12), int(h * 0.08), int(w * 0.88), int(h * 0.92))).resize(CELL, Image.LANCZOS)
			sheet.paste(im, (col * CELL[0], row * CELL[1]))
		draw.text((8, row * CELL[1] + 6), os.path.basename(os.path.normpath(d)), fill=(255, 255, 255))
	sheet.save(os.path.join(out, "variants.png"))


def compare_sheet(before: str, after: str, out: str) -> None:
	"""Before and after side by side, in the same cameras: rows Idle and Run, each with the side and the front view."""
	rows = [("Idle", "side", 0), ("Idle", "front", 0), ("Run", "side", 3), ("Run", "front", 3)]
	cell = (640, 360)
	sheet = Image.new("RGB", (cell[0] * 2, cell[1] * len(rows)), (40, 42, 46))
	draw = ImageDraw.Draw(sheet)
	for r, (clip, cam, idx) in enumerate(rows):
		for c, (folder, label) in enumerate(((before, "before (v1)"), (after, "after (v2)"))):
			im = Image.open(os.path.join(folder, clip, "%s_%03d.png" % (cam, idx))).convert("RGB")
			w, h = im.size
			im = im.crop((int(w * 0.12), int(h * 0.08), int(w * 0.88), int(h * 0.92))).resize(cell, Image.LANCZOS)
			sheet.paste(im, (c * cell[0], r * cell[1]))
			draw.text((c * cell[0] + 8, r * cell[1] + 6), "%s  %s  %s" % (label, clip, "side" if cam == "side" else "three-quarter"), fill=(255, 255, 255))
	sheet.save(os.path.join(out, "antes_despues.png"))


def main() -> None:
	ap = argparse.ArgumentParser()
	ap.add_argument("--frames", default="")
	ap.add_argument("--compare", nargs=2, default=[], help="folders of frames before and after, for antes_despues.png")
	ap.add_argument("--out", required=True)
	ap.add_argument("--poses", type=int, default=8)
	ap.add_argument("--variants", nargs="*", default=[], help="folders of Idle frames, one per recolor, for variants.png")
	args = ap.parse_args()
	os.makedirs(args.out, exist_ok=True)
	if args.compare:
		compare_sheet(args.compare[0], args.compare[1], args.out)
		return
	if args.variants:
		variants_sheet(args.variants, args.out)
		return
	for clip_dir in sorted(glob.glob(os.path.join(args.frames, "*", ""))):
		clip = os.path.basename(os.path.normpath(clip_dir))
		if not glob.glob(os.path.join(clip_dir, "side_*.png")):
			continue
		strip(clip_dir, clip, args.poses, args.out)
		video(clip_dir, clip, args.out)
		print("ok", clip)


if __name__ == "__main__":
	sys.exit(main())
