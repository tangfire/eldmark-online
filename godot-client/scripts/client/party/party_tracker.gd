class_name PartyTracker
extends RefCounted
## Where the party mates are, for the compass, the minimap and the zone map (SOC-09, docs/social.md section 12.4).
## [br][br]
## [b]Two sources.[/b] A mate the client is drawing (inside the interest radius) is where its [RemotePlayerView] is, which is
## exact and smooth. A mate that is not drawn (farther than the interest radius, or not yet spawned) is where the
## last PARTY_STATUS put them, which arrives at 2 Hz even from the other end of the zone and is slid from one
## position to the next ([method PartyState.Member.get_smoothed_position]). So a mate 250 m away is still on the compass,
## the minimap and the map, in their place.
## [br][br]
## Pure data: it draws nothing. Client only.

## Kind of the [WorldMarker]s that [method markers] builds: the compass merges them with the other markers.
const MARKER_KIND: int = WorldMarker.Kind.PARTY
const ID_PREFIX: String = "party_"
## A mate dead or knocked down is drawn dimmed.
const DEAD_ALPHA: float = 0.45


## The mates of the party of [param client], except the local player, as
## [code]{"net_id": int, "name": String, "position": Vector3, "realm": int, "dead": bool, "drawn": bool}[/code].
## Mates whose position is not known yet (no PARTY_STATUS and not drawn) are left out. Empty without a party.
static func collect(client: NetClient, now_msec: int = Time.get_ticks_msec()) -> Array[Dictionary]:
	var result: Array[Dictionary] = []
	if not is_instance_valid(client):
		return result
	var party: PartyState = client.get_party()
	if party == null or not party.is_in_party():
		return result
	var own_id: int = client.get_net_id()
	var own_ref: String = client.get_party_char_ref()
	var realm: int = client.get_config().realm if client.get_config() != null else NetProtocol.Realm.NONE
	var world: RemoteWorld = client.get_remote_world()
	for member: PartyState.Member in party.get_members():
		# the local player is skipped by CharRef in Go mode (its net id is
		# display-only there) and by net id on the binary path (§3)
		if not member.char_ref.is_empty():
			if not own_ref.is_empty() and member.char_ref == own_ref:
				continue
		elif member.net_id == own_id:
			continue
		var view: RemotePlayerView = world.get_view(member.net_id) if world != null else null
		var drawn: bool = view != null and view.is_drawn()
		if not drawn and not member.has_status:
			continue
		result.append({
			"net_id": member.net_id,
			"name": member.display_name,
			"position": view.get_drawn_position() if drawn else member.get_smoothed_position(now_msec),
			"realm": realm,
			"dead": member.is_dead(),
			"drawn": drawn,
		})
	return result


## The same mates as [WorldMarker]s of kind [constant MARKER_KIND], for the compass.
static func markers(client: NetClient, now_msec: int = Time.get_ticks_msec()) -> Array[WorldMarker]:
	return markers_from(collect(client, now_msec))


## [WorldMarker]s for the entries of [method collect].
static func markers_from(entries: Array[Dictionary]) -> Array[WorldMarker]:
	var result: Array[WorldMarker] = []
	for entry: Dictionary in entries:
		var color: Color = UIPalette.faction_color_of_code(int(entry["realm"]))
		if bool(entry["dead"]):
			color.a = DEAD_ALPHA
		result.append(WorldMarker.make(StringName(ID_PREFIX + str(int(entry["net_id"]))), MARKER_KIND,
				String(entry["name"]), entry["position"], color, int(entry["realm"])))
	return result
