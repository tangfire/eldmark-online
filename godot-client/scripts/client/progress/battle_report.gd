class_name BattleReport
extends PanelContainer
## The personal battle report (UI-72): about [constant DELAY_SECONDS] s after a fort is captured, lost or reset
## ([signal NetClient.war_event]), a small panel on the right of the screen tells the player what they did in that battle: kills,
## assists, deaths, damage to the gate, time in the circle and merits, and what they earned in the cycle (XP, gold and merits).
## [br][br]
## [b]The same figures as the Tab scoreboard.[/b] The six numbers are the player's own row of [ScoreboardState] at that moment,
## formatted with [method ScoreboardPanel.format_count] and [method ScoreboardPanel.format_time], so the report and the
## table never disagree. What was earned is summed from the XP and coins the server sent since the last report
## ([method add_gain]); it starts again after each one. The "Merits" cell of the table is the Tab's provisional
## ScoreKeeper formula (kills, assists and seconds in the circle) until PRG-09; the merits in "Earned" are the ones
## the wallet really received, so the two can differ. A player with nothing to report (no row, or all zeros) gets no
## report.
## [br][br]
## [b]Placement.[/b] On the right, below the kill feed and above the reward feed: out of the centre, so it covers neither the
## war notices ([WarBanners]) nor the horn of the war notice. It closes by itself after [constant HOLD_SECONDS] s and fades; it uses no
## key (Esc belongs to [UIRoot]). Time is driven by [method advance] (tests call it with exact steps). Client only.

enum Outcome { CAPTURED_BY_REALM, CAPTURED_BY_OTHER, RESET }

## Seconds after the war notice before the report appears, how long it stays and how long it takes to fade.
const DELAY_SECONDS: float = 4.0
const HOLD_SECONDS: float = 12.0
const FADE_SECONDS: float = 0.8
const WIDTH: float = 340.0
const RIGHT_MARGIN: float = 16.0
## Distance from the top edge: under the kill feed (4 lines).
const TOP_MARGIN: float = 232.0
const TITLE_SIZE: int = 17
const TEXT_SIZE: int = 15
const TITLE_COLOR: Color = Color(0.9, 0.82, 0.62, 1.0)
const LABEL_COLOR: Color = Color(0.72, 0.7, 0.66, 1.0)
const VALUE_COLOR: Color = Color(0.96, 0.95, 0.92, 1.0)
const EARNED_COLOR: Color = Color(1.0, 0.9, 0.55, 1.0)
## The rows of the table: the keys of the scoreboard entry ([method ScoreboardPanel.build_entries]), in order.
const ROWS: PackedStringArray = ["kills", "assists", "deaths", "gate_damage", "circle_seconds", "merits"]

var _client: NetClient = null
var _outcome: int = Outcome.RESET
var _fort_name: String = ""
var _realm_name: String = ""
var _entry: Dictionary = {}
# Seconds until the pending report shows (< 0 = none) and until the shown one closes (< 0 = not shown).
var _delay_left: float = -1.0
var _show_left: float = -1.0
var _pending_outcome: int = Outcome.RESET
var _pending_realm: int = 0
var _earned_xp: int = 0
var _earned_gold: int = 0
var _earned_merits: int = 0
var _shown_count: int = 0
var _title: Label = null
var _earned_title: Label = null
var _earned_value: Label = null
var _name_labels: Array[Label] = []
var _value_labels: Array[Label] = []


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	name = "BattleReport"
	visible = false
	custom_minimum_size = Vector2(WIDTH, 0.0)
	var style := StyleBoxFlat.new()
	style.bg_color = UIPalette.PANEL_BG
	style.border_color = UIPalette.BORDER
	style.set_border_width_all(1)
	style.set_corner_radius_all(3)
	style.content_margin_left = 14.0
	style.content_margin_right = 14.0
	style.content_margin_top = 10.0
	style.content_margin_bottom = 12.0
	add_theme_stylebox_override("panel", style)
	var column := VBoxContainer.new()
	column.mouse_filter = Control.MOUSE_FILTER_IGNORE
	column.add_theme_constant_override("separation", 3)
	add_child(column)
	_title = _make_label(TITLE_SIZE, TITLE_COLOR, true)
	_title.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	column.add_child(_title)
	var rule := ColorRect.new()
	rule.mouse_filter = Control.MOUSE_FILTER_IGNORE
	rule.color = Color(UIPalette.BORDER_LIGHT.r, UIPalette.BORDER_LIGHT.g, UIPalette.BORDER_LIGHT.b, 0.5)
	rule.custom_minimum_size = Vector2(0.0, 1.0)
	column.add_child(rule)
	var grid := GridContainer.new()
	grid.mouse_filter = Control.MOUSE_FILTER_IGNORE
	grid.columns = 2
	grid.add_theme_constant_override("h_separation", 12)
	grid.add_theme_constant_override("v_separation", 2)
	column.add_child(grid)
	for key: String in ROWS:
		var name_label: Label = _make_label(TEXT_SIZE, LABEL_COLOR, false)
		name_label.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		grid.add_child(name_label)
		var value_label: Label = _make_label(TEXT_SIZE, VALUE_COLOR, true)
		value_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_RIGHT
		# The figures are the scoreboard's, formatted as it formats them (not translated text).
		L10n.raw(value_label)
		grid.add_child(value_label)
		_name_labels.append(name_label)
		_value_labels.append(value_label)
	var earned_row := HBoxContainer.new()
	earned_row.mouse_filter = Control.MOUSE_FILTER_IGNORE
	column.add_child(earned_row)
	_earned_title = _make_label(TEXT_SIZE, LABEL_COLOR, false)
	_earned_title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	earned_row.add_child(_earned_title)
	_earned_value = _make_label(TEXT_SIZE, EARNED_COLOR, true)
	_earned_value.horizontal_alignment = HORIZONTAL_ALIGNMENT_RIGHT
	earned_row.add_child(_earned_value)


