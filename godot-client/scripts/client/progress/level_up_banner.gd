class_name LevelUpBanner
extends Control
## The level-up title (UI-71): "Level 7" in gold at the top center, below the fort panel, the war notices and the boss bar, in the band that is always free.
## [br][br]
## It appears with a short pop (it is born [constant POP_SCALE] times larger and settles in [constant POP_SECONDS] s),
## stays [constant HOLD_SECONDS] s and fades. A second level up while it is showing restarts it with the new level. The text
## is a whole sentence from the catalog with the level as a parameter, so it follows the language live. It never
## takes the mouse. Under the title, a short list says what the level opens (PRG-47, [LevelRewards] and [UnlockText]), at most
## [constant MAX_UNLOCK_LINES] lines. Time is driven by [method advance] (tests call it with exact steps). Client only.

const WIDTH: float = 420.0
const HEIGHT: float = 64.0
## Distance from the top edge: in the band that is always free, under the tallest fort panel while capturing (68 px + about
## 165), the war notice band ([constant WarBanners.TOP_OFFSET]) and the boss bar ([constant BossBar.TOP_OFFSET] + 52 px), with
## room for the pop (the title is born 1.45 times larger).
const TOP_MARGIN: float = 388.0
const FONT_SIZE: int = 40
const MAX_UNLOCK_LINES: int = 4
const UNLOCK_LINE_HEIGHT: float = 20.0
const UNLOCK_FONT_SIZE: int = 16
## Height of the list of unlocks under the title.
const LIST_HEIGHT: float = UNLOCK_LINE_HEIGHT * MAX_UNLOCK_LINES
const LIST_COLOR: Color = Color(0.96, 0.92, 0.82, 1.0)
const POP_SCALE: float = 1.45
const POP_SECONDS: float = 0.28
const HOLD_SECONDS: float = 2.0
const FADE_SECONDS: float = 0.7
const TEXT_COLOR: Color = Color(1.0, 0.86, 0.4, 1.0)
const TEXT_OUTLINE: Color = Color(0.2, 0.1, 0.0, 0.95)
const RULE_COLOR: Color = Color(1.0, 0.82, 0.38, 0.9)

var _level: int = 0
var _age: float = -1.0
var _label: Label = null
var _list: Label = null
var _entries: Array[Dictionary] = []
var _realm: int = 0


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	name = "LevelUpBanner"
	custom_minimum_size = Vector2(WIDTH, HEIGHT)
	visible = false
	_label = Label.new()
	_label.mouse_filter = Control.MOUSE_FILTER_IGNORE
	_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	_label.vertical_alignment = VERTICAL_ALIGNMENT_CENTER
	_label.size = Vector2(WIDTH, HEIGHT - 10.0)
	_label.add_theme_font_override("font", UIFonts.title_bold())
	_label.add_theme_font_size_override("font_size", FONT_SIZE)
	_label.add_theme_color_override("font_color", TEXT_COLOR)
	_label.add_theme_color_override("font_outline_color", TEXT_OUTLINE)
	_label.add_theme_constant_override("outline_size", 8)
	add_child(_label)
	_list = Label.new()
	_list.mouse_filter = Control.MOUSE_FILTER_IGNORE
	_list.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	_list.position = Vector2(0.0, HEIGHT)
	_list.size = Vector2(WIDTH, LIST_HEIGHT)
	_list.add_theme_font_size_override("font_size", UNLOCK_FONT_SIZE)
	_list.add_theme_color_override("font_color", LIST_COLOR)
	_list.add_theme_color_override("font_outline_color", TEXT_OUTLINE)
	_list.add_theme_constant_override("outline_size", 5)
	_list.add_theme_constant_override("line_spacing", UNLOCK_LINE_HEIGHT - UNLOCK_FONT_SIZE - 3.0)
	add_child(_list)


func _ready() -> void:
	UILayout.anchor_top_center(self, WIDTH, TOP_MARGIN)
	offset_bottom = TOP_MARGIN + HEIGHT
	# The pop grows around the title's centre (the list under it grows downwards, into free space).
	pivot_offset = Vector2(WIDTH * 0.5, HEIGHT * 0.5)


func _process(delta: float) -> void:
	advance(delta)


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and is_node_ready() and _level > 0:
		_label.text = text_for(_level)
		_list.text = "\n".join(UnlockText.lines_for(_entries, MAX_UNLOCK_LINES, _realm))


## Shows the title for [param level] (restarting it if it is already showing) and, under it, what the level opens
## ([param unlocks], as [method LevelRewards.unlocks_at] gives them; the HUD passes the calendar's row), with the zone names
## of [param realm] (0: the generic ones).
func show_level(level: int, unlocks: Array[Dictionary] = [], realm: int = 0) -> void:
	_level = level
	_age = 0.0
	_label.text = text_for(level)
	_entries = unlocks
	_realm = realm
	_list.text = "\n".join(UnlockText.lines_for(unlocks, MAX_UNLOCK_LINES, realm))
	visible = true
	_apply()


## "Level 7", in the player's language.
static func text_for(level: int) -> String:
	return L10n.tf("Level {level}", {"level": level})


## Advances the animation by [param delta] seconds.
func advance(delta: float) -> void:
	if _age < 0.0:
		return
	_age += delta
	if _age >= POP_SECONDS + HOLD_SECONDS + FADE_SECONDS:
		_age = -1.0
		visible = false
		return
	_apply()


## true while the title is on screen.
func is_showing() -> bool:
	return _age >= 0.0


## The level being shown (0 if none yet).
func get_level() -> int:
	return _level


## Text being shown.
func get_text() -> String:
	return _label.text


## The unlock lines being shown, one per line.
func get_unlock_lines() -> PackedStringArray:
	return _list.text.split("\n") if not _list.text.is_empty() else PackedStringArray()


## Opacity now (1 while it holds, 0 when it ends).
func get_alpha() -> float:
	if _age < 0.0:
		return 0.0
	var fade_start: float = POP_SECONDS + HOLD_SECONDS
	return clampf(1.0 - (_age - fade_start) / FADE_SECONDS, 0.0, 1.0)


func _apply() -> void:
	modulate.a = get_alpha()
	var pop: float = lerpf(POP_SCALE, 1.0, clampf(_age / POP_SECONDS, 0.0, 1.0))
	scale = Vector2(pop, pop)
	queue_redraw()


func _draw() -> void:
	if _age < 0.0:
		return
	# A thin gold rule under the title that opens from the center while it settles.
	var open: float = clampf(_age / (POP_SECONDS * 2.0), 0.0, 1.0)
	var half: float = WIDTH * 0.32 * open
	var y: float = HEIGHT - 6.0
	draw_line(Vector2(WIDTH * 0.5 - half, y), Vector2(WIDTH * 0.5 + half, y), RULE_COLOR, 2.0, true)
