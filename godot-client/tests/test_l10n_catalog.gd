extends TestCase
## The catalog as the engine reads it (docs/localization.md sections 2.6, 10.1 and 11).
## [br][br]
## [code]locale/eldmark.pot[/code] is written by [code]tools/i18n/l10n_extract.py[/code]; [code]locale/es.po[/code]
## is loaded by [L10n]. These tests read the template line by line and check that every entry resolves to a
## non-empty Spanish text in the catalog the engine loaded. Both files are parsed by different code (the
## extractor's Python, the engine's PO loader), so an escape that one of them reads differently makes the lookup
## fail here. The same goes for the string literals of [code]tools/i18n/fixtures/escapes.gd[/code], which the
## extractor must decode as the engine does.

const TEMPLATE_PATH: String = "res://locale/eldmark.pot"
const FIXTURE_SCRIPT: String = "res://tools/i18n/fixtures/escapes.gd"
const FIXTURE_EXPECTED: String = "res://tools/i18n/fixtures/escapes.expected.json"


## One entry of the template, as the lines of the file say it.
class TemplateEntry extends RefCounted:
	var ctx: String = ""
	var msgid: String = ""
	var plural: String = ""
	var has_plural: bool = false


# The entries of the template, without the header. Strings are decoded with [method String.c_unescape], which
# is enough for the escapes the extractor writes (\n, \t, \r, \" and \\).
func _read_template() -> Array[TemplateEntry]:
	var entries: Array[TemplateEntry] = []
	var text: String = FileAccess.get_file_as_string(TEMPLATE_PATH)
	var current: TemplateEntry = null
	var field: String = ""
	for line: String in text.split("\n"):
		if line.begins_with("#") or line.strip_edges().is_empty():
			if line.strip_edges().is_empty():
				field = ""
			continue
		var keyword: String = line.get_slice(" ", 0)
		var rest: String = line.substr(keyword.length() + 1) if line.contains(" ") else ""
		match keyword:
			"msgctxt":
				current = TemplateEntry.new()
				entries.append(current)
				current.ctx = _unquote(rest)
				field = "ctx"
			"msgid":
				if current == null or field != "ctx":
					current = TemplateEntry.new()
					entries.append(current)
				current.msgid = _unquote(rest)
				field = "msgid"
			"msgid_plural":
				current.plural = _unquote(rest)
				current.has_plural = true
				field = "plural"
			"msgstr", "msgstr[0]", "msgstr[1]":
				field = "msgstr"
			_:
				if line.begins_with("\""):
					var piece: String = _unquote(line)
					match field:
						"ctx":
							current.ctx += piece
						"msgid":
							current.msgid += piece
						"plural":
							current.plural += piece
	# The header is the entry with an empty msgid.
	return entries.filter(func(entry: TemplateEntry) -> bool: return not entry.msgid.is_empty())


func _unquote(quoted: String) -> String:
	return quoted.strip_edges().trim_prefix("\"").trim_suffix("\"").c_unescape()


func test_the_template_has_entries() -> void:
	assert_true(_read_template().size() > 50, "the template was read")


func test_every_template_entry_resolves_in_the_spanish_catalog() -> void:
	var catalog: Translation = load(L10n.SPANISH_PATH) as Translation
	if not assert_not_null(catalog, "es.po loads"):
		return
	var missing: PackedStringArray = PackedStringArray()
	for entry: TemplateEntry in _read_template():
		var ctx: StringName = StringName(entry.ctx)
		if entry.has_plural:
			for n: int in [1, 2]:
				if catalog.get_plural_message(entry.msgid, entry.plural, n, ctx).is_empty():
					missing.append("%s (plural form for %d, context '%s')" % [entry.msgid, n, entry.ctx])
		elif catalog.get_message(entry.msgid, ctx).is_empty():
			missing.append("%s (context '%s')" % [entry.msgid, entry.ctx])
	assert_eq(missing.size(), 0, "the engine reads these entries differently from the template or finds them empty: %s"
			% ", ".join(missing))


func test_the_engine_reads_the_escape_fixture_as_the_extractor_decodes_it() -> void:
	var script: GDScript = load(FIXTURE_SCRIPT) as GDScript
	var cases: Array = script.get_script_constant_map()["CASES"]
	var expected: Variant = JSON.parse_string(FileAccess.get_file_as_string(FIXTURE_EXPECTED))
	if not assert_true(expected is Array, "the expected file is a JSON list"):
		return
	var list: Array = expected
	assert_eq(cases.size(), list.size(), "same number of cases")
	for index: int in mini(cases.size(), list.size()):
		assert_eq(String(cases[index]), String(list[index]), "case %d" % index)
