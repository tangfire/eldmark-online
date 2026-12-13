extends SceneTree
## Animation frames of a quadruped creature (ART-78), for the strips the user approves.
##
## Builds a neutral stage (gray background, 0.5 m checkered floor (64 px per 2x2 squares of a meter), key light), puts the creature on it and, for
## each clip, saves every frame (30 fps) from two cameras: a side one and a front three-quarter one. The
## frames go to <out>/<clip>/<camera>_NNN.png; `tools/quality/compose_creature.py` joins them into strips,
## a GIF and an MP4 per clip. It needs a window and a GPU (not headless). By hand:
##   godot --path . --resolution 960x540 --fixed-fps 30 -s res://tools/quality/sc_lobo.gd -- --out=C:/x/frames
##
## A 1.8 m gray silhouette stands next to the animal for scale (--no-scale hides it).
##
## Options: --out=<folder>, --scene=<creature scene> (default the wolf), --variant=gray|frost|ash,
## --only=<comma-separated clips>, --no-scale.

const FPS: float = 30.0
const DEFAULT_SCENE: String = "res://scenes/creatures/wolf_visual.tscn"

var _out: String = "build/lobo_frames"
var _scene_path: String = DEFAULT_SCENE
var _variant: String = "gray"
var _only: PackedStringArray = PackedStringArray()
var _scale_figure: bool = true
var _creature: CreatureVisual
var _cams: Dictionary = {}


func _initialize() -> void:
	for arg: String in OS.get_cmdline_user_args():
		if arg.begins_with("--out="):
			_out = arg.substr(6)
		elif arg.begins_with("--scene="):
			_scene_path = arg.substr(8)
		elif arg.begins_with("--variant="):
			_variant = arg.substr(10)
		elif arg == "--no-scale":
			_scale_figure = false
		elif arg.begins_with("--only="):
			_only = arg.substr(7).split(",", false)
	_build_stage()
	_run.call_deferred()


func _build_stage() -> void:
	var root: Node3D = Node3D.new()
	get_root().add_child(root)
	var env: Environment = Environment.new()
	env.background_mode = Environment.BG_COLOR
	env.background_color = Color(0.50, 0.53, 0.57)
	env.ambient_light_source = Environment.AMBIENT_SOURCE_COLOR
	env.ambient_light_color = Color(0.78, 0.80, 0.86)
	env.ambient_light_energy = 0.7
	env.tonemap_mode = Environment.TONE_MAPPER_FILMIC
	var we: WorldEnvironment = WorldEnvironment.new()
	we.environment = env
	root.add_child(we)
	var sun: DirectionalLight3D = DirectionalLight3D.new()
	sun.rotation_degrees = Vector3(-48.0, 38.0, 0.0)
	sun.light_energy = 1.25
	sun.shadow_enabled = true
	root.add_child(sun)
	var fill: DirectionalLight3D = DirectionalLight3D.new()
	fill.rotation_degrees = Vector3(-20.0, -140.0, 0.0)
	fill.light_energy = 0.35
	root.add_child(fill)
	var floor_mesh: MeshInstance3D = MeshInstance3D.new()
	var plane: PlaneMesh = PlaneMesh.new()
	plane.size = Vector2(24.0, 24.0)
	floor_mesh.mesh = plane
	var img: Image = Image.create(64, 64, false, Image.FORMAT_RGB8)
	for y: int in 64:
		for x: int in 64:
			var odd: bool = ((x / 32) + (y / 32)) % 2 == 1
			img.set_pixel(x, y, Color(0.42, 0.44, 0.47) if odd else Color(0.50, 0.52, 0.55))
	var mat: StandardMaterial3D = StandardMaterial3D.new()
	mat.albedo_texture = ImageTexture.create_from_image(img)
	mat.uv1_scale = Vector3(24.0, 24.0, 1.0)
	mat.texture_filter = BaseMaterial3D.TEXTURE_FILTER_NEAREST_WITH_MIPMAPS
	mat.roughness = 1.0
	floor_mesh.material_override = mat
	root.add_child(floor_mesh)
	var packed: PackedScene = load(_scene_path) as PackedScene
	_creature = packed.instantiate() as CreatureVisual
	_creature.variant = StringName(_variant)
	root.add_child(_creature)
	if _scale_figure:
		# 1.8 m reference figure (a capsule) beside the animal's head, away from the side camera.
		var figure: MeshInstance3D = MeshInstance3D.new()
		var capsule: CapsuleMesh = CapsuleMesh.new()
		capsule.radius = 0.24
		capsule.height = 1.8
		figure.mesh = capsule
		var figure_mat: StandardMaterial3D = StandardMaterial3D.new()
		figure_mat.albedo_color = Color(0.30, 0.34, 0.42)
		figure.material_override = figure_mat
		figure.position = Vector3(-1.2, 0.9, -1.8)
		root.add_child(figure)
	for cam_name: String in ["side", "front"]:
		var cam: Camera3D = Camera3D.new()
		cam.fov = 30.0
		root.add_child(cam)
		_cams[cam_name] = cam
	var side: Camera3D = _cams["side"]
	side.position = Vector3(4.7, 0.85, 0.0)
	side.look_at_from_position(side.position, Vector3(0.0, 0.62, 0.0))
	var front: Camera3D = _cams["front"]
	front.position = Vector3(3.3, 1.5, -3.5)
	front.look_at_from_position(front.position, Vector3(0.0, 0.62, 0.0))


func _run() -> void:
	await process_frame
	await process_frame
	var clip_names: PackedStringArray = _creature.clips()
	var lines: PackedStringArray = PackedStringArray()
	for clip_name: String in clip_names:
		if not _only.is_empty() and not _only.has(clip_name):
			continue
		var length: float = _creature.clip_length(StringName(clip_name))
		var frames: int = int(round(length * FPS)) + (0 if CreatureVisual.LOOPING_CLIPS.has(StringName(clip_name)) else 1)
		var dir: String = _out.path_join(clip_name)
		DirAccess.make_dir_recursive_absolute(dir)
		for i: int in frames:
			_creature.seek_clip(StringName(clip_name), float(i) / FPS)
			await process_frame
			for cam_name: String in _cams:
				var cam: Camera3D = _cams[cam_name]
				cam.make_current()
				await RenderingServer.frame_post_draw
				var image: Image = get_root().get_texture().get_image()
				image.save_png(dir.path_join("%s_%03d.png" % [cam_name, i]))
		lines.append("%s: %d frames, %.2f s" % [clip_name, frames, length])
	var f: FileAccess = FileAccess.open(_out.path_join("clips.txt"), FileAccess.WRITE)
	f.store_string("\n".join(lines) + "\n")
	f.close()
	print("sc_lobo done: ", ", ".join(lines))
	quit()
