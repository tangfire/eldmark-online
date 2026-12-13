#!/usr/bin/env python3
"""Builds the translation template locale/eldmark.pot from the code (docs/localization.md section 10.1).

Usage:
	python -I tools/i18n/l10n_extract.py           writes locale/eldmark.pot
	python -I tools/i18n/l10n_extract.py --check   exits with 1 if the versioned template is out of date

What it reads:
	* the calls of the L10n class in scripts/client/**/*.gd with literal arguments, by position
	  (L10n.t, tn, tf, tfn, mark, bind and format_unit), with the context and the plural form;
	* the constants marked with a trailing comment `# l10n ctx=<context> fields=<a,b>`;
	* the `# TRANSLATORS:` comments above a string, which become `#.` comments;
	* the text properties of the .tscn scenes and the text fields of the .tres resources listed in
	  tools/i18n/l10n_scope.txt.

The same input always gives the same bytes: entries are sorted by the file of their first reference,
then by context and msgid, and references carry no line numbers. Python 3.14, standard library only.
"""

from __future__ import annotations

import argparse
import bisect
import re
import sys
from dataclasses import dataclass, field
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import i18nlib as L  # noqa: E402
import l10n_pofile as P  # noqa: E402

REPO_ROOT = L.REPO_ROOT
TEMPLATE_PATH = "locale/eldmark.pot"
SCOPE_PATH = "tools/i18n/l10n_scope.txt"
CODE_GLOB = "scripts/client/**/*.gd"
L10N_FILE = "scripts/client/l10n/l10n.gd"

# Call -> (position of msgid, of the plural, of the context, fixed context). Positions count the
# arguments of the call as written; L10n.bind(node, msgid, ctx, property) has the msgid second.
SIGNATURES: dict[str, tuple[int, int | None, int | None, str]] = {
	"t": (0, None, 1, ""),
	"mark": (0, None, 1, ""),
	"tn": (0, 1, 3, ""),
	"tf": (0, None, 2, ""),
	"tfn": (0, 1, 4, ""),
	"bind": (1, None, 2, ""),
	"format_unit": (0, None, None, "number"),
}
# Inside l10n.gd itself the calls are not qualified, and the lookup helper is a call too.
INTERNAL_SIGNATURES: dict[str, tuple[int, int | None, int | None, str]] = {
	**{name: sig for name, sig in SIGNATURES.items() if name in ("t", "tn", "tf", "tfn", "mark")},
	"_lookup": (0, None, 1, ""),
}

# Text properties of the controls of a scene (the same ones L10n.bind_scene binds).
SCENE_TEXT_PROPERTIES: dict[str, tuple[str, ...]] = {
	"Label": ("text", "tooltip_text"),
	"Button": ("text", "tooltip_text"),
	"CheckBox": ("text", "tooltip_text"),
	"CheckButton": ("text", "tooltip_text"),
	"LinkButton": ("text", "tooltip_text"),
	"LineEdit": ("placeholder_text", "tooltip_text"),
	"RichTextLabel": ("text", "tooltip_text"),
}

# Text fields of the resource scripts (docs/localization.md section 8.1): class_name -> {field: context}.
# The appearance catalog needs a context per palette and arrives with the character screens (L2b).
RESOURCE_FIELDS: dict[str, dict[str, str]] = {
	"ItemDefinition": {"display_name": "item", "description": "item_desc"},
	"RaceDefinition": {"display_name": "race", "description": "race_desc"},
	"NpcDefinition": {"display_name": "npc", "title": "npc_title"},
	"FortressDefinition": {"display_name": "fort"},
	"MapLandmark": {"label": "place"},
	"ZoneDefinition": {"name_msgid": "place"},
	"DungeonDefinition": {"name_msgid": "place"},
	"TravelPoint": {"name_msgid": "place"},
	"ZonePass": {"prompt_msgid": "place_prompt"},
	"LayoutPlace": {"name_msgid": "place"},
	"DialogueNode": {"text": "dialogue"},
	"DialogueOption": {"text": "dialogue_option"},
}

