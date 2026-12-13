class_name WorldGraph
extends RefCounted
## Pure checks over a [WorldDefinition] (validator A of docs/world.md section 8.6). It returns the list
## of problems found; an empty list means the data is valid. [code]tests/test_world_data.gd[/code]
## runs it over the real data and over deliberately broken copies.

const ID_PATTERN: String = "^[a-z0-9_]{1,32}$"
const MAX_ARRIVALS: int = 255
const MAX_LEVEL_OVERLAP: int = 3
const REGION_M: int = 256


## All problems of [param world]. [param curve_cap] is [member LevelCurve.level_cap]; with a value
## below 1 the comparison is skipped.
static func validate(world: WorldDefinition, curve_cap: int = -1) -> PackedStringArray:
	var errors := PackedStringArray()
	if curve_cap > 0 and curve_cap != world.level_cap:
		errors.append("world level_cap %d differs from LevelCurve's %d" % [world.level_cap, curve_cap])
	_check_zones(world, errors)
	_check_passes(world, errors)
	_check_realms(world, errors)
	_check_dungeons(world, errors)
	_check_fortresses(world, errors)
	_check_travel(world, errors)
	return errors


static func _check_zones(world: WorldDefinition, errors: PackedStringArray) -> void:
	var rx: RegEx = RegEx.create_from_string(ID_PATTERN)
	var seen: Dictionary = {}
	for zone: ZoneDefinition in world.zones:
		var tag: String = "zone '%s'" % zone.id
		if rx.search(String(zone.id)) == null:
			errors.append("%s: the id must match %s" % [tag, ID_PATTERN])
		if seen.has(zone.id):
			errors.append("%s: duplicated id" % tag)
		seen[zone.id] = true
		if zone.name_msgid.is_empty():
			errors.append("%s: no name_msgid" % tag)
		if zone.budget == null:
			errors.append("%s: no budget" % tag)
		if not zone.gameplay_scene.is_empty() and not ResourceLoader.exists(zone.gameplay_scene):
			errors.append("%s: gameplay_scene %s does not exist" % [tag, zone.gameplay_scene])
		if not zone.visual_scene.is_empty() and not ResourceLoader.exists(zone.visual_scene):
			errors.append("%s: visual_scene %s does not exist" % [tag, zone.visual_scene])
		if zone.arrivals.size() > MAX_ARRIVALS:
			errors.append("%s: %d arrivals, at most %d fit the ticket" % [tag, zone.arrivals.size(), MAX_ARRIVALS])
		var names: Dictionary = {}
		for arrival: String in zone.arrivals:
			if arrival.is_empty() or names.has(arrival):
				errors.append("%s: empty or repeated arrival '%s'" % [tag, arrival])
			names[arrival] = true
		var warlike: bool = zone.type == ZoneDefinition.Type.WARZONE or zone.type == ZoneDefinition.Type.SKIRMISH \
				or zone.type == ZoneDefinition.Type.TEST
		if zone.normalized != warlike:
			errors.append("%s: normalized must be %s for its type" % [tag, warlike])
		var wanted_pvp: int = 1 if warlike else 0
		if zone.pvp_mode != wanted_pvp:
			errors.append("%s: pvp_mode %d does not fit its type" % [tag, zone.pvp_mode])
		var has_realm: bool = zone.type == ZoneDefinition.Type.CAPITAL or zone.type == ZoneDefinition.Type.PVE \
				or zone.type == ZoneDefinition.Type.BORDER
		if has_realm != (zone.realm != &""):
			errors.append("%s: realm '%s' does not fit its type" % [tag, zone.realm])
		if has_realm:
			var own: Array[StringName] = [zone.realm]
			if zone.effective_admitted_realms() != own:
				errors.append("%s: a realm zone admits only its own realm" % tag)
		for admitted: StringName in zone.admitted_realms:
			if not RealmCatalog.is_realm(admitted):
				errors.append("%s: admits '%s', not a realm" % [tag, admitted])
		if has_realm or zone.type == ZoneDefinition.Type.WARZONE or zone.type == ZoneDefinition.Type.SKIRMISH:
			if zone.terrain_size_m.x <= 0 or zone.terrain_size_m.x % REGION_M != 0 or zone.terrain_size_m.y % REGION_M != 0:
				errors.append("%s: terrain_size_m must be a positive multiple of %d" % [tag, REGION_M])
			if zone.playable_size_m.x <= 0.0 or zone.playable_size_m.x > zone.terrain_size_m.x \
					or zone.playable_size_m.y > zone.terrain_size_m.y:
				errors.append("%s: the playable area must fit inside the terrain" % tag)
		if zone.type == ZoneDefinition.Type.DUNGEON and not zone.instanced:
			errors.append("%s: a dungeon zone must be instanced" % tag)
		if zone.type == ZoneDefinition.Type.PVE or zone.type == ZoneDefinition.Type.BORDER:
			if zone.level_min < 1 or zone.level_max < zone.level_min or zone.level_max > world.level_cap:
				errors.append("%s: bad level range %d-%d" % [tag, zone.level_min, zone.level_max])
		if zone.type == ZoneDefinition.Type.WARZONE and zone.max_channels != 1:
			errors.append("%s: the war zone is never split into channels" % tag)
	var war: ZoneDefinition = world.find_zone(world.warzone)
	if war == null or war.type != ZoneDefinition.Type.WARZONE:
		errors.append("warzone '%s' is not a WARZONE zone of the world" % world.warzone)


