#!/usr/bin/env python3
"""Self-tests of the i18n tools. Run: python -I tools/i18n/test_i18n.py"""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import i18nlib as L  # noqa: E402
import rename_doc_refs as R  # noqa: E402


def segs(path: str, text: str) -> list[L.Segment]:
	return L.analyze(path, text).segments


def apply(path: str, text: str, translate) -> str:
	ana = L.analyze(path, text)
	out = text
	for s in sorted(ana.segments, key=lambda s: s.start, reverse=True):
		new = translate(s)
		reason = L.validate(s, new)
		assert reason is None, reason
		out = out[:s.start] + L.render(s, new) + out[s.end:]
	assert L.code_view(path, out) == L.code_view(path, text)
	return out


def en(seg: L.Segment) -> list[str]:
	return ["EN " + ln if ln else ln for ln in seg.lines]


class GdScript(unittest.TestCase):
	def test_strings_hide_hashes(self):
		src = 'var a: String = "x # no" # el comentario real\nvar b = """\n# tampoco\n"""\n'
		got = segs("a.gd", src)
		self.assertEqual([s.lines for s in got], [["el comentario real"]])

	def test_blocks_and_region(self):
		src = "## Hace algo.\n## [param x] es el valor.\nfunc f(x):\n\t# otra cosa\n\t# mas cosas\n\tpass\n#region Zona uno\n#endregion\n"
		got = segs("a.gd", src)
		self.assertEqual([s.kind for s in got], ["doc", "comment", "region"])
		out = apply("a.gd", src, en)
		self.assertIn("#region EN Zona uno", out)
		self.assertIn("\t# EN otra cosa\n\t# EN mas cosas", out)

	def test_assert_messages(self):
		src = (
			'extends TestCase\nfunc t():\n\tassert_eq(a, "x, y", "valor %d de %s" % [1, "z"])\n'
			'\tassert_true(ok, "uno " + str(a) + " dos")\n\tassert_true(ok)\n\tfail("roto")\n'
		)
		got = [s.lines[0] for s in segs("tests/t.gd", src)]
		self.assertEqual(got, ["valor %d de %s", "uno ", " dos", "roto"])
		self.assertEqual(segs("scripts/t.gd", src), [])

	def test_assert_rules(self):
		s = segs("tests/t.gd", 'func t():\n\tassert_true(ok, "valor %d dos")\n')[0]
		self.assertIsNotNone(L.validate(s, ["valor %s dos"]))
		self.assertIsNotNone(L.validate(s, ['valor " dos %d']))
		self.assertIsNone(L.validate(s, ['valor \\" dos %d']))
		self.assertIsNotNone(L.validate(s, ["valor %d", "dos"]))

	def test_bbcode_and_backticks(self):
		s = segs("a.gd", "## Usa [code]foo[/code] y `bar`.\nvar x\n")[0]
		self.assertIsNotNone(L.validate(s, ["Usa foo y `bar`."]))
		self.assertIsNotNone(L.validate(s, ["Uses [code]foo[/code] and `baz`."]))
		self.assertIsNone(L.validate(s, ["Uses [code]foo[/code] and `bar`."]))

	def test_inline_single_line(self):
		s = segs("a.gd", "var a = 1  # pista corta\n")[0]
		self.assertIsNotNone(L.validate(s, ["a", "b"]))


class GoPython(unittest.TestCase):
	def test_go_directives_and_output(self):
		src = (
			"package x\n\n// Foo hace algo.\n//\n// Sigue el texto.\n//go:noinline\nfunc Foo() {}\n\n"
			"func ExampleFoo() {\n\t// Output:\n\t// hola\n}\n"
		)
		got = segs("a_test.go", src)
		self.assertEqual([s.kind for s in got], ["godoc"])
		self.assertIsNotNone(L.validate(got[0], ["Does something.", "", "More."]))
		self.assertIsNone(L.validate(got[0], ["Foo does something.", "", "More."]))

	def test_go_block_comment(self):
		src = "package x\n/*\n * Hola mundo.\n * Segunda linea.\n */\nvar a = \"// no\" // si comentario\n"
		out = apply("a.go", src, en)
		self.assertIn("/*\n * EN Hola mundo.\n * EN Segunda linea.\n */", out)
		self.assertIn('"// no" // EN si comentario', out)

	def test_python(self):
		src = '"""Docstring del modulo.\n\nMas texto.\n"""\n# -*- coding: utf-8 -*-\nx = "#no"  # comentario\n\n\ndef f():\n\t"""Una linea."""\n'
		got = segs("a.py", src)
		self.assertEqual([s.kind for s in got], ["docstring", "inline", "docstring"])
		out = apply("a.py", src, en)
		self.assertIn('"""EN Docstring del modulo.\n\nEN Mas texto.\n"""', out)

	def test_hash_languages(self):
		src = "#!/bin/sh\n# Texto del script\necho hola # no se toca\n"
		got = segs("a.sh", src)
		self.assertEqual([s.lines for s in got], [["Texto del script"]])


GO_TEST_SRC = """package x

import "testing"

type harness struct {
	T *testing.T
}

func (h *harness) Logf(format string, args ...any) {
	h.T.Helper()
	h.T.Logf("[%5.1f s] %s", 1.5, fmt.Sprintf(format, args...))
}

func must(t *testing.T, ok bool, msg string) {
	t.Helper()
	if !ok {
		t.Fatal(msg)
	}
}

func label(t *testing.T, what string) {
	t.Fatalf("%s roto: %v", what, 1)
}

func TestX(t *testing.T) {
	t.Errorf("valor %d de %q\\n", 1, "no")
	t.Fatal("uno " + "dos", err)
	t.Skipf("sin base de datos")
	t.Fatalf("%s: %v", name, strings.Join(bad, "; sin"))
	h.Logf("arranca %s", name)
	must(t, ok, "fallo del helper")
	label(t, "etiqueta libre")
	t.Fatal(err)
	fmt.Errorf("no es un test")
	err.Error()
	t.Fatalf(`bruto %v`, 1)
}
"""


class GoTestMessages(unittest.TestCase):
	PATH = "platform/x/x_test.go"

	def got(self) -> list[L.Segment]:
		return [s for s in segs(self.PATH, GO_TEST_SRC) if s.kind == "gotest"]

	def first(self, prefix: str) -> L.Segment:
		return next(s for s in self.got() if s.text.startswith(prefix))

	def test_extraction(self):
		self.assertEqual(
			[s.text for s in self.got()],
			[
				"%s roto: %v", "valor %d de %q\\n", "uno ", "dos", "sin base de datos",
				"arranca %s", "fallo del helper", "bruto %v",  # "%s: %v" and the Logf prefix have no words
			],
		)

	def test_not_in_production_code(self):
		self.assertEqual([s for s in segs("platform/x/x.go", GO_TEST_SRC) if s.kind == "gotest"], [])

	def test_helpers(self):
		self.assertEqual(L.go_helpers_of(GO_TEST_SRC), {"Logf": 0, "must": 2})

	def test_verbs(self):
		s = self.first("valor")
		self.assertIsNotNone(L.validate(s, ["value %s of %q\\n"]))
		self.assertIsNotNone(L.validate(s, ["value of %q %d\\n"]))
		self.assertIsNone(L.validate(s, ["value %d of %q\\n"]))

	def test_quotes_lines_and_escapes(self):
		s = self.first("valor")
		self.assertIsNotNone(L.validate(s, ['value %d of "%q"\\n']))
		self.assertIsNone(L.validate(s, ['value %d of \\"%q\\"\\n']))
		self.assertIsNotNone(L.validate(s, ["value %d of %q", "second"]))
		self.assertIsNotNone(L.validate(s, ["value %d of %q"]))  # lost the \n escape
		self.assertIsNotNone(L.validate(s, ["value %d of %q\\q"]))
		self.assertIsNotNone(L.validate(s, ["value %d of %q\\n\\"]))
		raw = self.first("bruto")
		self.assertIsNotNone(L.validate(raw, ["raw `%v`"]))
		self.assertIsNone(L.validate(raw, ["raw %v"]))

	def test_end_spaces(self):
		s = self.first("uno ")
		self.assertIsNotNone(L.validate(s, ["one"]))
		self.assertIsNone(L.validate(s, ["one "]))

	def test_roundtrip_changes_only_messages(self):
		out = apply(self.PATH, GO_TEST_SRC, en)
		self.assertIn('t.Fatal("EN uno " + "EN dos", err)', out)
		self.assertIn('t.Errorf("EN valor %d de %q\\n", 1, "no")', out)
		self.assertIn('strings.Join(bad, "; sin")', out)  # nested literal: not a message
		self.assertIn('fmt.Errorf("no es un test")', out)
		self.assertIn('label(t, "etiqueta libre")', out)  # the parameter is not only a message

	def test_checker_view(self):
		base = L.code_view(self.PATH, GO_TEST_SRC)
		changed = GO_TEST_SRC.replace('t.Skipf("sin base de datos")', 't.Skipf("sin base de datos", 7)')
		self.assertNotEqual(base, L.code_view(self.PATH, changed))
		changed = GO_TEST_SRC.replace('strings.Join(bad, "; sin")', 'strings.Join(bad, "; con")')
		self.assertNotEqual(base, L.code_view(self.PATH, changed))
		changed = GO_TEST_SRC.replace('"sin base de datos"', '"database missing"')
		self.assertEqual(base, L.code_view(self.PATH, changed))


