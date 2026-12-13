class_name ZonePass
extends Resource
## A pass between two zones (docs/world.md section 8.1): a road leaving the map, a port, a gate in
## the wall or a dungeon entrance. Data only; the volume that triggers it lives in the gameplay layer
## of the zone, under the name [member id].

enum Kind { ROAD, PORT, WALL_GATE, DUNGEON_ENTRANCE, DUNGEON_EXIT }

## Name of the pass volume in the gameplay layer; unique within the world.
@export var id: StringName
@export var kind: Kind = Kind.ROAD
## Destination zone.
@export var to_zone: StringName
## Arrival (a name from the destination's [member ZoneDefinition.arrivals]) where the player appears.
@export var to_arrival: StringName
## Minimum level to cross. Mandatory in [constant Kind.WALL_GATE]; elsewhere crossing below it only warns.
@export var min_level: int = 0
## English msgid of the prompt ("Cross to Hondal"), L10n context [code]place_prompt[/code].
@export var prompt_msgid: String
