class_name PartyLiveProbe
extends MenuProbe
## M6-2C-05 §4/交付: the PLAYER-FACING party journey on real windows —
## the graphical counterpart of the headless ProbeJourney that already
## passed on real sockets. Every leg is driven with real input events
## (chat line typing through tree.root.push_input, Y/N/U/O prompt keys,
## Esc/Friends/G menus) against the LIVE local stack; evidence is a
## screenshot plus a report step/findings entry per acceptance item.
## [br][br]
## Roles ([code]--party-live=<role>[/code], one process each; they
## coordinate ONLY through server-pushed state — rosters, prompts, chat
## lines — and generous wait_until polling, never shared memory):
## [codeblock]
## inviter        GraphAna  zone A: three invitations (decline → expiry
##                → accept), cross-zone status, share, chat, kill/rejoin
##                of the invitee, then the third-member legs and the
##                friend-menu invite.
## invitee        GraphBruno zone B: decline with N, let the second
##                invitation lapse, accept the third with U... (Y), chat,
##                then HOLD so the orchestrator can kill this process.
## invitee-rejoin GraphBruno: same device id after the kill — proves the
##                seat restore, then observes the transfer and its own
##                kick (view empties).
## third          GraphCato zone A: accepts the join, accepts the
##                same-zone quest share with U (own quest from zero),
##                receives the captaincy, kicks as the new captain and
##                sees the dissolution.
## samedup        a SAME-NAME target (item 18): observes whether the
##                invitation prompt reaches this character.
## friend-inviter GraphAna  zone A: the item17 leg ALONE (post-d6f56bb
##                re-run): realm diagnostics over the friend, then the
##                real friends window + player-menu invite.
## friend-accept GraphCatoD zone A: accepts that menu invitation with Y
##                and records its own side of item17.
## [/codeblock]
## The report (config.e2e_report) carries probe/role/ok/errors/steps/
## findings/screenshots; each finding is {item, verdict, note} so the
## orchestrator can merge them into summary.json without re-reading logs.

## The quest used for the share legs (accepted pre-arrangement by RPC,
## precedent: the social counterparties were pre-arranged by script).
const QUEST: String = "ford_captain_felled"
## Party-chat tokens for item 6 (counted on BOTH sides).
const TOKEN_INVITER: String = "m62c05ana"
const TOKEN_INVITEE: String = "m62c05bruno"
## The other side of every two-party leg.
const NAME_INVITER: String = "GraphAna"
const NAME_INVITEE: String = "GraphBruno"
const NAME_THIRD: String = "GraphCatoD"
const ZONE_A: String = "vado_gris_a"
const ZONE_B: String = "vado_gris_b"
## M6-2C-06 §2.3: party-chat marker the inviter sends AFTER the
## cross-zone /compartir answer so the invitee's no-delivery window
## starts at the exact attempt (server state only — no shared memory).
const TOKEN_XZONE: String = "m62c06xzona"
## Window (seconds) the other-zone member watches for a leaked share
## prompt after the cross-zone attempt marker.
const XZONE_WATCH_S: float = 30.0
## Sampling window (seconds) for the 2 Hz status evidence (items 7/8).
const STATUS_WINDOW_S: float = 2.2
## M6-2C-06 §2.1: the items each role MUST produce a finding for. A
## missing required item fails the report exactly like a FAIL finding
## (the old report only looked at _errors, so a silent skip passed).
const REQUIRED_ITEMS: Dictionary = {
	"inviter": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 17, 19],
	"invitee": [1, 2, 3, 4, 5, 6, 7, 8, 15, 19],
	"invitee-rejoin": [1, 9, 11, 12, 19],
	"third": [1, 11, 12, 13, 14, 16, 17, 19],
	"inviter2": [1, 18, 19],
	"samedup": [1, 18],
	"friend-inviter": [1, 17, 19],
	"friend-accept": [1, 17, 19],
}

var _role: String = ""
var _own_ref: String = ""
## Every party/share RPC answer that arrived since a mark (see
## [method _wait_rpc]): the chat box sends asynchronously, so the probe
## waits on the link's own command_ok/command_failed signals.
var _cmd_events: Array = []
## Acceptance findings: [{item, verdict, note}] — merged into summary.json.
var _findings: Array = []


# --- lifecycle -------------------------------------------------------------------

func _run() -> void:
	_role = _config.party_live_role
	print("[Probe] party-live start role=%s name=%s" % [_role, _config.display_name])
	if not await _wait_until(_in_world, 60.0):
		_fail("nunca entró al mundo")
		return
	if not await _wait_until(func() -> bool:
			var h: HUD = _hud()
			return h != null and h.get_party_hud() != null, 30.0):
		_fail("sin HUD tras entrar al mundo")
		return
	await _shot("01_world.png")
	_item(1, "PASS", "en el mundo en %s como %s" % [str(_online._zone_id),
			_config.display_name])
	if not await _wait_until(func() -> bool:
			var l: PartyLink = _link()
			return l != null and l.active, 60.0):
		_fail("el vínculo de partido/chat nunca se armó")
		return
	_wire_commands()
	_own_ref = str(_online._client.get_party_char_ref())
	_step("char_ref=%s" % _own_ref)
	match _role:
		"inviter":
			await _role_inviter()
		"invitee":
			await _role_invitee()
		"invitee-rejoin":
			await _role_invitee_rejoin()
		"third":
			await _role_third()
		"inviter2":
			await _role_inviter2()
		"samedup":
			await _role_samedup()
		"friend-inviter":
			await _role_friend_inviter()
		"friend-accept":
			await _role_friend_accept()
		_:
			_fail("rol desconocido '%s'" % _role)
			return
	# A failed leg has already recorded its _errors (and usually its own
	# report); rewriting with the SAME verdict keeps the exit consistent.
	_write_report(_errors.is_empty())


# --- role: inviter (GraphAna, zone A) --------------------------------------------

