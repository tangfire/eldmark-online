extends TestCase
## Screen tests for localization (docs/localization.md section 12.2).
## [br][br]
## [b]Spanish snapshot.[/b] Each screen in [constant SCREENS] is built with fixed data and its visible texts
## are collected ([L10nScreenProbe]); the result must equal [code]tests/l10n_golden/<screen>.es.txt[/code]. The
## golden files were written from the Spanish literals before the screen was migrated, so they prove that
## Spanish players see exactly what they saw. Running the runner with
## [code]-- --l10n-write-golden[/code] rewrites them (only to be reviewed in a commit of their own).
## [br][br]
## [b]Pseudo refresh.[/b] The screen is built in English and switched to [code]pseudo[/code] while it is open;
## every visible text with a letter or a digit, and every drawn string, must come out wrapped in
## [code]¦…¦[/code]. That proves the text goes through [L10n] and refreshes. The settings window is also
## switched from its own language selector, which must not rebuild any control.

const GOLDEN_DIR: String = "res://tests/l10n_golden"
const WRITE_GOLDEN_ARG: String = "--l10n-write-golden"
const SETTINGS_PATH: String = "user://test_l10n_screens.cfg"

## Screen id -> what to build. Ids are the golden file names.
const SCREENS: Array[StringName] = [
	&"settings_graphics", &"settings_audio", &"settings_camera", &"settings_interface",
	&"settings_confirm",
	&"realm_select", &"realm_select_counts", &"realm_select_rejected", &"realm_select_errors",
	&"title", &"title_checking", &"title_maintenance", &"title_offline", &"title_forgot", &"title_forgot_sent",
	# The session flow (UI-06, MUN-41): the game menu offline and online (with the stuck command channeling), the loading
	# screen in its loading phase, and the connection notice, lost and leaving in combat.
	&"game_menu", &"game_menu_online", &"loading_screen", &"connection_notice", &"connection_notice_leaving",
	&"progress_hud", &"battle_report",
]

## Screens that have their Spanish snapshot but are not migrated yet: only the snapshot test runs on them. An
## increment adds its screens here in the commit that takes the snapshot, before touching the code, and moves
## them to [constant SCREENS] when it migrates them.
const SNAPSHOT_ONLY: Array[StringName] = []

## Screens that cannot be open while the language changes (modal dialogs): they translate when they open, so
## the pseudo check opens them again after the switch. The reason goes next to each one.
const L10N_REFRESH_ON_OPEN: Dictionary = {
	&"settings_confirm": "UIConfirmDialog is modal: it translates its texts when it opens",
}
## Option items that are shown as they are in every language (endonyms): pseudolocalization skips them.
const ENDONYMS: Array[String] = ["Español"]
## Texts that are the name of the game and are shown as they are in every language.
const PROPER_NAMES: Array[String] = ["Eldmark"]

## Screens of the session flow: each builds its own nodes (they need no settings window).
const SESSION_SCREENS: Array[StringName] = [
	&"game_menu", &"game_menu_online", &"loading_screen", &"connection_notice", &"connection_notice_leaving",
]

## A client that is in the world, for the screens that depend on the session.
class SessionClient extends NetClient:
	func get_state() -> NetClient.State:
		return NetClient.State.IN_WORLD

	func is_in_combat() -> bool:
		return false

	func send_unstuck() -> bool:
		return true

var _nodes: Array[Node] = []
var _settings: ClientSettings = null


func before_each() -> void:
	InputBindings.ensure_defaults()
	UISounds.reset()
	_remove_settings_file()
	_settings = ClientSettings.load_from(SETTINGS_PATH)
	ClientSettings.set_current(_settings)


func after_each() -> void:
	_free_screens()
	ClientSettings.set_current(null)
	_settings = null
	UISounds.reset()
	_remove_settings_file()
	await wait_process_frames(2)


func _remove_settings_file() -> void:
	if FileAccess.file_exists(SETTINGS_PATH):
		DirAccess.remove_absolute(SETTINGS_PATH)


