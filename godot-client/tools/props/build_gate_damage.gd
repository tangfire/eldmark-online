extends SceneTree
## Generates the damage pieces of the fort gate (ART-17): a client-only scene,
## scenes/world/props/fort/fort_gate_damage.tscn, that [GateDamageView] instances under the gate's [code]Vista[/code]
## node at run time. The gate scene itself (fort_gate.tscn, shared with the server) is never touched.
##
## Usage:
## [codeblock]
## godot --headless --path . -s res://tools/props/build_gate_damage.gd
## [/codeblock]
## Deterministic (fixed seed). Three meshes of two surfaces each (assets/models/environment/custom/):
## [br]- [code]fort_gate_damage_splintered.tres[/code]: raw wood patches where blows landed, spikes of splinters and dark cracks
## (the gate under 66 % of its health);
## [br]- [code]fort_gate_damage_shattered.tres[/code]: holes through the planks with their torn rims and hanging boards (under 33 %);
## [br]- [code]fort_gate_damage_rubble.tres[/code]: planks, beams and splinters on the ground (the gate fallen).
## The pieces are in the gate's local frame (origin: center of the opening at ground level, plane x = 0, outside toward -X,
## height 4.3 m, half width 2 m) and on both faces. Vertex colors (sRGB) give each piece its tone; the materials are plain.

const CUSTOM_DIR: String = "res://assets/models/environment/custom"
const MATERIAL_DIR: String = "res://assets/materials/props"
const SCENE_PATH: String = "res://scenes/world/props/fort/fort_gate_damage.tscn"
const HEIGHT: float = 4.3
const HALF_WIDTH: float = 2.0
## Half thickness of a leaf (m): the pieces sit on its faces.
const FACE: float = 0.07

## Palette (vertex colors): raw wood under the weathered gray, the dark of a hole and old planks fallen on the ground.
const FRESH: Color = Color(0.90, 0.68, 0.40)
const DARK: Color = Color(0.07, 0.05, 0.04)
const AGED: Color = Color(0.40, 0.30, 0.21)

var _rng: RandomNumberGenerator = RandomNumberGenerator.new()
var _failed: bool = false


func _initialize() -> void:
	_rng.seed = 20261106
	var fresh_mat: Material = _material("gate_damage_fresh", 0.88)
	var dark_mat: Material = _material("gate_damage_dark", 1.0)
	var aged_mat: Material = _material("gate_damage_aged", 0.95)

	var splintered: ArrayMesh = _save_mesh(_build_splintered(), "fort_gate_damage_splintered.tres")
	var shattered: ArrayMesh = _save_mesh(_build_shattered(), "fort_gate_damage_shattered.tres")
	var rubble: ArrayMesh = _save_mesh(_build_rubble(), "fort_gate_damage_rubble.tres")

	var root := Node3D.new()
	root.name = "GateDamage"
	for entry: Array in [["Splintered", splintered, fresh_mat, dark_mat], ["Shattered", shattered, fresh_mat, dark_mat],
			["Rubble", rubble, aged_mat, fresh_mat]]:
		var mi := MeshInstance3D.new()
		mi.name = String(entry[0])
		mi.mesh = entry[1] as Mesh
		mi.set_surface_override_material(0, entry[2] as Material)
		mi.set_surface_override_material(1, entry[3] as Material)
		mi.visible = false
		root.add_child(mi)
	_save_scene(root, SCENE_PATH)
	print("[gate_damage] %s" % ("con errores" if _failed else "listo"))
	quit(1 if _failed else 0)


# --- The three stages -------------------------------------------------------------------------

# Surface 0: raw wood (patches and splinters). Surface 1: dark cracks.
func _build_splintered() -> ArrayMesh:
	var fresh := SurfaceTool.new()
	fresh.begin(Mesh.PRIMITIVE_TRIANGLES)
	var dark := SurfaceTool.new()
	dark.begin(Mesh.PRIMITIVE_TRIANGLES)
	# Where the blows landed: (z, y, size).
	var spots: Array[Vector3] = [Vector3(-1.05, 2.55, 1.05), Vector3(0.95, 1.65, 1.15), Vector3(-0.25, 3.4, 0.85),
			Vector3(0.45, 0.85, 0.9), Vector3(-1.45, 1.05, 0.7), Vector3(1.4, 3.05, 0.75)]
	for face: float in [-1.0, 1.0]:
		for spot: Vector3 in spots:
			_patch(fresh, face, spot.x, spot.y, spot.z, 0.035, FRESH)
			# A dark gash in the middle of the raw wood, so that it reads from afar.
			_patch(dark, face, spot.x, spot.y, spot.z * 0.5, 0.05, DARK)
			var spikes: int = 3 + _rng.randi() % 3
			for i: int in spikes:
				var angle: float = _rng.randf() * TAU
				var start := Vector3(face * FACE, spot.y + sin(angle) * spot.z * 0.35, spot.x + cos(angle) * spot.z * 0.35)
				var dir := Vector3(face * _rng.randf_range(0.8, 1.6), _rng.randf_range(-0.5, 0.5) + 0.2, _rng.randf_range(-0.7, 0.7)).normalized()
				_spike(fresh, start, dir, _rng.randf_range(0.22, 0.5), _rng.randf_range(0.03, 0.06), FRESH.lightened(0.08))
		# Cracks running between the patches.
		for i: int in spots.size() - 1:
			if Vector2(spots[i].x, spots[i].y).distance_to(Vector2(spots[i + 1].x, spots[i + 1].y)) < 2.2:
				_crack(dark, face, Vector2(spots[i].x, spots[i].y), Vector2(spots[i + 1].x, spots[i + 1].y), 0.035)
	return _commit([fresh, dark])


