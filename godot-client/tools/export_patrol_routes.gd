extends SceneTree
## Exports the fort patrol routes and NPC spawner post bindings of a world
## scene as versioned JSON for the Go simulation (M6-3A): the patrol_points
## markers grouped by metadata route (world-space positions, scene order)
## and every npc_spawners marker of a fort (position, facing yaw, bound
## patrol route, npc id). The Go loader embeds the file, so the Go patrol
## routes are the scene's own data, never a hand-copied table.
##
## Usage (from eldmark-online/, without a window):
## [codeblock]
## godot --headless --path godot-client -s res://tools/export_patrol_routes.gd -- \
##     --scene=res://scenes/world/zones/vado_gris/vado_gris.tscn \
##     --out=../go-zone-server/internal/game/testdata/vado_patrol_routes.json
## [/codeblock]
##
## Format (versioned; the Go loader refuses other versions):
## { "format": "eldmark-patrol-routes", "version": 1, "source": <scene>,
##   "godot": <version>, "routes": [ { "name": "hollow_north",
##     "points": [ { "name": "PatrolNorth1", "pos": [x,y,z] }, ... ] } ],
##   "spawners": [ { "name": "HollowSpawner1", "fort": "Fuerte",
##     "npc_id": "hollow", "route": "", "pos": [x,y,z], "yaw": <rad> } ] }
## Exit code: 0 on success, 1 on any error.

const _DEFAULT_SCENE: String = "res://scenes/world/zones/vado_gris/vado_gris.tscn"
const _DEFAULT_OUT: String = "res://tools/generated/vado_patrol_routes.json"
const _FORMAT: String = "eldmark-patrol-routes"
const _VERSION: int = 1


func _initialize() -> void:
	_run()


func _run() -> void:
	await process_frame
	var scene_path: String = _DEFAULT_SCENE
	var out_path: String = _DEFAULT_OUT
	for argument: String in OS.get_cmdline_user_args():
		if argument.begins_with("--scene="):
			scene_path = argument.trim_prefix("--scene=")
		elif argument.begins_with("--out="):
			out_path = argument.trim_prefix("--out=")
	if not ResourceLoader.exists(scene_path):
		printerr("scene not found: %s" % scene_path)
		quit(1)
		return
	var packed: PackedScene = load(scene_path)
	if packed == null:
		printerr("scene failed to load: %s" % scene_path)
		quit(1)
		return
	var root: Node = packed.instantiate()
	if root == null:
		printerr("scene instantiate failed")
		quit(1)
		return
	get_root().add_child(root)
	await process_frame

	var route_order: Array = []
	var route_points: Dictionary = {}
	var spawners: Array = []
	for node: Node in get_nodes_in_group("patrol_points"):
		if not (node is Node3D):
			continue
		var route: String = str(node.get_meta("route", ""))
		if route.is_empty():
			continue
		if not route_points.has(route):
			route_points[route] = []
			route_order.append(route)
		var p: Vector3 = (node as Node3D).global_position
		route_points[route].append({"name": str(node.name), "pos": [p.x, p.y, p.z]})
	for node: Node in get_nodes_in_group("npc_spawners"):
		if not (node is Node3D):
			continue
		var p2: Vector3 = (node as Node3D).global_position
		var fwd: Vector3 = -(node as Node3D).global_transform.basis.z
		fwd.y = 0.0
		var yaw: float = atan2(-fwd.x, -fwd.z) if fwd.length_squared() > 1e-8 else 0.0
		var rv: Variant = node.get("patrol_route")
		var route2: String = str(rv) if rv != null else ""
		var nv: Variant = node.get("npc_id")
		var npc_id: String = str(nv) if nv != null else ""
		spawners.append({
			"name": str(node.name),
			"fort": _fort_ancestor(node),
			"npc_id": npc_id,
			"route": route2,
			"pos": [p2.x, p2.y, p2.z],
			"yaw": yaw,
		})
	var routes_out: Array = []
	for route: String in route_order:
		routes_out.append({"name": route, "points": route_points[route]})
	var out: Dictionary = {
		"format": _FORMAT,
		"version": _VERSION,
		"source": scene_path,
		"godot": str(Engine.get_version_info().get("string", "")),
		"routes": routes_out,
		"spawners": spawners,
	}
	var absolute: String = ProjectSettings.globalize_path(out_path)
	DirAccess.make_dir_recursive_absolute(absolute.get_base_dir())
	var file: FileAccess = FileAccess.open(absolute, FileAccess.WRITE)
	if file == null:
		printerr("cannot write %s" % absolute)
		quit(1)
		return
	file.store_string(JSON.stringify(out, "  "))
	file.close()
	print("PATROL_ROUTES_EXPORTED routes=%d spawners=%d out=%s" % [routes_out.size(), spawners.size(), absolute])
	root.queue_free()
	await process_frame
	quit(0)


func _fort_ancestor(node: Node) -> String:
	var cur: Node = node.get_parent()
	while cur != null:
		if cur.is_in_group("fortresses"):
			return str(cur.name)
		cur = cur.get_parent()
	return ""