func _role_inviter() -> void:
	# A previous attempt's party can survive as OFFLINE SEATS and both
	# relogins reactivate them ("target already in your party"). Pull the
	# authoritative snapshot FIRST (the bind's own may still be in
	# flight), then leave whatever residual party exists so this journey
	# starts partyless — the dissolution is server truth.
	await _pull_snapshot()
	if not await _leave_residual():
		return
	# Pre-arranged quest (items 14/15): the client RPC, same one the E2E
	# driver uses; an already-accepted quest from a previous attempt is
	# just as good — what matters is that THIS character holds it.
	if not await _ensure_quest():
		_item(14, "BLOCKED", "sin misión propia (%s): la oferta no puede existir" % QUEST)
		_item(15, "BLOCKED", "sin misión propia: no hay oferta que negar")
	# --- items 2/3/5: invitation 1 → decline, invitation 2 → expiry,
	# invitation 3 → accept (the server refuses a duplicate of a PENDING
	# invitation with ErrAlreadyInvited, so each send is retried until the
	# server confirms the previous one is gone).
	if not await _invite_until_ok(NAME_INVITEE, 60.0):
		return
	_item(2, "PASS", "invitación1 enviada a %s (el prompt del destino es su evidencia)" \
			% NAME_INVITEE)
	# The invitee declines the first prompt within a couple of seconds.
	await get_tree().create_timer(10.0).timeout
	if not await _invite_until_ok(NAME_INVITEE, 45.0):
		return
	_step("invitación2 (la de expiración) confirmada por el servidor")
	await get_tree().create_timer(75.0).timeout
	if not _party_id().is_empty():
		_fail("grupo inesperado antes de que expirara la invitación2")
		return
	_item(5, "PASS", "sin grupo tras >60 s con la invitación2 sin responder (InviteTTL)")
	await _shot("02_expiry_no_party.png")
	if not await _invite_until_ok(NAME_INVITEE, 45.0):
		return
	var formed: Callable = func() -> bool:
		return _members().size() >= 2 and _leader_ref() == _own_ref
	if not await _wait_until(formed, 30.0):
		_fail("el grupo de 2 no se formó tras aceptar (miembros=%d)" % _members().size())
		return
	_item(3, "PASS", "grupo de 2, corona en el inviter: %s" % _roster_text())
	_item(4, "PASS", "vista propia: %s; líder=%s" % [_roster_text(), _leader_name()])
	await _shot("03_party_formed.png")
	if not await _prove_and_mark("tras formar el grupo"):
		return
	# --- items 7/8: the OTHER member's status comes from the OTHER zone.
	await _cross_zone_status_items(NAME_INVITEE, ZONE_B, "04_crosszone_frames.png")
	# --- item 15: cross-zone share. The SENDER must get the protocol's
	# success answer ({ok:true, offer_id}); the other-zone member watches
	# a window that starts at THIS attempt — announced on the party line
	# after the answer (TOKEN_XZONE), so the no-delivery window and the
	# send cannot drift apart (M6-2C-06 §2.3).
	if _has_quest():
		var mark: int = _cmd_events.size()
		if not await _type_chat("/compartir"):
			_fail("no escribió /compartir (cruce)")
			return
		var ev: Dictionary = await _wait_rpc(mark, "quest_share_offer", 10.0)
		_step("compartir zona cruzada: %s" % _cmd_text(ev))
		if share_offer_ok(ev):
			var pay: Dictionary = ev.get("payload", {})
			_item(15, "PASS", "el servidor aceptó la oferta cruzada (offer_id=%s); la ventana de no-entrega la observa %s" \
					% [str(pay.get("offer_id", "")), NAME_INVITEE])
		else:
			_item(15, "FAIL", "respuesta no conforme al protocolo (esperado ok:true+offer_id): %s" \
					% _cmd_text(ev))
		if not await _type_chat("/g " + TOKEN_XZONE):
			_fail("no escribió el marcador del cruce")
			return
	# --- item 6: party chat typed in the real chat box, counted on both
	# sides (the server echoes the sender exactly once).
	if not await _type_chat("/g " + TOKEN_INVITER):
		_fail("no escribió el mensaje de grupo")
		return
	if not await _wait_until(func() -> bool:
			return _count_chat(TOKEN_INVITER) == 1, 15.0):
		_item(6, "FAIL", "eco propio de %s = %d (esperado 1)" % [TOKEN_INVITER,
				_count_chat(TOKEN_INVITER)])
	else:
		await _wait_until(func() -> bool:
				return _count_chat(TOKEN_INVITEE) == 1, 60.0)
		var mine: int = _count_chat(TOKEN_INVITER)
		var theirs: int = _count_chat(TOKEN_INVITEE)
		if mine == 1 and theirs == 1:
			_item(6, "PASS", "conteo exacto en ambos lados: ana=%d bruno=%d" % [mine, theirs])
		else:
			_item(6, "FAIL", "conteo ana=%d bruno=%d (esperado 1 y 1)" % [mine, theirs])
	if not await _prove_and_mark("tras el chat de grupo"):
		return
	# --- item 10: the invitee's process gets killed by the orchestrator.
	# OFFLINE (the roster's online flag) and STALE (the status frame marks
	# the data old) are collected as two SEPARATE observations with their
	# own times and frame seqs (M6-2C-06 §2.4) — they arrive on different
	# messages and may not flip in the same frame.
	var off_t: float = -1.0
	var stale_t: float = -1.0
	var off_seq: int = -1
	var stale_seq: int = -1
	var t0: int = Time.get_ticks_msec()
	var deadline10: float = Time.get_ticks_msec() / 1000.0 + 120.0
	while Time.get_ticks_msec() / 1000.0 < deadline10:
		var st10: PartyState = _party()
		var seq10: int = st10.get_status_seq() if st10 != null else -1
		var m10: PartyState.Member = _member(NAME_INVITEE)
		if m10 != null:
			if off_t < 0.0 and not m10.online:
				off_t = float(Time.get_ticks_msec() - t0) / 1000.0
				off_seq = seq10
			if stale_t < 0.0 and m10.stale:
				stale_t = float(Time.get_ticks_msec() - t0) / 1000.0
				stale_seq = seq10
		if off_t >= 0.0 and stale_t >= 0.0:
			break
		await get_tree().process_frame
	if off_t < 0.0 or stale_t < 0.0:
		_fail("%s nunca apareció desconectado/obsoleto (offline=%.2fs stale=%.2fs)" \
				% [NAME_INVITEE, off_t, stale_t])
		return
	var mo: PartyState.Member = _member(NAME_INVITEE)
	_item(10, "PASS", "offline a %.2fs (seq=%d) y stale a %.2fs (seq=%d) por separado: online=%s stale=%s" \
			% [off_t, off_seq, stale_t, stale_seq, str(mo.online), str(mo.stale)])
	await _shot("05_offline_grey.png")
	# --- item 9: the relaunched invitee takes its seat back.
	var back: Callable = func() -> bool:
		var m: PartyState.Member = _member(NAME_INVITEE)
		return m != null and m.online and not m.stale and _members().size() >= 2
	if not await _wait_until(back, 180.0):
		_fail("%s no volvió a tomar su butaca" % NAME_INVITEE)
		return
	_item(9, "PASS", "reposición tras relogin: %s" % _roster_text())
	await _shot("06_rejoined.png")
	# --- third member (items 11/12/13/14 with three present).
	if not await _invite_until_ok(NAME_THIRD, 90.0):
		return
	if not await _wait_until(func() -> bool:
			return _members().size() >= 3, 30.0):
		_fail("%s no entró al grupo (miembros=%d)" % [NAME_THIRD, _members().size()])
		return
	_step("grupo de 3: %s" % _roster_text())
	await _shot("07_party3.png")
	# --- item 14: same-zone quest share (the third member is in zone A).
	if _has_quest():
		var mark2: int = _cmd_events.size()
		if not await _type_chat("/compartir"):
			_fail("no escribió /compartir (mismo zona)")
			return
		var ev2: Dictionary = await _wait_rpc(mark2, "quest_share_offer", 10.0)
		_step("compartir mismo zona: %s" % _cmd_text(ev2))
		if ev2.is_empty():
			_item(14, "BLOCKED", "el comando /compartir no tuvo respuesta")
		elif not bool(ev2.get("ok", false)):
			_item(14, "FAIL", "el servidor rechazó la oferta: %s" % _cmd_text(ev2))
		else:
			_item(14, "PASS", "oferta emitida hacia %s (aceptación y progreso en third)" \
					% NAME_THIRD)
		# Give the third member time to press U and verify its quest.
		await get_tree().create_timer(30.0).timeout
	# --- item 11: transfer the captaincy to the third member.
	var mark3: int = _cmd_events.size()
	if not await _type_chat("/lider " + NAME_THIRD):
		_fail("no escribió /lider")
		return
	var ev3: Dictionary = await _wait_rpc(mark3, "party_transfer", 15.0)
	_step("transferencia: %s" % _cmd_text(ev3))
	var cato_ref: String = _ref_of(NAME_THIRD)
	var led: Callable = func() -> bool:
		return _leader_ref() == cato_ref and not cato_ref.is_empty()
	if await _wait_until(led, 30.0):
		_item(11, "PASS", "capitanía cedida a %s: líder=%s" % [NAME_THIRD, _leader_name()])
	else:
		_item(11, "FAIL", "el liderazgo no pasó a %s (líder=%s, cmd=%s)" % [
				NAME_THIRD, _leader_name(), _cmd_text(ev3)])
	await _shot("08_leader_cato.png")
	# --- item 12: the NEW captain kicks the invitee; his view must empty.
	var kicked: Callable = func() -> bool:
		return _member(NAME_INVITEE) == null and _members().size() == 2
	if not await _wait_until(kicked, 60.0):
		_fail("%s no fue expulsado por el nuevo capitán (miembros=%d)" % [
				NAME_INVITEE, _members().size()])
		return
	_item(12, "PASS", "%s fuera tras la transferencia: %s" % [NAME_INVITEE, _roster_text()])
	await _shot("09_after_kick.png")
	# --- item 13: leave with two members → the party dissolves everywhere.
	var mark4: int = _cmd_events.size()
	if not await _type_chat("/salir"):
		_fail("no escribió /salir")
		return
	var ev4: Dictionary = await _wait_rpc(mark4, "party_leave", 15.0)
	_step("salida: %s" % _cmd_text(ev4))
	if not await _wait_until(func() -> bool:
			return _party_id().is_empty(), 15.0):
		_fail("el grupo no se disolvió tras /salir")
		return
	_item(13, "PASS", "grupo disuelto con 2 miembros; vista propia vacía (frames=%d)" \
			% _frames_count())
	await _shot("10_dissolved.png")
	if not await _prove_and_mark("tras disolver"):
		return
	# --- item 17: friend-menu invite (friends pre-arranged over RPC).
	if not await _friend_menu_invite():
		return


# --- role: invitee (GraphBruno, zone B) -------------------------------------------

func _role_invitee() -> void:
	# Same residual-party guard as the inviter: a previous attempt's
	# offline seats would refuse the fresh invitation ("target in other
	# party") — pull the snapshot and leave whatever shows up first.
	await _pull_snapshot()
	if not await _leave_residual():
		return
	# Leg A: the first prompt → decline with the real N key.
	if not await _wait_until(_prompt_visible, 60.0):
		_fail("nunca llegó la primera invitación")
		return
	await _shot("02_prompt_decline.png")
	var first_title: String = _prompt_title()
	if title_shows_name(first_title, NAME_INVITER):
		_item(2, "PASS", "prompt real visible con el nombre del invitador: «%s» (%s)" \
				% [first_title, _config.display_name])
	else:
		_item(2, "FAIL", "prompt visible pero sin el nombre del invitador o con id interno: «%s»" \
				% first_title)
	_press_key(KEY_N)
	if not await _wait_until(func() -> bool:
			return not _prompt_visible(), 10.0):
		_fail("la tecla N no descartó la invitación")
		return
	if not _party_id().is_empty():
		_fail("grupo existente tras rechazar")
		return
	_item(3, "PASS", "rechazo con N: sin grupo, vista sin miembros")
	await _shot("03_declined_no_party.png")
	if not await _prove_and_mark("tras rechazar"):
		return
	# Leg B: the second prompt → let it lapse (>60 s, no key pressed).
	if not await _wait_until(_prompt_visible, 90.0):
		_fail("nunca llegó la segunda invitación (la de expiración)")
		return
	await _shot("04_expiry_prompt.png")
	_step("invitación2 visible para expirar: «%s» (%s)" % [_prompt_title(),
			_prompt_timer()])
	if not await _wait_until(func() -> bool:
			return not _prompt_visible(), 90.0):
		_fail("la invitación2 nunca expiró")
		return
	if not _party_id().is_empty():
		_fail("grupo existente tras la expiración")
		return
	_item(5, "PASS", "prompt desaparecido por sí solo tras >60 s y sin grupo (TTL)")
	await _shot("05_expired_no_party.png")
	if not await _prove_and_mark("tras la expiración"):
		return
	# Leg C: the third prompt → accept with the real Y key.
	if not await _wait_until(_prompt_visible, 90.0):
		_fail("nunca llegó la tercera invitación")
		return
	await _shot("06_prompt_accept.png")
	_step("invitación3 visible para aceptar: «%s»" % _prompt_title())
	_press_key(KEY_Y)
	if not await _wait_until(func() -> bool:
			return _members().size() >= 2, 30.0):
		_fail("Y no formó el grupo (miembros=%d)" % _members().size())
		return
	_item(3, "PASS", "aceptación con Y: %s" % _roster_text())
	_item(4, "PASS", "vista propia: %s; líder=%s (corona en %s)" % [
			_roster_text(), _leader_name(), _leader_name()])
	await _shot("07_party.png")
	if not await _prove_and_mark("tras aceptar"):
		return
	# --- items 7/8: the inviter's status comes from zone A.
	await _cross_zone_status_items(NAME_INVITER, ZONE_A, "08_crosszone_frames.png")
	# --- item 15: a cross-zone share must reach nobody. The window
	# starts at the inviter's attempt marker (TOKEN_XZONE, sent after the
	# server answered the /compartir): watching from an arbitrary earlier
	# moment could miss a leak that landed before the watch began.
	if not await _wait_until(func() -> bool:
			return _count_chat(TOKEN_XZONE) >= 1, 120.0):
		_item(15, "FAIL", "no llegó el marcador del intento cruzado (%s)" % TOKEN_XZONE)
	else:
		var share_deadline: float = Time.get_ticks_msec() / 1000.0 + XZONE_WATCH_S
		var got_share: bool = false
		while Time.get_ticks_msec() / 1000.0 < share_deadline:
			if _share_present():
				got_share = true
				break
			await get_tree().process_frame
		if got_share:
			_item(15, "FAIL", "llegó una oferta cruzada: «%s»" % _share_title())
			await _shot("09_share_leaked.png")
			_press_key(KEY_O)
			await _wait_until(func() -> bool:
					return not _share_present(), 10.0)
		else:
			_item(15, "PASS", "sin oferta de misión en la ventana de %.0f s tras el marcador %s (objetivo en otra zona)" \
					% [XZONE_WATCH_S, TOKEN_XZONE])
			await _shot("09_no_share.png")
	# --- item 6: the party chat, counted here too. Wait for the OWN echo
	# FIRST (it lands a frame or two after submit — counting before that
	# produced a false zero on the first attempt).
	if not await _type_chat("/g " + TOKEN_INVITEE):
		_fail("no escribió el mensaje de grupo")
		return
	if not await _wait_until(func() -> bool:
			return _count_chat(TOKEN_INVITEE) == 1, 15.0):
		_item(6, "FAIL", "eco propio de %s = %d (esperado 1)" % [TOKEN_INVITEE,
				_count_chat(TOKEN_INVITEE)])
	else:
		await _wait_until(func() -> bool:
				return _count_chat(TOKEN_INVITER) == 1, 60.0)
		var mine: int = _count_chat(TOKEN_INVITEE)
		var theirs: int = _count_chat(TOKEN_INVITER)
		if mine == 1 and theirs == 1:
			_item(6, "PASS", "conteo exacto en ambos lados: bruno=%d ana=%d" % [mine, theirs])
		else:
			_item(6, "FAIL", "conteo bruno=%d ana=%d (esperado 1 y 1)" % [mine, theirs])
	if not await _prove_and_mark("tras el chat de grupo"):
		return
	# HOLD: the orchestrator kills THIS process (item 9/10 evidence), then
	# relaunches the same device id as "invitee-rejoin".
	_step("listo para cierre: esperando la desconexión forzada")
	_write_report(true, false)
	print("[Probe] listo para cierre")
	var hold_deadline: float = Time.get_ticks_msec() / 1000.0 + 240.0
	while Time.get_ticks_msec() / 1000.0 < hold_deadline:
		await get_tree().create_timer(1.0).timeout
	_fail("el orquestador nunca mató este proceso")


