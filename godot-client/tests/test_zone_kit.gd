extends TestCase
## Tests for the zone-building kit (MUN-14, tools/zones/): the gameplay-layer hash that a regeneration of the
## Vado Gris must keep, the [ZoneLayout] data, the relief ([ZoneHeightField]), the layout validator (one broken
## copy per rule), the review cameras (MUN-60), the plan view and a whole build of a tiny zone.

const VADO_GRIS_SCENE: String = "res://scenes/world/zones/vado_gris/vado_gris.tscn"
const EXPECTED_HASH_PATH: String = "res://tools/zones/expected/vado_gris.sha256"
const VADO_GRIS_LAYOUT: String = "res://data/zones/vado_gris/layout.tres"
const TEST_VALLEY_LAYOUT: String = "res://data/zones/test_valley/layout.tres"
const VADO_GRIS_CAMERAS: Array[String] = [
	"vista_desde_puerta_vardheim", "vista_desde_puerta_solmarch", "fuerte_de_cerca", "puente_norte", "vado",
	"ruinas_aldea", "muralla_vardheim", "campamento_solmarch", "vista_aerea", "puerta_del_fuerte",
]

## The 1.5 km valley is built once for all the tests that need it (3 seconds).
static var _valley_field: ZoneHeightField = null


func _valley() -> ZoneLayout:
	return ResourceLoader.load(TEST_VALLEY_LAYOUT, "", ResourceLoader.CACHE_MODE_IGNORE_DEEP) as ZoneLayout


func _valley_field_built() -> ZoneHeightField:
	if _valley_field == null:
		_valley_field = ZoneHeightField.new(_valley())
		_valley_field.build()
	return _valley_field


## A 256 m zone with one road, one point of interest and one pass: small enough to build in a blink.
func _tiny_layout(zone_id: StringName = &"kit_test_tiny") -> ZoneLayout:
	var layout := ZoneLayout.new()
	layout.zone_id = zone_id
	layout.rng_seed = 5
	layout.terrain_size_m = 256
	layout.playable_rect = Rect2(-64.0, -64.0, 128.0, 128.0)
	layout.ridge_width_m = 60.0
	var noise := LayoutNoise.new()
	noise.frequency = 0.02
	noise.amplitude = 2.0
	layout.noise_layers = [noise]
	var road := LayoutRoad.new()
	road.id = &"road"
	road.points = PackedVector2Array([Vector2(-50, 0), Vector2(0, 5), Vector2(50, 0)])
	layout.roads = [road]
	var poi := LayoutPoi.new()
	poi.id = &"hut"
	poi.position = Vector2(10.0, 30.0)
	poi.flatten_radius_m = 8.0
	poi.hub = &"home"
	layout.pois = [poi]
	var zone_pass := LayoutPass.new()
	zone_pass.id = &"gate"
	zone_pass.arrival_id = &"gate_arrival"
	zone_pass.position = Vector2(-55.0, 0.0)
	layout.passes = [zone_pass]
	layout.default_arrival = &"gate_arrival"
	layout.hub_order = PackedStringArray(["home"])
	return layout


func _problems(layout: ZoneLayout) -> String:
	return "; ".join(ZoneLayoutValidator.check_layout(layout))


# --- Gameplay layer hash (the criterion of MUN-14) --------------------------------------------

func test_the_vado_gris_gameplay_layer_has_the_expected_hash() -> void:
	var expected: String = FileAccess.get_file_as_string(EXPECTED_HASH_PATH).strip_edges()
	assert_eq(expected.length(), 64, "the expected hash is a sha256")
	assert_eq(await ZoneLayerHash.of_scene(VADO_GRIS_SCENE, tree), expected,
			"regenerating the Vado Gris with the kit keeps its gameplay layer (tools/zones/print_layer_hash.gd shows what changed)")


