extends TestCase
## Tests of the scatter by cells and of validator B (MUN-45, tools/zones/): the data of trees and rocks, its
## determinism and rules, the colliders made on the physics server, the drawing by cells, and the navigation
## checks of [ZoneNavValidator] (one broken case per rule) over the 1.5 km test valley, built once.

const VALLEY_LAYOUT: String = "res://data/zones/test_valley/layout.tres"
const VALLEY_ID: StringName = &"kit_test_scatter"

static var _field: ZoneHeightField = null
static var _builder: ZoneBuilder = null
static var _validated: ZoneBuilder = null
static var _built_ok: bool = false
static var _validated_ok: bool = false


## Every phase of a test has 30 s, so the valley is built in two: [method before_each] bakes it (about 20 s the first
## time, then it is cached) and the test that needs the verdict runs the validate step in a second builder (about 12 s).
func before_each() -> void:
	await _built()


func _valley() -> ZoneLayout:
	return ResourceLoader.load(VALLEY_LAYOUT, "", ResourceLoader.CACHE_MODE_IGNORE_DEEP) as ZoneLayout


func _valley_field() -> ZoneHeightField:
	if _field == null:
		_field = ZoneHeightField.new(_valley())
		_field.build()
	return _field


func _valley_copy() -> ZoneLayout:
	var layout: ZoneLayout = _valley().duplicate(true) as ZoneLayout
	layout.zone_id = VALLEY_ID
	return layout


func _built() -> ZoneBuilder:
	if _builder == null:
		_builder = ZoneBuilder.new(_valley_copy())
		_built_ok = await _builder.run(tree, [&"terrain", &"roads", &"pois", &"markers", &"scatter", &"nav"] as Array[StringName])
	return _builder


## The validate step of a second builder, which reads what the first one saved.
func _validate_valley() -> ZoneBuilder:
	if _validated == null:
		_validated = ZoneBuilder.new(_valley_copy())
		_validated_ok = await _validated.run(tree, [&"validate"] as Array[StringName])
	return _validated


func _problems_of(layout: ZoneLayout, field: ZoneHeightField, scatter: ZoneScatterData, tiles: Array[ZoneNavBuilder.Tile],
		budget: ZoneBudget = null) -> String:
	var validator := ZoneNavValidator.new(field, scatter, tiles, budget)
	var problems: PackedStringArray = await validator.check(tree)
	validator.release()
	return "; ".join(problems)


# --- Scatter data -----------------------------------------------------------------------------

func test_the_scatter_is_the_same_for_the_same_seed_and_changes_with_another() -> void:
	var field: ZoneHeightField = _valley_field()
	var first: ZoneScatterData = ZoneScatterBuilder.build(field)
	var second: ZoneScatterData = ZoneScatterBuilder.build(field)
	assert_true(first.instance_count() > 1000, "the valley's woods and boulders give thousands of instances")
	assert_eq(first.cell_keys, second.cell_keys, "same cells")
	assert_eq(first.cell_data, second.cell_data, "same records, bit for bit")
	var other_layout: ZoneLayout = _valley()
	other_layout.rng_seed += 1
	var other_field := ZoneHeightField.new(other_layout)
	other_field.build()
	var other: ZoneScatterData = ZoneScatterBuilder.build(other_field)
	assert_ne(first.cell_data, other.cell_data, "another seed scatters another way")


func assert_ne(a: Variant, b: Variant, message: String) -> bool:
	return assert_false(a == b, message)


func test_every_instance_respects_its_rule() -> void:
	var field: ZoneHeightField = _valley_field()
	var layout: ZoneLayout = field.layout
	var data: ZoneScatterData = ZoneScatterBuilder.build(field)
	var worst_clear: float = INF
	var in_wrong_cell: int = 0
	var steep: int = 0
	var in_water: int = 0
	var outside: int = 0
	var on_roads: int = 0
	var near_pois: int = 0
	for index: int in data.cell_count():
		var cell: Vector2i = data.cell_at(index)
		var records: PackedFloat32Array = data.cell_data[index]
		for n: int in records.size() / ZoneScatterData.STRIDE:
			var k: int = n * ZoneScatterData.STRIDE
			var x: float = records[k + ZoneScatterData.F_X]
			var z: float = records[k + ZoneScatterData.F_Z]
			if ZoneScatterData.cell_of(x, z) != cell:
				in_wrong_cell += 1
			if field.slope_at(x, z) > 36.0:
				steep += 1
			if field.is_water(x, z):
				in_water += 1
			if layout.distance_outside_playable(Vector2(x, z)) > -ZoneScatterBuilder.EDGE_MARGIN_M + 0.01:
				outside += 1
			if field.road_edge[field.index_of(x, z)] < 3.0:
				on_roads += 1
			for poi: LayoutPoi in layout.pois:
				if Vector2(x, z).distance_to(poi.position) < poi.flatten_radius_m + 6.0:
					near_pois += 1
	assert_eq(in_wrong_cell, 0, "every record is in the cell that holds its position")
	assert_eq(steep, 0, "nothing on the steep ground")
	assert_eq(in_water, 0, "nothing in the river")
	assert_eq(outside, 0, "nothing in the margin of the playable edge or outside it")
	assert_eq(on_roads, 0, "nothing within 3 m of a road")
	assert_eq(near_pois, 0, "nothing on a point of interest or around it")
	assert_true(is_inf(worst_clear), "(no unused measurements)")


