class_name RewardFeed
extends Control
## What the player just earned, grouped by where it came from (UI-71, docs/progression.md sections 6.2 and 6.3):
## "+40 XP +2 gold · Hollow", "+10 XP +1 merit · Kill", "+300 XP +20 gold · Capture".
## [br][br]
## [b]Grouping.[/b] The server pays XP in a PROGRESS_UPDATE ([member ProgressMessages.ProgressUpdate.gained] and its
## [member ProgressMessages.ProgressUpdate.source]) and coins in a WALLET_UPDATE ([member
## ProgressMessages.WalletUpdate.delta] and its [member ProgressMessages.WalletUpdate.reason]), both at most once
## every 10 ticks. They are added to one line per source ([method source_of_reason] puts a wallet reason under the
## XP source it belongs to), so a Hollow kill is a single line however many packets carry it, and a second kill
## while the line is on screen adds to it (and to its count) instead of stacking another one. Only the lines of a
## kill ([method is_counted_source]) show the count: a capture's XP arrives as one packet per second in the circle. A message with
## nothing gained (the full state on entering, a spend) adds nothing, so nothing is ever counted twice.
## [br][br]
## [b]Life.[/b] At most [constant MAX_LINES] lines; a line expires [constant LINE_SECONDS] s after its last gain (and
## fades during the last [constant FADE_SECONDS]). A line for a new source when the screen is full replaces the
## oldest one. It sits at the bottom right, above the minimap, with the newest line at the bottom. Time is driven by
## [method advance] (tests call it with exact steps). Client only.

## Sources a line can have: the XP source or the reason of the coins that arrived, as a name.
const SOURCE_NPC: StringName = &"npc"
const SOURCE_PVP: StringName = &"pvp"
const SOURCE_CAPTURE: StringName = &"capture"
const SOURCE_GM: StringName = &"gm"
const SOURCE_OTHER: StringName = &"other"

const MAX_LINES: int = 3
const LINE_SECONDS: float = 4.5
const FADE_SECONDS: float = 0.7
const WIDTH: float = 520.0
const LINE_HEIGHT: float = 26.0
const FONT_SIZE: int = 18
## Distance (px) from the screen's right edge, and from its bottom edge to the bottom of the newest line: above the minimap
## (200 px, 16 px margin, 64 px from the bottom) with a gap.
const RIGHT_MARGIN: float = 16.0
const BOTTOM_CLEARANCE: float = 296.0
const TEXT_OUTLINE: Color = Color(0.0, 0.0, 0.0, 0.9)
const SOURCE_COLORS: Dictionary[StringName, Color] = {
	SOURCE_NPC: Color(1.0, 0.9, 0.55, 1.0),
	SOURCE_PVP: Color(1.0, 0.62, 0.52, 1.0),
	SOURCE_CAPTURE: Color(0.78, 0.92, 1.0, 1.0),
	SOURCE_GM: Color(0.85, 0.8, 1.0, 1.0),
	SOURCE_OTHER: Color(0.93, 0.92, 0.88, 1.0),
}

# One line per source: {"source", "xp", "gold", "merits", "count", "left"}, oldest first.
var _lines: Array[Dictionary] = []
var _labels: Array[Label] = []
var _total_xp: int = 0


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	name = "RewardFeed"
	custom_minimum_size = Vector2(WIDTH, LINE_HEIGHT * MAX_LINES)
	for i: int in MAX_LINES:
		var label := Label.new()
		label.mouse_filter = Control.MOUSE_FILTER_IGNORE
		label.horizontal_alignment = HORIZONTAL_ALIGNMENT_RIGHT
		label.vertical_alignment = VERTICAL_ALIGNMENT_CENTER
		label.size = Vector2(WIDTH, LINE_HEIGHT)
		label.position = Vector2(0.0, float(i) * LINE_HEIGHT)
		label.add_theme_font_override("font", UIFonts.body_semibold())
		label.add_theme_font_size_override("font_size", FONT_SIZE)
		label.add_theme_color_override("font_outline_color", TEXT_OUTLINE)
		label.add_theme_constant_override("outline_size", 4)
		label.visible = false
		add_child(label)
		_labels.append(label)


