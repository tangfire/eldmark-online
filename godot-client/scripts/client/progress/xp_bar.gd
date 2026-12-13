class_name XpBar
extends Control
## Thin experience bar with the level, under the action bar (UI-71, docs/progression.md section 6).
## [br][br]
## It sits in the lower HUD block of UI-55 (the action bar is 24 px from the bottom edge, this goes in the 24 px
## below it), 5 px tall and as wide as the action bar's slots, with the level to its left. At rest it shows nothing else;
## for [constant NUMBERS_SECONDS] s after the XP changes it also shows "120 / 400 XP" on its right, so the exact
## figure is there when it matters and the HUD stays calm when it does not.
## [br][br]
## [b]Motion.[/b] The fill slides to the new fraction ([constant FILL_SPEED] of the bar per second) and the gain leaves
## a lighter segment that fades. On a level up it first fills to the end, then starts again from zero at the
## new level (it never slides backwards). It only displays: [ProgressHud] feeds it from [ClientProgress]; time is driven by
## [method advance] (tests call it with exact steps). Client only.

## Whole control, in px: the bar in the middle, the level on its left and the figures on its right.
const WIDTH: float = 760.0
const HEIGHT: float = 18.0
const BAR_WIDTH: float = 600.0
const BAR_HEIGHT: float = 5.0
## Distance from the bottom edge of the screen to the bottom of the bar.
const BOTTOM_MARGIN: float = 9.0
## Fraction of the bar the fill moves per second, and seconds the gain highlight and the figures last.
const FILL_SPEED: float = 1.6
const GAIN_SECONDS: float = 1.2
const NUMBERS_SECONDS: float = 4.0
## Seconds a full bar is held before it starts again at the new level.
const WRAP_HOLD_SECONDS: float = 0.18
const BACK_COLOR: Color = Color(0.03, 0.03, 0.04, 0.7)
const FRAME_COLOR: Color = Color(0.5, 0.47, 0.42, 0.75)
const FILL_COLOR: Color = Color(0.86, 0.68, 0.26, 1.0)
const GAIN_COLOR: Color = Color(1.0, 0.92, 0.62, 1.0)
const TEXT_COLOR: Color = Color(0.93, 0.9, 0.8, 1.0)
const TEXT_OUTLINE: Color = Color(0.0, 0.0, 0.0, 0.85)
const FONT_SIZE: int = 13

var _level: int = 1
var _xp_in_level: int = 0
var _xp_to_next: int = 0
## The fraction the fill is drawn at, the one it slides to and the highlighted gain segment (end of it).
var _shown: float = 0.0
var _target: float = 0.0
var _gain_from: float = 0.0
var _gain_left: float = 0.0
var _numbers_left: float = 0.0
## A level up: the fill goes to the end first, then restarts at the new level.
var _wrapping: bool = false
var _wrap_hold: float = 0.0
var _has_state: bool = false
var _level_label: Label = null
var _numbers_label: Label = null


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	custom_minimum_size = Vector2(WIDTH, HEIGHT)
	name = "XpBar"
	visible = false
	_level_label = _make_label(HORIZONTAL_ALIGNMENT_RIGHT)
	_numbers_label = _make_label(HORIZONTAL_ALIGNMENT_LEFT)
	_numbers_label.modulate.a = 0.0


func _ready() -> void:
	# Bottom center, 9 px above the edge: the bar is the lowest 5 px of the control.
	anchor_left = 0.5
	anchor_right = 0.5
	anchor_top = 1.0
	anchor_bottom = 1.0
	offset_left = -WIDTH * 0.5
	offset_right = WIDTH * 0.5
	offset_top = -BOTTOM_MARGIN - HEIGHT + 4.0
	offset_bottom = -BOTTOM_MARGIN + 4.0
	grow_horizontal = Control.GROW_DIRECTION_BOTH
	grow_vertical = Control.GROW_DIRECTION_BEGIN
	_layout_labels()
	_refresh_texts()


func _process(delta: float) -> void:
	advance(delta)


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and is_node_ready():
		_refresh_texts()


## Takes the character's state: [param level], XP since the start of the level and XP needed for the next one (0 at
## the cap). The first state is shown as it is; the next ones move the fill; a higher level wraps the bar.
func set_state(level: int, xp_in_level: int, xp_to_next: int) -> void:
	var fraction: float = 1.0 if xp_to_next <= 0 else clampf(float(xp_in_level) / float(xp_to_next), 0.0, 1.0)
	if not _has_state:
		_has_state = true
		_level = level
		_xp_in_level = xp_in_level
		_xp_to_next = xp_to_next
		_shown = fraction
		_target = fraction
		visible = true
		_refresh_texts()
		return
	var gained: bool = level > _level or xp_in_level > _xp_in_level
	if level > _level:
		_wrapping = true
		_wrap_hold = WRAP_HOLD_SECONDS
		_gain_from = _shown
	elif fraction > _target:
		_gain_from = _shown if _gain_left <= 0.0 else _gain_from
	_level = level
	_xp_in_level = xp_in_level
	_xp_to_next = xp_to_next
	_target = fraction
	if gained:
		_gain_left = GAIN_SECONDS
		_numbers_left = NUMBERS_SECONDS
	_refresh_texts()
	queue_redraw()


