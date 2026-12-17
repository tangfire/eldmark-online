extends TestCase
## Full business-content comparison of the character state across a zone
## switch (M6-1A): the snapshots must carry every field the requirement
## names, a failed query must never read as an empty-but-equal snapshot, and
## the two counter-example classes (same item count with a different
## equipment slot; same quest id with different progress) must produce a
## visible difference.

const CONTAINER_EQUIPMENT: int = 1
const CONTAINER_BAG: int = 0


func _profile_payload() -> Dictionary:
	return {
		"character_id": "char-Ana",
		"level": 2,
		"xp_total": 850,
		"gold": 7,
		"bag_slots": 30,
		"updated_at": 1700000000,
		"items": [
			{"uid": 2, "def_id": "cloth_vest", "count": 1,
				"container": CONTAINER_EQUIPMENT, "slot": 3, "bound": false},
			{"uid": 1, "def_id": "rusty_sword", "count": 1,
				"container": CONTAINER_EQUIPMENT, "slot": 1, "bound": false},
			{"uid": 3, "def_id": "cloth_helm", "count": 1,
				"container": CONTAINER_BAG, "slot": -1, "bound": true},
		],
	}


func _quests_payload() -> Dictionary:
	return {
		"active": [
			{"quest_id": "fort_conquer", "state": "active",
				"progress": {"fort_capture": 0}, "complete": false},
			{"quest_id": "ford_captain_felled", "state": "active",
				"progress": {"kill_npc": 0}, "complete": false},
		],
		"completed": [],
		"available": [{"quest_id": "ignored_catalogue_entry"}],
	}


func test_the_profile_snapshot_carries_every_required_field() -> void:
	var result: Dictionary = ZoneStateCompare.profile_from(_profile_payload())
	assert_true(bool(result["ok"]), "a full payload parses")
	var snapshot: Dictionary = result["snapshot"]
	assert_eq(snapshot["character_id"], "char-Ana")
	assert_eq(snapshot["level"], 2)
	assert_eq(snapshot["xp_total"], 850)
	assert_eq(snapshot["gold"], 7)
	assert_eq(snapshot["bag_slots"], 30)
	# Items sorted by uid with all six wire fields each.
	var items: Array = snapshot["items"]
	assert_eq(items.size(), 3)
	assert_eq(int(items[0]["uid"]), 1)
	assert_eq(int(items[1]["uid"]), 2)
	assert_eq(int(items[2]["uid"]), 3)
	assert_eq(str(items[0]["def_id"]), "rusty_sword")
	assert_eq(int(items[0]["container"]), CONTAINER_EQUIPMENT)
	assert_eq(int(items[0]["slot"]), 1)
	assert_eq(bool(items[2]["bound"]), true)
	# Equipment derived from the containers: slot → def_id.
	assert_eq(snapshot["equipment"], {1: "rusty_sword", 3: "cloth_vest"})
	# Timestamps stay out of the snapshot (a re-stamp is not a state change).
	assert_false(snapshot.has("updated_at"), "updated_at is judged by the caller")


func test_the_quest_snapshot_carries_state_progress_and_complete() -> void:
	var result: Dictionary = ZoneStateCompare.quests_from(_quests_payload())
	assert_true(bool(result["ok"]), "a full payload parses")
	var quests: Array = result["snapshot"]
	assert_eq(quests.size(), 2, "the available catalogue is not character state")
	assert_eq(str(quests[0]["quest_id"]), "ford_captain_felled")
	assert_eq(str(quests[0]["state"]), "active")
	assert_eq(quests[0]["progress"], {"kill_npc": 0})
	assert_eq(bool(quests[0]["complete"]), false)
	assert_eq(str(quests[1]["quest_id"]), "fort_conquer")


func test_identical_states_have_no_differences() -> void:
	var profile: Dictionary = ZoneStateCompare.profile_from(_profile_payload())["snapshot"]
	var quests: Array = ZoneStateCompare.quests_from(_quests_payload())["snapshot"]
	assert_eq(ZoneStateCompare.profile_diff(profile, profile), [], "profile equal")
	assert_eq(ZoneStateCompare.quest_diff(quests, quests), [], "quests equal")


