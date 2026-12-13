extends TestCase
## Regression tests of the HUD polish of wave 6: damage numbers that keep out of the notice strips, the gate bar
## text, stale war notices, world markers below the compass, the label pushed away from the crosshair and the
## knocked-down mark.

const NET_ID: int = 900
const VARDHEIM: int = NetProtocol.Realm.VARDHEIM
const SOLMARCH: int = NetProtocol.Realm.SOLMARCH
const OTHER_FORT: int = 901


func _war(net_id: int, war_event: int, realm: int) -> NetMessages.EntityEvent:
	return NetMessages.EntityEvent.war(net_id, 10, war_event, realm)


func test_damage_numbers_leave_the_reserved_strips() -> void:
	var strip := Rect2(Vector2(700.0, 260.0), Vector2(520.0, 108.0))
	var inside := Rect2(Vector2(900.0, 300.0), Vector2(60.0, 28.0))
	var moved: Rect2 = DamageNumbers.avoid_rects(inside, [strip])
	assert_false(moved.intersects(strip), "a number inside the strip is pushed out of it")
	assert_eq(moved.size, inside.size)
	var outside := Rect2(Vector2(100.0, 300.0), Vector2(60.0, 28.0))
	assert_eq(DamageNumbers.avoid_rects(outside, [strip]), outside, "one that is outside stays where it is")
	# It never jumps to the upper side: a number just below the strip stays below it.
	var rising := Rect2(Vector2(900.0, 360.0), Vector2(60.0, 28.0))
	assert_true(DamageNumbers.avoid_rects(rising, [strip]).position.y >= strip.end.y)


func test_damage_numbers_use_the_provider_when_placing() -> void:
	var numbers := DamageNumbers.new()
	numbers.size = Vector2(1920.0, 1080.0)
	tree.root.add_child(numbers)
	# Without a camera the number is at the center of the screen: the strip is put over it.
	var strip := Rect2(Vector2(0.0, 480.0), Vector2(1920.0, 120.0))
	var free_label: Label = numbers.add_number(1, Vector3.ZERO, 100)
	var free_position: Vector2 = free_label.position
	numbers.clear()
	numbers.reserved_provider = func() -> Array: return [strip]
	var label: Label = numbers.add_number(1, Vector3.ZERO, 100)
	var drawn := Rect2(label.position + label.size * 0.5 - label.get_minimum_size() * 0.5, label.get_minimum_size())
	assert_true(label.position != free_position, "the provider moved the number")
	assert_false(drawn.intersects(strip), "the number is not left over the reserved strip")
	tree.root.remove_child(numbers)
	numbers.free()


func test_stacked_numbers_keep_their_spacing_when_a_strip_pushes_them() -> void:
	var strip := Rect2(Vector2(700.0, 300.0), Vector2(520.0, 90.0))
	var first := Rect2(Vector2(900.0, 330.0), Vector2(40.0, 24.0))
	var second := Rect2(Vector2(905.0, 330.0), Vector2(40.0, 24.0))
	var a: Rect2 = DamageNumbers.place_stacked(first, 0.0, [strip])
	var b: Rect2 = DamageNumbers.place_stacked(second, DamageNumbers.STACK_STEP_PX, [strip])
	assert_false(a.intersects(strip) or b.intersects(strip), "neither is left on the strip")
	assert_false(a.intersects(b), "and they do not pile on each other under it")
	assert_true(absf(b.position.y - a.position.y) >= DamageNumbers.STACK_STEP_PX - 0.01, "they keep the stack step")
	# Without a strip the stack still grows upward.
	var free: Rect2 = DamageNumbers.place_stacked(second, DamageNumbers.STACK_STEP_PX, [])
	assert_true(free.position.y < second.position.y)


func test_markers_do_not_land_on_the_fort_panel() -> void:
	var markers := WorldMarkers.new()
	assert_eq(markers.top_margin(), WorldMarkers.TOP_MARGIN, "without a provider the margin is the compass one")
	markers.top_clearance_provider = func() -> float: return 185.0
	assert_true(markers.top_margin() >= 185.0, "with the fort panel visible markers stay below it")
	markers.top_clearance_provider = func() -> float: return 0.0
	assert_eq(markers.top_margin(), WorldMarkers.TOP_MARGIN)
	markers.free()