MARKER_RE = re.compile(r"^\s*l10n(?:\s+(.*))?$")


class ExtractError(Exception):
	"""Something the extractor cannot read; the message says where."""


# ---------------------------------------------------------------------------------------------
# Decoding string literals
# ---------------------------------------------------------------------------------------------

_SIMPLE_ESCAPES = {
	"n": "\n", "t": "\t", "r": "\r", "a": "\a", "b": "\b", "f": "\f", "v": "\v",
	"\\": "\\", '"': '"', "'": "'",
}


def decode_escapes(content: str, where: str = "") -> str:
	"""Decodes the escapes of a GDScript (or scene) string exactly as the engine does."""
	out: list[str] = []
	i, n = 0, len(content)
	while i < n:
		ch = content[i]
		if ch != "\\":
			out.append(ch)
			i += 1
			continue
		if i + 1 >= n:
			raise ExtractError(f"{where}dangling backslash")
		nxt = content[i + 1]
		if nxt in _SIMPLE_ESCAPES:
			out.append(_SIMPLE_ESCAPES[nxt])
			i += 2
		elif nxt in "uU":
			digits = 4 if nxt == "u" else 6
			hex_text = content[i + 2:i + 2 + digits]
			if len(hex_text) != digits or not re.fullmatch(r"[0-9a-fA-F]+", hex_text):
				raise ExtractError(f"{where}bad \\{nxt} escape")
			out.append(chr(int(hex_text, 16)) if int(hex_text, 16) <= 0x10FFFF else "�")
			i += 2 + digits
		else:
			raise ExtractError(f"{where}unknown escape \\{nxt}")
	text = "".join(out)
	# A high and a low surrogate written as two \u escapes are one character.
	if any(0xD800 <= ord(c) <= 0xDFFF for c in text):
		try:
			text = text.encode("utf-16", "surrogatepass").decode("utf-16")
		except UnicodeError as exc:
			raise ExtractError(f"{where}unpaired surrogate in a string") from exc
	return text


def decode_literal(tok: L.Tok, raw: bool, where: str = "") -> str:
	"""Value of a string token of the GDScript lexer."""
	content = tok.text[len(tok.quote) * (3 if tok.triple else 1):-len(tok.quote) * (3 if tok.triple else 1)]
	return content if raw else decode_escapes(content, where)


# ---------------------------------------------------------------------------------------------
# What a source gives
# ---------------------------------------------------------------------------------------------

@dataclass
class Occurrence:
	msgid: str
	ctx: str
	ref: str
	plural: str | None = None
	comments: list[str] = field(default_factory=list)


@dataclass
class Template:
	entries: dict[tuple[str, str], P.Entry] = field(default_factory=dict)
	errors: list[str] = field(default_factory=list)

	def add(self, occ: Occurrence) -> None:
		key = (occ.ctx, occ.msgid)
		entry = self.entries.get(key)
		if entry is None:
			entry = P.Entry(msgid=occ.msgid, ctx=occ.ctx or None, plural=occ.plural)
			if occ.plural is not None:
				entry.plural_strs = ["", ""]
			self.entries[key] = entry
		elif entry.plural != occ.plural:
			self.errors.append(
				f"{occ.ref}: {entry.label()} is used with different plural forms ({entry.plural!r} and {occ.plural!r})"
			)
		if occ.ref not in entry.refs:
			entry.refs.append(occ.ref)
		for comment in occ.comments:
			if comment not in entry.extracted:
				entry.extracted.append(comment)

	def sorted_entries(self) -> list[P.Entry]:
		for entry in self.entries.values():
			entry.refs.sort()
		return sorted(self.entries.values(), key=lambda e: (e.refs[0] if e.refs else "", e.ctx or "", e.msgid))


