# i18n tools: translating comments without touching the code

These scripts move the project's comments (and the messages of the test assertions) from Spanish
to English. **A model never edits the code.** The text is extracted into plain segment files,
translated separately and injected back; a checker then proves that nothing but comments changed.
Python 3.14, standard library only.

## The segment format

```
@@ <id> <kind> <path>:<line>
~ optional context line (the next line of code), ignored when applying
the original text, without comment prefix or indentation
(the block ends at the next line that starts with "@@ ")
```

Kinds: `doc` (GDScript `##`), `comment`, `inline` (comment after code), `region`, `docstring`
(Python), `godoc` (Go doc comment: the first word must stay the identifier), `assert` (message
string of a test assertion), `label` (a string that only names a test case, see below), `gotest` (message literal of a Go test call, see below). Consecutive
full-line comments with the same indentation and prefix form one multi-line segment;
the translation may have a different number of lines.

## Messages of Go tests (`gotest`)

In `platform/**/*_test.go` the extractor also takes the string literals that a test passes as its
message: the format of `t.Errorf`, `t.Fatalf`, `t.Logf` and `t.Skipf`, and every literal argument of
`t.Error`, `t.Fatal`, `t.Log` and `t.Skip` (receivers `t`, `T`, `tb`, `b`, any name declared as
`*testing.T`/`B`/`TB`/`F`, so `h.t.Fatalf` and `h.T.Logf` count too). Helpers count as well: a function
or method whose `string` parameter is only ever passed on as a whole argument of those methods (or of
`fmt.Sprintf(param, ...)` inside one, or of another helper) is learned from the `_test.go` files of the
same directory, and the literals passed to that parameter by its callers are extracted
(`func (h *Harness) Logf(format string, ...)`, `func must(t *testing.T, ok bool, msg string)`).

What is **not** extracted: literals nested in other calls (`strings.Join(bad, "; ")`), arguments that
mix literals with identifiers, raw strings with line breaks, strings with no word of three letters,
and a `what`/`name` parameter that the helper also uses for something else. Production `.go` files
are never touched.

The rules for the translator (checked by `apply_translations.py`, same spirit as `assert`):

