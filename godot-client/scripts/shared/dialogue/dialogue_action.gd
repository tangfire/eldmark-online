class_name DialogueAction
extends Resource
## One thing a dialogue option does when it is chosen (docs/npcs.md section 6.1, MUN-18). The dialogue only checks and calls:
## the owner of each service (quests, vendor, bank, specialization, travel) executes it.
## [br][br]
## Data only: nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

enum Kind { ACCEPT_QUEST, TURN_IN_QUEST, OPEN_VENDOR, OPEN_BANK, OPEN_REPAIR, OPEN_SPECIALIZATION, OPEN_TRAVEL,
		SET_FLAG, MARK_MAP, END }

@export var kind: Kind = Kind.END
## What it names: a quest id, a vendor id, a travel network, a flag key or a place id.
@export var ref: StringName = &""
## The reward choice of a quest turn-in (an index), 0 otherwise.
@export var amount: int = 0


## true for the actions that open a window of a service (they are refused in combat).
func is_service() -> bool:
	return kind in [Kind.OPEN_VENDOR, Kind.OPEN_BANK, Kind.OPEN_REPAIR, Kind.OPEN_SPECIALIZATION, Kind.OPEN_TRAVEL]
