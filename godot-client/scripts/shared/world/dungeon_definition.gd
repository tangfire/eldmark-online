class_name DungeonDefinition
extends Resource
## An instanced dungeon (docs/world.md sections 6.7 and 8.2): one shared map with one entrance per realm.

@export var id: StringName
## English msgid, L10n context [code]place[/code].
@export var name_msgid: String
@export var level_min: int = 1
@export var level_max: int = 1
@export var group_min: int = 3
@export var group_max: int = 5
## The [ZoneDefinition] of its map (type DUNGEON, instanced).
@export var zone_id: StringName
## Realm -> [code]"<zone>/<pass>"[/code] of its entrance in that realm.
@export var entrances: Dictionary = {}
## Expected length of a run, in minutes (minimum, maximum).
@export var target_minutes: Vector2i = Vector2i(20, 40)
