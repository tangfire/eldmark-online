class_name NpcStats
extends RefCounted
## Figures of an NPC by level (docs/npcs.md section 1.2; MUN-49): health proportional to O(L), damage to D(L), XP and
## gold by rank. Pure functions over an [NpcDefinition] and the [NpcScalingRules]; the server, the tools and the tests share
## them. In a normalized zone ([param normalized] true) the reference applies (O = D = 1), and a definition with
## [member NpcDefinition.scales_with_level] false keeps its literal figures.

## Highest health that the snapshot can carry (u16); bigger figures (world bosses) are clamped until the wire grows.
const MAX_WIRE_HEALTH: int = 65535
## Level difference without a modifier, and the percentage per level beyond it, with its cap (docs/npcs.md D5).
const DIFF_FREE_LEVELS: int = 2
const DIFF_PER_LEVEL: float = 0.04
const DIFF_CAP: float = 0.40


## Level at which [param definition] spawns: [param camp_level] plus its offset, inside its range. 0 or less takes
## the bottom of its range.
static func level_for(definition: NpcDefinition, camp_level: int = 0) -> int:
	var level: int = definition.level_min if camp_level <= 0 else camp_level + definition.level_offset
	return clampi(level, definition.level_min, maxi(definition.level_min, definition.level_max))


## Maximum health of [param definition] at [param level].
static func max_health(definition: NpcDefinition, level: int, normalized: bool = false,
		rules: NpcScalingRules = null) -> int:
	if not definition.scales_with_level:
		return definition.max_health
	var table: NpcScalingRules = rules if rules != null else NpcScalingRules.default_rules()
	var offense: float = 1.0 if normalized else table.offense_at(level)
	var raw: float = float(table.reference_health) * offense * table.rank_health[definition.rank] \
			* definition.health_factor
	return clampi(roundi(raw), 1, MAX_WIRE_HEALTH)


## Output scale of its blows at [param level]: D(L) times the rank and variant multipliers (1.0 if it does not
## scale). The caller applies it to the [code]damage_scale[/code] and then [method diff_mod].
static func output_scale(definition: NpcDefinition, level: int, normalized: bool = false,
		rules: NpcScalingRules = null) -> float:
	if not definition.scales_with_level:
		return 1.0
	var table: NpcScalingRules = rules if rules != null else NpcScalingRules.default_rules()
	var defense: float = 1.0 if normalized else table.defense_at(level)
	return defense * table.rank_damage[definition.rank] * definition.damage_factor


## Modifier of a hit by the level difference [param difference] (npc level minus player level): 0 inside the free
## levels, then 4 % per level up to 40 %, with the sign of the difference.
static func diff_mod(difference: int) -> float:
	var excess: int = absi(difference) - DIFF_FREE_LEVELS
	if excess <= 0:
		return 0.0
	return signf(float(difference)) * minf(DIFF_PER_LEVEL * float(excess), DIFF_CAP)


## XP each contributor receives for killing it at [param level]: the base of the level times rank and variant. A
## definition that does not scale gives its literal [member NpcDefinition.xp_reward].
static func xp_reward(definition: NpcDefinition, level: int, rules: NpcScalingRules = null) -> int:
	if not definition.scales_with_level:
		return definition.xp_reward
	var table: NpcScalingRules = rules if rules != null else NpcScalingRules.default_rules()
	return roundi(float(table.base_xp_at(level)) * table.rank_xp[definition.rank] * definition.xp_factor)


## Gold of a normal NPC of [param level] (docs/items.md section 8.2): G(L) = max(1, round(0.5 + 0.035 · L^1.3)),
## that is 1 at levels 1-10, 2 at 15-20, 3 at 30, 5 at 40, 6 at 50 and 8 at 60.
static func base_gold(level: int) -> int:
	var clamped: int = clampi(level, 1, NpcScalingRules.LEVEL_CAP)
	return maxi(1, roundi(0.5 + 0.035 * pow(float(clamped), 1.3)))


## Gold each contributor receives for killing it at [param level] (docs/items.md section 8.2): G(L) times the rank
## and the variant's factor. A definition that does not scale gives its literal [member NpcDefinition.gold_reward].
static func gold_reward(definition: NpcDefinition, level: int, rules: NpcScalingRules = null) -> int:
	if not definition.scales_with_level:
		return definition.gold_reward
	var table: NpcScalingRules = rules if rules != null else NpcScalingRules.default_rules()
	return roundi(float(base_gold(level)) * table.rank_gold[definition.rank] * definition.gold_factor)


## Theoretical time to kill in seconds for a player "at their level" using the reference bot DPS: the health over
## O(L) times that DPS. Equal at every level for a scaling NPC (the contract of advancement.md section 11).
static func ttk_s(definition: NpcDefinition, level: int, normalized: bool = false,
		rules: NpcScalingRules = null) -> float:
	var table: NpcScalingRules = rules if rules != null else NpcScalingRules.default_rules()
	var offense: float = 1.0 if normalized or not definition.scales_with_level else table.offense_at(level)
	return float(max_health(definition, level, normalized, table)) / (table.reference_dps * offense)
