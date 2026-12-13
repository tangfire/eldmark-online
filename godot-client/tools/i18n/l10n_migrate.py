#!/usr/bin/env python3
"""Mechanical migration of Spanish text to L10n, with proof (docs/localization.md section 10.4).

The flow is the one of the comment translation: extract segments, translate them, apply them, prove the result.

	python -I tools/i18n/l10n_migrate.py extract --files "scripts/client/ui/title_screen.gd" --out build/l10n/segments.json
	  (a translator, usually an agent, fills "en", "ctx" and "treat" of every segment)
	python -I tools/i18n/l10n_migrate.py apply build/l10n/segments.json [--dry-run]
	python -I tools/i18n/l10n_migrate.py verify --base main

extract  writes one segment per candidate literal: the file, the line, the Spanish text, the code line and a
         proposed treatment. .tscn and .tres files give one segment per text property.
apply    rewrites the files and adds every pair to locale/es.po: the English as msgid and the old Spanish,
         verbatim, as msgstr (it also regenerates the template). Two different Spanish texts for the same
         English and context are refused.
verify   proves a change against a base: for GDScript it undoes every allowed transformation in the new file (a
         literal replaced by its English, an L10n wrapper around an expression, bind in place of a text
         assignment, the "# l10n" comments) and demands the token stream of the old file; for .tscn and .tres
         only the text properties may change, each to a msgid whose msgstr is the old value.

Treatments of a segment ("treat"):
	t       the literal becomes L10n.t("<English>") where it stands
	bind    `node.text = "<Spanish>"` becomes L10n.bind(node, "<English>") (also tooltip_text, placeholder_text, title)
	const   a `const NAME = "<Spanish>"` stored as it is: the literal becomes the English text, the line gets a
	        "# l10n" comment and every read of NAME in the file is wrapped in L10n.t(NAME, ctx)
	mark    the literal becomes L10n.mark("<English>"): for a text stored as it is in a variable or table; the
	        reads are wrapped by hand
	ignore  not interface text: "# l10n-ignore: <reason>" is added to the line
	manual  everything else (formatted or concatenated text, tables, reads through other files): left for the
	        hand pass
	scene   a .tscn or .tres text property: the value becomes the English text

Python 3.14, standard library only.
"""

from __future__ import annotations

import argparse
import difflib
import fnmatch
import hashlib
import json
import re
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import i18nlib as L  # noqa: E402
import l10n_extract as X  # noqa: E402
import l10n_po as Lpo  # noqa: E402
import l10n_pofile as P  # noqa: E402
import l10n_text as T  # noqa: E402

REPO_ROOT = X.REPO_ROOT
ES_PATH = "locale/es.po"
SCOPE_PATH = X.SCOPE_PATH
TREATMENTS = ("t", "bind", "const", "mark", "ignore", "manual", "scene")
# Files a mechanical commit may touch besides the migrated sources.
ALWAYS_ALLOWED = (ES_PATH, X.TEMPLATE_PATH, SCOPE_PATH)
SOURCE_ROOTS = ("scripts/", "scenes/", "data/", "assets/")


class MigrateError(Exception):
	pass


def gd_quote(text: str) -> str:
	"""A GDScript string literal with [text] as its value."""
	out = text.replace("\\", "\\\\").replace('"', '\\"').replace("\n", "\\n").replace("\t", "\\t")
	return f'"{out}"'


def ctx_arg(ctx: str) -> str:
	return f', &"{ctx}"' if ctx else ""


def segment_id(ref: str, offset: int, text: str) -> str:
	return hashlib.sha1(f"{ref}:{offset}:{text}".encode()).hexdigest()[:8]


# ---------------------------------------------------------------------------------------------
# extract
# ---------------------------------------------------------------------------------------------

def _code_line(text: str, offset: int) -> str:
	start = text.rfind("\n", 0, offset) + 1
	end = text.find("\n", offset)
	return text[start:end if end != -1 else len(text)].strip()


def _foreign_reads(root: Path, ref: str, name: str) -> bool:
	"""The constant [name] is read from another file of scripts/ (ClassName.NAME)."""
	pattern = re.compile(r"\.\s*" + re.escape(name) + r"\b")
	for path in (root / "scripts").rglob("*.gd"):
		rel = path.relative_to(root).as_posix()
		if rel != ref and pattern.search(path.read_text(encoding="utf-8")):
			return True
	return False


def propose(a: T.Analysis, index: int, root: Path) -> tuple[str, str, str]:
	"""(treatment, property, why) proposed for the string token [index]."""
	toks = a.toks
	# Inside a constant: a simple string constant can be marked; a table is left for the hand pass.
	for const in a.consts.values():
		if const.start <= index < const.end:
			if const.simple and not _foreign_reads(root, a.ref, const.name):
				return "const", "", ""
			if const.simple:
				return "manual", "", f"{const.name} is read from another file"
			return "manual", "", f"inside the table {const.name}: mark it with '# l10n' and wrap its reads by hand"
	# `node.text = "literal"` as a whole statement.
	if index >= 3 and a.is_op(index - 1, "=") and not a.is_op(index - 2, "=") \
			and toks[index - 2].kind == "id" and toks[index - 2].text in T.TEXT_PROPERTIES \
			and a.is_op(index - 3, ".") and (index + 1 >= len(toks) or a.line(index + 1) > a.line(index)):
		return "bind", toks[index - 2].text, ""
	# A fragment of a concatenation.
	if a.is_op(index - 1, "+") or (index + 1 < len(toks) and a.is_op(index + 1, "+")):
		return "manual", "", "part of a concatenation: write one sentence with placeholders"
	return "t", "", ""


