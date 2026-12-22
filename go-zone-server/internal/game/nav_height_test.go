package game

import (
	"math"
	"testing"
)

// M6-3B.1: cross-floor navigation regression on the real VadoArena
// geometry. The north/south walkways are 2 m slabs at y=13.55 directly
// above the yard (y~10.24): the two floors share the same XZ projection
// and are ~3.3 m apart. The yard under the low half of a ramp slab has no
// capsule headroom and is not a walkable layer.

// stackedFloors returns the ground and walkway points with the same XZ
// projection under the north (sign<0) or south (sign>0) walkway, read from
// the nav layers of the cell at (7.5, sign*18.5).
func stackedFloors(t *testing.T, w *World, sign float64) (low, high Vec3) {
	t.Helper()
	ng := w.Arena.Geometry.nav()
	ng.mu.Lock()
	defer ng.mu.Unlock()
	gx := int(math.Floor(7.5 / NpcNavCellSize))
	gz := int(math.Floor(sign * 18.5 / NpcNavCellSize))
	c := ng.cell(gx, gz)
	if len(c.layers) != 2 {
		t.Fatalf("cell (%d,%d) at (7.5,%.1f) has %d layers, want 2 (yard + walkway)",
			gx, gz, sign*18.5, len(c.layers))
	}
	low = Vec3{X: 7.5, Y: c.layers[0].y, Z: sign * 18.5}
	high = Vec3{X: 7.5, Y: c.layers[1].y, Z: sign * 18.5}
	if low.Y > 10.5 || high.Y < 13.4 {
		t.Fatalf("unexpected stacked heights low=%.3f high=%.3f", low.Y, high.Y)
	}
	return low, high
}

// pathHasRampBand reports whether the path has any point on the ramp slope
// (the smoothed path may keep only the two ramp ends, so segments count).
func pathHasRampBand(path []Vec3) bool {
	for _, p := range path {
		if p.Y > 10.8 && p.Y < 13.3 {
			return true
		}
	}
	for i := 0; i+1 < len(path); i++ {
		a, b := path[i], path[i+1]
		steps := int(math.Ceil(horizontalDist(a, b) / 0.25))
		for s := 1; s < steps; s++ {
			f := float64(s) / float64(steps)
			y := a.Y + (b.Y-a.Y)*f
			if y > 10.8 && y < 13.3 {
				return true
			}
		}
	}
	return false
}

