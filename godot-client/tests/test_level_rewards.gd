extends TestCase
## Tests for the unlock calendar ([LevelRewards], PRG-47, docs/advancement.md §3): slots 1, 2 and 3 at levels 1, 3 and 6,
## the tree rows, the specialization and its ranks, the places, normalized zones counting as level 60 and the checks
## of a malformed table.


func _rewards() -> LevelRewards:
	return LevelRewards.shared()


func test_table_is_well_formed() -> void:
	assert_eq(_rewards().get_errors(), PackedStringArray(), "the shipped table has no errors")
	assert_eq(_rewards().levels.size(), 26, "26 unlocks")


func test_ability_slots_open_at_1_3_and_6() -> void:
	var rewards: LevelRewards = _rewards()
	assert_eq(rewards.ability_slots(1), 1, "level 1: slot 1")
	assert_eq(rewards.ability_slots(2), 1, "level 2: still slot 1")
	assert_eq(rewards.ability_slots(3), 2, "level 3: slot 2")
	assert_eq(rewards.ability_slots(5), 2, "level 5: still 2")
	assert_eq(rewards.ability_slots(6), 3, "level 6: slot 3")
	assert_eq(rewards.ability_slots(60), 3, "level 60: 3")


func test_normalized_zone_has_every_slot_from_the_start() -> void:
	var rewards: LevelRewards = _rewards()
	assert_eq(rewards.ability_slots(1, true), 3, "a level 1 character in a normalized zone has the three slots")
	assert_eq(rewards.tree_rows(1, true), 5, "and the five tree rows")
	assert_eq(rewards.spec_rank(1, true), 5, "and rank V")
	assert_true(rewards.ultimate_open(1, true), "and the ultimate")
	assert_eq(LevelRewards.effective_level(7, true), 60, "effective level 60")
	assert_eq(LevelRewards.effective_level(7, false), 7, "outside, the real level")


func test_rows_ranks_and_ultimate() -> void:
	var rewards: LevelRewards = _rewards()
	assert_eq(rewards.tree_rows(7), 1, "row 1 only before 8")
	assert_eq(rewards.tree_rows(8), 2, "row 2 at 8")
	assert_eq(rewards.tree_rows(14), 3, "row 3 at 14")
	assert_eq(rewards.tree_rows(20), 4, "row 4 at 20")
	assert_eq(rewards.tree_rows(25), 5, "row 5 at 25")
	assert_eq(rewards.spec_rank(9), 0, "no specialization before 10")
	assert_eq(rewards.spec_rank(10), 1, "rank I at 10")
	assert_eq(rewards.spec_rank(29), 2, "rank II until 30")
	assert_eq(rewards.spec_rank(50), 5, "rank V at 50")
	assert_false(rewards.ultimate_open(9), "no ultimate at 9")
	assert_true(rewards.ultimate_open(10), "ultimate at 10")


func test_unlocks_at_lists_the_row_of_the_level() -> void:
	var rewards: LevelRewards = _rewards()
	var at_3: Array[Dictionary] = rewards.unlocks_at(3)
	assert_eq(at_3.size(), 1, "level 3 opens one thing")
	assert_eq(at_3[0]["kind"], LevelRewards.ABILITY_SLOT, "the slot")
	assert_eq(at_3[0]["arg"], "2", "number 2")
	var kinds: Array[StringName] = []
	for entry: Dictionary in rewards.unlocks_at(10):
		kinds.append(entry["kind"])
	assert_eq(kinds, [LevelRewards.SPECIALIZATION, LevelRewards.ULTIMATE, LevelRewards.PLACE, LevelRewards.PLACE],
			"level 10: specialization, ultimate and two places")
	assert_true(rewards.unlocks_at(4).is_empty(), "level 4 opens nothing")
	assert_eq(rewards.unlocked_by(3).size(), 5, "four at level 1 and one at 3")


func test_free_respec_ends_at_20() -> void:
	assert_true(_rewards().free_respec(19), "free at 19")
	assert_false(_rewards().free_respec(20), "not free at 20")


func test_malformed_tables_are_detected() -> void:
	var bad: LevelRewards = LevelRewards.new()
	bad.levels = PackedInt32Array([1, 3])
	bad.kinds = PackedStringArray(["ability_slot", "ability_slot"])
	bad.args = PackedStringArray(["1", "3"])
	assert_false(bad.get_errors().is_empty(), "slots 1 and 3 without 2")
	bad.args = PackedStringArray(["1", "2"])
	assert_eq(bad.get_errors().size(), 1, "slots 1 and 2 without 3")
	bad.kinds = PackedStringArray(["ability_slot", "dance"])
	assert_false(bad.get_errors().is_empty(), "unknown kind")
	bad.levels = PackedInt32Array([3, 1])
	assert_false(bad.get_errors().is_empty(), "descending levels")
	bad.levels = PackedInt32Array([1])
	assert_false(bad.get_errors().is_empty(), "arrays of different size")
	var csv_errors: PackedStringArray = PackedStringArray()
	LevelTables.build_level_rewards("level,kind,arg\n1,ability_slot,x\n", csv_errors)
	assert_false(csv_errors.is_empty(), "the generator rejects a slot without a number")


func test_unlocks_between_lists_everything_crossed() -> void:
	var rewards: LevelRewards = _rewards()
	assert_eq(rewards.unlocks_between(1, 6).size(), 2, "from 1 to 6: slots 2 and 3")
	assert_eq(rewards.unlocks_between(2, 3).size(), 1, "one level: its row")
	assert_eq(rewards.unlocks_between(0, 3).size(), 1, "unknown previous level: only the row of 3")
	assert_eq(rewards.unlocks_between(5, 5).size(), 0, "same level: that row (empty at 5)")
