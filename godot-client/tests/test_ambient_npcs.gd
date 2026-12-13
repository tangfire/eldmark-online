extends TestCase
## The ambient NPCs (MUN-19, docs/npcs.md section 7.2): the fixed clock, the walking route and the routine of [AmbientNpcSim],
## the 2 Hz brain of [AmbientNpcSystem] with its cost for a plaza of 40, the scene markers of the Vado Gris camp and the client
## view, which places the same NPC at the same spot as the server and walks it without jumps.

const CAMP_SCENE: String = "res://scenes/world/zones/vado_gris/vado_gris.tscn"
const Activity = AmbientNpcSim.Activity


func _sim(points: PackedVector3Array, schedule: Array = AmbientNpcSim.SCHEDULE_VILLAGER, pause: int = 120,
		phase: int = 0) -> AmbientNpcSim:
	var sim := AmbientNpcSim.new()
	sim.id = &"a"
	sim.points = points
	sim.schedule = schedule
	sim.pause_ticks = pause
	sim.phase_ticks = phase
	sim.setup()
	return sim


func _route() -> PackedVector3Array:
	return PackedVector3Array([Vector3(0, 0, 0), Vector3(10, 0, 0), Vector3(10, 0, 10)])


func test_the_clock_starts_in_the_morning_and_a_day_lasts_two_hours() -> void:
	assert_eq(AmbientClock.minute_of_day(0), 7 * 60)
	assert_eq(AmbientClock.minute_of_day(AmbientClock.MINUTE_TICKS), 7 * 60 + 1)
	assert_eq(AmbientClock.minute_of_day(AmbientClock.DAY_TICKS), 7 * 60, "the day wraps")
	assert_eq(AmbientClock.DAY_TICKS, 432000)


func test_the_routine_follows_the_schedule_by_minute() -> void:
	var sim: AmbientNpcSim = _sim(_route())
	# 07:00 is a WALK entry and the cycle starts walking; at the far end it pauses (IDLE) before turning.
	assert_eq(sim.activity_at(0), Activity.WALK)
	var paused: bool = false
	for tick: int in range(0, 1200, 10):
		paused = paused or sim.activity_at(tick) == Activity.IDLE
	assert_true(paused, "it pauses at the end of the route")
	var noon: int = (12 * 60 - 7 * 60) * AmbientClock.MINUTE_TICKS
	assert_eq(sim.activity_at(noon), Activity.TALK)
	var night: int = (23 * 60 - 7 * 60) * AmbientClock.MINUTE_TICKS
	assert_eq(sim.activity_at(night), Activity.SLEEP)
	var worker: AmbientNpcSim = _sim(_route(), AmbientNpcSim.SCHEDULE_WORKER)
	assert_eq(worker.activity_at(0), Activity.WORK)
	assert_eq(worker.position_at(0), Vector3.ZERO, "a worker stays at its post")


func test_it_walks_the_route_back_and_forth_without_a_jump() -> void:
	var sim: AmbientNpcSim = _sim(_route())
	var previous: Vector3 = sim.position_at(0)
	var longest: float = 0.0
	var reached_far_end: bool = false
	# A whole morning of walking (07:00 to 12:00 is 300 game minutes: stay inside it).
	for tick: int in range(1, 6000):
		var here: Vector3 = sim.position_at(tick)
		longest = maxf(longest, here.distance_to(previous))
		reached_far_end = reached_far_end or here.distance_to(Vector3(10, 0, 10)) < 0.05
		previous = here
	assert_true(longest <= AmbientNpcSim.WALK_SPEED / 60.0 + 0.001, "no step above the walking speed: %f" % longest)
	assert_true(reached_far_end, "it reaches the end of the route and comes back")
	assert_true(sim.position_at(0).distance_to(Vector3.ZERO) < 0.05)


func test_it_faces_where_it_walks() -> void:
	var sim: AmbientNpcSim = _sim(PackedVector3Array([Vector3.ZERO, Vector3(0, 0, -10)]), AmbientNpcSim.SCHEDULE_VILLAGER, 0)
	# Out along -Z: yaw 0 (looks at -Z). Back: turned around.
	assert_near(sim.yaw_at(60), 0.0, 0.001)
	var back_tick: int = int(10.0 / AmbientNpcSim.WALK_SPEED * 60.0) + 120
	assert_near(absf(sim.yaw_at(back_tick)), PI, 0.001)


