package game

import (
	"math"
	"testing"
)

// M6-3B.2: waypoint switching and navigation progress regression on the real
// VadoArena geometry.
//
// The review found that a guard approaching the ramp foot switched to the
// next path node as soon as it was within WAYPOINT_DISTANCE (0.8 m) of the
// current node, without checking that the straight line from its ACTUAL
// position to the next node is walkable. From an offset start (x=6.9,
// z=-18.5) the early turn cut onto the ramp side; the capsule slid back and
// the guard circled at the foot forever (357 m in 10000 ticks, 0 nav
// failures, 0 patrol stuck, 0 teleports). The fix advances to the next node
// only when walkCheck(pos, next) passes (or the guard is at the node within
// half a think-step), and follows the path from its snapped start node.
// These tests keep the review's two batches of starts (262), the adjacent
// x=6.9/x=7.0/x=7.5 comparison, the manual waypoint control, mirrored
// north/south, both directions, chase-speed turns, patrol speed variants and
// the navigation progress detector.

// waypointRunResult records one lower-to-upper (or upper-to-lower) run.
type waypointRunResult struct {
	arrived  bool
	tick     uint32
	traveled float64
	maxStep  float64
	end      Vec3
	jumps    int
	searches uint64
	replans  uint64
	stalls   uint64
	stuck    uint64
	tele     uint64
	failures uint64
}

// runCrossFloorStart starts a patrolling guard at (x, floor(x,z), z) with
// route index 1 (walkway P1) or 0 (yard P0) and steps until the route
// advances or maxTicks elapse.
func runCrossFloorStart(t *testing.T, postIdx int, x, z float64, routeIndex int, maxTicks uint32) waypointRunResult {
	t.Helper()
	w := vadoNavWorld(t)
	post := VadoGuardPosts()[postIdx]
	ng := w.Arena.Geometry.nav()
	start := Vec3{X: x, Z: z}
	if routeIndex == 1 {
		y, found := ng.idx.floorBelow(x, z, 10.5)
		if !found {
			t.Fatalf("no floor at (%.2f, %.2f)", x, z)
		}
		start.Y = y
	} else {
		y, found := ng.idx.floorBelow(x, z, 14.0)
		if !found || y < 13.0 {
			t.Fatalf("no walkway floor at (%.2f, %.2f): y=%.2f found=%v", x, z, y, found)
		}
		start.Y = y
	}
	e := newCrossFloorGuard(t, w, post, start)
	b := e.Npc
	b.State = NpcPatrol
	b.routeIndex = routeIndex
	b.routeDir = 1
	var r waypointRunResult
	prev := e.Char.Pos
	for tick := uint32(1); tick <= maxTicks; tick++ {
		w.Step(tick, map[uint16]Input{})
		pos := e.Char.Pos
		d := distance3(pos, prev)
		r.traveled += d
		if d > r.maxStep {
			r.maxStep = d
		}
		if horizontalDist(prev, pos) > 0.5 || math.Abs(pos.Y-prev.Y) > 0.55 {
			r.jumps++
		}
		prev = pos
		if b.routeIndex != routeIndex {
			r.arrived = true
			r.tick = tick
			r.end = pos
			break
		}
		r.end = pos
	}
	r.searches = w.NavSearches()
	r.replans = w.NavReplans()
	r.stalls = w.NavStalls()
	r.stuck = w.PatrolStuck()
	r.tele = w.NpcTeleports()
	r.failures = w.NavFailures()
	return r
}