def extract_gd(root: Path, ref: str) -> list[dict]:
	text = (root / ref).read_text(encoding="utf-8")
	a, findings = T.analyze_findings(ref, text, migrated=False)
	tokens: dict[int, str] = {}
	for f in findings:
		if f.token is not None:
			tokens.setdefault(f.token, f.kind)
		elif f.kind == "sink-const" and f.const in a.consts:
			for s in a.consts[f.const].strings:
				tokens.setdefault(s, "sink-const")
	segments: list[dict] = []
	for index in sorted(tokens):
		tok = a.toks[index]
		if index in a.excluded or a.in_l10n_call(index) or a.line(index) in a.line_ignored:
			continue
		treat, prop, why = propose(a, index, root)
		value = a.value(index)
		segments.append({
			"id": segment_id(ref, tok.start, value), "file": ref, "line": a.line(index), "offset": tok.start,
			"end": tok.end, "kind": "gd", "es": value, "code": _code_line(text, tok.start), "treat": treat,
			"prop": prop, "why": why, "en": "", "ctx": "", "reason": "",
		})
	return segments


def extract_scene(root: Path, ref: str) -> list[dict]:
	text = (root / ref).read_text(encoding="utf-8")
	suffix = Path(ref).suffix
	sections = X.parse_sections(text, ref)
	segments: list[dict] = []
	scripts: dict[str, str] = {}
	for section in sections:
		if section.kind == "ext_resource" and section.attrs.get("type") == "Script":
			scripts[section.attrs.get("id", "")] = section.attrs.get("path", "")
	cache: dict[str, str] = {}
	for number, section in enumerate(sections):
		where = f"{ref}:{section.line}: "
		props: dict[str, str] = {}
		ctx = ""
		if suffix == ".tscn" and section.kind == "node" and section.attrs.get("type") in X.SCENE_TEXT_PROPERTIES:
			if section.props.get("metadata/l10n_raw", "").strip() == "true":
				continue
			for prop in X.SCENE_TEXT_PROPERTIES[section.attrs["type"]]:
				props[prop] = ""
			ctx_value = section.props.get("metadata/l10n_ctx")
			ctx = (X.scene_string(ctx_value, where) or "") if ctx_value is not None else ""
		elif suffix == ".tres" and section.kind in ("resource", "sub_resource"):
			match = re.match(r'ExtResource\("([^"]+)"\)', section.props.get("script", "").strip())
			if match is None or match.group(1) not in scripts:
				continue
			fields = X.RESOURCE_FIELDS.get(X._class_name_of(scripts[match.group(1)], root, cache))
			if fields is None:
				continue
			for prop, field_ctx in fields.items():
				props[prop] = field_ctx
		else:
			continue
		for prop, field_ctx in props.items():
			if prop not in section.props:
				continue
			value = X.scene_string(section.props[prop], where)
			if not value or not T.has_letter(value):
				continue
			name = section.attrs.get("name", section.kind)
			segments.append({
				"id": segment_id(ref, number, prop + value), "file": ref, "line": section.line, "section": number,
				"kind": "scene", "es": value, "code": f"{name}.{prop} = {section.props[prop]}", "treat": "scene",
				"prop": prop, "why": "", "en": "", "ctx": ctx or field_ctx, "reason": "",
			})
	return segments


def cmd_extract(args: argparse.Namespace) -> int:
	root: Path = args.root
	refs = _expand(root, args.files)
	if not refs:
		print("error: no file matches", file=sys.stderr)
		return 2
	segments: list[dict] = []
	for ref in refs:
		suffix = Path(ref).suffix
		if suffix == ".gd":
			segments.extend(extract_gd(root, ref))
		elif suffix in (".tscn", ".tres"):
			segments.extend(extract_scene(root, ref))
	out = Path(args.out)
	out.parent.mkdir(parents=True, exist_ok=True)
	_keep_build_out_of_the_project(root, out)
	with open(out, "w", encoding="utf-8", newline="\n") as handle:
		json.dump({"segments": segments}, handle, ensure_ascii=False, indent=1)
		handle.write("\n")
	counts: dict[str, int] = {}
	for seg in segments:
		counts[seg["treat"]] = counts.get(seg["treat"], 0) + 1
	print(f"wrote {out}: {len(segments)} segment(s) in {len(refs)} file(s) {counts}")
	return 0


def _keep_build_out_of_the_project(root: Path, out: Path) -> None:
	"""A file written under build/ must not be seen by Godot: a .gd copy there (a mechanical version of a
	script, say) registers its class_name and hides the real script. build/.gdignore prevents it."""
	build = root / "build"
	try:
		out.resolve().relative_to(build.resolve())
	except ValueError:
		return
	ignore = build / ".gdignore"
	if not ignore.exists():
		ignore.write_text("", encoding="utf-8")


