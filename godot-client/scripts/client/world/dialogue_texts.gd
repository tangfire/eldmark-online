class_name DialogueTexts
extends RefCounted
## What the dialogue window says besides the lines of the dialogues themselves (docs/npcs.md section 6, MUN-18): the names
## of the speakers and the hints of the window. The lines and the options live in [code]data/dialogues/[/code] as English
## msgids; the window translates them here when it draws them, so the language follows the player.
## [br][br]
## Client only.


## The display name and title of the NPC whose dialogue speaker tag is [param tag]; the tag itself if it has none.
static func speaker(tag: StringName) -> String:
	match tag:
		&"vado_gris_vardheim_quartermaster":
			return L10n.t("Quartermaster Eira", &"npc")
		&"vado_gris_vardheim_merchant":
			return L10n.t("Merchant Torvald", &"npc")
		&"vado_gris_vardheim_armorer":
			return L10n.t("Armorer Sigrun", &"npc")
		&"test_sergeant":
			return L10n.t("Sergeant", &"npc")
	return String(tag)


## The line of [param node] as the player reads it: translated, with {player}, {npc} and {realm} filled in.
static func line(node: DialogueNode, player_name: String, npc_name: String, realm_name: String) -> String:
	return L10n.tf(node.text, {"player": player_name, "npc": npc_name, "realm": realm_name}, &"dialogue")


## The text of [param option], translated.
static func option(option_data: DialogueOption) -> String:
	return L10n.t(option_data.text, &"dialogue_option")


## The hint under the options.
static func hint() -> String:
	return L10n.t("Press 1-6 or click to answer. Esc to leave.", &"dialogue_hint")