func test_the_gate_bar_text_is_larger_and_outlined() -> void:
	var panel := CapturePanel.new()
	tree.root.add_child(panel)
	var gate: FractionBar = panel.find_child("Puerta", true, false) as FractionBar
	assert_not_null(gate)
	assert_true(gate.font_size >= 14, "gate text is at least 14 px")
	assert_true(gate.outline_size >= 5, "with a heavy outline")
	assert_true(gate.custom_minimum_size.y >= 18.0)
	tree.root.remove_child(panel)
	panel.free()


func test_a_capture_drops_the_waiting_notices_it_makes_obsolete() -> void:
	var banners := WarBanners.new()
	tree.root.add_child(banners)
	banners.show_war_event(_war(NET_ID, WarEvents.UNDER_ATTACK, VARDHEIM))
	banners.show_war_event(_war(NET_ID, WarEvents.CAPTURE_STARTED, VARDHEIM))
	banners.show_war_event(_war(OTHER_FORT, WarEvents.GATE_BROKEN, SOLMARCH))
	assert_eq(banners.get_banner_count(), 3)
	banners.show_war_event(_war(NET_ID, WarEvents.FORT_CAPTURED, VARDHEIM))
	var texts: PackedStringArray = banners.get_texts()
	assert_eq(texts.size(), 3, "the stale capture start leaves; the capture and the other fort's notice stay")
	assert_true(texts[0].contains("ataca"), "the visible notice is not cut halfway")
	assert_false(" ".join(texts).contains("empieza a capturar"))
	assert_true(texts[2].contains("capturado"))
	banners.clear()
	banners.show_war_event(_war(OTHER_FORT, WarEvents.CAPTURE_STARTED, SOLMARCH))
	banners.show_war_event(_war(OTHER_FORT, WarEvents.CAPTURE_STARTED, SOLMARCH))
	banners.show_war_event(_war(OTHER_FORT, WarEvents.FORT_RESET, 0))
	assert_eq(banners.get_banner_count(), 2, "a reset also drops the waiting capture notice")
	tree.root.remove_child(banners)
	banners.free()


func test_discard_stale_keeps_the_visible_one() -> void:
	var banners := WarBanners.new()
	tree.root.add_child(banners)
	banners.add_banner("visible", Color.WHITE, false, null, NET_ID, WarEvents.CAPTURE_STARTED)
	banners.add_banner("waiting", Color.WHITE, false, null, NET_ID, WarEvents.GATE_BROKEN)
	banners.add_banner("unknown", Color.WHITE)
	assert_eq(banners.discard_stale(NET_ID), 1)
	assert_eq(banners.get_texts(), PackedStringArray(["visible", "unknown"]))
	tree.root.remove_child(banners)
	banners.free()


func test_the_label_is_pushed_up_or_aside_never_down() -> void:
	var aim := Vector2(960.0, 540.0)
	var below := Rect2(Vector2(900.0, 600.0), Vector2(120.0, 18.0))
	var bounds := Rect2(Vector2(2.0, 92.0), Vector2(1916.0, 900.0))
	var pushed: Rect2 = WorldMarkers.push_from_aim(below, aim, WorldMarkers.LABEL_MIN_AIM_DISTANCE, bounds)
	var nearest := Vector2(clampf(aim.x, pushed.position.x, pushed.end.x), clampf(aim.y, pushed.position.y, pushed.end.y))
	assert_true(nearest.distance_to(aim) >= WorldMarkers.LABEL_MIN_AIM_DISTANCE - 0.01)
	assert_true(pushed.end.y <= aim.y + 0.01 or pushed.position.x >= aim.x + 149.0 or pushed.end.x <= aim.x - 149.0,
			"it ends above the crosshair or to one side, not on the character below it")
	assert_true(bounds.encloses(pushed))
	# If up does not fit, it goes to a side.
	var tight := Rect2(Vector2(2.0, 450.0), Vector2(1916.0, 300.0))
	var side: Rect2 = WorldMarkers.push_from_aim(Rect2(Vector2(900.0, 500.0), Vector2(120.0, 18.0)), aim, 150.0, tight)
	assert_true(tight.encloses(side))
	assert_true(side.position.x >= aim.x + 149.0 or side.end.x <= aim.x - 149.0)


func test_a_label_moved_aside_never_stays_below_the_crosshair() -> void:
	var aim := Vector2(800.0, 450.0)
	var below_left := Rect2(Vector2(700.0, 500.0), Vector2(60.0, 18.0))
	var pushed: Rect2 = WorldMarkers.push_from_aim(below_left, aim, WorldMarkers.LABEL_MIN_AIM_DISTANCE,
			Rect2(Vector2(2.0, 92.0), Vector2(1916.0, 900.0)))
	assert_true(pushed.position != below_left.position, "it was too close to the crosshair, so it moved")
	assert_true(pushed.end.y <= aim.y + 0.01, "it ends at the crosshair height at most, not over the character")