# --- role: invitee-rejoin (same device id after the kill) ------------------------

func _role_invitee_rejoin() -> void:
	var restored: Callable = func() -> bool:
		var m: PartyState.Member = _member(NAME_INVITER)
		return _members().size() >= 2 and m != null and m.online \
				and _member_by_ref(_own_ref) != null
	if not await _wait_until(restored, 60.0):
		_fail("la butaca no se restauró: %s" % _roster_text())
		return
	_item(9, "PASS", "relogin con el mismo device id → butaca restaurada: %s" \
			% _roster_text())
	await _shot("02_rejoined_party.png")
	if not await _prove_and_mark("tras el relogin"):
		return
	# Observe the third member joining and the transfer (item 11).
	if not await _wait_until(func() -> bool:
			return _members().size() >= 3, 120.0):
		_fail("%s nunca entró al grupo" % NAME_THIRD)
		return
	_step("grupo de 3: %s" % _roster_text())
	await _shot("03_party3.png")
	var cato_ref: String = _ref_of(NAME_THIRD)
	if not await _wait_until(func() -> bool:
			return not cato_ref.is_empty() and _leader_ref() == cato_ref, 120.0):
		_item(11, "FAIL", "el liderazgo nunca pasó a %s (líder=%s)" % [
				NAME_THIRD, _leader_name()])
	else:
		_item(11, "PASS", "vista propia: la corona está en %s" % _leader_name())
	await _shot("04_leader_cato.png")
	# Item 12: we are kicked → our own view must empty.
	if not await _wait_until(func() -> bool:
			return _party_id().is_empty() or _members().is_empty(), 90.0):
		_fail("no fui expulsado: %s" % _roster_text())
		return
	_item(12, "PASS", "expulsado: vista propia vacía (frames=%d)" % _frames_count())
	await _shot("05_kicked_empty.png")
	if not await _prove_and_mark("tras ser expulsado"):
		return


# --- role: third (GraphCato, zone A) ----------------------------------------------

func _role_third() -> void:
	if not await _wait_until(_prompt_visible, 180.0):
		_fail("nunca llegó la invitación al grupo")
		return
	await _shot("02_third_prompt.png")
	var third_title: String = _prompt_title()
	_step("invitación visible: «%s»" % third_title)
	if not title_shows_name(third_title, NAME_INVITER):
		_item(17, "FAIL", "el prompt de invitación muestra un id interno o sin nombre: «%s»" % third_title)
	_press_key(KEY_Y)
	if not await _wait_until(func() -> bool:
			return _members().size() >= 3, 30.0):
		_fail("Y no unió al grupo de3 (miembros=%d)" % _members().size())
		return
	_step("grupo de 3: %s" % _roster_text())
	await _shot("03_party3.png")
	if not await _prove_and_mark("tras aceptar (tercero)"):
		return
	# --- items 14/16 (M6-2C-06 §2.2): item 14 = the offer for the TARGET
	# quest arrived and was ACCEPTED with the real U key (the prompt
	# shows the inviter's display name, never a cr_ id); item 16 = the
	# accepter's OWN get_quests record is ACTIVE with ZERO progress — two
	# independent findings, neither implies the other.
	if not await _wait_until(_share_visible, 120.0):
		_item(14, "FAIL", "la oferta de misión nunca llegó")
		_item(16, "BLOCKED", "sin oferta aceptada: no hay registro que comprobar")
	else:
		await _shot("04_share_prompt.png")
		var share_title: String = _share_title()
		_step("oferta visible: «%s»" % share_title)
		var cur_offer: PartyState.ShareOffer = null
		var pst: PartyState = _party()
		if pst != null:
			cur_offer = pst.get_current_offer()
		var offer_quest: String = cur_offer.quest_id if cur_offer != null else ""
		var offer_id: String = cur_offer.offer_id if cur_offer != null else ""
		var offer_from_name: String = cur_offer.from_name if cur_offer != null else ""
		var offered_target: bool = offer_quest == QUEST
		var prompt_named: bool = title_shows_name(share_title, NAME_INVITER) \
				and not offer_from_name.begins_with("cr_")
		if not offered_target:
			_item(14, "FAIL", "la oferta no es la misión objetivo: quest=%q (esperado %s)" \
					% [offer_quest, QUEST])
		if not prompt_named:
			_item(14, "FAIL", "el prompt de oferta no muestra el nombre del invitador: «%s» (from_name=%q)" \
					% [share_title, offer_from_name])
		_press_key(KEY_U)
		if not await _wait_until(func() -> bool:
				return not _share_present(), 15.0):
			_item(14, "FAIL", "U no aceptó la oferta")
			_item(16, "BLOCKED", "la oferta no se aceptó: no hay registro que comprobar")
		else:
			await _shot("05_share_accepted.png")
			if not await _prove_and_mark("tras aceptar la oferta"):
				return
			if offered_target and prompt_named:
				_item(14, "PASS", "oferta de la misión objetivo recibida y aceptada con U: «%s» (offer=%s)" \
						% [share_title, offer_id])
			var snap: Dictionary = await _quest_snapshot()
			var chk: Dictionary = quest_starts_at_zero(snap, QUEST)
			if bool(chk.get("ok", false)):
				_item(16, "PASS", "registro propio: %s" % str(chk.get("note", "")))
				await _shot("06_quest_from_zero.png")
			else:
				_item(16, "FAIL", "registro propio: %s" % str(chk.get("error", "")))
	# --- item 11: the captaincy arrives on THIS character.
	var cato_ref: String = _own_ref
	if not await _wait_until(func() -> bool:
			return not cato_ref.is_empty() and _leader_ref() == cato_ref, 90.0):
		_item(11, "FAIL", "la corona nunca llegó (líder=%s)" % _leader_name())
	else:
		_item(11, "PASS", "capitanía propia: %s" % _roster_text())
	await _shot("07_captain_crown.png")
	# --- item 12: as the NEW captain, kick the invitee.
	var mark: int = _cmd_events.size()
	if not await _type_chat("/expulsar " + NAME_INVITEE):
		_fail("no escribió /expulsar")
		return
	var ev: Dictionary = await _wait_rpc(mark, "party_kick", 15.0)
	_step("expulsión: %s" % _cmd_text(ev))
	if not await _wait_until(func() -> bool:
			return _member(NAME_INVITEE) == null and _members().size() == 2, 30.0):
		_item(12, "FAIL", "%s sigue en el grupo (cmd=%s)" % [NAME_INVITEE, _cmd_text(ev)])
	else:
		_item(12, "PASS", "como capitán expulsé a %s: %s" % [NAME_INVITEE, _roster_text()])
	await _shot("08_kicked_bruno.png")
	if not await _prove_and_mark("tras expulsar"):
		return
	# --- item 13: with two members left the inviter's /salir dissolves it.
	if not await _wait_until(func() -> bool:
			return _party_id().is_empty(), 90.0):
		_fail("el grupo no se disolvió: %s" % _roster_text())
		return
	_item(13, "PASS", "grupo disuelto; vista propia vacía (frames=%d)" % _frames_count())
	await _shot("09_dissolved.png")
	# --- item 17: accept the friend-menu invitation after the dissolution.
	if not await _wait_until(_prompt_visible, 180.0):
		_fail("nunca llegó la invitación del menú de amigos")
		return
	await _shot("10_friend_invite.png")
	var friend_title: String = _prompt_title()
	_step("invitación de menú visible: «%s»" % friend_title)
	var friend_named: bool = title_shows_name(friend_title, NAME_INVITER)
	if not friend_named:
		_item(17, "FAIL", "el prompt de menú muestra un id interno o sin nombre: «%s»" % friend_title)
	_press_key(KEY_Y)
	if not await _wait_until(func() -> bool:
			return _members().size() >= 2, 45.0):
		_item(17, "FAIL", "la aceptación de la invitación de menú no formó grupo")
		return
	if friend_named:
		_item(17, "PASS", "aceptada la invitación enviada desde el menú del jugador: «%s»" \
				% friend_title)
	await _shot("11_friend_party.png")
	if not await _prove_and_mark("tras la invitación de menú"):
		return
	# Cleanup: the inviter leaves → dissolves again.
	if not await _wait_until(func() -> bool:
			return _party_id().is_empty(), 90.0):
		_fail("la limpieza no disolvió el grupo")
		return
	_step("limpieza: grupo disuelto de nuevo (frames=%d)" % _frames_count())
	await _shot("12_final_empty.png")


