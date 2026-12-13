class_name UnlockText
extends RefCounted
## The sentences of the level-up notice (PRG-47): turns the entries of [LevelRewards] that a level opens into lines in the
## player's language. All the text goes through [L10n]; the places are merged into one line ("New places: A, B").
## Client only.

const ROMAN: PackedStringArray = ["", "I", "II", "III", "IV", "V"]  # l10n-ignore: Roman numerals are the same in every language


## The lines for [param entries] (as [method LevelRewards.unlocks_at] returns them), at most [param max_lines]. With a
## [param realm] ([enum NetProtocol.Realm]) the zones of the calendar carry the name they have in that realm.
static func lines_for(entries: Array[Dictionary], max_lines: int = 4, realm: int = 0) -> PackedStringArray:
	var lines: PackedStringArray = PackedStringArray()
	var places: PackedStringArray = PackedStringArray()
	for entry: Dictionary in entries:
		var kind: StringName = entry["kind"]
		if kind == LevelRewards.PLACE:
			places.append(place_name(String(entry["arg"]), realm))
		else:
			lines.append(line_for(kind, String(entry["arg"])))
	if not places.is_empty():
		lines.append(L10n.tfn("New place: {places}", "New places: {places}", places.size(),
				{"places": ", ".join(places)}))
	if lines.size() > max_lines:
		lines.resize(max_lines)
	return lines


## One sentence for an unlock that is not a place.
static func line_for(kind: StringName, arg: String) -> String:
	var n: int = int(arg) if arg.is_valid_int() else 0
	match kind:
		LevelRewards.WEAPON_SLOTS:
			return L10n.t("Both weapon slots")
		LevelRewards.ABILITY_SLOT:
			return L10n.tf("Ability slot {slot}", {"slot": n})
		LevelRewards.POTIONS:
			return L10n.t("Potions")
		LevelRewards.MASTERY:
			return L10n.t("Weapon mastery")
		LevelRewards.TREE_ROW:
			match n:
				2:
					return L10n.t("Talent row 2: 4th and 5th ability of each weapon")
				4:
					return L10n.t("Talent row 4: variants")
				5:
					return L10n.t("Talent row 5: capstones")
			return L10n.tf("Talent row {row}", {"row": n})
		LevelRewards.SPECIALIZATION:
			return L10n.t("Specialization: choose yours (rank I)")
		LevelRewards.ULTIMATE:
			return L10n.t("Ultimate ability (F)")
		LevelRewards.SPEC_RANK:
			if n == 4:
				return L10n.t("Specialization rank IV: improved ultimate")
			return L10n.tf("Specialization rank {rank}", {"rank": ROMAN[clampi(n, 0, ROMAN.size() - 1)]})
		LevelRewards.FREE_RESPEC_END:
			return L10n.t("Reassigning attributes is no longer free")
		LevelRewards.ITEM_UPGRADES:
			return L10n.t("Item upgrades +6 to +10")
		LevelRewards.LEVEL_CAP:
			return L10n.t("Level cap reached: veteranship")
	return ""


## Name of a place of the calendar. The zone slots (zone_2, zone_3, zone_4 and the frontier) are named per realm
## (docs/world.md); with no realm they keep their generic name.
static func place_name(place: String, realm: int = 0) -> String:
	var own: String = _realm_zone_name(place, realm)
	if not own.is_empty():
		return own
	match place:
		"zone_2":
			return L10n.t("Zone 2")
		"zone_3":
			return L10n.t("Zone 3")
		"zone_4":
			return L10n.t("Zone 4")
		"vado_gris":
			return L10n.t("Vado Gris")
		"ossuaries":
			return L10n.t("Ossuaries of Eld")
		"eldrun":
			return L10n.t("Eldrun")
		"frontier":
			return L10n.t("The Frontier")
	return place


static func _realm_zone_name(place: String, realm: int) -> String:
	match [place, realm]:
		["zone_2", NetProtocol.Realm.VARDHEIM]:
			return L10n.t("Skarven")
		["zone_2", NetProtocol.Realm.SOLMARCH]:
			return L10n.t("Lirien Forest")
		["zone_2", NetProtocol.Realm.ASKARRA]:
			return L10n.t("Ruhn Canyons")
		["zone_3", NetProtocol.Realm.VARDHEIM]:
			return L10n.t("Grimfell")
		["zone_3", NetProtocol.Realm.SOLMARCH]:
			return L10n.t("Morvel Marsh")
		["zone_3", NetProtocol.Realm.ASKARRA]:
			return L10n.t("Ash Waste")
		["zone_4", NetProtocol.Realm.VARDHEIM]:
			return L10n.t("Hrimvald Glacier")
		["zone_4", NetProtocol.Realm.SOLMARCH]:
			return L10n.t("Vaucelle Heights")
		["zone_4", NetProtocol.Realm.ASKARRA]:
			return L10n.t("Qesh Salt Flats")
		["frontier", NetProtocol.Realm.VARDHEIM]:
			return L10n.t("Wolf March")
		["frontier", NetProtocol.Realm.SOLMARCH]:
			return L10n.t("Penitent Plains")
		["frontier", NetProtocol.Realm.ASKARRA]:
			return L10n.t("Ossar Forges")
	return ""
