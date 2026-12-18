extends TestCase
## Tests of the session screens (UI-06, GUE-41, MUN-41): the game menu, the stuck command's channel and its bar, the loading
## screen and the connection notice, and the /stuck and /atascado chat commands. A fake client stands in for the network.

## A client that is in the world and says what the test tells it to.
class FakeClient extends NetClient:
	var in_world: bool = true
	var combat: bool = false
	var sent: int = 0

	func get_state() -> NetClient.State:
		return NetClient.State.IN_WORLD if in_world else NetClient.State.IDLE

	func is_in_combat() -> bool:
		return combat

	func send_unstuck() -> bool:
		sent += 1
		return true


var _nodes: Array[Node] = []


func before_each() -> void:
	InputBindings.ensure_defaults()
	UISounds.reset()


func after_each() -> void:
	for index: int in range(_nodes.size() - 1, -1, -1):
		var node: Node = _nodes[index]
		if is_instance_valid(node):
			if node.get_parent() != null:
				node.get_parent().remove_child(node)
			node.free()
	_nodes.clear()
	UISounds.reset()
	await wait_process_frames(1)


func _add(node: Node) -> Node:
	tree.root.add_child(node)
	_nodes.append(node)
	return node


func _client() -> FakeClient:
	var client: FakeClient = FakeClient.new()
	_nodes.append(client)
	return client


func _channel(client: FakeClient) -> UnstuckChannel:
	var channel: UnstuckChannel = UnstuckChannel.new()
	_add(channel)
	channel.bind(client)
	return channel


# --- Stuck: the channel ---------------------------------------------------------------------------

func test_the_channel_matches_the_servers_constants() -> void:
	assert_eq(int(UnstuckChannel.CHANNEL_SECONDS * 60.0), UnstuckTracker.CHANNEL_TICKS, "10 s of channel")
	assert_eq(int(UnstuckChannel.COOLDOWN_SECONDS * 60.0), UnstuckTracker.COOLDOWN_TICKS, "5 minutes of cooldown")


func test_the_servers_notices_are_understood() -> void:
	var cases: Array[Array] = [
		["/atascado: te llevaré al punto más cercano de tu reino en 10 s si no entras en combate",
				UnstuckChannel.Reply.STARTED],
		["/atascado: no se puede usar en combate", UnstuckChannel.Reply.IN_COMBAT],
		["/atascado: disponible de nuevo en 272 s", UnstuckChannel.Reply.COOLDOWN],
		["/atascado: ya lo estás usando", UnstuckChannel.Reply.ALREADY],
		["/atascado: no se puede usar estando muerto", UnstuckChannel.Reply.DEAD],
		["/atascado: interrumpido", UnstuckChannel.Reply.INTERRUPTED],
		["/atascado: ya estás en un punto seguro de tu reino", UnstuckChannel.Reply.DONE],
		["Cualquier otro aviso", UnstuckChannel.Reply.NONE],
		["otra cosa: te llevaré", UnstuckChannel.Reply.NONE],
	]
	for case: Array in cases:
		assert_eq(UnstuckChannel.classify(String(case[0]))["reply"], case[1], String(case[0]))
	assert_eq(UnstuckChannel.classify("/atascado: disponible de nuevo en 272 s")["seconds"], 272, "the cooldown that remains")


func test_a_request_channels_for_ten_seconds_then_cools_down() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	assert_true(channel.request(), "the request goes out")
	assert_eq(client.sent, 1)
	assert_eq(channel.get_state(), UnstuckChannel.State.ASKING)
	assert_false(channel.request(), "a second one while it waits is not sent")
	assert_eq(client.sent, 1)
	channel.on_notice_text("/atascado: te llevaré al punto más cercano de tu reino en 10 s si no entras en combate")
	assert_eq(channel.get_state(), UnstuckChannel.State.CHANNELING)
	channel.advance(4.0)
	assert_near(channel.get_progress(), 0.4, 0.001, "the bar fills with time")
	assert_near(channel.get_channel_left(), 6.0, 0.001)
	channel.on_notice_text("/atascado: ya estás en un punto seguro de tu reino")
	assert_eq(channel.get_state(), UnstuckChannel.State.COOLDOWN, "completing it starts the cooldown")
	assert_near(channel.get_cooldown_left(), UnstuckChannel.COOLDOWN_SECONDS, 0.001)
	channel.advance(100.0)
	assert_near(channel.get_cooldown_left(), UnstuckChannel.COOLDOWN_SECONDS - 100.0, 0.001, "and it counts down")
	var refusals: Array[int] = []
	channel.refused.connect(func(reply: int) -> void: refusals.append(reply))
	assert_false(channel.request(), "no request during the cooldown")
	assert_eq(refusals, [UnstuckChannel.Reply.COOLDOWN] as Array[int])
	assert_eq(client.sent, 1, "and nothing is sent")
	channel.advance(UnstuckChannel.COOLDOWN_SECONDS)
	assert_eq(channel.get_state(), UnstuckChannel.State.IDLE, "the cooldown ends")
	assert_true(channel.request(), "and it can be used again")


