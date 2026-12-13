"""Reading and writing gettext files (.pot and .po) for the localization tools.

Only what Eldmark needs: entries with context, plural forms, translator comments (#.), references
(#:), the translator's own comments (# ), flags (#, fuzzy) and obsolete entries (#~). Python 3.14 and the
standard library only. See docs/localization.md section 10.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field

# What a quoted PO string may contain after a backslash. Godot's PO parser decodes exactly these (and not
# \uXXXX), so anything else in a catalog is an error for the tools.
_PO_ESCAPES = {"n": "\n", "t": "\t", '"': '"', "\\": "\\", "r": "\r"}


class PoError(ValueError):
	"""A catalog that cannot be read or does not follow the project's rules."""


def quote(text: str) -> str:
	"""The text as one PO line: escaped and between quotes. Only \\n, \\t, \\r, \\" and \\\\ are escaped."""
	out = []
	for ch in text:
		if ch == "\\":
			out.append("\\\\")
		elif ch == '"':
			out.append('\\"')
		elif ch == "\n":
			out.append("\\n")
		elif ch == "\t":
			out.append("\\t")
		elif ch == "\r":
			out.append("\\r")
		else:
			out.append(ch)
	return '"' + "".join(out) + '"'


def unquote(line: str, where: str = "") -> str:
	"""Decodes one quoted PO string. \\uXXXX is refused because Godot would not decode it."""
	line = line.strip()
	if len(line) < 2 or line[0] != '"' or line[-1] != '"':
		raise PoError(f"{where}expected a quoted string, got: {line!r}")
	body = line[1:-1]
	out = []
	i = 0
	while i < len(body):
		ch = body[i]
		if ch == '"':
			raise PoError(f"{where}unescaped quote in: {line!r}")
		if ch != "\\":
			out.append(ch)
			i += 1
			continue
		if i + 1 >= len(body):
			raise PoError(f"{where}dangling backslash in: {line!r}")
		nxt = body[i + 1]
		if nxt not in _PO_ESCAPES:
			raise PoError(f"{where}escape \\{nxt} is not read by Godot, write the character itself: {line!r}")
		out.append(_PO_ESCAPES[nxt])
		i += 2
	return "".join(out)


def string_lines(keyword: str, text: str, prefix: str = "") -> list[str]:
	"""A keyword and its string as PO lines; text with line breaks is split after each one, as gettext does."""
	parts = text.split("\n")
	pieces = [p + "\n" for p in parts[:-1]]
	if parts[-1] != "":
		pieces.append(parts[-1])
	if len(pieces) <= 1:
		return [f"{prefix}{keyword} {quote(text)}"]
	lines = [f'{prefix}{keyword} ""']
	lines.extend(f"{prefix}{quote(piece)}" for piece in pieces)
	return lines


@dataclass
class Entry:
	msgid: str
	msgstr: str = ""
	ctx: str | None = None
	plural: str | None = None
	plural_strs: list[str] = field(default_factory=list)  # msgstr[0], msgstr[1]...
	refs: list[str] = field(default_factory=list)  # #: file
	extracted: list[str] = field(default_factory=list)  # #. comments of the code (TRANSLATORS...)
	translator: list[str] = field(default_factory=list)  # "# " comments written by the translator
	flags: list[str] = field(default_factory=list)  # #, fuzzy
	obsolete: bool = False

	@property
	def key(self) -> tuple[str, str]:
		return (self.ctx or "", self.msgid)

	@property
	def fuzzy(self) -> bool:
		return "fuzzy" in self.flags

	def translations(self) -> list[str]:
		return self.plural_strs if self.plural is not None else [self.msgstr]

	def label(self) -> str:
		where = f" (context {self.ctx!r})" if self.ctx else ""
		return f"{self.msgid!r}{where}"


@dataclass
class PoFile:
	leading: list[str] = field(default_factory=list)  # comment lines before the header
	header: dict[str, str] = field(default_factory=dict)
	header_order: list[str] = field(default_factory=list)
	entries: list[Entry] = field(default_factory=list)  # live and obsolete, in file order

	def live(self) -> list[Entry]:
		return [e for e in self.entries if not e.obsolete]

	def obsolete_entries(self) -> list[Entry]:
		return [e for e in self.entries if e.obsolete]

	def by_key(self) -> dict[tuple[str, str], Entry]:
		return {e.key: e for e in self.live()}

	def plural_count(self) -> int:
		match = re.search(r"nplurals\s*=\s*(\d+)", self.header.get("Plural-Forms", ""))
		return int(match.group(1)) if match else 2


