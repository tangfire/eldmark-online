class_name InteractionPrompt
extends Control
## The "Press E" prompt of the world (UI-27, docs/npcs.md section 5): under the crosshair, the key and what it does
## ("E · Open · Supply chest"), a channel bar for the interactions that last, and a short line that says why one was refused.
## It is only a view: [InteractionDetector] decides what to show and calls it. It never takes the mouse.
## [br][br]
## The text is composed when it is shown (docs/localization.md section 2): the prompt stores the verb id and the object id,
## so it follows a language change while it is on screen.
## [br][br]
## Client only.

## Seconds a refusal stays on screen.
const NOTICE_SECONDS: float = 2.2
## Distance (px) from the bottom of the screen to the bottom of the prompt row, and of the channel bar above the action bar.
const PROMPT_ANCHOR_Y: float = 0.62
const BAR_WIDTH: float = 300.0
const BAR_BOTTOM_MARGIN: float = 230.0

var _verb: int = -1
var _object_id: StringName = &""
var _row: PanelContainer = null
var _glyph: UIKeyGlyph = null
var _label: Label = null
var _notice: Label = null
var _notice_left: float = 0.0
var _channel_panel: PanelContainer = null
var _channel_title: Label = null
var _channel_bar: ProgressBar = null
var _channel_object: StringName = &""


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	_row = PanelContainer.new()
	_row.name = "Prompt"
	_row.mouse_filter = Control.MOUSE_FILTER_IGNORE
	_row.visible = false
	add_child(_row)
	_row.anchor_left = 0.5
	_row.anchor_right = 0.5
	_row.anchor_top = PROMPT_ANCHOR_Y
	_row.anchor_bottom = PROMPT_ANCHOR_Y
	_row.grow_horizontal = Control.GROW_DIRECTION_BOTH
	var line: HBoxContainer = HBoxContainer.new()
	line.mouse_filter = Control.MOUSE_FILTER_IGNORE
	line.add_theme_constant_override(&"separation", 10)
	_row.add_child(line)
	_glyph = UIKeyGlyph.for_action(&"interact")
	line.add_child(_glyph)
	_label = Label.new()
	_label.mouse_filter = Control.MOUSE_FILTER_IGNORE
	line.add_child(_label)
	_notice = Label.new()
	_notice.name = "Notice"
	_notice.mouse_filter = Control.MOUSE_FILTER_IGNORE
	_notice.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	_notice.visible = false
	_notice.add_theme_color_override(&"font_color", Color(1.0, 0.82, 0.55))
	_notice.add_theme_color_override(&"font_outline_color", Color(0.0, 0.0, 0.0, 0.9))
	_notice.add_theme_constant_override(&"outline_size", 5)
	add_child(_notice)
	_notice.anchor_left = 0.5
	_notice.anchor_right = 0.5
	_notice.anchor_top = PROMPT_ANCHOR_Y
	_notice.anchor_bottom = PROMPT_ANCHOR_Y
	_notice.offset_left = -240.0
	_notice.offset_right = 240.0
	_notice.offset_top = 46.0
	_notice.offset_bottom = 74.0
	_build_channel()


func _process(delta: float) -> void:
	if _notice_left > 0.0:
		_notice_left -= delta
		_notice.modulate.a = clampf(_notice_left / 0.5, 0.0, 1.0)
		if _notice_left <= 0.0:
			_notice.visible = false


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and _label != null:
		_refresh()


## Shows the prompt for the object [param object_id] with the action [param verb] (an [enum Interactable.Verb]).
func show_target(verb: int, object_id: StringName) -> void:
	if _row.visible and verb == _verb and object_id == _object_id:
		return
	_verb = verb
	_object_id = object_id
	_row.visible = true
	_refresh()


func hide_target() -> void:
	_row.visible = false
	_verb = -1
	_object_id = &""


## true while the prompt is on screen.
func is_showing() -> bool:
	return _row.visible


## What the prompt says now (tests and captures).
func get_text() -> String:
	return _label.text


func get_glyph() -> UIKeyGlyph:
	return _glyph


## Says why an interaction was refused, for [constant NOTICE_SECONDS].
func show_notice(text: String) -> void:
	if text.is_empty():
		return
	_notice.text = text
	_notice.modulate.a = 1.0
	_notice.visible = true
	_notice_left = NOTICE_SECONDS


func get_notice_label() -> Label:
	return _notice


## Starts the channel bar for the object [param object_id].
func begin_channel(object_id: StringName) -> void:
	_channel_object = object_id
	_channel_bar.value = 0.0
	_channel_panel.visible = true
	_refresh()


## Moves the bar: [param progress] from 0 to 1.
func set_channel_progress(progress: float) -> void:
	_channel_bar.value = clampf(progress, 0.0, 1.0)


func end_channel() -> void:
	_channel_panel.visible = false
	_channel_object = &""


func is_channeling() -> bool:
	return _channel_panel.visible


func get_channel_bar() -> ProgressBar:
	return _channel_bar


func _refresh() -> void:
	if _row.visible:
		_label.text = L10n.tf("{verb} · {target}", {
			"verb": InteractionTexts.verb(_verb), "target": InteractionTexts.title(_object_id),
		}, &"interact_prompt")
	if _channel_panel.visible:
		_channel_title.text = InteractionTexts.title(_channel_object)


func _build_channel() -> void:
	_channel_panel = PanelContainer.new()
	_channel_panel.name = "Channel"
	_channel_panel.mouse_filter = Control.MOUSE_FILTER_IGNORE
	_channel_panel.visible = false
	add_child(_channel_panel)
	_channel_panel.anchor_left = 0.5
	_channel_panel.anchor_right = 0.5
	_channel_panel.anchor_top = 1.0
	_channel_panel.anchor_bottom = 1.0
	_channel_panel.offset_left = -BAR_WIDTH * 0.5
	_channel_panel.offset_right = BAR_WIDTH * 0.5
	_channel_panel.offset_bottom = -BAR_BOTTOM_MARGIN
	_channel_panel.offset_top = -BAR_BOTTOM_MARGIN - 56.0
	_channel_panel.grow_vertical = Control.GROW_DIRECTION_BEGIN
	var column: VBoxContainer = VBoxContainer.new()
	column.mouse_filter = Control.MOUSE_FILTER_IGNORE
	column.add_theme_constant_override(&"separation", 6)
	_channel_panel.add_child(column)
	_channel_title = Label.new()
	_channel_title.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	column.add_child(_channel_title)
	_channel_bar = ProgressBar.new()
	_channel_bar.min_value = 0.0
	_channel_bar.max_value = 1.0
	_channel_bar.step = 0.001
	_channel_bar.show_percentage = false
	_channel_bar.custom_minimum_size = Vector2(0.0, 10.0)
	column.add_child(_channel_bar)