func checkUpperArrival(t *testing.T, label string, r waypointRunResult, goal Vec3, maxTraveled float64) {
	t.Helper()
	if !r.arrived {
		t.Fatalf("%s: did not arrive within the limit (end=%v traveled=%.3f searches=%d replans=%d stalls=%d stuck=%d teleports=%d failures=%d)",
			label, r.end, r.traveled, r.searches, r.replans, r.stalls, r.stuck, r.tele, r.failures)
	}
	if math.Abs(r.end.Y-goal.Y) > NpcSameFloorTol || r.end.Y < 13.0 {
		t.Fatalf("%s: arrived on the wrong floor: end=%v goal=%v", label, r.end, goal)
	}
	if d := horizontalDist(r.end, goal); d > 1.3 {
		t.Fatalf("%s: arrived %.2f m from the goal (end=%v goal=%v)", label, d, r.end, goal)
	}
	if r.jumps > 0 {
		t.Fatalf("%s: %d position jumps (max step %.3f m)", label, r.jumps, r.maxStep)
	}
	if r.maxStep > 0.55 {
		t.Fatalf("%s: max step %.3f m > 0.55", label, r.maxStep)
	}
	if r.traveled > maxTraveled {
		t.Fatalf("%s: traveled %.2f m > %.1f m (circling)", label, r.traveled, maxTraveled)
	}
	if r.tele != 0 || r.stuck != 0 || r.failures != 0 || r.stalls != 0 {
		t.Fatalf("%s: teleports=%d patrolStuck=%d failures=%d stalls=%d, want all 0",
			label, r.tele, r.stuck, r.failures, r.stalls)
	}
}

// TestNavWaypointAdjacentStarts is the review's x=7.5 (center), x=7.0 (edge)
// and x=6.9 (offset) comparison plus the manual waypoint control, mirrored
// north/south: every automated start must walk the ramp to the upper floor
// within the limit with a short traveled distance (no circling), and the
// manual control proves the route exists.
func TestNavWaypointAdjacentStarts(t *testing.T) {
	for _, tc := range []struct {
		name string
		post int
		sign float64
	}{{"north", 2, -1}, {"south", 3, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			post := VadoGuardPosts()[tc.post]
			goal := post.Route[1]
			for _, mode := range []struct {
				name string
				x    float64
			}{{"center", 7.5}, {"edge", 7.0}, {"offset", 6.9}} {
				r := runCrossFloorStart(t, tc.post, mode.x, tc.sign*18.5, 1, 1500)
				t.Logf("%s %s x=%.1f: tick=%d traveled=%.3f maxStep=%.3f end=(%.2f,%.2f,%.2f) searches=%d replans=%d stalls=%d",
					tc.name, mode.name, mode.x, r.tick, r.traveled, r.maxStep,
					r.end.X, r.end.Y, r.end.Z, r.searches, r.replans, r.stalls)
				checkUpperArrival(t, tc.name+" "+mode.name, r, goal, 40)
				if r.tick > 700 {
					t.Errorf("%s %s: arrival tick %d > 700 (circling?)", tc.name, mode.name, r.tick)
				}
			}
			// manual waypoint control (test-only explicit waypoints, real
			// capsule physics): the route exists and is walked in ~658 ticks.
			w := vadoNavWorld(t)
			start := Vec3{X: 6.9, Z: tc.sign * 18.5}
			start.Y, _ = w.Arena.Geometry.nav().idx.floorBelow(start.X, start.Z, 10.5)
			e := newCrossFloorGuard(t, w, post, start)
			b := e.Npc
			b.State = NpcPatrol
			b.routeIndex = 1
			b.routeDir = 1
			via := []Vec3{{X: 4.9, Y: start.Y, Z: tc.sign * 18.5}, {X: 4.9, Y: start.Y, Z: tc.sign * 8.0},
				{X: 7, Y: start.Y, Z: tc.sign * 8.0}, goal}
			leg := 0
			var tick uint32
			for tick = 1; tick <= 1500 && leg < len(via); tick++ {
				b.nextThinkTick = tick + 1
				b.walkTo(via[leg], e.Char.Pos, b.Def.PatrolSpeedScale)
				w.Step(tick, map[uint16]Input{})
				if horizontalDist(e.Char.Pos, via[leg]) < 0.25 {
					leg++
				}
			}
			if leg != len(via) || math.Abs(e.Char.Pos.Y-goal.Y) > NpcSameFloorTol {
				t.Fatalf("%s manual control did not reach the upper floor: leg=%d pos=%v", tc.name, leg, e.Char.Pos)
			}
			t.Logf("%s manual control: tick=%d pos=(%.2f,%.2f,%.2f)", tc.name, tick, e.Char.Pos.X, e.Char.Pos.Y, e.Char.Pos.Z)
		})
	}
}

