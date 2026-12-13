class_name LoadingScreen
extends Control
## The loading screen (UI-06): what the player sees from the moment the client starts connecting until the character
## spawns. It replaces the plain overlay [OnlineMain] used to show. It carries the name of the zone, the phase
## ([enum Phase]: connecting, loading the zone with the real progress of [method ResourceLoader.load_threaded_get_status],
## entering), a bar for the loading phase and a tip.
## [br][br]
## The illustration is ART-30's: there is room for it above the name. The screen sits on the loading layer of the
## [UIRoot], above everything, and swallows the mouse while it is visible. Texts go through [L10n] and follow a language
## change; the zone's name and the address are data.
## [br][br]
## Client only.

enum Phase { CONNECTING, LOADING, ENTERING }

const PHASE_NAMES: Array[String] = ["connecting", "loading", "entering"]
const BACKGROUND_COLOR: Color = Color(0.05, 0.05, 0.07, 1.0)
const COLUMN_WIDTH: float = 560.0
const TIP_WIDTH: float = 760.0
const TITLE_SIZE: int = 56
const PHASE_SIZE: int = 24
const TIP_SIZE: int = 18
const GAME_TITLE: String = "Eldmark"

## Names of the zones, by id.
const ZONE_NAMES: Dictionary = {  # l10n ctx=place
	"vado_gris": "Vado Gris",
	"test_world": "Test Zone",
}

## Tips. The [code]{action}[/code] markers are the keys the player has assigned.
const TIPS: Array[String] = [  # l10n ctx=loading_tip
	"{primary_attack} attacks, {block} blocks and {dodge} dodges. Every action costs stamina.",
	"Press {open_map} to open the map and hold {scoreboard} to see the scoreboard.",
	"A mark on the ground warns of an enemy attack: step out of it before it fills.",
	"When the captain of a fort falls, its capture circle is active. Stay inside it to take the fort.",
	"Hold {free_cursor} to free the cursor without opening a window.",
	"If you get stuck, press {toggle_cursor} and choose Stuck: it takes you to a safe point of your realm.",
	"{open_settings} opens the settings and {toggle_help} shows or hides the controls line.",
]
## Actions whose keys fill the tips' markers.
const TIP_ACTIONS: Array[StringName] = [&"primary_attack", &"block", &"dodge", &"open_map", &"scoreboard",
		&"free_cursor", &"toggle_cursor", &"open_settings", &"toggle_help"]

var _phase: int = Phase.CONNECTING
var _zone_id: String = ""
var _address: String = ""
var _progress: float = 0.0
var _tip_index: int = -1
var _title_label: Label = null
var _phase_label: Label = null
var _bar: ProgressBar = null
var _tip_title: Label = null
var _tip_label: Label = null


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_STOP
	visible = false
	set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	var background: ColorRect = ColorRect.new()
	background.name = "Background"
	background.color = BACKGROUND_COLOR
	background.mouse_filter = Control.MOUSE_FILTER_IGNORE
	add_child(background)
	background.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	var center: CenterContainer = CenterContainer.new()
	center.name = "Center"
	center.mouse_filter = Control.MOUSE_FILTER_IGNORE
	add_child(center)
	center.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	var column: VBoxContainer = VBoxContainer.new()
	column.custom_minimum_size = Vector2(COLUMN_WIDTH, 0.0)
	column.add_theme_constant_override(&"separation", 18)
	center.add_child(column)
	_title_label = Label.new()
	_title_label.name = "Zone"
	_title_label.theme_type_variation = &"TitleLabel"
	_title_label.add_theme_font_size_override(&"font_size", TITLE_SIZE)
	_title_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	column.add_child(_title_label)
	var rule: HSeparator = HSeparator.new()
	column.add_child(rule)
	_phase_label = Label.new()
	_phase_label.name = "Phase"
	_phase_label.add_theme_font_size_override(&"font_size", PHASE_SIZE)
	_phase_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	_phase_label.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	column.add_child(_phase_label)
	_bar = ProgressBar.new()
	_bar.name = "Progress"
	_bar.min_value = 0.0
	_bar.max_value = 1.0
	_bar.step = 0.001
	_bar.show_percentage = false
	_bar.custom_minimum_size = Vector2(0.0, 12.0)
	column.add_child(_bar)
	var tip_box: VBoxContainer = VBoxContainer.new()
	tip_box.name = "TipBox"
	tip_box.add_theme_constant_override(&"separation", 6)
	tip_box.mouse_filter = Control.MOUSE_FILTER_IGNORE
	add_child(tip_box)
	tip_box.anchor_left = 0.5
	tip_box.anchor_right = 0.5
	tip_box.anchor_top = 1.0
	tip_box.anchor_bottom = 1.0
	tip_box.offset_left = -TIP_WIDTH * 0.5
	tip_box.offset_right = TIP_WIDTH * 0.5
	tip_box.offset_top = -170.0
	tip_box.offset_bottom = -60.0
	tip_box.grow_vertical = Control.GROW_DIRECTION_BEGIN
	_tip_title = Label.new()
	_tip_title.theme_type_variation = &"DimLabel"
	_tip_title.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	L10n.bind(_tip_title, "Tip", &"loading_tip")
	tip_box.add_child(_tip_title)
	_tip_label = Label.new()
	_tip_label.name = "Tip"
	_tip_label.add_theme_font_size_override(&"font_size", TIP_SIZE)
	_tip_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	_tip_label.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	tip_box.add_child(_tip_label)
	_refresh_texts()


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and _tip_label != null:
		_refresh_texts()


