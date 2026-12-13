class_name TravelPoint
extends Resource
## A fast travel pole (docs/world.md section 6.8). The markers exist from phase 6; the travel
## itself is phase 7 (MUN-33).

## Unique in the world: [code]<zone>/<pole>[/code].
@export var id: StringName
## Name of the marker in the gameplay layer.
@export var marker: StringName
## English msgid, L10n context [code]place[/code].
@export var name_msgid: String
## A hub (the capital's center, the Bastion) is a valid destination of free returns and of the cheap hop.
@export var hub: bool = false
@export var known_from_start: bool = false
## Quest whose completion opens the pole (the Bastion opens with "Call to the front"); empty = by discovery.
@export var unlock_quest: StringName
