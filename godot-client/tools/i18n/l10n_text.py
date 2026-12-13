"""Which literals of a GDScript file are interface text (docs/localization.md sections 10.3 and 10.4).

Shared by l10n_scan.py (which fails on unmarked text) and l10n_migrate.py (which turns the candidates into
segments). The rules are heuristics on purpose: a false positive costs one `# l10n-ignore: <reason>` comment,
a false negative is caught later by the runtime screen test (section 11).

Python 3.14, standard library only.
"""

from __future__ import annotations

import re
import sys
from dataclasses import dataclass
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import i18nlib as L  # noqa: E402
import l10n_extract as X  # noqa: E402

IGNORE_RE = re.compile(r"^\s*l10n-ignore\b")
IGNORE_REASON_RE = re.compile(r"^\s*l10n-ignore:\s*\S")

# Calls whose arguments are log text for developers: never interface text.
LOG_CALLS: frozenset[str] = frozenset({
	"print", "prints", "printt", "printerr", "print_rich", "print_debug", "print_verbose", "printraw",
	"push_error", "push_warning", "assert", "push_error_msg",
})

# Calls that take names (nodes, signals, methods, actions, metadata, theme items...): the positions of the
# arguments that are names, never text. Every other argument of the call is still checked.
NAME_CALLS: dict[str, tuple[int, ...]] = {
	**{name: (0,) for name in (
		"connect", "disconnect", "is_connected", "emit_signal", "has_signal", "get_node", "get_node_or_null",
		"has_node", "find_child", "find_children", "has_method", "call", "callv", "call_deferred",
		"set_deferred", "get", "set", "get_indexed", "set_indexed", "get_meta", "set_meta", "has_meta",
		"remove_meta", "add_to_group", "is_in_group", "remove_from_group", "get_nodes_in_group", "call_group",
		"is_action_pressed", "is_action_released", "is_action", "is_action_just_pressed",
		"is_action_just_released", "get_action_strength", "load", "preload", "exists", "open", "get_setting",
		"set_setting", "has_setting", "get_bus_index", "has_animation", "is_class", "has_user_signal",
		"add_user_signal", "has_group", "create_timer_name", "get_property_list", "bind_method",
		"file_exists", "dir_exists", "make_dir", "make_dir_recursive", "remove", "rename", "copy",
		"load_from", "add_action", "has_action", "action_add_event", "tween_callback", "set_group",
		"get_node_and_resource", "is_node_ready", "ensure_action",
	)},
	"tween_property": (1,),
	"get_value": (0, 1),
	"set_value": (0, 1),
	"has_section_key": (0, 1),
	"has_section": (0,),
	"erase_section_key": (0, 1),
	**{name: (0, 1) for name in (
		"add_theme_color_override", "add_theme_constant_override", "add_theme_font_override",
		"add_theme_font_size_override", "add_theme_stylebox_override", "add_theme_icon_override",
		"get_theme_color", "get_theme_constant", "get_theme_font", "get_theme_font_size", "get_theme_stylebox",
		"get_theme_icon", "has_theme_color", "has_theme_constant", "has_theme_font", "has_theme_font_size",
		"has_theme_stylebox", "has_theme_icon",
	)},
}

# Properties that hold ids, never text: `node.name = "Titulo"`.
ID_PROPERTIES: frozenset[str] = frozenset({
	"name", "theme_type_variation", "action", "unique_name_in_owner", "group", "id", "script", "resource_name",
	"resource_path", "layout_mode", "cursor_shape",
})

# Sinks: properties that show their value (assigned with `=`) and calls with the position of the text argument.
TEXT_PROPERTIES: frozenset[str] = frozenset({"text", "tooltip_text", "placeholder_text", "title", "window_title"})
# The ones that are also sinks when the script assigns them to its own node, without the dot.
OWN_TEXT_PROPERTIES: frozenset[str] = frozenset({"text", "tooltip_text", "placeholder_text"})
SINK_CALLS: dict[str, int] = {
	"add_item": 0,
	"set_text": 0,
	"set_tooltip_text": 0,
	"set_item_text": 1,
	"set_tab_title": 1,
	"draw_string": 2,
	"draw_string_outline": 2,
	"draw_text": 3,  # UIFonts.draw_text only (checked with the receiver)
	# The text helpers of FrontScreen: they only forward the text to a Label, a Button or a LineEdit.
	"make_label": 0,
	"make_button": 0,
	"make_line_edit": 0,
	"add_row": 1,
}
# The calls above that must be reached through the class (a bare `draw_text` is something else).
SINK_RECEIVERS: dict[str, str] = {"draw_text": "UIFonts"}