# Builds screen [param id] in the tree and returns the node whose subtree holds its texts.
func _build(id: StringName) -> Node:
	if String(id).begins_with("realm_select"):
		return _build_realm_select(id)
	if String(id).begins_with("title"):
		return _build_title(id)
	if SESSION_SCREENS.has(id):
		return _build_session_screen(id)
	if id == &"progress_hud" or id == &"battle_report":
		return _build_progress(id)
	var confirm: UIConfirmDialog = UIConfirmDialog.new()
	tree.root.add_child(confirm)
	_nodes.append(confirm)
	var menu: SettingsMenu = SettingsMenu.new()
	tree.root.add_child(menu)
	_nodes.append(menu)
	menu.setup(_settings, confirm)
	if id == &"settings_confirm":
		menu.restore_all()
		return confirm
	menu.open()
	menu.show_tab(StringName(String(id).trim_prefix("settings_")))
	return menu


# The development realm choice, in the state each screen id names. Its loadout template selector shows
# combat texts that arrive with L3a (UI-61), so it is hidden here and does not take part in the checks. The
# notice is text that the caller ([OnlineMain]) hands over, so it is not set either.
func _build_realm_select(id: StringName) -> Node:
	var screen: RealmSelect = (load("res://scenes/ui/realm_select.tscn") as PackedScene).instantiate() as RealmSelect
	tree.root.add_child(screen)
	_nodes.append(screen)
	screen.get_template_selector().visible = false
	var vardheim: int = NetProtocol.Realm.VARDHEIM
	var solmarch: int = NetProtocol.Realm.SOLMARCH
	match id:
		&"realm_select":
			screen.setup("127.0.0.1", "Aldric", PackedInt32Array())
		&"realm_select_counts":
			screen.setup("127.0.0.1:24600", "Aldric", PackedInt32Array())
			screen.set_realm_counts(PackedInt32Array([12, 1, 0]))
			screen.select_realm(solmarch)
		&"realm_select_rejected":
			screen.setup("127.0.0.1", "Aldric", PackedInt32Array())
			screen.set_realm_counts(PackedInt32Array([30, 4, 7]))
			screen.set_rejected_realm(vardheim)
			screen.select_realm(solmarch)
		&"realm_select_errors":
			screen.setup("", "x", PackedInt32Array([vardheim, solmarch]))
			# Askarra stays disabled with its tooltip, and the server rejected Solmarch (no counts: "Full").
			screen.set_rejected_realm(solmarch)
			screen.select_realm(vardheim)
	return screen


# The title screen, in the state each screen id names. The news come from the platform (text written by
# people), so they take no part in the snapshot, and the maintenance time is left out because it depends on the
# time zone of the machine.
func _build_title(id: StringName) -> Node:
	var screen: TitleScreen = TitleScreen.new()
	tree.root.add_child(screen)
	_nodes.append(screen)
	match id:
		&"title":
			screen.set_status({"status": "ok", "worlds": [{"world_id": 1, "name": "Eld", "status": "ok"}]})
			screen.set_remembered_email("ana@eldmark.test")
		&"title_maintenance":
			screen.set_status({"status": "maintenance", "maintenance_at": null})
		&"title_offline":
			screen.set_status({})
		&"title_forgot":
			screen.set_status({"status": "ok", "worlds": [{"world_id": 1, "name": "Eld", "status": "ok"}]})
			screen.open_forgot()
		&"title_forgot_sent":
			screen.set_status({"status": "ok", "worlds": [{"world_id": 1, "name": "Eld", "status": "ok"}]})
			screen.open_forgot()
			screen.show_forgot_sent()
	return screen


# The screens of the session flow, with fixed data.
func _build_session_screen(id: StringName) -> Node:
	match id:
		&"game_menu", &"game_menu_online":
			var menu: GameMenu = GameMenu.new()
			tree.root.add_child(menu)
			_nodes.append(menu)
			var channel: UnstuckChannel = UnstuckChannel.new()
			tree.root.add_child(channel)
			_nodes.append(channel)
			if id == &"game_menu_online":
				var client: SessionClient = SessionClient.new()
				_nodes.append(client)
				channel.bind(client)
				menu.bind(client, channel)
				channel.request()
				channel.on_notice_text("/atascado: te llevaré al punto más cercano de tu reino en 10 s si no entras en combate")
				channel.advance(3.0)
			else:
				menu.bind(null, channel)
			menu.open()
			return menu
		&"loading_screen":
			var screen: LoadingScreen = LoadingScreen.new()
			tree.root.add_child(screen)
			_nodes.append(screen)
			screen.set_tip_index(1)
			screen.show_phase(LoadingScreen.Phase.LOADING, "vado_gris", "127.0.0.1:24711")
			screen.set_progress(0.42)
			return screen
		_:
			var notice: ConnectionNotice = ConnectionNotice.new()
			tree.root.add_child(notice)
			_nodes.append(notice)
			if id == &"connection_notice_leaving":
				notice.show_leaving(15.0, true)
			else:
				notice.show_notice(ConnectionNotice.Kind.LOST, "", true, false)
			return notice


