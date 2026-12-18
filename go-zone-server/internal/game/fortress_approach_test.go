package game

import "testing"

// TestFortressApproachRoute walks the m6 fortress approach: the capture
// circle (-8.5,10.25,0) sits west of the keep, so the driver waypoints
// north of the tower — direct steering from the east courtyard pins
// due-west against the keep's east wall (run22: stopped at x=4.89,z=1.5).
// Verified on the Godot side by the m6 graphical run (the same three legs
// in e2e_driver.gd _run_fortress_phase).
func TestFortressApproachRoute(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	p := w.SpawnPlayer("Approach", 1, Vec3{19, 10.2, -2}, 0, 1)
	legs := []struct {
		to   Vec3
		yaw  uint16
		tick int
	}{
		{Vec3{6, 10.2, -6.3}, 0, 0},        // north-west toward the transit line
		{Vec3{-6, 10.2, -6.3}, 16384, 0},   // due west north of the keep
		{Vec3{-8.5, 10.25, 1.5}, 32768, 0}, // south to the captain spot
	}
	_ = legs
	// Walk each leg with per-tick re-aim (yaw computed from the position).
	tick := uint32(0)
	waypoints := []Vec3{{6, 10.2, -6.3}, {-6, 10.2, -6.3}, {-8.5, 10.25, 1.5}}
	for wi, wp := range waypoints {
		start := w.entities[p.NetID].Char.Pos
		for i := 0; i < 2400; i++ {
			tick++
			pos := w.entities[p.NetID].Char.Pos
			dx, dz := wp.X-pos.X, wp.Z-pos.Z
			if dx*dx+dz*dz <= 1.0*1.0 {
				break
			}
			// yaw so that forward = (-sin, -cos) points at wp:
			// forward.x = -sin(yaw) = dx/len, forward.z = -cos(yaw) = dz/len
			yaw := yawToward(pos, wp)
			w.Step(tick, map[uint16]Input{p.NetID: {Tick: tick, MoveY: 127, Yaw: quantizeYaw(yaw)}})
			if i == 2399 {
				end := w.entities[p.NetID].Char.Pos
				t.Fatalf("leg %d (%v -> %v) timed out at (%.3f,%.3f,%.3f) start=(%.3f,%.3f,%.3f)",
					wi, start, wp, end.X, end.Y, end.Z, start.X, start.Y, start.Z)
			}
		}
		end := w.entities[p.NetID].Char.Pos
		t.Logf("leg %d ok: (%.3f,%.3f,%.3f) -> (%.3f,%.3f,%.3f)", wi, start.X, start.Y, start.Z, end.X, end.Y, end.Z)
	}
	final := w.entities[p.NetID].Char.Pos
	dd := final.Sub(Vec3{-8.5, 10.25, 1.5})
	if dd.Length() > 1.0 {
		t.Errorf("final (%.3f,%.3f,%.3f) not at the captain spot", final.X, final.Y, final.Z)
	}
}