L10N_CALL = "L10n"

_PATH_LIKE = re.compile(r"^(?:res|user|uid|https?|file)://|^[\w./\\-]+\.(?:gd|tscn|tres|png|jpg|jpeg|svg|ogg|wav|mp3|"
		r"json|cfg|csv|txt|md|po|pot|glb|gltf|ttf|otf|shader|gdshader|import|res|scn|ini)$")
_IDENT_LIKE = re.compile(r"^[a-z_][a-z0-9_]*$")
_CAMEL_LIKE = re.compile(r"^[A-Z][A-Za-z0-9]*$")
_SNAKE_PATH = re.compile(r"^[A-Za-z0-9_./%-]+$")
_CAPS_SHORT = re.compile(r"^[A-Z]{1,3}$")
_WORD = re.compile(r"[^\W\d_]{2,}")
_CAPITAL_LOWER = re.compile(r"(?<![^\W\d_])[A-Z][a-zà-ÿ]")


_FORMAT_MARKERS = re.compile(r"%[-+0 #]*(?:\*|\d+)?(?:\.(?:\*|\d+))?[a-zA-Z%]|\{[A-Za-z_][A-Za-z0-9_]*\}")
_CODE_CHARS = re.compile(r"[\\[\]|(){}^$*+?]")


def has_letter(text: str) -> bool:
	"""The text has a letter that is not part of a format marker (`%s`, `{name}`)."""
	return any(ch.isalpha() for ch in _FORMAT_MARKERS.sub("", text))


def looks_like_text(value: str) -> bool:
	"""The word heuristic of section 10.3: two or more letters and a space, a capital followed by lowercase letters,
	or non-ASCII letters. Paths and CamelCase or snake_case identifiers are not text."""
	if not value or not has_letter(value):
		return False
	if _PATH_LIKE.match(value) or "://" in value:
		return False
	if " " not in value and (_IDENT_LIKE.match(value) or _SNAKE_PATH.match(value) and "_" in value):
		return False
	if " " not in value and _CAMEL_LIKE.match(value) and re.search(r"[a-z0-9][A-Z]", value):
		return False  # a class or node name
	if "\\" in value or "|" in value or (" " not in value and _CODE_CHARS.search(value)):
		return False  # a regular expression, or a placeholder on its own
	if " " in value and _WORD.search(value):
		return True
	if _CAPITAL_LOWER.search(value):
		return True
	return any(ord(ch) > 127 and ch.isalpha() for ch in value)


@dataclass
class ConstInfo:
	name: str
	line: int
	marked: bool
	ignored: bool
	strings: list[int]  # string tokens of the value that hold text (never dictionary keys)
	simple: bool  # `const NAME[: String] = "literal"`
	decl: int  # index of the `const` token
	start: int
	end: int


@dataclass
class Finding:
	line: int
	kind: str  # literal, sink-literal, sink-const, marked-const-read, caps-table, bare-draw-string
	message: str
	token: int | None = None  # the string token that is the candidate for migration
	sink: str = ""  # the sink that shows it (".text", "add_item"...)
	const: str = ""  # the constant, for sink-const

	def format(self, ref: str) -> str:
		return f"{ref}:{self.line}: {self.message}"


