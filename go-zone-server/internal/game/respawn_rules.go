package game

// Where a player may respawn: the port of scripts/shared/war/respawn_rules.gd
// (docs/fortress.md section 5). Pure: the server validates with it and picks
// the point; the slice has no client-side choice (respawn is server-timed).

// RespawnPoint is one marker: a camp (Realm set, Fortress empty), a fort
// marker (Fortress set, Realm0) or neither (never offered).
type RespawnPoint struct {
	Pos      Vec3
	Yaw      float64
	Realm    int
	Fortress string
}

// PointsFor returns the indices of the points where a player of realm may
// respawn at tick, in order. A camp marker is valid for its own realm; a fort
// marker is valid when the fort belongs to their realm, is GARRISONED and is
// not under attack. A fort missing from forts is not valid.
func PointsFor(realm int, points []RespawnPoint, forts map[string]*FortressState, tick int64) []int {
	var valid []int
	for i, p := range points {
		if IsPointValid(realm, p, forts, tick) {
			valid = append(valid, i)
		}
	}
	return valid
}

// IsPointValid reports whether one marker is valid for realm at tick.
func IsPointValid(realm int, p RespawnPoint, forts map[string]*FortressState, tick int64) bool {
	if realm < 1 || realm > 3 {
		return false
	}
	if p.Realm != 0 {
		return p.Realm == realm
	}
	if p.Fortress == "" {
		return false
	}
	st, ok := forts[p.Fortress]
	if !ok || st == nil {
		return false
	}
	return st.Owner == realm && st.Phase == PhaseGarrisoned && tick >= st.UnderAttackUntilTick
}

// RespawnPointFor picks the point a player of realm respawns at: the first
// valid fort marker (respawning at your own garrisoned fort is the reward),
// otherwise the realm's camp (the fallback the original uses when the
// requested point is no longer valid). ok=false when realm has no camp at
// all (callers keep the entity's spawn position then).
func RespawnPointFor(realm int, points []RespawnPoint, forts map[string]*FortressState,
	tick int64) (RespawnPoint, bool) {
	for _, i := range PointsFor(realm, points, forts, tick) {
		if points[i].Fortress != "" {
			return points[i], true
		}
	}
	for _, p := range points {
		if p.Realm == realm {
			return p, true
		}
	}
	return RespawnPoint{}, false
}
