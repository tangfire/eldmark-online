extends TestCase
## Tests of progress made visible (UI-71, UI-72) and of the party mates on the compass, the minimap and the map (SOC-09).
## [br][br]
## Unit tests with synthetic messages: the XP bar ([XpBar]: it slides, wraps on a level up, shows its figures for a while),
## the gains ([RewardFeed]: one line per source, the XP and the coins of a kill together, repeated gains added up without
## duplicating, at most three lines, they expire), the level-up title and flash ([LevelUpBanner], [LevelUpBurst], in the group
## of the light effects), the takedown marker, the personal report ([BattleReport], with the figures of the Tab scoreboard) and
## the party mates ([PartyState] smoothing, [PartyTracker], [Compass], [Minimap], [WorldMap]).
## [br][br]
## And one test over real ENet on 127.0.0.1 (the way test_progress_loopback does it): a Hollow kill moves the bar and
## shows "+40 XP +2 gold · Hollow" in the very frame its PROGRESS_UPDATE arrives; a level up shows the title and the
## flash to the player, the flash to an ally of the realm and nothing to one from another realm.

const VARDHEIM: int = NetProtocol.Realm.VARDHEIM
const SOLMARCH: int = NetProtocol.Realm.SOLMARCH
const OWN_ID: int = 101
const ZONE_ID: String = "test_world"
const WAIT_FRAMES: int = 900
const HUD_SCENE_PATH: String = "res://scenes/ui/hud.tscn"
const CAMERA_RIG_SCENE_PATH: String = "res://scenes/client/camera_rig.tscn"
const MAP_ZONE: StringName = &"vado_gris"


## A client that connects to nothing: the local player, its realm and its scoreboard.
class FakeClient extends NetClient:
	var fake_realm: int = VARDHEIM
	var fake_net_id: int = OWN_ID
	var fake_config: ClientConfig = ClientConfig.new()

	func get_config() -> ClientConfig:
		fake_config.realm = fake_realm
		return fake_config

	func get_net_id() -> int:
		return fake_net_id


var _nodes: Array[Node] = []
var _root: Node = null
var _server_viewport: SubViewport = null
var _server: ZoneServer = null
var _clients: Array[NetClient] = []
var _viewports: Array[SubViewport] = []
var _port: int = 0


func before_each() -> void:
	_root = Node.new()
	_root.name = "ProgressHudTest"
	tree.root.add_child(_root)
	UISounds.reset()


func after_each() -> void:
	LevelUpBurst.enabled = true
	for viewport: SubViewport in _viewports:
		if is_instance_valid(viewport):
			viewport.free()
	_viewports.clear()
	_clients.clear()
	if is_instance_valid(_server_viewport):
		_server_viewport.free()
	_server_viewport = null
	_server = null
	for node: Node in _nodes:
		if is_instance_valid(node):
			if node.get_parent() != null:
				node.get_parent().remove_child(node)
			node.free()
	_nodes.clear()
	if is_instance_valid(_root):
		tree.root.remove_child(_root)
		_root.free()
	_root = null
	await wait_process_frames()


func _track(node: Node) -> Node:
	_root.add_child(node)
	_nodes.append(node)
	return node


func _progress(gained: int, source: int, level: int = 1, xp: int = 0, to_next: int = 400) -> ProgressMessages.ProgressUpdate:
	var update := ProgressMessages.ProgressUpdate.new()
	update.level = level
	update.xp_in_level = xp
	update.xp_to_next = to_next
	update.gained = gained
	update.source = source
	return update


func _wallet(currency: int, delta: int, reason: int) -> ProgressMessages.WalletUpdate:
	return ProgressMessages.WalletUpdate.make(currency, 100 + delta, delta, reason)


# --- The XP bar ---------------------------------------------------------------------------------

func test_xp_bar_starts_at_its_state_and_slides_to_a_gain() -> void:
	var bar: XpBar = _track(XpBar.new()) as XpBar
	assert_false(bar.visible, "nothing to show before the first state")
	bar.set_state(3, 100, 400)
	assert_true(bar.visible, "it shows with the first state")
	assert_near(bar.get_fill(), 0.25, 0.0001, "the first state is drawn as it is")
	assert_eq(bar.get_level_text(), "Lv 3")
	assert_false(bar.are_numbers_shown(), "at rest only the bar and the level")
	bar.set_state(3, 200, 400)
	assert_near(bar.get_target_fraction(), 0.5, 0.0001)
	assert_near(bar.get_fill(), 0.25, 0.0001, "it has not moved yet")
	assert_true(bar.are_numbers_shown(), "a gain shows the figures")
	assert_eq(bar.get_numbers_text(), "200 / 400 XP")
	bar.advance(0.1)
	assert_true(bar.get_fill() > 0.25 and bar.get_fill() < 0.5, "it slides")
	bar.advance(1.0)
	assert_near(bar.get_fill(), 0.5, 0.0001, "and arrives")
	bar.advance(XpBar.NUMBERS_SECONDS)
	assert_false(bar.are_numbers_shown(), "the figures go away on their own")


