class_name ZoneBuilder
extends RefCounted
## Builds a zone from its [ZoneLayout] in steps (MUN-14): the generic pipeline of
## [code]build_zone.gd[/code] for zones that are data (the Vado Gris, composed by hand, has its own profile).
##
## Steps, in order: [code]plan[/code] (plan view PNG), [code]terrain[/code] (relief, paint and Terrain3D regions),
## [code]water[/code] (river surfaces, visual layer), [code]roads[/code] (road paths), [code]pois[/code] (centers of
## points of interest), [code]markers[/code] (arrivals, passes, spawn points and boundary), [code]cams[/code]
## (review cameras), [code]scatter[/code] (trees and rocks by cells, [ZoneScatterBuilder]), [code]nav[/code]
## (navigation in tiles, [ZoneNavBuilder]) and [code]validate[/code] ([ZoneLayoutValidator] and, if the zone has
## navigation, [ZoneNavValidator]). The baked maps are TEC-67.
##
## Output ([param out_dir], by default [code]res://build/zones/<id>/generated/[/code], not versioned: the
## generated data of a zone stays out of git, docs/world.md 9.3): [code]<id>_gameplay.tscn[/code] (what
## the server loads: Terrain3D with collision, markers, boundary, road paths, cameras) and
## [code]<id>_visual.tscn[/code] (what only the client draws: water, sun, environment), the region files
## and a report in [code]res://build/zones/<id>/[/code].

const STEPS: Array[StringName] = [&"plan", &"terrain", &"water", &"roads", &"pois", &"markers", &"scatter", &"cams",
		&"nav", &"validate"]
## Steps that belong to a later item (TEC-67) and are reported but not run.
const LATER_STEPS: Array[StringName] = [&"map"]
const ZONE_ROOT: GDScript = preload("res://scripts/world/zone_root.gd")
const WORLD_LAYER: int = PlayerCharacter.WORLD_COLLISION_LAYER

var layout: ZoneLayout
var field: ZoneHeightField
var report_dir: String = ""
var out_dir: String = ""
var problems: PackedStringArray = PackedStringArray()
var timings: Dictionary = {}

var _tree: SceneTree
var _gameplay: Node3D
var _visual: Node3D
var _terrain: Terrain3D
var _images: Array[Image] = []
## Measurement only (docs/world.md 9.3): puts the grass of the Vado Gris recipe on the region (0, 0) and reports how
## much heavier its file gets. No zone saves grass; the client generates it (ART-81).
var grass_sample: bool = false
var _scatter: ZoneScatterData
var _nav_tiles: Array[ZoneNavBuilder.Tile] = []
## Per scatter rule, the instances placed (filled by the scatter step).
var scatter_stats: Dictionary = {}
## Report of validator B (filled by the validate step when the zone has navigation).
var nav_report: Dictionary = {}


func _init(zone_layout: ZoneLayout, output_dir: String = "") -> void:
	layout = zone_layout
	report_dir = "res://build/zones/%s" % zone_layout.zone_id
	out_dir = output_dir if not output_dir.is_empty() else report_dir + "/generated"


