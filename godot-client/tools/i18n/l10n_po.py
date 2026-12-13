#!/usr/bin/env python3
"""Keeps the translation catalogs in step with the template (docs/localization.md section 10.2).

Usage:
	python -I tools/i18n/l10n_po.py --update   merges locale/eldmark.pot into every locale/*.po (like msgmerge)
	python -I tools/i18n/l10n_po.py --check    fails when a catalog is not complete and correct

--update adds the new entries with an empty msgstr, moves the entries that left the template to the end as
obsolete (#~), takes the references and the translator comments (#.) from the template and keeps the
translator's own comments, the header and every translation. The entries come out in the order of the template.

--check fails on: an empty or fuzzy translation, an obsolete entry left behind, an entry that is not in the
template, an entry of the template that is missing, a placeholder or BBCode tag that differs from the msgid's,
the wrong number of plural forms, a msgid that looks Spanish and, if msgfmt is installed, msgfmt --check.

Python 3.14, standard library only.
"""

from __future__ import annotations

import argparse
import re
import shutil
import subprocess
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import l10n_pofile as P  # noqa: E402

REPO_ROOT = Path(__file__).resolve().parents[2]
TEMPLATE_PATH = "locale/eldmark.pot"
LOCALE_DIR = "locale"

# {name}, %s, %d, %.2f, %%, and BBCode tags ([b], [/b], [color=#fff], [url=...]).
_PLACEHOLDER_RE = re.compile(r"\{[A-Za-z_][A-Za-z0-9_]*\}|%%|%[-+ #0]*\d*(?:\.\d+)?[sdfxXcoeEgG]")
_BBCODE_RE = re.compile(r"\[/?(?:b|i|u|s|code|center|right|fill|color|font_size|font|url|img|lb|rb|outline_size"
		r"|outline_color|bgcolor|fgcolor|hint|indent|ul|ol|table|cell|p|wave|shake|rainbow|pulse|tornado|fade)"
		r"(?:[= ][^\]]*)?\]")

# Words that English does not use and Spanish does all the time. A msgid with one of them (as a whole word) or
# with an accented vowel, an eñe or an inverted mark looks Spanish: the msgid is meant to be English. Words
# that English also uses ("no", "con" as in a stat, "sin") are left out on purpose.
_SPANISH_WORDS = frozenset({
	"el", "la", "los", "las", "del", "de", "para", "por", "una", "unos", "unas", "que", "debe", "puede",
	"tiene", "hay", "esta", "este", "estos", "nombre", "reino", "jugador", "jugadores", "elige", "salir",
	"entrar", "servidor", "completo", "recomendado", "direccion", "letras", "mayuscula", "ajustes",
})
_SPANISH_CHARS = re.compile(r"[áéíóúñÁÉÍÓÚÑ¿¡]")
# Invented names and words that look Spanish but are the English text (docs/localization.md section 8.2).
ALLOW_SPANISH_LOOKING: frozenset[str] = frozenset({
	"Vado Gris", "Eldrun", "Vardheim", "Solmarch", "Askarra", "Isenholm", "Aldcor", "Eld",
	# English text that talks about the Spanish letters of the name rules.
	"The name can only contain letters (with accents and ñ)",
})


def looks_spanish(msgid: str) -> bool:
	if msgid in ALLOW_SPANISH_LOOKING:
		return False
	if _SPANISH_CHARS.search(msgid):
		return True
	words = re.findall(r"[A-Za-z]+", _PLACEHOLDER_RE.sub(" ", _BBCODE_RE.sub(" ", msgid)))
	return any(w.lower() in _SPANISH_WORDS for w in words)


def placeholders(text: str) -> list[str]:
	return sorted(_PLACEHOLDER_RE.findall(text))


def bbcode_tags(text: str) -> list[str]:
	return sorted(_BBCODE_RE.findall(text))


# ---------------------------------------------------------------------------------------------
# --update
# ---------------------------------------------------------------------------------------------

def merge(template: P.PoFile, catalog: P.PoFile) -> P.PoFile:
	"""The catalog brought up to date with the template, in the order of the template."""
	existing = {e.key: e for e in catalog.live()}
	merged = P.PoFile(leading=list(catalog.leading), header=dict(catalog.header),
			header_order=list(catalog.header_order))
	kept: set[tuple[str, str]] = set()
	for entry in template.live():
		old = existing.get(entry.key)
		new = P.Entry(msgid=entry.msgid, ctx=entry.ctx, plural=entry.plural, refs=list(entry.refs),
				extracted=list(entry.extracted))
		if entry.plural is not None:
			count = catalog.plural_count()
			new.plural_strs = ["" for _ in range(count)]
		if old is not None:
			kept.add(entry.key)
			new.translator = list(old.translator)
			new.flags = list(old.flags)
			if entry.plural is not None and old.plural is not None:
				for index in range(min(len(new.plural_strs), len(old.plural_strs))):
					new.plural_strs[index] = old.plural_strs[index]
			elif entry.plural is None and old.plural is None:
				new.msgstr = old.msgstr
		merged.entries.append(new)
	for old in catalog.entries:
		if old.obsolete or old.key not in kept and old.key not in {e.key for e in template.live()}:
			old.obsolete = True
			old.refs = []
			old.extracted = []
			old.flags = []
			merged.entries.append(old)
	return merged


