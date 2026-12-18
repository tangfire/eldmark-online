extends TestCase
## M6-1A §4.3: the old-session release callbacks of [OnlineMain]
## ([method OnlineMain._free_old_session_if] and the deferred half). Both
## the disconnected one-shot and the two-second fallback timer of a finished
## switch call the same id-based release; the m6 success log once showed
## "Lambda capture at index0 was freed" when the lambdas captured the
## session object itself. These tests pin the five required scenarios at the
## logic level: double release in either order, the stale timer of a rapid
## A→B→A, a late callback racing a new stash, and an owner freed with the
## deferred release still pending.

var _owned: Array[Node] = []


func after_each() -> void:
	for node: Node in _owned:
		if is_instance_valid(node):
			node.free()
	_owned.clear()


## Stashes a fake old session (client + transport + controller + entities,
## exactly the four nodes _free_old_session walks) and returns the client.
func _stash(online: OnlineMain) -> NetClient:
	var client: NetClient = NetClient.new()
	var transport: NetTransport = NetTransport.new()
	var controller: LocalPlayerController = LocalPlayerController.new()
	var entities: Node3D = Node3D.new()
	_owned.append(client)
	_owned.append(transport)
	_owned.append(controller)
	_owned.append(entities)
	# Parented like the real session nodes (_create_session_nodes): freeing
	# the owner cascades to them, and _free_old_session's remove_child path
	# runs for real.
	online.add_child(client)
	online.add_child(transport)
	online.add_child(controller)
	online.add_child(entities)
	online._old_client = client
	online._old_transport = transport
	online._old_controller = controller
	online._old_entities = entities
	return client


## Calls the release the way the disconnected callback / timer do, then
## flushes the deferred half (one process frame).
func _release(online: OnlineMain, id: int) -> void:
	online._free_old_session_if(id)
	await wait_process_frames(1)


func test_disconnect_first_then_timeout_releases_once() -> void:
	var online: OnlineMain = OnlineMain.new()
	_owned.append(online)
	var oc: NetClient = _stash(online)
	var id: int = oc.get_instance_id()
	# The disconnect one-shot frees it…
	await _release(online, id)
	assert_false(is_instance_valid(oc), "the old client was freed")
	assert_null(online._old_client, "the stash was cleared")
	assert_null(online._old_transport, "the whole stash was cleared")
	# …and the two-second fallback arriving afterwards is a no-op (no
	# script error, nothing to free).
	await _release(online, id)
	assert_null(online._old_client, "the second release changed nothing")


func test_timeout_first_then_late_disconnect_is_noop() -> void:
	var online: OnlineMain = OnlineMain.new()
	_owned.append(online)
	var oc: NetClient = _stash(online)
	var id: int = oc.get_instance_id()
	# The fallback timer frees it first…
	await _release(online, id)
	assert_false(is_instance_valid(oc), "the old client was freed")
	# …and a disconnect that still reaches us afterwards must not touch the
	# (now empty) stash.
	await _release(online, id)
	assert_null(online._old_client, "the late disconnect changed nothing")


func test_rapid_switch_stale_timer_spares_the_new_stash() -> void:
	var online: OnlineMain = OnlineMain.new()
	_owned.append(online)
	var old_a: NetClient = _stash(online)
	var id_a: int = old_a.get_instance_id()
	await _release(online, id_a)
	assert_false(is_instance_valid(old_a), "switch1's old session was freed")
	# A→B→A: switch2 stashes ITS old session before switch1's timer fires.
	var old_b: NetClient = _stash(online)
	var id_b: int = old_b.get_instance_id()
	await _release(online, id_a) # switch1's stale two-second fallback
	assert_true(is_instance_valid(old_b), "the new stash survived the stale timer")
	assert_not_null(online._old_client, "the new stash is still stashed")
	assert_eq(online._old_client.get_instance_id(), id_b,
			"the stash is still switch2's session")


func test_late_callback_racing_a_new_stash_spares_it() -> void:
	var online: OnlineMain = OnlineMain.new()
	_owned.append(online)
	var old_a: NetClient = _stash(online)
	var id_a: int = old_a.get_instance_id()
	# The release passes its id check and queues the deferred half, but a
	# rapid follow-up switch replaces the stash before the deferred runs.
	online._free_old_session_if(id_a)
	var old_b: NetClient = _stash(online)
	var id_b: int = old_b.get_instance_id()
	await wait_process_frames(1) # deferred half flushes now
	assert_true(is_instance_valid(old_a),
			"the deferred release must not free the replaced stash's target")
	assert_true(is_instance_valid(old_b), "the new stash survived")
	assert_eq(online._old_client.get_instance_id(), id_b,
			"the stash is still switch2's session")
	# old_a stays a child of the owner; after_each frees the owner and with
	# it everything still attached.


func test_owner_freed_with_release_pending_is_dropped_silently() -> void:
	var online: OnlineMain = OnlineMain.new()
	_owned.append(online)
	var oc: NetClient = _stash(online)
	var id: int = oc.get_instance_id()
	online._free_old_session_if(id) # deferred half queued
	# The player quits mid-switch: the owner goes away before the flush.
	_owned.erase(online) # drop it from cleanup first (typed-array safety)
	online.free()
	await wait_process_frames(1)
	assert_false(is_instance_valid(oc),
			"the freed owner's stash nodes are released with it")