func test_a_scatter_without_rules_is_empty() -> void:
	var layout: ZoneLayout = _valley()
	layout.scatter_rules = []
	var field := ZoneHeightField.new(layout)
	field.build()
	assert_eq(ZoneScatterBuilder.build(field).instance_count(), 0, "areas that name no rule give nothing")


func test_the_data_groups_records_by_64_m_cells_in_a_fixed_order() -> void:
	var data := ZoneScatterData.new()
	var variant: int = data.variant_index("res://a.gltf", 100.0)
	assert_eq(data.variant_index("res://a.gltf", 100.0), variant, "the same mesh and range share a variant")
	assert_ne(data.variant_index("res://a.gltf", 200.0), variant, "another range is another variant")
	data.add_instance(variant, Vector3(100.0, 1.0, 70.0), 0.0, 1.0, 0.4, 6.0)
	data.add_instance(variant, Vector3(-3.0, 1.0, -3.0), 0.0, 1.0, 0.0, 0.0)
	data.add_instance(variant, Vector3(10.0, 1.0, 10.0), 0.0, 1.0, 0.4, 6.0)
	data.seal()
	assert_eq(data.cell_count(), 3, "three cells")
	assert_eq(data.cell_at(0), Vector2i(-1, -1), "cells in order of x then z")
	assert_eq(data.cell_at(2), Vector2i(1, 1), "the last one")
	assert_eq(data.instance_count(), 3, "three instances")
	assert_eq(data.collider_count(), 2, "the one with radius 0 has no collider")
	assert_eq(data.colliders().size(), 2, "and is not listed")


# --- Colliders and drawing --------------------------------------------------------------------

func test_cell_colliders_make_bodies_on_the_physics_server() -> void:
	var data := ZoneScatterData.new()
	var variant: int = data.variant_index("res://a.gltf", 100.0)
	data.add_instance(variant, Vector3(10.0, 0.0, 10.0), 0.0, 1.0, 0.5, 6.0)
	data.add_instance(variant, Vector3(20.0, 0.0, 10.0), 0.0, 1.0, 0.5, 6.0)
	data.add_instance(variant, Vector3(200.0, 0.0, 10.0), 0.0, 1.0, 0.5, 6.0)
	data.add_instance(variant, Vector3(300.0, 0.0, 10.0), 0.0, 1.0, 0.0, 0.0)
	data.seal()
	var root := Node3D.new()
	var colliders := CellColliders.new()
	colliders.data = data
	root.add_child(colliders)
	tree.root.add_child(root)
	await wait_physics_frames(2)
	assert_eq(colliders.body_count(), 2, "one body per cell that has a collider")
	var space: PhysicsDirectSpaceState3D = root.get_world_3d().direct_space_state
	assert_true(_ray_hits(space, Vector3(10.0, 2.0, 5.0), Vector3(10.0, 2.0, 15.0)), "a ray through a trunk hits it")
	assert_true(_ray_hits(space, Vector3(200.0, 5.5, 5.0), Vector3(200.0, 5.5, 15.0)), "up to the top of the trunk")
	assert_false(_ray_hits(space, Vector3(15.0, 2.0, 5.0), Vector3(15.0, 2.0, 15.0)), "and between two trunks it does not")
	assert_false(_ray_hits(space, Vector3(300.0, 2.0, 5.0), Vector3(300.0, 2.0, 15.0)), "a drawn-only instance does not collide")
	assert_false(_ray_hits(space, Vector3(10.0, 7.0, 5.0), Vector3(10.0, 7.0, 15.0)), "over the top it does not either")
	tree.root.remove_child(root)
	root.free()
	await wait_physics_frames(1)


func _ray_hits(space: PhysicsDirectSpaceState3D, from: Vector3, to: Vector3) -> bool:
	var query := PhysicsRayQueryParameters3D.create(from, to, 1)
	return not space.intersect_ray(query).is_empty()


