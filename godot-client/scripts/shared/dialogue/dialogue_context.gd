class_name DialogueContext
extends RefCounted
## What a dialogue condition is evaluated against: the facts about one player (docs/npcs.md section 6.1, MUN-18). The server
## builds it from the quest service, the inventory and the progress of the player who talks; a test builds it by hand.
## [br][br]
## Shared; no clock, no randomness.

var level: int = 1
## Realm id ([code]&"vardheim"[/code]).
var realm: StringName = &""
var specialization: StringName = &""
## Flags the player has set (key -> true).
var flags: Dictionary = {}
## [code]call(quest_id: StringName) -> int[/code], a [enum DialogueCondition.QuestState]. Without it every quest is not started.
var quest_state: Callable = Callable()
## [code]call(item_id: StringName) -> int[/code]: how many the player holds.
var item_count: Callable = Callable()
## [code]call(currency: StringName) -> int[/code]: how much the player holds.
var currency: Callable = Callable()


func state_of(quest: StringName) -> int:
	return int(quest_state.call(quest)) if quest_state.is_valid() else DialogueCondition.QuestState.NOT_STARTED


func items_of(item: StringName) -> int:
	return int(item_count.call(item)) if item_count.is_valid() else 0


func currency_of(kind: StringName) -> int:
	return int(currency.call(kind)) if currency.is_valid() else 0
