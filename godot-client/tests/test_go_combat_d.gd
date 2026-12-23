extends TestCase
## M7-01 §D: Go v0.5.1 -> Godot combat presentation bridge (headless).
## Verifies the visible/estimated parts that CAN be reconstructed from the
## frozen Go wire without modifying TickFire:
## - skill HIT ids 16384+ and status pulse ids 32768+ reach feedback as the
##   original CombatSource values (all six abilities/status labels);
## - an authoritative HIT source infers the player's weapon and emits the
##   existing LOADOUT event (bow/sword_shield) for remote and own bodies;
## - arrow SPAWN/DESPAWN become original PROJECTILE EntitySpawn/EntityDespawn
##   messages with estimated owner/source/speed, visible in ProjectileWorld
##   with quick/drawn/volley visual styles and proper impact/expiry recycle;
## - bow_slowing_shot's confirmed HIT synthesizes the slowed STATUS event;
## - own LOADOUT updates the local prediction weapon and Go-mode
##   reconciliation preserves fields absent from OwnState;
## - disconnect/zone reset clears transient projectile/weapon state.
## Anything estimated is documented as such: authoritative hits/despawns stay
## server events; server stamina/cooldown/status fields need the compatible
## extension described in architecture/PLAYER_COMBAT.md.

const BOW_QUICK: StringName = &"bow_quick"
const BOW_DRAWN: StringName = &"bow_drawn"

class Spy extends GoZoneTransport:
	var packets: Array = []

	func _send_our(_out: PackedByteArray, _is_auth: bool) -> void:
		pass


var _root: Node3D


func before_each() -> void:
	_root = Node3D.new()
	_root.name = "GoCombatDTest"
	tree.root.add_child(_root)


func after_each() -> void:
	if is_instance_valid(_root):
		tree.root.remove_child(_root)
		_root.free()
	_root = null
	await wait_process_frames()


func _connect_spy() -> Spy:
	var spy := Spy.new()
	spy._state = GoZoneTransport.St.CONNECTED
	spy._session_id = 9
	spy.packet_received.connect(
		func(_peer: int, bytes: PackedByteArray) -> void: spy.packets.append(bytes))
	return spy


func _app_u32(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 4)
	out.encode_u32(at, v)


func _app_u16(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 2)
	out.encode_u16(at, v)


func _app_u8(out: PackedByteArray, v: int) -> void:
	var at := out.size()
	out.resize(at + 1)
	out.encode_u8(at, v)


func _spawn_event(seq: int, target: int, name: String, max_health: int,
		x: float = 0.0, y: float = 10.2, z: float = 0.0, yaw: float = 0.0,
		realm: int = 1, flags: int = 0, tick: int = 100) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, tick)
	_app_u8(out, GoProtocol.EVENT_SPAWN)
	_app_u16(out, target)
	_app_u16(out, name.length())
	out.append_array(name.to_utf8_buffer())
	var at := out.size()
	out.resize(at + 16)
	out.encode_float(at, x)
	out.encode_float(at + 4, y)
	out.encode_float(at + 8, z)
	out.encode_float(at + 12, yaw)
	_app_u16(out, max_health)
	_app_u8(out, realm)
	_app_u8(out, flags)
	return out


func _arrow_spawn_event(seq: int, target: int, tick: int, x: float, y: float, z: float,
		yaw: float, realm: int = 1) -> PackedByteArray:
	return _spawn_event(seq, target, "arrow", 0, x, y, z, yaw, realm, 0, tick)


func _hit_event(seq: int, attacker: int, target: int, amount: int, zone_attack_id: int,
		flags: int = 0, tick: int = 101) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, tick)
	_app_u8(out, GoProtocol.EVENT_HIT)
	_app_u16(out, attacker)
	_app_u16(out, target)
	_app_u16(out, amount)
	_app_u8(out, 0)
	_app_u8(out, flags)
	_app_u32(out, zone_attack_id)
	return out


func _despawn_event(seq: int, target: int, reason: int, tick: int = 102) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, tick)
	_app_u8(out, GoProtocol.EVENT_DESPAWN)
	_app_u16(out, target)
	_app_u8(out, reason)
	return out