func _ready() -> void:
	# Bottom right, right-aligned, above the minimap.
	anchor_left = 1.0
	anchor_right = 1.0
	anchor_top = 1.0
	anchor_bottom = 1.0
	offset_left = -RIGHT_MARGIN - WIDTH
	offset_right = -RIGHT_MARGIN
	offset_top = -BOTTOM_CLEARANCE - LINE_HEIGHT * MAX_LINES
	offset_bottom = -BOTTOM_CLEARANCE
	grow_horizontal = Control.GROW_DIRECTION_BEGIN
	grow_vertical = Control.GROW_DIRECTION_BEGIN
	_refresh()


func _process(delta: float) -> void:
	advance(delta)


func _notification(what: int) -> void:
	if what == NOTIFICATION_TRANSLATION_CHANGED and is_node_ready():
		_refresh()


# --- Messages ---------------------------------------------------------------------------------

## A PROGRESS_UPDATE: its XP goes to the line of its source (nothing if nothing was gained).
func on_progress(update: ProgressMessages.ProgressUpdate) -> void:
	if update == null or update.gained <= 0:
		return
	var line: Dictionary = _line_for(source_of_xp(update.source))
	line["xp"] = int(line["xp"]) + update.gained
	# Only a kill is one event per update. A capture pays 1 objective merit (+10 XP) every second the player stands in
	# the circle, each in its own flush, so counting its updates would read as "Capture x15" for a single capture.
	if is_counted_source(line["source"]):
		line["count"] = int(line["count"]) + 1
	_total_xp += update.gained
	_touch(line)


## A WALLET_UPDATE: a gain of gold or merits goes to the line of its reason (a spend, or a state with no change, adds
## nothing).
func on_wallet(update: ProgressMessages.WalletUpdate) -> void:
	if update == null or update.delta <= 0:
		return
	var key: String = "gold" if update.currency == Currency.Code.GOLD else "merits"
	var line: Dictionary = _line_for(source_of_reason(update.reason))
	line[key] = int(line[key]) + update.delta
	_touch(line)


## true if one PROGRESS_UPDATE of [param source] is one event (a Hollow or a player killed), so that the line can count
## them ("×2"). Not for a capture, whose XP trickles in once a second while the player stands in the circle.
static func is_counted_source(source: StringName) -> bool:
	return source == SOURCE_NPC or source == SOURCE_PVP


## The line source an XP source ([enum ProgressMessages.XpSource]) belongs to.
static func source_of_xp(source: int) -> StringName:
	match source:
		ProgressMessages.XpSource.NPC:
			return SOURCE_NPC
		ProgressMessages.XpSource.PVP:
			return SOURCE_PVP
		ProgressMessages.XpSource.CAPTURE:
			return SOURCE_CAPTURE
		ProgressMessages.XpSource.GM:
			return SOURCE_GM
	return SOURCE_OTHER


## The line source an [EconomyReason] belongs to, so that the coins of a kill land next to its XP.
static func source_of_reason(reason: int) -> StringName:
	match reason:
		EconomyReason.NPC_KILL:
			return SOURCE_NPC
		EconomyReason.PVP_KILL, EconomyReason.PVP_ASSIST:
			return SOURCE_PVP
		EconomyReason.OBJECTIVE:
			return SOURCE_CAPTURE
		EconomyReason.GM_GRANT:
			return SOURCE_GM
	return SOURCE_OTHER


## Advances the lines' time by [param delta] seconds: the expired ones go away and the others fade.
func advance(delta: float) -> void:
	var changed: bool = false
	for line: Dictionary in _lines.duplicate():
		line["left"] = float(line["left"]) - delta
		if float(line["left"]) <= 0.0:
			_lines.erase(line)
			changed = true
		elif float(line["left"]) < FADE_SECONDS + delta:
			# Only the last stretch of a line's life changes how it looks.
			changed = true
	if changed:
		_refresh()


