#!/usr/bin/env python3
"""Rewrites the Spanish text of test assertions to English (docs/localization.md section 10.5).

Usage:
	python -I tools/i18n/l10n_rewrite_tests.py FILE...            rewrites the files in place
	python -I tools/i18n/l10n_rewrite_tests.py --dry-run FILE...  only reports

For each string literal in the arguments of an `assert_*` call in the given test files (the assertion message
is skipped):
- equal to a msgstr of locale/es.po: replaced by its msgid;
- matching a msgstr template with placeholders (%d, %s and {name} as captures) and exactly one such template
  matches: replaced by the English template with the same values ("Huecos libres: 2 de 3" becomes
  "Free slots: 2 of 3");
- ambiguous (the same Spanish for several English texts) or looking Spanish and not found: listed for hand
  editing.

Spanish used as data (names such as Alvaro or Nandu, chat text) is never touched, because it is not a msgstr.
Run it only on the tests of screens that were migrated: it cannot know which screen a literal belongs to.
The suite then runs to confirm.

Python 3.14, standard library only.
"""

from __future__ import annotations

import argparse
import re
import sys
from dataclasses import dataclass
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import i18nlib as L  # noqa: E402
import l10n_extract as X  # noqa: E402
import l10n_migrate as M  # noqa: E402
import l10n_po as Lpo  # noqa: E402
import l10n_pofile as P  # noqa: E402
import l10n_text as T  # noqa: E402

REPO_ROOT = X.REPO_ROOT
ES_PATH = "locale/es.po"
_MARKER = re.compile(r"\{[A-Za-z_][A-Za-z0-9_]*\}|%[-+ #0]*\d*(?:\.\d+)?[sdfxXcoeEgG]|%%")
_SPANISH_HINT = re.compile(r"[áéíóúñÁÉÍÓÚÑ¿¡]")
_LETTER = re.compile(r"[^\W\d_]")
# Entries of the catalog that format numbers, durations and dates: their msgstr is a separator or a pattern,
# never a text a test compares by accident.
FORMAT_CONTEXTS: frozenset[str] = frozenset({"thousands_separator", "decimal_separator", "number", "duration", "date"})


@dataclass
class Template:
	"""An es.po entry whose msgstr has placeholders, compiled to a regular expression."""
	msgid: str
	msgstr: str
	regex: re.Pattern
	names: list[str]  # the placeholder of each group, in the order of the msgstr


def compile_template(msgid: str, msgstr: str) -> Template | None:
	if not _MARKER.search(msgstr):
		return None
	names: list[str] = []
	pattern = ""
	last = 0
	for match in _MARKER.finditer(msgstr):
		pattern += re.escape(msgstr[last:match.start()])
		marker = match.group()
		if marker == "%%":
			pattern += "%"
		else:
			names.append(marker)
			pattern += "(.+?)" if marker[0] == "{" or marker[-1] == "s" else r"(-?\d+(?:\.\d+)?)"
		last = match.end()
	pattern += re.escape(msgstr[last:])
	return Template(msgid, msgstr, re.compile("^" + pattern + "$", re.S), names)


def fill(template: Template, values: list[str]) -> str | None:
	"""The English template with the captured values, or None if the placeholders cannot be mapped."""
	named = {n: v for n, v in zip(template.names, values) if n.startswith("{")}
	positional = [v for n, v in zip(template.names, values) if not n.startswith("{")]
	result = ""
	last = 0
	index = 0
	for match in _MARKER.finditer(template.msgid):
		result += template.msgid[last:match.start()]
		marker = match.group()
		if marker == "%%":
			result += "%"
		elif marker.startswith("{"):
			if marker not in named:
				return None
			result += named[marker]
		else:
			if index >= len(positional):
				return None
			result += positional[index]
			index += 1
		last = match.end()
	return result + template.msgid[last:]


class Rewriter:
	def __init__(self, catalog: P.PoFile, scope: list[str] | None = None):
		"""[scope]: when given, only the entries that a source file of the list references are used (so the
		texts of code that is not migrated, like scripts/shared, are never rewritten)."""
		self.exact: dict[str, list[P.Entry]] = {}
		self.templates: list[Template] = []
		for entry in catalog.live():
			if entry.plural is not None or not entry.msgstr:
				continue
			if (entry.ctx or "") in FORMAT_CONTEXTS or not _LETTER.search(entry.msgstr):
				continue
			if scope is not None and not any(ref.split(":")[0] in scope for ref in entry.refs):
				continue
			self.exact.setdefault(entry.msgstr, []).append(entry)
			template = compile_template(entry.msgid, entry.msgstr)
			if template is not None and _LETTER.search(_MARKER.sub("", entry.msgstr)):
				self.templates.append(template)

	def english(self, value: str) -> tuple[str | None, str]:
		"""(English text, "") if [value] has one; (None, reason) if it must be edited by hand; (None, "") if untouched."""
		if not _LETTER.search(value):
			return None, ""
		entries = self.exact.get(value)
		if entries:
			msgids = sorted({e.msgid for e in entries})
			if len(msgids) == 1:
				return msgids[0], ""
			return None, f"the Spanish {value!r} stands for {len(msgids)} English texts ({', '.join(map(repr, msgids))})"
		hits: list[tuple[Template, str]] = []
		for template in self.templates:
			match = template.regex.match(value)
			if match:
				if any(_SPANISH_HINT.search(g) or (" " in g and Lpo.looks_spanish(g)) for g in match.groups()):
					# The captured part is Spanish text, so the template fits only half of the literal.
					return None, f"{value!r} fits {template.msgstr!r} only in part (the captured text is Spanish)"
				filled = fill(template, list(match.groups()))
				if filled is not None:
					hits.append((template, filled))
		texts = sorted({text for _, text in hits})
		if len(texts) == 1:
			return texts[0], ""
		if len(texts) > 1:
			return None, f"{value!r} matches several templates"
		if " " in value and (_SPANISH_HINT.search(value) or Lpo.looks_spanish(value)):
			return None, f"{value!r} looks Spanish and is not in {ES_PATH}"
		return None, ""