# ---------------------------------------------------------------------------------------------
# GDScript
# ---------------------------------------------------------------------------------------------

class GdSource:
	"""A GDScript file with its tokens, comments and constant strings."""

	def __init__(self, ref: str, text: str):
		self.ref = ref
		self.text = text
		self.toks, comments = L.lex_gd(text)
		self.starts = L._line_starts(text)
		self.fullline: dict[int, str] = {}
		self.trailing: dict[int, str] = {}
		for c in comments:
			if c.marker == "##":
				continue
			if c.fullline:
				self.fullline[c.line] = c.rest
			else:
				self.trailing[c.line] = c.rest
		self.consts = self._string_consts()

	def line(self, tok: L.Tok) -> int:
		return bisect.bisect_right(self.starts, tok.start)

	def where(self, tok: L.Tok) -> str:
		return f"{self.ref}:{self.line(tok)}: "

	def is_raw(self, index: int) -> bool:
		tok = self.toks[index]
		return index > 0 and self.toks[index - 1].kind == "id" and self.toks[index - 1].text == "r" \
			and self.toks[index - 1].end == tok.start

	def string_at(self, index: int) -> str:
		return decode_literal(self.toks[index], self.is_raw(index), self.where(self.toks[index]))

	def _string_consts(self) -> dict[str, str]:
		"""const NAME[: Type] = "text" / &"text" in this file, to resolve contexts written as constants."""
		result: dict[str, str] = {}
		toks = self.toks
		for i, tok in enumerate(toks):
			if tok.kind != "id" or tok.text != "const" or i + 1 >= len(toks) or toks[i + 1].kind != "id":
				continue
			name = toks[i + 1].text
			j = i + 2
			while j < len(toks) and not (toks[j].kind == "op" and toks[j].text == "=") \
					and self.line(toks[j]) == self.line(tok):
				j += 1
			if j >= len(toks) or toks[j].text != "=":
				continue
			j += 1
			if j < len(toks) and toks[j].kind == "op" and toks[j].text == "&":
				j += 1
			if j < len(toks) and toks[j].kind == "str" and self.line(toks[j]) == self.line(tok):
				follow = toks[j + 1] if j + 1 < len(toks) else None
				if follow is None or self.line(follow) != self.line(tok):
					result[name] = self.string_at(j)
		return result

	def translators_above(self, line: int) -> list[str]:
		"""The `# TRANSLATORS:` comment on the lines right above [line], one string per line."""
		block: list[str] = []
		cursor = line - 1
		while cursor in self.fullline:
			block.append(self.fullline[cursor])
			cursor -= 1
		block.reverse()
		texts = [b[1:] if b.startswith(" ") else b for b in block]
		for index, text in enumerate(texts):
			if text.startswith("TRANSLATORS:"):
				return [t.rstrip() for t in texts[index:]]
		return []

	def split_args(self, open_index: int) -> tuple[list[list[int]], int]:
		"""Token indexes of each argument of the call whose "(" is at [open_index], and the index of ")"."""
		args: list[list[int]] = [[]]
		depth = 0
		i = open_index
		toks = self.toks
		while i < len(toks):
			tok = toks[i]
			if tok.kind == "op" and tok.text in "([{":
				depth += 1
				if depth > 1:
					args[-1].append(i)
			elif tok.kind == "op" and tok.text in ")]}":
				depth -= 1
				if depth == 0:
					break
				args[-1].append(i)
			elif tok.kind == "op" and tok.text == "," and depth == 1:
				args.append([])
			elif depth >= 1:
				args[-1].append(i)
			i += 1
		else:
			raise ExtractError(f"{self.where(toks[open_index])}unbalanced parentheses")
		if args == [[]]:
			args = []
		return args, i

	def literal(self, arg: list[int]) -> str | None:
		"""The text of an argument that is a literal or a constant of this file; None for anything else."""
		toks = self.toks
		kinds = [toks[i] for i in arg]
		if len(kinds) == 1 and kinds[0].kind == "str":
			return self.string_at(arg[0])
		if len(kinds) == 2 and kinds[0].kind == "op" and kinds[0].text == "&" and kinds[1].kind == "str":
			return self.string_at(arg[1])
		if len(kinds) == 2 and kinds[0].kind == "id" and kinds[0].text == "r" and kinds[1].kind == "str":
			return self.string_at(arg[1])
		if len(kinds) == 1 and kinds[0].kind == "id" and kinds[0].text in self.consts:
			return self.consts[kinds[0].text]
		return None


