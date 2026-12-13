extends SceneTree
## Writes tools/i18n/fixtures/escapes.expected.json from what the engine reads in escapes.gd.
## Run: godot --headless --path . -s res://tools/i18n/fixtures/dump_escapes.gd


func _init() -> void:
	var script: GDScript = load("res://tools/i18n/fixtures/escapes.gd")
	var cases: Array = script.get_script_constant_map()["CASES"]
	var lines: PackedStringArray = PackedStringArray()
	for text: String in cases:
		lines.append("\t" + _json_string(text))
	var file: FileAccess = FileAccess.open("res://tools/i18n/fixtures/escapes.expected.json", FileAccess.WRITE)
	file.store_string("[\n" + ",\n".join(lines) + "\n]\n")
	file.close()
	print("wrote %d cases" % cases.size())
	quit()


# JSON.stringify writes a vertical tab as an escape that JSON does not have, so the strings are written by
# hand: control characters, quotes and backslashes as \uXXXX escapes and everything else as it is.
func _json_string(text: String) -> String:
	var out: String = "\""
	for i: int in text.length():
		var code: int = text.unicode_at(i)
		if code < 32 or code == 34 or code == 92:
			out += "\\u%04x" % code
		else:
			out += text[i]
	return out + "\""