func _record(net_id: int, health: int, flags: int, action: int, x: float = 0.0,
		y: float = 10.2, z: float = 0.0) -> PackedByteArray:
	var out := PackedByteArray()
	out.resize(GoProtocol.ENTITY_RECORD_BYTES)
	out.encode_u16(0, net_id)
	out.encode_float(2, x)
	out.encode_float(6, y)
	out.encode_float(10, z)
	out.encode_u16(14, 0)
	out.encode_u16(16, health)
	out.encode_u8(18, flags)
	out.encode_u8(19, action)
	return out


func _whole(tick: int, records: Array) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_SNAPSHOT, 9, 1, 0)
	var fixed := PackedByteArray()
	fixed.resize(4 + 4 + 1 + 2 + 1 + 45)
	fixed.encode_u32(0, tick)
	fixed.encode_u32(4, tick - 1)
	out.append_array(fixed)
	out.append(records.size())
	for r: PackedByteArray in records:
		out.append_array(r)
	return out


func _whole_own(tick: int, health: int, max_health: int, flags: int,
		respawn_tick: int, records: Array) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_SNAPSHOT, 9, 1, 0)
	var fixed := PackedByteArray()
	fixed.resize(4 + 4 + 1 + 2 + 1 + 45)
	fixed.encode_u32(0, tick)
	fixed.encode_u32(4, tick - 1)
	fixed.encode_u8(40, flags)
	fixed.encode_u16(47, health)
	fixed.encode_u16(49, max_health)
	fixed.encode_u32(53, respawn_tick)
	out.append_array(fixed)
	out.append(records.size())
	for r: PackedByteArray in records:
		out.append_array(r)
	return out


func _events_of(spy: Spy, kind: int) -> Array:
	var out: Array = []
	for bytes: PackedByteArray in spy.packets:
		var ev: NetMessages.EntityEvent = NetMessages.EntityEvent.decode(bytes)
		if ev != null and ev.event == kind:
			out.append(ev)
	return out


func _spawns_of(spy: Spy) -> Array:
	var out: Array = []
	for bytes: PackedByteArray in spy.packets:
		var spawn: NetMessages.EntitySpawn = NetMessages.EntitySpawn.decode(bytes)
		if spawn != null:
			out.append(spawn)
	return out


func _setup_remote_shooter(spy: Spy, action_byte: int = 0, weapon: StringName = &"") -> void:
	# A remote player at (0,10.2,0): a snapshot gives it flags/action/position.
	spy._handle_datagram(_spawn_event(1, 42, "Ana", 100, 0.0, 10.2, 0.0, 0.0, 1, 0))
	spy.packets.clear()
	spy._handle_datagram(_whole(10, [
		_record(42, 100, GoProtocol.ENT_FLAG_PLAYER | GoProtocol.ENT_FLAG_GROUNDED,
				action_byte, 0.0, 10.2, 0.0),
	]))
	spy.packets.clear()
	if weapon != &"":
		spy._weapon_by_net[42] = CombatCatalog.weapon_id(weapon)