## Runs [param steps] (all of them if empty). True if no step failed and the validation found nothing.
func run(tree: SceneTree, steps: Array[StringName] = []) -> bool:
	_tree = tree
	await tree.process_frame
	var wanted: Array[StringName] = steps if not steps.is_empty() else STEPS
	for step: StringName in wanted:
		if LATER_STEPS.has(step):
			print("[zone] step '%s' belongs to TEC-67 and is not run here" % step)
		elif not STEPS.has(step):
			problems.append("unknown step '%s'" % step)
	ensure_ignored_folder()
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(out_dir))
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(report_dir))
	await _timed(&"layout", func() -> void: problems.append_array(ZoneLayoutValidator.check_layout(layout)))
	if not problems.is_empty():
		_write_report(wanted)
		return false
	await _timed(&"field", func() -> void:
		field = ZoneHeightField.new(layout)
		field.build())
	var scene_steps: bool = false
	_gameplay = Node3D.new()
	_gameplay.name = String(layout.zone_id).capitalize().replace(" ", "")
	_gameplay.set_script(ZONE_ROOT)
	_gameplay.set(&"zone_id", layout.zone_id)
	_visual = Node3D.new()
	_visual.name = _gameplay.name + "Visual"
	tree.root.add_child(_gameplay)
	for step: StringName in STEPS:
		if not wanted.has(step):
			continue
		match step:
			&"plan":
				await _timed(step, _step_plan)
			&"terrain":
				scene_steps = true
				await _timed(step, _step_terrain)
			&"water":
				scene_steps = true
				await _timed(step, func() -> void: _visual.add_child(ZoneWaterBuilder.build(field)))
			&"roads":
				scene_steps = true
				await _timed(step, _step_roads)
			&"pois":
				scene_steps = true
				await _timed(step, func() -> void: ZoneMarkerBuilder.build_pois(_gameplay, layout, _ground))
			&"markers":
				scene_steps = true
				await _timed(step, func() -> void: ZoneMarkerBuilder.build_markers(_gameplay, layout, _ground))
			&"scatter":
				scene_steps = true
				await _timed(step, _step_scatter)
			&"nav":
				await _timed(step, _step_nav)
			&"cams":
				scene_steps = true
				await _timed(step, func() -> void: ZoneReviewCameras.add_markers(_gameplay,
						ZoneReviewCameras.collect(layout, field), _ground))
			&"validate":
				await _timed(step, _step_validate)
	if scene_steps:
		await _timed(&"save", _save_scenes)
	_write_report(wanted)
	_gameplay.queue_free()
	_visual.free()
	return problems.is_empty()


## The generated zones are not resources of the project: a .gdignore keeps the editor from importing them
## (scenes and regions still load by their path).
static func ensure_ignored_folder() -> void:
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path("res://build/zones"))
	if not FileAccess.file_exists("res://build/zones/.gdignore"):
		var file: FileAccess = FileAccess.open("res://build/zones/.gdignore", FileAccess.WRITE)
		file.close()


func gameplay_path() -> String:
	return out_dir.path_join("%s_gameplay.tscn" % layout.zone_id)


func visual_path() -> String:
	return out_dir.path_join("%s_visual.tscn" % layout.zone_id)


func _ground(x: float, z: float) -> float:
	return field.height_at(x, z)


func _step_plan() -> void:
	var dir: String = report_dir + "/plan"
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(dir))
	var image: Image = ZonePlanView.render(layout, field.height_at, 1.0)
	image.save_png(dir + "/plan.png")
	var file: FileAccess = FileAccess.open(dir + "/plan.json", FileAccess.WRITE)
	file.store_string(JSON.stringify(ZonePlanView.describe(layout, 1.0), "  "))
	file.close()


func _step_terrain() -> void:
	var origin: Vector2 = layout.terrain_origin()
	var paint := ZonePaintBuilder.new(field)
	var height_image: Image = ZoneTerrainBuilder.image_from_heights(field.heights, field.size)
	var control_image: Image = ZoneTerrainBuilder.build_control(origin, field.size, field.heights, paint.paint)
	var color_image: Image = ZoneTerrainBuilder.build_color(origin, field.size, field.heights, paint.color_at)
	var mesh_specs: Array[Array] = []
	if grass_sample:
		mesh_specs.append(["grass_common_short.gltf", "Short grass", 48.0, false])
	var assets: Terrain3DAssets = ZoneTerrainBuilder.build_assets(out_dir.path_join("%s_terrain_assets.tres" % layout.zone_id),
			mesh_specs, ZoneScatterBuilder.MESH_DIR)
	_terrain = ZoneTerrainBuilder.create_terrain(_gameplay, assets, [height_image, control_image, color_image], origin, WORLD_LAYER)
	if grass_sample:
		timings["grass_instances"] = _add_grass_sample()
	var dir: String = out_dir.path_join("terrain")
	var files: Array[String] = ZoneTerrainBuilder.save_regions(_terrain, dir)
	if grass_sample:
		timings["grass_region_mb"] = snappedf(FileAccess.get_file_as_bytes(dir.path_join("terrain3d_00_00.res")).size() / 1048576.0, 0.001)
	var bytes: int = 0
	for file_name: String in files:
		bytes += FileAccess.get_file_as_bytes(dir.path_join(file_name)).size()
	timings["terrain_regions"] = _terrain.data.get_region_count()
	timings["terrain_mb"] = snappedf(bytes / 1048576.0, 0.01)
	timings["mb_per_region"] = snappedf(bytes / 1048576.0 / maxf(float(files.size()), 1.0), 0.001)