## A level 25 character (cap 60, advancement.md §1) gets the bar of the new curve from the PROGRESS_UPDATE that an
## xp_add produces (the GM source; the real round trip over the wire is the loopback test of the debug commands): 16880 XP to the next level, and the bar slides to the fraction of the new XP.
func test_xp_bar_of_a_level_25_character_after_an_xp_add() -> void:
	var curve: LevelCurve = LevelCurve.shared()
	var bar: XpBar = _track(XpBar.new()) as XpBar
	var before: ProgressMessages.ProgressUpdate = ProgressMessages.ProgressUpdate.make(curve, 25,
			curve.total_to(25) + 1000, 0, ProgressMessages.XpSource.STATE, 0)
	bar.set_state(before.level, before.xp_in_level, before.xp_to_next)
	assert_eq(bar.get_level_text(), "Lv 25", "level 25")
	assert_near(bar.get_fill(), 1000.0 / 16880.0, 0.0001, "the first state is drawn as it is")
	var result: ProgressionRules.XpResult = ProgressionRules.add_xp(curve, 25, curve.total_to(25) + 1000, 4220)
	var after: ProgressMessages.ProgressUpdate = ProgressMessages.ProgressUpdate.make(curve, result.level,
			result.xp_total, result.applied, ProgressMessages.XpSource.GM, 0)
	assert_eq([after.level, after.xp_in_level, after.xp_to_next], [25, 5220, 16880], "the update of the xp_add")
	bar.set_state(after.level, after.xp_in_level, after.xp_to_next)
	assert_eq(bar.get_numbers_text(), "5,220 / 16,880 XP", "the figures of the new curve")
	bar.advance(2.0)
	assert_near(bar.get_fill(), 5220.0 / 16880.0, 0.0001, "the bar arrives at the new fraction")


func test_xp_bar_wraps_on_a_level_up_and_never_slides_back() -> void:
	var bar: XpBar = _track(XpBar.new()) as XpBar
	bar.set_state(2, 300, 400)
	bar.set_state(3, 40, 600)
	assert_eq(bar.get_level_text(), "Lv 3", "the level changes at once")
	var peak: float = 0.0
	for i: int in 30:
		bar.advance(0.05)
		peak = maxf(peak, bar.get_fill())
	assert_near(peak, 1.0, 0.0001, "the bar fills to the end first")
	assert_near(bar.get_fill(), 40.0 / 600.0, 0.0001, "and ends at the new level's fraction")
	bar.set_state(5, 0, 0)
	for i: int in 40:
		bar.advance(0.1)
	assert_near(bar.get_fill(), 1.0, 0.0001, "at the cap the bar is full")
	assert_eq(bar.get_numbers_text(), "Max level")


func test_xp_bar_sits_below_the_action_bar_and_inside_the_screen() -> void:
	var bar: XpBar = _track(XpBar.new()) as XpBar
	bar.set_state(1, 0, 100)
	var size := Vector2(1920.0, 1080.0)
	bar.set_anchors_and_offsets_preset(Control.PRESET_TOP_LEFT)
	bar.anchor_left = 0.5
	bar.anchor_right = 0.5
	bar.anchor_top = 1.0
	bar.anchor_bottom = 1.0
	await wait_process_frames(2)
	var rect: Rect2 = bar.get_bar_rect()
	var bar_bottom: float = size.y - XpBar.BOTTOM_MARGIN
	assert_true(rect.size.y <= 6.0, "a thin bar")
	assert_true(bar_bottom + 1.0 <= size.y, "inside the screen")
	var slots_bottom: float = size.y + HUD.ACTION_BAR_RECT.position.y + HUD.ACTION_BAR_RECT.size.y
	assert_true(bar_bottom - XpBar.BAR_HEIGHT >= slots_bottom, "below the action bar's slots")


# --- The gains ----------------------------------------------------------------------------------

func test_a_hollow_kill_is_one_line_with_its_xp_and_its_gold() -> void:
	var feed: RewardFeed = _track(RewardFeed.new()) as RewardFeed
	# The server sends the coins first and the XP next, in the same flush.
	feed.on_wallet(_wallet(Currency.Code.GOLD, 2, EconomyReason.NPC_KILL))
	feed.on_progress(_progress(40, ProgressMessages.XpSource.NPC))
	assert_eq(feed.get_line_count(), 1, "one line")
	assert_eq(feed.get_line_text(0), "+40 XP +2 gold · Hollow")


func test_repeated_gains_of_a_source_add_up_without_duplicating() -> void:
	var feed: RewardFeed = _track(RewardFeed.new()) as RewardFeed
	feed.on_progress(_progress(40, ProgressMessages.XpSource.NPC))
	feed.on_wallet(_wallet(Currency.Code.GOLD, 2, EconomyReason.NPC_KILL))
	feed.advance(1.0)
	feed.on_progress(_progress(40, ProgressMessages.XpSource.NPC))
	feed.on_wallet(_wallet(Currency.Code.GOLD, 2, EconomyReason.NPC_KILL))
	assert_eq(feed.get_line_count(), 1, "the second kill adds to the line of the first")
	assert_eq(feed.get_line_text(0), "+80 XP +4 gold · Hollow ×2")
	assert_eq(feed.get_total_xp(), 80, "nothing is counted twice")
	# The full state on entering, a spend and a message with nothing gained add nothing.
	feed.on_progress(_progress(0, ProgressMessages.XpSource.STATE))
	feed.on_wallet(_wallet(Currency.Code.GOLD, 0, 0))
	feed.on_wallet(_wallet(Currency.Code.GOLD, -5, EconomyReason.VENDOR_BUY))
	assert_eq(feed.get_line_text(0), "+80 XP +4 gold · Hollow ×2", "unchanged")
	assert_eq(feed.get_total_xp(), 80)


func test_a_capture_paying_by_the_second_is_not_shown_as_many_captures() -> void:
	var feed: RewardFeed = _track(RewardFeed.new()) as RewardFeed
	# 15 s in the circle: one objective merit (+10 XP) per second, each in its own flush, then the payout.
	for i: int in 15:
		feed.on_progress(_progress(10, ProgressMessages.XpSource.CAPTURE))
		feed.on_wallet(_wallet(Currency.Code.MERITS, 1, EconomyReason.OBJECTIVE))
		feed.advance(1.0)
	feed.on_progress(_progress(300, ProgressMessages.XpSource.CAPTURE))
	feed.on_wallet(_wallet(Currency.Code.GOLD, 20, EconomyReason.OBJECTIVE))
	assert_eq(feed.get_line_count(), 1)
	assert_eq(feed.get_line_text(0), "+450 XP +20 gold +15 merits · Capture", "no multiplier on a capture")
	assert_false(feed.get_line_text(0).contains("×"))
	# Kills still count.
	feed.on_progress(_progress(10, ProgressMessages.XpSource.PVP))
	feed.on_progress(_progress(10, ProgressMessages.XpSource.PVP))
	assert_eq(feed.get_line_text(1), "+20 XP · Kill ×2")