func test_skill_status_hit_ids_and_weapon_loadout_bridge() -> void:
	var spy := _connect_spy()
	var expected := {
		1: &"bow_evasive_shot", 2: &"bow_slowing_shot", 3: &"bow_volley",
		4: &"potion_health", 5: &"potion_stamina",
		6: &"shield_bash", 7: &"shield_rush", 8: &"shield_wall",
	}
	for ability_id: int in expected:
		var catalog_id: int = CombatCatalog.ability_id(expected[ability_id])
		assert_eq(catalog_id, ability_id, "catalog id of %s" % expected[ability_id])
		var source: int = 16384 + ability_id
		assert_eq(spy._attack_id_for(42, source), source, "skill hit id %d passes through" % source)
		assert_true(not CombatText.source_label(source).is_empty(),
				"feedback has a label for %s" % expected[ability_id])
	# Status pulses: 0x8000 | status catalog id.
	var bleed_pulse: int = 32768 + CombatCatalog.status_id(&"bleed")
	assert_eq(spy._attack_id_for(42, bleed_pulse), bleed_pulse, "status pulse passes through")
	assert_true(not CombatText.source_label(bleed_pulse).is_empty(), "status pulse has a label")

	# Remote player: bow_slowing_shot HIT emits LOADOUT(bow), STATUS(slowed), HIT.
	_setup_remote_shooter(spy)
	var slow_id: int = 16384 + CombatCatalog.ability_id(&"bow_slowing_shot")
	var slowed_status: int = CombatCatalog.status_id(&"slowed")
	var slowed: StatusTicks = CombatCatalog.status(slowed_status)
	spy._handle_datagram(_hit_event(2, 42, 7, 60, slow_id, 0, 200))
	assert_true(spy.packets.size() >= 3, "LOADOUT + STATUS + HIT emitted")
	var loadout: NetMessages.EntityEvent = NetMessages.EntityEvent.decode(spy.packets[0])
	assert_true(loadout != null and loadout.event == NetMessages.EntityEvent.Kind.LOADOUT,
			"first packet is the inferred LOADOUT")
	assert_eq(loadout.net_id, 42)
	assert_eq(loadout.weapon_1, CombatCatalog.weapon_id(&"bow"), "bow inferred from bow ability")
	var status: NetMessages.EntityEvent = NetMessages.EntityEvent.decode(spy.packets[1])
	assert_true(status != null and status.event == NetMessages.EntityEvent.Kind.STATUS,
			"second packet is the synthesized slowed STATUS")
	assert_eq(status.net_id, 7)
	assert_eq(status.source_entity, 42)
	assert_eq(status.op, NetMessages.EntityEvent.StatusOp.APPLIED)
	assert_eq(status.status_id, slowed_status)
	assert_eq(status.stacks, 1)
	assert_eq(status.until_tick, 200 + slowed.duration_ticks, "slow lasts its catalog duration")
	var hit: NetMessages.EntityEvent = NetMessages.EntityEvent.decode(spy.packets[2])
	assert_eq(hit.event, NetMessages.EntityEvent.Kind.HIT)
	assert_eq(hit.attack_id, slow_id, "HIT carries the ability source")
	# Tracker/UI consume the synthetic STATUS exactly like an original one.
	var tracker := StatusTracker.new()
	assert_true(tracker.handle_event(status), "status tracker accepts the synthesized event")
	assert_eq(tracker.get_active(200 + 1).size(), 1, "slowed visible on the next tick")
	assert_eq(tracker.get_active(200 + slowed.duration_ticks).size(), 0, "expires at until_tick")

	# Same weapon again: no duplicate LOADOUT; a sword ability switches it once.
	spy.packets.clear()
	spy._handle_datagram(_hit_event(3, 42, 7, 60, CombatCatalog.attack_id(BOW_QUICK), 0, 210))
	var loadouts := _events_of(spy, NetMessages.EntityEvent.Kind.LOADOUT)
	assert_eq(loadouts.size(), 0, "no redundant LOADOUT when the weapon is unchanged")
	spy.packets.clear()
	var bash_id: int = 16384 + CombatCatalog.ability_id(&"shield_bash")
	spy._handle_datagram(_hit_event(4, 42, 7, 60, bash_id, 0, 220))
	loadouts = _events_of(spy, NetMessages.EntityEvent.Kind.LOADOUT)
	assert_eq(loadouts.size(), 1, "shield ability infers sword_shield")
	assert_eq(loadouts[0].weapon_1, CombatCatalog.weapon_id(&"sword_shield"))
	spy.packets.clear()
	spy._handle_datagram(_hit_event(5, 42, 7, 60, bash_id, 0, 230))
	assert_eq(_events_of(spy, NetMessages.EntityEvent.Kind.LOADOUT).size(), 0, "no duplicate switch")

	# Blocked or lethal slowing hits do not synthesize the status.
	var blocked_spy := _connect_spy()
	_setup_remote_shooter(blocked_spy, 0, &"bow")
	blocked_spy._handle_datagram(_hit_event(2, 42, 7, 0, slow_id,
			NetMessages.EntityEvent.HIT_FLAG_BLOCKED, 240))
	assert_eq(_events_of(blocked_spy, NetMessages.EntityEvent.Kind.STATUS).size(), 0,
			"blocked slowing hit applies no status")
	blocked_spy.packets.clear()
	blocked_spy._handle_datagram(_hit_event(3, 42, 7, 300, slow_id,
			NetMessages.EntityEvent.HIT_FLAG_LETHAL, 250))
	assert_eq(_events_of(blocked_spy, NetMessages.EntityEvent.Kind.STATUS).size(), 0,
			"lethal slowing hit applies no status")

	# Own player: a bow HIT infers the bow and the own LIGHT snapshot maps to bow_quick.
	var own := _connect_spy()
	own._own_net_id = 7
	own._handle_datagram(_hit_event(1, 7, 42, 60, CombatCatalog.attack_id(BOW_QUICK), 0, 300))
	var own_loadouts := _events_of(own, NetMessages.EntityEvent.Kind.LOADOUT)
	assert_eq(own_loadouts.size(), 1, "own weapon inferred from own authoritative HIT")
	assert_eq(own_loadouts[0].net_id, 7)
	assert_eq(own_loadouts[0].weapon_1, CombatCatalog.weapon_id(&"bow"))
	var own_state: PlayerState = own._build_own_state({
		"x": 0.0, "y": 0.0, "z": 0.0, "vx": 0.0, "vy": 0.0, "vz": 0.0,
		"yaw": 0, "pitch": 0, "flags": GoProtocol.STATE_GROUNDED,
		"action": 1, "action_tick": 100, "combo_step": 1,
		"health": 100, "max_health": 100, "coyote": 0, "jump_buffer": 0,
		"respawn_tick": 0,
	})
	assert_eq(own_state.combat.weapon_id, CombatCatalog.weapon_id(&"bow"))
	assert_eq(own_state.combat.action, CombatState.Action.LIGHT)
	assert_eq(own_state.combat.action_id, CombatCatalog.attack_id(BOW_QUICK),
			"own LIGHT with inferred bow maps to bow_quick, not sword_light")
	# Feedback classification/labels accept an ability source without crashing.
	var feedback := CombatFeedback.new()
	var ability_hit := NetMessages.EntityEvent.hit(42, 300, 7, 60, 2, 0, bash_id)
	assert_eq(feedback.kind_of(ability_hit), HitMarker.Kind.HIT, "ability hit uses the normal marker")
	assert_eq(CombatText.attack_label(bash_id), CombatText.source_label(bash_id),
			"ability label reaches the damage text")
	feedback.free()