func test_the_layer_hash_ignores_what_is_only_seen() -> void:
	var root := Node3D.new()
	var body := StaticBody3D.new()
	body.name = "Wall"
	root.add_child(body)
	var shape := CollisionShape3D.new()
	var box := BoxShape3D.new()
	box.size = Vector3(2.0, 3.0, 4.0)
	shape.shape = box
	body.add_child(shape)
	var before: String = ZoneLayerHash.compute(root)
	var mesh := MeshInstance3D.new()
	mesh.name = "Visual"
	root.add_child(mesh)
	root.add_child(DirectionalLight3D.new())
	root.add_child(WorldEnvironment.new())
	assert_eq(ZoneLayerHash.compute(root), before, "meshes, lights and environment are not gameplay")
	box.size = Vector3(2.0, 3.0, 4.5)
	assert_ne_text(ZoneLayerHash.compute(root), before, "a collision shape that changes size changes the hash")
	box.size = Vector3(2.0, 3.0, 4.0)
	assert_eq(ZoneLayerHash.compute(root), before, "and back")
	body.position = Vector3(0.0, 0.0, 1.0)
	assert_ne_text(ZoneLayerHash.compute(root), before, "a collider that moves changes the hash")
	body.position = Vector3(0.0, 0.00004, 0.0)
	assert_eq(ZoneLayerHash.compute(root), before, "a difference in the fifth decimal does not")
	var marker := Marker3D.new()
	marker.name = "Spawn"
	root.add_child(marker)
	var with_marker: String = ZoneLayerHash.compute(root)
	assert_ne_text(with_marker, before, "a new marker changes it")
	marker.add_to_group(&"spawn_points", true)
	assert_ne_text(ZoneLayerHash.compute(root), with_marker, "and so does its group")
	root.free()


func _close(a: Color, b: Color) -> bool:
	return absf(a.r - b.r) < 0.02 and absf(a.g - b.g) < 0.02 and absf(a.b - b.b) < 0.02


func assert_ne_text(a: String, b: String, message: String) -> bool:
	return assert_true(a != b, message)


# --- Vado Gris as data ------------------------------------------------------------------------

func test_the_vado_gris_layout_keeps_its_ten_review_cameras() -> void:
	var layout: ZoneLayout = load(VADO_GRIS_LAYOUT) as ZoneLayout
	if not assert_not_null(layout, "the layout of the Vado Gris loads"):
		return
	assert_eq(_problems(layout), "", "the layout of the Vado Gris is valid")
	assert_false(layout.auto_cameras, "the Vado Gris keeps exactly its hand-written cameras")
	var names: Array[String] = []
	for camera: Dictionary in ZoneReviewCameras.collect(layout):
		names.append(camera["name"])
	assert_eq(names, VADO_GRIS_CAMERAS, "the same ten cameras in the same order")
	var scene: PackedScene = load(VADO_GRIS_SCENE) as PackedScene
	var zone: Node3D = scene.instantiate() as Node3D
	var marker_names: Array[String] = []
	for marker: Node in zone.get_node("ScreenshotPoints").get_children():
		marker_names.append(String(marker.name))
		assert_true(marker.is_in_group(&"screenshot_points"), "%s is a review camera" % marker.name)
	assert_eq(marker_names, VADO_GRIS_CAMERAS, "the scene has them as markers")
	zone.free()


func test_the_vado_gris_layout_agrees_with_its_definition() -> void:
	var layout: ZoneLayout = load(VADO_GRIS_LAYOUT) as ZoneLayout
	var definition: ZoneDefinition = ZoneCatalog.zone(&"vado_gris")
	assert_eq("; ".join(ZoneLayoutValidator.check_against_definition(layout, definition)), "",
			"every pass and arrival of the definition has a place in the layout")
	var broken: ZoneLayout = layout.duplicate(true) as ZoneLayout
	broken.passes.clear()
	assert_eq(ZoneLayoutValidator.check_against_definition(broken, definition).size(), 2,
			"without passes the pass and the arrival of the definition are reported")


# --- The 1.5 km test valley -------------------------------------------------------------------

func test_the_test_valley_layout_is_valid() -> void:
	var layout: ZoneLayout = _valley()
	if not assert_not_null(layout, "the layout of the test valley loads"):
		return
	assert_eq(_problems(layout), "", "no problem in the layout")
	assert_eq(layout.terrain_size_m, 1536, "6 x 6 regions of 256 m")
	assert_true(layout.playable_rect.size.x >= 1250.0, "about 1.3 km of playable ground")


func test_the_test_valley_passes_the_validator() -> void:
	var field: ZoneHeightField = _valley_field_built()
	var problems: PackedStringArray = ZoneLayoutValidator.check_field(field)
	assert_eq("; ".join(problems), "", "closed outline, roads within their slope, points of interest placed and reachable")
	for road: LayoutRoad in field.layout.roads:
		assert_true(field.max_slope_along(road.points) <= road.get_max_slope_deg(), "%s is walkable" % road.id)
	var layout: ZoneLayout = field.layout
	assert_true(field.is_water(layout.rivers[0].points[3].x, layout.rivers[0].points[3].y), "the river holds water")
	assert_true(field.is_road(layout.roads[0].points[2].x, layout.roads[0].points[2].y), "the road is flattened")


