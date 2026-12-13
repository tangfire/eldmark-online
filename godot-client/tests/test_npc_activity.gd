extends TestCase
## Tests of the AI activity LOD of the PvE zones (MUN-51; docs/npcs.md section 8.1): camps fall asleep at 140 m and wake at
## 120 m, a sleeping NPC is not thought about or simulated, the calm ones near a player think at 2 Hz, a camp in combat never
## sleeps and the cap on awake NPCs puts the farthest camps to sleep first. The Vado Gris NPCs (literal sheets) are not
## part of it.

const NEAR_PLAYER: Vector3 = Vector3(-60.0, 0.05, 0.0)
const FAR_PLAYER: Vector3 = Vector3(190.0, 0.05, 0.0)
const CAMP: Vector3 = Vector3(-100.0, 0.05, 0.0)

var _rig: NpcRig = null


func after_each() -> void:
	if _rig != null:
		await _rig.stop()
	_rig = null


# Flat zone with [param camps] camps of a bandit swordsman, 40 m apart along z starting at CAMP, with a player at [param player_at].
func _start(camps: int, player_at: Vector3, per_camp: int = 1) -> int:
	_rig = NpcRig.new()
	await _rig.start_flat(tree, func(world: Node3D) -> void:
		for i: int in camps:
			NpcRig.add_spawner(world, "Camp%d" % i, &"bandit_swordsman", CAMP + Vector3(0.0, 0.0, 40.0 * i), 0.0,
					{&"max_alive": per_camp, &"level": 3}))
	var player: int = _rig.add_player(NpcRig.VARDHEIM, player_at)
	assert_true(await _rig.advance_until_populated(), "the NPCs appear")
	return player


func _activity() -> NpcActivity:
	return _rig.npcs().get_activity()


func _first_brain() -> HfsmBrain:
	var ids: Array[int] = _rig.npcs().get_alive_ids()
	ids.sort()
	return _rig.npcs().get_brain(ids[0])


func test_a_camp_far_from_every_player_falls_asleep_and_costs_nothing() -> void:
	await _start(1, FAR_PLAYER)
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	var brain: HfsmBrain = _first_brain()
	assert_true(_activity().is_asleep(brain.get_net_id()), "230 m away: asleep")
	var thinks: int = brain.get_think_count()
	var simulates: int = _rig.server.get_simulate_calls()
	await _rig.advance(120)
	assert_eq(brain.get_think_count(), thinks, "a sleeping NPC does not think")
	# Only the fake player is simulated while the camp sleeps: 120 ticks, 1 body.
	assert_eq(_rig.server.get_simulate_calls() - simulates, 120, "nor is it simulated")


