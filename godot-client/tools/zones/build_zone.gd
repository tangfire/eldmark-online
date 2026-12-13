extends SceneTree
## Builds a zone (MUN-14): the entry point of the zone kit.
##
## [codeblock]
## godot --headless --path . -s res://tools/zones/build_zone.gd -- --zone=<id> [--steps=plan,terrain,...] [--out=res://dir]
## [/codeblock]
## Steps: plan, terrain, water, roads, pois, markers, scatter, cams, nav, validate (see [ZoneBuilder]); map
## belongs to TEC-67. [code]--grass-sample[/code] puts grass on one region to measure it. Without [code]--steps[/code] it runs them all. [code]--list[/code] prints the
## zones that can be built.
##
## A zone is built in one of two ways: from its [ZoneLayout] in [code]data/zones/<id>/layout.tres[/code]
## ([ZoneBuilder], generated data in [code]build/zones/<id>/generated/[/code], out of git), or, if
## [code]tools/zones/profiles/<id>_profile.gd[/code] exists, by that hand-composed profile (the Vado Gris, whose
## output stays versioned until TEC-67). Exit code 1 if a step fails or the validation finds problems.

const PROFILE_PATH: String = "res://tools/zones/profiles/%s_profile.gd"
const LAYOUT_PATH: String = "res://data/zones/%s/layout.tres"


func _initialize() -> void:
	_run()


func _run(default_zone: String = "") -> void:
	var zone_id: String = default_zone
	var steps: Array[StringName] = []
	var out_dir: String = ""
	var grass_sample: bool = false
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--zone="):
			zone_id = arg.trim_prefix("--zone=")
		elif arg.begins_with("--steps="):
			for step: String in arg.trim_prefix("--steps=").split(",", false):
				steps.append(StringName(step))
		elif arg.begins_with("--out="):
			out_dir = arg.trim_prefix("--out=")
		elif arg == "--grass-sample":
			grass_sample = true
		elif arg == "--list":
			for id: String in list_zones():
				print(id)
			quit(0)
			return
	if zone_id.is_empty():
		printerr("Usage: build_zone.gd -- --zone=<id> [--steps=a,b] [--out=res://dir] | --list")
		quit(2)
		return
	var ok: bool = await build(zone_id, steps, out_dir, grass_sample)
	quit(0 if ok else 1)


## Zone ids that [method build] knows: those with a layout and those with a profile.
static func list_zones() -> Array[String]:
	var ids: Array[String] = []
	for dir_name: String in DirAccess.get_directories_at("res://data/zones"):
		if FileAccess.file_exists(LAYOUT_PATH % dir_name) and not ids.has(dir_name):
			ids.append(dir_name)
	for file_name: String in DirAccess.get_files_at("res://tools/zones/profiles"):
		if file_name.ends_with("_profile.gd"):
			var id: String = file_name.trim_suffix("_profile.gd")
			if not ids.has(id):
				ids.append(id)
	ids.sort()
	return ids


## Builds [param zone_id]. True if it went well.
func build(zone_id: String, steps: Array[StringName], out_dir: String = "", grass_sample: bool = false) -> bool:
	var profile_path: String = PROFILE_PATH % zone_id
	var layout_path: String = LAYOUT_PATH % zone_id
	var layout: ZoneLayout = load(layout_path) as ZoneLayout if FileAccess.file_exists(layout_path) else null
	if FileAccess.file_exists(profile_path):
		return await _build_profile(profile_path, layout, steps)
	if layout == null:
		printerr("No layout (%s) or profile (%s) for the zone '%s'" % [layout_path, profile_path, zone_id])
		return false
	var builder := ZoneBuilder.new(layout, out_dir)
	builder.grass_sample = grass_sample
	var ok: bool = await builder.run(self, steps)
	for problem: String in builder.problems:
		printerr("[zone] %s" % problem)
	print("[zone] %s: %s" % [zone_id, "ok" if ok else "%d problem(s)" % builder.problems.size()])
	return ok


## Hand-composed zone. The profile builds the whole zone in one pass; the steps that do not need the scene
## ([code]plan[/code], [code]validate[/code]) are run from the layout if there is one.
func _build_profile(profile_path: String, layout: ZoneLayout, steps: Array[StringName]) -> bool:
	ZoneBuilder.ensure_ignored_folder()
	var ok: bool = true
	var profile: RefCounted = (load(profile_path) as GDScript).new()
	var only_reports: bool = not steps.is_empty() and steps.all(func(s: StringName) -> bool:
			return s == &"plan" or s == &"validate")
	if not only_reports:
		ok = await profile.call(&"run", self, PackedStringArray(steps.map(func(s: StringName) -> String: return String(s))))
	if layout != null and (steps.is_empty() or steps.has(&"plan")) and profile.has_method(&"height_fn"):
		var dir: String = "res://build/zones/%s/plan" % layout.zone_id
		DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(dir))
		ZonePlanView.render(layout, profile.call(&"height_fn"), 1.0).save_png(dir + "/plan.png")
		var file: FileAccess = FileAccess.open(dir + "/plan.json", FileAccess.WRITE)
		file.store_string(JSON.stringify(ZonePlanView.describe(layout, 1.0), "  "))
		file.close()
		print("[zone] plan view: %s" % dir)
	return ok
