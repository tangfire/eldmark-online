class_name GameMenu
extends UIWindow
## The game menu (UI-06): what Esc opens in the world when no window is open. Continue, Settings (the F10 window),
## Stuck, Disconnect and Quit, and a small ping indicator.
## [br][br]
## It is a [UIWindow] registered in the [UIRoot] stack as a window to operate: it frees the cursor, the character stands
## still while it is open and Esc closes it. The buttons only emit signals; [UIRoot] and [OnlineMain] do the work.
## [br]- [b]Stuck[/b] ([UnstuckChannel]) shows its state under the button: ready, channeling, cooling down or not available
## in combat.
## [br]- [b]Disconnect[/b] says, under the button, when the character would stay in the zone because the player is in
## combat (GUE-41).
## [br]- Without a network client (the offline sandbox) only Continue, Settings and Quit are offered and there is no ping.
## [br][br]
## Texts go through [L10n]. Client only.

signal settings_requested
signal zones_requested
signal friends_requested
signal unstuck_requested
signal disconnect_requested
signal quit_requested

const WINDOW_WIDTH: float = 360.0
const REFRESH_SECONDS: float = 0.25

var _client: NetClient = null
var _unstuck: UnstuckChannel = null
var _continue_button: Button = null
var _settings_button: Button = null
var _zones_button: Button = null
var _friends_button: Button = null
var _stuck_button: Button = null
var _stuck_note: Label = null
var _disconnect_button: Button = null
var _disconnect_note: Label = null
var _quit_button: Button = null
var _ping_label: Label = null
var _refresh_left: float = 0.0


func _init() -> void:
	super()
	L10n.bind(self, "Game menu", &"", &"window_title")
	custom_minimum_size = Vector2(WINDOW_WIDTH, 0.0)
	get_content().add_theme_constant_override(&"separation", 8)
	_continue_button = _add_button(close)
	L10n.bind(_continue_button, "Continue", &"menu")
	_settings_button = _add_button(settings_requested.emit)
	L10n.bind(_settings_button, "Settings", &"menu")
	# Zone switch entry (M6-1A): opens the zone list; OnlineMain owns the
	# flow behind it.
	_zones_button = _add_button(zones_requested.emit)
	L10n.bind(_zones_button, "Zone switch", &"menu")
	# Friends & blocks entry (M6-2A §6): online only, like the zone switch.
	_friends_button = _add_button(friends_requested.emit)
	L10n.bind(_friends_button, "Friends", &"menu")
	_stuck_button = _add_button(unstuck_requested.emit)
	# TRANSLATORS: game menu button that takes a stuck character to a safe point.
	L10n.bind(_stuck_button, "Stuck", &"menu")
	_stuck_note = _add_note()
	_disconnect_button = _add_button(disconnect_requested.emit)
	L10n.bind(_disconnect_button, "Disconnect", &"menu")
	_disconnect_note = _add_note()
	_quit_button = _add_button(quit_requested.emit)
	L10n.bind(_quit_button, "Quit the game", &"menu")
	get_content().add_child(HSeparator.new())
	_ping_label = Label.new()
	_ping_label.theme_type_variation = &"DimLabel"
	_ping_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_RIGHT
	get_content().add_child(_ping_label)
	var chain: Array[Control] = [_continue_button, _settings_button, _zones_button,
			_friends_button, _stuck_button, _disconnect_button, _quit_button]
	UIFocus.chain_vertical(chain)
	_refresh_texts()


func _process(delta: float) -> void:
	if not is_open():
		return
	_refresh_left -= delta
	if _refresh_left <= 0.0:
		_refresh_left = REFRESH_SECONDS
		_refresh_texts()


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and _ping_label != null:
		_refresh_texts()


## Connects the menu to the session: its network client (null offline) and the stuck command's state.
func bind(client: NetClient, unstuck: UnstuckChannel) -> void:
	if is_instance_valid(_unstuck) and _unstuck.changed.is_connected(_refresh_texts):
		_unstuck.changed.disconnect(_refresh_texts)
	_client = client
	_unstuck = unstuck
	if is_instance_valid(_unstuck):
		_unstuck.changed.connect(_refresh_texts)
	_refresh_texts()


func open() -> void:
	_refresh_texts()
	super()


## The buttons, in order: Continue, Settings, Zone switch, Friends, Stuck, Disconnect, Quit.
func get_buttons() -> Array[Button]:
	return [_continue_button, _settings_button, _zones_button, _friends_button,
			_stuck_button, _disconnect_button, _quit_button]


