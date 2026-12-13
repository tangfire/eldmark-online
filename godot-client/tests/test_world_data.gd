extends TestCase
## Tests for the world data (MUN-13): [ZoneDefinition], [WorldDefinition], [ZoneCatalog] and the
## validator A of docs/world.md section 8.6 ([WorldGraph]). The real data must be valid; broken
## copies must be caught, one rule at a time.

const ZONES_DIR: String = "res://data/zones"
const DUNGEONS_DIR: String = "res://data/dungeons"
const REALM_ZONES: Dictionary = {
	&"vardheim": [&"isenholm", &"hondal", &"skarven", &"grimfell", &"hrimvald", &"wolf_march"],
	&"solmarch": [&"valcorin", &"amber_fields", &"lirien_forest", &"morvel_marsh", &"vaucelle_heights", &"penitent_plains"],
	&"askarra": [&"kassar", &"thal_oasis", &"ruhn_canyons", &"ash_waste", &"qesh_flats", &"ossar_forges"],
}


## A private copy of the world data, so a test can break it without touching the cached one.
func _fresh_world() -> WorldDefinition:
	return ResourceLoader.load(ZoneCatalog.PATH, "", ResourceLoader.CACHE_MODE_IGNORE_DEEP) as WorldDefinition


func _errors_of(world: WorldDefinition) -> String:
	return "\n".join(WorldGraph.validate(world))


func test_the_world_data_is_valid() -> void:
	var errors: PackedStringArray = WorldGraph.validate(ZoneCatalog.world())
	assert_eq(errors.size(), 0, "validator A finds no problem: %s" % "; ".join(errors))


func test_the_level_cap_matches_the_curve_once_it_is_sixty() -> void:
	# PRG-46 raises LevelCurve to 60; until then the data already carries the design's cap.
	assert_eq(ZoneCatalog.world().level_cap, 60, "the world is built for the level 60 cap")
	if LevelCurve.shared().level_cap == ZoneCatalog.world().level_cap:
		assert_eq(WorldGraph.validate(ZoneCatalog.world(), LevelCurve.shared().level_cap).size(), 0,
				"the cap of the world equals the curve's")
	else:
		var errors: PackedStringArray = WorldGraph.validate(ZoneCatalog.world(), LevelCurve.shared().level_cap)
		assert_eq(errors.size(), 1, "a different curve cap is the only complaint (PRG-46 pending)")


func test_the_world_lists_the_26_maps_and_the_test_zone() -> void:
	var world: WorldDefinition = ZoneCatalog.world()
	assert_eq(world.zones.size(), 27, "26 maps plus the test world")
	assert_eq(world.dungeons.size(), 6, "six dungeons")
	var counts: Dictionary = {}
	for zone: ZoneDefinition in world.zones:
		counts[zone.type] = int(counts.get(zone.type, 0)) + 1
	assert_eq(counts[ZoneDefinition.Type.CAPITAL], 3, "three capitals")
	assert_eq(counts[ZoneDefinition.Type.PVE], 12, "four PvE zones per realm")
	assert_eq(counts[ZoneDefinition.Type.BORDER], 3, "three borders")
	assert_eq(counts[ZoneDefinition.Type.DUNGEON], 6, "six dungeon maps")
	assert_eq(counts[ZoneDefinition.Type.WARZONE], 1, "Eldrun")
	assert_eq(counts[ZoneDefinition.Type.SKIRMISH], 1, "the Vado Gris")
	assert_eq(counts[ZoneDefinition.Type.TEST], 1, "the test world")
	for realm: StringName in REALM_ZONES:
		for zone_id: StringName in REALM_ZONES[realm]:
			var zone: ZoneDefinition = ZoneCatalog.zone(zone_id)
			if assert_not_null(zone, "%s is in the world" % zone_id):
				assert_eq(zone.realm, realm, "%s belongs to %s" % [zone_id, realm])


