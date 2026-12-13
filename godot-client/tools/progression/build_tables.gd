extends SceneTree
## Writes the generated progression tables (docs/advancement.md §12.2, PRG-52) with [LevelTables].
## [codeblock]
## godot --headless --path . -s res://tools/progression/build_tables.gd
## godot --headless --path . -s res://tools/progression/build_tables.gd -- --check
## [/codeblock]
## With [code]--check[/code] it writes nothing: exit code 0 if the repository is up to date, 1 if not.


func _initialize() -> void:
	_run.call_deferred()


func _run() -> void:
	var check_only: bool = OS.get_cmdline_user_args().has("--check")
	var errors: PackedStringArray = PackedStringArray()
	var files: Dictionary[String, String] = LevelTables.build_all(errors)
	if not errors.is_empty():
		for message: String in errors:
			printerr(message)
		quit(1)
		return
	var failed: bool = false
	for file_name: String in files:
		var path: String = "%s/%s" % [LevelTables.OUT_DIR, file_name]
		var current: String = FileAccess.get_file_as_string(path) if FileAccess.file_exists(path) else ""
		if current == files[file_name]:
			print("%s is up to date." % path)
			continue
		if check_only:
			printerr("%s differs from the generator output: run tools/progression/build_tables.gd." % path)
			failed = true
			continue
		var file: FileAccess = FileAccess.open(path, FileAccess.WRITE)
		if file == null:
			printerr("Cannot write %s: %s" % [path, error_string(FileAccess.get_open_error())])
			failed = true
			continue
		file.store_string(files[file_name])
		print("%s written." % path)
	quit(1 if failed else 0)
