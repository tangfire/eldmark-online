package game

import (
	"math"
	"testing"
)

// M6-1B collision tests: the exported vado_gris geometry must reproduce the
// audit's measured Godot endpoints (root M6-1B-MOVEMENT-AUDIT.md) through
// the real CharState.Simulate path — ramps climbed to the walkway, walls
// and crates blocking, the unobstructed path unchanged.

func mustVadoArena(t *testing.T) *Arena {
	t.Helper()
	arena, err := VadoArena()
	if err != nil {
		t.Fatalf("VadoArena: %v", err)
	}
	return &arena
}

// TestCollisionGeometryLoads pins the exported fixture: format/version
// validation plus the shape inventory the queries rely on.
func TestCollisionGeometryLoads(t *testing.T) {
	g, err := VadoGeometry()
	if err != nil {
		t.Fatalf("VadoGeometry: %v", err)
	}
	if len(g.boxes) < 400 {
		t.Fatalf("boxes = %d, want the exported fort/walls/crates", len(g.boxes))
	}
	if len(g.cylinders) == 0 {
		t.Fatal("no cylinders (posts) loaded")
	}
	if g.concaveCount != 3 {
		t.Fatalf("concave shapes = %d, want3 (keep tower + two bridges)", g.concaveCount)
	}
	if g.heightfield.Width != 321 || g.heightfield.Depth != 321 {
		t.Fatalf("heightfield %dx%d, want321x321", g.heightfield.Width, g.heightfield.Depth)
	}
	// Wrong format/version must be refused (the Go loader and the exporter
	// evolve together through these constants).
	if _, err := LoadCollisionGeometry([]byte(`{"format":"nope","version":1}`)); err == nil {
		t.Fatal("bad format accepted")
	}
	if _, err := LoadCollisionGeometry([]byte(`{"format":"tickfire-collision","version":99}`)); err == nil {
		t.Fatal("bad version accepted")
	}
}

// TestFloorAtAuditPoints checks the floor probe at the audit's fixed
// coordinates: courtyard ground, the walkway top (y=13.55) and the ramp
// slope rising north.
func TestFloorAtAuditPoints(t *testing.T) {
	g := mustVadoArena(t).Geometry

	// Courtyard ground (the audit's unobstructed path runs at y=10.2).
	for _, pt := range [][2]float64{{0, -6}, {10, -2}, {14, -14}, {-15, -9}} {
		y, n, ok := g.FloorAt(pt[0], pt[1], 10.5, FloorSnap)
		if !ok {
			t.Fatalf("no floor at %v", pt)
		}
		if math.Abs(y-10.2) > 0.15 {
			t.Errorf("floor at %v = %.3f, want ~10.2", pt, y)
		}
		if n.Y < 0.99 {
			t.Errorf("ground normal at %v = %v, want up", pt, n)
		}
	}

	// Walkway top: box slab at z=±18.77, top y=13.55 (audit endpoint y).
	for _, z := range []float64{18.77, -18.77} {
		y, _, ok := g.FloorAt(0, z, 13.6, FloorSnap)
		if !ok || math.Abs(y-13.55) > 0.01 {
			t.Errorf("walkway floor at z=%.2f = %.3f (ok=%v), want13.55", z, y, ok)
		}
	}

	// Ramp surface: rises from ground at its south (low) end to the walkway
	// height at its north (high) end; the normal tilts toward +z.
	samples := []struct {
		z, want float64
	}{
		{-11.0, 10.25}, // just onto the slope (low end)
		{-14.0, 11.5},  // midpoint
		{-17.5, 13.1},  // near the top
	}
	for _, s := range samples {
		// Probe from above the walkway height: FloorAt returns the highest
		// surface in reach, which on the ramp is the slope itself.
		y, n, ok := g.FloorAt(7, s.z, 14.0, FloorSnap)
		if !ok {
			t.Fatalf("no ramp floor at z=%.1f", s.z)
		}
		if math.Abs(y-s.want) > 0.35 {
			t.Errorf("ramp floor at z=%.1f = %.3f, want ~%.2f", s.z, y, s.want)
		}
		if n.Y < 0.85 {
			t.Errorf("ramp normal at z=%.1f = %v, want mostly up", s.z, n)
		}
	}
	// The slope rises northward: y increases as z decreases.
	hi, _, _ := g.FloorAt(7, -17.5, 14.0, FloorSnap)
	lo, _, _ := g.FloorAt(7, -11.0, 11.0, FloorSnap)
	if hi <= lo+1.5 {
		t.Fatalf("ramp does not rise northward: top %.2f vs bottom %.2f", hi, lo)
	}
}

