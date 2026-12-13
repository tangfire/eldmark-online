class_name DialogueDefinition
extends Resource
## What an NPC says: a graph of [DialogueNode]s (docs/npcs.md section 6, MUN-18). One file per dialogue in
## [code]data/dialogues/[/code]; [DialogueCatalog] loads them and [DialogueValidator] checks them.
## [br][br]
## On the wire a dialogue travels as the 32-bit [method get_key] of its id and a node as its index in [member nodes], so
## the server never formats text: the client looks the node up in its own copy of the file.
## [br][br]
## Data only: nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

## Speaker tag that means "whoever opened this dialogue": the provisional windows of a service use it, since any NPC may open them.
const SPEAKER_NPC: StringName = &"@npc"

@export var id: StringName = &""
## The NPC that speaks by default ([code]npc_tag[/code]).
@export var speaker_tag: StringName = &""
## Entry nodes in order: the first whose conditions pass opens the dialogue.
@export var entries: Array[StringName] = []
@export var nodes: Array[DialogueNode] = []


## The wire key of this dialogue (the first 4 bytes of the SHA-256 of its id, never 0).
func get_key() -> int:
	return Interactable.key_of(id)


## Index of the node [param node_id] in [member nodes], or -1.
func index_of(node_id: StringName) -> int:
	for i: int in nodes.size():
		if nodes[i].node_id == node_id:
			return i
	return -1


## The node at [param index], or null.
func node_at(index: int) -> DialogueNode:
	return nodes[index] if index >= 0 and index < nodes.size() else null
