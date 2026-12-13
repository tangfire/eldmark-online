class_name ZoneScatterData
extends Resource
## The trees and rocks of a zone as data, grouped by 64 m cells (MUN-45, docs/world.md 12.3).
##
## The zone generator scatters them once, from the [ZoneLayout] and a fixed seed, and saves the result. The same
## records give two things: the collisions that [CellColliders] creates in the gameplay layer (identical on client
## and server) and the meshes that [CellScatterVisual] draws in the visual layer (only the client loads it).
## Nothing is scattered at runtime.
##
## A record is [constant STRIDE] floats: variant, x, y, z, yaw, scale, collider radius and collider height
## (radius 0 means the instance is only drawn).

## Side of a cell in meters.
const CELL_M: float = 64.0
const STRIDE: int = 8
const F_VARIANT: int = 0
const F_X: int = 1
const F_Y: int = 2
const F_Z: int = 3
const F_YAW: int = 4
const F_SCALE: int = 5
const F_RADIUS: int = 6
const F_HEIGHT: int = 7

## Scene files of the meshes (the [constant F_VARIANT] field is an index here).
@export var variants: PackedStringArray = PackedStringArray()
## Distance (m) at which each variant stops being drawn.
@export var variant_range_m: PackedFloat32Array = PackedFloat32Array()
## Cells that have records: x and z of each, two numbers per cell, sorted.
@export var cell_keys: PackedInt32Array = PackedInt32Array()
## Records of each cell, in the order of [member cell_keys].
@export var cell_data: Array[PackedFloat32Array] = []

var _pending: Dictionary = {}


## Cell that contains the point (x, z).
static func cell_of(x: float, z: float) -> Vector2i:
	return Vector2i(int(floorf(x / CELL_M)), int(floorf(z / CELL_M)))


## Index of the variant for [param scene_path], added if it is new.
func variant_index(scene_path: String, range_m: float) -> int:
	for i: int in variants.size():
		if variants[i] == scene_path and is_equal_approx(variant_range_m[i], range_m):
			return i
	variants.append(scene_path)
	variant_range_m.append(range_m)
	return variants.size() - 1


## Adds a record. Call [method seal] when done.
func add_instance(variant: int, position: Vector3, yaw: float, scale: float, radius: float, height: float) -> void:
	var cell: Vector2i = cell_of(position.x, position.z)
	var records: PackedFloat32Array = _pending.get(cell, PackedFloat32Array())
	records.append_array(PackedFloat32Array([float(variant), position.x, position.y, position.z, yaw, scale, radius, height]))
	_pending[cell] = records


## Turns what was added into the stored arrays, with the cells in a fixed order.
func seal() -> void:
	var cells: Array = _pending.keys()
	cells.sort_custom(func(a: Vector2i, b: Vector2i) -> bool: return a.x < b.x or (a.x == b.x and a.y < b.y))
	cell_keys = PackedInt32Array()
	cell_data = []
	for cell: Vector2i in cells:
		cell_keys.append(cell.x)
		cell_keys.append(cell.y)
		cell_data.append(_pending[cell])
	_pending.clear()


func cell_count() -> int:
	return cell_data.size()


func cell_at(index: int) -> Vector2i:
	return Vector2i(cell_keys[index * 2], cell_keys[index * 2 + 1])


func instance_count() -> int:
	var total: int = 0
	for records: PackedFloat32Array in cell_data:
		total += records.size() / STRIDE
	return total


## Records that have a collider.
func collider_count() -> int:
	var total: int = 0
	for records: PackedFloat32Array in cell_data:
		for i: int in records.size() / STRIDE:
			if records[i * STRIDE + F_RADIUS] > 0.0:
				total += 1
	return total


## Position (x, z) and radius of every record that has a collider.
func colliders() -> Array[Vector3]:
	var out: Array[Vector3] = []
	for records: PackedFloat32Array in cell_data:
		for i: int in records.size() / STRIDE:
			var radius: float = records[i * STRIDE + F_RADIUS]
			if radius > 0.0:
				out.append(Vector3(records[i * STRIDE + F_X], records[i * STRIDE + F_Z], radius))
	return out