func test_gains_of_different_sources_are_different_lines_and_there_are_at_most_three() -> void:
	var feed: RewardFeed = _track(RewardFeed.new()) as RewardFeed
	feed.on_progress(_progress(10, ProgressMessages.XpSource.PVP))
	feed.on_wallet(_wallet(Currency.Code.MERITS, 1, EconomyReason.PVP_KILL))
	feed.on_progress(_progress(300, ProgressMessages.XpSource.CAPTURE))
	feed.on_wallet(_wallet(Currency.Code.GOLD, 20, EconomyReason.OBJECTIVE))
	feed.on_progress(_progress(40, ProgressMessages.XpSource.NPC))
	assert_eq(feed.get_line_count(), 3)
	assert_eq(feed.get_line_text(0), "+10 XP +1 merit · Kill")
	assert_eq(feed.get_line_text(1), "+300 XP +20 gold · Capture")
	assert_eq(feed.get_line_text(2), "+40 XP · Hollow")
	feed.on_progress(_progress(25, ProgressMessages.XpSource.GM))
	assert_eq(feed.get_line_count(), 3, "a fourth source replaces the oldest line")
	assert_eq(feed.get_line_text(0), "+300 XP +20 gold · Capture")
	assert_eq(feed.get_line_text(2), "+25 XP · Reward")


func test_lines_expire_on_their_own_and_fade() -> void:
	var feed: RewardFeed = _track(RewardFeed.new()) as RewardFeed
	feed.on_progress(_progress(40, ProgressMessages.XpSource.NPC))
	feed.advance(RewardFeed.LINE_SECONDS - 1.0)
	feed.on_progress(_progress(300, ProgressMessages.XpSource.CAPTURE))
	feed.advance(1.1)
	assert_eq(feed.get_line_count(), 1, "the first expired, the newer one stays")
	assert_eq(feed.get_lines()[0]["source"], RewardFeed.SOURCE_CAPTURE)
	feed.advance(RewardFeed.LINE_SECONDS)
	assert_eq(feed.get_line_count(), 0, "and then that one too")


func test_gains_read_well_in_spanish() -> void:
	with_locale("es")
	var feed: RewardFeed = _track(RewardFeed.new()) as RewardFeed
	feed.on_progress(_progress(40, ProgressMessages.XpSource.NPC))
	feed.on_wallet(_wallet(Currency.Code.GOLD, 2, EconomyReason.NPC_KILL))
	feed.on_progress(_progress(10, ProgressMessages.XpSource.PVP))
	feed.on_wallet(_wallet(Currency.Code.MERITS, 1, EconomyReason.PVP_KILL))
	feed.on_progress(_progress(300, ProgressMessages.XpSource.CAPTURE))
	assert_eq(feed.get_line_text(0), "+40 XP +2 de oro · Hueco")
	assert_eq(feed.get_line_text(1), "+10 XP +1 mérito · Baja")
	assert_eq(feed.get_line_text(2), "+300 XP · Captura")
	assert_eq(LevelUpBanner.text_for(7), "Nivel 7")


# --- Level up -----------------------------------------------------------------------------------

func test_the_level_title_pops_holds_and_fades() -> void:
	var banner: LevelUpBanner = _track(LevelUpBanner.new()) as LevelUpBanner
	assert_false(banner.is_showing())
	banner.show_level(7)
	assert_true(banner.is_showing())
	assert_eq(banner.get_text(), "Level 7")
	assert_true(banner.scale.x > 1.2, "it is born larger")
	banner.advance(LevelUpBanner.POP_SECONDS + 0.01)
	assert_near(banner.scale.x, 1.0, 0.01, "and settles")
	assert_near(banner.get_alpha(), 1.0, 0.0001)
	banner.advance(LevelUpBanner.HOLD_SECONDS)
	assert_true(banner.get_alpha() < 1.0, "then it fades")
	banner.show_level(8)
	assert_eq(banner.get_text(), "Level 8", "a second level up restarts it")
	assert_near(banner.get_alpha(), 1.0, 0.0001)
	banner.advance(10.0)
	assert_false(banner.is_showing(), "and it ends")
	assert_false(banner.visible)


func test_a_jump_of_several_levels_lists_every_row_it_crossed() -> void:
	var client := FakeClient.new()
	_track(client)
	var hud: ProgressHud = _track(ProgressHud.new()) as ProgressHud
	hud.bind(client, null, null)
	# The state arrives after the bind (nothing was known at that moment): level 5.
	client.progress_updated.emit(_progress(0, ProgressMessages.XpSource.STATE, 5))
	client.combat_event.emit(NetMessages.EntityEvent.level_up(OWN_ID, 1, 7), true)
	assert_true(hud.get_level_banner().get_unlock_lines().has("Ability slot 3"), "5 to 7 lists the slot of level 6")
	# A GM takes the level down to 2 and then up to 7: the levels crossed are listed again.
	client.progress_updated.emit(_progress(0, ProgressMessages.XpSource.STATE, 2))
	client.combat_event.emit(NetMessages.EntityEvent.level_up(OWN_ID, 2, 7), true)
	assert_true(hud.get_level_banner().get_unlock_lines().has("Ability slot 3"), "after a level taken down")