# --- role: inviter2 / samedup (item 18) -------------------------------------------

func _role_inviter2() -> void:
	# Both same-name characters must be LIVE in this zone before inviting.
	var both: Callable = func() -> bool:
		return _views_named("GraphSam") >= 2
	if await _wait_until(both, 90.0):
		_step("los dos GraphSam están vivos en la zona (vistas=%d)" \
				% _views_named("GraphSam"))
	else:
		_step("solo %d GraphSam visibles; se intenta igualmente" % _views_named("GraphSam"))
	await _shot("02_two_sams.png")
	# Realm diagnosis (item 17's blocked reticle menu): aim at a LIVE
	# peer and decompose SocialTarget.find's gates — no G press, no
	# invitation, this leg only records why the player menu cannot open.
	await _walk_toward("GraphSam", 8.0, 15.0)
	if await _aim_at("GraphSam"):
		await get_tree().process_frame
		_step("diagnóstico del menú del jugador: %s" % _reticle_diagnostics("GraphSam"))
	await _shot("03_reticle_diag.png")
	var mark: int = _cmd_events.size()
	if not await _type_chat("/invitar GraphSam"):
		_fail("no escribió /invitar GraphSam")
		return
	var ev: Dictionary = await _wait_rpc(mark, "party_invite", 15.0)
	_step("respuesta del servidor a /invitar GraphSam: %s" % _cmd_text(ev))
	await _shot("03_invite_result.png")
	# M6-2C-06 §2.3: the repeated name must be REFUSED as ambiguous (code
	# 52 "target not found or ambiguous") — any success or other error
	# does not prove the ambiguity rule; the samedup roles prove the
	# zero delivery on both same-name characters.
	if invite_refused_ambiguous(ev):
		_item(18, "PASS", "servidor rechazó el nombre repetido como ambiguo: %s" \
				% _cmd_text(ev))
	else:
		_item(18, "FAIL", "respuesta no conforme a la ambigüedad (esperado code52 «target not found or ambiguous»): %s" \
				% _cmd_text(ev))
	await get_tree().create_timer(20.0).timeout
	if not await _prove_and_mark("tras el intento de invitación"):
		return


func _role_samedup() -> void:
	var seen: bool = await _wait_until(_prompt_visible, 150.0)
	if seen:
		await _shot("02_prompt.png")
		# M6-2C-06 §2.3: an ambiguous name delivers to NOBODY — a prompt
		# on either same-name character is a leak, never a pass.
		_item(18, "FAIL", "ESTE carácter recibió el prompt de «%s» (device=%s ref=%s): un nombre ambiguo no puede entregar" \
				% [_prompt_title(), _config.device_id, _own_ref])
		_press_key(KEY_N)
		if not await _wait_until(func() -> bool:
				return not _prompt_visible(), 10.0):
			_item(18, "FAIL", "N no descartó el prompt")
		else:
			await _shot("03_declined.png")
		if not await _prove_and_mark("tras rechazar"):
			return
	else:
		await _shot("02_no_prompt.png")
		_item(18, "PASS", "ESTE carácter NO recibió prompt en150 s (device=%s ref=%s)" \
				% [_config.device_id, _own_ref])


# --- roles: item17 alone (the post-d6f56bb re-run) ------------------------------

## The item17 inviter leg by itself: wait for the FRIEND live in this
## zone, record the realm diagnostics over them (the exact fields the
## attempt-10 diagnosis printed: own_realm/view_realm/social/angulo/
## find — the SPAWN realm fix d6f56bb must show view_realm=1), then run
## the REAL friends-window + player-menu invite ([method _friend_menu_invite]).
func _role_friend_inviter() -> void:
	await _pull_snapshot()
	if not await _leave_residual():
		return
	var friend_live: Callable = func() -> bool:
		return _view_named(NAME_THIRD) != null
	if not await _wait_until(friend_live, 120.0):
		_fail("%s nunca apareció en la zona" % NAME_THIRD)
		return
	_step("%s viva en la zona (vistas=%d)" % [NAME_THIRD, _views_named(NAME_THIRD)])
	await _shot("01_friend_live.png")
	# Realm diagnosis (attempt-10's exact print) before any menu: aim at
	# the friend and decompose SocialTarget.find's gates.
	await _walk_toward(NAME_THIRD, 8.0, 20.0)
	if await _aim_at(NAME_THIRD):
		await get_tree().process_frame
		_step("diagnóstico del menú del jugador: %s" % _reticle_diagnostics(NAME_THIRD))
	else:
		_step("no se pudo apuntar a %s para el diagnóstico" % NAME_THIRD)
	await _shot("02_reticle_diag.png")
	# The real leg: Esc → Friends (row visible) → G over the friend →
	# "Invitar al grupo" → server confirmation.
	if not await _friend_menu_invite():
		return


## The item17 acceptor leg: hold for the menu invitation, accept it with
## the real Y key, record the party formed on this side, then watch the
## inviter's cleanup dissolve it.
func _role_friend_accept() -> void:
	await _pull_snapshot()
	if not await _leave_residual():
		return
	_step("a la espera de la invitación enviada desde el menú de %s" % NAME_INVITER)
	if not await _wait_until(_prompt_visible, 300.0):
		_fail("nunca llegó la invitación del menú de amigos")
		return
	await _shot("02_prompt.png")
	var accept_title: String = _prompt_title()
	_step("invitación de menú visible: «%s»" % accept_title)
	var accept_named: bool = title_shows_name(accept_title, NAME_INVITER)
	if not accept_named:
		_item(17, "FAIL", "el prompt de menú muestra un id interno o sin nombre: «%s»" % accept_title)
	_press_key(KEY_Y)
	if not await _wait_until(func() -> bool:
			return _members().size() >= 2, 45.0):
		_item(17, "FAIL", "la aceptación de la invitación de menú no formó grupo")
		return
	if accept_named:
		_item(17, "PASS", "aceptada la invitación enviada desde el menú del jugador (roster: %s)" \
				% _roster_text())
	await _shot("03_party.png")
	if not await _prove_and_mark("tras la invitación de menú"):
		return
	# The inviter's cleanup /salir must dissolve the two-member party.
	if not await _wait_until(func() -> bool:
			return _party_id().is_empty(), 90.0):
		_fail("la limpieza no disolvió el grupo: %s" % _roster_text())
		return
	await _shot("04_final_empty.png")
	_step("grupo disuelto tras la limpieza (frames=%d)" % _frames_count())


# --- item 17: friends window + player-menu invite ---------------------------------

## The friends window is opened with real input (Esc → Friends), the
## friendship row is verified there, and the party invitation then goes
## through the REAL player menu over the friend (SocialMenu's OPTION_INVITE
## — social_menu.gd's choose() → PartyLink.send_invitation).
func _friend_menu_invite() -> bool:
	var menu: UIRoot = _online.get_ui_root()
	if menu == null:
		_fail("sin UIRoot")
		return false
	_press_key(KEY_ESCAPE)
	if not await _wait_until(func() -> bool:
			return menu.is_game_menu_open(), 5.0):
		_fail("Esc no abrió el menú del juego")
		return false
	await _shot("11_game_menu.png")
	var friends_button: Button = menu.get_game_menu().get_friends_button()
	var opened: Callable = func() -> bool:
		var w: FriendsWindow = _friends_window()
		return w != null and w.is_open()
	if not await _activate(friends_button, opened):
		_fail("no abrió la ventana de amigos")
		return false
	var identity: Callable = func() -> bool:
		var w: FriendsWindow = _friends_window()
		return w != null and not w.get_identity_text().is_empty()
	if not await _wait_until(identity, 10.0):
		_fail("la ventana de amigos no cargó la identidad")
		return false
	var has_friend: Callable = func() -> bool:
		return _section_contains("friends", NAME_THIRD)
	if not await _wait_until(has_friend, 15.0):
		# One real Refresh click (the HTTP re-read the window is built
		# on) before declaring the friend missing — and capture the
		# server's own status text either way.
		var refresh: Button = _friends_window().get_refresh_button() \
				if _friends_window() != null else null
		if refresh != null and is_instance_valid(refresh):
			await _activate(refresh, has_friend)
		if not await _wait_until(has_friend, 10.0):
			var w0: FriendsWindow = _friends_window()
			_item(17, "FAIL", "%s no aparece tras refrescar (status=%s, amigos=%s)" % [
					NAME_THIRD,
					w0.get_status_text() if w0 != null else "?",
					_section_text("friends")])
			await _shot("11_friends_missing.png")
		else:
			await _shot("11_friends_window.png")
			_item(17, "PASS", "amistad visible en la ventana de amigos (fila de %s)" % NAME_THIRD)
	else:
		await _shot("11_friends_window.png")
		_item(17, "PASS", "amistad visible en la ventana de amigos (fila de %s)" % NAME_THIRD)
	if _section_contains("friends", NAME_THIRD):
		# Honest inventory of the row: it offers whisper/remove only —
		# there is NO invite button on a friends-window row; the party
		# invite lives in the player menu (SocialMenu) over the friend.
		var row_invite: Button = _find_row_action("friends", "invite")
		_step("fila de amigo con botón invitar: %s (acciones reales: susurrar/quitar)" \
				% str(row_invite != null))
	# Esc closes the friends window, a second Esc closes the game menu.
	var closed: Callable = func() -> bool:
		var w: FriendsWindow = _friends_window()
		return w == null or not w.is_open()
	var escaped: bool = false
	for attempt: int in 3:
		_press_key(KEY_ESCAPE)
		if await _wait_until(closed, 2.0):
			escaped = true
			break
		await get_tree().create_timer(0.3).timeout
	if not escaped:
		_fail("Esc no cerró la ventana de amigos")
		return false
	_press_key(KEY_ESCAPE)
	var menu_closed: Callable = func() -> bool:
		return menu == null or not menu.is_game_menu_open()
	if not await _wait_until(menu_closed, 5.0):
		_fail("Esc no cerró el menú del juego")
		return false
	# The player menu over the friend: aim the reticle (walking closer if
	# needed) and press the real G key.
	if not await _reticle_invite(NAME_THIRD):
		return false
	var formed: Callable = func() -> bool:
		return _members().size() >= 2 and _member(NAME_THIRD) != null
	if not await _wait_until(formed, 45.0):
		_item(17, "FAIL", "%s no aceptó la invitación de menú" % NAME_THIRD)
		return false
	await _shot("12_friend_party.png")
	_step("grupo con el amigo: %s" % _roster_text())
	if not await _prove_and_mark("tras la invitación de menú"):
		return false
	# Cleanup: leave so both views end empty (the third waits for it).
	var mark: int = _cmd_events.size()
	if not await _type_chat("/salir"):
		_fail("no escribió /salir (limpieza)")
		return false
	var ev: Dictionary = await _wait_rpc(mark, "party_leave", 15.0)
	_step("limpieza: %s" % _cmd_text(ev))
	if not await _wait_until(func() -> bool:
			return _party_id().is_empty(), 15.0):
		_fail("la limpieza no disolvió el grupo de amigos")
		return false
	await _shot("13_final_empty.png")
	return true