func test_arrow_bridge_quick_drawn_volley_despawn_and_reset() -> void:
	var spy := _connect_spy()
	spy._own_net_id = 7
	_setup_remote_shooter(spy, CombatState.Action.LIGHT, &"bow")
	# Quick arrow (action LIGHT with a bow).
	spy._handle_datagram(_arrow_spawn_event(2, 60001, 100, 0.0, 11.4, 0.0, 0.0, 1))
	var spawns := _spawns_of(spy)
	assert_eq(spawns.size(), 1, "one projectile EntitySpawn emitted")
	var quick: NetMessages.EntitySpawn = spawns[0]
	assert_eq(quick.kind, NetProtocol.EntityKind.PROJECTILE)
	assert_eq(quick.net_id, 60001)
	assert_eq(quick.owner_id, 42, "shooter matched from the last snapshot")
	assert_eq(quick.projectile_def_id, CombatCatalog.projectile_id(&"arrow"))
	assert_eq(quick.source, CombatCatalog.attack_id(BOW_QUICK), "quick source estimated")
	assert_eq(quick.volley_index, 0)
	assert_true(quick.velocity.z < -40.0 and quick.velocity.z > -50.0,
			"quick arrow flies along yaw at ~45 m/s: %s" % quick.velocity)

	# Drawn arrow (action HEAVY with a bow): distinct source and faster estimate.
	spy.packets.clear()
	spy._last_entities[42]["action"] = CombatState.Action.HEAVY \
			| (ActionMachine.PHASE_ACTIVE << 4)
	spy._handle_datagram(_arrow_spawn_event(3, 60002, 110, 0.0, 11.4, 0.0, 0.0, 1))
	var drawn: NetMessages.EntitySpawn = _spawns_of(spy)[0]
	assert_eq(drawn.source, CombatCatalog.attack_id(BOW_DRAWN), "drawn source estimated")
	assert_true(drawn.velocity.length() > quick.velocity.length() + 10.0,
			"drawn arrow estimate is faster than quick")

	# Volley: ability slot 0 (bow_volley) emits three arrows with distinct fan indices.
	spy.packets.clear()
	spy._last_entities[42]["action"] = CombatState.Action.ABILITY \
			| (ActionMachine.PHASE_ACTIVE << 4) | (0 << 6)
	var volley_source: int = CombatSource.make(CombatSource.Kind.ABILITY,
			CombatCatalog.ability_id(&"bow_volley"))
	for i: int in 3:
		spy._handle_datagram(_arrow_spawn_event(4 + i, 60003 + i, 120,
				0.0, 11.4, 0.0, -0.1 + 0.1 * float(i), 1))
	spawns = _spawns_of(spy)
	assert_eq(spawns.size(), 3, "three volley arrows")
	for i: int in 3:
		assert_eq(spawns[i].source, volley_source, "volley ability source")
		assert_eq(spawns[i].volley_index, i, "fan index assigned per shot")
		assert_eq(ProjectileWorld.visual_style(spawns[i].source), ProjectileWorld.STYLE_VOLLEY)

	# Unknown shooter far from every body: still drawn, marked unknown/estimated.
	spy.packets.clear()
	spy._handle_datagram(_arrow_spawn_event(7, 60006, 130, 50.0, 0.0, 50.0, 0.0, 1))
	var unknown: NetMessages.EntitySpawn = _spawns_of(spy)[0]
	assert_eq(unknown.owner_id, 0, "unknown shooter is explicit")
	assert_eq(unknown.source, CombatSource.NONE, "unknown source fallback")
	assert_true(unknown.velocity.length() > 40.0, "fallback speed still flies")

	# Despawn 4 -> IMPACT, 5 -> EXPIRED; duplicate projectile despawns are ignored.
	spy.packets.clear()
	spy._handle_datagram(_despawn_event(8, 60001, 4, 104))
	spy._handle_datagram(_despawn_event(9, 60002, 5, 114))
	spy._handle_datagram(_despawn_event(10, 60001, 4, 105))
	var despawns: Array = []
	for bytes: PackedByteArray in spy.packets:
		var d: NetMessages.EntityDespawn = NetMessages.EntityDespawn.decode(bytes)
		if d != null:
			despawns.append(d)
	assert_eq(despawns.size(), 2, "one despawn per projectile, duplicates consumed")
	assert_eq(despawns[0].reason, NetProtocol.DespawnReason.IMPACT)
	assert_eq(despawns[1].reason, NetProtocol.DespawnReason.EXPIRED)

	# Disconnect/zone switch: reset forgets transient ids/weapons/positions.
	spy._reset_session()
	assert_eq(spy._projectile_ids.size(), 0, "projectile ids cleared")
	assert_eq(spy._last_entities.size(), 0, "shooter cache cleared")
	assert_eq(spy._weapon_by_net.size(), 0, "weapon cache cleared")
	assert_eq(spy._last_own.size(), 0, "own cache cleared")
	spy._own_net_id = 7
	spy._state = GoZoneTransport.St.CONNECTED
	spy.packets.clear()
	spy._handle_datagram(_arrow_spawn_event(1, 60001, 200, 0.0, 11.4, 0.0, 0.0, 1))
	assert_eq(_spawns_of(spy).size(), 1, "reused projectile id emits after reset")

	# Ordering/duplicate: DESPAWN seq2 before SPAWN seq1 still applies spawn first;
	# a duplicate SPAWN with another seq for the live id is ignored.
	var ordered := _connect_spy()
	ordered._handle_datagram(_despawn_event(2, 60010, 4, 104))
	assert_eq(ordered.packets.size(), 0, "despawn waits for its spawn in seq order")
	ordered._handle_datagram(_arrow_spawn_event(1, 60010, 100, 0.0, 11.4, 0.0, 0.0, 1))
	assert_eq(ordered.packets.size(), 2, "spawn then despawn delivered in order")
	assert_true(NetMessages.EntitySpawn.decode(ordered.packets[0]) != null)
	assert_true(NetMessages.EntityDespawn.decode(ordered.packets[1]) != null)
	ordered._handle_datagram(_arrow_spawn_event(1, 60010, 100, 0.0, 11.4, 0.0, 0.0, 1))
	assert_eq(ordered.packets.size(), 2, "duplicate seq is re-acked, not redelivered")
	ordered._handle_datagram(_arrow_spawn_event(3, 60011, 101, 0.0, 11.4, 0.0, 0.0, 1))
	ordered._handle_datagram(_arrow_spawn_event(4, 60011, 101, 0.0, 11.4, 0.0, 0.0, 1))
	assert_eq(_spawns_of(ordered).size(), 2, "second spawn for the same live projectile id ignored")
	print("arrow bridge: quick/drawn/volley sources + estimated speeds, impact/expired despawn, reset/order/dup")