func test_counter_example_same_item_count_other_equipment_slot() -> void:
	# The old comparison only counted items: swapping the sword from the
	# weapon slot to the chest slot kept the count identical and passed.
	var before: Dictionary = ZoneStateCompare.profile_from(_profile_payload())["snapshot"]
	var swapped: Dictionary = _profile_payload()
	swapped["items"][1]["slot"] = 3 # rusty_sword into the chest slot
	swapped["items"][0]["slot"] = 1 # cloth_vest into the weapon slot
	var after: Dictionary = ZoneStateCompare.profile_from(swapped)["snapshot"]
	var diffs: Array = ZoneStateCompare.profile_diff(before, after)
	assert_false(diffs.is_empty(), "the slot swap must be visible")
	var equipment_line: String = ""
	for diff: String in diffs:
		if str(diff).begins_with("equipment:"):
			equipment_line = str(diff)
	assert_true(equipment_line.contains("rusty_sword")
			and equipment_line.contains("cloth_vest"),
			"the equipment map names both sides: " + "; ".join(PackedStringArray(diffs)))


func test_counter_example_same_quest_id_other_progress() -> void:
	# The old comparison only kept quest ids: progress moving from0 to1
	# under the same id looked identical.
	var before: Array = ZoneStateCompare.quests_from(_quests_payload())["snapshot"]
	var moved: Dictionary = _quests_payload()
	moved["active"][0]["progress"] = {"fort_capture": 1}
	var after: Array = ZoneStateCompare.quests_from(moved)["snapshot"]
	var diffs: Array = ZoneStateCompare.quest_diff(before, after)
	assert_eq(diffs.size(), 1, "exactly the progress difference: " + "; ".join(PackedStringArray(diffs)))
	var line: String = str(diffs[0])
	assert_true(line.begins_with("fort_conquer.progress"), line)
	assert_true(line.contains("fort_capture") and line.contains("1"), line)


func test_a_failed_query_is_not_an_empty_snapshot() -> void:
	# Query failures carry ok=false: they can never compare equal to a
	# real empty result (both-empty used to pass as "identical").
	assert_false(bool(ZoneStateCompare.profile_from(null)["ok"]))
	assert_false(bool(ZoneStateCompare.profile_from({})["ok"]))
	assert_false(bool(ZoneStateCompare.profile_from("garbage")["ok"]))
	assert_false(bool(ZoneStateCompare.quests_from(null)["ok"]))
	assert_false(bool(ZoneStateCompare.quests_from({})["ok"]))
	assert_false(bool(ZoneStateCompare.quests_from({"active": "not-an-array"})["ok"]))
	assert_false(bool(ZoneStateCompare.quests_from(
			{"active": [{"state": "active"}], "completed": []})["ok"]),
			"a quest without quest_id is a malformed answer, not an empty one")


func test_null_lists_are_empty_but_wrong_types_still_fail() -> void:
	# A nil Go slice marshals to null: "no quests in that bucket" is an
	# empty answer (both m6 clients hit this with zero active quests), while
	# a wrong type must still refuse to compare.
	var nulls: Dictionary = ZoneStateCompare.quests_from(
			{"active": null, "completed": null, "available": []})
	assert_true(bool(nulls["ok"]), str(nulls.get("error", "")))
	assert_eq(nulls["snapshot"], [], "no quests in either bucket")
	var profile: Dictionary = ZoneStateCompare.profile_from({
		"character_id": "char-Ana", "level": 1, "xp_total": 0, "gold": 0,
		"bag_slots": 30, "items": null,
	})
	assert_true(bool(profile["ok"]), str(profile.get("error", "")))
	assert_eq(profile["snapshot"]["items"], [], "an empty bag is not an error")
	assert_false(bool(ZoneStateCompare.quests_from(
			{"active": "nope", "completed": null})["ok"]),
			"a wrong type is never an empty snapshot")
	assert_false(bool(ZoneStateCompare.profile_from(
			{"character_id": "char-Ana", "items": "nope"})["ok"]))


func test_a_missing_character_id_is_a_failed_query() -> void:
	var payload: Dictionary = _profile_payload()
	payload.erase("character_id")
	var result: Dictionary = ZoneStateCompare.profile_from(payload)
	assert_false(bool(result["ok"]))
	assert_false(str(result["error"]).is_empty())


func test_only_allowed_accepts_the_reward_delta_and_rejects_the_rest() -> void:
	var reward_differences: Array = ["gold: 0 → 7", "xp_total: 800 → 850"]
	assert_true(ZoneStateCompare.only_allowed(reward_differences, ["gold", "xp_total"]))
	assert_false(ZoneStateCompare.only_allowed(reward_differences, ["gold"]))
	var item_differences: Array = ["items: 3 → 2 entradas"]
	assert_false(ZoneStateCompare.only_allowed(item_differences, ["gold", "xp_total"]))
	assert_true(ZoneStateCompare.only_allowed([], ["gold"]), "no difference is fine")
