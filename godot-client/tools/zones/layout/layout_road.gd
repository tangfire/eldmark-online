class_name LayoutRoad
extends Resource
## A road: a polyline whose ground is flattened across and limited in slope along.

enum Kind { MAIN, TRAIL, PAVED_ELD }

@export var id: StringName
@export var points: PackedVector2Array = PackedVector2Array()
@export var kind: Kind = Kind.MAIN
## Width in meters (main 6, trail 3 by default; 0 uses the default of the kind).
@export var width_m: float = 0.0


func get_width() -> float:
	if width_m > 0.0:
		return width_m
	return 3.0 if kind == Kind.TRAIL else 6.0


## Maximum slope along the road, in degrees (docs/world.md 8.4: 18 on main roads, 25 on trails).
func get_max_slope_deg() -> float:
	return 25.0 if kind == Kind.TRAIL else 18.0