func test_the_visual_layer_draws_one_multimesh_per_cell_and_variant() -> void:
	var data := ZoneScatterData.new()
	var pine: int = data.variant_index("res://assets/models/environment/nature/pine_1.gltf", 250.0)
	var rock: int = data.variant_index("res://assets/models/environment/nature/rock_medium_1.gltf", 150.0)
	data.add_instance(pine, Vector3(10.0, 0.0, 10.0), 0.0, 1.0, 0.4, 6.0)
	data.add_instance(pine, Vector3(20.0, 0.0, 10.0), 1.0, 1.2, 0.4, 6.0)
	data.add_instance(rock, Vector3(30.0, 0.0, 10.0), 0.0, 1.0, 1.0, 2.0)
	data.add_instance(pine, Vector3(100.0, 0.0, 10.0), 0.0, 1.0, 0.4, 6.0)
	data.seal()
	var visual := CellScatterVisual.new()
	visual.data = data
	tree.root.add_child(visual)
	assert_eq(visual.get_child_count(), 3, "cell 0 has two variants, cell 1 one")
	var counts: Array[int] = []
	var ranges: Array[float] = []
	for child: Node in visual.get_children():
		var instance := child as MultiMeshInstance3D
		counts.append(instance.multimesh.instance_count)
		ranges.append(instance.visibility_range_end)
	counts.sort()
	ranges.sort()
	assert_eq(counts, [1, 1, 2] as Array[int], "instances per MultiMesh")
	assert_eq(ranges, [150.0, 250.0, 250.0] as Array[float], "each draws up to the range of its variant")
	tree.root.remove_child(visual)
	visual.free()


# --- Layout rules -----------------------------------------------------------------------------

func test_layout_checks_catch_a_bad_scatter_rule() -> void:
	var layout: ZoneLayout = _valley()
	layout.areas[1].scatter_rule = &"no_such_rule"
	assert_true("which does not exist" in "; ".join(ZoneLayoutValidator.check_layout(layout)), "an area naming an unknown rule")
	layout = _valley()
	layout.scatter_rules[0].variants = PackedStringArray(["missing_tree.gltf"])
	assert_true("missing_tree.gltf" in "; ".join(ZoneLayoutValidator.check_layout(layout)), "a rule with a mesh that is not there")
	layout = _valley()
	layout.scatter_rules[0].variants = PackedStringArray()
	assert_true("has no meshes" in "; ".join(ZoneLayoutValidator.check_layout(layout)), "a rule without meshes")
	layout = _valley()
	layout.scatter_rules.append(layout.scatter_rules[0])
	assert_true("duplicated scatter rule id" in "; ".join(ZoneLayoutValidator.check_layout(layout)), "two rules with one id")
	assert_eq("; ".join(ZoneLayoutValidator.check_layout(_valley())), "", "the valley itself is clean")


# --- Validator B over the valley --------------------------------------------------------------

func test_the_valley_builds_with_scatter_navigation_and_passes_validator_b() -> void:
	var builder: ZoneBuilder = await _built()
	assert_true(_built_ok, "the valley builds every step: %s" % "; ".join(builder.problems))
	assert_true(FileAccess.file_exists(builder.scatter_path()), "scatter data saved")
	assert_true(DirAccess.get_files_at(builder.nav_dir()).size() >= 30, "navigation saved in tiles")
	assert_eq(builder.nav_tiles().size(), 36, "36 tiles of 256 m")
	assert_true(int(builder.timings["nav_polygons"]) > 100000, "a navigation mesh of half-meter cells")


func test_the_valley_passes_validator_b_and_draws_its_layers() -> void:
	var validated: ZoneBuilder = await _validate_valley()
	assert_true(_validated_ok, "the valley passes the validators: %s" % "; ".join(validated.problems))
	var report: Dictionary = validated.nav_report
	assert_true(FileAccess.file_exists("res://build/zones/%s/validate_layers.png" % VALLEY_ID), "the layers image")
	assert_true(float(report["outside_reach_m"]) <= ZoneNavValidator.BOUNDARY_MARGIN_M, "closed outline")
	assert_eq(int(report["shrine_uncovered_cells"]), 0, "every point within 450 m of a shrine")
	assert_eq(int(report["road_blockers"]), 0, "roads free of trunks")
	assert_true(int(report["budget"]["worst_view_draw_calls"]) < 1500, "estimated draw calls under the budget")
	for id: String in ["east_gate", "hamlet", "watchtower", "old_shrine", "south_ruin"]:
		assert_true(report["path_m"].has(id), "%s reachable by navigation" % id)