## Walks toward [param display_name] while aiming at it, then presses the
## real social_menu key and clicks "Invitar al grupo" (SocialMenu). The
## key is only pressed once the REAL SocialTarget.find() under the
## reticle resolves this exact player (the same engine state the HUD
## checks), so a camera catch-up frame can never fake a failure.
func _reticle_invite(display_name: String) -> bool:
	var hud: HUD = _hud()
	if hud == null:
		_fail("sin HUD")
		return false
	await _walk_toward(display_name, 5.0, 25.0)
	var rig: CameraRig = _online.get_camera_rig()
	# Scripted look: no mouse-look may drift the camera off the target
	# while the aim/G sequence runs (the cursor goes visible; the HUD's
	# open_social_menu checks UI holders, not the mouse mode).
	if rig != null:
		rig.set_scripted_look(true)
	for attempt: int in 4:
		# Re-aim on a 0.3 s beat until the engine's OWN target search
		# resolves the player, then press G at once — the ray is fresh
		# at the moment of the check no matter how the camera settled.
		var resolved: bool = false
		var beat_deadline: float = Time.get_ticks_msec() / 1000.0 + 8.0
		while Time.get_ticks_msec() / 1000.0 < beat_deadline:
			if not await _aim_at(display_name):
				await get_tree().create_timer(0.3).timeout
				continue
			if _reticle_targets(display_name):
				resolved = true
				break
			await get_tree().create_timer(0.3).timeout
		if not resolved:
			_step("intento %d: el apuntador no resuelve a %s" % [attempt + 1,
					display_name])
			continue
		await get_tree().process_frame
		_press_key(KEY_G)
		var is_open: Callable = func() -> bool:
			var h: HUD = _hud()
			var s: SocialMenu = h.get_social_menu() if h != null else null
			return s != null and s.is_open()
		if not await _wait_until(is_open, 3.0):
			_step("el menú del jugador no abrió con G (intento %d)" % (attempt + 1))
			continue
		await _shot("12_social_menu.png")
		var clicked: bool = await _click_menu_invite(hud)
		if rig != null:
			rig.set_scripted_look(false)
		return clicked
	# Diagnostics: which gate blocked the real path (aim/cursor/chat).
	var diag: String = _reticle_diagnostics(display_name)
	await _shot("12_menu_failed.png")
	_step("diagnóstico del menú del jugador: %s" % diag)
	if rig != null:
		rig.set_scripted_look(false)
	# Last resort: the SAME public call the G key's handler makes — a
	# lost key event must not fake a product failure (noted honestly).
	if hud.open_social_menu():
		_step("el evento G no llegó; se abrió por la misma ruta open_social_menu()")
		await _shot("12_social_menu.png")
		return await _click_menu_invite(hud)
	_fail("no se pudo abrir el menú del jugador sobre %s (%s)" % [display_name, diag])
	return false


## Clicks "Invitar al grupo" in the open SocialMenu and waits for the
## server's confirmation of the invitation.
func _click_menu_invite(hud: HUD) -> bool:
	var social: SocialMenu = hud.get_social_menu()
	if social == null or not social.is_open():
		_fail("el menú del jugador no está abierto")
		return false
	var btn: Button = social.get_button(SocialTarget.OPTION_INVITE)
	if btn == null:
		_fail("el menú del jugador no ofrece «Invitar al grupo»")
		return false
	var mark: int = _cmd_events.size()
	var gone: Callable = func() -> bool:
		var h: HUD = _hud()
		var s: SocialMenu = h.get_social_menu() if h != null else null
		return s == null or not s.is_open()
	if not await _activate(btn, gone):
		_fail("el botón Invitar del menú no respondió")
		return false
	var ev: Dictionary = await _wait_rpc(mark, "party_invite", 15.0)
	if ev.is_empty() or not bool(ev.get("ok", false)):
		_fail("invitación de menú no confirmada: %s" % _cmd_text(ev))
		return false
	_step("invitación enviada desde el menú del jugador sobre el amigo")
	return true


## true when the engine's OWN target search under the reticle resolves
## [param display_name] (the exact condition HUD.open_social_menu uses).
func _reticle_targets(display_name: String) -> bool:
	var c: NetClient = _online._client
	var rig: CameraRig = _online.get_camera_rig()
	if c == null or not is_instance_valid(c) or rig == null:
		return false
	var character: PlayerCharacter = c.get_character()
	if character == null or not is_instance_valid(character) \
			or not character.is_inside_tree():
		return false
	var space: PhysicsDirectSpaceState3D = character.get_world_3d().direct_space_state
	var view: RemotePlayerView = SocialTarget.find(c.get_remote_world(),
			rig.get_aim_ray(), character.global_position, _config.realm, space)
	return view != null and NameRules.normalize_key(view.get_display_name()) \
			== NameRules.normalize_key(display_name)


## Which gate blocks SocialTarget.find / open_social_menu right now —
## decomposed so a failure names the exact gate.
func _reticle_diagnostics(display_name: String) -> String:
	var rig: CameraRig = _online.get_camera_rig()
	var c: NetClient = _online._client
	var parts: PackedStringArray = []
	if rig != null:
		parts.append("cursor_libre=%s" % str(rig.is_ui_holding_cursor()))
	var chat: ChatBox = _chat()
	parts.append("chat_abierto=%s" % str(chat != null and chat.is_open()))
	var view: RemotePlayerView = _view_named(display_name)
	if view == null:
		parts.append("sin_vista_dibujada")
		return ", ".join(parts)
	var character: PlayerCharacter = c.get_character() if c != null else null
	if character == null or rig == null or rig.get_camera() == null:
		parts.append("sin_personaje_o_camara")
		return ", ".join(parts)
	var space: PhysicsDirectSpaceState3D = character.get_world_3d().direct_space_state
	var ray: Dictionary = rig.get_aim_ray()
	var origin: Vector3 = ray["origin"]
	var dir: Vector3 = ray["direction"]
	var feet: Vector3 = view.get_drawn_position()
	parts.append("dist=%.1f" % origin.distance_to(feet))
	# The is_social_target decomposition (which sub-gate blocks).
	parts.append("own_realm=%d view_realm=%d kind=%d health=%d nomok=%s" % [
			_config.realm, view.get_realm(), view.get_kind(),
			view.get_drawn_health_q(),
			str(NameRules.is_valid(view.get_display_name()))])
	parts.append("social=%s" % str(SocialTarget.is_social_target(view,
			_config.realm)))
	parts.append("capsula=%s" % str(HitShapes.segment_hits_capsule(origin,
			origin + dir * 25.0, feet, Nameplates.AIM_RADIUS,
			Nameplates.AIM_HEIGHT)))
	parts.append("oculto=%s" % str(Nameplates.is_head_hidden(space, origin,
			feet + Vector3(0.0, Nameplates.HEAD_HEIGHT, 0.0))))
	# Angle between the aim ray and the direct line to the chest.
	var want: Vector3 = (feet + Vector3(0.0, 1.2, 0.0) - origin).normalized()
	parts.append("angulo=%.1f°" % rad_to_deg(dir.angle_to(want)))
	parts.append("find=%s" % str(_reticle_targets(display_name)))
	return ", ".join(parts)


