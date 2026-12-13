class_name DialogueWindow
extends UIWindow
## The window where an NPC talks (UI-28, MUN-18, docs/npcs.md section 6): the speaker's name as the title, the line, and one
## button per option the server offered. A click or the keys 1-6 answer; Esc or the close button leave. It sits low on the
## screen so the NPC stays in view.
## [br][br]
## It is driven by the server: DIALOGUE_SHOW carries the dialogue key, a node index and the mask of the visible options, and
## the window reads the node from its own copy of the dialogue ([DialogueCatalog]). It stores ids, not strings, and builds its
## text when it is shown, so it follows a language change while it is open.
## [br][br]
## Client only.

const TEXT_WIDTH: float = 560.0
## Distance (px) from the bottom of the screen to the bottom of the window.
const BOTTOM_MARGIN: float = 110.0

## The player chose an option of a session (the controller sends it).
signal option_chosen(session: int, option: int)
## The player closed the window with Esc or the button (the controller tells the server).
signal dismissed(session: int)

var _client: NetClient = null
var _registry: InteractableRegistry = null
var _player_name: Callable = Callable()
var _session: int = 0
var _definition: DialogueDefinition = null
var _node_index: int = -1
var _mask: int = 0
var _speaker: StringName = &""
var _line: Label = null
var _options: VBoxContainer = null
var _hint: Label = null
var _server_closing: bool = false
# The option indexes on screen, in order: the number key n answers _shown[n - 1].
var _shown: Array[int] = []


func _init() -> void:
	super._init()
	name = "DialogueWindow"
	centered = false
	_line = Label.new()
	_line.name = "Line"
	_line.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	_line.custom_minimum_size = Vector2(TEXT_WIDTH, 0.0)
	get_content().add_child(_line)
	_options = VBoxContainer.new()
	_options.name = "Options"
	_options.add_theme_constant_override(&"separation", 6)
	get_content().add_child(_options)
	_hint = Label.new()
	_hint.name = "Hint"
	_hint.add_theme_color_override(&"font_color", Color(0.7, 0.7, 0.7))
	get_content().add_child(_hint)
	closed.connect(_on_closed)


func _ready() -> void:
	grow_horizontal = Control.GROW_DIRECTION_BOTH
	grow_vertical = Control.GROW_DIRECTION_BEGIN
	set_anchors_and_offsets_preset(Control.PRESET_CENTER_BOTTOM, Control.PRESET_MODE_MINSIZE)
	offset_top = -BOTTOM_MARGIN
	offset_bottom = -BOTTOM_MARGIN


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and _line != null and _definition != null:
		_fill()


func _input(event: InputEvent) -> void:
	super._input(event)
	if not is_open() or not (event is InputEventKey) or not event.pressed or event.echo:
		return
	var number: int = (event as InputEventKey).keycode - KEY_1
	if number >= 0 and number < _shown.size():
		choose(_shown[number])
		get_viewport().set_input_as_handled()


## Listens to [param client] and reads the NPCs from [param registry]; [param player_name] is a Callable returning the
## character's name.
func bind(client: NetClient, registry: InteractableRegistry, player_name: Callable) -> void:
	if is_instance_valid(_client):
		_unbind()
	_client = client
	_registry = registry
	_player_name = player_name
	if is_instance_valid(_client):
		_client.dialogue_shown.connect(on_shown)
		_client.dialogue_closed.connect(on_closed_by_server)
		option_chosen.connect(_send_choice)
		dismissed.connect(_send_close)


func _exit_tree() -> void:
	super._exit_tree()
	_unbind()


## DIALOGUE_SHOW: draws node [param node] of the dialogue [param key] with the options of [param mask].
func on_shown(session: int, key: int, node: int, mask: int, npc_index: int) -> void:
	var definition: DialogueDefinition = DialogueCatalog.by_key(key)
	if definition == null or definition.node_at(node) == null:
		return
	_session = session
	_definition = definition
	_node_index = node
	_mask = mask
	var npc: Interactable = _registry.by_index(npc_index) if _registry != null else null
	var node_speaker: StringName = definition.nodes[node].speaker_tag
	_speaker = node_speaker if node_speaker != &"" else definition.speaker_tag
	if npc != null and (_speaker == &"" or _speaker == DialogueDefinition.SPEAKER_NPC):
		_speaker = npc.id
	_fill()
	open()


## DIALOGUE_CLOSE from the server: the window goes away without telling the server back.
func on_closed_by_server(session: int) -> void:
	if session != _session:
		return
	_server_closing = true
	close()
	_server_closing = false


## Answers with option [param index] of the node (a click or its number key). The server decides whether it was allowed.
func choose(index: int) -> void:
	if _definition != null and index in _shown:
		option_chosen.emit(_session, index)


func get_session() -> int:
	return _session


func get_line_label() -> Label:
	return _line


## The option buttons now on screen, in order.
func get_option_buttons() -> Array[Button]:
	var buttons: Array[Button] = []
	for child: Node in _options.get_children():
		buttons.append(child as Button)
	return buttons


func _fill() -> void:
	var node: DialogueNode = _definition.node_at(_node_index)
	var player_name: String = String(_player_name.call()) if _player_name.is_valid() else ""
	var npc_name: String = DialogueTexts.speaker(_speaker)
	window_title = npc_name
	_line.text = DialogueTexts.line(node, player_name, npc_name, "")
	_hint.text = DialogueTexts.hint()
	for child: Node in _options.get_children():
		_options.remove_child(child)
		child.queue_free()
	_shown.clear()
	for i: int in mini(node.options.size(), DialogueNode.MAX_OPTIONS):
		if (_mask & (1 << i)) == 0:
			continue
		_shown.append(i)
		var button := Button.new()
		button.name = "Option%d" % _shown.size()
		button.alignment = HORIZONTAL_ALIGNMENT_LEFT
		button.text = "%d.  %s" % [_shown.size(), DialogueTexts.option(node.options[i])]
		button.custom_minimum_size = Vector2(TEXT_WIDTH, 0.0)
		button.pressed.connect(choose.bind(i))
		_options.add_child(button)
	if is_open():
		UIFocus.focus_first(_options)


func _on_closed() -> void:
	if not _server_closing and _session != 0:
		dismissed.emit(_session)
	_session = 0
	_definition = null


func _send_choice(session: int, option: int) -> void:
	if is_instance_valid(_client):
		_client.send_dialogue_choose(session, option)


func _send_close(session: int) -> void:
	if is_instance_valid(_client):
		_client.send_dialogue_close(session)


func _unbind() -> void:
	if not is_instance_valid(_client):
		return
	if _client.dialogue_shown.is_connected(on_shown):
		_client.dialogue_shown.disconnect(on_shown)
	if _client.dialogue_closed.is_connected(on_closed_by_server):
		_client.dialogue_closed.disconnect(on_closed_by_server)
	if option_chosen.is_connected(_send_choice):
		option_chosen.disconnect(_send_choice)
	if dismissed.is_connected(_send_close):
		dismissed.disconnect(_send_close)
