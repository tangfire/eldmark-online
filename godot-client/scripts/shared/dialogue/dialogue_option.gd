class_name DialogueOption
extends Resource
## One choice the player can make in a dialogue node (docs/npcs.md section 6.1, MUN-18).
## [br][br]
## Data only: nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

## What the player says: an English msgid in the context [code]dialogue_option[/code] (L10n translates it on the client).
@export var text: String = ""
## The node that follows; empty closes the dialogue.
@export var next_node: StringName = &""
@export var conditions: Array[DialogueCondition] = []
@export var actions: Array[DialogueAction] = []
