class_name WeaponValidator
extends RefCounted
## Validator of the player weapons (CMB-44, docs/weapons.md sections 3.1 and 5.7), V1 to V12 as far as the data
## exists today. It reads the [CombatCatalog] (or any [CombatTables]) and computes from the ticks, with no server:
## the DPS of the light combo and of the heavy against their band, the abilities used on cooldown, the control, the
## burst in 3 s and the healing. [code]tools/combat_balance.gd --weapons=all[/code] measures the same with the server
## and checks that what is measured is what is computed here.
## [br][br]
## [b]Rules checked today[/b]: V1 (structure: lights, heavy, three slot abilities, the pool when it has entries
## and its default picks), V2 (mana flag against mana costs), V3 (cooldowns), V4 (band), V5 (abilities against the
## light), V6 (control), V7 (burst), V8 (healing) and the shape part of V9 (reach of the hit and warning of a heavy
## hit). Rules that need data that does not exist yet are listed in [constant PENDING] and are checked as the
## data arrives: variants with [code]upgrade_of[/code] (CMB-52), mana costs (CMB-48), ground areas (CMB-49),
## ultimates (CMB-54), display texts (V10), clip sets (V11, client) and passives (V12, CMB-55).

## Rules the data cannot express yet, with the package that brings it.
const PENDING: Dictionary[String, String] = {
	"V1 variants": "upgrade_of and the 2-variant limit wait for CMB-52",
	"V2 costs": "mana_cost and mana_per_s wait for CMB-48",
	"V3 ultimates": "ultimates (>= 120 s) wait for CMB-54",
	"V9 ground areas": "GroundAreaDefinition waits for CMB-49",
	"V10": "display_name and description of weapons and abilities wait for the ability texts (CMB-45)",
	"V11": "client check (CombatClipSet, WeaponVisualDefinition, icons) lives with ART-68",
	"V12": "passives wait for CMB-55 and the specialization validator for PRG-51",
}

## Seconds of the control window (weapons.md, section 3.1).
const CONTROL_WINDOW_S: float = 20.0
## Seconds of the burst window.
const BURST_WINDOW_S: float = 3.0
## Weight of a root in the control budget (a stun counts 1).
const ROOT_WEIGHT: float = 0.5
## Least cooldown of an active (V3).
const MIN_COOLDOWN_S: float = 6.0
## Largest reach (m) of the hit of a weapon ability (V9: areas of 6 m).
const MAX_AREA_RANGE_M: float = 6.0
## Hits from this damage on need a warning (V9).
const WARNED_DAMAGE: int = 150
## Cast (s) that counts as a warning.
const WARNING_CAST_S: float = 0.4
const MAX_LIGHTS: int = 4
const MAX_POOL: int = 15
const MIN_POOL: int = 5
const PICKS: int = 3
## Tolerance of the floating comparisons against a band edge.
const _EPSILON: float = 0.0001


## Errors of every player weapon of [param tables]: weapon name -> PackedStringArray (empty when it passes).
static func validate_all(tables: CombatTables = null) -> Dictionary:
	var tables_used: CombatTables = tables if tables != null else CombatCatalog.tables()
	var result: Dictionary = {}
	var pool_owner: Dictionary = {}
	for weapon: WeaponTicks in player_weapons(tables_used):
		var errors: PackedStringArray = errors_of(weapon, tables_used)
		for ability_id: int in weapon.ability_pool_ids:
			if pool_owner.has(ability_id) and pool_owner[ability_id] != weapon.name:
				errors.append("V1: ability %d is in the pool of %s and of %s" % [
					ability_id, pool_owner[ability_id], weapon.name])
			pool_owner[ability_id] = weapon.name
		result[weapon.name] = errors
	return result


## All the errors of [param tables] as one list ("weapon: rule: text"); empty when every weapon passes.
static func all_errors(tables: CombatTables = null) -> PackedStringArray:
	var flat := PackedStringArray()
	var by_weapon: Dictionary = validate_all(tables)
	for weapon_name: StringName in by_weapon:
		for error: String in by_weapon[weapon_name]:
			flat.append("%s: %s" % [weapon_name, error])
	return flat