class GdTestLabels(unittest.TestCase):
	"""TEC-52: labels that name a case in GDScript tests, extracted only when they cannot change behaviour."""

	HELPER = (
		'extends TestCase\n'
		'func test_a() -> void:\n'
		'\t_check(1, "sin escudo")\n'
		'\t_check(2, "con escudo %d" % 3)\n'
		'\t_inner("anidado")\n'
		'func _check(v: int, label: String) -> void:\n'
		'\tassert_eq(v, v, "%s: igual" % label)\n'
		'\t_inner(label)\n'
		'func _inner(what: String) -> void:\n'
		'\tassert_true(true, "caso " + what)\n'
	)

	def labels(self, src: str, path: str = "tests/t.gd") -> list[str]:
		return [s.text for s in segs(path, src) if s.kind == "label"]

	def test_helper_parameter_and_nested_helper(self):
		self.assertEqual(self.labels(self.HELPER), ["sin escudo", "con escudo %d", "anidado"])

	def test_only_in_tests(self):
		self.assertEqual(self.labels(self.HELPER, "scripts/t.gd"), [])

	def test_a_label_that_is_compared_or_hashed_is_left_alone(self):
		src = (
			'func test_a():\n\t_check("normal")\n\t_other("mal")\n\t_third("tampoco")\n'
			'func _check(label: String):\n\tassert_true(true, label)\n'
			'func _other(label: String):\n\tif label == "mal":\n\t\tpass\n\tassert_true(true, label)\n'
			'func _third(what: String):\n\tvar h: int = what.hash()\n\tassert_true(h > 0, "x")\n'
		)
		self.assertEqual(self.labels(src), ["normal"])

	def test_a_helper_that_passes_its_label_to_logic_is_left_alone(self):
		src = (
			'func test_a():\n\t_outer("caso")\n'
			'func _outer(label: String):\n\t_logic(label)\n'
			'func _logic(what: String):\n\tmatch what:\n\t\t"a":\n\t\t\tpass\n'
		)
		self.assertEqual(self.labels(src), [])

	def test_local_variable_named_label(self):
		src = (
			'func test_a():\n\tfor c in cases:\n\t\tvar label: String = "yaw %s, hombro %d" % c\n'
			'\t\tassert_true(true, "%s: ok" % label)\n'
			'\tvar what := "uno"\n\tassert_true(true, what)\n'
			'func test_b():\n\tvar label: String = "dos"\n\tif label == "dos":\n\t\tpass\n'
		)
		self.assertEqual(self.labels(src), ["yaw %s, hombro %d", "uno"])

	def test_translation_keeps_the_code(self):
		out = apply("tests/t.gd", self.HELPER, en)
		self.assertIn('_check(1, "EN sin escudo")', out)
		self.assertIn('_check(2, "EN con escudo %d" % 3)', out)
		self.assertIn('_inner("EN anidado")', out)

	def test_label_rules(self):
		s = [x for x in segs("tests/t.gd", self.HELPER) if x.kind == "label"][1]
		self.assertIsNotNone(L.validate(s, ["con escudo %s"]))
		self.assertIsNotNone(L.validate(s, ['con " escudo %d']))
		self.assertIsNotNone(L.validate(s, ["con escudo %d", "otra linea"]))
		self.assertIsNone(L.validate(s, ["with shield %d"]))

	def test_changing_the_logic_is_still_caught(self):
		a = L.code_view("tests/t.gd", self.HELPER)
		b = L.code_view("tests/t.gd", self.HELPER.replace("v, v", "v, 0"))
		self.assertNotEqual(a, b)
		c = L.code_view("tests/t.gd", self.HELPER.replace("sin escudo", "without shield"))
		self.assertEqual(a, c)


class Rename(unittest.TestCase):
	def rw(self, text: str, rel: str = "docs/x.md") -> str:
		return R.rewrite(rel, text)[0]

	def test_matches(self):
		self.assertEqual(self.rw("ver docs/red.md#a y red.md \u00a74"), "ver docs/networking.md#a y networking.md \u00a74")
		self.assertEqual(self.rw("[fuerte.md](../fuerte.md)"), "[fortress.md](../fortress.md)")
		self.assertEqual(self.rw("`informe_noche.md`"), "`history/2026-10-night-report.md`")
		self.assertEqual(self.rw("docs/capturas/a.png y ](capturas/b.png)"), "docs/screenshots/a.png y ](screenshots/b.png)")

	def test_false_positives(self):
		for text in ["shared.md", "my-red.md", "scripts/red.md", "red.mdx", "red.md-old", "C:/capturas/demo", "bored.md"]:
			self.assertEqual(self.rw(text), text)


class GoHelperCacheOrder(unittest.TestCase):
	"""A helper declared in the first file (alphabetically) must be seen from the other files."""

	DECL = """package x

func (h *H) Logf(format string, args ...any) {
	h.t.Logf(format, args...)
}
"""
	USE = """package x

func TestA(t *testing.T) {
	h.Logf("el bot ha jugado %d", 1)
}
"""

	def test_helper_declared_in_first_file(self):
		import tempfile
		old_root = L.REPO_ROOT
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp) / "pkg"
			d.mkdir()
			(d / "a_test.go").write_text(self.DECL, encoding="utf-8")
			(d / "b_test.go").write_text(self.USE, encoding="utf-8")
			L.REPO_ROOT = Path(tmp)
			L._GO_HELPER_CACHE.clear()
			try:
				# the declaring file is analysed first, as the extractor does (sorted order)
				segs("pkg/a_test.go", self.DECL)
				found = [s.text for s in segs("pkg/b_test.go", self.USE) if s.kind == "gotest"]
			finally:
				L.REPO_ROOT = old_root
				L._GO_HELPER_CACHE.clear()
		self.assertEqual(found, ["el bot ha jugado %d"])


# ---------------------------------------------------------------------------------------------
# Localization tools (docs/localization.md section 10)
# ---------------------------------------------------------------------------------------------

import json  # noqa: E402
import tempfile  # noqa: E402

import l10n_extract as X  # noqa: E402
import l10n_po as LP  # noqa: E402
import l10n_pofile as P  # noqa: E402

FIXTURES = Path(__file__).resolve().parent / "fixtures"


def extract_gd(text: str, ref: str = "scripts/client/x.gd") -> X.Template:
	template = X.Template()
	X.extract_gd(ref, text, template)
	return template


def keys(template: X.Template) -> list[tuple[str, str]]:
	return sorted(template.entries)


class EscapeDecoding(unittest.TestCase):
	def test_every_fixture_literal_is_read_as_the_engine_reads_it(self):
		with open(FIXTURES / "escapes.expected.json", encoding="utf-8", newline="") as handle:
			expected = json.loads(handle.read(), strict=True)
		with open(FIXTURES / "escapes.gd", encoding="utf-8", newline="") as handle:
			src = X.GdSource("escapes.gd", handle.read())
		start = next(i for i, t in enumerate(src.toks) if t.text == "CASES")
		got = [src.string_at(i) for i in range(start, len(src.toks)) if src.toks[i].kind == "str"]
		self.assertEqual(got, expected)

	def test_unknown_escapes_and_bad_unicode_are_errors(self):
		for bad in ("\\q", "\\u12", "\\uZZZZ", "\\"):
			with self.assertRaises(X.ExtractError):
				X.decode_escapes(bad)

	def test_a_lone_surrogate_is_an_error(self):
		with self.assertRaises(X.ExtractError):
			X.decode_escapes("\\ud83d alone")