func test_the_level_title_lists_what_the_level_opens() -> void:
	var banner: LevelUpBanner = _track(LevelUpBanner.new()) as LevelUpBanner
	var rewards: LevelRewards = LevelRewards.shared()
	banner.show_level(3, rewards.unlocks_at(3))
	assert_eq(banner.get_unlock_lines(), PackedStringArray(["Ability slot 2"]), "level 3 in English")
	banner.show_level(10, rewards.unlocks_at(10))
	assert_eq(banner.get_unlock_lines(), PackedStringArray(["Specialization: choose yours (rank I)", "Ultimate ability (F)",
			"New places: Zone 2, Vado Gris"]), "level 10 in English, the places merged")
	with_locale("es")
	banner.show_level(3, rewards.unlocks_at(3))
	assert_eq(banner.get_unlock_lines(), PackedStringArray(["Hueco de habilidad 2"]), "level 3 in Spanish")
	banner.show_level(10, rewards.unlocks_at(10))
	assert_eq(banner.get_unlock_lines(), PackedStringArray(["Especialización: elige la tuya (rango I)",
			"Habilidad definitiva (F)", "Lugares nuevos: Zona 2, Vado Gris"]), "level 10 in Spanish")
	banner.show_level(10, rewards.unlocks_at(10), NetProtocol.Realm.VARDHEIM)
	assert_eq(banner.get_unlock_lines()[2], "Lugares nuevos: Skarven, Vado Gris", "the zone has its name in the realm")
	banner.show_level(20, rewards.unlocks_at(20), NetProtocol.Realm.SOLMARCH)
	assert_true(banner.get_unlock_lines().has("Lugares nuevos: Eldrun, Ciénaga de Morvel"),
			"Solmarch: Morvel Marsh")
	with_locale("en")
	banner.show_level(10, rewards.unlocks_at(10), NetProtocol.Realm.ASKARRA)
	assert_eq(banner.get_unlock_lines()[2], "New places: Ruhn Canyons, Vado Gris", "Askarra in English")
	assert_eq(UnlockText.place_name("frontier", NetProtocol.Realm.VARDHEIM), "Wolf March")
	banner.show_level(4, rewards.unlocks_at(4))
	assert_true(banner.get_unlock_lines().is_empty(), "a level that opens nothing shows only the title")
	banner.show_level(20, rewards.unlocks_at(20))
	assert_true(banner.get_unlock_lines().size() <= LevelUpBanner.MAX_UNLOCK_LINES, "never more than the room it has")


func test_the_level_flash_is_a_light_effect_that_frees_itself() -> void:
	var character := Node3D.new()
	_track(character)
	var burst: LevelUpBurst = LevelUpBurst.spawn_on(character)
	assert_true(burst != null, "it is created over the character")
	assert_true(burst.get_parent() == character, "as its child, so it follows")
	assert_true(burst.is_in_group(LevelUpBurst.GROUP), "in the group of the light effects")
	assert_eq(LevelUpBurst.GROUP, &"light_effects")
	assert_true(burst.get_light() != null and burst.get_ring() != null, "light and ring")
	burst.advance(0.1)
	var low: float = burst.get_ring_height()
	burst.advance(0.4)
	assert_true(burst.get_ring_height() > low, "the ring climbs")
	burst.advance(LevelUpBurst.LIFETIME)
	assert_true(burst.is_finished())
	await wait_process_frames(2)
	assert_false(is_instance_valid(burst), "it frees itself")
	LevelUpBurst.enabled = false
	assert_true(LevelUpBurst.spawn_on(character) == null, "with the light effects off it is not created")


func test_the_takedown_marker_is_its_own_gold_variant() -> void:
	var marker: HitMarker = _track(HitMarker.new()) as HitMarker
	marker.size = Vector2(64.0, 64.0)
	marker.show_takedown()
	assert_true(marker.is_active())
	assert_eq(marker.get_variant(), HitMarker.Kind.TAKEDOWN)
	assert_true(HitMarker.DURATIONS[HitMarker.Kind.TAKEDOWN] > HitMarker.DURATIONS[HitMarker.Kind.KILL], "it outlasts the kill cross")
	assert_true(HitMarker.COLORS[HitMarker.Kind.TAKEDOWN] != HitMarker.COLORS[HitMarker.Kind.KILL], "and has its own color")
	for kind: int in HitMarker.Kind.values():
		for table: Dictionary in [HitMarker.DURATIONS, HitMarker.INNER_RADIUS, HitMarker.TICK_LENGTH, HitMarker.COLORS]:
			assert_true(table.has(kind), "every variant is in every table")
	marker.enabled = false
	marker.show_takedown()
	assert_false(marker.is_active(), "with the markers off nothing shows")


func test_the_new_sounds_are_in_the_bank_and_in_the_levels_file() -> void:
	var text: String = FileAccess.get_file_as_string("res://assets/audio/sfx/niveles.json")
	var groups: Dictionary = (JSON.parse_string(text) as Dictionary).get("grupos", {})
	for group: StringName in [&"xp_gain", &"kill_confirm", &"level_up"]:
		assert_true(CombatSoundBank.has_group(group), "%s is a group of the bank" % group)
		assert_true(groups.has(String(group)), "%s is in niveles.json" % group)
		assert_true(CombatSoundBank.stream_of(group) != null, "%s loads" % group)
		assert_eq(String((groups[String(group)] as Dictionary)["directorio"]), "ui", "%s is a ui sound" % group)


# --- The battle report --------------------------------------------------------------------------

func _score_row(kills: int, deaths: int, assists: int, gate: int, circle: int, merits: int) -> NetMessages.ScoreRow:
	return NetMessages.ScoreRow.make(OWN_ID, kills, deaths, assists, gate, circle, merits)


func _client_with_board(rows: Array[NetMessages.ScoreRow]) -> FakeClient:
	var client: FakeClient = _track(FakeClient.new()) as FakeClient
	var board := NetMessages.Scoreboard.new()
	board.rows = rows
	client.get_scoreboard().apply(board)
	client.get_directory().remember(OWN_ID, "Ana", VARDHEIM)
	return client


func _capture_event(realm: int) -> NetMessages.EntityEvent:
	return NetMessages.EntityEvent.war(1, 1, WarEvents.FORT_CAPTURED, realm)