func test_damage_interrupts_the_channel_and_it_can_be_retried() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	channel.request()
	channel.on_notice_text("/atascado: te llevaré al punto más cercano de tu reino en 10 s si no entras en combate")
	channel.advance(3.0)
	client.notice_received.emit(NetProtocol.NoticeCode.INFO, ServerMessages.legacy("/atascado: interrumpido"))
	assert_eq(channel.get_state(), UnstuckChannel.State.IDLE, "an interruption ends the channel")
	assert_eq(channel.get_last_reply(), UnstuckChannel.Reply.INTERRUPTED)
	assert_eq(channel.get_cooldown_left(), 0.0, "without a cooldown")
	assert_true(channel.request(), "and it can be asked again")


func test_in_combat_nothing_is_sent_and_the_reason_is_given() -> void:
	var client: FakeClient = _client()
	client.combat = true
	var channel: UnstuckChannel = _channel(client)
	var refusals: Array[int] = []
	channel.refused.connect(func(reply: int) -> void: refusals.append(reply))
	assert_false(channel.request())
	assert_eq(client.sent, 0, "the server would refuse it too")
	assert_eq(refusals, [UnstuckChannel.Reply.IN_COMBAT] as Array[int])
	assert_true(UnstuckChannel.refusal_text(UnstuckChannel.Reply.IN_COMBAT).contains("combat"))


func test_a_server_cooldown_reply_starts_the_countdown_with_what_remains() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	channel.request()
	channel.on_notice_text("/atascado: disponible de nuevo en 123 s")
	assert_eq(channel.get_state(), UnstuckChannel.State.COOLDOWN)
	assert_near(channel.get_cooldown_left(), 123.0, 0.001)


func test_no_answer_or_a_lost_end_gives_up_without_a_cooldown() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	channel.request()
	channel.advance(UnstuckChannel.ANSWER_TIMEOUT_SECONDS + 0.1)
	assert_eq(channel.get_state(), UnstuckChannel.State.IDLE, "no answer in time: back to idle")
	channel.request()
	channel.on_notice_text("/atascado: te llevaré al punto más cercano de tu reino en 10 s si no entras en combate")
	channel.advance(UnstuckChannel.CHANNEL_SECONDS + UnstuckChannel.END_GRACE_SECONDS + 0.1)
	assert_eq(channel.get_state(), UnstuckChannel.State.IDLE, "an end that never arrives: back to idle")


func test_the_bar_shows_only_while_channeling_and_fills() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	var bar: UnstuckBar = UnstuckBar.new()
	_add(bar)
	bar.bind(channel)
	assert_false(bar.is_showing())
	channel.request()
	assert_false(bar.is_showing(), "not while only asking")
	channel.on_notice_text("/atascado: te llevaré al punto más cercano de tu reino en 10 s si no entras en combate")
	assert_true(bar.is_showing(), "the bar appears with the channel")
	channel.advance(2.5)
	assert_near(bar.get_bar().value, 0.25, 0.001)
	assert_true(bar.get_title_label().text.contains("8"), "with the seconds left: %s" % bar.get_title_label().text)
	channel.on_notice_text("/atascado: interrumpido")
	assert_false(bar.is_showing(), "and goes when it is interrupted")


# --- Game menu ----------------------------------------------------------------------------------------

func _menu_with(client: FakeClient, channel: UnstuckChannel) -> GameMenu:
	var menu: GameMenu = GameMenu.new()
	_add(menu)
	menu.bind(client, channel)
	return menu