def _call_signature(src: GdSource, i: int) -> tuple[str, tuple[int, int | None, int | None, str]] | None:
	"""The signature if token [i] starts an L10n call that marks text; the "(" is at i + 3 or i + 1."""
	toks = src.toks
	tok = toks[i]
	if tok.kind != "id":
		return None
	if tok.text == "L10n" and i + 3 < len(toks) and toks[i + 1].text == "." and toks[i + 2].kind == "id" \
			and toks[i + 3].text == "(":
		name = toks[i + 2].text
		if name in SIGNATURES:
			return name, SIGNATURES[name]
	return None


def extract_gd(ref: str, text: str, template: Template) -> None:
	src = GdSource(ref, text)
	toks = src.toks
	internal = ref == L10N_FILE
	for i, tok in enumerate(toks):
		found = _call_signature(src, i)
		open_index = i + 3
		if found is None and internal and tok.kind == "id" and tok.text in INTERNAL_SIGNATURES \
				and i + 1 < len(toks) and toks[i + 1].text == "(" and i > 0 \
				and toks[i - 1].text not in (".", "func"):
			found = (tok.text, INTERNAL_SIGNATURES[tok.text])
			open_index = i + 1
		if found is None:
			continue
		name, (msgid_pos, plural_pos, ctx_pos, fixed_ctx) = found
		args, _ = src.split_args(open_index)
		if msgid_pos >= len(args):
			continue
		msgid = src.literal(args[msgid_pos])
		if msgid is None:
			continue  # a value marked somewhere else (a table, a constant of another file)
		where = src.where(tok)
		plural = None
		if plural_pos is not None:
			plural = src.literal(args[plural_pos]) if plural_pos < len(args) else None
			if plural is None:
				raise ExtractError(f"{where}L10n.{name}: the plural form must be a literal")
		ctx = fixed_ctx
		if ctx_pos is not None and ctx_pos < len(args):
			value = src.literal(args[ctx_pos])
			if value is None:
				raise ExtractError(f"{where}L10n.{name}({msgid!r}...): the context must be a literal or a constant of this file")
			ctx = value
		msgid_tok = toks[args[msgid_pos][0]]
		template.add(Occurrence(msgid, ctx, ref, plural, src.translators_above(src.line(msgid_tok))))
	_extract_marked_consts(src, template)


def _marker_options(comment: str, where: str) -> dict[str, str]:
	match = MARKER_RE.match(comment)
	options: dict[str, str] = {}
	for part in (match.group(1) or "").split():
		if "=" not in part:
			raise ExtractError(f"{where}bad option in the # l10n comment: {part!r}")
		key, value = part.split("=", 1)
		if key not in ("ctx", "fields"):
			raise ExtractError(f"{where}unknown option in the # l10n comment: {key!r}")
		options[key] = value
	return options


@dataclass
class MarkedConst:
	"""A `const` with a `# l10n` marker: its line, name, options and the tokens of its initializer."""
	line: int
	name: str
	ctx: str
	fields: set[str] | None
	decl: int  # index of the `const` token
	start: int  # first token of the value
	end: int  # one past the last token of the value
	strings: list[int]  # indexes of the string tokens that hold text


