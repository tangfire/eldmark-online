package game

// Who counts inside a fort's capture circle: the pure port of
// scripts/shared/war/fortress_presence.gd (docs/fortress.md section 1.2).

const (
	// PresenceInputTimeoutTicks: no real input for 60 s stops counting.
	PresenceInputTimeoutTicks int64 = 3600
	// PresenceFloorMarginM is how far below the circle center feet may be.
	PresenceFloorMarginM = 1.0
)

// PresenceCandidate is one player considered for the circle (NPCs never
// count; a side that is not a realm is ignored).
type PresenceCandidate struct {
	// NetID is the slice's addition (the original candidate carries no id;
	// the scoreboard and the capture reward need it).
	NetID         uint16
	Realm         int
	Feet          Vec3
	Alive         bool
	Downed        bool // slice: players are never downed; kept for the port
	Connected     bool
	LastInputTick int64
}

// CountPresence returns the per-realm counts (index 0 = the Hollow, always 0).
func CountPresence(def FortressDefinition, center Vec3, radius float64,
	cands []PresenceCandidate, tick int64) [4]int {
	var counts [4]int
	for _, c := range cands {
		if IsPresent(def, center, radius, c, tick) {
			counts[c.Realm]++
		}
	}
	return counts
}

// IsPresent reports whether a candidate counts in the circle: a live,
// connected realm player with a real input in the last 60 s and their feet in
// the cylinder.
func IsPresent(def FortressDefinition, center Vec3, radius float64, c PresenceCandidate, tick int64) bool {
	if c.Realm < 1 || c.Realm > 3 {
		return false
	}
	if !c.Alive || c.Downed || !c.Connected {
		return false
	}
	if tick-c.LastInputTick >= PresenceInputTimeoutTicks {
		return false
	}
	return IsInsideCylinder(center, radius, def.CircleHeightM, c.Feet)
}

// IsInsideCylinder: horizontal distance <= radius and feet.y in
// [center.y - 1, center.y + height) (the edge of the radius and of the base
// count as inside; the ceiling does not).
func IsInsideCylinder(center Vec3, radius, height float64, feet Vec3) bool {
	dx := feet.X - center.X
	dz := feet.Z - center.Z
	if dx*dx+dz*dz > radius*radius {
		return false
	}
	return feet.Y >= center.Y-PresenceFloorMarginM && feet.Y < center.Y+height
}