// TestNavWaypointAllStarts runs the review's two batches of directed
// lower-to-upper starts: 14 x 4 per side (112 total) and 15 x 5 per side
// (150 total). Every selected start must be exercised (the expected sample
// count is asserted, so a start cannot be silently skipped) and must reach
// the upper floor within 1500 ticks with no jumps, no forced reset, no
// stuck recovery, no stall and a bounded traveled distance.
func TestNavWaypointAllStarts(t *testing.T) {
	batches := []struct {
		name  string
		xs    []float64
		zs    []float64
		perSd int
	}{
		{"nearby", []float64{4.5, 5.5, 6.2, 6.5, 6.9, 7, 7.1, 7.4, 7.5, 7.6, 7.9, 8.1, 8.5, 9.5},
			[]float64{18.1, 18.5, 18.77, 19.1}, 56},
		{"intermediate", []float64{4.75, 5.25, 5.75, 6.15, 6.45, 6.75, 6.95, 7.05, 7.25, 7.55, 7.75, 8.05, 8.25, 8.75, 9.25},
			[]float64{18.2, 18.4, 18.6, 18.8, 19.0}, 75},
	}
	for _, b := range batches {
		for _, postIdx := range []int{2, 3} {
			post := VadoGuardPosts()[postIdx]
			goal := post.Route[1]
			cases, passes := 0, 0
			var maxTick, maxTraveled, maxStep float64
			var totalSearches, totalStalls uint64
			for _, x := range b.xs {
				for _, zAbs := range b.zs {
					z := math.Copysign(zAbs, post.Pos.Z)
					// same selection as the review: skip a start whose
					// capsule is blocked or that is not on the yard floor.
					probe := vadoNavWorld(t)
					ng := probe.Arena.Geometry.nav()
					if blocked, _ := ng.idx.capsuleAt(Vec3{X: x, Y: 10.24, Z: z}); blocked {
						t.Errorf("%s post=%d x=%.2f z=%.2f: start unexpectedly blocked (review exercised it)",
							b.name, postIdx, x, z)
						continue
					}
					y, found := ng.idx.floorBelow(x, z, 10.5)
					if !found || math.Abs(y-10.24) > 0.15 {
						t.Errorf("%s post=%d x=%.2f z=%.2f: start unexpectedly not on the yard (y=%.3f found=%v)",
							b.name, postIdx, x, z, y, found)
						continue
					}
					cases++
					r := runCrossFloorStart(t, postIdx, x, z, 1, 1500)
					if !r.arrived || r.tele != 0 || r.stuck != 0 || r.failures != 0 || r.stalls != 0 ||
						math.Abs(r.end.Y-goal.Y) > NpcSameFloorTol || r.end.Y < 13.0 ||
						horizontalDist(r.end, goal) > 1.3 || r.jumps > 0 || r.traveled > 60 {
						t.Errorf("%s post=%d x=%.2f z=%.2f: arrived=%v tick=%d end=%v traveled=%.2f jumps=%d stalls=%d stuck=%d teleports=%d failures=%d",
							b.name, postIdx, x, z, r.arrived, r.tick, r.end, r.traveled, r.jumps, r.stalls, r.stuck, r.tele, r.failures)
						continue
					}
					passes++
					maxTick = math.Max(maxTick, float64(r.tick))
					maxTraveled = math.Max(maxTraveled, r.traveled)
					maxStep = math.Max(maxStep, r.maxStep)
					totalSearches += r.searches
					totalStalls += r.stalls
				}
			}
			if cases != b.perSd {
				t.Errorf("%s post=%d: exercised %d starts, want %d (a start was skipped)", b.name, postIdx, cases, b.perSd)
			}
			t.Logf("%s post=%d pass=%d total=%d maxTick=%.0f maxTraveled=%.2f maxStep=%.3f searches=%d stalls=%d",
				b.name, postIdx, passes, cases, maxTick, maxTraveled, maxStep, totalSearches, totalStalls)
		}
	}
}

