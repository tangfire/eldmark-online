class_name ServiceNpcRole
extends RefCounted
## The services each role of a service NPC may open (docs/npcs.md section 7.1, MUN-55). The role is a fixed
## property of the NPC's marker in the zone scene: the server refuses to open a service the role does not provide, whatever a
## dialogue file says, so a typo in content cannot turn a mentor into a merchant.
## [br][br]
## The numbering is [enum NpcRole.Role]'s, the one the NPC SPAWN tail carries (MUN-50): nothing here is a number of its own.
## [br][br]
## Shared; data only, no clock, no randomness.

const _IDS: Dictionary = {
	NpcRole.Role.CIVILIAN: &"civilian",
	NpcRole.Role.QUARTERMASTER: &"quartermaster",
	NpcRole.Role.PROVISIONS_MERCHANT: &"provisions_merchant",
	NpcRole.Role.ARMORER: &"armorer",
	NpcRole.Role.ARTISAN: &"artisan",
	NpcRole.Role.BANKER: &"banker",
	NpcRole.Role.MASTER_OF_ORDERS: &"master_of_orders",
	NpcRole.Role.MENTOR: &"mentor",
	NpcRole.Role.CARAVAN_MASTER: &"caravan_master",
	NpcRole.Role.QUEST_GIVER: &"quest_giver",
	NpcRole.Role.INNKEEPER: &"innkeeper",
	NpcRole.Role.TOWN_GUARD: &"town_guard",
}

# The services of each role (the [enum DialogueAction.Kind] of the window it opens). Roles that are absent open none: the
# quest giver goes through the quest actions, the mentor and the innkeeper only talk.
const _SERVICES: Dictionary = {
	NpcRole.Role.QUARTERMASTER: [DialogueAction.Kind.OPEN_VENDOR],
	NpcRole.Role.PROVISIONS_MERCHANT: [DialogueAction.Kind.OPEN_VENDOR],
	NpcRole.Role.ARMORER: [DialogueAction.Kind.OPEN_VENDOR, DialogueAction.Kind.OPEN_REPAIR],
	NpcRole.Role.ARTISAN: [DialogueAction.Kind.OPEN_VENDOR],
	NpcRole.Role.BANKER: [DialogueAction.Kind.OPEN_BANK],
	NpcRole.Role.MASTER_OF_ORDERS: [DialogueAction.Kind.OPEN_SPECIALIZATION],
	NpcRole.Role.CARAVAN_MASTER: [DialogueAction.Kind.OPEN_TRAVEL],
}


## The text id of [param role] ("master_of_orders").
static func id_of(role: int) -> StringName:
	return _IDS.get(role, &"civilian")


## The role with text id [param role_id], or -1.
static func from_id(role_id: StringName) -> int:
	for role: int in _IDS:
		if _IDS[role] == role_id:
			return role
	return -1


## Every role, in number order.
static func all() -> Array[int]:
	var roles: Array[int] = []
	for role: int in _IDS:
		roles.append(role)
	roles.sort()
	return roles


## The services (a [enum DialogueAction.Kind] each) the role opens.
static func services_of(role: int) -> Array:
	return _SERVICES.get(role, [])


## true if [param role] may open the service [param kind].
static func allows(role: int, kind: int) -> bool:
	return kind in services_of(role)


## How many NPCs of [param role] each capital must have (one Master of the Orders, one mentor per specialization of the slice).
static func required_in_capital(role: int, mentors: int = 4) -> int:
	match role:
		NpcRole.Role.MASTER_OF_ORDERS:
			return 1
		NpcRole.Role.MENTOR:
			return mentors
	return 0
