package game

// Who can damage whom: the port of scripts/shared/war/faction_rules.gd
// (docs/combat.md section 5) over side codes (0 = the neutral Hollow,
// 1..3 = the realms), plus the structure damage multipliers of
// docs/fortress.md section 3.3. The slice zone is an RvR zone (the fort IS
// the contested front), so two different realms may damage each other; safe
// zones and respawn protection are not part of this slice.

// Side codes.
const (
	SideNeutral  = 0 // the Hollow, and anything without a faction
	SideVardheim = 1
	SideSolmarch = 2
	SideAskarra  = 3
)

// CanDamage reports whether an attacker of side a can damage a victim of
// side b: never within the same side; the Hollow is hostile to every realm
// and every realm to it; two realms damage each other (RvR zone). Codes
// outside 0..3 deal and receive nothing.
func CanDamage(a, b int) bool {
	if a < SideNeutral || a > SideAskarra || b < SideNeutral || b > SideAskarra {
		return false
	}
	if a == b {
		return false
	}
	return true
}

// Structure damage multipliers by damage type (CombatRules vs structures:
// slashing 0.35, piercing 0.2, blunt 1.0, elemental 0.6). The slice only
// defines the sword (type 0 = slashing); the table keeps the other entries
// for future weapon types.
func StructureDamageMultiplier(dtype uint8) float64 {
	switch dtype {
	case 0: // slashing
		return 0.35
	case 1: // piercing
		return 0.2
	case 2: // blunt
		return 1.0
	case 3: // elemental
		return 0.6
	default:
		return 1.0
	}
}