func get_continue_button() -> Button:
	return _continue_button


func get_settings_button() -> Button:
	return _settings_button


func get_zones_button() -> Button:
	return _zones_button


func get_friends_button() -> Button:
	return _friends_button


func get_stuck_button() -> Button:
	return _stuck_button


func get_stuck_note() -> Label:
	return _stuck_note


func get_disconnect_button() -> Button:
	return _disconnect_button


func get_disconnect_note() -> Label:
	return _disconnect_note


func get_quit_button() -> Button:
	return _quit_button


func get_ping_label() -> Label:
	return _ping_label


## The text under the Stuck button for the state of [param channel] ([code]Reply[/code] and [code]State[/code] of
## [UnstuckChannel]); empty if there is nothing to say. Public so the tests and the bench read the same sentence.
static func stuck_text(channel: UnstuckChannel, in_combat: bool) -> String:
	if channel == null:
		return ""
	match channel.get_state():
		UnstuckChannel.State.ASKING:
			return L10n.t("Asking the server…", &"stuck")
		UnstuckChannel.State.CHANNELING:
			return L10n.tf("Channeling: {seconds} s left. Damage interrupts it.",
					{"seconds": ceili(channel.get_channel_left())}, &"stuck")
		UnstuckChannel.State.COOLDOWN:
			return L10n.tf("Available again in {time}", {"time": clock_text(channel.get_cooldown_left())}, &"stuck")
	if in_combat:
		return L10n.t("Not available in combat", &"stuck")
	match channel.get_last_reply():
		UnstuckChannel.Reply.INTERRUPTED:
			return L10n.t("Interrupted. You can try again.", &"stuck")
		UnstuckChannel.Reply.DEAD:
			return L10n.t("Not available while dead", &"stuck")
	return L10n.tf("Takes you to a safe point of your realm after {seconds} s without combat",
			{"seconds": int(UnstuckChannel.CHANNEL_SECONDS)}, &"stuck")


## [param seconds] as minutes and seconds, "4:32".
static func clock_text(seconds: float) -> String:
	var total: int = maxi(ceili(seconds), 0)
	return "%d:%02d" % [total / 60, total % 60]


func _add_button(callback: Callable) -> Button:
	var button: Button = Button.new()
	button.focus_mode = Control.FOCUS_ALL
	button.custom_minimum_size = Vector2(0.0, 40.0)
	button.pressed.connect(callback)
	get_content().add_child(button)
	return button


func _add_note() -> Label:
	var note: Label = Label.new()
	note.theme_type_variation = &"DimLabel"
	note.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	note.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	get_content().add_child(note)
	return note


# Rewrites the texts that depend on the session: what is offered, the notes under the buttons and the ping.
func _refresh_texts() -> void:
	if _ping_label == null:
		return
	var online: bool = is_instance_valid(_client)
	var in_world: bool = online and _client.get_state() == NetClient.State.IN_WORLD
	var in_combat: bool = in_world and _client.is_in_combat()
	_stuck_button.visible = online
	_zones_button.visible = online
	_friends_button.visible = online
	_disconnect_button.visible = online
	_ping_label.visible = online
	var stuck_text_now: String = stuck_text(_unstuck, in_combat) if online else ""
	_stuck_note.text = stuck_text_now
	_stuck_note.visible = online and not stuck_text_now.is_empty()
	var channel_busy: bool = is_instance_valid(_unstuck) and _unstuck.get_state() != UnstuckChannel.State.IDLE
	_stuck_button.disabled = not in_world or in_combat or channel_busy
	_zones_button.disabled = not in_world
	_friends_button.disabled = not in_world
	var leave_text: String = ""
	if in_combat:
		leave_text = L10n.tf("In combat: your character stays {seconds} s in the zone after you leave",
				{"seconds": int(UIRoot.COMBAT_LEAVE_SECONDS)}, &"leave")
	_disconnect_note.text = leave_text
	_disconnect_note.visible = not leave_text.is_empty()
	if in_world:
		var transport: NetTransport = _client.get_transport()
		var rtt: float = transport.get_rtt_ms(NetClient.SERVER_PEER_ID) if transport != null else 0.0
		_ping_label.text = L10n.tf("Ping: {ms} ms", {"ms": roundi(rtt)}, &"ping")
	else:
		_ping_label.text = L10n.t("Ping: not connected", &"ping")
