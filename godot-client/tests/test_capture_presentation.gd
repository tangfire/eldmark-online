extends TestCase
## Tests of the capture presentation (ART-17): the gate's damage states and effects ([GateDamageView]), the ring on the ground
## ([CaptureRing]), the banners that go down and up and the horn rule ([CapturePresentation]). The fort view is fed with synthetic
## OBJECT_STATE messages, like in test_fortress_view: no server and no window.

const FORT_SCENE_PATH: String = "res://scenes/world/props/fort/vado_gris_fort.tscn"
const GATE_SCENE_PATH: String = "res://scenes/world/props/fort/fort_gate.tscn"
const DEFINITION_PATH: String = "res://data/fortresses/vado_gris.tres"
const FORTRESS_ID: String = "vado_gris_fort"
const NET_ID: int = 901
const VARDHEIM: int = NetProtocol.Realm.VARDHEIM
const SOLMARCH: int = NetProtocol.Realm.SOLMARCH
const ASKARRA: int = NetProtocol.Realm.ASKARRA

var _def: FortressDefinition = null
var _zone: Node3D = null
var _view: FortressView = null
var _extra: Array[Node] = []


func before_each() -> void:
	_def = load(DEFINITION_PATH) as FortressDefinition


func after_each() -> void:
	for node: Node in _extra + [_view, _zone]:
		if is_instance_valid(node):
			if node.get_parent() != null:
				node.get_parent().remove_child(node)
			node.queue_free()
	_extra.clear()
	_view = null
	_zone = null
	await wait_process_frames()


# --- Gate states ------------------------------------------------------------------------------

func test_the_gate_state_follows_the_health_thresholds() -> void:
	var maximum: int = 9000
	assert_eq(GateDamageView.stage_for(maximum, maximum), GateDamageView.Stage.WHOLE, "full health: whole")
	assert_eq(GateDamageView.stage_for(5941, maximum), GateDamageView.Stage.WHOLE, "just above 66 %: still whole")
	assert_eq(GateDamageView.stage_for(5940, maximum), GateDamageView.Stage.SPLINTERED, "exactly 66 %: splintered")
	assert_eq(GateDamageView.stage_for(2971, maximum), GateDamageView.Stage.SPLINTERED, "just above 33 %: splintered")
	assert_eq(GateDamageView.stage_for(2970, maximum), GateDamageView.Stage.SPLINTERED, "exactly 33 %: still splintered")
	assert_eq(GateDamageView.stage_for(2969, maximum), GateDamageView.Stage.SHATTERED, "just below 33 %: shattered")
	assert_eq(GateDamageView.stage_for(1, maximum), GateDamageView.Stage.SHATTERED, "one point left: shattered")
	assert_eq(GateDamageView.stage_for(0, maximum), GateDamageView.Stage.FALLEN, "no health: fallen")
	assert_eq(GateDamageView.stage_for(100, 0), GateDamageView.Stage.FALLEN, "no maximum known: fallen")


