class_name DialogueNode
extends Resource
## One line of an NPC and the options that answer it (docs/npcs.md section 6.1, MUN-18).
## [br][br]
## Data only: nothing from [code]scripts/client/[/code] or [code]scripts/server/[/code].

## At most this many options per node (the wire mask is 16 bits; the window shows six).
const MAX_OPTIONS: int = 6
## At most this many characters of text.
const MAX_TEXT_CHARS: int = 600

@export var node_id: StringName = &""
## Who speaks; empty is the dialogue's speaker.
@export var speaker_tag: StringName = &""
## What the NPC says: an English msgid in the context [code]dialogue[/code]. Placeholders: {player}, {npc}, {realm}.
@export_multiline var text: String = ""
## A note for the translator; it ends up as a comment in the translation template.
@export var translator_note: String = ""
## The conditions of an entry node: the first entry whose conditions pass opens the dialogue.
@export var conditions: Array[DialogueCondition] = []
@export var options: Array[DialogueOption] = []