## Grass as the Vado Gris has it: a 1 m cell in nine keeps four tufts, off the roads and the water, on the region
## (0, 0) (x and z from 0 to 256). Returns the number of tufts.
func _add_grass_sample() -> int:
	var rng := RandomNumberGenerator.new()
	rng.seed = layout.rng_seed
	var transforms: Array[Transform3D] = []
	for z: int in range(0, 256):
		for x: int in range(0, 256):
			if rng.randf() > 0.9 or field.road_edge[field.index_of(x, z)] < 2.4 or field.river_edge[field.index_of(x, z)] < 10.0:
				continue
			for tuft: int in 4:
				var px: float = x + rng.randf()
				var pz: float = z + rng.randf()
				var scale: float = rng.randf_range(0.2, 0.36)
				var basis: Basis = Basis(Vector3.UP, rng.randf_range(0.0, TAU)).scaled(Vector3(scale, scale, scale))
				transforms.append(Transform3D(basis, Vector3(px, field.height_at(px, pz) - 0.03, pz)))
	_terrain.instancer.add_transforms(0, transforms)
	return transforms.size()


func _step_roads() -> void:
	var group := Node3D.new()
	group.name = "Roads"
	_gameplay.add_child(group)
	for road: LayoutRoad in layout.roads:
		var path := Path3D.new()
		path.name = String(road.id)
		var curve := Curve3D.new()
		for point: Vector3 in ZoneRoadBuilder.centerline(field, road, 8.0):
			curve.add_point(point)
		path.curve = curve
		path.set_meta(&"width", road.get_width())
		path.set_meta(&"kind", road.kind)
		path.add_to_group(&"zone_roads", true)
		group.add_child(path)


## What the last run built (for tools and tests that go on to use it).
func scatter_data() -> ZoneScatterData:
	return _scatter


func nav_tiles() -> Array[ZoneNavBuilder.Tile]:
	return _nav_tiles


func scatter_path() -> String:
	return out_dir.path_join("%s_scatter.tres" % layout.zone_id)


func nav_dir() -> String:
	return out_dir.path_join("nav")


func _step_scatter() -> void:
	scatter_stats.clear()
	_scatter = ZoneScatterBuilder.build(field, scatter_stats)
	timings["scatter_instances"] = _scatter.instance_count()
	timings["scatter_colliders"] = _scatter.collider_count()
	timings["scatter_cells"] = _scatter.cell_count()
	if _scatter.instance_count() == 0:
		return
	var error: Error = ResourceSaver.save(_scatter, scatter_path())
	if error != OK:
		problems.append("the scatter data could not be saved (%s)" % error_string(error))
		return
	var saved: ZoneScatterData = ResourceLoader.load(scatter_path(), "", ResourceLoader.CACHE_MODE_IGNORE) as ZoneScatterData
	var colliders := CellColliders.new()
	colliders.name = "Scatter"
	colliders.data = saved
	colliders.collision_layer = WORLD_LAYER
	_gameplay.add_child(colliders)
	var visual := CellScatterVisual.new()
	visual.name = "Scatter"
	visual.data = saved
	_visual.add_child(visual)


func _step_nav() -> void:
	if _terrain == null:
		problems.append("the nav step needs the terrain step in the same run")
		return
	_nav_tiles = ZoneNavBuilder.bake(_terrain, field, _scatter, timings)
	ZoneNavBuilder.save_tiles(_nav_tiles, nav_dir())


func _step_validate() -> void:
	problems.append_array(ZoneLayoutValidator.check_field(field))
	if _nav_tiles.is_empty():
		_nav_tiles = ZoneNavBuilder.load_tiles(nav_dir())
	if _nav_tiles.is_empty():
		return
	if _scatter == null and FileAccess.file_exists(scatter_path()):
		_scatter = ResourceLoader.load(scatter_path(), "", ResourceLoader.CACHE_MODE_IGNORE) as ZoneScatterData
	var validator := ZoneNavValidator.new(field, _scatter, _nav_tiles, ZoneNavValidator.budget_of(layout.zone_id))
	problems.append_array(await validator.check(_tree))
	nav_report = validator.report
	validator.save_image(report_dir + "/validate_layers.png")
	validator.release()