func test_the_gate_pieces_follow_the_state_and_the_hits_launch_effects() -> void:
	await _build_view()
	var damage := GateDamageView.new()
	_extra.append(damage)
	tree.root.add_child(damage)
	damage.bind(_view)
	var maximum: int = _def.gate_health
	_view.on_spawn(_spawn_for_fortress(100))
	_view.advance(100.0)
	var pieces: Node3D = damage.get_pieces(NET_ID)
	if not assert_not_null(pieces, "the damage scene is instanced under the gate"):
		return
	assert_eq(pieces.get_parent(), _view.get_gate(NET_ID).get_view_body(), "under the gate's Vista body")
	assert_false(_visible(pieces, "Splintered") or _visible(pieces, "Shattered") or _visible(pieces, "Rubble"), "whole gate: no pieces")
	assert_eq(damage.get_count(&"hit"), 0, "no hit yet: the first state shows no effects")
	_view.on_object_state(_change(200, {FortressFields.GATE_HEALTH: int(maximum * 0.6)}))
	_view.advance(200.0)
	assert_eq(damage.get_stage(NET_ID), GateDamageView.Stage.SPLINTERED)
	assert_true(_visible(pieces, "Splintered") and not _visible(pieces, "Shattered") and not _visible(pieces, "Rubble"), "splintered")
	assert_eq(damage.get_count(&"hit"), 1, "a health drop launches the hit effects")
	_view.on_object_state(_change(300, {FortressFields.GATE_HEALTH: int(maximum * 0.2)}))
	_view.advance(300.0)
	assert_eq(damage.get_stage(NET_ID), GateDamageView.Stage.SHATTERED)
	assert_true(_visible(pieces, "Splintered") and _visible(pieces, "Shattered") and not _visible(pieces, "Rubble"), "shattered")
	assert_eq(damage.get_count(&"hit"), 2)
	var falls: Array[int] = []
	damage.gate_fell.connect(func(net_id: int) -> void: falls.append(net_id))
	_view.on_object_state(_change(400, {FortressFields.GATE_HEALTH: 0}))
	_view.advance(400.0)
	assert_eq(damage.get_stage(NET_ID), GateDamageView.Stage.FALLEN)
	assert_true(_visible(pieces, "Rubble") and not _visible(pieces, "Splintered") and not _visible(pieces, "Shattered"), "fallen: rubble")
	assert_eq(falls.size(), 1, "the fall is announced once")
	assert_eq(damage.get_count(&"collapse"), 1, "and the collapse effects play")
	assert_eq(damage.get_count(&"hit"), 2, "the killing blow is the collapse, not one more hit")
	# A change of owner repairs the gate: the pieces go away, with no effects.
	_view.on_object_state(_change(500, {FortressFields.OWNER: VARDHEIM, FortressFields.GATE_HEALTH: maximum}))
	_view.advance(500.0)
	assert_eq(damage.get_stage(NET_ID), GateDamageView.Stage.WHOLE)
	assert_false(_visible(pieces, "Splintered") or _visible(pieces, "Shattered") or _visible(pieces, "Rubble"), "repaired: no pieces")
	assert_eq(damage.get_count(&"repair"), 1)
	assert_eq(damage.get_count(&"hit"), 2, "a repair is not a hit")


func test_the_damage_pieces_leave_the_gate_scene_and_its_collision_alone() -> void:
	var gate_scene: PackedScene = load(GATE_SCENE_PATH) as PackedScene
	var gate: FortGate = gate_scene.instantiate() as FortGate
	var names: Array[String] = []
	for child: Node in gate.get_children():
		names.append(String(child.name))
	names.sort()
	assert_eq(names, ["ColisionCerrada", "Hoja1", "Hoja2", "Vista"], "the shared gate scene keeps its nodes")
	assert_eq(gate.get_view_body().get_child_count(), 1, "the Vista body has only its collision shape in the shared scene")
	var layers: int = gate.collision_layer
	await _build_view()
	_view.on_spawn(_spawn_for_fortress(100))
	var damage := GateDamageView.new()
	_extra.append(damage)
	tree.root.add_child(damage)
	damage.bind(_view)
	_view.advance(100.0)
	var live: FortGate = _view.get_gate(NET_ID)
	assert_eq(live.collision_layer, FortGate.layers_for(0, false), "the instanced pieces do not change the movement layers")
	assert_eq(layers, FortGate.layers_for(0, false))
	assert_eq(live.get_view_body().get_child_count(), 2, "the collision shape and the damage scene")
	gate.free()


# --- Ring -------------------------------------------------------------------------------------

