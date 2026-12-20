extends SceneTree
## M6-2C-05 finding2 — the live half of the cross-language loop: start
## a REAL ProbeEndpoint (the fixed status lines), publish its fresh
## address to res://review_addr.txt for the Go driver, and pump until
## BOTH a valid pull (200) and a malformed request (400) have been
## answered — TestReview04GodotLive performs both against this address.
## Never reuses a previous address: a new port comes from listen(0).
##
##   godot --headless --path godot-client -s res://tools/check_endpoint.gd

var ep := ProbeEndpoint.new()

func _init() -> void:
	ep.zone_id = "z1"
	ep.set_sample("a", 190, 1.0)
	var address: String = ep.start()
	if address.is_empty():
		print("check_endpoint: listen failed")
		quit(1)
		return
	var f := FileAccess.open("res://review_addr.txt", FileAccess.WRITE)
	if f == null:
		print("check_endpoint: cannot write review_addr.txt")
		quit(1)
		return
	f.store_string(address)
	f.close()
	print("check_endpoint listening on ", address)

func _process(_delta: float) -> bool:
	ep.pump()
	if ep.rejects > 0 and ep.pulls > 0:
		print("real Godot endpoint pulls=", ep.pulls, " rejects=", ep.rejects)
		ep.close()
		quit(0)
		return true
	if Time.get_ticks_msec() > 30000:
		print("check_endpoint timeout: pulls=", ep.pulls, " rejects=", ep.rejects)
		ep.close()
		quit(1)
		return true
	return false