def message_index(name: str) -> int | None:
	return L.ASSERT_MESSAGE_INDEX.get(name)


def name_literals(src: X.GdSource, args: list[list[int]]) -> set[int]:
	"""Token indexes of the literals of the arguments of an assertion that are names, not text: the name
	arguments of `get_node`, `find_child`, `has_node`, `get_meta`... (T.NAME_CALLS), and every literal of an
	assertion that reads `.name` or another id property (T.ID_PROPERTIES)."""
	toks = src.toks
	skipped: set[int] = set()
	has_id_property = False
	for j in (j for arg in args for j in arg):
		tok = toks[j]
		if tok.kind != "id":
			continue
		if tok.text in T.ID_PROPERTIES and j > 0 and toks[j - 1].text == ".":
			has_id_property = True
		if tok.text in T.NAME_CALLS and j + 1 < len(toks) and toks[j + 1].text == "(":
			positions = T.NAME_CALLS[tok.text]
			call_args, _ = src.split_args(j + 1)
			for position in positions:
				if position < len(call_args):
					skipped.update(call_args[position])
	if has_id_property:
		skipped.update(j for arg in args for j in arg if toks[j].kind == "str")
	return skipped


def rewrite_text(ref: str, text: str, rewriter: Rewriter) -> tuple[str, int, list[str]]:
	"""(new text, number of literals replaced, hand-edit notes) for one test file."""
	src = X.GdSource(ref, text)
	toks = src.toks
	edits: list[tuple[int, int, str]] = []
	notes: list[str] = []
	locale = "en"  # the language of the test at this point: after with_locale("es") the Spanish asserts are right
	for i, tok in enumerate(toks):
		if tok.kind == "id" and tok.text == "func" and i + 1 < len(toks) and toks[i + 1].kind == "id":
			locale = "en"
		elif tok.kind == "id" and tok.text == "with_locale" and i + 2 < len(toks) and toks[i + 1].text == "(" \
				and toks[i + 2].kind == "str" and not (i > 0 and toks[i - 1].text == "func"):
			locale = src.string_at(i + 2)
		if locale != "en":
			continue
		if tok.kind != "id" or not (tok.text.startswith("assert_") or tok.text == "fail") \
				or i + 1 >= len(toks) or toks[i + 1].text != "(":
			continue
		if i > 0 and toks[i - 1].text in ("func", "."):
			continue
		args, close = src.split_args(i + 1)
		skip = message_index(tok.text)
		skipped = name_literals(src, args)
		for position, arg in enumerate(args):
			if position == skip:
				continue
			for j in arg:
				if toks[j].kind != "str" or j in skipped or (j > 0 and toks[j - 1].text in ("&", "^")):
					continue
				value = src.string_at(j)
				english, why = rewriter.english(value)
				if english is not None and english != value:
					edits.append((toks[j].start, toks[j].end, M.gd_quote(english)))
				elif why:
					notes.append(f"{ref}:{src.line(toks[j])}: {why}")
	seen: set[int] = set()
	unique = []
	for edit in sorted(edits):
		if edit[0] not in seen:
			seen.add(edit[0])
			unique.append(edit)
	out = text
	for start, end, new in reversed(unique):
		out = out[:start] + new + out[end:]
	return out, len(unique), notes


def main(argv: list[str] | None = None) -> int:
	parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
	parser.add_argument("files", nargs="+", help="test files (paths or globs relative to the root)")
	parser.add_argument("--dry-run", action="store_true", help="only report")
	parser.add_argument("--scope", action="append", metavar="SOURCE", help="use only the catalog entries that these source "
			"files reference (the migrated screens), so the texts of other code are never rewritten")
	parser.add_argument("--root", type=Path, default=REPO_ROOT, help="repository root (for tests)")
	for stream in (sys.stdout, sys.stderr):
		if hasattr(stream, "reconfigure"):
			stream.reconfigure(encoding="utf-8")
	args = parser.parse_args(argv)
	root: Path = args.root
	refs = M._expand(root, args.files)
	if not refs:
		print("error: no file matches", file=sys.stderr)
		return 2
	rewriter = Rewriter(P.parse_file(root / ES_PATH), args.scope)
	total = 0
	hand: list[str] = []
	for ref in refs:
		path = root / ref
		text = path.read_text(encoding="utf-8")
		new, count, notes = rewrite_text(ref, text, rewriter)
		total += count
		hand.extend(notes)
		if count:
			print(f"{ref}: {count} literal(s) rewritten")
			if not args.dry_run:
				with open(path, "w", encoding="utf-8", newline="\n") as handle:
					handle.write(new)
	for note in hand:
		print("by hand: " + note)
	print(f"{total} literal(s) {'would be ' if args.dry_run else ''}rewritten in {len(refs)} file(s), {len(hand)} left for hand editing")
	return 0


if __name__ == "__main__":
	sys.exit(main())