def _expand(root: Path, patterns: list[str]) -> list[str]:
	found: set[str] = set()
	for pattern in patterns:
		for match in root.glob(pattern):
			if match.is_file():
				found.add(match.relative_to(root).as_posix())
	return sorted(found)


# ---------------------------------------------------------------------------------------------
# apply
# ---------------------------------------------------------------------------------------------

@dataclass
class Edit:
	start: int
	end: int
	text: str


def _check_english(seg: dict, problems: list[str]) -> None:
	where = f"{seg['file']}:{seg['line']}: "
	en = seg["en"]
	if not en:
		problems.append(f"{where}{seg['es']!r} has no English text yet")
		return
	if Lpo.looks_spanish(en):
		problems.append(f"{where}the English text {en!r} looks Spanish")
	if Lpo.placeholders(en) != Lpo.placeholders(seg["es"]):
		problems.append(f"{where}{en!r} and {seg['es']!r} use different placeholders")
	if Lpo.bbcode_tags(en) != Lpo.bbcode_tags(seg["es"]):
		problems.append(f"{where}{en!r} and {seg['es']!r} use different BBCode tags")


def _add_marker_edit(text: str, a: T.Analysis, line: int, comment: str, edits: list[Edit], seen: set[int]) -> str | None:
	"""An edit that appends [comment] to the end of [line]; an error text if the line already has a comment."""
	if line in seen:
		return None
	seen.add(line)
	if line in a.src.trailing or line in a.src.fullline:
		return f"line {line} already has a comment: put the marker by hand"
	start = a.src.starts[line - 1]
	end = text.find("\n", start)
	end = len(text) if end == -1 else end
	if text[end - 1:end] == "\r":
		end -= 1
	edits.append(Edit(end, end, "  # " + comment))
	return None


def apply_gd(root: Path, ref: str, segs: list[dict], problems: list[str], pairs: dict[tuple[str, str], str]) -> str | None:
	path = root / ref
	text = path.read_text(encoding="utf-8")
	a = T.Analysis(ref, text)
	by_offset = {a.toks[i].start: i for i, t in enumerate(a.toks) if t.kind == "str"}
	edits: list[Edit] = []
	marker_lines: set[int] = set()
	const_ctx: dict[str, str] = {}
	for seg in segs:
		treat = seg["treat"]
		where = f"{ref}:{seg['line']}: "
		index = by_offset.get(seg["offset"])
		if index is None or a.value(index) != seg["es"] or a.toks[index].end != seg["end"]:
			problems.append(f"{where}the file changed since the extraction: extract again")
			continue
		if treat == "manual":
			continue
		if treat == "ignore":
			if not seg["reason"]:
				problems.append(f"{where}ignore needs a reason")
				continue
			err = _add_marker_edit(text, a, seg["line"], "l10n-ignore: " + seg["reason"], edits, marker_lines)
			if err:
				problems.append(where + err)
			continue
		if treat not in ("t", "bind", "const", "mark"):
			problems.append(f"{where}unknown treatment {treat!r}")
			continue
		_check_english(seg, problems)
		if not seg["en"]:
			continue
		key = (seg["ctx"], seg["en"])
		if pairs.get(key, seg["es"]) != seg["es"]:
			problems.append(f"{where}{seg['en']!r} (context {seg['ctx']!r}) would stand for both {pairs[key]!r} and "
					f"{seg['es']!r}: give one of them a context")
			continue
		pairs[key] = seg["es"]
		tok = a.toks[index]
		inside = next((c for c in a.consts.values() if c.start <= index < c.end), None)
		en_lit = gd_quote(seg["en"])
		if treat == "t":
			if inside is not None:
				problems.append(f"{where}a constant cannot call L10n.t: use const, mark or manual")
				continue
			edits.append(Edit(tok.start, tok.end, f"L10n.t({en_lit}{ctx_arg(seg['ctx'])})"))
		elif treat == "mark":
			edits.append(Edit(tok.start, tok.end, f"L10n.mark({en_lit}{ctx_arg(seg['ctx'])})"))
		elif treat == "bind":
			prop = seg["prop"] or "text"
			ok = index >= 3 and a.is_op(index - 1, "=") and a.toks[index - 2].text == prop and a.is_op(index - 3, ".")
			first = index - 4
			while ok and first > 0 and a.line(first - 1) == a.line(index):
				first -= 1
			target = text[a.toks[first].start:a.toks[index - 4].end] if ok and index >= 4 else ""
			if not ok or not target or not re.fullmatch(r"[\w.$%\[\]()\"&^]+", target) \
					or (index + 1 < len(a.toks) and a.line(index + 1) == a.line(index)):
				problems.append(f"{where}bind needs a statement `node.{prop} = \"text\"`: use t or manual")
				continue
			extra = ctx_arg(seg["ctx"]) if (seg["ctx"] or prop != "text") else ""
			if prop != "text":
				extra = f', &"{seg["ctx"]}", &"{prop}"'
			edits.append(Edit(a.toks[first].start, tok.end, f"L10n.bind({target}, {en_lit}{extra})"))
		elif treat == "const":
			if inside is None or not inside.simple:
				problems.append(f"{where}const needs `const NAME = \"literal\"` stored as it is: use t or manual")
				continue
			if const_ctx.get(inside.name, seg["ctx"]) != seg["ctx"]:
				problems.append(f"{where}the constant {inside.name} has two contexts")
				continue
			const_ctx[inside.name] = seg["ctx"]
			edits.append(Edit(tok.start, tok.end, en_lit))
			marker = "l10n" + (f" ctx={seg['ctx']}" if seg["ctx"] else "")
			err = _add_marker_edit(text, a, inside.line, marker, edits, marker_lines)
			if err:
				problems.append(where + err)
	# Every read of a migrated constant is wrapped in L10n.t.
	for name, ctx in const_ctx.items():
		decl = a.consts[name]
		for i, tok in enumerate(a.toks):
			if tok.kind != "id" or tok.text != name or decl.decl < i < decl.start or i == decl.decl + 1:
				continue
			if i > 0 and (a.is_op(i - 1, ".") or a.is_id(i - 1, "const")):
				continue
			if a.in_l10n_call(i):
				continue
			if a.is_op(i - 1, "=") and i >= 2 and a.is_op(i - 2, "=") or a.is_op(i + 1, "=") and a.is_op(i + 2, "=") \
					or a.is_op(i - 1, "=") and i >= 2 and a.toks[i - 2].text in "!<>":
				problems.append(f"{ref}:{a.line(i)}: {name} is compared: decide by hand what it must compare")
				continue
			if a.is_op(i + 1, "["):
				problems.append(f"{ref}:{a.line(i)}: {name} is indexed: wrap it by hand")
				continue
			edits.append(Edit(tok.start, tok.end, f"L10n.t({name}{ctx_arg(ctx)})"))
	if not edits:
		return None
	edits.sort(key=lambda e: (e.start, e.end))
	for before, after in zip(edits, edits[1:]):
		if before.end > after.start:
			problems.append(f"{ref}: two edits overlap near line {text.count(chr(10), 0, after.start) + 1}")
			return None
	out = text
	for e in reversed(edits):
		out = out[:e.start] + e.text + out[e.end:]
	try:
		L.lex_gd(out)
	except ValueError as exc:
		problems.append(f"{ref}: the result does not tokenize: {exc}")
		return None
	return out


