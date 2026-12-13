class_name InteractableNode
extends Node3D
## Marks an object of a zone scene as interactable (docs/npcs.md section 5, MUN-16): a door, a lever, a chest, an
## inscription... The client and the server load the same scene, build an [InteractableRegistry] from these nodes and so
## agree on every [member Interactable.key] and [member Interactable.index].
## [br][br]
## The node also carries the effect of the object in the scene itself: a door's leaf is a [StaticBody3D] whose collision
## switches off when the door opens (on the server, for the simulation, and on the client, so that its prediction matches);
## a chest's lid swings open on the client. With [member placeholder_visual] on and no children of its own the node builds
## a simple stand-in model, so a zone can place the object before its art exists.
## [br][br]
## The node holds no text. What a verb, a title or an inscription says belongs to the client (L10n): it looks the texts
## up by [member object_id] ([code]InteractionTexts[/code]).
## [br][br]
## Scene data: it names nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

## Stable text id of the object, unique in its zone ([code]&"vado_gris_vardheim_notice_board"[/code]).
@export var object_id: StringName = &""
@export var type: Interactable.Type = Interactable.Type.INSCRIPTION
## Reach in metres; 0 uses the default of the type (3 m for objects, 4 m for NPCs).
@export_range(0.0, 8.0, 0.1) var radius: float = 0.0
## Length of the channel in seconds (0: instant).
@export_range(0.0, 10.0, 0.1) var channel_seconds: float = 0.0
## true if each player gets the effect once (a camp chest).
@export var personal: bool = false
@export var required_level: int = 0
@export var requires_out_of_combat: bool = false
## The dialogue an NPC opens (an id of [code]data/dialogues/[/code]); only for [constant Interactable.Type.NPC].
@export var dialogue_id: StringName = &""
## Height (m) above the node of the point the player aims at.
@export_range(0.0, 3.0, 0.05) var focus_height: float = 0.9
## What a chest holds: an item id of the item database and how many.
@export var content_item: StringName = &""
@export_range(1, 99) var content_count: int = 1
## The people of an NPC ([code]&"vardheim"[/code]): the client stands a character of that realm at the marker.
@export var realm: StringName = &""
## Builds a stand-in model for the type when the node has no children.
@export var placeholder_visual: bool = true
## Degrees a door's leaf swings when open.
@export_range(30.0, 150.0, 1.0) var open_degrees: float = 100.0

const _WOOD: Color = Color(0.36, 0.24, 0.14)
const _DARK_WOOD: Color = Color(0.22, 0.15, 0.1)
const _IRON: Color = Color(0.2, 0.2, 0.22)
const _PAPER: Color = Color(0.82, 0.76, 0.6)
const _DOOR_SIZE: Vector3 = Vector3(1.4, 2.4, 0.16)
const _CHEST_SIZE: Vector3 = Vector3(0.9, 0.5, 0.55)

var _leaf: StaticBody3D = null
var _lid: Node3D = null
var _state: int = Interactable.STATE_DEFAULT
var _opened_locally: bool = false


func _ready() -> void:
	add_to_group(InteractableRegistry.GROUP)
	if placeholder_visual and get_child_count() == 0:
		_build_placeholder()


## The shared description of this object: the registry stores it and both sides validate against it.
func to_interactable() -> Interactable:
	var item := Interactable.new()
	item.id = object_id
	item.type = type
	item.position = global_position + Vector3(0.0, focus_height, 0.0) if is_inside_tree() \
			else position + Vector3(0.0, focus_height, 0.0)
	item.radius = radius if radius > 0.0 else Interactable.default_radius(type)
	item.channel_ticks = roundi(channel_seconds * float(Engine.physics_ticks_per_second))
	item.personal = personal
	item.required_level = required_level
	item.requires_out_of_combat = requires_out_of_combat
	item.dialogue_id = dialogue_id
	item.source = self
	return item