def catalogs(root: Path) -> list[Path]:
	return sorted((root / LOCALE_DIR).glob("*.po"))


# ---------------------------------------------------------------------------------------------
# --check
# ---------------------------------------------------------------------------------------------

def check_catalog(template: P.PoFile, catalog: P.PoFile, name: str) -> list[str]:
	problems: list[str] = []
	template_keys = {e.key: e for e in template.live()}
	nplurals = catalog.plural_count()
	seen: set[tuple[str, str]] = set()
	for entry in catalog.live():
		if entry.key in seen:
			problems.append(f"{name}: duplicated entry {entry.label()}")
		seen.add(entry.key)
		source = template_keys.get(entry.key)
		if source is None:
			problems.append(f"{name}: {entry.label()} is not in the template (run --update)")
			continue
		if entry.fuzzy:
			problems.append(f"{name}: {entry.label()} is fuzzy")
		if (entry.plural is None) != (source.plural is None):
			problems.append(f"{name}: {entry.label()} does not have the plural forms of the template")
			continue
		strings = entry.translations()
		if entry.plural is not None and len(strings) != nplurals:
			problems.append(f"{name}: {entry.label()} has {len(strings)} plural forms, the header says {nplurals}")
		for index, text in enumerate(strings):
			if text == "":
				problems.append(f"{name}: {entry.label()} is empty")
				continue
			sources = [source.msgid] if entry.plural is None else [source.msgid, source.plural or source.msgid]
			reference = sources[min(index, len(sources) - 1)]
			if placeholders(text) != placeholders(reference):
				problems.append(
					f"{name}: {entry.label()} uses the placeholders {placeholders(text)} but the msgid has {placeholders(reference)}")
			if bbcode_tags(text) != bbcode_tags(reference):
				problems.append(
					f"{name}: {entry.label()} uses the BBCode tags {bbcode_tags(text)} but the msgid has {bbcode_tags(reference)}")
	for key, source in template_keys.items():
		if key not in seen:
			problems.append(f"{name}: {source.label()} is missing (run --update and translate it)")
	for entry in catalog.obsolete_entries():
		problems.append(f"{name}: obsolete entry {entry.label()} left behind: delete it")
	return problems


def check_template(template: P.PoFile, name: str) -> list[str]:
	problems: list[str] = []
	for entry in template.live():
		if looks_spanish(entry.msgid):
			problems.append(f"{name}: the msgid {entry.label()} looks Spanish: msgids are English "
					"(an invented name goes in ALLOW_SPANISH_LOOKING of l10n_po.py)")
		if entry.plural is not None and looks_spanish(entry.plural):
			problems.append(f"{name}: the plural {entry.plural!r} looks Spanish")
	return problems


def run_msgfmt(path: Path) -> list[str]:
	tool = shutil.which("msgfmt")
	if tool is None:
		return []
	result = subprocess.run([tool, "--check", "--output-file=" + ("NUL" if sys.platform == "win32" else "/dev/null"),
			str(path)], capture_output=True, text=True, check=False)
	if result.returncode != 0:
		return [f"{path.name}: msgfmt --check: {line}" for line in result.stderr.strip().split("\n") if line]
	return []


def main(argv: list[str] | None = None) -> int:
	parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
	mode = parser.add_mutually_exclusive_group(required=True)
	mode.add_argument("--update", action="store_true", help="merge the template into every catalog")
	mode.add_argument("--check", action="store_true", help="fail if a catalog is not complete and correct")
	parser.add_argument("--root", type=Path, default=REPO_ROOT, help="repository root (for tests)")
	for stream in (sys.stdout, sys.stderr):
		stream.reconfigure(encoding="utf-8")
	args = parser.parse_args(argv)
	root: Path = args.root
	template_file = root / TEMPLATE_PATH
	if not template_file.is_file():
		print(f"error: {TEMPLATE_PATH} does not exist: run python -I tools/i18n/l10n_extract.py first", file=sys.stderr)
		return 2
	try:
		template = P.parse_file(template_file)
		paths = catalogs(root)
		if args.update:
			for path in paths:
				merged = merge(template, P.parse_file(path))
				text = P.format_file(merged)
				current = path.read_text(encoding="utf-8")
				if text != current:
					with open(path, "w", encoding="utf-8", newline="\n") as handle:
						handle.write(text)
					print(f"updated {path.relative_to(root).as_posix()}")
				else:
					print(f"{path.relative_to(root).as_posix()} was already up to date")
			return 0
		problems = check_template(template, TEMPLATE_PATH)
		for path in paths:
			problems.extend(check_catalog(template, P.parse_file(path), path.name))
			problems.extend(run_msgfmt(path))
	except P.PoError as exc:
		print(f"error: {exc}", file=sys.stderr)
		return 2
	if problems:
		for problem in problems:
			print(problem, file=sys.stderr)
		print(f"{len(problems)} problem(s)", file=sys.stderr)
		return 1
	print(f"{len(paths)} catalog(s) complete and correct ({len(template.live())} entries each)")
	return 0


if __name__ == "__main__":
	sys.exit(main())