// TestNavStackedFloors covers the review's cross-floor failure:
//   - walkCheck no longer connects two stacked floors with (near) zero
//     horizontal distance;
//   - the A* path detours around the ramp and stays walkable (no
//     shortcut through the ramp side or under the low slab);
//   - the smoothed path is deterministic;
//   - a guard placed on the lower floor with a route goal on the walkway
//     walks up the ramp and advances the route only on the goal's floor;
//   - the reverse (walkway -> yard) works the same way.
func TestNavStackedFloors(t *testing.T) {
	for _, tc := range []struct {
		name string
		post int
		sign float64
	}{{"north", 2, -1}, {"south", 3, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			w := vadoNavWorld(t)
			low, high := stackedFloors(t, w, tc.sign)
			ng := w.Arena.Geometry.nav()
			ng.mu.Lock()
			direct := ng.walkCheck(low, high, 0, nil)
			directRev := ng.walkCheck(high, low, 0, nil)
			sameLow := ng.walkCheck(low, low, 0, nil)
			sameHigh := ng.walkCheck(high, high, 0, nil)
			nearHigh := Vec3{X: high.X + 0.35, Y: high.Y, Z: high.Z + 0.35}
			nearDirect := ng.walkCheck(low, nearHigh, 0, nil)
			nearDirectRev := ng.walkCheck(nearHigh, low, 0, nil)
			ng.mu.Unlock()
			if direct || directRev {
				t.Fatalf("walkCheck connects the stacked floors directly: low→high=%v high→low=%v", direct, directRev)
			}
			if nearDirect || nearDirectRev {
				t.Fatalf("walkCheck connects near-same-projection floors: %v/%v", nearDirect, nearDirectRev)
			}
			if !sameLow || !sameHigh {
				t.Fatalf("walkCheck rejects a same-floor zero-distance point: low=%v high=%v", sameLow, sameHigh)
			}
			if !ng.walkCheck(low, Vec3{X: low.X + 0.2, Y: low.Y, Z: low.Z - 0.2}, 0, nil) {
				t.Fatal("walkCheck rejects a short same-floor walk on the yard")
			}

			// detour path both ways, walkable and through the ramp
			for _, pair := range [][2]Vec3{{low, high}, {high, low}, {low, nearHigh}, {high, low}} {
				before := w.NavFailures()
				path := w.NavPath(pair[0], pair[1], 0)
				if w.NavFailures() != before {
					t.Fatalf("path %v→%v counted a navigation failure", pair[0], pair[1])
				}
				if len(path) < 3 {
					t.Fatalf("path %v→%v is not a detour (%d nodes: %v)", pair[0], pair[1], len(path), path)
				}
				pathWalkable(t, w, path, 0)
				if !pathHasRampBand(path) {
					t.Fatalf("path %v→%v never climbs the ramp: %v", pair[0], pair[1], path)
				}
				if horizontalDist(path[len(path)-1], pair[1]) > NpcNavGoalSnap {
					t.Fatalf("path ends %.2f m from the goal %v", horizontalDist(path[len(path)-1], pair[1]), pair[1])
				}
			}
			// determinism: fresh worlds produce identical paths
			w2 := vadoNavWorld(t)
			for _, pair := range [][2]Vec3{{low, high}, {high, low}, {low, nearHigh}} {
				p1 := w.NavPath(pair[0], pair[1], 0)
				p2 := w2.NavPath(pair[0], pair[1], 0)
				if len(p1) != len(p2) {
					t.Fatalf("non-deterministic path length %v→%v: %d vs %d", pair[0], pair[1], len(p1), len(p2))
				}
				for i := range p1 {
					if p1[i] != p2[i] {
						t.Fatalf("non-deterministic path node %d %v→%v: %v vs %v", i, pair[0], pair[1], p1[i], p2[i])
					}
				}
			}

			// upward: guard on the yard under the walkway, route goal on the
			// walkway (P1) -> walks the ramp and advances only at P1's floor
			posts := VadoGuardPosts()
			post := posts[tc.post]
			up := newCrossFloorGuard(t, w, post, low)
			b := up.Npc
			b.routeIndex = 1
			b.routeDir = 1
			b.State = NpcPatrol
			goalUp := post.Route[1]
			upTick := runCrossFloorPatrol(t, w, up, 1, goalUp, true)
			t.Logf("%s upward: advanced at tick %d pos=(%.2f,%.2f,%.2f) goal=(%.2f,%.2f,%.2f) searches=%d",
				tc.name, upTick.tick, upTick.pos.X, upTick.pos.Y, upTick.pos.Z, goalUp.X, goalUp.Y, goalUp.Z, w.NavSearches())

			// downward: guard on the walkway, route goal on the yard (P0)
			wDown := vadoNavWorld(t)
			down := newCrossFloorGuard(t, wDown, post, high)
			b = down.Npc
			b.routeIndex = 0
			b.routeDir = 1
			b.State = NpcPatrol
			goalDown := post.Route[0]
			downTick := runCrossFloorPatrol(t, wDown, down, 0, goalDown, false)
			t.Logf("%s downward: advanced at tick %d pos=(%.2f,%.2f,%.2f) goal=(%.2f,%.2f,%.2f) searches=%d",
				tc.name, downTick.tick, downTick.pos.X, downTick.pos.Y, downTick.pos.Z, goalDown.X, goalDown.Y, goalDown.Z, wDown.NavSearches())
		})
	}
}

func newCrossFloorGuard(t *testing.T, w *World, post GuardPost, at Vec3) *Entity {
	t.Helper()
	def := HollowGuard()
	def.Route = post.Route
	e := w.SpawnNpc("Hollow Guard", def, post.Pos, post.Yaw, 0)
	e.Char.Pos = at
	e.Char.Vel = Vec3{}
	e.Npc.stuckRef = at
	return e
}

type patrolAdvance struct {
	tick uint32
	pos  Vec3
}