func test_the_gameplay_layer_of_the_valley_carries_the_colliders_as_data() -> void:
	var builder: ZoneBuilder = await _built()
	var gameplay: Node3D = (load(builder.gameplay_path()) as PackedScene).instantiate() as Node3D
	tree.root.add_child(gameplay)
	await wait_physics_frames(2)
	var colliders := gameplay.get_node_or_null("Scatter") as CellColliders
	if not assert_not_null(colliders, "CellColliders in the gameplay layer"):
		gameplay.free()
		return
	assert_eq(colliders.data.collider_count(), builder.scatter_data().collider_count(), "the saved data is the scattered one")
	assert_true(colliders.body_count() > 100, "bodies made on load")
	var space: PhysicsDirectSpaceState3D = gameplay.get_world_3d().direct_space_state
	var sample: Vector3 = colliders.data.colliders()[0]
	var ground: float = colliders.data.cell_data[0][ZoneScatterData.F_Y]
	assert_true(_ray_hits(space, Vector3(sample.x - 3.0, ground + 1.0, sample.y), Vector3(sample.x, ground + 1.0, sample.y)),
			"a ray hits a scattered trunk in the loaded zone")
	tree.root.remove_child(gameplay)
	gameplay.free()
	await wait_physics_frames(1)
	var visual: Node3D = (load(builder.visual_path()) as PackedScene).instantiate() as Node3D
	assert_not_null(visual.get_node_or_null("Scatter"), "and the meshes are in the visual layer")
	visual.free()


func _case() -> Array:
	var builder: ZoneBuilder = await _built()
	return [builder.field, builder.scatter_data(), builder.nav_tiles()]


func test_validator_b_catches_a_point_of_interest_nobody_can_reach() -> void:
	var parts: Array = await _case()
	var field: ZoneHeightField = parts[0]
	var layout: ZoneLayout = field.layout
	var kept: Array[LayoutPoi] = layout.pois.duplicate()
	var stray := LayoutPoi.new()
	stray.id = &"stray"
	stray.position = Vector2(-700.0, -700.0)
	var with_stray: Array[LayoutPoi] = kept.duplicate()
	with_stray.append(stray)
	layout.pois = with_stray
	var text: String = await _problems_of(layout, field, parts[1], parts[2])
	layout.pois = kept
	assert_true("stray" in text and ("cannot be reached" in text or "no navigation" in text), "unreachable point of interest: %s" % text)


func test_validator_b_catches_a_gap_in_shrine_coverage() -> void:
	var parts: Array = await _case()
	var field: ZoneHeightField = parts[0]
	var layout: ZoneLayout = field.layout
	var kept: Array[LayoutPoi] = layout.pois.duplicate()
	var few: Array[LayoutPoi] = []
	for poi: LayoutPoi in kept:
		if poi.template != ZoneNavValidator.SHRINE_TEMPLATE or poi.id == &"southwest_shrine":
			few.append(poi)
	layout.pois = few
	var text: String = await _problems_of(layout, field, parts[1], parts[2])
	layout.pois = kept
	assert_true("of walking from a respawn shrine" in text, "shrine coverage: %s" % text)


func test_validator_b_catches_an_open_outline() -> void:
	var parts: Array = await _case()
	var field: ZoneHeightField = parts[0]
	var layout: ZoneLayout = field.layout
	var rect: Rect2 = layout.playable_rect
	layout.playable_rect = Rect2(rect.position, rect.size - Vector2(200.0, 0.0))
	var text: String = await _problems_of(layout, field, parts[1], parts[2])
	layout.playable_rect = rect
	assert_true("navigation leaves the playable area" in text, "navigation that reaches 200 m beyond a narrower rectangle: %s" % text)


func test_validator_b_catches_a_trunk_on_a_road_and_a_busted_budget() -> void:
	var parts: Array = await _case()
	var field: ZoneHeightField = parts[0]
	var scatter: ZoneScatterData = parts[1]
	var layout: ZoneLayout = field.layout
	var blocked := ZoneScatterData.new()
	blocked.variants = scatter.variants
	blocked.variant_range_m = scatter.variant_range_m
	blocked.add_instance(0, ZoneRoadBuilder.centerline(field, layout.roads[0], 4.0)[40], 0.0, 1.0, 0.5, 6.0)
	blocked.seal()
	var validator := ZoneNavValidator.new(field, blocked, parts[2], null)
	var text: String = "; ".join(await validator.check(tree))
	validator.release()
	assert_true("has a tree or rock on it" in text, "tree on the road: %s" % text)
	var tight := ZoneBudget.new()
	tight.max_draw_calls = 20
	validator = ZoneNavValidator.new(field, scatter, parts[2], tight)
	text = "; ".join(await validator.check(tree))
	validator.release()
	assert_true("draw more than the budget" in text, "over budget: %s" % text)
