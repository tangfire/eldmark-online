class_name WorldDefinition
extends Resource
## The whole world (docs/world.md section 8.2): every zone and dungeon plus the realm entry points.
## Lives in [code]data/world/world.tres[/code] and is read through [ZoneCatalog].

## Must equal [member LevelCurve.level_cap].
@export var level_cap: int = 60
@export var zones: Array[ZoneDefinition] = []
@export var dungeons: Array[DungeonDefinition] = []
## Realm -> the zone a new character of that realm starts in (zone 1).
@export var realm_entry: Dictionary = {}
## Realm -> its capital.
@export var realm_capital: Dictionary = {}
## Realm -> its border zone (the one with the wall gates).
@export var realm_border: Dictionary = {}
@export var warzone: StringName = &"eldrun"
## Gold cost multipliers per zone hop (docs/world.md section 6.8; the money values are PRG-12's).
@export var travel_costs: Dictionary = {}


func find_zone(zone_id: StringName) -> ZoneDefinition:
	for zone: ZoneDefinition in zones:
		if zone.id == zone_id:
			return zone
	return null


func find_dungeon(dungeon_id: StringName) -> DungeonDefinition:
	for dungeon: DungeonDefinition in dungeons:
		if dungeon.id == dungeon_id:
			return dungeon
	return null
