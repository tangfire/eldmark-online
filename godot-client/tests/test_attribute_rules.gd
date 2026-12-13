extends TestCase
## Tests of the attribute rules ([AttributeRules], PRG-17; docs/advancement.md §5): the points per level, the splits
## the server accepts, the totals, the cost of reassigning and the thresholds.


func test_points_and_totals_by_level() -> void:
	assert_eq(AttributeRules.points_at(1), 0, "nothing to spend at level 1")
	assert_eq(AttributeRules.points_at(2), 2, "two per level from level 2")
	assert_eq(AttributeRules.points_at(60), 118, "118 at the cap")
	assert_eq(AttributeRules.total_at(1), 25, "five of base in each")
	assert_eq(AttributeRules.total_at(60), 143, "143 at the cap")
	assert_eq(AttributeRules.max_in_one(60), 123, "123 at most in one")
	assert_eq(AttributeRules.points_at(0), 0, "below the range: level 1")
	assert_eq(AttributeRules.points_at(120), 118, "above the range: level 60")


func test_the_server_accepts_only_valid_splits() -> void:
	assert_true(AttributeRules.is_valid(PackedInt32Array([0, 0, 0, 0, 0]), 1), "nothing spent")
	assert_true(AttributeRules.is_valid(PackedInt32Array([2, 0, 0, 0, 0]), 2), "what level 2 gives")
	assert_true(AttributeRules.is_valid(PackedInt32Array([118, 0, 0, 0, 0]), 60), "everything in one")
	assert_false(AttributeRules.is_valid(PackedInt32Array([119, 0, 0, 0, 0]), 60), "one point too many")
	assert_false(AttributeRules.is_valid(PackedInt32Array([60, 60, 0, 0, 0]), 60), "more than the level gives")
	assert_false(AttributeRules.is_valid(PackedInt32Array([-1, 0, 0, 0, 0]), 60), "a negative value")
	assert_false(AttributeRules.is_valid(PackedInt32Array([0, 0, 0, 0]), 60), "four values")


func test_totals_and_spent() -> void:
	var totals: PackedInt32Array = AttributeRules.totals_of(PackedInt32Array([70, 20, 0, 0, 28]))
	assert_eq(totals, PackedInt32Array([75, 25, 5, 5, 33]), "the reference character")
	assert_eq(AttributeRules.spent_of(totals), PackedInt32Array([70, 20, 0, 0, 28]), "and back")
	assert_eq(AttributeRules.totals_of(PackedInt32Array()), PackedInt32Array([5, 5, 5, 5, 5]), "an empty split")
	assert_eq(Array(AttributeRules.IDS), Array([&"str", &"dex", &"int", &"foc", &"con"]), "the five names")


func test_reassigning_is_free_until_19_and_costs_5_l_from_20() -> void:
	assert_eq(AttributeRules.respec_cost(1), 0)
	assert_eq(AttributeRules.respec_cost(19), 0, "free at 19")
	assert_eq(AttributeRules.respec_cost(20), 100, "5 · 20 from level 20")
	assert_eq(AttributeRules.respec_cost(60), 300, "300 at the cap")


func test_the_curve_and_the_migration_agree_with_the_rules() -> void:
	var curve: LevelCurve = LevelCurve.shared()
	assert_eq(curve.attribute_points_per_level, AttributeRules.POINTS_PER_LEVEL, "the curve gives the same per level")
	assert_eq(curve.level_cap, AttributeRules.MAX_LEVEL, "and the same cap")
	assert_eq(AttributeRules.points_at(curve.level_cap), 118,
			"which is what the attr_* columns of migration 0012 accept (0-118)")


func test_thresholds() -> void:
	assert_eq(AttributeRules.threshold_of(24), 0)
	assert_eq(AttributeRules.threshold_of(25), 25)
	assert_eq(AttributeRules.threshold_of(99), 75)
	assert_eq(AttributeRules.threshold_of(123), 100)


func test_trimming_to_a_lower_level() -> void:
	var spent := PackedInt32Array([4, 2, 0, 0, 4])
	assert_eq(AttributeRules.trim_to_level(spent, 6), spent, "10 points at level 6: nothing to take")
	assert_eq(AttributeRules.trim_to_level(spent, 5), PackedInt32Array([2, 2, 0, 0, 4]),
			"8 points at level 5: taken from the one with the most")
	assert_eq(AttributeRules.trim_to_level(spent, 1), PackedInt32Array([0, 0, 0, 0, 0]), "nothing fits at level 1")
	assert_true(AttributeRules.is_valid(AttributeRules.trim_to_level(spent, 3), 3), "the result is a valid split")
	assert_eq(AttributeRules.trim_to_level(PackedInt32Array([3, 3, 0, 0, 0]), 2), PackedInt32Array([0, 2, 0, 0, 0]),
			"a tie: the lowest index first, then what is left from the next one")
	assert_eq(AttributeRules.trim_to_level(PackedInt32Array([1, 2]), 10), PackedInt32Array([0, 0, 0, 0, 0]),
			"something that is not a split")
	assert_eq(spent, PackedInt32Array([4, 2, 0, 0, 4]), "the input is not changed")