// TestNavWaypointMirrorAndDirections: mirrored north/south starts in both
// directions (yard -> walkway P1 and walkway -> yard P0) and determinism of
// the whole execution (two fresh worlds replay the same positions).
func TestNavWaypointMirrorAndDirections(t *testing.T) {
	type dirCase struct {
		name       string
		routeIndex int
		zAbs       float64
		up         bool
	}
	for _, dc := range []dirCase{
		{"up_rampfoot", 1, 18.5, true},
		{"up_walkway_end", 1, 19.1, true},
		{"down_walkway_end", 0, 18.5, false},
		{"down_rampfoot", 0, 19.1, false},
	} {
		t.Run(dc.name, func(t *testing.T) {
			ticks := map[int]uint32{}
			for _, tc := range []struct {
				name string
				post int
				sign float64
			}{{"north", 2, -1}, {"south", 3, 1}} {
				post := VadoGuardPosts()[tc.post]
				goal := post.Route[dc.routeIndex]
				for _, x := range []float64{6.5, 6.9, 7.0, 7.5, 8.5} {
					z := tc.sign * dc.zAbs
					r := runCrossFloorStart(t, tc.post, x, z, dc.routeIndex, 1500)
					label := tc.name + " x=" + formatFloat(x)
					if dc.up {
						checkUpperArrival(t, label, r, goal, 40)
					} else {
						if !r.arrived {
							t.Fatalf("%s: did not arrive within the limit (end=%v traveled=%.2f stalls=%d)", label, r.end, r.traveled, r.stalls)
						}
						if math.Abs(r.end.Y-goal.Y) > NpcSameFloorTol || r.end.Y > 10.7 {
							t.Fatalf("%s: downward arrival on the wrong floor: end=%v goal=%v", label, r.end, goal)
						}
						if horizontalDist(r.end, goal) > 1.3 || r.jumps > 0 || r.maxStep > 0.55 || r.traveled > 40 ||
							r.tele != 0 || r.stuck != 0 || r.failures != 0 || r.stalls != 0 {
							t.Fatalf("%s: downward run invalid: end=%v traveled=%.2f jumps=%d maxStep=%.3f tele=%d stuck=%d fail=%d stalls=%d",
								label, r.end, r.traveled, r.jumps, r.maxStep, r.tele, r.stuck, r.failures, r.stalls)
						}
					}
					if x == 6.9 {
						ticks[tc.post] = r.tick
					}
				}
			}
			// the north and south geometries are mirror images: the x=6.9
			// start must arrive on the same tick on both sides
			if ticks[2] != ticks[3] {
				t.Errorf("mirror mismatch at x=6.9: north tick %d vs south tick %d", ticks[2], ticks[3])
			}
			// determinism: two fresh worlds replay the same positions
			traj := func() []Vec3 {
				w := vadoNavWorld(t)
				post := VadoGuardPosts()[2]
				ng := w.Arena.Geometry.nav()
				start := Vec3{X: 6.9, Z: -18.5}
				start.Y, _ = ng.idx.floorBelow(start.X, start.Z, 10.5)
				e := newCrossFloorGuard(t, w, post, start)
				b := e.Npc
				b.State = NpcPatrol
				b.routeIndex = 1
				b.routeDir = 1
				var out []Vec3
				for tick := uint32(1); tick <= 500 && b.routeIndex == 1; tick++ {
					w.Step(tick, map[uint16]Input{})
					out = append(out, e.Char.Pos)
				}
				return out
			}
			a, b := traj(), traj()
			if len(a) != len(b) || len(a) == 0 {
				t.Fatalf("non-deterministic trajectory length: %d vs %d", len(a), len(b))
			}
			for i := range a {
				if a[i] != b[i] {
					t.Fatalf("non-deterministic position at sample %d: %v vs %v", i, a[i], b[i])
				}
			}
		})
	}
}

func formatFloat(v float64) string {
	if v == math.Trunc(v) {
		return string(rune('0'+int(v)%10)) + ".0"
	}
	return "?"
}

