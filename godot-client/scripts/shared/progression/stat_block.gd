class_name StatBlock
extends RefCounted
## The character's stat sheet: base and derived stats, every factor relative to the reference
## character (docs/advancement.md §4, PRG-01).
## [br][br]
## The reference character is level 60, main attribute 75, secondary 25, CON 33 and the other two
## attributes at 5 (143 in total), medium armor of item level 52 in every slot, no talents and no
## specialization. It has health 1000, damage factor 1.0 and stamina 1000, which is what today's
## weapon [code].tres[/code] and the combat balance tests describe, so a character at the reference
## plays today's numbers byte for byte.
## [br][br]
## Shared and pure: no clock, no randomness, integer arithmetic (factors are thousandths) and no
## dependency on the client or the server. It only derives stats; the damage and mitigation
## functions belong to [DamageFormula] (CMB-07).

## Attributes, in the order of the arrays of this class.
const STR: int = 0
const DEX: int = 1
const INT: int = 2
const FOC: int = 3
const CON: int = 4
const ATTRIBUTE_COUNT: int = 5
## Value of every attribute at level 1, before spending points.
const BASE_ATTRIBUTE: int = 5
## Level of the reference character and of every normalized zone.
const REFERENCE_LEVEL: int = 60
## Sum of the attributes of the reference character; normalized zones rescale to it.
const REFERENCE_ATTRIBUTE_TOTAL: int = 143
## Main and secondary attribute of the reference character.
const REFERENCE_PRIMARY: int = 75
const REFERENCE_SECONDARY: int = 25
const REFERENCE_CON: int = 33
## Health at level 1 and the extra health gained by level 60.
const HEALTH_BASE: int = 600
const HEALTH_PER_LEVEL_SPAN: int = 301
## Health per point of CON.
const HEALTH_PER_CON: int = 3
## Stamina is the same at every level and for everyone (docs/advancement.md §4).
const STAMINA: int = 1000
## The weapon factor is [code](1000 + 4·P + 2·S) / 1350[/code]: 1350 is the reference's numerator.
const FACTOR_REFERENCE_MILLI: int = 1350

## Primary and secondary attribute of each weapon family (docs/advancement.md §5), by weapon id.
## The weapons that exist today; [method weapon_attributes] reads the [WeaponDefinition] first and falls back to this.
const WEAPON_ATTRIBUTES: Dictionary[StringName, Vector2i] = {
	&"squire": Vector2i(STR, DEX),
	&"marksman": Vector2i(DEX, STR),
}

## Level used by the formulas (60 in a normalized zone, the real one elsewhere).
var level: int = 1
## Total of each attribute (base + spent), in the order STR, DEX, INT, FOC, CON. The affixes that add points to
## the sheet (PRG-20) will need their own field so that [method spent] does not count them.
var attributes: PackedInt32Array = PackedInt32Array([5, 5, 5, 5, 5])
## Primary and secondary attribute index of the active weapon.
var primary: int = STR
var secondary: int = DEX
## Weight of the secondary attribute in the damage factor (0.002 against the 0.004 of the primary).
var secondary_weight: float = 0.5
## Physical and elemental armor of the equipment.
var armor: int = 0
var armor_elemental: int = 0
## Health added by the equipment.
var equipment_health: int = 0
## True in a normalized zone: effective level 60 and attributes rescaled to 143.
var normalized: bool = false


## The reference character for [param weapon_id] ([code]&"squire"[/code] or [code]&"marksman"[/code]):
## health 1000, damage factor 1.0 and the reference armor of the [CombatRules] (the medium set of item level 52,
## which is also the one the damage formula takes as reference, so the sheet cannot disagree with it).
static func reference_for(weapon_id: StringName) -> StatBlock:
	var pair: Vector2i = weapon_attributes(weapon_id)
	var block := StatBlock.new()
	block.level = REFERENCE_LEVEL
	block.attributes = PackedInt32Array([BASE_ATTRIBUTE, BASE_ATTRIBUTE, BASE_ATTRIBUTE, BASE_ATTRIBUTE,
			REFERENCE_CON])
	block.attributes[pair.x] = REFERENCE_PRIMARY
	block.attributes[pair.y] = REFERENCE_SECONDARY
	block.primary = pair.x
	block.secondary = pair.y
	block.secondary_weight = weapon_secondary_weight(weapon_id)
	var rules: CombatRules = CombatCatalog.rules()
	block.armor = rules.armor_reference
	block.armor_elemental = rules.armor_reference_elemental
	return block


## Primary and secondary attribute of [param weapon]: those of its [WeaponDefinition] (a weapon id) or, for the
## templates that predate them ([code]&"squire"[/code], [code]&"marksman"[/code]), [constant WEAPON_ATTRIBUTES].
static func weapon_attributes(weapon: StringName) -> Vector2i:
	var ticks: WeaponTicks = CombatCatalog.weapon(CombatCatalog.weapon_id(weapon))
	if ticks != null and ticks.primary_attribute >= 0 and ticks.secondary_attribute >= 0:
		return Vector2i(ticks.primary_attribute, ticks.secondary_attribute)
	return WEAPON_ATTRIBUTES.get(weapon, Vector2i(STR, DEX))