# The progress screens (UI-71, UI-72): the XP bar, a feed with the three kinds of gain and the level title; and the
# personal battle report after a capture.
func _build_progress(id: StringName) -> Node:
	var holder := Control.new()
	holder.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	tree.root.add_child(holder)
	_nodes.append(holder)
	if id == &"battle_report":
		var report := BattleReport.new()
		holder.add_child(report)
		var entry: Dictionary = {"kills": 5, "assists": 3, "deaths": 1, "gate_damage": 1234, "circle_seconds": 125, "merits": 17}
		report.add_gain(340, 22, 15)
		report.show_report(BattleReport.Outcome.CAPTURED_BY_REALM, "Fuerte del Vado Gris", "Vardheim", entry)
		return holder
	var bar := XpBar.new()
	holder.add_child(bar)
	bar.set_state(7, 120, 400)
	bar.set_state(7, 180, 400)
	var feed := RewardFeed.new()
	holder.add_child(feed)
	var hollow := ProgressMessages.ProgressUpdate.new()
	hollow.gained = 40
	hollow.source = ProgressMessages.XpSource.NPC
	feed.on_progress(hollow)
	feed.on_wallet(ProgressMessages.WalletUpdate.make(Currency.Code.GOLD, 102, 2, EconomyReason.NPC_KILL))
	var kill := ProgressMessages.ProgressUpdate.new()
	kill.gained = 10
	kill.source = ProgressMessages.XpSource.PVP
	feed.on_progress(kill)
	feed.on_wallet(ProgressMessages.WalletUpdate.make(Currency.Code.MERITS, 3, 1, EconomyReason.PVP_KILL))
	var capture := ProgressMessages.ProgressUpdate.new()
	capture.gained = 300
	capture.source = ProgressMessages.XpSource.CAPTURE
	feed.on_progress(capture)
	feed.on_wallet(ProgressMessages.WalletUpdate.make(Currency.Code.GOLD, 122, 20, EconomyReason.OBJECTIVE))
	var banner := LevelUpBanner.new()
	holder.add_child(banner)
	banner.show_level(8)
	return holder


func _snapshot(id: StringName) -> PackedStringArray:
	var root: Node = _build(id)
	return L10nScreenProbe.collect(root)


func _golden_path(id: StringName) -> String:
	return "%s/%s.es.txt" % [GOLDEN_DIR, id]


func _read_golden(id: StringName) -> PackedStringArray:
	var text: String = FileAccess.get_file_as_string(_golden_path(id))
	var lines: PackedStringArray = text.split("\n")
	if not lines.is_empty() and lines[lines.size() - 1].is_empty():
		lines.remove_at(lines.size() - 1)
	return lines


func _write_golden(id: StringName, lines: PackedStringArray) -> void:
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(GOLDEN_DIR))
	var file: FileAccess = FileAccess.open(_golden_path(id), FileAccess.WRITE)
	file.store_string("\n".join(lines) + "\n")
	file.close()


func test_spanish_snapshots_match_the_golden_files() -> void:
	with_locale("es")
	var writing: bool = OS.get_cmdline_user_args().has(WRITE_GOLDEN_ARG)
	for id: StringName in SCREENS + SNAPSHOT_ONLY:
		var lines: PackedStringArray = _snapshot(id)
		_free_screens()
		await wait_process_frames(1)
		if writing:
			_write_golden(id, lines)
		if not assert_true(FileAccess.file_exists(_golden_path(id)), "%s has a golden file" % id):
			continue
		var expected: PackedStringArray = _read_golden(id)
		if not assert_eq(lines.size(), expected.size(), "%s: number of texts" % id):
			assert_eq("\n".join(lines), "\n".join(expected), "%s: the texts" % id)
			continue
		for index: int in lines.size():
			assert_eq(lines[index], expected[index], "%s: text %d" % [id, index])


