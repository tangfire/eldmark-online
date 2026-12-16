extends SceneTree
## Exports the collision geometry of a world scene as versioned JSON for the
## Go-side simulation (M6-1B: the Go Zone must query the SAME shapes the
## Godot character physics walks on — ground heights, ramps, walls, crates,
## the gate — instead of a hand-copied flat courtyard).
##
## Usage (from eldmark-online/, without a window):
## [codeblock]
## godot --headless --path godot-client -s res://tools/export_collision_geometry.gd -- \
##     --scene=res://scenes/world/zones/vado_gris/vado_gris.tscn \
##     --out=../go-zone-server/internal/game/testdata/vado_gris_collision.json
## [/codeblock]
##
## Format (versioned; the Go loader refuses other versions):
## [codeblock]
## { "format": "tickfire-collision", "version": 1, "source": <scene path>,
##   "godot": <version string>,
##   "shapes": [ { "path": <node path>, "body": <collision object name>,
##       "groups": [...], "layer": <int>, "mask": <int>,
##       "origin": [x,y,z], "basis_cols": [9 floats]   # basis vectors X,Y,Z: p_world = origin + X*px + Y*py + Z*pz
##       "shape": { "type": "box|capsule|cylinder|sphere|convex|concave|plane",
##                  ... type params } }, ... ] }
## [/codeblock]
##
## Every CollisionShape3D under the instantiated scene is recorded in world
## space (instance transforms composed; basis exported as the three local-axis
## vectors), sorted by node path so re-exports
## are diff-stable. Dynamic bodies (the fort gate) keep their group so the
## Go side can recompute their layers per owner/broken state — the exporter
## records the pose/shape, not the live gameplay state.
##
## The Terrain3D ground is a GDExtension (native physics, no scene nodes):
## its heightfield is SAMPLED from Terrain3DData.get_height on a regular
## grid and exported as "heightfield" {origin[x,z], step, width, depth,
## heights[]} (row-major, heights in metres, rounded to mm). The Go side
## derives slopes/normals from the grid by finite differences.
## Exit code: 0 on success, 1 on any error.

const _DEFAULT_SCENE: String = "res://scenes/world/zones/vado_gris/vado_gris.tscn"
const _DEFAULT_OUT: String = "res://tools/generated/vado_gris_collision.json"
const _FORMAT: String = "tickfire-collision"
const _VERSION: int =1


func _initialize() -> void:
	_run()


func _run() -> void:
	await process_frame
	var scene_path: String = _DEFAULT_SCENE
	var out_path: String = _DEFAULT_OUT
	var terrain_bounds := [-160.0, -160.0, 160.0, 160.0] # x0, z0, x1, z1
	var terrain_step: float = 1.0
	for argument: String in OS.get_cmdline_user_args():
		if argument.begins_with("--scene="):
			scene_path = argument.trim_prefix("--scene=")
		elif argument.begins_with("--out="):
			out_path = argument.trim_prefix("--out=")
		elif argument.begins_with("--terrain-bounds="):
			var parts: PackedStringArray = argument.trim_prefix("--terrain-bounds=").split(",")
			if parts.size() != 4:
				printerr("--terrain-bounds=x0,z0,x1,z1")
				quit(1)
				return
			terrain_bounds = []
			for part: String in parts:
				terrain_bounds.append(float(part))
		elif argument.begins_with("--terrain-step="):
			terrain_step = float(argument.trim_prefix("--terrain-step="))

	var packed: PackedScene = load(scene_path)
	if packed == null:
		printerr("No se pudo cargar la escena: %s" % scene_path)
		quit(1)
		return
	var zone: Node = packed.instantiate()
	root.add_child(zone)
	await physics_frame
	await physics_frame

	var shapes: Array = []
	_collect(zone, shapes)
	shapes.sort_custom(func(a: Dictionary, b: Dictionary) -> bool:
		return str(a["path"]) < str(b["path"]))

	var document := {
		"format": _FORMAT,
		"version": _VERSION,
		"source": scene_path,
		"godot": Engine.get_version_info().string,
		"shape_count": shapes.size(),
		"shapes": shapes,
	}
	var heightfield := _sample_heightfield(zone, terrain_bounds, terrain_step)
	if heightfield.is_empty():
		printerr("No Terrain3D heightfield found in %s" % scene_path)
		quit(1)
		return
	document["heightfield"] = heightfield
	var json := JSON.stringify(document, "\t")
	var directory: String = out_path.get_base_dir()
	if directory != "" and not DirAccess.dir_exists_absolute(directory):
		DirAccess.make_dir_recursive_absolute(directory)
	var file := FileAccess.open(out_path, FileAccess.WRITE)
	if file == null:
		printerr("No se pudo escribir %s (%s)" % [out_path,
				error_string(FileAccess.get_open_error())])
		quit(1)
		return
	file.store_string(json)
	file.close()

	var by_type: Dictionary = {}
	for entry: Dictionary in shapes:
		var kind: String = (entry["shape"] as Dictionary)["type"]
		by_type[kind] = int(by_type.get(kind, 0)) +1
	print("Exportadas %d formas + malla de alturas %dx%d (%.2f m) desde %s -> %s (%s)" % [
		shapes.size(), int(heightfield["width"]), int(heightfield["depth"]),
		float(heightfield["step"]), scene_path, out_path, JSON.stringify(by_type)])
	zone.free()
	quit(0)


