extends SceneTree
## Views of the Vardheim pieces (ART-22) with the game's light: the gallery scene
## (scenes/tests/vardheim_gallery.tscn), a camera that orbits each piece at several angles, one
## overview and one close-up per piece. Needs a window and a GPU (not headless). By hand:
##   godot --path . --resolution 1280x720 -s res://tools/quality/sc_vardheim.gd -- --out=C:/x/vardheim
## Options: --out=<folder>, --only=<comma-separated pieces>.

const GALLERY: String = "res://scenes/tests/vardheim_gallery.tscn"
## piece node -> [target point, distance, height of the camera over the target, fov]
const VIEWS: Dictionary = {
	"Longhouse": [Vector3(-24.0, 2.0, 0.0), 24.0, 5.0, 40.0],
	"Runestone": [Vector3(-10.0, 1.7, 0.0), 8.5, 1.2, 38.0],
	"GranvikPillar": [Vector3(0.0, 3.6, -1.0), 20.0, 2.0, 40.0],
	"PalisadeGate": [Vector3(14.0, 3.0, 0.0), 19.0, 3.0, 40.0],
	"PalisadeSection": [Vector3(28.0, 2.4, 0.5), 11.0, 2.0, 40.0],
}
## yaw in degrees around the piece, 0 = from the front (+Z, where the piece faces)
const ANGLES: Dictionary = {"frente": 0.0, "tres_cuartos_izq": -40.0, "tres_cuartos_der": 40.0, "lateral": 90.0, "trasera": 180.0}

var _out: String = "build/vardheim"
var _only: PackedStringArray = PackedStringArray()
var _cam: Camera3D
var _gallery: Node


func _initialize() -> void:
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--out="):
			_out = arg.substr(6)
		elif arg.begins_with("--only="):
			_only = arg.substr(7).split(",", false)
	_gallery = (load(GALLERY) as PackedScene).instantiate()
	var gallery: Node = _gallery
	get_root().add_child(gallery)
	_cam = Camera3D.new()
	_cam.far = 400.0
	gallery.add_child(_cam)
	_run.call_deferred()


## Shows only `piece` among the five pieces (all of them when empty), so another piece does not get in the way.
func _isolate(piece: String) -> void:
	for name: String in VIEWS:
		(_gallery.get_node(name) as Node3D).visible = piece.is_empty() or name == piece


func _shoot(file_name: String) -> void:
	_cam.make_current()
	await process_frame
	await process_frame
	await RenderingServer.frame_post_draw
	get_root().get_texture().get_image().save_png(_out.path_join(file_name))


func _run() -> void:
	DirAccess.make_dir_recursive_absolute(_out)
	await process_frame
	await process_frame
	# overview: the whole row from the front
	if _only.is_empty() or _only.has("overview"):
		_cam.fov = 55.0
		_cam.look_at_from_position(Vector3(2.0, 9.0, 52.0), Vector3(2.0, 2.0, 0.0))
		await _shoot("vista_general.png")
		# comparison with the Village MegaKit sample behind the row
		_cam.fov = 45.0
		# the Village house (recolored with the realm materials) beside the longhouse door, same distance
		_cam.look_at_from_position(Vector3(-30.0, 3.4, 27.0), Vector3(-29.5, 2.4, 6.0))
		await _shoot("comparacion_kit_village.png")
	for piece: String in VIEWS:
		if not _only.is_empty() and not _only.has(piece):
			continue
		_isolate(piece)
		var v: Array = VIEWS[piece]
		var target: Vector3 = v[0]
		var dist: float = v[1]
		var height: float = v[2]
		_cam.fov = v[3]
		for angle_name: String in ANGLES:
			var yaw: float = deg_to_rad(ANGLES[angle_name])
			if piece == "Longhouse" and angle_name == "lateral":
				yaw = -yaw   # the pillar stands at the origin, on the other side
			var pos: Vector3 = target + Vector3(sin(yaw) * dist, height, cos(yaw) * dist)
			_cam.look_at_from_position(pos, target)
			await _shoot("%s_%s.png" % [piece.to_snake_case(), angle_name])
		# low hero angle, looking up
		var low: Vector3 = target + Vector3(sin(deg_to_rad(25.0)) * dist * 0.8, -target.y + 1.4, cos(deg_to_rad(25.0)) * dist * 0.8)
		_cam.look_at_from_position(low, target + Vector3(0.0, 0.8, 0.0))
		await _shoot("%s_contrapicado.png" % piece.to_snake_case())
	_isolate("")
	print("sc_vardheim done: ", _out)
	quit()
