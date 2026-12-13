extends TestCase
## WeaponVisualDefinition (ART-65, docs/art.md section 6.2): the props in the character's hands come from
## data/visual/weapons/<weapon>.tres, and the data says what the constants of [WeaponProps] always said, so
## the sword and bow strips do not change.


func before_each() -> void:
	WeaponVisualDefinition.clear_cache()


func after_each() -> void:
	WeaponVisualDefinition.clear_cache()


func test_every_player_weapon_has_a_visual_definition() -> void:
	for weapon: WeaponTicks in CombatCatalog.tables().weapons:
		if String(weapon.name).begins_with(CombatCatalog.NPC_PREFIX):
			continue
		assert_true(WeaponVisualDefinition.has_definition(weapon.name),
				"%s has data/visual/weapons/%s.tres" % [weapon.name, weapon.name])
		var definition: WeaponVisualDefinition = WeaponVisualDefinition.for_weapon(weapon.name)
		assert_not_null(definition)
		assert_eq(definition.weapon_id, weapon.name, "the definition names its weapon")


func test_a_weapon_without_data_falls_back_to_the_sword_and_shield() -> void:
	var definition: WeaponVisualDefinition = WeaponVisualDefinition.for_weapon(&"npc_guard")
	assert_not_null(definition)
	assert_eq(definition.weapon_id, WeaponVisualDefinition.FALLBACK)
	assert_false(WeaponVisualDefinition.has_definition(&"npc_guard"))


func test_the_sword_data_matches_the_grip_constants_and_the_models() -> void:
	var definition: WeaponVisualDefinition = WeaponVisualDefinition.for_weapon(&"sword_shield")
	assert_eq(definition.main_hand_prop, WeaponVisualDefinition.PROP_SWORD)
	assert_eq(definition.off_hand_prop, WeaponVisualDefinition.PROP_SHIELD)
	assert_vec_near(definition.grip_rotation_deg, WeaponProps.SWORD_GRIP_ROTATION_DEG, 0.0001, "grip rotation")
	assert_vec_near(definition.grip_offset, WeaponProps.SWORD_GRIP_OFFSET, 0.0001, "grip offset")
	assert_near(definition.roll_deg, WeaponProps.SWORD_ROLL_DEG, 0.0001, "roll")
	assert_eq(definition.models.size(), SwordModel.MODELS.size(), "one model per variant")
	for variant: StringName in SwordModel.MODELS:
		assert_eq(definition.model_path(variant), SwordModel.MODELS[variant], "model of %s" % variant)
	assert_eq(definition.model_path(&"nope"), SwordModel.MODELS[SwordModel.BASE], "unknown variant: the base one")
	assert_eq(definition.trail_base_marker, SwordModel.TRAIL_BASE_NAME)
	assert_eq(definition.trail_tip_marker, SwordModel.TRAIL_TIP_NAME)
	assert_eq(definition.lod0_name, SwordModel.LOD0_NAME)
	assert_eq(definition.lod1_name, SwordModel.LOD1_NAME)
	assert_near(definition.lod_distance_m, SwordModel.LOD_DISTANCE, 0.0001)
	assert_near(definition.lod_margin_m, SwordModel.LOD_MARGIN, 0.0001)


func test_the_hand_sword_takes_its_grip_from_the_data() -> void:
	var definition: WeaponVisualDefinition = WeaponVisualDefinition.for_weapon(&"sword_shield")
	var original: Vector3 = definition.grip_offset
	definition.grip_offset = Vector3(0.0, 0.2, 0.0)
	var skeleton := Skeleton3D.new()
	skeleton.add_bone("RightHand")
	skeleton.add_bone("LeftHand")
	tree.root.add_child(skeleton)
	WeaponProps.install(skeleton)
	var root: Node3D = skeleton.get_node("%s/%s" % [WeaponProps.SWORD_ATTACHMENT,
			WeaponProps.SWORD_MODEL_NODE]) as Node3D
	assert_vec_near(root.position, Vector3(0.0, 0.2, 0.0), 0.0001, "the offset comes from the resource")
	definition.grip_offset = original
	skeleton.queue_free()


func test_the_hand_sockets_come_from_the_data() -> void:
	var definition: WeaponVisualDefinition = WeaponVisualDefinition.for_weapon(&"sword_shield")
	assert_eq(definition.main_hand_socket, WeaponProps.SWORD_BONE, "the right hand by default")
	assert_eq(definition.off_hand_socket, WeaponProps.SHIELD_BONE, "the left hand by default")
	definition.main_hand_socket = &"HandR"
	definition.off_hand_socket = &"HandL"
	var skeleton := Skeleton3D.new()
	skeleton.add_bone("HandR")
	skeleton.add_bone("HandL")
	tree.root.add_child(skeleton)
	WeaponProps.install(skeleton)
	var sword := skeleton.get_node(NodePath(WeaponProps.SWORD_ATTACHMENT)) as BoneAttachment3D
	var shield := skeleton.get_node(NodePath(WeaponProps.SHIELD_ATTACHMENT)) as BoneAttachment3D
	assert_eq(sword.bone_name, "HandR", "the sword hangs from the socket the data names")
	assert_eq(shield.bone_name, "HandL", "and the shield from the other one")
	skeleton.queue_free()


func test_show_weapon_follows_the_hand_props_of_the_data() -> void:
	var skeleton := Skeleton3D.new()
	skeleton.add_bone("RightHand")
	skeleton.add_bone("LeftHand")
	tree.root.add_child(skeleton)
	WeaponProps.install(skeleton)
	var sword: Node3D = skeleton.get_node(NodePath(WeaponProps.SWORD_ATTACHMENT)) as Node3D
	var left: Node3D = skeleton.get_node(NodePath(WeaponProps.SHIELD_ATTACHMENT)) as Node3D
	var shield: Node3D = left.get_node(NodePath(WeaponProps.SHIELD_MESH)) as Node3D
	assert_true(WeaponProps.show_weapon(skeleton, CombatCatalog.weapon_id(&"bow")), "the bow is carried")
	assert_false(sword.visible, "no sword with the bow")
	assert_false(shield.visible, "no shield with the bow")
	assert_not_null(left.get_node_or_null(NodePath(WeaponProps.BOW_MESH)), "the bow node exists")
	assert_false(WeaponProps.show_weapon(skeleton, CombatCatalog.weapon_id(&"sword_shield")), "not the bow")
	assert_true(sword.visible and shield.visible, "sword and shield again")
	assert_false(WeaponProps.show_weapon(skeleton, CombatCatalog.weapon_id(&"npc_guard")), "NPC weapons: sword and shield")
	assert_true(sword.visible and shield.visible, "NPC with the sword and shield")
	skeleton.queue_free()