func _ready() -> void:
	# Top right, under the kill feed.
	anchor_left = 1.0
	anchor_right = 1.0
	anchor_top = 0.0
	anchor_bottom = 0.0
	offset_left = -RIGHT_MARGIN - WIDTH
	offset_right = -RIGHT_MARGIN
	offset_top = TOP_MARGIN
	offset_bottom = TOP_MARGIN
	grow_horizontal = Control.GROW_DIRECTION_BEGIN
	grow_vertical = Control.GROW_DIRECTION_END
	_refresh_texts()


func _process(delta: float) -> void:
	advance(delta)


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and is_node_ready():
		_refresh_texts()


## Connects the report to [param client]: the war notices start it and its scoreboard gives it the figures.
func bind(client: NetClient) -> void:
	_client = client
	if not client.war_event.is_connected(on_war_event):
		client.war_event.connect(on_war_event)


## A war notice at its draw tick: a fort captured or reset starts the countdown to the report.
func on_war_event(event: NetMessages.EntityEvent) -> void:
	if event == null:
		return
	var own_realm: int = _own_realm()
	if event.war_event == WarEvents.FORT_CAPTURED:
		_pending_outcome = Outcome.CAPTURED_BY_REALM if event.war_realm == own_realm and own_realm != NetProtocol.Realm.NONE \
				else Outcome.CAPTURED_BY_OTHER
	elif event.war_event == WarEvents.FORT_RESET:
		_pending_outcome = Outcome.RESET
	else:
		return
	_pending_realm = event.war_realm
	_delay_left = DELAY_SECONDS


## What the player earned: XP, gold and merits (from the progress and wallet messages), summed until the next report.
func add_gain(xp: int, gold: int, merits: int = 0) -> void:
	_earned_xp += maxi(xp, 0)
	_earned_gold += maxi(gold, 0)
	_earned_merits += maxi(merits, 0)


## Advances the countdown and the life of the report by [param delta] seconds.
func advance(delta: float) -> void:
	if _delay_left >= 0.0:
		_delay_left -= delta
		if _delay_left < 0.0:
			_delay_left = -1.0
			_show_pending()
	if _show_left >= 0.0:
		_show_left -= delta
		if _show_left < 0.0:
			_show_left = -1.0
			visible = false
		else:
			modulate.a = clampf(_show_left / FADE_SECONDS, 0.0, 1.0)


## Shows the report for [param entry] (an entry of [method ScoreboardPanel.build_entries]) now, without the wait.
## Returns false (showing nothing) if there is nothing to report.
func show_report(outcome: int, fort_name: String, realm_name: String, entry: Dictionary) -> bool:
	if entry.is_empty() or not has_activity(entry, _earned_xp, _earned_gold, _earned_merits):
		return false
	_outcome = outcome
	_fort_name = fort_name
	_realm_name = realm_name
	_entry = entry.duplicate()
	_entry["earned_xp"] = _earned_xp
	_entry["earned_gold"] = _earned_gold
	_entry["earned_merits"] = _earned_merits
	_refresh_texts()
	_show_left = HOLD_SECONDS
	modulate.a = 1.0
	visible = true
	_shown_count += 1
	_earned_xp = 0
	_earned_gold = 0
	_earned_merits = 0
	return true


## true if there is something to tell: any figure of the row, or any XP, gold or merits earned.
static func has_activity(entry: Dictionary, earned_xp: int, earned_gold: int, earned_merits: int = 0) -> bool:
	if earned_xp > 0 or earned_gold > 0 or earned_merits > 0:
		return true
	for key: String in ROWS:
		if int(entry.get(key, 0)) > 0:
			return true
	return false


