class_name ServiceNpcMarker
extends InteractableNode
## A service NPC of a zone scene (docs/npcs.md section 7.1, MUN-55): the merchant, the armorer, the banker, the Master of the
## Orders, a mentor... It is an [InteractableNode] of type NPC that also names who it is. The server never draws it; it holds
## the NPC's place, its role (which services it may open) and the dialogue it speaks. The client stands a body at it.
## [br][br]
## [member npc_tag] is unique in the world and doubles as the object id the client uses to look up the NPC's name and title.
## [member npc_name] is a proper name and is never translated; it must be one of [constant NameRules.RESERVED] so that no
## player can take it ([ServiceNpcValidator] checks it).
## [br][br]
## Scene data: it names nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

## Unique in the world ([code]&"vado_gris_vardheim_merchant"[/code]); it is also the object id.
@export var npc_tag: StringName = &""
## The proper name ("Torvald").
@export var npc_name: String = ""
@export var role: NpcRole.Role = NpcRole.Role.CIVILIAN
## The capital this NPC serves ("isenholm"), empty outside a capital. The validator counts the required roles per capital.
@export var capital: StringName = &""


func _init() -> void:
	type = Interactable.Type.NPC
	placeholder_visual = false


func _ready() -> void:
	if object_id == &"":
		object_id = npc_tag
	super._ready()


## The facts the validator and the tools read.
func to_record() -> Dictionary:
	return {
		"tag": npc_tag, "name": npc_name, "role": role, "realm": realm, "capital": capital, "dialogue_id": dialogue_id,
		"node": String(get_path()) if is_inside_tree() else String(name),
	}
