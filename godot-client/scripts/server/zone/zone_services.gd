class_name ZoneServices
extends RefCounted
## The services service NPCs open on the server (docs/npcs.md section 7.1, MUN-55): the vendor, the repair, the bank, the
## specialization and the travel windows. [ZoneDialogues] calls [method open_service] when a player chooses an option that holds
## an OPEN_* action; this subsystem checks that the NPC's role provides that service, that the player is within
## [constant ZoneDialogues.CHOOSE_DISTANCE_M] of the NPC and out of combat, and then opens the window.
## [br][br]
## [b]Providers[/b]: the owner of a service (the vendor with PRG-23, the bank with PRG-25, the repair with PRG-24, the
## specialization with PRG-49, travel with MUN-33) registers a callable with [method set_provider] and opens its real window.
## Until it does, the NPC shows a provisional dialogue of that service ("the stock has not arrived yet"), so every role has a
## window from day one and nothing is lost on the wire when the real one arrives.
## [br][br]
## It is a plain [RefCounted] owned by the [ZoneServer], which builds it in [code]_init[/code] and passes itself in.

## The provisional dialogue of each service ([enum DialogueAction.Kind]).
const PROVISIONAL: Dictionary = {
	DialogueAction.Kind.OPEN_VENDOR: &"service_provisional_vendor",
	DialogueAction.Kind.OPEN_REPAIR: &"service_provisional_repair",
	DialogueAction.Kind.OPEN_BANK: &"service_provisional_bank",
	DialogueAction.Kind.OPEN_SPECIALIZATION: &"service_provisional_specialization",
	DialogueAction.Kind.OPEN_TRAVEL: &"service_provisional_travel",
}

## [param net_id] opened the service [param kind] ([enum DialogueAction.Kind]) of the NPC [param npc_tag]. Tests and metrics.
signal opened(net_id: int, kind: int, npc_tag: StringName)

## Services opened and refused since the start (the report).
var opened_count: int = 0
var refused_count: int = 0

var _z: ZoneServer
# DialogueAction.Kind -> Callable(net_id: int, npc: Interactable, ref: StringName) -> bool, the real window.
var _providers: Dictionary[int, Callable] = {}


func _init(zone: ZoneServer) -> void:
	_z = zone
	_z._zone_dialogues.service_opener = open_service


## Registers the real window of the service [param kind]; it returns false to refuse. [param provider] is
## [code]call(net_id, npc: Interactable, ref: StringName) -> bool[/code].
func set_provider(kind: int, provider: Callable) -> void:
	if provider.is_valid():
		_providers[kind] = provider
	else:
		_providers.erase(kind)


## The role of the NPC [param npc] (a [enum NpcRole.Role]); CIVILIAN if its marker has none.
static func role_of(npc: Interactable) -> int:
	if npc == null or npc.source == null:
		return NpcRole.Role.CIVILIAN
	var role: Variant = npc.source.get(&"role")
	return int(role) if role != null else NpcRole.Role.CIVILIAN


## The tag of the NPC [param npc] ([code]npc_tag[/code], or its object id).
static func tag_of(npc: Interactable) -> StringName:
	return npc.id if npc != null else &""


## Opens the service [param kind] for [param net_id] through the NPC it talks to. false if it is refused: the player talks to
## nobody, the role does not provide the service, it is farther than 5 m, it is in combat or the provider says no.
func open_service(net_id: int, kind: int, ref: StringName) -> bool:
	var entity: NetEntity = _z._registry.get_entity(net_id)
	var npc: Interactable = _z._zone_dialogues.npc_of(net_id)
	if entity == null or npc == null or not _may_open(entity, npc, kind):
		refused_count += 1
		return false
	var provider: Callable = _providers.get(kind, Callable())
	if provider.is_valid():
		if not bool(provider.call(net_id, npc, ref)):
			refused_count += 1
			return false
	elif not _z._zone_dialogues.open_definition(entity, npc, DialogueCatalog.by_id(PROVISIONAL.get(kind, &""))):
		refused_count += 1
		return false
	opened_count += 1
	opened.emit(net_id, kind, tag_of(npc))
	return true


func _may_open(entity: NetEntity, npc: Interactable, kind: int) -> bool:
	if not ServiceNpcRole.allows(role_of(npc), kind):
		return false
	if _z._zone_dialogues.distance_to_npc(entity) > ZoneDialogues.CHOOSE_DISTANCE_M:
		return false
	var combatant: Combatant = _z._combat.get_combatant(entity.net_id)
	return combatant == null or not combatant.is_in_combat(_z._tick)
