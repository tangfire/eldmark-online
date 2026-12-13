class_name DialogueRules
extends RefCounted
## The rules of a dialogue that the server enforces and the client reads to draw the same options (docs/npcs.md section 6,
## MUN-18): which conditions hold, which entry opens, which options are visible.
## [br][br]
## Shared; no clock, no randomness.


## true if [param condition] holds for [param context] (after its [member DialogueCondition.negate]).
static func check(condition: DialogueCondition, context: DialogueContext) -> bool:
	var result: bool = false
	match condition.kind:
		DialogueCondition.Kind.QUEST_STATE:
			result = context.state_of(condition.ref) == condition.amount
		DialogueCondition.Kind.LEVEL_AT_LEAST:
			result = context.level >= condition.amount
		DialogueCondition.Kind.SPECIALIZATION:
			result = context.specialization == condition.ref
		DialogueCondition.Kind.HAS_ITEM:
			result = context.items_of(condition.ref) >= maxi(condition.amount, 1)
		DialogueCondition.Kind.HAS_CURRENCY:
			result = context.currency_of(condition.ref) >= condition.amount
		DialogueCondition.Kind.FLAG:
			result = context.flags.has(condition.ref) == (condition.amount != 0)
		DialogueCondition.Kind.REALM:
			result = context.realm == condition.ref
	return result != condition.negate


## true if every condition of [param conditions] holds (an empty list holds).
static func all_pass(conditions: Array[DialogueCondition], context: DialogueContext) -> bool:
	for condition: DialogueCondition in conditions:
		if not check(condition, context):
			return false
	return true


## Index in [member DialogueDefinition.nodes] of the first entry whose conditions pass, or -1 if none does.
static func entry_index(definition: DialogueDefinition, context: DialogueContext) -> int:
	for entry: StringName in definition.entries:
		var index: int = definition.index_of(entry)
		if index >= 0 and all_pass(definition.nodes[index].conditions, context):
			return index
	return -1


## Bit i set if option i of [param node] is offered to [param context].
static func visible_mask(node: DialogueNode, context: DialogueContext) -> int:
	var mask: int = 0
	for i: int in mini(node.options.size(), DialogueNode.MAX_OPTIONS):
		if all_pass(node.options[i].conditions, context):
			mask |= 1 << i
	return mask