// TestNavWaypointChaseTurn: chase speed (0.85 x run speed) from the review's
// failing starts and from both ramp sides: the guard must climb the ramp and
// hit on the target's floor without stalling or circling.
func TestNavWaypointChaseTurn(t *testing.T) {
	for _, tc := range []struct {
		name string
		post int
		sign float64
		x    float64
	}{{"north_6.9", 2, -1, 6.9}, {"north_7.0", 2, -1, 7.0}, {"south_6.9", 3, 1, 6.9}, {"south_7.0", 3, 1, 7.0}} {
		t.Run(tc.name, func(t *testing.T) {
			w := vadoNavWorld(t)
			low, high := stackedFloors(t, w, tc.sign)
			start := Vec3{X: tc.x, Y: low.Y, Z: low.Z}
			def := HollowGuard()
			e := w.SpawnNpc("Hollow Guard", def, start, 0, 0)
			pl := w.SpawnPlayer("P", 1, Vec3{X: 7.0, Y: high.Y, Z: high.Z}, 0, 0)
			jumps, rampSamples := 0, 0
			var hitTick uint32
			var hitPos Vec3
			prev := e.Char.Pos
			for tick := uint32(1); tick <= 1200; tick++ {
				w.Step(tick, map[uint16]Input{})
				gp := e.Char.Pos
				if horizontalDist(prev, gp) > 0.5 || math.Abs(gp.Y-prev.Y) > 0.55 {
					jumps++
				}
				if gp.Y > 10.8 && gp.Y < 13.3 {
					rampSamples++
				}
				prev = gp
				if hitTick == 0 && w.HitsResolved() > 0 {
					hitTick = tick
					hitPos = gp
					break
				}
			}
			if hitTick == 0 {
				t.Fatalf("no hit within 1200 ticks (guard=%v state=%d player=%v stalls=%d stuck=%d)",
					e.Char.Pos, e.Npc.State, pl.Char.Pos, w.NavStalls(), w.PatrolStuck())
			}
			if math.Abs(hitPos.Y-pl.Char.Pos.Y) > NpcSameFloorTol+0.2 {
				t.Fatalf("hit across floors: guard y=%.2f player y=%.2f", hitPos.Y, pl.Char.Pos.Y)
			}
			if rampSamples == 0 {
				t.Fatal("guard never walked the ramp")
			}
			if jumps > 0 || w.NavStalls() != 0 || w.NpcTeleports() != 0 || w.PatrolStuck() != 0 || w.NavFailures() != 0 {
				t.Fatalf("jumps=%d stalls=%d teleports=%d stuck=%d failures=%d, want all 0",
					jumps, w.NavStalls(), w.NpcTeleports(), w.PatrolStuck(), w.NavFailures())
			}
			t.Logf("hit tick=%d guard=(%.2f,%.2f,%.2f) rampSamples=%d searches=%d replans=%d",
				hitTick, hitPos.X, hitPos.Y, hitPos.Z, rampSamples, w.NavSearches(), w.NavReplans())
		})
	}
}

// TestNavWaypointPatrolSpeeds: the validated turn must hold for slow and
// fast patrol speeds (different turning circles) from the offset start.
func TestNavWaypointPatrolSpeeds(t *testing.T) {
	for _, speed := range []float64{0.25, 0.45, 0.85} {
		for _, tc := range []struct {
			name string
			post int
			sign float64
		}{{"north", 2, -1}, {"south", 3, 1}} {
			w := vadoNavWorld(t)
			post := VadoGuardPosts()[tc.post]
			ng := w.Arena.Geometry.nav()
			start := Vec3{X: 6.9, Z: tc.sign * 18.5}
			start.Y, _ = ng.idx.floorBelow(start.X, start.Z, 10.5)
			def := HollowGuard()
			def.Route = post.Route
			def.PatrolSpeedScale = speed
			e := w.SpawnNpc("Hollow Guard", def, post.Pos, post.Yaw, 0)
			e.Char.Pos = start
			e.Npc.stuckRef = start
			b := e.Npc
			b.State = NpcPatrol
			b.routeIndex = 1
			b.routeDir = 1
			goal := post.Route[1]
			limit := uint32(1500)
			if speed < 0.3 {
				limit = 2400
			}
			var r waypointRunResult
			prev := e.Char.Pos
			for tick := uint32(1); tick <= limit; tick++ {
				w.Step(tick, map[uint16]Input{})
				pos := e.Char.Pos
				d := distance3(pos, prev)
				r.traveled += d
				r.maxStep = math.Max(r.maxStep, d)
				if horizontalDist(prev, pos) > 0.5 || math.Abs(pos.Y-prev.Y) > 0.55 {
					r.jumps++
				}
				prev = pos
				if b.routeIndex != 1 {
					r.arrived, r.tick, r.end = true, tick, pos
					break
				}
				r.end = pos
			}
			r.searches, r.replans, r.stalls = w.NavSearches(), w.NavReplans(), w.NavStalls()
			r.stuck, r.tele, r.failures = w.PatrolStuck(), w.NpcTeleports(), w.NavFailures()
			checkUpperArrival(t, tc.name+" speed="+formatSpeed(speed), r, goal, 40)
			t.Logf("%s patrol speed %.2f: tick=%d traveled=%.2f maxStep=%.3f", tc.name, speed, r.tick, r.traveled, r.maxStep)
		}
	}
}