class Analysis:
	"""The facts about one GDScript file that the scan and the migration need."""

	def __init__(self, ref: str, text: str):
		self.ref = ref
		self.src = X.GdSource(ref, text)
		self.toks = self.src.toks
		# Only an ignore with a reason counts; one without it is a finding of its own.
		self.line_ignored: set[int] = {line for line, rest in self.src.trailing.items() if IGNORE_REASON_RE.match(rest)}
		self.ignore_without_reason: list[int] = [line for line, rest in sorted(self.src.trailing.items())
				if IGNORE_RE.match(rest) and not IGNORE_REASON_RE.match(rest)]
		self.marked_spans: list[tuple[int, int]] = []  # token ranges inside L10n calls
		self.excluded: set[int] = set()  # string tokens that are not text
		self.in_marked_const: set[int] = set()
		self.consts: dict[str, ConstInfo] = {}
		self._find_consts()
		self._find_l10n_calls()
		self._find_exclusions()

	# --- structure -------------------------------------------------------------------------------

	def line(self, index: int) -> int:
		return self.src.line(self.toks[index])

	def value(self, index: int) -> str:
		return self.src.string_at(index)

	def is_op(self, index: int, text: str) -> bool:
		return 0 <= index < len(self.toks) and self.toks[index].kind == "op" and self.toks[index].text == text

	def is_id(self, index: int, text: str | None = None) -> bool:
		return 0 <= index < len(self.toks) and self.toks[index].kind == "id" \
			and (text is None or self.toks[index].text == text)

	def is_statement_start(self, index: int) -> bool:
		"""The token begins a statement: the first of its line, or after a `:` or `;` (`if x: text = "a"`)."""
		if index == 0:
			return True
		prev = self.toks[index - 1]
		if self.src.line(prev) < self.line(index):
			return not (prev.kind == "op" and prev.text in ",([{+-*/%=&|.")
		return prev.kind == "op" and prev.text in (":", ";")

	def adjacent(self, a: int, b: int) -> bool:
		return self.toks[a].end == self.toks[b].start

	def match_close(self, open_index: int) -> int:
		depth = 0
		for i in range(open_index, len(self.toks)):
			tok = self.toks[i]
			if tok.kind == "op" and tok.text in "([{":
				depth += 1
			elif tok.kind == "op" and tok.text in ")]}":
				depth -= 1
				if depth == 0:
					return i
		return len(self.toks) - 1

	def statement_end(self, start: int) -> int:
		"""One past the last token of the expression that starts at [start]: it ends at a line break outside
		brackets or at a closing bracket that opened before it."""
		depth = 0
		j = start
		toks = self.toks
		while j < len(toks):
			tok = toks[j]
			if depth == 0 and j > start and self.line(j) > self.line(j - 1) \
					and not (tok.kind == "op" and tok.text in ")]}"):
				break
			if tok.kind == "op" and tok.text in "([{":
				depth += 1
			elif tok.kind == "op" and tok.text in ")]}":
				if depth == 0:
					break
				depth -= 1
			elif depth == 0 and tok.kind == "op" and tok.text in ",:" :
				break
			j += 1
		return j

	# --- constants ------------------------------------------------------------------------------

	def _find_consts(self) -> None:
		toks = self.toks
		marked = {c.decl: c for c in X.marked_consts(self.src)}
		for i, tok in enumerate(toks):
			if tok.kind != "id" or tok.text != "const" or i + 1 >= len(toks) or toks[i + 1].kind != "id":
				continue
			line = self.line(i)
			# The value starts after the `=` that is outside the brackets of the type (`Array[Dictionary]`).
			j = i + 2
			depth = 0
			while j < len(toks) and not (toks[j].kind == "op" and toks[j].text == "=" and depth == 0) \
					and self.line(j) == line:
				if toks[j].text == "[":
					depth += 1
				elif toks[j].text == "]":
					depth -= 1
				j += 1
			if j >= len(toks) or toks[j].text != "=":
				continue
			start = j + 1
			end = start
			depth = 0
			while end < len(toks):
				if depth == 0 and end > start and self.line(end) > self.line(end - 1):
					break
				if toks[end].kind == "op" and toks[end].text in "([{":
					depth += 1
				elif toks[end].kind == "op" and toks[end].text in ")]}":
					depth -= 1
				end += 1
			strings = X._marked_value_strings(self.src, start, end, None)
			info_marked = i in marked
			if info_marked:
				strings = marked[i].strings
				self.in_marked_const.update(strings)
			simple = (end - start == 1 and toks[start].kind == "str") \
				or (end - start == 2 and self.is_op(start, "&") and toks[start + 1].kind == "str" and False)
			text_strings = [s for s in strings if has_letter(self.value(s)) and not _PATH_LIKE.match(self.value(s))
					and not (s > 0 and self.is_op(s - 1, "&") and self.adjacent(s - 1, s))]
			info = ConstInfo(toks[i + 1].text, line, info_marked, line in self.line_ignored, text_strings,
					simple, i, start, end)
			self.consts[info.name] = info

	# --- L10n calls -----------------------------------------------------------------------------

	def _find_l10n_calls(self) -> None:
		toks = self.toks
		for i, tok in enumerate(toks):
			if tok.kind == "id" and tok.text == L10N_CALL and i + 3 < len(toks) and self.is_op(i + 1, ".") \
					and toks[i + 2].kind == "id" and self.is_op(i + 3, "("):
				self.marked_spans.append((i, self.match_close(i + 3)))
			# Inside l10n.gd the calls are not qualified (tf(...), _lookup(...)).
			elif self.ref == X.L10N_FILE and tok.kind == "id" and tok.text in X.INTERNAL_SIGNATURES 					and i + 1 < len(toks) and self.is_op(i + 1, "(") and not (i > 0 and toks[i - 1].text in (".", "func")):
				self.marked_spans.append((i, self.match_close(i + 1)))

	def in_l10n_call(self, index: int) -> bool:
		return any(a <= index <= b for a, b in self.marked_spans)

	# --- strings that are not interface text ----------------------------------------------------

	def _find_exclusions(self) -> None:
		toks = self.toks
		ex = self.excluded
		for i, tok in enumerate(toks):
			if tok.kind != "str":
				continue
			prev = toks[i - 1] if i > 0 else None
			nxt = toks[i + 1] if i + 1 < len(toks) else None
			# StringName and NodePath literals.
			if prev is not None and prev.kind == "op" and prev.text in ("&", "^") and self.adjacent(i - 1, i):
				ex.add(i)
				continue
			# Dictionary keys and `match` patterns.
			if nxt is not None and nxt.kind == "op" and nxt.text == ":":
				ex.add(i)
				continue
			if self._is_match_pattern(i):
				ex.add(i)
				continue
			# Comparison operands.
			before = self._adjacent_ops_before(i)
			after = self._adjacent_ops_after(i)
			if before.endswith(("==", "!=")) or after.startswith(("==", "!=")):
				ex.add(i)
				continue
			# Subscripts: x["key"].
			if prev is not None and prev.kind == "op" and prev.text == "[" and i >= 2 \
					and (toks[i - 2].kind == "id" or (toks[i - 2].kind == "op" and toks[i - 2].text in ")]")) \
					and nxt is not None and nxt.kind == "op" and nxt.text == "]" and toks[i - 2].text not in ("in", "return"):
				ex.add(i)
		for i, tok in enumerate(toks):
			# Arguments of log calls, annotations and name-taking calls.
			if tok.kind == "id" and i + 1 < len(toks) and self.is_op(i + 1, "("):
				name = tok.text
				if i > 0 and self.is_op(i - 1, "@"):
					self._exclude_range(i + 1, self.match_close(i + 1))
				elif name in LOG_CALLS and not (i > 0 and self.is_op(i - 1, ".") and name == "assert"):
					self._exclude_range(i + 1, self.match_close(i + 1))
				elif name in NAME_CALLS:
					self._exclude_arguments(i + 1, NAME_CALLS[name])
			# `x in ["A", "B"]` and `x in "text"`.
			if tok.kind == "id" and tok.text == "in" and i + 1 < len(toks):
				if self.is_op(i + 1, "["):
					self._exclude_range(i + 1, self.match_close(i + 1))
				elif toks[i + 1].kind == "str":
					ex.add(i + 1)
			# `node.name = "x"`, `.theme_type_variation = &"x"`.
			if tok.kind == "id" and tok.text in ID_PROPERTIES and i > 0 and self.is_op(i - 1, ".") \
					and self._assigns(i):
				self._exclude_range(i + 1, self.statement_end(i + 2))
			# Type hints and extends/class_name with a path.
			if tok.kind == "id" and tok.text in ("extends", "class_name", "signal", "enum") \
					and i + 1 < len(toks) and toks[i + 1].kind == "str":
				ex.add(i + 1)

	def _assigns(self, index: int) -> bool:
		"""The token at [index] is the property of a plain `=` assignment."""
		return self.is_op(index + 1, "=") and not self.is_op(index + 2, "=")

	def _exclude_range(self, first: int, last: int) -> None:
		for j in range(first, min(last, len(self.toks) - 1) + 1):
			if self.toks[j].kind == "str":
				self.excluded.add(j)

	def _exclude_arguments(self, open_index: int, positions: tuple[int, ...]) -> None:
		args, _ = self.src.split_args(open_index)
		for position in positions:
			if position < len(args):
				for j in args[position]:
					if self.toks[j].kind == "str":
						self.excluded.add(j)

	def _adjacent_ops_before(self, index: int) -> str:
		text = ""
		j = index - 1
		while j >= 0 and self.toks[j].kind == "op" and self.adjacent(j, j + 1) and len(text) < 3:
			text = self.toks[j].text + text
			j -= 1
		# `==` may be separated from the string by a space.
		if not text:
			j = index - 1
			while j >= 0 and self.toks[j].kind == "op" and len(text) < 2 and self.toks[j].text in "=!<>":
				text = self.toks[j].text + text
				j -= 1
		return text

	def _adjacent_ops_after(self, index: int) -> str:
		text = ""
		j = index + 1
		while j < len(self.toks) and self.toks[j].kind == "op" and len(text) < 2 and self.toks[j].text in "=!<>":
			text += self.toks[j].text
			j += 1
		return text

	def _is_match_pattern(self, index: int) -> bool:
		"""A string that starts a line which ends with ":" and has only literals and commas: a `match` arm."""
		toks = self.toks
		line = self.line(index)
		first = index
		while first > 0 and self.line(first - 1) == line:
			first -= 1
		if first != index and not all(toks[j].kind == "str" or toks[j].text == "," for j in range(first, index)):
			return False
		last = index
		while last + 1 < len(toks) and self.line(last + 1) == line:
			last += 1
		return toks[last].kind == "op" and toks[last].text == ":" \
			and all(toks[j].kind == "str" or toks[j].text in (",", "|") for j in range(first, last))

	# --- is this literal a candidate? -------------------------------------------------------------

	def is_text_candidate(self, index: int) -> bool:
		"""A string token that is neither excluded nor already marked."""
		if index in self.excluded or index in self.in_marked_const or self.in_l10n_call(index):
			return False
		if self.line(index) in self.line_ignored:
			return False
		return True