func test_the_report_comes_four_seconds_after_the_capture_with_the_row_of_the_tab_scoreboard() -> void:
	var rows: Array[NetMessages.ScoreRow] = [_score_row(5, 1, 3, 1234, 125, 17), NetMessages.ScoreRow.make(OWN_ID + 1, 9, 0, 0, 0, 0, 40)]
	var client: FakeClient = _client_with_board(rows)
	var report: BattleReport = _track(BattleReport.new()) as BattleReport
	report.bind(client)
	report.add_gain(340, 22, 15)
	client.war_event.emit(_capture_event(VARDHEIM))
	assert_true(report.is_pending(), "the war notice starts the countdown")
	report.advance(BattleReport.DELAY_SECONDS - 0.5)
	assert_false(report.is_report_shown(), "not yet")
	report.advance(0.6)
	assert_true(report.is_report_shown(), "about 4 s after the notice")
	assert_true(report.get_title_text().ends_with(": captured by your realm"), "a capture by the player's realm")
	# The same figures as the Tab scoreboard's own row.
	var panel: ScoreboardPanel = _track(ScoreboardPanel.new()) as ScoreboardPanel
	panel.bind(client)
	panel.open()
	var own_index: int = -1
	for i: int in panel.get_row_count():
		if panel.is_own_row(i):
			own_index = i
	assert_true(own_index >= 0, "the scoreboard has the player's row")
	var cells: PackedStringArray = panel.get_cells(own_index)
	var shown: PackedStringArray = report.get_value_texts()
	assert_eq(shown[0], cells[ScoreboardPanel.COLUMN_KILLS], "kills")
	assert_eq(shown[1], cells[ScoreboardPanel.COLUMN_ASSISTS], "assists")
	assert_eq(shown[2], cells[ScoreboardPanel.COLUMN_DEATHS], "deaths")
	assert_eq(shown[3], cells[ScoreboardPanel.COLUMN_GATE], "damage to the gate")
	assert_eq(shown[4], cells[ScoreboardPanel.COLUMN_CIRCLE], "time in the circle")
	assert_eq(shown[5], cells[ScoreboardPanel.COLUMN_MERITS], "merits")
	assert_eq(report.get_earned_text(), "+340 XP +22 gold +15 merits", "what was earned in the cycle (merits the wallet received, not the Tab cell)")
	assert_eq(shown[4], "2:05", "the same formats as the table")
	assert_eq(shown[3], "1.234")


func test_the_report_closes_by_itself_and_ignores_escape() -> void:
	var rows: Array[NetMessages.ScoreRow] = [_score_row(1, 0, 0, 0, 0, 0)]
	var client: FakeClient = _client_with_board(rows)
	var report: BattleReport = _track(BattleReport.new()) as BattleReport
	report.bind(client)
	client.war_event.emit(_capture_event(SOLMARCH))
	report.advance(BattleReport.DELAY_SECONDS + 0.1)
	assert_true(report.is_report_shown())
	assert_true(report.get_title_text().ends_with(": captured by Solmarch"), "a capture by another realm says who")
	var escape := InputEventKey.new()
	escape.keycode = KEY_ESCAPE
	escape.pressed = true
	Input.parse_input_event(escape)
	await wait_process_frames(2)
	assert_false(report.has_method("_unhandled_input") or report.has_method("_input"), "it handles no key")
	assert_true(report.is_report_shown(), "Escape does not close it (it belongs to the window layer)")
	report.advance(BattleReport.HOLD_SECONDS + 0.1)
	assert_false(report.is_report_shown(), "it closes on its own")
	assert_false(report.visible)
	assert_eq(report.get_shown_count(), 1)
	# Nothing to report: no report.
	var quiet: Array[NetMessages.ScoreRow] = [_score_row(0, 0, 0, 0, 0, 0)]
	var other: FakeClient = _client_with_board(quiet)
	var empty_report: BattleReport = _track(BattleReport.new()) as BattleReport
	empty_report.bind(other)
	other.war_event.emit(_capture_event(VARDHEIM))
	empty_report.advance(BattleReport.DELAY_SECONDS + 0.1)
	assert_false(empty_report.is_report_shown(), "a player with nothing to tell gets no report")


func test_the_report_sits_on_the_right_away_from_the_centre_notices() -> void:
	var report: BattleReport = _track(BattleReport.new()) as BattleReport
	var screen := Vector2(1920.0, 1080.0)
	var left: float = screen.x - BattleReport.RIGHT_MARGIN - BattleReport.WIDTH
	assert_true(left > screen.x * 0.5 + Compass.WIDTH * 0.5, "right of the compass and the war notices")
	assert_true(BattleReport.TOP_MARGIN > 200.0, "under the kill feed")
	var feed_top: float = screen.y - RewardFeed.BOTTOM_CLEARANCE - RewardFeed.LINE_HEIGHT * RewardFeed.MAX_LINES
	assert_true(BattleReport.TOP_MARGIN + 340.0 < feed_top, "and above the reward feed, with room for the table")
	assert_true(report != null)


# --- Party mates --------------------------------------------------------------------------------

func _party_client(names: Array[String]) -> FakeClient:
	var client: FakeClient = _track(FakeClient.new()) as FakeClient
	var roster := NetMessages.PartyRoster.new()
	roster.members.append(NetMessages.PartyRoster.Member.make(OWN_ID, "Ana"))
	for i: int in names.size():
		roster.members.append(NetMessages.PartyRoster.Member.make(OWN_ID + 1 + i, names[i]))
	client.get_party().apply_roster(roster)
	return client


func _status_for(client: FakeClient, id: int, at: Vector3, now_msec: int, bits: int = 0) -> void:
	var status := NetMessages.PartyStatus.new()
	status.members.append(NetMessages.PartyStatus.MemberStatus.make(id, 255, 200, bits, at))
	client.get_party().apply_status(status, now_msec)