func formatSpeed(v float64) string {
	switch {
	case v < 0.3:
		return "0.25"
	case v < 0.6:
		return "0.45"
	default:
		return "0.85"
	}
}

// TestNavProgressDetector exercises the lightweight progress detector
// directly: circling around the current waypoint (moving every tick, never
// getting closer) triggers one bounded path drop per window and, after
// NpcNavStallMax consecutive stalls without any waypoint advance, the same
// bounded recovery as MAX_STUCK. Progress, a temporary retreat followed by
// progress, and a plan that does not ask to move are not stalls; the
// detector itself never runs A*.
func TestNavProgressDetector(t *testing.T) {
	wp := Vec3{X: 5, Y: 10.2, Z: 5}
	circle := func(tick uint32) Vec3 {
		a := float64(tick) * 0.05
		return Vec3{X: wp.X + 2*math.Cos(a), Y: 10.2, Z: wp.Z + 2*math.Sin(a)}
	}
	// runCircle drives the detector with a circling position until the path
	// is dropped (a stall) or limit ticks elapse; returns the ticks used.
	runCircle := func(b *NpcBrain, w *World, base uint32, limit int) int {
		for i := 1; i <= limit; i++ {
			tick := base + uint32(i)
			b.wantsMove = true
			b.navFollowing = true
			b.checkNavProgress(tick, circle(tick), w)
			if len(b.path) == 0 {
				return i
			}
		}
		return 0
	}
	t.Run("circling_triggers_stall_and_patrol_skip", func(t *testing.T) {
		w := vadoNavWorld(t)
		post := VadoGuardPosts()[2]
		def := HollowGuard()
		def.Route = post.Route
		e := w.SpawnNpc("Hollow Guard", def, post.Pos, post.Yaw, 0)
		b := e.Npc
		b.State = NpcPatrol
		b.routeIndex = 1
		b.routeDir = 1
		setPath := func() {
			b.path = []Vec3{{X: 20, Y: 10.2, Z: 20}, wp}
			b.pathIndex = 1
			b.navBestDist = 0
		}
		setPath()
		searchesBefore := w.NavSearches()
		used := runCircle(b, w, 0, NpcNavNoProgressTicks+50)
		if used < NpcNavNoProgressTicks || used > NpcNavNoProgressTicks+2 {
			t.Fatalf("stall fired after %d ticks, want ~%d", used, NpcNavNoProgressTicks+1)
		}
		if w.NavStalls() != 1 {
			t.Fatalf("stalls after one no-progress window = %d, want 1", w.NavStalls())
		}
		if len(b.path) != 0 {
			t.Fatal("the stalled path was not dropped (bounded replan expected)")
		}
		if w.NavSearches() != searchesBefore {
			t.Fatalf("the detector ran A* (%d searches)", w.NavSearches()-searchesBefore)
		}
		// two more stalls without progress -> PATROL skips the point
		base := uint32(used)
		for i := 0; i < 2; i++ {
			setPath()
			n := runCircle(b, w, base, NpcNavNoProgressTicks+50)
			if n == 0 {
				t.Fatalf("stall %d did not fire", i+2)
			}
			base += uint32(n)
		}
		if w.NavStalls() != 3 {
			t.Fatalf("stalls after three windows = %d, want 3", w.NavStalls())
		}
		if w.PatrolStuck() != 1 || b.State != NpcRest || b.routeIndex == 1 {
			t.Fatalf("bounded recovery did not skip the point: patrolStuck=%d state=%d routeIndex=%d",
				w.PatrolStuck(), b.State, b.routeIndex)
		}
		if w.NavSearches() != searchesBefore {
			t.Fatalf("the detector ran A* during escalation (%d searches)", w.NavSearches()-searchesBefore)
		}
	})
	t.Run("progress_and_retreat_are_not_stalls", func(t *testing.T) {
		w := vadoNavWorld(t)
		e := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{X: 0, Y: 10.2, Z: 0}, 0, 0)
		b := e.Npc
		b.State = NpcPatrol
		b.path = []Vec3{{X: 20, Y: 10.2, Z: 20}, wp}
		b.pathIndex = 1
		pos := Vec3{X: 40, Y: 10.2, Z: 5}
		for tick := uint32(1); tick <= 900; tick++ {
			b.wantsMove = true
			b.navFollowing = true
			if tick <= 60 {
				pos.X += 0.02 // brief retreat: away from the waypoint for 1 s
			} else {
				pos.X -= 0.025 // steady progress towards the waypoint
			}
			b.checkNavProgress(tick, pos, w)
			if len(b.path) == 0 {
				t.Fatalf("tick %d: a progressing path was dropped (stalls=%d)", tick, w.NavStalls())
			}
		}
		if w.NavStalls() != 0 {
			t.Fatalf("stalls = %d, want 0 on a progressing path", w.NavStalls())
		}
		// a plan that does not ask to move (e.g. swinging in place) is ignored
		b.wantsMove = false
		for tick := uint32(901); tick <= 1500; tick++ {
			b.checkNavProgress(tick, circle(tick), w)
		}
		if w.NavStalls() != 0 || len(b.path) == 0 {
			t.Fatalf("standing plan was treated as a stall: stalls=%d path=%d", w.NavStalls(), len(b.path))
		}
		// circling in combat (plan moves but does not follow the path) is not
		// a navigation stall either
		b.wantsMove = true
		b.navFollowing = false
		for tick := uint32(1501); tick <= 2100; tick++ {
			b.checkNavProgress(tick, circle(tick), w)
		}
		if w.NavStalls() != 0 || len(b.path) == 0 {
			t.Fatalf("non-path plan was treated as a stall: stalls=%d path=%d", w.NavStalls(), len(b.path))
		}
	})
	t.Run("combat_and_return_escalation", func(t *testing.T) {
		w := vadoNavWorld(t)
		post := VadoGuardPosts()[2]
		e := w.SpawnNpc("Hollow Guard", HollowGuard(), post.Pos, 0, 0)
		b := e.Npc
		b.State = NpcCombat
		base := uint32(0)
		for i := 0; i < NpcNavStallMax; i++ {
			b.path = []Vec3{{X: 20, Y: 10.2, Z: 20}, wp}
			b.pathIndex = 1
			b.navBestDist = 0
			n := runCircle(b, w, base, NpcNavNoProgressTicks+50)
			if n == 0 {
				t.Fatalf("COMBAT stall %d did not fire", i+1)
			}
			base += uint32(n)
		}
		if b.State != NpcReturn {
			t.Fatalf("COMBAT stalls did not fall back to RETURN: state=%d", b.State)
		}
		// RETURN: repeated stalls fall back to the existing teleport recovery
		b.path = []Vec3{{X: 20, Y: 10.2, Z: 20}, wp}
		b.pathIndex = 1
		b.navBestDist = 0
		b.navStallCount = NpcNavStallMax - 1
		runCircle(b, w, base, NpcNavNoProgressTicks+50)
		if b.stuckCount < NpcMaxStuck {
			t.Fatalf("RETURN stalls did not arm the bounded teleport: stuckCount=%d", b.stuckCount)
		}
		if w.NavStalls() != NpcNavStallMax+1 {
			t.Fatalf("stalls = %d, want %d", w.NavStalls(), NpcNavStallMax+1)
		}
	})
}