## Points the REAL aim ray at [param display_name]'s body — closed loop
## on get_aim_ray(): any fixed offset between the yaw/pitch nodes and the
## camera's actual transform is measured and corrected, so the ray itself
## (the thing SocialTarget.find tests) lands on the capsule.
func _aim_at(display_name: String) -> bool:
	var view: RemotePlayerView = _view_named(display_name)
	var rig: CameraRig = _online.get_camera_rig()
	if view == null or rig == null:
		return false
	var cam: Camera3D = rig.get_camera()
	if cam == null:
		return false
	var target: Vector3 = view.get_drawn_position() + Vector3(0.0, 1.2, 0.0)
	for i: int in 4:
		var ray: Dictionary = rig.get_aim_ray()
		var origin: Vector3 = ray["origin"]
		var ray_dir: Vector3 = ray["direction"]
		var delta: Vector3 = target - origin
		if delta.length_squared() < 0.0001:
			return false
		var want: Vector3 = delta.normalized()
		var cur_yaw: float = atan2(-ray_dir.x, -ray_dir.z)
		var cur_pitch: float = asin(clampf(ray_dir.y, -1.0, 1.0))
		var want_yaw: float = atan2(-want.x, -want.z)
		var want_pitch: float = asin(clampf(want.y, -1.0, 1.0))
		var dyaw: float = wrapf(want_yaw - cur_yaw, -PI, PI)
		var dpitch: float = want_pitch - cur_pitch
		rig.set_look(rig.get_yaw() + dyaw, rig.get_pitch() + dpitch)
		await get_tree().process_frame
		if absf(dyaw) < 0.004 and absf(dpitch) < 0.004:
			return true
	return true


## Holds move_forward while aiming until within [param until_m] metres.
func _walk_toward(display_name: String, until_m: float, timeout_s: float) -> bool:
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	while Time.get_ticks_msec() / 1000.0 < deadline:
		var view: RemotePlayerView = _view_named(display_name)
		var rig: CameraRig = _online.get_camera_rig()
		if view == null or rig == null or rig.get_camera() == null:
			Input.action_release("move_forward")
			await get_tree().create_timer(0.3).timeout
			continue
		if not await _aim_at(display_name):
			await get_tree().create_timer(0.3).timeout
			continue
		var dist: float = rig.get_camera().global_position.distance_to(
				view.get_drawn_position())
		if dist <= until_m:
			Input.action_release("move_forward")
			_step("a %.1f m de %s" % [dist, display_name])
			return true
		Input.action_press("move_forward")
		await get_tree().create_timer(0.25).timeout
	Input.action_release("move_forward")
	return false


# --- shared helpers ---------------------------------------------------------------

## Ensures the inviter holds the share quest (accept via the client RPC;
## an already-active quest from a previous attempt counts).
func _ensure_quest() -> bool:
	var snap: Dictionary = await _quest_snapshot()
	if not _quest_entry(snap, QUEST).is_empty():
		_quest_cached = true
		_step("misión ya activa: %s" % QUEST)
		return true
	var res: Dictionary = await NakamaFlow.rpc("accept_quest",
			{"character_id": "char-" + _config.display_name, "quest_id": QUEST}, _online)
	_step("accept_quest: code=%d data=%s error=%s" % [int(res.get("code", -1)),
			str(res.get("data")), str(res.get("error", ""))])
	snap = await _quest_snapshot()
	_quest_cached = not _quest_entry(snap, QUEST).is_empty()
	return _quest_cached


## true once [method _ensure_quest] confirmed the quest is active.
var _quest_cached: bool = false


func _has_quest() -> bool:
	return _quest_cached


func _quest_snapshot() -> Dictionary:
	var r: Dictionary = await NakamaFlow.rpc("get_quests",
			{"character_id": "char-" + _config.display_name}, _online)
	if int(r.get("code", -1)) != 0 or r.get("data") == null:
		return {"ok": false, "error": str(r), "snapshot": []}
	var parsed: Dictionary = ZoneStateCompare.quests_from(r["data"])
	parsed["ok"] = true
	return parsed


func _quest_entry(snap: Dictionary, quest_id: String) -> Dictionary:
	for entry: Variant in snap.get("snapshot", []):
		if typeof(entry) == TYPE_DICTIONARY and str((entry as Dictionary).get(
				"quest_id", "")) == quest_id:
			return entry
	return {}


## Pulls the authoritative party snapshot (the chat bind's own snapshot
## can still be in flight when the role starts — never trust a stale
## empty view when judging residual state).
func _pull_snapshot() -> void:
	var mark: int = _cmd_events.size()
	var snap_link: PartyLink = _link()
	if snap_link != null:
		snap_link.request_snapshot()
	var ev: Dictionary = await _wait_rpc(mark, "party_snapshot", 10.0)
	_step("snapshot inicial: %s; grupo=%s" % [_cmd_text(ev), _party_id()])


## Leaves whatever residual party exists so the journey starts partyless
## (with two seats the leave dissolves it server-side).
func _leave_residual() -> bool:
	if _party_id().is_empty():
		return true
	_step("grupo residual de un intento previo: %s; se sale" % _roster_text())
	var mark: int = _cmd_events.size()
	if not await _type_chat("/salir"):
		_fail("no pudo escribir /salir (limpieza inicial)")
		return false
	var ev: Dictionary = await _wait_rpc(mark, "party_leave", 15.0)
	_step("salida inicial: %s" % _cmd_text(ev))
	if not await _wait_until(func() -> bool:
			return _party_id().is_empty(), 15.0):
		_fail("el grupo residual no se disolvió: %s" % _roster_text())
		return false
	await _shot("00_residual_left.png")
	return true


## Sends /invitar [param target] through the real chat box until the
## SERVER confirms the invitation went out (retries cover
## ErrAlreadyInvited while the previous card is still pending).
func _invite_until_ok(target: String, timeout_s: float) -> bool:
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	while Time.get_ticks_msec() / 1000.0 < deadline:
		_wire_commands()
		var mark: int = _cmd_events.size()
		if not await _type_chat("/invitar " + target):
			_fail("no pudo escribir /invitar %s" % target)
			return false
		var ev: Dictionary = await _wait_rpc(mark, "party_invite", 12.0)
		if ev.is_empty():
			_step("invitar %s: sin respuesta, reintento" % target)
			await get_tree().create_timer(6.0).timeout
			continue
		if bool(ev.get("ok", false)):
			return true
		_step("invitar %s rechazado (%s): %s; reintento" % [target,
				str(ev.get("code")), str(ev.get("error"))])
		await get_tree().create_timer(6.0).timeout
	_fail("el servidor nunca aceptó la invitación a %s" % target)
	return false


## Types [param text] into the REAL chat box: Enter opens the line (the
## chat_open action), the text is set on the focused LineEdit and a real
## Enter pushed through tree.root submits it — the shape
## tests/test_chat_box.gd uses.
func _type_chat(text: String) -> bool:
	var chat: ChatBox = _chat()
	if chat == null or not is_instance_valid(chat):
		return false
	if not chat.is_open():
		get_viewport().gui_release_focus()
		_press_key(KEY_ENTER)
		var opened: Callable = func() -> bool:
			var c: ChatBox = _chat()
			return c != null and c.is_open()
		if not await _wait_until(opened, 3.0):
			# A focused control can eat the key; open() runs the SAME
			# code path the key triggers (typing stays real input).
			print("[Probe] aviso: Enter no abrió el chat; se usa ChatBox.open()")
			if not chat.open():
				return false
	await get_tree().process_frame
	var line: LineEdit = chat.get_input()
	if line == null or not is_instance_valid(line):
		return false
	line.grab_focus()
	line.text = text
	line.caret_column = text.length()
	await get_tree().process_frame
	var down: InputEventKey = InputEventKey.new()
	down.keycode = KEY_ENTER
	down.physical_keycode = KEY_ENTER
	down.pressed = true
	get_tree().root.push_input(down)
	var up: InputEventKey = InputEventKey.new()
	up.keycode = KEY_ENTER
	up.physical_keycode = KEY_ENTER
	up.pressed = false
	get_tree().root.push_input(up)
	var submitted: Callable = func() -> bool:
		var c: ChatBox = _chat()
		return c == null or not c.is_open()
	if not await _wait_until(submitted, 3.0):
		_step("el chat no confirmó el envío de «%s»" % text)
		return false
	return true


## How many chat lines carry [param token] (items 6: EXACTLY once).
func _count_chat(token: String) -> int:
	var chat: ChatBox = _chat()
	if chat == null or not is_instance_valid(chat):
		return 0
	var n: int = 0
	for line: ChatLog.Line in chat.get_log().get_lines():
		if str(line.text).contains(token):
			n += 1
	return n


## Waits for the NEXT party/share RPC answer of [param rpc] that arrived
## after [param mark]; {} on timeout.
func _wait_rpc(mark: int, rpc: String, timeout_s: float) -> Dictionary:
	var deadline: float = Time.get_ticks_msec() / 1000.0 + timeout_s
	while Time.get_ticks_msec() / 1000.0 < deadline:
		for i: int in range(mark, _cmd_events.size()):
			var ev: Dictionary = _cmd_events[i]
			if str(ev.get("rpc", "")) == rpc:
				return ev
		await get_tree().process_frame
	return {}


func _wire_commands() -> void:
	var link: PartyLink = _link()
	if link == null:
		return
	if not link.command_ok.is_connected(_on_command_ok):
		link.command_ok.connect(_on_command_ok)
	if not link.command_failed.is_connected(_on_command_failed):
		link.command_failed.connect(_on_command_failed)


func _on_command_ok(rpc: String, payload: Dictionary) -> void:
	_cmd_events.append({"rpc": rpc, "ok": true, "code": 0, "error": "",
			"payload": payload})


func _on_command_failed(rpc: String, code: int, message: String) -> void:
	_cmd_events.append({"rpc": rpc, "ok": false, "code": code, "error": message})


static func _cmd_text(ev: Dictionary) -> String:
	if ev.is_empty():
		return "sin respuesta"
	if bool(ev.get("ok", false)):
		return "ok"
	return "error code=%s: %s" % [str(ev.get("code")), str(ev.get("error"))]


## _prove_controllable + the item 19 finding (input restored after every
## popup: prompts, windows, chat line).
func _prove_and_mark(tag: String) -> bool:
	if not await _prove_controllable(tag):
		_item(19, "FAIL", tag)
		_write_report(false, false)
		return false
	_item(19, "PASS", tag)
	return true


func _item(id: int, verdict: String, note: String) -> void:
	_findings.append({"item": id, "verdict": verdict, "note": note})
	_step("item%d %s: %s" % [id, verdict, note])


# --- state readers ----------------------------------------------------------------

func _party() -> PartyState:
	var c: NetClient = _online._client
	if c == null or not is_instance_valid(c):
		return null
	return c.get_party()


