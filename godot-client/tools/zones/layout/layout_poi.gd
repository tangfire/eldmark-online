class_name LayoutPoi
extends Resource
## A placed point of interest (docs/world.md 6.9). The template and the dressing arrive with MUN-57;
## the kit places its center, flattens the ground and leaves a marker.

@export var id: StringName
@export var template: StringName = &""
@export var position: Vector2 = Vector2.ZERO
@export var rotation_deg: float = 0.0
@export var level: int = 1
@export var realm_variant: StringName = &""
## Hub it belongs to (an entry of [member ZoneLayout.hub_order]).
@export var hub: StringName = &""
@export var tags: PackedStringArray = PackedStringArray()
## Radius of the flat ground around the center.
@export var flatten_radius_m: float = 18.0