func test_party_positions_slide_between_the_two_hertz_updates() -> void:
	var client: FakeClient = _party_client(["Bruno"])
	var member: PartyState.Member = client.get_party().get_member(OWN_ID + 1)
	assert_eq(member.get_smoothed_position(0), Vector3.ZERO, "without a status there is no position yet")
	_status_for(client, OWN_ID + 1, Vector3(100.0, 0.0, 0.0), 1000)
	assert_eq(member.get_smoothed_position(1000), Vector3(100.0, 0.0, 0.0), "the first one is taken as it is")
	_status_for(client, OWN_ID + 1, Vector3(110.0, 0.0, 0.0), 1500)
	assert_near(member.get_smoothed_position(1500).x, 100.0, 0.001, "a new update starts where the mate was drawn")
	assert_near(member.get_smoothed_position(1750).x, 105.0, 0.001, "halfway through half way")
	assert_near(member.get_smoothed_position(2000).x, 110.0, 0.001, "and arrives a half second later")
	assert_near(member.get_smoothed_position(5000).x, 110.0, 0.001, "and stays")
	_status_for(client, OWN_ID + 1, Vector3(130.0, 0.0, 0.0), 2100)
	assert_near(member.get_smoothed_position(2100).x, 110.0, 0.001, "an update in the middle of a slide continues from where it is drawn")


func test_the_tracker_gives_the_mates_but_not_the_player_and_marks_them_as_party_markers() -> void:
	var client: FakeClient = _party_client(["Bruno", "Carla"])
	_status_for(client, OWN_ID + 1, Vector3(0.0, 0.0, 200.0), 0)
	var entries: Array[Dictionary] = PartyTracker.collect(client, 0)
	assert_eq(entries.size(), 1, "the player is not a mate and Carla has no position yet")
	assert_eq(entries[0]["name"], "Bruno")
	assert_eq(entries[0]["position"], Vector3(0.0, 0.0, 200.0), "not in view: the PARTY_STATUS position")
	var markers: Array[WorldMarker] = PartyTracker.markers(client, 0)
	assert_eq(markers.size(), 1)
	assert_eq(markers[0].kind, WorldMarker.Kind.PARTY)
	_status_for(client, OWN_ID + 1, Vector3(0.0, 0.0, 200.0), 0, NetMessages.STATUS_DEAD)
	assert_true(PartyTracker.collect(client, 0)[0]["dead"], "a dead mate is flagged")
	assert_true(PartyTracker.markers(client, 0)[0].color.a < 1.0, "and dimmed")
	var lonely: FakeClient = _track(FakeClient.new()) as FakeClient
	assert_eq(PartyTracker.collect(lonely).size(), 0, "no party, no mates")


func test_the_compass_shows_a_mate_in_the_arc_and_an_arrow_at_the_edge_outside_it() -> void:
	var compass: Compass = _track(Compass.new()) as Compass
	var here := Vector3.ZERO
	var ahead: WorldMarker = WorldMarker.make(&"party_1", WorldMarker.Kind.PARTY, "Bruno", Vector3(0.0, 0.0, -250.0),
			Color.WHITE)
	var behind: WorldMarker = WorldMarker.make(&"party_2", WorldMarker.Kind.PARTY, "Carla", Vector3(250.0, 0.0, 10.0),
			Color.WHITE)
	var markers: Array[WorldMarker] = [ahead, behind]
	compass.update_view(0.0, here, markers)
	assert_eq(compass.get_visible_markers().size(), 1, "the mate straight ahead is on the tape")
	assert_near(float(compass.get_visible_markers()[0]["x"]), Compass.WIDTH * 0.5, 0.5, "at its heading")
	var edge: Array[Dictionary] = compass.get_edge_party()
	assert_eq(edge.size(), 1, "the one to the east is outside the 180 degree arc")
	assert_eq(int(edge[0]["side"]), 1, "on the right")
	# Facing south-east they swap.
	compass.update_view(deg_to_rad(-135.0), here, markers)
	assert_eq(compass.get_visible_markers().size(), 1)
	assert_eq(int(compass.get_edge_party()[0]["side"]), -1, "the one ahead is now to the left")
	# Two mates at the same heading merge into one icon.
	var twin: WorldMarker = WorldMarker.make(&"party_3", WorldMarker.Kind.PARTY, "Dora", Vector3(0.0, 0.0, -240.0), Color.WHITE)
	var pair: Array[WorldMarker] = [ahead, twin]
	compass.update_view(0.0, here, pair)
	var drawn: Array[Dictionary] = compass.get_drawn_markers()
	assert_eq(drawn.size(), 1, "mates that touch merge")
	assert_eq(int(drawn[0]["merged"]), 2)