func _save_scenes() -> void:
	_own(_gameplay, _gameplay)
	var scene := PackedScene.new()
	scene.pack(_gameplay)
	var error: Error = ResourceSaver.save(scene, gameplay_path())
	if error != OK:
		problems.append("the gameplay scene could not be saved (%s)" % error_string(error))
	_add_environment()
	_own(_visual, _visual)
	var visual_scene := PackedScene.new()
	visual_scene.pack(_visual)
	error = ResourceSaver.save(visual_scene, visual_path())
	if error != OK:
		problems.append("the visual scene could not be saved (%s)" % error_string(error))


func _add_environment() -> void:
	var sun := DirectionalLight3D.new()
	sun.name = "Sun"
	sun.rotation_degrees = Vector3(-48.0, -35.0, 0.0)
	sun.light_energy = 2.2
	sun.shadow_enabled = true
	sun.directional_shadow_max_distance = 300.0
	_visual.add_child(sun)
	var sky_material := ProceduralSkyMaterial.new()
	sky_material.sky_top_color = Color(0.32, 0.5, 0.78)
	sky_material.sky_horizon_color = Color(0.72, 0.78, 0.84)
	sky_material.ground_horizon_color = Color(0.62, 0.64, 0.62)
	var sky := Sky.new()
	sky.sky_material = sky_material
	var environment := Environment.new()
	environment.background_mode = Environment.BG_SKY
	environment.sky = sky
	environment.ambient_light_source = Environment.AMBIENT_SOURCE_SKY
	environment.tonemap_mode = Environment.TONE_MAPPER_AGX
	environment.fog_enabled = true
	environment.fog_light_color = Color(0.72, 0.78, 0.84)
	environment.fog_density = 0.0006
	var world := WorldEnvironment.new()
	world.name = "WorldEnvironment"
	world.environment = environment
	_visual.add_child(world)


## Owner of the nodes that get saved (not the internals of Terrain3D or of instanced scenes).
func _own(node: Node, owner: Node) -> void:
	for child: Node in node.get_children():
		child.owner = owner
		if child.scene_file_path.is_empty() and not child is Terrain3D:
			_own(child, owner)


func _timed(step: StringName, work: Callable) -> void:
	var started: int = Time.get_ticks_msec()
	await work.call()
	timings[step] = snappedf((Time.get_ticks_msec() - started) / 1000.0, 0.01)
	print("[zone] %s: %.2f s" % [step, timings[step]])


## Writes validate.json. A run of only some steps (the plan view, say) keeps what an earlier run measured
## (times, terrain size) and, if it did not validate, the problems it found.
func _write_report(steps: Array[StringName]) -> void:
	var previous: Dictionary = {}
	if FileAccess.file_exists(report_dir + "/validate.json"):
		var parsed: Variant = JSON.parse_string(FileAccess.get_file_as_string(report_dir + "/validate.json"))
		if parsed is Dictionary:
			previous = parsed
	var merged_timings: Dictionary = previous.get("timings_s", {})
	merged_timings.merge(timings, true)
	var validated: bool = steps.has(&"validate") or not previous.has("problems")
	var report: Dictionary = {
		"zone": String(layout.zone_id),
		"steps": steps.map(func(s: StringName) -> String: return String(s)),
		"timings_s": merged_timings,
		"problems": Array(problems) if validated or not problems.is_empty() else previous["problems"],
	}
	if not nav_report.is_empty():
		report["nav"] = nav_report
	if not scatter_stats.is_empty():
		report["scatter"] = scatter_stats
	if field != null:
		var roads: Dictionary = {}
		for road: LayoutRoad in layout.roads:
			roads[String(road.id)] = {"length_m": snappedf(ZoneRoadBuilder.length_of(road), 0.1),
					"max_slope_deg": snappedf(field.max_slope_along(road.points), 0.1),
					"limit_deg": road.get_max_slope_deg()}
		report["roads"] = roads
	var file: FileAccess = FileAccess.open(report_dir + "/validate.json", FileAccess.WRITE)
	file.store_string(JSON.stringify(report, "  "))
	file.close()
