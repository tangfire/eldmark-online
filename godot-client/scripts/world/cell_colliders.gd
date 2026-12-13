class_name CellColliders
extends Node3D
## Collisions of the trees and rocks of a zone (MUN-45): one static body per 64 m cell with one cylinder shape
## per trunk or rock, made straight on the [PhysicsServer3D] from a [ZoneScatterData]. A node per trunk would
## neither load in 5 s nor fit the server's memory on a 2 km zone (docs/world.md W11).
##
## The bodies are created when the node enters the tree and freed when it leaves. They are the same on client and
## server because they come from the same data.

## Resource with the records.
@export var data: ZoneScatterData
## Physics layer of the bodies (the static world).
@export var collision_layer: int = 1

var _bodies: Array[RID] = []
var _shapes: Dictionary = {}


func _ready() -> void:
	rebuild()


func _exit_tree() -> void:
	clear()


## Creates the bodies again from [member data].
func rebuild() -> void:
	clear()
	if data == null or not is_inside_tree():
		return
	var space: RID = get_world_3d().space
	for index: int in data.cell_count():
		var records: PackedFloat32Array = data.cell_data[index]
		var body: RID = PhysicsServer3D.body_create()
		PhysicsServer3D.body_set_mode(body, PhysicsServer3D.BODY_MODE_STATIC)
		PhysicsServer3D.body_set_collision_layer(body, collision_layer)
		PhysicsServer3D.body_set_collision_mask(body, 0)
		var added: int = 0
		for i: int in records.size() / ZoneScatterData.STRIDE:
			var k: int = i * ZoneScatterData.STRIDE
			var radius: float = records[k + ZoneScatterData.F_RADIUS]
			if radius <= 0.0:
				continue
			var height: float = records[k + ZoneScatterData.F_HEIGHT]
			var origin := Vector3(records[k + ZoneScatterData.F_X], records[k + ZoneScatterData.F_Y] + height * 0.5,
					records[k + ZoneScatterData.F_Z])
			PhysicsServer3D.body_add_shape(body, _shape_for(radius, height), Transform3D(Basis.IDENTITY, origin))
			added += 1
		if added == 0:
			PhysicsServer3D.free_rid(body)
			continue
		PhysicsServer3D.body_set_space(body, space)
		_bodies.append(body)


func clear() -> void:
	for body: RID in _bodies:
		PhysicsServer3D.free_rid(body)
	_bodies.clear()
	for shape: RID in _shapes.values():
		PhysicsServer3D.free_rid(shape)
	_shapes.clear()


func body_count() -> int:
	return _bodies.size()


## Shapes are shared by size (to 5 cm) so that thousands of trunks make a few hundred shapes.
func _shape_for(radius: float, height: float) -> RID:
	var key: Vector2i = Vector2i(roundi(radius * 20.0), roundi(height * 20.0))
	if not _shapes.has(key):
		var shape: RID = PhysicsServer3D.cylinder_shape_create()
		PhysicsServer3D.shape_set_data(shape, {"radius": float(key.x) / 20.0, "height": float(key.y) / 20.0})
		_shapes[key] = shape
	return _shapes[key]