func _party_id() -> String:
	var p: PartyState = _party()
	return p.party_id if p != null else ""


func _members() -> Array[PartyState.Member]:
	var p: PartyState = _party()
	if p == null:
		return []
	return p.get_members()


func _member(display_name: String) -> PartyState.Member:
	var wanted: String = NameRules.normalize_key(display_name)
	for m: PartyState.Member in _members():
		if NameRules.normalize_key(m.display_name) == wanted:
			return m
	return null


func _member_by_ref(ref: String) -> PartyState.Member:
	if ref.is_empty():
		return null
	for m: PartyState.Member in _members():
		if m.char_ref == ref:
			return m
	return null


func _ref_of(display_name: String) -> String:
	var m: PartyState.Member = _member(display_name)
	return m.char_ref if m != null else ""


func _leader_ref() -> String:
	var p: PartyState = _party()
	return p.leader_ref if p != null else ""


func _leader_name() -> String:
	var lr: String = _leader_ref()
	if lr.is_empty():
		return ""
	for m: PartyState.Member in _members():
		if m.char_ref == lr:
			return m.display_name
	return lr


func _roster_text() -> String:
	var parts: PackedStringArray = []
	for m: PartyState.Member in _members():
		var flags: String = ""
		if not m.online:
			flags += " offline"
		if not m.char_ref.is_empty() and m.char_ref == _leader_ref():
			flags += " *líder"
		parts.append("%s%s" % [m.display_name, flags])
	return ", ".join(parts) if not parts.is_empty() else "vacío"


static func _member_text(m: PartyState.Member) -> String:
	if m == null:
		return "sin miembro"
	return "online=%s stale=%s zone=%s has_status=%s" % [str(m.online),
			str(m.stale), m.zone, str(m.has_status)]


func _hud() -> HUD:
	if _online == null or not is_instance_valid(_online):
		return null
	return _online.get_hud() as HUD


func _chat() -> ChatBox:
	var h: HUD = _hud()
	return h.get_chat() if h != null else null


func _prompt() -> PartyInvitePrompt:
	var h: HUD = _hud()
	if h == null or h.get_party_hud() == null:
		return null
	return h.get_party_hud().get_prompt()


func _share_prompt() -> QuestSharePrompt:
	var h: HUD = _hud()
	if h == null or h.get_party_hud() == null:
		return null
	return h.get_party_hud().get_share_prompt()


func _prompt_visible() -> bool:
	var p: PartyInvitePrompt = _prompt()
	return p != null and is_instance_valid(p) and p.visible


func _share_visible() -> bool:
	var p: QuestSharePrompt = _share_prompt()
	return p != null and is_instance_valid(p) and p.visible


func _share_present() -> bool:
	if _share_visible():
		return true
	var st: PartyState = _party()
	return st != null and not st.get_offers().is_empty()


func _prompt_title() -> String:
	var p: PartyInvitePrompt = _prompt()
	return p.get_title_text() if p != null and is_instance_valid(p) else ""


func _prompt_timer() -> String:
	var p: PartyInvitePrompt = _prompt()
	return p.get_timer_text() if p != null and is_instance_valid(p) else ""


func _share_title() -> String:
	var p: QuestSharePrompt = _share_prompt()
	return p.get_title_text() if p != null and is_instance_valid(p) else ""


func _frames_count() -> int:
	var h: HUD = _hud()
	if h == null or h.get_party_hud() == null:
		return -1
	return h.get_party_hud().get_frames().get_frame_count()


## Samples one member's status frames for [param window_s]: every change
## of the party's status seq with its arrival time (ms since start), the
## latest member fields (online, stale, zone, health_q, position) and how
## many position changes were seen (M6-2C-06 §2.4: the 2 Hz claim needs
## the sampling window and the frame intervals themselves).
func _sample_status(display_name: String, window_s: float) -> Dictionary:
	var st: PartyState = _party()
	var start: int = Time.get_ticks_msec()
	var seqs: Array = []
	var last_seq: int = st.get_status_seq() if st != null else -1
	if last_seq >= 0:
		seqs.append([0, last_seq])
	var m0: PartyState.Member = _member(display_name)
	var last_pos: Vector3 = m0.position if m0 != null and m0.has_status else Vector3.ZERO
	var pos_changes: int = 0
	var deadline: int = start + int(window_s * 1000.0)
	while Time.get_ticks_msec() < deadline:
		await get_tree().process_frame
		st = _party()
		if st == null:
			continue
		var seq: int = st.get_status_seq()
		if seq != last_seq:
			last_seq = seq
			seqs.append([Time.get_ticks_msec() - start, seq])
		var m: PartyState.Member = _member(display_name)
		if m != null and m.has_status:
			if m.position.distance_to(last_pos) > 0.0001:
				pos_changes += 1
				last_pos = m.position
	var end_m: PartyState.Member = _member(display_name)
	var intervals: Array = []
	for i: int in range(1, seqs.size()):
		intervals.append(int(seqs[i][0]) - int(seqs[i - 1][0]))
	var out: Dictionary = {
		"window_ms": Time.get_ticks_msec() - start,
		"seq_count": seqs.size(),
		"seqs": seqs,
		"intervals_ms": intervals,
		"online": end_m != null and end_m.online,
		"stale": end_m != null and end_m.stale,
		"zone": end_m.zone if end_m != null else "",
		"health_q": end_m.health_q if end_m != null else -1,
		"health": end_m.get_health_fraction() if end_m != null else 0.0,
		"pos": end_m.position if end_m != null else Vector3.ZERO,
		"pos_changes": pos_changes,
	}
	return out


## Items 7/8 (M6-2C-06 §2.4): waits for the peer's cross-zone status,
## samples STATUS_WINDOW_S of consecutive frames and records the two
## findings separately: item 7 = online, non-stale status from the OTHER
## zone; item 8 = valid HP and position plus consecutive frame seq/times
## (the 2 Hz claim is judged from the sampled intervals).
func _cross_zone_status_items(peer: String, want_zone: String, shot_name: String) -> bool:
	var cross: Callable = func() -> bool:
		var m: PartyState.Member = _member(peer)
		return m != null and m.has_status and m.online and not m.stale \
				and m.zone == want_zone
	if not await _wait_until(cross, 30.0):
		var m0: PartyState.Member = _member(peer)
		_item(7, "FAIL", "sin estado cruzado de %s: %s" % [peer, _member_text(m0)])
		_item(8, "FAIL", "sin HP/posición de %s" % peer)
		await _shot(shot_name)
		return false
	var sample: Dictionary = await _sample_status(peer, STATUS_WINDOW_S)
	var intervals: Array = sample.get("intervals_ms", [])
	var mean_ms: float = mean_interval_ms(intervals)
	var zone_ok: bool = bool(sample.get("online", false)) \
			and not bool(sample.get("stale", true)) \
			and str(sample.get("zone", "")) == want_zone
	var sample_ok: bool = status_sample_ok(sample, want_zone)
	if zone_ok:
		_item(7, "PASS", "zonas propias: esta=%s, %s en %s; online=true stale=false (ventana %d ms, seq=%d)" \
				% [str(_online._zone_id), peer, str(sample.get("zone", "")),
					int(sample.get("window_ms", 0)), int(sample.get("seq_count", 0))])
	else:
		_item(7, "FAIL", "muestra cruzada inválida de %s: %s" % [peer, str(sample)])
	var hz_text: String = "sin intervalos"
	if not intervals.is_empty() and mean_ms > 0.0:
		hz_text = "intervalos=%s media=%.0f ms (%.2f Hz)" % [str(intervals), mean_ms, 1000.0 / mean_ms]
	if sample_ok:
		_item(8, "PASS", "HP=%.2f (q=%d) pos=%s de %s (zona %s); frames seq=%s ventana=%d ms %s" \
				% [float(sample.get("health", 0.0)), int(sample.get("health_q", -1)),
					str(sample.get("pos", Vector3.ZERO)), peer, want_zone,
					str(sample.get("seqs", [])), int(sample.get("window_ms", 0)), hz_text])
	else:
		_item(8, "FAIL", "HP/posición/frames inválidos de %s: %s" % [peer, str(sample)])
	await _shot(shot_name)
	return zone_ok and sample_ok


func _link() -> PartyLink:
	var c: NetClient = _online._client
	if c == null or not is_instance_valid(c):
		return null
	return c.get_party_link()


func _friends_window() -> FriendsWindow:
	return _online._friends_window as FriendsWindow


func _section_contains(section: String, needle: String) -> bool:
	var w: FriendsWindow = _friends_window()
	if w == null:
		return false
	var boxes: Dictionary = w.get_section_boxes()
	if not boxes.has(section):
		return false
	return _contains_text(boxes[section], needle)


## All visible label text of a friends-window section (evidence on FAIL).
func _section_text(section: String) -> String:
	var w: FriendsWindow = _friends_window()
	if w == null:
		return "?"
	var boxes: Dictionary = w.get_section_boxes()
	if not boxes.has(section):
		return "?"
	var parts: PackedStringArray = []
	_collect_labels(boxes[section], parts)
	return " | ".join(parts)


static func _collect_labels(node: Node, out: PackedStringArray) -> void:
	if node is Label and not str((node as Label).text).is_empty():
		out.append(str((node as Label).text))
	for child: Node in node.get_children():
		_collect_labels(child, out)


func _find_row_action(section: String, action: String) -> Button:
	var w: FriendsWindow = _friends_window()
	if w == null:
		return null
	var boxes: Dictionary = w.get_section_boxes()
	if not boxes.has(section):
		return null
	return _find_action_in(boxes[section], action)


static func _contains_text(node: Node, needle: String) -> bool:
	if node is Label and str((node as Label).text).contains(needle):
		return true
	for child: Node in node.get_children():
		if _contains_text(child, needle):
			return true
	return false


static func _find_action_in(node: Node, action: String) -> Button:
	if node is Button and str((node as Button).get_meta("social_action", "")) == action:
		return node
	for child: Node in node.get_children():
		var hit: Button = _find_action_in(child, action)
		if hit != null:
			return hit
	return null