func test_the_ring_fill_follows_the_views_clock_when_it_runs_freezes_and_decays() -> void:
	await _build_view()
	var clock := InterpolationClock.new()
	_view.setup(clock)
	_view.on_spawn(_spawn_for_fortress(50))
	_view.advance(60.0)
	var maximum: int = _view.get_displayed_state(NET_ID).progress_max
	var rate: int = maxi(maximum / 3000, 1)
	_view.on_object_state(_change(100, {FortressFields.PHASE: FortressState.Phase.CAPTURING,
			FortressFields.CAPTURE_REALM: SOLMARCH, FortressFields.CAPTURE_START_TICK: 100,
			FortressFields.CAPTURE_RATE: rate, FortressFields.CAPTURE_PROGRESS_AT_START: 0}))
	# Contested at 1100: the progress freezes (rate 0). At 1600 it decays.
	var frozen_at: int = rate * 1000
	_view.on_object_state(_change(1100, {FortressFields.CONTESTED: 1, FortressFields.CAPTURE_START_TICK: 1100,
			FortressFields.CAPTURE_RATE: 0, FortressFields.CAPTURE_PROGRESS_AT_START: frozen_at}))
	_view.on_object_state(_change(1600, {FortressFields.CONTESTED: 0, FortressFields.CAPTURE_START_TICK: 1600,
			FortressFields.CAPTURE_RATE: -rate, FortressFields.CAPTURE_PROGRESS_AT_START: frozen_at}))
	var ring := CaptureRing.new()
	_extra.append(ring)
	tree.root.add_child(ring)
	ring.bind(_view, NET_ID)
	var fills: Dictionary = {}
	# (draw tick, then the formula of its stretch: start tick, rate, progress at the start)
	var stretches: Array = [[400, 100, rate, 0], [1000, 100, rate, 0], [1300, 1100, 0, frozen_at],
			[1500, 1100, 0, frozen_at], [1900, 1600, -rate, frozen_at], [2500, 1600, -rate, frozen_at]]
	for stretch: Array in stretches:
		var tick: int = stretch[0]
		clock.on_snapshot(tick, tick)
		clock.advance(tick + int(clock.get_delay_ticks()))
		_view.advance(clock.get_render_tick())
		ring._process(0.016)
		# The expected value comes from the formula of the stretch, not from the view or the ring.
		var now: float = _view.get_render_time_now()
		var raw: float = float(stretch[3]) + float(stretch[2]) * (now - float(stretch[1]))
		var expected: float = clampf(floorf(raw), 0.0, float(maximum)) / float(maximum)
		assert_near(ring.get_fill(), expected, 0.01, "the ring fill follows the clock at tick %d" % tick)
		assert_near(ring.get_fill(), _view.get_progress_fraction_now(NET_ID), 0.0001, "and the view's own fraction")
		fills[tick] = ring.get_fill()
	assert_true(fills[1000] > fills[400] + 0.1, "it fills while the capture runs")
	assert_near(fills[1300], fills[1500], 0.001, "it stays still while the capture is frozen (contested)")
	assert_true(fills[1900] < fills[1500] - 0.02, "it goes back when the capture decays")
	assert_true(fills[2500] < fills[1900], "and keeps going back")
	assert_eq(ring.get_fill_color(), RealmCatalog.color_of(RealmCatalog.SOLMARCH), "it fills with the capturing realm's color")
	assert_vec_near(ring.global_position - _view.get_circle_center(NET_ID), Vector3(0.0, CaptureRing.LIFT, 0.0), 0.001,
			"it sits at the capture circle")
	assert_near(ring.get_ring_radius(), _view.get_circle_radius(NET_ID), 0.001, "with the circle's radius")


func test_the_ring_is_only_visible_while_vulnerable_or_capturing() -> void:
	var ring := CaptureRing.new()
	_extra.append(ring)
	tree.root.add_child(ring)
	var visible_phases: Array[int] = [FortressState.Phase.VULNERABLE, FortressState.Phase.CAPTURING]
	for phase: int in [FortressState.Phase.GARRISONED, FortressState.Phase.VULNERABLE, FortressState.Phase.CAPTURING,
			FortressState.Phase.CONSOLIDATING]:
		var state := FortressState.initial(_def, 0)
		state.phase = phase
		ring.apply_state(state, 0.5, true)
		assert_eq(ring.is_ring_visible(), visible_phases.has(phase), "ring visibility in phase %d" % phase)
		assert_eq(ring.get_alpha() > 0.0, visible_phases.has(phase), "and its opacity")
	var vulnerable := FortressState.initial(_def, 0)
	vulnerable.phase = FortressState.Phase.VULNERABLE
	ring.apply_state(vulnerable, 0.7, true)
	assert_eq(ring.get_fill(), 0.0, "an empty circle (vulnerable, nobody capturing) is drawn empty even with a stale fraction")
	assert_eq(ring.get_fill_color(), RealmCatalog.color_of(RealmCatalog.HUECOS), "in the neutral color")