## The player weapons of [param tables] (the NPC ones are not balanced by band).
static func player_weapons(tables: CombatTables) -> Array[WeaponTicks]:
	var result: Array[WeaponTicks] = []
	for weapon: WeaponTicks in tables.weapons:
		if not String(weapon.name).begins_with(CombatCatalog.NPC_PREFIX):
			result.append(weapon)
	return result


## Errors of one weapon (rule number first, "V4: ...").
static func errors_of(weapon: WeaponTicks, tables: CombatTables) -> PackedStringArray:
	var errors := PackedStringArray()
	_check_structure(weapon, tables, errors)
	_check_mana(weapon, tables, errors)
	_check_cooldowns(weapon, tables, errors)
	_check_shapes(weapon, tables, errors)
	var band: WeaponBand = tables.bands.band(weapon.balance_band) if tables.bands != null else null
	if band == null:
		errors.append("V4: band '%s' does not exist" % weapon.balance_band)
		return errors
	var figures: Dictionary = metrics(weapon, tables)
	_check_band(weapon, band, figures, errors)
	_check_budgets(weapon, tables, band, figures, errors)
	return errors


## What the data says of [param weapon], in a dictionary: [code]light_dps[/code], [code]heavy_dps[/code],
## [code]abilities_dps[/code] and [code]abilities_share[/code] of the default triple, the same for the
## strongest legal triple ([code]strongest_*[/code]), [code]control_s[/code] (weighted, in 20 s),
## [code]burst_3s[/code], and [code]healing_hps[/code].
static func metrics(weapon: WeaponTicks, tables: CombatTables) -> Dictionary:
	var light: Dictionary = WeaponSheet.combo(weapon, tables)
	var strong: Dictionary = WeaponSheet.heavy(weapon, tables)
	var base: Array[AbilityTicks] = _abilities_of(weapon.ability_ids, tables)
	var strongest: Array[AbilityTicks] = _strongest_triple(weapon, tables)
	var base_dps: float = _abilities_dps(base, tables)
	var strongest_dps: float = _abilities_dps(strongest, tables)
	var light_dps: float = light["dps"]
	return {
		"light_dps": light_dps,
		"heavy_dps": strong["dps"],
		"abilities_dps": base_dps,
		"abilities_share": base_dps / light_dps if light_dps > 0.0 else 0.0,
		"strongest_dps": strongest_dps,
		"strongest_share": strongest_dps / light_dps if light_dps > 0.0 else 0.0,
		"control_s": maxf(control_seconds(base, tables), control_seconds(strongest, tables)),
		"burst_3s": maxf(burst(weapon, base, tables), burst(weapon, strongest, tables)),
		"healing_hps": maxf(healing_hps(base, tables), healing_hps(strongest, tables)),
	}


## Arrows of [param ability] that reach one target at 10 m: a spread volley (angle > 0) fans out wider than a body
## by then, so only the arrow lined up with the crosshair counts (docs/abilities.md, section 2.4: "+25.8 if the
## whole volley hits" is the ceiling, not the budget); without spread every projectile counts.
static func arrows_on_one_target(ability: AbilityTicks) -> int:
	if ability.projectile_id <= 0:
		return 1
	if ability.projectile_spread_deg > 0.0 and ability.projectile_count > 1:
		return 1
	return maxi(ability.projectile_count, 1)


## Damage that [param ability] deals in one use (hit or arrows, plus the damage over time of its status
## inside [param window_s], or all of it if the window is 0).
static func ability_damage(ability: AbilityTicks, tables: CombatTables, window_s: float = 0.0) -> float:
	if ability == null or ability.hit == null:
		return 0.0
	var count: int = arrows_on_one_target(ability)
	var total: float = float(ability.hit.base_damage * count)
	var status: StatusTicks = tables.status(ability.hit.on_hit_status_id)
	if status != null and status.kind == StatusEffectDefinition.Kind.DAMAGE_OVER_TIME and status.pulse_ticks > 0:
		var ticks: int = status.duration_ticks
		if window_s > 0.0:
			ticks = mini(ticks, roundi(window_s * 60.0))
		total += float(_pulses(ticks, status.pulse_ticks) * status.pulse_amount)
	return total


