class_name CreatureVisual
extends Node3D
## Visual body of a quadruped creature (ART-78): the imported model, its animation player and the recolors.
##
## The scene that uses it (for example `scenes/creatures/wolf_visual.tscn`) holds the glTF turned so the
## animal looks toward -Z, Godot's forward. This script only plays clips and picks the fur: it knows nothing
## about the AI or the server, and the clips never move the animal (the shared simulation does that).
## [br][br]
## Clip names are the ones of the small quadruped skeleton: [code]Idle[/code], [code]Walk[/code],
## [code]Trot[/code], [code]Run[/code] (the four loops), [code]Bite[/code], [code]Leap[/code], [code]Hit[/code],
## [code]Death[/code] and [code]Howl[/code]. At speed 1.0 the jaws of [code]Bite[/code] close at 0.45 s and the
## landing of [code]Leap[/code] happens at 0.70 s: the preparation times of the sheet in docs/npcs.md 3.3.
## [method play_locomotion] picks Walk, Trot or Run for a real speed and scales the playback with [constant DESIGN_SPEED].

## Clips that loop (Godot's importer loops them because they are authored as `*_Loop`, and drops the suffix).
const LOOPING_CLIPS: Array[StringName] = [&"Idle", &"Walk", &"Trot", &"Run"]
## Default blend time (s) when switching clips.
const BLEND: float = 0.15
## Design speed (m/s) of each travel gait of the wolf's small quadruped rig: the speed at which the planted foot of
## the clip does not move relative to the ground (stance travel / stance time). `tools/blender/build_wolf.py` builds
## the feet from these numbers and `tests/test_creature_visual.gd` checks them on the glb. Playing a gait at
## real speed / design speed keeps the feet from sliding.
const DESIGN_SPEED: Dictionary = {&"Walk": 0.48, &"Trot": 1.15, &"Run": 2.00}
## Limits of the playback scale of a gait, so that a very slow or very fast animal does not look frozen or frantic.
const MIN_PLAYBACK_SCALE: float = 0.5
const MAX_PLAYBACK_SCALE: float = 2.5
## Below this speed (m/s) the animal stands: Idle.
const STAND_SPEED: float = 0.1

## Family of the model, which picks the folder of the recolors.
@export var family: StringName = &"wolf"
## Fur variant: `gray`, `frost` (Vardheim) or `ash` (Askarra).
@export var variant: StringName = &"gray":
	set(value):
		variant = value
		if is_node_ready():
			_apply_variant()

var _player: AnimationPlayer = null
var _meshes: Array[MeshInstance3D] = []


func _ready() -> void:
	_player = _find_player(self)
	_collect_meshes(self)
	_apply_variant()
	if _player != null:
		for clip_name: StringName in _player.get_animation_list():
			if clip_name != &"RESET":
				var looping: bool = LOOPING_CLIPS.has(clip_name)
				_player.get_animation(clip_name).loop_mode = Animation.LOOP_LINEAR if looping else Animation.LOOP_NONE


## Names of the clips of the model.
func clips() -> PackedStringArray:
	var out: PackedStringArray = PackedStringArray()
	if _player == null:
		return out
	for clip_name: StringName in _player.get_animation_list():
		if clip_name != &"RESET":
			out.append(String(clip_name))
	return out


func has_clip(clip_name: StringName) -> bool:
	return _player != null and _player.has_animation(clip_name)


## Plays `clip_name` at `speed` (1.0 = authored). Returns false if the model has no such clip.
func play_clip(clip_name: StringName, speed: float = 1.0, blend: float = BLEND) -> bool:
	if not has_clip(clip_name):
		return false
	_player.speed_scale = 1.0
	_player.play(clip_name, blend, speed)
	return true


## The travel gait whose design speed is closest, in ratio, to `speed` (m/s); `Idle` when the animal stands.
static func gait_for_speed(speed: float) -> StringName:
	if speed < STAND_SPEED:
		return &"Idle"
	var best: StringName = &"Walk"
	var best_error: float = INF
	for gait: StringName in DESIGN_SPEED:
		var error: float = absf(log(speed / float(DESIGN_SPEED[gait])))
		if error < best_error:
			best_error = error
			best = gait
	return best


## Playback scale that makes `gait` cover the ground at `speed` (m/s) without sliding its feet, within the limits.
static func playback_scale(gait: StringName, speed: float) -> float:
	if not DESIGN_SPEED.has(gait):
		return 1.0
	return clampf(speed / float(DESIGN_SPEED[gait]), MIN_PLAYBACK_SCALE, MAX_PLAYBACK_SCALE)


## Plays the gait that fits `speed` (m/s) at the scaled playback speed and returns the clip played.
func play_locomotion(speed: float, blend: float = BLEND) -> StringName:
	var gait: StringName = gait_for_speed(speed)
	var scale: float = 1.0 if gait == &"Idle" else playback_scale(gait, speed)
	if _player == null:
		return gait
	if current_clip() != gait or not _player.is_playing():
		play_clip(gait, 1.0, blend)
	_player.speed_scale = scale
	return gait


func current_clip() -> StringName:
	return _player.current_animation if _player != null else &""


func clip_length(clip_name: StringName) -> float:
	return _player.get_animation(clip_name).length if has_clip(clip_name) else 0.0


## Jumps to `time` seconds of `clip_name` and holds there (for capture strips and tests).
func seek_clip(clip_name: StringName, time: float) -> void:
	if not has_clip(clip_name):
		return
	_player.play(clip_name, 0.0, 0.0)
	_player.seek(time, true)


func animation_player() -> AnimationPlayer:
	return _player


func skeleton() -> Skeleton3D:
	return _find_skeleton(self)


func _apply_variant() -> void:
	var path: String = "res://assets/models/creatures/%s/materials/%s_%s.tres" % [family, family, variant]
	if not ResourceLoader.exists(path):
		return
	var material: Material = load(path) as Material
	for mesh: MeshInstance3D in _meshes:
		for surface: int in mesh.get_surface_override_material_count():
			mesh.set_surface_override_material(surface, material)


func _collect_meshes(node: Node) -> void:
	if node is MeshInstance3D:
		_meshes.append(node as MeshInstance3D)
	for child: Node in node.get_children():
		_collect_meshes(child)


func _find_player(node: Node) -> AnimationPlayer:
	if node is AnimationPlayer:
		return node as AnimationPlayer
	for child: Node in node.get_children():
		var found: AnimationPlayer = _find_player(child)
		if found != null:
			return found
	return null


func _find_skeleton(node: Node) -> Skeleton3D:
	if node is Skeleton3D:
		return node as Skeleton3D
	for child: Node in node.get_children():
		var found: Skeleton3D = _find_skeleton(child)
		if found != null:
			return found
	return null
