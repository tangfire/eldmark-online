class_name ProgressHud
extends Control
## Progress made visible on the HUD (UI-71 and UI-72): the XP bar, the gains of each kill and capture, the takedown confirmation,
## the level up (title, flash and sound) and the personal battle report. [HUD] creates it in one place ([code]_setup_progress[/code]) and
## it listens to the [NetClient] by itself; every piece is its own class and this one only connects them.
## [br][br]
## [b]What it listens to.[/b]
## [br]- [signal NetClient.progress_updated] and [signal NetClient.wallet_updated]: the XP bar moves and the [RewardFeed] and the
## [BattleReport] add what arrived, in the same frame as the message (nothing is delayed or predicted).
## [br]- [signal NetClient.combat_event] with a LEVEL_UP: the player's own shows the [LevelUpBanner], the golden flash
## ([LevelUpBurst]) over the character and the sound; an ally's (the server only sends them to their realm, so an enemy's never
## arrives) shows the flash over their view ([method RemoteWorld.get_view]).
## [br]- [signal CombatFeedback.kill_confirmed]: the gold takedown marker ([method HitMarker.show_takedown]) and its sound.
## [br][br]
## [b]Sounds.[/b] The three groups [code]xp_gain[/code], [code]kill_confirm[/code] and [code]level_up[/code] of
## [CombatSoundBank] (category [code]ui[/code]: they are not positional) go through [method AudioDirector.play_ui]; without a director (tests)
## they are only counted ([method get_play_count]). Client only.

const SOUND_XP: StringName = &"xp_gain"
const SOUND_TAKEDOWN: StringName = &"kill_confirm"
const SOUND_LEVEL_UP: StringName = &"level_up"
## Minimum seconds between two XP ticks: a burst of gains (a fort's worth of kills) must not sound like a machine gun.
const XP_SOUND_GAP: float = 0.25

var _client: NetClient = null
var _marker: HitMarker = null
var _bar: XpBar = null
var _feed: RewardFeed = null
var _banner: LevelUpBanner = null
var _report: BattleReport = null
var _plays: Dictionary[StringName, int] = {}
var _bursts: int = 0
## Level the notice last covered (so a jump over several levels lists everything it crossed).
var _shown_level: int = 0
var _last_xp_sound_msec: int = -100000


func _init() -> void:
	name = "Progreso"
	mouse_filter = Control.MOUSE_FILTER_IGNORE
	_bar = XpBar.new()
	add_child(_bar)
	_feed = RewardFeed.new()
	add_child(_feed)
	_banner = LevelUpBanner.new()
	add_child(_banner)
	_report = BattleReport.new()
	add_child(_report)


func _ready() -> void:
	set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)


## Connects everything to [param client]; [param feedback] gives the takedown confirmations and [param marker] shows them.
## It can be called again (a new zone): the old connections are dropped first.
func bind(client: NetClient, feedback: CombatFeedback, marker: HitMarker) -> void:
	_disconnect()
	_client = client
	_marker = marker
	client.progress_updated.connect(_on_progress)
	client.wallet_updated.connect(_on_wallet)
	client.combat_event.connect(_on_combat_event)
	if feedback != null and not feedback.kill_confirmed.is_connected(_on_kill_confirmed):
		feedback.kill_confirmed.connect(_on_kill_confirmed)
	_report.bind(client)
	var progress: ClientProgress = client.get_progress()
	if progress != null and progress.has_progress():
		_bar.set_state(progress.get_level(), progress.get_xp_in_level(), progress.get_xp_to_next())
		_shown_level = progress.get_level()


func get_xp_bar() -> XpBar:
	return _bar


func get_reward_feed() -> RewardFeed:
	return _feed


func get_level_banner() -> LevelUpBanner:
	return _banner


func get_battle_report() -> BattleReport:
	return _report


## How many times the sound [param group] was requested (it counts even without an audio director).
func get_play_count(group: StringName) -> int:
	return int(_plays.get(group, 0))


## How many level-up flashes were created.
func get_burst_count() -> int:
	return _bursts


# --- Messages ---------------------------------------------------------------------------------

func _on_progress(update: ProgressMessages.ProgressUpdate) -> void:
	_bar.set_state(update.level, update.xp_in_level, update.xp_to_next)
	# A state update (no XP gained) that arrives after the bind, or a level taken down by a GM, is the level the next
	# LEVEL_UP counts from: a jump of several levels then lists every row it crossed.
	if (_shown_level == 0 and update.gained == 0) or update.level < _shown_level:
		_shown_level = update.level
	if update.gained > 0:
		_feed.on_progress(update)
		_report.add_gain(update.gained, 0)
		var now: int = Time.get_ticks_msec()
		if float(now - _last_xp_sound_msec) / 1000.0 >= XP_SOUND_GAP:
			_last_xp_sound_msec = now
			_play(SOUND_XP)


func _on_wallet(update: ProgressMessages.WalletUpdate) -> void:
	_feed.on_wallet(update)
	if update.delta > 0 and update.currency == Currency.Code.GOLD:
		_report.add_gain(0, update.delta)
	elif update.delta > 0 and update.currency == Currency.Code.MERITS:
		_report.add_gain(0, 0, update.delta)


func _on_combat_event(event: NetMessages.EntityEvent, _is_own: bool) -> void:
	if event.event != NetMessages.EntityEvent.Kind.LEVEL_UP or not is_instance_valid(_client):
		return
	if event.net_id == _client.get_net_id():
		_banner.show_level(event.level, LevelRewards.shared().unlocks_between(_shown_level, event.level),
				_client.get_config().realm)
		_shown_level = event.level
		_burst_on(_client.get_character())
		_play(SOUND_LEVEL_UP)
		return
	# An ally of the same realm: the flash over their view (the event only reaches the player's realm).
	var view: RemotePlayerView = _client.get_remote_world().get_view(event.net_id)
	if view != null and view.is_drawn():
		_burst_on(view.get_body())


func _on_kill_confirmed(_victim_id: int, _event: NetMessages.EntityEvent) -> void:
	if is_instance_valid(_marker):
		_marker.show_takedown()
	_play(SOUND_TAKEDOWN)


# --- Internal ---------------------------------------------------------------------------------

func _burst_on(body: Node3D) -> void:
	if body != null and is_instance_valid(body) and LevelUpBurst.spawn_on(body) != null:
		_bursts += 1


func _play(group: StringName) -> void:
	_plays[group] = get_play_count(group) + 1
	var director: AudioDirector = AudioDirector.get_instance()
	if director == null:
		return
	var stream: AudioStream = CombatSoundBank.stream_of(group)
	if stream != null:
		director.play_ui(stream, CombatSoundBank.volume_db_of(group))


func _disconnect() -> void:
	if not is_instance_valid(_client):
		return
	if _client.progress_updated.is_connected(_on_progress):
		_client.progress_updated.disconnect(_on_progress)
	if _client.wallet_updated.is_connected(_on_wallet):
		_client.wallet_updated.disconnect(_on_wallet)
	if _client.combat_event.is_connected(_on_combat_event):
		_client.combat_event.disconnect(_on_combat_event)
