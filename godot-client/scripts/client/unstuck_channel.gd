class_name UnstuckChannel
extends Node
## The client side of the "stuck" command (MUN-41, docs/fortress.md section 5): asks the server to take the player to
## the nearest safe point of their realm and follows the 10 s channel and the 5 minute cooldown, so that the interface can
## show a bar and a countdown.
## [br][br]
## The server is the authority ([UnstuckTracker]): out of combat it starts a 10 s channel that damage or death
## interrupts, teleports at the end and starts the cooldown. It answers every request, and every end of the channel, with
## a NOTICE of free text that starts with [code]/atascado:[/code]. This node never decides anything: it sends
## [method NetClient.send_unstuck], reads those NOTICEs ([method classify]) and counts the time locally so that a bar can
## move between two of them. Until the server's texts move to message codes (docs/localization.md, L4d), the Spanish
## fragments of [method classify] are the contract with [code]zone_server.gd[/code]; [code]test_game_menu[/code]
## ([code]test_the_servers_notices_are_understood[/code]) and the stuck tests of [code]test_online_main[/code] check them.
## [br][br]
## Client only.

## State of the command as the player sees it.
enum State {
	## Nothing going on (the cooldown, if any, is over).
	IDLE,
	## The request is sent and the answer has not arrived.
	ASKING,
	## The server accepted: the channel is running.
	CHANNELING,
	## The channel completed: the command cannot be used until the cooldown ends.
	COOLDOWN,
}

## What a server NOTICE about the command means.
enum Reply { NONE, STARTED, DONE, INTERRUPTED, IN_COMBAT, COOLDOWN, ALREADY, DEAD }

## The state or the time changed (the menu and the bar redraw).
signal changed
## This client refused to send the request (combat, already running, cooling down): [param reply] is a [enum Reply].
## The server's own refusals do not come through here: they arrive as NOTICEs, which the chat already shows.
signal refused(reply: int)

## Duration of the channel (s). The server's is [constant UnstuckTracker.CHANNEL_TICKS] ticks; the test compares them.
const CHANNEL_SECONDS: float = 10.0
## Cooldown after completing it (s): [constant UnstuckTracker.COOLDOWN_TICKS] ticks.
const COOLDOWN_SECONDS: float = 300.0
## Seconds to wait for the server's answer before giving up.
const ANSWER_TIMEOUT_SECONDS: float = 3.0
## Seconds after the end of the channel that the "done" NOTICE may be late before the channel counts as lost.
const END_GRACE_SECONDS: float = 3.0
## Every NOTICE about the command starts with this.
const NOTICE_PREFIX: String = "/atascado:"

var _client: NetClient = null
var _state: State = State.IDLE
var _elapsed: float = 0.0
var _cooldown_left: float = 0.0
var _last_reply: int = Reply.NONE


## What the NOTICE [param text] says: [code]{"reply": Reply, "seconds": int}[/code] ([code]seconds[/code] is the
## cooldown that remains for [constant Reply.COOLDOWN], and 0 otherwise). [constant Reply.NONE] if it is not about the
## command.
static func classify(text: String) -> Dictionary:
	var result: Dictionary = {"reply": Reply.NONE, "seconds": 0}
	if not text.begins_with(NOTICE_PREFIX):
		return result
	# The fragments are the ones zone_server.gd sends in _request_unstuck and _process_unstuck.
	if text.contains("te llevaré"):
		result["reply"] = Reply.STARTED
	elif text.contains("no se puede usar en combate"):
		result["reply"] = Reply.IN_COMBAT
	elif text.contains("disponible de nuevo en"):
		result["reply"] = Reply.COOLDOWN
		var digits: RegEx = RegEx.create_from_string("(\\d+)\\s*s")
		var found: RegExMatch = digits.search(text)
		result["seconds"] = int(found.get_string(1)) if found != null else 0
	elif text.contains("ya lo estás usando"):
		result["reply"] = Reply.ALREADY
	elif text.contains("estando muerto"):
		result["reply"] = Reply.DEAD
	elif text.contains("interrumpido"):
		result["reply"] = Reply.INTERRUPTED
	elif text.contains("ya estás en un punto seguro"):
		result["reply"] = Reply.DONE
	return result


## Listens to the NOTICEs of [param client] and sends the requests through it.
func bind(client: NetClient) -> void:
	if is_instance_valid(_client) and _client.notice_received.is_connected(_on_notice):
		_client.notice_received.disconnect(_on_notice)
	_client = client
	if is_instance_valid(_client):
		_client.notice_received.connect(_on_notice)


func _process(delta: float) -> void:
	advance(delta)


func _exit_tree() -> void:
	if is_instance_valid(_client) and _client.notice_received.is_connected(_on_notice):
		_client.notice_received.disconnect(_on_notice)


## The state.
func get_state() -> State:
	return _state


## true if the command is asking or channeling (a second request would be refused).
func is_busy() -> bool:
	return _state == State.ASKING or _state == State.CHANNELING