func test_the_ring_blinks_only_when_the_capture_is_contested() -> void:
	var ring := CaptureRing.new()
	_extra.append(ring)
	tree.root.add_child(ring)
	var state := FortressState.initial(_def, 0)
	state.phase = FortressState.Phase.CAPTURING
	state.capture_realm = VARDHEIM
	ring.apply_state(state, 0.4, true)
	assert_false(ring.is_contested(), "not contested: steady")
	state.contested = true
	ring.apply_state(state, 0.4, true)
	assert_true(ring.is_contested(), "contested: it blinks")
	assert_eq(ring.get_fill_color(), RealmCatalog.color_of(RealmCatalog.VARDHEIM))
	# The server also marks a contest while the fort is only vulnerable (two realms inside): the ring blinks there too.
	var vulnerable := FortressState.initial(_def, 0)
	vulnerable.phase = FortressState.Phase.VULNERABLE
	vulnerable.contested = true
	ring.apply_state(vulnerable, 0.0, true)
	assert_true(ring.is_contested(), "contested while vulnerable: it blinks")
	vulnerable.contested = false
	ring.apply_state(vulnerable, 0.0, true)
	assert_false(ring.is_contested(), "not contested while vulnerable: steady")
	# Outside the active phases the flag is not shown.
	var consolidating := FortressState.initial(_def, 0)
	consolidating.phase = FortressState.Phase.CONSOLIDATING
	consolidating.contested = true
	ring.apply_state(consolidating, 0.0, true)
	assert_false(ring.is_contested(), "a hidden ring does not blink")


func test_a_completed_capture_fades_the_ring_out_full_and_in_the_new_owners_color() -> void:
	var ring := CaptureRing.new()
	_extra.append(ring)
	tree.root.add_child(ring)
	var capturing := FortressState.initial(_def, 0)
	capturing.phase = FortressState.Phase.CAPTURING
	capturing.capture_realm = VARDHEIM
	ring.apply_state(capturing, 0.97, true)
	assert_near(ring.get_fill(), 0.97, 0.001)
	# The server clears the capture realm and the progress when the capture completes.
	var done := FortressState.initial(_def, 0)
	done.phase = FortressState.Phase.CONSOLIDATING
	done.owner = VARDHEIM
	ring.apply_state(done, 0.0)
	assert_false(ring.is_ring_visible(), "the ring is on its way out")
	assert_eq(ring.get_fill(), 1.0, "it fades out full")
	assert_eq(ring.get_fill_color(), RealmCatalog.color_of(RealmCatalog.VARDHEIM), "in the new owner's color")
	assert_true(ring.get_alpha() > 0.0, "and it has not vanished at once")
	# A capture that ends any other way (a reset) fades out with what it showed.
	ring.apply_state(capturing, 0.4, true)
	var reset := FortressState.initial(_def, 0)
	reset.phase = FortressState.Phase.GARRISONED
	ring.apply_state(reset, 0.0)
	assert_near(ring.get_fill(), 0.4, 0.001, "a reset fades out with the last fill")


# --- Horns ------------------------------------------------------------------------------------

func test_the_horn_rule_gives_each_realm_its_sound() -> void:
	# Capturing realm: won. Realm that loses: lost. Others: the won of the capturer. Reset to neutral: only the one who loses.
	assert_eq(CapturePresentation.horn_group(VARDHEIM, 0, VARDHEIM), &"horn_fort_won_vardheim")
	assert_eq(CapturePresentation.horn_group(SOLMARCH, 0, VARDHEIM), &"horn_fort_won_vardheim", "a bystander hears the capturer's timbre")
	assert_eq(CapturePresentation.horn_group(ASKARRA, VARDHEIM, SOLMARCH), &"horn_fort_won_solmarch")
	assert_eq(CapturePresentation.horn_group(VARDHEIM, VARDHEIM, SOLMARCH), &"horn_fort_lost_vardheim", "the loser hears its own lost")
	assert_eq(CapturePresentation.horn_group(SOLMARCH, VARDHEIM, SOLMARCH), &"horn_fort_won_solmarch", "the capturer hears its won")
	assert_eq(CapturePresentation.horn_group(VARDHEIM, VARDHEIM, 0), &"horn_fort_lost_vardheim", "reset: the previous owner hears lost")
	assert_eq(CapturePresentation.horn_group(SOLMARCH, VARDHEIM, 0), &"", "reset: the others hear nothing")
	assert_eq(CapturePresentation.horn_group(NetProtocol.Realm.NONE, 0, VARDHEIM), &"horn_fort_won_vardheim", "no realm: a bystander")
	assert_eq(CapturePresentation.horn_group(VARDHEIM, VARDHEIM, VARDHEIM), &"", "no change of owner: no horn")
	for group: StringName in [&"horn_fort_won_vardheim", &"horn_fort_won_solmarch", &"horn_fort_won_askarra",
			&"horn_fort_lost_vardheim", &"horn_fort_lost_solmarch", &"horn_fort_lost_askarra"]:
		assert_true(CombatSoundBank.has_group(group), "%s is a sound group" % group)
		assert_not_null(CombatSoundBank.stream_of(group), "%s loads" % group)


