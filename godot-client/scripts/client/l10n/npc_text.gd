class_name NpcText
extends RefCounted
## Names, titles and rank labels of NPCs for the player, translated (docs/localization.md section 6, UI-73). The server
## sends the display name in the SPAWN; for a definition that scales with level that name is the English
## [code]msgid[/code] of the definition ([code]display_name[/code], context [code]npc[/code]; [code]title[/code], context
## [code]npc_title[/code]) and the client translates it. The five NPCs of Vado Gris keep the literal name the server sends.

const CONTEXT_NAME: StringName = &"npc"
const CONTEXT_TITLE: StringName = &"npc_title"
const CONTEXT_RANK: StringName = &"npc_rank"

## English label of the ranks that show one as a subtitle (elite and above), by [enum NpcDefinition.Rank].
const RANK_LABELS: Dictionary = {  # l10n ctx=npc_rank
	NpcDefinition.Rank.ELITE: "Elite", NpcDefinition.Rank.BOSS: "Boss",
	NpcDefinition.Rank.DUNGEON_BOSS: "Dungeon Boss", NpcDefinition.Rank.WORLD_BOSS: "World Boss",
}


## Name to show for an NPC: the translated name of its definition when it scales, else [param sent_name].
static func name_of(npc_def_id: int, sent_name: String) -> String:
	var definition: NpcDefinition = NpcCatalog.get_by_number(npc_def_id) if npc_def_id > 0 else null
	if definition == null or not definition.scales_with_level or definition.display_name.is_empty():
		return sent_name
	return L10n.t(definition.display_name, CONTEXT_NAME)


## Translated title under the name ("" if the definition has none).
static func title_of(npc_def_id: int) -> String:
	var definition: NpcDefinition = NpcCatalog.get_by_number(npc_def_id) if npc_def_id > 0 else null
	if definition == null or definition.title.is_empty():
		return ""
	return L10n.t(definition.title, CONTEXT_TITLE)


## Translated label of [param rank] ([enum NpcDefinition.Rank]); "" for the ranks that carry none.
static func rank_label(rank: int) -> String:
	if not RANK_LABELS.has(rank):
		return ""
	return L10n.t(String(RANK_LABELS[rank]), CONTEXT_RANK)
