extends TestCase
## Tests of the NPC visual catalog and the bestiary gallery (ART-77, ART-78; docs/npcs.md section 9): every variant that
## scales with level has a look, creatures with a model get it driven by their body and the others their provisional
## quadruped, humanoids their profile, the remote world installs them, and the gallery stages every tier 1 variant with
## its plate and its name in English and in Spanish.

var _nodes: Array[Node] = []


func after_each() -> void:
	for node: Node in _nodes:
		if is_instance_valid(node):
			node.get_parent().remove_child(node)
			node.queue_free()
	_nodes.clear()


func _spawn(net_id: int, definition_id: StringName) -> NetMessages.EntitySpawn:
	var spawn := NetMessages.EntitySpawn.new()
	spawn.net_id = net_id
	spawn.kind = NetProtocol.EntityKind.NPC
	spawn.spawn_tick = 1
	spawn.npc_def_id = NpcCatalog.number_of(definition_id)
	spawn.npc_level = 3
	spawn.display_name = String(definition_id)
	var state := PlayerState.new()
	state.grounded = true
	spawn.state = state
	return spawn


func test_every_variant_that_scales_has_a_known_look() -> void:
	var missing: PackedStringArray = PackedStringArray()
	for id: StringName in NpcCatalog.ids():
		var definition: NpcDefinition = NpcCatalog.get_definition(id)
		if not definition.scales_with_level:
			assert_null(NpcVisualCatalog.spec_for(definition), "%s keeps the look of its weapon" % id)
			continue
		if NpcVisualCatalog.spec_for(definition) == null:
			missing.append(String(id))
	assert_eq(missing, PackedStringArray(), "variants without a catalog look")


func test_creatures_and_humanoids_are_told_apart() -> void:
	var wolf: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"wolf"))
	var boar: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"boar"))
	var deer: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"deer"))
	var brute: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"bandit_brute"))
	assert_true(wolf.is_creature() and boar.is_creature() and deer.is_creature(), "wolf, boar and deer are creatures")
	assert_true(deer.large and not wolf.large, "the deer is a large creature and the wolf a small one")
	assert_false(brute.is_creature(), "the brute is a humanoid")
	assert_not_null(brute.profile, "the humanoid carries a profile")


func test_the_rank_adds_size() -> void:
	var normal: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"wolf"))
	var alpha: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"wolf_alpha"))
	var chief: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"bandit_chief"))
	var swordsman: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"bandit_swordsman"))
	assert_true(alpha.scale > normal.scale, "the alpha is bigger than the wolf")
	assert_true(chief.scale > swordsman.scale, "the chief is taller than the swordsman")
	assert_near(chief.profile.scale, chief.scale, 0.0001, "the profile of a humanoid carries the size")


func test_a_creature_marker_has_four_legs_that_swing_with_the_speed() -> void:
	var body: PlayerCharacter = load("res://scenes/characters/player_character.tscn").instantiate() as PlayerCharacter
	tree.root.add_child(body)
	_nodes.append(body)
	var spec: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"boar"))
	var marker: Node3D = NpcVisualCatalog.install(body, spec)
	if not assert_true(marker is CreatureMarker, "a creature without a model gets its marker"):
		return
	assert_eq((marker as CreatureMarker).get_legs().size(), 4)
	assert_eq(body.get_node(^"Visual").get_child_count(), 1, "the placeholder capsule is gone")
	body.velocity = Vector3(5.0, 0.0, 0.0)
	await wait_process_frames()
	await wait_process_frames()
	var swung: bool = false
	for leg: Node3D in (marker as CreatureMarker).get_legs():
		swung = swung or absf(leg.rotation.x) > 0.01
	assert_true(swung, "the legs swing while it moves")
	body.velocity = Vector3.ZERO
	await wait_process_frames()
	for leg: Node3D in (marker as CreatureMarker).get_legs():
		assert_near(leg.rotation.x, 0.0, 0.0001, "the legs rest when it stops")


