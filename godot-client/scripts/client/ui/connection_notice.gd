class_name ConnectionNotice
extends Control
## The screen that tells the player the session is over and always offers a way out (UI-06): the connection was lost,
## the server is closing or the player was disconnected, each with Retry and Back; and the wait after leaving in combat
## (GUE-41), with the countdown of the seconds the character stays in the zone.
## [br][br]
## It covers the frozen last frame of the game with a dark veil, so a dropped connection never ends in a still image with
## nothing to press. [OnlineMain] shows it and reacts to [signal retry_requested] (connect again with the same data) and
## [signal back_requested] (to the realm choice, or to character selection when the session came from an account).
## Retry is only offered when the same data can be used again: not with a one-time ticket from the platform.
## [br][br]
## The texts of the screen go through [L10n]; the detail line is the server's own text, shown as it comes until the
## server's messages are codes (docs/localization.md, L2c and L4b).
## [br][br]
## Client only.

enum Kind { LOST, SHUTDOWN, KICKED, LEAVING }

## The player chose to connect again.
signal retry_requested
## The player chose to go back, or the countdown of [constant Kind.LEAVING] ended.
signal back_requested

const VEIL_COLOR: Color = Color(0.02, 0.02, 0.03, 0.9)
const PANEL_WIDTH: float = 560.0

var _kind: int = Kind.LOST
var _detail: String = ""
var _can_retry: bool = true
var _to_character_select: bool = false
var _seconds_left: float = 0.0
var _counting: bool = false
var _title_label: Label = null
var _message_label: Label = null
var _detail_label: Label = null
var _retry_button: Button = null
var _back_button: Button = null


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_STOP
	visible = false
	set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	var veil: ColorRect = ColorRect.new()
	veil.name = "Veil"
	veil.color = VEIL_COLOR
	veil.mouse_filter = Control.MOUSE_FILTER_IGNORE
	add_child(veil)
	veil.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	var center: CenterContainer = CenterContainer.new()
	center.mouse_filter = Control.MOUSE_FILTER_IGNORE
	add_child(center)
	center.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	var panel: PanelContainer = PanelContainer.new()
	panel.theme_type_variation = &"WindowPanel"
	panel.custom_minimum_size = Vector2(PANEL_WIDTH, 0.0)
	center.add_child(panel)
	var column: VBoxContainer = VBoxContainer.new()
	column.add_theme_constant_override(&"separation", 14)
	panel.add_child(column)
	_title_label = Label.new()
	_title_label.name = "Title"
	_title_label.theme_type_variation = &"HeaderLabel"
	_title_label.add_theme_font_size_override(&"font_size", 30)
	_title_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	column.add_child(_title_label)
	column.add_child(HSeparator.new())
	_message_label = Label.new()
	_message_label.name = "Message"
	_message_label.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	_message_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	column.add_child(_message_label)
	_detail_label = Label.new()
	_detail_label.name = "Detail"
	_detail_label.theme_type_variation = &"WarningLabel"
	_detail_label.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	_detail_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	L10n.raw(_detail_label)
	column.add_child(_detail_label)
	var buttons: HBoxContainer = HBoxContainer.new()
	buttons.alignment = BoxContainer.ALIGNMENT_CENTER
	buttons.add_theme_constant_override(&"separation", 16)
	column.add_child(buttons)
	_retry_button = Button.new()
	_retry_button.name = "Retry"
	_retry_button.custom_minimum_size = Vector2(170.0, 44.0)
	_retry_button.focus_mode = Control.FOCUS_ALL
	_retry_button.pressed.connect(func() -> void: retry_requested.emit())
	buttons.add_child(_retry_button)
	_back_button = Button.new()
	_back_button.name = "Back"
	_back_button.custom_minimum_size = Vector2(170.0, 44.0)
	_back_button.focus_mode = Control.FOCUS_ALL
	_back_button.pressed.connect(func() -> void: back_requested.emit())
	buttons.add_child(_back_button)
	var pair: Array[Control] = [_retry_button, _back_button]
	UIFocus.chain_horizontal(pair)
	_refresh_texts()