// TestSlideCapsuleBlocksAuditObstacles: the east palisade stops the capsule
// at the audit's measured x=19.346 (inner face19.747 minus radius0.4), the
// crate at (-15,-12.5) stops the box route, and the walkway slab does NOT
// block a grounded character walking underneath it.
func TestSlideCapsuleBlocksAuditObstacles(t *testing.T) {
	arena := mustVadoArena(t)

	// East palisade: push east from inside until contact.
	pos := Vec3{16, 10.2, 5}
	vel := Vec3{5, 0, 0} // full speed east
	for i := 0; i < 180; i++ {
		arena.Geometry.SlideCapsule(&pos, &vel)
		pos.X += vel.X * TickDelta
	}
	if pos.X < 19.25 || pos.X > 19.45 {
		t.Errorf("east wall stop x = %.3f, want ~19.346 (audit)", pos.X)
	}
	if math.Abs(pos.Y-10.2) > 0.15 {
		t.Errorf("y while sliding along the wall = %.3f, want ground", pos.Y)
	}

	// Crate Caja4 at (-15,10.73,-12.5): walking -z stops at its face.
	pos = Vec3{-15, 10.2, -9}
	vel = Vec3{0, 0, -5}
	for i := 0; i < 120; i++ {
		arena.Geometry.SlideCapsule(&pos, &vel)
		pos.Z += vel.Z * TickDelta
	}
	if pos.Z > -11.4 || pos.Z < -12.3 {
		t.Errorf("crate stop z = %.3f, want blocked at ~-11.9 (audit -11.925)", pos.Z)
	}
	// The rotated crate's face deflects the capsule west — the audit's
	// Godot endpoint is (-15.937, ..., -11.925), "blocked by the crate's
	// side": matching the deflection is the point, not staying on -15.
	if pos.X > -15.4 || pos.X < -16.1 {
		t.Errorf("crate stop x = %.3f, want deflected to ~-15.9 (audit -15.937)", pos.X)
	}

	// Under the walkway: a grounded capsule at courtyard height must not be
	// blocked by the slab overhead (its segment never reaches y=13.35).
	pos = Vec3{0, 10.2, -18.77}
	vel = Vec3{0, 0, -5}
	arena.Geometry.SlideCapsule(&pos, &vel)
	if vel.Z != -5 {
		t.Errorf("walkway slab blocked the capsule underneath: vel=%v", vel)
	}
}

// runRoute feeds the audit's fixed inputs through Simulate on the real
// geometry: start position, constant camera yaw, MoveY=+127 (forward).
func runRoute(start Vec3, yawU16 uint16, ticks int) CharState {
	arena, err := VadoArena()
	if err != nil {
		panic(err)
	}
	look := float64(yawU16) / 65536 * 2 * math.Pi
	c := CharState{Pos: start, Grounded: true, Yaw: look}
	for i := 0; i < ticks; i++ {
		in := Input{Tick: uint32(i + 1), MoveY: 127, Yaw: yawU16}
		c.Simulate(in, RestOutput(), arena)
	}
	return c
}

// TestCollisionRoutesMatchAuditEndpoints replays the audit's six measured
// routes (five supported in this phase; the keep tower is a concave mesh
// and lands in phase C) against the Go simulation.
func TestCollisionRoutesMatchAuditEndpoints(t *testing.T) {
	t.Run("north ramp to walkway", func(t *testing.T) {
		end := runRoute(Vec3{7, 10.2, -8}, 0, 144)
		if end.Pos.Y < 13.4 {
			t.Errorf("end y = %.3f, want on the walkway ~13.55 (audit Godot13.551)", end.Pos.Y)
		}
		if end.Pos.Z > -18.3 {
			t.Errorf("end z = %.3f, want past -18.3 (audit Godot -18.991)", end.Pos.Z)
		}
		if math.Abs(end.Pos.X-7) > 0.4 {
			t.Errorf("end x = %.3f, want stay on7", end.Pos.X)
		}
		if !end.Grounded {
			t.Error("not grounded on the walkway")
		}
	})
	t.Run("south ramp to walkway", func(t *testing.T) {
		end := runRoute(Vec3{7, 10.2, 8}, 32768, 144)
		if end.Pos.Y < 13.4 {
			t.Errorf("end y = %.3f, want on the walkway ~13.55 (audit Godot13.551)", end.Pos.Y)
		}
		if end.Pos.Z < 18.3 {
			t.Errorf("end z = %.3f, want past18.3 (audit Godot18.991)", end.Pos.Z)
		}
		if math.Abs(end.Pos.X-7) > 0.4 {
			t.Errorf("end x = %.3f, want stay on7", end.Pos.X)
		}
	})
	t.Run("unobstructed path", func(t *testing.T) {
		end := runRoute(Vec3{10, 10.2, -2}, 0, 60)
		if math.Abs(end.Pos.Z-(-6.763)) > 0.3 {
			t.Errorf("end z = %.3f, want ~-6.763 (audit, both engines)", end.Pos.Z)
		}
		if math.Abs(end.Pos.X-10) > 0.3 {
			t.Errorf("end x = %.3f, want ~10", end.Pos.X)
		}
		if math.Abs(end.Pos.Y-10.2) > 0.2 {
			t.Errorf("end y = %.3f, want ground ~10.2", end.Pos.Y)
		}
	})
	t.Run("east palisade blocks", func(t *testing.T) {
		end := runRoute(Vec3{16, 10.2, 5}, 49152, 90)
		if end.Pos.X < 19.25 || end.Pos.X > 19.45 {
			t.Errorf("end x = %.3f, want ~19.346 (audit Godot blocked at19.346)", end.Pos.X)
		}
		if math.Abs(end.Pos.Y-10.2) > 0.2 {
			t.Errorf("end y = %.3f, want ground", end.Pos.Y)
		}
	})
	t.Run("crate blocks", func(t *testing.T) {
		end := runRoute(Vec3{-15, 10.2, -9}, 0, 60)
		if end.Pos.Z > -11.4 || end.Pos.Z < -12.3 {
			t.Errorf("end z = %.3f, want blocked at ~-11.9 (audit -11.925)", end.Pos.Z)
		}
		// The rotated crate deflects the capsule west, exactly like the
		// audit's measured Godot endpoint (-15.937, 10.201, -11.925).
		if end.Pos.X > -15.6 || end.Pos.X < -16.2 {
			t.Errorf("end x = %.3f, want ~-15.937 (audit Godot endpoint)", end.Pos.X)
		}
	})
	// The keep tower is a ConcavePolygonShape3D (804 verts): capsule-vs-mesh
	// pushout is phase C ("堡垒、箱子、城门、墙体和 NPC 共用碰撞查询").
}