func test_markers_stuck_to_the_top_stay_below_the_compass() -> void:
	var camera := Camera3D.new()
	tree.root.add_child(camera)
	camera.global_position = Vector3(0.0, 1.7, 0.0)
	camera.look_at(Vector3(0.0, 1.7, -10.0))
	camera.make_current()
	var projected: Dictionary = WorldMarkers.project(camera, Vector2(1920.0, 1080.0), Vector3(0.0, 400.0, -50.0),
			WorldMarkers.EDGE_MARGIN, WorldMarkers.BOTTOM_MARGIN, WorldMarkers.TOP_MARGIN)
	assert_true(bool(projected["on_edge"]))
	assert_true((projected["screen"] as Vector2).y >= Compass.TOP_MARGIN + Compass.HEIGHT + 20.0,
			"the icon and its distance are below the compass and its heading plate")
	tree.root.remove_child(camera)
	camera.free()


func test_the_downed_mark_is_a_triangle_pointing_down() -> void:
	var points: PackedVector2Array = Nameplate.downed_mark_points(Vector2(10.0, 10.0))
	assert_eq(points.size(), 3, "three vertices: not the enemy diamond")
	assert_eq(points[0].y, points[1].y, "the flat side is on top")
	assert_true(points[2].y > points[0].y, "and the tip points down")
	assert_near(points[2].x, 10.0, 0.0001, "centered under the flat side")


func test_downed_color_is_not_the_telegraph_amber() -> void:
	var downed: Color = CombatIcons.DOWNED_COLOR
	var amber: Color = UIPalette.TELEGRAPH
	assert_true(absf(downed.r - amber.r) + absf(downed.g - amber.g) + absf(downed.b - amber.b) > 0.8,
			"knocked down and telegraph have different colors")
	assert_eq(DownedNotice.DOWNED_COLOR, downed)


# --- The progress interface in the HUD (UI-71, UI-72) --------------------------------------------

# Rectangles (1920 x 1080) of the pieces that share the screen with the progress interface, from the constants that place them.
func _screen_rects(capture_height: float) -> Dictionary[String, Rect2]:
	var screen := Vector2(1920.0, 1080.0)
	var center_x: float = screen.x * 0.5
	var rects: Dictionary[String, Rect2] = {}
	rects["action_bar"] = Rect2(Vector2(center_x + HUD.ACTION_BAR_RECT.position.x, screen.y + HUD.ACTION_BAR_RECT.position.y),
			HUD.ACTION_BAR_RECT.size)
	rects["status_row"] = Rect2(Vector2(center_x + HUD.STATUS_ROW_RECT.position.x, screen.y + HUD.STATUS_ROW_RECT.position.y),
			HUD.STATUS_ROW_RECT.size)
	rects["compass"] = Rect2(Vector2(center_x - Compass.WIDTH * 0.5, Compass.TOP_MARGIN), Vector2(Compass.WIDTH, Compass.HEIGHT))
	rects["capture_panel"] = Rect2(Vector2(center_x - CapturePanel.PANEL_WIDTH * 0.5, CapturePanel.TOP_MARGIN),
			Vector2(CapturePanel.PANEL_WIDTH, capture_height))
	rects["war_band"] = Rect2(Vector2(center_x - WarBanners.MIN_WIDTH * 0.5, WarBanners.TOP_OFFSET), Vector2(WarBanners.MIN_WIDTH, 52.0))
	rects["boss_bar"] = Rect2(Vector2(center_x - 260.0, BossBar.TOP_OFFSET), Vector2(520.0, 52.0))
	rects["kill_feed"] = Rect2(Vector2(screen.x - KillFeed.RIGHT_MARGIN - KillFeed.WIDTH, KillFeed.TOP_MARGIN),
			Vector2(KillFeed.WIDTH, 30.0 * KillFeed.MAX_ENTRIES))
	rects["minimap"] = Rect2(Vector2(screen.x - Minimap.DIAMETER - Minimap.MARGIN, screen.y - Minimap.DIAMETER - Minimap.BOTTOM_MARGIN),
			Vector2(Minimap.DIAMETER, Minimap.DIAMETER))
	rects["chat"] = Rect2(Vector2(ChatBox.MARGIN_LEFT, screen.y - ChatBox.MARGIN_BOTTOM - ChatBox.HEIGHT), Vector2(ChatBox.WIDTH, ChatBox.HEIGHT))
	return rects