func test_a_mate_250_metres_away_is_in_its_place_on_the_minimap_at_the_edge() -> void:
	var player := Vector3(0.0, 0.0, -134.0)
	var mate_position := Vector3(140.0, 0.0, 60.0)
	var entries: Array[Dictionary] = [{"net_id": 2, "name": "Bruno", "position": mate_position, "realm": VARDHEIM,
			"dead": false, "drawn": false}]
	var ppm: float = 200.0 / 160.0
	var center := Vector2(100.0, 100.0)
	var no_icons: Array[Dictionary] = []
	var icons: Array[Dictionary] = Minimap.select_party(entries, player, ppm, center, 100.0, no_icons)
	assert_eq(icons.size(), 1, "a mate outside the interest radius and outside the circle is still there")
	assert_true(bool(icons[0]["rim"]), "stuck to the ring")
	var expected: Vector2 = (Minimap.world_to_minimap(mate_position, player, ppm, center) - center).normalized()
	var actual: Vector2 = ((icons[0]["point"] as Vector2) - center).normalized()
	assert_true(expected.distance_to(actual) < 0.001, "in the direction they are in")
	assert_near((icons[0]["point"] as Vector2).distance_to(center), 100.0 - Minimap.ICON_SIZE, 0.01, "on the ring")
	# Inside the circle it is a glyph at its place, and two that touch merge.
	var near_entries: Array[Dictionary] = [
		{"net_id": 2, "name": "Bruno", "position": player + Vector3(10.0, 0.0, 0.0), "realm": VARDHEIM, "dead": false, "drawn": true},
		{"net_id": 3, "name": "Carla", "position": player + Vector3(10.5, 0.0, 0.0), "realm": VARDHEIM, "dead": false, "drawn": true},
		{"net_id": 4, "name": "Dora", "position": player + Vector3(-30.0, 0.0, 0.0), "realm": VARDHEIM, "dead": false, "drawn": true},
	]
	var near: Array[Dictionary] = Minimap.select_party(near_entries, player, ppm, center, 100.0, no_icons)
	assert_eq(near.size(), 2, "the two that touch are one")
	assert_false(bool(near[0]["rim"]))
	assert_eq(int(near[0]["merged"]), 2)
	# On top of a place icon: a ring around it.
	var fort: WorldMarker = WorldMarker.make(&"fort", WorldMarker.Kind.FORT, "Fort", player + Vector3(10.0, 0.0, 0.0), Color.WHITE)
	var markers: Array[WorldMarker] = [fort]
	var placed: Array[Dictionary] = Minimap.select_icons(markers, &"", player, ppm, center, 100.0)
	var over: Array[Dictionary] = Minimap.select_party([near_entries[0]], player, ppm, center, 100.0, placed)
	assert_true(bool(over[0]["on_icon"]), "a mate on a place icon becomes a ring around it")


func test_the_minimap_refresh_takes_the_party_from_the_client() -> void:
	var client: FakeClient = _party_client(["Bruno"])
	_status_for(client, OWN_ID + 1, Vector3(140.0, 0.0, 60.0), Time.get_ticks_msec())
	var minimap: Minimap = _track(Minimap.new()) as Minimap
	minimap.bind(client, null, null, null)
	var character: PlayerCharacter = (load("res://scenes/characters/player_character.tscn") as PackedScene).instantiate() as PlayerCharacter
	_track(character)
	character.position = Vector3(0.0, 0.0, -134.0)
	client.set(&"_character", character)
	minimap.refresh()
	assert_eq(minimap.get_party_icons().size(), 1, "the minimap shows the mate")
	assert_true(bool(minimap.get_party_icons()[0]["rim"]), "at the edge")


func test_the_map_lists_the_party_in_its_legend_and_places_the_mate_anywhere_in_the_zone() -> void:
	var client: FakeClient = _party_client(["Bruno"])
	_status_for(client, OWN_ID + 1, Vector3(140.0, 0.0, 60.0), Time.get_ticks_msec())
	var map := WorldMap.new()
	_track(map)
	map.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	map.size = Vector2(1920.0, 1080.0)
	var definition: ZoneMapDefinition = ZoneMapDefinition.load_for_zone(MAP_ZONE)
	map.bind(client, null, null, definition, null)
	map.open()
	map.refresh()
	var kinds: Array = []
	for entry: Dictionary in map.get_legend_entries():
		kinds.append(entry["kind"])
	assert_true(kinds.has(&"party"), "the legend has the party")
	var at: Vector2 = map.world_to_screen(Vector3(140.0, 0.0, 60.0))
	assert_true(map.get_map_rect().has_point(at), "the mate's place is on the map")
	map.close()


# --- The HUD over the network -------------------------------------------------------------------

func _add_client(realm: int, bot_seed: int) -> NetClient:
	var viewport: SubViewport = NetHarness.make_world_viewport(_root, "")
	_viewports.append(viewport)
	var client: NetClient = NetHarness.start_bot(viewport, _port, realm, bot_seed)
	_clients.append(client)
	return client


func _wait_until(condition: Callable, max_frames: int = WAIT_FRAMES) -> bool:
	for _i: int in max_frames:
		if condition.call():
			return true
		await tree.physics_frame
	return condition.call()


func _enters(client: NetClient) -> bool:
	var entered: bool = await _wait_until(func() -> bool:
		return client.get_state() == NetClient.State.IN_WORLD and client.get_inventory().has_inventory())
	if entered:
		var brain := CombatFixture.ScriptBrain.new(1)
		brain.script_fn = func(tick: int, _position: Vector3, yaw: float) -> PlayerInput:
			var input := PlayerInput.new()
			input.tick = tick
			input.look_yaw = yaw
			return input
		(client.get_meta(&"controller") as LocalPlayerController).set_bot(brain)
	return entered


func _make_hud(client: NetClient, viewport: SubViewport) -> HUD:
	var character: PlayerCharacter = client.get_character()
	var rig: CameraRig = (load(CAMERA_RIG_SCENE_PATH) as PackedScene).instantiate() as CameraRig
	viewport.add_child(rig)
	rig.set_scripted_look(true)
	rig.set_target(character.get_camera_target(), character)
	rig.set_look(0.0, 0.0)
	var hud: HUD = (load(HUD_SCENE_PATH) as PackedScene).instantiate() as HUD
	viewport.add_child(hud)
	hud.bind(character, rig)
	hud.bind_net(client, NetHarness.get_world(viewport))
	return hud