class CodeExtraction(unittest.TestCase):
	def test_calls_are_read_by_position(self):
		t = extract_gd(
			'func f():\n'
			'\ta = L10n.t("One")\n'
			'\ta = L10n.t("Two", &"ctx")\n'
			'\ta = L10n.mark("Three", "ctx2")\n'
			'\ta = L10n.tf("Four {x}", {"x": "not text"}, &"c")\n'
			'\ta = L10n.bind(node, "Five", &"c", &"tooltip_text")\n'
			'\ta = L10n.format_unit("{value} m", "3")\n'
		)
		self.assertEqual(keys(t), [
			("", "One"), ("c", "Five"), ("c", "Four {x}"), ("ctx", "Two"),
			("ctx2", "Three"), ("number", "{value} m"),
		])

	def test_dictionary_keys_of_the_parameters_are_never_text(self):
		t = extract_gd('x = L10n.tf("Hello {name}", {"name": name, "other": "value"})\n')
		self.assertEqual(keys(t), [("", "Hello {name}")])

	def test_plurals(self):
		t = extract_gd('x = L10n.tfn("{n} day", "{n} days", n, {"n": n}, &"time")\ny = L10n.tn("a", "b", 2)\n')
		entry = t.entries[("time", "{n} day")]
		self.assertEqual(entry.plural, "{n} days")
		self.assertEqual(t.entries[("", "a")].plural, "b")

	def test_non_literal_message_is_skipped_but_a_non_literal_context_is_an_error(self):
		self.assertEqual(keys(extract_gd("x = L10n.t(text, &'c')\ny = L10n.t(String(table[k]))\n")), [])
		with self.assertRaises(X.ExtractError):
			extract_gd('x = L10n.t("Text", ctx)\n')

	def test_a_context_can_be_a_constant_of_the_same_file(self):
		t = extract_gd('const CTX: StringName = &"shared"\nx = L10n.t("Text", CTX)\n')
		self.assertEqual(keys(t), [("shared", "Text")])

	def test_escapes_in_literals_are_decoded(self):
		t = extract_gd('x = L10n.t("A\\nB \\u00e9 \\"q\\"")\n')
		self.assertEqual(keys(t), [("", 'A\nB é "q"')])

	def test_marked_constants_take_values_and_never_keys(self):
		t = extract_gd(
			'const TABS: Dictionary = {  # l10n ctx=tab\n'
			'\tA: "Graphics", "Key text": "Audio",\n'
			'\tC: ["Nested one", "Nested two"],\n'
			'}\n'
			'const OTHER: Dictionary = {A: "Not marked"}\n'
			'const IGNORED: Array = ["x y"]  # l10n-ignore: not text\n'
		)
		self.assertEqual(keys(t), [("tab", "Audio"), ("tab", "Graphics"), ("tab", "Nested one"), ("tab", "Nested two")])

	def test_marked_record_tables_take_only_the_listed_fields(self):
		t = extract_gd(
			'const COMMANDS: Array[Dictionary] = [  # l10n ctx=chat_command fields=usage,help\n'
			'\t{"names": ["say", "decir"], "usage": "{command} [text]", "help": "Says something."},\n'
			'\t{"names": ["zone"], "usage": "{command} [text]", "help": "Talks to the zone."},\n'
			']\n'
		)
		self.assertEqual(keys(t), [
			("chat_command", "Says something."), ("chat_command", "Talks to the zone."),
			("chat_command", "{command} [text]"),
		])

	def test_translator_comments_become_extracted_comments(self):
		t = extract_gd(
			'func f():\n'
			'\t# TRANSLATORS: button, max ~14 characters.\n'
			'\t# Second line.\n'
			'\tx = L10n.t("Restore tab")\n'
			'\t# just a comment\n'
			'\ty = L10n.t("Other")\n'
		)
		self.assertEqual(t.entries[("", "Restore tab")].extracted,
				["TRANSLATORS: button, max ~14 characters.", "Second line."])
		self.assertEqual(t.entries[("", "Other")].extracted, [])

	def test_the_same_text_in_two_files_merges_the_references(self):
		t = X.Template()
		X.extract_gd("scripts/client/b.gd", 'x = L10n.t("Same")\n', t)
		X.extract_gd("scripts/client/a.gd", 'x = L10n.t("Same")\n', t)
		self.assertEqual(t.sorted_entries()[0].refs, ["scripts/client/a.gd", "scripts/client/b.gd"])

	def test_the_runtime_file_reads_its_own_unqualified_calls(self):
		src = (
			'const NUMBER_CTX: StringName = &"number"\n'
			'static func t(msgid: String, ctx: StringName = &"") -> String:\n'
			'\treturn _lookup(msgid, ctx)\n'
			'static func f() -> String:\n'
			'\t# TRANSLATORS: percentage.\n'
			'\treturn _lookup("{value}%", NUMBER_CTX) + tf("{h} h", {"h": 1}, &"duration")\n'
		)
		t = extract_gd(src, X.L10N_FILE)
		self.assertEqual(keys(t), [("duration", "{h} h"), ("number", "{value}%")])
		self.assertEqual(t.entries[("number", "{value}%")].extracted, ["TRANSLATORS: percentage."])


SCENE = """[gd_scene format=3]

[node name="Root" type="Control"]

[node name="Title" type="Label" parent="."]
text = "Choose your realm"

[node name="Multi" type="Label" parent="."]
text = "Line one\\nLine \\"two\\""
tooltip_text = "Tip"

[node name="Edit" type="LineEdit" parent="."]
text = "127.0.0.1"
placeholder_text = "address"

[node name="Raw" type="Label" parent="."]
text = "Player text"
metadata/l10n_raw = true

[node name="Ctx" type="Button" parent="."]
text = "Off"
metadata/l10n_ctx = "shadows"

[node name="Panel" type="Panel" parent="."]
tooltip_text = "Not a text control"

[node name="Rich" type="RichTextLabel" parent="."]
text = "A string
that spans lines"
"""


class SceneExtraction(unittest.TestCase):
	def test_text_properties_of_text_controls(self):
		t = X.Template()
		X.extract_tscn("scenes/ui/x.tscn", SCENE, t)
		self.assertEqual(sorted(t.entries), [
			("", "A string\nthat spans lines"), ("", "Choose your realm"), ("", "Line one\nLine \"two\""),
			("", "Tip"), ("", "address"), ("shadows", "Off"),
		])


RESOURCE = """[gd_resource type="Resource" script_class="ItemDefinition" load_steps=2 format=3]

[ext_resource type="Script" path="res://scripts/shared/item_definition.gd" id="1_x"]

[resource]
script = ExtResource("1_x")
display_name = "Iron Sword"
description = "A plain blade."
id = "iron_sword"
"""


class ResourceExtraction(unittest.TestCase):
	def test_fields_of_a_known_resource_script(self):
		with tempfile.TemporaryDirectory() as tmp:
			root = Path(tmp)
			(root / "scripts/shared").mkdir(parents=True)
			(root / "scripts/shared/item_definition.gd").write_text("class_name ItemDefinition\nextends Resource\n", encoding="utf-8")
			t = X.Template()
			X.extract_tres("data/items/sword.tres", RESOURCE, t, root, {})
		self.assertEqual(sorted(t.entries), [("item", "Iron Sword"), ("item_desc", "A plain blade.")])


class TemplateBuild(unittest.TestCase):
	def make_root(self, tmp: str) -> Path:
		root = Path(tmp)
		(root / "scripts/client").mkdir(parents=True)
		(root / "scenes/ui").mkdir(parents=True)
		(root / "tools/i18n").mkdir(parents=True)
		(root / "scripts/client/b.gd").write_text('x = L10n.t("Zeta")\ny = L10n.t("Alpha", &"z")\n', encoding="utf-8")
		(root / "scripts/client/a.gd").write_text('x = L10n.t("Beta")\n', encoding="utf-8")
		(root / "scenes/ui/in.tscn").write_text(SCENE, encoding="utf-8")
		(root / "scenes/ui/out.tscn").write_text(SCENE.replace("Choose your realm", "Not in the scope"), encoding="utf-8")
		(root / "tools/i18n/l10n_scope.txt").write_text("# comment\nscenes/ui/in.tscn  # trailing\n", encoding="utf-8")
		return root

	def test_scenes_outside_the_scope_stay_out_and_the_order_is_deterministic(self):
		with tempfile.TemporaryDirectory() as tmp:
			root = self.make_root(tmp)
			first = X.format_template(X.build_template(root))
			second = X.format_template(X.build_template(root))
		self.assertEqual(first, second)
		self.assertIn('msgid "Choose your realm"', first)
		self.assertNotIn("Not in the scope", first)
		order = [line for line in first.split("\n") if line.startswith("#: ")]
		self.assertEqual(order, sorted(order), "entries are sorted by the file of their first reference")
		self.assertNotRegex(first, r"#: \S+:\d+", "no line numbers in the references")

	def test_the_template_parses_back_to_the_same_entries(self):
		with tempfile.TemporaryDirectory() as tmp:
			template = X.build_template(self.make_root(tmp))
		text = X.format_template(template)
		parsed = P.parse(text)
		self.assertEqual({e.key for e in parsed.live()}, set(template.entries))
		self.assertEqual(X.format_template(template), text)

	def test_check_reports_an_outdated_template(self):
		with tempfile.TemporaryDirectory() as tmp:
			root = self.make_root(tmp)
			(root / "locale").mkdir()
			self.assertEqual(X.main(["--root", str(root)]), 0)
			self.assertEqual(X.main(["--root", str(root), "--check"]), 0)
			(root / "scripts/client/a.gd").write_text('x = L10n.t("Beta changed")\n', encoding="utf-8")
			self.assertEqual(X.main(["--root", str(root), "--check"]), 1)