## Samples the Terrain3D ground (GDExtension, no collision nodes) on a
## regular grid: {origin: [x0, z0], step, width, depth, heights[]} with
## heights in metres rounded to millimetres (row-major: index = j*width+i
## at world (x0 + i*step, z0 + j*step)).
func _sample_heightfield(zone: Node, bounds: Array, step: float) -> Dictionary:
	var terrain: Node = zone.find_child("Terrain3D", true, false)
	if terrain == null:
		return {}
	var data: Variant = terrain.get("data")
	if data == null:
		printerr("Terrain3D has no data")
		return {}
	var x0: float = float(bounds[0])
	var z0: float = float(bounds[1])
	var x1: float = float(bounds[2])
	var z1: float = float(bounds[3])
	var width: int = int(round((x1 - x0) / step)) + 1
	var depth: int = int(round((z1 - z0) / step)) +1
	var heights: Array = []
	heights.resize(width * depth)
	for j in depth:
		var z: float = z0 + j * step
		for i in width:
			var x: float = x0 + i * step
			var h: float = float(data.call("get_height", Vector3(x, 0.0, z)))
			heights[j * width + i] = snappedf(h, 0.001)
	return {"origin": [x0, z0], "step": step, "width": width, "depth": depth,
		"heights": heights}


## Recursive walk: every CollisionShape3D records its world transform and
## the owning CollisionObject3D's layer/mask/groups.
func _collect(node: Node, out: Array) -> void:
	if node is CollisionShape3D:
		var shape_node := node as CollisionShape3D
		var entry := _entry_for(shape_node)
		if not entry.is_empty():
			out.append(entry)
	for child: Node in node.get_children():
		_collect(child, out)


func _entry_for(shape_node: CollisionShape3D) -> Dictionary:
	if shape_node.shape == null:
		return {} # editor placeholder
	var body: CollisionObject3D = null
	var cursor: Node = shape_node
	while cursor != null:
		if cursor is CollisionObject3D:
			body = cursor
			break
		cursor = cursor.get_parent()
	if body == null:
		return {} # shapes outside a physics body carry no layer info
	var kind: String = _shape_params(shape_node.shape)
	if kind.is_empty():
		printerr("Forma no soportada en %s (%s)" % [
			shape_node.get_path(), shape_node.shape.get_class()])
		quit(1)
		return {}
	var xf: Transform3D = shape_node.global_transform
	return {
		"path": str(shape_node.get_path()),
		"body": body.name,
		"groups": body.get_groups().map(func(g): return str(g)),
		"layer": body.collision_layer,
		"mask": body.collision_mask,
		"origin": [xf.origin.x, xf.origin.y, xf.origin.z],
		# The three basis vectors (local axes in world space): p_world =
		# origin + X*px + Y*py + Z*pz (verified against the ramp routes).
		"basis_cols": [
			xf.basis.x.x, xf.basis.x.y, xf.basis.x.z,
			xf.basis.y.x, xf.basis.y.y, xf.basis.y.z,
			xf.basis.z.x, xf.basis.z.y, xf.basis.z.z,
		],
		"shape": _shape_dict(shape_node.shape),
	}


## Type tag used for dispatch; "" means unsupported (fatal).
func _shape_params(shape: Shape3D) -> String:
	match shape.get_class():
		"BoxShape3D":
			return "box"
		"CapsuleShape3D":
			return "capsule"
		"CylinderShape3D":
			return "cylinder"
		"SphereShape3D":
			return "sphere"
		"ConvexPolygonShape3D":
			return "convex"
		"ConcavePolygonShape3D":
			return "concave"
		"WorldBoundaryShape3D":
			return "plane"
		_:
			return ""


func _shape_dict(shape: Shape3D) -> Dictionary:
	match shape.get_class():
		"BoxShape3D":
			var box := shape as BoxShape3D
			return {"type": "box", "size": [box.size.x, box.size.y, box.size.z]}
		"CapsuleShape3D":
			var capsule := shape as CapsuleShape3D
			return {"type": "capsule", "radius": capsule.radius,
				"height": capsule.height}
		"CylinderShape3D":
			# Godot4's CylinderShape3D is a uniform cylinder (no top/bottom
			# radii like Godot3): radius + height.
			var cylinder := shape as CylinderShape3D
			return {"type": "cylinder", "radius": cylinder.radius,
				"height": cylinder.height}
		"SphereShape3D":
			var sphere := shape as SphereShape3D
			return {"type": "sphere", "radius": sphere.radius}
		"ConvexPolygonShape3D":
			var convex := shape as ConvexPolygonShape3D
			var points: Array = []
			for point: Vector3 in convex.get_points():
				points.append([point.x, point.y, point.z])
			return {"type": "convex", "points": points}
		"ConcavePolygonShape3D":
			var concave := shape as ConcavePolygonShape3D
			var faces: PackedVector3Array = concave.get_faces()
			var vertices: Array = []
			for point: Vector3 in faces:
				vertices.append([point.x, point.y, point.z])
			return {"type": "concave", "vertices": vertices}
		"WorldBoundaryShape3D":
			var plane := shape as WorldBoundaryShape3D
			var n: Vector3 = plane.normal
			return {"type": "plane", "normal": [n.x, n.y, n.z],
				"distance": plane.distance}
		_:
			return {}