def apply_scene(root: Path, ref: str, segs: list[dict], problems: list[str], pairs: dict[tuple[str, str], str]) -> str | None:
	path = root / ref
	text = path.read_text(encoding="utf-8")
	suffix = path.suffix
	sections = X.parse_sections(text, ref)
	lines = text.split("\n")
	edits: list[tuple[int, int, list[str]]] = []  # (first line index, last line index (inclusive), new lines)
	for seg in segs:
		if seg["treat"] == "manual":
			continue
		where = f"{ref}:{seg['line']}: "
		if seg["treat"] != "scene":
			problems.append(f"{where}a scene or resource text uses the treatment 'scene' (or manual)")
			continue
		_check_english(seg, problems)
		if not seg["en"]:
			continue
		key = (seg["ctx"], seg["en"])
		if pairs.get(key, seg["es"]) != seg["es"]:
			problems.append(f"{where}{seg['en']!r} (context {seg['ctx']!r}) would stand for two Spanish texts")
			continue
		pairs[key] = seg["es"]
		section = sections[seg["section"]]
		raw = section.props.get(seg["prop"])
		if raw is None or X.scene_string(raw, where) != seg["es"]:
			problems.append(f"{where}the file changed since the extraction: extract again")
			continue
		header = section.line - 1  # index of the first line after the header
		start = header
		while start < len(lines) and not lines[start].startswith(seg["prop"] + " ="):
			start += 1
		if start >= len(lines):
			problems.append(f"{where}cannot find the property {seg['prop']}")
			continue
		end = start
		count = raw.count("\n")
		end = start + count
		new_lines = [f"{seg['prop']} = {gd_quote(seg['en'])}"]
		if suffix == ".tscn" and seg["ctx"] and "metadata/l10n_ctx" not in section.props:
			new_lines.append(f"metadata/l10n_ctx = {gd_quote(seg['ctx'])}")
		edits.append((start, end, new_lines))
	if suffix == ".tscn" and edits:
		script = _root_script(root, text, sections)
		if script is None or "L10n.bind_scene" not in script:
			problems.append(f"{ref}: the script of the scene must call L10n.bind_scene(self) (add it by hand)")
	if not edits:
		return None
	for start, end, new_lines in sorted(edits, reverse=True):
		lines[start:end + 1] = new_lines
	return "\n".join(lines)


def _root_script(root: Path, text: str, sections: list[X.Section]) -> str | None:
	scripts: dict[str, str] = {}
	for section in sections:
		if section.kind == "ext_resource" and section.attrs.get("type") == "Script":
			scripts[section.attrs.get("id", "")] = section.attrs.get("path", "")
	for section in sections:
		if section.kind == "node" and "parent" not in section.attrs:
			match = re.match(r'ExtResource\("([^"]+)"\)', section.props.get("script", "").strip())
			if match and match.group(1) in scripts:
				path = root / scripts[match.group(1)].removeprefix("res://")
				return path.read_text(encoding="utf-8") if path.is_file() else None
	return None