func _process(delta: float) -> void:
	advance(delta)


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and _title_label != null:
		_refresh_texts()


## Shows the notice of [param kind]. [param detail] is the server's text, if it sent one ("" shows no detail line).
## [param can_retry] offers Retry; [param to_character_select] makes Back read as going back to character selection.
func show_notice(kind: int, detail: String = "", can_retry: bool = true, to_character_select: bool = false) -> void:
	_kind = kind
	_detail = detail
	_can_retry = can_retry and kind != Kind.LEAVING
	_to_character_select = to_character_select
	_counting = false
	visible = true
	# Always above the loading screen, which shares its layer and may have been built after it.
	if get_parent() != null:
		get_parent().move_child(self, -1)
	_refresh_texts()
	(_retry_button if _retry_button.visible else _back_button).grab_focus()


## Shows the wait after leaving in combat: the character stays in the zone [param seconds] s and then Back is
## emitted by itself. The button leaves at once.
func show_leaving(seconds: float, to_character_select: bool = false) -> void:
	show_notice(Kind.LEAVING, "", false, to_character_select)
	_seconds_left = seconds
	_counting = true
	_refresh_texts()


## Advances the countdown of [constant Kind.LEAVING] (the node does it every frame; tests call it with exact times).
func advance(delta: float) -> void:
	if not _counting or not visible:
		return
	_seconds_left -= delta
	if _seconds_left <= 0.0:
		_seconds_left = 0.0
		_counting = false
		back_requested.emit()
		return
	_refresh_texts()


## Hides the notice.
func hide_notice() -> void:
	visible = false
	_counting = false


func is_showing() -> bool:
	return visible


func get_kind() -> int:
	return _kind


## Whole seconds left of the countdown (0 when there is none).
func get_seconds_left() -> int:
	return ceili(_seconds_left) if _counting else 0


func is_counting() -> bool:
	return _counting


func get_title_label() -> Label:
	return _title_label


func get_message_label() -> Label:
	return _message_label


func get_detail_label() -> Label:
	return _detail_label


func get_retry_button() -> Button:
	return _retry_button


func get_back_button() -> Button:
	return _back_button


func _refresh_texts() -> void:
	if _title_label == null:
		return
	match _kind:
		Kind.LOST:
			_title_label.text = L10n.t("Connection lost", &"connection")
			_message_label.text = L10n.t("You lost contact with the server. You can try to connect again or go back.",
					&"connection")
		Kind.SHUTDOWN:
			_title_label.text = L10n.t("The server is closing", &"connection")
			_message_label.text = L10n.t("The server is shutting down. Try again in a few minutes.", &"connection")
		Kind.KICKED:
			_title_label.text = L10n.t("You were disconnected", &"connection")
			_message_label.text = L10n.t("The server ended your session.", &"connection")
		Kind.LEAVING:
			_title_label.text = L10n.t("Leaving the zone", &"connection")
			_message_label.text = L10n.tfn(
					"You are in combat: your character stays in the zone for {seconds} second before it disappears.",
					"You are in combat: your character stays in the zone for {seconds} seconds before it disappears.",
					maxi(get_seconds_left(), 1), {"seconds": maxi(get_seconds_left(), 1)}, &"connection")
	_detail_label.text = _detail
	_detail_label.visible = not _detail.is_empty()
	_retry_button.visible = _can_retry
	L10n.bind(_retry_button, "Retry", &"connection")
	if _kind == Kind.LEAVING:
		L10n.bind(_back_button, "Leave now", &"connection")
	elif _to_character_select:
		L10n.bind(_back_button, "Back to character selection", &"connection")
	else:
		L10n.bind(_back_button, "Back", &"connection")
