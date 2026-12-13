"""Per-zone capture bench (MUN-60): the report side of `python tools/quality/run.py mundo --zone=<id>`.

The Godot steps (build, plan view, review cameras with their metrics) are launched by run.py; this module
turns their output into what a person looks at: the plan view with the names of the marks written on it,
the contact sheet of the review cameras, and an index.md that lists every view with its draw calls and
primitives next to the budget of the zone.

Layout of the output folder (by default build/zones/<id>/):

    plan/plan.png, plan.json, plan_labeled.png
    cameras/<view>.png, metricas.txt, metrics.json, contact_sheet.png
    validate.json            (from tools/zones/build_zone.gd, when the zone is built from a layout)
    index.md
"""
import json
import re
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(HERE))

ZONE_STEPS = ("build", "plan", "cameras", "metrics")


def read_budget(zone_id):
    """max_draw_calls and max_primitives of data/zones/<id>.tres, or an empty dict if the zone has no definition."""
    path = ROOT / "data" / "zones" / ("%s.tres" % zone_id)
    if not path.exists():
        return {}
    text = path.read_text(encoding="utf-8")
    budget = {}
    for key in ("max_draw_calls", "max_primitives", "max_load_s"):
        match = re.search(r"^%s = ([0-9.]+)" % key, text, re.MULTILINE)
        if match:
            budget[key] = float(match.group(1))
    return budget


def annotate_plan(plan_dir):
    """plan_labeled.png: the plan with the name of each mark of plan.json. Returns its path, or None without Pillow or a plan."""
    from PIL import Image, ImageDraw, ImageFont
    plan_dir = Path(plan_dir)
    image_path = plan_dir / "plan.png"
    json_path = plan_dir / "plan.json"
    if not image_path.exists() or not json_path.exists():
        return None
    marks = json.loads(json_path.read_text(encoding="utf-8")).get("marks", [])
    image = Image.open(image_path).convert("RGB")
    draw = ImageDraw.Draw(image)
    try:
        font = ImageFont.truetype("arial.ttf", max(12, image.width // 90))
    except OSError:
        font = ImageFont.load_default()
    colors = {"poi": (255, 235, 200), "pass": (255, 240, 120), "place": (230, 230, 255)}
    for mark in marks:
        x, y = mark["x"], mark["y"]
        text = mark["id"]
        box = draw.textbbox((x + 8, y - 7), text, font=font)
        draw.rectangle((box[0] - 2, box[1] - 1, box[2] + 2, box[3] + 1), fill=(0, 0, 0))
        draw.text((x + 8, y - 7), text, fill=colors.get(mark["kind"], (255, 255, 255)), font=font)
    out = plan_dir / "plan_labeled.png"
    image.save(out)
    return out


def contact_sheet(cameras_dir, columns=4, width=480):
    """cameras/contact_sheet.png from the PNGs of the folder (the same sheet as tools/quality/contact_sheet.py)."""
    cameras_dir = Path(cameras_dir)
    out = cameras_dir / "contact_sheet.png"
    pngs = sorted(p for p in cameras_dir.glob("*.png") if p.name != "contact_sheet.png")
    if not pngs:
        return None
    from PIL import Image, ImageDraw, ImageFont
    try:
        font = ImageFont.truetype("arial.ttf", 14)
    except OSError:
        font = ImageFont.load_default()
    cells = []
    for png in pngs:
        im = Image.open(png).convert("RGB")
        cells.append((png.stem, im.resize((width, int(im.height * width / im.width)))))
    cell_h = max(im.height for _, im in cells)
    rows = (len(cells) + columns - 1) // columns
    canvas = Image.new("RGB", (columns * width, rows * (cell_h + 18)), (20, 20, 20))
    draw = ImageDraw.Draw(canvas)
    for i, (name, im) in enumerate(cells):
        x, y = (i % columns) * width, (i // columns) * (cell_h + 18)
        canvas.paste(im, (x, y + 18))
        draw.text((x + 3, y + 1), name, fill=(255, 255, 255), font=font)
    canvas.save(out)
    return out


def write_index(out_dir, zone_id):
    """index.md: what was captured, with the metrics of every view against the budget. Returns the path."""
    out_dir = Path(out_dir)
    budget = read_budget(zone_id)
    lines = ["# Zone bench: %s" % zone_id, ""]
    plan = out_dir / "plan"
    if (plan / "plan.png").exists():
        lines += ["## Plan view", "", "![plan](plan/plan_labeled.png)" if (plan / "plan_labeled.png").exists()
                  else "![plan](plan/plan.png)", ""]
    validate = out_dir / "validate.json"
    if validate.exists():
        report = json.loads(validate.read_text(encoding="utf-8"))
        problems = report.get("problems", [])
        lines += ["## Validation", "", "%s" % ("no problems" if not problems else "%d problem(s)" % len(problems)), ""]
        lines += ["- %s" % p for p in problems]
        timings = report.get("timings_s", {})
        if timings:
            lines += ["", "Times (s) and sizes: " + ", ".join("%s %s" % (k, v) for k, v in sorted(timings.items())), ""]
    metrics = out_dir / "cameras" / "metrics.json"
    if metrics.exists():
        data = json.loads(metrics.read_text(encoding="utf-8"))
        views = data.get("views", [])
        lines += ["## Review cameras (%d)" % len(views), "", "![contact sheet](cameras/contact_sheet.png)", "",
                  "Adapter: %s, window %s" % (data.get("adapter", "?"), data.get("window", "?")), ""]
        lines += ["| view | fps | draw calls | primitives | objects | budget |", "|---|---|---|---|---|---|"]
        over = 0
        for view in views:
            note = ""
            if budget:
                calls_over = view["draw_calls"] > budget.get("max_draw_calls", 1e12)
                prims_over = view["primitives"] > budget.get("max_primitives", 1e12)
                note = "over" if calls_over or prims_over else "ok"
                over += 1 if note == "over" else 0
            lines.append("| [%s](cameras/%s.png) | %s | %s | %s | %s | %s |" % (
                view["view"], view["view"], view["fps"], view["draw_calls"], view["primitives"], view["objects"], note))
        if budget:
            lines += ["", "Budget: %d draw calls, %d primitives; %d view(s) over it." % (
                budget.get("max_draw_calls", 0), budget.get("max_primitives", 0), over)]
        lines.append("")
    path = out_dir / "index.md"
    path.write_text("\n".join(lines), encoding="utf-8")
    return path
