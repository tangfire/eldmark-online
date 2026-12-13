extends TestCase
## Wolf body with its own skeleton (ART-78): the imported model loads, has the small quadruped skeleton and the
## nine clips, the loops loop, no clip moves the animal across the ground, the recolors change the fur and
## the mesh stays light.

const WOLF_SCENE: String = "res://scenes/creatures/wolf_visual.tscn"
const CLIPS: Array[StringName] = [&"Idle", &"Walk", &"Trot", &"Run", &"Bite", &"Leap", &"Hit", &"Death", &"Howl"]
const REQUIRED_BONES: Array[String] = [
	"root", "hips", "spine", "chest", "neck", "head", "jaw", "tail1", "tail3",
	"upper_f_l", "lower_f_r", "foot_f_l", "upper_b_r", "lower_b_l", "foot_b_r",
]
const MAX_TRIANGLES: int = 2500
## Toe of each foot at rest in the skeleton's space (glTF axes: +Y up, +Z forward), the tip of the foot bone.
const TOES: Dictionary = {
	"foot_f_l": Vector3(0.17, 0.02, 0.52), "foot_f_r": Vector3(-0.17, 0.02, 0.52),
	"foot_b_l": Vector3(0.18, 0.02, -0.36), "foot_b_r": Vector3(-0.18, 0.02, -0.36),
}
## A planted foot may move this much (m) relative to the ground at the design speed.
const MAX_SLIDE: float = 0.03
## Authored length of the looping clips: frames / 30 s (the first pose is not repeated by an extra key).
const LOOP_LENGTHS: Dictionary = {&"Idle": 2.0, &"Walk": 1.2, &"Trot": 0.8, &"Run": 20.0 / 30.0}
## Hit shape declared by docs/npcs.md 8.1 for the quadruped (capsule along the body: radius, total length,
## height of its axis). The mesh must fit inside it.
const HIT_RADIUS: float = 0.45
const HIT_LENGTH: float = 2.7
const HIT_AXIS_HEIGHT: float = 0.70

var _world: Node3D
var _wolf: CreatureVisual


func before_each() -> void:
	_world = Node3D.new()
	tree.root.add_child(_world)
	_wolf = (load(WOLF_SCENE) as PackedScene).instantiate() as CreatureVisual
	_world.add_child(_wolf)
	await wait_process_frames()


func after_each() -> void:
	if is_instance_valid(_world):
		_world.get_parent().remove_child(_world)
		_world.queue_free()
	await wait_process_frames()


func test_skeleton_and_clips() -> void:
	var skeleton: Skeleton3D = _wolf.skeleton()
	if not assert_not_null(skeleton, "the model has a skeleton"):
		return
	for bone: String in REQUIRED_BONES:
		assert_true(skeleton.find_bone(bone) >= 0, "bone %s" % bone)
	for clip: StringName in CLIPS:
		assert_true(_wolf.has_clip(clip), "clip %s" % clip)
		assert_true(_wolf.clip_length(clip) > 0.3, "clip %s has length" % clip)


func test_loops() -> void:
	var player: AnimationPlayer = _wolf.animation_player()
	for clip: StringName in [&"Idle", &"Walk", &"Trot", &"Run"]:
		assert_eq(player.get_animation(clip).loop_mode, Animation.LOOP_LINEAR, "%s loops" % clip)
	for clip: StringName in [&"Bite", &"Leap", &"Hit", &"Death", &"Howl"]:
		assert_eq(player.get_animation(clip).loop_mode, Animation.LOOP_NONE, "%s plays once" % clip)


func test_loops_close_on_their_first_pose() -> void:
	var player: AnimationPlayer = _wolf.animation_player()
	for clip: StringName in LOOP_LENGTHS:
		var anim: Animation = player.get_animation(clip)
		assert_near(anim.length, float(LOOP_LENGTHS[clip]), 0.002, "%s lasts its authored frames" % clip)
		var checked: int = 0
		for track: int in anim.get_track_count():
			if anim.track_get_type(track) != Animation.TYPE_ROTATION_3D:
				continue
			checked += 1
			var first: Quaternion = anim.rotation_track_interpolate(track, 0.0)
			var last: Quaternion = anim.rotation_track_interpolate(track, anim.length)
			assert_true(first.angle_to(last) < 0.02, "%s track %d closes" % [clip, track])
		assert_true(checked >= 10, "%s checked %d rotation tracks" % [clip, checked])


## A loop must not hold its first pose for a frame (the exporter once started at frame 1 and the importer
## added a copy at 0): in a run, the front leg moves between the first two frames.
func test_run_does_not_stutter_at_the_loop_point() -> void:
	var anim: Animation = _wolf.animation_player().get_animation(&"Run")
	for track: int in anim.get_track_count():
		if anim.track_get_type(track) == Animation.TYPE_ROTATION_3D and str(anim.track_get_path(track)).ends_with("upper_f_l"):
			var a: Quaternion = anim.rotation_track_interpolate(track, 0.0)
			var b: Quaternion = anim.rotation_track_interpolate(track, 1.0 / 30.0)
			assert_true(a.angle_to(b) > 0.01, "Run moves in its first frame")
			return
	assert_true(false, "Run has an upper_f_l rotation track")