# Surface 0: torn rims, hanging boards and big splinters. Surface 1: the holes.
func _build_shattered() -> ArrayMesh:
	var fresh := SurfaceTool.new()
	fresh.begin(Mesh.PRIMITIVE_TRIANGLES)
	var dark := SurfaceTool.new()
	dark.begin(Mesh.PRIMITIVE_TRIANGLES)
	var holes: Array[Vector3] = [Vector3(-0.8, 1.9, 1.5), Vector3(0.9, 2.95, 1.3), Vector3(0.25, 0.95, 1.15)]
	for face: float in [-1.0, 1.0]:
		for hole: Vector3 in holes:
			# Rim of raw wood, hole behind it a little larger, and the hole itself.
			_patch(fresh, face, hole.x, hole.y, hole.z * 1.35, 0.05, FRESH.darkened(0.1))
			_patch(dark, face, hole.x, hole.y, hole.z * 0.92, 0.062, DARK)
			for i: int in 7:
				var angle: float = TAU * float(i) / 7.0 + _rng.randf() * 0.5
				var start := Vector3(face * (FACE + 0.04), hole.y + sin(angle) * hole.z * 0.5, hole.x + cos(angle) * hole.z * 0.5)
				var dir := Vector3(face * _rng.randf_range(0.6, 1.4), _rng.randf_range(-0.6, 0.6), _rng.randf_range(-0.6, 0.6)).normalized()
				_spike(fresh, start, dir, _rng.randf_range(0.35, 0.75), _rng.randf_range(0.05, 0.09), FRESH)
			# A board dangling from the top of the hole, hanging by one nail.
			var top := Vector3(face * (FACE + 0.05), hole.y + hole.z * 0.55, hole.x + _rng.randf_range(-0.2, 0.2))
			_board(fresh, top + Vector3(face * 0.08, -0.4, 0.0), Vector3(0.05, 0.9, 0.17), Basis(Vector3(1, 0, 0), _rng.randf_range(-0.25, 0.25)).rotated(Vector3(0, 0, 1), face * 0.18), AGED)
	return _commit([fresh, dark])


# Surface 0: planks and beams on the ground. Surface 1: splinters and raw heaps.
func _build_rubble() -> ArrayMesh:
	var aged := SurfaceTool.new()
	aged.begin(Mesh.PRIMITIVE_TRIANGLES)
	var fresh := SurfaceTool.new()
	fresh.begin(Mesh.PRIMITIVE_TRIANGLES)
	# Planks scattered around the threshold, more on the outside (-X), where the leaves fell.
	for i: int in 26:
		var length: float = _rng.randf_range(0.7, 2.3)
		var x: float = _rng.randf_range(-2.6, 1.2)
		var z: float = _rng.randf_range(-2.3, 2.3)
		var lift: float = 0.05 + (0.09 if _rng.randf() < 0.3 else 0.0)
		var yaw: float = _rng.randf() * PI
		var tilt: float = _rng.randf_range(-0.12, 0.12) + (0.0 if lift < 0.1 else 0.35)
		var basis: Basis = Basis(Vector3.UP, yaw) * Basis(Vector3(1, 0, 0), tilt)
		_board(aged, Vector3(x, lift, z), Vector3(length, 0.05, _rng.randf_range(0.13, 0.2)), basis, AGED.lerp(FRESH, _rng.randf() * 0.35))
	# Two broken cross beams and a chunk of the splintered posts.
	for i: int in 3:
		var beam_basis: Basis = Basis(Vector3.UP, _rng.randf_range(-0.5, 0.5) + (PI * 0.5 if i == 2 else 0.0))
		_board(aged, Vector3(_rng.randf_range(-2.0, -0.4), 0.11, _rng.randf_range(-1.2, 1.2)), Vector3(_rng.randf_range(1.2, 1.9), 0.18, 0.2), beam_basis, AGED.darkened(0.15))
	for i: int in 14:
		var base := Vector3(_rng.randf_range(-2.6, 1.0), 0.06, _rng.randf_range(-2.2, 2.2))
		var dir := Vector3(_rng.randf_range(-0.7, 0.7), _rng.randf_range(0.3, 1.0), _rng.randf_range(-0.7, 0.7)).normalized()
		_spike(fresh, base, dir, _rng.randf_range(0.2, 0.5), _rng.randf_range(0.04, 0.09), FRESH)
	# Heaps of splinters: low piles of fresh wood.
	for i: int in 5:
		_heap(fresh, Vector3(_rng.randf_range(-2.4, 0.6), 0.0, _rng.randf_range(-2.0, 2.0)), _rng.randf_range(0.25, 0.45))
	return _commit([aged, fresh])