# The real height of the capture panel in its tallest state: capturing, contested, "under attack", with the present row and
# the gate bar. A constant would hide the panel growing.
func _tallest_capture_panel_height() -> float:
	var definition: FortressDefinition = load("res://data/fortresses/vado_gris.tres") as FortressDefinition
	var state := FortressState.initial(definition, 0)
	var values: Dictionary = {FortressFields.PHASE: FortressState.Phase.CAPTURING, FortressFields.CAPTURE_REALM: VARDHEIM,
			FortressFields.CAPTURE_RATE: 1, FortressFields.CONTESTED: 1, FortressFields.UNDER_ATTACK_UNTIL_TICK: 1000,
			FortressFields.PRESENCE_BASE + VARDHEIM: 3, FortressFields.PRESENCE_BASE + SOLMARCH: 2,
			FortressFields.PRESENCE_BASE + NetProtocol.Realm.ASKARRA: 1}
	for field_id: int in values:
		FortressFields.set_value(state, field_id, int(values[field_id]))
	var panel := CapturePanel.new()
	tree.root.add_child(panel)
	panel.bind(null, null, VARDHEIM)
	panel.show_state(state, 0.5, "Fuerte del Vado Gris", 10)
	panel.visible = true
	await wait_process_frames(2)
	var height: float = maxf(panel.size.y, panel.get_combined_minimum_size().y)
	assert_true(panel.is_progress_shown() and panel.is_presence_shown() and panel.is_gate_shown(), "the tallest state is built")
	tree.root.remove_child(panel)
	panel.free()
	return height


func test_the_progress_pieces_do_not_overlap_the_rest_of_the_hud() -> void:
	var screen := Vector2(1920.0, 1080.0)
	var rects: Dictionary[String, Rect2] = _screen_rects(await _tallest_capture_panel_height())
	var bar := Rect2(Vector2((screen.x - XpBar.BAR_WIDTH) * 0.5, screen.y - XpBar.BOTTOM_MARGIN - XpBar.BAR_HEIGHT),
			Vector2(XpBar.BAR_WIDTH, XpBar.BAR_HEIGHT))
	var feed := Rect2(Vector2(screen.x - RewardFeed.RIGHT_MARGIN - RewardFeed.WIDTH,
			screen.y - RewardFeed.BOTTOM_CLEARANCE - RewardFeed.LINE_HEIGHT * RewardFeed.MAX_LINES),
			Vector2(RewardFeed.WIDTH, RewardFeed.LINE_HEIGHT * RewardFeed.MAX_LINES))
	var banner := Rect2(Vector2((screen.x - LevelUpBanner.WIDTH) * 0.5, LevelUpBanner.TOP_MARGIN),
			Vector2(LevelUpBanner.WIDTH, LevelUpBanner.HEIGHT + LevelUpBanner.LIST_HEIGHT))
	var report := Rect2(Vector2(screen.x - BattleReport.RIGHT_MARGIN - BattleReport.WIDTH, BattleReport.TOP_MARGIN),
			Vector2(BattleReport.WIDTH, 330.0))
	var pieces: Dictionary[String, Rect2] = {"xp_bar": bar, "reward_feed": feed, "level_banner": banner, "battle_report": report}
	for piece: String in pieces:
		var rect: Rect2 = pieces[piece]
		assert_true(Rect2(Vector2.ZERO, screen).encloses(rect), "%s is inside the screen" % piece)
		for other: String in rects:
			assert_false(rect.intersects(rects[other]), "%s does not overlap %s" % [piece, other])
	assert_false(feed.intersects(report), "the feed and the report do not overlap")
	# The title pops in 1.45 times larger around its centre: the biggest rectangle it ever covers.
	# It grows around the centre of the title, with the list of unlocks hanging under it.
	var pivot: Vector2 = banner.position + Vector2(LevelUpBanner.WIDTH, LevelUpBanner.HEIGHT) * 0.5
	var popped := Rect2(pivot - (pivot - banner.position) * LevelUpBanner.POP_SCALE, banner.size * LevelUpBanner.POP_SCALE)
	for other: String in rects:
		assert_false(popped.intersects(rects[other]), "level_banner (at its largest) does not overlap %s" % other)
	assert_true(rects["capture_panel"].size.y > 116.0, "the capture panel in its tallest state is measured, not assumed")
	assert_true(bar.position.y >= rects["action_bar"].end.y, "the XP bar is right under the action bar")
