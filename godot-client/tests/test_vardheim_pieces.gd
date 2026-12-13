extends TestCase
## Own pieces of Vardheim (ART-22): longhouse, runestone, palisade section and gate, Pillar of Granvik.
## Each scene loads, has the size the design asks for, its detail levels, a simple collision body, its realm
## materials resolved from the project (not the importer's default white) and a triangle budget.

const DIR: String = "res://scenes/world/pieces/"
## The gallery with the Village sample lives with the preview scenes: it depends on a script of tools/, which
## the client export leaves out.
const GALLERY: String = "res://scenes/tests/vardheim_gallery.tscn"
## piece -> [min size, max size] of the full-detail model (meters, Godot axes: x width, y height, z depth)
const SIZES: Dictionary = {
	"longhouse": [Vector3(15.0, 5.0, 7.0), Vector3(18.5, 7.5, 9.5)],
	"runestone": [Vector3(1.2, 3.2, 0.4), Vector3(2.4, 3.7, 1.4)],
	"palisade_section": [Vector3(3.8, 4.4, 1.2), Vector3(4.4, 5.7, 2.4)],
	"palisade_gate": [Vector3(10.0, 6.5, 1.0), Vector3(12.5, 8.5, 2.8)],
	"granvik_pillar": [Vector3(5.0, 8.0, 5.0), Vector3(6.5, 10.0, 6.5)],
}
const MAX_TRIANGLES_LOD0: int = 2500
const KIT_MATERIALS: Array[String] = ["vard_log", "vard_plank", "vard_roof", "vard_stone", "vard_rune", "vard_pillar"]

var _world: Node3D


func before_each() -> void:
	_world = Node3D.new()
	tree.root.add_child(_world)


func after_each() -> void:
	if is_instance_valid(_world):
		_world.get_parent().remove_child(_world)
		_world.queue_free()
	await wait_process_frames()


func _piece(piece: String) -> Node3D:
	var node: Node3D = (load(DIR + piece + ".tscn") as PackedScene).instantiate() as Node3D
	_world.add_child(node)
	return node


func _meshes(root: Node, suffix: String) -> Array[MeshInstance3D]:
	var found: Array[MeshInstance3D] = []
	for node: Node in root.find_children("*" + suffix, "MeshInstance3D", true, false):
		found.append(node as MeshInstance3D)
	return found


func _triangles(mi: MeshInstance3D) -> int:
	return mi.mesh.get_faces().size() / 3


func test_sizes_match_the_design() -> void:
	for piece: String in SIZES:
		var root: Node3D = _piece(piece)
		var lods: Array[MeshInstance3D] = _meshes(root, "_LOD0")
		if not assert_eq(lods.size(), 1, "%s has one LOD0" % piece):
			continue
		var box: AABB = lods[0].get_aabb()
		var lo: Vector3 = (SIZES[piece] as Array)[0]
		var hi: Vector3 = (SIZES[piece] as Array)[1]
		assert_true(box.size.x >= lo.x and box.size.x <= hi.x, "%s width %.2f in [%.1f, %.1f]" % [piece, box.size.x, lo.x, hi.x])
		assert_true(box.size.y >= lo.y and box.size.y <= hi.y, "%s height %.2f in [%.1f, %.1f]" % [piece, box.size.y, lo.y, hi.y])
		assert_true(box.size.z >= lo.z and box.size.z <= hi.z, "%s depth %.2f in [%.1f, %.1f]" % [piece, box.size.z, lo.z, hi.z])
		# the origin is at ground level: the piece does not float, and does not bury more than its foot
		assert_true(box.position.y > -1.0 and box.position.y < 0.05, "%s sits on the ground (%.2f)" % [piece, box.position.y])