class PoFiles(unittest.TestCase):
	def test_quote_and_unquote_round_trip(self):
		for text in ["plain", 'say "hi"', "back\\slash", "tab\tnew\nline", "ñandú ¿qué?", ""]:
			self.assertEqual(P.unquote(P.quote(text)), text)

	def test_unicode_escapes_are_refused_because_the_engine_does_not_read_them(self):
		with self.assertRaises(P.PoError):
			P.unquote('"caf\\u00e9"')

	def test_multiline_strings_are_split_after_each_break_and_read_back(self):
		lines = P.string_lines("msgid", "one\ntwo\n")
		self.assertEqual(lines, ['msgid ""', '"one\\n"', '"two\\n"'])
		po = P.parse("\n".join(['msgid ""', 'msgstr ""', '"Plural-Forms: nplurals=2; plural=(n != 1);\\n"', ""] + lines + ['msgstr ""', ""]))
		self.assertEqual(po.live()[0].msgid, "one\ntwo\n")

	def test_entries_round_trip_with_comments_context_and_plurals(self):
		text = (
			"# File comment.\n\n"
			'msgid ""\nmsgstr ""\n"Language: es\\n"\n"Plural-Forms: nplurals=2; plural=(n != 1);\\n"\n\n'
			"# own comment\n#. TRANSLATORS: hint\n#: scripts/client/a.gd\n#, fuzzy\n"
			'msgctxt "ctx"\nmsgid "One"\nmsgstr "Uno"\n\n'
			'msgid "{n} day"\nmsgid_plural "{n} days"\nmsgstr[0] "{n} dia"\nmsgstr[1] "{n} dias"\n\n'
			'#~ msgid "Gone"\n#~ msgstr "Ido"\n'
		)
		po = P.parse(text)
		self.assertEqual(po.leading, ["# File comment."])
		first, second = po.live()
		self.assertEqual((first.ctx, first.translator, first.extracted, first.refs, first.flags),
				("ctx", ["own comment"], ["TRANSLATORS: hint"], ["scripts/client/a.gd"], ["fuzzy"]))
		self.assertEqual(second.plural_strs, ["{n} dia", "{n} dias"])
		self.assertEqual([e.msgid for e in po.obsolete_entries()], ["Gone"])
		again = P.parse(P.format_file(po))
		self.assertEqual(P.format_file(again), P.format_file(po))


def make_catalogs(template_entries: str, po_entries: str) -> tuple[P.PoFile, P.PoFile]:
	template = P.parse('msgid ""\nmsgstr ""\n"Plural-Forms: nplurals=2; plural=(n != 1);\\n"\n\n' + template_entries)
	catalog = P.parse('msgid ""\nmsgstr ""\n"Language: es\\n"\n"Plural-Forms: nplurals=2; plural=(n != 1);\\n"\n\n' + po_entries)
	return template, catalog


class CatalogMerge(unittest.TestCase):
	def test_update_adds_new_entries_empty_and_moves_removed_ones_to_the_end(self):
		template, catalog = make_catalogs(
			'#: scripts/client/a.gd\nmsgid "New"\nmsgstr ""\n\n#: scripts/client/a.gd\nmsgid "Kept"\nmsgstr ""\n',
			'# own\n#: old/path.gd\nmsgid "Kept"\nmsgstr "Conservada"\n\nmsgid "Removed"\nmsgstr "Quitada"\n',
		)
		merged = LP.merge(template, catalog)
		live = merged.live()
		self.assertEqual([e.msgid for e in live], ["New", "Kept"], "the order of the template")
		self.assertEqual((live[0].msgstr, live[1].msgstr), ("", "Conservada"))
		self.assertEqual(live[1].translator, ["own"], "the translator's comments are kept")
		self.assertEqual(live[1].refs, ["scripts/client/a.gd"], "references come from the template")
		self.assertEqual([e.msgid for e in merged.obsolete_entries()], ["Removed"])
		text = P.format_file(merged)
		self.assertIn('#~ msgid "Removed"', text)
		self.assertEqual(P.format_file(LP.merge(template, P.parse(text))), text, "update twice changes nothing")

	def test_update_gives_plural_entries_the_forms_of_the_header(self):
		template, catalog = make_catalogs('msgid "{n} day"\nmsgid_plural "{n} days"\nmsgstr[0] ""\nmsgstr[1] ""\n', "")
		self.assertEqual(LP.merge(template, catalog).live()[0].plural_strs, ["", ""])


class CatalogCheck(unittest.TestCase):
	def problems(self, template_entries: str, po_entries: str) -> list[str]:
		template, catalog = make_catalogs(template_entries, po_entries)
		return LP.check_catalog(template, catalog, "es.po")

	def test_a_complete_catalog_passes(self):
		self.assertEqual(self.problems('msgid "Hello {name}"\nmsgstr ""\n', 'msgid "Hello {name}"\nmsgstr "Hola {name}"\n'), [])

	def test_empty_fuzzy_missing_extra_and_obsolete_entries_fail(self):
		found = self.problems(
			'msgid "A"\nmsgstr ""\n\nmsgid "B"\nmsgstr ""\n\nmsgid "C"\nmsgstr ""\n',
			'msgid "A"\nmsgstr ""\n\n#, fuzzy\nmsgid "B"\nmsgstr "be"\n\nmsgid "Extra"\nmsgstr "x"\n\n#~ msgid "Old"\n#~ msgstr "viejo"\n',
		)
		text = "\n".join(found)
		for fragment in ("'A' is empty", "'B' is fuzzy", "'Extra' is not in the template", "'C' is missing", "obsolete entry 'Old'"):
			self.assertIn(fragment, text)

	def test_placeholders_and_bbcode_must_match(self):
		self.assertTrue(self.problems('msgid "Free {free} of {total}"\nmsgstr ""\n', 'msgid "Free {free} of {total}"\nmsgstr "Libres {libres} de {total}"\n'))
		self.assertTrue(self.problems('msgid "%d FPS"\nmsgstr ""\n', 'msgid "%d FPS"\nmsgstr "FPS"\n'))
		self.assertTrue(self.problems('msgid "[b]Bold[/b]"\nmsgstr ""\n', 'msgid "[b]Bold[/b]"\nmsgstr "Negrita"\n'))
		self.assertEqual(self.problems('msgid "[b]Bold[/b] {x}"\nmsgstr ""\n', 'msgid "[b]Bold[/b] {x}"\nmsgstr "{x} [b]Negrita[/b]"\n'), [])

	def test_the_number_of_plural_forms_must_match_the_header(self):
		found = self.problems(
			'msgid "{n} day"\nmsgid_plural "{n} days"\nmsgstr[0] ""\nmsgstr[1] ""\n',
			'msgid "{n} day"\nmsgid_plural "{n} days"\nmsgstr[0] "{n} dia"\n',
		)
		self.assertTrue(any("plural forms" in p for p in found))

	def test_msgids_that_look_spanish_are_found_unless_allowed(self):
		for spanish in ("Elige tu reino", "Dirección", "Salir", "Para el servidor", "¿Seguro?"):
			self.assertTrue(LP.looks_spanish(spanish), spanish)
		for english in ("Restore tab", "No limit", "Pick a realm to enter", "Vardheim", "{count} players", "Dexterity 5 points"):
			self.assertFalse(LP.looks_spanish(english), english)
		self.assertFalse(LP.looks_spanish("Vado Gris"))