func test_the_relief_is_deterministic() -> void:
	var a: ZoneHeightField = _valley_field_built()
	var b := ZoneHeightField.new(_valley())
	b.build()
	assert_eq(a.heights.to_byte_array().hex_encode().sha256_text(), b.heights.to_byte_array().hex_encode().sha256_text(),
			"the same layout gives the same ground")
	var lower: float = INF
	var higher: float = -INF
	for h: float in a.heights:
		lower = minf(lower, h)
		higher = maxf(higher, h)
	assert_true(higher - lower > 40.0, "valley and ridge: %.0f m of relief" % (higher - lower))


func test_the_edge_ridge_closes_the_outline() -> void:
	var field: ZoneHeightField = _valley_field_built()
	var edge: float = field.height_at(0.0, field.layout.playable_rect.position.y)
	var beyond: float = field.height_at(0.0, field.layout.playable_rect.position.y - 80.0)
	assert_true(beyond - edge > 20.0, "the ground rises at least 20 m right outside the playable area")


# --- Validator: one broken copy per rule ------------------------------------------------------

func test_the_tiny_layout_is_valid() -> void:
	var layout: ZoneLayout = _tiny_layout()
	assert_eq(_problems(layout), "", "the base of the broken copies is valid")
	var field := ZoneHeightField.new(layout)
	field.build()
	assert_eq("; ".join(ZoneLayoutValidator.check_field(field)), "", "and so is its relief")


func test_layout_rules_are_caught() -> void:
	var layout: ZoneLayout = _tiny_layout()
	layout.zone_id = &"Bad Name"
	assert_true(_problems(layout).contains("zone_id"), "the zone id must be an identifier")
	layout = _tiny_layout()
	layout.terrain_size_m = 300
	assert_true(_problems(layout).contains("multiple of 256"), "terrain in whole regions")
	layout = _tiny_layout()
	layout.playable_rect = Rect2(-200.0, -64.0, 400.0, 128.0)
	assert_true(_problems(layout).contains("not inside the terrain"), "playable area inside the terrain")
	layout = _tiny_layout()
	layout.playable_rect = Rect2(-120.0, -120.0, 240.0, 240.0)
	assert_true(_problems(layout).contains("the ridge needs"), "room for the ridge around the playable area")
	layout = _tiny_layout()
	layout.pois[0].position = Vector2(500.0, 0.0)
	assert_true(_problems(layout).contains("not inside the playable area"), "points of interest inside the zone")
	layout = _tiny_layout()
	var twin: LayoutPoi = layout.pois[0].duplicate() as LayoutPoi
	layout.pois.append(twin)
	assert_true(_problems(layout).contains("duplicated poi id"), "unique poi ids")
	layout = _tiny_layout()
	layout.pois[0].hub = &"elsewhere"
	assert_true(_problems(layout).contains("not in hub_order"), "a hub must be in the hub order")
	layout = _tiny_layout()
	layout.hub_order = PackedStringArray(["home", "ghosts"])
	assert_true(_problems(layout).contains("has no point of interest"), "a hub in the order needs points of interest")
	layout = _tiny_layout()
	layout.passes[0].position = Vector2(300.0, 0.0)
	assert_true(_problems(layout).contains("outside the playable area"), "passes inside the zone")
	layout = _tiny_layout()
	layout.default_arrival = &"nowhere"
	assert_true(_problems(layout).contains("default_arrival"), "the default arrival must exist")
	layout = _tiny_layout()
	layout.roads[0].points = PackedVector2Array([Vector2.ZERO])
	assert_true(_problems(layout).contains("fewer than two points"), "a road needs two points")
	layout = _tiny_layout()
	var area := LayoutArea.new()
	area.id = &"bad"
	layout.areas = [area]
	assert_true(_problems(layout).contains("fewer than three points"), "an area needs a polygon")


