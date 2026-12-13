class_name RejectTexts
extends RefCounted
## Fixed English operator texts of the rejects sent before the client's version is known (docs/localization.md
## 7.4). They carry no message block, so any client of any version can read why it was turned away. TEC-58
## extends this file with the rest of the operator texts.


## Text of [param result] if it is a pre-version reject, or an empty string for any other result.
static func pre_version_text(result: int) -> String:
	match result:
		NetProtocol.Result.VERSION:
			return "Incompatible game version: update the client"
		NetProtocol.Result.MALFORMED:
			return "Malformed connection message"
	return ""