## Applies the shared [param new_state] of a door or lever: the leaf opens or closes and its collision follows. With
## [param animate] the leaf swings over a quarter of a second (the client); without it the change is immediate (the
## server, whose collision must be right on the tick it decides).
func apply_state(new_state: int, animate: bool = false) -> void:
	_state = new_state
	if _leaf == null:
		return
	var open: bool = new_state == Interactable.STATE_OPEN
	_leaf.collision_layer = 0 if open else PlayerCharacter.WORLD_COLLISION_LAYER
	var target: float = deg_to_rad(-open_degrees) if open else 0.0
	if animate and is_inside_tree():
		var tween: Tween = create_tween()
		tween.tween_property(_leaf, "rotation:y", target, 0.25).set_trans(Tween.TRANS_SINE)
	else:
		_leaf.rotation.y = target


func get_state() -> int:
	return _state


## The door's leaf, or null if this is not a door.
func get_leaf() -> StaticBody3D:
	return _leaf


## The solid bodies of the object, so that a line-of-sight ray towards it does not stop at its own model.
func get_body_rids() -> Array[RID]:
	var rids: Array[RID] = []
	for child: Node in find_children("*", "CollisionObject3D", true, false):
		rids.append((child as CollisionObject3D).get_rid())
	return rids


## Shows a chest as opened (the lid up) for this client. A chest is personal, so nobody else sees it change.
func show_opened(animate: bool = true) -> void:
	_opened_locally = true
	if _lid == null:
		return
	var target: float = deg_to_rad(-70.0)
	if animate and is_inside_tree():
		create_tween().tween_property(_lid, "rotation:x", target, 0.3).set_trans(Tween.TRANS_BACK)
	else:
		_lid.rotation.x = target


func is_shown_opened() -> bool:
	return _opened_locally


# --- Stand-in models --------------------------------------------------------------------------------------------

func _build_placeholder() -> void:
	match type:
		Interactable.Type.DOOR:
			_build_door()
		Interactable.Type.CHEST:
			_build_chest()
		Interactable.Type.INSCRIPTION:
			_build_board()
		Interactable.Type.LEVER:
			_build_lever()


# The leaf hinges on its left edge: the body sits at the hinge and the box is offset to the right of it.
func _build_door() -> void:
	for side: float in [-1.0, 1.0]:
		var post: MeshInstance3D = _box(Vector3(0.22, _DOOR_SIZE.y + 0.3, 0.3), _DARK_WOOD)
		post.position = Vector3(side * (_DOOR_SIZE.x * 0.5 + 0.11), (_DOOR_SIZE.y + 0.3) * 0.5, 0.0)
		add_child(post)
		var post_body: StaticBody3D = _solid(Vector3(0.22, _DOOR_SIZE.y + 0.3, 0.3))
		post_body.position = post.position
		add_child(post_body)
	var lintel: MeshInstance3D = _box(Vector3(_DOOR_SIZE.x + 0.44, 0.3, 0.3), _DARK_WOOD)
	lintel.position = Vector3(0.0, _DOOR_SIZE.y + 0.15, 0.0)
	add_child(lintel)
	_leaf = _solid(_DOOR_SIZE)
	_leaf.name = "Leaf"
	_leaf.position = Vector3(-_DOOR_SIZE.x * 0.5, 0.0, 0.0)
	_leaf.get_child(0).position = Vector3(_DOOR_SIZE.x * 0.5, _DOOR_SIZE.y * 0.5, 0.0)
	var plank: MeshInstance3D = _box(_DOOR_SIZE, _WOOD)
	plank.position = Vector3(_DOOR_SIZE.x * 0.5, _DOOR_SIZE.y * 0.5, 0.0)
	_leaf.add_child(plank)
	for y: float in [0.5, 1.9]:
		var band: MeshInstance3D = _box(Vector3(_DOOR_SIZE.x, 0.12, _DOOR_SIZE.z + 0.04), _IRON)
		band.position = Vector3(_DOOR_SIZE.x * 0.5, y, 0.0)
		_leaf.add_child(band)
	add_child(_leaf)