## The six cells of the table, in the order of [constant ROWS], as the scoreboard formats them.
static func cells_of(entry: Dictionary) -> PackedStringArray:
	var cells := PackedStringArray()
	for key: String in ROWS:
		if key == "circle_seconds":
			cells.append(ScoreboardPanel.format_time(int(entry.get(key, 0))))
		else:
			cells.append(ScoreboardPanel.format_count(int(entry.get(key, 0))))
	return cells


# --- Readout ----------------------------------------------------------------------------------

func is_report_shown() -> bool:
	return visible and _show_left >= 0.0


## true while the report is waiting for its delay to end.
func is_pending() -> bool:
	return _delay_left >= 0.0


## How many reports have been shown.
func get_shown_count() -> int:
	return _shown_count


## The values of the table as drawn (same order as [constant ROWS]).
func get_value_texts() -> PackedStringArray:
	var values := PackedStringArray()
	for label: Label in _value_labels:
		values.append(label.text)
	return values


func get_title_text() -> String:
	return _title.text


func get_earned_text() -> String:
	return _earned_value.text


## Name of the row [param key] in the player's language.
static func row_title(key: String) -> String:
	match key:
		"kills":
			return L10n.t("Kills", &"battle_report")
		"assists":
			return L10n.t("Assists", &"battle_report")
		"deaths":
			return L10n.t("Deaths", &"battle_report")
		"gate_damage":
			return L10n.t("Gate damage", &"battle_report")
		"circle_seconds":
			return L10n.t("Time in the circle", &"battle_report")
		"merits":
			return L10n.t("Merits", &"battle_report")
	return key


# --- Internal ---------------------------------------------------------------------------------

func _make_label(font_size: int, color: Color, bold: bool) -> Label:
	var label := Label.new()
	label.mouse_filter = Control.MOUSE_FILTER_IGNORE
	label.add_theme_font_override("font", UIFonts.body_semibold() if bold else UIFonts.body())
	label.add_theme_font_size_override("font_size", font_size)
	label.add_theme_color_override("font_color", color)
	return label


func _own_realm() -> int:
	return _client.get_config().realm if is_instance_valid(_client) and _client.get_config() != null \
			else NetProtocol.Realm.NONE


# The countdown ended: builds the report from the client's scoreboard and the fort's name.
func _show_pending() -> void:
	if not is_instance_valid(_client):
		return
	var row: NetMessages.ScoreRow = _client.get_scoreboard().get_row(_client.get_net_id())
	if row == null:
		return
	var rows: Array[NetMessages.ScoreRow] = [row]
	var entries: Array[Dictionary] = ScoreboardPanel.build_entries(rows, _client.get_directory(), _client.get_net_id())
	var fort_name: String = ""
	var view: FortressView = _client.get_fortress_view()
	if view != null:
		var definition: FortressDefinition = view.get_definition(view.get_primary_id())
		fort_name = definition.display_name if definition != null else ""
	if fort_name.is_empty():
		fort_name = WarEvents.DEFAULT_FORTRESS_NAME
	show_report(_pending_outcome, fort_name, NetProtocol.realm_display_name(_pending_realm), entries[0])


func _refresh_texts() -> void:
	if _title == null:
		return
	match _outcome:
		Outcome.CAPTURED_BY_REALM:
			_title.text = L10n.tf("{fort}: captured by your realm", {"fort": _fort_name})
		Outcome.CAPTURED_BY_OTHER:
			_title.text = L10n.tf("{fort}: captured by {realm}", {"realm": _realm_name, "fort": _fort_name})
		_:
			_title.text = L10n.tf("{fort}: free again", {"fort": _fort_name})
	for i: int in ROWS.size():
		_name_labels[i].text = row_title(ROWS[i])
	var cells: PackedStringArray = cells_of(_entry)
	for i: int in _value_labels.size():
		_value_labels[i].text = cells[i]
	_earned_title.text = L10n.t("Earned", &"battle_report")
	_earned_value.text = _earned_text()


# "+300 XP +20 gold +15 merits" of what was summed for this report (kept in [member _entry] when shown).
func _earned_text() -> String:
	var xp: int = int(_entry.get("earned_xp", 0))
	var gold: int = int(_entry.get("earned_gold", 0))
	var merits: int = int(_entry.get("earned_merits", 0))
	var parts := PackedStringArray()
	if xp > 0:
		parts.append(L10n.tf("+{amount} XP", {"amount": L10n.format_int(xp)}))
	if gold > 0:
		parts.append(L10n.tf("+{amount} gold", {"amount": L10n.format_int(gold)}))
	if merits > 0:
		parts.append(L10n.tfn("+{amount} merit", "+{amount} merits", merits, {"amount": L10n.format_int(merits)}))
	return " ".join(parts) if not parts.is_empty() else "-"