static func _check_passes(world: WorldDefinition, errors: PackedStringArray) -> void:
	var pass_ids: Dictionary = {}
	for zone: ZoneDefinition in world.zones:
		for zone_pass: ZonePass in zone.passes:
			var tag: String = "pass '%s' of '%s'" % [zone_pass.id, zone.id]
			if pass_ids.has(zone_pass.id):
				errors.append("%s: duplicated pass id" % tag)
			pass_ids[zone_pass.id] = true
			if zone_pass.prompt_msgid.is_empty():
				errors.append("%s: no prompt_msgid" % tag)
			var target: ZoneDefinition = world.find_zone(zone_pass.to_zone)
			if target == null:
				errors.append("%s: leads to unknown zone '%s'" % [tag, zone_pass.to_zone])
				continue
			if not target.arrivals.has(String(zone_pass.to_arrival)):
				errors.append("%s: '%s' has no arrival '%s'" % [tag, target.id, zone_pass.to_arrival])
			if target.passes_to(zone.id).is_empty():
				errors.append("%s: '%s' has no pass back to '%s'" % [tag, target.id, zone.id])
			if zone_pass.kind == ZonePass.Kind.WALL_GATE and zone_pass.min_level < 1:
				errors.append("%s: a wall gate needs a min_level" % tag)
			var war_end: bool = _is_war(zone) or _is_war(target)
			if zone_pass.kind == ZonePass.Kind.WALL_GATE and not war_end:
				errors.append("%s: a wall gate must touch a war or skirmish zone" % tag)
			if war_end and zone_pass.kind != ZonePass.Kind.WALL_GATE:
				errors.append("%s: only a wall gate leads to or from war zones" % tag)
			if zone.realm != &"" and target.realm != &"" and zone.realm != target.realm:
				errors.append("%s: crosses from realm %s to realm %s" % [tag, zone.realm, target.realm])
			if zone_pass.kind == ZonePass.Kind.DUNGEON_ENTRANCE and target.type != ZoneDefinition.Type.DUNGEON:
				errors.append("%s: an entrance must lead to a dungeon" % tag)
			if zone_pass.kind == ZonePass.Kind.DUNGEON_EXIT and zone.type != ZoneDefinition.Type.DUNGEON:
				errors.append("%s: an exit must belong to a dungeon" % tag)
			if target.type == ZoneDefinition.Type.DUNGEON and zone_pass.kind != ZonePass.Kind.DUNGEON_ENTRANCE \
					and zone.type != ZoneDefinition.Type.DUNGEON:
				errors.append("%s: dungeons are entered with an entrance pass" % tag)


