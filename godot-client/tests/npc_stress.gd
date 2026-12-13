class_name NpcStress
extends RefCounted
## Stress scene of the AI activity LOD (MUN-51): a 1.5 km flat zone with 240 NPCs in 60 camps and 20 wandering bots, run
## without a network and measured with [ServerMetrics]. It is used by [code]tools/ai/npc_stress.gd[/code] (the figures of
## the backlog) and by [code]test_npc_activity.gd[/code] (a small run).
## [br][br]
## "NPC cost" is the [constant ZoneServer.SECTION_NPC_COST] series: the brains, the simulation of the NPC bodies and the
## spawner step of each tick. Combat and snapshot work on the NPCs is part of the tick but not of that figure.

const HALF_SIZE: float = 750.0
const CAMP_DEFINITIONS: Array[StringName] = [&"wolf", &"bandit_swordsman", &"hollow_soldier", &"boar", &"bandit_archer"]

var rig: NpcRig = null


## Runs the scene and returns the figures: [code]npc_p50_us, npc_p99_us, npc_max_us, tick_p50_us, tick_p99_us, asleep,
## near, combat, npcs, bots[/code]. [param warmup_ticks] are advanced before measuring over [param ticks].
## With [param cluster] the bots stand together in a corner of the zone, so almost every camp sleeps.
func run(tree: SceneTree, camps: int, per_camp: int, bots: int, ticks: int, lod: bool, warmup_ticks: int = 300,
		rng_seed: int = 7, cluster: bool = false) -> Dictionary:
	rig = NpcRig.new()
	var rng := RandomNumberGenerator.new()
	rng.seed = rng_seed
	await rig.start_flat(tree, func(world: Node3D) -> void:
		var shape: BoxShape3D = (world.get_node("Suelo").get_child(0) as CollisionShape3D).shape as BoxShape3D
		shape.size = Vector3(HALF_SIZE * 2.0, 1.0, HALF_SIZE * 2.0)
		var columns: int = ceili(sqrt(float(camps)))
		var spacing: float = (HALF_SIZE * 2.0 - 120.0) / float(columns)
		for i: int in camps:
			var cell := Vector2(i % columns, i / columns)
			var at := Vector3(-HALF_SIZE + 60.0 + spacing * (cell.x + 0.5) + rng.randf_range(-20.0, 20.0), 0.05,
					-HALF_SIZE + 60.0 + spacing * (cell.y + 0.5) + rng.randf_range(-20.0, 20.0))
			NpcRig.add_spawner(world, "Camp%d" % i, CAMP_DEFINITIONS[i % CAMP_DEFINITIONS.size()], at,
					rng.randf_range(0.0, TAU), {&"max_alive": per_camp, &"level": 3}))
	if rig.npcs() != null:
		rig.npcs().get_activity().enabled = lod
	var player_ids: Array[int] = []
	for i: int in bots:
		var brain := CombatFixture.ScriptBrain.new(100 + i)
		var heading: Array = [rng.randf_range(0.0, TAU)]
		brain.script_fn = func(tick: int, position: Vector3, _yaw: float) -> PlayerInput:
			if tick % 300 == 0:
				heading[0] = rng.randf_range(0.0, TAU)
			if absf(position.x) > HALF_SIZE - 60.0 or absf(position.z) > HALF_SIZE - 60.0:
				heading[0] = atan2(position.x, position.z)
			var input := PlayerInput.new()
			input.tick = tick
			input.look_yaw = heading[0]
			input.move = Vector2.ZERO if cluster else Vector2(0.0, 1.0)
			return input
		var at: Vector3 = Vector3(rng.randf_range(-HALF_SIZE + 80.0, HALF_SIZE - 80.0), 0.05,
				rng.randf_range(-HALF_SIZE + 80.0, HALF_SIZE - 80.0))
		if cluster:
			at = Vector3(-HALF_SIZE + 20.0 + rng.randf_range(0.0, 10.0), 0.05, -HALF_SIZE + 20.0 + rng.randf_range(0.0, 10.0))
		var id: int = rig.add_player(NpcRig.VARDHEIM, at, brain)
		player_ids.append(id)
	await rig.advance_until_populated(900)
	await rig.advance(warmup_ticks)
	var metrics: ServerMetrics = rig.server.get_metrics()
	metrics.reset_sections()
	var before_ticks: int = metrics.summary()["ticks"]
	await rig.advance(ticks)
	var summary: Dictionary = metrics.summary()
	var activity: Dictionary = rig.npcs().get_activity().get_stats()
	var result: Dictionary = {
		"npcs": rig.npcs().get_alive_count(), "bots": bots, "lod": lod, "ticks": summary["ticks"] - before_ticks,
		"npc_p50_us": metrics.get_percentile_us(ZoneServer.SECTION_NPC_COST, 0.5),
		"npc_p99_us": metrics.get_percentile_us(ZoneServer.SECTION_NPC_COST, 0.99),
		"npc_max_us": metrics.get_max_us(ZoneServer.SECTION_NPC_COST),
		"tick_p50_us": metrics.get_percentile_us(ServerMetrics.SECTION_TICK, 0.5),
		"tick_p99_us": metrics.get_percentile_us(ServerMetrics.SECTION_TICK, 0.99),
		"sections": summary["sections"], "activity": activity,
		"asleep": activity.get("asleep", 0), "near": activity.get("near", 0), "combat": activity.get("combat", 0),
	}
	return result


func stop() -> void:
	if rig != null:
		await rig.stop()
	rig = null
