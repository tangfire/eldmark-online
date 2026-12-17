class_name ZoneStateCompare
extends RefCounted
## Full business-content comparison of the server-side character state on
## either side of a zone switch (M6-1A). The old snapshots compared item
## counts and quest ids only — a bag swap or a stalled progress could pass —
## so every field the requirement names is carried here: character_id, level,
## xp_total, gold, bag_slots, each item's uid/def_id/count/container/slot/
## bound, the derived equipment map (slot → def_id) and each quest's
## quest_id/state/progress/complete.
## [br][br]
## Snapshots carry an explicit [code]ok[/code]/[code]error[/code] channel: a
## failed query is never an empty snapshot, so "both empty" can no longer
## read as "identical". Timestamps (updated_at), the daily roll-over and a
## reward that legally lands between the snapshots are deliberately outside
## the snapshot: the caller judges those deltas against known grants.
## Static helpers only. Client only.

## Container index of the equipped items in the wire payload.
const CONTAINER_EQUIPMENT: int = 1


## A list field as the server actually sends it: a nil Go slice marshals to
## null (no quests in that bucket) — that is an EMPTY list, while anything
## that is neither null nor an array is a malformed answer. Returns
## [code]{ok, list, error}[/code]: ok=false means the answer cannot be
## compared at all (never "equal to an empty snapshot").
static func _wire_list(value: Variant, field: String) -> Dictionary:
	if value == null:
		return {"ok": true, "list": [], "error": ""}
	if typeof(value) != TYPE_ARRAY:
		return {"ok": false, "list": [],
				"error": "get_quests: %s no es una lista" % field}
	return {"ok": true, "list": value, "error": ""}


## Canonical profile snapshot from a parsed get_profile payload:
## [code]{ok, error, snapshot}[/code]; the snapshot holds character_id,
## level, xp_total, gold, bag_slots, items (sorted by uid) and equipment.
static func profile_from(payload: Variant) -> Dictionary:
	if typeof(payload) != TYPE_DICTIONARY or (payload as Dictionary).is_empty():
		return {"ok": false, "error": "get_profile sin datos", "snapshot": {}}
	var data: Dictionary = payload
	if not data.has("character_id"):
		return {"ok": false, "error": "get_profile sin character_id", "snapshot": {}}
	var raw_items: Dictionary = _wire_list(data.get("items", []), "items")
	if not bool(raw_items["ok"]):
		return {"ok": false, "error": str(raw_items["error"]), "snapshot": {}}
	var items: Array = []
	for entry: Variant in raw_items["list"]:
		if typeof(entry) != TYPE_DICTIONARY:
			return {"ok": false, "error": "get_profile con ítem ilegible", "snapshot": {}}
		var item: Dictionary = entry
		items.append({
			"uid": int(item.get("uid", -1)),
			"def_id": str(item.get("def_id", "")),
			"count": int(item.get("count", -1)),
			"container": int(item.get("container", -1)),
			"slot": int(item.get("slot", -2)),
			"bound": bool(item.get("bound", false)),
		})
	items.sort_custom(func(a: Dictionary, b: Dictionary) -> bool:
		return int(a["uid"]) < int(b["uid"]))
	var equipment: Dictionary = {}
	for item: Dictionary in items:
		if int(item["container"]) == CONTAINER_EQUIPMENT:
			equipment[int(item["slot"])] = str(item["def_id"])
	return {"ok": true, "error": "", "snapshot": {
		"character_id": str(data["character_id"]),
		"level": int(data.get("level", -1)),
		"xp_total": int(data.get("xp_total", -1)),
		"gold": int(data.get("gold", -1)),
		"bag_slots": int(data.get("bag_slots", -1)),
		"items": items,
		"equipment": equipment,
	}}


## Canonical quest snapshot from a parsed get_quests payload:
## [code]{ok, error, snapshot}[/code]; the snapshot is the character's own
## quests (active + completed) sorted by quest_id, each with quest_id,
## state, progress and complete. The available catalogue is definitions,
## not character state, and is left out.
static func quests_from(payload: Variant) -> Dictionary:
	if typeof(payload) != TYPE_DICTIONARY or (payload as Dictionary).is_empty():
		return {"ok": false, "error": "get_quests sin datos", "snapshot": []}
	var data: Dictionary = payload
	var entries: Array = []
	for group: String in ["active", "completed"]:
		var raw: Dictionary = _wire_list(data.get(group, []), group)
		if not bool(raw["ok"]):
			return {"ok": false, "error": str(raw["error"]), "snapshot": []}
		for entry: Variant in raw["list"]:
			if typeof(entry) != TYPE_DICTIONARY:
				return {"ok": false, "error": "get_quests con entrada ilegible",
						"snapshot": []}
			var quest: Dictionary = entry
			if not quest.has("quest_id"):
				return {"ok": false, "error": "get_quests sin quest_id",
						"snapshot": []}
			var progress: Dictionary = {}
			for key: Variant in (quest.get("progress", {}) as Dictionary).keys():
				progress[str(key)] = int(quest["progress"][key])
			entries.append({
				"quest_id": str(quest["quest_id"]),
				"state": str(quest.get("state", "")),
				"progress": progress,
				"complete": bool(quest.get("complete", false)),
			})
	entries.sort_custom(func(a: Dictionary, b: Dictionary) -> bool:
		return str(a["quest_id"]) < str(b["quest_id"]))
	return {"ok": true, "error": "", "snapshot": entries}


## Fields that differ between two profile snapshots (empty = identical).
## updated_at/xp_to_next are not part of the snapshot, so a re-stamp or a
## derived value can never show up here; a legal reward between the two
## reads appears as gold/xp/level and is the caller's to judge.
static func profile_diff(before: Dictionary, after: Dictionary) -> Array:
	var diffs: Array = []
	for key: String in ["character_id", "level", "xp_total", "gold", "bag_slots"]:
		if before.get(key) != after.get(key):
			diffs.append("%s: %s → %s" % [key, str(before.get(key)), str(after.get(key))])
	if before.get("items") != after.get("items"):
		diffs.append("items: %d → %d entradas" % [
				(before.get("items", []) as Array).size(),
				(after.get("items", []) as Array).size()])
	if before.get("equipment") != after.get("equipment"):
		diffs.append("equipment: %s → %s" % [
				JSON.stringify(before.get("equipment", {})),
				JSON.stringify(after.get("equipment", {}))])
	return diffs


## Per-quest differences between two quest snapshots (empty = identical).
static func quest_diff(before: Array, after: Array) -> Array:
	if before == after:
		return []
	var by_id: Dictionary = {}
	for quest: Dictionary in before:
		by_id[str(quest["quest_id"])] = quest
	var diffs: Array = []
	for quest: Dictionary in after:
		var id: String = str(quest["quest_id"])
		if not by_id.has(id):
			diffs.append("%s: añadida" % id)
			continue
		var old: Dictionary = by_id[id]
		for key: String in ["state", "progress", "complete"]:
			if old.get(key) != quest.get(key):
				diffs.append("%s.%s: %s → %s" % [id, key, str(old.get(key)),
						str(quest.get(key))])
		by_id.erase(id)
	for id: Variant in by_id.keys():
		diffs.append("%s: perdida" % str(id))
	return diffs


## true when every difference is one of [param allowed] keys — the way a
## reward that legally lands mid-switch (gold/xp/level from a known grant)
## is accepted without loosening the item/quest assertions.
static func only_allowed(diffs: Array, allowed: Array) -> bool:
	for diff: String in diffs:
		var key: String = str(diff).get_slice(":", 0)
		if not allowed.has(key):
			return false
	return true