# --- Readout ----------------------------------------------------------------------------------

## The lines on screen, oldest first: [code]{"source", "xp", "gold", "merits", "count", "left"}[/code].
func get_lines() -> Array[Dictionary]:
	var copy: Array[Dictionary] = []
	for line: Dictionary in _lines:
		copy.append(line.duplicate())
	return copy


func get_line_count() -> int:
	return _lines.size()


## Text of line [param index] (0 = the oldest on screen).
func get_line_text(index: int) -> String:
	return text_of(_lines[index]) if index >= 0 and index < _lines.size() else ""


## All the XP the feed has been given since it exists (to check nothing is counted twice).
func get_total_xp() -> int:
	return _total_xp


## The sentence of [param line]: "+40 XP +2 gold · Hollow", with " ×3" at the end when several gains were added to it.
static func text_of(line: Dictionary) -> String:
	var parts: PackedStringArray = PackedStringArray()
	if int(line["xp"]) > 0:
		parts.append(L10n.tf("+{amount} XP", {"amount": L10n.format_int(int(line["xp"]))}))
	if int(line["gold"]) > 0:
		parts.append(L10n.tf("+{amount} gold", {"amount": L10n.format_int(int(line["gold"]))}))
	if int(line["merits"]) > 0:
		parts.append(L10n.tfn("+{amount} merit", "+{amount} merits", int(line["merits"]),
				{"amount": L10n.format_int(int(line["merits"]))}))
	var source: String = source_name(line["source"])
	var rewards: String = " ".join(parts)
	if int(line["count"]) > 1:
		return L10n.tf("{rewards} · {source} ×{count}", {"rewards": rewards, "source": source, "count": int(line["count"])})
	return L10n.tf("{rewards} · {source}", {"rewards": rewards, "source": source})


## Name of a source in the player's language.
static func source_name(source: StringName) -> String:
	match source:
		SOURCE_NPC:
			return L10n.t("Hollow", &"reward_source")
		SOURCE_PVP:
			return L10n.t("Kill", &"reward_source")
		SOURCE_CAPTURE:
			return L10n.t("Capture", &"reward_source")
		SOURCE_GM:
			return L10n.t("Reward", &"reward_source")
	return L10n.t("Reward", &"reward_source")


# --- Internal ---------------------------------------------------------------------------------

# The line of [param source], created (replacing the oldest if the screen is full) if there is none.
func _line_for(source: StringName) -> Dictionary:
	for line: Dictionary in _lines:
		if line["source"] == source:
			return line
	var fresh: Dictionary = {"source": source, "xp": 0, "gold": 0, "merits": 0, "count": 0, "left": LINE_SECONDS}
	_lines.append(fresh)
	while _lines.size() > MAX_LINES:
		_lines.remove_at(0)
	return fresh


func _touch(line: Dictionary) -> void:
	line["left"] = LINE_SECONDS
	_refresh()


# Writes the lines into the labels: the newest at the bottom.
func _refresh() -> void:
	for i: int in _labels.size():
		var label: Label = _labels[i]
		# Label 0 is the top one: the newest line goes to the last used slot, so the stack grows upward.
		var line_index: int = i - (MAX_LINES - _lines.size())
		if line_index < 0 or line_index >= _lines.size():
			label.visible = false
			continue
		var line: Dictionary = _lines[line_index]
		label.visible = true
		label.text = text_of(line)
		var color: Color = SOURCE_COLORS.get(line["source"], SOURCE_COLORS[SOURCE_OTHER])
		color.a = clampf(float(line["left"]) / FADE_SECONDS, 0.0, 1.0)
		label.add_theme_color_override("font_color", color)
		label.add_theme_color_override("font_outline_color", Color(TEXT_OUTLINE.r, TEXT_OUTLINE.g, TEXT_OUTLINE.b,
				TEXT_OUTLINE.a * color.a))
