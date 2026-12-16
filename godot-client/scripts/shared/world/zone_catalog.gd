class_name ZoneCatalog
extends RefCounted
## Read access to the world data ([code]data/world/world.tres[/code], docs/world.md section 8.2).
## [Zones], [NetZones] and [RealmCatalog] read the registry of zones from here instead of keeping
## constant dictionaries.
## [br][br]
## The world lists every planned zone, but only the ones with a [member ZoneDefinition.gameplay_scene]
## can be run: [method has_scene] and [method scene_zone_ids] speak of those, [method has_zone] and
## [method zone_ids] of all.

const PATH: String = "res://data/world/world.tres"

## M6-1: two local zone instances (vado_gris_a / vado_gris_b) share the base
## zone's definition — same map, same rules, different server processes. The
## wire zone_id keeps the instance suffix (tickets and WELCOME carry it), so
## every catalog lookup resolves through this alias.
const INSTANCE_ALIAS: Dictionary = {
	&"vado_gris_a": &"vado_gris",
	&"vado_gris_b": &"vado_gris",
}

static var _world: WorldDefinition = null
static var _by_id: Dictionary = {}


## The world definition, loaded once.
static func world() -> WorldDefinition:
	if _world == null:
		_world = ResourceLoader.load(PATH) as WorldDefinition
		if _world == null:
			push_error("[Eldmark] Cannot load the world definition %s" % PATH)
			_world = WorldDefinition.new()
		_by_id.clear()
		for zone_def: ZoneDefinition in _world.zones:
			_by_id[zone_def.id] = zone_def
	return _world


## Drops the cached world so the next read loads it again (tests that edit the data).
static func reset() -> void:
	_world = null
	_by_id.clear()


## The definition of [param zone_id], or null. Zone instances resolve to
## their base zone (see [member INSTANCE_ALIAS]).
static func zone(zone_id: StringName) -> ZoneDefinition:
	world()
	var found: Variant = _by_id.get(zone_id, null)
	if found == null:
		found = _by_id.get(INSTANCE_ALIAS.get(zone_id, &""), null)
	return found as ZoneDefinition


## true if the world lists [param zone_id] (planned or not).
static func has_zone(zone_id: StringName) -> bool:
	return zone(zone_id) != null


## true if [param zone_id] has a gameplay scene, so a server can run it.
static func has_scene(zone_id: StringName) -> bool:
	var found: ZoneDefinition = zone(zone_id)
	return found != null and not found.gameplay_scene.is_empty()


## Gameplay scene path of [param zone_id], or an empty string.
static func scene_path(zone_id: StringName) -> String:
	var found: ZoneDefinition = zone(zone_id)
	return found.gameplay_scene if found != null else ""


## PvP mode ([enum Zones.PvpMode] value) of [param zone_id]; SAFE (0) if unknown.
static func pvp_mode(zone_id: StringName) -> int:
	var found: ZoneDefinition = zone(zone_id)
	return found.pvp_mode if found != null else 0


## Default capacity per channel of [param zone_id]; 0 if unknown or without one of its own.
static func max_players(zone_id: StringName) -> int:
	var found: ZoneDefinition = zone(zone_id)
	return found.max_players_per_channel if found != null else 0


## true if [param zone_id] is normalized (the rules of level 60 for everybody); false if unknown.
static func is_normalized(zone_id: StringName) -> bool:
	var found: ZoneDefinition = zone(zone_id)
	return found.normalized if found != null else false


## Realms admitted in [param zone_id] ([method ZoneDefinition.effective_admitted_realms]); empty if unknown.
static func admitted_realms(zone_id: StringName) -> Array[StringName]:
	var found: ZoneDefinition = zone(zone_id)
	if found == null:
		var none: Array[StringName] = []
		return none
	return found.effective_admitted_realms()


## Ids of every zone of the world, sorted.
static func zone_ids() -> Array[StringName]:
	var ids: Array[StringName] = []
	for zone_def: ZoneDefinition in world().zones:
		ids.append(zone_def.id)
	ids.sort_custom(_by_text)
	return ids


## Ids of the zones that have a gameplay scene, sorted.
static func scene_zone_ids() -> Array[StringName]:
	var ids: Array[StringName] = []
	for zone_def: ZoneDefinition in world().zones:
		if not zone_def.gameplay_scene.is_empty():
			ids.append(zone_def.id)
	ids.sort_custom(_by_text)
	return ids


## The zone a new character of [param realm] starts in, or an empty id.
static func entry_zone(realm: StringName) -> StringName:
	return StringName(world().realm_entry.get(realm, &""))


static func _by_text(a: StringName, b: StringName) -> bool:
	return String(a) < String(b)
