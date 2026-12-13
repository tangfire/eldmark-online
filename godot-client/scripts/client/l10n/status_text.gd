class_name StatusText
extends RefCounted
## Titles and tooltips of the CMB-46 status effects (docs/localization.md section 6), translated. The older
## effects (bleed, slow, root, regeneration) keep their Spanish text in [CombatText] until the combat interface
## is migrated; [CombatText] asks here first. Keys are the effect ids of [StatusEffectDefinition.id].

## English title of each effect, a [code]msgid[/code] with the context [constant TITLE_CONTEXT].
const TITLES: Dictionary = {  # l10n ctx=status_title
	&"fortified": "Fortified", &"vulnerable": "Vulnerable", &"weakened": "Weakened",
	&"wounded": "Grievous wounds", &"lifesteal": "Lifesteal", &"unstoppable": "Unstoppable",
}
## English tooltip of each effect, with the context [constant DESCRIPTION_CONTEXT].
const DESCRIPTIONS: Dictionary = {  # l10n ctx=status_description
	&"fortified": "You take less damage.",
	&"vulnerable": "You take more damage. Each stack adds to it.",
	&"weakened": "You deal less damage. Each stack adds to it.",
	&"wounded": "You receive less healing.",
	&"lifesteal": "Your hits heal you for part of the damage they deal.",
	&"unstoppable": "Staggers and knockbacks do not move you.",
}
const TITLE_CONTEXT: StringName = &"status_title"
const DESCRIPTION_CONTEXT: StringName = &"status_description"


## true if [param status_name] has its text here.
static func has(status_name: StringName) -> bool:
	return TITLES.has(status_name)


## Translated title of [param status_name] (empty if it is not one of these).
static func title(status_name: StringName) -> String:
	if not TITLES.has(status_name):
		return ""
	return L10n.t(String(TITLES[status_name]), TITLE_CONTEXT)


## Translated tooltip of [param status_name] (empty if it is not one of these).
static func description(status_name: StringName) -> String:
	if not DESCRIPTIONS.has(status_name):
		return ""
	return L10n.t(String(DESCRIPTIONS[status_name]), DESCRIPTION_CONTEXT)
