extends SceneTree
## Review tool: loads a zone and saves a capture from each Marker3D of the group
## "screenshot_points", with the render metrics of that view (FPS, draw calls,
## primitives and visible objects).
##
## Needs a window (not headless). Usage from the project root:
## [codeblock]
## godot --path . -s res://tools/render/render_screenshot_points.gd -- --out=C:/ruta/build/vado_gris
## [/codeblock]
## Options: [code]--zone=<id>[/code] (a zone of the catalog or one built by the zone kit in
## [code]build/zones/<id>/generated/[/code]: its gameplay and visual layers are both loaded),
## [code]--scene=res://...tscn[/code] (by default Vado Gris),
## [code]--only=<name>[/code] (a single view), [code]--no-capsules[/code] (without the
## 1.8 m red capsules placed at spawn points and at key places as a scale
## reference). Captures are saved as [code]<out>/<name>.png[/code] and the metrics in
## [code]<out>/metricas.txt[/code] and, as JSON for the zone bench, in [code]<out>/metrics.json[/code].

const DEFAULT_SCENE: String = "res://scenes/world/zones/vado_gris/vado_gris.tscn"
const SCREENSHOT_GROUP: StringName = &"screenshot_points"
const SPAWN_GROUP: StringName = &"spawn_points"
## Frames to wait after moving the camera (shadows, LOD and the terrain clipmap).
const SETTLE_FRAMES: int = 24
## Frames measured per view for the metrics.
const MEASURE_FRAMES: int = 90
## Extra scale reference points (capsules), in zone coordinates.
const EXTRA_CAPSULES: Array[Vector3] = [
	Vector3(0.0, 0.0, -56.0), Vector3(-1.2, 0.0, 56.0), Vector3(-56.0, 0.0, 0.0),
	Vector3(-24.0, 0.0, 0.0), Vector3(-104.0, 0.0, 2.0), Vector3(-6.0, 0.0, -6.0),
]

var _out_dir: String = ""
var _scene_path: String = DEFAULT_SCENE
var _visual_scene_path: String = ""
var _zone_id: String = ""
var _only: String = ""
var _capsules: bool = true


func _initialize() -> void:
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--out="):
			_out_dir = arg.trim_prefix("--out=").replace("\\", "/")
		elif arg.begins_with("--scene="):
			_scene_path = arg.trim_prefix("--scene=")
		elif arg.begins_with("--zone="):
			_zone_id = arg.trim_prefix("--zone=")
		elif arg.begins_with("--only="):
			_only = arg.trim_prefix("--only=")
		elif arg == "--no-capsules":
			_capsules = false
	if _out_dir.is_empty():
		_out_dir = ProjectSettings.globalize_path("res://build/screenshots")
	if not _zone_id.is_empty() and not _resolve_zone(_zone_id):
		printerr("No scene found for the zone '%s' (build it with tools/zones/build_zone.gd)" % _zone_id)
		quit(1)
		return
	_run()