def add_to_scope(root: Path, refs: list[str]) -> list[str]:
	"""Appends the migrated files that the scope does not cover yet; returns them."""
	path = root / SCOPE_PATH
	covered = set(X.scope_files(root, X.read_scope(root)))
	missing = [ref for ref in refs if ref not in covered]
	if missing:
		text = path.read_text(encoding="utf-8") if path.is_file() else ""
		if text and not text.endswith("\n"):
			text += "\n"
		with open(path, "w", encoding="utf-8", newline="\n") as handle:
			handle.write(text + "".join(ref + "\n" for ref in missing))
	return missing


def cmd_apply(args: argparse.Namespace) -> int:
	root: Path = args.root
	segments: list[dict] = []
	for name in args.segments:
		segments.extend(json.loads(Path(name).read_text(encoding="utf-8"))["segments"])
	by_file: dict[str, list[dict]] = {}
	for seg in segments:
		by_file.setdefault(seg["file"], []).append(seg)
	problems: list[str] = []
	pairs: dict[tuple[str, str], str] = {}
	es_path = root / ES_PATH
	catalog = P.parse_file(es_path)
	existing = catalog.by_key()
	outputs: dict[str, str] = {}
	for ref, segs in sorted(by_file.items()):
		suffix = Path(ref).suffix
		if suffix == ".gd":
			new = apply_gd(root, ref, segs, problems, pairs)
		elif suffix in (".tscn", ".tres"):
			new = apply_scene(root, ref, segs, problems, pairs)
		else:
			problems.append(f"{ref}: cannot migrate this kind of file")
			continue
		if new is not None:
			outputs[ref] = new
	for (ctx, en), es in pairs.items():
		entry = existing.get((ctx, en))
		if entry is not None and entry.msgstr != es:
			problems.append(f"{ES_PATH}: {en!r} (context {ctx!r}) already means {entry.msgstr!r}, not {es!r}: "
					"give one of them a context")
	if problems:
		for problem in problems:
			print(problem, file=sys.stderr)
		print(f"{len(problems)} problem(s): nothing was written", file=sys.stderr)
		return 1
	if args.dry_run:
		print(f"would rewrite {len(outputs)} file(s) and add {len(pairs)} pair(s) to {ES_PATH}")
		return 0
	for ref, new in outputs.items():
		with open(root / ref, "w", encoding="utf-8", newline="\n") as handle:
			handle.write(new)
	added_to_scope = add_to_scope(root, sorted(outputs))
	template = X.build_template(root)
	if template.errors:
		for error in template.errors:
			print(f"error: {error}", file=sys.stderr)
		return 2
	with open(root / X.TEMPLATE_PATH, "w", encoding="utf-8", newline="\n") as handle:
		handle.write(X.format_template(template))
	parsed_template = P.parse_file(root / X.TEMPLATE_PATH)
	merged = Lpo.merge(parsed_template, catalog)
	added = 0
	for entry in merged.live():
		es = pairs.get(entry.key)
		if es is not None and not entry.msgstr:
			entry.msgstr = es
			added += 1
	with open(es_path, "w", encoding="utf-8", newline="\n") as handle:
		handle.write(P.format_file(merged))
	print(f"rewrote {len(outputs)} file(s), added {added} entr(ies) to {ES_PATH} and regenerated the template")
	if added_to_scope:
		print(f"added to {SCOPE_PATH}: {', '.join(added_to_scope)}")
	skipped = [s for s in segments if s["treat"] == "manual"]
	if skipped:
		print(f"{len(skipped)} segment(s) left for the hand pass (manual):")
		for seg in skipped:
			print(f"  {seg['file']}:{seg['line']}: {seg['es']!r} {seg.get('why', '')}")
	return 0


# ---------------------------------------------------------------------------------------------
# verify
# ---------------------------------------------------------------------------------------------

Norm = tuple[str, str, int]  # kind, value, line (in the file it came from)


