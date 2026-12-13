extends TestCase
## The dialogue window on the client (UI-28, MUN-18): it draws the node the server named, only with the options of the mask,
## answers by click or number key (the n-th option on screen), tells the server when the player leaves and not when the server
## ended it, and speaks Spanish when asked to.

var _host: Node
var _window: DialogueWindow
var _definition: DialogueDefinition
var _chosen: Array[Array] = []
var _dismissed: Array[int] = []


func before_each() -> void:
	DialogueCatalog.reset()
	_definition = load("res://data/dialogues/vado_gris_vardheim_quartermaster.tres") as DialogueDefinition
	assert_eq(DialogueCatalog.by_id(&"vado_gris_vardheim_quartermaster"), _definition, "the catalog loads it from the data folder")
	_host = Node.new()
	tree.root.add_child(_host)
	_window = DialogueWindow.new()
	_host.add_child(_window)
	_window.option_chosen.connect(func(session: int, option: int) -> void: _chosen.append([session, option]))
	_window.dismissed.connect(func(session: int) -> void: _dismissed.append(session))
	await wait_process_frames()


func after_each() -> void:
	DialogueCatalog.reset()
	_chosen.clear()
	_dismissed.clear()
	if is_instance_valid(_host):
		_host.get_parent().remove_child(_host)
		_host.free()
	await wait_process_frames()


func _press(keycode: Key) -> void:
	var event := InputEventKey.new()
	event.keycode = keycode
	event.pressed = true
	_window._input(event)


func test_it_draws_the_line_and_only_the_offered_options() -> void:
	# "welcome_back": five options, the fourth (level 10) hidden.
	var index: int = _definition.index_of(&"welcome_back")
	_window.on_shown(5, _definition.get_key(), index, 0b10111, 0)
	assert_true(_window.is_open())
	assert_eq(_window.window_title, "Quartermaster Eira")
	assert_true(_window.get_line_label().text.begins_with("Back again, "), _window.get_line_label().text)
	var buttons: Array[Button] = _window.get_option_buttons()
	assert_eq(buttons.size(), 4)
	assert_eq(buttons[0].text, "1.  Tell me about the ford.")
	assert_eq(buttons[3].text, "4.  Nothing, quartermaster.", "numbers follow what is on screen")


func test_a_number_key_answers_the_option_on_that_row_and_a_click_too() -> void:
	var index: int = _definition.index_of(&"welcome_back")
	_window.on_shown(5, _definition.get_key(), index, 0b10111, 0)
	_press(KEY_4)
	assert_eq(_chosen, [[5, 4]] as Array[Array], "the fourth row is option 4 of the node")
	_press(KEY_5)
	assert_eq(_chosen.size(), 1, "there is no fifth row")
	_window.get_option_buttons()[0].pressed.emit()
	assert_eq(_chosen[1], [5, 0])


func test_leaving_tells_the_server_but_being_closed_by_it_does_not() -> void:
	_window.on_shown(9, _definition.get_key(), 0, 0b11, 0)
	_window.close()
	assert_eq(_dismissed, [9] as Array[int])
	_window.on_shown(10, _definition.get_key(), 0, 0b11, 0)
	_window.on_closed_by_server(3)
	assert_true(_window.is_open(), "another session's close is ignored")
	_window.on_closed_by_server(10)
	assert_false(_window.is_open())
	assert_eq(_dismissed, [9] as Array[int], "the server's own close is not echoed back")


func test_a_node_the_client_does_not_know_is_ignored() -> void:
	_window.on_shown(1, 12345, 0, 1, 0)
	assert_false(_window.is_open())
	_window.on_shown(1, _definition.get_key(), 99, 1, 0)
	assert_false(_window.is_open(), "a node index beyond the dialogue")


func test_it_speaks_spanish_and_fills_the_name() -> void:
	with_locale("es")
	_window.bind(null, null, func() -> String: return "Runa")
	_window.on_shown(2, _definition.get_key(), _definition.index_of(&"welcome_back"), 0b1, 0)
	assert_eq(_window.window_title, "Intendente Eira")
	assert_eq(_window.get_line_label().text.left(15), "Otra vez por aq")
	assert_true(_window.get_line_label().text.contains("Runa"))
	assert_eq(_window.get_option_buttons()[0].text, "1.  Háblame del vado.")