func test_arrow_visual_styles_and_projectile_world_recycle() -> void:
	var quick_source: int = CombatCatalog.attack_id(BOW_QUICK)
	var drawn_source: int = CombatCatalog.attack_id(BOW_DRAWN)
	var volley_source: int = CombatSource.make(CombatSource.Kind.ABILITY,
			CombatCatalog.ability_id(&"bow_volley"))
	var slow_source: int = CombatSource.make(CombatSource.Kind.ABILITY,
			CombatCatalog.ability_id(&"bow_slowing_shot"))
	assert_eq(ProjectileWorld.visual_style(quick_source), ProjectileWorld.STYLE_QUICK)
	assert_eq(ProjectileWorld.visual_style(drawn_source), ProjectileWorld.STYLE_DRAWN)
	assert_eq(ProjectileWorld.visual_style(volley_source), ProjectileWorld.STYLE_VOLLEY)
	assert_eq(ProjectileWorld.visual_style(slow_source), ProjectileWorld.STYLE_ABILITY)
	assert_eq(ProjectileWorld.visual_style(CombatSource.NONE), ProjectileWorld.STYLE_UNKNOWN)
	assert_true(ProjectileWorld.style_scale(ProjectileWorld.STYLE_DRAWN).z
			> ProjectileWorld.style_scale(ProjectileWorld.STYLE_QUICK).z, "drawn arrow is longer")

	var world := ProjectileWorld.new()
	world.install_visuals = true
	_root.add_child(world)
	var def_id: int = CombatCatalog.projectile_id(&"arrow")
	var quick := NetMessages.EntitySpawn.for_projectile(701, 100, 1, 42, def_id,
			quick_source, 0, false, Vector3(0, 1.4, 0), Vector3(0, 0, -45))
	var drawn := NetMessages.EntitySpawn.for_projectile(702, 100, 1, 42, def_id,
			drawn_source, 0, false, Vector3(0, 1.4, 0), Vector3(0, 0, -70))
	world.on_spawn(quick)
	world.on_spawn(quick) # duplicate spawn ignored
	world.on_spawn(drawn)
	assert_eq(world.get_live_count(), 2, "duplicate spawn ignored")
	world.draw(101.0, 101.0)
	var q: ProjectileWorld.Arrow = world.find_arrow(701)
	var d: ProjectileWorld.Arrow = world.find_arrow(702)
	assert_true(q != null and d != null, "both arrows alive")
	assert_true(q.visible and d.visible, "both drawn")
	assert_eq(ProjectileWorld.visual_style(q.source), ProjectileWorld.STYLE_QUICK)
	assert_eq(ProjectileWorld.visual_style(d.source), ProjectileWorld.STYLE_DRAWN)
	assert_true(q.node != null and d.node != null, "placeholder meshes created")
	assert_eq(q.node.scale, ProjectileWorld.style_scale(ProjectileWorld.STYLE_QUICK))
	assert_true(d.node.scale.is_equal_approx(ProjectileWorld.style_scale(ProjectileWorld.STYLE_DRAWN)),
			"drawn arrow is visually longer")
	assert_eq(d.node.material_override.albedo_color,
			ProjectileWorld.STYLE_COLORS[ProjectileWorld.STYLE_DRAWN])
	# Impact removes the quick arrow when its segment ends (no physics shape in
	# this headless fixture, so the last segment is the fallback fraction 1);
	# expiry removes the drawn one at its own despawn tick.
	world.on_despawn(701, 101, NetProtocol.DespawnReason.IMPACT)
	world.on_despawn(702, 103, NetProtocol.DespawnReason.EXPIRED)
	world.on_despawn(999, 101, NetProtocol.DespawnReason.IMPACT) # unknown id ignored
	world.draw(102.1, 102.1)
	assert_true(world.find_arrow(701) == null, "impact arrow retired at the end of its segment")
	assert_true(world.find_arrow(702) != null, "expired arrow stays until its despawn tick")
	world.draw(103.1, 103.1)
	assert_eq(world.get_live_count(), 0, "expired arrow retired")
	world.clear()
	world.on_spawn(NetMessages.EntitySpawn.for_projectile(703, 200, 1, 7, def_id,
			quick_source, 0, false, Vector3(0, 1.4, 0), Vector3(0, 0, -45)))
	world.draw(200.0, 200.0)
	assert_eq(world.get_live_count(), 1)
	world.on_despawn(703, 201, NetProtocol.DespawnReason.EXPIRED)
	world.draw(201.1, 201.1)
	assert_eq(world.get_live_count(), 0)
	world.clear()
	print("arrow visuals: quick/drawn/volley styles, impact/expiry recycle, duplicate/unknown ignored")