func test_each_client_hears_exactly_one_horn_per_change_of_owner() -> void:
	await _build_view()
	var heard: Dictionary = {}
	for realm: int in [VARDHEIM, SOLMARCH, ASKARRA, NetProtocol.Realm.NONE]:
		var presentation := CapturePresentation.new()
		_extra.append(presentation)
		tree.root.add_child(presentation)
		assert_true(presentation.bind(_view, realm), "the presentation binds")
		var log: Array[StringName] = []
		presentation.horn_played.connect(func(group: StringName) -> void: log.append(group))
		heard[realm] = log
	_view.on_spawn(_spawn_for_fortress(100))
	_view.advance(100.0)
	_view.on_object_state(_change(150, {FortressFields.PHASE: FortressState.Phase.CAPTURING, FortressFields.CAPTURE_REALM: VARDHEIM}))
	_view.advance(150.0)
	_view.on_object_state(_change(200, {FortressFields.OWNER: VARDHEIM, FortressFields.PHASE: FortressState.Phase.CONSOLIDATING}))
	_view.advance(200.0)
	_view.advance(210.0)
	_view.on_object_state(_change(300, {FortressFields.OWNER: SOLMARCH}))
	_view.advance(300.0)
	_view.on_object_state(_change(400, {FortressFields.OWNER: 0}))
	_view.advance(400.0)
	_view.advance(401.0)
	var expected: Dictionary = {
		VARDHEIM: [&"horn_fort_won_vardheim", &"horn_fort_lost_vardheim"],
		SOLMARCH: [&"horn_fort_won_vardheim", &"horn_fort_won_solmarch", &"horn_fort_lost_solmarch"],
		ASKARRA: [&"horn_fort_won_vardheim", &"horn_fort_won_solmarch"],
		NetProtocol.Realm.NONE: [&"horn_fort_won_vardheim", &"horn_fort_won_solmarch"],
	}
	for realm: int in expected:
		assert_eq(heard[realm].size(), (expected[realm] as Array).size(), "realm %d: one horn per change that concerns it" % realm)
		for i: int in mini(heard[realm].size(), (expected[realm] as Array).size()):
			assert_eq(heard[realm][i], expected[realm][i], "realm %d, horn %d" % [realm, i + 1])
	# A change of phase that is not a change of owner makes no horn.
	var before: int = (heard[VARDHEIM] as Array).size()
	_view.on_object_state(_change(500, {FortressFields.PHASE: FortressState.Phase.VULNERABLE}))
	_view.advance(500.0)
	assert_eq((heard[VARDHEIM] as Array).size(), before, "no horn without a change of owner")


func test_a_client_that_arrives_late_hears_no_horn() -> void:
	await _build_view()
	var presentation := CapturePresentation.new()
	_extra.append(presentation)
	tree.root.add_child(presentation)
	presentation.bind(_view, VARDHEIM)
	_view.on_spawn(_spawn_for_fortress(100, {FortressFields.OWNER: SOLMARCH}))
	_view.advance(100.0)
	assert_eq(presentation.get_horn_count(), 0, "the first state seen is not a change of owner")


