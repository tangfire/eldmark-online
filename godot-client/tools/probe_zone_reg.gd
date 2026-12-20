class_name ProbeZoneReg
extends RefCounted
## Registers (and renews) a PROBE-owned zone id in Nakama's zone
## registry (M6-2C-05 §4). Two reasons the probe cannot borrow a real
## zone's id: presence is a FULL REPLACE per zone — an idle real zone
## posts its empty roster and would wipe the probe's members — and
## join_zone's explicit id is strict (unknown → hard error), while the
## probe's switch intent (markChatCharAuth) needs join_zone to accept
## ITS id. So the probe owns probe_a/probe_b: registered with a signed
## zone_heartbeat, renewed for as long as the probe runs.
##
## The record is LIVE but unattractive to implicit allocation:
## MaxPlayers=0 disables the capacity check for EXPLICIT joins (the
## probe needs them) while Sessions=[constant PROBE_SESSIONS] makes the
## allocator prefer any real zone. Acceptance clients must still pin
## their zones explicitly (documented in the e2e script).

## Sessions reported for a probe zone: any real zone beats it on the
## allocator's fewest-sessions rule.
const PROBE_SESSIONS: int = 999999

## One signed zone_heartbeat — registration and renewal are the same
## report with a fresh ts (the registry only tracks LastSeen).
static func beat(client: NakamaClient, session: NakamaSession,
		zone_id: String, host: String, port: int, key: String) -> Dictionary:
	var ts: int = int(Time.get_unix_time_from_system())
	var input: String = ProbeRpc.heartbeat_sig_input(zone_id, host, port,
			1, 0, PROBE_SESSIONS, 0, "live", ts)
	var sig: String = ProbeRpc.hmac_sha256_base64url(key.to_utf8_buffer(), input)
	var body: String = JSON.stringify({
		"zone_id": zone_id, "host": host, "port": port, "protocol": 1,
		"max_players": 0, "sessions": PROBE_SESSIONS, "tick": 0,
		"state": "live", "ts": ts, "sig": sig})
	# rpc_func_async already JSON.stringify's the payload for the HTTP
	# body — passing an object TEXT here, not a re-quoted copy of it
	# (double encoding made Nakama hand the handler a still-quoted
	# string, which json.Unmarshal rightly refused with code13)
	var res = await client.rpc_async(session, "zone_heartbeat", body)
	if res == null or (res is NakamaAsyncResult and res.is_exception()):
		return {"ok": false, "error": ProbeRpc.error_of(res)}
	return {"ok": true, "error": ""}
