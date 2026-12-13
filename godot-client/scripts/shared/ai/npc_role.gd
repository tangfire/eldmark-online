class_name NpcRole
extends RefCounted
## What an NPC is for, as the client sees it (docs/npcs.md section 7.1). It travels as the [code]u8 role[/code] of the
## NPC ENTITY_SPAWN tail (MUN-50): 0 is a hostile creature or fighter; the others are the service roles. The markers of
## the service NPCs of a zone scene ([ServiceNpcMarker], MUN-55) use the same numbering.

enum Role {
	HOSTILE, MERCHANT, ARMORER, ARTISAN, BANKER, MASTER_OF_ORDERS, MENTOR, CARAVAN_MASTER, QUARTERMASTER,
	QUEST_GIVER, INNKEEPER, TOWN_GUARD, CIVILIAN, PROVISIONS_MERCHANT,
}

## Highest valid value of the wire byte.
const MAX_ROLE: int = Role.PROVISIONS_MERCHANT


## true if [param role] is a value the wire may carry.
static func is_valid(role: int) -> bool:
	return role >= 0 and role <= MAX_ROLE


## true if the NPC can be fought (nameplate with level color and health bar); the service roles are shown calmly.
static func is_combatant(role: int) -> bool:
	return role == Role.HOSTILE
