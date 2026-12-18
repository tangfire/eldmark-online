extends TestCase
## M6-2B §7.3 — the shared sanitize fixtures must hold in-engine too:
## testdata/chat_sanitize.json was GENERATED with the original ChatText,
## and nakama-server/chat_text_test.go asserts the Go port against the
## same file. This test re-derives every case here so a drift in EITHER
## implementation (or in the fixture itself) fails one of the two sides.

const FIXTURES := "../testdata/chat_sanitize.json"


func _load_cases() -> Array:
	var path: String = ProjectSettings.globalize_path("res://") + FIXTURES
	var raw: String = FileAccess.get_file_as_string(path)
	assert_false(raw.is_empty(), "fixture file readable at " + path)
	var parsed: Variant = JSON.parse_string(raw)
	assert_true(typeof(parsed) == TYPE_DICTIONARY, "fixture json parses")
	var cases: Variant = (parsed as Dictionary).get("cases", [])
	assert_true(cases is Array and (cases as Array).size() > 0, "fixture has cases")
	return cases


func test_clean_matches_the_generated_reference() -> void:
	var mismatches: PackedStringArray = []
	for entry: Dictionary in _load_cases():
		var input: String = str(entry.get("input", ""))
		var want_clean: String = str(entry.get("clean", ""))
		var want_sanitize: String = str(entry.get("sanitize", ""))
		if ChatText.clean(input) != want_clean:
			mismatches.append("%s: clean %s != %s" % [
					str(entry.get("name", "")), JSON.stringify(ChatText.clean(input)), JSON.stringify(want_clean)])
		if ChatText.sanitize(input) != want_sanitize:
			mismatches.append("%s: sanitize %s != %s" % [
					str(entry.get("name", "")), JSON.stringify(ChatText.sanitize(input)), JSON.stringify(want_sanitize)])
		# Idempotence in-engine as well.
		if ChatText.clean(ChatText.clean(input)) != ChatText.clean(input):
			mismatches.append("%s: not idempotent" % str(entry.get("name", "")))
	assert_eq(mismatches.size(), 0, "; ".join(mismatches))


func test_limits_and_public_link_rules() -> void:
	for entry: Dictionary in _load_cases():
		var name: String = str(entry.get("name", ""))
		var input: String = str(entry.get("input", ""))
		match name:
			"max_255_ok":
				assert_eq(ChatText.check(input), ChatText.Problem.OK, "255 code points OK")
			"max_256_too_long":
				assert_eq(ChatText.check(input), ChatText.Problem.TOO_LONG, "256 TOO_LONG")
				assert_eq(ChatText.sanitize(input), "", "over-limit sanitizes empty")
			"empty":
				assert_eq(ChatText.check(input), ChatText.Problem.EMPTY, "empty EMPTY")
		# The byte rule is the transport's (chat_send), not clean()'s.
		if entry.get("bytes_rule", false):
			assert_true(input.to_utf8_buffer().size() > 768,
					"%s fixture must be over the byte limit" % name)
		# Link shapes: flagged inputs contain them, unflagged cleans do not.
		var has_link: bool = _has_link(str(entry.get("clean", "")))
		assert_eq(has_link, bool(entry.get("public_link", false)),
				"%s link shape" % name)


static func _has_link(text: String) -> bool:
	var lower: String = text.to_lower()
	return lower.contains("http://") or lower.contains("https://") or lower.contains("www.")