// runCrossFloorPatrol steps the world until the guard leaves routeIndex
// `from` and asserts that it actually reached the goal's floor by walking
// the ramp (no jump, no forced reset, no stuck recovery, no nav failure).
func runCrossFloorPatrol(t *testing.T, w *World, e *Entity, from int, goal Vec3, upward bool) patrolAdvance {
	t.Helper()
	b := e.Npc
	var adv patrolAdvance
	jumps := 0
	rampSamples := 0
	stuckMax := 0
	var prev Vec3
	for tick := uint32(1); tick <= 1500; tick++ {
		prev = e.Char.Pos
		w.Step(tick, map[uint16]Input{})
		pos := e.Char.Pos
		if horizontalDist(prev, pos) > 0.5 || math.Abs(pos.Y-prev.Y) > 0.55 {
			jumps++
			t.Logf("tick=%d jump (%.2f,%.2f,%.2f)->(%.2f,%.2f,%.2f)", tick, prev.X, prev.Y, prev.Z, pos.X, pos.Y, pos.Z)
		}
		if pos.Y > 10.8 && pos.Y < 13.3 {
			rampSamples++
		}
		if b.stuckCount > stuckMax {
			stuckMax = b.stuckCount
		}
		if b.routeIndex != from {
			adv = patrolAdvance{tick: tick, pos: pos}
			break
		}
	}
	if adv.tick == 0 {
		t.Fatalf("guard never advanced from route index %d (pos=%v state=%d stuck=%d)", from, e.Char.Pos, b.State, b.stuckCount)
	}
	if math.Abs(adv.pos.Y-goal.Y) > NpcSameFloorTol {
		t.Fatalf("route advanced at tick %d on the wrong floor: pos=%v goal=%v (|dy|=%.2f > %.2f)",
			adv.tick, adv.pos, goal, math.Abs(adv.pos.Y-goal.Y), NpcSameFloorTol)
	}
	if upward && adv.pos.Y < 13.0 {
		t.Fatalf("upward advance not on the walkway: y=%.2f", adv.pos.Y)
	}
	if !upward && adv.pos.Y > 10.7 {
		t.Fatalf("downward advance not on the yard: y=%.2f", adv.pos.Y)
	}
	if rampSamples == 0 {
		t.Fatal("the guard never walked the ramp (no ramp-band samples): it did not use the cross-floor route")
	}
	if jumps > 0 {
		t.Errorf("jumps = %d, want 0", jumps)
	}
	if w.NpcTeleports() != 0 {
		t.Errorf("forced resets = %d, want 0", w.NpcTeleports())
	}
	if w.PatrolStuck() != 0 || stuckMax >= NpcMaxStuck {
		t.Errorf("stuck recovery fired (events=%d stuckMax=%d), want 0 / < %d", w.PatrolStuck(), stuckMax, NpcMaxStuck)
	}
	if w.NavFailures() != 0 {
		t.Errorf("nav failures = %d, want 0", w.NavFailures())
	}
	if w.NavSearches() == 0 {
		t.Error("no navigation search was made")
	}
	return adv
}

// TestNavHeightUnreachableGoal: a goal with no standable layer in reach
// (20 m above the walkway) fails cleanly: no path, one navigation failure,
// no panic and no search hang.
func TestNavHeightUnreachableGoal(t *testing.T) {
	w := vadoNavWorld(t)
	low, _ := stackedFloors(t, w, -1)
	before := w.NavFailures()
	if path := w.NavPath(low, Vec3{X: 7.5, Y: 20, Z: -18.5}, 0); len(path) != 0 {
		t.Fatalf("path to an empty layer above the map = %v, want none", path)
	}
	if w.NavFailures() != before+1 {
		t.Fatalf("nav failures = %d, want %d", w.NavFailures(), before+1)
	}
	if w.NavSearches() == 0 {
		t.Fatal("the failed query did not count a search")
	}
}