func test_own_loadout_and_go_prediction_preservation() -> void:
	var scene: PackedScene = load(NetClient.PLAYER_SCENE_PATH) as PackedScene
	var character: PlayerCharacter = scene.instantiate() as PlayerCharacter
	_root.add_child(character)
	var client := NetClient.new()
	client._character = character
	client._net_id = 5
	# Go mode: the own LOADOUT is the transport's inferred bridge event.
	var go_transport := Spy.new()
	client._transport = go_transport
	var bow_weapon: int = CombatCatalog.weapon_id(&"bow")
	character.combat.ability_ready[0] = 999
	var loadout := NetMessages.EntityEvent.loadout(5, 100, 0, bow_weapon, 0, 0)
	client._deliver_combat_event(loadout, true)
	assert_eq(character.combat.weapon_id, bow_weapon, "own LOADOUT updates the local weapon")
	assert_eq(character.combat.ability_ready[0], 0, "stale cooldowns of the old weapon cleared")

	# Go-mode reconciliation keeps fields the v0.5.1 OwnState cannot carry.
	var prediction := ClientPrediction.new()
	var server := CombatState.initial(CombatCatalog.rules(), bow_weapon)
	server.action = CombatState.Action.NONE
	var predicted := CombatState.initial(CombatCatalog.rules(), bow_weapon)
	var volley_id: int = CombatCatalog.ability_id(&"bow_volley")
	predicted.action = CombatState.Action.ABILITY
	predicted.action_id = volley_id
	predicted.action_tick = 50
	predicted.stamina = 720
	predicted.stamina_regen_tick = 140
	predicted.combat_flags = CombatState.FLAG_EXHAUSTED
	predicted.ability_ready[0] = 900
	predicted.consumable_ready_tick = 800
	predicted.consumable_charges = 0x12
	predicted.buffered = CombatState.BUFFER_DODGE | (4 << CombatState.BUFFER_TICKS_SHIFT)
	predicted.move_effect_ids[0] = CombatCatalog.status_id(&"slowed")
	predicted.move_effect_until[0] = 600
	prediction._preserve_go_combat_fields(server, predicted)
	assert_eq(server.stamina, 720, "predicted stamina preserved")
	assert_eq(server.combat_flags, CombatState.FLAG_EXHAUSTED, "exhausted flag preserved")
	assert_eq(server.ability_ready[0], 900, "predicted cooldown preserved for the HUD")
	assert_eq(server.consumable_ready_tick, 800)
	assert_eq(server.consumable_charges, 0x12)
	assert_eq(server.buffered, predicted.buffered)
	assert_eq(server.move_effect_ids[0], predicted.move_effect_ids[0])
	assert_eq(server.action, CombatState.Action.ABILITY, "non-LIGHT action survives a snapshot")
	assert_eq(server.action_id, volley_id)
	assert_eq(server.action_tick, 50)
	# A server LIGHT attack remains authoritative (not overwritten by a predicted NONE).
	var server_light := CombatState.initial(CombatCatalog.rules(), bow_weapon)
	server_light.action = CombatState.Action.LIGHT
	server_light.action_id = CombatCatalog.attack_id(BOW_QUICK)
	server_light.action_tick = 70
	var predicted_none := CombatState.initial(CombatCatalog.rules(), bow_weapon)
	prediction._preserve_go_combat_fields(server_light, predicted_none)
	assert_eq(server_light.action, CombatState.Action.LIGHT, "server LIGHT kept")
	assert_eq(server_light.action_tick, 70)
	client.free()
	go_transport.free()
	print("own loadout + Go prediction preservation: weapon/cooldown/stamina/non-LIGHT action")

