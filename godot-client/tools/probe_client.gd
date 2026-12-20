class_name ProbeClient
extends RefCounted
## One probe participant (M6-2C-04 E): a real Nakama session, a real
## character and a real chat socket — plus the bookkeeping the journey
## and its tests read:
## [br][br]
## [member inbox] every party/chat push this socket received (the
## report's "recipients" are DERIVED from it, never hardcoded);
## [member rpc_log] every RPC this client issued, in order — the
## lifecycle tests assert the first RPC is chat_presence and only after
## the socket opened (M6-2C-04 A).

var label: String = ""
var display_name: String = ""
var device_id: String = ""
var zone_id: String = ""
var node: Node = null
var client: NakamaClient = null
var session: NakamaSession = null
var socket: NakamaSocket = null
var char_ref: String = ""
var character_id: String = ""
## true once the chat socket connected AND joined the stream — the
## backend refuses to send presence/chat RPCs before this (A).
var chat_open: bool = false
## The RPC ids issued on this client's behalf, in order.
var rpc_log: PackedStringArray = PackedStringArray()
## Pushed messages (party_*/quest_share_*/chat) received on the stream.
var inbox: Array = []


## Records one issued RPC (both real and fake backends log here).
func log_rpc(rpc_id: String) -> void:
	rpc_log.append(rpc_id)


## The first RPC issued, or "" when none.
func first_rpc() -> String:
	return rpc_log[0] if rpc_log.size() > 0 else ""