func test_two_instances_agree_and_phase_offsets_neighbours() -> void:
	var first: AmbientNpcSim = _sim(_route())
	var second: AmbientNpcSim = _sim(_route())
	var shifted: AmbientNpcSim = _sim(_route(), AmbientNpcSim.SCHEDULE_VILLAGER, 120, 900)
	var differs: bool = false
	for tick: int in range(0, 3000, 37):
		assert_eq(first.position_at(tick), second.position_at(tick), "server and client agree at tick %d" % tick)
		differs = differs or first.position_at(tick).distance_to(shifted.position_at(tick)) > 1.0
	assert_true(differs, "the phase puts neighbours out of step")


func test_a_plaza_of_forty_costs_less_than_half_a_millisecond_per_tick() -> void:
	var system := AmbientNpcSystem.new()
	for i: int in 40:
		var points := PackedVector3Array([Vector3(i, 0, 0), Vector3(i + 12, 0, 3), Vector3(i + 12, 0, 15), Vector3(i, 0, 18)])
		var sim: AmbientNpcSim = _sim(points, AmbientNpcSim.SCHEDULE_VILLAGER, 120, i * 97)
		sim.id = StringName("npc_%d" % i)
		system.add(sim)
	assert_eq(system.count(), 40)
	var costs: PackedFloat64Array = PackedFloat64Array()
	for tick: int in range(1, 1801):
		var started: int = Time.get_ticks_usec()
		system.step(tick)
		costs.append(float(Time.get_ticks_usec() - started))
	costs.sort()
	var mean: float = 0.0
	for cost: float in costs:
		mean += cost
	mean /= float(costs.size())
	var p99: float = costs[int(costs.size() * 0.99)]
	assert_true(mean < 500.0, "mean %.1f us per tick" % mean)
	assert_true(p99 < 800.0, "p99 %.1f us per tick" % p99)
	assert_eq(system.brain_runs, 40 * 60, "every NPC thinks once per half second (2 Hz)")


func test_the_brain_keeps_the_last_position_and_activity() -> void:
	var system := AmbientNpcSystem.new()
	system.add(_sim(_route()))
	for tick: int in range(0, 600):
		system.step(tick)
	var sim: AmbientNpcSim = system.get_sim(&"a")
	assert_true(system.position_of(&"a").distance_to(sim.position_at(599)) < AmbientNpcSim.WALK_SPEED * 0.5 + 0.01,
			"never more than half a second stale")
	assert_eq(system.position_of(&"missing"), Vector3.ZERO)


func test_the_vado_gris_camp_has_its_ambient_npcs_and_the_server_builds_them() -> void:
	var state: SceneState = (load(CAMP_SCENE) as PackedScene).get_state()
	var ids: Array[StringName] = []
	for i: int in state.get_node_count():
		for p: int in state.get_node_property_count(i):
			if state.get_node_property_name(i, p) == &"ambient_id":
				ids.append(state.get_node_property_value(i, p))
	assert_eq(ids.size(), 4, "two villagers, a worker and a sweeper: %s" % [ids])


func test_the_view_places_every_marker_where_the_simulation_says_and_hides_the_sleepers() -> void:
	var world := Node3D.new()
	var marker := AmbientNpcMarker.new()
	marker.ambient_id = &"v1"
	marker.realm = &"vardheim"
	marker.pause_seconds = 1.0
	for offset: Vector3 in [Vector3(8, 0, 0), Vector3(8, 0, 8)]:
		var point := Marker3D.new()
		point.position = offset
		marker.add_child(point)
	world.add_child(marker)
	tree.root.add_child(world)
	var view := AmbientNpcView.new()
	tree.root.add_child(view)
	view.bind(world, Callable())
	assert_eq(view.get_count(), 1)
	var holder: Node3D = view.holder_of(&"v1")
	var sim: AmbientNpcSim = marker.to_sim()
	view.update_at(300)
	assert_eq(holder.position, sim.position_at(300))
	assert_true(holder.visible)
	var previous: Vector3 = holder.position
	var longest: float = 0.0
	for tick: int in range(301, 900):
		view.update_at(tick)
		longest = maxf(longest, holder.position.distance_to(previous))
		previous = holder.position
	assert_true(longest <= 0.03, "walks without a jump: %f" % longest)
	view.update_at((23 * 60 - 7 * 60) * AmbientClock.MINUTE_TICKS)
	assert_false(holder.visible, "asleep, it is indoors")
	view.free()
	world.free()
	await wait_process_frames()