## A creature with a model (ART-78) is drawn by it, scaled to the footprint of the marker it replaces, and the driver
## plays the gait of its speed and its death.
func test_a_creature_with_a_model_plays_its_gaits_and_its_death() -> void:
	var body: PlayerCharacter = load("res://scenes/characters/player_character.tscn").instantiate() as PlayerCharacter
	tree.root.add_child(body)
	_nodes.append(body)
	var spec: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"wolf"))
	assert_eq(spec.scene_path, "res://scenes/creatures/wolf_visual.tscn", "the wolf has a model")
	var driver: Node3D = NpcVisualCatalog.install(body, spec)
	if not assert_true(driver is CreatureVisualDriver, "and gets its driver"):
		return
	var visual: CreatureVisual = (driver as CreatureVisualDriver).get_visual()
	if not assert_not_null(visual, "the driver carries the model"):
		return
	assert_eq(visual.variant, &"gray", "with the fur of the wolf")
	assert_near(visual.scale.x, spec.scale * spec.scene_scale, 0.0001, "scaled to the footprint of the marker")
	assert_true(visual.has_clip(&"Run") and visual.has_clip(&"Death"), "the model has its clips")
	assert_eq(body.get_node(^"Visual").get_child_count(), 1, "the placeholder capsule is gone")
	body.velocity = Vector3(5.0, 0.0, 0.0)
	await wait_process_frames(2)
	assert_eq(visual.current_clip(), &"Run", "it runs at 5 m/s")
	body.velocity = Vector3.ZERO
	await wait_process_frames(2)
	assert_eq(visual.current_clip(), &"Idle", "and stands still")
	body.combat.action = CombatState.Action.DEAD
	await wait_process_frames(2)
	assert_eq(visual.current_clip(), &"Death", "and plays its death")
	# The alpha is the same model, bigger and with another fur.
	var alpha: NpcVisualCatalog.Spec = NpcVisualCatalog.spec_for(NpcCatalog.get_definition(&"wolf_alpha"))
	assert_eq(alpha.scene_path, spec.scene_path, "the alpha uses the same model")
	assert_eq(alpha.variant, &"ash", "with another fur")
	assert_true(alpha.scale * alpha.scene_scale > spec.scale * spec.scene_scale, "and it is bigger")


func test_the_remote_world_gives_each_npc_its_look() -> void:
	var remote_world := RemoteWorld.new()
	remote_world.install_visuals = true
	remote_world.setup(InterpolationClock.new())
	tree.root.add_child(remote_world)
	_nodes.append(remote_world)
	remote_world.on_spawn(_spawn(31, &"wolf"))
	remote_world.on_spawn(_spawn(32, &"bandit_brute"))
	remote_world.on_spawn(_spawn(33, &"hollow"))
	remote_world.on_spawn(_spawn(34, &"boar"))
	var wolf: PlayerCharacter = remote_world.get_view(31).get_body()
	var brute: PlayerCharacter = remote_world.get_view(32).get_body()
	var hollow: PlayerCharacter = remote_world.get_view(33).get_body()
	var boar: PlayerCharacter = remote_world.get_view(34).get_body()
	assert_not_null(wolf.get_node_or_null(^"Visual/CreatureVisualDriver/CreatureVisual"), "the wolf is drawn by its model")
	assert_null(wolf.get_node_or_null(^"Visual/HumanoidVisual"), "and not as a human")
	assert_not_null(boar.get_node_or_null(^"Visual/CreatureMarker"), "the boar, without a model, by its marker")
	var visual: HumanoidVisual = brute.get_node_or_null(^"Visual/HumanoidVisual") as HumanoidVisual
	if assert_not_null(visual, "the brute is a humanoid"):
		assert_eq(visual.profile_override.id, &"bandit_brute", "with the profile of its variant")
	var hollow_visual: HumanoidVisual = hollow.get_node_or_null(^"Visual/HumanoidVisual") as HumanoidVisual
	if assert_not_null(hollow_visual, "the Vado Gris hollow is a humanoid"):
		assert_null(hollow_visual.profile_override, "without a catalog profile: its weapon decides")


func test_the_gallery_stages_every_tier_one_variant_with_its_plate_and_both_names() -> void:
	var language_before: String = L10n.forced()
	var gallery: Node3D = (load("res://scenes/tests/bestiary_gallery.tscn") as PackedScene).instantiate() as Node3D
	tree.root.add_child(gallery)
	_nodes.append(gallery)
	var expected: Array[NpcDefinition] = BestiaryGallery.variants_of_tier(1)
	assert_eq(expected.size(), 24, "the 24 tier 1 variants")
	assert_eq(gallery.entries.size(), expected.size(), "all of them are on the stage")
	assert_eq(gallery.get_rows(), [&"creatures", &"bandits", &"forsworn", &"hollow"] as Array[StringName], "one row per family group")
	for entry: BestiaryGallery.Entry in gallery.entries:
		var id: String = String(entry.definition.id)
		assert_not_null(entry.look, "%s has a body" % id)
		assert_not_null(entry.plate, "%s has a plate" % id)
		assert_false(entry.name_en.is_empty() or entry.name_es.is_empty(), "%s has a name in both languages" % id)
		assert_ne_text(entry.name_en, entry.name_es, "%s is translated into Spanish" % id)
		assert_true(entry.caption.text.contains(entry.name_en) and entry.caption.text.contains(entry.name_es),
				"%s shows both names" % id)
	assert_eq(L10n.forced(), language_before, "the gallery leaves the language as it was")


func assert_ne_text(actual: String, unwanted: String, message: String = "") -> bool:
	return assert_true(actual != unwanted, "%s (both are '%s')" % [message, actual])
