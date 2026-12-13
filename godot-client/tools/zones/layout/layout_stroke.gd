class_name LayoutStroke
extends Resource
## A polyline that shapes the relief (valleys, plateaus, ridges).

enum Mode { SET, ADD, MAX, MIN }

@export var id: StringName
@export var points: PackedVector2Array = PackedVector2Array()
## Height (SET, MAX, MIN) or height change (ADD), in meters.
@export var height: float = 0.0
## Width of the full effect and of the falloff on each side.
@export var width_m: float = 20.0
@export var falloff_m: float = 30.0
@export var mode: Mode = Mode.SET