## Weighted seconds of control that [param abilities] give in [constant CONTROL_WINDOW_S] used on cooldown:
## stun counts 1 and root 0.5 (slows do not count).
static func control_seconds(abilities: Array[AbilityTicks], tables: CombatTables) -> float:
	var total: float = 0.0
	for ability: AbilityTicks in abilities:
		if ability == null or ability.hit == null or ability.cooldown_ticks <= 0:
			continue
		var per_use: float = float(ability.hit.stun_ticks) / 60.0
		var status: StatusTicks = tables.status(ability.hit.on_hit_status_id)
		if status != null and status.kind == StatusEffectDefinition.Kind.ROOT:
			per_use += float(status.duration_ticks) / 60.0 * ROOT_WEIGHT
		var cooldown_s: float = float(ability.cooldown_ticks) / 60.0
		total += per_use * ceilf(CONTROL_WINDOW_S / cooldown_s)
	return total


## Most damage in [constant BURST_WINDOW_S] against a still dummy with the lights chained and [param abilities]
## (each at most once: their cooldowns are longer than the window). An ability is used only if it deals more per
## tick than the lights it replaces; the time it takes is taken from the lights.
static func burst(weapon: WeaponTicks, abilities: Array[AbilityTicks], tables: CombatTables) -> float:
	var window: int = roundi(BURST_WINDOW_S * 60.0)
	var light: Dictionary = WeaponSheet.combo(weapon, tables)
	var light_per_tick: float = float(light["damage"]) / float(maxi(light["ticks"], 1))
	var rated: Array[Dictionary] = []
	for ability: AbilityTicks in abilities:
		if ability == null or ability.total_ticks <= 0:
			continue
		var damage: float = ability_damage(ability, tables, BURST_WINDOW_S)
		rated.append({"damage": damage, "ticks": ability.total_ticks,
				"per_tick": damage / float(ability.total_ticks)})
	rated.sort_custom(func(a: Dictionary, b: Dictionary) -> bool: return a["per_tick"] > b["per_tick"])
	var left: int = window
	var total: float = 0.0
	for entry: Dictionary in rated:
		if entry["per_tick"] > light_per_tick and entry["ticks"] <= left:
			total += entry["damage"]
			left -= entry["ticks"]
	return total + light_per_tick * float(left)


## Healing per second that [param abilities] give used on cooldown (self heal and healing over time of their self
## status). Raw: the self-healing factor of the rules only lowers it.
static func healing_hps(abilities: Array[AbilityTicks], tables: CombatTables) -> float:
	var total: float = 0.0
	for ability: AbilityTicks in abilities:
		if ability == null or ability.cooldown_ticks <= 0:
			continue
		var healed: float = float(ability.self_heal)
		var status: StatusTicks = tables.status(ability.self_status_id)
		if status != null and status.kind == StatusEffectDefinition.Kind.HEAL_OVER_TIME \
				and status.pulse_ticks > 0:
			healed += float(_pulses(status.duration_ticks, status.pulse_ticks) * status.pulse_amount)
		total += healed / (float(ability.cooldown_ticks) / 60.0)
	return total


## Text report of every player weapon: figures against their band and the errors.
static func report(tables: CombatTables = null) -> String:
	var tables_used: CombatTables = tables if tables != null else CombatCatalog.tables()
	var by_weapon: Dictionary = validate_all(tables_used)
	var lines := PackedStringArray()
	for weapon: WeaponTicks in player_weapons(tables_used):
		var figures: Dictionary = metrics(weapon, tables_used)
		var band: WeaponBand = tables_used.bands.band(weapon.balance_band) if tables_used.bands != null else null
		lines.append("%s [%s]: light %.1f DPS%s, heavy %.1f DPS, abilities %.1f %% (strongest %.1f %%), control %.2f s/20 s, burst %.0f/3 s, healing %.1f HPS" % [
			weapon.name, weapon.balance_band, figures["light_dps"],
			" (%.0f-%.0f)" % [band.light_dps_min, band.light_dps_max] if band != null else "",
			figures["heavy_dps"], figures["abilities_share"] * 100.0, figures["strongest_share"] * 100.0,
			figures["control_s"], figures["burst_3s"], figures["healing_hps"]])
		var errors: PackedStringArray = by_weapon[weapon.name]
		if errors.is_empty():
			lines.append("  OK")
		for error: String in errors:
			lines.append("  FAIL " + error)
	return "\n".join(lines)


