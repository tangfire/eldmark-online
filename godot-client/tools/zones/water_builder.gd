class_name ZoneWaterBuilder
extends RefCounted
## Water surface of the rivers of a [ZoneLayout] (visual layer): one ribbon mesh per river at the
## water level of [ZoneHeightField], as wide as the river. Swimming and deep water are MUN-44.

const WATER_MATERIAL_PATH: String = "res://assets/materials/water/river_eldrun.tres"
const STEP_M: float = 4.0


## A "Water" node with one [MeshInstance3D] per river (empty if the layout has no rivers).
static func build(field: ZoneHeightField) -> Node3D:
	var group := Node3D.new()
	group.name = "Water"
	var material: Material = load(WATER_MATERIAL_PATH) as Material
	for i: int in field.layout.rivers.size():
		var river: LayoutRiver = field.layout.rivers[i]
		if river.points.size() < 2 or i >= field.river_levels.size():
			continue
		var mesh: ArrayMesh = _ribbon(field, river, field.river_levels[i])
		var instance := MeshInstance3D.new()
		instance.name = String(river.id) if river.id != &"" else "River%d" % i
		instance.mesh = mesh
		instance.material_override = material
		instance.cast_shadow = GeometryInstance3D.SHADOW_CASTING_SETTING_OFF
		group.add_child(instance)
	return group


static func _ribbon(field: ZoneHeightField, river: LayoutRiver, levels: PackedFloat32Array) -> ArrayMesh:
	var samples: PackedVector2Array = field._resample(river.points)
	var vertices: PackedVector3Array = PackedVector3Array()
	var normals: PackedVector3Array = PackedVector3Array()
	var uvs: PackedVector2Array = PackedVector2Array()
	var indices: PackedInt32Array = PackedInt32Array()
	var half: float = river.width_m * 0.5 + 1.0
	var travelled: float = 0.0
	for i: int in samples.size():
		var previous: Vector2 = samples[maxi(i - 1, 0)]
		var next: Vector2 = samples[mini(i + 1, samples.size() - 1)]
		var direction: Vector2 = (next - previous).normalized()
		var side := Vector2(-direction.y, direction.x)
		var level: float = levels[mini(i, levels.size() - 1)]
		var left: Vector2 = samples[i] + side * half
		var right: Vector2 = samples[i] - side * half
		vertices.append(Vector3(left.x, level, left.y))
		vertices.append(Vector3(right.x, level, right.y))
		normals.append(Vector3.UP)
		normals.append(Vector3.UP)
		uvs.append(Vector2(0.0, travelled / river.width_m))
		uvs.append(Vector2(1.0, travelled / river.width_m))
		if i > 0:
			travelled += samples[i].distance_to(samples[i - 1])
			var v: int = i * 2
			indices.append_array(PackedInt32Array([v - 2, v - 1, v, v - 1, v + 1, v]))
	var arrays: Array = []
	arrays.resize(Mesh.ARRAY_MAX)
	arrays[Mesh.ARRAY_VERTEX] = vertices
	arrays[Mesh.ARRAY_NORMAL] = normals
	arrays[Mesh.ARRAY_TEX_UV] = uvs
	arrays[Mesh.ARRAY_INDEX] = indices
	var mesh := ArrayMesh.new()
	mesh.add_surface_from_arrays(Mesh.PRIMITIVE_TRIANGLES, arrays)
	return mesh
