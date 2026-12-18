class_name LocalizeSocial
## Maps the social RPC server messages (the English server-side contract,
## nakama-server/social.go) to localized text. Each known message is a
## literal msgid so [code]l10n_extract.py[/code] picks it up; unknown or
## future messages pass through unchanged instead of breaking the UI.


static func server_text(msg: String) -> String:
	match msg:
		"player not found":
			return L10n.t("player not found", &"friends")
		"cannot use this action on yourself":
			return L10n.t("cannot use this action on yourself", &"friends")
		"character identity is incomplete":
			return L10n.t("character identity is incomplete", &"friends")
		"player is blocked; unblock them first":
			return L10n.t("player is blocked; unblock them first", &"friends")
		"players on opposing realms cannot become friends":
			return L10n.t("players on opposing realms cannot become friends", &"friends")
		"friend limit reached":
			return L10n.t("friend limit reached", &"friends")
		"block limit reached":
			return L10n.t("block limit reached", &"friends")
		"too many pending friend requests":
			return L10n.t("too many pending friend requests", &"friends")
		"friend request rate limited; try again shortly":
			return L10n.t("friend request rate limited; try again shortly", &"friends")
		"no pending friend request":
			return L10n.t("no pending friend request", &"friends")
		"player is not blocked":
			return L10n.t("player is not blocked", &"friends")
		"user mismatch":
			return L10n.t("user mismatch", &"friends")
	return msg