func test_every_tres_file_is_in_the_world() -> void:
	var listed: Dictionary = {}
	for zone: ZoneDefinition in ZoneCatalog.world().zones:
		listed[zone.resource_path] = true
	var files: PackedStringArray = DirAccess.get_files_at(ZONES_DIR)
	assert_eq(files.size(), 27, "27 zone files")
	for file: String in files:
		if file.ends_with(".tres"):
			assert_true(listed.has("%s/%s" % [ZONES_DIR, file]), "%s is listed in world.tres" % file)
	var dungeons: Dictionary = {}
	for dungeon: DungeonDefinition in ZoneCatalog.world().dungeons:
		dungeons[dungeon.resource_path] = true
	for file: String in DirAccess.get_files_at(DUNGEONS_DIR):
		if file.ends_with(".tres"):
			assert_true(dungeons.has("%s/%s" % [DUNGEONS_DIR, file]), "%s is listed in world.tres" % file)


func test_the_catalog_serves_what_zones_used_to_hold() -> void:
	assert_true(ZoneCatalog.has_zone(&"hondal"), "Hondal is in the world")
	assert_false(ZoneCatalog.has_scene(&"hondal"), "but it has no scene to run yet")
	assert_false(Zones.has_zone(&"hondal"), "so Zones does not register it")
	assert_eq(Zones.get_zone_ids(), [&"test_world", &"vado_gris"] as Array[StringName], "the runnable zones")
	assert_eq(ZoneCatalog.scene_path(&"vado_gris"), "res://scenes/world/zones/vado_gris/vado_gris.tscn", "scene")
	assert_eq(ZoneCatalog.max_players(&"vado_gris"), 40, "Vado Gris capacity")
	assert_eq(ZoneCatalog.max_players(&"test_world"), 0, "the test world has none of its own")
	assert_eq(ZoneCatalog.admitted_realms(&"vado_gris"), [&"vardheim", &"solmarch"] as Array[StringName], "Vado Gris")
	assert_eq(ZoneCatalog.admitted_realms(&"hondal"), [&"vardheim"] as Array[StringName], "a realm zone admits its realm")
	assert_eq(ZoneCatalog.admitted_realms(&"eldrun").size(), 3, "Eldrun admits all three")
	assert_eq(ZoneCatalog.admitted_realms(&"atlantis").size(), 0, "an unknown zone admits nobody")
	assert_eq(ZoneCatalog.entry_zone(&"vardheim"), &"hondal", "zone 1 of Vardheim is where it starts")
	assert_eq(ZoneCatalog.pvp_mode(&"eldrun"), Zones.PvpMode.RVR, "Eldrun is RvR")
	assert_eq(ZoneCatalog.pvp_mode(&"hondal"), Zones.PvpMode.SAFE, "Hondal is safe")


func test_hondal_matches_its_sheet() -> void:
	var hondal: ZoneDefinition = ZoneCatalog.zone(&"hondal")
	assert_eq(hondal.type, ZoneDefinition.Type.PVE, "PvE")
	assert_eq([hondal.level_min, hondal.level_max], [1, 10], "levels 1-10")
	assert_eq(hondal.playable_size_m, Vector2(1500, 1500), "1.5 km")
	assert_eq(hondal.terrain_size_m, Vector2i(2048, 2048), "8 x 8 regions")
	assert_eq(hondal.max_players_per_channel, 48, "48 per channel")
	assert_eq(hondal.arrivals[0], "from_isenholm", "the default arrival comes from the capital")
	var provisional: ZonePass = hondal.find_pass(&"hondal_pass_border")
	if assert_not_null(provisional, "the provisional pass exists"):
		assert_eq(provisional.kind, ZonePass.Kind.WALL_GATE, "a wall gate")
		assert_eq(provisional.to_zone, &"vado_gris", "to the Vado Gris")
		assert_eq(provisional.to_arrival, &"vardheim_camp", "the Vardheim camp")
		assert_eq(provisional.min_level, 10, "from level 10")
	assert_eq(hondal.travel_points.size(), 2, "Granvik and Mill Crossing")
	assert_true(hondal.travel_points[0].hub and hondal.travel_points[0].known_from_start, "Granvik is the known hub")


func test_dungeons_have_one_entrance_per_realm() -> void:
	for dungeon: DungeonDefinition in ZoneCatalog.world().dungeons:
		assert_eq(dungeon.entrances.size(), 3, "%s: three entrances" % dungeon.id)
		var map: ZoneDefinition = ZoneCatalog.zone(dungeon.zone_id)
		assert_eq(map.passes.size(), 3, "%s: three exits" % dungeon.id)
		assert_true(map.instanced, "%s is instanced" % dungeon.id)


