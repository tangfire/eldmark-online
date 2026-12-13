class_name LayoutRiver
extends Resource
## A river: a polyline from upstream to downstream. The water level follows the ground, smoothed and
## never rising downstream, and the channel is cut under it.

@export var id: StringName
@export var points: PackedVector2Array = PackedVector2Array()
## Width of the water surface.
@export var width_m: float = 14.0
## Depth of the channel under the water, except at the fords.
@export var depth_m: float = 1.6
## Stretches of the river (distance along the polyline, from, to) where the bed is shallow.
@export var ford_ranges: PackedVector2Array = PackedVector2Array()
@export var ford_depth_m: float = 0.3
