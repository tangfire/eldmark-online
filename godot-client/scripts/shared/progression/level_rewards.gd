class_name LevelRewards
extends Resource
## The unlock calendar (docs/advancement.md §3, PRG-47), in [code]data/progression/level_rewards.tres[/code] (generated
## from [code]data/progression/src/level_rewards.csv[/code] by [LevelTables]): what each level opens, as parallel
## arrays (level, kind, argument) with one entry per unlock. The client turns an entry into a sentence
## ([code]UnlockText[/code]); the shared code only decides which ones apply. Shared: no clock, no randomness.
## [br][br]
## In normalized zones everything counts as level 60 ([method effective_level]), so a normalized zone has the three
## ability slots, every tree row and rank V from the start.

## Path of the resource.
const PATH: String = "res://data/progression/level_rewards.tres"

const WEAPON_SLOTS: StringName = &"weapon_slots"
const ABILITY_SLOT: StringName = &"ability_slot"
const POTIONS: StringName = &"potions"
const MASTERY: StringName = &"mastery"
const TREE_ROW: StringName = &"tree_row"
const SPECIALIZATION: StringName = &"specialization"
const ULTIMATE: StringName = &"ultimate"
const SPEC_RANK: StringName = &"spec_rank"
const PLACE: StringName = &"place"
const FREE_RESPEC_END: StringName = &"free_respec_end"
const ITEM_UPGRADES: StringName = &"item_upgrades"
const LEVEL_CAP: StringName = &"level_cap"
## Every kind the table may use.
const KINDS: Array[StringName] = [WEAPON_SLOTS, ABILITY_SLOT, POTIONS, MASTERY, TREE_ROW, SPECIALIZATION, ULTIMATE,
		SPEC_RANK, PLACE, FREE_RESPEC_END, ITEM_UPGRADES, LEVEL_CAP]
## The level a normalized zone counts as.
const NORMALIZED_LEVEL: int = 60

## Level of each entry, ascending.
@export var levels: PackedInt32Array = PackedInt32Array()
## Kind of each entry (one of [constant KINDS]).
@export var kinds: PackedStringArray = PackedStringArray()
## Argument of each entry: a number as text, or a place id; [code]"0"[/code] if the kind has none.
@export var args: PackedStringArray = PackedStringArray()

static var _shared: LevelRewards = null


## The table at [constant PATH], loaded once. If it cannot be loaded, it logs the error and returns an empty table.
static func shared() -> LevelRewards:
	if _shared == null:
		_shared = ResourceLoader.load(PATH) as LevelRewards
		if _shared == null:
			push_error("[Eldmark] Cannot load the level rewards %s" % PATH)
			_shared = LevelRewards.new()
	return _shared


## The level that counts: 60 in a normalized zone, [param level] otherwise.
static func effective_level(level: int, normalized: bool) -> int:
	return NORMALIZED_LEVEL if normalized else level


## One unlock: [code]{"level": int, "kind": StringName, "arg": String}[/code].
static func _entry(level: int, kind: String, arg: String) -> Dictionary:
	return {"level": level, "kind": StringName(kind), "arg": arg}


## What reaching exactly [param level] opens, in table order.
func unlocks_at(level: int) -> Array[Dictionary]:
	var out: Array[Dictionary] = []
	for i: int in range(levels.size()):
		if levels[i] == level:
			out.append(_entry(level, kinds[i], args[i]))
	return out


## What the levels after [param from_level] up to [param to_level] open (a character that gains several levels at once
## sees everything it crossed); if [param to_level] is not above [param from_level], only the row of [param to_level].
func unlocks_between(from_level: int, to_level: int) -> Array[Dictionary]:
	if from_level < 1 or to_level <= from_level:
		return unlocks_at(to_level)
	var out: Array[Dictionary] = []
	for i: int in range(levels.size()):
		if levels[i] > from_level and levels[i] <= to_level:
			out.append(_entry(levels[i], kinds[i], args[i]))
	return out


## Everything open at [param level] or below.
func unlocked_by(level: int) -> Array[Dictionary]:
	var out: Array[Dictionary] = []
	for i: int in range(levels.size()):
		if levels[i] <= level:
			out.append(_entry(levels[i], kinds[i], args[i]))
	return out


## The highest number of kind [param kind] (as an integer argument) open at [param level]; 0 if none.
func highest_open(kind: StringName, level: int) -> int:
	var best: int = 0
	for i: int in range(levels.size()):
		if levels[i] <= level and StringName(kinds[i]) == kind and args[i].is_valid_int():
			best = maxi(best, int(args[i]))
	return best


## Ability slots open for a character of [param level] ([code]1..3[/code]); a normalized zone has all of them.
func ability_slots(level: int, normalized: bool = false) -> int:
	return highest_open(ABILITY_SLOT, effective_level(level, normalized))


## Talent tree rows open (row 1 is always open, so [code]1..5[/code]).
func tree_rows(level: int, normalized: bool = false) -> int:
	return maxi(1, highest_open(TREE_ROW, effective_level(level, normalized)))


## Specialization rank open: 0 before level 10, then [code]1..5[/code].
func spec_rank(level: int, normalized: bool = false) -> int:
	var effective: int = effective_level(level, normalized)
	return maxi(highest_open(SPEC_RANK, effective), 1 if highest_open(SPECIALIZATION, effective) > 0 else 0)


## true if the ultimate (F) is open.
func ultimate_open(level: int, normalized: bool = false) -> bool:
	return _first_level_of(ULTIMATE) <= effective_level(level, normalized)


## true while reassigning attributes is still free (it ends at the level of [constant FREE_RESPEC_END]).
func free_respec(level: int) -> bool:
	return level < _first_level_of(FREE_RESPEC_END)


## Problems of the table (empty if it is well formed): arrays of the same size, ascending levels inside the curve,
## known kinds, numeric arguments where the kind needs them, and the slots 1, 2 and 3 each opened once.
func get_errors(level_cap: int = 60) -> PackedStringArray:
	var errors: PackedStringArray = PackedStringArray()
	if levels.size() != kinds.size() or levels.size() != args.size():
		errors.append("levels, kinds and args must have the same size")
		return errors
	var slots_seen: PackedInt32Array = PackedInt32Array()
	for i: int in range(levels.size()):
		if i > 0 and levels[i] < levels[i - 1]:
			errors.append("entry %d: levels must be ascending" % i)
		if levels[i] < 1 or levels[i] > level_cap:
			errors.append("entry %d: level %d is outside 1..%d" % [i, levels[i], level_cap])
		var kind: StringName = StringName(kinds[i])
		if not KINDS.has(kind):
			errors.append("entry %d: unknown kind '%s'" % [i, kinds[i]])
		if kind == ABILITY_SLOT or kind == TREE_ROW or kind == SPEC_RANK:
			if not args[i].is_valid_int():
				errors.append("entry %d: %s needs a number" % [i, kinds[i]])
			elif kind == ABILITY_SLOT:
				slots_seen.append(int(args[i]))
	if slots_seen != PackedInt32Array([1, 2, 3]):
		errors.append("ability slots must be opened as 1, 2, 3 (once each)")
	return errors


func _first_level_of(kind: StringName) -> int:
	for i: int in range(levels.size()):
		if StringName(kinds[i]) == kind:
			return levels[i]
	return 1 << 30