func test_the_online_menu_offers_everything_and_shows_the_ping() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	var menu: GameMenu = _menu_with(client, channel)
	for button: Button in menu.get_buttons():
		assert_true(button.visible, "%s is offered" % button.text)
	assert_eq(menu.get_buttons().size(), 7)
	assert_eq(menu.get_continue_button().text, "Continue")
	assert_eq(menu.get_settings_button().text, "Settings")
	assert_eq(menu.get_zones_button().text, "Zone switch")
	assert_eq(menu.get_friends_button().text, "Friends")
	assert_eq(menu.get_stuck_button().text, "Stuck")
	assert_eq(menu.get_disconnect_button().text, "Disconnect")
	assert_true(menu.get_ping_label().visible)
	assert_true(menu.get_ping_label().text.begins_with("Ping"), menu.get_ping_label().text)
	assert_false(menu.get_stuck_button().disabled, "stuck is available out of combat")
	assert_false(menu.get_disconnect_note().visible, "and leaving is immediate out of combat")
	assert_false(menu.get_zones_button().disabled, "the zone list is reachable in the world")


func test_in_combat_stuck_is_off_and_disconnect_says_the_body_stays() -> void:
	var client: FakeClient = _client()
	client.combat = true
	var channel: UnstuckChannel = _channel(client)
	var menu: GameMenu = _menu_with(client, channel)
	assert_true(menu.get_stuck_button().disabled, "stuck is off in combat")
	assert_eq(menu.get_stuck_note().text, "Not available in combat")
	assert_true(menu.get_disconnect_note().visible, "Disconnect warns about the body")
	assert_true(menu.get_disconnect_note().text.contains("15"), menu.get_disconnect_note().text)


func test_the_menu_shows_the_channel_and_the_cooldown() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	var menu: GameMenu = _menu_with(client, channel)
	channel.request()
	channel.on_notice_text("/atascado: te llevaré al punto más cercano de tu reino en 10 s si no entras en combate")
	channel.advance(2.0)
	assert_true(menu.get_stuck_button().disabled, "stuck is busy while it channels")
	assert_eq(menu.get_stuck_note().text, "Channeling: 8 s left. Damage interrupts it.")
	channel.on_notice_text("/atascado: ya estás en un punto seguro de tu reino")
	assert_true(menu.get_stuck_button().disabled, "and during the cooldown")
	assert_eq(menu.get_stuck_note().text, "Available again in 5:00", "the cooldown is visible")
	channel.advance(28.0)
	assert_eq(menu.get_stuck_note().text, "Available again in 4:32")
	assert_eq(GameMenu.clock_text(272.0), "4:32")
	assert_eq(GameMenu.clock_text(0.2), "0:01", "never shows 0:00 while there is a bit left")


func test_the_menu_buttons_emit_their_signals() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	var menu: GameMenu = _menu_with(client, channel)
	var counts: Dictionary = {"settings": 0, "zones": 0, "stuck": 0,
			"disconnect": 0, "quit": 0}
	menu.settings_requested.connect(func() -> void: counts["settings"] += 1)
	menu.zones_requested.connect(func() -> void: counts["zones"] += 1)
	menu.unstuck_requested.connect(func() -> void: counts["stuck"] += 1)
	menu.disconnect_requested.connect(func() -> void: counts["disconnect"] += 1)
	menu.quit_requested.connect(func() -> void: counts["quit"] += 1)
	menu.get_settings_button().pressed.emit()
	menu.get_zones_button().pressed.emit()
	menu.get_stuck_button().pressed.emit()
	menu.get_disconnect_button().pressed.emit()
	menu.get_quit_button().pressed.emit()
	assert_eq(counts, {"settings": 1, "zones": 1, "stuck": 1, "disconnect": 1, "quit": 1})
	menu.open()
	menu.get_continue_button().pressed.emit()
	assert_false(menu.is_open(), "Continue closes it")


func test_the_menu_texts_follow_the_language_and_are_spanish_by_default_for_players() -> void:
	var client: FakeClient = _client()
	var channel: UnstuckChannel = _channel(client)
	var menu: GameMenu = _menu_with(client, channel)
	with_locale("es")
	await wait_process_frames(1)
	assert_eq(menu.get_continue_button().text, "Continuar")
	assert_eq(menu.get_settings_button().text, "Ajustes")
	assert_eq(menu.get_zones_button().text, "Cambiar de zona")
	assert_eq(menu.get_stuck_button().text, "Atascado")
	assert_eq(menu.get_disconnect_button().text, "Desconectar")
	assert_eq(menu.get_quit_button().text, "Salir del juego")
	assert_eq(menu.window_title, "Menú")
	assert_true(menu.get_stuck_note().text.begins_with("Te lleva a un punto seguro"), menu.get_stuck_note().text)