## Advances the animation by [param delta] seconds.
func advance(delta: float) -> void:
	if not _wrapping and is_equal_approx(_shown, _target) and _gain_left <= 0.0 and _numbers_left <= 0.0:
		return
	var step: float = FILL_SPEED * delta
	if _wrapping:
		_shown = minf(_shown + step, 1.0)
		if _shown >= 1.0:
			_wrap_hold -= delta
			if _wrap_hold <= 0.0:
				_wrapping = false
				_shown = 0.0
				_gain_from = 0.0
	elif _shown < _target:
		_shown = minf(_shown + step, _target)
	elif _shown > _target:
		# Only after a state reset (it never slides back on a gain).
		_shown = maxf(_shown - step, _target)
	_gain_left = maxf(_gain_left - delta, 0.0)
	_numbers_left = maxf(_numbers_left - delta, 0.0)
	if _numbers_label != null:
		_numbers_label.modulate.a = clampf(_numbers_left / 0.5, 0.0, 1.0)
	queue_redraw()


## Level shown.
func get_level() -> int:
	return _level


## Fraction (0 to 1) the fill is drawn at right now.
func get_fill() -> float:
	return _shown


## Fraction (0 to 1) the fill is heading to.
func get_target_fraction() -> float:
	return _target


## true while the figures ("120 / 400 XP") are showing.
func are_numbers_shown() -> bool:
	return _numbers_left > 0.0


## Text of the level label ("Lv 7").
func get_level_text() -> String:
	return _level_label.text


## Text of the figures label ("120 / 400 XP", or the cap text at the maximum level).
func get_numbers_text() -> String:
	return _numbers_label.text


## Whole bar's rectangle in the coordinates of this control (the bar is the lowest strip of the control).
func get_bar_rect() -> Rect2:
	return Rect2(Vector2((WIDTH - BAR_WIDTH) * 0.5, HEIGHT - BAR_HEIGHT - 4.0), Vector2(BAR_WIDTH, BAR_HEIGHT))


func _make_label(alignment: int) -> Label:
	var label := Label.new()
	label.mouse_filter = Control.MOUSE_FILTER_IGNORE
	label.horizontal_alignment = alignment as HorizontalAlignment
	label.vertical_alignment = VERTICAL_ALIGNMENT_CENTER
	label.add_theme_font_override("font", UIFonts.body_semibold())
	label.add_theme_font_size_override("font_size", FONT_SIZE)
	label.add_theme_color_override("font_color", TEXT_COLOR)
	label.add_theme_color_override("font_outline_color", TEXT_OUTLINE)
	label.add_theme_constant_override("outline_size", 3)
	add_child(label)
	return label


func _layout_labels() -> void:
	var bar: Rect2 = get_bar_rect()
	var label_height: float = 16.0
	var y: float = bar.position.y + bar.size.y * 0.5 - label_height * 0.5
	_level_label.position = Vector2(bar.position.x - 70.0, y)
	_level_label.size = Vector2(62.0, label_height)
	_numbers_label.position = Vector2(bar.end.x + 8.0, y)
	_numbers_label.size = Vector2(120.0, label_height)


func _refresh_texts() -> void:
	_level_label.text = L10n.tf("Lv {level}", {"level": _level})
	if _xp_to_next <= 0:
		_numbers_label.text = L10n.t("Max level")
	else:
		_numbers_label.text = L10n.tf("{xp} / {next} XP", {"xp": L10n.format_int(_xp_in_level),
				"next": L10n.format_int(_xp_to_next)})


func _draw() -> void:
	if not _has_state:
		return
	var bar: Rect2 = get_bar_rect()
	draw_rect(bar.grow(1.0), BACK_COLOR)
	draw_rect(Rect2(bar.position, Vector2(bar.size.x * _shown, bar.size.y)), FILL_COLOR)
	if _gain_left > 0.0 and _gain_from < _shown:
		var alpha: float = clampf(_gain_left / GAIN_SECONDS, 0.0, 1.0)
		var from_x: float = bar.size.x * _gain_from
		draw_rect(Rect2(bar.position + Vector2(from_x, 0.0), Vector2(bar.size.x * (_shown - _gain_from), bar.size.y)),
				Color(GAIN_COLOR.r, GAIN_COLOR.g, GAIN_COLOR.b, alpha))
	# Ticks every 10 %, like the health bar.
	for i: int in range(1, 10):
		var x: float = bar.position.x + bar.size.x * float(i) / 10.0
		draw_line(Vector2(x, bar.position.y), Vector2(x, bar.end.y), Color(0.0, 0.0, 0.0, 0.35), 1.0)
	draw_rect(bar.grow(1.0), FRAME_COLOR, false, 1.0)