## docs/npcs.md 3.3: bite preparation 0.45 s, leap preparation 0.70 s, both at playback speed 1.0. The clip
## carries the contact on the frame where the jaws close; the length is the clip's own.
func test_bite_and_leap_lengths_match_the_sheet() -> void:
	assert_near(_wolf.clip_length(&"Bite"), 28.0 / 30.0, 0.002, "Bite length")
	assert_near(_wolf.clip_length(&"Leap"), 33.0 / 30.0, 0.002, "Leap length")
	var leap: Animation = _wolf.animation_player().get_animation(&"Leap")
	for track: int in leap.get_track_count():
		if leap.track_get_type(track) == Animation.TYPE_POSITION_3D:
			# Only the arc: the 6 m of the leap belong to the simulation, so `root` moves up and down, not forward.
			var peak: Vector3 = leap.position_track_interpolate(track, 0.54)
			assert_true(absf(peak.x) < 0.01 and absf(peak.z) < 0.01, "Leap arc is vertical only")
			assert_true(peak.y > 0.3, "Leap rises %.2f m" % peak.y)


## The server hits the animal with the capsule of docs/npcs.md 8.1; the mesh has to fit it or aiming at the head
## would miss.
func test_mesh_fits_the_declared_hit_shape() -> void:
	var mesh: MeshInstance3D = _first_mesh(_wolf)
	var box: AABB = mesh.get_aabb()
	var half_width: float = maxf(absf(box.position.x), absf(box.end.x))
	assert_true(half_width <= HIT_RADIUS, "half width %.2f inside the radius" % half_width)
	assert_true(box.size.z <= HIT_LENGTH + 0.05, "length %.2f inside the capsule" % box.size.z)
	assert_true(box.end.y <= HIT_AXIS_HEIGHT + HIT_RADIUS + 0.12, "top %.2f inside the capsule" % box.end.y)
	assert_true(box.size.z >= HIT_LENGTH - 0.5, "the capsule does not overshoot the animal by much")


func test_no_clip_moves_the_animal_across_the_ground() -> void:
	# Only `root` may carry a position track, and only the lunge and the fall use it (a few decimeters).
	var player: AnimationPlayer = _wolf.animation_player()
	for clip: StringName in CLIPS:
		var anim: Animation = player.get_animation(clip)
		for track: int in anim.get_track_count():
			if anim.track_get_type(track) != Animation.TYPE_POSITION_3D:
				continue
			var path: String = str(anim.track_get_path(track))
			var travel: float = 0.0
			var start: Vector3 = anim.position_track_interpolate(track, 0.0)
			for i: int in 20:
				var p: Vector3 = anim.position_track_interpolate(track, anim.length * float(i) / 19.0)
				travel = maxf(travel, p.distance_to(start))
			if clip in [&"Idle", &"Walk", &"Trot", &"Run", &"Hit", &"Howl"]:
				assert_true(travel < 0.15, "%s %s stays in place (%.2f m)" % [clip, path, travel])
			else:
				assert_true(travel < 0.9, "%s %s stays within the clip (%.2f m)" % [clip, path, travel])


func test_variants_recolor_the_fur() -> void:
	var mesh: MeshInstance3D = _first_mesh(_wolf)
	var textures: Array[String] = []
	for variant: StringName in [&"gray", &"frost", &"ash"]:
		_wolf.variant = variant
		var material: StandardMaterial3D = mesh.get_surface_override_material(0) as StandardMaterial3D
		if assert_not_null(material, "variant %s sets a material" % variant):
			textures.append(material.albedo_texture.resource_path)
	assert_eq(textures.size(), 3)
	assert_eq(textures.size(), _unique(textures).size(), "each variant has its own texture")


func test_mesh_is_light() -> void:
	var mesh: MeshInstance3D = _first_mesh(_wolf)
	var arrays: Array = mesh.mesh.surface_get_arrays(0)
	var indices: PackedInt32Array = arrays[Mesh.ARRAY_INDEX]
	assert_true(indices.size() / 3 <= MAX_TRIANGLES, "triangles %d" % (indices.size() / 3))
	var skin: Skin = mesh.skin
	if assert_not_null(skin, "the mesh is skinned"):
		var skeleton: Skeleton3D = _wolf.skeleton()
		for i: int in skin.get_bind_count():
			assert_true(skeleton.find_bone(skin.get_bind_name(i)) >= 0, "bind %s is a bone" % skin.get_bind_name(i))


## Where the toe of `foot` is now, in the skeleton's space.
func _toe(skeleton: Skeleton3D, foot: String) -> Vector3:
	var bone: int = skeleton.find_bone(foot)
	var local_toe: Vector3 = skeleton.get_bone_global_rest(bone).affine_inverse() * (TOES[foot] as Vector3)
	return skeleton.get_bone_global_pose(bone) * local_toe