func test_longhouse_roof_comes_down_almost_to_the_ground() -> void:
	# The signature of Vardheim (docs/zones/hondal.md): the gable roof eave is below 1.2 m, not above the head.
	var root: Node3D = _piece("longhouse")
	var lod0: MeshInstance3D = _meshes(root, "_LOD0")[0]
	var lowest_roof_y: float = 100.0
	var mesh: Mesh = lod0.mesh
	for surface: int in mesh.get_surface_count():
		var material: Material = mesh.surface_get_material(surface)
		if material == null or material.resource_name != "vard_roof":
			continue
		for v: Vector3 in mesh.surface_get_arrays(surface)[Mesh.ARRAY_VERTEX]:
			lowest_roof_y = minf(lowest_roof_y, v.y)
	assert_true(lowest_roof_y < 1.2, "roof eave at %.2f m" % lowest_roof_y)


func test_detail_levels_and_triangle_budget() -> void:
	for piece: String in SIZES:
		var root: Node3D = _piece(piece)
		var lod0: Array[MeshInstance3D] = _meshes(root, "_LOD0")
		var lod1: Array[MeshInstance3D] = _meshes(root, "_LOD1")
		if lod0.is_empty():
			continue
		var tris0: int = _triangles(lod0[0])
		assert_true(tris0 <= MAX_TRIANGLES_LOD0, "%s LOD0 has %d triangles" % [piece, tris0])
		if piece == "runestone":
			assert_true(lod1.is_empty(), "the runestone is one level")
			continue
		if assert_eq(lod1.size(), 1, "%s has a LOD1" % piece):
			assert_true(_triangles(lod1[0]) < tris0, "%s LOD1 is lighter than LOD0" % piece)


func test_piece_lod_sets_the_visibility_ranges() -> void:
	var root: Node3D = _piece("longhouse")
	await wait_process_frames()
	var lod0: MeshInstance3D = _meshes(root, "_LOD0")[0]
	var lod1: MeshInstance3D = _meshes(root, "_LOD1")[0]
	assert_true(lod0.visibility_range_end > 0.0, "LOD0 has an end range")
	assert_near(lod1.visibility_range_begin, lod0.visibility_range_end, 0.001, "LOD1 starts where LOD0 ends")
	assert_eq(lod1.visibility_range_end, 0.0, "LOD1 has no far limit")
	assert_eq(lod0.visibility_range_fade_mode, GeometryInstance3D.VISIBILITY_RANGE_FADE_SELF, "fade")


## The zone scenes instance these pieces and the server loads them (it needs the collisions), so no
## piece may reach into the client, the UI or the audio (same rule as test_architecture).
func test_pieces_do_not_depend_on_the_client() -> void:
	var forbidden: Array[String] = ["res://scripts/client/", "res://scenes/client/", "res://scenes/ui/",
			"res://assets/audio/", "res://assets/animations/"]
	for piece: String in SIZES:
		var seen: Dictionary = {}
		var pending: Array[String] = [DIR + piece + ".tscn"]
		while not pending.is_empty():
			var path: String = pending.pop_back()
			if seen.has(path):
				continue
			seen[path] = true
			for dep: String in ResourceLoader.get_dependencies(path):
				# get_dependencies returns "uid::type::path" or a plain path.
				var parts: PackedStringArray = dep.split("::")
				pending.append(parts[parts.size() - 1])
		for path: String in seen:
			for prefix: String in forbidden:
				assert_false(path.begins_with(prefix), "%s depends on %s" % [piece, path])


func test_collisions_are_simple_static_bodies() -> void:
	for piece: String in SIZES:
		var root: Node3D = _piece(piece)
		var bodies: Array[Node] = root.find_children("*", "StaticBody3D", true, false)
		if not assert_true(not bodies.is_empty(), "%s has a collision body" % piece):
			continue
		for body: Node in bodies:
			var shapes: Array[Node] = body.find_children("*", "CollisionShape3D", true, false)
			assert_true(not shapes.is_empty(), "%s: %s has shapes" % [piece, body.name])
			for shape: Node in shapes:
				var s: Shape3D = (shape as CollisionShape3D).shape
				assert_true(s != null and (s is ConvexPolygonShape3D or s is ConcavePolygonShape3D or s is BoxShape3D), "%s: %s has a mesh shape" % [piece, body.name])
				if s is ConcavePolygonShape3D:
					assert_true((s as ConcavePolygonShape3D).get_faces().size() / 3 <= 100, "%s: %s collision is simple" % [piece, body.name])