func test_relief_rules_are_caught() -> void:
	# Open outline: no ridge.
	var layout: ZoneLayout = _tiny_layout()
	layout.ridge_min_m = 0.0
	layout.ridge_max_m = 3.0
	var field := ZoneHeightField.new(layout)
	field.build()
	assert_true("; ".join(ZoneLayoutValidator.check_field(field)).contains("outline is open"), "a low ridge leaves the outline open")
	# A river with no ford under the road.
	layout = _tiny_layout()
	var river := LayoutRiver.new()
	river.id = &"deep"
	river.points = PackedVector2Array([Vector2(0, -60), Vector2(0, 60)])
	river.depth_m = 3.0
	layout.rivers = [river]
	field = ZoneHeightField.new(layout)
	field.build()
	assert_true("; ".join(ZoneLayoutValidator.check_field(field)).contains("deep water"), "a road through a river with no ford")
	river.ford_ranges = PackedVector2Array([Vector2(20.0, 100.0)])
	field = ZoneHeightField.new(layout)
	field.build()
	assert_false("; ".join(ZoneLayoutValidator.check_field(field)).contains("deep water"), "the same road over a ford is fine")
	# A point of interest in the water and one behind cliffs.
	layout = _tiny_layout()
	river = LayoutRiver.new()
	river.id = &"r"
	river.points = PackedVector2Array([Vector2(-60, 30), Vector2(60, 30)])
	layout.rivers = [river]
	field = ZoneHeightField.new(layout)
	field.build()
	assert_true("; ".join(ZoneLayoutValidator.check_field(field)).contains("in the water"), "a point of interest in the water")
	layout = _tiny_layout()
	var cliff := LayoutStroke.new()
	cliff.id = &"ring"
	cliff.mode = LayoutStroke.Mode.ADD
	cliff.height = 60.0
	cliff.width_m = 4.0
	cliff.falloff_m = 6.0
	var ring: PackedVector2Array = PackedVector2Array()
	for i: int in 13:
		ring.append(Vector2(10.0, 30.0) + Vector2.from_angle(TAU * float(i) / 12.0) * 20.0)
	cliff.points = ring
	layout.strokes = [cliff]
	field = ZoneHeightField.new(layout)
	field.build()
	var found: String = "; ".join(ZoneLayoutValidator.check_field(field))
	assert_true(found.contains("cannot be reached on foot"), "a point of interest walled in by cliffs: %s" % found)


# --- Review cameras (MUN-60) --------------------------------------------------------------------

func test_the_automatic_cameras_follow_the_rules_of_the_design() -> void:
	var field: ZoneHeightField = _valley_field_built()
	var layout: ZoneLayout = field.layout
	var cameras: Array[Dictionary] = ZoneReviewCameras.collect(layout, field)
	var names: Dictionary = {}
	for camera: Dictionary in cameras:
		assert_false(names.has(camera["name"]), "unique camera name %s" % camera["name"])
		names[camera["name"]] = true
	for poi: LayoutPoi in layout.pois:
		assert_true(names.has("auto_%s_approach" % poi.id) and names.has("auto_%s_aerial" % poi.id),
				"two cameras for %s: approach and three-quarter aerial" % poi.id)
	for zone_pass: LayoutPass in layout.passes:
		assert_true(names.has("auto_%s_pass" % zone_pass.id), "a camera for the pass %s" % zone_pass.id)
	for corner: String in ["nw", "ne", "se", "sw"]:
		assert_true(names.has("auto_corner_%s" % corner), "corner aerial %s" % corner)
	assert_true(names.has("auto_overhead"), "an overhead")
	var route: int = 0
	for key: String in names:
		if key.begins_with("auto_route_"):
			route += 1
	assert_true(route >= 4 and route <= 6, "one every 300 m along the main road (%d for 1.4 km)" % route)
	assert_eq(cameras.size(), layout.pois.size() * 2 + layout.passes.size() + 5 + route, "nothing else")


func test_camera_markers_look_at_their_target_even_straight_down() -> void:
	var layout: ZoneLayout = _tiny_layout()
	layout.auto_cameras = true
	var field := ZoneHeightField.new(layout)
	field.build()
	var parent := Node3D.new()
	ZoneReviewCameras.add_markers(parent, ZoneReviewCameras.collect(layout, field), field.height_at)
	var group: Node = parent.get_node("ScreenshotPoints")
	assert_true(group.get_child_count() >= 8, "the cameras of a tiny zone: %d" % group.get_child_count())
	for marker: Node in group.get_children():
		var xform: Transform3D = (marker as Marker3D).transform
		assert_true(xform.basis.is_finite() and absf(xform.basis.determinant() - 1.0) < 0.001,
				"%s has a proper rotation" % marker.name)
		assert_true(marker.has_meta(&"fov"), "%s carries its fov" % marker.name)
		assert_true(marker.is_in_group(&"screenshot_points"), "%s is in the group of the render tool" % marker.name)
	var overhead: Marker3D = group.get_node("auto_overhead") as Marker3D
	assert_true(overhead.transform.basis.z.dot(Vector3.UP) > 0.99, "the overhead looks straight down")
	parent.free()