# ---------------------------------------------------------------------------------------------
# l10n_scan.py, l10n_migrate.py and l10n_rewrite_tests.py (docs/localization.md sections 10.3 to 10.5)
# ---------------------------------------------------------------------------------------------

import contextlib  # noqa: E402
import io  # noqa: E402
import subprocess  # noqa: E402

import l10n_migrate as M  # noqa: E402
import l10n_rewrite_tests as RT  # noqa: E402
import l10n_scan as S  # noqa: E402


def scan(text: str, ref: str = "scripts/client/x.gd", migrated: bool = True) -> list[str]:
	return S.scan_gd(ref, text, migrated)


class ScanRules(unittest.TestCase):
	def assertFlags(self, code: str, fragment: str) -> None:
		found = scan(code)
		self.assertTrue(any(fragment in line for line in found), f"{fragment!r} not in {found}")

	def assertClean(self, code: str) -> None:
		self.assertEqual(scan(code), [])

	def test_a_literal_that_looks_like_text_is_found(self):
		self.assertFlags('func f():\n\tvar a = "Elige tu reino"\n', "unmarked text 'Elige tu reino'")
		self.assertFlags('func f():\n\tvar a = "Salir"\n', "unmarked text 'Salir'")
		self.assertFlags('func f():\n\tvar a = "ñandú"\n', "unmarked text")
		self.assertFlags('func f():\n\tvar a := "two words"\n', "unmarked text")

	def test_marked_text_is_clean(self):
		self.assertClean('func f():\n\tvar a = L10n.t("Pick a realm")\n\tL10n.bind(b, "Quit", &"menu")\n')
		self.assertClean('const NAMES: Dictionary = {  # l10n ctx=tab\n\t1: "Graphics Tab",\n}\n')
		self.assertClean('func f():\n\tvar a = "Hola mundo"  # l10n-ignore: a test word\n')

	def test_what_is_not_text(self):
		self.assertClean('func f():\n\tprint("Servidor escuchando en el puerto")\n\tpush_error("Algo ha fallado")\n\tassert(a, "Mensaje largo")\n')
		self.assertClean('func f():\n\tvar a = &"Some Name"\n\tvar b = ^"Some/Path"\n\tvar c = "res://scenes/ui/title.tscn"\n')
		self.assertClean('func f():\n\tvar d = {"Some key": 1, "Otra Clave": 2}\n\tmatch x:\n\t\t"Una opcion":\n\t\t\tpass\n')
		self.assertClean('func f():\n\tif x == "Una opcion" or "Otra opcion" != y:\n\t\tpass\n\tif x in ["Una opcion", "Otra"]:\n\t\tpass\n')
		self.assertClean('func f():\n\tnode.connect("Some signal", g)\n\tget_node("Panel/Label")\n\tnode.name = "Titulo"\n')
		self.assertClean('func f():\n\tvar a = d["Clave Larga"]\n\tvar b = get_theme_color("Font Color", "Label")\n')
		self.assertClean('@export_group("Some Group")\nvar x = 1\nconst A = "snake_case_id"\nconst B = "ClassName"\n')
		self.assertClean('func f():\n\tvar pattern = "\\\\[a-z\\\\] and more"\n\tvar fmt = "%s · %d"\n')

	def test_a_text_sink_fed_by_a_literal_is_found_even_if_short(self):
		self.assertFlags('func f():\n\tlabel.text = "OK"\n', ".text is fed by the unmarked text 'OK'")
		self.assertFlags('func f():\n\tlabel.tooltip_text = "x" + name\n', ".tooltip_text is fed")
		self.assertFlags('func f():\n\tlabel.text = "%d pts" % n\n', "unmarked text")
		self.assertFlags('func f():\n\toption.add_item("si")\n', "add_item( is fed")
		self.assertFlags('func f():\n\ttabs.set_tab_title(0, "a")\n', "set_tab_title( is fed")
		self.assertFlags('func f():\n\tUIFonts.draw_text(self, font, pos, "N", 12)\n', "draw_text( is fed")
		self.assertFlags('func f():\n\tadd_row(box, "mail", edit)\n', "add_row( is fed")
		self.assertClean('func f():\n\tlabel.text = ""\n\tlabel.text = "%d" % n\n\tlabel.text = L10n.t("OK")\n\tdraw_text(1, "x")\n')

	def test_a_sink_fed_by_a_constant_needs_the_constant_marked(self):
		self.assertFlags('const T: String = "OK"\nfunc f():\n\tlabel.text = T\n', "unmarked constant T")
		self.assertClean('const T: String = "OK"  # l10n-ignore: a symbol\nfunc f():\n\tlabel.text = T\n')
		self.assertClean('const T: String = "OK"  # l10n\nfunc f():\n\tlabel.text = L10n.t(T)\n')
		self.assertFlags('const T: String = "OK"  # l10n\nfunc f():\n\tlabel.text = T\n', "without L10n.t")

	def test_an_ignore_needs_a_reason_and_the_sinks_without_a_dot_are_found(self):
		self.assertFlags('func f():\n\tvar a: String = "Hola mundo"  # l10n-ignore\n', "needs a reason")
		self.assertFlags('func f():\n\tvar a: String = "Hola mundo"  # l10n-ignore:\n', "needs a reason")
		self.assertFlags('func f():\n\tvar a: String = "Hola mundo"  # l10n-ignore:   \n', "needs a reason")
		self.assertFlags('func f():\n\ttooltip_text = "ok"\n', "tooltip_text is fed")
		self.assertFlags('func f():\n\tif x: text = "ok"\n', ".text is fed")
		self.assertFlags('func f():\n\t_status.set_text("ok")\n', "set_text( is fed")
		self.assertFlags('func f():\n\t_status.text = L10n.mark("Hello world")\n', "without L10n.t")
		self.assertFlags('func f():\n\t_status.text = &"Hello world"\n', ".text is fed")
		self.assertClean('func f():\n\tvar text: String = ""\n\ttext = L10n.t("OK")\n\t_status.text = L10n.t(L10n.mark("Hello world"))\n')
		self.assertClean('func f():\n\tvar a: String = "Hola mundo"  # l10n-ignore: a test word\n\tsomething.set_text(L10n.t("OK"))\n')

	def test_a_table_of_short_capitals_is_found(self):
		self.assertFlags('const C: Array[String] = ["N", "NE", "E", "SE"]\n', "short capitals")
		self.assertClean('const C: Array[String] = ["N", "NE", "E", "SE"]  # l10n ctx=compass\n')
		self.assertClean('const C: Array[String] = ["N", "NE", "E", "SE"]  # l10n-ignore: ids\n')

	def test_a_bare_draw_string_is_an_error_only_in_a_migrated_file(self):
		self.assertFlags('func _draw():\n\tdraw_string(font, pos, L10n.t("Hi"))\n', "draw_string in a migrated file")
		self.assertEqual(scan('func _draw():\n\tdraw_string(font, pos, L10n.t("Hi"))\n', migrated=False), [])

	def test_the_unqualified_calls_of_l10n_gd_count_as_marking(self):
		code = 'static func f() -> String:\n\treturn tf("{hours} h {minutes} min", {}, DURATION_CTX)\n'
		self.assertEqual(scan(code, ref=X.L10N_FILE), [])

	def test_tscn_texts_must_be_in_the_template(self):
		template = P.parse('msgid ""\nmsgstr ""\n\nmsgid "Choose your realm"\nmsgstr ""\n')
		found = S.scan_tscn("scenes/ui/x.tscn", SCENE, template)
		self.assertTrue(any("'Tip'" in line and "missing" in line for line in found), found)
		self.assertFalse(any("Choose your realm" in line for line in found))
		odd = '[gd_scene format=3]\n\n[node name="R" type="Control"]\n\n[node name="P" type="Panel" parent="."]\ntooltip_text = "Hello there"\n'
		self.assertTrue(any("does not read" in line for line in S.scan_tscn("scenes/x.tscn", odd, None)))

	def test_report_lists_files_outside_the_scope_and_check_uses_the_scope(self):
		with tempfile.TemporaryDirectory() as tmp:
			root = Path(tmp)
			(root / "scripts/client").mkdir(parents=True)
			(root / "tools/i18n").mkdir(parents=True)
			(root / "scripts/client/in.gd").write_text('var a = L10n.t("Fine")\n', encoding="utf-8")
			(root / "scripts/client/out.gd").write_text('var a = "Texto sin marcar"\n', encoding="utf-8")
			(root / "tools/i18n/l10n_scope.txt").write_text("scripts/client/in.gd\n", encoding="utf-8")
			with contextlib.redirect_stdout(io.StringIO()):
				self.assertEqual(S.main(["--root", str(root), "--check"]), 0)
			with contextlib.redirect_stderr(io.StringIO()):
				self.assertEqual(S.main(["--root", str(root), "--check", "scripts/client/out.gd"]), 1)
			out = io.StringIO()
			with contextlib.redirect_stdout(out):
				self.assertEqual(S.main(["--root", str(root), "--report", "scripts/client/*.gd"]), 0)
			self.assertIn("scripts/client/out.gd:1: unmarked text 'Texto sin marcar'", out.getvalue())


