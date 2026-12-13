#!/usr/bin/env python3
"""Finds visible text that is not marked for translation (docs/localization.md section 10.3).

Usage:
	python -I tools/i18n/l10n_scan.py --check              fails on unmarked text in the files of l10n_scope.txt
	python -I tools/i18n/l10n_scan.py --check FILE...      the same for the given files, in scope or not
	python -I tools/i18n/l10n_scan.py --report FILE|GLOB   lists the candidates of files outside the scope

The scope is tools/i18n/l10n_scope.txt: the files and globs already migrated. Every increment adds its own,
and at the end (UI-39) it covers scripts/client/**, scenes/** and data/**.

It fails on:
- a literal that looks like visible text (two letters and a space, a capital followed by lowercase letters or
  non-ASCII letters) that is not inside an L10n call, not in a "# l10n" constant and not on a line with
  "# l10n-ignore: <reason>". Log calls, StringName and NodePath literals, paths and identifiers, dictionary
  keys, match patterns, comparison operands and the names that calls take are not text;
- a text sink (".text =", ".tooltip_text =", ".placeholder_text =", ".title =", add_item, set_item_text,
  set_tab_title, draw_string, UIFonts.draw_text and the text helpers of FrontScreen) fed by a literal, by a
  constant of the same file that is not marked, or by a marked constant read without L10n.t;
- a constant table that holds only short capitals (a compass) and is neither marked nor ignored;
- a bare draw_string in a migrated file;
- a .tscn text in scope that is missing from locale/eldmark.pot.

Python 3.14, standard library only.
"""

from __future__ import annotations

import argparse
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import l10n_extract as X  # noqa: E402
import l10n_pofile as P  # noqa: E402
import l10n_text as T  # noqa: E402

REPO_ROOT = X.REPO_ROOT


def scan_gd(ref: str, text: str, migrated: bool = True) -> list[str]:
	"""The problems of one GDScript file, as "ref:line: message" lines."""
	try:
		_, findings = T.analyze_findings(ref, text, migrated)
	except (X.ExtractError, ValueError) as exc:
		return [f"{ref}: cannot read the file: {exc}"]
	return [f.format(ref) for f in findings]


def scan_tscn(ref: str, text: str, template: P.PoFile | None) -> list[str]:
	"""A .tscn in scope: every text must be in the template, and no text may sit in a node the extractor skips."""
	problems: list[str] = []
	found = X.Template()
	try:
		X.extract_tscn(ref, text, found)
	except X.ExtractError as exc:
		return [str(exc)]
	if template is not None:
		known = template.by_key()
		for (ctx, msgid) in found.entries:
			if (ctx, msgid) not in known:
				where = f" (context {ctx!r})" if ctx else ""
				problems.append(f"{ref}: the text {msgid!r}{where} is missing from {X.TEMPLATE_PATH}: run l10n_extract.py")
	for section in X.parse_sections(text, ref):
		if section.kind != "node" or section.attrs.get("type") in X.SCENE_TEXT_PROPERTIES:
			continue
		if section.props.get("metadata/l10n_raw", "").strip() == "true":
			continue
		for prop in ("text", "tooltip_text", "placeholder_text"):
			if prop in section.props:
				value = X.scene_string(section.props[prop], f"{ref}:{section.line}: ")
				if value and T.has_letter(value):
					problems.append(f"{ref}:{section.line}: the {section.attrs.get('type', '?')} node has the text {value!r} "
							"in a property the extractor does not read: use a Label, Button, CheckBox, CheckButton, "
							"LinkButton, LineEdit or RichTextLabel, or mark the node raw")
	return problems


def scan_tres(ref: str, text: str, root: Path, template: P.PoFile | None) -> list[str]:
	problems: list[str] = []
	found = X.Template()
	try:
		X.extract_tres(ref, text, found, root, {})
	except X.ExtractError as exc:
		return [str(exc)]
	if template is not None:
		known = template.by_key()
		for (ctx, msgid) in found.entries:
			if (ctx, msgid) not in known:
				problems.append(f"{ref}: the text {msgid!r} (context {ctx!r}) is missing from {X.TEMPLATE_PATH}: "
						"run l10n_extract.py")
	return problems


def scan_files(root: Path, refs: list[str], migrated: bool = True) -> list[str]:
	template_path = root / X.TEMPLATE_PATH
	template = P.parse_file(template_path) if template_path.is_file() else None
	problems: list[str] = []
	for ref in refs:
		path = root / ref
		if not path.is_file():
			problems.append(f"{ref}: the file does not exist")
			continue
		text = path.read_text(encoding="utf-8")
		suffix = path.suffix
		if suffix == ".gd":
			problems.extend(scan_gd(ref, text, migrated))
		elif suffix == ".tscn":
			problems.extend(scan_tscn(ref, text, template))
		elif suffix == ".tres":
			problems.extend(scan_tres(ref, text, root, template))
	return problems


def expand(root: Path, patterns: list[str]) -> list[str]:
	"""The files named by [patterns]: paths or globs relative to [root]."""
	found: set[str] = set()
	for pattern in patterns:
		path = Path(pattern)
		if path.is_absolute():
			try:
				pattern = path.resolve().relative_to(root.resolve()).as_posix()
			except ValueError:
				continue
		for match in root.glob(pattern):
			if match.is_file():
				found.add(match.relative_to(root).as_posix())
	return sorted(found)


def main(argv: list[str] | None = None) -> int:
	parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
	mode = parser.add_mutually_exclusive_group(required=True)
	mode.add_argument("--check", action="store_true", help="fail on unmarked text")
	mode.add_argument("--report", action="store_true", help="list the candidates of files outside the scope")
	parser.add_argument("files", nargs="*", help="files or globs (relative to the root); default: the scope")
	parser.add_argument("--root", type=Path, default=REPO_ROOT, help="repository root (for tests)")
	for stream in (sys.stdout, sys.stderr):
		if hasattr(stream, "reconfigure"):
			stream.reconfigure(encoding="utf-8")
	args = parser.parse_args(argv)
	root: Path = args.root
	if args.report:
		if not args.files:
			parser.error("--report needs the files or globs to list")
		refs = expand(root, args.files)
		problems = scan_files(root, refs, migrated=False)
		for problem in problems:
			print(problem)
		print(f"{len(problems)} candidate(s) in {len(refs)} file(s)")
		return 0
	if args.files:
		refs = expand(root, args.files)
		if not refs:
			print("error: no file matches", file=sys.stderr)
			return 2
	else:
		refs = X.scope_files(root, X.read_scope(root))
	problems = scan_files(root, refs)
	if problems:
		for problem in problems:
			print(problem, file=sys.stderr)
		print(f"{len(problems)} problem(s) in {len(refs)} file(s)", file=sys.stderr)
		return 1
	print(f"{len(refs)} file(s) of the scope have no unmarked text")
	return 0


if __name__ == "__main__":
	sys.exit(main())
