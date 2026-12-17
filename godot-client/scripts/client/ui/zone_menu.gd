class_name ZoneMenu
extends UIWindow
## Zone selection for the manual switch (M6-1A): the current zone, every
## registry entry with its capacity and status (live, draining, lost, full)
## and one switch button per reachable zone. The whole window runs through
## [ZoneSwitchFlow] — the same business path the E2E driver uses — so the
## menu, its feedback stages and the tests all see one implementation.
## [br][br]
## Double clicks cannot start two switches: the buttons disable while the
## flow is busy and [ZoneSwitchFlow] rejects a concurrent operation. When a
## failed switch finds the old session gone too, the window offers the two
## ways back: log in again or leave to the character/realm choice.
## [br][br]
## Texts go through [L10n] (context [code]zone_menu[/code]). Client only.

signal relogin_requested
signal reselect_requested

const WINDOW_WIDTH: float = 460.0
const STATUS_CONTEXT: StringName = &"zone_menu"
## Colors of the status word (language-neutral).
const COLOR_LIVE: Color = Color(0.55, 0.85, 0.55)
const COLOR_DRAINING: Color = Color(0.9, 0.8, 0.45)
const COLOR_LOST: Color = Color(0.9, 0.5, 0.5)

var _flow: ZoneSwitchFlow = null
var _online: Node = null
var _current_label: Label = null
var _rows_box: VBoxContainer = null
var _refresh_button: Button = null
var _status_label: Label = null
var _recovery_box: HBoxContainer = null
var _relogin_button: Button = null
var _reselect_button: Button = null
## Rows currently rendered: [{entry, button}] so busy state can be applied
## to every switch button at once.
var _rows: Array[Dictionary] = []
var _refreshing: bool = false


func _init() -> void:
	super()
	L10n.bind(self, "Zones", &"", &"window_title")
	custom_minimum_size = Vector2(WINDOW_WIDTH, 0.0)
	get_content().add_theme_constant_override(&"separation", 6)
	_current_label = Label.new()
	_current_label.theme_type_variation = &"DimLabel"
	get_content().add_child(_current_label)
	_rows_box = VBoxContainer.new()
	_rows_box.add_theme_constant_override(&"separation", 4)
	get_content().add_child(_rows_box)
	_refresh_button = Button.new()
	_refresh_button.focus_mode = Control.FOCUS_ALL
	_refresh_button.custom_minimum_size = Vector2(0.0, 34.0)
	_refresh_button.pressed.connect(_on_refresh_pressed)
	L10n.bind(_refresh_button, "Refresh", &"zone_menu")
	get_content().add_child(_refresh_button)
	_status_label = Label.new()
	_status_label.theme_type_variation = &"DimLabel"
	_status_label.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	get_content().add_child(_status_label)
	_recovery_box = HBoxContainer.new()
	_recovery_box.add_theme_constant_override(&"separation", 8)
	_recovery_box.visible = false
	get_content().add_child(_recovery_box)
	_relogin_button = Button.new()
	_relogin_button.custom_minimum_size = Vector2(0.0, 34.0)
	_relogin_button.pressed.connect(func() -> void: relogin_requested.emit())
	L10n.bind(_relogin_button, "Retry", &"connection")
	_recovery_box.add_child(_relogin_button)
	_reselect_button = Button.new()
	_reselect_button.custom_minimum_size = Vector2(0.0, 34.0)
	_reselect_button.pressed.connect(func() -> void: reselect_requested.emit())
	L10n.bind(_reselect_button, "Back", &"connection")
	_recovery_box.add_child(_reselect_button)


## Connects the window to the session's switch flow (one per [OnlineMain]).
func bind(flow: ZoneSwitchFlow, online: Node) -> void:
	if _flow != null and _flow.stage_changed.is_connected(_on_stage_changed):
		_flow.stage_changed.disconnect(_on_stage_changed)
	_flow = flow
	_online = online
	if _flow != null:
		_flow.stage_changed.connect(_on_stage_changed)


func open() -> void:
	super()
	_recovery_box.visible = false
	# The previous open's rows must not linger: they would satisfy a
	# rows-ready wait before this open's registry answer lands, and the
	# click would go to buttons this refresh is about to free (M6-1A
	# manual probe, second leg).
	_render_rows([])
	_refresh_zones()


func get_current_label() -> Label:
	return _current_label


func get_status_label() -> Label:
	return _status_label


func get_refresh_button() -> Button:
	return _refresh_button


func get_recovery_box() -> HBoxContainer:
	return _recovery_box


func get_relogin_button() -> Button:
	return _relogin_button


func get_reselect_button() -> Button:
	return _reselect_button


## The rendered rows' switch buttons, in order (tests drive these).
func get_switch_buttons() -> Array[Button]:
	var out: Array[Button] = []
	for row: Dictionary in _rows:
		out.append(row["button"])
	return out


## The rendered zone ids, in order.
func get_zone_ids() -> Array:
	var out: Array = []
	for row: Dictionary in _rows:
		out.append(str((row["entry"] as Dictionary).get("zone_id", "")))
	return out


# --- Data ---------------------------------------------------------------------

func _on_refresh_pressed() -> void:
	_refresh_zones()