class Reverter:
	"""Undoes the allowed transformations of a migrated GDScript file."""

	def __init__(self, ref: str, text: str, es: dict[tuple[str, str], P.Entry], problems: list[str]):
		self.ref = ref
		self.a = T.Analysis(ref, text)
		self.es = es
		self.problems = problems
		self.counts: dict[str, int] = {}
		self.const_ctx: dict[int, str] = {}
		self.consts: dict[str, X.MarkedConst] = {}
		self.wrapped_reads: set[int] = set()  # the tokens of marked constants that are the text of an L10n.t
		self.expression_wraps = 0  # L10n.t around something that is not a marked constant
		for const in X.marked_consts(self.a.src):
			self.consts[const.name] = const
			for s in const.strings:
				self.const_ctx[s] = const.ctx

	def error(self, index: int, message: str) -> None:
		self.problems.append(f"{self.ref}:{self.a.line(index)}: {message}")

	def old_text(self, index: int, msgid: str, ctx: str) -> str | None:
		entry = self.es.get((ctx, msgid))
		if entry is None or not entry.msgstr or entry.fuzzy or entry.plural is not None:
			self.error(index, f"{msgid!r} (context {ctx!r}) has no plain entry in {ES_PATH}")
			return None
		return entry.msgstr

	def literal(self, arg: list[int]) -> str | None:
		"""The value of an argument that is a string or a &"string"."""
		toks = self.a.toks
		if len(arg) == 1 and toks[arg[0]].kind == "str":
			return self.a.value(arg[0])
		if len(arg) == 2 and self.a.is_op(arg[0], "&") and toks[arg[1]].kind == "str":
			return self.a.value(arg[1])
		return None

	def revert(self, lo: int, hi: int) -> list[Norm]:
		"""The tokens lo..hi-1 of the new file, as the old file would have them."""
		a = self.a
		toks = a.toks
		out: list[Norm] = []
		i = lo
		while i < hi:
			tok = toks[i]
			line = a.line(i)
			if tok.kind == "id" and tok.text == "L10n" and i + 3 < hi and a.is_op(i + 1, ".") \
					and toks[i + 2].kind == "id" and a.is_op(i + 3, "("):
				name = toks[i + 2].text
				args, close = a.src.split_args(i + 3)
				if name in ("t", "mark", "bind") and 1 <= len(args) <= 4:
					done = self.revert_call(name, args, i, line, out)
					if done:
						i = close + 1
						continue
				# Any other call (raw, tf, unbind, a bind with a text that is not a literal...) and a call
				# of a shape that is not a migration is kept as it is: it is no transformation, so it has to
				# be in the base too, and the comparison says so if it is not.
			if tok.kind == "str" and i in self.const_ctx:
				old = self.old_text(i, a.value(i), self.const_ctx[i])
				out.append(("str", old if old is not None else a.value(i), line))
				self.counts["const"] = self.counts.get("const", 0) + 1
				i += 1
				continue
			out.append(("str", a.value(i), line) if tok.kind == "str" else (tok.kind, tok.text, line))
			i += 1
		return out

	def revert_call(self, name: str, args: list[list[int]], i: int, line: int, out: list[Norm]) -> bool:
		a = self.a
		if name == "bind":
			if len(args) < 2:
				return False
			msgid = self.literal(args[1]) if len(args[1]) == 1 else None
			ctx = (self.literal(args[2]) or "") if len(args) > 2 else ""
			prop = (self.literal(args[3]) or "") if len(args) > 3 else "text"
			if msgid is None or (len(args) > 2 and self.literal(args[2]) is None) or not prop:
				return False
			old = self.old_text(i, msgid, ctx)
			out.extend(self.revert(args[0][0], args[0][-1] + 1))
			out.append(("op", ".", line))
			out.append(("id", prop, line))
			out.append(("op", "=", line))
			out.append(("str", old if old is not None else msgid, line))
			self.counts["bind"] = self.counts.get("bind", 0) + 1
			return True
		if len(args) > 2:
			return False
		ctx = ""
		if len(args) == 2:
			value = self.literal(args[1])
			if value is None:
				return False
			ctx = value
		first = args[0]
		if len(first) == 1 and a.toks[first[0]].kind == "str":
			old = self.old_text(i, a.value(first[0]), ctx)
			out.append(("str", old if old is not None else a.value(first[0]), a.line(first[0])))
			self.counts["mark" if name == "mark" else "t"] = self.counts.get("mark" if name == "mark" else "t", 0) + 1
			return True
		if name == "mark":
			return False
		if len(first) == 1 and a.toks[first[0]].kind == "id" and a.toks[first[0]].text in self.consts:
			const = self.consts[a.toks[first[0]].text]
			if name == "t" and ctx != const.ctx:
				self.error(i, f"L10n.t({const.name}) uses the context {ctx!r} but the constant is marked with {const.ctx!r}")
			self.wrapped_reads.add(first[0])
		elif name == "t":
			self.expression_wraps += 1
		out.extend(self.revert(first[0], first[-1] + 1))
		self.counts["wrap"] = self.counts.get("wrap", 0) + 1
		return True


def _allowed_comment(text: str) -> bool:
	body = text.lstrip("#").strip()
	return bool(re.match(r"^(l10n\b|TRANSLATORS:)", body))