func test_a_draw_tick_that_jumps_back_does_not_repeat_the_horn() -> void:
	await _build_view()
	var presentation := CapturePresentation.new()
	_extra.append(presentation)
	tree.root.add_child(presentation)
	presentation.bind(_view, VARDHEIM)
	_view.on_spawn(_spawn_for_fortress(50))
	_view.on_object_state(_change(300, {FortressFields.OWNER: VARDHEIM, FortressFields.PHASE: FortressState.Phase.CONSOLIDATING}))
	_view.advance(100.0)
	assert_eq(presentation.get_horn_count(), 0, "before the change: nothing")
	_view.advance(320.0)
	assert_eq(presentation.get_horn_count(), 1, "the change of owner sounds once")
	_view.advance(100.0)
	_view.advance(320.0)
	_view.advance(100.0)
	_view.advance(320.0)
	assert_eq(presentation.get_horn_count(), 1, "the draw tick going back across it and forward again does not repeat it")
	_view.on_object_state(_change(500, {FortressFields.OWNER: SOLMARCH}))
	_view.advance(520.0)
	assert_eq(presentation.get_horn_count(), 2, "a newer change of owner does sound")


# --- Banners ----------------------------------------------------------------------------------

func test_the_banners_go_down_when_the_capture_starts_and_up_when_it_ends() -> void:
	await _build_view()
	var presentation := CapturePresentation.new()
	_extra.append(presentation)
	tree.root.add_child(presentation)
	presentation.bind(_view, VARDHEIM)
	_view.on_spawn(_spawn_for_fortress(100))
	_view.advance(100.0)
	var banners: Array[MeshInstance3D] = _view.get_banners(NET_ID)
	assert_true(banners.size() >= 3, "the banners are linked")
	var base: Array[float] = []
	for mesh: MeshInstance3D in banners:
		base.append(mesh.global_position.y)
	assert_eq(presentation.get_lowering_target(NET_ID), 0.0, "up before the capture")
	var fort: Node3D = _zone.get_node("Fuerte") as Node3D
	var masts: Array[Node3D] = [fort.get_node("EstandartePuertaN/Mastil") as Node3D, fort.get_node("EstandartePuertaS/Mastil") as Node3D]
	var mast_base: Array[Vector3] = [masts[0].global_position, masts[1].global_position]
	var keep_cloth: MeshInstance3D = fort.get_node("FortKeep").find_child("Estandarte", true, false) as MeshInstance3D
	var keep_base: Vector3 = keep_cloth.global_position
	assert_eq(float(keep_cloth.get_instance_shader_parameter(&"lowering")), 0.0, "the keep's hangings start up")
	_view.on_object_state(_change(200, {FortressFields.PHASE: FortressState.Phase.CAPTURING, FortressFields.CAPTURE_REALM: VARDHEIM}))
	_view.advance(200.0)
	assert_eq(presentation.get_lowering_target(NET_ID), 1.0, "the capture starts: they head down")
	presentation._process(CapturePresentation.BANNER_SECONDS * 0.5)
	var half: float = presentation.get_lowering(NET_ID)
	assert_true(half > 0.3 and half < 0.7, "half way after half the time (%.2f)" % half)
	presentation._process(CapturePresentation.BANNER_SECONDS)
	assert_eq(presentation.get_lowering(NET_ID), 1.0, "all the way down")
	for i: int in banners.size():
		if banners[i] == keep_cloth:
			# The keep's cloth is one mesh with the hangings and the pennant on the roof: the shader slides the hangings only.
			assert_near(float(keep_cloth.get_instance_shader_parameter(&"lowering")), 1.0, 0.001, "the keep's hangings slide down")
			assert_vec_near(keep_cloth.global_position, keep_base, 0.001, "and the mesh (with its pennant) stays where it is")
			continue
		assert_true(banners[i].global_position.y < base[i] - 0.3, "banner %d is lower than it hangs" % i)
		var pole: Node3D = banners[i].get_parent() as Node3D
		var lower_edge: float = (banners[i].global_transform * banners[i].get_aabb()).position.y
		assert_true(lower_edge >= pole.global_position.y + CapturePresentation.GROUND_CLEARANCE - 0.001,
				"the lowered cloth %d stays above the foot of its mast (%.2f m)" % [i, lower_edge - pole.global_position.y])
	for i: int in masts.size():
		assert_vec_near(masts[i].global_position, mast_base[i], 0.001, "the wooden mast %d does not move" % i)
	# The fort changes owner: the banner is painted with the new color (at the bottom) and goes back up.
	_view.on_object_state(_change(300, {FortressFields.OWNER: VARDHEIM, FortressFields.PHASE: FortressState.Phase.CONSOLIDATING}))
	_view.advance(300.0)
	assert_eq(presentation.get_lowering_target(NET_ID), 0.0, "captured: they head up")
	assert_eq(_view.get_banner_color(NET_ID), RealmCatalog.color_of(RealmCatalog.VARDHEIM), "with the new owner's color")
	presentation._process(CapturePresentation.BANNER_SECONDS + 0.2)
	assert_eq(presentation.get_lowering(NET_ID), 0.0)
	for i: int in banners.size():
		assert_near(banners[i].global_position.y, base[i], 0.001, "banner %d is back where it hangs" % i)
	assert_eq(float(keep_cloth.get_instance_shader_parameter(&"lowering")), 0.0, "the keep's hangings are back up")


