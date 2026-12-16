package game

import (
	"math"
	"testing"
)

// M6-1B phase C: shared collision queries for the keep tower (concave
// proxy), the fort gate's owner/broken layers, and the NPC path — the same
// CharState.Simulate line every entity in World.Step runs.

// TestTowerRouteBlocked: the keep tower (concave mesh exported as its AABB
// envelope) stops the audit's tower route. Godot's exact surface at x=0 is
// z≈-4.49 (audit endpoint -4.892 for the capsule center); the AABB face at
// z=-4.859 stops the center at≈-5.26 — the window pins "blocked before the
// tower, not absurdly early" and documents the proxy's bound.
func TestTowerRouteBlocked(t *testing.T) {
	end := runRoute(Vec3{0, 10.2, -6}, 32768, 144)
	if end.Pos.Z > -4.6 {
		t.Errorf("end z = %.3f, walked into/through the tower (want blocked≈ -5.26)", end.Pos.Z)
	}
	if end.Pos.Z < -5.8 {
		t.Errorf("end z = %.3f, stopped absurdly early (AABB face is -4.859)", end.Pos.Z)
	}
	if math.Abs(end.Pos.Y-10.2) > 0.2 {
		t.Errorf("end y = %.3f, want courtyard ground", end.Pos.Y)
	}
}

// gateSlide runs one SlideCapsuleEx step at the west gate opening and
// reports whether the capsule was pushed back from the closed gate plane.
func gateSlide(realm int, gate *GateBlocker) (Vec3, Vec3) {
	arena, err := VadoArena()
	if err != nil {
		panic(err)
	}
	// Just east of the gate box (gate at x=-20, half0.25), pushing west.
	pos := Vec3{-19.4, 10.2, 0}
	vel := Vec3{-5, 0, 0}
	arena.Geometry.SlideCapsuleEx(&pos, &vel, realm, gate)
	return pos, vel
}

// TestGateRealmRules mirrors FortGate.layers_for through the collision
// query: neutral closed stops every realm, an owned gate stops only the
// enemy, broken opens for everyone, and realm-less NPCs (no realm bit in
// the player mask) always pass.
func TestGateRealmRules(t *testing.T) {
	cases := []struct {
		name      string
		realm     int
		gate      *GateBlocker
		wantBlock bool
	}{
		{"neutral stops realm1", 1, nil, true},
		{"neutral stops realm2", 2, &GateBlocker{Owner: 0}, true},
		{"owner passes own gate", 1, &GateBlocker{Owner: 1}, false},
		{"enemy stopped by owner", 2, &GateBlocker{Owner: 1}, true},
		{"broken opens for enemy", 2, &GateBlocker{Owner: 1, Broken: true}, false},
		{"NPC passes neutral gate", 0, nil, false},
		{"NPC passes owned gate", 0, &GateBlocker{Owner: 2}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, vel := gateSlide(tc.realm, tc.gate)
			blocked := vel.X == 0 // pushout cancelled the westward velocity
			if blocked != tc.wantBlock {
				t.Errorf("blocked = %v, want %v (vel=%v)", blocked, tc.wantBlock, vel)
			}
		})
	}
}

// TestGateViewBodyNeverBlocks: with the gate open for this realm, NOTHING
// at the opening pushes — the Vista view body (structure layer8, outside
// the player mask) must not block even though it shares the gate's
// transform.
func TestGateViewBodyNeverBlocks(t *testing.T) {
	pos, vel := gateSlide(1, &GateBlocker{Owner: 1})
	if vel.X != -5 || pos.X != -19.4 {
		t.Errorf("owner path pushed (pos=%v vel=%v): the Vista view body blocks?", pos, vel)
	}
}

// TestWorldStepSharesGeometryPath proves the single simulation line: a
// player driven east through World.Step stops at the real east palisade
// (the same capsule query the NPCs run).
func TestWorldStepSharesGeometryPath(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	probe := w.SpawnPlayer("WallProbe", Vec3{16, 10.2, 5}, -math.Pi/2, 1)
	id := probe.NetID
	// The audit's east-wall route: yaw3/4 turn, FORWARD (+x at that yaw).
	east := Input{Tick: 1, MoveY: 127, Yaw: 49152}
	for tick := uint32(1); tick <= 120; tick++ {
		in := east
		in.Tick = tick
		w.Step(tick, map[uint16]Input{id: in})
	}
	e := w.entities[id]
	if e == nil {
		t.Fatal("entity vanished")
	}
	if e.Char.Pos.X < 19.25 || e.Char.Pos.X > 19.45 {
		t.Errorf("player end x = %.3f, want blocked at ≈19.346 (palisade)", e.Char.Pos.X)
	}
	if math.Abs(e.Char.Pos.Y-10.2) > 0.2 {
		t.Errorf("player y = %.3f, want ground", e.Char.Pos.Y)
	}
}

// TestNPCChaseBlockedByWall: an NPC aggroed on a player standing beyond
// the east palisade must walk toward it and stop at the real wall — the
// anti-ghost proof that the brain rides the shared geometry query (its
// input reaches the same CharState.Simulate line as players).
func TestNPCChaseBlockedByWall(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	// Player behind the wall (no LoS in the slice: the brain still sees it
	// through the wall — documented limitation — and that is exactly what
	// makes it try to cross).
	w.SpawnPlayer("Lure", Vec3{22, 10.2, 5}, 0, 1)
	// NPC in the courtyard facing east,8 m from the lure (inside16 m vision).
	chaser := w.SpawnNpc("WallChaser", BanditSwordsman(), Vec3{14, 10.2, 5}, -math.Pi/2, 2)
	npcID := chaser.NetID

	var lastX float64 = 14
	for tick := uint32(1); tick <= 240; tick++ {
		w.Step(tick, map[uint16]Input{})
		npc := w.entities[npcID]
		if npc == nil {
			t.Fatal("NPC vanished")
		}
		lastX = npc.Char.Pos.X
	}
	if lastX > 19.6 {
		t.Errorf("NPC x = %.3f: walked THROUGH the palisade (ghosting)", lastX)
	}
	if lastX < 14.5 {
		t.Errorf("NPC x = %.3f, never chased (no shared-path movement)", lastX)
	}
}
