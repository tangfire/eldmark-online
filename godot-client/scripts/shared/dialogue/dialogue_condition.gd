class_name DialogueCondition
extends Resource
## One condition of a dialogue node or option (docs/npcs.md section 6.1, MUN-18). The server evaluates it with a
## [DialogueContext] ([method DialogueRules.check]); an option whose conditions fail is not offered and cannot be chosen.
## [br][br]
## Data only: no clock, no randomness, nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

enum Kind { QUEST_STATE, LEVEL_AT_LEAST, SPECIALIZATION, HAS_ITEM, HAS_CURRENCY, FLAG, REALM }

## The state of a quest for [constant Kind.QUEST_STATE] (the quest service, MUN-17, answers with these).
enum QuestState { NOT_STARTED, ACTIVE, READY_TO_TURN_IN, COMPLETED }

@export var kind: Kind = Kind.LEVEL_AT_LEAST
## What it names: a quest id, a specialization id, an item definition id, a currency id, a flag key or a realm id.
@export var ref: StringName = &""
## The number it compares: the quest state, the minimum level, the item or currency count, 1 (flag set) or 0 (flag clear).
@export var amount: int = 0
## true to invert the result.
@export var negate: bool = false