def parse(text: str, path: str = "<po>") -> PoFile:
	po = PoFile()
	state = {"entry": Entry(msgid=""), "comments": [], "has_id": False, "field": None, "index": 0}

	def finish() -> None:
		entry: Entry = state["entry"]
		comments: list[str] = state["comments"]
		has_id: bool = state["has_id"]
		state["entry"] = Entry(msgid="")
		state["comments"] = []
		state["has_id"] = False
		state["field"] = None
		if not has_id:
			# A block of comments with no entry. Before the header it is the file's own comment.
			if not po.header_order and not po.entries:
				po.leading.extend(comments)
			return
		is_header = entry.msgid == "" and entry.ctx is None and not entry.obsolete and not po.header_order
		if is_header:
			po.leading.extend(comments)
			for raw_line in entry.msgstr.split("\n"):
				if ":" in raw_line:
					key, value = raw_line.split(":", 1)
					po.header[key.strip()] = value.strip()
					po.header_order.append(key.strip())
			return
		for body in comments:
			if body.startswith("#."):
				entry.extracted.append(body[3:] if body.startswith("#. ") else body[2:])
			elif body.startswith("#:"):
				entry.refs.extend(body[2:].split())
			elif body.startswith("#,"):
				entry.flags.extend(f.strip() for f in body[2:].split(",") if f.strip())
			else:
				entry.translator.append(body[2:] if body.startswith("# ") else body[1:])
		po.entries.append(entry)

	for lineno, raw in enumerate(text.split("\n"), start=1):
		where = f"{path}:{lineno}: "
		body = raw.strip()
		if body == "":
			finish()
			continue
		obsolete = False
		if body.startswith("#~"):
			obsolete = True
			body = body[2:].strip()
			if body.startswith("#"):
				continue
		elif body.startswith("#"):
			if state["has_id"]:
				finish()
			state["comments"].append(body)
			continue
		entry = state["entry"]
		keyword, _, rest = body.partition(" ")
		if keyword == "msgctxt" or keyword == "msgid":
			if state["has_id"]:
				finish()
				entry = state["entry"]
			value = unquote(rest, where)
			if keyword == "msgctxt":
				entry.ctx = value
			else:
				entry.msgid = value
				state["has_id"] = True
			entry.obsolete = entry.obsolete or obsolete
			state["field"] = keyword
		elif keyword == "msgid_plural":
			entry.plural = unquote(rest, where)
			state["field"] = keyword
		elif keyword == "msgstr":
			entry.msgstr = unquote(rest, where)
			state["field"] = keyword
		elif keyword.startswith("msgstr["):
			match = re.fullmatch(r"msgstr\[(\d+)\]", keyword)
			if not match:
				raise PoError(f"{where}unknown keyword {keyword}")
			index = int(match.group(1))
			while len(entry.plural_strs) <= index:
				entry.plural_strs.append("")
			entry.plural_strs[index] = unquote(rest, where)
			state["field"] = keyword
			state["index"] = index
		elif body.startswith('"'):
			value = unquote(body, where)
			field_name = state["field"]
			if field_name == "msgctxt":
				entry.ctx = (entry.ctx or "") + value
			elif field_name == "msgid":
				entry.msgid += value
			elif field_name == "msgid_plural":
				entry.plural = (entry.plural or "") + value
			elif field_name == "msgstr":
				entry.msgstr += value
			elif field_name and field_name.startswith("msgstr["):
				entry.plural_strs[state["index"]] += value
			else:
				raise PoError(f"{where}string with no keyword before it")
		else:
			raise PoError(f"{where}cannot read: {raw!r}")
	finish()
	return po


def parse_file(path) -> PoFile:
	with open(path, encoding="utf-8", newline="") as handle:
		text = handle.read()
	if "\r" in text:
		raise PoError(f"{path}: contains CR characters; the repository uses LF")
	return parse(text, str(path))


def _entry_lines(entry: Entry, include_obsolete_prefix: bool = True) -> list[str]:
	prefix = "#~ " if entry.obsolete and include_obsolete_prefix else ""
	lines: list[str] = []
	if not entry.obsolete:
		for comment in entry.translator:
			lines.append(f"# {comment}" if comment else "#")
		for comment in entry.extracted:
			lines.append(f"#. {comment}" if comment else "#.")
		for ref in entry.refs:
			lines.append(f"#: {ref}")
		if entry.flags:
			lines.append("#, " + ", ".join(entry.flags))
	if entry.ctx is not None:
		lines.extend(string_lines("msgctxt", entry.ctx, prefix))
	lines.extend(string_lines("msgid", entry.msgid, prefix))
	if entry.plural is not None:
		lines.extend(string_lines("msgid_plural", entry.plural, prefix))
		strs = entry.plural_strs or ["", ""]
		for index, value in enumerate(strs):
			lines.extend(string_lines(f"msgstr[{index}]", value, prefix))
	else:
		lines.extend(string_lines("msgstr", entry.msgstr, prefix))
	return lines


def format_file(po: PoFile) -> str:
	"""The file as text: leading comments, header, the live entries and then the obsolete ones."""
	out: list[str] = []
	out.extend(po.leading)
	if po.leading:
		out.append("")
	out.append('msgid ""')
	out.append('msgstr ""')
	for key in po.header_order:
		out.append(quote(f"{key}: {po.header[key]}\n"))
	for entry in po.live():
		out.append("")
		out.extend(_entry_lines(entry))
	obsolete = po.obsolete_entries()
	if obsolete:
		out.append("")
		out.append("# Obsolete entries: no longer in the template. Delete them once the translator has seen them.")
		for entry in obsolete:
			out.append("")
			out.extend(_entry_lines(entry))
	return "\n".join(out) + "\n"
