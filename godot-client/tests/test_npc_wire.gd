extends TestCase
## Tests of MUN-50: the level, rank, role and tag of an NPC on the wire (the 7 B tail of its ENTITY_SPAWN), the scaled
## damage of its blows and the level difference modifier in [CombatDirector].

var _rig: NpcRig = null


func after_each() -> void:
	if _rig != null:
		await _rig.stop()
	_rig = null


func _npc_spawn() -> NetMessages.EntitySpawn:
	var spawn := NetMessages.EntitySpawn.new()
	spawn.net_id = 77
	spawn.kind = NetProtocol.EntityKind.NPC
	spawn.spawn_tick = 1234
	spawn.realm = NetProtocol.Realm.NONE
	spawn.display_name = "Wolf"
	spawn.state = PlayerState.new()
	spawn.npc_def_id = 9
	spawn.npc_level = 14
	spawn.npc_rank = NpcDefinition.Rank.ELITE
	spawn.npc_role = NpcRole.Role.HOSTILE
	spawn.npc_tag = 0xCAFEBABE
	return spawn


func test_the_npc_spawn_carries_level_rank_role_and_tag_in_seven_bytes() -> void:
	var spawn: NetMessages.EntitySpawn = _npc_spawn()
	var bytes: PackedByteArray = spawn.encode()
	var name_offset: int = NetMessages.SPAWN_HEADER_SIZE + PlayerState.ENCODED_SIZE
	var tail: int = name_offset + 1 + spawn.display_name.to_utf8_buffer().size()
	assert_eq(NetMessages.NPC_SPAWN_TAIL_SIZE, 9, "u16 npc_def_id and 7 B")
	assert_eq(bytes.size(), tail + 9, "the SPAWN size")
	assert_eq(bytes.decode_u16(tail), 9, "u16 npc_def_id")
	assert_eq(bytes.decode_u8(tail + 2), 14, "u8 level")
	assert_eq(bytes.decode_u8(tail + 3), NpcDefinition.Rank.ELITE, "u8 rank")
	assert_eq(bytes.decode_u8(tail + 4), NpcRole.Role.HOSTILE, "u8 role")
	assert_eq(bytes.decode_u32(tail + 5), 0xCAFEBABE, "u32 tag")
	var back: NetMessages.EntitySpawn = NetMessages.EntitySpawn.decode(bytes)
	if assert_not_null(back, "it decodes"):
		assert_eq(back.npc_def_id, 9)
		assert_eq(back.npc_level, 14)
		assert_eq(back.npc_rank, NpcDefinition.Rank.ELITE)
		assert_eq(back.npc_role, NpcRole.Role.HOSTILE)
		assert_eq(back.npc_tag, 0xCAFEBABE)
		assert_eq(back.display_name, "Wolf")


func test_the_decode_rejects_a_level_a_rank_or_a_role_that_do_not_exist() -> void:
	var good: PackedByteArray = _npc_spawn().encode()
	var tail: int = good.size() - 9
	var bad_level: PackedByteArray = good.duplicate()
	bad_level[tail + 2] = ProgressMessages.MAX_LEVEL + 1
	assert_null(NetMessages.EntitySpawn.decode(bad_level), "level above the cap")
	var bad_rank: PackedByteArray = good.duplicate()
	bad_rank[tail + 3] = NetMessages.NPC_MAX_RANK + 1
	assert_null(NetMessages.EntitySpawn.decode(bad_rank), "rank above the eighth")
	var bad_role: PackedByteArray = good.duplicate()
	bad_role[tail + 4] = NpcRole.MAX_ROLE + 1
	assert_null(NetMessages.EntitySpawn.decode(bad_role), "role that does not exist")
	assert_null(NetMessages.EntitySpawn.decode(good.slice(0, good.size() - 1)), "one byte short")


