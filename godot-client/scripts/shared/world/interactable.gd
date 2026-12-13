class_name Interactable
extends RefCounted
## Something in the world the player can act on with E: a door, a lever, a chest, an inscription, a quest object, a gathering
## node, a service NPC (docs/npcs.md section 5, MUN-16). It is plain data shared by the client (the "Press E" prompt, UI-27)
## and the server (the validation of INTERACT_REQUEST): both build the same list from the same zone scene
## ([InteractableRegistry]), so a [member key] names the same object on both sides.
## [br][br]
## Shared: no clock, no randomness and nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

## What it is.
enum Type { NPC, CIVILIAN, DOOR, LEVER, CHEST, INSCRIPTION, QUEST_OBJECT, GATHERING_NODE, TRAVEL_POST }

## The action the prompt offers: the verb the client shows (context [code]interact_verb[/code]). INTERACT_REQUEST
## carries only whether it is the primary action (0) or the secondary one (1, a door's close).
enum Verb { TALK, OPEN, CLOSE, USE, READ, PICK_UP, TRAVEL }

## Default radius (m) of objects and of NPCs (docs/npcs.md section 5.1).
const RADIUS_OBJECT: float = 3.0
const RADIUS_NPC: float = 4.0
## Metres the server adds to the radius when validating, so that a player who was in reach on the client's frame
## (interpolated positions) is not refused for the latency between the two.
const SERVER_TOLERANCE_M: float = 0.75
## Values of [member state] of a door or lever.
const STATE_DEFAULT: int = 0
const STATE_OPEN: int = 1
## Field id of the OBJECT_STATE that carries the state of an interactable (the message's [code]net_id[/code] is its
## [member index]). Fortress fields stay below it.
const STATE_FIELD_ID: int = 0xC0

## Stable text id of the object ([code]&"granvik_notice_board"[/code]); the wire [member key] comes from it.
var id: StringName = &""
var type: int = Type.INSCRIPTION
## Position (m) the player aims at and the distance is measured to: the middle of the object.
var position: Vector3 = Vector3.ZERO
## Reach (m) before the server's tolerance.
var radius: float = RADIUS_OBJECT
## Channel length in ticks (0: it takes effect at once).
var channel_ticks: int = 0
## true if each player gets the effect once (a camp chest); false for what everyone shares (a door).
var personal: bool = false
## The dialogue an NPC opens when talked to ([code]data/dialogues/<id>.tres[/code]); empty for anything else.
var dialogue_id: StringName = &""
## Level the character needs.
var required_level: int = 0
## true if it cannot be used in combat.
var requires_out_of_combat: bool = false
## Shared state (a door or lever: [constant STATE_DEFAULT] or [constant STATE_OPEN]). The server owns it.
var state: int = STATE_DEFAULT
## 1-based position in the zone's list: the [code]net_id[/code] of the OBJECT_STATE that replicates its state.
var index: int = 0
## The scene node that carries the effect (a Node3D), if any. Neither side relies on it for the rules.
var source: Object = null


## The 32-bit wire key of the text id [param text_id] (the first 4 bytes of its SHA-256, never 0).
static func key_of(text_id: StringName) -> int:
	var value: int = String(text_id).sha256_buffer().decode_u32(0)
	return value if value != 0 else 1


## The reach of a type when the scene does not say otherwise.
static func default_radius(object_type: int) -> float:
	if object_type == Type.NPC or object_type == Type.CIVILIAN or object_type == Type.TRAVEL_POST:
		return RADIUS_NPC
	return RADIUS_OBJECT


## The wire key of this object.
func get_key() -> int:
	return key_of(id)


## true if the shared state toggles (door, lever).
func is_stateful() -> bool:
	return type == Type.DOOR or type == Type.LEVER


## The verb the prompt offers now: a door says Close when open.
func get_verb() -> int:
	match type:
		Type.NPC, Type.CIVILIAN:
			return Verb.TALK
		Type.DOOR:
			return Verb.CLOSE if state == STATE_OPEN else Verb.OPEN
		Type.LEVER:
			return Verb.USE
		Type.CHEST:
			return Verb.OPEN
		Type.INSCRIPTION:
			return Verb.READ
		Type.QUEST_OBJECT, Type.GATHERING_NODE:
			return Verb.PICK_UP
		Type.TRAVEL_POST:
			return Verb.TRAVEL
	return Verb.USE
