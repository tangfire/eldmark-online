extends Node3D
## Comparison sample for the Vardheim gallery (ART-22): a small house made of Village MegaKit walls recolored with
## the realm materials of Vardheim (dark wood, gray stone) as docs/zones/hondal.md asks, with a plank gable roof.
## The kit has no gable roof of its own, so the roof is two boxes with the realm wood. Door and windows face +Z.

const WALL: String = "res://assets/models/environment/village/wall_uneven_brick_straight.gltf"
const DOOR: String = "res://assets/models/environment/village/wall_uneven_brick_door_round.gltf"
const WINDOW: String = "res://assets/models/environment/village/wall_uneven_brick_window_wide_round.gltf"
const REALM: String = "res://assets/materials/realms/vardheim/"
## Material name of the kit -> realm material.
const RECOLOR: Dictionary = {
	"MI_WoodTrim": "wood.tres", "MI_Plaster": "stone_wall.tres", "MI_UnevenBrick": "stone_wall.tres",
}


func _ready() -> void:
	var front: Array[String] = [WINDOW, DOOR, WINDOW]
	for i: int in 3:
		_wall(front[i], Vector3((i - 1) * 2.0, 0.0, 2.0), 0.0)
		_wall(WALL, Vector3((1 - i) * 2.0, 0.0, -2.0), PI)
	for i: int in 2:
		_wall(WALL, Vector3(3.0, 0.0, -1.0 + i * 2.0), PI * 0.5)
		_wall(WALL, Vector3(-3.0, 0.0, 1.0 - i * 2.0), -PI * 0.5)
	var wood: Material = load(REALM + "planks.tres") as Material
	for side: float in [-1.0, 1.0]:
		var roof: MeshInstance3D = MeshInstance3D.new()
		var box: BoxMesh = BoxMesh.new()
		box.size = Vector3(7.0, 0.18, 3.1)
		roof.mesh = box
		roof.material_override = wood
		roof.position = Vector3(0.0, 4.0, side * 1.15)
		roof.rotation.x = side * deg_to_rad(36.0)
		add_child(roof)


func _wall(path: String, at: Vector3, yaw: float) -> void:
	var wall: Node3D = (load(path) as PackedScene).instantiate() as Node3D
	wall.position = at
	wall.rotation.y = yaw
	add_child(wall)
	for node: Node in wall.find_children("*", "MeshInstance3D", true, false):
		var mesh_node: MeshInstance3D = node as MeshInstance3D
		for surface: int in mesh_node.mesh.get_surface_count():
			var source: Material = mesh_node.mesh.surface_get_material(surface)
			if source != null and RECOLOR.has(source.resource_name):
				mesh_node.set_surface_override_material(surface, load(REALM + String(RECOLOR[source.resource_name])) as Material)
