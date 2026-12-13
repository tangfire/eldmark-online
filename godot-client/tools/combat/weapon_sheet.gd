extends SceneTree
## Writes the generated weapon sheet (CMB-43):
## [code]godot --headless --path . -s res://tools/combat/weapon_sheet.gd -- [--out=build/combat/weapon_sheet.md][/code].
## Prints the path it wrote.

const DEFAULT_OUT: String = "build/combat/weapon_sheet.md"


func _init() -> void:
	var out_path: String = DEFAULT_OUT
	for argument: String in OS.get_cmdline_user_args():
		if argument.begins_with("--out="):
			out_path = argument.trim_prefix("--out=")
	var absolute: String = out_path if out_path.is_absolute_path() \
			else ProjectSettings.globalize_path("res://").path_join(out_path)
	var error: int = WeaponSheet.write(absolute)
	if error != OK:
		printerr("Could not write %s (error %d)" % [absolute, error])
		quit(1)
		return
	print("Weapon sheet written to %s" % absolute)
	quit(0)
