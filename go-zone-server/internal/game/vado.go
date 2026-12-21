package game

import "math"

// Spawn placement for the real vado_gris map. Terrain3D heights were measured
// with the scene's own data (see architecture/SIMULATION.md): the fort
// courtyard plateau is 10.14-10.26 m across +/-20 m and the tower collision
// occupies roughly x in [-4,4], z in [-4,4].

// VadoDummyPos is the training dummy's spot on the plateau (z=-6 is also the
// client E2E driver's fallback detection coordinate).
func VadoDummyPos() Vec3 { return Vec3{X: 0, Y: 10.2, Z: -6} }

// VadoSpawns are the courtyard spawn points at floor height. All keep X=0
// (the e2e join helper asserts it) and sit at walking distance from the
// dummy: the tower's collision only exists above y=12, so the cells around
// the origin are walkable.
func VadoSpawns() []SpawnPoint {
	return []SpawnPoint{
		{Pos: Vec3{X: 0, Y: 10.2, Z: -4}, Yaw: 0}, // faces the dummy, 2 m away
		{Pos: Vec3{X: 0, Y: 10.2, Z: 4}, Yaw: 0},
		{Pos: Vec3{X: 0, Y: 10.2, Z: -10}, Yaw: 0},
		{Pos: Vec3{X: 0, Y: 10.2, Z: 10}, Yaw: math.Pi},
	}
}

// --- Fortress (M5 second domain) ------------------------------------------------------------
// Layout follows docs/zones/vado_gris.md relative geometry on the courtyard
// plateau: the tower at the origin area, the capture circle west of it, the
// gate in the west wall, guards around the circle, camps at the plateau
// corners (slice simplification: the original camps sit outside the fort
// wall, which this slice's bounded courtyard does not model).

// VadoFortID matches data/fortresses/vado_gris.tres (the client resolves the
// scene node and the display name by this id).
const VadoFortID = "vado_gris_fort"

// VadoFortDefinition is the .tres table (docs/fortress.md section 1.1).
func VadoFortDefinition() FortressDefinition {
	return FortressDefinition{
		ID:                   VadoFortID,
		DisplayName:          "Fuerte del Vado Gris",
		CaptureSeconds:       30,
		DecayAfterEmptySec:   5,
		CircleHeightM:        4,
		GateHealth:           9000,
		ConsolidationSeconds: 120,
		CaptainRespawnSec:    300,
		GuardRespawnSec:      180,
		UnderAttackSeconds:   30,
		GateRepairAfterSec:   300,
		ResetToNeutralSec:    0, // periodic reset is test-only in the original
	}
}

// VadoFortCircle is the CaptureCircle marker (radius 5 m, the only place the
// radius comes from; center x=-8.5 between gate and tower, ground level).
func VadoFortCircle() (center Vec3, radius float64) {
	return Vec3{X: -8.5, Y: 10.2, Z: 0}, 5
}

// VadoGate is the FortGate hit box: the west wall opening, 4 m wide, closed
// by default (docs/zones/vado_gris.md). The x matches the client scene
// exactly (Fuerte at the zone origin, FortGate at local x=-20), so the
// server's damage box and the client's visible gate are the same place.
func VadoGate() (center Vec3, half Vec3) {
	return Vec3{X: -20, Y: 10.2 + 1.25, Z: 0}, Vec3{X: 0.25, Y: 1.25, Z: 2}
}

// VadoCaptainSpawn is the CaptainSpawn marker (inside the circle; NPCs do
// not count in presence).
func VadoCaptainSpawn() Vec3 { return Vec3{X: -8.5, Y: 10.2, Z: 0} }

// VadoGuardSpawns / VadoGuardPosts live in patrol_routes.go: the four scene
// GuardSpawn markers (HollowSpawner1..4) with their facing and the patrol
// routes bound to the two east posts (M6-3A: the old slice placed four
// hand-picked points around the circle; the scene's real posts are the two
// gate corners (-14,±14) and the two east ramps (12,±12)).

// VadoCamps are the slice's per-realm camp respawn markers (always valid for
// their own realm; the original places them in front of the gates, outside
// the fort).
func VadoCamps() []RespawnPoint {
	// East half of the plateau: every camp stays >=16 m from the M5 bandit
	// post at (-14,-14) (its perception radius), so a respawn never lands
	// inside its aggro (the original camps sit outside the fort wall).
	return []RespawnPoint{
		{Pos: Vec3{X: 12, Y: 10.2, Z: -12}, Yaw: 0, Realm: SideVardheim},
		{Pos: Vec3{X: -2, Y: 10.2, Z: 14}, Yaw: math.Pi, Realm: SideSolmarch},
		{Pos: Vec3{X: 12, Y: 10.2, Z: 14}, Yaw: math.Pi / 2, Realm: SideAskarra},
	}
}

// VadoFortRespawnPoints tags the courtyard spawn markers as fort markers
// (valid only while the fort is garrisoned by their realm and not under
// attack); they sit outside the circle, like FuerteVadoGris1..4.
func VadoFortRespawnPoints() []RespawnPoint {
	pts := make([]RespawnPoint, 0, len(VadoSpawns()))
	for _, sp := range VadoSpawns() {
		pts = append(pts, RespawnPoint{Pos: sp.Pos, Yaw: sp.Yaw, Fortress: VadoFortID})
	}
	return pts
}

// VadoRespawnTable is camps first, then the fort markers (scene order of the
// original: camps then FuerteVadoGris1..4).
func VadoRespawnTable() []RespawnPoint {
	return append(VadoCamps(), VadoFortRespawnPoints()...)
}

// VadoFortressLayout is the marker set AddFortress wires for the served fort.
func VadoFortressLayout() FortressLayout {
	center, radius := VadoFortCircle()
	gateCenter, gateHalf := VadoGate()
	return FortressLayout{
		CircleCenter: center,
		CircleRadius: radius,
		GateCenter:   gateCenter,
		GateHalf:     gateHalf,
		CaptainSpawn: VadoCaptainSpawn(),
		GuardPosts:   VadoGuardPosts(),
	}
}
