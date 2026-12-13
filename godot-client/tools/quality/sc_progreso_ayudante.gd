extends RefCounted
## Quality capture bench, progreso step: the second client (headless), a party mate of the capture client.
##
## It enters the world, accepts any party invitation and obeys the orders the capture client writes to
## [code]<out>/ayudante_ordenes.txt[/code] (one per line, [code]<id> <order> [args][/code]; the orders are
## [code]tp x z[/code], [code]xp amount[/code], [code]level n[/code] and [code]stop[/code]). It writes the id of
## the last order it finished in [code]ayudante_hecho.txt[/code].

const MAX_SECONDS: float = 1500.0

var d: Variant


func run(drv: Variant) -> void:
	d = drv
	if not await d.enter_world():
		return
	var orders_path: String = d.out_dir.path_join("ayudante_ordenes.txt")
	var done_path: String = d.out_dir.path_join("ayudante_hecho.txt")
	var done: int = 0
	var end: int = Time.get_ticks_msec() + int(MAX_SECONDS * 1000.0)
	while Time.get_ticks_msec() < end:
		d.heal()
		var invitation: Variant = d.client.get_party().get_current_invitation()
		if invitation != null:
			d.client.send_party_response(invitation.inviter, true)
		var text: String = FileAccess.get_file_as_string(orders_path) if FileAccess.file_exists(orders_path) else ""
		for line: String in text.split("\n", false):
			var parts: PackedStringArray = line.strip_edges().split(" ", false)
			if parts.size() < 2 or int(parts[0]) <= done:
				continue
			done = int(parts[0])
			var stop: bool = await _obey(parts)
			var file: FileAccess = FileAccess.open(done_path, FileAccess.WRITE)
			file.store_string(str(done))
			file.close()
			if stop:
				return
		await d.wait(0.2)


func _obey(parts: PackedStringArray) -> bool:
	match parts[1]:
		"tp":
			await d.tp(float(parts[2]), float(parts[3]), 0.0, 0.0, NAN, 0.5)
		"xp":
			var amount: int = int(parts[2])
			var payload := PackedByteArray([0, 0, 0, 0])
			payload.encode_u32(0, amount)
			d.cmd(NetProtocol.DEBUG_XP_ADD, payload)
		"level":
			d.cmd(NetProtocol.DEBUG_LEVEL_SET, PackedByteArray([int(parts[2])]))
		"stop":
			return true
	return false