# --- Shapes -----------------------------------------------------------------------------------

# A jagged patch in the YZ plane, on the face [param face] (-1 outside, +1 inside), extruded [param depth] m.
func _patch(st: SurfaceTool, face: float, z: float, y: float, size: float, depth: float, color: Color) -> void:
	# Taller than wide: the planks are vertical, so what breaks is a strip of them.
	var count: int = 15
	var ring: Array[Vector2] = []
	var sway: float = _rng.randf_range(-0.25, 0.25)
	for i: int in count:
		var angle: float = TAU * float(i) / float(count) + _rng.randf_range(-0.12, 0.12)
		var radius: float = size * 0.5 * _rng.randf_range(0.62, 1.12)
		var across: float = cos(angle) * radius * 0.62
		var along: float = sin(angle) * radius * 1.3
		ring.append(Vector2(z + across + along * sway, y + along))
	var x0: float = face * FACE
	var x1: float = face * (FACE + depth)
	var n_out: Vector3 = Vector3(face, 0.0, 0.0)
	st.set_color(color)
	var center_top := Vector3(x1, y, z)
	for i: int in count:
		var a: Vector2 = ring[i]
		var b: Vector2 = ring[(i + 1) % count]
		var ta := Vector3(x1, a.y, a.x)
		var tb := Vector3(x1, b.y, b.x)
		_tri(st, center_top, ta, tb, n_out)
		# Side wall.
		var ba := Vector3(x0, a.y, a.x)
		var bb := Vector3(x0, b.y, b.x)
		var side: Vector3 = ((ta + tb) * 0.5 - center_top)
		side.x = 0.0
		var wall_n: Vector3 = side.normalized()
		_tri(st, ba, bb, tb, wall_n)
		_tri(st, ba, tb, ta, wall_n)


# A pointed shard: a three-sided pyramid from [param start] along [param dir].
func _spike(st: SurfaceTool, start: Vector3, dir: Vector3, length: float, width: float, color: Color) -> void:
	var up: Vector3 = Vector3.UP if absf(dir.dot(Vector3.UP)) < 0.95 else Vector3.RIGHT
	var side: Vector3 = dir.cross(up).normalized() * width
	var lift: Vector3 = side.cross(dir).normalized() * width * 0.6
	var a: Vector3 = start + side
	var b: Vector3 = start - side * 0.5 + lift
	var c: Vector3 = start - side * 0.5 - lift
	var tip: Vector3 = start + dir * length
	st.set_color(color)
	_tri(st, a, b, tip, Vector3.ZERO)
	_tri(st, b, c, tip, Vector3.ZERO)
	_tri(st, c, a, tip, Vector3.ZERO)
	_tri(st, a, c, b, Vector3.ZERO)


# A thin dark line (a crack) from [param from] to [param to] ((z, y) pairs) on the face.
func _crack(st: SurfaceTool, face: float, from: Vector2, to: Vector2, half: float) -> void:
	var mid: Vector2 = (from + to) * 0.5 + Vector2(_rng.randf_range(-0.12, 0.12), _rng.randf_range(-0.12, 0.12))
	var points: Array[Vector2] = [from, mid, to]
	st.set_color(DARK)
	var x: float = face * (FACE + 0.012)
	for i: int in 2:
		var a: Vector2 = points[i]
		var b: Vector2 = points[i + 1]
		var along: Vector2 = (b - a).normalized()
		var across: Vector2 = Vector2(-along.y, along.x) * half
		var p0 := Vector3(x, a.y + across.y, a.x + across.x)
		var p1 := Vector3(x, a.y - across.y, a.x - across.x)
		var p2 := Vector3(x, b.y - across.y, b.x - across.x)
		var p3 := Vector3(x, b.y + across.y, b.x + across.x)
		_tri(st, p0, p1, p2, Vector3(face, 0, 0))
		_tri(st, p0, p2, p3, Vector3(face, 0, 0))