TITLE_GD = """class_name Title
extends Control

const TEXT_ONLINE: String = "En línea · %s"
const TEXT_QUIT: String = "Salir"
const TEXT_NAME: String = "Eldmark"
var _button: Button
var _check: CheckBox

func _init() -> void:
	_button = make_button("Entrar", 200.0)  # the enter button
	_check.text = "Recordar correo"
	_check.tooltip_text = "Solo el correo"
	label.text = TEXT_ONLINE % world
	quit.text = TEXT_QUIT
	title.text = TEXT_NAME
	var greeting := "Hola, " + name
	print("En línea: no se traduce")
"""

SCENE_ES = SCENE.replace("Choose your realm", "Elige tu reino").replace("Tip", "Pista").replace('text = "Off"', 'text = "Desactivadas"')

PO_HEAD = 'msgid ""\nmsgstr ""\n"Language: es\\n"\n"Plural-Forms: nplurals=2; plural=(n != 1);\\n"\n\n'


def git(root: Path, *args: str) -> None:
	subprocess.run(["git", "-C", str(root), *args], check=True, capture_output=True)


def segments_for(root: Path, ref: str, english: dict[str, str], treat: dict[str, str] | None = None,
		ignore: dict[str, str] | None = None) -> list[dict]:
	"""The extracted segments with the English texts of [english] filled in."""
	segments = M.extract_gd(root, ref) if ref.endswith(".gd") else M.extract_scene(root, ref)
	for seg in segments:
		if seg["es"] in english:
			seg["en"] = english[seg["es"]]
		elif seg["kind"] == "scene":
			seg["en"] = seg["es"]  # texts the test does not care about stay as they are
		if treat and seg["es"] in treat:
			seg["treat"] = treat[seg["es"]]
		if ignore and seg["es"] in ignore:
			seg["treat"] = "ignore"
			seg["reason"] = ignore[seg["es"]]
	return segments


class MigrationProject(unittest.TestCase):
	"""A throwaway repository with one script, one scene and an empty catalog, committed as the base."""

	def setUp(self):
		self._tmp = tempfile.TemporaryDirectory()
		self.root = Path(self._tmp.name)
		for sub in ("scripts/client", "scenes/ui", "tools/i18n", "locale", "data/items", "scripts/shared"):
			(self.root / sub).mkdir(parents=True)
		self.write("scripts/client/title.gd", TITLE_GD)
		self.write("scripts/client/ui_scene.gd", "extends Control\n\nfunc _ready() -> void:\n\tL10n.bind_scene(self)\n")
		self.write("scenes/ui/menu.tscn", SCENE_ES.replace('[node name="Root" type="Control"]',
				'[ext_resource type="Script" path="res://scripts/client/ui_scene.gd" id="1_s"]\n\n[node name="Root" type="Control"]\nscript = ExtResource("1_s")'))
		self.write("scripts/shared/item_definition.gd", "class_name ItemDefinition\nextends Resource\n")
		self.write("data/items/sword.tres", RESOURCE.replace("Iron Sword", "Espada de hierro").replace("A plain blade.", "Una hoja sencilla."))
		self.write("tools/i18n/l10n_scope.txt", "scripts/client/title.gd\n")
		self.write("locale/es.po", PO_HEAD)
		self.write("locale/eldmark.pot", PO_HEAD.replace("Language: es", "Language: "))
		git(self.root, "init", "-q", "-b", "base")
		git(self.root, "config", "user.email", "t@example.org")
		git(self.root, "config", "user.name", "t")
		git(self.root, "add", "-A")
		git(self.root, "commit", "-q", "-m", "base")

	def tearDown(self):
		self._tmp.cleanup()

	def write(self, ref: str, text: str) -> None:
		path = self.root / ref
		path.parent.mkdir(parents=True, exist_ok=True)
		with open(path, "w", encoding="utf-8", newline="\n") as handle:
			handle.write(text)

	def read(self, ref: str) -> str:
		return (self.root / ref).read_text(encoding="utf-8")

	def run_tool(self, argv: list[str]) -> tuple[int, str, str]:
		out, err = io.StringIO(), io.StringIO()
		with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
			code = M.main(["--root", str(self.root)] + argv)
		return code, out.getvalue(), err.getvalue()

	def apply_segments(self, segments: list[dict], name: str = "segments.json") -> tuple[int, str, str]:
		seg_file = self.root / name
		seg_file.write_text(json.dumps({"segments": segments}, ensure_ascii=False), encoding="utf-8")
		result = self.run_tool(["apply", str(seg_file)])
		seg_file.unlink()
		return result

	def migrate_title(self) -> None:
		english = {
			"En línea · %s": "Online · %s", "Salir": "Quit", "Entrar": "Enter", "Recordar correo": "Remember email",
			"Solo el correo": "Only the email",
		}
		segments = segments_for(self.root, "scripts/client/title.gd", english, ignore={"Eldmark": "the game name"})
		code, _, err = self.apply_segments(segments)
		self.assertEqual(code, 0, err)

	def verify(self, *extra: str) -> tuple[int, str, str]:
		return self.run_tool(["verify", "--base", "base", *extra])


class MigrateExtractAndApply(MigrationProject):
	def test_extract_proposes_a_treatment_for_every_candidate(self):
		segments = M.extract_gd(self.root, "scripts/client/title.gd")
		treat = {seg["es"]: seg["treat"] for seg in segments}
		self.assertEqual(treat["En línea · %s"], "const")
		self.assertEqual(treat["Entrar"], "t")
		self.assertEqual(treat["Recordar correo"], "bind")
		self.assertEqual(treat["Solo el correo"], "bind")
		self.assertEqual(treat["Hola, "], "manual")
		self.assertNotIn("En línea: no se traduce", treat, "a log text is not interface text")

	def test_apply_rewrites_the_code_and_adds_the_pairs_to_the_catalog(self):
		self.migrate_title()
		code = self.read("scripts/client/title.gd")
		self.assertIn('const TEXT_ONLINE: String = "Online · %s"  # l10n', code)
		self.assertIn('const TEXT_NAME: String = "Eldmark"  # l10n-ignore: the game name', code)
		self.assertIn('make_button(L10n.t("Enter"), 200.0)  # the enter button', code)
		self.assertIn('L10n.bind(_check, "Remember email")', code)
		self.assertIn('L10n.bind(_check, "Only the email", &"", &"tooltip_text")', code)
		self.assertIn("label.text = L10n.t(TEXT_ONLINE) % world", code)
		self.assertIn("quit.text = L10n.t(TEXT_QUIT)", code)
		self.assertIn("title.text = TEXT_NAME", code, "an ignored constant is read as it is")
		self.assertIn('"Hola, " + name', code, "manual segments are left alone")
		catalog = P.parse(self.read("locale/es.po")).by_key()
		self.assertEqual(catalog[("", "Online · %s")].msgstr, "En línea · %s")
		self.assertEqual(catalog[("", "Enter")].msgstr, "Entrar")
		template = P.parse(self.read("locale/eldmark.pot")).by_key()
		self.assertIn(("", "Remember email"), template)
		self.assertEqual(LP.check_catalog(P.parse(self.read("locale/eldmark.pot")), P.parse(self.read("locale/es.po")), "es.po"), [])

	def test_extract_under_build_keeps_godot_from_reading_the_folder(self):
		code, _, err = self.run_tool(["extract", "--files", "scripts/client/title.gd", "--out", str(self.root / "build/l10n/segments.json")])
		self.assertEqual(code, 0, err)
		self.assertTrue((self.root / "build/.gdignore").is_file())

	def test_apply_refuses_two_spanish_texts_for_one_english_text_and_writes_nothing(self):
		segments = segments_for(self.root, "scripts/client/title.gd", {"Salir": "Leave", "Entrar": "Leave"},
				ignore={"Eldmark": "name"})
		before = self.read("scripts/client/title.gd")
		code, _, err = self.apply_segments(segments)
		self.assertEqual(code, 1)
		self.assertIn("would stand for both", err)
		self.assertEqual(self.read("scripts/client/title.gd"), before)

	def test_apply_refuses_english_that_looks_spanish_or_changes_the_placeholders(self):
		segments = segments_for(self.root, "scripts/client/title.gd", {"Salir": "Salir al menú", "En línea · %s": "Online"})
		_, _, err = self.apply_segments(segments)
		self.assertIn("looks Spanish", err)
		self.assertIn("different placeholders", err)

	def test_apply_refuses_a_file_that_changed_after_the_extraction(self):
		segments = segments_for(self.root, "scripts/client/title.gd", {"Salir": "Quit"})
		self.write("scripts/client/title.gd", "# new line\n" + TITLE_GD)
		_, _, err = self.apply_segments(segments)
		self.assertIn("changed since the extraction", err)

	def test_a_table_constant_cannot_use_the_const_treatment(self):
		self.write("scripts/client/table.gd", 'const NAMES: Dictionary = {1: "Gráficos"}\n')
		segments = segments_for(self.root, "scripts/client/table.gd", {"Gráficos": "Graphics"}, treat={"Gráficos": "const"})
		_, _, err = self.apply_segments(segments)
		self.assertIn("const needs", err)

	def test_scene_and_resource_texts_are_rewritten_with_their_context(self):
		scene = segments_for(self.root, "scenes/ui/menu.tscn", {"Elige tu reino": "Choose your realm", "Pista": "Tip",
				"Desactivadas": "Off"})
		for seg in scene:
			if seg["es"] == "Desactivadas":
				seg["ctx"] = "shadows"
		resource = segments_for(self.root, "data/items/sword.tres", {"Espada de hierro": "Iron Sword", "Una hoja sencilla.": "A plain blade."})
		code, _, err = self.apply_segments(scene + resource)
		self.assertEqual(code, 0, err)
		self.assertIn('text = "Choose your realm"', self.read("scenes/ui/menu.tscn"))
		self.assertIn('metadata/l10n_ctx = "shadows"', self.read("scenes/ui/menu.tscn"))
		self.assertIn('display_name = "Iron Sword"', self.read("data/items/sword.tres"))
		catalog = P.parse(self.read("locale/es.po")).by_key()
		self.assertEqual(catalog[("shadows", "Off")].msgstr, "Desactivadas")
		self.assertEqual(catalog[("item", "Iron Sword")].msgstr, "Espada de hierro")