## Re-reads the registry and rebuilds the rows. A failed listing keeps the
## window usable (the status line says so; the old rows stay visible).
func _refresh_zones() -> void:
	if _flow == null or _refreshing:
		return
	_refreshing = true
	_refresh_button.disabled = true
	if _online != null:
		_current_label.text = L10n.tf("Current zone: {zone}",
				{"zone": str(_online._zone_id)}, &"zone_menu")
	var result: Dictionary = await _flow.list_zones()
	_refreshing = false
	if not is_instance_valid(self) or not is_open():
		return
	_refresh_button.disabled = false
	if not bool(result.get("ok", false)):
		_status_label.text = L10n.tf("Zone list unavailable: {reason}",
				{"reason": str(result.get("error", ""))}, &"zone_menu")
		return
	_status_label.text = ""
	_render_rows(result.get("zones", []))


func _render_rows(zones: Array) -> void:
	for child: Node in _rows_box.get_children():
		child.free()
	_rows.clear()
	for entry: Dictionary in zones:
		var row: HBoxContainer = HBoxContainer.new()
		row.add_theme_constant_override(&"separation", 8)
		var name_label: Label = Label.new()
		name_label.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		name_label.text = str(entry.get("zone_id", ""))
		row.add_child(name_label)
		var capacity: Label = Label.new()
		capacity.text = "%d/%d" % [int(entry.get("sessions", 0)),
				int(entry.get("max_players", 0))]
		row.add_child(capacity)
		var status: Label = Label.new()
		status.custom_minimum_size = Vector2(80.0, 0.0)
		status.text = _status_text(entry)
		status.add_theme_color_override(&"font_color", _status_color(entry))
		row.add_child(status)
		var button: Button = Button.new()
		button.custom_minimum_size = Vector2(96.0, 32.0)
		L10n.bind(button, "Switch", &"zone_menu")
		var zone_id: String = str(entry.get("zone_id", ""))
		button.pressed.connect(_on_switch_pressed.bind(zone_id))
		row.add_child(button)
		button.disabled = not bool(entry.get("switchable", false)) \
				or (_flow != null and _flow.is_busy())
		_rows_box.add_child(row)
		_rows.append({"entry": entry, "button": button})


func _status_text(entry: Dictionary) -> String:
	if bool(entry.get("current", false)):
		return L10n.t("Current", &"zone_menu")
	if bool(entry.get("full", false)) and str(entry.get("status", "")) == "live":
		return L10n.t("Full", &"zone_menu")
	match str(entry.get("status", "")):
		"live":
			return L10n.t("Available", &"zone_menu")
		"draining":
			return L10n.t("Draining", &"zone_menu")
		"lost":
			return L10n.t("Lost", &"zone_menu")
	return str(entry.get("status", ""))


func _status_color(entry: Dictionary) -> Color:
	if bool(entry.get("full", false)) or str(entry.get("status", "")) == "lost":
		return COLOR_LOST
	if str(entry.get("status", "")) == "draining":
		return COLOR_DRAINING
	return COLOR_LIVE


# --- Switching ----------------------------------------------------------------

func _on_switch_pressed(zone_id: String) -> void:
	if _flow == null:
		return
	if _flow.is_busy():
		# Double click / second attempt while one runs: one switch at a time.
		_status_label.text = L10n.t("A switch is already in progress", &"zone_menu")
		return
	_set_rows_disabled(true)
	_recovery_box.visible = false
	var result: Dictionary = await _flow.switch_zone(zone_id)
	if not is_instance_valid(self):
		return
	_set_rows_disabled(false)
	if bool(result.get("ok", false)):
		_status_label.text = L10n.t("Zone switch complete", &"zone_menu")
		close()
		return
	_status_label.text = L10n.tf("Zone switch failed: {reason}",
			{"reason": str(result.get("error", ""))}, &"zone_menu")
	# The old zone is gone too — dead socket or silent registry entry —:
	# offer the ways back instead of pretending the restored session lives.
	if _flow.old_session_lost() or await _flow.old_zone_unreachable():
		_recovery_box.visible = true


func _on_stage_changed(stage: String, detail: String) -> void:
	if not is_open() or not is_instance_valid(self):
		return
	match stage:
		ZoneSwitchFlow.STAGE_SAVING:
			_status_label.text = L10n.t("Saving your character…", &"zone_menu")
		ZoneSwitchFlow.STAGE_TICKET:
			_status_label.text = L10n.t("Connecting to the zone…", &"zone_menu")
		ZoneSwitchFlow.STAGE_SWITCHING:
			_status_label.text = L10n.tf("Switching to {zone}…",
					{"zone": detail}, &"zone_menu")
		ZoneSwitchFlow.STAGE_DONE:
			_status_label.text = L10n.t("Zone switch complete", &"zone_menu")
		ZoneSwitchFlow.STAGE_FAILED:
			_status_label.text = L10n.tf("Zone switch failed: {reason}",
					{"reason": detail}, &"zone_menu")


func _set_rows_disabled(disabled: bool) -> void:
	for row: Dictionary in _rows:
		var button: Button = row["button"]
		var entry: Dictionary = row["entry"]
		button.disabled = disabled or not bool(entry.get("switchable", false))
	_refresh_button.disabled = disabled