## Seconds of the channel that have passed (0 when it is not running).
func get_elapsed() -> float:
	return _elapsed if _state == State.CHANNELING else 0.0


## Fraction of the channel that has passed, 0 to 1.
func get_progress() -> float:
	return clampf(get_elapsed() / CHANNEL_SECONDS, 0.0, 1.0)


## Seconds of the channel that remain.
func get_channel_left() -> float:
	return maxf(CHANNEL_SECONDS - get_elapsed(), 0.0) if _state == State.CHANNELING else 0.0


## Seconds of the cooldown that remain (0 if there is none).
func get_cooldown_left() -> float:
	return _cooldown_left if _state == State.COOLDOWN else 0.0


## The last answer: what [signal refused] and the menu's status line explain.
func get_last_reply() -> int:
	return _last_reply


## The sentence that says why a local refusal ([signal refused]) happened.
static func refusal_text(reply: int, cooldown_left: float = 0.0) -> String:
	match reply:
		Reply.IN_COMBAT:
			return L10n.t("You cannot use Stuck in combat.", &"stuck")
		Reply.COOLDOWN:
			return L10n.tf("Stuck will be available again in {time}.",
					{"time": GameMenu.clock_text(cooldown_left)}, &"stuck")
		Reply.ALREADY:
			return L10n.t("Stuck is already running.", &"stuck")
	return ""


## Asks to use the command. Nothing is sent, and false is returned, if there is no session in the world, the command is
## already running or cooling down, or the player is in combat (the server would refuse it too; saying so at once saves a
## round trip). Returns true when the request went out.
func request() -> bool:
	if not is_instance_valid(_client) or _client.get_state() != NetClient.State.IN_WORLD:
		return false
	if is_busy():
		_set_reply(Reply.ALREADY)
		refused.emit(Reply.ALREADY)
		return false
	if _state == State.COOLDOWN:
		_set_reply(Reply.COOLDOWN)
		refused.emit(Reply.COOLDOWN)
		return false
	if _client.is_in_combat():
		_set_reply(Reply.IN_COMBAT)
		refused.emit(Reply.IN_COMBAT)
		return false
	if not _client.send_unstuck():
		return false
	_elapsed = 0.0
	_last_reply = Reply.NONE
	_state = State.ASKING
	changed.emit()
	return true


## Advances the clock by [param delta] seconds (the node does it every frame; tests call it with exact times).
func advance(delta: float) -> void:
	match _state:
		State.ASKING:
			_elapsed += delta
			if _elapsed >= ANSWER_TIMEOUT_SECONDS:
				_finish_without_answer()
		State.CHANNELING:
			_elapsed += delta
			if _elapsed >= CHANNEL_SECONDS + END_GRACE_SECONDS:
				_finish_without_answer()
			else:
				changed.emit()
		State.COOLDOWN:
			_cooldown_left -= delta
			if _cooldown_left <= 0.0:
				_cooldown_left = 0.0
				_state = State.IDLE
			changed.emit()


## Forgets the state (a new session, or the character was teleported away by something else).
func reset() -> void:
	_state = State.IDLE
	_elapsed = 0.0
	_cooldown_left = 0.0
	_last_reply = Reply.NONE
	changed.emit()


## Feeds a server NOTICE (what [signal NetClient.notice_received] does).
func on_notice_text(text: String) -> void:
	var parsed: Dictionary = classify(text)
	var reply: int = int(parsed["reply"])
	if reply == Reply.NONE:
		return
	_set_reply(reply)
	match reply:
		Reply.STARTED:
			_state = State.CHANNELING
			_elapsed = 0.0
		Reply.ALREADY:
			# Another request is running (a second window, another client of the same character): follow it.
			if _state != State.CHANNELING:
				_state = State.CHANNELING
				_elapsed = 0.0
		Reply.DONE:
			_state = State.COOLDOWN
			_cooldown_left = COOLDOWN_SECONDS
		Reply.COOLDOWN:
			_state = State.COOLDOWN
			_cooldown_left = maxf(float(parsed["seconds"]), 1.0)
		Reply.INTERRUPTED:
			_state = State.IDLE
		Reply.IN_COMBAT, Reply.DEAD:
			_state = State.IDLE
	changed.emit()


func _on_notice(code: int, block: NetMessages.MessageBlock) -> void:
	# System chat lines (GM replies, warnings, party texts) are not /atascado answers.
	if code == NetProtocol.NoticeCode.CHAT:
		return
	on_notice_text(ServerMessageText.render(block))


func _set_reply(reply: int) -> void:
	_last_reply = reply
	changed.emit()


# No answer, or the end of the channel never confirmed: back to idle without a cooldown (the server's is the one
# that counts, and its answer comes with the next request).
func _finish_without_answer() -> void:
	_state = State.IDLE
	_elapsed = 0.0
	changed.emit()