# --- Plan view -------------------------------------------------------------------------------

func test_the_plan_view_draws_the_zone_and_lists_its_marks() -> void:
	var layout: ZoneLayout = _tiny_layout()
	var field := ZoneHeightField.new(layout)
	field.build()
	var image: Image = ZonePlanView.render(layout, field.height_at, 1.0)
	assert_eq(image.get_width(), 256, "one pixel per meter")
	var center: Vector2 = Vector2(10.0, 30.0) - layout.terrain_origin()
	var road: Vector2 = Vector2(0.0, 5.0) - layout.terrain_origin()
	assert_true(_close(image.get_pixelv(Vector2i(center)), ZonePlanView.POI_COLOR), "the point of interest is red")
	assert_true(_close(image.get_pixelv(Vector2i(road)), ZonePlanView.ROAD_COLORS[LayoutRoad.Kind.MAIN]), "the road is drawn")
	var description: Dictionary = ZonePlanView.describe(layout, 1.0)
	var ids: Array[String] = []
	for mark: Dictionary in description["marks"]:
		ids.append(mark["id"])
	assert_eq(ids, ["hut", "gate"], "marks of the plan")


# --- Whole build -----------------------------------------------------------------------------

func test_a_zone_builds_in_two_layers_with_a_stable_gameplay_hash() -> void:
	var layout: ZoneLayout = _tiny_layout(&"kit_test_build")
	# 512 m puts the corner of the terrain on the region grid, which the navigation tiles follow.
	layout.terrain_size_m = 512
	var hashes: Array[String] = []
	for attempt: int in 2:
		var builder := ZoneBuilder.new(layout)
		var ok: bool = await builder.run(tree)
		assert_true(ok, "the tiny zone builds without problems: %s" % "; ".join(builder.problems))
		assert_true(FileAccess.file_exists(builder.gameplay_path()), "gameplay layer saved")
		assert_true(FileAccess.file_exists(builder.visual_path()), "visual layer saved")
		hashes.append(await ZoneLayerHash.of_scene(builder.gameplay_path(), tree))
	assert_eq(hashes[0], hashes[1], "building twice gives the same gameplay layer")
	assert_eq(hashes[0].length(), 64, "a real hash")
	var builder := ZoneBuilder.new(layout)
	var gameplay: Node3D = (load(builder.gameplay_path()) as PackedScene).instantiate() as Node3D
	assert_not_null(gameplay.get_node_or_null("Terrain3D"), "the server layer has the terrain with collision")
	assert_eq(gameplay.get_node("SpawnPoints").get_child_count(), 4, "spawn points at the default arrival")
	assert_not_null(gameplay.get_node_or_null("Arrivals/gate_arrival"), "arrival marker")
	assert_not_null(gameplay.get_node_or_null("Passes/gate"), "pass marker")
	assert_not_null(gameplay.get_node_or_null("PointsOfInterest/hut"), "point of interest marker")
	assert_not_null(gameplay.get_node_or_null("Roads/road"), "road path")
	assert_not_null(gameplay.get_node_or_null("Limits/InvisibleLimits"), "boundary")
	assert_eq(gameplay.get_children().filter(func(n: Node) -> bool: return n is VisualInstance3D).size(), 0,
			"nothing that is only seen in the gameplay layer")
	gameplay.free()
	var visual: Node3D = (load(builder.visual_path()) as PackedScene).instantiate() as Node3D
	assert_not_null(visual.get_node_or_null("Sun"), "the visual layer has the light")
	assert_not_null(visual.get_node_or_null("WorldEnvironment"), "and the environment")
	visual.free()


func test_a_broken_layout_does_not_build() -> void:
	var layout: ZoneLayout = _tiny_layout(&"kit_test_broken")
	layout.default_arrival = &"nowhere"
	var builder := ZoneBuilder.new(layout)
	var ok: bool = await builder.run(tree)
	assert_false(ok, "it stops at the layout validation")
	assert_false(FileAccess.file_exists(builder.gameplay_path()), "and writes no scene")