func _view_named(display_name: String) -> RemotePlayerView:
	var c: NetClient = _online._client
	if c == null or not is_instance_valid(c):
		return null
	var world: RemoteWorld = c.get_remote_world()
	if world == null:
		return null
	var wanted: String = NameRules.normalize_key(display_name)
	for view: RemotePlayerView in world.get_views():
		if NameRules.normalize_key(view.get_display_name()) == wanted \
				and view.is_drawn():
			return view
	return null


func _views_named(display_name: String) -> int:
	var c: NetClient = _online._client
	if c == null or not is_instance_valid(c):
		return 0
	var world: RemoteWorld = c.get_remote_world()
	if world == null:
		return 0
	var wanted: String = NameRules.normalize_key(display_name)
	var n: int = 0
	for view: RemotePlayerView in world.get_views():
		if NameRules.normalize_key(view.get_display_name()) == wanted:
			n += 1
	return n


# --- report -----------------------------------------------------------------------

## --- report verdict (pure, testable without the scene — M6-2C-06 §2.1) ------

## Computes the verdict of ONE role's report from its findings and errors.
## Any required item without a PASS finding (missing), any FAIL/BLOCKED
## finding, or a PASS+non-PASS conflict for the same item fails the
## report. Legitimate repeats (item 19 after every popup; item 3 on both
## rejection and acceptance) are counts, not conflicts.
static func evaluate_report(role: String, findings: Array, errors: Array) -> Dictionary:
	var per_item: Dictionary = {}
	for f: Variant in findings:
		if typeof(f) != TYPE_DICTIONARY:
			continue
		var id: int = int((f as Dictionary).get("item", 0))
		var v: String = str((f as Dictionary).get("verdict", ""))
		if not per_item.has(id):
			per_item[id] = {"pass": 0, "fail": 0, "blocked": 0, "other": 0}
		var c: Dictionary = per_item[id]
		if v == "PASS":
			c["pass"] += 1
		elif v == "FAIL":
			c["fail"] += 1
		elif v == "BLOCKED":
			c["blocked"] += 1
		else:
			c["other"] += 1
	var required: Array = REQUIRED_ITEMS.get(role, [])
	var verdicts: Dictionary = {}
	var failed_items: Array = []
	var missing_items: Array = []
	var conflicts: Array = []
	for id: Variant in per_item.keys():
		var c: Dictionary = per_item[id]
		var v: String = "PASS"
		if int(c["fail"]) > 0 or int(c["other"]) > 0:
			v = "FAIL"
		elif int(c["blocked"]) > 0:
			v = "BLOCKED"
		if int(c["pass"]) > 0 and (int(c["fail"]) > 0 or int(c["blocked"]) > 0 or int(c["other"]) > 0):
			conflicts.append(int(id))
		verdicts[int(id)] = v
		if v != "PASS":
			failed_items.append(int(id))
	for id: Variant in required:
		if not per_item.has(int(id)):
			missing_items.append(int(id))
	failed_items.sort()
	missing_items.sort()
	conflicts.sort()
	var ok: bool = errors.is_empty() and failed_items.is_empty() \
			and missing_items.is_empty() and conflicts.is_empty()
	return {"ok": ok, "item_verdicts": verdicts, "failed_items": failed_items,
			"missing_items": missing_items, "conflicts": conflicts,
			"required_items": required.duplicate()}


## Item 15 (M6-2C-06 §2.3): the sender's cross-zone share answer must be
## the protocol's success ({ok:true, offer_id:"..."}) — any error response
## (even a well-formed one) cannot prove the cross-zone rule.
static func share_offer_ok(ev: Dictionary) -> bool:
	if ev.is_empty() or not bool(ev.get("ok", false)):
		return false
	if int(ev.get("code", -1)) != 0:
		return false
	var payload: Variant = ev.get("payload", null)
	if typeof(payload) != TYPE_DICTIONARY:
		return false
	var d: Dictionary = payload
	return bool(d.get("ok", false)) \
			and not str(d.get("offer_id", "")).is_empty()


## Item 18 (M6-2C-06 §2.3): a repeated name must be refused as ambiguous —
## the server's line "party: target not found or ambiguous" (runtime code
## 52 on the HTTP surface; over the WebSocket pipeline Nakama replaces
## every runtime code with RUNTIME_FUNCTION_EXCEPTION=7, so the message
## is the discriminator and the code must be one of those two). A success
## or any other error does not prove the ambiguity rule.
static func invite_refused_ambiguous(ev: Dictionary) -> bool:
	if ev.is_empty() or bool(ev.get("ok", false)):
		return false
	var code: int = int(ev.get("code", -1))
	if code != 52 and code != 7:
		return false
	return str(ev.get("error", "")).contains("target not found or ambiguous")


## Item 16 (M6-2C-06 §2.2): the accepter's OWN get_quests record must hold
## the target quest as ACTIVE with zero progress. The real DTO omits
## `progress` when it is empty (omitempty) — an absent map means zero; a
## missing record, another quest, a non-active state or any non-zero
## counter fails.
static func quest_starts_at_zero(snap: Dictionary, quest_id: String) -> Dictionary:
	if not bool(snap.get("ok", false)):
		return {"ok": false, "error": "get_quests falló: %s" % str(snap.get("error", ""))}
	var entry: Dictionary = {}
	for e: Variant in snap.get("snapshot", []):
		if typeof(e) == TYPE_DICTIONARY \
				and str((e as Dictionary).get("quest_id", "")) == quest_id:
			entry = e
			break
	if entry.is_empty():
		return {"ok": false, "error": "sin registro de %s en get_quests" % quest_id}
	var state: String = str(entry.get("state", ""))
	if state != "active":
		return {"ok": false, "error": "%s en estado %s (esperado active)" % [quest_id, state]}
	var progress: Variant = entry.get("progress", {})
	if typeof(progress) != TYPE_DICTIONARY:
		return {"ok": false, "error": "progress ilegible en %s: %s" % [quest_id, str(progress)]}
	for k: Variant in (progress as Dictionary).keys():
		if int(progress[k]) != 0:
			return {"ok": false, "error": "progreso no cero en %s: %s" % [quest_id, str(progress)]}
	return {"ok": true, "note": "state=active progress=%s (cero) quest=%s" % [str(progress), quest_id]}


## Items 7/8 (M6-2C-06 §2.4): a status sample is valid when the member is
## online, not stale, in the expected zone, alive (health_q 1..255), its
## position is finite and at least two consecutive status frames were
## observed. The 2 Hz claim needs the sampled intervals themselves.
static func status_sample_ok(sample: Dictionary, want_zone: String) -> bool:
	if not bool(sample.get("online", false)) or bool(sample.get("stale", true)):
		return false
	if str(sample.get("zone", "")) != want_zone:
		return false
	var hq: int = int(sample.get("health_q", -1))
	if hq <= 0 or hq > 255:
		return false
	var pos: Variant = sample.get("pos", null)
	if typeof(pos) != TYPE_VECTOR3:
		return false
	var v: Vector3 = pos
	if not (is_finite(v.x) and is_finite(v.y) and is_finite(v.z)):
		return false
	if int(sample.get("seq_count", 0)) < 2:
		return false
	# the 2 Hz claim is judged from the sampled intervals themselves
	var intervals: Array = sample.get("intervals_ms", [])
	if not intervals.is_empty():
		var mean: float = mean_interval_ms(intervals)
		if mean < 300.0 or mean > 800.0:
			return false
	return true


## The sampled frame intervals' mean in ms (-1 when none was seen).
static func mean_interval_ms(intervals: Array) -> float:
	if intervals.is_empty():
		return -1.0
	var total: float = 0.0
	for iv: Variant in intervals:
		total += float(iv)
	return total / float(intervals.size())


## A prompt title must show the player's display name and never an
## internal cr_ id (M6-2C-06 §2.4).
static func title_shows_name(title: String, display_name: String) -> bool:
	return title.contains(display_name) and not title.contains("cr_")


## The report (probe "party_live"): role, run batch, build, findings and
## the computed verdict. [param do_quit] false persists evidence WITHOUT
## exiting (the invitee holds itself alive until the orchestrator kills it).
func _write_report(success: bool, do_quit: bool = true) -> void:
	var verdict: Dictionary = evaluate_report(_role, _findings, _errors)
	var ok: bool = success and bool(verdict.get("ok", false))
	var report: Dictionary = {
		"probe": "party_live",
		"role": _role,
		"run_id": _config.e2e_run if _config != null else "",
		"build": BuildInfo.build_id(),
		"ts": int(Time.get_unix_time_from_system()),
		"ok": ok,
		"errors": _errors,
		"steps": _steps,
		"findings": _findings,
		"item_verdicts": verdict.get("item_verdicts", {}),
		"failed_items": verdict.get("failed_items", []),
		"missing_items": verdict.get("missing_items", []),
		"conflicts": verdict.get("conflicts", []),
		"required_items": verdict.get("required_items", []),
		"screenshots": _shots,
		"zone_final": str(_online._zone_id),
		"char_ref": _own_ref,
		"device_id": _config.device_id if _config != null else "",
		"display_name": _config.display_name if _config != null else "",
	}
	if _config == null or _config.e2e_report.is_empty():
		# no file asked for: the exit status still follows the verdict
		# (a FAIL finding must never exit0 just because nothing was written)
		if do_quit:
			get_tree().quit(0 if ok else 1)
		return
	var file: FileAccess = FileAccess.open(_config.e2e_report, FileAccess.WRITE)
	if file == null:
		push_error("[Probe] no se pudo escribir %s" % _config.e2e_report)
		if do_quit:
			get_tree().quit(1)
		return
	file.store_string(JSON.stringify(report, "  "))
	file.close()
	print("[Probe] informe escrito: role=%s ok=%s findings=%d failed=%s missing=%s" % [_role,
			str(ok), _findings.size(), str(verdict.get("failed_items", [])),
			str(verdict.get("missing_items", []))])
	if do_quit:
		if ok:
			get_tree().quit(0)
		else:
			get_tree().quit(1)