# --- Rules ---------------------------------------------------------------------------------

static func _check_structure(weapon: WeaponTicks, tables: CombatTables, errors: PackedStringArray) -> void:
	if weapon.light_ids.size() < 1 or weapon.light_ids.size() > MAX_LIGHTS:
		errors.append("V1: %d light attacks (1-%d)" % [weapon.light_ids.size(), MAX_LIGHTS])
	for light_id: int in weapon.light_ids:
		if tables.attack(light_id) == null:
			errors.append("V1: light attack %d does not exist" % light_id)
	if tables.attack(weapon.heavy_id) == null:
		errors.append("V1: it has no heavy attack")
	for slot: int in weapon.ability_ids.size():
		if tables.ability(weapon.ability_ids[slot]) == null:
			errors.append("V1: slot %d has no ability" % (slot + 1))
	var pool: PackedInt32Array = weapon.ability_pool_ids
	if pool.is_empty():
		return
	if pool.size() < MIN_POOL or pool.size() > MAX_POOL:
		errors.append("V1: the pool has %d abilities (%d-%d)" % [pool.size(), MIN_POOL, MAX_POOL])
	var seen: Dictionary = {}
	for ability_id: int in pool:
		if seen.has(ability_id):
			errors.append("V1: ability %d twice in the pool" % ability_id)
		seen[ability_id] = true
		var ability: AbilityTicks = tables.ability(ability_id)
		if ability == null:
			errors.append("V1: pool ability %d does not exist" % ability_id)
		elif ability.is_consumable():
			errors.append("V1: pool ability %s is a consumable" % ability.name)
	var picks: PackedInt32Array = weapon.default_picks
	if picks.size() != PICKS:
		errors.append("V1: %d default picks (%d)" % [picks.size(), PICKS])
	var chosen: Dictionary = {}
	for pick: int in picks:
		if pick < 0 or pick >= pool.size():
			errors.append("V1: pick %d is outside the pool" % pick)
		if chosen.has(pick):
			errors.append("V1: pick %d twice" % pick)
		chosen[pick] = true


static func _check_mana(weapon: WeaponTicks, tables: CombatTables, errors: PackedStringArray) -> void:
	# The mana costs do not exist yet: a weapon that claims mana cannot back it with data (CMB-48 adds them).
	var costs: Array[bool] = []
	var attack_list: Array[AttackTicks] = [tables.attack(weapon.heavy_id)]
	for attack: AttackTicks in attack_list:
		if attack != null:
			costs.append(_has_mana_cost(attack))
	for ability: AbilityTicks in _abilities_of(weapon.ability_ids, tables) + _abilities_of(weapon.ability_pool_ids, tables):
		costs.append(_has_mana_cost(ability))
	var all_cost: bool = not costs.is_empty() and not costs.has(false)
	var any_cost: bool = costs.has(true)
	if weapon.uses_mana and not all_cost:
		errors.append("V2: uses_mana but not every heavy and ability has a mana cost")
	if not weapon.uses_mana and any_cost:
		errors.append("V2: it has mana costs but uses_mana is false")


static func _has_mana_cost(source: Object) -> bool:
	var cost: Variant = source.get("mana_cost")
	var per_second: Variant = source.get("mana_per_s")
	return (cost != null and float(cost) > 0.0) or (per_second != null and float(per_second) > 0.0)


static func _check_cooldowns(weapon: WeaponTicks, tables: CombatTables, errors: PackedStringArray) -> void:
	var floor_ticks: int = maxi(roundi(MIN_COOLDOWN_S * 60.0), AbilityTicks.REARM_TICKS)
	for ability: AbilityTicks in _abilities_of(weapon.ability_ids, tables) + _abilities_of(weapon.ability_pool_ids, tables):
		if ability.cooldown_ticks < floor_ticks:
			errors.append("V3: %s has a cooldown of %.1f s (at least %.0f)" % [
				ability.name, float(ability.cooldown_ticks) / 60.0, MIN_COOLDOWN_S])