func test_every_gate_leads_to_eldrun_and_back() -> void:
	var eldrun: ZoneDefinition = ZoneCatalog.zone(&"eldrun")
	assert_eq(eldrun.passes.size(), 6, "two gates per realm")
	assert_eq(eldrun.max_channels, 1, "Eldrun has no channels")
	for zone_pass: ZonePass in eldrun.passes:
		assert_eq(zone_pass.kind, ZonePass.Kind.WALL_GATE, "%s is a wall gate" % zone_pass.id)
		assert_true(zone_pass.min_level > 0, "%s has a minimum level" % zone_pass.id)


func test_a_level_gap_is_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"skarven").level_min = 14
	assert_true(_errors_of(world).contains("levels 11-13 have no zone"), "a gap between the bands is reported")


func test_a_long_overlap_is_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"grimfell").level_min = 14
	assert_true(_errors_of(world).contains("overlaps the previous band"), "an overlap above 3 levels is reported")


func test_a_one_way_pass_is_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	var skarven: ZoneDefinition = world.find_zone(&"skarven")
	var kept: Array[ZonePass] = []
	for zone_pass: ZonePass in skarven.passes:
		if zone_pass.to_zone != &"isenholm":
			kept.append(zone_pass)
	skarven.passes = kept
	assert_true(_errors_of(world).contains("has no pass back to 'isenholm'"), "a missing return is reported")


func test_an_unknown_arrival_is_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"hondal").passes[0].to_arrival = &"nowhere"
	assert_true(_errors_of(world).contains("has no arrival 'nowhere'"), "an arrival that does not exist is reported")


func test_realms_cannot_touch() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"hondal").passes[0].to_zone = &"valcorin"
	assert_true(_errors_of(world).contains("crosses from realm vardheim to realm solmarch"),
			"a pass between realms is reported")


func test_a_road_to_the_war_zone_is_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"hondal").find_pass(&"hondal_pass_border").kind = ZonePass.Kind.ROAD
	assert_true(_errors_of(world).contains("only a wall gate leads to or from war zones"),
			"only wall gates reach Eldrun and the Vado Gris")


func test_a_wall_gate_needs_its_minimum_level() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"wolf_march").find_pass(&"wolf_march_wolf_gate").min_level = 0
	assert_true(_errors_of(world).contains("a wall gate needs a min_level"), "a gate without a level is reported")


func test_more_than_255_arrivals_are_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	var arrivals: PackedStringArray = world.find_zone(&"hondal").arrivals
	for i: int in 256:
		arrivals.append("extra_%d" % i)
	world.find_zone(&"hondal").arrivals = arrivals
	assert_true(_errors_of(world).contains("at most 255"), "too many arrivals are reported")


func test_a_repeated_fortress_id_is_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	var forts: Array[StringName] = [&"vado_gris_fort"]
	world.find_zone(&"eldrun").fortress_ids = forts
	assert_true(_errors_of(world).contains("fortress id 'vado_gris_fort'"), "a repeated fortress id is reported")


func test_a_dungeon_without_an_entrance_is_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	world.dungeons[0].entrances.erase(&"askarra")
	assert_true(_errors_of(world).contains("needs exactly one entrance per realm"), "a missing entrance is reported")


func test_a_bad_id_and_a_duplicate_are_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"hondal").id = &"Hondal Valley"
	assert_true(_errors_of(world).contains("the id must match"), "an id outside [a-z0-9_] is reported")
	world = _fresh_world()
	world.find_zone(&"skarven").id = &"hondal"
	assert_true(_errors_of(world).contains("duplicated id"), "a duplicated id is reported")


func test_a_missing_scene_and_a_missing_budget_are_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"hondal").gameplay_scene = "res://scenes/world/zones/hondal/hondal.tscn"
	world.find_zone(&"hondal").budget = null
	var errors: String = _errors_of(world)
	assert_true(errors.contains("gameplay_scene"), "a scene that does not exist is reported")
	assert_true(errors.contains("no budget"), "a zone without budget is reported")


func test_a_capital_without_a_hub_is_caught() -> void:
	var world: WorldDefinition = _fresh_world()
	world.find_zone(&"kassar").travel_points.clear()
	assert_true(_errors_of(world).contains("the capital has no hub travel point"), "a capital needs a hub pole")
