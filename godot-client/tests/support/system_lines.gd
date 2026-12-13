class_name SystemLines
extends RefCounted
## Reads the system chat lines out of raw packets: since protocol 8 they are a NOTICE with the CHAT code
## (they used to be a CHAT_MESSAGE on the system channel). Tests that look at what the server said to a player use it.


## The NOTICE of [param bytes] if it is a system chat line, else null.
static func notice_of(bytes: PackedByteArray) -> NetMessages.Notice:
	if NetMessages.peek_type(bytes) != NetProtocol.MSG_NOTICE:
		return null
	var notice: NetMessages.Notice = NetMessages.Notice.decode(bytes)
	if notice == null or notice.code != NetProtocol.NoticeCode.CHAT:
		return null
	return notice


## The texts of the system lines among [param packets] (legacy.text ones; other messages give their key and values).
static func texts(packets: Array) -> PackedStringArray:
	var found := PackedStringArray()
	for bytes: PackedByteArray in packets:
		var notice: NetMessages.Notice = notice_of(bytes)
		if notice != null:
			found.append(text_of(notice))
	return found


## The text of [param notice]: that of a legacy.text message, or the description of any other one.
static func text_of(notice: NetMessages.Notice) -> String:
	if notice.block.message_id == ServerMessages.LEGACY_TEXT:
		return notice.block.first_text()
	return ServerMessages.describe(notice.block)
