extends TestCase
## M6-3C §F: the Go zone transport consumes the NPC combat output of the Go
## zone without any wire change (the tickfire protocol stays frozen):
## - SPAWN v3 max_health is remembered so the remote health bar of 300/500 HP
##   NPCs is quantized against its real maximum (was 100);
## - an NPC body's weapon (derived from its display name) is announced with
##   the original LOADOUT event so the remote animator picks the npc_*
##   clip set for the action byte the zone already replicates;
## - the HIT attack_id (Go catalog 1..10) is mapped to the client's
##   CombatCatalog attack id by name so NPC hits reach feedback/VFX as the
##   real attack (heavy vs light, bash, crush...).

class Spy extends GoZoneTransport:
	var packets: Array = []
	var applied: Array = []

	func _send_our(_out: PackedByteArray, _is_auth: bool) -> void:
		pass

	func _apply_snapshot(d: Dictionary) -> void:
		applied.append(d)
		super(d)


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


func _spawn_event(seq: int, target: int, name: String, max_health: int) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, 100)
	_app_u8(out, GoProtocol.EVENT_SPAWN)
	_app_u16(out, target)
	_app_u16(out, name.length())
	out.append_array(name.to_utf8_buffer())
	var at := out.size()
	out.resize(at + 16)
	out.encode_float(at, 0.0)
	out.encode_float(at + 4, 10.2)
	out.encode_float(at + 8, 0.0)
	out.encode_float(at + 12, 0.0)
	_app_u16(out, max_health)
	_app_u8(out, 0) # realm
	_app_u8(out, 0) # flags
	return out


func _hit_event(seq: int, attacker: int, target: int, zone_attack_id: int) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, 101)
	_app_u8(out, GoProtocol.EVENT_HIT)
	_app_u16(out, attacker)
	_app_u16(out, target)
	_app_u16(out, 110)
	_app_u8(out, 0)
	_app_u8(out, 0)
	_app_u32(out, zone_attack_id)
	return out


func _despawn_event(seq: int, target: int, reason: int = 0) -> PackedByteArray:
	var out := PackedByteArray()
	GoProtocol.write_header(out, GoProtocol.MSG_EVENT, 9, 1, 0)
	_app_u32(out, seq)
	_app_u32(out, 102)
	_app_u8(out, GoProtocol.EVENT_DESPAWN)
	_app_u16(out, target)
	_app_u8(out, reason)
	return out


func _record(net_id: int, health: int) -> PackedByteArray:
	var out := PackedByteArray()
	out.resize(GoProtocol.ENTITY_RECORD_BYTES)
	out.encode_u16(0, net_id)
	out.encode_float(2, 0.0)
	out.encode_float(6, 10.2)
	out.encode_float(10, 0.0)
	out.encode_u16(14, 0)
	out.encode_u16(16, health)
	out.encode_u8(18, 0)
	out.encode_u8(19, 0)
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


func test_spawn_max_health_and_weapon_loadout() -> void:
	var spy := _connect_spy()
	spy._handle_datagram(_spawn_event(1, 42, "Hollow Guard", 300))
	assert_eq(spy._max_health_by_net.get(42, 0), 300, "max health learned from SPAWN")
	assert_true(spy.packets.size() >= 2, "SPAWN then the derived LOADOUT were emitted")
	var spawn: NetMessages.EntitySpawn = NetMessages.EntitySpawn.decode(spy.packets[0])
	assert_true(spawn != null, "first packet is the original EntitySpawn")
	assert_eq(spawn.display_name, "Hollow Guard")
	var loadout: NetMessages.EntityEvent = NetMessages.EntityEvent.decode(spy.packets[1])
	assert_true(loadout != null, "second packet is an EntityEvent")
	assert_eq(loadout.event, NetMessages.EntityEvent.Kind.LOADOUT)
	assert_eq(loadout.net_id, 42)
	assert_eq(loadout.weapon_1, CombatCatalog.weapon_id(&"npc_hollow"),
		"Hollow Guard holds npc_hollow -> npc_hollow_clips.tres")
	assert_true(ResourceLoader.exists("res://data/animation/npc_hollow_clips.tres"))

	# Snapshot with 210/300 HP: the bar must show 70 %, not a clamped full bar.
	spy._handle_datagram(_whole(10, [_record(42, 210)]))
	var snap: NetMessages.Snapshot = NetMessages.Snapshot.decode(spy.packets.back())
	assert_true(snap != null, "snapshot decodes")
	var record: EntityRecord = null
	for r: EntityRecord in snap.records:
		if r.net_id == 42:
			record = r
	assert_true(record != null, "record present")
	assert_eq(record.health_q, EntityRecord.quantize_health(210, 300), "quantized against 300 max")
	assert_true(record.health_q < EntityRecord.HEALTH_Q_FULL, "not full at 210/300")

	spy._handle_datagram(_despawn_event(2, 42))
	assert_false(spy._max_health_by_net.has(42), "despawn forgets the max health")