func _build_chest() -> void:
	var body: StaticBody3D = _solid(Vector3(_CHEST_SIZE.x, _CHEST_SIZE.y * 0.6, _CHEST_SIZE.z))
	body.position = Vector3(0.0, _CHEST_SIZE.y * 0.3, 0.0)
	add_child(body)
	var base: MeshInstance3D = _box(Vector3(_CHEST_SIZE.x, _CHEST_SIZE.y * 0.6, _CHEST_SIZE.z), _WOOD)
	base.position = Vector3(0.0, _CHEST_SIZE.y * 0.3, 0.0)
	add_child(base)
	# The lid hinges on its back edge.
	_lid = Node3D.new()
	_lid.name = "Lid"
	_lid.position = Vector3(0.0, _CHEST_SIZE.y * 0.6, -_CHEST_SIZE.z * 0.5)
	add_child(_lid)
	var lid_mesh: MeshInstance3D = _box(Vector3(_CHEST_SIZE.x, _CHEST_SIZE.y * 0.4, _CHEST_SIZE.z), _DARK_WOOD)
	lid_mesh.position = Vector3(0.0, _CHEST_SIZE.y * 0.2, _CHEST_SIZE.z * 0.5)
	_lid.add_child(lid_mesh)
	var clasp: MeshInstance3D = _box(Vector3(0.12, 0.16, 0.06), _IRON)
	clasp.position = Vector3(0.0, _CHEST_SIZE.y * 0.5, _CHEST_SIZE.z * 0.5 + 0.28)
	add_child(clasp)
	for x: float in [-0.35, 0.35]:
		var strap: MeshInstance3D = _box(Vector3(0.08, _CHEST_SIZE.y + 0.02, _CHEST_SIZE.z + 0.04), _IRON)
		strap.position = Vector3(x, _CHEST_SIZE.y * 0.5, 0.0)
		add_child(strap)


# A notice board: two posts, a board and a pinned sheet.
func _build_board() -> void:
	for side: float in [-1.0, 1.0]:
		var post: MeshInstance3D = _box(Vector3(0.14, 1.9, 0.14), _DARK_WOOD)
		post.position = Vector3(side * 0.7, 0.95, 0.0)
		add_child(post)
	var body: StaticBody3D = _solid(Vector3(1.6, 1.9, 0.2))
	body.position = Vector3(0.0, 0.95, 0.0)
	add_child(body)
	var board: MeshInstance3D = _box(Vector3(1.5, 0.95, 0.08), _WOOD)
	board.position = Vector3(0.0, 1.35, 0.0)
	add_child(board)
	var roof: MeshInstance3D = _box(Vector3(1.8, 0.1, 0.34), _DARK_WOOD)
	roof.position = Vector3(0.0, 1.95, 0.0)
	add_child(roof)
	for x: float in [-0.4, 0.3]:
		var sheet: MeshInstance3D = _box(Vector3(0.42, 0.56, 0.02), _PAPER)
		sheet.position = Vector3(x, 1.35, 0.06)
		sheet.rotation.z = deg_to_rad(x * 6.0)
		add_child(sheet)


func _build_lever() -> void:
	var base: MeshInstance3D = _box(Vector3(0.3, 0.9, 0.3), _IRON)
	base.position = Vector3(0.0, 0.45, 0.0)
	add_child(base)
	var body: StaticBody3D = _solid(Vector3(0.3, 0.9, 0.3))
	body.position = Vector3(0.0, 0.45, 0.0)
	add_child(body)
	var handle: MeshInstance3D = _box(Vector3(0.08, 0.5, 0.08), _WOOD)
	handle.position = Vector3(0.0, 1.1, 0.0)
	handle.rotation.z = deg_to_rad(-25.0)
	add_child(handle)


static func _box(size: Vector3, color: Color) -> MeshInstance3D:
	var mesh := BoxMesh.new()
	mesh.size = size
	var material := StandardMaterial3D.new()
	material.albedo_color = color
	material.roughness = 0.9
	mesh.material = material
	var instance := MeshInstance3D.new()
	instance.mesh = mesh
	return instance


# A solid body of the world layer with a box shape (its only child), centred on its origin.
static func _solid(size: Vector3) -> StaticBody3D:
	var body := StaticBody3D.new()
	body.collision_layer = PlayerCharacter.WORLD_COLLISION_LAYER
	body.collision_mask = 0
	var shape := CollisionShape3D.new()
	var box := BoxShape3D.new()
	box.size = size
	shape.shape = box
	body.add_child(shape)
	return body