func test_only_the_cloth_goes_down_never_the_mast() -> void:
	# With a real renderer the mast's wooden material also declares the faction color, so the fort view links the mast as a
	# banner: the presentation has to leave it where it is.
	await _build_view()
	var fort: Node3D = _zone.get_node("Fuerte") as Node3D
	var mast: MeshInstance3D = fort.get_node("EstandartePuertaN/Mastil") as MeshInstance3D
	var cloth: MeshInstance3D = fort.get_node("EstandartePuertaN/Estandarte") as MeshInstance3D
	var linked: Array[MeshInstance3D] = [mast, cloth]
	var cloths: Array[MeshInstance3D] = CapturePresentation.cloths_in(linked)
	assert_eq(cloths.size(), 1, "the mast is not cloth")
	assert_true(cloths[0] == cloth, "the cloth is")
	var drop: Vector3 = CapturePresentation.drop_for(cloth)
	assert_true(drop.y < 0.0 and absf(drop.y) <= CapturePresentation.BANNER_TRAVEL + 0.001, "the cloth has a bounded travel (%.2f m)" % drop.y)
	var lower_edge: float = (cloth.global_transform * cloth.get_aabb()).position.y + drop.y
	assert_true(lower_edge >= fort.get_node("EstandartePuertaN").global_position.y + CapturePresentation.GROUND_CLEARANCE - 0.001,
			"its lower edge ends above the ground")


# --- Helpers ----------------------------------------------------------------------------------

func _visible(pieces: Node3D, group_name: String) -> bool:
	var node: Node3D = pieces.get_node_or_null(NodePath(group_name)) as Node3D
	return node != null and node.visible


func _build_view() -> void:
	_view = FortressView.new()
	tree.root.add_child(_view)
	_zone = Node3D.new()
	_zone.name = "ZonaDePrueba"
	tree.root.add_child(_zone)
	var fort: Node3D = (load(FORT_SCENE_PATH) as PackedScene).instantiate() as Node3D
	fort.name = "Fuerte"
	fort.add_to_group(Zones.FORTRESS_GROUP)
	fort.set_meta(Zones.FORTRESS_DEFINITION_META, DEFINITION_PATH)
	_zone.add_child(fort)
	_view.set_zone(_zone)
	await wait_physics_frames(2)


func _spawn_for_fortress(tick: int, values: Dictionary = {}) -> NetMessages.EntitySpawn:
	var state: FortressState = FortressState.initial(_def, tick)
	for field_id: int in values:
		FortressFields.set_value(state, field_id, int(values[field_id]))
	return NetMessages.EntitySpawn.decode(NetMessages.EntitySpawn.for_fortress(NET_ID, tick,
			FORTRESS_ID, state).encode())


func _change(tick: int, values: Dictionary) -> NetMessages.ObjectState:
	var message := NetMessages.ObjectState.new()
	message.net_id = NET_ID
	message.tick = tick
	for field_id: int in values:
		message.add_field(field_id, FortressFields.value_type(field_id), int(values[field_id]))
	return NetMessages.ObjectState.decode(message.encode())