# --- Loading screen -------------------------------------------------------------------------------

func test_the_loading_screen_goes_through_its_three_phases() -> void:
	var screen: LoadingScreen = LoadingScreen.new()
	_add(screen)
	assert_false(screen.is_showing())
	screen.set_tip_index(0)
	screen.show_phase(LoadingScreen.Phase.CONNECTING, "", "127.0.0.1:24711")
	assert_true(screen.is_showing())
	assert_eq(screen.get_phase_name(), "connecting")
	assert_eq(screen.get_zone_label().text, "Eldmark", "the zone is not known yet")
	assert_eq(screen.get_phase_label().text, "Connecting to 127.0.0.1:24711…")
	assert_false(screen.get_progress_bar().visible)
	screen.show_phase(LoadingScreen.Phase.LOADING, "vado_gris")
	screen.set_progress(0.5)
	assert_eq(screen.get_phase_name(), "loading")
	assert_eq(screen.get_zone_label().text, "Vado Gris", "the zone's name")
	assert_eq(screen.get_phase_label().text, "Loading the zone… 50%")
	assert_true(screen.get_progress_bar().visible, "the bar shows only while it loads")
	assert_near(screen.get_progress_bar().value, 0.5, 0.001, "with the real progress")
	screen.show_phase(LoadingScreen.Phase.ENTERING, "vado_gris")
	assert_eq(screen.get_phase_name(), "entering")
	assert_eq(screen.get_phase_label().text, "Entering the zone…")
	assert_false(screen.get_progress_bar().visible)
	assert_true(screen.get_tip_label().text.contains(UIKeyGlyph.label_for_action(&"primary_attack")),
			"the tip names the player's real keys: %s" % screen.get_tip_label().text)
	screen.hide_screen()
	assert_false(screen.is_showing())
	assert_eq(screen.get_phase_name(), "")


func test_the_loading_screen_speaks_spanish_to_spanish_players() -> void:
	var screen: LoadingScreen = LoadingScreen.new()
	_add(screen)
	with_locale("es")
	screen.set_tip_index(1)
	screen.show_phase(LoadingScreen.Phase.LOADING, "vado_gris")
	screen.set_progress(0.25)
	await wait_process_frames(1)
	assert_eq(screen.get_phase_label().text, "Cargando la zona… 25 %")
	assert_true(screen.get_tip_label().text.begins_with("Pulsa "), screen.get_tip_label().text)
	screen.show_phase(LoadingScreen.Phase.ENTERING, "vado_gris")
	assert_eq(screen.get_phase_label().text, "Entrando en la zona…")
	assert_eq(LoadingScreen.zone_name("desconocida_x"), "desconocida x", "an unknown zone shows its id readable")


func test_every_tip_has_a_spanish_text_and_every_key_marker_is_known() -> void:
	var known: Array = LoadingScreen.TIP_ACTIONS.map(func(action: StringName) -> String: return "{%s}" % action)
	var regex: RegEx = RegEx.create_from_string("\\{[a-z_]+\\}")
	for tip: String in LoadingScreen.TIPS:
		for found: RegExMatch in regex.search_all(tip):
			assert_true(known.has(found.get_string()), "%s is a key marker the screen fills in" % found.get_string())
		assert_false(L10n.t(tip, &"loading_tip").is_empty())
	var screen: LoadingScreen = LoadingScreen.new()
	_add(screen)
	with_locale("es")
	for index: int in LoadingScreen.TIPS.size():
		screen.set_tip_index(index)
		screen.show_phase(LoadingScreen.Phase.CONNECTING)
		assert_false(screen.get_tip_label().text.contains("{"), "tip %d has no marker left" % index)
		assert_true(screen.get_tip_label().text != LoadingScreen.TIPS[index], "tip %d is translated" % index)


# --- Connection notice ------------------------------------------------------------------------------