func test_materials_come_from_the_project() -> void:
	for piece: String in SIZES:
		var root: Node3D = _piece(piece)
		var seen: Dictionary = {}
		for node: Node in root.find_children("*", "MeshInstance3D", true, false):
			var mesh: Mesh = (node as MeshInstance3D).mesh
			for surface: int in mesh.get_surface_count():
				var material: Material = mesh.surface_get_material(surface)
				if not assert_not_null(material, "%s: %s surface %d has a material" % [piece, node.name, surface]):
					continue
				seen[material.resource_name] = material
		for material_name: String in seen:
			var material: Material = seen[material_name]
			assert_true(material.resource_path.begins_with("res://assets/models/environment/custom/vardheim/materials/"), "%s: %s is the project material (%s)" % [piece, material_name, material.resource_path])
			if material_name in KIT_MATERIALS:
				assert_not_null((material as StandardMaterial3D).albedo_texture, "%s: %s has its texture" % [piece, material_name])


func test_gate_leaves_swing_from_the_hinges_and_coals_glow() -> void:
	var gate: Node3D = _piece("palisade_gate")
	var left: Node3D = gate.find_child("GateLeafL", true, false) as Node3D
	var right: Node3D = gate.find_child("GateLeafR", true, false) as Node3D
	if assert_not_null(left, "left leaf") and assert_not_null(right, "right leaf"):
		assert_near(left.position.x, -2.0, 0.01, "left hinge")
		assert_near(right.position.x, 2.0, 0.01, "right hinge")
		var box: AABB = (left as MeshInstance3D).get_aabb()
		assert_true(box.position.x > -0.1 and box.end.x > 1.5, "the left leaf runs from its hinge toward the center")
	assert_eq(gate.find_children("GateLeaves", "StaticBody3D", true, false).size(), 1, "closed leaves collide on their own body")
	var pillar: Node3D = _piece("granvik_pillar")
	var brazier: MeshInstance3D = pillar.find_child("Brazier", true, false) as MeshInstance3D
	if assert_not_null(brazier, "the brazier node"):
		var glows: bool = false
		for surface: int in brazier.mesh.get_surface_count():
			var material: StandardMaterial3D = brazier.mesh.surface_get_material(surface) as StandardMaterial3D
			glows = glows or (material != null and material.emission_enabled)
		assert_true(glows, "the coals have an emissive material")


func test_gallery_scene_loads_with_the_village_sample() -> void:
	var gallery: Node = (load(GALLERY) as PackedScene).instantiate()
	_world.add_child(gallery)
	for node_name: String in ["Longhouse", "Runestone", "GranvikPillar", "PalisadeGate", "PalisadeSection", "VillageHouse", "ScaleFigure", "ShadeFill", "LonghouseFigure", "GateFigure"]:
		assert_not_null(gallery.get_node_or_null(node_name), "gallery node %s" % node_name)


func test_textures_are_small_and_credited_as_own() -> void:
	var licenses: String = FileAccess.get_file_as_string("res://assets/LICENSES.md")
	assert_true(licenses.contains("custom/vardheim"), "LICENSES.md records the Vardheim pieces")
	var dir: String = "res://assets/models/environment/custom/vardheim/textures/"
	for file: String in DirAccess.get_files_at(dir):
		if not file.ends_with(".png"):
			continue
		var size: Vector2 = (load(dir + file) as Texture2D).get_size()
		assert_true(size.x <= 1024.0 and size.y <= 1280.0, "%s is %dx%d" % [file, int(size.x), int(size.y)])