def _sink_expressions(a: Analysis) -> list[tuple[str, list[int]]]:
	"""(sink name, token indexes of the expression that is shown) for every text sink of the file."""
	toks = a.toks
	found: list[tuple[str, list[int]]] = []
	for i, tok in enumerate(toks):
		if tok.kind != "id":
			continue
		# `.text = expr` (and `+=`), and the same on the node of the script itself (`text = expr`).
		own = tok.text in OWN_TEXT_PROPERTIES and a.is_statement_start(i)
		if tok.text in TEXT_PROPERTIES and ((i > 0 and a.is_op(i - 1, ".")) or own):
			j = i + 1
			if a.is_op(j, "+") and a.is_op(j + 1, "="):
				j += 1
			if a.is_op(j, "=") and not a.is_op(j + 1, "="):
				end = a.statement_end(j + 1)
				found.append(("." + tok.text, list(range(j + 1, end))))
		# Calls with a text argument.
		if tok.text in SINK_CALLS and i + 1 < len(toks) and a.is_op(i + 1, "("):
			if i > 0 and toks[i - 1].kind == "id" and toks[i - 1].text == "func":
				continue
			receiver = SINK_RECEIVERS.get(tok.text)
			if receiver is not None and not (i >= 2 and a.is_op(i - 1, ".") and a.is_id(i - 2, receiver)):
				continue
			args, _ = a.src.split_args(i + 1)
			position = SINK_CALLS[tok.text]
			if position < len(args):
				found.append((tok.text + "(", list(args[position])))
	return found


