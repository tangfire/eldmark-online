class_name ServiceNpcBody
extends RefCounted
## The body of a service NPC in the client's world (MUN-18, MUN-55, ART-26): the zone scene marks the NPC with an
## [InteractableNode] and the server never draws it; the client stands a character of the NPC's people at that spot, idle,
## wearing the default look of its realm. It is a stand-in until the civilian kit (ART-26) gives the named NPCs their own looks.
## [br][br]
## Client only.

const NODE_NAME: String = "ServiceBody"


## Stands a character at [param marker], of the people of the realm named [param realm_id]. Returns the visual, or null if the
## marker already has a body or the character could not be built.
static func attach(marker: Node3D, realm_id: StringName, with_nameplate: bool = true) -> HumanoidVisual:
	if marker == null or marker.has_node(NODE_NAME):
		return null
	var scene: PackedScene = load("res://scenes/characters/player_character.tscn") as PackedScene
	var body: PlayerCharacter = scene.instantiate() as PlayerCharacter if scene != null else null
	if body == null:
		return null
	body.name = NODE_NAME
	# Nobody simulates it: without this the animator would see it in the air and show the fall pose.
	body.grounded = true
	# The model faces -x at rest and a marker's front is -z, so a quarter turn makes the NPC look where its marker looks.
	body.rotation.y = -PI * 0.5
	marker.add_child(body)
	var visual: HumanoidVisual = HumanoidVisual.install_replacing_placeholder(body)
	if visual == null:
		return null
	var realm_code: int = _code_of(realm_id)
	AppearanceApplier.apply_bytes(visual, PackedByteArray(), realm_code)
	visual.set_unarmed()
	if with_nameplate and marker.get(&"object_id") != null:
		_add_nameplate(marker, DialogueTexts.speaker(StringName(marker.get(&"object_id"))))
	return visual


# A floating name above the NPC's head, always facing the camera (a stand-in for the nameplates of UI-73).
static func _add_nameplate(marker: Node3D, text: String) -> void:
	if text.is_empty():
		return
	var plate := Label3D.new()
	plate.name = "Nameplate"
	plate.text = text
	plate.billboard = BaseMaterial3D.BILLBOARD_ENABLED
	plate.no_depth_test = true
	plate.fixed_size = false
	plate.pixel_size = 0.0035
	plate.font_size = 48
	plate.outline_size = 14
	plate.modulate = Color(0.95, 0.85, 0.5)
	plate.outline_modulate = Color(0.05, 0.04, 0.03, 0.9)
	plate.position = Vector3(0.0, 2.35, 0.0)
	marker.add_child(plate)


# The wire code of a realm id (Vardheim when it is unknown).
static func _code_of(realm_id: StringName) -> int:
	for code: int in [NetProtocol.Realm.VARDHEIM, NetProtocol.Realm.SOLMARCH, NetProtocol.Realm.ASKARRA]:
		if RealmCatalog.id_of_code(code) == realm_id:
			return code
	return NetProtocol.Realm.VARDHEIM
