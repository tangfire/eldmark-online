extends TestCase
## The client side of interaction (UI-27): the "Press E" prompt in English and in Spanish, the channel bar, the refusal
## notices, the inscription window and a door that swings when the server says so. The detector is driven by hand
## ([method InteractionDetector.update_target], [method InteractionDetector.on_result]); the network is [test_interaction].

const SCENE: String = "res://scenes/tests/interaction_test.tscn"

var _world: Node3D
var _prompt: InteractionPrompt
var _window: InscriptionWindow
var _detector: InteractionDetector
var _host: Node


func before_each() -> void:
	_host = Node.new()
	tree.root.add_child(_host)
	_world = (load(SCENE) as PackedScene).instantiate() as Node3D
	_host.add_child(_world)
	_prompt = InteractionPrompt.new()
	_host.add_child(_prompt)
	_window = InscriptionWindow.new()
	_host.add_child(_window)
	_detector = InteractionDetector.new()
	_host.add_child(_detector)
	_detector.set_process(false)
	_detector.bind(_world, null, null, null, _prompt, _window)
	await wait_process_frames()


func after_each() -> void:
	if is_instance_valid(_host):
		_host.get_parent().remove_child(_host)
		_host.free()
	with_locale("en")
	await wait_process_frames()


func _chest_item() -> Interactable:
	return _detector.get_registry().by_key(Interactable.key_of(&"test_chest"))


# --- Prompt -----------------------------------------------------------------------------------------------------

func test_the_prompt_names_the_verb_and_the_object_in_english() -> void:
	with_locale("en")
	# In front of the chest, 2 m away, looking at it.
	_detector.update_target(Vector3(5.0, 1.2, 3.0), Vector3(0.0, -0.4, -1.0), false, false)
	assert_eq(_detector.get_target().id, &"test_chest")
	assert_true(_prompt.is_showing())
	assert_eq(_prompt.get_text(), "Open · Supply chest")
	assert_eq(_prompt.get_glyph().action, &"interact", "the glyph follows the interact binding")


func test_the_prompt_is_in_spanish_with_the_spanish_catalog() -> void:
	with_locale("es")
	_detector.update_target(Vector3(5.0, 1.2, 3.0), Vector3(0.0, -0.4, -1.0), false, false)
	assert_eq(_prompt.get_text(), "Abrir · Cofre de suministros")


func test_nothing_in_reach_or_a_knocked_down_ally_hides_the_prompt() -> void:
	_detector.update_target(Vector3(5.0, 1.2, 3.0), Vector3(0.0, -0.4, -1.0), false, false)
	assert_true(_prompt.is_showing())
	_detector.update_target(Vector3(5.0, 1.2, 3.0), Vector3(0.0, -0.4, -1.0), true, false)
	assert_false(_prompt.is_showing(), "the knocked-down ally has priority")
	_detector.update_target(Vector3(5.0, 1.2, 3.0), Vector3(0.0, -0.4, -1.0), false, true)
	assert_false(_prompt.is_showing(), "a window is open")
	_detector.update_target(Vector3(20.0, 1.2, 20.0), Vector3(0.0, 0.0, -1.0), false, false)
	assert_false(_prompt.is_showing(), "too far")
	assert_null(_detector.get_target())


# --- The server's answers -----------------------------------------------------------------------------------------

func test_a_read_inscription_opens_its_window() -> void:
	with_locale("en")
	var key: int = Interactable.key_of(&"test_inscription")
	_detector.on_result(key, InteractionRules.Result.OK, 0)
	assert_true(_window.is_open())
	assert_eq(_window.get_body_label().text, "Whoever opens the door should close it behind them.")
	assert_eq(_window.window_title, "Carved stone")
	_window.close()
	with_locale("es")
	_detector.on_result(key, InteractionRules.Result.OK, 0)
	assert_eq(_window.get_body_label().text, "Quien abra la puerta, que la cierre al pasar.")


func test_a_channel_shows_its_bar_and_a_cut_explains_itself() -> void:
	with_locale("en")
	var key: int = Interactable.key_of(&"test_chest")
	_detector.on_result(key, InteractionRules.Result.STARTED, 90)
	assert_true(_prompt.is_channeling())
	_prompt.set_channel_progress(0.5)
	assert_near(_prompt.get_channel_bar().value, 0.5, 0.001)
	_detector.on_result(key, InteractionRules.Result.CANCELED, 0)
	assert_false(_prompt.is_channeling())
	assert_true(_prompt.get_notice_label().visible)
	assert_eq(_prompt.get_notice_label().text, "Interrupted.")
	with_locale("es")
	_detector.on_result(key, InteractionRules.Result.OUT_OF_RANGE, 0)
	assert_eq(_prompt.get_notice_label().text, "Estás demasiado lejos.")


func test_every_refusal_has_a_text_in_both_languages() -> void:
	for code: int in [InteractionRules.Result.OUT_OF_RANGE, InteractionRules.Result.BUSY, InteractionRules.Result.IN_COMBAT,
			InteractionRules.Result.REQUIREMENT, InteractionRules.Result.DEPLETED, InteractionRules.Result.ALREADY_OPENED,
			InteractionRules.Result.NO_SIGHT, InteractionRules.Result.CANCELED, InteractionRules.Result.NO_ROOM,
			InteractionRules.Result.NOT_ALLOWED]:
		with_locale("en")
		var english: String = InteractionTexts.result(code)
		with_locale("es")
		var spanish: String = InteractionTexts.result(code)
		assert_false(english.is_empty(), "code %d in English" % code)
		assert_true(spanish != english, "code %d is translated" % code)


func test_an_opened_chest_stops_offering_itself_and_its_lid_lifts() -> void:
	var key: int = Interactable.key_of(&"test_chest")
	_detector.on_result(key, InteractionRules.Result.OK, 0)
	var node: InteractableNode = _chest_item().source as InteractableNode
	assert_true(node.is_shown_opened())
	_detector.update_target(Vector3(5.0, 1.2, 3.0), Vector3(0.0, -0.4, -1.0), false, false)
	assert_null(_detector.get_target(), "it is personal and already taken")


func test_a_door_swings_and_its_prompt_turns_to_close() -> void:
	with_locale("en")
	var door: Interactable = _detector.get_registry().by_key(Interactable.key_of(&"test_door"))
	var door_node: InteractableNode = door.source as InteractableNode
	_detector.update_target(Vector3(0.0, 1.2, -1.0), Vector3(0.0, 0.0, -1.0), false, false)
	assert_eq(_prompt.get_text(), "Open · Wooden door")
	_detector.on_state(door.index, Interactable.STATE_OPEN)
	assert_eq(door_node.get_leaf().collision_layer, 0, "the client's collision follows, so its prediction agrees")
	_detector.update_target(Vector3(0.0, 1.2, -1.0), Vector3(0.0, 0.0, -1.0), false, false)
	assert_eq(_prompt.get_text(), "Close · Wooden door")
	_detector.on_state(door.index, Interactable.STATE_DEFAULT)
	assert_eq(door_node.get_leaf().collision_layer, PlayerCharacter.WORLD_COLLISION_LAYER)
