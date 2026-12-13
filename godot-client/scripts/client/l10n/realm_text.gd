class_name RealmText
extends RefCounted
## Names of the realms for the player, translated (docs/localization.md section 6). The shared code only knows
## ids and codes ([RealmCatalog], [enum NetProtocol.Realm]); the client turns them into text here, with the
## context [code]realm[/code]. The names are invented, so they read the same in English and Spanish, but they
## still go through the catalog: a future language can adapt any of them without touching code.
## [br][br]
## The Hollow (a faction, not a realm) arrives with the war texts (L5b).

## English name of each realm id, a [code]msgid[/code] with the context [constant CONTEXT].
const NAMES: Dictionary = {  # l10n ctx=realm
	RealmCatalog.VARDHEIM: "Vardheim", RealmCatalog.SOLMARCH: "Solmarch", RealmCatalog.ASKARRA: "Askarra",
}
const CONTEXT: StringName = &"realm"


## Translated name of realm [param id] ([constant RealmCatalog.VARDHEIM]...). An id that is not a realm keeps
## the name [RealmCatalog] gives it.
static func name_of(id: StringName) -> String:
	if NAMES.has(id):
		return L10n.t(String(NAMES[id]), CONTEXT)
	return RealmCatalog.display_name(id)


## Translated name of the realm with code [param realm] ([enum NetProtocol.Realm]); "None" if it is not a
## playable realm.
static func name_of_code(realm: int) -> String:
	var id: StringName = RealmCatalog.id_of_code(realm)
	if NAMES.has(id):
		return name_of(id)
	return L10n.t("None", CONTEXT)