def analyze_findings(ref: str, text: str, migrated: bool = True) -> tuple[Analysis, list[Finding]]:
	"""Everything the scan reports for one GDScript file. [migrated] turns on the rules of a migrated file
	(a bare draw_string is an error)."""
	a = Analysis(ref, text)
	toks = a.toks
	findings: list[Finding] = []
	reported: set[int] = set()

	def add(kind: str, index: int, message: str, **extra) -> None:
		finding = Finding(a.line(index), kind, message, **extra)
		findings.append(finding)

	# 0. An ignore needs its reason.
	for line in a.ignore_without_reason:
		findings.append(Finding(line, "ignore-reason", "'# l10n-ignore' needs a reason: '# l10n-ignore: <reason>'"))

	# 1. Literals that look like visible text.
	for i, tok in enumerate(toks):
		if tok.kind != "str" or not a.is_text_candidate(i):
			continue
		value = a.value(i)
		if looks_like_text(value):
			reported.add(i)
			add("literal", i, f"unmarked text {value!r}: use L10n, a '# l10n' constant or '# l10n-ignore: <reason>'",
					token=i)

	# 2. Text sinks fed by a literal or by a constant that is not marked.
	for sink, idxs in _sink_expressions(a):
		for j in idxs:
			tok = toks[j]
			if tok.kind == "id" and tok.text == L10N_CALL and j + 3 < len(toks) and a.is_op(j + 1, ".") 					and toks[j + 2].text == "mark" and a.is_op(j + 3, "(") and a.line(j) not in a.line_ignored 					and not any(s < j <= e and toks[s + 2].text != "mark" for s, e in a.marked_spans):
				add("sink-mark", j, f"{sink} shows L10n.mark(...) without L10n.t: a Spanish player would see English",
						sink=sink)
			elif tok.kind == "str":
				stringname = j > 0 and a.is_op(j - 1, "&") and a.adjacent(j - 1, j)
				if stringname:
					if j in a.in_marked_const or a.in_l10n_call(j) or a.line(j) in a.line_ignored:
						continue
				elif not a.is_text_candidate(j):
					continue
				if j in reported:
					continue
				value = a.value(j)
				if has_letter(value):
					reported.add(j)
					add("sink-literal", j, f"{sink} is fed by the unmarked text {value!r}", token=j, sink=sink)
			elif tok.kind == "id" and tok.text in a.consts and not (j > 0 and a.is_op(j - 1, ".")) \
					and not a.in_l10n_call(j) and not (j + 1 < len(toks) and a.is_op(j + 1, "(")) \
					and a.line(j) not in a.line_ignored:
				const = a.consts[tok.text]
				if const.marked:
					add("marked-const-read", j, f"{sink} shows the marked constant {const.name} without L10n.t",
							sink=sink, const=const.name)
				elif const.strings and not const.ignored:
					add("sink-const", j, f"{sink} is fed by the unmarked constant {const.name} "
							"(mark it with '# l10n' or add '# l10n-ignore: <reason>' to its line)",
							sink=sink, const=const.name)

	# 3. Constant tables of short capitals.
	for const in a.consts.values():
		if const.marked or const.ignored:
			continue
		values = [a.value(s) for s in const.strings]
		if len(values) >= 2 and all(_CAPS_SHORT.match(v) for v in values):
			findings.append(Finding(const.line, "caps-table",
					f"the table {const.name} holds short capitals (a compass?): mark it with '# l10n' or add "
					"'# l10n-ignore: <reason>'"))

	# 4. A bare draw_string in a migrated file.
	if migrated:
		for i, tok in enumerate(toks):
			if tok.kind == "id" and tok.text in ("draw_string", "draw_string_outline") and i + 1 < len(toks) \
					and a.is_op(i + 1, "(") and not (i > 0 and a.is_id(i - 1, "func")) \
					and a.line(i) not in a.line_ignored:
				add("bare-draw-string", i, f"{tok.text} in a migrated file: draw text with UIFonts.draw_text")
	findings.sort(key=lambda f: (f.line, f.kind))
	return a, findings