# Frees what the last screen built so that the next one starts from scratch.
func _free_screens() -> void:
	for node: Node in _nodes:
		if is_instance_valid(node):
			if node.get_parent() != null:
				node.get_parent().remove_child(node)
			node.free()
	_nodes.clear()
	UISounds.reset()


func test_every_visible_text_goes_through_l10n_and_refreshes_in_pseudo() -> void:
	for id: StringName in SCREENS:
		var root: Node = _build(id)
		await wait_process_frames(1)
		L10n.force("pseudo")
		await wait_process_frames(1)
		if L10N_REFRESH_ON_OPEN.has(id):
			_free_screens()
			root = _build(id)
			await wait_process_frames(1)
		var lines: PackedStringArray = L10nScreenProbe.collect(root, L10n.take_drawn())
		var checked: int = 0
		for line: String in L10nScreenProbe.texts_with_content(lines):
			var kind: String = line.get_slice(L10nScreenProbe.SEPARATOR, 0)
			var text: String = line.get_slice(L10nScreenProbe.SEPARATOR, 1)
			if (kind == "option_item" and ENDONYMS.has(text)) or (kind == "label" and PROPER_NAMES.has(text)):
				continue
			checked += 1
			assert_true(text.begins_with(L10n.PSEUDO_OPEN) and text.ends_with(L10n.PSEUDO_CLOSE),
					"%s: \"%s\" is not pseudolocalized (it skipped L10n or does not refresh)" % [id, text])
		assert_true(checked > 0, "%s has texts to check" % id)
		_free_screens()
		L10n.force("en")
		await wait_process_frames(1)


func test_the_language_selector_switches_the_open_window_without_rebuilding_it() -> void:
	# Lift the runner's fixed language: here the setting, through the selector, is in charge. The handler
	# applies each change like ClientServices does.
	L10n.force("")
	L10n.set_language("en")
	L10n.flush()
	_settings.changed.connect(func(id: StringName, _value: Variant) -> void:
		_settings.apply_value(id, tree))
	var menu: SettingsMenu = _build(&"settings_interface") as SettingsMenu
	await wait_process_frames(1)
	var selector: OptionButton = menu.get_control(ClientSettings.LANGUAGE) as OptionButton
	var items_before: int = selector.item_count
	assert_eq(menu.window_title, "Settings")
	assert_eq(menu.get_tabs().get_tab_title(0), "Graphics")
	assert_eq(selector.get_item_text(0), "Automatic (Spanish)")
	selector.select(2)
	selector.item_selected.emit(2)
	assert_eq(_settings.get_value(ClientSettings.LANGUAGE), "es", "the selector changed the setting")
	assert_eq(menu.window_title, "Settings", "the switch is deferred: nothing is rewritten inside the signal")
	await wait_process_frames(2)
	assert_eq(L10n.language(), "es")
	assert_eq(menu.window_title, "Ajustes", "the open window is in Spanish")
	assert_eq(menu.get_tabs().get_tab_title(0), "Gráficos")
	assert_eq(selector.get_item_text(0), "Automático (español)")
	assert_eq(menu.get_restore_tab_button().text, "Restaurar pestaña")
	assert_true(menu.get_control(ClientSettings.LANGUAGE) == selector, "the selector is the same node")
	assert_eq(selector.item_count, items_before, "with the same items")
	assert_eq(selector.selected, 2, "and the same choice")
	# What it shows is what the Spanish snapshot says.
	var expected: PackedStringArray = _read_golden(&"settings_interface")
	assert_eq("\n".join(L10nScreenProbe.collect(menu)), "\n".join(expected), "the same as the Spanish golden file")
	# Back to English from the same selector, and "Restore all" leaves the choice alone.
	selector.select(1)
	selector.item_selected.emit(1)
	await wait_process_frames(2)
	assert_eq(L10n.language(), "en")
	assert_eq(menu.window_title, "Settings")
	menu.get_restore_all_button().pressed.emit()
	await wait_process_frames(2)
	assert_eq(_settings.get_value(ClientSettings.LANGUAGE), "en", "restore all does not touch the language")
	L10n.set_language("auto")
	L10n.flush()
