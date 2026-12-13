class_name UnstuckBar
extends Control
## The channel bar of the stuck command (MUN-41): while the 10 s channel runs, a small panel above the action bar shows
## "Stuck" with the seconds left and a bar that fills. It lives on the alerts layer of the [UIRoot] and only watches an
## [UnstuckChannel]; it never takes the mouse.
## [br][br]
## Client only.

const WIDTH: float = 340.0
## Distance (px) from the bottom of the screen to the bottom of the panel: above the action bar and the effects row.
const BOTTOM_MARGIN: float = 210.0

var _channel: UnstuckChannel = null
var _panel: PanelContainer = null
var _title: Label = null
var _bar: ProgressBar = null


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	_panel = PanelContainer.new()
	_panel.name = "Panel"
	_panel.mouse_filter = Control.MOUSE_FILTER_IGNORE
	_panel.visible = false
	add_child(_panel)
	_panel.anchor_left = 0.5
	_panel.anchor_right = 0.5
	_panel.anchor_top = 1.0
	_panel.anchor_bottom = 1.0
	_panel.offset_left = -WIDTH * 0.5
	_panel.offset_right = WIDTH * 0.5
	_panel.offset_bottom = -BOTTOM_MARGIN
	_panel.offset_top = -BOTTOM_MARGIN - 56.0
	_panel.grow_vertical = Control.GROW_DIRECTION_BEGIN
	var column: VBoxContainer = VBoxContainer.new()
	column.mouse_filter = Control.MOUSE_FILTER_IGNORE
	column.add_theme_constant_override(&"separation", 6)
	_panel.add_child(column)
	_title = Label.new()
	_title.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	column.add_child(_title)
	_bar = ProgressBar.new()
	_bar.min_value = 0.0
	_bar.max_value = 1.0
	_bar.step = 0.001
	_bar.show_percentage = false
	_bar.custom_minimum_size = Vector2(0.0, 10.0)
	column.add_child(_bar)


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and _title != null:
		_refresh()


## Watches [param channel].
func bind(channel: UnstuckChannel) -> void:
	if is_instance_valid(_channel) and _channel.changed.is_connected(_refresh):
		_channel.changed.disconnect(_refresh)
	_channel = channel
	if is_instance_valid(_channel):
		_channel.changed.connect(_refresh)
	_refresh()


## true while the bar is on screen.
func is_showing() -> bool:
	return _panel != null and _panel.visible


func get_bar() -> ProgressBar:
	return _bar


func get_title_label() -> Label:
	return _title


func _refresh() -> void:
	if _panel == null:
		return
	var channeling: bool = is_instance_valid(_channel) and _channel.get_state() == UnstuckChannel.State.CHANNELING
	_panel.visible = channeling
	if not channeling:
		return
	_bar.value = _channel.get_progress()
	_title.text = L10n.tf("Stuck: {seconds} s", {"seconds": ceili(_channel.get_channel_left())}, &"stuck")