func test_the_camp_wakes_inside_120_m_and_sleeps_again_only_beyond_140_m() -> void:
	var player: int = await _start(1, FAR_PLAYER)
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	var net_id: int = _first_brain().get_net_id()
	assert_true(_activity().is_asleep(net_id))
	_rig.server.teleport(player, CAMP + Vector3(130.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	assert_true(_activity().is_asleep(net_id), "at 130 m it is still asleep (it wakes at 120)")
	_rig.server.teleport(player, CAMP + Vector3(110.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	assert_false(_activity().is_asleep(net_id), "at 110 m it wakes")
	_rig.server.teleport(player, CAMP + Vector3(130.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	assert_false(_activity().is_asleep(net_id), "at 130 m it stays awake (it sleeps beyond 140)")
	_rig.server.teleport(player, CAMP + Vector3(160.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	assert_true(_activity().is_asleep(net_id), "at 160 m it sleeps again")


func test_a_calm_near_npc_thinks_at_2_hz_and_one_with_a_player_close_at_10_hz() -> void:
	var player: int = await _start(1, CAMP + Vector3(100.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	var brain: HfsmBrain = _first_brain()
	var thinks: int = brain.get_think_count()
	await _rig.advance(120)
	var near: int = brain.get_think_count() - thinks
	assert_true(near >= 3 and near <= 5, "2 Hz over 2 s: 4 thinks, got %d" % near)
	# A player at 40 m (outside its perception, inside 50 m).
	_rig.server.teleport(player, CAMP + Vector3(40.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	thinks = brain.get_think_count()
	await _rig.advance(120)
	var close: int = brain.get_think_count() - thinks
	assert_true(close >= 18 and close <= 22, "10 Hz over 2 s: 20 thinks, got %d" % close)


func test_a_calm_near_npc_at_rest_is_not_simulated() -> void:
	await _start(1, CAMP + Vector3(100.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 3)
	var simulates: int = _rig.server.get_simulate_calls()
	await _rig.advance(120)
	assert_eq(_rig.server.get_simulate_calls() - simulates, 120, "only the player's body is simulated")
	assert_true(_activity().get_stats()["skipped_inputs"] > 0)


func test_a_camp_that_fights_does_not_sleep() -> void:
	var player: int = await _start(1, CAMP + Vector3(0.0, 0.0, -10.0))
	await _rig.advance(300)
	var brain: HfsmBrain = _first_brain()
	assert_true(brain.state != HfsmBrain.State.REST, "it noticed the player")
	_rig.server.teleport(player, FAR_PLAYER)
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	assert_false(_activity().is_asleep(brain.get_net_id()), "a camp in combat never sleeps, even if the player left")


func test_the_awake_cap_puts_the_farthest_camps_to_sleep_first() -> void:
	await _start(5, CAMP + Vector3(100.0, 0.0, 0.0), 2)
	_activity().awake_cap = 4
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	var asleep: Array[int] = []
	var awake: Array[int] = []
	for net_id: int in _rig.npcs().get_alive_ids():
		(asleep if _activity().is_asleep(net_id) else awake).append(net_id)
	assert_eq(awake.size(), 4, "two camps of two stay awake")
	assert_eq(asleep.size(), 6)
	var closest: float = 1.0e9
	for net_id: int in awake:
		closest = minf(closest, absf(_rig.entity(net_id).get_position().z))
	assert_eq(closest, 0.0, "the camp nearest to the player is among the awake")


func test_with_the_lod_off_everything_thinks_at_the_combat_rate() -> void:
	await _start(1, FAR_PLAYER)
	_activity().enabled = false
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	var brain: HfsmBrain = _first_brain()
	assert_false(_activity().is_asleep(brain.get_net_id()))
	var thinks: int = brain.get_think_count()
	await _rig.advance(120)
	assert_true(brain.get_think_count() - thinks >= 18 and brain.get_think_count() - thinks <= 22)


func test_a_sleeping_npc_is_out_of_the_combat_and_history_loops_and_a_woken_one_is_back() -> void:
	var player: int = await _start(1, FAR_PLAYER)
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	var net_id: int = _first_brain().get_net_id()
	var entity: NetEntity = _rig.entity(net_id)
	assert_true(entity.dormant, "the entity is dormant")
	var combat: CombatDirector = _rig.server.get_combat()
	assert_false(combat.get_active_sorted().has(combat.get_combatant(net_id)), "combat does not work on it")
	assert_true(combat.get_active_sorted().has(combat.get_combatant(player)), "but it does on the player")
	var tick: int = _rig.server.get_tick()
	assert_false(_rig.server.get_history().has_tick(net_id, tick), "history does not record it")
	assert_true(_rig.server.get_history().has_tick(player, tick), "and records the player")
	_rig.server.teleport(player, CAMP + Vector3(60.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	assert_false(entity.dormant, "woken")
	assert_true(combat.get_active_sorted().has(combat.get_combatant(net_id)), "combat works on it again")


func test_a_camp_sleeping_back_at_its_post_heals_its_npcs_and_returns_them() -> void:
	var player: int = await _start(1, CAMP + Vector3(100.0, 0.0, 0.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	var brain: HfsmBrain = _first_brain()
	var combatant: Combatant = _rig.combatant(brain.get_net_id())
	combatant.health = maxi(combatant.max_health / 2, 1)
	_rig.character(brain.get_net_id()).global_position += Vector3(3.0, 0.0, 0.0)
	_rig.server.teleport(player, FAR_PLAYER)
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 3)
	assert_true(_activity().is_asleep(brain.get_net_id()))
	assert_eq(combatant.health, combatant.max_health, "it sleeps healed")
	assert_true(_rig.character(brain.get_net_id()).global_position.distance_to(CAMP) < 0.5, "and at its post")


func test_the_realm_grouped_query_returns_the_same_targets_in_the_same_order_as_a_full_scan() -> void:
	await _start(1, FAR_PLAYER)
	var other: int = _rig.add_player(NpcRig.SOLMARCH, Vector3(-30.0, 0.05, 0.0))
	var third: int = _rig.add_player(NpcRig.VARDHEIM, Vector3(-20.0, 0.05, 5.0))
	await _rig.advance(NpcActivity.EVALUATION_TICKS * 2)
	var world: NpcWorld = _rig.npcs().get_world()
	world.begin_tick(_rig.server.get_tick() + 1)
	var found: Array[Combatant] = world.query_targets(Vector3(-25.0, 0.0, 0.0), 40.0, RealmCatalog.NEUTRAL_CODE, false)
	var ids: Array[int] = []
	for combatant: Combatant in found:
		ids.append(combatant.get_id())
	var expected: Array[int] = []
	for combatant: Combatant in _rig.server.get_combat().get_sorted():
		var offset: Vector3 = combatant.entity.get_position() - Vector3(-25.0, 0.0, 0.0)
		if combatant.is_alive() and not combatant.is_protected(world.tick) and Vector2(offset.x, offset.z).length() <= 40.0 \
				and combatant.entity.kind == NetProtocol.EntityKind.PLAYER:
			expected.append(combatant.get_id())
	assert_true(ids.has(other) and ids.has(third), "both realms' players are found")
	assert_eq(ids, expected, "ascending net_id, as the whole list used to give")


func test_the_stress_scene_puts_most_of_the_camps_to_sleep_and_reports_its_cost() -> void:
	var scene := NpcStress.new()
	var result: Dictionary = await scene.run(tree, 20, 4, 5, 120, true, 150, 7, true)
	await scene.stop()
	assert_eq(result["npcs"], 80, "20 camps of 4")
	assert_true(int(result["asleep"]) >= 60, "with the bots in one corner almost everything sleeps: %d" % int(result["asleep"]))
	assert_true(int(result["npc_p50_us"]) >= 0 and result["sections"].has("npc_cost"), "the NPC cost is measured per tick")