def verify_gd(ref: str, old_text: str, new_text: str, es: dict[tuple[str, str], P.Entry]) -> tuple[list[str], dict[str, int]]:
	problems: list[str] = []
	try:
		reverter = Reverter(ref, new_text, es, problems)
		new_toks = reverter.revert(0, len(reverter.a.toks))
		# The base goes through the same undoing: a file that was migrated before (a second increment on the
		# same screen) has its L10n calls and its comments in the base too, and they must not count as changes.
		base_problems: list[str] = []
		base_reverter = Reverter(ref, old_text, es, base_problems)
		old_toks = base_reverter.revert(0, len(base_reverter.a.toks))
		old_comments = [c.marker + c.rest for c in L.lex_gd(old_text)[1]]
		new_comments = [c.marker + c.rest for c in L.lex_gd(new_text)[1]]
	except (ValueError, X.ExtractError) as exc:
		return [f"{ref}: cannot read the file: {exc}"], {}
	old_comments = [c for c in old_comments if not (not c.startswith("##") and _allowed_comment(c))]
	new_comments = [c for c in new_comments if not (not c.startswith("##") and _allowed_comment(c))]
	problems.extend(f"{p} (in the base)" for p in base_problems)
	# A constant that this change marks shows English unless every read is wrapped (what `apply` does).
	toks = reverter.a.toks
	for name, const in reverter.consts.items():
		if name in base_reverter.consts:
			continue
		for i, tok in enumerate(toks):
			if tok.kind == "id" and tok.text == name and i != const.decl + 1 and i not in reverter.wrapped_reads 					and not (i > 0 and reverter.a.is_op(i - 1, ".")):
				problems.append(f"{ref}:{reverter.a.line(i)}: {name} is marked but read without L10n.t: a Spanish player would see English")
	if reverter.expression_wraps > base_reverter.expression_wraps:
		problems.append(f"{ref}: L10n.t wraps an expression that is not a marked constant: a mechanical change wraps only "
				"the reads of the constants it marks")
	if problems:
		return problems, reverter.counts
	a = [(k, v) for k, v, _ in old_toks]
	b = [(k, v) for k, v, _ in new_toks]
	if a != b:
		matcher = difflib.SequenceMatcher(None, a, b, autojunk=False)
		shown = 0
		for tag, i1, i2, j1, j2 in matcher.get_opcodes():
			if tag == "equal":
				continue
			old_line = old_toks[i1][2] if i1 < len(old_toks) else (old_toks[-1][2] if old_toks else 0)
			new_line = new_toks[j1][2] if j1 < len(new_toks) else (new_toks[-1][2] if new_toks else 0)
			problems.append(f"{ref}: not an allowed change near line {new_line} (base line {old_line}): "
					f"{' '.join(v for _, v in a[i1:i2])[:80]!r} became {' '.join(v for _, v in b[j1:j2])[:80]!r}")
			shown += 1
			if shown >= 5:
				break
	if old_comments != new_comments:
		problems.append(f"{ref}: comments other than '# l10n', '# l10n-ignore' and '# TRANSLATORS' changed")
	return problems, reverter.counts


def verify_scene(root: Path, ref: str, old_text: str, new_text: str, es: dict[tuple[str, str], P.Entry]) -> tuple[list[str], dict[str, int]]:
	problems: list[str] = []
	suffix = Path(ref).suffix
	old = X.parse_sections(old_text, ref)
	new = X.parse_sections(new_text, ref)
	counts = {"text": 0}
	if len(old) != len(new):
		return [f"{ref}: the number of sections changed ({len(old)} -> {len(new)})"], counts
	cache: dict[str, str] = {}

	def allowed_props(section: X.Section, sections: list[X.Section]) -> dict[str, str]:
		if suffix == ".tscn":
			if section.kind == "node" and section.attrs.get("type") in X.SCENE_TEXT_PROPERTIES:
				return {p: "" for p in X.SCENE_TEXT_PROPERTIES[section.attrs["type"]]}
			return {}
		if section.kind in ("resource", "sub_resource"):
			scripts = {s.attrs.get("id", ""): s.attrs.get("path", "") for s in sections
					if s.kind == "ext_resource" and s.attrs.get("type") == "Script"}
			match = re.match(r'ExtResource\("([^"]+)"\)', section.props.get("script", "").strip())
			if match and match.group(1) in scripts:
				return dict(X.RESOURCE_FIELDS.get(X._class_name_of(scripts[match.group(1)], root, cache), {}))
		return {}

	changed = False
	for o, n in zip(old, new):
		where = f"{ref}:{n.line}"
		if (o.kind, o.attrs) != (n.kind, n.attrs):
			problems.append(f"{where}: the section header changed")
			continue
		allowed = allowed_props(n, new)
		raw = n.props.get("metadata/l10n_raw", "").strip() == "true"
		ctx_new = X.scene_string(n.props.get("metadata/l10n_ctx", ""), where) if "metadata/l10n_ctx" in n.props else None
		for key in sorted(set(o.props) | set(n.props)):
			ov, nv = o.props.get(key), n.props.get(key)
			if ov == nv:
				continue
			if key == "metadata/l10n_ctx" and ov is None and ctx_new is not None and suffix == ".tscn":
				continue
			if key in allowed and ov is not None and nv is not None and not raw:
				old_value = X.scene_string(ov, where)
				new_value = X.scene_string(nv, where)
				ctx = (ctx_new or "") if suffix == ".tscn" else allowed[key]
				entry = es.get((ctx, new_value or ""))
				if old_value is None or new_value is None:
					problems.append(f"{where}: {key} is not a plain string")
				elif entry is None or entry.msgstr != old_value or entry.fuzzy:
					problems.append(f"{where}: {key} = {new_value!r} (context {ctx!r}) is not an entry of {ES_PATH} "
							f"whose Spanish is exactly {old_value!r}")
				else:
					counts["text"] += 1
					changed = True
				continue
			problems.append(f"{where}: the property {key} changed and it is not a text property")
	if changed and suffix == ".tscn":
		script = _root_script(root, new_text, new)
		if script is None or "L10n.bind_scene" not in script:
			problems.append(f"{ref}: the script of the scene does not call L10n.bind_scene")
	return problems, counts


def git(root: Path, *args: str) -> bytes:
	return subprocess.run(["git", "-C", str(root), *args], capture_output=True, check=True).stdout


def git_text(root: Path, rev: str, ref: str) -> str | None:
	result = subprocess.run(["git", "-C", str(root), "show", f"{rev}:{ref}"], capture_output=True, check=False)
	return result.stdout.decode("utf-8") if result.returncode == 0 else None