static func _is_war(zone: ZoneDefinition) -> bool:
	return zone.type == ZoneDefinition.Type.WARZONE or zone.type == ZoneDefinition.Type.SKIRMISH


static func _check_realms(world: WorldDefinition, errors: PackedStringArray) -> void:
	for realm: StringName in RealmCatalog.REALM_IDS:
		var tag: String = "realm '%s'" % realm
		var entry: ZoneDefinition = world.find_zone(StringName(world.realm_entry.get(realm, &"")))
		var capital: ZoneDefinition = world.find_zone(StringName(world.realm_capital.get(realm, &"")))
		var border: ZoneDefinition = world.find_zone(StringName(world.realm_border.get(realm, &"")))
		if entry == null or capital == null or border == null:
			errors.append("%s: realm_entry, realm_capital or realm_border missing" % tag)
			continue
		if entry.type != ZoneDefinition.Type.PVE or capital.type != ZoneDefinition.Type.CAPITAL \
				or border.type != ZoneDefinition.Type.BORDER:
			errors.append("%s: entry, capital and border have the wrong types" % tag)
		var own: Array[ZoneDefinition] = []
		for zone: ZoneDefinition in world.zones:
			if zone.realm == realm:
				own.append(zone)
		# Connected from the entry zone, using only passes inside the realm.
		var reached: Dictionary = {entry.id: true}
		var queue: Array[ZoneDefinition] = [entry]
		while not queue.is_empty():
			var current: ZoneDefinition = queue.pop_back()
			for zone_pass: ZonePass in current.passes:
				var next: ZoneDefinition = world.find_zone(zone_pass.to_zone)
				if next != null and next.realm == realm and not reached.has(next.id):
					reached[next.id] = true
					queue.append(next)
		for zone: ZoneDefinition in own:
			if not reached.has(zone.id):
				errors.append("%s: '%s' is not reachable from '%s'" % [tag, zone.id, entry.id])
		# The levels of the PvE and border zones cover 1..cap without gaps and with short overlaps.
		var ladder: Array[ZoneDefinition] = []
		for zone: ZoneDefinition in own:
			if zone.type == ZoneDefinition.Type.PVE or zone.type == ZoneDefinition.Type.BORDER:
				ladder.append(zone)
		ladder.sort_custom(func(a: ZoneDefinition, b: ZoneDefinition) -> bool: return a.level_min < b.level_min)
		var covered_to: int = 0
		for zone: ZoneDefinition in ladder:
			if zone.level_min > covered_to + 1:
				errors.append("%s: levels %d-%d have no zone" % [tag, covered_to + 1, zone.level_min - 1])
			if covered_to - zone.level_min + 1 > MAX_LEVEL_OVERLAP:
				errors.append("%s: '%s' overlaps the previous band by more than %d levels" % [tag, zone.id, MAX_LEVEL_OVERLAP])
			covered_to = maxi(covered_to, zone.level_max)
			if zone != ladder[0] and not _has_lower_neighbour(zone, world):
				errors.append("%s: '%s' is not reachable from a lower band" % [tag, zone.id])
		if ladder.is_empty() or ladder[0].level_min != 1:
			errors.append("%s: the first band must start at level 1" % tag)
		if covered_to != world.level_cap:
			errors.append("%s: levels reach %d, the cap is %d" % [tag, covered_to, world.level_cap])
		if border.level_max != world.level_cap:
			errors.append("%s: the border must end at the cap" % tag)
		if not _has_hub(capital):
			errors.append("%s: the capital has no hub travel point" % tag)
		if not _has_hub(border):
			errors.append("%s: the border (Bastion) has no hub travel point" % tag)
		var gates: int = 0
		for zone_pass: ZonePass in border.passes:
			if zone_pass.kind == ZonePass.Kind.WALL_GATE:
				gates += 1
		if gates != 2:
			errors.append("%s: the border needs exactly two wall gates, found %d" % [tag, gates])