## The planted foot of each gait does not slide: at the design speed, while the toe is on the ground its position
## relative to the ground (body forward position plus distance traveled) stays within a few centimeters.
func test_planted_feet_do_not_slide_at_the_design_speed() -> void:
	var skeleton: Skeleton3D = _wolf.skeleton()
	for gait: StringName in CreatureVisual.DESIGN_SPEED:
		var speed: float = CreatureVisual.DESIGN_SPEED[gait]
		var length: float = _wolf.clip_length(gait)
		var frames: int = int(round(length * 30.0))
		for foot: String in TOES:
			var heights: Array[float] = []
			var ground: Array[float] = []
			for i: int in frames * 2:
				_wolf.seek_clip(gait, float(i % frames) / 30.0)
				await wait_process_frames(1)
				var toe: Vector3 = _toe(skeleton, foot)
				heights.append(toe.y)
				ground.append(toe.z + speed * float(i) / 30.0)
			var lowest: float = heights.min()
			assert_true(lowest < 0.04, "%s %s touches the ground (%.3f)" % [gait, foot, lowest])
			var run: Array[float] = []
			var runs: int = 0
			for i: int in heights.size():
				if heights[i] <= lowest + 0.012:
					run.append(ground[i])
					continue
				if run.size() >= 3 and run.size() < frames and i - run.size() > 0:
					runs += 1
					assert_true(run.max() - run.min() < MAX_SLIDE, "%s %s slides %.3f m in stance" % [gait, foot, run.max() - run.min()])
				run.clear()
			assert_true(runs >= 1, "%s %s has a stance phase" % [gait, foot])


func test_gait_selection_and_playback_scale() -> void:
	assert_eq(CreatureVisual.gait_for_speed(0.0), &"Idle", "standing")
	assert_eq(CreatureVisual.gait_for_speed(0.5), &"Walk")
	assert_eq(CreatureVisual.gait_for_speed(1.4), &"Trot")
	assert_eq(CreatureVisual.gait_for_speed(5.5), &"Run")
	assert_near(CreatureVisual.playback_scale(&"Run", 4.0), 2.0, 0.001, "scales with the real speed")
	assert_near(CreatureVisual.playback_scale(&"Run", 40.0), CreatureVisual.MAX_PLAYBACK_SCALE, 0.001, "clamped high")
	assert_near(CreatureVisual.playback_scale(&"Walk", 0.1), CreatureVisual.MIN_PLAYBACK_SCALE, 0.001, "clamped low")
	assert_eq(_wolf.play_locomotion(2.0), &"Run")
	assert_eq(_wolf.current_clip(), &"Run")
	assert_near(_wolf.animation_player().speed_scale, 1.0, 0.001, "design speed plays at normal speed")
	_wolf.play_locomotion(4.0)
	assert_near(_wolf.animation_player().speed_scale, 2.0, 0.001, "twice the design speed plays twice as fast")
	for gait: StringName in CreatureVisual.DESIGN_SPEED:
		assert_true(_wolf.has_clip(gait), "design speed of a clip that exists: %s" % gait)


## Death ends lying on its side with the legs stretched out away from the torso and nothing under the floor.
func test_death_lies_on_its_side_with_the_legs_out() -> void:
	var skeleton: Skeleton3D = _wolf.skeleton()
	_wolf.seek_clip(&"Death", _wolf.clip_length(&"Death"))
	await wait_process_frames(2)
	var torso: Vector3 = skeleton.get_bone_global_pose(skeleton.find_bone("spine")).origin
	for bone: int in skeleton.get_bone_count():
		var origin: Vector3 = skeleton.get_bone_global_pose(bone).origin
		assert_true(origin.y > -0.01, "bone %s is above the floor (%.3f)" % [skeleton.get_bone_name(bone), origin.y])
	for foot: String in TOES:
		var toe: Vector3 = _toe(skeleton, foot)
		assert_true(toe.y > -0.02, "%s toe above the floor (%.3f)" % [foot, toe.y])
		var out: float = Vector2(toe.x - torso.x, toe.z - torso.z).length()
		assert_true(out > 0.4, "%s is stretched away from the torso (%.2f m)" % [foot, out])
	var top: float = 0.0
	for bone: int in skeleton.get_bone_count():
		top = maxf(top, skeleton.get_bone_global_pose(bone).origin.y)
	assert_true(top < 0.7, "the body lies low (%.2f m)" % top)


func test_play_and_seek() -> void:
	assert_true(_wolf.play_clip(&"Bite"), "plays Bite")
	assert_eq(_wolf.current_clip(), &"Bite")
	assert_false(_wolf.play_clip(&"Fly"), "unknown clip is refused")
	_wolf.seek_clip(&"Run", 0.2)
	assert_eq(_wolf.current_clip(), &"Run")


func _first_mesh(node: Node) -> MeshInstance3D:
	if node is MeshInstance3D:
		return node as MeshInstance3D
	for child: Node in node.get_children():
		var found: MeshInstance3D = _first_mesh(child)
		if found != null:
			return found
	return null


func _unique(items: Array[String]) -> Dictionary:
	var out: Dictionary = {}
	for item: String in items:
		out[item] = true
	return out