def marked_consts(src: GdSource) -> list[MarkedConst]:
	"""Every constant of [src] marked with `# l10n` (docs/localization.md section 5.1)."""
	toks = src.toks
	found: list[MarkedConst] = []
	for i, tok in enumerate(toks):
		if tok.kind != "id" or tok.text != "const":
			continue
		line = src.line(tok)
		comment = src.trailing.get(line)
		if comment is None or not MARKER_RE.match(comment):
			continue
		where = f"{src.ref}:{line}: "
		options = _marker_options(comment, where)
		ctx = options.get("ctx", "")
		fields = set(options["fields"].split(",")) if "fields" in options else None
		j = i + 1
		depth = 0
		while j < len(toks) and not (toks[j].text == "=" and depth == 0):
			if toks[j].text == "[":
				depth += 1
			elif toks[j].text == "]":
				depth -= 1
			j += 1
		if j >= len(toks):
			raise ExtractError(f"{where}const without a value")
		name = toks[i + 1].text if i + 1 < len(toks) else ""
		j += 1
		start = j
		depth = 0
		while j < len(toks):
			if depth == 0 and j > start and src.line(toks[j]) > src.line(toks[j - 1]):
				break
			if toks[j].kind == "op" and toks[j].text in "([{":
				depth += 1
			elif toks[j].kind == "op" and toks[j].text in ")]}":
				depth -= 1
			j += 1
		found.append(MarkedConst(line, name, ctx, fields, i, start, j, _marked_value_strings(src, start, j, fields)))
	return found


def _extract_marked_consts(src: GdSource, template: Template) -> None:
	for const in marked_consts(src):
		for index in const.strings:
			template.add(Occurrence(src.string_at(index), const.ctx, src.ref, None,
					src.translators_above(src.line(src.toks[index]))))


def _marked_value_strings(src: GdSource, start: int, end: int, fields: set[str] | None) -> list[int]:
	"""Indexes of the string tokens of a constant's value that hold text: never dictionary keys."""
	toks = src.toks
	frames: list[dict] = []
	result: list[int] = []
	for i in range(start, end):
		tok = toks[i]
		top = frames[-1] if frames else None
		if tok.kind == "op" and tok.text in "([{":
			frames.append({"open": tok.text, "key_side": tok.text == "{", "key": None})
		elif tok.kind == "op" and tok.text in ")]}":
			if frames:
				frames.pop()
		elif tok.kind == "op" and tok.text in (":", "=") and top is not None and top["open"] == "{" \
				and top["key_side"]:
			top["key_side"] = False
		elif tok.kind == "op" and tok.text == "," and top is not None and top["open"] == "{":
			top["key_side"] = True
			top["key"] = None
		elif tok.kind == "id" and top is not None and top["open"] == "{" and top["key_side"] \
				and top["key"] is None:
			top["key"] = tok.text
		elif tok.kind == "str":
			if i > start and toks[i - 1].kind == "op" and toks[i - 1].text == "&":
				continue  # a StringName is an id, not text
			if top is not None and top["open"] == "{" and top["key_side"]:
				top["key"] = src.string_at(i)
				continue
			if fields is not None:
				if top is None or top["open"] != "{" or top["key"] not in fields:
					continue
			result.append(i)
	return result


# ---------------------------------------------------------------------------------------------
# Scenes and resources
# ---------------------------------------------------------------------------------------------

@dataclass
class Section:
	kind: str  # node, resource, sub_resource, ext_resource...
	attrs: dict[str, str]
	props: dict[str, str]  # raw values
	line: int


_HEADER_ATTR = re.compile(r'([A-Za-z_]+)=("(?:[^"\\]|\\.)*"|[^\s\]]+)')