## Weight of the secondary attribute of [param weapon] in the damage factor (0.5 when it is not in the catalog).
static func weapon_secondary_weight(weapon: StringName) -> float:
	var ticks: WeaponTicks = CombatCatalog.weapon(CombatCatalog.weapon_id(weapon))
	return ticks.secondary_weight if ticks != null else 0.5


## Sets the totals from the points spent (PRG-17): [constant BASE_ATTRIBUTE] plus each value of [param spent].
func set_spent(spent: PackedInt32Array) -> void:
	attributes = AttributeRules.totals_of(spent)


## The points spent in each attribute (the totals minus the base).
func spent() -> PackedInt32Array:
	return AttributeRules.spent_of(attributes)


## The stat sheet of a player of level [param lvl] in a zone that is or is not normalized. Attributes are
## not spent yet (PRG-17): in a normalized zone the character plays the reference build (CON 33, health
## 1000, the number the combat balance was measured with); elsewhere it has the base attributes at its
## own level (health 615 at level 1).
static func for_player(lvl: int, in_normalized_zone: bool) -> StatBlock:
	if in_normalized_zone:
		return reference_for(&"squire")
	var block := StatBlock.new()
	block.level = lvl
	return block


## [code]600 + round(301·(L − 1)/59)[/code], ties up, with [param lvl] clamped to 1-60.
static func base_health(lvl: int) -> int:
	var steps: int = clampi(lvl, 1, REFERENCE_LEVEL) - 1
	return HEALTH_BASE + (2 * HEALTH_PER_LEVEL_SPAN * steps + (REFERENCE_LEVEL - 1)) / (2 * (REFERENCE_LEVEL - 1))


## Largest-remainder rescale of [param values] so they add up to [param target], keeping
## proportions. Ties go to the lowest index; deterministic. If they add up to 0, the input is returned.
static func rescale(values: PackedInt32Array, target: int) -> PackedInt32Array:
	var total: int = 0
	for v: int in values:
		total += v
	if total <= 0:
		return values.duplicate()
	var out := PackedInt32Array()
	var rems: Array[int] = []
	var assigned: int = 0
	for v: int in values:
		var scaled: int = v * target
		out.append(scaled / total)
		rems.append(scaled % total)
		assigned += scaled / total
	while assigned < target:
		var best: int = 0
		for i: int in range(1, rems.size()):
			if rems[i] > rems[best]:
				best = i
		out[best] += 1
		rems[best] = -1
		assigned += 1
	return out


## Level the formulas use.
func effective_level() -> int:
	return REFERENCE_LEVEL if normalized else clampi(level, 1, REFERENCE_LEVEL)


## Attributes the formulas use: rescaled to 143 in a normalized zone.
func effective_attributes() -> PackedInt32Array:
	return rescale(attributes, REFERENCE_ATTRIBUTE_TOTAL) if normalized else attributes


## [code]base_health(L) + 3·CON + equipment health[/code].
func max_health() -> int:
	return base_health(effective_level()) + HEALTH_PER_CON * effective_attributes()[CON] + equipment_health


## Maximum stamina: the same for everyone.
func max_stamina() -> int:
	return STAMINA


## Weapon damage (or healing) factor in thousandths: 1000 is the reference (1.0). The primary attribute weighs 0.004
## and the secondary 0.004 · [member secondary_weight] (0.002 with the 0.5 of the weapons of today).
func damage_factor_milli() -> int:
	var attrs: PackedInt32Array = effective_attributes()
	var secondary_part: int = roundi(4.0 * secondary_weight * float(attrs[secondary]))
	var numerator: int = (1000 + 4 * attrs[primary] + secondary_part) * 1000
	return (2 * numerator + FACTOR_REFERENCE_MILLI) / (2 * FACTOR_REFERENCE_MILLI)


## [method damage_factor_milli] as a float: 1.0 at the reference.
func damage_factor() -> float:
	return damage_factor_milli() / 1000.0


## Multiplier on incoming physical damage relative to the reference, in thousandths:
## [code](1000 + armor_ref) / (1000 + armor)[/code], with the reference armor of the [CombatRules]. 1000 at the
## reference.
func physical_taken_milli() -> int:
	return _taken_milli(CombatCatalog.rules().armor_reference, armor)


## Same for elemental damage.
func elemental_taken_milli() -> int:
	return _taken_milli(CombatCatalog.rules().armor_reference_elemental, armor_elemental)


static func _taken_milli(armor_ref: int, value: int) -> int:
	var den: int = 1000 + maxi(value, 0)
	return (2 * (1000 + armor_ref) * 1000 + den) / (2 * den)