# A box of [param size] centered at [param center] with the orientation [param basis].
func _board(st: SurfaceTool, center: Vector3, size: Vector3, basis: Basis, color: Color) -> void:
	var h: Vector3 = size * 0.5
	var corners: Array[Vector3] = []
	for sx: float in [-1.0, 1.0]:
		for sy: float in [-1.0, 1.0]:
			for sz: float in [-1.0, 1.0]:
				corners.append(center + basis * Vector3(h.x * sx, h.y * sy, h.z * sz))
	# Corner index = (sx * 4) + (sy * 2) + sz with s in {0, 1}.
	var quads: Array[Array] = [[0, 1, 3, 2], [4, 6, 7, 5], [0, 4, 5, 1], [2, 3, 7, 6], [0, 2, 6, 4], [1, 5, 7, 3]]
	st.set_color(color)
	for q: Array in quads:
		_tri(st, corners[q[0]], corners[q[1]], corners[q[2]], Vector3.ZERO)
		_tri(st, corners[q[0]], corners[q[2]], corners[q[3]], Vector3.ZERO)
		# Backface too: the boards are thin and seen from both sides.
		_tri(st, corners[q[0]], corners[q[2]], corners[q[1]], Vector3.ZERO)
		_tri(st, corners[q[0]], corners[q[3]], corners[q[2]], Vector3.ZERO)


# A low pile of splinters: a squashed cone of shards.
func _heap(st: SurfaceTool, at: Vector3, radius: float) -> void:
	for i: int in 9:
		var angle: float = TAU * float(i) / 9.0 + _rng.randf()
		var dir := Vector3(cos(angle) * 1.2, _rng.randf_range(0.35, 0.8), sin(angle) * 1.2).normalized()
		_spike(st, at + Vector3(cos(angle), 0.0, sin(angle)) * radius * _rng.randf_range(0.0, 0.7) + Vector3(0, 0.03, 0), dir,
				radius * _rng.randf_range(0.7, 1.4), _rng.randf_range(0.03, 0.06), FRESH.darkened(_rng.randf() * 0.25))


func _tri(st: SurfaceTool, a: Vector3, b: Vector3, c: Vector3, hint: Vector3) -> void:
	# Winding so the front face looks along [param hint] when it is not zero (Godot: clockwise from the front).
	var normal: Vector3 = (c - a).cross(b - a)
	if hint != Vector3.ZERO and normal.dot(hint) < 0.0:
		var swap: Vector3 = b
		b = c
		c = swap
	st.add_vertex(a)
	st.add_vertex(b)
	st.add_vertex(c)


# --- Saving -----------------------------------------------------------------------------------

func _commit(tools: Array[SurfaceTool]) -> ArrayMesh:
	var mesh := ArrayMesh.new()
	for st: SurfaceTool in tools:
		st.generate_normals()
		st.commit(mesh)
	return mesh


func _save_mesh(mesh: ArrayMesh, file_name: String) -> ArrayMesh:
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(CUSTOM_DIR))
	mesh.resource_name = file_name.get_basename()
	var path: String = CUSTOM_DIR.path_join(file_name)
	var error: Error = ResourceSaver.save(mesh, path)
	if error != OK:
		_fail("No se pudo guardar %s (%s)" % [path, error_string(error)])
		return mesh
	print("malla: %s (%d vértices)" % [path, _vertex_count(mesh)])
	return load(path) as ArrayMesh


func _vertex_count(mesh: ArrayMesh) -> int:
	var total: int = 0
	for surface: int in mesh.get_surface_count():
		total += (mesh.surface_get_arrays(surface)[Mesh.ARRAY_VERTEX] as PackedVector3Array).size()
	return total


func _material(file_name: String, roughness: float) -> Material:
	var material := StandardMaterial3D.new()
	material.resource_name = file_name
	material.vertex_color_use_as_albedo = true
	material.vertex_color_is_srgb = true
	material.albedo_color = Color.WHITE
	material.roughness = roughness
	material.cull_mode = BaseMaterial3D.CULL_DISABLED
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(MATERIAL_DIR))
	var path: String = MATERIAL_DIR.path_join(file_name + ".tres")
	var error: Error = ResourceSaver.save(material, path)
	if error != OK:
		_fail("No se pudo guardar %s (%s)" % [path, error_string(error)])
		return material
	return load(path) as Material


func _save_scene(root: Node, path: String) -> void:
	for child: Node in root.get_children():
		child.owner = root
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(path.get_base_dir()))
	var packed := PackedScene.new()
	var error: Error = packed.pack(root)
	if error == OK:
		error = ResourceSaver.save(packed, path)
	if error != OK:
		_fail("No se pudo guardar %s (%s)" % [path, error_string(error)])
	else:
		print("pieza: %s" % path)
	root.free()


func _fail(message: String) -> void:
	_failed = true
	push_error(message)