// TestNpcChaseAcrossFloors: the same XZ projection on two floors.
//   - yard_to_walkway: the guard under the walkway notices the player on
//     the walkway above (hearing), paths up the ramp, reaches the
//     walkway and hits;
//   - walkway_to_yard: the guard on the walkway chases the player below,
//     walks down the ramp and hits on the yard;
//   - moving_target: the player moves along the walkway while the guard
//     climbs: the guard replans on goal movement and still hits.
func TestNpcChaseAcrossFloors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		guardHigh  bool
		moving     bool
		expectMove bool
	}{
		{"yard_to_walkway", false, false, false},
		{"walkway_to_yard", true, false, false},
		{"moving_target_walkway", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := vadoNavWorld(t)
			low, high := stackedFloors(t, w, -1)
			def := HollowGuard()
			guardAt := low
			if tc.guardHigh {
				guardAt = high
			}
			e := w.SpawnNpc("Hollow Guard", def, guardAt, 0, 0)
			pl := w.SpawnPlayer("P", 1, high, 0, 0)
			if tc.guardHigh {
				pl.Char.Pos = low
				pl.Char.Vel = Vec3{}
			}
			if tc.moving {
				// player starts on the walkway directly above the guard and
				// walks 5.5 m along the walkway (still inside the 12 m leash
				// of the guard's post)
				pl.Char.Pos = high
				pl.Char.Vel = Vec3{}
			}
			dest := Vec3{X: 2.0, Y: high.Y, Z: high.Z}
			jumps := 0
			rampSamples := 0
			minSame := math.Inf(1)
			combat := false
			var hitTick uint32
			var hitGuard Vec3
			var prev Vec3
			for tick := uint32(1); tick <= 1800; tick++ {
				prev = e.Char.Pos
				inputs := map[uint16]Input{}
				if tc.moving && tick >= 30 {
					pos := pl.Char.Pos
					if horizontalDist(pos, dest) > 0.5 {
						inputs[pl.NetID] = Input{Tick: tick, MoveY: 127,
							Yaw: quantizeYaw(yawToward(pos, dest))}
					}
				}
				w.Step(tick, inputs)
				gp, pp := e.Char.Pos, pl.Char.Pos
				if horizontalDist(prev, gp) > 0.5 || math.Abs(gp.Y-prev.Y) > 0.55 {
					jumps++
					t.Logf("tick=%d guard jump (%.2f,%.2f,%.2f)->(%.2f,%.2f,%.2f)", tick, prev.X, prev.Y, prev.Z, gp.X, gp.Y, gp.Z)
				}
				if gp.Y > 10.8 && gp.Y < 13.3 {
					rampSamples++
				}
				if e.Npc.State == NpcCombat && e.Npc.targetID == pl.NetID {
					combat = true
				}
				if math.Abs(gp.Y-pp.Y) <= NpcSameFloorTol {
					if d := horizontalDist(gp, pp); d < minSame {
						minSame = d
					}
				}
				if hitTick == 0 && w.HitsResolved() > 0 {
					hitTick = tick
					hitGuard = gp
					break
				}
			}
			if !combat {
				t.Fatal("the guard never entered COMBAT against the player")
			}
			if hitTick == 0 {
				t.Fatalf("no melee hit within 1800 ticks (guard=%v state=%d player=%v)", e.Char.Pos, e.Npc.State, pl.Char.Pos)
			}
			dy := math.Abs(hitGuard.Y - pl.Char.Pos.Y)
			t.Logf("hit at tick %d guard=(%.2f,%.2f,%.2f) player=(%.2f,%.2f,%.2f) minSame=%.2f rampSamples=%d searches=%d replans=%d",
				hitTick, hitGuard.X, hitGuard.Y, hitGuard.Z, pl.Char.Pos.X, pl.Char.Pos.Y, pl.Char.Pos.Z,
				minSame, rampSamples, w.NavSearches(), w.NavReplans())
			if dy > NpcSameFloorTol+0.2 {
				t.Fatalf("hit landed across floors: guard y=%.2f player y=%.2f (dy=%.2f)", hitGuard.Y, pl.Char.Pos.Y, dy)
			}
			if minSame > NpcAttackReach+0.25 {
				t.Errorf("closest same-floor horizontal distance %.2f m > reach %.1f + margin", minSame, NpcAttackReach)
			}
			if rampSamples == 0 {
				t.Error("the guard never walked the ramp: it did not take the cross-floor route")
			}
			if tc.guardHigh && hitGuard.Y > 10.7 {
				t.Errorf("guard did not descend to the yard (y=%.2f)", hitGuard.Y)
			}
			if !tc.guardHigh && hitGuard.Y < 13.0 {
				t.Errorf("guard did not climb to the walkway (y=%.2f)", hitGuard.Y)
			}
			if tc.expectMove && w.NavReplans() == 0 {
				t.Error("moving target: no navigation replan was recorded")
			}
			if jumps > 0 {
				t.Errorf("guard jumps = %d, want 0", jumps)
			}
			if w.NpcTeleports() != 0 {
				t.Errorf("forced resets = %d, want 0", w.NpcTeleports())
			}
			if w.PatrolStuck() != 0 {
				t.Errorf("patrol stuck events = %d, want 0", w.PatrolStuck())
			}
			if w.NavFailures() != 0 {
				t.Errorf("nav failures = %d, want 0", w.NavFailures())
			}
			if w.NavSearches() == 0 {
				t.Error("no navigation search was made")
			}
		})
	}
}
