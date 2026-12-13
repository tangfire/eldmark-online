class_name CellScatterVisual
extends Node3D
## Draws the trees and rocks of a [ZoneScatterData] (MUN-45): one [MultiMeshInstance3D] per 64 m cell and mesh
## variant, each with a visibility range, so that the camera culls and fades by cell and a far cell costs nothing
## (docs/world.md 12.3). It is in the visual layer: the dedicated server does not load it.

## Resource with the records.
@export var data: ZoneScatterData
## Meters over which a mesh fades out before its range ends.
@export var fade_margin_m: float = 20.0

static var _meshes: Dictionary = {}


func _ready() -> void:
	rebuild()


## Creates the nodes again from [member data].
func rebuild() -> void:
	for child: Node in get_children():
		child.queue_free()
	if data == null:
		return
	for index: int in data.cell_count():
		var by_variant: Dictionary = {}
		var records: PackedFloat32Array = data.cell_data[index]
		for i: int in records.size() / ZoneScatterData.STRIDE:
			var variant: int = int(records[i * ZoneScatterData.STRIDE + ZoneScatterData.F_VARIANT])
			if not by_variant.has(variant):
				by_variant[variant] = []
			by_variant[variant].append(i)
		var cell: Vector2i = data.cell_at(index)
		for variant: int in by_variant:
			_add_multimesh(cell, variant, records, by_variant[variant])


func _add_multimesh(cell: Vector2i, variant: int, records: PackedFloat32Array, picks: Array) -> void:
	var mesh: Mesh = mesh_of(data.variants[variant])
	if mesh == null:
		return
	var multimesh := MultiMesh.new()
	multimesh.transform_format = MultiMesh.TRANSFORM_3D
	multimesh.mesh = mesh
	multimesh.instance_count = picks.size()
	for n: int in picks.size():
		var k: int = int(picks[n]) * ZoneScatterData.STRIDE
		var scale: float = records[k + ZoneScatterData.F_SCALE]
		var basis: Basis = Basis(Vector3.UP, records[k + ZoneScatterData.F_YAW]).scaled(Vector3(scale, scale, scale))
		multimesh.set_instance_transform(n, Transform3D(basis, Vector3(records[k + ZoneScatterData.F_X],
				records[k + ZoneScatterData.F_Y], records[k + ZoneScatterData.F_Z])))
	var instance := MultiMeshInstance3D.new()
	instance.name = "c%d_%d_v%d" % [cell.x, cell.y, variant]
	instance.multimesh = multimesh
	instance.visibility_range_end = data.variant_range_m[variant]
	instance.visibility_range_end_margin = fade_margin_m
	instance.visibility_range_fade_mode = GeometryInstance3D.VISIBILITY_RANGE_FADE_SELF
	add_child(instance)


## First mesh of the scene at [param path], loaded once.
static func mesh_of(path: String) -> Mesh:
	if _meshes.has(path):
		return _meshes[path]
	var mesh: Mesh = null
	var scene: PackedScene = load(path) as PackedScene
	if scene != null:
		var root: Node = scene.instantiate()
		var found: MeshInstance3D = _first_mesh_instance(root)
		if found != null:
			mesh = found.mesh
		root.free()
	_meshes[path] = mesh
	return mesh


static func _first_mesh_instance(node: Node) -> MeshInstance3D:
	if node is MeshInstance3D:
		return node
	for child: Node in node.get_children():
		var found: MeshInstance3D = _first_mesh_instance(child)
		if found != null:
			return found
	return null