## Shows the screen in [param phase]. [param zone_id] names the zone once it is known (the WELCOME); [param address] is
## what the client is connecting to. A new tip is picked each time the screen goes from hidden to shown.
func show_phase(phase: int, zone_id: String = "", address: String = "") -> void:
	if not visible and _tip_index < 0:
		_tip_index = randi() % TIPS.size()
	_phase = phase
	if not zone_id.is_empty():
		_zone_id = zone_id
	if not address.is_empty():
		_address = address
	if phase != Phase.LOADING:
		_progress = 0.0 if phase == Phase.CONNECTING else 1.0
	visible = true
	_refresh_texts()


## The load of the zone moved: [param fraction] is 0 to 1.
func set_progress(fraction: float) -> void:
	_progress = clampf(fraction, 0.0, 1.0)
	_refresh_texts()


## Hides the screen (the character spawned, or the connection failed and another screen takes over). The next time it is
## shown it picks another tip and forgets the zone.
func hide_screen() -> void:
	visible = false
	_zone_id = ""
	_progress = 0.0
	_tip_index = -1
	_phase = Phase.CONNECTING


func is_showing() -> bool:
	return visible


func get_phase() -> int:
	return _phase


## The phase as a stable word ([code]connecting[/code], [code]loading[/code], [code]entering[/code]): the bench names its
## captures after it.
func get_phase_name() -> String:
	return PHASE_NAMES[_phase] if visible else ""


func get_progress() -> float:
	return _progress


## Chooses the tip by index (tests and the bench use it for stable captures).
func set_tip_index(index: int) -> void:
	_tip_index = clampi(index, 0, TIPS.size() - 1)
	_refresh_texts()


func get_tip_index() -> int:
	return _tip_index


func get_zone_label() -> Label:
	return _title_label


func get_phase_label() -> Label:
	return _phase_label


func get_progress_bar() -> ProgressBar:
	return _bar


func get_tip_label() -> Label:
	return _tip_label


## The name shown for zone [param zone_id]: the catalog's, or the id made readable if it is not there.
static func zone_name(zone_id: String) -> String:
	if ZONE_NAMES.has(zone_id):
		return L10n.t(String(ZONE_NAMES[zone_id]), &"place")
	return zone_id.replace("_", " ")


func _refresh_texts() -> void:
	if _tip_label == null:
		return
	_title_label.text = zone_name(_zone_id) if not _zone_id.is_empty() else L10n.t(GAME_TITLE, &"game_title")
	match _phase:
		Phase.CONNECTING:
			_phase_label.text = L10n.tf("Connecting to {address}…", {"address": _address}, &"loading") \
					if not _address.is_empty() else L10n.t("Connecting…", &"loading")
		Phase.LOADING:
			_phase_label.text = L10n.tf("Loading the zone… {percent}",
					{"percent": L10n.format_percent(_progress)}, &"loading")
		Phase.ENTERING:
			_phase_label.text = L10n.t("Entering the zone…", &"loading")
	_bar.visible = _phase == Phase.LOADING
	_bar.value = _progress
	var index: int = _tip_index if _tip_index >= 0 else 0
	var params: Dictionary = {}
	for action: StringName in TIP_ACTIONS:
		params[String(action)] = UIKeyGlyph.label_for_action(action)
	_tip_label.text = L10n.tf(TIPS[index], params, &"loading_tip")
