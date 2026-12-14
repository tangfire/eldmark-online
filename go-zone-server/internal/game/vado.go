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
