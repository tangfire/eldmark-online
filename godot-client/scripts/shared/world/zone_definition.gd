class_name ZoneDefinition
extends Resource
## One map of the world (docs/world.md section 8.1): its place in the realm, size, scenes, passes and caps.
## One [code].tres[/code] per zone in [code]data/zones/[/code], gathered by [WorldDefinition] and read
## through [ZoneCatalog]. The shared part loads nothing visual: client resources are paths, never
## preloaded, so the server does not load them.

enum Type { CAPITAL, PVE, BORDER, DUNGEON, WARZONE, SKIRMISH, TEST }

## [code][a-z0-9_]{1,32}[/code].
@export var id: StringName
## English msgid, L10n context [code]place[/code].
@export var name_msgid: String
@export var type: Type = Type.PVE
## Owning realm; empty in Eldrun, the Vado Gris, dungeons and tests.
@export var realm: StringName
## A value of [enum Zones.PvpMode] (SAFE in capitals, PvE zones, borders and dungeons).
@export var pvp_mode: int = 0
## 0 = no levels (capital, RvR).
@export var level_min: int = 0
@export var level_max: int = 0
## Eldrun, the Vado Gris and the test world: the rules of level 60 for everybody.
@export var normalized: bool = false
@export var playable_size_m: Vector2 = Vector2.ZERO
## A multiple of 256 (Terrain3D regions); (0, 0) in interiors and tests.
@export var terrain_size_m: Vector2i = Vector2i.ZERO
## Scene the server loads. Empty while the zone is only planned: [ZoneCatalog] does not offer it to run.
@export_file("*.tscn") var gameplay_scene: String
## Client-only scene (a path, never preloaded).
@export var visual_scene: String
## Marker names. The ticket's arrival is index + 1 (0 = the zone decides), so at most 255.
@export var arrivals: PackedStringArray = PackedStringArray()
@export var passes: Array[ZonePass] = []
@export var travel_points: Array[TravelPoint] = []
## Dungeons whose entrance is in this zone.
@export var dungeon_ids: Array[StringName] = []
## Ids of the strongholds of this zone (unique across the world).
@export var fortress_ids: Array[StringName] = []
## Admitted realms. Empty = its own realm ([member realm]), or all of them if it has none.
@export var admitted_realms: Array[StringName] = []
## Default capacity of the server per channel; 0 = the server configuration's.
@export var max_players_per_channel: int = 48
## 1 = no channels (Eldrun).
@export var max_channels: int = 4
@export var instanced: bool = false
@export var day_night: bool = true
@export var weather_set: StringName
@export var biome_profile: String
@export var map_definition: String
## Position 0..1 on the world map (UI-32).
@export var world_map_anchor: Vector2 = Vector2.ZERO
@export var budget: ZoneBudget


## Realms that may enter this zone: [member admitted_realms] or, if empty, the zone's own realm or,
## with no realm, the three of them.
func effective_admitted_realms() -> Array[StringName]:
	var result: Array[StringName] = []
	if not admitted_realms.is_empty():
		result.assign(admitted_realms)
	elif realm != &"":
		result.append(realm)
	else:
		result.assign(RealmCatalog.REALM_IDS)
	return result


## The pass named [param pass_id], or null.
func find_pass(pass_id: StringName) -> ZonePass:
	for zone_pass: ZonePass in passes:
		if zone_pass.id == pass_id:
			return zone_pass
	return null


## The passes of this zone that lead to [param zone_id].
func passes_to(zone_id: StringName) -> Array[ZonePass]:
	var result: Array[ZonePass] = []
	for zone_pass: ZonePass in passes:
		if zone_pass.to_zone == zone_id:
			result.append(zone_pass)
	return result