func test_attack_catalog_ids_map_for_hit_events() -> void:
	var spy := _connect_spy()
	var names := {
		1: &"bow_drawn", 2: &"bow_quick",
		3: &"npc_captain_crush", 4: &"npc_captain_sweep",
		5: &"npc_guard_bash", 6: &"npc_guard_slash",
		7: &"npc_guardian_halberd", 8: &"npc_guardian_thrust",
		9: &"npc_hollow_slam", 10: &"npc_hollow_swipe",
		11: &"sword_heavy", 12: &"sword_light_1",
		13: &"sword_light_2", 14: &"sword_light_3",
	}
	for zone_id: int in names:
		var want: int = CombatCatalog.attack_id(names[zone_id])
		assert_true(want != 0, "client catalog has %s" % names[zone_id])
		assert_eq(spy._attack_id_for(42, zone_id), want, "zone attack %d maps to %s" % [zone_id, names[zone_id]])
	# Unknown zone id: remote -> 0, own -> the tracked own attack (fallback).
	assert_eq(spy._attack_id_for(42, 99), 0)
	spy._own_net_id = 7
	spy._own_attack_catalog_id = 1234
	assert_eq(spy._attack_id_for(7, 99), 1234, "own fallback stays")
	# A HIT delivered from the event lane carries the mapped client attack id.
	spy._handle_datagram(_hit_event(1, 42, 7, 4))
	var hit: NetMessages.EntityEvent = null
	for bytes: PackedByteArray in spy.packets:
		var ev: NetMessages.EntityEvent = NetMessages.EntityEvent.decode(bytes)
		if ev != null and ev.event == NetMessages.EntityEvent.Kind.HIT:
			hit = ev
	assert_true(hit != null, "HIT delivered")
	assert_eq(hit.attacker, 42)
	assert_eq(hit.amount, 110)
	assert_eq(hit.attack_id, CombatCatalog.attack_id(&"npc_captain_sweep"),
		"NPC sweep hit reaches feedback/VFX as npc_captain_sweep")


func test_projectile_spawn_and_despawn_are_transient() -> void:
	var spy := _connect_spy()
	# M6-4 §F / M7-01 §D: arrow events reuse SPAWN(name "arrow") and DESPAWN
	# reasons 4/5. The transport now bridges them into an original PROJECTILE
	# EntitySpawn/EntityDespawn so the existing ProjectileWorld draws and
	# retires them; they still never become ghost player bodies.
	spy._handle_datagram(_spawn_event(1, 60000, "arrow", 0))
	assert_eq(spy.packets.size(), 1, "arrow SPAWN emits one PROJECTILE EntitySpawn")
	var arrow: NetMessages.EntitySpawn = NetMessages.EntitySpawn.decode(spy.packets[0])
	assert_true(arrow != null, "the synthetic spawn decodes")
	assert_eq(arrow.kind, NetProtocol.EntityKind.PROJECTILE, "projectile kind, not a player body")
	assert_eq(arrow.net_id, 60000)
	assert_eq(arrow.projectile_def_id, CombatCatalog.projectile_id(&"arrow"), "catalog arrow definition")
	assert_true(arrow.velocity.length() > 1.0, "estimated velocity is non-zero")
	spy._handle_datagram(_hit_event(2, 60000, 7, 2))
	var hit: NetMessages.EntityEvent = null
	for bytes: PackedByteArray in spy.packets:
		var ev: NetMessages.EntityEvent = NetMessages.EntityEvent.decode(bytes)
		if ev != null and ev.event == NetMessages.EntityEvent.Kind.HIT:
			hit = ev
	assert_true(hit != null, "arrow HIT is delivered")
	assert_eq(hit.attack_id, CombatCatalog.attack_id(&"bow_quick"),
		"arrow hit carries the real bow_quick attack id")
	var before := spy.packets.size()
	spy._handle_datagram(_despawn_event(3, 60000, 4))
	assert_eq(spy.packets.size(), before + 1, "arrow DESPAWN reason 4 emits EntityDespawn")
	var despawn: NetMessages.EntityDespawn = NetMessages.EntityDespawn.decode(spy.packets.back())
	assert_true(despawn != null, "the synthetic despawn decodes")
	assert_eq(despawn.net_id, 60000)
	assert_eq(despawn.reason, NetProtocol.DespawnReason.IMPACT, "Go reason 4 maps to IMPACT")
	# A duplicate/late projectile despawn is consumed silently, never a body despawn.
	spy._handle_datagram(_despawn_event(4, 60000, 4))
	assert_eq(spy.packets.size(), before + 1, "duplicate projectile DESPAWN is ignored")
	# A real body after an arrow is still spawned normally.
	spy._handle_datagram(_spawn_event(5, 43, "Hollow Guard", 300))
	assert_true(spy.packets.size() > before + 1, "non-arrow SPAWN still emits EntitySpawn")
