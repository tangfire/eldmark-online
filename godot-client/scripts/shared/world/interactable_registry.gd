class_name InteractableRegistry
extends RefCounted
## The interactables of a zone with a spatial index (docs/npcs.md section 5.2, MUN-16). The client and the server build
## it from the same scene ([method from_world]), so an object's [member Interactable.key] and [member Interactable.index]
## match on both sides.
## [br][br]
## The index is a grid of [constant CELL_SIZE]-metre cells on the ground plane: a query visits the cells its circle
## touches instead of every object.
## [br][br]
## Shared; no clock, no randomness.

## Group of the scene nodes that describe interactables ([InteractableNode]).
const GROUP: StringName = &"interactables"
## Side (m) of an index cell.
const CELL_SIZE: float = 8.0

var _items: Array[Interactable] = []
var _by_key: Dictionary[int, Interactable] = {}
var _cells: Dictionary[Vector2i, Array] = {}


## Builds the registry from the [InteractableNode]s of [param world] (the nodes of [constant GROUP] below it, in scene
## order: the order is the [member Interactable.index] and must be the same on both sides).
static func from_world(world: Node) -> InteractableRegistry:
	var registry := InteractableRegistry.new()
	if world == null or not world.is_inside_tree():
		return registry
	var nodes: Array[Node] = []
	for node: Node in world.get_tree().get_nodes_in_group(GROUP):
		if world.is_ancestor_of(node) and node.has_method(&"to_interactable"):
			nodes.append(node)
	# get_nodes_in_group() returns the nodes in the order of add_to_group(), which the engine does not promise to be
	# the scene order (a node that joins later goes last). The index is the object's wire identity, so it is assigned
	# in scene order: by the child index under the world, which both sides read from the same scene.
	nodes.sort_custom(func(a: Node, b: Node) -> bool: return _before(_order_key(world, a), _order_key(world, b)))
	for node: Node in nodes:
		registry.add(node.call(&"to_interactable") as Interactable)
	return registry


## Child indexes from [param world] down to [param node]: the scene order of the node.
static func _order_key(world: Node, node: Node) -> Array[int]:
	var key: Array[int] = []
	var current: Node = node
	while current != null and current != world:
		key.push_front(current.get_index())
		current = current.get_parent()
	return key


## true if [param a] comes before [param b] (a prefix comes first).
static func _before(a: Array[int], b: Array[int]) -> bool:
	for i: int in mini(a.size(), b.size()):
		if a[i] != b[i]:
			return a[i] < b[i]
	return a.size() < b.size()


## Adds [param item], giving it the next index. false (nothing added) if its key is taken: two ids with the same
## hash, or the same id twice.
func add(item: Interactable) -> bool:
	if item == null or _by_key.has(item.get_key()):
		return false
	item.index = _items.size() + 1
	_items.append(item)
	_by_key[item.get_key()] = item
	var cell: Vector2i = _cell_of(item.position)
	if not _cells.has(cell):
		_cells[cell] = []
	_cells[cell].append(item)
	return true


func size() -> int:
	return _items.size()


func get_all() -> Array[Interactable]:
	return _items


## The object with [param key], or null.
func by_key(key: int) -> Interactable:
	return _by_key.get(key)


## The object with [param index] (1-based), or null.
func by_index(index: int) -> Interactable:
	return _items[index - 1] if index >= 1 and index <= _items.size() else null


## The objects whose position is within [param radius] of [param point] on the ground plane (the cells the circle
## touches; the caller refines with the exact distance).
func near(point: Vector3, radius: float) -> Array[Interactable]:
	var out: Array[Interactable] = []
	var low: Vector2i = _cell_of(point - Vector3(radius, 0.0, radius))
	var high: Vector2i = _cell_of(point + Vector3(radius, 0.0, radius))
	for x: int in range(low.x, high.x + 1):
		for y: int in range(low.y, high.y + 1):
			var cell: Array = _cells.get(Vector2i(x, y), [])
			for item: Interactable in cell:
				if Vector2(item.position.x - point.x, item.position.z - point.z).length() <= radius:
					out.append(item)
	return out


static func _cell_of(point: Vector3) -> Vector2i:
	return Vector2i(floori(point.x / CELL_SIZE), floori(point.z / CELL_SIZE))