static func _check_shapes(weapon: WeaponTicks, tables: CombatTables, errors: PackedStringArray) -> void:
	for ability: AbilityTicks in _abilities_of(weapon.ability_ids, tables) + _abilities_of(weapon.ability_pool_ids, tables):
		if ability.hit == null:
			continue
		if ability.hit.shape != null and ability.hit.shape.range_m > MAX_AREA_RANGE_M:
			errors.append("V9: %s reaches %.1f m (at most %.0f)" % [
				ability.name, ability.hit.shape.range_m, MAX_AREA_RANGE_M])
		if ability.hit.shape != null and ability.hit.base_damage >= WARNED_DAMAGE \
				and float(ability.cast_ticks) / 60.0 < WARNING_CAST_S - _EPSILON:
			errors.append("V9: %s hits for %d with no warning (cast of at least %.1f s)" % [
				ability.name, ability.hit.base_damage, WARNING_CAST_S])


static func _check_band(weapon: WeaponTicks, band: WeaponBand, figures: Dictionary,
		errors: PackedStringArray) -> void:
	var light_dps: float = figures["light_dps"]
	if light_dps < band.light_dps_min - _EPSILON or light_dps > band.light_dps_max + _EPSILON:
		errors.append("V4: light combo %.1f DPS outside %s %.0f-%.0f" % [
			light_dps, band.id, band.light_dps_min, band.light_dps_max])
	if figures["heavy_dps"] > band.heavy_dps_max + _EPSILON:
		errors.append("V4: heavy %.1f DPS above %s %.0f" % [figures["heavy_dps"], band.id, band.heavy_dps_max])


static func _check_budgets(weapon: WeaponTicks, tables: CombatTables, band: WeaponBand, figures: Dictionary,
		errors: PackedStringArray) -> void:
	var share_cap: float = band.abilities_share_max
	for key: String in ["abilities_share", "strongest_share"]:
		if figures[key] > share_cap + _EPSILON:
			errors.append("V5: abilities add %.1f %% of the light (%s, at most %.0f %%)" % [
				figures[key] * 100.0, "default triple" if key == "abilities_share" else "strongest triple",
				share_cap * 100.0])
			break
	if tables.bands != null:
		if figures["control_s"] > tables.bands.control_budget_s + _EPSILON:
			errors.append("V6: %.2f s of control in 20 s (at most %.1f)" % [
				figures["control_s"], tables.bands.control_budget_s])
		if figures["burst_3s"] > tables.bands.burst_cap_3s + _EPSILON:
			errors.append("V7: %.0f damage in 3 s (at most %.0f)" % [figures["burst_3s"], tables.bands.burst_cap_3s])
		if figures["healing_hps"] > tables.bands.healing_hps_cap + _EPSILON:
			errors.append("V8: %.1f HPS sustained (at most %.0f)" % [
				figures["healing_hps"], tables.bands.healing_hps_cap])


# --- Helpers -------------------------------------------------------------------------------

# Whole pulses of an effect lasting [param duration] ticks with one pulse every [param every] ticks.
@warning_ignore("integer_division")
static func _pulses(duration: int, every: int) -> int:
	return duration / every


static func _abilities_of(ids: PackedInt32Array, tables: CombatTables) -> Array[AbilityTicks]:
	var result: Array[AbilityTicks] = []
	for ability_id: int in ids:
		var ability: AbilityTicks = tables.ability(ability_id)
		if ability != null:
			result.append(ability)
	return result


# The three pool abilities that add the most DPS (the default triple if the weapon has no pool yet).
static func _strongest_triple(weapon: WeaponTicks, tables: CombatTables) -> Array[AbilityTicks]:
	if weapon.ability_pool_ids.is_empty():
		return _abilities_of(weapon.ability_ids, tables)
	var pool: Array[AbilityTicks] = _abilities_of(weapon.ability_pool_ids, tables)
	pool.sort_custom(func(a: AbilityTicks, b: AbilityTicks) -> bool:
		return _ability_dps(a, tables) > _ability_dps(b, tables))
	return pool.slice(0, PICKS)


static func _ability_dps(ability: AbilityTicks, tables: CombatTables) -> float:
	if ability.cooldown_ticks <= 0:
		return 0.0
	return ability_damage(ability, tables) / (float(ability.cooldown_ticks) / 60.0)


static func _abilities_dps(abilities: Array[AbilityTicks], tables: CombatTables) -> float:
	var total: float = 0.0
	for ability: AbilityTicks in abilities:
		total += _ability_dps(ability, tables)
	return total