## M7-02 §C offline replay: authoritative own health/heal/death/respawn blocks
## reach the original Snapshot consumers unchanged (HUD health bar / healing
## ghost / death screen), and session reset (disconnect or zone switch) clears
## transient projectile/weapon/health bookkeeping.
func test_own_health_heal_death_respawn_snapshot_and_reset_cleanup() -> void:
	var spy := _connect_spy()
	spy._own_net_id = 7
	var alive_flags: int = GoProtocol.ENT_FLAG_PLAYER | GoProtocol.ENT_FLAG_GROUNDED
	spy._handle_datagram(_whole_own(20, 40, 100, GoProtocol.STATE_GROUNDED, 0,
			[_record(7, 40, alive_flags, 0), _record(42, 300, 0, 0)]))
	var snap: NetMessages.Snapshot = NetMessages.Snapshot.decode(spy.packets.back())
	assert_true(snap != null, "damaged snapshot decodes")
	assert_eq(snap.health, 40, "authoritative health reaches the HUD")
	assert_eq(snap.max_health, 100, "authoritative max health reaches the HUD")
	assert_false(snap.is_dead(), "alive snapshot is not dead")
	assert_eq(snap.respawn_tick, 0, "alive snapshot has no respawn tick")

	spy._handle_datagram(_whole_own(21, 75, 100, GoProtocol.STATE_GROUNDED, 0,
			[_record(7, 75, alive_flags, 0)]))
	snap = NetMessages.Snapshot.decode(spy.packets.back())
	assert_eq(snap.health, 75, "healed health is authoritative, not extrapolated")

	spy._handle_datagram(_whole_own(22, 0, 100, GoProtocol.STATE_DEAD, 9999, []))
	snap = NetMessages.Snapshot.decode(spy.packets.back())
	assert_true(snap.is_dead(), "dead flag reaches the death screen")
	assert_eq(snap.health, 0, "dead snapshot carries zero health")
	assert_eq(snap.respawn_tick, 9999, "respawn tick reaches the death countdown")

	spy._handle_datagram(_whole_own(23, 100, 100, GoProtocol.STATE_GROUNDED, 0,
			[_record(7, 100, alive_flags, 0)]))
	snap = NetMessages.Snapshot.decode(spy.packets.back())
	assert_false(snap.is_dead(), "respawned snapshot clears DEAD")
	assert_eq(snap.health, 100, "respawned health is full")
	assert_eq(snap.respawn_tick, 0, "respawn tick clears after respawn")

	# Disconnect / zone switch uses _reset_session: transient Go bridge state
	# must not leak into the next zone/session.
	spy._max_health_by_net[42] = 300
	spy._weapon_by_net[42] = CombatCatalog.weapon_id(&"bow")
	spy._own_weapon_catalog_id = CombatCatalog.weapon_id(&"bow")
	spy._own_alt_weapon_catalog_id = CombatCatalog.weapon_id(&"sword_shield")
	spy._projectile_ids[60000] = true
	spy._last_entities[42] = {"dead": false, "realm": 1}
	spy._last_own = {"net_id": 7}
	spy._reset_session()
	assert_true(spy._max_health_by_net.is_empty(), "max health cache cleared")
	assert_true(spy._weapon_by_net.is_empty(), "inferred weapons cleared")
	assert_true(spy._projectile_ids.is_empty(), "transient projectile ids cleared")
	assert_true(spy._last_entities.is_empty(), "last entity cache cleared")
	assert_true(spy._last_own.is_empty(), "last own state cleared")
	assert_eq(spy._own_weapon_catalog_id, 0, "own inferred weapon cleared")
	assert_eq(spy._own_alt_weapon_catalog_id, 0, "own alt weapon cleared")
	spy.free()