static func _has_lower_neighbour(zone: ZoneDefinition, world: WorldDefinition) -> bool:
	for zone_pass: ZonePass in zone.passes:
		var other: ZoneDefinition = world.find_zone(zone_pass.to_zone)
		if other != null and other.realm == zone.realm \
				and (other.type == ZoneDefinition.Type.CAPITAL or other.level_min < zone.level_min):
			return true
	return false


static func _has_hub(zone: ZoneDefinition) -> bool:
	for point: TravelPoint in zone.travel_points:
		if point.hub:
			return true
	return false


static func _check_dungeons(world: WorldDefinition, errors: PackedStringArray) -> void:
	var seen: Dictionary = {}
	for dungeon: DungeonDefinition in world.dungeons:
		var tag: String = "dungeon '%s'" % dungeon.id
		if seen.has(dungeon.id):
			errors.append("%s: duplicated id" % tag)
		seen[dungeon.id] = true
		if not String(dungeon.id).begins_with("dg_"):
			errors.append("%s: dungeon ids start with dg_" % tag)
		if dungeon.name_msgid.is_empty():
			errors.append("%s: no name_msgid" % tag)
		if dungeon.group_min < 1 or dungeon.group_max < dungeon.group_min:
			errors.append("%s: bad group size" % tag)
		var map: ZoneDefinition = world.find_zone(dungeon.zone_id)
		if map == null or map.type != ZoneDefinition.Type.DUNGEON:
			errors.append("%s: zone_id '%s' is not a DUNGEON zone" % [tag, dungeon.zone_id])
		if dungeon.entrances.size() != RealmCatalog.REALM_IDS.size():
			errors.append("%s: needs exactly one entrance per realm" % tag)
		for realm: StringName in RealmCatalog.REALM_IDS:
			var ref: String = str(dungeon.entrances.get(realm, ""))
			var parts: PackedStringArray = ref.split("/")
			var host: ZoneDefinition = world.find_zone(StringName(parts[0])) if parts.size() == 2 else null
			var entrance: ZonePass = host.find_pass(StringName(parts[1])) if host != null else null
			if entrance == null:
				errors.append("%s: entrance '%s' of %s does not exist" % [tag, ref, realm])
				continue
			if host.realm != realm or entrance.kind != ZonePass.Kind.DUNGEON_ENTRANCE \
					or entrance.to_zone != dungeon.zone_id:
				errors.append("%s: entrance '%s' is not a %s entrance to the dungeon" % [tag, ref, realm])
			if not host.dungeon_ids.has(dungeon.id):
				errors.append("%s: '%s' does not list the dungeon in dungeon_ids" % [tag, host.id])
			if dungeon.level_max < host.level_min or dungeon.level_min > host.level_max:
				errors.append("%s: levels %d-%d do not overlap those of '%s'" % [tag, dungeon.level_min, dungeon.level_max, host.id])


static func _check_fortresses(world: WorldDefinition, errors: PackedStringArray) -> void:
	var seen: Dictionary = {}
	for zone: ZoneDefinition in world.zones:
		for fort: StringName in zone.fortress_ids:
			if fort == &"" or seen.has(fort):
				errors.append("fortress id '%s' (zone '%s') is empty or repeated" % [fort, zone.id])
			seen[fort] = true


static func _check_travel(world: WorldDefinition, errors: PackedStringArray) -> void:
	var seen: Dictionary = {}
	for zone: ZoneDefinition in world.zones:
		for point: TravelPoint in zone.travel_points:
			if seen.has(point.id):
				errors.append("travel point '%s' is repeated" % point.id)
			seen[point.id] = true
			if not String(point.id).begins_with(String(zone.id) + "/"):
				errors.append("travel point '%s' must be named <zone>/<pole> of '%s'" % [point.id, zone.id])
