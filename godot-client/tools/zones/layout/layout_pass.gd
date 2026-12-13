class_name LayoutPass
extends Resource
## Where a pass of the [ZoneDefinition] is in the world, and the arrival that others use to come in.

@export var id: StringName
## The id of the arrival that players take when they come through this pass (empty if none).
@export var arrival_id: StringName = &""
@export var position: Vector2 = Vector2.ZERO
@export var facing_deg: float = 0.0
## Radius of the trigger.
@export var radius_m: float = 4.0