class MigrateVerify(MigrationProject):
	def setUp(self):
		super().setUp()
		self.migrate_title()

	def test_verify_passes_on_the_mechanical_change(self):
		code, out, err = self.verify()
		self.assertEqual(code, 0, err)
		self.assertIn("scripts/client/title.gd: only allowed changes", out)
		self.assertIn("verify OK", out)

	def test_verify_passes_on_scenes_and_resources_too(self):
		scene = segments_for(self.root, "scenes/ui/menu.tscn", {"Elige tu reino": "Choose your realm", "Pista": "Tip", "Desactivadas": "Off"})
		for seg in scene:
			if seg["es"] == "Desactivadas":
				seg["ctx"] = "shadows"
		resource = segments_for(self.root, "data/items/sword.tres", {"Espada de hierro": "Iron Sword", "Una hoja sencilla.": "A plain blade."})
		self.assertEqual(self.apply_segments(scene + resource, "segments2.json")[0], 0)
		code, out, err = self.verify()
		self.assertEqual(code, 0, err)
		self.assertIn("scenes/ui/menu.tscn: only allowed changes (4 text)", out)

	def test_verify_proves_a_second_pass_over_a_file_that_already_has_l10n_calls_and_comments(self):
		git(self.root, "add", "-A")
		git(self.root, "commit", "-q", "-m", "first")
		hand = self.read("scripts/client/title.gd") + (
				'\nfunc _later() -> void:\n\t# TRANSLATORS: the button that goes back\n'
				'\tvar world_name: String = "Eld"  # l10n-ignore: a world id\n'
				'\tlabel.text = L10n.raw(world_name)\n\tlabel.text = L10n.tf("{a}", {})\n\tL10n.bind(_check, _key)\n'
				'\t_back = make_button("Volver")\n')
		self.write("scripts/client/title.gd", hand)
		git(self.root, "add", "-A")
		git(self.root, "commit", "-q", "-m", "hand")
		segments = segments_for(self.root, "scripts/client/title.gd", {"Volver": "Back"})
		code, _, err = self.apply_segments([seg for seg in segments if seg["es"] == "Volver"])
		self.assertEqual(code, 0, err)
		code, out, err = self.run_tool(["verify", "--base", "HEAD"])
		self.assertEqual(code, 0, err)
		self.assertIn("only allowed changes", out)
		self.write("scripts/client/title.gd", self.read("scripts/client/title.gd").replace("L10n.raw(world_name)", "L10n.raw(other)"))
		code, _, err = self.run_tool(["verify", "--base", "HEAD"])
		self.assertEqual(code, 1, "a changed untouched L10n call is still a difference")

	def test_verify_rejects_a_doctored_change_to_the_code(self):
		for old, new, why in (
			('make_button(L10n.t("Enter"), 200.0)', 'make_button(L10n.t("Enter"), 300.0)', "a number changed"),
			("quit.text = L10n.t(TEXT_QUIT)", "quit.text = L10n.t(TEXT_QUIT)\n\tquit.disabled = true", "a statement was added"),
			('L10n.bind(_check, "Only the email", &"", &"tooltip_text")', 'L10n.bind(_check, "Only the email", &"", &"placeholder_text")', "another property"),
			("label.text = L10n.t(TEXT_ONLINE) % world", "label.text = L10n.t(TEXT_ONLINE) % other", "another value"),
			("# the enter button", "# the exit button", "a comment changed"),
			("quit.text = L10n.t(TEXT_QUIT)", 'quit.text = L10n.t(TEXT_QUIT, &"other")', "a constant wrapped with another context"),
			("quit.text = L10n.t(TEXT_QUIT)", "quit.text = TEXT_QUIT", "a marked constant read without L10n.t"),
			("quit.text = L10n.t(TEXT_QUIT)", "quit.text = L10n.t(_check.text.strip_edges())", "L10n.t around an expression"),
		):
			with self.subTest(why):
				original = self.read("scripts/client/title.gd")
				self.assertIn(old, original)
				self.write("scripts/client/title.gd", original.replace(old, new))
				code, _, err = self.verify()
				self.write("scripts/client/title.gd", original)
				self.assertEqual(code, 1, why)
				self.assertIn("verify FAILED", err)

	def test_verify_rejects_a_scope_file_that_loses_lines(self):
		self.write("tools/i18n/l10n_scope.txt", "scripts/client/title.gd\nscripts/client/other.gd\n")
		git(self.root, "add", "-A")
		git(self.root, "commit", "-q", "-m", "scope")
		self.write("tools/i18n/l10n_scope.txt", "scripts/client/title.gd\n")
		code, _, err = self.run_tool(["verify", "--base", "HEAD"])
		self.assertEqual(code, 1)
		self.assertIn("only adds files to the scope", err)

	def test_verify_rejects_a_catalog_that_rewrites_an_existing_entry(self):
		git(self.root, "add", "-A")
		git(self.root, "commit", "-q", "-m", "mechanical")
		original = self.read("locale/es.po")
		self.write("locale/es.po", original.replace('msgstr "Entrar"', 'msgstr "Acceder"'))
		code, _, err = self.run_tool(["verify", "--base", "HEAD"])
		self.assertEqual(code, 1)
		self.assertIn("changed or went away", err)

	def test_verify_rejects_a_text_whose_entry_is_not_the_old_text(self):
		self.write("locale/es.po", self.read("locale/es.po").replace('msgstr "Entrar"', 'msgstr "Acceder"'))
		code, _, err = self.verify()
		self.assertEqual(code, 1)
		self.assertIn("not an allowed change", err)
		self.assertIn("Entrar", err)

	def test_verify_rejects_english_that_has_no_catalog_entry(self):
		self.write("scripts/client/title.gd", self.read("scripts/client/title.gd").replace('L10n.t("Enter")', 'L10n.t("Come in")'))
		code, _, err = self.verify()
		self.assertEqual(code, 1)
		self.assertIn("has no plain entry in locale/es.po", err)

	def test_verify_rejects_files_that_are_not_migrated_sources(self):
		self.write("tests/test_x.gd", "extends TestCase\n")
		self.write("scripts/client/new.gd", "extends Node\n")
		code, _, err = self.verify()
		self.assertEqual(code, 1)
		self.assertIn("tests/test_x.gd: a mechanical commit may not touch this file", err)
		self.assertIn("scripts/client/new.gd: the file was added", err)
		code, _, _ = self.verify("--allow", "tests/*", "--allow", "scripts/client/new.gd")
		self.assertEqual(code, 0, "files named by --allow are covered by something else")

	def test_verify_rejects_a_scene_property_that_is_not_text_or_a_missing_bind_scene(self):
		scene = segments_for(self.root, "scenes/ui/menu.tscn", {"Elige tu reino": "Choose your realm"})
		self.assertEqual(self.apply_segments(scene, "segments2.json")[0], 0)
		original = self.read("scenes/ui/menu.tscn")
		self.write("scenes/ui/menu.tscn", original.replace('[node name="Multi" type="Label" parent="."]', '[node name="Multi" type="Label" parent="."]\nvisible = false'))
		code, _, err = self.verify()
		self.assertEqual(code, 1)
		self.assertIn("the property visible changed", err)
		self.write("scenes/ui/menu.tscn", original)
		self.write("scripts/client/ui_scene.gd", "extends Control\n")
		code, _, err = self.verify()
		self.assertEqual(code, 1)
		self.assertIn("bind_scene", err)

	def test_verify_works_between_two_commits(self):
		git(self.root, "add", "-A")
		git(self.root, "commit", "-q", "-m", "mechanical")
		code, _, err = self.verify("--head", "HEAD")
		self.assertEqual(code, 0, err)