- the same format verbs (`%v`, `%d`, `%q`, `%w`, `%5.1f`, `%[1]d`, `%%`...) in the same order;
- one line, no unescaped `"` (write `\"`), no backtick inside a raw string, no trailing backslash;
- the same escape sequences (backslash followed by `n`, `t`, `\`, `x41`...) in the same order (`\"` may be added or removed);
- the same spaces at both ends (a literal may be joined with `+`).

`check_comment_only.py` lets exactly these literals change in `_test.go` files and nothing else.
The `gotest` literal that is a format of a helper declared in another directory is not seen; that
does not happen today.

## Labels of GDScript tests (`label`)

In `tests/*.gd` the extractor also takes the strings that only say which case a test is checking: the
literals passed to a local helper whose parameter is called `label`, `what`, `case_name` or `case_label`
(`_check_applied(appearance, catalog, "combinación 3")`), and `var label[: String] = "..." % case`
variables. A label is taken only when the tool can prove that the identifier never leaves the message of
an assertion: every use of the parameter or variable in its function has to be inside a message argument
(or the label argument of another helper that passes the same proof) made only of literals, names,
`+`, `%`, `.`, `,` and brackets. A helper that compares, hashes, matches or stores its label stays as it
is, and so does a variable that is reassigned or redeclared in the same function. Changing the text can
therefore never change what the test does. The translator rules are those of `assert` (same `%` markers,
no unescaped quote, same spaces at both ends, one line) and `check_comment_only.py` accepts exactly these
literals. Dictionary keys, tables of cases and helpers declared in another file are not covered.

To apply it over `tests/` (the integrator, once, after merging every lane):

```sh
python -I tools/i18n/extract_comments.py $(ls tests/*.gd) --kind-only "tests/*=label" --out build/i18n/labels.txt
# translate build/i18n/labels.txt into build/i18n/labels_en.txt (same format, same ids)
python -I tools/i18n/apply_translations.py build/i18n/labels_en.txt --dry-run
python -I tools/i18n/apply_translations.py build/i18n/labels_en.txt
python -I tools/i18n/check_comment_only.py --base HEAD tests/*.gd
```

(`apply_translations.py` lists the `assert` segments that the file does not carry as MISSING; that is
expected when only the labels are translated.)

## Tools

| Tool | What it does |
| --- | --- |
| `extract_comments.py` | Extracts segments from GDScript, Python, Go, shaders, YAML, shell, PowerShell, Dockerfile, Caddyfile and dot-files. `--lanes N --out-dir DIR --manifest FILE` splits the work into N balanced lanes (whole files, grouped by folder). |
| `apply_translations.py` | Validates and injects translated segment files. `--dry-run` only reports. Rejects a segment (and leaves it as it was) when the id or the original text no longer matches, when `%` markers, BBCode tags or `` `code` `` spans change, when an assert string gets an unescaped quote or a line break, when a one-line segment grows to several lines, when a Go doc comment loses its identifier, or when a `gotest` literal changes its format verbs, escapes or end spaces. It also refuses to write a file whose code would change. |
| `check_comment_only.py` | Proves that the files changed against a base (`--base main`) differ only in comments (token stream for GDScript, Go and shaders; `ast.dump` without docstrings for Python). In `tests/` the assertion messages may change too, and in Go `_test.go` files the `gotest` literals. Exit code 1 on any other change. |
| `rename_doc_refs.py` | Rewrites references to the renamed documents (`docs/red.md` -> `docs/networking.md`, with or without `docs/`, with word boundaries). `--dry-run` lists every replacement. It does not run `git mv`. |
| `find_spanish.py` | Heuristic detector of Spanish left in comments and `.md` files (function words, accents, inverted marks). Lists `file:line`. |
| `test_i18n.py` | Self-tests of all of the above and of the localization tools below: `python -I tools/i18n/test_i18n.py`. |

`i18nlib.py` is the shared code: lexers, segment builders and the validation rules.

## Workflow

```sh
# 1. Extract (the exclude file lists paths that must not be touched yet)
python tools/i18n/extract_comments.py --exclude-file build/i18n/exclude.txt \
    --lanes 16 --out-dir build/i18n/segments --manifest build/i18n/manifest.json

# 2. Translate each lane_XX.txt into build/i18n/translated/lane_XX.txt
#    (same format; keep the "@@" header lines and the ids exactly)

# 3. Check, then apply
python tools/i18n/apply_translations.py build/i18n/translated/lane_*.txt --dry-run
python tools/i18n/apply_translations.py build/i18n/translated/lane_*.txt

# 4. Prove that only comments changed, and look for leftovers
python tools/i18n/check_comment_only.py --base main
python tools/i18n/find_spanish.py
```

Rules for the translator: keep BBCode tags (`[code]`, `[param x]`...) and `` `code` `` spans as they
are, keep `%s`/`%d` markers in the same order, keep the spaces at the ends of assert strings, and
start every Go doc comment with the identifier it documents.

The files of the pending quality-wave branch (`wip/o2-integracion`) were left out of the first
pass on purpose. Checklist for the pass after that branch is merged:

1. Get the path list with `git diff --name-only main...wip/o2-integracion` **before** merging (the
   first pass kept it in `build/i18n/exclude_o2.txt`, which is not versioned), or commit it.
2. Extract with an empty exclude file restricted to those paths, translate, apply, and run
   `check_comment_only.py`.
3. Run `rename_doc_refs.py` on those paths (about 45 of them still cite old doc names such as
   `plataforma.md` or `red.md`).
4. Pick English names for the deferred docs (`combate.md`, `calidad.md`, `backlog.md`, `zonas/`) and
   for `assets/LICENCIAS.md` (-> `assets/LICENSES.md`; update `CLAUDE.md`, `CONTRIBUTING.md`, the PR
   template, `export_presets.cfg`, `tests/test_assets.gd` and `tests/test_export_config.gd`),
   add them to `DOC_RENAMES` in `rename_doc_refs.py` and `git mv` them.
5. Re-point the links from already translated docs to the Spanish anchors of `combate.md`
   (`networking.md`, `abilities.md`, `fortress.md`) and the links inside the translated deferred docs.
6. Check that no internal link or anchor is broken (there is no versioned link checker yet; write one
   in `tools/i18n/` when doing this pass).
7. Add `docs/getting-started.md`'s `export_presets.cfg` filter for `LICENSE` and `LICENSE-ASSETS.md`.

Known leftovers that are deliberate or deferred:

- The SQL migrations in `platform/internal/migrate/migrations/` keep their Spanish comments and old doc
  names: `migrate.go` rejects a changed SHA-256 for an applied `.up.sql`, so they cannot be edited once
  deployed. The `testdata/seed_*.sql` seeds carry no checksum and are translated.
- Go test helpers that take a free-text `what`/`name` label (for example `WaitFor(timeout, what, ...)`)
  are not extracted: the label is used inside other messages, so it needs a manual pass.
- Some `tests/*.gd` helpers with a `label` parameter or case tables still carry Spanish labels.
- Run the Python tools with `python -I -X utf8` on Windows when redirecting their output.

## Localization: the template and the catalogs

The tools above move comments from Spanish to English. These ones keep the game's translations in step with
the code ([docs/localization.md](../../docs/localization.md), sections 10 and 15). The text a player sees is
written in English in the code, through `L10n` (`L10n.t("Restore tab")`), and `locale/es.po` holds the Spanish.

| Tool | What it does |
| --- | --- |
| `l10n_extract.py` | Builds `locale/eldmark.pot`, the template, from the code. `--check` exits with 1 when the versioned template is out of date. |
| `l10n_po.py` | `--update` merges the template into every `locale/*.po` (new entries come out empty, removed ones become obsolete `#~` entries at the end, the translator's comments and translations are kept). `--check` fails when a catalog is not complete and correct. |
| `l10n_pofile.py` | The gettext reader and writer both tools use. |
| `l10n_scan.py` | `--check` fails on visible text that is not marked in the files of `l10n_scope.txt`; `--report FILES` lists the candidates of files outside the scope. |
| `l10n_migrate.py` | `extract`, `apply` and `verify`: the mechanical migration of a screen from Spanish literals to `L10n`, and the proof that nothing else changed. |
| `l10n_rewrite_tests.py` | Turns the Spanish of test assertions into English through `es.po`. |
| `l10n_text.py` | What the scan and the migration share: which literals are interface text. |
| `l10n_scope.txt` | The files and globs already migrated. The extractor reads `.tscn` and `.tres` files only from here. |
| `fixtures/` | `escapes.gd` holds string literals written in every way GDScript accepts; `escapes.expected.json` holds what Godot reads from them (`dump_escapes.gd` writes it). The self-tests and `tests/test_l10n_catalog.gd` both compare against it, so the extractor and the engine agree. |

### What the extractor reads

- **Calls of `L10n` with literal arguments**, by position: `t(msgid, ctx)`, `mark(msgid, ctx)`,
  `tn(msgid, plural, n, ctx)`, `tf(msgid, params, ctx)`, `tfn(msgid, plural, n, params, ctx)`,
  `bind(node, msgid, ctx, property)` and `format_unit(msgid, value)` (context `number`). The keys of a parameter
  dictionary are never taken as text. An argument that is not a literal is skipped (the text is marked somewhere
  else); a context that is not a literal or a constant of the same file is an error.
- **Constants marked with a trailing comment**: `const NAMES: Dictionary = {  # l10n ctx=realm}`. It takes
  every string value of the initializer and never a dictionary key. For tables of records,
  `# l10n ctx=chat_command fields=usage,help` names the keys that hold text.
- **`# TRANSLATORS: ...` comments** on the lines right above a string become `#.` comments.
- **Scenes and resources** (`.tscn` text properties, `.tres` fields of docs/localization.md section 8.1), only for the
  paths in `l10n_scope.txt`. A node with `metadata/l10n_raw = true` is skipped and `metadata/l10n_ctx` gives a context.

String literals are decoded exactly as GDScript does and written to the template as UTF-8 (the engine's PO parser
does not read `\u`). Entries are sorted by the file of their first reference, then by context and `msgid`;
references carry no line numbers. The same input gives the same bytes.

### Workflow for new text

```sh
# 1. Write the English text in the code with L10n.
# 2. Regenerate the template and merge it into the catalog.
python -I tools/i18n/l10n_extract.py
python -I tools/i18n/l10n_po.py --update
# 3. Fill in the new (empty) msgstr entries of locale/es.po, with Poedit or by hand.
# 4. A new file goes in tools/i18n/l10n_scope.txt; a new screen in tests/test_l10n_screens.gd.
# 5. Prove it, then commit the code, the template and es.po together.
python -I tools/i18n/l10n_po.py --check
python -I tools/i18n/test_i18n.py
```

### Migrating a screen that still has Spanish literals

The extractor only reads what is marked, so a screen written in Spanish first goes through the scan and the
migration ([docs/localization.md](../../docs/localization.md) sections 10.3 to 10.5). `l10n_migrate.py` is
mechanical: it replaces literals by their English text and adds the old Spanish, verbatim, to `es.po`, and
`verify` proves that nothing else moved. The Spanish snapshots of the screen (`tests/test_l10n_screens.gd`) prove
that Spanish players see the same text.

```sh
# 0. Snapshot the screen in Spanish first (SNAPSHOT_ONLY in tests/test_l10n_screens.gd, then
#    godot --headless --path . -s res://tests/run_tests.gd -- --filter=spanish_snapshots --l10n-write-golden).

# 1. What is left to migrate in the files, and the segments to translate.
python -I tools/i18n/l10n_scan.py --report scripts/client/ui/title_screen.gd
python -I tools/i18n/l10n_migrate.py extract --files scripts/client/ui/title_screen.gd --out build/l10n/segments.json
# (extract creates build/.gdignore; never keep a copy of a .gd script inside the project, Godot would register its class_name)

# 2. Fill in "en" (and "ctx", "treat", "reason") of every segment, then apply.
python -I tools/i18n/l10n_migrate.py apply build/l10n/segments.json --dry-run
python -I tools/i18n/l10n_migrate.py apply build/l10n/segments.json

# 3. Prove the mechanical change and commit it on its own, with this output in the message.
python -I tools/i18n/l10n_migrate.py verify --base HEAD

# 4. The tests of that screen, then the hand pass (bind, _refresh_texts, raw) in another commit.
python -I tools/i18n/l10n_rewrite_tests.py --scope scripts/client/ui/title_screen.gd tests/test_front_screens.gd
python -I tools/i18n/l10n_scan.py --check
```

The treatments of a segment are `t` (the literal becomes `L10n.t("English")`), `bind` (`node.text = "..."` becomes
`L10n.bind(node, "English")`), `const` (a `const NAME = "..."` stored as it is gets a `# l10n` comment and its reads
are wrapped), `mark`, `ignore` (`# l10n-ignore: <reason>` is added) and `manual` (left for the hand pass). Formatted
or concatenated text is never `mark` or `const`. `verify` takes `--head REV` to prove a commit instead of the working
tree and `--allow GLOB` for files that something else covers.

`l10n_scan.py --check` runs in the "Localización" job on every file of the scope: a literal that looks like text, a
text sink (`.text =`, `add_item`, `set_tab_title`, `draw_string`...) fed by an unmarked literal or constant, a
table of short capitals and a bare `draw_string` all fail. A string that is not interface text gets
`# l10n-ignore: <reason>` at the end of its line.

Fixing a typo in an English `msgid` invalidates its Spanish entry: `--update` turns the old one into an obsolete
entry and adds the new one empty, so move the translation across in the same commit.

The "Localización" job of `.github/workflows/tests.yml` runs `test_i18n.py`, `l10n_extract.py --check`,
`l10n_po.py --check` and `l10n_scan.py --check` (Python 3.14, no Godot) and "Suite completa" requires it. The Godot half
(`tests/test_l10n_catalog.gd`: every template entry resolves in the `es.po` the engine loaded) runs in the suite
shards. If `msgfmt` is installed, `--check` also runs `msgfmt --check`.

`--check` also flags a `msgid` that looks Spanish (accents, `¿`, `¡` or Spanish function words) because the
`msgid` is English. A name or text that is correct in English but trips the check goes in `ALLOW_SPANISH_LOOKING`
of `l10n_po.py`.
