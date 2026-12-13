class_name AttributeRules
extends RefCounted
## Rules of the five attributes (docs/advancement.md §5, PRG-17): Strength, Dexterity, Intelligence, Focus and
## Constitution, in the order of [constant IDS] (the indices of [StatBlock]).
## [br][br]
## Base 5 in each and 2 points per level from level 2: 118 to spend at level 60, 143 in total and 123 at most in one.
## The points are not stored: what is free is derived from the level ([method ProgressionRules.attribute_points]), so
## the distribution can change without migrating. The server validates every split: each spent value ≥ 0 and their
## sum at most [method points_at]. Reassigning is free until level 19 and costs 5 · L gold from level 20 (ledger
## reason RESPEC, ref_kind 7). In a normalized zone the totals are rescaled to 143 keeping their proportions
## ([StatBlock]). The thresholds of the totals carry small passives (docs/advancement.md §5).
## [br][br]
## Shared: no clock, no randomness.

## Number of attributes.
const COUNT: int = 5
## Names, in index order.
const IDS: Array[StringName] = [&"str", &"dex", &"int", &"foc", &"con"]
## Value of each attribute before spending.
const BASE: int = 5
## Points gained per level, from level 2.
const POINTS_PER_LEVEL: int = 2
## Highest level (the cap of the curve).
const MAX_LEVEL: int = 60
## Last level at which reassigning is free.
const FREE_RESPEC_LEVEL: int = 19
## Gold per level of a reassignment from [constant FREE_RESPEC_LEVEL] + 1.
const RESPEC_COST_PER_LEVEL: int = 5
## Thresholds of a total that carry passives.
const THRESHOLDS: Array[int] = [25, 50, 75, 100]


## Points to spend at [param level]: 0 at level 1, 118 at level 60.
static func points_at(level: int) -> int:
	return POINTS_PER_LEVEL * (clampi(level, 1, MAX_LEVEL) - 1)


## Sum of the five totals at [param level]: 25 at level 1, 143 at level 60.
static func total_at(level: int) -> int:
	return BASE * COUNT + points_at(level)


## Highest total one attribute reaches at [param level]: 123 at level 60.
static func max_in_one(level: int) -> int:
	return BASE + points_at(level)


## true if [param spent] (five values in the order of [constant IDS]) is a split the server accepts at [param level]:
## five values, each ≥ 0 and their sum at most [method points_at].
static func is_valid(spent: PackedInt32Array, level: int) -> bool:
	if spent.size() != COUNT:
		return false
	var total: int = 0
	for value: int in spent:
		if value < 0:
			return false
		total += value
	return total <= points_at(level)


## The totals of a split: [constant BASE] plus each spent value (a short array is completed with 0).
static func totals_of(spent: PackedInt32Array) -> PackedInt32Array:
	var totals := PackedInt32Array()
	totals.resize(COUNT)
	for index: int in COUNT:
		totals[index] = BASE + (spent[index] if index < spent.size() else 0)
	return totals


## The spent points of [param totals] (never negative). The totals are base plus spent today; when affixes add points
## to the sheet (PRG-20), they have to be kept apart from the spent ones, or they would count as spent here.
static func spent_of(totals: PackedInt32Array) -> PackedInt32Array:
	var spent := PackedInt32Array()
	spent.resize(COUNT)
	for index: int in COUNT:
		spent[index] = maxi((totals[index] if index < totals.size() else BASE) - BASE, 0)
	return spent


## [param spent] without the points that do not fit at [param level], so that the result satisfies [method is_valid]
## (when a GM lowers the level): taken from the attribute with the most points, ties to the lowest index. A value
## that is not a split of five values gives five zeros.
static func trim_to_level(spent: PackedInt32Array, level: int) -> PackedInt32Array:
	var out := PackedInt32Array()
	out.resize(COUNT)
	if spent.size() != COUNT:
		return out
	var excess: int = -points_at(level)
	for index: int in COUNT:
		out[index] = maxi(spent[index], 0)
		excess += out[index]
	while excess > 0:
		var most: int = 0
		for index: int in range(1, COUNT):
			if out[index] > out[most]:
				most = index
		var taken: int = mini(out[most], excess)
		out[most] -= taken
		excess -= taken
	return out


## Gold a reassignment costs at [param level]: free up to [constant FREE_RESPEC_LEVEL], 5 · L from then on
## (100 at level 20, 300 at level 60).
static func respec_cost(level: int) -> int:
	var clamped: int = clampi(level, 1, MAX_LEVEL)
	return 0 if clamped <= FREE_RESPEC_LEVEL else RESPEC_COST_PER_LEVEL * clamped


## Highest threshold [param total] reaches (0 if none).
static func threshold_of(total: int) -> int:
	var reached: int = 0
	for threshold: int in THRESHOLDS:
		if total >= threshold:
			reached = threshold
	return reached