class RewriteTests(unittest.TestCase):
	def rewriter(self) -> RT.Rewriter:
		return RT.Rewriter(P.parse(PO_HEAD
				+ 'msgid "Settings"\nmsgstr "Ajustes"\n\nmsgid "Free slots: {free} of {total}"\nmsgstr "Huecos libres: {free} de {total}"\n\n'
				+ 'msgid "Online · %s"\nmsgstr "En línea · %s"\n\nmsgctxt "shadows"\nmsgid "Off"\nmsgstr "Desactivadas"\n\n'
				+ 'msgctxt "skin"\nmsgid "Light"\nmsgstr "Clara"\n\nmsgctxt "attack"\nmsgid "Bright"\nmsgstr "Clara"\n'))

	def rewrite(self, code: str) -> tuple[str, int, list[str]]:
		return RT.rewrite_text("tests/test_x.gd", code, self.rewriter())

	def test_exact_texts_in_assertions_become_english_and_the_message_is_left_alone(self):
		new, count, notes = self.rewrite('func t():\n\tassert_eq(menu.window_title, "Ajustes", "Ajustes en la ventana")\n\tassert_true(x.contains("Ajustes"))\n')
		self.assertEqual(count, 2)
		self.assertIn('assert_eq(menu.window_title, "Settings", "Ajustes en la ventana")', new)
		self.assertIn('x.contains("Settings")', new)

	def test_templates_with_placeholders_are_filled_with_the_same_values(self):
		new, count, _ = self.rewrite('func t():\n\tassert_eq(a.text, "Huecos libres: 2 de 3")\n\tassert_eq(b.text, "En línea · Eld")\n')
		self.assertEqual(count, 2)
		self.assertIn('"Free slots: 2 of 3"', new)
		self.assertIn('"Online · Eld"', new)

	def test_spanish_used_as_data_and_non_assertions_are_untouched(self):
		code = 'func t():\n\tvar name := "Ajustes"\n\tassert_eq(character.name, "Álvaro")\n\tedit.text = "Ajustes"\n\tassert_eq(a, "Ñandú")\n'
		new, count, notes = self.rewrite(code)
		self.assertEqual((new, count), (code, 0))
		self.assertEqual(notes, [], "a single word with an accent is data, not a missing translation")

	def test_ambiguous_spanish_and_unknown_spanish_sentences_are_listed(self):
		new, count, notes = self.rewrite('func t():\n\tassert_eq(a.text, "Clara")\n\tassert_eq(b.text, "Elige tu reino ahora")\n')
		self.assertEqual(count, 0)
		self.assertEqual(len(notes), 2)
		self.assertTrue(any("stands for 2 English texts" in n for n in notes))
		self.assertTrue(any("looks Spanish and is not in locale/es.po" in n for n in notes))

	def test_names_separators_and_fragments_are_not_text(self):
		catalog = P.parse(PO_HEAD
				+ 'msgid "Quit"\nmsgstr "Salir"\n\nmsgid "Settings"\nmsgstr "Ajustes"\n\n'
				+ 'msgctxt "thousands_separator"\nmsgid ","\nmsgstr "."\n\nmsgctxt "decimal_separator"\nmsgid "."\nmsgstr ","\n\n'
				+ 'msgid "Gate {n} %"\nmsgstr "Puerta {n} %"\n\nmsgid "Weight: {w}"\nmsgstr "Peso: {w}"\n')
		code = ('func t():\n\tassert_not_null(menu.find_child("Salir", true, false))\n\tassert_true(menu.has_node("Ajustes"))\n'
				+ '\tassert_eq(button.name, "Salir")\n\tassert_true(text.ends_with("."))\n\tassert_true(text.contains(","))\n'
				+ '\tassert_eq(a.text, "Peso: Hierro más pesado")\n')
		new, count, notes = RT.rewrite_text("tests/test_x.gd", code, RT.Rewriter(catalog))
		self.assertEqual((new, count), (code, 0))
		self.assertEqual(len(notes), 1, notes)
		self.assertIn("only in part", notes[0])
		real, count, _ = RT.rewrite_text("tests/test_x.gd", 'func t():\n\tassert_eq(a.text, "Salir")\n\tassert_eq(b.text, "Peso: 12")\n', RT.Rewriter(catalog))
		self.assertEqual(count, 2)
		self.assertIn('"Quit"', real)
		self.assertIn('"Weight: 12"', real)

	def test_asserts_after_with_locale_es_are_left_in_spanish_until_the_next_function(self):
		code = ('func a():\n\tassert_eq(x.text, "Ajustes")\n\twith_locale("es")\n\tassert_eq(x.text, "Ajustes")\n'
				+ '\twith_locale("en")\n\tassert_eq(x.text, "Ajustes")\nfunc b():\n\twith_locale("es")\nfunc c():\n\tassert_eq(x.text, "Ajustes")\n')
		new, count, _ = self.rewrite(code)
		self.assertEqual(count, 3)
		self.assertEqual(new.count('"Settings"'), 3)
		self.assertEqual(new.count('"Ajustes"'), 1)

	def test_scope_keeps_the_texts_of_code_that_is_not_migrated(self):
		catalog = P.parse(PO_HEAD + '#: scripts/client/ui/a.gd\nmsgid "Settings"\nmsgstr "Ajustes"\n\n#: scripts/shared/b.gd\nmsgid "None"\nmsgstr "Ninguno"\n')
		code = 'func t():\n\tassert_eq(a.text, "Ajustes")\n\tassert_eq(b.text, "Ninguno")\n'
		new, count, _ = RT.rewrite_text("tests/test_x.gd", code, RT.Rewriter(catalog, ["scripts/client/ui/a.gd"]))
		self.assertEqual(count, 1)
		self.assertIn('"Settings"', new)
		self.assertIn('"Ninguno"', new)

	def test_the_command_line_rewrites_the_files_and_dry_run_does_not(self):
		with tempfile.TemporaryDirectory() as tmp:
			root = Path(tmp)
			(root / "locale").mkdir()
			(root / "tests").mkdir()
			with open(root / "locale/es.po", "w", encoding="utf-8", newline="\n") as handle:
				handle.write(PO_HEAD + 'msgid "Settings"\nmsgstr "Ajustes"\n')
			with open(root / "tests/test_x.gd", "w", encoding="utf-8", newline="\n") as handle:
				handle.write('func t():\n\tassert_eq(a, "Ajustes")\n')
			with contextlib.redirect_stdout(io.StringIO()):
				self.assertEqual(RT.main(["--root", str(root), "--dry-run", "tests/test_x.gd"]), 0)
				self.assertIn("Ajustes", (root / "tests/test_x.gd").read_text(encoding="utf-8"))
				self.assertEqual(RT.main(["--root", str(root), "tests/test_x.gd"]), 0)
			self.assertEqual((root / "tests/test_x.gd").read_text(encoding="utf-8"), 'func t():\n\tassert_eq(a, "Settings")\n')


if __name__ == "__main__":
	unittest.main()