def parse_sections(text: str, ref: str) -> list[Section]:
	"""The sections of a .tscn or .tres file with their raw property values. Values that span several
	lines (strings with line breaks, arrays) are read whole."""
	sections: list[Section] = []
	lines = text.split("\n")
	i = 0
	current: Section | None = None
	while i < len(lines):
		line = lines[i]
		i += 1
		if line.startswith("["):
			head = re.match(r"\[([A-Za-z_]+)((?:\s+[A-Za-z_]+=(?:\"(?:[^\"\\]|\\.)*\"|[^\s\]]+))*)\s*\]\s*$", line)
			if head is None:
				current = None
				continue
			attrs = {k: (v[1:-1] if v.startswith('"') else v) for k, v in _HEADER_ATTR.findall(head.group(2))}
			current = Section(head.group(1), attrs, {}, i)
			sections.append(current)
			continue
		if current is None or not line.strip() or line.startswith(";"):
			continue
		match = re.match(r"([^=\s][^=]*?)\s*=\s*(.*)$", line)
		if match is None:
			continue
		name, value = match.group(1), match.group(2)
		# Read the rest of a value that continues on the next lines.
		while not _value_complete(value) and i < len(lines):
			value += "\n" + lines[i]
			i += 1
		current.props[name] = value
	return sections


def _value_complete(value: str) -> bool:
	depth = 0
	in_string = False
	j = 0
	while j < len(value):
		ch = value[j]
		if in_string:
			if ch == "\\":
				j += 2
				continue
			if ch == '"':
				in_string = False
		elif ch == '"':
			in_string = True
		elif ch in "([{":
			depth += 1
		elif ch in ")]}":
			depth -= 1
		j += 1
	return not in_string and depth <= 0


def scene_string(value: str, where: str) -> str | None:
	"""The text of a property value that is a plain string; None for anything else."""
	value = value.strip()
	if len(value) >= 2 and value[0] == '"' and value[-1] == '"' and _value_complete(value) \
			and '"' not in re.sub(r'\\.', "", value[1:-1]):
		return decode_escapes(value[1:-1], where)
	return None


def extract_tscn(ref: str, text: str, template: Template) -> None:
	for section in parse_sections(text, ref):
		if section.kind != "node":
			continue
		node_type = section.attrs.get("type")
		if node_type not in SCENE_TEXT_PROPERTIES:
			continue
		where = f"{ref}:{section.line}: "
		if section.props.get("metadata/l10n_raw", "").strip() == "true":
			continue
		ctx_value = section.props.get("metadata/l10n_ctx")
		ctx = (scene_string(ctx_value, where) or "") if ctx_value is not None else ""
		for prop in SCENE_TEXT_PROPERTIES[node_type]:
			if prop in section.props:
				value = scene_string(section.props[prop], where)
				if value:
					template.add(Occurrence(value, ctx, ref))


def _class_name_of(script_path: str, root: Path, cache: dict[str, str]) -> str:
	if script_path not in cache:
		path = root / script_path.removeprefix("res://")
		name = ""
		if path.is_file():
			match = re.search(r"^class_name\s+(\w+)", path.read_text(encoding="utf-8"), re.M)
			name = match.group(1) if match else ""
		cache[script_path] = name
	return cache[script_path]


def extract_tres(ref: str, text: str, template: Template, root: Path, cache: dict[str, str]) -> None:
	sections = parse_sections(text, ref)
	scripts: dict[str, str] = {}
	for section in sections:
		if section.kind == "ext_resource" and section.attrs.get("type") == "Script":
			scripts[section.attrs.get("id", "")] = section.attrs.get("path", "")
	for section in sections:
		if section.kind not in ("resource", "sub_resource"):
			continue
		script_ref = section.props.get("script", "")
		match = re.match(r'ExtResource\("([^"]+)"\)', script_ref.strip())
		if match is None or match.group(1) not in scripts:
			continue
		class_name = _class_name_of(scripts[match.group(1)], root, cache)
		fields = RESOURCE_FIELDS.get(class_name)
		if fields is None:
			continue
		where = f"{ref}:{section.line}: "
		note = scene_string(section.props["translator_note"], where) if "translator_note" in section.props else ""
		for name, ctx in fields.items():
			if name in section.props:
				value = scene_string(section.props[name], where)
				if value:
					template.add(Occurrence(value, ctx, ref, comments=[note] if note else []))