func _run() -> void:
	await process_frame
	if DisplayServer.get_name() == "headless":
		printerr("Esta herramienta necesita ventana: ejecútala sin --headless.")
		quit(1)
		return
	DisplayServer.window_set_vsync_mode(DisplayServer.VSYNC_DISABLED)
	Engine.max_fps = 0
	DirAccess.make_dir_recursive_absolute(_out_dir)

	var scene: PackedScene = load(_scene_path) as PackedScene
	if scene == null:
		printerr("No se pudo cargar %s" % _scene_path)
		quit(1)
		return
	var zone: Node3D = scene.instantiate() as Node3D
	root.add_child(zone)
	if not _visual_scene_path.is_empty():
		var visual: PackedScene = load(_visual_scene_path) as PackedScene
		if visual != null:
			root.add_child(visual.instantiate())
	var camera := Camera3D.new()
	camera.name = "CamaraRevision"
	camera.far = 1200.0
	root.add_child(camera)
	camera.current = true
	if _capsules:
		_add_capsules(zone)
	var metrics: Array[Dictionary] = []

	var report: PackedStringArray = PackedStringArray()
	report.append("Escena: %s  |  ventana %s  |  %s" % [_scene_path,
			DisplayServer.window_get_size(), RenderingServer.get_video_adapter_name()])
	report.append("vista | fps medios | ms/fotograma | llamadas de dibujo | primitivas | objetos")
	var markers: Array[Node] = get_nodes_in_group(SCREENSHOT_GROUP)
	if markers.is_empty():
		printerr("La escena no tiene nodos en el grupo %s" % SCREENSHOT_GROUP)
	for node: Node in markers:
		var marker: Node3D = node as Node3D
		if marker == null or (not _only.is_empty() and marker.name != _only):
			continue
		camera.global_transform = marker.global_transform
		camera.fov = float(marker.get_meta(&"fov", 60.0))
		for _i: int in SETTLE_FRAMES:
			await process_frame
		var frame_ms: float = 0.0
		var draw_calls: float = 0.0
		var primitives: float = 0.0
		var objects: float = 0.0
		var started: int = Time.get_ticks_usec()
		for _i: int in MEASURE_FRAMES:
			await process_frame
			draw_calls += Performance.get_monitor(Performance.RENDER_TOTAL_DRAW_CALLS_IN_FRAME)
			primitives += Performance.get_monitor(Performance.RENDER_TOTAL_PRIMITIVES_IN_FRAME)
			objects += Performance.get_monitor(Performance.RENDER_TOTAL_OBJECTS_IN_FRAME)
		frame_ms = float(Time.get_ticks_usec() - started) / 1000.0 / MEASURE_FRAMES
		await RenderingServer.frame_post_draw
		var image: Image = root.get_texture().get_image()
		var path: String = _out_dir.path_join("%s.png" % marker.name)
		var error: Error = image.save_png(path)
		var line: String = "%s | %.0f | %.2f | %.0f | %.0f | %.0f" % [marker.name, 1000.0 / frame_ms,
				frame_ms, draw_calls / MEASURE_FRAMES, primitives / MEASURE_FRAMES, objects / MEASURE_FRAMES]
		report.append(line)
		metrics.append({"view": String(marker.name), "fps": snappedf(1000.0 / frame_ms, 0.1),
				"frame_ms": snappedf(frame_ms, 0.01), "draw_calls": roundi(draw_calls / MEASURE_FRAMES),
				"primitives": roundi(primitives / MEASURE_FRAMES), "objects": roundi(objects / MEASURE_FRAMES)})
		print("%s -> %s (%s)" % [line, path, error_string(error)])
	var file: FileAccess = FileAccess.open(_out_dir.path_join("metricas.txt"), FileAccess.WRITE)
	if file != null:
		file.store_string("\n".join(report) + "\n")
		file.close()
	var json: FileAccess = FileAccess.open(_out_dir.path_join("metrics.json"), FileAccess.WRITE)
	if json != null:
		json.store_string(JSON.stringify({"scene": _scene_path, "visual_scene": _visual_scene_path,
				"adapter": RenderingServer.get_video_adapter_name(), "window": str(DisplayServer.window_get_size()),
				"views": metrics}, "  "))
		json.close()
	quit(0)


## Finds the scenes of a zone: the ones of its [ZoneDefinition] if it has a gameplay scene, otherwise
## the layers built by the zone kit. False if there are none.
func _resolve_zone(zone_id: String) -> bool:
	var definition: ZoneDefinition = ZoneCatalog.zone(StringName(zone_id))
	if definition != null and not definition.gameplay_scene.is_empty():
		_scene_path = definition.gameplay_scene
		_visual_scene_path = definition.visual_scene
		return true
	var base: String = "res://build/zones/%s/generated/%s" % [zone_id, zone_id]
	if FileAccess.file_exists(base + "_gameplay.tscn"):
		_scene_path = base + "_gameplay.tscn"
		_visual_scene_path = base + "_visual.tscn" if FileAccess.file_exists(base + "_visual.tscn") else ""
		return true
	return false


## 1.8 m red capsules (the size of PlayerCharacter) as a scale reference.
func _add_capsules(zone: Node3D) -> void:
	var mesh := CapsuleMesh.new()
	mesh.radius = 0.4
	mesh.height = 1.8
	var material := StandardMaterial3D.new()
	material.albedo_color = Color(0.85, 0.15, 0.12)
	mesh.material = material
	var points: Array[Vector3] = []
	for node: Node in get_nodes_in_group(SPAWN_GROUP):
		points.append((node as Node3D).global_position)
	var space: PhysicsDirectSpaceState3D = zone.get_world_3d().direct_space_state
	for extra: Vector3 in (EXTRA_CAPSULES if _scene_path == DEFAULT_SCENE else []):
		var query := PhysicsRayQueryParameters3D.create(extra + Vector3(0.0, 80.0, 0.0),
				extra + Vector3(0.001, -40.0, 0.0), 1)
		var hit: Dictionary = space.intersect_ray(query)
		if not hit.is_empty():
			points.append(hit["position"])
	for point: Vector3 in points:
		var capsule := MeshInstance3D.new()
		capsule.mesh = mesh
		capsule.position = point + Vector3(0.0, 0.9, 0.0)
		root.add_child(capsule)