func test_the_lost_connection_notice_offers_retry_and_back() -> void:
	var notice: ConnectionNotice = ConnectionNotice.new()
	_add(notice)
	var pressed: Array[String] = []
	notice.retry_requested.connect(func() -> void: pressed.append("retry"))
	notice.back_requested.connect(func() -> void: pressed.append("back"))
	notice.show_notice(ConnectionNotice.Kind.LOST, "", true, false)
	assert_true(notice.is_showing())
	assert_eq(notice.get_title_label().text, "Connection lost")
	assert_true(notice.get_retry_button().visible, "Retry is offered")
	assert_eq(notice.get_back_button().text, "Back")
	assert_false(notice.get_detail_label().visible, "no server text, no detail line")
	notice.get_retry_button().pressed.emit()
	notice.get_back_button().pressed.emit()
	assert_eq(pressed, ["retry", "back"] as Array[String])
	notice.show_notice(ConnectionNotice.Kind.SHUTDOWN, "El servidor se cierra", true, true)
	assert_eq(notice.get_title_label().text, "The server is closing")
	assert_eq(notice.get_detail_label().text, "El servidor se cierra", "the server's text is shown as it comes")
	assert_true(notice.get_detail_label().visible)
	assert_eq(notice.get_back_button().text, "Back to character selection", "with an account, Back goes to the characters")
	notice.show_notice(ConnectionNotice.Kind.KICKED, "", false, false)
	assert_false(notice.get_retry_button().visible, "no Retry when the same data cannot be used again")
	assert_eq(notice.get_title_label().text, "You were disconnected")
	notice.hide_notice()
	assert_false(notice.is_showing())


func test_leaving_in_combat_counts_down_and_then_goes_back() -> void:
	var notice: ConnectionNotice = ConnectionNotice.new()
	_add(notice)
	var backs: Array[int] = [0]
	notice.back_requested.connect(func() -> void: backs[0] += 1)
	notice.show_leaving(UIRoot.COMBAT_LEAVE_SECONDS, false)
	assert_true(notice.is_counting())
	assert_eq(notice.get_seconds_left(), 15)
	assert_eq(notice.get_title_label().text, "Leaving the zone")
	assert_true(notice.get_message_label().text.contains("15 seconds"), notice.get_message_label().text)
	assert_false(notice.get_retry_button().visible, "there is nothing to retry")
	assert_eq(notice.get_back_button().text, "Leave now")
	notice.advance(10.0)
	assert_eq(notice.get_seconds_left(), 5)
	assert_eq(backs[0], 0, "the wait is not over")
	notice.advance(4.5)
	assert_eq(notice.get_seconds_left(), 1)
	assert_true(notice.get_message_label().text.contains("1 second before"), notice.get_message_label().text)
	notice.advance(1.0)
	assert_eq(backs[0], 1, "when it ends, it goes back by itself")
	assert_false(notice.is_counting())
	notice.advance(5.0)
	assert_eq(backs[0], 1, "and only once")


func test_the_notice_speaks_spanish_to_spanish_players() -> void:
	var notice: ConnectionNotice = ConnectionNotice.new()
	_add(notice)
	with_locale("es")
	notice.show_notice(ConnectionNotice.Kind.LOST, "", true, false)
	await wait_process_frames(1)
	assert_eq(notice.get_title_label().text, "Conexión perdida")
	assert_eq(notice.get_retry_button().text, "Reintentar")
	assert_eq(notice.get_back_button().text, "Volver")
	notice.show_leaving(15.0, true)
	assert_true(notice.get_message_label().text.contains("15 segundos"), notice.get_message_label().text)


# --- The chat command ---------------------------------------------------------------------------------

func test_stuck_and_atascado_are_the_same_command() -> void:
	for text: String in ["/atascado", "/stuck", "/ATASCADO", "/Atascado", "/STUCK"]:
		var command: ChatCommandParser.Command = ChatCommandParser.parse(text)
		assert_eq(command.kind, ChatCommandParser.Kind.STUCK, text)
	var spec: Dictionary = ChatCommandParser.find_command("atascado")
	assert_eq(spec["id"], &"stuck", "its canonical id is stuck")
	assert_eq(ChatCommandParser.find_command("stuck")["id"], &"stuck")
	var help: PackedStringArray = ChatCommandParser.help_lines("atascado")
	assert_true(help[0].begins_with("/atascado"), help[0])
	assert_true("\n".join(ChatCommandParser.help_lines("")).contains("/atascado"), "the list of commands includes it")


func test_the_chat_hands_stuck_to_the_manager() -> void:
	var chat: ChatBox = ChatBox.new()
	_add(chat)
	var calls: Array[int] = [0]
	chat.stuck_handler = func() -> void: calls[0] += 1
	chat.submit("/atascado")
	chat.submit("/stuck")
	assert_eq(calls[0], 2, "both names reach the handler")
	assert_false(chat.get_visible_text().contains("desconocido"), "it is not an unknown command")