# ---------------------------------------------------------------------------------------------
# Scope, template and command line
# ---------------------------------------------------------------------------------------------

def read_scope(root: Path) -> list[str]:
	path = root / SCOPE_PATH
	patterns: list[str] = []
	if path.is_file():
		for raw in path.read_text(encoding="utf-8").split("\n"):
			line = raw.split("#", 1)[0].strip()
			if line:
				patterns.append(line)
	return patterns


def scope_files(root: Path, patterns: list[str]) -> list[str]:
	found: set[str] = set()
	for pattern in patterns:
		for path in root.glob(pattern):
			if path.is_file():
				found.add(path.relative_to(root).as_posix())
	return sorted(found)


def build_template(root: Path = REPO_ROOT) -> Template:
	template = Template()
	for path in sorted(root.glob(CODE_GLOB)):
		ref = path.relative_to(root).as_posix()
		try:
			extract_gd(ref, path.read_text(encoding="utf-8"), template)
		except (ExtractError, ValueError) as exc:
			template.errors.append(str(exc))
	cache: dict[str, str] = {}
	for ref in scope_files(root, read_scope(root)):
		suffix = Path(ref).suffix
		if suffix not in (".tscn", ".tres"):
			continue
		text = (root / ref).read_text(encoding="utf-8")
		try:
			if suffix == ".tscn":
				extract_tscn(ref, text, template)
			else:
				extract_tres(ref, text, template, root, cache)
		except ExtractError as exc:
			template.errors.append(str(exc))
	return template


HEADER = (
	"# Eldmark: translation template.\n"
	"#\n"
	"# Generated by tools/i18n/l10n_extract.py from the code. Do not edit it by hand: change the code and\n"
	"# run the tool again (docs/localization.md section 15). The msgid is the English text.\n"
	'msgid ""\n'
	'msgstr ""\n'
	'"Project-Id-Version: Eldmark\\n"\n'
	'"MIME-Version: 1.0\\n"\n'
	'"Content-Type: text/plain; charset=UTF-8\\n"\n'
	'"Content-Transfer-Encoding: 8bit\\n"\n'
	'"Plural-Forms: nplurals=2; plural=(n != 1);\\n"\n'
)


def format_template(template: Template) -> str:
	out = [HEADER.rstrip("\n")]
	for entry in template.sorted_entries():
		out.append("")
		out.extend(P._entry_lines(entry))
	return "\n".join(out) + "\n"


def main(argv: list[str] | None = None) -> int:
	parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
	parser.add_argument("--check", action="store_true", help="fail if the versioned template is out of date")
	parser.add_argument("--root", type=Path, default=REPO_ROOT, help="repository root (for tests)")
	for stream in (sys.stdout, sys.stderr):
		stream.reconfigure(encoding="utf-8")
	args = parser.parse_args(argv)
	root: Path = args.root
	template = build_template(root)
	if template.errors:
		for error in template.errors:
			print(f"error: {error}", file=sys.stderr)
		return 2
	text = format_template(template)
	target = root / TEMPLATE_PATH
	if args.check:
		current = target.read_text(encoding="utf-8") if target.is_file() else ""
		if current != text:
			print(f"{TEMPLATE_PATH} is out of date: run python -I tools/i18n/l10n_extract.py and commit the result",
				file=sys.stderr)
			return 1
		print(f"{TEMPLATE_PATH} is up to date ({len(template.entries)} entries)")
		return 0
	target.parent.mkdir(parents=True, exist_ok=True)
	with open(target, "w", encoding="utf-8", newline="\n") as handle:
		handle.write(text)
	print(f"wrote {TEMPLATE_PATH} ({len(template.entries)} entries)")
	return 0


if __name__ == "__main__":
	sys.exit(main())
