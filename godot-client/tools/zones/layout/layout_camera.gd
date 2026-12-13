class_name LayoutCamera
extends Resource
## A review camera written by hand. [member position] and [member target] use zone coordinates but
## their y is meters above the ground (so the camera follows a regeneration of the relief).

@export var id: StringName
@export var position: Vector3 = Vector3.ZERO
@export var target: Vector3 = Vector3.ZERO
@export var fov: float = 60.0