func test_the_encode_saturates_what_does_not_fit() -> void:
	var spawn: NetMessages.EntitySpawn = _npc_spawn()
	spawn.npc_level = 200
	spawn.npc_rank = 99
	spawn.npc_role = 99
	var back: NetMessages.EntitySpawn = NetMessages.EntitySpawn.decode(spawn.encode())
	if assert_not_null(back):
		assert_eq(back.npc_level, ProgressMessages.MAX_LEVEL)
		assert_eq(back.npc_rank, NetMessages.NPC_MAX_RANK)
		assert_eq(back.npc_role, NpcRole.MAX_ROLE)


func test_the_difference_modifier_is_four_percent_per_level_beyond_two_capped_at_forty() -> void:
	var attacker: Combatant = _player_combatant(0)
	attacker.npc_level = 10
	attacker.npc_output_scale = 1.5
	var victim: Combatant = _player_combatant(10)
	assert_near(CombatDirector.npc_damage_scale(attacker, victim), 1.5, 1e-9, "same level: just the output scale")
	victim.entity.level = 8
	assert_near(CombatDirector.npc_damage_scale(attacker, victim), 1.5, 1e-9, "two levels are free")
	victim.entity.level = 5
	assert_near(CombatDirector.npc_damage_scale(attacker, victim), 1.5 * 1.12, 1e-9, "+5: three beyond the free two")
	victim.entity.level = 1
	assert_near(CombatDirector.npc_damage_scale(attacker, victim), 1.5 * 1.28, 1e-9, "+9: seven beyond the free two")
	victim.entity.level = 12
	attacker.npc_level = 40
	victim.entity.level = 1
	assert_near(CombatDirector.npc_damage_scale(attacker, victim), 1.5 * 1.4, 1e-9, "capped at 40 %")
	attacker.npc_level = 3
	victim.entity.level = 30
	assert_near(CombatDirector.npc_damage_scale(attacker, victim), 1.5 * 0.6, 1e-9, "a much lower NPC hits 40 % less")
	victim.entity.level = 0
	assert_near(CombatDirector.npc_damage_scale(attacker, victim), 1.5, 1e-9, "a victim without a level: no modifier")


func test_a_character_or_a_literal_npc_has_no_scale() -> void:
	var player: Combatant = _player_combatant(20)
	var literal: Combatant = _player_combatant(0)
	assert_near(CombatDirector.npc_damage_scale(player, player), 1.0, 1e-9, "a player")
	assert_near(CombatDirector.npc_damage_scale(literal, player), 1.0, 1e-9, "an NPC of Vado Gris (level 0)")
	assert_near(CombatDirector.npc_damage_scale(null, player), 1.0, 1e-9, "no attacker (the environment)")


func _player_combatant(level: int) -> Combatant:
	var entity := NetEntity.new()
	entity.level = level
	return Combatant.new(entity, null, null, null, 1000)


func test_the_server_spawns_the_npc_with_its_level_rank_role_and_tag() -> void:
	_rig = NpcRig.new()
	await _rig.start_flat(tree, func(world: Node3D) -> void:
		NpcRig.add_spawner(world, "Alfa", &"wolf_alpha", Vector3(0.0, 0.05, 0.0), 0.0,
				{"level": 6, "npc_tag": &"wolf_alpha_test"}))
	assert_true(await _rig.advance_until_populated(), "the alpha appears")
	var alive: Array[int] = _rig.alive_of(&"wolf_alpha")
	if not assert_eq(alive.size(), 1):
		return
	var entity: NetEntity = _rig.entity(alive[0])
	var definition: NpcDefinition = NpcCatalog.get_definition(&"wolf_alpha")
	var level: int = NpcStats.level_for(definition, 6)
	assert_eq(entity.npc_level, level, "the camp level plus its offset")
	assert_eq(entity.npc_rank, int(definition.rank))
	assert_eq(entity.npc_role, NpcRole.Role.HOSTILE)
	assert_true(entity.npc_tag != 0, "the tag is the hash of the spawner's")
	var combatant: Combatant = _rig.combatant(alive[0])
	assert_eq(combatant.npc_level, level)
	assert_near(combatant.npc_output_scale, NpcStats.output_scale(definition, level), 1e-9)
	var spawn: NetMessages.EntitySpawn = NetMessages.EntitySpawn.decode(entity.encode_spawn(1, false))
	if assert_not_null(spawn, "its SPAWN decodes"):
		assert_eq(spawn.npc_level, level)
		assert_eq(spawn.npc_rank, int(definition.rank))
		assert_eq(spawn.npc_tag, entity.npc_tag)