func test_a_hollow_kill_and_a_level_up_over_the_network() -> void:
	_port = NetHarness.free_udp_port()
	_server_viewport = NetHarness.make_world_viewport(_root, "")
	var config := ServerConfig.new()
	config.port = _port
	config.zone_id = ZONE_ID
	config.max_players = 8
	config.debug_commands = true
	_server = NetHarness.start_server(_server_viewport, config)
	if not assert_true(_server != null, "the server starts"):
		return
	_server.get_progress().log_sink = func(_text: String) -> void: pass
	await wait_physics_frames(3)
	var ana: NetClient = _add_client(VARDHEIM, 1)
	var bruno: NetClient = _add_client(VARDHEIM, 2)
	var carla: NetClient = _add_client(SOLMARCH, 3)
	if not assert_true(await _enters(ana) and await _enters(bruno) and await _enters(carla), "the three get in"):
		return
	var ana_id: int = ana.get_net_id()
	_server.teleport(ana_id, Vector3(0.0, 0.05, -6.0))
	_server.teleport(bruno.get_net_id(), Vector3(-2.0, 0.05, 0.0))
	_server.teleport(carla.get_net_id(), Vector3(2.0, 0.05, 0.0))
	var all_seen: bool = await _wait_until(func() -> bool:
		var view: RemotePlayerView = bruno.get_remote_world().get_view(ana_id)
		var enemy_view: RemotePlayerView = carla.get_remote_world().get_view(ana_id)
		return view != null and view.is_drawn() and enemy_view != null and enemy_view.is_drawn(), 300)
	if not assert_true(all_seen, "Bruno and Carla see Ana"):
		return
	var ana_hud: HUD = _make_hud(ana, _viewports[0])
	var bruno_hud: HUD = _make_hud(bruno, _viewports[1])
	var carla_hud: HUD = _make_hud(carla, _viewports[2])
	var ana_progress: ProgressHud = ana_hud.get_progress_hud()
	assert_true(ana_progress != null, "the HUD has its progress interface online")
	var bar: XpBar = ana_progress.get_xp_bar()
	var feed: RewardFeed = ana_progress.get_reward_feed()

	# --- A Hollow kill: the bar moves and "+40 XP +2 gold · Hollow" shows in the frame of the PROGRESS_UPDATE. ----
	var arrivals: Array[Dictionary] = []
	ana.progress_updated.connect(func(update: ProgressMessages.ProgressUpdate) -> void:
		# Connected after the HUD's own handler: this is the same frame and the same signal.
		arrivals.append({"gained": update.gained, "frame": Engine.get_process_frames(), "lines": feed.get_line_count(),
				"text": feed.get_line_text(0), "target": bar.get_target_fraction(), "to_next": update.xp_to_next,
				"xp": update.xp_in_level}))
	var hollow: NpcDefinition = NpcCatalog.get_definition(&"hollow")
	assert_true(hollow != null, "the Hollow's definition")
	var before: float = bar.get_target_fraction()
	_server.get_progress().on_npc_killed(hollow, PackedInt32Array([ana_id]), _server.get_tick())
	var paid: bool = await _wait_until(func() -> bool: return not arrivals.is_empty() and int(arrivals[0]["gained"]) > 0, 300)
	if not assert_true(paid, "the PROGRESS_UPDATE of the kill arrives"):
		return
	assert_eq(arrivals[0]["gained"], 40, "40 XP")
	assert_eq(arrivals[0]["lines"], 1, "one line, already there when the message is handled")
	assert_eq(arrivals[0]["text"], "+40 XP +2 gold · Hollow", "with its gold")
	assert_near(float(arrivals[0]["target"]), float(arrivals[0]["xp"]) / float(arrivals[0]["to_next"]), 0.0001,
			"the bar already points at the new fraction")
	assert_true(float(arrivals[0]["target"]) > before, "it moved")
	# A second kill adds to the same line.
	_server.get_progress().on_npc_killed(hollow, PackedInt32Array([ana_id]), _server.get_tick())
	var again: bool = await _wait_until(func() -> bool: return feed.get_total_xp() >= 80, 300)
	assert_true(again, "the second kill arrives")
	assert_eq(feed.get_line_count(), 1, "grouped")
	assert_eq(feed.get_total_xp(), 80, "without duplicating")
	assert_true(feed.get_line_text(0).begins_with("+80 XP +4 gold · Hollow"), "the sums")
	assert_true(ana_progress.get_play_count(ProgressHud.SOUND_XP) >= 1, "the XP tick sounded")
	feed.advance(RewardFeed.LINE_SECONDS + 1.0)
	assert_eq(feed.get_line_count(), 0, "and it expires")

	# --- A level up: the title and flash for Ana, the flash for Bruno (same realm) and nothing for Carla. -------------
	var curve: LevelCurve = LevelCurve.shared()
	var level_before: int = ana.get_progress().get_level()
	ana.send_debug_command(NetProtocol.DEBUG_XP_ADD, NetMessages.DebugCommand.xp_add(curve.total_to(level_before + 2)).payload)
	var up: bool = await _wait_until(func() -> bool:
		return ana.get_progress().get_level() > level_before and ana_progress.get_level_banner().is_showing() 				and bruno_hud.get_progress_hud().get_burst_count() >= 1, 600)
	if not assert_true(up, "the level up reaches Ana and her realm"):
		return
	var level: int = ana.get_progress().get_level()
	assert_eq(ana_progress.get_level_banner().get_text(), "Level %d" % level, "the title says the new level")
	assert_eq(ana_progress.get_burst_count(), 1, "Ana sees the flash on herself")
	assert_eq(ana_progress.get_play_count(ProgressHud.SOUND_LEVEL_UP), 1, "and hears it")
	assert_eq(bruno_hud.get_progress_hud().get_burst_count(), 1, "Bruno, from her realm, sees the flash over her")
	assert_eq(bruno_hud.get_progress_hud().get_play_count(ProgressHud.SOUND_LEVEL_UP), 0, "without the title or the sound")
	assert_false(bruno_hud.get_progress_hud().get_level_banner().is_showing(), "the title is only for who levels up")
	await wait_physics_frames(40)
	assert_eq(carla_hud.get_progress_hud().get_burst_count(), 0, "Carla, from the other realm, sees nothing")
	var flash_group: Array[Node] = tree.get_nodes_in_group(LevelUpBurst.GROUP)
	assert_true(flash_group.size() >= 2, "the flashes are in the light effects group")