def changed_files(root: Path, base: str, head: str | None) -> dict[str, str]:
	"""path -> status (A, M, D, R...) between [base] and [head] (the working tree when [head] is None)."""
	args = ["diff", "--name-status", "--no-renames", base] + ([head] if head else [])
	result: dict[str, str] = {}
	for line in git(root, *args).decode("utf-8").split("\n"):
		if line.strip():
			status, path = line.split("\t", 1)
			result[path] = status[0]
	if head is None:
		for path in git(root, "ls-files", "--others", "--exclude-standard").decode("utf-8").split("\n"):
			if path.strip():
				result[path] = "A"
	return result


def verify_change(root: Path, base: str, head: str | None, allow: list[str]) -> tuple[list[str], list[str]]:
	"""(problems, report lines) for the change between [base] and [head]."""
	problems: list[str] = []
	report: list[str] = []
	files = changed_files(root, base, head)

	def read_new(ref: str) -> str:
		if head is None:
			return (root / ref).read_text(encoding="utf-8")
		return git_text(root, head, ref) or ""

	try:
		es_new = P.parse(read_new(ES_PATH), ES_PATH)
	except P.PoError as exc:
		return [f"{ES_PATH}: {exc}"], report
	es = es_new.by_key()
	es_old_text = git_text(root, base, ES_PATH)
	if es_old_text is not None:
		for key, entry in P.parse(es_old_text, ES_PATH).by_key().items():
			now = es.get(key)
			if now is None or now.translations() != entry.translations():
				problems.append(f"{ES_PATH}: the existing entry {entry.label()} changed or went away: a mechanical "
						"migration only adds entries")
	for ref, status in sorted(files.items()):
		if ref == SCOPE_PATH:
			kept = set((git_text(root, base, ref) or "").splitlines())
			if not kept <= set(read_new(ref).splitlines()):
				problems.append(f"{ref}: a mechanical migration only adds files to the scope, it does not remove lines")
			continue
		if ref in ALWAYS_ALLOWED or any(fnmatch.fnmatch(ref, pattern) for pattern in allow):
			continue
		suffix = Path(ref).suffix
		if not ref.startswith(SOURCE_ROOTS) or suffix not in (".gd", ".tscn", ".tres"):
			problems.append(f"{ref}: a mechanical commit may not touch this file (it is not a migrated source; "
					"use --allow if it is covered by something else)")
			continue
		if status != "M":
			problems.append(f"{ref}: the file was {'added' if status == 'A' else 'deleted'}; only changes to existing files are proved")
			continue
		old_text = git_text(root, base, ref)
		if old_text is None:
			problems.append(f"{ref}: not in {base}")
			continue
		new_text = read_new(ref)
		if suffix == ".gd":
			found, counts = verify_gd(ref, old_text, new_text, es)
		else:
			found, counts = verify_scene(root, ref, old_text, new_text, es)
		problems.extend(found)
		if not found:
			detail = ", ".join(f"{n} {k}" for k, n in sorted(counts.items())) or "comments only"
			report.append(f"{ref}: only allowed changes ({detail})")
	return problems, report


def cmd_verify(args: argparse.Namespace) -> int:
	problems, report = verify_change(args.root, args.base, args.head, args.allow or [])
	for line in report:
		print(line)
	if problems:
		for problem in problems:
			print(problem, file=sys.stderr)
		print(f"verify FAILED: {len(problems)} problem(s) against {args.base}", file=sys.stderr)
		return 1
	print(f"verify OK against {args.base}: {len(report)} file(s) changed only by allowed transformations")
	return 0


def main(argv: list[str] | None = None) -> int:
	parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
	parser.add_argument("--root", type=Path, default=REPO_ROOT, help="repository root (for tests)")
	sub = parser.add_subparsers(dest="command", required=True)
	p_extract = sub.add_parser("extract", help="write the segments of the candidate texts")
	p_extract.add_argument("--files", nargs="+", required=True, help="files or globs relative to the root")
	p_extract.add_argument("--out", required=True, help="the segment file (JSON)")
	p_apply = sub.add_parser("apply", help="apply translated segments and add the pairs to es.po")
	p_apply.add_argument("segments", nargs="+", help="segment files")
	p_apply.add_argument("--dry-run", action="store_true", help="only report")
	p_verify = sub.add_parser("verify", help="prove that a change only migrates text")
	p_verify.add_argument("--base", default="main", help="the revision to compare against")
	p_verify.add_argument("--head", default=None, help="the revision to prove (default: the working tree)")
	p_verify.add_argument("--allow", action="append", help="a glob of other files the commit may touch")
	for stream in (sys.stdout, sys.stderr):
		if hasattr(stream, "reconfigure"):
			stream.reconfigure(encoding="utf-8")
	args = parser.parse_args(argv)
	try:
		if args.command == "extract":
			return cmd_extract(args)
		if args.command == "apply":
			return cmd_apply(args)
		return cmd_verify(args)
	except (MigrateError, X.ExtractError, P.PoError, subprocess.CalledProcessError) as exc:
		print(f"error: {exc}", file=sys.stderr)
		return 2


if __name__ == "__main__":
	sys.exit(main())