func test_an_npc_of_vado_gris_keeps_level_zero_and_unit_scale() -> void:
	_rig = NpcRig.new()
	await _rig.start_flat(tree, func(world: Node3D) -> void:
		NpcRig.add_spawner(world, "Hueco", &"hollow", Vector3(0.0, 0.05, 0.0)))
	assert_true(await _rig.advance_until_populated(), "the Hollow appears")
	var alive: Array[int] = _rig.alive_of(&"hollow")
	if assert_eq(alive.size(), 1):
		assert_eq(_rig.entity(alive[0]).npc_level, 0, "no level: the normalized zone")
		assert_near(_rig.combatant(alive[0]).npc_output_scale, 1.0, 1e-9)


func test_a_wolf_hits_a_player_with_the_scaled_damage_and_the_difference_modifier() -> void:
	# The same wolf (level 10) and the same light attack against three players: level 10 (no modifier), level 2 (+8 levels:
	# +24 %) and level 40 (-30 levels: -40 %). The damage is the formula with the scale of CombatDirector.npc_damage_scale.
	var results: Dictionary = {}
	for player_level: int in [10, 2, 40]:
		_rig = NpcRig.new()
		await _rig.start_flat(tree, func(world: Node3D) -> void:
			NpcRig.add_spawner(world, "Lobo", &"wolf", Vector3(0.0, 0.05, 0.0), 0.0, {"level": 10}))
		var player: int = _rig.add_player(NetProtocol.Realm.VARDHEIM, Vector3(2.0, 0.05, 0.0))
		_rig.entity(player).level = player_level
		_rig.combatant(player).max_health = 100000
		_rig.combatant(player).health = 100000
		assert_true(await _rig.advance_until_populated(), "the wolf appears")
		var wolf: int = _rig.alive_of(&"wolf")[0]
		var found: bool = await _rig.advance_until(func() -> bool:
			return not _plain_hits(_rig, player).is_empty(), 1500, 6)
		if assert_true(found, "the wolf lands a plain light hit on the level %d player" % player_level):
			var event: NetMessages.EntityEvent = _plain_hits(_rig, player)[0]
			var attack: AttackTicks = CombatCatalog.attack(event.attack_id)
			var scale: float = CombatDirector.npc_damage_scale(_rig.combatant(wolf), _rig.combatant(player))
			var expected: DamageFormula.Result = DamageFormula.compute(attack.base_damage, 0, 0, 0,
					attack.charge_damage_scale, false, false, 0.0, 0.0, 0, 0, CombatCatalog.rules().crit_multiplier,
					scale, 0.0)
			assert_eq(event.amount, expected.damage, "the damage the formula gives with the NPC scale %f" % scale)
			results[player_level] = event.amount
		await _rig.stop()
		_rig = null
	if results.size() == 3:
		assert_true(results[2] > results[10], "a lower-level player takes more")
		assert_true(results[40] < results[10], "a higher-level player takes less")


# Hits of an NPC on [param player] that are not critical, blocked or part of a charge.
func _plain_hits(rig: NpcRig, player: int) -> Array[NetMessages.EntityEvent]:
	var found: Array[NetMessages.EntityEvent] = []
	for event: NetMessages.EntityEvent in rig.events_of(NetMessages.EntityEvent.Kind.HIT):
		if event.net_id != player or event.hit_flags != 0:
			continue
		var attack: AttackTicks = CombatCatalog.attack(event.attack_id)
		if attack != null and attack.charge_min_ticks == 0:
			found.append(event)
	return found
